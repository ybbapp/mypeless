//go:build !darwin

package stt

import (
	"context"

	"github.com/ybbapp/mypeless/internal/domain"
)

func (*AppleSpeech) Transcribe(ctx context.Context, _ domain.AudioBuffer, _ domain.TranscribeOptions) (domain.Transcription, error) {
	return domain.Transcription{}, unavailableSpeech(ctx)
}

func (*AppleSpeech) TestConnection(ctx context.Context, _ domain.STTConfig) error {
	return unavailableSpeech(ctx)
}

func (*AppleSpeech) StartStream(ctx context.Context, _ domain.TranscribeOptions, _ func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
	return nil, unavailableSpeech(ctx)
}

func defaultSpeechHelperPath() string { return "" }

func unavailableSpeech(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errSpeechFrameworkUnavailable
}
