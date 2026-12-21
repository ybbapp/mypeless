package phonemic

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
)

const maxAppSwitchDelta = 16

type remoteAppSwitcher interface {
	AppSwitcherAvailable(context.Context) bool
	AppSwitchBegin(context.Context) error
	AppSwitchStep(context.Context, int) error
	AppSwitchKeepalive(context.Context) error
	AppSwitchCommit(context.Context) error
	AppSwitchCancel(context.Context) error
}

type remoteAppSwitcherAutoCancel interface {
	SetAppSwitchAutoCancel(context.Context, func(reason string))
}

type appSwitchStateMessage struct {
	Type   string `json:"type"`
	ID     uint32 `json:"id"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

type appSwitchSession struct {
	peer    *peer
	dc      *webrtc.DataChannel
	epoch   uint64
	id      uint32
	nextSeq uint32
}

// appSwitchCoordinator owns the desktop-side protocol state for Cmd+Tab switching.
// Its mutex is strictly a leaf lock: it must never acquire Service.mu or remoteSession.mu,
// nor perform network sends while locked, so lifecycle hooks (disconnect, handover, disable)
// can cancel held modifier keys synchronously without deadlock.
type appSwitchCoordinator struct {
	mu        sync.Mutex
	switcher  remoteAppSwitcher
	active    *appSwitchSession
	lastDC    *webrtc.DataChannel
	lastEpoch uint64
	highWater uint32
}

func sendAppSwitchState(dc *webrtc.DataChannel, id uint32, state, reason string) {
	if dc == nil || id == 0 || dc.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	data, err := json.Marshal(appSwitchStateMessage{
		Type:   "app-switch-state",
		ID:     id,
		State:  state,
		Reason: reason,
	})
	if err == nil {
		_ = dc.SendText(string(data))
	}
}

func (c *appSwitchCoordinator) setBackend(desktop domain.RemoteDesktop) {
	dc, id := c.cancelNow()
	if dc != nil && id != 0 {
		sendAppSwitchState(dc, id, "ended", "backend_replaced")
	}

	c.mu.Lock()
	old := c.switcher
	sw, _ := desktop.(remoteAppSwitcher)
	c.switcher = sw
	c.mu.Unlock()

	if old != nil {
		if ac, ok := old.(remoteAppSwitcherAutoCancel); ok {
			ac.SetAppSwitchAutoCancel(context.Background(), nil)
		}
	}
	if ac, ok := desktop.(remoteAppSwitcherAutoCancel); ok {
		ac.SetAppSwitchAutoCancel(context.Background(), c.handleBackendAutoCancel)
	}
}

func (c *appSwitchCoordinator) available(enabled, accessibility bool) bool {
	if !enabled || !accessibility {
		return false
	}
	c.mu.Lock()
	sw := c.switcher
	c.mu.Unlock()
	return sw != nil && sw.AppSwitcherAvailable(context.Background())
}

func (c *appSwitchCoordinator) isActive() bool {
	c.mu.Lock()
	active := c.active != nil
	c.mu.Unlock()
	return active
}

func (c *appSwitchCoordinator) cancelNow() (*webrtc.DataChannel, uint32) {
	c.mu.Lock()
	cur := c.active
	sw := c.switcher
	if cur != nil {
		c.active = nil
		if c.lastDC == cur.dc && c.lastEpoch == cur.epoch && cur.id > c.highWater {
			c.highWater = cur.id
		}
	}
	if sw != nil && cur != nil {
		_ = sw.AppSwitchCancel(context.Background())
	}
	c.mu.Unlock()
	if cur == nil {
		return nil, 0
	}
	return cur.dc, cur.id
}

func (c *appSwitchCoordinator) cancelAndNotify(reason string, async bool) {
	dc, id := c.cancelNow()
	if dc == nil || id == 0 {
		return
	}
	if async {
		go sendAppSwitchState(dc, id, "ended", reason)
	} else {
		sendAppSwitchState(dc, id, "ended", reason)
	}
}

func (c *appSwitchCoordinator) cancelForPeer(p *peer, reason string, async bool) {
	c.mu.Lock()
	cur := c.active
	if cur == nil || (p != nil && cur.peer != p) {
		c.mu.Unlock()
		return
	}
	sw := c.switcher
	c.active = nil
	if c.lastDC == cur.dc && c.lastEpoch == cur.epoch && cur.id > c.highWater {
		c.highWater = cur.id
	}
	if sw != nil {
		_ = sw.AppSwitchCancel(context.Background())
	}
	c.mu.Unlock()

	if async {
		go sendAppSwitchState(cur.dc, cur.id, "ended", reason)
	} else {
		sendAppSwitchState(cur.dc, cur.id, "ended", reason)
	}
}

func (c *appSwitchCoordinator) handleBackendAutoCancel(reason string) {
	c.mu.Lock()
	cur := c.active
	if cur == nil {
		c.mu.Unlock()
		return
	}
	c.active = nil
	if c.lastDC == cur.dc && c.lastEpoch == cur.epoch && cur.id > c.highWater {
		c.highWater = cur.id
	}
	c.mu.Unlock()
	if reason == "" {
		reason = "timeout"
	}
	log.Printf("phonemic: app-switch auto-cancel id=%d reason=%s", cur.id, reason)
	go sendAppSwitchState(cur.dc, cur.id, "ended", reason)
}

func appSwitchErrorReason(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, domain.ErrPermissionRequired):
		return "permission_required"
	case errors.Is(err, domain.ErrBusy):
		return "busy"
	case errors.Is(err, errors.ErrUnsupported):
		return "unsupported"
	default:
		return "failed"
	}
}

func (c *appSwitchCoordinator) handle(
	ctx context.Context,
	p *peer,
	dc *webrtc.DataChannel,
	epoch uint64,
	enabled, accessibility bool,
	msg remoteCommand,
	beforeBegin func(),
) (committed bool) {
	var reply *appSwitchStateMessage
	var staleCancelDC *webrtc.DataChannel
	var staleCancelID uint32

	c.mu.Lock()
	sw := c.switcher

	// Reject packets stamped with a strictly older control epoch.
	if c.lastEpoch != 0 && epoch < c.lastEpoch {
		reply = &appSwitchStateMessage{Type: "app-switch-state", ID: msg.SwitchID, State: "error", Reason: "stale"}
		c.mu.Unlock()
		sendAppSwitchState(dc, reply.ID, reply.State, reply.Reason)
		return false
	}

	// Track high-water mark per (dc, epoch). Switching dc or epoch resets it
	// and cancels any lingering session from a prior channel/epoch.
	if c.lastDC != dc || c.lastEpoch != epoch {
		if c.active != nil {
			staleCancelDC, staleCancelID = c.active.dc, c.active.id
			c.active = nil
			if sw != nil {
				_ = sw.AppSwitchCancel(context.Background())
			}
		}
		c.lastDC = dc
		c.lastEpoch = epoch
		c.highWater = 0
	}

	if !enabled || !accessibility || sw == nil {
		reason := "unsupported"
		if !enabled {
			reason = "disabled"
		} else if !accessibility {
			reason = "permission_required"
		}
		if c.active != nil {
			staleCancelDC, staleCancelID = c.active.dc, c.active.id
			c.active = nil
			if sw != nil {
				_ = sw.AppSwitchCancel(context.Background())
			}
		}
		reply = &appSwitchStateMessage{Type: "app-switch-state", ID: msg.SwitchID, State: "error", Reason: reason}
		c.mu.Unlock()
		if staleCancelDC != nil && staleCancelID != 0 && (staleCancelDC != dc || staleCancelID != msg.SwitchID) {
			sendAppSwitchState(staleCancelDC, staleCancelID, "ended", reason)
		}
		sendAppSwitchState(dc, reply.ID, reply.State, reply.Reason)
		return false
	}

	switch msg.Action {
	case "begin":
		switch {
		case msg.SwitchID == 0 || msg.SwitchID <= c.highWater:
			reply = &appSwitchStateMessage{Type: "app-switch-state", ID: msg.SwitchID, State: "error", Reason: "stale"}
		case c.active != nil:
			reply = &appSwitchStateMessage{Type: "app-switch-state", ID: msg.SwitchID, State: "error", Reason: "busy"}
		case msg.SwitchSeq > 1:
			reply = &appSwitchStateMessage{Type: "app-switch-state", ID: msg.SwitchID, State: "error", Reason: "invalid_sequence"}
		default:
			if beforeBegin != nil {
				beforeBegin()
			}
			if err := sw.AppSwitchBegin(ctx); err != nil {
				reason := appSwitchErrorReason(err)
				log.Printf("phonemic: app-switch begin failed id=%d seq=%d reason=%s err=%v", msg.SwitchID, msg.SwitchSeq, reason, err)
				reply = &appSwitchStateMessage{Type: "app-switch-state", ID: msg.SwitchID, State: "error", Reason: reason}
			} else {
				c.active = &appSwitchSession{
					peer:    p,
					dc:      dc,
					epoch:   epoch,
					id:      msg.SwitchID,
					nextSeq: msg.SwitchSeq + 1,
				}
				c.highWater = msg.SwitchID
				log.Printf("phonemic: app-switch started id=%d seq=%d", msg.SwitchID, msg.SwitchSeq)
				reply = &appSwitchStateMessage{Type: "app-switch-state", ID: msg.SwitchID, State: "started"}
			}
		}

	case "step", "keepalive", "commit", "cancel":
		cur := c.active
		if cur == nil || cur.peer != p || cur.dc != dc || cur.epoch != epoch || cur.id != msg.SwitchID {
			if cur == nil && msg.Action == "cancel" && msg.SwitchID > 0 && msg.SwitchID <= c.highWater {
				// Idempotent cancellation of an already-ended gesture.
				reply = &appSwitchStateMessage{Type: "app-switch-state", ID: msg.SwitchID, State: "ended", Reason: "already_ended"}
			} else {
				reply = &appSwitchStateMessage{Type: "app-switch-state", ID: msg.SwitchID, State: "error", Reason: "stale"}
			}
			break
		}
		if msg.SwitchSeq < cur.nextSeq {
			reply = &appSwitchStateMessage{Type: "app-switch-state", ID: msg.SwitchID, State: "error", Reason: "stale"}
			break
		}
		if msg.SwitchSeq > cur.nextSeq {
			// Sequence gap detected: cancel immediately to prevent committing a wrong app.
			log.Printf("phonemic: app-switch sequence gap id=%d action=%s got=%d want=%d", msg.SwitchID, msg.Action, msg.SwitchSeq, cur.nextSeq)
			c.active = nil
			_ = sw.AppSwitchCancel(context.Background())
			reply = &appSwitchStateMessage{Type: "app-switch-state", ID: msg.SwitchID, State: "ended", Reason: "sequence_gap"}
			break
		}
		cur.nextSeq++

		switch msg.Action {
		case "step":
			if err := sw.AppSwitchStep(ctx, msg.SwitchDelta); err != nil {
				reason := appSwitchErrorReason(err)
				log.Printf("phonemic: app-switch step failed id=%d seq=%d delta=%d reason=%s err=%v", msg.SwitchID, msg.SwitchSeq, msg.SwitchDelta, reason, err)
				c.active = nil
				_ = sw.AppSwitchCancel(context.Background())
				reply = &appSwitchStateMessage{Type: "app-switch-state", ID: msg.SwitchID, State: "ended", Reason: reason}
			} else {
				log.Printf("phonemic: app-switch step id=%d seq=%d delta=%d", msg.SwitchID, msg.SwitchSeq, msg.SwitchDelta)
			}
		case "keepalive":
			if err := sw.AppSwitchKeepalive(ctx); err != nil {
				reason := appSwitchErrorReason(err)
				log.Printf("phonemic: app-switch keepalive failed id=%d seq=%d reason=%s err=%v", msg.SwitchID, msg.SwitchSeq, reason, err)
				c.active = nil
				_ = sw.AppSwitchCancel(context.Background())
				reply = &appSwitchStateMessage{Type: "app-switch-state", ID: msg.SwitchID, State: "ended", Reason: reason}
			}
		case "commit":
			c.active = nil
			if err := sw.AppSwitchCommit(ctx); err != nil {
				reason := appSwitchErrorReason(err)
				log.Printf("phonemic: app-switch commit failed id=%d seq=%d reason=%s err=%v", msg.SwitchID, msg.SwitchSeq, reason, err)
				_ = sw.AppSwitchCancel(context.Background())
				reply = &appSwitchStateMessage{Type: "app-switch-state", ID: msg.SwitchID, State: "ended", Reason: reason}
			} else {
				committed = true
				log.Printf("phonemic: app-switch committed id=%d seq=%d", msg.SwitchID, msg.SwitchSeq)
				reply = &appSwitchStateMessage{Type: "app-switch-state", ID: msg.SwitchID, State: "ended", Reason: "committed"}
			}
		case "cancel":
			c.active = nil
			_ = sw.AppSwitchCancel(context.Background())
			log.Printf("phonemic: app-switch cancelled id=%d seq=%d", msg.SwitchID, msg.SwitchSeq)
			reply = &appSwitchStateMessage{Type: "app-switch-state", ID: msg.SwitchID, State: "ended", Reason: "cancelled"}
		}
	}

	c.mu.Unlock()

	if staleCancelDC != nil && staleCancelID != 0 {
		sendAppSwitchState(staleCancelDC, staleCancelID, "ended", "replaced")
	}
	if reply != nil {
		sendAppSwitchState(dc, reply.ID, reply.State, reply.Reason)
	}
	return committed
}
