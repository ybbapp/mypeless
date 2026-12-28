package mobileapp

import (
	"fmt"
	"os"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/i18n"
)

const (
	debugUnlockTapTarget = 5
	debugUnlockTapWindow = 3 * time.Second
)

// screenHUDMetrics holds the live diagnostic snapshot rendered by the
// floating technical metrics card in Desktop Mode.
type screenHUDMetrics struct {
	Active         bool
	Width          int
	Height         int
	Tier           int
	Codec          string
	HEVCMain10     bool
	TargetFPS      int
	RenderFPS      float64
	RTTMs          int
	RTTPeakMs      int
	RenderMs       float64
	RxBitrateMbps  float64
	Dropped        int
	TotalDropped   int64
	Transport      string
	UDPActive      bool
	ZeroCopyActive bool
	StaticScreen   bool
	FirstFrameMs   int64
	HasLiveSample  bool
}

func isMobileBetaChannel() bool {
	return buildinfo.IsBeta() || currentMobileChannel() == "beta"
}

func (a *app) screenDiagnosticsAllowed() bool {
	if buildinfo.IsDebug() || isMobileBetaChannel() {
		return true
	}
	if os.Getenv("MYPELESS_DEBUG_METRICS") == "1" || os.Getenv("MYPELESS_SCREEN_DEBUG") == "1" {
		return true
	}
	return a != nil && a.prefs.DebugModeUnlocked
}

func (a *app) bumpQualityMenu() {
	st := screenQualityUIFor(a)
	if st.menuTick != nil {
		st.menuTick.Set(st.menuTick.Peek() + 1)
	}
}

func (a *app) bumpMetricsHUD() {
	st := screenQualityUIFor(a)
	if st.metricsTick != nil {
		st.metricsTick.Set(st.metricsTick.Peek() + 1)
	}
}

func (a *app) hasScreenMetricsObserver() bool {
	if a == nil {
		return false
	}
	st := screenQualityUIFor(a)
	return st.qualityMenuOpen.Load() || st.metricsHUDOpen.Load()
}

// attachScreenMetricsObserver wires screenFeed's 1s onMetrics callback to the
// lightweight metricsTick signal so HUD / quality-menu updates never call
// a.refresh() and do no work when neither overlay is open.
func (a *app) attachScreenMetricsObserver(f *screenFeed, post func(func())) {
	if a == nil || f == nil {
		return
	}
	cb := func(screenLiveMetrics) {
		if !a.hasScreenMetricsObserver() {
			return
		}
		notify := func() {
			if a.desktop.feed == f && a.hasScreenMetricsObserver() {
				a.bumpMetricsHUD()
			}
		}
		if post != nil {
			post(notify)
		}
	}
	f.telemetry.onMetrics.Store(&cb)
}

func (a *app) qualityMenuOpen() bool {
	return screenQualityUIFor(a).qualityMenuOpen.Load()
}

func (a *app) openQualityMenu() {
	st := screenQualityUIFor(a)
	if st.qualityMenuOpen.Swap(true) {
		return
	}
	a.bumpQualityMenu()
}

func (a *app) closeQualityMenu() {
	st := screenQualityUIFor(a)
	if !st.qualityMenuOpen.Swap(false) {
		return
	}
	a.bumpQualityMenu()
}

func (a *app) toggleQualityMenu() {
	st := screenQualityUIFor(a)
	for {
		cur := st.qualityMenuOpen.Load()
		if st.qualityMenuOpen.CompareAndSwap(cur, !cur) {
			break
		}
	}
	if a.pad.haptic != nil {
		a.pad.haptic.Selection()
	}
	a.bumpQualityMenu()
}

func (a *app) metricsHUDOpen() bool {
	if !a.screenDiagnosticsAllowed() {
		return false
	}
	return screenQualityUIFor(a).metricsHUDOpen.Load()
}

func (a *app) setMetricsHUDOpen(open bool) {
	st := screenQualityUIFor(a)
	if open && !a.screenDiagnosticsAllowed() {
		open = false
	}
	if st.metricsHUDOpen.Swap(open) == open {
		return
	}
	a.bumpMetricsHUD()
	a.bumpQualityMenu()
}

