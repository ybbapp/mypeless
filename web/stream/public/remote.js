import { sanitizeMetaLabel } from './caption.js';
import { clampSensitivity, DEFAULT_TRACKPAD_SENSITIVITY } from './trackpad.js';

export const NATURAL_SCROLL_KEY = 'mypeless.naturalScroll';
export const CARDINAL_DPAD_KEY = 'mypeless.cardinalDpad';
export const TRACKPAD_SENSITIVITY_KEY = 'mypeless.trackpadSensitivity';
export const REMOTE_TEXT_MAX_RUNES = 512;
export const REMOTE_APPS_MAX_ITEMS = 32;
export const MODIFIER_DOUBLE_TAP_MS = 350;
export const MODIFIER_KEEPALIVE_MS = 1500;
export const MODIFIER_IDLE_ONCE_MS = 8500;
export const MODIFIER_IDLE_LOCKED_MS = 25500;
export const COMPOSITION_DEDUP_MS = 80;

export const REMOTE_MODIFIERS = Object.freeze(['cmd', 'opt', 'ctrl', 'shift']);
const MODIFIER_SET = new Set(REMOTE_MODIFIERS);

export const REMOTE_SPECIAL_KEYS = Object.freeze([
  'enter',
  'backspace',
  'delete',
  'escape',
  'tab',
  'space',
  'up',
  'down',
  'left',
  'right',
  'home',
  'end',
  'pageup',
  'pagedown',
]);

export const REMOTE_ANSI_KEYS = Object.freeze([
  ...'abcdefghijklmnopqrstuvwxyz'.split(''),
  ...'0123456789'.split(''),
  '-', '=', '[', ']', '\\', ';', "'", ',', '.', '/', '`',
]);

const ALLOWED_KEY_SET = new Set([...REMOTE_SPECIAL_KEYS, ...REMOTE_ANSI_KEYS]);
const DICTATION_ACTIONS = new Set(['start', 'stop', 'cancel', 'skip-polish']);
const MEDIA_ACTIONS = new Set(['play-pause', 'vol-up', 'vol-down', 'mute']);
const MOUSE_BUTTONS = new Set(['left', 'right']);
const APP_SWITCH_ACTIONS = new Set(['begin', 'step', 'keepalive', 'commit', 'cancel']);
const APP_SWITCH_STATES = new Set(['started', 'ended', 'error']);

export const APP_SWITCH_KEEPALIVE_MS = 250;
export const APP_SWITCH_STEP_COALESCE_MS = 24;
export const APP_SWITCH_MAX_DELTA = 16;
export const APP_SWITCH_MAX_ID = 0xFFFFFFFF;

const BROWSER_KEY_MAP = Object.freeze({
  Enter: 'enter',
  Backspace: 'backspace',
  Delete: 'delete',
  Escape: 'escape',
  Esc: 'escape',
  Tab: 'tab',
  ' ': 'space',
  Spacebar: 'space',
  ArrowUp: 'up',
  ArrowDown: 'down',
  ArrowLeft: 'left',
  ArrowRight: 'right',
  Home: 'home',
  End: 'end',
  PageUp: 'pageup',
  PageDown: 'pagedown',
});

export function readNaturalScrollPref(storage) {
  try {
    const raw = storage?.getItem?.(NATURAL_SCROLL_KEY);
    if (raw === '0' || raw === 'false') return false;
    if (raw === '1' || raw === 'true') return true;
    return true;
  } catch {
    return true;
  }
}

export function writeNaturalScrollPref(storage, enabled) {
  try {
    if (!storage?.setItem) return false;
    storage.setItem(NATURAL_SCROLL_KEY, enabled ? '1' : '0');
    return true;
  } catch {
    return false;
  }
}

export function readCardinalDpadPref(storage) {
  try {
    const raw = storage?.getItem?.(CARDINAL_DPAD_KEY);
    if (raw === '1' || raw === 'true') return true;
    return false;
  } catch {
    return false;
  }
}

