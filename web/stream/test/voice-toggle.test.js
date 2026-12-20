import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { runInNewContext } from 'node:vm';
import {
  buildDictationMessage,
  buildKeyMessage,
  createModifierController,
  deriveDictationControls,
  evaluateDictationClick,
} from '../public/remote.js';
import { activeBarCount } from '../public/ui-state.js';

const read = name => readFileSync(new URL(`../public/${name}`, import.meta.url), 'utf8');
const app = read('app.js');
const html = read('mic.html');
const css = read('style.css');

function section(start, end) {
  const from = app.indexOf(start);
  const to = app.indexOf(end, from);
  assert.ok(from >= 0 && to > from, `missing section: ${start} .. ${end}`);
  return app.slice(from, to);
}

function makeEl(dataset = {}) {
  return Object.assign(new EventTarget(), {
    dataset: { ...dataset },
    hidden: false,
    disabled: false,
    textContent: '',
    attributes: new Map(),
    setAttribute(k, v) { this.attributes.set(k, String(v)); },
    getAttribute(k) { return this.attributes.get(k) ?? null; },
    classList: { toggle() {} },
    setPointerCapture() {},
    getBoundingClientRect: () => ({ width: 360, height: 102 }),
  });
}

function harness({ muted = false, remoteEnabled = true, isController = true } = {}) {
  const sent = [];
  const hapticsCalls = [];
  const notices = [];
  let waveCss = '';
  const fakeWaveSheet = { replaceSync(v) { waveCss = v; } };
  const input = Object.assign(new EventTarget(), {
    value: '',
    placeholder: '',
    focused: false,
    focus() {
      this.focused = true;
      documentMock.activeElement = input;
    },
    blur() {
      this.focused = false;
      if (documentMock.activeElement === input) documentMock.activeElement = null;
    },
  });
  const documentMock = {
    activeElement: null,
    adoptedStyleSheets: [],
  };
  const workspace = makeEl({ imeOpen: 'false', kbdOpen: 'false' });
  const composerCard = makeEl({ mode: 'voice', kbdOpen: 'false', dictating: 'false', hasDraft: 'false' });
  const voiceDeck = makeEl();
  const keyboardDeck = makeEl();
  keyboardDeck.hidden = true;
  const voiceAuxBtn = makeEl({ modeAction: 'cancel' });
  voiceAuxBtn.hidden = true;
  voiceAuxBtn.disabled = true;
  const voiceMainBtn = makeEl({ tone: 'idle', blocked: 'false', muted: String(muted), cancelArmed: 'false', action: 'start' });
  const voiceMainLabel = makeEl();
  voiceMainLabel.textContent = '轻点说话';
  const enterBtn = makeEl({ remoteKey: 'enter', longPressPanel: 'enter', active: 'false' });
  const voiceKbdBtn = makeEl();
  const dictationBtn = makeEl({ tone: 'idle', blocked: 'false', action: 'switch-voice' });
  const dictationLabel = makeEl();
  const dictationCancelBtn = makeEl();
  dictationCancelBtn.hidden = true;
  const captionSkipPolishBtn = makeEl();
  captionSkipPolishBtn.hidden = true;
  const captionSlot = makeEl({ visible: 'false' });
  const kbdToggleBtn = makeEl();
  const kbdSendBtn = makeEl({ empty: 'true' });
  const kbdInputWrap = makeEl({ replicatedValue: '' });
  const kbdToolbar = makeEl();
  kbdToolbar.hidden = true;
  const microStripEl = makeEl({ expanded: 'none' });
  microStripEl.hidden = false;
  const modifiers = createModifierController();
  const session = {
    id: 's1',
    muted,
    peer: { control: { readyState: 'open' } },
  };
  const env = {
    CSSStyleSheet: class { replaceSync(v) { fakeWaveSheet.replaceSync(v); } },
    document: documentMock,
    window: { innerWidth: 393, innerHeight: 852, visualViewport: null },
    remoteWorkspaceEl: workspace,
    remoteTopbarEl: makeEl(),
    screenSlot: makeEl({ visible: 'false' }),
    composerCard,
    voiceDeck,
    keyboardDeck,
    voiceAuxBtn,
    voiceMainBtn,
    voiceMainLabel,
    enterBtn,
    voiceKbdBtn,
    dictationBtn,
    dictationLabel,
    dictationCancelBtn,
    captionSkipPolishBtn,
    captionSlot,
    kbdToggleBtn,
    kbdSendBtn,
    kbdInputWrap,
    kbdInput: input,
    kbdModButtons: [],
    kbdToolbar,
    microStripEl,
    settingsDrawer: { hidden: true },
    trackpad: { setPadSize() {}, setCardinalDpadEnabled() {} },
    trackpadEl: makeEl(),
    DEFAULT_EDGE_WIDTH_PX: 28,
    cardinalDpadEnabled: true,
    phase: 'connected',
    oledActive: false,
    session,
    remoteState: { enabled: remoteEnabled, accessibility: true },
    remoteErrorCode: null,
    controlState: { isController },
    lastCaptionVm: { phase: 'idle', canSkipPolish: false },
    meterBars: [],
    miniMeterBars: [],
    METER_BARS: 20,
    lastLitBars: -1,
    activeBarCount,
    syncScreenStageAspect() {},
    screenController: { setViewportWidth() {} },
    el: () => makeEl(),
    updateMeterStateText() {},
    requireControl: () => env.controlState.isController,
    setMicroPanel() {},
    setMuted(cur, next) { cur.muted = Boolean(next); env.syncDictationAndCaptionSkip(); },
    renderRemoteBanner() {},
    showTrackpadHud(msg) { notices.push(msg); },
    sendControl(msg) { sent.push(msg); return true; },
    buildDictationMessage,
    buildKeyMessage,
    deriveDictationControls,
    evaluateDictationClick,
    createModifierController: () => modifiers,
    haptics: {
      selectionTick() { hapticsCalls.push('tick'); },
      impactMedium() { hapticsCalls.push('medium'); },
      voiceStart() { hapticsCalls.push('voiceStart'); },
      voiceCommit() { hapticsCalls.push('voiceCommit'); },
      tapLight() { hapticsCalls.push('tapLight'); },
      edgeBump() { hapticsCalls.push('bump'); },
    },
    setTimeout,
    clearTimeout,
    viewportSheet: null,
  };

  runInNewContext(
    section('const modifierController =', 'function setSettingsOpen(') +
    section('function syncDictationAndCaptionSkip(', 'function resetRemoteUiState(') +
    section('const VOICE_WAVE_WEIGHTS =', 'function resetMeter(') +
    section('function syncViewportMetrics(', 'window.addEventListener(\'resize\'') +
    section('function triggerVoiceAction(', 'dictationCancelBtn.addEventListener(') +
    section('kbdToggleBtn.addEventListener(', 'kbdPasteBtn?.addEventListener(') +
    section('kbdInput.addEventListener(\'blur\'', 'kbdInput.addEventListener(\'compositionstart\''),
    env,
  );
  env.syncDictationAndCaptionSkip();
  const pointer = (type, props = {}) => {
    const ev = new Event(type, { cancelable: true });
    Object.assign(ev, { pointerId: 1, button: 0, clientY: 700, ...props });
    voiceMainBtn.dispatchEvent(ev);
  };
  return {
    env, sent, hapticsCalls, notices, session, modifiers,
    workspace, composerCard, voiceDeck, keyboardDeck, voiceAuxBtn, voiceMainBtn,
    voiceMainLabel, voiceKbdBtn, dictationBtn, kbdToggleBtn, kbdInput: input, kbdToolbar,
    microStripEl, pointer,
    getWaveCss: () => waveCss,
  };
}

