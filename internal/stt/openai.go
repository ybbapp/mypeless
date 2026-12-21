package stt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	openAIBase  = "https://api.openai.com/v1"
	openAIRoute = "/audio/transcriptions"
)

// OpenAI transcribes with OpenAI or a compatible audio endpoint.
type OpenAI struct{ cloudEngine }

// NewOpenAI creates an OpenAI-compatible engine.
func NewOpenAI(secrets domain.SecretStore, opts ...Option) *OpenAI {
	return newOpenAI(secrets, resolveOptions(opts))
}

func newOpenAI(secrets domain.SecretStore, opts options) *OpenAI {
	return &OpenAI{cloudEngine{domain.STTOpenAI, "OpenAI-compatible Whisper", secrets, opts.client}}
}

func (e *OpenAI) connection(ctx context.Context, config domain.STTConfig) (*url.URL, http.Header, error) {
	base, err := parseEndpoint(config.BaseURL, openAIBase)
	if err != nil {
		return nil, nil, err
	}
	optional := isLoopback(base)
	if config.ProviderID != "" {
		optional = !config.RequiresAPIKey
	}
	key, err := e.credential(ctx, config, optional)
	if err != nil {
		return nil, nil, err
	}
	if key == "" {
		return base, authHeader("", config), nil
	}
	return base, authHeader("Bearer "+key, config), nil
}

func (e *OpenAI) Transcribe(ctx context.Context, audio domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
	base, headers, err := e.connection(ctx, opts.Config)
	if err != nil {
		return domain.Transcription{}, err
	}
	wav, err := EncodeWAV(audio)
	if err != nil {
		return domain.Transcription{}, err
	}
	return e.transcribeWAV(ctx, endpointAt(base, "", openAIRoute, openAIRoute), headers, wav, opts)
}

func (e *OpenAI) transcribeWAV(ctx context.Context, endpoint *url.URL, headers http.Header, wav []byte, opts domain.TranscribeOptions) (domain.Transcription, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="file"; filename="speech.wav"`},
		"Content-Type":        {"audio/wav"},
	})
	if err != nil {
		return domain.Transcription{}, fmt.Errorf("OpenAI: could not encode audio form")
	}
	// All multipart writes target a bytes.Buffer.
	_, _ = part.Write(wav)
	_ = form.WriteField("model", configValue(opts.Config.Model, "whisper-1"))
	if len(opts.ContextualStrings) > 0 {
		_ = form.WriteField("prompt", strings.Join(opts.ContextualStrings, ", "))
	}
	_ = form.WriteField("response_format", "json")
	language := cloudLanguage(opts.Config)
	if lang := primaryLanguage(language); lang != "" {
		_ = form.WriteField("language", lang)
	}
	_ = form.Close()

	var result struct {
		Text     string `json:"text"`
		Language string `json:"language"`
	}
	resp, err := e.request(ctx, http.MethodPost, endpoint, headers, form.FormDataContentType(), &body)
	if err != nil {
		return domain.Transcription{}, err
	}
	defer resp.Body.Close()
	if err := e.decode(ctx, resp, &result); err != nil {
		return domain.Transcription{}, err
	}
	return transcription(result.Text, configValue(result.Language, language))
}

func (e *OpenAI) TestConnection(ctx context.Context, config domain.STTConfig) error {
	base, headers, err := e.connection(ctx, config)
	if err != nil {
		return err
	}
	err = e.jsonRequest(ctx, http.MethodGet, endpointAt(base, "", openAIRoute, configValue(config.ModelsEndpoint, "/models")), headers, nil, nil)
	var status *speechHTTPError
	if !errors.As(err, &status) || (status.status != http.StatusNotFound && status.status != http.StatusMethodNotAllowed && status.status != http.StatusNotImplemented) {
		return err
	}

	// Some compatible servers implement transcriptions without a models route.
	endpoint := endpointAt(base, "", openAIRoute, openAIRoute)
	_, err = e.transcribeWAV(ctx, endpoint, headers, newWAV(wavRate), domain.TranscribeOptions{Config: config})
	if errors.Is(err, domain.ErrNoSpeech) {
		return nil
	}
	return err
}
