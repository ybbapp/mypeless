//go:build !windows

package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// installSIGHUPGuard intercepts SIGHUP so the process logs diagnostic details
// instead of terminating via the default Unix signal disposition.
func installSIGHUPGuard(ctx context.Context) {
	installSIGHUPGuardWithHook(ctx, nil)
}

func installSIGHUPGuardWithHook(ctx context.Context, onSignal func(count uint64)) <-chan struct{} {
	ch := make(chan os.Signal, 16)
	signal.Notify(ch, syscall.SIGHUP)

	done := make(chan struct{})
	go func() {
		defer close(done)
		defer signal.Stop(ch)

		var count uint64
		for {
			select {
			case <-ctx.Done():
				return
			case <-ch:
				count++
				pid := os.Getpid()
				ppid := os.Getppid()
				pgrp := syscall.Getpgrp()
				sidStr := "unavailable"
				if sid, err := syscall.Getsid(0); err == nil {
					sidStr = fmt.Sprintf("%d", sid)
				}
				log.Printf("signal: ignored SIGHUP (count=%d pid=%d ppid=%d pgrp=%d sid=%s ts=%s)",
					count, pid, ppid, pgrp, sidStr, time.Now().Format(time.RFC3339Nano))
				if onSignal != nil {
					onSignal(count)
				}
			}
		}
	}()
	return done
}
