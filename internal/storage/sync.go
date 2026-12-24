package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/scenes"
)

var syncSchema = []string{
	`ALTER TABLE history ADD COLUMN sync_id TEXT`,
	`ALTER TABLE history ADD COLUMN origin_device_id TEXT`,
	`ALTER TABLE history ADD COLUMN updated_at INTEGER`,
	`CREATE UNIQUE INDEX history_sync ON history(sync_id)`,
	`ALTER TABLE app_style_rules ADD COLUMN sync_id TEXT`,
	`ALTER TABLE app_style_rules ADD COLUMN updated_at INTEGER`,
	`CREATE UNIQUE INDEX rules_sync ON app_style_rules(sync_id)`,
	`CREATE TABLE sync_state(device_id TEXT PRIMARY KEY,vault_id TEXT DEFAULT '',clock INTEGER DEFAULT 0,seq INTEGER DEFAULT 0,history_epoch TEXT DEFAULT '',clear_barrier TEXT DEFAULT '')`,
	`CREATE TABLE sync_outbox(seq INTEGER PRIMARY KEY,event BLOB NOT NULL)`,
	`CREATE TABLE sync_seen(device TEXT,seq INTEGER,hash TEXT,PRIMARY KEY(device,seq,hash))`,
	`CREATE TABLE sync_progress(device TEXT PRIMARY KEY, contiguous_seq INTEGER DEFAULT 0)`,
	`CREATE TABLE sync_versions(entity TEXT PRIMARY KEY,stamp TEXT,kind TEXT)`,
	`CREATE TABLE sync_credentials(name TEXT PRIMARY KEY,dirty INTEGER DEFAULT 0,pending BLOB)`,
}

func newID() string { return uuid.NewString() }

func initializeSync(tx *sql.Tx) error {
	device := newID()
	if _, err := tx.Exec(`INSERT INTO sync_state(device_id) VALUES(?)`, device); err != nil {
		return err
	}
	return backfillSync(tx)
}

func backfillSync(tx *sql.Tx) error {
	for _, table := range []string{"history", "app_style_rules"} {
		ids, err := rowIDs(tx, table+" WHERE sync_id IS NULL")
		if err != nil {
			return err
		}
		for _, id := range ids {
			if _, err = tx.Exec(`UPDATE `+table+` SET sync_id=?,updated_at=unixepoch()*1000000000 WHERE id=?`, newID(), id); err != nil {
				return err
			}
		}
	}
	_, err := tx.Exec(`UPDATE history SET origin_device_id=(SELECT device_id FROM sync_state),updated_at=created_at WHERE origin_device_id IS NULL`)
	return err
}

