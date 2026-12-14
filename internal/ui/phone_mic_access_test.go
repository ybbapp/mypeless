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
	return phone.update(id, phonemic.Pending, false)
}

func TestPhoneDeviceActions(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.devices = nil
	phone := &accessPhone{fakePhoneMicService: newFakePhoneMicService(domain.PhoneMicState{}), device: phonemic.Device{DeviceID: "test-phone", Status: phonemic.Pending}}
	opts := newTestOptions(ctrl, PageHome, nil)
	opts.PhoneMic = phone
	tester := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1040, 880)
	for _, step := range []struct{ button, next string }{{"批准", "踢出"}, {"踢出", "test-phone · 已批准"}, {"拉黑", "解除拉黑"}, {"解除拉黑", "批准"}} {
		waitFor(t, tester, step.button, func() bool { return tester.HasText(step.button) })
		if err := tester.Click(step.button); err != nil {
			t.Fatal(err)
		}
		waitFor(t, tester, step.next, func() bool { return tester.HasText(step.next) })
		phone.mu.Lock()
		id := phone.last
		phone.last = ""
		phone.mu.Unlock()
		if id != "test-phone" {
			t.Fatalf("%s targeted %q", step.button, id)
		}
	}
	assertNoReactiveBugs(t, tester)
}
