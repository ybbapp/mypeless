package stt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	volcBase     = "https://openspeech.bytedance.com"
	volcPrefix   = "/api/v3/auc/bigmodel"
	volcRoute    = "/recognize/flash"
	volcResource = "volc.bigasr.auc_turbo"
)

// Volcengine uses Doubao's synchronous recording-file recognition endpoint.
type Volcengine struct{ cloudEngine }

// NewVolcengine creates a Volcengine engine.
func NewVolcengine(secrets domain.SecretStore, opts ...Option) *Volcengine {
	return newVolcengine(secrets, resolveOptions(opts))
}

func newVolcengine(secrets domain.SecretStore, opts options) *Volcengine {
	return &Volcengine{cloudEngine{domain.STTVolcengine, "Volcengine", secrets, opts.client}}
}

type volcCredential struct {
	AppID       string `json:"appId"`
	AppIDSnake  string `json:"app_id"`
	AppKey      string `json:"appKey"`
	AppKeySnake string `json:"app_key"`
	Token       string `json:"accessToken"`
	TokenSnake  string `json:"access_token"`
	AccessKey   string `json:"accessKey"`
	AccessSnake string `json:"access_key"`
	APIKey      string `json:"apiKey"`
	APIKeySnake string `json:"api_key"`
}

func volcAuth(credential string) (http.Header, string, error) {
	invalid := fmt.Errorf("Volcengine: %w: expected a Speech API key or app ID and access token", domain.ErrInvalidConfig)
	var appID, token, key string
	if strings.HasPrefix(credential, "{") {
		var value volcCredential
		if err := json.Unmarshal([]byte(credential), &value); err != nil {
			return nil, "", invalid
		}
		appID = configValue(value.AppID, configValue(value.AppIDSnake, configValue(value.AppKey, strings.TrimSpace(value.AppKeySnake))))
		token = configValue(value.Token, configValue(value.TokenSnake, configValue(value.AccessKey, strings.TrimSpace(value.AccessSnake))))
		key = configValue(value.APIKey, strings.TrimSpace(value.APIKeySnake))
	} else if id, accessToken, found := strings.Cut(credential, ":"); found {
		appID, token = strings.TrimSpace(id), strings.TrimSpace(accessToken)
		if appID == "" || token == "" {
			return nil, "", invalid
		}
	} else {
		key = credential
	}
	headers := make(http.Header)
	switch {
	case key != "" && appID == "" && token == "":
		headers.Set("X-Api-Key", key)
		return headers, "mypeless", nil
	case appID != "" && token != "" && key == "":
		headers.Set("X-Api-App-Key", appID)
		headers.Set("X-Api-Access-Key", token)
		return headers, appID, nil
	default:
		return nil, "", invalid
	}
}

var volcLocales = map[string]string{
	"ar": "ar-SA", "bn": "bn-BD", "de": "de-DE", "el": "el-GR", "en": "en-US", "es": "es-MX",
	"fil": "fil-PH", "fr": "fr-FR", "id": "id-ID", "it": "it-IT", "ja": "ja-JP", "ko": "ko-KR",
	"ms": "ms-MY", "ne": "ne-NP", "nl": "nl-NL", "pl": "pl-PL", "pt": "pt-BR", "ro": "ro-RO",
	"ru": "ru-RU", "th": "th-TH", "tr": "tr-TR", "uk": "uk-UA", "vi": "vi-VN", "yue": "yue-CN", "zh": "zh-CN",
}

func volcLanguage(language string) string {
	language = strings.TrimSpace(language)
	primary := strings.ToLower(language)
	if primary == "multi" {
		return ""
	}
	return configValue(volcLocales[primary], language)
}

func (e *Volcengine) recognize(ctx context.Context, wav []byte, opts domain.TranscribeOptions) (domain.Transcription, error) {
	base, err := parseEndpoint(opts.Config.BaseURL, volcBase)
	if err != nil {
		return domain.Transcription{}, err
	}
	credential, err := e.credential(ctx, opts.Config, false)
	if err != nil {
		return domain.Transcription{}, err
	}
	headers, uid, err := volcAuth(credential)
	if err != nil {
		return domain.Transcription{}, err
	}
	requestID, err := uuid.NewRandom()
	if err != nil {
		return domain.Transcription{}, fmt.Errorf("Volcengine: could not generate request ID")
	}
	headers.Set("X-Api-Resource-Id", configValue(opts.Config.ResourceID, volcResource))
	headers.Set("X-Api-Request-Id", requestID.String())
	headers.Set("X-Api-Sequence", "-1")

	audio := map[string]any{"data": wav, "format": "wav", "rate": wavRate, "bits": 16, "channel": 1}
	if language := volcLanguage(opts.Config.Language); language != "" {
		audio["language"] = language
	}
	params := map[string]any{"model_name": configValue(opts.Config.Model, "bigmodel")}
	if terms := vocabulary(opts.Vocabulary); len(terms) > 0 {
		hotwords := make([]map[string]string, 0, len(terms))
		for _, term := range terms {
			hotwords = append(hotwords, map[string]string{"word": term})
		}
		contextJSON, _ := json.Marshal(map[string]any{"hotwords": hotwords})
		params["corpus"] = map[string]string{"context": string(contextJSON)}
	}
	payload, err := json.Marshal(map[string]any{
		"user":    map[string]string{"uid": uid},
		"audio":   audio,
		"request": params,
	})
	if err != nil {
		return domain.Transcription{}, fmt.Errorf("Volcengine: could not encode speech request")
	}
	endpoint := endpointAt(base, volcPrefix, volcRoute, volcRoute)
	resp, err := e.request(ctx, http.MethodPost, endpoint, headers, "application/json", bytes.NewReader(payload))
	if err != nil {
		return domain.Transcription{}, err
	}
	defer resp.Body.Close()
	switch resp.Header.Get("X-Api-Status-Code") {
	case "", "20000000":
	case "20000003":
		return domain.Transcription{}, domain.ErrNoSpeech
	default:
		return domain.Transcription{}, fmt.Errorf("Volcengine: speech service rejected the request")
	}
	var response struct {
		Result *struct {
			Text     string `json:"text"`
			Language string `json:"language"`
		} `json:"result"`
	}
	if err := e.decode(ctx, resp, &response); err != nil {
		return domain.Transcription{}, err
	}
	if response.Result == nil {
		return domain.Transcription{}, fmt.Errorf("Volcengine: missing recognition result")
	}
	return transcription(response.Result.Text, configValue(response.Result.Language, opts.Config.Language))
}

func (e *Volcengine) Transcribe(ctx context.Context, audio domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
	if err := ctx.Err(); err != nil {
		return domain.Transcription{}, err
	}
	wav, err := EncodeWAV(audio)
	if err != nil {
		return domain.Transcription{}, err
	}
	return e.recognize(ctx, wav, opts)
}

// TestConnection probes the configured resource with a second of generated silence.
func (e *Volcengine) TestConnection(ctx context.Context, config domain.STTConfig) error {
	_, err := e.recognize(ctx, newWAV(wavRate), domain.TranscribeOptions{Config: config})
	if err == domain.ErrNoSpeech {
		return nil
	}
	return err
}
