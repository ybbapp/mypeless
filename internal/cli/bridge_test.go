//go:build darwin || linux || freebsd

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/llm"
	"github.com/ybbapp/mypeless/internal/pipeline"
	"github.com/ybbapp/mypeless/internal/storage"
)

// Use the real controller (including its settings lock and subscription)
// with deterministic data in place of native calls and provider requests.
type testDesktop struct {
	*pipeline.Controller
	store                                      *storage.SQLiteStore
	permissions                                domain.PermissionStatus
	devices                                    []domain.AudioDevice
	permissionErr, devicesErr, keyErr, testErr error
	hasKey                                     bool
	opened                                     chan domain.Permission
	keyCalls, testCalls                        atomic.Int32
}

func (d *testDesktop) Snapshot() domain.AppSnapshot {
	s := d.Controller.Snapshot()
	s.Capsule.PartialText = "PRIVATE speech"
	s.Capsule.ResultText = "PRIVATE result"
	s.Capsule.Message.Args = []any{"PRIVATE message"}
	s.Sync.RootPath = "PRIVATE path"
	s.Sync.LastErrorArgs = []any{"PRIVATE detail"}
	return s
}
func (d *testDesktop) HotkeysActive() bool { return true }
func (d *testDesktop) CheckPermissions(context.Context) (domain.PermissionStatus, error) {
	return d.permissions, d.permissionErr
}
func (d *testDesktop) OpenPermissionSettings(_ context.Context, p domain.Permission) error {
	d.opened <- p
	return d.permissionErr
}
func (d *testDesktop) ListAudioDevices(context.Context) ([]domain.AudioDevice, error) {
	return d.devices, d.devicesErr
}
func (d *testDesktop) HasCredential(context.Context, string) (bool, error) {
	d.keyCalls.Add(1)
	return d.hasKey, d.keyErr
}
func (d *testDesktop) TestSTTConnection(context.Context, domain.STTConfig) error {
	d.testCalls.Add(1)
	return d.testErr
}
func (d *testDesktop) TestLLMConnection(context.Context, domain.LLMConfig) error {
	d.testCalls.Add(1)
	return d.testErr
}

func liveApp(t *testing.T, s settings, setup ...func(*testDesktop)) (Options, *testDesktop, *Server) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "live.db")
	db := newStore(t, path, s)
	ctrl := pipeline.NewController(pipeline.Deps{Store: db})
	t.Cleanup(func() { _ = ctrl.Stop(context.Background()) })
	d := &testDesktop{Controller: ctrl, store: db, opened: make(chan domain.Permission, 2),
		devices:     []domain.AudioDevice{{ID: "PRIVATE one", Name: "PRIVATE user", Default: true}, {ID: "PRIVATE two", Name: "PRIVATE phone", Remote: true}},
		permissions: domain.PermissionStatus{Microphone: domain.PermissionGranted, Accessibility: domain.PermissionGranted, InputMonitoring: domain.PermissionGranted, SpeechRecognition: domain.PermissionGranted, ScreenRecording: domain.PermissionDenied},
	}
	for _, init := range setup {
		init(d)
	}
	srv, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	srv.Serve(t.Context(), Desktop{Controller: d, Store: db, Version: "4.5.6"})
	t.Cleanup(srv.Close)
	return options(path), d, srv
}

