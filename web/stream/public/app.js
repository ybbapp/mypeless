import { FRAME_BYTES } from './pcm.js';
import {
  createBuiltinKeyboardController,
  mountBuiltinKeyboardDOM,
  readPreferSystemKeyboardPref,
  writePreferSystemKeyboardPref,
} from './builtin-keyboard.js';
import { roomFor, signalProtocol } from './room.js';
import { allowCandidate, lanSDP } from './lan.js';
import {
  CHALLENGE_TIMEOUT_MS,
  accessStateFor,
  buildOfferMessage,
  classifySocketClose,
  loadOrCreateDeviceIdentity,
  parseAccessMessage,
  parseChallengeMessage,
  parseChallengeSeq,
} from './device-auth.js';
import {
  CAPTION_MAX_LINES,
  computeCaptionLineMetrics,
  createCaptionController,
  createCaptionInbox,
  createCaptionPopQueue,
  isLatinWordGrapheme,
  splitGraphemes,
} from './caption.js';
import {
  extractDroppedFiles,
  formatFileDropError,
  hasFileDragPayload,
  normalizeDroppedFile,
  sendFileOverChannel,
  validateFileBatch,
} from './file-drop.js';
import {
  METER_BARS,
  OLED_IDLE_MS,
  OLED_SHIFT_COLS,
  OLED_SHIFT_INTERVAL_MS,
  OLED_SHIFT_ROWS,
  CONTROL_NOTICE,
  activeBarCount,
  buildSwitchHostMessage,
  computePixelShift,
  createBlackoutFullscreenController,
  createKeyRepeater,
  createVoiceGuideController,
  createWakeLockController,
  deriveBlackoutState,
  deriveControlBanner,
  deriveHostCompatNotice,
  deriveThemeToggleMeta,
  deriveViewModel,
  deriveWebUpdateBanner,
  extractDeviceName,
  extractHostScreen,
  extractSelectedRemoteLanIP,
  formatHomeScreenTitle,
  formatHostInfo,
  formatPageTitle,
  formatWebVersion,
  frameLevel,
  fullscreenTipText,
  getActiveClusterHost,
  getVoiceCopy,
  handleControlMessage,
  hasWebUpdate,
  initialControlState,
  isNonAutoReconnectPhase,
  isStandaloneDisplayMode,
  parseClusterStateMessage,
  parseClusterSwitchMessage,
  parseHealthPayload,
  parsePairingInput,
  probeSavedHosts,
  readAutoBlackoutPref,
  readKeepAwakePref,
  readSavedHosts,
  readThemePref,
  removeSavedHost,
  renderConnectedHost,
  resolveConnectedHostIP,
  shouldShowClusterBar,
  smoothLevel,
  sortSavedHostsWithProbe,
  themeColorForState,
  toggleTheme,
  upsertSavedHost,
  writeAutoBlackoutPref,
  writeKeepAwakePref,
  writeThemePref,
} from './ui-state.js';
import {
  DEFAULT_EDGE_WIDTH_PX,
  DEFAULT_HOST_SCREEN,
  createInputFrameCoalescer,
  createTrackpadController,
} from './trackpad.js';
import {
  createHapticsController,
  readHapticsPref,
} from './haptics.js';
import {
  MODIFIER_IDLE_LOCKED_MS,
  MODIFIER_IDLE_ONCE_MS,
  MODIFIER_KEEPALIVE_MS,
  buildActivateAppMessage,
  buildDictationMessage,
  buildKeyMessage,
  buildModifiersKeepaliveMessage,
  buildModifiersMessage,
  buildTextMessages,
  buildMediaMessage,
  buildMouseButtonMessage,
  buildMouseClickMessage,
  createModifierController,
  createRemoteAppSwitchController,
  deriveDictationControls,
  deriveRemoteBanner,
  evaluateDictationClick,
  isPeerHealthy,
  parseAppSwitchStateMessage,
  parseAppsMessage,
  parseModifiersStateMessage,
  parseRemoteErrorMessage,
  parseRemoteStateMessage,
  readCardinalDpadPref,
  readNaturalScrollPref,
  writeCardinalDpadPref,
  writeNaturalScrollPref,
} from './remote.js';
import {
  SCREEN_ZOOM_STEP,
  SCREEN_STATS_INTERVAL_MS,
  applyVideoAspectStage,
  applyVideoCodecPreferences,
  buildScreenStatsMessage,
  computePinchZoom,
  createScreenController,
  createPipLayoutManager,
  createScreenStatsSampler,
  createVideoOfferFallbackGuard,
  detectPipCapabilities,
  exitPipSafe,
  exitVideoFullscreenSafe,
  formatScreenZoomLabel,
  isVideoFullscreenSupported,
  isVideoInPip,
  requestPipSafe,
  requestVideoFullscreenSafe,
} from './screen.js';
import {
  buildTouchBarCommand,
  createTouchBarController,
  renderTouchBarStrip,
} from './touchbar.js';
import {
  buildInputMirrorRequest,
  createInputMirrorController,
} from './input-mirror.js';
import {
  CLIPBOARD_SYNC_MODES,
  buildClipboardPushMessage,
  buildClipboardSetModeMessage,
  createClipboardSyncController,
} from './clipboard-sync.js';

const el = id => document.getElementById(id);
const media = navigator.mediaDevices;
const meterBars = Array.from(el('meter').children);
const miniMeterBars = Array.from(el('topbar-meter').children);
const oledOverlay = el('oled-overlay');
const oledHint = el('oled-hint');
const oledStatus = el('oled-status');
const oledAutoToggle = el('oled-auto');
const oledNowBtn = el('oled-now');
const wakeAutoToggle = el('wake-auto');
const wakeRetryBtn = el('wake-retry');
const wakeDisabledNote = el('wake-disabled-note');
const themeToggleButtons = Array.from(document.querySelectorAll('[data-theme-toggle]'));
const fullscreenTip = el('fullscreen-tip');
const captionSlot = el('caption-slot');
const captionCard = el('caption-card');
const captionBadgeLabel = el('caption-badge-label');
const captionModel = el('caption-model');
const captionSkipPolishBtn = el('caption-skip-polish');
const captionStage = el('caption-stage');
const captionViewport = el('caption-viewport');
const captionMeasure = el('caption-measure');
const captionText = el('caption-text');
const preConnectEl = el('pre-connect');
const statusPillBtn = el('status-pill');
const preDeviceSwitcherEl = el('pre-device-switcher');
const preDeviceSwitcherListEl = el('pre-device-switcher-list');
const preDeviceSwitcherPairBtn = el('pre-device-switcher-pair');
const savedHostsSection = el('saved-hosts');
const savedHostsListEl = el('saved-hosts-list');
const remoteWorkspaceEl = el('remote-workspace');
const remoteTopbarEl = el('remote-topbar');
const topbarDeviceBtn = el('topbar-device-btn');
const topbarHostEl = el('topbar-host');
const deviceSwitcherEl = el('device-switcher');
const deviceSwitcherListEl = el('device-switcher-list');
const deviceSwitcherPairBtn = el('device-switcher-pair');
const controlCount = el('control-count');
const controlBanner = el('control-banner');
const controlStatus = el('control-status');
const controlAction = el('control-action');
const topbarScreenBtn = el('topbar-screen');
const topbarClipboardBtn = el('topbar-clipboard');
const topbarMuteBtn = el('topbar-mute');
const remoteResumeBanner = el('remote-resume-banner');
const remoteResumeLabel = el('remote-resume-label');
const clipboardPanelEl = el('clipboard-panel');
const clipboardPanelCloseBtn = el('clipboard-panel-close');
const clipboardModeButtons = Array.from(document.querySelectorAll('[data-clip-mode]'));
const clipboardPushBtn = el('clipboard-push-btn');
const clipboardManualWrapEl = el('clipboard-manual-wrap');
const clipboardManualInputEl = el('clipboard-manual-input');
const clipboardManualSendBtn = el('clipboard-manual-send');
const clipboardHandoffHintEl = el('clipboard-handoff-hint');
const clipboardHistoryListEl = el('clipboard-history-list');
const clipboardHistoryEmptyEl = el('clipboard-history-empty');
const clipboardBannerEl = el('clipboard-banner');
const clipboardBannerTextEl = el('clipboard-banner-text');
const clipboardBannerCopyBtn = el('clipboard-banner-copy');
const clipboardBannerHistoryBtn = el('clipboard-banner-history');
const clipboardBannerCloseBtn = el('clipboard-banner-close');
const screenSlot = el('screen-slot');
const screenStage = el('screen-stage');
const screenVideo = el('screen-video');
const screenPill = el('screen-pill');
const screenPillText = el('screen-pill-text');
const screenZoomBtn = el('screen-zoom-btn');
const screenZoomResetBtn = el('screen-zoom-reset-btn');
const screenPipBtn = el('screen-pip-btn');
const screenFullscreenBtn = el('screen-fullscreen-btn');
const screenCloseBtn = el('screen-close-btn');
const screenNotice = el('screen-notice');
const screenNoticeText = el('screen-notice-text');
const screenRetryBtn = el('screen-retry-btn');
const trackpadEl = el('trackpad');
const trackpadHintTextEl = el('trackpad-hint-text');
const trackpadDragBadge = el('trackpad-drag-badge');
const trackpadScrollBadge = el('trackpad-scroll-badge');
const trackpadModPill = el('trackpad-mod-pill');
const trackpadModText = el('trackpad-mod-text');
const trackpadAppSwitcher = el('trackpad-app-switcher');
const appSwitchTitleEl = el('appswitch-title');
const appSwitchCounterEl = el('appswitch-counter');
const appSwitchPrevEl = el('appswitch-prev');
const appSwitchCurrentEl = el('appswitch-current');
const appSwitchNextEl = el('appswitch-next');
const appSwitchHintEl = el('appswitch-hint');
const trackpadHud = el('trackpad-hud');
const trackpadBanner = el('trackpad-banner');
const trackpadBannerText = el('trackpad-banner-text');
const hardwareTouchBarDeckEl = el('hardware-touchbar-deck');
const appsBarEl = el('apps-bar');
const appsListEl = el('apps-list');
const appsEmptyEl = el('apps-empty');
const touchBarDockEl = el('touchbar-dock');
const touchBarStripEl = el('touchbar-strip');
const inputMirrorBarEl = el('input-mirror-bar');
const inputMirrorBadgeEl = el('input-mirror-badge');
const inputMirrorHintEl = el('input-mirror-hint');
const microStripEl = el('micro-strip');
const microMainEl = el('micro-main');
const microMediaEl = el('micro-media');
const microSpacesEl = el('micro-spaces');
const microNavEl = el('micro-nav');
const microDeleteEl = el('micro-delete');
const microSystemEl = el('micro-system');
const microCmdEl = el('micro-cmd');
const microEnterEl = el('micro-enter');
const navToggleBtn = el('nav-toggle');
const backspaceBtn = el('key-backspace');
const escapeBtn = el('key-escape');
const voiceCmdBtn = el('key-cmd');
const enterBtn = el('key-enter');
const composerCard = el('composer-card');
const voiceGuidePill = el('voice-guide-pill');
const voiceGuideText = el('voice-guide-text');
const voiceDeck = el('voice-deck');
const keyboardDeck = el('keyboard-deck');
const voiceAuxBtn = el('voice-aux-btn');
const voiceAttachBtn = el('voice-attach-btn');
const voiceMainBtn = el('voice-main-btn');
const voiceMainLabel = el('voice-main-label');
const voiceMainSub = el('voice-main-sub');
const voiceKbdBtn = el('voice-kbd-btn');
const kbdToolbar = el('kbd-toolbar');
const dictationBtn = el('dictation-btn');
const dictationLabel = el('dictation-label');
const dictationCancelBtn = el('dictation-cancel-btn');

const kbdToggleBtn = el('kbd-toggle');
const kbdPasteBtn = el('kbd-paste-btn');
const kbdSendBtn = el('kbd-send-btn');
const kbdInputWrap = el('kbd-input-wrap');
const kbdInput = el('kbd-input');
const kbdAttachBtn = el('kbd-attach-btn');
const filePickerInput = el('file-picker');
const dropOverlay = el('drop-overlay');
const dropTitle = el('drop-title');
const dropSubtitle = el('drop-subtitle');
const dropToast = el('drop-toast');
const dropToastText = el('drop-toast-text');
const kbdModButtons = Array.from(document.querySelectorAll('.kbd-mod-btn'));
const settingsDrawer = el('settings-drawer');
const settingsBackdrop = el('settings-backdrop');
const settingsOpenBtn = el('settings-open');
const preSettingsOpenBtn = el('pre-settings-open');
const settingsCloseBtn = el('settings-close');
const drawerReloadBtn = el('drawer-reload');
const drawerDisconnectBtn = el('drawer-disconnect');
const webUpdateBanner = el('web-update-banner');
const webUpdateReloadBtn = el('web-update-reload');
const webUpdateDismissBtn = el('web-update-dismiss');
const hostCompatBanner = el('host-compat-banner');
const hostCompatText = el('host-compat-text');
const hostCompatDismissBtn = el('host-compat-dismiss');
const headerVersionEl = el('header-version');
const remoteVersionFooterEl = el('remote-version-footer');
const drawerVersionEl = el('drawer-version');
const loadedWebVersion = document.querySelector('meta[name="mypeless-web-version"]')?.getAttribute('content')?.trim() ?? '';
const WEB_UPDATE_POLL_MS = 5 * 60 * 1000;
let lastUpdateCheckAt = 0;
let webUpdateDismissedVersion = '';
let remoteHealth = { version: '', minAppVersion: '', minHostProtocol: 0 };
let dismissedHostCompatKey = '';

function renderWebUpdateBanner() {
  const vm = deriveWebUpdateBanner({
    currentVersion: loadedWebVersion,
    remoteVersion: remoteHealth.version,
    dismissedVersion: webUpdateDismissedVersion,
  });
  if (drawerReloadBtn) {
    drawerReloadBtn.hidden = !vm.showDrawerReload;
  }
  if (webUpdateBanner) {
    webUpdateBanner.hidden = !vm.showBanner;
  }
}

function renderVersionBadges() {
  const headerLabel = formatWebVersion(loadedWebVersion, { includeDate: false });
  if (headerVersionEl && headerLabel) {
    headerVersionEl.textContent = headerLabel;
  }
  const webLabel = formatWebVersion(loadedWebVersion, { includeDate: true });
  const hostAppVer = phase === 'connected' ? String(session?.peer?.hostInfo?.appVersion ?? '').trim() : '';
  const parts = [];
  if (webLabel) parts.push(`Web ${webLabel}`);
  if (hostAppVer) parts.push(`App v${hostAppVer.replace(/^v/i, '')}`);
  const summary = parts.join(' · ');
  if (remoteVersionFooterEl && summary) {
    remoteVersionFooterEl.textContent = summary;
  }
  if (drawerVersionEl && summary) {
    drawerVersionEl.textContent = summary;
  }
}

function renderHostCompatBanner() {
  renderVersionBadges();
  if (!hostCompatBanner || !hostCompatText) return;
  const notice = deriveHostCompatNotice({
    connected: phase === 'connected',
    hostInfo: session?.peer?.hostInfo ?? null,
    health: remoteHealth,
  });
  if (!notice.visible || (dismissedHostCompatKey && notice.key === dismissedHostCompatKey)) {
    hostCompatBanner.hidden = true;
    hostCompatBanner.dataset.tone = 'none';
    hostCompatText.textContent = '';
    return;
  }
  hostCompatBanner.dataset.tone = notice.tone;
  hostCompatBanner.dataset.key = notice.key;
  hostCompatText.textContent = notice.text;
  hostCompatBanner.hidden = false;
}

async function checkWebUpdate({ force = false } = {}) {
  if (!loadedWebVersion || typeof fetch !== 'function') return;
  const now = Date.now();
  if (!force && lastUpdateCheckAt && now - lastUpdateCheckAt < 30_000) return;
  lastUpdateCheckAt = now;
  try {
    const res = await fetch('/api/health', { cache: 'no-store' });
    if (!res.ok) return;
    const data = await res.json();
    const health = parseHealthPayload(data);
    remoteHealth = health;
    if (hasWebUpdate(loadedWebVersion, health.version)) {
      renderWebUpdateBanner();
    }
    renderHostCompatBanner();
  } catch {
    // Offline or transient network error; stay quiet.
  }
}
const naturalScrollToggle = el('natural-scroll');
const cardinalDpadToggle = el('cardinal-dpad');
const preferSystemKeyboardToggle = el('prefer-system-keyboard');
const kbdSourceToggleBtn = el('kbd-source-toggle');
const kbdDirectStatusEl = el('kbd-direct-status');
const builtinKeyboardPanelEl = el('builtin-keyboard-panel');
const hapticsToggle = el('haptics-enabled');
const reducedMotionQuery = typeof window.matchMedia === 'function'
  ? window.matchMedia('(prefers-reduced-motion: reduce)')
  : null;
const blackoutFullscreen = createBlackoutFullscreenController({
  doc: document,
  target: document.documentElement,
});
const themeColorMetas = Array.from(document.querySelectorAll('meta[name="theme-color"]'));
const appleTitleMeta = document.querySelector('meta[name="apple-mobile-web-app-title"]');

