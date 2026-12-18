package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"syscall"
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
	network := mygoui.NewSignal("")
	finish := func() { s.finishBasics(nil) }
	mygoui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		mygoui.Row().DragWindow().Style(style.Height(56), style.Align(style.Center), style.Justify(style.Center), style.Gap(7)).Children(func() {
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
			mygoui.Button(label("intro.later")).Style(style.Position(style.Absolute), style.Right(20), style.Top(13), style.Background(style.Transparent), style.BorderWidth(0)).Disabled(s.syncBusy.Get).OnClick(finish)
		})
		mygoui.DynamicOn(step.Get, func(index int) {
			success := mygoui.NewSignal(false)
			noAgent := mygoui.NewSignal(false)
			ready := func() bool {
				st := s.permStatus.Get()
				micOK := s.phoneState.Get().Connected || st.Microphone == domain.PermissionGranted || s.audioDevsLoaded.Get() && !hasTrialMic(s.audioDevs.Get())
				return micOK && (!needsSpeech(s.snap.Get().Settings.STT.Provider) || st.SpeechRecognition == domain.PermissionGranted)
			}
			mygoui.ScrollView().Style(style.Grow(1), style.Width(style.Fill)).Children(func() {
				mygoui.Column().Style(style.Dynamic(func() style.Attr { return style.MinHeight(max(0, s.uiCtx.Size().Get().Height-112)) }), style.Justify(style.Center), style.Align(style.Center), style.Padding(16, 24)).Children(func() {
					if index == 1 {
						renderTrial(s, lang, success)
						return
					}
					onboardingCard(func() {
						if index == 0 {
							introTitle(label("intro.basic"))
							mygoui.Text(label("intro.basicSubtitle")).Style(mutedTextStyle)
							renderBasicAccess(s, lang, network)
						} else {
							introTitle(label("setup.title"))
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

func onboardingCard(body func()) {
	mygoui.Column().Style(cardStyle, style.Width(style.Fill), style.MaxWidth(580), style.Padding(24, 28), style.Radius(14), style.Gap(10)).Children(body)
}

func introTitle(title string) {
	mygoui.Text(title).Style(style.FontSize(21), style.FontWeight(style.Semibold))
}

func hasTrialMic(devices []domain.AudioDevice) bool {
	return slices.ContainsFunc(devices, domain.AudioDevice.LocalTrialMic)
}

func renderBasicAccess(s *appState, lang domain.Language, network *mygoui.Signal[string]) {
	label := func(key string) string { return t(s.tr, lang, key) }
	missing := func() bool { return s.audioDevsLoaded.Get() && !hasTrialMic(s.audioDevs.Get()) }
	enableAfterGrant := false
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
	line := func() { mygoui.Box().Style(style.Height(1), style.Background(currentTokens().BorderSubtle)) }
	row := func(title, desc, tag string, tone badgeTone, action func()) {
		mygoui.Row().Style(style.MinHeight(56), style.Gap(10), style.Align(style.Center)).Children(func() {
			mygoui.Column().Style(style.Grow(1), style.Width(0), style.Gap(4)).Children(func() {
				mygoui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
					mygoui.Text(title).Style(style.FontWeight(style.Medium))
					if tag != "" {
						statusBadge(tag, tone)
					}
				})
				mygoui.Text(desc).Style(mutedTextStyle)
			})
			action()
		})
	}
	permission := func(p domain.Permission) {
		title := permissionTitle(s.tr, lang, p)
		desc := permissionDesc(s.tr, lang, p)
		if p != domain.PermissionMicrophone {
			desc = label("permissions." + string(p) + ".onboardingDesc")
		}
		row(title, desc, "", toneNeutral, func() {
			mygoui.DynamicOn(func() domain.PermissionState {
				state := permissionStateFromStatus(s.permStatus.Get(), p)
				if p == domain.PermissionAccessibility && state == domain.PermissionNotDetermined && waiting.Get() == p {
					return domain.PermissionDenied
				}
				return state
			}, func(state domain.PermissionState) {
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
						mygoui.Button(text).Label(fmt.Sprintf("%s %s", text, title)).Disabled(func() bool { return waiting.Get() == p && state == domain.PermissionNotDetermined }).OnClick(func() {
							if p == domain.PermissionAccessibility && (state == domain.PermissionDenied || state == domain.PermissionNotDetermined) {
								enableAfterGrant = s.snap.Peek().Settings.GlobalDictation == domain.IntentUnselected
							}
							waiting.Set(p)
							act()
						})
						mygoui.Show(func() bool { return waiting.Get() == p }, func() { mygoui.Text(t(s.tr, lang, "intro.wait")).Style(mutedTextStyle) })
					})
				}
			})
		})
	}
	mygoui.Column().Children(func() {
		mygoui.DynamicOn(func() string {
			if !s.audioDevsLoaded.Get() {
				return "checking"
			}
			if s.audioScanFailed.Get() {
				return "error"
			}
			if missing() {
				return "missing"
			}
			return "local"
		}, func(state string) {
			p := domain.PermissionMicrophone
			title := permissionTitle(s.tr, lang, p)
			switch state {
			case "checking":
				row(title, permissionDesc(s.tr, lang, p), "", toneNeutral, func() { mygoui.Text(label("intro.micChecking")).Style(mutedTextStyle) })
			case "error":
				row(title, label("intro.micError"), "", toneNeutral, func() { mygoui.Button(label("common.retry")).OnClick(s.refreshAudioDevices) })
			case "missing":
				row(title, label("intro.micMissingDesc"), label("intro.micMissingTag"), toneNeutral, func() { mygoui.Text(label("intro.micMissingAction")).Style(mutedTextStyle) })
			default:
				permission(p)
			}
		})
		mygoui.Show(func() bool { return needsSpeech(s.snap.Get().Settings.STT.Provider) }, func() { line(); permission(domain.PermissionSpeechRecognition) })
		line()
		permission(domain.PermissionAccessibility)
		renderShortcutCheck(s, lang, waiting, &enableAfterGrant)
		line()
		mygoui.DynamicOn(missing, func(noMic bool) {
			renderLocalNetworkRow(s, lang, network, noMic)
		})
	})
}

func renderLocalNetworkRow(s *appState, lang domain.Language, network *mygoui.Signal[string], noMic bool) {
	label := func(key string) string { return t(s.tr, lang, key) }
	desc, tag, tone := "desc", "tagOptional", toneNeutral
	if noMic {
		desc, tag, tone = "descNoMic", "tagRecommended", toneAccent
	}
	const prefix = "permissions.local_network."
	ctx, cancel := context.WithCancel(s.ctx)
	mygoui.OnCleanup(cancel)
	probing := mygoui.NewSignal(false)
	var generation int

	isOfflineErr := func(err error) bool {
		return errors.Is(err, syscall.ENETDOWN) || errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTDOWN)
	}
	probe := func(fromClick bool) {
		if ctx.Err() != nil {
			return
		}
		if s.opts.ProbeLocalNetwork == nil && !fromClick {
			return
		}
		if s.opts.ProbeLocalNetwork == nil && s.opts.WarmLocalNetwork == nil {
			return
		}
		if !fromClick && probing.Peek() {
			return
		}
		generation++
		id := generation
		probing.Set(true)
		if fromClick || network.Peek() == "" {
			network.Set("checking")
		}
		s.runAsync(func() {
			var warmErr error
			if fromClick && s.opts.WarmLocalNetwork != nil {
				warmErr = s.opts.WarmLocalNetwork(ctx)
			}
			var st domain.PermissionState
			var probeErr error
			if s.opts.ProbeLocalNetwork != nil {
				st, probeErr = s.opts.ProbeLocalNetwork(ctx)
			}
			s.post(func() {
				if ctx.Err() != nil || generation != id {
					return
				}
				probing.Set(false)
				if s.opts.ProbeLocalNetwork == nil {
					result := "requested"
					if errors.Is(warmErr, syscall.EPERM) || errors.Is(warmErr, syscall.EACCES) {
						result = "blocked"
					} else if warmErr != nil {
						result = "offline"
					}
					network.Set(result)
					return
				}
				switch st {
				case domain.PermissionGranted:
					network.Set("granted")
				case domain.PermissionDenied:
					network.Set("denied")
				case domain.PermissionNotDetermined:
					if fromClick {
						network.Set("requested")
					} else if network.Peek() == "checking" {
						network.Set("")
					}
				default:
					if isOfflineErr(probeErr) || isOfflineErr(warmErr) {
						network.Set("offline")
					} else if errors.Is(warmErr, syscall.EPERM) || errors.Is(warmErr, syscall.EACCES) {
						network.Set("blocked")
					} else if fromClick {
						network.Set("requested")
					} else if network.Peek() == "checking" {
						network.Set("")
					}
				}
			})
		})
	}

	if s.opts.ProbeLocalNetwork != nil {
		s.post(func() {
			if ctx.Err() == nil && !s.phoneState.Peek().Connected && network.Peek() != "granted" {
				probe(false)
			}
		})
		mygoui.Effect(func() {
			if s.phoneState.Get().Connected {
				return
			}
			switch network.Get() {
			case "requested", "denied", "blocked", "offline":
				var tick func()
				var stop func()
				tick = func() {
					if ctx.Err() == nil && !s.phoneState.Peek().Connected && network.Peek() != "granted" {
						probe(false)
						stop = s.uiCtx.After(1500*time.Millisecond, tick)
					}
				}
				stop = s.uiCtx.After(1500*time.Millisecond, tick)
				mygoui.OnCleanup(func() { stop() })
			}
		})
		watchChange(s.uiCtx.WindowActive().Get, func(active bool) {
			if active && !s.phoneState.Peek().Connected && network.Peek() != "granted" {
				probe(false)
			}
		})
	}

	mygoui.Row().Style(style.MinHeight(56), style.Gap(10), style.Align(style.Center)).Children(func() {
		mygoui.Column().Style(style.Grow(1), style.Width(0), style.Gap(4)).Children(func() {
			mygoui.Row().Style(style.Align(style.Center), style.Gap(6)).Children(func() {
				mygoui.Text(label("permissions.local_network")).Style(style.FontWeight(style.Medium))
				if tag != "" {
					statusBadge(label(prefix+tag), tone)
				}
			})
			mygoui.Text(label(prefix + desc)).Style(mutedTextStyle)
		})
		mygoui.DynamicOn(func() string {
			if s.phoneState.Get().Connected {
				return "connected"
			}
			return network.Get()
		}, func(state string) {
			switch state {
			case "connected":
				mygoui.Text(label(prefix+state)).Style(style.TextColor(currentTokens().Success), style.FontSize(12))
			case "granted":
				mygoui.Text("✓ "+t(s.tr, lang, "permissions.status.granted")).Style(style.TextColor(currentTokens().Success), style.FontSize(12))
			case "requested":
				mygoui.Column().Style(style.Align(style.End)).Children(func() {
					mygoui.Text(label(prefix+state)).Style(style.FontSize(12), style.TextColor(currentTokens().Accent))
					trialLink(label(prefix+"settings"), func() { s.openPermissionSettings(domain.PermissionLocalNetwork) })
				})
			case "denied", "blocked":
				mygoui.Column().Style(style.Align(style.End)).Children(func() {
					mygoui.Text(label(prefix+state)).Style(style.FontSize(12), style.TextColor(currentTokens().Warning))
					trialLink(label("permissions.openSettings"), func() { s.openPermissionSettings(domain.PermissionLocalNetwork) })
				})
			default:
				mygoui.Column().Style(style.Align(style.End), style.Gap(4)).Children(func() {
					if state == "offline" {
						mygoui.Text(label("trial.phone.noLanTitle")).Style(mutedTextStyle)
					}
					mygoui.Button(label(prefix + "enable")).Disabled(func() bool {
						return state == "checking" || (s.opts.WarmLocalNetwork == nil && s.opts.ProbeLocalNetwork == nil)
					}).OnClick(func() {
						s.connectPhoneMic()
						probe(true)
					})
				})
			}
		})
	})
}

func renderShortcutCheck(s *appState, lang domain.Language, waiting *mygoui.Signal[domain.Permission], enableAfterGrant *bool) {
	label := func(key string) string { return t(s.tr, lang, key) }
	mygoui.DynamicOn(func() string {
		cfg := s.snap.Get().Settings
		if s.permStatus.Get().Accessibility != domain.PermissionGranted || len(cfg.Hotkeys.Bindings) == 0 {
			return ""
		}
		if cfg.GlobalDictation != domain.IntentEnabled {
			return "disabled"
		}
		return "enabled"
	}, func(mode string) {
		autoEnable := *enableAfterGrant && mode == "disabled" && s.snap.Peek().Settings.GlobalDictation == domain.IntentUnselected
		if mode != "" {
			*enableAfterGrant = false
		}
		if mode != "enabled" {
			s.post(func() { s.shortcutHealthy.Set(false) })
		}
		if mode == "" {
			return
		}
		ctx, cancel := context.WithCancel(s.ctx)
		mygoui.OnCleanup(cancel)
		busy := mygoui.NewSignal(false)
		if mode == "disabled" {
			if enable := s.opts.EnableGlobalShortcut; enable != nil {
				activate := func() {
					if ctx.Err() != nil || busy.Peek() {
						return
					}
					busy.Set(true)
					s.runAsync(func() {
						err := enable(ctx)
						s.post(func() {
							if ctx.Err() == nil {
								busy.Set(false)
								if err != nil {
									s.toastError(label("common.saveFailed"))
								}
							}
						})
					})
				}
				if autoEnable {
					s.post(activate)
				}
				mygoui.Row().Style(style.Padding(0, 0, 10, 0)).Children(func() {
					mygoui.Button(label("intro.enable")).Disabled(busy.Get).OnClick(activate)
				})
			}
			return
		}
		probe := s.opts.ProbeGlobalShortcut
		if probe == nil {
			return
		}
		status := mygoui.NewSignal("")
		var generation int
		firstProbe := true
		check := func(retry bool) {
			initial := firstProbe
			firstProbe = false
			generation++
			id := generation
			busy.Set(true)
			s.runAsync(func() {
				if retry && s.opts.RetryGlobalShortcut != nil {
					s.opts.RetryGlobalShortcut(ctx)
				}
				healthy, err := probe(ctx)
				// A settings snapshot may arrive just before tap registration finishes.
				if errors.Is(err, domain.ErrBusy) {
					if initial && !retry && ctx.Err() == nil && s.opts.RetryGlobalShortcut != nil {
						s.opts.RetryGlobalShortcut(ctx)
					}
					select {
					case <-ctx.Done():
						return
					case <-time.After(250 * time.Millisecond):
						healthy, err = probe(ctx)
					}
				}
				s.post(func() {
					if ctx.Err() != nil || generation != id {
						return
					}
					busy.Set(false)
					s.shortcutHealthy.Set(healthy)
					switch {
					case healthy:
						status.Set("ready")
					case err == nil && s.permStatus.Peek().InputMonitoring != domain.PermissionGranted:
						status.Set("access")
					default:
						status.Set("failed")
					}
				})
			})
		}
		s.post(func() {
			if ctx.Err() == nil {
				check(false)
			}
		})
		watchChange(func() domain.PermissionState { return s.permStatus.Get().InputMonitoring }, func(v domain.PermissionState) { status.Set(""); check(v == domain.PermissionGranted) })
		watchChange(s.uiCtx.WindowActive().Get, func(active bool) {
			if active && status.Peek() == "failed" {
				check(false)
			}
		})
		mygoui.DynamicOn(status.Get, func(v string) {
			if v == "failed" {
				// Listener health can change without a new settings snapshot.
				var poll func()
				var stop func()
				poll = func() {
					if !busy.Peek() {
						check(false)
					}
					stop = s.uiCtx.After(1500*time.Millisecond, poll)
				}
				stop = s.uiCtx.After(1500*time.Millisecond, poll)
				mygoui.OnCleanup(func() { stop() })
			}
			switch v {
			case "access":
				mygoui.Row().Style(style.Background(currentTokens().CardSubtleBg), style.Radius(8), style.Padding(10, 12), style.Gap(8), style.Align(style.Center)).Children(func() {
					mygoui.Column().Style(style.Width(0), style.Grow(1)).Children(func() {
						mygoui.Text(label("permissions.input_monitoring.followupTitle")).Style(style.TextColor(currentTokens().Warning))
						mygoui.Text(label("permissions.input_monitoring.followupDesc")).Style(mutedTextStyle)
					})
					mygoui.Button(label("permissions.openSettings")).OnClick(func() {
						waiting.Set(domain.PermissionInputMonitoring)
						s.openPermissionSettings(domain.PermissionInputMonitoring)
					})
				})
			case "failed":
				mygoui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
					mygoui.Text(label("intro.probeFailed")).Style(mutedTextStyle)
					mygoui.Button(label("intro.retry")).Disabled(busy.Get).OnClick(func() { check(true) })
				})
			}
			if v == "access" || v == "failed" {
				mygoui.Box().Style(style.Height(10))
			}
		})
	})
}
