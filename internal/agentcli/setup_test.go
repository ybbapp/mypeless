package agentcli

import (
	"context"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestSetupLaunch(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "PRIVATE")
	for provider, flag := range map[string]string{"agy": "'-i' ", "gemini": "'-i' ", "claude": "", "pi": "", "codex": "", "opencode": "'--prompt' "} {
		t.Run(provider, func(t *testing.T) {
			manager := fake(fstest.MapFS{"bin/" + provider: {Mode: 0755}, "System/Applications/Utilities/Terminal.app/a": {}})
			manager.execRunner = func(ctx context.Context, path string, args ...string) error {
				if path != "/usr/bin/open" {
					t.Fatal(path)
				}
				file := args[len(args)-1]
				defer os.Remove(file)
				data, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				script := string(data)
				for _, bad := range []string{"PRIVATE", "skip-permissions", "acceptEdits", "--sandbox", "'exec'", "'-p'"} {
					if strings.Contains(script, bad) {
						t.Fatal(script)
					}
				}
				for _, part := range []string{"/usr/bin/env -i HOME='/home'", "mktemp -d", `cd "$work" || exit 1`, "'/bin/" + provider + "' " + flag + "'guide'"} {
					if !strings.Contains(script, part) {
						t.Fatal(script)
					}
				}
				return nil
			}
			cfg := domain.AgentCLIConfig{Provider: provider, Command: "PRIVATE", ExtraArgs: "--dangerously-skip-permissions --permission-mode acceptEdits", LaunchMode: "runner"}
			req := LaunchRequest{Source: SourceSetup, WorkDir: "/PRIVATE", Prompt: "guide"}
			got := manager.Launch(t.Context(), cfg, req)
			if !got.Launched || got.AgentProvider != provider || got.FallbackUsed {
				t.Fatal(got)
			}
			if started, copy := new(Runner).Start(t.Context(), cfg, req, "manual", nil); started || !copy {
				t.Fatal("headless setup")
			}
		})
	}
}

func TestSetupMissing(t *testing.T) {
	manager := fake(fstest.MapFS{"bin/codex": {Mode: 0755}})
	for _, provider := range []string{"custom", "auto", "claude", "codex"} {
		result := manager.Launch(t.Context(), domain.AgentCLIConfig{Provider: provider, Command: "codex"}, LaunchRequest{Source: SourceSetup, Prompt: "guide"})
		if result.Launched || !result.FallbackCopy || (provider == "codex") != (result.Reason == "no_terminal") {
			t.Fatal(result)
		}
	}
}

func TestSetupPrompt(t *testing.T) {
	sid := strings.Repeat("a", 32) + "." + strings.Repeat("b", 32)
	binary := ShellQuote("/Applications/Mac's App/Mypeless")
	t.Setenv("PRIVATE_KEY", "PRIVATE")
	for _, lang := range []domain.Language{"zh", "en"} {
		p := SetupPrompt(lang, binary, sid)
		if strings.Contains(p, "PRIVATE") || strings.Count(p, binary) != 6 || strings.Count(p, sid) != 5 || strings.Contains(p, "%!") {
			t.Fatal(p)
		}
		for _, action := range []string{"inventory", "doctor", "plan", "submit", "status"} {
			if !strings.Contains(p, " setup "+action+" "+sid) {
				t.Fatal(p)
			}
		}
		if SetupPrompt(lang, binary+"; echo PRIVATE", sid) != "" || SetupPrompt(lang, binary, sid+"$()") != "" {
			t.Fatal("unsafe template")
		}
	}
}
