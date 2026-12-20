package overlay

import (
	"github.com/egoist/mygo"
	"github.com/ybbapp/mypeless/internal/domain"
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

func TestCapsuleWindowYieldsWhenBufferVisible(t *testing.T) {
	cases := []struct {
		name string
		snap domain.AppSnapshot
		want bool
	}{
		{
			name: "idle visible when not hidden",
			snap: domain.AppSnapshot{
				Capsule:  domain.CapsuleState{Phase: domain.CapsuleIdle},
				Settings: domain.Settings{HideCapsuleWhenIdle: false},
			},
			want: true,
		},
		{
			name: "idle hidden when buffer visible",
			snap: domain.AppSnapshot{
				Capsule:  domain.CapsuleState{Phase: domain.CapsuleIdle},
				Settings: domain.Settings{HideCapsuleWhenIdle: false},
				Buffer:   domain.BufferSnapshot{Visible: true, Phase: domain.BufferEditing},
			},
			want: false,
		},
		{
			name: "listening hidden when buffer visible",
			snap: domain.AppSnapshot{
				Capsule: domain.CapsuleState{Phase: domain.CapsuleListening},
				Buffer:  domain.BufferSnapshot{Visible: true, Phase: domain.BufferRecording},
			},
			want: false,
		},
		{
			name: "manual copy hidden when buffer visible",
			snap: domain.AppSnapshot{
				Capsule: domain.CapsuleState{
					Phase:           domain.CapsuleIdle,
					NeedsManualCopy: true,
					ResultText:      "draft",
				},
				Settings: domain.Settings{HideCapsuleWhenIdle: true},
				Buffer:   domain.BufferSnapshot{Visible: true, Phase: domain.BufferEditing},
			},
			want: false,
		},
		{
			name: "listening visible when buffer hidden",
			snap: domain.AppSnapshot{
				Capsule: domain.CapsuleState{Phase: domain.CapsuleListening},
				Buffer:  domain.BufferSnapshot{Visible: false, Phase: domain.BufferClosed},
			},
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldShowCapsuleWindow(tc.snap); got != tc.want {
				t.Fatalf("shouldShowCapsuleWindow() = %v, want %v", got, tc.want)
			}
		})
	}
}
