package buffer

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ybbapp/mypeless/internal/canvas"
	"github.com/ybbapp/mypeless/internal/domain"
)

// MaxRevisionStack caps the undo boundary stack inside a buffer session.
const MaxRevisionStack = 20

// SessionOption configures a Session.
type SessionOption func(*Session)

// WithSessionClock overrides the clock used for revision and diff timestamps.
func WithSessionClock(now func() time.Time) SessionOption {
	return func(s *Session) {
		if now != nil {
			s.now = now
		}
	}
}

// Session owns the mutable state machine for the persistent editable voice
// buffer: SessionID, monotonic DraftRev, MergeGen fencing, conflict detection,
// bounded RevisionStack (20), SameDraft tracking, and target app tracking.
type Session struct {
	mu             sync.Mutex
	now            func() time.Time
	seq            uint64
	sessionID      string
	phase          domain.BufferPhase
	visible        bool
	draftRev       uint64
	draftText      string
	lastSyncedRev  uint64
	lastSyncedText string
	pendingSpeech  string
	lastSummary    string
	mergeGen       uint64
	diffHighlights []domain.CanvasSpan
	conflict       *domain.BufferConflict
	initialTarget  domain.ActiveAppContext
	activeTarget   domain.ActiveAppContext
	targetPinned   bool
	roundCount     int
	msg            domain.Message
	driver         string
	model          string
	cacheHitPct    int
	revisions      []domain.BufferRevision

	// Retry state after an AI merge fallback so RetryBufferMerge does not double-append.
	retryAvailable   bool
	retrySpeech      string
	retryBaseDraft   string
	retryAppendedRev uint64
}

// NewSession initializes a closed voice buffer session.
func NewSession(opts ...SessionOption) *Session {
	s := &Session{
		now:         time.Now,
		phase:       domain.BufferClosed,
		cacheHitPct: -1,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// Snapshot returns a deep copy safe for publishing inside AppSnapshot.
func (s *Session) Snapshot() domain.BufferSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *Session) snapshotLocked() domain.BufferSnapshot {
	var canUndo bool
	var undoKey string
	if n := len(s.revisions); n > 0 {
		canUndo = true
		if s.revisions[n-1].Source == domain.RevClear {
			undoKey = "buffer.undoClear"
		} else {
			undoKey = "buffer.undoAI"
		}
	}
	snap := domain.BufferSnapshot{
		SessionID:      s.sessionID,
		Phase:          s.phase,
		Visible:        s.visible,
		DraftRev:       s.draftRev,
		DraftText:      s.draftText,
		PendingSpeech:  s.pendingSpeech,
		LastSummary:    s.lastSummary,
		CanUndo:        canUndo,
		UndoLabelKey:   undoKey,
		DiffHighlights: s.diffHighlights,
		Conflict:       s.conflict,
		InitialTarget:  s.initialTarget,
		ActiveTarget:   s.activeTarget,
		TargetPinned:   s.targetPinned,
		RoundCount:     s.roundCount,
		Message:        s.msg,
		Driver:         s.driver,
		Model:          s.model,
		CacheHitPct:    s.cacheHitPct,
	}
	return snap.Clone()
}

// HasDraft reports whether the session currently holds non-empty draft text.
func (s *Session) HasDraft() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.TrimSpace(s.draftText) != ""
}

// SameDraft reports whether the draft is unchanged since the last applied AI merge.
func (s *Session) SameDraft() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sameDraftLocked()
}

func (s *Session) sameDraftLocked() bool {
	return s.lastSyncedRev != 0 && s.lastSyncedRev == s.draftRev && s.lastSyncedText == s.draftText
}

// RevisionCount returns the current number of stored undo revisions.
func (s *Session) RevisionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.revisions)
}

// BeginRecording transitions into BufferRecording for either round 1 or a
// follow-up append round, advancing mergeGen to invalidate any stale AI reply.
func (s *Session) BeginRecording(target domain.ActiveAppContext) (sessionID string, round int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessionID == "" || (s.phase == domain.BufferClosed && strings.TrimSpace(s.draftText) == "") {
		s.seq++
		s.sessionID = fmt.Sprintf("buf-%d", s.seq)
		s.initialTarget = target
		s.activeTarget = target
		s.targetPinned = false
		s.roundCount = 1
		s.lastSyncedRev = 0
		s.lastSyncedText = ""
		s.diffHighlights = nil
		s.conflict = nil
		s.lastSummary = ""
		s.retryAvailable = false
	} else {
		if s.initialTarget.ProcessID == 0 && s.initialTarget.BundleID == "" {
			s.initialTarget = target
		}
		if s.activeTarget.ProcessID == 0 && s.activeTarget.BundleID == "" {
			s.activeTarget = target
		}
		if strings.TrimSpace(s.draftText) == "" {
			s.roundCount = 1
		} else {
			s.roundCount++
		}
	}
	s.mergeGen++
	s.pendingSpeech = ""
	s.phase = domain.BufferRecording
	s.visible = true
	s.msg = domain.Message{Key: "buffer.recording"}
	return s.sessionID, s.roundCount
}

