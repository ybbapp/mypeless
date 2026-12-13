package ui

import (
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func TestPhoneMicQRZoomLightbox(t *testing.T) {
	t.Run("click QR opens lightbox, rotate keeps open, close button and Escape dismiss", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.devices = nil

		phone := newFakeRotatingPhoneMicService(domain.PhoneMicState{
			HostName: "elm.local",
			LocalIPs: []string{"192.168.1.10"},
			Waiting:  true,
			Invite:   "http://192.168.1.10:54810/mic?t=zoom-1",
			QR:       sampleTestQRMatrix(),
		})
		var copied []string
		opts := newTestOptions(ctrl, PageHome, &copied)
		opts.PhoneMic = phone

		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 980, 680)

		waitFor(t, tt, "small QR invite visible", func() bool {
			return tt.HasText("局域网手机麦二维码") && tt.HasText("点击放大扫码")
		})
		assertNoPhoneMicIDOrCodeText(t, tt, "http://192.168.1.10:54810/mic?t=zoom-1")

		// Click small QR -> opens enlarged Lightbox modal.
		if err := tt.Click("局域网手机麦二维码"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "enlarged QR dialog open", func() bool {
			return tt.HasText("扫码连接 Mac") &&
				tt.HasText("关闭放大二维码") &&
				tt.HasText("同一 Wi-Fi 下扫码即连 · 按 Esc 或点击空白处关闭") &&
				tt.HasText("本机：elm.local · 192.168.1.10")
		})
		assertNoPhoneMicIDOrCodeText(t, tt, "http://192.168.1.10:54810/mic?t=zoom-1")

		// Verify dialog panel fits comfortably inside 980x680 window.
		panelRect, ok := tt.Find("扫码连接 Mac")
		if !ok {
			t.Fatal("expected enlarged QR dialog panel bounds")
		}
		if panelRect.X < 0 || panelRect.Y < 0 || panelRect.X+panelRect.W > 980 || panelRect.Y+panelRect.H > 680 {
			t.Fatalf("enlarged QR dialog overflows window: %+v", panelRect)
		}

		// Click Refresh QR inside enlarged modal -> calls Rotate() and keeps modal open.
		if err := tt.Click("刷新二维码"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "rotate applied while lightbox stays open", func() bool {
			phone.mu.Lock()
			defer phone.mu.Unlock()
			return phone.rotateCalls == 1 &&
				phone.lastSnapInvite == "http://192.168.1.24:54810/mic?t=rotated-1" &&
				tt.HasText("扫码连接 Mac") &&
				tt.HasText("关闭放大二维码")
		})

		// Copy Link inside enlarged modal copies the newly rotated URL.
		if err := tt.Click("复制链接"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "rotated link copied from lightbox", func() bool {
			return len(copied) == 1 && copied[0] == "http://192.168.1.24:54810/mic?t=rotated-1"
		})

		// Click top-right close button -> closes lightbox.
		if err := tt.Click("关闭放大二维码"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "lightbox closed via close button", func() bool {
			return !tt.HasText("扫码连接 Mac") && !tt.HasText("关闭放大二维码")
		})
		for tt.Animating() {
			tt.Frame()
		}

		// Re-open and press Escape -> closes lightbox.
		if err := tt.Click("局域网手机麦二维码"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "lightbox reopened", func() bool {
			return tt.HasText("扫码连接 Mac")
		})
		tt.Key(0, mygoui.KeyEscape)
		waitFor(t, tt, "lightbox closed via Escape", func() bool {
			return !tt.HasText("扫码连接 Mac") && !tt.HasText("关闭放大二维码")
		})
		for tt.Animating() {
			tt.Frame()
		}

		// Re-open and click backdrop outside panel -> closes lightbox.
		if err := tt.Click("局域网手机麦二维码"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "lightbox reopened for backdrop click", func() bool {
			return tt.HasText("扫码连接 Mac")
		})
		tt.ClickAt(mygoui.Point{X: 8, Y: 8})
		waitFor(t, tt, "lightbox closed via backdrop click", func() bool {
			return !tt.HasText("扫码连接 Mac") && !tt.HasText("关闭放大二维码")
		})
		for tt.Animating() {
			tt.Frame()
		}

		assertNoReactiveBugs(t, tt)
	})

	t.Run("auto closes when phone connects", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageEnglish
		ctrl.devices = nil

		phone := newFakePhoneMicService(domain.PhoneMicState{
			HostName: "studio.local",
			LocalIPs: []string{"192.168.1.15"},
			Waiting:  true,
			Invite:   "http://192.168.1.15:54810/mic?t=connect-auto-close",
			QR:       sampleTestQRMatrix(),
		})
		opts := newTestOptions(ctrl, PageHome, nil)
		opts.PhoneMic = phone

		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 980, 680)

		waitFor(t, tt, "english small QR visible", func() bool {
			return tt.HasText("LAN phone microphone QR code") && tt.HasText("Click to enlarge")
		})
		if err := tt.Click("LAN phone microphone QR code"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "english lightbox open", func() bool {
			return tt.HasText("Scan to Connect Mac") &&
				tt.HasText("Close enlarged QR code") &&
				tt.HasText("Scan on the same Wi-Fi to connect · Press Esc or click outside to close")
		})
		// Non-rotating service should not render Refresh QR in the modal.
		if tt.HasText("Refresh QR") {
			t.Fatalf("unexpected Refresh QR button for non-rotating service: %q", tt.Texts())
		}

		// Simulate phone connecting -> lightbox must auto-close.
		phone.setState(func(st *domain.PhoneMicState) {
			st.Waiting = false
			st.Connected = true
			st.PeerIP = "192.168.1.77"
			st.Rate = 16000
			st.Packets = 420
			st.Level = 0.35
			st.Control = true
		})
		waitFor(t, tt, "lightbox auto-closed on connect", func() bool {
			return tt.HasText("Connected") &&
				tt.HasText("Peer IP 192.168.1.77") &&
				!tt.HasText("Scan to Connect Mac") &&
				!tt.HasText("Close enlarged QR code")
		})
		for tt.Animating() {
			tt.Frame()
		}

		assertNoReactiveBugs(t, tt)
	})

	t.Run("auto closes when invite clears", func(t *testing.T) {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		ctrl.devices = nil

		phone := newFakeRotatingPhoneMicService(domain.PhoneMicState{
			HostName: "elm.local",
			LocalIPs: []string{"192.168.1.10"},
			Waiting:  true,
			Invite:   "http://192.168.1.10:54810/mic?t=clear-invite",
			QR:       sampleTestQRMatrix(),
		})
		opts := newTestOptions(ctrl, PageHome, nil)
		opts.PhoneMic = phone

		tr := &i18n.Translator{}
		tt := mygoui.NewTester(NewMainView(ctrl, tr, opts), 980, 680)

		waitFor(t, tt, "small QR visible", func() bool {
			return tt.HasText("局域网手机麦二维码")
		})
		if err := tt.Click("局域网手机麦二维码"); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tt, "lightbox open before invite clears", func() bool {
			return tt.HasText("扫码连接 Mac") && tt.HasText("关闭放大二维码")
		})

		// Simulate stopping listener (Invite becomes empty) -> lightbox must auto-close.
		phone.setState(func(st *domain.PhoneMicState) {
			st.Waiting = false
			st.Invite = ""
			st.QR = nil
		})
		waitFor(t, tt, "lightbox auto-closed when invite cleared", func() bool {
			return tt.HasText("开启手机麦") &&
				!tt.HasText("扫码连接 Mac") &&
				!tt.HasText("关闭放大二维码")
		})
		for tt.Animating() {
			tt.Frame()
		}

		assertNoReactiveBugs(t, tt)
	})
}
