import { lanAddress } from './lan.js';
import { pairingCode } from './room.js';

export const METER_BARS = 20;
export const OLED_IDLE_MS = 30_000;
export const OLED_SHIFT_INTERVAL_MS = 50_000;
export const OLED_PREF_KEY = 'mypeless.oledAutoBlackout';
export const WAKE_PREF_KEY = 'mypeless.keepAwake';
export const THEME_PREF_KEY = 'mypeless.theme';
export const DEFAULT_THEME = 'auto';
export const THEME_COLOR_DARK = '#090c11';
export const THEME_COLOR_LIGHT = '#f2f5f9';
export const THEME_COLOR_BLACKOUT = '#000000';
export const VOICE_GUIDE_KEY = 'mypeless.voiceGuide';
export const VOICE_GUIDE_DURATION_MS = 3500;
export const VOICE_GUIDE_NUDGE_DURATION_MS = 2500;
export const WAKE_RETRY_DELAYS_MS = [400, 1500];
export const WAKE_STABLE_HOLD_MS = 5_000;
export const WAKE_DISABLED_NOTICE = '已手动关闭：自动锁屏后，系统可能会暂停收音';
export const OLED_SHIFT_COLS = 7;
export const OLED_SHIFT_ROWS = 11;
export const OLED_SHIFT_STEP_X = 12;
export const OLED_SHIFT_STEP_Y = 20;
export const OLED_SHIFT_MAX_X = Math.floor(OLED_SHIFT_COLS / 2) * OLED_SHIFT_STEP_X;
export const OLED_SHIFT_MAX_Y = Math.floor(OLED_SHIFT_ROWS / 2) * OLED_SHIFT_STEP_Y;
export const FULLSCREEN_TIP_DEFAULT =
  '支持全屏的浏览器进入黑屏会自动全屏；iPhone 建议将本页“添加到主屏幕”，打开即真全屏无地址栏，配合纯黑屏更省电';
export const FULLSCREEN_TIP_STANDALONE = '当前已处于全屏独立模式';
export const SAVED_HOSTS_KEY = 'mypeless.savedHosts';
export const MAX_SAVED_HOSTS = 8;
export const DEFAULT_PAGE_TITLE = 'Mypeless · 局域网遥控与手机麦';
export const DEFAULT_HOME_TITLE = 'Mypeless';

const WEB_VERSION_BUILD_RE = /^[vV]?(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)\.(\d{8})$/;
const WEB_VERSION_DISPLAY_RE = /^[vV]?(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)\s*\((\d{8})\)$/;

export function parseWebVersion(raw) {
  if (typeof raw !== 'string') return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const match = WEB_VERSION_BUILD_RE.exec(trimmed) || WEB_VERSION_DISPLAY_RE.exec(trimmed);
  if (!match) return null;
  return { appVersion: match[1], buildDate: match[2] };
}

export function formatWebVersion(raw, { includeDate = true } = {}) {
  const trimmed = typeof raw === 'string' ? raw.trim() : '';
  if (!trimmed) return '';
  const parsed = parseWebVersion(trimmed);
  if (parsed) {
    return includeDate
      ? `v${parsed.appVersion} (${parsed.buildDate})`
      : `v${parsed.appVersion}`;
  }
  return `v${trimmed.replace(/^v/i, '')}`;
}

export function hasWebUpdate(currentVersion, remoteVersion) {
  const cur = typeof currentVersion === 'string' ? currentVersion.trim() : '';
  const rem = typeof remoteVersion === 'string' ? remoteVersion.trim() : '';
  return Boolean(cur && rem && cur !== rem);
}

export function deriveWebUpdateBanner({
  currentVersion = '',
  remoteVersion = '',
  dismissedVersion = '',
} = {}) {
  const available = hasWebUpdate(currentVersion, remoteVersion);
  const rem = typeof remoteVersion === 'string' ? remoteVersion.trim() : '';
  const dismissed = Boolean(available && dismissedVersion && dismissedVersion === rem);
  return {
    available,
    showBanner: available && !dismissed,
    showDrawerReload: available,
    remoteVersion: available ? rem : '',
    label: '发现新版网页 · 点击刷新',
  };
}

const SEMVER_RE = /^[vV]?(\d+)\.(\d+)(?:\.(\d+))?(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$/;
const CONTROL_AND_BIDI_RE = /[\u0000-\u001f\u007f-\u009f\u202a-\u202e\u2066-\u2069]/g;
const CLUSTER_EDGES = new Set(['left', 'right', 'top', 'bottom', '']);
const CLUSTER_REASONS = new Set(['edge', 'manual', 'sensor', '']);

function sanitizeSafeLabel(raw, maxLen = 64) {
  if (typeof raw !== 'string') return '';
  const cleaned = raw.replace(CONTROL_AND_BIDI_RE, '').replace(/\s+/g, ' ').trim();
  if (!cleaned) return '';
  return cleaned.length > maxLen ? cleaned.slice(0, maxLen) : cleaned;
}

function sanitizeSafeId(raw, maxLen = 64) {
  if (typeof raw !== 'string') return '';
  const cleaned = raw.replace(CONTROL_AND_BIDI_RE, '').trim();
  if (!cleaned || cleaned.length > maxLen || /\s/.test(cleaned)) return '';
  return cleaned;
}

function normalizePositiveInt(value, max = 1_000_000) {
  if (typeof value === 'boolean' || value === null || value === undefined || value === '') return 0;
  const num = Number(value);
  if (!Number.isInteger(num) || num < 1 || num > max) return 0;
  return num;
}

function normalizeScreenDimension(value, min, max) {
  if (typeof value === 'boolean' || value === null || value === undefined || value === '') return 0;
  const num = Number(value);
  if (!Number.isFinite(num) || num < min || num > max) return 0;
  return Math.round(num);
}

export function parseSemver(raw) {
  if (typeof raw !== 'string') return null;
  const trimmed = raw.trim();
  if (!trimmed || trimmed.length > 64) return null;
  const match = SEMVER_RE.exec(trimmed);
  if (!match) return null;
  const major = Number.parseInt(match[1], 10);
  const minor = Number.parseInt(match[2], 10);
  const patch = match[3] !== undefined ? Number.parseInt(match[3], 10) : 0;
  if (!Number.isSafeInteger(major) || !Number.isSafeInteger(minor) || !Number.isSafeInteger(patch)) {
    return null;
  }
  const prerelease = match[4] ? match[4].split('.').filter(Boolean) : [];
  const normalized = `${major}.${minor}.${patch}${prerelease.length ? `-${prerelease.join('.')}` : ''}`;
  return { major, minor, patch, prerelease, normalized };
}

export function compareSemver(a, b) {
  const pa = parseSemver(a);
  const pb = parseSemver(b);
  if (!pa || !pb) return null;
  if (pa.major !== pb.major) return pa.major < pb.major ? -1 : 1;
  if (pa.minor !== pb.minor) return pa.minor < pb.minor ? -1 : 1;
  if (pa.patch !== pb.patch) return pa.patch < pb.patch ? -1 : 1;

  const aPre = pa.prerelease;
  const bPre = pb.prerelease;
  if (aPre.length === 0 && bPre.length === 0) return 0;
  if (aPre.length === 0) return 1;
  if (bPre.length === 0) return -1;

  const len = Math.max(aPre.length, bPre.length);
  for (let i = 0; i < len; i++) {
    if (i >= aPre.length) return -1;
    if (i >= bPre.length) return 1;
    const ai = aPre[i];
    const bi = bPre[i];
    if (ai === bi) continue;
    const aNum = /^\d+$/.test(ai);
    const bNum = /^\d+$/.test(bi);
    if (aNum && bNum) {
      const av = Number.parseInt(ai, 10);
      const bv = Number.parseInt(bi, 10);
      if (av !== bv) return av < bv ? -1 : 1;
    } else if (aNum !== bNum) {
      return aNum ? -1 : 1;
    } else {
      return ai < bi ? -1 : 1;
    }
  }
  return 0;
}

export function parseHealthPayload(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
    return { version: '', minAppVersion: '', minHostProtocol: 0 };
  }
  const version = typeof raw.version === 'string' ? raw.version.trim() : '';
  const minAppParsed = parseSemver(raw.minAppVersion);
  const minHostProtocol = normalizePositiveInt(raw.minHostProtocol, 10_000);
  return {
    version,
    minAppVersion: minAppParsed ? minAppParsed.normalized : '',
    minHostProtocol,
  };
}

export function extractHostScreen(info) {
  if (info?.type !== 'host-info') return null;
  const width = normalizeScreenDimension(info.screenWidth, 320, 15360);
  const height = normalizeScreenDimension(info.screenHeight, 240, 8640);
  if (!width || !height) return null;
  return { width, height };
}

export function extractHostVersionInfo(info) {
  if (info?.type !== 'host-info') {
    return { appVersion: '', protocolVersion: 0, updateReadyVersion: '' };
  }
  const appParsed = parseSemver(info.appVersion);
  const readyParsed = parseSemver(info.updateReadyVersion);
  const protocolVersion = normalizePositiveInt(info.protocolVersion, 10_000);
  return {
    appVersion: appParsed ? appParsed.normalized : '',
    protocolVersion,
    updateReadyVersion: readyParsed ? readyParsed.normalized : '',
  };
}

