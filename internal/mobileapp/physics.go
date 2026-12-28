package mobileapp

import (
	"math"
	"sync"
	"time"
)

type HapticDriver interface {
	Light()
	Medium()
	Selection()
	Success()
}

type point struct{ x, y float64 }

func (pos point) sub(other point) point { return point{pos.x - other.x, pos.y - other.y} }
func (pos point) length() float64       { return math.Hypot(pos.x, pos.y) }

const (
	// Let repeated swipes settle before interpreting a new touch as a direction.
	moveCooldown         = 750 * time.Millisecond
	scrollCooldown       = 600 * time.Millisecond
	brakeCooldown        = 350 * time.Millisecond
	brakeMinSpeed        = 120.0
	doubleTapWindow      = 350 * time.Millisecond
	doubleTapRadius      = 36.0
	arrowBurst            = 1200 * time.Millisecond
	padEdgeWidth              = 28
	padEdgeExpandedWidth      = 72
	fullscreenEdgeScrollWidth = 44
	fullscreenEdgeScrollMinW  = 180
	edgeScrollDeadzonePt      = 4.0
	edgeEscapeMinInwardPt     = 10.0
	edgeEscapeRatio           = 1.6
	scrollInertiaMinVelPtS    = 260.0
	scrollInertiaDecayRate    = 9.5
	scrollInertiaStopVelPtS   = 18.0
	scrollInertiaMaxGap       = 70 * time.Millisecond
	appSwitchHoldDelay    = 360 * time.Millisecond
	appSwitchStepPx       = 46.0
	appSwitchCancelUpPx   = 56.0
	appSwitchKeepalive    = 250 * time.Millisecond
	appSwitchStepCoalesce = 32 * time.Millisecond
	appSwitchMaxStepDelta = 16
	speedEMATau           = 0.035
	velEMATau             = 0.040
	firstFrameMinDT       = 0.012
	coastMinTravelPt      = 28.0
	coastMinSpeedPtS      = 620.0
	coastMinPixelVelPxS   = 650.0
	coastMaxVelPxS        = 2800.0
	coastLastFrameMaxAge   = 50 * time.Millisecond
	threeFingerCoolDelay   = 200 * time.Millisecond
	threeFingerMaxStepPt   = 80.0
	threeFingerCancelGrace = 120 * time.Millisecond

	fullscreenDeadzonePt       = 2.5
	fullscreenTapMaxDuration   = 240 * time.Millisecond
	fullscreenDoubleTapWindow  = 260 * time.Millisecond
	fullscreenDoubleTapRadius  = 28.0
	fullscreenDoubleTapHoldMin = 120 * time.Millisecond
	fullscreenRefSpanPortrait  = 340.0
	fullscreenRefSpanLandscape = 420.0

	twoFingerPinchMinSpreadDelta = 14.0
	twoFingerPinchMinRelDelta    = 0.08
	twoFingerPinchMinRatio       = 0.85
	twoFingerScrollMinCenter     = 10.0
	twoFingerScrollMaxSpread     = 12.0
	twoFingerScrollMinRatio      = 1.4
	twoFingerTapMaxDuration      = 220 * time.Millisecond
	twoFingerTapMaxTravel        = 10.0
	twoFingerAxisLockTan         = 0.26794919 // tan(15 deg)
	pinchSyncThrottleInterval    = 120 * time.Millisecond
	pinchSnapTolerance           = 0.08
	pinchResetToOneLimit         = 1.12
)

var pinchSnapPresets = [...]float64{1.0, 1.6, 2.2, 3.0, 4.0}

// snapPinchZoom snaps a final pinch zoom level to nearby clean presets and
// resets subtle zoom-out (< 1.12) back to 1.0x.
func snapPinchZoom(z float64) float64 {
	z = min(4.0, max(1.0, z))
	if z <= pinchResetToOneLimit {
		return 1.0
	}
	for _, preset := range pinchSnapPresets {
		if math.Abs(z-preset) <= pinchSnapTolerance {
			return preset
		}
	}
	return math.Round(z*100) / 100
}

type twoFingerLockState int

const (
	twoFingerIdle twoFingerLockState = iota
	twoFingerArbitrating
	twoFingerPinchLocked
	twoFingerScrollLocked
)

type twoFingerActionKind int

const (
	twoFingerActionNone twoFingerActionKind = iota
	twoFingerActionScroll
	twoFingerActionPinchPreview
	twoFingerActionPinchEnd
	twoFingerActionTap
	twoFingerActionScrollEnd
)

type twoFingerAction struct {
	kind        twoFingerActionKind
	dx, dy      float64
	previewZoom float64
	syncRemote  bool
	finalZoom   float64
	scrollVel   point
}

// twoFingerArbiter is the single authoritative two-finger intent-locking state
// machine shared by iOS, Android, and desktop tests. Once a gesture locks into
// PinchZoomLocked or TwoFingerScrollLocked it never switches mid-gesture.
type twoFingerArbiter struct {
	state        twoFingerLockState
	allowPinch   bool
	baseZoom     float64
	previewZoom  float64
	startCenter  point
	lastCenter   point
	startSpread  float64
	lastSpread   float64
	maxTravel    float64
	startTime    time.Time
	lastMoveTime time.Time
	lastSyncAt   time.Time
	scrollVel    point
}

func (a *twoFingerArbiter) isActive() bool {
	return a.state != twoFingerIdle
}

func (a *twoFingerArbiter) isPinching() bool {
	return a.state == twoFingerPinchLocked
}

func (a *twoFingerArbiter) begin(cx, cy, spread float64, now time.Time, allowPinch bool, baseZoom float64) {
	if baseZoom < 1 {
		baseZoom = 1
	}
	a.state = twoFingerArbitrating
	a.allowPinch = allowPinch
	a.baseZoom = min(4.0, max(1.0, baseZoom))
	a.previewZoom = a.baseZoom
	a.startCenter = point{cx, cy}
	a.lastCenter = point{cx, cy}
	a.startSpread = max(0, spread)
	a.lastSpread = a.startSpread
	a.maxTravel = 0
	a.startTime = now
	a.lastMoveTime = now
	a.lastSyncAt = time.Time{}
	a.scrollVel = point{}
}

func applyTwoFingerAxisLock(dx, dy float64) (float64, float64) {
	ax, ay := math.Abs(dx), math.Abs(dy)
	if ay > 0 && ax < ay*twoFingerAxisLockTan {
		dx = 0
	} else if ax > 0 && ay < ax*twoFingerAxisLockTan {
		dy = 0
	}
	return dx, dy
}

