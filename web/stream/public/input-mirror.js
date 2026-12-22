import { sanitizeMetaLabel } from './caption.js';

export const INPUT_MIRROR_DEFAULT_DEBOUNCE_MS = 90;
export const INPUT_MIRROR_ECHO_GRACE_MS = 450;
export const INPUT_MIRROR_MAX_TEXT_LEN = 32768;
export const INPUT_MIRROR_MAX_APP_NAME_LEN = 64;
export const INPUT_MIRROR_MAX_BUNDLE_ID_LEN = 128;
export const INPUT_MIRROR_SECURE_NOTICE = '密码输入框已受保护，不显示明文';

const SAFE_BUNDLE_ID_RE = /^[A-Za-z0-9][A-Za-z0-9._-]*$/;

function sanitizeBundleId(value) {
  if (typeof value !== 'string') return '';
  const trimmed = value.trim();
  if (!trimmed || trimmed.length > INPUT_MIRROR_MAX_BUNDLE_ID_LEN) return '';
  if (!SAFE_BUNDLE_ID_RE.test(trimmed)) return '';
  return trimmed;
}

function sanitizeMirrorText(value) {
  if (typeof value !== 'string') return { text: '', truncated: false };
  const cleaned = value.replace(/\u0000/g, '');
  if (cleaned.length <= INPUT_MIRROR_MAX_TEXT_LEN) {
    return { text: cleaned, truncated: false };
  }
  return {
    text: cleaned.slice(0, INPUT_MIRROR_MAX_TEXT_LEN),
    truncated: true,
  };
}

function parseNonNegativeInt(value, fallback = 0) {
  if (typeof value === 'boolean' || value === null || value === undefined || value === '') {
    return fallback;
  }
  const num = Number(value);
  if (!Number.isFinite(num) || !Number.isInteger(num) || num < 0) {
    return fallback;
  }
  return num;
}

export function clampInputSelection(selStart, selEnd, textLen) {
  const safeLen = Number.isInteger(textLen) && textLen >= 0 ? textLen : 0;

  const hasStart = typeof selStart === 'number' && Number.isFinite(selStart);
  const hasEnd = typeof selEnd === 'number' && Number.isFinite(selEnd);

  let start = hasStart ? Math.trunc(selStart) : safeLen;
  if (start < 0) start = 0;
  if (start > safeLen) start = safeLen;

  let end = hasEnd ? Math.trunc(selEnd) : start;
  if (end < 0) end = 0;
  if (end > safeLen) end = safeLen;

  if (end < start) {
    end = start;
  }

  return { selStart: start, selEnd: end };
}

export function parseInputMirrorState(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  if (raw.type !== 'input-mirror-state') return null;

  const active = Boolean(raw.active);
  const editable = raw.editable === undefined ? active : Boolean(raw.editable);
  const secure = Boolean(raw.secure);
  const appName = sanitizeMetaLabel(raw.appName, INPUT_MIRROR_MAX_APP_NAME_LEN);
  const bundleId = sanitizeBundleId(raw.bundleId);
  const revision = parseNonNegativeInt(raw.revision, 0);

  if (secure) {
    return {
      type: 'input-mirror-state',
      active,
      editable,
      secure: true,
      text: '',
      selStart: 0,
      selEnd: 0,
      appName,
      bundleId,
      truncated: false,
      revision,
    };
  }

  const sanitized = sanitizeMirrorText(raw.text);
  const { selStart, selEnd } = clampInputSelection(
    raw.selStart,
    raw.selEnd,
    sanitized.text.length,
  );

  return {
    type: 'input-mirror-state',
    active,
    editable,
    secure: false,
    text: sanitized.text,
    selStart,
    selEnd,
    appName,
    bundleId,
    truncated: Boolean(raw.truncated) || sanitized.truncated,
    revision,
  };
}

export function buildInputMirrorEdit({
  text = '',
  selStart,
  selEnd,
  baseRev = 0,
} = {}) {
  if (typeof text !== 'string') return null;
  if (typeof baseRev === 'boolean' || !Number.isInteger(baseRev) || baseRev < 0) {
    return null;
  }
  const sanitized = sanitizeMirrorText(text);
  const clamped = clampInputSelection(selStart, selEnd, sanitized.text.length);
  return {
    type: 'input-mirror-edit',
    text: sanitized.text,
    selStart: clamped.selStart,
    selEnd: clamped.selEnd,
    baseRev,
  };
}

export function buildInputMirrorRequest() {
  return { type: 'input-mirror-request' };
}

function deriveMode(active, editable, secure) {
  if (active && secure) return 'secure';
  if (active && editable && !secure) return 'mirror';
  return 'fallback';
}

