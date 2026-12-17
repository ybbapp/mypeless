package ui

import (
	"context"
	"fmt"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	onboardingSplashIn       = 200 * time.Millisecond
	onboardingSplashHold     = 450 * time.Millisecond
	onboardingSplashOut      = 200 * time.Millisecond
	onboardingSplashDuration = onboardingSplashIn + onboardingSplashHold + onboardingSplashOut
)

func renderOnboarding(s *appState) {
	splash := mygoui.NewSignal(true)
	mygoui.DynamicOn(s.lang.Get, func(lang domain.Language) {
		mygoui.Show(splash.Get, func() {
			renderOnboardingSplash(s, lang, func() { splash.Set(false) })
		}, func() {
			renderOnboardingFlow(s, lang)
		})
	})
}

func renderOnboardingSplash(s *appState, lang domain.Language, dismiss func()) {
	// One timeline owns the frame loop. It stops when the splash settles
	// or when a click unmounts this branch.
	tl := mygoui.NewTimeline(mygoui.TimelineOptions{NonMotion: true})
	_ = tl.Tween(mygoui.Tween{From: 0, To: 1, Duration: onboardingSplashDuration})
	mygoui.Watch(func() bool { return tl.Settled() }, func(done, prev bool) {
		if done && !prev {
			dismiss()
		}
	})

	mygoui.ButtonBase().
		Label(t(s.tr, lang, "onboarding.splash.skip")).
		OnClick(dismiss).ObserveInput(func(ev mygoui.InputEvent) {
		if ev.Kind == mygoui.InputKeyDown {
			dismiss()
		}
	}).
		Style(
			style.Width(style.Fill),
			style.Height(style.Fill),
			style.Background(style.Palette.Background),
			style.Align(style.Center),
			style.Justify(style.Center),
		).
		Children(func() {
			mygoui.Column().Style(
				style.Align(style.Center),
				style.Gap(16),
				style.Dynamic(func() style.Attr {
					opacity, scale, _ := splashPose(tl.Time())
					return style.Of(style.Opacity(opacity), style.Scale(scale))
				}),
			).Children(func() {
				mygoui.Box().Style(
					style.Width(168),
					style.Height(168),
					style.Radius(84),
					style.Align(style.Center),
					style.Justify(style.Center),
					style.Dynamic(func() style.Attr {
						_, _, glow := splashPose(tl.Time())
						return style.Of(
							style.Background(style.Palette.Accent.Alpha(0.045+0.05*glow)),
							style.Scale(0.94+0.08*glow),
						)
					}),
				).Children(func() {
					mygoui.Box().Style(
						style.Dynamic(func() style.Attr {
							_, _, glow := splashPose(tl.Time())
							accent := style.Palette.Accent
							return style.Shadow([]style.BoxShadow{
								{Blur: 22 + 10*glow, Spread: 1, Color: accent.Alpha(0.16)},
								{Blur: 56 + 16*glow, Spread: 6, Color: accent.Alpha(0.08)},
							})
						}),
					).Children(func() {
						brandBadge(68, 48, 17)
					})
				})
				mygoui.Text("Mypeless").Style(
					style.FontSize(26),
					style.FontWeight(style.Semibold),
					style.TextColor(style.Palette.Text),
				)

			})
			mygoui.Row().Style(
				style.Position(style.Absolute),
				style.Bottom(28),
				style.Left(0),
				style.Right(0),
				style.Justify(style.Center),
				style.Dynamic(func() style.Attr {
					opacity, _, _ := splashPose(tl.Time())
					return style.Opacity(opacity * 0.85)
				}),
			).Children(func() {
				mygoui.Text(t(s.tr, lang, "onboarding.splash.hint")).Style(
					style.FontSize(12),
					style.TextColor(style.Palette.TextMuted),
				)
			})
		})
}

func splashPose(elapsed time.Duration) (opacity, scale, glow float32) {
	if elapsed < 0 {
		elapsed = 0
	}
	switch {
	case elapsed <= onboardingSplashIn:
		p := mygoui.EaseOut(float32(elapsed) / float32(onboardingSplashIn))
		return p, 0.94 + 0.06*p, 0.72 + 0.28*p
	case elapsed < onboardingSplashIn+onboardingSplashHold:
		p := float32(elapsed-onboardingSplashIn) / float32(onboardingSplashHold)
		return 1, 1, 1 + 0.06*mygoui.EaseInOut(p)
	default:
		out := elapsed - onboardingSplashIn - onboardingSplashHold
		if out > onboardingSplashOut {
			out = onboardingSplashOut
		}
		p := mygoui.EaseIn(float32(out) / float32(onboardingSplashOut))
		return 1 - p, 1 + 0.02*p, 1.06 + 0.08*p
	}
}

