import { pairingCode, roomFor, signalProtocol } from './public/room.js';

const roles = ['receiver', 'sender'];
const other = role => role === 'receiver' ? 'sender' : 'receiver';
const textEncoder = new TextEncoder();

export const AUTH_RATE_LIMIT_WINDOW_MS = 60_000;
export const AUTH_RATE_LIMIT_MAX_FAILURES = 15;
export const AUTH_RATE_LIMIT_MAX_ENTRIES = 2048;

const response = (body, status, extraHeaders) => new Response(body, {
  status,
  headers: { 'Cache-Control': 'no-store', ...extraHeaders },
});

const tooManyRequestsResponse = () => response('Too Many Requests', 429, {
  'Retry-After': String(Math.ceil(AUTH_RATE_LIMIT_WINDOW_MS / 1000)),
});

export function timingSafeEqualBytes(a, b, subtle = crypto?.subtle) {
  if (!(a instanceof Uint8Array) || !(b instanceof Uint8Array)) return false;
  if (a.byteLength !== b.byteLength) return false;
  if (a.byteLength === 0) return true;
  if (typeof subtle?.timingSafeEqual === 'function') {
    return subtle.timingSafeEqual(a, b);
  }
  let diff = 0;
  for (let i = 0; i < a.byteLength; i++) {
    diff |= a[i] ^ b[i];
  }
  return diff === 0;
}

export function timingSafeEqualStrings(a, b, subtle = crypto?.subtle) {
  if (typeof a !== 'string' || typeof b !== 'string') return false;
  const bytesA = textEncoder.encode(a);
  const bytesB = textEncoder.encode(b);
  if (bytesA.byteLength !== bytesB.byteLength) {
    timingSafeEqualBytes(bytesB, bytesB, subtle);
    return false;
  }
  return timingSafeEqualBytes(bytesA, bytesB, subtle);
}

export function createAuthRateLimiter({
  windowMs = AUTH_RATE_LIMIT_WINDOW_MS,
  maxFailures = AUTH_RATE_LIMIT_MAX_FAILURES,
  maxEntries = AUTH_RATE_LIMIT_MAX_ENTRIES,
} = {}) {
  const entries = new Map();

  function pruneTimestamps(timestamps, now) {
    const cutoff = now - windowMs;
    let firstValid = 0;
    while (firstValid < timestamps.length && timestamps[firstValid] <= cutoff) {
      firstValid += 1;
    }
    if (firstValid > 0) timestamps.splice(0, firstValid);
    return timestamps;
  }

  function evictStaleAndOverflow(now) {
    for (const [key, timestamps] of entries) {
      pruneTimestamps(timestamps, now);
      if (timestamps.length === 0) {
        entries.delete(key);
      } else {
        break;
      }
    }
    while (entries.size > maxEntries) {
      const oldestKey = entries.keys().next().value;
      if (oldestKey === undefined) break;
      entries.delete(oldestKey);
    }
  }

  return {
    isLimited(ip, now = Date.now()) {
      const timestamps = entries.get(ip);
      if (!timestamps) return false;
      pruneTimestamps(timestamps, now);
      if (timestamps.length === 0) {
        entries.delete(ip);
        return false;
      }
      return timestamps.length >= maxFailures;
    },

    recordFailure(ip, now = Date.now()) {
      let timestamps = entries.get(ip);
      if (timestamps) {
        entries.delete(ip);
        pruneTimestamps(timestamps, now);
      } else {
        timestamps = [];
      }
      timestamps.push(now);
      if (timestamps.length > maxFailures) {
        timestamps.splice(0, timestamps.length - maxFailures);
      }
      entries.set(ip, timestamps);
      if (entries.size > maxEntries) {
        evictStaleAndOverflow(now);
      }
      return timestamps.length;
    },

    reset() {
      entries.clear();
    },

    get size() {
      return entries.size;
    },
  };
}

const authRateLimiter = createAuthRateLimiter();

export function resetAuthRateLimit() {
  authRateLimiter.reset();
}

