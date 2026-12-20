import { pairingCode, roomFor, signalProtocol } from './public/room.js';
import {
  AUTH_RATE_LIMIT_WINDOW_MS,
  GITHUB_REPO,
  authRateLimiter,
  getLatestRelease,
  isTrustedGitHubUrl,
  safeFileName,
  timingSafeEqualStrings,
} from './lib.js';

const roles = ['receiver', 'sender'];
const other = role => role === 'receiver' ? 'sender' : 'receiver';
const DOWNLOAD_ASSET_ROUTES = new Map([
  ['/download', 'macos'],
  ['/download/', 'macos'],
  ['/download/macos', 'macos'],
  ['/download/latest', 'macos'],
  ['/download/windows', 'windows'],
  ['/download/windows/portable', 'windows-portable'],
  ['/download/android', 'android'],
]);
const DOWNLOAD_PAGE_PATHS = new Set(['/dl', '/dl/', '/downloads', '/downloads/', '/downloads.html']);
export const WEB_APP_VERSION = '0.3.003.20261221';
export const MIN_APP_VERSION = '0.1.9';
export const LATEST_APP_VERSION = '0.2.5';
export const MIN_HOST_PROTOCOL = 1;

function withNoStoreHTML(res) {
  const headers = new Headers(res.headers);
  headers.set('Cache-Control', 'no-cache, no-store, must-revalidate');
  headers.set('Pragma', 'no-cache');
  return new Response(res.body, {
    status: res.status,
    statusText: res.statusText,
    headers,
  });
}

const response = (body, status, extraHeaders) => new Response(body, {
  status,
  headers: { 'Cache-Control': 'no-store', ...extraHeaders },
});

const tooManyRequestsResponse = () => response('Too Many Requests', 429, {
  'Retry-After': String(Math.ceil(AUTH_RATE_LIMIT_WINDOW_MS / 1000)),
});

function clientIPFrom(request) {
  const ip = request.headers.get('CF-Connecting-IP')?.trim();
  return ip || 'unknown';
}

