import { sanitizeMetaLabel, splitGraphemes } from './caption.js';
import {
  buildKeyMessage,
  buildMediaMessage,
  normalizeKeyName,
  normalizeModifiers,
} from './remote.js';

export const TOUCHBAR_ITEM_KINDS = Object.freeze(['key', 'media', 'ai', 'action']);
export const TOUCHBAR_LAYOUT_MODES = Object.freeze(['dual', 'single']);
export const TOUCHBAR_TABS = Object.freeze(['app', 'mypeless']);
export const TOUCHBAR_TONES = Object.freeze(['default', 'accent', 'ai', 'danger', 'muted']);

export const TOUCHBAR_MAX_ITEMS = 16;
export const TOUCHBAR_MAX_LABEL_LEN = 24;
export const TOUCHBAR_MAX_ICON_LEN = 24;
export const TOUCHBAR_MAX_HINT_LEN = 24;
export const TOUCHBAR_MAX_ID_LEN = 48;
export const TOUCHBAR_MAX_ACTION_LEN = 64;
export const TOUCHBAR_MAX_APP_NAME_LEN = 64;
export const TOUCHBAR_MAX_BUNDLE_ID_LEN = 128;
export const TOUCHBAR_MAX_PROFILE_ID_LEN = 48;
export const TOUCHBAR_MAX_PROFILE_NAME_LEN = 48;

const KIND_SET = new Set(TOUCHBAR_ITEM_KINDS);
const LAYOUT_MODE_SET = new Set(TOUCHBAR_LAYOUT_MODES);
const TAB_SET = new Set(TOUCHBAR_TABS);
const TONE_SET = new Set(TOUCHBAR_TONES);

