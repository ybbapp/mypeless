import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import test from 'node:test';
import worker from '../worker.js';
import {
  METER_BARS,
  OLED_IDLE_MS,
  OLED_PREF_KEY,
  OLED_SHIFT_COLS,
  OLED_SHIFT_INTERVAL_MS,
  OLED_SHIFT_MAX_X,
  OLED_SHIFT_MAX_Y,
  OLED_SHIFT_ROWS,
  activeBarCount,
  canEnterBlackout,
  computePixelShift,
  deriveBlackoutState,
  deriveViewModel,
  frameLevel,
  parsePairingInput,
  readAutoBlackoutPref,
  smoothLevel,
  writeAutoBlackoutPref,
} from '../public/ui-state.js';

test('parsePairingInput accepts raw codes, uppercase hex, hashes, and full invite URLs', () => {
  const code = '0123456789abcdef0123456789abcdef';
  assert.equal(parsePairingInput(code), code);
  assert.equal(parsePairingInput(`  ${code.toUpperCase()}  `), code);
  assert.equal(parsePairingInput(`#id=${code}`), code);
  assert.equal(parsePairingInput(`https://mypeless.ybbapp.com/m#id=${code.toUpperCase()}`), code);
  assert.equal(parsePairingInput('not-a-code'), null);
  assert.equal(parsePairingInput(code.slice(0, 31)), null);
  assert.equal(parsePairingInput(''), null);
});

test('frameLevel and meter smoothing map silence, speech, and peaks cleanly', () => {
  const silent = new Int16Array(320);
  assert.equal(frameLevel(silent.buffer), 0);
  assert.equal(activeBarCount(0), 0);

  const speech = new Int16Array(320);
  for (let i = 0; i < speech.length; i++) speech[i] = Math.round(Math.sin(i / 5) * 4000);
  const speechLevel = frameLevel(speech.buffer);
  assert.ok(speechLevel > 0.3 && speechLevel < 0.9, `expected mid speech level, got ${speechLevel}`);
  const bars = activeBarCount(speechLevel, METER_BARS);
  assert.ok(bars >= 6 && bars <= 18, `expected mid bar count, got ${bars}`);

  const peak = new Int16Array(320).fill(32767);
  assert.equal(frameLevel(peak.buffer), 1);
  assert.equal(activeBarCount(1, METER_BARS), METER_BARS);

  const rising = smoothLevel(0, 1);
  const falling = smoothLevel(1, 0);
  assert.ok(rising > 0.5, 'attack should respond quickly');
  assert.ok(falling > 0.5 && falling < 1, 'release should decay smoothly');
  assert.equal(smoothLevel(0.01, 0), 0);
});

