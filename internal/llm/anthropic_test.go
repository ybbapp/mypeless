package llm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestAnthropicProfileMessages(t *testing.T) {
	client := NewOpenAIClient(&memSecrets{data: map[string][]byte{"slot": []byte("test")}}, WithHTTPClient(newHandlerClient(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "test" || r.Header.Get("anthropic-version") == "" || r.Header.Get("X-Team") != "team" || r.Header.Get("Authorization") != "" {
			t.Fatal(r.URL.Path, r.Header)
		}
		var body struct {
			System   string
			Messages []chatMessage
			Stream   bool
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.System == "" || len(body.Messages) != 1 || body.Messages[0].Role != "user" {
			t.Fatal(body, err)
		}
		if body.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintln(w, `data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"ok"}}

data: {"type":"message_stop"}`)
			return
		}
		fmt.Fprint(w, `{"content":[{"type":"text","text":"ok"}]}`)
	})))
	p := domain.ProviderProfile{ID: "test", Name: "Test", Protocol: domain.ProtocolAnthropic, Enabled: true, BaseURL: "https://example.org/v1", Capabilities: []string{"llm"}, CredentialKey: "slot", DefaultLLMModel: "test", CustomHeaders: map[string]string{"X-Team": "team"}}
	cfg, err := (domain.Settings{Providers: []domain.ProviderProfile{p}}).ResolveLLM(domain.LLMConfig{ProviderID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	req := domain.TranslateRequest{Text: "hello", TargetLanguage: "zh"}
	if result, err := client.Translate(t.Context(), cfg, req); err != nil || result != "ok" {
		t.Fatal(result, err)
	}
	var delta string
	if result, err := client.TranslateStream(t.Context(), cfg, req, func(s string) { delta += s }); err != nil || result != "ok" || delta != "ok" {
		t.Fatal(result, delta, err)
	}
}
