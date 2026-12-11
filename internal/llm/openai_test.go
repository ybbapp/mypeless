package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

type memSecrets struct {
	mu   sync.Mutex
	data map[string][]byte
}

func (m *memSecrets) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[key]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return append([]byte(nil), v...), nil
}

func (m *memSecrets) Set(_ context.Context, key string, value []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data == nil {
		m.data = make(map[string][]byte)
	}
	m.data[key] = append([]byte(nil), value...)
	return nil
}

func (m *memSecrets) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newHandlerClient(h http.HandlerFunc) *http.Client {
	return &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			h(rec, r)
			return rec.Result(), nil
		}),
	}
}

func TestOpenAIClientPolishTranslateCompleteModelsAndTestConnection(t *testing.T) {
	ctx := context.Background()
	secrets := &memSecrets{data: map[string][]byte{"openai_key": []byte("sk-super-secret-12345")}}

	httpClient := newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer sk-super-secret-12345" {
			http.Error(w, `{"error":{"message":"bad auth"}}`, http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o-mini"},{"id":"gpt-4o"}]}`))
		case "/v1/chat/completions":
			var req chatCompletionRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			last := req.Messages[len(req.Messages)-1].Content
			respText := "polished: " + last
			if strings.Contains(req.Messages[0].Content, "translator") {
				respText = "你好，世界"
			} else if req.MaxTokens == 1 {
				respText = "ok"
			} else if len(req.Messages) > 0 && req.Messages[0].Content == "be concise" {
				respText = "done"
			}
			_ = json.NewEncoder(w).Encode(chatCompletionResponse{
				Choices: []struct {
					Message chatMessage `json:"message"`
				}{{Message: chatMessage{Role: "assistant", Content: respText}}},
			})
		default:
			http.NotFound(w, r)
		}
	})

	client := NewOpenAIClient(secrets, WithHTTPClient(httpClient))
	cfg := domain.LLMConfig{
		Provider:      "openai",
		BaseURL:       "https://api.openai.com/v1",
		Model:         "gpt-4o-mini",
		CredentialKey: "openai_key",
	}

	if err := client.TestConnection(ctx, cfg); err != nil {
		t.Fatalf("TestConnection: %v", err)
	}

	// Bare host baseURL without /v1 falls back to /v1 on 404.
	bareCfg := cfg
	bareCfg.BaseURL = "https://api.openai.com"
	if err := client.TestConnection(ctx, bareCfg); err != nil {
		t.Fatalf("TestConnection bare URL fallback: %v", err)
	}
	bareModels, err := client.ListModels(ctx, bareCfg)
	if err != nil || len(bareModels) != 2 {
		t.Fatalf("ListModels bare URL fallback: got=%v err=%v", bareModels, err)
	}

	models, err := client.ListModels(ctx, cfg)
	if err != nil || len(models) != 2 || models[0] != "gpt-4o-mini" {
		t.Fatalf("ListModels: got=%v err=%v", models, err)
	}

	polished, err := client.Polish(ctx, cfg, domain.PolishRequest{Text: "hello um world"})
	if err != nil || !strings.Contains(polished, "hello um world") {
		t.Fatalf("Polish: got=%q err=%v", polished, err)
	}

	translated, err := client.Translate(ctx, cfg, domain.TranslateRequest{
		Text:           "Hello world",
		SourceLanguage: "en",
		TargetLanguage: "zh",
	})
	if err != nil || translated != "你好，世界" {
		t.Fatalf("Translate: got=%q err=%v", translated, err)
	}

	completed, err := client.Complete(ctx, cfg, domain.CompletionRequest{
		Instructions: "be concise",
		Messages:     []domain.AskMessage{{Role: domain.AskRoleUser, Text: "hi"}},
	})
	if err != nil || completed != "done" {
		t.Fatalf("Complete: got=%q err=%v", completed, err)
	}
}

