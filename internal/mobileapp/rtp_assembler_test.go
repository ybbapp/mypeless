package mobileapp

import (
	"bytes"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
)

func makeRTP(seq uint16, ts uint32, marker bool, payload []byte) *rtp.Packet {
	return &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			SequenceNumber: seq,
			Timestamp:      ts,
			Marker:         marker,
		},
		Payload: payload,
	}
}

func TestRTPAssemblerZeroWaitSingleAndMultiPacket(t *testing.T) {
	// Single-packet H.264 frame pops immediately with NO next frame pushed.
	a := newRTPAssembler(false, rtpDefaultMaxDelay, nil)
	idr := []byte{0x65, 0x88, 0x01, 0x02, 0x03}
	a.Push(makeRTP(1, 3000, true, idr))
	got := a.Pop()
	if got == nil {
		t.Fatal("single-packet frame did not pop immediately without next frame")
	}
	want := append([]byte{0, 0, 0, 1}, idr...)
	if !bytes.Equal(got.Data, want) || got.Timestamp != 3000 || got.PrevDroppedPackets != 0 {
		t.Fatalf("unexpected sample: data=%x ts=%d drop=%d want=%x", got.Data, got.Timestamp, got.PrevDroppedPackets, want)
	}
	if a.Pop() != nil {
		t.Fatal("expected empty queue after single frame pop")
	}

	// Multi-packet H.264 frame (SPS + PPS + IDR FU-A fragments) pops immediately
	// when the Marker=1 packet arrives, still with NO next frame pushed.
	sps := []byte{0x67, 0x42, 0x00, 0x1f}
	pps := []byte{0x68, 0xce, 0x38, 0x80}
	fuStart := []byte{0x7c, 0x85, 0xAA, 0xBB} // FU-A type=28, NRI=3, S=1, NAL type=5
	fuMid := []byte{0x7c, 0x05, 0xCC, 0xDD}   // FU-A mid
	fuEnd := []byte{0x7c, 0x45, 0xEE, 0xFF}   // FU-A E=1

	a.Push(makeRTP(2, 6000, false, sps))
	if a.Pop() != nil {
		t.Fatal("incomplete multi-packet frame popped early after SPS")
	}
	a.Push(makeRTP(3, 6000, false, pps))
	a.Push(makeRTP(4, 6000, false, fuStart))
	a.Push(makeRTP(5, 6000, false, fuMid))
	if a.Pop() != nil {
		t.Fatal("incomplete multi-packet frame popped early before Marker=1")
	}
	a.Push(makeRTP(6, 6000, true, fuEnd))

	got = a.Pop()
	if got == nil {
		t.Fatal("multi-packet frame did not pop immediately on Marker=1 without next frame")
	}
	var wantMulti []byte
	wantMulti = append(wantMulti, 0, 0, 0, 1)
	wantMulti = append(wantMulti, sps...)
	wantMulti = append(wantMulti, 0, 0, 0, 1)
	wantMulti = append(wantMulti, pps...)
	wantMulti = append(wantMulti, 0, 0, 0, 1, 0x65, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF)
	if !bytes.Equal(got.Data, wantMulti) || got.Timestamp != 6000 {
		t.Fatalf("multi-packet Annex-B mismatch:\ngot:  %x\nwant: %x", got.Data, wantMulti)
	}
}

func TestRTPAssemblerOutOfOrderIntraFrame(t *testing.T) {
	a := newRTPAssembler(false, rtpDefaultMaxDelay, nil)
	fuStart := []byte{0x5c, 0x81, 0x11, 0x22} // P-frame FU-A S=1, NRI=2, type=1 -> 0x41
	fuMid := []byte{0x5c, 0x01, 0x33, 0x44}
	fuEnd := []byte{0x5c, 0x41, 0x55, 0x66}

	// Arrive out of order: 12 (end), 10 (start), still missing 11.
	a.Push(makeRTP(12, 9000, true, fuEnd))
	if a.Pop() != nil {
		t.Fatal("must wait for missing start & middle packets")
	}
	a.Push(makeRTP(10, 9000, false, fuStart))
	if a.Pop() != nil {
		t.Fatal("must wait for missing middle packet 11")
	}
	// Fill gap -> pops immediately!
	a.Push(makeRTP(11, 9000, false, fuMid))
	got := a.Pop()
	if got == nil {
		t.Fatal("frame did not pop immediately after filling intra-frame gap")
	}
	want := []byte{0, 0, 0, 1, 0x41, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66}
	if !bytes.Equal(got.Data, want) || got.PrevDroppedPackets != 0 {
		t.Fatalf("unexpected out-of-order output: got=%x drop=%d want=%x", got.Data, got.PrevDroppedPackets, want)
	}
}

