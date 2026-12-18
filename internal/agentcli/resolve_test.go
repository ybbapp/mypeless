package agentcli

import (
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestResolveAgentSilentFallback(t *testing.T) {
	installed := []string{"claude", "pi"}
	kept := ResolveAgent(domain.AgentCLIConfig{Provider: "claude"}, "codex", installed)
	if kept.Provider != "claude" {
		t.Fatal(kept.Provider)
	}
	auto := ResolveAgent(domain.AgentCLIConfig{Provider: "auto"}, "codex", installed)
	if auto.Provider != "auto" {
		t.Fatal(auto.Provider)
	}
	unset := ResolveAgent(domain.AgentCLIConfig{}, "pi", installed)
	if unset.Provider != "pi" {
		t.Fatal(unset.Provider)
	}
	missing := ResolveAgent(domain.AgentCLIConfig{Provider: "codex", LaunchMode: "app"}, "agy", installed)
	if missing.Provider != "claude" || missing.LaunchMode != "app" {
		t.Fatal(missing)
	}
	prefer := ResolveAgent(domain.AgentCLIConfig{Provider: "codex"}, "pi", installed)
	if prefer.Provider != "pi" {
		t.Fatal(prefer.Provider)
	}
	custom := ResolveAgent(domain.AgentCLIConfig{Provider: "custom", Command: "/bin/tool"}, "pi", installed)
	if custom.Provider != "custom" || custom.Command != "/bin/tool" {
		t.Fatal(custom)
	}
	if ResolveAgent(domain.AgentCLIConfig{Provider: "codex"}, "pi", nil).Provider != "codex" {
		t.Fatal("empty install list must not invent an agent")
	}
}

func TestFindBinaryMissing(t *testing.T) {
	if got := FindBinary("definitely-nonexistent-mypeless-test-bin-xyz"); got != "" {
		t.Fatalf("expected empty path for nonexistent binary, got %q", got)
	}
	if got := FindBinary(""); got != "" {
		t.Fatalf("expected empty path for empty name, got %q", got)
	}
}
