package agentcli

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ybbapp/mypeless/internal/domain"
)

const prompt = "中文 'hi' \"test\"\n`date` $(pwd); &"

func fake(files fstest.MapFS) Manager {
	return Manager{
		home: "/home",
		statFn: func(path string) (os.FileInfo, error) {
			return fs.Stat(files, strings.TrimPrefix(path, "/"))
		},
		lookPath:   func(name string) (string, error) { return "/bin/" + name, nil },
		execRunner: func(context.Context, string, ...string) error { panic("unexpected execution") },
	}
}

func TestCommands(t *testing.T) {
	if got := SplitArgs(`a\ b '' --opt="x y" 'c\d' "a\"b"`); !slices.Equal(got, []string{"a b", "", "--opt=x y", `c\d`, `a"b`}) {
		t.Fatal(got)
	}
	for provider, flag := range map[string]string{"agy": "-i", "codex": "", "claude": "", "pi": "", "opencode": "--prompt", "gemini": "-i", "custom": ""} {
		t.Run(provider, func(t *testing.T) {
			manager := fake(fstest.MapFS{"bin/tool": {Mode: 0755}})
			cfg := domain.AgentCLIConfig{Provider: provider, Command: "tool", ExtraArgs: `--model 'a b'`}
			det := manager.Detect(cfg)
			want := []string{"/bin/tool", "--model", "a b"}
			if got, ok := BuildCommand(cfg, det, ""); !ok || !slices.Equal(got, want) {
				t.Fatal(got)
			}
			if flag != "" {
				want = append(want, flag)
			}
			if got, ok := BuildCommand(cfg, det, prompt); !ok || !slices.Equal(got, append(want, prompt)) {
				t.Fatal(got)
			}
			if provider == "custom" {
				cfg.ExtraArgs = `--input="{prompt}" {prompt}`
				if got, ok := BuildCommand(cfg, det, prompt); !ok || !slices.Equal(got, []string{"/bin/tool", "--input=" + prompt, prompt}) {
					t.Fatal(got)
				}
			}
		})
	}
}

func TestMissingAndRemoved(t *testing.T) {
	files := fstest.MapFS{"bin/pi": {Mode: 0644}}
	manager := fake(files)
	cfg := domain.AgentCLIConfig{}
	checkMissing := func(explicit bool) {
		t.Helper()
		if det := manager.Detect(cfg); det.Active != nil || det.MissingConfigured != explicit {
			t.Fatal(det)
		}
		if got := manager.Launch(context.Background(), cfg, LaunchRequest{}); got != (LaunchResult{FallbackCopy: true, Reason: "not_installed"}) {
			t.Fatal(got)
		}
	}
	checkMissing(false)
	files["home/.local/bin/pi"] = &fstest.MapFile{Mode: 0700}
	files["opt/homebrew/bin/agy"] = &fstest.MapFile{Mode: 0755}
	cfg.Provider = "auto"
	if manager.Detect(cfg).Active.Provider != "agy" {
		t.Fatal("priority")
	}
	delete(files, "opt/homebrew/bin/agy")
	if manager.Detect(cfg).Active.Provider != "pi" {
		t.Fatal("no auto switch")
	}
	cfg.Provider = "pi"
	files["bin/codex"] = &fstest.MapFile{Mode: 0755}
	delete(files, "home/.local/bin/pi")
	cfg.FallbackEnabled = new(false)
	checkMissing(true)
	cfg.Provider = "custom"
	checkMissing(true)
}

func TestPriorityAndFallback(t *testing.T) {
	manager := fake(fstest.MapFS{"bin/pi": {Mode: 0755}, "bin/agy": {Mode: 0755}, "bin/tool": {Mode: 0755}})
	cfg := domain.AgentCLIConfig{PriorityOrder: []string{"pi", "", "pi", "unknown", "custom"}}
	det := manager.Detect(cfg)
	if len(det.Available) != 2 || len(det.NotInstalled) != 4 || det.Active.Provider != "pi" || !slices.Equal(det.Candidates, det.Available) || det.Candidates[1].Provider != "agy" {
		t.Fatal(det)
	}
	for _, missing := range det.NotInstalled {
		if missing.Installed || slices.ContainsFunc(det.Available, func(agent DetectedAgent) bool { return agent.Provider == missing.Provider }) {
			t.Fatal(det)
		}
	}
	for _, provider := range []string{"codex", "custom"} {
		cfg.Provider, cfg.ExtraArgs = provider, "--private"
		det = manager.Detect(cfg)
		if !det.MissingConfigured || !det.FallbackUsed || det.Active.Provider != "pi" {
			t.Fatal(det)
		}
		for _, build := range []func(domain.AgentCLIConfig, Detection, string) ([]string, bool){BuildCommand, BuildHeadlessCommand} {
			if args, ok := build(cfg, det, prompt); !ok || slices.Contains(args, "--private") {
				t.Fatal(args)
			}
		}
	}
	cfg.Command = "tool"
	if det = manager.Detect(cfg); det.Active.Provider != "custom" || len(det.Candidates) != 3 || det.Candidates[1].Path != "/bin/pi" {
		t.Fatal(det)
	}
}

