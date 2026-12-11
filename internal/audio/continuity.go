package audio

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

// ContinuityDeviceStatus describes the readiness of a discovered Apple mobile
// device for Continuity microphone input.
type ContinuityDeviceStatus string

const (
	ContinuityReady        ContinuityDeviceStatus = "ready"
	ContinuityUSBConnected ContinuityDeviceStatus = "usb_connected"
	ContinuityCameraOnly   ContinuityDeviceStatus = "camera_only"
	ContinuityKnownNearby  ContinuityDeviceStatus = "known_nearby"
)

// ContinuityDevice represents an iPhone or iPad found during a scan.
type ContinuityDevice struct {
	ID        string
	Name      string
	Model     string
	Status    ContinuityDeviceStatus
	Transport string // "continuity", "usb", "bluetooth"
	Connected bool
	Suspended bool
}

// ContinuityScanReport summarizes real-time macOS prerequisites and discovered
// Continuity / nearby Apple devices.
type ContinuityScanReport struct {
	ScannedAt        time.Time
	BluetoothOn      *bool
	WiFiOn           *bool
	PhysicalMicCount int
	VirtualMicCount  int
	Devices          []ContinuityDevice
}

// HasReadyContinuity reports whether at least one Continuity microphone is
// immediately selectable for audio capture.
func (r ContinuityScanReport) HasReadyContinuity() bool {
	for _, d := range r.Devices {
		if d.Status == ContinuityReady {
			return true
		}
	}
	return false
}

// ScanContinuityDevices actively probes macOS AVFoundation, CoreAudio,
// system_profiler Bluetooth, CoreWLAN, and USB for Continuity iPhone/iPad
// devices and wireless prerequisites without triggering permission prompts.
func ScanContinuityDevices(ctx context.Context) (ContinuityScanReport, error) {
	return scanContinuityDevices(ctx)
}

func statusPriority(s ContinuityDeviceStatus) int {
	switch s {
	case ContinuityReady:
		return 0
	case ContinuityUSBConnected:
		return 1
	case ContinuityCameraOnly:
		return 2
	case ContinuityKnownNearby:
		return 3
	default:
		return 4
	}
}

func normalizeDeviceNameKey(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	for _, suffix := range []string{
		"的麦克风", " microphone", " mic", "的相机", " camera",
	} {
		s = strings.TrimSuffix(s, suffix)
	}
	s = strings.Trim(s, `“”"' `)
	return s
}

