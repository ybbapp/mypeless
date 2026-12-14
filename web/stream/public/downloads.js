import { renderQRCanvas } from './qr.js';
import {
  FALLBACK_WEB_RELEASE,
  PLATFORM_ORDER,
  detectClientOS,
  getPlatformDownloadInfo,
} from './download-data.js';

const i18n = {
  zh: {
    pageTitle: '下载 Mypeless · 自动匹配系统',
    'nav.home': '官网首页',
    'nav.openMic': '手机麦',
    'dl.heading': '下载 Mypeless',
    'dl.subcopy': '已为你优先匹配当前设备系统，也可以随时切换到其他平台下载。',
    'dl.allPlatforms': '全部系统下载',
    'download.copy': '复制',
    'download.copied': '已复制',
    'qr.shareTitle': '分享二维码',
    'qr.zoomHint': '点击放大',
    'qr.modalTitle': '扫码下载 Mypeless',
    'qr.modalDesc': '扫码后自动识别系统进入对应下载，也可手动切换 macOS / Windows / Android / iOS。',
    'qr.copyUrl': '复制链接',
    'qr.copiedUrl': '已复制链接',
    'qr.close': '关闭',
    'footer.phoneMic': '手机麦',
    detectedBadge: label => `已自动识别当前系统：${label}`,
    selectedBadge: (selected, detected) => `已选择：${selected}（当前设备：${detected}）`,
    currentTag: '当前设备',
    selectAndDownload: '切换查看',
  },
  en: {
    pageTitle: 'Download Mypeless · Auto-Detected',
    'nav.home': 'Home',
    'nav.openMic': 'Phone Mic',
    'dl.heading': 'Download Mypeless',
    'dl.subcopy': 'Matched to your browser OS automatically. Switch platforms anytime below.',
    'dl.allPlatforms': 'All Platforms',
    'download.copy': 'Copy',
    'download.copied': 'Copied',
    'qr.shareTitle': 'Share QR',
    'qr.zoomHint': 'Tap to zoom',
    'qr.modalTitle': 'Scan to Download Mypeless',
    'qr.modalDesc': 'Automatically opens the download for your device OS, with manual switching for macOS, Windows, Android, and iOS.',
    'qr.copyUrl': 'Copy link',
    'qr.copiedUrl': 'Link copied',
    'qr.close': 'Close',
    'footer.phoneMic': 'Phone Mic',
    detectedBadge: label => `Detected your system: ${label}`,
    selectedBadge: (selected, detected) => `Selected: ${selected} (This device: ${detected})`,
    currentTag: 'This device',
    selectAndDownload: 'Select',
  },
};

function detectInitialLang() {
  try {
    const saved = localStorage.getItem('mypeless.lang');
    if (saved === 'zh' || saved === 'en') return saved;
  } catch {
    // ignore
  }
  return (navigator.language || 'zh').toLowerCase().startsWith('zh') ? 'zh' : 'en';
}

const queryOS = new URLSearchParams(window.location.search).get('os') || '';
const detectedOS = detectClientOS({ queryOS: '' });
let selectedOS = detectClientOS({ queryOS });
let currentLang = detectInitialLang();
let latestRelease = FALLBACK_WEB_RELEASE;

function downloadPortalUrl() {
  return `${window.location.origin}/dl`;
}

function renderPlatformDetails() {
  const dict = i18n[currentLang];
  const info = getPlatformDownloadInfo(latestRelease, selectedOS, currentLang);
  const detectedInfo = getPlatformDownloadInfo(latestRelease, detectedOS, currentLang);

  const badge = document.getElementById('dl-detected-pill');
  if (badge) {
    badge.textContent = selectedOS === detectedOS
      ? dict.detectedBadge(info.label)
      : dict.selectedBadge(info.label, detectedInfo.label);
  }

  document.querySelectorAll('.os-tab').forEach(tab => {
    tab.setAttribute('aria-selected', String(tab.dataset.os === selectedOS));
  });

  const titleEl = document.getElementById('dl-release-title');
  if (titleEl) titleEl.textContent = info.title;

  const specsEl = document.getElementById('dl-release-specs');
  if (specsEl) specsEl.textContent = info.specs;

  const btnEl = document.getElementById('dl-primary-btn');
  if (btnEl) btnEl.setAttribute('href', info.href);

  const btnLabelEl = document.getElementById('dl-primary-btn-label');
  if (btnLabelEl) btnLabelEl.textContent = info.cta;

  info.steps.forEach((stepText, idx) => {
    const stepEl = document.getElementById(`dl-step-${idx + 1}`);
    if (stepEl) stepEl.textContent = stepText;
  });

  const cmdEl = document.getElementById('dl-verify-cmd');
  if (cmdEl) cmdEl.textContent = info.command;

  const linksWrap = document.getElementById('dl-extra-links');
  if (linksWrap) {
    linksWrap.replaceChildren();
    for (const item of info.extraLinks) {
      const a = document.createElement('a');
      a.href = item.href;
      a.textContent = item.label;
      if (item.external) {
        a.target = '_blank';
        a.rel = 'noopener noreferrer';
      }
      linksWrap.appendChild(a);
    }
  }

  renderPlatformMatrix();
}

