package mobileapp

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestDictStatusCardRenderingAndTiers(t *testing.T) {
	view := render(t, func(remote *app) {
		remote.connected = false
		remote.settings = true
		remote.dictStatus = imeDictStatus{
			Tier:              "seed",
			Version:           "seed",
			WordCountEstimate: 20000,
			LastSyncSource:    "seed",
		}
	})
	now := view.remote.now()

	// 1. Seed tier with 0 personal & 0 domains: shows Basic pill, concise summary, Sync Now; hides Clear Personal.
	view.bounds("拼音词库")
	view.bounds("基础词库")
	view.bounds("约 2 万词 · 连上电脑或 Wi-Fi 自动升级完整词库")
	view.bounds("立即同步")
	if view.HasText("清除个人词库") {
		t.Fatalf("Clear Personal should be hidden when personalCount == 0 && packStatus == \"\": %v", view.Texts())
	}

	// 2. Full tier (without LM) + personal + domains + LAN sync time.
	view.remote.applyDictStatus(imeDictStatus{
		Tier:              "full",
		Version:           "v2-abcdef",
		WordCountEstimate: 265410,
		LMInstalled:       false,
		PersonalCount:     148,
		DomainCount:       2,
		DomainNames:       []string{"tech-ai-dev", "finance-cn"},
		LastSyncAt:        now.Add(-20 * time.Second).UnixMilli(),
		LastSyncSource:    "lan",
	})
	view.Frame()
	view.bounds("完整词库")
	view.bounds("约 27 万词 · 个人 148 词 · 2 个专业词库")
	view.bounds("已通过局域网同步 · 刚刚")
	view.bounds("清除个人词库")

	// 3. Full + LM tier with 0 personal & 0 domains: omits 0-count segments and hides Clear Personal.
	view.remote.applyDictStatus(imeDictStatus{
		Tier:              "full",
		Version:           "v2-abcdef",
		WordCountEstimate: 409817,
		LMInstalled:       true,
		LMVersion:         "lm-v1",
		PersonalCount:     0,
		DomainCount:       0,
		LastSyncAt:        now.Add(-5 * time.Minute).UnixMilli(),
		LastSyncSource:    "cloud",
	})
	view.Frame()
	view.bounds("完整词库 · 智能句")
	view.bounds("约 41 万词")
	view.bounds("已通过 Wi-Fi 同步 · 5 分钟前")
	if view.HasText("个人") || view.HasText("专业词库") {
		t.Fatalf("0-count segments should be omitted: %v", view.Texts())
	}
	if view.HasText("清除个人词库") {
		t.Fatalf("Clear Personal should be hidden when personalCount == 0: %v", view.Texts())
	}

	// 4. Syncing state: pill and button switch to 同步中… and button is disabled.
	syncCalls := 0
	view.remote.dictSyncNowFn = func(context.Context, map[string]any) (imeDictStatus, error) {
		syncCalls++
		return imeDictStatus{Syncing: true}, nil
	}
	view.remote.applyDictStatus(imeDictStatus{
		Tier:              "seed",
		WordCountEstimate: 20000,
		Syncing:           true,
	})
	view.Frame()
	view.bounds("同步中…")
	if view.HasText("立即同步") {
		t.Fatalf("Sync Now label should be replaced while syncing: %v", view.Texts())
	}
	view.remote.syncDictNow()
	if syncCalls != 0 {
		t.Fatalf("syncDictNow should no-op while already syncing, got %d calls", syncCalls)
	}

	// 5. Metered & offline error states render localized user-friendly hints.
	for code, want := range map[string]string{
		"metered":            "当前为移动网络，将在 Wi-Fi 下自动下载",
		"offline":            "未连上电脑，连接局域网或 Wi-Fi 后重试",
		"server_unavailable": "电脑词库准备中，请稍后重试",
		"timeout":            "同步超时，请重试",
		"verify_failed":      "同步失败，请稍后重试",
	} {
		view.remote.applyDictStatus(imeDictStatus{
			Tier:              "seed",
			WordCountEstimate: 20000,
			LastError:         code,
		})
		view.Frame()
		view.bounds(want)
	}
}

