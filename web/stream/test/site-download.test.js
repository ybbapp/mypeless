import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import worker from '../worker.js';
import {
  FALLBACK_RELEASE,
  GITHUB_LATEST_RELEASE_API,
  normalizeReleasePayload,
  resetReleaseCache,
} from '../lib.js';
import { encodeQR } from '../public/qr.js';
import {
  detectClientOS,
  getPlatformDownloadInfo,
  normalizeOS,
} from '../public/download-data.js';
import {
  cycleThemeMode,
  deriveThemeButtonCopy,
  resolveEffectiveTheme,
} from '../public/theme.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const publicDir = path.join(__dirname, '..', 'public');

const sampleGitHubRelease = {
  tag_name: 'v0.2.1',
  published_at: '2026-12-20T08:00:00Z',
  html_url: 'https://github.com/ybbapp/mypeless/releases/tag/v0.2.1',
  assets: [
    {
      name: 'SHA256SUMS.txt',
      size: 91,
      browser_download_url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.1/SHA256SUMS.txt',
    },
    {
      name: 'mypeless-0.2.1-arm64.zip',
      size: 9012345,
      browser_download_url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.1/mypeless-0.2.1-arm64.zip',
    },
    {
      name: 'mypeless-0.2.1-arm64.dmg',
      size: 9123456,
      browser_download_url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.1/mypeless-0.2.1-arm64.dmg',
    },
    {
      name: 'mypeless-setup-0.2.1-amd64.exe',
      size: 5767168,
      browser_download_url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.1/mypeless-setup-0.2.1-amd64.exe',
    },
    {
      name: 'mypeless-win.exe',
      size: 18350080,
      browser_download_url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.1/mypeless-win.exe',
    },
    {
      name: 'install.ps1',
      size: 6963,
      browser_download_url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.1/install.ps1',
    },
    {
      name: 'mypeless-remote-0.2.1.apk',
      size: 57776537,
      browser_download_url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.1/mypeless-remote-0.2.1.apk',
    },
  ],
};