test('voice mode is default; switch to keyboard focuses input, toggle or blur returns to voice in one step with draft badge', () => {
  const h = harness();
  assert.equal(h.env.getComposerMode(), 'voice');
  assert.equal(h.voiceDeck.hidden, false);
  assert.equal(h.keyboardDeck.hidden, true);
  assert.equal(h.microStripEl.hidden, false);
  assert.equal(h.kbdToolbar.hidden, true);
  assert.equal(h.workspace.dataset.imeOpen, 'false');

  // Switch voice -> keyboard (auto focus)
  h.voiceKbdBtn.dispatchEvent(new Event('click'));
  assert.equal(h.env.getComposerMode(), 'keyboard');
  assert.equal(h.env.isKeyboardOpen(), true);
  assert.equal(h.voiceDeck.hidden, true);
  assert.equal(h.keyboardDeck.hidden, false);
  assert.equal(h.microStripEl.hidden, true);
  assert.equal(h.kbdToolbar.hidden, false);
  assert.equal(h.kbdInput.focused, true);
  assert.equal(h.workspace.dataset.imeOpen, 'true');

  // Type draft and collapse IME via #kbd-toggle -> directly returns to voice in one step, draft preserved
  h.kbdInput.value = '保留草稿';
  h.env.syncComposer();
  h.kbdToggleBtn.dispatchEvent(new Event('click'));
  assert.equal(h.env.getComposerMode(), 'voice');
  assert.equal(h.env.isKeyboardOpen(), false);
  assert.equal(h.kbdInput.focused, false);
  assert.equal(h.voiceDeck.hidden, false);
  assert.equal(h.keyboardDeck.hidden, true);
  assert.equal(h.kbdToolbar.hidden, true);
  assert.equal(h.microStripEl.hidden, false);
  assert.equal(h.workspace.dataset.imeOpen, 'false');
  assert.equal(h.kbdInput.value, '保留草稿');
  assert.equal(h.composerCard.dataset.hasDraft, 'true');
  assert.equal(h.voiceKbdBtn.dataset.hasDraft, 'true');
  assert.match(h.voiceKbdBtn.getAttribute('aria-label'), /有未发送草稿/);
  assert.deepEqual(h.sent, []);

  // Re-open keyboard from toolbar -> draft intact, real blur returns to voice in one step
  h.voiceKbdBtn.dispatchEvent(new Event('click'));
  assert.equal(h.env.getComposerMode(), 'keyboard');
  assert.equal(h.kbdInput.focused, true);
  assert.equal(h.kbdInput.value, '保留草稿');
  h.kbdInput.blur();
  h.kbdInput.dispatchEvent(new Event('blur'));
  assert.equal(h.env.getComposerMode(), 'voice');
  assert.equal(h.env.isKeyboardOpen(), false);
  assert.equal(h.kbdInput.value, '保留草稿');
  assert.equal(h.voiceKbdBtn.dataset.hasDraft, 'true');

  // Re-open keyboard, then click idle #dictation-btn -> redundant return to voice, blur, keep draft, no start
  h.voiceKbdBtn.dispatchEvent(new Event('click'));
  assert.equal(h.kbdInput.focused, true);
  h.dictationBtn.dispatchEvent(new Event('click'));
  assert.equal(h.env.getComposerMode(), 'voice');
  assert.equal(h.env.isKeyboardOpen(), false);
  assert.equal(h.kbdInput.focused, false);
  assert.equal(h.voiceDeck.hidden, false);
  assert.equal(h.keyboardDeck.hidden, true);
  assert.equal(h.microStripEl.hidden, false);
  assert.equal(h.kbdToolbar.hidden, true);
  assert.equal(h.kbdInput.value, '保留草稿');
  assert.equal(h.composerCard.dataset.hasDraft, 'true');
  assert.equal(h.voiceKbdBtn.dataset.hasDraft, 'true');
  assert.match(h.voiceKbdBtn.getAttribute('aria-label'), /有未发送草稿/);
  assert.deepEqual(h.sent, []);
});

