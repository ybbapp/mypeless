package agentcli

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
		"agy":      {"tool", "--output-format", "stream-json", "a b", "--dangerously-skip-permissions", "--mode", "auto", "-p", prompt},
		"codex":    {"tool", "exec", "--json", "--skip-git-repo-check", "--sandbox", "workspace-write", "a b", prompt},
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
	runner.cmdFactory = exec.CommandContext
	runner.HistoryPath = filepath.Join(dir, "history.json")
	runner.timeout = 4 * time.Second
	return runner, domain.AgentCLIConfig{Provider: "custom", Command: path, FallbackEnabled: new(false)}, LaunchRequest{WorkDir: dir, Prompt: prompt}
}

func TestRunFallback(t *testing.T) {
	for _, test := range []struct {
		name, script string
		retry        bool
	}{
		{"start", "", true}, {"exit", "exit 1", true}, {"changed", "echo edit > polish.md; exit 1", false}, {"other", "echo edit > other.txt; exit 1", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			manager := fake(fstest.MapFS{"bin/codex": {Mode: 0755}, "bin/pi": {Mode: 0755}})
			runner := NewRunner(&manager)
			dir := t.TempDir()
			runner.HistoryPath = filepath.Join(dir, "history.json")
			runner.cmdFactory = func(ctx context.Context, path string, args ...string) *exec.Cmd {
				if path == "/bin/pi" {
					return exec.CommandContext(ctx, "/bin/sh", "-c", "echo done")
				}
				if test.script == "" {
					return exec.CommandContext(ctx, filepath.Join(dir, "missing"))
				}
				return exec.CommandContext(ctx, "/bin/sh", "-c", test.script)
			}
			done := make(chan RunState, 1)
			if started, copyPrompt := runner.Start(t.Context(), domain.AgentCLIConfig{}, LaunchRequest{WorkDir: dir}, "manual", func(state RunState) { done <- state }); !started || copyPrompt {
				t.Fatal(started, copyPrompt)
			}
			final := nextState(t, done)
			if test.retry {
				if !slices.ContainsFunc(final.Logs, func(entry LogEntry) bool { return entry.Kind == LogKindFallback && entry.Text == "codex → pi" }) {
					t.Fatal(final.Logs)
				}
				if final.Status != "succeeded" || !slices.Equal(final.TriedAgents, []string{"codex", "pi"}) || final.FallbackNote != "codex → pi" || final.AgentProvider != "pi" {
					t.Fatal(final)
				}
			} else if final.Status != "failed" || len(final.TriedAgents) != 1 || final.FallbackNote != "" {
				t.Fatal(final)
			}
			if history := runner.History(); len(history) != 1 || history[0].FallbackNote != final.FallbackNote || !slices.Equal(history[0].TriedAgents, final.TriedAgents) {
				t.Fatal(history)
			}
		})
	}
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

