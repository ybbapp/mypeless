package ui

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/mobiledeploy"
)

type fakeMobileDeploy struct {
	mobiledeploy.Service
	mu                sync.Mutex
	state             mobiledeploy.Snapshot
	events            chan struct{}
	runs              [][]string
	loginReqs         []mobiledeploy.HeadlessLoginRequest
	loginFn           func(context.Context, mobiledeploy.HeadlessLoginRequest) error
	twoFASubmissions  []mobiledeploy.TwoFactorSubmission
	twoFAFn           func(context.Context, mobiledeploy.TwoFactorSubmission) error
	cancelLoginCalls  int
	cancelLoginFn     func() error
	logoutCalls       int
	anisetteURLs      []string
	saveCredsCalls    []struct {
		enabled  bool
		password string
	}
	ensureHelperCalls int
}

func (f *fakeMobileDeploy) emit() {
	select {
	case f.events <- struct{}{}:
	default:
	}
}
func (f *fakeMobileDeploy) Watch(context.Context) <-chan struct{} { return f.events }
func (f *fakeMobileDeploy) Snapshot() mobiledeploy.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	snap := f.state
	snap.Devices = slices.Clone(snap.Devices)
	if snap.Headless.Account != nil {
		acc := *snap.Headless.Account
		snap.Headless.Account = &acc
	}
	if snap.Headless.Pending2FA != nil {
		ch := *snap.Headless.Pending2FA
		ch.Numbers = slices.Clone(ch.Numbers)
		snap.Headless.Pending2FA = &ch
	}
	return snap
}
func (f *fakeMobileDeploy) SetManaged(platform, id string, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, d := range f.state.Devices {
		if d.Platform == platform && d.ID == id {
			f.state.Devices[i].Managed = on
			return nil
		}
	}
	return mobiledeploy.ErrDenied
}
func (f *fakeMobileDeploy) SetSchedule(cfg mobiledeploy.ScheduleConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state.Schedule = cfg
	return nil
}
func (f *fakeMobileDeploy) RunNow(_ context.Context, ids []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs = append(f.runs, ids)
	f.state.Busy = true
	return nil
}
func (f *fakeMobileDeploy) EnsureHelper(context.Context) error {
	f.mu.Lock()
	f.ensureHelperCalls++
	f.state.Headless.Helper = mobiledeploy.HelperStatus{State: "ready", Version: "0.1.0", Progress: 100}
	f.mu.Unlock()
	f.emit()
	return nil
}
func (f *fakeMobileDeploy) StartHeadlessLogin(ctx context.Context, req mobiledeploy.HeadlessLoginRequest) error {
	f.mu.Lock()
	f.loginReqs = append(f.loginReqs, req)
	fn := f.loginFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	f.mu.Lock()
	f.state.Headless.Account = &mobiledeploy.HeadlessAccountInfo{
		Email:    req.Email,
		TeamID:   "FREE123456",
		TeamName: "Personal Team",
	}
	f.state.Headless.SaveCredentials = req.SaveCredentials
	if req.AnisetteURL != "" {
		f.state.Headless.AnisetteURL = req.AnisetteURL
	}
	f.mu.Unlock()
	f.emit()
	return nil
}
func (f *fakeMobileDeploy) SubmitHeadless2FA(ctx context.Context, sub mobiledeploy.TwoFactorSubmission) error {
	f.mu.Lock()
	f.twoFASubmissions = append(f.twoFASubmissions, sub)
	fn := f.twoFAFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, sub)
	}
	return nil
}
func (f *fakeMobileDeploy) CancelHeadlessLogin() error {
	f.mu.Lock()
	f.cancelLoginCalls++
	fn := f.cancelLoginFn
	f.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return nil
}
func (f *fakeMobileDeploy) LogoutHeadless(context.Context) error {
	f.mu.Lock()
	f.logoutCalls++
	f.state.Headless.Account = nil
	f.state.Headless.SaveCredentials = false
	for i := range f.state.Devices {
		if f.state.Devices[i].Binding != nil && f.state.Devices[i].Binding.EffectiveMode() == mobiledeploy.IOSModeHeadless {
			f.state.Devices[i].Binding = nil
			f.state.Devices[i].Managed = false
		}
	}
	f.mu.Unlock()
	f.emit()
	return nil
}
func (f *fakeMobileDeploy) SetAnisetteURL(url string) error {
	f.mu.Lock()
	f.anisetteURLs = append(f.anisetteURLs, url)
	f.state.Headless.AnisetteURL = url
	f.mu.Unlock()
	f.emit()
	return nil
}
func (f *fakeMobileDeploy) SetSaveHeadlessCredentials(_ context.Context, enabled bool, password string) error {
	f.mu.Lock()
	f.saveCredsCalls = append(f.saveCredsCalls, struct {
		enabled  bool
		password string
	}{enabled: enabled, password: password})
	f.state.Headless.SaveCredentials = enabled
	f.mu.Unlock()
	f.emit()
	return nil
}
func TestMobileDeployPanel(t *testing.T) {
	view := func(svc mobiledeploy.Service) *mygoui.Tester {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		var copied []string
		opts := newTestOptions(ctrl, PagePhonePairing, &copied)
		opts.PhoneMic = nil
		opts.MobileDeploy = svc
		return mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 920, 1450)
	}
	empty := view(nil)
	empty.Frame()
	if empty.HasText("手机自动更新") {
		t.Fatal("panel without service")
	}
	f := &fakeMobileDeploy{events: make(chan struct{}, 1), state: mobiledeploy.Snapshot{
		Schedule: mobiledeploy.ScheduleConfig{Start: "20:00", End: "10:00", Zone: "Asia/Singapore"},
		Devices:  []mobiledeploy.Device{{Platform: mobiledeploy.Android, Name: "Pixel", ID: "serial1234", Online: true}, {Platform: mobiledeploy.IOS, Name: "iPhone", ID: "phone5678", Online: true}},
	}}
	tt := view(f)
	waitFor(t, tt, "collapsed panel", func() bool { return tt.HasText("手机自动更新") && !tt.HasText("Pixel") })
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	click("展开更新")
	waitFor(t, tt, "devices", func() bool { return tt.HasText("Pixel") && tt.HasText("iPhone") })
	click("托管 1234")
	waitFor(t, tt, "managed", func() bool { return f.Snapshot().Devices[0].Managed && !tt.HasText("处理中…") })
	click("自动定时更新")
	waitFor(t, tt, "schedule", func() bool { return f.Snapshot().Schedule.Enabled && tt.HasText("保存时间") })
	click("立即检查并安装/续签")
	waitFor(t, tt, "run", func() bool { return f.Snapshot().Busy && tt.HasText("处理中…") })
	_ = tt.Click("立即检查并安装/续签")
	f.mu.Lock()
	f.state.Devices[0].Status = "verified"
	f.state.Busy = false
	f.mu.Unlock()
	f.events <- struct{}{}
	waitFor(t, tt, "watch", func() bool { return tt.HasText("已安装") && !tt.HasText("处理中…") })
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.runs) != 1 || !slices.Equal(f.runs[0], []string{"android:serial1234"}) {
		t.Fatalf("runs: %v", f.runs)
	}
}
func TestMobileDeployLocales(t *testing.T) {
	keys := func(lang string) map[string]bool {
		data, err := os.ReadFile("../i18n/locales/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var catalog map[string]string
		if err := json.Unmarshal(data, &catalog); err != nil {
			t.Fatal(err)
		}
		result := map[string]bool{}
		for k, v := range catalog {
			if strings.HasPrefix(k, "mobileDeploy.") {
				if v == "" {
					t.Fatal(k)
				}
				result[k] = true
			}
		}
		return result
	}
	zh, en := keys("zh"), keys("en")
	if len(zh) == 0 || !maps.Equal(zh, en) {
		t.Fatalf("mobile deploy keys differ: %v / %v", zh, en)
	}
}

func newMobileDeployTestView(svc mobiledeploy.Service, openURL func(string)) *mygoui.Tester {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	var copied []string
	opts := newTestOptions(ctrl, PagePhonePairing, &copied)
	opts.PhoneMic = nil
	opts.MobileDeploy = svc
	opts.OpenExternalURL = openURL
	return mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 920, 1600)
}

