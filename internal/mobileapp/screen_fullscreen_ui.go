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
		a.exitFullscreenDesktop(size.Get().Width > size.Get().Height)
	}
	toggleCollapse := func() {
		a.lastActivity = ctx.Now()
		if a.keyboardOpen.Peek() {
			return
		}
		v.collapsed = !v.collapsed
		a.refresh()
	}
	toggleMirrorHand := func() {
		a.lastActivity = ctx.Now()
		a.prefs.FullscreenMirrorHand = !a.prefs.FullscreenMirrorHand
		a.savePreferences()
		a.pad.haptic.Selection()
		a.refresh()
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
			Collapsed:        v.collapsed,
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
			case fullscreenDockCollapsed:
				a.renderFullscreenCollapsed(exitFullscreen, toggleCollapse)
			case fullscreenDockTopStage:
				a.renderFullscreenTopStage(computeLayout, key.padLandscapeKbd, toggleZoom, cycleZoomLevel, exitFullscreen, toggleCollapse)
			case fullscreenDockSideRail:
				a.renderFullscreenSideRail(computeLayout, key.mirrorHand, key.bottomStrip, toggleZoom, cycleZoomLevel, exitFullscreen, toggleCollapse, toggleMirrorHand)
			default:
				a.renderFullscreenDualWing(computeLayout, key.mirrorHand, key.wingCols, key.bottomStrip, key.tightWing, toggleZoom, cycleZoomLevel, exitFullscreen, toggleCollapse, toggleMirrorHand)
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
				v.touching = false
			}
		})
		area.Draw(func(p *ui.Painter, r ui.Rect) {
			z := v.pinchVisualScale()
			img := r
			if z != 1 {
				img.X -= img.W * (z - 1) / 2
				img.Y -= img.H * (z - 1) / 2
				img.W *= z
				img.H *= z
			}
			if v.texture != nil {
				p.Image(v.texture, img, ui.Contain)
				a.drawLocalCursor(p, img)
			} else if v.bitmap != nil {
				p.Image(v.bitmap, img, ui.Contain)
				a.drawLocalCursor(p, img)
			}
			a.drawVirtualTrackpadOverlay(p, ctx, r)
			a.drawPadAppSwitcherOverlay(p, ctx, r)
		})
		area.OnPinch(func(p ui.Pinch) {
			if a.twoFinger.isActive() {
				return
			}
			a.pad.release(ctx.Now(), true)
			a.handlePinchFallback(float64(p.Scale), ctx.Now())
		})
		a.fullscreenPad(area)
		a.renderScreenNotice()
		a.renderScreenToast()
		a.fullscreenFocusBanner()
		a.captionSlot(nil)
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

func (a *app) renderFullscreenCollapsed(exitFullscreen, toggleCollapse func()) {
	ctx := ui.Current()
	size := ctx.Size()
	safeArea := ctx.SafeArea()
	left := ui.NewSignal(false)
	a.fullscreenStageBox(false, s.Width(s.Fill), s.Height(s.Fill))
	ui.Row().KeepFocus().Label("全屏悬浮控制").Style(
		s.Position(s.Absolute),
		s.Background(s.Hex("#101829").Alpha(.86)),
		s.BorderWidth(1), s.BorderColor(s.Hex("#F8FAFC").Alpha(0.14)),
		s.Radius(20),
		s.Dynamic(func() s.Attr {
			sz := size.Get()
			in := safeArea.Get()
			top, right, _, leftSide := fullscreenOuterInsets(sz.Width, sz.Height, in.Top, in.Right, in.Bottom, in.Left)
			if left.Get() {
				return s.Of(s.Top(top+8), s.Left(leftSide+8))
			}
			return s.Of(s.Top(top+8), s.Right(right+8))
		}),
	).Children(func() {
		ui.Box().Role(ui.RoleButton).Label("收起或展开浮控").OnClick(toggleCollapse).OnPointer(func(e ui.PointerEvent) {
			if e.Kind == ui.PointerMove {
				left.Set(e.Window.X < size.Get().Width/2)
			}
		}).Style(s.Width(40), s.Height(40), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Text("●").Style(s.TextColor(s.Hex("#ffffff")))
		})
		iconButton("退出全屏", "back", s.Hex("#ffffff"), exitFullscreen).Style(
			s.Width(40), s.Basis(40), s.Height(40), s.Grow(0), s.Background(s.Transparent),
		)
	})
}

