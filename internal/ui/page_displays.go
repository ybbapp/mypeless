package ui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/displayctrl"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

type displayControlIcons struct {
	sun        *mygoui.SVG
	laptop     *mygoui.SVG
	resolution *mygoui.SVG
	palette    *mygoui.SVG
	lock       *mygoui.SVG
}

var (
	dispIconsOnce sync.Once
	dispIconsSet  displayControlIcons
)

func getDisplayIcons() displayControlIcons {
	dispIconsOnce.Do(func() {
		parse := func(inner string) *mygoui.SVG {
			return mygoui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">` + inner + `</svg>`))
		}
		dispIconsSet = displayControlIcons{
			sun:        parse(`<circle cx="12" cy="12" r="4"/><path d="M12 2v2"/><path d="M12 20v2"/><path d="m4.93 4.93 1.41 1.41"/><path d="m17.66 17.66 1.41 1.41"/><path d="M2 12h2"/><path d="M20 12h2"/><path d="m6.34 17.66-1.41 1.41"/><path d="m19.07 4.93-1.41 1.41"/>`),
			laptop:     parse(`<rect x="3" y="4" width="18" height="12" rx="2"/><path d="M2 20h20"/>`),
			resolution: parse(`<rect x="3" y="4" width="18" height="14" rx="2"/><path d="M7 14l3-3"/><path d="M7 11v3h3"/><path d="M17 8l-3 3"/><path d="M17 11V8h-3"/>`),
			palette:    parse(`<circle cx="12" cy="12" r="9"/><circle cx="9.5" cy="9.5" r="1"/><circle cx="14.5" cy="9.5" r="1"/><circle cx="9.5" cy="14.5" r="1"/>`),
			lock:       parse(`<rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 8 0v4"/>`),
		}
	})
	return dispIconsSet
}

func renderDisplaysPage(s *appState, lang domain.Language) {
	if s.opts.DisplayCtrl == nil {
		return
	}
	label := func(key string, args ...any) string { return t(s.tr, lang, key, args...) }
	icons := getIcons()
	expandedModeUUID := mygoui.NewSignal("")

	// Top toolbar: title, count, safe "Restore All" button (when needed), Refresh button.
	mygoui.Row().Style(
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Width(style.Fill),
		style.Gap(12),
		style.Wrap(true),
	).Children(func() {
		mygoui.Column().Style(style.Grow(1), style.Width(0), style.Gap(3)).Children(func() {
			hRow(func() {
				mygoui.Text(label("displayCtrl.title")).Style(sectionTitleStyle)
				mygoui.Show(func() bool { return len(s.displaySnap.Get().Displays) > 0 }, func() {
					reactiveStatusBadge(func() string {
						return label("displayCtrl.count", len(s.displaySnap.Get().Displays))
					}, func() badgeTone {
						return toneNeutral
					})
				})
			}, style.Gap(8))
			mygoui.Text(label("displayCtrl.subtitle")).Style(mutedTextStyle, style.Width(style.Fill))
		})

		hRow(func() {
			mygoui.Show(func() bool { return needsDisplayRestore(s.displaySnap.Get()) }, func() {
				mygoui.Button(label("displayCtrl.restoreAll")).
					Disabled(s.displayBusy.Get).
					Style(
						style.NoShrink(true),
						style.FontWeight(style.Semibold),
						style.Dynamic(func() style.Attr {
							tk := TokensFor(mygoui.Current().Theme().Dark)
							return style.Of(
								style.Background(tk.WarningSoft),
								style.TextColor(tk.Warning),
								style.BorderColor(tk.WarningBorder),
							)
						}),
					).
					OnClick(func() {
						s.runDisplayAction(lang, func(ctx context.Context, svc DisplayControlService) error {
							return svc.RestoreAll(ctx)
						}, label("displayCtrl.restoredAll"), nil)
					})
			})

			mygoui.ButtonBase().
				Label(label("displayCtrl.refresh")).
				Disabled(s.displayBusy.Get).
				OnClick(func() {
					s.runDisplayAction(lang, func(ctx context.Context, svc DisplayControlService) error {
						return svc.Refresh(ctx)
					}, "", nil)
				}).
				Style(
					style.Direction(style.Horizontal),
					style.Align(style.Center),
					style.Gap(6),
					style.Padding(6, 11),
					style.Radius(8),
					style.BorderWidth(1),
					style.BorderColor(style.Palette.Border),
					style.Background(style.Palette.Surface),
					style.Cursor(style.CursorPointer),
					style.Hover(style.Background(style.Palette.SurfaceHover)),
					style.NoShrink(true),
				).
				Children(func() {
					mygoui.Icon(icons.refresh).Style(style.Width(13), style.Height(13), style.TextColor(style.Palette.TextMuted))
					mygoui.Text(label("displayCtrl.refresh")).Style(style.FontSize(12.5), style.FontWeight(style.Medium), style.TextColor(style.Palette.Text))
				})
		}, style.Gap(8), style.NoShrink(true))
	})

	// Display cards list keyed by stable display UUID order so sliders stay mounted smoothly.
	mygoui.DynamicOn(func() string {
		snap := s.displaySnap.Get()
		if len(snap.Displays) == 0 {
			return ""
		}
		var b strings.Builder
		for i, d := range snap.Displays {
			if i > 0 {
				b.WriteByte('|')
			}
			b.WriteString(d.UUID)
		}
		return b.String()
	}, func(key string) {
		if key == "" {
			mygoui.Column().Style(subtleCardStyle, style.Width(style.Fill), style.Padding(24, 20), style.Align(style.Center), style.Gap(6)).Children(func() {
				mygoui.Icon(icons.screen).Style(style.Width(24), style.Height(24), style.TextColor(style.Palette.TextMuted))
				mygoui.Text(label("displayCtrl.emptyTitle")).Style(style.FontSize(14), style.FontWeight(style.Semibold))
				mygoui.Text(label("displayCtrl.emptyHint")).Style(mutedTextStyle)
			})
			return
		}
		uuids := strings.Split(key, "|")
		mygoui.Column().Style(style.Width(style.Fill), style.Gap(12)).Children(func() {
			for _, uuid := range uuids {
				renderDisplayCard(s, lang, uuid, expandedModeUUID)
			}
		})
	})
}

