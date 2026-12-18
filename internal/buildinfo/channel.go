// Package buildinfo holds desktop defaults set by the linker at packaging time.
package buildinfo

import (
	"fmt"
	"os"
	"path/filepath"
)

var (
	Channel         = "stable"
	StreamURL       = "https://mypeless.ybbapp.com"
	BundleID        = "dev.ybbapp.mypeless"
	AppName         = "Mypeless"
	DataDirName     = "Mypeless"
	ProfileDirName  = ".mypeless"
	OMLXDefaultPort = "18765"
)

func IsBeta() bool             { return Channel == "beta" }
func LaunchAgentLabel() string { return BundleID }

func DefaultStreamURL() string {
	if override := os.Getenv("MYPELESS_STREAM_URL"); override != "" {
		return override
	}
	return StreamURL
}

func DefaultDBPath() (string, error) {
	if path := os.Getenv("MYPELESS_DB_PATH"); path != "" {
		return path, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate application data directory: %w", err)
	}
	return filepath.Join(dir, DataDirName, "mypeless.db"), nil
}

func DefaultProfileDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ProfileDirName)
}

// DefaultOMLXDir uses the home selected by the managed server.
func DefaultOMLXDir(home string) string {
	return filepath.Join(home, "Library", "Application Support", DataDirName, "omlx")
}

// DefaultOmniDir returns the channel-isolated directory for sglang-omni
// runtimes, configuration, locks, and logs.
func DefaultOmniDir(home string) string {
	return filepath.Join(home, "Library", "Application Support", DataDirName, "sglang-omni")
}

// DefaultModelsDir returns the channel-isolated directory for app-downloaded
// local speech model weights.
func DefaultModelsDir(home string) string {
	return filepath.Join(home, "Library", "Application Support", DataDirName, "models")
}

// FallbackStableModelsDir returns the stable channel's local model directory
// for read-only reuse when running on a non-stable channel such as Beta.
// It returns an empty string on the stable channel.
func FallbackStableModelsDir(home string) string {
	if IsBeta() || DataDirName != "Mypeless" {
		return filepath.Join(home, "Library", "Application Support", "Mypeless", "models")
	}
	return ""
}