func (a *app) toggleMetricsHUD() {
	if !a.screenDiagnosticsAllowed() {
		return
	}
	st := screenQualityUIFor(a)
	for {
		cur := st.metricsHUDOpen.Load()
		if st.metricsHUDOpen.CompareAndSwap(cur, !cur) {
			break
		}
	}
	if a.pad.haptic != nil {
		a.pad.haptic.Selection()
	}
	a.bumpMetricsHUD()
	a.bumpQualityMenu()
}

// handleVersionTap tracks rapid taps on the Settings version label to toggle
// Release Stable developer diagnostics unlock (5 taps within 3s per tap).
func (a *app) handleVersionTap(lang domain.Language) bool {
	st := screenQualityUIFor(a)
	now := a.currentTime()
	if !st.versionTapAt.IsZero() && now.Sub(st.versionTapAt) > debugUnlockTapWindow {
		st.versionTapCount = 0
	}
	st.versionTapAt = now
	st.versionTapCount++
	if st.versionTapCount < debugUnlockTapTarget {
		return false
	}
	st.versionTapCount = 0
	a.prefs.DebugModeUnlocked = !a.prefs.DebugModeUnlocked
	if !a.screenDiagnosticsAllowed() {
		st.metricsHUDOpen.Store(false)
		a.bumpMetricsHUD()
	}
	if a.prefs.DebugModeUnlocked {
		a.status = i18n.T(lang, "mobile.debug.unlocked")
	} else {
		a.status = i18n.T(lang, "mobile.debug.locked")
	}
	if a.pad.haptic != nil {
		a.pad.haptic.Success()
	}
	a.savePreferences()
	return true
}

// setScreenQuality switches the preferred quality preset and immediately
// pushes the updated maxEdge to an active desktop stream without restarting it.
func (a *app) setScreenQuality(preset string) {
	next := normalizeScreenQuality(preset)
	a.prefs.ScreenQuality = next
	a.savePreferences()
	if a.pad.haptic != nil {
		a.pad.haptic.Selection()
	}
	if a.desktop.open && a.desktop.notice == "" {
		zoom := a.desktop.zoom
		if zoom < 1 {
			zoom = 1
		}
		follow := zoom > 1
		manual := a.isManualScreenQuality()
		a.pad.send(command{
			Type:          "screen",
			Action:        "zoom",
			Zoom:          zoom,
			Follow:        &follow,
			MaxEdge:       a.preferredMaxEdge(),
			ManualQuality: &manual,
		})
	}
	a.bumpQualityMenu()
	a.refresh()
}

// setScreenTransport switches between Standard (WebRTC) and Direct Fast (UDP FEC).
func (a *app) setScreenTransport(mode string) {
	next := normalizeScreenTransport(mode)
	if normalizeScreenTransport(a.prefs.ScreenTransport) == next {
		a.bumpQualityMenu()
		return
	}
	a.prefs.ScreenTransport = next
	a.savePreferences()
	if a.pad.haptic != nil {
		a.pad.haptic.Selection()
	}
	a.bumpQualityMenu()
	if a.desktop.open && a.desktop.state.Active {
		a.screenZoom("start", max(1, a.desktop.zoom))
		return
	}
	a.refresh()
}

// readScreenMetricsForHUD adapts live screen telemetry from u47's
// currentScreenLiveMetrics() for the floating HUD card and quality menu.
func (a *app) readScreenMetricsForHUD() screenHUDMetrics {
	stUI := screenQualityUIFor(a)
	if stUI.metricsOverride != nil {
		return *stUI.metricsOverride
	}
	live := a.currentScreenLiveMetrics()
	feed := a.desktop.feed
	hasLive := live.RTTMs > 0 || live.RTTPeakMs > 0 || live.RenderMs > 0 ||
		live.RenderFPS > 0 || live.RxBitrateMbps > 0 || live.FirstFrameMs > 0 ||
		live.StaticScreen || live.TotalDropped > 0 || live.Dropped > 0
	m := screenHUDMetrics{
		Active:         a.desktop.state.Active,
		Width:          live.Width,
		Height:         live.Height,
		Tier:           live.Tier,
		Codec:          live.Codec,
		TargetFPS:      live.TargetFPS,
		RenderFPS:      live.RenderFPS,
		RTTMs:          live.RTTMs,
		RTTPeakMs:      live.RTTPeakMs,
		RenderMs:       live.RenderMs,
		RxBitrateMbps:  live.RxBitrateMbps,
		Dropped:        live.Dropped,
		TotalDropped:   live.TotalDropped,
		Transport:      normalizeScreenTransport(live.Transport),
		UDPActive:      live.UDPActive,
		ZeroCopyActive: live.ZeroCopyActive,
		StaticScreen:   live.StaticScreen,
		FirstFrameMs:   live.FirstFrameMs,
		HasLiveSample:  hasLive,
	}
	if feed != nil {
		m.HEVCMain10 = feed.caps.HEVCMain10
		if !m.HasLiveSample && !feed.textureDisabled && feed.textureDecoder != nil {
			m.ZeroCopyActive = true
		}
		if !m.HasLiveSample {
			dropped := feed.dropped.Load()
			m.Dropped = int(dropped)
			m.TotalDropped = dropped
		}
	}
	return m
}