const INJECTION_TEXT_RE = /[<>`]/g;
const SAFE_TOKEN_RE = /^[A-Za-z0-9][A-Za-z0-9._:-]*$/;
const SAFE_BUNDLE_ID_RE = /^[A-Za-z0-9][A-Za-z0-9._-]*$/;
const FORBIDDEN_SCHEME_RE = /^(?:javascript|data|vbscript):/i;

export const DEFAULT_OFFLINE_APP_ITEMS = Object.freeze([
  Object.freeze({
    id: 'fallback-copy',
    label: '复制',
    kind: 'key',
    key: 'c',
    modifiers: Object.freeze(['cmd']),
    icon: 'copy',
    hint: '⌘C',
    tone: 'default',
    disabled: false,
    active: false,
  }),
  Object.freeze({
    id: 'fallback-paste',
    label: '粘贴',
    kind: 'key',
    key: 'v',
    modifiers: Object.freeze(['cmd']),
    icon: 'paste',
    hint: '⌘V',
    tone: 'default',
    disabled: false,
    active: false,
  }),
  Object.freeze({
    id: 'fallback-undo',
    label: '撤销',
    kind: 'key',
    key: 'z',
    modifiers: Object.freeze(['cmd']),
    icon: 'undo',
    hint: '⌘Z',
    tone: 'default',
    disabled: false,
    active: false,
  }),
  Object.freeze({
    id: 'fallback-save',
    label: '保存',
    kind: 'key',
    key: 's',
    modifiers: Object.freeze(['cmd']),
    icon: 'save',
    hint: '⌘S',
    tone: 'default',
    disabled: false,
    active: false,
  }),
  Object.freeze({
    id: 'fallback-find',
    label: '查找',
    kind: 'key',
    key: 'f',
    modifiers: Object.freeze(['cmd']),
    icon: 'search',
    hint: '⌘F',
    tone: 'default',
    disabled: false,
    active: false,
  }),
  Object.freeze({
    id: 'fallback-play-pause',
    label: '播放',
    kind: 'media',
    action: 'play-pause',
    icon: 'play-pause',
    hint: '',
    tone: 'default',
    disabled: false,
    active: false,
  }),
]);

export const DEFAULT_OFFLINE_MYPELESS_ITEMS = Object.freeze([
  Object.freeze({
    id: 'fallback-ai-polish',
    label: '润色',
    kind: 'ai',
    action: 'polish',
    icon: 'spark',
    hint: '',
    tone: 'ai',
    disabled: false,
    active: false,
  }),
  Object.freeze({
    id: 'fallback-ai-translate',
    label: '翻译',
    kind: 'ai',
    action: 'translate',
    icon: 'translate',
    hint: '',
    tone: 'ai',
    disabled: false,
    active: false,
  }),
  Object.freeze({
    id: 'fallback-ai-summarize',
    label: '总结',
    kind: 'ai',
    action: 'summarize',
    icon: 'summarize',
    hint: '',
    tone: 'ai',
    disabled: false,
    active: false,
  }),
  Object.freeze({
    id: 'fallback-ai-rewrite',
    label: '改写',
    kind: 'ai',
    action: 'rewrite',
    icon: 'rewrite',
    hint: '',
    tone: 'ai',
    disabled: false,
    active: false,
  }),
]);

function clampGraphemes(text, maxLen) {
  if (!text || text.length <= maxLen) return text;
  const graphemes = splitGraphemes(text);
  if (graphemes.length <= maxLen) return text;
  return graphemes.slice(0, maxLen).join('');
}

export function sanitizeTouchBarText(value, maxLen = TOUCHBAR_MAX_LABEL_LEN) {
  if (typeof value !== 'string') return '';
  const cleaned = sanitizeMetaLabel(value, maxLen * 4)
    .replace(INJECTION_TEXT_RE, '')
    .replace(/\s+/g, ' ')
    .trim();
  return clampGraphemes(cleaned, maxLen);
}

export function sanitizeTouchBarToken(value, maxLen = TOUCHBAR_MAX_ACTION_LEN) {
  if (typeof value !== 'string') return '';
  const trimmed = value.trim();
  if (!trimmed || trimmed.length > maxLen) return '';
  if (FORBIDDEN_SCHEME_RE.test(trimmed)) return '';
  if (!SAFE_TOKEN_RE.test(trimmed)) return '';
  return trimmed;
}

function sanitizeBundleId(value) {
  if (typeof value !== 'string') return '';
  const trimmed = value.trim();
  if (!trimmed || trimmed.length > TOUCHBAR_MAX_BUNDLE_ID_LEN) return '';
  if (!SAFE_BUNDLE_ID_RE.test(trimmed)) return '';
  return trimmed;
}

function cloneItem(item) {
  const copy = { ...item };
  if (Array.isArray(item.modifiers)) {
    copy.modifiers = [...item.modifiers];
  }
  return copy;
}

export function parseTouchBarItem(raw, fallbackIndex = 0) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  if (typeof raw.kind !== 'string' || !KIND_SET.has(raw.kind)) return null;

  const label = sanitizeTouchBarText(raw.label, TOUCHBAR_MAX_LABEL_LEN);
  if (!label) return null;

  const kind = raw.kind;
  const id = sanitizeTouchBarToken(raw.id, TOUCHBAR_MAX_ID_LEN) || `${kind}-${fallbackIndex}`;
  const icon = sanitizeTouchBarText(raw.icon, TOUCHBAR_MAX_ICON_LEN);
  const hint = sanitizeTouchBarText(raw.hint ?? raw.shortcut, TOUCHBAR_MAX_HINT_LEN);
  const tone = typeof raw.tone === 'string' && TONE_SET.has(raw.tone)
    ? raw.tone
    : (kind === 'ai' ? 'ai' : 'default');
  const disabled = raw.disabled === true;
  const active = raw.active === true;

  if (kind === 'key') {
    const key = normalizeKeyName(raw.key);
    if (!key) return null;
    const modifiers = normalizeModifiers(raw.modifiers);
    return {
      id,
      label,
      kind,
      key,
      modifiers,
      icon,
      hint,
      tone,
      disabled,
      active,
    };
  }

  if (kind === 'media') {
    const rawAction = typeof raw.action === 'string' ? raw.action.trim().toLowerCase() : '';
    const mediaCmd = buildMediaMessage(rawAction);
    if (!mediaCmd) return null;
    return {
      id,
      label,
      kind,
      action: mediaCmd.action,
      icon,
      hint,
      tone,
      disabled,
      active,
    };
  }

  const action = sanitizeTouchBarToken(raw.action, TOUCHBAR_MAX_ACTION_LEN);
  if (!action) return null;

  return {
    id,
    label,
    kind,
    action,
    icon,
    hint,
    tone,
    disabled,
    active,
  };
}

function parseItemList(rawList) {
  if (!Array.isArray(rawList)) return [];
  const items = [];
  const seenIds = new Set();
  for (let i = 0; i < rawList.length; i += 1) {
    const item = parseTouchBarItem(rawList[i], i);
    if (!item) continue;
    let uniqueId = item.id;
    let suffix = 2;
    while (seenIds.has(uniqueId)) {
      uniqueId = `${item.id}-${suffix}`;
      suffix += 1;
    }
    item.id = uniqueId;
    seenIds.add(uniqueId);
    items.push(item);
    if (items.length >= TOUCHBAR_MAX_ITEMS) break;
  }
  return items;
}

export function parseTouchBarState(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  if (raw.type !== 'touchbar-state') return null;

  return {
    type: 'touchbar-state',
    enabled: Boolean(raw.enabled),
    appName: sanitizeTouchBarText(raw.appName, TOUCHBAR_MAX_APP_NAME_LEN),
    bundleId: sanitizeBundleId(raw.bundleId),
    profileId: sanitizeTouchBarToken(raw.profileId, TOUCHBAR_MAX_PROFILE_ID_LEN),
    profileName: sanitizeTouchBarText(raw.profileName, TOUCHBAR_MAX_PROFILE_NAME_LEN),
    appItems: parseItemList(raw.appItems),
    mypelessItems: parseItemList(raw.mypelessItems),
  };
}

export function buildTouchBarCommand(item) {
  if (!item || typeof item !== 'object' || Array.isArray(item)) return null;
  if (typeof item.kind !== 'string' || !KIND_SET.has(item.kind)) return null;

  if (item.kind === 'key') {
    return buildKeyMessage(item.key, item.modifiers);
  }

  if (item.kind === 'media') {
    const action = typeof item.action === 'string' ? item.action.trim().toLowerCase() : '';
    return buildMediaMessage(action);
  }

  const action = sanitizeTouchBarToken(item.action, TOUCHBAR_MAX_ACTION_LEN);
  if (!action) return null;

  return {
    type: 'touchbar-action',
    kind: item.kind,
    action,
  };
}

function buildVisibleRows(state) {
  if (state.collapsed) return [];
  if (!state.isFallback && !state.enabled) return [];

  const appRow = {
    id: 'app',
    label: state.isFallback
      ? '通用快捷'
      : (state.profileName || state.appName || '当前应用'),
    items: state.appItems,
  };
  const mypelessRow = {
    id: 'mypeless',
    label: 'Mypeless AI',
    items: state.mypelessItems,
  };

  if (state.layoutMode === 'single') {
    return state.activeTab === 'mypeless' ? [mypelessRow] : [appRow];
  }

  const rows = [];
  if (appRow.items.length > 0) rows.push(appRow);
  if (mypelessRow.items.length > 0) rows.push(mypelessRow);
  return rows;
}

export function createTouchBarController({
  onExecute = () => false,
  onChange = () => {},
  layoutMode: initialLayoutMode = 'dual',
  activeTab: initialActiveTab = 'app',
  collapsed: initialCollapsed = false,
  offlineAppItems = DEFAULT_OFFLINE_APP_ITEMS,
  offlineMypelessItems = DEFAULT_OFFLINE_MYPELESS_ITEMS,
} = {}) {
  const fallbackAppItems = parseItemList(offlineAppItems);
  const fallbackMypelessItems = parseItemList(offlineMypelessItems);

  let connected = false;
  let enabled = true;
  let isFallback = true;
  let appName = '';
  let bundleId = '';
  let profileId = '';
  let profileName = '';
  let appItems = fallbackAppItems.map(cloneItem);
  let mypelessItems = fallbackMypelessItems.map(cloneItem);
  let layoutMode = LAYOUT_MODE_SET.has(initialLayoutMode) ? initialLayoutMode : 'dual';
  let activeTab = TAB_SET.has(initialActiveTab) ? initialActiveTab : 'app';
  let collapsed = Boolean(initialCollapsed);

  function getState() {
    const base = {
      connected,
      enabled,
      isFallback,
      appName,
      bundleId,
      profileId,
      profileName,
      layoutMode,
      activeTab,
      collapsed,
      appItems: appItems.map(cloneItem),
      mypelessItems: mypelessItems.map(cloneItem),
    };
    return {
      ...base,
      visibleRows: buildVisibleRows(base),
    };
  }

  function emit() {
    onChange(getState());
  }

  function findItemById(id) {
    if (typeof id !== 'string' || !id) return null;
    for (const item of appItems) {
      if (item.id === id) return cloneItem(item);
    }
    for (const item of mypelessItems) {
      if (item.id === id) return cloneItem(item);
    }
    return null;
  }

  return {
    getState,

    applyState(raw) {
      const parsed = parseTouchBarState(raw);
      if (!parsed) return false;
      connected = true;
      isFallback = false;
      enabled = parsed.enabled;
      appName = parsed.appName;
      bundleId = parsed.bundleId;
      profileId = parsed.profileId;
      profileName = parsed.profileName;
      appItems = parsed.appItems.map(cloneItem);
      mypelessItems = parsed.mypelessItems.map(cloneItem);
      emit();
      return true;
    },

    handleDisconnect() {
      connected = false;
      isFallback = true;
      enabled = true;
      appName = '';
      bundleId = '';
      profileId = '';
      profileName = '';
      appItems = fallbackAppItems.map(cloneItem);
      mypelessItems = fallbackMypelessItems.map(cloneItem);
      emit();
    },

    setLayoutMode(nextMode) {
      if (typeof nextMode !== 'string' || !LAYOUT_MODE_SET.has(nextMode)) return false;
      if (layoutMode === nextMode) return false;
      layoutMode = nextMode;
      emit();
      return true;
    },

    setActiveTab(nextTab) {
      if (typeof nextTab !== 'string' || !TAB_SET.has(nextTab)) return false;
      if (activeTab === nextTab) return false;
      activeTab = nextTab;
      emit();
      return true;
    },

    setCollapsed(nextCollapsed) {
      const normalized = Boolean(nextCollapsed);
      if (collapsed === normalized) return false;
      collapsed = normalized;
      emit();
      return true;
    },

    toggleCollapsed() {
      collapsed = !collapsed;
      emit();
      return collapsed;
    },

    executeItem(itemOrId) {
      const item = typeof itemOrId === 'string'
        ? findItemById(itemOrId)
        : (itemOrId && typeof itemOrId === 'object' ? cloneItem(itemOrId) : null);
      if (!item || item.disabled === true) {
        return { ok: false, command: null, item: item ?? null };
      }
      const command = buildTouchBarCommand(item);
      if (!command) {
        return { ok: false, command: null, item };
      }
      const result = onExecute(command, item);
      return {
        ok: result !== false,
        command,
        item,
      };
    },
  };
}

function clearContainer(container) {
  if (typeof container.replaceChildren === 'function') {
    container.replaceChildren();
    return;
  }
  while (container.firstChild) {
    container.removeChild(container.firstChild);
  }
}

export function renderTouchBarStrip(container, state, onItemClick) {
  if (!container || !state || typeof state !== 'object') {
    return { renderedRows: 0, renderedItems: 0 };
  }
  const doc = container.ownerDocument ?? globalThis.document;
  if (!doc || typeof doc.createElement !== 'function') {
    return { renderedRows: 0, renderedItems: 0 };
  }

  const normalizedState = {
    connected: Boolean(state.connected),
    enabled: state.enabled !== false,
    isFallback: Boolean(state.isFallback),
    appName: sanitizeTouchBarText(state.appName, TOUCHBAR_MAX_APP_NAME_LEN),
    profileName: sanitizeTouchBarText(state.profileName, TOUCHBAR_MAX_PROFILE_NAME_LEN),
    layoutMode: LAYOUT_MODE_SET.has(state.layoutMode) ? state.layoutMode : 'dual',
    activeTab: TAB_SET.has(state.activeTab) ? state.activeTab : 'app',
    collapsed: Boolean(state.collapsed),
    appItems: Array.isArray(state.appItems) ? state.appItems : [],
    mypelessItems: Array.isArray(state.mypelessItems) ? state.mypelessItems : [],
  };

  if (container.dataset) {
    container.dataset.layoutMode = normalizedState.layoutMode;
    container.dataset.activeTab = normalizedState.activeTab;
    container.dataset.collapsed = normalizedState.collapsed ? 'true' : 'false';
    container.dataset.fallback = normalizedState.isFallback ? 'true' : 'false';
    container.dataset.enabled = normalizedState.enabled ? 'true' : 'false';
  }

  clearContainer(container);

  const rows = Array.isArray(state.visibleRows)
    ? state.visibleRows
    : buildVisibleRows(normalizedState);

  if (normalizedState.collapsed || (!normalizedState.isFallback && !normalizedState.enabled)) {
    return { renderedRows: 0, renderedItems: 0 };
  }

  const fragment = typeof doc.createDocumentFragment === 'function'
    ? doc.createDocumentFragment()
    : container;

  let renderedRows = 0;
  let renderedItems = 0;

  for (const row of rows) {
    if (!row || !Array.isArray(row.items)) continue;
    const rowEl = doc.createElement('div');
    rowEl.className = 'touchbar-row';
    if (rowEl.dataset) {
      rowEl.dataset.touchbarRow = String(row.id || 'app');
    }
    if (typeof rowEl.setAttribute === 'function') {
      rowEl.setAttribute('role', 'toolbar');
      const rowLabel = sanitizeTouchBarText(row.label, TOUCHBAR_MAX_PROFILE_NAME_LEN) || '快捷操作';
      rowEl.setAttribute('aria-label', rowLabel);
    }

    for (let i = 0; i < row.items.length; i += 1) {
      const item = parseTouchBarItem(row.items[i], i);
      if (!item) continue;

      const btn = doc.createElement('button');
      btn.type = 'button';
      btn.className = `touchbar-btn touchbar-btn--${item.tone}`;
      btn.disabled = item.disabled;
      if (btn.dataset) {
        btn.dataset.touchbarId = item.id;
        btn.dataset.touchbarKind = item.kind;
        btn.dataset.touchbarTone = item.tone;
        btn.dataset.touchbarRow = String(row.id || 'app');
        if (item.active) {
          btn.dataset.active = 'true';
        }
      }
      if (typeof btn.setAttribute === 'function') {
        btn.setAttribute('aria-label', item.hint ? `${item.label} ${item.hint}` : item.label);
        if (item.active) {
          btn.setAttribute('aria-pressed', 'true');
        }
      }

      if (item.icon) {
        const iconEl = doc.createElement('span');
        iconEl.className = 'touchbar-icon';
        if (typeof iconEl.setAttribute === 'function') {
          iconEl.setAttribute('aria-hidden', 'true');
        }
        iconEl.textContent = item.icon;
        btn.appendChild(iconEl);
      }

      const labelEl = doc.createElement('span');
      labelEl.className = 'touchbar-label';
      labelEl.textContent = item.label;
      btn.appendChild(labelEl);

      if (item.hint) {
        const hintEl = doc.createElement('span');
        hintEl.className = 'touchbar-hint';
        hintEl.textContent = item.hint;
        btn.appendChild(hintEl);
      }

      if (typeof btn.addEventListener === 'function') {
        btn.addEventListener('click', () => {
          if (item.disabled) return;
          if (typeof onItemClick === 'function') {
            onItemClick(cloneItem(item), String(row.id || 'app'));
          }
        });
      }

      rowEl.appendChild(btn);
      renderedItems += 1;
    }

    fragment.appendChild(rowEl);
    renderedRows += 1;
  }

  if (fragment !== container) {
    container.appendChild(fragment);
  }

  return { renderedRows, renderedItems };
}
