import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import {
  SCREEN_PERMISSION_HELP_TEXT,
  SCREEN_UNAVAILABLE_TEXT,
  applyVideoCodecPreferences,
  buildScreenMessage,
  buildScreenStatsMessage,
  createScreenController,
  deriveScreenViewModel,
  detectPipCapabilities,
  exitPipSafe,
  extractScreenStatsFromReport,
  formatScreenBadge,
  isVideoFullscreenSupported,
  isVideoInPip,
  parseScreenErrorMessage,
  parseScreenStateMessage,
  preferHevcAndH264Codecs,
  requestPipSafe,
  requestVideoFullscreenSafe,
} from '../public/screen.js';
import { deriveBlackoutState } from '../public/ui-state.js';

test('preferHevcAndH264Codecs prioritizes video/H265 then video/H264 and applyVideoCodecPreferences handles errors safely', () => {
  const input = [
    { mimeType: 'video/VP8', clockRate: 90000 },
    { mimeType: 'video/rtx', clockRate: 90000 },
    { mimeType: 'video/H264', clockRate: 90000, sdpFmtpLine: 'profile-level-id=42e01f' },
    { mimeType: 'video/VP9', clockRate: 90000 },
    { mimeType: 'video/H265', clockRate: 90000 },
    { mimeType: 'video/H264', clockRate: 90000, sdpFmtpLine: 'profile-level-id=64001f' },
  ];
  const sorted = preferHevcAndH264Codecs(input);
  assert.deepEqual(
    sorted.map(c => c.mimeType),
    ['video/H265', 'video/H264', 'video/H264', 'video/VP8', 'video/rtx', 'video/VP9'],
  );
  assert.deepEqual(preferHevcAndH264Codecs(null), []);

  let appliedList = null;
  const tx = {
    setCodecPreferences(list) {
      appliedList = list;
    },
  };
  const res = applyVideoCodecPreferences(tx, () => ({ codecs: input }));
  assert.equal(res.applied, true);
  assert.equal(appliedList[0].mimeType, 'video/H265');

  const throwingTx = {
    setCodecPreferences() {
      throw new Error('InvalidAccessError');
    },
  };
  const failed = applyVideoCodecPreferences(throwingTx, () => ({ codecs: input }));
  assert.equal(failed.applied, false);
});

test('screen protocol builders and parsers validate payloads and sanitize untrusted fields', () => {
  assert.deepEqual(buildScreenMessage('start'), { type: 'screen', action: 'start' });
  assert.deepEqual(buildScreenMessage('stop'), { type: 'screen', action: 'stop' });
  assert.deepEqual(buildScreenMessage('keyframe'), { type: 'screen', action: 'keyframe' });
  assert.equal(buildScreenMessage('restart'), null);

  assert.deepEqual(
    buildScreenStatsMessage({ fps: 23.7, dropped: -2, rttMs: 12.4, width: 1280.9, height: 800 }),
    { type: 'screen-stats', fps: 24, dropped: 0, rttMs: 12, width: 1280, height: 800 },
  );
  assert.deepEqual(
    buildScreenStatsMessage({ fps: Number.NaN, dropped: true, rttMs: Infinity, width: -10, height: 'bad' }),
    { type: 'screen-stats', fps: 0, dropped: 0, rttMs: 0, width: 0, height: 0 },
  );

  assert.deepEqual(
    parseScreenStateMessage({
      type: 'screen-state',
      active: 1,
      available: true,
      permission: false,
      codec: 'HEVC',
      width: 1440,
      height: 900,
      fps: 30,
      tier: 2,
    }),
    {
      type: 'screen-state',
      active: true,
      available: true,
      permission: false,
      codec: 'hevc',
      width: 1440,
      height: 900,
      fps: 30,
      tier: 2,
    },
  );
  assert.equal(parseScreenStateMessage({ type: 'screen-state', codec: '<script>' }).codec, '');
  assert.equal(parseScreenStateMessage({ type: 'remote-state' }), null);

  assert.deepEqual(parseScreenErrorMessage({ type: 'remote-error', code: 'screen_permission_required' }), {
    type: 'remote-error',
    code: 'screen_permission_required',
  });
  assert.deepEqual(parseScreenErrorMessage({ type: 'remote-error', code: 'screen_unavailable' }), {
    type: 'remote-error',
    code: 'screen_unavailable',
  });
  assert.equal(parseScreenErrorMessage({ type: 'remote-error', code: 'disabled' }), null);
});

