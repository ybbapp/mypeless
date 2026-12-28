package stt

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestOmniKeepsRawModelInHTTPRequestAndEmitsCatalogIDInMetrics(t *testing.T) {
	const rawModel = "voxt-qwen3_asr-00fe8e3ae95c"
	const catalogID = "Qwen3-ASR-1.7B-4bit"

	var mu sync.Mutex
	var gotRequestModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/transcriptions" {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		gotRequestModel = r.FormValue("model")
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "data: {\"type\":\"transcript.text.done\",\"text\":\"你好\",\"generation_metadata\":{\"generated_token_count\":2,\"language\":\"zh\",\"finish_reason\":\"stop\"}}\n\n")
		_, _ = fmt.Fprintf(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	var port int
	_, _ = fmt.Sscanf(strings.TrimPrefix(srv.URL, "http://127.0.0.1:"), "%d", &port)
	engine := NewOmni(nil)
	engine.endpointFn = func(context.Context, string) (*omniLease, error) {
		return &omniLease{
			mgr: NewOmniManager(WithOmniManagerHome(func() (string, error) { return t.TempDir(), nil })),
			ep:  OmniEndpoint{Host: "127.0.0.1", Port: port, ModelID: catalogID, Model: rawModel},
		}, nil
	}

	var metricModel string
	ctx := domain.WithSTTMetricsObserver(t.Context(), func(m domain.STTMetrics) {
		metricModel = m.Model
	})
	samples := make([]float32, 8000)
	for i := range samples {
		if i%2 == 0 {
			samples[i] = 0.2
		} else {
			samples[i] = -0.2
		}
	}
	buf := domain.AudioBuffer{
		Format:  domain.AudioFormat{SampleRate: 16000, Channels: 1},
		Samples: samples,
	}
	res, err := engine.Transcribe(ctx, buf, domain.TranscribeOptions{Config: domain.STTConfig{Provider: domain.STTSGLangOmni, Model: catalogID}})
	if err != nil {
		t.Fatalf("Transcribe failed: %v", err)
	}
	if res.Text != "你好" {
		t.Fatalf("text = %q, want 你好", res.Text)
	}
	mu.Lock()
	reqModel := gotRequestModel
	mu.Unlock()
	if reqModel != rawModel {
		t.Fatalf("HTTP multipart model = %q, want raw %q (must never alter API request model)", reqModel, rawModel)
	}
	if metricModel != catalogID {
		t.Fatalf("emitted metric model = %q, want catalog ID %q", metricModel, catalogID)
	}
}
