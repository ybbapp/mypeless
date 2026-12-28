package stt

import (
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	omniSampleRate         = 16000
	omniDefaultModelID     = "Qwen3-ASR-1.7B-4bit"
	omniFastDefaultModelID = "Qwen3-ASR-0.6B-4bit"
	omniRAMThresholdBytes  = uint64(12) << 30 // 12 GiB

	omniTokensPerSecond = 28.0
	omniExtraTokens     = 64
	omniMinTokens       = 256
	omniMaxTokens       = 8192

	omniChunkSeconds    = 60.0
	omniMinChunkSeconds = 1.0
	omniCutSearch       = 5 * time.Second
	omniCutWindow       = 100 * time.Millisecond

	omniAudioLayout    = "voxt_swift"
	omniFirstDecodeMS  = 100
	omniDecodeInterval = 1000
	omniMaxSegmentSec  = 30
	omniCacheLimitMB   = 512

	omniContextCharsLimit = 8000
	omni17BContextTerms   = 500
	omni06BContextTerms   = 30

	omniEarlyPiecesAfter  = 20 * time.Second
	omniEarlyPieceMin     = 10 * time.Second
	omniEarlyPieceTarget  = 15 * time.Second
	omniEarlyPieceMax     = 25 * time.Second
	omniEarlyPauseMin     = 300 * time.Millisecond
	omniNormalPiecesAfter = 60 * time.Second
	omniNormalPieceMin    = 20 * time.Second
	omniNormalPieceTarget = 30 * time.Second
	omniNormalPieceMax    = 45 * time.Second
)

// OmniModelSpec describes a curated Qwen3-ASR model supported by sglang-omni.
type OmniModelSpec struct {
	ID            string   `json:"id"`
	Repo          string   `json:"repo"`
	RepoName      string   `json:"repoName"`
	Revision      string   `json:"revision"`
	ModelKind     string   `json:"modelKind"`
	SizeBytes     int64    `json:"sizeBytes"`
	MinRAMGB      int      `json:"minRamGb"`
	ContextTerms  int      `json:"contextTerms"`
	ContextChars  int      `json:"contextChars"`
	Languages     []string `json:"languages"`
	CacheLimitMB  int      `json:"cacheLimitMb"`
	FirstDecodeMS int      `json:"firstDecodeMs"`
	DecodeMS      int      `json:"decodeIntervalMs"`
	MaxSegmentSec int      `json:"maxSegmentSeconds"`
}

// qwenOmniLanguages lists the 30 languages Qwen3-ASR accepts as explicit hints.
var qwenOmniLanguages = []string{
	"zh", "en", "yue", "ar", "de", "fr", "es", "pt", "id", "it", "ko", "ru", "th", "vi",
	"ja", "tr", "hi", "ms", "nl", "sv", "da", "fi", "pl", "cs", "tl", "fa", "el", "hu",
	"mk", "ro",
}

var omniModelCatalog = []OmniModelSpec{
	{
		ID:            "Qwen3-ASR-1.7B-4bit",
		Repo:          "mlx-community/Qwen3-ASR-1.7B-4bit",
		RepoName:      "Qwen3-ASR-1.7B-4bit",
		Revision:      "78a389c776a5483b2d0d4ea5494e11012e0d6159",
		ModelKind:     "qwen3_asr",
		SizeBytes:     1607633106,
		MinRAMGB:      12,
		ContextTerms:  omni17BContextTerms,
		ContextChars:  omniContextCharsLimit,
		Languages:     qwenOmniLanguages,
		CacheLimitMB:  omniCacheLimitMB,
		FirstDecodeMS: omniFirstDecodeMS,
		DecodeMS:      omniDecodeInterval,
		MaxSegmentSec: omniMaxSegmentSec,
	},
	{
		ID:            "Qwen3-ASR-1.7B-8bit",
		Repo:          "mlx-community/Qwen3-ASR-1.7B-8bit",
		RepoName:      "Qwen3-ASR-1.7B-8bit",
		Revision:      "a8379a2e2f9e313c9292cdf1af4055ab56d50d55",
		ModelKind:     "qwen3_asr",
		SizeBytes:     2467859030,
		MinRAMGB:      12,
		ContextTerms:  omni17BContextTerms,
		ContextChars:  omniContextCharsLimit,
		Languages:     qwenOmniLanguages,
		CacheLimitMB:  omniCacheLimitMB,
		FirstDecodeMS: omniFirstDecodeMS,
		DecodeMS:      omniDecodeInterval,
		MaxSegmentSec: omniMaxSegmentSec,
	},
	{
		ID:            "Qwen3-ASR-0.6B-4bit",
		Repo:          "mlx-community/Qwen3-ASR-0.6B-4bit",
		RepoName:      "Qwen3-ASR-0.6B-4bit",
		Revision:      "313d850181767edf09f00a9c289becca70e58cd0",
		ModelKind:     "qwen3_asr",
		SizeBytes:     712781279,
		MinRAMGB:      0,
		ContextTerms:  omni06BContextTerms,
		ContextChars:  omniContextCharsLimit,
		Languages:     qwenOmniLanguages,
		CacheLimitMB:  omniCacheLimitMB,
		FirstDecodeMS: omniFirstDecodeMS,
		DecodeMS:      omniDecodeInterval,
		MaxSegmentSec: omniMaxSegmentSec,
	},
	{
		ID:            "Qwen3-ASR-0.6B-8bit",
		Repo:          "mlx-community/Qwen3-ASR-0.6B-8bit",
		RepoName:      "Qwen3-ASR-0.6B-8bit",
		Revision:      "89e96d92ba34aca20b3e29fb10cc284097d1219f",
		ModelKind:     "qwen3_asr",
		SizeBytes:     1010773761,
		MinRAMGB:      0,
		ContextTerms:  omni06BContextTerms,
		ContextChars:  omniContextCharsLimit,
		Languages:     qwenOmniLanguages,
		CacheLimitMB:  omniCacheLimitMB,
		FirstDecodeMS: omniFirstDecodeMS,
		DecodeMS:      omniDecodeInterval,
		MaxSegmentSec: omniMaxSegmentSec,
	},
}

