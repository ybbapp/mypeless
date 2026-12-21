package domain

import (
	"strings"
	"unicode"
)

// FormatProviderDisplayName normalizes common LLM provider identifiers, hosts,
// and gateway prefixes into formal display names. Returns "" for "custom" or
// empty input so callers can infer the provider from a vendor-prefixed model ID.
func FormatProviderDisplayName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	key := strings.ToLower(trimmed)
	key = strings.TrimPrefix(key, "https://")
	key = strings.TrimPrefix(key, "http://")
	if idx := strings.IndexByte(key, '/'); idx >= 0 {
		key = key[:idx]
	}
	if idx := strings.IndexByte(key, ':'); idx >= 0 {
		key = key[:idx]
	}

	switch key {
	case "custom":
		return ""
	case "codex":
		return "Codex"
	case "openai", "api.openai.com":
		return "OpenAI"
	case "anthropic", "api.anthropic.com", "claude":
		return "Anthropic"
	case "deepseek", "api.deepseek.com":
		return "DeepSeek"
	case "openrouter", "openrouter.ai":
		return "OpenRouter"
	case "gemini", "google", "generativelanguage.googleapis.com":
		return "Google"
	case "groq", "api.groq.com":
		return "Groq"
	case "ollama":
		return "Ollama"
	case "sglang_omni":
		return "sglang-omni"
	case "lmstudio":
		return "LM Studio"
	case "omlx":
		return "oMLX"
	case "happeny":
		return "Happeny"
	case "302ai", "302.ai", "api.302.ai":
		return "302.AI"
	case "moonshot", "kimi", "api.moonshot.cn":
		return "Moonshot"
	case "siliconflow", "api.siliconflow.cn":
		return "SiliconFlow"
	case "zhipu", "bigmodel.cn", "open.bigmodel.cn":
		return "Zhipu"
	case "volcengine", "ark":
		return "Volcengine"
	case "aliyun", "dashscope", "dashscope.aliyuncs.com":
		return "Aliyun"
	case "mistral", "api.mistral.ai":
		return "Mistral"
	case "xai", "api.x.ai":
		return "xAI"
	case "azure":
		return "Azure"
	}

	switch {
	case strings.HasSuffix(key, ".bigmodel.cn"):
		return "Zhipu"
	case strings.HasSuffix(key, ".volces.com"):
		return "Volcengine"
	case strings.HasSuffix(key, ".aliyuncs.com"):
		return "Aliyun"
	}

	return trimmed
}

// FormatModelDisplayName returns a clean formal display name for a model ID
// (and optional upstream displayName), stripping leading vendor/ prefixes and
// formatting mainstream model families while preserving unknown custom IDs.
func FormatModelDisplayName(id, displayName string) string {
	id = strings.TrimSpace(id)
	dn := strings.TrimSpace(displayName)

	idBase := stripModelVendorPrefix(id)
	dnBase := stripModelVendorPrefix(dn)

	if dnBase != "" && !strings.EqualFold(dn, id) && !strings.EqualFold(dnBase, idBase) && !isBareModelSlug(dnBase) {
		return dnBase
	}

	base := idBase
	if base == "" {
		base = dnBase
	}
	if base == "" {
		return ""
	}
	// Preserve already-formatted human names (containing spaces).
	if strings.ContainsAny(base, " \t") {
		return base
	}

	if formatted, ok := formatKnownModelFamily(base); ok {
		return formatted
	}
	if dnBase != "" && !strings.EqualFold(dnBase, base) {
		return dnBase
	}
	return base
}

// SplitModelAndProvider resolves the formal model name and formal provider name.
// Provider resolution prefers the explicit provider argument, falling back to a
// vendor/ prefix in modelID when provider is empty or "custom".
func SplitModelAndProvider(provider, modelID, displayName string) (modelName, providerName string) {
	modelName = FormatModelDisplayName(modelID, displayName)
	providerName = FormatProviderDisplayName(provider)
	if providerName == "" {
		if prefix, ok := modelVendorPrefix(modelID); ok {
			providerName = FormatProviderDisplayName(prefix)
		} else if prefix, ok := modelVendorPrefix(displayName); ok {
			providerName = FormatProviderDisplayName(prefix)
		}
	}
	if modelName != "" && providerName != "" && strings.EqualFold(modelName, providerName) {
		modelName = providerName
		providerName = ""
	}
	return modelName, providerName
}

// FormatModelWithProvider formats a formal model label, putting the model name
// first and optionally appending " · <Provider Name>" when includeProvider is true.
func FormatModelWithProvider(provider, modelID, displayName string, includeProvider bool) string {
	modelName, providerName := SplitModelAndProvider(provider, modelID, displayName)
	if modelName != "" && providerName != "" && includeProvider {
		return modelName + " · " + providerName
	}
	if modelName != "" {
		return modelName
	}
	return providerName
}

func modelVendorPrefix(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	prefix, rest, ok := strings.Cut(s, "/")
	if !ok || strings.TrimSpace(prefix) == "" || strings.TrimSpace(rest) == "" {
		return "", false
	}
	return strings.TrimSpace(prefix), true
}

