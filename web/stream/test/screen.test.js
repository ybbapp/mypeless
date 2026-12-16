import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import {
  PEER_VIDEO_FALLBACK_MS,
  SCREEN_CONNECT_TIMEOUT_MS,
  SCREEN_CONNECT_TIMEOUT_TEXT,
  SCREEN_PERMISSION_HELP_TEXT,
  SCREEN_PIP_TRANSITION_MS,
  SCREEN_REMOTE_DISABLED_TEXT,
  SCREEN_ZOOM_LEVELS,
  SCREEN_ZOOM_MAX,
  SCREEN_ZOOM_MIN,
  SCREEN_UNAVAILABLE_TEXT,
  applyVideoAspectStage,
  applyVideoCodecPreferences,
  buildScreenMessage,
  buildScreenZoomMessage,
  buildScreenStatsMessage,
  clampZoomPan,
  classifyScreenAspect,
  computeDocumentPipSize,
  computeFloatingPipBox,
  computePipLayout,
  computePinchZoom,
  computeScreenTransform,
  computeVideoFit,
  createPipLayoutManager,
  createScreenController,
  createScreenStatsSampler,
  createVideoOfferFallbackGuard,
  deriveScreenViewModel,
  detectPipCapabilities,
  exitPipSafe,
  extractScreenStatsFromReport,
  formatScreenBadge,
  formatScreenZoomLabel,
  isVideoFullscreenSupported,
  isVideoInPip,
  mapViewportPointToHost,
  normalizeScreenZoom,
  panScreenZoomRange,
  parseScreenErrorMessage,
  parseScreenStateMessage,
  preferHevcAndH264Codecs,
  requestPipSafe,
  requestVideoFullscreenSafe,
  snapScreenZoom,
  stepScreenZoom,
} from '../public/screen.js';

test('zoom starts after legacy start and retries a mismatched active state only once', () => {
  const sent = [];
  const ctrl = createScreenController({ viewportWidth: 640, connectTimeoutMs: 0, onSend: msg => sent.push(msg) });
  const start = { type: 'screen', action: 'start' };
  const follow = { type: 'screen', action: 'zoom', zoom: 2.2, follow: true };
  assert.deepEqual(buildScreenZoomMessage(2.2), follow);
  assert.equal(buildScreenZoomMessage(0), null);
  ctrl.setConnected(true);
  ctrl.toggleWatch();
  assert.deepEqual(sent.splice(0), [start, follow]);
  const active = { type: 'screen-state', active: true, available: true, permission: true };
  ctrl.handleScreenState({ ...active, active: false });
  assert.equal(sent.length, 0);
  ctrl.handleScreenState(active);
  ctrl.handleScreenState(active);
  assert.deepEqual(sent.splice(0), [follow]);
  ctrl.retry();
  const matching = { ...active, zoom: 2.2, follow: true };
  assert.equal(parseScreenStateMessage(matching).zoom, 2.2);
  assert.equal(parseScreenStateMessage(matching).follow, true);
  ctrl.handleScreenState(matching);
  assert.deepEqual(sent.splice(0), [start, follow]);
  ctrl.setViewportWidth(800);
  assert.deepEqual(sent.pop(), { type: 'screen', action: 'zoom', zoom: 1, follow: false });
});

test('manual zoom cycles, survives resize and restores even a full overview on mobile', () => {
  const sent = [];
  const values = new Map();
  const storage = { getItem: key => values.get(key), setItem: (key, value) => values.set(key, value) };
  const options = { viewportWidth: 390, storage, connectTimeoutMs: 0, onSend: msg => sent.push(msg) };
  const ctrl = createScreenController(options);
  ctrl.setConnected(true);
  ctrl.toggleWatch();
  assert.equal(ctrl.getViewModel().zoomLabel, '2.2×');
  assert.equal(values.size, 0);
  for (const [zoom, label] of [[2.5, '2.5×'], [3, '3×'], [3.5, '3.5×'], [4, '4×'], [1, '1×'], [1.5, '1.5×'], [2, '2×'], [2.2, '2.2×']]) {
    ctrl.cycleZoom();
    ctrl.setViewportWidth(900);
    assert.deepEqual(sent.pop(), { type: 'screen', action: 'zoom', zoom, follow: zoom > 1 });
    assert.equal(ctrl.getViewModel().zoomLabel, label);
    assert.equal(values.get('mypeless.screenZoom'), String(zoom));
    assert.equal(createScreenController(options).getState().targetZoom, zoom);
  }
  const desktop = createScreenController({ viewportWidth: 641, connectTimeoutMs: 0, onSend: msg => sent.push(msg) });
  sent.length = 0;
  desktop.setConnected(true);
  desktop.toggleWatch();
  assert.deepEqual(sent, [{ type: 'screen', action: 'start' }]);
});

