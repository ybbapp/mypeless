//go:build darwin && !ios

package mobiledeploy

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
)

func tool(name string, paths ...string) string {
	path, _ := exec.LookPath(name)
	home, _ := os.UserHomeDir()
	for _, base := range []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT"), filepath.Join(home, "Library/Android/sdk")} {
		if !filepath.IsAbs(base) {
			continue
		}
		if name == "adb" {
			paths = append(paths, filepath.Join(base, "platform-tools/adb"))
		} else {
			matches, _ := filepath.Glob(filepath.Join(base, "build-tools/*/aapt2"))
			slices.Reverse(matches)
			paths = append(paths, matches...)
		}
	}
	for _, p := range append([]string{path}, paths...) {
		if f, e := os.Stat(p); filepath.IsAbs(p) && e == nil && f.Mode().IsRegular() && f.Mode()&0111 != 0 {
			return p
		}
	}
	return ""
}

func findADB(ctx context.Context) string {
	adb := tool("adb", "/opt/homebrew/bin/adb", "/usr/local/bin/adb")
	if _, e := run(ctx, adb, "version"); e != nil {
		return ""
	}
	return adb
}

func adbList(ctx context.Context, adb string) ([]Device, error) {
	out, e := run(ctx, adb, "devices", "-l")
	return adbDevices(string(out)), e
}

func installAndroid(ctx context.Context, j Job, a Artifact) (Receipt, error) {
	var adb string
	var found bool
	return installAndroidWith(j, a, func(args ...string) ([]byte, error) {
		if !found {
			adb, found = findADB(ctx), true
		}
		return run(ctx, adb, args...)
	}, func(args ...string) ([]byte, error) { return run(ctx, tool("aapt2"), args...) })
}