func mergeContinuityReport(
	now time.Time,
	btOn, wifiOn *bool,
	coreAudioDevs []domain.AudioDevice,
	avAudio []ContinuityDevice,
	avVideo []ContinuityDevice,
	usbDevs []ContinuityDevice,
	btDevs []ContinuityDevice,
) ContinuityScanReport {
	report := ContinuityScanReport{
		ScannedAt:   now,
		BluetoothOn: btOn,
		WiFiOn:      wifiOn,
	}

	byKey := make(map[string]ContinuityDevice)
	addOrPromote := func(d ContinuityDevice) {
		name := strings.TrimSpace(d.Name)
		if name == "" {
			return
		}
		d.Name = name
		key := normalizeDeviceNameKey(name)
		if key == "" {
			key = strings.ToLower(d.ID)
		}
		if existing, ok := byKey[key]; ok {
			// Keep the higher-priority status; enrich missing ID/model metadata.
			if statusPriority(d.Status) < statusPriority(existing.Status) {
				if d.Model == "" {
					d.Model = existing.Model
				}
				byKey[key] = d
			} else {
				if existing.ID == "" && d.ID != "" {
					existing.ID = d.ID
				}
				if existing.Model == "" && d.Model != "" {
					existing.Model = d.Model
				}
				if d.Connected {
					existing.Connected = true
				}
				byKey[key] = existing
			}
			return
		}
		byKey[key] = d
	}

	for _, dev := range coreAudioDevs {
		if dev.Virtual {
			report.VirtualMicCount++
		} else {
			report.PhysicalMicCount++
		}
		if dev.Continuity {
			addOrPromote(ContinuityDevice{
				ID:        dev.ID,
				Name:      dev.Name,
				Model:     "iPhone Mic",
				Status:    ContinuityReady,
				Transport: "continuity",
				Connected: true,
			})
		}
	}

	for _, d := range avAudio {
		addOrPromote(d)
	}
	for _, d := range usbDevs {
		addOrPromote(d)
	}
	for _, d := range avVideo {
		addOrPromote(d)
	}
	for _, d := range btDevs {
		addOrPromote(d)
	}

	out := make([]ContinuityDevice, 0, len(byKey))
	for _, d := range byKey {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool {
		pi, pj := statusPriority(out[i].Status), statusPriority(out[j].Status)
		if pi != pj {
			return pi < pj
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	report.Devices = out
	return report
}

func isAppleMobileName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "iphone") || strings.Contains(lower, "ipad")
}

func parseIORegUSBAppleDevices(raw string) []ContinuityDevice {
	var out []ContinuityDevice
	seen := make(map[string]bool)
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.Contains(trimmed, `"USB Product Name"`) && !strings.Contains(trimmed, `"kUSBProductString"`) {
			continue
		}
		idx := strings.Index(trimmed, "=")
		if idx < 0 {
			continue
		}
		val := strings.TrimSpace(trimmed[idx+1:])
		val = strings.Trim(val, `"`)
		if !isAppleMobileName(val) {
			continue
		}
		key := strings.ToLower(val)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, ContinuityDevice{
			ID:        "usb:" + val,
			Name:      val,
			Model:     val,
			Status:    ContinuityUSBConnected,
			Transport: "usb",
			Connected: true,
		})
	}
	return out
}

type spBluetoothPayload struct {
	Data []spBluetoothEntry `json:"SPBluetoothDataType"`
}

type spBluetoothEntry struct {
	Controller   *spBluetoothController          `json:"controller_properties"`
	Connected    []map[string]spBluetoothDevInfo `json:"device_connected"`
	NotConnected []map[string]spBluetoothDevInfo `json:"device_not_connected"`
}

type spBluetoothController struct {
	State string `json:"controller_state"`
}

type spBluetoothDevInfo struct {
	Address string `json:"device_address"`
	RSSI    string `json:"device_rssi"`
}

func parseSystemProfilerBluetooth(raw []byte) (*bool, []ContinuityDevice) {
	var payload spBluetoothPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, nil
	}
	var btOn *bool
	var out []ContinuityDevice
	seen := make(map[string]bool)

	collect := func(groups []map[string]spBluetoothDevInfo, connected bool) {
		for _, group := range groups {
			for name, info := range group {
				trimmed := strings.TrimSpace(name)
				if !isAppleMobileName(trimmed) {
					continue
				}
				key := strings.ToLower(trimmed)
				if seen[key] {
					continue
				}
				seen[key] = true
				model := "iPhone"
				if strings.Contains(key, "ipad") {
					model = "iPad"
				}
				id := "bt:" + strings.TrimSpace(info.Address)
				if id == "bt:" {
					id = "bt:" + trimmed
				}
				out = append(out, ContinuityDevice{
					ID:        id,
					Name:      trimmed,
					Model:     model,
					Status:    ContinuityKnownNearby,
					Transport: "bluetooth",
					Connected: connected,
				})
			}
		}
	}

	for _, entry := range payload.Data {
		if entry.Controller != nil && btOn == nil {
			switch strings.ToLower(strings.TrimSpace(entry.Controller.State)) {
			case "attrib_on", "on":
				on := true
				btOn = &on
			case "attrib_off", "off":
				on := false
				btOn = &on
			}
		}
		collect(entry.Connected, true)
		collect(entry.NotConnected, false)
	}
	return btOn, out
}
