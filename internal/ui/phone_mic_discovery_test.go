package ui

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/phonemic"
)

type discoveryPhoneService struct {
	*fakePhoneMicService
	active bool
	nearby []phonemic.NearbyDevice
	toggles []bool
}

func newDiscoveryPhoneService(st domain.PhoneMicState) *discoveryPhoneService {
	return &discoveryPhoneService{
		fakePhoneMicService: newFakePhoneMicService(st),
	}
}

func (p *discoveryPhoneService) DiscoveryActive() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.active
}

func (p *discoveryPhoneService) SetDiscoveryActive(active bool) {
	p.mu.Lock()
	p.active = active
	p.toggles = append(p.toggles, active)
	if !active {
		p.nearby = nil
	}
	p.mu.Unlock()
	p.notify()
}

func (p *discoveryPhoneService) NearbyDevices() []phonemic.NearbyDevice {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.active {
		return nil
	}
	out := make([]phonemic.NearbyDevice, len(p.nearby))
	for i, d := range p.nearby {
		d.Addresses = slices.Clone(d.Addresses)
		out[i] = d
	}
	return out
}

func (p *discoveryPhoneService) setNearby(devs []phonemic.NearbyDevice) {
	p.mu.Lock()
	p.nearby = devs
	p.mu.Unlock()
	p.notify()
}

func (p *discoveryPhoneService) notify() {
	p.setState(func(*domain.PhoneMicState) {})
}

func sampleNearbyDevices() []phonemic.NearbyDevice {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	return []phonemic.NearbyDevice{
		{
			ID:        "desktop:rid:aaaa1111bbbb2222",
			Name:      "Mac Studio",
			Platform:  "macos",
			Role:      "desktop",
			Addresses: []string{"192.168.1.24", "fd00::24"},
			Port:      19421,
			Channel:   "stable",
			RID:       "aaaa1111bbbb2222",
			Verified:  false,
			LastSeen:  now,
		},
		{
			ID:        "desktop:rid:cccc3333dddd4444",
			Name:      "Gaming-PC",
			Platform:  "windows",
			Role:      "desktop",
			Addresses: []string{"192.168.1.38"},
			Port:      19421,
			Channel:   "stable",
			RID:       "cccc3333dddd4444",
			Verified:  false,
			LastSeen:  now,
		},
		{
			ID:        "0123456789abcdef",
			Name:      "Evan 的 iPhone",
			Platform:  "ios",
			Role:      "mobile",
			Addresses: []string{"192.168.1.88"},
			Verified:  false,
			LastSeen:  now,
		},
		{
			ID:        "fedcba9876543210",
			Name:      "Pixel 9 Pro",
			Platform:  "android",
			Role:      "mobile",
			Addresses: []string{"192.168.1.92"},
			Verified:  false,
			LastSeen:  now,
		},
	}
}

func TestPhoneMicDiscoveryInteractionAndCleanup(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	phone := newDiscoveryPhoneService(domain.PhoneMicState{
		HostName: "MacBook-Pro.local",
		LocalIPs: []string{"192.168.1.10"},
		Waiting:  true,
		Invite:   "https://mypeless.ybbapp.com/m#0123456789abcdef0123456789abcdef",
		QR:       sampleTestQRMatrix(),
	})

	var copied []string
	opts := newTestOptions(ctrl, PagePhonePairing, &copied)
	opts.PhoneMic = phone
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1080, 1280)

	// Default off: discovery button visible, not scanning.
	waitFor(t, tt, "discovery idle visible", func() bool {
		return tt.HasText("查找附近设备") && tt.HasText("查找设备") && !tt.HasText("停止查找")
	})
	if phone.DiscoveryActive() {
		t.Fatal("discovery must default to inactive")
	}

	// Click "查找设备" -> turns on scanning and shows empty state.
	if err := tt.Click("查找设备"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "discovery scanning empty state", func() bool {
		return phone.DiscoveryActive() && tt.HasText("停止查找") && tt.HasText("扫描中") && tt.HasText("暂未发现附近设备")
	})

	// Deliver nearby Mac, Windows, iPhone, Android devices -> UI updates reactively.
	phone.setNearby(sampleNearbyDevices())
	waitFor(t, tt, "nearby devices rendered", func() bool {
		return tt.HasText("Mac Studio") &&
			tt.HasText("Gaming-PC") &&
			tt.HasText("Evan 的 iPhone") &&
			tt.HasText("Pixel 9 Pro") &&
			tt.HasText("macOS") &&
			tt.HasText("Windows") &&
			tt.HasText("iOS") &&
			tt.HasText("Android") &&
			tt.HasText("192.168.1.24:19421 · +1") &&
			tt.HasText("192.168.1.38:19421") &&
			tt.HasText("已发现 4 台")
	})

	// Copy desktop address copies ip:port.
	if err := tt.Click("复制地址 · Mac Studio"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "desktop address copied", func() bool {
		return len(copied) == 1 && copied[0] == "192.168.1.24:19421"
	})

	// Copy mobile invite link copies invite URL.
	if err := tt.Click("复制配对链接 · Evan 的 iPhone"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "mobile invite copied", func() bool {
		return len(copied) == 2 && copied[1] == "https://mypeless.ybbapp.com/m#0123456789abcdef0123456789abcdef"
	})

	// Click "停止查找" stops scanning and clears list.
	if err := tt.Click("停止查找"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "discovery stopped", func() bool {
		return !phone.DiscoveryActive() && tt.HasText("查找设备") && !tt.HasText("Mac Studio")
	})

	// Start scanning again, then leave Settings page -> OnCleanup must stop discovery automatically.
	if err := tt.Click("查找设备"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "discovery restarted", func() bool { return phone.DiscoveryActive() })

	if err := tt.Click("首页"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "discovery stopped when navigating away", func() bool {
		return !phone.DiscoveryActive()
	})
	assertNoReactiveBugs(t, tt)
}

