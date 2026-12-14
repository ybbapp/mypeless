import assert from 'node:assert/strict';
import test from 'node:test';
import { Room } from '../worker.js';

function socket(role) {
  return {
    attachment: { role, active: true }, readyState: 1, messages: [],
    serializeAttachment(value) { this.attachment = value; },
    deserializeAttachment() { return this.attachment; },
    send(raw) { this.messages.push(JSON.parse(raw)); },
    close(code) { this.code = code; this.readyState = 3; },
  };
}

function fixture() {
  const sender = socket('sender');
  const receiver = socket('receiver');
  const room = new Room({ getWebSockets: role => [role === 'sender' ? sender : receiver] });
  const send = (source, message) => room.webSocketMessage(source, JSON.stringify(message));
  return { room, sender, receiver, send };
}

test('multiple senders, resume, targeted routing and legacy fallback', t => {
  const sockets = { sender: [], receiver: [] };
  const room = new Room({
    getWebSockets: role => sockets[role],
    acceptWebSocket: (server, [role]) => sockets[role].push(server),
  });
  const original = globalThis.Response;
  t.after(() => { globalThis.Response = original; delete globalThis.WebSocketPair; });
  globalThis.Response = class extends original {
    constructor(body, options) { super(body, options.status === 101 ? {} : options); }
  };
  globalThis.WebSocketPair = class { 1 = socket(); };
  const join = path => room.fetch(new Request('https://room/' + path));
  const send = (source, message) => room.webSocketMessage(source, JSON.stringify(message));
  join('sender');
  join('sender');
  join('receiver');
  join('sender?resume=1');
  const [first, second] = sockets.sender;
  const [host] = sockets.receiver;
  const ids = sockets.sender.map(phone => phone.attachment.clientId);
  assert.equal(new Set(ids).size, 3);
  assert.deepEqual(host.messages, ids.map(clientId => ({ type: 'ready', clientId })));
  for (const phone of sockets.sender) assert.deepEqual(phone.messages, [{ type: 'ready' }]);
  send(second, { type: 'hello', clientId: ids[0] });
  assert.deepEqual(host.messages.at(-1), { type: 'hello', clientId: ids[1] });
  const ice = { type: 'candidate', candidate: { candidate: 'ice' } };
  const reset = { type: 'control', action: 'reset' };
  for (const message of [{ type: 'offer', sdp: 'offer' }, ice, reset]) {
    send(second, message);
    assert.deepEqual(host.messages.at(-1), { ...message, clientId: ids[1] });
  }
  for (const message of [{ type: 'challenge', challenge: 'nonce' }, ice, reset]) {
    send(host, { ...message, clientId: ids[1] });
    assert.deepEqual(second.messages.at(-1), message);
    assert.equal(first.messages.length, 1);
  }
  send(host, { type: 'answer', sdp: 'second', clientId: ids[1] });
  send(host, { type: 'answer', sdp: 'first' });
  assert.equal(first.messages.at(-1).sdp, 'first');
  assert.equal(second.messages.at(-1).sdp, 'second');
  for (const clientId of [null, 1, 'x'.repeat(129), 'missing', ids[1]]) {
    send(host, { type: 'access', action: 'kicked', clientId });
  }
  assert.equal(second.code, 4001);
  assert.equal(room.sockets('sender').length, 2);
  send(host, { type: 'control', action: 'reset' });
  for (const phone of room.sockets('sender')) assert.equal(phone.messages.at(-1).action, 'reset');
  room.webSocketClose(first);
  assert.deepEqual(host.messages.at(-1), { type: 'left', clientId: ids[0] });
  room.webSocketClose(host);
  join('sender');
  join('receiver?resume=1');
  assert.deepEqual(sockets.receiver.at(-1).messages, [{ type: 'ready', clientId: sockets.sender.at(-1).attachment.clientId }]);
  for (let count = 2; count < 8; count++) join('sender');
  assert.equal(join('sender?resume=1').status, 409);
  assert.equal(room.sockets('sender').length, 8);
});

test('legacy and signed offers, challenge and receiver-only rejection', () => {
  const { room, sender, receiver, send } = fixture();
  const legacy = { type: 'offer', sdp: 'v=0' };
  const signed = { ...legacy, deviceId: 'one', deviceName: 'Phone', publicKey: 'key', signature: 'sig' };
  const challenge = { type: 'challenge', challenge: 'nonce' };
  send(sender, legacy);
  send(sender, { type: 'hello' });
  send(receiver, challenge);
  send(sender, { ...signed, status: 'approved' });
  send(sender, { ...signed, deviceId: 123 });
  send(sender, { type: 'access', action: 'kicked' });
  assert.deepEqual(receiver.messages, [legacy, { type: 'hello' }, signed]);
  const reject = { type: 'access', action: 'pending' };
  send(receiver, reject);
  assert.deepEqual(sender.messages, [challenge, reject]);
  assert.equal(sender.code, 4001);
  assert.equal(room.active('sender'), undefined);
  send(sender, legacy);
  assert.equal(receiver.messages.length, 3);
});

test('worker forwards valid challenge seq and receiver busy access rejection', () => {
  const { room, sender, receiver, send } = fixture();
  send(sender, { type: 'hello', seq: 4 });
  send(sender, { type: 'hello', seq: -1 });
  send(receiver, { type: 'challenge', challenge: 'nonce-4', seq: 4 });
  send(receiver, { type: 'challenge', challenge: 'nonce-bad', seq: 'oops' });
  assert.deepEqual(receiver.messages, [{ type: 'hello', seq: 4 }, { type: 'hello' }]);
  assert.deepEqual(sender.messages, [
    { type: 'challenge', challenge: 'nonce-4', seq: 4 },
    { type: 'challenge', challenge: 'nonce-bad' },
  ]);
  const busy = { type: 'access', action: 'busy' };
  send(receiver, busy);
  assert.deepEqual(sender.messages.at(-1), busy);
  assert.equal(sender.code, 4001);
  assert.equal(room.active('sender'), undefined);
});
