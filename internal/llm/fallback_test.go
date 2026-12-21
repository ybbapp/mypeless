package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
)

type fakeClock struct {
	mu  sync.Mutex
	cur time.Time
}

func newFakeClock(t time.Time) *fakeClock {
	return &fakeClock{cur: t}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cur
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.cur = c.cur.Add(d)
	c.mu.Unlock()
}

func TestLLMConfigCandidatesAndBackwardCompat(t *testing.T) {
	// Legacy JSON without fallbacks or fallbackCooldownSeconds unmarshals cleanly.
	var legacy domain.LLMConfig
	if err := json.Unmarshal([]byte(`{"provider":"openai","baseUrl":"https://api.openai.com/v1","model":"gpt-4o-mini"}`), &legacy); err != nil {
		t.Fatalf("unmarshal legacy config: %v", err)
	}
	if got := legacy.EffectiveFallbackCooldown(); got != 300*time.Second {
		t.Fatalf("EffectiveFallbackCooldown = %v, want 5m", got)
	}
	cands := legacy.Candidates()
	if len(cands) != 1 || cands[0].Model != "gpt-4o-mini" {
		t.Fatalf("unexpected legacy candidates: %+v", cands)
	}

	// Deduplication, trailing slash normalization, nested fallback stripping,
	// and filtering of incomplete fallback rows.
	cfg := domain.LLMConfig{
		Provider: "OpenAI",
		BaseURL:  "https://api.openai.com/v1/",
		Model:    "gpt-4o-mini",
		Fallbacks: []domain.LLMConfig{
			// Duplicate of primary (different casing + no trailing slash)
			{Provider: "openai", BaseURL: "https://api.openai.com/v1", Model: "GPT-4O-MINI"},
			// Valid DeepSeek with nested Fallbacks that must be stripped
			{
				Provider: "deepseek",
				BaseURL:  "https://api.deepseek.com/v1",
				Model:    "deepseek-chat",
				Fallbacks: []domain.LLMConfig{
					{Provider: "gemini", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai", Model: "gemini-2.5-flash"},
				},
			},
			// Incomplete fallback (missing baseUrl) -> ignored
			{Provider: "custom", BaseURL: "", Model: "bad"},
			// Incomplete fallback (missing model) -> ignored
			{Provider: "openrouter", BaseURL: "https://openrouter.ai/api/v1", Model: ""},
			// Valid Codex fallback (empty model allowed)
			{Provider: "codex"},
			// Duplicate Codex fallback with placeholder "codex" model -> deduped
			{Provider: "codex", Model: "codex"},
			// Valid oMLX fallback (empty baseURL allowed)
			{Provider: "omlx", Model: "Qwen3.5-4B"},
		},
		FallbackCooldownSeconds: 120,
	}
	if cfg.EffectiveFallbackCooldown() != 120*time.Second {
		t.Fatalf("got cooldown %v, want 120s", cfg.EffectiveFallbackCooldown())
	}
	cands = cfg.Candidates()
	if len(cands) != 4 {
		t.Fatalf("len(Candidates) = %d, want 4: %+v", len(cands), cands)
	}
	if cands[0].Provider != "OpenAI" || cands[1].Provider != "deepseek" || cands[2].Provider != "codex" || cands[3].Provider != "omlx" {
		t.Fatalf("unexpected candidate order: %+v", cands)
	}
	for i, c := range cands {
		if len(c.Fallbacks) != 0 {
			t.Fatalf("candidate %d leaked nested Fallbacks: %+v", i, c.Fallbacks)
		}
	}

	// Clone deep-copies Fallbacks.
	cloned := cfg.Clone()
	cloned.Fallbacks[1].Model = "mutated"
	if cfg.Fallbacks[1].Model != "deepseek-chat" {
		t.Fatalf("Clone did not deep-copy Fallbacks")
	}
}

func TestParseRetryAfterAndClamping(t *testing.T) {
	baseTime := time.Date(2026, 12, 21, 9, 8, 30, 0, time.UTC)

	tests := []struct {
		name      string
		headers   map[string]string
		body      string
		wantDur   time.Duration
		wantFound bool
	}{
		{
			name:      "retry-after seconds",
			headers:   map[string]string{"Retry-After": "45"},
			wantDur:   45 * time.Second,
			wantFound: true,
		},
		{
			name:      "retry-after clamped to min 5s",
			headers:   map[string]string{"Retry-After": "2"},
			wantDur:   MinAPICooldown,
			wantFound: true,
		},
		{
			name:      "retry-after clamped to max 24h",
			headers:   map[string]string{"Retry-After": "999999"},
			wantDur:   MaxAPICooldown,
			wantFound: true,
		},
		{
			name:      "retry-after HTTP-date RFC1123",
			headers:   map[string]string{"Retry-After": "Mon, 21 Dec 2026 09:10:00 GMT"},
			wantDur:   90 * time.Second,
			wantFound: true,
		},
		{
			name:      "x-ratelimit-reset-requests Go duration",
			headers:   map[string]string{"x-ratelimit-reset-requests": "1m30s"},
			wantDur:   90 * time.Second,
			wantFound: true,
		},
		{
			name:      "x-ratelimit-reset-tokens small ms clamped",
			headers:   map[string]string{"x-ratelimit-reset-tokens": "500ms"},
			wantDur:   MinAPICooldown,
			wantFound: true,
		},
		{
			name: "max across rate-limit reset headers",
			headers: map[string]string{
				"x-ratelimit-reset-requests": "15s",
				"x-ratelimit-reset-tokens":   "6m0s",
			},
			wantDur:   6 * time.Minute,
			wantFound: true,
		},
		{
			name:      "x-ratelimit-reset unix timestamp seconds",
			headers:   map[string]string{"x-ratelimit-reset": fmt.Sprintf("%d", baseTime.Add(75*time.Second).Unix())},
			wantDur:   75 * time.Second,
			wantFound: true,
		},
		{
			name:      "x-ratelimit-reset unix timestamp milliseconds",
			headers:   map[string]string{"x-ratelimit-reset": fmt.Sprintf("%d", baseTime.Add(110*time.Second).UnixMilli())},
			wantDur:   110 * time.Second,
			wantFound: true,
		},
		{
			name:      "body try again in 20s",
			body:      `{"error":{"message":"Rate limit reached. Please try again in 20s."}}`,
			wantDur:   20 * time.Second,
			wantFound: true,
		},
		{
			name:      "body retry after 5m",
			body:      `{"error":{"message":"Too many requests, retry after 5m"}}`,
			wantDur:   5 * time.Minute,
			wantFound: true,
		},
		{
			name:      "body Please retry after 30 seconds",
			body:      `Please retry after 30 seconds.`,
			wantDur:   30 * time.Second,
			wantFound: true,
		},
		{
			name: "Retry-After header takes precedence over body",
			headers: map[string]string{
				"Retry-After": "120",
			},
			body:      `Please try again in 15s`,
			wantDur:   120 * time.Second,
			wantFound: true,
		},
		{
			name:      "no hint returns false",
			body:      `{"error":{"message":"internal error"}}`,
			wantDur:   0,
			wantFound: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := make(http.Header)
			for k, v := range tc.headers {
				h.Set(k, v)
			}
			gotDur, gotFound := parseRetryAfterFromResponse(h, tc.body, baseTime)
			if gotFound != tc.wantFound || gotDur != tc.wantDur {
				t.Fatalf("parseRetryAfterFromResponse = (%v, %t), want (%v, %t)", gotDur, gotFound, tc.wantDur, tc.wantFound)
			}
		})
	}
}