func TestFallbackExhausted(t *testing.T) {
	manager := fake(fstest.MapFS{"bin/pi": {Mode: 0755}, "bin/codex": {Mode: 0755}})
	runner := NewRunner(&manager)
	req := LaunchRequest{WorkDir: t.TempDir()}
	runner.HistoryPath = filepath.Join(req.WorkDir, "history.json")
	runner.cmdFactory = func(ctx context.Context, path string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, filepath.Join(req.WorkDir, "missing"))
	}
	cfg := domain.AgentCLIConfig{Provider: "agy"}
	if started, copyPrompt := runner.Start(t.Context(), cfg, req, "manual", nil); started || !copyPrompt || len(runner.State().TriedAgents) != 2 {
		t.Fatal(runner.State())
	}
	runner.cmdFactory = func(ctx context.Context, path string, args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "/bin/sh", "-c", "exit 1")
	}
	done := make(chan RunState, 1)
	if started, _ := runner.Start(t.Context(), cfg, req, "manual", func(final RunState) { done <- final }); !started {
		t.Fatal("not started")
	}
	if final := nextState(t, done); !final.FallbackCopy || final.Status != "failed" || final.ErrorKind != ErrorFallbackExhausted || final.FallbackNote != "agy → codex → pi" || len(final.TriedAgents) != 2 {
		t.Fatal(final)
	}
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
		if state.Status != "succeeded" || state.Trigger != "manual" || !slices.Equal(progress, []string{"first", "second"}) || !slices.Equal(state.LogLines[2:], progress) || state.WordsChanged != 1 || !slices.Equal(state.ChangedFiles, []string{"vocabulary.md"}) || state.Summary != "vocabulary.md" {
			t.Fatal(state, progress)
		}
		if state.Logs[0].Kind != LogKindSystem || state.Logs[1].Kind != LogKindCommand || state.Logs[2].Kind != LogKindOutput || state.Logs[3].Kind != LogKindError || state.CommandLine != "$ agent <prompt>" || state.WorkDir != req.WorkDir {
			t.Fatal(state)
		}
		state.LogLines[2] = "mutated"
		state.Logs[2].Text = "mutated"
		if runner.State().LogLines[2] != "first" || runner.State().Logs[2].Text != "first" {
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
		if state := nextState(t, done); state.Status != "cancelled" || (state.ErrorKind == ErrorTimeout) != timeout || runner.History()[0].Status != "cancelled" {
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
	if started, fallback := runner.Start(t.Context(), cfg, req, "manual", nil); started || !fallback || runner.State().ErrorKind != ErrorNotInstalled || runner.State().Status != "idle" || len(runner.History()) != 0 {
		t.Fatal(started, fallback)
	}
}

func TestConsoleCommandAndControlCharacters(t *testing.T) {
	if cleanConsoleText("^D\b\b{\"type\":\"turn.started\"}") != `{"type":"turn.started"}` {
		t.Fatal("PTY prefix retained")
	}
	secret := strings.Repeat("秘密", 1000)
	title := commandTitle([]string{"/bin/codex", "exec", "--json", "--skip-git-repo-check", "--key", "private", secret}, secret)
	if title != "$ codex exec --json --skip-git-repo-check … <prompt>" {
		t.Fatal(title)
	}
	if shouldUsePTY("custom", []string{"tool", "--output-format=json"}) || shouldUsePTY("pi", []string{"tool", "--json"}) {
		t.Fatal("structured stream through PTY")
	}
	var state RunState
	state.appendLog(LogKindOutput, "\x1b[32mhellx\bo\x1b[0m\r")
	if state.LogLines[0] != "hello" {
		t.Fatal(state)
	}
}

func TestPTYCommandSelection(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS script")
	}
	if _, err := os.Stat("/usr/bin/script"); err != nil {
		t.Skip(err)
	}
	for _, provider := range []string{"pi", "opencode", "gemini", "custom"} {
		runner := NewManager().Runner()
		args := []string{"/fake/agent", "-p", prompt}
		var output commandOutput
		cmd := runner.command(t.Context(), provider, args, &output)
		if cmd.Path != "/usr/bin/script" || !slices.Equal(cmd.Args[1:3], []string{"-q", "/dev/null"}) || !slices.Equal(cmd.Args[len(cmd.Args)-len(args):], args) {
			t.Fatal(cmd.Args)
		}
		output.writer.Close()
		output.reader.Close()
		runner.cmdFactory = exec.CommandContext
		if got := runner.command(t.Context(), provider, args, &commandOutput{}); !slices.Equal(got.Args, args) {
			t.Fatal(got.Args)
		}
	}
}

func TestFailedBoundedLogs(t *testing.T) {
	runner, cfg, req := scriptRunner(t, strings.Repeat("echo line\n", 320)+"echo "+strings.Repeat("字", 600)+"\nexit 2")
	done := make(chan RunState, 1)
	runner.Start(context.Background(), cfg, req, "manual", func(state RunState) { done <- state })
	if state := nextState(t, done); state.Status != "failed" || len(state.LogLines) != 300 || len(state.Logs) != 300 || state.Summary != strings.Repeat("字", 500) {
		t.Fatal(state)
	}
}

func TestAgyConsoleJoinsStreamChunks(t *testing.T) {
	out := &commandOutput{runner: &Runner{}, usage: newUsageTracker("agy", "")}
	writer := &lineWriter{output: out}
	defer func() {
		out.runner.mu.Lock()
		defer out.runner.mu.Unlock()
		if out.pending != nil {
			out.pending.Stop()
		}
	}()
	for _, part := range []string{"已在本机", "只读复盘", " ", "2026-12-15 22:5", "7", "\\n", "下一行"} {
		writer.Write([]byte(`{"event":"step_update","step_update":{"step_index":4,"step_type":"agent_response","text_delta":"` + part + `"}}` + "\n"))
	}
	writer.Write([]byte(`{"event":"step_update","step_update":{"step_index":5,"step_type":"agent_response","text_delta":"新步骤"}}` + "\n"))
	state := &out.runner.state
	if !slices.Equal(state.LogLines, []string{"已在本机只读复盘 2026-12-15 22:57\n下一行", "新步骤"}) || state.Logs[0].Text != state.LogLines[0] {
		t.Fatalf("console rows: %q", state.LogLines)
	}
}

