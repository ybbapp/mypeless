//go:build darwin

package native

import (
	"errors"

	"github.com/ebitengine/purego/objc"
)

func openSystemPreferencesURL(rawURL string) error {
	if _, err := loadMacAPI(); err != nil {
		return err
	}
	defer autoreleasePool()()
	url := send[objc.ID](class("NSURL"), "URLWithString:", nsString(rawURL))
	if url == 0 || !send[bool](workspace(), "openURL:", url) {
		return errors.New("could not open System Settings")
	}
	return nil
}

// OpenSoundSettings opens macOS System Settings -> Sound (Input) so the user
// can select or wake an iPhone Continuity microphone.
func OpenSoundSettings() error {
	return openSystemPreferencesURL("x-apple.systempreferences:com.apple.Sound-Settings.extension")
}

// OpenBluetoothSettings opens macOS System Settings -> Bluetooth to assist
// pairing or troubleshooting iPhone Continuity connectivity.
func OpenBluetoothSettings() error {
	return openSystemPreferencesURL("x-apple.systempreferences:com.apple.BluetoothSettings")
}
