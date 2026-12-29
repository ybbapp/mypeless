package ui

import (
	"slices"
	"sync"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/phonemic"
)

type fakePairNotificationSink struct {
	mu        sync.Mutex
	supported bool
	shown     []PairNotification
	closed    []string
}

func (f *fakePairNotificationSink) Supported() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.supported
}

func (f *fakePairNotificationSink) Show(n PairNotification) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shown = append(f.shown, n)
	return nil
}

func (f *fakePairNotificationSink) Close(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, id)
}

func (f *fakePairNotificationSink) snapshot() ([]PairNotification, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.shown), slices.Clone(f.closed)
}

type combinedPairPhoneService struct {
	*pairApprovalPhoneService
	devices []phonemic.Device
}

func newCombinedPairPhoneService(st domain.PhoneMicState) *combinedPairPhoneService {
	return &combinedPairPhoneService{
		pairApprovalPhoneService: newPairApprovalPhoneService(st),
	}
}

func (p *combinedPairPhoneService) PhoneDevices() []phonemic.Device {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.devices)
}

func (p *combinedPairPhoneService) ApprovePairRequest(id string) error {
	p.mu.Lock()
	var devID string
	for _, r := range p.pending {
		if r.RequestID == id {
			devID = r.DeviceID
			break
		}
	}
	p.approved = append(p.approved, id)
	p.pending = slices.DeleteFunc(p.pending, func(r phonemic.PendingPairRequest) bool { return r.RequestID == id })
	// Mirror phonemic.Service.ApprovePairRequest atomically marking the device Approved.
	if devID != "" {
		for i := range p.devices {
			if p.devices[i].DeviceID == devID {
				p.devices[i].Status = phonemic.Approved
			}
		}
	}
	p.mu.Unlock()
	p.notify()
	return nil
}

func (p *combinedPairPhoneService) ApproveDevice(id string) error {
	p.mu.Lock()
	for i := range p.devices {
		if p.devices[i].DeviceID == id {
			p.devices[i].Status = phonemic.Approved
		}
	}
	p.mu.Unlock()
	p.notify()
	return nil
}

func (p *combinedPairPhoneService) RemoveDevice(id string) error {
	p.mu.Lock()
	p.devices = slices.DeleteFunc(p.devices, func(d phonemic.Device) bool { return d.DeviceID == id })
	p.mu.Unlock()
	p.notify()
	return nil
}

func (p *combinedPairPhoneService) setDevices(devs []phonemic.Device) {
	p.mu.Lock()
	p.devices = slices.Clone(devs)
	p.mu.Unlock()
	p.notify()
}

