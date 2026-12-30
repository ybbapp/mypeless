package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/profile"
	"github.com/ybbapp/mypeless/internal/scenes"
	"github.com/ybbapp/mypeless/internal/stt"
)

func TestDetectLiveRevision(t *testing.T) {
	for _, tc := range []struct{ prev, next, delta, oldSpan, newSpan string }{
		{"帮我定明天下午三点的会议", "帮我定后天上午十点的会议", "不对，改成后天上午十点", "明天下午三点", "后天上午十点"},
		{"Use POST here", "Use PUT here", "Actually use PUT", "POST", "PUT"},
		{"先用 SenseVoiceSmall 测一下", "先用 Qwen3-ASR 1.7B 测一下", "改成 Qwen3-ASR 1.7B", "SenseVoiceSmall", "Qwen3-ASR 1.7B"},
		{"预算五千块左右", "预算八千块左右", "改为八千", "五千块", "八千块"},
		{"我们先检查接口", "我们先检查接口，然后看看日志", "然后看看日志", "", ""},
		{"我们先检查接口。", "我们先检查接口，看看是不是坏了", "看看是不是坏了", "", ""},
		{"检查接口", "检查接口不对", "不对", "", ""},
		{"先跑测试", "先跑单元测试", "改成单元测试", "", ""},
		{"把这个重要接口的请求方法改为POST", "PUT", "改为PUT", "", ""},
	} {
		oldSpan, newSpan, ok := detectLiveRevision(tc.prev, tc.next, tc.delta)
		if ok != (tc.oldSpan != "") || oldSpan != tc.oldSpan || newSpan != tc.newSpan {
			t.Errorf("%q → %q: got %q → %q (%v)", tc.prev, tc.next, oldSpan, newSpan, ok)
		}
	}
	if validLiveDraft(domain.LivePolishRequest{PrevDraft: "把这个重要接口的请求方法改为POST", Delta: "改为PUT"}, "PUT") {
		t.Fatal("accepted truncated draft")
	}
}

type liveTestClient struct {
	*fakePolishClient
	requests  chan domain.LivePolishRequest
	replies   chan string
	cancelled chan struct{}
}

func (client *liveTestClient) PolishLiveDelta(ctx context.Context, _ domain.LLMConfig, req domain.LivePolishRequest) (string, error) {
	client.requests <- req
	select {
	case <-ctx.Done():
		close(client.cancelled)
		return "", ctx.Err()
	case reply := <-client.replies:
		domain.EmitLLMUsage(ctx, domain.LLMCallUsage{InputTokens: 30, OutputTokens: 10, DurationMS: 500})
		return reply, nil
	}
}

func liveTestFixture(t *testing.T) (*Controller, <-chan domain.AppSnapshot, *liveTestClient, *fakeNative, func(string)) {
	t.Helper()
	var latest string
	started := make(chan func(domain.PartialTranscript), 1)
	engine := &fakeStreamEngine{
		fakeSTTEngine: &fakeSTTEngine{id: domain.STTAppleSpeech},
		start: func(_ context.Context, _ domain.TranscribeOptions, partial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
			started <- partial
			return &fakeStreamSession{cancel: func() {}, finish: func(context.Context) (domain.Transcription, error) {
				return domain.Transcription{Text: latest}, nil
			}}, nil
		},
	}
	client := &liveTestClient{fakePolishClient: &fakePolishClient{polish: func(_ context.Context, req domain.PolishRequest) (string, error) { return req.Text, nil }}, requests: make(chan domain.LivePolishRequest, 10), replies: make(chan string, 1), cancelled: make(chan struct{})}
	native := &fakeNative{activeApp: domain.ActiveAppContext{BundleID: "test.editor"}}
	ctrl, sub := dictationFixture(t, Deps{Audio: &fakeAudio{stopBuf: domain.AudioBuffer{Duration: time.Second}}, Native: native, LLM: client}, engine, func(settings *domain.Settings) {
		settings.AutoPolish = true
		settings.LiveStreaming = true
		settings.LLM = domain.LLMConfig{Provider: "omlx", Model: "test"}
	})
	// Disable production live-polish guardrails for fast unit tests of orthogonal
	// revision/anchoring/cancellation mechanics; guardrails are tested separately
	// with unmodified NewController defaults below.
	ctrl.livePolishMinRecording = 0
	ctrl.livePolishMinRunes = 0
	ctrl.livePolishMinInterval = 0
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	partial := awaitValue(t, started)
	return ctrl, sub, client, native, func(text string) { latest = text; partial(domain.PartialTranscript{Text: text, Language: "zh-CN"}) }
}