test('extractScreenStatsFromReport computes video FPS, dropped frames, dimensions, and candidate-pair RTT', () => {
  const report1 = new Map([
    ['audio-in', { type: 'inbound-rtp', kind: 'audio', bytesReceived: 4000 }],
    ['video-in', {
      type: 'inbound-rtp',
      kind: 'video',
      bytesReceived: 120000,
      framesDecoded: 100,
      framesDropped: 1,
      frameWidth: 1280,
      frameHeight: 800,
      timestamp: 1000,
    }],
    ['transport', { type: 'transport', selectedCandidatePairId: 'pair-1' }],
    ['pair-1', { type: 'candidate-pair', id: 'pair-1', state: 'succeeded', nominated: true, currentRoundTripTime: 0.012 }],
  ]);

  const first = extractScreenStatsFromReport(report1, null);
  assert.deepEqual(first.stats, {
    type: 'screen-stats',
    fps: 0,
    dropped: 1,
    rttMs: 12,
    width: 1280,
    height: 800,
  });

  // Fallback FPS computation from framesDecoded delta when framesPerSecond is omitted.
  const report2 = new Map([
    ['video-in', {
      type: 'inbound-rtp',
      kind: 'video',
      bytesReceived: 240000,
      framesDecoded: 148,
      framesDropped: 1,
      frameWidth: 1280,
      frameHeight: 800,
      timestamp: 3000,
    }],
    ['pair-1', { type: 'candidate-pair', id: 'pair-1', state: 'succeeded', nominated: true, currentRoundTripTime: 0.008 }],
  ]);
  const second = extractScreenStatsFromReport(report2, first.sample);
  assert.deepEqual(second.stats, {
    type: 'screen-stats',
    fps: 24,
    dropped: 1,
    rttMs: 8,
    width: 1280,
    height: 800,
  });

  // Direct framesPerSecond takes precedence when provided.
  const report3 = [
    {
      type: 'inbound-rtp',
      kind: 'video',
      framesPerSecond: 30,
      framesDropped: 0,
      frameWidth: 0,
      frameHeight: 0,
      timestamp: 5000,
    },
    { type: 'candidate-pair', state: 'succeeded', nominated: true, currentRoundTripTime: 0.015 },
  ];
  const third = extractScreenStatsFromReport(report3, second.sample, { width: 1920, height: 1200 });
  assert.deepEqual(third.stats, {
    type: 'screen-stats',
    fps: 30,
    dropped: 0,
    rttMs: 15,
    width: 1920,
    height: 1200,
  });
});

test('PiP and fullscreen helpers support standard and iOS WebKit APIs safely', async () => {
  // Standard PiP flow
  let stdEntered = false;
  let stdExited = false;
  const stdDoc = {
    pictureInPictureEnabled: true,
    pictureInPictureElement: null,
    async exitPictureInPicture() {
      stdExited = true;
      stdDoc.pictureInPictureElement = null;
    },
  };
  const stdVideo = {
    readyState: 2,
    async requestPictureInPicture() {
      stdEntered = true;
      stdDoc.pictureInPictureElement = stdVideo;
    },
  };
  assert.deepEqual(detectPipCapabilities(stdVideo, stdDoc), { supported: true, ready: true, mode: 'standard' });
  assert.equal(isVideoInPip(stdVideo, stdDoc), false);
  const stdReq = await requestPipSafe(stdVideo, stdDoc);
  assert.deepEqual(stdReq, { attempted: true, entered: true, mode: 'standard' });
  assert.equal(stdEntered, true);
  assert.equal(isVideoInPip(stdVideo, stdDoc), true);
  assert.equal(await exitPipSafe(stdVideo, stdDoc), true);
  assert.equal(stdExited, true);
  assert.equal(isVideoInPip(stdVideo, stdDoc), false);

  // iOS Safari WebKit presentationMode flow
  const iosVideo = {
    readyState: 0,
    webkitPresentationMode: 'inline',
    webkitSupportsPresentationMode(mode) {
      return mode === 'picture-in-picture' && iosVideo.readyState >= 1;
    },
    webkitSetPresentationMode(mode) {
      iosVideo.webkitPresentationMode = mode;
    },
    webkitSupportsFullscreen: true,
    webkitEnterFullscreen() {},
  };
  assert.deepEqual(detectPipCapabilities(iosVideo, {}), { supported: true, ready: false, mode: 'webkit' });
  iosVideo.readyState = 2;
  assert.deepEqual(detectPipCapabilities(iosVideo, {}), { supported: true, ready: true, mode: 'webkit' });
  const iosReq = await requestPipSafe(iosVideo, {});
  assert.deepEqual(iosReq, { attempted: true, entered: true, mode: 'webkit' });
  assert.equal(isVideoInPip(iosVideo, {}), true);
  assert.equal(await exitPipSafe(iosVideo, {}), true);
  assert.equal(iosVideo.webkitPresentationMode, 'inline');

  // iOS Safari webkitEnterFullscreen fallback
  assert.equal(isVideoFullscreenSupported({}, iosVideo, {}), true);
  const fsRes = await requestVideoFullscreenSafe({}, iosVideo, {});
  assert.deepEqual(fsRes, { attempted: true, entered: true, mode: 'ios-video' });
});

