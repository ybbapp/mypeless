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
		"Version is 3.5",
		"Release target 0.3.001",
		"Talk to Dr.",
		"Meet Mr.",
		"Ask Mrs.",
		"Ping Ms.",
		"Call Prof.",
		"Ship to U.S.",
		"Ship to U.K.",
		"Use tools e.g.",
		"That means i.e.",
		"Codex vs.",
		"Logs, traces, etc.",
		"Check issue No.",
	}
	for _, sample := range protected {
		t.Run(sample, func(t *testing.T) {
			doc := NewSubtitleDocument("s", nil)
			feed := NewFeedPolicy(doc, FeedConfig{}, nil)
			t0 := time.UnixMilli(1000)
			feed.OnPartial(sample, t0)
			if _, sealed := feed.Tick(t0.Add(300 * time.Millisecond)); sealed {
				t.Fatalf("should NOT fast-seal protected ending %q at 300ms", sample)
			}
		})
	}

	// Genuine sentence endings DO fast-seal at 250ms.
	for _, sample := range []string{"今天先到这里。", "真的吗？", "搞定了！", "Done."} {
		t.Run("seal_"+sample, func(t *testing.T) {
			doc := NewSubtitleDocument("s", nil)
			feed := NewFeedPolicy(doc, FeedConfig{}, nil)
			t0 := time.UnixMilli(1000)
			feed.OnPartial(sample, t0)
			if _, sealed := feed.Tick(t0.Add(260 * time.Millisecond)); !sealed {
				t.Fatalf("expected fast-seal for %q at 260ms", sample)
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
	feed.OnPartial("第一句话说完", t0)
	// CJK pause threshold is 700ms.
	if _, ok := feed.Tick(t0.Add(600 * time.Millisecond)); ok {
		t.Fatalf("should not seal CJK before 700ms")
	}
	if _, ok := feed.Tick(t0.Add(720 * time.Millisecond)); !ok {
		t.Fatalf("expected CJK pause seal at 720ms")
	}

	// STT changes punctuation inside frozen prefix and adds new text: must NOT duplicate!
	feed.OnPartial("第一句话说完，第二句话开始", t0.Add(900*time.Millisecond))
	if _, ok := feed.Tick(t0.Add(1700 * time.Millisecond)); !ok {
		t.Fatalf("expected second segment seal")
	}
	if len(sealedTexts) != 2 || sealedTexts[0] != "第一句话说完" || sealedTexts[1] != "第二句话开始" {
		t.Fatalf("unexpected sealed texts (dedup failed?): %#v", sealedTexts)
	}

	// Long-clause split (> 45 runes with comma and >= 8 trailing buffer).
	longText := "这是一个非常非常非常长的句子没有停顿，我们希望它在合适的地方自动切开并且后面保留足够的缓冲字符防回滚"
	sealed := feed.OnPartial("第一句话说完，第二句话开始"+longText, t0.Add(2000*time.Millisecond))
	if len(sealed) == 0 || !sealed[0].Provisional {
		t.Fatalf("expected provisional long-clause split, got %+v", sealed)
	}

	// Noise fragment (< 2 meaningful chars) does not seal on pause alone.
	feed.Reset()
	doc.Reset("noise")
	feed.OnPartial("呃", t0.Add(5000*time.Millisecond))
	if _, ok := feed.Tick(t0.Add(7000 * time.Millisecond)); ok {
		t.Fatalf("noise fragment should not seal alone")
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

	statusResp, ok := exec.Execute(t.Context(), "subtitle_status", json.RawMessage(`{"phase":"editing","target_seg_id":"s1"}`))
	if !ok || !strings.Contains(string(statusResp), `"ok":true`) {
		t.Fatalf("subtitle_status failed: %s", statusResp)
	}
	if !doc.Snapshot().AgentStatus.Busy {
		t.Fatalf("expected busy status")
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