func TestLivePauseBoundary(t *testing.T) {
	const first = "明天下午三点开会。"
	for _, scenario := range []struct{ delta, next string }{
		{"然后记得带电脑", "明天下午三点开会，然后记得带电脑。"},
		{"不对，改成后天上午十点", "后天上午十点开会。"},
	} {
		t.Run(scenario.delta, func(t *testing.T) {
			ctrl, sub, client, _, emit := liveTestFixture(t)
			emit(first)
			awaitValue(t, client.requests)
			client.replies <- first
			waitForSnapshot(t, sub, func(domain.AppSnapshot) bool {
				ctrl.mu.Lock()
				defer ctrl.mu.Unlock()
				return ctrl.rec.live.draft == first
			})
			emit("明天下午三点开会，" + scenario.delta)
			if got := ctrl.Snapshot().Capsule.PartialText; got != first+scenario.delta {
				t.Fatal(got)
			}
			if req := awaitValue(t, client.requests); req.PrevDraft != first || req.Delta != scenario.delta {
				t.Fatal(req)
			}
			client.replies <- scenario.next
			snap := waitForSnapshot(t, sub, func(snap domain.AppSnapshot) bool { return snap.Capsule.PartialText == scenario.next })
			revision := snap.Capsule.LiveRevision
			if scenario.delta == "然后记得带电脑" {
				if revision != nil {
					t.Fatal(revision)
				}
			} else if revision == nil || revision.OldText != "明天下午三点" || revision.NewText != "后天上午十点" {
				t.Fatal(revision)
			}
		})
	}
}

func TestLiveShortPauseAndInFlightCorrection(t *testing.T) {
	ctrl, sub, client, _, emit := liveTestFixture(t)
	emit("明天三点")
	if req := awaitValue(t, client.requests); req.Delta != "明天三点" {
		t.Fatal(req)
	}
	client.replies <- "明天三点。"
	waitForSnapshot(t, sub, func(snap domain.AppSnapshot) bool { return snap.Capsule.PartialText == "明天三点。" })
	emit("明天三点，不对改到五点。")
	if req := awaitValue(t, client.requests); req.PrevDraft != "明天三点。" || req.Delta != "，不对改到五点。" {
		t.Fatal(req)
	}
	if got := ctrl.Snapshot().Capsule.PartialText; got != "明天三点。不对改到五点。" {
		t.Fatal(got)
	}
	emit("明天三点，不对改到五点，然后记得带电脑")
	client.replies <- "明天五点。"
	snap := waitForSnapshot(t, sub, func(snap domain.AppSnapshot) bool { return snap.Capsule.LiveRevision != nil })
	if rev := snap.Capsule.LiveRevision; rev.OldText != "三点" || rev.NewText != "五点" || snap.Capsule.PartialText != "明天五点。然后记得带电脑" {
		t.Fatal(snap.Capsule, rev)
	}
	if req := awaitValue(t, client.requests); req.PrevDraft != "明天五点。" || req.Delta != "然后记得带电脑" {
		t.Fatal(req)
	}
	client.replies <- "明天五点，然后记得带电脑。"
}

