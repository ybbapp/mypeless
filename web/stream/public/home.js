import { renderQRCanvas } from './qr.js';
import {
  FALLBACK_WEB_RELEASE,
  detectClientOS,
  getPlatformDownloadInfo,
  isTrustedGitHubLink,
} from './download-data.js';

const copy = {
  zh: {
    pageTitle: 'Mypeless · macOS 原生语音输入与 AI 助手',
    'nav.download': '下载',
    'nav.openMic': '手机麦',
    'hero.title': '开口即输入',
    'hero.subcopy': 'macOS 原生语音输入与 AI 润色。纯 Go，零 WebView。',
    'hero.cta': '下载 macOS 版',
    'hero.allPlatforms': '所有系统',
    'hero.releases': 'Releases',
    'qr.scanEntry': '扫码下载',
    'qr.scanTitle': '扫码下载',
    'qr.zoomHint': '点击放大',
    'qr.modalTitle': '扫码下载 Mypeless',
    'qr.modalDesc': '扫码后自动识别系统进入对应下载，也可手动切换 macOS / Windows / Android / iOS。',
    'qr.openPortal': '打开下载页',
    'qr.copyUrl': '复制链接',
    'qr.copiedUrl': '已复制链接',
    'stage.app': '备忘录',
    'stage.dictate': '听写',
    'stage.polish': 'AI 润色',
    'stage.lan': '手机麦',
    'dictation.heading': '按两下，说完即上屏',
    'dictation.doublePress': '×2',
    'dictation.flowSpeak': '实时流式识别',
    'dictation.flowPause': '停顿自动收口',
    'dictation.flowLandTitle': '上屏',
    'dictation.flowLand': '保留原剪贴板',
    'engines.apple': '离线流式',
    'engines.whisper': '多语种',
    'engines.deepgram': '低延迟',
    'engines.assembly': '高精度',
    'engines.aliyunName': '阿里云',
    'engines.aliyun': '中文优化',
    'engines.volcName': '火山引擎',
    'engines.volc': '中英混说',
    'facts.pureGo': '纯 Go 零 WebView',
    'facts.keychain': '密钥本地托管',
    'facts.sqlite': '本机听写历史',
    'lan.heading': '扫码连手机，音频画面不出内网',
    'lan.trackpad': '无线触控板',
    'lan.keyDictate': '听写',
    'lan.keyApps': '切 App',
    'lan.keyKeys': '键盘',
    'lan.pipBadge': '系统画中画',
    'lan.oledTitle': 'OLED 纯黑收音',
    'lan.tabRemote': '触控遥控',
    'lan.tabPip': '桌面 PiP',
    'lan.tabOled': 'OLED 纯黑',
    'lan.noCloud': '零公网中转 · 浏览器扫码即连',
    'lan.row1Title': '无线手机麦',
    'lan.row1Val': '外接麦原声 · 实时字幕 · 常亮防断',
    'lan.row2Title': '一屏 Mac 遥控',
    'lan.row2Val': '触控板 · 右缘滚动 · 切 App · 虚拟键盘',
    'lan.row3Title': '远程看桌面',
    'lan.row3Val': 'HEVC 硬件编码 · 自适应画质 · iPhone PiP',
    'lan.openMic': '打开局域网手机麦',
    'download.heading': '下载 Mypeless',
    'download.cta': '下载 DMG',
    'download.step1': '拖入「应用程序」',
    'download.step2': '授予麦克风与辅助权限',
    'download.step3': '连按 Control 开说',
    'download.copy': '复制',
    'download.copied': '已复制',
    'download.direct': 'GitHub 源站',
    'download.history': '历史版本',
    'footer.download': '下载',
    'footer.phoneMic': '手机麦',
    metaSuffix: 'Apple Silicon · macOS 13+',
    scenes: {
      dictate: {
        html: '下午三点同步发版清单，确认签名与 DMG 校验无误后上线下载入口。<span class="editor-caret" aria-hidden="true"></span>',
        line: 'Apple Speech · 实时听写中...',
        keys: '<span class="mini-key">Space</span>跳过润色 <span class="mini-key">Esc</span>取消',
        lan: false,
        amp: 1.0,
      },
      polish: {
        html: '<span class="editor-strike">呃那个下午三点同步一下那个发版清单吧</span><span class="editor-fresh">下午三点同步发版清单，确认签名与 DMG 校验无误后上线。</span><span class="editor-caret" aria-hidden="true"></span>',
        line: 'AI 润色完成 · 0.4s',
        keys: '短句零延迟直出 · 支持 OpenAI 兼容模型',
        lan: false,
        amp: 0.4,
      },
      lan: {
        html: '手机连上同一 Wi-Fi 后直接收音，顺手在触控板上滚动页面、切窗口。<span class="editor-caret" aria-hidden="true"></span>',
        line: 'iPhone 手机麦 · 纯内网直连',
        keys: '零公网中转 · 支持 OLED 纯黑与 PiP',
        lan: true,
        amp: 0.85,
      },
    },
  },
  en: {
    pageTitle: 'Mypeless · Native voice input & AI assistant for macOS',
    'nav.download': 'Download',
    'nav.openMic': 'Phone Mic',
    'hero.title': 'Speak. Done.',
    'hero.subcopy': 'Native macOS voice input & AI polish. Pure Go, zero WebView.',
    'hero.cta': 'Download for macOS',
    'hero.allPlatforms': 'All platforms',
    'hero.releases': 'Releases',
    'qr.scanEntry': 'Scan QR',
    'qr.scanTitle': 'Scan QR',
    'qr.zoomHint': 'Click to zoom',
    'qr.modalTitle': 'Scan to Download Mypeless',
    'qr.modalDesc': 'Automatically detects your device OS on scan, or switch manually between macOS, Windows, Android, and iOS.',
    'qr.openPortal': 'Open downloads',
    'qr.copyUrl': 'Copy link',
    'qr.copiedUrl': 'Link copied',
    'stage.app': 'Notes',
    'stage.dictate': 'Dictate',
    'stage.polish': 'AI Polish',
    'stage.lan': 'Phone Mic',
    'dictation.heading': 'Double-tap, speak, land.',
    'dictation.doublePress': '×2',
    'dictation.flowSpeak': 'Live streaming STT',
    'dictation.flowPause': 'Auto-finish pause',
    'dictation.flowLandTitle': 'Insert',
    'dictation.flowLand': 'Clipboard preserved',
    'engines.apple': 'On-device',
    'engines.whisper': 'Multilingual',
    'engines.deepgram': 'Low latency',
    'engines.assembly': 'High accuracy',
    'engines.aliyunName': 'Alibaba Cloud',
    'engines.aliyun': 'CJK tuned',
    'engines.volcName': 'Volcengine',
    'engines.volc': 'Mixed CJK/EN',
    'facts.pureGo': 'Pure Go, no WebView',
    'facts.keychain': 'Keys stay in Keychain',
    'facts.sqlite': 'Local SQLite history',
    'lan.heading': 'Scan to pair. Strictly on your LAN.',
    'lan.trackpad': 'Wireless trackpad',
    'lan.keyDictate': 'Dictate',
    'lan.keyApps': 'Apps',
    'lan.keyKeys': 'Keys',
    'lan.pipBadge': 'System PiP',
    'lan.oledTitle': 'OLED black capture',
    'lan.tabRemote': 'Remote',
    'lan.tabPip': 'Desktop PiP',
    'lan.tabOled': 'OLED Black',
    'lan.noCloud': 'Zero cloud relay · Browser QR pair',
    'lan.row1Title': 'Wireless phone mic',
    'lan.row1Val': 'Raw external mic · Live captions · Wake lock',
    'lan.row2Title': 'One-screen remote',
    'lan.row2Val': 'Trackpad · App switcher · Media · Keyboard',
    'lan.row3Title': 'Mac desktop viewer',
    'lan.row3Val': 'HEVC hardware encode · Auto quality · PiP',
    'lan.openMic': 'Open LAN phone mic',
    'download.heading': 'Download Mypeless',
    'download.cta': 'Download DMG',
    'download.step1': 'Drag into Applications',
    'download.step2': 'Grant Mic & Accessibility',
    'download.step3': 'Double-tap Control to speak',
    'download.copy': 'Copy',
    'download.copied': 'Copied',
    'download.direct': 'GitHub direct',
    'download.history': 'All releases',
    'footer.download': 'Download',
    'footer.phoneMic': 'Phone Mic',
    metaSuffix: 'Apple Silicon · macOS 13+',
    scenes: {
      dictate: {
        html: 'Review the release checklist at 3 PM, verify the DMG signature, then ship the download portal.<span class="editor-caret" aria-hidden="true"></span>',
        line: 'Apple Speech · Listening...',
        keys: '<span class="mini-key">Space</span>Skip polish <span class="mini-key">Esc</span>Cancel',
        lan: false,
        amp: 1.0,
      },
      polish: {
        html: '<span class="editor-strike">uh so review the release checklist at 3pm and uh</span><span class="editor-fresh">Review the release checklist at 3 PM, verify the DMG signature, and ship.</span><span class="editor-caret" aria-hidden="true"></span>',
        line: 'AI polish · 0.4s',
        keys: 'Local fast-path for short phrases · OpenAI-compatible',
        lan: false,
        amp: 0.4,
      },
      lan: {
        html: 'Paired over local Wi-Fi. Dictate from across the room while switching apps on the trackpad.<span class="editor-caret" aria-hidden="true"></span>',
        line: 'iPhone Mic · Direct LAN WebRTC',
        keys: 'Zero cloud relay · OLED blackout & Desktop PiP',
        lan: true,
        amp: 0.85,
      },
    },
  },
};

