package phonemic

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/llm"
	"github.com/ybbapp/mypeless/internal/pipeline"
	"github.com/ybbapp/mypeless/internal/storage"
)

type fakeIMEPredictBackend struct {
	testCompute
	canPredict bool
	fn         func(ctx context.Context, req domain.IMEPredictRequest) (domain.IMEPredictResponse, error)
	calls      atomic.Int32
}

func (b *fakeIMEPredictBackend) CanIMEPredict() bool {
	return b.canPredict
}

func (b *fakeIMEPredictBackend) PredictIMECandidate(ctx context.Context, req domain.IMEPredictRequest) (domain.IMEPredictResponse, error) {
	b.calls.Add(1)
	if b.fn != nil {
		return b.fn(ctx, req)
	}
	return domain.IMEPredictResponse{
		OK:         true,
		Candidates: []domain.IMEPredictCandidate{{Text: "今天晚上去哪儿吃饭", Reason: "natural"}},
		LatencyMs:  42,
	}, nil
}

func TestServiceCanServeIMEPredict(t *testing.T) {
	svc := NewService()
	if svc.canServeIMEPredict() {
		t.Fatal("canServeIMEPredict = true without compute backend")
	}

	svc.SetCompute(&testCompute{})
	if svc.canServeIMEPredict() {
		t.Fatal("canServeIMEPredict = true for backend without IMEPredictBackend")
	}

	b := &fakeIMEPredictBackend{canPredict: false}
	svc.SetCompute(b)
	if svc.canServeIMEPredict() {
		t.Fatal("canServeIMEPredict = true when CanIMEPredict returns false")
	}

	b.canPredict = true
	if !svc.canServeIMEPredict() {
		t.Fatal("canServeIMEPredict = false when CanIMEPredict returns true")
	}
}

