import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { runInNewContext } from 'node:vm';
import {
  MODIFIER_IDLE_LOCKED_MS,
  MODIFIER_IDLE_ONCE_MS,
  MODIFIER_KEEPALIVE_MS,
  buildKeyMessage,
  buildModifiersKeepaliveMessage,
  buildModifiersMessage,
  buildMouseButtonMessage,
  buildMouseClickMessage,
  buildTextMessages,
  createModifierController,
  parseModifiersStateMessage,
} from '../public/remote.js';
import { createCaptionInbox } from '../public/caption.js';
import { createKeyRepeater, handleControlMessage, initialControlState } from '../public/ui-state.js';
import { allowCandidate, lanSDP } from '../public/lan.js';

const read = name => readFileSync(new URL(`../public/${name}`, import.meta.url), 'utf8');
const app = read('app.js');

function section(start, end) {
  const from = app.indexOf(start);
  const to = app.indexOf(end, from);
  assert.ok(from >= 0 && to > from, start);
  return app.slice(from, to);
}

function composer(canSend = true, { clipboardText = '', clipboardReject = false } = {}) {
  const messages = [];
  const toasts = [];
  const input = Object.assign(new EventTarget(), {
    value: '',
    selectionStart: 0,
    selectionEnd: 0,
    placeholder: '',
    focused: false,
    focus() { this.focused = true; },
    blur() { this.focused = false; },
    setRangeText(text, start, end) {
      this.value = this.value.slice(0, start) + text + this.value.slice(end);
      this.selectionStart = this.selectionEnd = start + text.length;
    },
  });
  const makeBtn = (dataset = {}) => Object.assign(new EventTarget(), {
    dataset: { ...dataset },
    attributes: new Map(),
    setAttribute(k, v) { this.attributes.set(k, v); },
    getAttribute(k) { return this.attributes.get(k) ?? null; },
  });
  const button = makeBtn({ empty: 'true' });
  button.disabled = false;
  const toggleBtn = makeBtn();
  const pasteBtn = makeBtn();
  const wrap = { dataset: {} };
  const workspace = Object.assign(new EventTarget(), { dataset: {} });
  const card = Object.assign(new EventTarget(), {
    dataset: { mode: 'voice', kbdOpen: 'false', dictating: 'false', hasDraft: 'false' },
    getBoundingClientRect: () => ({ height: 102 }),
  });
  const voiceDeck = { hidden: false };
  const keyboardDeck = { hidden: true };
  const voiceKbdBtn = makeBtn();
  const toolbar = { hidden: true };
  const microStrip = {
    hidden: false,
    dataset: { expanded: 'none' },
    getBoundingClientRect: () => ({ height: 36 }),
  };
  const settingsDrawer = { hidden: true };
  const settingsOpenBtn = makeBtn();
  const preSettingsOpenBtn = makeBtn();
  const settingsCloseBtn = { focus() {} };
  const trackpad = {
    dpadEnabled: true,
    padSize: null,
    setPadSize(size) { this.padSize = size; },
    setCardinalDpadEnabled(v) { this.dpadEnabled = Boolean(v); },
  };
  const trackpadEl = {
    dataset: {},
    getBoundingClientRect: () => ({ width: 360, height: 120 }),
  };
  const modifiers = createModifierController();
  const documentMock = {
    activeElement: null,
    adoptedStyleSheets: [],
  };
  input.focus = () => {
    input.focused = true;
    documentMock.activeElement = input;
  };
  input.blur = () => {
    input.focused = false;
    if (documentMock.activeElement === input) documentMock.activeElement = null;
  };

  const env = {
    kbdInput: input,
    kbdSendBtn: button,
    kbdToggleBtn: toggleBtn,
    kbdPasteBtn: pasteBtn,
    kbdInputWrap: wrap,
    kbdModButtons: [],
    remoteWorkspaceEl: workspace,
    remoteTopbarEl: { getBoundingClientRect: () => ({ height: 44 }) },
    screenSlot: { dataset: { visible: 'false' } },
    composerCard: card,
    voiceDeck,
    keyboardDeck,
    voiceKbdBtn,
    kbdToolbar: toolbar,
    microStripEl: microStrip,
    setMicroPanel() {},
    settingsDrawer,
    settingsOpenBtn,
    preSettingsOpenBtn,
    settingsCloseBtn,
    trackpad,
    trackpadEl,
    DEFAULT_EDGE_WIDTH_PX: 28,
    cardinalDpadEnabled: true,
    phase: 'connected',
    oledActive: false,
    session: { id: 's1' },
    controlState: { isController: true },
    requireControl: () => true,
    syncScreenStageAspect() {},
    screenController: { setViewportWidth() {} },
    document: documentMock,
    window: { innerWidth: 393, innerHeight: 852, addEventListener() {}, visualViewport: null },
    navigator: {
      clipboard: {
        async readText() {
          if (clipboardReject) throw new Error('NotAllowedError');
          return clipboardText;
        },
      },
    },
    showDropToast(text, tone) { toasts.push({ text, tone }); },
    modifierController: modifiers,
    createModifierController: () => modifiers,
    createKeyRepeater,
    buildKeyMessage,
    buildModifiersKeepaliveMessage,
    buildModifiersMessage,
    buildMouseButtonMessage,
    buildMouseClickMessage,
    buildTextMessages,
    parseModifiersStateMessage,
    MODIFIER_KEEPALIVE_MS,
    MODIFIER_IDLE_ONCE_MS,
    MODIFIER_IDLE_LOCKED_MS,
    sendControl: message => canSend && messages.push(message),
    haptics: { selectionTick() {}, impactMedium() {} },
    noteRemoteActivity() {},
    setTimeout,
    clearTimeout,
    setInterval,
    clearInterval,
    viewportSheet: null,
  };

  runInNewContext(
    section('const modifierController =', 'function renderRemoteBanner') +
    section('function syncViewportMetrics(', 'trackpadEl.addEventListener') +
    section('const MICRO_LONG_PRESS_MS =', "remoteWorkspaceEl.addEventListener('click'") +
    section('function stop({ reset', 'function errorMessageFor') +
    section('kbdToggleBtn.addEventListener', 'for (const btn of themeToggleButtons)'),
    env,
  );
  const emit = (type, props) => input.dispatchEvent(Object.assign(new Event(type, { cancelable: true }), props));
  return {
    env, input, button, toggleBtn, pasteBtn, wrap, workspace, card, voiceDeck, keyboardDeck, voiceKbdBtn, toolbar,
    microStrip, trackpad, trackpadEl, documentMock, messages, toasts, modifiers, emit,
  };
}

