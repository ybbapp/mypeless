package mobileapp

import (
	"encoding/json"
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
			return "Tap to click · Hold to switch apps · Edge scroll"
		}
		return "轻点左键 · 长按滑切应用 · 右缘滚动"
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
