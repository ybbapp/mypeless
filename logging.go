package main

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"

	"github.com/ybbapp/mypeless/internal/buildinfo"
)

const maxLogFileBytes = 2 << 20 // 2 MiB

func setupLogging() func() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	path, err := logFilePath()
	if err != nil || path == "" {
		return func() {}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return func() {}
	}
	if info, err := os.Stat(path); err == nil && info.Size() > maxLogFileBytes {
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return func() {}
	}
	log.SetOutput(io.MultiWriter(os.Stderr, f))
	log.Printf("Mypeless starting (pid=%d, goos=%s, goarch=%s)", os.Getpid(), runtime.GOOS, runtime.GOARCH)
	return func() {
		_ = f.Close()
	}
}

func logFilePath() (string, error) {
	if custom := os.Getenv("MYPELESS_LOG_PATH"); custom != "" {
		return custom, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Logs", buildinfo.DataDirName, "mypeless.log"), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, buildinfo.DataDirName, "mypeless.log"), nil
}
