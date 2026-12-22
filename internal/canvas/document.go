package canvas

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	// MaxRecentDiffs is the bounded ring size for CanvasDiffEvent history.
	MaxRecentDiffs = 16

	// Tool error codes returned in PatchResult and tool responses.
	ErrCodeSegmentNotFound    = "segment_not_found"
	ErrCodeSegmentLiveLocked  = "segment_live_locked"
	ErrCodeRevisionConflict   = "revision_conflict"
	ErrCodeEpochMismatch      = "epoch_mismatch"
	ErrCodeTruncatedDraft     = "truncated_draft"
	ErrCodeMergeTargetMissing = "merge_target_not_found"
	ErrCodeEmptyReplacement   = "empty_replacement"
	ErrCodeInvalidOp          = "invalid_op"
)

var (
	// ErrSegmentLiveLocked indicates an attempted mutation on a listening or committed segment.
	ErrSegmentLiveLocked = errors.New(ErrCodeSegmentLiveLocked)
	// ErrSegmentNotFound indicates the target segment ID does not exist.
	ErrSegmentNotFound = errors.New(ErrCodeSegmentNotFound)
)

// PatchOp describes a single atomic operation in subtitle_patch.
type PatchOp struct {
	SegID           string                        `json:"seg_id"`
	Op              string                        `json:"op"` // "replace"|"delete"|"merge"|"translate"|"annotate"
	DisplayText     *string                       `json:"display_text,omitempty"`
	TranslationText *string                       `json:"translation_text,omitempty"`
	MergeIntoSegID  string                        `json:"merge_into_seg_id,omitempty"`
	Kind            string                        `json:"kind,omitempty"` // "correction"|"term_fix"|"polish"|"delete"
	ExpectedRev     *uint64                       `json:"expected_rev,omitempty"`
	Reason          string                        `json:"reason,omitempty"`
	Terms           []domain.CanvasTermAnnotation `json:"terms,omitempty"`
}

// PatchRequest bundles one or more operations for SubtitleDocument.ApplyPatch.
type PatchRequest struct {
	Epoch       uint64
	Ops         []PatchOp
	BatchSegIDs []string
}

// PatchResult reports the outcome of a single PatchOp.
type PatchResult struct {
	SegID       string `json:"seg_id"`
	MergedInto  string `json:"merged_into,omitempty"`
	Applied     bool   `json:"applied"`
	Rev         uint64 `json:"rev,omitempty"`
	Error       string `json:"error,omitempty"`
	CurrentRev  uint64 `json:"current_rev,omitempty"`
	CurrentText string `json:"current_text,omitempty"`
}

// PatchResponse is returned by SubtitleDocument.ApplyPatch and subtitle_patch.
type PatchResponse struct {
	OK             bool          `json:"ok"`
	Error          string        `json:"error,omitempty"`
	RequestFullASR bool          `json:"request_full_asr,omitempty"`
	Epoch          uint64        `json:"epoch"`
	DocVersion     uint64        `json:"doc_version"`
	Results        []PatchResult `json:"results"`
}

// ReadRequest configures subtitle_read.
type ReadRequest struct {
	LastN          int  `json:"last_n,omitempty"`
	IncludeDeleted bool `json:"include_deleted,omitempty"`
}

// ReadResponse is returned by subtitle_read.
type ReadResponse struct {
	OK         bool                     `json:"ok"`
	Epoch      uint64                   `json:"epoch"`
	DocVersion uint64                   `json:"doc_version"`
	LiveSegID  string                   `json:"live_seg_id,omitempty"`
	Segments   []domain.SubtitleSegment `json:"segments"`
}

type docEntry struct {
	seg        domain.SubtitleSegment
	highlights []CorrectionHighlight
}

// DocOption configures a SubtitleDocument.
type DocOption func(*SubtitleDocument)

// WithDocClock overrides the wall clock used for timestamps (for deterministic tests).
func WithDocClock(now func() time.Time) DocOption {
	return func(d *SubtitleDocument) {
		if now != nil {
			d.now = now
		}
	}
}

// WithDocChangeListener registers a callback invoked after state mutations with a snapshot copy.
func WithDocChangeListener(fn func(domain.SubtitleCanvas)) DocOption {
	return func(d *SubtitleDocument) {
		d.onChange = fn
	}
}

