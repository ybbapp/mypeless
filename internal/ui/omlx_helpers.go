package ui

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/buildinfo"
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
	cmd := map[string][]string{"darwin": {"open"}, "windows": {"rundll32", "url.dll,FileProtocolHandler"}}[runtime.GOOS]
	if len(cmd) == 0 {
		cmd = []string{"xdg-open"}
	}
	_ = exec.Command(cmd[0], append(cmd[1:], omlxHomepageURL)...).Start()
}

func effectiveOMLXMode(cfg domain.STTConfig) string {
	return cfg.EffectiveOMLXMode()
}

func omlxCLIReady(st stt.OMLXStatus) bool { return st.Installed && strings.TrimSpace(st.CLIPath) != "" }

func omlxShortAddr(rawURL string, fallbackPort int) string {
	if trimmed := strings.TrimSpace(rawURL); trimmed != "" {
		u, err := url.Parse(trimmed)
		if err != nil || u.Host == "" {
			u, err = url.Parse("http://" + trimmed)
		}
		if err == nil && u.Host != "" {
			host := strings.TrimSuffix(u.Hostname(), ".")
			if port := u.Port(); port != "" && (strings.EqualFold(host, "localhost") || host == "127.0.0.1" || host == "::1") {
				return ":" + port
			}
			return u.Host
		}
	}
	if fallbackPort > 0 {
		return fmt.Sprintf(":%d", fallbackPort)
	}
	return ""
}

func omlxLanguageOptions(tr *i18n.Translator, lang domain.Language) []selectOption {
	opts := append([]selectOption(nil), cloudSTTLanguageOptions(lang)...)
	if len(opts) > 0 {
		opts[0].Label = t(tr, lang, "settings.omlx.langAuto")
	}
	return opts
}

func omlxFindModel(status stt.OMLXStatus, modelID string) (stt.OMLXModelInfo, bool) {
	want := strings.TrimSpace(modelID)
	for _, list := range [][]stt.OMLXModelInfo{status.AllModels, status.STTModels} {
		for _, item := range list {
			if want != "" && strings.EqualFold(strings.TrimSpace(item.ID), want) {
				return item, true
			}
		}
	}
	return stt.OMLXModelInfo{}, false
}