export function deriveHostCompatNotice({
  connected = false,
  hostInfo = null,
  health = null,
} = {}) {
  if (!connected || hostInfo?.type !== 'host-info') {
    return { visible: false, kind: 'none', tone: 'none', text: '', key: '' };
  }
  const hostVer = extractHostVersionInfo(hostInfo);
  const healthInfo = parseHealthPayload(health);

  const protocolOutdated = healthInfo.minHostProtocol > 0
    && hostVer.protocolVersion < healthInfo.minHostProtocol;
  const appVersionOutdated = Boolean(
    healthInfo.minAppVersion
    && hostVer.appVersion
    && compareSemver(hostVer.appVersion, healthInfo.minAppVersion) === -1,
  );

  if (protocolOutdated || appVersionOutdated) {
    return {
      visible: true,
      kind: 'outdated',
      tone: 'warn',
      text: '电脑端 Mypeless 版本过旧，部分功能或连接可能不可用，请在电脑端更新 App',
      key: `outdated:${hostVer.appVersion || 'none'}:${hostVer.protocolVersion}:${healthInfo.minAppVersion}:${healthInfo.minHostProtocol}`,
    };
  }

  if (hostVer.updateReadyVersion) {
    return {
      visible: true,
      kind: 'update-ready',
      tone: 'info',
      text: `电脑端新版本 v${hostVer.updateReadyVersion} 已后台下载完成，请在电脑上重启更新`,
      key: `ready:${hostVer.updateReadyVersion}`,
    };
  }

  return { visible: false, kind: 'none', tone: 'none', text: '', key: '' };
}

function normalizeClusterOS(raw) {
  if (typeof raw !== 'string') return 'unknown';
  const v = raw.trim().toLowerCase();
  if (v === 'macos' || v === 'darwin' || v === 'mac') return 'macos';
  if (v === 'windows' || v === 'win32' || v === 'win') return 'windows';
  if (v === 'linux') return 'linux';
  return 'unknown';
}

export function parseClusterStateMessage(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  if (raw.type !== 'cluster-state') return null;
  const hosts = [];
  const seen = new Set();
  if (Array.isArray(raw.hosts)) {
    for (const item of raw.hosts) {
      if (!item || typeof item !== 'object' || Array.isArray(item)) continue;
      const id = sanitizeSafeId(item.id);
      if (!id || seen.has(id)) continue;
      seen.add(id);
      const name = sanitizeSafeLabel(item.name, 48) || id;
      const width = normalizeScreenDimension(item.width, 320, 15360);
      const height = normalizeScreenDimension(item.height, 240, 8640);
      const x = typeof item.x === 'number' && Number.isFinite(item.x) ? Math.round(item.x) : 0;
      const y = typeof item.y === 'number' && Number.isFinite(item.y) ? Math.round(item.y) : 0;
      const azimuthDeg = typeof item.azimuthDeg === 'number' && Number.isFinite(item.azimuthDeg)
        ? Math.round(item.azimuthDeg * 10) / 10
        : null;
      hosts.push({
        id,
        name,
        os: normalizeClusterOS(item.os),
        online: Boolean(item.online),
        width,
        height,
        x,
        y,
        azimuthDeg,
      });
      if (hosts.length >= 16) break;
    }
  }
  const activeHostId = sanitizeSafeId(raw.activeHostId);
  return {
    type: 'cluster-state',
    enabled: Boolean(raw.enabled),
    activeHostId,
    hosts,
  };
}

export function parseClusterSwitchMessage(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  if (raw.type !== 'cluster-switch') return null;
  const toHostId = sanitizeSafeId(raw.toHostId);
  if (!toHostId) return null;
  const fromHostId = sanitizeSafeId(raw.fromHostId);
  const edgeRaw = typeof raw.edge === 'string' ? raw.edge.trim().toLowerCase() : '';
  const edge = CLUSTER_EDGES.has(edgeRaw) ? edgeRaw : '';
  const reasonRaw = typeof raw.reason === 'string' ? raw.reason.trim().toLowerCase() : '';
  const reason = CLUSTER_REASONS.has(reasonRaw) ? reasonRaw : '';
  return {
    type: 'cluster-switch',
    fromHostId,
    toHostId,
    edge,
    reason,
  };
}

export function buildSwitchHostMessage(hostId, reason = 'manual') {
  const safeId = sanitizeSafeId(hostId);
  if (!safeId) return null;
  const safeReason = CLUSTER_REASONS.has(reason) && reason ? reason : 'manual';
  return {
    type: 'switch-host',
    hostId: safeId,
    reason: safeReason,
  };
}

export function getActiveClusterHost(clusterState) {
  if (!clusterState || !Array.isArray(clusterState.hosts) || clusterState.hosts.length === 0) {
    return null;
  }
  if (clusterState.activeHostId) {
    const matched = clusterState.hosts.find(host => host.id === clusterState.activeHostId);
    if (matched) return matched;
  }
  return null;
}

export function shouldShowClusterBar(clusterState) {
  return Boolean(
    clusterState
    && clusterState.enabled
    && Array.isArray(clusterState.hosts)
    && clusterState.hosts.length > 1,
  );
}

export function parsePairingInput(raw) {
  if (typeof raw !== 'string') return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const direct = trimmed.toLowerCase();
  if (pairingCode.test(direct)) return direct;

  const hashIndex = trimmed.indexOf('#');
  const queryCandidates = [];
  if (hashIndex !== -1) {
    const fragment = trimmed.slice(hashIndex + 1).trim();
    const directFragment = fragment.toLowerCase();
    if (pairingCode.test(directFragment)) return directFragment;
    const ampIndex = fragment.indexOf('&');
    if (ampIndex !== -1) {
      const head = fragment.slice(0, ampIndex).trim().toLowerCase();
      if (pairingCode.test(head)) return head;
    }
    queryCandidates.push(fragment);
  }
  const queryIndex = trimmed.indexOf('?');
  if (queryIndex !== -1) {
    const end = hashIndex > queryIndex ? hashIndex : trimmed.length;
    queryCandidates.push(trimmed.slice(queryIndex + 1, end));
  }
  queryCandidates.push(trimmed);

  for (const candidate of queryCandidates) {
    const value = new URLSearchParams(candidate).get('id')?.trim().toLowerCase();
    if (pairingCode.test(value ?? '')) return value;
  }
  return null;
}

export function frameLevel(buffer) {
  if (!buffer) return 0;
  const samples = ArrayBuffer.isView(buffer)
    ? new Int16Array(buffer.buffer, buffer.byteOffset, Math.floor(buffer.byteLength / 2))
    : new Int16Array(buffer);
  if (!samples.length) return 0;
  let sum = 0;
  for (let i = 0; i < samples.length; i++) {
    const normalized = samples[i] / 32768;
    sum += normalized * normalized;
  }
  const rms = Math.sqrt(sum / samples.length);
  if (rms <= 1e-5) return 0;
  const db = 20 * Math.log10(rms);
  const clamped = (db + 54) / 48;
  return Math.max(0, Math.min(1, clamped));
}

export function smoothLevel(previous, next) {
  const safePrev = Number.isFinite(previous) ? previous : 0;
  const safeNext = Number.isFinite(next) ? Math.max(0, Math.min(1, next)) : 0;
  const weight = safeNext > safePrev ? 0.68 : 0.22;
  const blended = safePrev + (safeNext - safePrev) * weight;
  return blended < 0.015 ? 0 : Math.min(1, blended);
}

export function activeBarCount(level, bars = METER_BARS) {
  if (!Number.isFinite(level) || level <= 0) return 0;
  return Math.max(0, Math.min(bars, Math.round(level * bars)));
}

const WAKE_LABELS = {
  idle: '连麦自动开启',
  active: '屏幕常亮已开启',
  disabled: '已关闭',
  paused: '常亮已暂停，切回或轻点恢复',
  'needs-gesture': '需轻点激活',
  unsupported: '浏览器不支持常亮',
  unavailable: '常亮未生效，可轻点重试',
};

export function normalizeTheme(value) {
  if (value === 'light' || value === 'dark' || value === 'auto') return value;
  return DEFAULT_THEME;
}

export function resolveEffectiveTheme(pref = DEFAULT_THEME, systemPrefersLight = false) {
  const mode = normalizeTheme(pref);
  if (mode === 'light' || mode === 'dark') return mode;
  return systemPrefersLight ? 'light' : 'dark';
}

export function readThemePref(storage) {
  try {
    const raw = storage?.getItem?.(THEME_PREF_KEY);
    if (raw === 'light' || raw === 'dark' || raw === 'auto') return raw;
    return DEFAULT_THEME;
  } catch {
    return DEFAULT_THEME;
  }
}

export function writeThemePref(storage, theme) {
  try {
    if (!storage?.setItem) return false;
    storage.setItem(THEME_PREF_KEY, normalizeTheme(theme));
    return true;
  } catch {
    return false;
  }
}

