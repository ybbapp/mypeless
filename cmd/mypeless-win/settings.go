package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
	"github.com/ybbapp/mypeless/internal/domain"
)

type endpoint struct {
	provider, address, model, resource, credential string
}

func speechEndpoint(cfg domain.STTConfig) endpoint {
	return endpoint{provider: string(cfg.Provider), address: cfg.BaseURL, model: cfg.Model, resource: cfg.ResourceID, credential: cfg.CredentialKey}
}

func polishEndpoint(cfg domain.LLMConfig) endpoint {
	return endpoint{provider: cfg.Provider, address: cfg.BaseURL, model: cfg.Model, credential: cfg.CredentialKey}
}

const openAIBase = "https://api.openai.com/v1"

var speechPresets = []endpoint{
	{provider: "openai", address: openAIBase},
	{provider: "custom", model: "whisper-1"},
	{provider: "deepgram", address: "https://api.deepgram.com"},
	{provider: "assemblyai", address: "https://api.assemblyai.com"},
	{provider: "aliyun", address: "https://dashscope.aliyuncs.com"},
	{provider: "volcengine", address: "https://openspeech.bytedance.com", model: "bigmodel", resource: "volc.seedasr.auc"},
}

func computePanel(ctx context.Context, host *computeHost) {
	status := ui.NewSignal(host.status())
	busy := ui.NewSignal(false)
	ui.Column().Style(style.Width(style.Fill), style.Gap(10)).Children(func() {
		ui.Text("AI 算力 / Compute").Style(style.FontWeight(style.Bold), style.FontSize(18))
		ui.Text(status.Get)
		speech := append([]endpoint(nil), speechPresets...)
		for i, p := range speech {
			if p.model == "" {
				speech[i].model = domain.DefaultSTTModel(domain.STTProvider(p.provider))
			}
		}
		var polish []endpoint
		for _, id := range []string{"openai", "ollama", "deepseek", "groq", "openrouter", "custom"} {
			cfg, _ := domain.LLMPreset(id)
			polish = append(polish, polishEndpoint(cfg))
		}
		ui.Text("语音识别 / STT · Whisper & cloud").Style(style.FontWeight(style.Bold))
		host.providerForm(ctx, speech, false, busy, status)
		ui.Text("AI 润色 / LLM").Style(style.FontWeight(style.Bold))
		host.providerForm(ctx, polish, true, busy, status)
	})
}

func (h *computeHost) status() string {
	s := h.ctrl.Snapshot().Settings
	speech := string(s.STT.Provider)
	if s.STT.CredentialKey == "" && !localAddress(s.STT.BaseURL) {
		speech = "待配置 / Set up"
	}
	polish := s.LLM.Provider
	if polish == "" {
		polish = "—"
	}
	if s.AutoPolish {
		polish += " · Auto"
	}
	return "STT · " + speech + "     LLM · " + polish
}

func (h *computeHost) current(polish bool) endpoint {
	s := h.ctrl.Snapshot().Settings
	if polish {
		return polishEndpoint(s.LLM)
	}
	return speechEndpoint(s.STT)
}

