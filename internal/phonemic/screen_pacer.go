package phonemic

import (
	"context"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	screenRTPMTU               = 1200
	screenRTPClockRate         = 90000
	screenPacerDirectMax       = 24 // frames <= ~28 KB bypass pacer for 0ms latency
	screenPacerMaxChunks       = 4  // at most 3 tiny sleeps (<= 3-4ms total) on medium frames
	screenPacerMaxSpread       = 4 * time.Millisecond
	screenPacerLargeFrameBytes = 32 * 1024
	screenPacerLargeMaxChunks  = 8
	screenPacerLargeMaxSpread  = 10 * time.Millisecond
	screenPacerQueueCap        = 16
	screenPacerSlabSlots       = 1024
)

func screenPacerSpreadAndChunks(bytes, numPackets int, keyframe bool, bps int64) (time.Duration, int) {
	if bps < 32_000_000 {
		bps = 32_000_000
	}
	maxSpread := screenPacerMaxSpread
	maxChunks := screenPacerMaxChunks
	if bytes > screenPacerLargeFrameBytes {
		extra := time.Duration(bytes-screenPacerLargeFrameBytes) * (screenPacerLargeMaxSpread - screenPacerMaxSpread) / (128 * 1024)
		if keyframe {
			maxSpread = min(screenPacerLargeMaxSpread, screenPacerMaxSpread+extra)
		} else {
			maxSpread = min(6*time.Millisecond, screenPacerMaxSpread+extra)
		}
		maxChunks = screenPacerLargeMaxChunks
	}
	totalSpread := time.Duration(float64(bytes*8) / float64(bps) * float64(time.Second))
	if totalSpread > maxSpread {
		totalSpread = maxSpread
	}
	chunkSize := max(screenPacerDirectMax, (numPackets+maxChunks-1)/maxChunks)
	return totalSpread, chunkSize
}

type pacedFrame struct {
	packets  []*rtp.Packet
	keyframe bool
	bytes    int
}

// screenRTPClock persists the 90kHz RTP timestamp across screenPacer restarts
// on a single TrackLocalStaticRTP / SSRC so timestamps never reset or regress.
type screenRTPClock struct {
	mu          sync.Mutex
	next        uint32
	hasSent     bool
	lastSamples uint32
}

func newScreenRTPClock() *screenRTPClock {
	return &screenRTPClock{next: rand.Uint32()}
}

func (c *screenRTPClock) nextTimestamp() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hasSent && c.lastSamples == 0 {
		c.next++
	}
	return c.next
}

func (c *screenRTPClock) advance(lastPacketTS, samples uint32) {
	c.mu.Lock()
	c.next = lastPacketTS + samples
	c.hasSent = true
	c.lastSamples = samples
	c.mu.Unlock()
}

// screenPacer smooths large IDR/high-motion video frames into tight sub-ms
// micro-bursts so Wi-Fi AP TX queues never overflow on 15-35 Mbps streams,
// while letting tiny delta frames pass straight through with zero latency.
type screenPacer struct {
	track      *webrtc.TrackLocalStaticRTP
	packetizer rtp.Packetizer
	rtpClock   *screenRTPClock
	onOverflow func()

	mu        sync.Mutex
	targetBps int64
	playoutID uint8
	slabUsed  int
	closed    bool

	queue chan pacedFrame
	done  chan struct{}
}

func newScreenPacer(ctx context.Context, track *webrtc.TrackLocalStaticRTP, codec domain.ScreenCodec, sequencer rtp.Sequencer, rtpClock *screenRTPClock, onOverflow func()) *screenPacer {
	var payloader rtp.Payloader = &codecs.H264Payloader{}
	if codec == domain.ScreenCodecHEVC {
		payloader = &codecs.H265Payloader{}
	}
	if sequencer == nil {
		sequencer = rtp.NewRandomSequencer()
	}
	var opts []rtp.PacketizerOption
	if rtpClock != nil {
		opts = append(opts, rtp.WithTimestamp(rtpClock.nextTimestamp()))
	}
	p := &screenPacer{
		track:      track,
		packetizer: rtp.NewPacketizerWithOptions(screenRTPMTU, payloader, sequencer, screenRTPClockRate, opts...),
		rtpClock:   rtpClock,
		onOverflow: onOverflow,
		targetBps:  40_000_000,
		queue:      make(chan pacedFrame, screenPacerQueueCap),
		done:       make(chan struct{}),
	}
	go p.loop(ctx)
	return p
}

// SetBitrate hints the current encoder bitrate so pacing scales smoothly with
// stream bandwidth (always keeping >= 2.5x headroom to minimize queueing delay).
func (p *screenPacer) SetBitrate(bps int) {
	if p == nil || bps <= 0 {
		return
	}
	paced := max(int64(32_000_000), int64(bps)*5/2)
	p.mu.Lock()
	p.targetBps = paced
	p.mu.Unlock()
}

