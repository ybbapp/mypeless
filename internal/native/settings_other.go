//go:build !darwin && !windows

package native

import "errors"

// OpenSoundSettings is only supported on macOS.
func OpenSoundSettings() error { return errors.ErrUnsupported }

// OpenBluetoothSettings is only supported on macOS.
func OpenBluetoothSettings() error { return errors.ErrUnsupported }