function safeLocalStorage() {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

let id = null;
let session = null;
let deviceIdentityPromise = null;
let currentTheme = readThemePref(safeLocalStorage());
let phase = 'idle';
let statusDetail = '正在准备连接…';
let hasConnectedOnce = false;
let manualDisconnect = false;
let meterLevel = 0;
let lastLitBars = -1;
let lastFrameAt = 0;
let meterDecayTimer = null;
let autoBlackoutEnabled = readAutoBlackoutPref(safeLocalStorage());
let naturalScrollEnabled = readNaturalScrollPref(safeLocalStorage());
let cardinalDpadEnabled = readCardinalDpadPref(safeLocalStorage());
let preferSystemKeyboard = readPreferSystemKeyboardPref(safeLocalStorage());
let keyboardSource = preferSystemKeyboard ? 'system' : 'builtin';
const savedHostProbeMap = new Map();
let savedHostProbeAbort = null;
let deviceSwitcherOpen = false;
let clipboardPanelOpen = false;
let clipboardBannerTimer = null;
let prevMirrorMode = 'fallback';
let savedFallbackDraft = null;
let pendingMirrorSelection = null;
let applyingMirrorRemote = false;
let touchBarController = null;
let inputMirrorController = null;
let clipboardSyncController = null;
let oledActive = false;
let oledIdleTimer = null;
let oledShiftTimer = null;
let oledShiftSeed = 0;
let oledShiftStep = 0;
let suppressClicksUntil = 0;
let prefersReducedMotion = Boolean(reducedMotionQuery?.matches);
let remoteState = { enabled: true, accessibility: true, appSwitcher: false, threeFingerDrag: true, doubleTapDrag: true };
let remoteErrorCode = null;
let controlState = initialControlState();
let controlTimer = null;
let remoteApps = [];
let clusterState = { enabled: false, activeHostId: '', hosts: [] };
let trackpadHudTimer = null;
let trackpadDirFlashTimer = null;
let trackpadVisualCueTimer = null;
let trackpadHostEnterTimer = null;
let appSwitchActive = false;
let appSwitchMode = 'none'; // 'none' | 'system' | 'local'
let appSwitchCancelArmed = false;
let appSwitchSnapshot = [];
let appSwitchIndex = 0;
const captionController = createCaptionController();
const captionPopQueue = createCaptionPopQueue({ reducedMotion: prefersReducedMotion });
let captionPopTimer = null;
let captionHoldTimer = null;
let captionActiveStreamKey = '';
let captionLastScrollTop = 0;
let captionWasPausingBlackout = false;
let captionSettledNode = null;
let captionSettledGraphemes = [];
let captionTailEntries = [];
let lastCaptionVm = { phase: 'idle', canSkipPolish: false };
let screenStatsTimer = null;
let screenStatsRunId = 0;
const screenStatsSampler = createScreenStatsSampler();
let screenWasPausingBlackout = false;
let screenLastVideoSize = { width: 0, height: 0 };
let screenPinchStartDistance = 0;
let screenPinchStartZoom = 1;
const screenPointers = new Map();
let screenPipLayout = null;

const wakeLockController = createWakeLockController({
  enabled: readKeepAwakePref(safeLocalStorage()),
  getSession: () => session,
  isVisible: () => document.visibilityState === 'visible',
  hasWakeLockApi: () => Boolean(navigator.wakeLock?.request),
  requestWakeLock: () => navigator.wakeLock.request('screen'),
  onStateChange: () => {
    render();
  },
});

oledAutoToggle.checked = autoBlackoutEnabled;
wakeAutoToggle.checked = wakeLockController.enabled;
naturalScrollToggle.checked = naturalScrollEnabled;
if (cardinalDpadToggle) cardinalDpadToggle.checked = cardinalDpadEnabled;
if (preferSystemKeyboardToggle) preferSystemKeyboardToggle.checked = preferSystemKeyboard;

const systemLightMedia = typeof window.matchMedia === 'function'
  ? window.matchMedia('(prefers-color-scheme: light)')
  : null;

function systemPrefersLight() {
  return Boolean(systemLightMedia?.matches);
}

function applyThemeColor(blackout = oledActive) {
  const color = themeColorForState({
    theme: currentTheme,
    blackout,
    systemPrefersLight: systemPrefersLight(),
  });
  for (const meta of themeColorMetas) {
    meta.setAttribute('content', color);
  }
}

function applyTheme(nextTheme, { persist = false } = {}) {
  const sysLight = systemPrefersLight();
  const meta = deriveThemeToggleMeta(nextTheme, sysLight);
  currentTheme = meta.mode;
  document.documentElement.dataset.theme = meta.theme;
  document.documentElement.dataset.themeMode = meta.mode;
  for (const btn of themeToggleButtons) {
    btn.setAttribute('aria-label', meta.ariaLabel);
    btn.setAttribute('title', meta.title);
    const label = btn.querySelector('.theme-toggle-label');
    if (label) label.textContent = meta.shortLabel;
  }
  if (persist) {
    writeThemePref(safeLocalStorage(), currentTheme);
  }
  applyThemeColor(oledActive);
}

applyTheme(currentTheme);

if (systemLightMedia) {
  const onSystemThemeChange = () => {
    if (currentTheme === 'auto') applyTheme('auto');
  };
  if (typeof systemLightMedia.addEventListener === 'function') {
    systemLightMedia.addEventListener('change', onSystemThemeChange);
  } else if (typeof systemLightMedia.addListener === 'function') {
    systemLightMedia.addListener(onSystemThemeChange);
  }
}

function noteRemoteActivity() {
  if (!oledActive) armIdleTimer({ reset: true });
}

function sendControlRaw(message) {
  if (!message) return false;
  const control = session?.peer?.control;
  if (!control || control.readyState !== 'open') return false;
  control.send(JSON.stringify(message));
  return true;
}

function renderControlState() {
  clearTimeout(controlTimer);
  controlCount.hidden = controlState.connectedCount <= 1;
  remoteTopbarEl.classList.toggle('multi-device', !controlCount.hidden);
  controlCount.textContent = `${controlState.connectedCount} 台在线`;
  const banner = deriveControlBanner(controlState, performance.now());
  controlBanner.hidden = !banner;
  if (!banner) return;
  controlStatus.textContent = banner.text;
  controlAction.textContent = banner.label;
  if (banner.nextTick) controlTimer = setTimeout(renderControlState, Math.ceil(banner.nextTick));
}

function requireControl() {
  if (controlState.isController) return true;
  showDropToast(CONTROL_NOTICE, 'info', 1800);
  return false;
}

function applyControlState(current, { state, notice }) {
  const changed = state.isController !== controlState.isController;
  controlState = state;
  renderControlState();
  syncDictationAndCaptionSkip();
  if (typeof renderTouchBar === 'function') renderTouchBar();
  if (changed) {
    syncMicrophone(current);
    if (!state.isController) {
      backspaceRepeater.stop();
      clearMicroLongPress();
      dropQueue = [];
      inputCoalescer.clear();
      remoteAppSwitch.cancel({ send: false });
      trackpad.forceReleaseDrag();
      stopModifierTimers();
      modifierController.clearAll();
      renderModifiers();
      setKeyboardOpen(false);
      resetCaptionState();
      if (typeof inputMirrorController !== 'undefined' && inputMirrorController) {
        inputMirrorController.handleDisconnect();
      }
      if (typeof setClipboardPanelOpen === 'function') setClipboardPanelOpen(false);
      haptics.tapLight();
    } else {
      if (typeof inputMirrorController !== 'undefined' && inputMirrorController) {
        sendControlRaw(buildInputMirrorRequest());
      }
      haptics.hostSwitch();
    }
  }
  if (notice) showDropToast(notice, state.isController ? 'success' : 'info', 1800);
}

controlAction.addEventListener('click', () => {
  const banner = deriveControlBanner(controlState, performance.now());
  if (!banner) return;
  noteRemoteActivity();
  if (banner.command.type === 'yield-control') {
    trackpad.forceReleaseDrag();
    if (lastCaptionVm?.phase === 'listening') sendControl(buildDictationMessage('cancel'));
  }
  if (sendControlRaw(banner.command)) haptics.impactMedium();
});

function sendControl(message) {
  if (!message) return false;
  if (message.type !== 'screen' && !requireControl()) return false;
  noteRemoteActivity();
  const sent = sendControlRaw(message);
  if (sent && (
    message.type === 'key'
    || message.type === 'text'
    || message.type === 'mouse-click'
    || message.type === 'mouse-down'
    || message.type === 'mouse-up'
  )) {
    if (typeof noteModifierInputActivity === 'function') noteModifierInputActivity();
  }
  return sent;
}

function showTrackpadHud(label) {
  if (!label) return;
  trackpadHud.textContent = label;
  trackpadHud.dataset.visible = 'true';
  clearTimeout(trackpadHudTimer);
  trackpadHudTimer = setTimeout(() => {
    trackpadHudTimer = null;
    trackpadHud.dataset.visible = 'false';
  }, 900);
}

const ARROW_HUD_LABELS = {
  up: '↑',
  down: '↓',
  left: '←',
  right: '→',
};

function flashTrackpadDirection(dir) {
  if (!dir) return;
  trackpadEl.dataset.flashDir = dir;
  clearTimeout(trackpadDirFlashTimer);
  trackpadDirFlashTimer = setTimeout(() => {
    trackpadDirFlashTimer = null;
    trackpadEl.dataset.flashDir = '';
  }, 180);
}

function triggerTrackpadVisualCue(info) {
  if (!info?.cue || oledActive) return;
  trackpadEl.dataset.hapticCue = info.cue;
  trackpadEl.dataset.hapticPulse = trackpadEl.dataset.hapticPulse === 'a' ? 'b' : 'a';
  clearTimeout(trackpadVisualCueTimer);
  trackpadVisualCueTimer = setTimeout(() => {
    trackpadVisualCueTimer = null;
    trackpadEl.dataset.hapticCue = '';
  }, info.durationMs || 200);
}

const HOST_ENTER_ARROWS = {
  left: '← ',
  right: '→ ',
  top: '↑ ',
  bottom: '↓ ',
  '': '',
};

function flashTrackpadHostEnter(edge = '') {
  const dir = edge === 'left' || edge === 'right' || edge === 'top' || edge === 'bottom'
    ? edge
    : 'center';
  trackpadEl.dataset.hostEnter = '';
  void trackpadEl.offsetWidth;
  trackpadEl.dataset.hostEnter = dir;
  clearTimeout(trackpadHostEnterTimer);
  trackpadHostEnterTimer = setTimeout(() => {
    trackpadHostEnterTimer = null;
    trackpadEl.dataset.hostEnter = '';
  }, 520);
}

const haptics = createHapticsController({
  enabled: readHapticsPref(safeLocalStorage()),
  storage: safeLocalStorage(),
  onVisualCue: triggerTrackpadVisualCue,
});
if (hapticsToggle) {
  hapticsToggle.checked = haptics.isEnabled();
}

function renderClusterBar() {
  if (deviceSwitcherOpen) {
    renderDeviceSwitcher();
  }
}

function applyClusterHostScreen(host) {
  if (host && host.width > 0 && host.height > 0) {
    trackpad.setHostScreen({ width: host.width, height: host.height });
  }
}

function syncAppBarSwitchHighlight() {
  const target = (appSwitchActive && (appSwitchMode === 'local' || appSwitchMode === 'system'))
    ? appSwitchSnapshot[appSwitchIndex] ?? null
    : null;
  for (const chip of appsListEl.children) {
    const matched = Boolean(target && Number(chip.dataset.pid) === target.pid && chip.dataset.bundleId === target.bundleId);
    chip.dataset.switching = String(matched);
    if (matched) {
      chip.scrollIntoView?.({ block: 'nearest', inline: 'center', behavior: 'smooth' });
    }
  }
}

function systemSwitchInitialIndex(apps) {
  if (!Array.isArray(apps) || apps.length <= 1) return 0;
  const activeIdx = apps.findIndex(item => item && item.active);
  const base = activeIdx >= 0 ? activeIdx : 0;
  return (base + 1) % apps.length;
}

function renderAppSwitchOverlay() {
  const visible = appSwitchActive && (appSwitchMode === 'system' || appSwitchMode === 'local');
  trackpadAppSwitcher.dataset.visible = String(visible);
  trackpadAppSwitcher.setAttribute('aria-hidden', String(!visible));
  trackpadAppSwitcher.dataset.mode = appSwitchMode === 'system' ? 'system' : 'local';
  trackpadAppSwitcher.dataset.cancelArmed = String(Boolean(visible && appSwitchCancelArmed));
  if (!visible) {
    trackpadAppSwitcher.dataset.dir = '0';
    syncAppBarSwitchHighlight();
    return;
  }
  if (appSwitchMode === 'system') {
    const snap = remoteAppSwitch.getSnapshot();
    trackpadAppSwitcher.dataset.dir = String(snap.lastDir || 0);
    if (appSwitchTitleEl) appSwitchTitleEl.textContent = '⌘ Tab';
    const total = appSwitchSnapshot.length;
    if (total > 0) {
      const idx = ((appSwitchIndex % total) + total) % total;
      appSwitchIndex = idx;
      appSwitchCounterEl.textContent = `${idx + 1} / ${total}`;
      appSwitchPrevEl.textContent = total > 1 ? `‹ ${appSwitchSnapshot[(idx - 1 + total) % total].name}` : '';
      appSwitchNextEl.textContent = total > 1 ? `${appSwitchSnapshot[(idx + 1) % total].name} ›` : '';
      if (appSwitchCancelArmed) {
        appSwitchCurrentEl.textContent = '松手取消';
        appSwitchHintEl.textContent = '松手取消切换';
      } else {
        appSwitchCurrentEl.textContent = appSwitchSnapshot[idx].name;
        appSwitchHintEl.textContent = '松手切换 · ↑ 上滑取消';
      }
      syncAppBarSwitchHighlight();
      return;
    }
    if (snap.totalSteps > 0) {
      appSwitchCounterEl.textContent = `+${snap.totalSteps}`;
    } else if (snap.totalSteps < 0) {
      appSwitchCounterEl.textContent = String(snap.totalSteps);
    } else {
      appSwitchCounterEl.textContent = snap.serverState === 'started' ? '已打开' : '启动中…';
    }
    appSwitchPrevEl.textContent = '‹ 左滑';
    appSwitchNextEl.textContent = '右滑 ›';
    if (appSwitchCancelArmed) {
      appSwitchCurrentEl.textContent = '松手取消';
      appSwitchHintEl.textContent = '松手取消切换';
    } else {
      if (snap.lastDir > 0) {
        appSwitchCurrentEl.textContent = '→ 下一应用';
      } else if (snap.lastDir < 0) {
        appSwitchCurrentEl.textContent = '← 上一应用';
      } else {
        appSwitchCurrentEl.textContent = '⌘ Tab';
      }
      appSwitchHintEl.textContent = '松手切换 · ↑ 上滑取消';
    }
    syncAppBarSwitchHighlight();
    return;
  }
  trackpadAppSwitcher.dataset.dir = '0';
  if (appSwitchTitleEl) appSwitchTitleEl.textContent = '切换应用';
  const total = appSwitchSnapshot.length;
  if (total === 0) {
    appSwitchCounterEl.textContent = '0 / 0';
    appSwitchPrevEl.textContent = '';
    appSwitchCurrentEl.textContent = '暂无运行中的应用';
    appSwitchNextEl.textContent = '';
    appSwitchHintEl.textContent = '等待电脑同步应用…';
    syncAppBarSwitchHighlight();
    return;
  }
  const idx = Math.max(0, Math.min(total - 1, appSwitchIndex));
  appSwitchIndex = idx;
  appSwitchCounterEl.textContent = `${idx + 1} / ${total}`;
  appSwitchPrevEl.textContent = idx > 0 ? appSwitchSnapshot[idx - 1].name : '';
  appSwitchCurrentEl.textContent = appSwitchCancelArmed ? '松手取消' : appSwitchSnapshot[idx].name;
  appSwitchNextEl.textContent = idx + 1 < total ? appSwitchSnapshot[idx + 1].name : '';
  appSwitchHintEl.textContent = appSwitchCancelArmed
    ? '松手取消切换'
    : (idx === 0 ? '向右滑动选应用 · ↑ 上滑取消' : '松手切换 · ↑ 上滑取消');
  syncAppBarSwitchHighlight();
}

const remoteAppSwitch = createRemoteAppSwitchController({
  sendControl,
  isSystemEnabled: () => Boolean(remoteState.enabled && remoteState.accessibility && remoteState.appSwitcher),
  onStateChange: () => {
    if (appSwitchMode === 'system') {
      if (!remoteAppSwitch.isActive()) {
        appSwitchActive = false;
        appSwitchMode = 'none';
        appSwitchCancelArmed = false;
        appSwitchSnapshot = [];
        appSwitchIndex = 0;
      }
      renderAppSwitchOverlay();
    }
  },
  onServerError: err => {
    appSwitchActive = false;
    appSwitchMode = 'none';
    appSwitchCancelArmed = false;
    appSwitchSnapshot = [];
    appSwitchIndex = 0;
    renderAppSwitchOverlay();
    showTrackpadHud(
      err?.reason === 'permission_required'
        ? '请在电脑授予辅助功能权限'
        : (err?.reason === 'busy' ? '应用切换正忙，请稍后再试' : '系统切应用暂不可用'),
    );
    haptics.edgeBump();
  },
});

const inputCoalescer = createInputFrameCoalescer({
  getChannel: () => controlState.isController ? session?.peer?.input ?? null : null,
});

const trackpad = createTrackpadController({
  naturalScroll: naturalScrollEnabled,
  cardinalDpadEnabled,
  onMove: (dx, dy) => {
    if (!remoteState.enabled) return;
    inputCoalescer.queueMove(dx, dy);
    if (typeof noteModifierInputActivity === 'function') noteModifierInputActivity();
  },
  onScroll: (dx, dy) => {
    if (!remoteState.enabled) return;
    inputCoalescer.queueScroll(dx, dy);
    if (typeof noteModifierInputActivity === 'function') noteModifierInputActivity();
  },
  onClick: (button, count) => {
    if (!remoteState.enabled) return;
    if (!sendControl(buildMouseClickMessage(button, count))) return;
    if (typeof consumeOnceModifiersAndSync === 'function') {
      if (!consumeOnceModifiersAndSync() && typeof noteModifierInputActivity === 'function') {
        noteModifierInputActivity();
      }
    }
    if (button === 'left' && count === 1) {
      haptics.tapLight();
    } else {
      haptics.impactMedium();
    }
  },
  onArrowKey: dir => {
    if (!remoteState.enabled) return;
    if (!sendControl(buildKeyMessage(dir, []))) return;
    flashTrackpadDirection(dir);
    showTrackpadHud(ARROW_HUD_LABELS[dir] ?? dir);
    haptics.selectionTick();
  },
  onAppSwitchStart: () => {
    if (!remoteState.enabled) return;
    voiceGuide?.dismiss?.();
    appSwitchCancelArmed = false;
    if (remoteState.appSwitcher && remoteState.accessibility) {
      const res = remoteAppSwitch.begin();
      if (res.started) {
        appSwitchActive = true;
        appSwitchMode = 'system';
        appSwitchSnapshot = remoteApps.slice();
        appSwitchIndex = systemSwitchInitialIndex(appSwitchSnapshot);
        renderAppSwitchOverlay();
        haptics.appSwitchStart();
      } else {
        appSwitchActive = false;
        appSwitchMode = 'none';
        appSwitchSnapshot = [];
        appSwitchIndex = 0;
        renderAppSwitchOverlay();
        haptics.edgeBump();
      }
      return;
    }
    appSwitchActive = true;
    appSwitchMode = 'local';
    appSwitchSnapshot = remoteApps.slice();
    appSwitchIndex = 0;
    renderAppSwitchOverlay();
    haptics.appSwitchStart();
  },
  onAppSwitchStep: delta => {
    if (!appSwitchActive || delta === 0) return;
    if (appSwitchMode === 'system') {
      if (remoteAppSwitch.step(delta)) {
        if (appSwitchSnapshot.length > 0) {
          const total = appSwitchSnapshot.length;
          appSwitchIndex = ((appSwitchIndex + delta) % total + total) % total;
          renderAppSwitchOverlay();
        }
        haptics.appSwitchStep();
      }
      return;
    }
    if (appSwitchSnapshot.length === 0) return;
    const nextIdx = Math.max(0, Math.min(appSwitchSnapshot.length - 1, appSwitchIndex + delta));
    if (nextIdx !== appSwitchIndex) {
      appSwitchIndex = nextIdx;
      renderAppSwitchOverlay();
      haptics.appSwitchStep();
    } else if (delta !== 0) {
      haptics.edgeBump();
    }
  },
  onAppSwitchCancelArmedChange: armed => {
    if (!appSwitchActive) return;
    appSwitchCancelArmed = Boolean(armed);
    if (appSwitchMode === 'system') {
      remoteAppSwitch.setCancelArmed(appSwitchCancelArmed);
    }
    renderAppSwitchOverlay();
    if (appSwitchCancelArmed) {
      haptics.selectionTick();
    }
  },
  onAppSwitchEnd: ({ cancelled }) => {
    const wasActive = appSwitchActive;
    const prevMode = appSwitchMode;
    const target = wasActive && prevMode === 'local' ? appSwitchSnapshot[appSwitchIndex] ?? null : null;
    const pickedIndex = appSwitchIndex;
    appSwitchActive = false;
    appSwitchMode = 'none';
    appSwitchCancelArmed = false;
    appSwitchSnapshot = [];
    appSwitchIndex = 0;
    renderAppSwitchOverlay();
    if (!wasActive) {
      if (remoteAppSwitch.isActive()) remoteAppSwitch.cancel({ send: true });
      return;
    }
    if (prevMode === 'system') {
      if (cancelled || !remoteState.enabled) {
        remoteAppSwitch.cancel({ send: true });
        haptics.tapLight();
      } else if (remoteAppSwitch.commit()) {
        haptics.impactMedium();
      }
      return;
    }
    if (cancelled || !remoteState.enabled || !target) return;
    if (pickedIndex === 0 && target.active) return;
    sendControl(buildActivateAppMessage(target.pid, target.bundleId));
    showTrackpadHud(`切换至 ${target.name}`);
    haptics.impactMedium();
  },
  onMouseDown: button => {
    if (!remoteState.enabled) return;
    if (sendControl(buildMouseButtonMessage('mouse-down', button))) {
      if (typeof noteModifierInputActivity === 'function') noteModifierInputActivity();
      haptics.dragStart();
    }
  },
  onMouseUp: button => {
    if (controlState.isController && sendControl(buildMouseButtonMessage('mouse-up', button))) {
      if (typeof consumeOnceModifiersAndSync === 'function') {
        if (!consumeOnceModifiersAndSync() && typeof noteModifierInputActivity === 'function') {
          noteModifierInputActivity();
        }
      }
      haptics.tapLight();
    }
  },
  onStateChange: state => {
    trackpadEl.dataset.touching = String(Boolean(state.touching));
    trackpadEl.dataset.dragging = String(Boolean(state.dragging));
    trackpadEl.dataset.threeFingerDragging = String(Boolean(state.threeFingerDragging));
    trackpadEl.dataset.scrolling = String(Boolean(state.scrolling));
    trackpadEl.dataset.edgeScroll = String(Boolean(state.edgeScroll));
    trackpadEl.dataset.appSwitching = String(Boolean(state.appSwitching));
    trackpadEl.dataset.appSwitchCancel = String(Boolean(state.appSwitchCancelArmed));
    trackpadEl.dataset.coasting = String(Boolean(state.coasting));
    trackpadEl.dataset.coastingKind = state.coastingKind ?? '';
    trackpadEl.dataset.dpadEnabled = String(Boolean(state.cardinalDpadEnabled));
    trackpadEl.dataset.dpadCooldown = String(Boolean(state.dpadCooldown));
    trackpadEl.dataset.activeDir = state.activeDir ?? '';
    trackpadDragBadge.textContent = state.threeFingerDragging ? '三指拖拽中 · 松开结束' : '拖拽中 · 松开结束';
    trackpadDragBadge.hidden = !state.dragging;
    trackpadScrollBadge.textContent = state.edgeScroll ? '右缘滚动' : '双指滚动';
    trackpadScrollBadge.hidden = !state.scrolling;
  },
  onActivity: noteRemoteActivity,
});

const modifierController = createModifierController();
const MOD_SYMBOLS = { cmd: '⌘', opt: '⌥', ctrl: '⌃', shift: '⇧' };
const MODIFIER_KEEPALIVE_INTERVAL_MS = typeof MODIFIER_KEEPALIVE_MS === 'number' ? MODIFIER_KEEPALIVE_MS : 1500;
const MODIFIER_IDLE_FALLBACK_ONCE_MS = typeof MODIFIER_IDLE_ONCE_MS === 'number' ? MODIFIER_IDLE_ONCE_MS : 8500;
const MODIFIER_IDLE_FALLBACK_LOCKED_MS = typeof MODIFIER_IDLE_LOCKED_MS === 'number' ? MODIFIER_IDLE_LOCKED_MS : 25500;

let modifierKeepaliveTimer = null;
let modifierIdleTimer = null;
let modifierIdleMode = '';

function isPageVisibleForModifiers() {
  if (typeof document === 'undefined' || !document) return true;
  if (typeof document.hidden === 'boolean') return !document.hidden;
  if (typeof document.visibilityState === 'string') return document.visibilityState === 'visible';
  return true;
}

function canHoldModifierLease() {
  return phase === 'connected'
    && Boolean(controlState?.isController)
    && isPageVisibleForModifiers()
    && modifierController.hasAnyModifier();
}

function sendModifierLeaseControl(message) {
  if (!message) return false;
  if (typeof sendControlRaw === 'function') {
    if (phase !== 'connected' || !controlState?.isController) return false;
    return sendControlRaw(message);
  }
  return sendControl(message);
}

function stopModifierTimers() {
  if (modifierKeepaliveTimer !== null) {
    clearInterval(modifierKeepaliveTimer);
    modifierKeepaliveTimer = null;
  }
  if (modifierIdleTimer !== null) {
    clearTimeout(modifierIdleTimer);
    modifierIdleTimer = null;
  }
  modifierIdleMode = '';
}

function armModifierIdleTimer() {
  if (modifierIdleTimer !== null) {
    clearTimeout(modifierIdleTimer);
    modifierIdleTimer = null;
  }
  if (!canHoldModifierLease()) {
    modifierIdleMode = '';
    return;
  }
  const mode = modifierController.getMode();
  modifierIdleMode = mode;
  const timeoutMs = mode === 'locked'
    ? MODIFIER_IDLE_FALLBACK_LOCKED_MS
    : MODIFIER_IDLE_FALLBACK_ONCE_MS;
  if (typeof setTimeout === 'function') {
    modifierIdleTimer = setTimeout(() => {
      modifierIdleTimer = null;
      modifierIdleMode = '';
      if (!modifierController.hasAnyModifier()) {
        stopModifierTimers();
        return;
      }
      stopModifierTimers();
      modifierController.clearAll();
      renderModifiers();
      sendModifierLeaseControl(buildModifiersMessage([]));
    }, timeoutMs);
  }
}

function syncModifierLeaseTimers({ resetIdle = false } = {}) {
  if (!canHoldModifierLease()) {
    stopModifierTimers();
    return;
  }
  if (modifierKeepaliveTimer === null && typeof setInterval === 'function' && typeof buildModifiersKeepaliveMessage === 'function') {
    modifierKeepaliveTimer = setInterval(() => {
      if (!canHoldModifierLease()) {
        stopModifierTimers();
        return;
      }
      sendModifierLeaseControl(buildModifiersKeepaliveMessage());
    }, MODIFIER_KEEPALIVE_INTERVAL_MS);
  }
  const mode = modifierController.getMode();
  if (resetIdle || modifierIdleTimer === null || modifierIdleMode !== mode) {
    armModifierIdleTimer();
  }
}

function noteModifierInputActivity() {
  if (!modifierController.hasAnyModifier()) return;
  if (!canHoldModifierLease()) {
    stopModifierTimers();
    return;
  }
  armModifierIdleTimer();
}

function releaseModifiersImmediately({ send = true } = {}) {
  stopModifierTimers();
  const hadMods = modifierController.hasAnyModifier();
  modifierController.clearAll();
  if (hadMods) {
    renderModifiers();
    if (send && phase === 'connected' && controlState?.isController) {
      sendModifierLeaseControl(buildModifiersMessage([]));
    }
  }
  return hadMods;
}

function syncModifiersToHost() {
  const mods = modifierController.getActiveModifiers();
  const mode = modifierController.getMode();
  return sendControl(buildModifiersMessage(mods, mods.length > 0 ? { mode, lease: true } : {}));
}

function consumeOnceModifiersAndSync() {
  if (!modifierController.consumeOnce()) return false;
  renderModifiers();
  syncModifiersToHost();
  syncModifierLeaseTimers({ resetIdle: true });
  return true;
}
let composerMode = 'voice';
let composing = false;
let keyboardOpen = false;
let voiceHoldActive = false;
let voiceCancelArmed = false;
let voiceSlideProgress = 0;
let vvBaselineHeight = 0;
let vvLastWidth = 0;
let imeSeenShrunk = false;
let pendingAttachPointer = false;
let pendingAttachTimer = null;

function isKeyboardOpen() {
  return keyboardOpen;
}

function getComposerMode() {
  return composerMode;
}

function syncComposer() {
  const mirrorState = (typeof inputMirrorController !== 'undefined' && inputMirrorController)
    ? inputMirrorController.getState()
    : null;
  const usingBuiltin = activeWebKeyboardSource() === 'builtin';
  const mirrorMode = mirrorState?.mode ?? 'fallback';
  const hasText = Boolean(kbdInput.value);
  const hasDraftBadge = mirrorMode === 'fallback'
    ? hasText
    : Boolean(typeof savedFallbackDraft === 'string' && savedFallbackDraft);
  kbdInputWrap.dataset.replicatedValue = kbdInput.value;
  if (composerCard) {
    composerCard.dataset.hasDraft = String(hasDraftBadge);
    composerCard.dataset.mirrorMode = mirrorMode;
    composerCard.dataset.kbdSource = activeWebKeyboardSource();
  }
  if (typeof remoteWorkspaceEl !== 'undefined' && remoteWorkspaceEl) {
    remoteWorkspaceEl.dataset.kbdSource = activeWebKeyboardSource();
  }
  if (typeof kbdSourceToggleBtn !== 'undefined' && kbdSourceToggleBtn) {
    kbdSourceToggleBtn.dataset.source = activeWebKeyboardSource();
    const switchLabel = usingBuiltin ? '切换到系统键盘' : '切换到内置键盘';
    kbdSourceToggleBtn.setAttribute('aria-label', switchLabel);
    kbdSourceToggleBtn.title = switchLabel;
  }
  const showDirectStatus = usingBuiltin && mirrorMode !== 'mirror';
  if (typeof kbdDirectStatusEl !== 'undefined' && kbdDirectStatusEl) {
    kbdDirectStatusEl.hidden = !showDirectStatus;
  }
  if (typeof kbdInputWrap !== 'undefined' && kbdInputWrap) {
    kbdInputWrap.hidden = showDirectStatus;
  }
  if (voiceKbdBtn) {
    voiceKbdBtn.dataset.hasDraft = String(hasDraftBadge);
    voiceKbdBtn.dataset.mirrorMode = mirrorMode;
    let kbdLabel = hasDraftBadge ? '切换到键盘输入（有未发送草稿）' : '切换到键盘输入';
    if (mirrorMode === 'mirror') {
      kbdLabel = mirrorState?.appName
        ? `切换到键盘输入（已同步 ${mirrorState.appName} 输入框）`
        : '切换到键盘输入（已同步电脑输入框）';
    } else if (mirrorMode === 'secure') {
      kbdLabel = '切换到键盘输入（电脑密码框 · 安全输入）';
    }
    voiceKbdBtn.setAttribute?.('aria-label', kbdLabel);
    voiceKbdBtn.title = kbdLabel;
  }
  syncViewportMetrics();
  if (mirrorMode === 'mirror') {
    kbdSendBtn.dataset.empty = 'true';
    kbdSendBtn.disabled = composing;
    kbdSendBtn.setAttribute?.('aria-label', '同步并回车');
    kbdSendBtn.title = '同步并回车';
  } else if (usingBuiltin) {
    kbdSendBtn.dataset.empty = 'true';
    kbdSendBtn.disabled = false;
    kbdSendBtn.setAttribute?.('aria-label', '回车');
    kbdSendBtn.title = '回车';
  } else {
    kbdSendBtn.dataset.empty = String(!hasText);
    kbdSendBtn.disabled = composing;
    const label = hasText ? '发送' : '回车';
    kbdSendBtn.setAttribute?.('aria-label', label);
    kbdSendBtn.title = hasText ? '发送（长按发送并回车）' : '回车';
  }
  const activeMods = modifierController.getActiveModifiers();
  if (activeMods.length > 0) {
    const armed = activeMods.map(mod => MOD_SYMBOLS[mod] ?? mod).join('');
    kbdInput.placeholder = `已按住 ${armed} · 输入按键发快捷键`;
    if (typeof kbdDirectStatusEl !== 'undefined' && kbdDirectStatusEl) kbdDirectStatusEl.textContent = `已按住 ${armed} · 按键发快捷键`;
  } else if (mirrorMode === 'secure') {
    kbdInput.placeholder = '安全输入密码（单向发送，不回显明文）';
    if (typeof kbdDirectStatusEl !== 'undefined' && kbdDirectStatusEl) kbdDirectStatusEl.textContent = '内置键盘 · 安全直发密码';
  } else if (mirrorMode === 'mirror') {
    kbdInput.placeholder = '正在与电脑输入框实时同步…';
  } else {
    const lastSent = (typeof builtinKeyboardController !== 'undefined' && builtinKeyboardController?.getState?.().lastSent) || '';
    if (typeof kbdDirectStatusEl !== 'undefined' && kbdDirectStatusEl) {
      kbdDirectStatusEl.textContent = lastSent ? `已发 ${lastSent}` : '内置键盘 · 按键直发电脑';
    }
    kbdInput.placeholder = '输入文字或指令';
  }
}

function sendDraft({ withEnter = false } = {}) {
  if (composing) return;
  const mirrorState = (typeof inputMirrorController !== 'undefined' && inputMirrorController)
    ? inputMirrorController.getState()
    : null;
  if (mirrorState?.mode === 'mirror') {
    inputMirrorController.flush();
    const enterMsg = buildKeyMessage('enter', modifierController.getActiveModifiers());
    if (!enterMsg || !sendControl(enterMsg)) return;
    if (!consumeOnceModifiersAndSync()) noteModifierInputActivity();
    haptics.impactMedium?.();
    if (isKeyboardOpen()) {
      kbdInput.focus?.({ preventScroll: true });
    }
    return;
  }
  if (!kbdInput.value) {
    const enterMsg = buildKeyMessage('enter', modifierController.getActiveModifiers());
    if (!enterMsg || !sendControl(enterMsg)) return;
    if (!consumeOnceModifiersAndSync()) noteModifierInputActivity();
    haptics.impactMedium?.();
    if (isKeyboardOpen()) {
      kbdInput.focus?.({ preventScroll: true });
    }
    return;
  }
  const messages = buildTextMessages(kbdInput.value);
  if (!messages.length || !messages.every(sendControl)) {
    if (typeof phase !== 'undefined' && phase !== 'connected') {
      showDropToast?.('连接已断开，草稿已保留', 'error', 2400);
    }
    return;
  }
  kbdInput.value = '';
  if (!consumeOnceModifiersAndSync()) {
    noteModifierInputActivity();
    syncComposer();
  }
  if (withEnter) {
    sendControl(buildKeyMessage('enter', []));
    haptics.impactMedium?.();
  } else {
    haptics.selectionTick();
  }
  if (isKeyboardOpen()) {
    kbdInput.focus?.({ preventScroll: true });
  }
}

function renderTrackpadModifierPill() {
  if (typeof trackpadModPill === 'undefined' || !trackpadModPill) return;
  const activeMods = modifierController.getActiveModifiers();
  const cmdExpanded = typeof microStripEl !== 'undefined' && microStripEl?.dataset?.expanded === 'cmd';
  const visible = composerMode !== 'keyboard'
    && phase === 'connected'
    && Boolean(controlState?.isController)
    && activeMods.length > 0
    && !cmdExpanded;
  trackpadModPill.hidden = !visible;
  if (visible && typeof trackpadModText !== 'undefined' && trackpadModText) {
    const glyphs = activeMods.map(mod => MOD_SYMBOLS[mod] ?? mod).join('');
    const label = `${glyphs} 已按下 · 点此松开`;
    trackpadModText.textContent = label;
    trackpadModPill.setAttribute?.('aria-label', label);
  }
}

function renderModifiers() {
  const states = modifierController.getStates();
  for (const btn of kbdModButtons) {
    const mod = btn.dataset.mod;
    const state = states[mod] ?? 'off';
    btn.dataset.state = state;
    btn.setAttribute('aria-pressed', String(state !== 'off'));
  }
  if (typeof voiceCmdBtn !== 'undefined' && voiceCmdBtn) {
    const cmdState = states.cmd ?? 'off';
    voiceCmdBtn.dataset.state = cmdState;
    voiceCmdBtn.setAttribute?.('aria-pressed', String(cmdState !== 'off'));
    voiceCmdBtn.textContent = cmdState === 'locked' ? '⌘·' : '⌘';
  }
  renderTrackpadModifierPill();
  syncComposer();
}

function tapModifierKey(mod) {
  if (!controlState.isController) {
    requireControl();
    return false;
  }
  if (phase !== 'connected') return false;
  const prevStates = modifierController.getStates();
  modifierController.tap(mod, Date.now());
  if (!syncModifiersToHost()) {
    modifierController.restore(prevStates);
    renderModifiers();
    syncModifierLeaseTimers({ resetIdle: false });
    return false;
  }
  haptics.selectionTick();
  renderModifiers();
  syncModifierLeaseTimers({ resetIdle: true });
  noteRemoteActivity();
  if (keyboardOpen && activeWebKeyboardSource() === 'system') {
    kbdInput.focus?.({ preventScroll: true });
  }
  return true;
}

let builtinKeyboardView = null;
const builtinKeyboardController = typeof createBuiltinKeyboardController === 'function'
  ? createBuiltinKeyboardController({
      modifiers: modifierController,
      isMirrorEditing: () => (
        typeof inputMirrorController !== 'undefined'
        && inputMirrorController
        && inputMirrorController.getState().mode === 'mirror'
      ),
      isSecureField: () => (
        typeof inputMirrorController !== 'undefined'
        && inputMirrorController
        && inputMirrorController.getState().mode === 'secure'
      ),
      onSendKey: (keyName, mods) => {
        const msg = buildKeyMessage(keyName, mods);
        if (!msg) return false;
        const ok = sendControl(msg);
        if (ok) {
          renderModifiers();
          syncModifiersToHost();
          syncModifierLeaseTimers({ resetIdle: true });
          noteRemoteActivity();
        }
        return ok;
      },
      onSendText: text => {
        const messages = buildTextMessages(text);
        if (!messages.length) return false;
        let ok = true;
        for (const msg of messages) {
          if (!sendControl(msg)) {
            ok = false;
            break;
          }
        }
        if (ok) noteRemoteActivity();
        return ok;
      },
      onMirrorInsert: text => {
        const start = kbdInput.selectionStart ?? kbdInput.value.length;
        const end = kbdInput.selectionEnd ?? kbdInput.value.length;
        if (typeof kbdInput.setRangeText === 'function') {
          kbdInput.setRangeText(text, start, end, 'end');
        } else {
          kbdInput.value = kbdInput.value.slice(0, start) + text + kbdInput.value.slice(end);
        }
        if (typeof inputMirrorController !== 'undefined' && inputMirrorController) {
          inputMirrorController.handleLocalInput({
            text: kbdInput.value,
            selStart: kbdInput.selectionStart,
            selEnd: kbdInput.selectionEnd,
            isComposing: false,
          });
        }
        syncComposer();
        noteRemoteActivity();
      },
      onMirrorDelete: () => {
        const val = kbdInput.value;
        let start = kbdInput.selectionStart ?? val.length;
        let end = kbdInput.selectionEnd ?? val.length;
        if (start === end) {
          if (start <= 0) return;
          start -= 1;
        }
        if (typeof kbdInput.setRangeText === 'function') {
          kbdInput.setRangeText('', start, end, 'end');
        } else {
          kbdInput.value = val.slice(0, start) + val.slice(end);
        }
        if (typeof inputMirrorController !== 'undefined' && inputMirrorController) {
          inputMirrorController.handleLocalInput({
            text: kbdInput.value,
            selStart: kbdInput.selectionStart,
            selEnd: kbdInput.selectionEnd,
            isComposing: false,
          });
        }
        syncComposer();
        noteRemoteActivity();
      },
      onMirrorEnter: () => {
        if (typeof inputMirrorController !== 'undefined' && inputMirrorController) {
          inputMirrorController.flush();
        }
        const msg = buildKeyMessage('enter', modifierController.getActiveModifiers());
        if (msg && sendControl(msg)) {
          consumeOnceModifiersAndSync();
          noteRemoteActivity();
        }
      },
      onMoveCursor: delta => {
        if (!delta) return;
        const mirrorActive = typeof inputMirrorController !== 'undefined'
          && inputMirrorController
          && inputMirrorController.getState().mode === 'mirror';
        if (mirrorActive && !modifierController.hasAnyModifier()) {
          const val = kbdInput.value;
          const pos = delta < 0
            ? (kbdInput.selectionStart ?? val.length)
            : (kbdInput.selectionEnd ?? val.length);
          const next = Math.max(0, Math.min(val.length, pos + delta));
          kbdInput.setSelectionRange?.(next, next);
          inputMirrorController.handleLocalInput({
            text: val,
            selStart: next,
            selEnd: next,
            isComposing: false,
          });
          inputMirrorController.flush();
          return;
        }
        const keyName = delta < 0 ? 'left' : 'right';
        const steps = Math.min(12, Math.abs(delta));
        const mods = modifierController.getActiveModifiers();
        let sent = false;
        for (let i = 0; i < steps; i += 1) {
          const msg = buildKeyMessage(keyName, mods);
          if (msg && sendControl(msg)) sent = true;
        }
        if (sent && mods.length > 0) {
          consumeOnceModifiersAndSync();
        }
        noteRemoteActivity();
      },
      onRequestDecode: req => {
        sendControl({
          type: 'ime-decode',
          gen: req.gen,
          mode: req.mode,
          raw: req.raw ?? '',
          prev: req.prev ?? '',
          limit: req.limit ?? 24,
        });
      },
      onSwitchSystem: () => {
        switchKeyboardSource('system');
      },
      onHide: () => {
        setComposerMode('voice');
      },
      onStateChange: () => {
        builtinKeyboardView?.render();
        syncComposer();
      },
      onHaptic: kind => {
        if (kind === 'selection') haptics.selectionTick();
        else haptics.tapLight();
      },
    })
  : null;

if (typeof builtinKeyboardPanelEl !== 'undefined' && builtinKeyboardPanelEl && builtinKeyboardController && typeof mountBuiltinKeyboardDOM === 'function') {
  builtinKeyboardView = mountBuiltinKeyboardDOM(builtinKeyboardPanelEl, builtinKeyboardController);
}

function hasBuiltinKeyboardPanel() {
  return typeof builtinKeyboardPanelEl !== 'undefined' && Boolean(builtinKeyboardPanelEl) && Boolean(builtinKeyboardController);
}

function defaultWebKeyboardSource() {
  if (!hasBuiltinKeyboardPanel()) return 'system';
  return (typeof preferSystemKeyboard !== 'undefined' && preferSystemKeyboard) ? 'system' : 'builtin';
}

function activeWebKeyboardSource() {
  if (!hasBuiltinKeyboardPanel()) return 'system';
  return (typeof keyboardSource !== 'undefined' && keyboardSource === 'builtin') ? 'builtin' : 'system';
}

function switchKeyboardSource(nextSource) {
  const target = (nextSource === 'builtin' && hasBuiltinKeyboardPanel()) ? 'builtin' : 'system';
  if (typeof keyboardSource !== 'undefined') {
    keyboardSource = target;
  }
  if (composerMode !== 'keyboard' || !keyboardOpen) {
    setComposerMode('keyboard', { focusInput: true, source: target });
    return;
  }
  if (target === 'builtin') {
    if (typeof document !== 'undefined' && document.activeElement === kbdInput) {
      kbdInput.blur?.();
    }
    if (typeof builtinKeyboardPanelEl !== 'undefined' && builtinKeyboardPanelEl) {
      builtinKeyboardPanelEl.hidden = false;
      builtinKeyboardView?.render();
    }
  } else {
    if (typeof builtinKeyboardPanelEl !== 'undefined' && builtinKeyboardPanelEl) {
      builtinKeyboardView?.stopRepeat();
      builtinKeyboardPanelEl.hidden = true;
    }
    kbdInput.focus?.({ preventScroll: true });
    if (typeof flushPendingMirrorSelection === 'function') {
      flushPendingMirrorSelection();
    }
  }
  syncComposer();
  syncViewportMetrics();
  syncPadSize();
}

function applyComposerModeUI(mode) {
  const isKeyboard = mode === 'keyboard';
  composerMode = isKeyboard ? 'keyboard' : 'voice';
  if (composerCard) composerCard.dataset.mode = composerMode;
  if (typeof voiceDeck !== 'undefined' && voiceDeck) voiceDeck.hidden = isKeyboard;
  if (typeof keyboardDeck !== 'undefined' && keyboardDeck) keyboardDeck.hidden = !isKeyboard;
  if (kbdToolbar) kbdToolbar.hidden = !isKeyboard;
  if (microStripEl) microStripEl.hidden = isKeyboard;
  if (isKeyboard && typeof voiceGuide !== 'undefined' && voiceGuide) {
    voiceGuide.dismiss();
  }
  if (isKeyboard && typeof setMicroPanel === 'function') {
    setMicroPanel('none');
  }
}

function setComposerMode(mode, { focusInput = false, source = null } = {}) {
  const nextMode = mode === 'keyboard' ? 'keyboard' : 'voice';
  const isKeyboard = nextMode === 'keyboard';
  if (isKeyboard && focusInput && !requireControl()) return;
  if (isKeyboard && typeof keyboardSource !== 'undefined') {
    keyboardSource = source === 'system' || source === 'builtin'
      ? (source === 'builtin' && !hasBuiltinKeyboardPanel() ? 'system' : source)
      : defaultWebKeyboardSource();
  }
  applyComposerModeUI(nextMode);
  if (isKeyboard) {
    syncComposer();
    if (focusInput) {
      setKeyboardOpen(true);
    }
  } else {
    setKeyboardOpen(false);
    syncComposer();
  }
  if (typeof syncDictationAndCaptionSkip === 'function') {
    syncDictationAndCaptionSkip();
  }
  syncViewportMetrics();
  syncPadSize();
}

function setKeyboardOpen(open) {
  if (open && !requireControl()) return;
  const next = Boolean(open) && phase === 'connected' && !oledActive && settingsDrawer.hidden;
  if (next && composerMode !== 'keyboard') {
    applyComposerModeUI('keyboard');
  } else if (!next && composerMode !== 'voice') {
    applyComposerModeUI('voice');
  }
  keyboardOpen = next;
  if (!next) {
    imeSeenShrunk = false;
  }
  const activeSource = activeWebKeyboardSource();
  if (remoteWorkspaceEl) {
    remoteWorkspaceEl.dataset.imeOpen = String(next);
    remoteWorkspaceEl.dataset.kbdOpen = String(next);
    remoteWorkspaceEl.dataset.kbdSource = activeSource;
  }
  if (composerCard) {
    composerCard.dataset.kbdOpen = String(next);
    composerCard.dataset.kbdSource = activeSource;
  }
  if (kbdToggleBtn) {
    kbdToggleBtn.setAttribute('aria-expanded', String(next));
    const toggleLabel = next ? '收起键盘' : '展开键盘';
    kbdToggleBtn.title = toggleLabel;
    kbdToggleBtn.setAttribute('aria-label', toggleLabel);
  }
  if (next) {
    if (activeSource === 'builtin') {
      if (typeof document !== 'undefined' && document.activeElement === kbdInput) {
        kbdInput.blur?.();
      }
      if (typeof builtinKeyboardPanelEl !== 'undefined' && builtinKeyboardPanelEl) {
        builtinKeyboardController?.reset();
        builtinKeyboardPanelEl.hidden = false;
        builtinKeyboardView?.render();
      }
    } else {
      if (typeof builtinKeyboardPanelEl !== 'undefined' && builtinKeyboardPanelEl) {
        builtinKeyboardView?.stopRepeat();
        builtinKeyboardPanelEl.hidden = true;
      }
      kbdInput.focus?.({ preventScroll: true });
      if (typeof flushPendingMirrorSelection === 'function') {
        flushPendingMirrorSelection();
      }
    }
    syncComposer();
  } else {
    if (typeof builtinKeyboardPanelEl !== 'undefined' && builtinKeyboardPanelEl) {
      builtinKeyboardView?.stopRepeat();
      builtinKeyboardPanelEl.hidden = true;
    }
    if (typeof inputMirrorController !== 'undefined' && inputMirrorController && inputMirrorController.getState().mode === 'mirror') {
      inputMirrorController.flush();
    }
    if (typeof document !== 'undefined' && document.activeElement === kbdInput) {
      kbdInput.blur?.();
    }
    composing = false;
    const mustRelease = phase !== 'connected' || !controlState?.isController || oledActive || !settingsDrawer.hidden;
    if (mustRelease) {
      stopModifierTimers();
      const hadMods = modifierController.hasAnyModifier();
      modifierController.clearAll();
      renderModifiers();
      if (hadMods && phase === 'connected' && controlState.isController) {
        sendModifierLeaseControl(buildModifiersMessage([]));
      }
    } else {
      renderModifiers();
    }
  }
  if (typeof syncDictationAndCaptionSkip === 'function') {
    syncDictationAndCaptionSkip();
  }
  syncViewportMetrics();
  syncPadSize();
}

function setSettingsOpen(open) {
  const next = Boolean(open);
  if (next) {
    setKeyboardOpen(false);
  }
  settingsDrawer.hidden = !next;
  settingsOpenBtn.setAttribute('aria-expanded', String(next));
  preSettingsOpenBtn.setAttribute('aria-expanded', String(next));
  if (next) {
    settingsCloseBtn.focus?.({ preventScroll: true });
  }
}

function renderRemoteBanner() {
  const banner = deriveRemoteBanner({
    enabled: remoteState.enabled,
    accessibility: remoteState.accessibility,
    errorCode: remoteErrorCode,
  });
  trackpadBanner.dataset.tone = banner.tone;
  trackpadBannerText.textContent = banner.text;
  trackpadBanner.hidden = !banner.visible;
}

function syncHardwareTouchBarDeckVisibility() {
  if (typeof hardwareTouchBarDeckEl === 'undefined' || !hardwareTouchBarDeckEl) return;
  const appsVisible = typeof appsBarEl !== 'undefined' && appsBarEl
    ? !appsBarEl.hidden
    : remoteApps.length > 0;
  const barVisible = typeof touchBarDockEl !== 'undefined' && touchBarDockEl
    ? !touchBarDockEl.hidden
    : false;
  hardwareTouchBarDeckEl.hidden = !appsVisible && !barVisible;
}

function renderAppsBar() {
  appsListEl.replaceChildren();
  const hasApps = remoteApps.length > 0;
  if (appsEmptyEl) appsEmptyEl.hidden = true;
  if (typeof appsBarEl !== 'undefined' && appsBarEl) {
    appsBarEl.hidden = !hasApps;
  }
  for (const item of remoteApps) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'app-chip';
    btn.dataset.pid = String(item.pid);
    btn.dataset.bundleId = item.bundleId;
    btn.dataset.active = String(Boolean(item.active));
    btn.dataset.switching = 'false';
    btn.setAttribute('role', 'listitem');
    btn.setAttribute('aria-pressed', String(Boolean(item.active)));
    btn.textContent = item.name;
    appsListEl.appendChild(btn);
  }
  if (appSwitchActive) {
    syncAppBarSwitchHighlight();
  }
  syncHardwareTouchBarDeckVisibility();
}

