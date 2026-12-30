package mobileapp

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	// cursorBlendGain pulls the predicted local cursor smoothly toward the
	// authoritative Mac coordinate once pointer motion settles.
	cursorBlendGain = 0.35
	// cursorBackwardBlendGain uses ultra-low correction weight when RTT-delayed
	// remote coordinates pull opposite to active local finger motion.
	cursorBackwardBlendGain = 0.04
	cursorForwardBlendGain  = 0.16
	cursorSettleBlendGain   = 0.22
	cursorSnapDist          = 0.08
	cursorActiveSnapDist    = 0.24
	cursorPredSettleTime    = 45 * time.Millisecond
	cursorPredActiveTime    = 180 * time.Millisecond
	cursorClickHaloDuration = 160 * time.Millisecond
)

// remoteCursorState holds the latest authoritative Mac pointer state together
// with optional local trackpad prediction for zero-latency feel.
type remoteCursorState struct {
	HasRemote   bool
	DisplayID   uint32
	RemoteX     float64
	RemoteY     float64
	Visible     bool
	Shape       domain.ScreenCursorShape
	Lens        *domain.ScreenCursorLens
	PredX       float64
	PredY       float64
	LastPredDX  float64
	LastPredDY  float64
	LastPredAt  time.Time
	ClickAt     time.Time
	ClickButton string
}

func (c *remoteCursorState) recordClick(button string, now time.Time) {
	c.ClickAt = now
	c.ClickButton = button
}

func (c *remoteCursorState) reset() {
	*c = remoteCursorState{}
}

func (c *remoteCursorState) applyRemote(msg domain.ScreenCursorState, now time.Time) {
	displayChanged := c.HasRemote && c.DisplayID != msg.DisplayID
	c.HasRemote = true
	c.DisplayID = msg.DisplayID
	c.RemoteX = min(1, max(0, msg.X))
	c.RemoteY = min(1, max(0, msg.Y))
	c.Visible = msg.Visible
	c.Shape = domain.NormalizeScreenCursorShape(msg.Shape)
	if msg.Lens != nil {
		cp := *msg.Lens
		c.Lens = &cp
	} else {
		c.Lens = nil
	}

	if displayChanged || c.LastPredAt.IsZero() {
		c.PredX, c.PredY = c.RemoteX, c.RemoteY
		c.LastPredDX, c.LastPredDY = 0, 0
		return
	}
	age := now.Sub(c.LastPredAt)
	if age > cursorPredActiveTime {
		c.PredX, c.PredY = c.RemoteX, c.RemoteY
		c.LastPredDX, c.LastPredDY = 0, 0
		return
	}
	errX := c.RemoteX - c.PredX
	errY := c.RemoteY - c.PredY
	dist := math.Hypot(errX, errY)

	// While actively predicting, keep a larger snap threshold so normal fast
	// drags over Wi-Fi RTT never hard-snap backwards to a stale echo.
	snapDist := cursorSnapDist
	if age <= cursorPredSettleTime {
		snapDist = cursorActiveSnapDist
	}
	if dist >= snapDist {
		c.PredX, c.PredY = c.RemoteX, c.RemoteY
		return
	}

	// Suppress backward RTT pull-back while local motion is active, then
	// smoothly converge toward the authoritative coordinate after stopping.
	gain := cursorBlendGain
	if age <= cursorPredSettleTime {
		if errX*c.LastPredDX+errY*c.LastPredDY < 0 {
			gain = cursorBackwardBlendGain
		} else {
			gain = cursorForwardBlendGain
		}
	} else {
		progress := float64(age-cursorPredSettleTime) / float64(cursorPredActiveTime-cursorPredSettleTime)
		progress = min(1, max(0, progress))
		gain = cursorSettleBlendGain + (cursorBlendGain-cursorSettleBlendGain)*progress
	}
	c.PredX += errX * gain
	c.PredY += errY * gain
}