test('deriveViewModel enforces clear button labels across every connection state', () => {
  const initial = deriveViewModel({ phase: 'idle', hasConnectedOnce: false });
  assert.equal(initial.primaryLabel, '连接麦克风');
  assert.equal(initial.primaryDisabled, false);
  assert.equal(initial.showLiveControls, false);

  const connecting = deriveViewModel({ phase: 'connecting', hasConnectedOnce: false });
  assert.equal(connecting.primaryLabel, '正在连接…');
  assert.equal(connecting.primaryDisabled, true);
  assert.equal(connecting.showDisconnect, true);

  const waiting = deriveViewModel({ phase: 'waiting', muted: false, hasConnectedOnce: true });
  assert.equal(waiting.statusLabel, '等待 Mac 开启');
  assert.equal(waiting.showPrimaryAction, false);
  assert.equal(waiting.showLiveControls, true);
  assert.equal(waiting.muteLabel, '暂停静音');

  const live = deriveViewModel({ phase: 'connected', muted: false, hasConnectedOnce: true });
  assert.equal(live.statusLabel, '已连接，正在收音');
  assert.equal(live.tone, 'live');
  assert.equal(live.muteLabel, '暂停静音');
  assert.equal(live.showResumeBanner, false);

  const muted = deriveViewModel({ phase: 'connected', muted: true, hasConnectedOnce: true });
  assert.equal(muted.statusLabel, '已静音');
  assert.equal(muted.tone, 'muted');
  assert.equal(muted.muteLabel, '恢复收音');

  const suspendedAudio = deriveViewModel({ phase: 'connected', needsAudioGesture: true });
  assert.equal(suspendedAudio.showResumeBanner, true);
  assert.equal(suspendedAudio.resumeBannerLabel, '轻点一下，开启麦克风并保持常亮');

  const gestureOnly = deriveViewModel({ phase: 'gesture', hasConnectedOnce: false });
  assert.equal(gestureOnly.primaryLabel, '轻点一下，开启麦克风并保持常亮');
  assert.equal(gestureOnly.primaryVariant, 'attention');

  const disconnectedBeforeConnect = deriveViewModel({ phase: 'disconnected', hasConnectedOnce: false });
  assert.equal(disconnectedBeforeConnect.primaryLabel, '连接麦克风');

  const disconnectedAfterConnect = deriveViewModel({ phase: 'disconnected', hasConnectedOnce: true });
  assert.equal(disconnectedAfterConnect.primaryLabel, '重新连接');

  const replaced = deriveViewModel({ phase: 'replaced', hasConnectedOnce: true });
  assert.equal(replaced.statusLabel, '已断开');
  assert.equal(replaced.primaryLabel, '切回本页连接');
  assert.equal(replaced.showLiveControls, false);
  assert.equal(replaced.showBlackoutButton, false);

  assert.equal(live.showBlackoutButton, true);
  assert.equal(muted.showBlackoutButton, true);
  assert.equal(waiting.showBlackoutButton, false);
  assert.equal(suspendedAudio.showBlackoutButton, false);
});

test('OLED blackout eligibility only allows connected/muted foreground states without gesture or error blockers', () => {
  assert.equal(OLED_IDLE_MS, 30_000);
  assert.ok(OLED_SHIFT_INTERVAL_MS >= 45_000 && OLED_SHIFT_INTERVAL_MS <= 60_000);

  const live = deriveBlackoutState({ phase: 'connected', muted: false, hasPairId: true, visible: true, autoEnabled: true });
  assert.equal(live.eligible, true);
  assert.equal(live.shouldAutoArm, true);
  assert.equal(live.showManualButton, true);
  assert.equal(live.shouldExit, false);
  assert.equal(live.tone, 'live');
  assert.equal(live.statusText, '正在收音 · 局域网直连');
  assert.equal(live.wakeHintText, '轻点任意位置唤醒');

  const mutedConnected = deriveBlackoutState({ phase: 'connected', muted: true, hasPairId: true, visible: true, autoEnabled: true });
  assert.equal(mutedConnected.eligible, true);
  assert.equal(mutedConnected.shouldAutoArm, true);
  assert.equal(mutedConnected.tone, 'muted');
  assert.equal(mutedConnected.statusText, '已静音');

  const mutedPhase = deriveBlackoutState({ phase: 'muted', hasPairId: true, visible: true, autoEnabled: true });
  assert.equal(mutedPhase.eligible, true);
  assert.equal(mutedPhase.tone, 'muted');
  assert.equal(mutedPhase.statusText, '已静音');

  const manualOnly = deriveBlackoutState({ phase: 'connected', autoEnabled: false, active: true });
  assert.equal(manualOnly.eligible, true);
  assert.equal(manualOnly.shouldAutoArm, false);
  assert.equal(manualOnly.shouldStayActive, true);
  assert.equal(manualOnly.shouldExit, false);
  assert.equal(manualOnly.showManualButton, true);

  for (const blockedPhase of ['idle', 'connecting', 'waiting', 'gesture', 'disconnected', 'replaced', 'error']) {
    assert.equal(canEnterBlackout({ phase: blockedPhase }), false, `phase=${blockedPhase} should block blackout`);
    const activeState = deriveBlackoutState({ phase: blockedPhase, active: true });
    assert.equal(activeState.eligible, false, `phase=${blockedPhase}`);
    assert.equal(activeState.shouldExit, true, `phase=${blockedPhase} should auto-exit active blackout`);
  }

  for (const blocker of [
    { needsGesture: true },
    { needsAudioGesture: true },
    { needsWakeGesture: true },
    { contextSuspended: true },
    { micEnded: true },
    { hasError: true },
    { hasPairId: false },
    { visible: false },
  ]) {
    const label = JSON.stringify(blocker);
    assert.equal(canEnterBlackout({ phase: 'connected', ...blocker }), false, `${label} should block blackout`);
    const activeState = deriveBlackoutState({ phase: 'connected', active: true, ...blocker });
    assert.equal(activeState.shouldExit, true, `${label} should auto-exit active blackout`);
    assert.equal(activeState.shouldAutoArm, false, `${label} should not arm auto blackout`);
  }
});

