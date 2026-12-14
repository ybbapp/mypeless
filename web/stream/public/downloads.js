import { renderQRCanvas } from './qr.js';
import { initSiteTheme } from './theme.js';
import {
  FALLBACK_WEB_RELEASE,
  PLATFORM_ORDER,
  detectClientOS,
  getPlatformDownloadInfo,
} from './download-data.js';

const i18n = {
  zh: {
    pageTitle: '下载 Mypeless',
    'nav.home': '首页',
    'nav.openMic': 'Try it',
    'dl.heading': '下载 Mypeless',
    'dl.subcopy': '已匹配当前系统，也可切换平台',
    'dl.allPlatforms': '全部平台',
    'download.copy': '复制',
    'download.copied': '已复制',
    'qr.shareTitle': '二维码',
    'qr.modalTitle': '扫码下载',
    'qr.modalDesc': '自动匹配系统，也可手动切换',
    'qr.copyUrl': '复制链接',
    'qr.copiedUrl': '已复制',
    'qr.close': '关闭',
    'footer.phoneMic': '手机麦',
    detectedBadge: label => `当前系统 · ${label}`,
    selectedBadge: (selected, detected) => `${selected}（当前：${detected}）`,
    currentTag: '当前',
    selectAndDownload: '切换',
  },
  en: {
    pageTitle: 'Download Mypeless',
    'nav.home': 'Home',
    'nav.openMic': 'Try it',
    'dl.heading': 'Download Mypeless',
    'dl.subcopy': 'Matched to your OS. Switch anytime.',
    'dl.allPlatforms': 'All Platforms',
    'download.copy': 'Copy',
    'download.copied': 'Copied',
    'qr.shareTitle': 'QR',
    'qr.modalTitle': 'Scan to download',
    'qr.modalDesc': 'Auto-detects OS · Switchable',
    'qr.copyUrl': 'Copy link',
    'qr.copiedUrl': 'Copied',
    'qr.close': 'Close',
    'footer.phoneMic': 'Phone Mic',
    detectedBadge: label => `Detected · ${label}`,
    selectedBadge: (selected, detected) => `${selected} (Device: ${detected})`,
    currentTag: 'Current',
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
let siteTheme = null;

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
  siteTheme?.syncLabels();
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
  siteTheme = initSiteTheme({ getLang: () => currentLang });
  initInteractions();
  applyLanguage(currentLang);
  hydrateRelease();
});
