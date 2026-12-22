import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import {
  DEFAULT_OFFLINE_APP_ITEMS,
  DEFAULT_OFFLINE_MYPELESS_ITEMS,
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

test('parseTouchBarState validates fields, filters illegal kinds, clamps lengths, and strips injection chars', () => {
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
      { id: 'ai-1', label: '精简', kind: 'ai', action: 'concise' },
      { id: 'ai-bad', label: '越权', kind: 'ai', action: '<script>' },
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

  assert.equal(parsed.mypelessItems.length, 2);
  assert.equal(parsed.mypelessItems[0].id, 'ai-1');
  assert.equal(parsed.mypelessItems[0].tone, 'ai');
  assert.equal(parsed.mypelessItems[1].id, 'ai-1-2');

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

test('buildTouchBarCommand maps key, media, ai, and action items and rejects invalid payloads', () => {
  assert.deepEqual(
    buildTouchBarCommand({ kind: 'key', key: 'Z', modifiers: ['shift', 'cmd', 'invalid'] }),
    { type: 'key', key: 'z', modifiers: ['cmd', 'shift'] },
  );
  assert.deepEqual(
    buildTouchBarCommand({ kind: 'media', action: 'play-pause' }),
    { type: 'media', action: 'play-pause' },
  );
  assert.deepEqual(
    buildTouchBarCommand({ kind: 'ai', action: 'polish.formal' }),
    { type: 'touchbar-action', kind: 'ai', action: 'polish.formal' },
  );
  assert.deepEqual(
    buildTouchBarCommand({ kind: 'action', action: 'window:split-right' }),
    { type: 'touchbar-action', kind: 'action', action: 'window:split-right' },
  );

  assert.equal(buildTouchBarCommand(null), null);
  assert.equal(buildTouchBarCommand({ kind: 'unknown', action: 'foo' }), null);
  assert.equal(buildTouchBarCommand({ kind: 'key', key: 'F15' }), null);
  assert.equal(buildTouchBarCommand({ kind: 'media', action: 'next' }), null);
  assert.equal(buildTouchBarCommand({ kind: 'ai', action: 'javascript:alert(1)' }), null);
  assert.equal(buildTouchBarCommand({ kind: 'action', action: '' }), null);
});

test('createTouchBarController manages dual/single modes, collapse state, execution, and offline fallback', () => {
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

  // Initial state is offline fallback with universal quick strip and Mypeless AI row.
  const init = ctrl.getState();
  assert.equal(init.connected, false);
  assert.equal(init.isFallback, true);
  assert.equal(init.layoutMode, 'dual');
  assert.equal(init.collapsed, false);
  assert.equal(init.appItems.length, DEFAULT_OFFLINE_APP_ITEMS.length);
  assert.equal(init.mypelessItems.length, DEFAULT_OFFLINE_MYPELESS_ITEMS.length);
  assert.equal(init.visibleRows.length, 2);

  // Execute an offline fallback item by ID.
  const fallbackExec = ctrl.executeItem('fallback-copy');
  assert.equal(fallbackExec.ok, true);
  assert.deepEqual(fallbackExec.command, { type: 'key', key: 'c', modifiers: ['cmd'] });
  assert.equal(executed.length, 1);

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
    mypelessItems: [
      { id: 'ai-explain', label: '解释代码', kind: 'ai', action: 'explain-code' },
    ],
  }), true);

  let st = ctrl.getState();
  assert.equal(st.connected, true);
  assert.equal(st.isFallback, false);
  assert.equal(st.appName, 'Xcode');
  assert.equal(st.visibleRows.length, 2);
  assert.equal(st.visibleRows[0].label, 'Xcode');
  assert.equal(st.visibleRows[1].label, 'Mypeless AI');

  // Disabled item cannot be executed.
  assert.equal(ctrl.executeItem('disabled-btn').ok, false);
  assert.equal(ctrl.executeItem('ai-explain').ok, true);
  assert.deepEqual(executed[1].cmd, { type: 'touchbar-action', kind: 'ai', action: 'explain-code' });

  // Single-row mode switches cleanly between app and mypeless tabs.
  assert.equal(ctrl.setLayoutMode('single'), true);
  assert.equal(ctrl.getState().visibleRows.length, 1);
  assert.equal(ctrl.getState().visibleRows[0].id, 'app');

  assert.equal(ctrl.setActiveTab('mypeless'), true);
  assert.equal(ctrl.getState().visibleRows.length, 1);
  assert.equal(ctrl.getState().visibleRows[0].id, 'mypeless');
  assert.equal(ctrl.setActiveTab('invalid'), false);
  assert.equal(ctrl.setLayoutMode('invalid'), false);

  // Collapsed state hides rows and survives disconnect.
  assert.equal(ctrl.toggleCollapsed(), true);
  assert.equal(ctrl.getState().visibleRows.length, 0);

  // Disconnect clears server context and restores offline fallback items while preserving UI prefs.
  ctrl.handleDisconnect();
  st = ctrl.getState();
  assert.equal(st.connected, false);
  assert.equal(st.isFallback, true);
  assert.equal(st.appName, '');
  assert.equal(st.bundleId, '');
  assert.equal(st.layoutMode, 'single');
  assert.equal(st.activeTab, 'mypeless');
  assert.equal(st.collapsed, true);
  assert.equal(st.appItems.length, DEFAULT_OFFLINE_APP_ITEMS.length);

  // Uncollapse shows fallback row again.
  assert.equal(ctrl.setCollapsed(false), true);
  assert.equal(ctrl.getState().visibleRows.length, 1);
  assert.equal(ctrl.getState().visibleRows[0].id, 'mypeless');
  assert.ok(snapshots.length >= 6);
});