func renderDisplayCard(s *appState, lang domain.Language, uuid string, expandedModeUUID *mygoui.Signal[string]) {
	label := func(key string, args ...any) string { return t(s.tr, lang, key, args...) }
	icons := getIcons()
	dIcons := getDisplayIcons()

	lookup := func(snap displayctrl.Snapshot) (displayctrl.Display, bool) {
		for _, d := range snap.Displays {
			if d.UUID == uuid {
				return d, true
			}
		}
		return displayctrl.Display{}, false
	}

	mygoui.Column().Style(
		style.Padding(16, 18),
		style.Radius(12),
		style.BorderWidth(1),
		style.Width(style.Fill),
		style.Gap(12),
		style.Dynamic(func() style.Attr {
			snap := s.displaySnap.Get()
			d, ok := lookup(snap)
			tk := TokensFor(mygoui.Current().Theme().Dark)
			if !ok {
				return style.Of(style.Background(tk.CardBg), style.BorderColor(tk.Border))
			}
			if snap.Pending != nil && snap.Pending.DisplayUUID == uuid {
				return style.Of(
					style.Background(tk.CardBg),
					style.BorderColor(tk.Warning.Alpha(0.55)),
					style.Shadow(cardElevationShadows),
				)
			}
			if d.Disabled || !d.Active {
				return style.Of(
					style.Background(tk.CardSubtleBg),
					style.BorderColor(tk.BorderSubtle),
				)
			}
			if d.Dimmed {
				return style.Of(
					style.Background(tk.CardBg),
					style.BorderColor(tk.WarningBorder),
					style.Shadow(cardElevationShadows),
				)
			}
			return style.Of(
				style.Background(tk.CardBg),
				style.BorderColor(tk.Border),
				style.Shadow(cardElevationShadows),
			)
		}),
	).Children(func() {
		// Row 0: Pending 15-second mode switch confirmation banner (when active on this display).
		mygoui.DynamicOn(func() string {
			p := s.displaySnap.Get().Pending
			if p == nil || p.DisplayUUID != uuid {
				return ""
			}
			return p.OpID
		}, func(opID string) {
			if opID == "" {
				return
			}
			p := s.displaySnap.Peek().Pending
			if p == nil || p.OpID != opID {
				return
			}
			renderPendingModeBanner(s, lang, *p)
		})

		// Row 1: Top header row (icon + name + restrained badges + power/dim switch).
		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Width(style.Fill),
			style.Gap(10),
			style.Wrap(true),
		).Children(func() {
			// Left: icon well + name + status pills.
			mygoui.DynamicOn(func() string {
				d, ok := lookup(s.displaySnap.Get())
				if !ok {
					return ""
				}
				return fmt.Sprintf("%s|%t|%t|%t|%t|%t|%t", d.Name, d.Main, d.Builtin, d.Active, d.Disabled, d.Dimmed, d.Mirrored)
			}, func(_ string) {
				d, ok := lookup(s.displaySnap.Peek())
				if !ok {
					return
				}
				isOff := d.Disabled || !d.Active
				name := displayDisplayName(s.tr, lang, d)
				hRow(func() {
					mygoui.Box().Style(
						style.Width(32),
						style.Height(32),
						style.Radius(9),
						style.Align(style.Center),
						style.Justify(style.Center),
						style.NoShrink(true),
						style.Dynamic(func() style.Attr {
							tk := TokensFor(mygoui.Current().Theme().Dark)
							if isOff {
								return style.Of(style.Background(tk.Border.Alpha(0.35)), style.TextColor(tk.TextSubtle))
							}
							if d.Dimmed {
								return style.Of(style.Background(tk.WarningSoft), style.TextColor(tk.Warning))
							}
							return style.Of(style.Background(tk.AccentSoft), style.TextColor(tk.Accent))
						}),
					).Children(func() {
						ic := icons.screen
						if d.Builtin {
							ic = dIcons.laptop
						}
						mygoui.Icon(ic).Style(style.Width(16), style.Height(16))
					})

					hRow(func() {
						mygoui.Text(name).Style(
							style.FontSize(14.5),
							style.FontWeight(style.Semibold),
							style.Dynamic(func() style.Attr {
								tk := TokensFor(mygoui.Current().Theme().Dark)
								if isOff {
									return style.TextColor(tk.TextMuted)
								}
								return style.TextColor(tk.Text)
							}),
						)
						if d.Main && !isOff {
							statusBadge(label("displayCtrl.badge.main"), toneAccent)
						}
						if d.Builtin {
							statusBadge(label("displayCtrl.badge.builtin"), toneNeutral)
						}
						if isOff {
							statusBadge(label("displayCtrl.badge.disabled"), toneNeutral)
						}
						if d.Dimmed && !isOff {
							statusBadge(label("displayCtrl.badge.dimmed"), toneWarning)
						}
						if d.Mirrored && !isOff {
							statusBadge(label("displayCtrl.badge.mirrored"), toneInfo)
						}
					}, style.Gap(6), style.Wrap(true))
				}, style.Gap(10), style.Grow(1), style.Width(0))
			})

			// Right: power / dim-to-zero switch (with clear single-display dim caption).
			mygoui.DynamicOn(func() string {
				snap := s.displaySnap.Get()
				d, ok := lookup(snap)
				if !ok {
					return ""
				}
				useDim := displayUsesDimToggle(snap.Displays, d)
				return fmt.Sprintf("%s|%t|%t|%t|%t", d.Name, d.Active, d.Disabled, d.Dimmed, useDim)
			}, func(key string) {
				if key == "" {
					return
				}
				snap := s.displaySnap.Peek()
				d, ok := lookup(snap)
				if !ok {
					return
				}
				name := displayDisplayName(s.tr, lang, d)
				useDim := displayUsesDimToggle(snap.Displays, d)
				isOn := d.Active && !d.Disabled && !d.Dimmed
				sw := mygoui.NewSignal(isOn)

				watchChange(sw.Get, func(next bool) {
					if next == isOn {
						return
					}
					revert := func() { sw.Set(isOn) }
					if d.Disabled || !d.Active {
						if !next {
							return
						}
						s.runDisplayAction(lang, func(ctx context.Context, svc DisplayControlService) error {
							return svc.SetEnabled(ctx, uuid, true)
						}, "", revert)
						return
					}
					if useDim {
						s.runDisplayAction(lang, func(ctx context.Context, svc DisplayControlService) error {
							return svc.SetDimToZero(ctx, uuid, !next)
						}, "", revert)
						return
					}
					s.runDisplayAction(lang, func(ctx context.Context, svc DisplayControlService) error {
						return svc.SetEnabled(ctx, uuid, next)
					}, "", revert)
				})

				switchLabel := label("displayCtrl.power.toggle", name)
				if useDim {
					switchLabel = label("displayCtrl.power.dimToggle", name)
				}
				hRow(func() {
					if useDim {
						statusBadge(label("displayCtrl.power.dimHint"), toneWarning)
					}
					mygoui.Switch(sw, "").
						Label(switchLabel).
						Disabled(func() bool {
							return s.displayBusy.Get() || s.displaySnap.Get().Pending != nil
						})
				}, style.Gap(8), style.NoShrink(true))
			})
		})

		// Card body: disabled hint OR active controls (Brightness, Resolution & HiDPI, Color Profile & Lock).
		mygoui.DynamicOn(func() bool {
			d, ok := lookup(s.displaySnap.Get())
			return ok && d.Active && !d.Disabled
		}, func(active bool) {
			if !active {
				mygoui.Text(label("displayCtrl.power.disabledHint")).Style(mutedTextStyle, style.Width(style.Fill))
				return
			}
			mygoui.Divider()
			renderDisplayBrightnessRow(s, lang, uuid, lookup)
			renderDisplayResolutionRow(s, lang, uuid, lookup, expandedModeUUID)
			renderDisplayProfileRow(s, lang, uuid, lookup)
		})
	})
}

