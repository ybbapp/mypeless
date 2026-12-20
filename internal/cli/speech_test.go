//go:build darwin || linux || freebsd

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/audio"
	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/llm"
	"github.com/ybbapp/mypeless/internal/pipeline"
	"github.com/ybbapp/mypeless/internal/profile"
)

type speechFake struct {
	domain.NativeBridge
	domain.STTRegistry
	domain.LLMClient
	domain.Vocabulary
	domain.AudioRecorder
	clip     domain.AudioBuffer
	fail     bool
	calls    chan domain.LLMConfig
	requests chan domain.PolishRequest
	learned  chan [2]string
}

func (f *speechFake) Permissions(context.Context) (domain.PermissionStatus, error) {
	return domain.PermissionStatus{}, nil
}
func (f *speechFake) ActiveApp(context.Context) (domain.ActiveAppContext, error) {
	return domain.ActiveAppContext{AppName: "Terminal", BundleID: "com.apple.Terminal"}, nil
}

func (f *speechFake) Start(context.Context, domain.RecordingOptions) error { return nil }
func (f *speechFake) Stop(context.Context) (domain.AudioBuffer, error)     { return f.clip, nil }
func (f *speechFake) Engine(domain.STTProvider) (domain.STTEngine, error) {
	return speechEngine{f: f}, nil
}

type speechEngine struct {
	domain.STTEngine
	f *speechFake
}

func (e speechEngine) Transcribe(_ context.Context, buf domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
	if len(buf.Samples) != len(e.f.clip.Samples) || buf.Format != e.f.clip.Format || strings.Join(opts.ContextualStrings, ",") != "Mypeless" {
		return domain.Transcription{}, domain.ErrInvalidConfig
	}
	return domain.Transcription{Text: "original", Language: "en"}, nil
}
func (f *speechFake) Hints(domain.ActiveAppContext) []string { return []string{"Mypeless"} }
func (f *speechFake) PromptGlossary(int) string              { return "Mypeless" }
func (f *speechFake) ApplyCorrections(string) string         { return "corrected" }
func (f *speechFake) Learn(raw, final string) error          { f.learned <- [2]string{raw, final}; return nil }
func (f *speechFake) Polish(ctx context.Context, cfg domain.LLMConfig, req domain.PolishRequest) (string, error) {
	f.calls <- cfg
	f.requests <- req
	domain.EmitLLMUsage(ctx, domain.LLMCallUsage{InputTokens: 42, OutputTokens: 7})
	if f.fail {
		return "", errors.New("PRIVATE provider detail")
	}
	return "【edited】", nil
}