test('IME and plain Enter edit locally; click sends all lines once and resets sizing; empty click sends Enter', () => {
  const { input, button, wrap, messages, emit } = composer();
  // Empty state: not disabled, sends remote Enter
  assert.equal(button.disabled, false);
  assert.equal(button.dataset.empty, 'true');
  button.dispatchEvent(new Event('click'));
  assert.deepEqual(messages, [{ type: 'key', key: 'enter', modifiers: [] }]);
  messages.length = 0;

  input.value = '一\n二\n三\n四\n五\n六';
  emit('compositionstart');
  emit('input');
  assert.equal(button.disabled, true);
  button.dispatchEvent(new Event('click'));
  assert.ok(emit('keydown', { key: 'Enter', metaKey: true }));
  emit('compositionend');
  assert.ok(emit('keydown', { key: 'Enter', ctrlKey: true, isComposing: true }));
  assert.ok(emit('keydown', { key: 'Enter', ctrlKey: true, keyCode: 229 }));
  assert.ok(emit('keydown', { key: 'Enter' }));
  assert.equal(wrap.dataset.replicatedValue, input.value);
  assert.equal(button.disabled, false);
  assert.equal(button.dataset.empty, 'false');
  assert.deepEqual(messages, []);
  button.dispatchEvent(new Event('click'));
  button.dispatchEvent(new Event('click'));
  assert.deepEqual(messages, [
    { type: 'text', text: '一\n二\n三\n四\n五\n六' },
    { type: 'key', key: 'enter', modifiers: [] },
  ]);
  assert.equal(input.value, '');
  assert.equal(wrap.dataset.replicatedValue, '');
  assert.equal(button.dataset.empty, 'true');
  assert.equal(button.disabled, false);
});

test('armed shortcuts preserve the draft and ignore composition and paste', () => {
  const { input, modifiers, messages, emit, env } = composer();
  input.value = '草稿';
  const keys = ['cmd', 'opt', 'ctrl', 'shift'];
  for (const key of keys) modifiers.tap(key);
  env.renderModifiers();
  assert.match(input.placeholder, /已按住 ⌘⌥⌃⇧/);
  const insert = { inputType: 'insertText', data: 'K' };
  assert.ok(emit('beforeinput', { ...insert, isComposing: true }));
  assert.ok(emit('beforeinput', { ...insert, inputType: 'insertFromPaste' }));
  assert.equal(emit('beforeinput', insert), false);
  assert.deepEqual(messages, [
    { type: 'key', key: 'k', modifiers: keys },
    { type: 'modifiers', modifiers: [] },
  ]);
  assert.equal(input.placeholder, '输入文字或指令');
  assert.ok(emit('beforeinput', insert));
  assert.equal(emit('keydown', { key: 'Enter', metaKey: true }), false);
  assert.deepEqual(messages[2], { type: 'text', text: '草稿' });
});

test('input-only keyboard removes just the shortcut; rejected send keeps the draft', () => {
  const { input, modifiers, messages, emit } = composer();
  input.value = '前x后';
  input.selectionEnd = 2;
  input.setRangeText = (text, start, end) => {
    input.value = input.value.slice(0, start) + text + input.value.slice(end);
  };
  modifiers.tap('cmd');
  emit('input', { inputType: 'insertText', data: 'x' });
  assert.equal(input.value, '前后');
  assert.deepEqual(messages, [
    { type: 'key', key: 'x', modifiers: ['cmd'] },
    { type: 'modifiers', modifiers: [] },
  ]);
  const offline = composer(false);
  offline.input.value = '未发送';
  offline.emit('input');
  offline.button.dispatchEvent(new Event('click'));
  assert.equal(offline.input.value, '未发送');
});

test('composer, screen-off and icon toolbar retain labels and safe layout', () => {
  const html = read('mic.html');
  const css = read('style.css');
  assert.match(html, /<textarea id="kbd-input"[^>]*rows="1"[^>]*enterkeyhint="enter"/);
  assert.match(html, /id="composer-card"[\s\S]*?id="kbd-toggle"[\s\S]*?id="kbd-paste-btn"[\s\S]*?id="kbd-attach-btn"[\s\S]*?id="dictation-cancel-btn"[\s\S]*?id="dictation-btn"[\s\S]*?id="kbd-send-btn"/);
  assert.match(html, /id="kbd-toolbar"[\s\S]*?data-remote-key="tab"[\s\S]*?data-remote-key="escape"[\s\S]*?data-remote-key="backspace"[\s\S]*?data-remote-key="left"[\s\S]*?data-remote-key="right"/);
  assert.doesNotMatch(html + app, /(?<![\w-])kbd-close(?![\w-])|topbar-mute-label|kbd-composer-actions|core-actions/);
  assert.match(html, /id="oled-now"[^>]*>\s*<svg class="icon-oled-off"/);
  const toolbar = html.slice(html.indexOf('id="micro-main"'), html.indexOf('</div>', html.indexOf('id="micro-main"')));
  const mainIds = [...toolbar.matchAll(/<button[^>]*id="([^"]+)"[^>]*aria-label="[^"]+"[^>]*title="[^"]+"/g)].map(m => m[1]);
  assert.deepEqual(mainIds, ['voice-kbd-btn', 'nav-toggle', 'key-backspace', 'key-escape', 'key-cmd']);
  assert.match(css, /content: attr\(data-replicated-value\)/);
  assert.match(css, /--composer-max-h:\s*92px/);
  assert.match(css, /\.composer-card\s*\{[^}]*border-radius:\s*var\(--radius-stage\)/);
  assert.match(css, /\.composer-card\s*\{[^}]*padding:\s*10px 10px 8px 14px/);
  assert.match(css, /\.kbd-input\s*\{[^}]*overflow-y:\s*auto/);
});

