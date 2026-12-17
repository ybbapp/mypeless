//go:build darwin && !ios

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

// Exercise the release executable as a separate process. The server uses
// the normal pipeline and SQLite, with native devices and providers faked.
func TestPackagedCLI(t *testing.T) {
	binary := os.Getenv("MYPELESS_CLI_TEST_BINARY")
	if binary == "" {
		t.Skip("set MYPELESS_CLI_TEST_BINARY to a packaged Mypeless executable")
	}
	binary, err := filepath.Abs(binary)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	link := filepath.Join(root, "mypeless")
	if err = os.Symlink(binary, link); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(root, "desktop.log")
	dbPath := filepath.Join(root, "new install", "测试.db")
	run := func(exit int, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, link, append(args, "--json")...)
		cmd.Env = append(os.Environ(), "MYPELESS_UI_LANG=en", "MYPELESS_DB_PATH="+dbPath, "MYPELESS_LOG_PATH="+logPath)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		var ee *exec.ExitError
		if err != nil && !errors.As(err, &ee) {
			t.Fatal(err)
		}
		if cmd.ProcessState.ExitCode() != exit || !json.Valid(stdout.Bytes()) || stderr.Len() != 0 || strings.Count(stdout.String(), "\n") != 1 {
			t.Fatalf("%v exit %v, %v stdout=%s stderr=%s", args, cmd.ProcessState.ExitCode(), err, stdout.String(), stderr.String())
		}
		if _, err := os.Stat(logPath); !os.IsNotExist(err) {
			t.Fatal("CLI initialized desktop logging")
		}
		noPrivateData(t, stdout.String())
		return stdout.String()
	}
	mustContain(t, run(0, "schema"), "hotkeys.ptt", "provider_request")
	mustContain(t, run(0, "doctor"), `"source":"defaults"`)
	run(0, "config", "set", "theme=dark", "--dry-run")
	run(2, "config", "set", "stt.credentialKey=PRIVATE")
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatal("read-only commands created the database")
	}
	run(0, "config", "set", "theme=dark", "autoPolish=true")
	mustContain(t, run(1, "doctor"), "llm_missing")
	run(2, "config", "set", "theme=light", "polishMinChars=999")
	mustContain(t, run(0, "config", "get", "theme"), `"value":"dark"`)
	run(0, "config", "reset", "theme", "autoPolish")
	mustContain(t, run(0, "doctor"), `"source":"database"`, `"fail":0`)
	opts, desktop, srv := liveApp(t, domain.DefaultSettings())
	dbPath, _ = opts.DatabasePath()
	mustContain(t, run(0, "status"), `"source":"desktop"`, `"desktopConnected":true`)
	mustContain(t, run(0, "devices"), "phone")
	mustContain(t, run(0, "permissions"), "granted")
	report := run(0, "doctor")
	copyJSON := (Desktop{Controller: desktop, Store: desktop.store, Version: "4.5.6"}).DoctorJSON(t.Context(), domain.LanguageEnglish)
	if report != copyJSON {
		t.Fatal("copied report differs from CLI output")
	}
	run(0, "config", "set", "stt.language=zh-CN", "autoStopOnSilence=true")
	if s := desktop.Snapshot().Settings; s.STT.Language != "zh-CN" || !s.AutoStopOnSilence {
		t.Fatal("desktop did not see saved settings")
	}
	if desktop.testCalls.Load() != 0 {
		t.Fatal("implicit provider test")
	}
	run(0, "test", "stt")
	if desktop.testCalls.Load() != 1 {
		t.Fatal("provider test not forwarded")
	}
	srv.Close()
	mustContain(t, run(0, "config", "get", "stt.language"), `"source":"database"`, `"value":"zh-CN"`)
	mustContain(t, run(1, "devices"), "desktop_required")
}
