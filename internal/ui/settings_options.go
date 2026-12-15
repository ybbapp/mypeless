package ui

import (
	"fmt"
	"strings"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

type selectOption struct {
	Label string
	Value string
}

func optionLabels(opts []selectOption) []string {
	out := make([]string, len(opts))
	for i, o := range opts {
		out[i] = o.Label
	}
	return out
}

func labelForOption(opts []selectOption, value string) string {
	norm := strings.TrimSpace(value)
	if strings.EqualFold(norm, "auto") {
		norm = ""
	}
	for _, o := range opts {
		if strings.EqualFold(o.Value, norm) {
			return o.Label
		}
	}
	if len(opts) > 0 {
		return opts[0].Label
	}
	return value
}

func valueForOption(opts []selectOption, label string) (string, bool) {
	for _, o := range opts {
		if o.Label == label {
			return o.Value, true
		}
	}
	return "", false
}

// defaultAppleSpeechLanguage picks a concrete locale matching the UI language,
// because Apple's SFSpeechRecognizer operates on one fixed locale rather than
// automatic multilingual detection.
func defaultAppleSpeechLanguage(uiLang domain.Language) string {
	if uiLang == domain.LanguageChinese {
		return "zh-CN"
	}
	return "en-US"
}

func normalizeAppleSpeechLocale(raw string, uiLang domain.Language) string {
	v := strings.TrimSpace(strings.ReplaceAll(raw, "_", "-"))
	switch strings.ToLower(v) {
	case "":
		return defaultAppleSpeechLanguage(uiLang)
	case "zh", "zh-hans", "zh-cn":
		return "zh-CN"
	case "zh-hant", "zh-tw":
		return "zh-TW"
	case "zh-hk", "yue", "yue-cn":
		return "zh-HK"
	case "en", "en-us":
		return "en-US"
	case "en-gb":
		return "en-GB"
	case "ja", "ja-jp":
		return "ja-JP"
	case "ko", "ko-kr":
		return "ko-KR"
	case "fr", "fr-fr":
		return "fr-FR"
	case "de", "de-de":
		return "de-DE"
	case "es", "es-es":
		return "es-ES"
	default:
		return v
	}
}

func appleSpeechLanguageOptions(uiLang domain.Language) []selectOption {
	return []selectOption{
		{Label: trBi(uiLang, "Chinese (Simplified) — zh-CN", "简体中文（中国大陆）"), Value: "zh-CN"},
		{Label: trBi(uiLang, "English (United States) — en-US", "英语（美国）"), Value: "en-US"},
		{Label: trBi(uiLang, "Chinese (Traditional) — zh-TW", "繁體中文（台灣）"), Value: "zh-TW"},
		{Label: trBi(uiLang, "Cantonese — zh-HK", "粤语（香港）"), Value: "zh-HK"},
		{Label: trBi(uiLang, "English (United Kingdom) — en-GB", "英语（英国）"), Value: "en-GB"},
		{Label: trBi(uiLang, "Japanese — ja-JP", "日语（日本）"), Value: "ja-JP"},
		{Label: trBi(uiLang, "Korean — ko-KR", "韩语（韩国）"), Value: "ko-KR"},
		{Label: trBi(uiLang, "French — fr-FR", "法语（法国）"), Value: "fr-FR"},
		{Label: trBi(uiLang, "German — de-DE", "德语（德国）"), Value: "de-DE"},
		{Label: trBi(uiLang, "Spanish — es-ES", "西班牙语（西班牙）"), Value: "es-ES"},
	}
}

func cloudSTTLanguageOptions(uiLang domain.Language) []selectOption {
	return []selectOption{
		{Label: trBi(uiLang, "Auto Multilingual / Mixed CN-EN (Recommended)", "自动多语言 / 中英混说（推荐）"), Value: ""},
		{Label: trBi(uiLang, "Chinese (Simplified)", "简体中文"), Value: "zh"},
		{Label: trBi(uiLang, "English", "英语"), Value: "en"},
		{Label: trBi(uiLang, "Japanese", "日语"), Value: "ja"},
		{Label: trBi(uiLang, "Korean", "韩语"), Value: "ko"},
		{Label: trBi(uiLang, "French", "法语"), Value: "fr"},
		{Label: trBi(uiLang, "German", "德语"), Value: "de"},
		{Label: trBi(uiLang, "Spanish", "西班牙语"), Value: "es"},
		{Label: trBi(uiLang, "Chinese (Traditional)", "繁體中文"), Value: "zh-TW"},
	}
}

func sttQuickLanguageOptions(uiLang domain.Language) []selectOption {
	return []selectOption{
		{Label: trBi(uiLang, "中文 (zh-CN)", "简体中文 (zh-CN)"), Value: "zh-CN"},
		{Label: trBi(uiLang, "English (en-US)", "英语 (en-US)"), Value: "en-US"},
		{Label: trBi(uiLang, "日本語 (ja-JP)", "日语 (ja-JP)"), Value: "ja-JP"},
		{Label: trBi(uiLang, "한국어 (ko-KR)", "韩语 (ko-KR)"), Value: "ko-KR"},
		{Label: trBi(uiLang, "繁體中文 (zh-TW)", "繁體中文 (zh-TW)"), Value: "zh-TW"},
		{Label: trBi(uiLang, "粤语 (zh-HK)", "粤语 (zh-HK)"), Value: "zh-HK"},
		{Label: trBi(uiLang, "Français (fr-FR)", "法语 (fr-FR)"), Value: "fr-FR"},
		{Label: trBi(uiLang, "Deutsch (de-DE)", "德语 (de-DE)"), Value: "de-DE"},
		{Label: trBi(uiLang, "Español (es-ES)", "西班牙语 (es-ES)"), Value: "es-ES"},
	}
}

func formatSTTLanguageShort(uiLang domain.Language, raw string) string {
	v := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(raw, "_", "-")))
	switch v {
	case "", "auto":
		return trBi(uiLang, "Auto", "自动多语言")
	case "zh", "zh-cn", "zh-hans":
		return trBi(uiLang, "中文", "简体中文")
	case "zh-tw", "zh-hant":
		return "繁體中文"
	case "zh-hk", "yue":
		return trBi(uiLang, "Cantonese", "粤语")
	case "en", "en-us", "en-gb":
		return "English"
	case "ja", "ja-jp":
		return "日本語"
	case "ko", "ko-kr":
		return "한국어"
	case "fr", "fr-fr":
		return "Français"
	case "de", "de-de":
		return "Deutsch"
	case "es", "es-es":
		return "Español"
	default:
		return raw
	}
}

