package ui

import (
	"strings"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
	"github.com/ybbapp/mypeless/internal/updater"
)

type UpdateBannerState struct {
	updater.UpdateSnapshot
	Lang string
}

func updateVersion(version string) string { return "v" + strings.TrimLeft(version, "vV") }

func TrayUpdateLabel(snap updater.UpdateSnapshot, lang string) string {
	l := domain.Language(lang)
	target := updateVersion(snap.TargetVersion)
	switch snap.Phase {
	case updater.PhaseChecking:
		return i18n.T(l, "tray.checking")
	case updater.PhaseDownloading:
		if snap.Total > 0 {
			return i18n.T(l, "tray.progress", target, snap.Percent)
		}
		return i18n.T(l, "tray.downloading", target)
	case updater.PhaseReadyToRestart:
		return i18n.T(l, "tray.restartUpdate", target)
	}
	return i18n.T(l, "tray.checkUpdate")
}

func UpdateBanner(state UpdateBannerState, onRestart, onRetry, onDismiss func()) {
	lang := domain.Language(state.Lang)
	tokens := currentTokens()
	background, foreground := tokens.WarningSoft, tokens.Warning
	var label string
	switch state.Phase {
	case updater.PhaseReadyToRestart:
		background, foreground = tokens.SuccessSoft, tokens.Success
		label = i18n.T(lang, "update.ready", updateVersion(state.TargetVersion))
	case updater.PhaseUpdateRequired:
		if !state.Incompatible {
			return
		}
		label = i18n.T(lang, "update.latest")
		if state.TargetVersion != "" {
			label = i18n.T(lang, "update.required", updateVersion(state.TargetVersion))
		}
	case updater.PhaseError:
		if !state.Manual {
			return
		}
		label = i18n.T(lang, "update.failed")
	default:
		return
	}
	mygoui.Row().Style(style.Background(background), style.Padding(10, 16), style.Gap(10), style.Align(style.Center)).Children(func() {
		mygoui.Text(label).Style(style.Width(0), style.Grow(1), style.TextColor(foreground))
		if state.Phase == updater.PhaseReadyToRestart {
			mygoui.Button(i18n.T(lang, "update.later")).OnClick(onDismiss)
			mygoui.PrimaryButton(i18n.T(lang, "update.restart")).OnClick(onRestart)
		} else {
			mygoui.PrimaryButton(i18n.T(lang, "update.retry")).OnClick(onRetry)
		}
	})
}
