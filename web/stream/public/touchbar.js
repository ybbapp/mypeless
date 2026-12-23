import { sanitizeMetaLabel, splitGraphemes } from './caption.js';
import {
  buildKeyMessage,
  buildMediaMessage,
  normalizeKeyName,
  normalizeModifiers,
} from './remote.js';

export const TOUCHBAR_ITEM_KINDS = Object.freeze(['key', 'media', 'action']);
export const TOUCHBAR_TONES = Object.freeze(['default', 'accent', 'danger', 'muted']);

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
    id: 'fallback-spotlight',
    label: '聚焦',
    kind: 'key',
    key: 'space',
    modifiers: Object.freeze(['cmd']),
    icon: 'spotlight',
    hint: '⌘Space',
    tone: 'default',
    disabled: false,
    active: false,
  }),
]);

export const CONTROL_STRIP_COLLAPSED_ITEMS = Object.freeze([
  Object.freeze({
    id: 'ctrl-play-pause',
    label: '⏯',
    ariaLabel: '播放或暂停',
    kind: 'media',
    action: 'play-pause',
    icon: '',
    hint: '',
    tone: 'default',
    disabled: false,
    active: false,
  }),
  Object.freeze({
    id: 'ctrl-mute',
    label: '🔇',
    ariaLabel: '系统静音',
    kind: 'media',
    action: 'mute',
    icon: '',
    hint: '',
    tone: 'default',
    disabled: false,
    active: false,
  }),
]);

