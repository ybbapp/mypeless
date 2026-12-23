import { sanitizeMetaLabel, splitGraphemes } from './caption.js';

export const CLIPBOARD_SYNC_MODES = Object.freeze(['smart', 'auto', 'manual', 'off']);
export const CLIPBOARD_MESSAGE_TYPES = Object.freeze([
  'clipboard-sync',
  'clipboard-offer',
  'clipboard-history',
]);
export const CLIPBOARD_PLATFORMS = Object.freeze([
  'macos',
  'ios',
  'ipados',
  'android',
  'web',
  'windows',
  'linux',
  'unknown',
]);

export const CLIPBOARD_DEFAULT_MAX_HISTORY = 10;
export const CLIPBOARD_MAX_HISTORY_LIMIT = 50;
export const CLIPBOARD_MAX_TEXT_LEN = 65536;
export const CLIPBOARD_MAX_PREVIEW_LEN = 160;
export const CLIPBOARD_MAX_ID_LEN = 64;
export const CLIPBOARD_MAX_ORIGIN_NAME_LEN = 64;
export const CLIPBOARD_HANDOFF_WINDOW_MS = 15000;
export const CLIPBOARD_HANDOFF_HINT = '检测到同账号 Apple 接力剪贴板可能同时生效，已启用去重保护';

const MODE_SET = new Set(CLIPBOARD_SYNC_MODES);
const MESSAGE_TYPE_SET = new Set(CLIPBOARD_MESSAGE_TYPES);
const PLATFORM_SET = new Set(CLIPBOARD_PLATFORMS);
const APPLE_PLATFORMS = new Set(['macos', 'ios', 'ipados']);
const SAFE_TOKEN_RE = /^[A-Za-z0-9][A-Za-z0-9._:-]*$/;
const SHA256_HEX_RE = /^[0-9a-f]{64}$/;

const SHA256_K = new Uint32Array([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
  0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
  0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
  0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
  0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
  0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
]);

const textEncoder = new TextEncoder();

function rotr(value, bits) {
  return (value >>> bits) | (value << (32 - bits));
}

export function sha256Hex(text) {
  const bytes = text instanceof Uint8Array ? text : textEncoder.encode(String(text ?? ''));
  const len = bytes.length;
  const totalLen = Math.ceil((len + 9) / 64) * 64;
  const padded = new Uint8Array(totalLen);
  padded.set(bytes);
  padded[len] = 0x80;

  const view = new DataView(padded.buffer);
  const bitLen = len * 8;
  view.setUint32(totalLen - 8, Math.floor(bitLen / 0x100000000), false);
  view.setUint32(totalLen - 4, bitLen >>> 0, false);

  let h0 = 0x6a09e667;
  let h1 = 0xbb67ae85;
  let h2 = 0x3c6ef372;
  let h3 = 0xa54ff53a;
  let h4 = 0x510e527f;
  let h5 = 0x9b05688c;
  let h6 = 0x1f83d9ab;
  let h7 = 0x5be0cd19;

  const w = new Uint32Array(64);

  for (let offset = 0; offset < totalLen; offset += 64) {
    for (let i = 0; i < 16; i += 1) {
      w[i] = view.getUint32(offset + i * 4, false);
    }
    for (let i = 16; i < 64; i += 1) {
      const s0 = rotr(w[i - 15], 7) ^ rotr(w[i - 15], 18) ^ (w[i - 15] >>> 3);
      const s1 = rotr(w[i - 2], 17) ^ rotr(w[i - 2], 19) ^ (w[i - 2] >>> 10);
      w[i] = (w[i - 16] + s0 + w[i - 7] + s1) >>> 0;
    }

    let a = h0;
    let b = h1;
    let c = h2;
    let d = h3;
    let e = h4;
    let f = h5;
    let g = h6;
    let h = h7;

    for (let i = 0; i < 64; i += 1) {
      const s1 = rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25);
      const ch = (e & f) ^ (~e & g);
      const temp1 = (h + s1 + ch + SHA256_K[i] + w[i]) >>> 0;
      const s0 = rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22);
      const maj = (a & b) ^ (a & c) ^ (b & c);
      const temp2 = (s0 + maj) >>> 0;

      h = g;
      g = f;
      f = e;
      e = (d + temp1) >>> 0;
      d = c;
      c = b;
      b = a;
      a = (temp1 + temp2) >>> 0;
    }

    h0 = (h0 + a) >>> 0;
    h1 = (h1 + b) >>> 0;
    h2 = (h2 + c) >>> 0;
    h3 = (h3 + d) >>> 0;
    h4 = (h4 + e) >>> 0;
    h5 = (h5 + f) >>> 0;
    h6 = (h6 + g) >>> 0;
    h7 = (h7 + h) >>> 0;
  }

  return [h0, h1, h2, h3, h4, h5, h6, h7]
    .map(n => n.toString(16).padStart(8, '0'))
    .join('');
}

