package canvas

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ybbapp/mypeless/internal/codexrpc"
	"github.com/ybbapp/mypeless/internal/domain"
)

func strPtr(s string) *string   { return &s }
func u64Ptr(v uint64) *uint64   { return &v }

func TestDocumentLifecycleAndOptimisticLocking(t *testing.T) {
	now := time.UnixMilli(1000)
	vocab := NewVocabMatcherStrings([]string{"Mypeless", "Codex", "API"})
	doc := NewSubtitleDocument("sess-1", vocab, WithDocClock(func() time.Time { return now }))

	// Listening segment cannot be patched by agent.
	s1 := doc.AppendListening("打开 Mypeless 绘画")
	if s1.State != domain.SegmentListening || len(s1.Spans) != 1 || s1.Spans[0].Kind != "raw" {
		t.Fatalf("unexpected listening segment: %+v", s1)
	}
	resp := doc.ApplyPatch(PatchRequest{
		Epoch: doc.Epoch(),
		Ops:   []PatchOp{{SegID: s1.ID, Op: "replace", DisplayText: strPtr("打开 Mypeless 会话")}},
	})
	if resp.OK || len(resp.Results) != 1 || resp.Results[0].Error != ErrCodeSegmentLiveLocked {
		t.Fatalf("expected segment_live_locked on listening segment, got %+v", resp)
	}

	// Seal to draft, then test stale expected_rev conflict.
	sealed, err := doc.SealDraft(s1.ID, false)
	if err != nil {
		t.Fatalf("SealDraft failed: %v", err)
	}
	stale := sealed.Revision - 1
	resp = doc.ApplyPatch(PatchRequest{
		Epoch: doc.Epoch(),
		Ops:   []PatchOp{{SegID: s1.ID, Op: "replace", ExpectedRev: &stale, DisplayText: strPtr("冲突文本")}},
	})
	if resp.OK || resp.Results[0].Error != ErrCodeRevisionConflict || resp.Results[0].CurrentRev != sealed.Revision || resp.Results[0].CurrentText != sealed.DisplayText {
		t.Fatalf("expected revision_conflict with current state, got %+v", resp)
	}

	// Valid replace with embedded correction & vocab term.
	now = time.UnixMilli(1500)
	resp = doc.ApplyPatch(PatchRequest{
		Epoch:       doc.Epoch(),
		BatchSegIDs: []string{s1.ID},
		Ops: []PatchOp{{
			SegID:       s1.ID,
			Op:          "replace",
			ExpectedRev: u64Ptr(sealed.Revision),
			DisplayText: strPtr("打开 Mypeless 会话"),
			Kind:        "term_fix",
			Reason:      "修正同音词",
			Terms: []domain.CanvasTermAnnotation{
				{Text: "会话", Kind: domain.TermKindCorrection, Original: "绘画", Source: domain.TermSourceInferred},
			},
		}},
	})
	if !resp.OK || !resp.Results[0].Applied {
		t.Fatalf("expected patch applied, got %+v", resp)
	}

	got, ok := doc.Segment(s1.ID)
	if !ok || got.State != domain.SegmentEdited {
		t.Fatalf("expected edited segment, got %+v", got)
	}
	var sawTerm, sawCorr bool
	for _, sp := range got.Spans {
		if sp.Text == "Mypeless" && sp.Kind == "term" && sp.Source == domain.TermSourceVocab {
			sawTerm = true
		}
		if sp.Text == "会话" && sp.Kind == "correction" && sp.OpSeq > 0 && sp.CreatedMS == 1500 {
			sawCorr = true
		}
	}
	if !sawTerm || !sawCorr {
		t.Fatalf("expected vocab term and correction spans, got %+v", got.Spans)
	}

	// Truncation guard rejects severe shrink on non-correction polish.
	s2 := doc.AddDraft("今天下午我们要把整个实时字幕画布的内核还有单元测试全部完成", false)
	resp = doc.ApplyPatch(PatchRequest{
		Epoch: doc.Epoch(),
		Ops:   []PatchOp{{SegID: s2.ID, Op: "replace", Kind: "polish", DisplayText: strPtr("完成了")}},
	})
	if resp.OK || resp.Results[0].Error != ErrCodeTruncatedDraft {
		t.Fatalf("expected truncated_draft guard, got %+v", resp)
	}

	// Annotate without changing display text.
	resp = doc.ApplyPatch(PatchRequest{
		Epoch: doc.Epoch(),
		Ops: []PatchOp{{
			SegID: s2.ID,
			Op:    "annotate",
			Terms: []domain.CanvasTermAnnotation{{Text: "字幕画布", Kind: domain.TermKindProperNoun, Source: domain.TermSourceInferred}},
		}},
	})
	if !resp.OK || !resp.Results[0].Applied {
		t.Fatalf("annotate failed: %+v", resp)
	}

	// Epoch mismatch rejected.
	resp = doc.ApplyPatch(PatchRequest{
		Epoch: doc.Epoch() + 99,
		Ops:   []PatchOp{{SegID: s2.ID, Op: "delete"}},
	})
	if resp.OK || resp.Error != ErrCodeEpochMismatch {
		t.Fatalf("expected epoch_mismatch, got %+v", resp)
	}

	// CommitText locks segments; subsequent patches return segment_live_locked.
	final := doc.CommitText()
	if !strings.Contains(final, "打开 Mypeless 会话") || !strings.Contains(final, "单元测试全部完成") {
		t.Fatalf("unexpected committed text: %q", final)
	}
	resp = doc.ApplyPatch(PatchRequest{
		Epoch: doc.Epoch(),
		Ops:   []PatchOp{{SegID: s1.ID, Op: "replace", DisplayText: strPtr("改不了")}},
	})
	if resp.OK || resp.Results[0].Error != ErrCodeSegmentLiveLocked {
		t.Fatalf("expected segment_live_locked on committed segment, got %+v", resp)
	}

	// Reset bumps epoch and clears segments.
	newEpoch := doc.Reset("sess-2")
	if newEpoch != 2 || len(doc.Snapshot().Segments) != 0 {
		t.Fatalf("unexpected reset state: epoch=%d segs=%d", newEpoch, len(doc.Snapshot().Segments))
	}
}

func TestDocumentRecentDiffsCap(t *testing.T) {
	doc := NewSubtitleDocument("s", nil)
	for i := range 25 {
		doc.AddDraft("第 "+string(rune('A'+i))+" 句", false)
	}
	snap := doc.Snapshot()
	if len(snap.RecentDiffs) != MaxRecentDiffs {
		t.Fatalf("expected RecentDiffs capped at %d, got %d", MaxRecentDiffs, len(snap.RecentDiffs))
	}
}

func TestBuildSpansPriority(t *testing.T) {
	vocab := NewVocabMatcherStrings([]string{"Codex", "Mypeless"})
	seg := domain.SubtitleSegment{
		ID:          "s1",
		DisplayText: "我在 Mypeless 里用 Codex 会话",
		State:       domain.SegmentEdited,
		Terms: []domain.CanvasTermAnnotation{
			{Text: "Codex", Kind: domain.TermKindProperNoun, Source: domain.TermSourceInferred},
			{Text: "会话", Kind: domain.TermKindCorrection, Original: "绘画", Source: domain.TermSourceInferred},
		},
	}
	spans := BuildSpans(seg, vocab, []CorrectionHighlight{
		{Text: "Codex", Original: "codeex", Source: domain.TermSourceInferred, OpSeq: 7, CreatedMS: 2222},
		{Text: "会话", Original: "绘画", Source: domain.TermSourceInferred, OpSeq: 7, CreatedMS: 2222},
	})
	find := func(text string) (domain.CanvasSpan, bool) {
		for _, sp := range spans {
			if sp.Text == text {
				return sp, true
			}
		}
		return domain.CanvasSpan{}, false
	}
	if sp, ok := find("Mypeless"); !ok || sp.Kind != "term" || sp.Source != domain.TermSourceVocab {
		t.Fatalf("Mypeless should be vocab term, got %+v", spans)
	}
	if sp, ok := find("Codex"); !ok || sp.Kind != "correction" || sp.OpSeq != 7 || sp.CreatedMS != 2222 {
		t.Fatalf("Codex correction should beat term priority, got %+v", spans)
	}
	if sp, ok := find("会话"); !ok || sp.Kind != "correction" || sp.Original != "绘画" || sp.OpSeq != 7 {
		t.Fatalf("会话 should be sequenced correction, got %+v", spans)
	}
}

func TestExtractLearnableFiltersAndCap(t *testing.T) {
	segs := []domain.SubtitleSegment{
		{
			ID:          "s1",
			DisplayText: "我在用 Mypeless 和 Herdr 调试 sglang-omni 会话，还有 TermA TermB TermC TermD TermE",
			State:       domain.SegmentEdited,
			Terms: []domain.CanvasTermAnnotation{
				{Text: "Mypeless", Kind: domain.TermKindProperNoun, Source: domain.TermSourceVocab},               // skip: vocab
				{Text: "GhostWord", Kind: domain.TermKindProperNoun, Source: domain.TermSourceInferred},           // skip: not in text
				{Text: "嗯", Kind: domain.TermKindCorrection, Original: "呃", Source: domain.TermSourceInferred},    // skip: filler/short
				{Text: "会话", Kind: domain.TermKindCorrection, Original: "绘画", Source: domain.TermSourceInferred},  // keep #1
				{Text: "Herdr", Kind: domain.TermKindProperNoun, Source: domain.TermSourceInferred},               // keep #2
				{Text: "sglang-omni", Kind: domain.TermKindProperNoun, Source: domain.TermSourceInferred},         // keep #3
				{Text: "TermA", Kind: domain.TermKindProperNoun, Source: domain.TermSourceInferred},               // keep #4
				{Text: "TermB", Kind: domain.TermKindProperNoun, Source: domain.TermSourceInferred},               // keep #5
				{Text: "TermC", Kind: domain.TermKindProperNoun, Source: domain.TermSourceInferred},               // keep #6
				{Text: "TermD", Kind: domain.TermKindProperNoun, Source: domain.TermSourceInferred},               // capped
				{Text: "TermE", Kind: domain.TermKindProperNoun, Source: domain.TermSourceInferred},               // capped
			},
		},
		{
			ID:          "s2",
			DisplayText: "IgnoredDeleted",
			State:       domain.SegmentDeleted,
			Terms: []domain.CanvasTermAnnotation{
				{Text: "IgnoredDeleted", Kind: domain.TermKindProperNoun, Source: domain.TermSourceInferred},
			},
		},
		{
			ID:          "s3",
			DisplayText: "IgnoredListening",
			State:       domain.SegmentListening,
			Terms: []domain.CanvasTermAnnotation{
				{Text: "IgnoredListening", Kind: domain.TermKindProperNoun, Source: domain.TermSourceInferred},
			},
		},
	}

	terms, corr := ExtractLearnable(segs)
	if len(terms)+len(corr) != MaxLearnableTerms {
		t.Fatalf("expected exactly %d learned items, got terms=%v corr=%v", MaxLearnableTerms, terms, corr)
	}
	if corr["绘画"] != "会话" {
		t.Fatalf("expected correction 绘画->会话, got %v", corr)
	}
	for _, bad := range []string{"Mypeless", "GhostWord", "TermD", "TermE", "IgnoredDeleted", "IgnoredListening"} {
		for _, got := range terms {
			if got == bad {
				t.Fatalf("unexpected learned term %q in %v", bad, terms)
			}
		}
	}
}

func TestFeedPolicyAbbreviationProtection(t *testing.T) {
	protected := []string{
		"Please talk to our lead engineer Dr.",
		"Please meet with our team lead Mr.",
		"Please ask the project manager Mrs.",
		"Please ping our senior designer Ms.",
		"Please call our research advisor Prof.",
		"We are shipping this release to U.S.",
		"We are shipping this release to U.K.",
		"We should use standard tools e.g.",
		"That configuration value means i.e.",
		"Compare local Codex performance vs.",
		"Collect all logs, traces, metrics, etc.",
		"Please check the open issue No.",
		"The current release version is 3.5",
		"Our release target version is 0.3.001",
	}
	for _, sample := range protected {
		t.Run(sample, func(t *testing.T) {
			doc := NewSubtitleDocument("s", nil)
			feed := NewFeedPolicy(doc, FeedConfig{}, nil)
			t0 := time.UnixMilli(1000)
			feed.OnPartial(sample, t0)
			if _, sealed := feed.Tick(t0.Add(700 * time.Millisecond)); sealed {
				t.Fatalf("should NOT fast-seal protected ending %q at 700ms", sample)
			}
		})
	}

	// Short fake-punctuated fragments must NOT fast-seal at 650ms.
	for _, sample := range []string{"我现在体验了。", "它。", "那部分。", "可以。", "我想做。", "Done.", "OK fine."} {
		t.Run("short_hold_"+sample, func(t *testing.T) {
			doc := NewSubtitleDocument("s", nil)
			feed := NewFeedPolicy(doc, FeedConfig{}, nil)
			t0 := time.UnixMilli(1000)
			feed.OnPartial(sample, t0)
			if _, sealed := feed.Tick(t0.Add(700 * time.Millisecond)); sealed {
				t.Fatalf("short fragment %q must NOT fast-seal at 700ms", sample)
			}
		})
	}

	// Genuine full sentence endings (>= 12 runes CJK or >= 6 English words) DO fast-seal at 650ms (not before).
	for _, sample := range []string{
		"我现在体验了一下这个版本感觉不错。",
		"你觉得这个实时字幕效果怎么样？",
		"我们今天把这个功能彻底搞定了！",
		"This spoken English sentence is ready now.",
	} {
		t.Run("seal_"+sample, func(t *testing.T) {
			doc := NewSubtitleDocument("s", nil)
			feed := NewFeedPolicy(doc, FeedConfig{}, nil)
			t0 := time.UnixMilli(1000)
			feed.OnPartial(sample, t0)
			if _, sealed := feed.Tick(t0.Add(550 * time.Millisecond)); sealed {
				t.Fatalf("should NOT fast-seal %q before 650ms", sample)
			}
			if _, sealed := feed.Tick(t0.Add(660 * time.Millisecond)); !sealed {
				t.Fatalf("expected fast-seal for %q at 660ms", sample)
			}
		})
	}
}