func TestLiveControllerAndOfflineHandoff(t *testing.T) {
	opts, d, srv := liveApp(t, domain.DefaultSettings())
	path, _ := opts.DatabasePath()
	sock, _ := endpoint(path)
	for name, want := range map[string]os.FileMode{sock: 0600, runtimeDir(): 0700} {
		info, err := os.Lstat(name)
		if err != nil || info.Mode().Perm() != want {
			t.Fatalf("%s %v %v", name, info, err)
		}
	}
	if other, err := Listen(path); err == nil {
		other.Close()
		t.Fatal("second server replaced live app")
	}
	updates := d.Subscribe(t.Context())
	initial := <-updates
	for _, cmd := range []string{"status", "doctor", "devices", "permissions", "config"} {
		output := runCLI(t, opts, 0, cmd, "--json")
		noPrivateData(t, output)
		mustContain(t, output, `"source":"desktop"`, `"version":"4.5.6"`)
		switch cmd {
		case "doctor":
			mustContain(t, output, "mic_ready", "listening", "permissions.speech_recognition")
			if strings.Contains(output, "screen_recording") {
				t.Fatal(output)
			}
		case "permissions":
			mustContain(t, output, `"screen_recording":"denied"`)
		case "devices":
			mustContain(t, output, deviceRef("PRIVATE two"), "phone")
		}
	}
	if len(d.opened) != 0 || d.testCalls.Load() != 0 || d.keyCalls.Load() != 0 {
		t.Fatal("local checks triggered unrelated operations")
	}
	ref := deviceRef("PRIVATE two")
	runCLI(t, opts, 0, "config", "set", "--dry-run", "theme=dark", "audioDevice="+ref, "--json")
	runCLI(t, opts, 2, "config", "set", "theme=dark", "audioDevice=mic-unknown", "--json")
	if d.Snapshot().Revision != initial.Revision {
		t.Fatal("preview or invalid edit changed the UI")
	}
	noPrivateData(t, runCLI(t, opts, 0, "config", "set", "theme=dark", "audioDevice="+ref, "--json"))
	select {
	case snap := <-updates:
		if snap.Revision != initial.Revision+1 || snap.Settings.Theme != "dark" || snap.Settings.AudioDeviceID != "PRIVATE two" {
			t.Fatalf("not applied to live desktop %+v", snap.Settings)
		}
	case <-time.After(time.Second):
		t.Fatal("no controller update")
	}
	if s := readStore(t, path); s.Theme != "dark" || s.AudioDeviceID != "PRIVATE two" {
		t.Fatal("desktop edit not saved")
	}
	runCLI(t, opts, 0, "config", "set", "theme=dark", "--json")
	if d.Snapshot().Revision != initial.Revision+1 {
		t.Fatal("no-op published a new snapshot")
	}
	runCLI(t, opts, 0, "permissions", "open", "microphone", "--json")
	if len(d.opened) != 1 || <-d.opened != domain.PermissionMicrophone {
		t.Fatal("wrong permission pane opened")
	}
	runCLI(t, opts, 0, "test", "stt", "--json")
	if d.testCalls.Load() != 1 {
		t.Fatal("expected exactly one test")
	}
	srv.Close()
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Fatalf("socket not removed: %v", err)
	}
	mustContain(t, runCLI(t, opts, 0, "config", "get", "theme", "--json"), `"source":"database"`, `"value":"dark"`)
	runCLI(t, opts, 0, "config", "set", "audioDevice=default", "--json")
	if readStore(t, path).AudioDeviceID != "" {
		t.Fatal("offline reset failed")
	}
}

type testServiceError int

func (e testServiceError) Error() string   { return "PRIVATE service error" }
func (e testServiceError) HTTPStatus() int { return int(e) }

func TestLiveFindingsAndProviderErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		code string
	}{
		{"private", errors.New("PRIVATE remote error and prompt"), "provider_failed"},
		{"unauthorized", llm.ErrUnauthorized, "provider_access"},
		{"quota", llm.ErrQuotaExceeded, "provider_limit"},
		{"http_access", testServiceError(403), "provider_access"},
		{"http_rate", testServiceError(429), "provider_limit"},
		{"approval", domain.ErrEndpointApprovalRequired, "approval_required"},
		{"deadline", context.DeadlineExceeded, "timeout"},
		{"invalid", domain.ErrInvalidConfig, "provider_config"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := domain.DefaultSettings()
			s.STT = domain.STTConfig{Provider: "openai", CredentialKey: "stt.openai"}
			s.LLM, _ = domain.LLMPreset("openai")
			s.LLM.CredentialKey = "llm.api_key"
			s.AudioDeviceID = "PRIVATE missing"
			opts, d, _ := liveApp(t, s, func(d *testDesktop) {
				d.testErr = tc.err
				d.permissions.SpeechRecognition = domain.PermissionDenied
				d.permissions.Microphone = domain.PermissionDenied
				d.permissions.Accessibility = domain.PermissionRestricted
				d.permissions.InputMonitoring = domain.PermissionNotDetermined
			})
			raw := runCLI(t, opts, 1, "doctor", "--json")
			noPrivateData(t, raw)
			mustContain(t, raw, `"code":"missing_key"`, `"code":"denied"`, "not_determined", "restricted", "mic_missing", `"next":["permissions","open","microphone"]`)
			if strings.Contains(raw, "speech_recognition") || d.keyCalls.Load() != 2 || d.testCalls.Load() != 0 || len(d.opened) != 0 {
				t.Fatal("provider or permission mismatch", raw)
			}
			for _, target := range []string{"stt", "llm"} {
				raw = runCLI(t, opts, 1, "test", target, "--json")
				noPrivateData(t, raw)
				mustContain(t, raw, tc.code)
			}
			if d.testCalls.Load() != 2 {
				t.Fatal("expected explicit tests only")
			}
		})
	}
}

func TestUntrustedEndpointsAndSlots(t *testing.T) {
	for _, base := range []string{"http://PRIVATE.example/v1", "https://user:PRIVATE@example.test/v1", "https://example.test/?token=PRIVATE", "not a URL"} {
		s := domain.DefaultSettings()
		s.LLM = domain.LLMConfig{Provider: "custom", BaseURL: base, CredentialKey: "llm.api_key"}
		s.STT = domain.STTConfig{Provider: domain.STTDeepgram, CredentialKey: "PRIVATE unrelated slot"}
		opts, d, _ := liveApp(t, s)
		for _, group := range []string{"stt", "llm"} {
			noPrivateData(t, runCLI(t, opts, 1, "test", group, "--json"))
		}
		noPrivateData(t, runCLI(t, opts, 1, "doctor", "--json"))
		if d.testCalls.Load() != 0 || d.keyCalls.Load() != 0 {
			t.Fatal("unexpected provider or credential access")
		}
	}
}