function clientIPFrom(request) {
  const ip = request.headers.get('CF-Connecting-IP')?.trim();
  return ip || 'unknown';
}

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    if (url.pathname === '/api/health' && request.method === 'GET') {
      return Response.json({ ok: true, service: 'mypeless-stream' }, { headers: { 'Cache-Control': 'no-store' } });
    }
    if (url.pathname === '/m' || url.pathname === '/') return env.ASSETS.fetch(new Request(new URL('/mic', url), request));
    const match = /^\/api\/room\/([^/]+)\/ws$/.exec(url.pathname);
    if (!match) return url.pathname.startsWith('/api/') ? response('Not found', 404) : env.ASSETS.fetch(request);
    if (request.method !== 'GET') return response('Method not allowed', 405);
    const room = match[1];
    const [role] = url.searchParams.getAll('role');
    if (!pairingCode.test(room) || !roles.includes(role) || url.searchParams.getAll('role').length !== 1) {
      return response('Invalid room or role', 400);
    }
    const clientIP = clientIPFrom(request);
    const now = Date.now();
    if (authRateLimiter.isLimited(clientIP, now)) {
      return tooManyRequestsResponse();
    }
    const [protocol, id, ...extra] = (request.headers.get('Sec-WebSocket-Protocol') ?? '').split(',').map(value => value.trim());
    const protocolValid = timingSafeEqualStrings(protocol ?? '', signalProtocol);
    if (!protocolValid || !pairingCode.test(id ?? '') || extra.length) {
      authRateLimiter.recordFailure(clientIP, now);
      return response('Invalid credential', 401);
    }
    const expectedRoom = await roomFor(id);
    if (!timingSafeEqualStrings(expectedRoom, room)) {
      authRateLimiter.recordFailure(clientIP, now);
      return response('Invalid credential', 403);
    }
    const origin = request.headers.get('Origin');
    if (origin && origin !== url.origin) {
      authRateLimiter.recordFailure(clientIP, now);
      return response('Invalid origin', 403);
    }
    if (request.headers.get('Upgrade')?.toLowerCase() !== 'websocket') return response('WebSocket required', 426);

    const target = new URL('/' + role, url);
    if (url.searchParams.get('resume') === '1') target.searchParams.set('resume', '1');
    return env.ROOMS.getByName(room).fetch(new Request(target, {
      headers: { Upgrade: 'websocket' },
    }));
  },
};

export class Room {
  constructor(ctx) {
    this.ctx = ctx;
  }

  active(role) {
    return this.ctx.getWebSockets(role).find(socket => socket.readyState === 1 && socket.deserializeAttachment()?.active);
  }

  fetch(request) {
    const url = new URL(request.url);
    const role = url.pathname.slice(1);
    const previous = this.active(role);
    if (previous) {
      previous.serializeAttachment({ role, active: false });
      previous.close(4001, 'Replaced');
    }
    const pair = new WebSocketPair();
    const server = pair[1];
    this.ctx.acceptWebSocket(server, [role]);
    const peer = this.active(other(role));
    const resume = url.searchParams.get('resume') === '1';
    server.serializeAttachment({ role, active: true, waiting: !peer && !resume });
    if (peer && (!resume || peer.deserializeAttachment()?.waiting)) {
      peer.serializeAttachment({ ...peer.deserializeAttachment(), waiting: false });
      const ready = JSON.stringify({ type: 'ready' });
      peer.send(ready);
      server.send(ready);
    }
    return new Response(null, { status: 101, webSocket: pair[0], headers: { 'Sec-WebSocket-Protocol': signalProtocol } });
  }

  webSocketMessage(socket, raw) {
    const attachment = socket.deserializeAttachment();
    if (!attachment?.active || typeof raw !== 'string' || raw.length > 65536) return;
    let msg;
    try { msg = JSON.parse(raw); } catch { return; }
    if (!msg || typeof msg !== 'object' || Array.isArray(msg)) return;
    const { role } = attachment;
    const { type, sdp, candidate } = msg;
    if (type === 'keepalive') {
      socket.send('{"type":"keepalive"}');
      return;
    }
    let outgoing;
    if (((type === 'offer' && role === 'sender') || (type === 'answer' && role === 'receiver')) && typeof sdp === 'string') {
      outgoing = { type, sdp };
    } else if (type === 'candidate' && typeof candidate?.candidate === 'string') {
      const { sdpMid, sdpMLineIndex, usernameFragment } = candidate;
      if ((sdpMid != null && typeof sdpMid !== 'string') ||
          (sdpMLineIndex != null && (!Number.isInteger(sdpMLineIndex) || sdpMLineIndex < 0)) ||
          (usernameFragment != null && typeof usernameFragment !== 'string')) return;
      outgoing = { type, candidate: { candidate: candidate.candidate, sdpMid, sdpMLineIndex, usernameFragment } };
    } else if (type === 'control' && ['reset'].includes(msg.action)) {
      outgoing = { type, action: msg.action };
    }
    if (outgoing) this.active(other(role))?.send(JSON.stringify(outgoing));
  }

  webSocketClose(socket) {
    // Hibernatable sockets can require an explicit reply to the close frame.
    if (socket.readyState === 2) socket.close();
    const attachment = socket.deserializeAttachment();
    if (!attachment?.active) return;
    socket.serializeAttachment({ ...attachment, active: false });
    this.active(other(attachment.role))?.send(JSON.stringify({ type: 'left' }));
  }

  webSocketError(socket) {
    this.webSocketClose(socket);
  }
}
