package ui

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/stt"
)

type fakeOmniService struct {
	mu sync.Mutex

	instSnap stt.OmniInstallerSnapshot
	status   stt.OmniStatus

	instSubs   []chan stt.OmniInstallerSnapshot
	statusSubs []chan stt.OmniStatus

	ensureCalls   []string
	ensureGate    chan struct{}
	ensureCancel  bool
	ensureErr     error
	cancelCalls   int
	saveCfgCalls  []stt.OmniConfig
	restartCalls  []string
	stopCalls     int
	resetCalls    int
	cancelRecov   int
	openLogCalls  []string
	onEnsureStart func(modelID string)
}

func newFakeOmniService(runtimeInstalled bool, reused bool) *fakeOmniService {
	specs := stt.OmniModels()
	models := make([]stt.OmniInstalledModel, len(specs))
	for i, spec := range specs {
		item := stt.OmniInstalledModel{
			Spec:        spec,
			Recommended: spec.ID == "Qwen3-ASR-1.7B-4bit",
		}
		if reused {
			switch spec.ID {
			case "Qwen3-ASR-1.7B-4bit", "Qwen3-ASR-1.7B-8bit", "Qwen3-ASR-0.6B-8bit":
				item.Installed = true
				item.Source = stt.OmniModelSourceOMLXShared
				item.Path = "/mock/.omlx/models/mlx-community/" + spec.RepoName
			}
		}
		models[i] = item
	}
	snap := stt.OmniInstallerSnapshot{
		RuntimeInstalled: runtimeInstalled,
		Models:           models,
		RecommendedModel: "Qwen3-ASR-1.7B-4bit",
		Progress:         stt.OmniInstallProgress{Stage: stt.OmniStageIdle},
		Config:           stt.OmniConfig{IdleTimeoutSeconds: 600, HFMirrorMode: "auto"},
	}
	if runtimeInstalled {
		snap.RuntimeTag = "voxt-v2.2.0"
		snap.RuntimePath = "/mock/Application Support/Mypeless Beta/sglang-omni/runtimes/voxt-v2.2.0/bin/qwen3_asr_server"
	}
	return &fakeOmniService{
		instSnap: snap,
		status: stt.OmniStatus{
			State:       stt.OmniStateStopped,
			LogPath:     "/Users/tester/Library/Application Support/Mypeless Beta/sglang-omni/logs/sglang-omni.log",
			IdleTimeout: 10 * time.Minute,
		},
	}
}

func (f *fakeOmniService) cloneInstLocked() stt.OmniInstallerSnapshot {
	cp := f.instSnap
	cp.Models = append([]stt.OmniInstalledModel(nil), f.instSnap.Models...)
	return cp
}

func (f *fakeOmniService) InstallerSnapshot() stt.OmniInstallerSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cloneInstLocked()
}

func (f *fakeOmniService) SubscribeInstaller(ctx context.Context) <-chan stt.OmniInstallerSnapshot {
	ch := make(chan stt.OmniInstallerSnapshot, 4)
	f.mu.Lock()
	f.instSubs = append(f.instSubs, ch)
	f.mu.Unlock()
	go func() {
		<-ctx.Done()
		f.mu.Lock()
		for i, c := range f.instSubs {
			if c == ch {
				f.instSubs = append(f.instSubs[:i], f.instSubs[i+1:]...)
				close(ch)
				break
			}
		}
		f.mu.Unlock()
	}()
	return ch
}

func (f *fakeOmniService) pushInstaller(fn func(*stt.OmniInstallerSnapshot)) {
	f.mu.Lock()
	fn(&f.instSnap)
	cp := f.cloneInstLocked()
	subs := append([]chan stt.OmniInstallerSnapshot(nil), f.instSubs...)
	f.mu.Unlock()
	for _, ch := range subs {
		select {
		case ch <- cp:
		default:
		}
	}
}

func (f *fakeOmniService) Status() stt.OmniStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakeOmniService) SubscribeStatus(ctx context.Context) <-chan stt.OmniStatus {
	ch := make(chan stt.OmniStatus, 4)
	f.mu.Lock()
	f.statusSubs = append(f.statusSubs, ch)
	f.mu.Unlock()
	go func() {
		<-ctx.Done()
		f.mu.Lock()
		for i, c := range f.statusSubs {
			if c == ch {
				f.statusSubs = append(f.statusSubs[:i], f.statusSubs[i+1:]...)
				close(ch)
				break
			}
		}
		f.mu.Unlock()
	}()
	return ch
}