func expandMobileDeploy(t *testing.T, tt *mygoui.Tester) {
	t.Helper()
	waitFor(t, tt, "panel ready", func() bool { return tt.HasText("手机自动更新") })
	if err := tt.Click("展开更新"); err != nil {
		t.Fatalf("expand mobile deploy: %v", err)
	}
	waitFor(t, tt, "headless section", func() bool { return tt.HasText("免 Xcode 签名") })
}

func TestMobileDeployHeadlessRiskGateAndLogin(t *testing.T) {
	f := &fakeMobileDeploy{
		events: make(chan struct{}, 8),
		state: mobiledeploy.Snapshot{
			Schedule: mobiledeploy.ScheduleConfig{Start: "20:00", End: "10:00", Zone: "Asia/Singapore"},
		},
	}
	tt := newMobileDeployTestView(f, nil)
	expandMobileDeploy(t, tt)

	if err := tt.Focus("副 Apple ID 邮箱"); err != nil {
		t.Fatal(err)
	}
	tt.Type("alt@example.com")
	if err := tt.Focus("密码"); err != nil {
		t.Fatal(err)
	}
	tt.Type("alt-secret-123")
	tt.Frame()

	// Without checking the alt-ID risk confirmation, Sign In must be disabled and must not fire.
	info, ok := tt.AccessNamed("登录副 Apple ID")
	if !ok {
		t.Fatal("missing sign in button")
	}
	if !info.Disabled {
		t.Fatal("expected sign in button to be disabled before risk confirmation is checked")
	}
	_ = tt.Click("登录副 Apple ID")
	tt.Frame()
	f.mu.Lock()
	if len(f.loginReqs) != 0 {
		t.Fatalf("expected zero login requests before risk confirmation, got %d", len(f.loginReqs))
	}
	f.mu.Unlock()

	// Check risk confirmation box; sign in becomes enabled and triggers StartHeadlessLogin.
	if err := tt.Click("我已了解风险，将使用专用副 Apple ID（勿用主账号）"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "sign in enabled", func() bool {
		btn, found := tt.AccessNamed("登录副 Apple ID")
		return found && !btn.Disabled
	})
	if err := tt.Click("登录副 Apple ID"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "signed in account", func() bool {
		return tt.HasText("已登录") && tt.HasText("alt@example.com")
	})

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.loginReqs) != 1 {
		t.Fatalf("expected 1 login request, got %d", len(f.loginReqs))
	}
	req := f.loginReqs[0]
	if !req.AcknowledgedAltIDRisk || req.Email != "alt@example.com" || req.Password != "alt-secret-123" || req.SaveCredentials {
		t.Fatalf("unexpected login request: %+v", req)
	}
}

