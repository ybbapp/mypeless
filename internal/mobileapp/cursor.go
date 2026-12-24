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
	// authoritative Mac coordinate while eliminating rubber-banding on tiny RTTs.
	cursorBlendGain      = 0.35
	cursorSnapDist       = 0.08
	cursorPredActiveTime = 180 * time.Millisecond
)

// remoteCursorState holds the latest authoritative Mac pointer state together
// with optional local trackpad prediction for zero-latency feel.
type remoteCursorState struct {
	HasRemote  bool
	DisplayID  uint32
	RemoteX    float64
	RemoteY    float64
	Visible    bool
	Shape      domain.ScreenCursorShape
	Lens       *domain.ScreenCursorLens
	PredX      float64
	PredY      float64
	LastPredAt time.Time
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

	if displayChanged || c.LastPredAt.IsZero() || now.Sub(c.LastPredAt) > cursorPredActiveTime {
		c.PredX, c.PredY = c.RemoteX, c.RemoteY
		return
	}
	dist := math.Hypot(c.RemoteX-c.PredX, c.RemoteY-c.PredY)
	if dist >= cursorSnapDist {
		c.PredX, c.PredY = c.RemoteX, c.RemoteY
		return
	}
	c.PredX += (c.RemoteX - c.PredX) * cursorBlendGain
	c.PredY += (c.RemoteY - c.PredY) * cursorBlendGain
}

// applyLocalDelta immediately advances the predicted normalized cursor position
// when the user drags on the trackpad, before Mac echoes the new coordinate.
func (c *remoteCursorState) applyLocalDelta(dx, dy, dispW, dispH float64, now time.Time) {
	if !c.HasRemote || dispW <= 0 || dispH <= 0 {
		return
	}
	c.PredX = min(1, max(0, c.PredX+dx/dispW))
	c.PredY = min(1, max(0, c.PredY+dy/dispH))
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
	if lens == nil || lens.SrcW <= 0 || lens.SrcH <= 0 || lens.DstW <= 0 || lens.DstH <= 0 {
		return nx, ny
	}
	u := (nx - lens.SrcX) / lens.SrcW
	v := (ny - lens.SrcY) / lens.SrcH
	u = min(1, max(0, u))
	v = min(1, max(0, v))
	return min(1, max(0, lens.DstX+u*lens.DstW)), min(1, max(0, lens.DstY+v*lens.DstH))
}

// cursorScreenPoint converts a normalized display cursor coordinate to exact
// UI coordinates inside the container hosting a ui.Contain video bitmap.
func cursorScreenPoint(container ui.Rect, imgW, imgH int, nx, ny float64, lens *domain.ScreenCursorLens) (float32, float32) {
	imgRect := containImageRect(container, imgW, imgH)
	fx, fy := projectCursorToFrame(nx, ny, lens)
	return imgRect.X + float32(fx)*imgRect.W, imgRect.Y + float32(fy)*imgRect.H
}

func (a *app) activeDisplayLogicalSize() (float64, float64) {
	if a.pad.screen.x > 0 && a.pad.screen.y > 0 {
		return a.pad.screen.x, a.pad.screen.y
	}
	if a.desktop.state.Width > 0 && a.desktop.state.Height > 0 {
		return float64(a.desktop.state.Width), float64(a.desktop.state.Height)
	}
	return 1920, 1080
}

func (a *app) predictCursorDelta(dx, dy float64) {
	if !a.desktop.open || !a.desktop.state.CursorSep {
		return
	}
	w, h := a.activeDisplayLogicalSize()
	a.desktop.cursor.applyLocalDelta(dx, dy, w, h, a.now())
	if a.desktop.surface != nil {
		a.desktop.surface.Repaint()
	}
}

func (a *app) drawLocalCursor(p *ui.Painter, container ui.Rect) {
	v := &a.desktop
	if !v.state.CursorSep || v.bitmap == nil || v.notice != "" {
		return
	}
	nx, ny, visible := v.cursor.displayPos()
	if !visible {
		return
	}
	imgW, imgH := v.state.Width, v.state.Height
	if imgW <= 0 || imgH <= 0 {
		imgW, imgH = int(container.W), int(container.H)
	}
	x, y := cursorScreenPoint(container, imgW, imgH, nx, ny, v.cursor.Lens)
	paintCursorShape(p, x, y, v.cursor.Shape)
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
		var path ui.Path
		path.MoveTo(x, y)
		path.LineTo(x, y+13)
		path.LineTo(x+3.5, y+10.5)
		path.LineTo(x+7, y+15)
		path.LineTo(x+10, y+12.5)
		path.LineTo(x+7, y+8)
		path.LineTo(x+11.5, y+8)
		path.Close()
		p.StrokePath(&path, 2.8, dark)
		p.FillPath(&path, light)
	case domain.ScreenCursorOpenHand, domain.ScreenCursorClosedHand:
		r := float32(7)
		if shape == domain.ScreenCursorClosedHand {
			r = 5.5
		}
		outer := r + 1.8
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
