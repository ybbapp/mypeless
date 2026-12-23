package mobileapp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConnLogNoDirIsNoop(t *testing.T) {
	w := &connLogWriter{now: time.Now}
	w.writeLine("should not write anywhere")
	w.close()
}

func TestConnLogUnwritableDirDegradesSafely(t *testing.T) {
	tmp := t.TempDir()
	blocker := filepath.Join(tmp, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := &connLogWriter{dir: blocker, now: time.Now}
	w.writeLine("should silently skip")
	w.close()
}

func TestConnLogTimestampAndSanitize(t *testing.T) {
	dir := t.TempDir()
	fixed := time.Date(2026, 12, 23, 23, 45, 12, 345_000_000, time.UTC)
	w := &connLogWriter{
		dir: dir,
		now: func() time.Time { return fixed },
	}
	t.Cleanup(w.close)

	msg := sanitizeConnLog("dial url=wss://host/ws?token=secret123#frag key=abc pubkey=xyz invite=123456\nline2")
	w.writeLine(msg)

	data, err := os.ReadFile(filepath.Join(dir, connLogFileName))
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(string(data))
	wantPrefix := "2026-12-23T23:45:12.345Z mobileapp: "
	if !strings.HasPrefix(line, wantPrefix) {
		t.Fatalf("line = %q, want prefix %q", line, wantPrefix)
	}
	for _, secret := range []string{"secret123", "frag", "abc", "xyz", "123456"} {
		if strings.Contains(line, secret) {
			t.Fatalf("line leaked secret %q: %q", secret, line)
		}
	}

	sdpMsg := sanitizeConnLog("offer v=0\r\no=- 123 2 IN IP4 127.0.0.1\r\na=ice-pwd:supersecret")
	if strings.Contains(sdpMsg, "supersecret") || strings.Contains(sdpMsg, "127.0.0.1") {
		t.Fatalf("sdp not redacted: %q", sdpMsg)
	}
}

func TestConnLogRotatesAndBoundsSize(t *testing.T) {
	dir := t.TempDir()
	w := &connLogWriter{dir: dir, now: time.Now}
	t.Cleanup(w.close)

	payload := strings.Repeat("x", 1024)
	for i := 0; i < 600; i++ {
		w.writeLine(fmt.Sprintf("entry=%04d %s", i, payload))
	}

	curInfo, err := os.Stat(filepath.Join(dir, connLogFileName))
	if err != nil {
		t.Fatalf("expected %s: %v", connLogFileName, err)
	}
	arcInfo, err := os.Stat(filepath.Join(dir, connLogArchiveName))
	if err != nil {
		t.Fatalf("expected %s after rotation: %v", connLogArchiveName, err)
	}
	if curInfo.Size() > connLogMaxBytes {
		t.Fatalf("%s size %d exceeds max %d", connLogFileName, curInfo.Size(), connLogMaxBytes)
	}
	if arcInfo.Size() > connLogMaxBytes {
		t.Fatalf("%s size %d exceeds max %d", connLogArchiveName, arcInfo.Size(), connLogMaxBytes)
	}
	if total := curInfo.Size() + arcInfo.Size(); total > 2*connLogMaxBytes {
		t.Fatalf("total size %d exceeds bound %d", total, 2*connLogMaxBytes)
	}
}

func TestConnLogConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	setConnLogDir(dir)
	t.Cleanup(func() {
		setConnLogDir("")
	})

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				logConn("goroutine=%d iter=%d token=topsecret", id, i)
			}
		}(g)
	}
	wg.Wait()

	data, err := os.ReadFile(filepath.Join(dir, connLogFileName))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 {
		t.Fatal("expected non-empty conn.log")
	}
	if strings.Contains(string(data), "topsecret") {
		t.Fatal("conn.log leaked secret")
	}
}
