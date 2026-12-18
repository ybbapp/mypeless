package ui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/stt"
)

type fakeOMLXCall struct {
	baseURL string
	credKey string
	arg     string
}

type fakeOMLXService struct {
	mu                 sync.Mutex
	status             stt.OMLXStatus
	managedCfg         stt.OMLXManagedConfig
	importBaseURL      string
	importAPIKey       string
	importErr          error
	startErr           error
	installCalls       int
	startManagedCalls  int
	stopManagedCalls   int
	restartCalls       int
	saveManagedCalls   []stt.OMLXManagedConfig
	regenerateKeyCalls int
	importCalls        int
	detectBaseURLs     []string
	downloadCalls      []fakeOMLXCall
	cancelCalls        []fakeOMLXCall
	retryCalls         []fakeOMLXCall
	deleteCalls        []fakeOMLXCall
	unloadCalls        []fakeOMLXCall
	afterInstall       *stt.OMLXStatus
	installGate        chan struct{}
	onDetect           func(baseURL, credKey string) stt.OMLXStatus
	events             chan stt.OMLXLifecycleEvent
	cancelRecoveryCnt  int
}

func (f *fakeOMLXService) SubscribeStatus(ctx context.Context) <-chan stt.OMLXLifecycleEvent {
	f.mu.Lock()
	if f.events == nil {
		f.events = make(chan stt.OMLXLifecycleEvent, 8)
	}
	ch := f.events
	f.mu.Unlock()
	out := make(chan stt.OMLXLifecycleEvent, 8)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-ch:
				if !ok {
					return
				}
				select {
				case out <- ev:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out
}

func (f *fakeOMLXService) CancelAutoRecovery() {
	f.mu.Lock()
	f.cancelRecoveryCnt++
	f.mu.Unlock()
}

func (f *fakeOMLXService) Detect(_ context.Context, baseURL, credKey string) stt.OMLXStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.detectBaseURLs = append(f.detectBaseURLs, baseURL)
	if f.onDetect != nil {
		return f.onDetect(baseURL, credKey)
	}
	return f.status
}

func (f *fakeOMLXService) ManagedConfig() stt.OMLXManagedConfig {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.managedCfg.Port == 0 && f.managedCfg.APIKey == "" && f.managedCfg.ModelDir == "" {
		return f.status.ManagedConfig
	}
	return f.managedCfg
}

func (f *fakeOMLXService) SaveManagedConfig(cfg stt.OMLXManagedConfig) (stt.OMLXManagedConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saveManagedCalls = append(f.saveManagedCalls, cfg)
	f.managedCfg = cfg
	f.status.ManagedConfig = cfg
	if cfg.Port > 0 {
		f.status.ManagedBaseURL = omlxManagedURLForPort(cfg.Port)
	}
	return cfg, nil
}

func (f *fakeOMLXService) RegenerateManagedAPIKey() (stt.OMLXManagedConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.regenerateKeyCalls++
	f.managedCfg.APIKey = "new-regenerated-key-9999"
	f.status.ManagedConfig.APIKey = f.managedCfg.APIKey
	return f.managedCfg, nil
}

func (f *fakeOMLXService) StartManagedServer(_ context.Context) (stt.OMLXManagedConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startManagedCalls++
	if f.startErr != nil {
		return stt.OMLXManagedConfig{}, f.startErr
	}
	f.status.ManagedRunning = true
	f.status.Running = true
	if f.status.ManagedPID == 0 {
		f.status.ManagedPID = 43210
	}
	if f.managedCfg.Port == 0 {
		f.managedCfg.Port = 18765
	}
	if f.status.ManagedBaseURL == "" {
		f.status.ManagedBaseURL = omlxManagedURLForPort(f.managedCfg.Port)
	}
	f.status.ManagedConfig = f.managedCfg
	return f.managedCfg, nil
}

func (f *fakeOMLXService) StopManagedServer(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopManagedCalls++
	f.status.ManagedRunning = false
	f.status.Running = false
	f.status.ManagedPID = 0
	return nil
}

func (f *fakeOMLXService) RestartManagedServer(_ context.Context) (stt.OMLXManagedConfig, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restartCalls++
	f.status.ManagedRunning = true
	f.status.Running = true
	f.status.ManagedPID = 54321
	if f.managedCfg.Port > 0 {
		f.status.ManagedBaseURL = omlxManagedURLForPort(f.managedCfg.Port)
	}
	f.status.ManagedConfig = f.managedCfg
	return f.managedCfg, nil
}

