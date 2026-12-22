export const DEFAULT_TRACKPAD_SENSITIVITY = 1.0;
export const MIN_TRACKPAD_SENSITIVITY = 0.4;
export const MAX_TRACKPAD_SENSITIVITY = 2.5;
export const DEFAULT_EDGE_WIDTH_PX = 28;
export const DEFAULT_TAP_MOVE_THRESHOLD_PX = 6;
export const DEFAULT_TAP_MAX_DURATION_MS = 240;
export const DEFAULT_DOUBLE_TAP_WINDOW_MS = 350;
export const DEFAULT_DOUBLE_TAP_RADIUS_PX = 36;
export const DEFAULT_DRAG_HOLD_MS = 160;
export const BRAKE_MIN_SPEED_PX_S = 120;
export const DEFAULT_TWO_FINGER_TAP_MAX_MS = 280;
export const DEFAULT_APP_SWITCH_HOLD_MS = 360;
export const DEFAULT_APP_SWITCH_STEP_PX = 46;
export const DEFAULT_APP_SWITCH_CANCEL_SLIDE_PX = 56;
export const DEFAULT_MOVE_COOLDOWN_MS = 750;
export const DEFAULT_SCROLL_COOLDOWN_MS = 600;
export const DEFAULT_BRAKE_COOLDOWN_MS = 350;
export const DEFAULT_DPAD_BURST_MS = 1200;
export const DEFAULT_DPAD_BURST_CANCEL_PX = 8;
export const DEFAULT_CARDINAL_BAND_RATIO = 0.18;
export const DEFAULT_CARDINAL_BAND_MAX_PX = 52;
export const DEFAULT_CARDINAL_CORNER_MARGIN = 0.22;
export const DEFAULT_MOVE_DEADZONE_PX = 0.25;
export const DEFAULT_INPUT_MAX_BUFFERED_BYTES = 16 * 1024;
export const DEFAULT_THREE_FINGER_DRAG_THRESHOLD_PX = 3;
export const DEFAULT_THREE_FINGER_COOLDOWN_MS = 120;

export const DEFAULT_HOST_SCREEN = Object.freeze({ width: 1920, height: 1080 });
export const DEFAULT_PAD_SIZE = Object.freeze({ width: 320, height: 320 });
export const SLOW_SPEED_THRESHOLD_PX_S = 65;
export const FAST_SPEED_THRESHOLD_PX_S = 420;
export const MAX_EVENT_DELTA_PX = 360;
export const MAX_COALESCED_DELTA_PX = 380;

export const SPEED_EWMA_TAU_MS = 35;
export const FIRST_FRAME_MIN_DT_MS = 12;
export const VELOCITY_EWMA_TAU_MS = 50;
export const VELOCITY_STALE_MS = 50;
export const MOVE_COAST_MIN_TRAVEL_PX = 28;
export const MOVE_COAST_MIN_SPEED_PX_S = 620;
export const MOVE_COAST_STOP_DELTA_PX = 1.2;
export const MOVE_COAST_TAU_MS = 65;
export const MOVE_COAST_MAX_DURATION_MS = 280;
export const MOVE_COAST_TRANSFER = 0.48;
export const MOVE_COAST_MAX_INITIAL_STEP_PX = 96;

export const SCROLL_COAST_MIN_SPEED_PX_S = 280;
export const SCROLL_COAST_STOP_DELTA_PX = 0.8;
export const SCROLL_COAST_TAU_MS = 105;
export const SCROLL_COAST_MAX_DURATION_MS = 380;
export const SCROLL_COAST_TRANSFER = 0.72;
export const SCROLL_COAST_MAX_INITIAL_STEP_PX = 64;

const NOMINAL_FRAME_MS = 16.6667;

/**
 * Detects whether a touch point lies inside one of the 4 Apple TV-style cardinal
 * directional focus zones (up/down/left/right) within the usable trackpad area
 * (excluding the right-edge scroll strip). Center and corner points return null.
 */
export function detectCardinalDirection(x, y, bounds, edgeWidthPx = DEFAULT_EDGE_WIDTH_PX) {
  if (!bounds || !Number.isFinite(bounds.left) || !Number.isFinite(bounds.top)
    || !Number.isFinite(bounds.width) || !Number.isFinite(bounds.height)) {
    return null;
  }
  const hasEdge = bounds.width >= edgeWidthPx * 2.5;
  const padWidth = hasEdge ? bounds.width - edgeWidthPx : bounds.width;
  const padHeight = bounds.height;
  if (padWidth < 80 || padHeight < 80) return null;

  const lx = x - bounds.left;
  const ly = y - bounds.top;
  const u = lx / padWidth;
  const v = ly / padHeight;
  if (u < 0 || u > 1 || v < 0 || v > 1) return null;

  const bandX = Math.min(padWidth * DEFAULT_CARDINAL_BAND_RATIO, DEFAULT_CARDINAL_BAND_MAX_PX);
  const bandY = Math.min(padHeight * DEFAULT_CARDINAL_BAND_RATIO, DEFAULT_CARDINAL_BAND_MAX_PX);
  const minCorner = DEFAULT_CARDINAL_CORNER_MARGIN;
  const maxCorner = 1 - DEFAULT_CARDINAL_CORNER_MARGIN;

  if (ly <= bandY && u >= minCorner && u <= maxCorner) return 'up';
  if (ly >= padHeight - bandY && u >= minCorner && u <= maxCorner) return 'down';
  if (lx <= bandX && v >= minCorner && v <= maxCorner) return 'left';
  if (lx >= padWidth - bandX && v >= minCorner && v <= maxCorner) return 'right';
  return null;
}

export function clampSensitivity(value) {
  const num = Number(value);
  if (!Number.isFinite(num)) return DEFAULT_TRACKPAD_SENSITIVITY;
  return Math.max(MIN_TRACKPAD_SENSITIVITY, Math.min(MAX_TRACKPAD_SENSITIVITY, Math.round(num * 100) / 100));
}

export function roundDelta(value) {
  if (!Number.isFinite(value)) return 0;
  const rounded = Math.round(value * 100) / 100;
  return Object.is(rounded, -0) ? 0 : rounded;
}

export function normalizeHostScreen(screen) {
  const rawW = Number(screen?.width);
  const rawH = Number(screen?.height);
  return {
    width: Number.isFinite(rawW) && rawW >= 320
      ? Math.min(15360, Math.round(rawW))
      : DEFAULT_HOST_SCREEN.width,
    height: Number.isFinite(rawH) && rawH >= 240
      ? Math.min(8640, Math.round(rawH))
      : DEFAULT_HOST_SCREEN.height,
  };
}

function xBoostForSpeed(speed, {
  padWidth = DEFAULT_PAD_SIZE.width, padHeight = DEFAULT_PAD_SIZE.height,
  hostScreenWidth = DEFAULT_HOST_SCREEN.width, hostScreenHeight = DEFAULT_HOST_SCREEN.height,
}) {
  const mismatch = Math.max(1, Math.min(2.8, (hostScreenWidth / padWidth) / (hostScreenHeight / padHeight)));
  const maxBoost = Math.min(2.35, mismatch ** 0.78);
  const progress = Math.max(0, Math.min(1, (speed - 45) / 315));
  const blend = progress * progress * (3 - 2 * progress);
  return 1 + (maxBoost - 1) * (0.18 + 0.82 * blend);
}

function pointerMotion(vx, vy, {
  padWidth = DEFAULT_PAD_SIZE.width, padHeight = DEFAULT_PAD_SIZE.height,
  hostScreenWidth = DEFAULT_HOST_SCREEN.width, hostScreenHeight = DEFAULT_HOST_SCREEN.height,
}) {
  const narrowness = Math.max(1, Math.min(1.65, padHeight / padWidth));
  const speed = Math.hypot(vx * narrowness, vy);
  return {
    speed,
    xBoost: xBoostForSpeed(speed, { padWidth, padHeight, hostScreenWidth, hostScreenHeight }),
  };
}