func (h *computeHost) providerForm(ctx context.Context, presets []endpoint, polish bool, busy *ui.Signal[bool], status *ui.Signal[string]) {
	view := ui.Current()
	var providers []string
	for _, preset := range presets {
		providers = append(providers, preset.provider)
	}
	section := "STT"
	if polish {
		section = "LLM"
	}
	currentDraft := func() endpoint {
		draft := h.current(polish)
		if !polish && draft.provider == "openai" && draft.address != openAIBase {
			draft.provider = "custom"
		}
		return draft
	}
	initial := currentDraft().provider
	if initial == "" {
		initial = providers[0]
	}
	provider := ui.NewSignal(initial)
	ui.Select(provider, providers).Label(section + " 提供商 / Provider").Disabled(busy.Get)
	ui.DynamicOn(provider.Get, func(id string) {
		draft := currentDraft()
		if draft.provider != id {
			for _, preset := range presets {
				if preset.provider == id {
					draft = preset
					break
				}
			}
		}
		field := func(label, value, hint string, password bool) *ui.Signal[string] {
			signal := ui.NewSignal(value)
			ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Text(label).Style(style.Width(95), style.FontSize(12))
				ui.TextInput(signal).Password(password).Placeholder(hint).Label(section + " " + label).Style(style.Grow(1)).Disabled(busy.Get)
			})
			return signal
		}
		address := field("地址 / URL", draft.address, "http://127.0.0.1:8000/v1", false)
		model := field("模型 / Model", draft.model, "", false)
		var resource *ui.Signal[string]
		if !polish && id == "volcengine" {
			resource = field("资源 / ID", draft.resource, "", false)
		}
		hint := ""
		if polish || id == "custom" || id == "openai" {
			hint = "本机可留空 / Optional locally"
		}
		if id == "volcengine" {
			hint = "API Key 或 AppID:Token"
		}
		if draft.credential != "" {
			hint = "留空保留 / Keep saved key"
		}
		key := field("API Key", "", hint, true)
		auto := ui.NewSignal(h.ctrl.Snapshot().Settings.AutoPolish)
		if polish {
			ui.Switch(auto, "自动润色 / Auto polish").Disabled(busy.Get)
		}
		result := ui.NewSignal("")
		save := func(test bool) {
			if busy.Peek() {
				return
			}
			next := endpoint{provider: id, address: strings.TrimSpace(address.Peek()), model: strings.TrimSpace(model.Peek())}
			if !polish && id == "custom" {
				next.provider = "openai"
			}
			if resource != nil {
				next.resource = strings.TrimSpace(resource.Peek())
			}
			secret, enabled := strings.TrimSpace(key.Peek()), auto.Peek()
			busy.Set(true)
			result.Set("处理中 / Working…")
			go func() {
				call, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()
				err := h.saveEndpoint(call, next, secret, polish, enabled)
				var testErr error
				if err == nil && test {
					s := h.ctrl.Snapshot().Settings
					if polish {
						testErr = h.ctrl.TestLLMConnection(call, s.LLM)
					} else {
						testErr = h.ctrl.TestSTTConnection(call, s.STT)
					}
				}
				view.Post(func() {
					if ctx.Err() != nil {
						return
					}
					busy.Set(false)
					if err != nil {
						if errors.Is(err, domain.ErrInvalidConfig) {
							result.Set("请检查地址、模型和密钥 / Check URL, model and key")
						} else {
							result.Set("保存失败 / Save failed")
						}
						return
					}
					key.Set("")
					status.Set(h.status())
					switch {
					case testErr != nil:
						result.Set("已保存，连接失败 / Saved, test failed")
					case test:
						result.Set("已保存，连接成功 / Saved, connected")
					default:
						result.Set("已保存 / Saved")
					}
				})
			}()
		}
		ui.Row().Style(style.Gap(8)).Children(func() {
			ui.Button("保存 / Save").Label(section + " 保存 / Save").Disabled(busy.Get).OnClick(func() { save(false) })
			ui.Button("保存并测试 / Save & test").Label(section + " 保存并测试 / Save & test").Disabled(busy.Get).OnClick(func() { save(true) })
		})
		ui.Text(result.Get)
	})
}

func localAddress(address string) bool {
	u, err := url.Parse(address)
	return err == nil && (strings.EqualFold(u.Hostname(), "localhost") || net.ParseIP(u.Hostname()).IsLoopback())
}

func (h *computeHost) saveEndpoint(ctx context.Context, next endpoint, secret string, polish, auto bool) error {
	u, err := url.Parse(next.address)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || next.model == "" {
		return domain.ErrInvalidConfig
	}
	prev := h.current(polish)
	next.credential = ""
	// Stage replacements separately so a failed SQLite write keeps the old key usable.
	switch {
	case secret != "":
		next.credential = "win.ai." + uuid.NewString()
		if err := h.ctrl.SetCredential(ctx, next.credential, []byte(secret)); err != nil {
			return err
		}
	case prev.provider == next.provider && prev.address == next.address:
		next.credential = prev.credential
	}
	if next.credential == "" && (!localAddress(next.address) || !polish && next.provider != "openai") {
		return domain.ErrInvalidConfig
	}
	err = h.ctrl.EditSettings(ctx, func(s *domain.Settings) error {
		if polish {
			s.LLM = domain.LLMConfig{Provider: next.provider, BaseURL: next.address, Model: next.model, CredentialKey: next.credential}
			s.AutoPolish = auto
		} else {
			s.STT = domain.STTConfig{Provider: domain.STTProvider(next.provider), BaseURL: next.address, Model: next.model, CredentialKey: next.credential, ResourceID: next.resource}
		}
		return nil
	})
	obsolete := prev.credential
	if err != nil {
		obsolete = next.credential
	}
	if prev.credential != next.credential && strings.HasPrefix(obsolete, "win.ai.") {
		if cleanupErr := h.ctrl.DeleteCredential(context.WithoutCancel(ctx), obsolete); cleanupErr != nil {
			log.Print("compute: unable to remove old credential")
		}
	}
	return err
}