// PinText captures a fast-mode dictation result into an editable buffer session.
func (s *Session) PinText(text string, target domain.ActiveAppContext) domain.BufferSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mergeGen++
	if s.sessionID == "" || s.phase == domain.BufferClosed {
		s.seq++
		s.sessionID = fmt.Sprintf("buf-%d", s.seq)
		s.revisions = nil
	}
	if s.draftText != "" {
		s.pushRevisionLocked(domain.BufferRevision{
			Rev:         s.draftRev,
			Source:      domain.RevSTT,
			Text:        s.draftText,
			CreatedAtMS: s.now().UnixMilli(),
		})
	}
	s.draftText = strings.TrimSpace(text)
	s.draftRev++
	s.lastSyncedRev = 0
	s.lastSyncedText = ""
	s.pendingSpeech = ""
	s.lastSummary = ""
	s.diffHighlights = nil
	s.conflict = nil
	s.retryAvailable = false
	s.initialTarget = target
	s.activeTarget = target
	s.targetPinned = false
	if s.roundCount < 1 {
		s.roundCount = 1
	}
	s.phase = domain.BufferEditing
	s.visible = true
	s.msg = domain.Message{}
	return s.snapshotLocked()
}

// CancelRecording returns to BufferEditing when a draft exists, otherwise BufferClosed.
func (s *Session) CancelRecording() domain.BufferSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mergeGen++
	s.pendingSpeech = ""
	if s.roundCount > 0 {
		s.roundCount--
	}
	if s.draftText != "" {
		s.phase = domain.BufferEditing
		s.visible = true
		s.msg = domain.Message{}
	} else {
		s.phase = domain.BufferClosed
		s.visible = false
		s.sessionID = ""
		s.roundCount = 0
		s.msg = domain.Message{}
	}
	return s.snapshotLocked()
}

// CompleteRound1 writes the initial STT result into DraftText and enters BufferEditing.
func (s *Session) CompleteRound1(speech string) domain.BufferSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessionID == "" {
		s.seq++
		s.sessionID = fmt.Sprintf("buf-%d", s.seq)
	}
	s.mergeGen++
	s.draftText = strings.TrimSpace(speech)
	s.draftRev++
	s.lastSyncedRev = 0
	s.lastSyncedText = ""
	s.pendingSpeech = ""
	s.lastSummary = ""
	s.diffHighlights = nil
	s.conflict = nil
	s.retryAvailable = false
	if s.roundCount < 1 {
		s.roundCount = 1
	}
	s.phase = domain.BufferEditing
	s.visible = true
	s.msg = domain.Message{}
	return s.snapshotLocked()
}

// BeginMerge captures baseRev, advances mergeGen, and enters BufferMerging.
func (s *Session) BeginMerge(speech string) (MergeRequest, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessionID == "" {
		s.seq++
		s.sessionID = fmt.Sprintf("buf-%d", s.seq)
	}
	s.mergeGen++
	gen := s.mergeGen
	s.pendingSpeech = strings.TrimSpace(speech)
	s.conflict = nil
	s.phase = domain.BufferMerging
	s.visible = true
	s.msg = domain.Message{Key: "buffer.merging"}

	target := s.effectiveTargetLocked()
	req := MergeRequest{
		SessionID:    s.sessionID,
		BaseRev:      s.draftRev,
		CurrentDraft: s.draftText,
		SameDraft:    s.sameDraftLocked(),
		NewSpeech:    s.pendingSpeech,
		AppName:      target.AppName,
		BundleID:     target.BundleID,
	}
	return req, gen
}

