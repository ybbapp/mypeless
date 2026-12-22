// Package clipsync implements the cross-device clipboard synchronization engine
// with SHA-256 deduplication, echo suppression, Apple Handoff conflict avoidance,
// smart per-platform policies, and a bounded recent history ring.
package clipsync

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/ybbapp/mypeless/internal/domain"
)

const (
	// DefaultHistoryLimit is the default capacity of the recent clipboard ring.
	DefaultHistoryLimit = 10
	// DefaultEchoSuppressWindow suppresses local re-broadcasts after applying a remote item.
	DefaultEchoSuppressWindow = 4 * time.Second
	// DefaultStaleSkewTolerance ignores older remote packets lagging behind a newer local copy.
	DefaultStaleSkewTolerance = 1500 * time.Millisecond
	// DefaultOwnWriteSuppress suppresses Mypeless's own temporary clipboard writes.
	DefaultOwnWriteSuppress = 4 * time.Second
)

// Config configures a clipboard synchronization Engine.
type Config struct {
	SelfDeviceID       string
	SelfName           string
	SelfPlatform       string
	Mode               domain.ClipboardSyncMode
	HistoryLimit       int
	EchoSuppressWindow time.Duration
	StaleSkewTolerance time.Duration
	OwnWriteSuppress   time.Duration
	Now                func() time.Time
}

// Engine coordinates local and remote clipboard updates without echo loops or
// Handoff conflicts. All methods are safe for concurrent use.
type Engine struct {
	mu                 sync.Mutex
	selfDeviceID       string
	selfName           string
	selfPlatform       string
	mode               domain.ClipboardSyncMode
	historyLimit       int
	echoSuppressWindow time.Duration
	staleSkewTolerance time.Duration
	ownWriteSuppress   time.Duration
	now                func() time.Time

	lastLocalHash    string
	lastLocalAt      time.Time
	lastAppliedHash  string
	lastAppliedUntil time.Time
	suppressedWrites map[string]time.Time
	history          []domain.ClipboardSyncItem
}

