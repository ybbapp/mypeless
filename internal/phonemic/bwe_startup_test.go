package phonemic

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/cc"
	"github.com/pion/interceptor/pkg/twcc"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

type captureRTPWriter struct {
	count      atomic.Int64
	withTWCC   atomic.Int64
	twccExtID  uint8
	onPacket   func([]byte)
}

func (w *captureRTPWriter) Write(header *rtp.Header, payload []byte, _ interceptor.Attributes) (int, error) {
	w.count.Add(1)
	if w.twccExtID != 0 && len(header.GetExtension(w.twccExtID)) > 0 {
		w.withTWCC.Add(1)
	}
	if w.onPacket != nil {
		raw, err := (&rtp.Packet{Header: *header, Payload: payload}).Marshal()
		if err != nil {
			return 0, err
		}
		w.onPacket(raw)
	}
	return len(payload), nil
}

type mockBWEFeedbackResponder struct {
	bwe     cc.BandwidthEstimator
	rtpChan chan []byte
}

func (m *mockBWEFeedbackResponder) Read(out []byte, _ interceptor.Attributes) (int, interceptor.Attributes, error) {
	pkt := <-m.rtpChan
	copy(out, pkt)
	return len(pkt), nil, nil
}

func (m *mockBWEFeedbackResponder) Write(pkts []rtcp.Packet, attributes interceptor.Attributes) (int, error) {
	return 0, m.bwe.WriteRTCP(pkts, attributes)
}

func TestLANBandwidthEstimatorInitialConfig(t *testing.T) {
	bwe, err := newLANBandwidthEstimator()
	if err != nil {
		t.Fatalf("newLANBandwidthEstimator failed: %v", err)
	}
	t.Cleanup(func() { _ = bwe.Close() })

	if got := bwe.GetTargetBitrate(); got < 6_000_000 {
		t.Fatalf("expected initial GCC target bitrate >= 6_000_000, got %d", got)
	}
	if len(bwe.GetStats()) == 0 {
		t.Fatal("expected non-empty GCC stats map")
	}
}

func TestLANBandwidthEstimatorNoOpPacerBurstImmediate(t *testing.T) {
	bwe, err := newLANBandwidthEstimator()
	if err != nil {
		t.Fatalf("newLANBandwidthEstimator failed: %v", err)
	}
	t.Cleanup(func() { _ = bwe.Close() })

	const twccExtID uint8 = 1
	streamInfo := &interceptor.StreamInfo{
		SSRC:                0x12345678,
		RTPHeaderExtensions: []interceptor.RTPHeaderExtension{{URI: transportCCURI, ID: int(twccExtID)}},
	}

	sink := &captureRTPWriter{twccExtID: twccExtID}
	twccInterceptor := &twcc.HeaderExtensionInterceptor{}
	// Match lan.go interceptor chain order: cc wraps sink, twcc wraps cc.
	writer := bwe.AddStream(streamInfo, sink)
	writer = twccInterceptor.BindLocalStream(streamInfo, writer)

	const burstPackets = 100
	payload := make([]byte, 1200)
	start := time.Now()
	for i := range burstPackets {
		hdr := &rtp.Header{
			Version:        2,
			PayloadType:    116,
			SequenceNumber: uint16(i + 1),
			SSRC:           streamInfo.SSRC,
		}
		if _, err := writer.Write(hdr, payload, nil); err != nil {
			t.Fatalf("packet %d write failed: %v", i, err)
		}
		if got := sink.count.Load(); got != int64(i+1) {
			t.Fatalf("packet %d was queued instead of sent immediately (sink count=%d)", i, got)
		}
	}
	elapsed := time.Since(start)
	if elapsed >= 100*time.Millisecond {
		t.Fatalf("100-packet startup IDR burst took %v; expected immediate passthrough", elapsed)
	}
	if got := sink.withTWCC.Load(); got != burstPackets {
		t.Fatalf("expected all %d packets to carry TWCC extension, got %d", burstPackets, got)
	}
}

func TestLANBandwidthEstimatorTWCCAndCallback(t *testing.T) {
	bwe, err := newLANBandwidthEstimator()
	if err != nil {
		t.Fatalf("newLANBandwidthEstimator failed: %v", err)
	}
	t.Cleanup(func() { _ = bwe.Close() })

	initial := bwe.GetTargetBitrate()
	changed := make(chan int, 8)
	bwe.OnTargetBitrateChange(func(bps int) {
		changed <- bps
	})

	const twccExtID uint8 = 1
	streamInfo := &interceptor.StreamInfo{
		SSRC:                0x22334455,
		RTPHeaderExtensions: []interceptor.RTPHeaderExtension{{URI: transportCCURI, ID: int(twccExtID)}},
	}

	responder := &mockBWEFeedbackResponder{
		bwe:     bwe,
		rtpChan: make(chan []byte, 512),
	}
	twccSender, err := twcc.NewSenderInterceptor(twcc.SendInterval(20 * time.Millisecond))
	if err != nil {
		t.Fatalf("twcc sender interceptor failed: %v", err)
	}
	sender, err := twccSender.NewInterceptor("")
	if err != nil {
		t.Fatalf("twcc sender instance failed: %v", err)
	}
	t.Cleanup(func() { _ = sender.Close() })

	inbound := sender.BindRemoteStream(streamInfo, responder)
	sender.BindRTCPWriter(responder)

	sink := &captureRTPWriter{
		twccExtID: twccExtID,
		onPacket: func(raw []byte) {
			responder.rtpChan <- raw
		},
	}
	twccWriter := &twcc.HeaderExtensionInterceptor{}
	writer := bwe.AddStream(streamInfo, sink)
	writer = twccWriter.BindLocalStream(streamInfo, writer)

	buf := make([]byte, 1500)
	payload := make([]byte, 1400)
	seq := uint16(1)
	// Emit frame bursts spaced past GCC's 5ms arrival-group threshold until
	// TWCC feedback triggers OnTargetBitrateChange (deterministic under -race).
	deadline := time.Now().Add(2 * time.Second)
	var gotBitrate int
	for gotBitrate == 0 && time.Now().Before(deadline) {
		for range 10 {
			hdr := &rtp.Header{
				Version:        2,
				PayloadType:    116,
				SequenceNumber: seq,
				SSRC:           streamInfo.SSRC,
			}
			seq++
			if _, err := writer.Write(hdr, payload, nil); err != nil {
				t.Fatalf("write rtp %d: %v", seq-1, err)
			}
			if _, _, err := inbound.Read(buf, nil); err != nil {
				t.Fatalf("twcc inbound read %d: %v", seq-1, err)
			}
		}
		select {
		case gotBitrate = <-changed:
		case <-time.After(10 * time.Millisecond):
		}
	}
	if gotBitrate == 0 {
		t.Fatalf("timed out waiting for OnTargetBitrateChange callback (target=%d, twccPackets=%d)", bwe.GetTargetBitrate(), sink.withTWCC.Load())
	}
	if gotBitrate == initial {
		t.Fatalf("expected TWCC feedback to change target bitrate from %d, got %d", initial, gotBitrate)
	}
	if gotBitrate < lanBWEMinBitrate || gotBitrate > lanBWEMaxBitrate {
		t.Fatalf("expected target bitrate %d within [%d, %d]", gotBitrate, lanBWEMinBitrate, lanBWEMaxBitrate)
	}
}