// ApplyMergeResult applies an AI merge only when SessionID and MergeGen still
// match. If the user edited the draft while merging (DraftRev != baseRev), it
// records a BufferConflict instead of overwriting user edits.
func (s *Session) ApplyMergeResult(sessionID string, gen, baseRev uint64, res MergeResult) (applied, conflicted bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sessionID != s.sessionID || gen != s.mergeGen {
		return false, false
	}
	if res.Driver != "" {
		s.driver = res.Driver
	}
	if res.Model != "" {
		s.model = res.Model
	}
	s.cacheHitPct = CacheHitPct(res.InputTokens, res.CachedTokens)

	if s.draftRev != baseRev {
		s.conflict = &domain.BufferConflict{
			BaseRev:   baseRev,
			Proposed:  res.MergedText,
			Summary:   res.Summary,
			NewSpeech: s.pendingSpeech,
		}
		s.phase = domain.BufferEditing
		s.visible = true
		s.msg = domain.Message{Key: "buffer.conflict"}
		return false, true
	}

	oldDraft := s.draftText
	nowMS := s.now().UnixMilli()
	s.pushRevisionLocked(domain.BufferRevision{
		Rev:         s.draftRev,
		Source:      domain.RevAIMerge,
		Text:        oldDraft,
		Summary:     res.Summary,
		CreatedAtMS: nowMS,
	})
	s.draftText = res.MergedText
	s.draftRev++
	s.lastSyncedRev = s.draftRev
	s.lastSyncedText = res.MergedText
	s.lastSummary = res.Summary
	s.diffHighlights = ComputeDiffHighlights(oldDraft, res.MergedText, s.draftRev, nowMS)
	s.pendingSpeech = ""
	s.conflict = nil
	s.retryAvailable = false
	s.phase = domain.BufferEditing
	s.visible = true
	s.msg = domain.Message{}
	return true, false
}

// FallbackMerge safely appends pendingSpeech verbatim when AI merge is skipped,
// times out, or fails. It records retry metadata so RetryBufferMerge can
// re-attempt the AI merge without double-appending.
func (s *Session) FallbackMerge(sessionID string, gen uint64, msg domain.Message) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sessionID != s.sessionID || gen != s.mergeGen {
		return false
	}
	s.mergeGen++
	oldDraft := s.draftText
	speech := s.pendingSpeech
	s.retryBaseDraft = oldDraft
	s.retrySpeech = speech
	s.retryAvailable = strings.TrimSpace(speech) != ""
	s.draftText = FallbackAppend(oldDraft, speech)
	s.draftRev++
	s.retryAppendedRev = s.draftRev
	s.lastSyncedRev = 0
	s.lastSyncedText = ""
	s.pendingSpeech = ""
	s.diffHighlights = nil
	s.conflict = nil
	s.phase = domain.BufferEditing
	s.visible = true
	s.msg = msg
	return true
}

// SkipMerge aborts an in-flight merge and falls back to verbatim append.
func (s *Session) SkipMerge() bool {
	s.mu.Lock()
	if s.phase != domain.BufferMerging {
		s.mu.Unlock()
		return false
	}
	sid, gen := s.sessionID, s.mergeGen
	s.mu.Unlock()
	return s.FallbackMerge(sid, gen, domain.Message{Key: "buffer.mergeSkipped"})
}

// PrepareRetryMerge restores the pre-fallback draft (if unedited since
// fallback) and transitions back into BufferMerging with the saved speech.
func (s *Session) PrepareRetryMerge() (MergeRequest, uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.retryAvailable || strings.TrimSpace(s.retrySpeech) == "" {
		return MergeRequest{}, 0, false
	}
	if s.phase == domain.BufferMerging || s.phase == domain.BufferRecording || s.phase == domain.BufferSending {
		return MergeRequest{}, 0, false
	}
	speech := s.retrySpeech
	if s.draftRev == s.retryAppendedRev {
		s.draftText = s.retryBaseDraft
		s.draftRev++
		s.lastSyncedRev = 0
		s.lastSyncedText = ""
	}
	s.retryAvailable = false
	s.mergeGen++
	gen := s.mergeGen
	s.pendingSpeech = speech
	s.conflict = nil
	s.phase = domain.BufferMerging
	s.visible = true
	s.msg = domain.Message{Key: "buffer.merging"}

	target := s.effectiveTargetLocked()
	return MergeRequest{
		SessionID:    s.sessionID,
		BaseRev:      s.draftRev,
		CurrentDraft: s.draftText,
		SameDraft:    s.sameDraftLocked(),
		NewSpeech:    speech,
		AppName:      target.AppName,
		BundleID:     target.BundleID,
	}, gen, true
}

