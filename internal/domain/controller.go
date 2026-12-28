package domain

import (
	"context"
	"errors"
	"slices"
	"time"
)

var (
	ErrNotFound           = errors.New("not found")
	ErrBusy               = errors.New("another interaction is active")
	ErrInvalidConfig      = errors.New("invalid configuration")
	ErrPermissionRequired = errors.New("permission required")
	ErrTargetChanged      = errors.New("target application or selection changed")
	ErrSecureField        = errors.New("focused field is a password field")
	ErrSecureInput        = errors.New("secure keyboard input is enabled")
	ErrPasteUnconfirmed   = errors.New("paste could not be confirmed")
	ErrNoPhoneAudio       = errors.New("no phone audio received")
	ErrNoSpeech           = errors.New("no speech detected")
)

// Message references a localization key. Args are positional formatting
// values, and must not include credentials or raw provider errors.
type Message struct {
	Key  string
	Args []any
}

type CapsulePhase string

const (
	CapsuleIdle         CapsulePhase = "idle"
	CapsuleListening    CapsulePhase = "listening"
	CapsuleTranscribing CapsulePhase = "transcribing"
	CapsulePolishing    CapsulePhase = "polishing"
	CapsuleInjecting    CapsulePhase = "injecting"
	CapsuleSuccess      CapsulePhase = "success"
	CapsuleError        CapsulePhase = "error"
	CapsuleCancelled    CapsulePhase = "cancelled"
)

type CapsuleStage string

const (
	StageNone             CapsuleStage = ""
	StageStoppingAudio    CapsuleStage = "stopping_audio"
	StageSTTConnecting    CapsuleStage = "stt_connecting"
	StageSTTWaiting       CapsuleStage = "stt_waiting"
	StageSTTFinalizing    CapsuleStage = "stt_finalizing"
	StageSTTFallback      CapsuleStage = "stt_fallback"
	StageCanvasFinalizing CapsuleStage = "canvas_finalizing"
	StageAIWaiting        CapsuleStage = "ai_waiting"
	StageAIStreaming      CapsuleStage = "ai_streaming"
	StageInjecting        CapsuleStage = "injecting"
)

type LiveRevision struct {
	Revision uint64 `json:"revision,omitempty"`
	OldText  string `json:"oldText,omitempty"`
	NewText  string `json:"newText,omitempty"`
}

// CaptionTelemetry carries lightweight, cross-device observability metrics for
// the active caption or capsule surface. All fields use omitempty so legacy
// clients and cloud-only paths incur zero unnecessary payload overhead.
// Compatible with Mac sglang-omni, Apple Speech, cloud STT, and future iOS
// local WhisperKit (ComputeHost: "local", STTBackend: "ANE").
type CaptionTelemetry struct {
	STTEngine       string  `json:"sttEngine,omitempty"`
	STTBackend      string  `json:"sttBackend,omitempty"`
	STTModel        string  `json:"sttModel,omitempty"`
	ComputeHost     string  `json:"computeHost,omitempty"` // "local" | "mac" | "cloud"
	AudioDurationMS int64   `json:"audioDurationMs,omitempty"`
	STTFirstMS      int64   `json:"sttFirstMs,omitempty"`
	STTLatencyMS    int64   `json:"sttLatencyMs,omitempty"`
	STTRTF          float32 `json:"sttRtf,omitempty"`
	LLMTTFTMS       int64   `json:"llmTtftMs,omitempty"`
	LLMLatencyMS    int64   `json:"llmLatencyMs,omitempty"`
	LLMTokensPerSec float64 `json:"llmTokensPerSec,omitempty"`
	STTMemMB        int     `json:"sttMemMb,omitempty"`
	STTMemPeakMB    int     `json:"sttMemPeakMb,omitempty"`
}

// IsEmpty reports whether no meaningful telemetry metric has been populated.
func (t CaptionTelemetry) IsEmpty() bool {
	return t.STTEngine == "" && t.STTBackend == "" && t.STTModel == "" &&
		t.STTFirstMS <= 0 && t.STTLatencyMS <= 0 && t.STTRTF <= 0 &&
		t.LLMTTFTMS <= 0 && t.LLMLatencyMS <= 0 && t.STTMemMB <= 0
}

