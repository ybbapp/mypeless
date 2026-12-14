import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import {
  CHALLENGE_TIMEOUT_MS,
  DEVICE_ID_KEY,
  DEVICE_ID_RE,
  DEVICE_KEY_JWK_KEY,
  DEVICE_NAME_KEY,
  MAX_DEVICE_NAME_BYTES,
  accessStateFor,
  buildOfferMessage,
  buildOfferSignPayload,
  bytesToBase64,
  classifySocketClose,
  detectDefaultDeviceName,
  loadOrCreateDeviceIdentity,
  matchChallengeMessage,
  parseAccessMessage,
  parseChallengeMessage,
  parseChallengeSeq,
  sanitizeDeviceId,
  sanitizeDeviceName,
} from '../public/device-auth.js';
import { signalProtocol } from '../public/room.js';

function createMemoryStorage() {
  const store = new Map();
  return {
    store,
    getItem: key => (store.has(key) ? store.get(key) : null),
    setItem: (key, value) => { store.set(key, String(value)); },
  };
}

function base64ToBytes(b64) {
  return new Uint8Array(Buffer.from(b64, 'base64'));
}

test('device identity generates stable valid deviceId, readable deviceName, and persists Ed25519 keypair', async () => {
  const storage = createMemoryStorage();
  const ua = 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_4 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.4 Mobile/15E148 Safari/604.1';

  const first = await loadOrCreateDeviceIdentity({ storage, userAgent: ua });
  assert.match(first.deviceId, DEVICE_ID_RE);
  assert.equal(first.deviceName, 'iPhone Safari');
  assert.equal(first.supportsSigning, true);
  assert.equal(typeof first.sign, 'function');
  assert.equal(base64ToBytes(first.publicKey).length, 32, 'publicKey must be raw 32-byte standard Base64');
  assert.match(first.publicKey, /^[A-Za-z0-9+/]{43}=$/, 'publicKey must use standard padded Base64');
  assert.equal(storage.store.get(DEVICE_ID_KEY), first.deviceId);
  assert.equal(storage.store.get(DEVICE_NAME_KEY), 'iPhone Safari');
  assert.ok(storage.store.has(DEVICE_KEY_JWK_KEY));

  // Reloading from storage restores the exact same deviceId, deviceName, and Ed25519 keypair.
  const second = await loadOrCreateDeviceIdentity({ storage, userAgent: 'Other UA' });
  assert.equal(second.deviceId, first.deviceId);
  assert.equal(second.deviceName, first.deviceName);
  assert.equal(second.publicKey, first.publicKey);
  assert.equal(second.supportsSigning, true);

  // Verify default UA detection across common mobile/desktop browsers.
  assert.equal(
    detectDefaultDeviceName('Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Mobile Safari/537.36'),
    'Android Chrome',
  );
  assert.equal(
    detectDefaultDeviceName('Mozilla/5.0 (iPad; CPU OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/125.0 Mobile/15E148 Safari/604.1'),
    'iPad Chrome',
  );

  // Sanitization strips newlines/NUL and enforces 256 UTF-8 bytes limit.
  assert.equal(sanitizeDeviceName('My\r\nPhone\x00Name'), 'My Phone Name');
  const longCjk = '手'.repeat(120);
  const clamped = sanitizeDeviceName(longCjk);
  assert.ok(new TextEncoder().encode(clamped).length <= MAX_DEVICE_NAME_BYTES);
  assert.ok(clamped.length > 0);
  assert.equal(sanitizeDeviceId('bad id with spaces'), '');
  assert.equal(sanitizeDeviceId('valid_Device-01'), 'valid_Device-01');
});

