package screen

import "math"

type Point struct{ X, Y float64 }
type Rect struct{ X, Y, Width, Height float64 }

func Bounds(points []Point, padding float64) Rect {
	if len(points) == 0 {
		return Rect{}
	}
	minX, maxX, minY, maxY := points[0].X, points[0].X, points[0].Y, points[0].Y
	for _, p := range points[1:] {
		minX = math.Min(minX, p.X)
		maxX = math.Max(maxX, p.X)
		minY = math.Min(minY, p.Y)
		maxY = math.Max(maxY, p.Y)
	}
	return Rect{minX - padding, minY - padding, maxX - minX + 2*padding, maxY - minY + 2*padding}
}
func NormalizeRect(r, screen Rect) Rect {
	if screen.Width <= 0 || screen.Height <= 0 {
		return Rect{}
	}
	return Rect{(r.X - screen.X) / screen.Width, (r.Y - screen.Y) / screen.Height, r.Width / screen.Width, r.Height / screen.Height}
}
func ClampRect(r, b Rect) Rect {
	if r.Width < 0 {
		r.X += r.Width
		r.Width = -r.Width
	}
	if r.Height < 0 {
		r.Y += r.Height
		r.Height = -r.Height
	}
	if r.X < b.X {
		r.Width -= b.X - r.X
		r.X = b.X
	}
	if r.Y < b.Y {
		r.Height -= b.Y - r.Y
		r.Y = b.Y
	}
	if r.X+r.Width > b.X+b.Width {
		r.Width = b.X + b.Width - r.X
	}
	if r.Y+r.Height > b.Y+b.Height {
		r.Height = b.Y + b.Height - r.Y
	}
	if r.Width < 0 {
		r.Width = 0
	}
	if r.Height < 0 {
		r.Height = 0
	}
	return r
}
