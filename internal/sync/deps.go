package sync

import (
	"context"
	"net"
	"net/url"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/stt"
)

func WithLocalEnvProbe(env domain.LocalEnvProbe) Option {
	return func(e *Engine) { e.env = env }
}

func DetectLocalDepGaps(settings domain.Settings, env domain.LocalEnvProbe) []domain.LocalDepGap {
	var gaps []domain.LocalDepGap
	checked := map[string]bool{}
	checkKey := func(provider, slot, address string) {
		parsed, _ := url.Parse(address)
		if slot == "" || checked[slot] {
			return
		}
		if parsed != nil && (parsed.Hostname() == "localhost" || net.ParseIP(parsed.Hostname()).IsLoopback()) {
			return
		}
		checked[slot] = true
		if !env.HasAPIKey(slot) {
			gaps = append(gaps, domain.LocalDepGap{Kind: domain.GapMissingAPIKey, Provider: provider, CredentialKey: slot, Action: "unlock_or_enter_key"})
		}
	}
	speech := settings.STT
	switch speech.Provider {
	case domain.STTSGLangOmni:
		os, arch := env.Platform()
		add := func(kind domain.LocalDepKind, action string) {
			gap := domain.LocalDepGap{Kind: kind, Provider: string(speech.Provider), Action: action}
			if ram := env.MemoryGB(); ram > 0 && ram < 12 && strings.Contains(strings.ToLower(speech.Model), "1.7b") {
				gap.SuggestedModel = "Qwen3-ASR-0.6B-4bit"
			}
			gaps = append(gaps, gap)
		}
		if os != "darwin" || arch != "arm64" {
			add(domain.GapOmniPlatform, "switch_provider")
		} else {
			if !env.HasOmniRuntime() {
				add(domain.GapOmniRuntime, "install_omni")
			}
			if !env.HasOmniModel(speech.Model) {
				add(domain.GapOmniModel, "download_model")
			}
		}
	case domain.STTOpenAI, domain.STTDeepgram, domain.STTAssemblyAI, domain.STTAliyun, domain.STTVolcengine:
		slot := speech.CredentialKey
		if slot == "" {
			slot = "stt." + string(speech.Provider)
		}
		checkKey(string(speech.Provider), slot, speech.BaseURL)
	}
	codexChecked := false
	for _, cfg := range append([]domain.LLMConfig{settings.LLM}, settings.LLM.Fallbacks...) {
		if cfg.IsCodex() {
			if !codexChecked && !env.CodexReady() {
				gaps = append(gaps, domain.LocalDepGap{Kind: domain.GapCodexCLI, Provider: "codex", Action: "install_or_login_codex"})
			}
			codexChecked = true
			continue
		}
		slot := cfg.CredentialKey
		if slot == "" && (cfg.Provider == "openai" || strings.HasPrefix(cfg.BaseURL, "https://")) {
			slot = "llm.api_key"
		}
		checkKey(cfg.Provider, slot, cfg.BaseURL)
	}
	return gaps
}

type hostProbe struct {
	ctx     context.Context
	secrets domain.SecretStore
	omni    *stt.OmniInstaller
}

func (p hostProbe) Platform() (string, string) { return runtime.GOOS, runtime.GOARCH }
func (p hostProbe) MemoryGB() int {
	if runtime.GOOS != "darwin" {
		return 0
	}
	data, _ := exec.CommandContext(p.ctx, "/usr/sbin/sysctl", "-n", "hw.memsize").Output()
	n, _ := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	return int(n >> 30)
}
func (p hostProbe) HasOmniRuntime() bool { return p.omni.RuntimeInstalled() }
func (p hostProbe) HasOmniModel(model string) bool {
	if model == "" {
		model = p.omni.RecommendedModel()
	}
	_, ok := p.omni.ResolveModel(model)
	return ok
}
func (p hostProbe) CodexReady() bool {
	ctx, cancel := context.WithTimeout(p.ctx, 3*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "codex", "login", "status").Run() == nil
}
func (p hostProbe) HasAPIKey(slot string) bool {
	if p.secrets == nil {
		return false
	}
	key, err := p.secrets.Get(p.ctx, slot)
	return err == nil && len(key) > 0
}
