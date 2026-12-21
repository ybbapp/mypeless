package domain

import (
	"context"
	"unicode"
	"unicode/utf8"
)

// Count is cumulative so retries cannot double-count. LastUsedAt uses Unix seconds.
type IMELearnEntry struct {
	Text       string `json:"text"`
	Pinyin     string `json:"pinyin,omitempty"`
	Count      int    `json:"count"`
	LastUsedAt int64  `json:"lastUsedAt"`
}

const IMELearnCapability = "learn-v1"
const IMELearnLimit = 16 // Fits the 4096-byte channel even with 12 four-byte runes.

func (e IMELearnEntry) Valid() bool {
	n := utf8.RuneCountInString(e.Text)
	if n < 2 || n > 12 || e.Count < 1 || e.Count > 1000000 || e.LastUsedAt <= 0 || len(e.Pinyin) > 72 {
		return false
	}
	for _, c := range e.Pinyin {
		if c < 'a' || c > 'z' {
			return false
		}
	}
	han := false
	for _, c := range e.Text {
		switch {
		case unicode.Is(unicode.Han, c):
			han = true
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		default:
			return false
		}
	}
	return han
}

type IMELearner interface {
	LearnIME(context.Context, []IMELearnEntry) error
}
