package stt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	omlxDefaultPort  = 8000
	omlxDefaultModel = "Qwen3-ASR-1.7B-4bit"
	omlxPromptLimit  = 32
	omlxTimeout      = 120 * time.Second
)

// OMLX transcribes locally with open-source MLX speech models served by oMLX.
type OMLX struct {
	cloudEngine
	homeDir        func() (string, error)
	manager        *OMLXManager
	streamInterval time.Duration
}

// NewOMLX creates a local oMLX speech engine.
func NewOMLX(secrets domain.SecretStore, opts ...Option) *OMLX {
	return newOMLX(secrets, resolveOptions(opts))
}

func newOMLX(secrets domain.SecretStore, opts options) *OMLX {
	client := opts.client
	if client != nil && client.Timeout > 0 && client.Timeout < omlxTimeout {
		cloned := *client
		cloned.Timeout = omlxTimeout
		client = &cloned
	}
	homeFn := os.UserHomeDir
	if opts.omlxManager != nil && opts.omlxManager.homeDir != nil {
		homeFn = opts.omlxManager.homeDir
	}
	return &OMLX{
		cloudEngine: cloudEngine{domain.STTOMLX, "oMLX (Local)", secrets, client},
		homeDir:     homeFn,
		manager:     opts.omlxManager,
	}
}

func (*OMLX) RequiresAPIKey() bool { return false }

func (e *OMLX) omlxDir() string {
	fn := e.homeDir
	if fn == nil {
		fn = os.UserHomeDir
	}
	home, err := fn()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".omlx")
}

func readOMLXPort(omlxDir string) int {
	if omlxDir == "" {
		return omlxDefaultPort
	}
	raw, err := os.ReadFile(filepath.Join(omlxDir, "settings.json"))
	if err != nil {
		return omlxDefaultPort
	}
	var cfg struct {
		Server struct {
			Port int `json:"port"`
		} `json:"server"`
	}
	if json.Unmarshal(raw, &cfg) == nil && cfg.Server.Port > 0 && cfg.Server.Port <= 65535 {
		return cfg.Server.Port
	}
	return omlxDefaultPort
}