func TestFeedPolicyAnchorDedupPauseAndClauseSplit(t *testing.T) {
	doc := NewSubtitleDocument("s", nil)
	var sealedTexts []string
	feed := NewFeedPolicy(doc, FeedConfig{}, func(seg domain.SubtitleSegment) {
		sealedTexts = append(sealedTexts, seg.DisplayText)
	})

	t0 := time.UnixMilli(0)
	feed.OnPartial("第一句话已经说完", t0)
	// Natural pause threshold for >= 8 runes is 1000ms.
	if _, ok := feed.Tick(t0.Add(900 * time.Millisecond)); ok {
		t.Fatalf("should not seal >=8 rune clause before 1000ms")
	}
	if _, ok := feed.Tick(t0.Add(1050 * time.Millisecond)); !ok {
		t.Fatalf("expected natural pause seal at 1050ms")
	}

	// STT changes punctuation inside frozen prefix and adds new text: must NOT duplicate!
	feed.OnPartial("第一句话已经说完，第二句话现在开始", t0.Add(1200*time.Millisecond))
	if _, ok := feed.Tick(t0.Add(2250 * time.Millisecond)); !ok {
		t.Fatalf("expected second segment seal")
	}
	if len(sealedTexts) != 2 || sealedTexts[0] != "第一句话已经说完" || sealedTexts[1] != "第二句话现在开始" {
		t.Fatalf("unexpected sealed texts (dedup failed?): %#v", sealedTexts)
	}

	// Long-clause split (>= 48 runes with comma and >= 10 trailing buffer).
	longText := "这是一个非常非常非常长的句子没有停顿，我们希望它在合适的地方自动切开并且后面保留足够的缓冲字符防回滚"
	sealed := feed.OnPartial("第一句话已经说完，第二句话现在开始"+longText, t0.Add(2500*time.Millisecond))
	if len(sealed) == 0 || !sealed[0].Provisional {
		t.Fatalf("expected provisional long-clause split, got %+v", sealed)
	}
	// Verify tail buffer >= 10 runes remains in live listening segment.
	snap := doc.Snapshot()
	last := snap.Segments[len(snap.Segments)-1]
	if last.State != domain.SegmentListening || len([]rune(last.RawText)) < 10 {
		t.Fatalf("expected listening tail >= 10 runes, got %+v", last)
	}

	// Short fragment (< 8 runes) waits until 1800ms silence before sealing.
	feed.Reset()
	doc.Reset("short")
	feed.OnPartial("我现在体验了。", t0.Add(5000*time.Millisecond))
	if _, ok := feed.Tick(t0.Add(6200 * time.Millisecond)); ok {
		t.Fatalf("short <8 rune fragment must not seal at 1200ms")
	}
	if _, ok := feed.Tick(t0.Add(6700 * time.Millisecond)); ok {
		t.Fatalf("short <8 rune fragment must not seal at 1700ms")
	}
	if _, ok := feed.Tick(t0.Add(6850 * time.Millisecond)); !ok {
		t.Fatalf("short <8 rune fragment should seal after 1800ms prolonged silence")
	}

	// Long-clause duration safety valve (>= 5.5s).
	feed.Reset()
	doc.Reset("duration_valve")
	feed.OnPartial("我们正在测试持续时间安全阀，", t0.Add(10000*time.Millisecond))
	feed.OnPartial("我们正在测试持续时间安全阀，如果连续说很久", t0.Add(14800*time.Millisecond))
	if _, ok := feed.Tick(t0.Add(15200 * time.Millisecond)); ok {
		t.Fatalf("should not trigger duration valve before 5.5s")
	}
	feed.OnPartial("我们正在测试持续时间安全阀，如果连续说很久还没有停顿", t0.Add(15600*time.Millisecond))
	segs := doc.Snapshot().Segments
	if len(segs) < 2 || !segs[0].Provisional {
		t.Fatalf("expected duration safety valve split at 5.6s, got %+v", segs)
	}

	// Noise fragment (< 2 meaningful chars) does not seal on pause alone.
	feed.Reset()
	doc.Reset("noise")
	feed.OnPartial("呃", t0.Add(20000*time.Millisecond))
	if _, ok := feed.Tick(t0.Add(23000 * time.Millisecond)); ok {
		t.Fatalf("noise fragment should not seal alone")
	}
}

func TestFeedPolicyAnchorNoDuplicationOnQwenRewrites(t *testing.T) {
	t.Run("punctuation churn and dropped filler word", func(t *testing.T) {
		doc := NewSubtitleDocument("qwen-rewrite", nil)
		var sealed []string
		feed := NewFeedPolicy(doc, FeedConfig{}, func(seg domain.SubtitleSegment) {
			sealed = append(sealed, seg.DisplayText)
		})
		t0 := time.UnixMilli(0)

		// Partial 1: Qwen3-ASR inserts fake periods inside a single clause.
		feed.OnPartial("我想做。个视频，类似那个。", t0)
		// Pause >= 1000ms seals s1 (>= 8 meaningful runes: 我想做个视频类似那个 = 10).
		if _, ok := feed.Tick(t0.Add(1100 * time.Millisecond)); !ok {
			t.Fatal("expected s1 to seal after 1100ms pause")
		}

		// Partial 2: ASR merges fake period and appends new clause.
		feed.OnPartial("我想做个视频，类似那个效果的话，用户如果实时说的那部分", t0.Add(1300*time.Millisecond))
		if _, ok := feed.Tick(t0.Add(2400 * time.Millisecond)); !ok {
			t.Fatal("expected s2 to seal after 1100ms pause")
		}

		// Partial 3: ASR drops "如果", strips punctuation, and appends new text.
		feed.OnPartial("我想做个视频类似那个效果的话，用户实时说的那部分可以直接用模型识别", t0.Add(2600*time.Millisecond))
		if _, ok := feed.Flush(); !ok {
			t.Fatal("expected s3 to flush")
		}

		joined := strings.Join(sealed, "")
		if count := strings.Count(joined, "个视频"); count != 1 {
			t.Fatalf("duplicated '个视频' %d times in %q (segments=%#v)", count, joined, sealed)
		}
		if count := strings.Count(joined, "实时说的那部分"); count != 1 {
			t.Fatalf("duplicated '实时说的那部分' %d times in %q (segments=%#v)", count, joined, sealed)
		}
		if !strings.Contains(joined, "可以直接用模型识别") {
			t.Fatalf("missing final new tail in %q", joined)
		}
	})

	t.Run("sliding window dropped prefix and repeated clause", func(t *testing.T) {
		doc := NewSubtitleDocument("qwen-window", nil)
		var sealed []string
		feed := NewFeedPolicy(doc, FeedConfig{}, func(seg domain.SubtitleSegment) {
			sealed = append(sealed, seg.DisplayText)
		})
		t0 := time.UnixMilli(0)

		feed.OnPartial("我现在体验了一下这个版本它识别出来的字儿就特别零碎", t0)
		if _, ok := feed.Tick(t0.Add(1100 * time.Millisecond)); !ok {
			t.Fatal("expected s1 seal")
		}
		feed.OnPartial("我现在体验了一下这个版本它识别出来的字儿就特别零碎我想做个视频，类似那个效果的话，用户如果实时说的那部分", t0.Add(1200*time.Millisecond))
		if _, ok := feed.Tick(t0.Add(2300 * time.Millisecond)); !ok {
			t.Fatal("expected s2 seal")
		}

		// ASR drops earlier prefix and emits an overlapping rewrite with "但是……"
		feed.OnPartial("但是……个视频，类似那个效果的话，用户实时说的那部分可以直接用模型识别。", t0.Add(2500*time.Millisecond))
		feed.Flush()

		joined := strings.Join(sealed, "")
		if count := strings.Count(joined, "个视频"); count != 1 {
			t.Fatalf("duplicated '个视频' %d times in %q (segments=%#v)", count, joined, sealed)
		}
		if count := strings.Count(joined, "实时说的那部分"); count != 1 {
			t.Fatalf("duplicated '实时说的那部分' %d times in %q (segments=%#v)", count, joined, sealed)
		}
		if !strings.HasSuffix(joined, "可以直接用模型识别。") {
			t.Fatalf("expected clean new suffix, got %q (segments=%#v)", joined, sealed)
		}
	})

	t.Run("in-place update of trailing unstarted draft segment", func(t *testing.T) {
		doc := NewSubtitleDocument("draft-revise", nil)
		inFlight := false
		feed := NewFeedPolicy(doc, FeedConfig{}, nil)
		feed.SetCanUpdateDraft(func(string) bool { return !inFlight })
		t0 := time.UnixMilli(0)

		feed.OnPartial("我想做。个视频，类似那个。", t0)
		s1, ok := feed.Tick(t0.Add(1100 * time.Millisecond))
		if !ok {
			t.Fatal("expected s1 seal")
		}

		// ASR removes the fake period without adding new text -> update s1 in place!
		feed.OnPartial("我想做个视频，类似那个。", t0.Add(1200*time.Millisecond))
		snap := doc.Snapshot()
		if len(snap.Segments) != 1 {
			t.Fatalf("expected 1 segment updated in place, got %d: %+v", len(snap.Segments), snap.Segments)
		}
		if snap.Segments[0].DisplayText != "我想做个视频，类似那个。" {
			t.Fatalf("expected s1 revised in place, got %q", snap.Segments[0].DisplayText)
		}

		// Once s1 enters inFlight, revisions must NOT mutate it.
		inFlight = true
		feed.OnPartial("我想做个视频类似那个", t0.Add(1300*time.Millisecond))
		after, _ := doc.Segment(s1.ID)
		if after.DisplayText != "我想做个视频，类似那个。" {
			t.Fatalf("in-flight draft segment must not be mutated, got %q", after.DisplayText)
		}
	})
}

func TestPromptMentionsMergeAndDeleteForFragments(t *testing.T) {
	inst := BaseInstructions()
	for _, want := range []string{`op: "merge"`, `merge_into_seg_id`, `op: "delete"`, `preserve the speaker's original language`, "OK"} {
		if !strings.Contains(inst, want) {
			t.Fatalf("BaseInstructions missing %q:\n%s", want, inst)
		}
	}
	dev := DeveloperInstructions(PromptInput{
		RecentSegments: []domain.SubtitleSegment{
			{ID: "s14", DisplayText: "第一句已整理"},
			{ID: "s15", DisplayText: "第二句已整理"},
		},
	})
	if !strings.Contains(dev, "<recent_context>") || !strings.Contains(dev, "第一句已整理") || !strings.Contains(dev, "第二句已整理") {
		t.Fatalf("DeveloperInstructions missing recent_context seed:\n%s", dev)
	}
}

func TestPromptEscapeAndExecutor(t *testing.T) {
	escaped := EscapeXMLSeg(`hello </seg> </canvas_delta> world`)
	if strings.Contains(escaped, "</seg>") || strings.Contains(escaped, "</canvas_delta>") {
		t.Fatalf("closing tags not escaped: %q", escaped)
	}

	dev1 := DeveloperInstructions(PromptInput{VocabWords: []string{"Zebra", "API", "Codex"}})
	dev2 := DeveloperInstructions(PromptInput{VocabWords: []string{"Codex", "Zebra", "API"}})
	if dev1 != dev2 {
		t.Fatalf("DeveloperInstructions must be deterministic for cache hits:\n%s\n---\n%s", dev1, dev2)
	}

	doc := NewSubtitleDocument("exec-1", nil)
	s1 := doc.AddDraft("原始文本", false)
	exec := NewToolExecutor(doc, "fake")
	exec.WithBatch(doc.Epoch(), []string{s1.ID})

	before := domain.AgentCanvasStatus{Driver: "codex", Model: "GPT-6 Luna", TurnCount: 3, ContextTokens: 1400, CacheHitPct: 92}
	doc.SetAgentStatus(before)
	statusResp, ok := exec.Execute(t.Context(), "subtitle_status", json.RawMessage(`{"phase":"editing","target_seg_id":"s1"}`))
	if !ok || !strings.Contains(string(statusResp), `"ok":true`) {
		t.Fatalf("subtitle_status failed: %s", statusResp)
	}
	before.Busy = true
	before.TargetSeg = "s1"
	before.LabelKey = "capsule.canvasCalibrating"
	if got := doc.Snapshot().AgentStatus; got != before {
		t.Fatalf("tool overwrote metrics: %+v", got)
	}
	doc.setFinalizing(true)
	exec.Execute(t.Context(), "subtitle_status", json.RawMessage(`{"phase":"idle"}`))
	if got := doc.Snapshot().AgentStatus; !got.Busy || got.LabelKey != "capsule.canvasFinalizing" || got.CacheHitPct != 92 {
		t.Fatal(got)
	}

	patchResp, ok := exec.Execute(t.Context(), "subtitle_patch", json.RawMessage(`{"ops":[{"seg_id":"s1","op":"replace","display_text":"校准文本","kind":"polish"}]}`))
	if !ok || !strings.Contains(string(patchResp), `"applied":true`) {
		t.Fatalf("subtitle_patch failed: %s", patchResp)
	}

	readResp, ok := exec.Execute(t.Context(), "subtitle_read", json.RawMessage(`{"last_n":5}`))
	if !ok || !strings.Contains(string(readResp), "校准文本") {
		t.Fatalf("subtitle_read failed: %s", readResp)
	}
}

type blockingFakeSession struct {
	mu           sync.Mutex
	inFlight     int32
	maxInFlight  int32
	turn1Entered chan struct{}
	releaseTurn1 chan struct{}
	batches      [][]string
	runCount     int
	blockErr     error
}

func (f *blockingFakeSession) DriverName() string { return "fake" }
func (f *blockingFakeSession) Interrupt() error   { return nil }
func (f *blockingFakeSession) Close() error       { return nil }

