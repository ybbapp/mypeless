package ui

import (
	"context"
	"encoding/json"
	"maps"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/displayctrl"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type displayEnabledCall struct {
	UUID string
	On   bool
}

type displayDimCall struct {
	UUID string
	Dim  bool
}

type displayBrightnessCall struct {
	UUID  string
	Value float32
}

type displayModeCall struct {
	UUID   string
	ModeID int32
}

type displayProfileCall struct {
	UUID string
	URL  string
}

type displayLockCall struct {
	UUID   string
	Locked bool
}

type fakeDisplayControl struct {
	mu     sync.Mutex
	snap   displayctrl.Snapshot
	events chan struct{}
	now    func() time.Time

	refreshCount     int
	enabledCalls     []displayEnabledCall
	dimCalls         []displayDimCall
	brightnessCalls  []displayBrightnessCall
	switchCalls      []displayModeCall
	confirmCalls     []string
	revertCalls      []string
	profileCalls     []displayProfileCall
	factoryCalls     []string
	lockCalls        []displayLockCall
	restoreAllCount  int
	nextOpSeq        int
}

func newFakeDisplayControl(now func() time.Time, displays ...displayctrl.Display) *fakeDisplayControl {
	if now == nil {
		now = time.Now
	}
	return &fakeDisplayControl{
		snap:   displayctrl.Snapshot{Displays: slices.Clone(displays)},
		events: make(chan struct{}, 4),
		now:    now,
	}
}

func (f *fakeDisplayControl) notifyLocked() {
	select {
	case f.events <- struct{}{}:
	default:
	}
}

func (f *fakeDisplayControl) Snapshot() displayctrl.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := displayctrl.Snapshot{}
	if f.snap.Pending != nil {
		cp := *f.snap.Pending
		out.Pending = &cp
	}
	for _, d := range f.snap.Displays {
		d.Modes = slices.Clone(d.Modes)
		d.Profiles = slices.Clone(d.Profiles)
		out.Displays = append(out.Displays, d)
	}
	return out
}

func (f *fakeDisplayControl) Watch(ctx context.Context) <-chan struct{} {
	ch := make(chan struct{}, 4)
	go func() {
		defer close(ch)
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-f.events:
				if !ok {
					return
				}
				select {
				case ch <- struct{}{}:
				default:
				}
			}
		}
	}()
	return ch
}

func (f *fakeDisplayControl) Refresh(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshCount++
	f.notifyLocked()
	return nil
}

func (f *fakeDisplayControl) SetEnabled(_ context.Context, id string, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enabledCalls = append(f.enabledCalls, displayEnabledCall{UUID: id, On: on})
	for i := range f.snap.Displays {
		if f.snap.Displays[i].UUID == id {
			f.snap.Displays[i].Active = on
			f.snap.Displays[i].Online = on
			f.snap.Displays[i].Disabled = !on
			break
		}
	}
	f.notifyLocked()
	return nil
}

func (f *fakeDisplayControl) SetDimToZero(_ context.Context, id string, dim bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dimCalls = append(f.dimCalls, displayDimCall{UUID: id, Dim: dim})
	for i := range f.snap.Displays {
		if f.snap.Displays[i].UUID == id {
			f.snap.Displays[i].Dimmed = dim
			break
		}
	}
	f.notifyLocked()
	return nil
}

func (f *fakeDisplayControl) SetBrightness(_ context.Context, id string, v float32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.brightnessCalls = append(f.brightnessCalls, displayBrightnessCall{UUID: id, Value: v})
	for i := range f.snap.Displays {
		if f.snap.Displays[i].UUID == id {
			f.snap.Displays[i].Brightness = v
			break
		}
	}
	f.notifyLocked()
	return nil
}

func (f *fakeDisplayControl) SwitchMode(_ context.Context, id string, modeID int32) (displayctrl.PendingModeSwitch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.switchCalls = append(f.switchCalls, displayModeCall{UUID: id, ModeID: modeID})
	for i := range f.snap.Displays {
		if f.snap.Displays[i].UUID != id {
			continue
		}
		orig := f.snap.Displays[i].Mode
		var target displayctrl.Mode
		for _, m := range f.snap.Displays[i].Modes {
			if m.ID == modeID {
				target = m
				break
			}
		}
		f.nextOpSeq++
		p := displayctrl.PendingModeSwitch{
			OpID:        "op-" + string(rune('0'+f.nextOpSeq)),
			DisplayUUID: id,
			Original:    orig,
			Target:      target,
			Deadline:    f.now().Add(15 * time.Second),
		}
		f.snap.Displays[i].Mode = target
		f.snap.Pending = &p
		f.notifyLocked()
		return p, nil
	}
	return displayctrl.PendingModeSwitch{}, displayctrl.ErrDisplay
}

