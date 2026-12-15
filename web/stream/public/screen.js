export const SCREEN_ACTIONS = Object.freeze(['start', 'stop', 'keyframe']);
export const SCREEN_STATS_INTERVAL_MS = 2000;
export const SCREEN_CONNECT_TIMEOUT_MS = 5000;
export const SCREEN_PIP_TRANSITION_MS = 600;
export const PEER_VIDEO_FALLBACK_MS = 2500;
export const SCREEN_PERMISSION_HELP_TEXT =
  '请在 Mac「系统设置 → 隐私与安全性 → 录屏与系统录音」中允许 Mypeless，然后点重试';
export const SCREEN_UNAVAILABLE_TEXT =
  '当前 Mac 暂不支持桌面画面，请确认 Mac 端已开启并更新至支持版本';
export const SCREEN_CONNECT_TIMEOUT_TEXT =
  '桌面画面连接超时，请检查局域网连接后重试';
export const SCREEN_REMOTE_DISABLED_TEXT =
  'Mac 端已关闭手机远控，开启后可点击重试';

const SCREEN_ACTION_SET = new Set(SCREEN_ACTIONS);

function nonNegInt(value) {
  if (typeof value === 'boolean') return 0;
  const num = Number(value);
  if (!Number.isFinite(num) || num <= 0) return 0;
  return Math.trunc(num);
}

function nonNegRound(value) {
  if (typeof value === 'boolean') return 0;
  const num = Number(value);
  if (!Number.isFinite(num) || num <= 0) return 0;
  return Math.round(num);
}

function normalizeStatsFps(value) {
  if (typeof value === 'boolean') return 0;
  const num = Number(value);
  if (!Number.isFinite(num)) return 0;
  if (num < 0) return -1;
  return Math.round(num);
}

function normalizeCodecName(rawCodec) {
  if (typeof rawCodec !== 'string') return '';
  const lower = rawCodec.trim().toLowerCase();
  if (lower === 'hevc' || lower === 'h265' || lower === 'video/h265' || lower === 'video/hevc') {
    return 'hevc';
  }
  if (lower === 'h264' || lower === 'avc' || lower === 'video/h264') {
    return 'h264';
  }
  return '';
}

function codecTier(codec) {
  const mime = typeof codec?.mimeType === 'string' ? codec.mimeType.trim().toLowerCase() : '';
  if (mime === 'video/h265' || mime === 'video/hevc') return 0;
  if (mime === 'video/h264') return 1;
  return 2;
}

/**
 * Reorders video codecs so HEVC (video/H265) comes first, H.264 second,
 * and remaining codecs keep their relative order.
 */
export function preferHevcAndH264Codecs(codecs) {
  if (!Array.isArray(codecs) || codecs.length === 0) return [];
  const buckets = [[], [], []];
  for (const codec of codecs) {
    if (!codec || typeof codec !== 'object' || typeof codec.mimeType !== 'string') continue;
    buckets[codecTier(codec)].push(codec);
  }
  return [...buckets[0], ...buckets[1], ...buckets[2]];
}

/**
 * Applies HEVC-first, H.264-fallback codec preferences on a recvonly video transceiver.
 */
export function applyVideoCodecPreferences(
  videoTx,
  getCapabilities = globalThis.RTCRtpReceiver?.getCapabilities?.bind(globalThis.RTCRtpReceiver),
) {
  if (!videoTx || typeof videoTx.setCodecPreferences !== 'function') {
    return { applied: false, codecs: [] };
  }
  try {
    const capabilities = typeof getCapabilities === 'function' ? getCapabilities('video') : null;
    const preferred = preferHevcAndH264Codecs(capabilities?.codecs);
    if (!preferred.length) {
      return { applied: false, codecs: [] };
    }
    videoTx.setCodecPreferences(preferred);
    return { applied: true, codecs: preferred };
  } catch {
    return { applied: false, codecs: [] };
  }
}

