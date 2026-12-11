import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import test from 'node:test';
import worker from '../worker.js';
import {
  METER_BARS,
  activeBarCount,
  deriveViewModel,
  frameLevel,
  parsePairingInput,
  smoothLevel,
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
