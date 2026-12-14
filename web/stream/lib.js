const textEncoder = new TextEncoder();

export const AUTH_RATE_LIMIT_WINDOW_MS = 60_000;
export const AUTH_RATE_LIMIT_MAX_FAILURES = 15;
export const AUTH_RATE_LIMIT_MAX_ENTRIES = 2048;

export const GITHUB_REPO = 'ybbapp/mypeless';
export const GITHUB_LATEST_RELEASE_API = `https://api.github.com/repos/${GITHUB_REPO}/releases/latest`;
export const RELEASE_CACHE_TTL_MS = 300_000;

export const FALLBACK_RELEASE = Object.freeze({
  tag: 'v0.1.9',
  version: '0.1.9',
  publishedAt: '2026-12-14T07:17:51Z',
  releaseUrl: `https://github.com/${GITHUB_REPO}/releases/tag/v0.1.9`,
  dmg: Object.freeze({
    name: 'mypeless-0.1.9-arm64.dmg',
    size: 8636416,
    url: `https://github.com/${GITHUB_REPO}/releases/download/v0.1.9/mypeless-0.1.9-arm64.dmg`,
  }),
  checksumsUrl: `https://github.com/${GITHUB_REPO}/releases/download/v0.1.9/SHA256SUMS.txt`,
  source: 'fallback',
});

let cachedRelease = null;
let cachedReleaseExpiresAt = 0;

export function resetReleaseCache() {
  cachedRelease = null;
  cachedReleaseExpiresAt = 0;
}

export function isTrustedGitHubUrl(raw) {
  if (typeof raw !== 'string') return false;
  try {
    const parsed = new URL(raw);
    return parsed.protocol === 'https:' &&
      parsed.hostname === 'github.com' &&
      parsed.pathname.startsWith(`/${GITHUB_REPO}/`);
  } catch {
    return false;
  }
}

export function safeFileName(name, fallback = 'mypeless-macos.dmg') {
  if (typeof name !== 'string') return fallback;
  const cleaned = name.replace(/[^a-zA-Z0-9._-]/g, '');
  return cleaned.endsWith('.dmg') ? cleaned : fallback;
}

export function normalizeReleasePayload(payload) {
  if (!payload || typeof payload !== 'object' || typeof payload.tag_name !== 'string') {
    return null;
  }
  const tag = payload.tag_name.trim();
  if (!tag) return null;
  const assets = Array.isArray(payload.assets) ? payload.assets : [];
  const dmgAsset =
    assets.find(asset => typeof asset?.name === 'string' && /arm64\.dmg$/i.test(asset.name) && isTrustedGitHubUrl(asset.browser_download_url)) ||
    assets.find(asset => typeof asset?.name === 'string' && /\.dmg$/i.test(asset.name) && isTrustedGitHubUrl(asset.browser_download_url));
  if (!dmgAsset) return null;

  const checksumsAsset = assets.find(
    asset => typeof asset?.name === 'string' && /sha256/i.test(asset.name) && isTrustedGitHubUrl(asset.browser_download_url),
  );
  const releaseUrl = isTrustedGitHubUrl(payload.html_url)
    ? payload.html_url
    : `https://github.com/${GITHUB_REPO}/releases/tag/${encodeURIComponent(tag)}`;

  return {
    tag,
    version: tag.replace(/^v/i, ''),
    publishedAt: typeof payload.published_at === 'string' ? payload.published_at : '',
    releaseUrl,
    dmg: {
      name: safeFileName(dmgAsset.name),
      size: Number.isFinite(dmgAsset.size) ? dmgAsset.size : 0,
      url: dmgAsset.browser_download_url,
    },
    checksumsUrl: checksumsAsset?.browser_download_url ?? '',
    source: 'github',
  };
}

