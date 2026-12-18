package ui

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func TestSettingsLiveCanvasControlsAndScreenshot(t *testing.T) {
	// 1. Hidden when AutoPolish is disabled.
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Theme = domain.ThemeLight
	ctrl.snap.Settings.AutoPolish = false
	ctrl.snap.Settings.LiveCanvas = false
	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.CodexAvailable = func() bool { return true }
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 860)
	syncClick(t, view, "AI 润色与模型")
	if view.HasText("实时字幕校准") {
		t.Fatal("live canvas switch should stay hidden while AutoPolish is off")
	}

	// 2. Enable AutoPolish -> LiveCanvas switch appears; toggle it on -> driver dropdown expands.
	ctrl2 := newFakeController(true)
	ctrl2.snap.Settings.Language = domain.LanguageChinese
	ctrl2.snap.Settings.Theme = domain.ThemeLight
	ctrl2.snap.Settings.AutoPolish = true
	ctrl2.snap.Settings.LiveCanvas = true
	ctrl2.snap.Settings.LiveCanvasDriver = domain.CanvasDriverAuto
	ctrl2.snap.Settings.LLM = domain.LLMConfig{Provider: "openai", BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini"}
	opts2 := newTestOptions(ctrl2, PageSettings, nil)
	opts2.CodexAvailable = func() bool { return false } // verify friendly fallback notice
	view2 := mygoui.NewTester(NewMainView(ctrl2, &i18n.Translator{}, opts2), 1040, 860)
	syncClick(t, view2, "AI 润色与模型")

	for _, want := range []string{
		"实时字幕校准",
		"停顿后整理口语，标出专有名词与改对的词。",
		"校准引擎",
		"未检测到本机 Codex，将改用当前模型 API。",
	} {
		if !view2.HasText(want) {
			t.Fatalf("missing text %q in %v", want, view2.Texts())
		}
	}

	const dir = "/tmp/w19-capsule-screenshots"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	path := filepath.Join(dir, "05-settings-live-canvas.png")
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", path, err)
	}
	if err := png.Encode(f, view2.Image()); err != nil {
		_ = f.Close()
		t.Fatalf("encode %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}

	// 3. No API and no Codex -> shows clear setup prompt.
	ctrl3 := newFakeController(true)
	ctrl3.snap.Settings.Language = domain.LanguageEnglish
	ctrl3.snap.Settings.AutoPolish = true
	ctrl3.snap.Settings.LiveCanvas = true
	ctrl3.snap.Settings.LiveCanvasDriver = domain.CanvasDriverAuto
	ctrl3.snap.Settings.LLM = domain.LLMConfig{}
	opts3 := newTestOptions(ctrl3, PageSettings, nil)
	opts3.CodexAvailable = func() bool { return false }
	view3 := mygoui.NewTester(NewMainView(ctrl3, &i18n.Translator{}, opts3), 1040, 860)
	syncClick(t, view3, "AI Polish & Models")
	if !view3.HasText("Configure a model API or install Codex first.") {
		t.Fatalf("expected API missing hint, got %v", view3.Texts())
	}
}

func TestW19CanvasI18nKeysPresent(t *testing.T) {
	keys := []string{
		"settings.liveCanvas",
		"settings.liveCanvasDesc",
		"settings.liveCanvasDriver",
		"settings.liveCanvasDriverAuto",
		"settings.liveCanvasDriverCodex",
		"settings.liveCanvasDriverAPI",
		"settings.liveCanvasCodexMissing",
		"settings.liveCanvasAPIMissing",
		"capsule.canvasTag",
		"capsule.canvasCalibrating",
		"capsule.canvasCorrected",
	}
	for _, lang := range []domain.Language{domain.LanguageChinese, domain.LanguageEnglish} {
		for _, k := range keys {
			v := i18n.T(lang, k)
			if v == "" || v == k {
				t.Errorf("missing translation for %s (%s)", k, lang)
			}
		}
	}
}