export function toggleTheme(current, systemPrefersLight = false) {
  const mode = normalizeTheme(current);
  if (mode === 'auto') {
    return systemPrefersLight ? 'dark' : 'light';
  }
  if (mode === 'light') {
    return systemPrefersLight ? 'auto' : 'dark';
  }
  return systemPrefersLight ? 'light' : 'auto';
}

export const CONTROL_NOTICE = '当前无控制权，请点击「请求控制」';

export function initialControlState() {
  return {
    isController: true, isRequester: false, controllerDeviceId: '', controllerName: '',
    connectedCount: 1, devices: [], pendingRequest: null,
  };
}

export function handleControlMessage(state, message, now) {
  if (message?.type === 'remote-error' && message.code === 'not_controller') {
    return { state: { ...state, isController: false }, notice: CONTROL_NOTICE };
  }
  if (message?.type !== 'control-state' || typeof message.isController !== 'boolean') return null;
  const text = value => typeof value === 'string' ? value.trim() : '';
  const devices = (Array.isArray(message.devices) ? message.devices : [])
    .filter(device => text(device?.deviceId))
    .map(device => ({
      deviceId: text(device.deviceId), deviceName: text(device.deviceName),
      isController: device.isController === true,
    }));
  const controllerDeviceId = text(message.controllerDeviceId) || devices.find(device => device.isController)?.deviceId || '';
  const deviceName = id => devices.find(device => device.deviceId === id)?.deviceName || '其他设备';
  const disambiguate = entries => {
    const counts = new Map();
    entries.forEach(item => counts.set(item.deviceName, (counts.get(item.deviceName) || 0) + 1));
    return entries.map(item => {
      if (!item.deviceName || counts.get(item.deviceName) < 2) return item;
      const id = item.deviceId;
      let size = 4;
      while (size < id.length) {
        const suffix = id.slice(-size);
        if (!entries.some(other => other !== item && other.deviceName === item.deviceName && other.deviceId.slice(-size) === suffix)) break;
        size += 2;
      }
      return { ...item, deviceName: `${item.deviceName} · ${id.slice(-Math.min(size, id.length))}` };
    });
  };
  const uniqueDevices = disambiguate(devices);
  const pending = message.pendingRequest;
  let pendingRequest = null;
  if (text(pending?.deviceId) && Number.isFinite(pending.remainingMs)) {
    const totalMs = Number.isFinite(pending.totalMs) && pending.totalMs > 0 ? pending.totalMs : 3000;
    const remainingMs = Math.max(0, Math.min(totalMs, pending.remainingMs));
    const deviceId = text(pending.deviceId);
    pendingRequest = {
      deviceId, deviceName: disambiguate([{ deviceId, deviceName: text(pending.deviceName) || deviceName(deviceId), isController: false }, ...uniqueDevices])[0].deviceName,
      totalMs, remainingMs, expiresAt: now + remainingMs,
    };
  }
  return {
    state: {
      isController: message.isController,
      isRequester: !message.isController && message.isRequester === true && Boolean(pendingRequest),
      controllerDeviceId, controllerName: text(message.controllerName) || deviceName(controllerDeviceId),
      connectedCount: Math.max(1, devices.length, Number.isSafeInteger(message.connectedCount) ? message.connectedCount : 0),
      devices: uniqueDevices, pendingRequest,
    },
    notice: !state.isController && message.isController ? '已接管控制权' : '',
  };
}

export function deriveControlBanner(state, now) {
  const { isController, isRequester, controllerName, connectedCount, pendingRequest } = state;
  if (isController && !pendingRequest) return null;
  const remaining = pendingRequest ? Math.max(0, pendingRequest.expiresAt - now) : 0;
  const seconds = Math.ceil(remaining / 1000);
  const nextTick = remaining ? remaining - (seconds - 1) * 1000 : 0;
  const owner = controllerName ? `当前由 ${controllerName} 控制（共 ${connectedCount} 台设备在线）` : CONTROL_NOTICE;
  if (isController) {
    const countdown = seconds ? `${seconds} 秒后自动切换` : '正在切换…';
    return {
      text: `${pendingRequest.deviceName} 正在请求控制，${countdown}`,
      label: '立即让出', command: { type: 'yield-control' }, nextTick,
    };
  }
  if (isRequester) {
    return {
      text: owner, label: seconds ? `${seconds} 秒后切换控制…（取消）` : '正在切换…（取消）',
      command: { type: 'cancel-control-request' }, nextTick,
    };
  }
  return { text: owner, label: '请求控制', command: { type: 'request-control' }, nextTick: 0 };
}

export function themeColorForState({ theme = DEFAULT_THEME, blackout = false, systemPrefersLight = false } = {}) {
  if (blackout) return THEME_COLOR_BLACKOUT;
  return resolveEffectiveTheme(theme, systemPrefersLight) === 'light' ? THEME_COLOR_LIGHT : THEME_COLOR_DARK;
}

export function deriveThemeToggleMeta(theme = DEFAULT_THEME, systemPrefersLight = false) {
  const mode = normalizeTheme(theme);
  const effective = resolveEffectiveTheme(mode, systemPrefersLight);
  const nextTheme = toggleTheme(mode, systemPrefersLight);
  const labels = { auto: '自动', light: '浅色', dark: '深色' };
  const nextLabel = labels[nextTheme];
  const ariaLabel = `当前主题：${labels[mode]}，切换到${nextLabel}`;
  return {
    mode,
    theme: effective,
    nextTheme,
    shortLabel: labels[mode],
    ariaLabel,
    title: ariaLabel,
  };
}

export function readKeepAwakePref(storage) {
  try {
    const raw = storage?.getItem?.(WAKE_PREF_KEY);
    if (raw === '0' || raw === 'false') return false;
    if (raw === '1' || raw === 'true') return true;
    return true;
  } catch {
    return true;
  }
}

export function writeKeepAwakePref(storage, enabled) {
  try {
    if (!storage?.setItem) return false;
    storage.setItem(WAKE_PREF_KEY, enabled ? '1' : '0');
    return true;
  } catch {
    return false;
  }
}

export function decideWakeReleaseRetry({
  keepAwakeEnabled = true,
  hasSession = false,
  visible = true,
  retryCount = 0,
  heldMs = 0,
  maxRetries = WAKE_RETRY_DELAYS_MS.length,
  stableHoldMs = WAKE_STABLE_HOLD_MS,
} = {}) {
  if (!keepAwakeEnabled) {
    return { shouldRetry: false, nextRetryCount: 0, delayMs: 0, fallbackStatus: 'disabled' };
  }
  if (!hasSession) {
    return { shouldRetry: false, nextRetryCount: 0, delayMs: 0, fallbackStatus: 'idle' };
  }
  if (!visible) {
    return { shouldRetry: false, nextRetryCount: 0, delayMs: 0, fallbackStatus: 'paused' };
  }
  const safeMax = Number.isFinite(maxRetries) ? Math.max(0, Math.trunc(maxRetries)) : WAKE_RETRY_DELAYS_MS.length;
  const safeStable = Number.isFinite(stableHoldMs) ? Math.max(0, stableHoldMs) : WAKE_STABLE_HOLD_MS;
  const safeHeld = Number.isFinite(heldMs) ? Math.max(0, heldMs) : 0;
  const effectiveCount = safeHeld >= safeStable ? 0 : Math.max(0, Math.trunc(Number.isFinite(retryCount) ? retryCount : 0));
  if (effectiveCount < safeMax) {
    const delayMs = WAKE_RETRY_DELAYS_MS[Math.min(effectiveCount, WAKE_RETRY_DELAYS_MS.length - 1)] ?? 400;
    return {
      shouldRetry: true,
      nextRetryCount: effectiveCount + 1,
      delayMs,
      fallbackStatus: 'paused',
    };
  }
  return {
    shouldRetry: false,
    nextRetryCount: effectiveCount,
    delayMs: 0,
    fallbackStatus: 'paused',
  };
}

