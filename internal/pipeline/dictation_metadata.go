package pipeline

import (
	"context"
	"net"
	"net/url"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
)

func (c *Controller) dictationMetadata(ctx context.Context, settings domain.Settings) domain.CapsuleState {
	state := domain.CapsuleState{
		Language:    effectiveSTTLanguage(settings.STT),
		AudioSource: "local",
		STTRoute:    "cloud",
		STTModel:    sttModelName(settings.STT),
		AIModel:     effectiveLLMModel(settings.LLM),
		AIProvider:  strings.TrimSpace(settings.LLM.Provider),
	}
	if !c.llmConfigured(settings.LLM) {
		state.AIModel, state.AIProvider = "", ""
	} else if state.AIProvider == "" {
		if endpoint, err := url.Parse(strings.TrimSpace(settings.LLM.BaseURL)); err == nil {
			state.AIProvider = endpoint.Hostname()
		}
	}
	if devices, err := c.deps.Audio.ListDevices(ctx); err == nil {
		for _, device := range devices {
			selected := settings.AudioDeviceID != "" && settings.AudioDeviceID == device.ID
			if selected || (settings.AudioDeviceID == "" && device.Default) {
				if device.Remote {
					state.AudioSource = "lan"
				}
				break
			}
		}
	}
	switch settings.STT.Provider {
	case domain.STTAppleSpeech, domain.STTSGLangOmni:
		state.STTRoute = "local"
	case domain.STTOMLX:
		state.STTRoute = "local"
		if endpoint, err := url.Parse(strings.TrimSpace(settings.STT.BaseURL)); err == nil && endpoint.Hostname() != "" {
			host := endpoint.Hostname()
			if !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback() {
				state.STTRoute = "cloud"
			}
		}
	case domain.STTOpenAI:
		if endpoint, err := url.Parse(strings.TrimSpace(settings.STT.BaseURL)); err == nil {
			host := endpoint.Hostname()
			if strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback() {
				state.STTRoute = "local"
			}
		}
	}
	return state
}

func sttModelName(config domain.STTConfig) string {
	if config.Provider == domain.STTAppleSpeech {
		return "Apple Speech"
	}
	if model := strings.TrimSpace(config.Model); model != "" {
		return model
	}
	switch config.Provider {
	case domain.STTSGLangOmni, domain.STTOMLX:
		return "Qwen3-ASR-1.7B-4bit"
	case domain.STTOpenAI:
		return "whisper-1"
	}
	return ""
}

func effectiveSTTLanguage(config domain.STTConfig) string {
	if language := strings.TrimSpace(config.Language); language != "" {
		return language
	}
	return "auto"
}
