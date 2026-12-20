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
	"unicode"

	"github.com/ybbapp/mypeless/internal/domain"
)

const defaultHistoryLimit = 50

// CreateHistory inserts a history entry and returns it with the assigned ID.
func (s *SQLiteStore) CreateHistory(ctx context.Context, entry domain.HistoryEntry) (domain.HistoryEntry, error) {
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}
	msgJSON, err := encodeMessage(entry.OutputMessage)
	if err != nil {
		return domain.HistoryEntry{}, err
	}
	polishMsgJSON, err := encodeMessage(entry.PolishMessage)
	if err != nil {
		return domain.HistoryEntry{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.HistoryEntry{}, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `
		INSERT INTO history (
			sync_id,origin_device_id,sync_epoch,updated_at,
			created_at, raw_text, processed_text, language, duration_ns,
			mode, provider, llm_provider, bundle_id, app_name,
			scene_id, scene_name, output_status, output_message,
			polish_status, polish_message, audio_path
		) VALUES (?, (SELECT device_id FROM sync_state), (SELECT history_epoch FROM sync_state), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		newID(), time.Now().UnixNano(),
		entry.CreatedAt.UTC().UnixNano(),
		entry.RawText,
		entry.ProcessedText,
		entry.Language,
		int64(entry.Duration),
		string(entry.Mode),
		string(entry.Provider),
		entry.LLMProvider,
		entry.BundleID,
		entry.AppName,
		entry.SceneID,
		entry.SceneName,
		string(entry.OutputStatus),
		msgJSON,
		string(entry.PolishStatus),
		polishMsgJSON,
		entry.AudioPath,
	)
	if err != nil {
		return domain.HistoryEntry{}, fmt.Errorf("create history: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return domain.HistoryEntry{}, err
	}
	entry.ID = id
	return entry, commitRow(tx, "history", id, false)
}

// GetHistory returns a history entry by ID or domain.ErrNotFound.
func (s *SQLiteStore) GetHistory(ctx context.Context, id int64) (domain.HistoryEntry, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, created_at, raw_text, processed_text, language, duration_ns,
			mode, provider, llm_provider, bundle_id, app_name,
			scene_id, scene_name, output_status, output_message,
			polish_status, polish_message, audio_path
		FROM history
		WHERE id = ?
	`, id)

	entry, err := scanHistoryRow(row, false)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.HistoryEntry{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.HistoryEntry{}, fmt.Errorf("get history: %w", err)
	}
	return entry, nil
}

