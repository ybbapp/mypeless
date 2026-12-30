package phonemic

import (
	"encoding/json"
	"errors"
	"slices"
	"unicode/utf8"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

const captionRunes = 1500

type CaptionUpdate struct {
	Type               string                   `json:"type"`
	Phase              string                   `json:"phase"`
	Mode               string                   `json:"mode,omitempty"`
	PartialText        string                   `json:"partialText,omitempty"`
	PolishedText       string                   `json:"polishedText,omitempty"`
	AIModel            string                   `json:"aiModel,omitempty"`
	AIProvider         string                   `json:"aiProvider,omitempty"`
	STTModel           string                   `json:"sttModel,omitempty"`
	AutoPolish         bool                     `json:"autoPolish,omitempty"`
	CanSkipPolish      bool                     `json:"canSkipPolish"`
	PreparedChunks     int                      `json:"preparedChunks,omitempty"`
	PreparedChunkPulse int                      `json:"preparedChunkPulse,omitempty"`
	Canvas             *domain.SubtitleCanvas   `json:"canvas,omitempty"`
	Telemetry          *domain.CaptionTelemetry `json:"telemetry,omitempty"`
}

func (s *Service) SendCaption(update CaptionUpdate) error {
	update.Type = "caption"
	update.PartialText = captionTail(update.PartialText)
	update.PolishedText = captionTail(update.PolishedText)
	s.captionMu.Lock()
	defer s.captionMu.Unlock()
	s.caption = update
	return s.broadcast(update)
}

func (s *Service) replayCaption(dc *webrtc.DataChannel, rejectedAction string) {
	s.captionMu.Lock()
	defer s.captionMu.Unlock()
	if s.caption.Phase != "" && slices.Contains(s.openChannels(), dc) {
		update := struct {
			CaptionUpdate
			RejectedAction string `json:"rejectedAction,omitempty"`
		}{s.caption, rejectedAction}
		data, _ := json.Marshal(update)
		_ = dc.SendText(string(data))
	}
}

func (s *Service) openChannels() []*webrtc.DataChannel {
	s.mu.Lock()
	defer s.mu.Unlock()
	var channels []*webrtc.DataChannel
	if s.room != nil {
		for _, current := range s.room.peers {
			if channelOpen(current.control) {
				channels = append(channels, current.control)
			}
		}
	}
	return channels
}

func (s *Service) broadcast(update any) error {
	data, err := json.Marshal(update)
	if err != nil {
		return err
	}
	for _, channel := range s.openChannels() {
		err = errors.Join(err, channel.SendText(string(data)))
	}
	return err
}

func captionTail(text string) string {
	start := len(text)
	for count := 0; count < captionRunes && start > 0; count++ {
		_, width := utf8.DecodeLastRuneInString(text[:start])
		start -= width
	}
	return text[start:]
}
