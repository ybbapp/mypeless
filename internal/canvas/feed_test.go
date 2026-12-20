package canvas

import (
	"strings"
	"testing"
	"time"
)

func TestFeedKeepsGrowingTailAfterPrefixRevision(t *testing.T) {
	for _, tc := range []struct{ frozen, revised string }{
		{"今天讨论如何安排日程", "今天讨论如何安排议程"},
		{strings.Repeat("早期内容", 60) + "今天讨论如何安排日程", "今天讨论如何安排议程"},
		{strings.Repeat("早期内容", 60) + "今天讨论如何安排日程", "全新的窗口"},
	} {
		f := NewFeedPolicy(NewSubtitleDocument("long", nil), FeedConfig{}, nil)
		now := time.Now()
		f.OnPartial(tc.frozen, now)
		f.Flush()
		f.OnPartial(tc.revised, now)
		f.OnPartial(tc.revised+"继续", now)
		if !strings.HasSuffix(f.liveText, "继续") {
			t.Errorf("lost tail after %q: %q", tc.revised, f.liveText)
		}
	}
}
