import assert from 'node:assert/strict';
import test from 'node:test';
import {
  DEFAULT_APP_SWITCH_CANCEL_SLIDE_PX,
  DEFAULT_APP_SWITCH_HOLD_MS,
  DEFAULT_APP_SWITCH_STEP_PX,
  DEFAULT_BRAKE_COOLDOWN_MS,
  DEFAULT_DOUBLE_TAP_WINDOW_MS,
  DEFAULT_DPAD_BURST_CANCEL_PX,
  DEFAULT_DPAD_BURST_MS,
  DEFAULT_DRAG_HOLD_MS,
  DEFAULT_MOVE_COOLDOWN_MS,
  DEFAULT_SCROLL_COOLDOWN_MS,
  DEFAULT_HOST_SCREEN,
  DEFAULT_INPUT_MAX_BUFFERED_BYTES,
  DEFAULT_TRACKPAD_SENSITIVITY,
  FAST_SPEED_THRESHOLD_PX_S,
  MAX_COALESCED_DELTA_PX,
  MAX_EVENT_DELTA_PX,
  MAX_TRACKPAD_SENSITIVITY,
  MIN_TRACKPAD_SENSITIVITY,
  MOVE_COAST_MIN_SPEED_PX_S,
  SLOW_SPEED_THRESHOLD_PX_S,
  clampSensitivity,
  computePointerAcceleration,
  computePointerDelta,
  createInputFrameCoalescer,
  createSubPixelAccumulator,
  createTrackpadController,
  detectCardinalDirection,
  normalizeHostScreen,
} from '../public/trackpad.js';

function createFakeScheduler() {
  let nextId = 1;
  const timers = new Map();
  return {
    scheduleTimer(fn, ms) {
      const id = nextId++;
      timers.set(id, { fn, ms });
      return id;
    },
    clearTimer(id) {
      timers.delete(id);
    },
    flushAll() {
      const entries = Array.from(timers.entries());
      timers.clear();
      for (const [, entry] of entries) {
        entry.fn();
      }
    },
    pendingCount() {
      return timers.size;
    },
  };
}

const BOUNDS = { left: 0, top: 0, width: 360, height: 420 };

test('acceleration curve, deadzone debounce, and sensitivity clamping', () => {
  assert.equal(clampSensitivity('bad'), DEFAULT_TRACKPAD_SENSITIVITY);
  assert.equal(clampSensitivity(0.1), MIN_TRACKPAD_SENSITIVITY);
  assert.equal(clampSensitivity(9.9), MAX_TRACKPAD_SENSITIVITY);
  assert.equal(clampSensitivity(1.6), 1.6);

  // Deadzone suppresses micro-jitter.
  assert.deepEqual(computePointerDelta(0.1, -0.1, 16, 1.0), { dx: 0, dy: 0, suppressed: true });

  // Slow movement (< 65 px/s) uses macOS-style 0.45~0.75 precision gain;
  // fast movement (> 420 px/s) scales nonlinearly beyond the legacy 3.5x linear cap
  // so a single flick on a phone pad can traverse an entire desktop display.
  const zeroAccel = computePointerAcceleration(0);
  const slowAccel = computePointerAcceleration(30);
  const slowBoundary = computePointerAcceleration(SLOW_SPEED_THRESHOLD_PX_S);
  const midAccel = computePointerAcceleration(300);
  const fastBoundary = computePointerAcceleration(FAST_SPEED_THRESHOLD_PX_S);
  const fastAccel = computePointerAcceleration(1200);
  assert.equal(zeroAccel, 0.45);
  assert.ok(slowAccel > 0.45 && slowAccel < 0.75, `slowAccel=${slowAccel}`);
  assert.ok(Math.abs(slowBoundary - 0.75) < 0.001, `slowBoundary=${slowBoundary}`);
  assert.ok(midAccel > slowBoundary && midAccel < fastBoundary, `midAccel=${midAccel}`);
  assert.ok(fastAccel > fastBoundary && fastAccel > 6.0, `fastAccel=${fastAccel}`);

  // Curve is strictly monotonic across all three speed regimes.
  let prev = computePointerAcceleration(0);
  for (const v of [10, 30, 64, 65, 120, 250, 420, 600, 900, 1400, 2000]) {
    const cur = computePointerAcceleration(v);
    assert.ok(cur > prev, `expected monotonic curve at ${v}px/s: ${cur} <= ${prev}`);
    prev = cur;
  }

  const slowDelta = computePointerDelta(2, 0, 32, 1.0);
  const fastDelta = computePointerDelta(20, 0, 16, 1.0);
  assert.equal(slowDelta.suppressed, false);
  assert.equal(fastDelta.suppressed, false);
  assert.ok(fastDelta.dx / 20 > slowDelta.dx / 2, 'fast swipe should have higher gain than slow move');

  const doubled = computePointerDelta(4, -2, 16, 2.0);
  const normal = computePointerDelta(4, -2, 16, 1.0);
  assert.ok(Math.abs(doubled.dx - normal.dx * 2) <= 0.02);
  assert.ok(Math.abs(doubled.dy - normal.dy * 2) <= 0.02);

  // Extreme single-event deltas are clamped below the host 400px single-frame ceiling.
  const huge = computePointerDelta(120, 90, 8, 1.0, 0.25, { hostScreenWidth: 3840, padWidth: 180 });
  assert.ok(Math.hypot(huge.dx, huge.dy) <= MAX_EVENT_DELTA_PX + 0.05);
  assert.ok(MAX_EVENT_DELTA_PX < 400);
  assert.ok(MAX_COALESCED_DELTA_PX < 400);
});

test('single-finger move emits accelerated deltas and resets OLED activity', () => {
  const moves = [];
  let activities = 0;
  const ctrl = createTrackpadController({
    onMove: (dx, dy) => moves.push({ dx, dy }),
    onActivity: () => { activities += 1; },
  });

  ctrl.pointerDown({ id: 1, x: 120, y: 200, time: 0, bounds: BOUNDS });
  // Micro move within 6px tap threshold does not move cursor yet.
  ctrl.pointerMove({ id: 1, x: 122, y: 201, time: 16 });
  assert.equal(moves.length, 0);

  // Breaking out of tap threshold enters move mode.
  ctrl.pointerMove({ id: 1, x: 132, y: 196, time: 32 });
  ctrl.pointerMove({ id: 1, x: 148, y: 190, time: 48 });
  ctrl.pointerUp({ id: 1, x: 148, y: 190, time: 64 });

  assert.equal(moves.length, 2);
  assert.ok(moves[0].dx > 0 && moves[0].dy < 0);
  assert.ok(moves[1].dx > 0 && moves[1].dy < 0);
  assert.ok(activities >= 5);
  ctrl.reset();
});

test('single-finger tap emits left click and double-tap emits count:2 without stray single click', () => {
  const sched = createFakeScheduler();
  const clicks = [];
  const ctrl = createTrackpadController({
    onClick: (button, count) => clicks.push({ button, count }),
    scheduleTimer: sched.scheduleTimer,
    clearTimer: sched.clearTimer,
  });

  // Single tap -> wait doubleTapWindow -> left click count:1.
  ctrl.pointerDown({ id: 1, x: 100, y: 150, time: 0, bounds: BOUNDS });
  ctrl.pointerUp({ id: 1, x: 101, y: 151, time: 70 });
  assert.equal(clicks.length, 0);
  assert.equal(sched.pendingCount(), 1);
  sched.flushAll();
  assert.deepEqual(clicks, [{ button: 'left', count: 1 }]);

  // Double tap within window -> only count:2.
  clicks.length = 0;
  ctrl.pointerDown({ id: 2, x: 100, y: 150, time: 500, bounds: BOUNDS });
  ctrl.pointerUp({ id: 2, x: 101, y: 150, time: 560 });
  ctrl.pointerDown({ id: 3, x: 102, y: 151, time: 560 + DEFAULT_DOUBLE_TAP_WINDOW_MS - 40, bounds: BOUNDS });
  ctrl.pointerUp({ id: 3, x: 103, y: 151, time: 560 + DEFAULT_DOUBLE_TAP_WINDOW_MS + 10 });
  sched.flushAll();
  assert.deepEqual(clicks, [{ button: 'left', count: 2 }]);
});