func TestPhoneMicDiscoveryEnglishAndScreenshots(t *testing.T) {
	outDir := os.Getenv("DESKTOP_DISCOVERY_SHOTS_DIR")
	if outDir == "" {
		outDir = t.TempDir()
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		lang  domain.Language
		theme domain.Theme
		w, h  float32
	}{
		{name: "discovery-zh-light.png", lang: domain.LanguageChinese, theme: domain.ThemeLight, w: 980, h: 1240},
		{name: "discovery-zh-dark.png", lang: domain.LanguageChinese, theme: domain.ThemeDark, w: 980, h: 1240},
		{name: "discovery-en-light-narrow.png", lang: domain.LanguageEnglish, theme: domain.ThemeLight, w: 780, h: 1320},
		{name: "discovery-en-dark-narrow.png", lang: domain.LanguageEnglish, theme: domain.ThemeDark, w: 780, h: 1320},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := newFakeController(true)
			ctrl.snap.Settings.Language = tc.lang
			ctrl.snap.Settings.Theme = tc.theme
			phone := newDiscoveryPhoneService(domain.PhoneMicState{
				HostName: "MacBook-Pro.local",
				LocalIPs: []string{"192.168.1.10"},
				Waiting:  true,
				Invite:   "https://mypeless.ybbapp.com/m#0123456789abcdef0123456789abcdef",
				QR:       sampleTestQRMatrix(),
			})
			opts := newTestOptions(ctrl, PagePhonePairing, nil)
			opts.PhoneMic = phone
			tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), tc.w, tc.h)

			startLabel := "查找设备"
			stopLabel := "停止查找"
			if tc.lang == domain.LanguageEnglish {
				startLabel = "Find Devices"
				stopLabel = "Stop"
			}
			waitFor(t, tt, "start button ready", func() bool { return tt.HasText(startLabel) })
			if err := tt.Click(startLabel); err != nil {
				t.Fatal(err)
			}
			phone.setNearby(sampleNearbyDevices())
			waitFor(t, tt, "nearby devices visible", func() bool {
				return tt.HasText(stopLabel) && tt.HasText("Mac Studio") && tt.HasText("Gaming-PC") &&
					tt.HasText("Evan 的 iPhone") && tt.HasText("Pixel 9 Pro")
			})
			tt.Advance(150 * time.Millisecond)

			// Verify buttons do not overflow horizontally past window width.
			for _, label := range []string{stopLabel} {
				rect, ok := tt.Find(label)
				if !ok {
					t.Fatalf("missing button %q", label)
				}
				if rect.X < 0 || rect.X+rect.W > tc.w {
					t.Fatalf("button %q overflows width %.0f: %+v", label, tc.w, rect)
				}
			}

			var buf bytes.Buffer
			if err := png.Encode(&buf, tt.Image()); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(outDir, tc.name), buf.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			assertNoReactiveBugs(t, tt)
		})
	}
}

type pairApprovalPhoneService struct {
	*discoveryPhoneService
	pending  []phonemic.PendingPairRequest
	approved []string
	rejected []string
}

func newPairApprovalPhoneService(st domain.PhoneMicState) *pairApprovalPhoneService {
	return &pairApprovalPhoneService{
		discoveryPhoneService: newDiscoveryPhoneService(st),
	}
}

func (p *pairApprovalPhoneService) PendingPairRequests() []phonemic.PendingPairRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.pending)
}

