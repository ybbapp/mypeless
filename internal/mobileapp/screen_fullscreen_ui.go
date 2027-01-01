package mobileapp

import (
	"fmt"
	"math"
	"time"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

func (a *app) fullscreenDesktop() {
	ctx := ui.Current()
	size := ctx.Size()
	safeArea := ctx.SafeArea()
	v := &a.desktop

	toggleZoom := func() {
		a.lastActivity = ctx.Now()
		a.toggleScreenZoom()
		if a.pad.haptic != nil {
			a.pad.haptic.Selection()
		}
	}
	cycleZoomLevel := func() {
		a.lastActivity = ctx.Now()
		a.cycleScreenZoomLevel()
		if a.pad.haptic != nil {
			a.pad.haptic.Selection()
		}
	}
	exitFullscreen := func() {
		a.lastActivity = ctx.Now()
		a.closeQualityMenu()
		a.exitScreenToHome(size.Get().Width > size.Get().Height)
	}

	computeLayout := func() fullscreenLayout {
		a.revision.Get()
		sz := size.Get()
		in := safeArea.Get()
		kbdOpen := a.keyboardOpen.Get() || a.composerModeValue() == "keyboard"
		kbdH := float32(0)
		if a.builtinKbdHeight != nil && a.isBuiltinKeyboardActive() {
			kbdH = a.builtinKbdHeight.Get()
		}
		return resolveFullscreenLayout(fullscreenLayoutInput{
			ViewportW:        sz.Width,
			ViewportH:        sz.Height,
			SafeTop:          in.Top,
			SafeBottom:       in.Bottom,
			SafeLeft:         in.Left,
			SafeRight:        in.Right,
			StreamW:          v.state.Width,
			StreamH:          v.state.Height,
			KeyboardOpen:     kbdOpen,
			BuiltinKeyboardH: kbdH,
			MirrorHand:       a.prefs.FullscreenMirrorHand,
			FoldSplitY:       v.foldSplitY,
		})
	}

	type shellKey struct {
		mode            fullscreenDockMode
		mirrorHand      bool
		wingCols        int
		bottomStrip     fullscreenBottomStripMode
		tightWing       bool
		padLandscapeKbd bool
	}

	ui.OnCleanup(func() {
		a.closeQualityMenu()
		a.setFullscreenSystemBars(false)
	})

	ui.Box().Label("全屏背景").Style(
		s.Position(s.Absolute),
		s.Top(0), s.Left(0), s.Right(0), s.Bottom(0),
		s.Background(s.Hex("#050810")),
		s.Overflow(s.Clip),
		s.Dynamic(func() s.Attr {
			sz := size.Get()
			in := safeArea.Get()
			top, right, bottom, left := fullscreenOuterInsets(sz.Width, sz.Height, in.Top, in.Right, in.Bottom, in.Left)
			return s.Padding(top, right, bottom, left)
		}),
	).Children(func() {
		ui.DynamicOn(func() shellKey {
			l := computeLayout()
			return shellKey{
				mode:            l.Mode,
				mirrorHand:      l.MirrorHand,
				wingCols:        l.WingCols,
				bottomStrip:     l.BottomStrip,
				tightWing:       l.TightWing,
				padLandscapeKbd: l.PadLandscapeKeyboard,
			}
		}, func(key shellKey) {
			switch key.mode {
			case fullscreenDockTopStage:
				a.renderFullscreenTopStage(computeLayout, key.padLandscapeKbd, toggleZoom, cycleZoomLevel, exitFullscreen)
			case fullscreenDockSideRail:
				a.renderFullscreenSideRail(computeLayout, key.mirrorHand, key.bottomStrip, toggleZoom, cycleZoomLevel, exitFullscreen)
			default:
				a.renderFullscreenDualWing(computeLayout, key.mirrorHand, key.wingCols, key.bottomStrip, key.tightWing, toggleZoom, cycleZoomLevel, exitFullscreen)
			}
		})
	})
}

func (a *app) fullscreenStageBox(rounded bool, extra ...s.Attr) {
	ctx := ui.Current()
	v := &a.desktop
	attrs := []s.Attr{
		s.Background(s.Hex("#050810")),
		s.Overflow(s.Clip),
		s.Align(s.Center),
		s.Justify(s.Center),
	}
	if rounded {
		attrs = append(attrs,
			s.Radius(12),
			s.BorderWidth(1),
			s.BorderColor(s.Hex("#F8FAFC").Alpha(0.06)),
		)
	}
	attrs = append(attrs, extra...)
	ui.Column().Style(attrs...).Children(func() {
		area := ui.Box().KeepFocus().Label("桌面画面").Style(
			s.Position(s.Absolute), s.Top(0), s.Left(0), s.Bottom(0), s.Right(0),
		)
		v.surface = &area
		ui.OnCleanup(func() {
			if v.surface == &area {
				v.surface = nil
				v.lastDrawStage = ui.Rect{}
				v.lastCursorStage = ui.Rect{}
				v.touching = false
			}
		})
		area.Draw(func(p *ui.Painter, r ui.Rect) {
			if r.W > 0 && r.H > 0 {
				v.lastDrawStage = r
				if a.pad.size == (point{}) {
					a.pad.size = point{float64(r.W), float64(r.H)}
				}
			}
			v.inStageDraw = true
			a.syncViewportForStage(r)
			v.inStageDraw = false
			img := v.viewportFrameRect(r)
			if v.texture != nil {
				p.Image(v.texture, img, ui.FillBox)
				a.drawLocalCursor(p, img)
			} else if v.bitmap != nil {
				p.Image(v.bitmap, img, ui.FillBox)
				a.drawLocalCursor(p, img)
			}
			a.drawVirtualTrackpadOverlay(p, ctx, r)
			a.drawFullscreenEdgeScrollIndicator(p, ctx, r)
			a.drawPadAppSwitcherOverlay(p, ctx, r)
		})
		area.OnPinch(func(p ui.Pinch) { a.handlePinchFallback(p, ctx.Now()) })
		a.fullscreenPad(area)
		a.renderScreenNotice()
		a.renderScreenToast()
		a.screenMetricsHUDOverlay()
		a.fullscreenFocusBanner()
		a.renderFullscreenCmdSubbar()
		a.captionSlot(nil)
	})
}

func (a *app) fullscreenBackLabel(ctx *ui.Context) string {
	return i18n.T(a.resolveLocale(ctx), "desktop.backToTrackpad")
}

func (a *app) isDesktopEdgeScrollEnabled(stage ui.Rect) bool {
	if !a.desktop.open || stage.W < fullscreenEdgeScrollMinW || stage.H < 80 {
		return false
	}
	// Tablets (iPad / Android tablet) keep edge scroll available across
	// portrait, landscape side-rail, landscape keyboard, and split-view.
	if a.desktop.isTablet() {
		return true
	}
	if a.desktop.viewportW > 0 && a.desktop.viewportH > 0 {
		return a.desktop.viewportH >= a.desktop.viewportW
	}
	return stage.H >= stage.W
}

func (a *app) drawFullscreenEdgeScrollIndicator(p *ui.Painter, ctx *ui.Context, r ui.Rect) {
	if !a.isDesktopEdgeScrollEnabled(r) {
		return
	}
	pad := &a.pad
	if pad.switching || pad.SwitchCancelActive {
		return
	}
	edgeLeft := a.prefs.FullscreenMirrorHand
	edgeW := float32(pad.visualEdgeWidth())
	active := pad.edgeScrolling() || edgeW > padEdgeWidth+0.8
	if !active {
		// Ultra-quiet resting scroll rail indicator along the safe scroll edge:
		// subtle dark halo + crisp hairline pill so it remains legible over both
		// light and dark Mac desktops without obstructing content.
		barH := min(float32(68), max(float32(24), r.H*0.16))
		barW := float32(2.5)
		barAlpha := float32(0.30)
		if a.desktop.isTablet() && r.W >= 680 {
			barH = min(float32(92), max(float32(32), r.H*0.18))
			barW = 3.0
			barAlpha = 0.38
		}
		barY := r.Y + (r.H-barH)/2
		barX := r.X + r.W - 6.5 - barW
		if edgeLeft {
			barX = r.X + 6.5
		}
		haloW := barW + 2.5
		p.Fill(ui.Rect{X: barX - 1.25, Y: barY - 2, W: haloW, H: barH + 4}, s.Hex("#050810").Alpha(0.36), haloW/2)
		p.Fill(ui.Rect{X: barX, Y: barY, W: barW, H: barH}, s.Hex("#F8FAFC").Alpha(barAlpha), barW/2)
		return
	}

	t := min(float32(1), max(float32(0), (edgeW-padEdgeWidth)/float32(padEdgeExpandedWidth-padEdgeWidth)))
	// Subtle translucent edge aura confirming active edge-scroll lock without obscuring the desktop.
	bandW := 14 + 14*t
	bandX := r.X + r.W - bandW - 2
	if edgeLeft {
		bandX = r.X + 2
	}
	p.Fill(ui.Rect{X: bandX, Y: r.Y + 8, W: bandW, H: max(float32(16), r.H-16)}, s.Hex("#60A5FA").Alpha(0.08+0.08*t), 10)

	trackW := 5 + 3*t
	trackH := min(r.H-24, 108+48*t)
	trackX := r.X + r.W - trackW - 5
	if edgeLeft {
		trackX = r.X + 5
	}
	trackY := r.Y + (r.H-trackH)/2
	p.Fill(ui.Rect{X: trackX, Y: trackY, W: trackW, H: trackH}, s.Hex("#60A5FA").Alpha(0.18+0.14*t), trackW/2)

	thumbH := max(float32(28), trackH*0.42)
	thumbCenterY := r.Y + r.H/2
	if pad.down && pad.edge && r.H > 0 {
		thumbCenterY = r.Y + float32(pad.last.y)
	}
	thumbY := min(trackY+trackH-thumbH, max(trackY, thumbCenterY-thumbH/2))
	thumbW := float32(3)
	thumbX := trackX + (trackW-thumbW)/2
	p.Fill(ui.Rect{X: thumbX, Y: thumbY, W: thumbW, H: thumbH}, s.Hex("#93C5FD").Alpha(0.80+0.20*t), 1.5)

	if pad.edgeScrolling() {
		lang := a.resolveLocale(ctx)
		key := "screen.edgeScroll.hud"
		if edgeLeft {
			key = "screen.edgeScroll.hudLeft"
		}
		hud := i18n.T(lang, key)
		layout := ctx.ShapeText(hud, s.Of(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextAlign(s.Center), s.MaxLines(1)), max(float32(96), r.W-48))
		pillW := layout.Width + 20
		pill := ui.Rect{X: r.X + (r.W-pillW)/2, Y: r.Y + 10, W: pillW, H: 24}
		p.Fill(pill, s.Hex("#0F172A").Alpha(0.88), 12)
		p.Border(pill, s.Hex("#60A5FA").Alpha(0.42), 1, 12)
		p.Text(layout, pill.X+(pill.W-layout.Width)/2, pill.Y+(pill.H-layout.Height)/2, s.Hex("#BFDBFE"))
	}
}

func (a *app) renderFullscreenCmdSubbar() {
	ctx := ui.Current()
	type subKey struct {
		tool      string
		landscape bool
		kbdOpen   bool
	}
	ui.DynamicOn(func() subKey {
		tool := ""
		if a.toolsSig != nil {
			tool = a.toolsSig.Get()
		}
		sz := ctx.Size().Get()
		kbdOpen := (a.keyboardOpen != nil && a.keyboardOpen.Get()) || a.composerModeValue() == "keyboard"
		return subKey{
			tool:      tool,
			landscape: sz.Width > sz.Height,
			kbdOpen:   kbdOpen,
		}
	}, func(st subKey) {
		if st.tool != "命令" || !st.landscape || st.kbdOpen {
			return
		}
		sendCmd := func(key string) {
			a.fullscreenSendKey(key, "cmd")
			a.setTools("")
		}
		ui.Box().PassThrough(true).Style(
			s.Position(s.Absolute), s.Bottom(10), s.Left(12), s.Right(12),
			s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			ui.Row().KeepFocus().Label("全屏命令快捷栏").Style(
				s.Height(38), s.Padding(3, 6), s.Gap(5), s.Align(s.Center),
				s.Radius(radiusPill),
				s.Background(s.Hex("#0F172A").Alpha(0.94)),
				s.BorderWidth(1), s.BorderColor(s.Hex("#60A5FA").Alpha(0.36)),
			).Children(func() {
				a.fullscreenDarkTextBtn("⌘C", func() { sendCmd("c") }, 44, 30, false)
				a.fullscreenDarkTextBtn("⌘V", func() { sendCmd("v") }, 44, 30, false)
				a.fullscreenDarkTextBtn("⌘Z", func() { sendCmd("z") }, 44, 30, false)
				a.fullscreenDarkTextBtn("⌘W", func() { sendCmd("w") }, 44, 30, false)
				a.fullscreenDarkTextBtn("⌘R", func() { sendCmd("r") }, 44, 30, false)
				a.fullscreenDarkIconBtn("关闭命令快捷栏", "close", func() {
					a.lastActivity = ctx.Now()
					a.setTools("")
				}, 30, 30)
			})
		})
	})
}