func TestRouterFailoverAPIRetryAfterAndAutoRecovery(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC))

	var primaryHits, secondaryHits atomic.Int32
	var primaryFail atomic.Bool
	primaryFail.Store(true)

	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		if primaryFail.Load() {
			w.Header().Set("Retry-After", "45")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limit exceeded"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"from-primary"}}]}`))
	}))
	defer srv1.Close()

	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondaryHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"from-secondary"}}]}`))
	}))
	defer srv2.Close()

	openai := NewOpenAIClient(nil, WithHTTPClient(srv1.Client()), WithClock(clock.Now))
	router := NewRouterClient(openai, nil, WithRouterClock(clock.Now))

	cfg := domain.LLMConfig{
		Provider:                "openai",
		BaseURL:                 srv1.URL + "/v1",
		Model:                   "m1",
		FallbackCooldownSeconds: 300,
		Fallbacks: []domain.LLMConfig{
			{Provider: "deepseek", BaseURL: srv2.URL + "/v1", Model: "m2"},
		},
	}

	// 1) Primary returns 429 with Retry-After: 45 -> falls back to #2 immediately.
	got, err := router.Polish(t.Context(), cfg, domain.PolishRequest{Text: "hello"})
	if err != nil || got != "from-secondary" {
		t.Fatalf("1st Polish = %q, err = %v", got, err)
	}
	if primaryHits.Load() != 1 || secondaryHits.Load() != 1 {
		t.Fatalf("hits after 1st call: p=%d s=%d", primaryHits.Load(), secondaryHits.Load())
	}

	// Check cooldown metadata reports FromAPI=true and 45s remaining.
	cds := router.ModelCooldowns()
	if len(cds) != 1 || !cds[0].FromAPI || cds[0].Remaining != 45*time.Second || cds[0].Model != "m1" {
		t.Fatalf("unexpected cooldowns: %+v", cds)
	}

	// 2) Within 45s window (t+20s): skips primary completely and goes straight to #2.
	clock.Advance(20 * time.Second)
	got, err = router.Polish(t.Context(), cfg, domain.PolishRequest{Text: "hello again"})
	if err != nil || got != "from-secondary" {
		t.Fatalf("2nd Polish = %q, err = %v", got, err)
	}
	if primaryHits.Load() != 1 || secondaryHits.Load() != 2 {
		t.Fatalf("primary should have been skipped during cooldown: p=%d s=%d", primaryHits.Load(), secondaryHits.Load())
	}

	// 3) After 45s expires (t+46s): primary recovers and handles the request again.
	primaryFail.Store(false)
	clock.Advance(26 * time.Second)
	got, err = router.Polish(t.Context(), cfg, domain.PolishRequest{Text: "hello recovered"})
	if err != nil || got != "from-primary" {
		t.Fatalf("3rd Polish after cooldown = %q, err = %v", got, err)
	}
	if primaryHits.Load() != 2 || secondaryHits.Load() != 2 {
		t.Fatalf("expected primary to recover: p=%d s=%d", primaryHits.Load(), secondaryHits.Load())
	}
	if active := router.ModelCooldowns(); len(active) != 0 {
		t.Fatalf("expected no active cooldowns after recovery, got %+v", active)
	}
}

func TestRouterFailoverDefaultCooldownChainAndClear(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC))

	var h1, h2, h3 atomic.Int32
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h1.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"upstream down"}}`))
	}))
	defer srv1.Close()

	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h2.Add(1)
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = w.Write([]byte(`{"error":{"message":"insufficient balance"}}`))
	}))
	defer srv2.Close()

	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h3.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"from-third"}}]}`))
	}))
	defer srv3.Close()

	openai := NewOpenAIClient(nil, WithHTTPClient(srv1.Client()), WithClock(clock.Now))
	router := NewRouterClient(openai, nil, WithRouterClock(clock.Now))

	cfg := domain.LLMConfig{
		Provider:                "openai",
		BaseURL:                 srv1.URL + "/v1",
		Model:                   "m1",
		FallbackCooldownSeconds: 180,
		Fallbacks: []domain.LLMConfig{
			{Provider: "deepseek", BaseURL: srv2.URL + "/v1", Model: "m2"},
			{Provider: "gemini", BaseURL: srv3.URL + "/v1", Model: "m3"},
		},
	}

	// #1 (503) -> #2 (402) -> #3 (200)
	got, err := router.Complete(t.Context(), cfg, domain.CompletionRequest{
		Messages: []domain.CompletionMessage{{Role: domain.CompletionRoleUser, Text: "hi"}},
	})
	if err != nil || got != "from-third" {
		t.Fatalf("Complete = %q, err = %v", got, err)
	}
	cds := router.ModelCooldowns()
	if len(cds) != 2 {
		t.Fatalf("expected 2 cooling models (#1 and #2), got %+v", cds)
	}
	for _, cd := range cds {
		if cd.FromAPI || cd.Remaining != 180*time.Second {
			t.Fatalf("expected default 180s cooldown with FromAPI=false, got %+v", cd)
		}
	}

	// Subsequent Translate skips #1 and #2, hits #3 directly.
	got, err = router.Translate(t.Context(), cfg, domain.TranslateRequest{Text: "你好", TargetLanguage: "en"})
	if err != nil || got != "from-third" {
		t.Fatalf("Translate = %q, err = %v", got, err)
	}
	if h1.Load() != 1 || h2.Load() != 1 || h3.Load() != 2 {
		t.Fatalf("unexpected hits: h1=%d h2=%d h3=%d", h1.Load(), h2.Load(), h3.Load())
	}

	// Manual ClearModelCooldown restores #1 immediately.
	router.ClearModelCooldown(cfg.CanonicalKey())
	if len(router.ModelCooldowns()) != 1 {
		t.Fatalf("expected 1 cooldown remaining after clearing #1, got %+v", router.ModelCooldowns())
	}
	router.ClearAllModelCooldowns()
	if len(router.ModelCooldowns()) != 0 {
		t.Fatalf("expected 0 cooldowns after ClearAllModelCooldowns")
	}
}

func TestRouterAllCoolingFallsBackToSoonestExpiry(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC))

	var h1, h2, h3 atomic.Int32
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h1.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"from-1"}}]}`))
	}))
	defer srv1.Close()

	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h2.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"from-2-soonest"}}]}`))
	}))
	defer srv2.Close()

	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h3.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"from-3"}}]}`))
	}))
	defer srv3.Close()

	openai := NewOpenAIClient(nil, WithHTTPClient(srv1.Client()), WithClock(clock.Now))
	router := NewRouterClient(openai, nil, WithRouterClock(clock.Now))

	c1 := domain.LLMConfig{Provider: "openai", BaseURL: srv1.URL + "/v1", Model: "m1"}
	c2 := domain.LLMConfig{Provider: "deepseek", BaseURL: srv2.URL + "/v1", Model: "m2"}
	c3 := domain.LLMConfig{Provider: "gemini", BaseURL: srv3.URL + "/v1", Model: "m3"}
	cfg := c1
	cfg.Fallbacks = []domain.LLMConfig{c2, c3}

	// Mark all 3 cooling: #1 (120s), #2 (15s - soonest), #3 (60s).
	router.cooldowns.Mark(c1, 120*time.Second, true, "rate_limited")
	router.cooldowns.Mark(c2, 15*time.Second, true, "rate_limited")
	router.cooldowns.Mark(c3, 60*time.Second, false, "server_error")

	got, err := router.Polish(t.Context(), cfg, domain.PolishRequest{Text: "hi"})
	if err != nil || got != "from-2-soonest" {
		t.Fatalf("expected soonest-expiring candidate #2, got %q, err=%v", got, err)
	}
	if h1.Load() != 0 || h2.Load() != 1 || h3.Load() != 0 {
		t.Fatalf("expected only #2 tried, hits: h1=%d h2=%d h3=%d", h1.Load(), h2.Load(), h3.Load())
	}
	// Success cleared #2's cooldown.
	if _, stillCooling := router.cooldowns.IsCoolingDown(c2.CanonicalKey()); stillCooling {
		t.Fatalf("expected #2 cooldown cleared after successful fallback")
	}
}