function stopScreenStatsTimer() {
  screenStatsRunId += 1;
  clearInterval(screenStatsTimer);
  screenStatsTimer = null;
  screenStatsSampler.reset();
}

async function collectAndSendScreenStats({ send = true } = {}) {
  const peer = session?.peer;
  const runId = screenStatsRunId;
  if (!peer || peer.control?.readyState !== 'open' || typeof peer.pc?.getStats !== 'function') {
    return;
  }
  if (!screenController.getViewModel().shouldCollectStats) return;
  try {
    const report = await peer.pc.getStats();
    if (runId !== screenStatsRunId || session?.peer !== peer || !screenController.getViewModel().shouldCollectStats) {
      return;
    }
    const stats = screenStatsSampler.collect(report, {
      width: screenVideo.videoWidth,
      height: screenVideo.videoHeight,
    });
    if (send && stats) {
      sendControlRaw(buildScreenStatsMessage(stats));
    }
  } catch {
    // Ignore transient getStats failures.
  }
}

function syncScreenStatsTimer(shouldCollect) {
  if (shouldCollect) {
    if (!screenStatsTimer) {
      screenStatsRunId += 1;
      screenStatsSampler.reset();
      void collectAndSendScreenStats({ send: false });
      screenStatsTimer = setInterval(() => {
        void collectAndSendScreenStats({ send: true });
      }, SCREEN_STATS_INTERVAL_MS);
    }
  } else {
    stopScreenStatsTimer();
  }
}

screenPipLayout = createPipLayoutManager({
  video: screenVideo,
  stage: screenStage,
  getViewport: () => ({ width: window.innerWidth, height: window.innerHeight }),
  isActive: () => screenController.isInPip(),
  onLayout: layout => {
    if (!layout) return;
    screenStage.dataset.videoSize = `${layout.videoWidth}×${layout.videoHeight}`;
    screenStage.dataset.pipWidth = String(layout.floatingLayout.width);
    screenStage.dataset.pipHeight = String(layout.floatingLayout.height);
    screenStage.dataset.documentPipWidth = String(layout.documentSize.width);
    screenStage.dataset.documentPipHeight = String(layout.documentSize.height);
  },
});

function syncScreenStageAspect(force = false) {
  const width = Number(screenVideo.videoWidth) || 0;
  const height = Number(screenVideo.videoHeight) || 0;
  if (!width || !height) {
    screenStage.dataset.loading = 'true';
    return null;
  }
  screenStage.dataset.loading = 'false';
  const aspect = width / height;
  const changed = force || width !== screenLastVideoSize.width || height !== screenLastVideoSize.height;
  if (changed) {
    screenLastVideoSize = { width, height };
    const stageRect = screenStage.getBoundingClientRect();
    const maxHeight = Math.max(0, stageRect.height || 0);
    const maxWidth = Math.max(0, screenStage.parentElement?.getBoundingClientRect().width || stageRect.width || 0);
    applyVideoAspectStage({
      stage: screenStage,
      video: screenVideo,
      videoWidth: width,
      videoHeight: height,
      maxHeight,
      maxWidth,
    });
  }
  screenPipLayout?.sync();
  return { width, height, aspect };
}

function syncScreenZoomUi(vm = screenController.getViewModel()) {
  if (!vm) return;
  screenStage.dataset.scale = String(vm.zoomPercent / 100);
  screenStage.dataset.zoom = String(vm.zoomPercent);
  screenVideo.dataset.zoom = String(vm.zoomPercent);
  screenZoomBtn.setAttribute('aria-label', `当前缩放 ${vm.zoomLabel}，点击切换预设`);
  screenZoomBtn.title = `缩放 ${vm.zoomLabel} · 点击切换预设 · 滚轮或双指微调`;
  screenZoomResetBtn.hidden = !vm.zoomed || vm.showNotice;
  screenZoomResetBtn.disabled = !vm.zoomed;
}

function applyScreenZoomStep(direction) {
  const next = screenController.stepZoom(direction, SCREEN_ZOOM_STEP);
  showTrackpadHud(`${direction > 0 ? '放大' : '缩小'} ${formatScreenZoomLabel(next)}`);
  return next;
}

function applyScreenPinchZoom(distance, startDistance, startZoom) {
  const next = computePinchZoom(startZoom, startDistance, distance, 0.05);
  screenController.setZoom(next);
  return next;
}

function screenPointerDistance() {
  const points = Array.from(screenPointers.values());
  if (points.length < 2) return 0;
  return Math.hypot(points[0].x - points[1].x, points[0].y - points[1].y);
}

function applyScreenViewModel(vm) {
  topbarScreenBtn.setAttribute('aria-pressed', String(Boolean(vm.topbarActive)));
  const visible = String(Boolean(vm.cardVisible));
  if (screenSlot.dataset.visible !== visible) {
    screenSlot.dataset.visible = visible;
    if (keyboardOpen) syncViewportMetrics();
  }
  screenSlot.setAttribute('aria-hidden', String(!vm.cardVisible));
  screenPill.dataset.state = vm.pillState;
  screenPillText.textContent = vm.badgeText;
  screenZoomBtn.textContent = vm.zoomLabel;
  screenZoomBtn.dataset.zoomed = String(vm.zoomed);
  screenZoomBtn.setAttribute('aria-pressed', String(vm.zoomed));
  screenZoomBtn.hidden = vm.showNotice;
  screenPipBtn.hidden = !vm.showPipButton;
  screenPipBtn.disabled = Boolean(vm.pipButtonDisabled);
  screenFullscreenBtn.hidden = !vm.showFullscreenButton;
  screenFullscreenBtn.disabled = Boolean(vm.fullscreenButtonDisabled);
  screenNotice.hidden = !vm.showNotice;
  screenNoticeText.textContent = vm.noticeText;
  screenRetryBtn.hidden = !vm.showRetry;
  syncScreenZoomUi(vm);

  syncScreenStatsTimer(Boolean(vm.shouldCollectStats));
  if (!vm.topbarActive) {
    screenVideo.pause?.();
    void exitVideoFullscreenSafe(screenVideo, document);
  }

  const prevPausing = screenWasPausingBlackout;
  screenWasPausingBlackout = Boolean(vm.pauseAutoBlackout);
  if (prevPausing !== screenWasPausingBlackout) {
    syncBlackoutState({ resetIdleOnResume: prevPausing && !screenWasPausingBlackout });
  }
}

const screenController = createScreenController({
  storage: safeLocalStorage(),
  viewportWidth: window.innerWidth,
  onSend: msg => sendControl(msg),
  onStateChange: applyScreenViewModel,
  onExitPip: () => {
    void exitPipSafe(screenVideo, document);
  },
  isPipActive: () => isVideoInPip(screenVideo, document),
});

function syncScreenCapabilities() {
  const pipCap = detectPipCapabilities(screenVideo, document);
  const fsSupported = isVideoFullscreenSupported(screenStage, screenVideo, document);
  screenController.setMediaCapabilities({
    pipSupported: pipCap.supported,
    pipReady: pipCap.ready,
    fullscreenSupported: fsSupported,
  });
}

function bindScreenStream(stream) {
  if (!stream) return;
  if (screenVideo.srcObject !== stream) {
    screenStatsSampler.reset();
    screenVideo.srcObject = stream;
  }
  syncScreenCapabilities();
  syncScreenStageAspect(true);
  if (screenController.isWatching()) {
    void screenVideo.play?.().catch(() => {});
  }
}

function resetScreenState() {
  stopScreenStatsTimer();
  screenController.reset();
  screenLastVideoSize = { width: 0, height: 0 };
  screenStage.dataset.loading = 'true';
  if (screenVideo.srcObject) {
    screenVideo.srcObject = null;
  }
  void exitPipSafe(screenVideo, document);
  void exitVideoFullscreenSafe(screenVideo, document);
  syncScreenCapabilities();
  syncScreenZoomUi();
}

const MICRO_PANELS = new Set(['media', 'spaces', 'nav', 'delete', 'system', 'cmd', 'enter']);

function setMicroPanel(panel = 'none') {
  const next = MICRO_PANELS.has(panel) ? panel : 'none';
  microStripEl.dataset.expanded = next;
  microMainEl.hidden = false;
  if (microMediaEl) microMediaEl.hidden = next !== 'media';
  if (microSpacesEl) microSpacesEl.hidden = next !== 'spaces';
  if (microNavEl) microNavEl.hidden = next !== 'nav';
  if (microDeleteEl) microDeleteEl.hidden = next !== 'delete';
  if (microSystemEl) microSystemEl.hidden = next !== 'system';
  if (microCmdEl) microCmdEl.hidden = next !== 'cmd';
  if (microEnterEl) microEnterEl.hidden = next !== 'enter';
  navToggleBtn?.setAttribute('aria-expanded', String(next === 'nav'));
  backspaceBtn?.setAttribute('aria-expanded', String(next === 'delete'));
  escapeBtn?.setAttribute('aria-expanded', String(next === 'system' || next === 'media' || next === 'spaces'));
  voiceCmdBtn?.setAttribute('aria-expanded', String(next === 'cmd'));
  enterBtn?.setAttribute('aria-expanded', String(next === 'enter'));
  if (navToggleBtn) navToggleBtn.dataset.active = next === 'nav' ? 'true' : 'false';
  if (backspaceBtn) backspaceBtn.dataset.active = next === 'delete' ? 'true' : 'false';
  if (escapeBtn) escapeBtn.dataset.active = (next === 'system' || next === 'media' || next === 'spaces') ? 'true' : 'false';
  if (voiceCmdBtn) voiceCmdBtn.dataset.active = next === 'cmd' ? 'true' : 'false';
  if (enterBtn) enterBtn.dataset.active = next === 'enter' ? 'true' : 'false';
  if (typeof renderTrackpadModifierPill === 'function') {
    renderTrackpadModifierPill();
  }
}

function syncDictationAndCaptionSkip(vm = lastCaptionVm) {
  const dc = deriveDictationControls({
    captionPhase: vm?.phase ?? 'idle',
    canSkipPolish: vm?.canSkipPolish,
  });
  const isHoldRecording = Boolean(voiceHoldActive);
  const isDictating = Boolean(dc.showCancel || isHoldRecording);
  const isLockedRecording = Boolean(!isHoldRecording && dc.primary.tone === 'recording');
  const isMuted = Boolean(session?.muted);
  const isRemoteBlocked = !remoteState.enabled || remoteErrorCode === 'disabled' || !controlState.isController;
  const armed = Boolean(voiceCancelArmed && isDictating);
  const showAuxCancel = Boolean(dc.showCancel && !isHoldRecording && !armed);
  if (composerCard) composerCard.dataset.dictating = String(isDictating);
  if (dictationBtn) {
    const isIdle = dc.primary.tone === 'idle';
    const kbdLabel = isIdle ? '切换到语音' : dc.primary.label;
    dictationBtn.dataset.tone = dc.primary.tone;
    dictationBtn.dataset.blocked = 'false';
    dictationBtn.disabled = isIdle ? false : dc.primary.disabled;
    dictationBtn.dataset.action = isIdle ? 'switch-voice' : (dc.primary.action ?? '');
    dictationBtn.setAttribute('aria-label', kbdLabel);
    dictationBtn.title = kbdLabel;
    if (dictationLabel) dictationLabel.textContent = kbdLabel;
  }
  if (dictationCancelBtn) dictationCancelBtn.hidden = !dc.showCancel;
  if (typeof voiceAuxBtn !== 'undefined' && voiceAuxBtn) {
    voiceAuxBtn.hidden = !showAuxCancel;
    voiceAuxBtn.disabled = !showAuxCancel;
    voiceAuxBtn.dataset.modeAction = 'cancel';
    voiceAuxBtn.setAttribute('aria-label', '取消听写');
    voiceAuxBtn.title = '取消听写';
  }
  if (typeof voiceAttachBtn !== 'undefined' && voiceAttachBtn) {
    voiceAttachBtn.hidden = isDictating;
    voiceAttachBtn.disabled = isDictating;
  }
  if (typeof enterBtn !== 'undefined' && enterBtn) {
    enterBtn.hidden = isDictating;
    enterBtn.disabled = isDictating;
  }
  if (isDictating && typeof microStripEl !== 'undefined' && microStripEl?.dataset?.expanded === 'enter' && typeof setMicroPanel === 'function') {
    setMicroPanel('none');
  }
  if (typeof voiceMainBtn !== 'undefined' && voiceMainBtn) {
    const copy = typeof getVoiceCopy === 'function'
      ? getVoiceCopy(document?.documentElement?.lang || 'zh')
      : {
          idleTitle: '按住说话',
          idleSub: '轻点持续听写',
          idleAria: '按住说话，或轻点持续听写',
          holdTitle: '松手发送',
          holdSub: '↑ 上滑取消',
          holdAria: '松手发送，上滑取消',
          lockedTitle: '轻点结束',
          lockedSub: '持续听写中',
          lockedAria: '持续听写中，轻点结束',
          cancelArmedTitle: '松手取消',
          cancelArmedAria: '松手取消听写',
          mutedTitle: '已静音',
          mutedSub: '轻点开麦说话',
          mutedAria: '已静音，轻点开麦说话',
        };
    let voiceMode = 'idle';
    let mainLabel = copy.idleTitle;
    let subLabel = copy.idleSub;
    let mainAria = copy.idleAria;
    if (armed) {
      voiceMode = 'cancel-armed';
      mainLabel = copy.cancelArmedTitle;
      subLabel = '';
      mainAria = copy.cancelArmedAria;
    } else if (isHoldRecording) {
      voiceMode = 'hold';
      mainLabel = copy.holdTitle;
      subLabel = copy.holdSub;
      mainAria = copy.holdAria;
    } else if (isLockedRecording) {
      voiceMode = 'locked';
      mainLabel = copy.lockedTitle;
      subLabel = copy.lockedSub;
      mainAria = copy.lockedAria;
    } else if (dc.primary.tone === 'ai') {
      voiceMode = 'ai';
      mainLabel = '跳过润色';
      subLabel = '';
      mainAria = '跳过润色';
    } else if (dc.primary.tone === 'busy') {
      voiceMode = 'busy';
      if (vm?.phase === 'injecting') {
        mainLabel = '上屏中…';
        mainAria = '上屏中';
      } else {
        mainLabel = dc.primary.label;
        mainAria = dc.primary.label;
      }
      subLabel = '';
    } else if (!controlState.isController) {
      voiceMode = 'idle';
      mainLabel = '未获控制';
      subLabel = '';
      mainAria = '未获控制，轻点请求控制';
    } else if (!remoteState.enabled || remoteErrorCode === 'disabled') {
      voiceMode = 'idle';
      mainLabel = '麦未就绪';
      subLabel = '';
      mainAria = '电脑端已关闭手机遥控';
    } else if (isMuted) {
      voiceMode = 'idle';
      mainLabel = copy.mutedTitle;
      subLabel = copy.mutedSub;
      mainAria = copy.mutedAria;
    }
    voiceMainBtn.dataset.voiceMode = voiceMode;
    voiceMainBtn.dataset.cancelArmed = String(armed);
    voiceMainBtn.dataset.tone = isHoldRecording ? 'recording' : dc.primary.tone;
    voiceMainBtn.dataset.muted = String(voiceMode === 'idle' && isMuted && !isRemoteBlocked);
    voiceMainBtn.dataset.blocked = String(voiceMode === 'idle' && isRemoteBlocked);
    voiceMainBtn.disabled = (armed || isHoldRecording) ? false : dc.primary.disabled;
    voiceMainBtn.dataset.action = isHoldRecording ? 'stop' : (dc.primary.action ?? '');
    voiceMainBtn.setAttribute('aria-label', mainAria);
    voiceMainBtn.title = mainAria;
    if (typeof voiceMainLabel !== 'undefined' && voiceMainLabel) {
      voiceMainLabel.textContent = mainLabel;
    }
    if (typeof voiceMainSub !== 'undefined' && voiceMainSub) {
      voiceMainSub.textContent = subLabel;
      voiceMainSub.hidden = !subLabel;
    }
  }
  if (captionSkipPolishBtn) {
    captionSkipPolishBtn.hidden = !(captionSlot.dataset.visible === 'true' && dc.showCaptionSkipPolish);
  }
}

function resetRemoteUiState() {
  controlState = initialControlState();
  renderControlState();
  stopModifierTimers();
  modifierController.clearAll();
  renderModifiers();
  inputCoalescer.clear();
  remoteAppSwitch?.cancel?.({ send: false });
  remoteAppSwitch?.resetChannel?.();
  trackpad.forceReleaseDrag();
  trackpad.setHostScreen(DEFAULT_HOST_SCREEN);
  trackpad.setDragOptions?.({ threeFingerDrag: true, doubleTapDrag: true });
  remoteState = { enabled: true, accessibility: true, appSwitcher: false, threeFingerDrag: true, doubleTapDrag: true };
  remoteErrorCode = null;
  remoteApps = [];
  clusterState = { enabled: false, activeHostId: '', hosts: [] };
  dismissedHostCompatKey = '';
  clearTimeout(trackpadHudTimer);
  trackpadHudTimer = null;
  trackpadHud.dataset.visible = 'false';
  clearTimeout(trackpadDirFlashTimer);
  trackpadDirFlashTimer = null;
  trackpadEl.dataset.flashDir = '';
  clearTimeout(trackpadVisualCueTimer);
  trackpadVisualCueTimer = null;
  trackpadEl.dataset.hapticCue = '';
  clearTimeout(trackpadHostEnterTimer);
  trackpadHostEnterTimer = null;
  trackpadEl.dataset.hostEnter = '';
  trackpadEl.dataset.coasting = 'false';
  trackpadEl.dataset.coastingKind = '';
  trackpadEl.dataset.appSwitchCancel = 'false';
  appSwitchActive = false;
  appSwitchMode = 'none';
  appSwitchCancelArmed = false;
  appSwitchSnapshot = [];
  appSwitchIndex = 0;
  voiceHoldActive = false;
  voiceCancelArmed = false;
  setVoiceCancelProgress?.(0);
  voiceGuide?.dismiss?.();
  renderAppSwitchOverlay();
  renderClusterBar();
  renderHostCompatBanner();
  clearMicroLongPress();
  setMicroPanel('none');
  resetScreenState();
  renderRemoteBanner();
  renderAppsBar();
  syncDictationAndCaptionSkip({ phase: 'idle', canSkipPolish: false });
  if (typeof touchBarController !== 'undefined' && touchBarController) {
    touchBarController.handleDisconnect();
  }
  if (typeof inputMirrorController !== 'undefined' && inputMirrorController) {
    inputMirrorController.handleDisconnect();
  }
  if (typeof clipboardSyncController !== 'undefined' && clipboardSyncController) {
    clipboardSyncController.handleDisconnect();
  }
  if (typeof setClipboardPanelOpen === 'function') setClipboardPanelOpen(false);
  if (typeof hideClipboardOfferBanner === 'function') hideClipboardOfferBanner();
}

try {
  reducedMotionQuery?.addEventListener?.('change', event => {
    prefersReducedMotion = Boolean(event.matches);
    captionPopQueue.setReducedMotion(prefersReducedMotion);
    if (prefersReducedMotion) {
      flushCaptionPopQueue();
    }
  });
} catch {
  // Ignore browsers without matchMedia change listeners.
}

function syncFullscreenTip() {
  if (!fullscreenTip) return;
  const standalone = isStandaloneDisplayMode(window, navigator);
  fullscreenTip.textContent = fullscreenTipText({ standalone });
  fullscreenTip.dataset.standalone = String(standalone);
}

