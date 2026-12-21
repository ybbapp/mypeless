package domain

import "slices"

// STTModelPresets lists the supported built-in choices in display order.
// A compatible server may also expose its own model IDs.
func STTModelPresets(p STTProvider) []string {
	switch p {
	case STTSGLangOmni:
		return []string{"Qwen3-ASR-1.7B-4bit", "Qwen3-ASR-1.7B-8bit", "Qwen3-ASR-0.6B-4bit", "Qwen3-ASR-0.6B-8bit"}
	case STTOpenAI:
		return []string{"whisper-1", "gpt-4o-mini-transcribe", "gpt-4o-transcribe"}
	case STTDeepgram:
		return []string{"nova-3", "nova-2"}
	case STTAssemblyAI:
		return []string{"universal", "best", "nano"}
	case STTAliyun:
		return []string{"qwen3-asr-flash", "qwen3-asr-flash-filetrans"}
	default:
		return nil
	}
}

// DefaultSTTModel is the initial model offered when selecting a speech engine.
func DefaultSTTModel(p STTProvider) string {
	if models := STTModelPresets(p); len(models) > 0 {
		return models[0]
	}
	return ""
}

// DictationPreset returns a new binding for a macOS double-press preset.
func DictationPreset(id string) (HotkeyBinding, bool) {
	b := HotkeyBinding{Mode: HotkeyPTT, DoubleTap: true}
	switch id {
	case "control_double":
		b.Modifiers = []HotkeyModifier{ModifierControl}
	case "fn_double":
		b.Modifiers = []HotkeyModifier{ModifierFn}
	case "any_cmd_double":
		b.Modifiers = []HotkeyModifier{ModifierCommand}
	case "right_cmd_double":
		b.Key = "MetaRight"
	case "left_cmd_double":
		b.Key = "MetaLeft"
	default:
		return HotkeyBinding{}, false
	}
	return b, true
}

// DictationPresetID returns custom for user-defined bindings.
func DictationPresetID(b HotkeyBinding) string {
	if !b.DoubleTap || b.DoubleTapHold || b.Toggle {
		return "custom"
	}
	switch {
	case b.Key == "" && len(b.Modifiers) == 1 && b.Modifiers[0] == ModifierControl:
		return "control_double"
	case b.Key == "" && len(b.Modifiers) == 1 && b.Modifiers[0] == ModifierFn:
		return "fn_double"
	case b.Key == "MetaRight" && len(b.Modifiers) == 0:
		return "right_cmd_double"
	case b.Key == "MetaLeft" && len(b.Modifiers) == 0:
		return "left_cmd_double"
	case b.Key == "" && len(b.Modifiers) == 1 && b.Modifiers[0] == ModifierCommand:
		return "any_cmd_double"
	default:
		return "custom"
	}
}

// LLMPreset returns the built-in endpoint and initial model without attaching
// any existing Keychain item to a different service.
func LLMPreset(id string) (LLMConfig, bool) {
	if id == string(LLMCodex) {
		return LLMConfig{Provider: id}, true
	}
	for _, m := range BuiltinProviderPlugins() {
		if m.ID == id && slices.Contains(m.Capabilities, "llm") {
			return LLMConfig{Provider: id, BaseURL: m.BaseURL, Model: m.DefaultLLMModel}, true
		}
	}
	return LLMConfig{}, false
}
