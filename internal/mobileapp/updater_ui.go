package mobileapp

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func mobileLang() domain.Language {
	lang := domain.Language(ui.Current().Locale())
	if lang == "" {
		return domain.LanguageChinese
	}
	return lang
}

func formatUpdateVersion(v string) string {
	trimmed := strings.TrimLeft(strings.TrimSpace(v), "vV")
	if trimmed == "" {
		return ""
	}
	return "v" + trimmed
}

func (remote *app) androidUpdateBanner() {
	if remote.updater == nil || !remote.updater.enabled() {
		return
	}
	ui.Show(func() bool { return !remote.keyboardOpen.Get() }, func() {
		ui.DynamicOn(func() int {
			if remote.updateTick == nil {
				return 0
			}
			return remote.updateTick.Get()
		}, func(int) {
			snap := remote.updater.snapshot()
			if !snap.bannerVisible() {
				return
			}
			th := remotePalette(ui.Current().Theme().Dark)
			lang := mobileLang()
			ver := formatUpdateVersion(snap.TargetVersion)

			bg := th.AccentSoft
			border := th.Accent.Alpha(0.28)
			titleColor := th.AccentText
			title := i18n.T(lang, "mobile.update.available", ver)
			subtitle := snap.ReleaseNotes

			switch snap.Phase {
			case mobileUpdateDownloading:
				if snap.Total > 0 {
					title = i18n.T(lang, "mobile.update.progress", ver, snap.Percent)
				} else {
					title = i18n.T(lang, "mobile.update.downloading", ver)
				}
				subtitle = ""
			case mobileUpdateReady:
				bg = th.SuccessSoft
				border = th.LiveLocked.Alpha(0.32)
				titleColor = th.SuccessText
				title = i18n.T(lang, "mobile.update.ready", ver)
				subtitle = ""
			case mobileUpdateNeedsPermission:
				bg = th.Surface
				border = th.Warning.Alpha(0.35)
				titleColor = th.Text
				title = i18n.T(lang, "mobile.update.ready", ver)
				subtitle = i18n.T(lang, "mobile.update.permissionHint")
			case mobileUpdateError:
				bg = th.DangerSoft
				border = th.Danger.Alpha(0.3)
				titleColor = th.DangerText
				errKey := snap.ErrKey
				if errKey == "" {
					errKey = "mobile.update.error.network"
				}
				title = i18n.T(lang, errKey)
				subtitle = ""
			}

			ui.Column().Style(
				s.Width(s.Fill), s.Padding(10, 12), s.Gap(7),
				s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
				s.Radius(radiusControl), s.NoShrink(true),
			).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
					ui.Text(title).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(titleColor), s.MaxLines(2))
					if subtitle != "" {
						ui.Text(subtitle).Style(s.FontSize(12), s.TextColor(th.TextMuted), s.LineHeight(1.35), s.MaxLines(2), s.Ellipsis("…"))
					}
				})

				if snap.Phase == mobileUpdateDownloading {
					pct := min(100, max(0, snap.Percent))
					ui.Box().Style(s.Width(s.Fill), s.Height(5), s.Radius(3), s.Background(th.ControlBg), s.Overflow(s.Clip)).Children(func() {
						ui.Box().Style(s.Height(5), s.Radius(3), s.Background(th.Accent), s.Width(s.Percent(float32(pct))))
					})
				}

				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.Justify(s.End)).Children(func() {
					switch snap.Phase {
					case mobileUpdateAvailable:
						button(i18n.T(lang, "mobile.update.later"), remote.updater.dismissCurrent).Style(
							s.Height(32), s.Grow(0), s.NoShrink(true), s.Padding(0, 12),
							s.FontSize(12.5), s.Radius(radiusControl), s.Background(cardControlBg(th)), s.TextColor(th.TextMuted),
						)
						button(i18n.T(lang, "mobile.update.now"), remote.updater.startDownloadAndInstall).Style(
							s.Height(32), s.Grow(0), s.NoShrink(true), s.Padding(0, 14),
							s.FontSize(12.5), s.FontWeight(s.Semibold), s.Radius(radiusControl),
							s.Background(th.Accent), s.BorderWidth(0), s.TextColor(th.White),
						)
					case mobileUpdateDownloading:
						button(i18n.T(lang, "mobile.update.cancel"), remote.updater.cancelDownload).Style(
							s.Height(32), s.Grow(0), s.NoShrink(true), s.Padding(0, 12),
							s.FontSize(12.5), s.Radius(radiusControl), s.Background(cardControlBg(th)), s.TextColor(th.Text),
						)
					case mobileUpdateReady:
						button(i18n.T(lang, "mobile.update.later"), remote.updater.dismissCurrent).Style(
							s.Height(32), s.Grow(0), s.NoShrink(true), s.Padding(0, 12),
							s.FontSize(12.5), s.Radius(radiusControl), s.Background(cardControlBg(th)), s.TextColor(th.TextMuted),
						)
						button(i18n.T(lang, "mobile.update.install"), remote.updater.startDownloadAndInstall).Style(
							s.Height(32), s.Grow(0), s.NoShrink(true), s.Padding(0, 14),
							s.FontSize(12.5), s.FontWeight(s.Semibold), s.Radius(radiusControl),
							s.Background(th.Accent), s.BorderWidth(0), s.TextColor(th.White),
						)
					case mobileUpdateNeedsPermission:
						button(i18n.T(lang, "mobile.update.later"), remote.updater.dismissCurrent).Style(
							s.Height(32), s.Grow(0), s.NoShrink(true), s.Padding(0, 12),
							s.FontSize(12.5), s.Radius(radiusControl), s.Background(cardControlBg(th)), s.TextColor(th.TextMuted),
						)
						button(i18n.T(lang, "mobile.update.grantPermission"), remote.updater.openInstallPermissionSettings).Style(
							s.Height(32), s.Grow(0), s.NoShrink(true), s.Padding(0, 14),
							s.FontSize(12.5), s.FontWeight(s.Semibold), s.Radius(radiusControl),
							s.Background(th.Accent), s.BorderWidth(0), s.TextColor(th.White),
						)
					case mobileUpdateError:
						button(i18n.T(lang, "mobile.update.later"), remote.updater.dismissCurrent).Style(
							s.Height(32), s.Grow(0), s.NoShrink(true), s.Padding(0, 12),
							s.FontSize(12.5), s.Radius(radiusControl), s.Background(cardControlBg(th)), s.TextColor(th.TextMuted),
						)
						retryAction := remote.updater.checkNow
						if snap.TargetVersion != "" && snap.ErrKey != "mobile.update.error.manifest" && snap.ErrKey != "mobile.update.error.insecure" {
							retryAction = remote.updater.startDownloadAndInstall
						}
						button(i18n.T(lang, "mobile.update.retry"), retryAction).Style(
							s.Height(32), s.Grow(0), s.NoShrink(true), s.Padding(0, 14),
							s.FontSize(12.5), s.FontWeight(s.Semibold), s.Radius(radiusControl),
							s.Background(th.Accent), s.BorderWidth(0), s.TextColor(th.White),
						)
					}
				})
			})
		})
	})
}

