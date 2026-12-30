package cli

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/hotkey"
)

// This is an allowlist, both for output and for edits. Adding a field to
// domain.Settings must never silently expose it to an agent. In particular,
// URLs, key names, free text, command lines and device UIDs stay private.
type settings = domain.Settings

type field struct {
	Key      string   `json:"key"`
	Type     string   `json:"type"`
	Values   []string `json:"values,omitempty"`
	Min, Max *int     `json:"-"`
	read     func(*settings) any
	set      func(*settings, string) bool
}

func boolean(key string, ptr func(*settings) *bool) field {
	return field{Key: key, Type: "boolean", read: func(s *settings) any { return *ptr(s) }, set: func(s *settings, v string) bool {
		if v != "true" && v != "false" {
			return false
		}
		*ptr(s) = v == "true"
		return true
	}}
}

func integer(key string, low, high int, ptr func(*settings) *int) field {
	return field{Key: key, Type: "integer", Min: &low, Max: &high, read: func(s *settings) any { return *ptr(s) }, set: func(s *settings, v string) bool {
		n, err := strconv.Atoi(v)
		if err != nil || n < low || n > high {
			return false
		}
		*ptr(s) = n
		return true
	}}
}

func choice[T ~string](key, values string, ptr func(*settings) *T) field {
	return selection(key, values, func(s *settings) string { return string(*ptr(s)) }, func(s *settings, v string) { *ptr(s) = T(v) })
}

func selection(key, values string, get func(*settings) string, put func(*settings, string)) field {
	options := strings.Fields(values)
	return field{Key: key, Type: "enum", Values: options, read: func(s *settings) any {
		if v := get(s); slices.Contains(options, v) {
			return v
		}
		return "custom"
	}, set: func(s *settings, v string) bool {
		if !slices.Contains(options, v) {
			return false
		}
		put(s, v)
		return true
	}}
}

func readOnly(key, kind string, get func(*settings) any) field {
	return field{Key: key, Type: kind, read: get}
}

func dictationPreset(s *settings) string {
	for _, b := range s.Hotkeys.Bindings {
		if b.Mode == domain.HotkeyPTT {
			return domain.DictationPresetID(b)
		}
	}
	return "none"
}
func setDictationPreset(s *settings, id string) {
	binding, _ := domain.DictationPreset(id)
	s.Hotkeys.Bindings = slices.Clone(s.Hotkeys.Bindings)
	for i, b := range s.Hotkeys.Bindings {
		if b.Mode == domain.HotkeyPTT {
			s.Hotkeys.Bindings[i] = binding
			return
		}
	}
	s.Hotkeys.Bindings = append(s.Hotkeys.Bindings, binding)
}

func setSpeechProvider(s *settings, id string) {
	next := domain.STTProvider(id)
	if s.STT.Provider == next {
		return
	}
	// Dropping the previous endpoint is essential: a custom server must never
	// receive a different provider's audio and credentials after a switch.
	cfg := domain.STTConfig{Provider: next, RequireOnDevice: true, Model: domain.DefaultSTTModel(next), Languages: s.STT.Languages}
	if next != domain.STTAppleSpeech && next != domain.STTSGLangOmni {
		cfg.CredentialKey = "stt." + id
	}
	switch next {
	case domain.STTAppleSpeech:
		cfg.Language = "en-US"
		if s.Language == domain.LanguageChinese {
			cfg.Language = "zh-CN"
		}
	case domain.STTAliyun:
		cfg.Region = "cn-beijing"
	case domain.STTVolcengine:
		cfg.ResourceID = "volc.seedasr.auc"
	}
	s.STT = cfg
}

func setLLMProvider(s *settings, id string) {
	if llmProvider(s) == id {
		return
	}
	// All cloud LLMs share one slot in the UI. Do not reattach it after a
	// change of service. The user can link a key in the signed app.
	s.LLM, _ = domain.LLMPreset(id)
}
func llmProvider(s *settings) string {
	if s.LLM.Provider == "" && s.LLM.BaseURL == "" {
		return "none"
	}
	if cfg, ok := domain.LLMPreset(s.LLM.Provider); ok && strings.TrimRight(s.LLM.BaseURL, "/") == cfg.BaseURL {
		return cfg.Provider
	}
	return "custom"
}
func auto(v string) string {
	if v == "" {
		return "auto"
	}
	return v
}
func blankAuto(v string) string {
	if v == "auto" {
		return ""
	}
	return v
}