// SubtitleDocument holds the authoritative, concurrency-safe state of one
// subtitle canvas session with segment-level optimistic locking and epoch fencing.
type SubtitleDocument struct {
	mu          sync.RWMutex
	sessionID   string
	epoch       uint64
	docVersion  uint64
	opSeq       uint64
	nextID      uint64
	order       []string
	entries     map[string]*docEntry
	recentDiffs []domain.CanvasDiffEvent
	agentStatus domain.AgentCanvasStatus
	finalizing  bool
	hasSelfEdit bool
	vocab       *VocabMatcher
	now         func() time.Time
	onChange    func(domain.SubtitleCanvas)
}

// NewSubtitleDocument creates an initialized SubtitleDocument starting at Epoch 1.
func NewSubtitleDocument(sessionID string, vocab *VocabMatcher, opts ...DocOption) *SubtitleDocument {
	doc := &SubtitleDocument{
		sessionID: sessionID,
		epoch:     1,
		entries:   make(map[string]*docEntry),
		vocab:     vocab,
		now:       time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(doc)
		}
	}
	return doc
}

func (d *SubtitleDocument) nowMS() int64 {
	return d.now().UnixMilli()
}

func (d *SubtitleDocument) emitSnapshot() {
	if d.onChange == nil {
		return
	}
	snap := d.Snapshot()
	d.onChange(snap)
}

// Epoch returns the current session epoch.
func (d *SubtitleDocument) Epoch() uint64 {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.epoch
}

// DocVersion returns the current global monotonic document version.
func (d *SubtitleDocument) DocVersion() uint64 {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.docVersion
}

// HasSelfEdit reports whether any spoken self-edit or explicit delete patch
// has been applied during the current document epoch.
func (d *SubtitleDocument) HasSelfEdit() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.hasSelfEdit
}

// ApplyUserEdit replaces the whole visible document with a locked baseline.
// Never recycle IDs within an epoch: pending tool calls may still refer to them.
func (d *SubtitleDocument) ApplyUserEdit(text string) {
	d.mu.Lock()
	d.nextID++
	d.docVersion++
	d.hasSelfEdit = true
	d.recentDiffs = nil
	seg := domain.SubtitleSegment{
		ID: fmt.Sprintf("s%d", d.nextID), RawText: text, DisplayText: text,
		State: domain.SegmentCommitted, Revision: 1, UpdatedAtMS: d.nowMS(),
	}
	seg.Spans = BuildSpans(seg, d.vocab, nil)
	d.entries = map[string]*docEntry{seg.ID: {seg: seg}}
	d.order = []string{seg.ID}
	d.mu.Unlock()
	d.emitSnapshot()
}

// TailAfterUserEdit aligns cumulative speech against the original ASR frame,
// preserving exact separators when the recognizer simply appended speech.
func TailAfterUserEdit(base, full string) string {
	if tail, ok := strings.CutPrefix(full, base); ok {
		return tail
	}
	return sliceAfterAnchor([]rune(base), []rune(full))
}

// WithPaperContext keeps warm sessions aware of user edits that replaced
// earlier segment IDs. Supply the current text outside the editable batch.
func (d *SubtitleDocument) WithPaperContext(driver DriverSession) DriverSession {
	return paperDriver{driver, d}
}

type paperDriver struct {
	DriverSession
	doc *SubtitleDocument
}

func (p paperDriver) Dirty() bool { return sessionDirty(p.DriverSession) }
func (p paperDriver) ModelDisplayName() string {
	if model, ok := p.DriverSession.(interface{ ModelDisplayName() string }); ok {
		return model.ModelDisplayName()
	}
	return ""
}

func (p paperDriver) RunTurn(ctx context.Context, turn DeltaTurn, tool ToolCallHandler) (TurnMeta, error) {
	d := p.doc
	d.mu.RLock()
	if d.epoch == turn.Epoch && len(d.order) > 0 && d.entries[d.order[0]].seg.State == domain.SegmentCommitted {
		batch := make(map[string]bool, len(turn.Segments))
		for _, seg := range turn.Segments {
			batch[seg.ID] = true
		}
		turn.RecentSegments = nil
		for _, id := range d.order {
			seg := d.entries[id].seg
			if !batch[id] && seg.State != domain.SegmentDeleted {
				turn.RecentSegments = append(turn.RecentSegments, cloneSegment(seg))
			}
		}
	}
	d.mu.RUnlock()
	return p.DriverSession.RunTurn(ctx, turn, tool)
}

// AppendListening creates a new listening tail segment and returns its copy.
func (d *SubtitleDocument) AppendListening(text string) domain.SubtitleSegment {
	d.mu.Lock()
	d.nextID++
	id := fmt.Sprintf("s%d", d.nextID)
	nowMS := d.nowMS()
	d.docVersion++
	seg := domain.SubtitleSegment{
		ID:          id,
		RawText:     text,
		DisplayText: text,
		State:       domain.SegmentListening,
		Revision:    1,
		UpdatedAtMS: nowMS,
	}
	seg.Spans = BuildSpans(seg, d.vocab, nil)
	d.entries[id] = &docEntry{seg: seg}
	d.order = append(d.order, id)
	out := cloneSegment(seg)
	d.mu.Unlock()

	d.emitSnapshot()
	return out
}