test('tap-and-drag via move and via hold emit mouse-down, moves, and mouse-up including forced release', () => {
  const sched = createFakeScheduler();
  const events = [];
  const states = [];
  const ctrl = createTrackpadController({
    onClick: (button, count) => events.push(['click', button, count]),
    onMouseDown: button => events.push(['down', button]),
    onMove: (dx, dy) => events.push(['move', dx, dy]),
    onMouseUp: button => events.push(['up', button]),
    onStateChange: s => states.push(s),
    scheduleTimer: sched.scheduleTimer,
    clearTimer: sched.clearTimer,
  });

  // 1. Tap-and-drag initiated by moving on second touch.
  ctrl.pointerDown({ id: 1, x: 150, y: 150, time: 0, bounds: BOUNDS });
  ctrl.pointerUp({ id: 1, x: 150, y: 150, time: 60 });
  ctrl.pointerDown({ id: 2, x: 152, y: 150, time: 130, bounds: BOUNDS });
  ctrl.pointerMove({ id: 2, x: 170, y: 165, time: 150 });
  assert.equal(ctrl.isDragging(), true);
  assert.equal(states.at(-1).dragging, true);
  ctrl.pointerMove({ id: 2, x: 190, y: 175, time: 166 });
  ctrl.pointerUp({ id: 2, x: 190, y: 175, time: 200 });
  assert.equal(ctrl.isDragging(), false);
  assert.equal(events[0][0], 'down');
  assert.equal(events[1][0], 'move');
  assert.equal(events[2][0], 'move');
  assert.deepEqual(events[3], ['up', 'left']);

  // 2. Tap-and-drag initiated by hold timer, then forceReleaseDrag() (e.g. hide/disconnect/remote disabled).
  events.length = 0;
  ctrl.pointerDown({ id: 4, x: 100, y: 100, time: 500, bounds: BOUNDS });
  ctrl.pointerUp({ id: 4, x: 100, y: 100, time: 550 });
  ctrl.pointerDown({ id: 5, x: 100, y: 100, time: 610, bounds: BOUNDS });
  assert.equal(sched.pendingCount(), 1, 'drag hold timer should be armed');
  sched.flushAll();
  assert.equal(ctrl.isDragging(), true);
  assert.deepEqual(events, [['down', 'left']]);
  assert.equal(ctrl.forceReleaseDrag(), true);
  assert.equal(ctrl.isDragging(), false);
  assert.deepEqual(events, [['down', 'left'], ['up', 'left']]);
  // Repeated forceReleaseDrag is a safe no-op.
  assert.equal(ctrl.forceReleaseDrag(), false);
  assert.ok(DEFAULT_DRAG_HOLD_MS > 0);
});

test('two-finger tap emits single right click and two-finger slide scrolls with natural scroll toggle', () => {
  const clicks = [];
  const scrolls = [];
  const moves = [];
  const ctrl = createTrackpadController({
    naturalScroll: true,
    onClick: (button, count) => clicks.push({ button, count }),
    onScroll: (dx, dy) => scrolls.push({ dx, dy }),
    onMove: (dx, dy) => moves.push({ dx, dy }),
  });

  // Two-finger tap -> exactly one right click even as fingers lift sequentially.
  ctrl.pointerDown({ id: 1, x: 100, y: 200, time: 0, bounds: BOUNDS });
  ctrl.pointerDown({ id: 2, x: 160, y: 200, time: 20, bounds: BOUNDS });
  ctrl.pointerUp({ id: 1, x: 101, y: 200, time: 90 });
  ctrl.pointerUp({ id: 2, x: 160, y: 201, time: 110 });
  assert.deepEqual(clicks, [{ button: 'right', count: 1 }]);
  assert.equal(moves.length, 0);

  // Two-finger scroll with naturalScroll=true: slide down -> dy > 0, slide up -> dy < 0.
  ctrl.pointerDown({ id: 3, x: 100, y: 200, time: 300, bounds: BOUNDS });
  ctrl.pointerDown({ id: 4, x: 160, y: 200, time: 310, bounds: BOUNDS });
  ctrl.pointerMove({ id: 3, x: 100, y: 220, time: 326 });
  ctrl.pointerMove({ id: 4, x: 160, y: 220, time: 326 });
  assert.ok(scrolls.length >= 1);
  assert.ok(scrolls.every(s => s.dy > 0), 'natural scroll down must produce dy > 0');

  scrolls.length = 0;
  ctrl.pointerMove({ id: 3, x: 100, y: 195, time: 342 });
  ctrl.pointerMove({ id: 4, x: 160, y: 195, time: 342 });
  assert.ok(scrolls.every(s => s.dy < 0), 'natural scroll up must produce dy < 0');

  // Lifting 1 finger enters cooldown and does not emit stray cursor move on the remaining finger.
  ctrl.pointerUp({ id: 3, x: 100, y: 195, time: 360 });
  ctrl.pointerMove({ id: 4, x: 180, y: 195, time: 380 });
  ctrl.pointerUp({ id: 4, x: 180, y: 195, time: 400 });
  assert.equal(moves.length, 0);

  // naturalScroll=false reverses scroll sign.
  scrolls.length = 0;
  ctrl.setNaturalScroll(false);
  ctrl.pointerDown({ id: 5, x: 100, y: 200, time: 500, bounds: BOUNDS });
  ctrl.pointerDown({ id: 6, x: 160, y: 200, time: 510, bounds: BOUNDS });
  ctrl.pointerMove({ id: 5, x: 100, y: 220, time: 526 });
  ctrl.pointerMove({ id: 6, x: 160, y: 220, time: 526 });
  assert.ok(scrolls.every(s => s.dy < 0), 'traditional scroll down must invert to dy < 0');
});

test('second finger brief tap after single-finger move or edge scroll does not trigger right click', () => {
  const clicks = [];
  const moves = [];
  const scrolls = [];
  const ctrl = createTrackpadController({
    onClick: (button, count) => clicks.push({ button, count }),
    onMove: (dx, dy) => moves.push({ dx, dy }),
    onScroll: (dx, dy) => scrolls.push({ dx, dy }),
  });

  // 1. Single finger slides past tap threshold (entering 'move'), then second finger taps and lifts.
  ctrl.pointerDown({ id: 1, x: 100, y: 200, time: 0, bounds: BOUNDS });
  ctrl.pointerMove({ id: 1, x: 130, y: 200, time: 20 });
  assert.equal(moves.length, 1);
  ctrl.pointerDown({ id: 2, x: 180, y: 210, time: 40, bounds: BOUNDS });
  ctrl.pointerUp({ id: 2, x: 180, y: 210, time: 90 });
  ctrl.pointerUp({ id: 1, x: 130, y: 200, time: 110 });
  assert.deepEqual(clicks, [], 'must not emit mouse-click(right) after single-finger slide');

  // 2. Right-edge vertical scroll followed by stray second finger tap also suppresses right click.
  ctrl.pointerDown({ id: 3, x: 345, y: 240, time: 300, bounds: BOUNDS });
  ctrl.pointerMove({ id: 3, x: 345, y: 210, time: 320 });
  assert.equal(scrolls.length, 1);
  ctrl.pointerDown({ id: 4, x: 150, y: 210, time: 340, bounds: BOUNDS });
  ctrl.pointerUp({ id: 4, x: 150, y: 210, time: 380 });
  ctrl.pointerUp({ id: 3, x: 345, y: 210, time: 400 });
  assert.deepEqual(clicks, [], 'must not emit mouse-click(right) after edge-scroll slide');

  // 3. Subsequent clean two-finger tap without prior single-finger slide still emits right click.
  ctrl.pointerDown({ id: 5, x: 120, y: 200, time: 600, bounds: BOUNDS });
  ctrl.pointerDown({ id: 6, x: 170, y: 200, time: 615, bounds: BOUNDS });
  ctrl.pointerUp({ id: 5, x: 120, y: 200, time: 680 });
  ctrl.pointerUp({ id: 6, x: 170, y: 200, time: 695 });
  assert.deepEqual(clicks, [{ button: 'right', count: 1 }]);
});

