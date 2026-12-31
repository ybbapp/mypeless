package phonemic

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"runtime"
	"strconv"
	"sync"
	"time"
	"weak"

	"github.com/pion/webrtc/v4"
	"github.com/ybbapp/mypeless/internal/domain"
	"github.com/ybbapp/mypeless/internal/imepack"
	"github.com/ybbapp/mypeless/internal/imepack/personal"
)

const defaultIMEPushDebounce = 300 * time.Millisecond

type imePushDebouncer struct {
	mu       sync.Mutex
	debounce time.Duration
	timer    *time.Timer
	running  bool
	pending  bool
	stopped  bool
}

var (
	imePushMu       sync.Mutex
	imePushBySvc    = make(map[weak.Pointer[Service]]*imePushDebouncer)
)

func (s *Service) imePushDebouncer() *imePushDebouncer {
	if s == nil {
		return nil
	}
	wp := weak.Make(s)
	imePushMu.Lock()
	if d, ok := imePushBySvc[wp]; ok {
		imePushMu.Unlock()
		return d
	}
	d := &imePushDebouncer{debounce: defaultIMEPushDebounce}
	imePushBySvc[wp] = d
	closing := s.closing
	runtime.AddCleanup(s, func(key weak.Pointer[Service]) {
		imePushMu.Lock()
		if cur, ok := imePushBySvc[key]; ok {
			cur.stop()
			delete(imePushBySvc, key)
		}
		imePushMu.Unlock()
	}, wp)
	imePushMu.Unlock()

	if closing != nil {
		go func() {
			<-closing
			d.stop()
			imePushMu.Lock()
			if imePushBySvc[wp] == d {
				delete(imePushBySvc, wp)
			}
			imePushMu.Unlock()
		}()
	}
	return d
}

func (d *imePushDebouncer) stop() {
	d.mu.Lock()
	d.stopped = true
	d.pending = false
	if d.timer != nil {
		d.timer.Stop()
		d.timer = nil
	}
	d.mu.Unlock()
}

func (d *imePushDebouncer) trigger(s *Service) {
	d.mu.Lock()
	if d.stopped {
		d.mu.Unlock()
		return
	}
	delay := d.debounce
	if delay <= 0 {
		delay = defaultIMEPushDebounce
	}
	if d.running {
		d.pending = true
		d.mu.Unlock()
		return
	}
	if d.timer == nil {
		d.timer = time.AfterFunc(delay, func() { d.fire(s) })
	} else {
		d.timer.Reset(delay)
	}
	d.mu.Unlock()
}

func (d *imePushDebouncer) fire(s *Service) {
	d.mu.Lock()
	if d.stopped || d.running {
		d.mu.Unlock()
		return
	}
	d.running = true
	d.pending = false
	d.mu.Unlock()

	s.flushIMEUpdated()

	d.mu.Lock()
	d.running = false
	rearm := d.pending && !d.stopped
	d.pending = false
	if rearm {
		delay := d.debounce
		if delay <= 0 {
			delay = defaultIMEPushDebounce
		}
		if d.timer == nil {
			d.timer = time.AfterFunc(delay, func() { d.fire(s) })
		} else {
			d.timer.Reset(delay)
		}
	}
	d.mu.Unlock()
}

// NotifyIMEUpdated schedules a debounced (300ms) refresh of the personal IME
// pack snapshot and pushes a zero-ID ime-updated notification to the active
// authorized mobile controller DataChannel if open.
func (s *Service) NotifyIMEUpdated() {
	if s == nil {
		return
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return
	}
	s.imePushDebouncer().trigger(s)
}

func (s *Service) flushIMEUpdated() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	provider := s.ime
	s.mu.Unlock()

	var source, rev string
	if provider != nil && provider.snapshot != nil {
		src, data, _, err := provider.snapshot()
		if err == nil {
			if pack, parseErr := imepack.Parse(data); parseErr == nil && pack.Personal && imepack.Hex(src, 16) {
				source = src
				rev = strconv.FormatUint(pack.Revision, 10)
			}
		}
	}
	domainsRev := s.IMEUserDomainsRevision()

	s.mu.Lock()
	if s.closed || s.room == nil || s.room.ctx.Err() != nil || s.room.controller == nil {
		s.mu.Unlock()
		return
	}
	p := s.room.controller
	dc := p.control
	device := s.access.find(p.deviceID)
	active := p.ctx.Err() == nil && channelOpen(dc) && s.healthyPeerLocked(s.room, p) &&
		(device == nil || device.Status != Blocked) && p.ime.source != ""
	peerSource := p.ime.source
	s.mu.Unlock()

	if !active {
		return
	}
	if source == "" {
		source = peerSource
	}
	if source != peerSource {
		return
	}
	_ = dc.SendText(imepack.Message{
		Type:       "ime-updated",
		ID:         0,
		Source:     source,
		Rev:        rev,
		DomainsRev: domainsRev,
	}.JSON())
}