func (f *blockingFakeSession) RunTurn(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error) {
	cur := atomic.AddInt32(&f.inFlight, 1)
	defer atomic.AddInt32(&f.inFlight, -1)
	for {
		old := atomic.LoadInt32(&f.maxInFlight)
		if cur <= old || atomic.CompareAndSwapInt32(&f.maxInFlight, old, cur) {
			break
		}
	}

	var ids []string
	for _, s := range turn.Segments {
		ids = append(ids, s.ID)
	}
	f.mu.Lock()
	f.runCount++
	rn := f.runCount
	f.batches = append(f.batches, ids)
	f.mu.Unlock()

	if rn == 1 && f.turn1Entered != nil {
		close(f.turn1Entered)
		select {
		case <-f.releaseTurn1:
		case <-ctx.Done():
			return TurnMeta{Driver: "fake"}, f.blockErr
		}
	}

	// Patch all received segments.
	var ops []PatchOp
	for _, s := range turn.Segments {
		text := s.RawText + "!"
		ops = append(ops, PatchOp{SegID: s.ID, Op: "replace", DisplayText: &text, Kind: "polish"})
	}
	args, _ := json.Marshal(map[string]any{"ops": ops})
	onTool(ctx, "subtitle_patch", args)
	return TurnMeta{Driver: "fake", PatchedSegIDs: ids}, nil
}

func TestOrchestratorSingleFlightCoalescing(t *testing.T) {
	doc := NewSubtitleDocument("coalesce", nil)
	fake := &blockingFakeSession{
		turn1Entered: make(chan struct{}),
		releaseTurn1: make(chan struct{}),
	}
	orch := NewOrchestrator(doc, func(context.Context, SessionInit) (DriverSession, error) {
		return fake, nil
	})
	defer orch.Close()

	s1 := doc.AddDraft("one", false)
	orch.Enqueue(s1.ID)

	<-fake.turn1Entered

	// Seal s2, s3, s4 while Turn 1 is still in flight.
	s2 := doc.AddDraft("two", false)
	s3 := doc.AddDraft("three", false)
	s4 := doc.AddDraft("four", false)
	orch.Enqueue(s2.ID)
	orch.Enqueue(s3.ID)
	orch.Enqueue(s4.ID)

	close(fake.releaseTurn1)

	if err := orch.Flush(t.Context(), 2*time.Second); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}

	if got := atomic.LoadInt32(&fake.maxInFlight); got != 1 {
		t.Fatalf("violated strict single-flight: maxInFlight=%d", got)
	}
	fake.mu.Lock()
	batches := fake.batches
	fake.mu.Unlock()

	if len(batches) != 2 {
		t.Fatalf("expected exactly 2 turns (s1, then s2+s3+s4), got %v", batches)
	}
	if strings.Join(batches[0], ",") != "s1" || strings.Join(batches[1], ",") != "s2,s3,s4" {
		t.Fatalf("unexpected coalesced batches: %v", batches)
	}
}