func (f *fakeDisplayControl) ConfirmModeSwitch(opID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirmCalls = append(f.confirmCalls, opID)
	if f.snap.Pending == nil || f.snap.Pending.OpID != opID {
		return displayctrl.ErrModeSwitch
	}
	f.snap.Pending = nil
	f.notifyLocked()
	return nil
}

func (f *fakeDisplayControl) RevertModeSwitch(opID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revertCalls = append(f.revertCalls, opID)
	if f.snap.Pending == nil || f.snap.Pending.OpID != opID {
		return displayctrl.ErrModeSwitch
	}
	p := *f.snap.Pending
	for i := range f.snap.Displays {
		if f.snap.Displays[i].UUID == p.DisplayUUID {
			f.snap.Displays[i].Mode = p.Original
			break
		}
	}
	f.snap.Pending = nil
	f.notifyLocked()
	return nil
}

func (f *fakeDisplayControl) SetProfile(_ context.Context, id, raw string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.profileCalls = append(f.profileCalls, displayProfileCall{UUID: id, URL: raw})
	for i := range f.snap.Displays {
		if f.snap.Displays[i].UUID == id {
			f.snap.Displays[i].ProfileURL = raw
			break
		}
	}
	f.notifyLocked()
	return nil
}

func (f *fakeDisplayControl) RestoreFactoryProfile(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.factoryCalls = append(f.factoryCalls, id)
	for i := range f.snap.Displays {
		if f.snap.Displays[i].UUID == id {
			f.snap.Displays[i].ProfileURL = f.snap.Displays[i].FactoryURL
			break
		}
	}
	f.notifyLocked()
	return nil
}

func (f *fakeDisplayControl) SetProfileLocked(_ context.Context, id string, locked bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lockCalls = append(f.lockCalls, displayLockCall{UUID: id, Locked: locked})
	for i := range f.snap.Displays {
		if f.snap.Displays[i].UUID == id {
			f.snap.Displays[i].Locked = locked
			break
		}
	}
	f.notifyLocked()
	return nil
}

func (f *fakeDisplayControl) RestoreAll(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restoreAllCount++
	for i := range f.snap.Displays {
		f.snap.Displays[i].Active = true
		f.snap.Displays[i].Online = true
		f.snap.Displays[i].Disabled = false
		f.snap.Displays[i].Dimmed = false
	}
	if f.snap.Pending != nil {
		p := *f.snap.Pending
		for i := range f.snap.Displays {
			if f.snap.Displays[i].UUID == p.DisplayUUID {
				f.snap.Displays[i].Mode = p.Original
			}
		}
		f.snap.Pending = nil
	}
	f.notifyLocked()
	return nil
}