func metricsRTTColor(ms int) s.Color {
	switch {
	case ms <= 0:
		return s.Hex("#94A3B8")
	case ms < 20:
		return s.Hex("#34D399")
	case ms <= 60:
		return s.Hex("#FBBF24")
	default:
		return s.Hex("#F87171")
	}
}

func metricsRenderColor(ms float64) s.Color {
	switch {
	case ms <= 0:
		return s.Hex("#94A3B8")
	case ms < 12:
		return s.Hex("#34D399")
	case ms <= 25:
		return s.Hex("#FBBF24")
	default:
		return s.Hex("#F87171")
	}
}

func (a *app) fullscreenQualityShortTitle(lang domain.Language) string {
	return a.screenQualityLabel(lang)
}

func (a *app) fullscreenQualityMenuBtn(width, height float32) {
	ctx := ui.Current()
	type qBtnKey struct {
		preset   string
		menuOpen bool
		lang     domain.Language
	}
	ui.DynamicOn(func() qBtnKey {
		a.revision.Get()
		st := screenQualityUIFor(a)
		if st.menuTick != nil {
			st.menuTick.Get()
		}
		return qBtnKey{
			preset:   a.screenQualityPreset(),
			menuOpen: st.qualityMenuOpen.Load(),
			lang:     a.resolveLocale(ctx),
		}
	}, func(st qBtnKey) {
		active := st.preset != screenQualityAuto || st.menuOpen
		title := a.fullscreenQualityShortTitle(st.lang)
		label := i18n.T(st.lang, "screen.quality.button")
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
		ui.Box().KeepFocus().Role(ui.RoleButton).Label(label).OnClick(func() {
			a.lastActivity = ctx.Now()
			a.toggleQualityMenu()
		}).Style(attrs...).Children(func() {
			ui.Text(title).Style(
				s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(fg),
				s.MaxLines(1), s.SingleLine(true), s.TextAlign(s.Center),
			)
		})
	})
}

