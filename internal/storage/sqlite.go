// Package storage provides SQLite-backed persistence for settings, history,
// dictionary entries, correction rules, scenes, and app style rules.
package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
)

var _ domain.Store = (*SQLiteStore)(nil)

// SQLiteStore implements domain.Store using modernc.org/sqlite.
type SQLiteStore struct {
	historyPublish sync.Mutex
	db             *sql.DB
	inMemory       bool
	audioDir       string
}

// OpenReadOnly opens an existing database for inspection. In particular it
// never runs the desktop's migrations, history backfill or sync setup.
func OpenReadOnly(ctx context.Context, path string) (*SQLiteStore, error) {
	return openExisting(ctx, path, "ro")
}

func openExisting(ctx context.Context, path, mode string) (*SQLiteStore, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: "mode=" + mode}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &SQLiteStore{db: db}, nil
}

// CurrentSchema guards offline edits against a different desktop version.
func (s *SQLiteStore) CurrentSchema(ctx context.Context) (bool, error) {
	var version int
	err := s.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&version)
	return version == migrations[len(migrations)-1].version, err
}

// SaveOfflineSettings checks for concurrent changes inside the transaction.
// It must not migrate a different release's DB or run startup maintenance.
func SaveOfflineSettings(ctx context.Context, path string, before, next domain.Settings) error {
	s, err := openExisting(ctx, path, "rw")
	if err != nil {
		return err
	}
	defer s.Close()
	if current, err := s.CurrentSchema(ctx); err != nil {
		return err
	} else if !current {
		return domain.ErrInvalidConfig
	}
	return s.saveChecked(ctx, &before, next)
}

// NewSQLiteStore opens or creates the SQLite database at dbPath and applies
// schema migrations. Passing ":memory:" opens an isolated in-memory database.
func NewSQLiteStore(dbPath string) (*SQLiteStore, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("%w: empty database path", domain.ErrInvalidConfig)
	}

	inMemory := isInMemoryPath(dbPath)
	audioDir := ""
	if !inMemory {
		dir := filepath.Dir(dbPath)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("create database directory: %w", err)
			}
		}
		audioDir = filepath.Join(dir, "audio")
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// SQLite handles concurrent writers best with a single pooled connection,
	// which is also required so ":memory:" shares one database across calls.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	store := &SQLiteStore{db: db, inMemory: inMemory, audioDir: audioDir}
	if err := store.configureAndMigrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

// AudioDir returns the sibling directory managed for archived history audio,
// or an empty string for an in-memory database.
func (s *SQLiteStore) AudioDir() string {
	if s == nil {
		return ""
	}
	return s.audioDir
}

// Close closes the underlying SQLite database handle.
func (s *SQLiteStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func isInMemoryPath(dbPath string) bool {
	trimmed := strings.TrimSpace(dbPath)
	return trimmed == ":memory:" || strings.Contains(trimmed, "mode=memory")
}

func (s *SQLiteStore) configureAndMigrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, "PRAGMA foreign_keys = ON;"); err != nil {
		return fmt.Errorf("enable foreign keys: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, "PRAGMA busy_timeout = 5000;"); err != nil {
		return fmt.Errorf("set busy timeout: %w", err)
	}
	if !s.inMemory {
		if _, err := s.db.ExecContext(ctx, "PRAGMA journal_mode = WAL;"); err != nil {
			return fmt.Errorf("enable WAL mode: %w", err)
		}
		if _, err := s.db.ExecContext(ctx, "PRAGMA synchronous = NORMAL;"); err != nil {
			return fmt.Errorf("set synchronous mode: %w", err)
		}
	}

	if err := s.migrate(ctx); err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := migrateProviderSettings(ctx, tx); err != nil {
			return err
		}
		return backfillSync(tx)
	})
}

type migration struct {
	version int
	stmts   []string
}

