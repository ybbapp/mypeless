package stt

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/buildinfo"
)

func setupFakeOmniEnv(t *testing.T, scriptBody string) (home string, binPath string, argsLog string) {
	t.Helper()
	home = t.TempDir()
	binDir := filepath.Join(buildinfo.DefaultOmniDir(home), "runtimes", DefaultOmniRuntimeTag, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binPath = filepath.Join(binDir, "qwen3_asr_server")
	if err := os.WriteFile(binPath, []byte(scriptBody), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(binDir, "libmlx.dylib"), []byte("mlx"), 0o755)
	_ = os.WriteFile(filepath.Join(binDir, "mlx.metallib"), []byte("metal"), 0o644)
	_ = writePrivateJSON(filepath.Join(filepath.Dir(binDir), "manifest.json"), OmniManifest{
		Tag:                DefaultOmniRuntimeTag,
		SupportsCacheLimit: true,
	})

	modelDir := filepath.Join(buildinfo.DefaultModelsDir(home), "mlx-community", "Qwen3-ASR-1.7B-4bit")
	writeCompleteFakeModel(t, modelDir, false)
	modelDir2 := filepath.Join(buildinfo.DefaultModelsDir(home), "mlx-community", "Qwen3-ASR-0.6B-4bit")
	writeCompleteFakeModel(t, modelDir2, false)

	argsLog = filepath.Join(home, "args.log")
	return home, binPath, argsLog
}

func fakeSupervisedScript(argsLog string, port int) string {
	return fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--model-kind" ] && [ "$4" = "/dev/null" ] && [ "$6" = "-2" ]; then
  echo "--cache-limit-mb must be 0 to 1073741824, or -1 for MLX's limit" >&2
  exit 2
fi
echo "ARGS=$* DYLD=$DYLD_INSERT_LIBRARIES XPC=$__XPC_DYLD_INSERT_LIBRARIES" >> "%s"
echo "fake stderr boot line" >&2
echo '{"event":"ready","host":"127.0.0.1","port":%d,"model_name":"Qwen3-ASR-1.7B-4bit","server_pid":'$$'}'
while IFS= read -r line; do
  echo "STDIN=$line" >> "%s"
  case "$line" in
    *shutdown*)
      exit 0
      ;;
  esac
done
exit 0
`, argsLog, port, argsLog)
}

func TestOmniManagerLifecycleCrashRecoveryAndShutdown(t *testing.T) {
	home, _, argsLog := setupFakeOmniEnv(t, fakeSupervisedScript(argsLogPlaceholder, 41234))
	// Rewrite script with actual argsLog path.
	binPath := filepath.Join(buildinfo.DefaultOmniDir(home), "runtimes", DefaultOmniRuntimeTag, "bin", "qwen3_asr_server")
	if err := os.WriteFile(binPath, []byte(fakeSupervisedScript(argsLog, 41234)), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DYLD_INSERT_LIBRARIES", "/should/be/stripped.dylib")
	t.Setenv("__XPC_DYLD_INSERT_LIBRARIES", "/should/be/stripped2.dylib")

	var logMu sync.Mutex
	var logs []string
	mgr := NewOmniManager(
		WithOmniManagerHome(func() (string, error) { return home, nil }),
		WithOmniStartTimeout(5*time.Second),
		WithOmniIdleTimeout(-1),
		WithOmniLogger(func(format string, args ...any) {
			logMu.Lock()
			logs = append(logs, fmt.Sprintf(format, args...))
			logMu.Unlock()
		}),
	)
	mgr.jitterFn = func(time.Duration) time.Duration { return 20 * time.Millisecond }
	defer mgr.Close()

	ep, err := mgr.EnsureRunning(context.Background(), "Qwen3-ASR-1.7B-4bit")
	if err != nil {
		t.Fatalf("EnsureRunning: %v", err)
	}
	if ep.Port != 41234 || ep.PID <= 0 {
		t.Fatalf("unexpected endpoint: %+v", ep)
	}

	argsBytes, _ := os.ReadFile(argsLog)
	argsText := string(argsBytes)
	for _, want := range []string{"--supervised", "--port 0", "--cache-limit-mb 512", "DYLD= XPC="} {
		if !strings.Contains(argsText, want) {
			t.Errorf("expected %q in args log, got %q", want, argsText)
		}
	}

	// Simulate unexpected mid-flight SIGKILL crash and verify telemetry + single-flight recovery.
	firstPID := ep.PID
	proc, err := os.FindProcess(firstPID)
	if err != nil {
		t.Fatal(err)
	}
	if err := proc.Kill(); err != nil {
		t.Fatalf("kill -9 fake server: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	var recoveredPID int
	for time.Now().Before(deadline) {
		st := mgr.Status()
		if st.Running && st.PID > 0 && st.PID != firstPID {
			recoveredPID = st.PID
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if recoveredPID == 0 {
		logMu.Lock()
		dump := strings.Join(logs, "\n")
		logMu.Unlock()
		t.Fatalf("expected auto-recovery with new PID after kill -9; logs:\n%s", dump)
	}

	// Verify exit telemetry mentions signaled=true, signal=killed, and stderr tail.
	logMu.Lock()
	joined := strings.Join(logs, "\n")
	logMu.Unlock()
	for _, want := range []string{"sglang-omni exited:", "signaled=true", "signal=killed", "fake stderr boot line"} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected exit telemetry %q in logs:\n%s", want, joined)
		}
	}

	// Switch model: old process stops cleanly before new one starts.
	ep2, err := mgr.EnsureRunning(context.Background(), "Qwen3-ASR-0.6B-4bit")
	if err != nil {
		t.Fatalf("switch model: %v", err)
	}
	if ep2.PID == recoveredPID || ep2.ModelID != "Qwen3-ASR-0.6B-4bit" {
		t.Fatalf("expected new process for switched model, got %+v (old %d)", ep2, recoveredPID)
	}

	// Orderly Close() sends {"command":"shutdown"} and leaves no orphan process.
	mgr.Close()
	argsBytes, _ = os.ReadFile(argsLog)
	if !strings.Contains(string(argsBytes), `"command":"shutdown"`) {
		t.Errorf("expected orderly shutdown command via stdin, log:\n%s", string(argsBytes))
	}
}

const argsLogPlaceholder = "/tmp/unused"

func TestOmniManagerCircuitBreaker(t *testing.T) {
	failScript := `#!/bin/sh
if [ "$1" = "--model-kind" ] && [ "$4" = "/dev/null" ] && [ "$6" = "-2" ]; then
  echo "--cache-limit-mb must be 0 to 1073741824" >&2
  exit 2
fi
echo '{"event":"failed","reason":"boom"}'
exit 1
`
	home, _, _ := setupFakeOmniEnv(t, failScript)
	mgr := NewOmniManager(
		WithOmniManagerHome(func() (string, error) { return home, nil }),
		WithOmniStartTimeout(3*time.Second),
		WithOmniAutoRestartEnabled(false),
	)
	mgr.jitterFn = func(time.Duration) time.Duration { return 5 * time.Millisecond }
	defer mgr.Close()

	for i := range 3 {
		if _, err := mgr.EnsureRunning(context.Background(), "Qwen3-ASR-1.7B-4bit"); err == nil {
			t.Fatalf("attempt %d expected error", i+1)
		}
	}
	_, err := mgr.EnsureRunning(context.Background(), "Qwen3-ASR-1.7B-4bit")
	if !errors.Is(err, ErrOmniCircuitOpen) {
		t.Fatalf("4th attempt expected ErrOmniCircuitOpen, got %v", err)
	}
	if !mgr.Status().CircuitOpen {
		t.Fatal("expected Status.CircuitOpen == true")
	}
	mgr.ResetCircuit()
	if mgr.Status().CircuitOpen {
		t.Fatal("expected ResetCircuit to clear CircuitOpen")
	}
}

func TestOmniManagerIdleUnloadAndWarm(t *testing.T) {
	home, binPath, argsLog := setupFakeOmniEnv(t, "")
	if err := os.WriteFile(binPath, []byte(fakeSupervisedScript(argsLog, 41235)), 0o755); err != nil {
		t.Fatal(err)
	}
	mgr := NewOmniManager(
		WithOmniManagerHome(func() (string, error) { return home, nil }),
		WithOmniStartTimeout(5*time.Second),
		WithOmniIdleTimeout(120*time.Millisecond),
		WithOmniAutoRestartEnabled(false),
	)
	defer mgr.Close()

	ep1, err := mgr.EnsureRunning(context.Background(), "Qwen3-ASR-1.7B-4bit")
	if err != nil {
		t.Fatalf("initial start: %v", err)
	}

	// Wait for idle unload.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st := mgr.Status(); !st.Running && st.State == OmniStateIdleUnloaded {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := mgr.Status(); st.Running || st.State != OmniStateIdleUnloaded {
		t.Fatalf("expected idle_unloaded state, got %+v", st)
	}

	// Warm() transparently relaunches without error or circuit trip.
	mgr.Warm(context.Background(), "Qwen3-ASR-1.7B-4bit")
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st := mgr.Status(); st.Running && st.PID != ep1.PID {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected Warm() to relaunch after idle unload, status=%+v", mgr.Status())
}

func TestOmniManagerStallKillAndReset(t *testing.T) {
	var hits atomic.Int32
	stallSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// Hang longer than stallLimit.
		time.Sleep(2 * time.Second)
	}))
	defer stallSrv.Close()

	port := 0
	_, _ = fmt.Sscanf(strings.TrimPrefix(stallSrv.URL, "http://127.0.0.1:"), "%d", &port)
	home, binPath, argsLog := setupFakeOmniEnv(t, "")
	if err := os.WriteFile(binPath, []byte(fakeSupervisedScript(argsLog, port)), 0o755); err != nil {
		t.Fatal(err)
	}
	mgr := NewOmniManager(
		WithOmniManagerHome(func() (string, error) { return home, nil }),
		WithOmniStartTimeout(5*time.Second),
		WithOmniIdleTimeout(-1),
		WithOmniStallTimeout(120*time.Millisecond),
		WithOmniAutoRestartEnabled(false),
	)
	defer mgr.Close()

	ep, err := mgr.EnsureRunning(context.Background(), "Qwen3-ASR-1.7B-4bit")
	if err != nil {
		t.Fatalf("EnsureRunning: %v", err)
	}
	engine := NewOmni(nil, WithOmniManager(mgr))
	_, err = engine.Transcribe(context.Background(), testAudio(), defaultOmniOpts())
	if err == nil || !strings.Contains(err.Error(), "stalled") {
		t.Fatalf("expected stall error, got %v", err)
	}
	// Verify KillAndReset terminated the stalled child.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := mgr.Status()
		if !st.Running && st.PID == 0 && strings.Contains(st.LastExitReason, "stall_reset") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected PID %d killed by stall reset, status=%+v (hits=%d)", ep.PID, mgr.Status(), hits.Load())
}

func TestOmniManagerHomeEscapeRejected(t *testing.T) {
	if initialProcessHome != "" && !isTestTempPath(initialProcessHome) {
		if err := checkOmniManagedDir(initialProcessHome); err == nil {
			t.Fatal("expected checkOmniManagedDir to refuse real user home during tests")
		}
	}
	base := t.TempDir()
	outside := t.TempDir()
	libDir := filepath.Join(base, "Library")
	_ = os.MkdirAll(libDir, 0o755)
	if err := os.Symlink(outside, filepath.Join(libDir, "Application Support")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := checkOmniManagedDir(base); err == nil {
		t.Fatal("expected symlink escape to be rejected")
	}
}
