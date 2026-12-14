package stt

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type speechObservation struct {
	Text, Language                   string
	FirstTimestamp, LastEndTimestamp float64
	HasSegments, Final               bool
}

type speechStitcher struct {
	committed        []string
	current          string
	currentFirstTS   float64
	currentLastEndTS float64
	currentHasSegs   bool
	lastUpdateAt     time.Time
}

func (stitch *speechStitcher) Observe(obs speechObservation, now time.Time) {
	obs.Text = strings.TrimSpace(obs.Text)
	if obs.Text == "" {
		stitch.CommitCurrent()
		return
	}
	obs.HasSegments = obs.HasSegments && obs.FirstTimestamp >= 0 && obs.LastEndTimestamp > obs.FirstTimestamp
	if stitch.current != "" && stitch.startsSegment(obs, now) {
		stitch.CommitCurrent()
	}
	stitch.current = obs.Text
	stitch.currentFirstTS = obs.FirstTimestamp
	stitch.currentLastEndTS = obs.LastEndTimestamp
	stitch.currentHasSegs = obs.HasSegments
	stitch.lastUpdateAt = now
}

func (stitch *speechStitcher) startsSegment(obs speechObservation, now time.Time) bool {
	if obs.HasSegments && stitch.currentHasSegs && obs.FirstTimestamp > stitch.currentFirstTS &&
		obs.FirstTimestamp >= stitch.currentLastEndTS-0.15 {
		return true
	}
	if strings.HasPrefix(obs.Text, stitch.current) {
		return false
	}
	if obs.HasSegments && stitch.currentHasSegs && obs.FirstTimestamp > 0 {
		if obs.FirstTimestamp+0.15 < stitch.currentFirstTS {
			return true
		}
		return obs.FirstTimestamp > stitch.currentFirstTS+0.8
	}
	previous := utf8.RuneCountInString(stitch.current)
	if previous < 4 {
		return false
	}
	oldFirst, oldSize := utf8.DecodeRuneInString(stitch.current)
	newFirst, newSize := utf8.DecodeRuneInString(obs.Text)
	if oldFirst == newFirst {
		oldSecond, _ := utf8.DecodeRuneInString(stitch.current[oldSize:])
		newSecond, _ := utf8.DecodeRuneInString(obs.Text[newSize:])
		if oldSecond == newSecond {
			return false
		}
	}
	return utf8.RuneCountInString(obs.Text)*2 <= previous ||
		(oldFirst != newFirst && now.Sub(stitch.lastUpdateAt) >= 1200*time.Millisecond)
}

func (stitch *speechStitcher) CommitCurrent() {
	if stitch.current != "" {
		stitch.committed = append(stitch.committed, stitch.current)
		stitch.current = ""
	}
	stitch.currentHasSegs = false
}

func (stitch *speechStitcher) Combined() string {
	return joinSpeechSegments(append(stitch.committed, stitch.current))
}

func joinSpeechSegments(parts []string) string {
	var text strings.Builder
	var last rune
	word := func(char rune) bool { return unicode.Is(unicode.Latin, char) || unicode.IsDigit(char) }
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		first, _ := utf8.DecodeRuneInString(part)
		if word(last) && word(first) {
			text.WriteByte(' ')
		}
		text.WriteString(part)
		last, _ = utf8.DecodeLastRuneInString(part)
	}
	return text.String()
}