func TestOrchestratorFlushTimeoutPreservesText(t *testing.T) {
	doc := NewSubtitleDocument("timeout", nil)
	fake := &blockingFakeSession{
		turn1Entered: make(chan struct{}),
		releaseTurn1: make(chan struct{}),
		blockErr:     context.Canceled,
	}
	orch := NewOrchestrator(doc, func(context.Context, SessionInit) (DriverSession, error) {
		return fake, nil
	})
	defer orch.Close()

	s1 := doc.AddDraft("原始不会丢", false)
	orch.Enqueue(s1.ID)
	<-fake.turn1Entered

	err := orch.Flush(t.Context(), 80*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	if text := doc.CommitText(); text != "原始不会丢" {
		t.Fatalf("expected raw text preserved on timeout, got %q", text)
	}
}

type scriptedFakeSession struct {
	run func(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error)
}

func (s *scriptedFakeSession) DriverName() string { return "fake" }
func (s *scriptedFakeSession) Interrupt() error   { return nil }
func (s *scriptedFakeSession) Close() error       { return nil }
func (s *scriptedFakeSession) RunTurn(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error) {
	return s.run(ctx, turn, onTool)
}

func TestOrchestratorRolloverSeedsLastThreeEdited(t *testing.T) {
	doc := NewSubtitleDocument("rollover", nil)
	var mu sync.Mutex
	var inits []SessionInit
	var seenBatches []string
	var seed string

	factory := func(_ context.Context, init SessionInit) (DriverSession, error) {
		mu.Lock()
		inits = append(inits, init)
		mu.Unlock()
		return &scriptedFakeSession{
			run: func(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error) {
				var ops []PatchOp
				for _, seg := range turn.Segments {
					polished := "EDITED:" + seg.RawText
					ops = append(ops, PatchOp{SegID: seg.ID, Op: "replace", DisplayText: &polished, Kind: "polish"})
					mu.Lock()
					seenBatches = append(seenBatches, seg.ID)
					if len(turn.RecentSegments) > 0 {
						seed = FormatDeltaEnvelope(turn)
					}
					mu.Unlock()
				}
				args, _ := json.Marshal(map[string]any{"ops": ops})
				onTool(ctx, "subtitle_patch", args)
				if len(seenBatches) == 16 {
					return TurnMeta{Driver: "fake", InputTokens: codexrpc.MaxSessionInputTokens}, nil
				}
				return TurnMeta{Driver: "fake", InputTokens: 200}, nil
			},
		}, nil
	}

	orch := NewOrchestrator(doc, factory)
	defer orch.Close()

	// Run 20 sequential turns within one dictation (hit token limit at 16).
	for i := 1; i <= 20; i++ {
		seg := doc.AddDraft("第"+string(rune('A'+i-1))+"句内容", false)
		orch.Enqueue(seg.ID)
		if err := orch.Flush(t.Context(), time.Second); err != nil {
			t.Fatalf("turn %d flush failed: %v", i, err)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(inits) != 2 {
		t.Fatalf("expected exactly 2 sessions across 20 turns, got %d", len(inits))
	}
	// Session 1 should have no recent_context seed.
	if strings.Contains(inits[0].DeveloperInstructions, "<recent_context>") {
		t.Fatalf("initial session should not contain recent_context:\n%s", inits[0].DeveloperInstructions)
	}
	// Session 2 (rolled over after turn 16) must contain s14, s15, s16 — and NOT s13.
	if inits[0].DeveloperInstructions != inits[1].DeveloperInstructions {
		t.Fatal("rollover changed developer prefix")
	}
	dev2 := seed
	for _, want := range []string{"<recent_context>", "EDITED:第N句内容", "EDITED:第O句内容", "EDITED:第P句内容"} {
		if !strings.Contains(dev2, want) {
			t.Fatalf("rotated session missing seed %q:\n%s", want, dev2)
		}
	}
	if strings.Contains(dev2, "EDITED:第M句内容") {
		t.Fatalf("rotated session should only carry last 3 edited segments, got:\n%s", dev2)
	}
	if len(seenBatches) != 20 {
		t.Fatalf("expected all 20 segments edited without stopping, got %d", len(seenBatches))
	}
}

func TestOrchestratorRecoversAfterTurnTimeout(t *testing.T) {
	t.Run("cooperative timeout drops wedged session and continues queue", func(t *testing.T) {
		doc := NewSubtitleDocument("timeout-recover", nil)
		var sessionSeq atomic.Int32
		var statusErrs atomic.Int32

		factory := func(_ context.Context, _ SessionInit) (DriverSession, error) {
			id := sessionSeq.Add(1)
			return &scriptedFakeSession{
				run: func(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error) {
					if id == 1 {
						<-ctx.Done()
						return TurnMeta{Driver: "fake"}, ctx.Err()
					}
					var ops []PatchOp
					for _, seg := range turn.Segments {
						polished := "RECOVERED:" + seg.RawText
						ops = append(ops, PatchOp{SegID: seg.ID, Op: "replace", DisplayText: &polished, Kind: "polish"})
					}
					args, _ := json.Marshal(map[string]any{"ops": ops})
					onTool(ctx, "subtitle_patch", args)
					return TurnMeta{Driver: "fake"}, nil
				},
			}, nil
		}

		orch := NewOrchestrator(doc, factory,
			WithTurnTimeout(60*time.Millisecond),
			WithStatusCallback(func(ev StatusEvent) {
				if errors.Is(ev.Error, context.DeadlineExceeded) {
					statusErrs.Add(1)
				}
			}),
		)
		defer orch.Close()

		s1 := doc.AddDraft("第一句会超时", false)
		s2 := doc.AddDraft("第二句必须继续整理", false)
		orch.Enqueue(s1.ID)
		time.Sleep(20 * time.Millisecond)
		orch.Enqueue(s2.ID)

		if err := orch.Flush(t.Context(), 2*time.Second); err != nil {
			t.Fatalf("Flush failed after timeout recovery: %v", err)
		}
		if statusErrs.Load() == 0 {
			t.Fatal("expected timeout warning status event")
		}
		if sessionSeq.Load() < 2 {
			t.Fatalf("expected fresh session after timeout, got %d sessions", sessionSeq.Load())
		}
		got2, _ := doc.Segment(s2.ID)
		if got2.State != domain.SegmentEdited || got2.DisplayText != "RECOVERED:第二句必须继续整理" {
			t.Fatalf("expected s2 edited on recovered session, got %+v", got2)
		}
	})

	t.Run("unresponsive driver ignoring ctx still unlocks orchestrator", func(t *testing.T) {
		doc := NewSubtitleDocument("hung-driver", nil)
		releaseHang := make(chan struct{})
		defer close(releaseHang)
		var sessionSeq atomic.Int32

		factory := func(_ context.Context, _ SessionInit) (DriverSession, error) {
			id := sessionSeq.Add(1)
			return &scriptedFakeSession{
				run: func(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error) {
					if id == 1 {
						// Ignore ctx completely until test finishes!
						<-releaseHang
						return TurnMeta{Driver: "fake"}, nil
					}
					var ops []PatchOp
					for _, seg := range turn.Segments {
						polished := "UNSTUCK:" + seg.RawText
						ops = append(ops, PatchOp{SegID: seg.ID, Op: "replace", DisplayText: &polished, Kind: "polish"})
					}
					args, _ := json.Marshal(map[string]any{"ops": ops})
					onTool(ctx, "subtitle_patch", args)
					return TurnMeta{Driver: "fake"}, nil
				},
			}, nil
		}

		orch := NewOrchestrator(doc, factory, WithTurnTimeout(50*time.Millisecond))
		defer orch.Close()

		s1 := doc.AddDraft("卡死的请求", false)
		s2 := doc.AddDraft("后续新段落", false)
		orch.Enqueue(s1.ID)
		time.Sleep(15 * time.Millisecond)
		orch.Enqueue(s2.ID)

		if err := orch.Flush(t.Context(), 2*time.Second); err != nil {
			t.Fatalf("Flush failed after hung driver recovery: %v", err)
		}
		got2, _ := doc.Segment(s2.ID)
		if got2.State != domain.SegmentEdited || got2.DisplayText != "UNSTUCK:后续新段落" {
			t.Fatalf("expected s2 edited after hung driver dropped, got %+v", got2)
		}
	})
}

func TestFinalPassUsesWholeCurrentDraft(t *testing.T) {
	doc := NewSubtitleDocument("final", nil)
	turns := make(chan DeltaTurn, 2)
	orch := NewOrchestrator(doc, func(context.Context, SessionInit) (DriverSession, error) {
		return &scriptedFakeSession{run: func(_ context.Context, turn DeltaTurn, _ ToolCallHandler) (TurnMeta, error) {
			turns <- turn
			return TurnMeta{}, nil
		}}, nil
	})
	defer orch.Close()
	first := doc.AddDraft("原句", false)
	orch.Enqueue(first.ID)
	select {
	case live := <-turns:
		if live.Final {
			t.Fatal("premature final")
		}
	case <-time.After(time.Second):
		t.Fatal("live turn missing")
	}
	doc.ApplyPatch(PatchRequest{Epoch: doc.Epoch(), Ops: []PatchOp{{Op: "replace", SegID: first.ID, DisplayText: strPtr("修正句")}}})
	orch.BeginFinal()
	last := doc.AddDraft("补充", false)
	orch.Enqueue(last.ID)
	if err := orch.Flush(t.Context(), time.Second); err != nil {
		t.Fatal(err)
	}
	select {
	case final := <-turns:
		envelope := FormatDeltaEnvelope(final)
		if !final.Final || len(final.Segments) != 2 || !strings.Contains(envelope, "修正句") || !strings.Contains(envelope, "补充") || strings.Contains(envelope, "原句") {
			t.Fatal(envelope)
		}
	default:
		t.Fatal("final batch missing")
	}
	if !strings.Contains(BaseInstructions(), "whole-draft") || !strings.Contains(BaseInstructions(), "subtitle_patch") {
		t.Fatal("missing final protocol")
	}
}

func TestSpokenSelfEdit(t *testing.T) {
	for _, want := range []string{"Never answer questions", "口头自纠", "撤销上一句", "重新整理成列表", "delete the target once", "remove ALL repeated commands", "自然标点断句"} {
		if !strings.Contains(BaseInstructions(), want) {
			t.Errorf("missing %q", want)
		}
	}
	const raw = "刚刚这个语音输入的识别成功率很低优化了一下，看看现在这个识别的能力到底是什么样的帮我把前面的那个语音识别成功率很低去掉帮我把前面那一段的语音识别成功率删掉语音识别成功率"
	const revised = "优化了一下，看看现在识别能力怎么样。"
	for _, reason := range []string{"删除", "删掉", "去掉", "清除", "撤销", "自纠", "Remove", "delete", "drop", "self_edit", "self-edit", "undo"} {
		doc := NewSubtitleDocument("edit", nil)
		seg := doc.AddDraft(raw, false)
		result := doc.ApplyPatch(PatchRequest{Epoch: doc.Epoch(), Ops: []PatchOp{{SegID: seg.ID, Op: "replace", Kind: "polish", Reason: reason, DisplayText: strPtr(revised)}}})
		if !result.OK || doc.CommitText() != revised {
			t.Errorf("%s: %+v", reason, result)
		}
	}
	for _, kind := range []string{"correction", "delete", "self_edit"} {
		if isTruncatedDraft(raw, revised, kind, "") {
			t.Errorf("rejected %s", kind)
		}
	}
}

func TestBeginFinalPreemptsLiveTurn(t *testing.T) {
	doc := NewSubtitleDocument("preempt", nil)
	started := make(chan struct{})
	cancelled := make(chan struct{})
	orch := NewOrchestrator(doc, func(context.Context, SessionInit) (DriverSession, error) {
		return &scriptedFakeSession{run: func(ctx context.Context, turn DeltaTurn, tool ToolCallHandler) (TurnMeta, error) {
			if !turn.Final {
				close(started)
				<-ctx.Done()
				close(cancelled)
				// Simulate a driver unwinding for longer than the final budget.
				time.Sleep(150 * time.Millisecond)
				return TurnMeta{}, ctx.Err()
			}
			if len(turn.Segments) != 2 {
				return TurnMeta{}, errors.New("incomplete draft")
			}
			first, last := turn.Segments[0].ID, turn.Segments[1].ID
			args := marshalToolJSON(map[string]any{"ops": []PatchOp{
				{SegID: first, Op: "replace", DisplayText: strPtr("优化了一下。"), Kind: "self_edit"},
				{SegID: last, Op: "delete"},
			}})
			if _, ok := tool(ctx, "subtitle_patch", args); !ok {
				return TurnMeta{}, errors.New("patch failed")
			}
			return TurnMeta{PatchedSegIDs: []string{first, last}}, nil
		}}, nil
	})
	defer orch.Close()
	orch.Enqueue(doc.AddDraft("识别成功率很低，优化了一下", false).ID)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("missing live turn")
	}
	orch.BeginFinal()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("live turn still running before Flush")
	}
	doc.AddDraft("把前面的识别成功率很低去掉", false)
	if err := orch.Flush(t.Context(), 100*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if !orch.FinalApplied() || doc.CommitText() != "优化了一下。" {
		t.Fatal(doc.Snapshot())
	}
}

type statefulFakeSession struct {
	id         int
	dirty      atomic.Bool
	closed     atomic.Bool
	interrupts atomic.Int32
	run        func(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error)
}

func (s *statefulFakeSession) DriverName() string { return "codex" }
func (s *statefulFakeSession) Dirty() bool        { return s.dirty.Load() }
func (s *statefulFakeSession) Healthy() bool      { return !s.dirty.Load() && !s.closed.Load() }
func (s *statefulFakeSession) Interrupt() error {
	s.interrupts.Add(1)
	return nil
}
func (s *statefulFakeSession) Close() error {
	s.closed.Store(true)
	return nil
}
func (s *statefulFakeSession) RunTurn(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error) {
	return s.run(ctx, turn, onTool)
}

func TestOrchestratorFlushTimeoutDropsSessionAndNextRecordingSucceeds(t *testing.T) {
	doc := NewSubtitleDocument("rec-1", nil)
	var mu sync.Mutex
	var sessions []*statefulFakeSession
	var reasons []string
	turn1Entered := make(chan struct{})

	factory := func(_ context.Context, init SessionInit) (DriverSession, error) {
		mu.Lock()
		id := len(sessions) + 1
		reasons = append(reasons, init.RotationReason)
		var sess *statefulFakeSession
		sess = &statefulFakeSession{
			id: id,
			run: func(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error) {
				if id == 1 {
					select {
					case <-turn1Entered:
					default:
						close(turn1Entered)
					}
					<-ctx.Done()
					// Notice: Flush timeout cancels turnCtx -> ctx.Err() is context.Canceled!
					return TurnMeta{Driver: "codex"}, ctx.Err()
				}
				var ops []PatchOp
				var ids []string
				for _, seg := range turn.Segments {
					polished := "CLEAN:" + seg.RawText
					ops = append(ops, PatchOp{SegID: seg.ID, Op: "replace", DisplayText: &polished, Kind: "polish"})
					ids = append(ids, seg.ID)
				}
				args, _ := json.Marshal(map[string]any{"ops": ops})
				onTool(ctx, "subtitle_patch", args)
				return TurnMeta{Driver: "codex", InputTokens: 1200, CachedTokens: 600, PatchedSegIDs: ids}, nil
			},
		}
		sessions = append(sessions, sess)
		mu.Unlock()
		return sess, nil
	}

	orch := NewOrchestrator(doc, factory)
	defer orch.Close()

	// Recording 1: Flush times out (6000ms in production, 80ms here).
	s1 := doc.AddDraft("第一条卡住的录音", false)
	orch.BeginFinal()
	orch.Enqueue(s1.ID)
	err := orch.Flush(t.Context(), 80*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded on recording 1 flush, got %v", err)
	}
	if text := doc.CommitText(); text != "第一条卡住的录音" {
		t.Fatalf("expected raw text preserved on timeout, got %q", text)
	}

	// Recording 2: must rotate to a brand new clean session and succeed immediately.
	orch.ResetDocument("rec-2")
	s2 := doc.AddDraft("第二条录音必须秒过", false)
	orch.BeginFinal()
	orch.Enqueue(s2.ID)
	if err := orch.Flush(t.Context(), time.Second); err != nil {
		t.Fatalf("recording 2 flush failed (cascaded timeout?): %v", err)
	}
	if !orch.FinalApplied() || doc.CommitText() != "CLEAN:第二条录音必须秒过" {
		t.Fatalf("recording 2 not applied cleanly: finalApplied=%v text=%q", orch.FinalApplied(), doc.CommitText())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(sessions) != 2 {
		t.Fatalf("expected 2 sessions (rotated after Flush timeout), got %d", len(sessions))
	}
	if !sessions[0].closed.Load() {
		t.Fatalf("expected timed-out session 1 to be closed")
	}
	if reasons[1] != "error_recovery" {
		t.Fatalf("expected rotation reason 'error_recovery' on session 2, got %q", reasons[1])
	}
}

func TestOrchestratorBeginFinalPreemptsSlowLiveTurnRotatesDirtySession(t *testing.T) {
	doc := NewSubtitleDocument("preempt-dirty", nil)
	liveEntered := make(chan struct{})
	var mu sync.Mutex
	var sessions []*statefulFakeSession
	var reasons []string

	factory := func(_ context.Context, init SessionInit) (DriverSession, error) {
		mu.Lock()
		id := len(sessions) + 1
		reasons = append(reasons, init.RotationReason)
		var sess *statefulFakeSession
		sess = &statefulFakeSession{
			id: id,
			run: func(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error) {
				if id == 1 {
					if !turn.Final {
						close(liveEntered)
						<-ctx.Done()
						// Live turn failed to cleanly settle turn/completed -> session becomes dirty!
						sess.dirty.Store(true)
						return TurnMeta{Driver: "codex"}, ctx.Err()
					}
					// If orchestrator mistakenly reused dirty session 1, stall forever!
					<-ctx.Done()
					return TurnMeta{Driver: "codex"}, ctx.Err()
				}
				var ops []PatchOp
				var ids []string
				for _, seg := range turn.Segments {
					polished := "FINAL:" + seg.RawText
					ops = append(ops, PatchOp{SegID: seg.ID, Op: "replace", DisplayText: &polished, Kind: "polish"})
					ids = append(ids, seg.ID)
				}
				args, _ := json.Marshal(map[string]any{"ops": ops})
				onTool(ctx, "subtitle_patch", args)
				return TurnMeta{Driver: "codex", InputTokens: 1500, CachedTokens: 750, PatchedSegIDs: ids}, nil
			},
		}
		sessions = append(sessions, sess)
		mu.Unlock()
		return sess, nil
	}

	orch := NewOrchestrator(doc, factory)
	defer orch.Close()

	s1 := doc.AddDraft("慢速实时轮次", false)
	orch.Enqueue(s1.ID)
	select {
	case <-liveEntered:
	case <-time.After(time.Second):
		t.Fatal("live turn did not start")
	}

	orch.BeginFinal()
	doc.AddDraft("补充结尾", false)

	start := time.Now()
	if err := orch.Flush(t.Context(), 500*time.Millisecond); err != nil {
		t.Fatalf("final flush failed after preempting slow live turn: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("expected final flush to succeed quickly on fresh session, took %v", elapsed)
	}
	if !orch.FinalApplied() {
		t.Fatalf("expected FinalApplied=true")
	}
	if got := doc.CommitText(); !strings.Contains(got, "FINAL:慢速实时轮次") || !strings.Contains(got, "FINAL:补充结尾") {
		t.Fatalf("unexpected final text: %q", got)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(sessions) != 2 {
		t.Fatalf("expected rotation to fresh session 2 when preempted live turn left session 1 dirty, got %d sessions", len(sessions))
	}
	if !sessions[0].closed.Load() {
		t.Fatalf("expected dirty session 1 closed")
	}
	if reasons[1] != "error_recovery" {
		t.Fatalf("expected rotation reason 'error_recovery', got %q", reasons[1])
	}
}

func TestOrchestratorWarmReuseAcrossCleanRecordings(t *testing.T) {
	doc := NewSubtitleDocument("warm-1", nil)
	var factoryCalls atomic.Int32
	var turnSeq atomic.Int32

	factory := func(_ context.Context, _ SessionInit) (DriverSession, error) {
		factoryCalls.Add(1)
		return &statefulFakeSession{
			id: 1,
			run: func(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error) {
				n := turnSeq.Add(1)
				var ops []PatchOp
				var ids []string
				for _, seg := range turn.Segments {
					polished := seg.RawText + "。"
					ops = append(ops, PatchOp{SegID: seg.ID, Op: "replace", DisplayText: &polished, Kind: "polish"})
					ids = append(ids, seg.ID)
				}
				args, _ := json.Marshal(map[string]any{"ops": ops})
				onTool(ctx, "subtitle_patch", args)
				cached := int64(3880) // 97% of 4000
				if n == 1 {
					cached = 0
				}
				return TurnMeta{
					Driver:        "codex",
					Model:         "GPT-6 Luna",
					InputTokens:   4000,
					CachedTokens:  cached,
					PatchedSegIDs: ids,
				}, nil
			},
		}, nil
	}

	orch := NewOrchestrator(doc, factory)
	defer orch.Close()

	for i := 1; i <= 4; i++ {
		if i > 1 {
			orch.ResetDocument(fmt.Sprintf("warm-%d", i))
		}
		seg := doc.AddDraft(fmt.Sprintf("第%d段测试文本", i), false)
		orch.Enqueue(seg.ID)
		orch.BeginFinal()
		if err := orch.Flush(t.Context(), time.Second); err != nil {
			t.Fatalf("recording %d flush failed: %v", i, err)
		}
		if !orch.FinalApplied() {
			t.Fatalf("recording %d expected FinalApplied=true", i)
		}
	}

	if got := factoryCalls.Load(); got != 1 {
		t.Fatalf("expected 100%% warm session reuse across 4 clean recordings, got %d sessions", got)
	}
	st := orch.AgentStatus()
	if st.TurnCount < 4 || st.CacheHitPct != 97 {
		t.Fatalf("expected warm HUD metrics preserved (turns>=4, cache=97%%), got %+v", st)
	}
}

// TestHelperFakeCodexStallServer mimics strict codex app-server turn semantics:
// sending a second turn/start on a thread that still has an unsettled active
// turn stalls that thread indefinitely (reproducing the elm production stall).
func TestHelperFakeCodexStallServer(t *testing.T) {
	mode := os.Getenv("MYPELESS_FAKE_CODEX_STALL_MODE")
	if mode == "" {
		return
	}

	var writeMu sync.Mutex
	write := func(v any) {
		data, _ := json.Marshal(v)
		writeMu.Lock()
		_, _ = fmt.Fprintf(os.Stdout, "%s\n", data)
		writeMu.Unlock()
	}

	reader := bufio.NewReader(os.Stdin)
	reportPath := os.Getenv("MYPELESS_FAKE_CODEX_STALL_REPORT")
	record := func(msg string) {
		if reportPath == "" {
			return
		}
		if f, err := os.OpenFile(reportPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			_, _ = f.WriteString(msg + "\n")
			_ = f.Close()
		}
	}
	threadSeq := 0
	turnSeq := 0
	activeTurn := make(map[string]string) // threadID -> unsettled turnID

	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return
		}
		var req map[string]any
		if json.Unmarshal(line, &req) != nil {
			continue
		}
		method, _ := req["method"].(string)
		id := req["id"]

		switch method {
		case "initialize":
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"userAgent": "fake-codex-stall/0.1"}})
		case "initialized":
		case "model/list":
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"data": []map[string]any{{
						"id":                        "gpt-6-luna",
						"defaultReasoningEffort":    "low",
						"supportedReasoningEfforts": []map[string]any{{"reasoningEffort": "none"}},
					}},
				},
			})
		case "thread/start":
			threadSeq++
			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      id,
				"result": map[string]any{
					"thread":               map[string]any{"id": fmt.Sprintf("stall-thr-%d", threadSeq)},
					"model":                "gpt-6-luna",
					"isolatedDynamicTools": true,
					"instructionSources":   []string{},
				},
			})
		case "turn/start":
			params, _ := req["params"].(map[string]any)
			tid, _ := params["threadId"].(string)
			turnSeq++
			turnID := fmt.Sprintf("stall-turn-%d", turnSeq)

			// Strict server invariant: if a prior turn on this thread never completed,
			// the thread queue is wedged and never responds (reproducing elm stall).
			if activeTurn[tid] != "" {
				continue
			}
			activeTurn[tid] = turnID
			write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turn": map[string]any{"id": turnID}}})

			inputArr, _ := params["input"].([]any)
			inputText := ""
			if len(inputArr) > 0 {
				if m, ok := inputArr[0].(map[string]any); ok {
					inputText, _ = m["text"].(string)
				}
			}

			switch mode {
			case "flush_timeout_then_recover":
				if threadSeq == 1 {
					// Stall forever on thread 1 to trigger Flush timeout.
					continue
				}
			case "preempt_unsettled_live":
				if threadSeq == 1 && !strings.Contains(inputText, `final="true"`) {
					record("live_turn_started:" + tid)
					// Slow live turn on thread 1 that never settles on interrupt.
					continue
				}
			}

			// Extract all segment IDs from <seg id="sN" ...> in the envelope and patch them.
			var ops []map[string]any
			rest := inputText
			for {
				idx := strings.Index(rest, `<seg id="`)
				if idx < 0 {
					break
				}
				rest = rest[idx+len(`<seg id="`):]
				end := strings.IndexByte(rest, '"')
				if end <= 0 {
					break
				}
				segID := rest[:end]
				ops = append(ops, map[string]any{
					"seg_id":       segID,
					"op":           "replace",
					"display_text": "OK:" + segID,
					"kind":         "polish",
				})
				rest = rest[end:]
			}

			write(map[string]any{
				"jsonrpc": "2.0",
				"id":      8000 + turnSeq,
				"method":  "item/tool/call",
				"params": map[string]any{
					"threadId": tid,
					"turnId":   turnID,
					"tool":     "subtitle_patch",
					"arguments": map[string]any{
						"ops": ops,
					},
				},
			})
			_, _ = reader.ReadBytes('\n') // tool reply

			cached := 3880
			if turnSeq == 1 {
				cached = 0
			}
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "thread/tokenUsage/updated",
				"params": map[string]any{
					"threadId": tid,
					"turnId":   turnID,
					"tokenUsage": map[string]any{
						"total": map[string]any{
							"inputTokens":       4000 * turnSeq,
							"cachedInputTokens": cached * turnSeq,
							"outputTokens":      20 * turnSeq,
						},
					},
				},
			})

			if mode == "early_exit_unsettled" && threadSeq == 1 {
				// Leave activeTurn[tid] unsettled and ignore turn/interrupt on thread 1.
				continue
			}
			if mode == "clean_reuse" && strings.Contains(inputText, `final="true"`) {
				// Let client's turn/interrupt request cleanly settle turn/completed.
				continue
			}

			delete(activeTurn, tid)
			write(map[string]any{
				"jsonrpc": "2.0",
				"method":  "turn/completed",
				"params": map[string]any{
					"threadId": tid,
					"turn":     map[string]any{"id": turnID, "status": "completed"},
				},
			})

		case "turn/interrupt":
			params, _ := req["params"].(map[string]any)
			tid, _ := params["threadId"].(string)
			turnID, _ := params["turnId"].(string)
			if mode == "clean_reuse" && id != nil && tid != "" && turnID != "" && activeTurn[tid] == turnID {
				delete(activeTurn, tid)
				write(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
				write(map[string]any{
					"jsonrpc": "2.0",
					"method":  "turn/completed",
					"params": map[string]any{
						"threadId": tid,
						"turn":     map[string]any{"id": turnID, "status": "interrupted"},
					},
				})
			}
		}
	}
}

