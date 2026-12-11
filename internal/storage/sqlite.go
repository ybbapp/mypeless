// Package storage provides SQLite-backed persistence for settings, history,
// dictionary entries, correction rules, scenes, and app style rules.
package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/ybbapp/mypeless/internal/domain"
)

var _ domain.Store = (*SQLiteStore)(nil)

// SQLiteStore implements domain.Store using modernc.org/sqlite.
type SQLiteStore struct {
	db       *sql.DB
	inMemory bool
}

// NewSQLiteStore opens or creates the SQLite database at dbPath and applies
// schema migrations. Passing ":memory:" opens an isolated in-memory database.
func NewSQLiteStore(dbPath string) (*SQLiteStore, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("%w: empty database path", domain.ErrInvalidConfig)
	}

	inMemory := isInMemoryPath(dbPath)
	if !inMemory {
		dir := filepath.Dir(dbPath)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("create database directory: %w", err)
			}
		}
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// SQLite handles concurrent writers best with a single pooled connection,
	// which is also required so ":memory:" shares one database across calls.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	store := &SQLiteStore{db: db, inMemory: inMemory}
	if err := store.configureAndMigrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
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

	return s.migrate(ctx)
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
			`CREATE TABLE IF NOT EXISTS dictionary_entries (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				word TEXT NOT NULL,
				category TEXT NOT NULL DEFAULT '',
				weight REAL NOT NULL DEFAULT 0,
				pronunciation TEXT NOT NULL DEFAULT '',
				aliases TEXT NOT NULL DEFAULT '[]',
				created_at INTEGER NOT NULL
			);`,
			`CREATE INDEX IF NOT EXISTS idx_dictionary_entries_word ON dictionary_entries(word);`,
			`CREATE TABLE IF NOT EXISTS correction_rules (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				pattern TEXT NOT NULL,
				replacement TEXT NOT NULL,
				enabled INTEGER NOT NULL DEFAULT 1,
				created_at INTEGER NOT NULL
			);`,
			`CREATE TABLE IF NOT EXISTS scenes (
				id TEXT PRIMARY KEY,
				kind TEXT NOT NULL,
				name TEXT NOT NULL,
				description TEXT NOT NULL DEFAULT '',
				prompt TEXT NOT NULL,
				dictionary_terms TEXT NOT NULL DEFAULT '[]',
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
// on a new installation.
func (s *SQLiteStore) LoadSettings(ctx context.Context) (domain.Settings, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT data FROM settings WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.DefaultSettings(), nil
	}
	if err != nil {
		return domain.Settings{}, fmt.Errorf("load settings: %w", err)
	}

	var settings domain.Settings
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return domain.Settings{}, fmt.Errorf("decode settings: %w", err)
	}
	return settings, nil
}

// SaveSettings atomically persists application settings.
func (s *SQLiteStore) SaveSettings(ctx context.Context, settings domain.Settings) error {
	encoded, err := json.Marshal(settings)
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO settings (id, data, updated_at)
		VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET data = excluded.data, updated_at = excluded.updated_at
	`, string(encoded), time.Now().UTC().UnixNano()); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("save settings: %w", err)
	}
	return tx.Commit()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
