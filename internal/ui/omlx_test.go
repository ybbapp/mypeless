package ui

import (
	"context"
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
	onDetect           func(baseURL, credKey string) stt.OMLXStatus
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
	f.mu.Unlock()
	if onProgress != nil {
		onProgress(stt.OMLXProgress{Stage: "download", Detail: "oMLX.dmg (50%)", Percent: 50})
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

func TestSettingsOMLXNotInstalledSystemGuideAndInstall(t *testing.T) {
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
	omlx := &fakeOMLXService{
		managedCfg: mc,
		status: stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         false,
			CLIPath:           "",
			ManagedRunning:    false,
			ManagedConfig:     mc,
			ManagedBaseURL:    "http://127.0.0.1:18765/v1",
			ManagedLogPath:    "/Users/tester/Library/Application Support/Mypeless/omlx/logs/mypeless-managed.log",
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
			ManagedLogPath:    "/Users/tester/Library/Application Support/Mypeless/omlx/logs/mypeless-managed.log",
			Running:           true,
			BaseURL:           "http://127.0.0.1:18765/v1",
			STTModels:         []stt.OMLXModelInfo{{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt", SizeBytes: 1610612736}},
			AllModels:         []stt.OMLXModelInfo{{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt", SizeBytes: 1610612736}},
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
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1020, 1400)

	// Switch from Apple Speech callout into oMLX managed mode.
	waitFor(t, tt, "omlx recommendation button", func() bool {
		return tt.HasText("切换到本机 oMLX")
	})
	if err := tt.Click("切换到本机 oMLX"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "system oMLX install guide", func() bool {
		return tt.HasText("安装依赖软件 oMLX") && tt.HasText("了解 oMLX (omlx.ai)") && tt.HasText("复制 AI 安装指令")
	})

	// Copy AI Install Instructions copies a concrete setup prompt.
	if err := tt.Click("复制 AI 安装指令"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "copied AI install instructions", func() bool {
		clipMu.Lock()
		defer clipMu.Unlock()
		return len(clip) > 0 && strings.Contains(clip[len(clip)-1], "jundot/omlx")
	})

	// Click install button runs InstallSystemOMLX, starts managed server, and persists managed oMLX settings.
	if err := tt.Click("安装依赖软件 oMLX"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "install + start managed + persist settings", func() bool {
		omlx.mu.Lock()
		installed := omlx.installCalls == 1 && omlx.startManagedCalls == 1
		omlx.mu.Unlock()
		ctrl.mu.Lock()
		saved := len(ctrl.updateSettingsCall) > 0 &&
			ctrl.updateSettingsCall[len(ctrl.updateSettingsCall)-1].STT.Provider == domain.STTOMLX &&
			ctrl.updateSettingsCall[len(ctrl.updateSettingsCall)-1].STT.OMLXMode == "managed"
		ctrl.mu.Unlock()
		return installed && saved && tt.HasText("托管服务运行中") && tt.HasText("PID 43210")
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

	mc := stt.OMLXManagedConfig{
		Port:               18765,
		APIKey:             "managed-key-abcd",
		ModelDir:           "/Users/tester/.omlx/models",
		IdleTimeoutSeconds: 60,
		AutoStart:          true,
	}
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
				InstallPath:        "/Applications/oMLX.app",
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
			InstallPath:        "/Applications/oMLX.app",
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

	// In managed mode with system oMLX running, friendly guidance banner offers 1-click reuse.
	waitFor(t, tt, "system oMLX reuse banner", func() bool {
		return tt.HasText("复用已有 oMLX") && tt.HasText("检测到本机已有 oMLX（http://127.0.0.1:8000/v1）")
	})

	if err := tt.Click("复用已有 oMLX"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "reused system oMLX in external mode", func() bool {
		omlx.mu.Lock()
		imported := omlx.importCalls == 1
		omlx.mu.Unlock()
		ctrl.mu.Lock()
		keyStored := string(ctrl.secrets["stt.omlx"]) == "sys-omlx-secret"
		savedExternal := len(ctrl.updateSettingsCall) > 0 &&
			ctrl.updateSettingsCall[len(ctrl.updateSettingsCall)-1].STT.OMLXMode == "external" &&
			ctrl.updateSettingsCall[len(ctrl.updateSettingsCall)-1].STT.BaseURL == "http://127.0.0.1:8000/v1"
		ctrl.mu.Unlock()
		return imported && keyStored && savedExternal && tt.HasText("已连接 oMLX") && tt.HasText("一键读取本机 ~/.omlx 配置")
	})

	// Switch back to Managed mode via segmented control.
	if err := tt.Click("Mypeless 托管服务"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "switched back to managed mode", func() bool {
		return tt.HasText("托管服务已停止") && tt.HasText("托管服务配置")
	})

	// Switch back to External mode and simulate port conflict warning.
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

	if err := tt.Click("连接已有 oMLX"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "external port conflict warning", func() bool {
		return tt.HasText("当前端口被其他服务占用，请确认 Host 端口或改用 Mypeless 托管模式。") && tt.HasText("改用托管模式")
	})
	assertNoReactiveBugs(t, tt)
}

func TestSettingsOMLXManagedLifecycleConfigAndKeyRegen(t *testing.T) {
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
		HFEndpoint:         "",
		HTTPProxy:          "",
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
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1020, 1600)

	// Start managed server.
	waitFor(t, tt, "managed stopped with start button", func() bool {
		return tt.HasText("托管服务已停止") && tt.HasText("启动") && tt.HasText("••••••••5678")
	})
	if err := tt.Click("启动"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "managed server running", func() bool {
		omlx.mu.Lock()
		started := omlx.startManagedCalls == 1
		omlx.mu.Unlock()
		return started && tt.HasText("托管服务运行中") && tt.HasText("重启") && tt.HasText("停止")
	})

	// Show/hide and copy managed API key, then regenerate it.
	if err := tt.Click("Toggle Managed API Key"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "plaintext managed key visible", func() bool {
		return tt.HasText("initial-secret-5678")
	})
	if err := tt.Click("复制 Key"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "copied managed key", func() bool {
		clipMu.Lock()
		defer clipMu.Unlock()
		return len(clip) > 0 && clip[len(clip)-1] == "initial-secret-5678"
	})
	if err := tt.Click("重新生成 Key"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "regenerated managed key and restarted running server", func() bool {
		omlx.mu.Lock()
		ok := omlx.regenerateKeyCalls == 1 && omlx.restartCalls == 1
		omlx.mu.Unlock()
		return ok && tt.HasText("new-regenerated-key-9999")
	})

	// Edit managed config fields and save (while running -> saves + restarts).
	replaceInputText(t, tt, "端口", "19001")
	replaceInputText(t, tt, "HuggingFace 镜像源", "https://hf-mirror.com")
	replaceInputText(t, tt, "HTTP 代理", "http://127.0.0.1:7890")
	replaceInputText(t, tt, "空闲卸载超时（秒）", "120")
	if err := tt.Click("保存托管配置并重启"); err != nil {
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

	// Restart and Stop controls.
	if err := tt.Click("重启"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "managed restarted", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return omlx.restartCalls == 3
	})
	if err := tt.Click("停止"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "managed stopped", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return omlx.stopManagedCalls == 1 && tt.HasText("托管服务已停止")
	})
	assertNoReactiveBugs(t, tt)
}

func TestSettingsOMLXModelManagementDownloadsAndImmediateSave(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTOMLX,
		OMLXMode: "managed",
		Model:    "Qwen3-ASR-1.7B-4bit",
	}

	mc := stt.OMLXManagedConfig{
		Port:               18765,
		APIKey:             "managed-key-1111",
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
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1020, 2000)

	waitFor(t, tt, "models populated with loaded badge and size", func() bool {
		return tt.HasText("托管服务运行中") &&
			tt.HasText("已加载") &&
			tt.HasText("1.5 GB") &&
			tt.HasText("GLM-ASR-Nano-2512-8bit")
	})

	// 1. Clicking "Use SenseVoiceSmall" immediately saves Provider=omlx + Model=SenseVoiceSmall.
	if err := tt.Click("Use SenseVoiceSmall"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "immediate save on model selection", func() bool {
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

	// 2. Unload loaded model and delete model both target ManagedBaseURL.
	if err := tt.Click("Unload Qwen3-ASR-1.7B-4bit"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "unload called with managed baseURL", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return len(omlx.unloadCalls) == 1 &&
			omlx.unloadCalls[0].baseURL == "http://127.0.0.1:18765/v1" &&
			omlx.unloadCalls[0].arg == "Qwen3-ASR-1.7B-4bit"
	})

	if err := tt.Click("Delete SenseVoiceSmall"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "delete called with managed baseURL", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return len(omlx.deleteCalls) == 1 &&
			omlx.deleteCalls[0].baseURL == "http://127.0.0.1:18765/v1" &&
			omlx.deleteCalls[0].arg == "SenseVoiceSmall"
	})

	// 3. Select non-recommended downloaded model GLM-ASR-Nano-2512-8bit immediately saves.
	if err := tt.Click("Use GLM-ASR-Nano-2512-8bit"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "other model immediately saved", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		last := ctrl.updateSettingsCall[len(ctrl.updateSettingsCall)-1]
		return last.STT.Provider == domain.STTOMLX && last.STT.Model == "GLM-ASR-Nano-2512-8bit"
	})

	// 4. Download missing recommended model Qwen3-ASR-0.6B-8bit, observe 49% -> 82% live progress, cancel, and retry failed.
	if err := tt.Click("Download Qwen3-ASR-0.6B-8bit"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "download started for Qwen3-ASR-0.6B-8bit", func() bool {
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

	if err := tt.Click("重新检测"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "live download progress 49%", func() bool {
		return tt.HasText("下载中 49%") && tt.HasText("60.0 MB/s")
	})

	// Advance progress on same task count (len==1) -> 82%.
	omlx.mu.Lock()
	omlx.status.Downloads[0].Progress = 82.0
	omlx.status.Downloads[0].DownloadedSize = 790 * 1024 * 1024
	omlx.mu.Unlock()
	if err := tt.Click("重新检测"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "live download progress 82%", func() bool {
		return tt.HasText("下载中 82%")
	})

	// Cancel active download.
	if err := tt.Click("Cancel Qwen3-ASR-0.6B-8bit"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "cancel download called", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return len(omlx.cancelCalls) == 1 && omlx.cancelCalls[0].arg == "task-06b"
	})

	// Simulate failed download -> shows failure reason and Retry button.
	omlx.mu.Lock()
	omlx.status.Downloads[0].Status = "failed"
	omlx.status.Downloads[0].Error = "network reset by peer"
	omlx.mu.Unlock()
	if err := tt.Click("重新检测"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "failed download badge and retry button", func() bool {
		return tt.HasText("network reset by peer") && tt.HasText("重试下载")
	})
	if err := tt.Click("Retry Qwen3-ASR-0.6B-8bit"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "retry download called", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return len(omlx.retryCalls) == 1 && omlx.retryCalls[0].arg == "task-06b"
	})
	// 5. Download a custom model repo via the custom model input.
	replaceInputText(t, tt, "自定义模型 / Repo", "mlx-community/whisper-large-v3-turbo")
	if err := tt.Click("Download Custom Model"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "custom model download triggered", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return len(omlx.downloadCalls) == 2 &&
			omlx.downloadCalls[1].baseURL == "http://127.0.0.1:18765/v1" &&
			omlx.downloadCalls[1].arg == "mlx-community/whisper-large-v3-turbo"
	})
	assertNoReactiveBugs(t, tt)
}

func TestSettingsOMLXClearsStaleTestMsgAndSavesLANHostBeforeTest(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTOMLX,
		OMLXMode: "managed",
		Model:    "Qwen3-ASR-1.7B-4bit",
	}

	mc := stt.OMLXManagedConfig{
		Port:               18765,
		APIKey:             "managed-key-7777",
		ModelDir:           "/Users/tester/.omlx/models",
		IdleTimeoutSeconds: 60,
		AutoStart:          true,
	}
	omlx := &fakeOMLXService{
		managedCfg: mc,
		status: stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         true,
			CLIPath:           "/Applications/oMLX.app/Contents/MacOS/omlx-cli",
			ManagedRunning:    true,
			ManagedPID:        11111,
			ManagedBaseURL:    "http://127.0.0.1:18765/v1",
			ManagedConfig:     mc,
			Running:           true,
			BaseURL:           "http://127.0.0.1:18765/v1",
			STTModels: []stt.OMLXModelInfo{
				{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt"},
				{ID: "SenseVoiceSmall", ModelType: "audio_stt"},
			},
			AllModels: []stt.OMLXModelInfo{
				{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt"},
				{ID: "SenseVoiceSmall", ModelType: "audio_stt"},
			},
		},
	}

	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.OMLX = omlx
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1020, 2000)

	waitFor(t, tt, "test connection button visible", func() bool {
		return tt.HasText("测试连接") && tt.HasText("托管服务运行中")
	})

	// 1. Run Test Connection -> green "连接成功".
	if err := tt.Click("测试连接"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "connection success badge", func() bool {
		return tt.HasText("连接成功")
	})

	// 2. Switch model -> stale "连接成功" badge MUST clear automatically.
	if err := tt.Click("Use SenseVoiceSmall"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "stale test message cleared on model switch", func() bool {
		return !tt.HasText("连接成功")
	})

	// 3. Test again, then switch to External mode -> stale test message clears automatically.
	if err := tt.Click("测试连接"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "connection success badge before mode switch", func() bool {
		return tt.HasText("连接成功")
	})
	if err := tt.Click("连接已有 oMLX"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "stale test message cleared on mode switch", func() bool {
		return !tt.HasText("连接成功") && tt.HasText("Host (Base URL)")
	})

	// 4. Enter a LAN Host in external mode and click "测试连接" -> auto-saves settings BEFORE TestSTTConnection.
	ctrl.mu.Lock()
	prevSaves := len(ctrl.updateSettingsCall)
	prevTests := len(ctrl.testedSTT)
	ctrl.mu.Unlock()

	replaceInputText(t, tt, "STT 接口地址（Base URL）", "http://192.168.1.88:8000/v1")
	if err := tt.Click("测试连接"); err != nil {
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

	// 5. If TestSTTConnection returns ErrEndpointApprovalRequired, shows friendly save hint.
	ctrl.mu.Lock()
	ctrl.sttTestErr = domain.ErrEndpointApprovalRequired
	ctrl.mu.Unlock()
	if err := tt.Click("测试连接"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "endpoint approval hint", func() bool {
		return tt.HasText("请先保存设置以授权该远程地址，再测试连接。")
	})

	// 6. Saving an API key in external mode clears stale test status.
	replaceInputText(t, tt, "STT API 密钥", "lan-omlx-key-123")
	if err := tt.Click("Save STT Key"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "api key saved and stale test status cleared", func() bool {
		ctrl.mu.Lock()
		saved := string(ctrl.secrets["stt.omlx"]) == "lan-omlx-key-123"
		ctrl.mu.Unlock()
		return saved && !tt.HasText("请先保存设置以授权该远程地址，再测试连接。")
	})
	assertNoReactiveBugs(t, tt)
}

func TestSettingsOMLXStoppedManagedSaveWithoutRestartAndOnboardingCompact(t *testing.T) {
	// 1. Saving managed config while stopped saves without calling RestartManagedServer.
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTOMLX,
		OMLXMode: "managed",
		Model:    "Qwen3-ASR-1.7B-4bit",
	}
	mc := stt.OMLXManagedConfig{
		Port:               18765,
		APIKey:             "stopped-key-4321",
		ModelDir:           "/Users/tester/.omlx/models",
		IdleTimeoutSeconds: 60,
		AutoStart:          true,
	}
	omlx := &fakeOMLXService{
		managedCfg: mc,
		status: stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         true,
			CLIPath:           "/Applications/oMLX.app/Contents/MacOS/omlx-cli",
			ManagedRunning:    false,
			ManagedBaseURL:    "http://127.0.0.1:18765/v1",
			ManagedConfig:     mc,
		},
	}
	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.OMLX = omlx
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 1020, 1600)

	waitFor(t, tt, "save managed config button without restart", func() bool {
		return tt.HasText("保存托管配置") && !tt.HasText("保存托管配置并重启")
	})
	replaceInputText(t, tt, "端口", "18888")
	if err := tt.Click("保存托管配置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "managed config saved without restart", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return len(omlx.saveManagedCalls) == 1 && omlx.saveManagedCalls[0].Port == 18888 && omlx.restartCalls == 0
	})
	assertNoReactiveBugs(t, tt)

	// 2. Onboarding compact mode renders oMLX cleanly without reactive bugs.
	onboardCtrl := newFakeController(false)
	onboardCtrl.snap.Settings.Language = domain.LanguageChinese
	onboardCtrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTOMLX,
		OMLXMode: "managed",
		Model:    "Qwen3-ASR-1.7B-4bit",
	}
	onboardOpts := newTestOptions(onboardCtrl, PageHome, nil)
	onboardOpts.OMLX = omlx
	ttOnboard := mygoui.NewTester(NewMainView(onboardCtrl, &i18n.Translator{}, onboardOpts), 980, 900)
	// Step 0 -> Step 1 -> Step 2 (Speech Recognition)
	if err := ttOnboard.Click("下一步"); err != nil {
		t.Fatal(err)
	}
	if err := ttOnboard.Click("下一步"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, ttOnboard, "onboarding compact oMLX panel", func() bool {
		return ttOnboard.HasText("Mypeless 托管服务") && ttOnboard.HasText("实测推荐开源模型")
	})
	assertNoReactiveBugs(t, ttOnboard)
}
