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

type fakeOMLXService struct {
	mu            sync.Mutex
	status        stt.OMLXStatus
	installCalls  int
	installRepo   string
	startCalls    int
	downloadRepos []string
	afterInstall  *stt.OMLXStatus
}

func (f *fakeOMLXService) Detect(_ context.Context, _, _ string) stt.OMLXStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakeOMLXService) StartServer(_ context.Context, _, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startCalls++
	f.status.Running = true
	return nil
}

func (f *fakeOMLXService) InstallAndConfigure(_ context.Context, _, _, defaultRepoID string, onProgress func(stt.OMLXProgress)) error {
	f.mu.Lock()
	f.installCalls++
	f.installRepo = defaultRepoID
	next := f.afterInstall
	f.mu.Unlock()
	if onProgress != nil {
		onProgress(stt.OMLXProgress{Stage: "download", Detail: "oMLX.dmg (50%)", Percent: 50})
	}
	if next != nil {
		f.mu.Lock()
		f.status = *next
		f.mu.Unlock()
	}
	return nil
}

func (f *fakeOMLXService) DownloadModel(_ context.Context, _, _, repoID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.downloadRepos = append(f.downloadRepos, repoID)
	return nil
}

func TestSettingsOMLXNotInstalledFlowAndAIPrompt(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.STT = domain.STTConfig{Provider: domain.STTAppleSpeech, RequireOnDevice: true}

	omlx := &fakeOMLXService{
		status: stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         false,
			Running:           false,
			BaseURL:           "http://127.0.0.1:8000/v1",
		},
		afterInstall: &stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         true,
			Running:           true,
			BaseURL:           "http://127.0.0.1:8000/v1",
			STTModels:         []stt.OMLXModelInfo{{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt"}},
			AllModels:         []stt.OMLXModelInfo{{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt"}},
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
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 900)

	// Apple Speech panel shows honest recommendation callout and allows 1-click switch to oMLX.
	waitFor(t, tt, "omlx recommendation button", func() bool {
		return tt.HasText("切换到本机 oMLX")
	})
	if err := tt.Click("切换到本机 oMLX"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "omlx setup install button", func() bool {
		return tt.HasText("下载官方包并自动安装配置")
	})

	// Copy AI Setup Prompt copies a concrete Chinese setup prompt with jundot/omlx and chosen model.
	if err := tt.Click("复制 AI 配置提示词"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "copied AI setup prompt", func() bool {
		clipMu.Lock()
		defer clipMu.Unlock()
		return len(clip) > 0 && strings.Contains(clip[len(clip)-1], "jundot/omlx") && strings.Contains(clip[len(clip)-1], "Qwen3-ASR-1.7B-4bit")
	})

	// Click 1-click installer runs InstallAndConfigure with default recommended repo.
	if err := tt.Click("下载官方包并自动安装配置"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "install triggered", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return omlx.installCalls == 1 && omlx.installRepo == "mlx-community/Qwen3-ASR-1.7B-4bit"
	})
	assertNoReactiveBugs(t, tt)
}

func TestSettingsOMLXRunningRecommendedAndOtherModels(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTOMLX,
		Model:    "Qwen3-ASR-1.7B-4bit",
	}

	omlx := &fakeOMLXService{
		status: stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         true,
			Running:           true,
			BaseURL:           "http://127.0.0.1:8000/v1",
			STTModels: []stt.OMLXModelInfo{
				{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt"},
				{ID: "SenseVoiceSmall", ModelType: "audio_stt"},
				{ID: "GLM-ASR-Nano-2512-8bit", ModelType: "audio_stt"},
			},
			AllModels: []stt.OMLXModelInfo{
				{ID: "Qwen3-ASR-1.7B-4bit", ModelType: "audio_stt"},
				{ID: "SenseVoiceSmall", ModelType: "audio_stt"},
				{ID: "GLM-ASR-Nano-2512-8bit", ModelType: "audio_stt"},
			},
		},
	}

	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.OMLX = omlx
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 1200)

	// Wait for Detect() to populate installed & downloadable models.
	waitFor(t, tt, "omlx connected status", func() bool {
		return tt.HasText("已连接本机 oMLX") && tt.HasText("下载并使用")
	})

	// Download missing recommended model Qwen3-ASR-0.6B-8bit.
	if err := tt.Click("Download Qwen3-ASR-0.6B-8bit"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "download started", func() bool {
		omlx.mu.Lock()
		defer omlx.mu.Unlock()
		return len(omlx.downloadRepos) == 1 && omlx.downloadRepos[0] == "mlx-community/Qwen3-ASR-0.6B-8bit"
	})

	// Switch to installed recommended model SenseVoiceSmall.
	if err := tt.Click("Use SenseVoiceSmall"); err != nil {
		t.Fatal(err)
	}
	// Save settings and verify SenseVoiceSmall was persisted with provider omlx.
	if err := tt.Click("Save Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "settings saved with omlx SenseVoiceSmall", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		if len(ctrl.updateSettingsCall) == 0 {
			return false
		}
		last := ctrl.updateSettingsCall[len(ctrl.updateSettingsCall)-1]
		return last.STT.Provider == domain.STTOMLX && last.STT.Model == "SenseVoiceSmall"
	})

	// Pick another non-recommended installed oMLX model via the other-models selector.
	if err := tt.Click("选择其他已安装 oMLX 模型"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("GLM-ASR-Nano-2512-8bit"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Save Settings"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "settings saved with other omlx model GLM-ASR-Nano-2512-8bit", func() bool {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		if len(ctrl.updateSettingsCall) < 2 {
			return false
		}
		last := ctrl.updateSettingsCall[len(ctrl.updateSettingsCall)-1]
		return last.STT.Provider == domain.STTOMLX && last.STT.Model == "GLM-ASR-Nano-2512-8bit"
	})
	assertNoReactiveBugs(t, tt)
}

