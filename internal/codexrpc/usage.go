package codexrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"sync/atomic"
	"time"
)

func eventTurnID(raw json.RawMessage) string {
	var e struct {
		TurnID string
		Snake  string `json:"turn_id"`
		Turn   struct{ ID string }
	}
	if json.Unmarshal(raw, &e) != nil {
		return ""
	}
	if e.TurnID != "" {
		return e.TurnID
	}
	if e.Snake != "" {
		return e.Snake
	}
	return e.Turn.ID
}

func parseUsage(raw json.RawMessage) (total, last *codexTokenCounts) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil, nil
	}
	data := fields["tokenUsage"]
	if data == nil {
		data = fields["token_usage"]
	}
	// encoding/json matches case-insensitively once underscores are removed.
	var u struct{ Total, Last *codexTokenCounts }
	if json.Unmarshal(bytes.ReplaceAll(data, []byte("_"), nil), &u) != nil {
		return nil, nil
	}
	if u.Total != nil && *u.Total == (codexTokenCounts{}) {
		u.Total = nil
	}
	return u.Total, u.Last
}

// A tool turn can span several model calls. Bill the total delta, but use
// only the latest model input to measure context occupancy.
type turnUsage struct {
	baseline, delta         codexTokenCounts
	lastInput               int64
	gap, seen, cacheUnknown bool
}

func (u *turnUsage) reconcile(raw json.RawMessage) {
	total, _ := parseUsage(raw)
	if total != nil && total.InputTokens >= u.baseline.InputTokens {
		u.baseline = *total
		u.gap = false
	}
}

func (u *turnUsage) update(raw json.RawMessage) {
	total, last := parseUsage(raw)
	if total == nil && last == nil {
		return
	}
	if last != nil {
		u.lastInput = last.InputTokens
	}
	normalized := bytes.ReplaceAll(bytes.ToLower(raw), []byte("_"), nil)
	u.cacheUnknown = !bytes.Contains(normalized, []byte("cachedinputtokens"))
	prev := u.baseline
	if total != nil && !u.gap && total.InputTokens >= prev.InputTokens {
		u.delta.InputTokens += total.InputTokens - prev.InputTokens
		u.delta.CachedInputTokens += max(0, total.CachedInputTokens-prev.CachedInputTokens)
		u.delta.CacheWriteInputTokens += max(0, total.CacheWriteInputTokens-prev.CacheWriteInputTokens)
		u.delta.OutputTokens += max(0, total.OutputTokens-prev.OutputTokens)
		u.delta.ReasoningOutputTokens += max(0, total.ReasoningOutputTokens-prev.ReasoningOutputTokens)
	} else if last != nil {
		u.delta.InputTokens += last.InputTokens
		u.delta.CachedInputTokens += last.CachedInputTokens
		u.delta.CacheWriteInputTokens += last.CacheWriteInputTokens
		u.delta.OutputTokens += last.OutputTokens
		u.delta.ReasoningOutputTokens += last.ReasoningOutputTokens
		u.baseline.InputTokens += last.InputTokens
		u.baseline.CachedInputTokens += last.CachedInputTokens
		u.baseline.CacheWriteInputTokens += last.CacheWriteInputTokens
		u.baseline.OutputTokens += last.OutputTokens
		u.baseline.ReasoningOutputTokens += last.ReasoningOutputTokens
	}
	if total != nil {
		u.baseline = *total
		u.gap = false
	}
	u.seen = true
}

func (u *turnUsage) contextTokens() int64 {
	if u.lastInput > 0 {
		return u.lastInput
	}
	return u.delta.InputTokens
}

func (u *turnUsage) drain(ctx context.Context, events <-chan rpcEnvelope, id string) {
	timer := time.NewTimer(60 * time.Millisecond)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			return
		case env := <-events:
			if env.Method != "thread/tokenUsage/updated" {
				continue
			}
			if got := eventTurnID(env.Params); got != "" && id != "" && got != id {
				continue
			}
			u.update(env.Params)
			if u.seen {
				return
			}
		}
	}
}

var threadSequence atomic.Uint64

func (t *Thread) logToolUsage(u turnUsage, early bool) {
	t.turnNumber++
	reason := "reuse"
	if t.turnNumber == 1 {
		switch t.rotationReason {
		case "idle", "turn_limit", "context_limit", "rules", "session", "reset":
			reason = t.rotationReason
		default:
			reason = "start"
		}
	}
	pct := int64(-1)
	if u.delta.InputTokens > 0 && !u.cacheUnknown {
		pct = min(100, (100*u.delta.CachedInputTokens+u.delta.InputTokens/2)/u.delta.InputTokens)
	}
	log.Printf("codex thread=%d turn=%d rotation_reason=%s input_tokens=%d cached_input_tokens=%d cache_hit_pct=%d early_exit=%t", t.sequence, t.turnNumber, reason, u.delta.InputTokens, u.delta.CachedInputTokens, pct, early)
}
