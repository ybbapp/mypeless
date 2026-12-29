package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/buffer"
	"github.com/ybbapp/mypeless/internal/canvas"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/profile"
	"github.com/ybbapp/mypeless/internal/scenes"
	"github.com/ybbapp/mypeless/internal/stt"
)

func TestPipelinePromptCachePrefixInvariance(t *testing.T) {
	dir := t.TempDir()
	vocab, err := stt.OpenVocabulary(filepath.Join(dir, "vocab.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := vocab.SetWord("Mypeless", true); err != nil {
		t.Fatal(err)
	}
	if err := vocab.SetCorrection("威伯", "WebRTC", true); err != nil {
		t.Fatal(err)
	}

	prof := profile.NewStore(dir)
	if err := prof.EnsureInitialized("保留原意和语气，修正口误与标点，技术术语保持准确。", vocab, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scenes", "dev_agent.md"), []byte("---\napps: [Herdr, Cursor]\nscene: code_comment\ninherit_global: false\n---\n直接输出简洁技术指令。\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scenes", "feishu.md"), []byte("---\napps: [飞书]\nscene: social_reply\n---\n自然口语回复。\n"), 0600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var captured []domain.PolishRequest
	client := &fakePolishClient{
		polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
			mu.Lock()
			captured = append(captured, req)
			mu.Unlock()
			return "已处理 " + req.Text, nil
		},
	}

	var nextTrans domain.Transcription
	engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
		return nextTrans, nil
	}}
	native := &fakeNative{}
	ctrl, sub := dictationFixture(t, Deps{
		Audio:      &fakeAudio{},
		Native:     native,
		Profile:    prof,
		Vocabulary: vocab,
		LLM:        client,
	}, engine, func(settings *domain.Settings) {
		settings.AutoPolish = true
		settings.UseSelectedText = true
		settings.DisablePolishFastPath = true
		settings.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "http://localhost/v1", Model: "gpt-test"}
	})
	// Both tool routes use the same active rules, with their own output protocol.
	for _, tc := range []struct {
		app, scene, style, rule string
		global                  int
	}{
		{"Herdr", "code_comment", "Preserve commands", "直接输出简洁技术指令", 0},
		{"飞书", "social_reply", "Clarity and fluency FIRST", "自然口语回复", 1},
	} {
		in, _ := ctrl.toolPromptInput(domain.ActiveAppContext{AppName: tc.app}, domain.DefaultSettings())
		for _, dev := range []string{canvas.DeveloperInstructions(in), buffer.DeveloperInstructions(buffer.PromptInput{ScenePrompt: in.ScenePrompt, Instructions: in.UserInstructions, VocabWords: in.VocabWords})} {
			for _, want := range []string{tc.scene, tc.style, tc.rule, "威伯→WebRTC", "Scene name:"} {
				if !strings.Contains(dev, want) {
					t.Fatalf("missing %q in %s", want, dev)
				}
			}
			if strings.Count(dev, "保留原意和语气") != tc.global || strings.Count(dev, "Mypeless") != 1 || strings.Contains(dev, "Output ONLY") {
				t.Fatal(dev)
			}
		}
	}
	// Seed chat history so PersonalStyleExamples is populated on Feishu social_reply.
	if _, err := ctrl.deps.Store.CreateHistory(t.Context(), domain.HistoryEntry{
		AppName:       "飞书",
		BundleID:      "com.electron.lark",
		SceneID:       string(domain.SceneSocialReply),
		ProcessedText: "好嘞，收到～",
	}); err != nil {
		t.Fatal(err)
	}

	runDictation := func(app domain.ActiveAppContext, selected string, text, lang string) domain.PolishRequest {
		t.Helper()
		native.mu.Lock()
		native.activeApp = app
		native.selected = selected
		native.mu.Unlock()
		nextTrans = domain.Transcription{Text: text, Language: lang}
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)
		mu.Lock()
		defer mu.Unlock()
		return captured[len(captured)-1]
	}

	// 1. Herdr (en, code_comment, SelectedText present, inherit_global: false)
	req1 := runDictation(domain.ActiveAppContext{AppName: "Herdr", BundleID: "com.herdr.app", WindowTitle: "main.go"}, "old selected code", "replace old selected code with WebRTC client", "en")
	// 2. Feishu (zh, social_reply, PersonalStyleExamples present, after dictation #1 called Vocabulary.Learn)
	req2 := runDictation(domain.ActiveAppContext{AppName: "飞书", BundleID: "com.electron.lark", WindowTitle: "研发群"}, "", "嗯明天下午三点在飞书讨论一下 Mypeless 缓存方案", "zh")
	// 3. Cursor (empty language, RecentContext follow-up, after dictation #2 called Vocabulary.Learn)
	req3 := runDictation(domain.ActiveAppContext{AppName: "Cursor", BundleID: "com.todesktop.230313mzl4w4u92", WindowTitle: "scenes.go"}, "", "先检查一下缓存前缀有没有发生变化", "")
	// Explicit extra Learn() updating counts/timestamps in between.
	if err := vocab.Learn("Mypeless 威伯 Qwen3-ASR", "Mypeless WebRTC Qwen3-ASR"); err != nil {
		t.Fatal(err)
	}
	req4 := runDictation(domain.ActiveAppContext{AppName: "Cursor", BundleID: "com.todesktop.230313mzl4w4u92", WindowTitle: "scenes.go"}, "", "不对，改成先跑单元测试看看", "")

	sys1, usr1 := scenes.BuildPolishPrompt(req1)
	sys2, usr2 := scenes.BuildPolishPrompt(req2)
	sys3, _ := scenes.BuildPolishPrompt(req3)
	sys4, usr4 := scenes.BuildPolishPrompt(req4)

	if tokens := scenes.EstimateTokens(sys1); tokens < 150 || tokens > 1100 {
		t.Fatalf("slim single-scene system prompt estimated tokens = %d, want [150, 1100]", tokens)
	}
	if strings.Contains(sys1, "自然口语回复") || strings.Contains(sys1, "executive writing assistant") {
		t.Fatalf("inactive scenes leaked into sys1:\n%s", sys1)
	}
	for idx, s := range []string{sys3, sys4} {
		if s != sys1 {
			t.Fatalf("dictation #%d system prompt diverged from dictation #1", idx+3)
		}
	}
	if req1.PromptCacheKey == "" || req1.PromptCacheKey == req2.PromptCacheKey || req1.PromptCacheKey != req3.PromptCacheKey || req3.PromptCacheKey != req4.PromptCacheKey {
		t.Fatalf("prompt_cache_key diverged across dictations: %q %q %q %q", req1.PromptCacheKey, req2.PromptCacheKey, req3.PromptCacheKey, req4.PromptCacheKey)
	}
	if strings.Contains(sys1, "保留原意和语气") || !strings.Contains(sys2, "保留原意和语气") {
		t.Fatal("incorrect global inheritance")
	}
	if !strings.Contains(usr1, "Ignore global instructions: true") || !strings.Contains(usr1, "<selected_text>") {
		t.Fatalf("expected ignore_global and selected_text in usr1: %s", usr1)
	}
	if !strings.Contains(usr2, "<personal_style_examples>") {
		t.Fatalf("expected personal_style_examples in usr2: %s", usr2)
	}
	if !strings.Contains(usr4, "<recent_context>") {
		t.Fatalf("expected recent_context in usr4: %s", usr4)
	}

	// Explicit vocabulary edit (Pin) MUST update system prompt and cache key.
	if err := vocab.SetWord("Anthropic", true); err != nil {
		t.Fatal(err)
	}
	reqAfterVocab := runDictation(domain.ActiveAppContext{AppName: "Cursor", BundleID: "com.todesktop.230313mzl4w4u92"}, "", "测试显式更新词库后的缓存键变化", "zh")
	sysAfterVocab, _ := scenes.BuildPolishPrompt(reqAfterVocab)
	if sysAfterVocab == sys1 || reqAfterVocab.PromptCacheKey == req1.PromptCacheKey {
		t.Fatal("explicit vocab.SetWord did not update system prompt and prompt_cache_key")
	}

	// Changes to ignored instructions must not invalidate the workflow.
	polishPath := filepath.Join(dir, "polish.md")
	if err := os.WriteFile(polishPath, []byte("全新的全局润色规范：更加精炼。"), 0600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(polishPath, future, future); err != nil {
		t.Fatal(err)
	}
	reqAfterPolish := runDictation(domain.ActiveAppContext{AppName: "Cursor", BundleID: "com.todesktop.230313mzl4w4u92"}, "", "测试修改全局文件后的缓存键变化", "zh")
	sysAfterPolish, _ := scenes.BuildPolishPrompt(reqAfterPolish)
	if sysAfterPolish != sysAfterVocab || reqAfterPolish.PromptCacheKey != reqAfterVocab.PromptCacheKey {
		t.Fatal("editing ignored polish.md changed system prompt and prompt_cache_key")
	}
}