func (remote *app) androidUpdateSettings() {
	if remote.updater == nil || !remote.updater.enabled() {
		return
	}
	ui.DynamicOn(func() int {
		if remote.updateTick == nil {
			return 0
		}
		return remote.updateTick.Get()
	}, func(int) {
		snap := remote.updater.snapshot()
		th := remotePalette(ui.Current().Theme().Dark)
		lang := mobileLang()
		curVer := formatUpdateVersion(currentMobileVersion())
		targetVer := formatUpdateVersion(snap.TargetVersion)

		statusText := i18n.T(lang, "mobile.update.current", curVer)
		statusColor := th.TextMuted
		btnLabel := i18n.T(lang, "mobile.update.check")
		btnAction := remote.updater.checkNow
		btnAccent := false

		switch snap.Phase {
		case mobileUpdateChecking:
			statusText = i18n.T(lang, "mobile.update.checking")
		case mobileUpdateAvailable:
			statusText = i18n.T(lang, "mobile.update.available", targetVer)
			statusColor = th.AccentText
			btnLabel = i18n.T(lang, "mobile.update.now")
			btnAction = remote.updater.startDownloadAndInstall
			btnAccent = true
		case mobileUpdateDownloading:
			if snap.Total > 0 {
				statusText = i18n.T(lang, "mobile.update.progress", targetVer, snap.Percent)
			} else {
				statusText = i18n.T(lang, "mobile.update.downloading", targetVer)
			}
			statusColor = th.AccentText
			btnLabel = i18n.T(lang, "mobile.update.cancel")
			btnAction = remote.updater.cancelDownload
		case mobileUpdateReady:
			statusText = i18n.T(lang, "mobile.update.ready", targetVer)
			statusColor = th.SuccessText
			btnLabel = i18n.T(lang, "mobile.update.install")
			btnAction = remote.updater.startDownloadAndInstall
			btnAccent = true
		case mobileUpdateNeedsPermission:
			statusText = i18n.T(lang, "mobile.update.permissionHint")
			btnLabel = i18n.T(lang, "mobile.update.grantPermission")
			btnAction = remote.updater.openInstallPermissionSettings
			btnAccent = true
		case mobileUpdateInstalling:
			statusText = i18n.T(lang, "mobile.update.installing")
			statusColor = th.SuccessText
		case mobileUpdateError:
			errKey := snap.ErrKey
			if errKey == "" {
				errKey = "mobile.update.error.network"
			}
			statusText = i18n.T(lang, errKey)
			statusColor = th.DangerText
			btnLabel = i18n.T(lang, "mobile.update.retry")
			if snap.TargetVersion != "" && snap.ErrKey != "mobile.update.error.manifest" && snap.ErrKey != "mobile.update.error.insecure" {
				btnAction = remote.updater.startDownloadAndInstall
			}
		default:
			if snap.UpToDate {
				statusText = fmt.Sprintf("%s · %s", curVer, i18n.T(lang, "mobile.update.upToDate"))
			}
		}

		ui.Column().Style(
			s.Width(s.Fill), s.Padding(11, 14), s.Gap(7),
			s.Background(th.Surface), s.BorderWidth(1), s.BorderColor(th.BorderSubtle),
			s.Radius(radiusCard), s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
				ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(i18n.T(lang, "mobile.update.title")).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(th.Text))
					ui.Text(statusText).Style(s.FontSize(12), s.TextColor(statusColor), s.LineHeight(1.35), s.MaxLines(2))
				})
				btn := button(btnLabel, btnAction).Style(
					s.Height(34), s.Grow(0), s.NoShrink(true), s.Padding(0, 12),
					s.Radius(radiusControl), s.FontSize(12.5),
					s.Background(cardControlBg(th)), s.BorderColor(th.BorderSubtle), s.TextColor(th.Text),
				)
				if btnAccent {
					btn.Style(s.Background(th.Accent), s.BorderWidth(0), s.TextColor(th.White), s.FontWeight(s.Semibold))
				}
			})
			if snap.Phase == mobileUpdateDownloading {
				pct := min(100, max(0, snap.Percent))
				ui.Box().Style(s.Width(s.Fill), s.Height(5), s.Radius(3), s.Background(th.ControlBg), s.Overflow(s.Clip)).Children(func() {
					ui.Box().Style(s.Height(5), s.Radius(3), s.Background(th.Accent), s.Width(s.Percent(float32(pct))))
				})
			} else if snap.Phase == mobileUpdateAvailable && snap.ReleaseNotes != "" {
				ui.Text(snap.ReleaseNotes).Style(s.FontSize(11.5), s.TextColor(th.TextMuted), s.LineHeight(1.35), s.MaxLines(2), s.Ellipsis("…"))
			}
		})
	})
}