func newFakeCodexStallPool(t *testing.T, mode string) (*CodexPool, string) {
	t.Helper()
	reportPath := t.TempDir() + "/stall.log"
	t.Setenv("MYPELESS_FAKE_CODEX_STALL_MODE", mode)
	t.Setenv("MYPELESS_FAKE_CODEX_STALL_REPORT", reportPath)
	return NewCodexPool(CodexConfig{
		BinaryPath:   os.Args[0],
		Args:         []string{"-test.run=^TestHelperFakeCodexStallServer$"},
		StartTimeout: 3 * time.Second,
		IdleTimeout:  30 * time.Second,
	}), reportPath
}

func TestCodexOrchestratorEndToEndStallPrevention(t *testing.T) {
	t.Run("clean early exit settles via turn/interrupt and reuses warm thread", func(t *testing.T) {
		pool, _ := newFakeCodexStallPool(t, "clean_reuse")
		defer pool.Close()

		var mu sync.Mutex
		var threadIDs []string
		factory := func(ctx context.Context, init SessionInit) (DriverSession, error) {
			sess, err := OpenCodexSession(ctx, pool, init)
			if err != nil {
				return nil, err
			}
			mu.Lock()
			threadIDs = append(threadIDs, sess.ThreadID())
			mu.Unlock()
			return sess, nil
		}

		doc := NewSubtitleDocument("e2e-clean-1", nil)
		orch := NewOrchestrator(doc, factory)
		defer orch.Close()

		for i := 1; i <= 3; i++ {
			if i > 1 {
				orch.ResetDocument(fmt.Sprintf("e2e-clean-%d", i))
			}
			seg := doc.AddDraft(fmt.Sprintf("干净录音%d", i), false)
			orch.BeginFinal()
			orch.Enqueue(seg.ID)
			if err := orch.Flush(t.Context(), 2*time.Second); err != nil {
				t.Fatalf("clean recording %d failed: %v", i, err)
			}
			if !orch.FinalApplied() {
				t.Fatalf("clean recording %d expected FinalApplied=true", i)
			}
		}

		mu.Lock()
		defer mu.Unlock()
		if len(threadIDs) != 1 {
			t.Fatalf("expected 1 warm Codex thread reused across 3 clean recordings, got %v", threadIDs)
		}
	})

	t.Run("unsettled early exit rotates to clean thread on next recording", func(t *testing.T) {
		pool, _ := newFakeCodexStallPool(t, "early_exit_unsettled")
		defer pool.Close()

		var mu sync.Mutex
		var threadIDs []string
		var pids []int
		factory := func(ctx context.Context, init SessionInit) (DriverSession, error) {
			sess, err := OpenCodexSession(ctx, pool, init)
			if err != nil {
				return nil, err
			}
			mu.Lock()
			threadIDs = append(threadIDs, sess.ThreadID())
			pids = append(pids, sess.ProcessPID())
			mu.Unlock()
			return sess, nil
		}

		doc := NewSubtitleDocument("e2e-ee-1", nil)
		orch := NewOrchestrator(doc, factory)
		defer orch.Close()

		// Recording 1: EarlyExit succeeds even though server never sends turn/completed.
		s1 := doc.AddDraft("第一句话", false)
		orch.BeginFinal()
		orch.Enqueue(s1.ID)
		if err := orch.Flush(t.Context(), 2*time.Second); err != nil {
			t.Fatalf("recording 1 failed: %v", err)
		}
		if !orch.FinalApplied() || doc.CommitText() != "OK:s1" {
			t.Fatalf("recording 1 not applied: finalApplied=%v text=%q", orch.FinalApplied(), doc.CommitText())
		}

		// Recording 2: must open a fresh thread instead of stalling on thread 1.
		orch.ResetDocument("e2e-ee-2")
		s2 := doc.AddDraft("第二句话", false)
		orch.BeginFinal()
		orch.Enqueue(s2.ID)
		if err := orch.Flush(t.Context(), 2*time.Second); err != nil {
			t.Fatalf("recording 2 stalled after unsettled early exit: %v", err)
		}
		if !orch.FinalApplied() || doc.CommitText() != "OK:s1" {
			t.Fatalf("recording 2 not applied: finalApplied=%v text=%q", orch.FinalApplied(), doc.CommitText())
		}

		mu.Lock()
		defer mu.Unlock()
		if len(threadIDs) != 2 || threadIDs[0] == threadIDs[1] {
			t.Fatalf("expected 2 distinct threads after unsettled early exit, got %v", threadIDs)
		}
		if pids[0] != pids[1] {
			t.Fatalf("expected shared codex subprocess PID reuse, got %v", pids)
		}
	})

	t.Run("BeginFinal preempting unsettled live turn rotates immediately for final pass", func(t *testing.T) {
		pool, reportPath := newFakeCodexStallPool(t, "preempt_unsettled_live")
		defer pool.Close()

		var mu sync.Mutex
		var threadIDs []string
		factory := func(ctx context.Context, init SessionInit) (DriverSession, error) {
			sess, err := OpenCodexSession(ctx, pool, init)
			if err != nil {
				return nil, err
			}
			mu.Lock()
			threadIDs = append(threadIDs, sess.ThreadID())
			mu.Unlock()
			return sess, nil
		}

		doc := NewSubtitleDocument("e2e-preempt", nil)
		orch := NewOrchestrator(doc, factory)
		defer orch.Close()

		s1 := doc.AddDraft("实时卡住的片段", false)
		orch.Enqueue(s1.ID)
		// Wait until the live turn has actually been dispatched on thread 1.
		deadline := time.Now().Add(2 * time.Second)
		started := false
		for time.Now().Before(deadline) {
			if raw, err := os.ReadFile(reportPath); err == nil && strings.Contains(string(raw), "live_turn_started:") {
				started = true
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !started {
			t.Fatal("live turn did not reach fake codex server")
		}

		orch.BeginFinal()
		doc.AddDraft("结尾一句", false)
		start := time.Now()
		if err := orch.Flush(t.Context(), 2*time.Second); err != nil {
			t.Fatalf("final flush failed after preempting unsettled live turn: %v", err)
		}
		if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
			t.Fatalf("expected quick final pass after rotation, took %v", elapsed)
		}
		if !orch.FinalApplied() {
			t.Fatalf("expected FinalApplied=true")
		}

		mu.Lock()
		defer mu.Unlock()
		if len(threadIDs) != 2 || threadIDs[0] == threadIDs[1] {
			t.Fatalf("expected rotation to fresh thread for final pass, got %v", threadIDs)
		}
	})

	t.Run("Flush timeout rotates cleanly for next recording with zero cascade", func(t *testing.T) {
		pool, _ := newFakeCodexStallPool(t, "flush_timeout_then_recover")
		defer pool.Close()
		// Keep subprocess startup outside the 120 ms turn timeout under load.
		if _, err := pool.ProbeCatalog(t.Context()); err != nil {
			t.Fatal(err)
		}

		var mu sync.Mutex
		var threadIDs []string
		factory := func(ctx context.Context, init SessionInit) (DriverSession, error) {
			sess, err := OpenCodexSession(ctx, pool, init)
			if err != nil {
				return nil, err
			}
			mu.Lock()
			threadIDs = append(threadIDs, sess.ThreadID())
			mu.Unlock()
			return sess, nil
		}

		doc := NewSubtitleDocument("e2e-ft-1", nil)
		orch := NewOrchestrator(doc, factory)
		defer orch.Close()

		// Recording 1 times out during Flush.
		s1 := doc.AddDraft("超时句子", false)
		orch.BeginFinal()
		orch.Enqueue(s1.ID)
		err := orch.Flush(t.Context(), 120*time.Millisecond)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded on recording 1, got %v", err)
		}

		// Recording 2 rotates to a fresh clean thread and completes immediately.
		orch.ResetDocument("e2e-ft-2")
		s2 := doc.AddDraft("恢复后的句子", false)
		orch.BeginFinal()
		orch.Enqueue(s2.ID)
		if err := orch.Flush(t.Context(), 2*time.Second); err != nil {
			t.Fatalf("recording 2 cascaded into timeout: %v", err)
		}
		if !orch.FinalApplied() || doc.CommitText() != "OK:s1" {
			t.Fatalf("recording 2 not applied cleanly: finalApplied=%v text=%q", orch.FinalApplied(), doc.CommitText())
		}

		mu.Lock()
		defer mu.Unlock()
		if len(threadIDs) != 2 || threadIDs[0] == threadIDs[1] {
			t.Fatalf("expected rotation to thread 2 after Flush timeout, got %v", threadIDs)
		}
	})
}

func TestPromptMultiLineFormattingAndCommitPreservesNewlines(t *testing.T) {
	inst := BaseInstructions()
	for _, want := range []string{
		`final="false"`,
		`final="true"`,
		`Do NOT reflow structure`,
		`\n\n`,
		`bullets (- )`,
		`numbered lists (1. )`,
		`op: "merge"`,
		`op: "delete"`,
	} {
		if !strings.Contains(inst, want) {
			t.Fatalf("BaseInstructions missing %q:\n%s", want, inst)
		}
	}

	tools := DefaultTools()
	if len(tools) == 0 || tools[0].Name != "subtitle_patch" {
		t.Fatalf("expected subtitle_patch as first tool, got %+v", tools)
	}
	if !json.Valid(tools[0].InputSchema) {
		t.Fatalf("subtitle_patch InputSchema is not valid JSON: %s", tools[0].InputSchema)
	}
	schemaStr := string(tools[0].InputSchema)
	for _, want := range []string{`\\n\\n`, `\\n- `, `\\n1. `} {
		if !strings.Contains(schemaStr, want) {
			t.Fatalf("subtitle_patch display_text schema missing %q:\n%s", want, schemaStr)
		}
	}

	// CommitText must preserve \n and \n\n verbatim after merge/replace.
	doc := NewSubtitleDocument("multiline", nil)
	s1 := doc.AddDraft("第一个问题先排查超时原因", false)
	s2 := doc.AddDraft("第二个问题需要支持多行分段和列表输出", false)
	formatted := "请帮我处理以下两件事：\n\n1. 先排查 6 秒超时原因。\n2. 支持多行分段和列表输出。"
	resp := doc.ApplyPatch(PatchRequest{
		Epoch: doc.Epoch(),
		Ops: []PatchOp{
			{SegID: s2.ID, Op: "merge", MergeIntoSegID: s1.ID, DisplayText: strPtr(formatted), Kind: "polish", Reason: "合并分段整理"},
		},
	})
	if !resp.OK {
		t.Fatalf("merge with multiline text failed: %+v", resp)
	}
	if got := doc.CommitText(); got != formatted {
		t.Fatalf("CommitText did not preserve newlines:\ngot:  %q\nwant: %q", got, formatted)
	}

	// Deduplicating heavy repeated stutter must NOT be rejected by isTruncatedDraft.
	doc2 := NewSubtitleDocument("dedup", nil)
	repeated := "现在这个版本的现在这个版本的现在这个版本的现在这个版本的话"
	cleaned := "现在这个版本的话"
	s3 := doc2.AddDraft(repeated, false)
	resp = doc2.ApplyPatch(PatchRequest{
		Epoch: doc2.Epoch(),
		Ops:   []PatchOp{{SegID: s3.ID, Op: "replace", Kind: "polish", Reason: "去重", DisplayText: strPtr(cleaned)}},
	})
	if !resp.OK || doc2.CommitText() != cleaned {
		t.Fatalf("expected dedup replace allowed, got %+v text=%q", resp, doc2.CommitText())
	}
	// Even with empty reason, heavy repeat dedup with high 2-gram preservation is allowed.
	if isTruncatedDraft(repeated, cleaned, "polish", "") {
		t.Fatalf("expected heavy repeat dedup not flagged as truncated")
	}
	// Genuine truncation remains blocked.
	if !isTruncatedDraft("今天下午我们要把整个实时字幕画布的内核还有单元测试全部完成", "完成了", "polish", "") {
		t.Fatalf("expected genuine truncation to remain blocked")
	}
}

