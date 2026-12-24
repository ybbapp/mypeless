package screenudp

import (
	"context"
	"time"
)

// AwaitFirstFrame keeps the caller on the experimental path until a valid UDP
// frame arrives, then returns ErrFallback at the deadline so it can resume WebRTC.
func AwaitFirstFrame(ctx context.Context, frames <-chan *Frame, timeout time.Duration) (*Frame, error) {
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case frame := <-frames:
		if frame != nil {
			return frame, nil
		}
		return nil, ErrFallback
	case <-t.C:
		return nil, ErrFallback
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
