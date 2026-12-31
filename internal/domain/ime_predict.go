package domain

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	IMEPredictMinPinyinLen    = 6
	IMEPredictMaxPinyinLen    = 64
	IMEPredictMaxPrefixRunes  = 32
	IMEPredictMaxTopLocal     = 3
	IMEPredictMaxLocalRunes   = 48
	IMEPredictMaxContextRunes = 40
	IMEPredictMaxHostIDRunes  = 128
)

// ErrIMEPredictSkipped indicates that IME sentence prediction was intentionally
// skipped (no fast non-Codex model, circuit breaker cooldown, or no improvement).
var ErrIMEPredictSkipped = errors.New("ime predict skipped")

// IMEPredictRequest describes a low-latency Pinyin IME sentence rerank/predict
// request sent from a paired mobile keyboard to the local desktop host.
type IMEPredictRequest struct {
	RawPinyin      string   `json:"rawPinyin"`
	SelectedPrefix string   `json:"selectedPrefix,omitempty"`
	TopLocal       []string `json:"topLocal,omitempty"`
	ContextBefore  string   `json:"contextBefore,omitempty"`
	HostID         string   `json:"hostId,omitempty"`
}

// IMEPredictCandidate is a single AI-suggested Chinese sentence candidate.
type IMEPredictCandidate struct {
	Text   string `json:"text"`
	Reason string `json:"reason,omitempty"`
}

// IMEPredictResponse is the JSON response returned by POST /api/compute/ime/predict.
type IMEPredictResponse struct {
	OK         bool                  `json:"ok"`
	Candidates []IMEPredictCandidate `json:"candidates,omitempty"`
	LatencyMs  int64                 `json:"latencyMs"`
}

// IMEPredictBackend is implemented by the desktop pipeline controller to serve
// low-latency LAN AI sentence candidates without mutating history or capsule UI.
type IMEPredictBackend interface {
	CanIMEPredict() bool
	PredictIMECandidate(ctx context.Context, req IMEPredictRequest) (IMEPredictResponse, error)
}

// IMEPredictClient is an optional LLMClient extension for low-latency Pinyin
// IME sentence candidate prediction using fast non-Codex HTTP providers.
type IMEPredictClient interface {
	CanIMEPredict(cfg Settings) bool
	PredictIMECandidate(ctx context.Context, cfg Settings, req IMEPredictRequest) (string, error)
}

// ValidateAndNormalizeIMEPredictRequest validates and normalizes an IME predict
// request in place:
//   - rawPinyin: length 6..64 matching [a-z'] with at least one ASCII letter
//   - selectedPrefix: <= 32 runes (control chars stripped)
//   - topLocal: capped at 3 non-empty items, each <= 48 runes (control chars stripped)
//   - contextBefore: control chars stripped and trimmed to trailing <= 40 runes
func ValidateAndNormalizeIMEPredictRequest(req *IMEPredictRequest) error {
	if req == nil {
		return fmt.Errorf("%w: nil ime predict request", ErrInvalidConfig)
	}
	if !utf8.ValidString(req.RawPinyin) {
		return fmt.Errorf("%w: invalid utf-8 in rawPinyin", ErrInvalidConfig)
	}
	if len(req.RawPinyin) < IMEPredictMinPinyinLen || len(req.RawPinyin) > IMEPredictMaxPinyinLen {
		return fmt.Errorf("%w: rawPinyin length must be %d..%d", ErrInvalidConfig, IMEPredictMinPinyinLen, IMEPredictMaxPinyinLen)
	}
	hasLetter := false
	for i := 0; i < len(req.RawPinyin); i++ {
		ch := req.RawPinyin[i]
		if ch >= 'a' && ch <= 'z' {
			hasLetter = true
			continue
		}
		if ch == '\'' {
			continue
		}
		return fmt.Errorf("%w: rawPinyin must match [a-z']", ErrInvalidConfig)
	}
	if !hasLetter {
		return fmt.Errorf("%w: rawPinyin must contain at least one letter", ErrInvalidConfig)
	}

	if !utf8.ValidString(req.SelectedPrefix) {
		return fmt.Errorf("%w: invalid utf-8 in selectedPrefix", ErrInvalidConfig)
	}
	req.SelectedPrefix = stripControlRunes(req.SelectedPrefix)
	if utf8.RuneCountInString(req.SelectedPrefix) > IMEPredictMaxPrefixRunes {
		return fmt.Errorf("%w: selectedPrefix exceeds %d runes", ErrInvalidConfig, IMEPredictMaxPrefixRunes)
	}

	if len(req.TopLocal) > 0 {
		limit := min(len(req.TopLocal), IMEPredictMaxTopLocal)
		normalized := make([]string, 0, limit)
		for _, item := range req.TopLocal[:limit] {
			if !utf8.ValidString(item) {
				return fmt.Errorf("%w: invalid utf-8 in topLocal", ErrInvalidConfig)
			}
			clean := strings.TrimSpace(stripControlRunes(item))
			if clean == "" {
				continue
			}
			clean = truncateLeadingRunes(clean, IMEPredictMaxLocalRunes)
			normalized = append(normalized, clean)
		}
		req.TopLocal = normalized
	}

	if !utf8.ValidString(req.ContextBefore) {
		return fmt.Errorf("%w: invalid utf-8 in contextBefore", ErrInvalidConfig)
	}
	req.ContextBefore = truncateTrailingRunes(stripControlRunes(req.ContextBefore), IMEPredictMaxContextRunes)

	if !utf8.ValidString(req.HostID) {
		return fmt.Errorf("%w: invalid utf-8 in hostId", ErrInvalidConfig)
	}
	req.HostID = truncateLeadingRunes(strings.TrimSpace(stripControlRunes(req.HostID)), IMEPredictMaxHostIDRunes)
	return nil
}

func stripControlRunes(s string) string {
	if s == "" {
		return ""
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func truncateLeadingRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes])
}

func truncateTrailingRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[len(runes)-maxRunes:])
}