func TestSpeechCLI(t *testing.T) {
	for _, tc := range []struct {
		name, flag, want, warning string
	}{
		{"codex", "", "edited", ""},
		{"api", "", "edited", ""},
		{"microphone", "", "edited", ""},
		{"legacy", "--polish", "edited", ""},
		{"true", "--polish=true", "edited", ""},
		{"disabled", "--no-polish", "original", ""},
		{"false", "--polish=false", "original", ""},
		{"raw", "--raw", "original", ""},
		{"missing", "", "original", "No AI model"},
		{"failed", "", "original", "AI polish failed"},
		{"codexRouter", "", "original", "AI polish failed"},
		{"off", "", "corrected", ""},
		{"short", "", "corrected", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := domain.DefaultSettings()
			s.AutoPolish = tc.name != "off"
			s.AutoInject = true
			s.ContextAdaptation = tc.name != "short"
			s.UseSelectedText = false
			s.DefaultSceneID = string(domain.SceneEmail)
			s.PolishMinChars = 20
			s.LLM = domain.LLMConfig{Provider: "codex"}
			switch tc.name {
			case "api":
				s.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "https://api.openai.com/v1", Model: "gpt-4o"}
			case "missing":
				s.LLM = domain.LLMConfig{}
			case "short", "off", "codex":
				s.DefaultSceneID = string(domain.ScenePolish)
			}
			path := filepath.Join(t.TempDir(), "speech.db")
			db := newStore(t, path, s)
			prof := profile.NewStore(t.TempDir())
			if err := prof.EnsureInitialized("profile instructions", nil, nil); err != nil {
				t.Fatal(err)
			}
			fake := &speechFake{
				fail:     tc.name == "failed",
				clip:     domain.AudioBuffer{Format: domain.AudioFormat{SampleRate: 16000, Channels: 1}, Samples: make([]float32, 16000), Duration: time.Second},
				calls:    make(chan domain.LLMConfig, 1),
				requests: make(chan domain.PolishRequest, 1),
				learned:  make(chan [2]string, 1),
			}
			archive := audio.NewArchiveStore(db.AudioDir())
			deps := pipeline.Deps{Store: db, Usage: db, Profile: prof, Vocabulary: fake, Native: fake, Audio: fake, STT: fake, LLM: fake, SaveHistoryAudio: archive.Save}
			var lookedForCodex atomic.Bool
			if tc.name == "codexRouter" {
				pool := codexrpc.NewCodexPool(codexrpc.CodexConfig{FindBinary: func(provider string) string {
					lookedForCodex.Store(provider == "codex")
					return ""
				}})
				t.Cleanup(func() { _ = pool.Close() })
				deps.LLM = llm.NewRouterClient(nil, llm.NewCodexClient(pool))
			}
			ctrl := pipeline.NewController(deps)
			t.Cleanup(func() { _ = ctrl.Stop(context.Background()) })
			server, err := Listen(path)
			if err != nil {
				t.Fatal(err)
			}
			server.Serve(t.Context(), Desktop{Controller: ctrl, Store: db, Version: "1.2.3"})
			t.Cleanup(server.Close)
			file, err := audio.NewArchiveStore(t.TempDir()).Save(t.Context(), fake.clip)
			if err != nil {
				t.Fatal(err)
			}
			args := []string{"transcribe", file}
			if tc.name == "microphone" {
				args = []string{"dictate", "1ms"}
			} else if tc.name == "codexRouter" {
				args = []string{"listen", "1ms"}
			}
			if tc.flag != "" {
				args = append(args, tc.flag)
			}
			if tc.name == "failed" {
				args = append(args, "--json")
			}
			var out, stderr bytes.Buffer
			if code := Run(t.Context(), options(path), args, &out, &stderr); code != 0 {
				t.Fatalf("exit %d: %s %s", code, out.String(), stderr.String())
			}
			if tc.name == "failed" {
				var reply struct {
					OK   bool
					Data struct{ Text, PolishStatus string }
				}
				if err := json.Unmarshal(out.Bytes(), &reply); err != nil || !reply.OK || reply.Data.Text != tc.want || reply.Data.PolishStatus != "failed" {
					t.Fatal(out.String())
				}
			} else if out.String() != tc.want+"\n" {
				t.Fatalf("stdout %q", out.String())
			}
			if !strings.Contains(stderr.String(), tc.warning) || (tc.warning == "" && stderr.Len() != 0) || strings.Contains(stderr.String(), "PRIVATE") {
				t.Fatalf("stderr %q", stderr.String())
			}
			if len(fake.learned) != 1 || <-fake.learned != [2]string{"original", tc.want} {
				t.Fatal("missing vocabulary learning")
			}
			page, err := db.SearchHistory(t.Context(), domain.HistoryQuery{})
			if err != nil || len(page.Entries) != 1 {
				t.Fatalf("history %v %v", page, err)
			}
			entry := page.Entries[0]
			if entry.RawText != "original" || entry.ProcessedText != tc.want || entry.AudioPath == "" || entry.OutputStatus != domain.OutputSkipped {
				t.Fatalf("entry %+v", entry)
			}
			if ctrl.Snapshot().Settings.AutoPolish != s.AutoPolish {
				t.Fatal("changed desktop preference")
			}
			if tc.name == "codexRouter" && !lookedForCodex.Load() {
				t.Fatal("router did not reach the Codex pool")
			}
			if tc.want == "edited" || fake.fail {
				if len(fake.calls) != 1 || (<-fake.calls).IsCodex() != s.LLM.IsCodex() {
					t.Fatal("wrong provider")
				}
				req := <-fake.requests
				wantScene := domain.SceneEmail
				if tc.name == "codex" {
					wantScene = domain.SceneCodeComment // Terminal with context adaptation enabled.
				}
				if req.App.AppName != "Terminal" || req.Scene.Kind != wantScene || req.GlobalInstructions != "profile instructions" || req.Glossary != "Mypeless" || req.ActiveRuleID != "scenes/"+string(wantScene)+".md" || req.Text != "original" {
					t.Fatalf("request %+v", req)
				}
				if entry.LLMInputTokens != 42 {
					t.Fatalf("usage %+v", entry)
				}
			} else if len(fake.calls) != 0 {
				t.Fatal("unexpected polish")
			}
		})
	}
}
