import { pairingCode, roomFor, signalProtocol } from './public/room.js';

const roles = ['receiver', 'sender'];
const other = role => role === 'receiver' ? 'sender' : 'receiver';
const response = (body, status) => new Response(body, { status, headers: { 'Cache-Control': 'no-store' } });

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
    const [protocol, id, ...extra] = (request.headers.get('Sec-WebSocket-Protocol') ?? '').split(',').map(value => value.trim());
    if (!pairingCode.test(room) || !roles.includes(role) || url.searchParams.getAll('role').length !== 1) {
      return response('Invalid room or role', 400);
    }
    if (protocol !== signalProtocol || !pairingCode.test(id ?? '') || extra.length) {
      return response('Invalid credential', 401);
    }
    if (await roomFor(id) !== room) return response('Invalid credential', 403);
    const origin = request.headers.get('Origin');
    if (origin && origin !== url.origin) return response('Invalid origin', 403);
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
