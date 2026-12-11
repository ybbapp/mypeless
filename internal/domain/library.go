package domain

import (
	"context"
	"io"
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

type HistoryEntry struct {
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

type DictionaryEntry struct {
	ID            int64    `json:"id,omitempty"`
	Word          string   `json:"word"`
	Category      string   `json:"category,omitempty"`
	Weight        float64  `json:"weight,omitempty"` // zero uses the engine's default weighting
	Pronunciation string   `json:"pronunciation,omitempty"`
	Aliases       []string `json:"aliases,omitempty"`
}

type CorrectionRule struct {
	ID          int64  `json:"id,omitempty"`
	Pattern     string `json:"pattern"`
	Replacement string `json:"replacement"`
	Enabled     bool   `json:"enabled"`
}

type DictionaryFormat string

const (
	DictionaryJSON DictionaryFormat = "json"
	DictionaryCSV  DictionaryFormat = "csv"
	DictionaryTXT  DictionaryFormat = "txt" // import only
)

// DictionaryFile is the JSON exchange model. Storage IDs are omitted on
// export and ignored on import. CSV rows distinguish words and corrections
// with the type column, and carry aliases as a JSON string array in one cell.
type DictionaryFile struct {
	Version     int               `json:"version"`
	Words       []DictionaryEntry `json:"words"`
	Corrections []CorrectionRule  `json:"corrections"`
}

type DictionaryRowType string

const (
	DictionaryWordRow       DictionaryRowType = "dictionary"
	DictionaryCorrectionRow DictionaryRowType = "correction"
)

// DictionaryCSVRow describes columns in order. Only columns for Type apply.
type DictionaryCSVRow struct {
	Type          DictionaryRowType
	Word          string
	Pronunciation string
	WrongPhrase   string
	CorrectPhrase string
	Enabled       bool
	Category      string
	Weight        float64
	Aliases       []string
}

type DictionaryImportRowError struct {
	Row     int // one-based source row or item
	Message Message
}

type DictionaryImportReport struct {
	Accepted          int
	SkippedDuplicates int
	SkippedInvalid    int
	Errors            []DictionaryImportRowError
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
	ID              string    `json:"id"`
	Kind            SceneKind `json:"kind"`
	Name            string    `json:"name"`
	Description     string    `json:"description,omitempty"`
	Prompt          string    `json:"prompt"`
	DictionaryTerms []string  `json:"dictionaryTerms,omitempty"`
	Builtin         bool      `json:"builtin"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

type AppStyleRule struct {
	ID           int64  `json:"id"`
	BundleID     string `json:"bundleId,omitempty"`
	AppName      string `json:"appName,omitempty"`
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

type DictionaryStore interface {
	ListDictionary(ctx context.Context) ([]DictionaryEntry, error)
	GetDictionaryEntry(ctx context.Context, id int64) (DictionaryEntry, error)
	CreateDictionaryEntry(ctx context.Context, entry DictionaryEntry) (DictionaryEntry, error)
	UpdateDictionaryEntry(ctx context.Context, entry DictionaryEntry) (DictionaryEntry, error)
	DeleteDictionaryEntry(ctx context.Context, id int64) error
	ListCorrections(ctx context.Context) ([]CorrectionRule, error)
	GetCorrection(ctx context.Context, id int64) (CorrectionRule, error)
	CreateCorrection(ctx context.Context, rule CorrectionRule) (CorrectionRule, error)
	UpdateCorrection(ctx context.Context, rule CorrectionRule) (CorrectionRule, error)
	DeleteCorrection(ctx context.Context, id int64) error
	// ImportDictionary with preview=true validates and reports without writing.
	ImportDictionary(ctx context.Context, format DictionaryFormat, src io.Reader, preview bool) (DictionaryImportReport, error)
	ExportDictionary(ctx context.Context, format DictionaryFormat, dst io.Writer) error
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
	DictionaryStore
	SceneStore
	AppStyleStore
	LoadSettings(ctx context.Context) (Settings, error) // returns DefaultSettings on a new installation
	SaveSettings(ctx context.Context, settings Settings) error
}
