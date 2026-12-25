package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/scenes"
)

// ListScenes returns all built-in scenes (with any stored customizations applied)
// followed by custom scenes.
func (s *SQLiteStore) ListScenes(ctx context.Context) ([]domain.Scene, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, kind, name, description, prompt, builtin, updated_at
		FROM scenes
		ORDER BY updated_at ASC, id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list scenes: %w", err)
	}
	defer rows.Close()

	overrides := make(map[string]domain.Scene)
	customs := make([]domain.Scene, 0)
	for rows.Next() {
		sc, err := scanScene(rows)
		if err != nil {
			return nil, err
		}
		if _, isBuiltin := scenes.BuiltinByID(sc.ID); isBuiltin {
			sc.Builtin = true
			overrides[sc.ID] = sc
		} else {
			customs = append(customs, sc)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	builtins := scenes.Builtins()
	result := make([]domain.Scene, 0, len(builtins)+len(customs))
	for _, b := range builtins {
		if ov, ok := overrides[b.ID]; ok {
			result = append(result, ov)
		} else {
			result = append(result, b)
		}
	}
	result = append(result, customs...)
	return result, nil
}

// GetScene returns a scene by ID (including built-ins) or domain.ErrNotFound.
func (s *SQLiteStore) GetScene(ctx context.Context, id string) (domain.Scene, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return domain.Scene{}, domain.ErrNotFound
	}

	row := s.db.QueryRowContext(ctx, `
		SELECT id, kind, name, description, prompt, builtin, updated_at
		FROM scenes
		WHERE id = ?
	`, id)
	sc, err := scanScene(row)
	if err == nil {
		if _, isBuiltin := scenes.BuiltinByID(sc.ID); isBuiltin {
			sc.Builtin = true
		}
		return sc, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return domain.Scene{}, fmt.Errorf("get scene: %w", err)
	}

	if b, ok := scenes.BuiltinByID(id); ok {
		return b, nil
	}
	return domain.Scene{}, domain.ErrNotFound
}

