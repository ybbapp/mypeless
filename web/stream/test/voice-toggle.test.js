import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { runInNewContext } from 'node:vm';
import {
  buildActivateAppMessage,
  buildDictationMessage,
  buildKeyMessage,
  buildModifiersMessage,
  buildMouseButtonMessage,
  buildMouseClickMessage,
  createModifierController,
  createRemoteAppSwitchController,
  deriveDictationControls,
  evaluateDictationClick,
} from '../public/remote.js';
import { createInputFrameCoalescer, createTrackpadController } from '../public/trackpad.js';
import { activeBarCount, createVoiceGuideController, getVoiceCopy } from '../public/ui-state.js';
import {
  buildTouchBarCommand,
  createTouchBarController,
  renderTouchBarStrip,
} from '../public/touchbar.js';
import {
  buildInputMirrorRequest,
  createInputMirrorController,
} from '../public/input-mirror.js';
import {
  CLIPBOARD_SYNC_MODES,
  buildClipboardPushMessage,
  buildClipboardSetModeMessage,
  createClipboardSyncController,
} from '../public/clipboard-sync.js';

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

function harness({ muted = false, remoteEnabled = true, isController = true, storage = null } = {}) {
  const sent = [];
  const hapticsCalls = [];
  const notices = [];
  const sheets = [];
  let waveCss = '';
  let progressCss = '';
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
    documentElement: { lang: 'zh-CN' },
  };
  const workspace = makeEl({ imeOpen: 'false', kbdOpen: 'false' });
  const composerCard = makeEl({ mode: 'voice', kbdOpen: 'false', dictating: 'false', hasDraft: 'false' });
  const voiceGuidePill = makeEl({ visible: 'false' });
  const voiceGuideText = makeEl();
  const voiceDeck = makeEl();
  const keyboardDeck = makeEl();
  keyboardDeck.hidden = true;
  const voiceAuxBtn = makeEl({ modeAction: 'cancel' });
  voiceAuxBtn.hidden = true;
  voiceAuxBtn.disabled = true;
  const voiceAttachBtn = makeEl({ busy: 'false' });
  const voiceMainBtn = makeEl({
    tone: 'idle',
    voiceMode: 'idle',
    blocked: 'false',
    muted: String(muted),
    cancelArmed: 'false',
    guideSettled: 'false',
    action: 'start',
  });
  const voiceMainLabel = makeEl();
  voiceMainLabel.textContent = '按住说话';
  const voiceMainSub = makeEl();
  voiceMainSub.textContent = '轻点持续听写';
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
  const voiceGuide = createVoiceGuideController({
    storage,
    lang: 'zh-CN',
    onChange(snap) {
      voiceGuidePill.dataset.visible = String(Boolean(snap.visible));
      voiceGuidePill.setAttribute('aria-hidden', String(!snap.visible));
      if (snap.text) voiceGuideText.textContent = snap.text;
      voiceMainBtn.dataset.guideSettled = String(Boolean(snap.settled));
    },
  });
  const session = {
    id: 's1',
    muted,
    peer: { control: { readyState: 'open' } },
  };
  const env = {
    CSSStyleSheet: class {
      replaceSync(v) {
        sheets.push(v);
        if (v.includes('--voice-wave-1')) waveCss = v;
        if (v.includes('--voice-cancel-progress')) progressCss = v;
      }
    },
    document: documentMock,
    window: { innerWidth: 393, innerHeight: 852, visualViewport: null },
    remoteWorkspaceEl: workspace,
    remoteTopbarEl: makeEl(),
    screenSlot: makeEl({ visible: 'false' }),
    composerCard,
    voiceGuidePill,
    voiceGuideText,
    voiceGuide,
    voiceDeck,
    keyboardDeck,
    voiceAuxBtn,
    voiceAttachBtn,
    voiceMainBtn,
    voiceMainLabel,
    voiceMainSub,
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
    remoteState: { enabled: remoteEnabled, accessibility: true, appSwitcher: false },
    remoteErrorCode: null,
    controlState: { isController },
    lastCaptionVm: { phase: 'idle', canSkipPolish: false },
    meterBars: [],
    miniMeterBars: [],
    METER_BARS: 20,
    lastLitBars: -1,
    activeBarCount,
    getVoiceCopy,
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
    buildModifiersMessage,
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
    workspace, composerCard, voiceGuidePill, voiceGuideText, voiceGuide,
    voiceDeck, keyboardDeck, voiceAuxBtn, voiceAttachBtn, voiceMainBtn,
    voiceMainLabel, voiceMainSub, voiceKbdBtn, dictationBtn, kbdToggleBtn, kbdInput: input, kbdToolbar,
    microStripEl, pointer,
    getWaveCss: () => waveCss,
    getProgressCss: () => progressCss,
  };
}