export function createVideoOfferFallbackGuard({
  includeVideo = true,
  timeoutMs = PEER_VIDEO_FALLBACK_MS,
  onFallback = () => {},
  setTimer = (fn, ms) => setTimeout(fn, ms),
  clearTimer = id => clearTimeout(id),
} = {}) {
  let timer = null;
  let answerReceived = false;
  let pcmOpened = false;
  let triggered = false;
  let disposed = false;

  function clear() {
    if (timer !== null) {
      clearTimer(timer);
      timer = null;
    }
  }

  function trigger() {
    if (disposed || triggered || !includeVideo || pcmOpened) return false;
    triggered = true;
    clear();
    onFallback();
    return true;
  }

  return {
    armOfferTimeout() {
      if (disposed || triggered || !includeVideo || answerReceived || pcmOpened || timeoutMs <= 0) {
        return false;
      }
      clear();
      timer = setTimer(() => {
        timer = null;
        if (!answerReceived && !pcmOpened) {
          trigger();
        }
      }, timeoutMs);
      return true;
    },

    markAnswerReceived() {
      answerReceived = true;
      clear();
    },

    markPcmOpened() {
      pcmOpened = true;
      clear();
    },

    handleConnectionState(connectionState) {
      if (connectionState === 'failed' || connectionState === 'closed') {
        return trigger();
      }
      return false;
    },

    dispose() {
      disposed = true;
      clear();
    },
  };
}

export function buildScreenMessage(action) {
  if (!SCREEN_ACTION_SET.has(action)) return null;
  return { type: 'screen', action };
}

const ZOOM_KEY = 'mypeless.screenZoom';
const ZOOM_LEVELS = [1, 2.2, 3];

export function buildScreenZoomMessage(zoom) {
  if (!ZOOM_LEVELS.includes(zoom)) return null;
  return { type: 'screen', action: 'zoom', zoom, follow: zoom > 1 };
}

function readZoom(storage) {
  try {
    const zoom = Number(storage?.getItem(ZOOM_KEY));
    return ZOOM_LEVELS.includes(zoom) ? zoom : null;
  } catch {
    return null;
  }
}

function defaultZoom(width) {
  return width > 0 && width <= 640 ? 2.2 : 1;
}

export function buildScreenStatsMessage({
  fps = 0,
  dropped = 0,
  rttMs = 0,
  width = 0,
  height = 0,
} = {}) {
  return {
    type: 'screen-stats',
    fps: normalizeStatsFps(fps),
    dropped: nonNegInt(dropped),
    rttMs: nonNegRound(rttMs),
    width: nonNegInt(width),
    height: nonNegInt(height),
  };
}

export function parseScreenStateMessage(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  if (raw.type !== 'screen-state') return null;
  return {
    type: 'screen-state',
    active: Boolean(raw.active),
    zoom: Number.isFinite(raw.zoom) && raw.zoom >= 1 ? raw.zoom : 1,
    follow: raw.follow === true,
    available: Boolean(raw.available),
    permission: Boolean(raw.permission),
    codec: normalizeCodecName(raw.codec),
    width: nonNegInt(raw.width),
    height: nonNegInt(raw.height),
    fps: nonNegInt(raw.fps),
    tier: nonNegInt(raw.tier),
  };
}

export function parseScreenErrorMessage(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  if (raw.type !== 'remote-error') return null;
  if (raw.code !== 'screen_permission_required' && raw.code !== 'screen_unavailable') {
    return null;
  }
  return {
    type: 'remote-error',
    code: raw.code,
  };
}

function iterateStatsReport(report) {
  if (!report) return [];
  if (typeof report.values === 'function') return Array.from(report.values());
  if (Array.isArray(report)) return report;
  if (typeof report[Symbol.iterator] === 'function') return Array.from(report);
  return [];
}

/**
 * Extracts inbound video FPS, dropped frames, resolution, and candidate-pair RTT
 * from an RTCStatsReport for Mac-side adaptive quality control.
 */