func (a *app) fullscreenQualityBtn(detailed bool, width, height float32) {
	ctx := ui.Current()
	type qKey struct {
		preset string
		width  int
		height int
		fps    int
		active bool
	}
	watch(a, func() qKey {
		st := a.desktop.state
		return qKey{
			preset: a.screenQualityPreset(),
			width:  st.Width,
			height: st.Height,
			fps:    st.FPS,
			active: st.Active,
		}
	}, func() {
		preset := a.screenQualityPreset()
		title := a.screenQualityBadge(detailed)
		active := preset == screenQualityHD || preset == screenQualityUltra
		a.fullscreenDarkTextBtn(title, func() {
			a.lastActivity = ctx.Now()
			a.cycleScreenQuality()
		}, width, height, active).Label("画质档位")
	})
}

func (a *app) fullscreenMuteBtn(width, height float32) {
	ctx := ui.Current()
	watch(a, func() bool { return a.muted }, func() {
		icon := "mic"
		label := "静音"
		if a.muted {
			icon = "mic-off"
			label = "取消静音"
		}
		btn := a.fullscreenDarkIconBtn(label, icon, func() {
			a.lastActivity = ctx.Now()
			a.setMuted(!a.muted)
			if a.pad.haptic != nil {
				a.pad.haptic.Selection()
			}
		}, width, height)
		if a.muted {
			btn.Style(
				s.Background(s.Hex("#D97706").Alpha(0.24)),
				s.BorderColor(s.Hex("#FBBF24").Alpha(0.45)),
			)
		}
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
	watch(a, func() bool { return a.desktop.zoom > 1.01 }, func() {
		a.fullscreenDarkTextBtn("缩放", onClick, width, height, a.desktop.zoom > 1.01)
	})
}

func (a *app) fullscreenZoomLevelBtn(onClick func(), width, height float32) {
	type zKey struct {
		active bool
		level  float64
	}
	watch(a, func() zKey {
		return zKey{active: a.desktop.zoom > 1.01, level: a.displayZoomLevel()}
	}, func() {
		title := fmt.Sprintf("%.2g×", a.displayZoomLevel())
		a.fullscreenDarkTextBtn(title, onClick, width, height, a.desktop.zoom > 1.01)
	})
}

func (a *app) renderFullscreenTopStage(
	computeLayout func() fullscreenLayout,
	padLandscapeKbd bool,
	toggleZoom, cycleZoomLevel, exitFullscreen, toggleCollapse func(),
) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Hex("#050810"))).Children(func() {
		// 1. Compact top bar — sits above the Mac screen, zero overlap.
		// Preserves both the "缩放" toggle and the ratio (e.g. "2.2×") dual buttons.
		ui.Row().KeepFocus().Label("全屏顶栏").Style(
			s.Width(s.Fill), s.Height(fullscreenTopBarH), s.NoShrink(true),
			s.Padding(4, 8), s.Gap(6), s.Align(s.Center),
			s.Background(s.Hex("#080C16")),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Hex("#F8FAFC").Alpha(0.06)),
		).Children(func() {
			a.fullscreenDarkIconBtn("退出全屏", "back", exitFullscreen, 36, 32)
			a.fullscreenZoomToggleBtn(toggleZoom, 46, 32)
			a.fullscreenZoomLevelBtn(cycleZoomLevel, 46, 32)
			a.fullscreenQualityBtn(false, 52, 32)
			ui.Box().Style(s.Grow(1))
			a.fullscreenClipboardBtn(34, 32)
			a.fullscreenMuteBtn(34, 32)
			a.fullscreenDarkIconBtn("收起或展开浮控", "panel-left", toggleCollapse, 36, 32)
		})

		// 2. Top-docked Mac screen viewport (unobscured).
		// When the keyboard is open, switch dynamically to an elastic stage
		// (Grow(1), Basis(0), MinHeight(120)) above a NoShrink(true) bottom deck
		// without remounting the editor or losing text focus.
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
					return s.Of(s.Grow(0), s.Basis(s.Auto), s.NoShrink(true), s.Padding(6, 10, 6, 10), s.Gap(4), s.Justify(s.End))
				}
				return s.Of(s.Grow(1), s.Basis(0), s.NoShrink(false), s.Padding(6, 10, 6, 10), s.Gap(6), s.Justify(s.End))
			}),
		).Children(func() {
			ui.Show(func() bool { return computeLayout().ShowTrackpad }, func() {
				ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Basis(0)).Children(a.trackpad)
			})
			ui.Show(func() bool {
				return !a.keyboardOpen.Get() && a.composerModeValue() != "keyboard" && computeLayout().BottomDeckH >= 204
			}, func() {
				ui.Box().Label("全屏底栏").Style(s.Width(s.Fill), s.NoShrink(true)).Children(func() {
					a.renderTouchBarDeck(true)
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
		s.Width(s.Fill), s.Height(48), s.NoShrink(true),
		s.Padding(0, 8, 2, 8),
		s.Radius(14), s.Background(s.Hex("#111726")),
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
			s.Width(s.Fill), s.Height(38), s.NoShrink(true),
			s.Gap(6), s.Align(s.Center),
		).Children(func() {
		// Left: Hide keyboard button + single deduplicated status capsule (or system input).
		ui.Box().KeepFocus().Role(ui.RoleButton).Label(t("hide")).OnClick(func() {
			a.lastActivity = ctx.Now()
			a.dismissKeyboard()
			if a.pad.haptic != nil {
				a.pad.haptic.Selection()
			}
		}).Style(
			s.Width(36), s.Height(36), s.NoShrink(true), s.Radius(10),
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
				s.Height(28), s.MaxWidth(maxW), s.Padding(0, padX), s.NoShrink(true),
				s.Radius(radiusPill), s.Background(bg),
				s.BorderWidth(1), s.BorderColor(border),
				s.Align(s.Center), s.Justify(s.Center),
			).Children(func() {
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
				s.Width(170), s.Height(32), s.Padding(4, 8), s.NoShrink(true),
				s.Radius(8), s.Background(s.Hex("#FFFFFF").Alpha(0.08)),
				s.FontSize(14), s.TextColor(s.Hex("#F8FAFC")), s.PlaceholderColor(s.Hex("#94A3B8")),
			)
		})

		// Center: Modifiers & navigation shortcuts in one scrollable horizontal band.
		ui.Row().KeepFocus().Style(
			s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(36),
			s.Gap(4), s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.ScrollX),
		).Children(func() {
			for i, mod := range modifierOrder {
				m := mod
				glyph := modifierGlyphs[i]
				a.fullscreenModifierPill(m, glyph, 34).Style(s.Width(34), s.Basis(34), s.Grow(0))
			}
			ui.Box().Style(s.Width(1), s.NoShrink(true), s.Height(18), s.Background(s.Hex("#FFFFFF").Alpha(0.12)))
			a.fullscreenDarkTextBtn("Tab", func() { a.fullscreenSendKey("tab") }, 40, 34, false)
			a.fullscreenDarkTextBtn("Esc", func() { a.fullscreenSendKey("escape") }, 40, 34, false)
			a.fullscreenDarkBackspaceBtn(34).Style(s.Width(36), s.Basis(36), s.Grow(0))
			a.fullscreenDarkTextBtn("←", func() { a.fullscreenSendKey("left") }, 32, 34, false)
			a.fullscreenDarkTextBtn("↑", func() { a.fullscreenSendKey("up") }, 32, 34, false)
			a.fullscreenDarkTextBtn("↓", func() { a.fullscreenSendKey("down") }, 32, 34, false)
			a.fullscreenDarkTextBtn("→", func() { a.fullscreenSendKey("right") }, 32, 34, false)
		})

		// Right: Paste / Attach / Switch Keyboard / Voice / Return.
		ui.Row().KeepFocus().Style(s.NoShrink(true), s.Height(36), s.Gap(4), s.Align(s.Center)).Children(func() {
			a.fullscreenDarkIconBtn(t("paste"), "clipboard-paste", paste, 34, 34)
			a.fullscreenDarkIconBtn(t("attach"), "paperclip", func() {
				a.lastActivity = ctx.Now()
				a.transfer(true)
			}, 34, 34)
			ui.DynamicOn(a.activeKeyboardSource, func(source string) {
				if !a.builtinKeyboardSupported {
					return
				}
				if source == keyboardSourceBuiltin {
					a.fullscreenDarkIconBtn(t("switchSystemKeyboard"), "globe", func() {
						a.switchKeyboardSource(keyboardSourceSystem)
					}, 34, 34)
				} else {
					a.fullscreenDarkIconBtn(t("switchBuiltinKeyboard"), "globe", func() {
						a.switchKeyboardSource(keyboardSourceBuiltin)
					}, 34, 34)
				}
			})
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
				}, 34, 34)
				if st.recording {
					btn.Style(s.Background(s.Hex("#0D9488")), s.BorderWidth(0))
				}
			})
			ui.Box().KeepFocus().Role(ui.RoleButton).Label(t("return")).OnClick(send).Style(
				s.Width(36), s.Height(36), s.NoShrink(true), s.Radius(18),
				s.Background(s.Hex("#3B82F6")),
				s.Align(s.Center), s.Justify(s.Center),
				s.Pressed(s.Scale(.93)),
			).Draw(func(p *ui.Painter, r ui.Rect) {
				drawIcon(p, r, "enter", s.Hex("#FFFFFF"))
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
	cycleZoom, followZoom, exitFullscreen, toggleCollapse, toggleMirrorHand func(),
) {
	twoCol := wingCols >= 2
	ui.Row().Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(s.Hex("#050810")),
		s.Align(s.Stretch),
	).Children(func() {
		padV, padH, gap := float32(6), float32(5), float32(5)
		if twoCol {
			padV, padH, gap = 6, 6, 4
		} else if tightWing {
			padV, padH, gap = 4, 5, 3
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
					a.renderFullscreenUtilityWingTwoCol(cycleZoom, followZoom, exitFullscreen, toggleCollapse, toggleMirrorHand)
				} else {
					a.renderFullscreenUtilityWingItems(tightWing, cycleZoom, followZoom, exitFullscreen, toggleCollapse, toggleMirrorHand)
				}
			}
		})

		// Centered Mac Stage + optional OLED App Switcher / Touch Bar in vertical slack
		a.fullscreenCenterStageColumn(bottomStrip)

		// Right Wing
		ui.Column().KeepFocus().Label("右侧控栏").Style(rightAttrs...).Children(func() {
			if mirrorHand {
				if twoCol {
					a.renderFullscreenUtilityWingTwoCol(cycleZoom, followZoom, exitFullscreen, toggleCollapse, toggleMirrorHand)
				} else {
					a.renderFullscreenUtilityWingItems(tightWing, cycleZoom, followZoom, exitFullscreen, toggleCollapse, toggleMirrorHand)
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
	cycleZoom, followZoom, exitFullscreen, toggleCollapse, toggleMirrorHand func(),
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
			s.Padding(10, 7), s.Gap(6),
			s.Align(s.Stretch), s.Justify(s.SpaceBetween),
			s.Dynamic(func() s.Attr { return s.Width(widthFn()) }),
		).Children(func() {
			a.renderFullscreenSideRailItems(cycleZoom, followZoom, exitFullscreen, toggleCollapse, toggleMirrorHand)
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

func (a *app) renderFullscreenUtilityWingItems(tight bool, toggleZoom, cycleZoomLevel, exitFullscreen, toggleCollapse, toggleMirrorHand func()) {
	btnH, leadH := float32(36), float32(38)
	if tight {
		btnH, leadH = 32, 32
	}
	a.fullscreenDarkIconBtn("退出全屏", "back", exitFullscreen, 0, leadH)
	a.fullscreenZoomToggleBtn(toggleZoom, 0, btnH)
	a.fullscreenZoomLevelBtn(cycleZoomLevel, 0, btnH)
	a.fullscreenQualityBtn(false, 0, btnH)
	a.fullscreenModifierPill("cmd", "⌘", btnH)
	a.fullscreenClipboardBtn(0, btnH)
	a.fullscreenDarkIconBtn("切换左右手", "refresh", toggleMirrorHand, 0, btnH)
	a.fullscreenDarkIconBtn("收起或展开浮控", "panel-left", toggleCollapse, 0, btnH)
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

func (a *app) renderFullscreenUtilityWingTwoCol(toggleZoom, cycleZoomLevel, exitFullscreen, toggleCollapse, toggleMirrorHand func()) {
	const rowH float32 = 36
	ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		a.fullscreenDarkIconBtn("退出全屏", "back", exitFullscreen, 0, rowH).Style(s.Grow(1), s.Basis(0))
		a.fullscreenDarkIconBtn("收起或展开浮控", "panel-left", toggleCollapse, 0, rowH).Style(s.Grow(1), s.Basis(0))
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenZoomToggleBtn(toggleZoom, 0, rowH) })
		ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenZoomLevelBtn(cycleZoomLevel, 0, rowH) })
	})
	a.fullscreenQualityBtn(true, 0, rowH)
	ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		a.fullscreenModifierPill("cmd", "⌘", rowH).Style(s.Grow(1), s.Basis(0))
		a.fullscreenModifierPill("opt", "⌥", rowH).Style(s.Grow(1), s.Basis(0))
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		a.fullscreenModifierPill("ctrl", "⌃", rowH).Style(s.Grow(1), s.Basis(0))
		a.fullscreenModifierPill("shift", "⇧", rowH).Style(s.Grow(1), s.Basis(0))
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenClipboardBtn(0, rowH) })
		ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenMuteBtn(0, rowH) })
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		a.fullscreenDarkIconBtn("切桌面", "spaces", func() { a.fullscreenSendKey("up", "ctrl") }, 0, rowH).Style(s.Grow(1), s.Basis(0))
		a.fullscreenDarkIconBtn("切换左右手", "refresh", toggleMirrorHand, 0, rowH).Style(s.Grow(1), s.Basis(0))
	})
}