func renderPendingModeBanner(s *appState, lang domain.Language, pending displayctrl.PendingModeSwitch) {
	label := func(key string, args ...any) string { return t(s.tr, lang, key, args...) }
	icons := getIcons()

	calcRemaining := func() int {
		rem := pending.Deadline.Sub(s.opts.Now())
		if rem <= 0 {
			return 0
		}
		return int(math.Ceil(rem.Seconds()))
	}

	remaining := mygoui.NewSignal(calcRemaining())
	var stopTimer func()
	var scheduleTick func()
	scheduleTick = func() {
		if s.uiCtx == nil || s.ctx.Err() != nil {
			return
		}
		cur := calcRemaining()
		remaining.Set(cur)
		if cur <= 0 {
			return
		}
		stopTimer = s.uiCtx.After(250*time.Millisecond, scheduleTick)
	}
	if s.uiCtx != nil && remaining.Peek() > 0 {
		stopTimer = s.uiCtx.After(250*time.Millisecond, scheduleTick)
	}
	mygoui.OnCleanup(func() {
		if stopTimer != nil {
			stopTimer()
			stopTimer = nil
		}
	})

	mygoui.Row().Style(
		warningBox(10, 12),
		style.Direction(style.Horizontal),
		style.Align(style.Center),
		style.Justify(style.SpaceBetween),
		style.Width(style.Fill),
		style.Gap(10),
		style.Wrap(true),
	).Children(func() {
		hRow(func() {
			mygoui.Icon(icons.alertCircle).Style(
				style.Width(16),
				style.Height(16),
				style.NoShrink(true),
				style.Dynamic(func() style.Attr {
					return style.TextColor(TokensFor(mygoui.Current().Theme().Dark).Warning)
				}),
			)
			mygoui.Column().Style(style.Grow(1), style.Width(0), style.Gap(2)).Children(func() {
				mygoui.Text(func() string {
					return label("displayCtrl.mode.pendingTitle", remaining.Get())
				}).Style(
					style.FontSize(12.5),
					style.FontWeight(style.Semibold),
					style.FontFeatures("tnum"),
					style.Width(style.Fill),
				)
				if summary := formatModeSummary(pending.Target, label("displayCtrl.badge.hidpi")); summary != "" {
					mygoui.Text(summary).Style(mutedTextStyle, style.FontFeatures("tnum"), style.Width(style.Fill))
				}
			})
		}, style.Gap(8), style.Grow(1), style.Width(0))

		hRow(func() {
			mygoui.Button(label("displayCtrl.mode.revert")).
				Style(style.NoShrink(true)).
				OnClick(func() {
					s.runDisplayAction(lang, func(_ context.Context, svc DisplayControlService) error {
						return svc.RevertModeSwitch(pending.OpID)
					}, label("displayCtrl.mode.reverted"), nil)
				})
			mygoui.PrimaryButton(label("displayCtrl.mode.confirm")).
				Style(style.NoShrink(true)).
				OnClick(func() {
					s.runDisplayAction(lang, func(_ context.Context, svc DisplayControlService) error {
						return svc.ConfirmModeSwitch(pending.OpID)
					}, label("displayCtrl.mode.confirmed"), nil)
				})
		}, style.Gap(6), style.NoShrink(true))
	})
}