func (p *screenPacer) SetPlayoutDelayExtensionID(id uint8) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.playoutID = id
	p.mu.Unlock()
}

func (p *screenPacer) Send(sample domain.ScreenSample) {
	if p == nil || len(sample.Data) == 0 {
		return
	}
	dur := min(sample.Duration, 200*time.Millisecond)
	samples := uint32(dur.Seconds() * screenRTPClockRate)

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	packets := p.packetizer.Packetize(sample.Data, samples)
	if len(packets) == 0 {
		p.mu.Unlock()
		return
	}
	if p.rtpClock != nil {
		p.rtpClock.advance(packets[len(packets)-1].Timestamp, samples)
	}
	// Fast path: small P-frames bypass the pacer goroutine whenever the queue
	// is already drained, adding zero scheduling jitter.
	if len(packets) <= screenPacerDirectMax && len(p.queue) == 0 {
		id := p.playoutID
		for _, pkt := range packets {
			_ = injectPlayoutDelayZero(pkt, id)
			_ = p.track.WriteRTP(pkt)
		}
		p.mu.Unlock()
		return
	}
	frame := pacedFrame{
		packets:  packets,
		keyframe: sample.Keyframe,
		bytes:    len(sample.Data),
	}
	if p.slabUsed+len(packets) > screenPacerSlabSlots {
		p.mu.Unlock()
		if p.onOverflow != nil {
			p.onOverflow()
		}
		return
	}
	select {
	case p.queue <- frame:
		p.slabUsed += len(packets)
		p.mu.Unlock()
		return
	default:
	}
	// Queue saturated under severe Wi-Fi stall: drop stale queued frames rather
	// than accumulating bufferbloat, and ask for a clean keyframe if needed.
	droppedNonKey := !frame.keyframe
	if frame.keyframe {
		for {
			select {
			case old := <-p.queue:
				p.slabUsed -= len(old.packets)
			default:
				goto enqueueKey
			}
		}
	enqueueKey:
		select {
		case p.queue <- frame:
			p.slabUsed += len(packets)
		default:
		}
	}
	p.mu.Unlock()
	if droppedNonKey && p.onOverflow != nil {
		p.onOverflow()
	}
}

func (p *screenPacer) loop(ctx context.Context) {
	defer close(p.done)
	for {
		select {
		case <-ctx.Done():
			return
		case frame, ok := <-p.queue:
			if !ok {
				return
			}
			p.writePaced(ctx, frame)
		}
	}
}

func (p *screenPacer) writePaced(ctx context.Context, frame pacedFrame) {
	n := len(frame.packets)
	if n <= screenPacerDirectMax {
		for _, pkt := range frame.packets {
			p.mu.Lock()
			id := p.playoutID
			p.mu.Unlock()
			_ = injectPlayoutDelayZero(pkt, id)
			_ = p.track.WriteRTP(pkt)
		}
		p.mu.Lock()
		p.slabUsed -= n
		p.mu.Unlock()
		return
	}
	// Never sleep more than maxChunks-1 times per frame, and track wall-clock
	// budget so macOS timer slack can NEVER make the pacer fall behind 60fps
	// scroll frames. Large keyframes (>32KB) get a modestly wider spread (<=10ms)
	// so they don't overrun Android's default 224KB UDP receive buffer.
	p.mu.Lock()
	bps := p.targetBps
	p.mu.Unlock()
	totalSpread, chunkSize := screenPacerSpreadAndChunks(frame.bytes, n, frame.keyframe, bps)
	chunks := (n + chunkSize - 1) / chunkSize
	// If more frames are already queued behind us, skip sleeping to drain immediately.
	start := time.Now()
	var timer *time.Timer
	chunkIdx := 0
	for i := 0; i < n; i += chunkSize {
		end := min(n, i+chunkSize)
		for _, pkt := range frame.packets[i:end] {
			p.mu.Lock()
			id := p.playoutID
			p.mu.Unlock()
			_ = injectPlayoutDelayZero(pkt, id)
			_ = p.track.WriteRTP(pkt)
		}
		chunkIdx++
		if end >= n || len(p.queue) > 0 || chunks <= 1 {
			continue
		}
		targetAt := start.Add(totalSpread * time.Duration(chunkIdx) / time.Duration(chunks-1))
		wait := time.Until(targetAt)
		if wait < 400*time.Microsecond {
			continue
		}
		if timer == nil {
			timer = time.NewTimer(wait)
		} else {
			timer.Reset(wait)
		}
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
	p.mu.Lock()
	p.slabUsed -= n
	p.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
}

func (p *screenPacer) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		close(p.queue)
	}
	p.mu.Unlock()
	<-p.done
}
