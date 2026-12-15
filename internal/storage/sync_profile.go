package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/profile/syncpath"
)

func profileHash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func saveProfileHash(tx *sql.Tx, rel string, data []byte, deleted bool) error {
	hash := ""
	if !deleted {
		hash = profileHash(data)
	}
	_, err := tx.Exec(`INSERT OR REPLACE INTO sync_profile_files(rel_path,sha256,deleted) VALUES(?,?,?)`, rel, hash, deleted)
	return err
}

func (s *SQLiteStore) SyncLocalProfile(ctx context.Context, files map[string][]byte) (bool, error) {
	return s.SyncProfileSnapshot(ctx, files, false, nil)
}

func (s *SQLiteStore) SyncProfileSnapshot(ctx context.Context, files map[string][]byte, joining bool, wrap func(Event) (Event, error)) (bool, error) {
	changed := false
	err := s.write(ctx, func(tx *sql.Tx) error {
		var vault string
		if err := tx.QueryRow(`SELECT vault_id FROM sync_state`).Scan(&vault); err != nil || vault == "" {
			return err
		}
		rows, err := tx.Query(`SELECT rel_path,sha256 FROM sync_profile_files`)
		if err != nil {
			return err
		}
		defer rows.Close()
		previous := map[string]string{}
		for rows.Next() {
			var rel, hash string
			if err := rows.Scan(&rel, &hash); err != nil {
				return err
			}
			previous[rel] = hash
		}
		if err := rows.Err(); err != nil {
			return err
		}
		baseline := joining && len(previous) == 0
		for _, rel := range slices.Sorted(maps.Keys(files)) {
			data := files[rel]
			if !syncpath.Valid(rel) || len(data) > syncpath.MaxBytes || !utf8.Valid(data) {
				return domain.ErrSyncInvalidData
			}
			if previous[rel] == profileHash(data) {
				continue
			}
			raw, err := json.Marshal(map[string]string{"content": string(data)})
			if err != nil {
				return err
			}
			event := Event{Kind: "profile_put", Key: rel, Data: raw, Baseline: baseline}
			if err := enqueueWrapped(tx, event, nil, wrap); err != nil {
				return err
			}
			if err := saveProfileHash(tx, rel, data, false); err != nil {
				return err
			}
			changed = true
		}
		for _, rel := range slices.Sorted(maps.Keys(previous)) {
			if _, exists := files[rel]; exists || previous[rel] == "" || !syncpath.Scene(rel) {
				continue
			}
			if err := enqueueWrapped(tx, Event{Kind: "profile_delete", Key: rel}, nil, wrap); err != nil {
				return err
			}
			if err := saveProfileHash(tx, rel, nil, true); err != nil {
				return err
			}
			changed = true
		}
		return nil
	})
	return changed && err == nil, err
}

func profileContent(event Event) ([]byte, error) {
	if event.Kind == "profile_delete" && syncpath.Scene(event.Key) && len(event.Data) == 0 {
		return nil, nil
	}
	var payload struct {
		Content *string `json:"content"`
	}
	if event.Kind != "profile_put" || !syncpath.Valid(event.Key) || !utf8.Valid(event.Data) || json.Unmarshal(event.Data, &payload) != nil || payload.Content == nil || len(*payload.Content) > syncpath.MaxBytes {
		return nil, domain.ErrSyncInvalidData
	}
	return []byte(*payload.Content), nil
}

func (s *SQLiteStore) ReceiveProfile(ctx context.Context, device string, seq int64, hash string, event Event, apply func(string, []byte, bool) error) (bool, error) {
	data, err := profileContent(event)
	if err != nil || apply == nil {
		return false, domain.ErrSyncInvalidData
	}
	return s.receive(ctx, device, seq, hash, event, false, func() error {
		return apply(event.Key, data, event.Kind == "profile_delete")
	})
}
