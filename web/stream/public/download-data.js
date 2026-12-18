// Shared OS detection & multi-platform download metadata for index.html and /dl (downloads.html).
// Pure ES module; CSP-safe (no raw HTML injection or inline style mutation).

export const PLATFORM_ORDER = ['macos', 'windows', 'android', 'ios'];

export function normalizeOS(raw) {
  if (typeof raw !== 'string') return '';
  const value = raw.trim().toLowerCase();
  if (value === 'mac' || value === 'macos' || value === 'osx' || value === 'darwin') return 'macos';
  if (value === 'win' || value === 'windows' || value === 'win32' || value === 'win64') return 'windows';
  if (value === 'android' || value === 'apk') return 'android';
  if (value === 'ios' || value === 'iphone' || value === 'ipad') return 'ios';
  return '';
}

export function detectClientOS({
  userAgent = typeof navigator !== 'undefined' ? navigator.userAgent : '',
  platform = typeof navigator !== 'undefined' ? navigator.platform : '',
  maxTouchPoints = typeof navigator !== 'undefined' ? navigator.maxTouchPoints : 0,
  queryOS = '',
} = {}) {
  const forced = normalizeOS(queryOS);
  if (forced) return forced;

  const ua = String(userAgent || '');
  const plat = String(platform || '');

  if (/Android/i.test(ua)) return 'android';
  if (/iPhone|iPad|iPod/i.test(ua)) return 'ios';
  // iPadOS 13+ Safari reports MacIntel with touch points > 1
  if (/Mac/i.test(plat) && Number(maxTouchPoints) > 1) return 'ios';
  if (/Windows|Win32|Win64|WOW64/i.test(ua) || /Win/i.test(plat)) return 'windows';
  if (/Macintosh|Mac OS X|MacIntel/i.test(ua) || /Mac/i.test(plat)) return 'macos';
  return 'macos';
}