func TestVocabularyBatchIdleTimerAndGracefulShutdown(t *testing.T) {
	t.Run("idle_timer_flushes_pending_batch", func(t *testing.T) {
		words, err := stt.OpenVocabulary(filepath.Join(t.TempDir(), "vocab.json"))
		if err != nil {
			t.Fatal(err)
		}
		vocab := &observedVocabulary{Vocabulary: words, learned: make(chan error, 1)}
		calls := make(chan domain.CompletionRequest, 4)
		client := &fakePolishClient{
			polish: func(context.Context, domain.PolishRequest) (string, error) { return "Alice uses WebRTC daily", nil },
			complete: func(_ context.Context, req domain.CompletionRequest) (string, error) {
				calls <- req
				return `{"terms":["Alice"],"corrections":[{"from":"webrt","to":"WebRTC"}]}`, nil
			},
		}
		engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
			return domain.Transcription{Text: "Alice uses webrt daily"}, nil
		}}
		ctrl, sub := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Cursor"}}, Vocabulary: vocab, LLM: client}, engine, func(settings *domain.Settings) {
			settings.AutoPolish = true
			settings.LLM = domain.LLMConfig{Provider: "test", BaseURL: "http://localhost/v1", Model: "test-model"}
		})
		ctrl.vocabBatchMaxAge = 60 * time.Millisecond
		if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
			t.Fatal(err)
		}
		if err := ctrl.StopRecording(t.Context()); err != nil {
			t.Fatal(err)
		}
		awaitPhase(t, sub, domain.CapsuleSuccess)

		req := awaitValue(t, calls)
		if !strings.Contains(req.Messages[0].Text, "webrt") {
			t.Fatal(req)
		}
		if err := awaitValue(t, vocab.learned); err != nil {
			t.Fatal(err)
		}
		if got := words.PromptGlossary(560); !strings.Contains(got, "Alice") || !strings.Contains(got, "webrt→WebRTC") {
			t.Fatalf("expected glossary snapshot refreshed after batch commit, got %q", got)
		}
	})

	t.Run("stop_discards_single_and_flushes_two_without_leaks", func(t *testing.T) {
		for _, count := range []int{1, 2} {
			t.Run(strings.Repeat("x", count), func(t *testing.T) {
				beforeG := runtime.NumGoroutine()
				words, err := stt.OpenVocabulary(filepath.Join(t.TempDir(), "vocab.json"))
				if err != nil {
					t.Fatal(err)
				}
				var mu sync.Mutex
				callCount := 0
				client := &fakePolishClient{
					polish: func(context.Context, domain.PolishRequest) (string, error) { return "Alice checks WebRTC", nil },
					complete: func(_ context.Context, _ domain.CompletionRequest) (string, error) {
						mu.Lock()
						callCount++
						mu.Unlock()
						return `{"terms":["Alice"],"corrections":[{"from":"webrt","to":"WebRTC"}]}`, nil
					},
				}
				engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
					return domain.Transcription{Text: "Alice checks webrt"}, nil
				}}
				ctrl, sub := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: &fakeNative{activeApp: domain.ActiveAppContext{AppName: "Cursor"}}, Vocabulary: words, LLM: client}, engine, func(settings *domain.Settings) {
					settings.AutoPolish = true
					settings.LLM = domain.LLMConfig{Provider: "test", BaseURL: "http://localhost/v1", Model: "test-model"}
				})
				for range count {
					if err := ctrl.StartRecording(t.Context(), domain.HotkeyPTT); err != nil {
						t.Fatal(err)
					}
					if err := ctrl.StopRecording(t.Context()); err != nil {
						t.Fatal(err)
					}
					awaitPhase(t, sub, domain.CapsuleSuccess)
				}
				if err := ctrl.Stop(t.Context()); err != nil {
					t.Fatal(err)
				}
				mu.Lock()
				gotCalls := callCount
				mu.Unlock()
				wantCalls := 0
				if count >= 2 {
					wantCalls = 1
				}
				if gotCalls != wantCalls {
					t.Fatalf("count=%d: got %d LLM calls on Stop, want %d", count, gotCalls, wantCalls)
				}
				if count >= 2 {
					snap := words.ExportSnapshot()
					if snap.Terms["alice"].Text != "Alice" {
						t.Fatalf("expected Alice learned on Stop flush: %+v", snap)
					}
				}
				// Give runtime a moment to settle and verify no goroutine leak.
				deadline := time.Now().Add(300 * time.Millisecond)
				for time.Now().Before(deadline) && runtime.NumGoroutine() > beforeG+4 {
					time.Sleep(10 * time.Millisecond)
				}
				if afterG := runtime.NumGoroutine(); afterG > beforeG+4 {
					t.Fatalf("possible goroutine leak: before=%d after=%d", beforeG, afterG)
				}
			})
		}
	})

	t.Run("skips_short_unchanged_dictation_signal", func(t *testing.T) {
		if hasVocabSignal("好的收到", "好的收到") {
			t.Fatal("short unchanged dictation should not enqueue")
		}
		if !hasVocabSignal("webrt", "WebRTC") {
			t.Fatal("changed dictation should enqueue")
		}
		if !hasVocabSignal("今天下午三点在会议室讨论一下下季度方案", "今天下午三点在会议室讨论一下下季度方案") {
			t.Fatal("unchanged dictation >= 12 runes should enqueue")
		}
	})
}