func (a *app) renderFullscreenPrimaryWingTwoCol() {
	ctx := ui.Current()
	const rowH float32 = 34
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
		}, 32)
	})

	a.fullscreenVerticalVoiceButton(false)

	ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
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
	ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		a.fullscreenDarkIconBtn("回车", "enter", func() { a.fullscreenSendKey("enter") }, 0, rowH).Style(s.Grow(1), s.Basis(0))
		a.fullscreenDarkBackspaceBtn(rowH).Style(s.Grow(1), s.Basis(0))
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		a.fullscreenDarkTextBtn("Esc", func() { a.fullscreenSendKey("escape") }, 0, rowH, false).Style(s.Grow(1), s.Basis(0))
		a.fullscreenDarkTextBtn("Tab", func() { a.fullscreenSendKey("tab") }, 0, rowH, false).Style(s.Grow(1), s.Basis(0))
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		a.fullscreenDarkTextBtn("⌘C", func() { a.fullscreenSendKey("c", "cmd") }, 0, rowH, false).Style(s.Grow(1), s.Basis(0))
		a.fullscreenDarkTextBtn("⌘V", func() { a.fullscreenSendKey("v", "cmd") }, 0, rowH, false).Style(s.Grow(1), s.Basis(0))
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		a.fullscreenDarkTextBtn("⌘Z", func() { a.fullscreenSendKey("z", "cmd") }, 0, rowH, false).Style(s.Grow(1), s.Basis(0))
		a.fullscreenDarkTextBtn("↑", func() { a.fullscreenSendKey("up") }, 0, rowH, false).Style(s.Grow(1), s.Basis(0))
	})
	ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		a.fullscreenDarkTextBtn("←", func() { a.fullscreenSendKey("left") }, 0, rowH, false).Style(s.Grow(1), s.Basis(0))
		a.fullscreenDarkTextBtn("↓", func() { a.fullscreenSendKey("down") }, 0, rowH, false).Style(s.Grow(1), s.Basis(0))
		a.fullscreenDarkTextBtn("→", func() { a.fullscreenSendKey("right") }, 0, rowH, false).Style(s.Grow(1), s.Basis(0))
	})
}