test('voice mode is default; switch to keyboard focuses input, toggle or blur returns to voice in one step with draft badge', () => {
  const h = harness();
  assert.equal(h.env.getComposerMode(), 'voice');
  assert.equal(h.voiceDeck.hidden, false);
  assert.equal(h.voiceAttachBtn.hidden, false, 'Voice mode exposes #voice-attach-btn while #keyboard-deck is hidden');
  assert.equal(h.keyboardDeck.hidden, true);
  assert.equal(h.microStripEl.hidden, false);
  assert.equal(h.kbdToolbar.hidden, true);
  assert.equal(h.workspace.dataset.imeOpen, 'false');

  // Switch voice -> keyboard (auto focus)
  h.voiceKbdBtn.dispatchEvent(new Event('click'));
  assert.equal(h.env.getComposerMode(), 'keyboard');
  assert.equal(h.env.isKeyboardOpen(), true);
  assert.equal(h.voiceDeck.hidden, true, 'Keyboard mode hides #voice-deck so only #kbd-attach-btn is visible');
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
  assert.equal(h.voiceMainBtn.dataset.voiceMode, 'locked');
  assert.equal(h.voiceMainLabel.textContent, '轻点结束');
  assert.equal(h.voiceMainSub.textContent, '持续听写中');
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

test('voice main button distinguishes idle dual-line, hold-to-talk (hides aux ×, slide-up progress), tap-locked, and micro-bubble guide', context => {
  context.mock.timers.enable({ apis: ['setTimeout'] });
  const store = new Map();
  const storage = {
    getItem: k => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => store.set(k, String(v)),
  };
  const h = harness({ storage });

  // Idle state: restrained two-line prompt + one-time intro micro-bubble
  assert.equal(h.voiceMainBtn.dataset.voiceMode, 'idle');
  assert.equal(h.voiceMainLabel.textContent, '按住说话');
  assert.equal(h.voiceMainSub.textContent, '轻点持续听写');
  assert.equal(h.voiceMainSub.hidden, false);
  assert.equal(h.voiceGuide.maybeShowIntro({ eligible: true }), true);
  assert.equal(h.voiceGuidePill.dataset.visible, 'true');

  // Short tap (<260ms) dismisses micro-bubble and starts hands-free locked dictation
  h.pointer('pointerdown');
  assert.equal(h.voiceGuidePill.dataset.visible, 'false');
  context.mock.timers.tick(120);
  h.pointer('pointerup');
  h.voiceMainBtn.dispatchEvent(new Event('click')); // suppressed trailing click
  assert.deepEqual(h.sent, [{ type: 'dictation', action: 'start' }]);

  // Hands-free locked state: teal locked mode, stop prompt, left × cancel visible
  h.env.lastCaptionVm = { phase: 'listening', canSkipPolish: false };
  h.env.syncDictationAndCaptionSkip();
  assert.equal(h.voiceMainBtn.dataset.voiceMode, 'locked');
  assert.equal(h.voiceMainLabel.textContent, '轻点结束');
  assert.equal(h.voiceMainSub.textContent, '持续听写中');
  assert.equal(h.voiceAuxBtn.hidden, false);
  assert.equal(h.voiceAuxBtn.disabled, false);

  // Second short tap while locked stops
  h.pointer('pointerdown');
  h.pointer('pointerup');
  assert.deepEqual(h.sent.at(-1), { type: 'dictation', action: 'stop' });

  // Long press (>=260ms): hold mode shows 松手发送 / ↑ 上滑取消 and HIDES left × cancel button
  h.sent.length = 0;
  h.env.lastCaptionVm = { phase: 'idle', canSkipPolish: false };
  h.env.syncDictationAndCaptionSkip();
  h.pointer('pointerdown', { clientY: 700 });
  context.mock.timers.tick(260);
  assert.deepEqual(h.sent, [{ type: 'dictation', action: 'start' }]);
  assert.equal(h.voiceMainBtn.dataset.voiceMode, 'hold');
  assert.equal(h.voiceMainLabel.textContent, '松手发送');
  assert.equal(h.voiceMainSub.textContent, '↑ 上滑取消');
  assert.equal(h.voiceAuxBtn.hidden, true, 'hold mode must hide left × button to avoid thumb shift');
  h.env.lastCaptionVm = { phase: 'listening', canSkipPolish: false };
  h.env.syncDictationAndCaptionSkip();
  assert.equal(h.voiceMainBtn.dataset.voiceMode, 'hold');
  assert.equal(h.voiceAuxBtn.hidden, true, 'hold mode keeps left × hidden even after listening caption arrives');
  h.pointer('pointerup', { clientY: 690 });
  assert.deepEqual(h.sent, [
    { type: 'dictation', action: 'start' },
    { type: 'dictation', action: 'stop' },
  ]);

  // Long press + partial slide up updates --voice-cancel-progress; >=56px arms cancel and release cancels
  h.sent.length = 0;
  h.env.lastCaptionVm = { phase: 'idle', canSkipPolish: false };
  h.env.syncDictationAndCaptionSkip();
  h.pointer('pointerdown', { clientY: 700 });
  context.mock.timers.tick(260);
  h.env.lastCaptionVm = { phase: 'listening', canSkipPolish: false };
  h.env.syncDictationAndCaptionSkip();
  h.pointer('pointermove', { clientY: 672 }); // dy = 28 -> 0.5 progress
  assert.match(h.getProgressCss(), /--voice-cancel-progress:\s*0\.500;/);
  assert.equal(h.voiceMainBtn.dataset.cancelArmed, 'false');
  h.pointer('pointermove', { clientY: 640 }); // dy = 60 >= 56
  assert.equal(h.voiceMainBtn.dataset.cancelArmed, 'true');
  assert.equal(h.voiceMainBtn.dataset.voiceMode, 'cancel-armed');
  assert.equal(h.voiceMainLabel.textContent, '松手取消');
  assert.equal(h.voiceAuxBtn.hidden, true);
  h.pointer('pointerup', { clientY: 640 });
  assert.equal(h.voiceMainBtn.dataset.cancelArmed, 'false');
  assert.match(h.getProgressCss(), /--voice-cancel-progress:\s*0\.000;/);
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
  assert.equal(h.voiceAttachBtn.hidden, true, 'Attach button must hide during active dictation');
  assert.equal(h.voiceAttachBtn.disabled, true, 'Attach button must be disabled during active dictation');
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
    cmd: makeEl(),
    enter: makeEl(),
  };
  for (const p of Object.values(panels)) p.hidden = true;
  const navToggleBtn = makeEl({ microToggle: 'nav', active: 'false' });
  const backspaceBtn = makeEl({ remoteKey: 'backspace', longPressPanel: 'delete', active: 'false' });
  const escapeBtn = makeEl({ remoteKey: 'escape', longPressPanel: 'system', active: 'false' });
  const voiceCmdBtn = makeEl({ voiceMod: 'cmd', longPressPanel: 'cmd', state: 'off', active: 'false' });
  voiceCmdBtn.textContent = '⌘';
  const enterBtn = makeEl({ remoteKey: 'enter', longPressPanel: 'enter', active: 'false' });
  enterBtn.id = 'key-enter';
  const modifiers = createModifierController();
  const repeatCalls = [];
  const byId = {
    'micro-strip': microStripEl,
    'micro-main': microMainEl,
    'micro-media': panels.media,
    'micro-spaces': panels.spaces,
    'micro-nav': panels.nav,
    'micro-delete': panels.delete,
    'micro-system': panels.system,
    'micro-cmd': panels.cmd,
    'micro-enter': panels.enter,
    'nav-toggle': navToggleBtn,
    'key-backspace': backspaceBtn,
    'key-escape': escapeBtn,
    'key-cmd': voiceCmdBtn,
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
    microCmdEl: panels.cmd,
    microEnterEl: panels.enter,
    navToggleBtn,
    backspaceBtn,
    escapeBtn,
    voiceCmdBtn,
    enterBtn,
    window: { addEventListener() {} },
    keyboardOpen: false,
    document: { activeElement: null },
    kbdInput: null,
    modifierController: modifiers,
    renderModifiers() {
      const cmdState = modifiers.getStates().cmd ?? 'off';
      voiceCmdBtn.dataset.state = cmdState;
      voiceCmdBtn.textContent = cmdState === 'locked' ? '⌘·' : '⌘';
    },
    buildKeyMessage,
    buildModifiersMessage,
    buildMediaMessage: action => ({ type: 'media', action }),
    createKeyRepeater: opts => ({
      start(payload) {
        repeatCalls.push(['start', payload]);
        return opts.onFire(payload, { initial: true, count: 1 });
      },
      stop() {
        repeatCalls.push(['stop']);
      },
    }),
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

  // 1) Tap nav toggle -> opens/closes #micro-nav without sending keys; holding dpad arrow starts key repeater
  const navTarget = makeTarget(navToggleBtn, ['[data-micro-toggle]', '#micro-strip']);
  dispatchOn('click', navTarget);
  assert.equal(microStripEl.dataset.expanded, 'nav');
  assert.equal(panels.nav.hidden, false);
  assert.equal(microMainEl.hidden, false);
  assert.equal(navToggleBtn.getAttribute('aria-expanded'), 'true');
  const upArrowTarget = makeTarget(makeEl({ remoteKey: 'up', keyRepeat: 'true' }), ['[data-key-repeat="true"]', '[data-remote-key]', '#micro-strip']);
  repeatCalls.length = 0;
  dispatchOn('pointerdown', upArrowTarget);
  assert.deepEqual(sent, [{ type: 'key', key: 'up', modifiers: [] }]);
  assert.equal(repeatCalls.some(([op, payload]) => op === 'start' && payload.key === 'up'), true);
  dispatchOn('pointerup', upArrowTarget);
  dispatchOn('click', upArrowTarget); // suppressed trailing click after repeat press
  assert.deepEqual(sent, [{ type: 'key', key: 'up', modifiers: [] }]);
  assert.equal(repeatCalls.at(-1)[0], 'stop');
  sent.length = 0;
  dispatchOn('click', navTarget);
  assert.equal(microStripEl.dataset.expanded, 'none');
  assert.equal(panels.nav.hidden, true);
  assert.deepEqual(sent, []);

  // 2) Long-press >=320ms on Backspace / Esc / Enter opens sub-row and NEVER fires the key
  const cases = [
    [backspaceBtn, 'delete'],
    [escapeBtn, 'system'],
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
  assert.deepEqual(sent, [
    { type: 'key', key: 'enter', modifiers: ['shift'] },
    { type: 'modifiers', modifiers: [] },
  ]);
  assert.deepEqual(modifiers.getActiveModifiers(), []);

  // 4) Short tap on Backspace / Esc, short tap on ⌘ (no auto-panel), and long-press ⌘ (>=320ms) for shortcut bar
  for (const [btn, expected] of [
    [backspaceBtn, { type: 'key', key: 'backspace', modifiers: [] }],
    [escapeBtn, { type: 'key', key: 'escape', modifiers: [] }],
  ]) {
    sent.length = 0;
    const t = makeTarget(btn, ['[data-long-press-panel]', '[data-remote-key]', '#micro-strip']);
    dispatchOn('pointerdown', t);
    context.mock.timers.tick(80);
    dispatchOn('pointerup', t);
    dispatchOn('click', t);
    assert.deepEqual(sent, [expected]);
  }
  sent.length = 0;
  const cmdTarget = makeTarget(voiceCmdBtn, ['[data-long-press-panel]', '[data-voice-mod]', '#micro-strip']);
  // Short tap ⌘ -> pure Command modifier without opening #micro-cmd
  dispatchOn('pointerdown', cmdTarget);
  context.mock.timers.tick(80);
  dispatchOn('pointerup', cmdTarget);
  dispatchOn('click', cmdTarget);
  assert.equal(microStripEl.dataset.expanded, 'none');
  assert.equal(panels.cmd.hidden, true);
  assert.equal(voiceCmdBtn.dataset.state, 'once');
  assert.deepEqual(sent, [{ type: 'modifiers', modifiers: ['cmd'], mode: 'once', lease: true }]);
  // Double-tap ⌘ -> locks to ⌘· without opening #micro-cmd, then tap releases
  dispatchOn('pointerdown', cmdTarget);
  context.mock.timers.tick(80);
  dispatchOn('pointerup', cmdTarget);
  dispatchOn('click', cmdTarget);
  assert.equal(voiceCmdBtn.dataset.state, 'locked');
  assert.equal(voiceCmdBtn.textContent, '⌘·');
  assert.equal(microStripEl.dataset.expanded, 'none');
  dispatchOn('click', cmdTarget);
  assert.equal(voiceCmdBtn.dataset.state, 'off');

  // Long-press ⌘ >=320ms -> opens #micro-cmd WITHOUT misfiring tapModifier('cmd')
  sent.length = 0;
  dispatchOn('pointerdown', cmdTarget);
  context.mock.timers.tick(320);
  assert.equal(microStripEl.dataset.expanded, 'cmd');
  assert.equal(panels.cmd.hidden, false);
  assert.equal(voiceCmdBtn.getAttribute('aria-expanded'), 'true');
  assert.equal(voiceCmdBtn.dataset.state, 'off');
  dispatchOn('pointerup', cmdTarget);
  dispatchOn('click', cmdTarget); // suppressed trailing click
  assert.deepEqual(sent, [], 'long-press ⌘ must not misfire modifiers:[cmd]');
  // Tapping ⌘ while #micro-cmd is open collapses without arming cmd
  dispatchOn('click', cmdTarget);
  assert.equal(microStripEl.dataset.expanded, 'none');
  assert.equal(panels.cmd.hidden, true);
  assert.equal(voiceCmdBtn.dataset.state, 'off');
  assert.deepEqual(sent, []);
  // Long-press ⌘ again -> clicking ⌘R sends cmd+r and collapses #micro-cmd
  dispatchOn('pointerdown', cmdTarget);
  context.mock.timers.tick(320);
  dispatchOn('pointerup', cmdTarget);
  dispatchOn('click', cmdTarget);
  const cmdR = makeTarget(makeEl({ remoteKey: 'r', remoteMods: 'cmd', cmdSubkey: 'true' }), ['[data-remote-key]', '#micro-strip']);
  sent.length = 0;
  dispatchOn('click', cmdR);
  assert.deepEqual(sent, [{ type: 'key', key: 'r', modifiers: ['cmd'] }]);
  assert.equal(microStripEl.dataset.expanded, 'none');
  assert.equal(panels.cmd.hidden, true);
  assert.equal(voiceCmdBtn.dataset.state, 'off');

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
  env.setMicroPanel('cmd');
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
  assert.match(microMainMarkup, /id="voice-kbd-btn"[\s\S]*class="voice-draft-dot"[\s\S]*id="nav-toggle"[\s\S]*class="icon-dpad"[\s\S]*id="key-backspace"[\s\S]*id="key-escape"[\s\S]*id="key-cmd"[^>]*micro-has-sub[^>]*data-voice-mod="cmd"[^>]*data-long-press-panel="cmd"/);
  assert.doesNotMatch(microMainMarkup, /id="key-enter"/, 'Enter button must be moved out of #micro-main into #voice-deck');
  const subNavIdx = html.indexOf('id="micro-nav"');
  const subDeleteIdx = html.indexOf('id="micro-delete"');
  const subSystemIdx = html.indexOf('id="micro-system"');
  const subCmdIdx = html.indexOf('id="micro-cmd"');
  const subEnterIdx = html.indexOf('id="micro-enter"');
  const mainIdx = html.indexOf('id="micro-main"');
  for (const idx of [subNavIdx, subDeleteIdx, subSystemIdx, subCmdIdx, subEnterIdx]) {
    assert.ok(idx > 0 && idx < mainIdx, 'all 5 new sub-rows must sit above #micro-main');
  }
  const cmdMarkup = html.slice(subCmdIdx, subEnterIdx);
  for (const combo of ['⌘C', '⌘V', '⌘R', '⌘W', '⌘T', '⌘Z']) {
    assert.ok(cmdMarkup.includes(`>${combo}<`), `#micro-cmd must include ${combo}`);
  }
  assert.doesNotMatch(cmdMarkup, /data-micro-close/, '#micro-cmd must not include a redundant close button');
  const navMarkup = html.slice(subNavIdx, subDeleteIdx);
  assert.equal((navMarkup.match(/data-key-repeat="true"/g) ?? []).length, 4);
  assert.match(navMarkup, /class="dpad-row dpad-row-top"[\s\S]*data-remote-key="tab"[\s\S]*class="[^"]*dpad-key-up"[^>]*data-remote-key="up"[\s\S]*class="dpad-slot dpad-slot-spacer"/);
  assert.match(navMarkup, /class="dpad-row dpad-row-bottom"[\s\S]*data-remote-key="left"[\s\S]*data-remote-key="down"[\s\S]*data-remote-key="right"/);
  assert.doesNotMatch(navMarkup, /data-micro-close/, '#micro-nav must not include a redundant close button');
  assert.match(css, /\.dpad-row\s*\{[^}]*grid-template-columns:\s*repeat\(3,\s*minmax\(0,\s*1fr\)\);/);
  assert.match(css, /\.micro-row-cmd\s*\{[^}]*grid-template-columns:\s*repeat\(6,\s*minmax\(0,\s*1fr\)\);/);
  const voiceDeckMarkup = html.slice(html.indexOf('id="voice-deck"'), html.indexOf('id="keyboard-deck"'));
  assert.match(voiceDeckMarkup, /id="voice-aux-btn"[^>]*hidden disabled[\s\S]*id="voice-attach-btn"[^>]*class="voice-attach-btn"[\s\S]*id="voice-main-btn"[\s\S]*id="voice-main-label"[\s\S]*id="voice-main-sub"[\s\S]*id="key-enter"[^>]*class="voice-enter-btn micro-has-sub"[^>]*data-remote-key="enter"[^>]*data-long-press-panel="enter"/);
  assert.doesNotMatch(voiceDeckMarkup, /voice-aux-icon-enter|id="voice-kbd-btn"|voice-enter-label/);
  assert.match(html, /id="voice-guide-pill"[^>]*data-visible="false"/);
  assert.match(css, /\.micro-row-main\s*\{[^}]*grid-template-columns:\s*repeat\(5,\s*minmax\(0,\s*1fr\)\);/);
  assert.match(css, /\.micro-row-sub\s*\{[^}]*position:\s*absolute;/);
  assert.match(css, /\.device-switcher\s*\{[^}]*position:\s*absolute;/);
  assert.match(css, /\.voice-attach-btn\s*\{[^}]*flex:\s*0\s+0\s+50px;[^}]*width:\s*50px;[^}]*height:\s*76px;/);
  assert.match(css, /\.voice-enter-btn\s*\{[^}]*flex:\s*0\s+0\s+27%;[^}]*min-width:\s*74px;[^}]*max-width:\s*102px;[^}]*height:\s*76px;/);
  assert.match(css, /\.micro-has-sub::after\s*\{[^}]*width:\s*3px;[^}]*height:\s*3px;/);
  assert.match(css, /@media \(max-width:\s*350px\)[\s\S]*\.micro-row-sub \.micro-btn-labeled/);
  assert.equal((html.match(/class="voice-wave-bar"/g) ?? []).length, 5);
  assert.match(html, /class="voice-draft-dot"/);
  assert.match(html, /id="remote-workspace"[^>]*data-ime-open="false"/);

  // Unified OLED Touch Bar deck & voice aesthetic invariants
  assert.match(css, /--voice-btn-bg:\s*#3b82f6;/);
  assert.match(css, /--voice-btn-bg:\s*#2563eb;/);
  assert.match(css, /\.hardware-touchbar-deck\s*\{[^}]*background:\s*#0b0d10;[^}]*border-radius:\s*14px;/);
  assert.match(css, /\.app-chip\[data-active="true"\]\s*\{[^}]*background:\s*#242830;[^}]*color:\s*#f8fafc;/);
  assert.match(css, /\.apps-bar\s*\{[^}]*height:\s*28px;[^}]*background:\s*transparent;[^}]*border:\s*0;/);
  assert.match(css, /\.touchbar-btn\s*\{[^}]*background:\s*#2c2e33;[^}]*color:\s*#f5f6f8;[^}]*border-radius:\s*7px;[^}]*height:\s*32px;/);
  assert.match(css, /\.topbar-device-btn\s*\{[^}]*border:\s*1px solid transparent;[^}]*background:\s*transparent;/);
  assert.match(css, /\.composer-card\[data-mode="voice"\]\s*\{[^}]*height:\s*86px;[^}]*background:\s*transparent;[^}]*border-color:\s*transparent;[^}]*box-shadow:\s*none;/);
  assert.match(css, /\.voice-main-btn\[data-voice-mode="hold"\]/);
  assert.match(css, /\.voice-main-btn\[data-voice-mode="locked"\][^}]*animation:\s*voice-locked-halo/);

  for (const token of [
    '--voice-btn-bg',
    '--voice-btn-bg-active',
    '--voice-btn-border',
    '--voice-btn-fg',
    '--voice-enter-bg',
    '--voice-hold-bg',
    '--voice-locked-bg',
    '--voice-side-bg-hover',
    '--voice-draft-dot',
  ]) {
    const matches = css.match(new RegExp(`${token}:`, 'g')) ?? [];
    assert.equal(matches.length, 2, `${token} must be defined in dark and light themes`);
  }

  assert.match(css, /#micro-main \.micro-btn\s*\{[^}]*height:\s*36px;[^}]*min-height:\s*36px;/);
  assert.match(css, /\.remote-workspace\[data-ime-open="true"\]\s+\.apps-bar/);
  assert.doesNotMatch(css, /\.remote-workspace\[data-kbd-open="true"\]\s+\.apps-bar/);
  assert.match(css, /@media \(max-width:\s*350px\)[\s\S]*height:\s*82px;/);
  assert.match(css, /@media \(max-height:\s*480px\)[\s\S]*height:\s*74px;/);
  assert.match(css, /\.voice-main-btn\s*\{[^}]*touch-action:\s*none;[^}]*user-select:\s*none;[^}]*-webkit-touch-callout:\s*none;/);
  assert.match(app, /composerCard\?\.getBoundingClientRect\(\)\.height \|\| 86/);
});

