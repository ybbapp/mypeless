package domain

import "context"

type FeatureIntent string

const (
	IntentUnselected FeatureIntent = "unselected"
	IntentEnabled    FeatureIntent = "enabled"
	IntentLater      FeatureIntent = "later"
)

type PermissionAction string

const (
	ActionMonitor         PermissionAction = "monitor"
	ActionTrial           PermissionAction = "trial"
	ActionInsertOrSelect  PermissionAction = "insertOrSelect"
	ActionGlobalDictation PermissionAction = "globalDictation"
	ActionScreenShare     PermissionAction = "screenShare"
)

type ListenerFailure string

const (
	TapCreateFailed ListenerFailure = "createDeniedOrFailed"
	TapDisabled     ListenerFailure = "disabled"
	TapSourceFailed ListenerFailure = "sourceFailed"
	TapCancelled    ListenerFailure = "cancelled"
	TapTimeout      ListenerFailure = "timeout"
	TapLoopExited   ListenerFailure = "loopExited"
	TapTechnical    ListenerFailure = "technical"
)

func (f ListenerFailure) Error() string { return string(f) }

type ListenerHealth struct {
	Active, Verified, Verifying bool
	Failure                     ListenerFailure
}

type ListenerOptions struct {
	Accessibility, InputMonitoring PermissionState
	Verify, Retry                  bool
}

type HotkeyListener interface {
	HotkeyManager
	Ensure(context.Context, HotkeyConfig, ListenerOptions) error
	Health() ListenerHealth
}

type ListenerController interface {
	EnsureHotkeys(context.Context, bool) error
	HotkeyHealth() ListenerHealth
}

type PermissionNext string

const (
	NextReady       PermissionNext = "ready"
	NextSkipped     PermissionNext = "skipped"
	NextCheck       PermissionNext = "check"
	NextRequest     PermissionNext = "request"
	NextWait        PermissionNext = "wait"
	NextSettings    PermissionNext = "settings"
	NextRestricted  PermissionNext = "restricted"
	NextUnavailable PermissionNext = "unavailable"
	NextProbe       PermissionNext = "probe"
	NextVerify      PermissionNext = "verify"
	NextRetry       PermissionNext = "retry"
	NextTestEngine  PermissionNext = "testEngine"
)

// EngineReady applies only to the draft whose connection test succeeded.
type PermissionObservation struct {
	PermissionStatus
	DeviceAvailable, EngineReady bool
	TrialPhoneMic                bool // Only after matching the explicit remote phone device.
	AXRequested, ListenRequested bool
	Checking, Requesting         bool
}

type Requirement struct {
	Required                                []Permission
	NeedsDevice, NeedsEngine, NeedsListener bool
	Next                                    PermissionNext
	BlockedBy                               Permission
	State                                   PermissionState
	Failure                                 ListenerFailure
}

func Requirements(action PermissionAction, engine STTProvider, output OutputMethod, intent FeatureIntent, status PermissionObservation, health ListenerHealth) Requirement {
	r := Requirement{Next: NextReady}
	switch action {
	case ActionMonitor, ActionTrial:
		r.NeedsDevice = true
		r.NeedsEngine = action == ActionTrial
		if action != ActionTrial || !status.TrialPhoneMic {
			r.Required = []Permission{PermissionMicrophone}
		}
		if r.NeedsEngine && (engine == "" || engine == STTAppleSpeech) {
			r.Required = append(r.Required, PermissionSpeechRecognition)
		}
	case ActionInsertOrSelect:
		r.Required = []Permission{PermissionAccessibility}
	case ActionGlobalDictation:
		if intent != IntentEnabled {
			return Requirement{Next: NextSkipped}
		}
		r.NeedsListener = true
		if output != OutputClipboardOnly {
			r.Required = []Permission{PermissionAccessibility}
		}
	case ActionScreenShare:
		r.Required = []Permission{PermissionScreenRecording}
	default:
		return Requirement{Next: NextUnavailable}
	}
	if status.Requesting || status.Checking {
		r.Next = NextWait
		return r
	}
	if r.NeedsDevice && !status.DeviceAvailable {
		r.Next = NextSettings
		return r
	}
	for _, p := range r.Required {
		var state PermissionState
		switch p {
		case PermissionMicrophone:
			state = status.Microphone
		case PermissionSpeechRecognition:
			state = status.SpeechRecognition
		case PermissionAccessibility:
			state = status.Accessibility
		case PermissionScreenRecording:
			state = status.ScreenRecording
		}
		if state != PermissionGranted {
			return r.block(p, state, status.AXRequested)
		}
	}
	if r.NeedsEngine && !status.EngineReady {
		r.Next = NextTestEngine
	}
	if !r.NeedsListener {
		return r
	}
	if health.Active {
		if health.Verifying && !health.Verified {
			r.Next = NextVerify
		}
		return r
	}
	r.Failure = health.Failure
	switch health.Failure {
	case "", TapCancelled:
		if status.InputMonitoring != PermissionGranted && status.Accessibility != PermissionGranted {
			return r.block(PermissionInputMonitoring, status.InputMonitoring, status.ListenRequested)
		}
		r.Next = NextProbe
	case TapDisabled, TapCreateFailed:
		if status.InputMonitoring != PermissionGranted {
			return r.block(PermissionInputMonitoring, status.InputMonitoring, status.ListenRequested)
		}
		r.Next = NextRetry
	default:
		r.Next = NextRetry
	}
	return r
}

func (r Requirement) block(p Permission, state PermissionState, requested bool) Requirement {
	r.BlockedBy, r.State = p, state
	switch state {
	case PermissionDenied:
		r.Next = NextSettings
		if (p == PermissionAccessibility || p == PermissionInputMonitoring) && !requested {
			r.Next = NextRequest
		}
	case PermissionNotDetermined:
		r.Next = NextRequest
	case PermissionRestricted:
		r.Next = NextRestricted
	case PermissionUnavailable:
		r.Next = NextUnavailable
	default:
		r.Next = NextCheck
	}
	return r
}