func (a *app) renderScreenNotice() {
	v := &a.desktop
	type noticeKey struct {
		text string
		code string
	}
	watch(a, func() noticeKey { return noticeKey{text: v.notice, code: v.noticeCode} }, func() {
		if v.notice == "" {
			return
		}
		ui.Column().KeepFocus().Style(s.Gap(10), s.Padding(18), s.Align(s.Center)).Children(func() {
			ui.Text(v.notice).Style(s.TextColor(s.Hex("#ffffff")), s.FontSize(14), s.LineHeight(1.4), s.TextAlign(s.Center))
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				switch v.noticeCode {
				case "decoder":
					button("重试", a.startScreen).Style(s.Grow(0), s.Basis(84), s.Height(36))
					button("切流畅模式重试", a.retryScreenSmooth).Style(s.Grow(0), s.Basis(136), s.Height(36), s.Background(accent), s.TextColor(s.Hex("#ffffff")), s.BorderWidth(0))
				case "screen_permission_required":
					button("我已开启，重试", a.startScreen).Style(s.Grow(0), s.Basis(140), s.Height(36), s.Background(accent), s.TextColor(s.Hex("#ffffff")), s.BorderWidth(0))
				default:
					button("重试", a.startScreen).Style(s.Grow(0), s.Basis(88), s.Height(36))
				}
			})
		})
	})
}

func (a *app) renderScreenToast() {
	v := &a.desktop
	watch(a, func() string { return v.toast }, func() {
		if v.toast == "" {
			return
		}
		ui.Box().PassThrough(true).Label("桌面轻提示").Style(
			s.Position(s.Absolute), s.Top(10), s.Left(12), s.Right(12),
			s.Align(s.Center), s.Justify(s.Center),
		).Children(func() {
			ui.Box().PassThrough(true).Style(
				s.Padding(6, 12), s.Radius(999),
				s.Background(s.Hex("#0F172A").Alpha(0.90)),
				s.BorderWidth(1), s.BorderColor(s.Hex("#60A5FA").Alpha(0.36)),
			).Children(func() {
				ui.Text(v.toast).PassThrough(true).Style(
					s.FontSize(12), s.FontWeight(s.Medium),
					s.TextColor(s.Hex("#F8FAFC")), s.TextAlign(s.Center), s.MaxLines(2),
				)
			})
		})
	})
}

func (a *app) fullscreenClipboardBtn(width, height float32) {
	ctx := ui.Current()
	a.fullscreenDarkIconBtn("跨端剪贴板", "clipboard", func() {
		a.lastActivity = ctx.Now()
		if a.pad.haptic != nil {
			a.pad.haptic.Selection()
		}
		a.toggleClipboardSheet()
	}, width, height)
}

func (a *app) fullscreenZoomToggleBtn(onClick func(), width, height float32) {
	ctx := ui.Current()
	type tKey struct {
		active bool
		lang   domain.Language
	}
	badge := a.desktop.ensureViewportBadge()
	ui.DynamicOn(func() tKey {
		a.revision.Get()
		return tKey{
			active: badge.Get() > 0,
			lang:   a.resolveLocale(ctx),
		}
	}, func(tk tKey) {
		key := "screen.zoom.toggle"
		if tk.active {
			key = "screen.zoom.reset"
		}
		a.fullscreenDarkTextBtn(i18n.T(tk.lang, key), onClick, width, height, tk.active)
	})
}

func (a *app) fullscreenZoomLevelBtn(onClick func(), width, height float32) {
	ctx := ui.Current()
	type zKey struct {
		active bool
		fit    bool
		level  float64
		lang   domain.Language
	}
	badge := a.desktop.ensureViewportBadge()
	ui.DynamicOn(func() zKey {
		a.revision.Get()
		badge.Get()
		return zKey{
			active: a.desktop.viewScale > viewportPanThreshold,
			fit:    a.isFitZoomDisplay(),
			level:  a.displayZoomLevel(),
			lang:   a.resolveLocale(ctx),
		}
	}, func(zk zKey) {
		var title string
		if zk.fit {
			title = i18n.T(zk.lang, "screen.zoom.fit")
		} else {
			title = fmt.Sprintf("%.2g×", zk.level)
		}
		a.fullscreenDarkTextBtn(title, onClick, width, height, zk.active)
	})
}