func TestHandleIMEPredictStatusCodesAndBodyLimit(t *testing.T) {
	svc := NewService()
	backend := &fakeIMEPredictBackend{canPredict: true}
	svc.SetCompute(backend)

	validBody := `{"rawPinyin":"jintianwanshangqunachifan","topLocal":["今天晚上去哪吃饭"],"contextBefore":"刚开完会，"}`

	// Method guard: GET -> 405.
	rec := httptest.NewRecorder()
	svc.handleIMEPredict(rec, httptest.NewRequest(http.MethodGet, "/api/compute/ime/predict", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", rec.Code)
	}

	// Body limit: > 4 KiB (with Content-Length) -> 413.
	oversized := `{"rawPinyin":"jintianwanshang","contextBefore":"` + strings.Repeat("a", imePredictBodyLimit+64) + `"}`
	rec = httptest.NewRecorder()
	svc.handleIMEPredict(rec, httptest.NewRequest(http.MethodPost, "/api/compute/ime/predict", strings.NewReader(oversized)))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized status = %d, want 413", rec.Code)
	}

	// Body limit: > 4 KiB with unknown Content-Length (-1) -> 413.
	reqChunked := httptest.NewRequest(http.MethodPost, "/api/compute/ime/predict", io.NopCloser(strings.NewReader(oversized)))
	reqChunked.ContentLength = -1
	rec = httptest.NewRecorder()
	svc.handleIMEPredict(rec, reqChunked)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("chunked oversized status = %d, want 413", rec.Code)
	}

	// Invalid JSON / invalid request -> 400.
	for _, bad := range []string{
		`{bad-json`,
		`{}`,
		`{"rawPinyin":"short"}`,
		`{"rawPinyin":"BadCase"}`,
		`{"rawPinyin":"jintianwanshang","selectedPrefix":"` + strings.Repeat("字", 33) + `"}`,
	} {
		rec = httptest.NewRecorder()
		svc.handleIMEPredict(rec, httptest.NewRequest(http.MethodPost, "/api/compute/ime/predict", strings.NewReader(bad)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("bad body %q status = %d, want 400", bad, rec.Code)
		}
	}

	// Happy path -> 200 JSON.
	rec = httptest.NewRecorder()
	svc.handleIMEPredict(rec, httptest.NewRequest(http.MethodPost, "/api/compute/ime/predict", strings.NewReader(validBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("happy status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}
	var got domain.IMEPredictResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode 200 JSON: %v", err)
	}
	if !got.OK || len(got.Candidates) != 1 || got.Candidates[0].Text != "今天晚上去哪儿吃饭" || got.LatencyMs != 42 {
		t.Fatalf("unexpected response: %+v", got)
	}

	// 204 cases: CanIMEPredict false, ErrIMEPredictSkipped, timeout, empty candidates.
	t.Run("204 cases", func(t *testing.T) {
		cases := []struct {
			name       string
			canPredict bool
			fn         func(context.Context, domain.IMEPredictRequest) (domain.IMEPredictResponse, error)
		}{
			{
				name:       "cannot predict",
				canPredict: false,
			},
			{
				name:       "skipped",
				canPredict: true,
				fn: func(context.Context, domain.IMEPredictRequest) (domain.IMEPredictResponse, error) {
					return domain.IMEPredictResponse{}, domain.ErrIMEPredictSkipped
				},
			},
			{
				name:       "timeout",
				canPredict: true,
				fn: func(context.Context, domain.IMEPredictRequest) (domain.IMEPredictResponse, error) {
					return domain.IMEPredictResponse{}, context.DeadlineExceeded
				},
			},
			{
				name:       "empty candidates",
				canPredict: true,
				fn: func(context.Context, domain.IMEPredictRequest) (domain.IMEPredictResponse, error) {
					return domain.IMEPredictResponse{OK: true, Candidates: nil, LatencyMs: 12}, nil
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				b := &fakeIMEPredictBackend{canPredict: tc.canPredict, fn: tc.fn}
				s := NewService()
				s.SetCompute(b)
				rec := httptest.NewRecorder()
				s.handleIMEPredict(rec, httptest.NewRequest(http.MethodPost, "/api/compute/ime/predict", strings.NewReader(validBody)))
				if rec.Code != http.StatusNoContent {
					t.Fatalf("%s status = %d body=%q, want 204", tc.name, rec.Code, rec.Body.String())
				}
				if rec.Body.Len() != 0 {
					t.Fatalf("%s 204 body not empty: %q", tc.name, rec.Body.String())
				}
			})
		}
	})
}

func TestHandleIMEPredictConcurrencyLimitTwoSlots(t *testing.T) {
	svc := NewService()
	entered := make(chan struct{}, 2)
	release := make(chan struct{})

	backend := &fakeIMEPredictBackend{
		canPredict: true,
		fn: func(ctx context.Context, req domain.IMEPredictRequest) (domain.IMEPredictResponse, error) {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-release
			return domain.IMEPredictResponse{
				OK:         true,
				Candidates: []domain.IMEPredictCandidate{{Text: "今天晚上去哪儿吃饭", Reason: "natural"}},
				LatencyMs:  10,
			}, nil
		},
	}
	svc.SetCompute(backend)

	body := []byte(`{"rawPinyin":"jintianwanshangqunachifan","topLocal":["今天晚上去哪吃饭"]}`)

	var wg sync.WaitGroup
	results := make([]int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rec := httptest.NewRecorder()
			svc.handleIMEPredict(rec, httptest.NewRequest(http.MethodPost, "/api/compute/ime/predict", bytes.NewReader(body)))
			results[idx] = rec.Code
		}(i)
	}

	// Wait until both slots are actively occupied inside PredictIMECandidate.
	<-entered
	<-entered

	// 3rd concurrent request MUST immediately return 204 No Content without calling backend.
	rec3 := httptest.NewRecorder()
	svc.handleIMEPredict(rec3, httptest.NewRequest(http.MethodPost, "/api/compute/ime/predict", bytes.NewReader(body)))
	if rec3.Code != http.StatusNoContent {
		t.Fatalf("3rd concurrent status = %d, want 204", rec3.Code)
	}
	if backend.calls.Load() != 2 {
		t.Fatalf("backend calls = %d, want 2", backend.calls.Load())
	}

	close(release)
	wg.Wait()
	if results[0] != http.StatusOK || results[1] != http.StatusOK {
		t.Fatalf("in-flight results = %v, want [200 200]", results)
	}

	// After slots drain, a subsequent request must succeed again.
	rec4 := httptest.NewRecorder()
	svc.handleIMEPredict(rec4, httptest.NewRequest(http.MethodPost, "/api/compute/ime/predict", bytes.NewReader(body)))
	if rec4.Code != http.StatusOK {
		t.Fatalf("4th request after drain status = %d, want 200", rec4.Code)
	}
}

func TestHandleIMEPredictEndToEndWithPipelineAndRouter(t *testing.T) {
	var reply atomic.Value
	reply.Store("今天晚上去哪儿吃饭")

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q}}]}`, reply.Load().(string))
	}))
	defer upstream.Close()

	store, err := storage.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	router := llm.NewRouterClient(llm.NewOpenAIClient(nil, llm.WithHTTPClient(upstream.Client())), nil)
	ctrl := pipeline.NewController(pipeline.Deps{Store: store, LLM: router})
	settings := domain.DefaultSettings()
	settings.LLM = domain.LLMConfig{Provider: "custom", BaseURL: upstream.URL, Model: "gpt-4.1-nano"}
	if err := ctrl.UpdateSettings(t.Context(), settings); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}

	svc := NewService()
	svc.SetCompute(ctrl)
	if !svc.canServeIMEPredict() {
		t.Fatal("canServeIMEPredict = false for fast non-Codex pipeline controller")
	}

	body := `{"rawPinyin":"jintianwanshangqunachifan","topLocal":["今天晚上去哪吃饭"]}`

	// 1. Clean candidate -> 200 JSON.
	rec := httptest.NewRecorder()
	svc.handleIMEPredict(rec, httptest.NewRequest(http.MethodPost, "/api/compute/ime/predict", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("clean status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}

	// 2. KEEP -> 204.
	reply.Store("KEEP")
	rec = httptest.NewRecorder()
	svc.handleIMEPredict(rec, httptest.NewRequest(http.MethodPost, "/api/compute/ime/predict", strings.NewReader(body)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("KEEP status = %d, want 204", rec.Code)
	}

	// 3. Duplicate of topLocal[0] -> 204.
	reply.Store("今天晚上去哪吃饭")
	rec = httptest.NewRecorder()
	svc.handleIMEPredict(rec, httptest.NewRequest(http.MethodPost, "/api/compute/ime/predict", strings.NewReader(body)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("dup status = %d, want 204", rec.Code)
	}

	// 4. Hallucination / explanation prefix -> 204.
	reply.Store("好的，我建议用今天晚上去哪儿吃饭")
	rec = httptest.NewRecorder()
	svc.handleIMEPredict(rec, httptest.NewRequest(http.MethodPost, "/api/compute/ime/predict", strings.NewReader(body)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("hallucination status = %d, want 204", rec.Code)
	}

	// 5. Switch to Codex-only -> canServeIMEPredict false & 204.
	settings.LLM = domain.LLMConfig{Provider: string(domain.LLMCodex)}
	if err := ctrl.UpdateSettings(t.Context(), settings); err != nil {
		t.Fatalf("UpdateSettings codex: %v", err)
	}
	if svc.canServeIMEPredict() {
		t.Fatal("canServeIMEPredict = true after switching to Codex-only")
	}
	rec = httptest.NewRecorder()
	svc.handleIMEPredict(rec, httptest.NewRequest(http.MethodPost, "/api/compute/ime/predict", strings.NewReader(body)))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("codex status = %d, want 204", rec.Code)
	}

	// 6. Verify zero history writes across all predictions.
	page, err := store.SearchHistory(t.Context(), domain.HistoryQuery{Limit: 10})
	if err != nil {
		t.Fatalf("SearchHistory: %v", err)
	}
	if len(page.Entries) != 0 {
		t.Fatalf("history entries = %d, want 0", len(page.Entries))
	}
}