test('Ed25519 challenge-response offer signature matches Mac protocol payload and verifies cryptographically', async () => {
  const storage = createMemoryStorage();
  const identity = await loadOrCreateDeviceIdentity({
    storage,
    userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 17_4 like Mac OS X) Safari/604.1',
  });
  const challenge = 'CHALLENGE_TOKEN_XYZ_123456';
  const sdp = 'v=0\r\no=- 1 2 IN IP4 127.0.0.1\r\ns=-\r\n';

  const expectedPayload = [signalProtocol, challenge, identity.deviceId, identity.deviceName, sdp].join('\n');
  assert.equal(
    buildOfferSignPayload({
      challenge,
      deviceId: identity.deviceId,
      deviceName: identity.deviceName,
      sdp,
    }),
    expectedPayload,
  );

  const offer = await buildOfferMessage({ sdp, identity, challenge });
  assert.equal(offer.type, 'offer');
  assert.equal(offer.sdp, sdp);
  assert.equal(offer.deviceId, identity.deviceId);
  assert.equal(offer.deviceName, identity.deviceName);
  assert.equal(offer.publicKey, identity.publicKey);
  assert.match(offer.signature, /^[A-Za-z0-9+/]{86}==$/, 'Ed25519 signature must be 64-byte standard padded Base64');

  // Re-import raw 32-byte publicKey and verify signature over exact UTF-8 payload.
  const pubKeyObj = await crypto.subtle.importKey(
    'raw',
    base64ToBytes(offer.publicKey),
    { name: 'Ed25519' },
    false,
    ['verify'],
  );
  const valid = await crypto.subtle.verify(
    { name: 'Ed25519' },
    pubKeyObj,
    base64ToBytes(offer.signature),
    new TextEncoder().encode(expectedPayload),
  );
  assert.equal(valid, true, 'Ed25519 signature must verify against exact Mac payload');

  // Tampered SDP fails verification.
  const tamperedPayload = [signalProtocol, challenge, identity.deviceId, identity.deviceName, `${sdp}tamper`].join('\n');
  const invalid = await crypto.subtle.verify(
    { name: 'Ed25519' },
    pubKeyObj,
    base64ToBytes(offer.signature),
    new TextEncoder().encode(tamperedPayload),
  );
  assert.equal(invalid, false);

  // Timeout/legacy Mac fallback (empty challenge): omits publicKey and signature while keeping deviceId & deviceName.
  const legacyOffer = await buildOfferMessage({ sdp, identity, challenge: '' });
  assert.deepEqual(legacyOffer, {
    type: 'offer',
    sdp,
    deviceId: identity.deviceId,
    deviceName: identity.deviceName,
  });
  assert.equal('publicKey' in legacyOffer, false);
  assert.equal('signature' in legacyOffer, false);
});

test('browsers without Ed25519 WebCrypto gracefully degrade to unsigned deviceId + deviceName without throwing', async () => {
  const storage = createMemoryStorage();
  const unsupportedCrypto = {
    getRandomValues: arr => crypto.getRandomValues(arr),
    subtle: {
      generateKey: () => Promise.reject(new DOMException('Ed25519 unsupported', 'NotSupportedError')),
      sign: () => Promise.reject(new Error('unsupported')),
    },
  };
  const identity = await loadOrCreateDeviceIdentity({
    storage,
    cryptoObj: unsupportedCrypto,
    userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 16_0 like Mac OS X) Safari/604.1',
  });
  assert.match(identity.deviceId, DEVICE_ID_RE);
  assert.equal(identity.deviceName, 'iPhone Safari');
  assert.equal(identity.supportsSigning, false);
  assert.equal(identity.publicKey, '');
  assert.equal(identity.sign, null);

  const offer = await buildOfferMessage({ sdp: 'v=0\r\n', identity, challenge: 'ignored' });
  assert.deepEqual(offer, {
    type: 'offer',
    sdp: 'v=0\r\n',
    deviceId: identity.deviceId,
    deviceName: identity.deviceName,
  });

  // Throwing storage also degrades cleanly in memory.
  const brokenStorage = {
    getItem() { throw new Error('SecurityError'); },
    setItem() { throw new Error('QuotaExceededError'); },
  };
  const inMemory = await loadOrCreateDeviceIdentity({
    storage: brokenStorage,
    cryptoObj: unsupportedCrypto,
    userAgent: 'Android Chrome',
  });
  assert.match(inMemory.deviceId, DEVICE_ID_RE);
  assert.equal(inMemory.deviceName, 'Android Chrome');
});