const shortcutLabels = {
  control: '⌃ ×2',
  fn: '🌐 ×2',
  cmd: '⌘ ×2',
};

let currentLang = detectInitialLang();
let currentScene = 'dictate';
let currentShortcut = 'control';
let currentPhoneMode = 'remote';
let selectedDownloadOS = detectClientOS();
let latestRelease = FALLBACK_WEB_RELEASE;

function detectInitialLang() {
  try {
    const saved = localStorage.getItem('mypeless.lang');
    if (saved === 'zh' || saved === 'en') return saved;
  } catch {
    // ignore
  }
  return (navigator.language || 'zh').toLowerCase().startsWith('zh') ? 'zh' : 'en';
}

function downloadPortalUrl() {
  return `${window.location.origin}/dl`;
}

function renderReleaseInfo() {
  const info = getPlatformDownloadInfo(latestRelease, selectedDownloadOS, currentLang);

  const heroBtn = document.getElementById('hero-download-btn');
  if (heroBtn) heroBtn.setAttribute('href', info.href);
  const heroLabel = document.getElementById('hero-download-label');
  if (heroLabel) heroLabel.textContent = info.heroCta;

  const heroMeta = document.getElementById('hero-release-meta');
  if (heroMeta) heroMeta.textContent = `${latestRelease.tag || 'v0.2.1'} · ${info.specs}`;

  const heroNotes = document.getElementById('hero-release-notes');
  if (heroNotes && isTrustedGitHubLink(latestRelease.releaseUrl)) heroNotes.href = latestRelease.releaseUrl;

  document.querySelectorAll('.os-tab').forEach(tab => {
    tab.setAttribute('aria-selected', String(tab.dataset.os === selectedDownloadOS));
  });

  const titleEl = document.getElementById('release-title');
  if (titleEl) titleEl.textContent = info.title;

  const specsEl = document.getElementById('release-specs');
  if (specsEl) specsEl.textContent = info.specs;

  const secBtn = document.getElementById('section-download-btn');
  if (secBtn) secBtn.setAttribute('href', info.href);
  const secLabel = document.getElementById('section-download-label');
  if (secLabel) secLabel.textContent = info.cta;

  info.steps.forEach((stepText, idx) => {
    const el = document.getElementById(`download-step-${idx + 1}`);
    if (el) el.textContent = stepText;
  });

  const verifyEl = document.getElementById('verify-cmd');
  if (verifyEl) verifyEl.textContent = info.command;

  const linksEl = document.getElementById('download-links');
  if (linksEl) {
    linksEl.replaceChildren();
    for (const item of info.extraLinks) {
      const a = document.createElement('a');
      a.href = item.href;
      a.textContent = item.label;
      if (item.external) {
        a.target = '_blank';
        a.rel = 'noopener noreferrer';
      }
      linksEl.appendChild(a);
    }
  }
}