func TestMobileDeployHeadless2FAFlowAndCancel(t *testing.T) {
	subCh := make(chan mobiledeploy.TwoFactorSubmission, 4)
	f := &fakeMobileDeploy{
		events: make(chan struct{}, 16),
		state: mobiledeploy.Snapshot{
			Schedule: mobiledeploy.ScheduleConfig{Start: "20:00", End: "10:00", Zone: "Asia/Singapore"},
		},
	}
	f.loginFn = func(ctx context.Context, req mobiledeploy.HeadlessLoginRequest) error {
		f.mu.Lock()
		f.state.Busy = true
		f.state.Headless.Pending2FA = &mobiledeploy.TwoFactorChallenge{
			Method: "trusted_device",
			Numbers: []mobiledeploy.TwoFactorTrustedNumber{
				{ID: 7, NumberWithDialCode: "+86 ••••••••1234", LastTwoDigits: "34", PushMode: "sms"},
			},
		}
		f.mu.Unlock()
		f.emit()

		for {
			select {
			case <-ctx.Done():
				return context.Canceled
			case sub := <-subCh:
				switch sub.Action {
				case "send_sms":
					sel := sub.NumberID
					f.mu.Lock()
					f.state.Headless.Pending2FA = &mobiledeploy.TwoFactorChallenge{
						Method:           "sms",
						SelectedNumberID: &sel,
						Numbers: []mobiledeploy.TwoFactorTrustedNumber{
							{ID: 7, NumberWithDialCode: "+86 ••••••••1234", LastTwoDigits: "34", PushMode: "sms"},
						},
					}
					f.mu.Unlock()
					f.emit()
				case "submit_code":
					f.mu.Lock()
					f.state.Busy = false
					f.state.Headless.Pending2FA = nil
					f.state.Headless.Account = &mobiledeploy.HeadlessAccountInfo{
						Email:    req.Email,
						TeamID:   "FREE123456",
						TeamName: "Personal Team",
					}
					f.mu.Unlock()
					f.emit()
					return nil
				case "abort":
					f.mu.Lock()
					f.state.Busy = false
					f.state.Headless.Pending2FA = nil
					f.mu.Unlock()
					f.emit()
					return context.Canceled
				}
			}
		}
	}
	f.twoFAFn = func(_ context.Context, sub mobiledeploy.TwoFactorSubmission) error {
		subCh <- sub
		return nil
	}

	tt := newMobileDeployTestView(f, nil)
	expandMobileDeploy(t, tt)

	if err := tt.Click("我已了解风险，将使用专用副 Apple ID（勿用主账号）"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Focus("副 Apple ID 邮箱"); err != nil {
		t.Fatal(err)
	}
	tt.Type("alt2fa@example.com")
	if err := tt.Focus("密码"); err != nil {
		t.Fatal(err)
	}
	tt.Type("pass-2fa")
	if err := tt.Click("登录副 Apple ID"); err != nil {
		t.Fatal(err)
	}

	// Wait for trusted-device 2FA challenge, then switch to SMS and submit 6-digit code.
	waitFor(t, tt, "2fa challenge visible", func() bool {
		return tt.HasText("双重认证") && tt.HasText("短信验证 +86 ••••••••1234")
	})
	if err := tt.Click("短信验证 +86 ••••••••1234"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "sms mode shown", func() bool {
		return tt.HasText("请输入手机短信收到的 6 位验证码") && tt.HasText("发送到受信任设备")
	})
	if err := tt.Focus("双重认证验证码"); err != nil {
		t.Fatal(err)
	}
	tt.Type("654321")
	waitFor(t, tt, "verify enabled", func() bool {
		btn, found := tt.AccessNamed("验证")
		return found && !btn.Disabled
	})
	if err := tt.Click("验证"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "2fa login complete", func() bool {
		return tt.HasText("已登录") && tt.HasText("alt2fa@example.com") && !tt.HasText("双重认证")
	})

	// Sign out and verify 2FA cancellation flow.
	if err := tt.Click("退出登录"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "signed out again", func() bool { return !tt.HasText("已登录") && tt.HasText("登录副 Apple ID") })
	if err := tt.Focus("密码"); err != nil {
		t.Fatal(err)
	}
	tt.Type("pass-cancel")
	if err := tt.Click("登录副 Apple ID"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "second 2fa challenge", func() bool { return tt.HasText("取消登录") })
	if err := tt.Click("取消登录"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "2fa cancelled", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.cancelLoginCalls == 1 && !tt.HasText("双重认证")
	})

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.twoFASubmissions) != 3 {
		t.Fatalf("expected 3 2FA submissions (send_sms, submit_code, abort), got %+v", f.twoFASubmissions)
	}
	if f.twoFASubmissions[0].Action != "send_sms" || f.twoFASubmissions[0].NumberID != 7 {
		t.Fatalf("unexpected first 2FA action: %+v", f.twoFASubmissions[0])
	}
	if f.twoFASubmissions[1].Action != "submit_code" || f.twoFASubmissions[1].Code != "654321" {
		t.Fatalf("unexpected second 2FA action: %+v", f.twoFASubmissions[1])
	}
	if f.twoFASubmissions[2].Action != "abort" {
		t.Fatalf("unexpected third 2FA action: %+v", f.twoFASubmissions[2])
	}
}