// NewEngine creates a new clipboard sync engine with safe defaults.
func NewEngine(cfg Config) *Engine {
	historyLimit := cfg.HistoryLimit
	if historyLimit <= 0 {
		historyLimit = DefaultHistoryLimit
	}
	echoWindow := cfg.EchoSuppressWindow
	if echoWindow <= 0 {
		echoWindow = DefaultEchoSuppressWindow
	}
	staleSkew := cfg.StaleSkewTolerance
	if staleSkew <= 0 {
		staleSkew = DefaultStaleSkewTolerance
	}
	ownWriteWindow := cfg.OwnWriteSuppress
	if ownWriteWindow <= 0 {
		ownWriteWindow = DefaultOwnWriteSuppress
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Engine{
		selfDeviceID:       strings.TrimSpace(cfg.SelfDeviceID),
		selfName:           strings.TrimSpace(cfg.SelfName),
		selfPlatform:       domain.NormalizeClipboardPlatform(cfg.SelfPlatform),
		mode:               cfg.Mode.Normalized(),
		historyLimit:       historyLimit,
		echoSuppressWindow: echoWindow,
		staleSkewTolerance: staleSkew,
		ownWriteSuppress:   ownWriteWindow,
		now:                nowFn,
		suppressedWrites:   make(map[string]time.Time),
	}
}

// HashText computes the canonical lowercase hex SHA-256 of text after
// normalizing line endings (\r\n and \r -> \n) so Windows and macOS/mobile
// peers deduplicate identical multiline content.
func HashText(text string) string {
	normalized := normalizeLineEndings(text)
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

func rawHashText(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func normalizeLineEndings(text string) string {
	if !strings.ContainsRune(text, '\r') {
		return text
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.ReplaceAll(text, "\r", "\n")
}

// ShouldAutoWriteForPeer reports whether remote clipboard updates for or from
// peerPlatform should automatically write to the system pasteboard under mode.
//
// In smart mode, non-Apple peers (android, windows, web, linux) auto-write while
// Apple peers (ios, ipados, macos) use non-intrusive offers to avoid Universal
// Clipboard / Handoff conflicts and iOS paste permission prompts.
func ShouldAutoWriteForPeer(mode domain.ClipboardSyncMode, peerPlatform string) bool {
	switch mode.Normalized() {
	case domain.ClipboardSyncAuto:
		return true
	case domain.ClipboardSyncManual, domain.ClipboardSyncOff:
		return false
	case domain.ClipboardSyncSmart:
		switch domain.NormalizeClipboardPlatform(peerPlatform) {
		case "android", "windows", "web", "linux":
			return true
		case "ios", "ipados", "macos", "watchos", "visionos":
			return false
		default:
			return false
		}
	default:
		return false
	}
}

// ShouldAutoWriteForPeer delegates to the package-level policy helper.
func (e *Engine) ShouldAutoWriteForPeer(mode domain.ClipboardSyncMode, peerPlatform string) bool {
	return ShouldAutoWriteForPeer(mode, peerPlatform)
}

// Mode returns the current normalized synchronization mode.
func (e *Engine) Mode() domain.ClipboardSyncMode {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.mode
}

// SetMode updates the synchronization mode.
func (e *Engine) SetMode(mode domain.ClipboardSyncMode) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.mode = mode.Normalized()
}

// SuppressOwnWrite marks text written by Mypeless itself (such as ProtectClipboard
// or dictation paste injection) so the local watcher will not broadcast it.
func (e *Engine) SuppressOwnWrite(text string) {
	if !domain.ValidClipboardSyncText(text) {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	now := e.now()
	e.pruneSuppressedLocked(now)
	hash := HashText(text)
	e.suppressedWrites[hash] = now.Add(e.ownWriteSuppress)
}

// MarkAppliedToLocal records that text was written locally from a remote item
// (for example, when the user accepts a smart-mode offer) so the watcher will
// suppress the immediate echo.
func (e *Engine) MarkAppliedToLocal(text string) {
	if !domain.ValidClipboardSyncText(text) {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	now := e.now()
	hash := HashText(text)
	e.lastAppliedHash = hash
	e.lastAppliedUntil = now.Add(e.echoSuppressWindow)
	e.lastLocalHash = hash
	e.lastLocalAt = now
}

// ObserveLocal inspects a newly observed local clipboard value and decides
// whether it should be broadcast to connected peers.
func (e *Engine) ObserveLocal(text string, concealed bool) (domain.ClipboardSyncItem, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	now := e.now()
	e.pruneSuppressedLocked(now)

	if e.mode == domain.ClipboardSyncOff {
		return domain.ClipboardSyncItem{}, false
	}
	if concealed {
		// Never retain or broadcast concealed/transient clipboard data,
		// and clear lastLocalHash so a later intentional re-copy of an earlier
		// non-secret value can still sync.
		e.lastLocalHash = ""
		e.lastLocalAt = now
		return domain.ClipboardSyncItem{}, false
	}
	if !domain.ValidClipboardSyncText(text) {
		return domain.ClipboardSyncItem{}, false
	}

	hash := HashText(text)

	if exp, ok := e.suppressedWrites[hash]; ok && !now.After(exp) {
		return domain.ClipboardSyncItem{}, false
	}

	if e.lastAppliedHash != "" && hash == e.lastAppliedHash {
		if !now.After(e.lastAppliedUntil) || hash == e.lastLocalHash {
			e.lastLocalHash = hash
			return domain.ClipboardSyncItem{}, false
		}
	}

	if hash == e.lastLocalHash {
		return domain.ClipboardSyncItem{}, false
	}

	e.lastLocalHash = hash
	e.lastLocalAt = now

	if e.mode == domain.ClipboardSyncManual {
		return domain.ClipboardSyncItem{}, false
	}

	item := e.newLocalItemLocked(text, hash, now)
	e.recordHistoryLocked(item)
	return item, true
}

// PrepareManualSend creates and records a local clipboard item for explicit
// user-triggered push, working in manual, smart, and auto modes (refused when off).
func (e *Engine) PrepareManualSend(text string) (domain.ClipboardSyncItem, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.mode == domain.ClipboardSyncOff || !domain.ValidClipboardSyncText(text) {
		return domain.ClipboardSyncItem{}, false
	}

	now := e.now()
	hash := HashText(text)
	e.lastLocalHash = hash
	e.lastLocalAt = now
	item := e.newLocalItemLocked(text, hash, now)
	e.recordHistoryLocked(item)
	return item, true
}

// ReceiveRemote validates an incoming clipboard item from a peer, records it in
// the history ring, and reports whether the caller should apply it to the local
// system clipboard without causing Handoff conflicts or echo loops.
func (e *Engine) ReceiveRemote(item domain.ClipboardSyncItem, localCurrentText string, peerPlatform string) (applyToLocal bool, accepted bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.mode == domain.ClipboardSyncOff {
		return false, false
	}
	if !domain.ValidClipboardSyncText(item.Text) {
		return false, false
	}

	originID := strings.TrimSpace(item.OriginDeviceID)
	if e.selfDeviceID != "" && originID == e.selfDeviceID {
		return false, false
	}

	canonicalHash := HashText(item.Text)
	if given := strings.ToLower(strings.TrimSpace(item.SHA256)); given != "" {
		if given != canonicalHash && given != rawHashText(item.Text) {
			return false, false
		}
	}

	now := e.now()
	origCreatedAtMs := item.CreatedAtMs

	effectivePlatform := strings.TrimSpace(peerPlatform)
	if effectivePlatform == "" {
		effectivePlatform = item.OriginPlatform
	}
	effectivePlatform = domain.NormalizeClipboardPlatform(effectivePlatform)

	normalized := item
	normalized.OriginDeviceID = originID
	normalized.SHA256 = canonicalHash
	normalized.ByteLen = len(item.Text)
	if normalized.ID == "" {
		normalized.ID = uuid.NewString()
	}
	if normalized.Preview == "" {
		normalized.Preview = domain.ClipboardPreview(item.Text, 120)
	}
	if normalized.OriginPlatform == "" {
		normalized.OriginPlatform = effectivePlatform
	} else {
		normalized.OriginPlatform = domain.NormalizeClipboardPlatform(normalized.OriginPlatform)
	}
	if normalized.CreatedAtMs <= 0 {
		normalized.CreatedAtMs = now.UnixMilli()
	}

	e.recordHistoryLocked(normalized)

	// If local clipboard already holds the identical content (for example, Apple
	// Handoff delivered it first), suppress duplicate writes and future echo.
	if localCurrentText != "" && HashText(localCurrentText) == canonicalHash {
		e.lastAppliedHash = canonicalHash
		e.lastAppliedUntil = now.Add(e.echoSuppressWindow)
		e.lastLocalHash = canonicalHash
		return false, true
	}

	// Reject overwriting a newer local clipboard with a noticeably stale remote
	// packet (e.g., slow Handoff/network packet arriving after a local copy).
	if !e.lastLocalAt.IsZero() && origCreatedAtMs > 0 {
		lagMs := e.lastLocalAt.UnixMilli() - origCreatedAtMs
		if lagMs > e.staleSkewTolerance.Milliseconds() {
			return false, true
		}
	}

	if !ShouldAutoWriteForPeer(e.mode, effectivePlatform) {
		return false, true
	}

	e.lastAppliedHash = canonicalHash
	e.lastAppliedUntil = now.Add(e.echoSuppressWindow)
	e.lastLocalHash = canonicalHash
	e.lastLocalAt = now
	return true, true
}

// History returns a snapshot copy of up to 10 (or configured HistoryLimit) most
// recent synced clipboard entries, newest first.
func (e *Engine) History() []domain.ClipboardSyncItem {
	e.mu.Lock()
	defer e.mu.Unlock()

	if len(e.history) == 0 {
		return nil
	}
	out := make([]domain.ClipboardSyncItem, len(e.history))
	copy(out, e.history)
	return out
}

// Latest returns the most recent item in the history ring.
func (e *Engine) Latest() (domain.ClipboardSyncItem, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if len(e.history) == 0 {
		return domain.ClipboardSyncItem{}, false
	}
	return e.history[0], true
}

// FindByID looks up an entry in the history ring by its item ID.
func (e *Engine) FindByID(id string) (domain.ClipboardSyncItem, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	for _, item := range e.history {
		if item.ID == id {
			return item, true
		}
	}
	return domain.ClipboardSyncItem{}, false
}

// FindByHash looks up an entry in the history ring by its SHA-256 digest.
func (e *Engine) FindByHash(sha256Hex string) (domain.ClipboardSyncItem, bool) {
	target := strings.ToLower(strings.TrimSpace(sha256Hex))
	if target == "" {
		return domain.ClipboardSyncItem{}, false
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	for _, item := range e.history {
		if item.SHA256 == target {
			return item, true
		}
	}
	return domain.ClipboardSyncItem{}, false
}

func (e *Engine) newLocalItemLocked(text, hash string, now time.Time) domain.ClipboardSyncItem {
	return domain.ClipboardSyncItem{
		ID:             uuid.NewString(),
		SHA256:         hash,
		Text:           text,
		Preview:        domain.ClipboardPreview(text, 120),
		OriginDeviceID: e.selfDeviceID,
		OriginName:     e.selfName,
		OriginPlatform: e.selfPlatform,
		CreatedAtMs:    now.UnixMilli(),
		ByteLen:        len(text),
	}
}

func (e *Engine) recordHistoryLocked(item domain.ClipboardSyncItem) {
	idx := -1
	for i := range e.history {
		if e.history[i].SHA256 == item.SHA256 {
			idx = i
			break
		}
	}
	if idx >= 0 {
		copy(e.history[1:idx+1], e.history[0:idx])
		e.history[0] = item
		return
	}
	if len(e.history) < e.historyLimit {
		e.history = append(e.history, domain.ClipboardSyncItem{})
		copy(e.history[1:], e.history[:len(e.history)-1])
		e.history[0] = item
		return
	}
	copy(e.history[1:], e.history[:len(e.history)-1])
	e.history[0] = item
}

func (e *Engine) pruneSuppressedLocked(now time.Time) {
	for hash, exp := range e.suppressedWrites {
		if now.After(exp) {
			delete(e.suppressedWrites, hash)
		}
	}
}