func stripModelVendorPrefix(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 && idx+1 < len(s) {
		return strings.TrimSpace(s[idx+1:])
	}
	return s
}

func isBareModelSlug(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t") {
		return false
	}
	if strings.ContainsRune(s, '/') {
		return true
	}
	low := strings.ToLower(s)
	if low == s {
		if strings.ContainsAny(s, "-_") {
			return true
		}
		switch low {
		case "o1", "o3", "o4":
			return true
		}
	}
	return false
}

func formatKnownModelFamily(base string) (string, bool) {
	low := strings.ToLower(base)

	// GPT family: gpt-6-luna -> GPT-6 Luna, gpt-4o-mini -> GPT-4o Mini
	if strings.HasPrefix(low, "gpt-") {
		parts := splitModelSlug(base)
		if len(parts) < 2 {
			return "GPT", true
		}
		rest := stripTrailingDateTokens(parts[1:])
		if len(rest) == 0 {
			return "GPT", true
		}
		out := []string{"GPT-" + formatGPTVersionToken(rest[0])}
		for _, tok := range rest[1:] {
			out = append(out, formatModelToken(tok))
		}
		return strings.Join(out, " "), true
	}

	// OpenAI reasoning models: o1, o1-mini, o3, o3-mini, o4-mini
	if low == "o1" || low == "o3" || low == "o4" ||
		strings.HasPrefix(low, "o1-") || strings.HasPrefix(low, "o3-") || strings.HasPrefix(low, "o4-") {
		parts := splitModelSlug(base)
		rest := stripTrailingDateTokens(parts[1:])
		out := []string{strings.ToLower(parts[0])}
		for _, tok := range rest {
			out = append(out, formatModelToken(tok))
		}
		return strings.Join(out, " "), true
	}

	// Claude family: claude-3.7-sonnet-20250219 -> Claude 3.7 Sonnet,
	// claude-sonnet-4-5 -> Claude Sonnet 4.5, claude-opus-4-1 -> Claude Opus 4.1
	if strings.HasPrefix(low, "claude-") {
		parts := splitModelSlug(base)
		rest := mergeSingleDigitVersionPairs(stripTrailingDateTokens(parts[1:]))
		out := []string{"Claude"}
		for _, tok := range rest {
			out = append(out, formatModelToken(tok))
		}
		return strings.Join(out, " "), true
	}

	// Gemini family: gemini-2.5-flash -> Gemini 2.5 Flash
	if strings.HasPrefix(low, "gemini-") {
		parts := splitModelSlug(base)
		rest := stripTrailingDateTokens(parts[1:])
		out := []string{"Gemini"}
		for _, tok := range rest {
			out = append(out, formatModelToken(tok))
		}
		return strings.Join(out, " "), true
	}

	// DeepSeek family: deepseek-chat -> DeepSeek Chat, deepseek-v3 -> DeepSeek V3
	if strings.HasPrefix(low, "deepseek-") {
		parts := splitModelSlug(base)
		rest := stripTrailingDateTokens(parts[1:])
		out := []string{"DeepSeek"}
		for _, tok := range rest {
			out = append(out, formatModelToken(tok))
		}
		return strings.Join(out, " "), true
	}

	// Qwen family: qwen2.5-72b-instruct -> Qwen 2.5 72B, qwen3-32b -> Qwen 3 32B, qwen-max -> Qwen Max
	if strings.HasPrefix(low, "qwen-") || (strings.HasPrefix(low, "qwen") && len(low) > 4 && low[4] >= '0' && low[4] <= '9') {
		parts := splitModelSlug(base)
		first := parts[0]
		rest := parts[1:]
		if len(first) > 4 {
			rest = append([]string{first[4:]}, rest...)
		}
		rest = stripTrailingDateTokens(rest)
		rest = stripTrailingInstruct(rest)
		out := []string{"Qwen"}
		for _, tok := range rest {
			out = append(out, formatModelToken(tok))
		}
		return strings.Join(out, " "), true
	}

	// Llama family: llama-3.3-70b-instruct -> Llama 3.3 70B
	if strings.HasPrefix(low, "llama-") || (strings.HasPrefix(low, "llama") && len(low) > 5 && low[5] >= '0' && low[5] <= '9') {
		parts := splitModelSlug(base)
		first := parts[0]
		rest := parts[1:]
		if len(first) > 5 {
			rest = append([]string{first[5:]}, rest...)
		}
		rest = stripTrailingDateTokens(rest)
		rest = stripTrailingInstruct(rest)
		out := []string{"Llama"}
		for _, tok := range rest {
			out = append(out, formatModelToken(tok))
		}
		return strings.Join(out, " "), true
	}

	// GLM family: glm-4-flash -> GLM-4 Flash, glm-4.5-air -> GLM-4.5 Air
	if strings.HasPrefix(low, "glm-") {
		parts := splitModelSlug(base)
		rest := stripTrailingDateTokens(parts[1:])
		if len(rest) == 0 {
			return "GLM", true
		}
		out := []string{"GLM-" + rest[0]}
		for _, tok := range rest[1:] {
			out = append(out, formatModelToken(tok))
		}
		return strings.Join(out, " "), true
	}

	// Kimi family: kimi-k2 -> Kimi K2
	if strings.HasPrefix(low, "kimi-") {
		parts := splitModelSlug(base)
		rest := stripTrailingDateTokens(parts[1:])
		out := []string{"Kimi"}
		for _, tok := range rest {
			out = append(out, formatModelToken(tok))
		}
		return strings.Join(out, " "), true
	}

	// Doubao family: doubao-1.5-pro -> Doubao 1.5 Pro
	if strings.HasPrefix(low, "doubao-") {
		parts := splitModelSlug(base)
		rest := stripTrailingDateTokens(parts[1:])
		out := []string{"Doubao"}
		for _, tok := range rest {
			out = append(out, formatModelToken(tok))
		}
		return strings.Join(out, " "), true
	}

	return "", false
}

