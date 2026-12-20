package canvas

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
				return TurnMeta{Driver: "fake", InputTokens: 200}, nil
			},
		}, nil
	}

	orch := NewOrchestrator(doc, factory)
	defer orch.Close()

	// Run 20 sequential turns within one dictation (> maxSessionTurns = 16).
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