var migrations = []migration{
	{
		version: 1,
		stmts: []string{
			`CREATE TABLE IF NOT EXISTS settings (
				id INTEGER PRIMARY KEY CHECK (id = 1),
				data TEXT NOT NULL,
				updated_at INTEGER NOT NULL
			);`,
			`CREATE TABLE IF NOT EXISTS history (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				created_at INTEGER NOT NULL,
				raw_text TEXT NOT NULL,
				processed_text TEXT NOT NULL,
				language TEXT NOT NULL DEFAULT '',
				duration_ns INTEGER NOT NULL DEFAULT 0,
				mode TEXT NOT NULL DEFAULT '',
				provider TEXT NOT NULL DEFAULT '',
				llm_provider TEXT NOT NULL DEFAULT '',
				bundle_id TEXT NOT NULL DEFAULT '',
				app_name TEXT NOT NULL DEFAULT '',
				scene_id TEXT NOT NULL DEFAULT '',
				scene_name TEXT NOT NULL DEFAULT '',
				output_status TEXT NOT NULL DEFAULT '',
				output_message TEXT NOT NULL DEFAULT ''
			);`,
			`CREATE INDEX IF NOT EXISTS idx_history_created_id ON history(created_at DESC, id DESC);`,
			`CREATE TABLE IF NOT EXISTS scenes (
				id TEXT PRIMARY KEY,
				kind TEXT NOT NULL,
				name TEXT NOT NULL,
				description TEXT NOT NULL DEFAULT '',
				prompt TEXT NOT NULL,
				builtin INTEGER NOT NULL DEFAULT 0,
				updated_at INTEGER NOT NULL
			);`,
			`CREATE TABLE IF NOT EXISTS app_style_rules (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				bundle_id TEXT NOT NULL DEFAULT '',
				app_name TEXT NOT NULL DEFAULT '',
				scene_id TEXT NOT NULL DEFAULT '',
				instructions TEXT NOT NULL DEFAULT '',
				enabled INTEGER NOT NULL DEFAULT 1
			);`,
			`CREATE INDEX IF NOT EXISTS idx_app_style_rules_bundle ON app_style_rules(bundle_id);`,
		},
	},
	{
		version: 2,
		stmts: []string{
			`ALTER TABLE history ADD COLUMN audio_path TEXT NOT NULL DEFAULT '';`,
		},
	},
	{version: 3, stmts: syncSchema},
	{version: 4, stmts: []string{
		`CREATE TABLE sync_approved_endpoints(kind TEXT,provider TEXT,address TEXT,slot TEXT,PRIMARY KEY(kind,provider,address,slot))`,
		`CREATE TABLE sync_deferred_events(epoch TEXT,id TEXT PRIMARY KEY,event BLOB)`,
		`CREATE TABLE sync_barriers(epoch TEXT PRIMARY KEY,active INTEGER)`,
		`INSERT INTO sync_barriers SELECT history_epoch,1 FROM sync_state WHERE history_epoch!=''`,
		`ALTER TABLE history ADD COLUMN sync_epoch TEXT DEFAULT ''`,
		`UPDATE history SET sync_epoch=(SELECT history_epoch FROM sync_state)`,
		`CREATE TABLE sync_candidates(id TEXT PRIMARY KEY,event BLOB)`,
		`CREATE TABLE sync_credential_intents(name TEXT PRIMARY KEY,previous BLOB NOT NULL)`,
		`ALTER TABLE sync_state ADD COLUMN keyring TEXT`,
		`UPDATE sync_state SET keyring=device_id`,
		`ALTER TABLE sync_credentials ADD COLUMN key_id TEXT DEFAULT ''`,
		`CREATE TABLE sync_rejected(entity TEXT PRIMARY KEY)`,
	}},
	{version: 5, stmts: []string{
		`CREATE TABLE IF NOT EXISTS sync_profile_files(rel_path TEXT PRIMARY KEY, sha256 TEXT NOT NULL DEFAULT '', deleted INTEGER NOT NULL DEFAULT 0)`,
	}},
	{version: 6, stmts: usageSchema},
	{version: 7}, // Historical mode backfill superseded by migrateProviderSettings.
	{
		version: 8,
		stmts: []string{
			`ALTER TABLE history ADD COLUMN polish_status TEXT NOT NULL DEFAULT '';`,
			`ALTER TABLE history ADD COLUMN polish_message TEXT NOT NULL DEFAULT '';`,
		},
	},
	{version: 9, stmts: harnessSchema},
	{
		version: 10,
		stmts: []string{
			`ALTER TABLE app_style_rules ADD COLUMN host TEXT NOT NULL DEFAULT '';`,
		},
	},
}