func renderDisplayBrightnessRow(s *appState, lang domain.Language, uuid string, lookup func(displayctrl.Snapshot) (displayctrl.Display, bool)) {
	label := func(key string, args ...any) string { return t(s.tr, lang, key, args...) }
	dIcons := getDisplayIcons()

	mygoui.DynamicOn(func() string {
		d, ok := lookup(s.displaySnap.Get())
		if !ok {
			return "none"
		}
		switch d.BrightnessSource {
		case "DisplayServices", "DDC/CI":
			return "hw|" + d.BrightnessSource + "|" + d.Name
		case "gamma":
			return "gamma"
		default:
			return "none"
		}
	}, func(kind string) {
		if kind == "none" {
			mygoui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Width(style.Fill),
				style.Gap(8),
			).Children(func() {
				mygoui.Icon(dIcons.sun).Style(style.Width(15), style.Height(15), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
				mygoui.Text(label("displayCtrl.brightness.unsupported")).Style(mutedTextStyle)
			})
			return
		}

		if kind == "gamma" {
			mygoui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Width(style.Fill),
				style.Gap(10),
				style.Wrap(true),
			).Children(func() {
				hRow(func() {
					mygoui.Icon(dIcons.sun).Style(style.Width(15), style.Height(15), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
					mygoui.Text(label("displayCtrl.brightness.gammaHint")).Style(mutedTextStyle, style.Grow(1), style.Width(0))
				}, style.Gap(8), style.Grow(1), style.Width(0))
				hRow(func() {
					mygoui.Text(func() string {
						d, ok := lookup(s.displaySnap.Get())
						if !ok {
							return ""
						}
						return fmt.Sprintf("%d%%", brightnessPercent(d.Brightness))
					}).Style(style.FontSize(12), style.FontWeight(style.Medium), style.FontFeatures("tnum"), style.TextColor(style.Palette.TextMuted))
					statusBadge(label("displayCtrl.brightness.sourceGamma"), toneWarning)
				}, style.Gap(6), style.NoShrink(true))
			})
			return
		}

		d, ok := lookup(s.displaySnap.Peek())
		if !ok {
			return
		}
		name := displayDisplayName(s.tr, lang, d)
		sourceBadgeLabel := label("displayCtrl.brightness.sourceNative")
		sourceTone := toneNeutral
		if d.BrightnessSource == "DDC/CI" {
			sourceBadgeLabel = label("displayCtrl.brightness.sourceDDC")
			sourceTone = toneInfo
		}

		sliderSig := mygoui.NewSignal(float64(brightnessPercent(d.Brightness)))
		var (
			mu         sync.Mutex
			inFlight   bool
			hasPending bool
			pendingVal float32
			syncing    bool
		)

		var dispatch func(target float32)
		dispatch = func(target float32) {
			svc := s.opts.DisplayCtrl
			if svc == nil || s.ctx.Err() != nil {
				mu.Lock()
				inFlight = false
				hasPending = false
				mu.Unlock()
				return
			}
			s.runAsync(func() {
				ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
				err := svc.SetBrightness(ctx, uuid, target)
				cancel()

				mu.Lock()
				nextPending := hasPending
				nextVal := pendingVal
				if nextPending {
					hasPending = false
				} else {
					inFlight = false
				}
				mu.Unlock()

				if nextPending && err == nil {
					dispatch(nextVal)
					return
				}
				if err != nil {
					mu.Lock()
					inFlight = false
					hasPending = false
					mu.Unlock()
				}
				snap := svc.Snapshot()
				s.post(func() {
					s.displaySnap.Set(snap)
					if err != nil {
						s.toastError(displayCtrlErrorText(s.tr, lang, err))
						if updated, found := lookup(snap); found {
							syncing = true
							sliderSig.Set(float64(brightnessPercent(updated.Brightness)))
							syncing = false
						}
					}
				})
			})
		}

		// Sync external/Watch snapshot brightness changes into slider without echo writes.
		watchChange(func() int {
			cur, found := lookup(s.displaySnap.Get())
			if !found {
				return -1
			}
			return brightnessPercent(cur.Brightness)
		}, func(pct int) {
			if pct < 0 {
				return
			}
			mu.Lock()
			activeSend := inFlight
			mu.Unlock()
			if activeSend {
				return
			}
			if int(math.Round(sliderSig.Peek())) != pct {
				syncing = true
				sliderSig.Set(float64(pct))
				syncing = false
			}
		})

		watchChange(sliderSig.Get, func(val float64) {
			if syncing {
				return
			}
			pct := clampPercent(val)
			target := float32(pct) / 100.0
			mu.Lock()
			if inFlight {
				pendingVal = target
				hasPending = true
				mu.Unlock()
				return
			}
			inFlight = true
			hasPending = false
			mu.Unlock()
			dispatch(target)
		})

		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Width(style.Fill),
			style.Gap(10),
		).Children(func() {
			mygoui.Icon(dIcons.sun).Style(style.Width(15), style.Height(15), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
			mygoui.Slider(sliderSig, 0, 100).
				Label(label("displayCtrl.brightness.slider", name)).
				Disabled(func() bool {
					snap := s.displaySnap.Get()
					cur, found := lookup(snap)
					return !found || cur.Dimmed || snap.Pending != nil
				}).
				Style(style.Grow(1), style.Width(0))
			mygoui.Text(func() string {
				return fmt.Sprintf("%d%%", clampPercent(sliderSig.Get()))
			}).Style(
				style.FontSize(12),
				style.FontWeight(style.Medium),
				style.FontFeatures("tnum"),
				style.TextColor(style.Palette.Text),
				style.MinWidth(34),
				style.NoShrink(true),
			)
			statusBadge(sourceBadgeLabel, sourceTone)
		})
	})
}

