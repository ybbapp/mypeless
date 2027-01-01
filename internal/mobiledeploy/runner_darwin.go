//go:build darwin && !ios

package mobiledeploy

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

const xcodebuild = "/usr/bin/xcodebuild"

var (
	xcrun                = "/usr/bin/xcrun"
	xcodeApplicationsDir = "/Applications"
)

func xcodeDeveloperDir(ctx context.Context) string {
	if _, err := processWithDeveloperDir(ctx, nil, "", xcrun, "--find", "devicectl"); err == nil {
		if _, err := processWithDeveloperDir(ctx, nil, "", xcrun, "--find", "xcodebuild"); err == nil {
			return ""
		}
	}
	apps := []string{filepath.Join(xcodeApplicationsDir, "Xcode.app")}
	versions, _ := filepath.Glob(filepath.Join(xcodeApplicationsDir, "Xcode-*.app"))
	apps = append(apps, versions...)
	if home, err := os.UserHomeDir(); err == nil {
		apps = append(apps, filepath.Join(home, "Applications", "Xcode.app"))
	}
	for _, app := range apps {
		dir := filepath.Join(app, "Contents", "Developer")
		if executable(filepath.Join(dir, "usr", "bin", "devicectl")) && executable(filepath.Join(dir, "usr", "bin", "xcodebuild")) {
			return dir
		}
	}
	return ""
}

func executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}

type limitedBuffer struct{ data bytes.Buffer }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.data.Len()+len(p) > 8<<20 {
		return 0, ErrCommand
	}
	return b.data.Write(p)
}

func run(ctx context.Context, exe string, args ...string) ([]byte, error) {
	if slices.Contains(args, "-allowProvisioningUpdates") {
		return nil, ErrDenied
	}
	return process(ctx, nil, exe, args...)
}

func process(parent context.Context, check func() error, exe string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	var developerDir string
	if exe == xcrun || exe == xcodebuild {
		developerDir = xcodeDeveloperDir(ctx)
	}
	return processWithDeveloperDir(ctx, check, developerDir, exe, args...)
}

func processWithDeveloperDir(ctx context.Context, check func() error, developerDir, exe string, args ...string) ([]byte, error) {
	if !filepath.IsAbs(exe) {
		return nil, ErrCommand
	}
	cmd := exec.Command(exe, args...)
	if developerDir != "" {
		cmd.Env = append(cmd.Environ(), "DEVELOPER_DIR="+developerDir)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var out limitedBuffer
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second
	if check != nil {
		if e := check(); e != nil {
			return nil, e
		}
	}
	if ctx.Err() != nil || cmd.Start() != nil {
		return nil, ErrCommand
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		var reason error
		select {
		case e := <-done:
			if e != nil {
				return nil, ErrCommand
			}
			return out.data.Bytes(), nil
		case <-ctx.Done():
			reason = ctx.Err()
		case <-ticker.C:
			if check == nil {
				continue
			}
			reason = check()
			if reason == nil {
				continue
			}
		}
		syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		time.Sleep(250 * time.Millisecond)
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
		return nil, reason
	}
}