export function writeCardinalDpadPref(storage, enabled) {
  try {
    if (!storage?.setItem) return false;
    storage.setItem(CARDINAL_DPAD_KEY, enabled ? '1' : '0');
    return true;
  } catch {
    return false;
  }
}

export function readTrackpadSensitivityPref(storage) {
  try {
    const raw = storage?.getItem?.(TRACKPAD_SENSITIVITY_KEY);
    if (raw === null || raw === undefined || raw === '') return DEFAULT_TRACKPAD_SENSITIVITY;
    return clampSensitivity(Number(raw));
  } catch {
    return DEFAULT_TRACKPAD_SENSITIVITY;
  }
}

export function writeTrackpadSensitivityPref(storage, value) {
  try {
    if (!storage?.setItem) return false;
    storage.setItem(TRACKPAD_SENSITIVITY_KEY, String(clampSensitivity(value)));
    return true;
  } catch {
    return false;
  }
}

export function isValidRemoteKey(key) {
  return typeof key === 'string' && ALLOWED_KEY_SET.has(key);
}

export function normalizeKeyName(rawKey) {
  if (typeof rawKey !== 'string' || rawKey.length === 0) return null;
  if (Object.hasOwn(BROWSER_KEY_MAP, rawKey)) {
    return BROWSER_KEY_MAP[rawKey];
  }
  const lower = rawKey.toLowerCase();
  if (ALLOWED_KEY_SET.has(lower)) {
    return lower;
  }
  return null;
}

export function normalizeModifiers(modifiers) {
  if (!Array.isArray(modifiers)) return [];
  const present = new Set();
  for (const mod of modifiers) {
    if (typeof mod === 'string' && MODIFIER_SET.has(mod)) {
      present.add(mod);
    }
  }
  return REMOTE_MODIFIERS.filter(mod => present.has(mod));
}

export function splitTextIntoRuneChunks(text, maxRunes = REMOTE_TEXT_MAX_RUNES) {
  if (typeof text !== 'string' || text.length === 0) return [];
  const cleaned = text.replace(/\u0000/g, '');
  if (!cleaned) return [];
  const limit = Number.isFinite(maxRunes) && maxRunes >= 1 ? Math.trunc(maxRunes) : REMOTE_TEXT_MAX_RUNES;
  const runes = Array.from(cleaned);
  const chunks = [];
  for (let i = 0; i < runes.length; i += limit) {
    chunks.push(runes.slice(i, i + limit).join(''));
  }
  return chunks;
}

export function buildMouseClickMessage(button = 'left', count = 1) {
  if (!MOUSE_BUTTONS.has(button)) return null;
  const normalizedCount = count === 2 ? 2 : 1;
  return { type: 'mouse-click', button, count: normalizedCount };
}

export function buildMouseButtonMessage(action, button = 'left') {
  if (action !== 'mouse-down' && action !== 'mouse-up') return null;
  if (!MOUSE_BUTTONS.has(button)) return null;
  return { type: action, button };
}

export function buildKeyMessage(rawKey, modifiers = []) {
  const key = normalizeKeyName(rawKey);
  if (!key) return null;
  return {
    type: 'key',
    key,
    modifiers: normalizeModifiers(modifiers),
  };
}

export function buildModifiersMessage(modifiers = [], options = {}) {
  const normalized = normalizeModifiers(modifiers);
  const message = {
    type: 'modifiers',
    modifiers: normalized,
  };
  if (normalized.length > 0 && options && typeof options === 'object') {
    if (options.mode === 'once' || options.mode === 'locked') {
      message.mode = options.mode;
    }
    if (options.lease === true) {
      message.lease = true;
    }
  }
  return message;
}

export function buildModifiersKeepaliveMessage() {
  return { type: 'modifiers-keepalive' };
}

export function parseModifiersStateMessage(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  if (raw.type !== 'modifiers-state') return null;
  return {
    type: 'modifiers-state',
    modifiers: normalizeModifiers(raw.modifiers),
  };
}