func (a *twoFingerArbiter) move(cx, cy, spread float64, now time.Time) twoFingerAction {
	if a.state == twoFingerIdle {
		return twoFingerAction{}
	}
	cur := point{cx, cy}
	step := cur.sub(a.lastCenter)
	dt := max(0.004, now.Sub(a.lastMoveTime).Seconds())
	a.lastCenter = cur
	a.lastSpread = max(0, spread)
	a.lastMoveTime = now

	totalCenter := cur.sub(a.startCenter).length()
	if totalCenter > a.maxTravel {
		a.maxTravel = totalCenter
	}
	dSpread := math.Abs(a.lastSpread - a.startSpread)

	if a.state == twoFingerArbitrating {
		relSpread := 0.0
		if a.startSpread > 1 {
			relSpread = dSpread / a.startSpread
		}
		if a.allowPinch &&
			a.startSpread > 1 &&
			dSpread >= twoFingerPinchMinSpreadDelta &&
			relSpread >= twoFingerPinchMinRelDelta &&
			dSpread/(totalCenter+1) >= twoFingerPinchMinRatio {
			a.state = twoFingerPinchLocked
		} else if totalCenter >= twoFingerScrollMinCenter &&
			(!a.allowPinch || (dSpread < twoFingerScrollMaxSpread && totalCenter/(dSpread+1) >= twoFingerScrollMinRatio)) {
			a.state = twoFingerScrollLocked
			// Emit the initial displacement cleanly without jumping.
			dx, dy := applyTwoFingerAxisLock(step.x, step.y)
			if dx == 0 && dy == 0 {
				total := cur.sub(a.startCenter)
				dx, dy = applyTwoFingerAxisLock(total.x*0.35, total.y*0.35)
			}
			a.scrollVel = point{dx / dt, dy / dt}
			return twoFingerAction{kind: twoFingerActionScroll, dx: dx, dy: dy}
		} else {
			return twoFingerAction{}
		}
	}

	switch a.state {
	case twoFingerPinchLocked:
		scale := 1.0
		if a.startSpread > 1 && a.lastSpread > 1 {
			scale = a.lastSpread / a.startSpread
		}
		a.previewZoom = min(4.0, max(1.0, a.baseZoom*scale))
		syncRemote := a.lastSyncAt.IsZero() || now.Sub(a.lastSyncAt) >= pinchSyncThrottleInterval
		if syncRemote {
			a.lastSyncAt = now
		}
		return twoFingerAction{
			kind:        twoFingerActionPinchPreview,
			previewZoom: a.previewZoom,
			syncRemote:  syncRemote,
		}
	case twoFingerScrollLocked:
		dx, dy := applyTwoFingerAxisLock(step.x, step.y)
		if dx == 0 && dy == 0 {
			return twoFingerAction{}
		}
		inst := point{dx / dt, dy / dt}
		a.scrollVel = point{a.scrollVel.x*0.55 + inst.x*0.45, a.scrollVel.y*0.55 + inst.y*0.45}
		return twoFingerAction{kind: twoFingerActionScroll, dx: dx, dy: dy}
	}
	return twoFingerAction{}
}

func (a *twoFingerArbiter) end(now time.Time, cancel bool) twoFingerAction {
	prev := a.state
	previewZoom := a.previewZoom
	maxTravel := a.maxTravel
	startTime := a.startTime
	lastMove := a.lastMoveTime
	vel := a.scrollVel
	a.state = twoFingerIdle
	a.scrollVel = point{}
	if cancel || prev == twoFingerIdle {
		return twoFingerAction{}
	}
	switch prev {
	case twoFingerArbitrating:
		if now.Sub(startTime) < twoFingerTapMaxDuration && maxTravel < twoFingerTapMaxTravel {
			return twoFingerAction{kind: twoFingerActionTap}
		}
	case twoFingerPinchLocked:
		return twoFingerAction{
			kind:      twoFingerActionPinchEnd,
			finalZoom: snapPinchZoom(previewZoom),
		}
	case twoFingerScrollLocked:
		if now.Sub(lastMove) < 70*time.Millisecond && vel.length() > 180 {
			return twoFingerAction{kind: twoFingerActionScrollEnd, scrollVel: vel}
		}
	}
	return twoFingerAction{}
}

type appSwitchClient struct {
	mu                sync.Mutex
	sendMu            sync.Mutex
	active            bool
	id                uint32
	seq               uint32
	pendingDelta      int
	lastStepSent      time.Time
	stopCh            chan struct{}
	doneCh            chan struct{}
	notifyCh          chan struct{}
	keepaliveInterval time.Duration
	coalesceWindow    time.Duration
	nowFn             func() time.Time
}

func (c *appSwitchClient) interval() time.Duration {
	if c.keepaliveInterval > 0 {
		return c.keepaliveInterval
	}
	return appSwitchKeepalive
}

func (c *appSwitchClient) coalesce() time.Duration {
	if c.coalesceWindow > 0 {
		return c.coalesceWindow
	}
	return appSwitchStepCoalesce
}

func (c *appSwitchClient) now() time.Time {
	if c.nowFn != nil {
		return c.nowFn()
	}
	return time.Now()
}

func (c *appSwitchClient) drainDeltaLocked(id uint32, now time.Time) []command {
	if c.pendingDelta == 0 {
		return nil
	}
	var out []command
	for c.pendingDelta != 0 {
		delta := c.pendingDelta
		if delta > appSwitchMaxStepDelta {
			delta = appSwitchMaxStepDelta
		} else if delta < -appSwitchMaxStepDelta {
			delta = -appSwitchMaxStepDelta
		}
		c.pendingDelta -= delta
		c.seq++
		out = append(out, command{
			Type:   "app-switch",
			ID:     id,
			Seq:    c.seq,
			Action: "step",
			Delta:  delta,
		})
	}
	c.lastStepSent = now
	return out
}

