// Shared auto + manual dark/light theme manager for Mypeless web pages.
// Pure ES module; CSP-safe (no raw HTML injection or inline style writes).

export const THEME_PREF_KEY = 'mypeless.theme';
export const DEFAULT_THEME_MODE = 'auto';

export function normalizeThemeMode(value) {
  if (value === 'light' || value === 'dark' || value === 'auto') return value;
  return DEFAULT_THEME_MODE;
}

export function resolveEffectiveTheme(mode = DEFAULT_THEME_MODE, systemPrefersLight = false) {
  const normalized = normalizeThemeMode(mode);
  if (normalized === 'light' || normalized === 'dark') return normalized;
  return systemPrefersLight ? 'light' : 'dark';
}

// Smart 3-state cycle:
// From 'auto', first click immediately flips to the opposite of the current system theme
// so the user always sees instant visual feedback; next click pins the other theme;
// third click returns to 'auto'.
export function cycleThemeMode(mode = DEFAULT_THEME_MODE, systemPrefersLight = false) {
  const normalized = normalizeThemeMode(mode);
  if (normalized === 'auto') {
    return systemPrefersLight ? 'dark' : 'light';
  }
  if (normalized === 'light') {
    return systemPrefersLight ? 'auto' : 'dark';
  }
  // normalized === 'dark'
  return systemPrefersLight ? 'light' : 'auto';
}

export function readThemeMode(storage) {
  try {
    return normalizeThemeMode(storage?.getItem?.(THEME_PREF_KEY));
  } catch {
    return DEFAULT_THEME_MODE;
  }
}

export function writeThemeMode(storage, mode) {
  try {
    if (!storage?.setItem) return false;
    storage.setItem(THEME_PREF_KEY, normalizeThemeMode(mode));
    return true;
  } catch {
    return false;
  }
}

export function deriveThemeButtonCopy(mode = DEFAULT_THEME_MODE, systemPrefersLight = false, lang = 'zh') {
  const normalized = normalizeThemeMode(mode);
  const effective = resolveEffectiveTheme(normalized, systemPrefersLight);
  const nextMode = cycleThemeMode(normalized, systemPrefersLight);
  const isEn = lang === 'en';

  const labelMap = isEn
    ? { auto: 'Auto', light: 'Light', dark: 'Dark' }
    : { auto: '自动', light: '浅色', dark: '深色' };

  const nextLabel = labelMap[nextMode];
  const ariaLabel = isEn
    ? `Theme: ${labelMap[normalized]}. Switch to ${nextLabel}`
    : `当前主题：${labelMap[normalized]}，点击切换到${nextLabel}`;

  return {
    mode: normalized,
    effective,
    nextMode,
    shortLabel: labelMap[normalized],
    ariaLabel,
    title: ariaLabel,
  };
}

export function initSiteTheme({
  buttonSelector = '[data-theme-toggle]',
  getLang = () => 'zh',
  darkColor = '#090c11',
  lightColor = '#f5f7fa',
} = {}) {
  const media = typeof window !== 'undefined' && typeof window.matchMedia === 'function'
    ? window.matchMedia('(prefers-color-scheme: light)')
    : null;
  const storage = (() => {
    try {
      return window.localStorage;
    } catch {
      return null;
    }
  })();

  let mode = readThemeMode(storage);
  const buttons = Array.from(document.querySelectorAll(buttonSelector));
  const themeColorMetas = Array.from(document.querySelectorAll('meta[name="theme-color"]'));

  function systemPrefersLight() {
    return Boolean(media?.matches);
  }

  function apply({ persist = false } = {}) {
    const sysLight = systemPrefersLight();
    const copy = deriveThemeButtonCopy(mode, sysLight, getLang());
    document.documentElement.dataset.theme = copy.effective;
    document.documentElement.dataset.themeMode = copy.mode;

    const barColor = copy.effective === 'light' ? lightColor : darkColor;
    for (const meta of themeColorMetas) {
      meta.setAttribute('content', barColor);
    }

    for (const btn of buttons) {
      btn.dataset.mode = copy.mode;
      btn.setAttribute('aria-label', copy.ariaLabel);
      btn.setAttribute('title', copy.title);
      const label = btn.querySelector('[data-theme-label]');
      if (label) label.textContent = copy.shortLabel;
    }

    if (persist) {
      writeThemeMode(storage, mode);
    }
  }

  for (const btn of buttons) {
    btn.addEventListener('click', () => {
      mode = cycleThemeMode(mode, systemPrefersLight());
      apply({ persist: true });
    });
  }

  if (media) {
    const onMediaChange = () => {
      if (mode === 'auto') apply();
    };
    if (typeof media.addEventListener === 'function') {
      media.addEventListener('change', onMediaChange);
    } else if (typeof media.addListener === 'function') {
      media.addListener(onMediaChange);
    }
  }

  window.addEventListener('storage', event => {
    if (event.key === THEME_PREF_KEY) {
      mode = readThemeMode(storage);
      apply();
    }
  });

  apply();

  return {
    getMode: () => mode,
    getEffective: () => resolveEffectiveTheme(mode, systemPrefersLight()),
    syncLabels: () => apply(),
  };
}