var speechProviders = func() string {
	providers := "apple_speech openai deepgram assemblyai aliyun volcengine"
	if domain.OmniSupported() {
		return "sglang_omni " + providers
	}
	return providers
}()

func speechModels() string {
	names := []string{"auto"}
	for _, id := range strings.Fields(speechProviders) {
		names = append(names, domain.STTModelPresets(domain.STTProvider(id))...)
	}
	return strings.Join(names, " ")
}

// Provider selections precede their overrides, regardless of command-line
// order. All changes are validated before a single write to the controller.
var fields = []field{
	choice("language", "en zh", func(s *settings) *domain.Language { return &s.Language }),
	choice("theme", "system light dark", func(s *settings) *domain.Theme { return &s.Theme }),
	selection("hotkeys.ptt", "fn_double control_double left_cmd_double right_cmd_double any_cmd_double", dictationPreset, setDictationPreset),
	selection("stt.provider", speechProviders, func(s *settings) string { return string(s.STT.Provider) }, setSpeechProvider),
	selection("stt.language", "auto zh en zh-CN zh-TW zh-HK en-US en-GB ja ja-JP ko ko-KR fr fr-FR de de-DE es es-ES", func(s *settings) string { return auto(s.STT.Language) }, func(s *settings, v string) { s.STT.Language = blankAuto(v) }),
	selection("stt.model", speechModels(), func(s *settings) string { return auto(s.STT.Model) }, func(s *settings, v string) { s.STT.Model = blankAuto(v) }),
	readOnly("stt.endpoint", "string", func(s *settings) any { return speechEndpoint(s.STT) }),
	readOnly("stt.credentialLinked", "boolean", func(s *settings) any { return s.STT.Provider != domain.STTAppleSpeech && s.STT.CredentialKey != "" }),
	readOnly("stt.requireOnDevice", "boolean", func(s *settings) any { return s.STT.RequireOnDevice }),
	readOnly("stt.candidateCount", "integer", func(s *settings) any { return len(s.STT.Languages) }),
	selection("llm.provider", "none codex anthropic gemini lmstudio ollama openai deepseek groq openrouter", llmProvider, setLLMProvider),
	selection("llm.model", "auto gpt-4o-mini gpt-4o gpt-4.1-mini deepseek-chat deepseek-reasoner llama-3.3-70b-versatile openai/gpt-4o-mini llama3.2", func(s *settings) string { return auto(s.LLM.Model) }, func(s *settings, v string) { s.LLM.Model = blankAuto(v) }),
	readOnly("llm.endpoint", "string", func(s *settings) any { return llmEndpoint(s.LLM) }),
	readOnly("llm.credentialLinked", "boolean", func(s *settings) any { return s.LLM.CredentialKey != "" }),
	readOnly("llm.cachedModelAvailable", "boolean", func(s *settings) any { return s.LLM.CachedModel != "" }),
	{Key: "audioDevice", Type: "device", read: func(s *settings) any { return deviceRef(s.AudioDeviceID) }, set: func(s *settings, v string) bool {
		if v != "default" {
			return false
		}
		s.AudioDeviceID = ""
		return true
	}},
	boolean("disablePauseChunkAsr", func(s *settings) *bool { return &s.DisablePauseChunkASR }),
	boolean("liveStreaming", func(s *settings) *bool { return &s.LiveStreaming }),
	boolean("autoPolish", func(s *settings) *bool { return &s.AutoPolish }),
	boolean("disablePolishFastPath", func(s *settings) *bool { return &s.DisablePolishFastPath }),
	integer("polishMinChars", -1, 200, func(s *settings) *int { return &s.PolishMinChars }),
	boolean("autoStopOnSilence", func(s *settings) *bool { return &s.AutoStopOnSilence }),
	boolean("autoInject", func(s *settings) *bool { return &s.AutoInject }),
	choice("outputMethod", "auto keyboard clipboard_paste clipboard_only", func(s *settings) *domain.OutputMethod { return &s.OutputMethod }),
	boolean("protectClipboard", func(s *settings) *bool { return &s.ProtectClipboard }),
	boolean("contextAdaptation", func(s *settings) *bool { return &s.ContextAdaptation }),
	boolean("useSelectedText", func(s *settings) *bool { return &s.UseSelectedText }),
	selection("translationLanguage", "auto en zh-Hans zh-Hant ja ko fr de es", func(s *settings) string { return auto(s.TranslationLanguage) }, func(s *settings, v string) { s.TranslationLanguage = blankAuto(v) }),
	boolean("startMinimized", func(s *settings) *bool { return &s.StartMinimized }),
	boolean("hideCapsuleWhenIdle", func(s *settings) *bool { return &s.HideCapsuleWhenIdle }),
	boolean("hideTrayIcon", func(s *settings) *bool { return &s.HideTrayIcon }),
	boolean("history.disableAudio", func(s *settings) *bool { return &s.History.DisableAudio }),
	readOnly("history.enabled", "boolean", func(s *settings) any { return s.History.Enabled }),
	readOnly("history.maxAgeDays", "integer", func(s *settings) any { return s.History.MaxAgeDays }),
	readOnly("history.maxEntries", "integer", func(s *settings) any { return s.History.MaxEntries }),
	readOnly("sync.enabled", "boolean", func(s *settings) any { return s.Sync.Enabled }),
	readOnly("openAtLogin", "boolean", func(s *settings) any { return s.OpenAtLogin }),
	readOnly("onboardingComplete", "boolean", func(s *settings) any { return s.OnboardingComplete }),
	readOnly("disablePhoneRemote", "boolean", func(s *settings) any { return s.DisablePhoneRemote }),
	readOnly("phoneTrackpad.dragMode", "string", func(s *settings) any { return string(s.PhoneTrackpad.Normalized().DragMode) }),
	readOnly("touchBar.disabled", "boolean", func(s *settings) any { return s.TouchBar.Disabled }),
	readOnly("clipboardSync.mode", "string", func(s *settings) any { return string(s.ClipboardSync.Normalized().Mode) }),
	readOnly("profileMaintenance.enabled", "boolean", func(s *settings) any { return s.ProfileMaintenance.Enabled }),
	readOnly("agentCli.provider", "string", func(s *settings) any {
		switch s.AgentCLI.Provider {
		case "":
			return "auto"
		case "auto", "agy", "codex", "claude", "pi", "gemini", "opencode":
			return s.AgentCLI.Provider
		}
		return "custom"
	}),
}