export function buildTextMessages(text) {
  return splitTextIntoRuneChunks(text, REMOTE_TEXT_MAX_RUNES).map(chunk => ({
    type: 'text',
    text: chunk,
  }));
}

export function buildDictationMessage(action) {
  if (!DICTATION_ACTIONS.has(action)) return null;
  return { type: 'dictation', action };
}

export function buildActivateAppMessage(pid, bundleId) {
  if (!Number.isInteger(pid) || pid < 1) return null;
  if (typeof bundleId !== 'string' || !bundleId.trim()) return null;
  return { type: 'activate-app', pid, bundleId: bundleId.trim() };
}

export function buildMediaMessage(action) {
  if (!MEDIA_ACTIONS.has(action)) return null;
  return { type: 'media', action };
}

export function buildAppSwitchMessage({ id, seq, action, delta } = {}) {
  if (!Number.isInteger(id) || id < 1 || id > APP_SWITCH_MAX_ID) return null;
  if (!Number.isInteger(seq) || seq < 1 || seq > APP_SWITCH_MAX_ID) return null;
  if (!APP_SWITCH_ACTIONS.has(action)) return null;
  if (action === 'step') {
    if (!Number.isInteger(delta) || delta === 0 || Math.abs(delta) > APP_SWITCH_MAX_DELTA) {
      return null;
    }
    return { type: 'app-switch', id, seq, action, delta };
  }
  return { type: 'app-switch', id, seq, action };
}

export function parseAppSwitchStateMessage(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  if (raw.type !== 'app-switch-state') return null;
  if (typeof raw.id !== 'number' || !Number.isInteger(raw.id) || raw.id < 1 || raw.id > APP_SWITCH_MAX_ID) {
    return null;
  }
  if (!APP_SWITCH_STATES.has(raw.state)) return null;
  const reason = typeof raw.reason === 'string' ? sanitizeMetaLabel(raw.reason, 64) : '';
  return reason
    ? { type: 'app-switch-state', id: raw.id, state: raw.state, reason }
    : { type: 'app-switch-state', id: raw.id, state: raw.state };
}

