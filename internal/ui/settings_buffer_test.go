package ui

import (
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func TestSettingsVoiceBufferModeDisclosure(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Theme = domain.ThemeLight
	ctrl.snap.Settings.VoiceBufferMode = false
	ctrl.snap.Settings.BufferKeepOpenAfterSend = false

	opts := newTestOptions(ctrl, PageSystem, nil)
	view := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 1280)
	waitFor(t, view, "voice buffer mode switch", func() bool {
		return view.HasText("发送前先编辑缓冲")
	})

	// Secondary switch stays hidden while VoiceBufferMode is off.
	if view.HasText("发送后保留窗口") {
		t.Fatalf("secondary switch should be hidden when VoiceBufferMode is off")
	}

	// Enable VoiceBufferMode -> secondary switch expands.
	if err := view.Click("发送前先编辑缓冲"); err != nil {
		t.Fatalf("click 发送前先编辑缓冲: %v", err)
	}
	waitFor(t, view, "keep open switch revealed", func() bool {
		return view.HasText("发送后保留窗口")
	})

	// Toggle secondary switch as well.
	if err := view.Click("发送后保留窗口"); err != nil {
		t.Fatalf("click 发送后保留窗口: %v", err)
	}
	view.Frame()

	assertNoReactiveBugs(t, view)
}
