package agentcli

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/pricing"
)

func TestBuildHeadlessCommand(t *testing.T) {
	for provider, want := range map[string][]string{
		"agy":      {"tool", "--output-format", "stream-json", "a b", "--mode", "auto", "-p", prompt},
		"codex":    {"tool", "exec", "--no-daemon", "--json", "a b", prompt},
		"claude":   {"tool", "--output-format", "stream-json", "--verbose", "a b", "-p", prompt, "--permission-mode", "acceptEdits"},
		"pi":       {"tool", "a b", "-p", prompt},
		"opencode": {"tool", "run", "a b", prompt},
		"gemini":   {"tool", "a b", "-p", prompt},
		"custom":   {"tool", "a b", prompt},
	} {
		det := Detection{Active: &DetectedAgent{Provider: provider, Path: "tool"}}
		cfg := domain.AgentCLIConfig{Provider: provider, ExtraArgs: `'a b'`}
		if got, ok := BuildHeadlessCommand(cfg, det, prompt); !ok || !slices.Equal(got, want) {
			t.Fatal(provider, got)
		}
		if provider == "custom" {
			cfg.ExtraArgs = `--input={prompt} '{prompt}'`
			if got, ok := BuildHeadlessCommand(cfg, det, prompt); !ok || !slices.Equal(got, []string{"tool", "--input=" + prompt, prompt}) {
				t.Fatal(got)
			}
		}
	}
}

func scriptRunner(t *testing.T, script string) (*Runner, domain.AgentCLIConfig, LaunchRequest) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "agent")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -e\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	runner := NewManager().Runner()
	runner.HistoryPath = filepath.Join(dir, "history.json")
	runner.timeout = 4 * time.Second
	return runner, domain.AgentCLIConfig{Provider: "custom", Command: path}, LaunchRequest{WorkDir: dir, Prompt: prompt}
}

func nextState(t *testing.T, updates <-chan RunState) RunState {
	t.Helper()
	select {
	case state, ok := <-updates:
		if !ok {
			t.Fatal("subscription closed")
		}
		return state
	case <-time.After(6 * time.Second):
		t.Fatal("no state update")
	}
	return RunState{}
}

func TestPricingUnavailableDoesNotFailRun(t *testing.T) {
	server := httptest.NewServer(nil)
	server.Close()
	runner, cfg, req := scriptRunner(t, `echo '{"type":"session","session":{"model":"unknown"}}'
echo '{"type":"turn.completed","usage":{"input_tokens":42}}'`)
	runner.catalog = pricing.NewCatalog(filepath.Join(req.WorkDir, "prices.json"), server.Client())
	cfg.PricingSourceURL = server.URL
	done := make(chan RunState, 1)
	if started, _ := runner.Start(t.Context(), cfg, req, "manual", func(state RunState) { done <- state }); !started {
		t.Fatal("not started")
	}
	final := nextState(t, done)
	if final.Status != "succeeded" || final.Cost != nil || final.Usage == nil || final.Usage.Model != "unknown" || final.Usage.InputTokens != 42 {
		t.Fatal(final)
	}
}

func TestDefaultLaunchStreams(t *testing.T) {
	runner, cfg, req := scriptRunner(t, `printf '\033[32mfirst\033[0m\n'
sleep 0.15
echo second >&2
echo '- new' >> vocabulary.md
echo other > ignored.txt`)
	if err := os.WriteFile(filepath.Join(req.WorkDir, "vocabulary.md"), []byte("- old\n"), 0600); err != nil {
		t.Fatal(err)
	}
	updates := runner.Subscribe(t.Context())
	if result := runner.manager.Launch(t.Context(), cfg, req); !result.Launched || result.Terminal != "" {
		t.Fatal(result)
	}
	var progress []string
	for {
		state := nextState(t, updates)
		if state.Status == "running" && state.LastLine != "" {
			progress = append(progress, state.LastLine)
		}
		if state.FinishedAt.IsZero() {
			continue
		}
		if state.Status != "succeeded" || state.Trigger != "manual" || !slices.Equal(progress, []string{"first", "second"}) || !slices.Equal(state.LogLines, progress) || state.WordsChanged != 1 || !slices.Equal(state.ChangedFiles, []string{"vocabulary.md"}) || state.Summary != "vocabulary.md" {
			t.Fatal(state, progress)
		}
		state.LogLines[0] = "mutated"
		if runner.State().LogLines[0] != "first" {
			t.Fatal("shared logs")
		}
		break
	}
}

func TestCancelAndTimeout(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		runner, cfg, req := scriptRunner(t, `trap 'echo stopped > stopped; exit 0' TERM
echo ready
while :; do sleep 0.05 || :; done`)
		if timeout {
			runner.timeout = 1500 * time.Millisecond
		}
		updates := runner.Subscribe(t.Context())
		done := make(chan RunState, 1)
		if started, fallback := runner.Start(t.Context(), cfg, req, "manual", func(state RunState) { done <- state }); !started || fallback {
			t.Fatal(started, fallback)
		}
		for nextState(t, updates).LastLine != "ready" {
		}
		if started, fallback := runner.Start(t.Context(), cfg, req, "manual", nil); started || fallback {
			t.Fatal("reentry")
		}
		if !timeout {
			runner.Cancel()
		}
		if state := nextState(t, done); state.Status != "cancelled" || runner.History()[0].Status != "cancelled" {
			t.Fatal(state)
		}
		if _, err := os.Stat(filepath.Join(req.WorkDir, "stopped")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCancelUnresponsiveCLI(t *testing.T) {
	runner, cfg, req := scriptRunner(t, `trap '' TERM
echo ready
echo waiting
exec sleep 20`)
	updates := runner.Subscribe(t.Context())
	done := make(chan RunState, 1)
	if started, _ := runner.Start(t.Context(), cfg, req, "manual", func(state RunState) { done <- state }); !started {
		t.Fatal("not started")
	}
	for nextState(t, updates).LastLine != "waiting" {
	}
	runner.Cancel()
	if state := nextState(t, done); state.Status != "cancelled" || state.FinishedAt.Sub(state.StartedAt) < time.Second {
		t.Fatal(state)
	}
}

func TestMissingRunner(t *testing.T) {
	manager := fake(fstest.MapFS{})
	runner := NewRunner(&manager)
	if started, fallback := runner.Start(t.Context(), domain.AgentCLIConfig{}, LaunchRequest{}, "manual", nil); started || !fallback {
		t.Fatal(started, fallback)
	}
	runner, cfg, req := scriptRunner(t, "exit 0")
	if runner.manager.detectAgents(cfg).Active == nil {
		t.Fatal("not detected")
	}
	if err := os.Remove(cfg.Command); err != nil {
		t.Fatal(err)
	}
	if started, fallback := runner.Start(t.Context(), cfg, req, "manual", nil); started || !fallback || runner.State().Status != "idle" || len(runner.History()) != 0 {
		t.Fatal(started, fallback)
	}
}

func TestFailedBoundedLogs(t *testing.T) {
	runner, cfg, req := scriptRunner(t, strings.Repeat("echo line\n", 60)+"echo "+strings.Repeat("字", 200)+"\nexit 2")
	done := make(chan RunState, 1)
	runner.Start(context.Background(), cfg, req, "manual", func(state RunState) { done <- state })
	if state := nextState(t, done); state.Status != "failed" || len(state.LogLines) != 40 || state.Summary != strings.Repeat("字", 160) {
		t.Fatal(state)
	}
}