function renderScene() {
  const scene = copy[currentLang].scenes[currentScene];
  if (!scene) return;
  const outputEl = document.getElementById('stage-output');
  const lineEl = document.getElementById('capsule-line');
  const keysEl = document.getElementById('capsule-keys');
  const lanBar = document.getElementById('lan-route-bar');

  if (outputEl) outputEl.innerHTML = scene.html;
  if (lineEl) lineEl.textContent = scene.line;
  if (keysEl) keysEl.innerHTML = scene.keys;
  if (lanBar) lanBar.hidden = !scene.lan;

  document.querySelectorAll('[data-scene]').forEach(tab => {
    tab.setAttribute('aria-selected', String(tab.dataset.scene === currentScene));
  });
}

function renderShortcut() {
  const labelEl = document.getElementById('flow-trigger-key');
  if (labelEl) labelEl.textContent = shortcutLabels[currentShortcut] || '⌃ ×2';
  document.querySelectorAll('[data-shortcut]').forEach(btn => {
    btn.setAttribute('aria-pressed', String(btn.dataset.shortcut === currentShortcut));
  });
}

function renderPhoneMode() {
  const screen = document.getElementById('phone-screen');
  if (screen) screen.dataset.mode = currentPhoneMode;
  document.querySelectorAll('[data-phone-view]').forEach(view => {
    view.hidden = view.dataset.phoneView !== currentPhoneMode;
  });
  document.querySelectorAll('[data-phone-mode]').forEach(tab => {
    tab.setAttribute('aria-selected', String(tab.dataset.phoneMode === currentPhoneMode));
  });
}