export function createRemoteAppSwitchController({
  sendControl = () => false,
  isSystemEnabled = () => false,
  keepaliveMs = APP_SWITCH_KEEPALIVE_MS,
  stepCoalesceMs = APP_SWITCH_STEP_COALESCE_MS,
  maxDelta = APP_SWITCH_MAX_DELTA,
  scheduleTimer = (fn, ms) => setTimeout(fn, ms),
  clearTimer = id => clearTimeout(id),
  scheduleInterval = (fn, ms) => setInterval(fn, ms),
  clearIntervalFn = id => clearInterval(id),
  onStateChange = () => {},
  onServerError = () => {},
} = {}) {
  const safeKeepaliveMs = Number.isFinite(keepaliveMs) && keepaliveMs > 0
    ? Math.trunc(keepaliveMs)
    : APP_SWITCH_KEEPALIVE_MS;
  const safeCoalesceMs = Number.isFinite(stepCoalesceMs) && stepCoalesceMs >= 0
    ? Math.trunc(stepCoalesceMs)
    : APP_SWITCH_STEP_COALESCE_MS;
  const safeMaxDelta = Number.isInteger(maxDelta) && maxDelta >= 1 && maxDelta <= APP_SWITCH_MAX_DELTA
    ? maxDelta
    : APP_SWITCH_MAX_DELTA;

  let nextId = 0;
  let active = null; // { id, seq, serverState, pendingDelta, totalSteps, lastDir, cancelArmed }
  let keepaliveTimer = null;
  let stepTimer = null;

  function clearTimers() {
    if (keepaliveTimer !== null) {
      clearIntervalFn(keepaliveTimer);
      keepaliveTimer = null;
    }
    if (stepTimer !== null) {
      clearTimer(stepTimer);
      stepTimer = null;
    }
  }

  function getSnapshot() {
    if (!active) {
      return {
        active: false,
        id: 0,
        serverState: 'idle',
        totalSteps: 0,
        lastDir: 0,
        cancelArmed: false,
      };
    }
    return {
      active: true,
      id: active.id,
      serverState: active.serverState,
      totalSteps: active.totalSteps,
      lastDir: active.lastDir,
      cancelArmed: active.cancelArmed,
    };
  }

  function emitState() {
    onStateChange(getSnapshot());
  }

  function flushPendingStep({ allowAbort = true } = {}) {
    if (stepTimer !== null) {
      clearTimer(stepTimer);
      stepTimer = null;
    }
    if (!active || active.pendingDelta === 0) return true;
    let remaining = active.pendingDelta;
    active.pendingDelta = 0;
    while (remaining !== 0) {
      const sign = remaining > 0 ? 1 : -1;
      const chunk = sign * Math.min(Math.abs(remaining), safeMaxDelta);
      remaining -= chunk;
      active.seq += 1;
      const msg = buildAppSwitchMessage({
        id: active.id,
        seq: active.seq,
        action: 'step',
        delta: chunk,
      });
      if (!msg || !sendControl(msg)) {
        if (allowAbort) {
          clearTimers();
          active = null;
          emitState();
        }
        return false;
      }
    }
    return true;
  }

  function armKeepalive() {
    clearTimers();
    keepaliveTimer = scheduleInterval(() => {
      if (!active) {
        clearTimers();
        return;
      }
      active.seq += 1;
      const msg = buildAppSwitchMessage({
        id: active.id,
        seq: active.seq,
        action: 'keepalive',
      });
      if (!msg || !sendControl(msg)) {
        clearTimers();
        active = null;
        emitState();
      }
    }, safeKeepaliveMs);
  }

  function cancel({ send = true } = {}) {
    if (!active) return false;
    const current = active;
    clearTimers();
    active = null;
    if (send) {
      current.seq += 1;
      const msg = buildAppSwitchMessage({
        id: current.id,
        seq: current.seq,
        action: 'cancel',
      });
      if (msg) {
        sendControl(msg);
      }
    }
    emitState();
    return true;
  }

  return {
    begin() {
      if (!isSystemEnabled()) {
        return { started: false, mode: 'fallback', id: 0 };
      }
      if (active) {
        cancel({ send: true });
      }
      const id = nextId >= APP_SWITCH_MAX_ID ? 1 : nextId + 1;
      nextId = id;
      const msg = buildAppSwitchMessage({ id, seq: 1, action: 'begin' });
      if (!msg || !sendControl(msg)) {
        return { started: false, mode: 'error', id: 0 };
      }
      active = {
        id,
        seq: 1,
        serverState: 'pending',
        pendingDelta: 0,
        totalSteps: 0,
        lastDir: 0,
        cancelArmed: false,
      };
      armKeepalive();
      emitState();
      return { started: true, mode: 'system', id };
    },

    step(delta) {
      if (!active || !Number.isInteger(delta) || delta === 0) return false;
      active.totalSteps += delta;
      active.lastDir = delta > 0 ? 1 : -1;
      active.pendingDelta += delta;
      if (safeCoalesceMs === 0) {
        const ok = flushPendingStep();
        if (ok) emitState();
        return ok;
      }
      if (stepTimer === null) {
        stepTimer = scheduleTimer(() => {
          stepTimer = null;
          flushPendingStep();
        }, safeCoalesceMs);
      }
      emitState();
      return true;
    },

    setCancelArmed(armed) {
      if (!active) return false;
      const next = Boolean(armed);
      if (active.cancelArmed === next) return false;
      active.cancelArmed = next;
      emitState();
      return true;
    },

    commit() {
      if (!active) return false;
      if (keepaliveTimer !== null) {
        clearIntervalFn(keepaliveTimer);
        keepaliveTimer = null;
      }
      const flushed = flushPendingStep({ allowAbort: true });
      if (!flushed || !active) return false;
      const current = active;
      clearTimers();
      active = null;
      current.seq += 1;
      const msg = buildAppSwitchMessage({
        id: current.id,
        seq: current.seq,
        action: 'commit',
      });
      const sent = Boolean(msg && sendControl(msg));
      emitState();
      return sent;
    },

    cancel,

    handleStateMessage(raw) {
      const parsed = parseAppSwitchStateMessage(raw);
      if (!parsed) return false;
      if (!active || parsed.id !== active.id) return false;
      if (parsed.state === 'started') {
        active.serverState = 'started';
        emitState();
        return true;
      }
      if (parsed.state === 'ended') {
        clearTimers();
        active = null;
        emitState();
        return true;
      }
      if (parsed.state === 'error') {
        clearTimers();
        active = null;
        emitState();
        onServerError(parsed);
        return true;
      }
      return false;
    },

    resetChannel() {
      cancel({ send: false });
      nextId = 0;
    },

    isActive() {
      return Boolean(active);
    },

    getSnapshot,
  };
}