func readLocalOMLXAPIKey(omlxDir string) string {
	if omlxDir == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(omlxDir, ".api_key"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func LocalOMLX() (managed OMLXManagedConfig, port int, key func() string) {
	dir := (&OMLX{}).omlxDir()
	cfg, err := readManagedFile(filepath.Dir(dir))
	if err == nil && cfg.Port > 0 && cfg.Port <= 65535 && strings.TrimSpace(cfg.APIKey) != "" {
		managed = cfg
	}
	return managed, readOMLXPort(dir), func() string { return readLocalOMLXAPIKey(dir) }
}

func (e *OMLX) connection(ctx context.Context, config domain.STTConfig) (*url.URL, http.Header, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	dir := e.omlxDir()
	port := readOMLXPort(dir)
	managed, managedErr := readManaged(filepath.Dir(dir))
	fallback := omlxURL(port)
	if config.EffectiveOMLXMode() == domain.OMLXModeManaged && strings.TrimSpace(config.BaseURL) == "" {
		if managedErr != nil {
			return nil, nil, fmt.Errorf("oMLX: managed configuration unavailable: %w", managedErr)
		}
		fallback = omlxURL(managed.Port)
	}
	base, err := parseEndpoint(config.BaseURL, fallback)
	if err != nil {
		return nil, nil, err
	}
	if managedErr == nil && isLoopback(base) && base.Port() == strconv.Itoa(managed.Port) {
		return base, bearer(managed.APIKey), nil
	}
	config.CredentialKey = configValue(config.CredentialKey, "stt.omlx")
	key, err := e.credential(ctx, config, true)
	if err != nil {
		return nil, nil, err
	}
	if key == "" && isLoopback(base) && base.Port() == strconv.Itoa(port) {
		key = readLocalOMLXAPIKey(dir)
	}
	return base, bearer(key), nil
}

func omlxModelSupportsPrompt(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	return strings.Contains(lower, "qwen") || strings.Contains(lower, "whisper")
}

func compactOMLXPrompt(words []string) string {
	if len(words) == 0 {
		return ""
	}
	seedSet := make(map[string]struct{}, len(seeds))
	for _, w := range seeds {
		seedSet[strings.ToLower(w)] = struct{}{}
	}
	// Prefer personal / pinned / contextual words over generic seed words.
	// Only fall back to a compact slice of seeds when the user has few custom terms.
	custom := make([]string, 0, min(len(words), omlxPromptLimit))
	fallback := make([]string, 0, min(len(words), 16))
	seen := make(map[string]struct{}, len(words))
	for _, raw := range words {
		w := strings.TrimSpace(raw)
		if w == "" {
			continue
		}
		key := strings.ToLower(w)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		if _, isSeed := seedSet[key]; isSeed {
			if len(fallback) < 16 {
				fallback = append(fallback, w)
			}
			continue
		}
		custom = append(custom, w)
		if len(custom) >= omlxPromptLimit {
			break
		}
	}
	selected := custom
	if len(selected) < 12 {
		for _, w := range fallback {
			selected = append(selected, w)
			if len(selected) >= 16 {
				break
			}
		}
	}
	return strings.Join(selected, ", ")
}

func (e *OMLX) Transcribe(ctx context.Context, audio domain.AudioBuffer, opts domain.TranscribeOptions) (domain.Transcription, error) {
	base, headers, err := e.connection(ctx, opts.Config)
	if err != nil {
		return domain.Transcription{}, err
	}
	wav, err := EncodeWAV(audio)
	if err != nil {
		return domain.Transcription{}, err
	}
	endpoint := endpointAt(base, "/v1", openAIRoute, openAIRoute)
	return e.transcribeWAV(ctx, endpoint, headers, wav, opts)
}

func (e *OMLX) isManagedLocalRequest(cfg domain.STTConfig, endpoint *url.URL) bool {
	return cfg.EffectiveOMLXMode() == domain.OMLXModeManaged &&
		strings.TrimSpace(cfg.BaseURL) == "" &&
		endpoint != nil && isLoopback(endpoint)
}

func isDialConnRefused(err error) bool {
	if err == nil || !errors.Is(err, syscall.ECONNREFUSED) {
		return false
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return opErr.Op == "" || opErr.Op == "dial"
	}
	return true
}

func buildTranscriptionMultipart(wav []byte, opts domain.TranscribeOptions) ([]byte, string, string, error) {
	model := configValue(opts.Config.Model, omlxDefaultModel)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="file"; filename="speech.wav"`},
		"Content-Type":        {"audio/wav"},
	})
	if err != nil {
		return nil, "", "", fmt.Errorf("oMLX: could not encode audio form")
	}
	_, _ = part.Write(wav)
	_ = form.WriteField("model", model)
	if omlxModelSupportsPrompt(model) {
		if prompt := compactOMLXPrompt(opts.ContextualStrings); prompt != "" {
			_ = form.WriteField("prompt", prompt)
		}
	}
	_ = form.WriteField("response_format", "json")
	language := cloudLanguage(opts.Config)
	if lang := primaryLanguage(language); lang != "" {
		_ = form.WriteField("language", lang)
	}
	_ = form.Close()
	return body.Bytes(), form.FormDataContentType(), language, nil
}

func (e *OMLX) sendTranscriptionOnce(ctx context.Context, endpoint *url.URL, headers http.Header, payload []byte, contentType string) (*http.Response, bool, error) {
	var sent atomic.Bool
	traceCtx := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn:      func(httptrace.GotConnInfo) { sent.Store(true) },
		WroteHeaders: func() { sent.Store(true) },
		WroteRequest: func(httptrace.WroteRequestInfo) { sent.Store(true) },
	})
	req, err := http.NewRequestWithContext(traceCtx, http.MethodPost, endpoint.String(), bytes.NewReader(payload))
	if err != nil {
		return nil, false, fmt.Errorf("oMLX: invalid speech request")
	}
	req.Header = headers.Clone()
	req.Header.Set("Content-Type", contentType)
	resp, err := e.client.Do(req)
	return resp, sent.Load(), err
}

func (e *OMLX) transcribeWAV(ctx context.Context, endpoint *url.URL, headers http.Header, wav []byte, opts domain.TranscribeOptions) (domain.Transcription, error) {
	payload, contentType, language, err := buildTranscriptionMultipart(wav, opts)
	if err != nil {
		return domain.Transcription{}, err
	}

	resp, sent, err := e.sendTranscriptionOnce(ctx, endpoint, headers, payload, contentType)
	if err != nil &&
		ctx.Err() == nil &&
		!errors.Is(err, context.DeadlineExceeded) &&
		!sent &&
		e.manager != nil &&
		e.isManagedLocalRequest(opts.Config, endpoint) &&
		isDialConnRefused(err) {
		if _, recErr := e.manager.EnsureRunning(ctx); recErr != nil {
			if errors.Is(recErr, ErrOMLXCircuitOpen) {
				return domain.Transcription{}, recErr
			}
			if ctx.Err() != nil {
				return domain.Transcription{}, ctx.Err()
			}
			return domain.Transcription{}, fmt.Errorf("oMLX: could not reach speech service")
		}
		base, freshHeaders, connErr := e.connection(ctx, opts.Config)
		if connErr != nil {
			return domain.Transcription{}, connErr
		}
		freshEndpoint := endpointAt(base, "/v1", openAIRoute, openAIRoute)
		payload2, contentType2, lang2, buildErr := buildTranscriptionMultipart(wav, opts)
		if buildErr != nil {
			return domain.Transcription{}, buildErr
		}
		language = lang2
		resp, _, err = e.sendTranscriptionOnce(ctx, freshEndpoint, freshHeaders, payload2, contentType2)
	}
	if err != nil {
		if ctx.Err() != nil {
			return domain.Transcription{}, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return domain.Transcription{}, fmt.Errorf("oMLX: %w", context.DeadlineExceeded)
		}
		return domain.Transcription{}, fmt.Errorf("oMLX: could not reach speech service")
	}
	defer resp.Body.Close()

	var result struct {
		Text     *string `json:"text"`
		Language string  `json:"language"`
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return domain.Transcription{}, fmt.Errorf("oMLX: missing or invalid API Key (HTTP %d): %w", resp.StatusCode, domain.ErrInvalidConfig)
		}
		if detail := extractOMLXErrorDetail(errBody); detail != "" {
			return domain.Transcription{}, fmt.Errorf("oMLX: HTTP %d: %s", resp.StatusCode, detail)
		}
		return domain.Transcription{}, &speechHTTPError{provider: e.Name(), status: resp.StatusCode}
	}
	if err := decodeOMLX(resp, &result); err != nil || result.Text == nil {
		if ctx.Err() != nil {
			return domain.Transcription{}, ctx.Err()
		}
		media, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
		return domain.Transcription{}, fmt.Errorf("oMLX: invalid transcription JSON (HTTP %d, Content-Type: %.80s)", resp.StatusCode, media)
	}
	return transcription(*result.Text, configValue(result.Language, language))
}

func extractOMLXErrorDetail(raw []byte) string {
	var payload struct {
		Detail string `json:"detail"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return ""
	}
	msg := strings.TrimSpace(payload.Detail)
	if msg == "" && payload.Error != nil {
		msg = strings.TrimSpace(payload.Error.Message)
	}
	if msg == "" {
		return ""
	}
	msg = strings.Join(strings.Fields(msg), " ")
	runes := []rune(msg)
	if len(runes) > 240 {
		msg = string(runes[:240]) + "..."
	}
	return msg
}

func omlxRequestError(err error) error {
	var failure *speechHTTPError
	if errors.As(err, &failure) && (failure.status == 401 || failure.status == 403) {
		return fmt.Errorf("oMLX: missing or invalid API Key (HTTP %d): %w", failure.status, domain.ErrInvalidConfig)
	}
	return err
}

func (e *OMLX) TestConnection(ctx context.Context, config domain.STTConfig) error {
	base, headers, err := e.connection(ctx, config)
	if err != nil {
		return err
	}
	models, err := e.models(ctx, base, headers)
	if err != nil {
		return omlxRequestError(err)
	}
	model := strings.TrimSpace(config.Model)
	if model == "" {
		return nil
	}
	found := false
	for _, m := range models {
		if strings.EqualFold(strings.TrimSpace(m.ID), model) {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("oMLX: %w: model %q is not downloaded in oMLX", domain.ErrInvalidConfig, model)
	}
	// Verify the selected model can actually transcribe (accepting ErrNoSpeech on 1s silence).
	endpoint := endpointAt(base, "/v1", openAIRoute, openAIRoute)
	_, err = e.transcribeWAV(ctx, endpoint, headers, newWAV(wavRate), domain.TranscribeOptions{Config: config})
	if errors.Is(err, domain.ErrNoSpeech) {
		return nil
	}
	return err
}