export function formatBytes(bytes, fallback = '') {
  if (!Number.isFinite(bytes) || bytes <= 0) return fallback;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

export function isTrustedGitHubLink(url) {
  return typeof url === 'string' && url.startsWith('https://github.com/ybbapp/mypeless/');
}

export const FALLBACK_WEB_RELEASE = {
  tag: 'v0.2.5',
  version: '0.2.5',
  releaseUrl: 'https://github.com/ybbapp/mypeless/releases/tag/v0.2.5',
  dmg: {
    name: 'mypeless-0.2.5-arm64.dmg',
    size: 12566837,
    url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.5/mypeless-0.2.5-arm64.dmg',
  },
  platforms: {
    macos: {
      name: 'mypeless-0.2.5-arm64.dmg',
      size: 12566837,
      url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.5/mypeless-0.2.5-arm64.dmg',
    },
    windows: {
      name: 'mypeless-setup-0.2.5-amd64.exe',
      size: 5976883,
      url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.5/mypeless-setup-0.2.5-amd64.exe',
      portable: {
        name: 'mypeless-win.exe',
        size: 18874368,
        url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.5/mypeless-win.exe',
      },
      installScript: {
        name: 'install.ps1',
        size: 6963,
        url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.5/install.ps1',
      },
    },
    android: {
      name: 'mypeless-remote-0.2.5.apk',
      size: 59244544,
      url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.5/mypeless-remote-0.2.5.apk',
    },
  },
  checksumsUrl: '',
};

export function getPlatformDownloadInfo(release, osKey, lang = 'zh') {
  const isEn = lang === 'en';
  const rel = release || FALLBACK_WEB_RELEASE;
  const tag = rel.tag || FALLBACK_WEB_RELEASE.tag;
  const releaseUrl = isTrustedGitHubLink(rel.releaseUrl)
    ? rel.releaseUrl
    : 'https://github.com/ybbapp/mypeless/releases/latest';

  const macAsset = rel.platforms?.macos || rel.dmg || FALLBACK_WEB_RELEASE.platforms.macos;
  const winAsset = rel.platforms?.windows || FALLBACK_WEB_RELEASE.platforms.windows;
  const androidAsset = rel.platforms?.android || FALLBACK_WEB_RELEASE.platforms.android;

  switch (osKey) {
    case 'windows': {
      const name = winAsset?.name || 'mypeless-setup-0.2.5-amd64.exe';
      const size = formatBytes(winAsset?.size, '5.5 MB');
      const portableSize = formatBytes(winAsset?.portable?.size, '17.5 MB');
      const psCmd = 'irm https://github.com/ybbapp/mypeless/releases/latest/download/install.ps1 | iex';
      return {
        os: 'windows',
        label: 'Windows',
        title: `Mypeless ${tag} · Windows`,
        specs: isEn
          ? `${name} · ${size} · Win 10/11 (x64)`
          : `${name} · ${size} · Win 10/11 (x64)`,
        heroCta: isEn ? 'Download for Windows' : '下载 Windows 版',
        cta: isEn ? 'Download Setup' : '下载安装包',
        href: '/download/windows',
        directHref: '/download/windows?direct=1',
        steps: isEn
          ? ['Run Setup installer', 'Open QR from tray', 'Scan on phone']
          : ['运行 Setup 安装', '托盘打开二维码', '手机扫码连接'],
        command: psCmd,
        commandLabel: 'PowerShell',
        extraLinks: [
          {
            label: isEn ? `Portable (${portableSize})` : `绿色版 (${portableSize})`,
            href: '/download/windows/portable',
            external: false,
          },
          {
            label: isEn ? 'GitHub direct' : 'GitHub 源站',
            href: '/download/windows?direct=1',
            external: false,
          },
          {
            label: isEn ? 'Releases' : '历史版本',
            href: releaseUrl,
            external: true,
          },
        ],
      };
    }

    case 'android': {
      const name = androidAsset?.name || 'mypeless-remote-0.2.5.apk';
      const size = formatBytes(androidAsset?.size, '55.1 MB');
      return {
        os: 'android',
        label: 'Android',
        title: `Mypeless Remote ${tag} · Android`,
        specs: isEn
          ? `${name} · ${size} · Android 8.0+`
          : `${name} · ${size} · Android 8.0+`,
        heroCta: isEn ? 'Download for Android' : '下载 Android 版',
        cta: isEn ? 'Download APK' : '下载 APK',
        href: '/download/android',
        directHref: '/download/android?direct=1',
        steps: isEn
          ? ['Download & open APK', 'Allow install', 'Scan desktop QR']
          : ['下载并打开 APK', '允许安装应用', '同网扫码连接'],
        command: `adb install -r ${name}`,
        commandLabel: 'ADB',
        extraLinks: [
          {
            label: isEn ? 'Browser Phone Mic' : '浏览器版手机麦',
            href: '/mic',
            external: false,
          },
          {
            label: isEn ? 'GitHub direct' : 'GitHub 源站',
            href: '/download/android?direct=1',
            external: false,
          },
          {
            label: isEn ? 'Releases' : '历史版本',
            href: releaseUrl,
            external: true,
          },
        ],
      };
    }

    case 'ios': {
      return {
        os: 'ios',
        label: 'iOS',
        title: `Mypeless Remote ${tag} · iOS`,
        specs: isEn
          ? 'Safari PWA · Local Xcode install'
          : 'Safari 即开即用 · 本机 Xcode 可装原生版',
        heroCta: isEn ? 'Open Phone Mic' : '打开手机麦',
        cta: isEn ? 'Open Phone Mic' : '打开手机麦',
        href: '/mic',
        directHref: '/mic',
        steps: isEn
          ? ['Open /mic in Safari', 'Add to Home Screen', 'Scan desktop QR']
          : ['Safari 打开手机麦', '添加到主屏幕', '同网扫码连接'],
        command: './scripts/install-ios.sh',
        commandLabel: 'Xcode',
        extraLinks: [
          {
            label: isEn ? 'Releases' : '历史版本',
            href: releaseUrl,
            external: true,
          },
          {
            label: 'GitHub',
            href: 'https://github.com/ybbapp/mypeless',
            external: true,
          },
        ],
      };
    }

    case 'macos':
    default: {
      const name = macAsset?.name || 'mypeless-0.2.5-arm64.zip';
      const isDmg = /\.dmg$/i.test(name);
      const size = formatBytes(macAsset?.size, '10.7 MB');
      const links = [
        {
          label: isEn ? 'GitHub direct' : 'GitHub 源站',
          href: '/download/macos?direct=1',
          external: false,
        },
      ];
      if (isTrustedGitHubLink(rel.checksumsUrl)) {
        links.push({ label: 'SHA256SUMS.txt', href: rel.checksumsUrl, external: true });
      }
      links.push(
        { label: isEn ? 'All releases' : '历史版本', href: releaseUrl, external: true },
        { label: 'Changelog', href: 'https://github.com/ybbapp/mypeless/blob/main/CHANGELOG.md', external: true },
      );
      return {
        os: 'macos',
        label: 'macOS',
        title: `Mypeless ${tag} · macOS`,
        specs: `${name} · ${size} · Apple Silicon · macOS 13+`,
        heroCta: isEn ? 'Download for macOS' : '下载 macOS 版',
        cta: isDmg
          ? (isEn ? 'Download DMG' : '下载 macOS DMG')
          : (isEn ? 'Download ZIP' : '下载 macOS ZIP'),
        href: '/download/macos',
        directHref: '/download/macos?direct=1',
        steps: isDmg
          ? (isEn
            ? ['Open DMG, drag to Applications', 'Grant Mic & Accessibility', 'Double-tap Control to speak']
            : ['打开 DMG 拖入「应用程序」', '授予麦克风与辅助权限', '连按 Control 开说'])
          : (isEn
            ? ['Unzip, drag to Applications', 'Grant Mic & Accessibility', 'Double-tap Control to speak']
            : ['解压后拖入「应用程序」', '授予麦克风与辅助权限', '连按 Control 开说']),
        command: `shasum -a 256 ~/Downloads/${name}`,
        commandLabel: 'SHA-256',
        extraLinks: links,
      };
    }
  }
}