test('keepKeyboardFocus preserves focus on [data-keep-kbd="true"] and allows attach/input', () => {
  const { env, input, toggleBtn, workspace, toolbar, microStrip, card, voiceDeck, keyboardDeck, voiceKbdBtn } = composer();
  toggleBtn.dispatchEvent(new Event('click'));
  assert.equal(env.isKeyboardOpen(), true);
  assert.equal(env.getComposerMode(), 'keyboard');
  assert.equal(input.focused, true);
  assert.equal(voiceDeck.hidden, true);
  assert.equal(keyboardDeck.hidden, false);
  assert.equal(toolbar.hidden, false);
  assert.equal(microStrip.hidden, true);
  assert.equal(workspace.dataset.imeOpen, 'true');
  assert.equal(card.dataset.kbdOpen, 'true');

  const dispatchDown = (type, keepKbdAttr) => {
    const ev = new Event(type, { cancelable: true });
    Object.defineProperty(ev, 'target', {
      value: {
        closest: selector => (selector === '[data-keep-kbd]' && keepKbdAttr !== null
          ? { dataset: { keepKbd: keepKbdAttr } }
          : null),
      },
    });
    workspace.dispatchEvent(ev);
    return ev.defaultPrevented;
  };

  assert.equal(dispatchDown('pointerdown', 'true'), true);
  assert.equal(dispatchDown('mousedown', 'true'), true);
  assert.equal(dispatchDown('pointerdown', 'false'), false);
  assert.equal(dispatchDown('mousedown', 'false'), false);
  assert.equal(dispatchDown('pointerdown', null), false);

  const html = read('mic.html');
  const keepAttr = id => html.match(new RegExp('id="' + id + '"[^>]*data-keep-kbd="(true|false)"'))?.[1];
  for (const id of ['topbar-screen', 'topbar-mute', 'caption-skip-polish', 'screen-card']) {
    assert.equal(dispatchDown('mousedown', keepAttr(id)), true, id);
  }
  for (const id of ['screen-fullscreen-btn', 'screen-pip-btn']) {
    assert.equal(keepAttr(id), 'false', id);
  }

  // A browser transfers focus on mousedown unless the capture handler prevents it.
  input.value = '草稿保留';
  if (!dispatchDown('mousedown', keepAttr('kbd-toggle'))) {
    input.blur();
    input.dispatchEvent(new Event('blur'));
  }
  assert.equal(input.focused, true);
  toggleBtn.dispatchEvent(new Event('click'));
  assert.equal(env.isKeyboardOpen(), false);
  assert.equal(env.getComposerMode(), 'voice');
  assert.equal(workspace.dataset.imeOpen, 'false');
  assert.equal(input.focused, false);
  assert.equal(toolbar.hidden, true);
  assert.equal(microStrip.hidden, false);
  assert.equal(input.value, '草稿保留');
  assert.equal(card.dataset.hasDraft, 'true');
  assert.equal(voiceKbdBtn.dataset.hasDraft, 'true');
});

test('toolbar repeat sends the armed modifier and consumes it once', () => {
  const { workspace, modifiers, messages, toggleBtn } = composer();
  toggleBtn.dispatchEvent(new Event('click'));
  const backspace = {
    dataset: { remoteKey: 'backspace', keyRepeat: 'true' },
    closest(selector) {
      return ['[data-key-repeat="true"]', '#kbd-toolbar'].includes(selector) ? this : null;
    },
  };
  for (const mod of ['opt', 'cmd']) {
    modifiers.tap(mod);
    const down = new Event('pointerdown', { cancelable: true });
    Object.defineProperty(down, 'target', { value: backspace });
    workspace.dispatchEvent(down);
    workspace.dispatchEvent(new Event('pointerup'));
    assert.deepEqual(messages.slice(-2), [
      { type: 'key', key: 'backspace', modifiers: [mod] },
      { type: 'modifiers', modifiers: [] },
    ]);
    assert.deepEqual(modifiers.getActiveModifiers(), []);
  }
});

test('draft survives losing control and disconnect, pairing reset clears it', () => {
  const { env, input, wrap } = composer();
  env.setKeyboardOpen(true);
  input.value = '保留';
  env.controlState.isController = false;
  env.setKeyboardOpen(false);
  assert.equal(input.value, '保留');
  Object.assign(env, {
    session: null, phase: 'disconnected', renderHostInfo() {}, releaseWakeLock() {},
    exitBlackout() {}, clearIdleTimer() {}, resetRemoteUiState() {}, resetCaptionState() {}, resetMeter() {},
  });
  env.stop();
  assert.equal(input.value, '保留');
  env.stop({ reset: true, clearDraft: false });
  assert.equal(input.value, '保留');
  env.stop({ reset: true });
  assert.equal(input.value, '');
  assert.equal(wrap.dataset.replicatedValue, '');
});

test('typing recomputes compact preview and caps the editor to the visual viewport', () => {
  const { env, workspace, card, emit, input } = composer();
  let css;
  env.viewportSheet = { replaceSync(value) { css = value; } };
  env.screenSlot.dataset.visible = 'true';
  env.window.visualViewport = { height: 450 };
  env.setKeyboardOpen(true);
  assert.equal(workspace.dataset.compactStage, 'false');
  card.getBoundingClientRect = () => ({ height: 164 });
  input.value = '一\n二\n三\n四';
  emit('input');
  assert.equal(workspace.dataset.compactStage, 'true');
  env.window.visualViewport.height = 377;
  emit('input');
  assert.match(css, /--composer-max-h: 53px/);
  env.window.visualViewport.height = 320;
  emit('input');
  assert.match(css, /--composer-max-h: 28px/);
});

test('cancelled long press allows the next keyboard-activated send', context => {
  context.mock.timers.enable({ apis: ['setTimeout'] });
  const { input, button, messages } = composer();
  input.value = 'first';
  button.dispatchEvent(new Event('pointerdown'));
  context.mock.timers.tick(420);
  button.dispatchEvent(new Event('pointercancel'));
  input.value = 'next';
  button.dispatchEvent(new Event('click'));
  assert.deepEqual(messages.at(-1), { type: 'text', text: 'next' });
});

test('paste button inserts clipboard text at cursor and handles empty or denied clipboard', async () => {
  const ok = composer(true, { clipboardText: '粘贴内容' });
  ok.input.value = '前-后';
  ok.input.selectionStart = 1;
  ok.input.selectionEnd = 2;
  ok.toggleBtn.dispatchEvent(new Event('click'));
  ok.pasteBtn.dispatchEvent(new Event('click'));
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(ok.input.value, '前粘贴内容后');
  assert.equal(ok.input.focused, true);

  const empty = composer(true, { clipboardText: '' });
  empty.pasteBtn.dispatchEvent(new Event('click'));
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(empty.toasts[0]?.text, '剪贴板没有文字');

  const denied = composer(true, { clipboardReject: true });
  denied.pasteBtn.dispatchEvent(new Event('click'));
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(denied.input.focused, true);
  assert.equal(denied.toasts[0]?.text, '请长按输入框粘贴');
});

test('long-press send button sends draft plus enter and suppresses duplicate click', async context => {
  context.mock.timers.enable({ apis: ['setTimeout'] });
  const { input, button, messages } = composer();
  input.value = 'hello';
  button.dispatchEvent(new Event('pointerdown', { cancelable: true }));
  context.mock.timers.tick(420);
  button.dispatchEvent(new Event('pointerup'));
  button.dispatchEvent(new Event('click'));
  assert.deepEqual(messages, [
    { type: 'text', text: 'hello' },
    { type: 'key', key: 'enter', modifiers: [] },
  ]);
  assert.equal(input.value, '');
});

test('syncPadSize suspends cardinal D-pad when keyboardOpen and height < 140px, and restores on close', () => {
  const { env, toggleBtn, trackpad, trackpadEl } = composer();
  env.syncPadSize();
  assert.equal(trackpad.dpadEnabled, true);
  toggleBtn.dispatchEvent(new Event('click'));
  assert.equal(trackpad.dpadEnabled, false);
  assert.equal(trackpadEl.dataset.compactHint, 'false');
  toggleBtn.dispatchEvent(new Event('click'));
  assert.equal(trackpad.dpadEnabled, true);
});

