package screen

import (
	"encoding/json"
	"strings"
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

func TestCursorShapeDebounceAndImmediateDiscreteTransitions(t *testing.T) {
	var emitter cursorEmitter
	t0 := time.Unix(2000, 0)
	base := domain.ScreenCursorState{DisplayID: 1, X: 0.5, Y: 0.5, Visible: true, Shape: domain.ScreenCursorArrow}
	if !emitter.shouldEmit(base, t0) {
		t.Fatal("expected initial emit")
	}

	// Single-frame transient glitch to ibeam then back to arrow must not emit.
	glitch := base
	glitch.Shape = domain.ScreenCursorIBeam
	if emitter.shouldEmit(glitch, t0.Add(8*time.Millisecond)) {
		t.Fatal("single transient shape sample must be debounced")
	}
	if emitter.last.Shape != domain.ScreenCursorArrow {
		t.Fatalf("last.Shape mutated during debounce: got %s", emitter.last.Shape)
	}
	if emitter.shouldEmit(base, t0.Add(16*time.Millisecond)) {
		t.Fatal("reverting back to arrow should cancel pending shape and stay quiet")
	}

	// Stable transition to ibeam held for >=2 samples and >=25ms commits immediately.
	if emitter.shouldEmit(glitch, t0.Add(20*time.Millisecond)) {
		t.Fatal("first sample of ibeam must wait for debounce")
	}
	if emitter.shouldEmit(glitch, t0.Add(36*time.Millisecond)) {
		t.Fatal("ibeam held for only 16ms must wait for 25ms debounce")
	}
	if !emitter.shouldEmit(glitch, t0.Add(46*time.Millisecond)) {
		t.Fatal("ibeam held for >=2 samples and >=25ms must emit")
	}
	if emitter.last.Shape != domain.ScreenCursorIBeam {
		t.Fatalf("expected committed shape ibeam, got %s", emitter.last.Shape)
	}

	// Visible and DisplayID changes still emit immediately at 0ms (bypassing interval).
	hidden := glitch
	hidden.Visible = false
	if !emitter.shouldEmit(hidden, t0.Add(47*time.Millisecond)) {
		t.Fatal("visibility change must emit immediately without debounce")
	}
	otherDisp := hidden
	otherDisp.DisplayID = 2
	if !emitter.shouldEmit(otherDisp, t0.Add(48*time.Millisecond)) {
		t.Fatal("display change must emit immediately without debounce")
	}
}

func TestCloneCursorLensIsolation(t *testing.T) {
	if cloneCursorLens(nil) != nil {
		t.Fatal("expected nil clone for nil lens")
	}
	orig := &domain.ScreenCursorLens{SrcX: 0.1, SrcY: 0.2, SrcW: 0.3, SrcH: 0.4, DstX: 0.5, DstY: 0.6, DstW: 0.2, DstH: 0.2}
	cp := cloneCursorLens(orig)
	orig.SrcX = 0.9
	if cp.SrcX != 0.1 {
		t.Fatalf("clone mutated with original: got SrcX=%v", cp.SrcX)
	}
}

func TestScreenDisplayLogicalDimensionsJSONCompat(t *testing.T) {
	hiDPI := domain.ScreenDisplay{
		ID:            1,
		Name:          "内屏",
		Main:          true,
		Builtin:       true,
		Enabled:       true,
		Active:        true,
		Width:         3840,
		Height:        2160,
		LogicalWidth:  1920,
		LogicalHeight: 1080,
	}
	data, err := json.Marshal(hiDPI)
	if err != nil {
		t.Fatalf("marshal hiDPI display: %v", err)
	}
	var decoded domain.ScreenDisplay
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal hiDPI display: %v", err)
	}
	if decoded.LogicalWidth != 1920 || decoded.LogicalHeight != 1080 || decoded.Width != 3840 || decoded.Height != 2160 {
		t.Fatalf("unexpected round-trip display: %+v", decoded)
	}

	legacy := domain.ScreenDisplay{ID: 2, Name: "屏1", Enabled: true, Width: 2560, Height: 1440}
	legacyBytes, err := json.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal legacy display: %v", err)
	}
	if strings.Contains(string(legacyBytes), "logicalWidth") || strings.Contains(string(legacyBytes), "logicalHeight") {
		t.Fatalf("zero logical dimensions must be omitted for backward compat: %s", string(legacyBytes))
	}
	var legacyDecoded domain.ScreenDisplay
	if err := json.Unmarshal(legacyBytes, &legacyDecoded); err != nil {
		t.Fatalf("unmarshal legacy display: %v", err)
	}
	if legacyDecoded.LogicalWidth != 0 || legacyDecoded.LogicalHeight != 0 {
		t.Fatalf("expected zero logical dimensions for legacy host, got %+v", legacyDecoded)
	}
}
