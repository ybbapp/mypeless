package mobileapp

import (
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
)

const (
	rtpAssemblerWindow = 1024
	rtpAssemblerMask   = rtpAssemblerWindow - 1
	rtpDefaultMaxDelay = 35 * time.Millisecond
	rtpMinMaxLateDelay = 90 * time.Millisecond // covers 2 frames at 24fps (83.3ms = 7500 ticks)
	rtpVideoClockRate  = 90000
)

type assembledSample struct {
	Data               []byte
	Timestamp          uint32
	PrevDroppedPackets uint16
}

type rtpSlot struct {
	pkt       *rtp.Packet
	arrivedAt time.Time
}

// rtpAssembler is a marker-driven, zero-wait RTP video frame assembler.
//
// Unlike Pion's SampleBuilder (which waits for the first packet of the next
// frame to compute sample.Duration, adding +1 frame of latency and stalling
// the last frame of a static screen), rtpAssembler emits a complete Annex-B
// access unit the instant all sequence numbers from IsPartitionHead through
// Marker=1 are present.
//
// It is not safe for concurrent use; only the RTP track reader should call it.
type rtpAssembler struct {
	slots           [rtpAssemblerWindow]rtpSlot
	newDepacketizer func() rtp.Depacketizer
	depacketizer    rtp.Depacketizer
	clockRate       uint32
	maxTimeDelay    time.Duration
	maxLateTicks    uint32
	now             func() time.Time
	onDrop          func(uint16)

	initialized bool
	hasPopped   bool
	head        uint16
	tail        uint16
	gapSince    time.Time
	dropped     uint16
}

func newRTPAssembler(hevc bool, maxDelay time.Duration, onDrop func(uint16)) *rtpAssembler {
	factory := func() rtp.Depacketizer { return &codecs.H264Packet{} }
	if hevc {
		factory = func() rtp.Depacketizer { return &codecs.H265Depacketizer{} }
	}
	return newRTPAssemblerWithFactory(factory, rtpVideoClockRate, maxDelay, onDrop)
}

func newRTPAssemblerWithFactory(
	factory func() rtp.Depacketizer,
	clockRate uint32,
	maxDelay time.Duration,
	onDrop func(uint16),
) *rtpAssembler {
	if maxDelay < 0 {
		maxDelay = 0
	}
	var maxLateTicks uint32
	if clockRate > 0 && maxDelay > 0 {
		lateDelay := max(maxDelay, rtpMinMaxLateDelay)
		maxLateTicks = uint32(int64(clockRate) * lateDelay.Milliseconds() / 1000)
	}
	return &rtpAssembler{
		newDepacketizer: factory,
		depacketizer:    factory(),
		clockRate:       clockRate,
		maxTimeDelay:    maxDelay,
		maxLateTicks:    maxLateTicks,
		now:             time.Now,
		onDrop:          onDrop,
	}
}

func (a *rtpAssembler) hasData() bool {
	return a.initialized && a.head != a.tail
}

func (a *rtpAssembler) currentTime() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

func seqDiff(x, y uint16) int32 {
	return int32(int16(x - y))
}

func tsForward(newer, older uint32) int32 {
	return int32(newer - older)
}

func (a *rtpAssembler) clearSlot(seq uint16) {
	a.slots[seq&rtpAssemblerMask] = rtpSlot{}
}

func (a *rtpAssembler) recordDrop(count uint16) {
	if count == 0 {
		return
	}
	if int(a.dropped)+int(count) > 0xFFFF {
		a.dropped = 0xFFFF
	} else {
		a.dropped += count
	}
	if a.onDrop != nil {
		a.onDrop(count)
	}
}

// Flush clears all buffered packets, resets depacketizer state, and zeroes
// every ring-buffer slot to release packet references immediately.
func (a *rtpAssembler) Flush() {
	clear(a.slots[:])
	a.initialized = false
	a.hasPopped = false
	a.head = 0
	a.tail = 0
	a.gapSince = time.Time{}
	a.dropped = 0
	a.depacketizer = a.newDepacketizer()
}