syncFullscreenTip();
try {
  window.matchMedia?.('(display-mode: standalone)')?.addEventListener?.('change', syncFullscreenTip);
} catch {
  // Ignore browsers without matchMedia change listeners.
}

function readCode() {
  return parsePairingInput(location.hash);
}

function updateMeterStateText() {
  const target = el('meter-state');
  if (!session || phase === 'idle' || phase === 'disconnected' || isNonAutoReconnectPhase(phase)) {
    target.textContent = '未开启';
  } else if (phase === 'connecting') {
    target.textContent = '准备中';
  } else if (session.muted) {
    target.textContent = '已静音';
  } else if (session.needsAudioGesture) {
    target.textContent = '等待轻点开启';
  } else if (lastLitBars > 0) {
    target.textContent = '收音中';
  } else {
    target.textContent = '安静';
  }
}

const VOICE_WAVE_WEIGHTS = [0.45, 0.85, 1.0, 0.78, 0.42];
let lastVoiceWaveKey = '';
let lastVoiceProgressKey = '';
const voiceWaveSheet = typeof CSSStyleSheet === 'function' && 'adoptedStyleSheets' in document
  ? new CSSStyleSheet()
  : null;
const voiceProgressSheet = typeof CSSStyleSheet === 'function' && 'adoptedStyleSheets' in document
  ? new CSSStyleSheet()
  : null;
if (voiceWaveSheet) {
  document.adoptedStyleSheets = [...document.adoptedStyleSheets, voiceWaveSheet];
}
if (voiceProgressSheet) {
  document.adoptedStyleSheets = [...document.adoptedStyleSheets, voiceProgressSheet];
}

function setVoiceCancelProgress(progress) {
  const clamped = Math.max(0, Math.min(1, Number(progress) || 0));
  const quantized = clamped <= 0.01 ? 0 : Math.round(clamped * 40) / 40;
  voiceSlideProgress = quantized;
  if (!voiceProgressSheet) return;
  const key = quantized.toFixed(3);
  if (key === lastVoiceProgressKey) return;
  lastVoiceProgressKey = key;
  voiceProgressSheet.replaceSync(`:root { --voice-cancel-progress: ${key}; }`);
}

function updateVoiceWave(level) {
  if (!voiceWaveSheet) return;
  const clamped = Math.max(0, Math.min(1, Number(level) || 0));
  const quantized = clamped <= 0.01 ? 0 : Math.round(clamped * 50) / 50;
  const key = String(quantized);
  if (key === lastVoiceWaveKey) return;
  lastVoiceWaveKey = key;
  const decls = VOICE_WAVE_WEIGHTS.map((weight, index) => {
    const scale = quantized === 0
      ? (0.28 + (index === 2 ? 0.14 : index === 1 || index === 3 ? 0.08 : 0))
      : Math.min(1, Math.max(0.24, 0.22 + quantized * weight * 0.92));
    return `--voice-wave-${index + 1}: ${scale.toFixed(3)};`;
  }).join(' ');
  voiceWaveSheet.replaceSync(`:root { ${decls} }`);
}

function drawMeter(level) {
  updateVoiceWave(level);
  const lit = activeBarCount(level, METER_BARS);
  if (lit === lastLitBars) return;
  lastLitBars = lit;
  for (let i = 0; i < meterBars.length; i++) {
    meterBars[i].classList.toggle('is-active', i < lit);
  }
  const miniLit = activeBarCount(level, miniMeterBars.length);
  for (let i = 0; i < miniMeterBars.length; i++) {
    miniMeterBars[i].classList.toggle('is-active', i < miniLit);
  }
  el('meter').setAttribute('aria-valuenow', String(Math.round((lit / METER_BARS) * 100)));
  updateMeterStateText();
}

function resetMeter() {
  clearInterval(meterDecayTimer);
  meterDecayTimer = null;
  meterLevel = 0;
  drawMeter(0);
}

function ensureDecayTimer() {
  if (meterDecayTimer) return;
  meterDecayTimer = setInterval(() => {
    if (!session || session.muted || performance.now() - lastFrameAt > 120) {
      meterLevel = smoothLevel(meterLevel, 0);
      drawMeter(meterLevel);
      if (meterLevel === 0) {
        clearInterval(meterDecayTimer);
        meterDecayTimer = null;
      }
    }
  }, 60);
}

function updateMeterFromFrame(current, buffer) {
  if (oledActive) return;
  if (session !== current || current.muted) {
    resetMeter();
    return;
  }
  lastFrameAt = performance.now();
  meterLevel = smoothLevel(meterLevel, frameLevel(buffer));
  drawMeter(meterLevel);
  if (meterLevel > 0) ensureDecayTimer();
}

function isCaptionConnected() {
  return Boolean(session && (phase === 'connected' || session.peer?.pcm?.readyState === 'open'));
}

function clearCaptionPopTimer() {
  clearTimeout(captionPopTimer);
  captionPopTimer = null;
}

function clearCaptionHoldTimer() {
  clearTimeout(captionHoldTimer);
  captionHoldTimer = null;
}

function resetCaptionScroll() {
  captionLastScrollTop = 0;
  captionStage.dataset.scrolled = 'false';
  captionViewport.scrollTop = 0;
}

function clearCaptionDom() {
  captionText.replaceChildren();
  captionSettledNode = null;
  captionSettledGraphemes = [];
  captionTailEntries = [];
  resetCaptionScroll();
}

function syncCaptionScroll({ instant = false } = {}) {
  if (captionSlot.dataset.visible !== 'true') return;
  const computed = typeof getComputedStyle === 'function' ? getComputedStyle(captionMeasure) : null;
  const lineHeight = Number.parseFloat(computed?.lineHeight ?? '') || 28;
  const rectHeight = captionMeasure.getBoundingClientRect?.().height ?? 0;
  const contentHeight = rectHeight > 0 ? rectHeight : captionMeasure.scrollHeight;
  const metrics = computeCaptionLineMetrics({
    contentHeight,
    lineHeight,
    maxVisibleLines: CAPTION_MAX_LINES,
  });
  captionStage.dataset.scrolled = String(metrics.hasScrolled);
  if (metrics.scrollTop !== captionLastScrollTop || instant) {
    captionLastScrollTop = metrics.scrollTop;
    const behavior = instant || prefersReducedMotion ? 'auto' : 'smooth';
    if (typeof captionViewport.scrollTo === 'function') {
      captionViewport.scrollTo({ top: metrics.scrollTop, behavior });
    } else {
      captionViewport.scrollTop = metrics.scrollTop;
    }
  }
}

function setCaptionSettledText(text, graphemes = splitGraphemes(text)) {
  captionText.replaceChildren();
  captionTailEntries = [];
  captionSettledGraphemes = graphemes.slice();
  if (text) {
    captionSettledNode = document.createTextNode(text);
    captionText.appendChild(captionSettledNode);
  } else {
    captionSettledNode = null;
  }
}

function truncateCaptionDom(prefixLength) {
  if (prefixLength < captionSettledGraphemes.length) {
    for (let i = captionTailEntries.length - 1; i >= 0; i--) {
      const entry = captionTailEntries[i];
      entry.node.remove();
      if (entry.wordWrap && entry.wordWrap.childNodes.length === 0) {
        entry.wordWrap.remove();
      }
    }
    captionTailEntries = [];
    captionSettledGraphemes = captionSettledGraphemes.slice(0, prefixLength);
    if (captionSettledNode) {
      if (prefixLength === 0) {
        captionSettledNode.remove();
        captionSettledNode = null;
      } else {
        captionSettledNode.data = captionSettledGraphemes.join('');
      }
    }
    return;
  }

  const keepTail = prefixLength - captionSettledGraphemes.length;
  while (captionTailEntries.length > keepTail) {
    const removed = captionTailEntries.pop();
    removed.node.remove();
    if (removed.wordWrap && removed.wordWrap.childNodes.length === 0) {
      removed.wordWrap.remove();
    }
  }
}

function compactCaptionDomIfNeeded() {
  if (captionTailEntries.length <= 160) return;
  let foldCount = 0;
  for (let i = 60; i < captionTailEntries.length - 40; i++) {
    if (!captionTailEntries[i].wordWrap) {
      foldCount = i + 1;
      break;
    }
  }
  if (foldCount === 0) return;
  const folded = captionTailEntries.splice(0, foldCount);
  const foldedGraphemes = [];
  for (const entry of folded) {
    foldedGraphemes.push(entry.grapheme);
    entry.node.remove();
    if (entry.wordWrap && entry.wordWrap.childNodes.length === 0) {
      entry.wordWrap.remove();
    }
  }
  captionSettledGraphemes.push(...foldedGraphemes);
  const merged = captionSettledGraphemes.join('');
  if (captionSettledNode) {
    captionSettledNode.data = merged;
  } else {
    captionSettledNode = document.createTextNode(merged);
    captionText.prepend(captionSettledNode);
  }
}

function appendPoppedGraphemes(graphemes) {
  if (!graphemes.length) return;
  for (const grapheme of graphemes) {
    if (grapheme === ' ' || grapheme === '\n') {
      const node = document.createTextNode(grapheme);
      captionText.appendChild(node);
      captionTailEntries.push({ grapheme, node, wordWrap: null });
      continue;
    }
    if (isLatinWordGrapheme(grapheme)) {
      const prev = captionTailEntries[captionTailEntries.length - 1];
      let wordWrap = prev?.wordWrap && prev.wordWrap.childNodes.length < 24 ? prev.wordWrap : null;
      if (!wordWrap) {
        wordWrap = document.createElement('span');
        wordWrap.className = 'caption-word';
        captionText.appendChild(wordWrap);
      }
      const span = document.createElement('span');
      span.className = 'caption-char';
      span.textContent = grapheme;
      wordWrap.appendChild(span);
      captionTailEntries.push({ grapheme, node: span, wordWrap });
      continue;
    }
    const span = document.createElement('span');
    span.className = 'caption-char';
    span.textContent = grapheme;
    captionText.appendChild(span);
    captionTailEntries.push({ grapheme, node: span, wordWrap: null });
  }
  compactCaptionDomIfNeeded();
}

function flushCaptionPopQueue() {
  clearCaptionPopTimer();
  const result = captionPopQueue.flush();
  if (result.newlyPopped.length > 0) {
    const snap = captionPopQueue.snapshot();
    setCaptionSettledText(snap.displayedText, snap.displayed);
    syncCaptionScroll({ instant: true });
  }
}

function runCaptionPopStep() {
  captionPopTimer = null;
  if (oledActive || document.visibilityState !== 'visible' || captionSlot.dataset.visible !== 'true') {
    return;
  }
  const step = captionPopQueue.step();
  if (step.newlyPopped.length > 0) {
    appendPoppedGraphemes(step.newlyPopped);
    syncCaptionScroll();
  }
  if (!step.done) {
    captionPopTimer = setTimeout(runCaptionPopStep, step.nextDelayMs);
  }
}

function scheduleCaptionHold(delayMs) {
  clearCaptionHoldTimer();
  if (delayMs <= 0) return;
  captionHoldTimer = setTimeout(() => {
    captionHoldTimer = null;
    const vm = captionController.expireHold(Date.now());
    applyCaptionViewModel(vm);
  }, delayMs);
}

function applyCaptionViewModel(vm, { clearDomWhenHidden = false } = {}) {
  lastCaptionVm = vm;
  const prevPausing = captionWasPausingBlackout;
  captionWasPausingBlackout = Boolean(vm.pauseAutoBlackout);

  if (!vm.visible) {
    clearCaptionPopTimer();
    clearCaptionHoldTimer();
    captionPopQueue.clear();
    captionActiveStreamKey = '';
    captionSlot.dataset.visible = 'false';
    captionSlot.setAttribute('aria-hidden', 'true');
    captionCard.dataset.tone = 'idle';
    captionCard.dataset.icon = 'none';
    captionCard.dataset.thinking = 'false';
    captionCard.dataset.cursor = 'none';
    captionCard.dataset.textMode = 'empty';
    if (clearDomWhenHidden) {
      clearCaptionDom();
    }
    syncDictationAndCaptionSkip(vm);
    if (prevPausing !== captionWasPausingBlackout) {
      syncBlackoutState({ resetIdleOnResume: prevPausing && !captionWasPausingBlackout });
    }
    return;
  }

  captionSlot.dataset.visible = 'true';
  captionSlot.setAttribute('aria-hidden', 'false');
  captionCard.dataset.tone = vm.tone;
  captionCard.dataset.icon = vm.badgeIcon;
  captionCard.dataset.thinking = String(Boolean(vm.showThinkingDots));
  captionCard.dataset.cursor = vm.cursorStyle;
  captionCard.dataset.textMode = vm.textMode;
  captionBadgeLabel.textContent = vm.badgeLabel;

  const badge = vm.modelBadge;
  captionModel.dataset.kind = badge.kind;
  captionModel.textContent = badge.text;
  captionModel.hidden = badge.kind === 'none' || !badge.text;
  if (badge.ariaLabel) {
    captionModel.setAttribute('aria-label', badge.ariaLabel);
    captionModel.title = badge.text;
  } else {
    captionModel.removeAttribute('aria-label');
    captionModel.removeAttribute('title');
  }

  const streamChanged = vm.streamKey !== captionActiveStreamKey;
  captionActiveStreamKey = vm.streamKey;

  if (vm.textMode === 'placeholder' || vm.textMode === 'preview' || vm.textMode === 'feedback') {
    clearCaptionPopTimer();
    captionPopQueue.clear();
    setCaptionSettledText(vm.text);
    syncCaptionScroll({ instant: streamChanged });
  } else if (vm.textMode === 'stream') {
    const immediate = Boolean(vm.immediate || prefersReducedMotion);
    const diff = captionPopQueue.setTarget(vm.text, { reset: streamChanged, immediate });
    if (immediate) {
      clearCaptionPopTimer();
      const snap = captionPopQueue.snapshot();
      setCaptionSettledText(snap.displayedText, snap.displayed);
      syncCaptionScroll({ instant: true });
    } else {
      if (streamChanged) {
        clearCaptionPopTimer();
        clearCaptionDom();
      } else if (diff.truncated) {
        truncateCaptionDom(diff.prefixLength);
        syncCaptionScroll();
      }
      if (diff.pendingCount > 0 && !captionPopTimer) {
        runCaptionPopStep();
      }
    }
  } else {
    clearCaptionPopTimer();
    captionPopQueue.clear();
    clearCaptionDom();
  }

  scheduleCaptionHold(vm.holdRemainingMs);
  syncDictationAndCaptionSkip(vm);

  if (prevPausing !== captionWasPausingBlackout) {
    syncBlackoutState({ resetIdleOnResume: prevPausing && !captionWasPausingBlackout });
  }
}

function handleCaptionMessage(message) {
  const vm = captionController.applyMessage(message, {
    now: Date.now(),
    connected: isCaptionConnected(),
    pageVisible: document.visibilityState === 'visible',
    oledActive,
  });
  if (!vm) return;
  applyCaptionViewModel(vm, { clearDomWhenHidden: oledActive || document.visibilityState !== 'visible' });
}

function syncCaptionEnvironment({ clearDomWhenHidden = false } = {}) {
  const vm = captionController.setEnvironment({
    connected: isCaptionConnected(),
    pageVisible: document.visibilityState === 'visible',
    oledActive,
    now: Date.now(),
  });
  applyCaptionViewModel(vm, { clearDomWhenHidden });
}

function resetCaptionState() {
  clearCaptionPopTimer();
  clearCaptionHoldTimer();
  captionPopQueue.clear();
  const vm = captionController.reset();
  applyCaptionViewModel(vm, { clearDomWhenHidden: true });
}

if (typeof ResizeObserver === 'function') {
  const captionResizeObserver = new ResizeObserver(() => {
    syncCaptionScroll({ instant: true });
  });
  captionResizeObserver.observe(captionViewport);
} else {
  window.addEventListener('resize', () => syncCaptionScroll({ instant: true }));
}

function currentBlackoutState() {
  return deriveBlackoutState({
    phase,
    muted: Boolean(session?.muted),
    hasPairId: Boolean(id),
    visible: document.visibilityState === 'visible',
    autoEnabled: autoBlackoutEnabled,
    active: oledActive,
    captionActive: captionController.isPausingAutoBlackout(),
    screenActive: screenController.isPausingAutoBlackout(),
    needsAudioGesture: Boolean(session?.needsAudioGesture),
    needsWakeGesture: Boolean(wakeLockController.enabled && session?.needsWakeGesture),
    contextSuspended: Boolean(session?.context && session.context.state !== 'running'),
    micEnded: Boolean(session?.micEnded),
  });
}

function applyPixelShift() {
  const shift = computePixelShift(oledShiftStep, { seed: oledShiftSeed });
  oledHint.dataset.shiftX = String(shift.col);
  oledHint.dataset.shiftY = String(shift.row);
}

function clearIdleTimer() {
  clearTimeout(oledIdleTimer);
  oledIdleTimer = null;
}

function clearShiftTimer() {
  clearInterval(oledShiftTimer);
  oledShiftTimer = null;
}

function armIdleTimer({ reset = false } = {}) {
  const bs = currentBlackoutState();
  if (!bs.shouldAutoArm) {
    clearIdleTimer();
    return;
  }
  if (oledIdleTimer && !reset) return;
  clearIdleTimer();
  oledIdleTimer = setTimeout(() => {
    oledIdleTimer = null;
    const latest = currentBlackoutState();
    if (latest.shouldAutoArm) enterBlackout();
  }, OLED_IDLE_MS);
}

function enterBlackout() {
  const bs = currentBlackoutState();
  if (!bs.eligible || oledActive) return;
  screenController.stopWatch({ sendStop: true, exitPip: true });
  oledActive = true;
  void blackoutFullscreen.requestOnEnter();
  clearIdleTimer();
  resetMeter();

  oledOverlay.dataset.tone = bs.tone;
  oledStatus.textContent = bs.statusText;
  oledShiftSeed = Math.floor(Math.random() * (OLED_SHIFT_COLS * OLED_SHIFT_ROWS));
  oledShiftStep = 0;
  applyPixelShift();
  clearShiftTimer();
  oledShiftTimer = setInterval(() => {
    if (!oledActive) {
      clearShiftTimer();
      return;
    }
    oledShiftStep += 1;
    applyPixelShift();
  }, OLED_SHIFT_INTERVAL_MS);

  document.documentElement.classList.add('oled-blackout');
  backspaceRepeater.stop();
  clearMicroLongPress();
  setSettingsOpen(false);
  setKeyboardOpen(false);
  if (typeof setClipboardPanelOpen === 'function') setClipboardPanelOpen(false);
  if (typeof hideClipboardOfferBanner === 'function') hideClipboardOfferBanner();
  voiceGuide?.dismiss?.();
  remoteAppSwitch.cancel({ send: true });
  trackpad.forceReleaseDrag();
  applyThemeColor(true);
  oledOverlay.dataset.active = 'true';
  oledOverlay.setAttribute('aria-hidden', 'false');
  oledOverlay.tabIndex = 0;
  if (document.activeElement && document.activeElement !== oledOverlay) {
    document.activeElement.blur?.();
  }
  oledOverlay.focus?.({ preventScroll: true });
  syncCaptionEnvironment({ clearDomWhenHidden: true });
}

function exitBlackout({ resetIdle = false } = {}) {
  clearShiftTimer();
  const wasActive = oledActive;
  if (oledActive) {
    oledActive = false;
    document.documentElement.classList.remove('oled-blackout');
    applyThemeColor(false);
    oledOverlay.dataset.active = 'false';
    oledOverlay.setAttribute('aria-hidden', 'true');
    oledOverlay.tabIndex = -1;
    if (document.activeElement === oledOverlay) oledOverlay.blur?.();
    if (!session || session.muted) {
      resetMeter();
    } else {
      updateMeterStateText();
    }
  }
  if (wasActive || blackoutFullscreen.blackoutEnteredFullscreen) {
    void blackoutFullscreen.releaseOnExit();
  }
  if (wasActive) {
    syncCaptionEnvironment();
  }
  if (resetIdle) armIdleTimer({ reset: true });
  else if (!currentBlackoutState().shouldAutoArm) clearIdleTimer();
}

function syncBlackoutState({ resetIdleOnResume = false } = {}) {
  const bs = currentBlackoutState();
  oledOverlay.dataset.tone = bs.tone;
  oledStatus.textContent = bs.statusText;
  oledNowBtn.hidden = !bs.showManualButton;
  if (bs.shouldExit) {
    exitBlackout({ resetIdle: false });
    return;
  }
  if (bs.shouldAutoArm) {
    armIdleTimer({ reset: resetIdleOnResume });
  } else {
    clearIdleTimer();
  }
}

function applyDeviceTitle(deviceName = '') {
  document.title = formatPageTitle(deviceName);
  appleTitleMeta?.setAttribute('content', formatHomeScreenTitle(deviceName));
}

function syncTrackpadDpadUI() {
  if (trackpadEl) {
    trackpadEl.dataset.dpadEnabled = String(Boolean(cardinalDpadEnabled));
  }
  if (trackpadHintTextEl) {
    trackpadHintTextEl.textContent = cardinalDpadEnabled
      ? '轻点四边方向键 · 三指/双击拖拽 · 长按切应用 · 右缘单指滚动'
      : '轻点左键 · 三指/双击拖拽 · 长按切应用 · 右缘单指滚动';
  }
}

syncTrackpadDpadUI();

function formatProbeLabel(probe) {
  if (!probe || probe.status === 'unverified') return '已保存';
  if (probe.status === 'online') {
    return Number.isFinite(probe.latencyMs) && probe.latencyMs < 1000
      ? `在线 · ${probe.latencyMs}ms`
      : '在线';
  }
  return '未响应';
}

function createSavedHostBadge(probe) {
  const badge = document.createElement('span');
  badge.className = 'saved-host-status';
  badge.dataset.probe = probe?.status ?? 'unverified';
  const dot = document.createElement('span');
  dot.className = 'saved-host-status-dot';
  dot.setAttribute('aria-hidden', 'true');
  const label = document.createElement('span');
  label.textContent = formatProbeLabel(probe);
  badge.append(dot, label);
  return badge;
}

function refreshSavedHostProbes() {
  if (savedHostProbeAbort) {
    savedHostProbeAbort.abort();
    savedHostProbeAbort = null;
  }
  const hosts = readSavedHosts(safeLocalStorage());
  if (hosts.length === 0) return;
  const controller = typeof AbortController === 'function' ? new AbortController() : null;
  savedHostProbeAbort = controller;
  void probeSavedHosts(hosts, {
    pageProtocol: window.location?.protocol ?? 'https:',
    signal: controller?.signal ?? null,
    onProgress: result => {
      if (savedHostProbeAbort !== controller) return;
      savedHostProbeMap.set(result.id, result);
      if (!el('pair').hidden) {
        renderSavedHosts();
      }
      if (deviceSwitcherOpen) {
        renderDeviceSwitcher();
      }
    },
  });
}

function renderSavedHosts() {
  const rawHosts = readSavedHosts(safeLocalStorage());
  const hosts = sortSavedHostsWithProbe(rawHosts, savedHostProbeMap);
  savedHostsListEl.replaceChildren();
  savedHostsSection.hidden = hosts.length === 0;
  for (const item of hosts) {
    const row = document.createElement('div');
    row.className = 'saved-host-row';
    row.setAttribute('role', 'listitem');

    const connectBtn = document.createElement('button');
    connectBtn.type = 'button';
    connectBtn.className = 'saved-host-btn';
    connectBtn.dataset.id = item.id;

    const main = document.createElement('span');
    main.className = 'saved-host-main';

    const nameRow = document.createElement('span');
    nameRow.className = 'saved-host-name-row';

    const nameEl = document.createElement('span');
    nameEl.className = 'saved-host-name';
    nameEl.textContent = item.deviceName;
    nameRow.appendChild(nameEl);
    nameRow.appendChild(createSavedHostBadge(savedHostProbeMap.get(item.id)));
    main.appendChild(nameRow);

    if (item.ip && item.ip !== item.deviceName) {
      const ipEl = document.createElement('span');
      ipEl.className = 'saved-host-ip';
      ipEl.textContent = item.ip;
      main.appendChild(ipEl);
    }

    const actionEl = document.createElement('span');
    actionEl.className = 'saved-host-action';
    actionEl.textContent = '连接';

    connectBtn.append(main, actionEl);

    const removeBtn = document.createElement('button');
    removeBtn.type = 'button';
    removeBtn.className = 'saved-host-remove';
    removeBtn.dataset.removeId = item.id;
    removeBtn.setAttribute('aria-label', `移除 ${item.deviceName}`);
    removeBtn.textContent = '×';

    row.append(connectBtn, removeBtn);
    savedHostsListEl.appendChild(row);
  }
}

function createCheckmarkIcon() {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('class', 'device-switcher-check');
  svg.setAttribute('viewBox', '0 0 20 20');
  svg.setAttribute('width', '16');
  svg.setAttribute('height', '16');
  svg.setAttribute('fill', 'none');
  svg.setAttribute('stroke', 'currentColor');
  svg.setAttribute('stroke-width', '2.3');
  svg.setAttribute('stroke-linecap', 'round');
  svg.setAttribute('stroke-linejoin', 'round');
  svg.setAttribute('aria-hidden', 'true');
  const path = document.createElementNS('http://www.w3.org/2000/svg', 'path');
  path.setAttribute('d', 'm4.5 10.5 3.6 3.6 7.4-7.8');
  svg.appendChild(path);
  return svg;
}

function isLoopbackHostIP(ip) {
  const clean = String(ip ?? '').trim().toLowerCase();
  return clean === '127.0.0.1' || clean === 'localhost' || clean === '::1';
}

function populateDeviceSwitcherList(listEl, { includeCluster = false } = {}) {
  if (!listEl) return;
  listEl.replaceChildren();
  const hasCluster = includeCluster && shouldShowClusterBar(clusterState);
  if (hasCluster) {
    const sortedCluster = clusterState.hosts.slice().sort((a, b) => {
      if (a.online !== b.online) return a.online ? -1 : 1;
      return 0;
    });
    for (const host of sortedCluster) {
      const isCurrent = host.id === clusterState.activeHostId;
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'device-switcher-item';
      btn.setAttribute('role', 'option');
      btn.setAttribute('aria-selected', String(isCurrent));
      btn.dataset.clusterHostId = host.id;
      btn.dataset.current = String(isCurrent);
      btn.dataset.online = String(Boolean(host.online));

      const dot = document.createElement('span');
      dot.className = 'device-switcher-dot';
      dot.dataset.probe = host.online ? 'online' : 'offline';
      dot.setAttribute('aria-hidden', 'true');

      const info = document.createElement('span');
      info.className = 'device-switcher-item-info';

      const nameRow = document.createElement('span');
      nameRow.className = 'device-switcher-item-name-row';

      const title = document.createElement('span');
      title.className = 'device-switcher-item-name';
      title.textContent = host.name;
      nameRow.appendChild(title);

      const meta = document.createElement('span');
      meta.className = 'device-switcher-item-meta';
      meta.textContent = host.online ? (isCurrent ? '当前主机 · 在线' : '集群主机 · 在线') : '集群主机 · 离线';

      info.append(nameRow, meta);
      btn.append(dot, info);
      if (isCurrent) btn.appendChild(createCheckmarkIcon());
      listEl.appendChild(btn);
    }
  }

  const rawHosts = readSavedHosts(safeLocalStorage());
  const hosts = sortSavedHostsWithProbe(rawHosts, savedHostProbeMap, id || '');
  if (hasCluster && hosts.length > 0) {
    const sep = document.createElement('div');
    sep.className = 'device-switcher-sep';
    sep.setAttribute('role', 'separator');
    listEl.appendChild(sep);
  }
  for (const item of hosts) {
    const isCurrent = Boolean(id && item.id === id);
    const isConnectedCurrent = isCurrent && phase === 'connected';
    const probe = savedHostProbeMap.get(item.id);
    const probeState = isConnectedCurrent ? 'online' : (probe?.status ?? 'unverified');
    const isLocal = isLoopbackHostIP(item.ip);

    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'device-switcher-item';
    btn.setAttribute('role', 'option');
    btn.setAttribute('aria-selected', String(isCurrent));
    btn.dataset.id = item.id;
    btn.dataset.current = String(isCurrent);

    const dot = document.createElement('span');
    dot.className = 'device-switcher-dot';
    dot.dataset.probe = probeState;
    dot.setAttribute('aria-hidden', 'true');

    const info = document.createElement('span');
    info.className = 'device-switcher-item-info';

    const nameRow = document.createElement('span');
    nameRow.className = 'device-switcher-item-name-row';

    const title = document.createElement('span');
    title.className = 'device-switcher-item-name';
    title.textContent = item.deviceName;
    nameRow.appendChild(title);

    if (isLocal) {
      const badge = document.createElement('span');
      badge.className = 'device-switcher-badge';
      badge.textContent = '本机';
      nameRow.appendChild(badge);
    }

    const meta = document.createElement('span');
    meta.className = 'device-switcher-item-meta';
    const latencyLabel = probe?.status === 'online' && Number.isFinite(probe.latencyMs) && probe.latencyMs < 1000
      ? `${probe.latencyMs}ms`
      : '';
    const statusLabel = isConnectedCurrent
      ? (latencyLabel ? `已连接 · ${latencyLabel}` : '已连接')
      : formatProbeLabel(probe);
    const ipPart = item.ip && item.ip !== item.deviceName && !isLocal ? item.ip : '';
    meta.textContent = [statusLabel, ipPart].filter(Boolean).join(' · ');

    info.append(nameRow, meta);
    btn.append(dot, info);
    if (isCurrent) {
      btn.appendChild(createCheckmarkIcon());
    }
    listEl.appendChild(btn);
  }
  if (!hasCluster && hosts.length === 0) {
    const empty = document.createElement('p');
    empty.className = 'device-switcher-empty';
    empty.textContent = '暂无已保存的电脑';
    listEl.appendChild(empty);
  }
}

