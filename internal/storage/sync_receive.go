package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/scenes"
)

func (s *SQLiteStore) Seen(ctx context.Context, device string, seq int64, hash string) (bool, error) {
	var seen bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sync_seen WHERE device=? AND seq=? AND hash=?)`, device, seq, hash).Scan(&seen)
	return seen, err
}

func (s *SQLiteStore) Receive(ctx context.Context, device string, seq int64, hash string, event Event, local bool, check ...func(domain.HotkeyConfig) error) (bool, error) {
	return s.receive(ctx, device, seq, hash, event, local, nil, check...)
}

func (s *SQLiteStore) receive(ctx context.Context, device string, seq int64, hash string, event Event, local bool, apply func() error, check ...func(domain.HotkeyConfig) error) (bool, error) {
	var paths []string
	changed := false
	err := s.write(ctx, func(tx *sql.Tx) error {
		inserted, err := tx.Exec(`INSERT OR IGNORE INTO sync_seen VALUES(?,?,?)`, device, seq, hash)
		if err != nil {
			return err
		}
		if count, err := inserted.RowsAffected(); err != nil || count == 0 {
			return err
		}
		if local {
			if _, err = tx.Exec(`DELETE FROM sync_outbox WHERE seq=?`, seq); err != nil {
				return err
			}
		} else {
			var clock int64
			if err = tx.QueryRow(`SELECT clock FROM sync_state`).Scan(&clock); err != nil {
				return err
			}
			if !ValidCounter(event.Counter) || event.Counter > clock+1<<32 {
				return domain.ErrSyncInvalidData
			}
			changed, err = applyEvent(ctx, tx, event, &paths)
			if err != nil {
				return err
			}
			if !strings.HasPrefix(event.Kind, "secret_") {
				if _, err = tx.Exec(`UPDATE sync_state SET clock=max(clock,?)`, event.Counter); err != nil {
					return err
				}
			}
			if changed && event.Kind == "setting" && event.Key == "bindings" && len(check) > 0 && check[0] != nil {
				settings, err := loadSettings(ctx, tx)
				if err != nil {
					return err
				}
				if err = check[0](settings.Hotkeys); err != nil {
					return err
				}
			}
		}
		if _, err = tx.Exec(`INSERT OR IGNORE INTO sync_progress(device) VALUES(?)`, device); err != nil {
			return err
		}
		for {
			result, err := tx.Exec(`UPDATE sync_progress SET contiguous_seq=contiguous_seq+1 WHERE device=? AND EXISTS(SELECT 1 FROM sync_seen WHERE device=? AND seq=contiguous_seq+1)`, device, device)
			if err != nil {
				return err
			}
			count, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if count == 0 {
				break
			}
		}
		if changed && apply != nil {
			return apply()
		}
		return nil
	})
	if err == nil && len(paths) > 0 {
		go s.removeAudioFiles(paths...)
	}
	return changed && err == nil, err
}

func applyEvent(ctx context.Context, tx *sql.Tx, event Event, paths *[]string) (bool, error) {
	switch event.Kind {
	case "noop":
		return false, nil
	case "history_clear_all":
		return receiveBarrier(ctx, tx, event, paths)
	case "history_upsert", "history_delete":
		if ready, err := historyReady(tx, event); !ready || err != nil {
			return false, err
		}
	}
	var stamp, kind string
	err := tx.QueryRow(`SELECT stamp,kind FROM sync_versions WHERE entity=?`, event.entity()).Scan(&stamp, &kind)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if kind == "history_delete" || event.Kind != "history_delete" && stamp >= event.conflictOrder() {
		return false, nil
	}
	switch event.Kind {
	case "profile_put", "profile_delete":
		var content []byte
		content, err = profileContent(event)
		if err == nil {
			err = saveProfileHash(tx, event.Key, content, event.Kind == "profile_delete")
		}
	case "setting":
		err = applySetting(ctx, tx, event)
	case "secret_upsert", "secret_delete":
		if !CredentialName.MatchString(event.Key) {
			return false, domain.ErrInvalidConfig
		}
		raw, marshalErr := json.Marshal(event)
		if marshalErr != nil {
			return false, marshalErr
		}
		_, err = tx.Exec(`INSERT OR IGNORE INTO sync_candidates VALUES(?,?)`, event.Key+":"+event.conflictOrder(), raw)
		return false, err
	case "scene_reset", "scene_delete", "scene_upsert":
		_, builtin := scenes.BuiltinByID(event.Key)
		if event.Kind == "scene_reset" && !builtin || event.Kind == "scene_delete" && builtin {
			return false, domain.ErrInvalidConfig
		}
		err = applyRow(tx, "scenes", event)
	case "rule_delete", "rule_upsert":
		err = applyRow(tx, "app_style_rules", event)
	case "history_delete", "history_upsert":
		if event.Kind == "history_delete" {
			if err = redactHistory(tx, event.Key, false); err != nil {
				return false, err
			}
			audio, lookupErr := queryAudioPaths(ctx, tx, `SELECT audio_path FROM history WHERE sync_id=?`, event.Key)
			if lookupErr != nil {
				return false, lookupErr
			}
			*paths = append(*paths, audio...)
		}
		err = applyRow(tx, "history", event)
		if err == nil && event.Kind == "history_upsert" {
			_, err = tx.Exec(`UPDATE history SET sync_epoch=? WHERE sync_id=?`, event.Epoch, event.Key)
		}
	default:
		return false, domain.ErrInvalidConfig
	}
	if err != nil {
		return false, err
	}
	return true, remember(tx, event)
}

func applyRow(tx *sql.Tx, table string, event Event) error {
	spec := entities[table]
	if table != "scenes" && uuid.Validate(event.Key) != nil {
		return domain.ErrInvalidConfig
	}
	if event.Kind != spec.kind+"_upsert" {
		_, err := tx.Exec(`DELETE FROM `+table+` WHERE `+spec.key+`=?`, event.Key)
		return err
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(event.Data, &data); err != nil {
		return err
	}
	args := []any{event.Key}
	values := []string{"?"}
	var updates []string
	for field := range strings.SplitSeq(spec.fields, ",") {
		var value any
		switch field {
		case "created_at", "updated_at", "duration_ns", "enabled", "builtin":
			var number int64
			if err := json.Unmarshal(data[field], &number); err != nil {
				return err
			}
			value = number
		default:
			if len(data[field]) == 0 && (field == "polish_status" || field == "polish_message") {
				value = ""
				break
			}
			var text string
			if err := json.Unmarshal(data[field], &text); err != nil {
				return err
			}
			if (field == "output_message" || field == "polish_message") && text != "" {
				var msg domain.Message
				if json.Unmarshal([]byte(text), &msg) != nil {
					return domain.ErrInvalidConfig
				}
			}
			value = text
		}
		args = append(args, value)
		values = append(values, "?")
		updates = append(updates, field+"=excluded."+field)
	}
	_, err := tx.Exec(`INSERT INTO `+table+` (`+spec.key+`,`+spec.fields+`) VALUES (`+strings.Join(values, ",")+`) ON CONFLICT(`+spec.key+`) DO UPDATE SET `+strings.Join(updates, ","), args...)
	return err
}