// Push inserts an RTP packet into the ring buffer.
// Duplicate, late (behind head), and nil packets are ignored idempotently.
func (a *rtpAssembler) Push(pkt *rtp.Packet) {
	if pkt == nil {
		return
	}
	now := a.currentTime()
	seq := pkt.SequenceNumber

	if !a.initialized {
		a.initialized = true
		a.head = seq
		a.tail = seq + 1
		a.slots[seq&rtpAssemblerMask] = rtpSlot{pkt: pkt, arrivedAt: now}
		return
	}

	// Empty ring (all prior packets already popped): re-anchor cleanly on any
	// forward sequence number, while still ignoring duplicates of past frames.
	if a.head == a.tail {
		if seqDiff(seq, a.head) < 0 {
			return
		}
		if seq != a.head {
			// Gap between the last popped packet and this new arrival.
			a.gapSince = now
		}
		if seqDiff(seq, a.head) >= rtpAssemblerWindow {
			// Huge silent gap while buffer was empty: jump directly to seq and
			// record loss so decoder gates on a keyframe.
			a.head = seq
			a.tail = seq + 1
			a.gapSince = time.Time{}
			a.recordDrop(1)
			a.slots[seq&rtpAssemblerMask] = rtpSlot{pkt: pkt, arrivedAt: now}
			return
		}
		a.tail = seq + 1
		a.slots[seq&rtpAssemblerMask] = rtpSlot{pkt: pkt, arrivedAt: now}
		return
	}

	// Before the first frame has been popped, allow slightly earlier packets
	// to move head backwards so an out-of-order initial frame (e.g., end packet
	// arriving before start packet) still assembles with zero loss.
	if seqDiff(seq, a.head) < 0 {
		if a.hasPopped || seqDiff(a.tail, seq) > rtpAssemblerWindow {
			return
		}
		a.head = seq
		a.slots[seq&rtpAssemblerMask] = rtpSlot{pkt: pkt, arrivedAt: now}
		a.gapSince = time.Time{}
		return
	}

	// Evict oldest incomplete frame(s) when ring buffer space is under pressure.
	for a.head != a.tail && seqDiff(seq, a.head) >= rtpAssemblerWindow {
		a.dropIncompleteFrame()
	}
	if a.head == a.tail {
		a.head = seq
		a.tail = seq + 1
		a.gapSince = time.Time{}
		a.slots[seq&rtpAssemblerMask] = rtpSlot{pkt: pkt, arrivedAt: now}
		return
	}

	idx := seq & rtpAssemblerMask
	if existing := a.slots[idx].pkt; existing != nil && existing.SequenceNumber == seq {
		// Duplicate packet: ignore idempotently.
		return
	}

	a.slots[idx] = rtpSlot{pkt: pkt, arrivedAt: now}
	if seqDiff(seq, a.tail) >= 0 {
		a.tail = seq + 1
	}
	if a.slots[a.head&rtpAssemblerMask].pkt == nil {
		if a.gapSince.IsZero() {
			a.gapSince = now
		}
	} else {
		a.gapSince = time.Time{}
	}
}

// Pop returns the next complete Annex-B access unit immediately without
// waiting for the subsequent frame's first packet, or nil if incomplete.
func (a *rtpAssembler) Pop() *assembledSample {
	if !a.hasData() {
		return nil
	}
	now := a.currentTime()

	for a.head != a.tail {
		headSlot := a.slots[a.head&rtpAssemblerMask]
		if headSlot.pkt == nil {
			if !a.isExpired(now) {
				return nil
			}
			a.dropIncompleteFrame()
			continue
		}
		a.gapSince = time.Time{}

		// Empty / padding-only packet outside a frame: release without loss.
		if len(headSlot.pkt.Payload) == 0 {
			a.clearSlot(a.head)
			a.head++
			continue
		}

		// Orphan fragment at head: before any frame has popped, wait up to
		// maxTimeDelay for an earlier IsPartitionHead packet that may arrive
		// out of order; otherwise drop through its timestamp / until the next
		// partition head so we never feed truncated tails to the decoder.
		if !a.depacketizer.IsPartitionHead(headSlot.pkt.Payload) {
			if !a.hasPopped && !a.isExpired(now) {
				return nil
			}
			a.dropIncompleteFrame()
			continue
		}

		frameTS := headSlot.pkt.Timestamp
		var (
			endSeq      uint16
			complete    bool
			hasGap      bool
			estimatedSz int
		)
		for seq := a.head; seq != a.tail; seq++ {
			slot := a.slots[seq&rtpAssemblerMask]
			if slot.pkt == nil {
				hasGap = true
				break
			}
			if len(slot.pkt.Payload) == 0 {
				if slot.pkt.Marker {
					endSeq = seq + 1
					complete = true
					break
				}
				continue
			}
			if slot.pkt.Timestamp != frameTS {
				// Frame closed by timestamp boundary (defensive fallback if the
				// sender omitted the Marker bit on the previous packet).
				endSeq = seq
				complete = true
				break
			}
			estimatedSz += len(slot.pkt.Payload) + 4
			if slot.pkt.Marker {
				endSeq = seq + 1
				complete = true
				break
			}
		}

		if !complete {
			if hasGap && a.isExpired(now) {
				a.dropIncompleteFrame()
				continue
			}
			return nil
		}

		data := make([]byte, 0, estimatedSz)
		var badPacket bool
		for seq := a.head; seq != endSeq; seq++ {
			pkt := a.slots[seq&rtpAssemblerMask].pkt
			if pkt == nil || len(pkt.Payload) == 0 {
				continue
			}
			chunk, err := a.depacketizer.Unmarshal(pkt.Payload)
			if err != nil {
				badPacket = true
				break
			}
			data = append(data, chunk...)
		}

		for seq := a.head; seq != endSeq; seq++ {
			a.clearSlot(seq)
		}
		a.head = endSeq
		a.gapSince = time.Time{}

		if badPacket {
			a.depacketizer = a.newDepacketizer()
			a.recordDrop(1)
			continue
		}
		if len(data) == 0 {
			continue
		}

		prev := a.dropped
		a.dropped = 0
		a.hasPopped = true
		return &assembledSample{
			Data:               data,
			Timestamp:          frameTS,
			PrevDroppedPackets: prev,
		}
	}

	return nil
}