func renderDisplayResolutionRow(s *appState, lang domain.Language, uuid string, lookup func(displayctrl.Snapshot) (displayctrl.Display, bool), expandedModeUUID *mygoui.Signal[string]) {
	label := func(key string, args ...any) string { return t(s.tr, lang, key, args...) }
	icons := getIcons()
	dIcons := getDisplayIcons()

	mygoui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		mygoui.DynamicOn(func() string {
			snap := s.displaySnap.Get()
			d, ok := lookup(snap)
			if !ok {
				return ""
			}
			return fmt.Sprintf("%s|%d|%dx%d|%t|%.2f|%d|%t|%t",
				d.Name, d.Mode.ID, d.Mode.Width, d.Mode.Height, d.Mode.HiDPI, d.Mode.RefreshRate,
				len(d.Modes), d.Dimmed, expandedModeUUID.Get() == uuid)
		}, func(key string) {
			if key == "" {
				return
			}
			d, ok := lookup(s.displaySnap.Peek())
			if !ok {
				return
			}
			name := displayDisplayName(s.tr, lang, d)
			expanded := expandedModeUUID.Peek() == uuid

			mygoui.Row().Style(
				style.Direction(style.Horizontal),
				style.Align(style.Center),
				style.Justify(style.SpaceBetween),
				style.Width(style.Fill),
				style.Gap(10),
				style.Wrap(true),
			).Children(func() {
				hRow(func() {
					mygoui.Icon(dIcons.resolution).Style(style.Width(15), style.Height(15), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
					mygoui.Text(label("displayCtrl.resolution.label")).Style(smallLabelStyle)
				}, style.Gap(8), style.NoShrink(true))

				hRow(func() {
					if d.Mode.Width > 0 && d.Mode.Height > 0 {
						mygoui.Text(fmt.Sprintf("%d×%d", d.Mode.Width, d.Mode.Height)).Style(
							style.FontSize(13),
							style.FontWeight(style.Medium),
							style.FontFeatures("tnum"),
							style.TextColor(style.Palette.Text),
						)
						if d.Mode.HiDPI {
							statusBadge(label("displayCtrl.badge.hidpi"), toneAccent)
						}
						if hz := formatRefreshRate(d.Mode.RefreshRate); hz != "" {
							mygoui.Text("· "+hz).Style(mutedTextStyle, style.FontFeatures("tnum"))
						}
					} else {
						mygoui.Text(label("displayCtrl.resolution.unavailable")).Style(mutedTextStyle)
					}

					if len(d.Modes) > 0 {
						toggleText := label("displayCtrl.resolution.choose")
						chevron := icons.chevronDown
						if expanded {
							toggleText = label("displayCtrl.resolution.collapse")
							chevron = icons.chevronUp
						}
						mygoui.ButtonBase().
							Label(label("displayCtrl.resolution.toggleLabel", name)).
							Disabled(func() bool {
								snap := s.displaySnap.Get()
								cur, found := lookup(snap)
								return !found || cur.Dimmed || snap.Pending != nil || s.displayBusy.Get()
							}).
							OnClick(func() {
								if expandedModeUUID.Peek() == uuid {
									expandedModeUUID.Set("")
								} else {
									expandedModeUUID.Set(uuid)
								}
							}).
							Style(
								style.Direction(style.Horizontal),
								style.Align(style.Center),
								style.Gap(4),
								style.Padding(4, 9),
								style.Radius(7),
								style.BorderWidth(1),
								style.BorderColor(style.Palette.Border),
								style.Background(style.Palette.Surface),
								style.Cursor(style.CursorPointer),
								style.Hover(style.Background(style.Palette.SurfaceHover)),
								style.NoShrink(true),
							).
							Children(func() {
								mygoui.Text(toggleText).Style(style.FontSize(12), style.FontWeight(style.Medium), style.TextColor(style.Palette.Text))
								mygoui.Icon(chevron).Style(style.Width(12), style.Height(12), style.TextColor(style.Palette.TextMuted))
							})
					}
				}, style.Gap(8), style.Wrap(true))
			})
		})

		// Expandable mode list drawer.
		mygoui.DynamicOn(func() string {
			if expandedModeUUID.Get() != uuid {
				return ""
			}
			d, ok := lookup(s.displaySnap.Get())
			if !ok || len(d.Modes) == 0 {
				return ""
			}
			return fmt.Sprintf("open|%d|%d", d.Mode.ID, len(d.Modes))
		}, func(key string) {
			if key == "" {
				return
			}
			d, ok := lookup(s.displaySnap.Peek())
			if !ok || len(d.Modes) == 0 {
				return
			}
			modes := sortDisplayModes(d.Modes)
			hiDPILabel := label("displayCtrl.badge.hidpi")
			modeLabels := buildModeAccessibleLabels(modes, hiDPILabel)

			mygoui.Column().Style(subtleCardStyle, style.Width(style.Fill), style.Padding(8, 10), style.Gap(4)).Children(func() {
				for i, mode := range modes {
					m := mode
					isCurrent := m.ID == d.Mode.ID
					accLabel := modeLabels[i]
					mygoui.ButtonBase().
						Label(accLabel).
						Disabled(func() bool {
							return isCurrent || s.displayBusy.Get() || s.displaySnap.Get().Pending != nil
						}).
						OnClick(func() {
							expandedModeUUID.Set("")
							s.runDisplayAction(lang, func(ctx context.Context, svc DisplayControlService) error {
								_, err := svc.SwitchMode(ctx, uuid, m.ID)
								return err
							}, "", nil)
						}).
						Style(
							style.Direction(style.Horizontal),
							style.Align(style.Center),
							style.Justify(style.SpaceBetween),
							style.Width(style.Fill),
							style.Padding(7, 10),
							style.Radius(8),
							style.Cursor(style.CursorPointer),
							style.Hover(style.Background(style.Palette.SurfaceHover)),
							style.Dynamic(func() style.Attr {
								if !isCurrent {
									return style.Background(style.Transparent)
								}
								return style.Background(TokensFor(mygoui.Current().Theme().Dark).AccentSoft)
							}),
						).
						Children(func() {
							hRow(func() {
								mygoui.Text(fmt.Sprintf("%d×%d", m.Width, m.Height)).Style(
									style.FontSize(12.5),
									style.FontWeight(style.Medium),
									style.FontFeatures("tnum"),
									style.Dynamic(func() style.Attr {
										tk := TokensFor(mygoui.Current().Theme().Dark)
										if isCurrent {
											return style.TextColor(tk.Accent)
										}
										return style.TextColor(tk.Text)
									}),
								)
								if m.HiDPI {
									statusBadge(hiDPILabel, toneAccent)
								}
								if m.Scale > 1.05 {
									mygoui.Text(formatScaleFactor(m.Scale)).Style(mutedTextStyle, style.FontFeatures("tnum"))
								}
							}, style.Gap(6))

							hRow(func() {
								if hz := formatRefreshRate(m.RefreshRate); hz != "" {
									mygoui.Text(hz).Style(mutedTextStyle, style.FontFeatures("tnum"))
								}
								if isCurrent {
									mygoui.Icon(icons.check).Style(
										style.Width(13),
										style.Height(13),
										style.Dynamic(func() style.Attr {
											return style.TextColor(TokensFor(mygoui.Current().Theme().Dark).Accent)
										}),
									)
								}
							}, style.Gap(6), style.NoShrink(true))
						})
				}
			})
		})
	})
}

