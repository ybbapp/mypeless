package domain

import (
	"context"
	"time"
)

type AudioDevice struct {
	ID         string
	Name       string
	Default    bool
	Remote     bool
	Continuity bool // true for iPhone/iPad Continuity Camera microphones
	Virtual    bool // true for virtual/loopback drivers (e.g. eqMac, BlackHole)
}

type RecordingOptions struct {
	PhoneControllerID string // Bind a phone trial to the controller selected at press time.
	Trial             bool   // Discard incomplete phone tracks on controller loss.
	DeviceID          string // empty selects the system default
	MaxDuration       time.Duration
}

// AudioFormat describes interleaved, normalized float32 PCM. Frame i starts
// at Samples[i*Channels]. SampleRate is in Hz.
type AudioFormat struct {
	SampleRate int
	Channels   int
}

type AudioChunk struct {
	Format  AudioFormat
	Samples []float32
	Offset  time.Duration // time from the start of the recording to this chunk
}

type AudioBuffer struct {
	Format   AudioFormat
	Samples  []float32
	Duration time.Duration
}

// AudioRecorder owns one recording at a time. Start's context covers startup.
// Stop releases the microphone and returns the complete buffer. On cancel,
// call Stop with a live cleanup context and discard its buffer.
type AudioRecorder interface {
	Start(ctx context.Context, opts RecordingOptions) error
	Stop(ctx context.Context) (AudioBuffer, error)
	// Samples and LevelsChannel are single-consumer streams for the current
	// recording, available after Start, and closed at the end of that recording.
	// Slow or absent readers must not block capture or Stop. Preview updates
	// can be dropped, while Stop returns the full recording.
	Samples() <-chan AudioChunk
	LevelsChannel() <-chan float32 // normalized 0–1
	IsRecording() bool
	ListDevices(ctx context.Context) ([]AudioDevice, error)
}

type HotkeyEventType string

const (
	HotkeyPress      HotkeyEventType = "press"
	HotkeyRelease    HotkeyEventType = "release"
	HotkeySkipPolish HotkeyEventType = "skip_polish"
	HotkeyCancel     HotkeyEventType = "cancel"
)

type HotkeyEvent struct {
	Type HotkeyEventType
	Mode HotkeyMode
	At   time.Time
}

// HotkeyManager publishes ordered events without key-repeat press events.
// Start's context covers registration. Events is available after Start and
// closes on Stop. UpdateConfig keeps the working config if registration fails.
// Space-to-skip handling is disabled by default and must not swallow ordinary typing.
type HotkeyManager interface {
	Start(ctx context.Context, config HotkeyConfig) error
	Stop(ctx context.Context) error
	UpdateConfig(ctx context.Context, config HotkeyConfig) error
	SetPolishSkipEnabled(enabled bool)
	Events() <-chan HotkeyEvent
}

type ActiveAppContext struct {
	BundleID     string
	AppName      string
	Host         string // normalized lowercase hostname (e.g. "github.com", "docs.feishu.cn"); empty for non-browser or unknown
	WindowTitle  string
	SelectedText string
	ProcessID    int    // PID of the captured app instance
	TargetToken  string // optional opaque native focus identity; valid for the active interaction
}

type InjectionMode string

const (
	InjectAtCursor         InjectionMode = "insert"
	InjectReplaceSelection InjectionMode = "replace"
)

// InjectedEventMarker tags synthetic CGEvents posted by Mypeless ("MYPL" in ASCII)
// via kCGEventSourceUserData so the hotkey event tap lets them pass untouched.
const InjectedEventMarker int64 = 0x4D59504C

// KeyPress describes a synthetic key chord sent after a confirmed paste (for
// example, Return = 36).
type KeyPress struct {
	KeyCode uint16
	Flags   uint64
}

type InjectionRequest struct {
	Target           ActiveAppContext
	Text             string
	Mode             InjectionMode
	Method           OutputMethod
	ProtectClipboard bool
	PostPasteKeys    []KeyPress
	VerifyTimeout    time.Duration // 0 uses the native bridge default (1s)
}

type InjectionResult struct {
	Status           OutputStatus
	Message          Message
	PostPasteSkipped bool
	SecureInput      bool
}

type Permission string

const (
	PermissionMicrophone        Permission = "microphone"
	PermissionAccessibility     Permission = "accessibility"
	PermissionInputMonitoring   Permission = "input_monitoring"
	PermissionSpeechRecognition Permission = "speech_recognition"
	PermissionLocalNetwork      Permission = "local_network"
	PermissionScreenRecording   Permission = "screen_recording"
)

type PermissionState string

const (
	PermissionUnknown       PermissionState = ""
	PermissionNotDetermined PermissionState = "not_determined"
	PermissionGranted       PermissionState = "granted"
	PermissionDenied        PermissionState = "denied"
	PermissionRestricted    PermissionState = "restricted"
	PermissionUnavailable   PermissionState = "unavailable"
)

type PermissionStatus struct {
	Microphone        PermissionState
	Accessibility     PermissionState
	InputMonitoring   PermissionState
	SpeechRecognition PermissionState
	ScreenRecording   PermissionState
}

// NativeBridge mediates native desktop services. SelectedText returns an empty
// string and nil for a missing selection. InjectText checks the captured target
// and returns ErrTargetChanged when it cannot safely act on that target.
// A partial insertion reports OutputPartial even when returning an error, so
// the caller can avoid retrying output that already reached the target.
type NativeBridge interface {
	ActiveApp(ctx context.Context) (ActiveAppContext, error)
	SelectedText(ctx context.Context, target ActiveAppContext) (string, error)
	InjectText(ctx context.Context, request InjectionRequest) (InjectionResult, error)
	Permissions(ctx context.Context) (PermissionStatus, error)
	RequestPermission(ctx context.Context, permission Permission) (PermissionState, error)
	OpenPermissionSettings(ctx context.Context, permission Permission) error
	ClipboardRead(ctx context.Context) (string, error)
	ClipboardWrite(ctx context.Context, text string) error
}

// ActiveAppPeeker reads the frontmost application without overwriting any
// previously captured focus token.
type ActiveAppPeeker interface {
	PeekActiveApp(ctx context.Context) (ActiveAppContext, error)
}

// AppActivator brings a running application to the foreground by PID and/or
// bundle identifier.
type AppActivator interface {
	ActivateApp(ctx context.Context, pid int, bundleID string) error
}

// ProcessActivator brings a running process to the foreground by PID.
type ProcessActivator interface {
	ActivateProcess(ctx context.Context, pid int) error
}

// ImageClipboardWriter writes PNG image data to the system clipboard.
type ImageClipboardWriter interface {
	WriteClipboardImage(ctx context.Context, png []byte) error
}

// MultimodalInjector inserts text containing inline [img_N] placeholders
// interleaved with real clipboard image Cmd+V pastes, restoring the user's
// clipboard afterward.
type MultimodalInjector interface {
	InjectMultimodal(ctx context.Context, request InjectionRequest, images []ImageAttachment) (InjectionResult, error)
}
