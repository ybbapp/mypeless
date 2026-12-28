package phonemic

import (
	"errors"
	"net"
	"sync"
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

type mockBufSetter struct {
	limit    int
	gotRead  int
	gotWrite int
	calls    int
}

func (m *mockBufSetter) SetReadBuffer(n int) error {
	m.calls++
	if n > m.limit {
		return errors.New("enobufs")
	}
	m.gotRead = n
	return nil
}

func (m *mockBufSetter) SetWriteBuffer(n int) error {
	m.calls++
	if n > m.limit {
		return errors.New("enobufs")
	}
	m.gotWrite = n
	return nil
}

func TestTuneUDPSocketBuffersFallback(t *testing.T) {
	// Full 4 MiB allowed.
	mFull := &mockBufSetter{limit: 4 << 20}
	tuneUDPSocketBuffers(mFull, iceUDPSocketBufBytes)
	if mFull.gotRead != 4<<20 || mFull.gotWrite != 4<<20 {
		t.Fatalf("expected 4 MiB read/write, got read=%d write=%d", mFull.gotRead, mFull.gotWrite)
	}

	// Tight OS rmem_max (1.5 MiB) gracefully falls back to 1 MiB.
	mTight := &mockBufSetter{limit: 1500 << 10}
	tuneUDPSocketBuffers(mTight, iceUDPSocketBufBytes)
	if mTight.gotRead != 1<<20 || mTight.gotWrite != 1<<20 {
		t.Fatalf("expected 1 MiB fallback, got read=%d write=%d", mTight.gotRead, mTight.gotWrite)
	}

	// Total rejection does not panic or fail.
	mReject := &mockBufSetter{limit: 0}
	tuneUDPSocketBuffers(mReject, iceUDPSocketBufBytes)
	if mReject.gotRead != 0 || mReject.gotWrite != 0 || mReject.calls == 0 {
		t.Fatalf("expected silent fallback on total rejection, got %+v", mReject)
	}
}

func TestBufferedUDPNetListenDialCloseAndRace(t *testing.T) {
	n, err := newBufferedUDPNet(iceUDPSocketBufBytes)
	if err != nil {
		t.Fatalf("newBufferedUDPNet failed: %v", err)
	}

	srv, err := n.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP failed: %v", err)
	}
	defer srv.Close()

	srvAddr, ok := srv.LocalAddr().(*net.UDPAddr)
	if !ok || srvAddr == nil || srvAddr.Port == 0 {
		t.Fatalf("unexpected LocalAddr: %v", srv.LocalAddr())
	}

	cli, err := n.DialUDP("udp4", nil, srvAddr)
	if err != nil {
		t.Fatalf("DialUDP failed: %v", err)
	}
	defer cli.Close()

	payload := []byte("mypeless-udp-4mb-ping")
	if _, err := cli.Write(payload); err != nil {
		t.Fatalf("DialUDP Write failed: %v", err)
	}
	_ = srv.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 64)
	rn, _, err := srv.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("ListenUDP ReadFromUDP failed: %v", err)
	}
	if string(buf[:rn]) != string(payload) {
		t.Fatalf("payload mismatch: got %q want %q", buf[:rn], payload)
	}

	// ListenPacket & CreateListenConfig paths.
	pc, err := n.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket failed: %v", err)
	}
	if pc.LocalAddr() == nil {
		t.Fatal("ListenPacket LocalAddr is nil")
	}
	if err := pc.Close(); err != nil {
		t.Fatalf("ListenPacket Close failed: %v", err)
	}

	lc := n.CreateListenConfig(&net.ListenConfig{})
	pc2, err := lc.ListenPacket(t.Context(), "udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("CreateListenConfig.ListenPacket failed: %v", err)
	}
	_ = pc2.Close()

	// Concurrent ListenUDP + LocalAddr + Close under -race.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := n.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
			if err != nil {
				t.Errorf("concurrent ListenUDP failed: %v", err)
				return
			}
			if c.LocalAddr() == nil {
				t.Errorf("concurrent LocalAddr nil")
			}
			if err := c.Close(); err != nil {
				t.Errorf("concurrent Close failed: %v", err)
			}
		}()
	}
	wg.Wait()
}