func (a *app) renderFullscreenTopStage(
	computeLayout func() fullscreenLayout,
	padLandscapeKbd bool,
	toggleZoom, cycleZoomLevel, exitFullscreen func(),
) {
	ctx := ui.Current()
	size := ctx.Size()
	safeArea := ctx.SafeArea()
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Hex("#050810"))).Children(func() {
		// 1. Clean top bar: [<] [缩放] [2.2×] ... [画质] [指标*] [剪贴板]
		// Preserves both independent "缩放" toggle and ratio ("2.2×") dual buttons.
		// Metrics button is strictly gated (zero footprint on Release Stable).
		// Hides top-bar clipboard when keyboard bar is open to avoid duplicate clipboard icons.
		ui.Row().KeepFocus().Label("全屏顶栏").Style(
			s.Width(s.Fill), s.Height(fullscreenTopBarH), s.NoShrink(true),
			s.Padding(4, 8), s.Gap(6), s.Align(s.Center),
			s.Background(s.Hex("#080C16")),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Hex("#F8FAFC").Alpha(0.06)),
		).Children(func() {
			a.fullscreenDarkIconBtn(a.fullscreenBackLabel(ctx), "back", exitFullscreen, 36, 32)
			a.fullscreenZoomToggleBtn(toggleZoom, 46, 32)
			a.fullscreenZoomLevelBtn(cycleZoomLevel, 46, 32)
			ui.Box().Style(s.Grow(1))
			a.fullscreenQualityMenuBtn(48, 32)
			a.fullscreenMetricsToggleBtn(34, 32)
			ui.Show(func() bool {
				return !padLandscapeKbd && !a.keyboardOpen.Get() && a.composerModeValue() != "keyboard"
			}, func() {
				a.fullscreenClipboardBtn(34, 32)
			})
		})

		// 2. Top-docked Mac screen viewport (unobscured, maximized canvas + virtual trackpad).
		ui.Box().Style(
			s.Width(s.Fill), s.Padding(4, 6, 0, 6),
			s.Dynamic(func() s.Attr {
				l := computeLayout()
				if l.StageFlexible {
					maxH := s.MaxHeight(s.Auto)
					if l.FoldCrease && l.StageHeight >= 120 {
						maxH = s.MaxHeight(l.StageHeight)
					}
					return s.Of(s.Grow(1), s.Basis(0), s.Height(s.Auto), s.MinHeight(120), s.NoShrink(false), maxH)
				}
				return s.Of(s.Grow(0), s.Basis(s.Auto), s.NoShrink(true), s.Height(l.StageHeight), s.MinHeight(0), s.MaxHeight(s.Auto))
			}),
		).Children(func() {
			a.fullscreenStageBox(true, s.Width(s.Fill), s.Height(s.Fill))
		})

		// 3. Crease clearance on unfolded foldables (iPhone Duo / Android Fold).
		ui.Box().Style(s.Width(s.Fill), s.NoShrink(true), s.Dynamic(func() s.Attr {
			l := computeLayout()
			return s.Height(l.CreaseGap)
		}))

		// 4. Bottom interactive deck.
		if padLandscapeKbd {
			ui.Column().Label("全屏下控区").Style(
				s.Width(s.Fill), s.NoShrink(true),
				s.Padding(4, 10, 4, 10), s.Gap(4),
			).Children(func() {
				a.ipadLandscapeKeyboardBar()
				a.builtinKeyboardSpacer()
			})
			return
		}

		ui.Column().Label("全屏下控区").Style(
			s.Width(s.Fill),
			s.Dynamic(func() s.Attr {
				l := computeLayout()
				if l.StageFlexible {
					return s.Of(s.Grow(0), s.Basis(s.Auto), s.NoShrink(true), s.Padding(6, 10, 6, 10), s.Gap(5), s.Justify(s.End))
				}
				return s.Of(s.Grow(1), s.Basis(0), s.NoShrink(false), s.Padding(6, 10, 6, 10), s.Gap(6), s.Justify(s.End))
			}),
		).Children(func() {
			ui.Show(func() bool {
				return !a.keyboardOpen.Get() && a.composerModeValue() != "keyboard" && computeLayout().BottomDeckH >= 136
			}, func() {
				ui.Box().Label("全屏底栏").Style(s.Width(s.Fill), s.NoShrink(true)).Children(func() {
					ui.DynamicOn(func() bool {
						sz := size.Get()
						in := safeArea.Get()
						top, _, bottom, _ := fullscreenOuterInsets(sz.Width, sz.Height, in.Top, in.Right, in.Bottom, in.Left)
						return sz.Height-top-bottom >= 560
					}, func(useDualDeck bool) {
						if useDualDeck {
							a.renderTouchBarDeck(true)
						} else {
							a.fullscreenSingleRowOLEDDeck()
						}
					})
				})
			})
			ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(4)).Children(a.remoteActions)
		})
	})
}

func (a *app) attachSwipeDownDismiss(el ui.Element) {
	var tracking bool
	var startX, startY float32
	el.OnPointer(func(e ui.PointerEvent) {
		switch e.Kind {
		case ui.PointerPress:
			tracking = true
			startX, startY = e.Window.X, e.Window.Y
		case ui.PointerMove:
			if !tracking {
				return
			}
			dy := e.Window.Y - startY
			dx := float32(math.Abs(float64(e.Window.X - startX)))
			if dy >= keyboardSwipeDismissMinPt && dy > dx*1.3 {
				tracking = false
				a.dismissKeyboard()
				if a.pad.haptic != nil {
					a.pad.haptic.Selection()
				}
			}
		case ui.PointerRelease, ui.PointerCancel:
			tracking = false
		}
	})
}

