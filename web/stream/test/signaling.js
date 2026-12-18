import assert from 'node:assert/strict';
import { once } from 'node:events';
import { request as http } from 'node:http';
import { request as https } from 'node:https';
import { randomBytes } from 'node:crypto';
import { roomFor, signalProtocol } from '../public/room.js';

const base = process.argv[2] ?? 'http://127.0.0.1:18765';
const sockets = [];
const timeout = 20000;
const id = randomBytes(16).toString('hex');
const room = await roomFor(id);

function endpoint(role, roomID = room) {
  const url = new URL('/api/room/' + roomID + '/ws', base);
  url.search = new URLSearchParams({ role });
  return url;
}

function handshakeStatus(url, credential = id) {
  return new Promise((resolve, reject) => {
    const request = (url.protocol === 'https:' ? https : http)(url, {
      headers: {
        Upgrade: 'websocket', Connection: 'Upgrade', 'Sec-WebSocket-Version': '13',
        'Sec-WebSocket-Key': 'dGhlIHNhbXBsZSBub25jZQ==',
        'Sec-WebSocket-Protocol': `${signalProtocol}, ${credential}`,
      },
    }, res => {
      res.resume();
      resolve(res.statusCode);
    });
    request.on('upgrade', (res, socket) => {
      socket.destroy();
      resolve(res.statusCode);
    });
    request.on('error', reject);
    request.setTimeout(timeout, () => request.destroy(new Error('Handshake timed out for role ' + url.searchParams.get('role'))));
    request.end();
  });
}

async function connect(role, resume = false) {
  const url = endpoint(role);
  if (resume) url.searchParams.set('resume', '1');
  url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
  const socket = new WebSocket(url, [signalProtocol, id]);
  sockets.push(socket);
  const events = [];
  socket.addEventListener('message', event => events.push(JSON.parse(event.data)));
  await once(socket, 'open', { signal: AbortSignal.timeout(timeout) });
  assert.equal(socket.protocol, signalProtocol);
  return {
    socket,
    send: message => socket.send(JSON.stringify(message)),
    async next() {
      if (!events.length) await once(socket, 'message', { signal: AbortSignal.timeout(timeout) });
      return events.shift();
    },
  };
}

try {
  const health = await fetch(new URL('/api/health', base), { signal: AbortSignal.timeout(timeout) });
  assert.equal(health.status, 200);
  assert.deepEqual(await health.json(), { ok: true, service: 'mypeless-stream' });
  const home = await fetch(new URL('/', base), { redirect: 'manual', signal: AbortSignal.timeout(timeout) });
  assert.equal(home.status, 200, '/');
  const homeHtml = await home.text();
  assert.match(homeHtml, /href="\/download"/, '/');
  assert.match(homeHtml, /href="\/mic"/, '/');

  const releaseRes = await fetch(new URL('/api/release', base), { signal: AbortSignal.timeout(timeout) });
  assert.equal(releaseRes.status, 200, '/api/release');
  const release = await releaseRes.json();
  assert.match(release.tag ?? '', /^v\d+\.\d+\.\d+/, '/api/release tag');
  assert.match(release.dmg?.name ?? '', /\.(zip|dmg)$/i, '/api/release macos asset');

  for (const path of ['/mic', '/m']) {
    const page = await fetch(new URL(path, base), { redirect: 'manual', signal: AbortSignal.timeout(timeout) });
    assert.equal(page.status, 200, path);
    assert.match(await page.text(), /在电脑上打开 Mypeless → 首页 → 手机遥控/, path);
  }
  assert.equal(await handshakeStatus(endpoint('sender', 'invalid')), 400);
  assert.equal(await handshakeStatus(endpoint('unknown')), 400);
  assert.equal(await handshakeStatus(endpoint('sender'), 'invalid'), 401);
  assert.equal(await handshakeStatus(endpoint('sender'), (id[0] === '0' ? '1' : '0') + id.slice(1)), 403);

  const receiver = await connect('receiver');
  const sender = await connect('sender');
  assert.deepEqual(await receiver.next(), { type: 'ready' });
  assert.deepEqual(await sender.next(), { type: 'ready' });
  const keepalive = { type: 'keepalive' };
  sender.send(keepalive);
  assert.deepEqual(await sender.next(), keepalive);
  receiver.send(keepalive);
  assert.deepEqual(await receiver.next(), keepalive);
  const offer = { type: 'offer', sdp: 'v=0\r\n' };
  const answer = { type: 'answer', sdp: 'v=0\r\n' };
  const candidate = { type: 'candidate', candidate: { candidate: 'candidate:1 1 UDP 2122260223 192.0.2.1 5000 typ host', sdpMid: '0', sdpMLineIndex: 0 } };
  // Invalid messages and binary payloads are ignored before the valid offer.
  sender.socket.send(new Uint8Array(640));
  sender.send({ type: 'answer', sdp: 'wrong role' });
  sender.send(offer);
  assert.deepEqual(await receiver.next(), offer);
  receiver.send(answer);
  assert.deepEqual(await sender.next(), answer);
  sender.send(candidate);
  assert.deepEqual(await receiver.next(), candidate);
  receiver.send(candidate);
  assert.deepEqual(await sender.next(), candidate);
  const reset = { type: 'control', action: 'reset' };
  sender.send(reset);
  assert.deepEqual(await receiver.next(), reset);

  const oldClose = once(sender.socket, 'close', { signal: AbortSignal.timeout(timeout) });
  const replacement = await connect('sender');
  assert.equal((await oldClose)[0].code, 4001);
  assert.deepEqual(await replacement.next(), { type: 'ready' });
  assert.deepEqual(await receiver.next(), { type: 'ready' });
  replacement.send(offer);
  assert.deepEqual(await receiver.next(), offer);
  const replacementClose = once(replacement.socket, 'close', { signal: AbortSignal.timeout(timeout) });
  replacement.socket.close(1000);
  assert.deepEqual(await receiver.next(), { type: 'left' });
  assert.equal((await replacementClose)[0].wasClean, true);
  const resumed = await connect('sender', true);
  // These responses also act as ordering barriers. A ready or forwarded
  // heartbeat ahead of either response would make the assertion fail.
  resumed.send(keepalive);
  assert.deepEqual(await resumed.next(), keepalive);
  resumed.send(candidate);
  assert.deepEqual(await receiver.next(), candidate);
  const resumeClose = once(receiver.socket, 'close', { signal: AbortSignal.timeout(timeout) });
  const resumedReceiver = await connect('receiver', true);
  assert.equal((await resumeClose)[0].code, 4001);
  resumedReceiver.send(keepalive);
  assert.deepEqual(await resumedReceiver.next(), keepalive);
  resumedReceiver.send(answer);
  assert.deepEqual(await resumed.next(), answer);

  resumedReceiver.socket.close();
  assert.deepEqual(await resumed.next(), { type: 'left' });
  resumed.socket.close();
  await once(resumed.socket, 'close', { signal: AbortSignal.timeout(timeout) });
  const waiting = await connect('sender');
  const offlineReceiver = await connect('receiver', true);
  assert.deepEqual(await waiting.next(), { type: 'ready' });
  assert.deepEqual(await offlineReceiver.next(), { type: 'ready' });
  console.log(base + ' — pages, health, credential rejection, signaling, keepalive, resume and replacement passed');
} finally {
  for (const socket of sockets) socket.close();
}
