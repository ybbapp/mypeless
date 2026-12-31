package domain

import (
	"context"
	"strconv"
	"strings"
	"time"
)

type LLMCallUsage struct {
	Provider, Model                                              string
	InputTokens, CacheReadTokens, CacheWriteTokens, OutputTokens int64
	InputIncludesCache                                           bool
	DurationMS, TTFTMS                                           int64
	TokensPerSec                                                 float64
}

type usageObserverKey struct{}

func WithLLMUsageObserver(ctx context.Context, fn func(LLMCallUsage)) context.Context {
	return context.WithValue(ctx, usageObserverKey{}, fn)
}

func EmitLLMUsage(ctx context.Context, usage LLMCallUsage) {
	if observe, _ := ctx.Value(usageObserverKey{}).(func(LLMCallUsage)); observe != nil {
		observe(usage)
	}
}

// STTMetrics carries runtime timing and memory metrics reported by an STT
// engine for a streaming update or final transcription.
type STTMetrics struct {
	Engine          string
	Backend         string
	Model           string
	ComputeHost     string
	AudioDurationMS int64
	FirstMS         int64
	LatencyMS       int64
	RTF             float32
	MemMB           int
	MemPeakMB       int
	Partial         bool
}

type sttMetricsObserverKey struct{}

// WithSTTMetricsObserver attaches a callback that receives STT latency, RTF,
// and process memory samples without changing the STTEngine interface.
func WithSTTMetricsObserver(ctx context.Context, fn func(STTMetrics)) context.Context {
	return context.WithValue(ctx, sttMetricsObserverKey{}, fn)
}

// EmitSTTMetrics notifies any STT metrics observer attached to ctx.
func EmitSTTMetrics(ctx context.Context, metrics STTMetrics) {
	if observe, _ := ctx.Value(sttMetricsObserverKey{}).(func(STTMetrics)); observe != nil {
		observe(metrics)
	}
}

type TranscribeOptions struct {
	Config            STTConfig
	ContextualStrings []string
}

type VocabCard string

const (
	VocabCardNone   VocabCard = ""
	VocabCardYellow VocabCard = "yellow"
	VocabCardRed    VocabCard = "red"
)

type VocabResolutionItem struct {
	Word   string `json:"word"`
	Action string `json:"action"`
	Target string `json:"target,omitempty"`
	Note   string `json:"note,omitempty"`
}

type VocabResolution struct {
	RunID      string                `json:"runId"`
	ResolvedAt time.Time             `json:"resolvedAt"`
	Dismissed  bool                  `json:"dismissed"`
	Items      []VocabResolutionItem `json:"items"`
}

type VocabularyWord struct {
	Card           VocabCard
	FlaggedAt      int64
	FlagHistoryIDs []int64
	RejectedBy     string
	FlagContext    string
	RejectedAt     int64
	Text           string
	Pinned         bool
	Seed           bool
	Aliases        []string  `json:",omitempty"`
	Count          int       `json:",omitempty"`
	LastUsed       time.Time `json:",omitempty,omitzero"`
	DeviceID       string    `json:",omitempty"`
	PrevGroup      string    `json:",omitempty"`
	Category       string    `json:",omitempty"`
	Tags           []string  `json:"tags,omitempty"`
}

type VocabularyCorrection struct {
	From, To        string
	Count           int
	LastUsed        time.Time
	Pinned, Blocked bool
	DeviceID        string
	Source          string // "manual" or "learned"
}

type VocabularyEditor interface {
	Words() []VocabularyWord
	SetWord(word string, pinned bool) error
	FlagWord(word string) error
	UnflagWord(word string) error
	RejectWord(word string) error
	RestoreWord(word string) error
	ListBlocked() []VocabularyWord
	LastResolution() *VocabResolution
}

// VocabularyDetailEditor exposes the full management list, including red and
// yellow cards. Words keeps its existing selection for prompt consumers.
type VocabularyDetailEditor interface {
	VocabularyEditor
	ListWords() []VocabularyWord
	UpdateWordMeta(text string, aliases []string, category string) error
}

// VocabularyTagsEditor is an optional extension to VocabularyDetailEditor
// that updates multi-label tags directly.
type VocabularyTagsEditor interface {
	VocabularyDetailEditor
	UpdateWordTags(text string, aliases []string, tags []string) error
}

type VocabularyCorrectionsEditor interface {
	VocabularyEditor
	Corrections() []VocabularyCorrection
	AddCorrection(from, to string) error
	UpdateCorrection(oldFrom, newFrom, newTo string) error
	RemoveCorrection(from string) error
}

type Vocabulary interface {
	VocabularyEditor
	Hints(ActiveAppContext) []string
	Learn(raw, processed string) error
}

type Transcription struct {
	Text     string
	Language string
}

// STTEngine resolves Config.CredentialKey through its injected SecretStore.
type STTEngine interface {
	ID() STTProvider
	Name() string
	RequiresAPIKey() bool         // describes the default endpoint
	SupportedLanguages() []string // BCP 47 tags; empty means no fixed list
	Transcribe(ctx context.Context, audio AudioBuffer, opts TranscribeOptions) (Transcription, error)
	TestConnection(ctx context.Context, config STTConfig) error
}