// ipadLandscapeKeyboardBar renders the single-row 48pt unified keyboard control
// bar for iPad landscape mode: left hide button + deduplicated i18n status
// capsule (or inline system TextArea), center modifiers & nav shortcuts, and
// right clipboard / attach / keyboard switch / voice / return controls.
func (a *app) ipadLandscapeKeyboardBar() {
	ctx := ui.Current()
	t := composerStrings(ctx)
	send := func() { a.sendKeyboard(t("lost")) }

	notice := ui.NewSignal("")
	var cancelNotice func()
	ui.OnCleanup(func() {
		if cancelNotice != nil {
			cancelNotice()
		}
	})

	paste := func() {
		a.lastActivity = ctx.Now()
		if a.isComposingInput() {
			return
		}
		if a.pad.haptic != nil {
			a.pad.haptic.Selection()
		}
		value := ctx.Clipboard().Text()
		if value == "" {
			notice.Set(t("empty"))
			if cancelNotice != nil {
				cancelNotice()
			}
			cancelNotice = ctx.After(1600*time.Millisecond, func() { notice.Set("") })
			return
		}
		if a.activeKeyboardSourcePeek() == keyboardSourceSystem && a.editor != nil {
			start, end := a.editor.TextSelection()
			if !a.editor.Focused() {
				start = utf8.RuneCountInString(a.text.Peek())
				end = start
			}
			a.editor.ReplaceText(start, end, value)
			return
		}
		if a.isMirrorEditing() {
			a.builtinMirrorInsert(value)
			return
		}
		if a.sendDirectTextChunks(value) {
			a.setBuiltinLastSent(value)
			if a.pad.haptic != nil {
				a.pad.haptic.Success()
			}
		}
	}

	bar := ui.Column().KeepFocus().Label("iPad紧凑键盘控制条").Style(
		s.Width(s.Fill), s.Height(54), s.NoShrink(true),
		s.Padding(0, 10, 3, 10),
		s.Radius(15), s.Background(s.Hex("#111726")),
		s.BorderWidth(1), s.BorderColor(s.Hex("#F8FAFC").Alpha(0.12)),
	)
	a.attachSwipeDownDismiss(bar)
	bar.Children(func() {
		// Top-edge swipe-down grab strip (>=36pt downward drag dismisses keyboard).
		handle := ui.Box().KeepFocus().Label("键盘下拉收起条").Style(
			s.Width(s.Fill), s.Height(8), s.NoShrink(true),
			s.Align(s.Center), s.Justify(s.Center),
		)
		a.attachSwipeDownDismiss(handle)
		handle.Children(func() {
			ui.Box().PassThrough(true).Style(
				s.Width(36), s.Height(3), s.Radius(1.5),
				s.Background(s.Hex("#F8FAFC").Alpha(0.18)),
			)
		})
		ui.Row().KeepFocus().Style(
			s.Width(s.Fill), s.Height(42), s.NoShrink(true),
			s.Gap(8), s.Align(s.Center),
		).Children(func() {
		// Left: Hide keyboard button + single deduplicated status capsule (or system input).
		ui.Box().KeepFocus().Role(ui.RoleButton).Label(t("hide")).OnClick(func() {
			a.lastActivity = ctx.Now()
			a.dismissKeyboard()
			if a.pad.haptic != nil {
				a.pad.haptic.Selection()
			}
		}).Style(
			s.Width(40), s.Height(40), s.NoShrink(true), s.Radius(11),
			s.Background(s.Hex("#3B82F6").Alpha(0.18)),
			s.BorderWidth(1), s.BorderColor(s.Hex("#60A5FA").Alpha(0.35)),
			s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.93)),
		).Draw(func(p *ui.Painter, r ui.Rect) {
			drawIcon(p, r, "keyboard-down", s.Hex("#93C5FD"))
		})

		// Deduplicated i18n status micro-badge / capsule (never duplicates secure or lock text).
		type capsuleKey struct {
			locked   bool
			active   string
			preedit  string
			cursor   int
			lastSent string
			mods     string
			lang     domain.Language
		}
		ui.DynamicOn(func() capsuleKey {
			a.revision.Get()
			if a.mirrorTick != nil {
				a.mirrorTick.Get()
			}
			preedit := ""
			if a.builtinPreedit != nil {
				preedit = a.builtinPreedit.Get()
			}
			cursor := a.builtinPreeditCursorGet()
			lastSent := ""
			if a.builtinLastSent != nil {
				lastSent = a.builtinLastSent.Get()
			}
			active := ""
			if a.isMirrorActive() {
				if a.mirror.state.Secure {
					active = "secure"
				} else {
					active = "mirror:" + a.mirror.state.AppName
				}
			}
			return capsuleKey{
				locked:   a.mirror.screenLocked,
				active:   active,
				preedit:  preedit,
				cursor:   cursor,
				lastSent: lastSent,
				mods:     a.modifierHint(),
				lang:     a.resolveLocale(ctx),
			}
		}, func(st capsuleKey) {
			text, isWarning, hasBanner := a.inputMirrorBannerInfo(ctx, true)
			bg := s.Hex("#FFFFFF").Alpha(0.06)
			border := s.Hex("#FFFFFF").Alpha(0.10)
			fg := s.Hex("#CBD5E1")
			padX := float32(10)
			maxW := float32(180)
			fontSize := float32(12)
			switch {
			case st.mods != "":
				text = t("armed", st.mods)
				bg = s.Hex("#3B82F6").Alpha(0.20)
				border = s.Hex("#60A5FA").Alpha(0.42)
				fg = s.Hex("#93C5FD")
			case hasBanner:
				if isWarning {
					bg = s.Hex("#D97706").Alpha(0.20)
					border = s.Hex("#FBBF24").Alpha(0.42)
					fg = s.Hex("#FDE68A")
					padX = 8
					maxW = 96
					fontSize = 11.5
				} else {
					bg = s.Hex("#3B82F6").Alpha(0.18)
					border = s.Hex("#60A5FA").Alpha(0.36)
					fg = s.Hex("#BFDBFE")
				}
			case st.preedit != "":
				text = st.preedit
				bg = s.Hex("#3B82F6").Alpha(0.18)
				border = s.Hex("#60A5FA").Alpha(0.36)
				fg = s.Hex("#93C5FD")
			case st.lastSent != "":
				text = t("directSent", st.lastSent)
			default:
				text = i18n.T(st.lang, "mobile.keyboard.directShort")
			}
			ui.Box().KeepFocus().Label("键盘状态胶囊").Style(
				s.Height(32), s.MaxWidth(maxW), s.Padding(0, padX), s.NoShrink(true),
				s.Radius(radiusPill), s.Background(bg),
				s.BorderWidth(1), s.BorderColor(border),
				s.Align(s.Center), s.Justify(s.Center),
			).Children(func() {
				if st.mods == "" && !hasBanner && st.preedit != "" {
					if before, after, showCaret := formatPreeditWithCursor(st.preedit, st.cursor); showCaret {
						ui.Row().Style(s.Align(s.Center)).Children(func() {
							if before != "" {
								ui.Text(before).Style(
									s.FontSize(fontSize), s.FontWeight(s.Semibold), s.TextColor(fg),
									s.MaxLines(1), s.SingleLine(true), s.NoShrink(true),
								)
							}
							ui.Box().Style(s.Width(1.5), s.Height(14), s.Radius(0.75), s.Background(fg), s.NoShrink(true))
							if after != "" {
								ui.Text(after).Style(
									s.FontSize(fontSize), s.FontWeight(s.Semibold), s.TextColor(fg),
									s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"),
								)
							}
						})
						return
					}
				}
				ui.Text(text).Style(
					s.FontSize(fontSize), s.FontWeight(s.Semibold), s.TextColor(fg),
					s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"),
				)
			})
		})

		// If OS system keyboard is active on iPad landscape, mount a compact inline TextArea.
		ui.DynamicOn(a.activeKeyboardSource, func(source string) {
			if source != keyboardSourceSystem {
				return
			}
			editor := ui.TextAreaBase(a.text).Lines(1, 1).Placeholder(func() string {
				if mods := a.modifierHint(); mods != "" {
					return t("armed", mods)
				}
				return t("hint")
			})
			a.editor = editor
			wantFocus := a.pendingKeyboardFocus
			a.pendingKeyboardFocus = false
			focus := ui.NewSignal(wantFocus)
			if a.isMirrorEditing() && a.mirror.hasSelection {
				start, end := clampRuneSelection(a.text.Peek(), a.mirror.state.SelStart, a.mirror.state.SelEnd)
				editor.SetTextSelection(start, end)
			} else if wantFocus {
				end := utf8.RuneCountInString(a.text.Peek())
				editor.SetTextSelection(end, end)
			}
			a.bindKeyboardFocus(ctx, editor, focus)
			previous := a.text.Peek()
			ui.Watch(a.text.Get, func(text, _ string) {
				previous = text
				a.lastActivity = ctx.Now()
			})
			editor.OnChange(func() {
				a.lastActivity = ctx.Now()
				a.shortcut(previous)
				a.onMirrorEditorChange(editor)
			}).OnSubmit(func() {
				a.lastActivity = ctx.Now()
				send()
			}).Label(t("field")).FocusBind(focus, true).FocusRing(false).Style(
				s.Width(170), s.Height(36), s.Padding(5, 8), s.NoShrink(true),
				s.Radius(9), s.Background(s.Hex("#FFFFFF").Alpha(0.08)),
				s.FontSize(14), s.TextColor(s.Hex("#F8FAFC")), s.PlaceholderColor(s.Hex("#94A3B8")),
			)
		})

		// Center: Modifiers & navigation shortcuts in one spacious scrollable horizontal band.
		ui.Row().KeepFocus().Style(
			s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(42),
			s.Gap(5), s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.ScrollX),
		).Children(func() {
			for i, mod := range modifierOrder {
				m := mod
				glyph := modifierGlyphs[i]
				a.fullscreenModifierPill(m, glyph, 40).Style(s.Width(40), s.Basis(40), s.Grow(0))
			}
			ui.Box().Style(s.Width(1), s.NoShrink(true), s.Height(22), s.Background(s.Hex("#FFFFFF").Alpha(0.12)))
			a.fullscreenDarkTextBtn("Tab", func() { a.fullscreenSendKey("tab") }, 46, 40, false)
			a.fullscreenDarkTextBtn("Esc", func() { a.fullscreenSendKey("escape") }, 46, 40, false)
			a.fullscreenDarkBackspaceBtn(40).Style(s.Width(44), s.Basis(44), s.Grow(0))
			a.fullscreenDarkTextBtn("←", func() { a.fullscreenSendKey("left") }, 38, 40, false)
			a.fullscreenDarkTextBtn("↑", func() { a.fullscreenSendKey("up") }, 38, 40, false)
			a.fullscreenDarkTextBtn("↓", func() { a.fullscreenSendKey("down") }, 38, 40, false)
			a.fullscreenDarkTextBtn("→", func() { a.fullscreenSendKey("right") }, 38, 40, false)
		})

		// Right: Paste / Attach / Switch Keyboard / Voice / Prominent Wide Return.
		ui.Row().KeepFocus().Style(s.NoShrink(true), s.Height(42), s.Gap(6), s.Align(s.Center)).Children(func() {
			a.fullscreenDarkIconBtn(t("paste"), "clipboard-paste", paste, 40, 40)
			a.fullscreenDarkIconBtn(t("attach"), "paperclip", func() {
				a.lastActivity = ctx.Now()
				a.transfer(true)
			}, 40, 40)
			ui.DynamicOn(a.activeKeyboardSource, func(source string) {
				if !a.builtinKeyboardSupported {
					return
				}
				if source == keyboardSourceBuiltin {
					a.fullscreenDarkIconBtn(t("switchSystemKeyboard"), "globe", func() {
						a.switchKeyboardSource(keyboardSourceSystem)
					}, 40, 40)
				} else {
					a.fullscreenDarkIconBtn(t("switchBuiltinKeyboard"), "globe", func() {
						a.switchKeyboardSource(keyboardSourceBuiltin)
					}, 40, 40)
				}
			})
			ui.DynamicOn(a.activeKeyboardSource, func(source string) {
				if source == keyboardSourceBuiltin {
					return
				}
				watch(a, func() voiceView { return a.voiceControls() }, func() {
					st := a.voiceControls()
					icon := "mic"
					label := t("voice")
					if st.recording || st.starting {
						icon = "stop"
						label = t("stop")
					} else if st.skip {
						icon = "skip"
						label = t("skip")
					}
					btn := a.fullscreenDarkIconBtn(label, icon, func() {
						a.lastActivity = ctx.Now()
						switch {
						case st.recording || st.starting:
							a.stopVoice("stop")
							if a.pad.haptic != nil {
								a.pad.haptic.Light()
							}
						case st.skip:
							a.pad.send(command{Type: "dictation", Action: "skip"})
							if a.pad.haptic != nil {
								a.pad.haptic.Light()
							}
						case !st.busy:
							if a.muted {
								a.setMuted(false)
							}
							a.startVoice()
						}
					}, 42, 40)
					if st.recording {
						btn.Style(s.Background(s.Hex("#0D9488")), s.BorderWidth(0))
					}
				})
			})
			ui.Box().KeepFocus().Role(ui.RoleButton).Label(t("return")).OnClick(send).Style(
				s.Width(64), s.Height(42), s.NoShrink(true), s.Radius(14),
				s.Background(s.Hex("#3B82F6")),
				s.Align(s.Center), s.Justify(s.Center),
				s.Pressed(s.Scale(.94)),
			).Draw(func(p *ui.Painter, r ui.Rect) {
				drawIcon(p, r, "enter-lg", s.Hex("#FFFFFF"))
			})
		})
		})
	})

	ui.Show(func() bool { return notice.Get() != "" }, func() {
		ui.Text(notice.Get).KeepFocus().Style(
			s.Position(s.Absolute), s.Bottom(s.Percent(100)), s.Translate(0, -8), s.Right(12),
			s.FontSize(12.5), s.Padding(5, 10),
			s.Background(s.Hex("#1E293B")), s.TextColor(s.Hex("#F8FAFC")),
			s.BorderWidth(1), s.BorderColor(s.Hex("#F8FAFC").Alpha(0.16)), s.Radius(radiusControl),
		)
	})
}

