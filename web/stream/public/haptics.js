export const HAPTICS_PREF_KEY = 'mypeless.hapticsEnabled';
export const DEFAULT_HAPTICS_MIN_INTERVAL_MS = 24;

export const HAPTIC_PATTERNS = Object.freeze({
  tapLight: Object.freeze({
    cue: 'tap-light',
    native: 'light',
    vibrate: 8,
    visualDurationMs: 180,
    priority: 'normal',
  }),
  impactMedium: Object.freeze({
    cue: 'impact-medium',
    native: 'medium',
    vibrate: 16,
    visualDurationMs: 220,
    priority: 'normal',
  }),
  selectionTick: Object.freeze({
    cue: 'selection-tick',
    native: 'selection',
    vibrate: 6,
    visualDurationMs: 150,
    priority: 'normal',
  }),
  dragStart: Object.freeze({
    cue: 'drag-start',
    native: 'rigid',
    vibrate: Object.freeze([12, 18, 10]),
    visualDurationMs: 260,
    priority: 'high',
  }),
  appSwitchStart: Object.freeze({
    cue: 'app-switch-start',
    native: 'medium',
    vibrate: 18,
    visualDurationMs: 240,
    priority: 'high',
  }),
  appSwitchStep: Object.freeze({
    cue: 'app-switch-step',
    native: 'selection',
    vibrate: 8,
    visualDurationMs: 140,
    priority: 'normal',
  }),
  edgeBump: Object.freeze({
    cue: 'edge-bump',
    native: 'soft',
    vibrate: Object.freeze([8, 16, 12]),
    visualDurationMs: 260,
    priority: 'high',
  }),
  hostSwitch: Object.freeze({
    cue: 'host-switch',
    native: 'success',
    vibrate: Object.freeze([10, 24, 14]),
    visualDurationMs: 420,
    priority: 'high',
  }),
  voiceStart: Object.freeze({
    cue: 'voice-start',
    native: 'medium',
    vibrate: Object.freeze([12, 20, 10]),
    visualDurationMs: 260,
    priority: 'high',
  }),
  voiceCommit: Object.freeze({
    cue: 'voice-commit',
    native: 'success',
    vibrate: Object.freeze([10, 18, 16]),
    visualDurationMs: 300,
    priority: 'high',
  }),
});

export function readHapticsPref(storage) {
  try {
    const raw = storage?.getItem?.(HAPTICS_PREF_KEY);
    if (raw === '0' || raw === 'false') return false;
    if (raw === '1' || raw === 'true') return true;
    return true;
  } catch {
    return true;
  }
}

export function writeHapticsPref(storage, enabled) {
  try {
    if (!storage?.setItem) return false;
    storage.setItem(HAPTICS_PREF_KEY, enabled ? '1' : '0');
    return true;
  } catch {
    return false;
  }
}

function invokeNativeBridge(bridge, pattern) {
  if (!bridge) return false;
  try {
    if (typeof bridge === 'function') {
      bridge(pattern.cue, pattern.native);
      return true;
    }
    if (typeof bridge.trigger === 'function') {
      bridge.trigger(pattern.cue, pattern.native);
      return true;
    }
    if (typeof bridge.impact === 'function') {
      bridge.impact(pattern.native);
      return true;
    }
  } catch {
    // Fall back safely if native host bridge throws.
  }
  return false;
}

function invokeVibrate(vibrateFn, pattern) {
  if (typeof vibrateFn !== 'function') return false;
  try {
    const payload = Array.isArray(pattern.vibrate) ? pattern.vibrate.slice() : pattern.vibrate;
    const result = vibrateFn(payload);
    return result !== false;
  } catch {
    return false;
  }
}

/**
 * Unified haptic + visual cue controller.
 * Priority:
 * 1. Native host bridge (window.mypelessNativeHaptic) when embedded in a native shell.
 * 2. navigator.vibrate(pattern) on supporting mobile browsers.
 * 3. Always emits onVisualCue(detail) so iOS Safari and non-vibrating devices still
 *    deliver crisp CSS visual feedback without inline styles.
 */
export function createHapticsController({
  enabled,
  storage = null,
  getNativeBridge = () => globalThis.window?.mypelessNativeHaptic ?? null,
  vibrate = pattern => (typeof globalThis.navigator?.vibrate === 'function'
    ? globalThis.navigator.vibrate(pattern)
    : false),
  onVisualCue = () => {},
  minIntervalMs = DEFAULT_HAPTICS_MIN_INTERVAL_MS,
  now = () => Date.now(),
} = {}) {
  let isEnabled = enabled === undefined ? readHapticsPref(storage) : Boolean(enabled);
  let lastTriggerAt = -Infinity;
  let lastCue = '';

  function trigger(name, meta = null) {
    const pattern = HAPTIC_PATTERNS[name];
    if (!pattern) {
      return { fired: false, channel: 'unknown', cue: '' };
    }
    if (!isEnabled) {
      return { fired: false, channel: 'disabled', cue: pattern.cue };
    }

    const currentTime = now();
    if (
      pattern.priority !== 'high'
      && lastCue === pattern.cue
      && Number.isFinite(minIntervalMs)
      && minIntervalMs > 0
      && (currentTime - lastTriggerAt) < minIntervalMs
    ) {
      return { fired: false, channel: 'throttled', cue: pattern.cue };
    }
    lastTriggerAt = currentTime;
    lastCue = pattern.cue;

    let channel = 'visual-only';
    const bridge = typeof getNativeBridge === 'function' ? getNativeBridge() : null;
    if (invokeNativeBridge(bridge, pattern)) {
      channel = 'native';
    } else if (invokeVibrate(vibrate, pattern)) {
      channel = 'vibrate';
    }

    try {
      onVisualCue({
        name,
        cue: pattern.cue,
        native: pattern.native,
        durationMs: pattern.visualDurationMs,
        channel,
        meta,
      });
    } catch {
      // Never let visual cue handlers break gesture processing.
    }

    return {
      fired: true,
      channel,
      cue: pattern.cue,
      durationMs: pattern.visualDurationMs,
    };
  }

  return {
    isEnabled() {
      return isEnabled;
    },

    setEnabled(next, { persist = true } = {}) {
      isEnabled = Boolean(next);
      if (persist && storage) {
        writeHapticsPref(storage, isEnabled);
      }
      return isEnabled;
    },

    trigger,
    tapLight: meta => trigger('tapLight', meta),
    impactMedium: meta => trigger('impactMedium', meta),
    selectionTick: meta => trigger('selectionTick', meta),
    dragStart: meta => trigger('dragStart', meta),
    appSwitchStart: meta => trigger('appSwitchStart', meta),
    appSwitchStep: meta => trigger('appSwitchStep', meta),
    edgeBump: meta => trigger('edgeBump', meta),
    hostSwitch: meta => trigger('hostSwitch', meta),
    voiceStart: meta => trigger('voiceStart', meta),
    voiceCommit: meta => trigger('voiceCommit', meta),
  };
}