// UpdateListening updates the text of an existing listening segment.
// Returns ErrSegmentNotFound or ErrSegmentLiveLocked if not in listening state.
func (d *SubtitleDocument) UpdateListening(segID, text string) (domain.SubtitleSegment, error) {
	d.mu.Lock()
	entry, ok := d.entries[segID]
	if !ok {
		d.mu.Unlock()
		return domain.SubtitleSegment{}, ErrSegmentNotFound
	}
	if entry.seg.State != domain.SegmentListening {
		d.mu.Unlock()
		return domain.SubtitleSegment{}, ErrSegmentLiveLocked
	}
	if entry.seg.RawText == text && entry.seg.DisplayText == text {
		out := cloneSegment(entry.seg)
		d.mu.Unlock()
		return out, nil
	}
	nowMS := d.nowMS()
	d.docVersion++
	entry.seg.RawText = text
	entry.seg.DisplayText = text
	entry.seg.Revision++
	entry.seg.UpdatedAtMS = nowMS
	entry.seg.Spans = BuildSpans(entry.seg, d.vocab, nil)
	out := cloneSegment(entry.seg)
	d.mu.Unlock()

	d.emitSnapshot()
	return out, nil
}

// UpdateDraft updates a recently sealed draft segment in place when streaming
// STT revises its punctuation or wording before the agent begins editing it.
// Returns ErrSegmentNotFound or ErrSegmentLiveLocked if the segment is no longer a draft.
func (d *SubtitleDocument) UpdateDraft(segID, text string) (domain.SubtitleSegment, error) {
	d.mu.Lock()
	entry, ok := d.entries[segID]
	if !ok {
		d.mu.Unlock()
		return domain.SubtitleSegment{}, ErrSegmentNotFound
	}
	if entry.seg.State != domain.SegmentDraft {
		d.mu.Unlock()
		return domain.SubtitleSegment{}, ErrSegmentLiveLocked
	}
	if entry.seg.RawText == text && entry.seg.DisplayText == text {
		out := cloneSegment(entry.seg)
		d.mu.Unlock()
		return out, nil
	}
	nowMS := d.nowMS()
	d.docVersion++
	entry.seg.RawText = text
	entry.seg.DisplayText = text
	entry.seg.Revision++
	entry.seg.UpdatedAtMS = nowMS
	entry.seg.Terms = d.mergeTerms(nil, text, d.vocab.Match(text))
	entry.seg.Spans = BuildSpans(entry.seg, d.vocab, entry.highlights)
	out := cloneSegment(entry.seg)
	d.mu.Unlock()

	d.emitSnapshot()
	return out, nil
}

// SealDraft transitions a listening segment (or the current tail listening segment
// if segID is empty) into SegmentDraft so the agent can edit it.
func (d *SubtitleDocument) SealDraft(segID string, provisional bool) (domain.SubtitleSegment, error) {
	d.mu.Lock()
	if segID == "" {
		for i := len(d.order) - 1; i >= 0; i-- {
			if e := d.entries[d.order[i]]; e.seg.State == domain.SegmentListening {
				segID = e.seg.ID
				break
			}
		}
	}
	entry, ok := d.entries[segID]
	if !ok {
		d.mu.Unlock()
		return domain.SubtitleSegment{}, ErrSegmentNotFound
	}
	if entry.seg.State != domain.SegmentListening {
		d.mu.Unlock()
		return domain.SubtitleSegment{}, ErrSegmentLiveLocked
	}
	nowMS := d.nowMS()
	d.docVersion++
	d.opSeq++
	entry.seg.State = domain.SegmentDraft
	entry.seg.Provisional = provisional
	entry.seg.Revision++
	entry.seg.UpdatedAtMS = nowMS
	entry.seg.Terms = d.mergeTerms(nil, entry.seg.DisplayText, d.vocab.Match(entry.seg.DisplayText))
	entry.seg.Spans = BuildSpans(entry.seg, d.vocab, entry.highlights)
	d.appendDiffLocked(domain.CanvasDiffEvent{
		OpSeq:       d.opSeq,
		Epoch:       d.epoch,
		SegID:       entry.seg.ID,
		Op:          "seal",
		NewText:     entry.seg.DisplayText,
		TimestampMS: nowMS,
	})
	out := cloneSegment(entry.seg)
	d.mu.Unlock()

	d.emitSnapshot()
	return out, nil
}