type PartialTranscript struct {
	Text     string
	Final    bool
	Language string
}

type StreamingSTTSession interface {
	PushAudio(chunk AudioChunk) error
	Finish(ctx context.Context) (Transcription, error)
	Cancel() error
}

// IncrementalStreamingSTTSession is an optional extension for streaming sessions
// that can finalize incrementally without forcing a full trailing replay window.
type IncrementalStreamingSTTSession interface {
	StreamingSTTSession
	FinishIncremental(ctx context.Context) (Transcription, bool, error)
}

// StreamingSTTEngine is an optional extension for engines with live transcription.
type StreamingSTTEngine interface {
	STTEngine
	StartStream(ctx context.Context, opts TranscribeOptions, onPartial func(PartialTranscript)) (StreamingSTTSession, error)
}

type STTRegistry interface {
	Engine(provider STTProvider) (STTEngine, error) // ErrNotFound for unregistered IDs
	Engines() []STTEngine
}

type PolishSceneRule struct {
	ID            string
	SceneID       string
	Body          string
	InheritGlobal bool
}

const FullASRReplayToken = "[[RETRANSCRIBE_FULL_AUDIO]]"

type PolishRequest struct {
	PersonalStyleExamples []string
	RecentContext         string
	Text                  string
	Language              string
	Scene                 Scene
	App                   ActiveAppContext
	Instructions          string

	GlobalInstructions string
	Glossary           string
	RecalledGlossary   string
	StaticSceneRules   []PolishSceneRule
	ActiveRuleID       string
	ActiveRuleOverflow string
	IgnoreGlobal       bool
	StructuredPrompt   bool
	PromptCacheKey     string
	CanRequestFullASR  bool
	PolishStyle        string
	Images             []ImageAttachment
	ScreenContext      string
}

type ImageAttachment struct {
	Seq          int    `json:"seq"`
	Marker       string `json:"marker,omitempty"`
	CapturedAtMS int64  `json:"capturedAtMs"`
	AnchorAtMS   int64  `json:"anchorAtMs,omitempty"`
	MIME         string `json:"mime"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	Data         []byte `json:"-"`
	ThumbJPEG    []byte `json:"-"`
	LocalPath    string `json:"localPath,omitempty"`
}

// VisualMarker returns the canonical inline placeholder for screenshot seq,
// e.g. "[img_1]".
func VisualMarker(seq int) string {
	if seq <= 0 {
		seq = 1
	}
	return "[img_" + strconv.Itoa(seq) + "]"
}

type TranslateRequest struct {
	Text           string
	SourceLanguage string
	TargetLanguage string
}

type CompletionRole string

const (
	CompletionRoleUser      CompletionRole = "user"
	CompletionRoleAssistant CompletionRole = "assistant"
	CompletionRoleSystem    CompletionRole = "system"
)

type CompletionMessage struct {
	Role   CompletionRole
	Text   string
	Images []ImageAttachment
}

type CompletionRequest struct {
	Instructions string
	Messages     []CompletionMessage
}

// LLMClient resolves config.CredentialKey through its injected SecretStore.
type LLMClient interface {
	Polish(ctx context.Context, config LLMConfig, request PolishRequest) (string, error)
	Translate(ctx context.Context, config LLMConfig, request TranslateRequest) (string, error)
	Complete(ctx context.Context, config LLMConfig, request CompletionRequest) (string, error)
	TestConnection(ctx context.Context, config LLMConfig) error
	ListModels(ctx context.Context, config LLMConfig) ([]string, error)
}

// StripPolishMarkers also accepts individual streaming chunks, preserving whitespace.
func StripPolishMarkers(source, text string) string {
	if strings.ContainsAny(source, "【】") {
		return text
	}
	return strings.Map(func(r rune) rune {
		if r == '【' || r == '】' {
			return -1
		}
		return r
	}, text)
}

type LivePolishRequest struct {
	PrevDraft    string
	Delta        string
	Replace      string // non-empty: replace this span in PrevDraft with Delta, do not append
	Language     string
	Instructions string

	Scene              Scene
	App                ActiveAppContext
	GlobalInstructions string
	Glossary           string
	StaticSceneRules   []PolishSceneRule
	ActiveRuleID       string
	ActiveRuleOverflow string
	IgnoreGlobal       bool
	StructuredPrompt   bool
	PromptCacheKey     string
}

type LivePolishClient interface {
	PolishLiveDelta(context.Context, LLMConfig, LivePolishRequest) (string, error)
}

type StreamingLLMClient interface {
	LLMClient
	PolishStream(ctx context.Context, config LLMConfig, request PolishRequest, onDelta func(delta string)) (string, error)
	TranslateStream(ctx context.Context, config LLMConfig, request TranslateRequest, onDelta func(delta string)) (string, error)
}

// SecretStore keeps credential values out of Settings, history and UI snapshots.
// Get returns ErrNotFound for a missing key. Delete is safe to repeat.
type SecretStore interface {
	Get(ctx context.Context, key string) ([]byte, error)
	Set(ctx context.Context, key string, value []byte) error
	Delete(ctx context.Context, key string) error
}