func lookup(key string) *field {
	for i := range fields {
		if fields[i].Key == key {
			return &fields[i]
		}
	}
	return nil
}

func validateEdit(s *settings, values map[string]string) string {
	if _, ok := values["hotkeys.ptt"]; ok && hotkey.Validate(s.Hotkeys) != nil {
		return "hotkeys.ptt"
	}
	if _, ok := values["stt.model"]; ok && s.STT.Model != "" && !slices.Contains(domain.STTModelPresets(s.STT.Provider), s.STT.Model) {
		return "stt.model"
	}
	if _, ok := values["llm.model"]; ok && s.LLM.Model != "" && llmProvider(s) == "none" {
		return "llm.model"
	}
	return ""
}

func describeFields(w io.Writer, c invocation) []map[string]any {
	defaults := domain.DefaultSettings()
	desc := make([]map[string]any, 0, len(fields))
	for _, f := range fields {
		item := map[string]any{"key": f.Key, "type": f.Type, "writable": f.set != nil, "description": c.t("field." + f.Key)}
		hint := f.Type
		if f.set == nil {
			hint = c.t("readOnly")
		} else {
			item["default"] = f.read(&defaults)
		}
		if len(f.Values) > 0 {
			item["values"] = f.Values
			hint = strings.Join(f.Values, "|")
		}
		if f.Key == "stt.model" {
			byProvider := make(map[string][]string)
			for _, id := range strings.Fields(speechProviders) {
				byProvider[id] = append([]string{"auto"}, domain.STTModelPresets(domain.STTProvider(id))...)
			}
			item["valuesByProvider"] = byProvider
		}
		if f.Min != nil {
			item["min"], item["max"] = *f.Min, *f.Max
			hint = fmt.Sprintf("%d..%d", *f.Min, *f.Max)
		}
		fmt.Fprintf(w, "  %-28s %s  [%s]\n", f.Key, item["description"], hint)
		desc = append(desc, item)
	}
	return desc
}