test('renderTouchBarStrip renders safely via DOM APIs only, wires click callbacks, and escapes untrusted text', () => {
  const { container } = createFakeDom();
  const clicked = [];
  const ctrl = createTouchBarController();
  ctrl.applyState({
    type: 'touchbar-state',
    enabled: true,
    appName: 'Safari',
    bundleId: 'com.apple.Safari',
    appItems: [
      { id: 'tab-new', label: '新建标签', kind: 'key', key: 't', modifiers: ['cmd'], icon: '+', hint: '⌘T', active: true },
      { id: 'tab-locked', label: '已锁定', kind: 'action', action: 'lock', disabled: true },
    ],
    mypelessItems: [
      { id: 'ai-sum', label: '总结网页', kind: 'ai', action: 'summarize' },
    ],
  });

  const summary = renderTouchBarStrip(container, ctrl.getState(), (item, rowId) => {
    clicked.push({ id: item.id, rowId });
  });

  assert.equal(summary.renderedRows, 2);
  assert.equal(summary.renderedItems, 3);
  assert.equal(container.dataset.layoutMode, 'dual');
  assert.equal(container.dataset.collapsed, 'false');
  assert.equal(container.dataset.fallback, 'false');
  assert.equal(container.children.length, 2);

  const appRow = container.children[0];
  assert.equal(appRow.dataset.touchbarRow, 'app');
  assert.equal(appRow.children.length, 2);

  const firstBtn = appRow.children[0];
  assert.equal(firstBtn.tagName, 'BUTTON');
  assert.equal(firstBtn.type, 'button');
  assert.equal(firstBtn.dataset.touchbarId, 'tab-new');
  assert.equal(firstBtn.dataset.touchbarKind, 'key');
  assert.equal(firstBtn.dataset.active, 'true');
  assert.equal(firstBtn.getAttribute('aria-pressed'), 'true');
  assert.equal(firstBtn.children[0].textContent, '+');
  assert.equal(firstBtn.children[1].textContent, '新建标签');
  assert.equal(firstBtn.children[2].textContent, '⌘T');

  firstBtn.click();
  appRow.children[1].click(); // disabled -> ignored
  container.children[1].children[0].click();

  assert.deepEqual(clicked, [
    { id: 'tab-new', rowId: 'app' },
    { id: 'ai-sum', rowId: 'mypeless' },
  ]);

  // Collapsed state empties rendered rows cleanly.
  ctrl.setCollapsed(true);
  const collapsedSummary = renderTouchBarStrip(container, ctrl.getState(), () => {});
  assert.deepEqual(collapsedSummary, { renderedRows: 0, renderedItems: 0 });
  assert.equal(container.dataset.collapsed, 'true');
  assert.equal(container.children.length, 0);
});

test('touchbar.js strictly complies with CSP (no innerHTML, outerHTML, insertAdjacentHTML, or inline style mutation)', async () => {
  const src = await readFile(new URL('../public/touchbar.js', import.meta.url), 'utf8');
  assert.equal(/innerHTML|outerHTML|insertAdjacentHTML|\.style\.|setAttribute\(\s*['"]style['"]/.test(src), false);
});