func TestMobileDeployHeadlessSaveCredentialsAndAnisette(t *testing.T) {
	f := &fakeMobileDeploy{
		events: make(chan struct{}, 8),
		state: mobiledeploy.Snapshot{
			Schedule: mobiledeploy.ScheduleConfig{Start: "20:00", End: "10:00", Zone: "Asia/Singapore"},
		},
	}
	tt := newMobileDeployTestView(f, nil)
	expandMobileDeploy(t, tt)

	// Advanced Anisette URL input must be collapsed by default.
	if _, visible := tt.AccessNamed("自定义签名服务地址"); visible {
		t.Fatal("expected custom Anisette URL input to be collapsed initially")
	}
	if err := tt.Click("高级设置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "advanced expanded", func() bool { return tt.HasText("保存地址") })
	if err := tt.Focus("自定义签名服务地址"); err != nil {
		t.Fatal(err)
	}
	tt.Type("https://ani.selfhosted.example")
	if err := tt.Click("保存地址"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "anisette saved", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.anisetteURLs) == 1 && f.anisetteURLs[0] == "https://ani.selfhosted.example"
	})

	// Enable save-credentials toggle before login and sign in.
	if err := tt.Click("我已了解风险，将使用专用副 Apple ID（勿用主账号）"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("保存副账号凭据到钥匙串，支持 7 天自动续签"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Focus("副 Apple ID 邮箱"); err != nil {
		t.Fatal(err)
	}
	tt.Type("auto@example.com")
	if err := tt.Focus("密码"); err != nil {
		t.Fatal(err)
	}
	tt.Type("auto-pass")
	if err := tt.Click("登录副 Apple ID"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "signed in with saved creds", func() bool {
		return tt.HasText("已登录") && tt.HasText("auto@example.com")
	})

	f.mu.Lock()
	if len(f.loginReqs) != 1 || !f.loginReqs[0].SaveCredentials || f.loginReqs[0].AnisetteURL != "https://ani.selfhosted.example" {
		f.mu.Unlock()
		t.Fatalf("unexpected login request: %+v", f.loginReqs)
	}
	f.mu.Unlock()

	// Toggle off save-credentials while signed in -> removes saved password immediately.
	if err := tt.Click("保存副账号凭据到钥匙串，支持 7 天自动续签"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "save credentials disabled", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.saveCredsCalls) == 1 && !f.saveCredsCalls[0].enabled
	})

	// Toggle back on then cancel -> closes password prompt and resets switch back off.
	if err := tt.Click("保存副账号凭据到钥匙串，支持 7 天自动续签"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "save password prompt for cancel", func() bool { return tt.HasText("确认保存") })
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "save password prompt cancelled", func() bool { return !tt.HasText("确认保存") })

	// Toggle back on again -> prompts for password confirmation before saving to Keychain.
	if err := tt.Click("保存副账号凭据到钥匙串，支持 7 天自动续签"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "save password prompt", func() bool { return tt.HasText("确认保存") })
	if err := tt.Focus("输入副账号密码以保存到系统钥匙串"); err != nil {
		t.Fatal(err)
	}
	tt.Type("renew-pass")
	if err := tt.Click("确认保存"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "save credentials re-enabled", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.saveCredsCalls) == 2 && f.saveCredsCalls[1].enabled && f.saveCredsCalls[1].password == "renew-pass"
	})
}

