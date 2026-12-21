package storage

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

var _ domain.HarnessHistoryStore = (*SQLiteStore)(nil)

var harnessSchema = []string{
	`CREATE TABLE harness_sessions (
 id TEXT PRIMARY KEY, thread_id TEXT, harness TEXT, provider TEXT, model TEXT, effort TEXT,
 started_at INTEGER, updated_at INTEGER, ended_at INTEGER DEFAULT 0, last_turn INTEGER,
 turn_count INTEGER, input_tokens INTEGER, cached_tokens INTEGER, output_tokens INTEGER,
 rotation_reason TEXT, preview TEXT)`,
	`CREATE INDEX harness_recent ON harness_sessions(updated_at DESC,id DESC)`,
	`CREATE TABLE harness_turns (
 id TEXT PRIMARY KEY, session_id TEXT NOT NULL REFERENCES harness_sessions(id) ON DELETE CASCADE,
 turn_index INTEGER NOT NULL, dictation_id INTEGER, payload TEXT NOT NULL, UNIQUE(session_id,turn_index))`,
}

func (s *SQLiteStore) AppendHarnessTurn(ctx context.Context, h domain.HarnessSession, t domain.HarnessTurn) error {
	if h.ID == "" || t.SessionID != h.ID || t.ID == "" || t.TurnIndex < 1 {
		return domain.ErrInvalidConfig
	}
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if h.StartedAt.IsZero() {
		h.StartedAt = t.CreatedAt
	}
	if h.UpdatedAt.IsZero() {
		h.UpdatedAt = t.CreatedAt
	}
	// Late callbacks can arrive after the next turn. Only advance the preview and reason.
	_, err = tx.ExecContext(ctx, `INSERT INTO harness_sessions
 (id,thread_id,harness,provider,model,effort,started_at,updated_at,last_turn,turn_count,input_tokens,cached_tokens,output_tokens,rotation_reason,preview)
 VALUES(?,?,?,?,?,?,?,?,?,1,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
 started_at=min(started_at,excluded.started_at),updated_at=max(updated_at,excluded.updated_at),
 turn_count=turn_count+1,input_tokens=input_tokens+excluded.input_tokens,
 cached_tokens=cached_tokens+excluded.cached_tokens,output_tokens=output_tokens+excluded.output_tokens,
 rotation_reason=CASE WHEN excluded.last_turn>last_turn THEN excluded.rotation_reason ELSE rotation_reason END,
 preview=CASE WHEN excluded.last_turn>last_turn THEN excluded.preview ELSE preview END,
 last_turn=max(last_turn,excluded.last_turn)`,
		h.ID, h.ThreadID, h.Harness, h.Provider, h.Model, h.ReasoningEffort,
		h.StartedAt.UnixNano(), h.UpdatedAt.UnixNano(), t.TurnIndex,
		t.InputTokens, t.CachedTokens, t.OutputTokens, t.RotationReason, h.Preview)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO harness_turns(id,session_id,turn_index,dictation_id,payload) VALUES(?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, t.ID, h.ID, t.TurnIndex, t.DictationID, string(data))
	if err != nil {
		return err
	}
	// A replay rolls back the aggregate increment.
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM harness_sessions WHERE id IN (SELECT id FROM harness_sessions ORDER BY updated_at DESC,id DESC LIMIT -1 OFFSET 200)`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) LinkHarnessTurn(ctx context.Context, id string, dictationID int64) error {
	_, err := s.db.ExecContext(ctx, "UPDATE harness_turns SET dictation_id=? WHERE id=?", dictationID, id)
	return err
}

func (s *SQLiteStore) EndHarnessSession(ctx context.Context, id string, end time.Time) error {
	_, err := s.db.ExecContext(ctx, "UPDATE harness_sessions SET ended_at=? WHERE id=?", end.UnixNano(), id)
	return err
}

func (s *SQLiteStore) DeleteHarnessSession(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM harness_sessions WHERE id=?", id)
	return err
}

func (s *SQLiteStore) ListHarnessSessions(ctx context.Context, limit, offset int) ([]domain.HarnessSession, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,thread_id,harness,provider,model,effort,started_at,updated_at,ended_at,turn_count,input_tokens,cached_tokens,output_tokens,rotation_reason,preview FROM harness_sessions ORDER BY updated_at DESC,id DESC LIMIT ? OFFSET ?`, limit, max(0, offset))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.HarnessSession
	for rows.Next() {
		var h domain.HarnessSession
		var start, updated, end int64
		if err := rows.Scan(&h.ID, &h.ThreadID, &h.Harness, &h.Provider, &h.Model, &h.ReasoningEffort, &start, &updated, &end, &h.TurnCount, &h.TotalInputTokens, &h.TotalCachedTokens, &h.TotalOutputTokens, &h.LastRotationReason, &h.Preview); err != nil {
			return nil, err
		}
		h.StartedAt = time.Unix(0, start)
		h.UpdatedAt = time.Unix(0, updated)
		if end != 0 {
			h.EndedAt = time.Unix(0, end)
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) GetHarnessSessionTurns(ctx context.Context, id string) ([]domain.HarnessTurn, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT payload,dictation_id FROM harness_turns WHERE session_id=? ORDER BY turn_index", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.HarnessTurn
	for rows.Next() {
		var t domain.HarnessTurn
		var data []byte
		var linked int64
		if err := rows.Scan(&data, &linked); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &t); err != nil {
			return nil, err
		}
		t.DictationID = linked
		out = append(out, t)
	}
	return out, rows.Err()
}
