package stt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/ybbapp/mypeless/internal/domain"
)

type cloudEngine struct {
	id      domain.STTProvider
	name    string
	secrets domain.SecretStore
	client  *http.Client
}

func (e cloudEngine) ID() domain.STTProvider       { return e.id }
func (e cloudEngine) Name() string                 { return e.name }
func (e cloudEngine) RequiresAPIKey() bool         { return true }
func (e cloudEngine) SupportedLanguages() []string { return nil }

func (e cloudEngine) credential(ctx context.Context, config domain.STTConfig, optional bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if e.secrets != nil && strings.TrimSpace(config.CredentialKey) != "" {
		raw, err := e.secrets.Get(ctx, config.CredentialKey)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		switch {
		case err == nil:
			if key := strings.TrimSpace(string(raw)); key != "" {
				return key, nil
			}
		case !errors.Is(err, domain.ErrNotFound):
			return "", fmt.Errorf("%s: could not read API credentials", e.Name())
		}
	}
	if optional {
		return "", nil
	}
	return "", fmt.Errorf("%s: %w: API credentials are required", e.Name(), domain.ErrInvalidConfig)
}

func parseEndpoint(baseURL, fallback string) (*url.URL, error) {
	endpoint, err := url.Parse(configValue(baseURL, fallback))
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" ||
		(endpoint.Scheme != "http" && endpoint.Scheme != "https") {
		return nil, fmt.Errorf("%w: invalid speech endpoint URL", domain.ErrInvalidConfig)
	}
	return endpoint, nil
}

// endpointAt accepts a host, an API prefix, or a complete operation URL.
// knownRoute is the operation that a complete BaseURL can already name.
func endpointAt(base *url.URL, apiPrefix, knownRoute, route string) *url.URL {
	out := *base
	prefix := strings.TrimRight(base.EscapedPath(), "/")
	if strings.HasSuffix(prefix, knownRoute) {
		prefix = strings.TrimSuffix(prefix, knownRoute)
	}
	if !strings.HasSuffix(prefix, apiPrefix) {
		prefix += apiPrefix
	}
	out.Path, _ = url.PathUnescape(prefix)
	out.RawPath = prefix
	return out.JoinPath(route)
}

func isLoopback(endpoint *url.URL) bool {
	host := endpoint.Hostname()
	return strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") || net.ParseIP(host).IsLoopback()
}

func authHeader(value string, cfg domain.STTConfig) http.Header {
	header := make(http.Header)
	for k, v := range cfg.CustomHeaders {
		header.Set(k, v)
	}
	if value != "" {
		header.Set("Authorization", value)
	}
	return header
}

type speechHTTPError struct {
	provider string
	status   int
}

// HTTPStatus exposes the numeric status for diagnostics without the response body.
func (e *speechHTTPError) HTTPStatus() int { return e.status }

func (e *speechHTTPError) Error() string {
	if e.Unwrap() != nil {
		return fmt.Sprintf("%s: credentials or access rejected (HTTP %d)", e.provider, e.status)
	}
	return fmt.Sprintf("%s: speech service returned HTTP %d", e.provider, e.status)
}

func (e *speechHTTPError) Unwrap() error {
	if e.status == http.StatusUnauthorized || e.status == http.StatusForbidden {
		return domain.ErrInvalidConfig
	}
	return nil
}

func (e cloudEngine) request(ctx context.Context, method string, endpoint *url.URL, headers http.Header, contentType string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return nil, fmt.Errorf("%s: invalid speech request", e.Name())
	}
	req.Header = headers.Clone()
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("%s: %w", e.Name(), context.DeadlineExceeded)
		}
		// Transport errors can contain the full URL or provider headers.
		return nil, fmt.Errorf("%s: could not reach speech service", e.Name())
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, &speechHTTPError{provider: e.Name(), status: resp.StatusCode}
	}
	return resp, nil
}

func (e cloudEngine) decode(ctx context.Context, resp *http.Response, result any) error {
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(result); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%s: %w", e.Name(), context.DeadlineExceeded)
		}
		return fmt.Errorf("%s: invalid response from speech service", e.Name())
	}
	return nil
}

func (e cloudEngine) jsonRequest(ctx context.Context, method string, endpoint *url.URL, headers http.Header, body, result any) error {
	var requestBody io.Reader
	var contentType string
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("%s: could not encode speech request", e.Name())
		}
		requestBody, contentType = bytes.NewReader(payload), "application/json"
	}
	resp, err := e.request(ctx, method, endpoint, headers, contentType, requestBody)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if result == nil {
		return nil
	}
	return e.decode(ctx, resp, result)
}

func configValue(value, fallback string) string {
	if value = strings.TrimSpace(value); value != "" {
		return value
	}
	return fallback
}

func automaticLanguage(language string) bool {
	switch strings.ToLower(strings.TrimSpace(language)) {
	case "", "auto", "multi":
		return true
	default:
		return false
	}
}

func cloudLanguage(config domain.STTConfig) string {
	if len(config.Languages) > 1 {
		return ""
	}
	language := strings.TrimSpace(config.Language)
	if language == "" && len(config.Languages) == 1 {
		language = strings.TrimSpace(config.Languages[0])
	}
	if automaticLanguage(language) {
		return ""
	}
	return language
}

func primaryLanguage(language string) string {
	primary, _, _ := strings.Cut(strings.TrimSpace(language), "-")
	return strings.ToLower(primary)
}

func transcription(text, language string) (domain.Transcription, error) {
	if strings.TrimSpace(text) == "" {
		return domain.Transcription{}, domain.ErrNoSpeech
	}
	return domain.Transcription{Text: strings.TrimSpace(text), Language: strings.TrimSpace(language)}, nil
}