func renderDisplayProfileRow(s *appState, lang domain.Language, uuid string, lookup func(displayctrl.Snapshot) (displayctrl.Display, bool)) {
	label := func(key string, args ...any) string { return t(s.tr, lang, key, args...) }
	dIcons := getDisplayIcons()

	mygoui.DynamicOn(func() string {
		d, ok := lookup(s.displaySnap.Get())
		if !ok {
			return ""
		}
		return fmt.Sprintf("%s|%s|%s|%s|%t|%t|%s",
			d.Name, d.Slot, d.ProfileURL, d.FactoryURL, d.Locked, d.LockPaused, strings.Join(d.Profiles, ","))
	}, func(key string) {
		if key == "" {
			return
		}
		d, ok := lookup(s.displaySnap.Peek())
		if !ok {
			return
		}
		name := displayDisplayName(s.tr, lang, d)
		opts := buildProfileOptions(d.Profiles, d.ProfileURL)
		curLabel := profileLabelForURL(opts, d.ProfileURL)

		mygoui.Row().Style(
			style.Direction(style.Horizontal),
			style.Align(style.Center),
			style.Justify(style.SpaceBetween),
			style.Width(style.Fill),
			style.Gap(10),
			style.Wrap(true),
		).Children(func() {
			hRow(func() {
				mygoui.Icon(dIcons.palette).Style(style.Width(15), style.Height(15), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
				mygoui.Text(label("displayCtrl.profile.label")).Style(smallLabelStyle)
				if d.LockPaused {
					statusBadge(label("displayCtrl.profile.lockPaused"), toneWarning)
				}
			}, style.Gap(8), style.NoShrink(true))

			hRow(func() {
				if len(opts) > 0 {
					sel := mygoui.NewSignal(curLabel)
					watchChange(sel.Get, func(chosen string) {
						targetURL, found := valueForOption(opts, chosen)
						if !found || targetURL == d.ProfileURL {
							return
						}
						s.runDisplayAction(lang, func(ctx context.Context, svc DisplayControlService) error {
							return svc.SetProfile(ctx, uuid, targetURL)
						}, "", func() { sel.Set(curLabel) })
					})
					mygoui.Select(sel, optionLabels(opts)).
						Label(label("displayCtrl.profile.select", name)).
						Disabled(func() bool {
							return d.Slot == "" || s.displayBusy.Get() || s.displaySnap.Get().Pending != nil
						})
				} else if nameText := profileDisplayName(d.ProfileURL); nameText != "" {
					mygoui.Text(nameText).Style(style.FontSize(12.5), style.TextColor(style.Palette.Text))
				} else {
					mygoui.Text(label("displayCtrl.profile.unavailable")).Style(mutedTextStyle)
				}

				// Compact lock switch
				lockSig := mygoui.NewSignal(d.Locked)
				watchChange(lockSig.Get, func(next bool) {
					if next == d.Locked {
						return
					}
					s.runDisplayAction(lang, func(ctx context.Context, svc DisplayControlService) error {
						return svc.SetProfileLocked(ctx, uuid, next)
					}, "", func() { lockSig.Set(d.Locked) })
				})
				hRow(func() {
					mygoui.Icon(dIcons.lock).Style(
						style.Width(13),
						style.Height(13),
						style.NoShrink(true),
						style.Dynamic(func() style.Attr {
							tk := TokensFor(mygoui.Current().Theme().Dark)
							if d.Locked {
								return style.TextColor(tk.Accent)
							}
							return style.TextColor(tk.TextMuted)
						}),
					)
					mygoui.Switch(lockSig, label("displayCtrl.profile.lock")).
						Label(label("displayCtrl.profile.lockLabel", name)).
						Disabled(func() bool {
							return d.Slot == "" || d.ProfileURL == "" || s.displayBusy.Get() || s.displaySnap.Get().Pending != nil
						})
				}, style.Gap(5), style.NoShrink(true))

				if d.FactoryURL != "" {
					mygoui.Button(label("displayCtrl.profile.restoreFactory")).
						Label(label("displayCtrl.profile.restoreFactoryLabel", name)).
						Style(style.NoShrink(true)).
						Disabled(func() bool {
							return d.Slot == "" || d.ProfileURL == d.FactoryURL || s.displayBusy.Get() || s.displaySnap.Get().Pending != nil
						}).
						OnClick(func() {
							s.runDisplayAction(lang, func(ctx context.Context, svc DisplayControlService) error {
								return svc.RestoreFactoryProfile(ctx, uuid)
							}, "", nil)
						})
				}
			}, style.Gap(8), style.Wrap(true))
		})
	})
}

func (s *appState) runDisplayAction(lang domain.Language, fn func(context.Context, DisplayControlService) error, successMsg string, onErr func()) {
	svc := s.opts.DisplayCtrl
	if svc == nil || s.displayBusy.Peek() {
		return
	}
	s.displayBusy.Set(true)
	s.runAsync(func() {
		ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
		err := fn(ctx, svc)
		cancel()
		snap := svc.Snapshot()
		s.post(func() {
			s.displayBusy.Set(false)
			s.displaySnap.Set(snap)
			if err != nil {
				if onErr != nil {
					onErr()
				}
				s.toastError(displayCtrlErrorText(s.tr, lang, err))
				return
			}
			if successMsg != "" {
				s.toast(successMsg)
			}
		})
	})
}

func needsDisplayRestore(snap displayctrl.Snapshot) bool {
	if snap.Pending != nil {
		return true
	}
	for _, d := range snap.Displays {
		if d.Disabled || d.Dimmed {
			return true
		}
	}
	return false
}

func hasBackupDisplay(displays []displayctrl.Display, uuid string) bool {
	for _, d := range displays {
		if d.UUID != uuid && d.Physical && d.Active && !d.Mirrored && !d.Asleep && !d.Dimmed && !d.Disabled {
			return true
		}
	}
	return false
}

func displayUsesDimToggle(displays []displayctrl.Display, d displayctrl.Display) bool {
	if d.Dimmed {
		return true
	}
	if d.Disabled || !d.Active {
		return false
	}
	return !hasBackupDisplay(displays, d.UUID)
}

func displayDisplayName(tr *i18n.Translator, lang domain.Language, d displayctrl.Display) string {
	if name := strings.TrimSpace(d.Name); name != "" {
		return name
	}
	return t(tr, lang, "displayCtrl.unnamed")
}

func brightnessPercent(v float32) int {
	if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
		return 0
	}
	return clampPercent(float64(v) * 100)
}

