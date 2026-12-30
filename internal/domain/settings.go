// Package domain defines Mypeless's shared models and ports using only the Go
// standard library. The platform, storage, pipeline and UI packages depend on it.
package domain

import (
	"encoding/json"
	"maps"
	"reflect"
	"runtime"
	"strings"
	"time"
)

// Language is the application UI language. Speech and translation languages
// are BCP 47 tags, with an empty speech language requesting auto-detection.
type Language string

const (
	LanguageEnglish Language = "en"
	LanguageChinese Language = "zh"
)

type Theme string

const (
	ThemeSystem Theme = "system"
	ThemeLight  Theme = "light"
	ThemeDark   Theme = "dark"
)

type HotkeyMode string

const (
	HotkeyPTT       HotkeyMode = "ptt"
	HotkeyTranslate HotkeyMode = "translate"
)

type HotkeyModifier string

const (
	ModifierCommand HotkeyModifier = "command"
	ModifierControl HotkeyModifier = "control"
	ModifierOption  HotkeyModifier = "option"
	ModifierShift   HotkeyModifier = "shift"
	ModifierFn      HotkeyModifier = "fn"
)

// HotkeyBinding's Key is a physical key name (e.g. "KeyA" or "Space").
// An empty Key with modifiers represents a modifier-only shortcut such as Fn.
type HotkeyBinding struct {
	Key           string           `json:"key,omitempty"`
	Modifiers     []HotkeyModifier `json:"modifiers,omitempty"`
	Mode          HotkeyMode       `json:"mode"`
	Toggle        bool             `json:"toggle"`              // false means press to start, release to finish
	DoubleTap     bool             `json:"doubleTap,omitempty"` // double-tap to start, tap again to finish
	DoubleTapHold bool             `json:"doubleTapHold,omitempty"`
}

type HotkeyConfig struct {
	Bindings []HotkeyBinding `json:"bindings"`
}

type STTProvider string

const (
	STTAppleSpeech STTProvider = "apple_speech"
	STTSGLangOmni  STTProvider = "sglang_omni" // local managed sglang-omni (qwen3_asr_server)
	STTOMLX        STTProvider = "omlx"        // Legacy settings and history only.
	STTOpenAI      STTProvider = "openai"      // Whisper or a compatible endpoint, including localhost
	STTDeepgram    STTProvider = "deepgram"
	STTAssemblyAI  STTProvider = "assemblyai"
	STTAliyun      STTProvider = "aliyun"
	STTVolcengine  STTProvider = "volcengine"
)

const (
	OMLXModeManaged  = "managed"
	OMLXModeExternal = "external"
)

type STTConfig struct {
	ProviderID      string `json:"providerId,omitempty"`
	ProviderOptions `json:"-"`
	OMLXMode        string      `json:"omlxMode,omitempty"`
	Provider        STTProvider `json:"provider"`
	Model           string      `json:"model,omitempty"`
	BaseURL         string      `json:"baseUrl,omitempty"`
	CredentialKey   string      `json:"credentialKey,omitempty"`
	Language        string      `json:"language,omitempty"`
	Languages       []string    `json:"languages,omitempty"`
	RequireOnDevice bool        `json:"requireOnDevice"`      // Apple Speech must fail if offline recognition is unavailable
	Region          string      `json:"region,omitempty"`     // e.g. Aliyun Qwen region
	ResourceID      string      `json:"resourceId,omitempty"` // Volcengine resource ID
}

// EffectiveOMLXMode reports the oMLX route. Settings saved before managed mode
// existed omit omlxMode; an empty mode with no explicit endpoint is managed.
func (cfg STTConfig) EffectiveOMLXMode() string {
	switch strings.ToLower(strings.TrimSpace(cfg.OMLXMode)) {
	case OMLXModeExternal:
		return OMLXModeExternal
	case OMLXModeManaged:
		return OMLXModeManaged
	}
	if strings.TrimSpace(cfg.BaseURL) != "" {
		return OMLXModeExternal
	}
	return OMLXModeManaged
}

// LLMProvider identifies the configured AI provider backend.
type LLMProvider string

const (
	LLMCodex LLMProvider = "codex"
)

// DefaultFallbackCooldownSeconds is used when an upstream API failure does not
// provide a retry-after window and FallbackCooldownSeconds is unset (<= 0).
const DefaultFallbackCooldownSeconds = 300