func (f *fakeOMLXService) InstallSystemOMLX(_ context.Context, onProgress func(stt.OMLXProgress)) error {
	f.mu.Lock()
	f.installCalls++
	next := f.afterInstall
	gate := f.installGate
	f.mu.Unlock()
	if onProgress != nil {
		onProgress(stt.OMLXProgress{Stage: "download", Detail: "正在下载 oMLX.dmg (50%)", Percent: 50})
	}
	if gate != nil {
		<-gate
	}
	if next != nil {
		f.mu.Lock()
		f.status = *next
		f.managedCfg = next.ManagedConfig
		f.mu.Unlock()
	}
	return nil
}

func (f *fakeOMLXService) ImportSystemOMLX(_ context.Context) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.importCalls++
	if f.importErr != nil {
		return "", "", f.importErr
	}
	return f.importBaseURL, f.importAPIKey, nil
}

func (f *fakeOMLXService) DownloadModel(_ context.Context, baseURL, credKey, repoID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.downloadCalls = append(f.downloadCalls, fakeOMLXCall{baseURL: baseURL, credKey: credKey, arg: repoID})
	return nil
}

func (f *fakeOMLXService) CancelDownload(_ context.Context, baseURL, credKey, taskID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelCalls = append(f.cancelCalls, fakeOMLXCall{baseURL: baseURL, credKey: credKey, arg: taskID})
	return nil
}

func (f *fakeOMLXService) RetryDownload(_ context.Context, baseURL, credKey, taskID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retryCalls = append(f.retryCalls, fakeOMLXCall{baseURL: baseURL, credKey: credKey, arg: taskID})
	return nil
}

func (f *fakeOMLXService) DeleteModel(_ context.Context, baseURL, credKey, modelName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleteCalls = append(f.deleteCalls, fakeOMLXCall{baseURL: baseURL, credKey: credKey, arg: modelName})
	return nil
}

func (f *fakeOMLXService) UnloadModel(_ context.Context, baseURL, credKey, modelID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unloadCalls = append(f.unloadCalls, fakeOMLXCall{baseURL: baseURL, credKey: credKey, arg: modelID})
	return nil
}

func replaceInputText(t *testing.T, tt *mygoui.Tester, label, value string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("focus input %q: %v", label, err)
	}
	tt.KeyPress(mygoui.Super, mygoui.KeyA)
	tt.KeyPress(0, mygoui.KeyBackspace)
	tt.Type(value)
}

