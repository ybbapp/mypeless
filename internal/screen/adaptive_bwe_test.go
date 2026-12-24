package screen

import (
	"testing"
	"time"
)

func TestAdaptiveBWEQuietDesktopIsFrozen(t *testing.T) {
	p := newAdaptive()
	now := time.Now()
	p.applyBWE(now, 20_000_000, 30)
	if p.applyBWE(now.Add(50*time.Millisecond), 100_000, 0) {
		t.Fatal("quiet desktop changed BWE")
	}
}

func TestAdaptiveBWEConvergesDownAndUp(t *testing.T) {
	p := newAdaptive()
	now := time.Now()
	p.applyBWE(now, 20_000_000, 30)
	if !p.applyBWE(now.Add(50*time.Millisecond), 8_000_000, 30) || p.bitrateScale >= 1 {
		t.Fatal("expected congestion reduction")
	}
	if !p.applyBWE(now.Add(100*time.Millisecond), 20_000_000, 30) || p.bitrateScale <= 0.55 {
		t.Fatal("expected recovery")
	}
}
