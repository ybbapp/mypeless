//go:build !darwin

package audio

import "context"

// WatchDevices is a no-op watcher on non-macOS platforms.
func WatchDevices(ctx context.Context) <-chan struct{} {
	ch := make(chan struct{})
	go func() {
		<-ctx.Done()
		close(ch)
	}()
	return ch
}