test('right-edge 28px strip performs smooth single-finger vertical scroll respecting naturalScroll without moving pointer', () => {
  const sched = createFakeScheduler();
  const scrolls = [];
  const moves = [];
  const clicks = [];
  const states = [];
  const ctrl = createTrackpadController({
    naturalScroll: true,
    onMove: (dx, dy) => moves.push({ dx, dy }),
    onScroll: (dx, dy) => scrolls.push({ dx, dy }),
    onClick: (button, count) => clicks.push({ button, count }),
    onStateChange: s => states.push(s),
    scheduleTimer: sched.scheduleTimer,
    clearTimer: sched.clearTimer,
  });

  // Touch inside rightmost 28px strip (x = 345 in width 360) and slide up then down.
  ctrl.pointerDown({ id: 1, x: 345, y: 250, time: 0, bounds: BOUNDS });
  ctrl.pointerMove({ id: 1, x: 345, y: 230, time: 16 }); // -20px -> naturalScroll=true => dy = -20
  assert.equal(states.at(-1).edgeScroll, true);
  assert.equal(states.at(-1).scrolling, true);
  assert.equal(states.at(-1).mode, 'edge-scroll');
  ctrl.pointerMove({ id: 1, x: 344, y: 215, time: 32 }); // -15px (slight horizontal drift stays pure vertical scroll)
  ctrl.pointerMove({ id: 1, x: 346, y: 245, time: 48 }); // +30px => dy = +30
  ctrl.pointerUp({ id: 1, x: 346, y: 245, time: 64 });

  assert.equal(moves.length, 0, 'right-edge vertical scroll must never move pointer');
  assert.equal(clicks.length, 0);
  assert.deepEqual(scrolls, [
    { dx: 0, dy: -20 },
    { dx: 0, dy: -15 },
    { dx: 0, dy: 30 },
  ]);
  assert.equal(states.at(-1).edgeScroll, false);
  assert.equal(states.at(-1).scrolling, false);

  // naturalScroll=false reverses right-edge scroll direction.
  scrolls.length = 0;
  ctrl.setNaturalScroll(false);
  ctrl.pointerDown({ id: 2, x: 350, y: 200, time: 100, bounds: BOUNDS });
  ctrl.pointerMove({ id: 2, x: 350, y: 224, time: 116 }); // +24px -> inverted => dy = -24
  ctrl.pointerMove({ id: 2, x: 350, y: 210, time: 132 }); // -14px -> inverted => dy = +14
  ctrl.pointerUp({ id: 2, x: 350, y: 210, time: 148 });
  assert.equal(moves.length, 0);
  assert.deepEqual(scrolls, [
    { dx: 0, dy: -24 },
    { dx: 0, dy: 14 },
  ]);

  // Swiping horizontally out of the right edge enters normal cursor move instead of edge scroll.
  scrolls.length = 0;
  ctrl.pointerDown({ id: 3, x: 350, y: 200, time: 200, bounds: BOUNDS });
  ctrl.pointerMove({ id: 3, x: 320, y: 200, time: 220 });
  ctrl.pointerUp({ id: 3, x: 320, y: 200, time: 240 });
  assert.equal(scrolls.length, 0);
  assert.equal(moves.length, 1);
  assert.ok(moves[0].dx < 0);

  // The first tap stops the flick. The next one still clicks.
  assert.equal(ctrl.isCoasting(), true);
  ctrl.pointerDown({ id: 4, x: 345, y: 200, time: 300, bounds: BOUNDS });
  ctrl.pointerUp({ id: 4, x: 345, y: 201, time: 360 });
  sched.flushAll();
  assert.deepEqual(clicks, []);
  ctrl.pointerDown({ id: 5, x: 345, y: 200, time: 500, bounds: BOUNDS });
  ctrl.pointerUp({ id: 5, x: 345, y: 201, time: 540 });
  sched.flushAll();
  assert.deepEqual(clicks, [{ button: 'left', count: 1 }]);
});

test('input frame coalescer merges deltas at 60Hz and drops when closed or backpressured', () => {
  const sent = [];
  let channel = { readyState: 'open', bufferedAmount: 0, send: data => sent.push(JSON.parse(data)) };
  let rafCallback = null;
  const coalescer = createInputFrameCoalescer({
    getChannel: () => channel,
    requestFrame: fn => {
      rafCallback = fn;
      return 1;
    },
    cancelFrame: () => {
      rafCallback = null;
    },
  });

  coalescer.queueMove(3.125, -1.5);
  coalescer.queueMove(4.25, 0.5);
  coalescer.queueScroll(0, -10);
  coalescer.queueScroll(0, -8);
  assert.equal(sent.length, 0);
  rafCallback();
  assert.deepEqual(sent, [
    { t: 'm', dx: 7.38, dy: -1 },
    { t: 's', dx: 0, dy: -18 },
  ]);

  // Drop when bufferedAmount exceeds limit.
  sent.length = 0;
  channel.bufferedAmount = DEFAULT_INPUT_MAX_BUFFERED_BYTES + 1;
  coalescer.queueMove(5, 5);
  rafCallback();
  assert.equal(sent.length, 0);

  // Drop when channel not open.
  channel = { readyState: 'connecting', bufferedAmount: 0, send: data => sent.push(JSON.parse(data)) };
  coalescer.queueMove(5, 5);
  rafCallback();
  assert.equal(sent.length, 0);
});

test('Apple TV 4-direction cardinal taps emit arrow keys immediately while slides move cursor', () => {
  const sched = createFakeScheduler();
  const arrows = [];
  const clicks = [];
  const moves = [];
  const states = [];
  const ctrl = createTrackpadController({
    cardinalDpadEnabled: true,
    onArrowKey: dir => arrows.push(dir),
    onClick: (button, count) => clicks.push({ button, count }),
    onMove: (dx, dy) => moves.push({ dx, dy }),
    onStateChange: s => states.push(s),
    scheduleTimer: sched.scheduleTimer,
    clearTimer: sched.clearTimer,
  });

  // Usable pad area for BOUNDS (width 360, height 420, edge 28) is 332 x 420.
  assert.equal(detectCardinalDirection(166, 30, BOUNDS), 'up');
  assert.equal(detectCardinalDirection(166, 390, BOUNDS), 'down');
  assert.equal(detectCardinalDirection(30, 210, BOUNDS), 'left');
  assert.equal(detectCardinalDirection(300, 210, BOUNDS), 'right');
  assert.equal(detectCardinalDirection(166, 210, BOUNDS), null); // center
  assert.equal(detectCardinalDirection(20, 20, BOUNDS), null); // top-left corner

  // Tap each of the 4 cardinal focus points -> arrow key fires immediately without waiting for doubleTapWindow.
  const points = [
    ['up', 166, 30],
    ['down', 166, 390],
    ['left', 30, 210],
    ['right', 300, 210],
  ];
  let t = 0;
  for (const [dir, x, y] of points) {
    ctrl.pointerDown({ id: 1, x, y, time: t, bounds: BOUNDS });
    assert.equal(states.at(-1).activeDir, dir);
    ctrl.pointerUp({ id: 1, x, y, time: t + 50 });
    assert.equal(states.at(-1).activeDir, null);
    t += 120;
  }
  assert.deepEqual(arrows, ['up', 'down', 'left', 'right']);
  assert.equal(clicks.length, 0);
  assert.equal(sched.pendingCount(), 0, 'cardinal arrow taps must not arm pendingTap timer');

  // Starting in a cardinal zone and sliding transitions smoothly into cursor move without firing arrow key.
  arrows.length = 0;
  ctrl.pointerDown({ id: 2, x: 166, y: 30, time: 1000, bounds: BOUNDS });
  assert.equal(states.at(-1).activeDir, 'up');
  ctrl.pointerMove({ id: 2, x: 190, y: 50, time: 1016 });
  assert.equal(states.at(-1).activeDir, null);
  assert.equal(states.at(-1).mode, 'move');
  ctrl.pointerUp({ id: 2, x: 190, y: 50, time: 1040 });
  assert.equal(arrows.length, 0);
  assert.equal(moves.length, 1);
});