test('access messages, 4001 close reasons, and HTTP 409 room busy stop auto-reconnect with clear Chinese copy', () => {
  assert.equal(CHALLENGE_TIMEOUT_MS, 10000);
  assert.equal(parseChallengeMessage({ type: 'challenge', challenge: 'abc123' }), 'abc123');
  assert.equal(parseChallengeMessage({ type: 'challenge', challenge: '' }), null);
  assert.equal(parseChallengeMessage({ type: 'challenge', challenge: 'x'.repeat(129) }), null);
  assert.equal(parseChallengeSeq({ type: 'challenge', challenge: 'abc', seq: 3 }), 3);
  assert.equal(parseChallengeSeq({ type: 'challenge', challenge: 'abc', seq: 0 }), null);
  assert.equal(parseChallengeSeq({ type: 'challenge', challenge: 'abc', seq: '3' }), null);
  assert.deepEqual(matchChallengeMessage({ type: 'challenge', challenge: 'abc123', seq: 2 }, 2), { challenge: 'abc123', seq: 2 });
  assert.equal(matchChallengeMessage({ type: 'challenge', challenge: 'stale', seq: 1 }, 2), null);
  assert.deepEqual(matchChallengeMessage({ type: 'challenge', challenge: 'legacy' }, 2), { challenge: 'legacy', seq: null });

  assert.deepEqual(parseAccessMessage({ type: 'access', action: 'pending' }), { type: 'access', action: 'pending' });
  assert.deepEqual(parseAccessMessage({ type: 'access', action: 'blocked' }), { type: 'access', action: 'blocked' });
  assert.deepEqual(parseAccessMessage({ type: 'access', action: 'denied' }), { type: 'access', action: 'denied' });
  assert.deepEqual(parseAccessMessage({ type: 'access', action: 'kicked' }), { type: 'access', action: 'kicked' });
  assert.deepEqual(parseAccessMessage({ type: 'access', action: 'busy' }), { type: 'access', action: 'busy' });
  assert.equal(parseAccessMessage({ type: 'access', action: 'approved' }), null);
  assert.equal(parseAccessMessage({ type: 'other', action: 'pending' }), null);

  // Direct access states match required Chinese prompts.
  assert.equal(accessStateFor('pending').detail, '等待 Mac 端批准此设备，请在 Mac 上点“批准”后点击重新连接');
  assert.equal(accessStateFor('blocked').detail, '此设备已被 Mac 端拒绝或拉黑');
  assert.equal(accessStateFor('denied').detail, '此设备已被 Mac 端拒绝或拉黑');
  assert.equal(accessStateFor('kicked').detail, 'Mac 端已断开此设备连接，如需继续请点击重新连接');
  assert.match(accessStateFor('busy').detail, /已有其他手机连接这台 Mac/);

  // WS close with accessAction or 4001 reason stops reconnect immediately.
  for (const action of ['pending', 'blocked', 'denied', 'kicked', 'busy']) {
    const byAction = classifySocketClose({ code: 4001, reason: 'Replaced', accessAction: action });
    assert.equal(byAction.stop, true);
    assert.equal(byAction.kind, action);
    assert.equal(byAction.detail, accessStateFor(action).detail);

    const byReason = classifySocketClose({ code: 4001, reason: action });
    assert.equal(byReason.stop, true);
    assert.equal(byReason.kind, action);
    assert.equal(byReason.detail, accessStateFor(action).detail);
  }

  const replaced = classifySocketClose({ code: 4001, reason: 'Replaced' });
  assert.equal(replaced.stop, true);
  assert.equal(replaced.kind, 'replaced');
  assert.equal(replaced.phase, 'replaced');

  // Explicit 409 / Room busy stops immediately.
  for (const input of [
    { httpStatus: 409 },
    { code: 4009 },
    { code: 1006, reason: 'Room busy' },
    { code: 1006, reason: 'HTTP 409' },
  ]) {
    const res = classifySocketClose(input);
    assert.equal(res.stop, true);
    assert.equal(res.kind, 'busy');
    assert.equal(res.phase, 'room-busy');
    assert.match(res.detail, /已有其他手机连接这台 Mac/);
  }

  // Opaque browser 409 (pre-open 1006 while /api/health is 200 OK) stops reconnect after 2 failures.
  const firstBlip = classifySocketClose({
    code: 1006,
    opened: false,
    consecutivePreOpenFailures: 1,
    healthOk: true,
  });
  assert.equal(firstBlip.stop, false);

  const confirmedBusy = classifySocketClose({
    code: 1006,
    opened: false,
    consecutivePreOpenFailures: 2,
    healthOk: true,
  });
  assert.equal(confirmedBusy.stop, true);
  assert.equal(confirmedBusy.kind, 'busy');
  assert.match(confirmedBusy.detail, /已有其他手机连接这台 Mac/);

  // Real network outage (healthOk: false) keeps retrying normally.
  const offline = classifySocketClose({
    code: 1006,
    opened: false,
    consecutivePreOpenFailures: 3,
    healthOk: false,
  });
  assert.equal(offline.stop, false);
  assert.equal(offline.kind, 'retry');
});

test('device-auth.js preserves strict CSP safety and standard base64 helper', () => {
  assert.equal(bytesToBase64(new Uint8Array([0, 1, 2])), 'AAEC');
  const src = readFileSync(new URL('../public/device-auth.js', import.meta.url), 'utf8');
  assert.doesNotMatch(src, /\.style\./, 'device-auth.js must not mutate .style.');
  assert.doesNotMatch(src, /\binnerHTML\b|\bouterHTML\b|\binsertAdjacentHTML\b/, 'device-auth.js must never inject HTML');
});
