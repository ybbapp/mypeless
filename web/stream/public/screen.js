export const SCREEN_ACTIONS = Object.freeze(['start', 'stop', 'keyframe']);
export const SCREEN_STATS_INTERVAL_MS = 2000;
export const SCREEN_CONNECT_TIMEOUT_MS = 4500;
export const SCREEN_PERMISSION_HELP_TEXT =
  '请在 Mac「系统设置 → 隐私与安全性 → 录屏与系统录音」中允许 Mypeless，然后点重试';
export const SCREEN_UNAVAILABLE_TEXT =
  '当前 Mac 暂不支持桌面画面，请确认 Mac 端已开启并更新至支持版本';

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

export function buildScreenMessage(action) {
  if (!SCREEN_ACTION_SET.has(action)) return null;
  return { type: 'screen', action };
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
    fps: nonNegRound(fps),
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

  let fps = 0;
  if (Number.isFinite(videoStat.framesPerSecond) && videoStat.framesPerSecond >= 0) {
    fps = Math.round(videoStat.framesPerSecond);
  } else if (
    prevSample
    && Number.isFinite(videoStat.framesDecoded)
    && Number.isFinite(videoStat.timestamp)
    && videoStat.timestamp > prevSample.timestamp
    && videoStat.framesDecoded >= prevSample.framesDecoded
  ) {
    const dtMs = videoStat.timestamp - prevSample.timestamp;
    fps = Math.round(((videoStat.framesDecoded - prevSample.framesDecoded) * 1000) / dtMs);
  }

  const dropped = nonNegInt(videoStat.framesDropped);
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
      framesDecoded: nonNegInt(videoStat.framesDecoded),
      timestamp: Number.isFinite(videoStat.timestamp) ? videoStat.timestamp : 0,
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
    try {
      const res = video.requestPictureInPicture();
      if (res && typeof res.then === 'function') {
        return res.then(
          () => ({ attempted: true, entered: true, mode: 'standard' }),
          () => ({ attempted: true, entered: false, mode: 'standard' }),
        );
      }
      return Promise.resolve({ attempted: true, entered: true, mode: 'standard' });
    } catch {
      return Promise.resolve({ attempted: true, entered: false, mode: 'standard' });
    }
  }
  try {
    video.webkitSetPresentationMode('picture-in-picture');
    return Promise.resolve({
      attempted: true,
      entered: video.webkitPresentationMode === 'picture-in-picture',
      mode: 'webkit',
    });
  } catch {
    return Promise.resolve({ attempted: true, entered: false, mode: 'webkit' });
  }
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
  const showUnavailablePrompt = isWatching && !showPermissionPrompt && (
    errorCode === 'screen_unavailable'
    || errorCode === 'unsupported_timeout'
    || (hasScreenState && !available)
  );
  const hasNotice = showPermissionPrompt || showUnavailablePrompt;
  const cardVisible = isWatching && !inPip;
  const live = !hasNotice && (Boolean(hasVideoFrame) || Boolean(active));

  let pillState = 'connecting';
  let badgeText = formatScreenBadge({ codec, fps, hasVideoFrame, active });
  if (showPermissionPrompt) {
    pillState = 'error';
    badgeText = '需要录屏权限';
  } else if (showUnavailablePrompt) {
    pillState = 'error';
    badgeText = '暂不可用';
  } else if (live) {
    pillState = 'live';
  }

  return {
    topbarActive: isWatching,
    cardVisible,
    showNotice: hasNotice,
    noticeText: showPermissionPrompt
      ? SCREEN_PERMISSION_HELP_TEXT
      : showUnavailablePrompt
        ? SCREEN_UNAVAILABLE_TEXT
        : '',
    showRetry: hasNotice,
    pillState,
    badgeText,
    showPipButton: Boolean(pipSupported) && !hasNotice,
    pipButtonDisabled: !pipSupported || !pipReady || hasNotice,
    showFullscreenButton: Boolean(fullscreenSupported) && !hasNotice,
    fullscreenButtonDisabled: !fullscreenSupported || !hasVideoFrame || hasNotice,
    pauseAutoBlackout: isWatching,
    shouldCollectStats: isWatching && !hasNotice,
  };
}

