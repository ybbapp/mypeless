package domain

import (
	"context"
	"slices"
)

// BufferPhase describes the lifecycle of the persistent editable voice buffer.
type BufferPhase string

const (
	BufferClosed    BufferPhase = "closed"
	BufferRecording BufferPhase = "recording" // Initial or follow-up voice capture in progress.
	BufferMerging   BufferPhase = "merging"   // AI is merging follow-up speech into the draft.
	BufferEditing   BufferPhase = "editing"   // Persistent draft waiting for edit, append, or send.
	BufferSending   BufferPhase = "sending"   // Switching back to the target app and injecting text.
	BufferError     BufferPhase = "error"     // Merge or send failed; draft is preserved.
)

// BufferRevisionSource identifies what produced a buffer revision boundary.
type BufferRevisionSource string

const (
	RevSTT     BufferRevisionSource = "stt"
	RevUser    BufferRevisionSource = "user"
	RevAIMerge BufferRevisionSource = "ai_merge"
	RevClear   BufferRevisionSource = "clear"
)

// BufferRevision records a boundary snapshot of the buffer draft for undo.
type BufferRevision struct {
	Rev         uint64               `json:"rev"`
	Source      BufferRevisionSource `json:"source"`
	Text        string               `json:"text"`
	Summary     string               `json:"summary,omitempty"`
	CreatedAtMS int64                `json:"createdAtMs"`
}

// BufferConflict holds a pending AI merge whose base revision is stale because
// the user edited the draft while merging was in flight.
type BufferConflict struct {
	BaseRev   uint64 `json:"baseRev"`
	Proposed  string `json:"proposed"`
	Summary   string `json:"summary,omitempty"`
	NewSpeech string `json:"newSpeech,omitempty"`
}

// BufferSnapshot is the read-only state of the persistent editable voice buffer
// published inside AppSnapshot.
type BufferSnapshot struct {
	SessionID      string           `json:"sessionId"`
	Phase          BufferPhase      `json:"phase"`
	Visible        bool             `json:"visible"`
	DraftRev       uint64           `json:"draftRev"`
	DraftText      string           `json:"draftText"`
	PendingSpeech  string           `json:"pendingSpeech,omitempty"`
	LastSummary    string           `json:"lastSummary,omitempty"`
	CanUndo        bool             `json:"canUndo"`
	UndoLabelKey   string           `json:"undoLabelKey,omitempty"` // "buffer.undoAI" | "buffer.undoClear"
	DiffHighlights []CanvasSpan     `json:"diffHighlights,omitempty"`
	Conflict       *BufferConflict  `json:"conflict,omitempty"`
	InitialTarget  ActiveAppContext `json:"initialTarget"`
	ActiveTarget   ActiveAppContext `json:"activeTarget"`
	TargetPinned   bool             `json:"targetPinned"`
	RoundCount     int              `json:"roundCount"`
	Message        Message          `json:"message"`
	Driver         string           `json:"driver,omitempty"`
	Model          string           `json:"model,omitempty"`
	CacheHitPct    int              `json:"cacheHitPct"` // -1 when no cache hit data exists
}

// Clone returns a deep copy of the snapshot so callers cannot mutate slices or
// pointed-to values stored in a published snapshot.
func (s BufferSnapshot) Clone() BufferSnapshot {
	if s.DiffHighlights != nil {
		s.DiffHighlights = slices.Clone(s.DiffHighlights)
	}
	if s.Conflict != nil {
		c := *s.Conflict
		s.Conflict = &c
	}
	if s.Message.Args != nil {
		s.Message.Args = slices.Clone(s.Message.Args)
	}
	return s
}

// BufferController defines optional commands for the persistent editable voice
// buffer. Keeping it separate from Controller avoids breaking existing mocks.
type BufferController interface {
	BufferSnapshot() BufferSnapshot
	StartBufferRecording(ctx context.Context) error
	ApplyBufferEdit(ctx context.Context, text string) error
	UndoBufferRevision(ctx context.Context) error
	ResolveBufferConflict(ctx context.Context, apply bool) error
	ClearBuffer(ctx context.Context) error
	CloseBuffer(ctx context.Context) error
	SetBufferTargetPinned(ctx context.Context, pinned bool) error
	RetryBufferMerge(ctx context.Context) error
	SkipBufferMerge(ctx context.Context) error
	CommitBufferSend(ctx context.Context, finalText string) error
	PinDictationToBuffer(ctx context.Context) error
}