test('screen controller handles watch, auto-collapse on PiP, background persistence, permission error, and OLED blackout pause', () => {
  const sent = [];
  let pipExits = 0;
  let lastVm = null;

  const ctrl = createScreenController({
    onSend: msg => sent.push(msg),
    onStateChange: vm => {
      lastVm = vm;
    },
    onExitPip: () => {
      pipExits += 1;
    },
    connectTimeoutMs: 0,
  });

  ctrl.setMediaCapabilities({ pipSupported: true, pipReady: true, fullscreenSupported: true });
  ctrl.setConnected(true);
  ctrl.handleScreenState({
    type: 'screen-state',
    active: false,
    available: true,
    permission: true,
    codec: 'hevc',
    width: 1280,
    height: 800,
    fps: 24,
    tier: 1,
  });

  // 1. Toggle watch -> sends start and expands inline preview
  const started = ctrl.toggleWatch();
  assert.equal(started.ok, true);
  assert.equal(started.started, true);
  assert.deepEqual(sent.pop(), { type: 'screen', action: 'start' });
  assert.equal(lastVm.topbarActive, true);
  assert.equal(lastVm.cardVisible, true);
  assert.equal(lastVm.pauseAutoBlackout, true);
  assert.equal(lastVm.badgeText, '连接画面中…');

  // 2. Active screen-state + frame -> updates badge cleanly
  ctrl.handleVideoFrameReady();
  ctrl.handleScreenState({
    type: 'screen-state',
    active: true,
    available: true,
    permission: true,
    codec: 'hevc',
    width: 1280,
    height: 800,
    fps: 24,
    tier: 1,
  });
  assert.equal(lastVm.pillState, 'live');
  assert.equal(lastVm.badgeText, 'HEVC · 自动 24fps');
  assert.equal(lastVm.pipButtonDisabled, false);
  assert.equal(lastVm.fullscreenButtonDisabled, false);

  // 3. Enter PiP -> collapses inline preview card while keeping topbar highlighted & watching active
  ctrl.handlePipChange(true);
  assert.equal(lastVm.topbarActive, true);
  assert.equal(lastVm.cardVisible, false);
  assert.equal(lastVm.pauseAutoBlackout, true);

  // 4. Page hidden while IN PiP -> does NOT send screen: stop!
  ctrl.handleVisibilityChange(false);
  assert.equal(sent.length, 0);
  assert.equal(ctrl.isWatching(), true);

  // 5. Return to foreground and exit PiP -> restores inline preview and sends keyframe
  ctrl.handleVisibilityChange(true, { inPip: true });
  ctrl.handlePipChange(false, { pageVisible: true });
  assert.deepEqual(sent.pop(), { type: 'screen', action: 'keyframe' });
  assert.equal(lastVm.cardVisible, true);
  assert.equal(ctrl.isWatching(), true);

  // 6. Page hidden while NOT in PiP -> automatically sends screen: stop
  ctrl.handleVisibilityChange(false, { inPip: false });
  assert.deepEqual(sent.pop(), { type: 'screen', action: 'stop' });
  assert.equal(ctrl.isWatching(), false);
  assert.equal(lastVm.cardVisible, false);

  // 7. Leaving PiP while hidden in background -> sends screen: stop
  ctrl.toggleWatch();
  sent.length = 0;
  ctrl.handlePipChange(true);
  ctrl.handlePipChange(false, { pageVisible: false });
  assert.deepEqual(sent.pop(), { type: 'screen', action: 'stop' });
  assert.equal(ctrl.isWatching(), false);

  // 8. Permission error -> displays guidance + retry sends start
  ctrl.toggleWatch();
  sent.length = 0;
  ctrl.handleRemoteError({ type: 'remote-error', code: 'screen_permission_required' });
  assert.equal(lastVm.showNotice, true);
  assert.equal(lastVm.noticeText, SCREEN_PERMISSION_HELP_TEXT);
  assert.equal(lastVm.showRetry, true);
  assert.equal(lastVm.shouldCollectStats, false);
  ctrl.retry();
  assert.deepEqual(sent.pop(), { type: 'screen', action: 'start' });
  assert.equal(lastVm.showNotice, false);

  // 9. Stopping while in PiP calls onExitPip
  ctrl.handlePipChange(true);
  ctrl.stopWatch({ sendStop: true, exitPip: true });
  assert.equal(pipExits, 1);
  assert.deepEqual(sent.pop(), { type: 'screen', action: 'stop' });

  // 10. Unavailable Mac -> toggle returns gentle unavailable notice
  ctrl.handleScreenState({
    type: 'screen-state',
    active: false,
    available: false,
    permission: true,
    codec: '',
    width: 0,
    height: 0,
    fps: 0,
    tier: 0,
  });
  const unavailableRes = ctrl.toggleWatch();
  assert.equal(unavailableRes.ok, false);
  assert.equal(unavailableRes.notice, SCREEN_UNAVAILABLE_TEXT);
});

