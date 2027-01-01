package phonemic

import (
	"encoding/json"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

// Common fallback for desktop builds without the macOS AX implementation.
const supportsShareFocus = runtime.GOOS == "darwin"

// Keep the capability on the live peer handshake, independent of discovery caches.
func (h hostInfoMessage) MarshalJSON() ([]byte, error) {
	type base hostInfoMessage
	var caps []string
	if supportsShareFocus {
		caps = []string{domain.ShareFocusCapability}
	}
	return json.Marshal(struct {
		base
		Caps []string `json:"caps,omitempty"`
	}{base(h), caps})
}

type shareReceipt struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

// Send runs under the native injection lock. Avoid taking remote.mu from
// there, since ordinary remote commands acquire these locks in reverse order.
type shareBackend struct{ domain.ShareDesktop }

func (remote *remoteSession) updateShareBackend() {
	desk, ok := remote.desktop.(domain.ShareDesktop)
	if supportsShareFocus && ok && remote.enabled && remote.accessibility {
		remote.shareBackend.Store(&shareBackend{desk})
	} else {
		remote.shareBackend.Store(nil)
	}
}

type peerShare struct {
	backend     *shareBackend
	mu          sync.Mutex
	focus       domain.ShareFocus
	timer       *time.Timer
	batch, id   string
	epoch       uint64
	next, count int
	text        strings.Builder
	receipts    map[string]shareReceipt
}

func (q *peerShare) clearLocked() {
	if q.timer != nil {
		q.timer.Stop()
		q.timer = nil
	}
	if q.focus != nil {
		q.focus.Close()
		q.focus = nil
	}
	q.backend = nil
	q.batch, q.id = "", ""
	q.next = 0
	q.text.Reset()
}

func (q *peerShare) releaseEpoch(epoch uint64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.epoch == epoch {
		q.clearLocked()
	}
}

func (q *peerShare) cancel(batch string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if batch == "" || batch == q.batch {
		q.clearLocked()
	}
}

func (s *Service) shareDesktop(room *pairing, p *peer, dc *webrtc.DataChannel, file bool, epoch uint64) *shareBackend {
	s.mu.Lock()
	defer s.mu.Unlock()
	channel := p.control
	if file {
		channel = p.file
	}
	if s.room != room || room.controller != p || s.remote.controlEpoch.Load() != epoch || p.controlEpoch != epoch || p.ctx.Err() != nil || channel != dc || !channelOpen(dc) {
		return nil
	}
	return s.remote.shareBackend.Load()
}

// Capture before receiving the first payload. A focus change during transfer must fail.
func (q *peerShare) begin(p *peer, desk *shareBackend, batch, id string, index, count int, epoch uint64) bool {
	if desk == nil {
		return false
	}
	if index == 0 {
		if q.batch == batch {
			return false
		}
		q.clearLocked()
		focus, err := desk.CaptureShareFocus(p.ctx)
		if err != nil || focus == nil {
			return false
		}
		q.backend = desk
		q.focus, q.batch, q.id, q.count, q.epoch = focus, batch, id, count, epoch
		var timer *time.Timer
		timer = time.AfterFunc(2*time.Minute, func() {
			q.mu.Lock()
			defer q.mu.Unlock()
			if q.timer == timer {
				q.clearLocked()
			}
		})
		q.timer = timer
	}
	return q.backend == desk && q.focus != nil && q.batch == batch && q.id == id && q.next == index && q.count == count && q.epoch == epoch
}

func (s *Service) beginFocusFile(room *pairing, p *peer, dc *webrtc.DataChannel, c fileControlMessage) bool {
	q := &p.fileRx.share
	q.mu.Lock()
	defer q.mu.Unlock()
	s.mu.Lock()
	epoch := p.controlEpoch
	s.mu.Unlock()
	return q.begin(p, s.shareDesktop(room, p, dc, true, epoch), c.BatchID, "", c.Index, c.Count, epoch)
}

func (s *Service) pasteFocusFile(room *pairing, p *peer, dc *webrtc.DataChannel, cur *activeFileTransfer) bool {
	q := &p.fileRx.share
	q.mu.Lock()
	defer q.mu.Unlock()
	c := cur.focus
	if q.focus == nil || q.batch != c.BatchID || q.id != "" || q.next != c.Index || q.count != c.Count {
		return false
	}
	check := func() bool { return s.shareDesktop(room, p, dc, true, q.epoch) == q.backend }
	ok := check() && q.focus.Send(p.ctx, "", cur.path, cur.mime, check) == nil
	q.next++
	if !ok || q.next == q.count {
		q.clearLocked()
	} else {
		q.timer.Reset(2 * time.Minute)
	}
	return ok
}

func (s *Service) receiveShareText(room *pairing, p *peer, dc *webrtc.DataChannel, m remoteCommand) {
	if p.fileRx == nil {
		return
	}
	q := &p.fileRx.share
	q.mu.Lock()
	defer q.mu.Unlock()
	reply := func(r shareReceipt) { data, _ := json.Marshal(r); _ = dc.SendText(string(data)) }
	if r, ok := q.receipts[m.ShareID]; ok {
		reply(r)
		return
	}
	check := func() *shareBackend { return s.shareDesktop(room, p, dc, false, m.ControlEpoch) }
	result := shareReceipt{Type: "share-result", ID: m.ShareID, Error: "focus_unavailable"}
	if q.begin(p, check(), m.BatchID, m.ShareID, m.Index, m.Count, m.ControlEpoch) && q.text.Len()+len(m.Text) <= 65536 {
		q.text.WriteString(m.Text)
		q.next++
		if q.next < q.count {
			return
		}
		text := q.text.String()
		if strings.TrimSpace(text) != "" && q.focus.Send(p.ctx, text, "", "", func() bool { return check() == q.backend }) == nil {
			result.OK = true
			result.Error = ""
		}
	}
	q.clearLocked()
	if q.receipts == nil {
		q.receipts = make(map[string]shareReceipt)
	}
	q.receipts[m.ShareID] = result
	time.AfterFunc(2*time.Minute, func() { q.mu.Lock(); delete(q.receipts, m.ShareID); q.mu.Unlock() })
	reply(result)
}
