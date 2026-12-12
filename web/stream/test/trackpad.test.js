import assert from 'node:assert/strict';
import test from 'node:test';
import {
  DEFAULT_DOUBLE_TAP_WINDOW_MS,
  DEFAULT_DRAG_HOLD_MS,
  DEFAULT_INPUT_MAX_BUFFERED_BYTES,
  DEFAULT_TRACKPAD_SENSITIVITY,
  MAX_TRACKPAD_SENSITIVITY,
  MIN_TRACKPAD_SENSITIVITY,
  clampSensitivity,
  computePointerAcceleration,
  computePointerDelta,
  createInputFrameCoalescer,
  createTrackpadController,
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

  // Slow movement has sub-1.0 / near-1.0 precision gain; fast movement scales up smoothly.
  const slowAccel = computePointerAcceleration(30);
  const midAccel = computePointerAcceleration(300);
  const fastAccel = computePointerAcceleration(1200);
  assert.ok(slowAccel >= 0.7 && slowAccel < 1.0, `slowAccel=${slowAccel}`);
  assert.ok(midAccel > slowAccel && midAccel > 1.2, `midAccel=${midAccel}`);
  assert.ok(fastAccel > midAccel && fastAccel <= 3.5, `fastAccel=${fastAccel}`);

  const slowDelta = computePointerDelta(2, 0, 32, 1.0);
  const fastDelta = computePointerDelta(20, 0, 16, 1.0);
  assert.equal(slowDelta.suppressed, false);
  assert.equal(fastDelta.suppressed, false);
  assert.ok(fastDelta.dx / 20 > slowDelta.dx / 2, 'fast swipe should have higher gain than slow move');

  const doubled = computePointerDelta(4, -2, 16, 2.0);
  const normal = computePointerDelta(4, -2, 16, 1.0);
  assert.ok(Math.abs(doubled.dx - normal.dx * 2) <= 0.02);
  assert.ok(Math.abs(doubled.dy - normal.dy * 2) <= 0.02);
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

test('second finger brief tap after single-finger move or edge slide does not trigger right click', () => {
  const clicks = [];
  const moves = [];
  const volumes = [];
  const ctrl = createTrackpadController({
    onClick: (button, count) => clicks.push({ button, count }),
    onMove: (dx, dy) => moves.push({ dx, dy }),
    onVolumeStep: (action, meta) => volumes.push({ action, label: meta.label }),
  });

  // 1. Single finger slides past tap threshold (entering 'move'), then second finger taps and lifts.
  ctrl.pointerDown({ id: 1, x: 100, y: 200, time: 0, bounds: BOUNDS });
  ctrl.pointerMove({ id: 1, x: 130, y: 200, time: 20 });
  assert.equal(moves.length, 1);
  ctrl.pointerDown({ id: 2, x: 180, y: 210, time: 40, bounds: BOUNDS });
  ctrl.pointerUp({ id: 2, x: 180, y: 210, time: 90 });
  ctrl.pointerUp({ id: 1, x: 130, y: 200, time: 110 });
  assert.deepEqual(clicks, [], 'must not emit mouse-click(right) after single-finger slide');

  // 2. Right-edge volume slide followed by stray second finger tap also suppresses right click.
  ctrl.pointerDown({ id: 3, x: 345, y: 240, time: 300, bounds: BOUNDS });
  ctrl.pointerMove({ id: 3, x: 345, y: 210, time: 320 });
  assert.equal(volumes.length, 1);
  ctrl.pointerDown({ id: 4, x: 150, y: 210, time: 340, bounds: BOUNDS });
  ctrl.pointerUp({ id: 4, x: 150, y: 210, time: 380 });
  ctrl.pointerUp({ id: 3, x: 345, y: 210, time: 400 });
  assert.deepEqual(clicks, [], 'must not emit mouse-click(right) after edge-volume slide');

  // 3. Subsequent clean two-finger tap without prior single-finger slide still emits right click.
  ctrl.pointerDown({ id: 5, x: 120, y: 200, time: 600, bounds: BOUNDS });
  ctrl.pointerDown({ id: 6, x: 170, y: 200, time: 615, bounds: BOUNDS });
  ctrl.pointerUp({ id: 5, x: 120, y: 200, time: 680 });
  ctrl.pointerUp({ id: 6, x: 170, y: 200, time: 695 });
  assert.deepEqual(clicks, [{ button: 'right', count: 1 }]);
});

test('right-edge 28px strip triggers media vol-up/vol-down steps without moving pointer', () => {
  const volumes = [];
  const moves = [];
  const ctrl = createTrackpadController({
    onMove: (dx, dy) => moves.push({ dx, dy }),
    onVolumeStep: (action, meta) => volumes.push({ action, label: meta.label }),
  });

  // Touch inside rightmost 28px strip (x = 345 in width 360).
  ctrl.pointerDown({ id: 1, x: 345, y: 250, time: 0, bounds: BOUNDS });
  ctrl.pointerMove({ id: 1, x: 345, y: 200, time: 30 }); // -50px -> 2 steps of vol-up (22px each)
  ctrl.pointerMove({ id: 1, x: 345, y: 230, time: 60 }); // +30px (with -6 leftover = +24) -> 1 step vol-down
  ctrl.pointerUp({ id: 1, x: 345, y: 230, time: 80 });

  assert.equal(moves.length, 0);
  assert.deepEqual(volumes, [
    { action: 'vol-up', label: '音量 +' },
    { action: 'vol-up', label: '音量 +' },
    { action: 'vol-down', label: '音量 -' },
  ]);

  // Swiping horizontally out of the right edge enters normal cursor move instead of volume.
  volumes.length = 0;
  ctrl.pointerDown({ id: 2, x: 350, y: 200, time: 200, bounds: BOUNDS });
  ctrl.pointerMove({ id: 2, x: 320, y: 200, time: 220 });
  ctrl.pointerUp({ id: 2, x: 320, y: 200, time: 240 });
  assert.equal(volumes.length, 0);
  assert.equal(moves.length, 1);
  assert.ok(moves[0].dx < 0);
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
