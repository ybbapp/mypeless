package stt

import (
	"math"
	"os"
	"runtime"
	"testing"
	"time"
)

func TestProcessMemSamplerCachePeakAndReset(t *testing.T) {
	now := time.Unix(1000, 0)
	reads := 0
	values := []struct{ mem, peak int }{
		{1200, 1350},
		{1580, 1600},
		{1420, 1500},
	}
	s := newProcessMemSampler(func(pid int) (int, int) {
		if pid != 4242 {
			t.Fatalf("unexpected pid %d", pid)
		}
		v := values[reads%len(values)]
		reads++
		return v.mem, v.peak
	}, 2*time.Second)
	s.nowFn = func() time.Time { return now }

	// First read hits readFn and uses kernel-reported peak.
	mem, peak := s.Sample(4242)
	if mem != 1200 || peak != 1350 || reads != 1 {
		t.Fatalf("sample 1: mem=%d peak=%d reads=%d", mem, peak, reads)
	}

	// Within 2s TTL: cached, no extra readFn call.
	now = now.Add(1500 * time.Millisecond)
	mem, peak = s.Sample(4242)
	if mem != 1200 || peak != 1350 || reads != 1 {
		t.Fatalf("cached sample: mem=%d peak=%d reads=%d", mem, peak, reads)
	}

	// Past TTL: re-samples and updates peak.
	now = now.Add(600 * time.Millisecond)
	mem, peak = s.Sample(4242)
	if mem != 1580 || peak != 1600 || reads != 2 {
		t.Fatalf("sample 2: mem=%d peak=%d reads=%d", mem, peak, reads)
	}

	// Lower footprint preserves higher peak.
	now = now.Add(3 * time.Second)
	mem, peak = s.Sample(4242)
	if mem != 1420 || peak != 1600 || reads != 3 {
		t.Fatalf("sample 3: mem=%d peak=%d reads=%d", mem, peak, reads)
	}

	// Reset clears cache and peak.
	s.Reset(4242)
	mem, peak = s.Sample(4242)
	if mem != 1200 || peak != 1350 || reads != 4 {
		t.Fatalf("after reset: mem=%d peak=%d reads=%d", mem, peak, reads)
	}
}

func TestProcessMemSamplerSafeFallback(t *testing.T) {
	called := false
	s := newProcessMemSampler(func(int) (int, int) {
		called = true
		return -5, -10
	}, 2*time.Second)

	if mem, peak := s.Sample(0); mem != 0 || peak != 0 || called {
		t.Fatalf("pid=0: mem=%d peak=%d called=%v", mem, peak, called)
	}
	if mem, peak := s.Sample(-1); mem != 0 || peak != 0 || called {
		t.Fatalf("pid=-1: mem=%d peak=%d called=%v", mem, peak, called)
	}
	if mem, peak := s.Sample(999); mem != 0 || peak != 0 {
		t.Fatalf("negative reader: mem=%d peak=%d", mem, peak)
	}
}

func TestSampleProcessMemoryMBSmoke(t *testing.T) {
	if runtime.GOOS != "darwin" {
		if mem, peak := SampleProcessMemoryMB(os.Getpid()); mem != 0 || peak != 0 {
			t.Fatalf("non-darwin expected (0,0), got (%d,%d)", mem, peak)
		}
		return
	}
	mem, peak := SampleProcessMemoryMB(os.Getpid())
	if mem <= 0 || peak < mem {
		t.Fatalf("darwin self phys_footprint expected >0 with peak>=mem, got mem=%d peak=%d", mem, peak)
	}
	// Sanity upper bound to catch struct offset/endianness bugs.
	if mem > 16*1024 || peak > 32*1024 {
		t.Fatalf("darwin self phys_footprint out of sane bounds: mem=%d peak=%d MB", mem, peak)
	}
}

func TestSampleProcessMemoryMBInvalidPID(t *testing.T) {
	for _, pid := range []int{0, -1, math.MaxInt32} {
		if mem, peak := SampleProcessMemoryMB(pid); mem != 0 || peak != 0 {
			t.Fatalf("invalid pid=%d expected (0,0), got (%d,%d)", pid, mem, peak)
		}
	}
}

func TestComputeRTF(t *testing.T) {
	if got := computeRTF(0, time.Second); got != 0 {
		t.Fatalf("zero latency RTF=%v", got)
	}
	if got := computeRTF(time.Second, 0); got != 0 {
		t.Fatalf("zero audio RTF=%v", got)
	}
	got := computeRTF(320*time.Millisecond, 2*time.Second)
	if got < 0.159 || got > 0.161 {
		t.Fatalf("RTF=%v, want ~0.16", got)
	}
}