func omlxDownloadedModels(status stt.OMLXStatus, skipRecommended bool, activeModel string) []stt.OMLXModelInfo {
	recSet := make(map[string]struct{}, 4)
	if skipRecommended {
		for _, rec := range stt.OMLXRecommendedModels() {
			recSet[strings.ToLower(strings.TrimSpace(rec.ID))] = struct{}{}
		}
	}
	seen := make(map[string]struct{}, len(status.STTModels)+len(status.AllModels))
	var out []stt.OMLXModelInfo
	add := func(m stt.OMLXModelInfo, allowNonSTT bool) {
		id := strings.TrimSpace(m.ID)
		key := strings.ToLower(id)
		if id == "" {
			return
		}
		if _, skip := recSet[key]; skip {
			return
		}
		if _, dup := seen[key]; dup {
			return
		}
		if skipRecommended && !allowNonSTT && !strings.EqualFold(id, strings.TrimSpace(activeModel)) {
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
		add(m, !skipRecommended)
	}
	return out
}

func omlxCustomDownloads(status stt.OMLXStatus) []stt.OMLXDownloadTask {
	recRepos := make(map[string]struct{}, 4)
	for _, rec := range stt.OMLXRecommendedModels() {
		recRepos[strings.ToLower(strings.TrimSpace(rec.RepoID))] = struct{}{}
	}
	var out []stt.OMLXDownloadTask
	for _, task := range status.Downloads {
		repo := strings.ToLower(strings.TrimSpace(task.RepoID))
		if _, isRec := recRepos[repo]; repo == "" || isRec {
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
	var found bool
	for _, task := range status.Downloads {
		if strings.EqualFold(strings.TrimSpace(task.RepoID), strings.TrimSpace(repoID)) && (!found || isActiveOMLXDownload(task.Status)) {
			best, found = task, true
		}
	}
	return best, found
}

func isActiveOMLXDownload(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "downloading", "pending", "queued", "retrying":
		return true
	}
	return false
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
	var b strings.Builder
	for _, m := range models {
		fmt.Fprintf(&b, "%s:%s:%v:%d;", m.ID, m.ModelType, m.Loaded, m.SizeBytes)
	}
	return b.String()
}

func omlxDownloadsFingerprint(status stt.OMLXStatus) string {
	var b strings.Builder
	for _, task := range status.Downloads {
		fmt.Fprintf(&b, "%s:%s:%s:%.1f:%d:%d:%.0f:%s;",
			task.TaskID, task.RepoID, task.Status, task.Progress, task.DownloadedSize, task.TotalSize, task.SpeedBPS, task.Error)
	}
	return b.String()
}

func formatOMLXDownloadDetail(tr *i18n.Translator, lang domain.Language, task stt.OMLXDownloadTask) string {
	if s := strings.ToLower(strings.TrimSpace(task.Status)); s == "pending" || s == "queued" {
		return t(tr, lang, "settings.omlx.queuedDownload")
	}
	parts := []string{fmt.Sprintf("%.0f%%", task.Progress)}
	if task.TotalSize > 0 {
		parts = append(parts, fmt.Sprintf("%.0f / %.0f MB", float64(task.DownloadedSize)/(1024*1024), float64(task.TotalSize)/(1024*1024)))
	}
	if task.SpeedBPS > 1024 {
		parts = append(parts, fmt.Sprintf("%.1f MB/s", task.SpeedBPS/(1024*1024)))
	}
	if task.ETASeconds != nil && *task.ETASeconds > 0 {
		if secs := int(*task.ETASeconds); secs >= 60 {
			parts = append(parts, fmt.Sprintf("~%dm%ds", secs/60, secs%60))
		} else {
			parts = append(parts, fmt.Sprintf("~%ds", secs))
		}
	}
	return strings.Join(parts, " · ")
}

func formatOMLXByteSize(bytes int64) string {
	const kb, mb, gb = 1024, 1024 * 1024, 1024 * 1024 * 1024
	switch {
	case bytes <= 0:
		return ""
	case bytes >= gb:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", float64(bytes)/float64(gb)), "0"), ".") + " GB"
	case bytes >= mb:
		return fmt.Sprintf("%.0f MB", float64(bytes)/float64(mb))
	default:
		return fmt.Sprintf("%.0f KB", float64(bytes)/float64(kb))
	}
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
	}
	if err != nil || u.Host == "" {
		return false
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	if host == "" || strings.EqualFold(host, "localhost") {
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

func shortenHomeDir(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cleanHome := filepath.Clean(home)
		cleanPath := filepath.Clean(trimmed)
		if cleanPath == cleanHome {
			return "~"
		}
		prefix := cleanHome + string(filepath.Separator)
		if strings.HasPrefix(cleanPath, prefix) {
			return "~/" + strings.TrimPrefix(cleanPath, prefix)
		}
	}
	return trimmed
}

func omlxClassifyRepoModels(status stt.OMLXStatus) (sttModels, llmModels, otherModels []stt.OMLXModelInfo) {
	sttIDs := make(map[string]struct{}, len(status.STTModels)+4)
	for _, rec := range stt.OMLXRecommendedModels() {
		sttIDs[strings.ToLower(strings.TrimSpace(rec.ID))] = struct{}{}
	}
	for _, m := range status.STTModels {
		if id := strings.ToLower(strings.TrimSpace(m.ID)); id != "" {
			sttIDs[id] = struct{}{}
		}
	}
	seen := make(map[string]struct{}, len(status.STTModels)+len(status.AllModels))
	add := func(m stt.OMLXModelInfo) {
		id := strings.TrimSpace(m.ID)
		key := strings.ToLower(id)
		if id == "" {
			return
		}
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		mt := strings.ToLower(strings.TrimSpace(m.ModelType))
		_, knownSTT := sttIDs[key]
		switch {
		case knownSTT || mt == "audio_stt" || mt == "stt" || mt == "asr" || mt == "whisper":
			sttModels = append(sttModels, m)
		case mt == "embedding" || mt == "reranker" || mt == "tts" || mt == "audio_tts":
			otherModels = append(otherModels, m)
		default:
			llmModels = append(llmModels, m)
		}
	}
	for _, m := range status.AllModels {
		add(m)
	}
	for _, m := range status.STTModels {
		add(m)
	}
	return sttModels, llmModels, otherModels
}

func omlxReadyBadgeInfo(tr *i18n.Translator, lang domain.Language, mode string, st stt.OMLXStatus, checking bool, busy string, startFailed bool) (string, badgeTone) {
	cliReady := omlxCLIReady(st)
	if mode == omlxModeManaged {
		switch {
		case !st.SupportedPlatform:
			return t(tr, lang, "settings.omlx.unsupportedPlatform"), toneDanger
		case busy == "starting" || busy == "restarting":
			return t(tr, lang, "settings.omlx.statusStarting"), toneInfo
		case st.AutoRecoveryRecovering && !st.ManagedRunning:
			return t(tr, lang, "settings.omlx.statusRecovering"), toneInfo
		case checking && !st.ManagedRunning && !cliReady:
			return t(tr, lang, "settings.omlx.statusChecking"), toneNeutral
		case st.ManagedRunning:
			if port := omlxShortAddr(st.ManagedBaseURL, st.ManagedConfig.Port); port != "" {
				return t(tr, lang, "settings.omlx.readyStatusPort", port), toneSuccess
			}
			return t(tr, lang, "settings.omlx.readyStatus"), toneSuccess
		case !cliReady:
			return t(tr, lang, "settings.omlx.notInstalledSummary"), toneNeutral
		case st.AutoRecoveryCircuitOpen:
			return t(tr, lang, "settings.omlx.statusCircuitOpen"), toneWarning
		case startFailed:
			return t(tr, lang, "settings.omlx.statusStartFailed"), toneDanger
		default:
			return t(tr, lang, "settings.omlx.statusStopped"), toneNeutral
		}
	}
	switch {
	case checking && !st.Running && !st.PortConflict && !st.NeedsAPIKey:
		return t(tr, lang, "settings.omlx.statusChecking"), toneNeutral
	case st.Running && !st.NeedsAPIKey:
		if port := omlxShortAddr(st.BaseURL, 0); port != "" {
			return t(tr, lang, "settings.omlx.readyStatusPort", port), toneSuccess
		}
		return t(tr, lang, "settings.omlx.readyStatus"), toneSuccess
	case st.NeedsAPIKey:
		return t(tr, lang, "settings.omlx.statusNeedsKey"), toneWarning
	case st.PortConflict:
		return t(tr, lang, "settings.omlx.statusPortConflict"), toneWarning
	default:
		return t(tr, lang, "settings.omlx.statusDisconnected"), toneNeutral
	}
}

func repoForOMLXModel(modelID string) string {
	trimmed := strings.TrimSpace(modelID)
	for _, rec := range stt.OMLXRecommendedModels() {
		if strings.EqualFold(rec.ID, trimmed) {
			return rec.RepoID
		}
	}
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

func omlxCredKey(cfg domain.STTConfig) string {
	if strings.TrimSpace(cfg.CredentialKey) != "" {
		return cfg.CredentialKey
	}
	return "stt.omlx"
}

func omlxFormatPort(port int) string {
	if port <= 0 {
		return buildinfo.OMLXDefaultPort
	}
	return fmt.Sprintf("%d", port)
}

func omlxFormatIdle(mc stt.OMLXManagedConfig) string {
	if mc.Port == 0 && mc.APIKey == "" && mc.ModelDir == "" && mc.IdleTimeoutSeconds == 0 {
		return "60"
	}
	return fmt.Sprintf("%d", mc.IdleTimeoutSeconds)
}

func omlxHasManagedConfig(mc stt.OMLXManagedConfig) bool {
	return mc.Port > 0 || mc.APIKey != "" || mc.ModelDir != ""
}

func omlxActiveEndpoint(mode, draftURL string, st stt.OMLXStatus, fallbackPort int) string {
	if mode == omlxModeManaged {
		for _, u := range []string{st.ManagedBaseURL, omlxManagedURLForPort(st.ManagedConfig.Port), omlxManagedURLForPort(fallbackPort), st.BaseURL} {
			if strings.TrimSpace(u) != "" {
				return strings.TrimSpace(u)
			}
		}
		return ""
	}
	if u := strings.TrimSpace(draftURL); u != "" {
		return u
	}
	return strings.TrimSpace(st.BaseURL)
}

func omlxIsModeRunning(mode string, st stt.OMLXStatus) bool {
	if mode == omlxModeManaged {
		return st.ManagedRunning
	}
	return st.Running
}

func omlxNormalizeSettings(base domain.Settings, modelID string) domain.Settings {
	base.STT.Provider = domain.STTOMLX
	base.STT.OMLXMode = effectiveOMLXMode(base.STT)
	base.STT.CredentialKey = omlxCredKey(base.STT)
	if base.STT.OMLXMode == omlxModeManaged {
		base.STT.BaseURL = ""
	}
	if strings.TrimSpace(modelID) != "" {
		base.STT.Model = strings.TrimSpace(modelID)
	} else if strings.TrimSpace(base.STT.Model) == "" {
		base.STT.Model = sttDefaultModel(domain.STTOMLX)
	}
	return base
}

type omlxModelCardMeta struct {
	Name, Badge, Spec string
	Tone              badgeTone
}

func omlxCardMeta(tr *i18n.Translator, lang domain.Language, rec stt.OMLXRecommendedModel) omlxModelCardMeta {
	switch strings.ToLower(strings.TrimSpace(rec.ID)) {
	case "qwen3-asr-1.7b-4bit":
		return omlxModelCardMeta{"Qwen3-ASR 1.7B", t(tr, lang, "settings.omlx.model17bBadge"), t(tr, lang, "settings.omlx.model17bSpec"), toneAccent}
	case "qwen3-asr-0.6b-8bit":
		return omlxModelCardMeta{"Qwen3-ASR 0.6B", t(tr, lang, "settings.omlx.model06bBadge"), t(tr, lang, "settings.omlx.model06bSpec"), toneInfo}
	case "sensevoicesmall":
		return omlxModelCardMeta{"SenseVoiceSmall", t(tr, lang, "settings.omlx.modelSvBadge"), t(tr, lang, "settings.omlx.modelSvSpec"), toneWarning}
	default:
		tone := toneInfo
		if rec.NeedsPolish {
			tone = toneWarning
		}
		return omlxModelCardMeta{rec.Name, trBi(lang, rec.BadgeEN, rec.BadgeZH), trBi(lang, rec.BenchSummaryEN, rec.BenchSummaryZH), tone}
	}
}

func omlxStatusBadgeInfo(tr *i18n.Translator, lang domain.Language, modeIdx int, st stt.OMLXStatus, checking bool, busy string, startFailed bool) (string, badgeTone) {
	cliReady := omlxCLIReady(st)
	if modeIdx == 0 {
		switch {
		case !st.SupportedPlatform:
			return t(tr, lang, "settings.omlx.unsupportedPlatform"), toneDanger
		case busy == "starting" || busy == "restarting":
			return t(tr, lang, "settings.omlx.statusStarting"), toneInfo
		case st.AutoRecoveryRecovering && !st.ManagedRunning:
			return t(tr, lang, "settings.omlx.statusRecovering"), toneInfo
		case checking && !st.ManagedRunning && !cliReady:
			return t(tr, lang, "settings.omlx.statusChecking"), toneNeutral
		case st.ManagedRunning:
			if port := omlxShortAddr(st.ManagedBaseURL, st.ManagedConfig.Port); port != "" {
				return t(tr, lang, "settings.omlx.statusRunningPort", port), toneSuccess
			}
			return t(tr, lang, "settings.omlx.statusRunning"), toneSuccess
		case !cliReady:
			return t(tr, lang, "settings.omlx.statusNotInstalled"), toneInfo
		case st.AutoRecoveryCircuitOpen:
			return t(tr, lang, "settings.omlx.statusCircuitOpen"), toneWarning
		case startFailed:
			return t(tr, lang, "settings.omlx.statusStartFailed"), toneDanger
		default:
			return t(tr, lang, "settings.omlx.statusStopped"), toneNeutral
		}
	}
	switch {
	case checking && !st.Running && !st.PortConflict && !st.NeedsAPIKey:
		return t(tr, lang, "settings.omlx.statusChecking"), toneNeutral
	case st.Running && !st.NeedsAPIKey:
		return t(tr, lang, "settings.omlx.statusConnected"), toneSuccess
	case st.NeedsAPIKey:
		return t(tr, lang, "settings.omlx.statusNeedsKey"), toneWarning
	case st.PortConflict:
		return t(tr, lang, "settings.omlx.statusPortConflict"), toneWarning
	default:
		return t(tr, lang, "settings.omlx.statusDisconnected"), toneNeutral
	}
}

func omlxRow(fn func(), attrs ...style.Attr) {
	base := []style.Attr{style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(8)}
	mygoui.Row().Style(append(base, attrs...)...).Children(fn)
}

func omlxAccentBox(padV, padH float32) style.Attr {
	return style.Of(style.Padding(padV, padH), style.Radius(8), style.BorderWidth(1), style.Dynamic(func() style.Attr {
		tk := TokensFor(mygoui.Current().Theme().Dark)
		return style.Of(style.Background(tk.AccentSoft), style.BorderColor(tk.Accent.Alpha(0.28)))
	}))
}

func omlxCardBox(selected bool, padV, padH float32) style.Attr {
	return style.Of(style.Padding(padV, padH), style.Radius(8), style.BorderWidth(1), style.Dynamic(func() style.Attr {
		tk := TokensFor(mygoui.Current().Theme().Dark)
		if selected {
			return style.Of(style.Background(tk.AccentSoft), style.BorderColor(tk.Accent))
		}
		return style.Of(style.Background(tk.CardBg), style.BorderColor(tk.Border))
	}))
}

func omlxSurfaceBox(padV, padH float32) style.Attr {
	return style.Of(style.Padding(padV, padH), style.Radius(8), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Background(style.Palette.Surface))
}

func omlxFieldInput(label string, width float32, sig *mygoui.Signal[string], placeholder string) {
	omlxRow(func() {
		mygoui.Text(label).Style(smallLabelStyle, style.Width(width))
		mygoui.TextInput(sig).Placeholder(placeholder).Label(label).Style(style.Grow(1))
	})
}