export function createScreenController({
  onSend = () => true,
  onStateChange = () => {},
  onExitPip = () => {},
  connectTimeoutMs = SCREEN_CONNECT_TIMEOUT_MS,
  setTimer = (fn, ms) => setTimeout(fn, ms),
  clearTimer = id => clearTimeout(id),
} = {}) {
  const state = {
    connected: false,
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

  function stopConnectTimer() {
    if (connectTimer !== null) {
      clearTimer(connectTimer);
      connectTimer = null;
    }
  }

  function armConnectTimer() {
    stopConnectTimer();
    if (state.hasScreenState || state.hasVideoFrame || connectTimeoutMs <= 0) return;
    connectTimer = setTimer(() => {
      connectTimer = null;
      if (state.watching && !state.hasScreenState && !state.hasVideoFrame) {
        state.errorCode = 'unsupported_timeout';
        notify();
      }
    }, connectTimeoutMs);
  }

  function notify() {
    onStateChange(deriveScreenViewModel(state), { ...state });
  }

  function stopWatch({ sendStop = true, exitPip = true } = {}) {
    stopConnectTimer();
    const wasActive = state.watching || state.pipActive;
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
        const wasPip = state.pipActive;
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

    toggleWatch() {
      if (state.watching) {
        stopWatch({ sendStop: true, exitPip: true });
        return { ok: true, started: false, notice: '' };
      }
      if (!state.connected) {
        return { ok: false, started: false, reason: 'disconnected', notice: '控制通道未就绪，请稍候重试' };
      }
      if ((state.hasScreenState && !state.available) || state.errorCode === 'screen_unavailable') {
        return { ok: false, started: false, reason: 'unavailable', notice: SCREEN_UNAVAILABLE_TEXT };
      }
      state.watching = true;
      state.pipActive = false;
      state.permission = true;
      state.errorCode = null;
      onSend(buildScreenMessage('start'));
      armConnectTimer();
      notify();
      return { ok: true, started: true, notice: '' };
    },

    stopWatch,

    retry() {
      if (!state.connected) return false;
      state.watching = true;
      state.permission = true;
      state.errorCode = null;
      onSend(buildScreenMessage('start'));
      armConnectTimer();
      notify();
      return true;
    },

    requestKeyframe() {
      if (!state.connected || !state.watching) return false;
      return Boolean(onSend(buildScreenMessage('keyframe')));
    },

    handleScreenState(raw) {
      const parsed = parseScreenStateMessage(raw);
      if (!parsed) return false;
      stopConnectTimer();
      state.hasScreenState = true;
      state.available = parsed.available;
      state.permission = parsed.permission;
      state.active = parsed.active;
      state.codec = parsed.codec;
      state.width = parsed.width;
      state.height = parsed.height;
      state.fps = parsed.fps;
      state.tier = parsed.tier;

      if (state.watching) {
        if (!parsed.permission) {
          state.errorCode = 'screen_permission_required';
        } else if (!parsed.available) {
          state.errorCode = 'screen_unavailable';
        } else if (
          state.errorCode === 'screen_permission_required'
          || state.errorCode === 'screen_unavailable'
          || state.errorCode === 'unsupported_timeout'
        ) {
          state.errorCode = null;
        }
      }
      notify();
      return true;
    },

    handleRemoteError(raw) {
      const parsed = parseScreenErrorMessage(raw);
      if (!parsed) return null;
      stopConnectTimer();
      if (parsed.code === 'screen_permission_required') {
        state.permission = false;
        if (state.watching) {
          state.errorCode = 'screen_permission_required';
          notify();
        }
        return { code: parsed.code, notice: SCREEN_PERMISSION_HELP_TEXT };
      }
      if (parsed.code === 'screen_unavailable') {
        state.available = false;
        if (state.watching) {
          state.errorCode = 'screen_unavailable';
          notify();
        }
        return { code: parsed.code, notice: SCREEN_UNAVAILABLE_TEXT };
      }
      return null;
    },

    handleVideoFrameReady() {
      stopConnectTimer();
      if (!state.hasVideoFrame) {
        state.hasVideoFrame = true;
        if (state.errorCode === 'unsupported_timeout') {
          state.errorCode = null;
        }
        notify();
      }
    },

    handlePipChange(inPip, { pageVisible = true } = {}) {
      const next = Boolean(inPip);
      if (!state.watching) {
        if (state.pipActive) {
          state.pipActive = false;
          notify();
        }
        return;
      }
      if (next) {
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
      if (inPip !== null && inPip !== undefined) {
        state.pipActive = Boolean(inPip);
      }
      if (!visible) {
        if (state.watching && !state.pipActive) {
          stopWatch({ sendStop: true, exitPip: false });
        }
        return;
      }
      if (state.watching && !state.pipActive) {
        onSend(buildScreenMessage('keyframe'));
      }
      notify();
    },

    reset() {
      stopConnectTimer();
      const wasPip = state.pipActive;
      state.connected = false;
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
