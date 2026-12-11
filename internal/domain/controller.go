package domain

import (
	"context"
	"errors"
	"time"
)

var (
	ErrNotFound           = errors.New("not found")
	ErrBusy               = errors.New("another interaction is active")
	ErrInvalidConfig      = errors.New("invalid configuration")
	ErrPermissionRequired = errors.New("permission required")
	ErrTargetChanged      = errors.New("target application or selection changed")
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

type CapsuleState struct {
	Phase    CapsulePhase
	Mode     HotkeyMode
	Levels   []float32 // chronological normalized energies, oldest first
	Message  Message
	Duration time.Duration
}

type AskRole string

const (
	AskRoleUser      AskRole = "user"
	AskRoleAssistant AskRole = "assistant"
	AskRoleSystem    AskRole = "system"
)

type AskPhase string

const (
	AskReady     AskPhase = "ready"
	AskListening AskPhase = "listening"
	AskThinking  AskPhase = "thinking"
	AskStreaming AskPhase = "streaming"
	AskComplete  AskPhase = "complete"
	AskFailed    AskPhase = "error"
	AskCancelled AskPhase = "cancelled"
)

type AskMessage struct {
	ID        string
	Role      AskRole
	Text      string
	CreatedAt time.Time
}

type AskAction string

const (
	AskCopy    AskAction = "copy"
	AskReplace AskAction = "replace"
	AskInsert  AskAction = "insert"
)

type AskActionRequest struct {
	SessionID string
	MessageID string
	Action    AskAction
}

// AskSession holds the conversation and the target captured before opening the
// panel. While streaming, the last assistant message contains partial text.
// The session is ephemeral and is discarded when the panel closes.
type AskSession struct {
	ID        string
	Phase     AskPhase
	Target    ActiveAppContext
	Messages  []AskMessage
	Actions   []AskAction
	Status    Message
	CreatedAt time.Time
}

// AppSnapshot is a read-only point-in-time view safe to share with both windows.
// The publisher must not mutate its slices or pointed-to data after publication.
type AppSnapshot struct {
	Revision        uint64
	LibraryRevision uint64 // increases on successful history, dictionary, scene or rule mutations
	Settings        Settings
	Capsule         CapsuleState
	Ask             *AskSession // nil when no Ask panel is open
	Permissions     PermissionStatus
}

// Controller is the UI's only application dependency. Commands can be called
// from worker goroutines. Successful library changes publish a new snapshot.
type Controller interface {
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

	OpenAsk(ctx context.Context) error
	SubmitAsk(ctx context.Context, sessionID, question string) error
	CancelAsk(ctx context.Context, sessionID string) error
	CloseAsk(ctx context.Context, sessionID string) error
	ExecuteAskAction(ctx context.Context, request AskActionRequest) (InjectionResult, error)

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
	DictionaryStore
	SceneStore
	AppStyleStore
}
