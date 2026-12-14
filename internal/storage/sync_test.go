package storage

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"github.com/ybbapp/mypeless/internal/domain"
)

func checkSync(test *testing.T, err error) {
	test.Helper()
	if err != nil {
		test.Fatal(err)
	}
}

func TestSyncUpgrade(test *testing.T) {
	for _, version := range []int{1, 2} {
		test.Run(strconv.Itoa(version), func(test *testing.T) {
			ctx := test.Context()
			path := filepath.Join(test.TempDir(), "old.db")
			db, err := sql.Open("sqlite", path)
			checkSync(test, err)
			_, err = db.Exec(`CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY,applied_at INTEGER)`)
			checkSync(test, err)
			for _, migration := range migrations[:version] {
				for _, stmt := range migration.stmts {
					_, err = db.Exec(stmt)
					checkSync(test, err)
				}
				_, err = db.Exec(`INSERT INTO schema_migrations VALUES(?,1)`, migration.version)
				checkSync(test, err)
			}
			_, err = db.Exec(`INSERT INTO settings VALUES(1,'{"theme":"dark"}',1);
   INSERT INTO history(created_at,raw_text,processed_text) VALUES(123,'old','old'),(456,'second','second');
   INSERT INTO app_style_rules(app_name) VALUES('Mail')`)
			checkSync(test, err)
			checkSync(test, db.Close())
			store, err := NewSQLiteStore(path)
			checkSync(test, err)
			defer store.Close()
			settings, err := store.LoadSettings(ctx)
			checkSync(test, err)
			if !settings.Sync.Enabled || settings.Theme != domain.ThemeDark {
				test.Fatal(settings)
			}
			settings.Sync.Enabled = false
			checkSync(test, store.SaveSettings(ctx, settings))
			settings, err = store.LoadSettings(ctx)
			checkSync(test, err)
			if settings.Sync.Enabled {
				test.Fatal("opt out lost")
			}
			info, err := store.SyncInfo(ctx)
			checkSync(test, err)
			var first, second, rule, origin string
			var updated int64
			checkSync(test, store.db.QueryRow(`SELECT sync_id,origin_device_id,updated_at FROM history WHERE id=1 AND raw_text='old'`).Scan(&first, &origin, &updated))
			checkSync(test, store.db.QueryRow(`SELECT sync_id FROM history WHERE id=2`).Scan(&second))
			checkSync(test, store.db.QueryRow(`SELECT sync_id FROM app_style_rules WHERE id=1 AND app_name='Mail'`).Scan(&rule))
			if origin != info.Device || first == second || updated != 123 {
				test.Fatal(first, second, origin, updated)
			}
			for _, id := range []string{origin, first, second, rule} {
				if uuid.MustParse(id).Version() != 4 {
					test.Fatal(id)
				}
			}
		})
	}
}

func TestSyncReceiveAtomicProgress(test *testing.T) {
	ctx := test.Context()
	store, err := NewSQLiteStore(":memory:")
	checkSync(test, err)
	defer store.Close()
	checkSync(test, store.Join(ctx, newID()))
	device := newID()
	event := Event{Kind: "setting", Key: "theme", Counter: 2, Device: device, Data: json.RawMessage(`"dark"`)}
	applied, err := store.Receive(ctx, device, 2, "second", event, false)
	checkSync(test, err)
	if !applied {
		test.Fatal("not applied")
	}
	applied, err = store.Receive(ctx, device, 2, "second", event, false)
	checkSync(test, err)
	if applied {
		test.Fatal("duplicate")
	}
	event.Counter = 200
	event.Data = json.RawMessage(`[]`)
	if _, err = store.Receive(ctx, device, 1, "bad", event, false); err == nil {
		test.Fatal("bad event accepted")
	}
	var clock, watermark int64
	checkSync(test, store.db.QueryRow(`SELECT clock,contiguous_seq FROM sync_state,sync_progress WHERE device=?`, device).Scan(&clock, &watermark))
	if clock != 2 || watermark != 0 {
		test.Fatal(clock, watermark)
	}
	event.Counter = 1
	event.Data = json.RawMessage(`"light"`)
	_, err = store.Receive(ctx, device, 1, "first", event, false)
	checkSync(test, err)
	checkSync(test, store.db.QueryRow(`SELECT contiguous_seq FROM sync_progress WHERE device=?`, device).Scan(&watermark))
	if watermark != 2 {
		test.Fatal(watermark)
	}
	settings, err := store.LoadSettings(ctx)
	checkSync(test, err)
	info, err := store.SyncInfo(ctx)
	checkSync(test, err)
	if settings.Theme != domain.ThemeDark || info.Pending != 0 {
		test.Fatal(settings, info)
	}
	_, err = store.db.Exec(`CREATE TRIGGER fail_outbox BEFORE INSERT ON sync_outbox BEGIN SELECT RAISE(ABORT,'full'); END`)
	checkSync(test, err)
	if _, err = store.CreateHistory(ctx, domain.HistoryEntry{RawText: "rollback"}); err == nil {
		test.Fatal("missing rollback")
	}
	page, err := store.SearchHistory(ctx, domain.HistoryQuery{})
	checkSync(test, err)
	if page.Total != 0 {
		test.Fatal(page)
	}
}
