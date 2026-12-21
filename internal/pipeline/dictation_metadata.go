package pipeline

import (
	"context"
	"net"
	"net/url"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
)

func (c *Controller) dictationMetadata(ctx context.Context, settings domain.Settings) domain.CapsuleState {
	audioSource := "local"
	if c.deps.Audio != nil {
		if devices, err := c.deps.Audio.ListDevices(ctx); err == nil {
			for _, device := range devices {
				selected := settings.AudioDeviceID != "" && settings.AudioDeviceID == device.ID
				if selected || (settings.AudioDeviceID == "" && device.Default) {
					if device.Remote {
						audioSource = "lan"
					}
					break
				}
			}
		}
	}
	return c.remoteCapsuleMetadata(settings, audioSource)
}

func (c *Controller) remoteCapsuleMetadata(settings domain.Settings, audioSource string) domain.CapsuleState {
	if strings.TrimSpace(audioSource) == "" {
		audioSource = "local"
	}
	state := domain.CapsuleState{
		Language:    effectiveSTTLanguage(settings.STT),
		AudioSource: audioSource,
		STTRoute:    sttRouteForConfig(settings.STT),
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
	return state
}

func sttRouteForConfig(cfg domain.STTConfig) string {
	switch cfg.Provider {
	case domain.STTAppleSpeech, domain.STTSGLangOmni:
		return "local"
	case domain.STTOMLX:
		if endpoint, err := url.Parse(strings.TrimSpace(cfg.BaseURL)); err == nil && endpoint.Hostname() != "" {
			host := endpoint.Hostname()
			if !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback() {
				return "cloud"
			}
		}
		return "local"
	case domain.STTOpenAI:
		if endpoint, err := url.Parse(strings.TrimSpace(cfg.BaseURL)); err == nil {
			host := endpoint.Hostname()
			if strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback() {
				return "local"
			}
		}
	}
	return "cloud"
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