// applyLocalDelta immediately advances the predicted normalized cursor position
// when the user drags on the trackpad, before Mac echoes the new coordinate.
func (c *remoteCursorState) applyLocalDelta(dx, dy, dispW, dispH float64, now time.Time) {
	if !c.HasRemote || dispW <= 0 || dispH <= 0 {
		return
	}
	ndx := dx / dispW
	ndy := dy / dispH
	c.PredX = min(1, max(0, c.PredX+ndx))
	c.PredY = min(1, max(0, c.PredY+ndy))
	if ndx != 0 || ndy != 0 {
		if !c.LastPredAt.IsZero() && now.Sub(c.LastPredAt) <= cursorPredSettleTime {
			c.LastPredDX = c.LastPredDX*0.5 + ndx*0.5
			c.LastPredDY = c.LastPredDY*0.5 + ndy*0.5
		} else {
			c.LastPredDX = ndx
			c.LastPredDY = ndy
		}
	}
	c.LastPredAt = now
}

func (c *remoteCursorState) displayPos() (x, y float64, visible bool) {
	if !c.HasRemote || !c.Visible {
		return 0, 0, false
	}
	return c.PredX, c.PredY, true
}

// containImageRect computes the exact destination rectangle where ui.Contain
// places an imgW x imgH frame inside container.
func containImageRect(container ui.Rect, imgW, imgH int) ui.Rect {
	if container.W <= 0 || container.H <= 0 || imgW <= 0 || imgH <= 0 {
		return container
	}
	cw, ch := float64(container.W), float64(container.H)
	iw, ih := float64(imgW), float64(imgH)
	scale := min(cw/iw, ch/ih)
	dw := iw * scale
	dh := ih * scale
	return ui.Rect{
		X: container.X + float32((cw-dw)/2),
		Y: container.Y + float32((ch-dh)/2),
		W: float32(dw),
		H: float32(dh),
	}
}

// projectCursorToFrame maps normalized display coordinates (nx, ny) into
// normalized video-frame coordinates. In normal 1x mode it is the identity map;
// in floating magnifier (zoom) mode it projects through the active lens source
// and destination rectangles so clicks and cursor rendering align accurately.
func projectCursorToFrame(nx, ny float64, lens *domain.ScreenCursorLens) (float64, float64) {
	nx = min(1, max(0, nx))
	ny = min(1, max(0, ny))
	if !validCursorLens(lens) {
		return nx, ny
	}
	u := (nx - lens.SrcX) / lens.SrcW
	v := (ny - lens.SrcY) / lens.SrcH
	u = min(1, max(0, u))
	v = min(1, max(0, v))
	return min(1, max(0, lens.DstX+u*lens.DstW)), min(1, max(0, lens.DstY+v*lens.DstH))
}

func validCursorLens(lens *domain.ScreenCursorLens) bool {
	return lens != nil && lens.SrcW > 0 && lens.SrcH > 0 && lens.DstW > 0 && lens.DstH > 0
}

func (v *desktopView) activeLoupe() *domain.ScreenCursorLens {
	if v.zoom > 1.01 && validCursorLens(v.cursor.Lens) {
		return v.cursor.Lens
	}
	return nil
}

func (v *desktopView) frameSize() (int, int) {
	if v.texture != nil {
		if w, h := v.texture.Size(); w > 0 && h > 0 {
			return int(w), int(h)
		}
	} else if v.bitmap != nil {
		return v.bitmap.Size()
	}
	return v.state.Width, v.state.Height
}

// loupePointerDelta latches the lens geometry at press so movement of the
// composited lens during a drag cannot change which gesture owns the finger.
func (a *app) loupePointerDelta(stage ui.Rect, at point, lens *domain.ScreenCursorLens) func(point, point) point {
	v := &a.desktop
	frame := v.viewportFrameRect(stage)
	if frame.W <= 0 || frame.H <= 0 {
		return nil
	}
	normalized := func(p point) point {
		return point{(p.x - float64(frame.X)) / float64(frame.W), (p.y - float64(frame.Y)) / float64(frame.H)}
	}
	inside := normalized(at)
	if inside.x < lens.DstX || inside.x > lens.DstX+lens.DstW || inside.y < lens.DstY || inside.y > lens.DstY+lens.DstH {
		return nil
	}
	clampToLens := func(p point) point {
		n := normalized(p)
		return point{
			min(lens.DstX+lens.DstW, max(lens.DstX, n.x)),
			min(lens.DstY+lens.DstH, max(lens.DstY, n.y)),
		}
	}
	displayW, displayH := a.activeDisplayLogicalSize()
	return func(from, to point) point {
		delta := clampToLens(to).sub(clampToLens(from))
		dx, dy := delta.x*lens.SrcW/lens.DstW, delta.y*lens.SrcH/lens.DstH
		if live := v.activeLoupe(); live != nil && v.cursor.HasRemote {
			// Limit motion to the visible source without pulling a predicted cursor
			// back into an older frame when the Mac's cursor update is still in flight.
			dx = min(max(0, live.SrcX+live.SrcW-v.cursor.PredX), max(min(0, live.SrcX-v.cursor.PredX), dx))
			dy = min(max(0, live.SrcY+live.SrcH-v.cursor.PredY), max(min(0, live.SrcY-v.cursor.PredY), dy))
		}
		return point{dx * displayW, dy * displayH}
	}
}

