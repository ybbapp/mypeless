package ui

import (
	"math"
	"strconv"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/updater"
)

func pulseMark(width, height float32, color style.Color, pulse bool) {
	mygoui.Box().Style(style.Width(width), style.Height(height), style.NoShrink(true)).Draw(func(p *mygoui.Painter, r mygoui.Rect) {
		c := color
		if pulse && !p.ReduceMotion() {
			c = c.Alpha(float32(.68 + .3*math.Sin(float64(p.Now().UnixMilli())*2*math.Pi/1800)))
			p.AnimationFrame()
		}
		p.Fill(r, c, width/2)
	})
}

func renderAgentItem(s *appState, item mygoui.Element) {
	item.Children(func() {
		mygoui.Show(s.floating, func() { mygoui.Text("↗").Style(mutedTextStyle) })
		mygoui.DynamicOn(func() string {
			st := s.session.Get()
			if st.Task.Status == "running" || st.Task.Status == "failed" {
				return st.Task.Status
			}
			if st.Unread {
				return "unread"
			}
			return ""
		}, func(status string) {
			if status == "" {
				return
			}
			color := currentTokens().Accent
			if status == "failed" {
				color = currentTokens().Warning
			}
			pulseMark(7, 7, color, status == "running")
		})
	})
}

type notice struct {
	title     string
	tone      badgeTone
	primary   string
	action    func()
	secondary string
	alternate func()
}

func dockNotices(s *appState, lang domain.Language) []notice {
	var items []notice
	label := func(key string, args ...any) string { return t(s.tr, lang, key, args...) }
	up := s.updateSnap.Get()
	dismissed := s.updateDismissed.Get()
	retry := func() {
		if s.opts.Updater != nil {
			s.opts.Updater.CheckNow()
		}
	}
	if up.Phase == updater.PhaseUpdateRequired && up.Incompatible {
		title := label("update.latest")
		if up.TargetVersion != "" {
			title = label("update.required", updateVersion(up.TargetVersion))
		}
		items = append(items, notice{title, toneDanger, label("update.retry"), retry, "", nil})
	}
	if pending := s.pendingPairItems.Get(); len(pending) > 0 {
		first := pending[0].DisplayName()
		title := label("dock.notice.pair.single", first)
		if len(pending) > 1 {
			title = label("dock.notice.pair.multiple", first, len(pending))
		}
		items = append(items, notice{title, toneAccent, label("dock.review"), s.openPhonePairing, "", nil})
	}
	st := s.permStatus.Get()
	snap := s.snap.Get()
	var basic, global bool
	for _, perm := range missingRequiredPermissions(st, snap.Settings.STT.Provider) {
		switch perm {
		case domain.PermissionMicrophone, domain.PermissionSpeechRecognition:
			basic = true
		default:
			global = true
		}
	}
	if basic {
		items = append(items, notice{label("permissions.sidebar.title"), toneWarning, label("permissions.sidebar.action"), s.openPermissionGuide, "", nil})
	}
	if hasNoMicOrPhone(s) {
		items = append(items, notice{label("dock.mic"), toneWarning, label("dock.sound"), s.openSoundSettings, label("scenes.refresh"), s.refreshAudioDevices})
	}
	if global && !s.shortcutHealthy.Get() {
		items = append(items, notice{label("dock.global"), toneWarning, label("permissions.sidebar.action"), s.openPermissionGuide, "", nil})
	}
	if snap.Sync.EndpointPending {
		items = append(items, notice{label("dock.pending"), toneInfo, label("dock.review"), func() { s.openSystem(2) }, "", nil})
	}
	if up.Phase == updater.PhaseReadyToRestart && dismissed != "ready:"+up.TargetVersion {
		items = append(items, notice{label("update.ready", updateVersion(up.TargetVersion)), toneSuccess, label("update.restart"), func() {
			if s.opts.Updater != nil {
				s.opts.Updater.RestartToApply()
			}
		}, label("update.later"), func() { s.updateDismissed.Set("ready:" + up.TargetVersion) }})
	}
	if up.Phase == updater.PhaseError && up.Manual && dismissed != "error" {
		items = append(items, notice{label("update.failed"), toneNeutral, label("update.retry"), retry, label("common.close"), func() { s.updateDismissed.Set("error") }})
	}
	return items
}

