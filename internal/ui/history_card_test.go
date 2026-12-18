package ui

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func TestFormatTimestampLocalTimezone(t *testing.T) {
	tr := &i18n.Translator{}
	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 18, 19, 32, 0, 0, cst)

	cases := []struct {
		name   string
		at     time.Time
		now    time.Time
		wantZH string
		wantEN string
	}{
		{
			name:   "same day UTC 11:28 renders as CST 19:28",
			at:     time.Date(2026, 12, 18, 11, 28, 12, 0, time.UTC),
			now:    now,
			wantZH: "今天 19:28",
			wantEN: "Today 19:28",
		},
		{
			name:   "cross-midnight UTC 12-17 17:10 renders as CST today 01:10 not yesterday",
			at:     time.Date(2026, 12, 17, 17, 10, 0, 0, time.UTC),
			now:    time.Date(2026, 12, 18, 8, 0, 0, 0, cst),
			wantZH: "今天 01:10",
			wantEN: "Today 01:10",
		},
		{
			name:   "yesterday in local timezone",
			at:     time.Date(2026, 12, 17, 0, 15, 0, 0, time.UTC),
			now:    now,
			wantZH: "昨天 08:15",
			wantEN: "Yesterday 08:15",
		},
		{
			name:   "earlier this year",
			at:     time.Date(2026, 12, 15, 6, 5, 0, 0, time.UTC),
			now:    now,
			wantZH: "12月15日 14:05",
			wantEN: "Dec 15, 14:05",
		},
		{
			name:   "previous year",
			at:     time.Date(2025, 12, 31, 15, 40, 0, 0, time.UTC),
			now:    now,
			wantZH: "2025年12月31日 23:40",
			wantEN: "Dec 31, 2025, 23:40",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatTimestamp(tr, domain.LanguageChinese, tc.at, tc.now); got != tc.wantZH {
				t.Errorf("zh = %q, want %q", got, tc.wantZH)
			}
			if got := formatTimestamp(tr, domain.LanguageEnglish, tc.at, tc.now); got != tc.wantEN {
				t.Errorf("en = %q, want %q", got, tc.wantEN)
			}
		})
	}

	// formatMaintenanceTimestamp must also self-guard UTC inputs into now.Location().
	utcAt := time.Date(2026, 12, 18, 11, 28, 0, 0, time.UTC)
	if got := formatMaintenanceTimestamp(tr, domain.LanguageChinese, utcAt, now); got != "19:28" {
		t.Fatalf("formatMaintenanceTimestamp = %q, want %q", got, "19:28")
	}
}