func (a *app) fullscreenCenterStageColumn(bottomStrip fullscreenBottomStripMode) {
	if bottomStrip == fullscreenStripNone {
		a.fullscreenStageBox(false, s.Grow(1), s.Basis(0), s.Height(s.Fill))
		return
	}
	ui.Column().Style(
		s.Grow(1), s.Basis(0), s.Height(s.Fill), s.MinWidth(0),
		s.Background(s.Hex("#050810")),
	).Children(func() {
		a.fullscreenStageBox(false, s.Width(s.Fill), s.Grow(1), s.Basis(0))
		padV := float32(4)
		if bottomStrip == fullscreenStripSingle {
			padV = 2
		}
		ui.Box().KeepFocus().Label("全屏底栏").Style(
			s.Width(s.Fill), s.NoShrink(true),
			s.Padding(padV, 6, padV, 6),
			s.Background(s.Hex("#050810")),
		).Children(func() {
			if bottomStrip == fullscreenStripDual {
				a.renderTouchBarDeck(true)
			} else {
				a.fullscreenSingleRowOLEDDeck()
			}
		})
	})
}

func (a *app) renderFullscreenDualWing(
	computeLayout func() fullscreenLayout,
	mirrorHand bool,
	wingCols int,
	bottomStrip fullscreenBottomStripMode,
	tightWing bool,
	toggleZoom, cycleZoomLevel, exitFullscreen func(),
) {
	twoCol := wingCols >= 2
	ui.Row().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(s.Hex("#050810")),
		s.Align(s.Stretch),
	).Children(func() {
		padV, padH, gap := float32(6), float32(5), float32(6)
		if twoCol {
			padV, padH, gap = 8, 6, 6
		} else if tightWing {
			padV, padH, gap = 4, 5, 4
		}
		leftAttrs := []s.Attr{
			s.Height(s.Fill), s.NoShrink(true),
			s.Background(s.Hex("#080C16")),
			s.BorderWidth(0, 1, 0, 0), s.BorderColor(s.Hex("#F8FAFC").Alpha(0.06)),
			s.Padding(padV, padH), s.Gap(gap),
			s.Align(s.Stretch), s.Justify(s.SpaceBetween),
			s.Dynamic(func() s.Attr { return s.Width(computeLayout().LeftWingW) }),
		}
		rightAttrs := []s.Attr{
			s.Height(s.Fill), s.NoShrink(true),
			s.Background(s.Hex("#080C16")),
			s.BorderWidth(0, 0, 0, 1), s.BorderColor(s.Hex("#F8FAFC").Alpha(0.06)),
			s.Padding(padV, padH), s.Gap(gap),
			s.Align(s.Stretch), s.Justify(s.SpaceBetween),
			s.Dynamic(func() s.Attr { return s.Width(computeLayout().RightWingW) }),
		}

		// Left Wing
		ui.Column().KeepFocus().Label("左侧控栏").Style(leftAttrs...).Children(func() {
			if mirrorHand {
				if twoCol {
					a.renderFullscreenPrimaryWingTwoCol()
				} else {
					a.renderFullscreenPrimaryWingItems(false, tightWing)
				}
			} else {
				if twoCol {
					a.renderFullscreenUtilityWingTwoCol(toggleZoom, cycleZoomLevel, exitFullscreen)
				} else {
					a.renderFullscreenUtilityWingItems(tightWing, toggleZoom, cycleZoomLevel, exitFullscreen)
				}
			}
		})

		// Centered Mac Stage + optional OLED App Switcher / Touch Bar in vertical slack
		a.fullscreenCenterStageColumn(bottomStrip)

		// Right Wing
		ui.Column().KeepFocus().Label("右侧控栏").Style(rightAttrs...).Children(func() {
			if mirrorHand {
				if twoCol {
					a.renderFullscreenUtilityWingTwoCol(toggleZoom, cycleZoomLevel, exitFullscreen)
				} else {
					a.renderFullscreenUtilityWingItems(tightWing, toggleZoom, cycleZoomLevel, exitFullscreen)
				}
			} else {
				if twoCol {
					a.renderFullscreenPrimaryWingTwoCol()
				} else {
					a.renderFullscreenPrimaryWingItems(false, tightWing)
				}
			}
		})
	})
}

func (a *app) renderFullscreenSideRail(
	computeLayout func() fullscreenLayout,
	mirrorHand bool,
	bottomStrip fullscreenBottomStripMode,
	toggleZoom, cycleZoomLevel, exitFullscreen func(),
) {
	renderRail := func(widthFn func() float32, onLeft bool) {
		borderW := s.BorderWidth(0, 0, 0, 1)
		if onLeft {
			borderW = s.BorderWidth(0, 1, 0, 0)
		}
		ui.Column().KeepFocus().Label("侧边控轨").Style(
			s.Height(s.Fill), s.NoShrink(true),
			s.Background(s.Hex("#080C16")),
			borderW, s.BorderColor(s.Hex("#F8FAFC").Alpha(0.06)),
			s.Padding(12, 7), s.Gap(8),
			s.Align(s.Stretch), s.Justify(s.SpaceBetween),
			s.Dynamic(func() s.Attr { return s.Width(widthFn()) }),
		).Children(func() {
			a.renderFullscreenSideRailItems(toggleZoom, cycleZoomLevel, exitFullscreen)
		})
	}

	ui.Row().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(s.Hex("#050810")),
		s.Align(s.Stretch),
	).Children(func() {
		if mirrorHand {
			renderRail(func() float32 { return computeLayout().LeftWingW }, true)
			a.fullscreenCenterStageColumn(bottomStrip)
		} else {
			a.fullscreenCenterStageColumn(bottomStrip)
			renderRail(func() float32 { return computeLayout().RightWingW }, false)
		}
	})
}

func (a *app) fullscreenSendKey(name string, fixedMods ...string) {
	ctx := ui.Current()
	a.lastActivity = ctx.Now()
	mods := fixedMods
	if len(mods) == 0 {
		mods = a.activeModifiers()
	}
	if a.pad.send(command{Type: "key", Key: name, Modifiers: mods}) {
		a.pad.haptic.Light()
		if len(fixedMods) == 0 {
			a.consumeOnceModifiers()
		}
	}
}

