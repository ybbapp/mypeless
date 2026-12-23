import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import {
  CONTROL_STRIP_COLLAPSED_ITEMS,
  CONTROL_STRIP_EXPANDED_ITEMS,
  DEFAULT_OFFLINE_APP_ITEMS,
  TOUCHBAR_MAX_ITEMS,
  TOUCHBAR_MAX_LABEL_LEN,
  buildTouchBarCommand,
  createTouchBarController,
  parseTouchBarState,
  renderTouchBarStrip,
} from '../public/touchbar.js';

function createFakeDom() {
  class FakeElement {
    constructor(tagName, ownerDocument) {
      this.tagName = tagName.toUpperCase();
      this.ownerDocument = ownerDocument;
      this.className = '';
      this.type = '';
      this.disabled = false;
      this.textContent = '';
      this.dataset = {};
      this.attributes = new Map();
      this.children = [];
      this.listeners = new Map();
    }

    get firstChild() {
      return this.children[0] ?? null;
    }

    appendChild(child) {
      if (child && child.isFragment) {
        for (const item of child.children) {
          this.children.push(item);
        }
        child.children = [];
        return child;
      }
      this.children.push(child);
      return child;
    }

    removeChild(child) {
      const idx = this.children.indexOf(child);
      if (idx >= 0) this.children.splice(idx, 1);
      return child;
    }

    replaceChildren(...nodes) {
      this.children = [];
      for (const node of nodes) {
        this.appendChild(node);
      }
    }

    setAttribute(name, value) {
      this.attributes.set(name, String(value));
    }

    getAttribute(name) {
      return this.attributes.get(name) ?? null;
    }

    addEventListener(type, fn) {
      if (!this.listeners.has(type)) this.listeners.set(type, []);
      this.listeners.get(type).push(fn);
    }

    click() {
      if (this.disabled) return;
      for (const fn of this.listeners.get('click') ?? []) {
        fn({ target: this, currentTarget: this });
      }
    }
  }

  const doc = {
    createElement(tag) {
      return new FakeElement(tag, doc);
    },
    createDocumentFragment() {
      return {
        isFragment: true,
        children: [],
        appendChild(child) {
          this.children.push(child);
          return child;
        },
      };
    },
  };
  return { doc, container: doc.createElement('div') };
}

test('DEFAULT_OFFLINE_APP_ITEMS and Control Strip presets match authentic MacBook Touch Bar', () => {
  assert.deepEqual(
    DEFAULT_OFFLINE_APP_ITEMS.map(item => `${item.label} ${item.hint}`),
    ['复制 ⌘C', '粘贴 ⌘V', '撤销 ⌘Z', '保存 ⌘S', '查找 ⌘F', '聚焦 ⌘Space'],
  );
  assert.equal(DEFAULT_OFFLINE_APP_ITEMS.every(item => item.kind === 'key'), true);

  assert.deepEqual(
    CONTROL_STRIP_COLLAPSED_ITEMS.map(item => item.action),
    ['play-pause', 'mute'],
  );
  assert.deepEqual(
    CONTROL_STRIP_EXPANDED_ITEMS.map(item => item.id),
    [
      'ctrl-mission',
      'ctrl-space-left',
      'ctrl-space-right',
      'ctrl-play-pause',
      'ctrl-vol-down',
      'ctrl-vol-up',
      'ctrl-mute',
    ],
  );
});

