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
  const voiceAuxBtn = makeEl({ modeAction: 'enter' });
  const voiceMainBtn = makeEl({ tone: 'idle', blocked: 'false', muted: String(muted), cancelArmed: 'false', action: 'start' });
  const voiceMainLabel = makeEl();
  voiceMainLabel.textContent = '轻点说话';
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

test('voice aux button sends Enter when idle and cancels dictation when active; muted/polish/blocked states render cleanly', () => {
  const h = harness({ muted: true });
  assert.equal(h.voiceMainBtn.dataset.muted, 'true');
  assert.equal(h.voiceMainLabel.textContent, '已静音');

  // Idle aux button sends enter with armed modifier consumed
  h.modifiers.tap('cmd');
  h.voiceAuxBtn.dispatchEvent(new Event('click'));
  assert.deepEqual(h.sent.pop(), { type: 'key', key: 'enter', modifiers: ['cmd'] });
  assert.deepEqual(h.modifiers.getActiveModifiers(), []);

  // Tapping muted voice main button unmutes and starts dictation
  h.voiceMainBtn.dispatchEvent(new Event('click'));
  assert.equal(h.session.muted, false);
  assert.deepEqual(h.sent.pop(), { type: 'dictation', action: 'start' });

  // Polishing skippable state + cancel aux button
  h.env.lastCaptionVm = { phase: 'polishing', canSkipPolish: true };
  h.env.syncDictationAndCaptionSkip();
  assert.equal(h.voiceMainBtn.dataset.tone, 'ai');
  assert.equal(h.voiceMainLabel.textContent, '跳过润色');
  assert.equal(h.voiceAuxBtn.dataset.modeAction, 'cancel');
  h.voiceAuxBtn.dispatchEvent(new Event('click'));
  assert.deepEqual(h.sent.pop(), { type: 'dictation', action: 'cancel' });

  // Blocked states
  const blocked = harness({ isController: false });
  assert.equal(blocked.voiceMainBtn.dataset.blocked, 'true');
  assert.equal(blocked.voiceMainLabel.textContent, '未获控制');
  const disabled = harness({ remoteEnabled: false });
  assert.equal(disabled.voiceMainBtn.dataset.blocked, 'true');
  assert.equal(disabled.voiceMainLabel.textContent, '麦未就绪');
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

test('markup and stylesheet enforce tokens, 36px toolbars, equal-height breakpoints, and [data-ime-open] folding', () => {
  assert.match(html, /id="composer-card"[^>]*data-mode="voice"/);
  const microMainMarkup = html.slice(html.indexOf('id="micro-main"'), html.indexOf('</div>', html.indexOf('id="micro-main"')));
  assert.match(microMainMarkup, /id="voice-kbd-btn"[\s\S]*class="voice-draft-dot"[\s\S]*id="key-backspace"/);
  const voiceDeckMarkup = html.slice(html.indexOf('id="voice-deck"'), html.indexOf('id="keyboard-deck"'));
  assert.match(voiceDeckMarkup, /id="voice-aux-btn"[\s\S]*id="voice-main-btn"/);
  assert.doesNotMatch(voiceDeckMarkup, /id="voice-kbd-btn"/);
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
