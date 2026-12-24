package phonemic

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

func TestScreenPacerDeliversSmallAndLargeFrames(t *testing.T) {
	track, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH265, ClockRate: 90000},
		"screen", "mypeless-screen",
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var overflows atomic.Int32
	pacer := newScreenPacer(ctx, track, domain.ScreenCodecHEVC, func() {
		overflows.Add(1)
	})
	defer pacer.Close()
	pacer.SetBitrate(20_000_000)

	// Small delta frame takes fast direct path.
	pacer.Send(domain.ScreenSample{
		Data:     []byte{0, 0, 0, 1, 0x02, 0x01, 0xaa, 0xbb},
		Duration: 16 * time.Millisecond,
	})

	// Large synthetic 60 KB keyframe takes paced path cleanly without overflowing.
	big := make([]byte, 60*1024)
	copy(big, []byte{0, 0, 0, 1, 0x26, 0x01})
	start := time.Now()
	pacer.Send(domain.ScreenSample{
		Data:     big,
		Duration: 16 * time.Millisecond,
		Keyframe: true,
	})
	// Closing drains queued packets cleanly.
	pacer.Close()
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("pacer took too long to drain 60KB frame: %s", elapsed)
	}
	if overflows.Load() != 0 {
		t.Fatalf("unexpected overflow count: %d", overflows.Load())
	}
}
