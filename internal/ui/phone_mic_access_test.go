package ui

import (
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/phonemic"
)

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
	return phone.update(id, phonemic.Approved, true)
}
func (phone *accessPhone) KickDevice(id string) error {
	return phone.update(id, phonemic.Approved, false)
}
func (phone *accessPhone) BlockDevice(id string) error {
	return phone.update(id, phonemic.Blocked, false)
}
func (phone *accessPhone) UnblockDevice(id string) error {
	return phone.update(id, phonemic.Approved, false)
}

func TestPhoneDeviceActions(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.devices = nil
	phone := &accessPhone{
		fakePhoneMicService: newFakePhoneMicService(domain.PhoneMicState{}),
		device:              phonemic.Device{DeviceID: "test-phone", Status: phonemic.Approved, Connected: true},
	}
	opts := newTestOptions(ctrl, PageHome, nil)
	opts.PhoneMic = phone
	tester := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 880)

	// Device access & blacklist controls stay collapsed inside "安全与高级" by default.
	waitFor(t, tester, "advanced collapsed", func() bool {
		return tester.HasText("安全与高级") && !tester.HasText("拉黑") && !tester.HasText("解除拉黑") && !tester.HasText("批准")
	})
	if err := tester.Click("安全与高级"); err != nil {
		t.Fatal(err)
	}

	// Expanded "安全与高级" shows Kick and Block for connected device, without manual Approve.
	waitFor(t, tester, "kick visible", func() bool { return tester.HasText("踢出") && tester.HasText("拉黑") && !tester.HasText("批准") })
	if err := tester.Click("踢出"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tester, "allowed after kick", func() bool { return tester.HasText("test-phone · 允许连接") })
	phone.mu.Lock()
	if phone.last != "test-phone" {
		phone.mu.Unlock()
		t.Fatalf("kick targeted %q", phone.last)
	}
	phone.last = ""
	phone.mu.Unlock()

	// Blocking moves the device into the blacklist inside "安全与高级".
	if err := tester.Click("拉黑"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tester, "blacklist updated", func() bool { return tester.HasText("黑名单（1）") && tester.HasText("解除拉黑") })
	phone.mu.Lock()
	if phone.last != "test-phone" {
		phone.mu.Unlock()
		t.Fatalf("block targeted %q", phone.last)
	}
	phone.last = ""
	phone.mu.Unlock()

	// Collapsing "安全与高级" hides blocked devices again.
	if err := tester.Click("安全与高级"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tester, "blocked hidden when collapsed", func() bool {
		return tester.HasText("安全与高级") && !tester.HasText("解除拉黑") && !tester.HasText("黑名单（1）")
	})

	// Expanding "安全与高级" again allows unblocking directly back to allowed.
	if err := tester.Click("安全与高级"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tester, "blacklist re-expanded", func() bool { return tester.HasText("黑名单（1）") && tester.HasText("解除拉黑") })
	if err := tester.Click("解除拉黑"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tester, "unblocked back to allowed", func() bool {
		return tester.HasText("test-phone · 允许连接") && !tester.HasText("解除拉黑") && !tester.HasText("批准")
	})
	phone.mu.Lock()
	if phone.last != "test-phone" {
		phone.mu.Unlock()
		t.Fatalf("unblock targeted %q", phone.last)
	}
	phone.mu.Unlock()
	assertNoReactiveBugs(t, tester)
}