test('cardinal edge D-pad defaults to disabled, respects Neon 5.1 cooldowns, burst exemption, and left-click fallback', () => {
  assert.equal(DEFAULT_MOVE_COOLDOWN_MS, 750);
  assert.equal(DEFAULT_SCROLL_COOLDOWN_MS, 600);
  assert.equal(DEFAULT_BRAKE_COOLDOWN_MS, 350);
  assert.equal(DEFAULT_DPAD_BURST_MS, 1200);
  assert.equal(DEFAULT_DPAD_BURST_CANCEL_PX, 8);

  // Unified hitbox: min(18%, 52pt) inward band + 22% corner exclusion.
  // For BOUNDS (usable 332x420), bandX=52, bandY=52, corners at <22% or >78% return null.
  assert.equal(detectCardinalDirection(60, 20, BOUNDS), null); // top-left 22% corner exclusion (60/332 = 0.18 < 0.22)
  assert.equal(detectCardinalDirection(166, 52, BOUNDS), 'up');
  assert.equal(detectCardinalDirection(166, 53, BOUNDS), null);

  let fakeNow = 0;
  const sched = createFakeScheduler();
  const arrows = [];
  const clicks = [];
  const states = [];
  const ctrl = createTrackpadController({
    onArrowKey: dir => arrows.push(dir),
    onClick: (button, count) => clicks.push({ button, count }),
    onStateChange: s => states.push(s),
    scheduleTimer: sched.scheduleTimer,
    clearTimer: sched.clearTimer,
    now: () => fakeNow,
  });

  // 1. Default state: disabled; edge taps emit normal left clicks and never highlight activeDir.
  assert.equal(ctrl.getCardinalDpadEnabled(), false);
  ctrl.pointerDown({ id: 1, x: 166, y: 30, time: 0, bounds: BOUNDS });
  assert.equal(states.at(-1).activeDir, null);
  assert.equal(states.at(-1).cardinalDpadEnabled, false);
  ctrl.pointerUp({ id: 1, x: 166, y: 30, time: 40 });
  sched.flushAll();
  assert.equal(arrows.length, 0);
  assert.deepEqual(clicks, [{ button: 'left', count: 1 }]);

  // 2. Enable D-pad: idle tap fires arrow key and enters 1200ms burst hot-state (zero cooldown).
  clicks.length = 0;
  ctrl.setCardinalDpadEnabled(true);
  assert.equal(ctrl.getCardinalDpadEnabled(), true);
  fakeNow = 100;
  ctrl.pointerDown({ id: 2, x: 166, y: 30, time: 100, bounds: BOUNDS });
  assert.equal(states.at(-1).activeDir, 'up');
  fakeNow = 140;
  ctrl.pointerUp({ id: 2, x: 166, y: 30, time: 140 });
  assert.deepEqual(arrows, ['up']);

  // Consecutive arrow tap within 1200ms burst hot-state fires immediately.
  fakeNow = 240;
  ctrl.pointerDown({ id: 21, x: 166, y: 390, time: 240, bounds: BOUNDS });
  assert.equal(states.at(-1).activeDir, 'down');
  fakeNow = 270;
  ctrl.pointerUp({ id: 21, x: 166, y: 390, time: 270 });
  assert.deepEqual(arrows, ['up', 'down']);

  // 3. Pointer slide >= 8pt cancels burst hot-state and starts 750ms move cooldown on lift.
  arrows.length = 0;
  fakeNow = 300;
  ctrl.pointerDown({ id: 3, x: 160, y: 200, time: 300, bounds: BOUNDS });
  fakeNow = 360;
  ctrl.pointerMove({ id: 3, x: 176, y: 206, time: 360 });
  fakeNow = 420;
  ctrl.pointerUp({ id: 3, x: 176, y: 206, time: 420 });
  assert.equal(ctrl.isCoasting(), false);
  assert.equal(states.at(-1).dpadCooldown, true);

  // Tap edge zone during 750ms cooldown (t=900ms < 420 + 750 = 1170ms): degrades to normal left click.
  fakeNow = 900;
  ctrl.pointerDown({ id: 4, x: 166, y: 30, time: 900, bounds: BOUNDS });
  assert.equal(states.at(-1).activeDir, null);
  assert.equal(states.at(-1).dpadCooldown, true);
  fakeNow = 940;
  ctrl.pointerUp({ id: 4, x: 166, y: 30, time: 940 });
  sched.flushAll();
  assert.equal(arrows.length, 0);
  assert.deepEqual(clicks, [{ button: 'left', count: 1 }]);

  // After >= 750ms idle (t=1180ms >= 1170ms): arrow key responds again.
  fakeNow = 1180;
  ctrl.pointerDown({ id: 5, x: 166, y: 390, time: 1180, bounds: BOUNDS });
  assert.equal(states.at(-1).activeDir, 'down');
  assert.equal(states.at(-1).dpadCooldown, false);
  fakeNow = 1220;
  ctrl.pointerUp({ id: 5, x: 166, y: 390, time: 1220 });
  assert.deepEqual(arrows, ['down']);

  // 4. Right-edge scroll triggers 600ms scroll cooldown.
  arrows.length = 0;
  clicks.length = 0;
  fakeNow = 2500;
  ctrl.pointerDown({ id: 6, x: 345, y: 200, time: 2500, bounds: BOUNDS });
  fakeNow = 2600;
  ctrl.pointerMove({ id: 6, x: 345, y: 214, time: 2600 });
  fakeNow = 2700;
  ctrl.pointerUp({ id: 6, x: 345, y: 214, time: 2700 });
  assert.equal(ctrl.isCoasting(), false);
  assert.equal(states.at(-1).dpadCooldown, true);

  // At t=3000ms (< 2700 + 600 = 3300ms): still in scroll cooldown -> left click fallback.
  fakeNow = 3000;
  ctrl.pointerDown({ id: 7, x: 30, y: 210, time: 3000, bounds: BOUNDS });
  assert.equal(states.at(-1).activeDir, null);
  fakeNow = 3030;
  ctrl.pointerUp({ id: 7, x: 30, y: 210, time: 3030 });
  sched.flushAll();
  assert.equal(arrows.length, 0);
  assert.deepEqual(clicks, [{ button: 'left', count: 1 }]);

  // At t=3320ms (>= 3300ms): ready again.
  fakeNow = 3320;
  ctrl.pointerDown({ id: 8, x: 30, y: 210, time: 3320, bounds: BOUNDS });
  assert.equal(states.at(-1).activeDir, 'left');
  ctrl.setCardinalDpadEnabled(false);
  assert.equal(states.at(-1).activeDir, null);
  assert.equal(states.at(-1).cardinalDpadEnabled, false);
});

test('braking active coasting blocks edge D-pad and arms 350ms short cooldown', () => {
  let fakeNow = 0;
  const sched = createFakeScheduler();
  const frames = [];
  const arrows = [];
  const clicks = [];
  const ctrl = createTrackpadController({
    edgeArrowsEnabled: true,
    onArrowKey: dir => arrows.push(dir),
    onClick: (button, count) => clicks.push({ button, count }),
    scheduleTimer: sched.scheduleTimer,
    clearTimer: sched.clearTimer,
    requestFrame: fn => { frames.push(fn); return frames.length; },
    cancelFrame: () => {},
    now: () => fakeNow,
  });

  // Fast flick to start inertial coasting.
  fakeNow = 100;
  ctrl.pointerDown({ id: 1, x: 160, y: 200, time: 100, bounds: BOUNDS });
  fakeNow = 112;
  ctrl.pointerMove({ id: 1, x: 200, y: 200, time: 112 });
  fakeNow = 124;
  ctrl.pointerMove({ id: 1, x: 250, y: 200, time: 124 });
  fakeNow = 130;
  ctrl.pointerUp({ id: 1, x: 250, y: 200, time: 130 });
  assert.equal(ctrl.isCoasting(), true);

  // Tap edge to brake coasting -> must NOT emit arrow key, arms 350ms cooldown on release.
  fakeNow = 150;
  ctrl.pointerDown({ id: 2, x: 166, y: 30, time: 150, bounds: BOUNDS });
  assert.equal(ctrl.isCoasting(), false);
  fakeNow = 180;
  ctrl.pointerUp({ id: 2, x: 166, y: 30, time: 180 });
  assert.equal(arrows.length, 0);

  sched.flushAll();
  assert.deepEqual(clicks, [], 'braking must not queue a delayed click');

  // Tap within 350ms brake cooldown (t=400 < 180 + 350 = 530ms) -> still blocked.
  fakeNow = 400;
  ctrl.pointerDown({ id: 3, x: 166, y: 30, time: 400, bounds: BOUNDS });
  fakeNow = 430;
  ctrl.pointerUp({ id: 3, x: 166, y: 30, time: 430 });
  sched.flushAll();
  assert.equal(arrows.length, 0);

  // After 350ms brake cooldown (t=540 >= 530ms) -> D-pad responds again.
  fakeNow = 540;
  ctrl.pointerDown({ id: 4, x: 166, y: 30, time: 540, bounds: BOUNDS });
  fakeNow = 570;
  ctrl.pointerUp({ id: 4, x: 166, y: 30, time: 570 });
  assert.deepEqual(arrows, ['up']);
});