func TestOpenAIClientLocalhostAllowsEmptyKeyAndRemoteRequiresKey(t *testing.T) {
	ctx := context.Background()
	httpClient := newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Fatalf("expected no Authorization header, got %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"llama3.2"}]}`))
	})

	client := NewOpenAIClient(&memSecrets{}, WithHTTPClient(httpClient))

	// Localhost/127.0.0.1 works without CredentialKey.
	models, err := client.ListModels(ctx, domain.LLMConfig{
		Provider: "ollama",
		BaseURL:  "http://127.0.0.1:11434/v1",
	})
	if err != nil || len(models) != 1 || models[0] != "llama3.2" {
		t.Fatalf("local ListModels: got=%v err=%v", models, err)
	}

	// Remote host without CredentialKey fails with ErrInvalidConfig.
	_, err = client.ListModels(ctx, domain.LLMConfig{
		Provider: "openai",
		BaseURL:  "https://api.openai.com/v1",
	})
	if !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for remote without key, got %v", err)
	}
}

func TestOpenAIClientErrorNeverLeaksSecret(t *testing.T) {
	ctx := context.Background()
	secret := "sk-leaked-secret-value-999"
	secrets := &memSecrets{data: map[string][]byte{"k": []byte(secret)}}

	httpClient := newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprintf(w, `{"error":{"message":"invalid key %s"}}`, secret)
	})

	client := NewOpenAIClient(secrets, WithHTTPClient(httpClient))
	_, err := client.Polish(ctx, domain.LLMConfig{
		BaseURL:       "https://api.example.com/v1",
		Model:         "gpt-4o-mini",
		CredentialKey: "k",
	}, domain.PolishRequest{Text: "hi"})
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked API key: %v", err)
	}
}

func TestOpenAIClientStreamAskAndCancellation(t *testing.T) {
	httpClient := newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		chunks := []string{
			`data: {"choices":[{"delta":{"content":"Hello"}}]}`,
			`data: {"choices":[{"delta":{"content":", "}}]}`,
			`data: {"choices":[{"delta":{"content":"world!"}}]}`,
			`data: [DONE]`,
		}
		for _, line := range chunks {
			_, _ = fmt.Fprintf(w, "%s\n\n", line)
		}
	})

	client := NewOpenAIClient(&memSecrets{}, WithHTTPClient(httpClient))
	cfg := domain.LLMConfig{BaseURL: "http://localhost:11434/v1", Model: "local-model"}

	// Happy path SSE stream.
	var sb strings.Builder
	err := client.StreamAsk(context.Background(), cfg, domain.AskRequest{
		Target:   domain.ActiveAppContext{AppName: "Notes", SelectedText: "code"},
		Messages: []domain.AskMessage{{Role: domain.AskRoleUser, Text: "explain"}},
	}, func(delta string) error {
		sb.WriteString(delta)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamAsk: %v", err)
	}
	if sb.String() != "Hello, world!" {
		t.Fatalf("streamed = %q, want %q", sb.String(), "Hello, world!")
	}

	// Stop on onDelta error.
	stopErr := errors.New("stop callback")
	calls := 0
	err = client.StreamAsk(context.Background(), cfg, domain.AskRequest{
		Messages: []domain.AskMessage{{Role: domain.AskRoleUser, Text: "explain"}},
	}, func(delta string) error {
		calls++
		return stopErr
	})
	if !errors.Is(err, stopErr) || calls != 1 {
		t.Fatalf("expected stopErr after 1 call, got err=%v calls=%d", err, calls)
	}
}

func TestOpenAIClientStreamAskContextCancel(t *testing.T) {
	started := make(chan struct{})
	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			pr, pw := io.Pipe()
			go func() {
				_, _ = io.WriteString(pw, "data: {\"choices\":[{\"delta\":{\"content\":\"first\"}}]}\n\n")
				close(started)
				<-r.Context().Done()
				_ = pw.CloseWithError(r.Context().Err())
			}()
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       pr,
			}, nil
		}),
	}

	client := NewOpenAIClient(&memSecrets{}, WithHTTPClient(httpClient))
	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)
	go func() {
		errCh <- client.StreamAsk(ctx, domain.LLMConfig{BaseURL: "http://localhost:11434/v1", Model: "m"}, domain.AskRequest{
			Messages: []domain.AskMessage{{Role: domain.AskRoleUser, Text: "hi"}},
		}, func(string) error { return nil })
	}()

	<-started
	cancel()

	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("StreamAsk did not return promptly on context cancel")
	}
}