function sanitizeToken(value, maxLen = CLIPBOARD_MAX_ID_LEN) {
  if (typeof value !== 'string') return '';
  const trimmed = value.trim();
  if (!trimmed || trimmed.length > maxLen) return '';
  if (!SAFE_TOKEN_RE.test(trimmed)) return '';
  return trimmed;
}

function sanitizeClipboardText(value) {
  if (typeof value !== 'string') return '';
  const cleaned = value.replace(/\u0000/g, '');
  if (cleaned.length <= CLIPBOARD_MAX_TEXT_LEN) return cleaned;
  return cleaned.slice(0, CLIPBOARD_MAX_TEXT_LEN);
}

function clampGraphemes(text, maxLen) {
  if (!text || text.length <= maxLen) return text;
  const graphemes = splitGraphemes(text);
  if (graphemes.length <= maxLen) return text;
  return graphemes.slice(0, maxLen).join('');
}

export function buildClipboardPreview(text, maxLen = CLIPBOARD_MAX_PREVIEW_LEN) {
  if (typeof text !== 'string') return '';
  const singleLine = sanitizeMetaLabel(text.replace(/\r?\n/g, ' '), maxLen * 2);
  return clampGraphemes(singleLine, maxLen);
}

function normalizeSha256(rawSha, text) {
  if (typeof rawSha === 'string') {
    const lower = rawSha.trim().toLowerCase();
    if (SHA256_HEX_RE.test(lower)) return lower;
  }
  if (text) return sha256Hex(text);
  return '';
}

function normalizeTimestampMs(value) {
  if (typeof value === 'boolean' || value === null || value === undefined || value === '') {
    return 0;
  }
  const num = Number(value);
  if (!Number.isFinite(num) || num < 0) return 0;
  return Math.trunc(num);
}

function normalizePlatform(value) {
  if (typeof value !== 'string') return 'unknown';
  const lower = value.trim().toLowerCase();
  return PLATFORM_SET.has(lower) ? lower : 'unknown';
}

function normalizeMode(value) {
  if (typeof value !== 'string') return '';
  const lower = value.trim().toLowerCase();
  return MODE_SET.has(lower) ? lower : '';
}

function normalizeEntry(raw, { requireText = false } = {}) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;

  const text = sanitizeClipboardText(raw.text);
  if (requireText && !text) return null;

  const previewSource = typeof raw.preview === 'string' && raw.preview.trim()
    ? raw.preview
    : text;
  const preview = buildClipboardPreview(previewSource, CLIPBOARD_MAX_PREVIEW_LEN);
  const sha256 = normalizeSha256(raw.sha256, text);

  if (!sha256 || (!text && !preview)) return null;

  const id = sanitizeToken(raw.id, CLIPBOARD_MAX_ID_LEN) || `clip_${sha256.slice(0, 12)}`;
  const originDeviceId = sanitizeToken(raw.originDeviceId, CLIPBOARD_MAX_ID_LEN);
  const originName = sanitizeMetaLabel(raw.originName, CLIPBOARD_MAX_ORIGIN_NAME_LEN);
  const originPlatform = normalizePlatform(raw.originPlatform);
  const createdAtMs = normalizeTimestampMs(raw.createdAtMs);
  const mode = normalizeMode(raw.mode);
  const autoWrite = raw.autoWrite === true;

  return {
    id,
    sha256,
    text,
    preview,
    originDeviceId,
    originName,
    originPlatform,
    createdAtMs,
    mode,
    autoWrite,
  };
}