// ReplaceWithDraft replaces the current epoch's segments with a single sealed
// draft (used after a full-audio ASR replay so the active warm session edits
// the clean transcript without invalidating the current document epoch).
func (d *SubtitleDocument) ReplaceWithDraft(text string) domain.SubtitleSegment {
	d.mu.Lock()
	d.nextID++
	id := fmt.Sprintf("s%d", d.nextID)
	nowMS := d.nowMS()
	d.docVersion++
	d.opSeq++
	d.hasSelfEdit = false
	d.recentDiffs = nil
	seg := domain.SubtitleSegment{
		ID:          id,
		RawText:     text,
		DisplayText: text,
		State:       domain.SegmentDraft,
		Revision:    1,
		UpdatedAtMS: nowMS,
	}
	seg.Terms = d.mergeTerms(nil, text, d.vocab.Match(text))
	seg.Spans = BuildSpans(seg, d.vocab, nil)
	d.entries = map[string]*docEntry{id: {seg: seg}}
	d.order = []string{id}
	d.appendDiffLocked(domain.CanvasDiffEvent{
		OpSeq:       d.opSeq,
		Epoch:       d.epoch,
		SegID:       id,
		Op:          "seal",
		NewText:     text,
		TimestampMS: nowMS,
	})
	out := cloneSegment(seg)
	d.mu.Unlock()

	d.emitSnapshot()
	return out
}

// AddDraft appends a new segment already sealed in SegmentDraft state.
func (d *SubtitleDocument) AddDraft(text string, provisional bool) domain.SubtitleSegment {
	d.mu.Lock()
	d.nextID++
	id := fmt.Sprintf("s%d", d.nextID)
	nowMS := d.nowMS()
	d.docVersion++
	d.opSeq++
	seg := domain.SubtitleSegment{
		ID:          id,
		RawText:     text,
		DisplayText: text,
		State:       domain.SegmentDraft,
		Revision:    1,
		Provisional: provisional,
		UpdatedAtMS: nowMS,
	}
	seg.Terms = d.mergeTerms(nil, text, d.vocab.Match(text))
	seg.Spans = BuildSpans(seg, d.vocab, nil)
	d.entries[id] = &docEntry{seg: seg}
	d.order = append(d.order, id)
	d.appendDiffLocked(domain.CanvasDiffEvent{
		OpSeq:       d.opSeq,
		Epoch:       d.epoch,
		SegID:       id,
		Op:          "seal",
		NewText:     text,
		TimestampMS: nowMS,
	})
	out := cloneSegment(seg)
	d.mu.Unlock()

	d.emitSnapshot()
	return out
}

// SetVocab replaces the active vocabulary matcher (e.g., on session reset).
func (d *SubtitleDocument) SetVocab(vocab *VocabMatcher) {
	d.mu.Lock()
	d.vocab = vocab
	d.mu.Unlock()
}

// Tool activity is a partial update. Only the orchestrator owns session metrics.
func (d *SubtitleDocument) setActivity(epoch uint64, busy bool, target, label string) {
	d.mu.Lock()
	if epoch != 0 && epoch != d.epoch {
		d.mu.Unlock()
		return
	}
	prev := d.agentStatus
	d.agentStatus.Busy = busy
	d.agentStatus.TargetSeg = target
	d.agentStatus.LabelKey = label
	changed := d.agentStatus != prev
	d.mu.Unlock()
	if changed {
		d.emitSnapshot()
	}
}

func (d *SubtitleDocument) setFinalizing(active bool) {
	d.mu.Lock()
	changed := d.finalizing != active
	d.finalizing = active
	d.mu.Unlock()
	if changed {
		d.emitSnapshot()
	}
}

// SetAgentStatus updates the lightweight agent activity indicator.
func (d *SubtitleDocument) SetAgentStatus(status domain.AgentCanvasStatus) {
	d.mu.Lock()
	changed := d.agentStatus != status
	d.agentStatus = status
	d.mu.Unlock()
	if changed {
		d.emitSnapshot()
	}
}