const flush = () => new Promise(resolve => setImmediate(resolve));

async function dial(context) {
  context.mock.timers.enable({ apis: ['setTimeout'] });
  const sent = [];
  const channels = [];
  const session = { room: 'test' };
  const env = {
    createCaptionInbox, session, URL, location: new URL('https://example.org'), signalProtocol: 'test',
    WebSocket: class {
      static OPEN = 1;
      readyState = 0;
      send(raw) { sent.push(JSON.parse(raw)); }
    },
    RTCPeerConnection: class {
      addTransceiver() {}
      createDataChannel(name) { channels.push(name); return {}; }
      async createOffer() { return { sdp: 'v=0\r\n' }; }
      async setLocalDescription(offer) { this.localDescription = offer; }
      close() {}
    },
    setTimeout, clearTimeout, allowCandidate, lanSDP, CHALLENGE_TIMEOUT_MS: 3000,
    parseAccessMessage: () => null, parseChallengeMessage: () => null,
    liveDetailFor: () => '', render() {},
    isPeerHealthy: () => false, applyVideoCodecPreferences() {}, setStatus() {},
    resetRemoteUiState() {}, resetCaptionState() {}, clearChallengeWaiter() {},
    createVideoOfferFallbackGuard: () => ({ armOfferTimeout() {}, dispose() {} }),
    getDeviceIdentity: async () => ({ supportsSigning: true }),
    requestChallenge: async () => 'signed',
    buildOfferMessage: async ({ sdp, challenge }) => ({ type: 'offer', sdp, challenge }),
  };
  runInNewContext(section('function signal(', 'function liveDetailFor') +
    section('function closePeer(', 'function stop(') + 'openSocket(session);', env);
  await flush();
  assert.deepEqual(channels, ['pcm16', 'control', 'input', 'file']);
  const { pc } = session.peer;
  assert.ok(pc.localDescription);
  assert.equal(session.ws.readyState, 0);
  session.ws.readyState = 1;
  const candidate = address => {
    const data = { candidate: `candidate:1 1 UDP 1 ${address} 5000 typ host`, sdpMid: '0' };
    pc.onicecandidate({ candidate: { ...data, toJSON: () => data } });
  };
  const receive = message => session.ws.onmessage({ data: JSON.stringify(message) });
  return { env, sent, candidate, receive, ready: () => env.onSignal(session, { type: 'ready' }), close: () => env.closePeer(session) };
}

test('dial warms local SDP; first LAN host starts 80ms window, offer precedes trickle', async context => {
  const { sent, candidate, ready, close } = await dial(context);
  candidate('8.8.8.8');
  context.mock.timers.tick(100);
  candidate('phone.local');
  const started = ready();
  context.mock.timers.tick(79);
  candidate('10.0.0.1');
  await flush();
  assert.deepEqual(sent, []);
  context.mock.timers.tick(1);
  await started;
  assert.deepEqual(sent.map(message => message.type), ['offer', 'candidate', 'candidate']);
  assert.equal(sent[0].challenge, 'signed');
  assert.match(sent[1].candidate.candidate, /phone\.local/);
  candidate('10.0.0.2');
  assert.match(sent[3].candidate.candidate, /10\.0\.0\.2/);
  close();
  candidate('10.0.0.3');
  assert.equal(sent.length, 4);
});

test('a late host cannot extend the 600ms offer deadline', async context => {
  const { sent, candidate, ready } = await dial(context);
  const started = ready();
  context.mock.timers.tick(590);
  candidate('10.0.0.1');
  await flush();
  assert.deepEqual(sent, []);
  context.mock.timers.tick(10);
  await started;
  assert.deepEqual(sent.map(message => message.type), ['offer', 'candidate']);
});

test('reset cancels the pending offer without waiting for the candidate window', async context => {
  const { sent, receive, candidate } = await dial(context);
  receive({ type: 'ready' });
  candidate('10.0.0.1');
  receive({ type: 'control', action: 'reset' });
  await flush();
  context.mock.timers.tick(600);
  await flush();
  assert.deepEqual(sent, []);
});


test('control channel replays silent dictation on takeover and applies idle on return', async context => {
  const { env, close } = await dial(context);
  const phases = [];
  Object.assign(env, {
    performance, handleControlMessage, controlState: initialControlState(),
    applyControlState(_, { state }) { env.controlState = state; },
    parseClusterStateMessage: () => null, parseClusterSwitchMessage: () => null,
    handleCaptionMessage(message) { phases.push(message.phase); },
    screenController: { handleScreenState() {}, handleRemoteError() {} },
    parseRemoteStateMessage: () => null, parseRemoteErrorMessage: () => null, parseAppsMessage: () => null,
    parseModifiersStateMessage, modifierController: createModifierController(), renderModifiers() {},
  });
  const { control, pcm } = env.session.peer;
  pcm.readyState = 'open';
  const deliver = message => control.onmessage({ data: JSON.stringify(message) });
  deliver({ type: 'control-state', isController: false });
  deliver({ type: 'caption', phase: 'listening' });
  assert.deepEqual(phases, []);
  deliver({ type: 'control-state', isController: true });
  assert.deepEqual(phases, ['listening']);
  deliver({ type: 'caption', phase: 'idle' });
  assert.deepEqual(phases, ['listening', 'idle']);

  // Desktop modifiers-state reconciles local modifier controller and triggers UI re-render.
  let renderCount = 0;
  env.renderModifiers = () => { renderCount += 1; };
  env.modifierController.tap('cmd', 1000);
  deliver({ type: 'modifiers-state', modifiers: [] });
  assert.deepEqual(env.modifierController.getActiveModifiers(), []);
  assert.equal(renderCount, 1);

  deliver({ type: 'modifiers-state', modifiers: ['opt'] });
  assert.deepEqual(env.modifierController.getStates().opt, 'locked');
  assert.equal(renderCount, 2);

  // Control channel close clears local modifier highlights immediately.
  control.onclose();
  assert.deepEqual(env.modifierController.getActiveModifiers(), []);
  assert.equal(renderCount, 3);
  close();
});