func (s *SQLiteStore) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			applied_at INTEGER NOT NULL
		);
	`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	for _, m := range migrations {
		var exists int
		err := s.db.QueryRowContext(ctx, `SELECT 1 FROM schema_migrations WHERE version = ?`, m.version).Scan(&exists)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("check migration %d: %w", m.version, err)
		}

		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin migration %d: %w", m.version, err)
		}
		for _, stmt := range m.stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("apply migration %d: %w", m.version, err)
			}
		}
		if m.version == 3 {
			if err := initializeSync(tx); err != nil {
				tx.Rollback()
				return err
			}
		}
		if m.version == 4 {
			settings, loadErr := loadSettings(ctx, tx)
			if loadErr != nil {
				tx.Rollback()
				return loadErr
			}
			if err = approveEndpoints(tx, domain.Settings{}, settings); err != nil {
				tx.Rollback()
				return err
			}
			if _, err = tx.Exec(`DELETE FROM sync_approved_endpoints WHERE EXISTS (SELECT 1 FROM sync_versions WHERE entity='setting:'||sync_approved_endpoints.kind AND instr(stamp,(SELECT device_id FROM sync_state))=0)`); err != nil {
				tx.Rollback()
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, m.version, time.Now().UTC().UnixNano()); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record migration %d: %w", m.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %d: %w", m.version, err)
		}
	}
	return nil
}

// LoadSettings returns stored application settings, or domain.DefaultSettings()
// on a new installation. The default language stays English so tests stay
// deterministic; the desktop process applies the system language only when
// HasSettings reports that nothing has been saved.
func (s *SQLiteStore) LoadSettings(ctx context.Context) (domain.Settings, error) {
	return loadSettings(ctx, s.db)
}

// HasSettings reports whether a settings row has been saved. A new
// installation is false even though LoadSettings returns DefaultSettings.
func (s *SQLiteStore) HasSettings(ctx context.Context) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM settings WHERE id = 1`).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("settings exist: %w", err)
	}
	return n > 0, nil
}

func loadSettings(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (domain.Settings, error) {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT data FROM settings WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		settings := domain.DefaultSettings()
		if buildinfo.IsBeta() {
			settings.GlobalDictation = domain.IntentLater
			settings.Sync.Enabled = os.Getenv("MYPELESS_SYNC_DIR") != ""
		}
		return settings, nil
	}
	if err != nil {
		return domain.Settings{}, fmt.Errorf("load settings: %w", err)
	}

	var settings domain.Settings
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return domain.Settings{}, fmt.Errorf("decode settings: %w", err)
	}
	detachMissingProfiles(&settings)
	if err := settings.ResolveProviders(); err != nil {
		return domain.Settings{}, fmt.Errorf("resolve providers: %w", err)
	}
	settings.Hotkeys.Bindings = slices.DeleteFunc(settings.Hotkeys.Bindings, func(binding domain.HotkeyBinding) bool {
		return binding.Mode == "ask"
	})
	return settings, nil
}

// SaveSettings atomically persists application settings.
func (s *SQLiteStore) SaveSettings(ctx context.Context, settings domain.Settings) error {
	return s.saveChecked(ctx, nil, settings)
}

func (s *SQLiteStore) saveChecked(ctx context.Context, expected *domain.Settings, settings domain.Settings) error {
	if err := settings.ResolveProviders(); err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		prev, err := loadSettings(ctx, tx)
		if err != nil {
			return err
		}
		if expected != nil && !reflect.DeepEqual(prev, *expected) {
			return domain.ErrBusy
		}
		if err = recordSettings(tx, prev, settings, false); err != nil {
			return err
		}
		// A locally saved profile can be tested before it becomes the active route.
		if !reflect.DeepEqual(prev.Providers, settings.Providers) {
			for _, p := range settings.Providers {
				if !p.Enabled || slices.ContainsFunc(prev.Providers, func(old domain.ProviderProfile) bool { return reflect.DeepEqual(old, p) }) {
					continue
				}
				var route domain.Settings
				if slices.Contains(p.Capabilities, "stt") {
					route.STT, err = settings.ResolveSTT(domain.STTConfig{ProviderID: p.ID})
					if err != nil {
						return err
					}
				}
				if slices.Contains(p.Capabilities, "llm") {
					route.LLM, err = settings.ResolveLLM(domain.LLMConfig{ProviderID: p.ID})
					if err != nil {
						return err
					}
				}
				if err = approveEndpoints(tx, domain.Settings{}, route); err != nil {
					return err
				}
			}
		}
		if err = approveEndpoints(tx, prev, settings); err != nil {
			return err
		}
		return saveSettings(ctx, tx, settings)
	})
}

func saveSettings(ctx context.Context, tx *sql.Tx, settings domain.Settings) error {
	encoded, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO settings (id, data, updated_at)
		VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET data = excluded.data, updated_at = excluded.updated_at
	`, string(encoded), time.Now().UTC().UnixNano()); err != nil {
		return fmt.Errorf("save settings: %w", err)
	}
	return nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
