import assert from 'node:assert/strict';
import test from 'node:test';
import worker from '../worker.js';
import {
  AUTH_RATE_LIMIT_MAX_ENTRIES,
  AUTH_RATE_LIMIT_MAX_FAILURES,
  AUTH_RATE_LIMIT_WINDOW_MS,
  createAuthRateLimiter,
  resetAuthRateLimit,
  timingSafeEqualBytes,
  timingSafeEqualStrings,
} from '../lib.js';
import { roomFor, signalProtocol } from '../public/room.js';

const validToken = '0123456789abcdef0123456789abcdef';
const wrongToken = 'fedcba9876543210fedcba9876543210';
const validRoom = await roomFor(validToken);

function makeEnv(onRoomFetch) {
  return {
    ASSETS: {
      async fetch() {
        return new Response('ok', { status: 200 });
      },
    },
    ROOMS: {
      getByName(name) {
        return {
          async fetch(request) {
            onRoomFetch?.(name, request);
            return new Response('upgraded', {
              status: 200,
              headers: { 'Sec-WebSocket-Protocol': signalProtocol },
            });
          },
        };
      },
    },
  };
}

function wsRequest({
  room = validRoom,
  role = 'sender',
  protocol = signalProtocol,
  token = validToken,
  ip = '203.0.113.10',
  origin = 'https://mypeless.ybbapp.com',
  upgrade = 'websocket',
  resume = false,
  rawProtocolHeader = undefined,
} = {}) {
  const url = new URL(`https://mypeless.ybbapp.com/api/room/${room}/ws`);
  if (role !== undefined) url.searchParams.set('role', role);
  if (resume) url.searchParams.set('resume', '1');
  const headers = new Headers();
  if (rawProtocolHeader !== undefined) {
    headers.set('Sec-WebSocket-Protocol', rawProtocolHeader);
  } else if (protocol !== undefined || token !== undefined) {
    headers.set('Sec-WebSocket-Protocol', [protocol, token].filter(v => v !== undefined).join(', '));
  }
  if (ip !== null) headers.set('CF-Connecting-IP', ip);
  if (origin !== null) headers.set('Origin', origin);
  if (upgrade !== null) headers.set('Upgrade', upgrade);
  return new Request(url, { method: 'GET', headers });
}

test('timingSafeEqualBytes and timingSafeEqualStrings compare in constant time with subtle or XOR fallback', () => {
  assert.equal(timingSafeEqualStrings(validRoom, validRoom), true);
  assert.equal(timingSafeEqualStrings(signalProtocol, signalProtocol), true);
  assert.equal(timingSafeEqualStrings('', ''), true);

  // Single-character differences at start, middle, and end.
  const firstDiff = (validRoom[0] === '0' ? '1' : '0') + validRoom.slice(1);
  const midDiff = validRoom.slice(0, 16) + (validRoom[16] === '0' ? '1' : '0') + validRoom.slice(17);
  const lastDiff = validRoom.slice(0, 31) + (validRoom[31] === '0' ? '1' : '0');
  assert.equal(timingSafeEqualStrings(validRoom, firstDiff), false);
  assert.equal(timingSafeEqualStrings(validRoom, midDiff), false);
  assert.equal(timingSafeEqualStrings(validRoom, lastDiff), false);

  // Length mismatches and invalid types.
  assert.equal(timingSafeEqualStrings(validRoom, validRoom.slice(0, 31)), false);
  assert.equal(timingSafeEqualStrings('short', signalProtocol), false);
  assert.equal(timingSafeEqualStrings(null, signalProtocol), false);
  assert.equal(timingSafeEqualStrings(signalProtocol, undefined), false);
  assert.equal(timingSafeEqualBytes(new Uint8Array([1, 2]), new Uint8Array([1, 2, 3])), false);
  assert.equal(timingSafeEqualBytes('not-bytes', new Uint8Array([1])), false);

  // Explicit subtle.timingSafeEqual delegation with equal-length Uint8Arrays.
  let subtleCalls = 0;
  const fakeSubtle = {
    timingSafeEqual(a, b) {
      subtleCalls += 1;
      assert.ok(a instanceof Uint8Array);
      assert.ok(b instanceof Uint8Array);
      assert.equal(a.byteLength, b.byteLength);
      for (let i = 0; i < a.byteLength; i++) {
        if (a[i] !== b[i]) return false;
      }
      return true;
    },
  };
  assert.equal(timingSafeEqualStrings(validRoom, validRoom, fakeSubtle), true);
  assert.equal(timingSafeEqualStrings(validRoom, lastDiff, fakeSubtle), false);
  assert.equal(timingSafeEqualStrings('abc', validRoom, fakeSubtle), false);
  assert.equal(subtleCalls, 3);
});