// OmniModels returns copies of all curated sglang-omni Qwen3-ASR models.
func OmniModels() []OmniModelSpec {
	out := make([]OmniModelSpec, len(omniModelCatalog))
	for i, spec := range omniModelCatalog {
		spec.Languages = slices.Clone(spec.Languages)
		out[i] = spec
	}
	return out
}

// LookupOmniModel resolves a curated model ID (case-insensitively).
func LookupOmniModel(id string) (OmniModelSpec, bool) {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		trimmed = omniDefaultModelID
	}
	for _, spec := range omniModelCatalog {
		if strings.EqualFold(spec.ID, trimmed) || strings.EqualFold(spec.Repo, trimmed) || strings.EqualFold(spec.RepoName, trimmed) {
			spec.Languages = slices.Clone(spec.Languages)
			return spec, true
		}
	}
	return OmniModelSpec{}, false
}

// RecommendOmniModel picks the best model for the host's RAM while preferring
// zero-download reuse of already-installed local weights.
func RecommendOmniModel(totalRAMBytes uint64, installedIDs []string) string {
	installed := make(map[string]bool, len(installedIDs))
	for _, id := range installedIDs {
		if spec, ok := LookupOmniModel(id); ok {
			installed[spec.ID] = true
		}
	}
	if totalRAMBytes > 0 && totalRAMBytes < omniRAMThresholdBytes {
		for _, candidate := range []string{"Qwen3-ASR-0.6B-8bit", "Qwen3-ASR-0.6B-4bit"} {
			if installed[candidate] {
				return candidate
			}
		}
		return omniFastDefaultModelID
	}
	for _, candidate := range []string{"Qwen3-ASR-1.7B-4bit", "Qwen3-ASR-1.7B-8bit", "Qwen3-ASR-0.6B-8bit", "Qwen3-ASR-0.6B-4bit"} {
		if installed[candidate] {
			return candidate
		}
	}
	return omniDefaultModelID
}

func omniTokenBudget(d time.Duration) int {
	n := int(math.Ceil(max(d.Seconds(), 0)*omniTokensPerSecond)) + omniExtraTokens
	return min(max(n, omniMinTokens), omniMaxTokens)
}

func omniLanguageHint(code string) string {
	trimmed := strings.TrimSpace(code)
	if automaticLanguage(trimmed) {
		return ""
	}
	lower := strings.ToLower(strings.ReplaceAll(trimmed, "_", "-"))
	base, _, _ := strings.Cut(lower, "-")
	switch {
	case lower == "yue" || strings.HasPrefix(lower, "yue-") || lower == "zh-hk":
		return "yue"
	case base == "fil":
		return "tl"
	}
	for _, supported := range qwenOmniLanguages {
		if lower == supported || base == supported {
			return supported
		}
	}
	return ""
}

type omniContextBias struct {
	context string
	terms   []string
}

func (s OmniModelSpec) buildContextBias(hints []string) omniContextBias {
	maxTerms := s.ContextTerms
	if maxTerms <= 0 {
		return omniContextBias{}
	}
	maxChars := s.ContextChars
	if maxChars <= 0 {
		maxChars = omniContextCharsLimit
	}
	var terms []string
	seen := make(map[string]bool, len(hints))
	chars := 0
	for _, h := range hints {
		h = strings.Join(strings.Fields(h), " ")
		key := strings.ToLower(h)
		if h == "" || seen[key] {
			continue
		}
		next := chars + utf8.RuneCountInString(h)
		if len(terms) > 0 {
			next++
		}
		if len(terms) > 0 && next > maxChars {
			break
		}
		seen[key] = true
		terms = append(terms, h)
		chars = next
		if len(terms) >= maxTerms || chars >= maxChars {
			break
		}
	}
	return omniContextBias{
		context: strings.Join(terms, "\n"),
		terms:   terms,
	}
}

const (
	omniShrankMinRunes     = 32
	omniShrankRelNumerator = 85 // >15% relative shrink triggers fallback
	omniShrankRelDenom     = 100
	omniShrankMaxAbsLoss   = 15
)

func normalizedTranscriptRuneCount(text string) int {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0
	}
	var count int
	inSpace := false
	for _, r := range trimmed {
		if unicode.IsSpace(r) {
			if !inSpace {
				count++
				inSpace = true
			}
			continue
		}
		inSpace = false
		count++
	}
	return count
}

func TranscriptShrank(longest int, text string) bool {
	if longest < omniShrankMinRunes {
		return false
	}
	kept := normalizedTranscriptRuneCount(text)
	lost := longest - kept
	if lost <= 0 {
		return false
	}
	return kept*omniShrankRelDenom < longest*omniShrankRelNumerator || lost >= omniShrankMaxAbsLoss
}
func RecommendedOmniModelForHost() string { return RecommendOmniModel(detectTotalRAMBytes(), nil) }