function renderPlatformMatrix() {
  const dict = i18n[currentLang];
  const container = document.getElementById('dl-matrix');
  if (!container) return;
  container.replaceChildren();

  for (const osKey of PLATFORM_ORDER) {
    const item = getPlatformDownloadInfo(latestRelease, osKey, currentLang);
    const card = document.createElement('article');
    card.className = osKey === selectedOS ? 'dl-os-card dl-os-card-active' : 'dl-os-card';

    const head = document.createElement('div');
    head.className = 'dl-os-card-head';

    const nameEl = document.createElement('strong');
    nameEl.textContent = item.label;
    head.appendChild(nameEl);

    if (osKey === detectedOS) {
      const tag = document.createElement('span');
      tag.className = 'dl-os-badge';
      tag.textContent = dict.currentTag;
      head.appendChild(tag);
    }

    const specs = document.createElement('p');
    specs.className = 'dl-os-card-specs';
    specs.textContent = item.specs;

    const actions = document.createElement('div');
    actions.className = 'dl-os-card-actions';

    const dlLink = document.createElement('a');
    dlLink.className = 'dl-os-link-primary';
    dlLink.href = item.href;
    dlLink.textContent = item.cta;
    actions.appendChild(dlLink);

    if (osKey !== selectedOS) {
      const pickBtn = document.createElement('button');
      pickBtn.type = 'button';
      pickBtn.className = 'dl-os-pick-btn';
      pickBtn.textContent = dict.selectAndDownload;
      pickBtn.addEventListener('click', () => {
        selectedOS = osKey;
        renderPlatformDetails();
        window.scrollTo({ top: 0, behavior: 'smooth' });
      });
      actions.appendChild(pickBtn);
    }

    card.append(head, specs, actions);
    container.appendChild(card);
  }
}

function applyLanguage(lang) {
  currentLang = lang === 'en' ? 'en' : 'zh';
  document.documentElement.lang = currentLang === 'zh' ? 'zh-CN' : 'en';
  document.title = i18n[currentLang].pageTitle;
  try {
    localStorage.setItem('mypeless.lang', currentLang);
  } catch {
    // ignore
  }
  document.querySelectorAll('[data-i18n]').forEach(el => {
    const val = i18n[currentLang][el.dataset.i18n];
    if (typeof val === 'string') el.textContent = val;
  });
  document.querySelectorAll('.lang-option').forEach(btn => {
    btn.setAttribute('aria-pressed', String(btn.dataset.lang === currentLang));
  });
  renderPlatformDetails();
}

function initQRModal() {
  const portalUrl = downloadPortalUrl();
  const miniCanvas = document.getElementById('dl-qr-canvas');
  const largeCanvas = document.getElementById('qr-large-canvas');
  if (miniCanvas) renderQRCanvas(miniCanvas, portalUrl, { quietZone: 2 });
  if (largeCanvas) renderQRCanvas(largeCanvas, portalUrl, { quietZone: 4 });

  const urlEl = document.getElementById('qr-modal-url');
  if (urlEl) urlEl.textContent = portalUrl;

  const modal = document.getElementById('qr-modal');
  const trigger = document.getElementById('dl-qr-trigger');
  const closeBtn = document.getElementById('qr-modal-close');
  const doneBtn = document.getElementById('qr-modal-done');

  const openModal = () => {
    if (!modal) return;
    modal.hidden = false;
    closeBtn?.focus();
  };
  const closeModal = () => {
    if (!modal) return;
    modal.hidden = true;
    trigger?.focus();
  };

  trigger?.addEventListener('click', openModal);
  closeBtn?.addEventListener('click', closeModal);
  doneBtn?.addEventListener('click', closeModal);
  modal?.addEventListener('click', e => {
    if (e.target === modal) closeModal();
  });
  document.addEventListener('keydown', e => {
    if (e.key === 'Escape' && modal && !modal.hidden) closeModal();
  });

  const copyUrlBtn = document.getElementById('qr-copy-url-btn');
  if (copyUrlBtn) {
    let timer = 0;
    copyUrlBtn.addEventListener('click', async () => {
      try {
        await navigator.clipboard.writeText(portalUrl);
        copyUrlBtn.textContent = i18n[currentLang]['qr.copiedUrl'];
        clearTimeout(timer);
        timer = window.setTimeout(() => {
          copyUrlBtn.textContent = i18n[currentLang]['qr.copyUrl'];
        }, 1600);
      } catch {
        // ignore
      }
    });
  }
}

async function hydrateRelease() {
  try {
    const res = await fetch('/api/release', { headers: { Accept: 'application/json' } });
    if (!res.ok) return;
    const data = await res.json();
    if (data && data.tag) {
      latestRelease = data;
      renderPlatformDetails();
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

  document.querySelectorAll('.os-tab').forEach(tab => {
    tab.addEventListener('click', () => {
      if (!tab.dataset.os) return;
      selectedOS = tab.dataset.os;
      renderPlatformDetails();
    });
  });

  const copyBtn = document.getElementById('dl-copy-btn');
  const cmdEl = document.getElementById('dl-verify-cmd');
  if (copyBtn && cmdEl) {
    let timer = 0;
    copyBtn.addEventListener('click', async () => {
      try {
        await navigator.clipboard.writeText(cmdEl.textContent || '');
        copyBtn.textContent = i18n[currentLang]['download.copied'];
        clearTimeout(timer);
        timer = window.setTimeout(() => {
          copyBtn.textContent = i18n[currentLang]['download.copy'];
        }, 1600);
      } catch {
        // ignore
      }
    });
  }

  initQRModal();
}

document.addEventListener('DOMContentLoaded', () => {
  initInteractions();
  applyLanguage(currentLang);
  hydrateRelease();
});