// SaveScene creates a new custom scene when scene.ID is empty, or updates an
// existing custom or built-in scene for a known ID.
func (s *SQLiteStore) SaveScene(ctx context.Context, scene domain.Scene) (domain.Scene, error) {
	scene.ID = strings.TrimSpace(scene.ID)
	scene.Name = strings.TrimSpace(scene.Name)
	scene.Description = strings.TrimSpace(scene.Description)
	if scene.Name == "" || strings.TrimSpace(scene.Prompt) == "" {
		return domain.Scene{}, fmt.Errorf("%w: scene name and prompt are required", domain.ErrInvalidConfig)
	}

	now := time.Now().UTC()
	scene.UpdatedAt = now

	if scene.ID == "" {
		scene.ID = newSceneID()
		scene.Builtin = false
		if scene.Kind == "" {
			scene.Kind = domain.SceneCustom
		}
	} else if builtinDef, isBuiltin := scenes.BuiltinByID(scene.ID); isBuiltin {
		scene.Builtin = true
		if scene.Kind == "" {
			scene.Kind = builtinDef.Kind
		}
	} else {
		var existing int
		err := s.db.QueryRowContext(ctx, `SELECT 1 FROM scenes WHERE id = ?`, scene.ID).Scan(&existing)
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Scene{}, domain.ErrNotFound
		}
		if err != nil {
			return domain.Scene{}, fmt.Errorf("check existing scene: %w", err)
		}
		scene.Builtin = false
		if scene.Kind == "" {
			scene.Kind = domain.SceneCustom
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Scene{}, err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO scenes (id, kind, name, description, prompt, builtin, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			kind = excluded.kind,
			name = excluded.name,
			description = excluded.description,
			prompt = excluded.prompt,
			builtin = excluded.builtin,
			updated_at = excluded.updated_at
	`,
		scene.ID,
		string(scene.Kind),
		scene.Name,
		scene.Description,
		scene.Prompt,
		boolToInt(scene.Builtin),
		now.UnixNano(),
	)
	if err != nil {
		return domain.Scene{}, fmt.Errorf("save scene: %w", err)
	}
	return scene, commitRow(tx, "scenes", scene.ID, false)
}

// DeleteScene deletes a custom scene. Built-in scenes cannot be permanently
// deleted: if customized, deleting removes the override and restores default;
// otherwise an ErrInvalidConfig error is returned.
func (s *SQLiteStore) DeleteScene(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return domain.ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM scenes WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete scene: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		if _, builtin := scenes.BuiltinByID(id); builtin {
			return domain.ErrInvalidConfig
		}
		return domain.ErrNotFound
	}
	return commitRow(tx, "scenes", id, true)
}

// ListAppStyleRules returns all app style rules ordered by ID.
func (s *SQLiteStore) ListAppStyleRules(ctx context.Context) ([]domain.AppStyleRule, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, bundle_id, app_name, host, scene_id, instructions, enabled
		FROM app_style_rules
		ORDER BY updated_at DESC, sync_id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list app style rules: %w", err)
	}
	defer rows.Close()

	rules := make([]domain.AppStyleRule, 0)
	for rows.Next() {
		r, err := scanAppStyleRule(rows)
		if err != nil {
			return nil, err
		}
		rules = append(rules, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return rules, nil
}

// GetAppStyleRule returns an app style rule by ID or domain.ErrNotFound.
func (s *SQLiteStore) GetAppStyleRule(ctx context.Context, id int64) (domain.AppStyleRule, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, bundle_id, app_name, host, scene_id, instructions, enabled
		FROM app_style_rules
		WHERE id = ?
	`, id)
	rule, err := scanAppStyleRule(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.AppStyleRule{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.AppStyleRule{}, fmt.Errorf("get app style rule: %w", err)
	}
	return rule, nil
}

// SaveAppStyleRule creates a rule when ID == 0 or updates an existing rule.
func (s *SQLiteStore) SaveAppStyleRule(ctx context.Context, rule domain.AppStyleRule) (domain.AppStyleRule, error) {
	rule.BundleID = strings.TrimSpace(rule.BundleID)
	rule.AppName = strings.TrimSpace(rule.AppName)
	rawHost := strings.TrimSpace(rule.Host)
	rule.Host = scenes.NormalizeHost(rawHost)
	if rawHost != "" && rule.Host == "" {
		return domain.AppStyleRule{}, fmt.Errorf("%w: invalid host %q", domain.ErrInvalidConfig, rawHost)
	}
	rule.SceneID = strings.TrimSpace(rule.SceneID)
	rule.Instructions = strings.TrimSpace(rule.Instructions)
	if rule.BundleID == "" && rule.AppName == "" && rule.Host == "" {
		return domain.AppStyleRule{}, fmt.Errorf("%w: bundleId, appName, or host is required", domain.ErrInvalidConfig)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.AppStyleRule{}, err
	}
	defer tx.Rollback()
	if rule.ID == 0 {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO app_style_rules (sync_id,updated_at,bundle_id, app_name, host, scene_id, instructions, enabled)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`, newID(), time.Now().UnixNano(), rule.BundleID, rule.AppName, rule.Host, rule.SceneID, rule.Instructions, boolToInt(rule.Enabled))
		if err != nil {
			return domain.AppStyleRule{}, fmt.Errorf("create app style rule: %w", err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return domain.AppStyleRule{}, err
		}
		rule.ID = id
		return rule, commitRow(tx, "app_style_rules", id, false)
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE app_style_rules
		SET updated_at=?,bundle_id = ?, app_name = ?, host = ?, scene_id = ?, instructions = ?, enabled = ?
		WHERE id = ?
	`, time.Now().UnixNano(), rule.BundleID, rule.AppName, rule.Host, rule.SceneID, rule.Instructions, boolToInt(rule.Enabled), rule.ID)
	if err != nil {
		return domain.AppStyleRule{}, fmt.Errorf("update app style rule: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return domain.AppStyleRule{}, err
	}
	if affected == 0 {
		return domain.AppStyleRule{}, domain.ErrNotFound
	}
	return rule, commitRow(tx, "app_style_rules", rule.ID, false)
}

// DeleteAppStyleRule deletes an app style rule by ID or returns domain.ErrNotFound.
func (s *SQLiteStore) DeleteAppStyleRule(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = recordRow(tx, "app_style_rules", id, true, false); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM app_style_rules WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete app style rule: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return domain.ErrNotFound
	}
	return tx.Commit()
}

func scanScene(row rowScanner) (domain.Scene, error) {
	var sc domain.Scene
	var kind string
	var builtin int
	var updatedAtNs int64

	if err := row.Scan(
		&sc.ID,
		&kind,
		&sc.Name,
		&sc.Description,
		&sc.Prompt,
		&builtin,
		&updatedAtNs,
	); err != nil {
		return domain.Scene{}, err
	}
	sc.Kind = domain.SceneKind(kind)
	sc.Builtin = builtin != 0
	sc.UpdatedAt = time.Unix(0, updatedAtNs).UTC()
	return sc, nil
}

func scanAppStyleRule(row rowScanner) (domain.AppStyleRule, error) {
	var rule domain.AppStyleRule
	var enabled int
	if err := row.Scan(&rule.ID, &rule.BundleID, &rule.AppName, &rule.Host, &rule.SceneID, &rule.Instructions, &enabled); err != nil {
		return domain.AppStyleRule{}, err
	}
	rule.Enabled = enabled != 0
	return rule, nil
}

func newSceneID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("custom-%d", time.Now().UTC().UnixNano())
	}
	return "custom-" + hex.EncodeToString(buf[:])
}
