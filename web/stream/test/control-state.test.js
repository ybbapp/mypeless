import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import { createCaptionInbox } from '../public/caption.js';
import { deriveDictationControls } from '../public/remote.js';
import { classifySocketClose } from '../public/device-auth.js';
import {
  deriveControlBanner,
  deriveViewModel,
  handleControlMessage,
  initialControlState,
  themeColorForState,
} from '../public/ui-state.js';

const snapshot = {
  type: 'control-state', isController: false,
  devices: [
    { deviceId: 'dev-a', deviceName: ' iPhone ', isController: true },
    { deviceId: 'dev-b', deviceName: 'Safari', isController: false },
  ],
};
const pendingRequest = { deviceId: 'dev-b', remainingMs: 3000, totalMs: 3000 };
const observer = handleControlMessage(initialControlState(), snapshot, 0).state;

test('legacy hosts and fresh peers start with control and no countdown', () => {
  const fresh = initialControlState();
  assert.equal(fresh.isController, true);
  assert.equal(fresh.connectedCount, 1);
  assert.equal(deriveControlBanner(fresh, 0), null);
  assert.equal(handleControlMessage(fresh, { type: 'host-info' }, 0), null);
  assert.equal(handleControlMessage(observer, { ...snapshot, isController: 'false' }, 0), null);
  assert.equal(initialControlState().pendingRequest, null);
});

test('snapshot normalizes devices, counts and missing or invalid pending fields', () => {
  assert.equal(observer.controllerDeviceId, 'dev-a');
  assert.equal(observer.controllerName, 'iPhone');
  assert.equal(observer.connectedCount, 2);
  const { state } = handleControlMessage(observer, {
    ...snapshot, connectedCount: 4, controllerName: ' Mac ', devices: [null, {}],
    isRequester: true, pendingRequest: { ...pendingRequest, remainingMs: 'bad' },
  }, 100);
  assert.equal(state.connectedCount, 4);
  assert.equal(state.controllerName, 'Mac');
  assert.deepEqual(state.devices, []);
  assert.equal(state.pendingRequest, null);
  assert.equal(state.isRequester, false);
});

test('duplicate device names get short IDs, extending when four digit suffixes collide', () => {
  const result = handleControlMessage(initialControlState(), {
    type: 'control-state', isController: true,
    devices: [
      { deviceId: 'device-a3f2', deviceName: 'iPhone 17' },
      { deviceId: 'device-b3f2', deviceName: 'iPhone 17' },
    ],
  }, 0).state;
  assert.deepEqual(result.devices.map(device => device.deviceName), ['iPhone 17 · a3f2', 'iPhone 17 · b3f2']);
});

test('request and cancel follow host snapshots, using a local deadline without granting control', () => {
  const idle = deriveControlBanner(observer, 0);
  assert.equal(idle.text, '当前由 iPhone 控制（共 2 台设备在线）');
  assert.deepEqual(idle.command, { type: 'request-control' });
  const { state } = handleControlMessage(observer, { ...snapshot, isRequester: true, pendingRequest }, 123);
  assert.equal(state.pendingRequest.expiresAt, 3123);
  for (const [now, seconds] of [[123, 3], [1122, 3], [1123, 2], [2123, 1]]) {
    const banner = deriveControlBanner(state, now);
    assert.equal(banner.label, `${seconds} 秒后切换控制…（取消）`);
    assert.deepEqual(banner.command, { type: 'cancel-control-request' });
  }
  assert.equal(deriveControlBanner(state, 1122).nextTick, 1);
  const expired = deriveControlBanner(state, 4000);
  assert.equal(expired.nextTick, 0);
  assert.equal(expired.label, '正在切换…（取消）');
  assert.equal(state.isController, false);
  const canceled = handleControlMessage(state, snapshot, 1500);
  assert.deepEqual(deriveControlBanner(canceled.state, 1500), idle);
});

test('only the owner can yield, only the requester can cancel, and takeover needs confirmation', () => {
  const request = { ...snapshot, pendingRequest: { ...pendingRequest, remainingMs: 1450 } };
  const owner = handleControlMessage(initialControlState(), { ...request, isController: true }, 500).state;
  const banner = deriveControlBanner(owner, 500);
  assert.equal(banner.text, 'Safari · dev-b 正在请求控制，2 秒后自动切换');
  assert.equal(banner.nextTick, 450);
  assert.deepEqual(banner.command, { type: 'yield-control' });
  const other = handleControlMessage(observer, request, 500).state;
  assert.equal(deriveControlBanner(other, 500).label, '请求控制');
  const lost = handleControlMessage(owner, snapshot, 600);
  assert.equal(lost.state.isController, false);
  const grant = { type: 'control-state', isController: true, connectedCount: 2 };
  const gained = handleControlMessage(lost.state, grant, 700);
  assert.equal(gained.notice, '已接管控制权');
  assert.equal(deriveControlBanner(gained.state, 700), null);
  assert.equal(handleControlMessage(gained.state, grant, 701).notice, '');
});

test('not_controller prompts a request rather than an accessibility fix', () => {
  const error = { type: 'remote-error', code: 'not_controller' };
  const { state, notice } = handleControlMessage(initialControlState(), error, 0);
  assert.equal(state.isController, false);
  assert.match(notice, /请求控制/);
  assert.doesNotMatch(notice, /辅助功能/);
  assert.equal(deriveControlBanner(state, 0).label, '请求控制');
  assert.equal(handleControlMessage(state, { ...error, code: 'disabled' }, 0), null);
});

test('409 remains a capacity fallback, not the normal second-device state', () => {
  const busy = classifySocketClose({ httpStatus: 409 });
  assert.equal(busy.phase, 'room-busy');
  assert.equal(deriveViewModel({ phase: busy.phase }).statusLabel, '连接数已达上限');
});

test('control UI uses theme tokens, keeps OLED black and avoids unsafe DOM writes', () => {
  const read = file => readFileSync(new URL(`../public/${file}`, import.meta.url), 'utf8');
  for (const file of ['mic.html', 'app.js', 'ui-state.js', 'style.css']) {
    assert.doesNotMatch(read(file), /\b(?:innerHTML|outerHTML|insertAdjacentHTML)\b|\.style\.|\bstyle\s*=/i, file);
  }
  assert.match(read('mic.html'), /id="control-banner"[\s\S]*id="control-action"[\s\S]*id="trackpad"/);
  assert.match(read('style.css'), /\.control-banner\s*\{[^}]*var\(--accent-soft\)[^}]*var\(--text\)/);
  for (const [theme, color] of [['dark', '#090c11'], ['light', '#f2f5f9']]) {
    assert.equal(themeColorForState({ theme }), color);
    assert.equal(themeColorForState({ theme, blackout: true }), '#000000');
  }
});

test('captions wait for control and PCM and stay scoped to the peer', () => {
  const inbox = createCaptionInbox();
  const listening = { type: 'caption', phase: 'listening' };
  assert.equal(inbox.take(false, 'open', listening), null);
  assert.equal(inbox.take(true, 'connecting'), null);
  const replay = inbox.take(true, 'open');
  assert.equal(deriveDictationControls({ captionPhase: replay.phase }).primary.action, 'stop');
  assert.equal(inbox.take(false, 'open', listening), null);
  assert.equal(inbox.take(false, 'open', { type: 'caption', phase: 'idle' }), null);
  assert.equal(inbox.take(true, 'open').phase, 'idle');
  const reconnect = createCaptionInbox();
  assert.equal(reconnect.take(true, 'open'), null);
  assert.equal(reconnect.take(true, 'open', listening), listening);
});
