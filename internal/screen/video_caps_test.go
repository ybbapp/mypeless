package screen

import (
	"github.com/ybbapp/mypeless/internal/domain"
	"testing"
)

func TestRefreshGate(t *testing.T) {
	p := newAdaptive()
	if p.allowedFPS() != 60 {
		t.Fatal("default must be 60Hz")
	}
	p.setClientVideoCaps(false, 120)
	if p.allowedFPS() != 60 {
		t.Fatal("copy path must stay at 60Hz")
	}
	p.setClientVideoCaps(true, 90)
	if p.allowedFPS() != 90 {
		t.Fatal("90Hz client should unlock 90Hz")
	}
	p.setClientVideoCaps(true, 120)
	if p.allowedFPS() != 120 {
		t.Fatal("120Hz client should unlock 120Hz")
	}
}

func TestHEVCFallbackChain(t *testing.T) {
	c := domain.ScreenClientStats{HEVCMain444: true, HEVCMain10: true}
	if got := chooseProfile(c, true, true); got != HEVCMain444 {
		t.Fatal(got)
	}
	if got := nextProfile(HEVCMain444); got != HEVCMain10 {
		t.Fatal(got)
	}
	if got := nextProfile(HEVCMain10); got != HEVCMain8 {
		t.Fatal(got)
	}
	if got := nextProfile(HEVCMain8); got != H264Fallback {
		t.Fatal(got)
	}
}