export function createWakeLockController({
  enabled = true,
  getSession = () => null,
  isVisible = () => true,
  hasWakeLockApi = () => Boolean(globalThis.navigator?.wakeLock?.request),
  requestWakeLock = () => globalThis.navigator.wakeLock.request('screen'),
  onStateChange = () => {},
  scheduleTimer = (fn, ms) => setTimeout(fn, ms),
  clearTimer = id => clearTimeout(id),
  now = () => Date.now(),
} = {}) {
  let keepAwakeEnabled = Boolean(enabled);
  let wakeLock = null;
  let wakePending = false;
  let wakeStatus = keepAwakeEnabled ? 'idle' : 'disabled';
  let wakeAcquiredAt = 0;
  let wakeRetryCount = 0;
  let wakeRetryTimer = null;
  let queuedRetry = null; // { fromGesture: boolean, resetRetries: boolean } | null

  function emitChange() {
    onStateChange(getState());
  }

  function getState() {
    return {
      enabled: keepAwakeEnabled,
      status: wakeStatus,
      active: Boolean(wakeLock && !wakeLock.released),
      pending: wakePending,
      needsGesture: Boolean(keepAwakeEnabled && getSession()?.needsWakeGesture),
      retryCount: wakeRetryCount,
    };
  }

  function clearRetryTimer() {
    if (wakeRetryTimer !== null) {
      clearTimer(wakeRetryTimer);
      wakeRetryTimer = null;
    }
  }

  function clearQueuedRetry() {
    queuedRetry = null;
  }

  function release({ nextStatus, notify = false } = {}) {
    clearRetryTimer();
    clearQueuedRetry();
    wakeRetryCount = 0;
    wakeAcquiredAt = 0;
    const lock = wakeLock;
    wakeLock = null;
    if (lock && typeof lock.release === 'function') {
      Promise.resolve(lock.release()).catch(() => {});
    }
    const current = getSession();
    if (current) current.needsWakeGesture = false;
    wakeStatus = nextStatus ?? (keepAwakeEnabled ? 'idle' : 'disabled');
    if (notify) emitChange();
  }

  async function request({ fromGesture = false, resetRetries = false } = {}) {
    const current = getSession();
    if (!current || !isVisible()) return getState();

    if (!keepAwakeEnabled) {
      release({ nextStatus: 'disabled', notify: true });
      return getState();
    }

    if (resetRetries || fromGesture) {
      wakeRetryCount = 0;
    }
    clearRetryTimer();

    if (wakeLock?.released) {
      wakeLock = null;
    }
    if (wakeLock) {
      clearQueuedRetry();
      wakeStatus = 'active';
      current.needsWakeGesture = false;
      emitChange();
      return getState();
    }

    if (wakePending) {
      if (fromGesture || resetRetries) {
        queuedRetry = {
          fromGesture: Boolean(queuedRetry?.fromGesture || fromGesture),
          resetRetries: Boolean(queuedRetry?.resetRetries || resetRetries || fromGesture),
        };
      }
      return getState();
    }

    if (!hasWakeLockApi()) {
      clearQueuedRetry();
      wakeStatus = 'unsupported';
      current.needsWakeGesture = false;
      emitChange();
      return getState();
    }

    wakePending = true;
    try {
      const lock = await requestWakeLock();
      if (!keepAwakeEnabled || getSession() !== current || !isVisible()) {
        if (lock && typeof lock.release === 'function') {
          await Promise.resolve(lock.release()).catch(() => {});
        }
        if (!keepAwakeEnabled) {
          wakeStatus = 'disabled';
          const activeSession = getSession();
          if (activeSession) activeSession.needsWakeGesture = false;
          emitChange();
        }
        return getState();
      }
      wakeLock = lock;
      wakeAcquiredAt = now();
      wakeStatus = 'active';
      current.needsWakeGesture = false;
      clearQueuedRetry();
      emitChange();
      lock.addEventListener?.('release', () => {
        if (wakeLock !== lock) return;
        const heldMs = wakeAcquiredAt ? Math.max(0, now() - wakeAcquiredAt) : 0;
        wakeLock = null;
        wakeAcquiredAt = 0;
        const decision = decideWakeReleaseRetry({
          keepAwakeEnabled,
          hasSession: getSession() === current,
          visible: isVisible(),
          retryCount: wakeRetryCount,
          heldMs,
        });
        wakeRetryCount = decision.nextRetryCount;
        wakeStatus = decision.fallbackStatus;
        if (getSession() === current) emitChange();
        if (decision.shouldRetry) {
          clearRetryTimer();
          wakeRetryTimer = scheduleTimer(() => {
            wakeRetryTimer = null;
            if (getSession() === current && keepAwakeEnabled && isVisible()) {
              void request({ fromGesture: false });
            }
          }, decision.delayMs);
        }
      });
    } catch (error) {
      if (getSession() === current) {
        if (!keepAwakeEnabled) {
          wakeStatus = 'disabled';
          current.needsWakeGesture = false;
        } else if (!fromGesture && error?.name === 'NotAllowedError') {
          wakeStatus = 'needs-gesture';
          current.needsWakeGesture = true;
        } else {
          wakeStatus = 'unavailable';
          current.needsWakeGesture = false;
        }
        emitChange();
      }
    } finally {
      wakePending = false;
      const latest = getSession();
      const pending = queuedRetry;
      queuedRetry = null;
      if (latest && keepAwakeEnabled && isVisible() && (!wakeLock || wakeLock.released)) {
        if (pending) {
          void request(pending);
        } else if (latest !== current) {
          void request({ resetRetries: true });
        }
      }
    }
    return getState();
  }

  function setEnabled(nextEnabled, { fromGesture = false } = {}) {
    keepAwakeEnabled = Boolean(nextEnabled);
    if (!keepAwakeEnabled) {
      release({ nextStatus: 'disabled', notify: true });
      return getState();
    }
    wakeRetryCount = 0;
    wakeStatus = 'idle';
    emitChange();
    if (getSession() && isVisible()) {
      void request({ fromGesture, resetRetries: true });
    }
    return getState();
  }

  function handleVisibilityChange(visible) {
    if (!visible) {
      clearRetryTimer();
      clearQueuedRetry();
      return;
    }
    if (getSession()) {
      void request({ resetRetries: true });
    }
  }

  function handleGesture(eventType) {
    const current = getSession();
    if (!current || !keepAwakeEnabled || !isVisible()) return false;
    if (wakeLock && !wakeLock.released) return false;
    if (wakeStatus === 'unsupported') return false;

    const isClick = eventType === 'click';
    const needsRetry = Boolean(current.needsWakeGesture)
      || wakeStatus === 'needs-gesture'
      || (isClick && (
        wakeStatus === 'unavailable'
        || wakeStatus === 'idle'
        || (wakeStatus === 'paused' && wakeRetryTimer === null)
      ));
    if (!needsRetry) return false;
    if (wakePending && !isClick) return false;

    // On pointerdown, pass fromGesture=false so browsers (e.g. iOS Safari) that only
    // grant user activation on click preserve needs-gesture for the subsequent click.
    // On click, pass fromGesture=true; if pointerdown is still pending, it queues immediately.
    void request({ fromGesture: isClick, resetRetries: true });
    return true;
  }

  return {
    getState,
    get enabled() { return keepAwakeEnabled; },
    get status() { return wakeStatus; },
    get pending() { return wakePending; },
    get active() { return Boolean(wakeLock && !wakeLock.released); },
    request,
    release,
    setEnabled,
    clearRetryTimer,
    handleVisibilityChange,
    handleGesture,
  };
}

export function readAutoBlackoutPref(storage) {
  try {
    const raw = storage?.getItem?.(OLED_PREF_KEY);
    if (raw === '0' || raw === 'false') return false;
    if (raw === '1' || raw === 'true') return true;
    return true;
  } catch {
    return true;
  }
}

export function writeAutoBlackoutPref(storage, enabled) {
  try {
    if (!storage?.setItem) return false;
    storage.setItem(OLED_PREF_KEY, enabled ? '1' : '0');
    return true;
  } catch {
    return false;
  }
}

export function isStandaloneDisplayMode(win = globalThis.window, nav = globalThis.navigator) {
  try {
    if (nav?.standalone === true) return true;
    if (typeof win?.matchMedia === 'function') {
      if (win.matchMedia('(display-mode: standalone)')?.matches) return true;
      if (win.matchMedia('(display-mode: fullscreen)')?.matches) return true;
    }
  } catch {
    // Ignore environments without matchMedia support.
  }
  return false;
}

export function fullscreenTipText({ standalone = false } = {}) {
  return standalone ? FULLSCREEN_TIP_STANDALONE : FULLSCREEN_TIP_DEFAULT;
}

export function getFullscreenElement(doc = globalThis.document) {
  return doc?.fullscreenElement ?? doc?.webkitFullscreenElement ?? null;
}

export function isFullscreenActive(doc = globalThis.document) {
  return Boolean(getFullscreenElement(doc));
}

export function isFullscreenSupported(doc = globalThis.document, target = doc?.documentElement) {
  if (!target) return false;
  if (typeof target.requestFullscreen === 'function' && doc?.fullscreenEnabled !== false) {
    return true;
  }
  if (typeof target.webkitRequestFullscreen === 'function' && doc?.webkitFullscreenEnabled !== false) {
    return true;
  }
  return false;
}

export function requestFullscreenSafe(target = globalThis.document?.documentElement, doc = globalThis.document) {
  if (isFullscreenActive(doc)) {
    return Promise.resolve({ attempted: false, entered: false, alreadyFullscreen: true });
  }
  const el = target ?? doc?.documentElement;
  if (!el) {
    return Promise.resolve({ attempted: false, entered: false, alreadyFullscreen: false });
  }
  let requestFn = null;
  if (typeof el.requestFullscreen === 'function' && doc?.fullscreenEnabled !== false) {
    requestFn = el.requestFullscreen;
  } else if (typeof el.webkitRequestFullscreen === 'function' && doc?.webkitFullscreenEnabled !== false) {
    requestFn = el.webkitRequestFullscreen;
  }
  if (!requestFn) {
    return Promise.resolve({ attempted: false, entered: false, alreadyFullscreen: false });
  }
  try {
    const result = requestFn.call(el);
    if (result && typeof result.then === 'function') {
      return result.then(
        () => ({ attempted: true, entered: true, alreadyFullscreen: false }),
        () => ({ attempted: true, entered: false, alreadyFullscreen: false }),
      );
    }
    return Promise.resolve({ attempted: true, entered: true, alreadyFullscreen: false });
  } catch {
    return Promise.resolve({ attempted: true, entered: false, alreadyFullscreen: false });
  }
}

