package mobiledeploy

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"
)

type windowsADB struct{}

func windowsAndroidTool(name string) string {
	path, err := exec.LookPath(name + ".exe")
	if err == nil && filepath.IsAbs(path) {
		return path
	}
	for _, dir := range []string{os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT"), filepath.Join(os.Getenv("LOCALAPPDATA"), "Android", "Sdk")} {
		if !filepath.IsAbs(dir) {
			continue
		}
		paths := []string{filepath.Join(dir, "platform-tools", "adb.exe")}
		if name == "aapt2" {
			paths, _ = filepath.Glob(filepath.Join(dir, "build-tools", "*", "aapt2.exe"))
			slices.Reverse(paths)
		}
		for _, path := range paths {
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				return path
			}
		}
	}
	return ""
}

func runWindowsADB(parent context.Context, path string, args ...string) ([]byte, error) {
	if !filepath.IsAbs(path) {
		return nil, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	setupHelperProcess(cmd)
	cmd.WaitDelay = time.Second
	var out androidToolOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, ErrCommand
	}
	return out.Bytes(), nil
}

func (windowsADB) Discover(ctx context.Context, c Channel) ([]Device, error) {
	out, err := runWindowsADB(ctx, windowsAndroidTool("adb"), "devices", "-l")
	return adbDevices(string(out)), err
}

func (b windowsADB) Deploy(ctx context.Context, j Job) (Receipt, error) {
	a, err := fetchAndroid(ctx, j)
	if err != nil {
		return Receipt{}, err
	}
	adb := windowsAndroidTool("adb")
	return installAndroidWith(j, a, func(args ...string) ([]byte, error) { return runWindowsADB(ctx, adb, args...) }, func(args ...string) ([]byte, error) { return runWindowsADB(ctx, windowsAndroidTool("aapt2"), args...) })
}