export function parseClipboardSyncMessage(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  if (typeof raw.type !== 'string' || !MESSAGE_TYPE_SET.has(raw.type)) return null;

  if (raw.type === 'clipboard-history') {
    const rawItems = Array.isArray(raw.items) ? raw.items : [];
    const items = [];
    const seen = new Set();
    for (const item of rawItems) {
      const normalized = normalizeEntry(item, { requireText: false });
      if (!normalized || seen.has(normalized.sha256)) continue;
      seen.add(normalized.sha256);
      items.push(normalized);
      if (items.length >= CLIPBOARD_MAX_HISTORY_LIMIT) break;
    }
    return {
      type: 'clipboard-history',
      mode: normalizeMode(raw.mode),
      items,
    };
  }

  const entry = normalizeEntry(raw, { requireText: raw.type === 'clipboard-sync' });
  if (!entry) return null;

  return {
    type: raw.type,
    ...entry,
  };
}

export function buildClipboardSetModeMessage(mode) {
  const normalized = normalizeMode(mode);
  if (!normalized) return null;
  return {
    type: 'clipboard-set-mode',
    mode: normalized,
  };
}

export function buildClipboardPushMessage({
  text = '',
  originName = '',
  manual = false,
} = {}) {
  if (typeof text !== 'string') return null;
  const cleaned = sanitizeClipboardText(text);
  if (!cleaned) return null;
  return {
    type: 'clipboard-push',
    text: cleaned,
    sha256: sha256Hex(cleaned),
    originName: sanitizeMetaLabel(originName, CLIPBOARD_MAX_ORIGIN_NAME_LEN),
    manual: Boolean(manual),
  };
}