export function exitFullscreenSafe(doc = globalThis.document) {
  if (!isFullscreenActive(doc)) {
    return Promise.resolve(false);
  }
  const exitFn = typeof doc?.exitFullscreen === 'function'
    ? doc.exitFullscreen
    : typeof doc?.webkitExitFullscreen === 'function'
      ? doc.webkitExitFullscreen
      : null;
  if (!exitFn) {
    return Promise.resolve(false);
  }
  try {
    const result = exitFn.call(doc);
    if (result && typeof result.then === 'function') {
      return result.then(() => true, () => false);
    }
    return Promise.resolve(true);
  } catch {
    return Promise.resolve(false);
  }
}

export function createBlackoutFullscreenController({
  doc = globalThis.document,
  target = doc?.documentElement,
} = {}) {
  let blackoutEnteredFullscreen = false;
  let sawFullscreen = false;
  let requestPending = false;
  let requestToken = 0;

  return {
    get blackoutEnteredFullscreen() {
      return blackoutEnteredFullscreen;
    },

    isFullscreen() {
      return isFullscreenActive(doc);
    },

    isSupported() {
      return isFullscreenSupported(doc, target ?? doc?.documentElement);
    },

    requestOnEnter() {
      const token = ++requestToken;
      if (isFullscreenActive(doc)) {
        blackoutEnteredFullscreen = false;
        sawFullscreen = true;
        requestPending = false;
        return Promise.resolve({ attempted: false, entered: false, alreadyFullscreen: true });
      }
      sawFullscreen = false;
      const el = target ?? doc?.documentElement;
      if (!isFullscreenSupported(doc, el)) {
        blackoutEnteredFullscreen = false;
        requestPending = false;
        return Promise.resolve({ attempted: false, entered: false, alreadyFullscreen: false });
      }

      blackoutEnteredFullscreen = true;
      requestPending = true;
      const promise = requestFullscreenSafe(el, doc);
      return promise.then(result => {
        if (token !== requestToken) {
          if (result.entered && isFullscreenActive(doc)) {
            void exitFullscreenSafe(doc);
          }
          return { ...result, stale: true };
        }
        requestPending = false;
        if (result.entered) {
          blackoutEnteredFullscreen = true;
          if (isFullscreenActive(doc)) sawFullscreen = true;
        } else {
          blackoutEnteredFullscreen = false;
          sawFullscreen = isFullscreenActive(doc);
        }
        return result;
      });
    },

    releaseOnExit() {
      requestToken += 1;
      const shouldExitFullscreen = blackoutEnteredFullscreen;
      blackoutEnteredFullscreen = false;
      sawFullscreen = false;
      requestPending = false;
      if (!shouldExitFullscreen) {
        return Promise.resolve(false);
      }
      return exitFullscreenSafe(doc);
    },

    handleFullscreenChange({ blackoutActive = false } = {}) {
      if (isFullscreenActive(doc)) {
        if (blackoutActive) {
          sawFullscreen = true;
          requestPending = false;
        }
        return { shouldExitBlackout: false };
      }
      const hadFullscreen = sawFullscreen || (blackoutEnteredFullscreen && !requestPending);
      if (!requestPending) {
        blackoutEnteredFullscreen = false;
      }
      sawFullscreen = false;
      if (blackoutActive && hadFullscreen) {
        requestToken += 1;
        blackoutEnteredFullscreen = false;
        requestPending = false;
        return { shouldExitBlackout: true };
      }
      return { shouldExitBlackout: false };
    },
  };
}

export function canEnterBlackout({
  phase = 'idle',
  muted = false,
  hasPairId = true,
  visible = true,
  needsGesture = false,
  needsAudioGesture = false,
  needsWakeGesture = false,
  contextSuspended = false,
  micEnded = false,
  hasError = false,
} = {}) {
  if (!hasPairId || !visible) return false;
  const connected = phase === 'connected' || phase === 'muted';
  if (!connected) return false;
  if (needsGesture || needsAudioGesture || needsWakeGesture || contextSuspended || micEnded || hasError) {
    return false;
  }
  return typeof muted === 'boolean' || muted == null;
}

export function deriveBlackoutState({
  phase = 'idle',
  muted = false,
  hasPairId = true,
  visible = true,
  autoEnabled = true,
  active = false,
  captionActive = false,
  screenActive = false,
  needsGesture = false,
  needsAudioGesture = false,
  needsWakeGesture = false,
  contextSuspended = false,
  micEnded = false,
  hasError = false,
} = {}) {
  const eligible = canEnterBlackout({
    phase,
    muted: Boolean(muted),
    hasPairId,
    visible,
    needsGesture,
    needsAudioGesture,
    needsWakeGesture,
    contextSuspended,
    micEnded,
    hasError,
  });
  const isMuted = Boolean(muted) || phase === 'muted';
  return {
    eligible,
    shouldAutoArm: eligible && Boolean(autoEnabled) && !active && !captionActive && !screenActive,
    shouldStayActive: eligible && Boolean(active),
    shouldExit: Boolean(active) && !eligible,
    showManualButton: eligible,
    tone: isMuted ? 'muted' : 'live',
    statusText: isMuted ? '已静音' : '正在收音 · 局域网直连',
    wakeHintText: '轻点任意位置唤醒',
  };
}

function gcd(a, b) {
  let x = Math.abs(a);
  let y = Math.abs(b);
  while (y !== 0) {
    const t = x % y;
    x = y;
    y = t;
  }
  return x;
}

function chooseStride(total, cols) {
  if (total <= 1) return 1;
  if (total === 77 && cols === 7) return 29;
  const start = Math.max(1, Math.floor(total * 0.37));
  for (let offset = 0; offset < total; offset++) {
    const candidate = ((start + offset) % total) || 1;
    if (gcd(candidate, total) === 1 && (cols <= 1 || candidate % cols !== 0)) {
      return candidate;
    }
  }
  return 1;
}

export function computePixelShift(
  step,
  {
    seed = 0,
    cols = OLED_SHIFT_COLS,
    rows = OLED_SHIFT_ROWS,
    stepX = OLED_SHIFT_STEP_X,
    stepY = OLED_SHIFT_STEP_Y,
  } = {},
) {
  const safeCols = Number.isFinite(cols) ? Math.max(1, Math.trunc(cols)) : OLED_SHIFT_COLS;
  const safeRows = Number.isFinite(rows) ? Math.max(1, Math.trunc(rows)) : OLED_SHIFT_ROWS;
  const safeStepX = Number.isFinite(stepX) ? Math.abs(stepX) : OLED_SHIFT_STEP_X;
  const safeStepY = Number.isFinite(stepY) ? Math.abs(stepY) : OLED_SHIFT_STEP_Y;
  const total = safeCols * safeRows;
  const stride = chooseStride(total, safeCols);
  const safeStep = Number.isFinite(step) ? Math.trunc(step) : 0;
  const safeSeed = Number.isFinite(seed) ? Math.trunc(seed) : 0;
  const index = ((safeSeed + safeStep * stride) % total + total) % total;
  const colIndex = index % safeCols;
  const rowIndex = Math.floor(index / safeCols);
  const col = colIndex - Math.floor(safeCols / 2);
  const row = rowIndex - Math.floor(safeRows / 2);
  return {
    x: col * safeStepX,
    y: row * safeStepY,
    col,
    row,
    index,
  };
}

const HOST_NAME_RE = /^[\p{L}\p{N}][\p{L}\p{N}\p{M}_. -]*$/u;
const IPV4_RE = /^(?:(?:0|[1-9]\d{0,2})\.){3}(?:0|[1-9]\d{0,2})$/;

function sanitizeHostName(raw) {
  if (typeof raw !== 'string') return '';
  const name = raw.trim();
  return name.length > 0 && name.length <= 253 && HOST_NAME_RE.test(name) ? name : '';
}

export function sanitizeLanIP(raw) {
  return typeof raw === 'string' && raw === raw.trim() &&
    IPV4_RE.test(raw) && !raw.startsWith('127.') && lanAddress(raw)
    ? raw
    : '';
}

function extractFirstLanIP(localIPs) {
  if (!Array.isArray(localIPs)) return '';
  return localIPs.find(value => Boolean(sanitizeLanIP(value))) ?? '';
}