func (f *fakeOmniService) pushStatus(fn func(*stt.OmniStatus)) {
	f.mu.Lock()
	fn(&f.status)
	cp := f.status
	subs := append([]chan stt.OmniStatus(nil), f.statusSubs...)
	f.mu.Unlock()
	for _, ch := range subs {
		select {
		case ch <- cp:
		default:
		}
	}
}

func (f *fakeOmniService) EnsureAll(ctx context.Context, modelID string) (string, string, error) {
	f.mu.Lock()
	f.ensureCalls = append(f.ensureCalls, modelID)
	f.ensureCancel = false
	gate := f.ensureGate
	err := f.ensureErr
	onStart := f.onEnsureStart
	f.mu.Unlock()

	if onStart != nil {
		onStart(modelID)
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return "", "", ctx.Err()
		}
	}
	f.mu.Lock()
	canceled := f.ensureCancel
	f.mu.Unlock()
	if canceled {
		return "", "", context.Canceled
	}
	if err != nil {
		f.pushInstaller(func(s *stt.OmniInstallerSnapshot) {
			s.Busy = false
			s.Progress.Stage = stt.OmniStageFailed
			s.LastError = err.Error()
		})
		return "", "", err
	}
	f.pushInstaller(func(s *stt.OmniInstallerSnapshot) {
		s.Busy = false
		s.RuntimeInstalled = true
		s.RuntimeTag = "voxt-v2.2.0"
		s.Progress = stt.OmniInstallProgress{Stage: stt.OmniStageReady}
		s.LastError = ""
		for i := range s.Models {
			if s.Models[i].Spec.ID == modelID && !s.Models[i].Installed {
				s.Models[i].Installed = true
				s.Models[i].Source = stt.OmniModelSourceApp
			}
		}
	})
	return "/mock/bin/qwen3_asr_server", "/mock/models/" + modelID, nil
}

func (f *fakeOmniService) CancelInstall() {
	f.mu.Lock()
	f.cancelCalls++
	f.ensureCancel = true
	gate := f.ensureGate
	f.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		default:
			close(gate)
		}
	}
	f.pushInstaller(func(s *stt.OmniInstallerSnapshot) {
		s.Busy = false
		s.Progress = stt.OmniInstallProgress{Stage: stt.OmniStageCanceled}
	})
}

func (f *fakeOmniService) SaveConfig(cfg stt.OmniConfig) error {
	f.mu.Lock()
	f.saveCfgCalls = append(f.saveCfgCalls, cfg)
	f.instSnap.Config = cfg
	f.mu.Unlock()
	return nil
}

func (f *fakeOmniService) Restart(_ context.Context, modelID string) (stt.OmniEndpoint, error) {
	f.mu.Lock()
	f.restartCalls = append(f.restartCalls, modelID)
	f.mu.Unlock()
	f.pushStatus(func(st *stt.OmniStatus) {
		st.State = stt.OmniStateRunning
		st.Running = true
		st.ModelID = modelID
		st.CircuitOpen = false
		st.LastError = ""
		st.LastExitReason = ""
		st.PID = 51234
		st.Port = 54321
	})
	return stt.OmniEndpoint{Host: "127.0.0.1", Port: 54321, ModelID: modelID, PID: 51234}, nil
}

func (f *fakeOmniService) Stop(context.Context) error {
	f.mu.Lock()
	f.stopCalls++
	f.mu.Unlock()
	f.pushStatus(func(st *stt.OmniStatus) {
		st.State = stt.OmniStateStopped
		st.Running = false
		st.PID = 0
		st.Port = 0
	})
	return nil
}

func (f *fakeOmniService) ResetCircuit() {
	f.mu.Lock()
	f.resetCalls++
	f.mu.Unlock()
}

func (f *fakeOmniService) CancelAutoRecovery() {
	f.mu.Lock()
	f.cancelRecov++
	f.mu.Unlock()
}

func (f *fakeOmniService) OpenLogFile(path string) error {
	f.mu.Lock()
	f.openLogCalls = append(f.openLogCalls, path)
	f.mu.Unlock()
	return nil
}