test('normalizeReleasePayload extracts trusted multi-platform assets and rejects untrusted hosts', () => {
  const normalized = normalizeReleasePayload(sampleGitHubRelease);
  assert.deepEqual(normalized, {
    tag: 'v0.2.1',
    version: '0.2.1',
    publishedAt: '2026-12-20T08:00:00Z',
    releaseUrl: 'https://github.com/ybbapp/mypeless/releases/tag/v0.2.1',
    dmg: {
      name: 'mypeless-0.2.1-arm64.zip',
      size: 9012345,
      url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.1/mypeless-0.2.1-arm64.zip',
    },
    platforms: {
      macos: {
        name: 'mypeless-0.2.1-arm64.zip',
        size: 9012345,
        url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.1/mypeless-0.2.1-arm64.zip',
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
    checksumsUrl: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.1/SHA256SUMS.txt',
    source: 'github',
  });

  const untrusted = normalizeReleasePayload({
    ...sampleGitHubRelease,
    assets: [
      {
        name: 'mypeless-0.2.1-arm64.zip',
        size: 123,
        browser_download_url: 'https://evil.example/mypeless-0.2.1-arm64.zip',
      },
    ],
  });
  assert.equal(untrusted, null);
});

test('normalizeReleasePayload prefers zip over dmg, supports zip-only, and falls back to legacy dmg', () => {
  const both = normalizeReleasePayload({
    tag_name: 'v0.3.0',
    assets: [
      {
        name: 'mypeless-0.3.0-arm64.dmg',
        size: 200,
        browser_download_url: 'https://github.com/ybbapp/mypeless/releases/download/v0.3.0/mypeless-0.3.0-arm64.dmg',
      },
      {
        name: 'mypeless-0.3.0-universal.zip',
        size: 180,
        browser_download_url: 'https://github.com/ybbapp/mypeless/releases/download/v0.3.0/mypeless-0.3.0-universal.zip',
      },
      {
        name: 'mypeless-0.3.0-arm64.zip',
        size: 150,
        browser_download_url: 'https://github.com/ybbapp/mypeless/releases/download/v0.3.0/mypeless-0.3.0-arm64.zip',
      },
    ],
  });
  assert.equal(both.platforms.macos.name, 'mypeless-0.3.0-arm64.zip');
  assert.equal(both.dmg.name, 'mypeless-0.3.0-arm64.zip');

  const zipOnly = normalizeReleasePayload({
    tag_name: 'v0.3.1',
    assets: [
      {
        name: 'mypeless-0.3.1-arm64.zip',
        size: 150,
        browser_download_url: 'https://github.com/ybbapp/mypeless/releases/download/v0.3.1/mypeless-0.3.1-arm64.zip',
      },
    ],
  });
  assert.equal(zipOnly.platforms.macos.name, 'mypeless-0.3.1-arm64.zip');

  const dmgOnly = normalizeReleasePayload({
    tag_name: 'v0.2.0',
    assets: [
      {
        name: 'mypeless-0.2.0-arm64.dmg',
        size: 200,
        browser_download_url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.0/mypeless-0.2.0-arm64.dmg',
      },
    ],
  });
  assert.equal(dmgOnly.platforms.macos.name, 'mypeless-0.2.0-arm64.dmg');
  assert.equal(dmgOnly.dmg.name, 'mypeless-0.2.0-arm64.dmg');

  const macZipZh = getPlatformDownloadInfo(zipOnly, 'macos', 'zh');
  assert.match(macZipZh.cta, /ZIP/);
  assert.match(macZipZh.steps[0], /解压/);

  const macZipEn = getPlatformDownloadInfo(zipOnly, 'macos', 'en');
  assert.match(macZipEn.cta, /ZIP/);
  assert.match(macZipEn.steps[0], /Unzip/i);

  const macDmgZh = getPlatformDownloadInfo(dmgOnly, 'macos', 'zh');
  assert.match(macDmgZh.cta, /DMG/);
  assert.match(macDmgZh.steps[0], /DMG/);

  const macDmgEn = getPlatformDownloadInfo(dmgOnly, 'macos', 'en');
  assert.match(macDmgEn.cta, /DMG/);
  assert.match(macDmgEn.steps[0], /DMG/i);
});

test('GET /api/release returns normalized GitHub release and caches subsequent calls', async () => {
  resetReleaseCache();
  let calls = 0;
  const env = {
    FETCH: async url => {
      calls += 1;
      assert.equal(url, GITHUB_LATEST_RELEASE_API);
      return new Response(JSON.stringify(sampleGitHubRelease), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    },
  };

  const first = await worker.fetch(new Request('https://mypeless.ybbapp.com/api/release'), env);
  assert.equal(first.status, 200);
  assert.match(first.headers.get('Cache-Control') || '', /max-age=300/);
  const body = await first.json();
  assert.equal(body.tag, 'v0.2.1');
  assert.equal(body.dmg.name, 'mypeless-0.2.1-arm64.zip');
  assert.equal(body.platforms.macos.name, 'mypeless-0.2.1-arm64.zip');
  assert.equal(body.platforms.windows.name, 'mypeless-setup-0.2.1-amd64.exe');
  assert.equal(body.platforms.android.name, 'mypeless-remote-0.2.1.apk');

  const second = await worker.fetch(new Request('https://mypeless.ybbapp.com/api/release'), env);
  assert.equal(second.status, 200);
  assert.equal(calls, 1, 'second call within TTL should hit cache');

  const methodNotAllowed = await worker.fetch(new Request('https://mypeless.ybbapp.com/api/release', { method: 'POST' }), env);
  assert.equal(methodNotAllowed.status, 405);
});

test('GET /api/release falls back to built-in release metadata when GitHub fails', async () => {
  resetReleaseCache();
  const env = {
    FETCH: async () => new Response('rate limited', { status: 403 }),
  };

  const res = await worker.fetch(new Request('https://mypeless.ybbapp.com/api/release'), env);
  assert.equal(res.status, 200);
  const body = await res.json();
  assert.equal(body.tag, FALLBACK_RELEASE.tag);
  assert.equal(body.dmg.name, FALLBACK_RELEASE.dmg.name);
  assert.equal(body.platforms.windows.name, FALLBACK_RELEASE.platforms.windows.name);
  assert.equal(body.platforms.android.name, FALLBACK_RELEASE.platforms.android.name);
  assert.equal(body.source, 'fallback');
});

test('/download routes stream macOS, Windows, and Android binaries with proper headers', async () => {
  resetReleaseCache();
  const payloadBytes = new Uint8Array([0x4d, 0x59, 0x50, 0x21]);
  const env = {
    FETCH: async (url, init) => {
      if (url === GITHUB_LATEST_RELEASE_API) {
        return new Response(JSON.stringify(sampleGitHubRelease), { status: 200 });
      }
      return new Response(init?.method === 'HEAD' ? null : payloadBytes, {
        status: 200,
        headers: { 'Content-Length': String(payloadBytes.byteLength), ETag: '"abc123"' },
      });
    },
  };

  const cases = [
    ['/download', 'application/zip', 'mypeless-0.2.1-arm64.zip'],
    ['/download/macos', 'application/zip', 'mypeless-0.2.1-arm64.zip'],
    ['/download/latest', 'application/zip', 'mypeless-0.2.1-arm64.zip'],
    ['/download/windows', 'application/vnd.microsoft.portable-executable', 'mypeless-setup-0.2.1-amd64.exe'],
    ['/download/windows/portable', 'application/vnd.microsoft.portable-executable', 'mypeless-win.exe'],
    ['/download/android', 'application/vnd.android.package-archive', 'mypeless-remote-0.2.1.apk'],
  ];

  for (const [route, expectedType, expectedName] of cases) {
    const res = await worker.fetch(new Request(`https://mypeless.ybbapp.com${route}`), env);
    assert.equal(res.status, 200, route);
    assert.equal(res.headers.get('Content-Type'), expectedType, route);
    assert.equal(res.headers.get('Content-Disposition'), `attachment; filename="${expectedName}"`, route);
    assert.equal(res.headers.get('X-Mypeless-Version'), 'v0.2.1', route);
    assert.equal(res.headers.get('X-Content-Type-Options'), 'nosniff', route);
    assert.deepEqual(new Uint8Array(await res.arrayBuffer()), payloadBytes, route);
  }

  const head = await worker.fetch(new Request('https://mypeless.ybbapp.com/download', { method: 'HEAD' }), env);
  assert.equal(head.status, 200);
  assert.equal(head.headers.get('Content-Length'), String(payloadBytes.byteLength));
  assert.equal((await head.arrayBuffer()).byteLength, 0);

  const direct = await worker.fetch(new Request('https://mypeless.ybbapp.com/download/android?direct=1'), env);
  assert.equal(direct.status, 302);
  assert.equal(direct.headers.get('Location'), sampleGitHubRelease.assets[6].browser_download_url);

  const failingEnv = {
    FETCH: async url => {
      if (url === GITHUB_LATEST_RELEASE_API) {
        return new Response(JSON.stringify(sampleGitHubRelease), { status: 200 });
      }
      return new Response('upstream error', { status: 502 });
    },
  };
  const fallbackRedirect = await worker.fetch(new Request('https://mypeless.ybbapp.com/download/windows'), failingEnv);
  assert.equal(fallbackRedirect.status, 302);
  assert.equal(fallbackRedirect.headers.get('Location'), sampleGitHubRelease.assets[3].browser_download_url);

  // Legacy DMG-only release still streams with application/x-apple-diskimage.
  resetReleaseCache();
  const legacyRelease = {
    tag_name: 'v0.2.0',
    assets: [
      {
        name: 'mypeless-0.2.0-arm64.dmg',
        size: payloadBytes.byteLength,
        browser_download_url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.0/mypeless-0.2.0-arm64.dmg',
      },
    ],
  };
  const legacyEnv = {
    FETCH: async url => {
      if (url === GITHUB_LATEST_RELEASE_API) {
        return new Response(JSON.stringify(legacyRelease), { status: 200 });
      }
      return new Response(payloadBytes, {
        status: 200,
        headers: { 'Content-Length': String(payloadBytes.byteLength) },
      });
    },
  };
  const legacyRes = await worker.fetch(new Request('https://mypeless.ybbapp.com/download/macos'), legacyEnv);
  assert.equal(legacyRes.status, 200);
  assert.equal(legacyRes.headers.get('Content-Type'), 'application/x-apple-diskimage');
  assert.equal(legacyRes.headers.get('Content-Disposition'), 'attachment; filename="mypeless-0.2.0-arm64.dmg"');
  resetReleaseCache();

  const postRes = await worker.fetch(new Request('https://mypeless.ybbapp.com/download', { method: 'POST' }), env);
  assert.equal(postRes.status, 405);
});

test('/dl and /downloads serve downloads.html with no-store Cache-Control', async () => {
  const seen = [];
  const env = {
    ASSETS: {
      fetch: async req => {
        seen.push(new URL(req.url).pathname);
        return new Response('<!doctype html><title>Downloads</title>', {
          status: 200,
          headers: { 'Content-Type': 'text/html; charset=utf-8' },
        });
      },
    },
  };

  for (const route of ['/dl', '/dl/', '/downloads', '/downloads/']) {
    const res = await worker.fetch(new Request(`https://mypeless.ybbapp.com${route}`), env);
    assert.equal(res.status, 200, route);
    assert.equal(res.headers.get('Cache-Control'), 'no-cache, no-store, must-revalidate', route);
    assert.equal(res.headers.get('Pragma'), 'no-cache', route);
  }
  assert.deepEqual(seen, ['/downloads', '/downloads', '/downloads', '/downloads']);
});

test('detectClientOS identifies Android, iOS, iPadOS, Windows, macOS, and query overrides', () => {
  assert.equal(
    detectClientOS({ userAgent: 'Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36' }),
    'android',
  );
  assert.equal(
    detectClientOS({ userAgent: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_4 like Mac OS X)' }),
    'ios',
  );
  assert.equal(
    detectClientOS({ userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)', platform: 'MacIntel', maxTouchPoints: 5 }),
    'ios',
  );
  assert.equal(
    detectClientOS({ userAgent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36' }),
    'windows',
  );
  assert.equal(
    detectClientOS({ userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)', platform: 'MacIntel', maxTouchPoints: 0 }),
    'macos',
  );
  assert.equal(
    detectClientOS({ userAgent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64)', queryOS: 'android' }),
    'android',
  );
  assert.equal(normalizeOS('win64'), 'windows');
  assert.equal(normalizeOS('iphone'), 'ios');
});

test('getPlatformDownloadInfo provides valid routes and metadata for all platforms in zh and en', () => {
  const normalized = normalizeReleasePayload(sampleGitHubRelease);
  for (const lang of ['zh', 'en']) {
    const mac = getPlatformDownloadInfo(normalized, 'macos', lang);
    assert.equal(mac.href, '/download/macos');
    assert.match(mac.specs, /mypeless-0\.2\.1-arm64\.zip/);

    const win = getPlatformDownloadInfo(normalized, 'windows', lang);
    assert.equal(win.href, '/download/windows');
    assert.match(win.specs, /mypeless-setup-0\.2\.1-amd64\.exe/);
    assert.ok(win.extraLinks.some(l => l.href === '/download/windows/portable'));

    const android = getPlatformDownloadInfo(normalized, 'android', lang);
    assert.equal(android.href, '/download/android');
    assert.match(android.specs, /mypeless-remote-0\.2\.1\.apk/);

    const ios = getPlatformDownloadInfo(normalized, 'ios', lang);
    assert.equal(ios.href, '/mic');
  }
});

test('encodeQR produces valid ISO/IEC 18004 matrices with intact finder and timing patterns', () => {
  const qr = encodeQR('https://mypeless.ybbapp.com/dl');
  assert.equal(qr.version, 3);
  assert.equal(qr.size, 29);
  assert.equal(qr.modules.length, 29);
  assert.ok(qr.modules.every(row => row.length === 29));

  // Verify 7x7 finder border rings at top-left, top-right, bottom-left
  for (const [top, left] of [[0, 0], [0, qr.size - 7], [qr.size - 7, 0]]) {
    for (let i = 0; i < 7; i++) {
      assert.equal(qr.modules[top][left + i], true);
      assert.equal(qr.modules[top + 6][left + i], true);
      assert.equal(qr.modules[top + i][left], true);
      assert.equal(qr.modules[top + i][left + 6], true);
    }
    assert.equal(qr.modules[top + 3][left + 3], true);
  }
  // Verify alternating timing patterns
  for (let i = 8; i < qr.size - 8; i++) {
    assert.equal(qr.modules[6][i], i % 2 === 0);
    assert.equal(qr.modules[i][6], i % 2 === 0);
  }
  assert.throws(() => encodeQR('x'.repeat(200)), /too long/i);
});

test('new download portal, theme, and QR modules stay CSP-safe (zero innerHTML, .style., inline style=)', () => {
  for (const file of ['qr.js', 'download-data.js', 'downloads.js', 'theme.js']) {
    const src = fs.readFileSync(path.join(publicDir, file), 'utf8');
    assert.doesNotMatch(src, /\.style\./, `${file} must not mutate .style.`);
    assert.doesNotMatch(src, /\binnerHTML\b|\bouterHTML\b|\binsertAdjacentHTML\b/, `${file} must not use innerHTML`);
  }
  const dlHtml = fs.readFileSync(path.join(publicDir, 'downloads.html'), 'utf8');
  assert.doesNotMatch(dlHtml, /\sstyle=/i, 'downloads.html must not contain inline style attributes');
  assert.match(dlHtml, /id="dl-qr-trigger"/);
  assert.match(dlHtml, /id="qr-modal"/);
  assert.match(dlHtml, /id="site-theme-toggle"/);
  assert.match(dlHtml, />Try it<\/span>/);

  const homeHtml = fs.readFileSync(path.join(publicDir, 'index.html'), 'utf8');
  assert.doesNotMatch(homeHtml, /href="#/, 'homepage should not use #xxx anchor links');
  assert.doesNotMatch(homeHtml, /id="download"/, 'download details belong on /dl');
  assert.doesNotMatch(homeHtml, /id="hero-qr-trigger"/);
  assert.doesNotMatch(homeHtml, /id="download-qr-trigger"/);
  assert.match(homeHtml, /href="\/dl"/);
  assert.match(homeHtml, /id="site-theme-toggle"/);
  assert.match(homeHtml, />Try it<\/span>/);

  // Verify shared theme.js auto + smart cycle logic
  assert.equal(resolveEffectiveTheme('auto', true), 'light');
  assert.equal(resolveEffectiveTheme('auto', false), 'dark');
  assert.equal(cycleThemeMode('auto', false), 'light');
  assert.equal(cycleThemeMode('light', false), 'dark');
  assert.equal(cycleThemeMode('dark', false), 'auto');
  assert.equal(cycleThemeMode('auto', true), 'dark');
  assert.equal(cycleThemeMode('dark', true), 'light');
  assert.equal(cycleThemeMode('light', true), 'auto');
  assert.equal(deriveThemeButtonCopy('auto', false, 'zh').shortLabel, '自动');
  assert.equal(deriveThemeButtonCopy('light', false, 'en').shortLabel, 'Light');
});