test('single-finger long-press enters app-switch mode and horizontal swipe steps without moving cursor', () => {
  const sched = createFakeScheduler();
  const events = [];
  const moves = [];
  const clicks = [];
  const states = [];
  const ctrl = createTrackpadController({
    onMove: (dx, dy) => moves.push({ dx, dy }),
    onClick: (button, count) => clicks.push({ button, count }),
    onAppSwitchStart: () => events.push(['start']),
    onAppSwitchStep: (delta, total) => events.push(['step', delta, total]),
    onAppSwitchEnd: info => events.push(['end', info]),
    onStateChange: s => states.push(s),
    scheduleTimer: sched.scheduleTimer,
    clearTimer: sched.clearTimer,
  });

  assert.ok(DEFAULT_APP_SWITCH_HOLD_MS > 0);
  assert.ok(DEFAULT_APP_SWITCH_STEP_PX > 0);

  // Hold still in center until long-press timer triggers app-switch mode.
  ctrl.pointerDown({ id: 1, x: 160, y: 200, time: 0, bounds: BOUNDS });
  // Micro jitter within tap threshold does not cancel long-press.
  ctrl.pointerMove({ id: 1, x: 162, y: 201, time: 100 });
  assert.equal(sched.pendingCount(), 1, 'app-switch hold timer should be armed');
  sched.flushAll();

  assert.equal(states.at(-1).appSwitching, true);
  assert.equal(states.at(-1).mode, 'app-switch');
  assert.deepEqual(events, [['start']]);

  // Horizontal swipe right 2 steps, then back left 1 step.
  const step = DEFAULT_APP_SWITCH_STEP_PX;
  ctrl.pointerMove({ id: 1, x: 162 + step + 2, y: 202, time: 420 });
  ctrl.pointerMove({ id: 1, x: 162 + step * 2 + 4, y: 204, time: 450 });
  // Small reversal less than stepPx does not jitter back.
  ctrl.pointerMove({ id: 1, x: 162 + step * 2 - 12, y: 204, time: 470 });
  // Full reversal step left.
  ctrl.pointerMove({ id: 1, x: 162 + step - 2, y: 204, time: 500 });
  ctrl.pointerUp({ id: 1, x: 162 + step - 2, y: 204, time: 540 });

  assert.equal(moves.length, 0, 'app-switch swipe must never move cursor');
  assert.equal(clicks.length, 0);
  assert.equal(states.at(-1).appSwitching, false);
  assert.deepEqual(events, [
    ['start'],
    ['step', 1, 1],
    ['step', 1, 2],
    ['step', -1, 1],
    ['end', { cancelled: false, steps: 1 }],
  ]);

  // Right-edge hold does NOT enter app-switch mode.
  events.length = 0;
  ctrl.pointerDown({ id: 2, x: 348, y: 200, time: 1000, bounds: BOUNDS });
  assert.equal(sched.pendingCount(), 0, 'right-edge touch must not arm app-switch timer');
  ctrl.pointerUp({ id: 2, x: 348, y: 200, time: 1040 });
  sched.flushAll();
  assert.deepEqual(events, []);

  // Cancelling or forceReleaseDrag during app-switch cleanly reports cancelled:true.
  ctrl.pointerDown({ id: 3, x: 160, y: 200, time: 1500, bounds: BOUNDS });
  sched.flushAll();
  assert.equal(states.at(-1).appSwitching, true);
  ctrl.forceReleaseDrag();
  assert.equal(states.at(-1).appSwitching, false);
  assert.deepEqual(events, [
    ['start'],
    ['end', { cancelled: true, steps: 0 }],
  ]);
});

test('screen-adaptive physics covers 1920px, 2560px, and 4K displays in one fast 180px swipe without exceeding frame cap', () => {
  assert.deepEqual(normalizeHostScreen(null), DEFAULT_HOST_SCREEN);
  assert.deepEqual(normalizeHostScreen({ width: 3840, height: 2160 }), { width: 3840, height: 2160 });
  assert.deepEqual(normalizeHostScreen({ width: 99999, height: 99999 }), { width: 15360, height: 8640 });

  for (const screen of [
    { width: 1920, height: 1080, padBounds: { left: 0, top: 0, width: 343, height: 460 } },
    { width: 2560, height: 1440, padBounds: { left: 0, top: 0, width: 343, height: 460 } },
    { width: 2560, height: 1440, padBounds: { left: 0, top: 0, width: 360, height: 420 } },
    { width: 3840, height: 2160, padBounds: { left: 0, top: 0, width: 230, height: 360 } },
  ]) {
    const sched = createFakeScheduler();
    let clock = 0;
    const moves = [];
    const ctrl = createTrackpadController({
      onMove: (dx, dy) => moves.push({ dx, dy }),
      scheduleTimer: sched.scheduleTimer,
      clearTimer: sched.clearTimer,
      now: () => clock,
    });
    ctrl.setHostScreen({ width: screen.width, height: screen.height });
    assert.deepEqual(ctrl.getHostScreen(), { width: screen.width, height: screen.height });

    // Fast 180px horizontal flick over 10 frames (18px / 16ms = 1125 px/s).
    let x = 20;
    ctrl.pointerDown({ id: 1, x, y: 180, time: clock, bounds: screen.padBounds });
    for (let i = 0; i < 10; i++) {
      x += 18;
      clock += 16;
      ctrl.pointerMove({ id: 1, x, y: 180, time: clock });
    }
    clock += 12;
    ctrl.pointerUp({ id: 1, x, y: 180, time: clock });
    assert.equal(ctrl.isCoasting(), true);

    // Let ballistic coasting run to completion.
    let guard = 0;
    while (sched.pendingCount() > 0 && guard < 60) {
      clock += 16;
      sched.flushAll();
      guard += 1;
    }

    const totalX = moves.reduce((sum, m) => sum + m.dx, 0);
    assert.ok(totalX >= screen.width * 0.95, `screen=${screen.width}px expected near full coverage, got ${totalX}`);
    assert.ok(moves.every(m => Math.hypot(m.dx, m.dy) <= MAX_EVENT_DELTA_PX), 'no event may exceed single-frame safety cap');
  }
});

test('portrait pad boosts horizontal sweeps without distorting fine aim or vertical gain', () => {
  for (const [hostScreenWidth, hostScreenHeight] of [[1920, 1080], [2560, 1440]]) {
    for (const padWidth of [315, 800]) {
      const options = { padWidth, padHeight: 460, hostScreenWidth, hostScreenHeight };
      const slow = computePointerDelta(1, 1, 48, 1, 0, options);
      assert.ok(slow.dx / slow.dy >= 1 && slow.dx / slow.dy < 1.25);
      const vertical = computePointerDelta(0, 8, 16, 1, 0, options);
      assert.ok(Math.abs(vertical.dy - 8 * computePointerAcceleration(500, options)) < 0.01);
      const horizontal = computePointerDelta(8, 0, 16, 1, 0, options);
      if (padWidth === 315) assert.ok(horizontal.dx > 2 * vertical.dy);
      else assert.ok(Math.abs(horizontal.dx / vertical.dy - 1) < 0.03);

      const scheduler = createFakeScheduler();
      const ctrl = createTrackpadController({ ...scheduler, hostScreen: { width: hostScreenWidth, height: hostScreenHeight } });
      ctrl.setPadSize({ width: padWidth, height: 460 });
      ctrl.pointerDown({ id: 1, x: 100, y: 180, time: 100 });
      for (let step = 1; step <= 4; step += 1) {
        ctrl.pointerMove({ id: 1, x: 100 + step * 9, y: 180, time: 100 + step * 16 });
      }
      ctrl.pointerUp({ id: 1, x: 136, y: 180, time: 168 });
      assert.equal(ctrl.isCoasting(), padWidth === 315);
    }
  }
});

test('sub-pixel residual accumulator preserves slow micro-movements without losing displacement', () => {
  const acc = createSubPixelAccumulator();
  let total = 0;
  for (let i = 0; i < 10; i++) {
    const out = acc.consume(0.35, -0.25);
    total += out.dx;
  }
  assert.equal(total, 3);
  assert.ok(Math.abs(acc.getResidual().x - 0.5) < 1e-6);
  acc.reset();
  assert.deepEqual(acc.getResidual(), { x: 0, y: 0 });

  // Slow deliberate glide inside trackpad controller (0.8px per 20ms = 40 px/s, gain ~0.62 -> ~0.5px/frame).
  const sched = createFakeScheduler();
  const moves = [];
  const ctrl = createTrackpadController({
    onMove: (dx, dy) => moves.push({ dx, dy }),
    scheduleTimer: sched.scheduleTimer,
    clearTimer: sched.clearTimer,
  });
  let x = 100;
  let t = 0;
  ctrl.pointerDown({ id: 1, x, y: 180, time: t, bounds: BOUNDS });
  // Break out of tap threshold slowly.
  x += 7;
  t += 160;
  ctrl.pointerMove({ id: 1, x, y: 180, time: t });
  const beforeSlow = moves.reduce((s, m) => s + m.dx, 0);
  // 20 micro-frames of 0.7px each (total 14px raw at 35 px/s).
  for (let i = 0; i < 20; i++) {
    x += 0.7;
    t += 20;
    ctrl.pointerMove({ id: 1, x, y: 180, time: t });
  }
  ctrl.pointerUp({ id: 1, x, y: 180, time: t + 20 });
  const slowTravel = moves.reduce((s, m) => s + m.dx, 0) - beforeSlow;
  const step = computePointerDelta(0.7, 0, 20, 1, 0, { padWidth: 332, padHeight: 420 });
  assert.ok(Math.abs(slowTravel - step.dx * 20) < 1 && slowTravel < 14);
  assert.equal(ctrl.isCoasting(), false, 'slow glide must not trigger coasting');
});

