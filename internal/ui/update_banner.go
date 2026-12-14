package ui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/updater"
)

type UpdateBannerState struct {
	updater.UpdateSnapshot
	Lang string
}

func (state UpdateBannerState) text(chinese, english string) string {
	if strings.HasPrefix(strings.ToLower(state.Lang), "zh") {
		return chinese
	}
	return english
}

func updateVersion(version string) string {
	if version == "" {
		return ""
	}
	return " v" + strings.TrimLeft(version, "vV")
}

func TrayUpdateLabel(snap updater.UpdateSnapshot, lang string) string {
	state := UpdateBannerState{snap, lang}
	text := state.text
	target := updateVersion(snap.TargetVersion)
	switch snap.Phase {
	case updater.PhaseChecking:
		return text("正在检查更新…", "Checking for updates…")
	case updater.PhaseDownloading:
		label := text("正在后台下载新版本", "Downloading update") + target
		if snap.Total > 0 {
			label += fmt.Sprintf(" (%d%%)", snap.Percent)
		}
		return label + "…"
	case updater.PhaseReadyToRestart:
		return text("新版本"+target+" 已下载就绪，重启即可生效", "Update"+target+" is ready. Restart to apply.")
	case updater.PhaseUpdateRequired:
		return text("请升级客户端", "Update the app") + target
	case updater.PhaseError:
		if snap.Manual {
			return text("更新失败，请重试", "Update failed. Try again.")
		}
	}
	return text("检查更新", "Check for updates")
}

func UpdateBanner(state UpdateBannerState, onRestart, onRetry, onDismiss func()) {
	text := state.text
	label := TrayUpdateLabel(state.UpdateSnapshot, state.Lang)
	tokens := currentTokens()
	background, foreground := tokens.InfoSoft, tokens.Info
	target := updateVersion(state.TargetVersion)
	switch state.Phase {
	case updater.PhaseDownloading:
	case updater.PhaseReadyToRestart:
		background, foreground = tokens.SuccessSoft, tokens.Success
		label = text("新版本"+target+" 已下载完成", "Update"+target+" has been downloaded.")
	case updater.PhaseUpdateRequired:
		background, foreground = tokens.WarningSoft, tokens.Warning
		if state.Incompatible {
			current := updateVersion(state.CurrentVersion)
			label = text("网页端已更新，当前客户端"+current+" 版本过旧，可能无法正常连接。", "The web app has changed. This app"+current+" may no longer connect. ")
			if target == "" {
				label += text("请升级至最新版本。", "Install the latest version.")
			} else {
				label += text("请升级至", "Update to") + target
			}
		}
	case updater.PhaseError:
		if !state.Manual {
			return
		}
		background, foreground = tokens.WarningSoft, tokens.Warning
	default:
		return
	}
	mygoui.Row().Style(style.Background(background), style.Padding(10, 16), style.Gap(10), style.Align(style.Center)).Children(func() {
		mygoui.Column().Style(style.Width(0), style.Grow(1), style.Gap(5)).Children(func() {
			mygoui.Text(label).Style(style.TextColor(foreground))
			if state.Phase == updater.PhaseDownloading && state.Total > 0 {
				mygoui.ProgressBar(float64(state.Percent) / 100)
			}
		})
		switch state.Phase {
		case updater.PhaseReadyToRestart:
			mygoui.Button(text("稍后", "Later")).OnClick(onDismiss)
			mygoui.PrimaryButton(text("立即重启更新", "Restart to update")).OnClick(onRestart)
		case updater.PhaseUpdateRequired, updater.PhaseError:
			mygoui.PrimaryButton(text("重新检查", "Check again")).OnClick(onRetry)
		}
	})
}