export function extractScreenStatsFromReport(
  report,
  prevSample = null,
  fallbackDimensions = {},
) {
  const entries = iterateStatsReport(report);
  if (!entries.length) {
    return { stats: null, sample: prevSample };
  }

  let videoStat = null;
  let selectedPairId = '';
  const candidatePairs = new Map();

  for (const stat of entries) {
    if (!stat || typeof stat !== 'object') continue;
    if (stat.type === 'inbound-rtp' && (stat.kind === 'video' || stat.mediaType === 'video')) {
      if (!videoStat || nonNegInt(stat.bytesReceived) > nonNegInt(videoStat.bytesReceived)) {
        videoStat = stat;
      }
    } else if (stat.type === 'transport' && typeof stat.selectedCandidatePairId === 'string') {
      selectedPairId = stat.selectedCandidatePairId;
    } else if (stat.type === 'candidate-pair') {
      candidatePairs.set(stat.id ?? `pair-${candidatePairs.size}`, stat);
    }
  }

  if (!videoStat) {
    return { stats: null, sample: prevSample };
  }

  let pairStat = selectedPairId ? candidatePairs.get(selectedPairId) ?? null : null;
  if (!pairStat) {
    for (const pair of candidatePairs.values()) {
      if ((pair.nominated || pair.selected) && pair.state === 'succeeded') {
        pairStat = pair;
        break;
      }
    }
  }
  if (!pairStat) {
    for (const pair of candidatePairs.values()) {
      if (pair.state === 'succeeded' && Number.isFinite(pair.currentRoundTripTime)) {
        pairStat = pair;
        break;
      }
    }
  }

  let fps = -1;
  if (Number.isFinite(videoStat.framesPerSecond) && videoStat.framesPerSecond >= 0) {
    fps = Math.round(videoStat.framesPerSecond);
  } else if (
    prevSample
    && Number.isFinite(videoStat.framesDecoded)
    && Number.isFinite(prevSample.framesDecoded)
    && Number.isFinite(videoStat.timestamp)
    && Number.isFinite(prevSample.timestamp)
    && videoStat.timestamp > prevSample.timestamp
    && videoStat.framesDecoded >= prevSample.framesDecoded
  ) {
    const dtMs = videoStat.timestamp - prevSample.timestamp;
    fps = Math.round(((videoStat.framesDecoded - prevSample.framesDecoded) * 1000) / dtMs);
  }

  const currDropped = nonNegInt(videoStat.framesDropped);
  const prevDropped = prevSample && Number.isFinite(prevSample.framesDropped)
    ? nonNegInt(prevSample.framesDropped)
    : 0;
  const dropped = Math.max(0, currDropped - prevDropped);
  const width = nonNegInt(videoStat.frameWidth) || nonNegInt(fallbackDimensions?.width);
  const height = nonNegInt(videoStat.frameHeight) || nonNegInt(fallbackDimensions?.height);
  const rttMs = (
    pairStat && Number.isFinite(pairStat.currentRoundTripTime) && pairStat.currentRoundTripTime >= 0
  )
    ? Math.round(pairStat.currentRoundTripTime * 1000)
    : 0;

  return {
    stats: buildScreenStatsMessage({ fps, dropped, rttMs, width, height }),
    sample: {
      framesDecoded: Number.isFinite(videoStat.framesDecoded) ? nonNegInt(videoStat.framesDecoded) : null,
      framesDropped: currDropped,
      timestamp: Number.isFinite(videoStat.timestamp) ? videoStat.timestamp : null,
    },
  };
}

export function createScreenStatsSampler() {
  let prevSample = null;
  return {
    collect(report, fallbackDimensions = {}) {
      const { stats, sample } = extractScreenStatsFromReport(report, prevSample, fallbackDimensions);
      prevSample = sample;
      return stats;
    },
    reset() {
      prevSample = null;
    },
    getSample() {
      return prevSample ? { ...prevSample } : null;
    },
  };
}

export function detectPipCapabilities(video, doc = globalThis.document) {
  if (!video) {
    return { supported: false, ready: false, mode: 'none' };
  }
  const hasReadyState = typeof video.readyState === 'number';
  const hasFrame = !hasReadyState || video.readyState >= 1;

  const standardSupported = doc?.pictureInPictureEnabled !== false
    && typeof video.requestPictureInPicture === 'function'
    && video.disablePictureInPicture !== true;
  if (standardSupported) {
    return { supported: true, ready: hasFrame, mode: 'standard' };
  }

  if (typeof video.webkitSetPresentationMode === 'function') {
    if (typeof video.webkitSupportsPresentationMode === 'function') {
      const webkitSupports = video.webkitSupportsPresentationMode('picture-in-picture') === true;
      if (!hasReadyState || video.readyState >= 1) {
        return {
          supported: webkitSupports,
          ready: webkitSupports,
          mode: webkitSupports ? 'webkit' : 'none',
        };
      }
      // On iOS Safari, webkitSupportsPresentationMode can return false until metadata arrives.
      return { supported: true, ready: false, mode: 'webkit' };
    }
    return { supported: true, ready: hasFrame, mode: 'webkit' };
  }

  return { supported: false, ready: false, mode: 'none' };
}

export function isVideoInPip(video, doc = globalThis.document) {
  if (doc?.pictureInPictureElement && (!video || doc.pictureInPictureElement === video)) {
    return true;
  }
  return video?.webkitPresentationMode === 'picture-in-picture';
}

function tryWebkitPip(video) {
  if (typeof video?.webkitSetPresentationMode !== 'function') {
    return { attempted: false, entered: false, mode: 'none' };
  }
  try {
    video.webkitSetPresentationMode('picture-in-picture');
    return {
      attempted: true,
      entered: video.webkitPresentationMode === 'picture-in-picture',
      mode: 'webkit',
    };
  } catch {
    return { attempted: true, entered: false, mode: 'webkit' };
  }
}

