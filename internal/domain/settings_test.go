package domain

import "testing"

func TestLLMConfigCanonicalKeyAndCandidatesIndependentModels(t *testing.T) {
	t.Run("primary codex model A and fallback codex model B stay distinct", func(t *testing.T) {
		cfg := LLMConfig{
			Provider:        string(LLMCodex),
			Model:           "gpt-6-luna",
			ReasoningEffort: "none",
			Fallbacks: []LLMConfig{
				{
					Provider:        string(LLMCodex),
					Model:           "gpt-5.4-mini",
					ReasoningEffort: "low",
				},
			},
		}
		if k1, k2 := cfg.CanonicalKey(), cfg.Fallbacks[0].CanonicalKey(); k1 == k2 || k1 != "codex||gpt-6-luna" || k2 != "codex||gpt-5.4-mini" {
			t.Fatalf("unexpected canonical keys: primary=%q fallback=%q", k1, k2)
		}
		cands := cfg.Candidates()
		if len(cands) != 2 {
			t.Fatalf("len(Candidates) = %d, want 2: %+v", len(cands), cands)
		}
		if cands[0].Model != "gpt-6-luna" || cands[0].ReasoningEffort != "none" {
			t.Fatalf("unexpected primary candidate: %+v", cands[0])
		}
		if cands[1].Model != "gpt-5.4-mini" || cands[1].ReasoningEffort != "low" {
			t.Fatalf("unexpected fallback candidate: %+v", cands[1])
		}
	})

	t.Run("primary codex auto with CachedModel stays distinct from explicit codex fallbacks", func(t *testing.T) {
		cfg := LLMConfig{
			Provider:    string(LLMCodex),
			Model:       "",
			CachedModel: "gpt-6-luna",
			Fallbacks: []LLMConfig{
				{Provider: string(LLMCodex), Model: "gpt-6-luna", ReasoningEffort: "low"},
				{Provider: string(LLMCodex), Model: "gpt-5.4-mini", ReasoningEffort: "medium"},
				// Placeholder "codex" duplicates primary auto ("codex||") and should be deduplicated.
				{Provider: string(LLMCodex), Model: "codex"},
			},
		}
		if got := cfg.CanonicalKey(); got != "codex||" {
			t.Fatalf("primary codex auto CanonicalKey = %q, want %q", got, "codex||")
		}
		if got := cfg.Fallbacks[0].CanonicalKey(); got != "codex||gpt-6-luna" {
			t.Fatalf("fallback #1 CanonicalKey = %q, want %q", got, "codex||gpt-6-luna")
		}
		if got := cfg.Fallbacks[1].CanonicalKey(); got != "codex||gpt-5.4-mini" {
			t.Fatalf("fallback #2 CanonicalKey = %q, want %q", got, "codex||gpt-5.4-mini")
		}
		cands := cfg.Candidates()
		if len(cands) != 3 {
			t.Fatalf("len(Candidates) = %d, want 3: %+v", len(cands), cands)
		}
		if cands[0].Model != "" || cands[1].Model != "gpt-6-luna" || cands[2].Model != "gpt-5.4-mini" || cands[2].ReasoningEffort != "medium" {
			t.Fatalf("unexpected candidates: %+v", cands)
		}
	})

	t.Run("same third-party provider different models and third-party plus codex fallback", func(t *testing.T) {
		cfg := LLMConfig{
			Provider:      "openai",
			BaseURL:       "https://api.openai.com/v1",
			Model:         "gpt-4.1",
			CredentialKey: "llm.api_key",
			Fallbacks: []LLMConfig{
				{
					Provider:      "openai",
					BaseURL:       "https://api.openai.com/v1",
					Model:         "gpt-4o-mini",
					CredentialKey: "llm.fallback.2",
				},
				{
					Provider:        string(LLMCodex),
					Model:           "gpt-5.4-mini",
					ReasoningEffort: "high",
				},
			},
		}
		cands := cfg.Candidates()
		if len(cands) != 3 {
			t.Fatalf("len(Candidates) = %d, want 3: %+v", len(cands), cands)
		}
		if cands[0].Model != "gpt-4.1" || cands[0].CredentialKey != "llm.api_key" {
			t.Fatalf("unexpected candidate #1: %+v", cands[0])
		}
		if cands[1].Model != "gpt-4o-mini" || cands[1].CredentialKey != "llm.fallback.2" {
			t.Fatalf("unexpected candidate #2: %+v", cands[1])
		}
		if !cands[2].IsCodex() || cands[2].Model != "gpt-5.4-mini" || cands[2].ReasoningEffort != "high" {
			t.Fatalf("unexpected candidate #3: %+v", cands[2])
		}
	})
}
