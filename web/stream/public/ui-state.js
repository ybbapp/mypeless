import { pairingCode } from './room.js';

export const METER_BARS = 20;

export function parsePairingInput(raw) {
  if (typeof raw !== 'string') return null;
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const direct = trimmed.toLowerCase();
  if (pairingCode.test(direct)) return direct;

  const hashIndex = trimmed.indexOf('#');
  const queryCandidates = [];
  if (hashIndex !== -1) queryCandidates.push(trimmed.slice(hashIndex + 1));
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
  idle: '未开启',
  active: '已开启常亮',
  paused: '后台已暂停，切回自动恢复',
  'needs-gesture': '轻点上方按钮开启常亮',
  unsupported: '当前浏览器不支持，请保持页面在前台',
  unavailable: '暂不可用，请保持页面在前台',
};

export function deriveViewModel({
  phase = 'idle',
  muted = false,
  hasConnectedOnce = false,
  needsAudioGesture = false,
  needsWakeGesture = false,
  wakeStatus = 'idle',
} = {}) {
  const wakeLabel = WAKE_LABELS[wakeStatus] ?? WAKE_LABELS.idle;
  const active = phase === 'waiting' || phase === 'connected';
  const showResumeBanner = active && (needsAudioGesture || needsWakeGesture);
  const resumeBannerLabel = needsAudioGesture
    ? '轻点一下，开启麦克风并保持常亮'
    : '轻点一下，开启屏幕常亮';

  if (phase === 'connecting') {
    return {
      tone: 'connecting',
      statusLabel: '正在连接',
      showPrimaryAction: true,
      primaryLabel: '正在连接…',
      primaryDisabled: true,
      primaryVariant: 'primary',
      showLiveControls: false,
      muteLabel: '暂停静音',
      showDisconnect: true,
      showResumeBanner: false,
      resumeBannerLabel,
      wakeLabel,
    };
  }

  if (phase === 'gesture') {
    return {
      tone: 'warn',
      statusLabel: '等待轻点开启',
      showPrimaryAction: true,
      primaryLabel: '轻点一下，开启麦克风并保持常亮',
      primaryDisabled: false,
      primaryVariant: 'attention',
      showLiveControls: false,
      muteLabel: '暂停静音',
      showDisconnect: false,
      showResumeBanner: false,
      resumeBannerLabel,
      wakeLabel,
    };
  }

  if (phase === 'waiting') {
    return {
      tone: muted ? 'muted' : 'waiting',
      statusLabel: muted ? '已静音' : '等待 Mac 开启',
      showPrimaryAction: false,
      primaryLabel: '连接麦克风',
      primaryDisabled: false,
      primaryVariant: 'primary',
      showLiveControls: true,
      muteLabel: muted ? '恢复收音' : '暂停静音',
      showDisconnect: true,
      showResumeBanner,
      resumeBannerLabel,
      wakeLabel,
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
      muteLabel: muted ? '恢复收音' : '暂停静音',
      showDisconnect: true,
      showResumeBanner,
      resumeBannerLabel,
      wakeLabel,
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
      muteLabel: '暂停静音',
      showDisconnect: false,
      showResumeBanner: false,
      resumeBannerLabel,
      wakeLabel,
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
      muteLabel: '暂停静音',
      showDisconnect: false,
      showResumeBanner: false,
      resumeBannerLabel,
      wakeLabel,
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
    muteLabel: '暂停静音',
    showDisconnect: false,
    showResumeBanner: false,
    resumeBannerLabel,
    wakeLabel,
  };
}