export function parseRemoteStateMessage(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  if (raw.type !== 'remote-state') return null;
  return {
    type: 'remote-state',
    enabled: Boolean(raw.enabled),
    accessibility: Boolean(raw.accessibility),
    appSwitcher: raw.appSwitcher === true,
  };
}

export function parseRemoteErrorMessage(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  if (raw.type !== 'remote-error') return null;
  if (raw.code !== 'disabled' && raw.code !== 'permission_required') return null;
  return {
    type: 'remote-error',
    code: raw.code,
  };
}

export function parseAppsMessage(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  if (raw.type !== 'apps' || !Array.isArray(raw.items)) return null;
  const items = [];
  for (const item of raw.items) {
    if (!item || typeof item !== 'object' || Array.isArray(item)) continue;
    const pid = typeof item.pid === 'boolean' ? Number.NaN : Number(item.pid);
    if (!Number.isInteger(pid) || pid < 1) continue;
    const bundleId = sanitizeMetaLabel(item.bundleId, 200);
    if (!bundleId) continue;
    const name = sanitizeMetaLabel(item.name, 64) || bundleId;
    items.push({
      pid,
      bundleId,
      name,
      active: Boolean(item.active),
    });
    if (items.length >= REMOTE_APPS_MAX_ITEMS) break;
  }
  return items;
}

export function deriveRemoteBanner({
  enabled = true,
  accessibility = true,
  errorCode = null,
} = {}) {
  if (!enabled || errorCode === 'disabled') {
    return {
      visible: true,
      tone: 'disabled',
      text: '电脑端已关闭手机遥控',
    };
  }
  if (!accessibility || errorCode === 'permission_required') {
    return {
      visible: true,
      tone: 'permission',
      text: '请在电脑系统设置授予辅助功能权限',
    };
  }
  return {
    visible: false,
    tone: 'none',
    text: '',
  };
}

/**
 * Manages single-tap ('once') and double-tap ('locked') modifier states.
 */
