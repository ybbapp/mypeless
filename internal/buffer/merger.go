// Package buffer provides the persistent editable voice buffer state machine
// and multi-turn AI merge drivers (Codex app-server thread reuse and
// OpenAI-compatible API fallback).
package buffer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// ModeAppend adds new spoken details without rewriting prior meaning.
	ModeAppend = "append"
	// ModeRevise modifies or removes contradicted passages in place.
	ModeRevise = "revise"
	// ModeReplace replaces the entire draft with the newly spoken content.
	ModeReplace = "replace"

	maxSummaryRunes = 18
)

// MergeRequest describes one follow-up voice merge against the current draft.
type MergeRequest struct {
	SessionID    string
	BaseRev      uint64
	CurrentDraft string
	SameDraft    bool
	NewSpeech    string
	AppName      string
	BundleID     string
	VocabWords   []string
	ScenePrompt  string
	Instructions string
}

// MergeResult captures the merged draft text and telemetry returned by a driver.
type MergeResult struct {
	MergedText       string
	Mode             string // "append" | "revise" | "replace"
	Summary          string // <= 18 chars Chinese summary
	Driver           string // "codex" | "api"
	Model            string
	InputTokens      int64
	CachedTokens     int64
	CacheWriteTokens int64
	OutputTokens     int64
	DurationMS       int64
	EarlyExit        bool
}

// Merger merges newly transcribed speech into an existing buffer draft.
// Implementations own any reusable thread resources and release them on Close.
type Merger interface {
	Merge(ctx context.Context, req MergeRequest) (MergeResult, error)
	Close() error
}

// BufferUpdateArgs represents the payload of the buffer_update dynamic tool.
type BufferUpdateArgs struct {
	MergedText string `json:"merged_text"`
	Mode       string `json:"mode"`
	Summary    string `json:"summary"`
}

func parseBufferUpdate(raw json.RawMessage) (BufferUpdateArgs, error) {
	if len(raw) == 0 {
		return BufferUpdateArgs{}, errors.New("empty buffer_update arguments")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return BufferUpdateArgs{}, fmt.Errorf("invalid buffer_update json: %w", err)
	}
	if _, ok := obj["merged_text"]; !ok {
		return BufferUpdateArgs{}, errors.New("missing merged_text field")
	}
	var args BufferUpdateArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return BufferUpdateArgs{}, fmt.Errorf("decode buffer_update: %w", err)
	}
	args.Mode = normalizeMode(args.Mode)
	args.Summary = clampSummary(args.Summary, maxSummaryRunes)
	return args, nil
}

// ParseFallbackJSON extracts a JSON buffer_update payload from a plain-text
// LLM completion (tolerating optional markdown fences or surrounding prose).
func ParseFallbackJSON(text string) (BufferUpdateArgs, error) {
	s := strings.TrimSpace(text)
	if s == "" {
		return BufferUpdateArgs{}, errors.New("empty json fallback response")
	}
	if idx := strings.IndexByte(s, '{'); idx >= 0 {
		if end := strings.LastIndexByte(s, '}'); end > idx {
			s = s[idx : end+1]
		}
	}
	return parseBufferUpdate(json.RawMessage(s))
}

func normalizeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ModeAppend:
		return ModeAppend
	case ModeReplace:
		return ModeReplace
	case ModeRevise:
		return ModeRevise
	default:
		return ModeRevise
	}
}

func clampSummary(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes])
}

// FallbackAppend safely concatenates newSpeech onto currentDraft when AI merge
// is skipped, fails, or times out, ensuring spoken text is never lost.
func FallbackAppend(currentDraft, newSpeech string) string {
	added := strings.TrimSpace(newSpeech)
	if strings.TrimSpace(currentDraft) == "" {
		return added
	}
	if added == "" {
		return currentDraft
	}
	last, _ := utf8.DecodeLastRuneInString(currentDraft)
	first, _ := utf8.DecodeRuneInString(added)
	switch {
	case unicode.IsSpace(last):
		return currentDraft + added
	case strings.Contains(currentDraft, "\n"):
		return currentDraft + "\n" + added
	case strings.ContainsRune("。！？；：，", last):
		return currentDraft + added
	case isASCIIWord(last) && isASCIIWord(first):
		return currentDraft + " " + added
	case strings.ContainsRune(".!?;:,", last):
		return currentDraft + " " + added
	default:
		return currentDraft + "\n" + added
	}
}

func isASCIIWord(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

// CacheHitPct computes integer cache hit percentage in [0, 100], or -1 when
// inputTokens <= 0.
func CacheHitPct(inputTokens, cachedTokens int64) int {
	if inputTokens <= 0 {
		return -1
	}
	pct := int(cachedTokens * 100 / inputTokens)
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}