function renderDeviceSwitcher() {
  populateDeviceSwitcherList(deviceSwitcherListEl, { includeCluster: true });
  populateDeviceSwitcherList(preDeviceSwitcherListEl, { includeCluster: false });
}

function setDeviceSwitcherOpen(open) {
  const isRemoteActive = Boolean(id) && phase === 'connected';
  deviceSwitcherOpen = Boolean(open);
  if (deviceSwitcherEl) {
    deviceSwitcherEl.hidden = !(deviceSwitcherOpen && isRemoteActive);
  }
  if (preDeviceSwitcherEl) {
    preDeviceSwitcherEl.hidden = !(deviceSwitcherOpen && !isRemoteActive);
  }
  if (topbarDeviceBtn) {
    topbarDeviceBtn.setAttribute('aria-expanded', String(deviceSwitcherOpen && isRemoteActive));
  }
  if (statusPillBtn) {
    statusPillBtn.setAttribute('aria-expanded', String(deviceSwitcherOpen && !isRemoteActive));
  }
  if (deviceSwitcherOpen) {
    if (isRemoteActive) setKeyboardOpen(false);
    if (typeof setClipboardPanelOpen === 'function') setClipboardPanelOpen(false);
    renderDeviceSwitcher();
    refreshSavedHostProbes();
  }
}

function renderHostInfo() {
  const hostText = session?.peer?.hostText;
  renderConnectedHost(phase, hostText, el('mac-host'), el('oled-host'));
  const activeClusterHost = phase === 'connected' && shouldShowClusterBar(clusterState)
    ? getActiveClusterHost(clusterState)
    : null;
  const displayName = activeClusterHost?.name
    ? activeClusterHost.name
    : (phase === 'connected' && hostText)
      ? hostText.replace(/^已连接电脑：/, '')
      : '已连接电脑';
  topbarHostEl.textContent = displayName;
  if (topbarDeviceBtn) {
    const ariaText = phase === 'connected'
      ? `已连接：${displayName}，点击切换电脑`
      : '点击切换电脑';
    topbarDeviceBtn.setAttribute('aria-label', ariaText);
    topbarDeviceBtn.title = ariaText;
  }
  renderHostCompatBanner();
}

function renderVoiceGuide(snap = voiceGuide?.getSnapshot?.()) {
  if (!snap) return;
  if (voiceGuidePill) {
    voiceGuidePill.dataset.visible = String(Boolean(snap.visible));
    voiceGuidePill.setAttribute('aria-hidden', String(!snap.visible));
  }
  if (voiceGuideText && snap.text) {
    voiceGuideText.textContent = snap.text;
  }
  if (voiceMainBtn) {
    voiceMainBtn.dataset.guideSettled = String(Boolean(snap.settled));
  }
}

const voiceGuide = createVoiceGuideController({
  storage: safeLocalStorage(),
  lang: document.documentElement?.lang || 'zh',
  onChange: renderVoiceGuide,
});
renderVoiceGuide();

function render() {
  const vm = deriveViewModel({
    phase,
    muted: Boolean(session?.muted),
    hasConnectedOnce,
    needsAudioGesture: Boolean(session?.needsAudioGesture),
    needsWakeGesture: Boolean(session?.needsWakeGesture),
    keepAwakeEnabled: wakeLockController.enabled,
    wakeStatus: wakeLockController.status,
    hasPairId: Boolean(id),
    visible: document.visibilityState === 'visible',
    contextSuspended: Boolean(session?.context && session.context.state !== 'running'),
    micEnded: Boolean(session?.micEnded),
  });

  const isRemoteActive = Boolean(id) && phase === 'connected';
  document.documentElement.classList.toggle('remote-active', isRemoteActive);
  preConnectEl.hidden = isRemoteActive;
  const enteringRemote = isRemoteActive && remoteWorkspaceEl.hidden;
  remoteWorkspaceEl.hidden = !isRemoteActive;
  if (enteringRemote) syncPadSize();
  screenController.setConnected(isRemoteActive && session?.peer?.control?.readyState === 'open');
  if (!isRemoteActive) {
    setKeyboardOpen(false);
    voiceGuide.dismiss();
    remoteAppSwitch.cancel({ send: false });
    trackpad.forceReleaseDrag();
  } else if (composerMode === 'voice' && !oledActive && !voiceHoldActive && (lastCaptionVm?.phase ?? 'idle') === 'idle') {
    voiceGuide.maybeShowIntro({ eligible: true });
  }
  if (deviceSwitcherOpen) {
    setDeviceSwitcherOpen(true);
  }

  el('status-card').dataset.tone = vm.tone;
  el('status-label').textContent = vm.statusLabel;
  el('status').textContent = statusDetail;
  renderHostInfo();

  const connectBtn = el('connect');
  connectBtn.hidden = !vm.showPrimaryAction;
  connectBtn.disabled = vm.primaryDisabled;
  connectBtn.textContent = vm.primaryLabel;
  connectBtn.dataset.variant = vm.primaryVariant;

  el('live-controls').hidden = !vm.showLiveControls;
  el('cancel-connect').hidden = !(vm.showDisconnect && !vm.showLiveControls);
  oledNowBtn.hidden = !vm.showBlackoutButton;
  el('mute-label').textContent = vm.muteLabel;
  el('mute').setAttribute('aria-pressed', String(Boolean(session?.muted)));

  remoteTopbarEl.dataset.tone = session?.muted ? 'muted' : 'live';
  topbarMuteBtn.setAttribute('aria-pressed', String(Boolean(session?.muted)));
  topbarMuteBtn.title = vm.muteLabel;
  topbarMuteBtn.setAttribute('aria-label', vm.muteLabel);

  el('resume-gesture').hidden = !vm.showResumeBanner;
  el('resume-gesture-label').textContent = vm.resumeBannerLabel;
  remoteResumeBanner.hidden = !vm.showResumeBanner;
  syncDictationAndCaptionSkip();
  remoteResumeLabel.textContent = vm.resumeBannerLabel;

  const wakeEl = el('wake');
  wakeEl.textContent = vm.wakeLabel;
  wakeEl.dataset.wake = vm.wakeStatus;
  wakeAutoToggle.checked = wakeLockController.enabled;
  wakeRetryBtn.hidden = !vm.showWakeRetryButton;
  wakeRetryBtn.textContent = vm.wakeRetryLabel;
  wakeDisabledNote.textContent = vm.wakeDisabledNotice;
  wakeDisabledNote.hidden = !vm.showWakeDisabledNotice;

  updateMeterStateText();
  syncBlackoutState();
  if (typeof renderTouchBar === 'function') renderTouchBar();
}

function setStatus(nextPhase, detail) {
  phase = nextPhase;
  if (phase === 'room-busy') detail = '连接数已达上限，或电脑版本仅支持一台设备。请稍后重试';
  if (detail !== undefined) statusDetail = detail;
  render();
}

function onContextStateChange(current) {
  if (session !== current) return;
  const suspended = current.context?.state !== 'running';
  const needsAudio = suspended || Boolean(current.micEnded);
  if (current.needsAudioGesture !== needsAudio) {
    current.needsAudioGesture = needsAudio;
    if (needsAudio) resetMeter();
    render();
  }
}

function releaseWakeLock({ nextStatus } = {}) {
  wakeLockController.release({ nextStatus });
}

async function keepAwake({ fromGesture = false, resetRetries = false } = {}) {
  const current = session;
  if (!current || document.visibilityState !== 'visible') return;
  if (current.context && current.context.state !== 'running') {
    current.context.resume()
      .then(() => onContextStateChange(current))
      .catch(() => onContextStateChange(current));
  }
  await wakeLockController.request({ fromGesture, resetRetries });
}

async function listMics() {
  if (!media?.enumerateDevices) return;
  const select = el('device');
  const previous = select.value;
  const devices = (await media.enumerateDevices()).filter(
    device => device.kind === 'audioinput' && device.deviceId && device.deviceId !== 'default',
  );
  select.replaceChildren(
    new Option('手机自带 / 系统默认', ''),
    ...devices.map((device, index) => new Option(device.label || `外接麦克风 ${index + 1}`, device.deviceId)),
  );
  if (devices.some(device => device.deviceId === previous)) select.value = previous;
}

async function changeMic(current, prepare) {
  const version = ++current.micVersion;
  const device = el('device').value;
  const processed = !el('raw').checked;
  const stream = await media.getUserMedia({
    audio: {
      ...(device ? { deviceId: { exact: device } } : {}),
      echoCancellation: processed,
      noiseSuppression: processed,
      autoGainControl: processed,
    },
  });
  try {
    if (session === current && prepare) await prepare();
  } catch (error) {
    stream.getTracks().forEach(track => track.stop());
    throw error;
  }
  if (session !== current || current.micVersion !== version) {
    stream.getTracks().forEach(track => track.stop());
    return;
  }
  const source = current.context.createMediaStreamSource(stream);
  current.source?.disconnect();
  current.stream?.getTracks().forEach(track => track.stop());
  current.source = source;
  current.stream = stream;
  current.micEnded = false;
  source.connect(current.encoder);
  const [track] = stream.getAudioTracks();
  track.enabled = !current.muted;
  track.onended = () => {
    if (session !== current || current.stream !== stream) return;
    current.micEnded = true;
    resetMeter();
    if (document.visibilityState === 'visible') {
      current.needsAudioGesture = true;
      statusDetail = '当前麦克风已拔出或中断，可点上方按钮重新开启，或切换其他麦克风';
      render();
    }
  };
  onContextStateChange(current);
  void listMics().catch(() => {});
}

function signal(current, message) {
  if (current.ws?.readyState === WebSocket.OPEN) current.ws.send(JSON.stringify(message));
}

function liveDetailFor(current) {
  if (phase === 'connected') {
    return current.muted
      ? '已暂停收音，点击下方「恢复收音」继续把声音传给电脑'
      : '声音正通过同一 Wi-Fi 局域网实时传给电脑';
  }
  return current.muted
    ? '已暂停收音，同时正在等待电脑端开启「局域网手机麦」'
    : '手机麦已就绪，请在电脑端打开「局域网手机麦」';
}

function setMuted(current, muted) {
  if (!controlState.isController) return;
  current.preferredMuted = muted;
  syncMicrophone(current);
}

function syncMicrophone(current) {
  const muted = !controlState.isController || current.preferredMuted;
  current.muted = muted;
  for (const track of current.stream?.getAudioTracks() ?? []) track.enabled = !muted;
  current.encoder?.port.postMessage({ enabled: !muted });
  if (muted) resetMeter();
  if (controlState.isController && current.peer?.control.readyState === 'open') {
    current.peer.control.send(JSON.stringify({ type: 'mute-state', muted }));
  }
  if (phase === 'connected' || phase === 'waiting') {
    statusDetail = liveDetailFor(current);
  }
  render();
}

function getDeviceIdentity() {
  if (!deviceIdentityPromise) {
    deviceIdentityPromise = loadOrCreateDeviceIdentity({
      storage: safeLocalStorage(),
      cryptoObj: globalThis.crypto,
      userAgent: navigator.userAgent,
    });
  }
  return deviceIdentityPromise;
}

function clearChallengeWaiter(current) {
  if (!current?.challengeWaiter) return;
  const waiter = current.challengeWaiter;
  current.challengeWaiter = null;
  clearTimeout(waiter.timer);
  waiter.resolve('');
}

function requestChallenge(current, peer, timeoutMs = CHALLENGE_TIMEOUT_MS) {
  clearChallengeWaiter(current);
  if (session !== current || current.peer !== peer || current.ws?.readyState !== WebSocket.OPEN) {
    return Promise.resolve('');
  }
  const seq = (current.challengeSeq = (current.challengeSeq || 0) + 1);
  return new Promise(resolve => {
    const waiter = {
      peer,
      seq,
      resolve,
      timer: setTimeout(() => {
        if (current.challengeWaiter === waiter) {
          current.challengeWaiter = null;
          resolve('');
        }
      }, timeoutMs),
    };
    current.challengeWaiter = waiter;
    signal(current, { type: 'hello', seq });
  });
}

function refreshPeerHostInfo(current, peer) {
  if (session !== current || current.peer !== peer || !peer.hostInfo) return;
  const info = peer.hostInfo;
  const remoteIP = peer.selectedRemoteIP;
  peer.hostText = formatHostInfo(info, { remoteIP });
  const deviceName = extractDeviceName(info, { remoteIP });
  const resolvedIP = resolveConnectedHostIP(info, { remoteIP });
  if (deviceName) {
    applyDeviceTitle(deviceName);
    if (id) {
      upsertSavedHost(safeLocalStorage(), {
        id,
        hostName: info.hostName,
        ip: resolvedIP,
        localIPs: info.localIPs,
        computePort: info.computePort,
        deviceName,
        updatedAt: Date.now(),
      });
    }
  }
  renderHostInfo();
}

function attachIceRouteListener(current, peer) {
  const iceTransport = peer.pc?.sctp?.transport?.iceTransport;
  if (!iceTransport || peer.iceTransportBound === iceTransport || typeof iceTransport.addEventListener !== 'function') {
    return;
  }
  peer.iceTransportBound = iceTransport;
  iceTransport.addEventListener('selectedcandidatepairchange', () => {
    void probeSelectedRemoteIP(current, peer);
  });
}

async function probeSelectedRemoteIP(current, peer) {
  if (session !== current || current.peer !== peer || typeof peer.pc?.getStats !== 'function') return;
  attachIceRouteListener(current, peer);
  try {
    const report = await peer.pc.getStats();
    if (session !== current || current.peer !== peer) return;
    const nextIP = extractSelectedRemoteLanIP(report);
    if (nextIP !== peer.selectedRemoteIP) {
      peer.selectedRemoteIP = nextIP;
      refreshPeerHostInfo(current, peer);
    }
  } catch {
    // Ignore transient getStats failures.
  }
}

function closePeer(current) {
  clearChallengeWaiter(current);
  const peer = current.peer;
  current.peer = null;
  clearTimeout(peer?.timer);
  peer?.finishGathering?.();
  peer?.videoFallback?.dispose();
  peer?.pc.close();
  if (session === current || !session) {
    resetRemoteUiState();
    resetCaptionState();
  }
}

function healthy(current) {
  return isPeerHealthy(current.peer);
}

function retryPeer(current, peer, delay) {
  clearTimeout(peer.timer);
  peer.timer = setTimeout(() => {
    if (session !== current || current.peer !== peer || healthy(current)) return;
    closePeer(current);
    if (current.ws) current.ws.close();
    setStatus('waiting', '正在重试局域网直连，请确认手机和电脑连在同一个 Wi-Fi');
  }, delay);
}

async function prepareLocalOffer(current, peer) {
  const { pc } = peer;
  const offer = await pc.createOffer();
  if (current.peer !== peer) return false;
  const gathered = new Promise(resolve => {
    let coalesce;
    peer.finishGathering = () => {
      clearTimeout(deadline);
      clearTimeout(coalesce);
      resolve();
    };
    const deadline = setTimeout(peer.finishGathering, 600);
    pc.onicecandidate = ({ candidate }) => {
      if (current.peer !== peer || !allowCandidate(candidate?.candidate, true)) return;
      const message = { type: 'candidate', candidate: candidate.toJSON() };
      if (peer.offerSent) {
        signal(current, message);
        return;
      }
      peer.localCandidates.push(message);
      if (coalesce == null && / typ host\b/.test(candidate.candidate)) {
        coalesce = setTimeout(peer.finishGathering, 80);
      }
    };
  });
  await pc.setLocalDescription(offer);
  await gathered;
  return current.peer === peer;
}

function preparePeer(current, includeVideo = true) {
  const withVideo = Boolean(includeVideo) && current.includeVideo !== false;
  const pc = new RTCPeerConnection({ iceServers: [] });
  if (withVideo) {
    const videoTx = pc.addTransceiver('video', { direction: 'recvonly' });
    applyVideoCodecPreferences(videoTx);
  }
  const pcm = pc.createDataChannel('pcm16', { ordered: false, maxRetransmits: 0 });
  const control = pc.createDataChannel('control');
  const input = pc.createDataChannel('input', { ordered: false, maxRetransmits: 0 });
  const file = pc.createDataChannel('file');
  const peer = current.peer = {
    pc,
    pcm,
    captionInbox: createCaptionInbox(),
    control,
    input,
    file,
    pending: [],
    localCandidates: [],
    started: false,
    timer: null,
    inputBroken: false,
    videoStream: null,
    includeVideo: withVideo,
    videoFallback: null,
    offerSent: false,
    hostInfo: null,
    hostText: '',
    selectedRemoteIP: '',
    iceTransportBound: null,
  };
  peer.videoFallback = createVideoOfferFallbackGuard({
    includeVideo: withVideo,
    onFallback: () => {
      if (session !== current || current.peer !== peer) return;
      current.includeVideo = false;
      void startPeer(current, { includeVideo: false });
    },
  });
  pc.ontrack = event => {
    if (current.peer !== peer || event.track?.kind !== 'video') return;
    const stream = event.streams?.[0] || new MediaStream([event.track]);
    peer.videoStream = stream;
    bindScreenStream(stream);
    event.track.onunmute = () => {
      if (session?.peer !== peer) return;
      syncScreenCapabilities();
      if (screenController.isWatching()) {
        void screenVideo.play?.().catch(() => {});
      }
    };
  };
  pc.onconnectionstatechange = () => {
    if (current.peer !== peer) return;
    if (pc.connectionState === 'failed' || pc.connectionState === 'closed') {
      if (peer.videoFallback?.handleConnectionState(pc.connectionState)) {
        return;
      }
      setStatus('waiting', '局域网直连暂时波动，正在自动重试…');
      retryPeer(current, peer, 4000);
      return;
    }
    if (pc.connectionState === 'disconnected') {
      setStatus('waiting', '局域网直连暂时波动，正在自动重试…');
      retryPeer(current, peer, 4000);
      return;
    }
    if (healthy(current)) {
      hasConnectedOnce = true;
      phase = 'connected';
      statusDetail = liveDetailFor(current);
      render();
      if (wakeLockController.enabled) void keepAwake({ resetRetries: true });
      void probeSelectedRemoteIP(current, peer);
    }
  };
  pc.oniceconnectionstatechange = () => {
    if (current.peer !== peer) return;
    if (pc.iceConnectionState === 'connected' || pc.iceConnectionState === 'completed') {
      void probeSelectedRemoteIP(current, peer);
    }
  };
  function syncPeerCaption(message) {
    const latest = peer.captionInbox.take(controlState.isController, pcm.readyState, message);
    if (latest) handleCaptionMessage(latest);
  }
  pcm.onopen = () => {
    if (current.peer !== peer) return;
    peer.videoFallback?.markPcmOpened();
    if (peer.inputBroken) {
      retryPeer(current, peer, 1000);
      return;
    }
    hasConnectedOnce = true;
    phase = 'connected';
    statusDetail = liveDetailFor(current);
    render();
    syncPeerCaption();
    void checkWebUpdate();
    if (wakeLockController.enabled) void keepAwake({ resetRetries: true });
    void probeSelectedRemoteIP(current, peer);
  };
  pcm.onclose = () => {
    if (current.peer !== peer) return;
    peer.hostInfo = null;
    peer.hostText = '';
    peer.selectedRemoteIP = '';
    if (typeof remoteAppSwitch !== 'undefined' && remoteAppSwitch) remoteAppSwitch.cancel({ send: false });
    renderHostInfo();
    resetRemoteUiState();
    resetCaptionState();
    retryPeer(current, peer, 1000);
  };
  input.onclose = () => {
    if (current.peer !== peer) return;
    peer.inputBroken = true;
    inputCoalescer.clear();
    if (typeof remoteAppSwitch !== 'undefined' && remoteAppSwitch) remoteAppSwitch.cancel({ send: true });
    trackpad.forceReleaseDrag();
    if (pcm.readyState === 'open') {
      retryPeer(current, peer, 1000);
    }
  };
  control.onopen = () => {
    if (current.peer !== peer) return;
    syncMicrophone(current);
    screenController.setConnected(Boolean(id && phase === 'connected'));
    if (controlState.isController && typeof inputMirrorController !== 'undefined' && inputMirrorController) {
      sendControlRaw(buildInputMirrorRequest());
    }
    void probeSelectedRemoteIP(current, peer);
  };
  control.onclose = () => {
    if (current.peer !== peer) return;
    peer.inputBroken = true;
    if (typeof stopModifierTimers === 'function') stopModifierTimers();
    modifierController.clearAll();
    renderModifiers();
    if (typeof remoteAppSwitch !== 'undefined' && remoteAppSwitch) remoteAppSwitch.cancel({ send: false });
    retryPeer(current, peer, 1000);
  };
  control.onmessage = ({ data }) => {
    if (current.peer !== peer || pcm.readyState === 'closed' || pcm.readyState === 'closing') return;
    try {
      const message = JSON.parse(data);
      const update = handleControlMessage(controlState, message, performance.now());
      if (update) {
        applyControlState(current, update);
        syncPeerCaption();
        return;
      }
      if (message.type === 'mute' && typeof message.muted === 'boolean') setMuted(current, message.muted);
      if (message.type === 'host-info' && (pcm.readyState === 'connecting' || pcm.readyState === 'open')) {
        peer.hostInfo = message;
        const hostScreen = extractHostScreen(message);
        if (hostScreen) {
          trackpad.setHostScreen(hostScreen);
        }
        refreshPeerHostInfo(current, peer);
        renderHostCompatBanner();
        void probeSelectedRemoteIP(current, peer);
      }
      const nextClusterState = parseClusterStateMessage(message);
      if (nextClusterState) {
        clusterState = nextClusterState;
        renderClusterBar();
        applyClusterHostScreen(getActiveClusterHost(clusterState));
        renderHostInfo();
      }
      const clusterSwitch = parseClusterSwitchMessage(message);
      if (clusterSwitch) {
        clusterState = {
          ...clusterState,
          activeHostId: clusterSwitch.toHostId,
        };
        renderClusterBar();
        const targetHost = getActiveClusterHost(clusterState);
        applyClusterHostScreen(targetHost);
        haptics.hostSwitch();
        flashTrackpadHostEnter(clusterSwitch.edge);
        const arrow = HOST_ENTER_ARROWS[clusterSwitch.edge] ?? '';
        showTrackpadHud(`${arrow}已切至 ${targetHost?.name || clusterSwitch.toHostId}`);
        renderHostInfo();
      }
      if (message.type === 'caption') {
        syncPeerCaption(message);
      }
      if (pcm.readyState === 'connecting' || pcm.readyState === 'open') {
        screenController.handleScreenState(message);
        const screenErr = screenController.handleRemoteError(message);
        if (screenErr && !screenController.isWatching() && screenErr.notice) {
          showTrackpadHud(screenErr.notice);
        }
      }
      if (message.type === 'app-switch-state' && typeof remoteAppSwitch !== 'undefined' && remoteAppSwitch) {
        remoteAppSwitch.handleStateMessage(message);
      }
      const nextModifiersState = parseModifiersStateMessage(message);
      if (nextModifiersState) {
        const changed = modifierController.reconcile(nextModifiersState.modifiers);
        if (changed) {
          renderModifiers();
        }
        if (typeof syncModifierLeaseTimers === 'function') {
          syncModifierLeaseTimers({ resetIdle: changed });
        }
      }
      const nextRemoteState = parseRemoteStateMessage(message);
      if (nextRemoteState) {
        const threeFingerDrag = typeof message.threeFingerDrag === 'boolean'
          ? message.threeFingerDrag
          : (typeof nextRemoteState.threeFingerDrag === 'boolean' ? nextRemoteState.threeFingerDrag : true);
        const doubleTapDrag = typeof message.doubleTapDrag === 'boolean'
          ? message.doubleTapDrag
          : (typeof nextRemoteState.doubleTapDrag === 'boolean' ? nextRemoteState.doubleTapDrag : true);
        remoteState = {
          enabled: nextRemoteState.enabled,
          accessibility: nextRemoteState.accessibility,
          appSwitcher: Boolean(nextRemoteState.appSwitcher),
          threeFingerDrag,
          doubleTapDrag,
        };
        trackpad.setDragOptions?.({ threeFingerDrag, doubleTapDrag });
        remoteErrorCode = null;
        if (!remoteState.enabled || !remoteState.accessibility) {
          if (typeof remoteAppSwitch !== 'undefined' && remoteAppSwitch) remoteAppSwitch.cancel({ send: true });
          trackpad.forceReleaseDrag();
        } else if (!remoteState.appSwitcher && typeof remoteAppSwitch !== 'undefined' && remoteAppSwitch?.isActive?.()) {
          remoteAppSwitch.cancel({ send: true });
        }
        screenController.setRemoteEnabled(nextRemoteState.enabled);
        if (!nextRemoteState.enabled) {
          stopScreenStatsTimer();
          screenVideo.pause?.();
          if (screenVideo.srcObject) {
            screenVideo.srcObject = null;
          }
          void exitPipSafe(screenVideo, document);
          void exitVideoFullscreenSafe(screenVideo, document);
          syncScreenCapabilities();
        }
        renderRemoteBanner();
      }
      const remoteError = parseRemoteErrorMessage(message);
      if (remoteError) {
        remoteErrorCode = remoteError.code;
        trackpad.forceReleaseDrag();
        renderRemoteBanner();
      }
      const nextApps = parseAppsMessage(message);
      if (nextApps) {
        remoteApps = nextApps;
        renderAppsBar();
      }
      if (message.type === 'touchbar-state' && typeof touchBarController !== 'undefined' && touchBarController) {
        touchBarController.applyState(message);
      }
      if (message.type === 'input-mirror-state' && typeof inputMirrorController !== 'undefined' && inputMirrorController) {
        inputMirrorController.applyRemoteState(message);
      }
      if (message.type === 'ime-candidates' && typeof builtinKeyboardController !== 'undefined' && builtinKeyboardController) {
        builtinKeyboardController.receiveCandidates(message);
      }
      if (
        (message.type === 'clipboard-sync' || message.type === 'clipboard-offer' || message.type === 'clipboard-history')
        && typeof handleClipboardControlMessage === 'function'
      ) {
        void handleClipboardControlMessage(message);
      }
    } catch { /* Ignore malformed control messages. */ }
  };
  peer.localReady = prepareLocalOffer(current, peer).catch(() => false);
  return peer;
}

async function startPeer(current, { includeVideo = true } = {}) {
  if (current.peer?.started) closePeer(current);
  const peer = current.peer ?? preparePeer(current, includeVideo);
  peer.started = true;
  setStatus('waiting', '已发现电脑，正在建立局域网直连…');
  retryPeer(current, peer, Math.max(12000, CHALLENGE_TIMEOUT_MS + 4000));
  const identity = await getDeviceIdentity();
  if (session !== current || current.peer !== peer) return;
  const [localReady, challenge] = await Promise.all([
    peer.localReady,
    identity.supportsSigning ? requestChallenge(current, peer) : '',
  ]);
  if (session !== current || current.peer !== peer) return;
  if (!localReady || (identity.supportsSigning && !challenge)) {
    setStatus('waiting', '等待电脑响应超时，正在重试连接…');
    retryPeer(current, peer, 1000);
    return;
  }
  const filteredSdp = lanSDP(peer.pc.localDescription.sdp, true);
  const offerMessage = await buildOfferMessage({ sdp: filteredSdp, identity, challenge });
  if (session !== current || current.peer !== peer || current.ws?.readyState !== WebSocket.OPEN) return;
  signal(current, offerMessage);
  peer.offerSent = true;
  for (const message of peer.localCandidates.splice(0)) signal(current, message);
  retryPeer(current, peer, 12000);
  peer.videoFallback.armOfferTimeout();
}

async function onSignal(current, message) {
  if (message.type === 'ready') return startPeer(current, { includeVideo: current.includeVideo !== false });
  if ((message.type === 'control' && message.action === 'reset') || (message.type === 'left' && !healthy(current))) {
    closePeer(current);
    phase = 'waiting';
    statusDetail = liveDetailFor(current);
    render();
    return;
  }
  const peer = current.peer;
  if (!peer) return;
  if (message.type === 'answer' && peer.offerSent && peer.pc.signalingState === 'have-local-offer') {
    peer.videoFallback?.markAnswerReceived();
    await peer.pc.setRemoteDescription({ type: 'answer', sdp: lanSDP(message.sdp) });
    for (const candidate of peer.pending.splice(0)) await peer.pc.addIceCandidate(candidate).catch(() => {});
  } else if (message.type === 'candidate' && allowCandidate(message.candidate?.candidate)) {
    if (peer.pc.remoteDescription) await peer.pc.addIceCandidate(message.candidate).catch(() => {});
    else if (peer.pending.length < 256) peer.pending.push(message.candidate);
  }
}

