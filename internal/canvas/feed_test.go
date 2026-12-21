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

func TestFeedOnFinalPreventsDuplicationID727AndVariants(t *testing.T) {
	t.Run("exact id=727 unpunctuated homophone final never duplicates", func(t *testing.T) {
		doc := NewSubtitleDocument("id-727", nil)
		feed := NewFeedPolicy(doc, FeedConfig{}, nil)
		t0 := time.UnixMilli(1000)

		frozen := "之前那个听筒是什么意思？知道之前用的那个是啥，两千几"
		finalRaw := "之前那个听筒是什么意思知道之前用个那个是啥两千几"

		feed.OnPartial(frozen, t0)
		if _, ok := feed.Tick(t0.Add(1200 * time.Millisecond)); !ok {
			t.Fatal("expected frozen segment to seal")
		}
		feed.OnFinal(finalRaw, t0.Add(1500*time.Millisecond))
		feed.Flush()

		got := doc.CommitText()
		if strings.Count(got, "之前那个听筒") != 1 {
			t.Fatalf("id=727 duplicated utterance: %q", got)
		}
		if got != frozen {
			t.Fatalf("expected single non-duplicated frozen utterance %q, got %q", frozen, got)
		}
	})

	t.Run("step7 fallback homophone rewrite with longer unpunctuated final never appends full text", func(t *testing.T) {
		doc := NewSubtitleDocument("id-727-step7", nil)
		feed := NewFeedPolicy(doc, FeedConfig{}, nil)
		t0 := time.UnixMilli(1000)

		// Differ at both start (lcp=0) and end (no suffix anchor), plus scattered homophones so 3-gram < 0.35.
		frozen := "之前那个听通是啥意思知道之前用的那啥两千集"
		finalRaw := "嗯此前那个听筒是什么意思知道之前用个那个是啥两千几呀"

		feed.OnPartial(frozen, t0)
		if _, ok := feed.Tick(t0.Add(1200 * time.Millisecond)); !ok {
			t.Fatal("expected frozen segment to seal")
		}
		feed.OnFinal(finalRaw, t0.Add(1500*time.Millisecond))
		feed.Flush()

		got := doc.CommitText()
		if strings.Count(got, "听") != 1 || strings.Contains(got, "此前那个听筒") {
			t.Fatalf("final rewrite was duplicated after frozen text: %q", got)
		}
	})

	t.Run("short phrase tail overlap like 现在这个版本的 -> 现在这个版本的话 never duplicates", func(t *testing.T) {
		doc := NewSubtitleDocument("short-overlap", nil)
		feed := NewFeedPolicy(doc, FeedConfig{}, nil)
		t0 := time.UnixMilli(1000)

		feed.OnPartial("现在这个版本的", t0)
		if _, ok := feed.Tick(t0.Add(2000 * time.Millisecond)); !ok {
			t.Fatal("expected short segment to seal")
		}
		feed.OnFinal("现在这个版本的话", t0.Add(2200*time.Millisecond))
		feed.Flush()

		got := doc.CommitText()
		if strings.Count(got, "现在这个版本") != 1 {
			t.Fatalf("short phrase duplicated: %q", got)
		}
		if got != "现在这个版本的话" {
			t.Fatalf("expected only net-new char appended, got %q", got)
		}
	})

	t.Run("final with aligned frozen tail plus net-new suffix appends only net-new suffix", func(t *testing.T) {
		doc := NewSubtitleDocument("net-new-tail", nil)
		feed := NewFeedPolicy(doc, FeedConfig{}, nil)
		t0 := time.UnixMilli(1000)

		feed.OnPartial("之前那个听筒是什么意思？知道之前用的那个是啥，两千几", t0)
		if _, ok := feed.Tick(t0.Add(1200 * time.Millisecond)); !ok {
			t.Fatal("expected frozen segment to seal")
		}
		feed.OnFinal("之前那个听筒是什么意思知道之前用个那个是啥两千几，你帮我查一下", t0.Add(1500*time.Millisecond))
		feed.Flush()

		got := doc.CommitText()
		if strings.Count(got, "之前那个听筒") != 1 {
			t.Fatalf("frozen prefix duplicated: %q", got)
		}
		if !strings.HasSuffix(got, "你帮我查一下") {
			t.Fatalf("expected net-new suffix preserved, got %q", got)
		}
	})

	t.Run("step7 sliceAfterAnchor blocks high 2-gram or LCS overlap", func(t *testing.T) {
		frozen := []rune("我们把这个问题排查一下然后再看看日志情况")
		// Leading chars differ (lcp=0), tail differs, longer than frozen, 3-gram < 0.35, but high 2-gram & LCS.
		rewritten := []rune("啊咱们把这问题排查下然后再看下日志的详细情况吧")
		if tail := sliceAfterAnchor(frozen, rewritten); strings.Contains(tail, "咱们把这问题") {
			t.Fatalf("expected Step 7 guard to block full re-append, got %q", tail)
		}
	})
}