func clampPercent(v float64) int {
	n := int(math.Round(v))
	if n < 0 {
		return 0
	}
	if n > 100 {
		return 100
	}
	return n
}

func formatRefreshRate(hz float64) string {
	if hz <= 0 || math.IsNaN(hz) || math.IsInf(hz, 0) {
		return ""
	}
	rounded := math.Round(hz)
	if math.Abs(hz-rounded) < 0.05 {
		return fmt.Sprintf("%.0fHz", rounded)
	}
	return fmt.Sprintf("%.1fHz", hz)
}

func formatScaleFactor(scale float64) string {
	if scale <= 0 || math.IsNaN(scale) || math.IsInf(scale, 0) {
		return ""
	}
	rounded := math.Round(scale)
	if math.Abs(scale-rounded) < 0.05 {
		return fmt.Sprintf("%.0f×", rounded)
	}
	return fmt.Sprintf("%.1f×", scale)
}

func formatModeSummary(m displayctrl.Mode, hiDPILabel string) string {
	if m.Width <= 0 || m.Height <= 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d×%d", m.Width, m.Height)
	if m.HiDPI {
		b.WriteByte(' ')
		b.WriteString(hiDPILabel)
	}
	if hz := formatRefreshRate(m.RefreshRate); hz != "" {
		b.WriteString(" · ")
		b.WriteString(hz)
	}
	return b.String()
}

