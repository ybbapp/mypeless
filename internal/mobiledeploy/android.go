package mobiledeploy

import (
	"bytes"
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type androidToolOutput struct{ bytes.Buffer }

func (b *androidToolOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 8<<20 {
		return 0, ErrCommand
	}
	return b.Buffer.Write(p)
}

func fetchAndroid(ctx context.Context, j Job) (Artifact, error) {
	if !j.Device.Managed || !j.Device.Online || !validDevice(Android, j.Device.ID) || j.Authorize(true) != nil {
		return Artifact{}, ErrDenied
	}
	return j.Source.Fetch(ctx, Android, j.Channel, j.Device.Installed)
}

func installAndroidWith(j Job, a Artifact, adb, aapt func(...string) ([]byte, error)) (Receipt, error) {
	out, err := aapt("dump", "badging", a.Path)
	if err != nil {
		return Receipt{}, ErrUnsupported
	}
	minAPI, err := checkAPK(string(out), j.Channel.packageID(), a.Build)
	if err != nil {
		return Receipt{}, err
	}
	return (adbTarget{j, adb}).install(a, minAPI, func() bool {
		out, err := adb("devices", "-l")
		return err == nil && slices.ContainsFunc(adbDevices(string(out)), func(d Device) bool { return d.ID == j.Device.ID && d.Transport == j.Device.Transport && d.Online })
	})
}

func adbDevices(output string) []Device {
	var devices []Device
	counts := map[string]int{}
	for _, line := range strings.Split(output, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || !validDevice(Android, f[0]) || f[0] == "List" {
			continue
		}
		d := Device{Platform: Android, ID: f[0], Online: f[1] == "device"}
		counts[d.ID]++
		for _, part := range f[2:] {
			k, v, _ := strings.Cut(part, ":")
			switch k {
			case "model":
				d.Name = v
			case "transport_id":
				d.Transport = v
			}
		}
		devices = append(devices, d)
	}
	return slices.DeleteFunc(devices, func(d Device) bool { return counts[d.ID] != 1 || d.Transport == "" })
}

var codeRE = regexp.MustCompile(`^versionCode=(\d+)(?:\s|$)`)

func installedCode(output, pkg string) (int, error) {
	section, inside := false, false
	code := 0
	for _, line := range strings.Split(output, "\n") {
		v := strings.TrimSpace(line)
		if v == "Packages:" {
			section = true
			continue
		}
		if v != "" && v == line {
			section = false
		}
		if !section {
			continue
		}
		if strings.HasPrefix(v, "Package [") {
			inside = strings.HasPrefix(v, "Package ["+pkg+"] ")
			continue
		}
		if inside {
			if m := codeRE.FindStringSubmatch(v); m != nil {
				if code != 0 {
					return 0, ErrInvalid
				}
				code, _ = strconv.Atoi(m[1])
				if code <= 0 {
					return 0, ErrInvalid
				}
			}
		}
	}
	if code == 0 && inside {
		return 0, ErrInvalid
	}
	return code, nil
}

type adbTarget struct {
	job  Job
	exec func(...string) ([]byte, error)
}

func (a adbTarget) command(args ...string) (string, error) {
	d := a.job.Device
	if !validDevice(Android, d.ID) || d.Platform != Android || !d.Managed || !d.Online || len(args) == 0 || a.job.Authorize(args[0] == "install") != nil {
		return "", ErrDenied
	}
	out, e := a.exec(append([]string{"-s", d.ID}, args...)...)
	return strings.TrimSpace(string(out)), e
}

func (a adbTarget) version(pkg string) (int, error) {
	out, e := a.command("shell", "dumpsys", "package", pkg)
	if e != nil {
		return 0, e
	}
	code, e := installedCode(out, pkg)
	if e != nil || code != 0 {
		return code, e
	}
	list, e := a.command("shell", "pm", "list", "packages")
	if e != nil || !strings.HasPrefix(list, "package:") || slices.Contains(strings.Fields(list), "package:"+pkg) {
		return 0, ErrCommand
	}
	return 0, nil
}

func (target adbTarget) install(a Artifact, min int, connected func() bool) (Receipt, error) {
	var empty Receipt
	j := target.job
	pkg := j.Channel.packageID()
	code, e := target.version(pkg)
	if e != nil || code >= a.Build {
		return empty, e
	}
	abi, e := target.command("shell", "getprop", "ro.product.cpu.abilist")
	if e != nil || !slices.Contains(strings.Split(abi, ","), "arm64-v8a") {
		return empty, ErrUnsupported
	}
	sdk, e := target.command("shell", "getprop", "ro.build.version.sdk")
	n, parseErr := strconv.Atoi(sdk)
	if e != nil || parseErr != nil || n < min {
		return empty, ErrUnsupported
	}
	if !connected() {
		return empty, ErrOffline
	}
	result, e := target.command("install", "-r", a.Path)
	if e != nil || !slices.Contains(strings.Split(result, "\n"), "Success") {
		return empty, ErrCommand
	}
	if got, e := target.version(pkg); e != nil || got != a.Build {
		return empty, ErrCommand
	}
	return Receipt{Version: a.Version, AppID: pkg, Build: a.Build, SHA256: a.SHA256, VerifiedAt: j.Now()}, nil
}