func TestRTPAssemblerSeqWrapAround(t *testing.T) {
	a := newRTPAssembler(false, rtpDefaultMaxDelay, nil)
	fuStart := []byte{0x7c, 0x85, 0x01}
	fu1 := []byte{0x7c, 0x05, 0x02}
	fu2 := []byte{0x7c, 0x05, 0x03}
	fu3 := []byte{0x7c, 0x05, 0x04}
	fuEnd := []byte{0x7c, 0x45, 0x05}

	// Push across 65534 -> 65535 -> 0 -> 1 -> 2, slightly out of order.
	a.Push(makeRTP(65534, 3000, false, fuStart))
	a.Push(makeRTP(0, 3000, false, fu2))
	a.Push(makeRTP(2, 3000, true, fuEnd))
	a.Push(makeRTP(65535, 3000, false, fu1))
	if a.Pop() != nil {
		t.Fatal("must wait for seq 1 across wrap-around")
	}
	a.Push(makeRTP(1, 3000, false, fu3))
	got := a.Pop()
	if got == nil {
		t.Fatal("wrap-around frame 65534..2 did not pop immediately")
	}
	want := []byte{0, 0, 0, 1, 0x65, 0x01, 0x02, 0x03, 0x04, 0x05}
	if !bytes.Equal(got.Data, want) {
		t.Fatalf("wrap-around data mismatch: got=%x want=%x", got.Data, want)
	}

	// Duplicate packet behind wrapped head (65535) must be ignored.
	a.Push(makeRTP(65535, 3000, false, fu1))
	if a.Pop() != nil {
		t.Fatal("duplicate wrapped packet must be ignored")
	}

	// Next frame at seq 3 pops cleanly.
	a.Push(makeRTP(3, 6000, true, []byte{0x41, 0x99}))
	got2 := a.Pop()
	if got2 == nil || !bytes.Equal(got2.Data, []byte{0, 0, 0, 1, 0x41, 0x99}) {
		t.Fatalf("post-wrap frame failed: %+v", got2)
	}
}

func TestRTPAssemblerInitialOrphanExpiresAfterMaxDelay(t *testing.T) {
	now := time.Unix(200, 0)
	var drops int
	a := newRTPAssembler(false, 35*time.Millisecond, func(n uint16) {
		drops += int(n)
	})
	a.now = func() time.Time { return now }

	// Join mid-frame on a non-head FU-A end fragment; no start packet arrives.
	a.Push(makeRTP(50, 3000, true, []byte{0x5c, 0x41, 0xEE}))
	if a.Pop() != nil || drops != 0 {
		t.Fatalf("initial orphan should wait up to 35ms for out-of-order start (drops=%d)", drops)
	}
	now = now.Add(40 * time.Millisecond)
	if a.Pop() != nil || drops == 0 {
		t.Fatalf("initial orphan must expire and report drop after 35ms (drops=%d)", drops)
	}
	a.Push(makeRTP(51, 6000, true, []byte{0x65, 0x42}))
	got := a.Pop()
	if got == nil || !bytes.Equal(got.Data, []byte{0, 0, 0, 1, 0x65, 0x42}) || got.PrevDroppedPackets == 0 {
		t.Fatalf("expected clean recovery after initial orphan expiry, got=%+v", got)
	}
}

