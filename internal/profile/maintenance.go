package profile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/profile/syncpath"
)

// MaintenanceStamp is the syncable record of the last profile maintenance.
type MaintenanceStamp struct {
	LastMaintainedAt time.Time
	LastMaintainedBy string
	PreferredAgent   string
}

type maintenanceFile struct {
	LastMaintainedAt string `json:"lastMaintainedAt,omitempty"`
	LastMaintainedBy string `json:"lastMaintainedBy,omitempty"`
	PreferredAgent   string `json:"preferredAgent,omitempty"`
}

// DeviceLabel names this Mac in a synced maintenance stamp.
func DeviceLabel() string {
	name, err := os.Hostname()
	name = strings.TrimSpace(name)
	if err != nil || name == "" {
		return "mac"
	}
	return name
}

// Covers reports whether a synced stamp already finished the current cycle.
// daily / empty is 24h, every_3_days is 72h, weekly is 7 days.
func (stamp MaintenanceStamp) Covers(interval string, now time.Time) bool {
	if stamp.LastMaintainedAt.IsZero() || now.IsZero() {
		return false
	}
	window := 24 * time.Hour
	switch interval {
	case "every_3_days":
		window = 72 * time.Hour
	case "weekly":
		window = 168 * time.Hour
	}
	age := now.Sub(stamp.LastMaintainedAt)
	return age < window && age > -time.Hour
}

func (store *Store) MaintenanceStamp() (MaintenanceStamp, error) {
	if store == nil || store.dir == "" {
		return MaintenanceStamp{}, os.ErrInvalid
	}
	data, err := os.ReadFile(filepath.Join(store.dir, syncpath.MaintenanceState))
	if os.IsNotExist(err) {
		return MaintenanceStamp{}, nil
	}
	if err != nil {
		return MaintenanceStamp{}, err
	}
	var file maintenanceFile
	if json.Unmarshal(data, &file) != nil {
		return MaintenanceStamp{}, nil
	}
	stamp := MaintenanceStamp{LastMaintainedBy: strings.TrimSpace(file.LastMaintainedBy), PreferredAgent: strings.TrimSpace(file.PreferredAgent)}
	if raw := strings.TrimSpace(file.LastMaintainedAt); raw != "" {
		stamp.LastMaintainedAt, err = time.Parse(time.RFC3339, raw)
		if err != nil {
			return MaintenanceStamp{PreferredAgent: stamp.PreferredAgent}, nil
		}
	}
	return stamp, nil
}

func (store *Store) RecordMaintenance(at time.Time, by string) error {
	if at.IsZero() {
		at = time.Now()
	}
	return store.updateMaintenance(func(file *maintenanceFile) {
		file.LastMaintainedAt = at.UTC().Format(time.RFC3339)
		file.LastMaintainedBy = strings.TrimSpace(by)
	})
}

func (store *Store) RecordAgentPreference(provider string) error {
	provider = strings.TrimSpace(provider)
	if provider == "" || provider == "auto" || provider == "custom" {
		return nil
	}
	return store.updateMaintenance(func(file *maintenanceFile) {
		file.PreferredAgent = provider
	})
}

func (store *Store) updateMaintenance(change func(*maintenanceFile)) error {
	if store == nil || store.dir == "" {
		return os.ErrInvalid
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if err := os.MkdirAll(store.dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(store.dir, syncpath.MaintenanceState)
	file := maintenanceFile{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &file)
	}
	change(&file)
	raw, err := json.Marshal(file)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	temp := path + ".tmp"
	if err = os.WriteFile(temp, raw, 0600); err != nil {
		return err
	}
	return os.Rename(temp, path)
}