func splitModelSlug(s string) []string {
	raw := strings.FieldsFunc(s, func(r rune) bool {
		return r == '-' || r == '_'
	})
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func stripTrailingDateTokens(parts []string) []string {
	out := parts
	for len(out) > 1 {
		last := out[len(out)-1]
		if isCompactDateToken(last) {
			out = out[:len(out)-1]
			continue
		}
		if len(out) > 3 && isHyphenDateTriplet(out[len(out)-3], out[len(out)-2], out[len(out)-1]) {
			out = out[:len(out)-3]
			continue
		}
		break
	}
	return out
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func validMonthDay(mm, dd string) bool {
	if len(mm) != 2 || len(dd) != 2 || !isAllDigits(mm) || !isAllDigits(dd) {
		return false
	}
	m := int(mm[0]-'0')*10 + int(mm[1]-'0')
	d := int(dd[0]-'0')*10 + int(dd[1]-'0')
	return m >= 1 && m <= 12 && d >= 1 && d <= 31
}

func isCompactDateToken(tok string) bool {
	if !isAllDigits(tok) {
		return false
	}
	switch len(tok) {
	case 8:
		return strings.HasPrefix(tok, "20") && validMonthDay(tok[4:6], tok[6:8])
	case 6:
		return validMonthDay(tok[2:4], tok[4:6])
	default:
		return false
	}
}

func isHyphenDateTriplet(y, m, d string) bool {
	return len(y) == 4 && isAllDigits(y) && strings.HasPrefix(y, "20") && validMonthDay(m, d)
}

func stripTrailingInstruct(parts []string) []string {
	if len(parts) > 1 && strings.EqualFold(parts[len(parts)-1], "instruct") {
		return parts[:len(parts)-1]
	}
	return parts
}

func mergeSingleDigitVersionPairs(parts []string) []string {
	if len(parts) < 2 {
		return parts
	}
	out := make([]string, 0, len(parts))
	for i := 0; i < len(parts); i++ {
		if i+1 < len(parts) && isSingleDigit(parts[i]) && isSingleDigit(parts[i+1]) {
			out = append(out, parts[i]+"."+parts[i+1])
			i++
			continue
		}
		out = append(out, parts[i])
	}
	return out
}

func isSingleDigit(s string) bool {
	return len(s) == 1 && s[0] >= '0' && s[0] <= '9'
}

func formatGPTVersionToken(tok string) string {
	low := strings.ToLower(tok)
	// Preserve lowercase "o" in "4o".
	if len(low) >= 2 && low[0] >= '0' && low[0] <= '9' && low[len(low)-1] == 'o' {
		return low
	}
	return tok
}

func formatModelToken(tok string) string {
	if tok == "" {
		return ""
	}
	low := strings.ToLower(tok)

	// Parameter size or context tokens: 72b -> 72B, 0.5b -> 0.5B, 32k -> 32K
	if len(low) >= 2 && (low[len(low)-1] == 'b' || low[len(low)-1] == 'k') && isNumericPrefix(low[:len(low)-1]) {
		return low[:len(low)-1] + strings.ToUpper(low[len(low)-1:])
	}

	// Short version prefixes like v3, v3.1, r1, k2 -> V3, V3.1, R1, K2
	if len(low) >= 2 && (low[0] == 'v' || low[0] == 'r' || low[0] == 'k') && isNumericPrefix(low[1:]) {
		return strings.ToUpper(low[:1]) + low[1:]
	}

	// Pure numeric / dotted version token: 2.5, 3.7, 4
	if isNumericPrefix(low) {
		return low
	}

	// Keep known uppercase acronyms intact.
	switch low {
	case "ai", "vl", "moe", "oss", "xl", "xxl":
		return strings.ToUpper(low)
	}

	// Title-case alphabetic words.
	runes := []rune(low)
	if len(runes) > 0 && unicode.IsLetter(runes[0]) {
		runes[0] = unicode.ToUpper(runes[0])
		return string(runes)
	}
	return tok
}

func isNumericPrefix(s string) bool {
	if s == "" {
		return false
	}
	seenDigit := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			seenDigit = true
			continue
		}
		if c == '.' && seenDigit && i+1 < len(s) {
			continue
		}
		return false
	}
	return seenDigit
}