func (c *appSwitchClient) begin(send func(command) bool, now time.Time) bool {
	if send == nil {
		return false
	}
	c.cancel(send, true)

	c.sendMu.Lock()
	c.mu.Lock()
	c.id++
	id := c.id
	c.seq = 1
	c.pendingDelta = 0
	c.lastStepSent = time.Time{}
	c.mu.Unlock()

	ok := send(command{Type: "app-switch", ID: id, Seq: 1, Action: "begin"})
	if !ok {
		c.sendMu.Unlock()
		return false
	}

	c.mu.Lock()
	c.active = true
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	notifyCh := make(chan struct{}, 1)
	c.stopCh = stopCh
	c.doneCh = doneCh
	c.notifyCh = notifyCh
	interval := c.interval()
	coalesce := c.coalesce()
	c.mu.Unlock()
	c.sendMu.Unlock()

	go c.runLoop(id, send, stopCh, doneCh, notifyCh, interval, coalesce)
	return true
}

func (c *appSwitchClient) runLoop(
	id uint32,
	send func(command) bool,
	stopCh <-chan struct{},
	doneCh chan<- struct{},
	notifyCh <-chan struct{},
	interval, coalesce time.Duration,
) {
	defer close(doneCh)
	keepalive := time.NewTicker(interval)
	defer keepalive.Stop()
	var flushTimer *time.Timer
	var flushC <-chan time.Time
	stopFlush := func() {
		if flushTimer != nil {
			flushTimer.Stop()
			flushTimer = nil
			flushC = nil
		}
	}
	defer stopFlush()

	for {
		select {
		case <-stopCh:
			return
		case <-notifyCh:
			if flushTimer == nil {
				flushTimer = time.NewTimer(coalesce)
				flushC = flushTimer.C
			}
		case <-flushC:
			stopFlush()
			if !c.flushPending(id, send) {
				return
			}
		case <-keepalive.C:
			stopFlush()
			if !c.tickKeepalive(id, send) {
				return
			}
		}
	}
}

func (c *appSwitchClient) flushPending(id uint32, send func(command) bool) bool {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()

	c.mu.Lock()
	if !c.active || c.id != id {
		c.mu.Unlock()
		return false
	}
	cmds := c.drainDeltaLocked(id, c.now())
	c.mu.Unlock()

	for _, cmd := range cmds {
		if !send(cmd) {
			c.deactivateMatching(id)
			return false
		}
	}
	return true
}

func (c *appSwitchClient) tickKeepalive(id uint32, send func(command) bool) bool {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()

	c.mu.Lock()
	if !c.active || c.id != id {
		c.mu.Unlock()
		return false
	}
	cmds := c.drainDeltaLocked(id, c.now())
	if len(cmds) == 0 {
		c.seq++
		cmds = []command{{Type: "app-switch", ID: id, Seq: c.seq, Action: "keepalive"}}
	}
	c.mu.Unlock()

	for _, cmd := range cmds {
		if !send(cmd) {
			c.deactivateMatching(id)
			return false
		}
	}
	return true
}

func (c *appSwitchClient) deactivateMatching(id uint32) {
	c.mu.Lock()
	if c.active && c.id == id {
		c.active = false
		c.pendingDelta = 0
	}
	c.mu.Unlock()
}

func (c *appSwitchClient) step(send func(command) bool, delta int, now time.Time) bool {
	if delta == 0 || send == nil {
		return true
	}
	c.sendMu.Lock()
	c.mu.Lock()
	if !c.active {
		c.mu.Unlock()
		c.sendMu.Unlock()
		return false
	}
	id := c.id
	c.pendingDelta += delta
	var cmds []command
	if c.lastStepSent.IsZero() || now.Sub(c.lastStepSent) >= c.coalesce() {
		cmds = c.drainDeltaLocked(id, now)
	} else if c.notifyCh != nil {
		select {
		case c.notifyCh <- struct{}{}:
		default:
		}
	}
	c.mu.Unlock()

	ok := true
	for _, cmd := range cmds {
		if !send(cmd) {
			ok = false
			break
		}
	}
	c.sendMu.Unlock()
	if !ok {
		c.cancel(nil, false)
	}
	return ok
}

func (c *appSwitchClient) stopLoop() (id uint32, active bool) {
	c.mu.Lock()
	active = c.active
	id = c.id
	stopCh := c.stopCh
	doneCh := c.doneCh
	c.active = false
	c.stopCh = nil
	c.doneCh = nil
	c.notifyCh = nil
	if stopCh != nil {
		close(stopCh)
	}
	c.mu.Unlock()
	if doneCh != nil {
		<-doneCh
	}
	return id, active
}

func (c *appSwitchClient) commit(send func(command) bool) {
	id, wasActive := c.stopLoop()
	if !wasActive || send == nil {
		return
	}
	c.sendMu.Lock()
	c.mu.Lock()
	cmds := c.drainDeltaLocked(id, c.now())
	c.seq++
	cmds = append(cmds, command{Type: "app-switch", ID: id, Seq: c.seq, Action: "commit"})
	c.mu.Unlock()
	for _, cmd := range cmds {
		if !send(cmd) {
			break
		}
	}
	c.sendMu.Unlock()
}

func (c *appSwitchClient) cancel(send func(command) bool, sendWire bool) {
	id, wasActive := c.stopLoop()
	c.mu.Lock()
	c.pendingDelta = 0
	c.mu.Unlock()
	if !wasActive || !sendWire || send == nil {
		return
	}
	c.sendMu.Lock()
	c.mu.Lock()
	c.seq++
	seq := c.seq
	c.mu.Unlock()
	_ = send(command{Type: "app-switch", ID: id, Seq: seq, Action: "cancel"})
	c.sendMu.Unlock()
}

func (c *appSwitchClient) onRemoteEnded(id uint32) bool {
	c.mu.Lock()
	if !c.active || (id != 0 && c.id != id) {
		c.mu.Unlock()
		return false
	}
	stopCh := c.stopCh
	doneCh := c.doneCh
	c.active = false
	c.pendingDelta = 0
	c.stopCh = nil
	c.doneCh = nil
	c.notifyCh = nil
	if stopCh != nil {
		close(stopCh)
	}
	c.mu.Unlock()
	if doneCh != nil {
		<-doneCh
	}
	return true
}

func (c *appSwitchClient) isActive() bool {
	c.mu.Lock()
	active := c.active
	c.mu.Unlock()
	return active
}

func (c *appSwitchClient) currentID() uint32 {
	c.mu.Lock()
	id := c.id
	c.mu.Unlock()
	return id
}