// ApplyPatch applies a batch of agent patch operations with epoch fencing,
// live-segment locking, optimistic revision checks, and truncation guards.
func (d *SubtitleDocument) ApplyPatch(req PatchRequest) PatchResponse {
	d.mu.Lock()
	if req.Epoch != 0 && req.Epoch != d.epoch {
		resp := PatchResponse{
			OK:         false,
			Error:      ErrCodeEpochMismatch,
			Epoch:      d.epoch,
			DocVersion: d.docVersion,
		}
		d.mu.Unlock()
		return resp
	}

	batchSet := make(map[string]bool, len(req.BatchSegIDs))
	for _, id := range req.BatchSegIDs {
		batchSet[id] = true
	}

	results := make([]PatchResult, 0, len(req.Ops))
	mutated := false
	allOK := true
	nowMS := d.nowMS()

	for _, op := range req.Ops {
		entry, ok := d.entries[op.SegID]
		if !ok {
			results = append(results, PatchResult{SegID: op.SegID, Applied: false, Error: ErrCodeSegmentNotFound})
			allOK = false
			continue
		}
		if entry.seg.State == domain.SegmentListening || entry.seg.State == domain.SegmentCommitted {
			results = append(results, PatchResult{
				SegID:       op.SegID,
				Applied:     false,
				Error:       ErrCodeSegmentLiveLocked,
				CurrentRev:  entry.seg.Revision,
				CurrentText: entry.seg.DisplayText,
			})
			allOK = false
			continue
		}
		if op.ExpectedRev != nil && *op.ExpectedRev != entry.seg.Revision {
			results = append(results, PatchResult{
				SegID:       op.SegID,
				Applied:     false,
				Error:       ErrCodeRevisionConflict,
				CurrentRev:  entry.seg.Revision,
				CurrentText: entry.seg.DisplayText,
			})
			allOK = false
			continue
		}

		isBackEdit := false
		if len(batchSet) > 0 {
			isBackEdit = !batchSet[op.SegID]
		} else if len(d.order) > 0 {
			isBackEdit = op.SegID != d.order[len(d.order)-1]
		}

		kind := op.Kind
		if kind == "" {
			if op.Op == "delete" {
				kind = "delete"
			} else {
				kind = "polish"
			}
		}

		switch op.Op {
		case "replace":
			oldText := entry.seg.DisplayText
			newText := oldText
			if op.DisplayText != nil {
				newText = *op.DisplayText
			}
			if strings.TrimSpace(newText) == "" && strings.TrimSpace(oldText) != "" {
				results = append(results, PatchResult{
					SegID:       op.SegID,
					Applied:     false,
					Error:       ErrCodeEmptyReplacement,
					CurrentRev:  entry.seg.Revision,
					CurrentText: oldText,
				})
				allOK = false
				continue
			}
			if isTruncatedDraft(oldText, newText, kind, op.Reason) {
				results = append(results, PatchResult{
					SegID:       op.SegID,
					Applied:     false,
					Error:       ErrCodeTruncatedDraft,
					CurrentRev:  entry.seg.Revision,
					CurrentText: oldText,
				})
				allOK = false
				continue
			}

			d.opSeq++
			d.docVersion++
			seq := d.opSeq
			_, diffHighlights := ComputeTokenDiff(oldText, newText)
			for i := range diffHighlights {
				diffHighlights[i].OpSeq = seq
				diffHighlights[i].CreatedMS = nowMS
				diffHighlights[i].Source = domain.TermSourceInferred
			}
			entry.seg.DisplayText = newText
			entry.seg.State = domain.SegmentEdited
			entry.seg.Revision++
			entry.seg.UpdatedAtMS = nowMS
			entry.seg.Terms = d.mergeTerms(entry.seg.Terms, newText, append(d.vocab.Match(newText), op.Terms...))
			// Add explicit correction annotations with animation metadata.
			for _, ann := range op.Terms {
				if ann.Kind == domain.TermKindCorrection && strings.TrimSpace(ann.Text) != "" {
					diffHighlights = append(diffHighlights, CorrectionHighlight{
						Text:      strings.TrimSpace(ann.Text),
						Original:  strings.TrimSpace(ann.Original),
						Source:    ann.Source,
						OpSeq:     seq,
						CreatedMS: nowMS,
					})
				}
			}
			entry.highlights = diffHighlights
			entry.seg.Spans = BuildSpans(entry.seg, d.vocab, entry.highlights)
			d.appendDiffLocked(domain.CanvasDiffEvent{
				OpSeq:       seq,
				Epoch:       d.epoch,
				SegID:       op.SegID,
				Op:          "replace",
				Kind:        kind,
				OldText:     oldText,
				NewText:     newText,
				Reason:      op.Reason,
				IsBackEdit:  isBackEdit,
				TimestampMS: nowMS,
			})
			if kind == "self_edit" {
				d.hasSelfEdit = true
			}
			results = append(results, PatchResult{SegID: op.SegID, Applied: true, Rev: entry.seg.Revision})
			mutated = true

		case "delete":
			oldText := entry.seg.DisplayText
			d.opSeq++
			d.docVersion++
			d.hasSelfEdit = true
			entry.seg.State = domain.SegmentDeleted
			entry.seg.Revision++
			entry.seg.UpdatedAtMS = nowMS
			d.appendDiffLocked(domain.CanvasDiffEvent{
				OpSeq:       d.opSeq,
				Epoch:       d.epoch,
				SegID:       op.SegID,
				Op:          "delete",
				Kind:        "delete",
				OldText:     oldText,
				NewText:     "",
				Reason:      op.Reason,
				IsBackEdit:  isBackEdit,
				TimestampMS: nowMS,
			})
			results = append(results, PatchResult{SegID: op.SegID, Applied: true, Rev: entry.seg.Revision})
			mutated = true

		case "merge":
			target, ok := d.entries[op.MergeIntoSegID]
			if !ok {
				results = append(results, PatchResult{SegID: op.SegID, Applied: false, Error: ErrCodeMergeTargetMissing})
				allOK = false
				continue
			}
			if target.seg.State == domain.SegmentListening || target.seg.State == domain.SegmentCommitted {
				results = append(results, PatchResult{
					SegID:       op.MergeIntoSegID,
					Applied:     false,
					Error:       ErrCodeSegmentLiveLocked,
					CurrentRev:  target.seg.Revision,
					CurrentText: target.seg.DisplayText,
				})
				allOK = false
				continue
			}
			tOld := target.seg.DisplayText
			tNew := tOld + entry.seg.DisplayText
			if op.DisplayText != nil && *op.DisplayText != "" {
				tNew = *op.DisplayText
			}
			d.opSeq++
			d.docVersion++
			seq := d.opSeq
			_, diffHighlights := ComputeTokenDiff(tOld, tNew)
			for i := range diffHighlights {
				diffHighlights[i].OpSeq = seq
				diffHighlights[i].CreatedMS = nowMS
				diffHighlights[i].Source = domain.TermSourceInferred
			}
			target.seg.DisplayText = tNew
			target.seg.State = domain.SegmentEdited
			target.seg.Revision++
			target.seg.UpdatedAtMS = nowMS
			target.seg.Terms = d.mergeTerms(target.seg.Terms, tNew, append(d.vocab.Match(tNew), op.Terms...))
			target.highlights = diffHighlights
			target.seg.Spans = BuildSpans(target.seg, d.vocab, target.highlights)

			entry.seg.State = domain.SegmentDeleted
			entry.seg.Revision++
			entry.seg.UpdatedAtMS = nowMS

			d.appendDiffLocked(domain.CanvasDiffEvent{
				OpSeq:       seq,
				Epoch:       d.epoch,
				SegID:       op.MergeIntoSegID,
				Op:          "merge",
				Kind:        kind,
				OldText:     tOld,
				NewText:     tNew,
				Reason:      op.Reason,
				IsBackEdit:  true,
				TimestampMS: nowMS,
			})
			if kind == "self_edit" {
				d.hasSelfEdit = true
			}
			results = append(results, PatchResult{
				SegID:      op.SegID,
				MergedInto: op.MergeIntoSegID,
				Applied:    true,
				Rev:        target.seg.Revision,
			})
			mutated = true

		case "translate":
			oldTr := entry.seg.TranslationText
			newTr := oldTr
			if op.TranslationText != nil {
				newTr = *op.TranslationText
			}
			d.opSeq++
			d.docVersion++
			entry.seg.TranslationText = newTr
			entry.seg.State = domain.SegmentEdited
			entry.seg.Revision++
			entry.seg.UpdatedAtMS = nowMS
			d.appendDiffLocked(domain.CanvasDiffEvent{
				OpSeq:       d.opSeq,
				Epoch:       d.epoch,
				SegID:       op.SegID,
				Op:          "translate",
				Kind:        kind,
				OldText:     oldTr,
				NewText:     newTr,
				Reason:      op.Reason,
				IsBackEdit:  isBackEdit,
				TimestampMS: nowMS,
			})
			results = append(results, PatchResult{SegID: op.SegID, Applied: true, Rev: entry.seg.Revision})
			mutated = true

		case "annotate":
			d.opSeq++
			d.docVersion++
			seq := d.opSeq
			entry.seg.Terms = d.mergeTerms(entry.seg.Terms, entry.seg.DisplayText, append(d.vocab.Match(entry.seg.DisplayText), op.Terms...))
			for _, ann := range op.Terms {
				if ann.Kind == domain.TermKindCorrection && strings.TrimSpace(ann.Text) != "" {
					entry.highlights = append(entry.highlights, CorrectionHighlight{
						Text:      strings.TrimSpace(ann.Text),
						Original:  strings.TrimSpace(ann.Original),
						Source:    ann.Source,
						OpSeq:     seq,
						CreatedMS: nowMS,
					})
				}
			}
			entry.seg.Revision++
			entry.seg.UpdatedAtMS = nowMS
			entry.seg.Spans = BuildSpans(entry.seg, d.vocab, entry.highlights)
			d.appendDiffLocked(domain.CanvasDiffEvent{
				OpSeq:       seq,
				Epoch:       d.epoch,
				SegID:       op.SegID,
				Op:          "annotate",
				Kind:        kind,
				Reason:      op.Reason,
				IsBackEdit:  isBackEdit,
				TimestampMS: nowMS,
			})
			results = append(results, PatchResult{SegID: op.SegID, Applied: true, Rev: entry.seg.Revision})
			mutated = true

		default:
			results = append(results, PatchResult{SegID: op.SegID, Applied: false, Error: ErrCodeInvalidOp})
			allOK = false
		}
	}

	resp := PatchResponse{
		OK:         allOK,
		Epoch:      d.epoch,
		DocVersion: d.docVersion,
		Results:    results,
	}
	d.mu.Unlock()

	if mutated {
		d.emitSnapshot()
	}
	return resp
}