func TestMobileDeployHelperProgressErrorAndUSBMux(t *testing.T) {
	var opened []string
	f := &fakeMobileDeploy{
		events: make(chan struct{}, 8),
		state: mobiledeploy.Snapshot{
			Schedule: mobiledeploy.ScheduleConfig{Start: "20:00", End: "10:00", Zone: "Asia/Singapore"},
			Headless: mobiledeploy.HeadlessState{
				Helper: mobiledeploy.HelperStatus{State: "downloading", Progress: 45},
				USBMux: mobiledeploy.USBMuxStatus{Checked: true, Available: false, Endpoint: "127.0.0.1:27015"},
			},
		},
	}
	tt := newMobileDeployTestView(f, func(rawURL string) { opened = append(opened, rawURL) })
	expandMobileDeploy(t, tt)

	waitFor(t, tt, "helper downloading and usbmux guide", func() bool {
		return tt.HasText("正在下载签名组件（45%）") && tt.HasText("需先安装《Apple 设备》")
	})

	if err := tt.Click("安装《Apple 设备》"); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 1 || opened[0] != appleDevicesStoreURL {
		t.Fatalf("expected Apple Devices store URL %q, got %v", appleDevicesStoreURL, opened)
	}

	// Switch helper to verifying state.
	f.mu.Lock()
	f.state.Headless.Helper = mobiledeploy.HelperStatus{State: "verifying"}
	f.mu.Unlock()
	f.emit()
	waitFor(t, tt, "helper verifying", func() bool { return tt.HasText("正在校验签名组件…") })

	// Switch helper to error state and trigger retry.
	f.mu.Lock()
	f.state.Headless.Helper = mobiledeploy.HelperStatus{State: "error", ErrorKey: mobiledeploy.ErrArtifact.Error()}
	f.mu.Unlock()
	f.emit()
	waitFor(t, tt, "helper error and retry", func() bool {
		return tt.HasText("请检查网络并重新下载安装包") && tt.HasText("重试下载")
	})
	if err := tt.Click("重试下载"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "helper ready after retry", func() bool {
		f.mu.Lock()
		calls := f.ensureHelperCalls
		f.mu.Unlock()
		return calls == 1 && tt.HasText("签名组件已就绪 · v0.1.0")
	})
}

