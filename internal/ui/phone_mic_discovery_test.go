package ui

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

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
	opts := newTestOptions(ctrl, PageSettings, &copied)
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
			opts := newTestOptions(ctrl, PageSettings, nil)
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
