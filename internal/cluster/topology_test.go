package cluster

import (
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

var mac = domain.ClusterHost{ID: "mac", Width: 1728, Height: 1117, Online: true}
var windows = domain.ClusterHost{ID: "pc", Width: 2560, Height: 1440, Online: true}

func TestSharedEdges(t *testing.T) {
	for _, test := range []struct {
		side       domain.ClusterEdge
		next, want point
	}{
		{LeftOf, point{-30, 700}, point{2556, 141.5}},
		{RightOf, point{1760, 700}, point{4, 141.5}},
		{Above, point{1200, -30}, point{336, 1436}},
		{Below, point{1200, 1150}, point{336, 4}},
	} {
		t.Run(string(test.side), func(t *testing.T) {
			other := Layout{Side: test.side, OffsetRatio: 0.5}.Place(mac, windows)
			state := domain.ClusterStateSnapshot{Hosts: []domain.ClusterHost{mac, other}}
			var push pressure
			hit := push.advance(state, mac, test.next, 0, time.Now())
			if hit.edge != test.side || hit.landing != test.want || hit.id != "pc" {
				t.Fatal(hit)
			}
		})
	}
}

func TestResistance(t *testing.T) {
	other := Layout{Side: RightOf, OffsetRatio: 0.5}.Place(mac, windows)
	state := domain.ClusterStateSnapshot{Hosts: []domain.ClusterHost{other}}
	now := time.Now()
	var push pressure
	try := func(horizontal, vertical float64, want bool) {
		t.Helper()
		hit := push.advance(state, mac, point{horizontal, vertical}, 0, now)
		if (hit.id != "") != want {
			t.Fatalf("%+v: %+v", push, hit)
		}
	}
	try(1800, 200, false)
	try(1740, 700, false)
	try(1720, 700, false)
	try(1740, 700, false)
	try(1740, 700, true)
	push = pressure{last: now}
	now = now.Add(119 * time.Millisecond)
	try(1800, 700, false)
	now = now.Add(time.Millisecond)
	try(1800, 700, true)
	state.Hosts[0].Online = false
	try(1800, 700, false)
	state.Hosts[0].Online = true
	state.Hosts[0].X++
	try(1800, 700, false)
	try(-100, 700, false)
}

func TestBounds(t *testing.T) {
	box := bounds([]domain.DisplayRect{{X: -800, Y: -300, Width: 800, Height: 600}, {Width: 1728, Height: 1117}})
	if box.X != -800 || box.Y != -300 || box.Width != 2528 || box.Height != 1417 {
		t.Fatal(box)
	}
}