// LLMModelCooldown describes an active temporary cooldown for a model candidate.
type LLMModelCooldown struct {
	Key       string
	Provider  string
	BaseURL   string
	Model     string
	Until     time.Time
	Remaining time.Duration
	FromAPI   bool
	Reason    string
}

// LLMConfig identifies an OpenAI-compatible endpoint and model, or a local
// Codex app-server backend when Provider is LLMCodex. CredentialKey names an
// item in SecretStore and may be empty for a local endpoint.
type LLMConfig struct {
	ProviderID              string `json:"providerId,omitempty"`
	ProviderOptions         `json:"-"`
	Provider                string      `json:"provider"`
	BaseURL                 string      `json:"baseUrl"`
	Model                   string      `json:"model"`
	CachedModel             string      `json:"cachedModel,omitempty"`
	ReasoningEffort         string      `json:"reasoningEffort,omitempty"`
	CredentialKey           string      `json:"credentialKey,omitempty"`
	Fallbacks               []LLMConfig `json:"fallbacks,omitempty"`
	FallbackCooldownSeconds int         `json:"fallbackCooldownSeconds,omitempty"`
}

// IsCodex reports whether this LLM config selects the local Codex provider.
func (c LLMConfig) IsCodex() bool {
	return strings.EqualFold(strings.TrimSpace(c.Provider), string(LLMCodex))
}

// EffectiveFallbackCooldown returns the default cooldown duration used when
// an upstream API error does not report a retry window.
func (c LLMConfig) EffectiveFallbackCooldown() time.Duration {
	if c.FallbackCooldownSeconds <= 0 {
		return DefaultFallbackCooldownSeconds * time.Second
	}
	return time.Duration(c.FallbackCooldownSeconds) * time.Second
}

// Clone returns a copy of LLMConfig with Fallbacks deep-copied and any nested
// Fallbacks stripped to prevent recursion.
func (c LLMConfig) Clone() LLMConfig {
	c.CustomHeaders = maps.Clone(c.CustomHeaders)
	if c.Fallbacks != nil {
		out := make([]LLMConfig, len(c.Fallbacks))
		for i, fb := range c.Fallbacks {
			fb.CustomHeaders = maps.Clone(fb.CustomHeaders)
			fb.Fallbacks = nil
			fb.FallbackCooldownSeconds = 0
			out[i] = fb
		}
		c.Fallbacks = out
	}
	return c
}

// CanonicalKey returns the normalized model identity "provider|baseURL|model"
// used for candidate deduplication and cooldown tracking.
func (c LLMConfig) CanonicalKey() string {
	provider := strings.ToLower(strings.TrimSpace(c.Provider))
	baseURL := ""
	model := strings.TrimSpace(c.Model)
	if c.IsCodex() {
		// For Codex, an empty Model (or placeholder "codex") always means
		// smart auto-selection rather than a previously cached model ID.
		if strings.EqualFold(model, string(LLMCodex)) {
			model = ""
		}
	} else {
		baseURL = strings.TrimRight(strings.ToLower(strings.TrimSpace(c.BaseURL)), "/")
		if model == "" {
			model = strings.TrimSpace(c.CachedModel)
		}
	}
	if c.ProviderID != "" {
		provider += "#" + c.ProviderID
	}
	return provider + "|" + baseURL + "|" + strings.ToLower(model)
}

func (c LLMConfig) isConfiguredCandidate(primary bool) bool {
	if c.IsCodex() {
		return true
	}
	if strings.TrimSpace(c.BaseURL) == "" {
		return false
	}
	if primary {
		return true
	}
	return strings.TrimSpace(c.Model) != "" || strings.TrimSpace(c.CachedModel) != ""
}

// Candidates returns the deduplicated, configured ordered candidate chain
// starting with the primary model (#1) followed by valid fallbacks (#2, #3...).
// Nested Fallbacks inside any candidate are ignored and stripped.
func (c LLMConfig) Candidates() []LLMConfig {
	out := make([]LLMConfig, 0, 1+len(c.Fallbacks))
	seen := make(map[string]struct{}, 1+len(c.Fallbacks))

	appendIfValid := func(cand LLMConfig, primary bool) {
		cand.Fallbacks = nil
		cand.FallbackCooldownSeconds = 0
		if !cand.isConfiguredCandidate(primary) {
			return
		}
		key := cand.CanonicalKey()
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		out = append(out, cand)
	}

	appendIfValid(c, true)
	for _, fb := range c.Fallbacks {
		appendIfValid(fb, false)
	}
	return out
}