func TestRTPAssemblerTimeoutDropsIncompleteAndRecoversNextFrame(t *testing.T) {
	now := time.Unix(100, 0)
	var drops int
	a := newRTPAssembler(false, 35*time.Millisecond, func(n uint16) {
		drops += int(n)
	})
	a.now = func() time.Time { return now }

	// Frame 1: seq 10 (FU-A start), seq 11 LOST, seq 12 (FU-A end, M=1, same TS).
	a.Push(makeRTP(10, 3000, false, []byte{0x5c, 0x81, 0xAA}))
	a.Push(makeRTP(12, 3000, true, []byte{0x5c, 0x41, 0xCC}))
	if a.Pop() != nil {
		t.Fatal("incomplete frame must wait before 35ms timeout")
	}

	// At 30ms still waiting.
	now = now.Add(30 * time.Millisecond)
	if a.Pop() != nil || drops != 0 {
		t.Fatalf("must not expire before 35ms (drops=%d)", drops)
	}

	// Push next clean IDR frame at seq 13 (same timestamp jump <35ms).
	a.Push(makeRTP(13, 6000, true, []byte{0x65, 0xDE, 0xAD}))
	if a.Pop() != nil || drops != 0 {
		t.Fatalf("must still wait before 35ms (drops=%d)", drops)
	}

	// Advance past 35ms -> broken frame 10..12 is dropped completely (never
	// feeding tail fragment 12!), drop callback fires, and clean IDR 13 pops.
	now = now.Add(10 * time.Millisecond)
	got := a.Pop()
	if got == nil {
		t.Fatal("expected clean IDR frame 13 to pop after dropping timed-out frame")
	}
	if drops == 0 || got.PrevDroppedPackets == 0 {
		t.Fatalf("expected drop callback & PrevDroppedPackets>0, got drops=%d prev=%d", drops, got.PrevDroppedPackets)
	}
	want := []byte{0, 0, 0, 1, 0x65, 0xDE, 0xAD}
	if !bytes.Equal(got.Data, want) {
		t.Fatalf("recovered frame mismatch (leaked tail fragment?): got=%x want=%x", got.Data, want)
	}
}

func TestRTPAssemblerTimestampTimeoutDropsAndNotifies(t *testing.T) {
	var drops int
	a := newRTPAssembler(false, 35*time.Millisecond, func(n uint16) {
		drops += int(n)
	})
	// Seq 1 clean IDR -> popped immediately.
	a.Push(makeRTP(1, 3000, true, []byte{0x65, 1}))
	if a.Pop() == nil {
		t.Fatal("expected initial IDR")
	}
	// Seq 2 missing, seq 3 P-frame (TS=6000), seq 4 P-frame (TS=20000 -> +155ms > 35ms).
	a.Push(makeRTP(3, 6000, true, []byte{0x41, 2}))
	a.Push(makeRTP(4, 20000, true, []byte{0x41, 3}))

	got3 := a.Pop()
	if got3 == nil || got3.Timestamp != 6000 || got3.PrevDroppedPackets == 0 || drops == 0 {
		t.Fatalf("expected timeout drop + recovery on seq 3, got=%+v drops=%d", got3, drops)
	}
	got4 := a.Pop()
	if got4 == nil || got4.Timestamp != 20000 || got4.PrevDroppedPackets != 0 {
		t.Fatalf("expected seq 4 clean after seq 3, got=%+v", got4)
	}
}

func TestRTPAssemblerDuplicatesPaddingAndMemoryCleanup(t *testing.T) {
	a := newRTPAssembler(false, rtpDefaultMaxDelay, nil)

	// Padding-only packet before frame produces no drop and no output.
	a.Push(makeRTP(1, 3000, false, nil))
	if a.Pop() != nil {
		t.Fatal("padding-only packet must not emit frame")
	}

	// Valid frame followed by duplicate push of same seq.
	pkt := makeRTP(2, 3000, true, []byte{0x65, 0x07})
	a.Push(pkt)
	a.Push(pkt)
	got := a.Pop()
	if got == nil || !bytes.Equal(got.Data, []byte{0, 0, 0, 1, 0x65, 0x07}) || got.PrevDroppedPackets != 0 {
		t.Fatalf("unexpected sample with duplicate+padding: %+v", got)
	}

	// Every slot in ring buffer must be nil after consumption (zero leak).
	for i := range a.slots {
		if a.slots[i].pkt != nil {
			t.Fatalf("slot %d still retains packet reference after Pop()", i)
		}
	}

	// Push incomplete packets and call Flush(): all slots zeroed and state reset.
	a.Push(makeRTP(10, 9000, false, []byte{0x5c, 0x81, 0xAA}))
	a.Push(makeRTP(12, 9000, true, []byte{0x5c, 0x41, 0xCC}))
	a.Flush()
	for i := range a.slots {
		if a.slots[i].pkt != nil {
			t.Fatalf("slot %d still retains packet reference after Flush()", i)
		}
	}
	if a.hasData() || a.Pop() != nil {
		t.Fatal("assembler must be empty after Flush()")
	}

	// After Flush(), starting from any fresh seq works seamlessly.
	a.Push(makeRTP(100, 1000, true, []byte{0x65, 0x42}))
	got = a.Pop()
	if got == nil || !bytes.Equal(got.Data, []byte{0, 0, 0, 1, 0x65, 0x42}) {
		t.Fatalf("post-Flush frame failed: %+v", got)
	}
}

