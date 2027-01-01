//go:build darwin && !ios

package mobiledeploy

import (
	"context"
	"testing"
	"time"
)

func TestProcessCancelOnLock(t *testing.T) {
	calls := 0
	start := time.Now()
	_, e := process(context.Background(), func() error {
		calls++
		if calls > 1 {
			return ErrLocked
		}
		return nil
	}, "/bin/sleep", "10")
	if e != ErrLocked || time.Since(start) > 4*time.Second {
		t.Fatal(e, calls)
	}
}