func (a *app) fullscreenMetricsToggleBtn(width, height float32) {
	ctx := ui.Current()
	type mBtnKey struct {
		allowed bool
		open    bool
		lang    domain.Language
	}
	ui.DynamicOn(func() mBtnKey {
		a.revision.Get()
		st := screenQualityUIFor(a)
		if st.metricsTick != nil {
			st.metricsTick.Get()
		}
		allowed := a.screenDiagnosticsAllowed()
		return mBtnKey{
			allowed: allowed,
			open:    allowed && st.metricsHUDOpen.Load(),
			lang:    a.resolveLocale(ctx),
		}
	}, func(st mBtnKey) {
		if !st.allowed {
			return
		}
		bg := s.Hex("#FFFFFF").Alpha(0.06)
		border := s.Hex("#FFFFFF").Alpha(0.08)
		fg := s.Hex("#CBD5E1")
		if st.open {
			bg = s.Hex("#3B82F6").Alpha(0.22)
			border = s.Hex("#60A5FA").Alpha(0.45)
			fg = s.Hex("#93C5FD")
		}
		attrs := []s.Attr{
			s.Height(height), s.NoShrink(true),
			s.Radius(10),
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
		ui.Box().KeepFocus().Role(ui.RoleButton).Label(i18n.T(st.lang, "screen.metrics.button")).OnClick(func() {
			a.lastActivity = ctx.Now()
			a.toggleMetricsHUD()
		}).Style(attrs...).Draw(func(p *ui.Painter, r ui.Rect) {
			drawIcon(p, r, "activity", fg)
		})
	})
}

func (a *app) screenQualityMenuStatusSummary(lang domain.Language) string {
	m := a.readScreenMetricsForHUD()
	transportText := i18n.T(lang, "screen.transport.webrtc")
	if m.UDPActive || (m.Transport == screenTransportUDPFEC && normalizeScreenTransport(a.prefs.ScreenTransport) == screenTransportUDPFEC) {
		transportText = i18n.T(lang, "screen.transport.udpFec")
	}
	parts := []string{transportText}
	if m.Width > 0 && m.Height > 0 {
		parts = append(parts, fmt.Sprintf("%d×%d", m.Width, m.Height))
	}
	if m.TargetFPS > 0 {
		parts = append(parts, fmt.Sprintf("%dfps", m.TargetFPS))
	}
	return i18n.T(lang, "screen.quality.currentStatus", strings.Join(parts, " · "))
}

func (a *app) screenQualityMenuOverlay() {
	ctx := ui.Current()
	safeArea := ctx.SafeArea()
	size := ctx.Size()
	type menuKey struct {
		open        bool
		desktop     bool
		blackout    bool
		preset      string
		transport   string
		diag        bool
		hudOpen     bool
		streamW     int
		streamH     int
		streamFPS   int
		metricsTick int
		lang        domain.Language
	}
	ui.DynamicOn(func() menuKey {
		a.revision.Get()
		st := screenQualityUIFor(a)
		if st.menuTick != nil {
			st.menuTick.Get()
		}
		open := st.qualityMenuOpen.Load()
		var metricsTick int
		if open && st.metricsTick != nil {
			metricsTick = st.metricsTick.Get()
		}
		diag := a.screenDiagnosticsAllowed()
		return menuKey{
			open:        open,
			desktop:     a.desktop.open,
			blackout:    a.blackout,
			preset:      a.screenQualityPreset(),
			transport:   normalizeScreenTransport(a.prefs.ScreenTransport),
			diag:        diag,
			hudOpen:     diag && st.metricsHUDOpen.Load(),
			streamW:     a.desktop.state.Width,
			streamH:     a.desktop.state.Height,
			streamFPS:   a.desktop.state.FPS,
			metricsTick: metricsTick,
			lang:        a.resolveLocale(ctx),
		}
	}, func(st menuKey) {
		if !st.open || !st.desktop || st.blackout {
			return
		}
		lang := st.lang
		ui.Box().KeepFocus().Style(
			s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Right(0),
			s.ZIndex(62),
			s.Background(s.Hex("#000000").Alpha(0.32)),
			s.Align(s.Center), s.Justify(s.Start),
			s.Dynamic(func() s.Attr {
				in := safeArea.Get()
				sz := size.Get()
				topPad := max(float32(14), in.Top+fullscreenTopBarH+8)
				if sz.Width > sz.Height {
					topPad = max(float32(14), in.Top+12)
				}
				return s.Padding(topPad, max(float32(12), in.Right+12), max(float32(14), in.Bottom+12), max(float32(12), in.Left+12))
			}),
		).Children(func() {
			// Backdrop tap closes menu without stealing focus.
			ui.Box().KeepFocus().Role(ui.RoleButton).Label(i18n.T(lang, "screen.quality.closeMenu")).OnClick(func() {
				a.lastActivity = ctx.Now()
				a.closeQualityMenu()
			}).Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Right(0))

			ui.Column().KeepFocus().Label(i18n.T(lang, "screen.quality.menuTitle")).Style(
				s.Width(272), s.MaxWidth(s.Fill),
				s.Padding(12, 12), s.Gap(10),
				s.Background(s.Hex("#0F172A").Alpha(0.96)),
				s.BorderWidth(1), s.BorderColor(s.Hex("#F8FAFC").Alpha(0.14)),
				s.Radius(16),
			).Children(func() {
				// Header
				ui.Row().KeepFocus().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					ui.Text(i18n.T(lang, "screen.quality.menuTitle")).Style(
						s.Grow(1), s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Hex("#F8FAFC")), s.MaxLines(1),
					)
					ui.Box().KeepFocus().Role(ui.RoleButton).Label(i18n.T(lang, "screen.quality.closeMenu")).OnClick(func() {
						a.lastActivity = ctx.Now()
						a.closeQualityMenu()
					}).Style(
						s.Width(26), s.Height(26), s.Radius(radiusPill),
						s.Background(s.Hex("#FFFFFF").Alpha(0.08)),
						s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
						s.Pressed(s.Scale(.92)),
					).Children(func() {
						ui.Text("×").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(s.Hex("#CBD5E1")))
					})
				})

				// Section 1: 4 Quality Presets
				ui.Column().KeepFocus().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
					ui.Text(i18n.T(lang, "screen.quality.sectionQuality")).Style(
						s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(s.Hex("#94A3B8")),
					)
					presets := []struct {
						id       string
						titleKey string
						descKey  string
					}{
						{screenQualityAuto, "screen.quality.auto", "screen.quality.autoDesc"},
						{screenQualitySmooth, "screen.quality.smooth", "screen.quality.smoothDesc"},
						{screenQualityHD, "screen.quality.hd", "screen.quality.hdDesc"},
						{screenQualityUltra, "screen.quality.ultra", "screen.quality.ultraDesc"},
					}
					for _, opt := range presets {
						o := opt
						selected := st.preset == o.id
						bg := s.Hex("#FFFFFF").Alpha(0.04)
						border := s.Hex("#FFFFFF").Alpha(0.08)
						titleFg := s.Hex("#E2E8F0")
						descFg := s.Hex("#94A3B8")
						if selected {
							bg = s.Hex("#3B82F6").Alpha(0.20)
							border = s.Hex("#60A5FA").Alpha(0.45)
							titleFg = s.Hex("#93C5FD")
							descFg = s.Hex("#BFDBFE")
						}
						title := i18n.T(lang, o.titleKey)
						ui.Row().KeepFocus().Role(ui.RoleButton).Label(title).OnClick(func() {
							a.lastActivity = ctx.Now()
							a.setScreenQuality(o.id)
						}).Style(
							s.Width(s.Fill), s.Height(36), s.Padding(0, 10), s.Gap(8),
							s.Radius(10), s.Background(bg),
							s.BorderWidth(1), s.BorderColor(border),
							s.Align(s.Center), s.NoShrink(true),
							s.Pressed(s.Scale(.97)),
						).Children(func() {
							ui.Text(title).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(titleFg), s.NoShrink(true))
							ui.Text(i18n.T(lang, o.descKey)).Style(
								s.Grow(1), s.Basis(0), s.MinWidth(0),
								s.FontSize(11), s.TextColor(descFg), s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"),
							)
							if selected {
								ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
									drawIcon(p, r, "check", s.Hex("#60A5FA"))
								})
							}
						})
					}
				})

				// Section 2: Transport segmented toggle + status line
				ui.Column().KeepFocus().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
					ui.Text(i18n.T(lang, "screen.quality.sectionTransport")).Style(
						s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(s.Hex("#94A3B8")),
					)
					ui.Row().KeepFocus().Style(
						s.Width(s.Fill), s.Height(34), s.Padding(3), s.Gap(4),
						s.Radius(10), s.Background(s.Hex("#FFFFFF").Alpha(0.05)),
						s.BorderWidth(1), s.BorderColor(s.Hex("#FFFFFF").Alpha(0.08)),
						s.Align(s.Center),
					).Children(func() {
						for _, tr := range []struct {
							id       string
							labelKey string
						}{
							{screenTransportWebRTC, "screen.quality.transportWebRTC"},
							{screenTransportUDPFEC, "screen.quality.transportUDP"},
						} {
							tOpt := tr
							selected := st.transport == tOpt.id
							bg := s.Transparent
							fg := s.Hex("#94A3B8")
							if selected {
								bg = s.Hex("#3B82F6").Alpha(0.24)
								fg = s.Hex("#93C5FD")
							}
							lbl := i18n.T(lang, tOpt.labelKey)
							ui.Box().KeepFocus().Role(ui.RoleButton).Label(lbl).OnClick(func() {
								a.lastActivity = ctx.Now()
								a.setScreenTransport(tOpt.id)
							}).Style(
								s.Grow(1), s.Basis(0), s.Height(26), s.Radius(8),
								s.Background(bg), s.Align(s.Center), s.Justify(s.Center),
								s.Pressed(s.Scale(.96)),
							).Children(func() {
								ui.Text(lbl).Style(
									s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(fg),
									s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"),
								)
							})
						}
					})
					ui.Text(a.screenQualityMenuStatusSummary(lang)).Style(
						s.FontSize(11), s.TextColor(s.Hex("#94A3B8")), s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"),
					)
				})

				// Section 3 (Gated): Live technical metrics toggle row
				if st.diag {
					ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(s.Hex("#F8FAFC").Alpha(0.10)))
					stateKey := "screen.toggle.off"
					pillBg := s.Hex("#FFFFFF").Alpha(0.08)
					pillFg := s.Hex("#CBD5E1")
					if st.hudOpen {
						stateKey = "screen.toggle.on"
						pillBg = s.Hex("#3B82F6").Alpha(0.24)
						pillFg = s.Hex("#93C5FD")
					}
					toggleLabel := i18n.T(lang, "screen.metrics.toggle")
					ui.Row().KeepFocus().Role(ui.RoleButton).Label(toggleLabel).OnClick(func() {
						a.lastActivity = ctx.Now()
						a.toggleMetricsHUD()
					}).Style(
						s.Width(s.Fill), s.Height(34), s.Padding(0, 8), s.Gap(8),
						s.Radius(10), s.Background(s.Hex("#FFFFFF").Alpha(0.04)),
						s.BorderWidth(1), s.BorderColor(s.Hex("#FFFFFF").Alpha(0.08)),
						s.Align(s.Center), s.Pressed(s.Scale(.97)),
					).Children(func() {
						ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true)).Draw(func(p *ui.Painter, r ui.Rect) {
							drawIcon(p, r, "activity", pillFg)
						})
						ui.Text(toggleLabel).Style(
							s.Grow(1), s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Hex("#E2E8F0")), s.MaxLines(1),
						)
						ui.Box().Style(
							s.Height(22), s.Padding(0, 8), s.Radius(radiusPill),
							s.Background(pillBg), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
						).Children(func() {
							ui.Text(i18n.T(lang, stateKey)).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pillFg))
						})
					})
				}
			})
		})
	})
}

