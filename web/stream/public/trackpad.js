export const DEFAULT_TRACKPAD_SENSITIVITY = 1.0;
export const MIN_TRACKPAD_SENSITIVITY = 0.4;
export const MAX_TRACKPAD_SENSITIVITY = 2.5;
export const DEFAULT_EDGE_WIDTH_PX = 28;
export const DEFAULT_TAP_MOVE_THRESHOLD_PX = 6;
export const DEFAULT_TAP_MAX_DURATION_MS = 240;
export const DEFAULT_DOUBLE_TAP_WINDOW_MS = 220;
export const DEFAULT_DOUBLE_TAP_RADIUS_PX = 36;
export const DEFAULT_DRAG_HOLD_MS = 160;
export const DEFAULT_TWO_FINGER_TAP_MAX_MS = 280;
export const DEFAULT_APP_SWITCH_HOLD_MS = 360;
export const DEFAULT_APP_SWITCH_STEP_PX = 46;
export const DEFAULT_MOVE_DEADZONE_PX = 0.25;
export const DEFAULT_INPUT_MAX_BUFFERED_BYTES = 16 * 1024;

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

  const u = (x - bounds.left) / padWidth;
  const v = (y - bounds.top) / padHeight;
  if (u < 0 || u > 1 || v < 0 || v > 1) return null;

  const du = u - 0.5;
  const dv = v - 0.5;
  if (v <= 0.22 && Math.abs(du) <= 0.26) return 'up';
  if (v >= 0.78 && Math.abs(du) <= 0.26) return 'down';
  if (u <= 0.22 && Math.abs(dv) <= 0.28) return 'left';
  if (u >= 0.78 && Math.abs(dv) <= 0.28) return 'right';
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

/**
 * Computes speed-adaptive pointer acceleration factor from CSS pixel speed (px/s).
 */
export function computePointerAcceleration(speedPxPerSec) {
  if (!Number.isFinite(speedPxPerSec) || speedPxPerSec <= 0) return 0.7;
  if (speedPxPerSec < 80) {
    return 0.7 + (speedPxPerSec / 80) * 0.3;
  }
  if (speedPxPerSec < 500) {
    return 1.0 + ((speedPxPerSec - 80) / 420) * 1.1;
  }
  return 2.1 + Math.min(1.4, ((speedPxPerSec - 500) / 900) * 1.4);
}

/**
 * Applies small-displacement deadzone debounce, acceleration curve, and sensitivity scaling.
 */
export function computePointerDelta(
  rawDx,
  rawDy,
  dtMs = 16,
  sensitivity = DEFAULT_TRACKPAD_SENSITIVITY,
  deadzonePx = DEFAULT_MOVE_DEADZONE_PX,
) {
  if (!Number.isFinite(rawDx) || !Number.isFinite(rawDy)) {
    return { dx: 0, dy: 0, suppressed: true };
  }
  const dist = Math.hypot(rawDx, rawDy);
  if (dist < deadzonePx) {
    return { dx: 0, dy: 0, suppressed: true };
  }
  const safeDtMs = Number.isFinite(dtMs) && dtMs > 0 ? Math.max(4, Math.min(64, dtMs)) : 16;
  const speed = dist / (safeDtMs / 1000);
  const gain = computePointerAcceleration(speed) * clampSensitivity(sensitivity);
  return {
    dx: roundDelta(rawDx * gain),
    dy: roundDelta(rawDy * gain),
    suppressed: false,
  };
}

/**
 * Coalesces high-frequency relative pointer moves and two-finger scroll deltas to ~60Hz rAF frames.
 */