func containsSTTLanguage(list []string, code string) bool {
	for _, item := range list {
		if strings.EqualFold(strings.TrimSpace(item), code) {
			return true
		}
	}
	return false
}

func toggleSTTCandidateLanguage(list []string, code string) []string {
	out := make([]string, 0, len(list)+1)
	removed := false
	for _, item := range list {
		if strings.EqualFold(strings.TrimSpace(item), code) {
			removed = true
			continue
		}
		if strings.TrimSpace(item) != "" {
			out = append(out, item)
		}
	}
	if !removed {
		out = append(out, code)
	}
	return out
}

func translationLanguageOptions(uiLang domain.Language) []selectOption {
	return []selectOption{
		{Label: trBi(uiLang, "English", "英语 (English)"), Value: "en"},
		{Label: trBi(uiLang, "Chinese (Simplified)", "简体中文"), Value: "zh-Hans"},
		{Label: trBi(uiLang, "Chinese (Traditional)", "繁體中文"), Value: "zh-Hant"},
		{Label: trBi(uiLang, "Japanese", "日语"), Value: "ja"},
		{Label: trBi(uiLang, "Korean", "韩语"), Value: "ko"},
		{Label: trBi(uiLang, "French", "法语"), Value: "fr"},
		{Label: trBi(uiLang, "German", "德语"), Value: "de"},
		{Label: trBi(uiLang, "Spanish", "西班牙语"), Value: "es"},
	}
}

func sttDefaultModel(p domain.STTProvider) string {
	switch p {
	case domain.STTOMLX:
		return "Qwen3-ASR-1.7B-4bit"
	case domain.STTOpenAI:
		return "whisper-1"
	case domain.STTDeepgram:
		return "nova-3"
	case domain.STTAssemblyAI:
		return "universal"
	case domain.STTAliyun:
		return "qwen3-asr-flash"
	default:
		return ""
	}
}

