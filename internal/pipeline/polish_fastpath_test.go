package pipeline

import (
	"context"
	"testing"

	"github.com/ybbapp/mypeless/internal/domain"
)

type fastPathLLM struct {
	fakePolishClient
	translations chan domain.TranslateRequest
}

func (client *fastPathLLM) Translate(_ context.Context, _ domain.LLMConfig, req domain.TranslateRequest) (string, error) {
	client.translations <- req
	return "AI output", nil
}

func TestPolishFastPath(t *testing.T) {
	for _, test := range []struct {
		name, text string
		minChars   int
		fast       bool
	}{
		{"short confirmation under default 20", "好的", 0, true},
		{"short correction", "明天，不对，周四", 0, false},
		{"English correction", "A, actually B", 0, false},
		{"follow up", "补充一下，刚才那个", 0, false},
		{"word boundary", "await", 0, true},
		{"short Chinese sentence under default 20", "我们明天早上九点在楼下集合。", 0, true},
		{"short mixed sentence under default 20", "请在 Friday 前更新进度。", 0, true},
		{"short with punctuation under default 20", "了解。明天见。", 0, true},
		{"19 chars under default 20", "一二三四五六七八九十一二三四五六七八九", 0, true},
		{"20 chars reaches default threshold", "一二三四五六七八九十一二三四五六七八九十", 0, false},
		{"long paragraph runs AI polish", "请把今天收到的所有文件整理好以后发到工作群让大家都能及时看到并回复", 0, false},
		{"custom threshold 40 skips 30 chars", "请把今天收到的所有文件整理好以后发到工作群让大家及时查看一下", 40, true},
		{"custom threshold 10 polishes 14 chars", "我们明天早上九点在楼下集合。", 10, false},
		{"zero threshold (-1) always polishes short text", "好的", -1, false},
		{"translation never skips", "好的", 0, false},
		{"email scene never skips", "好的", 0, false},
		{"selected text never skips", "好的", 0, false},
		{"disabled fast path never skips", "好的", 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			mode := domain.HotkeyPTT
			if test.name == "translation never skips" {
				mode = domain.HotkeyTranslate
			}
			native := &fakeNative{activeApp: domain.ActiveAppContext{BundleID: "test.editor"}}
			if test.name == "selected text never skips" {
				native.selected = "a draft"
			}
			hotkeys := &skipHotkeys{fakeHotkeys: newFakeHotkeys(), gates: make(chan bool, 4)}
			polishes := make(chan domain.PolishRequest, 4)
			client := &fastPathLLM{
				fakePolishClient: fakePolishClient{polish: func(_ context.Context, req domain.PolishRequest) (string, error) {
					polishes <- req
					return "AI output", nil
				}},
				translations: make(chan domain.TranslateRequest, 4),
			}
			engine := &fakeSTTEngine{id: domain.STTAppleSpeech, fn: func(context.Context, domain.AudioBuffer, domain.TranscribeOptions) (domain.Transcription, error) {
				return domain.Transcription{Text: test.text}, nil
			}}
			ctrl, sub := dictationFixture(t, Deps{Audio: &fakeAudio{}, Native: native, Hotkeys: hotkeys, LLM: client}, engine, func(settings *domain.Settings) {
				settings.AutoPolish = true
				settings.LLM = domain.LLMConfig{Provider: "test", BaseURL: "http://localhost/v1", Model: "test-model"}
				settings.PolishMinChars = test.minChars
				settings.UseSelectedText = test.name == "selected text never skips"
				settings.DisablePolishFastPath = test.name == "disabled fast path never skips"
				if test.name == "email scene never skips" {
					settings.DefaultSceneID = string(domain.SceneEmail)
				}
			})
			if err := ctrl.StartRecording(ctx, mode); err != nil {
				t.Fatal(err)
			}
			if err := ctrl.StopRecording(ctx); err != nil {
				t.Fatal(err)
			}
			capsule := awaitPhase(t, sub, domain.CapsuleSuccess)
			output, provider, key := "AI output", "test", "capsule.success"
			wantPolishes, wantTranslations := 1, 0
			if test.fast {
				output, provider, key = test.text, "", "capsule.fastPathSuccess"
				wantPolishes = 0
				if len(hotkeys.gates) != 0 {
					t.Fatal("fast path enabled the manual polish skip hotkey")
				}
			} else if mode == domain.HotkeyTranslate {
				wantPolishes, wantTranslations = 0, 1
			}
			if len(polishes) != wantPolishes || len(client.translations) != wantTranslations {
				t.Fatalf("LLM calls: polish=%d, translate=%d; want %d, %d", len(polishes), len(client.translations), wantPolishes, wantTranslations)
			}
			if capsule.Message.Key != key {
				t.Fatalf("success message = %q, want %q", capsule.Message.Key, key)
			}
			if len(native.injections) != 1 || native.injections[0].Text != output {
				t.Fatalf("injections = %+v, want %q", native.injections, output)
			}
			assertDictationHistory(t, ctrl, test.text, output, provider)
		})
	}
}