func rowIDs(tx *sql.Tx, table string) ([]any, error) {
	rows, err := tx.Query(`SELECT id FROM ` + table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []any
	for rows.Next() {
		var id any
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *SQLiteStore) write(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type Event struct {
	KeyID             string   `json:"key_id,omitempty"`
	Parents           []string `json:"parents,omitempty"`
	Kind, Key, Device string
	Counter           int64
	Baseline          bool            `json:",omitempty"`
	Epoch             string          `json:",omitempty"`
	Data              json.RawMessage `json:",omitempty"`
}

func (event Event) Stamp() string {
	return fmt.Sprintf("%d:%019d:%s", boolToInt(!event.Baseline), event.Counter, event.Device)
}

func (event Event) conflictOrder() string {
	return fmt.Sprintf("%s:%x", event.Stamp(), sha256.Sum256(append([]byte(event.Kind+"\x00"), event.Data...)))
}
func (event Event) entity() string {
	family, _, _ := strings.Cut(event.Kind, "_")
	return family + ":" + event.Key
}

type SyncInfo struct {
	Device, Vault string
	Keyring       string
	Rejected      bool
	Seq           int64
	Pending       int
}

func (s *SQLiteStore) SyncInfo(ctx context.Context) (info SyncInfo, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT device_id,vault_id,seq,(SELECT count(*) FROM sync_outbox),keyring,EXISTS(SELECT 1 FROM sync_rejected) FROM sync_state`).Scan(&info.Device, &info.Vault, &info.Seq, &info.Pending, &info.Keyring, &info.Rejected)
	return
}

func (s *SQLiteStore) Join(ctx context.Context, vault string) error {
	info, err := s.SyncInfo(ctx)
	if err != nil {
		return err
	}
	if info.Vault == vault {
		return nil
	}
	if vault == "" {
		return domain.ErrInvalidConfig
	}
	if !s.inMemory {
		dir, err := os.MkdirTemp(filepath.Dir(s.audioDir), "pre-sync-")
		if err != nil {
			return err
		}
		if _, err = s.db.ExecContext(ctx, `VACUUM INTO ?`, filepath.Join(dir, "restore.db")); err != nil {
			return err
		}
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE sync_state SET vault_id=?`, vault); err != nil {
			return err
		}
		if info.Vault != "" {
			return rotateWriter(tx)
		}
		settings, err := loadSettings(ctx, tx)
		if err != nil {
			return err
		}
		if err = recordSettings(tx, domain.DefaultSettings(), settings, true); err != nil {
			return err
		}
		for _, table := range []string{"history", "scenes", "app_style_rules"} {
			ids, err := rowIDs(tx, table)
			if err != nil {
				return err
			}
			for _, id := range ids {
				if err = recordRow(tx, table, id, false, true); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

type entitySpec struct{ kind, key, fields string }

var entities = map[string]entitySpec{
	"history":         {"history", "sync_id", "origin_device_id,created_at,raw_text,processed_text,language,duration_ns,mode,provider,llm_provider,bundle_id,app_name,scene_id,scene_name,output_status,output_message,polish_status,polish_message,updated_at"},
	"scenes":          {"scene", "id", "kind,name,description,prompt,builtin,updated_at"},
	"app_style_rules": {"rule", "sync_id", "bundle_id,app_name,host,scene_id,instructions,enabled,updated_at"},
}

func commitRow(tx *sql.Tx, table string, id any, deleted bool) error {
	if err := recordRow(tx, table, id, deleted, false); err != nil {
		return err
	}
	return tx.Commit()
}

func recordRow(tx *sql.Tx, table string, id any, deleted, baseline bool) error {
	spec := entities[table]
	event := Event{Kind: spec.kind + "_upsert", Baseline: baseline}
	if deleted && table == "scenes" {
		event.Key = id.(string)
	} else {
		var pairs []string
		for field := range strings.SplitSeq(spec.fields, ",") {
			pairs = append(pairs, "'"+field+"'", field)
		}
		var data string
		err := tx.QueryRow(`SELECT `+spec.key+`,json_object(`+strings.Join(pairs, ",")+`) FROM `+table+` WHERE id=?`, id).Scan(&event.Key, &data)
		if errors.Is(err, sql.ErrNoRows) {
			return domain.ErrNotFound
		}
		if err != nil {
			return err
		}
		event.Data = json.RawMessage(data)
	}
	if deleted {
		if table == "history" {
			if err := redactHistory(tx, event.Key, false); err != nil {
				return err
			}
		}
		event.Kind = spec.kind + "_delete"
		event.Data = nil
		if table == "scenes" {
			if _, ok := scenes.BuiltinByID(event.Key); ok {
				event.Kind = "scene_reset"
			}
		}
	}
	return enqueue(tx, event, nil)
}

type Seal func(Event) (json.RawMessage, error)

const MaxEventBytes = (8 << 20) - 16384
const CounterLimit = 1 << 60

func ValidCounter(counter int64) bool { return counter > 0 && counter < CounterLimit }

func enqueue(tx *sql.Tx, event Event, seal Seal) error {
	return enqueueWrapped(tx, event, seal, nil)
}

func enqueueWrapped(tx *sql.Tx, event Event, seal Seal, wrap func(Event) (Event, error)) error {
	var vault, epoch string
	if err := tx.QueryRow(`SELECT device_id,vault_id,clock+1,history_epoch FROM sync_state`).Scan(&event.Device, &vault, &event.Counter, &epoch); err != nil {
		return err
	}
	if vault == "" {
		return nil
	}
	if !ValidCounter(event.Counter) {
		return domain.ErrSyncInvalidData
	}
	if strings.HasPrefix(event.Kind, "history_") {
		event.Epoch = epoch
	}
	if event.Kind == "history_clear_all" {
		event.Epoch = event.Stamp() + ":" + event.Key
		var parents string
		if err := tx.QueryRow(`SELECT json_group_array(epoch ORDER BY epoch) FROM sync_barriers`).Scan(&parents); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(parents), &event.Parents); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE sync_barriers SET active=0`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO sync_barriers VALUES(?,1)`, event.Epoch); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE sync_state SET history_epoch=?,clear_barrier=?`, event.Epoch, event.Epoch); err != nil {
			return err
		}
	}
	if seal != nil {
		data, err := seal(event)
		if err != nil {
			return err
		}
		event.Data = data
	}
	wire := event
	if wrap != nil {
		var err error
		wire, err = wrap(event)
		if err != nil {
			return err
		}
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		return err
	}
	if len(raw) > MaxEventBytes {
		if event.Kind == "history_clear_all" {
			return domain.ErrSyncInvalidData
		}
		_, err = tx.Exec(`INSERT OR IGNORE INTO sync_rejected VALUES(?)`, event.entity())
		return err
	}
	if _, err = tx.Exec(`DELETE FROM sync_rejected WHERE entity=?`, event.entity()); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE sync_state SET clock=?,seq=seq+1`, event.Counter); err != nil {
		return err
	}
	if _, err = tx.Exec(`INSERT INTO sync_outbox SELECT seq,? FROM sync_state`, raw); err != nil {
		return err
	}
	if wrap != nil {
		return remember(tx, event)
	}
	if err = json.Unmarshal(raw, &event); err != nil {
		return err
	}
	return remember(tx, event)
}

func remember(tx *sql.Tx, event Event) error {
	_, err := tx.Exec(`INSERT OR REPLACE INTO sync_versions VALUES(?,?,?)`, event.entity(), event.conflictOrder(), event.Kind)
	return err
}

func (s *SQLiteStore) NextEvent(ctx context.Context) (seq int64, event Event, err error) {
	var raw []byte
	err = s.db.QueryRowContext(ctx, `SELECT seq,event FROM sync_outbox ORDER BY seq LIMIT 1`).Scan(&seq, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
		return
	}
	if err == nil {
		err = json.Unmarshal(raw, &event)
	}
	if err == nil && len(raw) > MaxEventBytes {
		err = s.write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO sync_rejected VALUES(?)`, event.entity()); err != nil {
				return err
			}
			event = Event{Kind: "noop", Key: "oversize", Counter: event.Counter, Device: event.Device}
			placeholder, err := json.Marshal(event)
			if err != nil {
				return err
			}
			_, err = tx.Exec(`UPDATE sync_outbox SET event=? WHERE seq=?`, placeholder, seq)
			return err
		})
	}
	return
}

func (s *SQLiteStore) RotateWriter(ctx context.Context) error {
	return s.write(ctx, rotateWriter)
}

func rotateWriter(tx *sql.Tx) error {
	var last int64
	if err := tx.QueryRow(`SELECT seq FROM sync_state`).Scan(&last); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE sync_state SET device_id=?,seq=(SELECT count(*) FROM sync_outbox)`, newID()); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE sync_outbox SET seq=-seq`); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE sync_outbox SET seq=-seq-?+(SELECT seq FROM sync_state)`, last)
	return err
}