test('app.js Cmd+Tab system mode works with empty remoteApps, shows frosted HUD without fake names, and falls back to activate-app', context => {
  context.mock.timers.enable({ apis: ['setTimeout', 'setInterval'] });
  const sent = [];
  const huds = [];
  const trackpadEl = makeEl({ appSwitching: 'false', appSwitchCancel: 'false' });
  const trackpadAppSwitcher = makeEl({ visible: 'false', mode: 'local', cancelArmed: 'false', dir: '0' });
  const appSwitchTitleEl = makeEl();
  const appSwitchCounterEl = makeEl();
  const appSwitchPrevEl = makeEl();
  const appSwitchCurrentEl = makeEl();
  const appSwitchNextEl = makeEl();
  const appSwitchHintEl = makeEl();
  const appsListEl = { children: [] };
  const trackpadDragBadge = makeEl();
  const trackpadScrollBadge = makeEl();

  const env = {
    remoteState: { enabled: true, accessibility: true, appSwitcher: true },
    remoteApps: [],
    controlState: { isController: true },
    session: { peer: { input: null } },
    naturalScrollEnabled: true,
    cardinalDpadEnabled: false,
    appSwitchActive: false,
    appSwitchMode: 'none',
    appSwitchCancelArmed: false,
    appSwitchSnapshot: [],
    appSwitchIndex: 0,
    appsListEl,
    trackpadEl,
    trackpadAppSwitcher,
    appSwitchTitleEl,
    appSwitchCounterEl,
    appSwitchPrevEl,
    appSwitchCurrentEl,
    appSwitchNextEl,
    appSwitchHintEl,
    trackpadDragBadge,
    trackpadScrollBadge,
    ARROW_HUD_LABELS: {},
    voiceGuide: { dismiss() {} },
    sendControl: msg => { sent.push(msg); return true; },
    buildMouseClickMessage,
    buildMouseButtonMessage,
    buildKeyMessage,
    buildActivateAppMessage,
    createRemoteAppSwitchController,
    createInputFrameCoalescer,
    createTrackpadController,
    flashTrackpadDirection() {},
    showTrackpadHud: msg => huds.push(msg),
    noteRemoteActivity() {},
    haptics: {
      tapLight() {},
      impactMedium() {},
      selectionTick() {},
      appSwitchStart() {},
      appSwitchStep() {},
      dragStart() {},
      edgeBump() {},
    },
    setTimeout,
    clearTimeout,
    setInterval,
    clearInterval,
  };

  const exportsObj = runInNewContext(
    section('function syncAppBarSwitchHighlight()', 'const modifierController =') +
    '; ({ trackpad, remoteAppSwitch });',
    env,
  );
  const { trackpad, remoteAppSwitch } = exportsObj;

  const bounds = { left: 0, top: 0, width: 340, height: 300 };

  // 1) System appSwitcher === true works with EMPTY remoteApps, sends begin -> keepalive -> step -> commit
  trackpad.pointerDown({ id: 1, x: 160, y: 150, time: 0, bounds });
  context.mock.timers.tick(360);
  assert.equal(trackpadAppSwitcher.dataset.visible, 'true');
  assert.equal(trackpadAppSwitcher.dataset.mode, 'system');
  assert.equal(appSwitchTitleEl.textContent, '⌘ Tab');
  assert.equal(appSwitchHintEl.textContent, '松手切换 · ↑ 上滑取消');
  assert.deepEqual(sent, [{ type: 'app-switch', id: 1, seq: 1, action: 'begin' }]);

  remoteAppSwitch.handleStateMessage({ type: 'app-switch-state', id: 1, state: 'started' });
  assert.equal(appSwitchCounterEl.textContent, '已打开');

  context.mock.timers.tick(250);
  assert.deepEqual(sent.at(-1), { type: 'app-switch', id: 1, seq: 2, action: 'keepalive' });

  // Swipe right 1 step (46px) -> shows directional indicator, NEVER fake app name
  trackpad.pointerMove({ id: 1, x: 160 + 46, y: 150, time: 620 });
  assert.equal(trackpadAppSwitcher.dataset.dir, '1');
  assert.equal(appSwitchCounterEl.textContent, '+1');
  assert.equal(appSwitchCurrentEl.textContent, '→ 下一应用');

  // Release immediately flushes pending step BEFORE commit
  trackpad.pointerUp({ id: 1, x: 160 + 46, y: 150, time: 630 });
  assert.deepEqual(sent.slice(-2), [
    { type: 'app-switch', id: 1, seq: 3, action: 'step', delta: 1 },
    { type: 'app-switch', id: 1, seq: 4, action: 'commit' },
  ]);
  assert.equal(trackpadAppSwitcher.dataset.visible, 'false');

  // 2) System mode slide-up >= 56px arms cancel and release sends cancel (no commit, stops keepalive)
  sent.length = 0;
  trackpad.pointerDown({ id: 2, x: 160, y: 150, time: 1000, bounds });
  context.mock.timers.tick(360);
  trackpad.pointerMove({ id: 2, x: 160, y: 150 - 60, time: 1400 });
  assert.equal(trackpadAppSwitcher.dataset.cancelArmed, 'true');
  assert.equal(trackpadEl.dataset.appSwitchCancel, 'true');
  assert.equal(appSwitchHintEl.textContent, '松手取消切换');
  trackpad.pointerUp({ id: 2, x: 160, y: 150 - 60, time: 1450 });
  assert.deepEqual(sent, [
    { type: 'app-switch', id: 2, seq: 1, action: 'begin' },
    { type: 'app-switch', id: 2, seq: 2, action: 'cancel' },
  ]);
  context.mock.timers.tick(600);
  assert.equal(sent.length, 2);

  // 2b) Server error with reason='permission_required' ends system HUD and reports permission hint
  sent.length = 0;
  trackpad.pointerDown({ id: 21, x: 160, y: 150, time: 2000, bounds });
  context.mock.timers.tick(360);
  assert.equal(trackpadAppSwitcher.dataset.visible, 'true');
  assert.equal(remoteAppSwitch.handleStateMessage({ type: 'app-switch-state', id: 3, state: 'error', reason: 'permission_required' }), true);
  assert.equal(trackpadAppSwitcher.dataset.visible, 'false');
  assert.equal(huds.at(-1), '请在电脑授予辅助功能权限');
  trackpad.pointerUp({ id: 21, x: 160, y: 150, time: 2400 });

  // 2c) System mode WITH populated remoteApps displays 3-slot MRU app titles starting at 2nd MRU app
  sent.length = 0;
  env.remoteState = { enabled: true, accessibility: true, appSwitcher: true };
  env.remoteApps = [
    { pid: 10, bundleId: 'com.apple.finder', name: 'Finder', active: true },
    { pid: 20, bundleId: 'com.apple.Safari', name: 'Safari', active: false },
    { pid: 30, bundleId: 'com.apple.Terminal', name: 'Terminal', active: false },
  ];
  trackpad.pointerDown({ id: 22, x: 160, y: 150, time: 2500, bounds });
  context.mock.timers.tick(360);
  assert.equal(trackpadAppSwitcher.dataset.visible, 'true');
  assert.equal(trackpadAppSwitcher.dataset.mode, 'system');
  assert.equal(appSwitchTitleEl.textContent, '⌘ Tab');
  assert.equal(appSwitchCounterEl.textContent, '2 / 3');
  assert.equal(appSwitchPrevEl.textContent, '‹ Finder');
  assert.equal(appSwitchCurrentEl.textContent, 'Safari');
  assert.equal(appSwitchNextEl.textContent, 'Terminal ›');

  // Swipe right (+1 -> Terminal), right (+1 -> wrap to Finder), left (-1 -> Terminal)
  trackpad.pointerMove({ id: 22, x: 160 + 46, y: 150, time: 2880 });
  assert.equal(appSwitchCounterEl.textContent, '3 / 3');
  assert.equal(appSwitchPrevEl.textContent, '‹ Safari');
  assert.equal(appSwitchCurrentEl.textContent, 'Terminal');
  assert.equal(appSwitchNextEl.textContent, 'Finder ›');

  trackpad.pointerMove({ id: 22, x: 160 + 92, y: 150, time: 2900 });
  assert.equal(appSwitchCounterEl.textContent, '1 / 3');
  assert.equal(appSwitchPrevEl.textContent, '‹ Terminal');
  assert.equal(appSwitchCurrentEl.textContent, 'Finder');
  assert.equal(appSwitchNextEl.textContent, 'Safari ›');

  trackpad.pointerMove({ id: 22, x: 160 + 46, y: 150, time: 2920 });
  assert.equal(appSwitchCounterEl.textContent, '3 / 3');
  assert.equal(appSwitchCurrentEl.textContent, 'Terminal');

  // Upward cancel shows cancel text while preserving neighbor titles
  trackpad.pointerMove({ id: 22, x: 160 + 46, y: 150 - 60, time: 2940 });
  assert.equal(appSwitchCurrentEl.textContent, '松手取消');
  assert.equal(appSwitchHintEl.textContent, '松手取消切换');
  trackpad.pointerUp({ id: 22, x: 160 + 46, y: 150 - 60, time: 2960 });
  assert.equal(trackpadAppSwitcher.dataset.visible, 'false');

  // 3) Fallback when appSwitcher === false uses local remoteApps + activate-app
  sent.length = 0;
  env.remoteState = { enabled: true, accessibility: true, appSwitcher: false };
  env.remoteApps = [
    { pid: 10, bundleId: 'com.apple.Safari', name: 'Safari', active: true },
    { pid: 20, bundleId: 'com.apple.Terminal', name: 'Terminal', active: false },
  ];
  trackpad.pointerDown({ id: 3, x: 160, y: 150, time: 3000, bounds });
  context.mock.timers.tick(360);
  assert.equal(trackpadAppSwitcher.dataset.mode, 'local');
  assert.equal(appSwitchCurrentEl.textContent, 'Safari');
  trackpad.pointerMove({ id: 3, x: 160 + 46, y: 150, time: 3400 });
  assert.equal(appSwitchCurrentEl.textContent, 'Terminal');
  trackpad.pointerUp({ id: 3, x: 160 + 46, y: 150, time: 3450 });
  assert.deepEqual(sent, [{ type: 'activate-app', pid: 20, bundleId: 'com.apple.Terminal' }]);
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

test('unified OLED Touch Bar deck renders fallback & live app keys, expands/collapses Control Strip, and routes actions', () => {
  const sent = [];
  const localCalls = [];
  const hapticsTicks = [];

  const makeNode = (tag = 'div', dataset = {}) => {
    const node = Object.assign(new EventTarget(), {
      tagName: tag.toUpperCase(),
      className: '',
      type: '',
      value: '',
      dataset: { ...dataset },
      hidden: false,
      disabled: false,
      textContent: '',
      children: [],
      attributes: new Map(),
      ownerDocument: null,
      setAttribute(k, v) { this.attributes.set(k, String(v)); },
      getAttribute(k) { return this.attributes.get(k) ?? null; },
      appendChild(child) {
        if (child?.tagName === 'FRAG') {
          this.children.push(...child.children);
          child.children = [];
        } else {
          this.children.push(child);
        }
        return child;
      },
      append(...items) {
        for (const item of items) this.appendChild(item);
      },
      replaceChildren(...items) {
        this.children = [];
        for (const item of items) this.appendChild(item);
      },
    });
    return node;
  };

  const doc = {
    activeElement: null,
    createElement(tag) {
      const n = makeNode(tag);
      n.ownerDocument = doc;
      return n;
    },
    createDocumentFragment() {
      const n = makeNode('frag');
      n.ownerDocument = doc;
      return n;
    },
  };
  const hardwareTouchBarDeckEl = doc.createElement('section');
  const appsBarEl = doc.createElement('div');
  appsBarEl.hidden = false;
  const touchBarDockEl = doc.createElement('section');
  const touchBarStripEl = doc.createElement('div');
  const clipboardPanelEl = doc.createElement('div');
  clipboardPanelEl.hidden = true;

  const env = {
    document: doc,
    window: { innerWidth: 393, innerHeight: 852 },
    navigator: { userAgent: 'iPhone', clipboard: {} },
    phase: 'connected',
    oledActive: false,
    session: { id: 's1', muted: false },
    controlState: { isController: true },
    remoteApps: [{ pid: 1, bundleId: 'com.microsoft.VSCode', name: 'VS Code', active: true }],
    requireControl: () => env.controlState.isController,
    sendControl: msg => { sent.push(msg); return true; },
    showDropToast() {},
    haptics: { selectionTick() { hapticsTicks.push('tick'); }, impactMedium() {} },
    noteRemoteActivity() {},
    safeLocalStorage: () => null,
    setTimeout,
    clearTimeout,
    kbdInput: { value: '', focus() {}, setSelectionRange() {} },
    keyboardOpen: false,
    composerMode: 'voice',
    composing: false,
    deviceSwitcherOpen: false,
    setDeviceSwitcherOpen() {},
    clipboardPanelOpen: false,
    clipboardBannerTimer: null,
    prevMirrorMode: 'fallback',
    savedFallbackDraft: null,
    pendingMirrorSelection: null,
    applyingMirrorRemote: false,
    touchBarController: null,
    inputMirrorController: null,
    clipboardSyncController: null,
    buildTouchBarCommand,
    createTouchBarController,
    renderTouchBarStrip,
    buildInputMirrorRequest,
    createInputMirrorController,
    CLIPBOARD_SYNC_MODES,
    buildClipboardPushMessage,
    buildClipboardSetModeMessage,
    createClipboardSyncController,
    hardwareTouchBarDeckEl,
    appsBarEl,
    touchBarDockEl,
    touchBarStripEl,
    syncHardwareTouchBarDeckVisibility() {
      hardwareTouchBarDeckEl.hidden = appsBarEl.hidden && touchBarDockEl.hidden;
    },
    inputMirrorBarEl: makeNode('div'),
    inputMirrorBadgeEl: makeNode('span'),
    inputMirrorHintEl: makeNode('span'),
    topbarClipboardBtn: makeNode('button'),
    clipboardPanelEl,
    clipboardPanelCloseBtn: makeNode('button'),
    clipboardModeButtons: [],
    clipboardPushBtn: makeNode('button'),
    clipboardManualWrapEl: makeNode('div'),
    clipboardManualInputEl: makeNode('input'),
    clipboardManualSendBtn: makeNode('button'),
    clipboardHandoffHintEl: makeNode('p'),
    clipboardHistoryListEl: makeNode('div'),
    clipboardHistoryEmptyEl: makeNode('p'),
    clipboardBannerEl: makeNode('div'),
    clipboardBannerTextEl: makeNode('span'),
    clipboardBannerCopyBtn: makeNode('button'),
    clipboardBannerHistoryBtn: makeNode('button'),
    clipboardBannerCloseBtn: makeNode('button'),
    lastCaptionVm: { phase: 'idle' },
    setComposerMode: mode => localCalls.push(['mode', mode]),
    triggerVoiceAction: action => { localCalls.push(['voice', action]); return true; },
    toggleRemoteScreenWatch: () => { localCalls.push(['screen']); return true; },
    openFileDropPicker: () => { localCalls.push(['file_drop']); return true; },
  };

  runInNewContext(
    app.slice(app.indexOf('// === Dynamic Touch Bar, Apple TV Input Mirror & Cross-Device Clipboard Sync ===')),
    env,
  );

  // 1) Offline/legacy fallback shows clean Mac shortcuts + right Control Strip (zero AI/dual clutter)
  assert.equal(touchBarDockEl.hidden, false);
  assert.equal(touchBarStripEl.children.length, 3); // app region + 1px divider + collapsed control strip
  assert.equal(touchBarStripEl.children[0].children.length, 6);
  assert.equal(touchBarStripEl.children[2].children.length, 3); // ‹ expand + ⏯ + 🔇

  // Expand Control Strip via ‹ toggle -> replaces lower bar with × + 7 expanded items
  touchBarStripEl.children[2].children[0].dispatchEvent(new Event('click'));
  assert.equal(touchBarDockEl.dataset.controlStripExpanded, 'true');
  assert.equal(touchBarStripEl.children.length, 1);
  assert.equal(touchBarStripEl.children[0].children.length, 8);
  touchBarStripEl.children[0].children[1].dispatchEvent(new Event('click')); // 调度 (⌃↑)
  assert.deepEqual(sent.at(-1), { type: 'key', key: 'up', modifiers: ['ctrl'] });

  // Collapse Control Strip via × toggle -> restores app keycaps + collapsed Control Strip
  touchBarStripEl.children[0].children[0].dispatchEvent(new Event('click'));
  assert.equal(touchBarDockEl.dataset.controlStripExpanded, 'false');
  assert.equal(touchBarStripEl.children.length, 3);

  // 2) Receiving live touchbar-state from VS Code updates app shortcuts and executes remote + local actions
  sent.length = 0;
  env.touchBarController.applyState({
    type: 'touchbar-state',
    enabled: true,
    appName: 'VS Code',
    bundleId: 'com.microsoft.VSCode',
    appItems: [
      { id: 'cmd-p', label: '快速打开', kind: 'key', key: 'p', modifiers: ['cmd'], hint: '⌘P' },
      { id: 'act-voice', label: '语音', kind: 'action', action: 'voice' },
      { id: 'act-screen', label: '看屏', kind: 'action', action: 'screen' },
      { id: 'act-drop', label: '传图', kind: 'action', action: 'file_drop' },
      { id: 'act-clip', label: '剪贴板', kind: 'action', action: 'clipboard_sync' },
    ],
    mypelessItems: [
      { id: 'ai-polish', label: '润色', kind: 'ai', action: 'polish', tone: 'ai' },
    ],
  });
  const appButtons = touchBarStripEl.children[0].children;
  assert.equal(appButtons.length, 5);

  // Remote key action
  appButtons[0].dispatchEvent(new Event('click'));
  assert.deepEqual(sent, [{ type: 'key', key: 'p', modifiers: ['cmd'] }]);

  // Local frontend actions: voice, screen, file_drop, clipboard_sync
  sent.length = 0;
  appButtons[1].dispatchEvent(new Event('click'));
  appButtons[2].dispatchEvent(new Event('click'));
  appButtons[3].dispatchEvent(new Event('click'));
  appButtons[4].dispatchEvent(new Event('click'));
  assert.deepEqual(sent, [], 'local Touch Bar actions must execute locally without wire error');
  assert.deepEqual(localCalls, [['voice', 'start'], ['screen'], ['file_drop']]);
  assert.equal(clipboardPanelEl.hidden, false, 'clipboard_sync Touch Bar action opens clipboard panel');
  assert.ok(hapticsTicks.length >= 6);

  // 3) touchbar-state enabled:false hides lower Touch Bar tier cleanly while keeping App Switcher intact
  env.touchBarController.applyState({ type: 'touchbar-state', enabled: false, appItems: [] });
  assert.equal(touchBarDockEl.hidden, true);
  assert.equal(appsBarEl.hidden, false);
  assert.equal(hardwareTouchBarDeckEl.hidden, false, 'hardware deck stays visible when App Switcher has apps');

  // When both App Switcher and Touch Bar are hidden, unified hardware deck hides cleanly
  appsBarEl.hidden = true;
  env.syncHardwareTouchBarDeckVisibility();
  assert.equal(hardwareTouchBarDeckEl.hidden, true);
});

test('mounted Touch Bar, Input Mirror, and Clipboard Sync markup/CSS/JS preserve strict CSP and OLED blackout safety', () => {
  assert.match(html, /id="hardware-touchbar-deck"[^>]*class="hardware-touchbar-deck"[^>]*data-keep-kbd="true"/);
  assert.match(html, /id="touchbar-dock"[^>]*data-keep-kbd="true"/);
  assert.match(html, /id="touchbar-strip"/);
  assert.doesNotMatch(html, /id="touchbar-tab-app"|id="touchbar-tab-ai"|id="touchbar-layout-btn"|id="touchbar-collapse-btn"|id="touchbar-app-pill"/);
  assert.match(html, /id="voice-attach-btn"/);
  assert.match(html, /id="kbd-attach-btn"/);
  assert.match(html, /id="input-mirror-bar"[^>]*hidden/);
  assert.match(html, /id="clipboard-banner"[^>]*hidden/);
  assert.match(html, /id="clipboard-panel"[^>]*hidden/);
  assert.match(html, /id="topbar-clipboard"/);
  assert.doesNotMatch(html, /\sstyle=|<style\b|<script(?![^>]*\bsrc=)/i);
  assert.match(app, /from '\.\/touchbar\.js'/);
  assert.match(app, /from '\.\/input-mirror\.js'/);
  assert.match(app, /from '\.\/clipboard-sync\.js'/);
  assert.doesNotMatch(app, /\.style\.|\binnerHTML\b|\bouterHTML\b|\binsertAdjacentHTML\b/);
  assert.match(css, /\.remote-workspace\[data-ime-open="true"\]\s+\.hardware-touchbar-deck/);
  assert.match(css, /html\.oled-blackout\s+\.hardware-touchbar-deck/);
  assert.match(css, /html\.oled-blackout\s+\.clipboard-banner/);
});