// ApplyUserEdit updates DraftText and increments DraftRev WITHOUT advancing
// mergeGen, so any in-flight AI merge detects the edit as a BufferConflict.
func (s *Session) ApplyUserEdit(text string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if text == s.draftText && s.phase != domain.BufferError {
		return false
	}
	if text != s.draftText {
		s.draftText = text
		s.draftRev++
		s.diffHighlights = nil
		s.lastSummary = ""
		s.retryAvailable = false
	}
	if s.phase == domain.BufferError {
		s.phase = domain.BufferEditing
		s.msg = domain.Message{}
	}
	return true
}

// ResolveConflict applies or discards a pending BufferConflict.
func (s *Session) ResolveConflict(apply bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conflict == nil {
		return false
	}
	c := *s.conflict
	s.conflict = nil
	if apply {
		oldDraft := s.draftText
		nowMS := s.now().UnixMilli()
		s.pushRevisionLocked(domain.BufferRevision{
			Rev:         s.draftRev,
			Source:      domain.RevAIMerge,
			Text:        oldDraft,
			Summary:     c.Summary,
			CreatedAtMS: nowMS,
		})
		s.draftText = c.Proposed
		s.draftRev++
		s.lastSyncedRev = s.draftRev
		s.lastSyncedText = c.Proposed
		s.lastSummary = c.Summary
		s.diffHighlights = ComputeDiffHighlights(oldDraft, c.Proposed, s.draftRev, nowMS)
	}
	s.pendingSpeech = ""
	s.phase = domain.BufferEditing
	s.msg = domain.Message{}
	return true
}

// UndoRevision pops the latest boundary revision (AI merge or clear) and
// restores the previous draft text.
func (s *Session) UndoRevision() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.revisions) == 0 {
		return false
	}
	top := s.revisions[len(s.revisions)-1]
	s.revisions = s.revisions[:len(s.revisions)-1]
	s.mergeGen++
	s.draftText = top.Text
	s.draftRev++
	s.lastSyncedRev = 0
	s.lastSyncedText = ""
	s.pendingSpeech = ""
	s.lastSummary = ""
	s.diffHighlights = nil
	s.conflict = nil
	s.retryAvailable = false
	s.phase = domain.BufferEditing
	s.visible = true
	s.msg = domain.Message{}
	return true
}

// Clear empties the draft while pushing a RevClear snapshot onto the undo stack
// so an accidental clear can be reverted with UndoRevision.
func (s *Session) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mergeGen++
	if s.draftText != "" {
		s.pushRevisionLocked(domain.BufferRevision{
			Rev:         s.draftRev,
			Source:      domain.RevClear,
			Text:        s.draftText,
			CreatedAtMS: s.now().UnixMilli(),
		})
	}
	s.draftText = ""
	s.draftRev++
	s.lastSyncedRev = 0
	s.lastSyncedText = ""
	s.pendingSpeech = ""
	s.lastSummary = ""
	s.diffHighlights = nil
	s.conflict = nil
	s.retryAvailable = false
	s.roundCount = 0
	s.phase = domain.BufferEditing
	s.visible = true
	s.msg = domain.Message{}
}

// Close hides the buffer window without discarding a non-empty draft.
func (s *Session) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.visible = false
	if strings.TrimSpace(s.draftText) == "" && s.phase != domain.BufferRecording && s.phase != domain.BufferMerging {
		s.phase = domain.BufferClosed
		s.msg = domain.Message{}
		s.sessionID = ""
		s.revisions = nil
		s.roundCount = 0
	}
}

// SetTargetPinned locks or unlocks delivery to InitialTarget.
func (s *Session) SetTargetPinned(pinned bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.targetPinned = pinned
	if pinned {
		s.activeTarget = s.initialTarget
	}
}

// UpdateActiveTarget follows frontmost external app changes while unpinned,
// clearing TargetToken for switched apps and restoring InitialTarget if the
// user switches back to it.
func (s *Session) UpdateActiveTarget(app domain.ActiveAppContext, selfPID int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if app.ProcessID == 0 && strings.TrimSpace(app.BundleID) == "" {
		return false
	}
	if selfPID > 0 && app.ProcessID == selfPID {
		return false
	}
	if s.targetPinned {
		return false
	}
	if sameTargetApp(s.activeTarget, app) {
		return false
	}
	if sameTargetApp(s.initialTarget, app) {
		s.activeTarget = s.initialTarget
		return true
	}
	app.TargetToken = ""
	s.activeTarget = app
	return true
}

