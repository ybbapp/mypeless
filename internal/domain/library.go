package domain

import (
	"context"
	"strings"
	"time"
)

type OutputStatus string

const (
	OutputInserted OutputStatus = "inserted"
	OutputCopied   OutputStatus = "copied"
	OutputSkipped  OutputStatus = "skipped"
	OutputPartial  OutputStatus = "partial"
	OutputFailed   OutputStatus = "failed"
)

type PolishStatus string

const (
	PolishNone     PolishStatus = "none"      // pure dictation without AI polish
	PolishFastPath PolishStatus = "fast_path" // short utterance bypassed LLM polish
	PolishDone     PolishStatus = "polished"  // AI polish or translation succeeded
	PolishSkipped  PolishStatus = "skipped"   // user skipped AI polish
	PolishFailed   PolishStatus = "failed"    // AI polish failed/timed out/empty, fell back to raw text
)

type HistoryEntry struct {
	LLMFeature         UsageFeature `json:"-"`
	LLMModel           string       `json:"-"`
	LLMInputTokens     int64        `json:"-"`
	LLMCacheReadTokens int64        `json:"-"`
	LLMOutputTokens    int64        `json:"-"`
	LLMDurationMS      int64        `json:"-"`
	LLMTokensPerSec    float64      `json:"-"`
	LLMCostUSD         float64      `json:"-"`
	LLMLocalFree       bool         `json:"-"`
	LLMUnpriced        bool         `json:"-"`

	ID            int64
	CreatedAt     time.Time
	RawText       string
	ProcessedText string
	Language      string
	Duration      time.Duration
	Mode          HotkeyMode
	Provider      STTProvider
	LLMProvider   string
	BundleID      string
	AppName       string
	SceneID       string
	SceneName     string
	OutputStatus  OutputStatus
	OutputMessage Message
	PolishStatus  PolishStatus
	PolishMessage Message
	AudioPath     string
}

// EffectivePolishStatus returns the stored PolishStatus, or derives a compatible
// status for legacy entries created before polish_status existed.
func (e HistoryEntry) EffectivePolishStatus() PolishStatus {
	if e.PolishStatus != "" {
		return e.PolishStatus
	}
	if e.ProcessedText != "" && strings.TrimSpace(e.ProcessedText) != strings.TrimSpace(e.RawText) {
		return PolishDone
	}
	if e.SceneID != "" || e.LLMProvider != "" {
		return PolishDone
	}
	if e.LLMFeature == UsageFeaturePolish && e.LLMInputTokens+e.LLMOutputTokens == 0 && e.SceneID == "" && e.LLMProvider == "" {
		return PolishFailed
	}
	return PolishNone
}

type HistoryQuery struct {
	Search string // searches raw and processed text; empty lists all entries
	From   time.Time
	Before time.Time
	Limit  int // zero selects a storage default
	Offset int
}

type HistoryPage struct {
	Entries []HistoryEntry
	Total   int // matched entries before pagination
}

type HistoryStats struct {
	TotalRecordings int
	TotalWords      int
	TotalDuration   time.Duration
}

type SceneKind string

const (
	ScenePolish       SceneKind = "polish"
	SceneEmail        SceneKind = "email"
	SceneCodeComment  SceneKind = "code_comment"
	SceneTranslation  SceneKind = "translation"
	SceneMeetingNotes SceneKind = "meeting_notes"
	SceneSocialReply  SceneKind = "social_reply"
	SceneCustom       SceneKind = "custom"
)

type Scene struct {
	ID          string    `json:"id"`
	Kind        SceneKind `json:"kind"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Prompt      string    `json:"prompt"`
	Builtin     bool      `json:"builtin"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

type AppStyleRule struct {
	ID           int64  `json:"id"`
	BundleID     string `json:"bundleId,omitempty"`
	AppName      string `json:"appName,omitempty"`
	Host         string `json:"host,omitempty"`
	SceneID      string `json:"sceneId,omitempty"`
	Instructions string `json:"instructions,omitempty"`
	Enabled      bool   `json:"enabled"`
}

// IDs are set by storage on create and supplied by the caller on update.
// Get, update and delete return ErrNotFound for missing IDs.
type HistoryStore interface {
	CreateHistory(ctx context.Context, entry HistoryEntry) (HistoryEntry, error)
	GetHistory(ctx context.Context, id int64) (HistoryEntry, error)
	UpdateHistory(ctx context.Context, entry HistoryEntry) (HistoryEntry, error)
	DeleteHistory(ctx context.Context, id int64) error
	ClearHistory(ctx context.Context) error
	// SearchHistory returns newest first, breaking equal timestamps by descending ID.
	SearchHistory(ctx context.Context, query HistoryQuery) (HistoryPage, error)
	HistoryStats(ctx context.Context, query HistoryQuery) (HistoryStats, error) // ignores pagination
}

type SceneStore interface {
	// ListScenes and GetScene include built-ins. SaveScene creates a custom
	// scene for an empty ID and updates an existing scene for a known ID.
	ListScenes(ctx context.Context) ([]Scene, error)
	GetScene(ctx context.Context, id string) (Scene, error)
	SaveScene(ctx context.Context, scene Scene) (Scene, error)
	DeleteScene(ctx context.Context, id string) error
}

type AppStyleStore interface {
	ListAppStyleRules(ctx context.Context) ([]AppStyleRule, error)
	GetAppStyleRule(ctx context.Context, id int64) (AppStyleRule, error)
	SaveAppStyleRule(ctx context.Context, rule AppStyleRule) (AppStyleRule, error)
	DeleteAppStyleRule(ctx context.Context, id int64) error
}

type Store interface {
	HistoryStore
	SceneStore
	AppStyleStore
	LoadSettings(ctx context.Context) (Settings, error) // returns DefaultSettings on a new installation
	SaveSettings(ctx context.Context, settings Settings) error
}