func TestHistoryCardStatesAndInteractions(t *testing.T) {
	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 18, 19, 35, 0, 0, cst)
	longBody := strings.Repeat("这是一段用于测试超长历史记录折叠与完整复制能力的示例转写内容，确保在超过三百六十个字符时默认折叠为六行并可随时展开全文。", 9)

	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Theme = domain.ThemeDark
	ctrl.history = []domain.HistoryEntry{
		{
			ID:            508,
			CreatedAt:     time.Date(2026, 12, 18, 11, 28, 12, 0, time.UTC),
			RawText:       "呃我记得之前是有一个可以直接发推送的 phone的 f c m 这样的接口里面难道没有参数吗如果没有查出来的话你要告诉我原因",
			ProcessedText: "呃我记得之前是有一个可以直接发推送的 phone的 f c m 这样的接口里面难道没有参数吗如果没有查出来的话你要告诉我原因",
			Duration:      12 * time.Second,
			Provider:      domain.STTOMLX,
			AppName:       "Herdr",
			OutputStatus:  domain.OutputInserted,
			PolishStatus:  domain.PolishFailed,
			PolishMessage: domain.Message{Key: "history.polishReason.timeout"},
			LLMModel:      "gpt-6-luna",
			LLMUnpriced:   true,
			AudioPath:     "/tmp/508.m4a",
		},
		{
			ID:            507,
			CreatedAt:     time.Date(2026, 12, 18, 11, 20, 0, 0, time.UTC),
			RawText:       "呃帮我把这个函数加个注释说明一下为什么用单连接池",
			ProcessedText: "为该函数补充注释，说明 SQLite 采用单连接池的原因。",
			Duration:      8 * time.Second,
			Provider:      domain.STTOMLX,
			AppName:       "Cursor",
			SceneID:       string(domain.SceneCodeComment),
			SceneName:     "Code Comments",
			OutputStatus:  domain.OutputInserted,
			PolishStatus:  domain.PolishDone,
			LLMModel:      "Qwen3-8B",
			LLMLocalFree:  true,
		},
		{
			ID:            506,
			CreatedAt:     time.Date(2026, 12, 18, 11, 10, 0, 0, time.UTC),
			RawText:       "明天上午十点把发布清单过一遍。",
			ProcessedText: "明天上午十点把发布清单过一遍。",
			Duration:      6 * time.Second,
			Provider:      domain.STTAppleSpeech,
			AppName:       "Notes",
			OutputStatus:  domain.OutputInserted,
			PolishStatus:  domain.PolishNone,
		},
		{
			ID:            505,
			CreatedAt:     time.Date(2026, 12, 18, 10, 50, 0, 0, time.UTC),
			RawText:       "快速发一条消息给测试群",
			ProcessedText: "快速发一条消息给测试群",
			Duration:      4 * time.Second,
			Provider:      domain.STTOpenAI,
			AppName:       "Slack",
			OutputStatus:  domain.OutputInserted,
			PolishStatus:  domain.PolishSkipped,
		},
		{
			ID:            504,
			CreatedAt:     time.Date(2026, 12, 18, 10, 30, 0, 0, time.UTC),
			RawText:       "存量超时未完成润色记录",
			ProcessedText: "存量超时未完成润色记录",
			Duration:      5 * time.Second,
			Provider:      domain.STTOMLX,
			AppName:       "Herdr",
			OutputStatus:  domain.OutputInserted,
			LLMFeature:    domain.UsageFeaturePolish,
			LLMUnpriced:   true,
		},
		{
			ID:            503,
			CreatedAt:     time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC),
			RawText:       longBody,
			ProcessedText: longBody,
			Duration:      22 * time.Second,
			Provider:      domain.STTDeepgram,
			AppName:       "Notion",
			OutputStatus:  domain.OutputInserted,
			PolishStatus:  domain.PolishNone,
		},
	}

	var copied []string
	opts := newTestOptions(ctrl, PageHistory, &copied)
	opts.Now = func() time.Time { return now }
	opts.HistoryAudioPlayer = &fakeHistoryAudioPlayer{}

	tt := mygoui.NewTesterWith(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 1200, mygoui.TesterOptions{Dark: true})
	waitFor(t, tt, "history cards rendered", func() bool {
		return tt.HasText("今天 19:28 · 12s") && tt.HasText("为该函数补充注释，说明 SQLite 采用单连接池的原因。")
	})

	// Never show "处理后的文本", "费用未知", default "已插入", or verbose "oMLX（本地 AI）".
	for _, forbidden := range []string{"处理后的文本", "费用未知", "已插入", "oMLX（本地 AI）", "gpt-6-luna"} {
		if tt.HasText(forbidden) {
			t.Fatalf("forbidden text %q found in history page: %q", forbidden, tt.Texts())
		}
	}

	// Verify honest status pills & reasons.
	for _, want := range []string{
		"润色未完成 · 已用原文",
		"请求超时，已保留原始转写。",
		"检查 AI 设置 ›",
		"已跳过润色",
		"代码注释",
		"Qwen3-8B",
		"oMLX",
		"Apple Speech",
		"展开全文",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in history page, got %q", want, tt.Texts())
		}
	}

	// Raw transcript for 507 is collapsed initially, then expands on click and supports copying raw vs polished.
	if tt.HasText("呃帮我把这个函数加个注释说明一下为什么用单连接池") {
		t.Fatal("raw transcript should be collapsed by default")
	}
	if err := tt.Click("查看原始转写 507"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "raw transcript expanded", func() bool {
		return tt.HasText("呃帮我把这个函数加个注释说明一下为什么用单连接池") && tt.HasText("收起原始转写")
	})

	// Copy polished text for 507 -> in-place "已复制" feedback, then resets after 1.5s.
	if err := tt.Click("复制 507"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "in-place copied feedback", func() bool {
		return len(copied) == 1 && tt.HasText("已复制")
	})
	if copied[0] != "为该函数补充注释，说明 SQLite 采用单连接池的原因。" {
		t.Fatalf("copied polished = %q", copied[0])
	}
	tt.Advance(1600 * time.Millisecond)
	tt.Frame()

	// Copy raw transcript for 507.
	if err := tt.Click("复制原文 507"); err != nil {
		t.Fatal(err)
	}
	if len(copied) != 2 || copied[1] != "呃帮我把这个函数加个注释说明一下为什么用单连接池" {
		t.Fatalf("copied raw = %v", copied)
	}

	// Copy long text (503) while collapsed must still copy full text; expand toggles to 收起.
	if err := tt.Click("复制 503"); err != nil {
		t.Fatal(err)
	}
	if len(copied) != 3 || copied[2] != longBody {
		t.Fatalf("collapsed copy did not copy full text (len=%d want=%d)", len(copied[2]), len(longBody))
	}
	if err := tt.Click("展开全文 503"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "long text expanded", func() bool { return tt.HasText("收起") })

	// Clicking "检查 AI 设置" navigates straight to PagePolish.
	if err := tt.Click("检查 AI 设置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "navigated to PagePolish", func() bool {
		return tt.HasText("开启 AI 润色") && tt.HasText("润色模型服务")
	})

	assertNoReactiveBugs(t, tt)
}

