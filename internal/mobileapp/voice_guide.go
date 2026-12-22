package mobileapp

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	voiceGuideSecretKey     = "mobile-voice-guide"
	voiceGuideFirstDuration = 3500 * time.Millisecond
	voiceGuideNudgeDuration = 2500 * time.Millisecond
)

type voiceGuidePrefs struct {
	FirstHintSeen   bool `json:"firstHintSeen"`
	TapNudgeSeen    bool `json:"tapNudgeSeen"`
	HoldCount       int  `json:"holdCount"`
	TapCount        int  `json:"tapCount"`
	ConsecutiveHold int  `json:"consecutiveHold"`
}

// voiceGuideState manages progressive, non-blocking voice gesture onboarding
// without modifying app.go or session.go.
type voiceGuideState struct {
	persist     bool
	loaded      bool
	firstArmed  bool
	prefs       voiceGuidePrefs
	activeKind  *ui.Signal[string] // "", "first", "tap-nudge"
	dismissStop func()
}

var (
	voiceGuideMu    sync.Mutex
	voiceGuideStore = map[*app]*voiceGuideState{}
)

func voiceGuideFor(a *app) *voiceGuideState {
	voiceGuideMu.Lock()
	defer voiceGuideMu.Unlock()
	if g, ok := voiceGuideStore[a]; ok {
		return g
	}
	g := &voiceGuideState{
		persist:    a != nil && a.window != nil,
		activeKind: ui.NewSignal(""),
	}
	g.load()
	voiceGuideStore[a] = g
	return g
}

func (g *voiceGuideState) load() {
	if g.loaded {
		return
	}
	g.loaded = true
	if !g.persist {
		return
	}
	if raw, err := mygo.Secrets.Get(voiceGuideSecretKey); err == nil && len(raw) > 0 {
		_ = json.Unmarshal(raw, &g.prefs)
	}
}

func (g *voiceGuideState) save() {
	if !g.persist {
		return
	}
	if raw, err := json.Marshal(g.prefs); err == nil {
		_ = mygo.Secrets.Set(voiceGuideSecretKey, raw)
	}
}

func (g *voiceGuideState) stopTimer() {
	if g.dismissStop != nil {
		g.dismissStop()
		g.dismissStop = nil
	}
}

func (g *voiceGuideState) maybeShowFirst(ctx *ui.Context) {
	if g.prefs.FirstHintSeen || g.firstArmed {
		return
	}
	g.firstArmed = true
	g.stopTimer()
	g.activeKind.Set("first")
	g.dismissStop = ctx.After(voiceGuideFirstDuration, func() {
		g.dismissStop = nil
		g.dismiss(true)
	})
}

func (g *voiceGuideState) dismiss(markSeen bool) {
	g.stopTimer()
	kind := g.activeKind.Peek()
	if kind != "" {
		g.activeKind.Set("")
	}
	if markSeen && (kind == "first" || g.firstArmed) && !g.prefs.FirstHintSeen {
		g.prefs.FirstHintSeen = true
		g.save()
	}
}

func (g *voiceGuideState) recordHoldSent(ctx *ui.Context) {
	g.dismiss(true)
	g.prefs.HoldCount++
	g.prefs.ConsecutiveHold++
	if g.prefs.ConsecutiveHold >= 3 && g.prefs.TapCount == 0 && !g.prefs.TapNudgeSeen {
		g.prefs.TapNudgeSeen = true
		g.save()
		g.stopTimer()
		g.activeKind.Set("tap-nudge")
		g.dismissStop = ctx.After(voiceGuideNudgeDuration, func() {
			g.dismissStop = nil
			if g.activeKind.Peek() == "tap-nudge" {
				g.activeKind.Set("")
			}
		})
		return
	}
	g.save()
}

func (g *voiceGuideState) recordTapUsed() {
	g.dismiss(true)
	g.prefs.TapCount++
	g.prefs.ConsecutiveHold = 0
	g.save()
}

