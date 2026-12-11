package stt

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
)

const deepgramBase = "https://api.deepgram.com"

// Deepgram uses the prerecorded speech recognition API.
type Deepgram struct{ cloudEngine }

// NewDeepgram creates a Deepgram engine.
func NewDeepgram(secrets domain.SecretStore, opts ...Option) *Deepgram {
	return newDeepgram(secrets, resolveOptions(opts))
}

func newDeepgram(secrets domain.SecretStore, opts options) *Deepgram {
	return &Deepgram{cloudEngine{domain.STTDeepgram, "Deepgram Nova-3", secrets, opts.client}}
}

func (e *Deepgram) connection(ctx context.Context, config domain.STTConfig, route string) (*url.URL, http.Header, error) {
	base, err := parseEndpoint(config.BaseURL, deepgramBase)
	if err != nil {
		return nil, nil, err
	}
	key, err := e.credential(ctx, config, false)
	if err != nil {
		return nil, nil, err
	}
	return endpointAt(base, "/v1", "/listen", route), authHeader("Token " + key), nil
}

func (e *Deepgram) Transcribe(ctx context.Context, audio domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
	endpoint, headers, err := e.connection(ctx, opts.Config, "/listen")
	if err != nil {
		return domain.Transcription{}, err
	}
	wav, err := EncodeWAV(audio)
	if err != nil {
		return domain.Transcription{}, err
	}
	model := configValue(opts.Config.Model, "nova-3")
	query := endpoint.Query()
	query.Set("model", model)
	query.Set("smart_format", "true")
	query.Set("punctuate", "true")
	query.Del("language")
	query.Del("detect_language")
	if language := strings.TrimSpace(opts.Config.Language); language != "" {
		query.Set("language", language)
	} else {
		query.Set("detect_language", "true")
	}
	hint := "keywords"
	if strings.HasPrefix(model, "nova-3") {
		hint = "keyterm"
	}
	for _, term := range vocabulary(opts.Vocabulary) {
		query.Add(hint, term)
	}
	endpoint.RawQuery = query.Encode()

	resp, err := e.request(ctx, http.MethodPost, endpoint, headers, "audio/wav", bytes.NewReader(wav))
	if err != nil {
		return domain.Transcription{}, err
	}
	defer resp.Body.Close()
	var result struct {
		Results struct {
			Channels []struct {
				DetectedLanguage string `json:"detected_language"`
				Alternatives     []struct {
					Transcript string `json:"transcript"`
				} `json:"alternatives"`
			} `json:"channels"`
		} `json:"results"`
	}
	if err := e.decode(ctx, resp, &result); err != nil {
		return domain.Transcription{}, err
	}
	if len(result.Results.Channels) == 0 || len(result.Results.Channels[0].Alternatives) == 0 {
		return domain.Transcription{}, domain.ErrNoSpeech
	}
	channel := result.Results.Channels[0]
	return transcription(channel.Alternatives[0].Transcript, configValue(channel.DetectedLanguage, opts.Config.Language))
}

func (e *Deepgram) TestConnection(ctx context.Context, config domain.STTConfig) error {
	endpoint, headers, err := e.connection(ctx, config, "/projects")
	if err != nil {
		return err
	}
	return e.jsonRequest(ctx, http.MethodGet, endpoint, headers, nil, nil)
}