func TestSettingsOMLXAutoStartsManagedServerAndKeepsDefaultViewMinimal(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTOMLX,
		OMLXMode: "managed",
		Model:    "Qwen3-ASR-1.7B-4bit",
	}

	mc := stt.OMLXManagedConfig{
		Port:               18765,
		APIKey:             "initial-secret-5678",
		ModelDir:           "/Users/tester/.omlx/models",
		IdleTimeoutSeconds: 60,
		AutoStart:          true,
	}
	omlx := &fakeOMLXService{
		managedCfg: mc,
		status: stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         true,
			InstallPath:       "/Applications/oMLX.app",
			CLIPath:           "/Applications/oMLX.app/Contents/MacOS/omlx-cli",
			ManagedRunning:    false,
			ManagedBaseURL:    "http://127.0.0.1:18765/v1",
			ManagedConfig:     mc,
			ManagedLogPath:    "/Users/tester/Library/Application Support/Mypeless/omlx/logs/mypeless-managed.log",
			STTModels: []stt.OMLXModelInfo{
				{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt", Loaded: true, SizeBytes: 1610612736},
				{ID: "SenseVoiceSmall", ModelType: "audio_stt", Loaded: false, SizeBytes: 912261120},
			},
			AllModels: []stt.OMLXModelInfo{
				{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt", Loaded: true, SizeBytes: 1610612736},
				{ID: "SenseVoiceSmall", ModelType: "audio_stt", Loaded: false, SizeBytes: 912261120},
			},
		},
	}

	var clip []string
	var clipMu sync.Mutex
	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.OMLX = omlx
	opts.ClipboardWriter = func(s string) {
		clipMu.Lock()
		clip = append(clip, s)
		clipMu.Unlock()
	}
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1020, 2200)

	// 1. Status query (Detect) is strictly read-only and must NOT auto-start as a side effect.
	waitFor(t, tt, "stopped status shown without side-effect auto-start", func() bool {
		omlx.mu.Lock()
		started := omlx.startManagedCalls
		omlx.mu.Unlock()
		return started == 0 && tt.HasText("● 已停止") && tt.HasText("▸ 高级设置")
	})
	for _, hidden := range []string{"HF 镜像源", "HTTP 代理", "重启", "停止", "复制 AI 安装指令"} {
		if tt.HasExactText(hidden) {
			t.Fatalf("expected %q to be hidden when Advanced Settings is collapsed; texts: %q", hidden, tt.Texts())
		}
	}

	// 2. Expand Advanced Settings and explicitly start the managed server.
	if err := tt.Click("高级设置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "start button visible in advanced settings", func() bool {
		return tt.HasText("▾ 收起高级设置") && tt.HasText("启动")
	})
	if err := tt.Click("启动"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "managed server started explicitly", func() bool {
		omlx.mu.Lock()
		started := omlx.startManagedCalls == 1
		omlx.mu.Unlock()
		return started && tt.HasText("● 本地 AI 就绪 :18765") && tt.HasText("✓ 使用中") &&
			tt.HasText("本地 AI 引擎 · oMLX") &&
			tt.HasText("● 运行中 :18765") &&
			tt.HasText("卸载显存") &&
			tt.HasText("删除") &&
			tt.HasText("PID 43210") &&
			tt.HasText("••••••••5678") &&
			tt.HasText("HF 镜像源") &&
			tt.HasText("HTTP 代理") &&
			tt.HasText("重启") &&
			tt.HasText("停止") &&
			tt.HasText("启动 Agent 排障") &&
			tt.HasText("复制 AI 安装指令")
	})

	// 4. Copy AI Install Instructions inside Advanced Settings.
	if err := tt.Click("复制 AI 安装指令"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "copied AI install instructions", func() bool {
		clipMu.Lock()
		defer clipMu.Unlock()
		return len(clip) > 0 && strings.Contains(clip[len(clip)-1], "jundot/omlx")
	})

	// 5. Show, copy, and reset managed API key (restarts running server).
	if err := tt.Click("Toggle Managed API Key"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "plaintext managed key visible", func() bool {
		return tt.HasText("initial-secret-5678")
	})
	if err := tt.Click("Copy Managed Key"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "copied managed key", func() bool {
		clipMu.Lock()
		defer clipMu.Unlock()
		return len(clip) > 0 && clip[len(clip)-1] == "initial-secret-5678"
	})
	if err := tt.Click("Reset Managed Key"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "regenerated managed key and restarted", func() bool {
		omlx.mu.Lock()
		ok := omlx.regenerateKeyCalls == 1 && omlx.restartCalls == 1
		omlx.mu.Unlock()
		return ok && tt.HasText("new-regenerated-key-9999")
	})

	// 6. Edit managed config and save while running -> saves & restarts.
	replaceInputText(t, tt, "端口", "19001")
	replaceInputText(t, tt, "HF 镜像源", "https://hf-mirror.com")
	replaceInputText(t, tt, "HTTP 代理", "http://127.0.0.1:7890")
	replaceInputText(t, tt, "空闲卸载（秒）", "120")
	if err := tt.Click("保存并重启"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "managed config saved and restarted", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		if len(omlx.saveManagedCalls) != 1 || omlx.restartCalls != 2 {
			return false
		}
		got := omlx.saveManagedCalls[0]
		return got.Port == 19001 &&
			got.HFEndpoint == "https://hf-mirror.com" &&
			got.HTTPProxy == "http://127.0.0.1:7890" &&
			got.IdleTimeoutSeconds == 120 &&
			got.APIKey == "new-regenerated-key-9999"
	})

	// 7. Unload and Delete models from Advanced Settings.
	if err := tt.Click("Unload Qwen3-ASR-1.7B-4bit"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "unload called", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return len(omlx.unloadCalls) == 1 &&
			omlx.unloadCalls[0].baseURL == "http://127.0.0.1:19001/v1" &&
			omlx.unloadCalls[0].arg == "Qwen3-ASR-1.7B-4bit"
	})
	if err := tt.Click("Delete SenseVoiceSmall"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "delete called", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return len(omlx.deleteCalls) == 1 &&
			omlx.deleteCalls[0].baseURL == "http://127.0.0.1:19001/v1" &&
			omlx.deleteCalls[0].arg == "SenseVoiceSmall"
	})

	// 8. Restart and Stop controls; stopping must NOT re-trigger auto-start, and saving while stopped skips restart.
	if err := tt.Click("重启"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "managed restarted", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return omlx.restartCalls == 3 && tt.HasText("托管服务已重启。") && tt.HasText("● 运行中 :19001")
	})
	if err := tt.Click("停止"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "managed stopped without re-auto-start", func() bool {
		omlx.mu.Lock()
		ok := omlx.stopManagedCalls == 1 && omlx.startManagedCalls == 1
		omlx.mu.Unlock()
		return ok && tt.HasText("● 已停止") && tt.HasText("保存配置") && !tt.HasText("保存并重启")
	})

	replaceInputText(t, tt, "端口", "18888")
	if err := tt.Click("保存配置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "managed config saved without restart while stopped", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return len(omlx.saveManagedCalls) == 2 && omlx.saveManagedCalls[1].Port == 18888 && omlx.restartCalls == 3
	})

	// 9. Switch back to Tab 0 -> clicking Download while manually stopped auto-starts managed server first, then downloads model.

	waitFor(t, tt, "speech tab download button visible", func() bool {
		return tt.HasText("Qwen3-ASR 0.6B")
	})
	if err := tt.Click("Download Qwen3-ASR-0.6B-8bit"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "download auto-starts stopped managed server then downloads", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return omlx.startManagedCalls == 2 &&
			len(omlx.downloadCalls) == 1 &&
			omlx.downloadCalls[0].baseURL == "http://127.0.0.1:18888/v1" &&
			omlx.downloadCalls[0].arg == "mlx-community/Qwen3-ASR-0.6B-8bit"
	})

	// 10. Manual stop -> switch to Existing cancels auto-recovery -> switch back to Managed stays read-only (no side-effect start).

	waitFor(t, tt, "back on AI config tab running", func() bool {
		return tt.HasText("● 运行中 :18888")
	})
	waitFor(t, tt, "stop button visible", func() bool { return tt.HasText("停止") })
	if err := tt.Click("停止"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "stopped again before mode round-trip", func() bool {
		return tt.HasText("● 已停止")
	})
	if err := tt.Click("已有服务"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "switched to external mode and cancelled auto-recovery", func() bool {
		omlx.mu.Lock()
		cancelled := omlx.cancelRecoveryCnt >= 1
		omlx.mu.Unlock()
		return cancelled && tt.HasText("地址")
	})
	if err := tt.Click("本机托管"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "switching back to managed stays read-only without side-effect start", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return omlx.startManagedCalls == 2 && tt.HasText("● 已停止")
	})
	assertNoReactiveBugs(t, tt)
}