// Expire drops any incomplete frame at the head that has exceeded maxTimeDelay
// and returns whether packets were dropped.
func (a *rtpAssembler) Expire() bool {
	if !a.hasData() || !a.isExpired(a.currentTime()) {
		return false
	}
	a.dropIncompleteFrame()
	return true
}

func (a *rtpAssembler) isExpired(now time.Time) bool {
	if !a.hasData() {
		return false
	}

	// Find earliest and latest present slots in [head, tail).
	var first, last rtpSlot
	for seq := a.head; seq != a.tail; seq++ {
		if slot := a.slots[seq&rtpAssemblerMask]; slot.pkt != nil {
			first = slot
			break
		}
	}
	if first.pkt == nil {
		return true
	}
	for seq := a.tail - 1; ; seq-- {
		if slot := a.slots[seq&rtpAssemblerMask]; slot.pkt != nil {
			last = slot
			break
		}
		if seq == a.head {
			break
		}
	}

	if a.maxLateTicks > 0 && last.pkt != nil && tsForward(last.pkt.Timestamp, first.pkt.Timestamp) > int32(a.maxLateTicks) {
		return true
	}

	if a.maxTimeDelay > 0 {
		ref := a.gapSince
		if ref.IsZero() {
			ref = first.arrivedAt
		}
		if !ref.IsZero() && now.Sub(ref) > a.maxTimeDelay {
			return true
		}
	}
	return false
}

// dropIncompleteFrame drops the missing gap or broken frame at head, resets
// depacketizer partial state, clears every discarded slot to nil, and advances
// head to the next valid IsPartitionHead packet (or tail).
func (a *rtpAssembler) dropIncompleteFrame() {
	if !a.hasData() {
		return
	}
	a.depacketizer = a.newDepacketizer()
	var dropped uint16
	var brokenTS uint32
	var haveBrokenTS bool

	// If head itself is present, remember its timestamp so we discard any
	// remaining tail fragments belonging to that same broken access unit.
	if slot := a.slots[a.head&rtpAssemblerMask]; slot.pkt != nil {
		brokenTS = slot.pkt.Timestamp
		haveBrokenTS = len(slot.pkt.Payload) > 0
	}

	// Advance past the initial missing gap or broken frame.
	if haveBrokenTS {
		for a.head != a.tail {
			slot := a.slots[a.head&rtpAssemblerMask]
			if slot.pkt == nil {
				dropped++
				a.head++
				continue
			}
			if len(slot.pkt.Payload) == 0 {
				a.clearSlot(a.head)
				a.head++
				continue
			}
			if slot.pkt.Timestamp == brokenTS {
				a.clearSlot(a.head)
				dropped++
				a.head++
				continue
			}
			break
		}
	} else {
		// Head started on a missing slot (or orphan): clear missing slots until
		// the first non-empty packet.
		for a.head != a.tail {
			slot := a.slots[a.head&rtpAssemblerMask]
			if slot.pkt == nil {
				dropped++
				a.head++
				continue
			}
			if len(slot.pkt.Payload) == 0 {
				a.clearSlot(a.head)
				a.head++
				continue
			}
			break
		}
	}

	// Ensure we never stop on a non-head tail fragment.
	for a.head != a.tail {
		slot := a.slots[a.head&rtpAssemblerMask]
		if slot.pkt == nil {
			dropped++
			a.head++
			continue
		}
		if len(slot.pkt.Payload) == 0 {
			a.clearSlot(a.head)
			a.head++
			continue
		}
		if a.depacketizer.IsPartitionHead(slot.pkt.Payload) {
			break
		}
		a.clearSlot(a.head)
		dropped++
		a.head++
	}

	a.gapSince = time.Time{}
	if dropped == 0 {
		dropped = 1
	}
	a.recordDrop(dropped)
}