function applyLanguage(lang) {
  currentLang = lang === 'en' ? 'en' : 'zh';
  document.documentElement.lang = currentLang === 'zh' ? 'zh-CN' : 'en';
  document.title = copy[currentLang].pageTitle;

  try {
    localStorage.setItem('mypeless.lang', currentLang);
  } catch {
    // ignore
  }

  document.querySelectorAll('[data-i18n]').forEach(el => {
    const value = copy[currentLang][el.dataset.i18n];
    if (typeof value === 'string') el.textContent = value;
  });

  document.querySelectorAll('.lang-option').forEach(btn => {
    btn.setAttribute('aria-pressed', String(btn.dataset.lang === currentLang));
  });

  renderScene();
  renderShortcut();
  renderPhoneMode();
  renderReleaseInfo();
}

function initWaveform() {
  const canvas = document.getElementById('capsule-wave');
  if (!canvas) return;
  const ctx = canvas.getContext('2d');
  if (!ctx) return;

  const reduceMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  const barCount = 16;

  function drawFrame(timeMs) {
    const w = canvas.width;
    const h = canvas.height;
    ctx.clearRect(0, 0, w, h);

    const amp = copy[currentLang].scenes[currentScene]?.amp ?? 0.8;
    const gap = w / barCount;
    const barW = Math.max(4, gap * 0.42);
    const t = timeMs * 0.0042;

    for (let i = 0; i < barCount; i++) {
      const envelope = Math.sin((i / (barCount - 1)) * Math.PI);
      const wave = 0.5 + 0.5 * Math.sin(t + i * 0.62) * Math.cos(t * 0.45 - i * 0.31);
      const height = Math.max(8, (10 + wave * 44 * amp) * (0.35 + 0.65 * envelope));
      const x = i * gap + (gap - barW) * 0.5;
      const y = (h - height) * 0.5;

      const grad = ctx.createLinearGradient(0, y, 0, y + height);
      grad.addColorStop(0, '#85f7d8');
      grad.addColorStop(1, '#36d9ae');
      ctx.fillStyle = grad;

      ctx.beginPath();
      ctx.roundRect(x, y, barW, height, barW * 0.5);
      ctx.fill();
    }
  }

  if (reduceMotion) {
    drawFrame(1200);
    return;
  }

  let rafId = 0;
  function tick(now) {
    drawFrame(now);
    rafId = requestAnimationFrame(tick);
  }
  rafId = requestAnimationFrame(tick);

  document.addEventListener('visibilitychange', () => {
    if (document.hidden) cancelAnimationFrame(rafId);
    else rafId = requestAnimationFrame(tick);
  });
}

async function hydrateRelease() {
  try {
    const res = await fetch('/api/release', { headers: { Accept: 'application/json' } });
    if (!res.ok) return;
    const data = await res.json();
    if (data && data.tag) {
      latestRelease = data;
      renderReleaseInfo();
    }
  } catch {
    // Keep fallback metadata
  }
}