func TestHistoryCardScreenshots(t *testing.T) {
	outDir := os.Getenv("MYPELESS_HISTORY_SHOTS_DIR")
	if outDir == "" {
		outDir = t.TempDir()
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cst := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 18, 19, 35, 0, 0, cst)
	longBody := strings.Repeat("今天我们把语音转写历史页的视觉层级完整梳理了一遍，去掉了顶栏里过多互相抢焦点的彩色胶囊，把时间统一转换成系统本地时区，并且让润色失败时如实展示原因，不再把原始口语稿误标成处理后的文本，也不会再出现毫无意义的费用未知标签。", 5)

	makeEntries := func(narrow bool) []domain.HistoryEntry {
		app1 := "Herdr"
		if narrow {
			app1 = "Visual Studio Code Insiders"
		}
		return []domain.HistoryEntry{
			{
				ID:            508,
				CreatedAt:     time.Date(2026, 12, 18, 11, 28, 12, 0, time.UTC),
				RawText:       "呃我记得之前是有一个可以直接发推送的 phone的 f c m 这样的接口里面难道没有参数吗如果没有查出来的话你要告诉我原因为什么没查到",
				ProcessedText: "呃我记得之前是有一个可以直接发推送的 phone的 f c m 这样的接口里面难道没有参数吗如果没有查出来的话你要告诉我原因为什么没查到",
				Duration:      12 * time.Second,
				Provider:      domain.STTOMLX,
				AppName:       app1,
				OutputStatus:  domain.OutputInserted,
				PolishStatus:  domain.PolishFailed,
				PolishMessage: domain.Message{Key: "history.polishReason.timeout"},
				AudioPath:     "/tmp/audio/508.m4a",
			},
			{
				ID:            507,
				CreatedAt:     time.Date(2026, 12, 18, 11, 20, 32, 0, time.UTC),
				RawText:       "呃帮我把这个函数加个注释说明一下为什么 SQLite 必须用单连接池不然内存库会丢状态",
				ProcessedText: "为该函数补充注释，说明 SQLite 采用单连接池的原因：确保内存数据库在同一会话内共享状态。",
				Duration:      18 * time.Second,
				Provider:      domain.STTOMLX,
				AppName:       "Cursor",
				SceneID:       string(domain.SceneCodeComment),
				SceneName:     "Code Comments",
				OutputStatus:  domain.OutputInserted,
				PolishStatus:  domain.PolishDone,
				LLMModel:      "Qwen3-8B",
				LLMLocalFree:  true,
				AudioPath:     "/tmp/audio/507.m4a",
			},
			{
				ID:            506,
				CreatedAt:     time.Date(2026, 12, 17, 14, 10, 0, 0, time.UTC),
				RawText:       "明天上午十点把发布清单过一遍，确认签名证书和更新日志都已经就绪。",
				ProcessedText: "明天上午十点把发布清单过一遍，确认签名证书和更新日志都已经就绪。",
				Duration:      7 * time.Second,
				Provider:      domain.STTAppleSpeech,
				AppName:       "Notes",
				OutputStatus:  domain.OutputInserted,
				PolishStatus:  domain.PolishNone,
			},
			{
				ID:            505,
				CreatedAt:     time.Date(2026, 12, 15, 6, 5, 0, 0, time.UTC),
				RawText:       longBody,
				ProcessedText: longBody,
				Duration:      44 * time.Second,
				Provider:      domain.STTOpenAI,
				AppName:       "Notion",
				OutputStatus:  domain.OutputCopied,
				PolishStatus:  domain.PolishDone,
				LLMModel:      "gpt-4.1-mini",
				LLMCostUSD:    0.0012,
			},
		}
	}

	saveShot := func(t *testing.T, name string, tt *mygoui.Tester, w, h int) {
		t.Helper()
		tt.Advance(150 * time.Millisecond)
		img := tt.Image()
		b := img.Bounds()
		if b.Dx() != w || b.Dy() != h {
			t.Fatalf("%s size = %dx%d, want %dx%d", name, b.Dx(), b.Dy(), w, h)
		}
		first := img.RGBAAt(0, 0)
		distinct := 0
		for y := 0; y < b.Dy(); y += 8 {
			for x := 0; x < b.Dx(); x += 8 {
				if img.RGBAAt(x, y) != first {
					distinct++
				}
			}
		}
		if distinct < 50 {
			t.Fatalf("%s appears blank (distinct=%d)", name, distinct)
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outDir, name), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		assertNoReactiveBugs(t, tt)
	}

	cases := []struct {
		name      string
		page      Page
		dark      bool
		w, h      int
		narrow    bool
		expandRaw bool
		readyText string
	}{
		{name: "history-dark-980.png", page: PageHistory, dark: true, w: 980, h: 680, expandRaw: true, readyText: "今天 19:28 · 12s"},
		{name: "history-light-980.png", page: PageHistory, dark: false, w: 980, h: 680, expandRaw: true, readyText: "今天 19:28 · 12s"},
		{name: "history-dark-780-narrow.png", page: PageHistory, dark: true, w: 780, h: 640, narrow: true, readyText: "Visual Studio Code Insiders"},
		{name: "home-recent-dark.png", page: PageHome, dark: true, w: 980, h: 680, readyText: "今天 19:28 · Herdr · oMLX"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := newFakeController(true)
			ctrl.snap.Settings.Language = domain.LanguageChinese
			if tc.dark {
				ctrl.snap.Settings.Theme = domain.ThemeDark
			} else {
				ctrl.snap.Settings.Theme = domain.ThemeLight
			}
			ctrl.history = makeEntries(tc.narrow)

			opts := newTestOptions(ctrl, tc.page, nil)
			opts.Now = func() time.Time { return now }
			opts.HistoryAudioPlayer = &fakeHistoryAudioPlayer{}

			var tt *mygoui.Tester
			if tc.dark {
				tt = mygoui.NewTesterWith(NewMainView(ctrl, &i18n.Translator{}, opts), float32(tc.w), float32(tc.h), mygoui.TesterOptions{Dark: true})
			} else {
				tt = mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), float32(tc.w), float32(tc.h))
			}
			waitFor(t, tt, tc.name, func() bool { return tt.HasText(tc.readyText) })
			if tc.expandRaw {
				if err := tt.Click("查看原始转写 507"); err != nil {
					t.Fatal(err)
				}
				waitFor(t, tt, "raw expanded", func() bool { return tt.HasText("收起原始转写") })
			}
			saveShot(t, tc.name, tt, tc.w, tc.h)
		})
	}
}
