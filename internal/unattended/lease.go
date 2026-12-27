package unattended

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

const (
	// SessionAqua identifies a normal logged-in macOS desktop session.
	SessionAqua = "Aqua"
	// SessionLoginWindow identifies the pre-login macOS loginwindow session.
	SessionLoginWindow = "LoginWindow"

	// DefaultLeaseTTL is how long a GUI lease remains valid without a heartbeat refresh.
	DefaultLeaseTTL = 12 * time.Second
	// DefaultHeartbeatInterval is how often the GUI refreshes its active lease.
	DefaultHeartbeatInterval = 3 * time.Second
)

// Lease records ownership of the interactive desktop remote-control port (:19421).
type Lease struct {
	PID        int       `json:"pid"`
	UID        int       `json:"uid"`
	Session    string    `json:"session"`
	Port       int       `json:"port"`
	BinaryPath string    `json:"binaryPath,omitempty"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// RuntimeHeartbeat records daemon or agent liveness in the shared coordination directory.
type RuntimeHeartbeat struct {
	Role      string    `json:"role"`
	PID       int       `json:"pid"`
	Session   string    `json:"session,omitempty"`
	Mode      string    `json:"mode,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// LeaseStore persists the desktop GUI lease file in the unattended shared directory.
type LeaseStore struct {
	path         string
	processAlive func(int) bool
}

// NewLeaseStore creates a LeaseStore targeting path.
func NewLeaseStore(path string) *LeaseStore {
	return &LeaseStore{
		path:         path,
		processAlive: isProcessAlive,
	}
}

// WithProcessAlive overrides the PID liveness probe (used in unit tests).
func (s *LeaseStore) WithProcessAlive(fn func(int) bool) *LeaseStore {
	if fn != nil {
		s.processAlive = fn
	}
	return s
}

// WriteGUILease atomically writes lease if the parent directory exists.
// Returns os.ErrNotExist when the shared directory has not been created by installation.
func (s *LeaseStore) WriteGUILease(lease Lease) error {
	if s == nil || s.path == "" {
		return nil
	}
	if _, err := os.Stat(filepath.Dir(s.path)); err != nil {
		return err
	}
	if lease.Port <= 0 {
		lease.Port = defaultRemotePort
	}
	if lease.UpdatedAt.IsZero() {
		lease.UpdatedAt = time.Now().UTC()
	}
	return writeJSONAtomic(s.path, lease, 0o644)
}

// ReadGUILease reads the current GUI lease from disk.
func (s *LeaseStore) ReadGUILease() (Lease, error) {
	if s == nil || s.path == "" {
		return Lease{}, os.ErrNotExist
	}
	var lease Lease
	data, err := os.ReadFile(s.path)
	if err != nil {
		return Lease{}, err
	}
	if err := json.Unmarshal(data, &lease); err != nil {
		return Lease{}, err
	}
	return lease, nil
}

// RemoveGUILease removes the lease file only if it is currently owned by pid.
func (s *LeaseStore) RemoveGUILease(pid int) error {
	if s == nil || s.path == "" {
		return nil
	}
	cur, err := s.ReadGUILease()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if pid > 0 && cur.PID != pid {
		return nil
	}
	if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// IsGUIActive reports whether a live desktop GUI lease is currently held.
func (s *LeaseStore) IsGUIActive(now time.Time, ttl time.Duration) (bool, Lease) {
	lease, err := s.ReadGUILease()
	if err != nil {
		return false, Lease{}
	}
	if ttl <= 0 {
		ttl = DefaultLeaseTTL
	}
	if lease.UpdatedAt.IsZero() || now.Sub(lease.UpdatedAt) > ttl {
		return false, lease
	}
	if lease.PID > 0 && s.processAlive != nil && !s.processAlive(lease.PID) {
		return false, lease
	}
	return true, lease
}

// AgentMode represents whether the unattended agent is serving remote connections
// or standing by because the normal Aqua GUI app owns the session port.
type AgentMode string

const (
	ModeStandby AgentMode = "standby"
	ModeActive  AgentMode = "active"
)

// Coordinator orchestrates conflict-free handoff between the Aqua desktop GUI
// and the LoginWindow/Aqua unattended agent.
type Coordinator struct {
	Leases     *LeaseStore
	TTL        time.Duration
	Now        func() time.Time
	OnActivate func(ctx context.Context) (stop func(), err error)
	OnStandby  func()

	mode AgentMode
	stop func()
}

// Mode returns the coordinator's current mode.
func (c *Coordinator) Mode() AgentMode {
	if c == nil || c.mode == "" {
		return ModeStandby
	}
	return c.mode
}

// Step reconciles the agent's active/standby state against the current GUI lease.
func (c *Coordinator) Step(ctx context.Context) AgentMode {
	now := time.Now()
	if c.Now != nil {
		now = c.Now()
	}
	guiActive := false
	if c.Leases != nil {
		guiActive, _ = c.Leases.IsGUIActive(now, c.TTL)
	}
	if guiActive {
		if c.mode == ModeActive {
			if c.stop != nil {
				c.stop()
				c.stop = nil
			}
			c.mode = ModeStandby
			if c.OnStandby != nil {
				c.OnStandby()
			}
		} else if c.mode == "" {
			c.mode = ModeStandby
		}
		return c.mode
	}

	if c.mode != ModeActive {
		if c.OnActivate != nil {
			stopFn, err := c.OnActivate(ctx)
			if err != nil {
				c.mode = ModeStandby
				return c.mode
			}
			c.stop = stopFn
		}
		c.mode = ModeActive
	}
	return c.mode
}

// Run loops until ctx is canceled, yielding immediately whenever a desktop GUI lease
// becomes active and reclaiming remote service when the GUI exits or logs out.
func (c *Coordinator) Run(ctx context.Context, pollInterval time.Duration) error {
	if pollInterval <= 0 {
		pollInterval = time.Second
	}
	c.Step(ctx)
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	defer func() {
		if c.stop != nil {
			c.stop()
			c.stop = nil
		}
		c.mode = ModeStandby
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			c.Step(ctx)
		}
	}
}

// approvedDeviceSnapshot matches the subset of phonemic.Device fields safe to share
// with the pre-login unattended agent. Only explicitly approved devices are exported.
type approvedDeviceSnapshot struct {
	DeviceID      string    `json:"deviceId"`
	DeviceName    string    `json:"deviceName,omitempty"`
	PublicKey     string    `json:"publicKey,omitempty"`
	Status        string    `json:"status"`
	LastConnected time.Time `json:"lastConnected"`
	IP            string    `json:"ip,omitempty"`
}

// SyncApprovedDevices reads srcPath (the desktop app's phone-devices.json), filters strictly
// to entries with status == "approved", and atomically writes dstPath with mode 0644.
// It is a safe no-op if dstPath's parent directory does not exist (default-off behavior).
func SyncApprovedDevices(srcPath, dstPath string) error {
	if srcPath == "" || dstPath == "" {
		return nil
	}
	if _, err := os.Stat(filepath.Dir(dstPath)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	data, err := os.ReadFile(srcPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var all []approvedDeviceSnapshot
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	approved := make([]approvedDeviceSnapshot, 0, len(all))
	for _, d := range all {
		if d.Status == "approved" && d.DeviceID != "" {
			approved = append(approved, d)
		}
	}
	return writeJSONAtomic(dstPath, approved, 0o644)
}

func writeJSONAtomic(path string, v any, mode os.FileMode) error {
	dir := filepath.Dir(path)
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".unattended-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
