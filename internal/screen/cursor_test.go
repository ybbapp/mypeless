package screen

import (
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/domain"
)

func TestPreserveStreamStatusRetainsCursorSep(t *testing.T) {
	displays := []domain.ScreenDisplay{{ID: 1, Name: "内屏", Main: true, Enabled: true, Active: true}}
	prev := domain.ScreenStreamStatus{
		Active:       true,
		Codec:        domain.ScreenCodecHEVC,
		Width:        1600,
		Height:       900,
		FPS:          45,
		Tier:         2,
		Zoom:         2.2,
		FollowCursor: true,
		CursorSep:    true,
		Displays:     displays,
	}
	policy := newAdaptive()
	next := preserveStreamStatus(policy.status(domain.ScreenCodecHEVC, 1920, 1080), prev, true)
	if !next.CursorSep {
		t.Fatal("expected preserveStreamStatus to keep CursorSep=true across tier switch")
	}
	if next.Zoom != 2.2 || !next.FollowCursor {
		t.Fatalf("expected zoom/follow preserved, got zoom=%v follow=%v", next.Zoom, next.FollowCursor)
	}
	if len(next.Displays) != 1 || next.Displays[0].ID != 1 {
		t.Fatalf("expected displays preserved, got %+v", next.Displays)
	}

	off := preserveStreamStatus(policy.status(domain.ScreenCodecHEVC, 1920, 1080), prev, false)
	if off.CursorSep {
		t.Fatal("expected preserveStreamStatus to respect authoritative cursorSep=false")
	}
}

func TestCursorEmitterEmitsInitialStaticFrame(t *testing.T) {
	var emitter cursorEmitter
	t0 := time.Unix(1000, 0)
	first := domain.ScreenCursorState{DisplayID: 1, X: 0.4, Y: 0.6, Visible: true, Shape: domain.ScreenCursorArrow}
	if !emitter.shouldEmit(first, t0) {
		t.Fatal("expected first static cursor frame to emit immediately")
	}
	if emitter.shouldEmit(first, t0.Add(100*time.Millisecond)) {
		t.Fatal("expected unchanged idle cursor frame to be deduplicated")
	}
}
