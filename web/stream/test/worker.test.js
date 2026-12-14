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

test('neither a new sender nor a resume can preempt the active phone', () => {
  const { room, sender } = fixture();
  for (const query of ['', '?resume=1']) {
    assert.equal(room.fetch(new Request('https://room/sender' + query)).status, 409);
    assert.equal(room.active('sender'), sender);
  }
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
