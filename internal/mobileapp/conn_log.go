package mobileapp

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

const (
	connLogFileName    = "conn.log"
	connLogArchiveName = "conn.log.1"
	connLogMaxBytes    = 256 * 1024
	connLogTimeLayout  = "2006-01-02T15:04:05.000Z07:00"
)

var (
	connLogKVRegexp    = regexp.MustCompile(`(?i)\b(token|access_token|refresh_token|api_?key|secret|auth|authorization|password|pass|invite|invite_?code|pairing_?code|code|pub(?:lic)?_?key|priv(?:ate)?_?key|key|sdp|ice-pwd|fingerprint)\s*([=:])\s*("[^"]*"|'[^']*'|[^\s&,;]+)`)
	connLogBearerRegex = regexp.MustCompile(`(?i)\b(bearer)\s+[A-Za-z0-9._~+/=-]+`)
	connLogSDPRegex    = regexp.MustCompile(`(?s)\bv=0\r?\n.*`)
	connLogURLFragRe   = regexp.MustCompile(`((?:mypeless|https?|wss?)://[^\s#?]+)[?#][^\s]+`)
)

type connLogWriter struct {
	mu   sync.Mutex
	dir  string
	file *os.File
	size int64
	now  func() time.Time
}

var defaultConnLog = &connLogWriter{now: time.Now}

func initConnLog() {
	dir, err := mygo.App.Path(mygo.PathLogs)
	if err != nil || strings.TrimSpace(dir) == "" {
		return
	}
	setConnLogDir(dir)
}

func setConnLogDir(dir string) {
	defaultConnLog.setDir(dir)
}

func (w *connLogWriter) setDir(dir string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	w.size = 0
	w.dir = strings.TrimSpace(dir)
}

func (w *connLogWriter) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	w.size = 0
}

func (w *connLogWriter) writeLine(msg string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dir == "" {
		return
	}
	now := time.Now
	if w.now != nil {
		now = w.now
	}
	line := now().Format(connLogTimeLayout) + " mobileapp: " + msg + "\n"
	if len(line) > connLogMaxBytes {
		line = line[:connLogMaxBytes-1] + "\n"
	}
	if err := w.ensureOpenLocked(); err != nil {
		return
	}
	if w.size > 0 && w.size+int64(len(line)) > connLogMaxBytes {
		if err := w.rotateLocked(); err != nil {
			return
		}
	}
	n, err := w.file.WriteString(line)
	if err != nil {
		_ = w.file.Close()
		w.file = nil
		w.size = 0
		return
	}
	w.size += int64(n)
}

func (w *connLogWriter) ensureOpenLocked() error {
	if w.file != nil {
		return nil
	}
	if err := os.MkdirAll(w.dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(w.dir, connLogFileName)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	w.file = f
	w.size = info.Size()
	return nil
}

func (w *connLogWriter) rotateLocked() error {
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}
	w.size = 0
	src := filepath.Join(w.dir, connLogFileName)
	dst := filepath.Join(w.dir, connLogArchiveName)
	_ = os.Remove(dst)
	if err := os.Rename(src, dst); err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := os.OpenFile(src, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	w.file = f
	w.size = 0
	return nil
}

func sanitizeConnLog(msg string) string {
	msg = connLogSDPRegex.ReplaceAllString(msg, "[redacted-sdp]")
	msg = connLogURLFragRe.ReplaceAllString(msg, "$1?[redacted]")
	msg = connLogBearerRegex.ReplaceAllString(msg, "$1 [redacted]")
	msg = connLogKVRegexp.ReplaceAllString(msg, "$1$2[redacted]")
	msg = strings.ReplaceAll(msg, "\r", " ")
	msg = strings.ReplaceAll(msg, "\n", " ")
	return strings.TrimSpace(msg)
}

func logConn(format string, args ...any) {
	msg := sanitizeConnLog(fmt.Sprintf(format, args...))
	log.Printf("mobileapp: %s", msg)
	defaultConnLog.writeLine(msg)
}