test('parseTouchBarState validates fields, filters illegal/AI kinds, clamps lengths, and strips injection chars', () => {
  assert.equal(parseTouchBarState(null), null);
  assert.equal(parseTouchBarState([]), null);
  assert.equal(parseTouchBarState({ type: 'other' }), null);

  const parsed = parseTouchBarState({
    type: 'touchbar-state',
    enabled: true,
    appName: '  Visual Studio <script>Code</script>\u202E\u0000  ',
    bundleId: 'com.microsoft.VSCode',
    profileId: 'vscode-main',
    profileName: 'VSCode `开发`\u0007',
    appItems: [
      { id: 'fmt', label: '格式化<b>代码</b>', kind: 'key', key: 'F', modifiers: ['shift', 'opt', 'bad'] },
      { id: 'bad-kind', label: '危险', kind: 'eval', action: 'alert(1)' },
      { id: 'ai-clutter', label: '润色', kind: 'ai', action: 'polish' },
      { id: 'bad-key', label: '无效键', kind: 'key', key: 'F13', modifiers: ['cmd'] },
      { id: 'bad-media', label: '未知媒体', kind: 'media', action: 'eject' },
      { id: 'ok-media', label: '静音', kind: 'media', action: 'MUTE', icon: 'vol-mute' },
      { id: 'bad-action', label: '注入', kind: 'action', action: 'javascript:alert(1)' },
      { id: 'bad-action-space', label: '空格注入', kind: 'action', action: 'run; rm -rf /' },
      { id: 'ok-action', label: '切换终端', kind: 'action', action: 'terminal.toggle', tone: 'accent' },
      { id: 'long-label', label: '一二三四五六七八九十一二三四五六七八九十一二三四五六七八九十', kind: 'key', key: 's', modifiers: ['cmd'] },
      { id: 'empty-label', label: '   <>  ', kind: 'key', key: 'a', modifiers: ['cmd'] },
    ],
    mypelessItems: [
      { id: 'ai-1', label: '润色', kind: 'ai', action: 'polish' },
    ],
  });

  assert.equal(parsed.type, 'touchbar-state');
  assert.equal(parsed.enabled, true);
  assert.equal(parsed.appName.includes('<'), false);
  assert.equal(parsed.appName.includes('>'), false);
  assert.equal(parsed.appName.includes('\u202E'), false);
  assert.equal(parsed.bundleId, 'com.microsoft.VSCode');
  assert.equal(parsed.profileId, 'vscode-main');
  assert.equal(parsed.profileName.includes('`'), false);
  assert.equal('mypelessItems' in parsed, false);

  assert.equal(parsed.appItems.length, 4);
  assert.deepEqual(parsed.appItems[0], {
    id: 'fmt',
    label: '格式化b代码/b',
    kind: 'key',
    key: 'f',
    modifiers: ['opt', 'shift'],
    icon: '',
    hint: '',
    tone: 'default',
    disabled: false,
    active: false,
  });
  assert.equal(parsed.appItems[1].kind, 'media');
  assert.equal(parsed.appItems[1].action, 'mute');
  assert.equal(parsed.appItems[2].kind, 'action');
  assert.equal(parsed.appItems[2].action, 'terminal.toggle');
  assert.equal(parsed.appItems[2].tone, 'accent');
  assert.equal(Array.from(parsed.appItems[3].label).length, TOUCHBAR_MAX_LABEL_LEN);

  // Rejects tainted bundleId & profileId and caps item count at TOUCHBAR_MAX_ITEMS.
  const overflow = parseTouchBarState({
    type: 'touchbar-state',
    enabled: true,
    bundleId: 'com.evil/<script>',
    profileId: 'bad id with spaces',
    appItems: Array.from({ length: 30 }, (_, idx) => ({
      id: `item-${idx}`,
      label: `按钮${idx}`,
      kind: 'key',
      key: 'a',
      modifiers: ['cmd'],
    })),
  });
  assert.equal(overflow.bundleId, '');
  assert.equal(overflow.profileId, '');
  assert.equal(overflow.appItems.length, TOUCHBAR_MAX_ITEMS);
});

test('buildTouchBarCommand maps key, media, and action items and rejects invalid or AI payloads', () => {
  assert.deepEqual(
    buildTouchBarCommand({ kind: 'key', key: 'Z', modifiers: ['shift', 'cmd', 'invalid'] }),
    { type: 'key', key: 'z', modifiers: ['cmd', 'shift'] },
  );
  assert.deepEqual(
    buildTouchBarCommand({ kind: 'key', key: 'space', modifiers: ['cmd'] }),
    { type: 'key', key: 'space', modifiers: ['cmd'] },
  );
  assert.deepEqual(
    buildTouchBarCommand({ kind: 'media', action: 'play-pause' }),
    { type: 'media', action: 'play-pause' },
  );
  assert.deepEqual(
    buildTouchBarCommand({ kind: 'action', action: 'window:split-right' }),
    { type: 'touchbar-action', kind: 'action', action: 'window:split-right' },
  );

  assert.equal(buildTouchBarCommand(null), null);
  assert.equal(buildTouchBarCommand({ kind: 'ai', action: 'polish.formal' }), null);
  assert.equal(buildTouchBarCommand({ kind: 'unknown', action: 'foo' }), null);
  assert.equal(buildTouchBarCommand({ kind: 'key', key: 'F15' }), null);
  assert.equal(buildTouchBarCommand({ kind: 'media', action: 'next' }), null);
  assert.equal(buildTouchBarCommand({ kind: 'action', action: 'javascript:alert(1)' }), null);
  assert.equal(buildTouchBarCommand({ kind: 'action', action: '' }), null);
});