export function requestPipSafe(video, doc = globalThis.document) {
  if (!video) {
    return Promise.resolve({ attempted: false, entered: false, mode: 'none' });
  }
  if (isVideoInPip(video, doc)) {
    return Promise.resolve({ attempted: false, entered: true, mode: 'active' });
  }
  const cap = detectPipCapabilities(video, doc);
  if (!cap.supported) {
    return Promise.resolve({ attempted: false, entered: false, mode: 'none' });
  }
  if (cap.mode === 'standard') {
    const fallbackOrFail = () => {
      const fallback = tryWebkitPip(video);
      if (fallback.attempted) return fallback;
      return { attempted: true, entered: false, mode: 'standard' };
    };
    try {
      const res = video.requestPictureInPicture();
      if (res && typeof res.then === 'function') {
        return res.then(
          () => ({ attempted: true, entered: true, mode: 'standard' }),
          fallbackOrFail,
        );
      }
      return Promise.resolve({ attempted: true, entered: true, mode: 'standard' });
    } catch {
      return Promise.resolve(fallbackOrFail());
    }
  }
  return Promise.resolve(tryWebkitPip(video));
}

export function exitPipSafe(video, doc = globalThis.document) {
  if (doc?.pictureInPictureElement && typeof doc.exitPictureInPicture === 'function') {
    try {
      const res = doc.exitPictureInPicture();
      if (res && typeof res.then === 'function') {
        return res.then(() => true, () => false);
      }
      return Promise.resolve(true);
    } catch {
      return Promise.resolve(false);
    }
  }
  if (video?.webkitPresentationMode === 'picture-in-picture' && typeof video.webkitSetPresentationMode === 'function') {
    try {
      video.webkitSetPresentationMode('inline');
      return Promise.resolve(true);
    } catch {
      return Promise.resolve(false);
    }
  }
  return Promise.resolve(false);
}

export function isVideoFullscreenSupported(container, video, doc = globalThis.document) {
  const stdAllowed = doc?.fullscreenEnabled !== false;
  if (stdAllowed && (typeof container?.requestFullscreen === 'function' || typeof video?.requestFullscreen === 'function')) {
    return true;
  }
  const webkitAllowed = doc?.webkitFullscreenEnabled !== false;
  if (webkitAllowed && (typeof container?.webkitRequestFullscreen === 'function' || typeof video?.webkitRequestFullscreen === 'function')) {
    return true;
  }
  if (typeof video?.webkitEnterFullscreen === 'function' && video?.webkitSupportsFullscreen !== false) {
    return true;
  }
  return false;
}

function invokeFullscreenCall(target, methodName, mode) {
  try {
    const res = target[methodName]();
    if (res && typeof res.then === 'function') {
      return res.then(
        () => ({ attempted: true, entered: true, mode }),
        () => ({ attempted: true, entered: false, mode }),
      );
    }
    return Promise.resolve({ attempted: true, entered: true, mode });
  } catch {
    return Promise.resolve({ attempted: true, entered: false, mode });
  }
}

export function requestVideoFullscreenSafe(container, video, doc = globalThis.document) {
  const stdAllowed = doc?.fullscreenEnabled !== false;
  if (stdAllowed && typeof container?.requestFullscreen === 'function') {
    return invokeFullscreenCall(container, 'requestFullscreen', 'standard-container');
  }
  if (stdAllowed && typeof video?.requestFullscreen === 'function') {
    return invokeFullscreenCall(video, 'requestFullscreen', 'standard-video');
  }
  const webkitAllowed = doc?.webkitFullscreenEnabled !== false;
  if (webkitAllowed && typeof container?.webkitRequestFullscreen === 'function') {
    return invokeFullscreenCall(container, 'webkitRequestFullscreen', 'webkit-container');
  }
  if (webkitAllowed && typeof video?.webkitRequestFullscreen === 'function') {
    return invokeFullscreenCall(video, 'webkitRequestFullscreen', 'webkit-video');
  }
  if (typeof video?.webkitEnterFullscreen === 'function' && video?.webkitSupportsFullscreen !== false) {
    return invokeFullscreenCall(video, 'webkitEnterFullscreen', 'ios-video');
  }
  return Promise.resolve({ attempted: false, entered: false, mode: 'none' });
}