export function createInputMirrorController({
  onSendEdit = () => false,
  onStateChange = () => {},
  debounceMs = INPUT_MIRROR_DEFAULT_DEBOUNCE_MS,
  echoGraceMs = INPUT_MIRROR_ECHO_GRACE_MS,
  now = () => Date.now(),
  scheduleTimer = (fn, ms) => setTimeout(fn, ms),
  clearTimer = id => clearTimeout(id),
} = {}) {
  const safeDebounceMs = Number.isFinite(debounceMs) && debounceMs >= 0
    ? Math.trunc(debounceMs)
    : INPUT_MIRROR_DEFAULT_DEBOUNCE_MS;
  const safeEchoGraceMs = Number.isFinite(echoGraceMs) && echoGraceMs >= 0
    ? Math.trunc(echoGraceMs)
    : INPUT_MIRROR_ECHO_GRACE_MS;

  let active = false;
  let editable = false;
  let secure = false;
  let text = '';
  let selStart = 0;
  let selEnd = 0;
  let appName = '';
  let bundleId = '';
  let truncated = false;
  let revision = 0;

  let composing = false;
  let preCompositionText = '';
  let dirty = false;
  let debounceTimer = null;
  let pendingRemote = null;
  let lastSentEdit = null;

  function cancelDebounce() {
    if (debounceTimer !== null) {
      clearTimer(debounceTimer);
      debounceTimer = null;
    }
  }

  function getState() {
    const mode = deriveMode(active, editable, secure);
    const safeText = secure ? '' : text;
    const safeSelStart = secure ? 0 : selStart;
    const safeSelEnd = secure ? 0 : selEnd;
    return {
      mode,
      fallbackToComposer: mode === 'fallback',
      active,
      editable,
      secure,
      secureNotice: secure ? INPUT_MIRROR_SECURE_NOTICE : '',
      text: safeText,
      selStart: safeSelStart,
      selEnd: safeSelEnd,
      appName,
      bundleId,
      truncated: secure ? false : truncated,
      revision,
      composing,
      dirty,
      hasPendingRemote: pendingRemote !== null,
    };
  }

  function emit() {
    onStateChange(getState());
  }

  function applyParsedDirectly(parsed) {
    active = parsed.active;
    editable = parsed.editable;
    secure = parsed.secure;
    appName = parsed.appName;
    bundleId = parsed.bundleId;
    truncated = parsed.truncated;
    revision = parsed.revision;
    if (parsed.secure) {
      text = '';
      selStart = 0;
      selEnd = 0;
    } else {
      text = parsed.text;
      selStart = parsed.selStart;
      selEnd = parsed.selEnd;
    }
    dirty = false;
    pendingRemote = null;
  }

  function flush() {
    cancelDebounce();
    const mode = deriveMode(active, editable, secure);
    if (mode !== 'mirror' || composing || !dirty) {
      return { sent: false, message: null };
    }
    const message = buildInputMirrorEdit({
      text,
      selStart,
      selEnd,
      baseRev: revision,
    });
    if (!message) {
      return { sent: false, message: null };
    }
    const ok = onSendEdit(message) !== false;
    if (ok) {
      lastSentEdit = {
        text: message.text,
        selStart: message.selStart,
        selEnd: message.selEnd,
        baseRev: message.baseRev,
        sentAt: now(),
      };
    }
    return { sent: ok, message };
  }

  function scheduleDebouncedFlush() {
    cancelDebounce();
    if (safeDebounceMs === 0) {
      flush();
      return;
    }
    debounceTimer = scheduleTimer(() => {
      debounceTimer = null;
      flush();
    }, safeDebounceMs);
  }

  return {
    getState,

    requestSnapshot() {
      return buildInputMirrorRequest();
    },

    applyRemoteState(raw) {
      const parsed = parseInputMirrorState(raw);
      if (!parsed) return false;

      // Password field or non-mirrorable target ALWAYS transitions immediately for safety.
      if (parsed.secure || !parsed.active || !parsed.editable) {
        cancelDebounce();
        composing = false;
        preCompositionText = '';
        lastSentEdit = null;
        applyParsedDirectly(parsed);
        emit();
        return true;
      }

      // Context switch across different apps resets local pending draft cleanly.
      const appSwitched = Boolean(bundleId && parsed.bundleId && bundleId !== parsed.bundleId);
      if (appSwitched) {
        cancelDebounce();
        composing = false;
        preCompositionText = '';
        lastSentEdit = null;
        applyParsedDirectly(parsed);
        emit();
        return true;
      }

      // Never clobber local IME composition; queue remote snapshot for post-composition reconciliation.
      if (composing) {
        pendingRemote = parsed;
        emit();
        return true;
      }

      // User is actively typing (debounce timer armed): hold remote overwrite until local flush/ack.
      if (debounceTimer !== null) {
        pendingRemote = parsed;
        emit();
        return true;
      }

      // Exact echo/ack of our current local draft: advance revision without cursor jitter.
      if (
        dirty
        && parsed.text === text
        && parsed.selStart === selStart
        && parsed.selEnd === selEnd
      ) {
        active = parsed.active;
        editable = parsed.editable;
        secure = false;
        appName = parsed.appName;
        bundleId = parsed.bundleId;
        truncated = parsed.truncated;
        revision = Math.max(revision, parsed.revision);
        dirty = false;
        pendingRemote = null;
        emit();
        return true;
      }

      // Suppress stale in-flight desktop snapshot during echo grace window right after sending edit.
      if (
        dirty
        && lastSentEdit
        && (now() - lastSentEdit.sentAt) <= safeEchoGraceMs
        && parsed.revision <= lastSentEdit.baseRev
      ) {
        return true;
      }

      lastSentEdit = null;
      applyParsedDirectly(parsed);
      emit();
      return true;
    },

    handleLocalInput(payload = {}) {
      if (deriveMode(active, editable, secure) !== 'mirror') {
        return false;
      }
      const nextRawText = typeof payload.text === 'string'
        ? payload.text
        : (typeof payload.value === 'string' ? payload.value : null);
      if (nextRawText === null) return false;

      const sanitized = sanitizeMirrorText(nextRawText);
      const rawStart = payload.selStart ?? payload.selectionStart;
      const rawEnd = payload.selEnd ?? payload.selectionEnd;
      const clamped = clampInputSelection(rawStart, rawEnd, sanitized.text.length);

      text = sanitized.text;
      selStart = clamped.selStart;
      selEnd = clamped.selEnd;
      if (sanitized.truncated) {
        truncated = true;
      }

      if (composing || payload.isComposing === true) {
        if (!composing) {
          composing = true;
        }
        cancelDebounce();
        emit();
        return true;
      }

      dirty = true;
      scheduleDebouncedFlush();
      emit();
      return true;
    },

    handleSelectionChange(startOrPayload, maybeEnd) {
      if (deriveMode(active, editable, secure) !== 'mirror') {
        return false;
      }
      let rawStart;
      let rawEnd;
      if (startOrPayload && typeof startOrPayload === 'object') {
        rawStart = startOrPayload.selStart ?? startOrPayload.selectionStart;
        rawEnd = startOrPayload.selEnd ?? startOrPayload.selectionEnd;
      } else {
        rawStart = startOrPayload;
        rawEnd = maybeEnd;
      }
      const clamped = clampInputSelection(rawStart, rawEnd, text.length);
      if (clamped.selStart === selStart && clamped.selEnd === selEnd) {
        return false;
      }
      selStart = clamped.selStart;
      selEnd = clamped.selEnd;
      if (!composing) {
        dirty = true;
        scheduleDebouncedFlush();
      }
      emit();
      return true;
    },

    handleCompositionStart() {
      if (deriveMode(active, editable, secure) !== 'mirror') {
        return false;
      }
      if (!composing) {
        preCompositionText = text;
      }
      composing = true;
      cancelDebounce();
      emit();
      return true;
    },

    handleCompositionEnd(payload = {}) {
      if (!composing) return false;
      composing = false;

      if (deriveMode(active, editable, secure) !== 'mirror') {
        pendingRemote = null;
        preCompositionText = '';
        emit();
        return false;
      }

      const nextRawText = typeof payload.text === 'string'
        ? payload.text
        : (typeof payload.value === 'string' ? payload.value : null);

      if (nextRawText !== null) {
        const sanitized = sanitizeMirrorText(nextRawText);
        const rawStart = payload.selStart ?? payload.selectionStart;
        const rawEnd = payload.selEnd ?? payload.selectionEnd;
        const clamped = clampInputSelection(rawStart, rawEnd, sanitized.text.length);
        text = sanitized.text;
        selStart = clamped.selStart;
        selEnd = clamped.selEnd;
      }

      const localChanged = text !== preCompositionText;
      preCompositionText = '';

      if (!localChanged && pendingRemote) {
        const queued = pendingRemote;
        pendingRemote = null;
        applyParsedDirectly(queued);
        emit();
        return true;
      }

      if (pendingRemote) {
        revision = Math.max(revision, pendingRemote.revision);
        pendingRemote = null;
      }

      if (localChanged || dirty) {
        dirty = true;
        scheduleDebouncedFlush();
      }
      emit();
      return true;
    },

    flush,

    handleDisconnect() {
      cancelDebounce();
      active = false;
      editable = false;
      secure = false;
      text = '';
      selStart = 0;
      selEnd = 0;
      appName = '';
      bundleId = '';
      truncated = false;
      revision = 0;
      composing = false;
      preCompositionText = '';
      dirty = false;
      pendingRemote = null;
      lastSentEdit = null;
      emit();
    },
  };
}