test('web modifier buttons sync immediately, block fake highlights, link trackpad click/mouseup, and reconcile', () => {
  const sent = [];
  let canSend = true;
  let requireCalls = 0;
  const makeBtn = (dataset = {}) => Object.assign(new EventTarget(), {
    dataset: { ...dataset },
    attributes: new Map(),
    setAttribute(k, v) { this.attributes.set(k, v); },
    getAttribute(k) { return this.attributes.get(k) ?? null; },
  });
  const cmdBtn = makeBtn({ mod: 'cmd', state: 'off' });
  const shiftBtn = makeBtn({ mod: 'shift', state: 'off' });
  const modifiers = createModifierController();
  const input = Object.assign(new EventTarget(), {
    value: '', selectionStart: 0, selectionEnd: 0, placeholder: '', focus() {}, blur() {},
  });
  const trackpadEl = { dataset: {}, getBoundingClientRect: () => ({ width: 360, height: 220 }) };
  let capturedTrackpadOpts = null;
  const env = {
    kbdModButtons: [cmdBtn, shiftBtn],
    kbdInput: input,
    kbdSendBtn: makeBtn(),
    kbdToggleBtn: makeBtn(),
    kbdPasteBtn: makeBtn(),
    kbdInputWrap: { dataset: {} },
    remoteWorkspaceEl: Object.assign(new EventTarget(), { dataset: {} }),
    composerCard: { dataset: {} },
    voiceKbdBtn: makeBtn(),
    trackpadEl,
    trackpadDragBadge: { hidden: true },
    trackpadScrollBadge: { hidden: true, textContent: '' },
    remoteState: { enabled: true, accessibility: true, appSwitcher: false },
    controlState: { isController: true },
    phase: 'connected',
    oledActive: false,
    settingsDrawer: { hidden: true },
    naturalScrollEnabled: true,
    cardinalDpadEnabled: false,
    requireControl() {
      requireCalls += 1;
      return env.controlState.isController;
    },
    sendControl: msg => {
      if (!canSend || !env.controlState.isController) return false;
      sent.push(msg);
      return true;
    },
    buildModifiersKeepaliveMessage,
    buildModifiersMessage,
    buildMouseClickMessage,
    buildMouseButtonMessage,
    buildKeyMessage,
    buildTextMessages,
    MODIFIER_KEEPALIVE_MS,
    MODIFIER_IDLE_ONCE_MS,
    MODIFIER_IDLE_LOCKED_MS,
    createModifierController: () => modifiers,
    createRemoteAppSwitchController: () => ({ isActive: () => false, cancel() {} }),
    createInputFrameCoalescer: () => ({ queueMove() {}, queueScroll() {}, clear() {} }),
    createTrackpadController: opts => {
      capturedTrackpadOpts = opts;
      return { setPadSize() {}, setCardinalDpadEnabled() {}, forceReleaseDrag() {} };
    },
    syncViewportMetrics() {},
    syncPadSize() {},
    noteRemoteActivity() {},
    haptics: { tapLight() {}, impactMedium() {}, selectionTick() {}, dragStart() {}, edgeBump() {} },
    document: { activeElement: null, hidden: false, visibilityState: 'visible' },
    setTimeout,
    clearTimeout,
    setInterval,
    clearInterval,
  };

  runInNewContext(
    section('const remoteAppSwitch =', 'function renderRemoteBanner') +
    section('for (const modBtn of kbdModButtons)', 'kbdInput.addEventListener(\'focus\''),
    env,
  );

  // 1) Without control or while disconnected -> no fake highlight and no send.
  env.controlState.isController = false;
  cmdBtn.dispatchEvent(new Event('click'));
  assert.equal(requireCalls, 1);
  assert.equal(cmdBtn.dataset.state, 'off');
  assert.deepEqual(sent, []);

  env.controlState.isController = true;
  env.phase = 'waiting';
  cmdBtn.dispatchEvent(new Event('click'));
  assert.equal(cmdBtn.dataset.state, 'off');
  assert.deepEqual(sent, []);

  // 2) Send failure rolls back modifier state so UI never shows fake highlight.
  env.phase = 'connected';
  canSend = false;
  cmdBtn.dispatchEvent(new Event('click'));
  assert.equal(cmdBtn.dataset.state, 'off');
  assert.deepEqual(modifiers.getActiveModifiers(), []);

  // 3) Connected & controller -> tap cmd immediately sends modifiers: ['cmd'] with mode+lease, trackpad click consumes once & releases.
  canSend = true;
  cmdBtn.dispatchEvent(new Event('click'));
  assert.equal(cmdBtn.dataset.state, 'once');
  assert.deepEqual(sent, [{ type: 'modifiers', modifiers: ['cmd'], mode: 'once', lease: true }]);

  sent.length = 0;
  capturedTrackpadOpts.onClick('left', 1);
  assert.deepEqual(sent, [
    { type: 'mouse-click', button: 'left', count: 1 },
    { type: 'modifiers', modifiers: [] },
  ]);
  assert.equal(cmdBtn.dataset.state, 'off');

  // 4) Once modifier also consumes on trackpad mouse-up (drag end).
  sent.length = 0;
  cmdBtn.dispatchEvent(new Event('click'));
  assert.deepEqual(sent, [{ type: 'modifiers', modifiers: ['cmd'], mode: 'once', lease: true }]);
  capturedTrackpadOpts.onMouseUp('left');
  assert.deepEqual(sent, [
    { type: 'modifiers', modifiers: ['cmd'], mode: 'once', lease: true },
    { type: 'mouse-up', button: 'left' },
    { type: 'modifiers', modifiers: [] },
  ]);
  assert.equal(cmdBtn.dataset.state, 'off');

  // 5) Locked modifier stays held across multiple clicks, then releases on third tap.
  sent.length = 0;
  shiftBtn.dispatchEvent(new Event('click'));
  shiftBtn.dispatchEvent(new Event('click'));
  assert.equal(shiftBtn.dataset.state, 'locked');
  assert.deepEqual(sent.at(-1), { type: 'modifiers', modifiers: ['shift'], mode: 'locked', lease: true });
  sent.length = 0;
  capturedTrackpadOpts.onClick('left', 1);
  capturedTrackpadOpts.onClick('left', 1);
  assert.deepEqual(sent, [
    { type: 'mouse-click', button: 'left', count: 1 },
    { type: 'mouse-click', button: 'left', count: 1 },
  ]);
  assert.equal(shiftBtn.dataset.state, 'locked');

  sent.length = 0;
  shiftBtn.dispatchEvent(new Event('click'));
  assert.equal(shiftBtn.dataset.state, 'off');
  assert.deepEqual(sent, [{ type: 'modifiers', modifiers: [] }]);
  env.stopModifierTimers();
});

