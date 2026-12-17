package stt

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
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
	Installed     bool                `json:"omlxInstalled"`
	Configured    bool                `json:"omlxConfigured"`
	Running       bool                `json:"omlxRunning"`
	Health        string              `json:"omlxHealth"`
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

func inventoryModel(info OMLXModelInfo) InventoryModel {
	m := InventoryModel{ID: info.ID, Capability: "unknown", State: "downloaded"}
	if info.Loaded {
		m.State = "loaded"
	}
	switch strings.ToLower(info.ModelType) {
	case "audio_stt", "whisper", "qwen3_asr", "sensevoice":
		m.Capability = "stt"
	case "llm", "vlm", "text", "llama", "qwen2", "qwen3", "mistral", "gemma":
		m.Capability = "llm"
	default:
		for _, r := range OMLXRecommendedModels() {
			if r.ID == info.ID || r.RepoID == info.ID {
				m.Capability = "stt"
			}
		}
	}
	return m
}

// MergeVerifiedModels consumes a desktop-owned snapshot of the managed server.
// A PID or port alone is insufficient to authorize an API request.
func (v *LocalInventory) MergeVerifiedModels(healthy bool, models []OMLXModelInfo) {
	v.Health = "unhealthy"
	if !healthy {
		return
	}
	v.Health = "healthy"
	v.Running = true
	v.Models = []InventoryModel{}
	for _, m := range models[:min(len(models), 256)] {
		if ValidModelID(m.ID) && len(m.ModelType) <= 64 {
			v.Models = append(v.Models, inventoryModel(m))
		}
	}
}

func (v *LocalInventory) scanModels(dir string) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer root.Close()
	f, err := root.Open(".")
	if err != nil {
		return
	}
	defer f.Close()
	entries, _ := f.ReadDir(256)
	for _, e := range entries {
		if !e.IsDir() || !ValidModelID(e.Name()) {
			continue
		}
		name := filepath.Join(e.Name(), "config.json")
		stat, err := root.Lstat(name)
		if err != nil || !stat.Mode().IsRegular() || stat.Size() > 256<<10 {
			continue
		}
		raw, err := root.ReadFile(name)
		var meta struct {
			Type string `json:"model_type"`
		}
		if err != nil || json.Unmarshal(raw, &meta) != nil || len(meta.Type) > 64 {
			continue
		}
		m := inventoryModel(OMLXModelInfo{ID: e.Name(), ModelType: meta.Type})
		m.State = "unknown"
		folder, err := root.Open(e.Name())
		if err != nil {
			continue
		}
		files, _ := folder.ReadDir(256)
		folder.Close()
		for _, file := range files {
			if strings.HasSuffix(file.Name(), ".safetensors") {
				if info, err := file.Info(); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
					m.State = "downloaded"
					break
				}
			}
		}
		v.Models = append(v.Models, m)
	}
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
		AppleLanguage: "auto", AppleOnDevice: "unknown", Health: "unknown",
		Models: []InventoryModel{}, Endpoints: []InventoryEndpoint{},
	}
	v.Installed, v.Configured = InspectManagedOMLX()
	home, _ := os.UserHomeDir()
	if filepath.IsAbs(home) {
		dir := filepath.Join(home, ".omlx", "models")
		if cfg, err := readManaged(home); err == nil {
			dir = cfg.ModelDir
			v.Running = (&OMLXManager{}).managedPID() > 0
		}
		v.scanModels(dir)
	}
	for _, r := range OMLXRecommendedModels() {
		v.Recommended = append(v.Recommended, InventoryModel{r.ID, "stt", "unknown", r.SizeLabel})
	}
	if s.STT.Provider == domain.STTOpenAI || s.STT.Provider == domain.STTOMLX {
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