func TestDictSyncNowActionAndNativePush(t *testing.T) {
	link1 := "https://example.org/m#" + code
	packPeer := &packLink{link: link1}
	jobs := make(chan packJob, 4)

	var gotArgs map[string]any
	refreshCalls := 0
	view := render(t, func(remote *app) {
		remote.connected = true
		remote.packJobs = jobs
		remote.peer = &client{pack: packPeer}
		remote.dictStatusFn = func(context.Context) (imeDictStatus, error) {
			refreshCalls++
			return imeDictStatus{
				Tier:              "seed",
				WordCountEstimate: 20000,
			}, nil
		}
		remote.dictSyncNowFn = func(_ context.Context, args map[string]any) (imeDictStatus, error) {
			gotArgs = args
			return imeDictStatus{
				Tier:              "seed",
				WordCountEstimate: 20000,
				Syncing:           true,
			}, nil
		}
	})

	// Opening settings triggers refreshDictStatus.
	view.click("设置")
	if refreshCalls != 1 {
		t.Fatalf("expected refreshDictStatus on settings open, got %d", refreshCalls)
	}
	view.Scroll(ui.Point{X: 195, Y: 500}, 0, 260)
	view.Frame()

	// Clicking 立即同步 triggers native imeDictSyncNow({allowCloudFallback: true, force: true}) AND packRefresh(true).
	view.click("立即同步")
	if gotArgs == nil || gotArgs["allowCloudFallback"] != true || gotArgs["force"] != true {
		t.Fatalf("unexpected imeDictSyncNow args: %+v", gotArgs)
	}
	select {
	case job := <-jobs:
		if job.op != "select" || job.peer != packPeer {
			t.Fatalf("unexpected pack job on syncDictNow: %+v", job)
		}
	default:
		t.Fatal("expected packRefresh(true) when connected with control")
	}
	if !view.remote.dictStatus.Syncing {
		t.Fatal("expected syncing state immediately after syncDictNow")
	}
	view.bounds("同步中…")

	// Native push event "imeDictStatus" seamlessly transitions UI to full+LM.
	raw, err := json.Marshal(imeDictStatus{
		Tier:              "full",
		Version:           "v2-123456",
		WordCountEstimate: 409817,
		LMInstalled:       true,
		LMVersion:         "lm-v1",
		PersonalCount:     12,
		DomainCount:       1,
		DomainNames:       []string{"user-medical"},
		Syncing:           false,
		LastSyncAt:        time.Now().UnixMilli(),
		LastSyncSource:    "lan",
	})
	if err != nil {
		t.Fatal(err)
	}
	view.remote.handleDictStatusEvent(raw)
	view.Frame()
	view.bounds("完整词库 · 智能句")
	view.bounds("约 41 万词 · 个人 12 词 · 1 个专业词库")
	view.bounds("立即同步")
	view.bounds("清除个人词库")

	// RPC error falls back gracefully to failed error state and clears syncing flag.
	view.remote.dictSyncNowFn = func(context.Context, map[string]any) (imeDictStatus, error) {
		return imeDictStatus{}, errors.New("bridge down")
	}
	view.click("立即同步")
	if view.remote.dictStatus.Syncing || view.remote.dictStatus.LastError != "failed" {
		t.Fatalf("expected failed error on RPC failure, got %+v", view.remote.dictStatus)
	}
	view.bounds("同步失败，请稍后重试")
}

func TestAICandidateTogglePersistenceAndIMEPrefs(t *testing.T) {
	// Default value is true (including legacy payloads without the key).
	if !decodePreferences(nil).AICandidateEnabled {
		t.Fatal("AICandidateEnabled should default to true")
	}
	if !decodePreferences([]byte(`{"theme":"dark"}`)).AICandidateEnabled {
		t.Fatal("legacy preferences without aiCandidateEnabled should default to true")
	}
	if decodePreferences([]byte(`{"aiCandidateEnabled":false}`)).AICandidateEnabled {
		t.Fatal("explicit false aiCandidateEnabled should decode to false")
	}

	// Round-trip serialization preserves false.
	p := decodePreferences(nil)
	p.AICandidateEnabled = false
	encoded, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if decodePreferences(encoded).AICandidateEnabled {
		t.Fatalf("round-trip failed for false: %s", encoded)
	}

	var savedPayloads []map[string]any
	view := render(t, func(remote *app) {
		remote.connected = false
		remote.settings = true
		remote.ime.savePrefs = func(payload map[string]any) {
			savedPayloads = append(savedPayloads, payload)
		}
	})

	view.bounds("AI 整句候选 · 开")
	view.bounds("长拼音停顿时调用自家电脑生成 ✦ 候选，绝不上传第三方云端。")

	// Toggle off.
	view.click("AI 整句候选 · 开")
	if view.remote.prefs.AICandidateEnabled {
		t.Fatal("expected AICandidateEnabled=false after clicking toggle")
	}
	view.bounds("AI 整句候选 · 关")
	if len(savedPayloads) != 1 || savedPayloads[0]["aiCandidateEnabled"] != false || savedPayloads[0]["keyboardHeight"] != "standard" {
		t.Fatalf("unexpected saveIMEPrefs payload on toggle off: %+v", savedPayloads)
	}

	// Toggle back on.
	view.click("AI 整句候选 · 关")
	if !view.remote.prefs.AICandidateEnabled {
		t.Fatal("expected AICandidateEnabled=true after second click")
	}
	view.bounds("AI 整句候选 · 开")
	if len(savedPayloads) != 2 || savedPayloads[1]["aiCandidateEnabled"] != true {
		t.Fatalf("unexpected saveIMEPrefs payload on toggle on: %+v", savedPayloads)
	}
}