test('ballistic coasting activates on fast move flicks, stops on Touch-to-Stop, and never affects dragging/tap/app-switch', () => {
  const sched = createFakeScheduler();
  let clock = 1000;
  const moves = [];
  const states = [];
  const ctrl = createTrackpadController({
    onMove: (dx, dy) => moves.push({ dx, dy }),
    onStateChange: s => states.push(s),
    scheduleTimer: sched.scheduleTimer,
    clearTimer: sched.clearTimer,
    now: () => clock,
  });

  // 1. Fast flick (>= MOVE_COAST_MIN_SPEED_PX_S) starts coasting and decays smoothly to stop.
  assert.ok(MOVE_COAST_MIN_SPEED_PX_S >= 500);
  ctrl.pointerDown({ id: 1, x: 60, y: 200, time: clock, bounds: BOUNDS });
  ctrl.pointerMove({ id: 1, x: 80, y: 200, time: (clock += 16) });
  ctrl.pointerMove({ id: 1, x: 100, y: 200, time: (clock += 16) });
  ctrl.pointerMove({ id: 1, x: 120, y: 200, time: (clock += 16) });
  const movesBeforeLift = moves.length;
  ctrl.pointerUp({ id: 1, x: 120, y: 200, time: (clock += 10) });

  assert.equal(ctrl.isCoasting(), true);
  assert.equal(states.at(-1).coasting, true);
  assert.equal(states.at(-1).coastingKind, 'move');

  let ticks = 0;
  while (ctrl.isCoasting() && ticks < 40) {
    clock += 16;
    sched.flushAll();
    ticks += 1;
  }
  assert.equal(ctrl.isCoasting(), false);
  assert.equal(states.at(-1).coasting, false);
  assert.ok(ticks >= 6 && ticks <= 24, `expected ~180-280ms coasting ticks, got ${ticks}`);
  const coastMoves = moves.slice(movesBeforeLift);
  assert.ok(coastMoves.length >= 4, 'coasting should emit multiple decaying move frames');
  assert.ok(coastMoves[0].dx > coastMoves.at(-1).dx, 'coasting deltas must decay over time');

  // 2. Touch-to-Stop immediately brakes active coasting on fresh pointerDown.
  moves.length = 0;
  ctrl.pointerDown({ id: 2, x: 60, y: 200, time: (clock += 100), bounds: BOUNDS });
  ctrl.pointerMove({ id: 2, x: 95, y: 200, time: (clock += 16) });
  ctrl.pointerMove({ id: 2, x: 130, y: 200, time: (clock += 16) });
  ctrl.pointerUp({ id: 2, x: 130, y: 200, time: (clock += 8) });
  assert.equal(ctrl.isCoasting(), true);
  const countAtLift = moves.length;
  // Brake with new touch!
  ctrl.pointerDown({ id: 3, x: 130, y: 200, time: (clock += 12), bounds: BOUNDS });
  assert.equal(ctrl.isCoasting(), false, 'pointerDown must immediately brake coasting');
  // Flush any timers (app-switch hold timer might be armed, but no coasting move should occur).
  ctrl.pointerUp({ id: 3, x: 130, y: 200, time: (clock += 30) });
  assert.equal(moves.length, countAtLift, 'Touch-to-Stop must prevent any further coasting moves');
  ctrl.reset();

  // 3. Swipe then pause > 55ms before lifting must NOT coast.
  ctrl.pointerDown({ id: 4, x: 60, y: 200, time: (clock += 200), bounds: BOUNDS });
  ctrl.pointerMove({ id: 4, x: 100, y: 200, time: (clock += 16) });
  ctrl.pointerMove({ id: 4, x: 140, y: 200, time: (clock += 16) });
  ctrl.pointerUp({ id: 4, x: 140, y: 200, time: (clock += 90) });
  assert.equal(ctrl.isCoasting(), false, 'pausing before finger lift must not coast');

  // 4. Fast tap-and-drag release must NEVER coast.
  ctrl.pointerDown({ id: 5, x: 100, y: 200, time: (clock += 100), bounds: BOUNDS });
  ctrl.pointerUp({ id: 5, x: 100, y: 200, time: (clock += 40) });
  ctrl.pointerDown({ id: 6, x: 100, y: 200, time: (clock += 60), bounds: BOUNDS });
  ctrl.pointerMove({ id: 6, x: 140, y: 200, time: (clock += 16) });
  ctrl.pointerMove({ id: 6, x: 185, y: 200, time: (clock += 16) });
  assert.equal(ctrl.isDragging(), true);
  ctrl.pointerUp({ id: 6, x: 185, y: 200, time: (clock += 8) });
  assert.equal(ctrl.isCoasting(), false, 'dragging release must never coast');
});

test('two-finger and right-edge scroll support decaying momentum with Touch-to-Stop', () => {
  const sched = createFakeScheduler();
  let clock = 0;
  const scrolls = [];
  const states = [];
  const ctrl = createTrackpadController({
    naturalScroll: true,
    onScroll: (dx, dy) => scrolls.push({ dx, dy }),
    onStateChange: s => states.push(s),
    scheduleTimer: sched.scheduleTimer,
    clearTimer: sched.clearTimer,
    now: () => clock,
  });

  // 1. Two-finger fast vertical scroll with staggered finger lift continues coasting.
  ctrl.pointerDown({ id: 1, x: 100, y: 200, time: clock, bounds: BOUNDS });
  ctrl.pointerDown({ id: 2, x: 160, y: 200, time: (clock += 10), bounds: BOUNDS });
  ctrl.pointerMove({ id: 1, x: 100, y: 220, time: (clock += 16) });
  ctrl.pointerMove({ id: 2, x: 160, y: 220, time: clock });
  ctrl.pointerMove({ id: 1, x: 100, y: 244, time: (clock += 16) });
  ctrl.pointerMove({ id: 2, x: 160, y: 244, time: clock });
  const beforeLift = scrolls.length;
  // Staggered lift: finger 1 lifts first (cooldown), finger 2 lifts 16ms later.
  ctrl.pointerUp({ id: 1, x: 100, y: 244, time: (clock += 10) });
  assert.equal(ctrl.isCoasting(), true);
  assert.equal(states.at(-1).coastingKind, 'scroll');
  ctrl.pointerUp({ id: 2, x: 160, y: 244, time: (clock += 16) });
  assert.equal(ctrl.isCoasting(), true, 'second finger lift in cooldown must not kill scroll momentum');

  let ticks = 0;
  while (ctrl.isCoasting() && ticks < 40) {
    clock += 16;
    sched.flushAll();
    ticks += 1;
  }
  assert.ok(scrolls.length > beforeLift + 3, 'two-finger scroll should coast smoothly');
  assert.ok(scrolls.slice(beforeLift).every(s => s.dy > 0), 'natural scroll coasting preserves direction');

  // 2. Right-edge scroll coasting stops immediately on Touch-to-Stop.
  scrolls.length = 0;
  ctrl.pointerDown({ id: 3, x: 348, y: 280, time: (clock += 100), bounds: BOUNDS });
  ctrl.pointerMove({ id: 3, x: 348, y: 250, time: (clock += 16) });
  ctrl.pointerMove({ id: 3, x: 348, y: 220, time: (clock += 16) });
  ctrl.pointerUp({ id: 3, x: 348, y: 220, time: (clock += 10) });
  assert.equal(ctrl.isCoasting(), true);
  ctrl.pointerDown({ id: 4, x: 150, y: 200, time: (clock += 16), bounds: BOUNDS });
  assert.equal(ctrl.isCoasting(), false, 'Touch-to-Stop must brake edge-scroll coasting');
  ctrl.reset();
});

