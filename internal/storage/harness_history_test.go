package storage

import (
	"fmt"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestHarnessHistory(t *testing.T) {
	s, err := NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	now := time.Now()
	add := func(id string, index int, when time.Time) {
		h := domain.HarnessSession{ID: id, ThreadID: id, Model: "luna", Preview: fmt.Sprint(index)}
		turn := domain.HarnessTurn{ID: fmt.Sprintf("%s:%d", id, index), SessionID: id, TurnIndex: index, CreatedAt: when, InputTokens: 100, CachedTokens: 60, OutputTokens: 4, RawInput: "你好", EarlyExit: true, RotationReason: "reuse"}
		if err := s.AppendHarnessTurn(ctx, h, turn); err != nil {
			t.Fatal(err)
		}
	}
	add("a", 2, now.Add(time.Second))
	add("a", 1, now)
	add("a", 2, now.Add(time.Second))
	add("b", 1, now.Add(2*time.Second))
	if err := s.LinkHarnessTurn(ctx, "a:1", 42); err != nil {
		t.Fatal(err)
	}
	if err := s.EndHarnessSession(ctx, "a", now); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListHarnessSessions(ctx, 1, 1)
	if err != nil || len(rows) != 1 {
		t.Fatalf("page %v %v", rows, err)
	}
	h := rows[0]
	if h.ID != "a" || h.TurnCount != 2 || h.TotalInputTokens != 200 || h.TotalCachedTokens != 120 || h.TotalOutputTokens != 8 || h.Preview != "2" || !h.EndedAt.Equal(now) || !h.StartedAt.Equal(now) {
		t.Fatalf("session %+v", h)
	}
	turns, err := s.GetHarnessSessionTurns(ctx, "a")
	if err != nil || len(turns) != 2 || turns[0].DictationID != 42 || turns[1].TurnIndex != 2 || !turns[1].EarlyExit || turns[0].RawInput != "你好" {
		t.Fatalf("turns %+v %v", turns, err)
	}
	if err := s.DeleteHarnessSession(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	for i := range 200 {
		add(fmt.Sprint(i), 1, now.Add(time.Duration(i+3)*time.Second))
	}
	rows, err = s.ListHarnessSessions(ctx, 0, 0)
	if err != nil || len(rows) != 200 || rows[0].ID != "199" {
		t.Fatalf("retention %v %v", len(rows), err)
	}
	for _, id := range []string{"a", "b"} {
		turns, err = s.GetHarnessSessionTurns(ctx, id)
		if err != nil || len(turns) != 0 {
			t.Fatalf("cascade %q %v %v", id, turns, err)
		}
	}
}
