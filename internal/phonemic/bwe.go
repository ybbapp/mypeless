package phonemic

import "sync/atomic"

var latestBWEBitrate atomic.Int64

func resetLatestBWEBitrate() {
	latestBWEBitrate.Store(0)
}