func TestLiveSingleUtteranceCorrection(t *testing.T) {
	_, sub, client, _, emit := liveTestFixture(t)
	emit("明天下午三点开会，不对改成后天上午十点")
	if req := awaitValue(t, client.requests); req.PrevDraft != "" {
		t.Fatal(req)
	}
	client.replies <- "后天上午十点开会。"
	snap := waitForSnapshot(t, sub, func(snap domain.AppSnapshot) bool { return snap.Capsule.LiveRevision != nil })
	if rev := snap.Capsule.LiveRevision; rev.OldText != "明天下午三点" || rev.NewText != "后天上午十点" {
		t.Fatal(rev)
	}
}

func TestLocalEditFeedsChangedSpan(t *testing.T) {
	old, neu, ok := localEdit("明天下午三点开会。", "明天下午五点开会。")
	if !ok || old != "三" || neu != "五" {
		t.Fatal(old, neu, ok)
	}
	if _, _, ok := localEdit("明天下午三点开会。", "今天不用开会了"); ok {
		t.Fatal("unrelated rewrite looked local")
	}
	ctrl, sub, client, _, emit := liveTestFixture(t)
	emit("明天下午三点开会")
	awaitValue(t, client.requests)
	client.replies <- "明天下午三点开会。"
	waitForSnapshot(t, sub, func(snap domain.AppSnapshot) bool { return snap.Capsule.PartialText == "明天下午三点开会。" })
	emit("明天下午五点开会")
	if req := awaitValue(t, client.requests); req.PrevDraft != "明天下午三点开会。" || req.Replace != "三" || req.Delta != "五" {
		t.Fatal(req)
	}
	client.replies <- "明天下午五点开会。"
	waitForSnapshot(t, sub, func(snap domain.AppSnapshot) bool { return snap.Capsule.PartialText == "明天下午五点开会。" })
	if err := ctrl.CancelRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestLiveMinorRewrite(t *testing.T) {
	live := livePolish{appliedRaw: "明天下午三点开会。", draft: "明天下午三点开会。"}
	if delta, tail, keep := live.tails("明天下午三点散会，然后出发"); keep || delta != "明天下午三点散会，然后出发" || tail != delta {
		t.Fatal(delta, tail, keep)
	}
	if _, _, keep := live.tails("今天不用开会了"); keep {
		t.Fatal("retained unrelated draft")
	}
}

func TestLivePolishSingleFlight(t *testing.T) {
	ctrl, sub, client, native, emit := liveTestFixture(t)
	const first = "嗯帮我定明天下午三点的会议"
	const draft = "帮我定明天下午三点的会议"
	const extra = "再邀请项目经理"
	const delta = "不对，改成后天上午十点"
	emit(first)
	if req := awaitValue(t, client.requests); req.Delta != first {
		t.Fatal(req)
	}
	emit(first + "再邀请")
	emit(first + extra)
	if got := ctrl.Snapshot().Capsule.PartialText; got != first+extra {
		t.Fatal(got)
	}
	client.replies <- draft
	waitForSnapshot(t, sub, func(snap domain.AppSnapshot) bool { return snap.Capsule.PartialText == draft+extra })
	if req := awaitValue(t, client.requests); req.Delta != extra || req.PrevDraft != draft {
		t.Fatal(req)
	}
	client.replies <- draft + "，" + extra
	ordinary := waitForSnapshot(t, sub, func(snap domain.AppSnapshot) bool { return snap.Capsule.PartialText == draft+"，"+extra })
	if ordinary.Capsule.LiveRevision != nil {
		t.Fatal(ordinary)
	}
	emit(first + extra + delta)
	if req := awaitValue(t, client.requests); req.Delta != delta {
		t.Fatal(req)
	}
	client.replies <- "帮我定后天上午十点的会议，再邀请项目经理"
	updated := waitForSnapshot(t, sub, func(snap domain.AppSnapshot) bool { return snap.Capsule.LiveRevision != nil })
	if rev := *updated.Capsule.LiveRevision; rev != (domain.LiveRevision{Revision: 1, OldText: "明天下午三点", NewText: "后天上午十点"}) {
		t.Fatal(rev)
	}
	emit(first + extra + delta + "改成九点")
	awaitValue(t, client.requests)
	const final = "帮我定后天上午九点的会议，再邀请项目经理"
	client.replies <- final
	waitForSnapshot(t, sub, func(snap domain.AppSnapshot) bool {
		return snap.Capsule.LiveRevision != nil && snap.Capsule.LiveRevision.Revision == 2 && snap.Capsule.PartialText == final
	})
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	if state := awaitPhase(t, sub, domain.CapsuleSuccess); state.LiveRevision != nil {
		t.Fatal(state)
	}
	page, err := ctrl.SearchHistory(t.Context(), domain.HistoryQuery{})
	if err != nil || len(page.Entries) != 1 || page.Entries[0].LLMInputTokens != 120 || page.Entries[0].LLMOutputTokens != 40 || !page.Entries[0].LLMLocalFree {
		t.Fatal(page, err)
	}
	native.mu.Lock()
	defer native.mu.Unlock()
	// Stop no longer reuses the live draft. The final transcript is polished normally.
	raw := first + extra + delta + "改成九点"
	if len(native.injections) != 1 || native.injections[0].Text != raw {
		t.Fatal(native.injections)
	}
}

func TestLiveBudget(t *testing.T) {
	ctrl, _, client, _, emit := liveTestFixture(t)
	if _, err := ctrl.deps.Usage.RecordUsage(t.Context(), domain.UsageEvent{CreatedAt: time.Now(), CostUSD: 1}); err != nil {
		t.Fatal(err)
	}
	ctrl.mu.Lock()
	rec := ctrl.rec
	rec.settings.CostSafety.DailyBudgetEnabled = true
	ctrl.mu.Unlock()
	cloud := &recordingSession{settings: rec.settings}
	cloud.settings.LLM = domain.LLMConfig{Provider: "cloud", BaseURL: "https://example.invalid"}
	if !ctrl.liveBudgetReached(t.Context(), cloud) {
		t.Fatal("cloud request allowed")
	}
	emit("请帮我查一下明天的日程")
	awaitValue(t, client.requests)
	if err := ctrl.CancelRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestLivePolishDiscardsRewrittenPartial(t *testing.T) {
	ctrl, sub, client, _, emit := liveTestFixture(t)
	emit("我们先检查接口")
	awaitValue(t, client.requests)
	emit("我们先检查日志")
	client.replies <- "先检查接口。"
	if req := awaitValue(t, client.requests); req.PrevDraft != "" || req.Delta != "我们先检查日志" {
		t.Fatal(req)
	}
	if got := ctrl.Snapshot().Capsule.PartialText; got != "我们先检查日志" {
		t.Fatal(got)
	}
	client.replies <- "先检查日志。"
	waitForSnapshot(t, sub, func(snap domain.AppSnapshot) bool { return snap.Capsule.PartialText == "先检查日志。" })
	emit("我们先检查日志再部署")
	if got := ctrl.Snapshot().Capsule.PartialText; got != "先检查日志。再部署" {
		t.Fatal(got)
	}
	if err := ctrl.CancelRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestLivePolishCancellation(t *testing.T) {
	for _, action := range []string{"cancel", "stop"} {
		t.Run(action, func(t *testing.T) {
			ctrl, sub, client, _, emit := liveTestFixture(t)
			emit("帮我定明天的会议")
			awaitValue(t, client.requests)
			end, phase := ctrl.CancelRecording, domain.CapsuleCancelled
			if action == "stop" {
				end, phase = ctrl.StopRecording, domain.CapsuleSuccess
			}
			if err := end(t.Context()); err != nil {
				t.Fatal(err)
			}
			awaitValue(t, client.cancelled)
			if state := awaitPhase(t, sub, phase); state.LiveRevision != nil {
				t.Fatal(state)
			}
		})
	}
}

func TestLiveRewriteBoundaries(t *testing.T) {
	live := livePolish{appliedRaw: "明天下午三点开会", draft: "明天下午三点开会。"}
	req := live.request("明天三点开会")
	if req.Replace != "下午" || req.Delta != "" || !validLiveDraft(req, "明天三点开会。") || validLiveDraft(req, "明天五点开会。") {
		t.Fatal(req)
	}
	for _, tc := range []struct{ raw, draft, next string }{
		{live.appliedRaw, live.draft, "明天下午三点准时开会"},
		{live.appliedRaw, "明天下午3点开会。", "明天下午五点开会"},
		{live.appliedRaw, "三组明天下午三点开会。", "明天下午五点开会"},
		{"三组明天下午三点开会", live.draft, "三组明天下午五点开会"},
	} {
		l := livePolish{appliedRaw: tc.raw, draft: tc.draft}
		if r := l.request(tc.next); r.PrevDraft != "" || r.Replace != "" || r.Delta != tc.next {
			t.Fatal(r)
		}
		if _, display, keep := l.tails(tc.next); keep || display != tc.next {
			t.Fatal(display)
		}
	}
	for _, draft := range []string{"明天下午3点开会。", "三组明天下午三点开会。"} {
		if validLiveDraft(domain.LivePolishRequest{PrevDraft: draft, Replace: "三", Delta: "五"}, "明天下午五点开会。") {
			t.Fatal(draft)
		}
	}
}

func TestLiveDeletionAndMarkers(t *testing.T) {
	ctrl, sub, client, _, emit := liveTestFixture(t)
	emit("明天下午三点开会")
	awaitValue(t, client.requests)
	client.replies <- "【明天下午】【三点开会。】"
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool { return s.Capsule.PartialText == "明天下午三点开会。" })
	emit("明天三点开会")
	if req := awaitValue(t, client.requests); req.Replace != "下午" || req.Delta != "" {
		t.Fatal(req)
	}
	client.replies <- "明天】【三点开会。"
	waitForSnapshot(t, sub, func(s domain.AppSnapshot) bool { return s.Capsule.PartialText == "明天三点开会。" })
	if domain.StripPolishMarkers("【重要】", "【重要】") != "【重要】" {
		t.Fatal("lost source brackets")
	}
	if err := ctrl.CancelRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestLivePolishShortSpeechDebounceAndStopNoRace(t *testing.T) {
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	var latest string
	started := make(chan func(domain.PartialTranscript), 1)
	engine := &fakeStreamEngine{
		fakeSTTEngine: &fakeSTTEngine{id: domain.STTAppleSpeech},
		start: func(_ context.Context, _ domain.TranscribeOptions, partial func(domain.PartialTranscript)) (domain.StreamingSTTSession, error) {
			started <- partial
			return &fakeStreamSession{cancel: func() {}, finish: func(context.Context) (domain.Transcription, error) {
				return domain.Transcription{Text: latest}, nil
			}}, nil
		},
	}

	var polishReqs []domain.PolishRequest
	var polishMu sync.Mutex
	client := &liveTestClient{
		fakePolishClient: &fakePolishClient{polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
			polishMu.Lock()
			polishReqs = append(polishReqs, req)
			polishMu.Unlock()
			return req.Text, nil
		}},
		requests:  make(chan domain.LivePolishRequest, 10),
		replies:   make(chan string, 4),
		cancelled: make(chan struct{}),
	}

	dir := t.TempDir()
	vocab, err := stt.OpenVocabulary(filepath.Join(dir, "vocab.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := vocab.SetWord("Mypeless", true); err != nil {
		t.Fatal(err)
	}
	prof := profile.NewStore(dir)
	if err := prof.EnsureInitialized("保持原意，技术术语准确。", vocab, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scenes", "cursor.md"), []byte("---\napps: [Cursor]\nscene: code_comment\n---\n代码注释简洁直接。\n"), 0600); err != nil {
		t.Fatal(err)
	}

	native := &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Cursor", BundleID: "com.todesktop.230313mzl4w4u92"}}
	// Use unmodified NewController production guardrails (3.5s, 24 runes, 1.5s).
	ctrl, sub := dictationFixture(t, Deps{
		Audio:      &fakeAudio{stopBuf: domain.AudioBuffer{Duration: 6 * time.Second}},
		Native:     native,
		Profile:    prof,
		Vocabulary: vocab,
		LLM:        client,
		Clock:      clock,
	}, engine, func(settings *domain.Settings) {
		settings.AutoPolish = true
		settings.LiveStreaming = true
		settings.DisablePolishFastPath = true
		settings.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost/v1", Model: "gpt-test"}
	})
	if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
		t.Fatal(err)
	}
	emitRaw := awaitValue(t, started)
	emit := func(text string) {
		latest = text
		emitRaw(domain.PartialTranscript{Text: text, Language: "zh"})
	}

	// 1. Short recording (< 3.5s) even with >= 24 runes must NOT trigger live_polish.
	longFirst := "我们先检查一下服务端缓存命中率为什么一直显示为零点零零的根因"
	advance(2 * time.Second)
	emit(longFirst)
	select {
	case req := <-client.requests:
		t.Fatalf("triggered live_polish before 3.5s: %+v", req)
	case <-time.After(50 * time.Millisecond):
	}

	// 2. Recording >= 3.5s with < 24 runes must NOT trigger live_polish.
	advance(2 * time.Second) // t = 4.0s
	emit("只有十个字的短语音")
	select {
	case req := <-client.requests:
		t.Fatalf("triggered live_polish with < 24 runes: %+v", req)
	case <-time.After(50 * time.Millisecond):
	}

	// 3. Recording >= 3.5s AND >= 24 runes triggers live_polish #1.
	emit(longFirst)
	firstLive := awaitValue(t, client.requests)
	client.replies <- longFirst + "。"
	waitForSnapshot(t, sub, func(snap domain.AppSnapshot) bool {
		return snap.Capsule.PartialText == longFirst+"。"
	})

	// 4. Within 1.5s minimum interval, even >= 24 new runes must be debounced.
	secondPart := "然后把系统提示词改造成严格三层前缀结构并加上缓存路由键透传"
	advance(500 * time.Millisecond)
	emit(longFirst + secondPart)
	select {
	case req := <-client.requests:
		t.Fatalf("violated 1.5s debounce interval: %+v", req)
	case <-time.After(50 * time.Millisecond):
	}

	// 5. After >= 1.5s elapsed, live_polish #2 fires.
	advance(1200 * time.Millisecond)
	emit(longFirst + secondPart + "。")
	secondLive := awaitValue(t, client.requests)

	// 6. While live_polish #2 is in-flight, new tail text arrives AND user releases PTT (StopRecording).
	// Stopping must NEVER fire a trailing 3rd live_polish request for `rest != ""`.
	emit(longFirst + secondPart + "。另外还要把词库异步抽取改成批量合并队列防止频繁打碎缓存前缀")
	if err := ctrl.StopRecording(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitPhase(t, sub, domain.CapsuleSuccess)
	select {
	case req := <-client.requests:
		t.Fatalf("unexpected trailing live_polish request after stopping: %+v", req)
	case <-time.After(50 * time.Millisecond):
	}

	// 7. Verify PolishLiveDelta and final Polish share 100% byte-identical system prompt and prompt_cache_key.
	polishMu.Lock()
	defer polishMu.Unlock()
	if len(polishReqs) != 1 {
		t.Fatalf("expected 1 final polish request, got %d", len(polishReqs))
	}
	liveSys1, _ := scenes.BuildLivePolishPrompt(firstLive)
	liveSys2, _ := scenes.BuildLivePolishPrompt(secondLive)
	finalSys, _ := scenes.BuildPolishPrompt(polishReqs[0])
	if liveSys1 != finalSys || liveSys2 != finalSys {
		t.Fatal("live_polish and final polish system prompts are not byte-identical")
	}
	if firstLive.PromptCacheKey == "" || firstLive.PromptCacheKey != polishReqs[0].PromptCacheKey || secondLive.PromptCacheKey != polishReqs[0].PromptCacheKey {
		t.Fatalf("cache keys diverged: live1=%q live2=%q final=%q", firstLive.PromptCacheKey, secondLive.PromptCacheKey, polishReqs[0].PromptCacheKey)
	}
}