function initInteractions() {
  const header = document.getElementById('site-header');
  if (header) {
    const sync = () => { header.dataset.scrolled = String(window.scrollY > 12); };
    sync();
    window.addEventListener('scroll', sync, { passive: true });
  }

  document.querySelectorAll('.lang-option').forEach(btn => {
    btn.addEventListener('click', () => applyLanguage(btn.dataset.lang));
  });

  document.querySelectorAll('[data-scene]').forEach(tab => {
    tab.addEventListener('click', () => {
      currentScene = tab.dataset.scene || 'dictate';
      renderScene();
    });
  });

  document.querySelectorAll('[data-shortcut]').forEach(btn => {
    btn.addEventListener('click', () => {
      currentShortcut = btn.dataset.shortcut || 'control';
      renderShortcut();
    });
  });

  document.querySelectorAll('[data-phone-mode]').forEach(tab => {
    tab.addEventListener('click', () => {
      currentPhoneMode = tab.dataset.phoneMode || 'remote';
      renderPhoneMode();
    });
  });

  document.querySelectorAll('.os-tab').forEach(tab => {
    tab.addEventListener('click', () => {
      if (!tab.dataset.os) return;
      selectedDownloadOS = tab.dataset.os;
      renderReleaseInfo();
    });
  });

  const portalUrl = downloadPortalUrl();
  const heroQr = document.getElementById('hero-qr-canvas');
  const dlQr = document.getElementById('download-qr-canvas');
  const largeQr = document.getElementById('qr-large-canvas');
  if (heroQr) renderQRCanvas(heroQr, portalUrl, { quietZone: 2 });
  if (dlQr) renderQRCanvas(dlQr, portalUrl, { quietZone: 2 });
  if (largeQr) renderQRCanvas(largeQr, portalUrl, { quietZone: 4 });

  const qrUrlEl = document.getElementById('qr-modal-url');
  if (qrUrlEl) qrUrlEl.textContent = portalUrl;

  const qrModal = document.getElementById('qr-modal');
  const qrClose = document.getElementById('qr-modal-close');
  let lastTrigger = null;
  const openQR = trigger => {
    if (!qrModal) return;
    lastTrigger = trigger;
    qrModal.hidden = false;
    qrClose?.focus();
  };
  const closeQR = () => {
    if (!qrModal) return;
    qrModal.hidden = true;
    lastTrigger?.focus();
  };
  ['hero-qr-trigger', 'download-qr-trigger'].forEach(id => {
    const btn = document.getElementById(id);
    btn?.addEventListener('click', () => openQR(btn));
  });
  qrClose?.addEventListener('click', closeQR);
  qrModal?.addEventListener('click', e => {
    if (e.target === qrModal) closeQR();
  });
  document.addEventListener('keydown', e => {
    if (e.key === 'Escape' && qrModal && !qrModal.hidden) closeQR();
  });

  const copyUrlBtn = document.getElementById('qr-copy-url-btn');
  if (copyUrlBtn) {
    let urlTimer = 0;
    copyUrlBtn.addEventListener('click', async () => {
      try {
        await navigator.clipboard.writeText(portalUrl);
        copyUrlBtn.textContent = copy[currentLang]['qr.copiedUrl'];
        clearTimeout(urlTimer);
        urlTimer = window.setTimeout(() => {
          copyUrlBtn.textContent = copy[currentLang]['qr.copyUrl'];
        }, 1600);
      } catch {
        // ignore
      }
    });
  }

  const copyBtn = document.getElementById('copy-verify-btn');
  const cmdEl = document.getElementById('verify-cmd');
  if (copyBtn && cmdEl) {
    let timer = 0;
    copyBtn.addEventListener('click', async () => {
      try {
        await navigator.clipboard.writeText(cmdEl.textContent || '');
        copyBtn.textContent = copy[currentLang]['download.copied'];
        clearTimeout(timer);
        timer = window.setTimeout(() => {
          copyBtn.textContent = copy[currentLang]['download.copy'];
        }, 1600);
      } catch {
        // ignore
      }
    });
  }
}

document.addEventListener('DOMContentLoaded', () => {
  initInteractions();
  applyLanguage(currentLang);
  initWaveform();
  hydrateRelease();
});