type imeProvider struct {
	snapshot func() (string, []byte, personal.Report, error)
	confirm  func(context.Context, string, personal.Report, func()) bool
}
type imeSession struct {
	rate       inputLimit
	last       uint32
	busy       bool
	generation uint64
	source     string
	cancel     context.CancelFunc
}

func (i *imeSession) clear() {
	if i.cancel != nil {
		i.cancel()
		i.cancel = nil
	}
	i.generation++
	i.source = ""
}

type imeRequest struct {
	s          *Service
	room       *pairing
	p          *peer
	dc         *webrtc.DataChannel
	generation uint64
	provider   *imeProvider
	msg        imepack.Message
}

func (r *imeRequest) activeLocked() bool {
	s, p := r.s, r.p
	device := s.access.find(p.deviceID)
	return s.ime == r.provider && s.room == r.room && r.room.controller == p &&
		p.control == r.dc && p.ime.generation == r.generation && p.ctx.Err() == nil &&
		channelOpen(r.dc) && s.healthyPeerLocked(r.room, p) && (device == nil || device.Status != Blocked)
}
func (r *imeRequest) allowed(source string) bool {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	return r.activeLocked() && source != "" && r.p.ime.source == source
}
func (s *Service) receiveIME(room *pairing, p *peer, dc *webrtc.DataChannel, data []byte) bool {
	msg, ok := imepack.Text(data)
	if !ok {
		return false
	}
	s.mu.Lock()
	if msg.ID == 0 || msg.ID <= p.ime.last || !p.ime.rate.allow(time.Now(), 8) {
		s.mu.Unlock()
		return true
	}
	p.ime.last = msg.ID
	req := &imeRequest{s, room, p, dc, p.ime.generation, s.ime, msg}
	code := ""
	switch {
	case !req.activeLocked():
		code = "denied"
	case msg.Type != "ime-meta" && msg.Type != "ime-get" && msg.Type != "ime-learn":
		code = "unsupported"
	case msg.Type == "ime-meta" && (msg.Format != 1 || msg.Base != 1):
		code = "unsupported"
	case s.ime == nil:
		code = "unavailable"
	case p.ime.busy:
		code = "busy"
	case msg.Type != "ime-meta" && (msg.Source == "" || msg.Source != p.ime.source):
		code = "denied"
	default:
		p.ime.busy = true
	}
	s.mu.Unlock()
	if code != "" {
		go req.fail(code)
	} else if msg.Type == "ime-learn" {
		go req.learn(data)
	} else {
		go req.run()
	}
	return true
}
func (r *imeRequest) fail(code string) {
	_ = r.dc.SendText(imepack.Message{Type: "ime-error", ID: r.msg.ID, Code: code}.JSON())
}
func sendIMERevoke(dc *webrtc.DataChannel, source string) {
	_ = dc.SendText(imepack.Message{Type: "ime-revoke", Source: source}.JSON())
}

func (r *imeRequest) revoke() {
	r.s.mu.Lock()
	if !r.activeLocked() {
		r.s.mu.Unlock()
		return
	}
	source := r.p.ime.source
	r.p.ime.clear()
	r.s.mu.Unlock()
	if source != "" {
		go sendIMERevoke(r.dc, source)
	}
}
func (r *imeRequest) authorize(source string, report personal.Report) bool {
	if r.allowed(source) {
		return true
	}
	if r.provider.confirm == nil {
		r.s.mu.Lock()
		defer r.s.mu.Unlock()
		if !r.activeLocked() {
			return false
		}
		r.p.ime.source = source
		return true
	}
	local, remote := r.p.pc.LocalDescription(), r.p.pc.RemoteDescription()
	if local == nil || remote == nil {
		return false
	}
	code := imepack.Code(local.SDP, remote.SDP)
	if code == "" {
		return false
	}
	r.s.mu.Lock()
	if !r.activeLocked() {
		r.s.mu.Unlock()
		return false
	}
	if r.p.ime.cancel != nil {
		r.p.ime.clear()
		r.generation = r.p.ime.generation
	}
	ctx, cancel := context.WithCancel(r.p.ctx)
	r.p.ime.cancel = cancel
	r.s.mu.Unlock()
	if !r.provider.confirm(ctx, code, report, r.revoke) {
		cancel()
		return false
	}
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if ctx.Err() != nil || !r.activeLocked() {
		cancel()
		return false
	}
	r.p.ime.source = source
	return true
}

