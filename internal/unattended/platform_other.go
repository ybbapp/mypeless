//go:build !darwin

package unattended

import "context"

// HeadlessServiceFactory constructs and starts the unattended remote-control service.
type HeadlessServiceFactory func(ctx context.Context, approvedDevicesPath string) (stop func(), err error)

// IsSupported reports whether this OS supports the unattended launchd daemon and agent.
func IsSupported() bool { return false }

func isProcessAlive(int) bool { return false }

// RunDaemon is unsupported on non-macOS platforms.
func RunDaemon(context.Context, Config) error { return ErrUnsupported }

// RunAgent is unsupported on non-macOS platforms.
func RunAgent(context.Context, Config, HeadlessServiceFactory) error { return ErrUnsupported }