func TestRTPAssemblerRingOverflowEvictsAndClears(t *testing.T) {
	var drops int
	a := newRTPAssembler(false, rtpDefaultMaxDelay, func(n uint16) {
		drops += int(n)
	})

	// Push an incomplete frame at seq 0 (no Marker) then push seq 1024..1026.
	a.Push(makeRTP(0, 3000, false, []byte{0x5c, 0x81, 0x01}))
	a.Push(makeRTP(1024, 6000, true, []byte{0x65, 0x77}))
	if drops == 0 {
		t.Fatal("expected overflow eviction to report drop")
	}
	got := a.Pop()
	if got == nil || !bytes.Equal(got.Data, []byte{0, 0, 0, 1, 0x65, 0x77}) || got.PrevDroppedPackets == 0 {
		t.Fatalf("expected recovery after overflow eviction, got=%+v", got)
	}
	for i := range a.slots {
		if a.slots[i].pkt != nil {
			t.Fatalf("slot %d leaked after overflow recovery", i)
		}
	}
}

func TestRTPAssemblerH264AndH265RealPayloaderParity(t *testing.T) {
	t.Run("H264", func(t *testing.T) {
		payloader := &codecs.H264Payloader{}
		bigIDR := make([]byte, 3000)
		bigIDR[0] = 0x65
		for i := 1; i < len(bigIDR); i++ {
			bigIDR[i] = byte(i)
		}
		nalus := [][]byte{
			{0x67, 0x42, 0xe0, 0x1f}, // SPS
			{0x68, 0xce, 0x3c, 0x80}, // PPS
			bigIDR,                   // fragmented via FU-A
		}
		var annexB []byte
		var pkts []*rtp.Packet
		seq := uint16(500)
		for _, nalu := range nalus {
			annexB = append(annexB, 0, 0, 0, 1)
			annexB = append(annexB, nalu...)
			payloads := payloader.Payload(1200, nalu)
			for _, p := range payloads {
				pkts = append(pkts, makeRTP(seq, 9000, false, p))
				seq++
			}
		}
		pkts[len(pkts)-1].Marker = true

		a := newRTPAssembler(false, rtpDefaultMaxDelay, nil)
		for _, p := range pkts {
			a.Push(p)
		}
		got := a.Pop()
		if got == nil {
			t.Fatal("H264 payloader frame did not pop immediately")
		}
		if !bytes.Equal(got.Data, annexB) {
			t.Fatalf("H264 Annex-B mismatch: got len=%d want len=%d", len(got.Data), len(annexB))
		}
	})

	t.Run("H265", func(t *testing.T) {
		payloader := &codecs.H265Payloader{SkipAggregation: true}
		bigIDR := make([]byte, 3000)
		bigIDR[0] = 0x26 // IDR_W_RADL (type 19 -> 19<<1 = 0x26)
		bigIDR[1] = 0x01
		for i := 2; i < len(bigIDR); i++ {
			bigIDR[i] = byte(i)
		}
		nalus := [][]byte{
			{0x40, 0x01, 0x0c, 0x01}, // VPS
			{0x42, 0x01, 0x01, 0x01}, // SPS
			{0x44, 0x01, 0xc1, 0x72}, // PPS
			bigIDR,                   // fragmented via H265 FU
		}
		var annexB []byte
		var pkts []*rtp.Packet
		seq := uint16(65533) // also exercises wrap-around with H.265
		for _, nalu := range nalus {
			annexB = append(annexB, 0, 0, 0, 1)
			annexB = append(annexB, nalu...)
			payloads := payloader.Payload(1200, nalu)
			for _, p := range payloads {
				pkts = append(pkts, makeRTP(seq, 18000, false, p))
				seq++
			}
		}
		pkts[len(pkts)-1].Marker = true

		a := newRTPAssembler(true, rtpDefaultMaxDelay, nil)
		for _, p := range pkts {
			a.Push(p)
		}
		got := a.Pop()
		if got == nil {
			t.Fatal("H265 payloader frame did not pop immediately")
		}
		if !bytes.Equal(got.Data, annexB) {
			t.Fatalf("H265 Annex-B mismatch: got len=%d want len=%d", len(got.Data), len(annexB))
		}
	})

	t.Run("H265DefaultAggregationAPAndFU", func(t *testing.T) {
		payloader := &codecs.H265Payloader{} // SkipAggregation: false (default production mode)
		bigIDR := make([]byte, 3000)
		bigIDR[0] = 0x26 // IDR_W_RADL
		bigIDR[1] = 0x01
		for i := 2; i < len(bigIDR); i++ {
			bigIDR[i] = byte(i * 3)
		}
		nalus := [][]byte{
			{0x40, 0x01, 0x0c, 0x01, 0xff, 0xff}, // VPS
			{0x42, 0x01, 0x01, 0x01, 0x60, 0x00}, // SPS
			{0x44, 0x01, 0xc1, 0x72, 0xb4, 0x62}, // PPS
			bigIDR,                               // fragmented via H265 FU
		}
		var annexB []byte
		var pkts []*rtp.Packet
		seq := uint16(1000)
		for _, nalu := range nalus {
			annexB = append(annexB, 0, 0, 0, 1)
			annexB = append(annexB, nalu...)
			for _, p := range payloader.Payload(1200, nalu) {
				pkts = append(pkts, makeRTP(seq, 27000, false, p))
				seq++
			}
		}
		// Flush any buffered aggregation packet (AP containing VPS+SPS+PPS).
		if tail := payloader.Payload(1200, nil); len(tail) > 0 {
			for _, p := range tail {
				pkts = append(pkts, makeRTP(seq, 27000, false, p))
				seq++
			}
		}
		pkts[len(pkts)-1].Marker = true

		a := newRTPAssembler(true, rtpDefaultMaxDelay, nil)
		for _, p := range pkts {
			a.Push(p)
		}
		got := a.Pop()
		if got == nil {
			t.Fatal("H265 default aggregation AP+FU frame did not pop immediately")
		}
		if !bytes.Equal(got.Data, annexB) {
			t.Fatalf("H265 AP+FU Annex-B mismatch: got len=%d want len=%d", len(got.Data), len(annexB))
		}
	})
}