func TestConcurrentLiveEditsPreserveOtherChanges(t *testing.T) {
	opts, d, _ := liveApp(t, domain.DefaultSettings())
	var wg sync.WaitGroup
	for _, arg := range []string{"stt.provider=deepgram", "history.disableAudio=true", "autoStopOnSilence=true", "outputMethod=clipboard_only", "theme=light", "language=zh"} {
		wg.Go(func() {
			var out bytes.Buffer
			if code := Run(t.Context(), opts, []string{"config", "set", arg, "--json"}, &out, &out); code != 0 {
				t.Errorf("edit %s failed %s", arg, out.String())
			}
		})
	}
	wg.Wait()
	got := d.Snapshot().Settings
	if got.STT.Provider != "deepgram" || !got.History.DisableAudio || !got.AutoStopOnSilence || got.OutputMethod != domain.OutputClipboardOnly || got.Theme != "light" || got.Language != "zh" {
		t.Fatalf("lost update %+v", got)
	}
}

func TestConnectionLossNeverReplaysWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-created.db")
	opts := options(path)
	srv, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := srv.listener.Accept()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		var req request
		if err := json.NewDecoder(conn).Decode(&req); err != nil {
			t.Error(err)
		}
	}()
	mustContain(t, runCLI(t, opts, 1, "config", "set", "theme=dark", "--json"), `"code":"connection"`)
	<-done
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("lost response replayed offline")
	}
}

func TestWriterLockAndSocketIsolation(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "db")
	sock, err := endpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := acquire(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	mustContain(t, runCLI(t, options(path), 1, "config", "set", "theme=dark", "--json"), `"code":"busy"`)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("writer lock bypassed")
	}
	runCLI(t, options(filepath.Join(base, "another")), 0, "config", "set", "theme=dark", "--json")
}

func TestServerRejectsMismatchedProtocol(t *testing.T) {
	opts, d, _ := liveApp(t, domain.DefaultSettings())
	path, _ := opts.DatabasePath()
	sock, _ := endpoint(path)
	conn, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if err = json.NewEncoder(conn).Encode(request{Protocol: 999, Args: []string{"config", "set", "theme=dark"}}); err != nil {
		t.Fatal(err)
	}
	var out output
	if err = json.NewDecoder(conn).Decode(&out); err == nil || d.Snapshot().Settings.Theme != domain.ThemeSystem {
		t.Fatal("invalid protocol applied")
	}
}

func TestShutdownKeepsLockUntilStoreClosed(t *testing.T) {
	opts, _, srv := liveApp(t, domain.DefaultSettings())
	path, _ := opts.DatabasePath()
	srv.Stop()
	mustContain(t, runCLI(t, opts, 1, "config", "set", "theme=dark", "--json"), "busy")
	if readStore(t, path).Theme != domain.ThemeSystem {
		t.Fatal("offline edit raced shutdown")
	}
	srv.Close()
	runCLI(t, opts, 0, "config", "set", "theme=dark", "--json")
}

func TestLiveChecksReportUnknownsAndOptionalKeys(t *testing.T) {
	s := domain.DefaultSettings()
	s.STT = domain.STTConfig{Provider: "openai", BaseURL: "http://127.0.0.1:8000/v1"}
	s.LLM, _ = domain.LLMPreset("deepseek")
	s.LLM.CredentialKey = "llm.api_key"
	opts, d, _ := liveApp(t, s, func(d *testDesktop) {
		d.keyErr = errors.New("PRIVATE key error")
		d.permissionErr = errors.New("PRIVATE permissions")
		d.devicesErr = errors.New("PRIVATE devices")
	})
	raw := runCLI(t, opts, 0, "doctor", "--json")
	noPrivateData(t, raw)
	mustContain(t, raw, "key_unavailable", "optional_key", "devices_unavailable", "permissions_unavailable")
	if d.keyCalls.Load() != 1 {
		t.Fatal("optional speech key was checked")
	}
	for _, arg := range []string{"devices", "permissions"} {
		noPrivateData(t, runCLI(t, opts, 1, arg, "--json"))
	}
}

func TestDesktopWaitsForOfflineWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "handoff.db")
	sock, err := endpoint(path)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := acquire(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if srv, err := ListenForDesktop(ctx, path); !errors.Is(err, domain.ErrBusy) {
		srv.Close()
		t.Fatalf("held lock not respected: %v", err)
	}
	release := time.AfterFunc(30*time.Millisecond, func() { _ = lock.Close() })
	defer release.Stop()
	srv, err := ListenForDesktop(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	srv.Close()
}

func TestChannelSockets(t *testing.T) {
	dir := t.TempDir()
	stable, err := endpoint(filepath.Join(dir, "Mypeless", "mypeless.db"))
	if err != nil {
		t.Fatal(err)
	}
	beta, err := endpoint(filepath.Join(dir, "Mypeless Beta", "mypeless.db"))
	if err != nil || beta == stable {
		t.Fatal(stable, beta, err)
	}
}