func (g *voiceGuideState) mastered() bool {
	return g.prefs.HoldCount >= 2 && g.prefs.TapCount >= 2
}

func voiceGuideLocale(ctx *ui.Context) domain.Language {
	if ctx != nil && domain.Language(ctx.Locale()) == domain.LanguageEnglish {
		return domain.LanguageEnglish
	}
	return domain.LanguageChinese
}

func voiceGuideCopy(ctx *ui.Context, key string) string {
	en := voiceGuideLocale(ctx) == domain.LanguageEnglish
	switch key {
	case "holdMain":
		if en {
			return "Hold to talk"
		}
		return "按住说话"
	case "holdSub":
		if en {
			return "Tap to keep talking"
		}
		return "轻点持续听写"
	case "firstBubble":
		if en {
			return "Hold to send · Tap for hands-free"
		}
		return "按住松手即发 · 轻点持续说话"
	case "tapNudge":
		if en {
			return "Tap once for hands-free"
		}
		return "轻点一下即可免持持续说话"
	case "releaseSend":
		if en {
			return "Release to send"
		}
		return "松手发送"
	case "slideUpCancel":
		if en {
			return "Slide up to cancel"
		}
		return "上滑取消"
	case "releaseCancel":
		if en {
			return "Release to cancel"
		}
		return "松手取消"
	case "tapStop":
		if en {
			return "Tap to stop"
		}
		return "轻点结束"
	case "lockedSub":
		if en {
			return "Hands-free listening"
		}
		return "持续听写中"
	case "padHint":
		if en {
			return "Tap · Double-tap drag · Hold switch apps · Edge scroll"
		}
		return "轻点左键 · 双击拖拽 · 长按切应用 · 右缘滚动"
	case "switcherHint":
		if en {
			return "Slide to pick · Release to switch · ↑ Up to cancel"
		}
		return "左右滑选应用 · 松手切换 · ↑上滑取消"
	case "systemSwitcherHint":
		if en {
			return "Release to switch · ↑ Up to cancel"
		}
		return "松手切换 · ↑上滑取消"
	case "systemSwitcherReady":
		if en {
			return "Active"
		}
		return "已打开"
	case "systemSwitcherCancelled":
		if en {
			return "Cancelled"
		}
		return "已取消"
	case "switcherCancel":
		if en {
			return "Release to cancel"
		}
		return "松手取消切换"
	default:
		return ""
	}
}

// voiceGuideOverlay renders the non-blocking, pointer-pass-through micro-bubble
// at the lower edge of the trackpad stage so it never overlaps any control key.
func (a *app) voiceGuideOverlay() {
	ctx := ui.Current()
	guide := voiceGuideFor(a)
	ui.OnCleanup(guide.stopTimer)

	ui.DynamicOn(func() string {
		a.revision.Get()
		if a.reconnecting || !a.hasControl() || a.keyboardOpen.Get() || a.composerModeValue() != "voice" || a.toolsSig.Get() != "" || a.desktop.open {
			return ""
		}
		state := a.voiceControls()
		if state.recording || state.starting || state.busy {
			return ""
		}
		return guide.activeKind.Get()
	}, func(kind string) {
		if kind == "" {
			return
		}
		text := voiceGuideCopy(ctx, "firstBubble")
		if kind == "tap-nudge" {
			text = voiceGuideCopy(ctx, "tapNudge")
		}
		enter := ui.NewAnimated(0, ui.Animation{Duration: 180 * time.Millisecond})
		enter.Set(1)
		ui.Box().PassThrough(true).Style(
			s.Position(s.Absolute), s.Bottom(10), s.Left(12), s.Right(12),
			s.Align(s.Center), s.Justify(s.Center), s.ZIndex(6),
		).Children(func() {
			ui.Row().PassThrough(true).Label(text).Style(
				s.Height(30), s.Padding(0, 13), s.Gap(7),
				s.Radius(radiusPill), s.BorderWidth(1),
				s.Align(s.Center), s.Justify(s.Center), s.MaxWidth(s.Fill),
				s.Dynamic(func() s.Attr {
					th := remotePalette(ctx.Theme().Dark)
					v := enter.Get()
					return s.Of(
						s.Background(th.FloatingBg.Alpha(0.95)),
						s.BorderColor(th.Accent.Alpha(0.32)),
						s.Shadow(th.ShadowFloat),
						s.Opacity(v),
						s.Translate(0, 6*(1-v)),
					)
				}),
			).Children(func() {
				ui.Box().PassThrough(true).Style(s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true), s.Dynamic(func() s.Attr {
					return s.Background(remotePalette(ctx.Theme().Dark).Accent)
				}))
				ui.Text(text).PassThrough(true).Style(
					s.FontSize(12), s.FontWeight(s.Medium), s.MaxLines(1), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1),
					s.Dynamic(func() s.Attr {
						return s.TextColor(remotePalette(ctx.Theme().Dark).Text)
					}),
				)
			})
		})
	})
}

