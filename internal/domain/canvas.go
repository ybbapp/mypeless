package domain

// CanvasDriver selects which agent backend powers the live subtitle canvas.
type CanvasDriver string

const (
	CanvasDriverAuto  CanvasDriver = "auto"  // Prefer local codex when available, otherwise API.
	CanvasDriverCodex CanvasDriver = "codex" // Local codex app-server only.
	CanvasDriverAPI   CanvasDriver = "api"   // OpenAI-compatible tool-calling API only.
)

// SegmentState describes the lifecycle of a single subtitle segment.
type SegmentState string

const (
	SegmentListening SegmentState = "listening" // Tail segment exclusively updated by STT.
	SegmentDraft     SegmentState = "draft"     // Sealed draft waiting for or undergoing agent edit.
	SegmentEdited    SegmentState = "edited"    // Calibrated by the agent.
	SegmentDeleted   SegmentState = "deleted"   // Soft-deleted (kept for stable IDs, excluded on commit).
	SegmentCommitted SegmentState = "committed" // Committed and locked.
)

// CanvasTermKind classifies an inline annotation on a subtitle segment.
type CanvasTermKind string

const (
	TermKindProperNoun CanvasTermKind = "term"       // Proper noun, acronym, brand, or person.
	TermKindCorrection CanvasTermKind = "correction" // Homophone, typo, or speech self-correction.
)

// CanvasTermSource records how a term annotation was produced.
type CanvasTermSource string

const (
	TermSourceVocab    CanvasTermSource = "vocab"    // Matched against the user's vocabulary snapshot.
	TermSourceInferred CanvasTermSource = "inferred" // Identified in context by the agent.
)

// CanvasTermAnnotation marks a proper noun or corrected term inside DisplayText.
type CanvasTermAnnotation struct {
	Text     string           `json:"text"`
	Kind     CanvasTermKind   `json:"kind"`
	Original string           `json:"original,omitempty"`
	Source   CanvasTermSource `json:"source"`
}

// CanvasSpan describes a styled slice of segment text for rendering.
type CanvasSpan struct {
	Text      string           `json:"text"`
	Kind      string           `json:"kind"` // "raw"|"text"|"term"|"correction"|"visual_marker"
	Source    CanvasTermSource `json:"source,omitempty"`
	Original  string           `json:"original,omitempty"`
	OpSeq     uint64           `json:"opSeq,omitempty"`
	CreatedMS int64            `json:"createdMs,omitempty"`
}

// SubtitleSegment is one addressed unit on the live subtitle canvas.
type SubtitleSegment struct {
	ID              string                 `json:"id"`
	Kind            string                 `json:"kind,omitempty"` // "" | "visual_marker"
	RawText         string                 `json:"rawText"`
	DisplayText     string                 `json:"displayText"`
	TranslationText string                 `json:"translationText,omitempty"`
	State           SegmentState           `json:"state"`
	Revision        uint64                 `json:"revision"`
	Provisional     bool                   `json:"provisional,omitempty"`
	Terms           []CanvasTermAnnotation `json:"terms,omitempty"`
	Spans           []CanvasSpan           `json:"spans,omitempty"`
	UpdatedAtMS     int64                  `json:"updatedAtMs"`
}

// CanvasDiffEvent summarizes one mutation on the subtitle canvas for UI cues.
type CanvasDiffEvent struct {
	OpSeq       uint64 `json:"opSeq"`
	Epoch       uint64 `json:"epoch"`
	SegID       string `json:"segId"`
	Op          string `json:"op"`             // "append"|"seal"|"replace"|"delete"|"merge"|"translate"|"annotate"
	Kind        string `json:"kind,omitempty"` // "correction"|"term_fix"|"polish"|"delete"
	OldText     string `json:"oldText,omitempty"`
	NewText     string `json:"newText,omitempty"`
	Reason      string `json:"reason,omitempty"`
	IsBackEdit  bool   `json:"isBackEdit,omitempty"`
	TimestampMS int64  `json:"tsMs"`
}

// AgentCanvasStatus exposes lightweight agent activity and live session
// metrics to the overlay UI. CacheHitPct is -1 when no cache hit data exists.
type AgentCanvasStatus struct {
	Busy          bool   `json:"busy"`
	Driver        string `json:"driver,omitempty"`
	TargetSeg     string `json:"targetSeg,omitempty"`
	LabelKey      string `json:"labelKey,omitempty"`
	Model         string `json:"model,omitempty"`
	TurnCount     int    `json:"turnCount,omitempty"`
	ContextTokens int    `json:"contextTokens,omitempty"`
	CacheHitPct   int    `json:"cacheHitPct"`
	PreviousUsage bool   `json:"previousUsage,omitempty"`
}

// SubtitleCanvas is the read-only snapshot published into CapsuleState.
type SubtitleCanvas struct {
	SessionID   string            `json:"sessionId"`
	Epoch       uint64            `json:"epoch"`
	DocVersion  uint64            `json:"docVersion"`
	Segments    []SubtitleSegment `json:"segments"`
	RecentDiffs []CanvasDiffEvent `json:"recentDiffs,omitempty"`
	AgentStatus AgentCanvasStatus `json:"agentStatus"`
}