func TestPaperEditLocksUnifiedDocument(t *testing.T) {
	doc := NewSubtitleDocument("paper", nil)
	old := doc.AddDraft("旧稿", false)
	doc.AppendListening("尾巴")
	rev := doc.DocVersion()
	const edited = "用户修改\n尾巴"
	doc.ApplyUserEdit(edited)
	read := doc.Read(ReadRequest{})
	if read.DocVersion <= rev || len(read.Segments) != 1 || read.Segments[0].DisplayText != edited {
		t.Fatal(read)
	}
	id := read.Segments[0].ID
	next := doc.AddDraft("继续", false)
	for _, op := range []PatchOp{
		{SegID: old.ID, Op: "replace", DisplayText: strPtr("旧稿")},
		{SegID: id, Op: "delete"},
		{SegID: next.ID, Op: "merge", MergeIntoSegID: id},
	} {
		if resp := doc.ApplyPatch(PatchRequest{Epoch: doc.Epoch(), Ops: []PatchOp{op}}); resp.OK {
			t.Fatal(resp)
		}
	}
	if got := doc.CommitText(); got != edited+"继续" {
		t.Fatal(got)
	}
	doc.ApplyUserEdit("")
	if got := doc.CommitText(); got != "" {
		t.Fatal(got)
	}
}

func TestOrchestratorStickyLimitsAndSlowLatencyRotation(t *testing.T) {
	nowMu := sync.Mutex{}
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	var mu sync.Mutex
	var reasons []string
	var nextTokens atomic.Int64
	var nextDurMS atomic.Int64
	nextTokens.Store(40000)
	nextDurMS.Store(1000)

	doc := NewSubtitleDocument("slow-rot", nil)
	orch := NewOrchestrator(doc, func(_ context.Context, init SessionInit) (DriverSession, error) {
		mu.Lock()
		reasons = append(reasons, init.RotationReason)
		mu.Unlock()
		return &scriptedFakeSession{
			run: func(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error) {
				var ops []PatchOp
				for _, seg := range turn.Segments {
					edited := seg.RawText
					ops = append(ops, PatchOp{SegID: seg.ID, Op: "replace", DisplayText: &edited, Kind: "polish"})
				}
				args, _ := json.Marshal(map[string]any{"ops": ops})
				onTool(ctx, "subtitle_patch", args)
				return TurnMeta{
					Driver:      "codex",
					InputTokens: nextTokens.Load(),
					DurationMS:  nextDurMS.Load(),
				}, nil
			},
		}, nil
	}, WithOrchClock(getNow))
	defer orch.Close()

	runOne := func(text string) {
		seg := doc.AddDraft(text, false)
		orch.Enqueue(seg.ID)
		if err := orch.Flush(t.Context(), time.Second); err != nil {
			t.Fatalf("flush failed: %v", err)
		}
	}

	// 1. Slow turns while context < 64k must NOT rotate.
	nextTokens.Store(50000)
	nextDurMS.Store(9500)
	runOne("小上下文慢轮一")
	runOne("小上下文慢轮二")
	runOne("小上下文慢轮三")
	mu.Lock()
	if len(reasons) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 session when context < 64k, got %d (%v)", len(reasons), reasons)
	}
	mu.Unlock()

	// 2. Single slow turn at >= 64k followed by normal turn (< 8s) resets streak and must NOT rotate.
	nextTokens.Store(70000)
	nextDurMS.Store(8500)
	runOne("大上下文慢轮一")
	if orch.ShouldRotate(getNow()) {
		t.Fatal("single slow turn must not trigger rotation")
	}
	nextDurMS.Store(2000)
	runOne("恢复正常耗时")
	nextDurMS.Store(9000)
	runOne("再次偶发慢轮一")
	if orch.ShouldRotate(getNow()) {
		t.Fatal("slow streak must have been reset by fast turn")
	}

	// 3. Second consecutive slow turn >= 8s at >= 64k triggers slow_latency rotation on next turn.
	nextDurMS.Store(8000)
	runOne("连续慢轮二")
	if !orch.ShouldRotate(getNow()) {
		t.Fatal("expected ShouldRotate=true after 2 consecutive slow turns at >=64k")
	}
	nextTokens.Store(4000)
	nextDurMS.Store(500)
	runOne("轮换后新会话")
	mu.Lock()
	if len(reasons) != 2 || reasons[1] != "slow_latency" {
		mu.Unlock()
		t.Fatalf("expected slow_latency rotation, got reasons=%v", reasons)
	}
	mu.Unlock()

	// 4. Context between 64k and 160k stays sticky when fast; >=160k rotates with token_limit.
	nextTokens.Store(159999)
	nextDurMS.Store(1500)
	runOne("接近上限但很快")
	if orch.ShouldRotate(getNow()) {
		t.Fatal("159999 tokens should not trigger token_limit")
	}
	nextTokens.Store(160000)
	runOne("达到160k上限")
	if !orch.ShouldRotate(getNow()) {
		t.Fatal("160000 tokens must trigger token_limit")
	}
	nextTokens.Store(4000)
	runOne("token轮换后")
	mu.Lock()
	if len(reasons) != 3 || reasons[2] != "token_limit" {
		mu.Unlock()
		t.Fatalf("expected token_limit rotation, got reasons=%v", reasons)
	}
	mu.Unlock()

	// 5. Idle TTL: 3h59m stays sticky; 4h rotates with idle_expired.
	nowMu.Lock()
	now = now.Add(3*time.Hour + 59*time.Minute)
	nowMu.Unlock()
	if orch.ShouldRotate(getNow()) {
		t.Fatal("3h59m idle should not expire 4h TTL")
	}
	nowMu.Lock()
	now = now.Add(2 * time.Minute)
	nowMu.Unlock()
	if !orch.ShouldRotate(getNow()) {
		t.Fatal("4h01m idle must expire 4h TTL")
	}
	runOne("空闲过期轮换后")
	mu.Lock()
	defer mu.Unlock()
	if len(reasons) != 4 || reasons[3] != "idle_expired" {
		t.Fatalf("expected idle_expired rotation, got reasons=%v", reasons)
	}
}

func TestOrchestratorFinalRequestFullASRReplayAndEnvelope(t *testing.T) {
	// FormatDeltaEnvelope omits replay hints unless Final && AllowFullASRReplay.
	baseTurn := DeltaTurn{
		Context:  "Active scene: plain",
		Final:    true,
		Segments: []domain.SubtitleSegment{{ID: "s1", RawText: "测试", Revision: 1, State: domain.SegmentDraft}},
	}
	envNoReplay := FormatDeltaEnvelope(baseTurn)
	if strings.Contains(envNoReplay, "allow_full_asr_replay") || strings.Contains(envNoReplay, "request_full_asr") {
		t.Fatalf("envelope without AllowFullASRReplay should omit replay hints:\n%s", envNoReplay)
	}
	replayTurn := baseTurn
	replayTurn.AllowFullASRReplay = true
	envWithReplay := FormatDeltaEnvelope(replayTurn)
	if !strings.Contains(envWithReplay, `allow_full_asr_replay="true"`) || !strings.Contains(envWithReplay, "request_full_asr") {
		t.Fatalf("envelope with Final+AllowFullASRReplay missing replay hints:\n%s", envWithReplay)
	}

	doc := NewSubtitleDocument("replay-orch", nil)
	s1 := doc.AddDraft("流式错乱文本", false)
	initialEpoch := doc.Epoch()

	var factoryCalls atomic.Int32
	var seenAllow []bool
	orch := NewOrchestrator(doc, func(_ context.Context, _ SessionInit) (DriverSession, error) {
		factoryCalls.Add(1)
		return &scriptedFakeSession{
			run: func(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error) {
				seenAllow = append(seenAllow, turn.AllowFullASRReplay)
				if turn.AllowFullASRReplay {
					resp, ok := onTool(ctx, "subtitle_patch", json.RawMessage(`{"ops":[],"request_full_asr":true}`))
					if !ok {
						t.Errorf("expected request_full_asr tool call ok, got %s", string(resp))
					}
					return TurnMeta{Driver: "codex", InputTokens: 500, RequestFullASR: true}, nil
				}
				// Pass 2: replay disabled; if model tries request_full_asr with empty ops it is rejected.
				rejectResp, rejectOK := onTool(ctx, "subtitle_patch", json.RawMessage(`{"ops":[],"request_full_asr":true}`))
				if rejectOK || !strings.Contains(string(rejectResp), "full_asr_replay_not_allowed") {
					t.Errorf("expected replay rejection when disabled, got ok=%v resp=%s", rejectOK, string(rejectResp))
				}
				clean := "完整重识别后的精准文本。"
				args, _ := json.Marshal(map[string]any{"ops": []PatchOp{{
					SegID:       turn.Segments[0].ID,
					Op:          "replace",
					DisplayText: &clean,
					Kind:        "polish",
				}}})
				onTool(ctx, "subtitle_patch", args)
				return TurnMeta{Driver: "codex", InputTokens: 600}, nil
			},
		}, nil
	})
	defer orch.Close()

	// Pass 1: final with replay allowed -> agent requests full ASR replay.
	orch.BeginFinalWithOptions(true)
	if err := orch.Flush(t.Context(), time.Second); err != nil {
		t.Fatalf("pass 1 flush failed: %v", err)
	}
	if !orch.RequestFullASR() || orch.FinalApplied() {
		t.Fatalf("expected RequestFullASR=true and FinalApplied=false, got req=%v final=%v", orch.RequestFullASR(), orch.FinalApplied())
	}

	// Replace document draft in-place (preserving epoch) and finish pass 2 on SAME session.
	s2 := doc.ReplaceWithDraft("完整重识别后的精准文本")
	if doc.Epoch() != initialEpoch || s2.ID == s1.ID {
		t.Fatalf("ReplaceWithDraft epoch=%d (want %d) s2.ID=%s s1.ID=%s", doc.Epoch(), initialEpoch, s2.ID, s1.ID)
	}
	orch.BeginFinalWithOptions(false)
	if err := orch.Flush(t.Context(), time.Second); err != nil {
		t.Fatalf("pass 2 flush failed: %v", err)
	}
	if orch.RequestFullASR() || !orch.FinalApplied() {
		t.Fatalf("expected RequestFullASR=false and FinalApplied=true, got req=%v final=%v", orch.RequestFullASR(), orch.FinalApplied())
	}
	if factoryCalls.Load() != 1 {
		t.Fatalf("expected SAME hot DriverSession reused across replay, got %d sessions", factoryCalls.Load())
	}
	if len(seenAllow) != 2 || !seenAllow[0] || seenAllow[1] {
		t.Fatalf("unexpected AllowFullASRReplay sequence: %v", seenAllow)
	}
	if got := doc.CommitText(); got != "完整重识别后的精准文本。" {
		t.Fatalf("unexpected committed text: %q", got)
	}
}

func TestReplaceAllAtomicAndPreservesPaperEditAndListening(t *testing.T) {
	// Schema & prompt contract checks for replace_all and tail-only finish.
	tools := DefaultTools()
	schemaStr := string(tools[0].InputSchema)
	if !strings.Contains(schemaStr, `"replace_all"`) {
		t.Fatalf("DefaultTools schema missing replace_all: %s", schemaStr)
	}
	inst := BaseInstructions()
	for _, want := range []string{`op: "replace_all"`, `Tail-only finish`, `ops: []`} {
		if !strings.Contains(inst, want) {
			t.Fatalf("BaseInstructions missing %q:\n%s", want, inst)
		}
	}

	// 1. Atomic multi-segment replace_all without seg_id or expected_rev.
	doc := NewSubtitleDocument("replace-all-1", NewVocabMatcherStrings([]string{"PR"}))
	s1 := doc.AddDraft("还有补充的需求点", false)
	s2 := doc.AddDraft("交给他在这个 PR 里实现", false)
	s3 := doc.AddDraft("把之前的预估公式", false)
	s4 := doc.AddDraft("统一更新到最新版本", false)
	const polished = "还有补充的需求点：\n- 交给他在这个 PR 里实现\n- 把之前的预估公式统一更新到最新版本"
	exec := NewToolExecutor(doc, "codex")
	exec.WithBatch(doc.Epoch(), []string{s1.ID, s2.ID, s3.ID, s4.ID})
	exec.WithFinal(true)
	rawArgs, _ := json.Marshal(map[string]any{
		"ops": []map[string]any{
			{"op": "replace_all", "display_text": polished, "kind": "polish"},
		},
	})
	respJSON, ok := exec.Execute(t.Context(), "subtitle_patch", rawArgs)
	if !ok {
		t.Fatalf("replace_all failed: %s", string(respJSON))
	}
	var resp PatchResponse
	if err := json.Unmarshal(respJSON, &resp); err != nil || !resp.OK || len(resp.Results) != 4 {
		t.Fatalf("unexpected replace_all response: err=%v resp=%+v", err, resp)
	}
	if got := doc.CommitText(); got != polished {
		t.Fatalf("CommitText mismatch:\ngot:  %q\nwant: %q", got, polished)
	}
	for _, id := range []string{s2.ID, s3.ID, s4.ID} {
		seg, exists := doc.Segment(id)
		if !exists || seg.State != domain.SegmentDeleted {
			t.Fatalf("expected %s deleted after replace_all, got %+v", id, seg)
		}
	}

	// 2. Preserves locked user paper-edit prefix and active listening tail.
	doc2 := NewSubtitleDocument("replace-all-paper", nil)
	doc2.ApplyUserEdit("用户手改前缀。")
	// When ONLY locked committed segment exists, replace_all must reject with segment_live_locked.
	reject := doc2.ApplyPatch(PatchRequest{
		Epoch:   doc2.Epoch(),
		IsFinal: true,
		Ops:     []PatchOp{{Op: "replace_all", DisplayText: strPtr("试图覆盖用户手改")}},
	})
	if reject.OK || len(reject.Results) != 1 || reject.Results[0].Error != ErrCodeSegmentLiveLocked {
		t.Fatalf("expected segment_live_locked on locked-only doc, got %+v", reject)
	}

	// Add new editable segments + active listening tail after user paper edit.
	doc2.AddDraft("补充第一点", false)
	doc2.AddDraft("补充第二点", false)
	doc2.AppendListening("正在说的话")

	// Even if model accidentally echoes locked prefix at start of replace_all, it must not duplicate.
	applied := doc2.ApplyPatch(PatchRequest{
		Epoch:   doc2.Epoch(),
		IsFinal: true,
		Ops:     []PatchOp{{Op: "replace_all", DisplayText: strPtr("用户手改前缀。补充第一点与第二点。"), Kind: "polish"}},
	})
	if !applied.OK {
		t.Fatalf("replace_all with paper prefix + listening tail failed: %+v", applied)
	}
	snap := doc2.Snapshot()
	if snap.Segments[0].State != domain.SegmentCommitted || snap.Segments[0].DisplayText != "用户手改前缀。" {
		t.Fatalf("locked paper edit was altered: %+v", snap.Segments[0])
	}
	lastSeg := snap.Segments[len(snap.Segments)-1]
	if lastSeg.State != domain.SegmentListening || lastSeg.DisplayText != "正在说的话" {
		t.Fatalf("listening tail was altered: %+v", lastSeg)
	}
	if got := doc2.CommitText(); got != "用户手改前缀。补充第一点与第二点。正在说的话" {
		t.Fatalf("unexpected final CommitText: %q", got)
	}
}