type HistoryRetention struct {
	Enabled      bool `json:"enabled"`
	MaxAgeDays   int  `json:"maxAgeDays"`             // zero means no age limit
	MaxEntries   int  `json:"maxEntries"`             // zero means no count limit
	DisableAudio bool `json:"disableAudio,omitempty"` // false saves compact history audio by default
}

// SaveAudio reports whether recordings should be archived alongside history entries.
func (h HistoryRetention) SaveAudio() bool {
	return !h.DisableAudio
}

type OutputMethod string

const (
	OutputAuto           OutputMethod = "auto"
	OutputKeyboard       OutputMethod = "keyboard"
	OutputClipboardPaste OutputMethod = "clipboard_paste"
	OutputClipboardOnly  OutputMethod = "clipboard_only"
)

// CodexContextPolicy controls whether the live Codex canvas keeps reusing
// the same conversation thread across dictations within the same app.
type CodexContextPolicy string

const (
	CodexContextReuse        CodexContextPolicy = "reuse"
	CodexContextPerDictation CodexContextPolicy = "per_dictation"
)

type RemoteTrackpadDragMode string

const (
	TrackpadDragBoth        RemoteTrackpadDragMode = "both"         // 默认：同时开启三指拖拽与双击按住拖拽
	TrackpadDragThreeFinger RemoteTrackpadDragMode = "three_finger" // 仅三指拖拽
	TrackpadDragDoubleTap   RemoteTrackpadDragMode = "double_tap"   // 仅双击按住拖拽
	TrackpadDragOff         RemoteTrackpadDragMode = "off"          // 关闭拖拽
)

type RemoteTrackpadSettings struct {
	DragMode RemoteTrackpadDragMode `json:"dragMode,omitempty"`
}

// Normalized returns a copy with empty or unrecognized DragMode defaulted to TrackpadDragBoth.
func (s RemoteTrackpadSettings) Normalized() RemoteTrackpadSettings {
	switch RemoteTrackpadDragMode(strings.ToLower(strings.TrimSpace(string(s.DragMode)))) {
	case TrackpadDragBoth:
		return RemoteTrackpadSettings{DragMode: TrackpadDragBoth}
	case TrackpadDragThreeFinger:
		return RemoteTrackpadSettings{DragMode: TrackpadDragThreeFinger}
	case TrackpadDragDoubleTap:
		return RemoteTrackpadSettings{DragMode: TrackpadDragDoubleTap}
	case TrackpadDragOff:
		return RemoteTrackpadSettings{DragMode: TrackpadDragOff}
	default:
		return RemoteTrackpadSettings{DragMode: TrackpadDragBoth}
	}
}

// ThreeFingerDragEnabled reports whether three-finger drag is enabled.
func (s RemoteTrackpadSettings) ThreeFingerDragEnabled() bool {
	mode := s.Normalized().DragMode
	return mode == TrackpadDragBoth || mode == TrackpadDragThreeFinger
}

// DoubleTapDragEnabled reports whether double-tap-and-hold drag is enabled.
func (s RemoteTrackpadSettings) DoubleTapDragEnabled() bool {
	mode := s.Normalized().DragMode
	return mode == TrackpadDragBoth || mode == TrackpadDragDoubleTap
}

// TrackpadDragModeFor combines the two trackpad drag toggles into a RemoteTrackpadDragMode.
func TrackpadDragModeFor(threeFinger, doubleTap bool) RemoteTrackpadDragMode {
	switch {
	case threeFinger && doubleTap:
		return TrackpadDragBoth
	case threeFinger:
		return TrackpadDragThreeFinger
	case doubleTap:
		return TrackpadDragDoubleTap
	default:
		return TrackpadDragOff
	}
}