export const CONTROL_STRIP_EXPANDED_ITEMS = Object.freeze([
  Object.freeze({
    id: 'ctrl-mission',
    label: '调度',
    ariaLabel: '调度中心 ⌃↑',
    kind: 'key',
    key: 'up',
    modifiers: Object.freeze(['ctrl']),
    icon: '',
    hint: '⌃↑',
    tone: 'default',
    disabled: false,
    active: false,
  }),
  Object.freeze({
    id: 'ctrl-space-left',
    label: '⌃←',
    ariaLabel: '向左切换桌面',
    kind: 'key',
    key: 'left',
    modifiers: Object.freeze(['ctrl']),
    icon: '',
    hint: '',
    tone: 'default',
    disabled: false,
    active: false,
  }),
  Object.freeze({
    id: 'ctrl-space-right',
    label: '⌃→',
    ariaLabel: '向右切换桌面',
    kind: 'key',
    key: 'right',
    modifiers: Object.freeze(['ctrl']),
    icon: '',
    hint: '',
    tone: 'default',
    disabled: false,
    active: false,
  }),
  Object.freeze({
    id: 'ctrl-play-pause',
    label: '⏯',
    ariaLabel: '播放或暂停',
    kind: 'media',
    action: 'play-pause',
    icon: '',
    hint: '',
    tone: 'default',
    disabled: false,
    active: false,
  }),
  Object.freeze({
    id: 'ctrl-vol-down',
    label: '🔉',
    ariaLabel: '降低音量',
    kind: 'media',
    action: 'vol-down',
    icon: '',
    hint: '',
    tone: 'default',
    disabled: false,
    active: false,
  }),
  Object.freeze({
    id: 'ctrl-vol-up',
    label: '🔊',
    ariaLabel: '提高音量',
    kind: 'media',
    action: 'vol-up',
    icon: '',
    hint: '',
    tone: 'default',
    disabled: false,
    active: false,
  }),
  Object.freeze({
    id: 'ctrl-mute',
    label: '🔇',
    ariaLabel: '系统静音',
    kind: 'media',
    action: 'mute',
    icon: '',
    hint: '',
    tone: 'default',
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
  const ariaLabel = sanitizeTouchBarText(raw.ariaLabel, TOUCHBAR_MAX_LABEL_LEN * 2);
  const tone = typeof raw.tone === 'string' && TONE_SET.has(raw.tone) ? raw.tone : 'default';
  const disabled = raw.disabled === true;
  const active = raw.active === true;

  const base = {
    id,
    label,
    kind,
    icon,
    hint,
    tone,
    disabled,
    active,
  };
  if (ariaLabel) {
    base.ariaLabel = ariaLabel;
  }

  if (kind === 'key') {
    const key = normalizeKeyName(raw.key);
    if (!key) return null;
    const modifiers = normalizeModifiers(raw.modifiers);
    return {
      ...base,
      key,
      modifiers,
    };
  }

  if (kind === 'media') {
    const rawAction = typeof raw.action === 'string' ? raw.action.trim().toLowerCase() : '';
    const mediaCmd = buildMediaMessage(rawAction);
    if (!mediaCmd) return null;
    return {
      ...base,
      action: mediaCmd.action,
    };
  }

  const action = sanitizeTouchBarToken(raw.action, TOUCHBAR_MAX_ACTION_LEN);
  if (!action) return null;

  return {
    ...base,
    action,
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

export function createTouchBarController({
  onExecute = () => false,
  onChange = () => {},
  controlStripExpanded: initialControlStripExpanded = false,
  offlineAppItems = DEFAULT_OFFLINE_APP_ITEMS,
} = {}) {
  const fallbackAppItems = parseItemList(offlineAppItems);

  let connected = false;
  let enabled = true;
  let isFallback = true;
  let appName = '';
  let bundleId = '';
  let profileId = '';
  let profileName = '';
  let appItems = fallbackAppItems.map(cloneItem);
  let controlStripExpanded = Boolean(initialControlStripExpanded);

  function getState() {
    const controlStripItems = (
      controlStripExpanded ? CONTROL_STRIP_EXPANDED_ITEMS : CONTROL_STRIP_COLLAPSED_ITEMS
    ).map(cloneItem);
    const active = isFallback || enabled;
    return {
      connected,
      enabled,
      isFallback,
      appName,
      bundleId,
      profileId,
      profileName,
      controlStripExpanded,
      appItems: active ? appItems.map(cloneItem) : [],
      controlStripItems: active ? controlStripItems : [],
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
    for (const item of CONTROL_STRIP_EXPANDED_ITEMS) {
      if (item.id === id) return cloneItem(item);
    }
    for (const item of CONTROL_STRIP_COLLAPSED_ITEMS) {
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
      if (!enabled) {
        controlStripExpanded = false;
      }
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
      controlStripExpanded = false;
      appItems = fallbackAppItems.map(cloneItem);
      emit();
    },

    setControlStripExpanded(nextExpanded) {
      const normalized = Boolean(nextExpanded);
      if (controlStripExpanded === normalized) return false;
      controlStripExpanded = normalized;
      emit();
      return true;
    },

    toggleControlStrip() {
      controlStripExpanded = !controlStripExpanded;
      emit();
      return controlStripExpanded;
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

function createKeycapButton(doc, item, region, onItemClick) {
  const btn = doc.createElement('button');
  btn.type = 'button';
  btn.className = region === 'control-strip'
    ? `touchbar-btn touchbar-control-btn touchbar-btn--${item.tone}`
    : `touchbar-btn touchbar-btn--${item.tone}`;
  btn.disabled = item.disabled;
  if (btn.dataset) {
    btn.dataset.touchbarId = item.id;
    btn.dataset.touchbarKind = item.kind;
    btn.dataset.touchbarTone = item.tone;
    btn.dataset.touchbarRegion = region;
    if (item.active) {
      btn.dataset.active = 'true';
    }
  }
  if (typeof btn.setAttribute === 'function') {
    const accessible = item.ariaLabel || (item.hint ? `${item.label} ${item.hint}` : item.label);
    btn.setAttribute('aria-label', accessible);
    if (item.active) {
      btn.setAttribute('aria-pressed', 'true');
    }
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
        onItemClick(cloneItem(item), region);
      }
    });
  }

  return btn;
}

function createControlStripToggleButton(doc, expanded, onToggleControlStrip) {
  const toggleBtn = doc.createElement('button');
  toggleBtn.type = 'button';
  toggleBtn.className = 'touchbar-btn touchbar-control-toggle';
  if (toggleBtn.dataset) {
    toggleBtn.dataset.controlStripToggle = expanded ? 'collapse' : 'expand';
  }
  if (typeof toggleBtn.setAttribute === 'function') {
    toggleBtn.setAttribute('aria-expanded', expanded ? 'true' : 'false');
    toggleBtn.setAttribute('aria-label', expanded ? '收起控制条' : '展开控制条');
  }
  toggleBtn.textContent = expanded ? '×' : '‹';
  if (typeof toggleBtn.addEventListener === 'function') {
    toggleBtn.addEventListener('click', () => {
      if (typeof onToggleControlStrip === 'function') {
        onToggleControlStrip(!expanded);
      }
    });
  }
  return toggleBtn;
}

export function renderTouchBarStrip(container, state, onItemClick, onToggleControlStrip) {
  if (!container || !state || typeof state !== 'object') {
    return { renderedItems: 0, renderedControlItems: 0 };
  }
  const doc = container.ownerDocument ?? globalThis.document;
  if (!doc || typeof doc.createElement !== 'function') {
    return { renderedItems: 0, renderedControlItems: 0 };
  }

  const expanded = Boolean(state.controlStripExpanded);
  const normalizedState = {
    connected: Boolean(state.connected),
    enabled: state.enabled !== false,
    isFallback: Boolean(state.isFallback),
    appName: sanitizeTouchBarText(state.appName, TOUCHBAR_MAX_APP_NAME_LEN),
    profileName: sanitizeTouchBarText(state.profileName, TOUCHBAR_MAX_PROFILE_NAME_LEN),
    controlStripExpanded: expanded,
    appItems: Array.isArray(state.appItems) ? state.appItems : [],
    controlStripItems: Array.isArray(state.controlStripItems)
      ? state.controlStripItems
      : (expanded ? CONTROL_STRIP_EXPANDED_ITEMS : CONTROL_STRIP_COLLAPSED_ITEMS),
  };

  if (container.dataset) {
    container.dataset.controlStripExpanded = expanded ? 'true' : 'false';
    container.dataset.fallback = normalizedState.isFallback ? 'true' : 'false';
    container.dataset.enabled = normalizedState.enabled ? 'true' : 'false';
  }

  clearContainer(container);

  if (!normalizedState.isFallback && !normalizedState.enabled) {
    return { renderedItems: 0, renderedControlItems: 0 };
  }

  const fragment = typeof doc.createDocumentFragment === 'function'
    ? doc.createDocumentFragment()
    : container;

  if (expanded) {
    const stripEl = doc.createElement('div');
    stripEl.className = 'touchbar-control-strip touchbar-control-strip--expanded';
    if (stripEl.dataset) {
      stripEl.dataset.touchbarRegion = 'control-strip';
      stripEl.dataset.expanded = 'true';
    }
    if (typeof stripEl.setAttribute === 'function') {
      stripEl.setAttribute('role', 'toolbar');
      stripEl.setAttribute('aria-label', '控制条');
    }

    stripEl.appendChild(createControlStripToggleButton(doc, true, onToggleControlStrip));

    let renderedControlItems = 0;
    for (let i = 0; i < normalizedState.controlStripItems.length; i += 1) {
      const item = parseTouchBarItem(normalizedState.controlStripItems[i], i);
      if (!item) continue;
      stripEl.appendChild(createKeycapButton(doc, item, 'control-strip', onItemClick));
      renderedControlItems += 1;
    }

    fragment.appendChild(stripEl);
    if (fragment !== container) {
      container.appendChild(fragment);
    }
    return { renderedItems: 0, renderedControlItems };
  }

  const appRegionEl = doc.createElement('div');
  appRegionEl.className = 'touchbar-app-region';
  if (appRegionEl.dataset) {
    appRegionEl.dataset.touchbarRegion = 'app';
  }
  if (typeof appRegionEl.setAttribute === 'function') {
    appRegionEl.setAttribute('role', 'toolbar');
    const appLabel = normalizedState.isFallback
      ? '通用快捷'
      : (normalizedState.profileName || normalizedState.appName || '当前应用');
    appRegionEl.setAttribute('aria-label', appLabel);
  }

  let renderedItems = 0;
  for (let i = 0; i < normalizedState.appItems.length; i += 1) {
    const item = parseTouchBarItem(normalizedState.appItems[i], i);
    if (!item) continue;
    appRegionEl.appendChild(createKeycapButton(doc, item, 'app', onItemClick));
    renderedItems += 1;
  }

  const dividerEl = doc.createElement('span');
  dividerEl.className = 'touchbar-control-divider';
  if (typeof dividerEl.setAttribute === 'function') {
    dividerEl.setAttribute('aria-hidden', 'true');
  }

  const controlStripEl = doc.createElement('div');
  controlStripEl.className = 'touchbar-control-strip touchbar-control-strip--collapsed';
  if (controlStripEl.dataset) {
    controlStripEl.dataset.touchbarRegion = 'control-strip';
    controlStripEl.dataset.expanded = 'false';
  }
  if (typeof controlStripEl.setAttribute === 'function') {
    controlStripEl.setAttribute('role', 'toolbar');
    controlStripEl.setAttribute('aria-label', '控制条');
  }

  controlStripEl.appendChild(createControlStripToggleButton(doc, false, onToggleControlStrip));

  let renderedControlItems = 0;
  for (let i = 0; i < normalizedState.controlStripItems.length; i += 1) {
    const item = parseTouchBarItem(normalizedState.controlStripItems[i], i);
    if (!item) continue;
    controlStripEl.appendChild(createKeycapButton(doc, item, 'control-strip', onItemClick));
    renderedControlItems += 1;
  }

  fragment.appendChild(appRegionEl);
  fragment.appendChild(dividerEl);
  fragment.appendChild(controlStripEl);

  if (fragment !== container) {
    container.appendChild(fragment);
  }

  return { renderedItems, renderedControlItems };
}
