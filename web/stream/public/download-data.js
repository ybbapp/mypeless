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
  tag: 'v0.2.1',
  version: '0.2.1',
  releaseUrl: 'https://github.com/ybbapp/mypeless/releases/tag/v0.2.1',
  dmg: {
    name: 'mypeless-0.2.1-arm64.dmg',
    size: 11220000,
    url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.1/mypeless-0.2.1-arm64.dmg',
  },
  platforms: {
    macos: {
      name: 'mypeless-0.2.1-arm64.dmg',
      size: 11220000,
      url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.1/mypeless-0.2.1-arm64.dmg',
    },
    windows: {
      name: 'mypeless-setup-0.2.1-amd64.exe',
      size: 5767168,
      url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.1/mypeless-setup-0.2.1-amd64.exe',
      portable: {
        name: 'mypeless-win.exe',
        size: 18350080,
        url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.1/mypeless-win.exe',
      },
      installScript: {
        name: 'install.ps1',
        size: 6963,
        url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.1/install.ps1',
      },
    },
    android: {
      name: 'mypeless-remote-0.2.1.apk',
      size: 57776537,
      url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.1/mypeless-remote-0.2.1.apk',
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
      const name = winAsset?.name || 'mypeless-setup-0.2.1-amd64.exe';
      const size = formatBytes(winAsset?.size, '5.5 MB');
      const portableSize = formatBytes(winAsset?.portable?.size, '17.5 MB');
      const psCmd = 'irm https://github.com/ybbapp/mypeless/releases/latest/download/install.ps1 | iex';
      return {
        os: 'windows',
        label: 'Windows',
        title: `Mypeless ${tag} · Windows`,
        specs: isEn
          ? `${name} · ${size} · Windows 10/11 (x64) · Auto-update`
          : `${name} · ${size} · Windows 10/11 (64 位) · 支持自动更新`,
        heroCta: isEn ? 'Download for Windows' : '下载 Windows 版',
        cta: isEn ? 'Download Setup (.exe)' : '下载 Windows 安装包',
        href: '/download/windows',
        directHref: '/download/windows?direct=1',
        steps: isEn
          ? ['Run the Setup installer', 'Open from tray & scan QR on phone', 'Enable remote control & voice input']
          : ['运行 Setup 安装向导', '托盘打开配对二维码', '手机扫码即可远控与语音上屏'],
        command: psCmd,
        commandLabel: isEn ? 'PowerShell one-liner' : 'PowerShell 一键安装',
        extraLinks: [
          {
            label: isEn ? `Portable .exe (${portableSize})` : `绿色免安装版 (${portableSize})`,
            href: '/download/windows/portable',
            external: false,
          },
          {
            label: isEn ? 'GitHub direct' : 'GitHub 源站',
            href: '/download/windows?direct=1',
            external: false,
          },
          {
            label: isEn ? 'All releases' : '历史版本',
            href: releaseUrl,
            external: true,
          },
        ],
      };
    }

    case 'android': {
      const name = androidAsset?.name || 'mypeless-remote-0.2.1.apk';
      const size = formatBytes(androidAsset?.size, '55.1 MB');
      return {
        os: 'android',
        label: 'Android',
        title: `Mypeless Remote ${tag} · Android`,
        specs: isEn
          ? `${name} · ${size} · Android 8.0+ (arm64 / arm / x64)`
          : `${name} · ${size} · Android 8.0+ · 原生触控板与语音直连`,
        heroCta: isEn ? 'Download for Android' : '下载 Android 版',
        cta: isEn ? 'Download APK' : '下载 Android APK',
        href: '/download/android',
        directHref: '/download/android?direct=1',
        steps: isEn
          ? ['Download and open the APK', 'Allow installing from this browser', 'Scan desktop QR on the same Wi-Fi']
          : ['下载并点击打开 APK', '允许浏览器安装应用', '同 Wi-Fi 下扫码连接电脑'],
        command: `adb install -r ${name}`,
        commandLabel: 'ADB',
        extraLinks: [
          {
            label: isEn ? 'Or use Browser Phone Mic' : '免安装：打开浏览器版手机麦',
            href: '/mic',
            external: false,
          },
          {
            label: isEn ? 'GitHub direct' : 'GitHub 源站',
            href: '/download/android?direct=1',
            external: false,
          },
          {
            label: isEn ? 'All releases' : '历史版本',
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
          ? 'Safari PWA (Zero install) · Native iOS local Xcode build'
          : 'Safari 浏览器即开即用（可添加到主屏幕）· 原生版支持本机 Xcode 安装',
        heroCta: isEn ? 'Open iOS Web Remote' : '打开 iOS 手机麦',
        cta: isEn ? 'Open Browser Phone Mic' : '立即打开手机麦 / 遥控器',
        href: '/mic',
        directHref: '/mic',
        steps: isEn
          ? ['Open /mic in Safari on iPhone', 'Tap Share → Add to Home Screen', 'Scan desktop QR on the same Wi-Fi']
          : ['在 iPhone Safari 打开手机麦页面', '点底部分享 →「添加到主屏幕」', '同局域网扫码直连电脑'],
        command: './scripts/install-ios.sh',
        commandLabel: isEn ? 'Native iOS local build' : '原生 iOS 测试机本地安装',
        extraLinks: [
          {
            label: isEn ? 'All GitHub Releases' : '查看所有平台版本',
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
      const name = macAsset?.name || 'mypeless-0.2.1-arm64.dmg';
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
        specs: isEn
          ? `${name} · ${size} · Apple Silicon · macOS 13+`
          : `${name} · ${size} · Apple Silicon · macOS 13+`,
        heroCta: isEn ? 'Download for macOS' : '下载 macOS 版',
        cta: isEn ? 'Download DMG' : '下载 macOS DMG',
        href: '/download/macos',
        directHref: '/download/macos?direct=1',
        steps: isEn
          ? ['Drag into Applications', 'Grant Mic & Accessibility', 'Double-tap Control to speak']
          : ['拖入「应用程序」', '授予麦克风与辅助权限', '连按 Control 开说'],
        command: `shasum -a 256 ~/Downloads/${name}`,
        commandLabel: 'SHA-256',
        extraLinks: links,
      };
    }
  }
}