func TestDictStatusFormattingEnglishAndChinese(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	if got := formatDictWordCount(domain.LanguageEnglish, 265410); got != "~265K words" {
		t.Fatalf("en word count = %q, want ~265K words", got)
	}
	if got := formatDictWordCount(domain.LanguageEnglish, 850); got != "850 words" {
		t.Fatalf("en exact word count = %q, want 850 words", got)
	}
	if got := formatDictWordCount(domain.LanguageChinese, 409817); got != "约 41 万词" {
		t.Fatalf("zh word count = %q, want 约 41 万词", got)
	}
	if got := formatDictWordCount(domain.LanguageChinese, 8500); got != "8500 词" {
		t.Fatalf("zh exact word count = %q, want 8500 词", got)
	}

	if got := formatDictRelativeTime(domain.LanguageEnglish, now, now.Add(-30*time.Second).UnixMilli()); got != "just now" {
		t.Fatalf("en rel just now = %q", got)
	}
	if got := formatDictRelativeTime(domain.LanguageEnglish, now, now.Add(-12*time.Minute).UnixMilli()); got != "12m ago" {
		t.Fatalf("en rel min = %q", got)
	}
	if got := formatDictRelativeTime(domain.LanguageEnglish, now, now.Add(-3*time.Hour).UnixMilli()); got != "3h ago" {
		t.Fatalf("en rel hour = %q", got)
	}
	if got := formatDictRelativeTime(domain.LanguageEnglish, now, now.Add(-48*time.Hour).UnixMilli()); got != "2d ago" {
		t.Fatalf("en rel day = %q", got)
	}

	st := imeDictStatus{
		Tier:              "full",
		WordCountEstimate: 265410,
		PersonalCount:     148,
		DomainCount:       2,
		LastSyncAt:        now.Add(-2 * time.Hour).UnixMilli(),
		LastSyncSource:    "lan",
	}
	if got := dictSummaryLine(domain.LanguageEnglish, st); got != "~265K words · 148 personal · 2 domain packs" {
		t.Fatalf("en summary = %q", got)
	}
	if text, tone := dictHintLine(domain.LanguageEnglish, st, "", now); text != "Synced via PC LAN · 2h ago" || tone != "muted" {
		t.Fatalf("en hint = (%q, %q)", text, tone)
	}
}