func sttModelOptions(p domain.STTProvider) []selectOption {
	switch p {
	case domain.STTOpenAI:
		return []selectOption{
			{Label: "whisper-1", Value: "whisper-1"},
			{Label: "gpt-4o-mini-transcribe", Value: "gpt-4o-mini-transcribe"},
			{Label: "gpt-4o-transcribe", Value: "gpt-4o-transcribe"},
		}
	case domain.STTDeepgram:
		return []selectOption{
			{Label: "nova-3", Value: "nova-3"},
			{Label: "nova-2", Value: "nova-2"},
		}
	case domain.STTAssemblyAI:
		return []selectOption{
			{Label: "universal", Value: "universal"},
			{Label: "best", Value: "best"},
			{Label: "nano", Value: "nano"},
		}
	case domain.STTAliyun:
		return []selectOption{
			{Label: "qwen3-asr-flash", Value: "qwen3-asr-flash"},
			{Label: "qwen3-asr-flash-filetrans", Value: "qwen3-asr-flash-filetrans"},
		}
	default:
		return nil
	}
}

func aliyunRegionOptions(uiLang domain.Language) []selectOption {
	return []selectOption{
		{Label: trBi(uiLang, "China Mainland (cn-beijing)", "中国大陆（北京 cn-beijing）"), Value: "cn-beijing"},
		{Label: trBi(uiLang, "International (ap-southeast-1)", "国际（新加坡 ap-southeast-1）"), Value: "ap-southeast-1"},
	}
}

func volcengineResourceOptions(uiLang domain.Language) []selectOption {
	return []selectOption{
		{Label: trBi(uiLang, "Doubao ASR (volc.seedasr.auc)", "豆包语音识别（volc.seedasr.auc）"), Value: "volc.seedasr.auc"},
		{Label: trBi(uiLang, "BigModel ASR (volc.bigasr.auc)", "大模型录音识别（volc.bigasr.auc）"), Value: "volc.bigasr.auc"},
	}
}

func isDefaultSTTModel(model string) bool {
	trimmed := strings.TrimSpace(model)
	if trimmed == "" {
		return true
	}
	for _, rec := range []string{"Qwen3-ASR-1.7B-4bit", "Qwen3-ASR-0.6B-8bit", "SenseVoiceSmall"} {
		if strings.EqualFold(rec, trimmed) {
			return true
		}
	}
	for _, p := range []domain.STTProvider{domain.STTOpenAI, domain.STTDeepgram, domain.STTAssemblyAI, domain.STTAliyun} {
		for _, opt := range sttModelOptions(p) {
			if strings.EqualFold(opt.Value, trimmed) {
				return true
			}
		}
	}
	return false
}

// applySTTProviderDefaults sets sensible defaults when switching providers so
// users do not need to manually fill technical parameters.
func applySTTProviderDefaults(cfg *domain.STTConfig, next domain.STTProvider, uiLang domain.Language) {
	prev := cfg.Provider
	cfg.Provider = next
	if next == domain.STTAppleSpeech {
		cfg.Language = normalizeAppleSpeechLocale(cfg.Language, uiLang)
		return
	}
	if cfg.CredentialKey == "" || strings.HasPrefix(cfg.CredentialKey, "stt.") {
		cfg.CredentialKey = "stt." + string(next)
	}
	if prev != next {
		if isDefaultSTTModel(cfg.Model) {
			cfg.Model = sttDefaultModel(next)
		}
		if prev == domain.STTAppleSpeech {
			// Reset Apple-specific fixed locale to auto-detect for cloud engines
			// unless user explicitly changes it later.
			cfg.Language = ""
		}
		// Clear BaseURL when switching away from another provider's default URL.
		cfg.BaseURL = ""
	}
	if next == domain.STTOMLX && strings.TrimSpace(cfg.OMLXMode) == "" {
		cfg.OMLXMode = "managed"
	}
	if next == domain.STTAliyun && strings.TrimSpace(cfg.Region) == "" {
		cfg.Region = "cn-beijing"
	}
	if next == domain.STTVolcengine && strings.TrimSpace(cfg.ResourceID) == "" {
		cfg.ResourceID = "volc.seedasr.auc"
	}
}

