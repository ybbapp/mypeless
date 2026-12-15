package pricing

// Base USD rates per million tokens from https://models.dev/api.json, 2026-12-16.
// Only used when the default catalog and its disk cache are unavailable.
var fallbackEntries = func() []entry {
	entries, err := parse([]byte(`{
  "openai": {"models": {
    "gpt-4o": {"cost": {"input": 2.5, "output": 10, "cache_read": 1.25}},
    "gpt-4o-mini": {"cost": {"input": 0.15, "output": 0.6, "cache_read": 0.075}},
    "gpt-4.1": {"cost": {"input": 2, "output": 8, "cache_read": 0.5}},
    "gpt-4.1-mini": {"cost": {"input": 0.4, "output": 1.6, "cache_read": 0.1}},
    "gpt-5.4": {"cost": {"input": 2.5, "output": 15, "cache_read": 0.25}},
    "gpt-5.4-mini": {"cost": {"input": 0.75, "output": 4.5, "cache_read": 0.075}},
    "gpt-5.4-nano": {"cost": {"input": 0.2, "output": 1.25, "cache_read": 0.02}}
  }},
  "anthropic": {"models": {
    "claude-sonnet-4-6": {"cost": {"input": 3, "output": 15, "cache_read": 0.3, "cache_write": 3.75}},
    "claude-opus-4-6": {"cost": {"input": 5, "output": 25, "cache_read": 0.5, "cache_write": 6.25}},
    "claude-haiku-4-5": {"cost": {"input": 1, "output": 5, "cache_read": 0.1, "cache_write": 1.25}}
  }},
  "google": {"models": {
    "gemini-2.5-flash": {"cost": {"input": 0.3, "output": 2.5, "cache_read": 0.03}},
    "gemini-2.5-flash-lite": {"cost": {"input": 0.1, "output": 0.4, "cache_read": 0.01}},
    "gemini-2.5-pro": {"cost": {"input": 0.75, "output": 3.75, "cache_read": 0.075}},
    "gemini-3-flash-preview": {"cost": {"input": 0.5, "output": 3, "cache_read": 0.05}}
  }},
  "alibaba": {"models": {
    "qwen-plus": {"cost": {"input": 0.4, "output": 1.2, "cache_read": 0.08, "cache_write": 0.5}},
    "qwen-max": {"cost": {"input": 1.6, "output": 6.4, "cache_read": 0.32}},
    "qwen-flash": {"cost": {"input": 0.05, "output": 0.4, "cache_read": 0.01, "cache_write": 0.0625}}
  }},
  "deepseek": {"models": {
    "deepseek-v4-flash": {"cost": {"input": 0.15, "output": 0.6, "cache_read": 0.003}},
    "deepseek-v4-pro": {"cost": {"input": 0.66, "output": 1.98, "cache_read": 0.022}}
  }},
  "azure": {"models": {
    "gpt-4.1-nano": {"cost": {"input": 0.1, "output": 0.4, "cache_read": 0.025}},
    "gpt-5": {"cost": {"input": 1.25, "output": 10, "cache_read": 0.125}},
    "gpt-5-mini": {"cost": {"input": 0.25, "output": 2, "cache_read": 0.025}},
    "gpt-5-nano": {"cost": {"input": 0.05, "output": 0.4, "cache_read": 0.005}}
  }},
  "openrouter": {"models": {
    "anthropic/claude-sonnet-4.5": {"cost": {"input": 3, "output": 15, "cache_read": 0.3, "cache_write": 3.75}},
    "openai/gpt-4o-mini": {"cost": {"input": 0.15, "output": 0.6, "cache_read": 0.075}},
    "deepseek/deepseek-chat": {"cost": {"input": 0.32, "output": 0.89}},
    "anthropic/claude-sonnet-4.6": {"cost": {"input": 3, "output": 15, "cache_read": 0.3, "cache_write": 3.75}}
  }},
  "groq": {"models": {
    "llama-3.3-70b-versatile": {"cost": {"input": 0.59, "output": 0.79}}
  }}
}`))
	if err != nil {
		panic(err)
	}
	return entries
}()
