//go:build darwin

package unattended

import (
	"context"
	"errors"
	"log"
	"os"
	"os/user"
	"strconv"
	"syscall"
	"time"
)

// HeadlessServiceFactory constructs and starts the unattended remote-control service
// for the LoginWindow / fallback Aqua session. Returning a stop func releases port :19421.
type HeadlessServiceFactory func(ctx context.Context, approvedDevicesPath string) (stop func(), err error)

// IsSupported reports whether this OS supports the unattended launchd daemon and agent.
func IsSupported() bool { return true }

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func detectSessionType() string {
	if os.Getuid() == 0 {
		return SessionLoginWindow
	}
	return SessionAqua
}

// RunDaemon executes the lightweight root LaunchDaemon loop.
// It maintains shared coordination directory permissions and records daemon heartbeats.
func RunDaemon(ctx context.Context, cfg Config) error {
	n := cfg.normalized()
	ensureSharedDir(n)
	log.Printf("unattended daemon started (label=%s, shared=%s)", n.DaemonLabel(), n.SharedDir)

	writeHeartbeat := func() {
		ensureSharedDir(n)
		hb := RuntimeHeartbeat{
			Role:      "daemon",
			PID:       os.Getpid(),
			Session:   "system",
			Mode:      "running",
			UpdatedAt: time.Now().UTC(),
		}
		if err := writeJSONAtomic(n.SharedDaemonStatePath(), hb, 0o644); err != nil {
			log.Printf("unattended daemon heartbeat failed: %v", err)
		}
	}

	writeHeartbeat()
	ticker := time.NewTicker(DefaultHeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			log.Printf("unattended daemon stopping")
			return nil
		case <-ticker.C:
			writeHeartbeat()
		}
	}
}

func ensureSharedDir(n Config) {
	for _, dir := range []string{n.SharedDir, n.SharedLogDir()} {
		if err := os.MkdirAll(dir, 0o770); err != nil {
			continue
		}
		if os.Geteuid() == 0 {
			if staff, err := user.LookupGroup("staff"); err == nil {
				if gid, err := strconv.Atoi(staff.Gid); err == nil {
					_ = os.Chown(dir, 0, gid)
				}
			}
			_ = os.Chmod(dir, os.ModeSticky|0o770)
		}
	}
}

// RunAgent executes the LoginWindow/Aqua LaunchAgent handoff loop.
// It automatically stands by whenever a normal Aqua desktop GUI instance holds a live lease,
// and activates the headless remote-control service whenever the GUI exits or returns to LoginWindow.
func RunAgent(ctx context.Context, cfg Config, factory HeadlessServiceFactory) error {
	n := cfg.normalized()
	session := detectSessionType()
	log.Printf("unattended agent started (label=%s, session=%s)", n.AgentLabel(), session)

	writeHeartbeat := func(mode AgentMode) {
		hb := RuntimeHeartbeat{
			Role:      "agent",
			PID:       os.Getpid(),
			Session:   session,
			Mode:      string(mode),
			UpdatedAt: time.Now().UTC(),
		}
		_ = writeJSONAtomic(n.SharedAgentStatePath(), hb, 0o644)
	}

	coord := &Coordinator{
		Leases: NewLeaseStore(n.SharedLeasePath()),
		TTL:    DefaultLeaseTTL,
		OnActivate: func(actCtx context.Context) (func(), error) {
			log.Printf("unattended agent activating headless remote service (session=%s)", session)
			writeHeartbeat(ModeActive)
			if factory == nil {
				return func() {}, nil
			}
			stop, err := factory(actCtx, n.SharedApprovedDevicesPath())
			if err != nil {
				log.Printf("unattended agent activate failed: %v", err)
				return nil, err
			}
			return stop, nil
		},
		OnStandby: func() {
			log.Printf("unattended agent yielding port to active desktop GUI")
			writeHeartbeat(ModeStandby)
		},
	}

	heartbeatDone := make(chan struct{})
	go func() {
		defer close(heartbeatDone)
		ticker := time.NewTicker(DefaultHeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				writeHeartbeat(coord.Mode())
			}
		}
	}()

	err := coord.Run(ctx, time.Second)
	<-heartbeatDone
	return err
}