export function createModifierController({ doubleTapMs = MODIFIER_DOUBLE_TAP_MS } = {}) {
  const states = { cmd: 'off', opt: 'off', ctrl: 'off', shift: 'off' };
  const lastTapAt = { cmd: -Infinity, opt: -Infinity, ctrl: -Infinity, shift: -Infinity };

  return {
    tap(mod, now = Date.now()) {
      if (!MODIFIER_SET.has(mod)) return 'off';
      const current = states[mod];
      if (current === 'off') {
        states[mod] = 'once';
        lastTapAt[mod] = now;
      } else if (current === 'once') {
        if (now - lastTapAt[mod] <= doubleTapMs) {
          states[mod] = 'locked';
        } else {
          states[mod] = 'off';
        }
      } else {
        states[mod] = 'off';
      }
      return states[mod];
    },

    getActiveModifiers() {
      return REMOTE_MODIFIERS.filter(mod => states[mod] !== 'off');
    },

    hasAnyModifier() {
      return REMOTE_MODIFIERS.some(mod => states[mod] !== 'off');
    },

    getMode() {
      let hasOnce = false;
      for (const mod of REMOTE_MODIFIERS) {
        if (states[mod] === 'locked') return 'locked';
        if (states[mod] === 'once') hasOnce = true;
      }
      return hasOnce ? 'once' : '';
    },

    consumeOnce() {
      let changed = false;
      for (const mod of REMOTE_MODIFIERS) {
        if (states[mod] === 'once') {
          states[mod] = 'off';
          changed = true;
        }
      }
      return changed;
    },

    clearAll() {
      for (const mod of REMOTE_MODIFIERS) {
        states[mod] = 'off';
        lastTapAt[mod] = -Infinity;
      }
    },

    reconcile(remoteModifiers) {
      const remoteSet = new Set(normalizeModifiers(remoteModifiers));
      let changed = false;
      for (const mod of REMOTE_MODIFIERS) {
        if (!remoteSet.has(mod)) {
          if (states[mod] !== 'off') {
            states[mod] = 'off';
            lastTapAt[mod] = -Infinity;
            changed = true;
          }
        } else if (states[mod] === 'off') {
          states[mod] = 'locked';
          changed = true;
        }
      }
      return changed;
    },

    restore(savedStates) {
      if (!savedStates || typeof savedStates !== 'object') return;
      for (const mod of REMOTE_MODIFIERS) {
        const next = savedStates[mod];
        states[mod] = next === 'once' || next === 'locked' ? next : 'off';
        if (states[mod] === 'off') {
          lastTapAt[mod] = -Infinity;
        }
      }
    },

    getStates() {
      return { ...states };
    },
  };
}

/**
 * Handles IME composition, modifier-assisted ANSI key combos, and special keydown mapping
 * for the fallback virtual keyboard input.
 */
export function createVirtualKeyboardController({
  modifiers = createModifierController(),
  onSend = () => {},
  compositionDedupMs = COMPOSITION_DEDUP_MS,
} = {}) {
  let isComposing = false;
  let lastHandledBackspaceAt = -Infinity;
  let lastCompositionText = '';
  let lastCompositionAt = -Infinity;

  function clearCompositionDedup() {
    lastCompositionText = '';
    lastCompositionAt = -Infinity;
  }

  function sendKeyWithActiveModifiers(keyName) {
    const msg = buildKeyMessage(keyName, modifiers.getActiveModifiers());
    if (!msg) return false;
    onSend(msg);
    modifiers.consumeOnce();
    return true;
  }

  function sendTextAndConsumeModifiers(text) {
    const messages = buildTextMessages(text);
    if (!messages.length) return false;
    for (const msg of messages) {
      onSend(msg);
    }
    modifiers.consumeOnce();
    return true;
  }

  return {
    isComposing() {
      return isComposing;
    },

    handleCompositionStart() {
      isComposing = true;
      clearCompositionDedup();
    },

    handleCompositionEnd(data = '', now = Date.now()) {
      isComposing = false;
      const text = typeof data === 'string' ? data : '';
      const sent = sendTextAndConsumeModifiers(text);
      if (sent) {
        lastCompositionText = text;
        lastCompositionAt = now;
      } else {
        clearCompositionDedup();
      }
      return { clearInput: true, sent };
    },

    handleInput({ data = '', inputType = '', isComposing: eventComposing = false } = {}, now = Date.now()) {
      if (isComposing || eventComposing) {
        return { clearInput: false, sent: false };
      }

      if (inputType === 'insertFromComposition') {
        return { clearInput: true, sent: false };
      }

      if (inputType === 'deleteContentBackward') {
        clearCompositionDedup();
        if (now - lastHandledBackspaceAt > 40) {
          sendKeyWithActiveModifiers('backspace');
        }
        return { clearInput: true, sent: true };
      }

      if (typeof data !== 'string' || data.length === 0) {
        return { clearInput: true, sent: false };
      }

      if (
        lastCompositionText
        && data === lastCompositionText
        && now - lastCompositionAt <= compositionDedupMs
      ) {
        clearCompositionDedup();
        return { clearInput: true, sent: false };
      }
      clearCompositionDedup();

      if (modifiers.hasAnyModifier() && Array.from(data).length === 1) {
        const normalized = normalizeKeyName(data);
        if (normalized) {
          const sent = sendKeyWithActiveModifiers(normalized);
          return { clearInput: true, sent };
        }
      }

      const sent = sendTextAndConsumeModifiers(data);
      return { clearInput: true, sent };
    },

    handleKeyDown({ key = '', isComposing: eventComposing = false, keyCode = 0 } = {}, now = Date.now()) {
      if (isComposing || eventComposing || keyCode === 229) {
        return { preventDefault: false, clearInput: false, sent: false };
      }

      if (Object.hasOwn(BROWSER_KEY_MAP, key)) {
        const mapped = BROWSER_KEY_MAP[key];
        if (mapped === 'space' && !modifiers.hasAnyModifier()) {
          // Let plain space flow through normal input/composition unless a modifier is armed.
          return { preventDefault: false, clearInput: false, sent: false };
        }
        clearCompositionDedup();
        if (mapped === 'backspace') {
          lastHandledBackspaceAt = now;
        }
        const sent = sendKeyWithActiveModifiers(mapped);
        return { preventDefault: true, clearInput: true, sent };
      }

      return { preventDefault: false, clearInput: false, sent: false };
    },

    reset() {
      isComposing = false;
      lastHandledBackspaceAt = -Infinity;
      clearCompositionDedup();
      modifiers.clearAll();
    },
  };
}

