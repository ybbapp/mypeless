package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/ybbapp/mypeless/internal/domain"
)

// The journal holds Keychain references and tracks approvals added by this plan.
type setupRecord struct {
	ID              string
	Before, Applied domain.Settings
	Added           [2]bool
}

func (s *SQLiteStore) BeginSetup(ctx context.Context, id string, before, next domain.Settings) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		current, err := loadSettings(ctx, tx)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(current, before) {
			return domain.ErrBusy
		}
		if _, err = tx.Exec("CREATE TABLE IF NOT EXISTS setup_recovery (id INTEGER PRIMARY KEY, data BLOB NOT NULL)"); err != nil {
			return err
		}
		rec := setupRecord{ID: id, Before: before, Applied: next}
		for i, e := range endpoints(next) {
			if e.address == "" {
				continue
			}
			result, err := tx.Exec("INSERT OR IGNORE INTO sync_approved_endpoints VALUES(?,?,?,?)", e.kind, e.provider, e.address, e.slot)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			rec.Added[i] = n > 0
		}
		data, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO setup_recovery VALUES(1,?)", data); err != nil {
			return err
		}
		return saveSettings(ctx, tx, next)
	})
}

// An empty id is startup recovery, before the controller or sync starts.
func (s *SQLiteStore) FinishSetup(ctx context.Context, id string, rollback domain.SetupRollback) (domain.Settings, []string, error) {
	var next domain.Settings
	var discard []string
	err := s.write(ctx, func(tx *sql.Tx) error {
		if id == "" {
			var exists bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='setup_recovery' AND type='table')").Scan(&exists); err != nil || !exists {
				return err
			}
		}
		var data []byte
		err := tx.QueryRow("SELECT data FROM setup_recovery WHERE id=1").Scan(&data)
		if id == "" && errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var rec setupRecord
		if err = json.Unmarshal(data, &rec); err != nil {
			return err
		}
		current, err := loadSettings(ctx, tx)
		if err != nil {
			return err
		}
		if id != "" && id != rec.ID {
			return domain.ErrBusy
		}
		next = current
		if !reflect.DeepEqual(current.STT, rec.Applied.STT) || !reflect.DeepEqual(current.LLM, rec.Applied.LLM) || current.AutoPolish != rec.Applied.AutoPolish || current.PolishMinChars != rec.Applied.PolishMinChars || current.DefaultSceneID != rec.Applied.DefaultSceneID {
			return domain.ErrBusy
		}
		if rollback == domain.SetupRestoreAll {
			next.STT = rec.Before.STT
			next.DefaultSceneID = rec.Before.DefaultSceneID
		}
		if rollback != domain.SetupKeep {
			next.LLM = rec.Before.LLM
			next.AutoPolish = rec.Before.AutoPolish
			next.PolishMinChars = rec.Before.PolishMinChars
			for i, e := range endpoints(rec.Applied) {
				if i == 0 && rollback == domain.SetupRestoreLLM {
					continue
				}
				if rec.Added[i] {
					if _, err = tx.Exec("DELETE FROM sync_approved_endpoints WHERE kind=? AND provider=? AND address=? AND slot=?", e.kind, e.provider, e.address, e.slot); err != nil {
						return err
					}
				}
				if e.slot == "setup."+rec.ID+"."+e.kind {
					discard = append(discard, e.slot)
				}
			}
		}
		// Publish to sync only after testing succeeds.
		if err = recordSettings(tx, rec.Before, next, false); err != nil {
			return err
		}
		if err = saveSettings(ctx, tx, next); err != nil {
			return err
		}
		_, err = tx.Exec("DELETE FROM setup_recovery WHERE id=1")
		return err
	})
	return next, discard, err
}