test('auto-blackout preference defaults to enabled and survives storage errors safely', () => {
  const store = new Map();
  const fakeStorage = {
    getItem: key => (store.has(key) ? store.get(key) : null),
    setItem: (key, value) => { store.set(key, String(value)); },
  };
  assert.equal(readAutoBlackoutPref(fakeStorage), true);
  assert.equal(writeAutoBlackoutPref(fakeStorage, false), true);
  assert.equal(store.get(OLED_PREF_KEY), '0');
  assert.equal(readAutoBlackoutPref(fakeStorage), false);
  assert.equal(writeAutoBlackoutPref(fakeStorage, true), true);
  assert.equal(readAutoBlackoutPref(fakeStorage), true);

  const throwingStorage = {
    getItem() { throw new Error('SecurityError'); },
    setItem() { throw new Error('QuotaExceededError'); },
  };
  assert.equal(readAutoBlackoutPref(throwingStorage), true);
  assert.equal(readAutoBlackoutPref(null), true);
  assert.equal(writeAutoBlackoutPref(throwingStorage, false), false);
});

test('computePixelShift stays bounded within safe area and shifts position every step', () => {
  const totalCells = OLED_SHIFT_COLS * OLED_SHIFT_ROWS;
  const seen = new Set();
  let previous = null;

  for (let step = 0; step < totalCells; step++) {
    const shift = computePixelShift(step, { seed: 3 });
    assert.ok(shift.x >= -OLED_SHIFT_MAX_X && shift.x <= OLED_SHIFT_MAX_X, `x out of bounds: ${shift.x}`);
    assert.ok(shift.y >= -OLED_SHIFT_MAX_Y && shift.y <= OLED_SHIFT_MAX_Y, `y out of bounds: ${shift.y}`);
    assert.ok(shift.col >= -Math.floor(OLED_SHIFT_COLS / 2) && shift.col <= Math.floor(OLED_SHIFT_COLS / 2));
    assert.ok(shift.row >= -Math.floor(OLED_SHIFT_ROWS / 2) && shift.row <= Math.floor(OLED_SHIFT_ROWS / 2));
    if (previous) {
      assert.notEqual(`${shift.x},${shift.y}`, `${previous.x},${previous.y}`, `step ${step} must move away from previous pixel position`);
      assert.notEqual(shift.x, previous.x, `step ${step} should shift horizontally`);
      assert.notEqual(shift.y, previous.y, `step ${step} should shift vertically`);
    }
    seen.add(`${shift.x},${shift.y}`);
    previous = shift;
  }

  assert.equal(seen.size, totalCells, 'pixel shift should visit every safe-area slot before repeating');
  assert.notDeepEqual(computePixelShift(0, { seed: 0 }), computePixelShift(0, { seed: 11 }));

  const fallback = computePixelShift(Number.NaN, { seed: Number.NaN });
  assert.ok(fallback.x >= -OLED_SHIFT_MAX_X && fallback.x <= OLED_SHIFT_MAX_X);
  assert.ok(fallback.y >= -OLED_SHIFT_MAX_Y && fallback.y <= OLED_SHIFT_MAX_Y);
});