type llmPreset struct {
	ID      string
	Label   string
	BaseURL string
	Model   string
}

func llmProviderPresets(uiLang domain.Language) []llmPreset {
	return []llmPreset{
		{ID: "omlx", Label: trBi(uiLang, "oMLX (Local AI)", "oMLX（本地 AI）"), BaseURL: "", Model: ""},
		{ID: "openai", Label: "OpenAI", BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini"},
		{ID: "deepseek", Label: "DeepSeek", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat"},
		{ID: "groq", Label: "Groq", BaseURL: "https://api.groq.com/openai/v1", Model: "llama-3.3-70b-versatile"},
		{ID: "openrouter", Label: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1", Model: "openai/gpt-4o-mini"},
		{ID: "ollama", Label: trBi(uiLang, "Ollama (Local)", "Ollama（本地免密钥）"), BaseURL: "http://127.0.0.1:11434/v1", Model: "llama3.2"},
		{ID: "custom", Label: trBi(uiLang, "Custom OpenAI-Compatible", "自定义 OpenAI 兼容接口"), BaseURL: "", Model: ""},
	}
}

func llmPresetNeedsBaseURL(presetID string) bool {
	return presetID == "custom" || presetID == "ollama"
}

func llmPresetNeedsAPIKey(presetID string) bool {
	return presetID != "omlx"
}

func detectLLMPresetID(baseURL string, uiLang domain.Language) string {
	presets := llmProviderPresets(uiLang)
	norm := strings.TrimRight(strings.ToLower(strings.TrimSpace(baseURL)), "/")
	for _, p := range presets {
		if p.BaseURL != "" && strings.TrimRight(strings.ToLower(p.BaseURL), "/") == norm {
			return p.ID
		}
	}
	return "custom"
}

func detectLLMPresetIDForConfig(cfg domain.LLMConfig, uiLang domain.Language) string {
	prov := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if prov == "omlx" {
		return "omlx"
	}
	if strings.TrimSpace(cfg.BaseURL) != "" {
		return detectLLMPresetID(cfg.BaseURL, uiLang)
	}
	for _, p := range llmProviderPresets(uiLang) {
		if p.ID == prov {
			return p.ID
		}
	}
	return "custom"
}

func llmPresetLabelByID(presetID string, uiLang domain.Language) string {
	presets := llmProviderPresets(uiLang)
	for _, p := range presets {
		if strings.EqualFold(p.ID, presetID) {
			return p.Label
		}
	}
	return presets[len(presets)-1].Label
}

func detectLLMPresetLabel(baseURL string, uiLang domain.Language) string {
	return llmPresetLabelByID(detectLLMPresetID(baseURL, uiLang), uiLang)
}

func detectLLMPresetLabelForConfig(cfg domain.LLMConfig, uiLang domain.Language) string {
	return llmPresetLabelByID(detectLLMPresetIDForConfig(cfg, uiLang), uiLang)
}

func formatLLMServiceSummary(uiLang domain.Language, cfg domain.LLMConfig) string {
	prov := strings.ToLower(strings.TrimSpace(cfg.Provider))
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = strings.TrimSpace(cfg.CachedModel)
	}
	if prov == "" && strings.TrimSpace(cfg.BaseURL) == "" && model == "" {
		return ""
	}
	presetID := detectLLMPresetIDForConfig(cfg, uiLang)
	label := llmPresetLabelByID(presetID, uiLang)
	if presetID == "custom" && prov != "" && prov != "custom" {
		label = cfg.Provider
	}
	if model != "" {
		if strings.HasSuffix(label, "）") {
			return label + "· " + model
		}
		return label + " · " + model
	}
	return label
}

func isCloudSTTProvider(p domain.STTProvider) bool {
	switch p {
	case domain.STTOpenAI, domain.STTDeepgram, domain.STTAssemblyAI, domain.STTAliyun, domain.STTVolcengine:
		return true
	default:
		return false
	}
}

func cloudSTTProviders() []domain.STTProvider {
	return []domain.STTProvider{
		domain.STTOpenAI,
		domain.STTDeepgram,
		domain.STTAssemblyAI,
		domain.STTAliyun,
		domain.STTVolcengine,
	}
}

func agentCLIProviderOptions(uiLang domain.Language) []selectOption {
	return []selectOption{
		{Label: trBi(uiLang, "Auto-detect (Recommended)", "自动检测（推荐）"), Value: ""},
		{Label: "Antigravity (agy)", Value: "agy"},
		{Label: "Codex (codex)", Value: "codex"},
		{Label: "Claude Code (claude)", Value: "claude"},
		{Label: "Pi (pi)", Value: "pi"},
		{Label: "OpenCode (opencode)", Value: "opencode"},
		{Label: "Gemini CLI (gemini)", Value: "gemini"},
		{Label: trBi(uiLang, "Custom command", "自定义命令"), Value: "custom"},
	}
}

func agentCLILaunchModeOptions(uiLang domain.Language) []selectOption {
	return []selectOption{
		{Label: trBi(uiLang, "In-app (Default, live progress)", "应用内执行（默认，显示进度）"), Value: "app"},
		{Label: trBi(uiLang, "Herdr (Multi-tab sessions)", "Herdr（支持多会话 Tab）"), Value: "herdr"},
		{Label: trBi(uiLang, "External Terminal", "外部终端"), Value: "terminal"},
	}
}

func agentCLITerminalOptions(uiLang domain.Language) []selectOption {
	return []selectOption{
		{Label: trBi(uiLang, "Auto", "自动"), Value: ""},
		{Label: "Ghostty", Value: "ghostty"},
		{Label: "iTerm2", Value: "iterm"},
		{Label: trBi(uiLang, "macOS Terminal", "macOS 终端"), Value: "terminal"},
	}
}

func maintenanceTimes(current string) []string {
	var times []string
	for hour := range 24 {
		for _, minute := range []int{0, 30} {
			times = append(times, fmt.Sprintf("%02d:%02d", hour, minute))
		}
	}
	if !strings.HasSuffix(current, ":00") && !strings.HasSuffix(current, ":30") {
		times = append(times, current)
	}
	return times
}

func profileMaintenanceIntervalOptions(uiLang domain.Language) []selectOption {
	return []selectOption{
		{Label: trBi(uiLang, "Daily", "每天"), Value: "daily"},
		{Label: trBi(uiLang, "Every 3 days", "每 3 天"), Value: "every_3_days"},
		{Label: trBi(uiLang, "Weekly", "每周"), Value: "weekly"},
	}
}

func agentCLIProviderShortName(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "agy":
		return "Antigravity (agy)"
	case "codex":
		return "Codex (codex)"
	case "claude":
		return "Claude Code (claude)"
	case "pi":
		return "Pi (pi)"
	case "opencode":
		return "OpenCode (opencode)"
	case "gemini":
		return "Gemini CLI (gemini)"
	default:
		if strings.TrimSpace(provider) == "" {
			return "Agent CLI"
		}
		return provider
	}
}

func agentCLITerminalLabel(uiLang domain.Language, terminal string) string {
	switch strings.ToLower(strings.TrimSpace(terminal)) {
	case "herdr":
		return "Herdr"
	case "ghostty":
		return "Ghostty"
	case "iterm":
		return "iTerm2"
	case "terminal":
		return trBi(uiLang, "macOS Terminal", "macOS 终端")
	default:
		if strings.TrimSpace(terminal) == "" {
			return trBi(uiLang, "Terminal", "终端")
		}
		return terminal
	}
}

func isDefaultLLMModel(model string, uiLang domain.Language) bool {
	if strings.TrimSpace(model) == "" {
		return true
	}
	for _, p := range llmProviderPresets(uiLang) {
		if p.Model != "" && strings.EqualFold(p.Model, strings.TrimSpace(model)) {
			return true
		}
	}
	return false
}

func historyRetentionDaysOptions(uiLang domain.Language) []selectOption {
	return []selectOption{
		{Label: trBi(uiLang, "Keep forever", "永久保留"), Value: "0"},
		{Label: trBi(uiLang, "7 days", "保留 7 天"), Value: "7"},
		{Label: trBi(uiLang, "30 days", "保留 30 天"), Value: "30"},
		{Label: trBi(uiLang, "90 days", "保留 90 天"), Value: "90"},
		{Label: trBi(uiLang, "1 year", "保留 1 年"), Value: "365"},
	}
}

func historyMaxEntriesOptions(uiLang domain.Language) []selectOption {
	return []selectOption{
		{Label: trBi(uiLang, "Unlimited", "不限制条数"), Value: "0"},
		{Label: trBi(uiLang, "Up to 200 entries", "最多 200 条"), Value: "200"},
		{Label: trBi(uiLang, "Up to 1,000 entries", "最多 1,000 条"), Value: "1000"},
		{Label: trBi(uiLang, "Up to 5,000 entries", "最多 5,000 条"), Value: "5000"},
	}
}

// --- ShortcutRecorder <-> domain.HotkeyBinding conversions ---

var uiKeyToDomainKey = map[mygoui.Key]string{
	mygoui.KeyA: "KeyA", mygoui.KeyB: "KeyB", mygoui.KeyC: "KeyC", mygoui.KeyD: "KeyD",
	mygoui.KeyE: "KeyE", mygoui.KeyF: "KeyF", mygoui.KeyG: "KeyG", mygoui.KeyH: "KeyH",
	mygoui.KeyI: "KeyI", mygoui.KeyJ: "KeyJ", mygoui.KeyK: "KeyK", mygoui.KeyL: "KeyL",
	mygoui.KeyM: "KeyM", mygoui.KeyN: "KeyN", mygoui.KeyO: "KeyO", mygoui.KeyP: "KeyP",
	mygoui.KeyQ: "KeyQ", mygoui.KeyR: "KeyR", mygoui.KeyS: "KeyS", mygoui.KeyT: "KeyT",
	mygoui.KeyU: "KeyU", mygoui.KeyV: "KeyV", mygoui.KeyW: "KeyW", mygoui.KeyX: "KeyX",
	mygoui.KeyY: "KeyY", mygoui.KeyZ: "KeyZ",
	mygoui.Key0: "Digit0", mygoui.Key1: "Digit1", mygoui.Key2: "Digit2", mygoui.Key3: "Digit3",
	mygoui.Key4: "Digit4", mygoui.Key5: "Digit5", mygoui.Key6: "Digit6", mygoui.Key7: "Digit7",
	mygoui.Key8: "Digit8", mygoui.Key9: "Digit9",
	mygoui.KeySpace: "Space", mygoui.KeyEnter: "Enter", mygoui.KeyTab: "Tab",
	mygoui.KeyBackspace: "Backspace", mygoui.KeyDelete: "Delete",
	mygoui.KeyHome: "Home", mygoui.KeyEnd: "End", mygoui.KeyPageUp: "PageUp", mygoui.KeyPageDown: "PageDown",
	mygoui.KeyLeft: "ArrowLeft", mygoui.KeyRight: "ArrowRight", mygoui.KeyUp: "ArrowUp", mygoui.KeyDown: "ArrowDown",
	mygoui.KeyF1: "F1", mygoui.KeyF2: "F2", mygoui.KeyF3: "F3", mygoui.KeyF4: "F4",
	mygoui.KeyF5: "F5", mygoui.KeyF6: "F6", mygoui.KeyF7: "F7", mygoui.KeyF8: "F8",
	mygoui.KeyF9: "F9", mygoui.KeyF10: "F10", mygoui.KeyF11: "F11", mygoui.KeyF12: "F12",
	mygoui.KeyMinus: "Minus", mygoui.KeyEqual: "Equal", mygoui.KeyComma: "Comma",
	mygoui.KeyPeriod: "Period", mygoui.KeySlash: "Slash", mygoui.KeySemicolon: "Semicolon",
	mygoui.KeyQuote: "Quote", mygoui.KeyBracketLeft: "BracketLeft", mygoui.KeyBracketRight: "BracketRight",
	mygoui.KeyBackslash: "Backslash", mygoui.KeyBackquote: "Backquote",
}

var domainKeyToUIKey = func() map[string]mygoui.Key {
	out := make(map[string]mygoui.Key, len(uiKeyToDomainKey))
	for k, name := range uiKeyToDomainKey {
		out[strings.ToLower(name)] = k
		if strings.HasPrefix(name, "Key") && len(name) == 4 {
			out[strings.ToLower(name[3:])] = k
		} else if strings.HasPrefix(name, "Digit") && len(name) == 6 {
			out[name[5:]] = k
		}
	}
	return out
}()

func bindingToKeyShortcut(b domain.HotkeyBinding) mygoui.KeyShortcut {
	if b.Key == "" {
		return mygoui.KeyShortcut{}
	}
	uiKey, ok := domainKeyToUIKey[strings.ToLower(strings.TrimSpace(b.Key))]
	if !ok {
		return mygoui.KeyShortcut{}
	}
	var mods mygoui.Modifiers
	for _, m := range b.Modifiers {
		switch m {
		case domain.ModifierCommand:
			mods |= mygoui.Super
		case domain.ModifierControl:
			mods |= mygoui.Ctrl
		case domain.ModifierOption:
			mods |= mygoui.Alt
		case domain.ModifierShift:
			mods |= mygoui.Shift
		case domain.ModifierFn:
			// Fn combos are not representable in ui.KeyShortcut.
			return mygoui.KeyShortcut{}
		}
	}
	return mygoui.KeyShortcut{Mods: mods, Key: uiKey}
}

func keyShortcutToBinding(ks mygoui.KeyShortcut, mode domain.HotkeyMode, toggle bool) (domain.HotkeyBinding, bool) {
	if ks.IsZero() {
		return domain.HotkeyBinding{Mode: mode, Toggle: toggle}, true
	}
	keyName, ok := uiKeyToDomainKey[ks.Key]
	if !ok {
		return domain.HotkeyBinding{}, false
	}
	var mods []domain.HotkeyModifier
	if ks.Mods&mygoui.Super != 0 {
		mods = append(mods, domain.ModifierCommand)
	}
	if ks.Mods&mygoui.Ctrl != 0 {
		mods = append(mods, domain.ModifierControl)
	}
	if ks.Mods&mygoui.Alt != 0 {
		mods = append(mods, domain.ModifierOption)
	}
	if ks.Mods&mygoui.Shift != 0 {
		mods = append(mods, domain.ModifierShift)
	}
	return domain.HotkeyBinding{
		Key:       keyName,
		Modifiers: mods,
		Mode:      mode,
		Toggle:    toggle,
	}, true
}

func isModifierOnlyPreset(b domain.HotkeyBinding, key string, mod domain.HotkeyModifier) bool {
	if key != "" {
		return strings.EqualFold(b.Key, key) && len(b.Modifiers) == 0
	}
	return b.Key == "" && len(b.Modifiers) == 1 && b.Modifiers[0] == mod
}

func validateShortcutForMode(cfg domain.HotkeyConfig, mode domain.HotkeyMode, candidate domain.HotkeyBinding, uiLang domain.Language) error {
	if candidate.Key == "" && len(candidate.Modifiers) == 0 {
		return nil
	}
	for _, other := range cfg.Bindings {
		if other.Mode == mode {
			continue
		}
		if sameHotkeyBinding(other, candidate) {
			return fmt.Errorf("%s", trBi(uiLang, "Already used by another shortcut", "已被其他快捷键占用"))
		}
		// Reject modifier-only prefix conflicts (e.g. Option alone vs Option+Space).
		if other.Key == "" && len(other.Modifiers) > 0 && containsAllModifiers(candidate.Modifiers, other.Modifiers) {
			return fmt.Errorf("%s", trBi(uiLang, "Conflicts with modifier-only shortcut", "与单修饰键快捷键冲突"))
		}
		if candidate.Key == "" && len(candidate.Modifiers) > 0 && containsAllModifiers(other.Modifiers, candidate.Modifiers) {
			return fmt.Errorf("%s", trBi(uiLang, "Conflicts with another shortcut", "与其他快捷键冲突"))
		}
	}
	return nil
}

func sameHotkeyBinding(a, b domain.HotkeyBinding) bool {
	if !strings.EqualFold(strings.TrimSpace(a.Key), strings.TrimSpace(b.Key)) {
		return false
	}
	if len(a.Modifiers) != len(b.Modifiers) {
		return false
	}
	return containsAllModifiers(a.Modifiers, b.Modifiers)
}

func containsAllModifiers(superset, subset []domain.HotkeyModifier) bool {
	for _, want := range subset {
		found := false
		for _, m := range superset {
			if m == want {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
