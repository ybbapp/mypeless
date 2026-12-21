package domain

import (
	"context"
	"time"
)

type HarnessSession struct {
	ID                 string
	ThreadID           string
	Harness            string
	Provider           string
	Model              string
	ReasoningEffort    string
	StartedAt          time.Time
	UpdatedAt          time.Time
	EndedAt            time.Time
	TurnCount          int
	TotalInputTokens   int64
	TotalCachedTokens  int64
	TotalOutputTokens  int64
	LastRotationReason string
	Preview            string
}

type HarnessTurn struct {
	ID             string
	SessionID      string
	TurnIndex      int // One-based within the thread.
	Kind           string
	DictationID    int64 // Zero until a dictation entry exists.
	AppName        string
	SceneID        string
	RawInput       string
	ContextSummary string
	PromptDelta    string
	OutputText     string
	ToolCallsJSON  string
	InputTokens    int64
	CachedTokens   int64
	OutputTokens   int64
	DurationMS     int64
	EarlyExit      bool
	RotationReason string
	ErrorMessage   string
	CreatedAt      time.Time
}

type HarnessHistoryFilter struct{ Limit, Offset int }

type HarnessHistoryReader interface {
	ListHarnessSessions(ctx context.Context, limit, offset int) ([]HarnessSession, error)
	GetHarnessSessionTurns(ctx context.Context, sessionID string) ([]HarnessTurn, error)
}

type HarnessHistoryStore interface {
	HarnessHistoryReader
	AppendHarnessTurn(context.Context, HarnessSession, HarnessTurn) error
	LinkHarnessTurn(context.Context, string, int64) error
	EndHarnessSession(context.Context, string, time.Time) error
	DeleteHarnessSession(context.Context, string) error
}