func TestSettingsOMLXAutoStartFailureDoesNotLoop(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTOMLX,
		OMLXMode: "managed",
		Model:    "Qwen3-ASR-1.7B-4bit",
	}
	mc := stt.OMLXManagedConfig{Port: 18765, ModelDir: "/Users/tester/.omlx/models", IdleTimeoutSeconds: 60, AutoStart: true}
	omlx := &fakeOMLXService{
		managedCfg: mc,
		startErr:   errors.New("port 18765 bind failed"),
		status: stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         true,
			CLIPath:           "/Applications/oMLX.app/Contents/MacOS/omlx-cli",
			ManagedRunning:    false,
			ManagedConfig:     mc,
		},
	}

	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.OMLX = omlx
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1020, 1400)

	waitFor(t, tt, "stopped without side-effect start", func() bool {
		return tt.HasText("● 已停止") && tt.HasText("▸ 高级设置")
	})
	if err := tt.Click("高级设置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "start button visible", func() bool { return tt.HasText("启动") })
	if err := tt.Click("启动"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "start failure badge shown once", func() bool {
		return tt.HasText("● 启动失败") && tt.HasText("port 18765 bind failed")
	})
	// Refreshing after start failure must not enter a retry loop.
	if err := tt.Click("刷新"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "still single start attempt after refresh", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return omlx.startManagedCalls == 1 && tt.HasText("● 启动失败")
	})
	assertNoReactiveBugs(t, tt)
}

func TestSettingsOMLXCircuitBreakerAndLifecycleSubscription(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTOMLX,
		OMLXMode: "managed",
		Model:    "Qwen3-ASR-1.7B-4bit",
	}
	mc := stt.OMLXManagedConfig{Port: 18765, ModelDir: "/Users/tester/.omlx/models", IdleTimeoutSeconds: 60, AutoStart: true}
	events := make(chan stt.OMLXLifecycleEvent, 8)
	omlx := &fakeOMLXService{
		managedCfg: mc,
		events:     events,
		status: stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         true,
			CLIPath:           "/Applications/oMLX.app/Contents/MacOS/omlx-cli",
			ManagedRunning:    true,
			ManagedPID:        44444,
			ManagedBaseURL:    "http://127.0.0.1:18765/v1",
			ManagedConfig:     mc,
			Running:           true,
		},
	}

	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.OMLX = omlx
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1020, 1400)

	waitFor(t, tt, "initial running status", func() bool {
		return tt.HasText("● 运行中 :18765")
	})

	// Simulate manager background exit + circuit breaker open pushed via lifecycle event.
	omlx.mu.Lock()
	omlx.status.ManagedRunning = false
	omlx.status.Running = false
	omlx.status.ManagedPID = 0
	omlx.status.AutoRecoveryCircuitOpen = true
	omlx.status.AutoRecoveryAttempts = 3
	omlx.mu.Unlock()
	events <- stt.OMLXLifecycleEvent{Revision: 2, CircuitOpen: true, AutoAttempts: 3, Reason: "circuit_open"}

	waitFor(t, tt, "circuit breaker banner displayed via subscription", func() bool {
		return tt.HasText("● 已暂停自启") && tt.HasText("5 分钟内已自动启动 3 次，请查看日志或手动启动")
	})

	// Stale revision <= 2 must be ignored cleanly.
	events <- stt.OMLXLifecycleEvent{Revision: 1, Running: true, Reason: "stale"}
	tt.Frame()
	if !tt.HasText("● 已暂停自启") {
		t.Fatal("stale lifecycle event overwrote newer UI state")
	}
	assertNoReactiveBugs(t, tt)
}