func TestRouterStreamingFailoverRules(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))

	t.Run("fail before first delta switches cleanly", func(t *testing.T) {
		srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"try again in 30s"}}`))
		}))
		defer srv1.Close()

		srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Clean \"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"fallback\"}}]}\n\ndata: [DONE]\n\n")
		}))
		defer srv2.Close()

		openai := NewOpenAIClient(nil, WithHTTPClient(srv1.Client()), WithClock(clock.Now))
		router := NewRouterClient(openai, nil, WithRouterClock(clock.Now))
		cfg := domain.LLMConfig{
			Provider: "openai", BaseURL: srv1.URL + "/v1", Model: "m1",
			Fallbacks: []domain.LLMConfig{{Provider: "deepseek", BaseURL: srv2.URL + "/v1", Model: "m2"}},
		}
		var chunks strings.Builder
		got, err := router.PolishStream(t.Context(), cfg, domain.PolishRequest{Text: "hi"}, func(d string) {
			chunks.WriteString(d)
		})
		if err != nil || got != "Clean fallback" || chunks.String() != "Clean fallback" {
			t.Fatalf("PolishStream pre-delta failover = %q (chunks=%q), err=%v", got, chunks.String(), err)
		}
	})

	t.Run("fail after first delta never stitches secondary", func(t *testing.T) {
		var secondaryHits atomic.Int32
		srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Partial \"}}]}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			// Abruptly close stream without [DONE] -> ErrUpstream incomplete stream.
		}))
		defer srv1.Close()

		srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			secondaryHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"SHOULD NOT APPEND"}}]}`))
		}))
		defer srv2.Close()

		openai := NewOpenAIClient(nil, WithHTTPClient(srv1.Client()), WithClock(clock.Now))
		router := NewRouterClient(openai, nil, WithRouterClock(clock.Now))
		cfg := domain.LLMConfig{
			Provider: "openai", BaseURL: srv1.URL + "/v1", Model: "m1",
			Fallbacks: []domain.LLMConfig{{Provider: "deepseek", BaseURL: srv2.URL + "/v1", Model: "m2"}},
		}
		var chunks strings.Builder
		_, err := router.PolishStream(t.Context(), cfg, domain.PolishRequest{Text: "hi"}, func(d string) {
			chunks.WriteString(d)
		})
		if err == nil {
			t.Fatalf("expected error from truncated stream")
		}
		if secondaryHits.Load() != 0 {
			t.Fatalf("secondary must NOT be called after first delta was emitted, got %d hits", secondaryHits.Load())
		}
		if chunks.String() != "Partial " {
			t.Fatalf("unexpected emitted chunks: %q", chunks.String())
		}
	})
}