type pad struct {
	size, screen, start, last, residual, velocity           point
	scrollVelocity, scrollResidual, smoothVel               point
	effectiveSpeed, travelDist                              float64
	edgeWidth                                               float64
	directions, invertScroll                                bool
	fullscreenCanvas, disallowHoldSwitcher                  bool
	fullscreenEdgeScroll, fullscreenEdgeLeft                bool
	zoomScale                                               float64
	threeFingerDragDisabled, doubleTapDragDisabled          bool
	threeFingerDragging, threeFingerMoved                   bool
	threeFingerExpectCancel                                 bool
	threeFingerBeganAt                                      time.Time
	coolUntil, burstUntil, threeFingerCoolUntil             time.Time
	down, moved, edge, second, dragging, switching, braking bool
	activeDir, flashDir                                     string
	pressed, movedAt, released, ticked, edgeTick            time.Time
	lastFullscreenTapAt                                     time.Time
	lastFullscreenTapPos                                    point
	flashUntil, twoFingerScrollUntil                        time.Time
	tap                                                     point
	apps                                                    []application
	index, notch                                            int
	send                                                    func(command) bool
	onMouseAction                                           func()
	onInputActivity                                         func()
	onCursorDelta                                           func(dx, dy float64)
	onClick                                                 func(button string)
	haptic                                                  HapticDriver

	SystemSwitcherSupported bool
	SystemSwitcherActive    bool
	SwitchDirection         int
	SwitchSteps             int
	SwitchCancelActive      bool
	SwitchCancelProgress    float64

	switchAnchorX  float64
	switchStartY   float64
	switchCanceled bool
	switcher       *appSwitchClient
}

func (pad *pad) ensureSwitcher() *appSwitchClient {
	if pad.switcher == nil {
		pad.switcher = new(appSwitchClient)
	}
	return pad.switcher
}

func (pad *pad) notifyMouseAction() {
	if pad.onMouseAction != nil {
		pad.onMouseAction()
	}
}

func (pad *pad) notifyInputActivity() {
	if pad.onInputActivity != nil {
		pad.onInputActivity()
	}
}

func (pad *pad) notifyClick(button string) {
	if pad.onClick != nil {
		pad.onClick(button)
	}
}

func (pad *pad) edgeScrolling() bool { return pad.down && pad.edge && pad.moved }

func (pad *pad) edgeHitZoneWidth() float64 {
	if !pad.fullscreenCanvas {
		return padEdgeWidth
	}
	if !pad.fullscreenEdgeScroll || pad.size.x < fullscreenEdgeScrollMinW {
		return 0
	}
	return min(fullscreenEdgeScrollWidth, pad.size.x*0.20)
}

func (pad *pad) edgeInwardTravel(travel point) float64 {
	if pad.fullscreenCanvas && pad.fullscreenEdgeLeft {
		return travel.x
	}
	return -travel.x
}

func (pad *pad) scrollSign() float64 {
	if pad.invertScroll {
		return -1
	}
	return 1
}

func (pad *pad) scrollPixels(dx, dy float64) {
	if dx != 0 && dx*pad.scrollResidual.x < 0 {
		pad.scrollResidual.x = 0
	}
	if dy != 0 && dy*pad.scrollResidual.y < 0 {
		pad.scrollResidual.y = 0
	}
	dx += pad.scrollResidual.x
	dy += pad.scrollResidual.y
	wholeX := math.Trunc(dx)
	wholeY := math.Trunc(dy)
	pad.scrollResidual = point{dx - wholeX, dy - wholeY}
	if wholeX != 0 || wholeY != 0 {
		if pad.send(command{Type: "s", DX: wholeX, DY: wholeY}) {
			pad.notifyInputActivity()
		}
	}
}

func (pad *pad) edgeScrollStep(deltaY, seconds float64, firstFrame bool) {
	sign := pad.scrollSign()
	dy := deltaY * sign
	if dy != 0 {
		pad.scrollPixels(0, dy)
	}
	dtVel := seconds
	if firstFrame {
		dtVel = max(seconds, firstFrameMinDT)
	}
	instVel := dy / dtVel
	if firstFrame || (dy != 0 && dy*pad.scrollVelocity.y < 0) {
		pad.scrollVelocity = point{0, instVel}
		return
	}
	alpha := 1 - math.Exp(-seconds/velEMATau)
	pad.scrollVelocity.x = 0
	pad.scrollVelocity.y += (instVel - pad.scrollVelocity.y) * alpha
}

func (pad *pad) visualEdgeWidth() float64 {
	if pad.edgeWidth < padEdgeWidth {
		return padEdgeWidth
	}
	return pad.edgeWidth
}

func (pad *pad) threeFingerDragEnabled() bool { return !pad.threeFingerDragDisabled }

func (pad *pad) doubleTapDragEnabled() bool { return !pad.doubleTapDragDisabled }

func (pad *pad) setDragOptions(threeFinger, doubleTap bool, now time.Time) {
	pad.threeFingerDragDisabled = !threeFinger
	pad.doubleTapDragDisabled = !doubleTap
	if !threeFinger && pad.threeFingerDragging {
		pad.threeFingerDrag("end", point{}, now)
	}
	if !doubleTap && pad.dragging && !pad.threeFingerDragging {
		pad.release(now, true)
	}
}

func (pad *pad) cancelThreeFingerDrag(now time.Time) {
	if pad.threeFingerDragging {
		pad.threeFingerDrag("end", point{}, now)
	}
}

func smooth(speed, low, high float64) float64 {
	part := min(1, max(0, (speed-low)/(high-low)))
	return part * part * (3 - 2*part)
}

func gain(speed float64) float64 {
	return .06 + .10*smooth(speed, 20, 180) + .48*smooth(speed, 160, 560) + 1.01*smooth(speed, 540, 1200)
}

// fullscreenGain recalibrates pointer acceleration for direct-canvas full-screen
// control (especially iPad large viewports): raises slow-speed floor to 0.28 so
// micro-aiming never feels sticky, and caps high-speed sweep smoothly at 1.35.
func fullscreenGain(speed float64) float64 {
	return 0.28 + 0.42*smooth(speed, 40, 260) + 0.65*smooth(speed, 240, 950)
}

func (pad *pad) fullscreenRefSpan() float64 {
	if pad.size.x > pad.size.y && min(pad.size.x, pad.size.y) >= 500 {
		return fullscreenRefSpanLandscape
	}
	if pad.size.x > pad.size.y {
		return 380.0
	}
	return fullscreenRefSpanPortrait
}