func sampleDisplays() []displayctrl.Display {
	modesBuiltIn := []displayctrl.Mode{
		{ID: 1, Width: 1512, Height: 982, PixelWidth: 3024, PixelHeight: 1964, HiDPI: true, Scale: 2, RefreshRate: 120},
		{ID: 2, Width: 1800, Height: 1169, PixelWidth: 3600, PixelHeight: 2338, HiDPI: true, Scale: 2, RefreshRate: 120},
	}
	modesExternal := []displayctrl.Mode{
		{ID: 10, Width: 1920, Height: 1080, PixelWidth: 3840, PixelHeight: 2160, HiDPI: true, Scale: 2, RefreshRate: 60},
		{ID: 11, Width: 2560, Height: 1440, PixelWidth: 5120, PixelHeight: 2880, HiDPI: true, Scale: 2, RefreshRate: 60},
		{ID: 12, Width: 3840, Height: 2160, PixelWidth: 3840, PixelHeight: 2160, HiDPI: false, Scale: 1, RefreshRate: 60},
	}
	const (
		factoryP3  = "file:///System/Library/ColorSync/Profiles/Display%20P3.icc"
		srgbProf   = "file:///System/Library/ColorSync/Profiles/sRGB%20Profile.icc"
		adobeProf  = "file:///Library/ColorSync/Profiles/AdobeRGB1998.icc"
	)
	return []displayctrl.Display{
		{
			UUID:             "builtin-uuid",
			Name:             "内建显示屏",
			ID:               1,
			Online:           true,
			Active:           true,
			Main:             true,
			Builtin:          true,
			Physical:         true,
			Brightness:       0.75,
			BrightnessSource: "DisplayServices",
			Mode:             modesBuiltIn[0],
			Modes:            modesBuiltIn,
			Slot:             "1",
			FactoryURL:       factoryP3,
			ProfileURL:       factoryP3,
			Profiles:         []string{factoryP3, srgbProf},
		},
		{
			UUID:             "ext-uuid",
			Name:             "N2723US",
			ID:               2,
			Online:           true,
			Active:           true,
			Physical:         true,
			Brightness:       0.60,
			BrightnessSource: "DDC/CI",
			Mode:             modesExternal[0],
			Modes:            modesExternal,
			Slot:             "1",
			FactoryURL:       factoryP3,
			ProfileURL:       srgbProf,
			Profiles:         []string{factoryP3, srgbProf, adobeProf},
		},
	}
}

func TestDisplayCtrlHiddenWhenNil(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	nav := &Navigator{}
	opts := newTestOptions(ctrl, PageDisplays, nil)
	opts.Navigator = nav
	opts.DisplayCtrl = nil

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1080, 900)
	waitFor(t, tt, "system page loaded without displays tab", func() bool {
		return tt.HasText("快捷键与输出") && tt.HasText("常规与权限")
	})
	if tt.HasText("显示器") || tt.HasText("显示器控制") || tt.HasText("恢复全部显示器") {
		t.Fatalf("DisplayCtrl == nil must render zero display controls, got texts=%v", tt.Texts())
	}
	nav.Navigate(PageDisplays)
	tt.Frame()
	if tt.HasText("显示器控制") {
		t.Fatalf("navigating to PageDisplays with nil service must not render displays page")
	}
	assertNoReactiveBugs(t, tt)
}

func TestDisplayCtrlMultiScreenToggleDimAndRestoreAll(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	fake := newFakeDisplayControl(func() time.Time { return now }, sampleDisplays()...)

	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	nav := &Navigator{}
	opts := newTestOptions(ctrl, PageHome, nil)
	opts.Navigator = nav
	opts.DisplayCtrl = fake
	opts.Now = func() time.Time { return now }

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1080, 1200)
	nav.Navigate(PageDisplays)
	waitFor(t, tt, "displays cards mounted", func() bool {
		return tt.HasText("显示器控制") && tt.HasText("内建显示屏") && tt.HasText("N2723US") && tt.HasText("原生") && tt.HasText("DDC")
	})
	if tt.HasText("恢复全部显示器") {
		t.Fatalf("Restore All button should stay hidden when all displays are normal")
	}

	// 1. Multi-display targeted disable calls SetEnabled(ext-uuid, false); disabled card remains toggleable.
	syncClick(t, tt, "切换 N2723US 开关")
	waitFor(t, tt, "external display disabled and remaining switches to dim mode", func() bool {
		return tt.HasText("已关闭") && tt.HasText("调暗息屏 · 保留桌面") && tt.HasText("恢复全部显示器")
	})
	fake.mu.Lock()
	if len(fake.enabledCalls) != 1 || fake.enabledCalls[0] != (displayEnabledCall{UUID: "ext-uuid", On: false}) {
		t.Fatalf("expected SetEnabled(ext-uuid, false), got %+v", fake.enabledCalls)
	}
	fake.mu.Unlock()

	// 2. Last remaining active physical display uses SetDimToZero instead of SetEnabled.
	syncClick(t, tt, "切换 内建显示屏 调暗息屏")
	waitFor(t, tt, "builtin display dimmed", func() bool {
		return tt.HasText("已调暗息屏")
	})
	fake.mu.Lock()
	if len(fake.dimCalls) != 1 || fake.dimCalls[0] != (displayDimCall{UUID: "builtin-uuid", Dim: true}) {
		t.Fatalf("expected SetDimToZero(builtin-uuid, true), got %+v", fake.dimCalls)
	}
	if len(fake.enabledCalls) != 1 {
		t.Fatalf("last physical display must not call SetEnabled, got %+v", fake.enabledCalls)
	}
	fake.mu.Unlock()

	// 3. Re-enable disabled external display directly from its offline card switch.
	syncClick(t, tt, "切换 N2723US 开关")
	waitFor(t, tt, "external display re-enabled", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return len(fake.enabledCalls) == 2 && fake.enabledCalls[1] == (displayEnabledCall{UUID: "ext-uuid", On: true})
	})

	// 4. Restore All button calls RestoreAll and clears dimmed state.
	syncClick(t, tt, "恢复全部显示器")
	waitFor(t, tt, "restore all completed", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.restoreAllCount == 1 && !tt.HasText("已调暗息屏") && !tt.HasText("恢复全部显示器")
	})

	assertNoReactiveBugs(t, tt)
}