type Settings struct {
	Providers       []ProviderProfile `json:"providers,omitempty"`
	MigrationNotice string            `json:"migrationNotice,omitempty"`
	GlobalDictation FeatureIntent     `json:"globalDictation"`
	CostSafety      CostSafetyConfig  `json:"costSafety,omitempty"`

	AgentCLI                AgentCLIConfig           `json:"agentCli,omitempty"`
	ProfileMaintenance      ProfileMaintenanceConfig `json:"profileMaintenance,omitempty"`
	Sync                    SyncSettings             `json:"sync"`
	DisablePhoneRemote      bool                     `json:"disablePhoneRemote,omitempty"`
	PhoneTrackpad           RemoteTrackpadSettings   `json:"phoneTrackpad,omitempty"`
	TouchBar                TouchBarSettings         `json:"touchBar,omitempty"`
	ClipboardSync           ClipboardSyncSettings    `json:"clipboardSync,omitempty"`
	Language                Language                 `json:"language"`
	Theme                   Theme                    `json:"theme"`
	Hotkeys                 HotkeyConfig             `json:"hotkeys"`
	STT                     STTConfig                `json:"stt"`
	LLM                     LLMConfig                `json:"llm"`
	AudioDeviceID           string                   `json:"audioDeviceId,omitempty"`
	PhoneMicID              string                   `json:"phoneMicId,omitempty"`
	MaxRecordingDuration    time.Duration            `json:"maxRecordingDuration"` // zero chooses the provider default; JSON nanoseconds
	AutoPolish              bool                     `json:"autoPolish"`
	DisablePauseChunkASR    bool                     `json:"disablePauseChunkAsr,omitempty"`
	LiveStreaming           bool                     `json:"liveStreaming,omitempty"`
	LiveCanvas              bool                     `json:"liveCanvas,omitempty"`
	CodexDisableLiveCanvas  bool                     `json:"codexDisableLiveCanvas,omitempty"`
	CodexContextPolicy      CodexContextPolicy       `json:"codexContextPolicy,omitempty"`
	LiveCanvasDriver        CanvasDriver             `json:"liveCanvasDriver,omitempty"`      // Deprecated: ignored; live canvas follows LLM.Provider.
	DisablePolishFastPath   bool                     `json:"disablePolishFastPath,omitempty"` // false enables short-text fast-path skipping AI polish
	PolishMinChars          int                      `json:"polishMinChars,omitempty"`        // 0 uses DefaultPolishMinChars (20); <0 disables length-based skip (always polish)
	AutoStopOnSilence       bool                     `json:"autoStopOnSilence,omitempty"`     // false (default) waits for manual stop; true auto-finishes after speech pause
	AutoInject              bool                     `json:"autoInject"`
	VoiceBufferMode         bool                     `json:"voiceBufferMode,omitempty"`
	BufferKeepOpenAfterSend bool                     `json:"bufferKeepOpenAfterSend,omitempty"`
	OutputMethod            OutputMethod             `json:"outputMethod"`
	ProtectClipboard        bool                     `json:"protectClipboard"`
	OpenAtLogin             bool                     `json:"openAtLogin"`
	StartMinimized          bool                     `json:"startMinimized"`
	HideCapsuleWhenIdle     bool                     `json:"hideCapsuleWhenIdle"`
	HideCaptionTelemetry    bool                     `json:"hideCaptionTelemetry,omitempty"`
	HideTrayIcon            bool                     `json:"hideTrayIcon,omitempty"`
	VisualSelectHintSeen    bool                     `json:"visualSelectHintSeen,omitempty"`
	DevMode                 bool                     `json:"devMode,omitempty"`
	DefaultSceneID          string                   `json:"defaultSceneId,omitempty"`
	PolishInstructions      string                   `json:"polishInstructions,omitempty"`
	ContextAdaptation       bool                     `json:"contextAdaptation"`
	UseSelectedText         bool                     `json:"useSelectedText"`
	TranslationLanguage     string                   `json:"translationLanguage,omitempty"`
	TranslationTargets      []string                 `json:"translationTargets,omitempty"`
	History                 HistoryRetention         `json:"history"`
	OnboardingComplete      bool                     `json:"onboardingComplete"`
}

// DefaultPolishMinChars is the default minimum character count required before
// AI polish runs. Shorter utterances skip AI polish directly to avoid latency.
const DefaultPolishMinChars = 20

// PauseChunkASREnabled reports whether dictation can prepare speech segments during capture.
func (s Settings) PauseChunkASREnabled() bool { return !s.DisablePauseChunkASR }

// LiveStreamingEnabled reports whether dictation publishes live transcription and polish.
func (s Settings) LiveStreamingEnabled() bool { return s.LiveStreaming }