function clampVectorMagnitude(dx, dy, maxMagnitude) {
  if (!Number.isFinite(maxMagnitude) || maxMagnitude <= 0) return { dx, dy };
  const mag = Math.hypot(dx, dy);
  if (mag <= maxMagnitude || mag === 0) return { dx, dy };
  const scale = maxMagnitude / mag;
  return { dx: dx * scale, dy: dy * scale };
}

function roundedMove(dx, dy, limit) {
  const bounded = clampVectorMagnitude(dx, dy, limit);
  const rounded = { dx: roundDelta(bounded.dx), dy: roundDelta(bounded.dy) };
  if (Math.hypot(rounded.dx, rounded.dy) <= limit) return rounded;
  return { dx: Math.trunc(bounded.dx * 100) / 100, dy: Math.trunc(bounded.dy * 100) / 100 };
}

/**
 * Preserves fractional sub-pixel movement remainders across frames so slow,
 * high-precision slides never lose displacement to integer rounding.
 */
export function createSubPixelAccumulator() {
  let remX = 0;
  let remY = 0;

  return {
    consume(dx, dy, limit = Infinity) {
      if (!Number.isFinite(dx) || !Number.isFinite(dy)) {
        return { dx: 0, dy: 0 };
      }
      const { dx: totalX, dy: totalY } = clampVectorMagnitude(remX + dx, remY + dy, limit);
      const emitX = Math.trunc(totalX);
      const emitY = Math.trunc(totalY);
      remX = totalX - emitX;
      remY = totalY - emitY;
      return {
        dx: Object.is(emitX, -0) ? 0 : emitX,
        dy: Object.is(emitY, -0) ? 0 : emitY,
      };
    },

    getResidual() {
      return { x: remX, y: remY };
    },

    reset() {
      remX = 0;
      remY = 0;
    },
  };
}

/**
 * Three-segment macOS IOHID-inspired nonlinear pointer acceleration curve.
 * - Slow (< 65 px/s): 0.45~0.75 precision gain for pixel-accurate targeting.
 * - Mid (65~420 px/s): smooth power ramp with responsive linear tracking feel.
 * - Fast (> 420 px/s): screen-adaptive ballistic scaling by (hostScreenWidth / padWidth)
 *   so a single quick swipe across a compact phone pad covers 2K/4K/cluster displays.
 */
export function computePointerAcceleration(
  speedPxPerSec,
  {
    hostScreenWidth = DEFAULT_HOST_SCREEN.width,
    padWidth = DEFAULT_PAD_SIZE.width,
  } = {},
) {
  if (!Number.isFinite(speedPxPerSec) || speedPxPerSec <= 0) return 0.45;

  if (speedPxPerSec < SLOW_SPEED_THRESHOLD_PX_S) {
    const t = speedPxPerSec / SLOW_SPEED_THRESHOLD_PX_S;
    return 0.45 + 0.30 * Math.pow(t, 1.2);
  }

  const safeHostW = Number.isFinite(hostScreenWidth) && hostScreenWidth >= 320
    ? Math.min(15360, hostScreenWidth)
    : DEFAULT_HOST_SCREEN.width;
  const safePadW = Number.isFinite(padWidth) && padWidth >= 100
    ? Math.min(2000, padWidth)
    : DEFAULT_PAD_SIZE.width;

  const screenRatio = Math.max(3.0, Math.min(28.0, safeHostW / safePadW));
  const screenNorm = Math.max(0.75, Math.min(4.0, screenRatio / 6.0));
  const midScreenFactor = Math.pow(screenNorm, 0.45);
  const midTop = 2.65 * midScreenFactor;

  if (speedPxPerSec <= FAST_SPEED_THRESHOLD_PX_S) {
    const u = (speedPxPerSec - SLOW_SPEED_THRESHOLD_PX_S)
      / (FAST_SPEED_THRESHOLD_PX_S - SLOW_SPEED_THRESHOLD_PX_S);
    return 0.75 + (midTop - 0.75) * Math.pow(u, 1.38);
  }

  const fastMax = Math.max(7.5, Math.min(28.0, screenRatio * 1.95));
  const excess = speedPxPerSec - FAST_SPEED_THRESHOLD_PX_S;
  const ramp = Math.tanh(excess / 760);
  return midTop + (fastMax - midTop) * ramp;
}

/**
 * Applies small-displacement deadzone debounce, adaptive acceleration curve,
 * optional legacy sensitivity multiplier, and single-event safety clamping.
 */
export function computePointerDelta(
  rawDx,
  rawDy,
  dtMs = 16,
  sensitivity = DEFAULT_TRACKPAD_SENSITIVITY,
  deadzonePx = DEFAULT_MOVE_DEADZONE_PX,
  options = {},
) {
  if (!Number.isFinite(rawDx) || !Number.isFinite(rawDy)) {
    return { dx: 0, dy: 0, suppressed: true };
  }
  const dist = Math.hypot(rawDx, rawDy);
  if (dist < deadzonePx) {
    return { dx: 0, dy: 0, suppressed: true };
  }
  const safeDtMs = Number.isFinite(dtMs) && dtMs > 0 ? Math.max(4, Math.min(64, dtMs)) : 16;
  const { speed, xBoost } = pointerMotion(rawDx * 1000 / safeDtMs, rawDy * 1000 / safeDtMs, options);
  const gain = computePointerAcceleration(speed, options) * clampSensitivity(sensitivity);
  const maxDelta = Number.isFinite(options?.maxDeltaPx) && options.maxDeltaPx > 0
    ? options.maxDeltaPx
    : MAX_EVENT_DELTA_PX;
  return {
    ...roundedMove(rawDx * gain * xBoost, rawDy * gain, maxDelta),
    suppressed: false,
  };
}

/**
 * Coalesces high-frequency relative pointer moves and two-finger scroll deltas to ~60Hz rAF frames.
 */
export function createInputFrameCoalescer({
  getChannel,
  maxBufferedBytes = DEFAULT_INPUT_MAX_BUFFERED_BYTES,
  maxFrameDeltaPx = MAX_COALESCED_DELTA_PX,
  requestFrame = globalThis.requestAnimationFrame?.bind(globalThis),
  cancelFrame = globalThis.cancelAnimationFrame?.bind(globalThis),
  fallbackDelayMs = 16,
} = {}) {
  let pendingMoveX = 0;
  let pendingMoveY = 0;
  let hasMove = false;
  let pendingScrollX = 0;
  let pendingScrollY = 0;
  let hasScroll = false;
  let frameHandle = null;
  let frameUsesRaf = false;

  function clearScheduled() {
    if (frameHandle === null) return;
    if (frameUsesRaf && typeof cancelFrame === 'function') {
      cancelFrame(frameHandle);
    } else {
      clearTimeout(frameHandle);
    }
    frameHandle = null;
    frameUsesRaf = false;
  }

  function resetPending() {
    pendingMoveX = 0;
    pendingMoveY = 0;
    hasMove = false;
    pendingScrollX = 0;
    pendingScrollY = 0;
    hasScroll = false;
  }

  function canSend(channel) {
    if (!channel || channel.readyState !== 'open') return false;
    if (typeof channel.bufferedAmount === 'number' && channel.bufferedAmount > maxBufferedBytes) {
      return false;
    }
    return true;
  }

  function flush() {
    frameHandle = null;
    frameUsesRaf = false;
    const { dx: moveX, dy: moveY } = roundedMove(pendingMoveX, pendingMoveY, maxFrameDeltaPx);
    const sendMove = hasMove && (moveX !== 0 || moveY !== 0);
    const scrollX = roundDelta(pendingScrollX);
    const scrollY = roundDelta(pendingScrollY);
    const sendScroll = hasScroll && (scrollX !== 0 || scrollY !== 0);
    resetPending();

    const channel = typeof getChannel === 'function' ? getChannel() : null;
    if (!canSend(channel)) return false;

    let sent = false;
    if (sendMove) {
      channel.send(JSON.stringify({ t: 'm', dx: moveX, dy: moveY }));
      sent = true;
    }
    if (sendScroll && canSend(channel)) {
      channel.send(JSON.stringify({ t: 's', dx: scrollX, dy: scrollY }));
      sent = true;
    }
    return sent;
  }

  function schedule() {
    if (frameHandle !== null) return;
    if (typeof requestFrame === 'function') {
      frameUsesRaf = true;
      frameHandle = requestFrame(() => flush());
    } else {
      frameUsesRaf = false;
      frameHandle = setTimeout(() => flush(), fallbackDelayMs);
    }
  }

  return {
    queueMove(dx, dy) {
      if (!Number.isFinite(dx) || !Number.isFinite(dy)) return;
      if (dx === 0 && dy === 0) return;
      pendingMoveX += dx;
      pendingMoveY += dy;
      hasMove = true;
      schedule();
    },

    queueScroll(dx, dy) {
      if (!Number.isFinite(dx) || !Number.isFinite(dy)) return;
      if (dx === 0 && dy === 0) return;
      pendingScrollX += dx;
      pendingScrollY += dy;
      hasScroll = true;
      schedule();
    },

    flush,

    clear() {
      clearScheduled();
      resetPending();
    },
  };
}