test('visualViewport soft keyboard close returns to voice mode without false-closing on desktop', () => {
  const vv = Object.assign(new EventTarget(), { height: 852, offsetTop: 0 });
  const h = harness();
  h.env.window.visualViewport = vv;
  h.env.syncViewportMetrics();

  h.voiceKbdBtn.dispatchEvent(new Event('click'));
  assert.equal(h.env.getComposerMode(), 'keyboard');
  // Without prior shrink (desktop Chrome / animation start), resize at full height stays open
  h.env.handleVisualViewportResize();
  assert.equal(h.env.getComposerMode(), 'keyboard');

  // Simulate soft keyboard opening then dismissing via OS button without blur
  h.kbdInput.value = '系统收起草稿';
  vv.height = 510;
  h.env.handleVisualViewportResize();
  assert.equal(h.env.getComposerMode(), 'keyboard');

  vv.height = 852;
  h.env.handleVisualViewportResize();
  assert.equal(h.env.getComposerMode(), 'voice');
  assert.equal(h.env.isKeyboardOpen(), false);
  assert.equal(h.kbdInput.focused, false);
  assert.equal(h.kbdInput.value, '系统收起草稿');
  assert.equal(h.voiceKbdBtn.dataset.hasDraft, 'true');
});

test('switching to keyboard while listening preserves background dictation and exposes green stop button', () => {
  const h = harness();
  h.env.lastCaptionVm = { phase: 'listening', canSkipPolish: false };
  h.env.syncDictationAndCaptionSkip();
  assert.equal(h.voiceMainBtn.dataset.tone, 'recording');
  assert.equal(h.voiceMainLabel.textContent, '听写中');
  assert.equal(h.voiceAuxBtn.hidden, false);
  assert.equal(h.voiceAuxBtn.dataset.modeAction, 'cancel');

  h.voiceKbdBtn.dispatchEvent(new Event('click'));
  assert.equal(h.env.getComposerMode(), 'keyboard');
  assert.deepEqual(h.sent, []);
  assert.equal(h.dictationBtn.dataset.tone, 'recording');
  assert.equal(h.dictationBtn.dataset.action, 'stop');

  h.dictationBtn.dispatchEvent(new Event('click'));
  assert.deepEqual(h.sent, [{ type: 'dictation', action: 'stop' }]);
});

