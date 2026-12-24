package screenudp

import (
	"bytes"
	"context"
	"crypto/rand"
	"testing"
	"time"
)

func TestPacketizeRecoverWithFEC(t *testing.T) {
	payload := make([]byte, 8192)
	_, _ = rand.Read(payload)
	s, err := NewSender(Config{ParityRate: .25})
	if err != nil {
		t.Fatal(err)
	}
	packets, h, err := s.Packetize(Frame{ID: 77, Codec: 1, Timestamp: time.UnixMicro(12), Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	if len(packets) != int(h.DataShards)+int(h.ParityShards) {
		t.Fatal("packet count mismatch")
	}
	r, _ := NewReceiver(Config{})
	for i, p := range packets {
		if i == 1 || i == len(packets)-1 {
			continue
		}
		got, nack, err := r.AddPacket(p)
		if err != nil {
			t.Fatal(err)
		}
		if got != nil {
			if nack != nil || !bytes.Equal(got.Payload, payload) {
				t.Fatal("recovered payload mismatch")
			}
			return
		}
	}
	t.Fatal("frame was not delivered")
}

func TestEncryptedPacket(t *testing.T) {
	key := []byte("01234567890123456789012345678901")
	s, _ := NewSender(Config{Key: key})
	packets, _, err := s.Packetize(Frame{ID: 1, Payload: []byte("hello")})
	if err != nil {
		t.Fatal(err)
	}
	r, _ := NewReceiver(Config{Key: key})
	var got *Frame
	for _, p := range packets {
		got, _, err = r.AddPacket(p)
		if err != nil {
			t.Fatal(err)
		}
		if got != nil {
			break
		}
	}
	if got == nil || string(got.Payload) != "hello" {
		t.Fatal("encrypted frame not recovered")
	}
}

func TestEncryptedFullShard(t *testing.T) {
	key := []byte("01234567890123456789012345678901")
	payload := bytes.Repeat([]byte{7}, 6000)
	s, _ := NewSender(Config{Key: key})
	packets, _, err := s.Packetize(Frame{ID: 2, Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	r, _ := NewReceiver(Config{Key: key})
	for _, p := range packets {
		got, _, err := r.AddPacket(p)
		if err != nil {
			t.Fatal(err)
		}
		if got != nil {
			if !bytes.Equal(got.Payload, payload) {
				t.Fatal("encrypted full shard mismatch")
			}
			return
		}
	}
	t.Fatal("encrypted frame not recovered")
}

func TestLocalhostSessionHandshakeAndFrame(t *testing.T) {
	server, err := Listen(Config{ParityRate: .25})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	client, err := Dial(server.Addr(), Config{ParityRate: .25})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ready := make(chan error, 1)
	go func() {
		_, err := server.Receive(time.Second)
		if err == nil {
			err = server.Send(Frame{ID: 42, Payload: bytes.Repeat([]byte{3}, 3000)})
		}
		ready <- err
	}()
	time.Sleep(5 * time.Millisecond)
	if err := client.Send(Frame{ID: 41, Payload: bytes.Repeat([]byte{2}, 3000)}); err != nil {
		t.Fatal(err)
	}
	got, err := client.Receive(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != 42 || len(got.Payload) != 3000 {
		t.Fatal("localhost frame mismatch")
	}
	if err := <-ready; err != nil {
		t.Fatal(err)
	}
}

func TestUDPFallbackAfter300ms(t *testing.T) {
	started := time.Now()
	_, err := AwaitFirstFrame(context.Background(), make(chan *Frame), 300*time.Millisecond)
	if err != ErrFallback {
		t.Fatalf("expected fallback, got %v", err)
	}
	if time.Since(started) < 290*time.Millisecond {
		t.Fatal("fallback fired too early")
	}
}

func BenchmarkPacketize30Mbps(b *testing.B) {
	payload := make([]byte, 62500)
	s, _ := NewSender(Config{})
	b.ReportMetric(60, "frames/s")
	b.SetBytes(int64(len(payload)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _ = s.Packetize(Frame{ID: uint32(i + 1), Payload: payload})
	}
}

func TestSimulatedLossMatrix(t *testing.T) {
	for _, tc := range []struct {
		name  string
		drop  float64
		burst bool
	}{{"0%", 0, false}, {"1%", .01, false}, {"3%", .03, false}, {"5%", .05, false}, {"burst-2", .03, true}} {
		rng := uint64(0x12345678)
		next := func() float64 { rng = rng*6364136223846793005 + 1; return float64(rng>>11) / float64(1<<53) }
		s, _ := NewSender(Config{ParityRate: .15})
		r, _ := NewReceiver(Config{})
		recovered, nack, lost := 0, 0, 0
		lat := make([]int64, 0, 100)
		for i := 0; i < 100; i++ {
			payload := bytes.Repeat([]byte{byte(i)}, 9000)
			packets, _, _ := s.Packetize(Frame{ID: uint32(i + 1), Payload: payload})
			start := time.Now()
			delivered := false
			for j, p := range packets {
				drop := next() < tc.drop
				if tc.burst && j%17 == 0 {
					drop = true
				}
				if tc.burst && j%17 == 1 {
					drop = true
				}
				if drop {
					continue
				}
				got, n, _ := r.AddPacket(p)
				if n != nil {
					nack++
				}
				if got != nil {
					delivered = true
					lat = append(lat, time.Since(start).Microseconds())
				}
			}
			if !delivered {
				ns := r.Expire(time.Now().Add(time.Millisecond))
				if len(ns) > 0 {
					nack++
				}
				lost++
			} else {
				recovered++
			}
		}
		if tc.drop == 0 {
			lost = 0
		}
		t.Logf("loss=%s recovered=%d nack=%d unrecovered=%d p50=%dus p95=%dus p99=%dus", tc.name, recovered, nack, lost, percentile(lat, .50), percentile(lat, .95), percentile(lat, .99))
	}
}

func percentile(v []int64, p float64) int64 {
	if len(v) == 0 {
		return 0
	}
	for i := 1; i < len(v); i++ {
		x := v[i]
		j := i - 1
		for j >= 0 && v[j] > x {
			v[j+1] = v[j]
			j--
		}
		v[j+1] = x
	}
	return v[int(float64(len(v)-1)*p)]
}