test('createTouchBarController manages Control Strip expand/collapse, execution, enabled flag, and offline fallback', () => {
  const executed = [];
  const snapshots = [];
  const ctrl = createTouchBarController({
    onExecute(cmd, item) {
      executed.push({ cmd, id: item.id });
      return true;
    },
    onChange(state) {
      snapshots.push(state);
    },
  });

  // Initial state is offline fallback with clean Mac shortcuts and collapsed Control Strip.
  const init = ctrl.getState();
  assert.equal(init.connected, false);
  assert.equal(init.isFallback, true);
  assert.equal(init.controlStripExpanded, false);
  assert.equal(init.appItems.length, DEFAULT_OFFLINE_APP_ITEMS.length);
  assert.equal(init.controlStripItems.length, CONTROL_STRIP_COLLAPSED_ITEMS.length);

  // Execute fallback & Control Strip items by ID.
  const spotlightExec = ctrl.executeItem('fallback-spotlight');
  assert.equal(spotlightExec.ok, true);
  assert.deepEqual(spotlightExec.command, { type: 'key', key: 'space', modifiers: ['cmd'] });

  const muteExec = ctrl.executeItem('ctrl-mute');
  assert.equal(muteExec.ok, true);
  assert.deepEqual(muteExec.command, { type: 'media', action: 'mute' });

  // Toggle Control Strip expanded/collapsed.
  assert.equal(ctrl.toggleControlStrip(), true);
  assert.equal(ctrl.getState().controlStripExpanded, true);
  assert.equal(ctrl.getState().controlStripItems.length, CONTROL_STRIP_EXPANDED_ITEMS.length);
  assert.equal(ctrl.setControlStripExpanded(true), false);
  assert.equal(ctrl.executeItem('ctrl-mission').ok, true);
  assert.deepEqual(executed.at(-1).cmd, { type: 'key', key: 'up', modifiers: ['ctrl'] });

  assert.equal(ctrl.setControlStripExpanded(false), true);
  assert.equal(ctrl.getState().controlStripExpanded, false);

  // Receive live desktop touchbar-state.
  assert.equal(ctrl.applyState({
    type: 'touchbar-state',
    enabled: true,
    appName: 'Xcode',
    bundleId: 'com.apple.dt.Xcode',
    profileId: 'xcode',
    profileName: 'Xcode',
    appItems: [
      { id: 'build', label: '编译', kind: 'key', key: 'b', modifiers: ['cmd'], hint: '⌘B' },
      { id: 'disabled-btn', label: '禁用', kind: 'action', action: 'noop', disabled: true },
    ],
  }), true);

  let st = ctrl.getState();
  assert.equal(st.connected, true);
  assert.equal(st.isFallback, false);
  assert.equal(st.appName, 'Xcode');
  assert.equal(st.appItems.length, 2);
  assert.equal(ctrl.executeItem('disabled-btn').ok, false);
  assert.equal(ctrl.executeItem('build').ok, true);
  assert.deepEqual(executed.at(-1).cmd, { type: 'key', key: 'b', modifiers: ['cmd'] });

  // Enabled: false collapses Control Strip and clears active items cleanly.
  ctrl.setControlStripExpanded(true);
  ctrl.applyState({ type: 'touchbar-state', enabled: false, appItems: [] });
  st = ctrl.getState();
  assert.equal(st.enabled, false);
  assert.equal(st.controlStripExpanded, false);
  assert.equal(st.appItems.length, 0);
  assert.equal(st.controlStripItems.length, 0);

  // Disconnect restores offline fallback shortcuts and collapsed Control Strip.
  ctrl.handleDisconnect();
  st = ctrl.getState();
  assert.equal(st.connected, false);
  assert.equal(st.isFallback, true);
  assert.equal(st.appName, '');
  assert.equal(st.controlStripExpanded, false);
  assert.equal(st.appItems.length, DEFAULT_OFFLINE_APP_ITEMS.length);
  assert.ok(snapshots.length >= 6);
});