test('expanded zoom presets, quarter-step micro-adjustment, pinch, and reset clamp to 1x..4x', () => {
  assert.deepEqual(SCREEN_ZOOM_LEVELS, [1, 1.5, 2, 2.2, 2.5, 3, 3.5, 4]);
  assert.equal(SCREEN_ZOOM_MIN, 1);
  assert.equal(SCREEN_ZOOM_MAX, 4);
  assert.equal(formatScreenZoomLabel(1), '1×');
  assert.equal(formatScreenZoomLabel(2.25), '2.25×');
  assert.equal(formatScreenZoomLabel(5), '4×');

  assert.deepEqual(buildScreenZoomMessage(1.25), {
    type: 'screen',
    action: 'zoom',
    zoom: 1.25,
    follow: true,
  });
  assert.deepEqual(buildScreenZoomMessage(4), {
    type: 'screen',
    action: 'zoom',
    zoom: 4,
    follow: true,
  });
  assert.equal(buildScreenZoomMessage(4.25), null);
  assert.equal(buildScreenZoomMessage(0.75), null);
  assert.equal(buildScreenZoomMessage('2.2'), null);
  assert.equal(buildScreenZoomMessage('2.25'), null);

  assert.equal(normalizeScreenZoom(0.5), 1);
  assert.equal(normalizeScreenZoom(9), 4);
  assert.equal(snapScreenZoom(2.33, 0.25), 2.25);
  assert.equal(stepScreenZoom(1, -1), 1);
  assert.equal(stepScreenZoom(4, 1), 4);
  assert.equal(stepScreenZoom(2.2, 1, 0.25), 2.5);
  assert.equal(computePinchZoom(2, 100, 150, 0.05), 3);
  assert.equal(computePinchZoom(3.5, 100, 300, 0.05), 4);
  assert.equal(panScreenZoomRange(2, -20, 80, 0.25), 2);
  assert.equal(panScreenZoomRange(2, -80, 80, 0.25), 2.25);
  assert.equal(panScreenZoomRange(2, 80, 80, 0.25), 1.75);

  const sent = [];
  const values = new Map();
  const storage = { getItem: key => values.get(key), setItem: (key, value) => values.set(key, value) };
  const ctrl = createScreenController({ storage, viewportWidth: 1024, connectTimeoutMs: 0, onSend: msg => sent.push(msg) });
  ctrl.setConnected(true);
  ctrl.toggleWatch();
  sent.length = 0;
  assert.equal(ctrl.stepZoom(1), 1.25);
  assert.equal(ctrl.setZoom(99), 4);
  assert.equal(ctrl.stepZoom(1), 4);
  assert.equal(ctrl.getViewModel().canZoomIn, false);
  assert.equal(ctrl.resetZoom(), 1);
  assert.equal(ctrl.getViewModel().canZoomOut, false);
  assert.equal(ctrl.fitZoom(), 1);
  assert.equal(values.get('mypeless.screenZoom'), '1');
  assert.deepEqual(sent.map(msg => msg.zoom), [1.25, 4, 1]);
});

