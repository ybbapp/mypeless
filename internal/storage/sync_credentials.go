package storage

import (
	"context"
	"database/sql"
	"encoding/json"
)

type CredentialChange struct {
	Name         string
	Dirty        bool
	KeyID, Stamp string
}

func (s *SQLiteStore) BeginCredential(ctx context.Context, slot string, previous []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO sync_credential_intents VALUES(?,?)`, slot, previous)
	return err
}

func (s *SQLiteStore) CredentialIntents(ctx context.Context) (map[string][]byte, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name,previous FROM sync_credential_intents`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	intents := map[string][]byte{}
	for rows.Next() {
		var name string
		var digest []byte
		if err = rows.Scan(&name, &digest); err != nil {
			return nil, err
		}
		intents[name] = digest
	}
	return intents, rows.Err()
}

func (s *SQLiteStore) CompleteIntent(ctx context.Context, slot string, changed bool) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if changed {
			if _, err := tx.Exec(`INSERT INTO sync_credentials(name,dirty) VALUES(?,1) ON CONFLICT(name) DO UPDATE SET dirty=1`, slot); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`DELETE FROM sync_credential_intents WHERE name=?`, slot)
		return err
	})
}

func (s *SQLiteStore) MarkCredential(ctx context.Context, key string) error {
	if !CredentialName.MatchString(key) {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO sync_credentials(name,dirty) VALUES(?,1) ON CONFLICT(name) DO UPDATE SET dirty=1`, key)
	return err
}

func (s *SQLiteStore) Credentials(ctx context.Context) (map[string]CredentialChange, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name,dirty,key_id,coalesce(stamp,'') FROM sync_credentials LEFT JOIN sync_versions ON entity='secret:'||name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	changes := map[string]CredentialChange{}
	for rows.Next() {
		var change CredentialChange
		if err = rows.Scan(&change.Name, &change.Dirty, &change.KeyID, &change.Stamp); err != nil {
			return nil, err
		}
		changes[change.Name] = change
	}
	return changes, rows.Err()
}

func (s *SQLiteStore) Candidates(ctx context.Context) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT event FROM sync_candidates ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []Event
	for rows.Next() {
		var raw []byte
		var event Event
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &event); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

func (event Event) Order() string { return event.conflictOrder() }

func (s *SQLiteStore) ResolveCandidate(ctx context.Context, event Event, accepted bool) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if accepted {
			if err := remember(tx, event); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT OR REPLACE INTO sync_credentials(name,key_id) VALUES(?,?)`, event.Key, event.KeyID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE sync_state SET clock=max(clock,?)`, event.Counter); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM sync_candidates WHERE id=?`, event.Key+":"+event.Order())
		return err
	})
}

func (s *SQLiteStore) FinishCredential(ctx context.Context, key, keyID string, deleted bool, seal Seal) error {
	if !CredentialName.MatchString(key) {
		return nil
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if seal != nil {
			kind := "secret_upsert"
			if deleted {
				kind = "secret_delete"
			}
			if err := enqueue(tx, Event{Kind: kind, Key: key, KeyID: keyID}, seal); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`INSERT OR REPLACE INTO sync_credentials(name,key_id) VALUES(?,?)`, key, keyID)
		return err
	})
}