func TestDisplayCtrlBrightnessProfilesLockAndFactory(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	displays := sampleDisplays()
	// Make a third display with unsupported brightness to ensure no fake 0%.
	displays = append(displays, displayctrl.Display{
		UUID:             "no-bright-uuid",
		Name:             "HDMI Monitor",
		ID:               3,
		Online:           true,
		Active:           true,
		Physical:         true,
		BrightnessSource: "",
		Mode:             displayctrl.Mode{ID: 20, Width: 1920, Height: 1080, RefreshRate: 60},
	})
	fake := newFakeDisplayControl(func() time.Time { return now }, displays...)

	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	opts := newTestOptions(ctrl, PageDisplays, nil)
	opts.DisplayCtrl = fake
	opts.Now = func() time.Time { return now }

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1080, 1500)
	waitFor(t, tt, "displays ready", func() bool {
		return tt.HasText("N2723US") && tt.HasText("HDMI Monitor") && tt.HasText("不支持亮度调节")
	})
	if tt.HasExactText("0%") {
		t.Fatalf("unsupported brightness must never fabricate 0%%")
	}

	// 1. Brightness slider interaction calls SetBrightness.
	if err := tt.Focus("N2723US 亮度"); err != nil {
		t.Fatalf("focus brightness slider: %v", err)
	}
	tt.Key(0, mygoui.KeyRight)
	waitFor(t, tt, "brightness updated", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return len(fake.brightnessCalls) >= 1 && fake.brightnessCalls[0].UUID == "ext-uuid" && math.Abs(float64(fake.brightnessCalls[0].Value-0.65)) < 0.02
	})

	// 2. Switch ICC color profile via Select dropdown.
	syncClick(t, tt, "N2723US 颜色描述文件")
	waitFor(t, tt, "profile menu open", func() bool { return tt.HasText("AdobeRGB1998") })
	syncClick(t, tt, "AdobeRGB1998")
	waitFor(t, tt, "SetProfile called", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return len(fake.profileCalls) == 1 &&
			fake.profileCalls[0].UUID == "ext-uuid" &&
			fake.profileCalls[0].URL == "file:///Library/ColorSync/Profiles/AdobeRGB1998.icc"
	})

	// 3. Toggle profile lock calls SetProfileLocked.
	syncClick(t, tt, "锁定 N2723US 颜色描述文件")
	waitFor(t, tt, "SetProfileLocked called", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return len(fake.lockCalls) == 1 && fake.lockCalls[0] == (displayLockCall{UUID: "ext-uuid", Locked: true})
	})

	// 4. Restore default profile calls RestoreFactoryProfile.
	syncClick(t, tt, "恢复 N2723US 默认颜色描述文件")
	waitFor(t, tt, "RestoreFactoryProfile called", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return len(fake.factoryCalls) == 1 && fake.factoryCalls[0] == "ext-uuid"
	})

	assertNoReactiveBugs(t, tt)
}