// BeginSend hides the window, locks the sending phase, and returns the target
// app and final text to inject.
func (s *Session) BeginSend(finalText string) (target domain.ActiveAppContext, text string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	text = finalText
	if strings.TrimSpace(text) == "" {
		text = s.draftText
	}
	if strings.TrimSpace(text) == "" {
		return domain.ActiveAppContext{}, "", false
	}
	s.mergeGen++
	s.draftText = text
	s.draftRev++
	s.conflict = nil
	s.pendingSpeech = ""
	s.visible = false
	s.phase = domain.BufferSending
	s.msg = domain.Message{Key: "buffer.sending"}
	return s.effectiveTargetLocked(), text, true
}

// CompleteSend clears the draft after confirmed insertion and either closes or
// keeps the empty buffer visible according to keepOpen.
func (s *Session) CompleteSend(keepOpen bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mergeGen++
	s.draftText = ""
	s.draftRev++
	s.lastSyncedRev = 0
	s.lastSyncedText = ""
	s.pendingSpeech = ""
	s.lastSummary = ""
	s.diffHighlights = nil
	s.conflict = nil
	s.revisions = nil
	s.retryAvailable = false
	s.roundCount = 0
	s.sessionID = ""
	s.msg = domain.Message{Key: "buffer.sent"}
	if keepOpen {
		s.visible = true
		s.phase = domain.BufferEditing
	} else {
		s.visible = false
		s.phase = domain.BufferClosed
	}
}

// FailSend preserves the complete draft and re-shows the buffer window with an
// inline error message.
func (s *Session) FailSend(msg domain.Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.phase = domain.BufferError
	s.visible = true
	s.msg = msg
}

// SetVisible restores visibility of an existing buffer (for example when a user
// reopens a stashed draft).
func (s *Session) SetVisible(visible bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.visible = visible
	if visible && s.phase == domain.BufferClosed && strings.TrimSpace(s.draftText) != "" {
		s.phase = domain.BufferEditing
	}
}

func (s *Session) effectiveTargetLocked() domain.ActiveAppContext {
	if s.targetPinned {
		return s.initialTarget
	}
	if s.activeTarget.ProcessID != 0 || strings.TrimSpace(s.activeTarget.BundleID) != "" {
		return s.activeTarget
	}
	return s.initialTarget
}

func (s *Session) pushRevisionLocked(rev domain.BufferRevision) {
	if len(s.revisions) >= MaxRevisionStack {
		copy(s.revisions, s.revisions[1:])
		s.revisions[len(s.revisions)-1] = rev
		return
	}
	s.revisions = append(s.revisions, rev)
}

func sameTargetApp(a, b domain.ActiveAppContext) bool {
	if a.ProcessID != 0 && b.ProcessID != 0 {
		return a.ProcessID == b.ProcessID
	}
	ba := strings.TrimSpace(a.BundleID)
	bb := strings.TrimSpace(b.BundleID)
	return ba != "" && bb != "" && ba == bb
}

// ComputeDiffHighlights projects oldText -> newText into ordered CanvasSpans
// using canvas.ComputeTokenDiff (backed by canvas.TokenizeMixed) so the UI can
// highlight inserted/replaced spans while concatenating cleanly to newText.
func ComputeDiffHighlights(oldText, newText string, opSeq uint64, createdMS int64) []domain.CanvasSpan {
	if newText == "" {
		return nil
	}
	if oldText == newText {
		return []domain.CanvasSpan{{Text: newText, Kind: "text"}}
	}
	ops, _ := canvas.ComputeTokenDiff(oldText, newText)
	if len(ops) == 0 {
		return []domain.CanvasSpan{{Text: newText, Kind: "text"}}
	}
	spans := make([]domain.CanvasSpan, 0, len(ops))
	for _, op := range ops {
		switch op.Type {
		case "equal":
			if op.New != "" {
				spans = append(spans, domain.CanvasSpan{
					Text: op.New,
					Kind: "text",
				})
			}
		case "insert":
			if op.New != "" {
				spans = append(spans, domain.CanvasSpan{
					Text:      op.New,
					Kind:      "correction",
					OpSeq:     opSeq,
					CreatedMS: createdMS,
				})
			}
		case "replace":
			if op.New != "" {
				spans = append(spans, domain.CanvasSpan{
					Text:      op.New,
					Kind:      "correction",
					Original:  op.Old,
					OpSeq:     opSeq,
					CreatedMS: createdMS,
				})
			}
		}
	}
	return spans
}