func TestReplaceAllGuardsIssue1822(t *testing.T) {
	// Prompt and schema contract: replace_all is restricted to final=true.
	schemaStr := string(DefaultTools()[0].InputSchema)
	if !strings.Contains(schemaStr, "ONLY allowed on final=true") {
		t.Fatalf("DefaultTools schema missing final=true constraint for replace_all: %s", schemaStr)
	}
	inst := BaseInstructions()
	if !strings.Contains(inst, `NEVER use op: "replace_all" when final="false"`) {
		t.Fatalf("BaseInstructions missing final=false replace_all prohibition:\n%s", inst)
	}

	buildDoc := func(id string) (*SubtitleDocument, []string, []string) {
		doc := NewSubtitleDocument(id, nil)
		earlier := []string{
			"我希望在正式版本里面打开设置页面之后",
			"可以通过摇晃手机出现一个隐藏选项",
			"点击进去以后能够打开开发者模式菜单",
			"方便我们排查线上遇到的一些问题",
			"同时也可以在菜单里查看当前的日志状态",
			"另外如果用户不想使用摇晃触发的话",
			"也可以考虑在关于页面连续点击版本号",
			"作为备用入口来打开这个隐藏的配置项",
			"不过这个入口默认必须是完全关闭的",
			"只有触发隐藏手势后才会显示出来",
			"这样既安全又不影响普通用户的体验。",
		}
		var editedIDs []string
		for _, raw := range earlier {
			seg := doc.AddDraft(raw, false)
			r := doc.ApplyPatch(PatchRequest{
				Epoch: doc.Epoch(),
				Ops:   []PatchOp{{SegID: seg.ID, Op: "replace", DisplayText: strPtr(raw), Kind: "polish"}},
			})
			if !r.OK {
				t.Fatalf("seed edit failed for %s: %+v", seg.ID, r)
			}
			editedIDs = append(editedIDs, seg.ID)
		}
		drafts := []string{
			"装吧。",
			"就是你，你可以进。",
			"量去给给我的设备去装那个开发。",
		}
		var draftIDs []string
		for _, raw := range drafts {
			seg := doc.AddDraft(raw, false)
			draftIDs = append(draftIDs, seg.ID)
		}
		return doc, editedIDs, draftIDs
	}

	const shortCorrection = "你可以量力在我的设备上安装那个开发者模式"

	// 1. Exact #1822 failure: final=false with s1..s11 edited and s12..s14 draft.
	// replace_all + kind="correction" must be rejected as retryable and preserve all segments.
	doc, editedIDs, draftIDs := buildDoc("issue-1822-live")
	before := doc.Snapshot()
	exec := NewToolExecutor(doc, "codex")
	exec.WithBatch(doc.Epoch(), draftIDs)
	exec.WithFinal(false)
	rawArgs, _ := json.Marshal(map[string]any{
		"ops": []map[string]any{
			{"op": "replace_all", "display_text": shortCorrection, "kind": "correction"},
		},
	})
	respJSON, ok := exec.Execute(t.Context(), "subtitle_patch", rawArgs)
	if ok {
		t.Fatalf("expected final=false replace_all to be rejected, got: %s", string(respJSON))
	}
	var resp PatchResponse
	if err := json.Unmarshal(respJSON, &resp); err != nil || resp.OK || len(resp.Results) != 1 || resp.Results[0].Error != ErrCodeReplaceAllNotFinal {
		t.Fatalf("unexpected rejection response: err=%v resp=%+v", err, resp)
	}
	if !hasRetryablePatchError(respJSON) {
		t.Fatalf("expected %s to be retryable for API driver", ErrCodeReplaceAllNotFinal)
	}
	after := doc.Snapshot()
	if len(after.Segments) != len(before.Segments) {
		t.Fatalf("segment count changed after rejected replace_all: got %d want %d", len(after.Segments), len(before.Segments))
	}
	for i, seg := range after.Segments {
		if seg.State != before.Segments[i].State || seg.DisplayText != before.Segments[i].DisplayText {
			t.Fatalf("segment %s mutated after rejected replace_all: got %+v want %+v", seg.ID, seg, before.Segments[i])
		}
	}

	// 2. Even on final=true, multi-segment replace_all + kind="correction" shrinking < 1/3
	// must be rejected with ErrCodeTruncatedDraft and preserve s1..s11 + s12..s14.
	finalResp := doc.ApplyPatch(PatchRequest{
		Epoch:       doc.Epoch(),
		IsFinal:     true,
		BatchSegIDs: append(append([]string(nil), editedIDs...), draftIDs...),
		Ops:         []PatchOp{{Op: "replace_all", DisplayText: strPtr(shortCorrection), Kind: "correction"}},
	})
	if finalResp.OK || len(finalResp.Results) != 1 || finalResp.Results[0].Error != ErrCodeTruncatedDraft {
		t.Fatalf("expected final=true multi-segment truncated correction replace_all rejected, got %+v", finalResp)
	}
	for _, id := range editedIDs {
		seg, exists := doc.Segment(id)
		if !exists || seg.State != domain.SegmentEdited {
			t.Fatalf("edited segment %s lost after rejected final replace_all: exists=%v seg=%+v", id, exists, seg)
		}
	}

	// 3. Explicit multi-segment self_edit on final=true remains allowed.
	selfEditDoc, _, _ := buildDoc("issue-1822-self-edit")
	if r := selfEditDoc.ApplyPatch(PatchRequest{
		Epoch:   selfEditDoc.Epoch(),
		IsFinal: true,
		Ops:     []PatchOp{{Op: "replace_all", DisplayText: strPtr(shortCorrection), Kind: "self_edit"}},
	}); !r.OK {
		t.Fatalf("expected explicit final=true self_edit replace_all allowed, got %+v", r)
	}
	if !selfEditDoc.HasSelfEdit() || selfEditDoc.CommitText() != shortCorrection {
		t.Fatalf("unexpected self_edit result: hasSelfEdit=%v text=%q", selfEditDoc.HasSelfEdit(), selfEditDoc.CommitText())
	}

	// 4. Local single-segment correction and explicit delete during final=false still work.
	localResp := doc.ApplyPatch(PatchRequest{
		Epoch:       doc.Epoch(),
		IsFinal:     false,
		BatchSegIDs: draftIDs,
		Ops: []PatchOp{
			{SegID: draftIDs[0], Op: "delete"},
			{SegID: draftIDs[2], Op: "replace", DisplayText: strPtr("安装开发包"), Kind: "correction"},
		},
	})
	if !localResp.OK {
		t.Fatalf("expected local delete + single-segment correction to succeed during final=false, got %+v", localResp)
	}

	// 5. Single-segment replace_all + kind="correction" on final=true still allows real self-correction.
	singleDoc := NewSubtitleDocument("single-replace-all", nil)
	singleDoc.AddDraft("今天下午我们要把整个实时字幕画布的内核还有单元测试全部重写一遍", false)
	singleResp := singleDoc.ApplyPatch(PatchRequest{
		Epoch:   singleDoc.Epoch(),
		IsFinal: true,
		Ops:     []PatchOp{{Op: "replace_all", DisplayText: strPtr("今天下午重写单测"), Kind: "correction"}},
	})
	if !singleResp.OK || singleDoc.CommitText() != "今天下午重写单测" {
		t.Fatalf("expected single-segment correction replace_all allowed, got resp=%+v text=%q", singleResp, singleDoc.CommitText())
	}
}

func TestFinalSubsumedTrailingDeduplication_Issue817AndPartial(t *testing.T) {
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origOut)

	// Exact #817 reproduction: 4 segments s1..s4, model in final=true sends ONLY
	// replace s1 containing full polished text and forgets to delete/merge s2..s4.
	doc := NewSubtitleDocument("issue-817", nil)
	s1 := doc.AddDraft("还有补充的需求点", false)
	s2 := doc.AddDraft("交给他在这个 PR 里实现", false)
	s3 := doc.AddDraft("把之前的预估公式", false)
	s4 := doc.AddDraft("统一更新到最新版本", false)

	const fullPolished = "还有补充的需求点：交给他在这个 PR 里实现，把之前的预估公式统一更新到最新版本"
	resp := doc.ApplyPatch(PatchRequest{
		Epoch:       doc.Epoch(),
		BatchSegIDs: []string{s1.ID, s2.ID, s3.ID, s4.ID},
		IsFinal:     true,
		Ops: []PatchOp{
			{SegID: s1.ID, Op: "replace", DisplayText: strPtr(fullPolished), Kind: "polish"},
		},
	})
	if !resp.OK {
		t.Fatalf("ApplyPatch failed: %+v", resp)
	}
	if got := doc.CommitText(); got != fullPolished {
		t.Fatalf("expected clean deduplicated text:\ngot:  %q\nwant: %q", got, fullPolished)
	}
	for _, id := range []string{s2.ID, s3.ID, s4.ID} {
		seg, ok := doc.Segment(id)
		if !ok || seg.State != domain.SegmentDeleted {
			t.Fatalf("expected trailing subsumed segment %s deleted, got %+v", id, seg)
		}
	}
	if !strings.Contains(logBuf.String(), "live canvas deduplicated subsumed trailing segments") {
		t.Fatalf("expected dedup log line, got %q", logBuf.String())
	}

	// Partial subsumption: s1 swallows s2 only, while s3 and s4 are distinct new sentences.
	doc2 := NewSubtitleDocument("partial-subsumption", nil)
	p1 := doc2.AddDraft("今天要改一下登录接口", false)
	p2 := doc2.AddDraft("把 token 过期时间调长", false)
	p3 := doc2.AddDraft("顺便加个单元测试", false)
	p4 := doc2.AddDraft("明天早上发布", false)
	resp2 := doc2.ApplyPatch(PatchRequest{
		Epoch:       doc2.Epoch(),
		BatchSegIDs: []string{p1.ID, p2.ID, p3.ID, p4.ID},
		IsFinal:     true,
		Ops: []PatchOp{
			{SegID: p1.ID, Op: "replace", DisplayText: strPtr("今天要改一下登录接口，把 token 过期时间调长。"), Kind: "polish"},
		},
	})
	if !resp2.OK {
		t.Fatalf("partial subsumption ApplyPatch failed: %+v", resp2)
	}
	if got := doc2.CommitText(); got != "今天要改一下登录接口，把 token 过期时间调长。顺便加个单元测试明天早上发布" {
		t.Fatalf("unexpected partial subsumption CommitText: %q", got)
	}
	if seg2, _ := doc2.Segment(p2.ID); seg2.State != domain.SegmentDeleted {
		t.Fatalf("expected p2 deleted, got %+v", seg2)
	}
	for _, id := range []string{p3.ID, p4.ID} {
		if seg, _ := doc2.Segment(id); seg.State == domain.SegmentDeleted {
			t.Fatalf("distinct segment %s must NOT be deleted", id)
		}
	}
}

func TestFinalSubsumedTrailingDedup_NoFalsePositivePreservesTrailing(t *testing.T) {
	// 1. Model only polishes s1 (even expanding it); s2..s4 are completely distinct sentences.
	doc := NewSubtitleDocument("neg-1", nil)
	s1 := doc.AddDraft("今天要改一下登录接口", false)
	s2 := doc.AddDraft("把 token 过期时间调长", false)
	s3 := doc.AddDraft("顺便加个单元测试", false)
	s4 := doc.AddDraft("明天早上发布", false)

	resp := doc.ApplyPatch(PatchRequest{
		Epoch:       doc.Epoch(),
		BatchSegIDs: []string{s1.ID, s2.ID, s3.ID, s4.ID},
		IsFinal:     true,
		Ops: []PatchOp{
			{SegID: s1.ID, Op: "replace", DisplayText: strPtr("今天需要重构一下用户登录接口的鉴权流程。"), Kind: "polish"},
		},
	})
	if !resp.OK {
		t.Fatalf("ApplyPatch failed: %+v", resp)
	}
	for _, id := range []string{s2.ID, s3.ID, s4.ID} {
		seg, _ := doc.Segment(id)
		if seg.State == domain.SegmentDeleted {
			t.Fatalf("false positive: segment %s must remain intact", id)
		}
	}
	want := "今天需要重构一下用户登录接口的鉴权流程。把 token 过期时间调长顺便加个单元测试明天早上发布"
	if got := doc.CommitText(); got != want {
		t.Fatalf("CommitText mismatch:\ngot:  %q\nwant: %q", got, want)
	}

	// 2. s1 and s2 share domain vocabulary BEFORE the edit; polishing/expanding s1 alone
	// must NOT delete s2 because the newly added text does not cover s2's distinct content.
	doc2 := NewSubtitleDocument("neg-shared-vocab", nil)
	a1 := doc2.AddDraft("先排查一下 API 接口超时的原因", false)
	a2 := doc2.AddDraft("再排查一下 API 接口报错的原因", false)
	resp2 := doc2.ApplyPatch(PatchRequest{
		Epoch:       doc2.Epoch(),
		BatchSegIDs: []string{a1.ID, a2.ID},
		IsFinal:     true,
		Ops: []PatchOp{
			{SegID: a1.ID, Op: "replace", DisplayText: strPtr("首先，先排查一下 API 接口出现超时的具体原因和日志。"), Kind: "polish"},
		},
	})
	if !resp2.OK {
		t.Fatalf("ApplyPatch failed: %+v", resp2)
	}
	if seg2, _ := doc2.Segment(a2.ID); seg2.State == domain.SegmentDeleted {
		t.Fatalf("false positive: shared-vocab segment a2 must NOT be deleted")
	}

	// 3. Non-final live turn must NOT run final subsumption dedup.
	doc3 := NewSubtitleDocument("neg-live", nil)
	l1 := doc3.AddDraft("还有补充的需求点", false)
	l2 := doc3.AddDraft("交给他在这个 PR 里实现", false)
	resp3 := doc3.ApplyPatch(PatchRequest{
		Epoch:   doc3.Epoch(),
		IsFinal: false,
		Ops: []PatchOp{
			{SegID: l1.ID, Op: "replace", DisplayText: strPtr("还有补充的需求点：交给他在这个 PR 里实现"), Kind: "polish"},
		},
	})
	if !resp3.OK {
		t.Fatalf("live ApplyPatch failed: %+v", resp3)
	}
	if seg2, _ := doc3.Segment(l2.ID); seg2.State == domain.SegmentDeleted {
		t.Fatalf("live turn must not run final-only subsumption dedup")
	}
}