/**
 * Pure gesture state machine with macOS-grade adaptive acceleration, sub-pixel
 * residual accumulation, ballistic coasting (pointer & scroll) with Touch-to-Stop,
 * Apple TV-style cardinal arrow taps, tap/double-tap/tap-and-drag, long-press
 * horizontal app switch, two-finger tap/scroll, and right-edge single-finger scroll.
 */
export function createTrackpadController({
  onMove = () => {},
  onScroll = () => {},
  onClick = () => {},
  onArrowKey = () => {},
  onAppSwitchStart = () => {},
  onAppSwitchStep = () => {},
  onAppSwitchCancelArmedChange = () => {},
  onAppSwitchEnd = () => {},
  onMouseDown = () => {},
  onMouseUp = () => {},
  onStateChange = () => {},
  onActivity = () => {},
  sensitivity = DEFAULT_TRACKPAD_SENSITIVITY,
  naturalScroll = true,
  edgeArrowsEnabled = false,
  cardinalDpadEnabled = edgeArrowsEnabled,
  threeFingerDragEnabled = true,
  doubleTapDragEnabled = true,
  threeFingerDragThresholdPx = DEFAULT_THREE_FINGER_DRAG_THRESHOLD_PX,
  threeFingerCooldownMs = DEFAULT_THREE_FINGER_COOLDOWN_MS,
  moveCooldownMs = DEFAULT_MOVE_COOLDOWN_MS,
  scrollCooldownMs = DEFAULT_SCROLL_COOLDOWN_MS,
  brakeCooldownMs = DEFAULT_BRAKE_COOLDOWN_MS,
  dpadBurstMs = DEFAULT_DPAD_BURST_MS,
  hostScreen = DEFAULT_HOST_SCREEN,
  padSize = DEFAULT_PAD_SIZE,
  edgeWidthPx = DEFAULT_EDGE_WIDTH_PX,
  tapMoveThresholdPx = DEFAULT_TAP_MOVE_THRESHOLD_PX,
  tapMaxDurationMs = DEFAULT_TAP_MAX_DURATION_MS,
  doubleTapWindowMs = DEFAULT_DOUBLE_TAP_WINDOW_MS,
  doubleTapRadiusPx = DEFAULT_DOUBLE_TAP_RADIUS_PX,
  dragHoldMs = DEFAULT_DRAG_HOLD_MS,
  twoFingerTapMaxMs = DEFAULT_TWO_FINGER_TAP_MAX_MS,
  appSwitchHoldMs = DEFAULT_APP_SWITCH_HOLD_MS,
  appSwitchStepPx = DEFAULT_APP_SWITCH_STEP_PX,
  appSwitchCancelSlidePx = DEFAULT_APP_SWITCH_CANCEL_SLIDE_PX,
  moveDeadzonePx = DEFAULT_MOVE_DEADZONE_PX,
  scheduleTimer,
  clearTimer,
  requestFrame,
  cancelFrame,
  now = () => (typeof performance !== 'undefined' && typeof performance.now === 'function'
    ? performance.now()
    : Date.now()),
} = {}) {
  const hasCustomTimer = typeof scheduleTimer === 'function';
  const scheduleFn = hasCustomTimer ? scheduleTimer : (fn, ms) => setTimeout(fn, ms);
  const clearFn = typeof clearTimer === 'function' ? clearTimer : id => clearTimeout(id);
  const rafFn = typeof requestFrame === 'function'
    ? requestFrame
    : (!hasCustomTimer && typeof globalThis.requestAnimationFrame === 'function'
      ? globalThis.requestAnimationFrame.bind(globalThis)
      : null);
  const cancelRafFn = typeof cancelFrame === 'function'
    ? cancelFrame
    : (!hasCustomTimer && typeof globalThis.cancelAnimationFrame === 'function'
      ? globalThis.cancelAnimationFrame.bind(globalThis)
      : null);

  let currentSensitivity = clampSensitivity(sensitivity);
  let currentNaturalScroll = Boolean(naturalScroll);
  let currentCardinalDpadEnabled = Boolean(cardinalDpadEnabled);
  let currentThreeFingerDragEnabled = Boolean(threeFingerDragEnabled);
  let currentDoubleTapDragEnabled = Boolean(doubleTapDragEnabled);
  const resolvedThreeFingerThresholdPx = Number.isFinite(threeFingerDragThresholdPx) && threeFingerDragThresholdPx >= 0
    ? threeFingerDragThresholdPx
    : DEFAULT_THREE_FINGER_DRAG_THRESHOLD_PX;
  const resolvedThreeFingerCooldownMs = Number.isFinite(threeFingerCooldownMs) && threeFingerCooldownMs >= 0
    ? threeFingerCooldownMs
    : DEFAULT_THREE_FINGER_COOLDOWN_MS;
  const resolvedMoveCooldownMs = Number.isFinite(moveCooldownMs) && moveCooldownMs >= 0
    ? moveCooldownMs
    : DEFAULT_MOVE_COOLDOWN_MS;
  const resolvedScrollCooldownMs = Number.isFinite(scrollCooldownMs) && scrollCooldownMs >= 0
    ? scrollCooldownMs
    : DEFAULT_SCROLL_COOLDOWN_MS;
  const resolvedBrakeCooldownMs = Number.isFinite(brakeCooldownMs) && brakeCooldownMs >= 0
    ? brakeCooldownMs
    : DEFAULT_BRAKE_COOLDOWN_MS;
  const resolvedDpadBurstMs = Number.isFinite(dpadBurstMs) && dpadBurstMs >= 0
    ? dpadBurstMs
    : DEFAULT_DPAD_BURST_MS;
  let currentHostScreen = normalizeHostScreen(hostScreen);
  let currentPadSize = {
    width: Number.isFinite(padSize?.width) && padSize.width >= 100 ? padSize.width : DEFAULT_PAD_SIZE.width,
    height: Number.isFinite(padSize?.height) && padSize.height >= 100 ? padSize.height : DEFAULT_PAD_SIZE.height,
  };

  const pointers = new Map();
  const moveSubPixel = createSubPixelAccumulator();
  const scrollSubPixel = createSubPixelAccumulator();

  let mode = 'idle'; // 'idle' | 'tap-candidate' | 'second-tap-candidate' | 'move' | 'dragging' | 'three-finger-drag' | 'edge-scroll' | 'app-switch' | 'two-finger' | 'cooldown'
  let activePointerId = null;
  let startX = 0;
  let startY = 0;
  let lastX = 0;
  let lastY = 0;
  let downTime = 0;
  let lastMoveTime = 0;
  let startedInEdge = false;
  let activeDir = null;
  let dpadCooldownUntil = -Infinity;
  let dpadBurstUntil = -Infinity;
  let brakedCoastTouch = false;
  let dpadCooldownTimer = null;

  let pendingTap = null; // { x, y, time }
  let pendingTapTimer = null;
  let dragHoldTimer = null;
  let appSwitchTimer = null;
  let appSwitchAnchorX = 0;
  let appSwitchAnchorY = 0;
  let appSwitchSteps = 0;
  let appSwitchCancelArmed = false;

  let twoFingerStartTime = 0;
  let twoFingerStartMidX = 0;
  let twoFingerStartMidY = 0;
  let twoFingerLastMidX = 0;
  let twoFingerLastMidY = 0;
  let twoFingerLastMoveTime = 0;
  let twoFingerMoved = false;
  let twoFingerTapEligible = false;
  let rightClickEmitted = false;

  let threeFingerStartMidX = 0;
  let threeFingerStartMidY = 0;
  let threeFingerLastMidX = 0;
  let threeFingerLastMidY = 0;
  let threeFingerLastMoveTime = 0;
  let threeFingerMouseDownSent = false;
  let threeFingerCoolUntil = -Infinity;

  // EWMA velocity vectors (CSS px/s) and smoothed pointer speed for precision & coasting
  let moveVx = 0;
  let moveVy = 0;
  let moveVelTime = 0;
  let moveSmoothSpeed = 0;
  let moveTravelDist = 0;
  let scrollVx = 0;
  let scrollVy = 0;
  let scrollVelTime = 0;

  // Active ballistic coasting state
  let coastKind = null; // null | 'move' | 'scroll'
  let coastHandle = null;
  let coastUsesRaf = false;
  let coastStepX = 0;
  let coastStepY = 0;
  let coastLastTickAt = 0;
  let coastElapsedMs = 0;

  function resetMoveVelocity() {
    moveVx = 0;
    moveVy = 0;
    moveVelTime = 0;
    moveSmoothSpeed = 0;
    moveTravelDist = 0;
  }

  function resetScrollVelocity() {
    scrollVx = 0;
    scrollVy = 0;
    scrollVelTime = 0;
  }

  function updateMoveVelocity(dx, dy, dtMs, time, { firstFrame = false } = {}) {
    const safeDt = Number.isFinite(dtMs) && dtMs > 0 ? Math.max(4, Math.min(64, dtMs)) : 16;
    const velDt = firstFrame ? Math.max(FIRST_FRAME_MIN_DT_MS, safeDt) : safeDt;
    const instVx = dx / (velDt / 1000);
    const instVy = dy / (velDt / 1000);
    if (moveVelTime === 0 || (time - moveVelTime) > VELOCITY_STALE_MS) {
      const alpha = 1 - Math.exp(-safeDt / SPEED_EWMA_TAU_MS);
      moveVx = instVx * alpha;
      moveVy = instVy * alpha;
    } else {
      const alpha = 1 - Math.exp(-safeDt / VELOCITY_EWMA_TAU_MS);
      moveVx += (instVx - moveVx) * alpha;
      moveVy += (instVy - moveVy) * alpha;
    }
    moveVelTime = time;
    moveTravelDist += Math.hypot(dx, dy);
  }

  function updateScrollVelocity(dx, dy, dtMs, time) {
    const safeDt = Number.isFinite(dtMs) && dtMs > 0 ? Math.max(4, Math.min(64, dtMs)) : 16;
    const instVx = dx / (safeDt / 1000);
    const instVy = dy / (safeDt / 1000);
    if (scrollVelTime === 0 || (time - scrollVelTime) > VELOCITY_STALE_MS) {
      scrollVx = instVx;
      scrollVy = instVy;
    } else {
      const alpha = 1 - Math.exp(-safeDt / VELOCITY_EWMA_TAU_MS);
      scrollVx += (instVx - scrollVx) * alpha;
      scrollVy += (instVy - scrollVy) * alpha;
    }
    scrollVelTime = time;
  }

  function clearCoastScheduled() {
    if (coastHandle === null) return;
    if (coastUsesRaf && typeof cancelRafFn === 'function') {
      cancelRafFn(coastHandle);
    } else {
      clearFn(coastHandle);
    }
    coastHandle = null;
    coastUsesRaf = false;
  }

  function clearDpadCooldownTimer() {
    if (dpadCooldownTimer !== null) {
      clearFn(dpadCooldownTimer);
      dpadCooldownTimer = null;
    }
  }

  function armDpadCooldown(untilTime, currentTime = now()) {
    if (!Number.isFinite(untilTime)) return;
    if (untilTime > dpadCooldownUntil) {
      dpadCooldownUntil = untilTime;
    }
    clearDpadCooldownTimer();
    const remaining = dpadCooldownUntil - currentTime;
    if (currentCardinalDpadEnabled && remaining > 0) {
      dpadCooldownTimer = scheduleFn(() => {
        dpadCooldownTimer = null;
        emitState();
      }, Math.ceil(remaining));
    }
  }

  function isDpadInCooldown(currentTime = now()) {
    if (!currentCardinalDpadEnabled) return false;
    if (brakedCoastTouch) return true;
    if (mode === 'move'
      || mode === 'dragging'
      || mode === 'three-finger-drag'
      || mode === 'edge-scroll'
      || mode === 'app-switch'
      || (mode === 'two-finger' && twoFingerMoved)
      || coastKind !== null) {
      return true;
    }
    if (currentTime <= dpadBurstUntil) return false;
    return currentTime < dpadCooldownUntil;
  }

  function stopCoasting({ emit = false, naturalEnd = false, time = now() } = {}) {
    const prevKind = coastKind;
    const wasCoasting = coastKind !== null || coastHandle !== null;
    clearCoastScheduled();
    coastKind = null;
    coastStepX = 0;
    coastStepY = 0;
    coastLastTickAt = 0;
    coastElapsedMs = 0;
    if (wasCoasting && naturalEnd) {
      if (prevKind === 'move') {
        armDpadCooldown(time + resolvedMoveCooldownMs, time);
      } else if (prevKind === 'scroll') {
        armDpadCooldown(time + resolvedScrollCooldownMs, time);
      }
    }
    if (wasCoasting && emit) {
      emitState();
    }
    return wasCoasting;
  }

  function scheduleCoastTick() {
    if (coastKind === null || coastHandle !== null) return;
    if (typeof rafFn === 'function') {
      coastUsesRaf = true;
      coastHandle = rafFn(() => runCoastTick());
    } else {
      coastUsesRaf = false;
      coastHandle = scheduleFn(() => runCoastTick(), 16);
    }
  }

  function runCoastTick() {
    coastHandle = null;
    coastUsesRaf = false;
    if (coastKind === null) return;

    const currentTime = now();
    const rawDt = coastLastTickAt > 0 ? currentTime - coastLastTickAt : NOMINAL_FRAME_MS;
    const dtMs = Number.isFinite(rawDt) && rawDt > 0
      ? Math.max(4, Math.min(48, rawDt))
      : NOMINAL_FRAME_MS;
    coastLastTickAt = currentTime;
    coastElapsedMs += dtMs;

    const isMove = coastKind === 'move';
    const tauMs = isMove ? MOVE_COAST_TAU_MS : SCROLL_COAST_TAU_MS;
    const stopThreshold = isMove ? MOVE_COAST_STOP_DELTA_PX : SCROLL_COAST_STOP_DELTA_PX;
    const maxDuration = isMove ? MOVE_COAST_MAX_DURATION_MS : SCROLL_COAST_MAX_DURATION_MS;

    const dtScale = dtMs / NOMINAL_FRAME_MS;
    const stepDx = coastStepX * dtScale;
    const stepDy = coastStepY * dtScale;
    const decay = Math.exp(-dtMs / tauMs);
    coastStepX *= decay;
    coastStepY *= decay;

    if (isMove) {
      const emitted = moveSubPixel.consume(stepDx, stepDy, MAX_EVENT_DELTA_PX);
      if (emitted.dx !== 0 || emitted.dy !== 0) {
        onMove(emitted.dx, emitted.dy);
      }
    } else {
      const emitted = scrollSubPixel.consume(stepDx, stepDy);
      if (emitted.dx !== 0 || emitted.dy !== 0) {
        onScroll(emitted.dx, emitted.dy);
      }
    }

    if (Math.hypot(coastStepX, coastStepY) < stopThreshold || coastElapsedMs >= maxDuration) {
      stopCoasting({ emit: true, naturalEnd: true, time: currentTime });
      return;
    }

    scheduleCoastTick();
  }

  function maybeStartMoveCoasting(releaseTime) {
    if (moveVelTime === 0 || (releaseTime - moveVelTime) > VELOCITY_STALE_MS) return false;
    if (moveTravelDist < MOVE_COAST_MIN_TRAVEL_PX) return false;
    const options = getAccelOptions();
    const { speed, xBoost } = pointerMotion(moveVx, moveVy, options);
    if (!Number.isFinite(speed) || speed < MOVE_COAST_MIN_SPEED_PX_S) return false;

    const gain = computePointerAcceleration(speed, options) * currentSensitivity;
    const frameScale = (NOMINAL_FRAME_MS / 1000) * gain * MOVE_COAST_TRANSFER;
    const screenBoost = Math.max(0.85, Math.min(2.2, (currentHostScreen.width / currentPadSize.width) / 6.0));
    const maxInit = Math.min(MAX_EVENT_DELTA_PX * 0.5, MOVE_COAST_MAX_INITIAL_STEP_PX * screenBoost);
    const initial = clampVectorMagnitude(moveVx * frameScale * xBoost, moveVy * frameScale, maxInit);
    if (Math.hypot(initial.dx, initial.dy) < MOVE_COAST_STOP_DELTA_PX) return false;

    stopCoasting({ emit: false });
    coastKind = 'move';
    coastStepX = initial.dx;
    coastStepY = initial.dy;
    coastLastTickAt = now();
    coastElapsedMs = 0;
    scheduleCoastTick();
    return true;
  }

  function maybeStartScrollCoasting(releaseTime) {
    if (scrollVelTime === 0 || (releaseTime - scrollVelTime) > VELOCITY_STALE_MS) return false;
    const speed = Math.hypot(scrollVx, scrollVy);
    if (!Number.isFinite(speed) || speed < SCROLL_COAST_MIN_SPEED_PX_S) return false;

    const sign = currentNaturalScroll ? 1 : -1;
    const frameScale = (NOMINAL_FRAME_MS / 1000) * SCROLL_COAST_TRANSFER;
    const initial = clampVectorMagnitude(
      scrollVx * sign * frameScale,
      scrollVy * sign * frameScale,
      SCROLL_COAST_MAX_INITIAL_STEP_PX,
    );
    if (Math.hypot(initial.dx, initial.dy) < SCROLL_COAST_STOP_DELTA_PX) return false;

    stopCoasting({ emit: false });
    scrollSubPixel.reset();
    coastKind = 'scroll';
    coastStepX = initial.dx;
    coastStepY = initial.dy;
    coastLastTickAt = now();
    coastElapsedMs = 0;
    scheduleCoastTick();
    return true;
  }

  function getAccelOptions() {
    return {
      hostScreenWidth: currentHostScreen.width,
      hostScreenHeight: currentHostScreen.height,
      padWidth: currentPadSize.width,
      padHeight: currentPadSize.height,
      maxDeltaPx: MAX_EVENT_DELTA_PX,
    };
  }

  function setPadSize(size) {
    if (Number.isFinite(size?.width) && size.width >= 100 && Number.isFinite(size.height) && size.height >= 100) {
      currentPadSize = { width: size.width, height: size.height };
    }
  }

  function updatePadSizeFromBounds(bounds) {
    if (!bounds || !Number.isFinite(bounds.width) || !Number.isFinite(bounds.height)) return;
    const hasEdge = bounds.width >= edgeWidthPx * 2.5;
    const usableW = hasEdge ? bounds.width - edgeWidthPx : bounds.width;
    setPadSize({ width: usableW, height: bounds.height });
  }

  function emitPointerDelta(rawDx, rawDy, dtMs, { firstFrame = false } = {}) {
    if (!Number.isFinite(rawDx) || !Number.isFinite(rawDy)) return false;
    const dist = Math.hypot(rawDx, rawDy);
    if (dist < moveDeadzonePx) return false;
    const safeDtMs = Number.isFinite(dtMs) && dtMs > 0 ? Math.max(4, Math.min(64, dtMs)) : 16;
    const speedDtMs = firstFrame ? Math.max(FIRST_FRAME_MIN_DT_MS, safeDtMs) : safeDtMs;
    const options = getAccelOptions();
    const { speed: instSpeed } = pointerMotion(rawDx * 1000 / speedDtMs, rawDy * 1000 / speedDtMs, options);
    const alpha = 1 - Math.exp(-safeDtMs / SPEED_EWMA_TAU_MS);
    moveSmoothSpeed += (instSpeed - moveSmoothSpeed) * alpha;
    const xBoost = xBoostForSpeed(moveSmoothSpeed, options);
    const gain = computePointerAcceleration(moveSmoothSpeed, options) * currentSensitivity;
    const delta = roundedMove(rawDx * gain * xBoost, rawDy * gain, MAX_EVENT_DELTA_PX);
    const emitted = moveSubPixel.consume(delta.dx, delta.dy, MAX_EVENT_DELTA_PX);
    if (emitted.dx !== 0 || emitted.dy !== 0) {
      onMove(emitted.dx, emitted.dy);
      return true;
    }
    return false;
  }

  function clearPendingTap() {
    if (pendingTapTimer !== null) {
      clearFn(pendingTapTimer);
      pendingTapTimer = null;
    }
    pendingTap = null;
  }

  function clearDragHoldTimer() {
    if (dragHoldTimer !== null) {
      clearFn(dragHoldTimer);
      dragHoldTimer = null;
    }
  }

  function clearAppSwitchTimer() {
    if (appSwitchTimer !== null) {
      clearFn(appSwitchTimer);
      appSwitchTimer = null;
    }
  }

  function cancelAppSwitchIfActive() {
    if (mode === 'app-switch') {
      const steps = appSwitchSteps;
      appSwitchSteps = 0;
      appSwitchCancelArmed = false;
      mode = 'idle';
      onAppSwitchEnd({ cancelled: true, steps });
      return true;
    }
    return false;
  }

  function flushPendingTap() {
    if (!pendingTap) return false;
    clearPendingTap();
    onClick('left', 1);
    return true;
  }

  function emitState() {
    const threeDragging = mode === 'three-finger-drag' && threeFingerMouseDownSent;
    onStateChange({
      touching: pointers.size > 0,
      dragging: mode === 'dragging' || threeDragging,
      threeFingerDragging: threeDragging,
      threeFingerDragEnabled: currentThreeFingerDragEnabled,
      doubleTapDragEnabled: currentDoubleTapDragEnabled,
      scrolling: (mode === 'two-finger' && twoFingerMoved) || mode === 'edge-scroll',
      edgeScroll: mode === 'edge-scroll',
      appSwitching: mode === 'app-switch',
      appSwitchCancelArmed: mode === 'app-switch' && appSwitchCancelArmed,
      coasting: coastKind !== null,
      coastingKind: coastKind,
      activeDir: mode === 'tap-candidate' ? activeDir : null,
      cardinalDpadEnabled: currentCardinalDpadEnabled,
      dpadCooldown: isDpadInCooldown(),
      pointerCount: pointers.size,
      mode,
    });
  }

  function isInRightEdge(x, bounds) {
    if (!bounds || !Number.isFinite(bounds.left) || !Number.isFinite(bounds.width)) return false;
    if (bounds.width < edgeWidthPx * 2.5) return false;
    return x >= bounds.left + bounds.width - edgeWidthPx;
  }

  function getTwoFingerMidpoint() {
    const iter = pointers.values();
    const a = iter.next().value;
    const b = iter.next().value;
    if (!a || !b) return null;
    return {
      x: (a.x + b.x) / 2,
      y: (a.y + b.y) / 2,
    };
  }

  function getThreeFingerMidpoint() {
    const iter = pointers.values();
    const a = iter.next().value;
    const b = iter.next().value;
    const c = iter.next().value;
    if (!a || !b || !c) return null;
    return {
      x: (a.x + b.x + c.x) / 3,
      y: (a.y + b.y + c.y) / 3,
    };
  }

  function promoteToDrag() {
    clearDragHoldTimer();
    if (!currentDoubleTapDragEnabled || mode !== 'second-tap-candidate' || pointers.size !== 1) return;
    mode = 'dragging';
    resetMoveVelocity();
    onMouseDown('left');
    emitState();
  }

  function promoteToAppSwitch() {
    clearAppSwitchTimer();
    if (mode !== 'tap-candidate' || pointers.size !== 1 || startedInEdge) return;
    mode = 'app-switch';
    activeDir = null;
    appSwitchAnchorX = lastX;
    appSwitchAnchorY = lastY;
    appSwitchSteps = 0;
    appSwitchCancelArmed = false;
    resetMoveVelocity();
    onAppSwitchStart();
    emitState();
  }

  function emitEdgeScroll(deltaY) {
    if (!Number.isFinite(deltaY) || deltaY === 0) return;
    const scrollDy = roundDelta(currentNaturalScroll ? deltaY : -deltaY);
    if (scrollDy !== 0) {
      onScroll(0, scrollDy);
    }
  }

  function releaseDragIfActive() {
    if (mode === 'dragging') {
      mode = 'idle';
      onMouseUp('left');
      return true;
    }
    if (mode === 'three-finger-drag') {
      const hadDown = threeFingerMouseDownSent;
      threeFingerMouseDownSent = false;
      mode = 'idle';
      if (hadDown) {
        onMouseUp('left');
        return true;
      }
    }
    return false;
  }

  function finishPointerUp(id, x, y, time, cancelled = false) {
    if (!pointers.has(id)) return;
    onActivity();
    const ptr = pointers.get(id);
    if (!cancelled && Number.isFinite(x) && Number.isFinite(y)) {
      ptr.x = x;
      ptr.y = y;
    }

    if (mode === 'three-finger-drag') {
      pointers.delete(id);
      const hadDown = threeFingerMouseDownSent;
      threeFingerMouseDownSent = false;
      resetMoveVelocity();
      resetScrollVelocity();
      dpadBurstUntil = -Infinity;
      armDpadCooldown(time + resolvedMoveCooldownMs, time);
      if (hadDown) {
        threeFingerCoolUntil = time + resolvedThreeFingerCooldownMs;
      }
      mode = pointers.size === 0 ? 'idle' : 'cooldown';
      if (hadDown) {
        onMouseUp('left');
      }
      emitState();
      return;
    }

    if (mode === 'two-finger') {
      const withinTapTime = (time - twoFingerStartTime) <= twoFingerTapMaxMs;
      pointers.delete(id);
      if (!cancelled && twoFingerTapEligible && !twoFingerMoved && !rightClickEmitted && withinTapTime) {
        rightClickEmitted = true;
        onClick('right', 1);
      } else if (!cancelled && twoFingerMoved) {
        dpadBurstUntil = -Infinity;
        if (!maybeStartScrollCoasting(time)) {
          armDpadCooldown(time + resolvedScrollCooldownMs, time);
        }
      }
      resetScrollVelocity();
      if (pointers.size === 0) {
        mode = 'idle';
      } else {
        mode = 'cooldown';
      }
      emitState();
      return;
    }

    pointers.delete(id);

    if (mode === 'cooldown') {
      if (pointers.size === 0) mode = 'idle';
      emitState();
      return;
    }

    if (id !== activePointerId) {
      if (pointers.size === 0) mode = 'idle';
      emitState();
      return;
    }

    clearDragHoldTimer();
    clearAppSwitchTimer();
    const releasedDir = activeDir;
    activeDir = null;
    activePointerId = null;

    const wasBrakedCoast = brakedCoastTouch;
    brakedCoastTouch = false;
    if (wasBrakedCoast) {
      dpadCooldownUntil = time + resolvedBrakeCooldownMs;
      armDpadCooldown(dpadCooldownUntil, time);
    }

    if (mode === 'dragging') {
      mode = 'idle';
      dpadBurstUntil = -Infinity;
      armDpadCooldown(time + resolvedMoveCooldownMs, time);
      resetMoveVelocity();
      onMouseUp('left');
      emitState();
      return;
    }

    if (mode === 'app-switch') {
      const totalSteps = appSwitchSteps;
      const wasCancelArmed = appSwitchCancelArmed;
      appSwitchSteps = 0;
      appSwitchCancelArmed = false;
      mode = 'idle';
      dpadBurstUntil = -Infinity;
      armDpadCooldown(time + resolvedMoveCooldownMs, time);
      resetMoveVelocity();
      onAppSwitchEnd({ cancelled: cancelled || wasCancelArmed, steps: totalSteps });
      emitState();
      return;
    }

    if (mode === 'tap-candidate') {
      const dist = Math.hypot(ptr.x - startX, ptr.y - startY);
      const elapsed = time - downTime;
      mode = 'idle';
      resetMoveVelocity();
      if (!cancelled && !wasBrakedCoast && dist < tapMoveThresholdPx && elapsed <= tapMaxDurationMs) {
        if (releasedDir) {
          dpadBurstUntil = time + resolvedDpadBurstMs;
          dpadCooldownUntil = -Infinity;
          clearDpadCooldownTimer();
          onArrowKey(releasedDir);
        } else {
          pendingTap = { x: ptr.x, y: ptr.y, time };
          pendingTapTimer = scheduleFn(() => {
            pendingTapTimer = null;
            flushPendingTap();
          }, doubleTapWindowMs);
        }
      }
      emitState();
      return;
    }

    if (mode === 'second-tap-candidate') {
      const dist = Math.hypot(ptr.x - startX, ptr.y - startY);
      const elapsed = time - downTime;
      mode = 'idle';
      resetMoveVelocity();
      if (!cancelled && dist < tapMoveThresholdPx && elapsed <= tapMaxDurationMs) {
        onClick('left', 2);
      }
      emitState();
      return;
    }

    if (mode === 'edge-scroll') {
      mode = 'idle';
      dpadBurstUntil = -Infinity;
      const startedCoast = !cancelled && maybeStartScrollCoasting(time);
      if (!startedCoast) {
        armDpadCooldown(time + resolvedScrollCooldownMs, time);
      }
      resetScrollVelocity();
      emitState();
      return;
    }

    if (mode === 'move') {
      mode = 'idle';
      dpadBurstUntil = -Infinity;
      const startedCoast = !cancelled && maybeStartMoveCoasting(time);
      if (!startedCoast) {
        armDpadCooldown(time + resolvedMoveCooldownMs, time);
      }
      resetMoveVelocity();
      emitState();
      return;
    }

    mode = 'idle';
    resetMoveVelocity();
    resetScrollVelocity();
    emitState();
  }

  return {
    setSensitivity(next) {
      currentSensitivity = clampSensitivity(next);
    },

    getSensitivity() {
      return currentSensitivity;
    },

    setPadSize,

    setHostScreen(next) {
      currentHostScreen = normalizeHostScreen(next);
      return { ...currentHostScreen };
    },

    getHostScreen() {
      return { ...currentHostScreen };
    },

    setNaturalScroll(next) {
      currentNaturalScroll = Boolean(next);
    },

    getNaturalScroll() {
      return currentNaturalScroll;
    },

    setCardinalDpadEnabled(next) {
      currentCardinalDpadEnabled = Boolean(next);
      if (!currentCardinalDpadEnabled && activeDir !== null) {
        activeDir = null;
      }
      emitState();
    },

    getCardinalDpadEnabled() {
      return currentCardinalDpadEnabled;
    },

    setDragOptions({ threeFingerDrag, doubleTapDrag } = {}) {
      if (typeof threeFingerDrag === 'boolean') {
        currentThreeFingerDragEnabled = threeFingerDrag;
        if (!currentThreeFingerDragEnabled && mode === 'three-finger-drag') {
          const hadDown = threeFingerMouseDownSent;
          threeFingerMouseDownSent = false;
          mode = pointers.size > 0 ? 'cooldown' : 'idle';
          if (hadDown) onMouseUp('left');
        }
      }
      if (typeof doubleTapDrag === 'boolean') {
        currentDoubleTapDragEnabled = doubleTapDrag;
        if (!currentDoubleTapDragEnabled) {
          clearDragHoldTimer();
          if (mode === 'dragging') {
            mode = pointers.size > 0 ? 'cooldown' : 'idle';
            onMouseUp('left');
          }
        }
      }
      emitState();
    },

    getDragOptions() {
      return {
        threeFingerDrag: currentThreeFingerDragEnabled,
        doubleTapDrag: currentDoubleTapDragEnabled,
      };
    },

    isDragging() {
      return mode === 'dragging' || (mode === 'three-finger-drag' && threeFingerMouseDownSent);
    },

    isCoasting() {
      return coastKind !== null;
    },

    stopCoasting() {
      return stopCoasting({ emit: true });
    },

    pointerDown({ id, x, y, time = Date.now(), bounds = null }) {
      if (id === undefined || id === null || !Number.isFinite(x) || !Number.isFinite(y)) return;
      onActivity();
      updatePadSizeFromBounds(bounds);

      // Touch-to-Stop: high-speed coasting brakes and swallows the tap;
      // low-speed residual glide (< 120px/s) zeroes velocity without blocking tap/double-tap drag,
      // while still honoring D-pad cooldown from the motion that just ended.
      const prevCoastKind = coastKind;
      const coastSpeedPxPerSec = prevCoastKind !== null
        ? (Math.hypot(coastStepX, coastStepY) * 1000) / NOMINAL_FRAME_MS
        : 0;
      const wasCoasting = stopCoasting({ emit: false, time });
      if (wasCoasting) {
        if (coastSpeedPxPerSec >= BRAKE_MIN_SPEED_PX_S) {
          brakedCoastTouch = true;
        } else {
          armDpadCooldown(
            time + (prevCoastKind === 'scroll' ? resolvedScrollCooldownMs : resolvedMoveCooldownMs),
            time,
          );
        }
      }

      if (mode === 'dragging') {
        // Keep primary drag uninterrupted by stray touches.
        return;
      }

      pointers.set(id, { id, x, y });

      if (pointers.size === 2 && mode !== 'cooldown') {
        const firstMovedDist = activePointerId !== null ? Math.hypot(lastX - startX, lastY - startY) : 0;
        const preMoved = mode === 'move'
          || mode === 'edge-scroll'
          || mode === 'dragging'
          || mode === 'app-switch'
          || firstMovedDist >= tapMoveThresholdPx;
        clearDragHoldTimer();
        clearAppSwitchTimer();
        activeDir = null;
        cancelAppSwitchIfActive();
        flushPendingTap();
        resetMoveVelocity();
        resetScrollVelocity();
        mode = 'two-finger';
        activePointerId = null;
        twoFingerStartTime = time;
        twoFingerLastMoveTime = time;
        twoFingerMoved = false;
        twoFingerTapEligible = !preMoved;
        rightClickEmitted = false;
        const mid = getTwoFingerMidpoint();
        if (mid) {
          twoFingerStartMidX = mid.x;
          twoFingerStartMidY = mid.y;
          twoFingerLastMidX = mid.x;
          twoFingerLastMidY = mid.y;
        }
        emitState();
        return;
      }

      if (pointers.size === 3) {
        clearDragHoldTimer();
        clearAppSwitchTimer();
        clearPendingTap();
        activeDir = null;
        cancelAppSwitchIfActive();
        twoFingerTapEligible = false;
        twoFingerMoved = false;
        rightClickEmitted = true;
        moveSubPixel.reset();
        scrollSubPixel.reset();
        resetMoveVelocity();
        resetScrollVelocity();
        activePointerId = null;
        if (currentThreeFingerDragEnabled && mode !== 'cooldown') {
          mode = 'three-finger-drag';
          threeFingerMouseDownSent = false;
          const mid = getThreeFingerMidpoint();
          if (mid) {
            threeFingerStartMidX = mid.x;
            threeFingerStartMidY = mid.y;
            threeFingerLastMidX = mid.x;
            threeFingerLastMidY = mid.y;
          }
          threeFingerLastMoveTime = time;
          emitState();
          return;
        }
        mode = 'cooldown';
        emitState();
        return;
      }

      if (pointers.size > 3) {
        clearDragHoldTimer();
        clearAppSwitchTimer();
        activeDir = null;
        cancelAppSwitchIfActive();
        resetMoveVelocity();
        resetScrollVelocity();
        if (mode === 'three-finger-drag') {
          const hadDown = threeFingerMouseDownSent;
          threeFingerMouseDownSent = false;
          mode = 'cooldown';
          if (hadDown) onMouseUp('left');
          emitState();
          return;
        }
        mode = 'cooldown';
        emitState();
        return;
      }

      if (time < threeFingerCoolUntil) {
        activePointerId = null;
        mode = 'cooldown';
        emitState();
        return;
      }

      // First finger down.
      activePointerId = id;
      startX = x;
      startY = y;
      lastX = x;
      lastY = y;
      downTime = time;
      lastMoveTime = time;
      moveSubPixel.reset();
      scrollSubPixel.reset();
      resetMoveVelocity();
      resetScrollVelocity();

      if (pendingTap) {
        const dtSinceTap = time - pendingTap.time;
        const distFromTap = Math.hypot(x - pendingTap.x, y - pendingTap.y);
        if (dtSinceTap <= doubleTapWindowMs && distFromTap <= doubleTapRadiusPx) {
          clearPendingTap();
          startedInEdge = false;
          activeDir = null;
          mode = 'second-tap-candidate';
          clearDragHoldTimer();
          clearAppSwitchTimer();
          if (currentDoubleTapDragEnabled) {
            dragHoldTimer = scheduleFn(() => promoteToDrag(), dragHoldMs);
          }
          emitState();
          return;
        }
        flushPendingTap();
      }

      startedInEdge = isInRightEdge(x, bounds);
      const inBurst = time <= dpadBurstUntil;
      const inDpadCooldown = !inBurst && (time < dpadCooldownUntil);
      activeDir = (startedInEdge || !currentCardinalDpadEnabled || brakedCoastTouch || inDpadCooldown)
        ? null
        : detectCardinalDirection(x, y, bounds, edgeWidthPx);
      mode = 'tap-candidate';
      clearAppSwitchTimer();
      if (!startedInEdge && Number.isFinite(appSwitchHoldMs) && appSwitchHoldMs > 0) {
        appSwitchTimer = scheduleFn(() => promoteToAppSwitch(), appSwitchHoldMs);
      }
      emitState();
    },

    pointerMove({ id, x, y, time = Date.now() }) {
      if (!pointers.has(id) || !Number.isFinite(x) || !Number.isFinite(y)) return;
      onActivity();
      const ptr = pointers.get(id);
      ptr.x = x;
      ptr.y = y;

      if (mode === 'three-finger-drag') {
        if (pointers.size !== 3) return;
        const mid = getThreeFingerMidpoint();
        if (!mid) return;
        const dtMs = time - threeFingerLastMoveTime;
        if (!threeFingerMouseDownSent) {
          const totalDx = mid.x - threeFingerStartMidX;
          const totalDy = mid.y - threeFingerStartMidY;
          if (Math.hypot(totalDx, totalDy) < resolvedThreeFingerThresholdPx) return;
          threeFingerMouseDownSent = true;
          threeFingerLastMidX = mid.x;
          threeFingerLastMidY = mid.y;
          threeFingerLastMoveTime = time;
          onMouseDown('left');
          emitState();
          emitPointerDelta(totalDx, totalDy, dtMs, { firstFrame: true });
          return;
        }
        const rawDx = mid.x - threeFingerLastMidX;
        const rawDy = mid.y - threeFingerLastMidY;
        threeFingerLastMidX = mid.x;
        threeFingerLastMidY = mid.y;
        threeFingerLastMoveTime = time;
        emitPointerDelta(rawDx, rawDy, dtMs);
        return;
      }

      if (mode === 'two-finger') {
        if (pointers.size !== 2) return;
        const mid = getTwoFingerMidpoint();
        if (!mid) return;
        const rawDx = mid.x - twoFingerLastMidX;
        const rawDy = mid.y - twoFingerLastMidY;
        const dtMs = time - twoFingerLastMoveTime;
        twoFingerLastMidX = mid.x;
        twoFingerLastMidY = mid.y;
        twoFingerLastMoveTime = time;

        if (!twoFingerMoved) {
          const totalMidDist = Math.hypot(mid.x - twoFingerStartMidX, mid.y - twoFingerStartMidY);
          if (totalMidDist < tapMoveThresholdPx) return;
          twoFingerMoved = true;
          emitState();
        }

        updateScrollVelocity(rawDx, rawDy, dtMs, time);
        const scrollDx = roundDelta(currentNaturalScroll ? rawDx : -rawDx);
        const scrollDy = roundDelta(currentNaturalScroll ? rawDy : -rawDy);
        if (scrollDx !== 0 || scrollDy !== 0) {
          onScroll(scrollDx, scrollDy);
        }
        return;
      }

      if (id !== activePointerId || mode === 'cooldown') return;

      const rawDx = x - lastX;
      const rawDy = y - lastY;
      const dtMs = time - lastMoveTime;
      lastX = x;
      lastY = y;
      lastMoveTime = time;

      if (mode === 'tap-candidate') {
        const totalDx = x - startX;
        const totalDy = y - startY;
        const totalDist = Math.hypot(totalDx, totalDy);
        if (totalDist >= DEFAULT_DPAD_BURST_CANCEL_PX) {
          dpadBurstUntil = -Infinity;
        }
        if (totalDist < tapMoveThresholdPx) return;

        clearAppSwitchTimer();
        activeDir = null;

        if (startedInEdge && Math.abs(totalDy) >= Math.abs(totalDx)) {
          mode = 'edge-scroll';
          emitState();
          updateScrollVelocity(0, totalDy, dtMs, time);
          emitEdgeScroll(totalDy);
          return;
        }

        mode = 'move';
        emitState();
        const moveDtMs = Math.max(dtMs, time - downTime);
        updateMoveVelocity(totalDx, totalDy, moveDtMs, time, { firstFrame: true });
        emitPointerDelta(totalDx, totalDy, moveDtMs, { firstFrame: true });
        return;
      }

      if (mode === 'app-switch') {
        const cancelThreshold = Number.isFinite(appSwitchCancelSlidePx) && appSwitchCancelSlidePx > 0
          ? appSwitchCancelSlidePx
          : DEFAULT_APP_SWITCH_CANCEL_SLIDE_PX;
        const upwardDy = appSwitchAnchorY - y;
        const nextCancelArmed = upwardDy >= cancelThreshold;
        if (nextCancelArmed !== appSwitchCancelArmed) {
          appSwitchCancelArmed = nextCancelArmed;
          if (!nextCancelArmed) {
            appSwitchAnchorX = x;
          }
          onAppSwitchCancelArmedChange(appSwitchCancelArmed);
          emitState();
        }
        if (appSwitchCancelArmed) return;
        const stepPx = Math.max(12, appSwitchStepPx);
        const stepDelta = Math.trunc((x - appSwitchAnchorX) / stepPx);
        if (stepDelta !== 0) {
          appSwitchAnchorX += stepDelta * stepPx;
          appSwitchSteps += stepDelta;
          onAppSwitchStep(stepDelta, appSwitchSteps);
        }
        return;
      }

      if (mode === 'second-tap-candidate') {
        const totalDx = x - startX;
        const totalDy = y - startY;
        if (Math.hypot(totalDx, totalDy) < tapMoveThresholdPx) return;
        const moveDtMs = Math.max(dtMs, time - downTime);
        if (currentDoubleTapDragEnabled) {
          promoteToDrag();
          emitPointerDelta(totalDx, totalDy, moveDtMs, { firstFrame: true });
          return;
        }
        mode = 'move';
        emitState();
        updateMoveVelocity(totalDx, totalDy, moveDtMs, time, { firstFrame: true });
        emitPointerDelta(totalDx, totalDy, moveDtMs, { firstFrame: true });
        return;
      }

      if (mode === 'edge-scroll') {
        updateScrollVelocity(0, rawDy, dtMs, time);
        emitEdgeScroll(rawDy);
        return;
      }

      if (mode === 'move') {
        if (Math.hypot(x - startX, y - startY) >= DEFAULT_DPAD_BURST_CANCEL_PX) {
          dpadBurstUntil = -Infinity;
        }
        updateMoveVelocity(rawDx, rawDy, dtMs, time);
        emitPointerDelta(rawDx, rawDy, dtMs);
        return;
      }

      if (mode === 'dragging') {
        emitPointerDelta(rawDx, rawDy, dtMs);
      }
    },

    pointerUp({ id, x, y, time = Date.now() }) {
      finishPointerUp(id, x, y, time, false);
    },

    pointerCancel({ id, x, y, time = Date.now() }) {
      stopCoasting({ emit: false });
      finishPointerUp(id, x, y, time, true);
    },

    forceReleaseDrag() {
      stopCoasting({ emit: false });
      clearDragHoldTimer();
      clearAppSwitchTimer();
      clearPendingTap();
      moveSubPixel.reset();
      scrollSubPixel.reset();
      resetMoveVelocity();
      resetScrollVelocity();
      clearDpadCooldownTimer();
      activeDir = null;
      dpadCooldownUntil = -Infinity;
      dpadBurstUntil = -Infinity;
      threeFingerCoolUntil = -Infinity;
      brakedCoastTouch = false;
      pointers.clear();
      activePointerId = null;
      twoFingerTapEligible = false;
      cancelAppSwitchIfActive();
      const released = releaseDragIfActive();
      if (!released) mode = 'idle';
      emitState();
      return released;
    },

    reset() {
      stopCoasting({ emit: false });
      clearDragHoldTimer();
      clearAppSwitchTimer();
      clearPendingTap();
      moveSubPixel.reset();
      scrollSubPixel.reset();
      resetMoveVelocity();
      resetScrollVelocity();
      clearDpadCooldownTimer();
      activeDir = null;
      dpadCooldownUntil = -Infinity;
      dpadBurstUntil = -Infinity;
      threeFingerCoolUntil = -Infinity;
      brakedCoastTouch = false;
      pointers.clear();
      activePointerId = null;
      twoFingerTapEligible = false;
      cancelAppSwitchIfActive();
      const released = releaseDragIfActive();
      mode = 'idle';
      emitState();
      return released;
    },
  };
}