export function extractSelectedRemoteLanIP(report) {
  if (!report) return '';
  const entries = typeof report.values === 'function'
    ? Array.from(report.values())
    : Array.isArray(report)
      ? report
      : [];
  if (!entries.length) return '';

  const byId = new Map();
  let selectedPairId = '';
  for (const stat of entries) {
    if (!stat || typeof stat !== 'object') continue;
    if (typeof stat.id === 'string' && stat.id) {
      byId.set(stat.id, stat);
    }
    if (stat.type === 'transport' && typeof stat.selectedCandidatePairId === 'string' && stat.selectedCandidatePairId) {
      selectedPairId = stat.selectedCandidatePairId;
    }
  }

  let pair = selectedPairId ? byId.get(selectedPairId) : null;
  if (!pair) {
    pair = entries.find(
      stat => stat?.type === 'candidate-pair'
        && stat.state === 'succeeded'
        && (stat.selected === true || stat.nominated === true),
    ) ?? null;
  }
  if (!pair || typeof pair.remoteCandidateId !== 'string') return '';

  const remoteCandidate = byId.get(pair.remoteCandidateId);
  if (!remoteCandidate) return '';
  const rawAddress = typeof remoteCandidate.address === 'string' && remoteCandidate.address
    ? remoteCandidate.address
    : typeof remoteCandidate.ip === 'string'
      ? remoteCandidate.ip
      : '';
  return sanitizeLanIP(rawAddress);
}

export function resolveConnectedHostIP(info, { remoteIP = '' } = {}) {
  if (info?.type !== 'host-info') return '';
  return sanitizeLanIP(info.connectedIP)
    || sanitizeLanIP(remoteIP)
    || extractFirstLanIP(info.localIPs);
}

function stripLocalSuffix(host) {
  if (!host) return '';
  const stripped = host.replace(/\.local\.?$/i, '').trim();
  return stripped.length > 0 && stripped.length <= 253 && HOST_NAME_RE.test(stripped) ? stripped : '';
}

export function extractDeviceName(info, { remoteIP = '' } = {}) {
  if (info?.type !== 'host-info') return '';
  const shortHost = stripLocalSuffix(sanitizeHostName(info.hostName));
  if (shortHost) return shortHost;
  return resolveConnectedHostIP(info, { remoteIP });
}

export function formatPageTitle(deviceName) {
  const clean = sanitizeHostName(deviceName);
  return clean ? `Mypeless · ${clean}` : DEFAULT_PAGE_TITLE;
}

export function formatHomeScreenTitle(deviceName) {
  const clean = sanitizeHostName(deviceName);
  return clean ? `Mypeless · ${clean}` : DEFAULT_HOME_TITLE;
}

function normalizeSavedHostEntry(entry) {
  if (!entry || typeof entry !== 'object') return null;
  const id = typeof entry.id === 'string' ? entry.id : '';
  if (!pairingCode.test(id)) return null;
  const hostName = sanitizeHostName(entry.hostName);
  const ip = sanitizeLanIP(entry.ip) || extractFirstLanIP(entry.localIPs);
  const explicitDevice = stripLocalSuffix(sanitizeHostName(entry.deviceName));
  const deviceName = explicitDevice || (hostName ? stripLocalSuffix(hostName) : '') || ip;
  if (!deviceName && !ip) return null;
  const updatedAt = Number.isFinite(entry.updatedAt) && entry.updatedAt >= 0
    ? Math.trunc(entry.updatedAt)
    : 0;
  const rawPort = Number(entry.computePort);
  const computePort = Number.isInteger(rawPort) && rawPort >= 1 && rawPort <= 65535 ? rawPort : 0;
  const normalized = {
    id,
    deviceName: deviceName || ip,
    hostName,
    ip,
    updatedAt,
  };
  if (computePort > 0) {
    normalized.computePort = computePort;
  }
  return normalized;
}

function writeSavedHosts(storage, list) {
  try {
    if (!storage?.setItem) return false;
    storage.setItem(SAVED_HOSTS_KEY, JSON.stringify(list));
    return true;
  } catch {
    return false;
  }
}

export function readSavedHosts(storage) {
  try {
    const raw = storage?.getItem?.(SAVED_HOSTS_KEY);
    if (!raw || typeof raw !== 'string') return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    const seen = new Set();
    const result = [];
    for (const item of parsed) {
      const normalized = normalizeSavedHostEntry(item);
      if (!normalized || seen.has(normalized.id)) continue;
      seen.add(normalized.id);
      result.push(normalized);
      if (result.length >= MAX_SAVED_HOSTS) break;
    }
    return result;
  } catch {
    return [];
  }
}

export function upsertSavedHost(storage, entry) {
  const current = readSavedHosts(storage);
  const normalized = normalizeSavedHostEntry(entry);
  if (!normalized) return current;
  const next = [normalized, ...current.filter(item => item.id !== normalized.id)].slice(0, MAX_SAVED_HOSTS);
  writeSavedHosts(storage, next);
  return next;
}

export function removeSavedHost(storage, id) {
  const current = readSavedHosts(storage);
  if (typeof id !== 'string' || !pairingCode.test(id)) return current;
  const next = current.filter(item => item.id !== id);
  if (next.length !== current.length) {
    writeSavedHosts(storage, next);
  }
  return next;
}

export function formatHostInfo(info, { remoteIP = '' } = {}) {
  if (info?.type !== 'host-info') return '';
  const host = sanitizeHostName(info.hostName);
  const ip = resolveConnectedHostIP(info, { remoteIP });
  const details = [host, ip].filter(Boolean).join(' · ');
  return details ? `已连接电脑：${details}` : '';
}

const NON_AUTO_RECONNECT_PHASES = new Set([
  'replaced',
  'access-pending',
  'access-denied',
  'access-kicked',
  'room-busy',
  'gesture',
]);

export function isNonAutoReconnectPhase(phase) {
  return NON_AUTO_RECONNECT_PHASES.has(phase);
}

export function renderConnectedHost(phase, hostText, ...targets) {
  const text = phase === 'connected' ? hostText ?? '' : '';
  for (const target of targets) {
    target.textContent = text;
    target.hidden = !text;
  }
}