func (a *app) renderFullscreenUtilityWingItems(tight bool, toggleZoom, cycleZoomLevel, exitFullscreen func()) {
	ctx := ui.Current()
	btnH, leadH := float32(36), float32(38)
	if tight {
		btnH, leadH = 32, 34
	}
	a.fullscreenDarkIconBtn(a.fullscreenBackLabel(ctx), "back", exitFullscreen, 0, leadH)
	a.fullscreenZoomToggleBtn(toggleZoom, 0, btnH)
	a.fullscreenZoomLevelBtn(cycleZoomLevel, 0, btnH)
	a.fullscreenQualityMenuBtn(0, btnH)
	a.fullscreenMetricsToggleBtn(0, btnH)
	a.fullscreenClipboardBtn(0, btnH)
	a.fullscreenCmdKeyPill(btnH)
}

func (a *app) renderFullscreenPrimaryWingItems(tallVoice, tight bool) {
	ctx := ui.Current()
	btnH, leadH := float32(36), float32(38)
	if tight {
		btnH, leadH = 32, 32
	}
	// Contextual cancel button while recording / starting / cancellable.
	watch(a, func() bool {
		st := a.voiceControls()
		return st.recording || st.starting || st.cancellable
	}, func() {
		st := a.voiceControls()
		if !(st.recording || st.starting || st.cancellable) {
			return
		}
		a.fullscreenDangerIconBtn("取消听写", "close", func() {
			a.lastActivity = ctx.Now()
			if a.voiceControls().recording || a.starting {
				a.stopVoice("cancel")
			} else {
				a.pad.send(command{Type: "dictation", Action: "cancel"})
			}
			a.pad.haptic.Light()
		}, min(float32(34), btnH))
	})

	a.fullscreenVerticalVoiceButton(tallVoice)

	a.fullscreenDarkIconBtn("展开键盘", "keyboard", func() {
		a.lastActivity = ctx.Now()
		a.pad.haptic.Selection()
		a.setComposerMode("keyboard", true)
	}, 0, leadH)

	a.fullscreenDarkIconBtn("回车", "enter", func() { a.fullscreenSendKey("enter") }, 0, btnH)

	a.fullscreenDarkBackspaceBtn(btnH)

	a.fullscreenDarkTextBtn("Esc", func() { a.fullscreenSendKey("escape") }, 0, btnH, false)

	a.fullscreenDarkIconBtn("传图", "photo", func() {
		a.lastActivity = ctx.Now()
		a.transfer(true)
	}, 0, btnH)
}

func (a *app) renderFullscreenUtilityWingTwoCol(toggleZoom, cycleZoomLevel, exitFullscreen func()) {
	ctx := ui.Current()
	const rowH float32 = 38
	ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			a.fullscreenDarkIconBtn(a.fullscreenBackLabel(ctx), "back", exitFullscreen, 0, rowH).Style(s.Grow(1), s.Basis(0))
			ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenClipboardBtn(0, rowH) })
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenZoomToggleBtn(toggleZoom, 0, rowH) })
			ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenZoomLevelBtn(cycleZoomLevel, 0, rowH) })
		})
		ui.DynamicOn(func() bool {
			a.revision.Get()
			return a.screenDiagnosticsAllowed()
		}, func(showMetrics bool) {
			if showMetrics {
				ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
					ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenQualityMenuBtn(0, rowH) })
					ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenMetricsToggleBtn(0, rowH) })
				})
				return
			}
			a.fullscreenQualityMenuBtn(0, rowH)
		})
	})
	ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.NoShrink(true)).Children(func() {
		a.fullscreenCmdKeyPill(rowH)
	})
}

func (a *app) renderFullscreenPrimaryWingTwoCol() {
	ctx := ui.Current()
	const rowH float32 = 38
	watch(a, func() bool {
		st := a.voiceControls()
		return st.recording || st.starting || st.cancellable
	}, func() {
		st := a.voiceControls()
		if !(st.recording || st.starting || st.cancellable) {
			return
		}
		a.fullscreenDangerIconBtn("取消听写", "close", func() {
			a.lastActivity = ctx.Now()
			if a.voiceControls().recording || a.starting {
				a.stopVoice("cancel")
			} else {
				a.pad.send(command{Type: "dictation", Action: "cancel"})
			}
			a.pad.haptic.Light()
		}, 34)
	})

	a.fullscreenVerticalVoiceButton(false)

	ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
		a.fullscreenDarkIconBtn("展开键盘", "keyboard", func() {
			a.lastActivity = ctx.Now()
			a.pad.haptic.Selection()
			a.setComposerMode("keyboard", true)
		}, 0, rowH).Style(s.Grow(1), s.Basis(0))
		a.fullscreenDarkIconBtn("传图", "photo", func() {
			a.lastActivity = ctx.Now()
			a.transfer(true)
		}, 0, rowH).Style(s.Grow(1), s.Basis(0))
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
		a.fullscreenDarkIconBtn("回车", "enter", func() { a.fullscreenSendKey("enter") }, 0, rowH).Style(s.Grow(1), s.Basis(0))
		a.fullscreenDarkBackspaceBtn(rowH).Style(s.Grow(1), s.Basis(0))
	})
	a.fullscreenDarkTextBtn("Esc", func() { a.fullscreenSendKey("escape") }, 0, rowH, false)
}

func (a *app) renderFullscreenSideRailItems(toggleZoom, cycleZoomLevel, exitFullscreen func()) {
	ctx := ui.Current()

	// Top cluster: Back + Clipboard, independent Zoom toggle + Zoom ratio, Quality (+ gated Metrics).
	ui.Column().Style(s.Width(s.Fill), s.Gap(7), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			a.fullscreenDarkIconBtn(a.fullscreenBackLabel(ctx), "back", exitFullscreen, 0, 44).Style(s.Grow(1), s.Basis(0))
			ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenClipboardBtn(0, 44) })
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenZoomToggleBtn(toggleZoom, 0, 42) })
			ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenZoomLevelBtn(cycleZoomLevel, 0, 42) })
		})
		ui.DynamicOn(func() bool {
			a.revision.Get()
			return a.screenDiagnosticsAllowed()
		}, func(showMetrics bool) {
			if showMetrics {
				ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenQualityMenuBtn(0, 40) })
					ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenMetricsToggleBtn(0, 40) })
				})
				return
			}
			a.fullscreenQualityMenuBtn(0, 40)
		})
	})

	// Middle focal cluster (6 keys): Voice CTA + Keyboard/Photo + full-width prominent Return + Backspace/Esc.
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Basis(0), s.Gap(9), s.Justify(s.Center)).Children(func() {
		watch(a, func() bool {
			st := a.voiceControls()
			return st.recording || st.starting || st.cancellable
		}, func() {
			st := a.voiceControls()
			if !(st.recording || st.starting || st.cancellable) {
				return
			}
			a.fullscreenDangerIconBtn("取消听写", "close", func() {
				a.lastActivity = ctx.Now()
				if a.voiceControls().recording || a.starting {
					a.stopVoice("cancel")
				} else {
					a.pad.send(command{Type: "dictation", Action: "cancel"})
				}
				a.pad.haptic.Light()
			}, 40)
		})
		a.fullscreenVerticalVoiceButton(true)
		ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			a.fullscreenDarkIconBtn("展开键盘", "keyboard", func() {
				a.lastActivity = ctx.Now()
				a.pad.haptic.Selection()
				a.setComposerMode("keyboard", true)
			}, 0, 46).Style(s.Grow(1), s.Basis(0))
			a.fullscreenDarkIconBtn("传图", "photo", func() {
				a.lastActivity = ctx.Now()
				a.transfer(true)
			}, 0, 46).Style(s.Grow(1), s.Basis(0))
		})
		ui.Box().KeepFocus().Role(ui.RoleButton).Label("回车").OnClick(func() {
			a.fullscreenSendKey("enter")
		}).Style(
			s.Width(s.Fill), s.Height(50), s.NoShrink(true),
			s.Radius(13),
			s.Background(s.Hex("#3B82F6").Alpha(0.22)),
			s.BorderWidth(1), s.BorderColor(s.Hex("#60A5FA").Alpha(0.42)),
			s.Align(s.Center), s.Justify(s.Center),
			s.Pressed(s.Scale(.95)),
			ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		).Draw(func(p *ui.Painter, r ui.Rect) {
			drawIcon(p, r, "enter-lg", s.Hex("#E0F2FE"))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			a.fullscreenDarkBackspaceBtn(46).Style(s.Grow(1), s.Basis(0))
			a.fullscreenDarkTextBtn("Esc", func() { a.fullscreenSendKey("escape") }, 0, 46, false).Style(s.Grow(1), s.Basis(0))
		})
	})

	// Bottom utility cluster (1 key): full-width ⌘ (tap = Cmd modifier, long-press = ⌘C/⌘V/⌘Z/⌘W/⌘R).
	ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.NoShrink(true)).Children(func() {
		a.fullscreenCmdKeyPill(44)
	})
}

