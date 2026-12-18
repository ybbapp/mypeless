//go:build darwin && !ios

package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"

	"github.com/ybbapp/mypeless/internal/buildinfo"
)

func setOpenAtLogin(app *mygo.Application, enabled bool) error {
	if err := app.SetOpenAtLogin(enabled); err == nil {
		if !enabled {
			_ = removeLoginAgent()
		}
		return nil
	} else if !enabled {
		// When disabling, removing any fallback agent is sufficient if
		// SMAppService was never registered (e.g. ad-hoc signed bundle).
		if rmErr := removeLoginAgent(); rmErr == nil {
			return nil
		}
		return err
	} else {
		// Ad-hoc signed macOS bundles often cannot register via SMAppService
		// directly; fall back to a per-user LaunchAgent plist pointing to the
		// current .app bundle (or binary if launched directly).
		if fbErr := writeLoginAgent(); fbErr == nil {
			return nil
		}
		return err
	}
}

func loginAgentPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", buildinfo.LaunchAgentLabel()+".plist"), nil
}

func currentBundlePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	// .../Mypeless.app/Contents/MacOS/Mypeless -> .../Mypeless.app
	macosDir := filepath.Dir(exe)
	contentsDir := filepath.Dir(macosDir)
	bundleDir := filepath.Dir(contentsDir)
	if filepath.Base(macosDir) == "MacOS" && filepath.Base(contentsDir) == "Contents" && strings.HasSuffix(bundleDir, ".app") {
		return bundleDir, nil
	}
	return "", errors.New("not running inside a macOS .app bundle")
}

func writeLoginAgent() error {
	bundle, err := currentBundlePath()
	if err != nil {
		return err
	}
	plistPath, err := loginAgentPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o755); err != nil {
		return err
	}
	var escapedBundle bytes.Buffer
	if err := xml.EscapeText(&escapedBundle, []byte(bundle)); err != nil {
		return err
	}
	content := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>/usr/bin/open</string>
		<string>-a</string>
		<string>%s</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
</dict>
</plist>
`, buildinfo.LaunchAgentLabel(), escapedBundle.String())
	return os.WriteFile(plistPath, []byte(content), 0o644)
}

func removeLoginAgent() error {
	plistPath, err := loginAgentPath()
	if err != nil {
		return err
	}
	if err := os.Remove(plistPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