func TestOrchestratorEarlyExitTokenWatermarkCalibrationAndRotations(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

	var mu sync.Mutex
	var reasons []string
	var nextMeta func(turn DeltaTurn) TurnMeta

	doc := NewSubtitleDocument("early-exit-watermark", nil)
	orch := NewOrchestrator(doc, func(_ context.Context, init SessionInit) (DriverSession, error) {
		mu.Lock()
		reasons = append(reasons, init.RotationReason)
		mu.Unlock()
		return &scriptedFakeSession{
			run: func(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error) {
				var ops []PatchOp
				for _, seg := range turn.Segments {
					edited := seg.RawText
					ops = append(ops, PatchOp{SegID: seg.ID, Op: "replace", DisplayText: &edited, Kind: "polish"})
				}
				args, _ := json.Marshal(map[string]any{"ops": ops})
				onTool(ctx, "subtitle_patch", args)
				return nextMeta(turn), nil
			},
		}, nil
	}, WithOrchClock(func() time.Time { return now }))
	defer orch.Close()

	runOne := func(text string) domain.AgentCanvasStatus {
		seg := doc.AddDraft(text, false)
		orch.Enqueue(seg.ID)
		if err := orch.Flush(t.Context(), time.Second); err != nil {
			t.Fatalf("flush failed: %v", err)
		}
		return orch.AgentStatus()
	}

	// 1. Consecutive EarlyExit=true turns with InputTokens=0 must monotonically grow
	// estimated ContextTokens while keeping CacheHitPct=-1 (never fabricated).
	nextMeta = func(DeltaTurn) TurnMeta {
		return TurnMeta{Driver: "codex", EarlyExit: true, InputTokens: 0, DurationMS: 1200}
	}
	st1 := runOne("第一轮早期退出测试")
	st2 := runOne("第二轮早期退出测试，内容稍微多一点")
	if st1.ContextTokens <= 0 || st2.ContextTokens <= st1.ContextTokens {
		t.Fatalf("expected strictly monotonic estimated ContextTokens on EarlyExit=true, got st1=%d st2=%d", st1.ContextTokens, st2.ContextTokens)
	}
	if st1.CacheHitPct != -1 || st2.CacheHitPct != -1 {
		t.Fatalf("CacheHitPct must stay -1 when usage is estimated, got st1=%d st2=%d", st1.CacheHitPct, st2.CacheHitPct)
	}

	// 2. Real usage turn immediately calibrates ContextTokens and computes real CacheHitPct.
	nextMeta = func(DeltaTurn) TurnMeta {
		return TurnMeta{
			Driver:        "codex",
			EarlyExit:     false,
			InputTokens:   63800,
			ContextTokens: 63800,
			CachedTokens:  57420,
			DurationMS:    1500,
		}
	}
	stCal := runOne("真实用量校准轮")
	if stCal.ContextTokens != 63800 || stCal.CacheHitPct != 90 {
		t.Fatalf("expected calibrated ContextTokens=63800 CacheHitPct=90, got %+v", stCal)
	}

	// 3. Two consecutive slow EarlyExit=true turns (InputTokens=0) push estimated
	// watermark past 64k and trigger slow_latency rotation!
	nextMeta = func(DeltaTurn) TurnMeta {
		return TurnMeta{Driver: "codex", EarlyExit: true, InputTokens: 0, DurationMS: 8500}
	}
	stSlow1 := runOne("慢轮一" + strings.Repeat("填充文本内容", 40))
	if stSlow1.ContextTokens < codexrpc.SlowLatencyInputTokens || stSlow1.CacheHitPct != -1 {
		t.Fatalf("expected estimated >=64k with CacheHitPct=-1, got %+v", stSlow1)
	}
	if orch.ShouldRotate(now) {
		t.Fatal("single slow turn must not trigger rotation")
	}
	stSlow2 := runOne("慢轮二")
	if stSlow2.ContextTokens <= stSlow1.ContextTokens || stSlow2.CacheHitPct != -1 {
		t.Fatalf("expected monotonic growth on slow turn 2, got %+v", stSlow2)
	}
	if !orch.ShouldRotate(now) {
		t.Fatal("expected slow_latency rotation after 2 consecutive >=8s EarlyExit turns at >=64k")
	}

	// Next turn rotates with slow_latency and calibrates to 159800 to test 160k token_limit via EarlyExit.
	nextMeta = func(DeltaTurn) TurnMeta {
		return TurnMeta{Driver: "codex", EarlyExit: false, InputTokens: 159800, ContextTokens: 159800, CachedTokens: 150000, DurationMS: 1000}
	}
	stNearLimit := runOne("轮换后接近上限")
	mu.Lock()
	if len(reasons) != 2 || reasons[1] != "slow_latency" {
		mu.Unlock()
		t.Fatalf("expected slow_latency rotation, got reasons=%v", reasons)
	}
	mu.Unlock()
	if stNearLimit.ContextTokens != 159800 || orch.ShouldRotate(now) {
		t.Fatalf("expected 159800 not yet rotating, got %+v rotate=%v", stNearLimit, orch.ShouldRotate(now))
	}

	// 4. An EarlyExit=true turn with InputTokens=0 pushes estimated watermark >= 160k -> token_limit!
	nextMeta = func(DeltaTurn) TurnMeta {
		return TurnMeta{Driver: "codex", EarlyExit: true, InputTokens: 0, DurationMS: 1000}
	}
	stOverLimit := runOne("早期退出突破十六万上限" + strings.Repeat("长上下文测试文本", 30))
	if stOverLimit.ContextTokens < codexrpc.MaxSessionInputTokens {
		t.Fatalf("expected estimated ContextTokens >= 160k, got %d", stOverLimit.ContextTokens)
	}
	if !orch.ShouldRotate(now) {
		t.Fatal("expected token_limit rotation when EarlyExit estimate reaches 160k")
	}
	nextMeta = func(DeltaTurn) TurnMeta {
		return TurnMeta{Driver: "codex", EarlyExit: false, InputTokens: 3000, ContextTokens: 3000, CachedTokens: 0, DurationMS: 500}
	}
	runOne("上限轮换后新会话")
	mu.Lock()
	defer mu.Unlock()
	if len(reasons) != 3 || reasons[2] != "token_limit" {
		t.Fatalf("expected token_limit rotation, got reasons=%v", reasons)
	}
}

func TestOrchestratorFinalCleanNoOpWhenAlreadyEdited(t *testing.T) {
	doc := NewSubtitleDocument("noop-final", nil)
	s1 := doc.AddDraft("已经润色好的句子。", false)
	// Mark s1 as already edited during live pass.
	if resp := doc.ApplyPatch(PatchRequest{
		Epoch: doc.Epoch(),
		Ops:   []PatchOp{{SegID: s1.ID, Op: "replace", DisplayText: strPtr("已经润色好的句子。"), Kind: "polish"}},
	}); !resp.OK {
		t.Fatalf("live patch failed: %+v", resp)
	}

	orch := NewOrchestrator(doc, func(_ context.Context, _ SessionInit) (DriverSession, error) {
		return &scriptedFakeSession{
			run: func(ctx context.Context, turn DeltaTurn, onTool ToolCallHandler) (TurnMeta, error) {
				resp, ok := onTool(ctx, "subtitle_patch", json.RawMessage(`{"ops":[]}`))
				if !ok {
					t.Errorf("expected empty ops ok, got %s", string(resp))
				}
				return TurnMeta{Driver: "codex", EarlyExit: true}, nil
			},
		}, nil
	})
	defer orch.Close()

	orch.BeginFinal()
	if err := orch.Flush(t.Context(), time.Second); err != nil {
		t.Fatalf("Flush failed: %v", err)
	}
	if !orch.FinalApplied() {
		t.Fatal("expected FinalApplied=true when final turn calls subtitle_patch(ops:[]) on all-edited segments")
	}
	if got := doc.CommitText(); got != "已经润色好的句子。" {
		t.Fatalf("unexpected text: %q", got)
	}
}

func TestFinalPromptSeamPassAndReplaceAll(t *testing.T) {
	// 1. BaseInstructions must gate tail-only finish behind full-draft seam checks.
	inst := BaseInstructions()
	for _, want := range []string{
		`Tail-only finish`,
		`ONLY when earlier segments`,
		`cross-segment seam repeats`,
		`去掉掉`,
		`前缀缀`,
		`做一些做一些`,
		`其实它其实`,
		`homophone errors or missing words`,
		`long unpunctuated run-on sentences`,
		`一/二/三/四`,
		`首先/其次`,
		`第一种/另一种`,
		`no AI filler or unrequested expansion`,
		`NEVER use op: "replace_all" when final="false"`,
	} {
		if !strings.Contains(inst, want) {
			t.Fatalf("BaseInstructions missing %q:\n%s", want, inst)
		}
	}

	// 2. FormatDeltaEnvelope detects cross-segment seam repeats on final=true only.
	seamTurn := DeltaTurn{
		Epoch:      1,
		DocVersion: 10,
		Final:      true,
		Segments: []domain.SubtitleSegment{
			{ID: "s3", Revision: 2, State: domain.SegmentEdited, DisplayText: "你可以让"},
			{ID: "s4", Revision: 2, State: domain.SegmentEdited, DisplayText: "让一个 AI 去做并去掉"},
			{ID: "s5", Revision: 2, State: domain.SegmentEdited, DisplayText: "掉多余前缀"},
			{ID: "s6", Revision: 2, State: domain.SegmentEdited, DisplayText: "缀，做一些"},
			{ID: "s7", Revision: 2, State: domain.SegmentEdited, DisplayText: "做一些我了解的"},
			{ID: "s8", Revision: 2, State: domain.SegmentEdited, DisplayText: "了解的领域，这是决策"},
			{ID: "s9", Revision: 2, State: domain.SegmentEdited, DisplayText: "策的事情。"},
		},
	}
	finalEnv := FormatDeltaEnvelope(seamTurn)
	for _, want := range []string{
		`s3|s4 (让)`,
		`s4|s5 (掉)`,
		`s5|s6 (缀)`,
		`s6|s7 (做一些)`,
		`s7|s8 (了解的)`,
		`s8|s9 (策)`,
	} {
		if !strings.Contains(finalEnv, want) {
			t.Fatalf("final envelope missing seam hint %q:\n%s", want, finalEnv)
		}
	}

	// Live (final=false) turns must NOT emit final seam hints.
	liveTurn := seamTurn
	liveTurn.Final = false
	if liveEnv := FormatDeltaEnvelope(liveTurn); strings.Contains(liveEnv, "seam repeats") {
		t.Fatalf("live envelope should not emit seam hints:\n%s", liveEnv)
	}

	// Clean turns, intra-segment reduplication, punctuated seams, and ASCII substrings stay quiet.
	cleanTurn := DeltaTurn{
		Epoch:      1,
		DocVersion: 5,
		Final:      true,
		Segments: []domain.SubtitleSegment{
			{ID: "s1", Revision: 2, State: domain.SegmentEdited, DisplayText: "刚刚看看效果。"},
			{ID: "s2", Revision: 2, State: domain.SegmentEdited, DisplayText: "谢谢，慢慢来。"},
			{ID: "s3", Revision: 2, State: domain.SegmentEdited, DisplayText: "check data"},
			{ID: "s4", Revision: 2, State: domain.SegmentEdited, DisplayText: "and folder"},
			{ID: "s5", Revision: 2, State: domain.SegmentEdited, DisplayText: "error log"},
		},
	}
	if cleanEnv := FormatDeltaEnvelope(cleanTurn); strings.Contains(cleanEnv, "seam repeats") {
		t.Fatalf("clean envelope should not emit false-positive seam hints:\n%s", cleanEnv)
	}

	// Whole-word ASCII overlap across segments is still flagged.
	asciiOverlapTurn := DeltaTurn{
		Epoch:      1,
		DocVersion: 6,
		Final:      true,
		Segments: []domain.SubtitleSegment{
			{ID: "s1", Revision: 2, State: domain.SegmentEdited, DisplayText: "call API"},
			{ID: "s2", Revision: 2, State: domain.SegmentEdited, DisplayText: "API now"},
		},
	}
	if env := FormatDeltaEnvelope(asciiOverlapTurn); !strings.Contains(env, `s1|s2 (API)`) {
		t.Fatalf("expected whole-word ASCII seam hint:\n%s", env)
	}

	// 3. final=true replace_all allows cross-segment seam cleanup and numbered structuring.
	doc := NewSubtitleDocument("seam-cleanup", nil)
	for _, raw := range []string{
		"这个需求主要分两类，",
		"第一个是我比较了解的",
		"了解的领域，",
		"第二种就是让",
		"让一个 AI 去做并去掉",
		"掉多余前缀",
		"缀。",
	} {
		seg := doc.AddDraft(raw, false)
		if r := doc.ApplyPatch(PatchRequest{
			Epoch: doc.Epoch(),
			Ops:   []PatchOp{{SegID: seg.ID, Op: "replace", DisplayText: strPtr(raw), Kind: "polish"}},
		}); !r.OK {
			t.Fatalf("seed edit failed: %+v", r)
		}
	}
	cleaned := "这个需求主要分两类：\n1. 第一个是我比较了解的领域。\n2. 第二种是让一个 AI 去做，并去掉多余前缀。"
	resp := doc.ApplyPatch(PatchRequest{
		Epoch:   doc.Epoch(),
		IsFinal: true,
		Ops:     []PatchOp{{Op: "replace_all", DisplayText: strPtr(cleaned), Kind: "polish"}},
	})
	if !resp.OK || doc.CommitText() != cleaned {
		t.Fatalf("final=true seam dedup replace_all failed: resp=%+v text=%q", resp, doc.CommitText())
	}
}
