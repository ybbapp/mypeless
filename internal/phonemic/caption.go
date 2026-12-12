package phonemic

import (
	"encoding/json"
	"unicode/utf8"

	"github.com/pion/webrtc/v4"
)

const captionRunes = 1500

type CaptionUpdate struct {
	Type          string `json:"type"`
	Phase         string `json:"phase"`
	Mode          string `json:"mode,omitempty"`
	PartialText   string `json:"partialText,omitempty"`
	PolishedText  string `json:"polishedText,omitempty"`
	AIModel       string `json:"aiModel,omitempty"`
	AIProvider    string `json:"aiProvider,omitempty"`
	STTModel      string `json:"sttModel,omitempty"`
	AutoPolish    bool   `json:"autoPolish,omitempty"`
	CanSkipPolish bool   `json:"canSkipPolish,omitempty"`
}

func (s *Service) SendCaption(update CaptionUpdate) error {
	update.Type = "caption"
	update.PartialText = captionTail(update.PartialText)
	update.PolishedText = captionTail(update.PolishedText)
	s.captionMu.Lock()
	defer s.captionMu.Unlock()
	s.caption = update
	if dc := s.openCaptionChannel(); dc != nil {
		return sendCaption(dc, update)
	}
	return nil
}

func (s *Service) replayCaption(dc *webrtc.DataChannel) {
	s.captionMu.Lock()
	defer s.captionMu.Unlock()
	if s.caption.Phase != "" && s.caption.Phase != "idle" && s.openCaptionChannel() == dc {
		_ = sendCaption(dc, s.caption)
	}
}

func (s *Service) openCaptionChannel() *webrtc.DataChannel {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.room != nil && s.room.peer != nil {
		dc := s.room.peer.control
		if dc != nil && dc.ReadyState() == webrtc.DataChannelStateOpen {
			return dc
		}
	}
	return nil
}

func sendCaption(dc *webrtc.DataChannel, update CaptionUpdate) error {
	data, err := json.Marshal(update)
	if err != nil {
		return err
	}
	return dc.SendText(string(data))
}

func captionTail(text string) string {
	start := len(text)
	for count := 0; count < captionRunes && start > 0; count++ {
		_, width := utf8.DecodeLastRuneInString(text[:start])
		start -= width
	}
	return text[start:]
}
