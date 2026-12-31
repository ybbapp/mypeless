package pipeline

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/storage"
)

type fakeIMEPredictLLM struct {
	*fakePolishClient
	canPredict bool
	fn         func(ctx context.Context, cfg domain.Settings, req domain.IMEPredictRequest) (string, error)
	calls      atomic.Int32
}

func (f *fakeIMEPredictLLM) CanIMEPredict(domain.Settings) bool {
	return f.canPredict
}

func (f *fakeIMEPredictLLM) PredictIMECandidate(ctx context.Context, cfg domain.Settings, req domain.IMEPredictRequest) (string, error) {
	f.calls.Add(1)
	if f.fn != nil {
		return f.fn(ctx, cfg, req)
	}
	return "KEEP", nil
}

func newIMEPredictTestStore(t *testing.T) *storage.SQLiteStore {
	t.Helper()
	store, err := storage.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func newIMEPredictTestController(t *testing.T, llmClient domain.LLMClient, store domain.Store, clock func() time.Time) *Controller {
	t.Helper()
	if store == nil {
		store = newIMEPredictTestStore(t)
	}
	ctrl := NewController(Deps{
		Store: store,
		LLM:   llmClient,
		Clock: clock,
	})
	return ctrl
}

func TestValidateAndNormalizeIMEPredictRequest(t *testing.T) {
	t.Run("valid and normalizes", func(t *testing.T) {
		longCtx := "一二三四五六七八九十" + "一二三四五六七八九十" + "一二三四五六七八九十" + "一二三四五六七八九十" + "末尾五字"
		req := domain.IMEPredictRequest{
			RawPinyin:      "jin'tian'wan'shang",
			SelectedPrefix: "你好\n\t世界",
			TopLocal: []string{
				"  今天晚上\r\n",
				strings.Repeat("字", 60),
				"  第三条  ",
				"第四条应被裁掉",
			},
			ContextBefore: "前缀\x00\n\t" + longCtx,
			HostID:        "  host-1\n ",
		}
		if err := domain.ValidateAndNormalizeIMEPredictRequest(&req); err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if req.SelectedPrefix != "你好世界" {
			t.Fatalf("SelectedPrefix = %q, want 你好世界", req.SelectedPrefix)
		}
		if len(req.TopLocal) != 3 {
			t.Fatalf("len(TopLocal) = %d, want 3", len(req.TopLocal))
		}
		if req.TopLocal[0] != "今天晚上" || utf8.RuneCountInString(req.TopLocal[1]) != 48 || req.TopLocal[2] != "第三条" {
			t.Fatalf("unexpected TopLocal: %+v", req.TopLocal)
		}
		if utf8.RuneCountInString(req.ContextBefore) != 40 || !strings.HasSuffix(req.ContextBefore, "末尾五字") {
			t.Fatalf("ContextBefore = %q (runes=%d)", req.ContextBefore, utf8.RuneCountInString(req.ContextBefore))
		}
		if strings.ContainsAny(req.ContextBefore, "\x00\n\t") {
			t.Fatalf("ContextBefore still has control chars: %q", req.ContextBefore)
		}
		if req.HostID != "host-1" {
			t.Fatalf("HostID = %q, want host-1", req.HostID)
		}
	})

	invalid := []struct {
		name string
		req  domain.IMEPredictRequest
	}{
		{"too short", domain.IMEPredictRequest{RawPinyin: "nihao"}},
		{"too long", domain.IMEPredictRequest{RawPinyin: strings.Repeat("a", 65)}},
		{"uppercase", domain.IMEPredictRequest{RawPinyin: "JinTian"}},
		{"digits", domain.IMEPredictRequest{RawPinyin: "jintian1"}},
		{"spaces", domain.IMEPredictRequest{RawPinyin: "jin tian"}},
		{"apostrophes only", domain.IMEPredictRequest{RawPinyin: "''''''"}},
		{"prefix too long", domain.IMEPredictRequest{RawPinyin: "jintianwanshang", SelectedPrefix: strings.Repeat("字", 33)}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			req := tc.req
			if err := domain.ValidateAndNormalizeIMEPredictRequest(&req); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestControllerIMEPredictSanitizerAndGuards(t *testing.T) {
	baseReq := domain.IMEPredictRequest{
		RawPinyin: "jintianwanshangqunachifan",
		TopLocal:  []string{"今天晚上去哪吃饭", "今天晚上去拿吃饭"},
	}

	tests := []struct {
		name     string
		req      domain.IMEPredictRequest
		rawOut   string
		wantText string // empty means rejected (0 candidates)
	}{
		{
			name:     "clean improvement",
			req:      baseReq,
			rawOut:   "今天晚上去哪儿吃饭",
			wantText: "今天晚上去哪儿吃饭",
		},
		{
			name:     "trims quotes backticks and takes first line",
			req:      baseReq,
			rawOut:   "  `\"今天晚上去哪儿吃饭\"`\n解释：更口语自然",
			wantText: "今天晚上去哪儿吃饭",
		},
		{
			name:     "strips think tags and chinese quotes",
			req:      baseReq,
			rawOut:   "<think>thinking...</think>「今天晚上去哪儿吃饭」",
			wantText: "今天晚上去哪儿吃饭",
		},
		{
			name:     "strips multiline uppercase think block",
			req:      baseReq,
			rawOut:   "<THINK>\n分析拼音：jin tian wan shang\n候选2更自然\n</THINK>\n今天晚上去哪儿吃饭",
			wantText: "今天晚上去哪儿吃饭",
		},
		{
			name:     "strips think block leaving KEEP rejected",
			req:      baseReq,
			rawOut:   "<think>候选1已经很好了</think>\nKEEP",
			wantText: "",
		},
		{
			name:     "rejects unclosed think tag truncated by max_tokens",
			req:      baseReq,
			rawOut:   "<think>让我分析一下这个拼音句子今天晚上去哪吃饭应该",
			wantText: "",
		},
		{
			name:     "strips stray closing think prefix when template pre-filled open tag",
			req:      baseReq,
			rawOut:   "候选2更符合口语习惯。\n</think>\n今天晚上去哪儿吃饭",
			wantText: "今天晚上去哪儿吃饭",
		},
		{
			name:     "strips trailing unclosed think block",
			req:      baseReq,
			rawOut:   "今天晚上去哪儿吃饭<think>再确认一下",
			wantText: "今天晚上去哪儿吃饭",
		},
		{
			name:     "strips echoed candidate number prefix",
			req:      baseReq,
			rawOut:   "2: 今天晚上去哪儿吃饭",
			wantText: "今天晚上去哪儿吃饭",
		},
		{
			name:     "rejects pure ContextBefore echo",
			req:      domain.IMEPredictRequest{ContextBefore: "刚开完会，大家都很饿，", RawPinyin: "jintianwanshangqunaerchifan", TopLocal: []string{"今天晚上去那儿吃饭"}},
			rawOut:   "刚开完会，大家都很饿，",
			wantText: "",
		},
		{
			name:     "strips echoed ContextBefore prefix and detects duplicate",
			req:      domain.IMEPredictRequest{ContextBefore: "周末天气不错，", RawPinyin: "womenyiqiqugongyuansanbuba", TopLocal: []string{"我们一起去公园散步吧"}},
			rawOut:   "周末天气不错，我们一起去公园散步吧",
			wantText: "",
		},
		{
			name:     "rejects empty",
			req:      baseReq,
			rawOut:   "   \n  ",
			wantText: "",
		},
		{
			name:     "rejects KEEP uppercase",
			req:      baseReq,
			rawOut:   "KEEP",
			wantText: "",
		},
		{
			name:     "rejects keep lowercase with period",
			req:      baseReq,
			rawOut:   "keep.",
			wantText: "",
		},
		{
			name:     "rejects exact duplicate of topLocal[0]",
			req:      baseReq,
			rawOut:   "今天晚上去哪吃饭",
			wantText: "",
		},
		{
			name:     "rejects normalized duplicate with punctuation and spaces",
			req:      baseReq,
			rawOut:   "今天 晚上 去哪 吃饭。",
			wantText: "",
		},
		{
			name:     "rejects prefix concatenated duplicate",
			req:      domain.IMEPredictRequest{RawPinyin: "qunachifan", SelectedPrefix: "今晚", TopLocal: []string{"去哪吃饭"}},
			rawOut:   "今晚去哪吃饭",
			wantText: "",
		},
		{
			name:     "rejects explanation prefix 好的",
			req:      baseReq,
			rawOut:   "好的，今天晚上去哪儿吃饭",
			wantText: "",
		},
		{
			name:     "rejects explanation prefix 建议",
			req:      baseReq,
			rawOut:   "建议：今天晚上去哪儿吃饭",
			wantText: "",
		},
		{
			name:     "rejects explanation prefix 候选",
			req:      baseReq,
			rawOut:   "候选：今天晚上去哪儿吃饭",
			wantText: "",
		},
		{
			name:     "rejects explanation prefix 答案",
			req:      baseReq,
			rawOut:   "答案：今天晚上去哪儿吃饭",
			wantText: "",
		},
		{
			name:     "rejects missing hanzi",
			req:      baseReq,
			rawOut:   "jintian wanshang qu na chifan",
			wantText: "",
		},
		{
			name:     "rejects implausibly short truncation",
			req:      baseReq, // 8 syllables -> min = max(2, 8-2) = 6
			rawOut:   "去吃饭",   // 3 runes < 6
			wantText: "",
		},
		{
			name:     "rejects implausibly long hallucination",
			req:      domain.IMEPredictRequest{RawPinyin: "nihaoma", TopLocal: []string{"你好嘛"}}, // 3 syllables -> max = 10
			rawOut:   "你好吗今天天气真不错我们一起去公园散步吧",                                                    // 19 runes > 10
			wantText: "",
		},
		{
			name:     "accepts jianpin candidate",
			req:      domain.IMEPredictRequest{RawPinyin: "jtwsqncf", TopLocal: []string{"今天晚上去拿吃饭"}},
			rawOut:   "今天晚上去哪吃饭",
			wantText: "今天晚上去哪吃饭",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeIMEPredictLLM{
				fakePolishClient: &fakePolishClient{},
				canPredict:       true,
				fn: func(context.Context, domain.Settings, domain.IMEPredictRequest) (string, error) {
					return tc.rawOut, nil
				},
			}
			ctrl := newIMEPredictTestController(t, fake, nil, nil)
			resp, err := ctrl.PredictIMECandidate(t.Context(), tc.req)
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if tc.wantText == "" {
				if len(resp.Candidates) != 0 {
					t.Fatalf("got candidates %+v, want empty", resp.Candidates)
				}
				return
			}
			if !resp.OK || len(resp.Candidates) != 1 || resp.Candidates[0].Text != tc.wantText || resp.Candidates[0].Reason != "natural" {
				t.Fatalf("got resp %+v, want candidate %q", resp, tc.wantText)
			}
		})
	}
}

func TestControllerIMEPredictHard1200msTimeout(t *testing.T) {
	var observedRemaining time.Duration
	fake := &fakeIMEPredictLLM{
		fakePolishClient: &fakePolishClient{},
		canPredict:       true,
		fn: func(ctx context.Context, _ domain.Settings, _ domain.IMEPredictRequest) (string, error) {
			dl, ok := ctx.Deadline()
			if !ok {
				t.Error("expected context deadline")
				return "", errors.New("no deadline")
			}
			observedRemaining = time.Until(dl)
			<-ctx.Done()
			return "", ctx.Err()
		},
	}
	ctrl := newIMEPredictTestController(t, fake, nil, nil)
	// First verify the default timeout constant is 1200ms.
	if got := ctrl.imePredictBreaker().effectiveTimeout(); got != 1200*time.Millisecond {
		t.Fatalf("default timeout = %v, want 1200ms", got)
	}
	// Run with a short override so the test completes quickly while exercising the exact context.WithTimeout path.
	ctrl.imePredictBreaker().timeoutOverrideNano.Store(int64(40 * time.Millisecond))

	started := time.Now()
	_, err := ctrl.PredictIMECandidate(t.Context(), domain.IMEPredictRequest{RawPinyin: "jintianwanshang"})
	elapsed := time.Since(started)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if observedRemaining <= 0 || observedRemaining > 60*time.Millisecond {
		t.Fatalf("observed deadline remaining = %v, expected <= 60ms", observedRemaining)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
}

func TestControllerIMEPredictCircuitBreakerAndReset(t *testing.T) {
	var mu sync.Mutex
	now := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	var mode atomic.Int32 // 0 = timeout, 1 = success, 2 = caller cancel
	fake := &fakeIMEPredictLLM{
		fakePolishClient: &fakePolishClient{},
		canPredict:       true,
		fn: func(ctx context.Context, _ domain.Settings, _ domain.IMEPredictRequest) (string, error) {
			switch mode.Load() {
			case 0:
				return "", context.DeadlineExceeded
			case 1:
				return "今天晚上去哪儿吃饭", nil
			default:
				return "", context.Canceled
			}
		},
	}
	ctrl := newIMEPredictTestController(t, fake, nil, clock)
	req := domain.IMEPredictRequest{RawPinyin: "jintianwanshangqunachifan", TopLocal: []string{"今天晚上去哪吃饭"}}

	// 2 consecutive timeouts followed by 1 success must reset the counter (breaker stays closed).
	for i := 0; i < 2; i++ {
		if _, err := ctrl.PredictIMECandidate(t.Context(), req); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("timeout #%d err = %v", i+1, err)
		}
	}
	mode.Store(1)
	if resp, err := ctrl.PredictIMECandidate(t.Context(), req); err != nil || len(resp.Candidates) != 1 {
		t.Fatalf("success after 2 timeouts failed: resp=%+v err=%v", resp, err)
	}

	// Caller cancellation must NOT increment timeout counter.
	mode.Store(2)
	for i := 0; i < 5; i++ {
		if _, err := ctrl.PredictIMECandidate(t.Context(), req); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel #%d err = %v", i+1, err)
		}
	}

	// Now 3 consecutive timeouts must open the 60s cooldown.
	mode.Store(0)
	for i := 0; i < 3; i++ {
		if _, err := ctrl.PredictIMECandidate(t.Context(), req); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("breaker timeout #%d err = %v", i+1, err)
		}
	}
	callsAtOpen := fake.calls.Load()

	// During the 60s cooldown, calls return ErrIMEPredictSkipped immediately without invoking LLM.
	advance(59 * time.Second)
	for i := 0; i < 3; i++ {
		if _, err := ctrl.PredictIMECandidate(t.Context(), req); !errors.Is(err, domain.ErrIMEPredictSkipped) {
			t.Fatalf("cooldown call #%d err = %v, want ErrIMEPredictSkipped", i+1, err)
		}
	}
	if fake.calls.Load() != callsAtOpen {
		t.Fatalf("LLM was called during cooldown: before=%d after=%d", callsAtOpen, fake.calls.Load())
	}

	// After 60s expires, a successful call passes through and resets the breaker.
	advance(2 * time.Second)
	mode.Store(1)
	resp, err := ctrl.PredictIMECandidate(t.Context(), req)
	if err != nil || len(resp.Candidates) != 1 || resp.Candidates[0].Text != "今天晚上去哪儿吃饭" {
		t.Fatalf("post-cooldown call failed: resp=%+v err=%v", resp, err)
	}
	if fake.calls.Load() != callsAtOpen+1 {
		t.Fatalf("expected LLM call after cooldown expiry, calls=%d", fake.calls.Load())
	}

	// Verify counter was reset: 2 timeouts after recovery must NOT immediately re-open breaker.
	mode.Store(0)
	for i := 0; i < 2; i++ {
		if _, err := ctrl.PredictIMECandidate(t.Context(), req); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("post-reset timeout #%d err = %v", i+1, err)
		}
	}
	mode.Store(1)
	if resp, err := ctrl.PredictIMECandidate(t.Context(), req); err != nil || len(resp.Candidates) != 1 {
		t.Fatalf("expected breaker still closed after 2 timeouts: resp=%+v err=%v", resp, err)
	}
}