func (pad *pad) applyPointerDelta(delta point, seconds float64, firstFrame bool) point {
	dtSpeed := seconds
	if firstFrame {
		dtSpeed = max(seconds, firstFrameMinDT)
	}
	if pad.fullscreenCanvas {
		instSpeed := delta.length() / dtSpeed
		alpha := 1 - math.Exp(-seconds/speedEMATau)
		pad.effectiveSpeed += (instSpeed - pad.effectiveSpeed) * alpha
		refSpan := pad.fullscreenRefSpan()
		baseDensity := max(1, pad.screen.y) / refSpan
		z := pad.zoomScale
		if z < 1 {
			z = 1
		}
		zoomFactor := 1.0 / math.Pow(z, 0.35)
		factor := fullscreenGain(pad.effectiveSpeed) * baseDensity * zoomFactor
		pixels := point{delta.x * factor, delta.y * factor}
		pad.movePixels(pixels)
		return pixels
	}
	width, height := max(1, pad.size.x-padEdgeWidth), max(1, pad.size.y)
	narrowness := min(1.65, max(1, height/width))
	instSpeed := math.Hypot(delta.x*narrowness, delta.y) / dtSpeed
	alpha := 1 - math.Exp(-seconds/speedEMATau)
	pad.effectiveSpeed += (instSpeed - pad.effectiveSpeed) * alpha
	densityX, densityY := pad.screen.x/width, max(1, pad.screen.y)/height
	mismatch := min(2.8, max(1, densityX/densityY))
	maxBoost := min(2.35, math.Pow(mismatch, .78))
	boost := 1 + (maxBoost-1)*(.15+.85*smooth(pad.effectiveSpeed, 80, 420))
	const referenceDensity = 1200.0 / 500
	factor := gain(pad.effectiveSpeed) * (.85*densityY + .15*referenceDensity)
	pixels := point{delta.x * factor * boost, delta.y * factor}
	pad.movePixels(pixels)
	return pixels
}

func (pad *pad) movePixels(delta point) {
	delta.x += pad.residual.x
	delta.y += pad.residual.y
	if magnitude := delta.length(); magnitude > 400 {
		delta = point{delta.x * 400 / magnitude, delta.y * 400 / magnitude}
	}
	whole := point{math.Trunc(delta.x), math.Trunc(delta.y)}
	pad.residual = delta.sub(whole)
	if whole != (point{}) {
		if pad.send(command{Type: "m", DX: whole.x, DY: whole.y}) {
			pad.notifyInputActivity()
			if pad.onCursorDelta != nil {
				pad.onCursorDelta(whole.x, whole.y)
			}
		}
	}
}

func (pad *pad) press(pos point, now time.Time) {
	pad.braking = pad.velocity.length() >= brakeMinSpeed || pad.scrollVelocity.length() >= brakeMinSpeed
	pad.velocity = point{}
	pad.scrollVelocity = point{}
	pad.scrollResidual = point{}
	pad.smoothVel = point{}
	pad.effectiveSpeed = 0
	pad.travelDist = 0
	if pad.fullscreenCanvas {
		pad.second = !pad.lastFullscreenTapAt.IsZero() &&
			now.Sub(pad.lastFullscreenTapAt) < fullscreenDoubleTapWindow &&
			pos.sub(pad.lastFullscreenTapPos).length() < fullscreenDoubleTapRadius
		pad.released = time.Time{}
	} else {
		pad.second = !pad.released.IsZero() && now.Sub(pad.released) < doubleTapWindow && pos.sub(pad.tap).length() < doubleTapRadius
		if !pad.second {
			pad.flushTap()
		}
		pad.released = time.Time{}
	}
	inEdgeZone := false
	if !pad.second {
		if edgeW := pad.edgeHitZoneWidth(); edgeW > 0 {
			if pad.fullscreenCanvas && pad.fullscreenEdgeLeft {
				inEdgeZone = pos.x < edgeW
			} else {
				inEdgeZone = pos.x > pad.size.x-edgeW
			}
		}
	}
	pad.down, pad.moved, pad.edge = true, false, inEdgeZone
	pad.switchCanceled = false
	pad.SwitchCancelActive = false
	pad.SwitchCancelProgress = 0
	pad.SwitchDirection = 0
	pad.SwitchSteps = 0
	pad.activeDir = ""
	if pad.directions && !pad.edge && !pad.second && !pad.braking && !now.Before(pad.coolUntil) {
		pad.activeDir = pad.direction(pos)
	}
	pad.start, pad.last, pad.pressed, pad.movedAt = pos, pos, now, now
}

func (pad *pad) startDrag() {
	pad.dragging = true
	if pad.send(command{Type: "mouse-down", Button: "left"}) {
		pad.notifyInputActivity()
		pad.notifyClick("left")
	}
	pad.haptic.Medium()
}

func systemSwitchInitialIndex(apps []application) int {
	if len(apps) <= 1 {
		return 0
	}
	activeIdx := 0
	for index, app := range apps {
		if app.Active {
			activeIdx = index
			break
		}
	}
	return (activeIdx + 1) % len(apps)
}

func (pad *pad) hold(now time.Time) {
	if !pad.down || pad.moved || pad.switching || pad.dragging || pad.edge || pad.switchCanceled {
		return
	}
	dragHoldDelay := 140 * time.Millisecond
	if pad.fullscreenCanvas {
		dragHoldDelay = fullscreenDoubleTapHoldMin
	}
	if pad.second && pad.doubleTapDragEnabled() && now.Sub(pad.pressed) >= dragHoldDelay {
		pad.startDrag()
	} else if !pad.second && !pad.disallowHoldSwitcher && now.Sub(pad.pressed) >= appSwitchHoldDelay {
		if pad.SystemSwitcherSupported {
			if !pad.ensureSwitcher().begin(pad.send, now) {
				return
			}
			pad.switching = true
			pad.SystemSwitcherActive = true
			pad.SwitchDirection = 0
			pad.SwitchSteps = 0
			pad.SwitchCancelActive = false
			pad.SwitchCancelProgress = 0
			pad.switchAnchorX = pad.last.x
			pad.switchStartY = pad.last.y
			pad.notch = 0
			pad.index = systemSwitchInitialIndex(pad.apps)
			pad.haptic.Medium()
			return
		}
		if len(pad.apps) > 0 {
			pad.switching = true
			pad.SystemSwitcherActive = false
			pad.SwitchDirection = 0
			pad.SwitchSteps = 0
			pad.SwitchCancelActive = false
			pad.SwitchCancelProgress = 0
			pad.switchAnchorX = pad.last.x
			pad.switchStartY = pad.last.y
			pad.index, pad.notch = 0, 0
			for index, app := range pad.apps {
				if app.Active {
					pad.index = index
				}
			}
			pad.haptic.Medium()
		}
	}
}