function selectDownloadAsset(release, target) {
  switch (target) {
    case 'windows': {
      const asset = release?.platforms?.windows;
      if (!asset) return null;
      return {
        asset,
        contentType: 'application/vnd.microsoft.portable-executable',
        fallbackName: 'mypeless-setup.exe',
        ext: '.exe',
      };
    }
    case 'windows-portable': {
      const asset = release?.platforms?.windows?.portable || release?.platforms?.windows;
      if (!asset) return null;
      return {
        asset,
        contentType: 'application/vnd.microsoft.portable-executable',
        fallbackName: 'mypeless-win.exe',
        ext: '.exe',
      };
    }
    case 'android': {
      const asset = release?.platforms?.android;
      if (!asset) return null;
      return {
        asset,
        contentType: 'application/vnd.android.package-archive',
        fallbackName: 'mypeless-remote.apk',
        ext: '.apk',
      };
    }
    default: {
      const asset = release?.platforms?.macos || release?.dmg;
      if (!asset) return null;
      const isDmg = /\.dmg$/i.test(asset.name || '') || /\.dmg(?:$|[?#])/i.test(asset.url || '');
      return {
        asset,
        contentType: isDmg ? 'application/x-apple-diskimage' : 'application/zip',
        fallbackName: isDmg ? 'mypeless-macos.dmg' : 'mypeless-macos.zip',
        ext: isDmg ? '.dmg' : '.zip',
      };
    }
  }
}

async function handleDownload(request, url, target, fetchFn = fetch) {
  if (request.method !== 'GET' && request.method !== 'HEAD') {
    return response('Method not allowed', 405);
  }
  const release = await getLatestRelease({ fetchFn });
  const selected = selectDownloadAsset(release, target);
  const targetUrl = selected?.asset?.url;
  if (!isTrustedGitHubUrl(targetUrl)) {
    return Response.redirect(`https://github.com/${GITHUB_REPO}/releases/latest`, 302);
  }
  if (url.searchParams.get('direct') === '1') {
    return new Response(null, {
      status: 302,
      headers: {
        Location: targetUrl,
        'Cache-Control': 'public, max-age=300',
        'X-Mypeless-Version': release.tag,
      },
    });
  }
  try {
    const upstream = await fetchFn(targetUrl, {
      method: request.method,
      redirect: 'follow',
      headers: { 'User-Agent': 'mypeless-web' },
      cf: { cacheTtl: 3600, cacheEverything: true },
    });
    if (!upstream.ok) {
      return Response.redirect(targetUrl, 302);
    }
    const headers = new Headers();
    headers.set('Content-Type', selected.contentType);
    headers.set(
      'Content-Disposition',
      `attachment; filename="${safeFileName(selected.asset.name, selected.fallbackName, selected.ext)}"`,
    );
    headers.set('Cache-Control', 'public, max-age=3600');
    headers.set('X-Content-Type-Options', 'nosniff');
    headers.set('X-Mypeless-Version', release.tag);
    const contentLength = upstream.headers.get('Content-Length');
    if (contentLength) headers.set('Content-Length', contentLength);
    const etag = upstream.headers.get('ETag');
    if (etag) headers.set('ETag', etag);
    return new Response(request.method === 'HEAD' ? null : upstream.body, {
      status: 200,
      headers,
    });
  } catch {
    return Response.redirect(targetUrl, 302);
  }
}

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    const fetchFn = env?.FETCH ?? fetch;
    if (url.pathname === '/api/health' && request.method === 'GET') {
      return Response.json(
        {
          ok: true,
          service: 'mypeless-stream',
          version: WEB_APP_VERSION,
          minAppVersion: MIN_APP_VERSION,
          latestAppVersion: LATEST_APP_VERSION,
          minHostProtocol: MIN_HOST_PROTOCOL,
        },
        { headers: { 'Cache-Control': 'no-store' } },
      );
    }
    if (url.pathname === '/api/release') {
      if (request.method !== 'GET' && request.method !== 'HEAD') {
        return response('Method not allowed', 405);
      }
      const release = await getLatestRelease({ fetchFn });
      return Response.json(release, {
        headers: { 'Cache-Control': 'public, max-age=300, stale-while-revalidate=3600' },
      });
    }
    if (DOWNLOAD_PAGE_PATHS.has(url.pathname)) {
      const target = new Request(new URL('/downloads', url), request);
      return withNoStoreHTML(await env.ASSETS.fetch(target));
    }
    if (DOWNLOAD_ASSET_ROUTES.has(url.pathname)) {
      return handleDownload(request, url, DOWNLOAD_ASSET_ROUTES.get(url.pathname), fetchFn);
    }
    if (url.pathname === '/m' || url.pathname === '/mic' || url.pathname === '/mic.html') {
      const target = url.pathname === '/m' ? new Request(new URL('/mic', url), request) : request;
      return withNoStoreHTML(await env.ASSETS.fetch(target));
    }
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

  sockets(role) {
    return this.ctx.getWebSockets(role).filter(socket => socket.readyState === 1 && socket.deserializeAttachment()?.active);
  }

  active(role, clientId) {
    return this.sockets(role).find(socket => clientId === undefined || socket.deserializeAttachment().clientId === clientId);
  }

  fetch(request) {
    const url = new URL(request.url);
    const role = url.pathname.slice(1);
    const previous = role === 'receiver' && this.active(role);
    if (role === 'sender' && this.sockets(role).length >= 8) {
      return response('Room busy', 409);
    }
    if (previous) {
      previous.serializeAttachment({ role, active: false });
      previous.close(4001, 'Replaced');
    }
    const pair = new WebSocketPair();
    const server = pair[1];
    this.ctx.acceptWebSocket(server, [role]);
    const peers = this.sockets(other(role));
    const resume = role === 'receiver' && url.searchParams.get('resume') === '1';
    const clientId = role === 'sender' ? crypto.randomUUID() : undefined;
    server.serializeAttachment({ role, clientId, active: true, waiting: !peers.length });
    for (const peer of peers) {
      if (resume && !peer.deserializeAttachment().waiting) continue;
      const [sender, receiver] = role === 'sender' ? [server, peer] : [peer, server];
      const info = sender.deserializeAttachment();
      sender.serializeAttachment({ ...info, waiting: false });
      receiver.send(JSON.stringify({ type: 'ready', clientId: info.clientId }));
      sender.send('{"type":"ready"}');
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
    if (role === 'receiver' && 'clientId' in msg && (typeof msg.clientId !== 'string' || msg.clientId.length > 128)) return;
    if (role === 'receiver' && type === 'access' && ['pending', 'denied', 'kicked', 'busy'].includes(msg.action)) {
      const sender = this.active('sender', msg.clientId);
      if (sender) {
        sender.serializeAttachment({ role: 'sender', active: false });
        sender.send(JSON.stringify({ type, action: msg.action }));
        sender.close(4001, msg.action);
      }
      return;
    }
    if (((type === 'offer' && role === 'sender') || (type === 'answer' && role === 'receiver')) && typeof sdp === 'string') {
      outgoing = { type, sdp };
      if (type === 'offer') {
        for (const field of ['deviceId', 'deviceName', 'publicKey', 'signature']) {
          if (!(field in msg)) continue;
          if (typeof msg[field] !== 'string' || !msg[field] || msg[field].length > 256) return;
          outgoing[field] = msg[field];
        }
      }
    } else if (role === 'sender' && type === 'hello') {
      outgoing = { type };
      if (Number.isInteger(msg.seq) && msg.seq > 0 && msg.seq <= Number.MAX_SAFE_INTEGER) {
        outgoing.seq = msg.seq;
      }
    } else if (role === 'receiver' && type === 'challenge' && typeof msg.challenge === 'string' && msg.challenge.length <= 128) {
      outgoing = { type, challenge: msg.challenge };
      if (Number.isInteger(msg.seq) && msg.seq > 0 && msg.seq <= Number.MAX_SAFE_INTEGER) {
        outgoing.seq = msg.seq;
      }
    } else if (type === 'candidate' && typeof candidate?.candidate === 'string') {
      const { sdpMid, sdpMLineIndex, usernameFragment } = candidate;
      if ((sdpMid != null && typeof sdpMid !== 'string') ||
          (sdpMLineIndex != null && (!Number.isInteger(sdpMLineIndex) || sdpMLineIndex < 0)) ||
          (usernameFragment != null && typeof usernameFragment !== 'string')) return;
      outgoing = { type, candidate: { candidate: candidate.candidate, sdpMid, sdpMLineIndex, usernameFragment } };
    } else if (type === 'control' && ['reset'].includes(msg.action)) {
      outgoing = { type, action: msg.action };
    } else if (type === 'left') {
      outgoing = { type };
    }
    if (!outgoing) return;
    if (role === 'sender') {
      this.active('receiver')?.send(JSON.stringify({ ...outgoing, clientId: attachment.clientId }));
    } else if (msg.clientId === undefined && (type === 'control' || type === 'left')) {
      for (const peer of this.sockets('sender')) peer.send(JSON.stringify(outgoing));
    } else {
      this.active('sender', msg.clientId)?.send(JSON.stringify(outgoing));
    }
  }

  webSocketClose(socket) {
    // Hibernatable sockets can require an explicit reply to the close frame.
    if (socket.readyState === 2) socket.close();
    const attachment = socket.deserializeAttachment();
    if (!attachment?.active) return;
    socket.serializeAttachment({ ...attachment, active: false });
    for (const peer of this.sockets(other(attachment.role))) {
      peer.send(JSON.stringify({ type: 'left', clientId: attachment.clientId }));
    }
  }

  webSocketError(socket) {
    this.webSocketClose(socket);
  }
}
