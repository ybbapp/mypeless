package stt

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	secretID  = "speech.api"
	secretKey = "private-test-credential"
)

type testSecrets map[string]string

func (s testSecrets) Get(_ context.Context, key string) ([]byte, error) {
	if value, ok := s[key]; ok {
		return []byte(value), nil
	}
	return nil, domain.ErrNotFound
}

func (testSecrets) Set(context.Context, string, []byte) error { panic("unexpected secret write") }
func (testSecrets) Delete(context.Context, string) error      { panic("unexpected secret delete") }

func testAudio() domain.AudioBuffer {
	samples := make([]float32, 480)
	for i := range samples {
		samples[i] = .25
	}
	return domain.AudioBuffer{Format: domain.AudioFormat{SampleRate: 16000, Channels: 1}, Samples: samples}
}

func testOptions(baseURL string) domain.TranscribeOptions {
	return domain.TranscribeOptions{
		Config: domain.STTConfig{BaseURL: baseURL, CredentialKey: secretID, Language: "en-US"},
		Vocabulary: []domain.DictionaryEntry{
			{Word: "Mypeless"}, {Word: "Go Tools"}, {Word: " Mypeless "}, {Word: " "},
		},
	}
}

func cloudProvider(t *testing.T, id domain.STTProvider, key string, opts ...Option) domain.STTEngine {
	t.Helper()
	engine, err := NewRegistry(testSecrets{secretID: key}, opts...).Engine(id)
	if err != nil {
		t.Fatal(err)
	}
	return engine
}

func TestCloudErrorsAndCancellation(t *testing.T) {
	for _, id := range []domain.STTProvider{
		domain.STTOpenAI, domain.STTDeepgram, domain.STTAssemblyAI, domain.STTAliyun, domain.STTVolcengine,
	} {
		t.Run(string(id), func(t *testing.T) {
			t.Run("missing credential", func(t *testing.T) {
				engine := cloudProvider(t, id, secretKey)
				opts := testOptions("https://speech.example.invalid")
				opts.Config.CredentialKey = "missing"
				if _, err := engine.Transcribe(t.Context(), testAudio(), opts); !errors.Is(err, domain.ErrInvalidConfig) {
					t.Errorf("Transcribe error = %v, want missing credential error", err)
				}
				if err := engine.TestConnection(t.Context(), opts.Config); !errors.Is(err, domain.ErrInvalidConfig) {
					t.Errorf("TestConnection error = %v, want missing credential error", err)
				}
			})

			t.Run("redacts rejected requests", func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("X-Api-Message", secretKey)
					http.Error(w, secretKey, http.StatusUnauthorized)
				}))
				defer server.Close()
				engine := cloudProvider(t, id, secretKey, WithHTTPClient(server.Client()))
				opts := testOptions(server.URL)
				_, err := engine.Transcribe(t.Context(), testAudio(), opts)
				for _, err := range []error{err, engine.TestConnection(t.Context(), opts.Config)} {
					if !errors.Is(err, domain.ErrInvalidConfig) || !strings.Contains(err.Error(), "HTTP 401") || strings.Contains(err.Error(), secretKey) {
						t.Errorf("unsafe or missing HTTP error = %v", err)
					}
				}
			})

			t.Run("cancels an in-flight request", func(t *testing.T) {
				for _, operation := range []string{"transcribe", "test connection"} {
					t.Run(operation, func(t *testing.T) {
						started := make(chan struct{})
						finished := make(chan struct{})
						server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
							_, _ = io.Copy(io.Discard, r.Body)
							close(started)
							select {
							case <-r.Context().Done():
							case <-finished:
							}
						}))
						defer server.Close()
						defer close(finished)
						engine := cloudProvider(t, id, secretKey, WithHTTPClient(server.Client()))
						opts := testOptions(server.URL)
						ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
						defer cancel()
						result := make(chan error, 1)
						go func() {
							if operation == "transcribe" {
								_, err := engine.Transcribe(ctx, testAudio(), opts)
								result <- err
								return
							}
							result <- engine.TestConnection(ctx, opts.Config)
						}()
						select {
						case <-started:
							cancel()
						case err := <-result:
							t.Fatalf("returned before contacting server: %v", err)
						case <-ctx.Done():
							t.Fatal("server did not receive a request")
						}
						if err := <-result; !errors.Is(err, context.Canceled) {
							t.Errorf("error = %v, want cancellation", err)
						}
					})
				}
			})
		})
	}
}

func TestCloudDoesNotFollowRedirects(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("followed redirect to a different server")
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	client := redirect.Client()
	engine := NewVolcengine(testSecrets{secretID: secretKey}, WithHTTPClient(client))
	if err := engine.TestConnection(t.Context(), testOptions(redirect.URL).Config); err == nil || !strings.Contains(err.Error(), "HTTP 307") {
		t.Errorf("redirect probe = %v", err)
	}
	if client.CheckRedirect != nil {
		t.Error("modified the caller's HTTP client")
	}
}