func (a *app) fullscreenCmdKeyPill(height float32) ui.Element {
	ctx := ui.Current()
	var (
		pressing    bool
		longPressed bool
		pointerUsed bool
		holdCancel  func()
	)
	stopHoldTimer := func() {
		if holdCancel != nil {
			holdCancel()
			holdCancel = nil
		}
	}
	ui.OnCleanup(stopHoldTimer)
	onTap := func() {
		a.lastActivity = ctx.Now()
		a.tapModifier("cmd")
	}
	btn := ui.Box().KeepFocus().Role(ui.RoleButton).Label("⌘").OnPointer(func(e ui.PointerEvent) {
		a.lastActivity = ctx.Now()
		switch e.Kind {
		case ui.PointerPress:
			pointerUsed = true
			stopHoldTimer()
			pressing = true
			longPressed = false
			holdCancel = ctx.After(toolbarHoldDelay, func() {
				holdCancel = nil
				if !pressing {
					return
				}
				longPressed = true
				if a.tools == "命令" {
					a.setTools("")
				} else {
					a.setTools("命令")
				}
				if a.pad.haptic != nil {
					a.pad.haptic.Medium()
				}
			})
		case ui.PointerRelease:
			stopHoldTimer()
			if !pressing {
				return
			}
			wasLong := longPressed
			pressing = false
			longPressed = false
			if !wasLong {
				onTap()
			}
		case ui.PointerCancel:
			stopHoldTimer()
			pressing = false
			longPressed = false
		}
	}).OnClick(func() {
		if pointerUsed {
			pointerUsed = false
			return
		}
		onTap()
	}).Style(
		s.Width(s.Fill), s.Height(height), s.NoShrink(true),
		s.Radius(10), s.BorderWidth(1),
		s.Align(s.Center), s.Justify(s.Center),
		s.Pressed(s.Scale(.93)),
		ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		s.Dynamic(func() s.Attr {
			a.revision.Get()
			subOpen := a.toolsSig != nil && a.toolsSig.Get() == "命令"
			switch a.modifierState("cmd") {
			case "locked":
				return s.Of(s.Background(s.Hex("#2563EB")), s.BorderColor(s.Hex("#60A5FA")))
			case "once":
				return s.Of(s.Background(s.Hex("#3B82F6").Alpha(0.24)), s.BorderColor(s.Hex("#60A5FA").Alpha(0.48)))
			default:
				if subOpen {
					return s.Of(s.Background(s.Hex("#3B82F6").Alpha(0.24)), s.BorderColor(s.Hex("#60A5FA").Alpha(0.48)))
				}
				return s.Of(s.Background(s.Hex("#FFFFFF").Alpha(0.06)), s.BorderColor(s.Hex("#FFFFFF").Alpha(0.08)))
			}
		}),
	).Draw(func(p *ui.Painter, r ui.Rect) {
		if a.tools == "命令" {
			return
		}
		dotColor := s.Hex("#94A3B8").Alpha(0.65)
		if a.modifierState("cmd") == "locked" {
			dotColor = s.Hex("#FFFFFF").Alpha(0.65)
		}
		p.FillPath(new(ui.Path).Circle(r.X+r.W-holdDotInsetKey, r.Y+r.H-holdDotInsetKey, holdDotRadius), dotColor)
	}).Children(func() {
		watch(a, func() string { return a.modifierState("cmd") }, func() {
			title := "⌘"
			fg := s.Hex("#CBD5E1")
			switch a.modifierState("cmd") {
			case "locked":
				title = "⌘·"
				fg = s.Hex("#FFFFFF")
			case "once":
				fg = s.Hex("#93C5FD")
			}
			ui.Text(title).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1), s.TextAlign(s.Center))
		})
	})
	if a.toolsSig != nil {
		ui.Watch(a.toolsSig.Get, func(_, _ string) { btn.Repaint() })
	}
	return btn
}

func (a *app) fullscreenDarkBackspaceBtn(height float32) ui.Element {
	ctx := ui.Current()
	const repeatID = "fs-backspace"
	btn := ui.Box().KeepFocus().Role(ui.RoleButton).Label("⌫").Style(
		s.Width(s.Fill), s.Height(height), s.NoShrink(true),
		s.Radius(10),
		s.Background(s.Hex("#FFFFFF").Alpha(0.06)),
		s.BorderWidth(1), s.BorderColor(s.Hex("#FFFFFF").Alpha(0.08)),
		s.Align(s.Center), s.Justify(s.Center),
		s.Pressed(s.Scale(.93)),
		ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
	).Draw(func(p *ui.Painter, r ui.Rect) {
		drawIcon(p, r, "backspace", s.Hex("#CBD5E1"))
	})
	loop := ui.OnFrame(func(frame ui.Frame) bool {
		if !a.backspace.active || a.backspace.id != repeatID {
			return false
		}
		if fired, count := a.backspace.step(frame.Now); fired {
			a.sendRepeatKey(a.backspace.key, a.backspace.mods, count)
		}
		return a.backspace.active && a.backspace.id == repeatID
	})
	ui.OnCleanup(func() {
		if a.backspace.id == repeatID {
			a.backspace.release()
		}
	})
	var pointerUsed bool
	btn.OnPointer(func(e ui.PointerEvent) {
		switch e.Kind {
		case ui.PointerPress:
			pointerUsed = true
			a.repeatPointer = repeatID
			mods := a.activeModifiers()
			a.pressRepeatKey(ctx.Now(), repeatID, "backspace", mods...)
			a.consumeOnceModifiers()
			if a.backspace.active {
				loop.Start()
			}
		case ui.PointerRelease, ui.PointerCancel:
			a.releaseBackspace()
		}
	})
	btn.OnClick(func() {
		if pointerUsed {
			pointerUsed = false
			return
		}
		mods := a.activeModifiers()
		a.pressRepeatKey(ctx.Now(), repeatID, "backspace", mods...)
		a.consumeOnceModifiers()
		a.releaseBackspace()
	})
	return btn
}

func (a *app) fullscreenDarkIconBtn(label, icon string, onClick func(), width, height float32) ui.Element {
	attrs := []s.Attr{
		s.Height(height), s.NoShrink(true),
		s.Radius(10),
		s.Background(s.Hex("#FFFFFF").Alpha(0.06)),
		s.BorderWidth(1), s.BorderColor(s.Hex("#FFFFFF").Alpha(0.08)),
		s.Align(s.Center), s.Justify(s.Center),
		s.Pressed(s.Scale(.93)),
		ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
	}
	if width > 0 {
		attrs = append(attrs, s.Width(width), s.Basis(width), s.Grow(0))
	} else {
		attrs = append(attrs, s.Width(s.Fill))
	}
	return ui.Box().KeepFocus().Role(ui.RoleButton).Label(label).OnClick(onClick).Style(attrs...).Draw(func(p *ui.Painter, r ui.Rect) {
		drawIcon(p, r, icon, s.Hex("#CBD5E1"))
	})
}

func (a *app) fullscreenDangerIconBtn(label, icon string, onClick func(), height float32) ui.Element {
	return ui.Box().KeepFocus().Role(ui.RoleButton).Label(label).OnClick(onClick).Style(
		s.Width(s.Fill), s.Height(height), s.NoShrink(true),
		s.Radius(10),
		s.Background(s.Hex("#7F1D1D").Alpha(0.55)),
		s.BorderWidth(1), s.BorderColor(s.Hex("#FCA5A5").Alpha(0.35)),
		s.Align(s.Center), s.Justify(s.Center),
		s.Pressed(s.Scale(.93)),
		ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
	).Draw(func(p *ui.Painter, r ui.Rect) {
		drawIcon(p, r, icon, s.Hex("#FCA5A5"))
	})
}

func (a *app) fullscreenDarkTextBtn(title string, onClick func(), width, height float32, active bool) ui.Element {
	bg := s.Hex("#FFFFFF").Alpha(0.06)
	border := s.Hex("#FFFFFF").Alpha(0.08)
	fg := s.Hex("#CBD5E1")
	if active {
		bg = s.Hex("#3B82F6").Alpha(0.20)
		border = s.Hex("#60A5FA").Alpha(0.42)
		fg = s.Hex("#93C5FD")
	}
	attrs := []s.Attr{
		s.Height(height), s.NoShrink(true),
		s.Radius(10), s.Padding(0, 4),
		s.Background(bg),
		s.BorderWidth(1), s.BorderColor(border),
		s.Align(s.Center), s.Justify(s.Center),
		s.Pressed(s.Scale(.93)),
		ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
	}
	if width > 0 {
		attrs = append(attrs, s.Width(width), s.Basis(width), s.Grow(0))
	} else {
		attrs = append(attrs, s.Width(s.Fill))
	}
	return ui.Box().KeepFocus().Role(ui.RoleButton).Label(title).OnClick(onClick).Style(attrs...).Children(func() {
		ui.Text(title).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1), s.TextAlign(s.Center))
	})
}

