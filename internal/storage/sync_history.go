package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/ybbapp/mypeless/internal/domain"
)

func redactHistory(tx *sql.Tx, key string, obsoleteOnly bool) error {
	_, err := tx.Exec(`UPDATE sync_outbox SET event=json_object('Kind','noop','Key','removed','Device',json_extract(event,'$.Device'),'Counter',json_extract(event,'$.Counter'))
 WHERE json_extract(event,'$.Kind')='history_upsert' AND (?='' OR json_extract(event,'$.Key')=?)
 AND (NOT ? OR coalesce(json_extract(event,'$.Epoch'),'') NOT IN (SELECT epoch FROM sync_barriers WHERE active=1))`, key, key, obsoleteOnly)
	return err
}

func (s *SQLiteStore) PublishNext(ctx context.Context, publish func(int64, Event) error) (bool, error) {
	s.historyPublish.Lock()
	defer s.historyPublish.Unlock()
	seq, event, err := s.NextEvent(ctx)
	if err != nil || seq == 0 {
		return false, err
	}
	return true, publish(seq, event)
}

func historyReady(tx *sql.Tx, event Event) (bool, error) {
	var active bool
	if event.Epoch == "" {
		err := tx.QueryRow(`SELECT history_epoch='' FROM sync_state`).Scan(&active)
		return active, err
	}
	err := tx.QueryRow(`SELECT active FROM sync_barriers WHERE epoch=?`, event.Epoch).Scan(&active)
	if !errors.Is(err, sql.ErrNoRows) {
		return active, err
	}
	raw, err := json.Marshal(event)
	if err != nil {
		return false, err
	}
	_, err = tx.Exec(`INSERT OR IGNORE INTO sync_deferred_events VALUES(?,?,?)`, event.Epoch, event.conflictOrder(), raw)
	return false, err
}

func receiveBarrier(ctx context.Context, tx *sql.Tx, event Event, paths *[]string) (bool, error) {
	if event.Baseline || event.Epoch != event.Stamp()+":"+event.Key {
		return false, domain.ErrSyncInvalidData
	}
	result, err := tx.Exec(`INSERT OR IGNORE INTO sync_barriers VALUES(?,1)`, event.Epoch)
	if err != nil {
		return false, err
	}
	if count, err := result.RowsAffected(); err != nil || count == 0 {
		return false, err
	}
	for _, parent := range event.Parents {
		if parent >= event.Epoch {
			return false, domain.ErrSyncInvalidData
		}
		if _, err = tx.Exec(`INSERT OR REPLACE INTO sync_barriers VALUES(?,0)`, parent); err != nil {
			return false, err
		}
	}
	if _, err = tx.Exec(`UPDATE sync_state SET history_epoch=max(history_epoch,?),clear_barrier=max(clear_barrier,?)`, event.Epoch, event.Epoch); err != nil {
		return false, err
	}
	if err = redactHistory(tx, "", true); err != nil {
		return false, err
	}
	const obsolete = `sync_epoch NOT IN (SELECT epoch FROM sync_barriers WHERE active=1)`
	audio, err := queryAudioPaths(ctx, tx, `SELECT audio_path FROM history WHERE audio_path!='' AND `+obsolete)
	if err != nil {
		return false, err
	}
	*paths = append(*paths, audio...)
	if _, err = tx.Exec(`DELETE FROM history WHERE ` + obsolete); err != nil {
		return false, err
	}
	for {
		var raw []byte
		err = tx.QueryRow(`SELECT event FROM sync_deferred_events WHERE epoch=? LIMIT 1`, event.Epoch).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return false, err
		}
		var pending Event
		if err = json.Unmarshal(raw, &pending); err != nil {
			return false, err
		}
		if _, err = tx.Exec(`DELETE FROM sync_deferred_events WHERE id=?`, pending.conflictOrder()); err != nil {
			return false, err
		}
		if _, err = applyEvent(ctx, tx, pending, paths); err != nil {
			return false, err
		}
	}
	_, err = tx.Exec(`DELETE FROM sync_deferred_events WHERE epoch IN (SELECT epoch FROM sync_barriers WHERE active=0)`)
	return true, err
}
