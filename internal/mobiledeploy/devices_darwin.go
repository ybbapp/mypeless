//go:build darwin && !ios

package mobiledeploy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func deviceJSON(ctx context.Context, dest any, args ...string) error {
	args = append([]string{"devicectl"}, args...)
	dir, e := os.MkdirTemp("", "devices-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	result := filepath.Join(dir, "result.json")
	if _, e = run(ctx, xcrun, append(args, "--json-output", result)...); e != nil {
		return e
	}
	info, e := os.Lstat(result)
	if e != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
		return ErrCommand
	}
	raw, e := os.ReadFile(result)
	if e != nil || json.Unmarshal(raw, dest) != nil {
		return ErrCommand
	}
	return nil
}

func iosDevices(ctx context.Context) ([]Device, error) {
	var data struct {
		Result struct {
			Devices []struct {
				Identifier           string
				HardwareProperties   struct{ UDID, Platform string }
				DeviceProperties     struct{ Name, OSVersionNumber, CompanionIdentifier string }
				ConnectionProperties struct{ TunnelState, PairingState string }
			}
		}
	}
	if e := deviceJSON(ctx, &data, "list", "devices"); e != nil {
		return nil, e
	}
	counts := map[string]int{}
	for _, d := range data.Result.Devices {
		counts[d.HardwareProperties.UDID]++
		counts[d.Identifier]++
	}
	var devices []Device
	for _, d := range data.Result.Devices {
		h := d.HardwareProperties
		props := d.DeviceProperties
		conn := d.ConnectionProperties
		if !validDevice(IOS, h.UDID) || !serial.MatchString(d.Identifier) || counts[h.UDID] != 1 || counts[d.Identifier] != 1 {
			continue
		}
		role := "phone"
		if strings.EqualFold(h.Platform, "watchOS") {
			role = "watch"
		} else if !strings.EqualFold(h.Platform, "iOS") {
			continue
		}
		online := conn.PairingState == "paired" && (conn.TunnelState == "connected" || conn.TunnelState == "disconnected")
		devices = append(devices, Device{Platform: IOS, Role: role, ID: h.UDID, Name: props.Name, Transport: d.Identifier, OSVersion: props.OSVersionNumber, PairedPhoneID: props.CompanionIdentifier, Online: online})
	}
	return devices, nil
}

func installedIOS(ctx context.Context, j Job, id string) (string, int, error) {
	var data struct {
		Result struct {
			Apps []struct{ BundleIdentifier, Version, BundleVersion, BuildVersion string }
		}
	}
	if j.Authorize(false) != nil {
		return "", 0, ErrDenied
	}
	if e := deviceJSON(ctx, &data, "device", "info", "apps", "--device", j.Device.Transport, "--bundle-id", id); e != nil || data.Result.Apps == nil {
		return "", 0, ErrCommand
	}
	if len(data.Result.Apps) == 0 {
		return "", 0, nil
	}
	app := data.Result.Apps[0]
	if app.BundleVersion == "" {
		app.BundleVersion = app.BuildVersion
	}
	n, e := strconv.Atoi(app.BundleVersion)
	if len(data.Result.Apps) != 1 || app.BundleIdentifier != id || e != nil || n <= 0 {
		return "", 0, ErrCommand
	}
	return app.Version, n, nil
}