test('pan bounds, zoom transform, and viewport-to-host mapping stay consistent at 1x..4x', () => {
  const base = clampZoomPan({
    zoom: 4,
    viewportWidth: 400,
    viewportHeight: 200,
    contentWidth: 1600,
    contentHeight: 800,
    offsetX: 9999,
    offsetY: -9999,
  });
  assert.deepEqual(base, {
    offsetX: 600,
    offsetY: -300,
    maxOffsetX: 1200,
    maxOffsetY: 600,
    zoom: 4,
  });
  assert.equal(clampZoomPan({ zoom: 1, viewportWidth: 400, viewportHeight: 200, offsetX: 50 }).offsetX, 0);

  const transform = computeScreenTransform({
    zoom: 4,
    viewportWidth: 400,
    viewportHeight: 200,
    fitWidth: 400,
    fitHeight: 200,
    offsetX: 0,
    offsetY: 0,
  });
  assert.equal(transform.scaleX, 4);
  assert.equal(transform.scaleY, 4);
  assert.equal(transform.contentWidth, 1600);
  assert.equal(transform.contentHeight, 800);
  assert.equal(transform.transform, 'translate(0px, 0px) scale(4, 4)');

  const centered = mapViewportPointToHost({
    pointX: 200,
    pointY: 100,
    frameX: 0,
    frameY: 0,
    frameWidth: 400,
    frameHeight: 200,
    contentWidth: 1600,
    contentHeight: 800,
    sourceWidth: 2560,
    sourceHeight: 1440,
    offsetX: 0,
    offsetY: 0,
  });
  assert.deepEqual(centered, { x: 1280, y: 720, offsetX: 0, offsetY: 0 });

  const panned = mapViewportPointToHost({
    pointX: 200,
    pointY: 100,
    frameWidth: 400,
    frameHeight: 200,
    contentWidth: 1600,
    contentHeight: 800,
    sourceWidth: 2560,
    sourceHeight: 1440,
    offsetX: 600,
    offsetY: -300,
  });
  assert.deepEqual(panned, { x: 320, y: 1260, offsetX: 600, offsetY: -300 });

  const clampedPoint = mapViewportPointToHost({
    pointX: -1000,
    pointY: 5000,
    frameWidth: 400,
    frameHeight: 200,
    contentWidth: 1600,
    contentHeight: 800,
    sourceWidth: 2560,
    sourceHeight: 1440,
    offsetX: 9999,
    offsetY: -9999,
  });
  assert.equal(clampedPoint.x, 0);
  assert.equal(clampedPoint.y, 1440);
});

test('remote workspace sources avoid HTML injection and inline styling', () => {
  for (const name of ['app.js', 'screen.js', 'trackpad.js', 'mic.html', 'style.css']) {
    const source = readFileSync(new URL(`../public/${name}`, import.meta.url), 'utf8');
    assert.doesNotMatch(source, /innerHTML|outerHTML|insertAdjacentHTML|\.style\.|\bstyle\s*=/i, name);
  }
});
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
    buildScreenStatsMessage({ fps: -1, dropped: 0, rttMs: 10, width: 1280, height: 800 }),
    { type: 'screen-stats', fps: -1, dropped: 0, rttMs: 10, width: 1280, height: 800 },
  );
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
      zoom: 1,
      follow: false,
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
    fps: -1,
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
    dropped: 0,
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

test('screen aspect and PiP sizing adapt to 16:9, 16:10, 21:9, and 9:16 without stretching', () => {
  const cases = [
    { width: 1920, height: 1080, band: 'wide' },
    { width: 1680, height: 1050, band: 'standard' },
    { width: 2560, height: 1080, band: 'ultrawide' },
    { width: 1080, height: 1920, band: 'portrait' },
    { width: 1200, height: 1200, band: 'square' },
  ];
  for (const item of cases) {
    assert.equal(classifyScreenAspect(item.width, item.height), item.band);

    const fit = computeVideoFit({
      videoWidth: item.width,
      videoHeight: item.height,
      containerWidth: 390,
      containerHeight: 240,
    });
    assert.ok(fit.width <= 390 && fit.height <= 240);
    assert.ok(Math.abs((fit.width / fit.height) - (item.width / item.height)) < 0.02);

    const floating = computePipLayout({
      videoWidth: item.width,
      videoHeight: item.height,
      viewportWidth: 390,
      viewportHeight: 844,
    });
    assert.ok(floating.width > 0 && floating.height > 0);
    assert.ok(Math.abs((floating.width / floating.height) - (item.width / item.height)) < 0.03);
    assert.ok(floating.x >= 12 && floating.x + floating.width <= 378);
    assert.ok(floating.y >= 12 && floating.y + floating.height <= 832);

    const documentSize = computeDocumentPipSize({
      videoWidth: item.width,
      videoHeight: item.height,
      viewportWidth: 390,
      viewportHeight: 844,
    });
    assert.ok(documentSize.width > 0 && documentSize.height > 0);
    assert.ok(Math.abs((documentSize.width / documentSize.height) - (item.width / item.height)) < 0.04);
  }

  const resized = computeFloatingPipBox({
    videoWidth: 1080,
    videoHeight: 1920,
    viewportWidth: 390,
    viewportHeight: 844,
    currentX: 9999,
    currentY: -9999,
  });
  assert.ok(resized.x >= 12 && resized.x + resized.width <= 378);
  assert.ok(resized.y >= 12 && resized.y + resized.height <= 832);

  const stage = {
    dataset: {},
    setAttribute(name, value) {
      this[name] = value;
    },
    getBoundingClientRect() {
      return { width: 390, height: 220 };
    },
  };
  const canvas = { width: 0, height: 0 };
  const firstStage = applyVideoAspectStage({
    stage,
    canvas,
    videoWidth: 1920,
    videoHeight: 1080,
  });
  assert.equal(firstStage.width, 1920);
  assert.equal(firstStage.height, 1080);
  assert.equal(firstStage.aspect, 16 / 9);
  assert.equal(firstStage.band, 'wide');
  assert.equal(canvas.width, 1920);
  assert.equal(canvas.height, 1080);
  assert.equal(stage.dataset.aspect, 'wide');
  assert.equal(stage.dataset.fitWidth, '390');
  assert.equal(stage.dataset.fitHeight, '219');

  applyVideoAspectStage({ stage, videoWidth: 1080, videoHeight: 1920 });
  assert.equal(stage.dataset.aspect, 'portrait');
  assert.equal(stage.dataset.fitWidth, '124');
  assert.equal(stage.dataset.fitHeight, '220');
});