func renderPairNotifyBanner(s *appState, lang domain.Language) {
	icons := getIcons()
	mygoui.DynamicOn(func() string {
		item := s.pairBanner.Get()
		if item == nil {
			return ""
		}
		return item.DeviceID + "|" + item.DisplayName()
	}, func(key string) {
		if key == "" {
			return
		}
		item := mygoui.Untrack(s.pairBanner.Peek)
		if item == nil {
			return
		}
		title := t(s.tr, lang, "dock.notice.pair.single", item.DisplayName())
		action := t(s.tr, lang, "pair.notify.bannerAction")
		mygoui.Overlay(func() {
			fg, bg := toneColors(mygoui.Current().Theme().Dark, toneAccent)
			mygoui.Row().Style(
				style.Position(style.Absolute),
				style.Top(12),
				style.Left(0),
				style.Right(0),
				style.Justify(style.Center),
				style.ZIndex(220),
			).Children(func() {
				mygoui.Row().Style(
					style.Align(style.Center),
					style.Gap(10),
					style.Padding(8, 12),
					style.Radius(12),
					style.Background(style.LightDark(style.RGBA(255, 255, 255, 0.98), style.RGBA(26, 30, 39, 0.97))),
					style.BorderWidth(1),
					style.BorderColor(fg.Alpha(.38)),
					style.Shadow(toastFloatingShadows),
					style.MaxWidth(440),
				).Children(func() {
					mygoui.Box().Style(
						style.Width(26),
						style.Height(26),
						style.Radius(8),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.NoShrink(true),
						style.Background(bg),
						style.TextColor(fg),
					).Children(func() {
						mygoui.Icon(icons.phone).Style(style.Width(14), style.Height(14))
					})
					mygoui.ButtonBase().
						Label(title).
						OnClick(s.openPhonePairing).
						Style(style.Grow(1), style.Width(0), style.Cursor(style.CursorPointer)).
						Children(func() {
							mygoui.Text(title).Style(style.FontSize(12.5), style.FontWeight(style.Medium), style.SingleLine(true))
						})
					mygoui.PrimaryButton(action).
						Label(action).
						Style(style.Padding(4, 10), style.FontSize(11.5), style.NoShrink(true)).
						OnClick(s.openPhonePairing)
					mygoui.ButtonBase().
						Label(t(s.tr, lang, "common.close")).
						OnClick(s.dismissPairBanner).
						Style(style.Width(22), style.Height(22), style.Radius(11), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true), style.Cursor(style.CursorPointer)).
						Children(func() {
							mygoui.Icon(icons.close).Style(style.Width(12), style.Height(12))
						})
				})
			})
		})
	})
}

func renderDock(s *appState, lang domain.Language) {
	renderPairNotifyBanner(s, lang)
	placement := mygoui.Placement{Side: mygoui.SideRight, Align: style.End, Offset: 8}
	mygoui.Column().Style(style.Padding(0, 12), style.NoShrink(true)).Children(func() {
		mygoui.DynamicOn(func() string {
			var key string
			for _, n := range dockNotices(s, lang) {
				key += n.title + "\n"
			}
			return key
		}, func(_ string) {
			items := mygoui.Untrack(func() []notice { return dockNotices(s, lang) })
			if len(items) == 0 {
				return
			}
			open := mygoui.NewSignal(false)
			actions := func(n notice) {
				mygoui.Row().Style(style.Gap(5), style.Wrap(true)).Children(func() {
					button := func(text string, fn func()) {
						mygoui.Button(text).Style(style.Padding(4, 7), style.FontSize(11)).OnClick(func() { open.Set(false); fn() })
					}
					button(n.primary, n.action)
					if n.alternate != nil {
						button(n.secondary, n.alternate)
					}
				})
			}
			first := items[0]
			fg, bg := toneColors(mygoui.Current().Theme().Dark, first.tone)
			mygoui.Column().Style(style.Gap(7), style.Padding(9), style.Radius(10), style.Background(bg), style.BorderWidth(1), style.BorderColor(fg.Alpha(.22))).Children(func() {
				mygoui.Row().Style(style.Align(style.Center), style.Gap(4)).Children(func() {
					mygoui.Text(first.title).Style(style.Width(0), style.Grow(1), style.FontSize(12), style.FontWeight(style.Medium))
					if len(items) > 1 {
						more := mygoui.Button("+"+strconv.Itoa(len(items)-1)).Style(style.Radius(10), style.Padding(2, 6)).OnClick(func() { open.Set(!open.Peek()) })
						mygoui.Popover(more, open, func(panel mygoui.Element) {
							panel.Style(style.Width(286), style.Padding(14), style.Gap(7))
							for i, n := range items {
								if i > 0 {
									mygoui.Divider()
								}
								mygoui.Text(n.title).Style(smallLabelStyle)
								actions(n)
							}
						}, placement)
					}
				})
				actions(first)
			})
		})
		details := mygoui.NewSignal(false)
		anchor := mygoui.ButtonBase().Label(t(s.tr, lang, "dock.details")).OnClick(func() { details.Set(!details.Peek()) }).Style(style.Height(44), style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(6), style.Width(style.Fill), style.Cursor(style.CursorPointer))
		anchor.Children(func() {
			mygoui.Box().Style(style.Width(8), style.Height(8), style.Radius(4), style.Dynamic(func() style.Attr {
				fg, _ := toneColors(mygoui.Current().Theme().Dark, capsulePhaseTone(s.snap.Get().Capsule.Phase))
				return style.Background(fg)
			}))
			mygoui.Text(func() string {
				src, _ := audioSourceSummary(s, lang)
				return capsulePhaseLabel(s.tr, lang, s.snap.Get().Capsule) + " · " + src
			}).Style(style.Grow(1), style.Width(0), style.FontSize(11.5), style.SingleLine(true))
			if v := s.appVersion(); v != "" {
				mygoui.Text(updateVersion(v)).Style(mutedTextStyle, style.FontSize(11))
			}
		})
		mygoui.Popover(anchor, details, func(panel mygoui.Element) {
			panel.Style(style.Width(270), style.Padding(12), style.Gap(8))
			mygoui.Text(func() string {
				src, _ := audioSourceSummary(s, lang)
				route, _ := sttRouteSummary(s, lang)
				return src + " · " + route + " · " + sttProviderName(s.tr, lang, s.snap.Get().Settings.STT.Provider)
			})
			if s.opts.Updater != nil {
				mygoui.Button(func() string { return TrayUpdateLabel(s.updateSnap.Get(), string(lang)) }).OnClick(func() { runUpdateAction(s.opts.Updater) })
			}
		}, placement)
	})
}
