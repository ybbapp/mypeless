package ui

import (
	"math"
	"time"

	"github.com/egoist/mygo/style"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/buildinfo"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	devModeHoldSilent   = 2 * time.Second
	devModeHoldDuration = 10 * time.Second
	devModeHoldSlop     = 12.0
	devModeHoldTick     = 100 * time.Millisecond
	devModeRingStrokeW  = float32(1.75)
)

// debugDiagnosticsEnabled reports whether runtime developer diagnostics should
// be visible for the given settings (always true in Debug builds).
func debugDiagnosticsEnabled(settings domain.Settings) bool {
	return buildinfo.IsDebug() || settings.DevMode
}

// devModeHoldState tracks a 10-second pointer hold on the product Logo using
// OnPointer + ctx.After, with a 2s silent lead-in, 12px movement tolerance,
// and a generation counter to guard against stale timers.
type devModeHoldState struct {
	progress  *mygoui.Signal[float32]
	gen       uint64
	holding   bool
	startX    float32
	startY    float32
	startTime time.Time
	cancel    func()
	onTrigger func()
}

func newDevModeHoldState(onTrigger func()) *devModeHoldState {
	return &devModeHoldState{
		progress:  mygoui.NewSignal(float32(0)),
		onTrigger: onTrigger,
	}
}

func (h *devModeHoldState) reset() {
	h.gen++
	h.holding = false
	if h.cancel != nil {
		cancel := h.cancel
		h.cancel = nil
		cancel()
	}
	if h.progress.Peek() != 0 {
		h.progress.Set(0)
	}
}

func (h *devModeHoldState) handlePointer(ctx *mygoui.Context, ev mygoui.PointerEvent) {
	switch ev.Kind {
	case mygoui.PointerPress:
		if ev.Button != 0 {
			return
		}
		h.reset()
		h.holding = true
		h.startX = ev.X
		h.startY = ev.Y
		h.startTime = ctx.Now()
		g := h.gen
		h.cancel = ctx.After(devModeHoldSilent, func() {
			h.tick(ctx, g)
		})
	case mygoui.PointerMove:
		if !h.holding {
			return
		}
		if math.Hypot(float64(ev.X-h.startX), float64(ev.Y-h.startY)) > devModeHoldSlop {
			h.reset()
		}
	case mygoui.PointerRelease, mygoui.PointerCancel:
		h.reset()
	}
}

func (h *devModeHoldState) tick(ctx *mygoui.Context, g uint64) {
	if !h.holding || h.gen != g {
		return
	}
	h.cancel = nil
	elapsed := ctx.Now().Sub(h.startTime)
	if elapsed >= devModeHoldDuration {
		trigger := h.onTrigger
		h.reset()
		if trigger != nil {
			trigger()
		}
		return
	}
	if elapsed >= devModeHoldSilent {
		raw := float32(elapsed-devModeHoldSilent) / float32(devModeHoldDuration-devModeHoldSilent)
		if raw < 0.01 {
			raw = 0.01
		}
		if raw > 1 {
			raw = 1
		}
		h.progress.Set(raw)
	}
	next := min(devModeHoldTick, devModeHoldDuration-elapsed)
	h.cancel = ctx.After(next, func() {
		h.tick(ctx, g)
	})
}

func drawDevModeProgressRing(p *mygoui.Painter, r mygoui.Rect, progress float32, color style.Color) {
	if progress <= 0 || r.W <= 0 || r.H <= 0 {
		return
	}
	if progress > 1 {
		progress = 1
	}
	cx := r.X + r.W/2
	cy := r.Y + r.H/2
	radius := min(r.W, r.H)/2 - devModeRingStrokeW/2
	if radius <= 1 {
		return
	}
	const segments = 64
	var path mygoui.Path
	for i := 0; i <= segments; i++ {
		angle := -math.Pi/2 + (2*math.Pi*float64(i))/segments
		x := cx + radius*float32(math.Cos(angle))
		y := cy + radius*float32(math.Sin(angle))
		if i == 0 {
			path.MoveTo(x, y)
		} else {
			path.LineTo(x, y)
		}
	}
	path.Close().Cap(mygoui.RoundCap).Trim(0, progress)
	p.StrokePath(&path, devModeRingStrokeW, color)
}

func renderDevModeLogoEntry(boxSize, iconSize, radius float32, label string, onTrigger func()) *devModeHoldState {
	ctx := mygoui.Current()
	hold := newDevModeHoldState(onTrigger)
	mygoui.OnCleanup(hold.reset)
	outerSize := boxSize + 8
	mygoui.Box().
		Label(label).
		OnPointer(func(ev mygoui.PointerEvent) {
			hold.handlePointer(ctx, ev)
		}).
		Style(
			style.Width(outerSize),
			style.Height(outerSize),
			style.Align(style.Center),
			style.Justify(style.Center),
			style.NoShrink(true),
		).
		Draw(func(p *mygoui.Painter, r mygoui.Rect) {
			prog := hold.progress.Get()
			if prog <= 0 {
				return
			}
			ringColor := style.RGBA(15, 23, 42, 0.34)
			if ctx.Theme().Dark {
				ringColor = style.RGBA(248, 250, 252, 0.42)
			}
			drawDevModeProgressRing(p, r, prog, ringColor)
		}).
		Children(func() {
			brandBadge(boxSize, iconSize, radius)
		})
	return hold
}