func TestMobileDeployLogoutAndDualModeCoexistence(t *testing.T) {
	proBinding := &mobiledeploy.IOSBinding{
		TeamID:       "PRO1234567",
		CertSHA1:     "0123456789ABCDEF0123456789ABCDEF01234567",
		Prefix:       "PRO1234567",
		BaseBundleID: "com.ybbapp.mypeless.pro1234567.remote",
		Storage:      "group",
		Mode:         mobiledeploy.IOSModeXcode,
	}
	headlessBinding := &mobiledeploy.IOSBinding{
		TeamID:       "FREE123456",
		Prefix:       "FREE123456",
		BaseBundleID: "com.ybbapp.mypeless.free123456.remote",
		Storage:      "keychain",
		Mode:         mobiledeploy.IOSModeHeadless,
		AccountID:    "alt@example.com",
	}
	f := &fakeMobileDeploy{
		events: make(chan struct{}, 8),
		state: mobiledeploy.Snapshot{
			Schedule: mobiledeploy.ScheduleConfig{Start: "20:00", End: "10:00", Zone: "Asia/Singapore"},
			Devices: []mobiledeploy.Device{
				{Platform: mobiledeploy.IOS, ID: "pro-device-1111", Name: "Work iPhone", Online: true, Managed: true, Binding: proBinding},
				{Platform: mobiledeploy.IOS, ID: "free-device-2222", Name: "Personal iPhone", Online: true, Managed: true, Binding: headlessBinding},
			},
			Headless: mobiledeploy.HeadlessState{
				Account: &mobiledeploy.HeadlessAccountInfo{
					Email:    "alt@example.com",
					TeamID:   "FREE123456",
					TeamName: "Personal Team",
				},
			},
		},
	}
	tt := newMobileDeployTestView(f, nil)
	expandMobileDeploy(t, tt)

	// Both Xcode Pro and No-Xcode mode badges must coexist alongside the signed-in account.
	waitFor(t, tt, "dual mode badges", func() bool {
		return tt.HasText("Work iPhone") &&
			tt.HasText("Personal iPhone") &&
			tt.HasText("Xcode Pro") &&
			tt.HasText("免 Xcode") &&
			tt.HasText("alt@example.com")
	})

	// Sign out clears the headless account and returns to the sign-in form while keeping Xcode Pro intact.
	if err := tt.Click("退出登录"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "logged out", func() bool {
		f.mu.Lock()
		calls := f.logoutCalls
		f.mu.Unlock()
		return calls == 1 && !tt.HasText("已登录") && tt.HasText("登录副 Apple ID") && tt.HasText("Xcode Pro")
	})
}
