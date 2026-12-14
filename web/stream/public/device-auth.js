import { signalProtocol } from './room.js';

export const DEVICE_ID_KEY = 'mypeless.deviceId';
export const DEVICE_NAME_KEY = 'mypeless.deviceName';
export const DEVICE_KEY_JWK_KEY = 'mypeless.deviceKeyJwk';
export const DEVICE_ID_RE = /^[a-zA-Z0-9_-]{1,128}$/;
export const MAX_DEVICE_NAME_BYTES = 256;
export const CHALLENGE_TIMEOUT_MS = 10_000;
export const ACCESS_ACTIONS = Object.freeze(['pending', 'blocked', 'denied', 'kicked', 'busy']);

const ACCESS_COPY = Object.freeze({
  pending: Object.freeze({
    phase: 'access-pending',
    detail: '等待 Mac 端批准此设备，请在 Mac 上点“批准”后点击重新连接',
  }),
  blocked: Object.freeze({
    phase: 'access-denied',
    detail: '此设备已被 Mac 端拒绝或拉黑',
  }),
  denied: Object.freeze({
    phase: 'access-denied',
    detail: '此设备已被 Mac 端拒绝或拉黑',
  }),
  kicked: Object.freeze({
    phase: 'access-kicked',
    detail: 'Mac 端已断开此设备连接，如需继续请点击重新连接',
  }),
  busy: Object.freeze({
    phase: 'room-busy',
    detail: '已有其他手机连接这台 Mac，请先断开另一台手机后再点击重新连接',
  }),
  replaced: Object.freeze({
    phase: 'replaced',
    detail: '已有另一个网页连上了你的 Mac，点下方「切回本页连接」可接管',
  }),
});

export function bytesToBase64(bytes) {
  const arr = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
  let binary = '';
  for (let i = 0; i < arr.length; i++) {
    binary += String.fromCharCode(arr[i]);
  }
  if (typeof globalThis.btoa === 'function') {
    return globalThis.btoa(binary);
  }
  if (typeof Buffer === 'function') {
    return Buffer.from(arr).toString('base64');
  }
  throw new Error('Base64 encoder unavailable');
}

export function sanitizeDeviceId(raw) {
  if (typeof raw !== 'string') return '';
  const trimmed = raw.trim();
  return DEVICE_ID_RE.test(trimmed) ? trimmed : '';
}

export function sanitizeDeviceName(raw) {
  if (typeof raw !== 'string') return '';
  const cleaned = raw.replace(/[\r\n\x00]+/g, ' ').replace(/\s+/g, ' ').trim();
  if (!cleaned) return '';
  const encoder = new TextEncoder();
  if (cleaned.length <= MAX_DEVICE_NAME_BYTES && encoder.encode(cleaned).length <= MAX_DEVICE_NAME_BYTES) {
    return cleaned;
  }
  let result = '';
  let byteCount = 0;
  for (const ch of cleaned) {
    const chBytes = encoder.encode(ch).length;
    if (result.length + ch.length > MAX_DEVICE_NAME_BYTES || byteCount + chBytes > MAX_DEVICE_NAME_BYTES) {
      break;
    }
    result += ch;
    byteCount += chBytes;
  }
  return result.trim();
}

