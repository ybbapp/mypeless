import assert from 'node:assert/strict';
import { createHash, randomBytes } from 'node:crypto';
import test from 'node:test';
import { allowCandidate, lanAddress, lanSDP } from '../public/lan.js';
import { pairingCode, roomFor } from '../public/room.js';

test('a fixed 128-bit pairing code deterministically addresses the same room', async () => {
  const code = randomBytes(16).toString('hex');
  assert.match(code, pairingCode);
  assert.equal(await roomFor(code), createHash('sha256').update(code).digest('hex').slice(0, 32));
  assert.doesNotMatch(code.slice(0, 10), pairingCode);
});

test('only UDP host or peer-reflexive private candidates survive signaling', () => {
  const candidate = (address, kind = 'host') => `candidate:1 1 UDP 2122260223 ${address} 5000 typ ${kind}`;
  for (const address of ['10.1.2.3', '172.31.1.2', '192.168.1.2', '169.254.1.2', '127.0.0.1', '::1', 'fe80::1', 'fd00::1']) {
    assert.ok(lanAddress(address), address);
    assert.ok(allowCandidate(candidate(address, 'prflx')), address);
  }
  assert.ok(allowCandidate(candidate('phone.local'), true));
  for (const address of ['8.8.8.8', '172.32.1.1', '100.64.0.1', '2001:db8::1', 'phone.local']) {
    assert.ok(!allowCandidate(candidate(address)), address);
  }
  const privateLine = `a=${candidate('10.0.0.2')}`;
  const otherLines = [candidate('8.8.8.8'), candidate('10.0.0.3', 'relay'), candidate('10.0.0.4', 'srflx')];
  assert.equal(lanSDP(['v=0', privateLine, ...otherLines.map(line => 'a=' + line), ''].join('\r\n')), `v=0\r\n${privateLine}\r\n`);
});