func sortDisplayModes(modes []displayctrl.Mode) []displayctrl.Mode {
	out := slices.Clone(modes)
	slices.SortStableFunc(out, func(a, b displayctrl.Mode) int {
		if a.Width != b.Width {
			if a.Width > b.Width {
				return -1
			}
			return 1
		}
		if a.Height != b.Height {
			if a.Height > b.Height {
				return -1
			}
			return 1
		}
		if a.HiDPI != b.HiDPI {
			if a.HiDPI {
				return -1
			}
			return 1
		}
		if a.RefreshRate != b.RefreshRate {
			if a.RefreshRate > b.RefreshRate {
				return -1
			}
			return 1
		}
		return 0
	})
	return out
}

func buildModeAccessibleLabels(modes []displayctrl.Mode, hiDPILabel string) []string {
	counts := make(map[string]int, len(modes))
	base := make([]string, len(modes))
	for i, m := range modes {
		lbl := formatModeSummary(m, hiDPILabel)
		base[i] = lbl
		counts[lbl]++
	}
	out := make([]string, len(modes))
	for i, m := range modes {
		lbl := base[i]
		if counts[lbl] > 1 && m.PixelWidth > 0 && m.PixelHeight > 0 {
			lbl = fmt.Sprintf("%s (%d×%d px)", lbl, m.PixelWidth, m.PixelHeight)
		}
		out[i] = lbl
	}
	return out
}

func profileDisplayName(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	p := trimmed
	if u, err := url.Parse(trimmed); err == nil && u.Path != "" {
		p = u.Path
	}
	base := filepath.Base(p)
	ext := strings.ToLower(filepath.Ext(base))
	if ext == ".icc" || ext == ".icm" {
		base = strings.TrimSuffix(base, filepath.Ext(base))
	}
	return strings.TrimSpace(base)
}

func buildProfileOptions(profiles []string, activeURL string) []selectOption {
	urls := slices.Clone(profiles)
	if activeURL != "" && !slices.Contains(urls, activeURL) {
		urls = append(urls, activeURL)
	}
	if len(urls) == 0 {
		return nil
	}
	counts := make(map[string]int, len(urls))
	names := make([]string, len(urls))
	for i, raw := range urls {
		name := profileDisplayName(raw)
		if name == "" {
			name = raw
		}
		names[i] = name
		counts[name]++
	}
	opts := make([]selectOption, len(urls))
	for i, raw := range urls {
		lbl := names[i]
		if counts[lbl] > 1 {
			if u, err := url.Parse(raw); err == nil && u.Path != "" {
				parent := filepath.Base(filepath.Dir(u.Path))
				if parent != "" && parent != "." && parent != string(filepath.Separator) {
					lbl = fmt.Sprintf("%s (%s)", lbl, parent)
				}
			}
		}
		opts[i] = selectOption{Label: lbl, Value: raw}
	}
	return opts
}

func profileLabelForURL(opts []selectOption, rawURL string) string {
	for _, o := range opts {
		if o.Value == rawURL {
			return o.Label
		}
	}
	if len(opts) > 0 {
		return opts[0].Label
	}
	return profileDisplayName(rawURL)
}

func displayCtrlErrorText(tr *i18n.Translator, lang domain.Language, err error) string {
	switch {
	case errors.Is(err, displayctrl.ErrUnsupported):
		return t(tr, lang, "displayCtrl.err.unsupported")
	case errors.Is(err, displayctrl.ErrLastActiveDisplay):
		return t(tr, lang, "displayCtrl.err.lastActive")
	case errors.Is(err, displayctrl.ErrDisplay):
		return t(tr, lang, "displayCtrl.err.display")
	case errors.Is(err, displayctrl.ErrModeSwitch):
		return t(tr, lang, "displayCtrl.err.modeSwitch")
	case errors.Is(err, displayctrl.ErrVerify):
		return t(tr, lang, "displayCtrl.err.verify")
	case errors.Is(err, displayctrl.ErrInvalid):
		return t(tr, lang, "displayCtrl.err.invalid")
	case errors.Is(err, displayctrl.ErrClosed):
		return t(tr, lang, "displayCtrl.err.closed")
	default:
		return t(tr, lang, "displayCtrl.err.failed", strings.TrimSpace(err.Error()))
	}
}
