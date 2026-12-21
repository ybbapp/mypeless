package stt

import (
	"context"
	"net"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type InventoryModel struct {
	ID         string `json:"id"`
	Capability string `json:"capability"`
	State      string `json:"state"`
	Size       string `json:"size,omitempty"`
}

type InventoryEndpoint struct {
	Service string `json:"service"`
	Kind    string `json:"kind"`
	Target  string `json:"target"`
	Model   string `json:"model,omitempty"`
}

type LocalInventory struct {
	OSMajor       int                 `json:"osMajor"`
	Architecture  string              `json:"architecture"`
	Memory        string              `json:"memoryGiB"`
	FreeSpace     string              `json:"freeGiB"`
	AppleLanguage string              `json:"appleLanguage"`
	AppleOnDevice string              `json:"appleOnDevice"`
	Models        []InventoryModel    `json:"models"`
	Recommended   []InventoryModel    `json:"recommended"`
	Endpoints     []InventoryEndpoint `json:"endpoints"`
}

var modelPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*(/[a-zA-Z0-9][a-zA-Z0-9_.-]*)?(:[a-zA-Z0-9][a-zA-Z0-9_.-]*)?$`)

func ValidModelID(id string) bool {
	if len(id) > 128 || strings.Contains(id, "..") || !modelPattern.MatchString(id) {
		return false
	}
	for _, part := range strings.FieldsFunc(strings.ToLower(id), func(r rune) bool { return r == '/' || r == ':' }) {
		if strings.HasPrefix(part, "sk-") || strings.HasPrefix(part, "hf_") {
			return false
		}
	}
	return true
}

func (v *LocalInventory) addEndpoint(service, kind, raw, model string) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return
	}
	target := "remote"
	if net.ParseIP(u.Hostname()).IsLoopback() || strings.EqualFold(u.Hostname(), "localhost") {
		target = "loopback"
	}
	if !ValidModelID(model) {
		model = ""
	}
	v.Endpoints = append(v.Endpoints, InventoryEndpoint{service, kind, target, model})
}

// InspectLocalInventory never initializes managed settings, starts a process
// for inference, contacts an endpoint, or consults the Keychain.
func InspectLocalInventory(ctx context.Context, s domain.Settings) LocalInventory {
	v := inspectModels(s)
	v.inspectSystem(ctx, s.STT)
	return v
}

func inspectModels(s domain.Settings) LocalInventory {
	v := LocalInventory{
		Architecture: runtime.GOARCH, Memory: "unknown", FreeSpace: "unknown",
		AppleLanguage: "auto", AppleOnDevice: "unknown",
		Models: []InventoryModel{}, Endpoints: []InventoryEndpoint{},
	}
	if domain.OmniSupported() {
		for _, m := range NewOmniInstaller().ScanModels() {
			item := InventoryModel{ID: m.Spec.ID, Capability: "stt", State: "unknown"}
			if m.Installed {
				item.State = "downloaded"
				v.Models = append(v.Models, item)
			}
			v.Recommended = append(v.Recommended, item)
		}
	}
	if s.STT.Provider == domain.STTOpenAI {
		v.addEndpoint("stt", "compatible", s.STT.BaseURL, s.STT.Model)
	}
	kind := "compatible"
	if s.LLM.Provider == "ollama" {
		kind = "ollama"
	}
	v.addEndpoint("llm", kind, s.LLM.BaseURL, configValue(s.LLM.Model, s.LLM.CachedModel))
	return v
}

func (v *LocalInventory) inspectSystem(ctx context.Context, cfg domain.STTConfig) {
	home, _ := os.UserHomeDir()
	locale := appleRecognitionLocale(cfg)
	if locale != "" && regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z]{2,4})?$`).MatchString(locale) {
		v.AppleLanguage = locale
	}
	if runtime.GOOS == "darwin" {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		read := func(path string, args ...string) string {
			cmd := exec.CommandContext(ctx, path, args...)
			cmd.Env = []string{"LC_ALL=C"}
			b, _ := cmd.Output()
			return strings.TrimSpace(string(b))
		}
		major, _, _ := strings.Cut(read("/usr/bin/sw_vers", "-productVersion"), ".")
		v.OSMajor, _ = strconv.Atoi(major)
		v.Memory = capacityTier(read("/usr/sbin/sysctl", "-n", "hw.memsize"), 1<<30)
		lines := strings.Split(read("/bin/df", "-Pk", home), "\n")
		if len(lines) == 2 {
			if cols := strings.Fields(lines[1]); len(cols) >= 4 {
				v.FreeSpace = capacityTier(cols[3], 1<<20)
			}
		}
		err := NewAppleSpeech().TestConnection(ctx, domain.STTConfig{Language: v.AppleLanguage, RequireOnDevice: true})
		switch err {
		case nil:
			v.AppleOnDevice = "available"
		case ErrOnDeviceUnavailable, errSpeechLocaleUnavailable:
			v.AppleOnDevice = "unavailable"
		}
	}
}

func capacityTier(raw string, unit uint64) string {
	n, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return "unknown"
	}
	if n/unit < 8 {
		return "<8"
	}
	if n/unit < 16 {
		return "8-15"
	}
	if n/unit < 32 {
		return "16-31"
	}
	return "32+"
}

// LocalModels reads the same on-disk inventory used by setup inventory.
func LocalModels(s domain.Settings) []InventoryModel { return inspectModels(s).Models }
