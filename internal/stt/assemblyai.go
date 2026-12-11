package stt

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

const assemblyBase = "https://api.assemblyai.com"

var assemblyJobID = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// AssemblyAI uploads audio and waits for the resulting transcript job.
type AssemblyAI struct {
	cloudEngine
	pollInterval time.Duration
}

// NewAssemblyAI creates an AssemblyAI engine.
func NewAssemblyAI(secrets domain.SecretStore, opts ...Option) *AssemblyAI {
	return newAssemblyAI(secrets, resolveOptions(opts))
}

func newAssemblyAI(secrets domain.SecretStore, opts options) *AssemblyAI {
	return &AssemblyAI{
		cloudEngine:  cloudEngine{domain.STTAssemblyAI, "AssemblyAI", secrets, opts.client},
		pollInterval: opts.pollInterval,
	}
}

func assemblyEndpoint(base *url.URL, route string) *url.URL {
	if strings.HasSuffix(strings.TrimRight(base.Path, "/"), "/upload") {
		return endpointAt(base, "/v2", "/upload", route)
	}
	return endpointAt(base, "/v2", "/transcript", route)
}

func (e *AssemblyAI) connection(ctx context.Context, config domain.STTConfig) (*url.URL, http.Header, error) {
	base, err := parseEndpoint(config.BaseURL, assemblyBase)
	if err != nil {
		return nil, nil, err
	}
	key, err := e.credential(ctx, config, false)
	if err != nil {
		return nil, nil, err
	}
	return base, authHeader(key), nil
}

type assemblyTranscript struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Text     string `json:"text"`
	Language string `json:"language_code"`
}

func (e *AssemblyAI) Transcribe(ctx context.Context, audio domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
	base, headers, err := e.connection(ctx, opts.Config)
	if err != nil {
		return domain.Transcription{}, err
	}
	wav, err := EncodeWAV(audio)
	if err != nil {
		return domain.Transcription{}, err
	}
	uploadURL, err := e.upload(ctx, base, headers, wav)
	if err != nil {
		return domain.Transcription{}, err
	}
	language := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(opts.Config.Language), "-", "_"))
	job := struct {
		AudioURL          string   `json:"audio_url"`
		SpeechModels      []string `json:"speech_models"`
		LanguageCode      string   `json:"language_code,omitempty"`
		LanguageDetection bool     `json:"language_detection,omitempty"`
		WordBoost         []string `json:"word_boost,omitempty"`
		KeytermsPrompt    []string `json:"keyterms_prompt,omitempty"`
	}{
		AudioURL:          uploadURL,
		SpeechModels:      []string{configValue(opts.Config.Model, "universal-2")},
		LanguageCode:      language,
		LanguageDetection: language == "",
	}
	terms := vocabulary(opts.Vocabulary)
	if job.SpeechModels[0] == "universal-2" {
		job.WordBoost = terms
	} else {
		job.KeytermsPrompt = terms
	}
	var result assemblyTranscript
	if err := e.jsonRequest(ctx, http.MethodPost, assemblyEndpoint(base, "/transcript"), headers, job, &result); err != nil {
		return domain.Transcription{}, err
	}
	if result.Status == "queued" || result.Status == "processing" {
		if !assemblyJobID.MatchString(result.ID) {
			return domain.Transcription{}, fmt.Errorf("AssemblyAI: invalid transcript job ID")
		}
		pollURL := assemblyEndpoint(base, "/transcript").JoinPath(result.ID)
		for result.Status == "queued" || result.Status == "processing" {
			timer := time.NewTimer(e.pollInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return domain.Transcription{}, ctx.Err()
			case <-timer.C:
			}
			result = assemblyTranscript{}
			if err := e.jsonRequest(ctx, http.MethodGet, pollURL, headers, nil, &result); err != nil {
				return domain.Transcription{}, err
			}
		}
	}
	if result.Status != "completed" {
		return domain.Transcription{}, fmt.Errorf("AssemblyAI: transcription job did not complete")
	}
	detected := strings.ReplaceAll(result.Language, "_", "-")
	if primary, region, found := strings.Cut(detected, "-"); found && len(region) == 2 {
		detected = primary + "-" + strings.ToUpper(region)
	}
	return transcription(result.Text, configValue(detected, opts.Config.Language))
}

func (e *AssemblyAI) upload(ctx context.Context, base *url.URL, headers http.Header, wav []byte) (string, error) {
	resp, err := e.request(ctx, http.MethodPost, assemblyEndpoint(base, "/upload"), headers, "application/octet-stream", bytes.NewReader(wav))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var upload struct {
		URL string `json:"upload_url"`
	}
	if err := e.decode(ctx, resp, &upload); err != nil {
		return "", err
	}
	if _, err := parseEndpoint(upload.URL, ""); err != nil {
		return "", fmt.Errorf("AssemblyAI: invalid audio upload URL")
	}
	return upload.URL, nil
}

func (e *AssemblyAI) TestConnection(ctx context.Context, config domain.STTConfig) error {
	base, headers, err := e.connection(ctx, config)
	if err != nil {
		return err
	}
	endpoint := assemblyEndpoint(base, "/transcript")
	query := endpoint.Query()
	query.Set("limit", "1")
	endpoint.RawQuery = query.Encode()
	return e.jsonRequest(ctx, http.MethodGet, endpoint, headers, nil, nil)
}