func TestDisplayCtrlModeSwitchConfirmRevertAndWatch(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	fake := newFakeDisplayControl(func() time.Time { return now }, sampleDisplays()...)

	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	opts := newTestOptions(ctrl, PageDisplays, nil)
	opts.DisplayCtrl = fake
	opts.Now = func() time.Time { return now }

	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1080, 1400)
	waitFor(t, tt, "displays ready", func() bool {
		return tt.HasText("1920×1080") && tt.HasText("N2723US")
	})

	// 1. Expand mode list and switch to 2560x1440 HiDPI -> shows 15s countdown banner -> click "保留".
	syncClick(t, tt, "展开 N2723US 分辨率列表")
	waitFor(t, tt, "mode drawer expanded", func() bool {
		return tt.HasText("2560×1440") && tt.HasText("3840×2160")
	})
	syncClick(t, tt, "2560×1440 HiDPI · 60Hz")
	waitFor(t, tt, "countdown confirmation banner shown", func() bool {
		return tt.HasText("已切换分辨率，15 秒后自动恢复") && tt.HasText("保留") && tt.HasText("立即恢复")
	})
	syncClick(t, tt, "保留")
	waitFor(t, tt, "ConfirmModeSwitch called and banner cleared", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return len(fake.confirmCalls) == 1 && !tt.HasText("已切换分辨率，15 秒后自动恢复")
	})

	// 2. Switch mode again -> click "立即恢复" calls RevertModeSwitch.
	syncClick(t, tt, "展开 N2723US 分辨率列表")
	waitFor(t, tt, "mode drawer re-opened", func() bool {
		return tt.HasText("3840×2160")
	})
	syncClick(t, tt, "3840×2160 · 60Hz")
	waitFor(t, tt, "second countdown banner shown", func() bool {
		return tt.HasText("立即恢复")
	})
	syncClick(t, tt, "立即恢复")
	waitFor(t, tt, "RevertModeSwitch called", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return len(fake.revertCalls) == 1 && !tt.HasText("立即恢复")
	})

	// 3. Async Watch notification refreshes UI snapshot (e.g. hot-plugged display).
	fake.mu.Lock()
	fake.snap.Displays = append(fake.snap.Displays, displayctrl.Display{
		UUID:             "studio-uuid",
		Name:             "Studio Display",
		ID:               9,
		Online:           true,
		Active:           true,
		Physical:         true,
		Brightness:       0.80,
		BrightnessSource: "DisplayServices",
		Mode:             displayctrl.Mode{ID: 30, Width: 2560, Height: 1440, PixelWidth: 5120, PixelHeight: 2880, HiDPI: true, Scale: 2, RefreshRate: 60},
	})
	fake.notifyLocked()
	fake.mu.Unlock()

	waitFor(t, tt, "async Watch refreshed UI with hotplugged display", func() bool {
		return tt.HasText("Studio Display") && tt.HasText("3 台显示器")
	})

	// 4. Tray view labels localize properly in both zh and en.
	tr := &i18n.Translator{}
	zhTray := computeTrayView(tr, domain.AppSnapshot{Settings: domain.Settings{Language: domain.LanguageChinese}})
	if zhTray.DisplaysLabel != "显示器控制…" || zhTray.RestoreDisplaysLabel != "恢复全部显示器" {
		t.Fatalf("unexpected zh tray labels: %+v", zhTray)
	}
	enTray := computeTrayView(tr, domain.AppSnapshot{Settings: domain.Settings{Language: domain.LanguageEnglish}})
	if enTray.DisplaysLabel != "Display Control…" || enTray.RestoreDisplaysLabel != "Restore All Displays" {
		t.Fatalf("unexpected en tray labels: %+v", enTray)
	}

	assertNoReactiveBugs(t, tt)
}

func TestDisplayCtrlLocalesSymmetric(t *testing.T) {
	load := func(lang string) map[string]bool {
		data, err := os.ReadFile("../i18n/locales/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var catalog map[string]string
		if err := json.Unmarshal(data, &catalog); err != nil {
			t.Fatal(err)
		}
		out := make(map[string]bool)
		for k, v := range catalog {
			if strings.HasPrefix(k, "displayCtrl.") {
				if strings.TrimSpace(v) == "" {
					t.Fatalf("%s key %q is empty", lang, k)
				}
				out[k] = true
			}
		}
		return out
	}
	zh, en := load("zh"), load("en")
	if len(zh) == 0 || !maps.Equal(zh, en) {
		t.Fatalf("displayCtrl.* locale keys mismatch: zh=%d en=%d", len(zh), len(en))
	}
}