func (a *app) renderFullscreenSideRailItems(toggleZoom, cycleZoomLevel, exitFullscreen, toggleCollapse, toggleMirrorHand func()) {
	ctx := ui.Current()

	// Top cluster: Exit + Collapse, Zoom toggle + Zoom level, Quality preset + live badge, Clipboard + Mute, Spaces + Mirror.
	ui.Column().Style(s.Width(s.Fill), s.Gap(5), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			a.fullscreenDarkIconBtn("退出全屏", "back", exitFullscreen, 0, 38).Style(s.Grow(1), s.Basis(0))
			a.fullscreenDarkIconBtn("收起或展开浮控", "panel-left", toggleCollapse, 0, 38).Style(s.Grow(1), s.Basis(0))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenZoomToggleBtn(toggleZoom, 0, 36) })
			ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenZoomLevelBtn(cycleZoomLevel, 0, 36) })
		})
		a.fullscreenQualityBtn(true, 0, 36)
		ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenClipboardBtn(0, 36) })
			ui.Box().Style(s.Grow(1), s.Basis(0)).Children(func() { a.fullscreenMuteBtn(0, 36) })
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			a.fullscreenDarkIconBtn("切桌面", "spaces", func() { a.fullscreenSendKey("up", "ctrl") }, 0, 36).Style(s.Grow(1), s.Basis(0))
			a.fullscreenDarkIconBtn("切换左右手", "refresh", toggleMirrorHand, 0, 36).Style(s.Grow(1), s.Basis(0))
		})
	})

	// Middle focal cluster: Voice CTA + Keyboard/Photo + Enter/Backspace + Esc/Tab + ⌘C/⌘V + D-pad.
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Basis(0), s.Gap(5), s.Justify(s.Center)).Children(func() {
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
			}, 36)
		})
		a.fullscreenVerticalVoiceButton(true)
		ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			a.fullscreenDarkIconBtn("展开键盘", "keyboard", func() {
				a.lastActivity = ctx.Now()
				a.pad.haptic.Selection()
				a.setComposerMode("keyboard", true)
			}, 0, 38).Style(s.Grow(1), s.Basis(0))
			a.fullscreenDarkIconBtn("传图", "photo", func() {
				a.lastActivity = ctx.Now()
				a.transfer(true)
			}, 0, 38).Style(s.Grow(1), s.Basis(0))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			a.fullscreenDarkIconBtn("回车", "enter", func() { a.fullscreenSendKey("enter") }, 0, 38).Style(s.Grow(1), s.Basis(0))
			a.fullscreenDarkBackspaceBtn(38).Style(s.Grow(1), s.Basis(0))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			a.fullscreenDarkTextBtn("Esc", func() { a.fullscreenSendKey("escape") }, 0, 36, false).Style(s.Grow(1), s.Basis(0))
			a.fullscreenDarkTextBtn("Tab", func() { a.fullscreenSendKey("tab") }, 0, 36, false).Style(s.Grow(1), s.Basis(0))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			a.fullscreenDarkTextBtn("⌘C", func() { a.fullscreenSendKey("c", "cmd") }, 0, 36, false).Style(s.Grow(1), s.Basis(0))
			a.fullscreenDarkTextBtn("⌘V", func() { a.fullscreenSendKey("v", "cmd") }, 0, 36, false).Style(s.Grow(1), s.Basis(0))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			a.fullscreenDarkTextBtn("⌘Z", func() { a.fullscreenSendKey("z", "cmd") }, 0, 36, false).Style(s.Grow(1), s.Basis(0))
			a.fullscreenDarkTextBtn("↑", func() { a.fullscreenSendKey("up") }, 0, 36, false).Style(s.Grow(1), s.Basis(0))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			a.fullscreenDarkTextBtn("←", func() { a.fullscreenSendKey("left") }, 0, 36, false).Style(s.Grow(1), s.Basis(0))
			a.fullscreenDarkTextBtn("↓", func() { a.fullscreenSendKey("down") }, 0, 36, false).Style(s.Grow(1), s.Basis(0))
			a.fullscreenDarkTextBtn("→", func() { a.fullscreenSendKey("right") }, 0, 36, false).Style(s.Grow(1), s.Basis(0))
		})
	})

	// Bottom utility cluster: Modifiers 2x2.
	ui.Column().Style(s.Width(s.Fill), s.Gap(5), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			a.fullscreenModifierPill("cmd", "⌘", 36).Style(s.Grow(1), s.Basis(0))
			a.fullscreenModifierPill("opt", "⌥", 36).Style(s.Grow(1), s.Basis(0))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			a.fullscreenModifierPill("ctrl", "⌃", 36).Style(s.Grow(1), s.Basis(0))
			a.fullscreenModifierPill("shift", "⇧", 36).Style(s.Grow(1), s.Basis(0))
		})
	})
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