// drawSystemAppSwitcherTitleHUD renders the frosted Cmd+Tab overlay with 3-slot
// app titles (previous, enlarged active target, next), directional step arrows,
// and the smooth rose-red upward-cancel gradient so users can switch apps while
// looking only at the phone screen.
func drawSystemAppSwitcherTitleHUD(painter *ui.Painter, ctx *ui.Context, rect ui.Rect, th remoteTheme, st appSwitcherHUDState) {
	cancelP := float32(min(1, max(0, st.cancelProgress)))
	if st.cancelActive {
		cancelP = 1
	}
	ringColor := th.Accent.MixOklab(th.Danger, cancelP)
	badgeText := th.AccentText.MixOklab(th.DangerText, cancelP)
	pillBg := th.AccentSoft.MixOklab(th.DangerSoft, cancelP)
	cardBg := th.FloatingBg.MixOklab(th.DangerSoft, cancelP*0.28).Alpha(.96)

	// Highlight the trackpad perimeter while switcher mode is active.
	painter.Border(ui.Rect{X: rect.X + 1, Y: rect.Y + 1, W: rect.W - 2, H: rect.H - 2}, ringColor.Alpha(.72), 1.5, radiusStage-1)

	cardH := float32(98)
	cardW := max(float32(200), rect.W-28)
	card := ui.Rect{
		X: rect.X + (rect.W-cardW)/2,
		Y: rect.Y + (rect.H-cardH)/2,
		W: cardW,
		H: cardH,
	}
	painter.Fill(card, cardBg, 18)
	painter.Border(card, ringColor.Alpha(.52), 1.2, 18)

	// Top row: ⌘ Tab keycap badge (left) + active app index or cancelled label (right).
	badgeRect := ui.Rect{X: card.X + 12, Y: card.Y + 10, W: 48, H: 19}
	painter.Fill(badgeRect, th.ControlBg, 6)
	painter.Border(badgeRect, th.BorderStrong.MixOklab(th.Danger.Alpha(.45), cancelP), 1, 6)
	badgeLayout := ctx.ShapeText("⌘ Tab", s.Of(s.FontSize(10.5), s.FontWeight(s.Semibold), s.MaxLines(1)), badgeRect.W-6)
	painter.Text(badgeLayout, badgeRect.X+(badgeRect.W-badgeLayout.Width)/2, badgeRect.Y+(badgeRect.H-badgeLayout.Height)/2, badgeText)

	total := len(st.apps)
	idx := ((st.index % total) + total) % total
	counter := fmt.Sprintf("%d / %d", idx+1, total)
	counterColor := th.TextMuted
	if st.cancelActive {
		counter = voiceGuideCopy(ctx, "systemSwitcherCancelled")
		counterColor = th.DangerText
	} else if st.steps != 0 {
		counterColor = ringColor
	}
	cntLayout := ctx.ShapeText(counter, s.Of(s.FontSize(11), s.FontWeight(s.Semibold), s.MaxLines(1)), 76)
	painter.Text(cntLayout, card.X+card.W-12-cntLayout.Width, card.Y+10+(19-cntLayout.Height)/2, counterColor)

	// Middle row: 3-slot app titles (prev | highlighted enlarged current | next).
	midY := card.Y + 51
	curName := st.apps[idx].Name
	curTextColor := th.Text
	if st.cancelActive {
		curTextColor = th.DangerText
	}
	curLayout := ctx.ShapeText(curName, s.Of(s.FontSize(15.5), s.FontWeight(s.Bold), s.MaxLines(1)), card.W*0.54)
	pillW := min(card.W-44, max(float32(82), curLayout.Width+24))
	pillH := float32(28)
	pillRect := ui.Rect{X: card.X + (card.W-pillW)/2, Y: midY - pillH/2, W: pillW, H: pillH}
	painter.Fill(pillRect, pillBg, 10)
	painter.Border(pillRect, ringColor.Alpha(.42), 1.1, 10)
	painter.Text(curLayout, pillRect.X+(pillRect.W-curLayout.Width)/2, pillRect.Y+(pillRect.H-curLayout.Height)/2, curTextColor)

	if total > 1 {
		prevName := st.apps[(idx-1+total)%total].Name
		nextName := st.apps[(idx+1)%total].Name
		sideMax := max(float32(0), pillRect.X-card.X-16)
		if sideMax >= 22 {
			prevColor := th.TextMuted.Alpha(.72)
			nextColor := th.TextMuted.Alpha(.72)
			if st.direction < 0 {
				prevColor = ringColor.Alpha(.9)
			} else if st.direction > 0 {
				nextColor = ringColor.Alpha(.9)
			}
			prevLayout := ctx.ShapeText(prevName, s.Of(s.FontSize(11.5), s.FontWeight(s.Medium), s.MaxLines(1)), sideMax)
			painter.Text(prevLayout, pillRect.X-8-prevLayout.Width, midY-prevLayout.Height/2, prevColor)
			nextLayout := ctx.ShapeText(nextName, s.Of(s.FontSize(11.5), s.FontWeight(s.Medium), s.MaxLines(1)), sideMax)
			painter.Text(nextLayout, pillRect.X+pillRect.W+8, midY-nextLayout.Height/2, nextColor)
		}
	}

	// Bottom row: directional step arrows flanking the spatial gesture hint.
	hintStr := voiceGuideCopy(ctx, "systemSwitcherHint")
	if st.cancelActive || cancelP >= 0.85 {
		hintStr = voiceGuideCopy(ctx, "switcherCancel")
	}
	hintCol := th.TextMuted.Alpha(.85).MixOklab(th.DangerText, cancelP)
	leftCol := th.TextMuted.Alpha(.68)
	rightCol := th.TextMuted.Alpha(.68)
	if st.direction < 0 {
		leftCol = ringColor
	} else if st.direction > 0 {
		rightCol = ringColor
	}
	bottomY := card.Y + card.H - 15
	hintLayout := ctx.ShapeText(hintStr, s.Of(s.FontSize(10.5), s.FontWeight(s.Medium), s.TextAlign(s.Center), s.MaxLines(1)), max(float32(60), card.W-48))
	hintX := card.X + (card.W-hintLayout.Width)/2
	painter.Text(hintLayout, hintX, bottomY-hintLayout.Height/2, hintCol)

	leftArr := ctx.ShapeText("‹", s.Of(s.FontSize(13), s.FontWeight(s.Bold), s.MaxLines(1)), 14)
	rightArr := ctx.ShapeText("›", s.Of(s.FontSize(13), s.FontWeight(s.Bold), s.MaxLines(1)), 14)
	painter.Text(leftArr, max(card.X+12, hintX-14-leftArr.Width), bottomY-leftArr.Height/2, leftCol)
	painter.Text(rightArr, min(card.X+card.W-12-rightArr.Width, hintX+hintLayout.Width+14), bottomY-rightArr.Height/2, rightCol)
}