test('web modifier lease sends 1500ms keepalive, releases on visibilitychange/blur/pagehide, and enforces local idle fallback', context => {
  context.mock.timers.enable({ apis: ['setTimeout', 'setInterval'] });
  const sent = [];
  const makeBtn = (dataset = {}) => Object.assign(new EventTarget(), {
    dataset: { ...dataset },
    attributes: new Map(),
    setAttribute(k, v) { this.attributes.set(k, v); },
    getAttribute(k) { return this.attributes.get(k) ?? null; },
  });
  const cmdBtn = makeBtn({ mod: 'cmd', state: 'off' });
  const shiftBtn = makeBtn({ mod: 'shift', state: 'off' });
  const modifiers = createModifierController();
  const doc = Object.assign(new EventTarget(), {
    activeElement: null,
    hidden: false,
    visibilityState: 'visible',
  });
  const win = Object.assign(new EventTarget(), {});
  const input = Object.assign(new EventTarget(), {
    value: '', selectionStart: 0, selectionEnd: 0, placeholder: '', focus() {}, blur() {},
  });
  let capturedTrackpadOpts = null;
  const env = {
    kbdModButtons: [cmdBtn, shiftBtn],
    kbdInput: input,
    kbdSendBtn: makeBtn(),
    kbdToggleBtn: makeBtn(),
    kbdPasteBtn: makeBtn(),
    kbdInputWrap: { dataset: {} },
    remoteWorkspaceEl: Object.assign(new EventTarget(), { dataset: {} }),
    composerCard: { dataset: {} },
    voiceKbdBtn: makeBtn(),
    trackpadEl: { dataset: {}, getBoundingClientRect: () => ({ width: 360, height: 220 }) },
    trackpadDragBadge: { hidden: true },
    trackpadScrollBadge: { hidden: true, textContent: '' },
    remoteState: { enabled: true, accessibility: true, appSwitcher: false },
    controlState: { isController: true },
    phase: 'connected',
    oledActive: false,
    settingsDrawer: { hidden: true },
    naturalScrollEnabled: true,
    cardinalDpadEnabled: false,
    session: null,
    id: null,
    manualDisconnect: false,
    screenVideo: {},
    backspaceRepeater: { stop() {} },
    clearMicroLongPress() {},
    stopKeyRepeat() {},
    wakeLockController: { handleVisibilityChange() {} },
    exitBlackout() {},
    clearIdleTimer() {},
    syncCaptionEnvironment() {},
    screenController: { handleVisibilityChange() {}, isWatching: () => false, isInPip: () => false },
    isVideoInPip: () => false,
    checkWebUpdate() {},
    armIdleTimer() {},
    isNonAutoReconnectPhase: () => false,
    stop() {},
    requireControl: () => env.controlState.isController,
    sendControlRaw: msg => {
      if (!msg || env.phase !== 'connected' || !env.controlState.isController) return false;
      sent.push(msg);
      return true;
    },
    sendControl: msg => {
      if (!msg || env.phase !== 'connected' || !env.controlState.isController) return false;
      sent.push(msg);
      return true;
    },
    buildModifiersKeepaliveMessage,
    buildModifiersMessage,
    buildMouseClickMessage,
    buildMouseButtonMessage,
    buildKeyMessage,
    buildTextMessages,
    MODIFIER_KEEPALIVE_MS,
    MODIFIER_IDLE_ONCE_MS,
    MODIFIER_IDLE_LOCKED_MS,
    createModifierController: () => modifiers,
    createRemoteAppSwitchController: () => ({ isActive: () => false, cancel() {} }),
    createInputFrameCoalescer: () => ({ queueMove() {}, queueScroll() {}, clear() {} }),
    createTrackpadController: opts => {
      capturedTrackpadOpts = opts;
      return { setPadSize() {}, setCardinalDpadEnabled() {}, forceReleaseDrag() {} };
    },
    syncViewportMetrics() {},
    syncPadSize() {},
    noteRemoteActivity() {},
    haptics: { tapLight() {}, impactMedium() {}, selectionTick() {}, dragStart() {}, edgeBump() {} },
    document: doc,
    window: win,
    setTimeout,
    clearTimeout,
    setInterval,
    clearInterval,
  };

  runInNewContext(
    section('const remoteAppSwitch =', 'function renderRemoteBanner') +
    section('for (const modBtn of kbdModButtons)', 'kbdInput.addEventListener(\'focus\'') +
    section("window.addEventListener('blur'", "remoteWorkspaceEl.addEventListener('click'") +
    section("document.addEventListener('visibilitychange'", "window.addEventListener('focus'") +
    section("window.addEventListener('pagehide'", 'showPage({ autoConnect: true })'),
    env,
  );

  // 1) Keepalive fires every 1500ms while visible & connected, and visibilitychange(hidden) releases immediately.
  cmdBtn.dispatchEvent(new Event('click'));
  assert.deepEqual(sent, [{ type: 'modifiers', modifiers: ['cmd'], mode: 'once', lease: true }]);

  context.mock.timers.tick(MODIFIER_KEEPALIVE_MS * 3);
  assert.deepEqual(sent.slice(1), [
    { type: 'modifiers-keepalive' },
    { type: 'modifiers-keepalive' },
    { type: 'modifiers-keepalive' },
  ]);

  sent.length = 0;
  doc.hidden = true;
  doc.visibilityState = 'hidden';
  doc.dispatchEvent(new Event('visibilitychange'));
  assert.equal(cmdBtn.dataset.state, 'off');
  assert.deepEqual(sent, [{ type: 'modifiers', modifiers: [] }]);
  // No keepalives after hidden release.
  context.mock.timers.tick(MODIFIER_KEEPALIVE_MS * 3);
  assert.deepEqual(sent, [{ type: 'modifiers', modifiers: [] }]);

  // 2) Window blur & pagehide immediately release held modifiers and stop keepalive.
  doc.hidden = false;
  doc.visibilityState = 'visible';
  doc.dispatchEvent(new Event('visibilitychange'));
  sent.length = 0;
  cmdBtn.dispatchEvent(new Event('click'));
  sent.length = 0;
  win.dispatchEvent(new Event('blur'));
  assert.equal(cmdBtn.dataset.state, 'off');
  assert.deepEqual(sent, [{ type: 'modifiers', modifiers: [] }]);
  context.mock.timers.tick(MODIFIER_KEEPALIVE_MS * 2);
  assert.deepEqual(sent, [{ type: 'modifiers', modifiers: [] }]);

  sent.length = 0;
  cmdBtn.dispatchEvent(new Event('click'));
  sent.length = 0;
  win.dispatchEvent(new Event('pagehide'));
  assert.equal(cmdBtn.dataset.state, 'off');
  assert.deepEqual(sent, [{ type: 'modifiers', modifiers: [] }]);
  context.mock.timers.tick(MODIFIER_KEEPALIVE_MS * 2);
  assert.deepEqual(sent, [{ type: 'modifiers', modifiers: [] }]);

  // 3) Local once idle fallback (8500ms) expires even while keepalives fire every 1500ms.
  env.phase = 'connected';
  sent.length = 0;
  cmdBtn.dispatchEvent(new Event('click'));
  context.mock.timers.tick(MODIFIER_IDLE_ONCE_MS - 100);
  assert.equal(cmdBtn.dataset.state, 'once');
  assert.equal(sent.filter(m => m.type === 'modifiers-keepalive').length, 5);
  context.mock.timers.tick(100);
  assert.equal(cmdBtn.dataset.state, 'off');
  assert.deepEqual(sent.at(-1), { type: 'modifiers', modifiers: [] });
  const countAfterOnceIdle = sent.length;
  context.mock.timers.tick(MODIFIER_KEEPALIVE_MS * 3);
  assert.equal(sent.length, countAfterOnceIdle);

  // 4) Local locked idle fallback (25500ms) is refreshed by trackpad move/scroll/click, then expires after inactivity.
  sent.length = 0;
  shiftBtn.dispatchEvent(new Event('click'));
  shiftBtn.dispatchEvent(new Event('click'));
  assert.equal(shiftBtn.dataset.state, 'locked');
  context.mock.timers.tick(20_000);
  assert.equal(shiftBtn.dataset.state, 'locked');
  capturedTrackpadOpts.onMove(6, -3);
  context.mock.timers.tick(20_000);
  assert.equal(shiftBtn.dataset.state, 'locked');
  capturedTrackpadOpts.onScroll(0, 12);
  context.mock.timers.tick(20_000);
  assert.equal(shiftBtn.dataset.state, 'locked');
  context.mock.timers.tick(MODIFIER_IDLE_LOCKED_MS - 20_000);
  assert.equal(shiftBtn.dataset.state, 'off');
  assert.deepEqual(sent.at(-1), { type: 'modifiers', modifiers: [] });
  const countAfterLockedIdle = sent.length;
  context.mock.timers.tick(MODIFIER_KEEPALIVE_MS * 2);
  assert.equal(sent.length, countAfterLockedIdle);

  // 5) Authoritative modifiers-state: [] stops timers cleanly without extra wire traffic.
  sent.length = 0;
  cmdBtn.dispatchEvent(new Event('click'));
  assert.equal(cmdBtn.dataset.state, 'once');
  modifiers.reconcile([]);
  env.renderModifiers();
  env.syncModifierLeaseTimers({ resetIdle: true });
  assert.equal(cmdBtn.dataset.state, 'off');
  const countAfterReconcile = sent.length;
  context.mock.timers.tick(MODIFIER_KEEPALIVE_MS * 3);
  assert.equal(sent.length, countAfterReconcile);
});

