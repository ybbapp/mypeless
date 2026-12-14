package cluster

import (
	"math"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	LeftOf   = domain.EdgeLeft
	RightOf  = domain.EdgeRight
	Above    = domain.EdgeTop
	Below    = domain.EdgeBottom
	cooldown = 120 * time.Millisecond
)

type Layout struct {
	Side        domain.ClusterEdge
	OffsetRatio float64
}

func (layout Layout) Place(anchor, host domain.ClusterHost) domain.ClusterHost {
	host.X, host.Y = anchor.X, anchor.Y
	switch layout.Side {
	case LeftOf, RightOf:
		host.Y += anchor.Height * layout.OffsetRatio
		host.X += anchor.Width
		if layout.Side == LeftOf {
			host.X = anchor.X - host.Width
		}
	case Above, Below:
		host.X += anchor.Width * layout.OffsetRatio
		host.Y += anchor.Height
		if layout.Side == Above {
			host.Y = anchor.Y - host.Height
		}
	}
	return host
}

func bounds(rects []domain.DisplayRect) (box domain.DisplayRect) {
	for _, rect := range rects {
		if rect.Width <= 0 || rect.Height <= 0 {
			continue
		}
		if box.Width == 0 {
			box = rect
			continue
		}
		right, bottom := max(box.X+box.Width, rect.X+rect.Width), max(box.Y+box.Height, rect.Y+rect.Height)
		box.X, box.Y = min(box.X, rect.X), min(box.Y, rect.Y)
		box.Width, box.Height = right-box.X, bottom-box.Y
	}
	return box
}

type point struct{ x, y float64 }

func (pos point) clamp(host domain.ClusterHost) point {
	return point{max(0, min(host.Width-1, pos.x)), max(0, min(host.Height-1, pos.y))}
}

type crossing struct {
	id      string
	edge    domain.ClusterEdge
	landing point
}

type pressure struct {
	id     string
	edge   domain.ClusterEdge
	pixels float64
	last   time.Time
}

func (push *pressure) advance(state domain.ClusterStateSnapshot, source domain.ClusterHost, next point, threshold float64, now time.Time) crossing {
	if threshold <= 0 {
		threshold = 24
	}
	if !push.last.IsZero() && now.Sub(push.last) < cooldown {
		return crossing{}
	}
	pos := next.clamp(source)
	var hit crossing
	var force float64
	for _, target := range state.Hosts {
		if !target.Online || target.ID == source.ID || target.Width <= 0 || target.Height <= 0 {
			continue
		}
		check := func(edge domain.ClusterEdge, overflow, gap, along, start, end, origin, inset float64, vertical bool) {
			if overflow <= force || math.Abs(gap) > 0.001 || along < start || along >= end {
				return
			}
			mapped := along - origin
			landing := point{inset, mapped}
			if !vertical {
				landing = point{mapped, inset}
			}
			hit = crossing{target.ID, edge, landing.clamp(target)}
			force = overflow
		}
		top, bottom := max(source.Y, target.Y), min(source.Y+source.Height, target.Y+target.Height)
		left, right := max(source.X, target.X), min(source.X+source.Width, target.X+target.Width)
		check(LeftOf, -next.x, source.X-target.X-target.Width, source.Y+pos.y, top, bottom, target.Y, target.Width-4, true)
		check(RightOf, next.x-source.Width+1, target.X-source.X-source.Width, source.Y+pos.y, top, bottom, target.Y, 4, true)
		check(Above, -next.y, source.Y-target.Y-target.Height, source.X+pos.x, left, right, target.X, target.Height-4, false)
		check(Below, next.y-source.Height+1, target.Y-source.Y-source.Height, source.X+pos.x, left, right, target.X, 4, false)
	}
	if hit.id != push.id || hit.edge != push.edge {
		push.pixels = 0
	}
	push.id, push.edge = hit.id, hit.edge
	push.pixels += force
	if push.pixels >= threshold {
		return hit
	}
	return crossing{}
}