test('input frame coalescer caps extreme coalesced deltas below host 400px ceiling', () => {
  const sent = [];
  const channel = { readyState: 'open', bufferedAmount: 0, send: data => sent.push(JSON.parse(data)) };
  let rafCb = null;
  const coalescer = createInputFrameCoalescer({
    getChannel: () => channel,
    requestFrame: fn => { rafCb = fn; return 1; },
    cancelFrame: () => { rafCb = null; },
  });

  coalescer.queueMove(300, 300);
  coalescer.queueMove(300, 300);
  rafCb();
  assert.equal(sent.length, 1);
  assert.ok(Math.hypot(sent[0].dx, sent[0].dy) <= MAX_COALESCED_DELTA_PX + 0.05);
  assert.ok(Math.abs(sent[0].dx - sent[0].dy) < 0.1, 'clamping preserves vector angle');
});

test('app-switch gesture uses 360ms hold / 46px step / 56px slide-up cancel and cancels on multi-finger or pointerCancel', () => {
  assert.equal(DEFAULT_APP_SWITCH_HOLD_MS, 360);
  assert.equal(DEFAULT_APP_SWITCH_STEP_PX, 46);
  assert.equal(DEFAULT_APP_SWITCH_CANCEL_SLIDE_PX, 56);

  const sched = createFakeScheduler();
  const events = [];
  const states = [];
  const ctrl = createTrackpadController({
    onAppSwitchStart: () => events.push(['start']),
    onAppSwitchStep: (delta, total) => events.push(['step', delta, total]),
    onAppSwitchCancelArmedChange: armed => events.push(['armed', armed]),
    onAppSwitchEnd: info => events.push(['end', info]),
    onStateChange: s => states.push(s),
    scheduleTimer: sched.scheduleTimer,
    clearTimer: sched.clearTimer,
  });

  // 1. Slide up >= 56px arms cancel, blocks steps while armed, release ends with cancelled: true
  ctrl.pointerDown({ id: 1, x: 160, y: 200, time: 0, bounds: BOUNDS });
  sched.flushAll();
  ctrl.pointerMove({ id: 1, x: 160 + 46, y: 200, time: 400 });
  ctrl.pointerMove({ id: 1, x: 160 + 46, y: 200 - 56, time: 440 });
  assert.equal(states.at(-1).appSwitchCancelArmed, true);
  // Horizontal move while cancel-armed does not emit steps
  ctrl.pointerMove({ id: 1, x: 160 + 160, y: 200 - 60, time: 470 });
  ctrl.pointerUp({ id: 1, x: 160 + 160, y: 200 - 60, time: 500 });
  assert.deepEqual(events, [
    ['start'],
    ['step', 1, 1],
    ['armed', true],
    ['end', { cancelled: true, steps: 1 }],
  ]);

  // 2. Slide up >= 56px then slide back down < 56px disarms cancel and commits cleanly
  events.length = 0;
  ctrl.pointerDown({ id: 2, x: 160, y: 200, time: 1000, bounds: BOUNDS });
  sched.flushAll();
  ctrl.pointerMove({ id: 2, x: 160, y: 140, time: 1400 }); // dy = 60 -> armed
  ctrl.pointerMove({ id: 2, x: 160, y: 180, time: 1450 }); // dy = 20 -> disarmed
  assert.equal(states.at(-1).appSwitchCancelArmed, false);
  ctrl.pointerUp({ id: 2, x: 160, y: 180, time: 1500 });
  assert.deepEqual(events, [
    ['start'],
    ['armed', true],
    ['armed', false],
    ['end', { cancelled: false, steps: 0 }],
  ]);

  // 3. Multi-finger intervention immediately cancels app-switch
  events.length = 0;
  ctrl.pointerDown({ id: 3, x: 160, y: 200, time: 2000, bounds: BOUNDS });
  sched.flushAll();
  ctrl.pointerDown({ id: 4, x: 200, y: 200, time: 2400, bounds: BOUNDS });
  assert.deepEqual(events, [
    ['start'],
    ['end', { cancelled: true, steps: 0 }],
  ]);
  ctrl.reset();

  // 4. pointerCancel (e.g. lostpointercapture) immediately cancels app-switch
  events.length = 0;
  ctrl.pointerDown({ id: 5, x: 160, y: 200, time: 3000, bounds: BOUNDS });
  sched.flushAll();
  ctrl.pointerCancel({ id: 5, x: 160, y: 200, time: 3400 });
  assert.deepEqual(events, [
    ['start'],
    ['end', { cancelled: true, steps: 0 }],
  ]);
});

test('double-tap drag succeeds after low-speed coasting decay, within 350ms/36px tolerance, and in edge D-pad cooldown', () => {
  assert.equal(DEFAULT_DOUBLE_TAP_WINDOW_MS, 350);

  let fakeNow = 0;
  const sched = createFakeScheduler();
  const frames = [];
  const events = [];
  const ctrl = createTrackpadController({
    edgeArrowsEnabled: true,
    onMove: (dx, dy) => events.push(['m', dx, dy]),
    onMouseDown: btn => events.push(['down', btn]),
    onMouseUp: btn => events.push(['up', btn]),
    onClick: (btn, count) => events.push(['click', btn, count]),
    onArrowKey: dir => events.push(['arrow', dir]),
    scheduleTimer: sched.scheduleTimer,
    clearTimer: sched.clearTimer,
    requestFrame: fn => { frames.push(fn); return frames.length; },
    cancelFrame: () => {},
    now: () => fakeNow,
  });

  // 1. Flick (>= 28px travel) then let coasting decay below 120px/s (< 2px/frame) while STILL coasting, then immediately double-tap & drag.
  fakeNow = 100;
  ctrl.pointerDown({ id: 1, x: 140, y: 200, time: 100, bounds: BOUNDS });
  fakeNow = 116;
  ctrl.pointerMove({ id: 1, x: 152, y: 200, time: 116 });
  fakeNow = 132;
  ctrl.pointerMove({ id: 1, x: 164, y: 200, time: 132 });
  fakeNow = 148;
  ctrl.pointerMove({ id: 1, x: 176, y: 200, time: 148 });
  fakeNow = 156;
  ctrl.pointerUp({ id: 1, x: 176, y: 200, time: 156 });
  assert.equal(ctrl.isCoasting(), true);
  // Step frames until per-frame coast displacement drops below 2px (<120px/s) while still coasting.
  while (ctrl.isCoasting() && frames.length > 0) {
    const beforeLen = events.length;
    fakeNow += 16;
    const fn = frames.shift();
    fn();
    const last = events.length > beforeLen ? events.at(-1) : null;
    if (last && last[0] === 'm' && Math.hypot(last[1], last[2]) <= 2) {
      break;
    }
  }
  assert.equal(ctrl.isCoasting(), true, 'expected residual low-speed coasting still active');
  events.length = 0;

  // Double-tap with 320ms gap and 32px thumb drift (within 350ms / 36px tolerance) inside top edge zone during cooldown.
  fakeNow += 20;
  ctrl.pointerDown({ id: 2, x: 166, y: 30, time: fakeNow, bounds: BOUNDS });
  fakeNow += 40;
  ctrl.pointerUp({ id: 2, x: 166, y: 30, time: fakeNow });

  fakeNow += 320;
  ctrl.pointerDown({ id: 3, x: 198, y: 30, time: fakeNow, bounds: BOUNDS });
  fakeNow += 50;
  ctrl.pointerMove({ id: 3, x: 198, y: 70, time: fakeNow });
  fakeNow += 50;
  ctrl.pointerUp({ id: 3, x: 198, y: 70, time: fakeNow });

  assert.equal(events[0][0], 'down');
  assert.equal(events[0][1], 'left');
  assert.ok(events.some(e => e[0] === 'm'), 'expected move events during drag');
  assert.deepEqual(events.at(-1), ['up', 'left']);
  assert.equal(events.some(e => e[0] === 'arrow'), false);
});