test('voice 5th key Command taps cleanly without popup, locks on double-tap, and long-press opens 6-shortcut bar', context => {
  context.mock.timers.enable({ apis: ['setTimeout'] });
  const sent = [];
  const makeEl = (dataset = {}) => Object.assign(new EventTarget(), {
    dataset: { ...dataset },
    hidden: false,
    textContent: '',
    attributes: new Map(),
    setAttribute(k, v) { this.attributes.set(k, v); },
    getAttribute(k) { return this.attributes.get(k) ?? null; },
    closest() { return null; },
  });
  const workspace = makeEl({ imeOpen: 'false' });
  const microStripEl = makeEl({ expanded: 'none' });
  const microMainEl = makeEl();
  const microCmdEl = makeEl();
  microCmdEl.hidden = true;
  const voiceCmdBtn = makeEl({ voiceMod: 'cmd', longPressPanel: 'cmd', state: 'off', active: 'false' });
  voiceCmdBtn.textContent = '⌘';
  const trackpadModPill = makeEl();
  trackpadModPill.hidden = true;
  const trackpadModText = makeEl();
  const input = Object.assign(new EventTarget(), {
    value: '', selectionStart: 0, selectionEnd: 0, placeholder: '', focus() {}, blur() {},
  });
  const modifiers = createModifierController();
  const env = {
    kbdModButtons: [],
    kbdInput: input,
    kbdSendBtn: makeEl(),
    kbdToggleBtn: makeEl(),
    kbdPasteBtn: makeEl(),
    kbdInputWrap: { dataset: {} },
    remoteWorkspaceEl: workspace,
    composerCard: { dataset: {} },
    voiceKbdBtn: makeEl(),
    microStripEl,
    microMainEl,
    microMediaEl: makeEl(),
    microSpacesEl: makeEl(),
    microNavEl: makeEl(),
    microDeleteEl: makeEl(),
    microSystemEl: makeEl(),
    microCmdEl,
    microEnterEl: makeEl(),
    navToggleBtn: makeEl(),
    backspaceBtn: makeEl(),
    escapeBtn: makeEl(),
    voiceCmdBtn,
    enterBtn: makeEl(),
    trackpadEl: { dataset: {}, getBoundingClientRect: () => ({ width: 360, height: 220 }) },
    trackpadDragBadge: { hidden: true },
    trackpadScrollBadge: { hidden: true, textContent: '' },
    trackpadModPill,
    trackpadModText,
    remoteState: { enabled: true, accessibility: true, appSwitcher: false },
    controlState: { isController: true },
    phase: 'connected',
    oledActive: false,
    settingsDrawer: { hidden: true },
    naturalScrollEnabled: true,
    cardinalDpadEnabled: false,
    session: null,
    requireControl: () => env.controlState.isController,
    sendControlRaw: msg => { sent.push(msg); return true; },
    sendControl: msg => { sent.push(msg); return true; },
    buildModifiersKeepaliveMessage,
    buildModifiersMessage,
    buildMouseClickMessage,
    buildMouseButtonMessage,
    buildKeyMessage,
    buildTextMessages,
    buildMediaMessage: action => ({ type: 'media', action }),
    MODIFIER_KEEPALIVE_MS,
    MODIFIER_IDLE_ONCE_MS,
    MODIFIER_IDLE_LOCKED_MS,
    createModifierController: () => modifiers,
    createRemoteAppSwitchController: () => ({ isActive: () => false, cancel() {} }),
    createInputFrameCoalescer: () => ({ queueMove() {}, queueScroll() {}, clear() {} }),
    createTrackpadController: () => ({ setPadSize() {}, setCardinalDpadEnabled() {}, forceReleaseDrag() {} }),
    createKeyRepeater: () => ({ start: () => false, stop() {} }),
    syncViewportMetrics() {},
    syncPadSize() {},
    noteRemoteActivity() {},
    haptics: { tapLight() {}, impactMedium() {}, selectionTick() {}, dragStart() {}, edgeBump() {} },
    document: { activeElement: null, hidden: false, visibilityState: 'visible' },
    window: { addEventListener() {} },
    setTimeout,
    clearTimeout,
    setInterval,
    clearInterval,
  };

  runInNewContext(
    section('const remoteAppSwitch =', 'function renderRemoteBanner') +
    section('const MICRO_PANELS =', 'function syncDictationAndCaptionSkip(') +
    section('const MICRO_LONG_PRESS_MS =', 'function triggerVoiceAction('),
    env,
  );

  const dispatchTarget = (type, elObj, selectors, extra = {}) => {
    elObj.closest = sel => (selectors.includes(sel) ? elObj : null);
    const ev = new Event(type, { cancelable: true });
    Object.defineProperty(ev, 'target', { value: elObj });
    Object.assign(ev, { pointerId: 3, button: 0, clientX: 300, clientY: 620, ...extra });
    workspace.dispatchEvent(ev);
  };
  const clickTarget = (elObj, selectors) => dispatchTarget('click', elObj, selectors);
  const cmdSelectors = ['[data-long-press-panel]', '[data-voice-mod]', '#micro-strip'];

  // 1) Single tap ⌘ -> sends modifiers:["cmd"] once, keeps #micro-cmd closed, reveals top #trackpad-mod-pill
  clickTarget(voiceCmdBtn, cmdSelectors);
  assert.equal(voiceCmdBtn.dataset.state, 'once');
  assert.equal(voiceCmdBtn.textContent, '⌘');
  assert.equal(microStripEl.dataset.expanded, 'none');
  assert.equal(microCmdEl.hidden, true);
  assert.equal(trackpadModPill.hidden, false);
  assert.equal(trackpadModText.textContent, '⌘ 已按下 · 点此松开');
  assert.deepEqual(sent, [{ type: 'modifiers', modifiers: ['cmd'], mode: 'once', lease: true }]);

  // 2) Double-tap ⌘ -> locks to ⌘· without opening #micro-cmd, top pill stays visible
  sent.length = 0;
  clickTarget(voiceCmdBtn, cmdSelectors);
  assert.equal(voiceCmdBtn.dataset.state, 'locked');
  assert.equal(voiceCmdBtn.textContent, '⌘·');
  assert.equal(microStripEl.dataset.expanded, 'none');
  assert.equal(trackpadModPill.hidden, false);

  // 3) Authoritative desktop modifiers-state [] -> unhighlights ⌘ and hides top pill
  assert.equal(modifiers.reconcile([]), true);
  env.renderModifiers();
  assert.equal(voiceCmdBtn.dataset.state, 'off');
  assert.equal(voiceCmdBtn.textContent, '⌘');
  assert.equal(trackpadModPill.hidden, true);

  // 4) Long-press ⌘ (~320ms) -> opens #micro-cmd without arming cmd modifier
  sent.length = 0;
  dispatchTarget('pointerdown', voiceCmdBtn, cmdSelectors);
  context.mock.timers.tick(320);
  dispatchTarget('pointerup', voiceCmdBtn, cmdSelectors);
  clickTarget(voiceCmdBtn, cmdSelectors); // suppressed trailing click
  assert.equal(microStripEl.dataset.expanded, 'cmd');
  assert.equal(microCmdEl.hidden, false);
  assert.equal(voiceCmdBtn.dataset.state, 'off');
  assert.deepEqual(sent, []);

  // 5) Clicking a high-frequency shortcut (⌘T / ⌘R / ⌘C) sends key combo and collapses #micro-cmd
  for (const key of ['c', 'v', 'r', 'w', 't', 'z']) {
    if (microStripEl.dataset.expanded !== 'cmd') {
      dispatchTarget('pointerdown', voiceCmdBtn, cmdSelectors);
      context.mock.timers.tick(320);
      dispatchTarget('pointerup', voiceCmdBtn, cmdSelectors);
      clickTarget(voiceCmdBtn, cmdSelectors);
    }
    sent.length = 0;
    const subBtn = makeEl({ remoteKey: key, remoteMods: 'cmd', cmdSubkey: 'true' });
    clickTarget(subBtn, ['[data-remote-key]', '#micro-strip']);
    assert.deepEqual(sent, [{ type: 'key', key, modifiers: ['cmd'] }]);
    assert.equal(microStripEl.dataset.expanded, 'none');
    assert.equal(microCmdEl.hidden, true);
  }

  // 6) Long-press ⌘ -> tap ⌘ collapses without arming cmd; long-press -> tap blank area collapses
  dispatchTarget('pointerdown', voiceCmdBtn, cmdSelectors);
  context.mock.timers.tick(320);
  dispatchTarget('pointerup', voiceCmdBtn, cmdSelectors);
  clickTarget(voiceCmdBtn, cmdSelectors);
  assert.equal(microStripEl.dataset.expanded, 'cmd');
  sent.length = 0;
  clickTarget(voiceCmdBtn, cmdSelectors);
  assert.equal(microStripEl.dataset.expanded, 'none');
  assert.equal(voiceCmdBtn.dataset.state, 'off');
  assert.deepEqual(sent, []);

  env.setMicroPanel('cmd');
  clickTarget(makeEl(), []);
  assert.equal(microStripEl.dataset.expanded, 'none');
  env.stopModifierTimers();
});