func TestComputeProxyIMEPredictForwardingConcurrencyAndVoiceFilter(t *testing.T) {
	// 1. Voice activity filter MUST exclude ime_predict and cancel, while keeping polish and dictate.
	if shouldNoteVoiceActivityForProxyOp("ime_predict") {
		t.Fatal("ime_predict must NOT trigger noteVoiceActivity")
	}
	if shouldNoteVoiceActivityForProxyOp("cancel") {
		t.Fatal("cancel must NOT trigger noteVoiceActivity")
	}
	if !shouldNoteVoiceActivityForProxyOp("polish") || !shouldNoteVoiceActivityForProxyOp("dictate") {
		t.Fatal("polish and dictate must still trigger noteVoiceActivity")
	}

	if imePredictProxyTimeout != 1500*time.Millisecond {
		t.Fatalf("imePredictProxyTimeout = %v, want 1500ms", imePredictProxyTimeout)
	}

	sent := make(chan string, 16)
	remote := newApp(nil, nil)
	remote.connected = true
	p := &client{
		sendRawControl: func(msg string) error {
			sent <- msg
			return nil
		},
	}
	remote.peer = p

	// 2. Successful ime_predict forwarding & candidate result decoding.
	var gotResult map[string]any
	done := make(chan struct{})
	go func() {
		defer close(done)
		remote.runComputeProxyRequest(context.Background(), computeProxyNativeRequest{
			ID:             "pred-1",
			Op:             "ime_predict",
			RawPinyin:      "jintianwanshangqunachifan",
			SelectedPrefix: "",
			TopLocal:       []string{"今天晚上去哪吃饭", "今天晚上去拿吃饭"},
			ContextBefore:  "刚开完会，",
		}, func(payload map[string]any) {
			gotResult = payload
		})
	}()

	frame := <-sent
	var outbound map[string]any
	if err := json.Unmarshal([]byte(frame), &outbound); err != nil {
		t.Fatal(err)
	}
	if outbound["type"] != "compute-proxy" || outbound["op"] != "ime_predict" || outbound["id"] != "pred-1" || outbound["rawPinyin"] != "jintianwanshangqunachifan" || outbound["contextBefore"] != "刚开完会，" {
		t.Fatalf("unexpected ime_predict outbound frame: %+v", outbound)
	}
	p.proxy.handleResult(computeProxyResult{
		Type: "compute-proxy-result",
		ID:   "pred-1",
		OK:   true,
		Candidates: []domain.IMEPredictCandidate{
			{Text: "今天晚上去哪儿吃饭", Reason: "natural"},
		},
		LatencyMS: 280,
	})
	<-done
	if gotResult["ok"] != true || gotResult["latencyMs"] != int64(280) {
		t.Fatalf("unexpected ime_predict result: %+v", gotResult)
	}
	cands, ok := gotResult["candidates"].([]domain.IMEPredictCandidate)
	if !ok || len(cands) != 1 || cands[0].Text != "今天晚上去哪儿吃饭" {
		t.Fatalf("unexpected candidates: %+v", gotResult["candidates"])
	}

	// 3. Invalid rawPinyin fails fast locally without sending over DataChannel.
	var invalidRes map[string]any
	remote.runComputeProxyRequest(context.Background(), computeProxyNativeRequest{
		ID:        "pred-bad",
		Op:        "ime_predict",
		RawPinyin: "hi",
	}, func(payload map[string]any) {
		invalidRes = payload
	})
	if invalidRes["ok"] != false || invalidRes["error"] != "invalid_request" {
		t.Fatalf("expected invalid_request, got %+v", invalidRes)
	}

	// 4. Separate concurrency cap (2): 3rd concurrent ime_predict is rejected immediately,
	//    while voice polish remains completely unblocked.
	var wg sync.WaitGroup
	wg.Add(2)
	for _, id := range []string{"pred-c1", "pred-c2"} {
		reqID := id
		go func() {
			defer wg.Done()
			remote.runComputeProxyRequest(context.Background(), computeProxyNativeRequest{
				ID:        reqID,
				Op:        "ime_predict",
				RawPinyin: "womendouhenxihuan",
			}, func(map[string]any) {})
		}()
	}
	// Wait until both frames are sent so both predict slots are occupied.
	<-sent
	<-sent

	var thirdRes map[string]any
	remote.runComputeProxyRequest(context.Background(), computeProxyNativeRequest{
		ID:        "pred-c3",
		Op:        "ime_predict",
		RawPinyin: "womendouhenxihuan",
	}, func(payload map[string]any) {
		thirdRes = payload
	})
	if thirdRes["ok"] != false || thirdRes["error"] != "too_many_requests" {
		t.Fatalf("3rd concurrent ime_predict should hit cap of 2, got %+v", thirdRes)
	}

	// Voice polish still works while both ime_predict slots are full.
	polishDone := make(chan map[string]any, 1)
	go func() {
		remote.runComputeProxyRequest(context.Background(), computeProxyNativeRequest{
			ID: "voice-1", Op: "polish", Text: "hello world",
		}, func(payload map[string]any) {
			if payload["type"] == "result" {
				polishDone <- payload
			}
		})
	}()
	<-sent
	p.proxy.handleResult(computeProxyResult{Type: "compute-proxy-result", ID: "voice-1", OK: true, Text: "Hello world."})
	if res := <-polishDone; res["ok"] != true || res["text"] != "Hello world." {
		t.Fatalf("polish should not be blocked by ime_predict cap: %+v", res)
	}

	// Release the 2 in-flight ime_predict requests cleanly.
	p.proxy.handleResult(computeProxyResult{Type: "compute-proxy-result", ID: "pred-c1", OK: false, Error: "cancelled"})
	p.proxy.handleResult(computeProxyResult{Type: "compute-proxy-result", ID: "pred-c2", OK: false, Error: "cancelled"})
	wg.Wait()
}