func (pad *pad) cancelSystemSwitch(sendWire bool) {
	wasSystem := pad.SystemSwitcherActive || (pad.switcher != nil && pad.switcher.isActive())
	pad.SystemSwitcherActive = false
	pad.switching = false
	if pad.down {
		pad.switchCanceled = true
	}
	pad.SwitchCancelActive = false
	pad.SwitchCancelProgress = 0
	pad.SwitchDirection = 0
	pad.SwitchSteps = 0
	if wasSystem && pad.switcher != nil {
		pad.switcher.cancel(pad.send, sendWire)
	}
}

func (pad *pad) handleSwitchState(id uint32, state, _ string) bool {
	if state != "ended" && state != "error" {
		return false
	}
	ended := pad.switcher != nil && pad.switcher.onRemoteEnded(id)
	if !ended && !(pad.SystemSwitcherActive && (id == 0 || (pad.switcher != nil && pad.switcher.currentID() == id))) {
		return false
	}
	pad.SystemSwitcherActive = false
	pad.switching = false
	pad.switchCanceled = pad.down
	pad.SwitchCancelActive = false
	pad.SwitchCancelProgress = 0
	pad.SwitchDirection = 0
	pad.SwitchSteps = 0
	return true
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (pad *pad) move(pos point, now time.Time) {
	if !pad.down {
		return
	}
	// Guard against synthetic touch-cancel moves emitted by MyGo's mobile touch engine:
	// surface.cancel() uses (-1e6, -1e6) and fingers.cancel() zeroes its touch state
	// before calling cancelPress(), causing pointerUp to fire a PointerMove at window
	// origin (0, 0) (which maps to (-rect.X, -rect.Y), i.e. pos.x <= 0 && pos.y <= 0).
	if pos.x <= -1e4 || pos.y <= -1e4 {
		return
	}
	if pos.x <= 0 && pos.y <= 0 && pos.sub(pad.last).length() > 24 {
		return
	}
	if pos == (point{}) && pad.last.length() >= 4 {
		return
	}
	if pad.switchCanceled {
		pad.last = pos
		return
	}
	pad.hold(now)
	travel := pos.sub(pad.start)
	if pad.switching {
		upDy := pad.switchStartY - pos.y
		pad.SwitchCancelProgress = min(1, max(0, upDy/appSwitchCancelUpPx))
		if upDy >= appSwitchCancelUpPx {
			pad.SwitchCancelActive = true
			pad.SwitchCancelProgress = 1
			pad.switchCanceled = true
			pad.switching = false
			if pad.SystemSwitcherActive {
				pad.SystemSwitcherActive = false
				if pad.switcher != nil {
					pad.switcher.cancel(pad.send, true)
				}
			}
			pad.haptic.Selection()
			pad.last = pos
			return
		}
		delta := int(math.Trunc((pos.x - pad.switchAnchorX) / appSwitchStepPx))
		if delta != 0 {
			pad.switchAnchorX += float64(delta) * appSwitchStepPx
			pad.SwitchSteps += delta
			if delta > 0 {
				pad.SwitchDirection = 1
			} else {
				pad.SwitchDirection = -1
			}
			if pad.SystemSwitcherActive {
				if len(pad.apps) > 0 {
					pad.index = ((pad.index+delta)%len(pad.apps) + len(pad.apps)) % len(pad.apps)
				}
				for range absInt(delta) {
					pad.haptic.Selection()
				}
				if !pad.ensureSwitcher().step(pad.send, delta, now) {
					pad.SystemSwitcherActive = false
					pad.switching = false
					pad.switchCanceled = true
				}
			} else if len(pad.apps) > 0 {
				pad.notch += delta
				pad.index = ((pad.index+delta)%len(pad.apps) + len(pad.apps)) % len(pad.apps)
				for range absInt(delta) {
					pad.haptic.Selection()
				}
			}
		}
		pad.last = pos
		return
	}
	distance := travel.length()
	if distance >= 8 {
		pad.burstUntil = time.Time{}
	}
	if !pad.moved {
		if pad.edge {
			inwardX := pad.edgeInwardTravel(travel)
			absY := math.Abs(travel.y)
			if inwardX >= edgeEscapeMinInwardPt && inwardX > absY*edgeEscapeRatio {
				// Deliberate horizontal inward swipe escapes edge scroll into cursor move.
				pad.edge = false
			} else if absY < edgeScrollDeadzonePt {
				// Wait for clear vertical travel or deliberate inward escape so
				// natural one-handed thumb arcs and outward bezel rolls never
				// hijack edge scrolling into cursor movement.
				return
			}
		} else {
			deadzone := 4.0
			if pad.fullscreenCanvas {
				deadzone = fullscreenDeadzonePt
			}
			if distance < deadzone || (pad.activeDir != "" && distance < 6) {
				return
			}
		}
	}
	pad.activeDir = ""
	if pad.second && pad.doubleTapDragEnabled() && !pad.dragging && !pad.edge {
		pad.startDrag()
	}
	delta := pos.sub(pad.last)
	wasMoved := pad.moved
	if !wasMoved && pad.fullscreenCanvas && !pad.edge && distance > 0 {
		// Subtract the 2.5pt start deadzone itself for pointer aiming so crossing
		// the threshold never injects an artificial first-frame jump spike.
		excess := max(0, distance-fullscreenDeadzonePt)
		scale := excess / distance
		delta = point{travel.x * scale, travel.y * scale}
	}
	seconds := max(.004, now.Sub(pad.movedAt).Seconds())
	pad.last, pad.movedAt, pad.moved = pos, now, true
	if pad.edge {
		pad.edgeScrollStep(delta.y, seconds, !wasMoved)
		return
	}
	pixels := pad.applyPointerDelta(delta, seconds, !wasMoved)
	if pad.dragging {
		pad.smoothVel = point{}
		pad.velocity = point{}
		return
	}
	pad.travelDist += delta.length()
	dtVel := seconds
	if !wasMoved {
		dtVel = max(seconds, firstFrameMinDT)
	}
	instVel := point{pixels.x / dtVel, pixels.y / dtVel}
	velAlpha := 1 - math.Exp(-seconds/velEMATau)
	pad.smoothVel = point{
		pad.smoothVel.x + (instVel.x-pad.smoothVel.x)*velAlpha,
		pad.smoothVel.y + (instVel.y-pad.smoothVel.y)*velAlpha,
	}
}

func (pad *pad) threeFingerDrag(phase string, delta point, now time.Time) {
	switch phase {
	case "begin":
		if !pad.threeFingerDragEnabled() {
			return
		}
		if pad.threeFingerDragging {
			pad.movedAt = now
			return
		}
		alreadyDown := pad.dragging
		wasSingleDown := pad.down
		if pad.down {
			if alreadyDown {
				pad.down = false
				pad.activeDir = ""
				pad.switching = false
				pad.SystemSwitcherActive = false
			} else {
				pad.release(now, true)
			}
		} else if pad.SystemSwitcherActive || (pad.switcher != nil && pad.switcher.isActive()) {
			pad.cancelSystemSwitch(true)
		}
		pad.residual = point{}
		pad.velocity = point{}
		pad.scrollVelocity = point{}
		pad.scrollResidual = point{}
		pad.smoothVel = point{}
		pad.effectiveSpeed = 0
		pad.travelDist = 0
		pad.released = time.Time{}
		pad.threeFingerDragging = true
		pad.dragging = true
		pad.threeFingerMoved = false
		pad.threeFingerBeganAt = now
		pad.threeFingerExpectCancel = wasSingleDown
		pad.movedAt = now
		if !alreadyDown {
			if pad.send(command{Type: "mouse-down", Button: "left"}) {
				pad.notifyInputActivity()
				pad.notifyClick("left")
			}
			pad.haptic.Medium()
		}
	case "move":
		if !pad.threeFingerDragEnabled() {
			if pad.threeFingerDragging {
				pad.threeFingerDrag("end", point{}, now)
			}
			return
		}
		if !pad.threeFingerDragging {
			return
		}
		if math.IsNaN(delta.x) || math.IsNaN(delta.y) || math.IsInf(delta.x, 0) || math.IsInf(delta.y, 0) || delta.length() > threeFingerMaxStepPt {
			pad.movedAt = now
			return
		}
		if delta == (point{}) {
			pad.movedAt = now
			return
		}
		seconds := max(.004, now.Sub(pad.movedAt).Seconds())
		firstMove := !pad.threeFingerMoved
		pad.movedAt = now
		pad.threeFingerMoved = true
		pad.applyPointerDelta(delta, seconds, firstMove)
		pad.velocity = point{}
		pad.smoothVel = point{}
	case "end":
		if !pad.threeFingerDragging {
			return
		}
		pad.threeFingerDragging = false
		pad.dragging = false
		pad.threeFingerMoved = false
		pad.threeFingerExpectCancel = false
		pad.threeFingerBeganAt = time.Time{}
		pad.residual = point{}
		pad.velocity = point{}
		pad.scrollVelocity = point{}
		pad.scrollResidual = point{}
		pad.smoothVel = point{}
		pad.effectiveSpeed = 0
		pad.travelDist = 0
		pad.released = time.Time{}
		pad.threeFingerCoolUntil = now.Add(threeFingerCoolDelay)
		pad.coolArrows(now, moveCooldown)
		if pad.send(command{Type: "mouse-up", Button: "left"}) {
			pad.notifyMouseAction()
		}
	}
}

func (pad *pad) coolArrows(now time.Time, duration time.Duration) {
	pad.burstUntil = time.Time{}
	pad.coolUntil = now.Add(duration)
}

func (pad *pad) direction(pos point) string {
	w, h := pad.size.x-padEdgeWidth, pad.size.y
	if h < 140 || pos.x < 0 || pos.y < 0 || pos.x > w || pos.y > h {
		return ""
	}
	if pos.x >= .22*w && pos.x <= .78*w {
		depth := min(.18*h, 52)
		if pos.y <= depth {
			return "up"
		}
		if h-pos.y <= depth {
			return "down"
		}
	}
	if pos.y >= .22*h && pos.y <= .78*h {
		depth := min(.18*w, 52)
		if pos.x <= depth {
			return "left"
		}
		if w-pos.x <= depth {
			return "right"
		}
	}
	return ""
}

func (pad *pad) release(now time.Time, cancel bool) {
	if !pad.down {
		if cancel && pad.threeFingerDragging {
			if pad.threeFingerExpectCancel && now.Sub(pad.threeFingerBeganAt) <= threeFingerCancelGrace {
				pad.threeFingerExpectCancel = false
				return
			}
			pad.threeFingerDrag("end", point{}, now)
		}
		if cancel && (pad.SystemSwitcherActive || (pad.switcher != nil && pad.switcher.isActive())) {
			pad.cancelSystemSwitch(true)
		}
		return
	}
	pad.down = false
	wasSwitching := pad.switching
	wasSystem := pad.SystemSwitcherActive
	wasCanceled := pad.switchCanceled
	switch {
	case pad.moved && pad.edge:
		pad.coolArrows(now, scrollCooldown)
	case pad.dragging || wasSwitching || wasCanceled || (pad.moved && !now.Before(pad.burstUntil)):
		pad.coolArrows(now, moveCooldown)
	case pad.braking:
		pad.coolArrows(now, brakeCooldown)
	}
	key := pad.activeDir
	pad.activeDir = ""
	pad.switching = false
	pad.SystemSwitcherActive = false
	pad.switchCanceled = false
	pad.SwitchCancelActive = false
	pad.SwitchCancelProgress = 0
	pad.SwitchDirection = 0
	pad.SwitchSteps = 0
	switch {
	case pad.dragging:
		if pad.send(command{Type: "mouse-up", Button: "left"}) {
			pad.notifyMouseAction()
		}
	case wasCanceled:
	case wasSystem:
		if pad.switcher != nil {
			if cancel {
				pad.switcher.cancel(pad.send, true)
			} else {
				pad.switcher.commit(pad.send)
				pad.haptic.Light()
			}
		}
	case cancel:
	case wasSwitching:
		if len(pad.apps) > 0 {
			app := pad.apps[pad.index]
			pad.send(command{Type: "activate-app", PID: app.PID, BundleID: app.BundleID})
		}
	case pad.moved && pad.edge:
		if now.Sub(pad.movedAt) < scrollInertiaMaxGap && math.Abs(pad.scrollVelocity.y) > scrollInertiaMinVelPtS {
			pad.ticked = now
			return
		}
		pad.scrollVelocity = point{}
		pad.scrollResidual = point{}
	case pad.moved:
		if !now.Before(pad.burstUntil) &&
			now.Sub(pad.movedAt) < coastLastFrameMaxAge &&
			pad.travelDist >= coastMinTravelPt &&
			pad.effectiveSpeed >= coastMinSpeedPtS &&
			pad.smoothVel.length() >= coastMinPixelVelPxS {
			vel := pad.smoothVel
			if mag := vel.length(); mag > coastMaxVelPxS {
				vel = point{vel.x * coastMaxVelPxS / mag, vel.y * coastMaxVelPxS / mag}
			}
			pad.velocity = vel
			pad.smoothVel = point{}
			pad.travelDist = 0
			pad.ticked = now
			return
		}
	case !pad.braking && now.Sub(pad.pressed) < 320*time.Millisecond:
		if pad.fullscreenCanvas {
			if now.Sub(pad.pressed) < fullscreenTapMaxDuration {
				if pad.second {
					pad.lastFullscreenTapAt = time.Time{}
					if pad.send(command{Type: "mouse-click", Button: "left", Count: 2}) {
						pad.notifyMouseAction()
						pad.notifyClick("left")
					}
					pad.haptic.Medium()
				} else {
					pad.lastFullscreenTapAt = now
					pad.lastFullscreenTapPos = pad.start
					if pad.send(command{Type: "mouse-click", Button: "left", Count: 1}) {
						pad.notifyMouseAction()
						pad.notifyClick("left")
					}
					pad.haptic.Light()
				}
			}
		} else if key != "" && now.Sub(pad.pressed) < 240*time.Millisecond && pad.send(command{Type: "key", Key: key}) {
			pad.notifyInputActivity()
			pad.burstUntil = now.Add(arrowBurst)
			pad.haptic.Selection()
			pad.flashDir = key
			pad.flashUntil = now.Add(160 * time.Millisecond)
		} else if pad.second {
			if pad.send(command{Type: "mouse-click", Button: "left", Count: 2}) {
				pad.notifyMouseAction()
				pad.notifyClick("left")
			}
			pad.haptic.Medium()
		} else {
			pad.tap, pad.released = pad.start, now
			pad.haptic.Light()
		}
	}
	pad.velocity = point{}
	pad.smoothVel = point{}
	pad.travelDist = 0
	pad.scrollVelocity = point{}
	pad.scrollResidual = point{}
	pad.dragging = false
}

func (pad *pad) twoFingers(delta point, tap bool) {
	pad.velocity = point{}
	pad.scrollVelocity = point{}
	pad.scrollResidual = point{}
	pad.released = time.Time{}
	if tap {
		if pad.send(command{Type: "mouse-click", Button: "right", Count: 1}) {
			pad.notifyMouseAction()
			pad.notifyClick("right")
		}
		pad.haptic.Medium()
	} else {
		sign := pad.scrollSign()
		if pad.send(command{Type: "s", DX: delta.x * sign, DY: delta.y * sign}) {
			pad.notifyInputActivity()
		}
	}
}

func (pad *pad) flushTap() {
	if !pad.released.IsZero() {
		if pad.send(command{Type: "mouse-click", Button: "left", Count: 1}) {
			pad.notifyMouseAction()
			pad.notifyClick("left")
		}
		pad.released = time.Time{}
	}
}

func (pad *pad) stepEdgeWidth(now time.Time) bool {
	if pad.edgeWidth < padEdgeWidth {
		pad.edgeWidth = padEdgeWidth
	}
	target := float64(padEdgeWidth)
	if pad.edgeScrolling() {
		target = padEdgeExpandedWidth
	}
	if math.Abs(target-pad.edgeWidth) < 0.5 {
		pad.edgeWidth = target
		pad.edgeTick = time.Time{}
		return false
	}
	dt := 16 * time.Millisecond
	if !pad.edgeTick.IsZero() {
		dt = min(50*time.Millisecond, max(4*time.Millisecond, now.Sub(pad.edgeTick)))
	}
	pad.edgeTick = now
	alpha := 1 - math.Exp(-dt.Seconds()/0.055)
	pad.edgeWidth += (target - pad.edgeWidth) * alpha
	if math.Abs(target-pad.edgeWidth) < 0.5 {
		pad.edgeWidth = target
		pad.edgeTick = time.Time{}
		return false
	}
	return true
}

func (pad *pad) frame(now time.Time) bool {
	animatingEdge := pad.stepEdgeWidth(now)
	hudActive := false
	if pad.flashDir != "" {
		if now.Before(pad.flashUntil) {
			hudActive = true
		} else {
			pad.flashDir = ""
		}
	}
	if !pad.twoFingerScrollUntil.IsZero() {
		if now.Before(pad.twoFingerScrollUntil) {
			hudActive = true
		} else {
			pad.twoFingerScrollUntil = time.Time{}
		}
	}
	if !pad.released.IsZero() {
		if now.Sub(pad.released) < doubleTapWindow {
			return true
		}
		pad.flushTap()
	}
	if pad.down {
		pad.hold(now)
		return animatingEdge || hudActive || (!pad.moved && !pad.dragging && !pad.switching)
	}
	if pad.scrollVelocity.length() > 0 {
		seconds := now.Sub(pad.ticked).Seconds()
		if seconds > .15 || pad.scrollVelocity.length() < scrollInertiaStopVelPtS {
			pad.scrollVelocity = point{}
			pad.scrollResidual = point{}
			pad.coolArrows(now, scrollCooldown)
			return animatingEdge || hudActive
		}
		if seconds > 0 {
			decay := math.Exp(-seconds * scrollInertiaDecayRate)
			dx := pad.scrollVelocity.x * (1 - decay) / scrollInertiaDecayRate
			dy := pad.scrollVelocity.y * (1 - decay) / scrollInertiaDecayRate
			pad.scrollPixels(dx, dy)
			pad.scrollVelocity = point{pad.scrollVelocity.x * decay, pad.scrollVelocity.y * decay}
		}
		pad.ticked = now
		return true
	}
	seconds := now.Sub(pad.ticked).Seconds()
	if seconds > .15 || pad.velocity.length() < 12 {
		if pad.velocity.length() > 0 {
			pad.coolArrows(now, moveCooldown)
		}
		pad.velocity = point{}
		return animatingEdge || hudActive
	}
	decay := math.Exp(-seconds * 14)
	pad.movePixels(point{pad.velocity.x * (1 - decay) / 14, pad.velocity.y * (1 - decay) / 14})
	pad.velocity = point{pad.velocity.x * decay, pad.velocity.y * decay}
	pad.ticked = now
	return true
}