export function createInputFrameCoalescer({
  getChannel,
  maxBufferedBytes = DEFAULT_INPUT_MAX_BUFFERED_BYTES,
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
    const moveX = roundDelta(pendingMoveX);
    const moveY = roundDelta(pendingMoveY);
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
 * Pure gesture state machine for Apple TV-style cardinal arrow taps,
 * single-finger move/tap/double-tap/tap-and-drag, long-press horizontal app switch,
 * two-finger tap/scroll (with natural scroll option), and right-edge single-finger vertical scroll.
 */
export function createTrackpadController({
  onMove = () => {},
  onScroll = () => {},
  onClick = () => {},
  onArrowKey = () => {},
  onAppSwitchStart = () => {},
  onAppSwitchStep = () => {},
  onAppSwitchEnd = () => {},
  onMouseDown = () => {},
  onMouseUp = () => {},
  onStateChange = () => {},
  onActivity = () => {},
  sensitivity = DEFAULT_TRACKPAD_SENSITIVITY,
  naturalScroll = true,
  edgeWidthPx = DEFAULT_EDGE_WIDTH_PX,
  tapMoveThresholdPx = DEFAULT_TAP_MOVE_THRESHOLD_PX,
  tapMaxDurationMs = DEFAULT_TAP_MAX_DURATION_MS,
  doubleTapWindowMs = DEFAULT_DOUBLE_TAP_WINDOW_MS,
  doubleTapRadiusPx = DEFAULT_DOUBLE_TAP_RADIUS_PX,
  dragHoldMs = DEFAULT_DRAG_HOLD_MS,
  twoFingerTapMaxMs = DEFAULT_TWO_FINGER_TAP_MAX_MS,
  appSwitchHoldMs = DEFAULT_APP_SWITCH_HOLD_MS,
  appSwitchStepPx = DEFAULT_APP_SWITCH_STEP_PX,
  moveDeadzonePx = DEFAULT_MOVE_DEADZONE_PX,
  scheduleTimer = (fn, ms) => setTimeout(fn, ms),
  clearTimer = id => clearTimeout(id),
} = {}) {
  let currentSensitivity = clampSensitivity(sensitivity);
  let currentNaturalScroll = Boolean(naturalScroll);
  const pointers = new Map();

  let mode = 'idle'; // 'idle' | 'tap-candidate' | 'second-tap-candidate' | 'move' | 'dragging' | 'edge-scroll' | 'app-switch' | 'two-finger' | 'cooldown'
  let activePointerId = null;
  let startX = 0;
  let startY = 0;
  let lastX = 0;
  let lastY = 0;
  let downTime = 0;
  let lastMoveTime = 0;
  let startedInEdge = false;
  let activeDir = null;

  let pendingTap = null; // { x, y, time }
  let pendingTapTimer = null;
  let dragHoldTimer = null;
  let appSwitchTimer = null;
  let appSwitchAnchorX = 0;
  let appSwitchSteps = 0;

  let twoFingerStartTime = 0;
  let twoFingerStartMidX = 0;
  let twoFingerStartMidY = 0;
  let twoFingerLastMidX = 0;
  let twoFingerLastMidY = 0;
  let twoFingerMoved = false;
  let twoFingerTapEligible = false;
  let rightClickEmitted = false;

  function clearPendingTap() {
    if (pendingTapTimer !== null) {
      clearTimer(pendingTapTimer);
      pendingTapTimer = null;
    }
    pendingTap = null;
  }

  function clearDragHoldTimer() {
    if (dragHoldTimer !== null) {
      clearTimer(dragHoldTimer);
      dragHoldTimer = null;
    }
  }

  function clearAppSwitchTimer() {
    if (appSwitchTimer !== null) {
      clearTimer(appSwitchTimer);
      appSwitchTimer = null;
    }
  }

  function cancelAppSwitchIfActive() {
    if (mode === 'app-switch') {
      const steps = appSwitchSteps;
      appSwitchSteps = 0;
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
    onStateChange({
      touching: pointers.size > 0,
      dragging: mode === 'dragging',
      scrolling: (mode === 'two-finger' && twoFingerMoved) || mode === 'edge-scroll',
      edgeScroll: mode === 'edge-scroll',
      appSwitching: mode === 'app-switch',
      activeDir: mode === 'tap-candidate' ? activeDir : null,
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

  function promoteToDrag() {
    clearDragHoldTimer();
    if (mode !== 'second-tap-candidate' || pointers.size !== 1) return;
    mode = 'dragging';
    onMouseDown('left');
    emitState();
  }

  function promoteToAppSwitch() {
    clearAppSwitchTimer();
    if (mode !== 'tap-candidate' || pointers.size !== 1 || startedInEdge) return;
    mode = 'app-switch';
    activeDir = null;
    appSwitchAnchorX = lastX;
    appSwitchSteps = 0;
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

    if (mode === 'two-finger') {
      const withinTapTime = (time - twoFingerStartTime) <= twoFingerTapMaxMs;
      pointers.delete(id);
      if (!cancelled && twoFingerTapEligible && !twoFingerMoved && !rightClickEmitted && withinTapTime) {
        rightClickEmitted = true;
        onClick('right', 1);
      }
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

    if (mode === 'dragging') {
      mode = 'idle';
      onMouseUp('left');
      emitState();
      return;
    }

    if (mode === 'app-switch') {
      const totalSteps = appSwitchSteps;
      appSwitchSteps = 0;
      mode = 'idle';
      onAppSwitchEnd({ cancelled, steps: totalSteps });
      emitState();
      return;
    }

    if (mode === 'tap-candidate') {
      const dist = Math.hypot(ptr.x - startX, ptr.y - startY);
      const elapsed = time - downTime;
      mode = 'idle';
      if (!cancelled && dist < tapMoveThresholdPx && elapsed <= tapMaxDurationMs) {
        if (releasedDir) {
          onArrowKey(releasedDir);
        } else {
          pendingTap = { x: ptr.x, y: ptr.y, time };
          pendingTapTimer = scheduleTimer(() => {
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
      if (!cancelled && dist < tapMoveThresholdPx && elapsed <= tapMaxDurationMs) {
        onClick('left', 2);
      }
      emitState();
      return;
    }

    mode = 'idle';
    emitState();
  }

  return {
    setSensitivity(next) {
      currentSensitivity = clampSensitivity(next);
    },

    getSensitivity() {
      return currentSensitivity;
    },

    setNaturalScroll(next) {
      currentNaturalScroll = Boolean(next);
    },

    getNaturalScroll() {
      return currentNaturalScroll;
    },

    isDragging() {
      return mode === 'dragging';
    },

    pointerDown({ id, x, y, time = Date.now(), bounds = null }) {
      if (id === undefined || id === null || !Number.isFinite(x) || !Number.isFinite(y)) return;
      onActivity();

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
        mode = 'two-finger';
        activePointerId = null;
        twoFingerStartTime = time;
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

      if (pointers.size > 2) {
        clearDragHoldTimer();
        clearAppSwitchTimer();
        activeDir = null;
        cancelAppSwitchIfActive();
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
          dragHoldTimer = scheduleTimer(() => promoteToDrag(), dragHoldMs);
          emitState();
          return;
        }
        flushPendingTap();
      }

      startedInEdge = isInRightEdge(x, bounds);
      activeDir = startedInEdge ? null : detectCardinalDirection(x, y, bounds, edgeWidthPx);
      mode = 'tap-candidate';
      clearAppSwitchTimer();
      if (!startedInEdge && Number.isFinite(appSwitchHoldMs) && appSwitchHoldMs > 0) {
        appSwitchTimer = scheduleTimer(() => promoteToAppSwitch(), appSwitchHoldMs);
      }
      emitState();
    },

    pointerMove({ id, x, y, time = Date.now() }) {
      if (!pointers.has(id) || !Number.isFinite(x) || !Number.isFinite(y)) return;
      onActivity();
      const ptr = pointers.get(id);
      ptr.x = x;
      ptr.y = y;

      if (mode === 'two-finger') {
        if (pointers.size !== 2) return;
        const mid = getTwoFingerMidpoint();
        if (!mid) return;
        const rawDx = mid.x - twoFingerLastMidX;
        const rawDy = mid.y - twoFingerLastMidY;
        twoFingerLastMidX = mid.x;
        twoFingerLastMidY = mid.y;

        if (!twoFingerMoved) {
          const totalMidDist = Math.hypot(mid.x - twoFingerStartMidX, mid.y - twoFingerStartMidY);
          if (totalMidDist < tapMoveThresholdPx) return;
          twoFingerMoved = true;
          emitState();
        }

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
        if (totalDist < tapMoveThresholdPx) return;

        clearAppSwitchTimer();
        activeDir = null;

        if (startedInEdge && Math.abs(totalDy) >= Math.abs(totalDx)) {
          mode = 'edge-scroll';
          emitState();
          emitEdgeScroll(totalDy);
          return;
        }

        mode = 'move';
        emitState();
        const delta = computePointerDelta(totalDx, totalDy, dtMs, currentSensitivity, moveDeadzonePx);
        if (!delta.suppressed) onMove(delta.dx, delta.dy);
        return;
      }

      if (mode === 'app-switch') {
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
        promoteToDrag();
        const delta = computePointerDelta(totalDx, totalDy, dtMs, currentSensitivity, moveDeadzonePx);
        if (!delta.suppressed) onMove(delta.dx, delta.dy);
        return;
      }

      if (mode === 'edge-scroll') {
        emitEdgeScroll(rawDy);
        return;
      }

      if (mode === 'move' || mode === 'dragging') {
        const delta = computePointerDelta(rawDx, rawDy, dtMs, currentSensitivity, moveDeadzonePx);
        if (!delta.suppressed) onMove(delta.dx, delta.dy);
      }
    },

    pointerUp({ id, x, y, time = Date.now() }) {
      finishPointerUp(id, x, y, time, false);
    },

    pointerCancel({ id, x, y, time = Date.now() }) {
      finishPointerUp(id, x, y, time, true);
    },

    forceReleaseDrag() {
      clearDragHoldTimer();
      clearAppSwitchTimer();
      clearPendingTap();
      activeDir = null;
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
      clearDragHoldTimer();
      clearAppSwitchTimer();
      clearPendingTap();
      activeDir = null;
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