// The first-run flow has no editable settings. Commit only completion, using
// the controller's latest settings even if a CLI edit arrived during setup.
func (s *appState) finishBasics(after func()) {
	if s.syncBusy.Peek() {
		return
	}
	s.syncBusy.Set(true)
	s.runAsync(func() {
		var err error
		if editor, ok := s.ctrl.(interface {
			EditSettings(context.Context, func(*domain.Settings) error) error
		}); ok {
			err = editor.EditSettings(s.ctx, func(cfg *domain.Settings) error { cfg.OnboardingComplete = true; return nil })
		} else if s.ctrl != nil {
			cfg := s.ctrl.Snapshot().Settings
			cfg.OnboardingComplete = true
			err = s.ctrl.UpdateSettings(s.ctx, cfg)
		}
		s.post(func() {
			s.syncBusy.Set(false)
			if err != nil {
				s.toastError(s.TPeek("common.saveFailed"))
				return
			}
			latest := s.snap.Peek()
			if s.ctrl != nil {
				latest = s.ctrl.Snapshot()
			}
			latest.Settings.OnboardingComplete = true
			s.saveRevision++
			s.settingsDirty.Set(false)
			s.clearSecretDrafts()
			s.page.Set(PageHome)
			s.applySnapshot(latest)
			if after != nil {
				after()
			}
		})
	})
}

func renderOnboardingFlow(s *appState, lang domain.Language) {
	label := func(key string) string { return t(s.tr, lang, key) }
	step := s.onboardingStep
	finish := func() { s.finishBasics(nil) }
	mygoui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		mygoui.Row().DragWindow().Style(style.Height(64), style.Align(style.Center), style.Justify(style.Center), style.Gap(7)).Children(func() {
			for i := range 3 {
				mygoui.Box().Style(style.Height(6), style.Radius(3), style.Dynamic(func() style.Attr {
					if step.Get() == i {
						return style.Of(style.Width(18), style.Background(style.Palette.Accent))
					}
					if step.Get() > i {
						return style.Of(style.Width(6), style.Background(currentTokens().Success))
					}
					return style.Of(style.Width(6), style.Background(style.Palette.Border))
				}))
			}
			mygoui.Button(label("intro.later")).Style(style.Position(style.Absolute), style.Right(20), style.Top(17), style.Background(style.Transparent), style.BorderWidth(0)).Disabled(s.syncBusy.Get).OnClick(finish)
		})
		mygoui.DynamicOn(step.Get, func(index int) {
			success := mygoui.NewSignal(false)
			noAgent := mygoui.NewSignal(false)
			ready := func() bool {
				st := s.permStatus.Get()
				return st.Microphone == domain.PermissionGranted && (!needsSpeech(s.settingsDraft.Get().STT.Provider) || st.SpeechRecognition == domain.PermissionGranted)
			}
			mygoui.ScrollView().Style(style.Grow(1), style.Width(style.Fill)).Children(func() {
				mygoui.Column().Style(style.Dynamic(func() style.Attr { return style.MinHeight(max(0, s.uiCtx.Size().Get().Height-120)) }), style.Justify(style.Center), style.Align(style.Center), style.Padding(16)).Children(func() {
					mygoui.Column().Style(cardStyle, style.Width(style.Fill), style.MaxWidth(560), style.Padding(28), style.Radius(14), style.Gap(18)).Children(func() {
						mygoui.Text(label([]string{"intro.basic", "trial.title", "setup.title"}[index])).Style(style.FontSize(21), style.FontWeight(style.Semibold))
						switch index {
						case 0:
							renderBasicAccess(s, lang)
						case 1:
							renderTrial(s, lang, success)
						case 2:
							renderSetupActions(s, lang, noAgent)
						}
					})
				})
			})
			mygoui.Row().Style(style.Height(56), style.NoShrink(true), style.Padding(0, 24), style.Align(style.Center)).Children(func() {
				if index > 0 {
					mygoui.Button(label("permissions.guide.back")).Disabled(s.syncBusy.Get).OnClick(func() { step.Set(index - 1) })
				}
				mygoui.Box().Style(style.Grow(1))
				next := func() { step.Set(index + 1) }
				switch index {
				case 0:
					mygoui.Show(ready, func() { mygoui.PrimaryButton(label("intro.start")).OnClick(next) }, func() { mygoui.Button(label("intro.skip")).OnClick(func() { step.Set(2) }) })
				case 1:
					mygoui.Show(success, func() { mygoui.PrimaryButton(label("onboarding.layout.next")).OnClick(next) }, func() { mygoui.Button(label("trial.skip")).OnClick(next) })
				case 2:
					mygoui.Show(noAgent.Get, func() {
						mygoui.PrimaryButton(label("setup.defaults")).Disabled(s.syncBusy.Get).OnClick(finish)
					}, func() {
						mygoui.Button(label("setup.defaults")).Disabled(s.syncBusy.Get).OnClick(finish)
					})
				}
			})
		})
	})
}