function openSocket(current) {
  if (session !== current || current.ws) return;
  const resume = healthy(current);
  if (!resume) closePeer(current);
  const url = new URL(`/api/room/${current.room}/ws?role=sender`, location.href);
  url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
  if (resume) url.searchParams.set('resume', '1');
  const ws = current.ws = new WebSocket(url, [signalProtocol, current.id]);
  if (!resume) preparePeer(current);
  const openTimeout = setTimeout(() => ws.close(), 10000);
  let keepalive;
  let lastSignal;
  let wsOpened = false;
  ws.onopen = () => {
    clearTimeout(openTimeout);
    if (session !== current) { ws.close(); return; }
    wsOpened = true;
    current.preOpenFailures = 0;
    current.accessAction = '';
    hasConnectedOnce = true;
    current.retry = 1000;
    lastSignal = Date.now();
    keepalive = setInterval(() => {
      if (Date.now() - lastSignal > 45000) ws.close();
      else signal(current, { type: 'keepalive' });
    }, 15000);
    if (!resume) {
      phase = 'waiting';
      statusDetail = liveDetailFor(current);
      render();
    }
    if (wakeLockController.enabled && !wakeLockController.active) {
      void keepAwake({ resetRetries: true });
    }
  };
  let messages = Promise.resolve();
  ws.onmessage = ({ data }) => {
    lastSignal = Date.now();
    let parsed;
    try {
      parsed = JSON.parse(data);
    } catch {
      return;
    }
    if (session !== current || current.ws !== ws) return;
    const accessMsg = parseAccessMessage(parsed);
    if (accessMsg) {
      current.accessAction = accessMsg.action;
      const stopState = accessStateFor(accessMsg.action);
      stop({ reset: false });
      setStatus(stopState.phase, stopState.detail);
      return;
    }
    const challenge = parseChallengeMessage(parsed);
    if (challenge) {
      const waiter = current.challengeWaiter;
      const challengeSeq = parseChallengeSeq(parsed);
      if (waiter && (challengeSeq == null || challengeSeq === waiter.seq)) {
        current.challengeWaiter = null;
        clearTimeout(waiter.timer);
        waiter.resolve(challenge);
      }
      return;
    }
    messages = messages.then(() => {
      if (session !== current || current.ws !== ws) return;
      const handling = onSignal(current, parsed);
      if (parsed.type === 'ready') void handling.catch(() => {});
      else return handling;
    }).catch(() => {});
  };
  ws.onclose = ({ code, reason }) => {
    clearTimeout(openTimeout);
    clearInterval(keepalive);
    clearChallengeWaiter(current);
    if (session !== current || current.ws !== ws) return;
    current.ws = null;
    const immediate = classifySocketClose({
      code,
      reason,
      opened: wsOpened,
      accessAction: current.accessAction,
    });
    if (immediate.stop) {
      stop({ reset: false });
      setStatus(immediate.phase, immediate.detail);
      return;
    }
    if (!wsOpened) {
      current.preOpenFailures = (current.preOpenFailures ?? 0) + 1;
      if (current.preOpenFailures >= 2 && typeof fetch === 'function') {
        void fetch('/api/health', { cache: 'no-store' })
          .then(res => res.ok)
          .catch(() => false)
          .then(healthOk => {
            if (session !== current || current.ws) return;
            const decision = classifySocketClose({
              code,
              reason,
              opened: false,
              accessAction: current.accessAction,
              consecutivePreOpenFailures: current.preOpenFailures,
              healthOk,
            });
            if (decision.stop) {
              stop({ reset: false });
              setStatus(decision.phase, decision.detail);
              return;
            }
            if (!healthy(current)) {
              setStatus('waiting', '网络短暂波动，正在自动恢复连接…');
            }
            current.timer = setTimeout(() => openSocket(current), current.retry);
            current.retry = Math.min(2 * current.retry, 10000);
          });
        return;
      }
    }
    if (!healthy(current)) {
      setStatus('waiting', '网络短暂波动，正在自动恢复连接…');
    }
    current.timer = setTimeout(() => openSocket(current), current.retry);
    current.retry = Math.min(2 * current.retry, 10000);
  };
}

function stop({ reset = false, clearDraft = reset } = {}) {
  const current = session;
  if (typeof remoteAppSwitch !== 'undefined' && remoteAppSwitch?.isActive?.()) {
    remoteAppSwitch.cancel({ send: true });
  }
  if (current && screenController.isWatching()) {
    screenController.stopWatch({ sendStop: true, exitPip: true });
  }
  session = null;
  renderHostInfo();
  if (current) {
    if (reset) signal(current, { type: 'control', action: 'reset' });
    clearTimeout(current.timer);
    current.ws?.close();
    closePeer(current);
    current.stream?.getTracks().forEach(track => track.stop());
    current.context?.close().catch(() => {});
  }
  releaseWakeLock();
  exitBlackout({ resetIdle: false });
  clearIdleTimer();
  setSettingsOpen(false);
  if (clearDraft) {
    if (typeof savedFallbackDraft !== 'undefined') savedFallbackDraft = null;
    kbdInput.value = '';
    if (typeof syncComposer === 'function') syncComposer();
  }
  setKeyboardOpen(false);
  resetRemoteUiState();
  resetCaptionState();
  resetMeter();
}

function errorMessageFor(error) {
  switch (error?.name) {
    case 'NotAllowedError':
    case 'PermissionDeniedError':
      return '未获得麦克风权限，请在浏览器设置中允许访问麦克风后重试';
    case 'NotFoundError':
    case 'DevicesNotFoundError':
    case 'OverconstrainedError':
      return '未找到所选麦克风，请确认设备已插好或切回「手机自带 / 系统默认」';
    case 'NotReadableError':
    case 'TrackStartError':
      return '麦克风正被其他应用占用，请关闭占用应用后再试';
    default:
      return '无法打开麦克风，请检查浏览器权限或切换麦克风来源';
  }
}

async function start({ auto = false, switchingDevice = false } = {}) {
  if (!id) return;
  stop({ reset: true, clearDraft: switchingDevice });
  void checkWebUpdate();
  manualDisconnect = false;
  const current = session = {
    id,
    micVersion: 0,
    muted: false,
    preferredMuted: false,
    retry: 1000,
    needsAudioGesture: false,
    needsWakeGesture: false,
    micEnded: false,
    auto,
    includeVideo: true,
    preOpenFailures: 0,
    accessAction: '',
    challengeWaiter: null,
    challengeSeq: 0,
  };
  setStatus('connecting', '正在开启手机麦克风…');

  if (!media?.getUserMedia) {
    stop({ reset: false });
    setStatus('disconnected', '当前浏览器无法调用麦克风，请使用 HTTPS 链接在 Safari 或 Chrome 中打开');
    return;
  }

  const AudioContextClass = window.AudioContext || window.webkitAudioContext;
  if (!AudioContextClass) {
    stop({ reset: false });
    setStatus('disconnected', '当前浏览器不支持音频采集，请更新浏览器后再试');
    return;
  }

  try {
    current.context = new AudioContextClass();
    current.context.addEventListener('statechange', () => onContextStateChange(current));
    if (current.context.state !== 'running') {
      current.context.resume()
        .then(() => onContextStateChange(current))
        .catch(() => onContextStateChange(current));
    }
    void keepAwake({ fromGesture: !auto, resetRetries: true });
    await changeMic(current, async () => {
      if (!current.context.audioWorklet) throw new Error('AudioWorklet unavailable');
      await current.context.audioWorklet.addModule('/pcm-worklet.js');
      if (session !== current) return;
      current.encoder = new AudioWorkletNode(current.context, 'pcm16');
      current.encoder.port.onmessage = ({ data }) => {
        if (session !== current) return;
        const pcm = current.peer?.pcm;
        if (controlState.isController && !current.muted && pcm?.readyState === 'open' && pcm.bufferedAmount < FRAME_BYTES * 8) {
          pcm.send(data);
        }
        updateMeterFromFrame(current, data);
      };
      const silent = current.context.createGain();
      silent.gain.value = 0;
      current.encoder.connect(silent).connect(current.context.destination);
    });
    if (session !== current) return;
    current.room = await roomFor(current.id);
    if (session !== current) return;
    if (current.context.state !== 'running') current.needsAudioGesture = true;
    setMuted(current, false);
    statusDetail = '麦克风已开启，正在连接电脑…';
    render();
    openSocket(current);
  } catch (error) {
    if (session !== current) return;
    stop({ reset: false });
    if (auto) {
      setStatus(
        'gesture',
        wakeLockController.enabled
          ? '手机浏览器需要你轻点一下，才能启用麦克风并激活屏幕常亮'
          : '手机浏览器需要你轻点一下，才能启用麦克风',
      );
    } else {
      setStatus('disconnected', errorMessageFor(error));
    }
  }
}

async function resumeFromGesture() {
  const current = session;
  if (!current) {
    void start({ auto: false });
    return;
  }
  const resumePromise = current.context?.state !== 'running'
    ? current.context.resume().catch(() => {})
    : Promise.resolve();
  void keepAwake({ fromGesture: true, resetRetries: true });
  const liveTrack = current.stream?.getAudioTracks().some(track => track.readyState === 'live');
  if (current.micEnded || !liveTrack) {
    try {
      await changeMic(current);
      if (session === current && (phase === 'connected' || phase === 'waiting')) {
        statusDetail = liveDetailFor(current);
      }
    } catch (error) {
      if (session === current) statusDetail = errorMessageFor(error);
    }
  }
  await resumePromise;
  if (session !== current) return;
  onContextStateChange(current);
  if (current.room && !current.ws) {
    clearTimeout(current.timer);
    current.retry = 1000;
    openSocket(current);
  }
  render();
}

function handleDisconnect() {
  manualDisconnect = true;
  stop({ reset: true, clearDraft: false });
  setStatus(
    'disconnected',
    hasConnectedOnce
      ? '已断开连接，需要时点下方「重新连接」即可恢复'
      : '已取消连接，需要时点下方「连接麦克风」即可开始',
  );
}

function showPage({ autoConnect = true } = {}) {
  id = readCode();
  el('pair').hidden = Boolean(id);
  el('send').hidden = !id;
  if (id) {
    if (location.pathname !== '/m' || location.search !== '' || location.hash !== `#${id}`) {
      history.replaceState(null, '', `/m#${id}`);
    }
    const saved = readSavedHosts(safeLocalStorage()).find(entry => entry.id === id) ?? null;
    applyDeviceTitle(saved?.deviceName ?? '');
    if (autoConnect) {
      void start({ auto: true });
    } else {
      render();
    }
  } else {
    applyDeviceTitle('');
    renderSavedHosts();
    refreshSavedHostProbes();
    render();
  }
}

function returnToPairingPage() {
  setDeviceSwitcherOpen(false);
  stop({ reset: true });
  hasConnectedOnce = false;
  manualDisconnect = true;
  history.replaceState(null, '', '/m');
  showPage({ autoConnect: false });
}

function enterPairingSession(targetId) {
  const switchingDevice = targetId !== id;
  hasConnectedOnce = false;
  manualDisconnect = false;
  history.replaceState(null, '', `/m#${targetId}`);
  showPage({ autoConnect: false });
  void start({ auto: false, switchingDevice });
}

savedHostsListEl.addEventListener('click', event => {
  const removeBtn = event.target.closest('[data-remove-id]');
  if (removeBtn) {
    removeSavedHost(safeLocalStorage(), removeBtn.dataset.removeId ?? '');
    renderSavedHosts();
    return;
  }
  const connectBtn = event.target.closest('.saved-host-btn');
  if (!connectBtn) return;
  const targetId = parsePairingInput(connectBtn.dataset.id ?? '');
  if (!targetId) return;
  enterPairingSession(targetId);
});

el('pair-form').addEventListener('submit', event => {
  event.preventDefault();
  const parsed = parsePairingInput(el('code').value);
  const errorEl = el('pair-error');
  if (!parsed) {
    errorEl.textContent = '连接链接无效，请从电脑的 Mypeless 重新复制完整链接或直接扫码';
    errorEl.hidden = false;
    el('code').focus();
    return;
  }
  errorEl.hidden = true;
  el('code').value = '';
  enterPairingSession(parsed);
});

el('code').addEventListener('input', () => {
  el('pair-error').hidden = true;
});

el('connect').addEventListener('click', () => void start({ auto: false }));
el('resume-gesture').addEventListener('click', () => void resumeFromGesture());
remoteResumeBanner.addEventListener('click', () => void resumeFromGesture());
el('disconnect').addEventListener('click', handleDisconnect);
el('cancel-connect').addEventListener('click', handleDisconnect);
if (drawerReloadBtn) {
  drawerReloadBtn.addEventListener('click', () => {
    window.location.reload();
  });
}
if (webUpdateReloadBtn) {
  webUpdateReloadBtn.addEventListener('click', () => {
    haptics.selectionTick();
    window.location.reload();
  });
}
if (webUpdateDismissBtn) {
  webUpdateDismissBtn.addEventListener('click', () => {
    webUpdateDismissedVersion = remoteHealth.version;
    renderWebUpdateBanner();
  });
}
if (hostCompatDismissBtn) {
  hostCompatDismissBtn.addEventListener('click', () => {
    dismissedHostCompatKey = hostCompatBanner?.dataset.key ?? '';
    renderHostCompatBanner();
  });
}
drawerDisconnectBtn.addEventListener('click', () => {
  setSettingsOpen(false);
  handleDisconnect();
});
el('mute').addEventListener('click', () => {
  if (session) setMuted(session, !session.muted);
});
topbarMuteBtn.addEventListener('click', () => {
  if (session && requireControl()) setMuted(session, !session.muted);
});

function toggleRemoteScreenWatch() {
  const result = screenController.toggleWatch();
  if (!result.ok) {
    if (result.notice) showTrackpadHud(result.notice);
    return false;
  }
  if (result.started) {
    screenStatsSampler.reset();
    const stream = session?.peer?.videoStream;
    if (stream) bindScreenStream(stream);
    void screenVideo.play?.().catch(() => {});
  }
  return true;
}

topbarScreenBtn.addEventListener('click', () => {
  toggleRemoteScreenWatch();
});

screenZoomBtn.addEventListener('click', () => {
  const next = screenController.cycleZoom();
  showTrackpadHud(`缩放 ${formatScreenZoomLabel(next)}`);
});

screenZoomResetBtn.addEventListener('click', () => {
  screenController.resetZoom();
  showTrackpadHud('已重置 1×');
});

screenPipBtn.addEventListener('click', () => {
  if (!screenController.isWatching()) return;
  screenController.beginPipTransition();
  void requestPipSafe(screenVideo, document).then(res => {
    if (res.entered || isVideoInPip(screenVideo, document)) {
      screenController.handlePipChange(true);
      syncScreenStageAspect(true);
      return;
    }
    showTrackpadHud('当前暂不支持画中画，可尝试全屏观看');
  });
});

screenFullscreenBtn.addEventListener('click', () => {
  setKeyboardOpen(false);
  void requestVideoFullscreenSafe(screenStage, screenVideo, document);
});

screenStage.addEventListener('wheel', event => {
  if (!screenController.isWatching()) return;
  if (event.target?.closest?.('.screen-actions')) return;
  event.preventDefault();
  const direction = event.deltaY < 0 ? 1 : -1;
  applyScreenZoomStep(direction);
});

screenStage.addEventListener('keydown', event => {
  if (!screenController.isWatching()) return;
  if (event.target?.closest?.('button, a, input, select, textarea')) return;
  if (event.key === 'Escape' && screenController.getViewModel().zoomed) {
    screenController.resetZoom();
    showTrackpadHud('已重置 1×');
    event.preventDefault();
    return;
  }
  const zoomKeys = new Set(['+', '=', 'Add', 'ArrowUp']);
  const unzoomKeys = new Set(['-', '_', 'Subtract', 'ArrowDown']);
  if (zoomKeys.has(event.key)) {
    applyScreenZoomStep(1);
    event.preventDefault();
  } else if (unzoomKeys.has(event.key)) {
    applyScreenZoomStep(-1);
    event.preventDefault();
  }
});

screenStage.addEventListener('pointerdown', event => {
  if (!screenController.isWatching()) return;
  if (event.target?.closest?.('.screen-actions')) return;
  screenPointers.set(event.pointerId ?? 0, { x: event.clientX, y: event.clientY });
  if (screenPointers.size === 2) {
    screenPinchStartDistance = screenPointerDistance();
    screenPinchStartZoom = screenController.getViewModel().zoomPercent / 100;
  }
  try {
    screenStage.setPointerCapture?.(event.pointerId);
  } catch {
    // Synthetic pointer events may not support capture.
  }
});

screenStage.addEventListener('pointermove', event => {
  if (!screenPointers.has(event.pointerId ?? 0)) return;
  if (event.target?.closest?.('.screen-actions')) return;
  screenPointers.set(event.pointerId ?? 0, { x: event.clientX, y: event.clientY });
  if (screenPointers.size !== 2 || !screenPinchStartDistance) return;
  event.preventDefault();
  applyScreenPinchZoom(screenPointerDistance(), screenPinchStartDistance, screenPinchStartZoom);
});

screenStage.addEventListener('pointerup', event => {
  screenPointers.delete(event.pointerId ?? 0);
  if (screenPointers.size < 2) screenPinchStartDistance = 0;
});

screenStage.addEventListener('pointercancel', event => {
  screenPointers.delete(event.pointerId ?? 0);
  if (screenPointers.size < 2) screenPinchStartDistance = 0;
});

screenCloseBtn.addEventListener('click', () => {
  screenController.stopWatch({ sendStop: true, exitPip: true });
});

screenRetryBtn.addEventListener('click', () => {
  if (screenController.retry()) {
    screenStatsSampler.reset();
    const stream = session?.peer?.videoStream;
    if (stream) bindScreenStream(stream);
    syncScreenStageAspect(true);
    void screenVideo.play?.().catch(() => {});
  }
});

for (const evName of ['loadedmetadata', 'loadeddata', 'playing', 'resize']) {
  screenVideo.addEventListener(evName, () => {
    syncScreenCapabilities();
    syncScreenStageAspect(true);
    if (screenVideo.readyState >= 2 || screenVideo.videoWidth > 0) {
      screenController.handleVideoFrameReady();
    }
  });
}

screenVideo.addEventListener('enterpictureinpicture', () => {
  screenController.handlePipChange(true);
  syncScreenStageAspect(true);
});

screenVideo.addEventListener('leavepictureinpicture', () => {
  const visible = document.visibilityState === 'visible';
  screenController.handlePipChange(false, { pageVisible: visible });
  syncScreenStageAspect(true);
  if (visible && screenController.isWatching()) {
    void screenVideo.play?.().catch(() => {});
  }
});

screenVideo.addEventListener('webkitpresentationmodechanged', () => {
  const inPip = isVideoInPip(screenVideo, document);
  const visible = document.visibilityState === 'visible';
  screenController.handlePipChange(inPip, { pageVisible: visible });
  syncScreenStageAspect(true);
  if (!inPip && visible && screenController.isWatching()) {
    void screenVideo.play?.().catch(() => {});
  }
});

if (typeof screenVideo.requestVideoFrameCallback === 'function') {
  const syncVideoSizeOnFrame = () => {
    if (screenVideo.videoWidth > 0 && screenVideo.videoHeight > 0) {
      const changed = screenVideo.videoWidth !== screenLastVideoSize.width
        || screenVideo.videoHeight !== screenLastVideoSize.height;
      if (changed) syncScreenStageAspect();
    }
    screenVideo.requestVideoFrameCallback(syncVideoSizeOnFrame);
  };
  screenVideo.requestVideoFrameCallback(syncVideoSizeOnFrame);
}

screenVideo.addEventListener('webkitendfullscreen', () => {
  if (screenController.isWatching() && document.visibilityState === 'visible') {
    screenController.requestKeyframe();
  }
});

syncScreenCapabilities();

settingsOpenBtn.addEventListener('click', () => setSettingsOpen(true));
preSettingsOpenBtn.addEventListener('click', () => setSettingsOpen(true));
settingsCloseBtn.addEventListener('click', () => setSettingsOpen(false));
settingsBackdrop.addEventListener('click', () => setSettingsOpen(false));

naturalScrollToggle.addEventListener('change', () => {
  naturalScrollEnabled = naturalScrollToggle.checked;
  writeNaturalScrollPref(safeLocalStorage(), naturalScrollEnabled);
  trackpad.setNaturalScroll(naturalScrollEnabled);
});

if (cardinalDpadToggle) {
  cardinalDpadToggle.addEventListener('change', () => {
    cardinalDpadEnabled = cardinalDpadToggle.checked;
    writeCardinalDpadPref(safeLocalStorage(), cardinalDpadEnabled);
    trackpad.setCardinalDpadEnabled(cardinalDpadEnabled);
    syncTrackpadDpadUI();
    if (cardinalDpadEnabled) {
      haptics.selectionTick();
    }
  });
}

if (preferSystemKeyboardToggle) {
  preferSystemKeyboardToggle.addEventListener('change', () => {
    preferSystemKeyboard = preferSystemKeyboardToggle.checked;
    writePreferSystemKeyboardPref(safeLocalStorage(), preferSystemKeyboard);
    haptics.selectionTick();
  });
}

if (kbdSourceToggleBtn) {
  kbdSourceToggleBtn.addEventListener('click', () => {
    haptics.selectionTick();
    switchKeyboardSource(keyboardSource === 'builtin' ? 'system' : 'builtin');
  });
}

function handleDeviceSwitcherListClick(event) {
  const itemBtn = event.target.closest('.device-switcher-item');
  if (!itemBtn) return;
  const clusterHostId = itemBtn.dataset.clusterHostId ?? '';
  if (clusterHostId) {
    const host = clusterState.hosts.find(item => item.id === clusterHostId);
    if (!host || !host.online) {
      haptics.edgeBump();
      showTrackpadHud('目标主机当前离线');
      return;
    }
    setDeviceSwitcherOpen(false);
    if (host.id === clusterState.activeHostId) {
      haptics.selectionTick();
      return;
    }
    if (sendControl(buildSwitchHostMessage(host.id, 'manual'))) {
      haptics.selectionTick();
    }
    return;
  }
  const targetId = parsePairingInput(itemBtn.dataset.id ?? '');
  if (!targetId) return;
  if (targetId === id && phase === 'connected') {
    setDeviceSwitcherOpen(false);
    return;
  }
  setDeviceSwitcherOpen(false);
  enterPairingSession(targetId);
}

if (topbarDeviceBtn) {
  topbarDeviceBtn.addEventListener('click', () => {
    setDeviceSwitcherOpen(!deviceSwitcherOpen);
  });
}

if (statusPillBtn) {
  statusPillBtn.addEventListener('click', () => {
    setDeviceSwitcherOpen(!deviceSwitcherOpen);
  });
}

if (deviceSwitcherListEl) {
  deviceSwitcherListEl.addEventListener('click', handleDeviceSwitcherListClick);
}

if (preDeviceSwitcherListEl) {
  preDeviceSwitcherListEl.addEventListener('click', handleDeviceSwitcherListClick);
}

if (deviceSwitcherPairBtn) {
  deviceSwitcherPairBtn.addEventListener('click', () => {
    returnToPairingPage();
  });
}

if (preDeviceSwitcherPairBtn) {
  preDeviceSwitcherPairBtn.addEventListener('click', () => {
    returnToPairingPage();
  });
}

document.addEventListener('pointerdown', event => {
  if (deviceSwitcherOpen && !event.target?.closest?.('#device-switcher, #topbar-device-btn, #pre-device-switcher, #status-pill')) {
    setDeviceSwitcherOpen(false);
  }
  if (clipboardPanelOpen && !event.target?.closest?.('#clipboard-panel, #topbar-clipboard, #clipboard-banner')) {
    setClipboardPanelOpen(false);
  }
}, { capture: true, passive: true });

if (hapticsToggle) {
  hapticsToggle.addEventListener('change', () => {
    const enabled = haptics.setEnabled(hapticsToggle.checked);
    if (enabled) haptics.selectionTick();
  });
}

const viewportSheet = typeof CSSStyleSheet === 'function' && 'adoptedStyleSheets' in document
  ? new CSSStyleSheet()
  : null;
if (viewportSheet) {
  document.adoptedStyleSheets = [...document.adoptedStyleSheets, viewportSheet];
}

function syncViewportMetrics() {
  const vv = window.visualViewport;
  const winW = Math.max(0, Math.round(window.innerWidth || 0));
  const winH = Math.max(0, Math.round(window.innerHeight || 0));
  const vvh = Math.max(0, Math.round(vv?.height || winH || 0));
  const vvt = Math.max(0, Math.round(vv?.offsetTop || 0));
  if (Math.abs(winW - vvLastWidth) > 20) {
    vvLastWidth = winW;
    vvBaselineHeight = Math.max(winH, vvh);
    imeSeenShrunk = false;
  } else {
    vvBaselineHeight = Math.max(vvBaselineHeight, winH, vvh);
  }
  const watchingScreen = screenSlot?.dataset.visible === 'true';
  const topbarH = remoteTopbarEl?.getBoundingClientRect().height || 46;
  if (viewportSheet && vvh > 0) {
    // Reserve the preview (including border), shortcuts, card chrome and outer gaps.
    const reserved = topbarH + 134 + 36 + 74 + 36;
    const maxHeight = watchingScreen && keyboardOpen ? Math.max(28, Math.min(92, vvh - reserved)) : 92;
    viewportSheet.replaceSync(`:root { --vvh: ${vvh}px; --vvt: ${vvt}px; --composer-max-h: ${maxHeight}px; }`);
  }
  if (remoteWorkspaceEl) {
    const composerH = composerCard?.getBoundingClientRect().height || 86;
    const barH = kbdToolbar && !kbdToolbar.hidden ? 36 : (microStripEl?.getBoundingClientRect().height || 36);
    const availableStage = vvh > 0 ? (vvh - topbarH - composerH - barH - 36) : 300;
    const compactStage = Boolean(watchingScreen && keyboardOpen && availableStage < 220);
    remoteWorkspaceEl.dataset.compactStage = String(compactStage);
  }
}

function handleVisualViewportResize() {
  syncViewportMetrics();
  const vv = window.visualViewport;
  if (vv && keyboardOpen && composerMode === 'keyboard' && activeWebKeyboardSource() === 'system') {
    const vvh = Math.max(0, Math.round(vv.height || 0));
    const baseline = Math.max(vvBaselineHeight, Math.round(window.innerHeight || 0));
    const inset = baseline - vvh;
    if (inset >= 120) {
      imeSeenShrunk = true;
    } else if (imeSeenShrunk && inset < 80 && !pendingAttachPointer) {
      imeSeenShrunk = false;
      setComposerMode('voice');
    }
  }
  syncScreenStageAspect();
  syncPadSize();
}

function syncPadSize() {
  const { width, height } = trackpadEl.getBoundingClientRect();
  trackpad.setPadSize({ width: width - DEFAULT_EDGE_WIDTH_PX, height });
  const suspendDpad = Boolean(keyboardOpen && height > 0 && height < 140);
  trackpad.setCardinalDpadEnabled(cardinalDpadEnabled && !suspendDpad);
  trackpadEl.dataset.compactHint = String(height > 0 && height < 120);
}

window.addEventListener('resize', () => {
  screenController.setViewportWidth(window.innerWidth);
  syncViewportMetrics();
  syncScreenStageAspect();
  syncPadSize();
});
window.visualViewport?.addEventListener('resize', handleVisualViewportResize);
window.visualViewport?.addEventListener('scroll', syncViewportMetrics);
if (typeof ResizeObserver === 'function') {
  new ResizeObserver(syncPadSize).observe(trackpadEl);
}

trackpadEl.addEventListener('pointerdown', event => {
  if (event.target?.closest?.('#trackpad-mod-pill')) return;
  if (!requireControl()) return;
  if (event.button !== undefined && event.button !== 0 && event.pointerType === 'mouse') return;
  voiceGuide?.dismiss?.();
  if (microStripEl.dataset.expanded !== 'none') {
    setMicroPanel('none');
  }
  event.preventDefault();
  try {
    trackpadEl.setPointerCapture?.(event.pointerId);
  } catch {
    // Ignore pointer capture errors on synthetic events.
  }
  trackpad.pointerDown({
    id: event.pointerId,
    x: event.clientX,
    y: event.clientY,
    time: event.timeStamp,
    bounds: trackpadEl.getBoundingClientRect(),
  });
});

trackpadEl.addEventListener('pointermove', event => {
  trackpad.pointerMove({
    id: event.pointerId,
    x: event.clientX,
    y: event.clientY,
    time: event.timeStamp,
  });
});

trackpadEl.addEventListener('pointerup', event => {
  trackpad.pointerUp({
    id: event.pointerId,
    x: event.clientX,
    y: event.clientY,
    time: event.timeStamp,
  });
});

trackpadEl.addEventListener('pointercancel', event => {
  trackpad.pointerCancel({
    id: event.pointerId,
    x: event.clientX,
    y: event.clientY,
    time: event.timeStamp,
  });
});

trackpadEl.addEventListener('lostpointercapture', event => {
  trackpad.pointerCancel({
    id: event.pointerId,
    x: event.clientX,
    y: event.clientY,
    time: event.timeStamp,
  });
});

trackpadModPill?.addEventListener('click', event => {
  event.stopPropagation();
  releaseModifiersImmediately({ send: true });
  haptics.selectionTick();
  noteRemoteActivity();
});

appsListEl.addEventListener('click', event => {
  const chip = event.target.closest('.app-chip');
  if (!chip) return;
  const pid = Number(chip.dataset.pid);
  const bundleId = chip.dataset.bundleId ?? '';
  if (sendControl(buildActivateAppMessage(pid, bundleId))) {
    haptics.selectionTick();
  }
});

const MICRO_LONG_PRESS_MS = 320;
const MICRO_LONG_PRESS_MOVE_PX = 14;
let microLongPressTimer = null;
let microLongPressBtn = null;
let microLongPressPointerId = null;
let microLongPressStartX = 0;
let microLongPressStartY = 0;
let microLongPressTriggeredBtn = null;
let suppressedMicroClickBtn = null;
let activeRepeatBtn = null;
let activeRepeatPointerId = null;
let suppressedRepeatClickBtn = null;