export function deriveViewModel({
  phase = 'idle',
  muted = false,
  hasConnectedOnce = false,
  needsAudioGesture = false,
  needsWakeGesture = false,
  keepAwakeEnabled = true,
  wakeStatus = 'idle',
  hasPairId = true,
  visible = true,
  contextSuspended = false,
  micEnded = false,
  hasError = false,
} = {}) {
  const wakeEnabled = Boolean(keepAwakeEnabled);
  const effectiveWakeStatus = wakeEnabled ? wakeStatus : 'disabled';
  const effectiveNeedsWakeGesture = wakeEnabled && Boolean(needsWakeGesture);
  const wakeLabel = WAKE_LABELS[effectiveWakeStatus] ?? WAKE_LABELS.idle;
  const showWakeDisabledNotice = !wakeEnabled;
  const wakeDisabledNotice = showWakeDisabledNotice ? WAKE_DISABLED_NOTICE : '';
  const active = phase === 'waiting' || phase === 'connected';
  const showWakeRetryButton = active && wakeEnabled && (
    effectiveWakeStatus === 'needs-gesture'
    || effectiveWakeStatus === 'unavailable'
    || effectiveWakeStatus === 'paused'
  );
  const wakeRetryLabel = effectiveWakeStatus === 'needs-gesture'
    ? '轻点激活屏幕常亮'
    : '重新尝试开启屏幕常亮';
  const showResumeBanner = active && (Boolean(needsAudioGesture) || effectiveNeedsWakeGesture);
  const showBlackoutButton = canEnterBlackout({
    phase,
    muted,
    hasPairId,
    visible,
    needsAudioGesture,
    needsWakeGesture: effectiveNeedsWakeGesture,
    contextSuspended,
    micEnded,
    hasError,
  });
  const resumeBannerLabel = needsAudioGesture
    ? (wakeEnabled ? '轻点一下，开启麦克风并激活屏幕常亮' : '轻点一下，开启麦克风')
    : '轻点一下，激活屏幕常亮（防锁屏断麦）';
  const gesturePrimaryLabel = wakeEnabled
    ? '轻点一下，开启麦克风并激活屏幕常亮'
    : '轻点一下，开启麦克风';

  const wakeMeta = {
    wakeStatus: effectiveWakeStatus,
    wakeLabel,
    showWakeDisabledNotice,
    wakeDisabledNotice,
    showWakeRetryButton,
    wakeRetryLabel,
  };

  if (phase === 'connecting') {
    return {
      tone: 'connecting',
      statusLabel: '正在连接',
      showPrimaryAction: true,
      primaryLabel: '正在连接…',
      primaryDisabled: true,
      primaryVariant: 'primary',
      showLiveControls: false,
      showBlackoutButton: false,
      muteLabel: '暂停静音',
      showDisconnect: true,
      showResumeBanner: false,
      resumeBannerLabel,
      ...wakeMeta,
    };
  }

  if (phase === 'gesture') {
    return {
      tone: 'warn',
      statusLabel: '等待轻点开启',
      showPrimaryAction: true,
      primaryLabel: gesturePrimaryLabel,
      primaryDisabled: false,
      primaryVariant: 'attention',
      showLiveControls: false,
      showBlackoutButton: false,
      muteLabel: '暂停静音',
      showDisconnect: false,
      showResumeBanner: false,
      resumeBannerLabel,
      ...wakeMeta,
    };
  }

  if (phase === 'waiting') {
    return {
      tone: muted ? 'muted' : 'waiting',
      statusLabel: muted ? '已静音' : '等待电脑开启',
      showPrimaryAction: false,
      primaryLabel: '连接麦克风',
      primaryDisabled: false,
      primaryVariant: 'primary',
      showLiveControls: true,
      showBlackoutButton: false,
      muteLabel: muted ? '恢复收音' : '暂停静音',
      showDisconnect: true,
      showResumeBanner,
      resumeBannerLabel,
      ...wakeMeta,
    };
  }

  if (phase === 'connected') {
    return {
      tone: muted ? 'muted' : 'live',
      statusLabel: muted ? '已静音' : '已连接，正在收音',
      showPrimaryAction: false,
      primaryLabel: '连接麦克风',
      primaryDisabled: false,
      primaryVariant: 'primary',
      showLiveControls: true,
      showBlackoutButton,
      muteLabel: muted ? '恢复收音' : '暂停静音',
      showDisconnect: true,
      showResumeBanner,
      resumeBannerLabel,
      ...wakeMeta,
    };
  }

  if (phase === 'replaced') {
    return {
      tone: 'warn',
      statusLabel: '已断开',
      showPrimaryAction: true,
      primaryLabel: '切回本页连接',
      primaryDisabled: false,
      primaryVariant: 'attention',
      showLiveControls: false,
      showBlackoutButton: false,
      muteLabel: '暂停静音',
      showDisconnect: false,
      showResumeBanner: false,
      resumeBannerLabel,
      ...wakeMeta,
    };
  }

  if (phase === 'access-pending') {
    return {
      tone: 'warn',
      statusLabel: '等待电脑批准',
      showPrimaryAction: true,
      primaryLabel: '重新连接',
      primaryDisabled: false,
      primaryVariant: 'attention',
      showLiveControls: false,
      showBlackoutButton: false,
      muteLabel: '暂停静音',
      showDisconnect: false,
      showResumeBanner: false,
      resumeBannerLabel,
      ...wakeMeta,
    };
  }

  if (phase === 'access-denied') {
    return {
      tone: 'muted',
      statusLabel: '连接被拒绝',
      showPrimaryAction: true,
      primaryLabel: '重新连接',
      primaryDisabled: false,
      primaryVariant: 'primary',
      showLiveControls: false,
      showBlackoutButton: false,
      muteLabel: '暂停静音',
      showDisconnect: false,
      showResumeBanner: false,
      resumeBannerLabel,
      ...wakeMeta,
    };
  }

  if (phase === 'access-kicked') {
    return {
      tone: 'warn',
      statusLabel: '已被电脑断开',
      showPrimaryAction: true,
      primaryLabel: '重新连接',
      primaryDisabled: false,
      primaryVariant: 'attention',
      showLiveControls: false,
      showBlackoutButton: false,
      muteLabel: '暂停静音',
      showDisconnect: false,
      showResumeBanner: false,
      resumeBannerLabel,
      ...wakeMeta,
    };
  }

  if (phase === 'room-busy') {
    return {
      tone: 'warn',
      statusLabel: '连接数已达上限',
      showPrimaryAction: true,
      primaryLabel: '重新连接',
      primaryDisabled: false,
      primaryVariant: 'attention',
      showLiveControls: false,
      showBlackoutButton: false,
      muteLabel: '暂停静音',
      showDisconnect: false,
      showResumeBanner: false,
      resumeBannerLabel,
      ...wakeMeta,
    };
  }

  if (phase === 'disconnected') {
    return {
      tone: 'idle',
      statusLabel: '已断开',
      showPrimaryAction: true,
      primaryLabel: hasConnectedOnce ? '重新连接' : '连接麦克风',
      primaryDisabled: false,
      primaryVariant: 'primary',
      showLiveControls: false,
      showBlackoutButton: false,
      muteLabel: '暂停静音',
      showDisconnect: false,
      showResumeBanner: false,
      resumeBannerLabel,
      ...wakeMeta,
    };
  }

  return {
    tone: 'idle',
    statusLabel: '准备就绪',
    showPrimaryAction: true,
    primaryLabel: '连接麦克风',
    primaryDisabled: false,
    primaryVariant: 'primary',
    showLiveControls: false,
    showBlackoutButton: false,
    muteLabel: '暂停静音',
    showDisconnect: false,
    showResumeBanner: false,
    resumeBannerLabel,
    ...wakeMeta,
  };
}

export const KEY_REPEAT_INITIAL_DELAY_MS = 380;
export const KEY_REPEAT_STAGE1_INTERVAL_MS = 85;
export const KEY_REPEAT_STAGE2_INTERVAL_MS = 50;
export const KEY_REPEAT_STAGE3_INTERVAL_MS = 32;

export function keyRepeatIntervalMs(repeatElapsedMs) {
  if (!Number.isFinite(repeatElapsedMs) || repeatElapsedMs < 900) {
    return KEY_REPEAT_STAGE1_INTERVAL_MS;
  }
  if (repeatElapsedMs < 2000) {
    return KEY_REPEAT_STAGE2_INTERVAL_MS;
  }
  return KEY_REPEAT_STAGE3_INTERVAL_MS;
}

/**
 * Hold-to-repeat key controller with progressive acceleration (380ms hold delay,
 * then 85ms -> 50ms -> 32ms repeat cadence) and automatic stop on failed fire.
 */
export function createKeyRepeater({
  onFire = () => true,
  onStateChange = () => {},
  initialDelayMs = KEY_REPEAT_INITIAL_DELAY_MS,
  scheduleTimer = (fn, ms) => setTimeout(fn, ms),
  clearTimer = id => clearTimeout(id),
  now = () => (typeof performance !== 'undefined' && typeof performance.now === 'function'
    ? performance.now()
    : Date.now()),
} = {}) {
  let active = false;
  let timer = null;
  let repeatStartedAt = 0;
  let count = 0;
  let activePayload = undefined;

  function clearScheduled() {
    if (timer !== null) {
      clearTimer(timer);
      timer = null;
    }
  }

  function stop() {
    const wasActive = active || timer !== null;
    clearScheduled();
    active = false;
    repeatStartedAt = 0;
    count = 0;
    activePayload = undefined;
    if (wasActive) {
      onStateChange(false);
    }
    return wasActive;
  }

  function scheduleNext() {
    if (!active) return;
    const elapsed = repeatStartedAt > 0 ? Math.max(0, now() - repeatStartedAt) : 0;
    const delay = keyRepeatIntervalMs(elapsed);
    timer = scheduleTimer(() => {
      timer = null;
      if (!active) return;
      count += 1;
      const ok = onFire(activePayload, { initial: false, count });
      if (ok === false) {
        stop();
        return;
      }
      scheduleNext();
    }, delay);
  }

  return {
    start(payload) {
      stop();
      count = 1;
      activePayload = payload;
      const ok = onFire(payload, { initial: true, count: 1 });
      if (ok === false) {
        count = 0;
        activePayload = undefined;
        return false;
      }
      active = true;
      onStateChange(true);
      timer = scheduleTimer(() => {
        timer = null;
        if (!active) return;
        repeatStartedAt = now();
        count += 1;
        const repeatOk = onFire(activePayload, { initial: false, count });
        if (repeatOk === false) {
          stop();
          return;
        }
        scheduleNext();
      }, initialDelayMs);
      return true;
    },

    stop,

    isActive() {
      return active;
    },
  };
}

export const HOST_PROBE_TIMEOUT_MS = 1200;

export function isMixedContentTarget(pageProtocol, ip) {
  const proto = String(pageProtocol || '').toLowerCase();
  if (proto !== 'https:') return false;
  const cleanIP = sanitizeLanIP(ip);
  if (!cleanIP) return false;
  return cleanIP !== '127.0.0.1';
}

export function buildHostProbeUrl(host) {
  const ip = sanitizeLanIP(host?.ip);
  const rawPort = Number(host?.computePort);
  const port = Number.isInteger(rawPort) && rawPort >= 1 && rawPort <= 65535 ? rawPort : 0;
  if (!ip || !port) return '';
  return `http://${ip}:${port}/api/compute/route`;
}