func needsSpeech(provider domain.STTProvider) bool {
	return provider == "" || provider == domain.STTAppleSpeech
}

func renderBasicAccess(s *appState, lang domain.Language) {
	expanded := mygoui.NewSignal(false)
	waiting := mygoui.NewSignal(domain.Permission(""))
	mygoui.Effect(func() {
		p := waiting.Get()
		if p != "" && permissionStateFromStatus(s.permStatus.Get(), p) != domain.PermissionGranted {
			var tick func()
			var cancel func()
			tick = func() { s.refreshPermissions(); cancel = s.uiCtx.After(1500*time.Millisecond, tick) }
			cancel = s.uiCtx.After(1500*time.Millisecond, tick)
			mygoui.OnCleanup(func() { cancel() })
		}
	})
	row := func(p domain.Permission) {
		title := permissionTitle(s.tr, lang, p)
		mygoui.Row().Style(style.Align(style.Center), style.Gap(10)).Children(func() {
			mygoui.Column().Style(style.Grow(1), style.Width(0), style.Gap(4)).Children(func() {
				mygoui.Text(title).Style(style.FontWeight(style.Medium))
				mygoui.Text(permissionDesc(s.tr, lang, p)).Style(mutedTextStyle)
			})
			mygoui.DynamicOn(func() domain.PermissionState { return permissionStateFromStatus(s.permStatus.Get(), p) }, func(state domain.PermissionState) {
				switch state {
				case domain.PermissionGranted:
					mygoui.Text("✓ "+t(s.tr, lang, "permissions.status.granted")).Style(style.TextColor(currentTokens().Success), style.FontSize(12))
				case domain.PermissionRestricted, domain.PermissionUnavailable:
					text, _ := permissionStateLabel(s.tr, lang, state)
					mygoui.Text(text).Style(mutedTextStyle)
				default:
					mygoui.Column().Style(style.Gap(4)).Children(func() {
						key := "intro.allow"
						act := func() { s.requestPermission(p) }
						if state == domain.PermissionDenied {
							key = "permissions.openSettings"
							act = func() { s.openPermissionSettings(p) }
						} else if state != domain.PermissionNotDetermined {
							key = "permissions.recheck"
							act = s.refreshPermissions
						}
						text := t(s.tr, lang, key)
						mygoui.Button(text).Label(fmt.Sprintf("%s %s", text, title)).Disabled(func() bool { return waiting.Get() == p && state == domain.PermissionNotDetermined }).OnClick(func() { waiting.Set(p); act() })
						mygoui.Show(func() bool { return waiting.Get() == p }, func() { mygoui.Text(t(s.tr, lang, "intro.wait")).Style(mutedTextStyle) })
					})
				}
			})
		})
	}
	row(domain.PermissionMicrophone)
	mygoui.Show(func() bool { return needsSpeech(s.settingsDraft.Get().STT.Provider) }, func() { row(domain.PermissionSpeechRecognition) })
	mygoui.Button(t(s.tr, lang, "intro.global")).Style(style.Background(style.Transparent), style.BorderWidth(0)).OnClick(func() { expanded.Set(!expanded.Peek()) })
	mygoui.Show(expanded, func() {
		mygoui.DynamicOn(func() bool { return s.permStatus.Get().Accessibility == domain.PermissionGranted }, func(ax bool) {
			if !ax {
				row(domain.PermissionAccessibility)
				return
			}
			probe := s.opts.ProbeGlobalShortcut
			if probe == nil {
				row(domain.PermissionInputMonitoring)
				return
			}
			ctx, cancel := context.WithCancel(s.ctx)
			mygoui.OnCleanup(cancel)
			status := mygoui.NewSignal("checking")
			check := func() {
				if status.Peek() != "checking" {
					status.Set("checking")
				}
				s.runAsync(func() {
					healthy, err := probe(ctx)
					s.post(func() {
						if ctx.Err() != nil {
							return
						}
						switch {
						case healthy:
							s.shortcutHealthy.Set(true)
							status.Set("ready")
						case err == nil && s.permStatus.Peek().InputMonitoring != domain.PermissionGranted:
							status.Set("access")
						default:
							status.Set("failed")
						}
					})
				})
			}
			check()
			watchChange(func() domain.PermissionState { return s.permStatus.Get().InputMonitoring }, func(v domain.PermissionState) {
				if v == domain.PermissionGranted {
					check()
				}
			})
			mygoui.DynamicOn(status.Get, func(v string) {
				switch v {
				case "ready":
					mygoui.Text(t(s.tr, lang, "intro.ready")).Style(style.TextColor(currentTokens().Success))
				case "access":
					row(domain.PermissionInputMonitoring)
				case "failed":
					mygoui.Button(t(s.tr, lang, "intro.retry")).OnClick(check)
				default:
					mygoui.Text(t(s.tr, lang, "settings.healthChecking")).Style(mutedTextStyle)
				}
			})
		})
	})
}