test('voice main button supports short tap toggle, >=260ms push-to-talk, and >=56px slide-up cancel', context => {
  context.mock.timers.enable({ apis: ['setTimeout'] });
  const h = harness();

  // Short tap (<260ms) starts dictation
  h.pointer('pointerdown');
  context.mock.timers.tick(120);
  h.pointer('pointerup');
  h.voiceMainBtn.dispatchEvent(new Event('click')); // suppressed trailing click
  assert.deepEqual(h.sent, [{ type: 'dictation', action: 'start' }]);

  // Second short tap while listening stops
  h.env.lastCaptionVm = { phase: 'listening', canSkipPolish: false };
  h.env.syncDictationAndCaptionSkip();
  h.pointer('pointerdown');
  h.pointer('pointerup');
  assert.deepEqual(h.sent.at(-1), { type: 'dictation', action: 'stop' });

  // Long press (>=260ms) starts, release stops
  h.sent.length = 0;
  h.env.lastCaptionVm = { phase: 'idle', canSkipPolish: false };
  h.env.syncDictationAndCaptionSkip();
  h.pointer('pointerdown', { clientY: 700 });
  context.mock.timers.tick(260);
  assert.deepEqual(h.sent, [{ type: 'dictation', action: 'start' }]);
  h.env.lastCaptionVm = { phase: 'listening', canSkipPolish: false };
  h.env.syncDictationAndCaptionSkip();
  h.pointer('pointerup', { clientY: 690 });
  assert.deepEqual(h.sent, [
    { type: 'dictation', action: 'start' },
    { type: 'dictation', action: 'stop' },
  ]);

  // Long press + slide up >=56px arms cancel and release sends cancel
  h.sent.length = 0;
  h.env.lastCaptionVm = { phase: 'idle', canSkipPolish: false };
  h.env.syncDictationAndCaptionSkip();
  h.pointer('pointerdown', { clientY: 700 });
  context.mock.timers.tick(260);
  h.env.lastCaptionVm = { phase: 'listening', canSkipPolish: false };
  h.env.syncDictationAndCaptionSkip();
  h.pointer('pointermove', { clientY: 640 }); // dy = 60 >= 56
  assert.equal(h.voiceMainBtn.dataset.cancelArmed, 'true');
  assert.equal(h.voiceMainLabel.textContent, '松手取消');
  h.pointer('pointerup', { clientY: 640 });
  assert.equal(h.voiceMainBtn.dataset.cancelArmed, 'false');
  assert.deepEqual(h.sent.at(-1), { type: 'dictation', action: 'cancel' });
});

test('voice aux button is hidden when idle and cancels dictation when active; muted/polish/blocked states render cleanly', () => {
  const h = harness({ muted: true });
  assert.equal(h.voiceMainBtn.dataset.muted, 'true');
  assert.equal(h.voiceMainLabel.textContent, '已静音');
  assert.equal(h.voiceAuxBtn.hidden, true);
  assert.equal(h.voiceAuxBtn.disabled, true);

  // Clicking hidden idle aux button sends nothing
  h.voiceAuxBtn.dispatchEvent(new Event('click'));
  assert.deepEqual(h.sent, []);

  // Tapping muted voice main button unmutes and starts dictation
  h.voiceMainBtn.dispatchEvent(new Event('click'));
  assert.equal(h.session.muted, false);
  assert.deepEqual(h.sent.pop(), { type: 'dictation', action: 'start' });

  // Polishing skippable state + visible red cancel aux button
  h.env.lastCaptionVm = { phase: 'polishing', canSkipPolish: true };
  h.env.syncDictationAndCaptionSkip();
  assert.equal(h.voiceMainBtn.dataset.tone, 'ai');
  assert.equal(h.voiceMainLabel.textContent, '跳过润色');
  assert.equal(h.voiceAuxBtn.hidden, false);
  assert.equal(h.voiceAuxBtn.disabled, false);
  assert.equal(h.env.enterBtn.hidden, true, 'Enter button must hide during active dictation');
  assert.equal(h.env.enterBtn.disabled, true, 'Enter button must be disabled during active dictation');
  assert.equal(h.voiceAuxBtn.dataset.modeAction, 'cancel');
  h.voiceAuxBtn.dispatchEvent(new Event('click'));
  assert.deepEqual(h.sent.pop(), { type: 'dictation', action: 'cancel' });

  // Blocked states
  const blocked = harness({ isController: false });
  assert.equal(blocked.voiceMainBtn.dataset.blocked, 'true');
  assert.equal(blocked.voiceMainLabel.textContent, '未获控制');
  assert.equal(blocked.voiceAuxBtn.hidden, true);
  const disabled = harness({ remoteEnabled: false });
  assert.equal(disabled.voiceMainBtn.dataset.blocked, 'true');
  assert.equal(disabled.voiceMainLabel.textContent, '麦未就绪');
  assert.equal(disabled.voiceAuxBtn.hidden, true);
});