func TestRouterUserCancelNeverTriggersCooldownOrFailover(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 21, 13, 0, 0, 0, time.UTC))

	started := make(chan struct{})
	release := make(chan struct{})
	var secondaryHits atomic.Int32
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer func() {
		close(release)
		srv1.Close()
	}()

	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondaryHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"secondary"}}]}`))
	}))
	defer srv2.Close()

	openai := NewOpenAIClient(nil, WithHTTPClient(srv1.Client()), WithClock(clock.Now))
	router := NewRouterClient(openai, nil, WithRouterClock(clock.Now))
	cfg := domain.LLMConfig{
		Provider: "openai", BaseURL: srv1.URL + "/v1", Model: "m1",
		Fallbacks: []domain.LLMConfig{{Provider: "deepseek", BaseURL: srv2.URL + "/v1", Model: "m2"}},
	}

	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		<-started
		cancel()
	}()
	_, err := router.Polish(ctx, cfg, domain.PolishRequest{Text: "hi"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if secondaryHits.Load() != 0 {
		t.Fatalf("user cancel must not fail over to secondary, got %d hits", secondaryHits.Load())
	}
	if cds := router.ModelCooldowns(); len(cds) != 0 {
		t.Fatalf("user cancel must not trigger cooldown, got %+v", cds)
	}
}

func TestRouterCodexUnavailableFallsBackToOpenAIAndUsesProviderSlot(t *testing.T) {
	clock := newFakeClock(time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC))

	var gotAuth string
	httpClient := newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"deepseek-saved-the-day"}}]}`))
	})
	secrets := &memSecrets{data: map[string][]byte{"llm.deepseek": []byte("sk-deepseek-keychain")}}
	openai := NewOpenAIClient(secrets, WithHTTPClient(httpClient), WithClock(clock.Now))
	// Nil CodexClient -> ErrCodexUnavailable triggers cooldown & fallback.
	router := NewRouterClient(openai, nil, WithRouterClock(clock.Now))

	cfg := domain.LLMConfig{
		Provider:                string(domain.LLMCodex),
		FallbackCooldownSeconds: 90,
		Fallbacks: []domain.LLMConfig{
			// Empty CredentialKey resolves provider default slot "llm.deepseek" from Keychain.
			{Provider: "deepseek", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat"},
		},
	}

	got, err := router.Polish(t.Context(), cfg, domain.PolishRequest{Text: "hello"})
	if err != nil || got != "deepseek-saved-the-day" {
		t.Fatalf("Polish = %q, err = %v", got, err)
	}
	if gotAuth != "Bearer sk-deepseek-keychain" {
		t.Fatalf("expected Keychain provider slot auth header, got %q", gotAuth)
	}
	cds := router.ModelCooldowns()
	if len(cds) != 1 || cds[0].Provider != "codex" || cds[0].Reason != "codex_unavailable" {
		t.Fatalf("expected codex cooldown, got %+v", cds)
	}

	// Verify URL safety rejects embedded userinfo on fallback.
	badCfg := domain.LLMConfig{
		Provider: "custom",
		BaseURL:  "https://user:pass@api.example.com/v1",
		Model:    "bad",
	}
	if _, err := router.Polish(t.Context(), badCfg, domain.PolishRequest{Text: "hi"}); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for URL with embedded userinfo, got %v", err)
	}

	// Verify 401/403/404 and ErrCodexUnavailable classify as cooldown-triggering.
	for _, errCase := range []error{
		&ProviderError{Err: ErrUnauthorized, StatusCode: http.StatusUnauthorized},
		&ProviderError{Err: ErrUnauthorized, StatusCode: http.StatusForbidden},
		&ProviderError{Err: ErrUpstream, StatusCode: http.StatusNotFound},
		codexrpc.ErrCodexUnavailable,
	} {
		ok, dur, _, _ := ClassifyFailure(t.Context(), errCase, 60*time.Second)
		if !ok || dur != 60*time.Second {
			t.Fatalf("ClassifyFailure(%v) = (%t, %v), want (true, 60s)", errCase, ok, dur)
		}
	}
}