test('remote-state syncs threeFingerDrag and doubleTapDrag to trackpad with true defaults for legacy hosts', async context => {
  const { env, close } = await dial(context);
  const dragCalls = [];
  Object.assign(env, {
    performance, handleControlMessage, controlState: initialControlState(),
    applyControlState(_, { state }) { env.controlState = state; },
    parseClusterStateMessage: () => null, parseClusterSwitchMessage: () => null,
    handleCaptionMessage() {},
    screenController: { handleScreenState() {}, handleRemoteError() {}, setRemoteEnabled() {} },
    parseRemoteStateMessage: msg => (msg?.type === 'remote-state'
      ? { type: 'remote-state', enabled: Boolean(msg.enabled), accessibility: Boolean(msg.accessibility), appSwitcher: msg.appSwitcher === true }
      : null),
    parseRemoteErrorMessage: () => null,
    parseAppsMessage: () => null,
    parseModifiersStateMessage,
    modifierController: createModifierController(),
    renderModifiers() {},
    renderRemoteBanner() {},
    stopScreenStatsTimer() {},
    syncScreenCapabilities() {},
    screenVideo: {},
    document: {},
    exitPipSafe: () => Promise.resolve(),
    exitVideoFullscreenSafe: () => Promise.resolve(),
    trackpad: {
      forceReleaseDrag() {},
      setDragOptions(opts) { dragCalls.push(opts); },
    },
  });
  const { control, pcm } = env.session.peer;
  pcm.readyState = 'open';
  const deliver = message => control.onmessage({ data: JSON.stringify(message) });

  // 1) Legacy remote-state omitting drag flags defaults both to true.
  deliver({ type: 'remote-state', enabled: true, accessibility: true });
  assert.deepEqual({ ...dragCalls.at(-1) }, { threeFingerDrag: true, doubleTapDrag: true });

  // 2) Explicit flags propagate cleanly.
  deliver({ type: 'remote-state', enabled: true, accessibility: true, threeFingerDrag: false, doubleTapDrag: true });
  assert.deepEqual({ ...dragCalls.at(-1) }, { threeFingerDrag: false, doubleTapDrag: true });

  deliver({ type: 'remote-state', enabled: true, accessibility: true, threeFingerDrag: true, doubleTapDrag: false });
  assert.deepEqual({ ...dragCalls.at(-1) }, { threeFingerDrag: true, doubleTapDrag: false });
  close();
});