test('deriveBlackoutState pauses auto-blackout while watching desktop but keeps manual blackout eligible', () => {
  const watching = deriveBlackoutState({
    phase: 'connected',
    muted: false,
    hasPairId: true,
    visible: true,
    autoEnabled: true,
    active: false,
    captionActive: false,
    screenActive: true,
  });
  assert.equal(watching.eligible, true);
  assert.equal(watching.showManualButton, true);
  assert.equal(watching.shouldAutoArm, false);

  const idle = deriveBlackoutState({
    phase: 'connected',
    muted: false,
    hasPairId: true,
    visible: true,
    autoEnabled: true,
    active: false,
    captionActive: false,
    screenActive: false,
  });
  assert.equal(idle.shouldAutoArm, true);

  assert.equal(formatScreenBadge({ codec: 'h264', fps: 30, hasVideoFrame: true }), 'H.264 · 自动 30fps');
  assert.equal(formatScreenBadge({ hasVideoFrame: false, active: false }), '连接画面中…');
  assert.equal(deriveScreenViewModel({ connected: false, watching: true }).cardVisible, false);
});

test('screen.js and app wiring maintain strict CSP safety and WebRTC video transceiver contract', () => {
  const screenSrc = readFileSync(new URL('../public/screen.js', import.meta.url), 'utf8');
  const appSrc = readFileSync(new URL('../public/app.js', import.meta.url), 'utf8');
  const html = readFileSync(new URL('../public/mic.html', import.meta.url), 'utf8');

  for (const [name, src] of [['screen.js', screenSrc], ['app.js', appSrc]]) {
    assert.doesNotMatch(src, /\.style\./, `${name} must not mutate .style.`);
    assert.doesNotMatch(src, /\binnerHTML\b|\bouterHTML\b|\binsertAdjacentHTML\b/, `${name} must never inject HTML strings`);
  }

  assert.match(appSrc, /pc\.addTransceiver\('video',\s*\{\s*direction:\s*'recvonly'\s*\}\)/);
  assert.match(appSrc, /applyVideoCodecPreferences\(videoTx\)/);
  assert.match(appSrc, /pc\.ontrack\s*=/);
  assert.match(appSrc, /enterpictureinpicture/);
  assert.match(appSrc, /leavepictureinpicture/);
  assert.match(appSrc, /webkitpresentationmodechanged/);
  assert.match(html, /<video id="screen-video"[^>]*autoplay[^>]*playsinline[^>]*muted/);
  assert.match(html, /id="topbar-screen"/);
  assert.match(html, /id="screen-pip-btn"/);
  assert.match(html, /id="screen-fullscreen-btn"/);
  assert.match(html, /id="screen-close-btn"/);
});