// cursorScreenPoint converts a normalized display cursor coordinate to exact
// UI coordinates in the fitted and transformed video frame.
func cursorScreenPoint(frame ui.Rect, nx, ny float64, lens *domain.ScreenCursorLens) (float32, float32) {
	fx, fy := projectCursorToFrame(nx, ny, lens)
	return frame.X + float32(fx)*frame.W, frame.Y + float32(fy)*frame.H
}

func (a *app) activeDisplayLogicalSize() (float64, float64) {
	// Prefer the active display's explicit logical point dimensions when reported
	// by newer Macs; fall back to pixel dimensions with >2200 halving for legacy hosts.
	for _, d := range a.desktop.state.Displays {
		if d.Active {
			if d.LogicalWidth > 0 && d.LogicalHeight > 0 {
				return float64(d.LogicalWidth), float64(d.LogicalHeight)
			}
			if d.Width > 0 && d.Height > 0 {
				w, h := float64(d.Width), float64(d.Height)
				if max(w, h) > 2200 {
					w /= 2
					h /= 2
				}
				return w, h
			}
		}
	}
	if a.pad.screen.x > 0 && a.pad.screen.y > 0 {
		return a.pad.screen.x, a.pad.screen.y
	}
	if a.desktop.state.Width > 0 && a.desktop.state.Height > 0 {
		w, h := float64(a.desktop.state.Width), float64(a.desktop.state.Height)
		if max(w, h) > 2200 {
			w /= 2
			h /= 2
		}
		return w, h
	}
	return 1920, 1080
}

func (a *app) predictCursorDelta(dx, dy float64) {
	if !a.desktop.open || !a.desktop.state.CursorSep {
		return
	}
	w, h := a.activeDisplayLogicalSize()
	a.desktop.cursor.applyLocalDelta(dx, dy, w, h, a.now())
	if a.desktop.viewScale > viewportPanThreshold && a.desktop.cursor.HasRemote && (dx != 0 || dy != 0) {
		a.desktop.followCursor = true
		if a.desktop.keepCursorInComfortBox(a.vpadStageRect(), a.desktop.cursor.PredX, a.desktop.cursor.PredY) {
			return
		}
	}
	if a.desktop.surface != nil {
		a.desktop.surface.Repaint()
	}
}

func (a *app) noteLocalCursorClick(button string) {
	if !a.desktop.open || !a.desktop.state.CursorSep {
		return
	}
	now := time.Now()
	if a.now != nil {
		now = a.now()
	}
	a.desktop.cursor.recordClick(button, now)
	if a.desktop.surface != nil {
		a.desktop.surface.Repaint()
	}
}

func (v *desktopView) canDrawLocalCursor() bool {
	// The host only emits screen-cursor frames while SCStream hides the system
	// cursor (showsCursor=false). Allowing HasRemote prevents a double-blind
	// blackout if a stale screen-state omits cursorSep during a tier switch,
	// while legacy hosts that never emit screen-cursor stay disabled.
	return (v.state.CursorSep || v.cursor.HasRemote) && (v.bitmap != nil || v.texture != nil) && v.notice == ""
}

func (a *app) drawLocalCursor(p *ui.Painter, frame ui.Rect) bool {
	v := &a.desktop
	if !v.canDrawLocalCursor() {
		return false
	}
	nx, ny, visible := v.cursor.displayPos()
	if !visible {
		return false
	}
	x, y := cursorScreenPoint(frame, nx, ny, v.activeLoupe())
	if !v.cursor.ClickAt.IsZero() {
		now := p.Now()
		if now.IsZero() && a.now != nil {
			now = a.now()
		}
		elapsed := now.Sub(v.cursor.ClickAt)
		if elapsed >= 0 && elapsed < cursorClickHaloDuration {
			progress := float32(elapsed.Seconds() / cursorClickHaloDuration.Seconds())
			paintCursorClickHalo(p, x, y, v.cursor.ClickButton, progress)
			p.RepaintNext()
		} else if elapsed >= cursorClickHaloDuration {
			v.cursor.ClickAt = time.Time{}
		}
	}
	paintCursorShape(p, x, y, v.cursor.Shape)
	return true
}