export function exitVideoFullscreenSafe(video, doc = globalThis.document) {
  if (doc?.fullscreenElement && typeof doc.exitFullscreen === 'function') {
    try {
      const res = doc.exitFullscreen();
      if (res && typeof res.then === 'function') return res.then(() => true, () => false);
      return Promise.resolve(true);
    } catch {
      return Promise.resolve(false);
    }
  }
  if (doc?.webkitFullscreenElement && typeof doc.webkitExitFullscreen === 'function') {
    try {
      const res = doc.webkitExitFullscreen();
      if (res && typeof res.then === 'function') return res.then(() => true, () => false);
      return Promise.resolve(true);
    } catch {
      return Promise.resolve(false);
    }
  }
  if (video?.webkitDisplayingFullscreen && typeof video.webkitExitFullscreen === 'function') {
    try {
      video.webkitExitFullscreen();
      return Promise.resolve(true);
    } catch {
      return Promise.resolve(false);
    }
  }
  return Promise.resolve(false);
}

export function formatScreenBadge({
  codec = '',
  fps = 0,
  hasVideoFrame = false,
  active = false,
} = {}) {
  if (!hasVideoFrame && !active) {
    return '连接画面中…';
  }
  const normalized = normalizeCodecName(codec);
  const codecLabel = normalized === 'hevc'
    ? 'HEVC'
    : normalized === 'h264'
      ? 'H.264'
      : '';
  const safeFps = nonNegInt(fps);
  const fpsLabel = safeFps > 0 ? `自动 ${safeFps}fps` : '自动画质';
  return codecLabel ? `${codecLabel} · ${fpsLabel}` : fpsLabel;
}

export function deriveScreenViewModel({
  targetZoom = 1,
  connected = false,
  watching = false,
  pipActive = false,
  pipSupported = false,
  pipReady = false,
  fullscreenSupported = false,
  hasVideoFrame = false,
  hasScreenState = false,
  available = false,
  permission = true,
  active = false,
  codec = '',
  fps = 0,
  errorCode = null,
} = {}) {
  const isConnected = Boolean(connected);
  const isWatching = isConnected && Boolean(watching);
  const inPip = isWatching && Boolean(pipActive);

  const showPermissionPrompt = isWatching && (
    errorCode === 'screen_permission_required'
    || (hasScreenState && !permission)
  );
  const showDisabledPrompt = isWatching && !showPermissionPrompt && errorCode === 'disabled';
  const showTimeoutPrompt = isWatching && !showPermissionPrompt && !showDisabledPrompt && errorCode === 'connect_timeout';
  const showUnavailablePrompt = isWatching && !showPermissionPrompt && !showDisabledPrompt && !showTimeoutPrompt && (
    errorCode === 'screen_unavailable'
    || errorCode === 'unsupported_timeout'
    || (hasScreenState && !available)
  );
  const hasNotice = showPermissionPrompt || showDisabledPrompt || showTimeoutPrompt || showUnavailablePrompt;
  const cardVisible = isWatching && !inPip;
  const live = !hasNotice && (Boolean(hasVideoFrame) || Boolean(active));

  let pillState = 'connecting';
  let badgeText = formatScreenBadge({ codec, fps, hasVideoFrame, active });
  let noticeText = '';
  if (showPermissionPrompt) {
    pillState = 'error';
    badgeText = '需要录屏权限';
    noticeText = SCREEN_PERMISSION_HELP_TEXT;
  } else if (showDisabledPrompt) {
    pillState = 'error';
    badgeText = '远控已关闭';
    noticeText = SCREEN_REMOTE_DISABLED_TEXT;
  } else if (showTimeoutPrompt) {
    pillState = 'error';
    badgeText = '连接超时';
    noticeText = SCREEN_CONNECT_TIMEOUT_TEXT;
  } else if (showUnavailablePrompt) {
    pillState = 'error';
    badgeText = '暂不可用';
    noticeText = SCREEN_UNAVAILABLE_TEXT;
  } else if (live) {
    pillState = 'live';
  }

  return {
    topbarActive: isWatching,
    cardVisible,
    showNotice: hasNotice,
    noticeText,
    showRetry: hasNotice,
    pillState,
    badgeText,
    zoomed: targetZoom > 1,
    zoomLabel: targetZoom === 3 ? '特写 3×' : targetZoom === 2.2 ? '放大镜 2.2×' : '全屏',
    showPipButton: Boolean(pipSupported) && !hasNotice,
    pipButtonDisabled: !pipSupported || !pipReady || hasNotice,
    showFullscreenButton: Boolean(fullscreenSupported) && !hasNotice,
    fullscreenButtonDisabled: !fullscreenSupported || !hasVideoFrame || hasNotice,
    pauseAutoBlackout: isWatching,
    shouldCollectStats: isWatching && !hasNotice,
  };
}

