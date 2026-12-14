import test from 'node:test';
import assert from 'node:assert/strict';

import worker from '../worker.js';
import {
  FALLBACK_RELEASE,
  GITHUB_LATEST_RELEASE_API,
  normalizeReleasePayload,
  resetReleaseCache,
} from '../lib.js';

const sampleGitHubRelease = {
  tag_name: 'v0.2.0',
  published_at: '2026-12-20T08:00:00Z',
  html_url: 'https://github.com/ybbapp/mypeless/releases/tag/v0.2.0',
  assets: [
    {
      name: 'SHA256SUMS.txt',
      size: 91,
      browser_download_url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.0/SHA256SUMS.txt',
    },
    {
      name: 'mypeless-0.2.0-arm64.dmg',
      size: 9123456,
      browser_download_url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.0/mypeless-0.2.0-arm64.dmg',
    },
  ],
};

test('normalizeReleasePayload extracts trusted DMG and checksums assets and rejects untrusted hosts', () => {
  const normalized = normalizeReleasePayload(sampleGitHubRelease);
  assert.deepEqual(normalized, {
    tag: 'v0.2.0',
    version: '0.2.0',
    publishedAt: '2026-12-20T08:00:00Z',
    releaseUrl: 'https://github.com/ybbapp/mypeless/releases/tag/v0.2.0',
    dmg: {
      name: 'mypeless-0.2.0-arm64.dmg',
      size: 9123456,
      url: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.0/mypeless-0.2.0-arm64.dmg',
    },
    checksumsUrl: 'https://github.com/ybbapp/mypeless/releases/download/v0.2.0/SHA256SUMS.txt',
    source: 'github',
  });

  const untrusted = normalizeReleasePayload({
    ...sampleGitHubRelease,
    assets: [
      {
        name: 'mypeless-0.2.0-arm64.dmg',
        size: 123,
        browser_download_url: 'https://evil.example/mypeless-0.2.0-arm64.dmg',
      },
    ],
  });
  assert.equal(untrusted, null);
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
  assert.equal(body.tag, 'v0.2.0');
  assert.equal(body.dmg.name, 'mypeless-0.2.0-arm64.dmg');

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
  assert.equal(body.source, 'fallback');
});

test('/download streams DMG with attachment headers, supports HEAD and ?direct=1, and falls back to 302 on upstream failure', async () => {
  resetReleaseCache();
  const dmgBytes = new Uint8Array([0x64, 0x6d, 0x67, 0x21]);
  const env = {
    FETCH: async (url, init) => {
      if (url === GITHUB_LATEST_RELEASE_API) {
        return new Response(JSON.stringify(sampleGitHubRelease), { status: 200 });
      }
      assert.equal(url, sampleGitHubRelease.assets[1].browser_download_url);
      return new Response(init?.method === 'HEAD' ? null : dmgBytes, {
        status: 200,
        headers: { 'Content-Length': String(dmgBytes.byteLength), ETag: '"abc123"' },
      });
    },
  };

  for (const path of ['/download', '/download/macos', '/download/latest']) {
    const res = await worker.fetch(new Request(`https://mypeless.ybbapp.com${path}`), env);
    assert.equal(res.status, 200, path);
    assert.equal(res.headers.get('Content-Type'), 'application/x-apple-diskimage');
    assert.equal(res.headers.get('Content-Disposition'), 'attachment; filename="mypeless-0.2.0-arm64.dmg"');
    assert.equal(res.headers.get('X-Mypeless-Version'), 'v0.2.0');
    assert.equal(res.headers.get('X-Content-Type-Options'), 'nosniff');
    assert.deepEqual(new Uint8Array(await res.arrayBuffer()), dmgBytes);
  }

  const head = await worker.fetch(new Request('https://mypeless.ybbapp.com/download', { method: 'HEAD' }), env);
  assert.equal(head.status, 200);
  assert.equal(head.headers.get('Content-Length'), String(dmgBytes.byteLength));
  assert.equal((await head.arrayBuffer()).byteLength, 0);

  const direct = await worker.fetch(new Request('https://mypeless.ybbapp.com/download?direct=1'), env);
  assert.equal(direct.status, 302);
  assert.equal(direct.headers.get('Location'), sampleGitHubRelease.assets[1].browser_download_url);

  const failingEnv = {
    FETCH: async url => {
      if (url === GITHUB_LATEST_RELEASE_API) {
        return new Response(JSON.stringify(sampleGitHubRelease), { status: 200 });
      }
      return new Response('upstream error', { status: 502 });
    },
  };
  const fallbackRedirect = await worker.fetch(new Request('https://mypeless.ybbapp.com/download'), failingEnv);
  assert.equal(fallbackRedirect.status, 302);
  assert.equal(fallbackRedirect.headers.get('Location'), sampleGitHubRelease.assets[1].browser_download_url);

  const postRes = await worker.fetch(new Request('https://mypeless.ybbapp.com/download', { method: 'POST' }), env);
  assert.equal(postRes.status, 405);
});