function clearMicroLongPress({ cancel = true } = {}) {
  if (microLongPressTimer !== null) {
    clearTimeout(microLongPressTimer);
    microLongPressTimer = null;
  }
  const prevBtn = microLongPressBtn;
  microLongPressBtn = null;
  microLongPressPointerId = null;
  if (prevBtn) {
    prevBtn.dataset.pressed = 'false';
  }
  if (cancel) {
    microLongPressTriggeredBtn = null;
  }
}

const backspaceRepeater = createKeyRepeater({
  onFire(payload, { initial, count }) {
    if (!payload?.key) return false;
    if (!sendControl(buildKeyMessage(payload.key, payload.mods ?? []))) {
      return false;
    }
    if (initial || count % 3 === 0) {
      haptics.selectionTick();
    }
    return true;
  },
  onStateChange(repeating) {
    if (activeRepeatBtn) {
      activeRepeatBtn.dataset.repeating = repeating ? 'true' : 'false';
      if (!repeating) {
        activeRepeatBtn = null;
      }
    }
  },
});

function stopKeyRepeat() {
  const prevBtn = activeRepeatBtn;
  activeRepeatPointerId = null;
  backspaceRepeater.stop();
  if (prevBtn) prevBtn.dataset.repeating = 'false';
}

function readRepeatPayload(btn) {
  const key = btn?.dataset?.remoteKey ?? '';
  const modsAttr = btn?.dataset?.remoteMods ?? '';
  const mods = modsAttr ? modsAttr.split(',').filter(Boolean) : [];
  const inKbdToolbar = Boolean(btn.closest('#kbd-toolbar'));
  const applyModifiers = inKbdToolbar || btn?.id === 'key-enter';
  if (applyModifiers) mods.push(...modifierController.getActiveModifiers());
  return { key, mods, applyModifiers };
}

function keepKeyboardFocus(event) {
  if (!keyboardOpen || document.activeElement !== kbdInput) return;
  if (event.button !== undefined && event.button !== 0) return;
  if (event.isPrimary === false || !event.cancelable) return;
  const target = event.target?.closest?.('[data-keep-kbd]');
  if (!target || target.dataset.keepKbd !== 'true') return;
  event.preventDefault();
}

for (const type of ['pointerdown', 'mousedown']) {
  remoteWorkspaceEl.addEventListener(type, keepKeyboardFocus, { capture: true, passive: false });
}

remoteWorkspaceEl.addEventListener('pointerdown', event => {
  const lpBtn = event.target.closest('[data-long-press-panel]');
  if (lpBtn) {
    if (event.button !== undefined && event.button !== 0) return;
    clearMicroLongPress();
    suppressedMicroClickBtn = null;
    microLongPressBtn = lpBtn;
    microLongPressPointerId = event.pointerId ?? 'mouse';
    microLongPressStartX = event.clientX ?? 0;
    microLongPressStartY = event.clientY ?? 0;
    lpBtn.dataset.pressed = 'true';
    if (event.pointerId != null) {
      try {
        lpBtn.setPointerCapture?.(event.pointerId);
      } catch {
        // Synthetic pointer events may not support capture.
      }
    }
    microLongPressTimer = setTimeout(() => {
      microLongPressTimer = null;
      const targetBtn = microLongPressBtn;
      if (!targetBtn) return;
      microLongPressTriggeredBtn = targetBtn;
      suppressedMicroClickBtn = targetBtn;
      targetBtn.dataset.pressed = 'false';
      const panel = targetBtn.dataset.longPressPanel;
      setMicroPanel(microStripEl.dataset.expanded === panel ? 'none' : panel);
      haptics.selectionTick();
      noteRemoteActivity();
    }, MICRO_LONG_PRESS_MS);
    return;
  }

  const repeatBtn = event.target.closest('[data-key-repeat="true"]');
  if (!repeatBtn) return;
  if (event.button !== undefined && event.button !== 0) return;
  event.preventDefault();
  stopKeyRepeat();
  suppressedRepeatClickBtn = repeatBtn;
  activeRepeatBtn = repeatBtn;
  activeRepeatPointerId = event.pointerId ?? null;
  if (event.pointerId != null) {
    try {
      repeatBtn.setPointerCapture?.(event.pointerId);
    } catch {
      // Synthetic or unsupported pointer capture can safely fall back to window release.
    }
  }
  const payload = readRepeatPayload(repeatBtn);
  if (!backspaceRepeater.start(payload)) {
    activeRepeatBtn = null;
    activeRepeatPointerId = null;
    return;
  }
  if (payload.applyModifiers) {
    if (typeof consumeOnceModifiersAndSync === 'function') {
      if (!consumeOnceModifiersAndSync()) {
        noteModifierInputActivity();
      }
    } else if (modifierController.consumeOnce()) {
      renderModifiers();
      const activeMods = modifierController.getActiveModifiers();
      const mode = modifierController.getMode?.() ?? '';
      sendControl(buildModifiersMessage(activeMods, activeMods.length > 0 ? { mode, lease: true } : {}));
    }
  }
});

remoteWorkspaceEl.addEventListener('pointermove', event => {
  if (!microLongPressBtn || microLongPressTimer === null) return;
  if (event.pointerId != null && microLongPressPointerId !== 'mouse' && event.pointerId !== microLongPressPointerId) {
    return;
  }
  const dx = (event.clientX ?? microLongPressStartX) - microLongPressStartX;
  const dy = (event.clientY ?? microLongPressStartY) - microLongPressStartY;
  if (Math.hypot(dx, dy) > MICRO_LONG_PRESS_MOVE_PX) {
    const cancelledBtn = microLongPressBtn;
    clearMicroLongPress();
    suppressedMicroClickBtn = cancelledBtn;
  }
});

const handleRepeatEnd = event => {
  if (microLongPressBtn) {
    if (microLongPressPointerId === null || event?.pointerId == null || event.pointerId === microLongPressPointerId) {
      const triggered = microLongPressTriggeredBtn === microLongPressBtn;
      clearMicroLongPress({ cancel: !triggered });
      if (triggered) {
        microLongPressTriggeredBtn = null;
      }
    }
  }
  if (!activeRepeatBtn) return;
  if (activeRepeatPointerId !== null && event?.pointerId != null && event.pointerId !== activeRepeatPointerId) {
    return;
  }
  stopKeyRepeat();
};

remoteWorkspaceEl.addEventListener('pointerup', event => handleRepeatEnd(event));
remoteWorkspaceEl.addEventListener('pointercancel', event => handleRepeatEnd(event));
remoteWorkspaceEl.addEventListener('lostpointercapture', event => handleRepeatEnd(event));
remoteWorkspaceEl.addEventListener('contextmenu', event => {
  if (event.target.closest('[data-key-repeat="true"], [data-long-press-panel]')) {
    event.preventDefault();
  }
});
window.addEventListener('blur', () => {
  stopKeyRepeat();
  clearMicroLongPress();
  if (typeof releaseModifiersImmediately === 'function') releaseModifiersImmediately({ send: true });
  if (typeof remoteAppSwitch !== 'undefined' && remoteAppSwitch) remoteAppSwitch.cancel({ send: true });
  if (typeof trackpad !== 'undefined' && trackpad?.forceReleaseDrag) trackpad.forceReleaseDrag();
});

remoteWorkspaceEl.addEventListener('click', event => {
  const voiceModBtn = event.target.closest('[data-voice-mod]');
  if (voiceModBtn) {
    if (voiceModBtn === suppressedMicroClickBtn) {
      suppressedMicroClickBtn = null;
      return;
    }
    const lpPanel = voiceModBtn.dataset.longPressPanel;
    if (lpPanel && microStripEl.dataset.expanded === lpPanel) {
      setMicroPanel('none');
      haptics.selectionTick();
      noteRemoteActivity();
      return;
    }
    const mod = voiceModBtn.dataset.voiceMod;
    if (typeof tapModifierKey === 'function') {
      tapModifierKey(mod);
    } else if (typeof modifierController !== 'undefined' && modifierController) {
      const prevStates = modifierController.getStates();
      modifierController.tap(mod, Date.now());
      const mods = modifierController.getActiveModifiers();
      const mode = modifierController.getMode?.() ?? '';
      if (!sendControl(buildModifiersMessage(mods, mods.length > 0 ? { mode, lease: true } : {}))) {
        modifierController.restore(prevStates);
        renderModifiers();
        return;
      }
      haptics.selectionTick();
      renderModifiers();
      noteRemoteActivity();
    }
    return;
  }

  const toggleBtn = event.target.closest('[data-micro-toggle]');
  if (toggleBtn) {
    const target = toggleBtn.dataset.microToggle;
    setMicroPanel(microStripEl.dataset.expanded === target ? 'none' : target);
    haptics.selectionTick();
    noteRemoteActivity();
    return;
  }

  if (event.target.closest('[data-micro-close]')) {
    setMicroPanel('none');
    haptics.selectionTick();
    noteRemoteActivity();
    return;
  }

  if (event.target.closest('[data-delete-clear="true"]')) {
    if (sendControl(buildKeyMessage('a', ['cmd'])) && sendControl(buildKeyMessage('backspace', []))) {
      haptics.impactMedium();
    }
    return;
  }

  const keyBtn = event.target.closest('[data-remote-key]');
  if (keyBtn) {
    if (keyBtn === suppressedMicroClickBtn) {
      suppressedMicroClickBtn = null;
      return;
    }
    if (keyBtn.dataset.keyRepeat === 'true' && keyBtn === suppressedRepeatClickBtn) {
      suppressedRepeatClickBtn = null;
      return;
    }
    const lpPanel = keyBtn.dataset.longPressPanel;
    const expanded = microStripEl.dataset.expanded;
    if (lpPanel && (expanded === lpPanel || (lpPanel === 'system' && (expanded === 'media' || expanded === 'spaces')))) {
      setMicroPanel('none');
      haptics.selectionTick();
      noteRemoteActivity();
      return;
    }
    const key = keyBtn.dataset.remoteKey;
    const { mods, applyModifiers } = readRepeatPayload(keyBtn);
    const isCmdSubkey = keyBtn.dataset.cmdSubkey === 'true';
    if (sendControl(buildKeyMessage(key, mods))) {
      if (key === 'enter') {
        haptics.impactMedium();
      } else {
        haptics.selectionTick();
      }
      if (applyModifiers || isCmdSubkey) {
        if (typeof consumeOnceModifiersAndSync === 'function') {
          if (!consumeOnceModifiersAndSync()) {
            noteModifierInputActivity();
          }
        } else if (modifierController.consumeOnce()) {
          renderModifiers();
          const activeMods = modifierController.getActiveModifiers();
          const mode = modifierController.getMode?.() ?? '';
          sendControl(buildModifiersMessage(activeMods, activeMods.length > 0 ? { mode, lease: true } : {}));
        }
      }
      if (isCmdSubkey) {
        setMicroPanel('none');
      }
    }
    return;
  }

  const mediaBtn = event.target.closest('[data-remote-media]');
  if (mediaBtn) {
    if (sendControl(buildMediaMessage(mediaBtn.dataset.remoteMedia))) {
      haptics.selectionTick();
    }
    return;
  }

  if (microStripEl.dataset.expanded !== 'none' && !event.target.closest('#micro-strip')) {
    setMicroPanel('none');
  }
});

function triggerVoiceAction(action) {
  if (!requireControl()) return false;
  const decision = evaluateDictationClick({
    action,
    remoteEnabled: remoteState.enabled,
    remoteErrorCode,
    controlReady: session?.peer?.control?.readyState === 'open',
    muted: Boolean(session?.muted),
  });
  if (!decision.allowed) {
    if (decision.notice) {
      renderRemoteBanner();
      showTrackpadHud(decision.notice);
    }
    haptics.edgeBump();
    return false;
  }
  if (decision.shouldUnmute && session) {
    setMuted(session, false);
  }
  if (sendControl(decision.message)) {
    if (action === 'start') {
      haptics.voiceStart();
    } else if (action === 'stop' || action === 'skip-polish') {
      haptics.voiceCommit();
    } else if (action === 'cancel') {
      haptics.tapLight();
    }
    return true;
  }
  return false;
}

const VOICE_HOLD_THRESHOLD_MS = 260;
const VOICE_CANCEL_SLIDE_PX = 56;
let voicePointerId = null;
let voicePointerStartY = 0;
let voiceHoldTimer = null;
let voiceSuppressClick = false;

function clearVoiceHoldTimer() {
  if (voiceHoldTimer !== null) {
    clearTimeout(voiceHoldTimer);
    voiceHoldTimer = null;
  }
}

if (voiceMainBtn) {
  voiceMainBtn.addEventListener('contextmenu', event => {
    event.preventDefault();
  });
  voiceMainBtn.addEventListener('pointerdown', event => {
    if (event.button !== undefined && event.button !== 0) return;
    if (voiceMainBtn.disabled) return;
    if (typeof voiceGuide !== 'undefined' && voiceGuide) voiceGuide.dismiss();
    clearVoiceHoldTimer();
    voicePointerId = event.pointerId ?? 'mouse';
    voicePointerStartY = event.clientY ?? 0;
    voiceHoldActive = false;
    voiceCancelArmed = false;
    setVoiceCancelProgress?.(0);
    voiceSuppressClick = false;
    voiceMainBtn.dataset.pressed = 'true';
    if (event.pointerId != null) {
      try {
        voiceMainBtn.setPointerCapture?.(event.pointerId);
      } catch {
        // Synthetic pointer events may not support capture.
      }
    }
    const action = voiceMainBtn.dataset.action ?? '';
    if (action === 'start') {
      voiceHoldTimer = setTimeout(() => {
        voiceHoldTimer = null;
        voiceHoldActive = true;
        if (!triggerVoiceAction('start')) {
          voiceHoldActive = false;
        }
        syncDictationAndCaptionSkip();
      }, VOICE_HOLD_THRESHOLD_MS);
    }
  });
  voiceMainBtn.addEventListener('pointermove', event => {
    if (voicePointerId === null) return;
    if (event.pointerId != null && voicePointerId !== 'mouse' && event.pointerId !== voicePointerId) return;
    const dy = voicePointerStartY - (event.clientY ?? voicePointerStartY);
    const phaseNow = lastCaptionVm?.phase ?? 'idle';
    const canCancelNow = voiceHoldActive
      || phaseNow === 'listening'
      || phaseNow === 'transcribing'
      || (phaseNow === 'polishing' && lastCaptionVm?.canSkipPolish !== false);
    setVoiceCancelProgress?.(canCancelNow ? dy / VOICE_CANCEL_SLIDE_PX : 0);
    const nextArmed = Boolean(canCancelNow && dy >= VOICE_CANCEL_SLIDE_PX);
    if (nextArmed !== voiceCancelArmed) {
      voiceCancelArmed = nextArmed;
      if (nextArmed) haptics.selectionTick();
      syncDictationAndCaptionSkip();
    }
  });
  voiceMainBtn.addEventListener('pointerup', event => {
    if (voicePointerId === null) return;
    if (event.pointerId != null && voicePointerId !== 'mouse' && event.pointerId !== voicePointerId) return;
    clearVoiceHoldTimer();
    voicePointerId = null;
    voiceMainBtn.dataset.pressed = 'false';
    voiceSuppressClick = true;
    const wasCancelArmed = voiceCancelArmed;
    const wasHoldActive = voiceHoldActive;
    voiceCancelArmed = false;
    voiceHoldActive = false;
    setVoiceCancelProgress?.(0);
    if (wasCancelArmed) {
      syncDictationAndCaptionSkip();
      if (sendControl(buildDictationMessage('cancel'))) {
        haptics.tapLight();
      }
      return;
    }
    if (wasHoldActive) {
      syncDictationAndCaptionSkip();
      if (triggerVoiceAction('stop') && typeof voiceGuide !== 'undefined' && voiceGuide) {
        voiceGuide.recordUsage('hold', { canShowNudge: composerMode === 'voice' && !oledActive });
      }
      return;
    }
    const action = voiceMainBtn.dataset.action ?? '';
    if (triggerVoiceAction(action) && action === 'start' && typeof voiceGuide !== 'undefined' && voiceGuide) {
      voiceGuide.recordUsage('tap');
    }
  });
  const handleVoiceCancel = event => {
    if (voicePointerId === null) return;
    if (event.pointerId != null && voicePointerId !== 'mouse' && event.pointerId !== voicePointerId) return;
    clearVoiceHoldTimer();
    voicePointerId = null;
    voiceMainBtn.dataset.pressed = 'false';
    const wasArmed = voiceCancelArmed;
    const wasHold = voiceHoldActive;
    voiceCancelArmed = false;
    voiceHoldActive = false;
    setVoiceCancelProgress?.(0);
    if (wasArmed || wasHold) {
      syncDictationAndCaptionSkip();
    }
  };
  voiceMainBtn.addEventListener('pointercancel', handleVoiceCancel);
  voiceMainBtn.addEventListener('lostpointercapture', handleVoiceCancel);
  voiceMainBtn.addEventListener('click', () => {
    if (voiceSuppressClick) {
      voiceSuppressClick = false;
      return;
    }
    if (typeof voiceGuide !== 'undefined' && voiceGuide) voiceGuide.dismiss();
    const action = voiceMainBtn.dataset.action ?? '';
    if (triggerVoiceAction(action) && action === 'start' && typeof voiceGuide !== 'undefined' && voiceGuide) {
      voiceGuide.recordUsage('tap');
    }
  });
}

if (voiceAuxBtn) {
  voiceAuxBtn.addEventListener('click', () => {
    if (voiceAuxBtn.hidden || voiceAuxBtn.disabled) return;
    if (sendControl(buildDictationMessage('cancel'))) {
      haptics.tapLight();
    }
  });
}

if (voiceKbdBtn) {
  voiceKbdBtn.addEventListener('click', () => {
    if (!requireControl()) return;
    haptics.selectionTick();
    setComposerMode('keyboard', { focusInput: true });
  });
}

dictationBtn.addEventListener('click', () => {
  const action = dictationBtn.dataset.action ?? '';
  if (composerMode === 'keyboard' && (action === 'switch-voice' || action === 'start' || !action)) {
    haptics.selectionTick();
    setComposerMode('voice');
    return;
  }
  triggerVoiceAction(action);
});

dictationCancelBtn.addEventListener('click', () => {
  if (sendControl(buildDictationMessage('cancel'))) {
    haptics.tapLight();
  }
});

captionSkipPolishBtn.addEventListener('click', () => {
  if (sendControl(buildDictationMessage('skip-polish'))) {
    haptics.voiceCommit();
  }
});

kbdToggleBtn.addEventListener('click', () => {
  haptics.selectionTick();
  if (keyboardOpen || composerMode === 'keyboard') {
    setComposerMode('voice');
  } else {
    setComposerMode('keyboard', { focusInput: true });
  }
});

kbdPasteBtn?.addEventListener('click', async () => {
  if (!requireControl()) return;
  try {
    if (!navigator.clipboard?.readText) {
      throw new Error('clipboard_unavailable');
    }
    const text = await navigator.clipboard.readText();
    if (!text) {
      showDropToast('剪贴板没有文字', 'info', 1600);
      return;
    }
    const mirrorActive = typeof inputMirrorController !== 'undefined'
      && inputMirrorController
      && inputMirrorController.getState().mode === 'mirror';
    if (activeWebKeyboardSource() === 'builtin' && !mirrorActive) {
      const messages = buildTextMessages(text);
      let ok = true;
      for (const msg of messages) {
        if (!sendControl(msg)) {
          ok = false;
          break;
        }
      }
      if (ok) {
        builtinKeyboardController?.setLastSent(text);
        haptics.selectionTick();
      }
      return;
    }
    const start = kbdInput.selectionStart ?? kbdInput.value.length;
    const end = kbdInput.selectionEnd ?? kbdInput.value.length;
    if (typeof kbdInput.setRangeText === 'function') {
      kbdInput.setRangeText(text, start, end, 'end');
    } else {
      kbdInput.value = kbdInput.value.slice(0, start) + text + kbdInput.value.slice(end);
    }
    if (mirrorActive) {
      inputMirrorController.handleLocalInput({
        text: kbdInput.value,
        selStart: kbdInput.selectionStart,
        selEnd: kbdInput.selectionEnd,
        isComposing: false,
      });
    }
    syncComposer();
    if (keyboardOpen && activeWebKeyboardSource() === 'system') {
      kbdInput.focus?.({ preventScroll: true });
    }
    haptics.selectionTick();
  } catch {
    kbdInput.focus?.({ preventScroll: true });
    showDropToast('请长按输入框粘贴', 'info', 2000);
  }
});

let sendLongPressTimer = null;
let sendLongPressFired = false;

function clearSendLongPress() {
  if (sendLongPressTimer !== null) {
    clearTimeout(sendLongPressTimer);
    sendLongPressTimer = null;
  }
}

kbdSendBtn.addEventListener('pointerdown', event => {
  clearSendLongPress();
  sendLongPressFired = false;
  if (event.button !== undefined && event.button !== 0) return;
  if (!composing && kbdInput.value) {
    sendLongPressTimer = setTimeout(() => {
      sendLongPressTimer = null;
      sendLongPressFired = true;
      sendDraft({ withEnter: true });
    }, 420);
  }
});
kbdSendBtn.addEventListener('pointerup', clearSendLongPress);
kbdSendBtn.addEventListener('pointercancel', () => {
  clearSendLongPress();
  sendLongPressFired = false;
});
kbdSendBtn.addEventListener('lostpointercapture', clearSendLongPress);
kbdSendBtn.addEventListener('click', () => {
  if (sendLongPressFired) {
    sendLongPressFired = false;
    return;
  }
  sendDraft();
});

for (const modBtn of kbdModButtons) {
  modBtn.addEventListener('click', () => {
    tapModifierKey(modBtn.dataset.mod);
  });
}

kbdInput.addEventListener('focus', () => {
  if (!controlState.isController) {
    kbdInput.blur?.();
    requireControl();
    return;
  }
  if (activeWebKeyboardSource() === 'builtin') {
    switchKeyboardSource('system');
    return;
  }
  if (!keyboardOpen && phase === 'connected' && !oledActive && settingsDrawer.hidden) {
    setKeyboardOpen(true);
  } else if (typeof flushPendingMirrorSelection === 'function') {
    flushPendingMirrorSelection();
  }
});

kbdInput.addEventListener('blur', event => {
  if (activeWebKeyboardSource() === 'builtin') {
    return;
  }
  if (pendingAttachPointer || (typeof kbdAttachBtn !== 'undefined' && kbdAttachBtn && event?.relatedTarget === kbdAttachBtn)) {
    return;
  }
  if ((keyboardOpen || composerMode === 'keyboard') && document.activeElement !== kbdInput) {
    setComposerMode('voice');
  }
});

kbdInput.addEventListener('compositionstart', () => {
  composing = true;
  if (typeof inputMirrorController !== 'undefined' && inputMirrorController) {
    inputMirrorController.handleCompositionStart();
  }
  syncComposer();
  noteRemoteActivity();
});

kbdInput.addEventListener('compositionend', () => {
  composing = false;
  if (typeof inputMirrorController !== 'undefined' && inputMirrorController) {
    inputMirrorController.handleCompositionEnd({
      text: kbdInput.value,
      selStart: kbdInput.selectionStart,
      selEnd: kbdInput.selectionEnd,
    });
  }
  syncComposer();
  noteRemoteActivity();
});

function sendShortcut(event) {
  if (composing || event.isComposing || !modifierController.hasAnyModifier()) return false;
  if (event.inputType !== 'insertText' || event.data?.length !== 1) return false;
  const message = buildKeyMessage(event.data, modifierController.getActiveModifiers());
  if (!message || !sendControl(message)) return false;
  if (!consumeOnceModifiersAndSync()) noteModifierInputActivity();
  return true;
}

kbdInput.addEventListener('beforeinput', event => {
  if (event.cancelable && sendShortcut(event)) event.preventDefault();
});

kbdInput.addEventListener('input', event => {
  const end = kbdInput.selectionEnd;
  let consumedByShortcut = false;
  if (end > 0 && kbdInput.value[end - 1] === event.data && sendShortcut(event)) {
    kbdInput.setRangeText('', end - 1, end, 'end');
    consumedByShortcut = true;
  }
  if (!consumedByShortcut && !(typeof applyingMirrorRemote !== 'undefined' && applyingMirrorRemote) && typeof inputMirrorController !== 'undefined' && inputMirrorController) {
    inputMirrorController.handleLocalInput({
      text: kbdInput.value,
      selStart: kbdInput.selectionStart,
      selEnd: kbdInput.selectionEnd,
      isComposing: composing || Boolean(event.isComposing),
    });
  }
  syncComposer();
  noteRemoteActivity();
});

for (const selEv of ['select', 'keyup', 'mouseup']) {
  kbdInput.addEventListener(selEv, () => {
    if (composing || (typeof applyingMirrorRemote !== 'undefined' && applyingMirrorRemote)) return;
    if (typeof inputMirrorController !== 'undefined' && inputMirrorController && inputMirrorController.getState().mode === 'mirror') {
      inputMirrorController.handleSelectionChange(kbdInput.selectionStart, kbdInput.selectionEnd);
    }
  });
}

kbdInput.addEventListener('keydown', event => {
  if (composing || event.isComposing || event.keyCode === 229) return;
  if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) {
    event.preventDefault();
    sendDraft();
  }
  noteRemoteActivity();
});

for (const btn of themeToggleButtons) {
  btn.addEventListener('click', () => {
    applyTheme(toggleTheme(currentTheme, systemPrefersLight()), { persist: true });
  });
}

oledNowBtn.addEventListener('click', () => {
  enterBlackout();
});

oledAutoToggle.addEventListener('change', () => {
  autoBlackoutEnabled = oledAutoToggle.checked;
  writeAutoBlackoutPref(safeLocalStorage(), autoBlackoutEnabled);
  if (autoBlackoutEnabled) armIdleTimer({ reset: true });
  else clearIdleTimer();
});

wakeAutoToggle.addEventListener('change', () => {
  const nextEnabled = wakeAutoToggle.checked;
  writeKeepAwakePref(safeLocalStorage(), nextEnabled);
  wakeLockController.setEnabled(nextEnabled, { fromGesture: true });
});

wakeRetryBtn.addEventListener('click', () => {
  void keepAwake({ fromGesture: true, resetRetries: true });
});

function maybeRetryWakeFromGesture(event) {
  const target = event?.target;
  if (target?.closest?.('[data-wake-toggle], #wake-auto, #wake-retry, #resume-gesture, #remote-resume-banner, #disconnect, #cancel-connect')) {
    return;
  }
  wakeLockController.handleGesture(event.type);
}

document.addEventListener('pointerdown', maybeRetryWakeFromGesture, { capture: true, passive: true });
document.addEventListener('click', maybeRetryWakeFromGesture, { capture: true, passive: true });

function wakeFromBlackout(event) {
  if (!oledActive) return;
  event.preventDefault();
  event.stopPropagation();
  event.stopImmediatePropagation?.();
  suppressClicksUntil = performance.now() + 450;
  exitBlackout({ resetIdle: true });
}

oledOverlay.addEventListener('pointerdown', wakeFromBlackout);
oledOverlay.addEventListener('click', wakeFromBlackout);
oledOverlay.addEventListener('touchstart', wakeFromBlackout, { passive: false });

function handleFullscreenChange() {
  const { shouldExitBlackout } = blackoutFullscreen.handleFullscreenChange({
    blackoutActive: oledActive,
  });
  if (shouldExitBlackout && oledActive) {
    exitBlackout({ resetIdle: true });
  }
}

document.addEventListener('fullscreenchange', handleFullscreenChange);
document.addEventListener('webkitfullscreenchange', handleFullscreenChange);

document.addEventListener('click', event => {
  if (performance.now() < suppressClicksUntil) {
    event.preventDefault();
    event.stopPropagation();
    event.stopImmediatePropagation();
  }
}, true);

function noteUserActivity(event) {
  if (oledActive) return;
  if (event?.target?.closest?.('#oled-now')) return;
  armIdleTimer({ reset: true });
}

for (const type of ['pointerdown', 'click', 'change', 'input']) {
  document.addEventListener(type, noteUserActivity, { capture: true, passive: true });
}

document.addEventListener('keydown', event => {
  if (oledActive) {
    wakeFromBlackout(event);
    return;
  }
  if (event.key === 'Escape') {
    if (clipboardPanelOpen) {
      event.preventDefault();
      setClipboardPanelOpen(false);
      return;
    }
    if (deviceSwitcherOpen) {
      event.preventDefault();
      setDeviceSwitcherOpen(false);
      return;
    }
    if (!settingsDrawer.hidden) {
      setSettingsOpen(false);
      return;
    }
    if (microStripEl && microStripEl.dataset.expanded !== 'none') {
      setMicroPanel('none');
      return;
    }
  }
  armIdleTimer({ reset: true });
}, true);

for (const name of ['device', 'raw']) {
  el(name).addEventListener('change', () => {
    const current = session;
    if (current?.encoder && phase !== 'connecting') {
      changeMic(current).catch(() => {
        if (session === current) {
          statusDetail = '无法切换麦克风，已保留当前来源';
          render();
          void listMics().catch(() => {});
        }
      });
    }
  });
}

media?.addEventListener('devicechange', () => listMics().catch(() => {}));
if (media) void listMics().catch(() => {});