func (a *app) fullscreenModifierPill(mod, glyph string, height float32) ui.Element {
	return ui.Box().KeepFocus().Role(ui.RoleButton).Label(glyph).OnClick(func() {
		a.tapModifier(mod)
	}).Style(
		s.Width(s.Fill), s.Height(height), s.NoShrink(true),
		s.Radius(10), s.BorderWidth(1),
		s.Align(s.Center), s.Justify(s.Center),
		s.Pressed(s.Scale(.93)),
		ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		s.Dynamic(func() s.Attr {
			a.revision.Get()
			switch a.modifierState(mod) {
			case "locked":
				return s.Of(s.Background(s.Hex("#2563EB")), s.BorderColor(s.Hex("#60A5FA")))
			case "once":
				return s.Of(s.Background(s.Hex("#3B82F6").Alpha(0.24)), s.BorderColor(s.Hex("#60A5FA").Alpha(0.48)))
			default:
				return s.Of(s.Background(s.Hex("#FFFFFF").Alpha(0.06)), s.BorderColor(s.Hex("#FFFFFF").Alpha(0.08)))
			}
		}),
	).Children(func() {
		watch(a, func() string { return a.modifierState(mod) }, func() {
			title := glyph
			fg := s.Hex("#CBD5E1")
			switch a.modifierState(mod) {
			case "locked":
				title = glyph + "·"
				fg = s.Hex("#FFFFFF")
			case "once":
				fg = s.Hex("#93C5FD")
			}
			ui.Text(title).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(fg), s.MaxLines(1), s.TextAlign(s.Center))
		})
	})
}

func (a *app) fullscreenVerticalVoiceButton(tall bool) {
	ctx := ui.Current()
	t := composerStrings(ctx)
	modeSig := ui.NewSignal(voiceModeIdle)
	var (
		pressing     bool
		holding      bool
		cancelArmed  bool
		pressStarted bool
		pressTapOnly bool
		pointerUsed  bool
		startY       float32
		holdCancel   func()
	)
	stopHold := func() {
		if holdCancel != nil {
			holdCancel()
			holdCancel = nil
		}
	}
	ui.OnCleanup(stopHold)

	voiceLabel := func() string {
		a.revision.Get()
		switch modeSig.Get() {
		case voiceModeCancel:
			return t("releaseCancel")
		case voiceModeHold:
			return t("stop")
		}
		st := a.voiceControls()
		switch {
		case st.recording:
			return t("stop")
		case st.starting:
			return t("starting")
		case st.skip:
			return t("skip")
		case st.busy:
			return t("transcribing")
		case a.muted:
			return t("mutedTap")
		default:
			return t("talk")
		}
	}

	shortCaption := func() string {
		a.revision.Get()
		switch modeSig.Get() {
		case voiceModeCancel:
			return "取消"
		case voiceModeHold:
			return "松发"
		}
		st := a.voiceControls()
		switch {
		case st.recording:
			return "停止"
		case st.starting:
			return "开启中"
		case st.skip:
			return "跳过"
		case st.busy:
			return "转写"
		case a.muted:
			return "静音"
		default:
			return "说话"
		}
	}

	pillH := float32(68)
	if tall {
		pillH = 84
	}

	btn := ui.Box().KeepFocus().Role(ui.RoleButton).Label(voiceLabel).OnPointer(func(e ui.PointerEvent) {
		a.lastActivity = ctx.Now()
		switch e.Kind {
		case ui.PointerPress:
			pointerUsed = true
			stopHold()
			st := a.voiceControls()
			if st.busy && !st.skip && !st.recording && !st.starting {
				pressing = false
				return
			}
			pressing = true
			holding = false
			cancelArmed = false
			pressStarted = false
			pressTapOnly = st.recording || st.starting || st.skip
			startY = e.Window.Y
			if !pressTapOnly {
				modeSig.Set(voiceModePressing)
				holdCancel = ctx.After(voiceHoldDelay, func() {
					holdCancel = nil
					if !pressing || holding {
						return
					}
					holding = true
					modeSig.Set(voiceModeHold)
					if a.muted {
						a.setMuted(false)
					}
					a.startVoice()
					pressStarted = true
				})
			}
		case ui.PointerMove:
			if !pressing || !holding {
				return
			}
			dragUp := startY - e.Window.Y
			armed := dragUp >= voiceCancelDragMin
			if armed != cancelArmed {
				cancelArmed = armed
				if armed {
					modeSig.Set(voiceModeCancel)
				} else {
					modeSig.Set(voiceModeHold)
				}
				a.pad.haptic.Selection()
			}
		case ui.PointerRelease:
			stopHold()
			if !pressing {
				return
			}
			wasHolding := holding
			wasCancel := cancelArmed
			wasStarted := pressStarted
			wasTapOnly := pressTapOnly
			pressing, holding, cancelArmed, pressStarted, pressTapOnly = false, false, false, false, false
			modeSig.Set(voiceModeIdle)
			if wasHolding {
				if wasStarted {
					if wasCancel {
						a.stopVoice("cancel")
					} else {
						a.stopVoice("stop")
					}
					a.pad.haptic.Light()
				}
				return
			}
			if wasTapOnly {
				st := a.voiceControls()
				if st.recording || st.starting {
					a.stopVoice("stop")
				} else if st.skip {
					a.pad.send(command{Type: "dictation", Action: "skip"})
				}
				a.pad.haptic.Light()
				return
			}
			if a.muted {
				a.setMuted(false)
			}
			a.startVoice()
		case ui.PointerCancel:
			stopHold()
			wasStarted := pressStarted
			pressing, holding, cancelArmed, pressStarted, pressTapOnly = false, false, false, false, false
			modeSig.Set(voiceModeIdle)
			if wasStarted {
				a.stopVoice("cancel")
			}
		}
	}).OnClick(func() {
		if pointerUsed {
			pointerUsed = false
			return
		}
		a.lastActivity = ctx.Now()
		st := a.voiceControls()
		switch {
		case st.recording || st.starting:
			a.stopVoice("stop")
			a.pad.haptic.Light()
		case st.skip:
			a.pad.send(command{Type: "dictation", Action: "skip"})
			a.pad.haptic.Light()
		case !st.busy:
			if a.muted {
				a.setMuted(false)
			}
			a.startVoice()
		}
	}).Style(
		s.Width(s.Fill), s.Height(pillH), s.NoShrink(true),
		s.Radius(14), s.Align(s.Center), s.Justify(s.Center),
		s.Pressed(s.Scale(.95)),
		ui.Animate(&ui.Transition{Pose: true, Animation: ui.Animation{Duration: 90 * time.Millisecond}}),
		s.Dynamic(func() s.Attr {
			a.revision.Get()
			m := modeSig.Get()
			st := a.voiceControls()
			switch {
			case m == voiceModeCancel:
				return s.Of(s.Background(s.Hex("#DC2626")), s.BorderWidth(0))
			case m == voiceModeHold:
				return s.Of(s.Background(s.Hex("#059669")), s.BorderWidth(0))
			case st.recording:
				return s.Of(s.Background(s.Hex("#0D9488")), s.BorderWidth(0))
			case st.starting:
				return s.Of(
					s.Background(s.Hex("#0284C7").Alpha(0.32)),
					s.BorderWidth(1), s.BorderColor(s.Hex("#38BDF8").Alpha(0.55)),
				)
			case st.skip:
				return s.Of(s.Background(s.Hex("#D97706")), s.BorderWidth(0))
			default:
				return s.Of(
					s.Background(s.Hex("#3B82F6").Alpha(0.22)),
					s.BorderWidth(1), s.BorderColor(s.Hex("#60A5FA").Alpha(0.40)),
				)
			}
		}),
	).Children(func() {
		ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(4)).Children(func() {
			ui.Box().Style(s.Width(22), s.Height(22), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
				st := a.voiceControls()
				icon := "mic"
				if st.recording {
					icon = "stop"
				} else if st.starting {
					icon = "loading"
				} else if st.skip {
					icon = "skip"
				} else if a.muted {
					icon = "mic-off"
				}
				drawIcon(p, r, icon, s.Hex("#FFFFFF"))
			})
			watch(a, shortCaption, func() {
				ui.Text(shortCaption()).Style(
					s.FontSize(11.5), s.FontWeight(s.Semibold),
					s.TextColor(s.Hex("#FFFFFF")), s.MaxLines(1), s.TextAlign(s.Center),
				)
			})
		})
	})
	ui.Watch(modeSig.Get, func(_, _ voiceVisualMode) { btn.Repaint() })
}
