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
		fast       bool
	}{
		{"confirmation", "好的", true},
		{"acknowledgement", "收到", true},
		{"English confirmation", "ok", true},
		{"English command", "continue", true},
		{"number", "1", true},
		{"alphanumeric", "2A", true},
		{"clean sentence", "我们明天早上九点在楼下集合。", true},
		{"mixed sentence", "请在 Friday 之前更新项目进度。", true},
		{"clean English sentence", "Please send me the report before lunch.", true},
		{"ordinary reduplication", "看看，谢谢，刚刚收到。", true},
		{"ordinary negation", "我不是这个意思", true},
		{"ordinary demonstrative at start", "那个方案可以", true},
		{"ordinary demonstrative after comma", "我看过了，那个方案可以", true},
		{"ordinary sentence particle", "这个方案好啊！", true},
		{"clean longer single clause", "我们明天早上到办公室以后先把最新项目资料整理一下", true},
		{"exactly 28 CJK characters", "请把今天收到的所有文件整理好以后发到工作群让大家及时查看", true},
		{"exactly 29 CJK characters", "请把今天收到的所有文件整理好以后发到工作群让大家都及时查看", false},
		{"fluent clause with comma", "等客户确认最后的修改意见，我们就安排下周正式发布。", true},
		{"sixteen short words", "a b c d e f g h i j k l m n o p", true},
		{"exactly 64 runes", "Please review the updated budget and share your feedback by now.", true},
		{"over 64 runes", "Please review the updated budget and share your feedback by noon.", false},
		{"English word boundaries", "summer number water", true},
		{"alphanumeric word boundaries", "um2", true},
		{"Chinese filler", "嗯那个明天再说", false},
		{"paused initial filler", "那个……明天再说", false},
		{"initial hesitation", "那个我觉得明天再说", false},
		{"initial interjection", "啊明天再说", false},
		{"paused mid-sentence correction", "明天出发，不是，后天出发", false},
		{"repeated demonstrative", "请看看那个那个方案", false},
		{"repeated interjection", "大家好啊啊", false},
		{"English filler", "UM, let us check", false},
		{"mixed filler", "那就先等一下 you know", false},
		{"Chinese repetition", "这个这个我觉得可以", false},
		{"English repetition", "the the plan", false},
		{"correction", "明天不对后天出发", false},
		{"English correction", "wait, no, Friday", false},
		{"long Chinese sentence", "请把今天收到的所有文件整理好以后发到工作群让大家都能及时看到", false},
		{"long English sentence", "a b c d e f g h i j k l m n o p q", false},
		{"multiple Chinese sentences", "了解。明天见。", false},
		{"multiple English sentences", "Yes! See you soon.", false},
		{"several clauses", "先准备文件，再联系客户，然后安排会议，最后同步结果。", false},
		{"multiline", "ok\r\ncontinue", false},
		{"translation", "好的", false},
		{"email scene", "好的", false},
		{"custom instructions", "好的", false},
		{"app instructions", "好的", false},
		{"selected text", "好的", false},
		{"disabled fast path", "好的", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			mode := domain.HotkeyPTT
			if test.name == "translation" {
				mode = domain.HotkeyTranslate
			}
			native := &fakeNative{activeApp: domain.ActiveAppContext{BundleID: "test.editor"}}
			if test.name == "selected text" {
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
				settings.UseSelectedText = test.name == "selected text"
				settings.DisablePolishFastPath = test.name == "disabled fast path"
				if test.name == "email scene" {
					settings.DefaultSceneID = string(domain.SceneEmail)
				}
				if test.name == "custom instructions" {
					settings.PolishInstructions = "Use a formal tone"
				}
			})
			if test.name == "app instructions" {
				if _, err := ctrl.SaveAppStyleRule(ctx, domain.AppStyleRule{BundleID: "test.editor", Instructions: "Use a formal tone", Enabled: true}); err != nil {
					t.Fatal(err)
				}
			}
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
