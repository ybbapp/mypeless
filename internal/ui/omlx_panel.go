package ui

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/stt"
)

const (
	omlxModeManaged  = "managed"
	omlxModeExternal = "external"
	omlxHomepageURL  = "https://omlx.ai"
)

func openOMLXLearnMoreURL(s *appState) {
	if s != nil && s.opts.OpenExternalURL != nil {
		s.opts.OpenExternalURL(omlxHomepageURL)
		return
	}
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", omlxHomepageURL).Start()
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", omlxHomepageURL).Start()
	default:
		_ = exec.Command("xdg-open", omlxHomepageURL).Start()
	}
}

func effectiveOMLXMode(cfg domain.STTConfig) string {
	switch strings.ToLower(strings.TrimSpace(cfg.OMLXMode)) {
	case omlxModeExternal:
		return omlxModeExternal
	case omlxModeManaged:
		return omlxModeManaged
	}
	if strings.TrimSpace(cfg.BaseURL) != "" {
		return omlxModeExternal
	}
	return omlxModeManaged
}

func omlxFindModel(status stt.OMLXStatus, modelID string) (stt.OMLXModelInfo, bool) {
	want := strings.TrimSpace(modelID)
	if want == "" {
		return stt.OMLXModelInfo{}, false
	}
	for _, item := range status.AllModels {
		if strings.EqualFold(strings.TrimSpace(item.ID), want) {
			return item, true
		}
	}
	for _, item := range status.STTModels {
		if strings.EqualFold(strings.TrimSpace(item.ID), want) {
			return item, true
		}
	}
	return stt.OMLXModelInfo{}, false
}

func omlxModelInstalled(status stt.OMLXStatus, modelID string) bool {
	_, ok := omlxFindModel(status, modelID)
	return ok
}

func omlxOtherDownloadedModels(status stt.OMLXStatus, activeModel string) []stt.OMLXModelInfo {
	recommended := make(map[string]struct{}, 4)
	for _, rec := range stt.OMLXRecommendedModels() {
		recommended[strings.ToLower(strings.TrimSpace(rec.ID))] = struct{}{}
	}
	seen := make(map[string]struct{}, len(status.STTModels)+len(status.AllModels))
	var out []stt.OMLXModelInfo
	add := func(m stt.OMLXModelInfo, allowNonSTT bool) {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			return
		}
		key := strings.ToLower(id)
		if _, isRec := recommended[key]; isRec {
			return
		}
		if _, dup := seen[key]; dup {
			return
		}
		if !allowNonSTT && !strings.EqualFold(id, strings.TrimSpace(activeModel)) {
			switch strings.ToLower(strings.TrimSpace(m.ModelType)) {
			case "llm", "vlm", "embedding", "reranker", "tts":
				return
			}
		}
		seen[key] = struct{}{}
		out = append(out, m)
	}
	for _, m := range status.STTModels {
		add(m, true)
	}
	for _, m := range status.AllModels {
		add(m, false)
	}
	return out
}

func omlxCustomDownloads(status stt.OMLXStatus) []stt.OMLXDownloadTask {
	recommendedRepos := make(map[string]struct{}, 4)
	for _, rec := range stt.OMLXRecommendedModels() {
		recommendedRepos[strings.ToLower(strings.TrimSpace(rec.RepoID))] = struct{}{}
	}
	var out []stt.OMLXDownloadTask
	for _, task := range status.Downloads {
		repo := strings.ToLower(strings.TrimSpace(task.RepoID))
		if repo == "" {
			continue
		}
		if _, isRec := recommendedRepos[repo]; isRec {
			continue
		}
		if isActiveOMLXDownload(task.Status) || strings.EqualFold(strings.TrimSpace(task.Status), "failed") {
			out = append(out, task)
		}
	}
	return out
}

func omlxDownloadForRepo(status stt.OMLXStatus, repoID string) (stt.OMLXDownloadTask, bool) {
	var best stt.OMLXDownloadTask
	found := false
	for _, task := range status.Downloads {
		if !strings.EqualFold(strings.TrimSpace(task.RepoID), strings.TrimSpace(repoID)) {
			continue
		}
		if !found || isActiveOMLXDownload(task.Status) {
			best = task
			found = true
		}
	}
	return best, found
}

func isActiveOMLXDownload(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "downloading", "pending", "queued", "retrying":
		return true
	default:
		return false
	}
}

func hasAnyActiveOMLXDownload(status stt.OMLXStatus) bool {
	for _, task := range status.Downloads {
		if isActiveOMLXDownload(task.Status) {
			return true
		}
	}
	return false
}

func omlxModelsFingerprint(models []stt.OMLXModelInfo) string {
	if len(models) == 0 {
		return ""
	}
	var b strings.Builder
	for _, m := range models {
		fmt.Fprintf(&b, "%s:%s:%v:%d;", m.ID, m.ModelType, m.Loaded, m.SizeBytes)
	}
	return b.String()
}

func omlxDownloadsFingerprint(status stt.OMLXStatus) string {
	if len(status.Downloads) == 0 {
		return ""
	}
	var b strings.Builder
	for _, task := range status.Downloads {
		fmt.Fprintf(&b, "%s:%s:%s:%.1f:%d:%d:%.0f:%s;",
			task.TaskID, task.RepoID, task.Status, task.Progress, task.DownloadedSize, task.TotalSize, task.SpeedBPS, task.Error)
	}
	return b.String()
}

func formatOMLXDownloadDetail(tr *i18n.Translator, lang domain.Language, task stt.OMLXDownloadTask) string {
	status := strings.ToLower(strings.TrimSpace(task.Status))
	if status == "pending" || status == "queued" {
		return t(tr, lang, "settings.omlx.queuedDownload")
	}
	var parts []string
	parts = append(parts, fmt.Sprintf("%.0f%%", task.Progress))
	if task.TotalSize > 0 {
		doneMB := float64(task.DownloadedSize) / (1024 * 1024)
		totalMB := float64(task.TotalSize) / (1024 * 1024)
		parts = append(parts, fmt.Sprintf("%.0f / %.0f MB", doneMB, totalMB))
	}
	if task.SpeedBPS > 1024 {
		parts = append(parts, fmt.Sprintf("%.1f MB/s", task.SpeedBPS/(1024*1024)))
	}
	if task.ETASeconds != nil && *task.ETASeconds > 0 {
		secs := int(*task.ETASeconds)
		if secs >= 60 {
			parts = append(parts, fmt.Sprintf("~%dm%ds", secs/60, secs%60))
		} else {
			parts = append(parts, fmt.Sprintf("~%ds", secs))
		}
	}
	return strings.Join(parts, " · ")
}

func formatOMLXByteSize(bytes int64) string {
	if bytes <= 0 {
		return ""
	}
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	if bytes >= gb {
		val := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", float64(bytes)/float64(gb)), "0"), ".")
		return val + " GB"
	}
	if bytes >= mb {
		return fmt.Sprintf("%.0f MB", float64(bytes)/float64(mb))
	}
	return fmt.Sprintf("%.0f KB", float64(bytes)/float64(kb))
}

func maskOMLXKey(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return "—"
	}
	if len(trimmed) <= 8 {
		return "••••••••"
	}
	return "••••••••" + trimmed[len(trimmed)-4:]
}

func isNonLoopbackURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		u, err = url.Parse("http://" + trimmed)
		if err != nil || u.Host == "" {
			return false
		}
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return false
	}
	return true
}

func expandHomeDir(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "~" || strings.HasPrefix(trimmed, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if trimmed == "~" {
				return home
			}
			return filepath.Join(home, strings.TrimPrefix(trimmed, "~/"))
		}
	}
	return trimmed
}

func repoForOMLXModel(modelID string) string {
	for _, rec := range stt.OMLXRecommendedModels() {
		if strings.EqualFold(rec.ID, strings.TrimSpace(modelID)) {
			return rec.RepoID
		}
	}
	trimmed := strings.TrimSpace(modelID)
	if trimmed == "" {
		return "mlx-community/Qwen3-ASR-1.7B-4bit"
	}
	if strings.Contains(trimmed, "/") {
		return trimmed
	}
	return "mlx-community/" + trimmed
}

func modelIDFromInput(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if idx := strings.LastIndex(trimmed, "/"); idx >= 0 && idx+1 < len(trimmed) {
		return strings.TrimSpace(trimmed[idx+1:])
	}
	return trimmed
}

func omlxManagedURLForPort(port int) string {
	if port <= 0 {
		return ""
	}
	return fmt.Sprintf("http://127.0.0.1:%d/v1", port)
}

// renderOMLXRecommendationCallout explains honestly why local oMLX is recommended
// alongside Apple Speech (privacy + local Apple Silicon compute + benchmark results)
// and offers a one-click switch.
func renderOMLXRecommendationCallout(s *appState, lang domain.Language, onSwitch func()) {
	detectedRunning := mygoui.NewSignal(false)
	detectedChecked := mygoui.NewSignal(false)
	if s.opts.OMLX != nil {
		s.runAsync(func() {
			st := s.opts.OMLX.Detect(s.ctx, "", "stt.omlx")
			s.post(func() {
				detectedRunning.Set(st.Running || st.ManagedRunning || st.SystemOMLXDetected)
				detectedChecked.Set(true)
			})
		})
	}

	mygoui.Column().Style(
		style.Padding(10, 12),
		style.Radius(8),
		style.BorderWidth(1),
		style.Dynamic(func() style.Attr {
			tk := TokensFor(mygoui.Current().Theme().Dark)
			return style.Of(style.Background(tk.AccentSoft), style.BorderColor(tk.Accent.Alpha(0.28)))
		}),
		style.Gap(6),
	).Children(func() {
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.omlx.recommendTitle")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
				mygoui.Show(func() bool { return detectedChecked.Get() && detectedRunning.Get() }, func() {
					statusBadge(t(s.tr, lang, "settings.omlx.detectedBadge"), toneSuccess)
				})
			})
			mygoui.PrimaryButton(t(s.tr, lang, "settings.omlx.switchButton")).Label(t(s.tr, lang, "settings.omlx.switchButton")).OnClick(onSwitch)
		})
		mygoui.Text(t(s.tr, lang, "settings.omlx.recommendReason")).Style(mutedTextStyle)
	})
}