type VisualThumb struct {
	Seq       int    `json:"seq"`
	Marker    string `json:"marker"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	ThumbJPEG []byte `json:"-"`
}

// VisualAnchor captures the speech position locked when a visual capture begins
// (typically at mouse-down during box selection, or trigger time for quick capture).
type VisualAnchor struct {
	AnchorAtMS int64
	RawFull    string
	Captured   bool
}

type CapsuleState struct {
	LiveRevision      *LiveRevision     `json:"liveRevision,omitempty"`
	Canvas            *SubtitleCanvas   `json:"canvas,omitempty"`
	Telemetry         *CaptionTelemetry `json:"telemetry,omitempty"`
	Phase             CapsulePhase
	Stage             CapsuleStage `json:"stage,omitempty"`
	StageStartedAt    time.Time    `json:"stageStartedAt,omitempty"`
	StageDetail       string       `json:"stageDetail,omitempty"`
	Mode              HotkeyMode
	Levels            []float32 // chronological normalized energies, oldest first
	Message           Message
	Duration          time.Duration
	PartialText       string // live transcript, when supported by STT
	ResultText        string
	PolishedText      string
	AIModel           string
	AIProvider        string
	STTModel          string
	NeedsManualCopy   bool
	CopiedToClipboard bool
	FocusDrifted      bool
	ReturnAppName     string
	CanSkipPolish     bool   // true during CapsulePolishing
	Language          string // effective recognition language (e.g. "auto", "zh-CN", "en-US")
	AudioSource       string // "local" or "lan"
	STTRoute          string // "local" or "cloud"
	VisualCount       int           `json:"visualCount,omitempty"`
	VisualThumbs      []VisualThumb `json:"visualThumbs,omitempty"`
	VisualNotice      Message       `json:"visualNotice,omitempty"`
	OCRContextReady   bool          `json:"ocrContextReady,omitempty"`
}

// AppSnapshot is a read-only point-in-time view safe to share with both windows.
// The publisher must not mutate its slices or pointed-to data after publication.
type AppSnapshot struct {
	Sync            SyncSnapshot
	Revision        uint64
	LibraryRevision uint64 // increases on successful history, scene or rule mutations
	Settings        Settings
	Capsule         CapsuleState
	Buffer          BufferSnapshot
	Permissions     PermissionStatus
}

// Clone returns a copy of the snapshot with mutable slices and pointers
// detached from the published value.
func (s AppSnapshot) Clone() AppSnapshot {
	s.Buffer = s.Buffer.Clone()
	if s.Capsule.Levels != nil {
		s.Capsule.Levels = slices.Clone(s.Capsule.Levels)
	}
	if s.Capsule.Message.Args != nil {
		s.Capsule.Message.Args = slices.Clone(s.Capsule.Message.Args)
	}
	if s.Capsule.VisualNotice.Args != nil {
		s.Capsule.VisualNotice.Args = slices.Clone(s.Capsule.VisualNotice.Args)
	}
	if s.Capsule.VisualThumbs != nil {
		thumbs := make([]VisualThumb, len(s.Capsule.VisualThumbs))
		for i, th := range s.Capsule.VisualThumbs {
			thumbs[i] = th
			if th.ThumbJPEG != nil {
				thumbs[i].ThumbJPEG = slices.Clone(th.ThumbJPEG)
			}
		}
		s.Capsule.VisualThumbs = thumbs
	}
	if s.Capsule.LiveRevision != nil {
		rev := *s.Capsule.LiveRevision
		s.Capsule.LiveRevision = &rev
	}
	if s.Capsule.Telemetry != nil {
		tel := *s.Capsule.Telemetry
		s.Capsule.Telemetry = &tel
	}
	if s.Sync.LastErrorArgs != nil {
		s.Sync.LastErrorArgs = slices.Clone(s.Sync.LastErrorArgs)
	}
	return s
}

// Controller is the UI's only application dependency. Commands can be called
// from worker goroutines. Successful library changes publish a new snapshot.
type Controller interface {
	ProviderCommands
	SyncCommands
	// Snapshot returns immediately. Subscribe emits the current snapshot
	// first and closes on context cancellation. Slow readers can skip
	// intermediate snapshots and eventually receive the latest version.
	Snapshot() AppSnapshot
	Subscribe(ctx context.Context) <-chan AppSnapshot

	// StartRecording and StopRecording acknowledge command completion;
	// transcription, streaming and injection progress arrive via Subscribe.
	// A command's context covers its acknowledgement. Cancel commands stop
	// the associated interaction after acknowledgement if it is still active.
	StartRecording(ctx context.Context, mode HotkeyMode) error
	StopRecording(ctx context.Context) error
	CancelRecording(ctx context.Context) error

	SkipPolish(ctx context.Context) error
	ResetCanvasSession(ctx context.Context) error
	CycleSTTLanguage(ctx context.Context) error
	CopyCapsuleResult(ctx context.Context) error
	InsertCapsuleResultHere(ctx context.Context) error

	UpdateSettings(ctx context.Context, settings Settings) error
	SetLanguage(ctx context.Context, language Language) error
	SetTheme(ctx context.Context, theme Theme) error
	ListAudioDevices(ctx context.Context) ([]AudioDevice, error)
	HasCredential(ctx context.Context, key string) (bool, error)
	SetCredential(ctx context.Context, key string, value []byte) error
	DeleteCredential(ctx context.Context, key string) error
	TestSTTConnection(ctx context.Context, config STTConfig) error
	TestLLMConnection(ctx context.Context, config LLMConfig) error
	ListLLMModels(ctx context.Context, config LLMConfig) ([]string, error)
	CheckPermissions(ctx context.Context) (PermissionStatus, error)
	RequestPermission(ctx context.Context, permission Permission) (PermissionState, error)
	OpenPermissionSettings(ctx context.Context, permission Permission) error

	HistoryStore
	SceneStore
	ResetScene(ctx context.Context, id string) error
	AppStyleStore
}

// FocusReturnController defines optional commands for returning focus to the
// original dictation target app or inserting a recovered result back into it.
type FocusReturnController interface {
	ReturnToTargetApp(ctx context.Context) error
	InsertCapsuleResultIntoOriginal(ctx context.Context) error
}

// VisualCaptureController defines optional commands for anchored screenshot
// insertion and per-attachment removal during an active recording session.
type VisualCaptureController interface {
	SnapshotVisualAnchor() VisualAnchor
	AddVisualCaptureWithAnchor(data []byte, mime string, width, height int, anchor VisualAnchor) bool
	RemoveVisualCapture(seq int) bool
}