export function detectDefaultDeviceName(userAgent = globalThis.navigator?.userAgent ?? '') {
  const ua = typeof userAgent === 'string' ? userAgent : '';
  let platform = 'Web';
  if (/iPhone/i.test(ua)) platform = 'iPhone';
  else if (/iPad/i.test(ua)) platform = 'iPad';
  else if (/Android/i.test(ua)) platform = 'Android';
  else if (/Macintosh|Mac OS X/i.test(ua)) platform = 'Mac';
  else if (/Windows/i.test(ua)) platform = 'Windows';
  else if (/Linux/i.test(ua)) platform = 'Linux';

  let browser = 'Browser';
  if (/EdgiOS|EdgA|Edg\//i.test(ua)) browser = 'Edge';
  else if (/OPR\/|OPiOS/i.test(ua)) browser = 'Opera';
  else if (/FxiOS|Firefox/i.test(ua)) browser = 'Firefox';
  else if (/CriOS|Chrome/i.test(ua)) browser = 'Chrome';
  else if (/Safari/i.test(ua)) browser = 'Safari';

  return sanitizeDeviceName(`${platform} ${browser}`) || 'Web Browser';
}

export function generateDeviceId(cryptoObj = globalThis.crypto) {
  if (typeof cryptoObj?.getRandomValues === 'function') {
    const bytes = new Uint8Array(16);
    cryptoObj.getRandomValues(bytes);
    const hex = Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('');
    return `dev_${hex}`;
  }
  const fallback = `${Date.now().toString(36)}${Math.random().toString(36).slice(2, 14)}`
    .replace(/[^a-zA-Z0-9_-]/g, '');
  return `dev_${fallback || 'local'}`;
}

function safeReadStorage(storage, key) {
  try {
    return storage?.getItem?.(key) ?? null;
  } catch {
    return null;
  }
}

function safeWriteStorage(storage, key, value) {
  try {
    if (!storage?.setItem) return false;
    storage.setItem(key, value);
    return true;
  } catch {
    return false;
  }
}

async function loadOrCreateEd25519KeyPair({ storage = null, subtle = globalThis.crypto?.subtle } = {}) {
  if (!subtle || typeof subtle.generateKey !== 'function' || typeof subtle.sign !== 'function') {
    return null;
  }

  // 1. Try restoring persisted JWK keypair from storage.
  const rawStored = safeReadStorage(storage, DEVICE_KEY_JWK_KEY);
  if (rawStored) {
    try {
      const parsed = JSON.parse(rawStored);
      if (
        parsed
        && typeof parsed === 'object'
        && parsed.privateJwk
        && parsed.privateJwk.kty === 'OKP'
        && parsed.privateJwk.crv === 'Ed25519'
        && typeof parsed.privateJwk.d === 'string'
        && typeof parsed.privateJwk.x === 'string'
        && typeof parsed.publicKey === 'string'
        && parsed.publicKey.length > 0
        && parsed.publicKey.length <= 256
      ) {
        const cleanJwk = {
          kty: 'OKP',
          crv: 'Ed25519',
          d: parsed.privateJwk.d,
          x: parsed.privateJwk.x,
        };
        const privateKey = await subtle.importKey('jwk', cleanJwk, { name: 'Ed25519' }, false, ['sign']);
        return {
          publicKey: parsed.publicKey,
          sign: async bytes => {
            const sigBuf = await subtle.sign({ name: 'Ed25519' }, privateKey, bytes);
            return new Uint8Array(sigBuf);
          },
        };
      }
    } catch {
      // Corrupted or incompatible stored key: regenerate below.
    }
  }

  // 2. Generate a fresh Ed25519 keypair and persist minimal JWK + raw base64 public key.
  try {
    const pair = await subtle.generateKey({ name: 'Ed25519' }, true, ['sign', 'verify']);
    const rawPub = new Uint8Array(await subtle.exportKey('raw', pair.publicKey));
    if (rawPub.length !== 32) return null;
    const publicKey = bytesToBase64(rawPub);
    const exportedJwk = await subtle.exportKey('jwk', pair.privateKey);
    if (exportedJwk?.kty === 'OKP' && exportedJwk?.crv === 'Ed25519' && exportedJwk?.d && exportedJwk?.x) {
      const record = {
        publicKey,
        privateJwk: {
          kty: 'OKP',
          crv: 'Ed25519',
          d: exportedJwk.d,
          x: exportedJwk.x,
        },
      };
      safeWriteStorage(storage, DEVICE_KEY_JWK_KEY, JSON.stringify(record));
    }
    return {
      publicKey,
      sign: async bytes => {
        const sigBuf = await subtle.sign({ name: 'Ed25519' }, pair.privateKey, bytes);
        return new Uint8Array(sigBuf);
      },
    };
  } catch {
    // Browser does not support Ed25519 WebCrypto: gracefully degrade without signing.
    return null;
  }
}

export async function loadOrCreateDeviceIdentity({
  storage = null,
  cryptoObj = globalThis.crypto,
  userAgent = globalThis.navigator?.userAgent ?? '',
} = {}) {
  let deviceId = sanitizeDeviceId(safeReadStorage(storage, DEVICE_ID_KEY));
  if (!deviceId) {
    deviceId = generateDeviceId(cryptoObj);
    safeWriteStorage(storage, DEVICE_ID_KEY, deviceId);
  }

  let deviceName = sanitizeDeviceName(safeReadStorage(storage, DEVICE_NAME_KEY));
  if (!deviceName) {
    deviceName = detectDefaultDeviceName(userAgent);
    safeWriteStorage(storage, DEVICE_NAME_KEY, deviceName);
  }

  const keyState = await loadOrCreateEd25519KeyPair({
    storage,
    subtle: cryptoObj?.subtle,
  });

  return {
    deviceId,
    deviceName,
    publicKey: keyState?.publicKey ?? '',
    supportsSigning: Boolean(keyState),
    sign: keyState?.sign ?? null,
  };
}

export function buildOfferSignPayload({
  protocol = signalProtocol,
  challenge = '',
  deviceId = '',
  deviceName = '',
  sdp = '',
} = {}) {
  return [protocol, challenge, deviceId, deviceName, sdp].join('\n');
}

export async function buildOfferMessage({
  sdp,
  identity = null,
  challenge = '',
  protocol = signalProtocol,
} = {}) {
  const message = { type: 'offer', sdp };
  const deviceId = sanitizeDeviceId(identity?.deviceId);
  if (!deviceId) return message;
  const deviceName = sanitizeDeviceName(identity?.deviceName) || 'Web Browser';
  message.deviceId = deviceId;
  message.deviceName = deviceName;

  const cleanChallenge = typeof challenge === 'string' && challenge.length > 0 && challenge.length <= 128
    ? challenge
    : '';
  if (
    cleanChallenge
    && identity?.supportsSigning
    && typeof identity?.sign === 'function'
    && typeof identity?.publicKey === 'string'
    && identity.publicKey.length > 0
    && identity.publicKey.length <= 256
  ) {
    const payload = buildOfferSignPayload({
      protocol,
      challenge: cleanChallenge,
      deviceId,
      deviceName,
      sdp,
    });
    const sigBytes = await identity.sign(new TextEncoder().encode(payload));
    const signature = bytesToBase64(sigBytes);
    if (signature.length > 0 && signature.length <= 256) {
      message.publicKey = identity.publicKey;
      message.signature = signature;
    }
  }
  return message;
}

export function parseChallengeMessage(message) {
  if (
    message?.type === 'challenge'
    && typeof message.challenge === 'string'
    && message.challenge.length > 0
    && message.challenge.length <= 128
  ) {
    return message.challenge;
  }
  return null;
}

export function parseChallengeSeq(message) {
  if (Number.isInteger(message?.seq) && message.seq > 0 && message.seq <= Number.MAX_SAFE_INTEGER) {
    return message.seq;
  }
  return null;
}

export function matchChallengeMessage(message, expectedSeq = null) {
  const challenge = parseChallengeMessage(message);
  if (!challenge) return null;
  const seq = parseChallengeSeq(message);
  if (expectedSeq != null && seq != null && seq !== expectedSeq) {
    return null;
  }
  return { challenge, seq };
}

export function parseAccessMessage(message) {
  if (message?.type !== 'access' || typeof message.action !== 'string') return null;
  const action = message.action.trim().toLowerCase();
  if (!ACCESS_ACTIONS.includes(action)) return null;
  return { type: 'access', action };
}

export function accessStateFor(kind) {
  return ACCESS_COPY[kind] ?? ACCESS_COPY.replaced;
}

export function classifySocketClose({
  code = 0,
  reason = '',
  opened = false,
  accessAction = '',
  httpStatus = 0,
  consecutivePreOpenFailures = 0,
  healthOk = false,
} = {}) {
  const normalizedAction = typeof accessAction === 'string' ? accessAction.trim().toLowerCase() : '';
  if (ACCESS_ACTIONS.includes(normalizedAction)) {
    return { stop: true, kind: normalizedAction, ...accessStateFor(normalizedAction) };
  }

  const reasonLower = typeof reason === 'string' ? reason.trim().toLowerCase() : '';
  if (code === 4001) {
    const kind = ACCESS_ACTIONS.includes(reasonLower) ? reasonLower : 'replaced';
    return { stop: true, kind, ...accessStateFor(kind) };
  }

  if (httpStatus === 409 || code === 4009 || /\b409\b|room busy/.test(reasonLower)) {
    return { stop: true, kind: 'busy', ...accessStateFor('busy') };
  }

  if (!opened && healthOk === true && consecutivePreOpenFailures >= 2) {
    return { stop: true, kind: 'busy', ...accessStateFor('busy') };
  }

  return { stop: false, kind: 'retry', phase: 'waiting', detail: '' };
}