type imeSender interface {
	BufferedAmount() uint64
	Send([]byte) error
}

func sendChunks(ctx context.Context, dc imeSender, id uint32, data []byte, allowed func() bool) bool {
	for offset := 0; offset < len(data); offset += imepack.Chunk {
		deadline := time.Now().Add(imepack.Idle)
		for dc.BufferedAmount() > 64<<10 {
			if !allowed() || time.Now().After(deadline) {
				return false
			}
			select {
			case <-ctx.Done():
				return false
			case <-time.After(20 * time.Millisecond):
			}
		}
		if ctx.Err() != nil || !allowed() || dc.Send(imepack.Frame(id, offset, data[offset:min(len(data), offset+imepack.Chunk)])) != nil {
			return false
		}
	}
	return allowed()
}

func (r *imeRequest) learner() domain.IMELearner {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	device := r.s.access.find(r.p.deviceID)
	if !r.activeLocked() || device == nil || device.Status != Approved || r.p.ime.source == "" {
		return nil
	}
	learner, _ := r.s.compute.(domain.IMELearner)
	return learner
}

func (r *imeRequest) learn(data []byte) {
	defer func() { r.s.mu.Lock(); r.p.ime.busy = false; r.s.mu.Unlock() }()
	var body struct{ Entries []domain.IMELearnEntry }
	if json.Unmarshal(data, &body) != nil || len(body.Entries) == 0 || len(body.Entries) > domain.IMELearnLimit {
		r.fail("invalid")
		return
	}
	for _, e := range body.Entries {
		if !e.Valid() {
			r.fail("invalid")
			return
		}
	}
	learner := r.learner()
	if learner == nil || !r.allowed(r.msg.Source) {
		r.fail("denied")
		return
	}
	if learner.LearnIME(r.p.ctx, body.Entries) != nil {
		r.fail("unavailable")
		return
	}
	if r.allowed(r.msg.Source) {
		_ = r.dc.SendText(imepack.Message{Type: "ime-learned", ID: r.msg.ID, Source: r.msg.Source}.JSON())
	}
}

func (r *imeRequest) run() {
	defer func() { r.s.mu.Lock(); r.p.ime.busy = false; r.s.mu.Unlock() }()
	source, data, report, err := r.provider.snapshot()
	if err != nil {
		r.fail("unavailable")
		return
	}
	pack, err := imepack.Parse(data)
	if err != nil || !pack.Personal || !imepack.Hex(source, 16) {
		r.fail("unavailable")
		return
	}
	msg := r.msg
	rev := strconv.FormatUint(pack.Revision, 10)
	sha := hex.EncodeToString(data[64:96])
	allowed := func() bool { return r.allowed(source) }
	if msg.Type == "ime-meta" {
		if !r.authorize(source, report) || !allowed() {
			r.fail("denied")
			return
		}
		capability := ""
		if r.learner() != nil {
			capability = domain.IMELearnCapability
		}
		_ = r.dc.SendText(imepack.Message{Type: "ime-info", Code: capability, RecommendedPacks: report.RecommendedPacks, ID: msg.ID, Source: source, Format: 1, Base: 1, Rev: rev, DomainsRev: r.s.IMEUserDomainsRevision(), Bytes: len(data), SHA: sha}.JSON())
		return
	}
	if msg.Source != source || msg.Base != 1 || msg.Rev != rev || msg.SHA != sha {
		r.fail("stale")
		return
	}
	if !allowed() {
		r.fail("denied")
		return
	}
	if sendChunks(r.p.ctx, r.dc, msg.ID, data, allowed) {
		_ = r.dc.SendText(imepack.Message{Type: "ime-end", ID: msg.ID, Bytes: len(data), SHA: sha}.JSON())
	}
}