test('120Hz micro-brush and short flicks (< 28px) stay calm and never fly off or coast', () => {
  const sched = createFakeScheduler();
  let clock = 0;
  const moves = [];
  const ctrl = createTrackpadController({
    onMove: (dx, dy) => moves.push({ dx, dy }),
    scheduleTimer: sched.scheduleTimer,
    clearTimer: sched.clearTimer,
    now: () => clock,
  });

  // 1. 120Hz 6px/5ms brush: smoothed speed keeps move small and does not coast.
  ctrl.pointerDown({ id: 1, x: 160, y: 200, time: (clock = 100), bounds: BOUNDS });
  ctrl.pointerMove({ id: 1, x: 166, y: 200, time: (clock = 105) });
  ctrl.pointerUp({ id: 1, x: 166, y: 200, time: (clock = 110) });
  assert.equal(ctrl.isCoasting(), false, '6px micro-brush must not coast');
  const totalDx = moves.reduce((sum, m) => sum + m.dx, 0);
  assert.ok(totalDx < 20, `expected calm micro-brush delta, got ${totalDx}`);

  // 2. Multi-frame short 18px (< 28px) quick flick must not coast.
  moves.length = 0;
  ctrl.pointerDown({ id: 2, x: 100, y: 200, time: (clock = 500), bounds: BOUNDS });
  ctrl.pointerMove({ id: 2, x: 106, y: 200, time: (clock = 508) });
  ctrl.pointerMove({ id: 2, x: 112, y: 200, time: (clock = 516) });
  ctrl.pointerMove({ id: 2, x: 118, y: 200, time: (clock = 524) });
  ctrl.pointerUp({ id: 2, x: 118, y: 200, time: (clock = 530) });
  assert.equal(ctrl.isCoasting(), false, '18px short flick must not coast');
});

test('three-finger drag emits mouse-down/move/mouse-up without right-click or coasting and respects threeFingerDrag toggle', () => {
  const sched = createFakeScheduler();
  const events = [];
  const states = [];
  const ctrl = createTrackpadController({
    onClick: (btn, count) => events.push(['click', btn, count]),
    onScroll: (dx, dy) => events.push(['scroll', dx, dy]),
    onMouseDown: btn => events.push(['down', btn]),
    onMove: (dx, dy) => events.push(['move', dx, dy]),
    onMouseUp: btn => events.push(['up', btn]),
    onStateChange: s => states.push(s),
    scheduleTimer: sched.scheduleTimer,
    clearTimer: sched.clearTimer,
  });

  // 1. 3 fingers land sequentially -> silently cancels two-finger tap (no right-click!) and drags once centroid moves >= 3px.
  ctrl.pointerDown({ id: 1, x: 100, y: 200, time: 0, bounds: BOUNDS });
  ctrl.pointerDown({ id: 2, x: 140, y: 200, time: 10, bounds: BOUNDS });
  ctrl.pointerDown({ id: 3, x: 180, y: 200, time: 20, bounds: BOUNDS });
  assert.equal(states.at(-1).mode, 'three-finger-drag');
  assert.equal(ctrl.isDragging(), false, 'must wait for >= 3px centroid movement before mouse-down');

  // Move all 3 fingers right by 10px -> triggers mouse-down + move.
  ctrl.pointerMove({ id: 1, x: 110, y: 200, time: 36 });
  ctrl.pointerMove({ id: 2, x: 150, y: 200, time: 36 });
  ctrl.pointerMove({ id: 3, x: 190, y: 200, time: 36 });
  assert.equal(ctrl.isDragging(), true);
  assert.equal(states.at(-1).threeFingerDragging, true);

  // Continue dragging fast -> lifting 1 finger immediately emits mouse-up and NEVER coasts.
  ctrl.pointerMove({ id: 1, x: 140, y: 210, time: 52 });
  ctrl.pointerMove({ id: 2, x: 180, y: 210, time: 52 });
  ctrl.pointerMove({ id: 3, x: 220, y: 210, time: 52 });
  ctrl.pointerUp({ id: 3, x: 220, y: 210, time: 60 });
  assert.equal(ctrl.isDragging(), false);
  assert.equal(ctrl.isCoasting(), false, 'three-finger drag release must never coast');
  // Lifting remaining fingers does not emit right-click or stray moves.
  ctrl.pointerUp({ id: 2, x: 180, y: 210, time: 72 });
  ctrl.pointerUp({ id: 1, x: 140, y: 210, time: 84 });
  sched.flushAll();

  assert.equal(events[0][0], 'down');
  assert.equal(events[0][1], 'left');
  assert.ok(events.some(e => e[0] === 'move'), 'expected move events during three-finger drag');
  assert.deepEqual(events.at(-1), ['up', 'left']);
  assert.equal(events.some(e => e[0] === 'click'), false, 'must never emit right or left click');

  // 2. Brief cooldown right after three-finger drag suppresses accidental bounce touch (< 120ms).
  events.length = 0;
  ctrl.pointerDown({ id: 4, x: 140, y: 210, time: 100, bounds: BOUNDS });
  ctrl.pointerUp({ id: 4, x: 140, y: 210, time: 120 });
  sched.flushAll();
  assert.deepEqual(events, [], 'bounce tap within 120ms cooldown should be ignored');

  // 3. Disabling threeFingerDrag mid-drag immediately sends mouse-up and blocks future 3-finger drags.
  events.length = 0;
  ctrl.pointerDown({ id: 5, x: 100, y: 200, time: 400, bounds: BOUNDS });
  ctrl.pointerDown({ id: 6, x: 140, y: 200, time: 405, bounds: BOUNDS });
  ctrl.pointerDown({ id: 7, x: 180, y: 200, time: 410, bounds: BOUNDS });
  ctrl.pointerMove({ id: 5, x: 115, y: 200, time: 426 });
  assert.equal(ctrl.isDragging(), true);
  ctrl.setDragOptions({ threeFingerDrag: false });
  assert.equal(ctrl.isDragging(), false);
  assert.deepEqual(events.at(-1), ['up', 'left']);
  ctrl.pointerUp({ id: 5, x: 115, y: 200, time: 440 });
  ctrl.pointerUp({ id: 6, x: 140, y: 200, time: 445 });
  ctrl.pointerUp({ id: 7, x: 180, y: 200, time: 450 });

  events.length = 0;
  ctrl.pointerDown({ id: 8, x: 100, y: 200, time: 800, bounds: BOUNDS });
  ctrl.pointerDown({ id: 9, x: 140, y: 200, time: 805, bounds: BOUNDS });
  ctrl.pointerDown({ id: 10, x: 180, y: 200, time: 810, bounds: BOUNDS });
  ctrl.pointerMove({ id: 8, x: 130, y: 200, time: 826 });
  ctrl.pointerUp({ id: 8, x: 130, y: 200, time: 840 });
  ctrl.pointerUp({ id: 9, x: 140, y: 200, time: 845 });
  ctrl.pointerUp({ id: 10, x: 180, y: 200, time: 850 });
  assert.deepEqual(events, [], 'disabled threeFingerDrag must not trigger drag or clicks');
});

test('doubleTapDrag=false disables double-tap drag while preserving normal left double-click', () => {
  const sched = createFakeScheduler();
  const events = [];
  const ctrl = createTrackpadController({
    doubleTapDragEnabled: false,
    onClick: (btn, count) => events.push(['click', btn, count]),
    onMouseDown: btn => events.push(['down', btn]),
    onMove: (dx, dy) => events.push(['move', dx, dy]),
    onMouseUp: btn => events.push(['up', btn]),
    scheduleTimer: sched.scheduleTimer,
    clearTimer: sched.clearTimer,
  });

  // 1. Double-tap and hold does NOT start drag.
  ctrl.pointerDown({ id: 1, x: 150, y: 150, time: 0, bounds: BOUNDS });
  ctrl.pointerUp({ id: 1, x: 150, y: 150, time: 40 });
  ctrl.pointerDown({ id: 2, x: 151, y: 150, time: 110, bounds: BOUNDS });
  sched.flushAll();
  assert.equal(ctrl.isDragging(), false);
  // Moving on second tap moves cursor normally without mouse-down/up.
  ctrl.pointerMove({ id: 2, x: 180, y: 165, time: 240 });
  ctrl.pointerUp({ id: 2, x: 180, y: 165, time: 300 });
  assert.equal(events.some(e => e[0] === 'down' || e[0] === 'up'), false);
  assert.ok(events.some(e => e[0] === 'move'));

  // 2. Quick double-tap STILL emits left double-click count: 2.
  events.length = 0;
  ctrl.pointerDown({ id: 3, x: 150, y: 150, time: 500, bounds: BOUNDS });
  ctrl.pointerUp({ id: 3, x: 150, y: 150, time: 540 });
  ctrl.pointerDown({ id: 4, x: 151, y: 150, time: 620, bounds: BOUNDS });
  ctrl.pointerUp({ id: 4, x: 151, y: 150, time: 660 });
  sched.flushAll();
  assert.deepEqual(events, [['click', 'left', 2]]);
});
