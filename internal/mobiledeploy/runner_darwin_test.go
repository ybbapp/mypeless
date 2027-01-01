//go:build darwin && !ios

package mobiledeploy

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func stubXcrun(t *testing.T, script string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "xcrun")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	original := xcrun
	xcrun = path
	t.Cleanup(func() { xcrun = original })
}

func TestXcodeDeveloperDir(t *testing.T) {
	stubXcrun(t, `
case "$*" in
    '--find devicectl') [ "$DEVELOPER_DIR" != /CommandLineTools ] ;;
    '--find xcodebuild') [ "$DEVELOPER_DIR" != /PartialXcode ] ;;
    '--sdk iphoneos --show-sdk-path') printf '%s' "$DEVELOPER_DIR" ;;
    *) exit 1 ;;
esac
`)
	home := t.TempDir()
	t.Setenv("HOME", home)
	original := xcodeApplicationsDir
	xcodeApplicationsDir = t.TempDir()
	t.Cleanup(func() { xcodeApplicationsDir = original })
	makeXcode := func(app string, buildMode os.FileMode) string {
		t.Helper()
		dir := filepath.Join(app, "Contents", "Developer")
		bin := filepath.Join(dir, "usr", "bin")
		if err := os.MkdirAll(bin, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, "devicectl"), nil, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, "xcodebuild"), nil, buildMode); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	standard := makeXcode(filepath.Join(xcodeApplicationsDir, "Xcode.app"), 0700)
	versioned := makeXcode(filepath.Join(xcodeApplicationsDir, "Xcode-26.app"), 0700)
	user := makeXcode(filepath.Join(home, "Applications", "Xcode.app"), 0700)
	check := func(name, inherited, fallback string) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			t.Setenv("DEVELOPER_DIR", inherited)
			if got := xcodeDeveloperDir(t.Context()); got != fallback {
				t.Fatalf("fallback = %q, want %q", got, fallback)
			}
			want := inherited
			if fallback != "" {
				want = fallback
			}
			got, err := run(t.Context(), xcrun, "--sdk", "iphoneos", "--show-sdk-path")
			if err != nil || string(got) != want {
				t.Fatalf("SDK command developer directory = %q, %v; want %q", got, err, want)
			}
			if got := os.Getenv("DEVELOPER_DIR"); got != inherited {
				t.Fatalf("parent DEVELOPER_DIR = %q, want %q", got, inherited)
			}
		})
	}
	check("keep explicit working selection", "/SelectedXcode", "")
	check("keep working default selection", "", "")
	check("fall back from CLT", "/CommandLineTools", standard)
	check("fall back when xcodebuild is missing", "/PartialXcode", standard)
	if err := os.Chmod(filepath.Join(standard, "usr", "bin", "xcodebuild"), 0600); err != nil {
		t.Fatal(err)
	}
	check("skip non-executable xcodebuild", "/CommandLineTools", versioned)
	if err := os.Remove(filepath.Join(versioned, "usr", "bin", "devicectl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(versioned, "usr", "bin", "devicectl"), 0700); err != nil {
		t.Fatal(err)
	}
	check("skip non-regular devicectl", "/CommandLineTools", user)
	if err := os.Remove(filepath.Join(user, "usr", "bin", "devicectl")); err != nil {
		t.Fatal(err)
	}
	check("leave environment alone without a usable fallback", "/CommandLineTools", "")
}

func TestProcessCancelOnLock(t *testing.T) {
	calls := 0
	start := time.Now()
	_, e := process(context.Background(), func() error {
		calls++
		if calls > 1 {
			return ErrLocked
		}
		return nil
	}, "/bin/sleep", "10")
	if e != ErrLocked || time.Since(start) > 4*time.Second {
		t.Fatal(e, calls)
	}
}
