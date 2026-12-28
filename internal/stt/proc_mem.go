package stt

import (
	"sync"
	"time"
)

const processMemCacheTTL = 2 * time.Second

type processMemSample struct {
	pid      int
	memMB    int
	peakMB   int
	sampled  time.Time
}

// processMemSampler caches PID physical memory footprint samples for
// processMemCacheTTL and tracks the session peak per PID. Safe for concurrent use.
type processMemSampler struct {
	mu      sync.Mutex
	ttl     time.Duration
	nowFn   func() time.Time
	readFn  func(pid int) (memMB, peakMB int)
	entries map[int]processMemSample
}

func newProcessMemSampler(readFn func(pid int) (memMB, peakMB int), ttl time.Duration) *processMemSampler {
	if ttl <= 0 {
		ttl = processMemCacheTTL
	}
	return &processMemSampler{
		ttl:     ttl,
		nowFn:   time.Now,
		readFn:  readFn,
		entries: make(map[int]processMemSample),
	}
}

// Sample returns the cached or freshly sampled (memMB, peakMB) for pid.
// Returns (0, 0) for non-positive PIDs or when reading is unsupported/fails.
func (s *processMemSampler) Sample(pid int) (memMB, peakMB int) {
	if s == nil || pid <= 0 || s.readFn == nil {
		return 0, 0
	}
	now := s.nowFn()
	s.mu.Lock()
	if cur, ok := s.entries[pid]; ok && now.Sub(cur.sampled) < s.ttl {
		s.mu.Unlock()
		return cur.memMB, cur.peakMB
	}
	prevPeak := s.entries[pid].peakMB
	s.mu.Unlock()

	measured, measuredPeak := s.readFn(pid)
	if measured < 0 {
		measured = 0
	}
	if measuredPeak < 0 {
		measuredPeak = 0
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, ok := s.entries[pid]; ok && cur.peakMB > prevPeak {
		prevPeak = cur.peakMB
	}
	peak := prevPeak
	if measured > peak {
		peak = measured
	}
	if measuredPeak > peak {
		peak = measuredPeak
	}
	if measured == 0 && peak == 0 {
		delete(s.entries, pid)
		return 0, 0
	}
	s.entries[pid] = processMemSample{
		pid:     pid,
		memMB:   measured,
		peakMB:  peak,
		sampled: now,
	}
	return measured, peak
}

// Reset drops cached state for pid (e.g. when a managed child restarts).
func (s *processMemSampler) Reset(pid int) {
	if s == nil || pid <= 0 {
		return
	}
	s.mu.Lock()
	delete(s.entries, pid)
	s.mu.Unlock()
}

var defaultProcMemSampler = newProcessMemSampler(readProcessMemoryMB, processMemCacheTTL)

// SampleProcessMemoryMB returns the cached (2s TTL) physical memory footprint
// and peak MB for pid on supported platforms (including Metal/unified memory on
// macOS via proc_pid_rusage(RUSAGE_INFO_V4)), or (0, 0) elsewhere.
func SampleProcessMemoryMB(pid int) (memMB, peakMB int) {
	return defaultProcMemSampler.Sample(pid)
}

func computeRTF(latency time.Duration, audio time.Duration) float32 {
	if latency <= 0 || audio <= 0 {
		return 0
	}
	return float32(latency.Seconds() / audio.Seconds())
}
