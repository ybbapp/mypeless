package ui

import (
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/phonemic"
)

func TestPhoneDeviceLabelsUseShortIDs(t *testing.T) {
	msg := func(key string, _ ...any) string { return key }
	approved := formatPhoneDeviceLabel(phonemic.Device{DeviceID: "0123456789abcdef0123456789abcdef", DeviceName: "iPhone 17", Status: phonemic.Approved}, msg)
	pending := formatPhoneDeviceLabel(phonemic.Device{DeviceID: "0123456789abcdef0123456789abcdef", DeviceName: "iPhone 17", Status: phonemic.Pending}, msg)
	if approved != "iPhone 17 · cdef" || pending != "iPhone 17 · 89abcdef" {
		t.Fatalf("approved=%q pending=%q", approved, pending)
	}
}

type accessPhone struct {
	*fakePhoneMicService
	device phonemic.Device
	last   string
}

func (phone *accessPhone) PhoneDevices() []phonemic.Device {
	phone.mu.Lock()
	defer phone.mu.Unlock()
	return []phonemic.Device{phone.device}
}

func (phone *accessPhone) update(id, status string, connected bool) error {
	phone.mu.Lock()
	defer phone.mu.Unlock()
	phone.last = id
	phone.device.Status, phone.device.Connected = status, connected
	return nil
}

func (phone *accessPhone) ApproveDevice(id string) error {
	return phone.update(id, phonemic.Approved, false)
}
func (phone *accessPhone) RemoveDevice(id string) error {
	return phone.update(id, phonemic.Blocked, false)
}

func TestPhoneDeviceActions(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.devices = nil
	phone := &accessPhone{
		fakePhoneMicService: newFakePhoneMicService(domain.PhoneMicState{}),
		device:              phonemic.Device{DeviceID: "test-phone", Status: phonemic.Approved, Connected: true},
	}
	opts := newTestOptions(ctrl, PagePhonePairing, nil)
	opts.PhoneMic = phone
	tester := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 880)

	// Connected device exposes only "删除" (no "拉黑", "踢出", or "批准").
	waitFor(t, tester, "remove visible", func() bool {
		return tester.HasText("test-phone · 已连接") && tester.HasText("删除") &&
			!tester.HasText("拉黑") && !tester.HasText("踢出") && !tester.HasText("批准")
	})

	// Deleting hides the device completely — no blacklist UI is shown to the user.
	if err := tester.Click("删除"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tester, "deleted device hidden", func() bool {
		return !tester.HasText("test-phone") && !tester.HasText("黑名单") && !tester.HasText("解除拉黑")
	})
	phone.mu.Lock()
	if phone.last != "test-phone" {
		phone.mu.Unlock()
		t.Fatalf("remove targeted %q", phone.last)
	}
	phone.last = ""
	phone.mu.Unlock()

	// When the deleted device applies to rejoin, it appears with the unified pairing card ("允许连接" / "拒绝").
	_ = phone.update("test-phone", phonemic.Pending, false)
	phone.setState(func(*domain.PhoneMicState) {})
	waitFor(t, tester, "rejoin request shown", func() bool {
		return tester.HasText("「test-phone」（st-phone）请求通过局域网连接") &&
			tester.HasText("申请重新加入 · 批准后请重连") &&
			tester.HasText("允许连接") && tester.HasText("拒绝")
	})
	if err := tester.Click("允许连接"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tester, "approved back to allowed", func() bool {
		return tester.HasText("test-phone · 允许连接") && tester.HasText("删除") && !tester.HasText("拒绝")
	})
	phone.mu.Lock()
	if phone.last != "test-phone" {
		phone.mu.Unlock()
		t.Fatalf("approve targeted %q", phone.last)
	}
	phone.mu.Unlock()
	assertNoReactiveBugs(t, tester)
}