test('W14-v5 micro-strip 5-key main row, bottom-deck large Enter, long-press without misfire, and collapse flows', context => {
  context.mock.timers.enable({ apis: ['setTimeout'] });
  const sent = [];
  const ticks = [];
  const workspace = makeEl({ imeOpen: 'false' });
  const microStripEl = makeEl({ expanded: 'none' });
  const microMainEl = makeEl();
  const panels = {
    media: makeEl(),
    spaces: makeEl(),
    nav: makeEl(),
    delete: makeEl(),
    system: makeEl(),
    edit: makeEl(),
    enter: makeEl(),
  };
  for (const p of Object.values(panels)) p.hidden = true;
  const navToggleBtn = makeEl({ microToggle: 'nav', active: 'false' });
  const backspaceBtn = makeEl({ remoteKey: 'backspace', longPressPanel: 'delete', active: 'false' });
  const escapeBtn = makeEl({ remoteKey: 'escape', longPressPanel: 'system', active: 'false' });
  const undoBtn = makeEl({ remoteKey: 'z', remoteMods: 'cmd', longPressPanel: 'edit', active: 'false' });
  const enterBtn = makeEl({ remoteKey: 'enter', longPressPanel: 'enter', active: 'false' });
  enterBtn.id = 'key-enter';
  const modifiers = createModifierController();
  const byId = {
    'micro-strip': microStripEl,
    'micro-main': microMainEl,
    'micro-media': panels.media,
    'micro-spaces': panels.spaces,
    'micro-nav': panels.nav,
    'micro-delete': panels.delete,
    'micro-system': panels.system,
    'micro-edit': panels.edit,
    'micro-enter': panels.enter,
    'nav-toggle': navToggleBtn,
    'key-backspace': backspaceBtn,
    'key-escape': escapeBtn,
    'key-undo': undoBtn,
    'key-enter': enterBtn,
  };
  const env = {
    remoteWorkspaceEl: workspace,
    microStripEl,
    microMainEl,
    microMediaEl: panels.media,
    microSpacesEl: panels.spaces,
    microNavEl: panels.nav,
    microDeleteEl: panels.delete,
    microSystemEl: panels.system,
    microEditEl: panels.edit,
    microEnterEl: panels.enter,
    navToggleBtn,
    backspaceBtn,
    escapeBtn,
    undoBtn,
    enterBtn,
    window: { addEventListener() {} },
    keyboardOpen: false,
    document: { activeElement: null },
    kbdInput: null,
    modifierController: modifiers,
    renderModifiers() {},
    buildKeyMessage,
    buildMediaMessage: action => ({ type: 'media', action }),
    createKeyRepeater: () => ({ start: () => false, stop() {} }),
    sendControl: msg => { sent.push(msg); return true; },
    haptics: {
      selectionTick() { ticks.push('tick'); },
      impactMedium() { ticks.push('medium'); },
    },
    noteRemoteActivity() {},
    setTimeout,
    clearTimeout,
    el: id => byId[id] ?? makeEl(),
  };
  runInNewContext(
    section('const MICRO_PANELS =', 'function syncDictationAndCaptionSkip(') +
    section('const MICRO_LONG_PRESS_MS =', 'function triggerVoiceAction('),
    env,
  );

  const makeTarget = (btn, selectors) => Object.assign(btn, {
    closest(sel) {
      return selectors.includes(sel) ? btn : null;
    },
  });
  const dispatchOn = (type, target, props = {}) => {
    const ev = new Event(type, { cancelable: true });
    Object.defineProperty(ev, 'target', { value: target });
    Object.assign(ev, { pointerId: 7, button: 0, clientX: 100, clientY: 600, ...props });
    workspace.dispatchEvent(ev);
  };

  // 1) Tap nav toggle -> opens/closes #micro-nav without sending keys
  const navTarget = makeTarget(navToggleBtn, ['[data-micro-toggle]', '#micro-strip']);
  dispatchOn('click', navTarget);
  assert.equal(microStripEl.dataset.expanded, 'nav');
  assert.equal(panels.nav.hidden, false);
  assert.equal(microMainEl.hidden, false);
  assert.equal(navToggleBtn.getAttribute('aria-expanded'), 'true');
  dispatchOn('click', navTarget);
  assert.equal(microStripEl.dataset.expanded, 'none');
  assert.equal(panels.nav.hidden, true);
  assert.deepEqual(sent, []);

  // 2) Long-press >=320ms on Backspace / Esc / Cmd+Z / Enter opens sub-row and NEVER fires the key
  const cases = [
    [backspaceBtn, 'delete'],
    [escapeBtn, 'system'],
    [undoBtn, 'edit'],
    [enterBtn, 'enter'],
  ];
  for (const [btn, expectedPanel] of cases) {
    const target = makeTarget(btn, ['[data-long-press-panel]', '[data-remote-key]', '#micro-strip']);
    sent.length = 0;
    dispatchOn('pointerdown', target);
    context.mock.timers.tick(320);
    assert.equal(microStripEl.dataset.expanded, expectedPanel);
    assert.equal(panels[expectedPanel].hidden, false);
    assert.equal(btn.getAttribute('aria-expanded'), 'true');
    dispatchOn('pointerup', target);
    dispatchOn('click', target); // suppressed trailing click
    assert.deepEqual(sent, [], `${expectedPanel} long-press must not misfire key`);

    // Tap corresponding trigger again while expanded -> collapses without sending key
    dispatchOn('click', target);
    assert.equal(microStripEl.dataset.expanded, 'none');
    assert.equal(panels[expectedPanel].hidden, true);
    assert.deepEqual(sent, [], `${expectedPanel} collapse tap must not misfire key`);
  }

  // 3) Short tap (<320ms) sends exact key, and Enter applies & consumes active modifiers
  modifiers.tap('shift');
  const enterTarget = makeTarget(enterBtn, ['[data-long-press-panel]', '[data-remote-key]', '#micro-strip']);
  dispatchOn('pointerdown', enterTarget);
  context.mock.timers.tick(120);
  dispatchOn('pointerup', enterTarget);
  dispatchOn('click', enterTarget);
  assert.deepEqual(sent, [{ type: 'key', key: 'enter', modifiers: ['shift'] }]);
  assert.deepEqual(modifiers.getActiveModifiers(), []);

  // 4) Short tap on Backspace / Esc / Undo
  for (const [btn, expected] of [
    [backspaceBtn, { type: 'key', key: 'backspace', modifiers: [] }],
    [escapeBtn, { type: 'key', key: 'escape', modifiers: [] }],
    [undoBtn, { type: 'key', key: 'z', modifiers: ['cmd'] }],
  ]) {
    sent.length = 0;
    const t = makeTarget(btn, ['[data-long-press-panel]', '[data-remote-key]', '#micro-strip']);
    dispatchOn('pointerdown', t);
    context.mock.timers.tick(80);
    dispatchOn('pointerup', t);
    dispatchOn('click', t);
    assert.deepEqual(sent, [expected]);
  }

  // 5) System -> Media / Spaces chaining, Escape collapses, blank area collapses, close button collapses
  sent.length = 0;
  const escTarget = makeTarget(escapeBtn, ['[data-long-press-panel]', '[data-remote-key]', '#micro-strip']);
  const mediaToggle = makeTarget(makeEl({ microToggle: 'media' }), ['[data-micro-toggle]', '#micro-strip']);
  const spacesToggle = makeTarget(makeEl({ microToggle: 'spaces' }), ['[data-micro-toggle]', '#micro-strip']);
  const closeBtn = makeTarget(makeEl(), ['[data-micro-close]', '#micro-strip']);
  const blankTarget = makeTarget(makeEl(), []);
  env.setMicroPanel('system');
  dispatchOn('click', mediaToggle);
  assert.equal(microStripEl.dataset.expanded, 'media');
  assert.equal(panels.media.hidden, false);
  assert.equal(escapeBtn.getAttribute('aria-expanded'), 'true');
  dispatchOn('click', escTarget);
  assert.equal(microStripEl.dataset.expanded, 'none');
  env.setMicroPanel('system');
  dispatchOn('click', spacesToggle);
  assert.equal(microStripEl.dataset.expanded, 'spaces');
  assert.equal(panels.spaces.hidden, false);
  dispatchOn('click', closeBtn);
  assert.equal(microStripEl.dataset.expanded, 'none');
  env.setMicroPanel('edit');
  dispatchOn('click', blankTarget);
  assert.equal(microStripEl.dataset.expanded, 'none');
  assert.deepEqual(sent, []);
});

