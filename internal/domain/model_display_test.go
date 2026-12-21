package domain

import "testing"

func TestFormatProviderDisplayName(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"custom", ""},
		{"CUSTOM", ""},
		{"codex", "Codex"},
		{"openai", "OpenAI"},
		{"api.openai.com", "OpenAI"},
		{"anthropic", "Anthropic"},
		{"api.anthropic.com", "Anthropic"},
		{"claude", "Anthropic"},
		{"deepseek", "DeepSeek"},
		{"api.deepseek.com", "DeepSeek"},
		{"openrouter", "OpenRouter"},
		{"openrouter.ai", "OpenRouter"},
		{"gemini", "Google"},
		{"google", "Google"},
		{"generativelanguage.googleapis.com", "Google"},
		{"groq", "Groq"},
		{"api.groq.com", "Groq"},
		{"ollama", "Ollama"},
		{"omlx", "oMLX"},
		{"happeny", "Happeny"},
		{"302ai", "302.AI"},
		{"302.ai", "302.AI"},
		{"moonshot", "Moonshot"},
		{"kimi", "Moonshot"},
		{"siliconflow", "SiliconFlow"},
		{"zhipu", "Zhipu"},
		{"bigmodel.cn", "Zhipu"},
		{"volcengine", "Volcengine"},
		{"ark", "Volcengine"},
		{"aliyun", "Aliyun"},
		{"dashscope", "Aliyun"},
		{"localhost", "localhost"},
		{"127.0.0.1", "127.0.0.1"},
		{"my-proxy", "my-proxy"},
		{"custom-llm", "custom-llm"},
	}

	for _, tc := range cases {
		if got := FormatProviderDisplayName(tc.in); got != tc.want {
			t.Errorf("FormatProviderDisplayName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFormatModelDisplayName(t *testing.T) {
	cases := []struct {
		id          string
		displayName string
		want        string
	}{
		// Vendor prefix stripping & explicit displayName rules
		{"happeny/gpt-6-luna", "", "GPT-6 Luna"},
		{"happeny/gpt-6-luna", "happeny/gpt-6-luna", "GPT-6 Luna"},
		{"happeny/gpt-6-luna", "gpt-6-luna", "GPT-6 Luna"},
		{"happeny/gpt-6-luna", "GPT-6 Luna", "GPT-6 Luna"},
		{"happeny/gpt-6-luna", "happeny/GPT-6 Luna", "GPT-6 Luna"},
		{"openai/gpt-4o-mini", "", "GPT-4o Mini"},
		{"anthropic/claude-3.7-sonnet-20250219", "", "Claude 3.7 Sonnet"},

		// GPT / OpenAI
		{"gpt-6-luna", "", "GPT-6 Luna"},
		{"gpt-6-luna-261017", "", "GPT-6 Luna"},
		{"gpt-6.3-astra", "", "GPT-6.3 Astra"},
		{"gpt-5.3-codex", "", "GPT-5.3 Codex"},
		{"gpt-5.3-codex-spark", "", "GPT-5.3 Codex Spark"},
		{"gpt-4o-mini", "", "GPT-4o Mini"},
		{"gpt-4o", "", "GPT-4o"},
		{"gpt-4.1-nano", "", "GPT-4.1 Nano"},
		{"o1-mini", "", "o1 Mini"},
		{"o3", "", "o3"},
		{"o4-mini", "", "o4 Mini"},

		// Claude
		{"claude-3.7-sonnet-20250219", "", "Claude 3.7 Sonnet"},
		{"claude-3-5-sonnet-20241022", "", "Claude 3.5 Sonnet"},
		{"claude-3-5-haiku", "", "Claude 3.5 Haiku"},
		{"claude-sonnet-4-5", "", "Claude Sonnet 4.5"},
		{"claude-opus-4-1", "", "Claude Opus 4.1"},
		{"claude-opus-4-1-261017", "", "Claude Opus 4.1"},

		// Gemini
		{"gemini-2.5-flash", "", "Gemini 2.5 Flash"},
		{"gemini-2.5-pro", "", "Gemini 2.5 Pro"},
		{"gemini-2.0-flash-lite", "", "Gemini 2.0 Flash Lite"},

		// DeepSeek
		{"deepseek-chat", "", "DeepSeek Chat"},
		{"deepseek-reasoner", "", "DeepSeek Reasoner"},
		{"deepseek-v3", "", "DeepSeek V3"},
		{"deepseek-r1", "", "DeepSeek R1"},

		// Qwen
		{"qwen2.5-72b-instruct", "", "Qwen 2.5 72B"},
		{"qwen3-32b", "", "Qwen 3 32B"},
		{"qwen-max", "", "Qwen Max"},

		// Llama
		{"llama-3.3-70b-instruct", "", "Llama 3.3 70B"},

		// GLM / Kimi / Doubao
		{"glm-4-flash", "", "GLM-4 Flash"},
		{"kimi-k2", "", "Kimi K2"},
		{"doubao-1.5-pro", "", "Doubao 1.5 Pro"},

		// Unknown custom models preserve clean base name
		{"my-proxy/custom-default", "", "custom-default"},
		{"my-proxy/custom-default", "my-proxy/custom-default", "custom-default"},
		{"my-proxy/custom-default", "Custom Friendly Name", "Custom Friendly Name"},
		{"whisper-1", "", "whisper-1"},
		{"GPT-6 Luna", "", "GPT-6 Luna"},
		{"", "GPT-6 Luna", "GPT-6 Luna"},
		{"", "", ""},
	}

	for _, tc := range cases {
		if got := FormatModelDisplayName(tc.id, tc.displayName); got != tc.want {
			t.Errorf("FormatModelDisplayName(%q, %q) = %q, want %q", tc.id, tc.displayName, got, tc.want)
		}
	}
}

func TestSplitAndFormatModelWithProvider(t *testing.T) {
	cases := []struct {
		provider    string
		modelID     string
		displayName string
		wantModel   string
		wantProv    string
		wantFull    string
		wantCompact string
	}{
		{"codex", "happeny/gpt-6-luna", "", "GPT-6 Luna", "Codex", "GPT-6 Luna · Codex", "GPT-6 Luna"},
		{"openai", "gpt-4o-mini", "", "GPT-4o Mini", "OpenAI", "GPT-4o Mini · OpenAI", "GPT-4o Mini"},
		{"deepseek", "deepseek-chat", "", "DeepSeek Chat", "DeepSeek", "DeepSeek Chat · DeepSeek", "DeepSeek Chat"},
		{"custom", "happeny/gpt-6-luna", "", "GPT-6 Luna", "Happeny", "GPT-6 Luna · Happeny", "GPT-6 Luna"},
		{"", "happeny/gpt-6-luna", "", "GPT-6 Luna", "Happeny", "GPT-6 Luna · Happeny", "GPT-6 Luna"},
		{"openrouter", "anthropic/claude-3.7-sonnet-20250219", "", "Claude 3.7 Sonnet", "OpenRouter", "Claude 3.7 Sonnet · OpenRouter", "Claude 3.7 Sonnet"},
		{"custom", "qwen2.5-72b-instruct", "", "Qwen 2.5 72B", "", "Qwen 2.5 72B", "Qwen 2.5 72B"},
		{"codex", "codex", "", "Codex", "", "Codex", "Codex"},
		{"codex", "", "", "", "Codex", "Codex", "Codex"},
		{"", "", "", "", "", "", ""},
	}

	for _, tc := range cases {
		m, p := SplitModelAndProvider(tc.provider, tc.modelID, tc.displayName)
		if m != tc.wantModel || p != tc.wantProv {
			t.Errorf("SplitModelAndProvider(%q, %q, %q) = (%q, %q), want (%q, %q)",
				tc.provider, tc.modelID, tc.displayName, m, p, tc.wantModel, tc.wantProv)
		}
		if got := FormatModelWithProvider(tc.provider, tc.modelID, tc.displayName, true); got != tc.wantFull {
			t.Errorf("FormatModelWithProvider(%q, %q, %q, true) = %q, want %q",
				tc.provider, tc.modelID, tc.displayName, got, tc.wantFull)
		}
		if got := FormatModelWithProvider(tc.provider, tc.modelID, tc.displayName, false); got != tc.wantCompact {
			t.Errorf("FormatModelWithProvider(%q, %q, %q, false) = %q, want %q",
				tc.provider, tc.modelID, tc.displayName, got, tc.wantCompact)
		}
	}
}