test('public assets stay CSP-safe and preserve LAN-only protocol invariants', () => {
  const html = readFileSync(new URL('../public/mic.html', import.meta.url), 'utf8');
  const css = readFileSync(new URL('../public/style.css', import.meta.url), 'utf8');
  const app = readFileSync(new URL('../public/app.js', import.meta.url), 'utf8');
  const signalingTest = readFileSync(new URL('./signaling.js', import.meta.url), 'utf8');

  assert.doesNotMatch(html, /<style\b/i, 'mic.html must not embed inline <style>');
  assert.doesNotMatch(html, /\sstyle=/i, 'mic.html must not use inline style attributes');
  assert.doesNotMatch(html, /<script(?![^>]*\bsrc=)/i, 'mic.html must not embed inline <script>');
  assert.doesNotMatch(html, /https?:\/\//i, 'mic.html must not load external CDN resources');
  assert.doesNotMatch(css, /https?:\/\//i, 'style.css must not load external fonts or assets');

  assert.match(html, /把手机变成 Mac 的无线麦克风 · 声音仅在同一 Wi-Fi 局域网内直传，不会经过公网/);
  assert.match(html, /在 Mac 上打开 Mypeless → 首页 → 局域网手机麦，扫码即可自动进入/);
  assert.match(html, /把当前网页加入书签或主屏幕，下次打开就会自动连接，不用再扫码/);
  assert.match(signalingTest, /在 Mac 上打开 Mypeless → 首页 → 局域网手机麦，扫码即可自动进入/);

  assert.match(html, /viewport-fit=cover/);
  assert.match(html, /<meta\s+name="theme-color"/);
  assert.match(html, /闲置自动黑屏省电（OLED 防烧屏）/);
  assert.match(html, /立即黑屏/);
  assert.match(html, /id="oled-overlay"/);
  assert.match(html, /轻点任意位置唤醒/);
  assert.match(css, /#000000/);
  assert.doesNotMatch(app, /\.style\./, 'app.js should avoid inline style mutations for strict CSP compatibility');

  assert.match(app, /iceServers:\s*\[\]/);
  assert.match(app, /allowCandidate\(/);
  assert.match(app, /lanSDP\(/);
  assert.match(app, /new WebSocket\(url, \[signalProtocol, current\.id\]\)/);
  assert.match(app, /code === 4001/);
});

test('worker routes /, /m, and /mic to mic.html and all referenced public assets exist', async () => {
  const publicDir = new URL('../public/', import.meta.url);
  const env = {
    ASSETS: {
      async fetch(request) {
        const pathname = new URL(request.url).pathname;
        const rel = pathname === '/mic' ? 'mic.html' : pathname.replace(/^\/+/, '');
        const fileUrl = new URL(rel, publicDir);
        if (!existsSync(fileURLToPath(fileUrl))) return new Response('Not found', { status: 404 });
        return new Response(readFileSync(fileUrl, 'utf8'), { status: 200 });
      },
    },
  };

  const health = await worker.fetch(new Request('https://mypeless.ybbapp.com/api/health'), env);
  assert.equal(health.status, 200);
  assert.deepEqual(await health.json(), { ok: true, service: 'mypeless-stream' });

  for (const path of ['/', '/m', '/mic']) {
    const res = await worker.fetch(new Request(`https://mypeless.ybbapp.com${path}`), env);
    assert.equal(res.status, 200, path);
    const body = await res.text();
    assert.match(body, /在 Mac 上打开 Mypeless → 首页 → 局域网手机麦，扫码即可自动进入/, path);
  }

  for (const asset of ['/style.css', '/app.js', '/ui-state.js', '/pcm.js', '/pcm-worklet.js', '/room.js', '/lan.js']) {
    const res = await worker.fetch(new Request(`https://mypeless.ybbapp.com${asset}`), env);
    assert.equal(res.status, 200, asset);
  }

  const headers = readFileSync(new URL('../public/_headers', import.meta.url), 'utf8');
  assert.match(headers, /Referrer-Policy:\s*no-referrer/);
  assert.match(headers, /Permissions-Policy:.*microphone=\(self\).*screen-wake-lock=\(self\)/);
});