test('drawMeter drives 5 voice wave CSS variables safely without inline style mutations', () => {
  const h = harness();
  h.env.drawMeter(0.72);
  const wave = h.getWaveCss();
  for (let i = 1; i <= 5; i++) {
    assert.match(wave, new RegExp(`--voice-wave-${i}:\\s*0\\.\\d+;`));
  }
  assert.doesNotMatch(app, /\.style\./);
});

test('markup and stylesheet enforce W14-v5 5-key strip, dual-key voice deck, floating sub-rows, and equal-height breakpoints', () => {
  assert.match(html, /id="composer-card"[^>]*data-mode="voice"/);
  const microMainMarkup = html.slice(html.indexOf('id="micro-main"'), html.indexOf('</div>', html.indexOf('id="micro-main"')));
  assert.match(microMainMarkup, /id="voice-kbd-btn"[\s\S]*class="voice-draft-dot"[\s\S]*id="nav-toggle"[\s\S]*id="key-backspace"[\s\S]*id="key-escape"[\s\S]*id="key-undo"/);
  assert.doesNotMatch(microMainMarkup, /id="key-enter"/, 'Enter button must be moved out of #micro-main into #voice-deck');
  const subNavIdx = html.indexOf('id="micro-nav"');
  const subDeleteIdx = html.indexOf('id="micro-delete"');
  const subSystemIdx = html.indexOf('id="micro-system"');
  const subEditIdx = html.indexOf('id="micro-edit"');
  const subEnterIdx = html.indexOf('id="micro-enter"');
  const mainIdx = html.indexOf('id="micro-main"');
  for (const idx of [subNavIdx, subDeleteIdx, subSystemIdx, subEditIdx, subEnterIdx]) {
    assert.ok(idx > 0 && idx < mainIdx, 'all 5 new sub-rows must sit above #micro-main');
  }
  const navMarkup = html.slice(subNavIdx, subDeleteIdx);
  assert.equal((navMarkup.match(/data-key-repeat="true"/g) ?? []).length, 4);
  assert.match(navMarkup, /data-remote-key="tab"/);
  const voiceDeckMarkup = html.slice(html.indexOf('id="voice-deck"'), html.indexOf('id="keyboard-deck"'));
  assert.match(voiceDeckMarkup, /id="voice-aux-btn"[^>]*hidden disabled[\s\S]*id="voice-main-btn"[\s\S]*id="key-enter"[^>]*class="voice-enter-btn micro-has-sub"[^>]*data-remote-key="enter"[^>]*data-long-press-panel="enter"/);
  assert.doesNotMatch(voiceDeckMarkup, /voice-aux-icon-enter|id="voice-kbd-btn"/);
  assert.match(css, /\.micro-row-main\s*\{[^}]*grid-template-columns:\s*repeat\(5,\s*minmax\(0,\s*1fr\)\);/);
  assert.match(css, /\.micro-row-sub\s*\{[^}]*position:\s*absolute;/);
  assert.match(css, /\.device-switcher\s*\{[^}]*position:\s*absolute;/);
  assert.match(css, /\.voice-enter-btn\s*\{[^}]*flex:\s*0\s+0\s+27%;[^}]*min-width:\s*74px;[^}]*max-width:\s*104px;[^}]*height:\s*80px;/);
  assert.match(css, /\.micro-has-sub::after\s*\{[^}]*width:\s*3px;[^}]*height:\s*3px;/);
  assert.match(css, /@media \(max-width:\s*350px\)[\s\S]*\.micro-row-sub \.micro-btn-labeled/);
  assert.equal((html.match(/class="voice-wave-bar"/g) ?? []).length, 5);
  assert.match(html, /class="voice-draft-dot"/);
  assert.match(html, /id="remote-workspace"[^>]*data-ime-open="false"/);

  for (const token of [
    '--voice-btn-bg',
    '--voice-btn-bg-active',
    '--voice-btn-border',
    '--voice-btn-fg',
    '--voice-side-bg-hover',
    '--voice-draft-dot',
  ]) {
    const matches = css.match(new RegExp(`${token}:`, 'g')) ?? [];
    assert.equal(matches.length, 2, `${token} must be defined in dark and light themes`);
  }

  assert.match(css, /#micro-main \.micro-btn\s*\{[^}]*height:\s*36px;[^}]*min-height:\s*36px;/);
  assert.match(css, /\.remote-workspace\[data-ime-open="true"\]\s+\.apps-bar/);
  assert.doesNotMatch(css, /\.remote-workspace\[data-kbd-open="true"\]\s+\.apps-bar/);
  assert.match(css, /\.composer-card\[data-mode="voice"\]\s*\{[^}]*height:\s*102px;/);
  assert.match(css, /@media \(max-width:\s*350px\)[\s\S]*height:\s*98px;/);
  assert.match(css, /@media \(max-height:\s*480px\)[\s\S]*height:\s*88px;/);
  assert.match(css, /\.voice-main-btn\s*\{[^}]*touch-action:\s*none;[^}]*user-select:\s*none;[^}]*-webkit-touch-callout:\s*none;/);
  assert.match(app, /composerCard\?\.getBoundingClientRect\(\)\.height \|\| 102/);
});