func TestSettingsOMLXPortConflictAndLiveDownloadProgress(t *testing.T) {
	ctrl := newFakeController(true)
	ctrl.snap.Settings.Language = domain.LanguageChinese
	ctrl.snap.Settings.STT = domain.STTConfig{
		Provider: domain.STTOMLX,
		Model:    "Qwen3-ASR-1.7B-4bit",
	}

	// 1. Port conflict (non-oMLX app on port 8000) shows conflict warning AND keeps installer visible.
	omlx := &fakeOMLXService{
		status: stt.OMLXStatus{
			SupportedPlatform: true,
			Installed:         false,
			Running:           false,
			PortConflict:      true,
			BaseURL:           "http://127.0.0.1:8000/v1",
		},
	}
	opts := newTestOptions(ctrl, PageSettings, nil)
	opts.OMLX = omlx
	tt := mygoui.NewTester(NewMainView(ctrl, &i18n.Translator{}, opts), 980, 1200)

	waitFor(t, tt, "port conflict banner and installer button", func() bool {
		return tt.HasText("8000 端口被其他服务占用") && tt.HasText("下载官方包并自动安装配置")
	})

	// 2. When oMLX is running and download progress advances, UI re-renders live percentage & MB/s.
	eta := 22.0
	omlx.mu.Lock()
	omlx.status = stt.OMLXStatus{
		SupportedPlatform: true,
		Installed:         true,
		Running:           true,
		BaseURL:           "http://127.0.0.1:8001/v1",
		Downloads: []stt.OMLXDownloadTask{{
			TaskID:         "t1",
			RepoID:         "mlx-community/Qwen3-ASR-1.7B-4bit",
			Status:         "downloading",
			Progress:       48.6,
			DownloadedSize: 750 * 1024 * 1024,
			TotalSize:      1540 * 1024 * 1024,
			SpeedBPS:       60 * 1024 * 1024,
			ETASeconds:     &eta,
		}},
	}
	omlx.mu.Unlock()

	if err := tt.Click("重新检测"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "live download progress 49%", func() bool {
		return tt.HasText("下载中 49%") && tt.HasText("60.0 MB/s")
	})

	// Advance progress on same task count (len==1) and verify UI updates to 82%.
	omlx.mu.Lock()
	omlx.status.Downloads[0].Progress = 82.0
	omlx.status.Downloads[0].DownloadedSize = 1260 * 1024 * 1024
	omlx.mu.Unlock()
	if err := tt.Click("重新检测"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "live download progress 82%", func() bool {
		return tt.HasText("下载中 82%")
	})
	assertNoReactiveBugs(t, tt)
}