func isTruncatedDraft(prev, next, kind, reason string) bool {
	prevRunes := utf8.RuneCountInString(strings.TrimSpace(prev))
	nextRunes := utf8.RuneCountInString(strings.TrimSpace(next))
	if prevRunes < 9 {
		return false
	}
	if 3*nextRunes >= prevRunes {
		return false
	}
	// Legitimate self-corrections or explicit redo reasons may shrink a sentence significantly.
	if kind == "correction" || kind == "delete" || kind == "self_edit" {
		return false
	}
	lowerReason := strings.ToLower(reason)
	for _, marker := range []string{
		"重说", "改口", "重复", "去重", "口吃", "冗余", "精简", "合并", "删除", "删掉", "去掉", "清除", "撤销", "自纠",
		"scratch that", "self-correct", "remove", "delete", "drop", "self_edit", "self-edit", "undo",
		"dedup", "stutter", "merge", "repeat",
	} {
		if strings.Contains(lowerReason, marker) {
			return false
		}
	}
	// Allow cleaning heavy stutter/duplication when the shortened text still covers
	// most of the original draft's 2-gram content.
	prevNorm := normalizeForAnchor([]rune(prev)).norm
	nextNorm := normalizeForAnchor([]rune(next)).norm
	if len(prevNorm) >= 12 && len(nextNorm) >= 4 && ngramOverlapRatio(nextNorm, prevNorm, 2) >= 0.60 {
		return false
	}
	return true
}