test('createAuthRateLimiter enforces sliding window and bounded map eviction', () => {
  assert.equal(AUTH_RATE_LIMIT_WINDOW_MS, 60_000);
  assert.equal(AUTH_RATE_LIMIT_MAX_FAILURES, 15);
  assert.equal(AUTH_RATE_LIMIT_MAX_ENTRIES, 2048);

  const limiter = createAuthRateLimiter({ windowMs: 60_000, maxFailures: 15, maxEntries: 4 });
  const t0 = 1_000_000;

  for (let i = 0; i < 10; i++) {
    assert.equal(limiter.isLimited('198.51.100.1', t0), false);
    limiter.recordFailure('198.51.100.1', t0);
  }
  for (let i = 0; i < 5; i++) {
    assert.equal(limiter.isLimited('198.51.100.1', t0 + 30_000), false);
    limiter.recordFailure('198.51.100.1', t0 + 30_000);
  }
  // 15 failures within 60s -> limited.
  assert.equal(limiter.isLimited('198.51.100.1', t0 + 59_999), true);
  // Different IP is unaffected.
  assert.equal(limiter.isLimited('198.51.100.2', t0 + 59_999), false);
  // Once the first 10 failures slide out of the 60s window, only 5 remain -> unblocked.
  assert.equal(limiter.isLimited('198.51.100.1', t0 + 60_000), false);

  // Bounded map eviction caps entries at maxEntries.
  for (let i = 0; i < 20; i++) {
    limiter.recordFailure(`198.51.100.${i + 10}`, t0 + 70_000 + i);
  }
  assert.ok(limiter.size <= 4, `expected bounded size <= 4, got ${limiter.size}`);
});

test('worker.fetch rate-limits repeated 401/403 auth failures with 429 + Retry-After + no-store', async () => {
  resetAuthRateLimit();
  const env = makeEnv();
  const attackerIP = '203.0.113.77';

  for (let i = 0; i < AUTH_RATE_LIMIT_MAX_FAILURES; i++) {
    const req = i % 2 === 0
      ? wsRequest({ ip: attackerIP, token: 'invalid' }) // 401
      : wsRequest({ ip: attackerIP, token: wrongToken }); // 403
    const res = await worker.fetch(req, env);
    assert.equal(res.status, i % 2 === 0 ? 401 : 403, `attempt ${i + 1}`);
    assert.equal(res.headers.get('Cache-Control'), 'no-store');
  }

  // 16th attempt from same IP is rate-limited immediately with 429.
  const blocked = await worker.fetch(wsRequest({ ip: attackerIP, token: wrongToken }), env);
  assert.equal(blocked.status, 429);
  assert.equal(blocked.headers.get('Retry-After'), '60');
  assert.equal(blocked.headers.get('Cache-Control'), 'no-store');

  // Even a valid-looking probe from the already blocked IP gets 429 during the window.
  const blockedValid = await worker.fetch(wsRequest({ ip: attackerIP, token: validToken }), env);
  assert.equal(blockedValid.status, 429);
  assert.equal(blockedValid.headers.get('Retry-After'), '60');
  assert.equal(blockedValid.headers.get('Cache-Control'), 'no-store');

  // Another IP is completely unaffected and connects normally.
  const otherOk = await worker.fetch(wsRequest({ ip: '203.0.113.88', token: validToken }), env);
  assert.equal(otherOk.status, 200);

  // Non-WS endpoints remain accessible even from the attacker IP.
  const health = await worker.fetch(new Request('https://mypeless.ybbapp.com/api/health', {
    headers: { 'CF-Connecting-IP': attackerIP },
  }), env);
  assert.equal(health.status, 200);

  resetAuthRateLimit();
});

test('worker.fetch falls back to unknown IP when CF-Connecting-IP is absent', async () => {
  resetAuthRateLimit();
  const env = makeEnv();

  for (let i = 0; i < AUTH_RATE_LIMIT_MAX_FAILURES; i++) {
    const res = await worker.fetch(wsRequest({ ip: null, rawProtocolHeader: 'bad-proto, invalid' }), env);
    assert.equal(res.status, 401);
  }
  const blocked = await worker.fetch(wsRequest({ ip: null, token: wrongToken }), env);
  assert.equal(blocked.status, 429);
  assert.equal(blocked.headers.get('Retry-After'), '60');
  assert.equal(blocked.headers.get('Cache-Control'), 'no-store');

  resetAuthRateLimit();
});

test('worker.fetch allows unlimited valid connections and resume=1 reconnects without tripping rate limit', async () => {
  resetAuthRateLimit();
  const forwarded = [];
  const env = makeEnv((roomName, request) => {
    forwarded.push({ roomName, url: request.url });
  });
  const ip = '198.51.100.42';

  // Non-401/403 responses (400 invalid room/role, 426 missing upgrade) do not count toward auth failures.
  for (let i = 0; i < 20; i++) {
    const badRoom = await worker.fetch(wsRequest({ ip, room: 'not-hex' }), env);
    assert.equal(badRoom.status, 400);
    const noUpgrade = await worker.fetch(wsRequest({ ip, upgrade: null }), env);
    assert.equal(noUpgrade.status, 426);
  }

  // Repeated legitimate connects and resume=1 reconnects succeed cleanly.
  for (let i = 0; i < 25; i++) {
    const resume = i > 0;
    const res = await worker.fetch(wsRequest({ ip, role: i % 2 === 0 ? 'sender' : 'receiver', resume }), env);
    assert.equal(res.status, 200, `valid connect #${i + 1}`);
  }
  assert.equal(forwarded.length, 25);
  assert.equal(forwarded[0].roomName, validRoom);
  assert.equal(new URL(forwarded[0].url).searchParams.get('resume'), null);
  assert.equal(new URL(forwarded[1].url).searchParams.get('resume'), '1');

  // Cross-origin 403 is rejected and counted properly.
  const badOrigin = await worker.fetch(wsRequest({ ip, origin: 'https://evil.example' }), env);
  assert.equal(badOrigin.status, 403);

  resetAuthRateLimit();
});