export async function probeSavedHost(host, {
  pageProtocol = typeof globalThis.location?.protocol === 'string' ? globalThis.location.protocol : 'https:',
  fetchImpl = typeof globalThis.fetch === 'function' ? globalThis.fetch.bind(globalThis) : null,
  timeoutMs = HOST_PROBE_TIMEOUT_MS,
  signal: externalSignal = null,
  now = () => Date.now(),
} = {}) {
  const id = typeof host?.id === 'string' ? host.id : '';
  const ip = sanitizeLanIP(host?.ip);
  if (!ip) {
    return { id, status: 'unverified', latencyMs: null, reason: 'no-ip' };
  }
  const url = buildHostProbeUrl({ ip, computePort: host?.computePort });
  if (!url) {
    return { id, status: 'unverified', latencyMs: null, reason: 'no-port' };
  }
  if (isMixedContentTarget(pageProtocol, ip)) {
    return { id, status: 'unverified', latencyMs: null, reason: 'mixed-content' };
  }
  if (typeof fetchImpl !== 'function') {
    return { id, status: 'unverified', latencyMs: null, reason: 'no-fetch' };
  }
  if (externalSignal?.aborted) {
    return { id, status: 'unverified', latencyMs: null, reason: 'aborted' };
  }

  const controller = typeof AbortController === 'function' ? new AbortController() : null;
  let timer = null;
  const onExternalAbort = () => controller?.abort();
  if (externalSignal && controller) {
    externalSignal.addEventListener('abort', onExternalAbort, { once: true });
  }
  if (controller && Number.isFinite(timeoutMs) && timeoutMs > 0) {
    timer = setTimeout(() => controller.abort(), timeoutMs);
  }

  const startedAt = now();
  try {
    await fetchImpl(url, {
      method: 'GET',
      mode: 'no-cors',
      cache: 'no-store',
      ...(controller ? { signal: controller.signal } : {}),
    });
    return {
      id,
      status: 'online',
      latencyMs: Math.max(0, Math.round(now() - startedAt)),
      reason: 'ok',
    };
  } catch (err) {
    if (externalSignal?.aborted) {
      return { id, status: 'unverified', latencyMs: null, reason: 'aborted' };
    }
    return {
      id,
      status: 'offline',
      latencyMs: null,
      reason: err?.name === 'AbortError' ? 'timeout' : 'network-error',
    };
  } finally {
    if (timer !== null) clearTimeout(timer);
    if (externalSignal && controller) {
      externalSignal.removeEventListener('abort', onExternalAbort);
    }
  }
}

export async function probeSavedHosts(hosts, {
  onProgress = null,
  ...options
} = {}) {
  const list = Array.isArray(hosts) ? hosts : [];
  if (list.length === 0) return [];
  return Promise.all(list.map(async host => {
    const result = await probeSavedHost(host, options);
    if (typeof onProgress === 'function') {
      try {
        onProgress(result);
      } catch {
        // Ignore UI callback errors during background probing.
      }
    }
    return result;
  }));
}

const PROBE_RANK = Object.freeze({
  online: 0,
  unverified: 1,
  offline: 2,
});

export function sortSavedHostsWithProbe(hosts, probeMap = null, currentId = '') {
  const list = Array.isArray(hosts) ? hosts : [];
  return list
    .map((host, index) => ({ host, index }))
    .sort((a, b) => {
      if (currentId) {
        const aCurrent = a.host.id === currentId ? 0 : 1;
        const bCurrent = b.host.id === currentId ? 0 : 1;
        if (aCurrent !== bCurrent) return aCurrent - bCurrent;
      }
      const aStatus = probeMap?.get?.(a.host.id)?.status ?? 'unverified';
      const bStatus = probeMap?.get?.(b.host.id)?.status ?? 'unverified';
      const aRank = PROBE_RANK[aStatus] ?? 1;
      const bRank = PROBE_RANK[bStatus] ?? 1;
      if (aRank !== bRank) return aRank - bRank;
      return a.index - b.index;
    })
    .map(entry => entry.host);
}

const VOICE_COPY_MAP = Object.freeze({
  zh: Object.freeze({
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
    guideIntro: '按住松手即发 · 轻点持续说话',
    guideTapNudge: '轻点一下即可免持持续说话',
  }),
  en: Object.freeze({
    idleTitle: 'Hold to talk',
    idleSub: 'Tap for hands-free',
    idleAria: 'Hold to talk, or tap for hands-free',
    holdTitle: 'Release to send',
    holdSub: '↑ Slide up to cancel',
    holdAria: 'Release to send, slide up to cancel',
    lockedTitle: 'Tap to stop',
    lockedSub: 'Hands-free listening',
    lockedAria: 'Hands-free listening, tap to stop',
    cancelArmedTitle: 'Release to cancel',
    cancelArmedAria: 'Release to cancel dictation',
    mutedTitle: 'Muted',
    mutedSub: 'Tap to unmute',
    mutedAria: 'Muted, tap to unmute and talk',
    guideIntro: 'Hold to send · Tap for hands-free',
    guideTapNudge: 'Tap once for hands-free',
  }),
});

export function getVoiceCopy(lang = 'zh') {
  const isEn = typeof lang === 'string' && lang.trim().toLowerCase().startsWith('en');
  return isEn ? VOICE_COPY_MAP.en : VOICE_COPY_MAP.zh;
}

function normalizeGuideCount(value) {
  if (!Number.isFinite(value)) return 0;
  return Math.max(0, Math.min(99, Math.trunc(value)));
}

export function readVoiceGuideState(storage) {
  const fallback = { seen: false, holdCount: 0, tapCount: 0, tapNudgeSeen: false };
  try {
    const raw = storage?.getItem?.(VOICE_GUIDE_KEY);
    if (!raw) return fallback;
    if (raw === '1' || raw === 'true') {
      return { ...fallback, seen: true };
    }
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return fallback;
    return {
      seen: Boolean(parsed.seen),
      holdCount: normalizeGuideCount(Number(parsed.holdCount)),
      tapCount: normalizeGuideCount(Number(parsed.tapCount)),
      tapNudgeSeen: Boolean(parsed.tapNudgeSeen),
    };
  } catch {
    return fallback;
  }
}

export function writeVoiceGuideState(storage, state) {
  try {
    if (!storage?.setItem) return false;
    const payload = {
      seen: Boolean(state?.seen),
      holdCount: normalizeGuideCount(Number(state?.holdCount)),
      tapCount: normalizeGuideCount(Number(state?.tapCount)),
      tapNudgeSeen: Boolean(state?.tapNudgeSeen),
    };
    storage.setItem(VOICE_GUIDE_KEY, JSON.stringify(payload));
    return true;
  } catch {
    return false;
  }
}

export function createVoiceGuideController({
  storage = null,
  lang = 'zh',
  introMs = VOICE_GUIDE_DURATION_MS,
  nudgeMs = VOICE_GUIDE_NUDGE_DURATION_MS,
  scheduleTimer = (fn, ms) => setTimeout(fn, ms),
  clearTimer = id => clearTimeout(id),
  onChange = () => {},
} = {}) {
  const copy = getVoiceCopy(lang);
  const safeIntroMs = Number.isFinite(introMs) && introMs > 0 ? Math.trunc(introMs) : VOICE_GUIDE_DURATION_MS;
  const safeNudgeMs = Number.isFinite(nudgeMs) && nudgeMs > 0 ? Math.trunc(nudgeMs) : VOICE_GUIDE_NUDGE_DURATION_MS;
  let state = readVoiceGuideState(storage);
  let visible = false;
  let kind = 'none'; // 'none' | 'intro' | 'nudge'
  let text = '';
  let hideTimer = null;

  function clearHideTimer() {
    if (hideTimer !== null) {
      clearTimer(hideTimer);
      hideTimer = null;
    }
  }

  function isSettled() {
    return state.holdCount >= 2 && state.tapCount >= 2;
  }

  function getSnapshot() {
    return {
      visible,
      kind,
      text,
      settled: isSettled(),
      seen: state.seen,
      holdCount: state.holdCount,
      tapCount: state.tapCount,
      tapNudgeSeen: state.tapNudgeSeen,
    };
  }

  function emit() {
    onChange(getSnapshot());
  }

  function show(nextKind, nextText, durationMs) {
    clearHideTimer();
    visible = true;
    kind = nextKind;
    text = nextText;
    emit();
    hideTimer = scheduleTimer(() => {
      hideTimer = null;
      visible = false;
      kind = 'none';
      text = '';
      emit();
    }, durationMs);
  }

  function dismiss() {
    if (!visible && hideTimer === null) return false;
    clearHideTimer();
    visible = false;
    kind = 'none';
    text = '';
    emit();
    return true;
  }

  return {
    maybeShowIntro({ eligible = true } = {}) {
      if (!eligible || state.seen || visible) return false;
      state = { ...state, seen: true };
      writeVoiceGuideState(storage, state);
      show('intro', copy.guideIntro, safeIntroMs);
      return true;
    },

    dismiss,

    recordUsage(mode, { canShowNudge = true } = {}) {
      if (mode === 'hold') {
        state = {
          ...state,
          seen: true,
          holdCount: normalizeGuideCount(state.holdCount + 1),
        };
        if (canShowNudge && state.holdCount >= 3 && state.tapCount === 0 && !state.tapNudgeSeen) {
          state = { ...state, tapNudgeSeen: true };
          writeVoiceGuideState(storage, state);
          show('nudge', copy.guideTapNudge, safeNudgeMs);
        } else {
          writeVoiceGuideState(storage, state);
          emit();
        }
      } else if (mode === 'tap') {
        state = {
          ...state,
          seen: true,
          tapCount: normalizeGuideCount(state.tapCount + 1),
        };
        writeVoiceGuideState(storage, state);
        emit();
      }
      return getSnapshot();
    },

    isSettled,
    getSnapshot,
  };
}