export async function getLatestRelease({ fetchFn = fetch, now = Date.now(), bypassCache = false } = {}) {
  if (!bypassCache && cachedRelease && now < cachedReleaseExpiresAt) {
    return cachedRelease;
  }
  try {
    const res = await fetchFn(GITHUB_LATEST_RELEASE_API, {
      headers: {
        Accept: 'application/vnd.github+json',
        'User-Agent': 'mypeless-web',
      },
      cf: { cacheTtl: 300, cacheEverything: true },
    });
    if (res.ok) {
      const normalized = normalizeReleasePayload(await res.json());
      if (normalized) {
        cachedRelease = normalized;
        cachedReleaseExpiresAt = now + RELEASE_CACHE_TTL_MS;
        return normalized;
      }
    }
  } catch {
    // Fall back to cached or built-in release metadata
  }
  return cachedRelease ?? FALLBACK_RELEASE;
}

export function timingSafeEqualBytes(a, b, subtle = crypto?.subtle) {
  if (!(a instanceof Uint8Array) || !(b instanceof Uint8Array)) return false;
  if (a.byteLength !== b.byteLength) return false;
  if (a.byteLength === 0) return true;
  if (typeof subtle?.timingSafeEqual === 'function') {
    return subtle.timingSafeEqual(a, b);
  }
  let diff = 0;
  for (let i = 0; i < a.byteLength; i++) {
    diff |= a[i] ^ b[i];
  }
  return diff === 0;
}

export function timingSafeEqualStrings(a, b, subtle = crypto?.subtle) {
  if (typeof a !== 'string' || typeof b !== 'string') return false;
  const bytesA = textEncoder.encode(a);
  const bytesB = textEncoder.encode(b);
  if (bytesA.byteLength !== bytesB.byteLength) {
    timingSafeEqualBytes(bytesB, bytesB, subtle);
    return false;
  }
  return timingSafeEqualBytes(bytesA, bytesB, subtle);
}

export function createAuthRateLimiter({
  windowMs = AUTH_RATE_LIMIT_WINDOW_MS,
  maxFailures = AUTH_RATE_LIMIT_MAX_FAILURES,
  maxEntries = AUTH_RATE_LIMIT_MAX_ENTRIES,
} = {}) {
  const entries = new Map();

  function pruneTimestamps(timestamps, now) {
    const cutoff = now - windowMs;
    let firstValid = 0;
    while (firstValid < timestamps.length && timestamps[firstValid] <= cutoff) {
      firstValid += 1;
    }
    if (firstValid > 0) timestamps.splice(0, firstValid);
    return timestamps;
  }

  function evictStaleAndOverflow(now) {
    for (const [key, timestamps] of entries) {
      pruneTimestamps(timestamps, now);
      if (timestamps.length === 0) {
        entries.delete(key);
      } else {
        break;
      }
    }
    while (entries.size > maxEntries) {
      const oldestKey = entries.keys().next().value;
      if (oldestKey === undefined) break;
      entries.delete(oldestKey);
    }
  }

  return {
    isLimited(ip, now = Date.now()) {
      const timestamps = entries.get(ip);
      if (!timestamps) return false;
      pruneTimestamps(timestamps, now);
      if (timestamps.length === 0) {
        entries.delete(ip);
        return false;
      }
      return timestamps.length >= maxFailures;
    },

    recordFailure(ip, now = Date.now()) {
      let timestamps = entries.get(ip);
      if (timestamps) {
        entries.delete(ip);
        pruneTimestamps(timestamps, now);
      } else {
        timestamps = [];
      }
      timestamps.push(now);
      if (timestamps.length > maxFailures) {
        timestamps.splice(0, timestamps.length - maxFailures);
      }
      entries.set(ip, timestamps);
      if (entries.size > maxEntries) {
        evictStaleAndOverflow(now);
      }
      return timestamps.length;
    },

    reset() {
      entries.clear();
    },

    get size() {
      return entries.size;
    },
  };
}

export const authRateLimiter = createAuthRateLimiter();

export function resetAuthRateLimit() {
  authRateLimiter.reset();
}