export function deriveDictationControls({
  captionPhase = 'idle',
  canSkipPolish,
} = {}) {
  const showCaptionSkipPolish = canSkipPolish === true
    || (captionPhase === 'polishing' && canSkipPolish !== false);

  if (captionPhase === 'listening') {
    return {
      primary: { label: '停止', action: 'stop', tone: 'recording', disabled: false },
      showCancel: true,
      showCaptionSkipPolish,
    };
  }
  if (captionPhase === 'transcribing') {
    return {
      primary: { label: '转写中…', action: null, tone: 'busy', disabled: true },
      showCancel: true,
      showCaptionSkipPolish,
    };
  }
  if (captionPhase === 'polishing') {
    if (!showCaptionSkipPolish) {
      return {
        primary: { label: '润色中…', action: null, tone: 'busy', disabled: true },
        showCancel: true,
        showCaptionSkipPolish: false,
      };
    }
    return {
      primary: { label: '跳过润色', action: 'skip-polish', tone: 'ai', disabled: false },
      showCancel: true,
      showCaptionSkipPolish: true,
    };
  }
  if (captionPhase === 'injecting') {
    return {
      primary: { label: '输入中…', action: null, tone: 'busy', disabled: true },
      showCancel: false,
      showCaptionSkipPolish,
    };
  }
  return {
    primary: { label: '语音输入', action: 'start', tone: 'idle', disabled: false },
    showCancel: false,
    showCaptionSkipPolish,
  };
}

export function evaluateDictationClick({
  action = '',
  remoteEnabled = true,
  remoteErrorCode = null,
  controlReady = false,
  muted = false,
} = {}) {
  const message = buildDictationMessage(action);
  if (!message) {
    return { allowed: false, shouldUnmute: false, message: null, notice: '' };
  }
  if (!remoteEnabled || remoteErrorCode === 'disabled') {
    return {
      allowed: false,
      shouldUnmute: false,
      message: null,
      notice: '电脑端已关闭手机遥控',
    };
  }
  if (!controlReady) {
    return {
      allowed: false,
      shouldUnmute: false,
      message: null,
      notice: '控制通道未就绪，请稍候重试',
    };
  }
  return {
    allowed: true,
    shouldUnmute: action === 'start' && Boolean(muted),
    message,
    notice: '',
  };
}

export function isPeerHealthy(peer) {
  if (!peer) return false;
  if (peer.pcm?.readyState !== 'open') return false;
  if (peer.inputBroken || peer.input?.readyState === 'closed' || peer.input?.readyState === 'closing') {
    return false;
  }
  return peer.pc?.connectionState === 'connected';
}
