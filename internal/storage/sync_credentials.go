package storage

import (
	"context"
	"database/sql"
	"encoding/json"
)

type CredentialChange struct {
	Name    string
	Dirty   bool
	Pending *Event
}

func (s *SQLiteStore) MarkCredential(ctx context.Context, key string) error {
	if !CredentialName.MatchString(key) {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO sync_credentials(name,dirty) VALUES(?,1) ON CONFLICT(name) DO UPDATE SET dirty=1`, key)
	return err
}

func (s *SQLiteStore) Credentials(ctx context.Context) (map[string]CredentialChange, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name,dirty,pending FROM sync_credentials`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	changes := map[string]CredentialChange{}
	for rows.Next() {
		var change CredentialChange
		var raw []byte
		if err = rows.Scan(&change.Name, &change.Dirty, &raw); err != nil {
			return nil, err
		}
		if raw != nil {
			if err = json.Unmarshal(raw, &change.Pending); err != nil {
				return nil, err
			}
		}
		changes[change.Name] = change
	}
	return changes, rows.Err()
}

func (s *SQLiteStore) FinishCredential(ctx context.Context, key string, deleted bool, seal Seal) error {
	if !CredentialName.MatchString(key) {
		return nil
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if seal != nil {
			kind := "secret_upsert"
			if deleted {
				kind = "secret_delete"
			}
			if err := enqueue(tx, Event{Kind: kind, Key: key}, seal); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`INSERT OR REPLACE INTO sync_credentials(name) VALUES(?)`, key)
		return err
	})
}
