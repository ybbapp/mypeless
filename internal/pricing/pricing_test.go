package pricing

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const sample = `{
 "openai":{"models":{"gpt-6.3-astra":{"cost":{"input":10,"output":30,"cache_read":1}},"gpt-5-mini":{"cost":{"input":1,"output":3}}}},
 "anthropic":{"models":{"claude-sonnet-4-6":{"cost":{"input":3,"output":15,"cache_read":0.3,"cache_write":3.75}}}},
 "deepseek":{"models":{"deepseek-chat":{"cost":{"input":1,"output":2,"cache_read":0}}}},
 "google":{"models":{"gemini-2.5-pro":{"cost":{"input":2,"output":5}}}},
 "private-4bit":{"cost":{"input":5,"output":10}}
}`

func TestLookup(t *testing.T) {
	entries, err := parse([]byte(sample))
	if err != nil || len(entries) != 6 {
		t.Fatal(entries, err)
	}
	status := CatalogStatus{entries: entries}
	for query, want := range map[string]string{
		"GPT-6.3-ASTRA": "openai/gpt-6.3-astra", "happeny/gpt-6.3-astra": "openai/gpt-6.3-astra",
		"openrouter/anthropic/claude-sonnet-4-6": "anthropic/claude-sonnet-4-6", "claude-sonnet-4.6": "anthropic/claude-sonnet-4-6",
		"models/gemini-2.5-pro-preview": "google/gemini-2.5-pro", "deepseek-chat:latest": "deepseek/deepseek-chat",
		"gpt-5-mini-2025-08-07": "openai/gpt-5-mini", "gpt-5-mini-turbo": "openai/gpt-5-mini",
		"claude-sonnet-4-6-20250514": "anthropic/claude-sonnet-4-6", "sonnet 4 6": "anthropic/claude-sonnet-4-6",
		"sonnet 3 6": "", "claude-sonnet-4.5": "", "private-4bit": "private-4bit", "": "",
	} {
		price, id, ok := status.Lookup("", query)
		if id != want || ok != (want != "") || price.LocalFree {
			t.Errorf("%s: %s %v %+v", query, id, ok, price)
		}
	}
	for provider, model := range map[string]string{"omlx": "gpt-5-mini", "ollama": "gemini-2.5-pro", "": "unknown-8bit", "custom": "foo.gguf"} {
		price, _, ok := status.Lookup(provider, model)
		if !ok || !price.LocalFree {
			t.Error(model)
		}
	}
}

func TestEstimate(t *testing.T) {
	entries, _ := parse([]byte(sample))
	status := CatalogStatus{entries: entries}
	for _, test := range []struct {
		model                             string
		includes                          bool
		input, read, write, output, saved float64
	}{
		{"gpt-6.3-astra", true, 6, 0.4, 1, 3, 3.6},
		{"claude-sonnet-4-6", false, 3, 0.12, 0.375, 1.5, 1.08},
		{"gemini-2.5-pro", true, 1.2, 0.8, 0.2, 0.5, 0},
		{"deepseek-chat", true, 0.6, 0, 0.1, 0.2, 0.4},
	} {
		price, _, _ := status.Lookup("", test.model)
		cost := Estimate(TokenUsage{InputTokens: 1e6, CacheReadTokens: 4e5, CacheWriteTokens: 1e5, OutputTokens: 1e5, InputIncludesCache: test.includes}, price)
		if cost.InputUSD != test.input || cost.CacheReadUSD != test.read || cost.CacheWriteUSD != test.write || cost.OutputUSD != test.output || cost.CacheSavingsUSD != test.saved || cost.TotalUSD != test.input+test.read+test.write+test.output {
			t.Errorf("%s %+v", test.model, cost)
		}
	}
}

func TestDiskCache(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) { fmt.Fprint(writer, sample) }))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "cache.json")
	catalog := NewCatalog(path, server.Client())
	fresh, err := catalog.EnsureLoaded(t.Context(), server.URL)
	if err != nil || fresh.FromCache || fresh.ModelCount != 6 {
		t.Fatal(fresh, err)
	}
	for _, instance := range []*Catalog{catalog, NewCatalog(path, server.Client())} {
		cached, err := instance.EnsureLoaded(t.Context(), server.URL)
		if err != nil || !cached.FromCache || !cached.UpdatedAt.Equal(fresh.UpdatedAt) {
			t.Fatal(cached, err)
		}
	}
	old := diskCache{server.URL, time.Now().Add(-25 * time.Hour), json.RawMessage(sample)}
	if err := save(path, old); err != nil {
		t.Fatal(err)
	}
	refreshed, err := NewCatalog(path, server.Client()).EnsureLoaded(t.Context(), server.URL)
	if err != nil || refreshed.FromCache {
		t.Fatal(refreshed, err)
	}
	server.Close()
	if err := save(path, old); err != nil {
		t.Fatal(err)
	}
	offline := NewCatalog(path, server.Client())
	stale, err := offline.EnsureLoaded(t.Context(), server.URL)
	if err != nil || !stale.FromCache || !stale.UpdatedAt.Equal(old.UpdatedAt) {
		t.Fatal(stale, err)
	}
	if _, err := offline.Refresh(t.Context(), server.URL); err == nil {
		t.Fatal("refresh must report failure")
	}
	if other, err := offline.EnsureLoaded(t.Context(), server.URL+"/other"); err == nil || other.ModelCount != 0 {
		t.Fatal("cross-source reuse")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestOfflineModelRates(t *testing.T) {
	status := CatalogStatus{SourceURL: DefaultSourceURL}
	for _, tc := range []struct{ provider, model, id string }{
		{"custom", "models/GPT-4o-mini-2024-07-18", "openai/gpt-4o-mini"},
		{"claude", "anthropic/claude-sonnet-4.6@20260217", "anthropic/claude-sonnet-4-6"},
		{"gemini", "models/gemini-2.5-flash-001", "google/gemini-2.5-flash"},
		{"deepseek", "deepseek-v4-pro:latest", "deepseek/deepseek-v4-pro"},
		{"dashscope", "Qwen/Qwen-Plus-2025-04-28", "alibaba/qwen-plus"},
		{"openrouter", "openai/gpt-4o-mini-2024-07-18:nitro", "openrouter/openai/gpt-4o-mini"},
	} {
		price, id, ok := status.Lookup(tc.provider, tc.model)
		if !ok || id != tc.id || price.Input <= 0 || price.LocalFree {
			t.Error(tc, id, price)
		}
	}
	if _, _, ok := status.Lookup("openai", "gpt-4o-nano"); ok {
		t.Fatal("matched wrong tier")
	}
	if _, _, ok := (CatalogStatus{SourceURL: "custom"}).Lookup("openai", "gpt-4o-mini"); ok {
		t.Fatal("custom source inherited default prices")
	}
}