func TestRTPAssembler24fpsDoesNotFalseTimeout(t *testing.T) {
	now := time.Unix(300, 0)
	var drops int
	a := newRTPAssembler(true, rtpDefaultMaxDelay, func(n uint16) {
		drops += int(n)
	})
	a.now = func() time.Time { return now }

	if a.maxLateTicks < 8100 {
		t.Fatalf("maxLateTicks = %d, want >= 8100 (90ms to cover 2 frames at 24fps)", a.maxLateTicks)
	}

	// Emit an initial keyframe so hasPopped=true.
	a.Push(makeRTP(1, 0, true, []byte{0x26, 0x01, 0xAA}))
	if a.Pop() == nil {
		t.Fatal("expected initial keyframe")
	}

	// 24fps frame spacing is 41.67ms = 3750 ticks (previously > 3150 maxLateTicks).
	// Frame 2 (TS=3750) arrives with slight intra-frame reordering while frame 3
	// (TS=7500) starts arriving early; wall clock is only +10ms (< 35ms).
	fuStart := []byte{0x62, 0x01, 0x81, 0x11, 0x22} // H265 FU (type 49), S=1, nalType=1 (TRAIL_R)
	fuEnd := []byte{0x62, 0x01, 0x41, 0x33, 0x44}   // H265 FU, E=1

	a.Push(makeRTP(2, 3750, false, fuStart))
	now = now.Add(5 * time.Millisecond)
	// Next frame (TS=7500, +3750 ticks) arrives BEFORE fuEnd (seq 3).
	a.Push(makeRTP(4, 7500, true, []byte{0x02, 0x01, 0x55}))
	if a.Pop() != nil || drops != 0 {
		t.Fatalf("24fps single-frame TS gap (3750 ticks) must not false-timeout (drops=%d)", drops)
	}

	// Now seq 3 arrives inside the wall-clock window: both frame 2 and frame 3 assemble cleanly!
	now = now.Add(5 * time.Millisecond)
	a.Push(makeRTP(3, 3750, true, fuEnd))
	got2 := a.Pop()
	if got2 == nil || got2.Timestamp != 3750 || drops != 0 {
		t.Fatalf("expected clean frame 2 after mild reordering at 24fps, got=%+v drops=%d", got2, drops)
	}
	got3 := a.Pop()
	if got3 == nil || got3.Timestamp != 7500 || got3.PrevDroppedPackets != 0 {
		t.Fatalf("expected clean frame 3 at 24fps, got=%+v", got3)
	}
}