test('renderTouchBarStrip renders app keycaps + right Control Strip, expands/collapses cleanly, and respects enabled:false', () => {
  const { container } = createFakeDom();
  const clicked = [];
  const toggled = [];
  const ctrl = createTouchBarController();
  ctrl.applyState({
    type: 'touchbar-state',
    enabled: true,
    appName: 'Safari',
    bundleId: 'com.apple.Safari',
    appItems: [
      { id: 'tab-new', label: '新建标签', kind: 'key', key: 't', modifiers: ['cmd'], hint: '⌘T', active: true },
      { id: 'tab-locked', label: '已锁定', kind: 'action', action: 'lock', disabled: true },
    ],
  });

  // Collapsed Control Strip (default): app region + 1px divider + collapsed Control Strip ([ ‹ ] + [ ⏯ ] + [ 🔇 ]).
  const summary = renderTouchBarStrip(
    container,
    ctrl.getState(),
    (item, region) => clicked.push({ id: item.id, region }),
    nextExpanded => toggled.push(nextExpanded),
  );

  assert.equal(summary.renderedItems, 2);
  assert.equal(summary.renderedControlItems, 2);
  assert.equal(container.dataset.controlStripExpanded, 'false');
  assert.equal(container.dataset.fallback, 'false');
  assert.equal(container.children.length, 3);

  const [appRegion, divider, controlStrip] = container.children;
  assert.equal(appRegion.className, 'touchbar-app-region');
  assert.equal(divider.className, 'touchbar-control-divider');
  assert.equal(controlStrip.className, 'touchbar-control-strip touchbar-control-strip--collapsed');
  assert.equal(appRegion.children.length, 2);
  assert.equal(controlStrip.children.length, 3); // expand toggle + play/pause + mute

  const firstBtn = appRegion.children[0];
  assert.equal(firstBtn.tagName, 'BUTTON');
  assert.equal(firstBtn.dataset.touchbarId, 'tab-new');
  assert.equal(firstBtn.dataset.active, 'true');
  assert.equal(firstBtn.getAttribute('aria-pressed'), 'true');
  assert.equal(firstBtn.children[0].textContent, '新建标签');
  assert.equal(firstBtn.children[1].textContent, '⌘T');

  firstBtn.click();
  appRegion.children[1].click(); // disabled -> ignored
  controlStrip.children[1].click(); // play-pause
  controlStrip.children[0].click(); // expand toggle

  assert.deepEqual(clicked, [
    { id: 'tab-new', region: 'app' },
    { id: 'ctrl-play-pause', region: 'control-strip' },
  ]);
  assert.deepEqual(toggled, [true]);

  // Expanded Control Strip: replaces lower bar with [ × ] + 7 expanded items.
  ctrl.setControlStripExpanded(true);
  const expandedSummary = renderTouchBarStrip(
    container,
    ctrl.getState(),
    (item, region) => clicked.push({ id: item.id, region }),
    nextExpanded => toggled.push(nextExpanded),
  );
  assert.equal(expandedSummary.renderedItems, 0);
  assert.equal(expandedSummary.renderedControlItems, 7);
  assert.equal(container.dataset.controlStripExpanded, 'true');
  assert.equal(container.children.length, 1);

  const expandedStrip = container.children[0];
  assert.equal(expandedStrip.className, 'touchbar-control-strip touchbar-control-strip--expanded');
  assert.equal(expandedStrip.children.length, 8); // × collapse + 7 items
  assert.equal(expandedStrip.children[0].textContent, '×');
  assert.equal(expandedStrip.children[0].dataset.controlStripToggle, 'collapse');
  assert.equal(expandedStrip.children[1].children[0].textContent, '调度');
  assert.equal(expandedStrip.children[1].children[1].textContent, '⌃↑');

  expandedStrip.children[1].click();
  expandedStrip.children[0].click();
  assert.deepEqual(clicked.at(-1), { id: 'ctrl-mission', region: 'control-strip' });
  assert.deepEqual(toggled, [true, false]);

  // Disabled state empties container cleanly.
  ctrl.applyState({ type: 'touchbar-state', enabled: false, appItems: [] });
  const disabledSummary = renderTouchBarStrip(container, ctrl.getState(), () => {}, () => {});
  assert.deepEqual(disabledSummary, { renderedItems: 0, renderedControlItems: 0 });
  assert.equal(container.children.length, 0);
});

test('touchbar.js strictly complies with CSP (no innerHTML, outerHTML, insertAdjacentHTML, or inline style mutation)', async () => {
  const src = await readFile(new URL('../public/touchbar.js', import.meta.url), 'utf8');
  assert.equal(/innerHTML|outerHTML|insertAdjacentHTML|\.style\.|setAttribute\(\s*['"]style['"]/.test(src), false);
});