func TestSingleQueuedRequest(t *testing.T) {
	runner, cfg, req := scriptRunner(t, "while [ ! -f ready ]; do sleep 0.02; done")
	done := make(chan RunState, 3)
	submit := func(source string) error {
		req.Source = source
		return runner.Submit(t.Context(), cfg, req, "manual", func(s RunState) { done <- s })
	}
	if err := submit(SourceMaintenance); err != nil {
		t.Fatal(err)
	}
	defer runner.Cancel()
	if err := submit(SourceMaintenance); err != ErrDuplicate {
		t.Fatal(err)
	}
	if err := submit(SourceDiagnosis); err != nil {
		t.Fatal(err)
	}
	if err := submit(SourceDiagnosis); err != ErrDuplicate {
		t.Fatal(err)
	}
	if err := submit(SourceTest); err != ErrQueueFull {
		t.Fatal(err)
	}
	state := runner.State()
	if state.QueuedRequest == nil || state.QueuedRequest.Source != SourceDiagnosis {
		t.Fatal(state)
	}
	state.QueuedRequest.Source = "changed"
	if runner.State().QueuedRequest.Source != SourceDiagnosis {
		t.Fatal("shared queue state")
	}
	if !runner.CancelQueued() || runner.CancelQueued() || runner.State().QueuedRequest != nil {
		t.Fatal("cancel queue")
	}
	if err := submit(SourceTest); err != nil {
		t.Fatal(err)
	}
	if err := runner.RevertLastRun(); err != ErrBusy {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(req.WorkDir, "ready"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{SourceMaintenance, SourceTest} {
		state := nextState(t, done)
		if state.Source != source || state.Status != "succeeded" {
			t.Fatal(state)
		}
	}
	if len(runner.History()) != 2 || runner.State().QueuedRequest != nil {
		t.Fatal(runner.State())
	}
}

func TestFloatingLines(t *testing.T) {
	var s RunState
	s.appendLog(LogKindOutput, "早期进度")
	s.appendLog(LogKindCommand, "do something")
	s.appendLog(LogKindOutput, "检查反馈\n查阅记录")
	s.appendLog(LogKindTool, "更新 /Users/person/.mypeless/vocabulary.md")
	s.appendLog(LogKindOutput, "/tmp/file")
	s.appendLog(LogKindOutput, "run --secret token")
	s.appendLog(LogKindError, "exit 1")
	s.appendLog(LogKindTool, "Bash: echo secret")
	s.appendLog(LogKindThinking, "检查改动")
	s.appendLog(LogKindOutput, "检查改动")
	if got := s.FloatingLines(); !slices.Equal(got, []string{"检查反馈", "查阅记录", "更新 vocabulary.md", "检查改动"}) {
		t.Fatal(got)
	}
}

func TestFailureKinds(t *testing.T) {
	for _, line := range []string{"HTTP 429", "Unauthorized", "rate_limit_error", "invalid API key", "额度不足"} {
		s := RunState{Logs: []LogEntry{{Kind: LogKindError, Text: line}}}
		if s.failureKind(nil) != ErrorAuthRateLimit || s.failureKind(context.DeadlineExceeded) != ErrorTimeout {
			t.Fatal(line)
		}
	}
	runner, cfg, req := scriptRunner(t, "echo 'HTTP 401' >&2; exit 1")
	done := make(chan RunState, 1)
	if err := runner.Submit(t.Context(), cfg, req, "manual", func(s RunState) { done <- s }); err != nil {
		t.Fatal(err)
	}
	if s := nextState(t, done); s.ErrorKind != ErrorAuthRateLimit {
		t.Fatal(s)
	}
}

func TestRevertMaintenance(t *testing.T) {
	for _, reopen := range []bool{false, true} {
		runner, cfg, req := scriptRunner(t, "echo after > vocabulary.md\necho new > new.md\nrm scenes/old.md\necho '{}' > vocab-feedback.json")
		runner.manager.home = req.WorkDir
		req.WorkDir = filepath.Join(req.WorkDir, ".mypeless")
		req.Source = SourceMaintenance
		if err := os.MkdirAll(filepath.Join(req.WorkDir, "scenes"), 0700); err != nil {
			t.Fatal(err)
		}
		write := func(path, data string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(req.WorkDir, path), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		check := func(path, want string) {
			t.Helper()
			data, err := os.ReadFile(filepath.Join(req.WorkDir, path))
			if err != nil || string(data) != want {
				t.Fatal(path, string(data), err)
			}
		}
		write("vocabulary.md", "before")
		write("scenes/old.md", "scene")
		write(feedbackPath, "[]")
		done := make(chan RunState, 1)
		if err := runner.Submit(t.Context(), cfg, req, "manual", func(s RunState) { done <- s }); err != nil {
			t.Fatal(err)
		}
		if s := nextState(t, done); !s.CanRevert || s.Status != "succeeded" {
			t.Fatal(s)
		}
		if reopen {
			runner = NewRunner(runner.manager)
		}
		write("unrelated.md", "user edit")
		write("vocabulary.md", "later edit")
		if runner.RevertLastRun() == nil {
			t.Fatal("overwrote later edit")
		}
		check("new.md", "new\n")
		check("vocabulary.md", "later edit")
		write("vocabulary.md", "after\n")
		runner.Reload = func() error { return os.ErrInvalid }
		if runner.RevertLastRun() == nil {
			t.Fatal("ignored reload failure")
		}
		check("new.md", "new\n")
		check("vocabulary.md", "after\n")
		check(feedbackPath, "{}\n")
		calls := 0
		runner.Reload = func() error {
			calls++
			check("vocabulary.md", "before")
			check("scenes/old.md", "scene")
			check(feedbackPath, "[]")
			return nil
		}
		if err := runner.RevertLastRun(); err != nil {
			t.Fatal(err)
		}
		check("unrelated.md", "user edit")
		if _, err := os.Stat(filepath.Join(req.WorkDir, "new.md")); !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if calls != 1 || runner.State().CanRevert || runner.RevertLastRun() != ErrNoBackup {
			t.Fatal("replayed backup")
		}
	}
}