func TestSettingsOMLXNotInstalledInstallCardWithProgressAndLearnMore(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.STT = domain.STTConfig{Provider: domain.STTAppleSpeech, RequireOnDevice: true}

	mc := stt.OMLXManagedConfig{
		Port:               18765,
		APIKey:             "managed-secret-1234",
		ModelDir:           "/Users/tester/.omlx/models",
		IdleTimeoutSeconds: 60,
		AutoStart:          true,
	}
	gate := make(chan struct{})
	omlx := &fakeOMLXService{
		managedCfg:  mc,
		installGate: gate,
		status: stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         false,
			CLIPath:           "",
			ManagedRunning:    false,
			ManagedConfig:     mc,
			ManagedBaseURL:    "http://127.0.0.1:18765/v1",
		},
		afterInstall: &stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         true,
			InstallPath:       "/Applications/oMLX.app",
			CLIPath:           "/Applications/oMLX.app/Contents/MacOS/omlx-cli",
			ManagedRunning:    true,
			ManagedPID:        43210,
			ManagedBaseURL:    "http://127.0.0.1:18765/v1",
			ManagedConfig:     mc,
			Running:           true,
			BaseURL:           "http://127.0.0.1:18765/v1",
			STTModels:         []stt.OMLXModelInfo{{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt", SizeBytes: 1610612736}},
			AllModels:         []stt.OMLXModelInfo{{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt", SizeBytes: 1610612736}},
		},
	}

	var openedURLs []string
	var urlMu sync.Mutex
	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.OMLX = omlx
	opts.OpenExternalURL = func(u string) {
		urlMu.Lock()
		openedURLs = append(openedURLs, u)
		urlMu.Unlock()
	}
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1020, 1400)

	// Apple Speech callout now recommends sglang-omni; select oMLX via the provider dropdown.
	waitFor(t, tt, "concise sglang-omni recommendation callout", func() bool {
		return tt.HasText("sglang-omni · 本地流式语音") &&
			tt.HasText("切换")
	})
	if err := tt.Click("服务商"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("oMLX（本地 AI）"); err != nil {
		t.Fatal(err)
	}

	// Tab 0 shows neutral not-installed status + link to Tab 1 AI Config.
	waitFor(t, tt, "not installed summary on Tab 0", func() bool {
		return tt.HasText("未安装本地 AI 引擎")
	})

	// Tab 1 shows minimal install card with 1 sentence + 2 buttons.
	waitFor(t, tt, "concise oMLX install card on Tab 1", func() bool {
		return tt.HasText("● 未安装依赖") &&
			tt.HasText("安装本地 AI 推理引擎 oMLX") &&
			tt.HasText("安装 oMLX") &&
			tt.HasText("了解 oMLX")
	})

	// Clicking Learn More opens https://omlx.ai.
	if err := tt.Click("了解 oMLX"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "opened omlx.ai", func() bool {
		urlMu.Lock()
		defer urlMu.Unlock()
		return len(openedURLs) == 1 && openedURLs[0] == "https://omlx.ai"
	})

	// Clicking Install oMLX shows live progress bar + text, then finishes and starts managed server.
	if err := tt.Click("安装 oMLX"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "install progress visible", func() bool {
		return tt.HasText("正在下载 oMLX.dmg (50%)")
	})
	close(gate)

	waitFor(t, tt, "install completed and managed running", func() bool {
		omlx.mu.Lock()
		installed := omlx.installCalls == 1 && omlx.startManagedCalls == 1
		omlx.mu.Unlock()
		ctrl.mu.Lock()
		saved := len(ctrl.updateSettingsCall) > 0 &&
			ctrl.updateSettingsCall[len(ctrl.updateSettingsCall)-1].STT.Provider == domain.STTOMLX &&
			ctrl.updateSettingsCall[len(ctrl.updateSettingsCall)-1].STT.OMLXMode == "managed"
		ctrl.mu.Unlock()
		return installed && saved && tt.HasText("● 运行中 :18765") && !tt.HasText("安装本地 AI 推理引擎 oMLX")
	})
	assertNoReactiveBugs(t, tt)
}

func TestSettingsOMLXDualModeAndSystemReuseImport(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTOMLX,
		OMLXMode: "managed",
		Model:    "Qwen3-ASR-1.7B-4bit",
	}

	mc := stt.OMLXManagedConfig{Port: 18765, APIKey: "managed-key-abcd", ModelDir: "/Users/tester/.omlx/models", IdleTimeoutSeconds: 60, AutoStart: true}
	omlx := &fakeOMLXService{
		managedCfg:    mc,
		importBaseURL: "http://127.0.0.1:8000/v1",
		importAPIKey:  "sys-omlx-secret",
	}
	omlx.onDetect = func(baseURL, _ string) stt.OMLXStatus {
		if baseURL == "http://127.0.0.1:8000/v1" {
			return stt.OMLXStatus{
				SupportedPlatform:  true,
				Installed:          true,
				CLIPath:            "/Applications/oMLX.app/Contents/MacOS/omlx-cli",
				ManagedRunning:     false,
				ManagedBaseURL:     "http://127.0.0.1:18765/v1",
				ManagedConfig:      mc,
				SystemOMLXDetected: true,
				SystemOMLXBaseURL:  "http://127.0.0.1:8000/v1",
				SystemOMLXHasKey:   true,
				Running:            true,
				BaseURL:            "http://127.0.0.1:8000/v1",
				STTModels:          []stt.OMLXModelInfo{{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt"}},
				AllModels:          []stt.OMLXModelInfo{{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt"}},
			}
		}
		return stt.OMLXStatus{
			SupportedPlatform:  true,
			Installed:          true,
			CLIPath:            "/Applications/oMLX.app/Contents/MacOS/omlx-cli",
			ManagedRunning:     false,
			ManagedBaseURL:     "http://127.0.0.1:18765/v1",
			ManagedConfig:      mc,
			SystemOMLXDetected: true,
			SystemOMLXBaseURL:  "http://127.0.0.1:8000/v1",
			SystemOMLXHasKey:   true,
			Running:            false,
			BaseURL:            baseURL,
		}
	}

	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.OMLX = omlx
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1020, 1400)

	// 1. Single-line system oMLX reuse bar appears on Tab 0 without auto-starting a duplicate managed server.
	waitFor(t, tt, "system oMLX 1-line reuse bar on Tab 0", func() bool {
		return tt.HasText("检测到本机 oMLX（:8000）") && tt.HasText("直接复用")
	})
	if err := tt.Click("直接复用"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "reused system oMLX in external mode", func() bool {
		omlx.mu.Lock()
		imported := omlx.importCalls == 1 && omlx.startManagedCalls == 0
		omlx.mu.Unlock()
		ctrl.mu.Lock()
		keyStored := string(ctrl.secrets["stt.omlx"]) == "sys-omlx-secret"
		savedExternal := len(ctrl.updateSettingsCall) > 0 &&
			ctrl.updateSettingsCall[len(ctrl.updateSettingsCall)-1].STT.OMLXMode == "external" &&
			ctrl.updateSettingsCall[len(ctrl.updateSettingsCall)-1].STT.BaseURL == "http://127.0.0.1:8000/v1"
		ctrl.mu.Unlock()
		return imported && keyStored && savedExternal && tt.HasText("● 本地 AI 就绪 :8000")
	})

	// 2. Switch to Tab 1 (AI 配置) -> switch to Managed mode via segmented control, then back to External with port conflict.

	waitFor(t, tt, "AI config shows connected external oMLX", func() bool {
		return tt.HasText("● 已连接") && tt.HasText("读取本机")
	})
	if err := tt.Click("本机托管"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "switched back to managed mode", func() bool {
		return tt.HasText("检测到本机 oMLX（:8000）")
	})

	omlx.mu.Lock()
	omlx.onDetect = func(baseURL, _ string) stt.OMLXStatus {
		return stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         true,
			CLIPath:           "/Applications/oMLX.app/Contents/MacOS/omlx-cli",
			ManagedConfig:     mc,
			ManagedBaseURL:    "http://127.0.0.1:18765/v1",
			PortConflict:      true,
			BaseURL:           "http://127.0.0.1:8000/v1",
		}
	}
	omlx.mu.Unlock()

	if err := tt.Click("已有服务"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "external port conflict badge", func() bool {
		return tt.HasText("● 端口冲突") && tt.HasText("端口被其他服务占用")
	})
	assertNoReactiveBugs(t, tt)
}

func TestSettingsOMLXModelDownloadsSwitchingAndTestStatus(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTOMLX,
		OMLXMode: "managed",
		Model:    "Qwen3-ASR-1.7B-4bit",
	}

	mc := stt.OMLXManagedConfig{Port: 18765, APIKey: "managed-key-1111", ModelDir: "/Users/tester/.omlx/models", IdleTimeoutSeconds: 60, AutoStart: true}
	omlx := &fakeOMLXService{
		managedCfg: mc,
		status: stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         true,
			CLIPath:           "/Applications/oMLX.app/Contents/MacOS/omlx-cli",
			ManagedRunning:    true,
			ManagedPID:        22222,
			ManagedBaseURL:    "http://127.0.0.1:18765/v1",
			ManagedConfig:     mc,
			Running:           true,
			BaseURL:           "http://127.0.0.1:18765/v1",
			STTModels: []stt.OMLXModelInfo{
				{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt", Loaded: true, SizeBytes: 1610612736},
				{ID: "SenseVoiceSmall", ModelType: "audio_stt", Loaded: false, SizeBytes: 912261120},
				{ID: "GLM-ASR-Nano-2512-8bit", ModelType: "audio_stt", Loaded: true, SizeBytes: 1073741824},
			},
			AllModels: []stt.OMLXModelInfo{
				{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt", Loaded: true, SizeBytes: 1610612736},
				{ID: "SenseVoiceSmall", ModelType: "audio_stt", Loaded: false, SizeBytes: 912261120},
				{ID: "GLM-ASR-Nano-2512-8bit", ModelType: "audio_stt", Loaded: true, SizeBytes: 1073741824},
			},
		},
	}

	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.OMLX = omlx
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1020, 2200)

	waitFor(t, tt, "hero speech models rendered on Tab 0", func() bool {
		return tt.HasText("● 本地 AI 就绪 :18765") &&
			tt.HasText("Qwen3-ASR 1.7B") &&
			tt.HasText("推荐 · 98.5%") &&
			tt.HasText("1.5 GB") &&
			tt.HasText("✓ 使用中") &&
			tt.HasText("GLM-ASR-Nano-2512-8bit")
	})

	// Installed rows must not render a "使用" button; clicking the row itself switches models.
	if tt.HasExactText("使用") {
		t.Fatalf("expected no '使用' button on installed oMLX speech rows; texts: %q", tt.Texts())
	}

	// 1. Click recommended model card directly and save the draft.
	if err := tt.Click("SenseVoiceSmall"); err != nil {
		t.Fatal(err)
	}
	if ctrl.Snapshot().Settings.STT.Model == "SenseVoiceSmall" {
		t.Fatal("model changed before save")
	}
	syncClick(t, tt, "保存设置")
	waitFor(t, tt, "save model switch", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		if len(ctrl.updateSettingsCall) == 0 {
			return false
		}
		last := ctrl.updateSettingsCall[len(ctrl.updateSettingsCall)-1]
		return last.STT.Provider == domain.STTOMLX &&
			last.STT.OMLXMode == "managed" &&
			last.STT.Model == "SenseVoiceSmall" &&
			last.STT.BaseURL == ""
	})

	// 2. Click other downloaded model row directly and save the draft.
	if err := tt.Click("GLM-ASR-Nano-2512-8bit"); err != nil {
		t.Fatal(err)
	}
	syncClick(t, tt, "保存设置")
	waitFor(t, tt, "other downloaded model saved", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		last := ctrl.updateSettingsCall[len(ctrl.updateSettingsCall)-1]
		return last.STT.Provider == domain.STTOMLX && last.STT.Model == "GLM-ASR-Nano-2512-8bit"
	})

	// 3. Download missing recommended model Qwen3-ASR-0.6B-8bit -> live progress, cancel, retry failed.
	if err := tt.Click("Download Qwen3-ASR-0.6B-8bit"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "download started", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return len(omlx.downloadCalls) == 1 &&
			omlx.downloadCalls[0].baseURL == "http://127.0.0.1:18765/v1" &&
			omlx.downloadCalls[0].arg == "mlx-community/Qwen3-ASR-0.6B-8bit"
	})

	eta := 22.0
	omlx.mu.Lock()
	omlx.status.Downloads = []stt.OMLXDownloadTask{{
		TaskID:         "task-06b",
		RepoID:         "mlx-community/Qwen3-ASR-0.6B-8bit",
		Status:         "downloading",
		Progress:       48.6,
		DownloadedSize: 460 * 1024 * 1024,
		TotalSize:      960 * 1024 * 1024,
		SpeedBPS:       60 * 1024 * 1024,
		ETASeconds:     &eta,
	}}
	omlx.mu.Unlock()

	// Switch to Tab 1 (AI Config) to verify download progress, cancel, retry, custom download, and external LAN test.

	waitFor(t, tt, "live download progress 49% on AI Config", func() bool {
		return tt.HasText("49% · 460 / 960 MB · 60.0 MB/s · ~22s")
	})

	omlx.mu.Lock()
	omlx.status.Downloads[0].Progress = 82.0
	omlx.status.Downloads[0].DownloadedSize = 790 * 1024 * 1024
	omlx.mu.Unlock()
	if err := tt.Click("刷新"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "live download progress 82%", func() bool {
		return tt.HasText("82% · 790 / 960 MB · 60.0 MB/s · ~22s")
	})

	if err := tt.Click("Cancel Qwen3-ASR-0.6B-8bit"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "cancel download called", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return len(omlx.cancelCalls) == 1 && omlx.cancelCalls[0].arg == "task-06b"
	})

	omlx.mu.Lock()
	omlx.status.Downloads[0].Status = "failed"
	omlx.status.Downloads[0].Error = "network reset by peer"
	omlx.mu.Unlock()
	if err := tt.Click("刷新"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "failed download badge and retry button", func() bool {
		return tt.HasText("network reset by peer") && tt.HasText("重试")
	})
	if err := tt.Click("Retry Qwen3-ASR-0.6B-8bit"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "retry download called", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return len(omlx.retryCalls) == 1 && omlx.retryCalls[0].arg == "task-06b"
	})

	// 4. Custom model download in Local Model Repository on Tab 1.
	replaceInputText(t, tt, "自定义模型", "mlx-community/whisper-large-v3-turbo")
	if err := tt.Click("Download Custom Model"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "custom model download triggered", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return len(omlx.downloadCalls) == 2 && omlx.downloadCalls[1].arg == "mlx-community/whisper-large-v3-turbo"
	})

	// 5. Switch to External mode -> test non-loopback LAN host auto-saves before TestSTTConnection.
	if err := tt.Click("已有服务"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "external form visible", func() bool { return tt.HasText("地址") && tt.HasText("密钥") })
	ctrl.mu.Lock()
	prevSaves := len(ctrl.updateSettingsCall)
	prevTests := len(ctrl.testedSTT)
	ctrl.mu.Unlock()

	replaceInputText(t, tt, "STT 接口地址（Base URL）", "http://192.168.1.88:8000/v1")
	if err := tt.Click("Test oMLX Connection"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "LAN host saved then tested", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		saved := len(ctrl.updateSettingsCall) > prevSaves &&
			ctrl.updateSettingsCall[len(ctrl.updateSettingsCall)-1].STT.BaseURL == "http://192.168.1.88:8000/v1"
		tested := len(ctrl.testedSTT) > prevTests &&
			ctrl.testedSTT[len(ctrl.testedSTT)-1].BaseURL == "http://192.168.1.88:8000/v1"
		return saved && tested && tt.HasText("连接成功")
	})

	// 6. ErrEndpointApprovalRequired shows hint; saving API key clears stale test status.
	ctrl.mu.Lock()
	ctrl.sttTestErr = domain.ErrEndpointApprovalRequired
	ctrl.mu.Unlock()
	if err := tt.Click("Test oMLX Connection"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "endpoint approval hint", func() bool {
		return tt.HasText("请先保存设置以授权该远程地址，再测试连接。")
	})

	replaceInputText(t, tt, "STT API 密钥", "lan-omlx-key-123")
	if err := tt.Click("Save STT Key"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "api key saved and stale test cleared", func() bool {
		ctrl.mu.Lock()
		saved := string(ctrl.secrets["stt.omlx"]) == "lan-omlx-key-123"
		ctrl.mu.Unlock()
		return saved && !tt.HasText("请先保存设置以授权该远程地址，再测试连接。")
	})
	assertNoReactiveBugs(t, tt)
}