func TestPairNotifierDeduplicationAndCooldown(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	phone := newCombinedPairPhoneService(domain.PhoneMicState{Waiting: true})
	sink := &fakePairNotificationSink{supported: true}
	var firstSeen []string
	notifier := NewPairNotifier(PairNotifierOptions{
		PhoneMic:    phone,
		Translator:  &i18n.Translator{},
		Language:    func() domain.Language { return domain.LanguageChinese },
		Sink:        sink,
		Now:         func() time.Time { return now },
		Cooldown:    60 * time.Second,
		OnFirstSeen: func(item PendingPairItem) { firstSeen = append(firstSeen, item.DeviceID) },
	})

	// 1. First pending request notifies exactly once with stable pair-req:<deviceID>.
	phone.setPending([]phonemic.PendingPairRequest{{
		RequestID:  "req-1",
		DeviceID:   "dev-meizu",
		DeviceName: "MEIZU 21 Pro",
		Platform:   "android",
		IP:         "192.168.1.88",
		CreatedAt:  now,
		ExpiresAt:  now.Add(60 * time.Second),
	}})
	notifier.Sync()
	shown, closed := sink.snapshot()
	if len(shown) != 1 || shown[0].ID != "pair-req:dev-meizu" || shown[0].Group != PairNotificationGroup {
		t.Fatalf("unexpected initial notifications: %+v", shown)
	}
	if len(closed) != 0 || !slices.Equal(firstSeen, []string{"dev-meizu"}) {
		t.Fatalf("closed=%v firstSeen=%v", closed, firstSeen)
	}

	// 2. Retry with a brand-new requestID + unrelated Watch sync + duplicate PhoneDevices entry
	//    must NOT fire another notification.
	now = now.Add(10 * time.Second)
	phone.setDevices([]phonemic.Device{{
		DeviceID:   "dev-meizu",
		DeviceName: "MEIZU 21 Pro",
		Status:     phonemic.Pending,
		IP:         "192.168.1.88",
	}})
	phone.setPending([]phonemic.PendingPairRequest{{
		RequestID:  "req-2-retry",
		DeviceID:   "dev-meizu",
		DeviceName: "MEIZU 21 Pro",
		Platform:   "android",
		IP:         "192.168.1.88",
		CreatedAt:  now,
		ExpiresAt:  now.Add(60 * time.Second),
	}})
	notifier.Sync()
	notifier.Sync() // unrelated Watch wakeup
	shown, closed = sink.snapshot()
	if len(shown) != 1 || len(closed) != 0 || len(firstSeen) != 1 {
		t.Fatalf("duplicate notification fired: shown=%d closed=%v firstSeen=%v", len(shown), closed, firstSeen)
	}

	// 3. Explicit resolution (approve/reject) closes notification and allows an immediate new cycle.
	phone.setDevices(nil)
	_ = phone.ApprovePairRequest("req-2-retry")
	notifier.MarkResolved("dev-meizu")
	notifier.Sync()
	shown, closed = sink.snapshot()
	if len(shown) != 1 || !slices.Equal(closed, []string{"pair-req:dev-meizu"}) {
		t.Fatalf("expected close after resolve: shown=%d closed=%v", len(shown), closed)
	}

	now = now.Add(2 * time.Second)
	phone.setPending([]phonemic.PendingPairRequest{{
		RequestID:  "req-3-new-cycle",
		DeviceID:   "dev-meizu",
		DeviceName: "MEIZU 21 Pro",
		Platform:   "android",
		IP:         "192.168.1.88",
		CreatedAt:  now,
		ExpiresAt:  now.Add(60 * time.Second),
	}})
	notifier.Sync()
	shown, _ = sink.snapshot()
	if len(shown) != 2 {
		t.Fatalf("expected new notification after explicit resolve, got %d", len(shown))
	}

	// 4. Natural expiry closes notification AND applies 60s cooldown.
	now = now.Add(61 * time.Second)
	phone.setPending(nil)
	notifier.Sync()
	_, closed = sink.snapshot()
	if len(closed) != 2 || closed[1] != "pair-req:dev-meizu" {
		t.Fatalf("expected close on expiry, got %v", closed)
	}

	// Re-request 20s after expiry (within 60s cooldown) -> suppressed.
	now = now.Add(20 * time.Second)
	phone.setPending([]phonemic.PendingPairRequest{{
		RequestID:  "req-4-storm",
		DeviceID:   "dev-meizu",
		DeviceName: "MEIZU 21 Pro",
		Platform:   "android",
		IP:         "192.168.1.88",
		CreatedAt:  now,
		ExpiresAt:  now.Add(60 * time.Second),
	}})
	notifier.Sync()
	shown, _ = sink.snapshot()
	if len(shown) != 2 {
		t.Fatalf("expected cooldown suppression, got %d notifications", len(shown))
	}

	// After cooldown elapses -> notifies again.
	now = now.Add(45 * time.Second)
	notifier.Sync()
	shown, _ = sink.snapshot()
	if len(shown) != 3 {
		t.Fatalf("expected notification after cooldown elapsed, got %d", len(shown))
	}
}

func TestHandlePairNotificationClickRouting(t *testing.T) {
	nav := &Navigator{}
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	phone := newCombinedPairPhoneService(domain.PhoneMicState{
		HostName: "mac.local",
		LocalIPs: []string{"192.168.1.10"},
		Waiting:  true,
		Invite:   "https://mypeless.ybbapp.com/m#test",
		QR:       sampleTestQRMatrix(),
	})
	opts := newTestOptions(ctrl, PageHome, nil)
	opts.Navigator = nav
	opts.PhoneMic = phone

	// Unrelated notification ID is ignored.
	showCount := 0
	if HandlePairNotificationClick("other:123", nav, func() { showCount++ }) {
		t.Fatal("unrelated notification should not be handled")
	}
	if showCount != 0 {
		t.Fatalf("showMain called %d times for unrelated notification", showCount)
	}

	// Cold-launch style click before view mounts queues navigation to PagePhonePairing.
	if !HandlePairNotificationClick("pair-req:dev-iphone", nav, func() { showCount++ }) {
		t.Fatal("expected pair-req notification to be handled")
	}
	if showCount != 1 {
		t.Fatalf("showMain called %d times, want 1", showCount)
	}

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 880)
	waitFor(t, tt, "navigated to pairing card", func() bool {
		return tt.HasText("局域网手机麦") && tt.HasText("多设备与同步")
	})

	// Warm click from Home switches back to Config Center pairing card.
	syncClick(t, tt, "首页")
	waitFor(t, tt, "back home", func() bool { return tt.HasText("开始录音") && !tt.HasText("开始试说") })
	if !HandlePairNotificationClick("pair-req:dev-iphone", nav, func() { showCount++ }) {
		t.Fatal("expected warm click to be handled")
	}
	waitFor(t, tt, "warm click routed to pairing", func() bool {
		return tt.HasText("局域网手机麦") && showCount == 2
	})
	assertNoReactiveBugs(t, tt)
}

