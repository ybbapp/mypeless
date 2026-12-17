package ui

import (
	"context"
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type reviewFake struct {
	testSetupPrompt
	cancelled []string
	confirmed chan string
}

func (f *reviewFake) SubscribeSetup(context.Context) <-chan domain.SetupState {
	ch := make(chan domain.SetupState, 1)
	ch <- domain.SetupState{Phase: "waiting_user", SessionID: "session", PlanID: "plan"}
	close(ch)
	return ch
}

func (f *reviewFake) Pending(string, string) (domain.SetupPlan, domain.SetupValues, bool) {
	plan := domain.SetupPlan{Changes: []domain.SetupChange{
		{Key: "stt.provider", Before: "", After: "openai"},
		{Key: "autoPolish", Before: false, After: true},
	}}
	return plan, domain.SetupValues{STT: domain.STTConfig{Provider: "openai"}}, true
}

func (f *reviewFake) Cancel(sid string) { f.cancelled = append(f.cancelled, sid) }

func (f *reviewFake) ConfirmSetup(_ context.Context, sid, id, _, _ string) {
	f.confirmed <- sid + "/" + id
}

func TestSetupReviewDismissal(t *testing.T) {
	for _, action := range []string{"escape", "backdrop", "取消", "确认并测试"} {
		t.Run(action, func(t *testing.T) {
			ctrl := newFakeController(true)
			ctrl.snap.Settings.Language = domain.LanguageChinese
			opts := newTestOptions(ctrl, PageHome, nil)
			service := &reviewFake{confirmed: make(chan string, 1)}
			opts.Setup = service
			tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 680)
			waitFor(t, tt, "review", func() bool { return tt.HasText("确认并测试") })
			for _, label := range []string{"语音识别服务 · — → openai", "自动润色 · 关闭 → 开启", "语音识别 · openai\nAI 润色 · —"} {
				if !tt.HasExactText(label) {
					t.Fatal(label, tt.Texts())
				}
			}
			switch action {
			case "escape":
				tt.KeyPress(0, mygoui.KeyEscape)
			case "backdrop":
				tt.ClickAt(mygoui.Point{X: 8, Y: 8})
			default:
				syncClick(t, tt, action)
			}
			waitFor(t, tt, "review closed", func() bool { return !tt.HasText("确认并测试") })
			if action == "确认并测试" {
				waitFor(t, tt, "confirmed", func() bool { return len(service.confirmed) > 0 })
				if <-service.confirmed != "session/plan" || len(service.cancelled) != 0 {
					t.Fatal(service.cancelled)
				}
			} else if len(service.cancelled) != 1 || service.cancelled[0] != "session" || len(service.confirmed) != 0 {
				t.Fatal(service.cancelled)
			}
		})
	}
}