func TestSettingsOmniCalloutInstallProgressCancelAndSwitch(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Theme = domain.ThemeDark
	ctrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTAppleSpeech,
		Language: "zh-CN",
	}

	omni := newFakeOmniService(false, true)
	gate := make(chan struct{})
	omni.ensureGate = gate
	omni.onEnsureStart = func(modelID string) {
		omni.pushInstaller(func(s *stt.OmniInstallerSnapshot) {
			s.Busy = true
			s.Progress = stt.OmniInstallProgress{
				Stage:           stt.OmniStageDownloadingRuntime,
				Target:          "voxt-v2.2.0",
				File:            "voxt-2.2.0-darwin-arm64.tar.gz",
				DownloadedBytes: 38 * 1024 * 1024,
				TotalBytes:      63 * 1024 * 1024,
				SpeedBPS:        12.4 * 1024 * 1024,
				Source:          "https://hf-mirror.com/releases/voxt-2.2.0-darwin-arm64.tar.gz",
			}
		})
	}

	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.Omni = omni
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 960)
	tt.SetDark(true)

	// 1. Apple Speech recommendation banner highlights sglang-omni with local model badge.
	waitFor(t, tt, "sglang-omni recommendation banner", func() bool {
		return tt.HasText("sglang-omni") &&
			tt.HasText("已有本地模型") &&
			tt.HasText("切换")
	})

	if err := tt.Click("切换"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("本地引擎与 Agent"); err != nil {
		t.Fatal(err)
	}

	// 2. Uninstalled state shows local model callout, "已选" (never "使用中"), explicit "使用" buttons, and all 4 model rows.
	waitFor(t, tt, "omni uninstalled panel with reused local model", func() bool {
		return tt.HasText("● 未安装") &&
			tt.HasText("已找到本机模型，只需下载引擎（约 63 MB）") &&
			tt.HasText("下载并启用") &&
			tt.HasText("已选") &&
			!tt.HasText("使用中") &&
			tt.HasText("使用") &&
			tt.HasText("Qwen3-ASR 1.7B · 4-bit") &&
			tt.HasText("Qwen3-ASR 1.7B · 8-bit") &&
			tt.HasText("Qwen3-ASR 0.6B · 4-bit") &&
			tt.HasText("Qwen3-ASR 0.6B · 8-bit")
	})

	// 3. One-click install displays real-time progress bar, speed, and Cancel button (without source pill).
	if err := tt.Click("下载并启用"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "live download progress", func() bool {
		return tt.HasText("● 下载中") &&
			tt.HasText("正在下载语音引擎...") &&
			!tt.HasText("hf-mirror.com") &&
			tt.HasText("取消")
	})

	// 4. Cancel button invokes CancelInstall.
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "cancel invoked and banner restored", func() bool {
		omni.mu.Lock()
		canceled := omni.cancelCalls == 1
		omni.mu.Unlock()
		return canceled && tt.HasText("下载并启用") && !tt.HasText("● 下载中")
	})

	// 5. Switch smoothly to another ready model (1.7B 8-bit) via explicit "使用" button.
	omni.mu.Lock()
	omni.ensureGate = nil
	omni.mu.Unlock()
	if err := tt.Click("使用 Qwen3-ASR 1.7B · 8-bit"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "model switched to 1.7B 8-bit", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		if len(ctrl.updateSettingsCall) == 0 {
			return false
		}
		last := ctrl.updateSettingsCall[len(ctrl.updateSettingsCall)-1]
		return last.STT.Provider == domain.STTSGLangOmni && last.STT.Model == "Qwen3-ASR-1.7B-8bit"
	})
	assertNoReactiveBugs(t, tt)
}

func TestSettingsOmniCircuitBreakerRecovery(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.Theme = domain.ThemeLight
	ctrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTSGLangOmni,
		Model:    "Qwen3-ASR-1.7B-4bit",
	}

	omni := newFakeOmniService(true, true)
	omni.status = stt.OmniStatus{
		State:          stt.OmniStateCircuitOpen,
		CircuitOpen:    true,
		AutoAttempts:   3,
		LastExitReason: "unexpected",
		LastError:      "sglang-omni: auto-recovery paused after 3 attempts in 5 minutes",
		LogPath:        "/Users/tester/Library/Application Support/Mypeless Beta/sglang-omni/logs/sglang-omni.log",
		IdleTimeout:    10 * time.Minute,
	}

	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.Omni = omni
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 960)
	tt.SetDark(false)
	syncClick(t, tt, "本地引擎与 Agent")

	waitFor(t, tt, "circuit breaker warning shown", func() bool {
		return tt.HasText("● 已暂停") &&
			tt.HasText("本地语音引擎已暂停") &&
			!tt.HasText("unexpected") &&
			!tt.HasText("熔断") &&
			tt.HasText("重新启动") &&
			tt.HasText("打开日志")
	})

	if err := tt.Click("打开日志"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "log opened", func() bool {
		omni.mu.Lock()
		defer omni.mu.Unlock()
		return len(omni.openLogCalls) == 1
	})

	if err := tt.Click("重新启动"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "recovered to running", func() bool {
		omni.mu.Lock()
		defer omni.mu.Unlock()
		return omni.resetCalls == 1 && len(omni.restartCalls) == 1 && tt.HasText("● 运行中")
	})
	assertNoReactiveBugs(t, tt)
}