document.addEventListener('visibilitychange', () => {
  if (document.hidden || document.visibilityState !== 'visible') {
    backspaceRepeater.stop();
    clearMicroLongPress();
    releaseModifiersImmediately({ send: true });
    wakeLockController.handleVisibilityChange(false);
    remoteAppSwitch.cancel({ send: true });
    trackpad.forceReleaseDrag();
    inputCoalescer.clear();
    exitBlackout({ resetIdle: false });
    clearIdleTimer();
    syncCaptionEnvironment({ clearDomWhenHidden: true });
    screenController.handleVisibilityChange(false, { inPip: isVideoInPip(screenVideo, document) });
    return;
  }
  syncCaptionEnvironment();
  void checkWebUpdate();
  screenController.handleVisibilityChange(true, { inPip: isVideoInPip(screenVideo, document) });
  if (screenController.isWatching() && !screenController.isInPip()) {
    void screenVideo.play?.().catch(() => {});
  }
  armIdleTimer({ reset: true });
  if (session) {
    const current = session;
    void keepAwake({ resetRetries: true });
    if (current.context && current.context.state !== 'running') {
      current.context.resume()
        .then(() => onContextStateChange(current))
        .catch(() => onContextStateChange(current));
    }
    const liveTrack = current.stream?.getAudioTracks().some(track => track.readyState === 'live');
    if (current.micEnded || (current.encoder && !liveTrack)) {
      changeMic(current)
        .then(() => {
          if (session === current && (phase === 'connected' || phase === 'waiting')) {
            statusDetail = liveDetailFor(current);
            render();
          }
        })
        .catch(() => {
          if (session === current) {
            current.needsAudioGesture = true;
            render();
          }
        });
    }
    if (current.room && !current.ws) {
      clearTimeout(current.timer);
      current.retry = 1000;
      openSocket(current);
    }
  } else if (id && !manualDisconnect && !isNonAutoReconnectPhase(phase)) {
    void start({ auto: true });
  }
});

window.addEventListener('focus', () => {
  void checkWebUpdate();
  if (session && wakeLockController.enabled && document.visibilityState === 'visible') {
    void keepAwake({ resetRetries: true });
  }
});
void checkWebUpdate({ force: true });
setInterval(() => {
  if (document.visibilityState === 'visible') {
    void checkWebUpdate();
  }
}, WEB_UPDATE_POLL_MS);

window.addEventListener('pageshow', event => {
  if (event.persisted && id && !session && !manualDisconnect && !isNonAutoReconnectPhase(phase)) {
    void start({ auto: true });
  }
});

window.addEventListener('hashchange', () => {
  stop({ reset: true });
  hasConnectedOnce = false;
  manualDisconnect = false;
  showPage({ autoConnect: true });
});

window.addEventListener('pagehide', () => {
  releaseModifiersImmediately({ send: true });
  stop({ reset: true, clearDraft: false });
  if (!isNonAutoReconnectPhase(phase)) phase = 'disconnected';
});

showPage({ autoConnect: true });

// Drag-and-drop / paste / picker LAN file & screenshot transfer to Mac target input
let dropDragDepth = 0;
let dropToastTimer = null;
let dropQueue = [];
let dropSending = false;
let dropBatchTotal = 0;
let dropBatchIndex = 0;
let dropBatchSent = 0;
let dropBatchFailed = 0;
let dropBatchSkipped = 0;
let dropBatchTruncated = 0;
let dropBatchLastError = '';
let dropBatchLastSuccessName = '';

function setAttachButtonsBusy(busy) {
  const val = String(Boolean(busy));
  if (typeof kbdAttachBtn !== 'undefined' && kbdAttachBtn) kbdAttachBtn.dataset.busy = val;
  if (typeof voiceAttachBtn !== 'undefined' && voiceAttachBtn) voiceAttachBtn.dataset.busy = val;
}

function formatBatchRejectNotice(reasons = []) {
  if (reasons.includes('file_too_large')) return formatFileDropError('file_too_large');
  if (reasons.includes('batch_too_large')) return formatFileDropError('batch_too_large');
  if (reasons.includes('max_files')) return formatFileDropError('max_files');
  return formatFileDropError('empty_file');
}

function showDropToast(text, tone = 'info', autoHideMs = 0) {
  if (!dropToast || !dropToastText) return;
  clearTimeout(dropToastTimer);
  dropToastTimer = null;
  dropToastText.textContent = text;
  dropToast.dataset.tone = tone;
  dropToast.dataset.visible = 'true';
  if (autoHideMs > 0) {
    dropToastTimer = setTimeout(() => {
      dropToast.dataset.visible = 'false';
      dropToastTimer = null;
    }, autoHideMs);
  }
}

function fileDropNotice(error) {
  return error === 'not_controller' ? CONTROL_NOTICE : formatFileDropError(error);
}

function getFileDropReadiness() {
  if (!session || phase !== 'connected') {
    return { ready: false, error: 'disconnected' };
  }
  if (!controlState.isController) return { ready: false, error: 'not_controller' };
  if (!remoteState.enabled) {
    return { ready: false, error: 'remote_disabled' };
  }
  if (!remoteState.accessibility) {
    return { ready: false, error: 'accessibility_required' };
  }
  if (!session.peer?.file || session.peer.file.readyState !== 'open') {
    return { ready: false, error: 'channel_unavailable' };
  }
  return { ready: true, error: '' };
}

function setDropOverlayVisible(active) {
  if (!dropOverlay) return;
  if (!active) {
    dropOverlay.dataset.active = 'false';
    dropOverlay.setAttribute('aria-hidden', 'true');
    return;
  }
  const state = getFileDropReadiness();
  dropOverlay.dataset.ready = String(state.ready);
  if (dropTitle && dropSubtitle) {
    if (state.ready) {
      dropTitle.textContent = '松手发送到电脑输入框';
      dropSubtitle.textContent = '支持 iOS 截图悬浮窗、相册图片与文件（局域网直传，单文件最大 25 MB）';
    } else {
      dropTitle.textContent = fileDropNotice(state.error);
      dropSubtitle.textContent = state.error === 'not_controller' ? '' : '请先连接电脑并开启遥控权限';
    }
  }
  dropOverlay.dataset.active = 'true';
  dropOverlay.setAttribute('aria-hidden', 'false');
}

async function flushFileDropQueue() {
  if (dropSending) return;
  dropSending = true;
  setAttachButtonsBusy(true);
  let aborted = false;
  try {
    while (dropQueue.length > 0) {
      const entry = dropQueue.shift();
      const readiness = getFileDropReadiness();
      if (!readiness.ready) {
        showDropToast(fileDropNotice(readiness.error), 'error', 3600);
        dropQueue = [];
        aborted = true;
        break;
      }
      dropBatchIndex += 1;
      const prefix = dropBatchTotal > 1 ? `(${dropBatchIndex}/${dropBatchTotal}) ` : '';
      const ch = session.peer.file;
      showDropToast(`正在发送 ${prefix}${entry.name}…`, 'info', 0);
      const res = await sendFileOverChannel(ch, entry, {
        onProgress: ratio => {
          const pct = Math.min(99, Math.max(1, Math.round(ratio * 100)));
          showDropToast(`正在发送 ${prefix}${entry.name} · ${pct}%`, 'info', 0);
        },
      });
      if (res.ok) {
        dropBatchSent += 1;
        dropBatchLastSuccessName = res.name || entry.name;
      } else {
        dropBatchFailed += 1;
        dropBatchLastError = res.error;
      }
    }

    if (!aborted) {
      const omitted = dropBatchSkipped + dropBatchTruncated;
      if (dropBatchTotal > 1 || omitted > 0) {
        if (dropBatchSent > 0 && dropBatchFailed === 0 && omitted === 0) {
          showDropToast(`已发送 ${dropBatchSent} 个文件到电脑输入框`, 'success', 3000);
        } else if (dropBatchSent > 0) {
          const skippedTotal = omitted + dropBatchFailed;
          showDropToast(`已发送 ${dropBatchSent} 个文件到电脑输入框（已跳过 ${skippedTotal} 个超限或失败文件）`, 'info', 3800);
        } else if (dropBatchFailed > 0) {
          showDropToast(fileDropNotice(dropBatchLastError), 'error', 3800);
        }
      } else if (dropBatchSent === 1) {
        showDropToast(`已发送到电脑输入框：${dropBatchLastSuccessName}`, 'success', 2800);
      } else if (dropBatchFailed > 0) {
        showDropToast(fileDropNotice(dropBatchLastError), 'error', 3800);
      }
    }
  } finally {
    dropSending = false;
    dropBatchTotal = 0;
    dropBatchIndex = 0;
    dropBatchSent = 0;
    dropBatchFailed = 0;
    dropBatchSkipped = 0;
    dropBatchTruncated = 0;
    dropBatchLastError = '';
    dropBatchLastSuccessName = '';
    setAttachButtonsBusy(false);
  }
}

function enqueueDroppedFiles(entries) {
  if (!entries || entries.length === 0) return;
  if (oledActive) exitBlackout({ resetIdle: true });
  armIdleTimer({ reset: true });
  const batch = validateFileBatch(entries);
  if (batch.accepted.length === 0) {
    showDropToast(formatBatchRejectNotice(batch.reasons), 'error', 3400);
    return;
  }
  dropBatchTotal += batch.accepted.length;
  dropBatchSkipped += batch.skippedCount;
  dropBatchTruncated += batch.truncatedCount;
  dropQueue.push(...batch.accepted);
  void flushFileDropQueue();
}

window.addEventListener('dragenter', event => {
  if (!hasFileDragPayload(event.dataTransfer)) return;
  event.preventDefault();
  dropDragDepth += 1;
  setDropOverlayVisible(true);
});

window.addEventListener('dragover', event => {
  if (!hasFileDragPayload(event.dataTransfer)) return;
  event.preventDefault();
  try {
    event.dataTransfer.dropEffect = getFileDropReadiness().ready ? 'copy' : 'none';
  } catch {}
  if (dropDragDepth <= 0) dropDragDepth = 1;
  setDropOverlayVisible(true);
});

window.addEventListener('dragleave', event => {
  if (dropDragDepth <= 0) return;
  dropDragDepth -= 1;
  if (dropDragDepth <= 0 || event.relatedTarget === null) {
    dropDragDepth = 0;
    setDropOverlayVisible(false);
  }
});

window.addEventListener('drop', event => {
  const isFileDrop = hasFileDragPayload(event.dataTransfer);
  dropDragDepth = 0;
  setDropOverlayVisible(false);
  if (!isFileDrop) return;
  event.preventDefault();
  const files = extractDroppedFiles(event.dataTransfer);
  if (files.length === 0) {
    showDropToast('未检测到可发送的图片或文件', 'error', 2800);
    return;
  }
  enqueueDroppedFiles(files);
});

window.addEventListener('paste', event => {
  if (event.target === el('code')) return;
  const files = extractDroppedFiles(event.clipboardData);
  if (files.length === 0) return;
  event.preventDefault();
  enqueueDroppedFiles(files);
});

function clearPendingAttachPointer() {
  pendingAttachPointer = false;
  if (pendingAttachTimer !== null) {
    clearTimeout(pendingAttachTimer);
    pendingAttachTimer = null;
  }
}

function openFileDropPicker() {
  const fromKeyboard = composerMode === 'keyboard';
  clearPendingAttachPointer();
  const readiness = getFileDropReadiness();
  if (!readiness.ready) {
    showDropToast(fileDropNotice(readiness.error), 'error', 3200);
    return false;
  }
  if (dropSending) {
    showDropToast('正在发送文件…', 'info', 1600);
    return false;
  }
  if (fromKeyboard) {
    pendingAttachPointer = true;
  }
  if (filePickerInput) {
    filePickerInput.value = '';
    filePickerInput.click();
  }
  return true;
}

if (kbdAttachBtn && filePickerInput) {
  for (const type of ['pointerdown', 'mousedown']) {
    kbdAttachBtn.addEventListener(type, () => {
      pendingAttachPointer = true;
      clearTimeout(pendingAttachTimer);
      pendingAttachTimer = setTimeout(() => {
        pendingAttachPointer = false;
        pendingAttachTimer = null;
      }, 400);
    });
  }
  kbdAttachBtn.addEventListener('pointercancel', clearPendingAttachPointer);
  kbdAttachBtn.addEventListener('click', () => {
    openFileDropPicker();
  });
}

if (voiceAttachBtn && filePickerInput) {
  voiceAttachBtn.addEventListener('click', () => {
    if (openFileDropPicker()) {
      haptics.selectionTick();
      noteRemoteActivity();
    }
  });
}

if (filePickerInput) {
  filePickerInput.addEventListener('change', () => {
    clearPendingAttachPointer();
    const picked = [];
    for (const file of Array.from(filePickerInput.files ?? [])) {
      const normalized = normalizeDroppedFile(file);
      if (normalized) picked.push(normalized);
    }
    filePickerInput.value = '';
    enqueueDroppedFiles(picked);
  });
  filePickerInput.addEventListener('cancel', () => {
    clearPendingAttachPointer();
  });
  window.addEventListener('focus', () => {
    if (pendingAttachPointer) {
      clearTimeout(pendingAttachTimer);
      pendingAttachTimer = setTimeout(clearPendingAttachPointer, 250);
    }
  });
}

// === Dynamic Touch Bar, Apple TV Input Mirror & Cross-Device Clipboard Sync ===
const CLIPBOARD_MODE_STORAGE_KEY = 'mypeless.clipboardSyncMode';
const CLIPBOARD_BANNER_AUTO_HIDE_MS = 10_000;

function readClipboardModePref(storage) {
  try {
    const saved = storage?.getItem?.(CLIPBOARD_MODE_STORAGE_KEY);
    if (typeof saved === 'string' && CLIPBOARD_SYNC_MODES.includes(saved)) return saved;
  } catch {
    // Ignore storage failures.
  }
  return 'smart';
}

function writeClipboardModePref(storage, mode) {
  try {
    if (CLIPBOARD_SYNC_MODES.includes(mode)) {
      storage?.setItem?.(CLIPBOARD_MODE_STORAGE_KEY, mode);
    }
  } catch {
    // Ignore storage failures.
  }
}

function detectClientPlatform(ua = '') {
  const s = String(ua || '');
  if (/iPad/i.test(s) || (/Macintosh/i.test(s) && typeof navigator !== 'undefined' && navigator.maxTouchPoints > 1)) {
    return 'ipados';
  }
  if (/iPhone|iPod/i.test(s)) return 'ios';
  if (/Android/i.test(s)) return 'android';
  if (/Macintosh|Mac OS X/i.test(s)) return 'macos';
  if (/Windows/i.test(s)) return 'windows';
  if (/Linux/i.test(s)) return 'linux';
  return 'web';
}

function detectClientOriginName(ua = '') {
  const platform = detectClientPlatform(ua);
  if (platform === 'ios') return 'iPhone';
  if (platform === 'ipados') return 'iPad';
  if (platform === 'android') return 'Android';
  if (platform === 'macos') return 'Mac 浏览器';
  return '手机浏览器';
}

function executeTouchBarLocalAction(action) {
  if (action === 'voice') {
    if (composerMode === 'keyboard') {
      setComposerMode('voice');
    }
    const nextAction = lastCaptionVm?.phase === 'listening' ? 'stop' : 'start';
    return triggerVoiceAction(nextAction);
  }
  if (action === 'screen') {
    const ok = toggleRemoteScreenWatch();
    if (ok) haptics.selectionTick();
    return ok;
  }
  if (action === 'file_drop') {
    const ok = openFileDropPicker();
    if (ok) haptics.selectionTick();
    return ok;
  }
  if (action === 'clipboard_sync') {
    setClipboardPanelOpen(!clipboardPanelOpen);
    haptics.selectionTick();
    return true;
  }
  return false;
}

function renderTouchBar(state = touchBarController?.getState?.()) {
  if (!touchBarDockEl || !touchBarStripEl || !state) return;
  const canShow = phase === 'connected'
    && Boolean(controlState?.isController)
    && (state.isFallback || state.enabled);
  touchBarDockEl.hidden = !canShow;
  if (canShow) {
    touchBarDockEl.dataset.controlStripExpanded = String(Boolean(state.controlStripExpanded));
    touchBarDockEl.dataset.fallback = String(Boolean(state.isFallback));
    renderTouchBarStrip(
      touchBarStripEl,
      state,
      item => {
        if (!buildTouchBarCommand(item)) return;
        touchBarController?.executeItem(item);
      },
      nextExpanded => {
        touchBarController?.setControlStripExpanded(nextExpanded);
        haptics.selectionTick();
        noteRemoteActivity();
      },
    );
  }
  if (typeof syncHardwareTouchBarDeckVisibility === 'function') {
    syncHardwareTouchBarDeckVisibility();
  }
}

touchBarController = createTouchBarController({
  onExecute(command, item) {
    if (!requireControl()) return false;
    if (item?.kind === 'action' && command?.type === 'touchbar-action') {
      if (executeTouchBarLocalAction(command.action)) {
        noteRemoteActivity();
        return true;
      }
    }
    const ok = sendControl(command);
    if (ok) {
      haptics.selectionTick();
      noteRemoteActivity();
    }
    return ok;
  },
  onChange: renderTouchBar,
});

function flushPendingMirrorSelection() {
  if (!pendingMirrorSelection || !kbdInput || composing) return;
  const { start, end } = pendingMirrorSelection;
  pendingMirrorSelection = null;
  if (typeof kbdInput.setSelectionRange === 'function') {
    try {
      kbdInput.setSelectionRange(start, end);
    } catch {
      // Ignore unsupported selection operations.
    }
  }
}

function applyInputMirrorView(state) {
  const prev = prevMirrorMode;
  if (prev === 'fallback' && state.mode !== 'fallback') {
    savedFallbackDraft = kbdInput.value;
    if (state.mode === 'secure') {
      applyingMirrorRemote = true;
      kbdInput.value = '';
      applyingMirrorRemote = false;
    }
  } else if (prev === 'mirror' && state.mode === 'secure') {
    applyingMirrorRemote = true;
    kbdInput.value = '';
    applyingMirrorRemote = false;
    pendingMirrorSelection = null;
  } else if (prev !== 'fallback' && state.mode === 'fallback') {
    if (savedFallbackDraft !== null) {
      applyingMirrorRemote = true;
      kbdInput.value = savedFallbackDraft;
      savedFallbackDraft = null;
      applyingMirrorRemote = false;
    }
    pendingMirrorSelection = null;
  }
  prevMirrorMode = state.mode;

  if (inputMirrorBarEl) {
    inputMirrorBarEl.dataset.mode = state.mode;
    inputMirrorBarEl.hidden = state.mode === 'fallback';
  }

  if (state.mode === 'mirror') {
    if (inputMirrorBadgeEl) {
      inputMirrorBadgeEl.textContent = state.appName
        ? `🔗 已同步 · ${state.appName} 输入框`
        : '🔗 已同步 · 电脑输入框';
    }
    if (inputMirrorHintEl) {
      inputMirrorHintEl.textContent = state.truncated ? '长文本已截断' : '实时双向同步';
    }
    if (!state.composing && !state.dirty) {
      if (kbdInput.value !== state.text) {
        applyingMirrorRemote = true;
        kbdInput.value = state.text;
        applyingMirrorRemote = false;
      }
      if ((keyboardOpen || document.activeElement === kbdInput) && typeof kbdInput.setSelectionRange === 'function') {
        try {
          kbdInput.setSelectionRange(state.selStart, state.selEnd);
        } catch {
          // Ignore unsupported selection operations.
        }
        pendingMirrorSelection = null;
      } else {
        pendingMirrorSelection = { start: state.selStart, end: state.selEnd };
      }
    }
  } else if (state.mode === 'secure') {
    if (inputMirrorBadgeEl) {
      inputMirrorBadgeEl.textContent = '🔒 电脑密码框 · 安全输入';
    }
    if (inputMirrorHintEl) {
      inputMirrorHintEl.textContent = '单向发送 · 不显示明文';
    }
  } else {
    if (inputMirrorBadgeEl) inputMirrorBadgeEl.textContent = '';
    if (inputMirrorHintEl) inputMirrorHintEl.textContent = '';
  }

  if (typeof syncComposer === 'function') {
    syncComposer();
  }
}

inputMirrorController = createInputMirrorController({
  onSendEdit: msg => sendControl(msg),
  onStateChange: applyInputMirrorView,
});

function clearClipboardBannerTimer() {
  if (clipboardBannerTimer !== null) {
    clearTimeout(clipboardBannerTimer);
    clipboardBannerTimer = null;
  }
}

function hideClipboardOfferBanner() {
  clearClipboardBannerTimer();
  if (!clipboardBannerEl) return;
  clipboardBannerEl.dataset.visible = 'false';
  clipboardBannerEl.setAttribute('aria-hidden', 'true');
  clipboardBannerEl.hidden = true;
}

function showClipboardOfferBanner(item) {
  if (!clipboardBannerEl || !clipboardBannerTextEl || !item) return;
  if (oledActive || session?.muted) return;
  clearClipboardBannerTimer();
  const origin = item.originName || '电脑';
  const preview = item.preview || item.text || '';
  clipboardBannerTextEl.textContent = `📋 来自 ${origin}: ${preview}`;
  clipboardBannerEl.dataset.tone = 'offer';
  clipboardBannerEl.hidden = false;
  clipboardBannerEl.dataset.visible = 'true';
  clipboardBannerEl.setAttribute('aria-hidden', 'false');
  clipboardBannerTimer = setTimeout(() => {
    clipboardBannerTimer = null;
    hideClipboardOfferBanner();
  }, CLIPBOARD_BANNER_AUTO_HIDE_MS);
}

function setClipboardPanelOpen(open) {
  const next = Boolean(open) && phase === 'connected' && !oledActive;
  clipboardPanelOpen = next;
  if (clipboardPanelEl) {
    clipboardPanelEl.hidden = !next;
  }
  if (topbarClipboardBtn) {
    topbarClipboardBtn.setAttribute('aria-expanded', String(next));
  }
  if (next) {
    if (deviceSwitcherOpen) setDeviceSwitcherOpen(false);
    hideClipboardOfferBanner();
    renderClipboardSync();
  } else if (clipboardManualWrapEl) {
    clipboardManualWrapEl.hidden = true;
  }
}

function renderClipboardSync(state = clipboardSyncController?.getState?.()) {
  if (!state) return;
  if (topbarClipboardBtn) {
    topbarClipboardBtn.dataset.hasOffer = String(Boolean(state.hasOffer));
    topbarClipboardBtn.dataset.mode = state.mode;
  }
  for (const btn of clipboardModeButtons) {
    btn.setAttribute('aria-checked', String(btn.dataset.clipMode === state.mode));
  }
  writeClipboardModePref(safeLocalStorage(), state.mode);
  if (clipboardHandoffHintEl) {
    clipboardHandoffHintEl.hidden = !state.handoffConflict;
    clipboardHandoffHintEl.textContent = state.handoffHint || '';
  }
  if (!state.hasOffer) {
    hideClipboardOfferBanner();
  }
  if (!clipboardHistoryListEl) return;
  clipboardHistoryListEl.replaceChildren();
  const items = Array.isArray(state.history) ? state.history : [];
  if (clipboardHistoryEmptyEl) {
    clipboardHistoryEmptyEl.hidden = items.length > 0;
  }
  for (const item of items) {
    const row = document.createElement('div');
    row.className = 'clipboard-history-item';
    row.setAttribute('role', 'listitem');

    const main = document.createElement('div');
    main.className = 'clipboard-history-main';

    const preview = document.createElement('span');
    preview.className = 'clipboard-history-preview';
    preview.textContent = item.preview || item.text || '';

    const meta = document.createElement('span');
    meta.className = 'clipboard-history-meta';
    meta.textContent = item.originName ? `来自 ${item.originName}` : '剪贴板条目';

    main.append(preview, meta);

    const actions = document.createElement('div');
    actions.className = 'clipboard-history-actions';

    const copyBtn = document.createElement('button');
    copyBtn.type = 'button';
    copyBtn.className = 'clipboard-item-btn';
    copyBtn.dataset.clipCopyId = item.id;
    copyBtn.textContent = '复制';
    copyBtn.disabled = !item.text;

    const pushBtn = document.createElement('button');
    pushBtn.type = 'button';
    pushBtn.className = 'clipboard-item-btn clipboard-item-btn-accent';
    pushBtn.dataset.clipPushId = item.id;
    pushBtn.textContent = '发电脑';
    pushBtn.disabled = !item.text;

    actions.append(copyBtn, pushBtn);
    row.append(main, actions);
    clipboardHistoryListEl.appendChild(row);
  }
}

clipboardSyncController = createClipboardSyncController({
  mode: readClipboardModePref(safeLocalStorage()),
  clientPlatform: detectClientPlatform(typeof navigator !== 'undefined' ? navigator.userAgent : ''),
  originName: detectClientOriginName(typeof navigator !== 'undefined' ? navigator.userAgent : ''),
  onPush: msg => sendControl(msg),
  onApplyClipboard: async text => {
    if (!navigator.clipboard?.writeText) return false;
    await navigator.clipboard.writeText(text);
    return true;
  },
  onReadClipboard: async () => {
    if (!navigator.clipboard?.readText) {
      throw new Error('clipboard_read_unavailable');
    }
    return navigator.clipboard.readText();
  },
  onChange: renderClipboardSync,
});

async function handleClipboardControlMessage(message) {
  const res = await clipboardSyncController.handleMessage(message);
  if (!res?.handled) return res;
  if (oledActive || session?.muted) return res;
  if (res.action === 'auto-applied') {
    showDropToast('已同步到本机剪贴板', 'success', 2400);
  } else if ((res.action === 'offer' || res.action === 'offer-fallback') && res.item) {
    showClipboardOfferBanner(res.item);
  }
  return res;
}

topbarClipboardBtn?.addEventListener('click', () => {
  haptics.selectionTick();
  setClipboardPanelOpen(!clipboardPanelOpen);
});

clipboardPanelCloseBtn?.addEventListener('click', () => {
  haptics.selectionTick();
  setClipboardPanelOpen(false);
});

for (const modeBtn of clipboardModeButtons) {
  modeBtn.addEventListener('click', () => {
    const nextMode = modeBtn.dataset.clipMode ?? '';
    const msg = buildClipboardSetModeMessage(nextMode);
    if (!msg) return;
    if (clipboardSyncController.setMode(nextMode)) {
      writeClipboardModePref(safeLocalStorage(), nextMode);
      haptics.selectionTick();
    }
    if (phase === 'connected' && controlState?.isController) {
      sendControl(msg);
      noteRemoteActivity();
    }
  });
}

clipboardBannerCopyBtn?.addEventListener('click', async () => {
  const res = await clipboardSyncController.copyOfferToLocal();
  if (res.ok) {
    hideClipboardOfferBanner();
    haptics.selectionTick();
    showDropToast('已同步到本机剪贴板', 'success', 1800);
  } else {
    showDropToast('浏览器限制自动写入，请打开历史手动复制', 'info', 2200);
  }
});

clipboardBannerHistoryBtn?.addEventListener('click', () => {
  haptics.selectionTick();
  setClipboardPanelOpen(true);
});

clipboardBannerCloseBtn?.addEventListener('click', () => {
  clipboardSyncController.dismissOffer();
  hideClipboardOfferBanner();
  haptics.selectionTick();
});

clipboardPushBtn?.addEventListener('click', async () => {
  if (!requireControl()) return;
  const res = await clipboardSyncController.pushLocalClipboard({ manual: true });
  if (res.ok) {
    haptics.selectionTick();
    showDropToast('已发送到电脑剪贴板', 'success', 1800);
    if (clipboardManualWrapEl) clipboardManualWrapEl.hidden = true;
    return;
  }
  if (res.error === 'empty_text') {
    showDropToast('本机剪贴板没有文字', 'info', 1800);
    return;
  }
  if (res.error === 'mode_off') {
    showDropToast('剪贴板同步已关闭，请先开启', 'info', 1800);
    return;
  }
  if (clipboardManualWrapEl) {
    clipboardManualWrapEl.hidden = false;
    clipboardManualInputEl?.focus?.({ preventScroll: true });
  }
  showDropToast('系统限制直接读取，请在下方粘贴发送', 'info', 2200);
});

function submitManualClipboardPush() {
  if (!requireControl() || !clipboardManualInputEl) return;
  const text = clipboardManualInputEl.value;
  const msg = buildClipboardPushMessage({
    text,
    originName: detectClientOriginName(typeof navigator !== 'undefined' ? navigator.userAgent : ''),
    manual: true,
  });
  if (!msg) {
    showDropToast('请先粘贴要发送的文字', 'info', 1600);
    return;
  }
  const res = clipboardSyncController.pushText(msg.text, { manual: true });
  if (res.ok) {
    clipboardManualInputEl.value = '';
    if (clipboardManualWrapEl) clipboardManualWrapEl.hidden = true;
    haptics.selectionTick();
    showDropToast('已发送到电脑剪贴板', 'success', 1800);
  }
}

clipboardManualSendBtn?.addEventListener('click', submitManualClipboardPush);
clipboardManualInputEl?.addEventListener('keydown', event => {
  if (event.key === 'Enter') {
    event.preventDefault();
    submitManualClipboardPush();
  }
});

clipboardHistoryListEl?.addEventListener('click', async event => {
  const copyBtn = event.target?.closest?.('[data-clip-copy-id]');
  if (copyBtn) {
    const res = await clipboardSyncController.copyHistoryItemToLocal(copyBtn.dataset.clipCopyId ?? '');
    if (res.ok) {
      haptics.selectionTick();
      showDropToast('已同步到本机剪贴板', 'success', 1800);
    } else {
      showDropToast('浏览器限制自动写入剪贴板', 'info', 2000);
    }
    return;
  }
  const pushBtn = event.target?.closest?.('[data-clip-push-id]');
  if (pushBtn) {
    if (!requireControl()) return;
    const itemId = pushBtn.dataset.clipPushId ?? '';
    const found = clipboardSyncController.getState().history.find(item => item.id === itemId);
    if (!found?.text) return;
    const res = clipboardSyncController.pushText(found.text, { manual: true });
    if (res.ok) {
      haptics.selectionTick();
      showDropToast('已发送到电脑剪贴板', 'success', 1800);
    }
  }
});

renderTouchBar();
renderClipboardSync();