func TestDockPairingNoticeFlowAndMultipleMerge(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.devices = []domain.AudioDevice{{ID: "built-in", Name: "MacBook Pro Mic", Default: true}}

	phone := newCombinedPairPhoneService(domain.PhoneMicState{
		HostName: "elo",
		LocalIPs: []string{"192.168.50.50"},
		Waiting:  true,
		Invite:   "https://mypeless.ybbapp.com/m#0123456789abcdef0123456789abcdef",
		QR:       sampleTestQRMatrix(),
	})
	sink := &fakePairNotificationSink{supported: true}
	notifier := NewPairNotifier(PairNotifierOptions{
		PhoneMic:   phone,
		Translator: &i18n.Translator{},
		Language:   func() domain.Language { return domain.LanguageChinese },
		Sink:       sink,
		Now:        func() time.Time { return now },
	})
	opts := newTestOptions(ctrl, PageHistory, nil)
	opts.PhoneMic = phone
	opts.PairNotifier = notifier
	opts.IsWindowVisible = func() bool { return true }

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 880)
	notifier.Start(t.Context())

	// Single request appears in sidebar dock notice and in-app banner.
	phone.setPending([]phonemic.PendingPairRequest{{
		RequestID:  "req-1",
		DeviceID:   "dev-meizu",
		DeviceName: "MEIZU 21 Pro",
		Platform:   "android",
		IP:         "192.168.50.88",
		CreatedAt:  now,
		ExpiresAt:  now.Add(60 * time.Second),
	}})
	waitFor(t, tt, "single dock notice visible", func() bool {
		return tt.HasText("「MEIZU 21 Pro」请求配对") && tt.HasText("查看")
	})

	// Second request (via PhoneDevices only) merges into "等 2 个配对请求".
	phone.setDevices([]phonemic.Device{{
		DeviceID:   "dev-iphone",
		DeviceName: "iPhone 16 Pro",
		Status:     phonemic.Pending,
		IP:         "192.168.50.91",
	}})
	waitFor(t, tt, "merged dock notice visible", func() bool {
		return tt.HasText("「MEIZU 21 Pro」等 2 个配对请求")
	})

	// Duplicate PhoneDevices entry for dev-meizu does NOT inflate count to 3.
	phone.setDevices([]phonemic.Device{
		{DeviceID: "dev-meizu", DeviceName: "MEIZU 21 Pro", Status: phonemic.Pending, IP: "192.168.50.88"},
		{DeviceID: "dev-iphone", DeviceName: "iPhone 16 Pro", Status: phonemic.Pending, IP: "192.168.50.91"},
	})
	tt.Frame()
	if tt.HasText("等 3 个") {
		t.Fatalf("duplicate device inflated pending count: %v", tt.Texts())
	}

	// Clicking "查看" navigates directly to Config Center phone pairing card.
	// Verify MEIZU renders via pairRequests (not duplicated in renderPhoneDevices).
	syncClick(t, tt, "查看")
	waitFor(t, tt, "routed to phone pairing card", func() bool {
		return tt.HasText("局域网手机麦") && tt.HasText("仅在确认是本人设备时允许连接") &&
			tt.HasText("允许连接") && tt.HasText("拒绝")
	})

	// Approving both clears the dock notice completely and closes both system notifications.
	syncClick(t, tt, "允许连接")
	waitFor(t, tt, "one request remaining", func() bool {
		return tt.HasText("「iPhone 16 Pro」请求配对")
	})
	syncClick(t, tt, "允许连接")
	waitFor(t, tt, "dock notice cleared", func() bool {
		return !tt.HasText("请求配对") && !tt.HasText("配对请求")
	})
	_, closed := sink.snapshot()
	if !slices.Contains(closed, "pair-req:dev-meizu") || !slices.Contains(closed, "pair-req:dev-iphone") {
		t.Fatalf("expected both notifications closed, got %v", closed)
	}
	assertNoReactiveBugs(t, tt)
}