func (a *app) screenMetricsHUDOverlay() {
	ctx := ui.Current()
	stUI := screenQualityUIFor(a)

	type hudKey struct {
		open bool
		tick int
		lang domain.Language
	}
	ui.Box().PassThrough(true).Style(
		s.Position(s.Absolute), s.Top(8), s.Right(8), s.ZIndex(58),
	).Children(func() {
		ui.DynamicOn(func() hudKey {
			tick := 0
			if stUI.metricsTick != nil {
				tick = stUI.metricsTick.Get()
			}
			open := a.metricsHUDOpen()
			return hudKey{
				open: open,
				tick: tick,
				lang: a.resolveLocale(ctx),
			}
		}, func(k hudKey) {
			if !k.open {
				return
			}
			lang := k.lang
			m := a.readScreenMetricsForHUD()

			rttText := "-- ms"
			if m.RTTMs > 0 {
				rttText = fmt.Sprintf("%d ms", m.RTTMs)
			}
			rttCol := metricsRTTColor(m.RTTMs)

			renderPart := "-- ms"
			if m.RenderMs > 0 {
				renderPart = fmt.Sprintf("%.1f ms", m.RenderMs)
			}
			fpsPart := "-- fps"
			switch {
			case m.StaticScreen:
				fpsPart = i18n.T(lang, "screen.metrics.staticHold")
			case m.RenderFPS > 0 && m.TargetFPS > 0:
				fpsPart = fmt.Sprintf("%.0f/%d fps", m.RenderFPS, m.TargetFPS)
			case m.RenderFPS > 0:
				fpsPart = fmt.Sprintf("%.0f fps", m.RenderFPS)
			case m.TargetFPS > 0:
				fpsPart = fmt.Sprintf("%d fps", m.TargetFPS)
			}
			renderText := renderPart + " · " + fpsPart
			renderCol := metricsRenderColor(m.RenderMs)

			resText := i18n.T(lang, "screen.metrics.waiting")
			if m.Width > 0 && m.Height > 0 {
				parts := []string{fmt.Sprintf("%d×%d", m.Width, m.Height)}
				if m.Tier > 0 {
					parts = append(parts, fmt.Sprintf("T%d", m.Tier))
				}
				if codec := strings.ToUpper(strings.TrimSpace(m.Codec)); codec != "" {
					if codec == "HEVC" && m.HEVCMain10 {
						codec = "HEVC 10bit"
					}
					parts = append(parts, codec)
				}
				resText = strings.Join(parts, " · ")
			}

			bitratePart := "-- Mbps"
			if m.RxBitrateMbps > 0 {
				bitratePart = fmt.Sprintf("%.1f Mbps", m.RxBitrateMbps)
			}
			dropText := fmt.Sprintf("%s · %s %d (%s)",
				bitratePart,
				i18n.T(lang, "screen.metrics.dropped"),
				m.Dropped,
				i18n.T(lang, "screen.metrics.totalDropped", m.TotalDropped),
			)

			transportLabel := i18n.T(lang, "screen.transport.webrtc") + " WebRTC"
			if m.UDPActive {
				transportLabel = i18n.T(lang, "screen.transport.udpFec") + " UDP"
			}
			renderPath := i18n.T(lang, "screen.metrics.softwareFallback")
			if m.ZeroCopyActive {
				renderPath = i18n.T(lang, "screen.metrics.zeroCopy")
			}
			pathText := transportLabel + " · " + renderPath

			ui.Column().KeepFocus().Label(i18n.T(lang, "screen.metrics.title")).Style(
				s.Width(216), s.Padding(8, 10), s.Gap(5),
				s.Radius(12),
				s.Background(s.Hex("#0B1220").Alpha(0.88)),
				s.BorderWidth(1), s.BorderColor(s.Hex("#F8FAFC").Alpha(0.14)),
			).Children(func() {
				// Header row
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Text(i18n.T(lang, "screen.metrics.title")).Style(
						s.Grow(1), s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(s.Hex("#E2E8F0")), s.MaxLines(1),
					)
					ui.Box().KeepFocus().Role(ui.RoleButton).Label(i18n.T(lang, "screen.metrics.close")).OnClick(func() {
						a.lastActivity = ctx.Now()
						a.setMetricsHUDOpen(false)
					}).Style(
						s.Width(20), s.Height(20), s.Radius(radiusPill),
						s.Background(s.Hex("#FFFFFF").Alpha(0.10)),
						s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
						s.Pressed(s.Scale(.90)),
					).Children(func() {
						ui.Text("×").Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Hex("#CBD5E1")))
					})
				})

				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(s.Hex("#F8FAFC").Alpha(0.10)))

				// Hero metrics row: RTT | Render / FPS
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Start)).Children(func() {
					ui.Column().Style(s.Basis(68), s.Grow(0), s.Gap(1)).Children(func() {
						ui.Text(i18n.T(lang, "screen.metrics.rtt")).Style(s.FontSize(9.5), s.TextColor(s.Hex("#94A3B8")), s.MaxLines(1))
						ui.Text(rttText).Style(s.FontSize(12), s.FontWeight(s.Bold), s.FontFeatures("tnum"), s.TextColor(rttCol), s.MaxLines(1))
					})
					ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(1)).Children(func() {
						ui.Text(i18n.T(lang, "screen.metrics.render")).Style(s.FontSize(9.5), s.TextColor(s.Hex("#94A3B8")), s.MaxLines(1))
						ui.Text(renderText).Style(s.FontSize(11.5), s.FontWeight(s.Bold), s.FontFeatures("tnum"), s.TextColor(renderCol), s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"))
					})
				})

				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(s.Hex("#F8FAFC").Alpha(0.08)))

				// Compact detail lines
				detailRow := func(label, val string) {
					ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
						ui.Text(label).Style(s.Width(36), s.NoShrink(true), s.FontSize(10), s.TextColor(s.Hex("#94A3B8")), s.MaxLines(1))
						ui.Text(val).Style(
							s.Grow(1), s.Basis(0), s.MinWidth(0),
							s.FontSize(10), s.FontFeatures("tnum"), s.TextColor(s.Hex("#E2E8F0")),
							s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"),
						)
					})
				}
				detailRow(i18n.T(lang, "screen.metrics.resolution"), resText)
				detailRow(i18n.T(lang, "screen.metrics.bitrate"), dropText)
				detailRow(i18n.T(lang, "screen.metrics.transport"), pathText)
			})
		})
	})
}