func (s Settings) LiveCanvasEnabled() bool { return s.LiveStreamingEnabled() }

// CaptionTelemetryEnabled reports whether the subtle caption telemetry bar is shown.
func (s Settings) CaptionTelemetryEnabled() bool {
	return !s.HideCaptionTelemetry
}

// EffectiveCodexContextPolicy resolves the Codex live-canvas context reuse policy.
// Empty defaults to CodexContextReuse so sessions stay warm within the same app.
func (s Settings) EffectiveCodexContextPolicy() CodexContextPolicy {
	if strings.EqualFold(strings.TrimSpace(string(s.CodexContextPolicy)), string(CodexContextPerDictation)) {
		return CodexContextPerDictation
	}
	return CodexContextReuse
}

// EffectivePolishMinChars returns the resolved minimum character threshold for
// AI polish. 0 means never skip based on length (always run AI polish).
func (s Settings) EffectivePolishMinChars() int {
	if s.PolishMinChars < 0 {
		return 0
	}
	if s.PolishMinChars == 0 {
		return DefaultPolishMinChars
	}
	return min(s.PolishMinChars, 200)
}

// Normalize normalizes settings fields that have canonical default values.
func (s *Settings) Normalize() {
	if s == nil {
		return
	}
	s.PhoneTrackpad = s.PhoneTrackpad.Normalized()
	s.ClipboardSync = s.ClipboardSync.Normalized()
}

func (settings *Settings) UnmarshalJSON(data []byte) error {
	type stored Settings
	next := stored(*settings)
	next.GlobalDictation = ""
	next.Sync.Enabled = true
	next.ContextAdaptation = true
	decoded := struct {
		*stored
		LiveStreaming *bool `json:"liveStreaming"`
		LiveCanvas    bool  `json:"liveCanvas"`
	}{stored: &next}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	next.LiveStreaming = decoded.LiveCanvas
	if decoded.LiveStreaming != nil {
		next.LiveStreaming = *decoded.LiveStreaming
	}
	// Consume the legacy flag so saving an omitted false cannot re-enable it.
	next.LiveCanvas = false
	if next.GlobalDictation == "" {
		next.GlobalDictation = IntentUnselected
		if next.OnboardingComplete || len(next.Hotkeys.Bindings) > 0 && !reflect.DeepEqual(next.Hotkeys, DefaultSettings().Hotkeys) {
			next.GlobalDictation = IntentEnabled
		}
	}
	out := Settings(next)
	out.Normalize()
	*settings = out
	return nil
}

func OmniSupported() bool { return runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" }

// DesktopSTT selects the local runtime only for native Apple Silicon desktops.
func DesktopSTT() STTConfig {
	if OmniSupported() {
		return STTConfig{Provider: STTSGLangOmni, RequireOnDevice: true}
	}
	return STTConfig{Provider: STTAppleSpeech, RequireOnDevice: true}
}

// DefaultSettings returns independent settings for a new installation.
// Apple Speech initially requires on-device recognition. Cloud STT and an LLM
// only run after the user configures them.
func DefaultSettings() Settings {

	return Settings{
		GlobalDictation: IntentUnselected,
		CostSafety:      CostSafetyConfig{DailyBudgetUSD: 1},
		Sync:            SyncSettings{Enabled: true},
		PhoneTrackpad:   RemoteTrackpadSettings{DragMode: TrackpadDragBoth},
		TouchBar:        TouchBarSettings{},
		ClipboardSync:   ClipboardSyncSettings{Mode: ClipboardSyncSmart},
		Language:        LanguageEnglish,
		Theme:           ThemeSystem,
		Hotkeys: HotkeyConfig{Bindings: []HotkeyBinding{
			{Mode: HotkeyPTT, Modifiers: []HotkeyModifier{ModifierFn}, DoubleTap: true},
		}},
		STT:                 STTConfig{Provider: STTAppleSpeech, RequireOnDevice: true},
		PolishMinChars:      DefaultPolishMinChars,
		AutoInject:          true,
		ContextAdaptation:   true,
		OutputMethod:        OutputAuto,
		ProtectClipboard:    true,
		HideCapsuleWhenIdle: true,
		DefaultSceneID:      string(ScenePolish),
		History:             HistoryRetention{Enabled: true, MaxEntries: 1000},
	}
}