func (d *SubtitleDocument) mergeTerms(existing []domain.CanvasTermAnnotation, text string, incoming []domain.CanvasTermAnnotation) []domain.CanvasTermAnnotation {
	merged := make([]domain.CanvasTermAnnotation, 0, len(existing)+len(incoming))
	index := make(map[string]int, len(existing)+len(incoming))

	add := func(ann domain.CanvasTermAnnotation) {
		t := strings.TrimSpace(ann.Text)
		if t == "" {
			return
		}
		if len(FindAllTermRanges(text, t)) == 0 {
			return
		}
		ann.Text = t
		if ann.Kind == "" {
			ann.Kind = domain.TermKindProperNoun
		}
		if ann.Source == "" {
			ann.Source = domain.TermSourceInferred
		}
		key := strings.ToLower(t) + "\x00" + string(ann.Kind)
		if idx, exists := index[key]; exists {
			// Vocab source takes precedence over inferred; keep non-empty original.
			if ann.Source == domain.TermSourceVocab {
				merged[idx].Source = domain.TermSourceVocab
			}
			if merged[idx].Original == "" && ann.Original != "" {
				merged[idx].Original = ann.Original
			}
			return
		}
		index[key] = len(merged)
		merged = append(merged, ann)
	}

	for _, a := range existing {
		add(a)
	}
	for _, a := range incoming {
		add(a)
	}
	if len(merged) == 0 {
		return nil
	}
	return merged
}

func (d *SubtitleDocument) appendDiffLocked(ev domain.CanvasDiffEvent) {
	d.recentDiffs = append(d.recentDiffs, ev)
	if len(d.recentDiffs) > MaxRecentDiffs {
		trimmed := make([]domain.CanvasDiffEvent, MaxRecentDiffs)
		copy(trimmed, d.recentDiffs[len(d.recentDiffs)-MaxRecentDiffs:])
		d.recentDiffs = trimmed
	}
}