func TestToolRuleChangeInvalidatesReuse(t *testing.T) {
	settings := domain.DefaultSettings()
	app := domain.ActiveAppContext{AppName: "editor", BundleID: "same"}
	c := NewController(Deps{})
	keys := func(rule string) (string, string) {
		settings.PolishInstructions = rule
		in, _ := c.toolPromptInput(app, settings)
		return scenes.PromptCacheKey(canvas.DeveloperInstructions(in)), buffer.DeveloperInstructions(buffer.PromptInput{ScenePrompt: in.ScenePrompt, Instructions: in.UserInstructions})
	}
	a, b := keys("简洁")
	x, y := keys("分段")
	if a == x || b == y {
		t.Fatal("rule edit reused stale instructions")
	}
	custom := scenes.ToolGuidance(domain.PolishRequest{Scene: domain.Scene{ID: "custom", Name: "复盘", Prompt: "保留结论。\n只输出纯正文"}, ActiveRuleOverflow: "按日期排序"})
	if !strings.Contains(custom, "保留结论") || !strings.Contains(custom, "按日期排序") || strings.Contains(custom, "只输出") {
		t.Fatal(custom)
	}
}

func TestStaticGlossaryPrefixInvarianceWithDynamicRecall(t *testing.T) {
	vocab, err := stt.OpenVocabulary(filepath.Join(t.TempDir(), "vocab.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Saturate core floor (20 corrections + 25 terms) so target recall words fall outside static core.
	for i := range 25 {
		from := "aa核心原词" + string(rune('a'+i))
		to := "aa核心正词" + string(rune('a'+i))
		if err := vocab.SetCorrection(from, to, true); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 30 {
		word := "AaCoreTerm" + string(rune('0'+i%10)) + string(rune('a'+i/10))
		if err := vocab.SetWord(word, true); err != nil {
			t.Fatal(err)
		}
	}
	// Late-sorting entries outside the static core floor.
	for _, w := range []string{"SDK", "空中云汇", "合养宠物", "JSBridge"} {
		if err := vocab.SetWord(w, true); err != nil {
			t.Fatal(err)
		}
	}
	if err := vocab.SetCorrection("g s bridge", "JSBridge", true); err != nil {
		t.Fatal(err)
	}
	if err := vocab.SetCorrection("软加载", "懒加载", true); err != nil {
		t.Fatal(err)
	}

	ctrl := NewController(Deps{Vocabulary: vocab})
	settings := domain.DefaultSettings()
	settings.PolishInstructions = "保留原意和语气。"
	app := domain.ActiveAppContext{AppName: "Herdr", BundleID: "dev.herdr.app"}
	resolved := ctrl.resolvePolishStructured(t.Context(), app, settings)

	// Two distinct utterances hitting completely different dynamic recall sets.
	reqA := resolved.polishRequest("检查一下空中云汇的 g s bridge 初始化", "zh-CN", app)
	reqB := resolved.polishRequest("看看合养宠物页面的软加载和 s d k 问题", "zh-CN", app)
	// Utterance hitting NO extra vocabulary outside static core.
	reqNoExtra := resolved.polishRequest("今天下午三点开会确认发布时间", "zh-CN", app)
	// Live polish request in the same scene must share identical system prompt & cache key.
	liveReq := resolved.livePolishRequest("检查一下", "初始化", "", "zh-CN", app)

	sysA, usrA := scenes.BuildPolishPrompt(reqA)
	sysB, usrB := scenes.BuildPolishPrompt(reqB)
	sysNoExtra, usrNoExtra := scenes.BuildPolishPrompt(reqNoExtra)
	sysLive, _ := scenes.BuildLivePolishPrompt(liveReq)

	if sysA != sysB || sysA != sysNoExtra || sysA != sysLive {
		t.Fatalf("system prompts diverged across utterances or live polish")
	}
	if reqA.PromptCacheKey == "" || reqA.PromptCacheKey != reqB.PromptCacheKey ||
		reqA.PromptCacheKey != reqNoExtra.PromptCacheKey || reqA.PromptCacheKey != liveReq.PromptCacheKey {
		t.Fatalf("PromptCacheKey diverged: A=%q B=%q noExtra=%q live=%q",
			reqA.PromptCacheKey, reqB.PromptCacheKey, reqNoExtra.PromptCacheKey, liveReq.PromptCacheKey)
	}

	// Dynamic recalled terms must appear in user <recalled_vocabulary> before <transcript>, NOT in systemPrompt.
	if strings.Contains(sysA, "空中云汇") || strings.Contains(sysA, "g s bridge") || strings.Contains(sysB, "合养宠物") || strings.Contains(sysB, "软加载") {
		t.Fatal("dynamic recalled vocabulary leaked into static system prompt")
	}
	for _, want := range []string{"<recalled_vocabulary>", "g s bridge→JSBridge", "空中云汇"} {
		if !strings.Contains(usrA, want) {
			t.Fatalf("usrA missing %q:\n%s", want, usrA)
		}
	}
	if strings.Index(usrA, "<recalled_vocabulary>") >= strings.Index(usrA, "<transcript>") {
		t.Fatalf("expected <recalled_vocabulary> before <transcript> in usrA:\n%s", usrA)
	}
	for _, want := range []string{"<recalled_vocabulary>", "软加载→懒加载", "合养宠物", "SDK"} {
		if !strings.Contains(usrB, want) {
			t.Fatalf("usrB missing %q:\n%s", want, usrB)
		}
	}
	if strings.Contains(usrNoExtra, "<recalled_vocabulary>") {
		t.Fatalf("expected <recalled_vocabulary> omitted when no extra terms matched:\n%s", usrNoExtra)
	}

	// Editing a static core entry MUST rotate systemPrompt and PromptCacheKey.
	if err := vocab.SetWord("00TopPriorityCoreTerm", true); err != nil {
		t.Fatal(err)
	}
	resolvedAfter := ctrl.resolvePolishStructured(t.Context(), app, settings)
	reqAfter := resolvedAfter.polishRequest("检查一下空中云汇的 g s bridge 初始化", "zh-CN", app)
	sysAfter, _ := scenes.BuildPolishPrompt(reqAfter)
	if sysAfter == sysA || reqAfter.PromptCacheKey == reqA.PromptCacheKey {
		t.Fatal("editing static core vocabulary did not rotate systemPrompt / PromptCacheKey")
	}
}
