package stt

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
)

const aliyunRoute = "/services/aigc/multimodal-generation/generation"

// Aliyun uses DashScope's synchronous Qwen3-ASR endpoint.
type Aliyun struct{ cloudEngine }

// NewAliyun creates an Aliyun engine.
func NewAliyun(secrets domain.SecretStore, opts ...Option) *Aliyun {
	return newAliyun(secrets, resolveOptions(opts))
}

func newAliyun(secrets domain.SecretStore, opts options) *Aliyun {
	return &Aliyun{cloudEngine{domain.STTAliyun, "Aliyun Qwen3-ASR", secrets, opts.client}}
}

func aliyunBase(region string) string {
	switch strings.ToLower(strings.TrimSpace(region)) {
	case "ap-southeast-1", "international":
		return "https://dashscope-intl.aliyuncs.com"
	default:
		return "https://dashscope.aliyuncs.com"
	}
}

type dashScopeContent struct {
	Audio string `json:"audio,omitempty"`
	Text  string `json:"text,omitempty"`
}

type dashScopeMessage struct {
	Role    string             `json:"role"`
	Content []dashScopeContent `json:"content"`
}

func (e *Aliyun) recognize(ctx context.Context, wav []byte, opts domain.TranscribeOptions) (domain.Transcription, error) {
	base, err := parseEndpoint(opts.Config.BaseURL, aliyunBase(opts.Config.Region))
	if err != nil {
		return domain.Transcription{}, err
	}
	key, err := e.credential(ctx, opts.Config, false)
	if err != nil {
		return domain.Transcription{}, err
	}
	messages := make([]dashScopeMessage, 0, 2)
	if terms := vocabulary(opts.Vocabulary); len(terms) > 0 {
		messages = append(messages, dashScopeMessage{
			Role:    "system",
			Content: []dashScopeContent{{Text: "Glossary: " + strings.Join(terms, ", ")}},
		})
	}
	messages = append(messages, dashScopeMessage{
		Role:    "user",
		Content: []dashScopeContent{{Audio: "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(wav)}},
	})
	asrOptions := map[string]any{"enable_itn": true}
	if lang := primaryLanguage(opts.Config.Language); lang != "" {
		asrOptions["language"] = lang
	}
	request := map[string]any{
		"model":      configValue(opts.Config.Model, "qwen3-asr-flash"),
		"input":      map[string]any{"messages": messages},
		"parameters": map[string]any{"asr_options": asrOptions},
	}
	var result struct {
		Code   string `json:"code"`
		Output *struct {
			Choices []struct {
				Message struct {
					Content     []dashScopeContent `json:"content"`
					Annotations []struct {
						Language string `json:"language"`
					} `json:"annotations"`
				} `json:"message"`
			} `json:"choices"`
		} `json:"output"`
	}
	endpoint := endpointAt(base, "/api/v1", aliyunRoute, aliyunRoute)
	if err := e.jsonRequest(ctx, http.MethodPost, endpoint, authHeader("Bearer "+key), request, &result); err != nil {
		return domain.Transcription{}, err
	}
	if result.Code != "" || result.Output == nil {
		return domain.Transcription{}, fmt.Errorf("Aliyun Qwen3-ASR: speech service rejected the request")
	}
	if len(result.Output.Choices) == 0 {
		return domain.Transcription{}, domain.ErrNoSpeech
	}
	message := result.Output.Choices[0].Message
	var text strings.Builder
	for _, part := range message.Content {
		text.WriteString(part.Text)
	}
	language := opts.Config.Language
	for _, annotation := range message.Annotations {
		language = configValue(annotation.Language, language)
	}
	return transcription(text.String(), language)
}

func (e *Aliyun) Transcribe(ctx context.Context, audio domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
	if err := ctx.Err(); err != nil {
		return domain.Transcription{}, err
	}
	wav, err := EncodeWAV(audio)
	if err != nil {
		return domain.Transcription{}, err
	}
	return e.recognize(ctx, wav, opts)
}

// TestConnection probes the configured model with a second of generated silence.
func (e *Aliyun) TestConnection(ctx context.Context, config domain.STTConfig) error {
	_, err := e.recognize(ctx, newWAV(wavRate), domain.TranscribeOptions{Config: config})
	if err == domain.ErrNoSpeech {
		return nil
	}
	return err
}
