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
	case domain.STTAppleSpeech:
		state.STTRoute = "local"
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

func effectiveSTTLanguage(config domain.STTConfig) string {
	if language := strings.TrimSpace(config.Language); language != "" {
		return language
	}
	return "auto"
}