func TestOmniUIScreenshots(t *testing.T) {
	dir := os.Getenv("OMNI_UI_SCREENSHOT_DIR")
	if dir == "" {
		dir = "/tmp/omni-ui-screenshots"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	save := func(name string, tt *mygoui.Tester) {
		t.Helper()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	newTester := func(dark bool, omni *fakeOmniService) *mygoui.Tester {
		ctrl := newFakeController(true)
		ctrl.snap.Settings.Language = domain.LanguageChinese
		if dark {
			ctrl.snap.Settings.Theme = domain.ThemeDark
		} else {
			ctrl.snap.Settings.Theme = domain.ThemeLight
		}
		ctrl.snap.Settings.STT = domain.STTConfig{
			Provider: domain.STTSGLangOmni,
			Model:    "Qwen3-ASR-1.7B-4bit",
		}
		opts := newTestOptions(ctrl, PageSettings, nil)
		opts.Omni = omni
		tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 980)
		tt.SetDark(dark)
		syncClick(t, tt, "本地引擎与 Agent")
		// Scroll down so the sglang-omni card fills the frame.
		tt.Scroll(mygoui.Point{X: 600, Y: 480}, 0, 200)
		return tt
	}

	// 1. Uninstalled dark (with reused ~/.omlx models)
	omni1 := newFakeOmniService(false, true)
	tt1 := newTester(true, omni1)
	waitFor(t, tt1, "uninstalled ready", func() bool {
		return tt1.HasText("已找到本机模型，只需下载引擎（约 63 MB）")
	})
	save("01-uninstalled-dark.png", tt1)

	// 2. Downloading dark
	omni2 := newFakeOmniService(false, true)
	omni2.instSnap.Busy = true
	omni2.instSnap.Progress = stt.OmniInstallProgress{
		Stage:           stt.OmniStageDownloadingRuntime,
		Target:          "voxt-v2.2.0",
		File:            "voxt-2.2.0-darwin-arm64.tar.gz",
		DownloadedBytes: 41 * 1024 * 1024,
		TotalBytes:      63 * 1024 * 1024,
		SpeedBPS:        14.2 * 1024 * 1024,
		Source:          "https://hf-mirror.com/releases/voxt-2.2.0-darwin-arm64.tar.gz",
	}
	tt2 := newTester(true, omni2)
	waitFor(t, tt2, "downloading ready", func() bool {
		return tt2.HasText("正在下载语音引擎...")
	})
	save("02-downloading-dark.png", tt2)

	// 3. Ready reused dark (with Advanced Settings expanded)
	omni3 := newFakeOmniService(true, true)
	omni3.status.State = stt.OmniStateRunning
	omni3.status.Running = true
	omni3.status.ModelID = "Qwen3-ASR-1.7B-4bit"
	omni3.status.PID = 51234
	omni3.status.Port = 54321
	tt3 := newTester(true, omni3)
	waitFor(t, tt3, "running ready", func() bool {
		return tt3.HasText("● 运行中") && tt3.HasText("高级设置") && tt3.HasText("使用中")
	})
	if err := tt3.Click("高级设置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt3, "advanced expanded", func() bool {
		return tt3.HasText("空闲自动释放内存") && tt3.HasText("下载线路") && tt3.HasText("引擎版本：v2.2.0") && !tt3.HasText("sglang-omni.log")
	})
	tt3.Scroll(mygoui.Point{X: 600, Y: 480}, 0, 900)
	save("03-ready-reused-dark.png", tt3)

	// 4. Circuit open light
	omni4 := newFakeOmniService(true, true)
	omni4.status.State = stt.OmniStateCircuitOpen
	omni4.status.CircuitOpen = true
	omni4.status.AutoAttempts = 3
	omni4.status.LastExitReason = "unexpected"
	omni4.status.LastError = "process aborted (SIGABRT)"
	tt4 := newTester(false, omni4)
	waitFor(t, tt4, "circuit open ready", func() bool {
		return tt4.HasText("● 已暂停") && tt4.HasText("重新启动") && tt4.HasText("原因：进程异常中止") && !tt4.HasText("SIGABRT") && !tt4.HasText("unexpected")
	})
	save("04-circuit-open-light.png", tt4)
}