// Read returns a bounded slice of segments for the subtitle_read tool.
func (d *SubtitleDocument) Read(req ReadRequest) ReadResponse {
	d.mu.RLock()
	defer d.mu.RUnlock()

	lastN := req.LastN
	if lastN <= 0 {
		lastN = 12
	}
	var filtered []domain.SubtitleSegment
	liveID := ""
	for _, id := range d.order {
		e := d.entries[id]
		if e.seg.State == domain.SegmentListening {
			liveID = id
		}
		if !req.IncludeDeleted && e.seg.State == domain.SegmentDeleted {
			continue
		}
		filtered = append(filtered, cloneSegment(e.seg))
	}
	if len(filtered) > lastN {
		filtered = filtered[len(filtered)-lastN:]
	}
	return ReadResponse{
		OK:         true,
		Epoch:      d.epoch,
		DocVersion: d.docVersion,
		LiveSegID:  liveID,
		Segments:   filtered,
	}
}

// Segment returns a copy of a single segment by ID, or false if not found.
func (d *SubtitleDocument) Segment(segID string) (domain.SubtitleSegment, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	e, ok := d.entries[segID]
	if !ok {
		return domain.SubtitleSegment{}, false
	}
	return cloneSegment(e.seg), true
}

// Snapshot returns a deep copy of the full canvas state safe for UI publishing.
func (d *SubtitleDocument) Snapshot() domain.SubtitleCanvas {
	d.mu.RLock()
	defer d.mu.RUnlock()

	segs := make([]domain.SubtitleSegment, 0, len(d.order))
	for _, id := range d.order {
		segs = append(segs, cloneSegment(d.entries[id].seg))
	}
	var diffs []domain.CanvasDiffEvent
	if len(d.recentDiffs) > 0 {
		diffs = make([]domain.CanvasDiffEvent, len(d.recentDiffs))
		copy(diffs, d.recentDiffs)
	}
	status := d.agentStatus
	if d.finalizing {
		status.Busy = true
		status.LabelKey = "capsule.canvasFinalizing"
	}
	return domain.SubtitleCanvas{
		SessionID:   d.sessionID,
		Epoch:       d.epoch,
		DocVersion:  d.docVersion,
		Segments:    segs,
		RecentDiffs: diffs,
		AgentStatus: status,
	}
}

// CommitText locks all non-deleted segments as SegmentCommitted and returns the
// concatenated final text (falling back to RawText if DisplayText is empty).
func (d *SubtitleDocument) CommitText() string {
	d.mu.Lock()
	var b strings.Builder
	nowMS := d.nowMS()
	mutated := false
	for _, id := range d.order {
		e := d.entries[id]
		if e.seg.State == domain.SegmentDeleted {
			continue
		}
		text := e.seg.DisplayText
		if text == "" {
			text = e.seg.RawText
		}
		b.WriteString(text)
		if e.seg.State != domain.SegmentCommitted {
			e.seg.State = domain.SegmentCommitted
			e.seg.Revision++
			e.seg.UpdatedAtMS = nowMS
			e.seg.Spans = BuildSpans(e.seg, d.vocab, e.highlights)
			mutated = true
		}
	}
	if mutated {
		d.docVersion++
	}
	d.mu.Unlock()

	if mutated {
		d.emitSnapshot()
	}
	return b.String()
}

// Reset increments the epoch, clears segments and recent diffs, and starts a
// fresh session while preserving the vocabulary matcher.
func (d *SubtitleDocument) Reset(sessionID string) uint64 {
	d.mu.Lock()
	d.epoch++
	if sessionID != "" {
		d.sessionID = sessionID
	}
	d.nextID = 0
	d.docVersion++
	d.order = nil
	d.entries = make(map[string]*docEntry)
	d.recentDiffs = nil
	d.finalizing = false
	d.hasSelfEdit = false
	d.agentStatus = domain.AgentCanvasStatus{CacheHitPct: -1}
	ep := d.epoch
	d.mu.Unlock()

	d.emitSnapshot()
	return ep
}

func cloneSegment(s domain.SubtitleSegment) domain.SubtitleSegment {
	out := s
	if len(s.Terms) > 0 {
		out.Terms = make([]domain.CanvasTermAnnotation, len(s.Terms))
		copy(out.Terms, s.Terms)
	}
	if len(s.Spans) > 0 {
		out.Spans = make([]domain.CanvasSpan, len(s.Spans))
		copy(out.Spans, s.Spans)
	}
	return out
}