test('W14-v5 unified topbar & pre-connect device switcher dropdown sorts online first, handles cluster hosts, Esc & empty state', () => {
  const makeNode = (tag = 'div') => {
    const node = Object.assign(new EventTarget(), {
      tagName: tag.toUpperCase(),
      className: '',
      type: '',
      textContent: '',
      hidden: false,
      dataset: {},
      children: [],
      attributes: new Map(),
      setAttribute(k, v) { this.attributes.set(k, String(v)); },
      getAttribute(k) { return this.attributes.get(k) ?? null; },
      appendChild(child) { this.children.push(child); return child; },
      append(...items) { this.children.push(...items); },
      replaceChildren(...items) { this.children = [...items]; },
    });
    return node;
  };

  const doc = new EventTarget();
  doc.createElement = tag => makeNode(tag);
  doc.createElementNS = (_ns, tag) => makeNode(tag);

  const savedHosts = [
    { id: 'aaaa1111aaaa1111aaaa1111aaaa1111', deviceName: 'Office Mini', ip: '192.168.1.20', computePort: 8000 },
    { id: 'bbbb2222bbbb2222bbbb2222bbbb2222', deviceName: 'Local Mac', ip: '127.0.0.1', computePort: 8000 },
    { id: 'cccc3333cccc3333cccc3333cccc3333', deviceName: 'Studio Pro', ip: '192.168.1.30', computePort: 8000 },
  ];
  const probeMap = new Map([
    ['aaaa1111aaaa1111aaaa1111aaaa1111', { id: 'aaaa1111aaaa1111aaaa1111aaaa1111', status: 'offline', latencyMs: null }],
    ['bbbb2222bbbb2222bbbb2222bbbb2222', { id: 'bbbb2222bbbb2222bbbb2222bbbb2222', status: 'online', latencyMs: 12 }],
    ['cccc3333cccc3333cccc3333cccc3333', { id: 'cccc3333cccc3333cccc3333cccc3333', status: 'online', latencyMs: 4 }],
  ]);

  const topbarDeviceBtn = makeNode('button');
  const statusPillBtn = makeNode('button');
  const deviceSwitcherEl = makeNode('div');
  deviceSwitcherEl.hidden = true;
  const deviceSwitcherListEl = makeNode('div');
  const preDeviceSwitcherEl = makeNode('div');
  preDeviceSwitcherEl.hidden = true;
  const preDeviceSwitcherListEl = makeNode('div');

  const env = {
    document: doc,
    id: 'aaaa1111aaaa1111aaaa1111aaaa1111',
    phase: 'connected',
    deviceSwitcherOpen: false,
    clusterState: {
      enabled: true,
      activeHostId: 'mac-2',
      hosts: [
        { id: 'mac-1', name: 'Offline Mac', online: false },
        { id: 'mac-2', name: 'Primary Mac', online: true },
      ],
    },
    topbarDeviceBtn,
    statusPillBtn,
    deviceSwitcherEl,
    deviceSwitcherListEl,
    preDeviceSwitcherEl,
    preDeviceSwitcherListEl,
    savedHostProbeMap: probeMap,
    safeLocalStorage: () => null,
    readSavedHosts: () => env._hosts,
    _hosts: savedHosts,
    sortSavedHostsWithProbe: (hosts, pMap, currentId) => hosts.slice().sort((a, b) => {
      if (currentId) {
        const ac = a.id === currentId ? 0 : 1;
        const bc = b.id === currentId ? 0 : 1;
        if (ac !== bc) return ac - bc;
      }
      const rank = s => ({ online: 0, unverified: 1, offline: 2 }[s] ?? 1);
      return rank(pMap.get(a.id)?.status) - rank(pMap.get(b.id)?.status);
    }),
    shouldShowClusterBar: cs => Boolean(cs && cs.enabled && cs.hosts.length > 1),
    formatProbeLabel: p => p?.status === 'online' ? `在线 · ${p.latencyMs}ms` : '未响应',
    setKeyboardOpen() {},
    refreshSavedHostProbes() {},
  };

  runInNewContext(
    section('function createCheckmarkIcon()', 'function renderHostInfo()'),
    env,
  );

  // Connected state opens #device-switcher with cluster hosts (online first) + saved hosts (current & online first, loopback badge)
  env.setDeviceSwitcherOpen(true);
  assert.equal(deviceSwitcherEl.hidden, false);
  assert.equal(preDeviceSwitcherEl.hidden, true);
  assert.equal(topbarDeviceBtn.getAttribute('aria-expanded'), 'true');
  assert.equal(statusPillBtn.getAttribute('aria-expanded'), 'false');
  const options = deviceSwitcherListEl.children.filter(c => c.getAttribute('role') === 'option');
  assert.equal(options.length, 5);
  // First 2 are cluster hosts sorted online first
  assert.equal(options[0].dataset.clusterHostId, 'mac-2');
  assert.equal(options[0].getAttribute('aria-selected'), 'true');
  assert.equal(options[1].dataset.clusterHostId, 'mac-1');
  assert.equal(options[1].dataset.online, 'false');
  // Next 3 are saved hosts (current, then online, loopback has 本机 badge)
  assert.equal(options[2].dataset.id, 'aaaa1111aaaa1111aaaa1111aaaa1111');
  assert.equal(options[2].getAttribute('aria-selected'), 'true');
  assert.equal(options[3].dataset.id, 'bbbb2222bbbb2222bbbb2222bbbb2222');
  assert.equal(options[3].children[0].dataset.probe, 'online');
  const localBadge = options[3].children[1].children[0].children.find(n => n.className === 'device-switcher-badge');
  assert.equal(localBadge?.textContent, '本机');

  // Disconnected state with zero saved hosts still opens #pre-device-switcher with empty hint
  env.phase = 'disconnected';
  env.id = null;
  env._hosts = [];
  env.setDeviceSwitcherOpen(true);
  assert.equal(deviceSwitcherEl.hidden, true);
  assert.equal(preDeviceSwitcherEl.hidden, false);
  assert.equal(statusPillBtn.getAttribute('aria-expanded'), 'true');
  assert.equal(preDeviceSwitcherListEl.children[0].className, 'device-switcher-empty');
  assert.match(preDeviceSwitcherListEl.children[0].textContent, /暂无已保存/);
});