func TestControllerIMEPredictZeroHistoryZeroCapsuleZeroTextLog(t *testing.T) {
	store := newIMEPredictTestStore(t)
	fake := &fakeIMEPredictLLM{
		fakePolishClient: &fakePolishClient{},
		canPredict:       true,
		fn: func(context.Context, domain.Settings, domain.IMEPredictRequest) (string, error) {
			return "秘密句子去哪儿吃饭", nil
		},
	}
	ctrl := newIMEPredictTestController(t, fake, store, nil)
	beforeSnap := ctrl.Snapshot()

	var logBuf bytes.Buffer
	prevOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(prevOut)

	req := domain.IMEPredictRequest{
		RawPinyin:     "mimijuziqunachifan",
		TopLocal:      []string{"秘密句子去哪吃饭"},
		ContextBefore: "机密上下文内容",
	}
	resp, err := ctrl.PredictIMECandidate(t.Context(), req)
	if err != nil || len(resp.Candidates) != 1 {
		t.Fatalf("PredictIMECandidate failed: resp=%+v err=%v", resp, err)
	}

	// Zero history writes.
	page, err := store.SearchHistory(t.Context(), domain.HistoryQuery{Limit: 10})
	if err != nil {
		t.Fatalf("SearchHistory: %v", err)
	}
	if len(page.Entries) != 0 {
		t.Fatalf("history entries = %d, want 0", len(page.Entries))
	}

	// Zero desktop capsule mutations.
	afterSnap := ctrl.Snapshot()
	if afterSnap.Revision != beforeSnap.Revision || afterSnap.Capsule.Phase != domain.CapsuleIdle ||
		afterSnap.Capsule.PolishedText != "" || afterSnap.Capsule.ResultText != "" || afterSnap.Capsule.PartialText != "" {
		t.Fatalf("capsule mutated: before=%+v after=%+v", beforeSnap.Capsule, afterSnap.Capsule)
	}

	// Zero user text/pinyin logging.
	logged := logBuf.String()
	for _, secret := range []string{"mimijuziqunachifan", "机密上下文内容", "秘密句子去哪吃饭", "秘密句子去哪儿吃饭"} {
		if strings.Contains(logged, secret) {
			t.Fatalf("log leaked user text %q: %s", secret, logged)
		}
	}
}

