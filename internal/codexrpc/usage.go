package codexrpc

import (
	"bytes"
	"encoding/json"
	"log"
	"sync/atomic"
	"unicode/utf8"
)

const (
	initPromptOverheadTokens  int64 = 200
	turnFramingOverheadTokens int64 = 64
	toolCallOverheadTokens    int64 = 32
)

// EstimateTextTokens returns a conservative token estimate for mixed CJK/ASCII/JSON text.
func EstimateTextTokens(text string) int64 {
	if text == "" {
		return 0
	}
	var cjkRunes int64
	var otherBytes int64
	for _, r := range text {
		switch {
		case r < 0x80:
			otherBytes++
		case (r >= 0x4E00 && r <= 0x9FFF) ||
			(r >= 0x3400 && r <= 0x4DBF) ||
			(r >= 0x3000 && r <= 0x30FF) ||
			(r >= 0xAC00 && r <= 0xD7AF) ||
			(r >= 0xFF00 && r <= 0xFFEF):
			cjkRunes++
		default:
			otherBytes += int64(utf8.RuneLen(r))
		}
	}
	cjkTokens := (cjkRunes*5 + 3) / 4
	otherTokens := (otherBytes*2 + 6) / 7
	total := cjkTokens + otherTokens
	if total == 0 {
		return 1
	}
	return total
}

// EstimateInitTokens estimates initial static prompt + tool schema tokens for a fresh thread.
func EstimateInitTokens(baseInstructions, developerInstructions string, tools []ToolSpec) int64 {
	total := initPromptOverheadTokens
	total += EstimateTextTokens(baseInstructions)
	total += EstimateTextTokens(developerInstructions)
	if len(tools) > 0 {
		if raw, err := json.Marshal(tools); err == nil {
			total += EstimateTextTokens(string(raw))
		}
	}
	return total
}

// EstimateToolCallTokens estimates the token contribution of one tool call + response.
func EstimateToolCallTokens(tool string, args, resp json.RawMessage) int64 {
	return toolCallOverheadTokens +
		EstimateTextTokens(tool) +
		EstimateTextTokens(string(args)) +
		EstimateTextTokens(string(resp))
}

// EstimateTurnTokens estimates the incremental context token growth of one turn.
func EstimateTurnTokens(promptDelta string, toolCallTokens int64) int64 {
	return turnFramingOverheadTokens + EstimateTextTokens(promptDelta) + toolCallTokens
}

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
	estimatedInput          int64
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

var threadSequence atomic.Uint64

func (h *turnHistory) logUsage(u turnUsage, early bool) {
	inputTokens := u.delta.InputTokens
	estimated := false
	if inputTokens == 0 && u.estimatedInput > 0 {
		inputTokens = u.estimatedInput
		estimated = true
	}
	pct := int64(-1)
	if u.delta.InputTokens > 0 && !u.cacheUnknown {
		pct = min(100, (100*u.delta.CachedInputTokens+u.delta.InputTokens/2)/u.delta.InputTokens)
	}
	log.Printf("codex thread=%d turn=%d rotation_reason=%s input_tokens=%d cached_input_tokens=%d cache_hit_pct=%d early_exit=%t estimated=%t", h.thread.sequence, h.turn.TurnIndex, h.turn.RotationReason, inputTokens, u.delta.CachedInputTokens, pct, early, estimated)
}
