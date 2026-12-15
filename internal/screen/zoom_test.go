package screen

import (
	"math"
	"testing"
	"time"
)

func TestZoomCameraLevels(t *testing.T) {
	camera := zoomCamera{width: 2200, height: 1320}
	for _, step := range []struct {
		zoom float64
		want rect
	}{
		{1, rect{0, 0, 2200, 1320}},
		{1.01, rect{0, 0, 2200, 1320}},
		{2.2, rect{400, 200, 1000, 600}},
		{3, rect{900 - 1100.0/3, 280, 2200.0 / 3, 440}},
		{8, rect{625, 335, 550, 330}},
		{1, rect{0, 0, 2200, 1320}},
	} {
		camera.setZoom(step.zoom, true)
		got, changed := camera.Update(900, 500, 0)
		want := step.want
		if !changed || math.Abs(got.X-want.X)+math.Abs(got.Y-want.Y)+math.Abs(got.Width-want.Width)+math.Abs(got.Height-want.Height) > 1e-8 {
			t.Fatalf("zoom %v: got %+v changed=%v, want %+v", step.zoom, got, changed, want)
		}
		if again, changed := camera.Update(900, 500, time.Second); changed || again != got {
			t.Fatalf("unexpected movement: %+v", again)
		}
	}
}

func TestZoomCameraFollow(t *testing.T) {
	camera := zoomCamera{width: 2000, height: 1200}
	camera.setZoom(2, false)
	start, _ := camera.Update(1000, 600, 0)
	if got, changed := camera.Update(2000, 0, time.Second); changed || got != start {
		t.Fatal("moved with follow disabled", got)
	}
	camera.setZoom(2, true)
	for _, cursor := range [][2]float64{{800, 480}, {1200, 720}, {1201, 600}} {
		if got, changed := camera.Update(cursor[0], cursor[1], time.Second); changed || got != start {
			t.Fatal("jitter", got)
		}
	}
	got, changed := camera.Update(1400, 380, 50*time.Millisecond)
	if !changed || got.X <= start.X || got.X >= 700 || got.Y >= start.Y || got.Y <= 200 {
		t.Fatal("expected partial pan", got)
	}
	got, changed = camera.Update(1400, 380, time.Second)
	if !changed || math.Hypot(got.X-700, got.Y-200) > 0.01 {
		t.Fatal("did not converge to safe edge", got)
	}
}

func TestZoomCameraCorners(t *testing.T) {
	for _, left := range []float64{0, 800} {
		for _, top := range []float64{0, 600} {
			camera := zoomCamera{width: 1200, height: 900}
			camera.setZoom(3, true)
			got, changed := camera.Update(3*left-100, 3*top-100, 0)
			if !changed || got != (rect{left, top, 400, 300}) {
				t.Fatal(got)
			}
			got, changed = camera.Update(1300-3*left, 1000-3*top, time.Second)
			if !changed || math.Hypot(got.X-(800-left), got.Y-(600-top)) > 0.01 {
				t.Fatal(got)
			}
		}
	}
}