func TestControllerCanIMEPredictFalseWhenUnavailable(t *testing.T) {
	// Plain LLMClient not implementing IMEPredictClient.
	ctrl1 := newIMEPredictTestController(t, &fakePolishClient{}, nil, nil)
	if ctrl1.CanIMEPredict() {
		t.Fatal("CanIMEPredict = true for non-IMEPredictClient")
	}
	if _, err := ctrl1.PredictIMECandidate(t.Context(), domain.IMEPredictRequest{RawPinyin: "jintianwanshang"}); !errors.Is(err, domain.ErrIMEPredictSkipped) {
		t.Fatalf("err = %v, want ErrIMEPredictSkipped", err)
	}

	// Client reports CanIMEPredict == false (e.g. Codex-only or slow reasoner).
	ctrl2 := newIMEPredictTestController(t, &fakeIMEPredictLLM{fakePolishClient: &fakePolishClient{}, canPredict: false}, nil, nil)
	if ctrl2.CanIMEPredict() {
		t.Fatal("CanIMEPredict = true when client returns false")
	}
	if _, err := ctrl2.PredictIMECandidate(t.Context(), domain.IMEPredictRequest{RawPinyin: "jintianwanshang"}); !errors.Is(err, domain.ErrIMEPredictSkipped) {
		t.Fatalf("err = %v, want ErrIMEPredictSkipped", err)
	}
}
