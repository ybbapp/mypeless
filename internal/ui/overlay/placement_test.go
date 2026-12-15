package overlay

import (
	"github.com/egoist/mygo"
	"testing"
)

type windowCalls struct{ sizes, positions, shows, hides int }

func (w *windowCalls) SetSize(int, int)     { w.sizes++ }
func (w *windowCalls) SetPosition(int, int) { w.positions++ }
func (w *windowCalls) ShowInactive()        { w.shows++ }
func (w *windowCalls) Hide()                { w.hides++ }

func TestCapsulePlacementChangesOnly(t *testing.T) {
	var w windowCalls
	p := capsulePlacement{width: 520, height: 84}
	area := mygo.Rectangle{Width: 1200, Height: 900}
	screen := func() (mygo.Rectangle, bool) { return area, true }
	for range 20 {
		p.apply(&w, true, 520, 84, screen)
	}
	if w != (windowCalls{positions: 1, shows: 1}) {
		t.Fatalf("steady window: %+v", w)
	}
	p.apply(&w, true, 520, 200, screen)
	area.X += 50
	p.apply(&w, true, 520, 200, screen)
	for range 2 {
		p.apply(&w, false, 0, 0, screen)
	}
	p.apply(&w, true, 0, 0, screen)
	if w != (windowCalls{sizes: 1, positions: 3, shows: 2, hides: 1}) {
		t.Fatalf("transitions: %+v", w)
	}
}