export function createScreenController({
  storage = null,
  viewportWidth = globalThis.innerWidth,
  onSend = () => true,
  onStateChange = () => {},
  onExitPip = () => {},
  isPipActive = () => false,
  connectTimeoutMs = SCREEN_CONNECT_TIMEOUT_MS,
  pipTransitionMs = SCREEN_PIP_TRANSITION_MS,
  now = () => Date.now(),
  setTimer = (fn, ms) => setTimeout(fn, ms),
  clearTimer = id => clearTimeout(id),
} = {}) {
  let manualZoom = readZoom(storage);
  let pendingZoomSync = false;
  const state = {
    targetZoom: manualZoom ?? defaultZoom(viewportWidth),
    connected: false,
    remoteEnabled: true,
    watching: false,
    pipActive: false,
    pipSupported: false,
    pipReady: false,
    fullscreenSupported: false,
    hasVideoFrame: false,
    hasScreenState: false,
    available: false,
    permission: true,
    active: false,
    codec: '',
    width: 0,
    height: 0,
    fps: 0,
    tier: 0,
    errorCode: null,
  };
  let connectTimer = null;
  let pipTransitionTimer = null;
  let pipTransitionUntil = 0;
  let pageVisibleState = true;

  function stopConnectTimer() {
    if (connectTimer !== null) {
      clearTimer(connectTimer);
      connectTimer = null;
    }
  }

  function stopPipTransitionTimer() {
    if (pipTransitionTimer !== null) {
      clearTimer(pipTransitionTimer);
      pipTransitionTimer = null;
    }
  }

  function clearPipTransition() {
    pipTransitionUntil = 0;
    stopPipTransitionTimer();
  }

  function armConnectTimer() {
    stopConnectTimer();
    if (connectTimeoutMs <= 0) return;
    connectTimer = setTimer(() => {
      connectTimer = null;
      if (state.watching && !state.active && !state.hasVideoFrame && !state.errorCode) {
        state.errorCode = state.hasScreenState ? 'connect_timeout' : 'unsupported_timeout';
        notify();
      }
    }, connectTimeoutMs);
  }

  function notify() {
    onStateChange(deriveScreenViewModel(state), { ...state });
  }

  function changeZoom(zoom) {
    if (zoom === state.targetZoom) return;
    state.targetZoom = zoom;
    if (state.watching) {
      pendingZoomSync = true;
      onSend(buildScreenZoomMessage(zoom));
    }
    notify();
  }

  function startWatch() {
    state.watching = true;
    state.active = false;
    state.hasVideoFrame = false;
    state.permission = true;
    state.errorCode = null;
    pendingZoomSync = true;
    onSend(buildScreenMessage('start'));
    if (state.targetZoom > 1) onSend(buildScreenZoomMessage(state.targetZoom));
    armConnectTimer();
    notify();
  }

  function stopWatch({ sendStop = true, exitPip = true } = {}) {
    stopConnectTimer();
    clearPipTransition();
    const wasActive = state.watching || state.pipActive || state.active || state.hasVideoFrame;
    if (!wasActive && !state.errorCode) return false;
    const wasPip = state.pipActive;
    state.watching = false;
    state.pipActive = false;
    state.active = false;
    state.hasVideoFrame = false;
    state.errorCode = null;
    if (sendStop) {
      onSend(buildScreenMessage('stop'));
    }
    if (exitPip && wasPip) {
      onExitPip();
    }
    notify();
    return true;
  }

  return {
    getState() {
      return { ...state };
    },

    getViewModel() {
      return deriveScreenViewModel(state);
    },

    isWatching() {
      return state.connected && state.watching;
    },

    isInPip() {
      return state.connected && state.watching && state.pipActive;
    },

    isPausingAutoBlackout() {
      return state.connected && state.watching;
    },

    setMediaCapabilities({ pipSupported, pipReady, fullscreenSupported } = {}) {
      let changed = false;
      if (pipSupported !== undefined && state.pipSupported !== Boolean(pipSupported)) {
        state.pipSupported = Boolean(pipSupported);
        changed = true;
      }
      if (pipReady !== undefined && state.pipReady !== Boolean(pipReady)) {
        state.pipReady = Boolean(pipReady);
        changed = true;
      }
      if (fullscreenSupported !== undefined && state.fullscreenSupported !== Boolean(fullscreenSupported)) {
        state.fullscreenSupported = Boolean(fullscreenSupported);
        changed = true;
      }
      if (changed) notify();
    },

    setConnected(connected) {
      const next = Boolean(connected);
      if (state.connected === next) return;
      state.connected = next;
      if (!next) {
        stopConnectTimer();
        clearPipTransition();
        const wasPip = state.pipActive;
        state.remoteEnabled = true;
        state.watching = false;
        state.pipActive = false;
        state.hasVideoFrame = false;
        state.hasScreenState = false;
        state.available = false;
        state.permission = true;
        state.active = false;
        state.codec = '';
        state.width = 0;
        state.height = 0;
        state.fps = 0;
        state.tier = 0;
        state.errorCode = null;
        if (wasPip) onExitPip();
      }
      notify();
    },

    setRemoteEnabled(enabled) {
      const next = Boolean(enabled);
      if (
        state.remoteEnabled === next
        && (next || (!state.watching && !state.pipActive && !state.active && !state.hasVideoFrame && !state.errorCode))
      ) {
        return;
      }
      state.remoteEnabled = next;
      if (!next) {
        stopConnectTimer();
        clearPipTransition();
        const wasPip = state.pipActive;
        const changed = state.watching || state.pipActive || state.active || state.hasVideoFrame || Boolean(state.errorCode);
        state.watching = false;
        state.pipActive = false;
        state.active = false;
        state.hasVideoFrame = false;
        state.errorCode = null;
        if (wasPip) {
          onExitPip();
        }
        if (changed) {
          notify();
        }
        return;
      }
      notify();
    },

    setViewportWidth(width) {
      if (manualZoom === null) changeZoom(defaultZoom(width));
    },

    cycleZoom() {
      const index = ZOOM_LEVELS.indexOf(state.targetZoom);
      manualZoom = ZOOM_LEVELS[(index + 1) % ZOOM_LEVELS.length];
      try {
        storage?.setItem(ZOOM_KEY, String(manualZoom));
      } catch {}
      changeZoom(manualZoom);
    },

    toggleWatch() {
      if (state.watching) {
        stopWatch({ sendStop: true, exitPip: true });
        return { ok: true, started: false, notice: '' };
      }
      if (!state.connected) {
        return { ok: false, started: false, reason: 'disconnected', notice: '控制通道未就绪，请稍候重试' };
      }
      if (!state.remoteEnabled) {
        return { ok: false, started: false, reason: 'disabled', notice: SCREEN_REMOTE_DISABLED_TEXT };
      }
      if ((state.hasScreenState && !state.available) || state.errorCode === 'screen_unavailable') {
        return { ok: false, started: false, reason: 'unavailable', notice: SCREEN_UNAVAILABLE_TEXT };
      }
      state.pipActive = false;
      startWatch();
      return { ok: true, started: true, notice: '' };
    },

    stopWatch,

    retry() {
      if (!state.connected || !state.remoteEnabled) return false;
      startWatch();
      return true;
    },

    requestKeyframe() {
      if (!state.connected || !state.watching) return false;
      return Boolean(onSend(buildScreenMessage('keyframe')));
    },

    beginPipTransition() {
      if (!state.watching) return false;
      stopPipTransitionTimer();
      const duration = Number.isFinite(pipTransitionMs) && pipTransitionMs > 0 ? pipTransitionMs : 0;
      pipTransitionUntil = duration > 0 ? now() + duration : 0;
      return duration > 0;
    },

    handleScreenState(raw) {
      const parsed = parseScreenStateMessage(raw);
      if (!parsed) return false;
      state.hasScreenState = true;
      state.available = parsed.available;
      state.permission = parsed.permission;
      state.active = parsed.active;
      state.codec = parsed.codec;
      state.width = parsed.width;
      state.height = parsed.height;
      state.fps = parsed.fps;
      state.tier = parsed.tier;
      if (state.watching && parsed.active && pendingZoomSync) {
        pendingZoomSync = false;
        const target = buildScreenZoomMessage(state.targetZoom);
        if (parsed.zoom !== target.zoom || parsed.follow !== target.follow) onSend(target);
      }

      if (!parsed.permission) {
        stopConnectTimer();
        if (state.watching) {
          state.errorCode = 'screen_permission_required';
          state.hasVideoFrame = false;
        }
      } else if (!parsed.available) {
        stopConnectTimer();
        if (state.watching) {
          state.errorCode = 'screen_unavailable';
          state.hasVideoFrame = false;
        }
      } else if (parsed.active) {
        stopConnectTimer();
        if (
          state.errorCode === 'screen_permission_required'
          || state.errorCode === 'screen_unavailable'
          || state.errorCode === 'disabled'
          || state.errorCode === 'unsupported_timeout'
          || state.errorCode === 'connect_timeout'
        ) {
          state.errorCode = null;
        }
      } else if (state.watching && !state.errorCode) {
        state.hasVideoFrame = false;
      }
      notify();
      return true;
    },

    handleRemoteError(raw) {
      if (raw && typeof raw === 'object' && !Array.isArray(raw) && raw.type === 'remote-error' && raw.code === 'disabled') {
        if (!state.watching) return null;
        stopConnectTimer();
        state.active = false;
        state.hasVideoFrame = false;
        state.errorCode = 'disabled';
        notify();
        return { code: 'disabled', notice: SCREEN_REMOTE_DISABLED_TEXT };
      }
      const parsed = parseScreenErrorMessage(raw);
      if (!parsed) return null;
      stopConnectTimer();
      if (parsed.code === 'screen_permission_required') {
        state.permission = false;
        if (state.watching) {
          state.active = false;
          state.hasVideoFrame = false;
          state.errorCode = 'screen_permission_required';
          notify();
        }
        return { code: parsed.code, notice: SCREEN_PERMISSION_HELP_TEXT };
      }
      if (parsed.code === 'screen_unavailable') {
        state.available = false;
        if (state.watching) {
          state.active = false;
          state.hasVideoFrame = false;
          state.errorCode = 'screen_unavailable';
          notify();
        }
        return { code: parsed.code, notice: SCREEN_UNAVAILABLE_TEXT };
      }
      return null;
    },

    handleVideoFrameReady() {
      if (!state.watching || !state.remoteEnabled) return;
      stopConnectTimer();
      if (!state.hasVideoFrame || state.errorCode === 'unsupported_timeout' || state.errorCode === 'connect_timeout') {
        state.hasVideoFrame = true;
        if (state.errorCode === 'unsupported_timeout' || state.errorCode === 'connect_timeout') {
          state.errorCode = null;
        }
        notify();
      }
    },

    handlePipChange(inPip, { pageVisible = true } = {}) {
      const next = Boolean(inPip);
      if (!state.watching) {
        clearPipTransition();
        if (state.pipActive) {
          state.pipActive = false;
          notify();
        }
        return;
      }
      if (next) {
        clearPipTransition();
        if (!state.pipActive) {
          state.pipActive = true;
          notify();
        }
        return;
      }
      if (!state.pipActive) return;
      state.pipActive = false;
      if (!pageVisible) {
        stopWatch({ sendStop: true, exitPip: false });
        return;
      }
      onSend(buildScreenMessage('keyframe'));
      notify();
    },

    handleVisibilityChange(visible, { inPip = null } = {}) {
      pageVisibleState = Boolean(visible);
      const inPipTransition = !state.pipActive && pipTransitionUntil > 0 && now() < pipTransitionUntil;
      if (inPip !== null && inPip !== undefined) {
        if (Boolean(inPip)) {
          clearPipTransition();
          state.pipActive = true;
        } else if (!inPipTransition) {
          state.pipActive = false;
        }
      }
      if (!pageVisibleState) {
        if (state.watching && !state.pipActive) {
          if (inPipTransition) {
            const remaining = Math.max(1, pipTransitionUntil - now());
            stopPipTransitionTimer();
            pipTransitionTimer = setTimer(() => {
              pipTransitionTimer = null;
              pipTransitionUntil = 0;
              if (!pageVisibleState && state.watching && !state.pipActive) {
                if (isPipActive()) {
                  state.pipActive = true;
                  notify();
                  return;
                }
                stopWatch({ sendStop: true, exitPip: false });
              }
            }, remaining);
            return;
          }
          stopWatch({ sendStop: true, exitPip: false });
        }
        return;
      }
      stopPipTransitionTimer();
      if (state.watching && !state.pipActive) {
        onSend(buildScreenMessage('keyframe'));
      }
      notify();
    },

    reset() {
      stopConnectTimer();
      clearPipTransition();
      const wasPip = state.pipActive;
      state.connected = false;
      state.remoteEnabled = true;
      state.watching = false;
      state.pipActive = false;
      state.hasVideoFrame = false;
      state.hasScreenState = false;
      state.available = false;
      state.permission = true;
      state.active = false;
      state.codec = '';
      state.width = 0;
      state.height = 0;
      state.fps = 0;
      state.tier = 0;
      state.errorCode = null;
      if (wasPip) onExitPip();
      notify();
    },
  };
}