func paintCursorClickHalo(p *ui.Painter, x, y float32, button string, progress float32) {
	progress = min(1, max(0, progress))
	radius := float32(5.5 + 12.5*progress)
	alpha := float32(0.72 * (1 - progress))
	col := s.Hex("#60A5FA")
	if button == "right" {
		col = s.Hex("#FBBF24")
	}
	p.Border(ui.Rect{X: x - radius, Y: y - radius, W: radius * 2, H: radius * 2}, col.Alpha(alpha), 1.8, radius)
}

func paintCursorShape(p *ui.Painter, x, y float32, shape domain.ScreenCursorShape) {
	dark := s.Hex("#0B1020").Alpha(0.95)
	light := s.Hex("#FFFFFF")
	switch domain.NormalizeScreenCursorShape(shape) {
	case domain.ScreenCursorIBeam:
		// Crisp vertical I-beam centered at (x, y).
		p.Line(x, y-9, x, y+9, 3.6, dark)
		p.Line(x-4, y-9, x+4, y-9, 3.2, dark)
		p.Line(x-4, y+9, x+4, y+9, 3.2, dark)
		p.Line(x, y-9, x, y+9, 1.6, light)
		p.Line(x-3.5, y-9, x+3.5, y-9, 1.4, light)
		p.Line(x-3.5, y+9, x+3.5, y+9, 1.4, light)
	case domain.ScreenCursorCrosshair:
		p.Line(x-9, y, x+9, y, 3.4, dark)
		p.Line(x, y-9, x, y+9, 3.4, dark)
		p.Line(x-8, y, x+8, y, 1.5, light)
		p.Line(x, y-8, x, y+8, 1.5, light)
	case domain.ScreenCursorPointer:
		// Distinct pointing-hand silhouette anchored at fingertip (x, y).
		var path ui.Path
		path.MoveTo(x-1.5, y+1.5)
		path.LineTo(x-1.5, y+10.5)
		path.LineTo(x-4.2, y+8.6)
		path.LineTo(x-5.4, y+10.2)
		path.LineTo(x-1.2, y+16.5)
		path.LineTo(x+7.6, y+16.5)
		path.LineTo(x+9.0, y+11.2)
		path.LineTo(x+9.0, y+7.6)
		path.LineTo(x+6.4, y+7.2)
		path.LineTo(x+4.2, y+6.8)
		path.LineTo(x+2.0, y+6.4)
		path.LineTo(x+2.0, y+1.5)
		path.Close()
		p.StrokePath(&path, 2.6, dark)
		p.FillPath(&path, light)
	case domain.ScreenCursorOpenHand:
		// Hollow outlined open ring to distinguish open-hand hover from closed grip.
		r := float32(7.2)
		p.Border(ui.Rect{X: x - r - 1.2, Y: y - r - 1.2, W: (r + 1.2) * 2, H: (r + 1.2) * 2}, dark, 3.6, r+1.2)
		p.Border(ui.Rect{X: x - r, Y: y - r, W: r * 2, H: r * 2}, light, 1.9, r)
	case domain.ScreenCursorClosedHand:
		// Compact solid grip dot with crisp dark outline for active dragging.
		r := float32(5.2)
		outer := r + 1.9
		p.Fill(ui.Rect{X: x - outer, Y: y - outer, W: outer * 2, H: outer * 2}, dark, outer)
		p.Fill(ui.Rect{X: x - r, Y: y - r, W: r * 2, H: r * 2}, light, r)
	default:
		// High-contrast classic macOS-style arrow anchored at exact tip (x, y).
		var path ui.Path
		path.MoveTo(x, y)
		path.LineTo(x, y+17)
		path.LineTo(x+4.2, y+13.2)
		path.LineTo(x+7.4, y+19.2)
		path.LineTo(x+9.8, y+17.9)
		path.LineTo(x+6.6, y+11.9)
		path.LineTo(x+12.0, y+11.6)
		path.Close()
		p.StrokePath(&path, 2.8, dark)
		p.FillPath(&path, light)
	}
}
