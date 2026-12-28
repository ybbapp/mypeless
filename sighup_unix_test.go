//go:build !windows

package main

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestInstallSIGHUPGuardIgnoresAndLogs(t *testing.T) {
	origWriter := log.Writer()
	var buf lockedBuffer
	log.SetOutput(&buf)
	defer log.SetOutput(origWriter)

	ctx, cancel := context.WithCancel(context.Background())
	counts := make(chan uint64, 4)
	done := installSIGHUPGuardWithHook(ctx, func(count uint64) {
		counts <- count
	})

	for want := uint64(1); want <= 2; want++ {
		if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
			cancel()
			t.Fatalf("send SIGHUP #%d: %v", want, err)
		}
		select {
		case got := <-counts:
			if got != want {
				cancel()
				t.Fatalf("signal count = %d, want %d", got, want)
			}
		case <-time.After(2 * time.Second):
			cancel()
			t.Fatalf("timed out waiting for SIGHUP #%d", want)
		}
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SIGHUP guard goroutine to stop after cancel")
	}

	logs := buf.String()
	pidToken := fmt.Sprintf("pid=%d", os.Getpid())
	ppidToken := fmt.Sprintf("ppid=%d", os.Getppid())
	pgrpToken := fmt.Sprintf("pgrp=%d", syscall.Getpgrp())
	for _, want := range []string{
		"signal: ignored SIGHUP",
		"count=1",
		"count=2",
		pidToken,
		ppidToken,
		pgrpToken,
		"sid=",
		"ts=",
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("log output %q missing %q", logs, want)
		}
	}
}
