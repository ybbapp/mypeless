package pipeline

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/scenes"
)

func TestStyleExamplesQualityGuards(t *testing.T) {
	app := domain.ActiveAppContext{AppName: "Slack", BundleID: "com.tinyspeck.slackmacgap", WindowTitle: "Team"}
	engine := &fakeSTTEngine{id: domain.STTAppleSpeech}
	ctrl, _ := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: &fakeNative{activeApp: app}}, engine, func(*domain.Settings) {})

	// Seed dirty / low-SNR / failed / unpunctuated entries first (newest).
	dirty := []domain.HistoryEntry{
		{AppName: "Slack", ProcessedText: ""},
		{AppName: "Slack", ProcessedText: "嗯"},
		{AppName: "Slack", ProcessedText: "..."},
		{AppName: "Slack", ProcessedText: "嗯嗯"},
		{AppName: "Slack", ProcessedText: "那个。"},
		{AppName: "Slack", ProcessedText: "今天下午三点我们开个会讨论一下这个需求后面到底怎么推进比较好啊"},
		{AppName: "Slack", ProcessedText: "我觉得今天让AI去做那个live canvas的性能优化应该还是挺不错的"},
		{AppName: "Slack", ProcessedText: "yeah I think we should probably go ahead and ship this exact thing right now tomorrow morning"},
		{AppName: "Slack", ProcessedText: "我觉得做一些做一些调整会更稳妥。"},
		{AppName: "Slack", ProcessedText: "这是我了解的了解的领域，我来负责。"},
		{AppName: "Slack", ProcessedText: "就是就是这个意思，然后然后我们再看。"},
		{AppName: "Slack", ProcessedText: strings.Repeat("对的", 12)},
		{AppName: "Slack", RawText: "第一句\n第二句\n第三句", ProcessedText: "第一句第二句第三句应该也可以直接发出去吧"},
		{AppName: "Slack", RawText: "明天下午一起对一下需求方案", ProcessedText: "明天下午一起对一下需求方案，明天下午一起对一下需求方案。"},
		{AppName: "Slack", ProcessedText: "这条润色失败了，别回喂。", PolishStatus: domain.PolishFailed},
		{AppName: "Slack", ProcessedText: "这条用户跳过了，别回喂。", PolishStatus: domain.PolishSkipped},
		{AppName: "Slack", ProcessedText: "这条输出失败了，别回喂。", OutputStatus: domain.OutputFailed},
	}
	for _, entry := range dirty {
		if _, err := ctrl.deps.Store.CreateHistory(t.Context(), entry); err != nil {
			t.Fatal(err)
		}
	}

	// When every candidate is rejected, return nil and omit <personal_style_examples>.
	if got := ctrl.styleExamples(t.Context(), app); len(got) != 0 {
		t.Fatalf("expected no style examples from dirty history, got %#v", got)
	}
	_, usr := scenes.BuildPolishPrompt(domain.PolishRequest{
		Scene:                 domain.Scene{Kind: domain.SceneSocialReply, Name: "Chat"},
		Text:                  "好的",
		PersonalStyleExamples: ctrl.styleExamples(t.Context(), app),
	})
	if strings.Contains(usr, "<personal_style_examples>") {
		t.Fatalf("empty examples must not emit <personal_style_examples>:\n%s", usr)
	}

	// Seed valid examples including a medium unpunctuated fallback and clean punctuated ones.
	valid := []domain.HistoryEntry{
		{AppName: "Slack", ProcessedText: "刚刚看完了，谢谢你，慢慢来。"},
		{AppName: "Slack", ProcessedText: "这个方案我再研究研究，确认确认。"},
		{AppName: "Slack", ProcessedText: "I will check the build results tomorrow morning."},
		{AppName: "Slack", ProcessedText: "哈哈"},
		{AppName: "Slack", ProcessedText: "明天开会的时候我们再对一下方案"},
	}
	for _, entry := range valid {
		if _, err := ctrl.deps.Store.CreateHistory(t.Context(), entry); err != nil {
			t.Fatal(err)
		}
	}

	got := ctrl.styleExamples(t.Context(), app)
	// Clean punctuated / short items must appear BEFORE the medium unpunctuated fallback.
	// Store returns newest first, so preferred order is reversed from insertion above.
	want := []string{
		"哈哈",
		"I will check the build results tomorrow morning.",
		"这个方案我再研究研究，确认确认。",
		"刚刚看完了，谢谢你，慢慢来。",
		"明天开会的时候我们再对一下方案",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("styleExamples mismatch:\ngot:  %#v\nwant: %#v", got, want)
	}
}