func (p *pairApprovalPhoneService) ApprovePairRequest(id string) error {
	p.mu.Lock()
	p.approved = append(p.approved, id)
	p.pending = slices.DeleteFunc(p.pending, func(r phonemic.PendingPairRequest) bool { return r.RequestID == id })
	p.mu.Unlock()
	p.notify()
	return nil
}

func (p *pairApprovalPhoneService) RejectPairRequest(id string) error {
	p.mu.Lock()
	p.rejected = append(p.rejected, id)
	p.pending = slices.DeleteFunc(p.pending, func(r phonemic.PendingPairRequest) bool { return r.RequestID == id })
	p.mu.Unlock()
	p.notify()
	return nil
}

func (p *pairApprovalPhoneService) setPending(reqs []phonemic.PendingPairRequest) {
	p.mu.Lock()
	p.pending = slices.Clone(reqs)
	p.mu.Unlock()
	p.notify()
}

func TestPhoneMicPairRequestAutoExpandAndApproval(t *testing.T) {
	// Smart-collapse panel starts collapsed with a local mic, then auto-expands when a LAN pair request arrives.
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.devices = []domain.AudioDevice{{ID: "built-in", Name: "MacBook Pro Mic", Default: true}}

	phone := newPairApprovalPhoneService(domain.PhoneMicState{
		HostName: "elo",
		LocalIPs: []string{"192.168.50.50"},
		Waiting:  true,
		Invite:   "https://mypeless.ybbapp.com/m#0123456789abcdef0123456789abcdef",
		QR:       sampleTestQRMatrix(),
	})
	opts := newTestOptions(ctrl, PagePhonePairing, nil)
	opts.PhoneMic = phone
	var st *appState
	tt := mygoui.NewTester(func() {
		st = newAppState(ctrl, &i18n.Translator{}, opts, mygoui.Current())
		st.mount()
		mygoui.DynamicOn(st.lang.Get, func(lang domain.Language) {
			mygoui.Column().Style(style.Width(style.Fill), style.Padding(16)).Children(func() {
				renderPhoneMicPanel(st, lang, false, mygoui.NewSignal(false))
			})
		})
	}, 1040, 960)
	t.Cleanup(func() {
		if st != nil {
			st.cancel()
		}
	})

	// Initially collapsed because a local mic exists and no phone is connected.
	waitFor(t, tt, "phone card collapsed initially", func() bool {
		return tt.HasText("局域网手机麦") && tt.HasText("展开二维码") && !tt.HasText("允许连接")
	})

	// Inbound LAN pair request arrives -> card auto-expands and shows approval banner.
	now := time.Date(2026, 12, 22, 18, 30, 0, 0, time.UTC)
	phone.setPending([]phonemic.PendingPairRequest{
		{
			RequestID:  "req-allow-1",
			DeviceID:   "dev-meizu",
			DeviceName: "MEIZU 21 Pro",
			Platform:   "android",
			IP:         "192.168.50.88",
			CreatedAt:  now,
			ExpiresAt:  now.Add(60 * time.Second),
		},
	})
	waitFor(t, tt, "pair request card auto-expanded", func() bool {
		return tt.HasText("「MEIZU 21 Pro」（192.168.50.88）请求通过局域网连接") &&
			tt.HasText("允许连接") && tt.HasText("拒绝")
	})

	// Click "允许连接" -> approves request and removes banner.
	if err := tt.Click("允许连接"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "pair request approved", func() bool {
		phone.mu.Lock()
		ok := slices.Equal(phone.approved, []string{"req-allow-1"})
		phone.mu.Unlock()
		return ok && !tt.HasText("「MEIZU 21 Pro」（192.168.50.88）请求通过局域网连接")
	})

	// Second request in English -> click "Decline".
	settings := ctrl.Snapshot().Settings
	settings.Language = domain.LanguageEnglish
	if err := ctrl.UpdateSettings(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	phone.setPending([]phonemic.PendingPairRequest{
		{
			RequestID:  "req-decline-2",
			DeviceID:   "dev-iphone",
			DeviceName: "iPhone 16 Pro",
			Platform:   "ios",
			IP:         "192.168.50.91",
			CreatedAt:  now.Add(5 * time.Second),
			ExpiresAt:  now.Add(65 * time.Second),
		},
	})
	waitFor(t, tt, "english pair request rendered", func() bool {
		return tt.HasText(`"iPhone 16 Pro" (192.168.50.91) wants to connect over LAN`) &&
			tt.HasText("Allow") && tt.HasText("Decline")
	})
	if err := tt.Click("Decline"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "pair request declined", func() bool {
		phone.mu.Lock()
		ok := slices.Equal(phone.rejected, []string{"req-decline-2"})
		phone.mu.Unlock()
		return ok && !tt.HasText(`"iPhone 16 Pro" (192.168.50.91) wants to connect over LAN`)
	})
	assertNoReactiveBugs(t, tt)
}