// UpdateHistory updates an existing history entry or returns domain.ErrNotFound.
func (s *SQLiteStore) UpdateHistory(ctx context.Context, entry domain.HistoryEntry) (domain.HistoryEntry, error) {
	msgJSON, err := encodeMessage(entry.OutputMessage)
	if err != nil {
		return domain.HistoryEntry{}, err
	}
	polishMsgJSON, err := encodeMessage(entry.PolishMessage)
	if err != nil {
		return domain.HistoryEntry{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.HistoryEntry{}, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `
		UPDATE history SET
			updated_at = ?,
			created_at = ?,
			raw_text = ?,
			processed_text = ?,
			language = ?,
			duration_ns = ?,
			mode = ?,
			provider = ?,
			llm_provider = ?,
			bundle_id = ?,
			app_name = ?,
			scene_id = ?,
			scene_name = ?,
			output_status = ?,
			output_message = ?,
			polish_status = ?,
			polish_message = ?,
			audio_path = ?
		WHERE id = ?
	`,
		time.Now().UnixNano(),
		entry.CreatedAt.UTC().UnixNano(),
		entry.RawText,
		entry.ProcessedText,
		entry.Language,
		int64(entry.Duration),
		string(entry.Mode),
		string(entry.Provider),
		entry.LLMProvider,
		entry.BundleID,
		entry.AppName,
		entry.SceneID,
		entry.SceneName,
		string(entry.OutputStatus),
		msgJSON,
		string(entry.PolishStatus),
		polishMsgJSON,
		entry.AudioPath,
		entry.ID,
	)
	if err != nil {
		return domain.HistoryEntry{}, fmt.Errorf("update history: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return domain.HistoryEntry{}, err
	}
	if affected == 0 {
		return domain.HistoryEntry{}, domain.ErrNotFound
	}
	return entry, commitRow(tx, "history", entry.ID, false)
}

// DeleteHistory deletes a history entry by ID or returns domain.ErrNotFound.
func (s *SQLiteStore) DeleteHistory(ctx context.Context, id int64) error {
	s.historyPublish.Lock()
	defer s.historyPublish.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	var audioPath string
	err = tx.QueryRowContext(ctx, `SELECT audio_path FROM history WHERE id = ?`, id).Scan(&audioPath)
	if errors.Is(err, sql.ErrNoRows) {
		_ = tx.Rollback()
		return domain.ErrNotFound
	}
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("lookup history audio: %w", err)
	}
	if err = recordRow(tx, "history", id, true, false); err != nil {
		tx.Rollback()
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM history WHERE id = ?`, id)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("delete history: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	if affected == 0 {
		_ = tx.Rollback()
		return domain.ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.removeAudioFiles(audioPath)
	return nil
}

// ClearHistory removes all history entries.
func (s *SQLiteStore) ClearHistory(ctx context.Context) error {
	s.historyPublish.Lock()
	defer s.historyPublish.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	paths, err := queryAudioPaths(ctx, tx, `SELECT audio_path FROM history WHERE audio_path != ''`)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("lookup clear history audio: %w", err)
	}
	defer tx.Rollback()
	if err = redactHistory(tx, "", false); err != nil {
		return err
	}
	settings, err := loadSettings(ctx, tx)
	if err != nil {
		return err
	}
	if settings.Sync.Enabled {
		err = enqueue(tx, Event{Kind: "history_clear_all", Key: newID()}, nil)
	}
	if err != nil {
		tx.Rollback()
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM history`); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("clear history: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if info, err := s.SyncInfo(ctx); err == nil && info.Vault != "" && len(paths) > 0 {
		go s.removeAudioFiles(paths...)
	} else {
		s.removeAudioFiles(paths...)
	}
	return nil
}

// SearchHistory returns matching history entries ordered newest first, breaking
// equal timestamps by descending ID, along with total count before pagination.
func (s *SQLiteStore) SearchHistory(ctx context.Context, query domain.HistoryQuery) (domain.HistoryPage, error) {
	where, args := buildHistoryWhere(query)

	var total int
	countSQL := `SELECT COUNT(*) FROM history` + where
	if err := s.db.QueryRowContext(ctx, countSQL, args...).Scan(&total); err != nil {
		return domain.HistoryPage{}, fmt.Errorf("count history: %w", err)
	}

	limit := query.Limit
	if limit <= 0 {
		limit = defaultHistoryLimit
	}
	offset := query.Offset
	if offset < 0 {
		offset = 0
	}

	listSQL := `
		WITH page AS (
		SELECT id, created_at, raw_text, processed_text, language, duration_ns,
			mode, provider, llm_provider, bundle_id, app_name,
			scene_id, scene_name, output_status, output_message,
			polish_status, polish_message, audio_path
		FROM history` + where + `
		ORDER BY created_at DESC, id DESC
		LIMIT ? OFFSET ?)
		SELECT page.*, CASE WHEN MIN(feature)=MAX(feature) THEN MIN(feature) ELSE '' END, COALESCE(GROUP_CONCAT(DISTINCT usage.model), ''),
		COALESCE(SUM(input_tokens),0), COALESCE(SUM(cache_read_tokens),0), COALESCE(SUM(output_tokens),0),
		COALESCE(SUM(duration_ms),0), COALESCE(AVG(NULLIF(tokens_per_sec,0)),0), COALESCE(SUM(cost_usd),0),
		COALESCE(MIN(local_free),0), COALESCE(MAX(local_free=0 AND pricing_matched=0 AND (input_tokens+output_tokens+cache_read_tokens+cache_write_tokens>0 OR cost_usd>0) AND (cost_usd=0 OR matched_price_id<>'')),0)
		FROM page LEFT JOIN usage_events usage ON usage.history_id=page.id AND page.id>0
		GROUP BY page.id ORDER BY page.created_at DESC, page.id DESC`

	listArgs := append(append([]any{}, args...), limit, offset)
	rows, err := s.db.QueryContext(ctx, listSQL, listArgs...)
	if err != nil {
		return domain.HistoryPage{}, fmt.Errorf("search history: %w", err)
	}
	defer rows.Close()

	entries := make([]domain.HistoryEntry, 0)
	for rows.Next() {
		entry, err := scanHistoryRow(rows, true)
		if err != nil {
			return domain.HistoryPage{}, fmt.Errorf("scan history: %w", err)
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return domain.HistoryPage{}, err
	}

	return domain.HistoryPage{
		Entries: entries,
		Total:   total,
	}, nil
}

// HistoryStats computes aggregate statistics for matching entries, ignoring pagination.
func (s *SQLiteStore) HistoryStats(ctx context.Context, query domain.HistoryQuery) (domain.HistoryStats, error) {
	where, args := buildHistoryWhere(query)
	rows, err := s.db.QueryContext(ctx, `SELECT raw_text, processed_text, duration_ns FROM history`+where, args...)
	if err != nil {
		return domain.HistoryStats{}, fmt.Errorf("history stats: %w", err)
	}
	defer rows.Close()

	var stats domain.HistoryStats
	for rows.Next() {
		var rawText, processedText string
		var durationNs int64
		if err := rows.Scan(&rawText, &processedText, &durationNs); err != nil {
			return domain.HistoryStats{}, err
		}
		stats.TotalRecordings++
		stats.TotalDuration += time.Duration(durationNs)
		text := processedText
		if strings.TrimSpace(text) == "" {
			text = rawText
		}
		stats.TotalWords += countWords(text)
	}
	if err := rows.Err(); err != nil {
		return domain.HistoryStats{}, err
	}
	return stats, nil
}

// PruneHistory enforces MaxAgeDays and MaxEntries retention limits when enabled.
func (s *SQLiteStore) PruneHistory(ctx context.Context, retention domain.HistoryRetention) (int64, error) {
	if !retention.Enabled {
		return 0, nil
	}
	if retention.MaxAgeDays <= 0 && retention.MaxEntries <= 0 {
		return 0, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}

	var totalDeleted int64
	var removedAudio []string
	if retention.MaxAgeDays > 0 {
		cutoff := time.Now().UTC().AddDate(0, 0, -retention.MaxAgeDays).UnixNano()
		paths, err := queryAudioPaths(ctx, tx, `SELECT audio_path FROM history WHERE created_at < ? AND audio_path != ''`, cutoff)
		if err != nil {
			_ = tx.Rollback()
			return 0, fmt.Errorf("lookup prune history audio by age: %w", err)
		}
		removedAudio = append(removedAudio, paths...)
		res, err := tx.ExecContext(ctx, `DELETE FROM history WHERE created_at < ?`, cutoff)
		if err != nil {
			_ = tx.Rollback()
			return 0, fmt.Errorf("prune history by age: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			_ = tx.Rollback()
			return 0, err
		}
		totalDeleted += n
	}

	if retention.MaxEntries > 0 {
		paths, err := queryAudioPaths(ctx, tx, `
			SELECT audio_path FROM history
			WHERE audio_path != '' AND id NOT IN (
				SELECT id FROM history
				ORDER BY created_at DESC, id DESC
				LIMIT ?
			)
		`, retention.MaxEntries)
		if err != nil {
			_ = tx.Rollback()
			return 0, fmt.Errorf("lookup prune history audio by count: %w", err)
		}
		removedAudio = append(removedAudio, paths...)
		res, err := tx.ExecContext(ctx, `
			DELETE FROM history
			WHERE id NOT IN (
				SELECT id FROM history
				ORDER BY created_at DESC, id DESC
				LIMIT ?
			)
		`, retention.MaxEntries)
		if err != nil {
			_ = tx.Rollback()
			return 0, fmt.Errorf("prune history by count: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			_ = tx.Rollback()
			return 0, err
		}
		totalDeleted += n
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.removeAudioFiles(removedAudio...)
	return totalDeleted, nil
}

func buildHistoryWhere(query domain.HistoryQuery) (string, []any) {
	var clauses []string
	var args []any

	if search := strings.TrimSpace(query.Search); search != "" {
		pattern := "%" + escapeLike(search) + "%"
		clauses = append(clauses, `(raw_text LIKE ? ESCAPE '\' OR processed_text LIKE ? ESCAPE '\')`)
		args = append(args, pattern, pattern)
	}
	if !query.From.IsZero() {
		clauses = append(clauses, `created_at >= ?`)
		args = append(args, query.From.UTC().UnixNano())
	}
	if !query.Before.IsZero() {
		clauses = append(clauses, `created_at < ?`)
		args = append(args, query.Before.UTC().UnixNano())
	}

	if len(clauses) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanHistoryRow(row rowScanner, withUsage bool) (domain.HistoryEntry, error) {
	var entry domain.HistoryEntry
	var createdAtNs int64
	var durationNs int64
	var mode, provider, outputStatus, msgJSON, polishStatus, polishMsgJSON string

	fields := []any{
		&entry.ID,
		&createdAtNs,
		&entry.RawText,
		&entry.ProcessedText,
		&entry.Language,
		&durationNs,
		&mode,
		&provider,
		&entry.LLMProvider,
		&entry.BundleID,
		&entry.AppName,
		&entry.SceneID,
		&entry.SceneName,
		&outputStatus,
		&msgJSON,
		&polishStatus,
		&polishMsgJSON,
		&entry.AudioPath,
	}
	if withUsage {
		fields = append(fields, &entry.LLMFeature, &entry.LLMModel, &entry.LLMInputTokens, &entry.LLMCacheReadTokens, &entry.LLMOutputTokens, &entry.LLMDurationMS, &entry.LLMTokensPerSec, &entry.LLMCostUSD, &entry.LLMLocalFree, &entry.LLMUnpriced)
	}
	err := row.Scan(fields...)
	if err != nil {
		return domain.HistoryEntry{}, err
	}

	entry.CreatedAt = time.Unix(0, createdAtNs).UTC()
	entry.Duration = time.Duration(durationNs)
	entry.Mode = domain.HotkeyMode(mode)
	entry.Provider = domain.STTProvider(provider)
	entry.OutputStatus = domain.OutputStatus(outputStatus)
	if msgJSON != "" {
		if err := json.Unmarshal([]byte(msgJSON), &entry.OutputMessage); err != nil {
			return domain.HistoryEntry{}, fmt.Errorf("decode output message: %w", err)
		}
	}
	entry.PolishStatus = domain.PolishStatus(polishStatus)
	if polishMsgJSON != "" {
		if err := json.Unmarshal([]byte(polishMsgJSON), &entry.PolishMessage); err != nil {
			return domain.HistoryEntry{}, fmt.Errorf("decode polish message: %w", err)
		}
	}
	return entry, nil
}

func encodeMessage(msg domain.Message) (string, error) {
	if msg.Key == "" && len(msg.Args) == 0 {
		return "", nil
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return "", fmt.Errorf("encode message: %w", err)
	}
	return string(b), nil
}

func countWords(text string) int {
	if strings.TrimSpace(text) == "" {
		return 0
	}
	count := 0
	inToken := false
	for _, r := range text {
		if isCJKUnit(r) {
			if inToken {
				count++
				inToken = false
			}
			count++
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			inToken = true
			continue
		}
		if inToken {
			count++
			inToken = false
		}
	}
	if inToken {
		count++
	}
	return count
}

func isCJKUnit(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r)
}

func queryAudioPaths(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var paths []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, rows.Err()
}

func (s *SQLiteStore) removeAudioFiles(paths ...string) {
	if s == nil || s.audioDir == "" {
		return
	}
	cleanDir := filepath.Clean(s.audioDir)
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		cleanPath := filepath.Clean(p)
		rel, err := filepath.Rel(cleanDir, cleanPath)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		_ = os.Remove(cleanPath)
	}
}

type HistorySnippet struct {
	ID            int64
	AppName, Text string
}

func (s *SQLiteStore) FindHistorySnippetsForWord(ctx context.Context, word string, limit int) ([]HistorySnippet, error) {
	word = strings.TrimSpace(word)
	if word == "" || limit <= 0 {
		return nil, nil
	}
	pattern := "%" + escapeLike(word) + "%"
	rows, err := s.db.QueryContext(ctx, `SELECT id, app_name, raw_text, processed_text FROM history
 WHERE raw_text LIKE ? ESCAPE '\' OR processed_text LIKE ? ESCAPE '\'
 ORDER BY created_at DESC, id DESC LIMIT ?`, pattern, pattern, min(limit, 3))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var snippets []HistorySnippet
	needle := strings.ToLower(word)
	for rows.Next() {
		var hit HistorySnippet
		var raw, processed string
		if err := rows.Scan(&hit.ID, &hit.AppName, &raw, &processed); err != nil {
			return nil, err
		}
		for _, body := range []string{raw, processed} {
			before, _, found := strings.Cut(strings.ToLower(body), needle)
			if !found {
				continue
			}
			pos := len([]rune(before))
			chars := []rune(body)
			hit.Text = string(chars[max(0, pos-30):min(len(chars), pos+len([]rune(word))+30)])
			snippets = append(snippets, hit)
			break
		}
	}
	return snippets, rows.Err()
}