func TestSettingsOMLXOnboardingCompactMode(t *testing.T) {
	mc := stt.OMLXManagedConfig{Port: 18765, ModelDir: "/Users/tester/.omlx/models", IdleTimeoutSeconds: 60, AutoStart: true}
	omlx := &fakeOMLXService{
		managedCfg: mc,
		status: stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         true,
			CLIPath:           "/Applications/oMLX.app/Contents/MacOS/omlx-cli",
			ManagedRunning:    true,
			ManagedBaseURL:    "http://127.0.0.1:18765/v1",
			ManagedConfig:     mc,
		},
	}

	onboardCtrl := newFakeController(false)
	onboardCtrl.snap.Settings.Language = domain.LanguageChinese
	onboardCtrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTOMLX,
		OMLXMode: "managed",
		Model:    "Qwen3-ASR-1.7B-4bit",
	}
	onboardOpts := newTestOptions(onboardCtrl, PageHome, nil)
	onboardOpts.OMLX = omlx
	tt := mygoui.NewTester(NewMainView(onboardCtrl, &i18n.Translator{}, onboardOpts), 980, 900)
	advanceOnboardingSplash(t, tt)
	if tt.HasText("语音识别") {
		t.Fatal(tt.Texts())
	}
	syncClick(t, tt, "开始试说")
	waitFor(t, tt, "trial without engine management", func() bool { return tt.HasText("立即试说一句") && !tt.HasText("本机托管") })
	assertNoReactiveBugs(t, tt)
}