// renderOMLXPanel renders the dual-mode oMLX panel:
//   - Mypeless Managed mode: system oMLX.app install guide, managed server start/stop/restart,
//     private managed config form (port, shared model dir, API key, HF mirror, HTTP proxy, idle timeout, auto-start).
//   - Connect Existing oMLX mode: Host (Base URL), Keychain API Key, read-only ~/.omlx import, port conflict guidance.
//   - Full in-app model & download manager shared across both modes.
func renderOMLXPanel(
	s *appState,
	lang domain.Language,
	sttBaseURLSig *mygoui.Signal[string],
	sttKeyInput *mygoui.Signal[string],
	hasSTTKey *mygoui.Signal[bool],
	sttTestMsg *mygoui.Signal[string],
	sttTestOk *mygoui.Signal[bool],
	checkSTTKey func(domain.STTProvider, string),
	compact bool,
) {
	panelCtx, panelCancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(panelCancel)

	clearTestStatus := func() {
		if sttTestMsg != nil && sttTestMsg.Peek() != "" {
			sttTestMsg.Set("")
		}
	}

	initDraft := s.settingsDraft.Peek().STT
	initMode := effectiveOMLXMode(initDraft)
	initModeIdx := 0
	if initMode == omlxModeExternal {
		initModeIdx = 1
	}
	modeIdxSig := mygoui.NewSignal(initModeIdx)
	lastExternalBaseURL := ""
	if initMode == omlxModeExternal {
		lastExternalBaseURL = strings.TrimSpace(initDraft.BaseURL)
	}

	initStatus := stt.OMLXStatus{SupportedPlatform: true}
	statusSig := mygoui.NewSignal(&initStatus)
	getStatus := func() stt.OMLXStatus {
		if ptr := statusSig.Get(); ptr != nil {
			return *ptr
		}
		return stt.OMLXStatus{}
	}
	peekStatus := func() stt.OMLXStatus {
		if ptr := statusSig.Peek(); ptr != nil {
			return *ptr
		}
		return stt.OMLXStatus{}
	}
	setStatus := func(st stt.OMLXStatus) {
		cp := st
		statusSig.Set(&cp)
	}

	checkingSig := mygoui.NewSignal(s.opts.OMLX != nil)
	busySig := mygoui.NewSignal(false)
	modelActionBusySig := mygoui.NewSignal("")
	progressTextSig := mygoui.NewSignal("")
	progressPctSig := mygoui.NewSignal(-1.0)
	pendingRepoSig := mygoui.NewSignal("")
	actionErrSig := mygoui.NewSignal("")
	pollingSig := mygoui.NewSignal(false)

	// Managed configuration form state
	var loadedManagedCfg stt.OMLXManagedConfig
	if s.opts.OMLX != nil {
		loadedManagedCfg = s.opts.OMLX.ManagedConfig()
	}
	formatPort := func(port int) string {
		if port <= 0 {
			return "18765"
		}
		return strconv.Itoa(port)
	}
	formatIdle := func(mc stt.OMLXManagedConfig) string {
		if mc.Port == 0 && mc.APIKey == "" && mc.ModelDir == "" && mc.IdleTimeoutSeconds == 0 {
			return "60"
		}
		return strconv.Itoa(mc.IdleTimeoutSeconds)
	}

	managedPortSig := mygoui.NewSignal(formatPort(loadedManagedCfg.Port))
	managedModelDirSig := mygoui.NewSignal(loadedManagedCfg.ModelDir)
	managedAPIKeySig := mygoui.NewSignal(loadedManagedCfg.APIKey)
	showManagedKeySig := mygoui.NewSignal(false)
	managedHFEndpointSig := mygoui.NewSignal(loadedManagedCfg.HFEndpoint)
	managedHTTPProxySig := mygoui.NewSignal(loadedManagedCfg.HTTPProxy)
	managedIdleTimeoutSig := mygoui.NewSignal(formatIdle(loadedManagedCfg))
	managedAutoStartSig := mygoui.NewSignal(loadedManagedCfg.AutoStart)
	managedCfgDirtySig := mygoui.NewSignal(false)

	syncManagedDirty := func() {
		dirty := strings.TrimSpace(managedPortSig.Peek()) != formatPort(loadedManagedCfg.Port) ||
			strings.TrimSpace(managedModelDirSig.Peek()) != strings.TrimSpace(loadedManagedCfg.ModelDir) ||
			strings.TrimSpace(managedHFEndpointSig.Peek()) != strings.TrimSpace(loadedManagedCfg.HFEndpoint) ||
			strings.TrimSpace(managedHTTPProxySig.Peek()) != strings.TrimSpace(loadedManagedCfg.HTTPProxy) ||
			strings.TrimSpace(managedIdleTimeoutSig.Peek()) != formatIdle(loadedManagedCfg) ||
			managedAutoStartSig.Peek() != loadedManagedCfg.AutoStart
		managedCfgDirtySig.Set(dirty)
	}
	applyManagedConfigToForm := func(mc stt.OMLXManagedConfig) {
		loadedManagedCfg = mc
		if p := formatPort(mc.Port); managedPortSig.Peek() != p {
			managedPortSig.Set(p)
		}
		if managedModelDirSig.Peek() != mc.ModelDir {
			managedModelDirSig.Set(mc.ModelDir)
		}
		if managedAPIKeySig.Peek() != mc.APIKey {
			managedAPIKeySig.Set(mc.APIKey)
		}
		if managedHFEndpointSig.Peek() != mc.HFEndpoint {
			managedHFEndpointSig.Set(mc.HFEndpoint)
		}
		if managedHTTPProxySig.Peek() != mc.HTTPProxy {
			managedHTTPProxySig.Set(mc.HTTPProxy)
		}
		if idle := formatIdle(mc); managedIdleTimeoutSig.Peek() != idle {
			managedIdleTimeoutSig.Set(idle)
		}
		if managedAutoStartSig.Peek() != mc.AutoStart {
			managedAutoStartSig.Set(mc.AutoStart)
		}
		managedCfgDirtySig.Set(false)
	}

	watchChange(managedPortSig.Get, func(string) { syncManagedDirty() })
	watchChange(managedModelDirSig.Get, func(string) { syncManagedDirty() })
	watchChange(managedHFEndpointSig.Get, func(string) { syncManagedDirty() })
	watchChange(managedHTTPProxySig.Get, func(string) { syncManagedDirty() })
	watchChange(managedIdleTimeoutSig.Get, func(string) { syncManagedDirty() })
	watchChange(managedAutoStartSig.Get, func(bool) { syncManagedDirty() })

	curModel := strings.TrimSpace(initDraft.Model)
	if curModel == "" {
		curModel = sttDefaultModel(domain.STTOMLX)
	}
	customModelSig := mygoui.NewSignal(curModel)
	watchChange(customModelSig.Get, func(val string) {
		trimmed := strings.TrimSpace(val)
		if trimmed == "" || trimmed == strings.TrimSpace(s.settingsDraft.Peek().STT.Model) {
			return
		}
		s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
			c.STT.Model = trimmed
			return c
		})
		s.settingsDirty.Set(true)
		clearTestStatus()
	})

	activeEndpointFor := func(mode, draftURL string, st stt.OMLXStatus) string {
		if mode == omlxModeManaged {
			if u := strings.TrimSpace(st.ManagedBaseURL); u != "" {
				return u
			}
			if u := omlxManagedURLForPort(st.ManagedConfig.Port); u != "" {
				return u
			}
			if u := omlxManagedURLForPort(loadedManagedCfg.Port); u != "" {
				return u
			}
			return strings.TrimSpace(st.BaseURL)
		}
		if u := strings.TrimSpace(draftURL); u != "" {
			return u
		}
		return strings.TrimSpace(st.BaseURL)
	}

	isModeRunning := func(mode string, st stt.OMLXStatus) bool {
		if mode == omlxModeManaged {
			return st.ManagedRunning
		}
		return st.Running
	}

	persistOMLXSettings := func(next domain.Settings, successToast string) {
		s.settingsDraft.Set(next)
		s.settingsDirty.Set(true)
		if compact || s.ctrl == nil {
			return
		}
		s.updateSettingsWithError(next, func() {
			if successToast != "" {
				s.toast(successToast)
			}
		}, nil)
	}

	buildNormalizedSettings := func(modelID string) domain.Settings {
		next := s.settingsDraft.Peek()
		next.STT.Provider = domain.STTOMLX
		mode := effectiveOMLXMode(next.STT)
		next.STT.OMLXMode = mode
		if mode == omlxModeManaged {
			next.STT.BaseURL = ""
		}
		if strings.TrimSpace(next.STT.CredentialKey) == "" {
			next.STT.CredentialKey = "stt.omlx"
		}
		if strings.TrimSpace(modelID) != "" {
			next.STT.Model = strings.TrimSpace(modelID)
		} else if strings.TrimSpace(next.STT.Model) == "" {
			next.STT.Model = sttDefaultModel(domain.STTOMLX)
		}
		return next
	}

	selectModelDraft := func(modelID string) {
		modelID = strings.TrimSpace(modelID)
		if modelID == "" {
			return
		}
		clearTestStatus()
		next := buildNormalizedSettings(modelID)
		s.settingsDraft.Set(next)
		customModelSig.Set(modelID)
		s.settingsDirty.Set(true)
	}

	selectAndSaveModel := func(modelID string) {
		modelID = strings.TrimSpace(modelID)
		if modelID == "" {
			return
		}
		clearTestStatus()
		next := buildNormalizedSettings(modelID)
		s.settingsDraft.Set(next)
		customModelSig.Set(modelID)
		persistOMLXSettings(next, t(s.tr, lang, "settings.omlx.modelApplied", modelID))
	}

	var startPollDownloads func()
	fetchStatus := func() {
		if s.opts.OMLX == nil {
			return
		}
		cfg := s.settingsDraft.Peek().STT
		mode := effectiveOMLXMode(cfg)
		credKey := cfg.CredentialKey
		if credKey == "" {
			credKey = "stt.omlx"
		}
		prevSt := peekStatus()
		detectBaseURL := activeEndpointFor(mode, cfg.BaseURL, prevSt)
		s.runAsync(func() {
			if mode == omlxModeManaged && detectBaseURL == "" {
				if mc := s.opts.OMLX.ManagedConfig(); mc.Port > 0 {
					detectBaseURL = omlxManagedURLForPort(mc.Port)
				}
			}
			st := s.opts.OMLX.Detect(s.ctx, detectBaseURL, credKey)
			s.post(func() {
				if panelCtx.Err() != nil {
					return
				}
				setStatus(st)
				checkingSig.Set(false)
				if !managedCfgDirtySig.Peek() && (st.ManagedConfig.Port > 0 || st.ManagedConfig.APIKey != "" || st.ManagedConfig.ModelDir != "") {
					applyManagedConfigToForm(st.ManagedConfig)
				}
				running := isModeRunning(effectiveOMLXMode(s.settingsDraft.Peek().STT), st)
				if pending := pendingRepoSig.Peek(); pending != "" {
					if _, ok := omlxDownloadForRepo(st, pending); ok || !running {
						pendingRepoSig.Set("")
					}
				}
				if running && hasAnyActiveOMLXDownload(st) {
					startPollDownloads()
				}
			})
		})
	}

	refreshStatus := func() {
		clearTestStatus()
		if s.opts.OMLX == nil {
			checkingSig.Set(false)
			return
		}
		checkingSig.Set(true)
		fetchStatus()
	}

	startPollDownloads = func() {
		if pollingSig.Peek() || s.opts.OMLX == nil {
			return
		}
		pollingSig.Set(true)
		s.runAsync(func() {
			defer s.post(func() {
				if panelCtx.Err() == nil {
					pollingSig.Set(false)
				}
			})
			ticker := time.NewTicker(1 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-panelCtx.Done():
					return
				case <-ticker.C:
					cfg := s.settingsDraft.Peek().STT
					if cfg.Provider != domain.STTOMLX {
						return
					}
					mode := effectiveOMLXMode(cfg)
					credKey := cfg.CredentialKey
					if credKey == "" {
						credKey = "stt.omlx"
					}
					detectURL := activeEndpointFor(mode, cfg.BaseURL, peekStatus())
					if mode == omlxModeManaged && detectURL == "" {
						if mc := s.opts.OMLX.ManagedConfig(); mc.Port > 0 {
							detectURL = omlxManagedURLForPort(mc.Port)
						}
					}
					st := s.opts.OMLX.Detect(panelCtx, detectURL, credKey)
					if panelCtx.Err() != nil {
						return
					}
					s.post(func() {
						if panelCtx.Err() != nil {
							return
						}
						setStatus(st)
						if pending := pendingRepoSig.Peek(); pending != "" {
							if _, ok := omlxDownloadForRepo(st, pending); ok {
								pendingRepoSig.Set("")
							}
						}
					})
					running := isModeRunning(mode, st)
					if !running || (!hasAnyActiveOMLXDownload(st) && pendingRepoSig.Peek() == "") {
						return
					}
				}
			}
		})
	}

	switchMode := func(targetMode string, overrideExternalURL *string) {
		clearTestStatus()
		actionErrSig.Set("")
		if targetMode == omlxModeManaged {
			if sttBaseURLSig != nil {
				if cur := strings.TrimSpace(sttBaseURLSig.Peek()); cur != "" {
					lastExternalBaseURL = cur
				}
			}
			s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
				c.STT.Provider = domain.STTOMLX
				c.STT.OMLXMode = omlxModeManaged
				c.STT.BaseURL = ""
				if c.STT.CredentialKey == "" {
					c.STT.CredentialKey = "stt.omlx"
				}
				return c
			})
			if sttBaseURLSig != nil && sttBaseURLSig.Peek() != "" {
				sttBaseURLSig.Set("")
			}
			if modeIdxSig.Peek() != 0 {
				modeIdxSig.Set(0)
			}
		} else {
			nextURL := lastExternalBaseURL
			if overrideExternalURL != nil {
				nextURL = strings.TrimSpace(*overrideExternalURL)
				lastExternalBaseURL = nextURL
			}
			s.settingsDraft.Update(func(c domain.Settings) domain.Settings {
				c.STT.Provider = domain.STTOMLX
				c.STT.OMLXMode = omlxModeExternal
				c.STT.BaseURL = nextURL
				if c.STT.CredentialKey == "" {
					c.STT.CredentialKey = "stt.omlx"
				}
				return c
			})
			if sttBaseURLSig != nil && sttBaseURLSig.Peek() != nextURL {
				sttBaseURLSig.Set(nextURL)
			}
			if modeIdxSig.Peek() != 1 {
				modeIdxSig.Set(1)
			}
		}
		s.settingsDirty.Set(true)
		refreshStatus()
	}

	watchChange(modeIdxSig.Get, func(idx int) {
		targetMode := omlxModeManaged
		if idx == 1 {
			targetMode = omlxModeExternal
		}
		if targetMode == effectiveOMLXMode(s.settingsDraft.Peek().STT) {
			return
		}
		switchMode(targetMode, nil)
	})

	importSystemConfig := func(switchToExternalAndSave bool) {
		if s.opts.OMLX == nil || busySig.Peek() {
			return
		}
		clearTestStatus()
		actionErrSig.Set("")
		busySig.Set(true)
		s.runAsync(func() {
			baseURL, apiKey, err := s.opts.OMLX.ImportSystemOMLX(s.ctx)
			var credErr error
			if err == nil && strings.TrimSpace(apiKey) != "" && s.ctrl != nil {
				credErr = s.ctrl.SetCredential(s.ctx, "stt.omlx", []byte(strings.TrimSpace(apiKey)))
			}
			s.post(func() {
				if panelCtx.Err() != nil {
					return
				}
				busySig.Set(false)
				if err != nil {
					actionErrSig.Set(err.Error())
					s.toastError(t(s.tr, lang, "settings.omlx.importSystemFailed", err.Error()))
					return
				}
				if credErr != nil {
					s.toastError(t(s.tr, lang, "settings.credentialSaveFailed", credErr.Error()))
				} else if strings.TrimSpace(apiKey) != "" {
					if s.ctrl != nil {
						if hasSTTKey != nil {
							hasSTTKey.Set(true)
						}
						if sttKeyInput != nil {
							sttKeyInput.Set("")
						}
					} else if sttKeyInput != nil {
						sttKeyInput.Set(strings.TrimSpace(apiKey))
					}
				}
				baseURL = strings.TrimSpace(baseURL)
				lastExternalBaseURL = baseURL
				next := s.settingsDraft.Peek()
				next.STT.Provider = domain.STTOMLX
				next.STT.OMLXMode = omlxModeExternal
				next.STT.BaseURL = baseURL
				if next.STT.CredentialKey == "" {
					next.STT.CredentialKey = "stt.omlx"
				}
				if next.STT.Model == "" {
					next.STT.Model = sttDefaultModel(domain.STTOMLX)
				}
				s.settingsDraft.Set(next)
				if sttBaseURLSig != nil && sttBaseURLSig.Peek() != baseURL {
					sttBaseURLSig.Set(baseURL)
				}
				if modeIdxSig.Peek() != 1 {
					modeIdxSig.Set(1)
				}
				if switchToExternalAndSave {
					persistOMLXSettings(next, t(s.tr, lang, "settings.omlx.importedSystemToast"))
				} else {
					s.settingsDirty.Set(true)
					s.toast(t(s.tr, lang, "settings.omlx.importedSystemToast"))
				}
				refreshStatus()
			})
		})
	}

	triggerDownload := func(modelID, repoID, displayName string) {
		selectModelDraft(modelID)
		if s.opts.OMLX == nil {
			return
		}
		cfg := s.settingsDraft.Peek().STT
		mode := effectiveOMLXMode(cfg)
		st := peekStatus()
		if !isModeRunning(mode, st) {
			return
		}
		actionErrSig.Set("")
		clearTestStatus()
		pendingRepoSig.Set(repoID)
		credKey := cfg.CredentialKey
		if credKey == "" {
			credKey = "stt.omlx"
		}
		endpoint := activeEndpointFor(mode, cfg.BaseURL, st)
		s.runAsync(func() {
			err := s.opts.OMLX.DownloadModel(s.ctx, endpoint, credKey, repoID)
			s.post(func() {
				if panelCtx.Err() != nil {
					return
				}
				if err != nil {
					pendingRepoSig.Set("")
					actionErrSig.Set(err.Error())
					s.toastError(err.Error())
					return
				}
				s.toast(t(s.tr, lang, "settings.omlx.downloadStarted", displayName))
				fetchStatus()
				startPollDownloads()
			})
		})
	}

	triggerCancelDownload := func(taskID string) {
		if s.opts.OMLX == nil || strings.TrimSpace(taskID) == "" || modelActionBusySig.Peek() != "" {
			return
		}
		cfg := s.settingsDraft.Peek().STT
		mode := effectiveOMLXMode(cfg)
		st := peekStatus()
		credKey := cfg.CredentialKey
		if credKey == "" {
			credKey = "stt.omlx"
		}
		endpoint := activeEndpointFor(mode, cfg.BaseURL, st)
		actionErrSig.Set("")
		modelActionBusySig.Set("cancel:" + taskID)
		s.runAsync(func() {
			err := s.opts.OMLX.CancelDownload(s.ctx, endpoint, credKey, taskID)
			s.post(func() {
				if panelCtx.Err() != nil {
					return
				}
				modelActionBusySig.Set("")
				if err != nil {
					actionErrSig.Set(err.Error())
					s.toastError(err.Error())
					return
				}
				pendingRepoSig.Set("")
				s.toast(t(s.tr, lang, "settings.omlx.downloadCancelled"))
				fetchStatus()
			})
		})
	}

	triggerRetryDownload := func(task stt.OMLXDownloadTask, modelID, repoID, displayName string) {
		if s.opts.OMLX == nil || modelActionBusySig.Peek() != "" {
			return
		}
		if strings.TrimSpace(task.TaskID) == "" {
			triggerDownload(modelID, repoID, displayName)
			return
		}
		cfg := s.settingsDraft.Peek().STT
		mode := effectiveOMLXMode(cfg)
		st := peekStatus()
		if !isModeRunning(mode, st) {
			return
		}
		credKey := cfg.CredentialKey
		if credKey == "" {
			credKey = "stt.omlx"
		}
		endpoint := activeEndpointFor(mode, cfg.BaseURL, st)
		actionErrSig.Set("")
		clearTestStatus()
		pendingRepoSig.Set(repoID)
		modelActionBusySig.Set("retry:" + task.TaskID)
		s.runAsync(func() {
			err := s.opts.OMLX.RetryDownload(s.ctx, endpoint, credKey, task.TaskID)
			s.post(func() {
				if panelCtx.Err() != nil {
					return
				}
				modelActionBusySig.Set("")
				if err != nil {
					pendingRepoSig.Set("")
					actionErrSig.Set(err.Error())
					s.toastError(err.Error())
					return
				}
				s.toast(t(s.tr, lang, "settings.omlx.downloadStarted", displayName))
				fetchStatus()
				startPollDownloads()
			})
		})
	}

	triggerUnloadModel := func(modelID string) {
		if s.opts.OMLX == nil || strings.TrimSpace(modelID) == "" || modelActionBusySig.Peek() != "" {
			return
		}
		cfg := s.settingsDraft.Peek().STT
		mode := effectiveOMLXMode(cfg)
		st := peekStatus()
		credKey := cfg.CredentialKey
		if credKey == "" {
			credKey = "stt.omlx"
		}
		endpoint := activeEndpointFor(mode, cfg.BaseURL, st)
		actionErrSig.Set("")
		modelActionBusySig.Set("unload:" + modelID)
		s.runAsync(func() {
			err := s.opts.OMLX.UnloadModel(s.ctx, endpoint, credKey, modelID)
			s.post(func() {
				if panelCtx.Err() != nil {
					return
				}
				modelActionBusySig.Set("")
				if err != nil {
					actionErrSig.Set(err.Error())
					s.toastError(err.Error())
					return
				}
				s.toast(t(s.tr, lang, "settings.omlx.modelUnloaded", modelID))
				fetchStatus()
			})
		})
	}

	triggerDeleteModel := func(modelID string) {
		if s.opts.OMLX == nil || strings.TrimSpace(modelID) == "" || modelActionBusySig.Peek() != "" {
			return
		}
		cfg := s.settingsDraft.Peek().STT
		mode := effectiveOMLXMode(cfg)
		st := peekStatus()
		credKey := cfg.CredentialKey
		if credKey == "" {
			credKey = "stt.omlx"
		}
		endpoint := activeEndpointFor(mode, cfg.BaseURL, st)
		actionErrSig.Set("")
		clearTestStatus()
		modelActionBusySig.Set("delete:" + modelID)
		s.runAsync(func() {
			err := s.opts.OMLX.DeleteModel(s.ctx, endpoint, credKey, modelID)
			s.post(func() {
				if panelCtx.Err() != nil {
					return
				}
				modelActionBusySig.Set("")
				if err != nil {
					actionErrSig.Set(err.Error())
					s.toastError(err.Error())
					return
				}
				s.toast(t(s.tr, lang, "settings.omlx.modelDeleted", modelID))
				fetchStatus()
			})
		})
	}

	startManaged := func() {
		if busySig.Peek() || s.opts.OMLX == nil {
			return
		}
		clearTestStatus()
		busySig.Set(true)
		actionErrSig.Set("")
		progressPctSig.Set(30)
		progressTextSig.Set(t(s.tr, lang, "settings.omlx.startingServer"))
		s.runAsync(func() {
			mc, err := s.opts.OMLX.StartManagedServer(s.ctx)
			s.post(func() {
				if panelCtx.Err() != nil {
					return
				}
				busySig.Set(false)
				progressTextSig.Set("")
				progressPctSig.Set(-1)
				if err != nil {
					actionErrSig.Set(err.Error())
					s.toastError(err.Error())
					return
				}
				if mc.Port > 0 || mc.APIKey != "" || mc.ModelDir != "" {
					applyManagedConfigToForm(mc)
				}
				next := buildNormalizedSettings("")
				next.STT.OMLXMode = omlxModeManaged
				next.STT.BaseURL = ""
				persistOMLXSettings(next, t(s.tr, lang, "settings.omlx.serverStarted"))
				fetchStatus()
			})
		})
	}

	stopManaged := func() {
		if busySig.Peek() || s.opts.OMLX == nil {
			return
		}
		clearTestStatus()
		busySig.Set(true)
		actionErrSig.Set("")
		progressPctSig.Set(45)
		progressTextSig.Set(t(s.tr, lang, "settings.omlx.stoppingServer"))
		s.runAsync(func() {
			err := s.opts.OMLX.StopManagedServer(s.ctx)
			s.post(func() {
				if panelCtx.Err() != nil {
					return
				}
				busySig.Set(false)
				progressTextSig.Set("")
				progressPctSig.Set(-1)
				if err != nil {
					actionErrSig.Set(err.Error())
					s.toastError(err.Error())
					return
				}
				s.toast(t(s.tr, lang, "settings.omlx.serverStopped"))
				fetchStatus()
			})
		})
	}

	restartManaged := func() {
		if busySig.Peek() || s.opts.OMLX == nil {
			return
		}
		clearTestStatus()
		busySig.Set(true)
		actionErrSig.Set("")
		progressPctSig.Set(40)
		progressTextSig.Set(t(s.tr, lang, "settings.omlx.restartingServer"))
		s.runAsync(func() {
			mc, err := s.opts.OMLX.RestartManagedServer(s.ctx)
			s.post(func() {
				if panelCtx.Err() != nil {
					return
				}
				busySig.Set(false)
				progressTextSig.Set("")
				progressPctSig.Set(-1)
				if err != nil {
					actionErrSig.Set(err.Error())
					s.toastError(err.Error())
					return
				}
				if mc.Port > 0 || mc.APIKey != "" || mc.ModelDir != "" {
					applyManagedConfigToForm(mc)
				}
				s.toast(t(s.tr, lang, "settings.omlx.serverRestarted"))
				fetchStatus()
			})
		})
	}

	installSystemAndStart := func() {
		if busySig.Peek() || s.opts.OMLX == nil {
			return
		}
		clearTestStatus()
		busySig.Set(true)
		actionErrSig.Set("")
		progressPctSig.Set(2)
		progressTextSig.Set(t(s.tr, lang, "settings.omlx.installing"))
		s.runAsync(func() {
			err := s.opts.OMLX.InstallSystemOMLX(s.ctx, func(p stt.OMLXProgress) {
				s.post(func() {
					if panelCtx.Err() != nil {
						return
					}
					if p.Detail != "" {
						progressTextSig.Set(p.Detail)
					}
					if p.Percent >= 0 {
						progressPctSig.Set(p.Percent)
					}
				})
			})
			var mc stt.OMLXManagedConfig
			if err == nil {
				s.post(func() {
					if panelCtx.Err() != nil {
						return
					}
					progressTextSig.Set(t(s.tr, lang, "settings.omlx.startingServer"))
					progressPctSig.Set(92)
				})
				mc, err = s.opts.OMLX.StartManagedServer(s.ctx)
			}
			s.post(func() {
				if panelCtx.Err() != nil {
					return
				}
				busySig.Set(false)
				progressTextSig.Set("")
				progressPctSig.Set(-1)
				if err != nil {
					actionErrSig.Set(err.Error())
					s.toastError(t(s.tr, lang, "settings.omlx.installFailed", err.Error()))
					return
				}
				if mc.Port > 0 || mc.APIKey != "" || mc.ModelDir != "" {
					applyManagedConfigToForm(mc)
				}
				next := buildNormalizedSettings("")
				next.STT.OMLXMode = omlxModeManaged
				next.STT.BaseURL = ""
				persistOMLXSettings(next, t(s.tr, lang, "settings.omlx.installSuccess"))
				fetchStatus()
			})
		})
	}

	saveManagedConfig := func() {
		if busySig.Peek() || s.opts.OMLX == nil {
			return
		}
		port, err := strconv.Atoi(strings.TrimSpace(managedPortSig.Peek()))
		if err != nil || port < 1 || port > 65535 {
			msg := t(s.tr, lang, "settings.omlx.managedPortInvalid")
			actionErrSig.Set(msg)
			s.toastError(msg)
			return
		}
		idleTimeout, err := strconv.Atoi(strings.TrimSpace(managedIdleTimeoutSig.Peek()))
		if err != nil || idleTimeout < 0 {
			msg := t(s.tr, lang, "settings.omlx.managedIdleTimeoutInvalid")
			actionErrSig.Set(msg)
			s.toastError(msg)
			return
		}
		modelDir := expandHomeDir(managedModelDirSig.Peek())
		if modelDir == "" || !filepath.IsAbs(modelDir) {
			msg := t(s.tr, lang, "settings.omlx.managedModelDirInvalid")
			actionErrSig.Set(msg)
			s.toastError(msg)
			return
		}
		apiKey := strings.TrimSpace(managedAPIKeySig.Peek())
		if apiKey == "" {
			apiKey = strings.TrimSpace(loadedManagedCfg.APIKey)
		}
		cfgToSave := stt.OMLXManagedConfig{
			Port:               port,
			APIKey:             apiKey,
			ModelDir:           modelDir,
			HFEndpoint:         strings.TrimSpace(managedHFEndpointSig.Peek()),
			HTTPProxy:          strings.TrimSpace(managedHTTPProxySig.Peek()),
			IdleTimeoutSeconds: idleTimeout,
			AutoStart:          managedAutoStartSig.Peek(),
		}
		wasRunning := peekStatus().ManagedRunning

		clearTestStatus()
		actionErrSig.Set("")
		busySig.Set(true)
		if wasRunning {
			progressPctSig.Set(40)
			progressTextSig.Set(t(s.tr, lang, "settings.omlx.restartingServer"))
		}
		s.runAsync(func() {
			if cfgToSave.APIKey == "" {
				cfgToSave.APIKey = s.opts.OMLX.ManagedConfig().APIKey
			}
			saved, saveErr := s.opts.OMLX.SaveManagedConfig(cfgToSave)
			if saveErr == nil && wasRunning {
				restarted, restartErr := s.opts.OMLX.RestartManagedServer(s.ctx)
				if restartErr != nil {
					saveErr = restartErr
				} else if restarted.Port > 0 {
					saved = restarted
				}
			}
			s.post(func() {
				if panelCtx.Err() != nil {
					return
				}
				busySig.Set(false)
				progressTextSig.Set("")
				progressPctSig.Set(-1)
				if saveErr != nil {
					actionErrSig.Set(saveErr.Error())
					s.toastError(saveErr.Error())
					return
				}
				applyManagedConfigToForm(saved)
				if wasRunning {
					s.toast(t(s.tr, lang, "settings.omlx.managedConfigSavedRestarted"))
				} else {
					s.toast(t(s.tr, lang, "settings.omlx.managedConfigSaved"))
				}
				fetchStatus()
			})
		})
	}

	regenerateManagedKey := func() {
		if busySig.Peek() || s.opts.OMLX == nil {
			return
		}
		wasRunning := peekStatus().ManagedRunning
		clearTestStatus()
		actionErrSig.Set("")
		busySig.Set(true)
		if wasRunning {
			progressPctSig.Set(40)
			progressTextSig.Set(t(s.tr, lang, "settings.omlx.restartingServer"))
		}
		s.runAsync(func() {
			updated, err := s.opts.OMLX.RegenerateManagedAPIKey()
			if err == nil && wasRunning {
				restarted, restartErr := s.opts.OMLX.RestartManagedServer(s.ctx)
				if restartErr != nil {
					err = restartErr
				} else if restarted.APIKey != "" {
					updated = restarted
				}
			}
			s.post(func() {
				if panelCtx.Err() != nil {
					return
				}
				busySig.Set(false)
				progressTextSig.Set("")
				progressPctSig.Set(-1)
				if err != nil {
					actionErrSig.Set(err.Error())
					s.toastError(err.Error())
					return
				}
				loadedManagedCfg.APIKey = updated.APIKey
				managedAPIKeySig.Set(updated.APIKey)
				s.toast(t(s.tr, lang, "settings.omlx.keyRegenerated"))
				fetchStatus()
			})
		})
	}

	copyAIPrompt := func() {
		modelID := strings.TrimSpace(s.settingsDraft.Peek().STT.Model)
		if modelID == "" {
			modelID = sttDefaultModel(domain.STTOMLX)
		}
		prompt := stt.OMLXAISetupPrompt(lang, modelID, repoForOMLXModel(modelID))
		if s.opts.ClipboardWriter != nil {
			s.opts.ClipboardWriter(prompt)
		} else if s.uiCtx != nil {
			s.uiCtx.WriteClipboard(prompt)
		}
		s.toast(t(s.tr, lang, "settings.omlx.aiPromptCopied"))
	}

	if s.opts.OMLX != nil {
		fetchStatus()
	}

	cloudLangs := cloudSTTLanguageOptions(lang)
	cloudLangSel := mygoui.NewSignal(labelForOption(cloudLangs, initDraft.Language))
	watchChange(cloudLangSel.Get, func(lbl string) {
		if val, ok := valueForOption(cloudLangs, lbl); ok {
			s.settingsDraft.Update(func(c domain.Settings) domain.Settings { c.STT.Language = val; return c })
			s.settingsDirty.Set(true)
		}
	})

	mygoui.Column().Style(subtleCardStyle, style.Gap(10)).Children(func() {
		// Header summary
		mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
			statusBadge(t(s.tr, lang, "settings.omlx.badge"), toneSuccess)
			mygoui.Text(t(s.tr, lang, "settings.omlx.summary")).Style(mutedTextStyle, style.Grow(1), style.Width(0))
		})

		mygoui.Divider()

		// 1. Dual-mode switcher (Mypeless Managed vs Connect Existing oMLX)
		mygoui.Column().Style(style.Gap(6)).Children(func() {
			mygoui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Gap(10),
				style.Wrap(true),
			).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.omlx.modeLabel")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
				mygoui.Segmented(
					modeIdxSig,
					t(s.tr, lang, "settings.omlx.modeManaged"),
					t(s.tr, lang, "settings.omlx.modeExternal"),
				).Label(t(s.tr, lang, "settings.omlx.modeLabel"))
			})
			mygoui.Text(func() string {
				if modeIdxSig.Get() == 1 {
					return t(s.tr, lang, "settings.omlx.modeExternalDesc")
				}
				return t(s.tr, lang, "settings.omlx.modeManagedDesc")
			}).Style(mutedTextStyle)
		})

		// 2. Dynamic status row + Smart guidance + Managed lifecycle controls / System installer
		mygoui.DynamicOn(func() string {
			st := getStatus()
			return fmt.Sprintf("%d|%v|%v|%v|%v|%s|%v|%d|%s|%v|%v|%s|%v|%v|%v|%s",
				modeIdxSig.Get(),
				checkingSig.Get(),
				busySig.Get(),
				st.SupportedPlatform,
				st.Installed,
				st.CLIPath,
				st.ManagedRunning,
				st.ManagedPID,
				st.ManagedBaseURL,
				st.SystemOMLXDetected,
				st.Running,
				st.BaseURL,
				st.PortConflict,
				st.NeedsAPIKey,
				st.SystemOMLXHasKey,
				st.SystemOMLXBaseURL,
			)
		}, func(_ string) {
			st := peekStatus()
			modeIdx := modeIdxSig.Peek()
			checking := checkingSig.Peek()
			busy := busySig.Peek()
			cliReady := st.Installed && strings.TrimSpace(st.CLIPath) != ""

			mygoui.Column().Style(style.Gap(8)).Children(func() {
				if modeIdx == 0 {
					// --- Managed Mode Status & Controls ---
					mygoui.Row().Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Gap(8),
						style.Wrap(true),
					).Children(func() {
						mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
							switch {
							case !st.SupportedPlatform:
								statusBadge(t(s.tr, lang, "settings.omlx.unsupportedPlatform"), toneDanger)
							case checking && !st.ManagedRunning && !cliReady:
								statusBadge(t(s.tr, lang, "settings.omlx.statusChecking"), toneNeutral)
							case st.ManagedRunning:
								statusBadge(t(s.tr, lang, "settings.omlx.managedRunning"), toneSuccess)
								if st.ManagedBaseURL != "" {
									mygoui.Text(st.ManagedBaseURL).Style(mutedTextStyle)
								}
								if st.ManagedPID > 0 {
									statusBadge(t(s.tr, lang, "settings.omlx.managedPid", st.ManagedPID), toneNeutral)
								}
							case cliReady:
								statusBadge(t(s.tr, lang, "settings.omlx.managedStopped"), toneWarning)
								if st.InstallPath != "" {
									mygoui.Text(t(s.tr, lang, "settings.omlx.installedPathHint", st.InstallPath)).Style(mutedTextStyle)
								}
							default:
								statusBadge(t(s.tr, lang, "settings.omlx.managedNotInstalled"), toneInfo)
							}
						})

						mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
							if cliReady {
								if st.ManagedRunning {
									restartBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.restartManaged")).
										Label(t(s.tr, lang, "settings.omlx.restartManaged")).
										OnClick(restartManaged)
									if busy || s.opts.OMLX == nil {
										restartBtn.Disabled(true)
									}
									stopBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.stopManaged")).
										Label(t(s.tr, lang, "settings.omlx.stopManaged")).
										Style(dangerButtonStyle).
										OnClick(stopManaged)
									if busy || s.opts.OMLX == nil {
										stopBtn.Disabled(true)
									}
								} else {
									startBtn := mygoui.PrimaryButton(t(s.tr, lang, "settings.omlx.startManaged")).
										Label(t(s.tr, lang, "settings.omlx.startManaged")).
										OnClick(startManaged)
									if busy || s.opts.OMLX == nil {
										startBtn.Disabled(true)
									}
								}
							}
							if cliReady || !st.SupportedPlatform {
								mygoui.Button(t(s.tr, lang, "settings.omlx.redetect")).
									Label(t(s.tr, lang, "settings.omlx.redetect")).
									OnClick(refreshStatus)
							}
						})
					})

					// Smart guidance banner: system oMLX detected while managed server is not running
					if st.SystemOMLXDetected && !st.ManagedRunning {
						mygoui.Column().Style(
							style.Padding(10, 12),
							style.Radius(8),
							style.BorderWidth(1),
							style.Dynamic(func() style.Attr {
								tk := TokensFor(mygoui.Current().Theme().Dark)
								return style.Of(style.Background(tk.AccentSoft), style.BorderColor(tk.Accent.Alpha(0.32)))
							}),
							style.Gap(6),
						).Children(func() {
							mygoui.Row().Style(
								style.Direction(style.Horizontal),
								style.Align(style.Center),
								style.Justify(style.SpaceBetween),
								style.Gap(8),
								style.Wrap(true),
							).Children(func() {
								sysAddr := st.SystemOMLXBaseURL
								if sysAddr == "" {
									sysAddr = "http://127.0.0.1:8000/v1"
								}
								mygoui.Text(t(s.tr, lang, "settings.omlx.systemDetectedTitle", sysAddr)).
									Style(style.FontSize(12.5), style.FontWeight(style.Semibold))
								reuseBtn := mygoui.PrimaryButton(t(s.tr, lang, "settings.omlx.reuseExistingButton")).
									Label(t(s.tr, lang, "settings.omlx.reuseExistingButton")).
									OnClick(func() { importSystemConfig(true) })
								if busy || s.opts.OMLX == nil {
									reuseBtn.Disabled(true)
								}
							})
							mygoui.Text(t(s.tr, lang, "settings.omlx.systemDetectedHint")).Style(mutedTextStyle)
						})
					}

					// System oMLX.app install guidance when CLI is not installed
					if !cliReady && st.SupportedPlatform {
						mygoui.Column().Style(
							style.Padding(10, 12),
							style.Radius(8),
							style.BorderWidth(1),
							style.BorderColor(style.Palette.Border),
							style.Background(style.Palette.Surface),
							style.Gap(8),
						).Children(func() {
							mygoui.Text(t(s.tr, lang, "settings.omlx.systemInstallTitle")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
							mygoui.Text(t(s.tr, lang, "settings.omlx.systemInstallHint")).Style(mutedTextStyle)
							mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
								installBtn := mygoui.PrimaryButton(t(s.tr, lang, "settings.omlx.installSystemButton")).
									Label(t(s.tr, lang, "settings.omlx.installSystemButton")).
									OnClick(installSystemAndStart)
								if busy || s.opts.OMLX == nil {
									installBtn.Disabled(true)
								}
								mygoui.Button(t(s.tr, lang, "settings.omlx.learnMoreOMLX")).
									Label(t(s.tr, lang, "settings.omlx.learnMoreOMLX")).
									OnClick(func() {
										openOMLXLearnMoreURL(s)
									})
								mygoui.Button(t(s.tr, lang, "settings.omlx.copyAIInstallPrompt")).
									Label(t(s.tr, lang, "settings.omlx.copyAIInstallPrompt")).
									OnClick(copyAIPrompt)
								mygoui.Button(t(s.tr, lang, "settings.omlx.redetect")).
									Label(t(s.tr, lang, "settings.omlx.redetect")).
									OnClick(refreshStatus)
							})
						})
					}
				} else {
					// --- External Mode Status Row ---
					mygoui.Row().Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Gap(8),
						style.Wrap(true),
					).Children(func() {
						mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
							switch {
							case checking && !st.Running && !st.PortConflict:
								statusBadge(t(s.tr, lang, "settings.omlx.statusChecking"), toneNeutral)
							case st.Running && !st.NeedsAPIKey:
								statusBadge(t(s.tr, lang, "settings.omlx.statusRunning"), toneSuccess)
								if st.BaseURL != "" {
									mygoui.Text(st.BaseURL).Style(mutedTextStyle)
								}
							case st.NeedsAPIKey:
								statusBadge(t(s.tr, lang, "settings.omlx.statusNeedsKey"), toneWarning)
							case st.PortConflict:
								statusBadge(t(s.tr, lang, "settings.omlx.statusPortConflict"), toneWarning)
							default:
								statusBadge(t(s.tr, lang, "settings.omlx.externalDisconnected"), toneNeutral)
								if st.BaseURL != "" {
									mygoui.Text(st.BaseURL).Style(mutedTextStyle)
								}
							}
						})
						mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6)).Children(func() {
							mygoui.Button(t(s.tr, lang, "settings.omlx.redetect")).
								Label(t(s.tr, lang, "settings.omlx.redetect")).
								OnClick(refreshStatus)
						})
					})

					if st.PortConflict {
						mygoui.Row().Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Justify(style.SpaceBetween),
							style.Padding(9, 12),
							style.Radius(8),
							style.BorderWidth(1),
							style.Dynamic(func() style.Attr {
								tk := TokensFor(mygoui.Current().Theme().Dark)
								return style.Of(style.Background(tk.WarningSoft), style.BorderColor(tk.Warning.Alpha(0.4)))
							}),
							style.Gap(8),
						).Children(func() {
							mygoui.Text(t(s.tr, lang, "settings.omlx.externalPortConflict")).Style(style.FontSize(12), style.Grow(1), style.Width(0))
							mygoui.Button(t(s.tr, lang, "settings.omlx.switchToManaged")).
								Label(t(s.tr, lang, "settings.omlx.switchToManaged")).
								OnClick(func() { switchMode(omlxModeManaged, nil) })
						})
					}
				}
			})
		})

		// Live installation / server lifecycle progress bar
		mygoui.Show(func() bool { return progressTextSig.Get() != "" }, func() {
			mygoui.Column().Style(
				style.Padding(10, 12),
				style.Radius(8),
				style.Dynamic(func() style.Attr {
					tk := TokensFor(mygoui.Current().Theme().Dark)
					return style.Of(style.Background(tk.InfoSoft))
				}),
				style.Gap(6),
			).Children(func() {
				mygoui.Text(progressTextSig.Get).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
				mygoui.DynamicOn(func() int { return int(progressPctSig.Get()) }, func(pct int) {
					if pct >= 0 {
						mygoui.ProgressBar(float64(min(100, pct)) / 100.0)
					}
				})
			})
		})
		mygoui.Show(func() bool { return actionErrSig.Get() != "" }, func() {
			reactiveStatusBadge(actionErrSig.Get, func() badgeTone { return toneDanger })
		})

		// 3. Managed Configuration Form (kept outside status DynamicOn so inputs keep focus)
		if !compact {
			mygoui.Show(func() bool { return modeIdxSig.Get() == 0 }, func() {
				mygoui.Column().Style(
					style.Padding(12, 14),
					style.Radius(8),
					style.BorderWidth(1),
					style.BorderColor(style.Palette.Border),
					style.Background(style.Palette.Surface),
					style.Gap(8),
				).Children(func() {
					mygoui.Column().Style(style.Gap(2)).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.omlx.managedConfigTitle")).Style(style.FontSize(13), style.FontWeight(style.Semibold))
						mygoui.Text(t(s.tr, lang, "settings.omlx.managedConfigHint")).Style(mutedTextStyle)
					})

					// Port + Idle Timeout row
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10), style.Wrap(true)).Children(func() {
						mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Grow(1)).Children(func() {
							mygoui.Text(t(s.tr, lang, "settings.omlx.managedPort")).Style(smallLabelStyle, style.Width(116))
							mygoui.TextInput(managedPortSig).
								Placeholder(t(s.tr, lang, "settings.omlx.managedPortPlaceholder")).
								Label(t(s.tr, lang, "settings.omlx.managedPort")).
								Style(style.Grow(1))
						})
						mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Grow(1)).Children(func() {
							mygoui.Text(t(s.tr, lang, "settings.omlx.managedIdleTimeout")).Style(smallLabelStyle, style.Width(116))
							mygoui.TextInput(managedIdleTimeoutSig).
								Placeholder(t(s.tr, lang, "settings.omlx.managedIdleTimeoutPlaceholder")).
								Label(t(s.tr, lang, "settings.omlx.managedIdleTimeout")).
								Style(style.Grow(1))
						})
					})

					// Model Directory
					mygoui.Column().Style(style.Gap(3)).Children(func() {
						mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
							mygoui.Text(t(s.tr, lang, "settings.omlx.managedModelDir")).Style(smallLabelStyle, style.Width(116))
							mygoui.TextInput(managedModelDirSig).
								Placeholder("~/.omlx/models").
								Label(t(s.tr, lang, "settings.omlx.managedModelDir")).
								Style(style.Grow(1))
						})
						mygoui.Text(t(s.tr, lang, "settings.omlx.managedModelDirHint")).Style(mutedTextStyle)
					})

					// Managed API Key (masked/plain toggle + copy + regenerate)
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.omlx.managedApiKey")).Style(smallLabelStyle, style.Width(116))
						mygoui.Box().Style(
							style.Padding(6, 10),
							style.Radius(6),
							style.BorderWidth(1),
							style.BorderColor(style.Palette.Border),
							style.Background(style.Palette.Background),
							style.Grow(1),
						).Children(func() {
							mygoui.Text(func() string {
								k := managedAPIKeySig.Get()
								if showManagedKeySig.Get() {
									if strings.TrimSpace(k) == "" {
										return "—"
									}
									return k
								}
								return maskOMLXKey(k)
							}).Style(style.FontSize(12))
						})
						mygoui.Button(func() string {
							if showManagedKeySig.Get() {
								return t(s.tr, lang, "settings.omlx.hideKey")
							}
							return t(s.tr, lang, "settings.omlx.showKey")
						}).Label("Toggle Managed API Key").OnClick(func() {
							showManagedKeySig.Set(!showManagedKeySig.Peek())
						})
						mygoui.Button(t(s.tr, lang, "settings.omlx.copyKey")).
							Label(t(s.tr, lang, "settings.omlx.copyKey")).
							OnClick(func() {
								s.copyText(managedAPIKeySig.Peek())
							})
						regenBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.regenerateKey")).
							Label(t(s.tr, lang, "settings.omlx.regenerateKey")).
							OnClick(regenerateManagedKey)
						if s.opts.OMLX == nil {
							regenBtn.Disabled(true)
						} else {
							regenBtn.Disabled(busySig.Get)
						}
					})

					// HF Mirror
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.omlx.managedHfEndpoint")).Style(smallLabelStyle, style.Width(116))
						mygoui.TextInput(managedHFEndpointSig).
							Placeholder(t(s.tr, lang, "settings.omlx.managedHfEndpointPlaceholder")).
							Label(t(s.tr, lang, "settings.omlx.managedHfEndpoint")).
							Style(style.Grow(1))
					})

					// HTTP Proxy
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.omlx.managedHttpProxy")).Style(smallLabelStyle, style.Width(116))
						mygoui.TextInput(managedHTTPProxySig).
							Placeholder(t(s.tr, lang, "settings.omlx.managedHttpProxyPlaceholder")).
							Label(t(s.tr, lang, "settings.omlx.managedHttpProxy")).
							Style(style.Grow(1))
					})

					// Auto-start toggle
					settingSwitchRow(
						t(s.tr, lang, "settings.omlx.managedAutoStart"),
						t(s.tr, lang, "settings.omlx.managedAutoStartDesc"),
						managedAutoStartSig,
					)

					// Save Managed Config (+ Restart if running) & Log path hint
					mygoui.Row().Style(
						style.Direction(style.Horizontal),
						style.Align(style.Center),
						style.Justify(style.SpaceBetween),
						style.Gap(8),
						style.Wrap(true),
					).Children(func() {
						saveManagedBtn := mygoui.PrimaryButton(func() string {
							if getStatus().ManagedRunning {
								return t(s.tr, lang, "settings.omlx.saveManagedConfigAndRestart")
							}
							return t(s.tr, lang, "settings.omlx.saveManagedConfig")
						}).Label("Save Managed Config").OnClick(saveManagedConfig)
						if s.opts.OMLX == nil {
							saveManagedBtn.Disabled(true)
						} else {
							saveManagedBtn.Disabled(busySig.Get)
						}

						mygoui.Show(func() bool { return strings.TrimSpace(getStatus().ManagedLogPath) != "" }, func() {
							mygoui.Text(func() string {
								return t(s.tr, lang, "settings.omlx.managedLogPath", getStatus().ManagedLogPath)
							}).Style(mutedTextStyle)
						})
					})
				})
			})
		}

		// 4. External Mode Host + API Key + Import ~/.omlx (kept outside status DynamicOn so inputs keep focus)
		mygoui.Show(func() bool { return modeIdxSig.Get() == 1 }, func() {
			mygoui.Column().Style(
				style.Padding(12, 14),
				style.Radius(8),
				style.BorderWidth(1),
				style.BorderColor(style.Palette.Border),
				style.Background(style.Palette.Surface),
				style.Gap(8),
			).Children(func() {
				if sttBaseURLSig != nil {
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.omlx.externalHost")).Style(smallLabelStyle, style.Width(116))
						mygoui.TextInput(sttBaseURLSig).
							Placeholder(t(s.tr, lang, "settings.omlx.baseUrlPlaceholder")).
							Label("STT " + t(s.tr, lang, "settings.baseUrl")).
							Style(style.Grow(1))
					})
				}

				if !compact && sttKeyInput != nil && hasSTTKey != nil {
					mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
						mygoui.Text(t(s.tr, lang, "settings.omlx.apiKeyOptional")).Style(smallLabelStyle, style.Width(116))
						mygoui.TextInput(sttKeyInput).Password(true).
							Placeholder(t(s.tr, lang, "settings.omlx.apiKeyPlaceholder")).
							Label("STT " + t(s.tr, lang, "settings.apiKey")).
							Style(style.Grow(1))
						mygoui.Button(t(s.tr, lang, "settings.omlx.saveKey")).Label("Save STT Key").OnClick(func() {
							val := sttKeyInput.Peek()
							if val == "" || s.ctrl == nil {
								return
							}
							key := s.settingsDraft.Peek().STT.CredentialKey
							if key == "" {
								key = "stt.omlx"
							}
							clearTestStatus()
							s.runAsync(func() {
								err := s.ctrl.SetCredential(s.ctx, key, []byte(val))
								s.post(func() {
									if panelCtx.Err() != nil {
										return
									}
									if err != nil {
										s.toastError(t(s.tr, lang, "settings.credentialSaveFailed", err.Error()))
										return
									}
									sttKeyInput.Set("")
									hasSTTKey.Set(true)
									s.toast(t(s.tr, lang, "settings.credentialSaved"))
									refreshStatus()
								})
							})
						})
						mygoui.Show(hasSTTKey, func() {
							mygoui.Button(t(s.tr, lang, "settings.removeCredential")).Label("Remove STT Key").Style(dangerButtonStyle).OnClick(func() {
								if s.ctrl == nil {
									return
								}
								key := s.settingsDraft.Peek().STT.CredentialKey
								if key == "" {
									key = "stt.omlx"
								}
								clearTestStatus()
								s.runAsync(func() {
									if err := s.ctrl.DeleteCredential(s.ctx, key); err == nil {
										s.post(func() {
											if panelCtx.Err() != nil {
												return
											}
											hasSTTKey.Set(false)
											if checkSTTKey != nil {
												checkSTTKey(domain.STTOMLX, key)
											}
											refreshStatus()
										})
									}
								})
							})
						})
					})
				}

				if s.opts.OMLX != nil {
					mygoui.Show(func() bool {
						st := getStatus()
						return st.SystemOMLXDetected || st.SystemOMLXHasKey
					}, func() {
						mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
							importBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.importSystemButton")).
								Label(t(s.tr, lang, "settings.omlx.importSystemButton")).
								Disabled(busySig.Get).
								OnClick(func() { importSystemConfig(false) })
							_ = importBtn
						})
					})
				}
			})
		})

		mygoui.Divider()

		// 5. Full In-App Model Management (both modes, bound to active endpoint)
		mygoui.Text(t(s.tr, lang, "settings.omlx.recommendedModels")).Style(smallLabelStyle)
		mygoui.DynamicOn(func() string {
			st := getStatus()
			modeIdx := modeIdxSig.Get()
			running := (modeIdx == 0 && st.ManagedRunning) || (modeIdx == 1 && st.Running)
			return fmt.Sprintf("%d|%s|%v|%s|%s|%s|%s|%s",
				modeIdx,
				s.settingsDraft.Get().STT.Model,
				running,
				omlxModelsFingerprint(st.AllModels),
				omlxModelsFingerprint(st.STTModels),
				omlxDownloadsFingerprint(st),
				pendingRepoSig.Get(),
				modelActionBusySig.Get(),
			)
		}, func(_ string) {
			st := peekStatus()
			modeIdx := modeIdxSig.Peek()
			running := (modeIdx == 0 && st.ManagedRunning) || (modeIdx == 1 && st.Running)
			activeModel := strings.TrimSpace(s.settingsDraft.Peek().STT.Model)
			if activeModel == "" {
				activeModel = sttDefaultModel(domain.STTOMLX)
			}
			pendingRepo := pendingRepoSig.Peek()
			actionBusy := modelActionBusySig.Peek()

			mygoui.Column().Style(style.Gap(8)).Children(func() {
				if !running {
					mygoui.Text(t(s.tr, lang, "settings.omlx.startServerToDownload")).Style(mutedTextStyle)
				}

				for _, rec := range stt.OMLXRecommendedModels() {
					item := rec
					isSelected := strings.EqualFold(activeModel, item.ID)
					modelInfo, foundModel := omlxFindModel(st, item.ID)
					installed := running && foundModel
					dlTask, hasDl := omlxDownloadForRepo(st, item.RepoID)
					downloading := hasDl && isActiveOMLXDownload(dlTask.Status)
					dlFailed := hasDl && strings.EqualFold(strings.TrimSpace(dlTask.Status), "failed") && !installed
					requesting := !downloading && !installed && strings.EqualFold(pendingRepo, item.RepoID)

					badgeTxt := trBi(lang, item.BadgeEN, item.BadgeZH)
					benchTxt := trBi(lang, item.BenchSummaryEN, item.BenchSummaryZH)
					noteTxt := trBi(lang, item.NoteEN, item.NoteZH)
					sizeTxt := item.SizeLabel
					if installed && modelInfo.SizeBytes > 0 {
						sizeTxt = formatOMLXByteSize(modelInfo.SizeBytes)
					}

					mygoui.Column().Style(
						style.Padding(10, 12),
						style.Radius(8),
						style.BorderWidth(1),
						style.Dynamic(func() style.Attr {
							tk := TokensFor(mygoui.Current().Theme().Dark)
							if isSelected {
								return style.Of(style.Background(tk.AccentSoft), style.BorderColor(tk.Accent))
							}
							return style.Of(style.Background(tk.CardBg), style.BorderColor(tk.Border))
						}),
						style.Gap(5),
					).Children(func() {
						mygoui.Row().Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Justify(style.SpaceBetween),
							style.Gap(8),
							style.Wrap(true),
						).Children(func() {
							mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
								mygoui.Text(item.Name).Style(style.FontSize(13), style.FontWeight(style.Semibold))
								statusBadge(badgeTxt, func() badgeTone {
									if item.NeedsPolish {
										return toneWarning
									}
									return toneInfo
								}())
								if sizeTxt != "" {
									mygoui.Text(sizeTxt).Style(mutedTextStyle)
								}
								if installed {
									statusBadge(t(s.tr, lang, "settings.omlx.modelDownloaded"), toneNeutral)
									if modelInfo.Loaded {
										statusBadge(t(s.tr, lang, "settings.omlx.modelLoaded"), toneSuccess)
									}
								}
							})

							mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
								switch {
								case requesting:
									statusBadge(t(s.tr, lang, "settings.omlx.startingDownload"), toneInfo)
								case downloading:
									statusBadge(t(s.tr, lang, "settings.omlx.downloadingPct", fmt.Sprintf("%.0f", dlTask.Progress)), toneInfo)
									if dlTask.TaskID != "" {
										cancelBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.cancelDownload")).
											Label("Cancel " + item.ID).
											Style(dangerButtonStyle).
											OnClick(func() { triggerCancelDownload(dlTask.TaskID) })
										if actionBusy != "" || s.opts.OMLX == nil {
											cancelBtn.Disabled(true)
										}
									}
								case installed:
									if isSelected {
										statusBadge(t(s.tr, lang, "settings.omlx.modelInUse"), toneSuccess)
									} else {
										mygoui.Button(t(s.tr, lang, "settings.omlx.useThisModel")).
											Label("Use " + item.ID).
											OnClick(func() { selectAndSaveModel(item.ID) })
									}
									if modelInfo.Loaded {
										unloadBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.unloadModel")).
											Label("Unload " + item.ID).
											OnClick(func() { triggerUnloadModel(modelInfo.ID) })
										if actionBusy != "" || s.opts.OMLX == nil {
											unloadBtn.Disabled(true)
										}
									}
									delBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.deleteModel")).
										Label("Delete " + item.ID).
										Style(dangerButtonStyle).
										OnClick(func() { triggerDeleteModel(modelInfo.ID) })
									if actionBusy != "" || s.opts.OMLX == nil {
										delBtn.Disabled(true)
									}
								case dlFailed:
									retryBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.retryDownload")).
										Label("Retry " + item.ID).
										OnClick(func() { triggerRetryDownload(dlTask, item.ID, item.RepoID, item.Name) })
									if !running || actionBusy != "" || s.opts.OMLX == nil {
										retryBtn.Disabled(true)
									}
								default:
									dlBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.downloadAndUse")).
										Label("Download " + item.ID).
										OnClick(func() { triggerDownload(item.ID, item.RepoID, item.Name) })
									if !running || s.opts.OMLX == nil {
										dlBtn.Disabled(true)
									}
								}
							})
						})

						if requesting {
							mygoui.ProgressBar(0.02)
						} else if downloading {
							mygoui.Column().Style(style.Gap(4)).Children(func() {
								mygoui.ProgressBar(max(0.02, min(1.0, dlTask.Progress/100.0)))
								mygoui.Text(formatOMLXDownloadDetail(s.tr, lang, dlTask)).Style(mutedTextStyle)
							})
						} else if dlFailed && strings.TrimSpace(dlTask.Error) != "" {
							statusBadge(dlTask.Error, toneDanger)
						}

						mygoui.Text(benchTxt).Style(mutedTextStyle)
						if !compact {
							mygoui.Text(noteTxt).Style(mutedTextStyle)
						}
					})
				}

				// Other downloaded models in ~/.omlx/models (non-recommended)
				otherModels := omlxOtherDownloadedModels(st, activeModel)
				if running && len(otherModels) > 0 {
					mygoui.Divider()
					mygoui.Text(t(s.tr, lang, "settings.omlx.otherDownloadedModels")).Style(smallLabelStyle)
					for _, m := range otherModels {
						model := m
						isSelected := strings.EqualFold(activeModel, model.ID)
						mygoui.Row().Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Justify(style.SpaceBetween),
							style.Padding(8, 12),
							style.Radius(8),
							style.BorderWidth(1),
							style.Dynamic(func() style.Attr {
								tk := TokensFor(mygoui.Current().Theme().Dark)
								if isSelected {
									return style.Of(style.Background(tk.AccentSoft), style.BorderColor(tk.Accent))
								}
								return style.Of(style.Background(tk.CardBg), style.BorderColor(tk.Border))
							}),
							style.Gap(8),
							style.Wrap(true),
						).Children(func() {
							mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6), style.Wrap(true)).Children(func() {
								mygoui.Text(model.ID).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
								if sz := formatOMLXByteSize(model.SizeBytes); sz != "" {
									mygoui.Text(sz).Style(mutedTextStyle)
								}
								if model.Loaded {
									statusBadge(t(s.tr, lang, "settings.omlx.modelLoaded"), toneSuccess)
								}
							})
							mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6)).Children(func() {
								if isSelected {
									statusBadge(t(s.tr, lang, "settings.omlx.modelInUse"), toneSuccess)
								} else {
									mygoui.Button(t(s.tr, lang, "settings.omlx.useThisModel")).
										Label("Use " + model.ID).
										OnClick(func() { selectAndSaveModel(model.ID) })
								}
								if model.Loaded {
									unloadBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.unloadModel")).
										Label("Unload " + model.ID).
										OnClick(func() { triggerUnloadModel(model.ID) })
									if actionBusy != "" || s.opts.OMLX == nil {
										unloadBtn.Disabled(true)
									}
								}
								delBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.deleteModel")).
									Label("Delete " + model.ID).
									Style(dangerButtonStyle).
									OnClick(func() { triggerDeleteModel(model.ID) })
								if actionBusy != "" || s.opts.OMLX == nil {
									delBtn.Disabled(true)
								}
							})
						})
					}
				}

				// Active or failed custom repo downloads (outside recommended 3)
				customDownloads := omlxCustomDownloads(st)
				for _, task := range customDownloads {
					dl := task
					modelID := modelIDFromInput(dl.RepoID)
					mygoui.Column().Style(
						style.Padding(8, 12),
						style.Radius(8),
						style.BorderWidth(1),
						style.BorderColor(style.Palette.Border),
						style.Background(style.Palette.Surface),
						style.Gap(5),
					).Children(func() {
						mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8)).Children(func() {
							mygoui.Text(dl.RepoID).Style(style.FontSize(12.5), style.FontWeight(style.Medium))
							if isActiveOMLXDownload(dl.Status) {
								mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6)).Children(func() {
									statusBadge(t(s.tr, lang, "settings.omlx.downloadingPct", fmt.Sprintf("%.0f", dl.Progress)), toneInfo)
									if dl.TaskID != "" {
										cancelBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.cancelDownload")).
											Label("Cancel " + modelID).
											Style(dangerButtonStyle).
											OnClick(func() { triggerCancelDownload(dl.TaskID) })
										if actionBusy != "" || s.opts.OMLX == nil {
											cancelBtn.Disabled(true)
										}
									}
								})
							} else {
								retryBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.retryDownload")).
									Label("Retry " + modelID).
									OnClick(func() { triggerRetryDownload(dl, modelID, dl.RepoID, modelID) })
								if !running || actionBusy != "" || s.opts.OMLX == nil {
									retryBtn.Disabled(true)
								}
							}
						})
						if isActiveOMLXDownload(dl.Status) {
							mygoui.ProgressBar(max(0.02, min(1.0, dl.Progress/100.0)))
							mygoui.Text(formatOMLXDownloadDetail(s.tr, lang, dl)).Style(mutedTextStyle)
						} else if strings.TrimSpace(dl.Error) != "" {
							statusBadge(dl.Error, toneDanger)
						}
					})
				}
			})
		})

		// Custom Model ID / HF Repo input + Manual Download button (kept outside DynamicOn to preserve focus)
		mygoui.Column().Style(style.Gap(4)).Children(func() {
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.omlx.customModelId")).Style(smallLabelStyle, style.Width(116))
				mygoui.TextInput(customModelSig).
					Placeholder(t(s.tr, lang, "settings.omlx.customModelPlaceholder")).
					Label(t(s.tr, lang, "settings.omlx.customModelId")).
					Style(style.Grow(1))
				dlCustomBtn := mygoui.Button(t(s.tr, lang, "settings.omlx.customModelDownload")).
					Label("Download Custom Model").
					OnClick(func() {
						raw := strings.TrimSpace(customModelSig.Peek())
						if raw == "" {
							return
						}
						modelID := modelIDFromInput(raw)
						repoID := repoForOMLXModel(raw)
						triggerDownload(modelID, repoID, modelID)
					})
				if s.opts.OMLX == nil {
					dlCustomBtn.Disabled(true)
				} else {
					dlCustomBtn.Disabled(func() bool {
						st := getStatus()
						modeIdx := modeIdxSig.Get()
						text := strings.TrimSpace(customModelSig.Get())
						busy := busySig.Get()
						running := (modeIdx == 0 && st.ManagedRunning) || (modeIdx == 1 && st.Running)
						return busy || !running || text == ""
					})
				}
			})
			if !compact {
				mygoui.Text(t(s.tr, lang, "settings.omlx.customModelRepoHint")).Style(mutedTextStyle)
			}
		})

		if !compact {
			mygoui.Divider()

			// Recognition language (defaults to Auto Multilingual / Mixed CN-EN)
			mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(10)).Children(func() {
				mygoui.Text(t(s.tr, lang, "settings.sttLanguage")).Style(smallLabelStyle)
				mygoui.Select(cloudLangSel, optionLabels(cloudLangs)).Label(t(s.tr, lang, "settings.sttLanguage"))
			})

			// Test connection
			if sttTestMsg != nil && sttTestOk != nil {
				mygoui.Row().Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(10), style.Wrap(true)).Children(func() {
					mygoui.Button(t(s.tr, lang, "onboarding.stt.testButton")).OnClick(func() {
						if s.ctrl == nil {
							return
						}
						cfg := s.settingsDraft.Peek().STT
						mode := effectiveOMLXMode(cfg)
						cfg.Provider = domain.STTOMLX
						cfg.OMLXMode = mode
						if mode == omlxModeManaged {
							cfg.BaseURL = ""
						}
						if cfg.CredentialKey == "" {
							cfg.CredentialKey = "stt.omlx"
						}
						sttTestMsg.Set(t(s.tr, lang, "settings.healthChecking"))

						runTest := func() {
							s.runAsync(func() {
								err := s.ctrl.TestSTTConnection(context.Background(), cfg)
								s.post(func() {
									if panelCtx.Err() != nil {
										return
									}
									if err != nil {
										sttTestOk.Set(false)
										if errors.Is(err, domain.ErrEndpointApprovalRequired) {
											sttTestMsg.Set(t(s.tr, lang, "settings.omlx.saveBeforeTestHint"))
										} else {
											sttTestMsg.Set(formatConnectionError(t(s.tr, lang, "settings.connectionFailed"), err))
										}
									} else {
										sttTestOk.Set(true)
										sttTestMsg.Set(t(s.tr, lang, "settings.connectionSuccess"))
									}
								})
							})
						}

						if mode == omlxModeExternal && s.settingsDirty.Peek() && isNonLoopbackURL(cfg.BaseURL) {
							draft := s.settingsDraft.Peek()
							draft.STT = cfg
							s.updateSettingsWithError(draft, func() {
								runTest()
							}, func() {
								if panelCtx.Err() != nil {
									return
								}
								sttTestOk.Set(false)
								sttTestMsg.Set(t(s.tr, lang, "settings.omlx.saveBeforeTestHint"))
							})
							return
						}

						runTest()
					})
					mygoui.Show(func() bool { return sttTestMsg.Get() != "" }, func() {
						reactiveStatusBadge(sttTestMsg.Get, func() badgeTone {
							if sttTestOk.Get() {
								return toneSuccess
							}
							return toneDanger
						})
					})
				})
			}
		}
	})
}