func TestHerdrFallback(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	manager := fake(fstest.MapFS{"bin/pi": {Mode: 0755}, "Applications/Ghostty.app": {Mode: fs.ModeDir}})
	manager.execRunner = func(context.Context, string, ...string) error { return nil }
	cfg := domain.AgentCLIConfig{LaunchMode: "herdr"}
	if result := manager.Launch(t.Context(), cfg, LaunchRequest{}); !result.FallbackUsed || !result.Launched || result.Terminal != "ghostty" {
		t.Fatal(result)
	}
	cfg.FallbackEnabled = new(false)
	if result := manager.Launch(t.Context(), cfg, LaunchRequest{}); !result.FallbackCopy {
		t.Fatal(result)
	}
}

func TestNoTerminal(t *testing.T) {
	manager := fake(fstest.MapFS{"bin/pi": {Mode: 0755}})
	got := manager.Launch(context.Background(), domain.AgentCLIConfig{LaunchMode: "terminal"}, LaunchRequest{})
	if got != (LaunchResult{FallbackCopy: true, Reason: "no_terminal"}) {
		t.Fatal(got)
	}
}

func TestHerdrWithoutOptionalFields(t *testing.T) {
	manager := fake(fstest.MapFS{"bin/herdr-app": {Mode: 0755}})
	var got []string
	manager.execRunner = func(ctx context.Context, path string, args ...string) error {
		got = args
		return nil
	}
	var previous string
	for range 2 {
		if err := manager.open(context.Background(), "herdr", []string{"/bin/pi"}, LaunchRequest{}); err != nil {
			t.Fatal(err)
		}
		var payload map[string]any
		if len(got) != 3 || got[0] != "do" || got[1] != "tab.new" || json.Unmarshal([]byte(got[2]), &payload) != nil {
			t.Fatal(got)
		}
		name, _ := payload["name"].(string)
		if !strings.HasPrefix(name, "Mypeless · ") || name == previous || payload["folder"] != nil || payload["focus"] != true {
			t.Fatal(payload)
		}
		previous = name
	}
}

func TestTerminals(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	files := fstest.MapFS{"bin/pi": {Mode: 0755}, "bin/herdr-app": {Mode: 0755}, "Applications/Ghostty.app": {Mode: fs.ModeDir}, "Applications/iTerm.app": {Mode: fs.ModeDir}}
	files["System/Applications/Utilities/Terminal.app"] = &fstest.MapFile{Mode: fs.ModeDir}
	manager := fake(files)
	req := LaunchRequest{Title: "任务", WorkDir: "/tmp/a'b", Prompt: prompt}
	for _, terminal := range []string{"herdr", "ghostty", "iterm", "terminal"} {
		t.Run(terminal, func(t *testing.T) {
			called := false
			manager.execRunner = func(ctx context.Context, path string, args ...string) error {
				if path == "/bin/herdr-app" && slices.Equal(args, []string{"ls"}) {
					if terminal == "herdr" {
						return nil
					}
					return os.ErrNotExist
				}
				called = true
				if terminal == "herdr" {
					var tab struct{ Name string }
					if len(args) != 3 || json.Unmarshal([]byte(args[2]), &tab) != nil || !strings.HasPrefix(tab.Name, req.Title+" · ") {
						t.Fatal(args)
					}
					encoded, _ := json.Marshal(map[string]any{"argv": []string{"/bin/pi", prompt}, "focus": true, "name": tab.Name, "folder": req.WorkDir})
					if path != "/bin/herdr-app" || !slices.Equal(args, []string{"do", "tab.new", string(encoded)}) {
						t.Fatal(path, args)
					}
					return nil
				}
				file := args[len(args)-1]
				want := []string{"-a", apps[terminal], file}
				if terminal == "ghostty" {
					want = []string{"-na", apps[terminal], "--args", "-e", file}
				}
				if path != "/usr/bin/open" || !slices.Equal(args, want) {
					t.Fatal(path, args)
				}
				if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0700 {
					t.Fatal(info, err)
				}
				data, err := os.ReadFile(file)
				if err != nil || string(data) != "#!/bin/sh\n/bin/rm -f \"$0\"\ncd -- '/tmp/a'\\''b' || exit 1\nexec '/bin/pi' '中文 '\\''hi'\\'' \"test\"\n`date` $(pwd); &'\n" {
					t.Fatal(string(data), err)
				}
				return nil
			}
			mode := "terminal"
			if terminal == "herdr" {
				mode = "herdr"
			}
			got := manager.Launch(context.Background(), domain.AgentCLIConfig{LaunchMode: mode, Terminal: "auto"}, req)
			if !called || !got.Launched || got.Terminal != terminal || got.FallbackCopy {
				t.Fatal(got)
			}
		})
		delete(files, strings.TrimPrefix(apps[terminal], "/"))
	}
}
