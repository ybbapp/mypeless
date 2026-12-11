package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/dictionary"
	"github.com/ybbapp/mypeless/internal/domain"
)

// ListDictionary returns all stored dictionary entries ordered by ID.
func (s *SQLiteStore) ListDictionary(ctx context.Context) ([]domain.DictionaryEntry, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, word, category, weight, pronunciation, aliases
		FROM dictionary_entries
		ORDER BY id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list dictionary: %w", err)
	}
	defer rows.Close()

	entries := make([]domain.DictionaryEntry, 0)
	for rows.Next() {
		entry, err := scanDictionaryEntry(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

// GetDictionaryEntry returns a dictionary entry by ID or domain.ErrNotFound.
func (s *SQLiteStore) GetDictionaryEntry(ctx context.Context, id int64) (domain.DictionaryEntry, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, word, category, weight, pronunciation, aliases
		FROM dictionary_entries
		WHERE id = ?
	`, id)
	entry, err := scanDictionaryEntry(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.DictionaryEntry{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.DictionaryEntry{}, fmt.Errorf("get dictionary entry: %w", err)
	}
	return entry, nil
}

// CreateDictionaryEntry creates a new dictionary entry.
func (s *SQLiteStore) CreateDictionaryEntry(ctx context.Context, entry domain.DictionaryEntry) (domain.DictionaryEntry, error) {
	entry.Word = strings.TrimSpace(entry.Word)
	entry.Category = strings.TrimSpace(entry.Category)
	entry.Pronunciation = strings.TrimSpace(entry.Pronunciation)
	if entry.Word == "" {
		return domain.DictionaryEntry{}, fmt.Errorf("%w: word is required", domain.ErrInvalidConfig)
	}
	if entry.Weight < 0 {
		return domain.DictionaryEntry{}, fmt.Errorf("%w: weight must be non-negative", domain.ErrInvalidConfig)
	}

	aliasesJSON, err := encodeStringSlice(entry.Aliases)
	if err != nil {
		return domain.DictionaryEntry{}, err
	}

	res, err := s.db.ExecContext(ctx, `
		INSERT INTO dictionary_entries (word, category, weight, pronunciation, aliases, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`, entry.Word, entry.Category, entry.Weight, entry.Pronunciation, aliasesJSON, time.Now().UTC().UnixNano())
	if err != nil {
		return domain.DictionaryEntry{}, fmt.Errorf("create dictionary entry: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return domain.DictionaryEntry{}, err
	}
	entry.ID = id
	return entry, nil
}

// UpdateDictionaryEntry updates an existing dictionary entry or returns domain.ErrNotFound.
func (s *SQLiteStore) UpdateDictionaryEntry(ctx context.Context, entry domain.DictionaryEntry) (domain.DictionaryEntry, error) {
	entry.Word = strings.TrimSpace(entry.Word)
	entry.Category = strings.TrimSpace(entry.Category)
	entry.Pronunciation = strings.TrimSpace(entry.Pronunciation)
	if entry.Word == "" {
		return domain.DictionaryEntry{}, fmt.Errorf("%w: word is required", domain.ErrInvalidConfig)
	}
	if entry.Weight < 0 {
		return domain.DictionaryEntry{}, fmt.Errorf("%w: weight must be non-negative", domain.ErrInvalidConfig)
	}

	aliasesJSON, err := encodeStringSlice(entry.Aliases)
	if err != nil {
		return domain.DictionaryEntry{}, err
	}

	res, err := s.db.ExecContext(ctx, `
		UPDATE dictionary_entries
		SET word = ?, category = ?, weight = ?, pronunciation = ?, aliases = ?
		WHERE id = ?
	`, entry.Word, entry.Category, entry.Weight, entry.Pronunciation, aliasesJSON, entry.ID)
	if err != nil {
		return domain.DictionaryEntry{}, fmt.Errorf("update dictionary entry: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return domain.DictionaryEntry{}, err
	}
	if affected == 0 {
		return domain.DictionaryEntry{}, domain.ErrNotFound
	}
	return entry, nil
}

// DeleteDictionaryEntry deletes a dictionary entry by ID or returns domain.ErrNotFound.
func (s *SQLiteStore) DeleteDictionaryEntry(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM dictionary_entries WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete dictionary entry: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// ListCorrections returns all stored correction rules ordered by ID.
func (s *SQLiteStore) ListCorrections(ctx context.Context) ([]domain.CorrectionRule, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, pattern, replacement, enabled
		FROM correction_rules
		ORDER BY id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list corrections: %w", err)
	}
	defer rows.Close()

	rules := make([]domain.CorrectionRule, 0)
	for rows.Next() {
		rule, err := scanCorrectionRule(rows)
		if err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return rules, nil
}

// GetCorrection returns a correction rule by ID or domain.ErrNotFound.
func (s *SQLiteStore) GetCorrection(ctx context.Context, id int64) (domain.CorrectionRule, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, pattern, replacement, enabled
		FROM correction_rules
		WHERE id = ?
	`, id)
	rule, err := scanCorrectionRule(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.CorrectionRule{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.CorrectionRule{}, fmt.Errorf("get correction: %w", err)
	}
	return rule, nil
}

// CreateCorrection creates a new correction rule.
func (s *SQLiteStore) CreateCorrection(ctx context.Context, rule domain.CorrectionRule) (domain.CorrectionRule, error) {
	rule.Pattern = strings.TrimSpace(rule.Pattern)
	rule.Replacement = strings.TrimSpace(rule.Replacement)
	if rule.Pattern == "" || rule.Replacement == "" {
		return domain.CorrectionRule{}, fmt.Errorf("%w: pattern and replacement are required", domain.ErrInvalidConfig)
	}

	res, err := s.db.ExecContext(ctx, `
		INSERT INTO correction_rules (pattern, replacement, enabled, created_at)
		VALUES (?, ?, ?, ?)
	`, rule.Pattern, rule.Replacement, boolToInt(rule.Enabled), time.Now().UTC().UnixNano())
	if err != nil {
		return domain.CorrectionRule{}, fmt.Errorf("create correction: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return domain.CorrectionRule{}, err
	}
	rule.ID = id
	return rule, nil
}

// UpdateCorrection updates an existing correction rule or returns domain.ErrNotFound.
func (s *SQLiteStore) UpdateCorrection(ctx context.Context, rule domain.CorrectionRule) (domain.CorrectionRule, error) {
	rule.Pattern = strings.TrimSpace(rule.Pattern)
	rule.Replacement = strings.TrimSpace(rule.Replacement)
	if rule.Pattern == "" || rule.Replacement == "" {
		return domain.CorrectionRule{}, fmt.Errorf("%w: pattern and replacement are required", domain.ErrInvalidConfig)
	}

	res, err := s.db.ExecContext(ctx, `
		UPDATE correction_rules
		SET pattern = ?, replacement = ?, enabled = ?
		WHERE id = ?
	`, rule.Pattern, rule.Replacement, boolToInt(rule.Enabled), rule.ID)
	if err != nil {
		return domain.CorrectionRule{}, fmt.Errorf("update correction: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return domain.CorrectionRule{}, err
	}
	if affected == 0 {
		return domain.CorrectionRule{}, domain.ErrNotFound
	}
	return rule, nil
}

// DeleteCorrection deletes a correction rule by ID or returns domain.ErrNotFound.
func (s *SQLiteStore) DeleteCorrection(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM correction_rules WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete correction: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return domain.ErrNotFound
	}
	return nil
}

// ImportDictionary parses and validates a dictionary payload, deduplicating
// against stored entries. When preview is false, accepted items are persisted atomically.
func (s *SQLiteStore) ImportDictionary(ctx context.Context, format domain.DictionaryFormat, src io.Reader, preview bool) (domain.DictionaryImportReport, error) {
	existingWords, err := s.ListDictionary(ctx)
	if err != nil {
		return domain.DictionaryImportReport{}, err
	}
	existingCorrections, err := s.ListCorrections(ctx)
	if err != nil {
		return domain.DictionaryImportReport{}, err
	}

	existing := domain.DictionaryFile{
		Version:     1,
		Words:       existingWords,
		Corrections: existingCorrections,
	}

	imported, err := dictionary.ImportAgainst(format, src, existing)
	if err != nil {
		return domain.DictionaryImportReport{}, err
	}

	if preview || (len(imported.File.Words) == 0 && len(imported.File.Corrections) == 0) {
		return imported.Report, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.DictionaryImportReport{}, err
	}

	now := time.Now().UTC().UnixNano()
	for _, entry := range imported.File.Words {
		aliasesJSON, err := encodeStringSlice(entry.Aliases)
		if err != nil {
			_ = tx.Rollback()
			return domain.DictionaryImportReport{}, err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO dictionary_entries (word, category, weight, pronunciation, aliases, created_at)
			VALUES (?, ?, ?, ?, ?, ?)
		`, entry.Word, entry.Category, entry.Weight, entry.Pronunciation, aliasesJSON, now); err != nil {
			_ = tx.Rollback()
			return domain.DictionaryImportReport{}, fmt.Errorf("insert imported word: %w", err)
		}
	}

	for _, rule := range imported.File.Corrections {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO correction_rules (pattern, replacement, enabled, created_at)
			VALUES (?, ?, ?, ?)
		`, rule.Pattern, rule.Replacement, boolToInt(rule.Enabled), now); err != nil {
			_ = tx.Rollback()
			return domain.DictionaryImportReport{}, fmt.Errorf("insert imported correction: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return domain.DictionaryImportReport{}, err
	}
	return imported.Report, nil
}

// ExportDictionary writes all stored words and corrections to dst in the requested format.
func (s *SQLiteStore) ExportDictionary(ctx context.Context, format domain.DictionaryFormat, dst io.Writer) error {
	words, err := s.ListDictionary(ctx)
	if err != nil {
		return err
	}
	corrections, err := s.ListCorrections(ctx)
	if err != nil {
		return err
	}
	return dictionary.Export(format, domain.DictionaryFile{
		Version:     1,
		Words:       words,
		Corrections: corrections,
	}, dst)
}

func scanDictionaryEntry(row rowScanner) (domain.DictionaryEntry, error) {
	var entry domain.DictionaryEntry
	var aliasesJSON string
	if err := row.Scan(
		&entry.ID,
		&entry.Word,
		&entry.Category,
		&entry.Weight,
		&entry.Pronunciation,
		&aliasesJSON,
	); err != nil {
		return domain.DictionaryEntry{}, err
	}
	if aliasesJSON != "" {
		if err := json.Unmarshal([]byte(aliasesJSON), &entry.Aliases); err != nil {
			return domain.DictionaryEntry{}, fmt.Errorf("decode aliases: %w", err)
		}
	}
	return entry, nil
}

func scanCorrectionRule(row rowScanner) (domain.CorrectionRule, error) {
	var rule domain.CorrectionRule
	var enabled int
	if err := row.Scan(&rule.ID, &rule.Pattern, &rule.Replacement, &enabled); err != nil {
		return domain.CorrectionRule{}, err
	}
	rule.Enabled = enabled != 0
	return rule, nil
}

func encodeStringSlice(items []string) (string, error) {
	if len(items) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
