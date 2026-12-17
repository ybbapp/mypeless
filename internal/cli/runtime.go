package cli

import (
	"context"
	"crypto/sha256"
	"fmt"
	"runtime"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
)

func summary(s settings, d Desktop) map[string]any {
	data := map[string]any{"desktopConnected": d.Controller != nil, "platform": runtime.GOOS, "arch": runtime.GOARCH,
		"sttProvider": lookup("stt.provider").read(&s), "llmProvider": llmProvider(&s), "autoPolish": s.AutoPolish,
		"syncEnabled": s.Sync.Enabled, "onboardingComplete": s.OnboardingComplete}
	if d.Controller != nil {
		snap := d.Controller.Snapshot()
		data["phase"] = snap.Capsule.Phase
		data["syncState"] = snap.Sync.State
		data["endpointPending"] = snap.Sync.EndpointPending
	}
	return data
}

func (c invocation) status(s settings, d Desktop) output {
	data := summary(s, d)
	var human strings.Builder
	fmt.Fprintln(&human, "Mypeless v"+c.version, "·", c.source)
	for _, k := range []string{"desktopConnected", "platform", "arch", "phase", "sttProvider", "llmProvider", "autoPolish", "syncEnabled", "syncState", "endpointPending", "onboardingComplete"} {
		if v, ok := data[k]; ok {
			fmt.Fprintf(&human, "%-22s %v\n", k, v)
		}
	}
	return c.result(data, human.String(), nil)
}

var permissionNames = []domain.Permission{domain.PermissionMicrophone, domain.PermissionAccessibility, domain.PermissionInputMonitoring, domain.PermissionSpeechRecognition, domain.PermissionScreenRecording}

func permissionStates(p domain.PermissionStatus) map[domain.Permission]domain.PermissionState {
	states := map[domain.Permission]domain.PermissionState{
		domain.PermissionMicrophone: p.Microphone, domain.PermissionAccessibility: p.Accessibility,
		domain.PermissionInputMonitoring: p.InputMonitoring, domain.PermissionSpeechRecognition: p.SpeechRecognition,
		domain.PermissionScreenRecording: p.ScreenRecording,
	}
	for key, value := range states {
		if value == domain.PermissionUnknown {
			states[key] = "unknown"
		}
	}
	return states
}

func (c invocation) permissions(ctx context.Context, d Desktop) output {
	if c.Name == "permissions open" {
		name := domain.Permission(c.args[0])
		if d.Controller.OpenPermissionSettings(ctx, name) != nil {
			return c.fail("permissions")
		}
		return c.result(map[string]any{"opened": name}, c.t("opened", name), nil)
	}
	p, err := d.Controller.CheckPermissions(ctx)
	if err != nil {
		return c.fail("permissions")
	}
	states := permissionStates(p)
	var human strings.Builder
	for _, name := range permissionNames {
		fmt.Fprintf(&human, "%-22s %s\n", name, states[name])
	}
	return c.result(states, human.String(), nil)
}

// Device names and raw UIDs can contain a person's name, serial number or
// network address. A stable opaque reference is sufficient for selection.
func deviceRef(id string) string {
	if id == "" {
		return "default"
	}
	hash := sha256.Sum256([]byte(id))
	return fmt.Sprintf("mic-%x", hash[:6])
}

type device struct {
	Ref      string `json:"ref"`
	Kind     string `json:"kind"`
	Default  bool   `json:"default"`
	Selected bool   `json:"selected"`
}

func deviceList(devices []domain.AudioDevice, selection string) []device {
	result := make([]device, 0, len(devices))
	for _, dev := range devices {
		kind := "physical"
		switch {
		case dev.Remote:
			kind = "phone"
		case dev.Continuity:
			kind = "continuity"
		case dev.Virtual:
			kind = "virtual"
		}
		selected := selection != "" && dev.ID == selection || selection == "" && dev.Default
		result = append(result, device{deviceRef(dev.ID), kind, dev.Default, selected})
	}
	return result
}
func (c invocation) devices(ctx context.Context, d Desktop) output {
	items, err := d.Controller.ListAudioDevices(ctx)
	if err != nil {
		return c.fail("devices")
	}
	list := deviceList(items, d.Controller.Snapshot().Settings.AudioDeviceID)
	var human strings.Builder
	fmt.Fprintln(&human, c.t("inputs", len(list)))
	for _, dev := range list {
		fmt.Fprintf(&human, "%s  %-12s  default=%v  selected=%v\n", dev.Ref, dev.Kind, dev.Default, dev.Selected)
	}
	return c.result(map[string]any{"devices": list}, human.String(), nil)
}