export function createClipboardSyncController({
  onPush = () => false,
  onApplyClipboard = async () => true,
  onReadClipboard = null,
  onChange = () => {},
  maxHistory = CLIPBOARD_DEFAULT_MAX_HISTORY,
  mode: initialMode = 'smart',
  deviceId = '',
  originName = '',
  clientPlatform = 'ios',
  handoffWindowMs = CLIPBOARD_HANDOFF_WINDOW_MS,
  now = () => Date.now(),
} = {}) {
  const safeMaxHistory = Number.isInteger(maxHistory) && maxHistory >= 1
    ? Math.min(maxHistory, CLIPBOARD_MAX_HISTORY_LIMIT)
    : CLIPBOARD_DEFAULT_MAX_HISTORY;
  const safeHandoffWindowMs = Number.isFinite(handoffWindowMs) && handoffWindowMs >= 0
    ? Math.trunc(handoffWindowMs)
    : CLIPBOARD_HANDOFF_WINDOW_MS;
  const safeDeviceId = sanitizeToken(deviceId, CLIPBOARD_MAX_ID_LEN);
  const safeOriginName = sanitizeMetaLabel(originName, CLIPBOARD_MAX_ORIGIN_NAME_LEN);
  const safeClientPlatform = normalizePlatform(clientPlatform);

  let mode = MODE_SET.has(initialMode) ? initialMode : 'smart';
  let history = [];
  let latestOffer = null;
  let handoffConflict = false;
  let lastAppliedSha256 = '';
  let lastPushedSha256 = '';

  const recentLocalHashes = new Map(); // sha256 -> timestampMs

  function pruneRecentLocalHashes(currentNow) {
    for (const [hash, ts] of recentLocalHashes.entries()) {
      if (currentNow - ts > safeHandoffWindowMs) {
        recentLocalHashes.delete(hash);
      }
    }
    while (recentLocalHashes.size > 64) {
      const oldestKey = recentLocalHashes.keys().next().value;
      recentLocalHashes.delete(oldestKey);
    }
  }

  function rememberLocalHash(hash) {
    if (!hash || !SHA256_HEX_RE.test(hash)) return;
    const currentNow = now();
    pruneRecentLocalHashes(currentNow);
    recentLocalHashes.delete(hash);
    recentLocalHashes.set(hash, currentNow);
  }

  function isRecentLocalHash(hash) {
    if (!hash) return false;
    const currentNow = now();
    pruneRecentLocalHashes(currentNow);
    const ts = recentLocalHashes.get(hash);
    return ts !== undefined && (currentNow - ts) <= safeHandoffWindowMs;
  }

  function upsertHistory(entry) {
    const existingIdx = history.findIndex(item => item.sha256 === entry.sha256);
    const merged = existingIdx >= 0
      ? {
          ...history[existingIdx],
          ...entry,
          text: entry.text || history[existingIdx].text,
          preview: entry.preview || history[existingIdx].preview,
        }
      : { ...entry };
    if (existingIdx >= 0) {
      history.splice(existingIdx, 1);
    }
    history.unshift(merged);
    if (history.length > safeMaxHistory) {
      history.length = safeMaxHistory;
    }
    return merged;
  }

  function getState() {
    return {
      mode,
      maxHistory: safeMaxHistory,
      history: history.map(item => ({ ...item })),
      latestOffer: latestOffer ? { ...latestOffer } : null,
      hasOffer: latestOffer !== null,
      handoffConflict,
      handoffHint: handoffConflict ? CLIPBOARD_HANDOFF_HINT : '',
      lastAppliedSha256,
      lastPushedSha256,
    };
  }

  function emit() {
    onChange(getState());
  }

  function detectHandoffRisk(entry) {
    return mode === 'smart'
      && APPLE_PLATFORMS.has(safeClientPlatform)
      && APPLE_PLATFORMS.has(entry.originPlatform);
  }

  async function applyEntryToLocal(entry) {
    if (!entry || !entry.text) {
      return { ok: false, error: 'empty_text', item: entry ? { ...entry } : null };
    }
    try {
      const res = await onApplyClipboard(entry.text, { ...entry });
      if (res === false) {
        return { ok: false, error: 'apply_rejected', item: { ...entry } };
      }
      rememberLocalHash(entry.sha256);
      lastAppliedSha256 = entry.sha256;
      if (latestOffer && latestOffer.sha256 === entry.sha256) {
        latestOffer = null;
      }
      emit();
      return { ok: true, error: '', item: { ...entry } };
    } catch (err) {
      return {
        ok: false,
        error: err instanceof Error && err.message ? err.message : 'apply_failed',
        item: { ...entry },
      };
    }
  }

  return {
    getState,

    setMode(nextMode) {
      if (typeof nextMode !== 'string' || !MODE_SET.has(nextMode)) return false;
      if (mode === nextMode) return false;
      mode = nextMode;
      if (mode === 'off') {
        latestOffer = null;
        handoffConflict = false;
      } else if (mode !== 'smart') {
        handoffConflict = false;
      }
      emit();
      return true;
    },

    recordLocalClipboard(text) {
      const cleaned = sanitizeClipboardText(text);
      if (!cleaned) return '';
      const hash = sha256Hex(cleaned);
      rememberLocalHash(hash);
      return hash;
    },

    async handleMessage(raw) {
      const parsed = parseClipboardSyncMessage(raw);
      if (!parsed) {
        return { handled: false, action: 'ignored', deduped: false };
      }

      const applyRemoteMode = nextMode => {
        if (!nextMode || !MODE_SET.has(nextMode) || mode === nextMode) return false;
        mode = nextMode;
        if (mode === 'off') {
          latestOffer = null;
          handoffConflict = false;
        } else if (mode !== 'smart') {
          handoffConflict = false;
        }
        return true;
      };

      if (parsed.type === 'clipboard-history') {
        applyRemoteMode(parsed.mode);
        const nextHistory = [];
        const seen = new Set();
        for (const item of parsed.items) {
          if (seen.has(item.sha256)) continue;
          seen.add(item.sha256);
          nextHistory.push({ ...item });
          if (nextHistory.length >= safeMaxHistory) break;
        }
        history = nextHistory;
        emit();
        return { handled: true, action: 'history', deduped: false, count: history.length, mode };
      }

      const modeChanged = applyRemoteMode(parsed.mode);

      if (mode === 'off') {
        if (modeChanged) emit();
        return { handled: true, action: 'off', deduped: false };
      }

      // Own-device echo or recent local/Handoff write with identical hash:
      // silently deduplicate without prompting or writing back.
      const isOwnEcho = Boolean(safeDeviceId && parsed.originDeviceId && parsed.originDeviceId === safeDeviceId);
      if (isOwnEcho || isRecentLocalHash(parsed.sha256)) {
        upsertHistory(parsed);
        if (latestOffer && latestOffer.sha256 === parsed.sha256) {
          latestOffer = null;
        }
        emit();
        return { handled: true, action: 'deduped', deduped: true };
      }

      const stored = upsertHistory(parsed);
      handoffConflict = detectHandoffRisk(stored);

      const shouldAutoWrite = (mode === 'auto' && parsed.type === 'clipboard-sync' && Boolean(stored.text))
        || (mode === 'smart' && parsed.type === 'clipboard-sync' && parsed.autoWrite === true && Boolean(stored.text));

      if (shouldAutoWrite) {
        const applied = await applyEntryToLocal(stored);
        if (applied.ok) {
          return { handled: true, action: 'auto-applied', deduped: false, item: applied.item };
        }
        // Auto-write rejected (e.g. iOS user-gesture requirement): fall back to one-tap Offer bar.
        latestOffer = { ...stored };
        emit();
        return {
          handled: true,
          action: 'offer-fallback',
          deduped: false,
          error: applied.error,
          item: { ...stored },
        };
      }

      latestOffer = { ...stored };
      emit();
      return { handled: true, action: 'offer', deduped: false, item: { ...stored } };
    },

    async copyOfferToLocal() {
      if (!latestOffer) {
        return { ok: false, error: 'no_offer', item: null };
      }
      return applyEntryToLocal(latestOffer);
    },

    async copyHistoryItemToLocal(idOrSha256) {
      if (typeof idOrSha256 !== 'string' || !idOrSha256) {
        return { ok: false, error: 'not_found', item: null };
      }
      const found = history.find(item => item.id === idOrSha256 || item.sha256 === idOrSha256);
      if (!found) {
        return { ok: false, error: 'not_found', item: null };
      }
      return applyEntryToLocal(found);
    },

    pushText(text, { manual = true } = {}) {
      if (mode === 'off') {
        return { ok: false, error: 'mode_off', message: null };
      }
      const message = buildClipboardPushMessage({
        text,
        originName: safeOriginName,
        manual,
      });
      if (!message) {
        return { ok: false, error: 'empty_text', message: null };
      }
      const sent = onPush(message) !== false;
      if (!sent) {
        return { ok: false, error: 'push_failed', message };
      }
      rememberLocalHash(message.sha256);
      lastPushedSha256 = message.sha256;
      upsertHistory({
        id: `local_${message.sha256.slice(0, 12)}`,
        sha256: message.sha256,
        text: message.text,
        preview: buildClipboardPreview(message.text, CLIPBOARD_MAX_PREVIEW_LEN),
        originDeviceId: safeDeviceId,
        originName: safeOriginName,
        originPlatform: safeClientPlatform,
        createdAtMs: now(),
        mode,
        autoWrite: false,
      });
      emit();
      return { ok: true, error: '', message };
    },

    async pushLocalClipboard({ manual = true } = {}) {
      if (mode === 'off') {
        return { ok: false, error: 'mode_off', message: null };
      }
      if (typeof onReadClipboard !== 'function') {
        return { ok: false, error: 'clipboard_read_unavailable', message: null };
      }
      try {
        const text = await onReadClipboard();
        return this.pushText(typeof text === 'string' ? text : '', { manual });
      } catch (err) {
        return {
          ok: false,
          error: err instanceof Error && err.message ? err.message : 'clipboard_read_failed',
          message: null,
        };
      }
    },

    dismissOffer() {
      if (!latestOffer) return false;
      latestOffer = null;
      emit();
      return true;
    },

    clearHistory() {
      history = [];
      latestOffer = null;
      handoffConflict = false;
      emit();
    },

    handleDisconnect() {
      latestOffer = null;
      handoffConflict = false;
      emit();
    },
  };
}