test('PiP layout manager updates video/canvas dimensions, Document PiP resizeTo, and floating bounds on ratio changes', () => {
  const video = { videoWidth: 1920, videoHeight: 1080 };
  const canvas = { width: 0, height: 0 };
  const stage = {
    dataset: {},
    setAttribute() {},
    getBoundingClientRect() {
      return { width: 390, height: 220 };
    },
  };
  const calls = [];
  const pipWindow = {
    resizeTo(width, height) {
      calls.push([width, height]);
    },
  };
  const doc = { documentPictureInPicture: { window: pipWindow } };
  const layouts = [];
  const manager = createPipLayoutManager({
    video,
    stage,
    canvas,
    doc,
    getViewport: () => ({ width: 390, height: 844 }),
    isActive: () => true,
    onLayout: layout => layouts.push(layout),
  });

  const first = manager.sync();
  assert.equal(canvas.width, 1920);
  assert.equal(canvas.height, 1080);
  assert.equal(first.floatingLayout.width / first.floatingLayout.height > 1.7, true);
  assert.equal(calls.length, 1);

  manager.sync();
  assert.equal(calls.length, 1, 'unchanged size must not repeatedly resize the PiP window');

  video.videoWidth = 1080;
  video.videoHeight = 1920;
  const second = manager.sync();
  assert.equal(canvas.width, 1080);
  assert.equal(canvas.height, 1920);
  assert.equal(second.aspectRatio < 1, true);
  assert.equal(calls.length, 2);
  assert.ok(second.floatingLayout.height > second.floatingLayout.width);
  assert.ok(second.documentSize.height > second.documentSize.width);
  assert.ok(second.floatingLayout.x >= 12);
  assert.ok(second.floatingLayout.x + second.floatingLayout.width <= 378);
  assert.equal(layouts.length, 3);

  video.videoWidth = 0;
  video.videoHeight = 0;
  const cached = manager.sync();
  assert.equal(cached.videoWidth, 1080);
  assert.equal(cached.videoHeight, 1920);
  assert.equal(manager.getLastDimensions().width, 1080);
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

  assert.match(appSrc, /async function startPeer\(current,\s*\{\s*includeVideo = true\s*\}\s*=\s*\{\}\)/);
  assert.match(appSrc, /current\.includeVideo\s*=\s*false/);
  assert.match(appSrc, /startPeer\(current,\s*\{\s*includeVideo:\s*false\s*\}\)/);
  assert.match(appSrc, /pc\.addTransceiver\('video',\s*\{\s*direction:\s*'recvonly'\s*\}\)/);
  assert.match(appSrc, /applyVideoCodecPreferences\(videoTx\)/);
  assert.match(appSrc, /pc\.ontrack\s*=/);
  assert.match(appSrc, /enterpictureinpicture/);
  assert.match(appSrc, /leavepictureinpicture/);
  assert.match(appSrc, /webkitpresentationmodechanged/);
  assert.match(appSrc, /beginPipTransition\(\)/);
  assert.match(appSrc, /setRemoteEnabled\(nextRemoteState\.enabled\)/);
  assert.match(appSrc, /showTrackpadHud\(/);
  assert.match(html, /<video id="screen-video"[^>]*autoplay[^>]*playsinline[^>]*muted/);
  assert.match(html, /id="topbar-screen"/);
  assert.match(html, /id="screen-pip-btn"/);
  assert.match(html, /id="screen-fullscreen-btn"/);
  assert.match(html, /id="screen-close-btn"/);
});

test('createScreenStatsSampler computes incremental dropped frames across cumulative 1,1,1 reports, uses -1 for unknown FPS, and resets cleanly', () => {
  const sampler = createScreenStatsSampler();
  const makeReport = ({ framesDropped, framesDecoded, framesPerSecond, timestamp }) => new Map([
    ['video-in', {
      type: 'inbound-rtp',
      kind: 'video',
      framesDropped,
      framesDecoded,
      framesPerSecond,
      frameWidth: 1280,
      frameHeight: 800,
      timestamp,
    }],
  ]);

  const s1 = sampler.collect(makeReport({ framesDropped: 1, timestamp: 1000 }));
  assert.equal(s1.dropped, 1);
  assert.equal(s1.fps, -1);

  const s2 = sampler.collect(makeReport({ framesDropped: 1, timestamp: 3000 }));
  assert.equal(s2.dropped, 0);
  assert.equal(s2.fps, -1);

  const s3 = sampler.collect(makeReport({ framesDropped: 1, framesPerSecond: 24, timestamp: 5000 }));
  assert.equal(s3.dropped, 0);
  assert.equal(s3.fps, 24);

  const s4 = sampler.collect(makeReport({ framesDropped: 4, framesPerSecond: 24, timestamp: 7000 }));
  assert.equal(s4.dropped, 3);

  sampler.reset();
  assert.equal(sampler.getSample(), null);
  const afterReset = sampler.collect(makeReport({ framesDropped: 0, timestamp: 9000 }));
  assert.equal(afterReset.dropped, 0);
  assert.equal(afterReset.fps, -1);
});

test('createVideoOfferFallbackGuard falls back to data-only after 2.5s without answer or on early failed/closed', () => {
  const timers = new Map();
  let nextTimerId = 1;
  const setTimer = (fn, ms) => {
    const id = nextTimerId++;
    timers.set(id, { fn, ms });
    return id;
  };
  const clearTimer = id => {
    timers.delete(id);
  };

  // 1. Timeout after 2.5s without answer triggers single fallback
  let fallbacks = 0;
  const timeoutGuard = createVideoOfferFallbackGuard({
    includeVideo: true,
    onFallback: () => {
      fallbacks += 1;
    },
    setTimer,
    clearTimer,
  });
  assert.equal(timeoutGuard.armOfferTimeout(), true);
  assert.equal(timers.size, 1);
  const [{ fn: fireTimeout, ms }] = Array.from(timers.values());
  assert.equal(ms, PEER_VIDEO_FALLBACK_MS);
  assert.equal(PEER_VIDEO_FALLBACK_MS, 2500);
  timers.clear();
  fireTimeout();
  assert.equal(fallbacks, 1);
  assert.equal(timeoutGuard.handleConnectionState('failed'), false);
  assert.equal(fallbacks, 1);

  // 2. Receiving answer cancels offer timeout; failed before pcm.onopen still falls back
  let answerGuardFallbacks = 0;
  const answerGuard = createVideoOfferFallbackGuard({
    includeVideo: true,
    onFallback: () => {
      answerGuardFallbacks += 1;
    },
    setTimer,
    clearTimer,
  });
  answerGuard.armOfferTimeout();
  assert.equal(timers.size, 1);
  answerGuard.markAnswerReceived();
  assert.equal(timers.size, 0);
  assert.equal(answerGuard.handleConnectionState('closed'), true);
  assert.equal(answerGuardFallbacks, 1);

  // 3. Once pcm opens, failed/closed does NOT trigger video fallback
  let openedGuardFallbacks = 0;
  const openedGuard = createVideoOfferFallbackGuard({
    includeVideo: true,
    onFallback: () => {
      openedGuardFallbacks += 1;
    },
    setTimer,
    clearTimer,
  });
  openedGuard.armOfferTimeout();
  openedGuard.markPcmOpened();
  assert.equal(timers.size, 0);
  assert.equal(openedGuard.handleConnectionState('failed'), false);
  assert.equal(openedGuardFallbacks, 0);

  // 4. Data-only guard (includeVideo: false) never arms or triggers fallback
  const dataOnlyGuard = createVideoOfferFallbackGuard({
    includeVideo: false,
    onFallback: () => {
      throw new Error('should not fall back when includeVideo is false');
    },
    setTimer,
    clearTimer,
  });
  assert.equal(dataOnlyGuard.armOfferTimeout(), false);
  assert.equal(dataOnlyGuard.handleConnectionState('failed'), false);
});

test('screen controller preserves error across idle screen-state, arms connect timeout on every watch, and clears live state when remote is disabled', () => {
  const timers = new Map();
  let nextTimerId = 1;
  let lastVm = null;
  const sent = [];
  let pipExits = 0;

  const ctrl = createScreenController({
    onSend: msg => sent.push(msg),
    onStateChange: vm => {
      lastVm = vm;
    },
    onExitPip: () => {
      pipExits += 1;
    },
    connectTimeoutMs: SCREEN_CONNECT_TIMEOUT_MS,
    setTimer: (fn, ms) => {
      const id = nextTimerId++;
      timers.set(id, { fn, ms });
      return id;
    },
    clearTimer: id => {
      timers.delete(id);
    },
  });

  ctrl.setConnected(true);
  // Pre-existing idle screen-state from Mac before clicking watch
  ctrl.handleScreenState({
    type: 'screen-state',
    active: false,
    available: true,
    permission: true,
    codec: '',
    width: 0,
    height: 0,
    fps: 0,
    tier: 0,
  });

  // 1. Clicking watch still arms independent connect timeout even when idle screen-state was received
  assert.equal(ctrl.toggleWatch().started, true);
  assert.equal(timers.size, 1);

  // In-flight idle screen-state(active: false) must NOT clear connect timer
  ctrl.handleScreenState({
    type: 'screen-state',
    active: false,
    available: true,
    permission: true,
    codec: '',
    width: 0,
    height: 0,
    fps: 0,
    tier: 0,
  });
  assert.equal(timers.size, 1);

  // Fire timeout -> shows retryable connect_timeout notice
  const [{ fn: fireConnectTimeout }] = Array.from(timers.values());
  timers.clear();
  fireConnectTimeout();
  assert.equal(lastVm.pillState, 'error');
  assert.equal(lastVm.showNotice, true);
  assert.equal(lastVm.noticeText, SCREEN_CONNECT_TIMEOUT_TEXT);
  assert.equal(lastVm.showRetry, true);

  // 2. Retry clears error and arms fresh connect timeout; subsequent screen_unavailable is NOT wiped by trailing screen-state(active: false)
  assert.equal(ctrl.retry(), true);
  assert.equal(timers.size, 1);
  assert.equal(lastVm.showNotice, false);

  for (const [code, expectedNotice] of [
    ['screen_unavailable', SCREEN_UNAVAILABLE_TEXT],
    ['screen_permission_required', SCREEN_PERMISSION_HELP_TEXT],
    ['disabled', SCREEN_REMOTE_DISABLED_TEXT],
  ]) {
    ctrl.handleRemoteError({ type: 'remote-error', code });
    assert.equal(timers.size, 0);
    assert.equal(lastVm.showNotice, true);
    assert.equal(lastVm.noticeText, expectedNotice);
    assert.equal(lastVm.showRetry, true);

    ctrl.handleScreenState({
      type: 'screen-state',
      active: false,
      available: true,
      permission: true,
      codec: '',
      width: 0,
      height: 0,
      fps: 0,
      tier: 0,
    });
    assert.equal(lastVm.pillState, 'error');
    assert.equal(lastVm.showNotice, true);
    assert.equal(lastVm.noticeText, expectedNotice);
    assert.equal(lastVm.showRetry, true);
    assert.equal(ctrl.retry(), true);
  }

  // 3. Active stream becomes live; disabling remote immediately collapses desktop & unblocks OLED blackout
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
  assert.equal(timers.size, 0);
  assert.equal(lastVm.pillState, 'live');
  assert.equal(lastVm.pauseAutoBlackout, true);
  ctrl.handlePipChange(true);

  ctrl.setRemoteEnabled(false);
  assert.equal(pipExits, 1);
  assert.equal(ctrl.isWatching(), false);
  assert.equal(lastVm.topbarActive, false);
  assert.equal(lastVm.cardVisible, false);
  assert.equal(lastVm.pauseAutoBlackout, false);
  assert.equal(ctrl.getState().hasVideoFrame, false);
  assert.equal(ctrl.getState().active, false);

  // Delayed video frame after remote disabled must not resurrect live state
  ctrl.handleVideoFrameReady();
  assert.equal(ctrl.getState().hasVideoFrame, false);

  const blackoutAfterDisable = deriveBlackoutState({
    phase: 'connected',
    muted: false,
    hasPairId: true,
    visible: true,
    autoEnabled: true,
    active: false,
    captionActive: false,
    screenActive: ctrl.isPausingAutoBlackout(),
  });
  assert.equal(blackoutAfterDisable.shouldAutoArm, true);

  // Clicking watch while remote is disabled returns clear notice without starting
  const blocked = ctrl.toggleWatch();
  assert.equal(blocked.ok, false);
  assert.equal(blocked.notice, SCREEN_REMOTE_DISABLED_TEXT);
  assert.equal(sent.at(-1)?.action, 'start');
});

test('requestPipSafe falls back from rejected standard requestPictureInPicture to webkitSetPresentationMode and PiP transition guards background stop', async () => {
  // 1. Standard requestPictureInPicture rejects -> falls back to webkitSetPresentationMode
  const doc = { pictureInPictureEnabled: true, pictureInPictureElement: null };
  const dualVideo = {
    readyState: 2,
    webkitPresentationMode: 'inline',
    requestPictureInPicture() {
      return Promise.reject(new Error('NotAllowedError'));
    },
    webkitSetPresentationMode(mode) {
      dualVideo.webkitPresentationMode = mode;
    },
  };
  const fallbackRes = await requestPipSafe(dualVideo, doc);
  assert.deepEqual(fallbackRes, { attempted: true, entered: true, mode: 'webkit' });

  // 2. Both standard and webkit fail -> returns entered: false cleanly without throwing
  const failingVideo = {
    readyState: 2,
    webkitPresentationMode: 'inline',
    requestPictureInPicture() {
      return Promise.reject(new Error('NotAllowedError'));
    },
    webkitSetPresentationMode() {
      throw new Error('InvalidStateError');
    },
  };
  const failedRes = await requestPipSafe(failingVideo, doc);
  assert.deepEqual(failedRes, { attempted: true, entered: false, mode: 'webkit' });

  // 3. Background visibilitychange within ~600ms PiP transition does not send screen: stop
  let nowMs = 1000;
  const timers = new Map();
  let nextTimerId = 1;
  const sent = [];
  const ctrl = createScreenController({
    onSend: msg => sent.push(msg),
    connectTimeoutMs: 0,
    pipTransitionMs: SCREEN_PIP_TRANSITION_MS,
    now: () => nowMs,
    setTimer: (fn, ms) => {
      const id = nextTimerId++;
      timers.set(id, { fn, ms });
      return id;
    },
    clearTimer: id => {
      timers.delete(id);
    },
  });
  ctrl.setConnected(true);
  ctrl.toggleWatch();
  sent.length = 0;

  assert.equal(ctrl.beginPipTransition(), true);
  nowMs += 150;
  ctrl.handleVisibilityChange(false, { inPip: false });
  assert.equal(sent.length, 0);
  assert.equal(ctrl.isWatching(), true);
  assert.equal(timers.size, 1);

  // PiP completes within the transition window -> cancels stop timer and stays watching in PiP
  nowMs += 100;
  ctrl.handlePipChange(true);
  assert.equal(timers.size, 0);
  assert.equal(sent.length, 0);
  assert.equal(ctrl.isInPip(), true);

  // If PiP actually failed and page stays hidden after the 600ms window, stopWatch cleans up
  ctrl.handlePipChange(false, { pageVisible: true });
  sent.length = 0;
  ctrl.beginPipTransition();
  nowMs += 200;
  ctrl.handleVisibilityChange(false, { inPip: false });
  assert.equal(sent.length, 0);
  assert.equal(timers.size, 1);
  const [{ fn: fireTransitionCheck, ms }] = Array.from(timers.values());
  assert.equal(ms, SCREEN_PIP_TRANSITION_MS - 200);
  timers.clear();
  nowMs += ms;
  fireTransitionCheck();
  assert.deepEqual(sent.pop(), { type: 'screen', action: 'stop' });
  assert.equal(ctrl.isWatching(), false);
});
