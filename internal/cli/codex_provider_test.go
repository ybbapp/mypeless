package cli

import (
	"path/filepath"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestCodexLLMProviderAcceptedWithoutBaseURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "codex.db")
	opts := options(path)
	s := domain.DefaultSettings()
	s.AutoPolish = true
	s.OnboardingComplete = true
	newStore(t, path, s)

	res := runCLI(t, opts, 0, "config", "set", "--json", "llm.provider=codex")
	mustContain(t, res, "codex")
	got := readStore(t, path)
	if !got.LLM.IsCodex() || got.LLM.BaseURL != "" {
		t.Fatalf("unexpected stored LLM config: %+v", got.LLM)
	}
	if kind := llmEndpoint(got.LLM); kind != "loopback" {
		t.Fatalf("llmEndpoint(codex) = %q, want loopback", kind)
	}
}
