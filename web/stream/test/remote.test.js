import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import test from 'node:test';
import {
  createCaptionController,
  parseCaptionMessage,
} from '../public/caption.js';
import {
  APP_SWITCH_KEEPALIVE_MS,
  APP_SWITCH_MAX_DELTA,
  CARDINAL_DPAD_KEY,
  COMPOSITION_DEDUP_MS,
  MODIFIER_DOUBLE_TAP_MS,
  MODIFIER_IDLE_LOCKED_MS,
  MODIFIER_IDLE_ONCE_MS,
  MODIFIER_KEEPALIVE_MS,
  NATURAL_SCROLL_KEY,
  REMOTE_ANSI_KEYS,
  REMOTE_MODIFIERS,
  REMOTE_SPECIAL_KEYS,
  REMOTE_TEXT_MAX_RUNES,
  TRACKPAD_SENSITIVITY_KEY,
  buildActivateAppMessage,
  buildAppSwitchMessage,
  buildDictationMessage,
  buildKeyMessage,
  buildMediaMessage,
  buildModifiersKeepaliveMessage,
  buildModifiersMessage,
  buildMouseButtonMessage,
  buildMouseClickMessage,
  buildTextMessages,
  createModifierController,
  createRemoteAppSwitchController,
  createVirtualKeyboardController,
  deriveDictationControls,
  deriveRemoteBanner,
  evaluateDictationClick,
  isPeerHealthy,
  isValidRemoteKey,
  normalizeKeyName,
  parseAppSwitchStateMessage,
  parseAppsMessage,
  parseModifiersStateMessage,
  parseRemoteErrorMessage,
  parseRemoteStateMessage,
  readCardinalDpadPref,
  readNaturalScrollPref,
  readTrackpadSensitivityPref,
  splitTextIntoRuneChunks,
  writeCardinalDpadPref,
  writeNaturalScrollPref,
  writeTrackpadSensitivityPref,
} from '../public/remote.js';

test('remote preferences default safely and persist to storage', () => {
  assert.equal(NATURAL_SCROLL_KEY, 'mypeless.naturalScroll');
  assert.equal(CARDINAL_DPAD_KEY, 'mypeless.cardinalDpad');
  assert.equal(TRACKPAD_SENSITIVITY_KEY, 'mypeless.trackpadSensitivity');

  const store = new Map();
  const storage = {
    getItem: k => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => store.set(k, String(v)),
  };

  assert.equal(readNaturalScrollPref(storage), true);
  assert.equal(writeNaturalScrollPref(storage, false), true);
  assert.equal(readNaturalScrollPref(storage), false);
  assert.equal(writeNaturalScrollPref(storage, true), true);
  assert.equal(readNaturalScrollPref(storage), true);

  assert.equal(readCardinalDpadPref(storage), false);
  assert.equal(writeCardinalDpadPref(storage, true), true);
  assert.equal(readCardinalDpadPref(storage), true);
  assert.equal(writeCardinalDpadPref(storage, false), true);
  assert.equal(readCardinalDpadPref(storage), false);

  assert.equal(readTrackpadSensitivityPref(storage), 1.0);
  assert.equal(writeTrackpadSensitivityPref(storage, 1.8), true);
  assert.equal(readTrackpadSensitivityPref(storage), 1.8);
  assert.equal(writeTrackpadSensitivityPref(storage, 99), true);
  assert.equal(readTrackpadSensitivityPref(storage), 2.5);

  const broken = {
    getItem() { throw new Error('denied'); },
    setItem() { throw new Error('quota'); },
  };
  assert.equal(readNaturalScrollPref(broken), true);
  assert.equal(readTrackpadSensitivityPref(broken), 1.0);
  assert.equal(writeNaturalScrollPref(broken, false), false);
  assert.equal(writeTrackpadSensitivityPref(broken, 1.2), false);
});

test('remote protocol builders enforce key whitelist, modifiers order, and 512-rune text chunking', () => {
  for (const key of [...REMOTE_SPECIAL_KEYS, ...REMOTE_ANSI_KEYS]) {
    assert.equal(isValidRemoteKey(key), true, `whitelist key ${key}`);
  }
  assert.equal(normalizeKeyName('Enter'), 'enter');
  assert.equal(normalizeKeyName('ArrowLeft'), 'left');
  assert.equal(normalizeKeyName('Escape'), 'escape');
  assert.equal(normalizeKeyName(' '), 'space');
  assert.equal(normalizeKeyName('Z'), 'z');
  assert.equal(normalizeKeyName('F13'), null);
  assert.equal(normalizeKeyName('你'), null);

  assert.deepEqual(buildKeyMessage('Z', ['shift', 'cmd', 'invalid', 'cmd']), {
    type: 'key',
    key: 'z',
    modifiers: ['cmd', 'shift'],
  });
  assert.equal(buildKeyMessage('F12', ['cmd']), null);

  assert.equal(MODIFIER_KEEPALIVE_MS, 1500);
  assert.equal(MODIFIER_IDLE_ONCE_MS, 8500);
  assert.equal(MODIFIER_IDLE_LOCKED_MS, 25500);
  assert.deepEqual(buildModifiersKeepaliveMessage(), { type: 'modifiers-keepalive' });
  assert.deepEqual(buildModifiersMessage([]), { type: 'modifiers', modifiers: [] });
  assert.deepEqual(buildModifiersMessage([], { mode: 'once', lease: true }), { type: 'modifiers', modifiers: [] });
  assert.deepEqual(buildModifiersMessage(null), { type: 'modifiers', modifiers: [] });
  assert.deepEqual(buildModifiersMessage(['shift', 'cmd', 'invalid', 'cmd']), {
    type: 'modifiers',
    modifiers: ['cmd', 'shift'],
  });
  assert.deepEqual(buildModifiersMessage(['cmd'], { mode: 'once', lease: true }), {
    type: 'modifiers',
    modifiers: ['cmd'],
    mode: 'once',
    lease: true,
  });
  assert.deepEqual(buildModifiersMessage(['shift', 'cmd'], { mode: 'locked', lease: true }), {
    type: 'modifiers',
    modifiers: ['cmd', 'shift'],
    mode: 'locked',
    lease: true,
  });
  assert.deepEqual(buildModifiersMessage(['cmd'], { mode: 'invalid', lease: true }), {
    type: 'modifiers',
    modifiers: ['cmd'],
    lease: true,
  });
  assert.deepEqual(parseModifiersStateMessage({ type: 'modifiers-state', modifiers: [] }), {
    type: 'modifiers-state',
    modifiers: [],
  });
  assert.deepEqual(parseModifiersStateMessage({ type: 'modifiers-state', modifiers: ['shift', 'cmd', 'bogus'] }), {
    type: 'modifiers-state',
    modifiers: ['cmd', 'shift'],
  });
  assert.deepEqual(parseModifiersStateMessage({ type: 'modifiers-state' }), {
    type: 'modifiers-state',
    modifiers: [],
  });
  assert.equal(parseModifiersStateMessage({ type: 'other', modifiers: ['cmd'] }), null);

  assert.deepEqual(buildMouseClickMessage('left', 1), { type: 'mouse-click', button: 'left', count: 1 });
  assert.deepEqual(buildMouseClickMessage('right', 1), { type: 'mouse-click', button: 'right', count: 1 });
  assert.deepEqual(buildMouseClickMessage('left', 2), { type: 'mouse-click', button: 'left', count: 2 });
  assert.equal(buildMouseClickMessage('middle', 1), null);
  assert.deepEqual(buildMouseButtonMessage('mouse-down', 'left'), { type: 'mouse-down', button: 'left' });
  assert.deepEqual(buildMouseButtonMessage('mouse-up', 'left'), { type: 'mouse-up', button: 'left' });
  assert.equal(buildMouseButtonMessage('other', 'left'), null);

  assert.deepEqual(buildDictationMessage('start'), { type: 'dictation', action: 'start' });
  assert.deepEqual(buildDictationMessage('stop'), { type: 'dictation', action: 'stop' });
  assert.deepEqual(buildDictationMessage('cancel'), { type: 'dictation', action: 'cancel' });
  assert.deepEqual(buildDictationMessage('skip-polish'), { type: 'dictation', action: 'skip-polish' });
  assert.equal(buildDictationMessage('quick-commit'), null);
  assert.equal(buildDictationMessage('unknown'), null);

  assert.deepEqual(buildMediaMessage('play-pause'), { type: 'media', action: 'play-pause' });
  assert.deepEqual(buildMediaMessage('vol-up'), { type: 'media', action: 'vol-up' });
  assert.deepEqual(buildMediaMessage('vol-down'), { type: 'media', action: 'vol-down' });
  assert.deepEqual(buildMediaMessage('mute'), { type: 'media', action: 'mute' });
  assert.equal(buildMediaMessage('next'), null);

  assert.deepEqual(buildActivateAppMessage(1, 'com.apple.Finder'), {
    type: 'activate-app',
    pid: 1,
    bundleId: 'com.apple.Finder',
  });
  assert.deepEqual(buildActivateAppMessage(1234, 'com.apple.Safari'), {
    type: 'activate-app',
    pid: 1234,
    bundleId: 'com.apple.Safari',
  });
  assert.equal(buildActivateAppMessage(0, 'com.apple.Safari'), null);
  assert.equal(buildActivateAppMessage(-1, 'com.apple.Safari'), null);
  assert.equal(buildActivateAppMessage(12, '  '), null);

  // Text chunking splits by Unicode code points (never splitting surrogate pairs) up to 512 runes.
  const emojiText = '😀'.repeat(REMOTE_TEXT_MAX_RUNES + 10);
  const chunks = splitTextIntoRuneChunks(emojiText);
  assert.equal(chunks.length, 2);
  assert.equal(Array.from(chunks[0]).length, REMOTE_TEXT_MAX_RUNES);
  assert.equal(Array.from(chunks[1]).length, 10);
  assert.ok(!chunks[0].includes('\uFFFD'));
  assert.deepEqual(buildTextMessages('你好\u0000世界'), [{ type: 'text', text: '你好世界' }]);
});

test('Mac->Phone remote-state, remote-error, and apps messages sanitize untrusted values and drive trackpad banner', () => {
  assert.deepEqual(parseRemoteStateMessage({ type: 'remote-state', enabled: true, accessibility: false }), {
    type: 'remote-state',
    enabled: true,
    accessibility: false,
    appSwitcher: false,
  });
  assert.deepEqual(parseRemoteStateMessage({ type: 'remote-state', enabled: true, accessibility: true, appSwitcher: true }), {
    type: 'remote-state',
    enabled: true,
    accessibility: true,
    appSwitcher: true,
  });
  assert.deepEqual(parseRemoteStateMessage({ type: 'remote-state', enabled: true, accessibility: true, appSwitcher: 'yes' }), {
    type: 'remote-state',
    enabled: true,
    accessibility: true,
    appSwitcher: false,
  });
  assert.equal(parseRemoteStateMessage({ type: 'other' }), null);

  assert.deepEqual(parseRemoteErrorMessage({ type: 'remote-error', code: 'permission_required' }), {
    type: 'remote-error',
    code: 'permission_required',
  });
  assert.equal(parseRemoteErrorMessage({ type: 'remote-error', code: 'unknown' }), null);

  assert.deepEqual(deriveRemoteBanner({ enabled: false, accessibility: true }), {
    visible: true,
    tone: 'disabled',
    text: '电脑端已关闭手机遥控',
  });
  assert.deepEqual(deriveRemoteBanner({ enabled: true, accessibility: false }), {
    visible: true,
    tone: 'permission',
    text: '请在电脑系统设置授予辅助功能权限',
  });
  assert.deepEqual(deriveRemoteBanner({ enabled: true, accessibility: true, errorCode: 'disabled' }), {
    visible: true,
    tone: 'disabled',
    text: '电脑端已关闭手机遥控',
  });
  assert.deepEqual(deriveRemoteBanner({ enabled: true, accessibility: true, errorCode: null }), {
    visible: false,
    tone: 'none',
    text: '',
  });

  const apps = parseAppsMessage({
    type: 'apps',
    items: [
      { pid: 0, bundleId: 'com.apple.kernel', name: 'ZeroPid' },
      { pid: -5, bundleId: 'com.apple.negative', name: 'NegPid' },
      { pid: true, bundleId: 'com.apple.bool', name: 'BoolPid' },
      { pid: 1, bundleId: 'com.apple.Finder', name: 'Finder', active: false },
      { pid: 101, bundleId: 'com.apple.Safari', name: 'Safari\u202e 浏览器', active: true },
      { pid: 'bad', bundleId: 'x', name: 'Bad' },
      { pid: 102, bundleId: 'com.apple.Terminal', name: '<script>Terminal</script>', active: false },
    ],
  });
  assert.deepEqual(apps, [
    { pid: 1, bundleId: 'com.apple.Finder', name: 'Finder', active: false },
    { pid: 101, bundleId: 'com.apple.Safari', name: 'Safari 浏览器', active: true },
    { pid: 102, bundleId: 'com.apple.Terminal', name: '<script>Terminal</script>', active: false },
  ]);
});

test('modifier controller supports single-tap once, double-tap lock, and auto-consume', () => {
  const mods = createModifierController();
  assert.deepEqual(REMOTE_MODIFIERS, ['cmd', 'opt', 'ctrl', 'shift']);

  // Single tap -> once -> auto-consumed.
  assert.equal(mods.getMode(), '');
  assert.equal(mods.tap('cmd', 1000), 'once');
  assert.equal(mods.getMode(), 'once');
  assert.deepEqual(mods.getActiveModifiers(), ['cmd']);
  assert.equal(mods.consumeOnce(), true);
  assert.equal(mods.getMode(), '');
  assert.deepEqual(mods.getActiveModifiers(), []);

  // Slow second tap (> doubleTapMs) -> cancels back to off.
  assert.equal(mods.tap('opt', 2000), 'once');
  assert.equal(mods.tap('opt', 2000 + MODIFIER_DOUBLE_TAP_MS + 50), 'off');
  assert.deepEqual(mods.getActiveModifiers(), []);

  // Double tap within window -> locked -> survives consumeOnce -> third tap clears.
  assert.equal(mods.tap('shift', 3000), 'once');
  assert.equal(mods.getMode(), 'once');
  assert.equal(mods.tap('shift', 3150), 'locked');
  assert.equal(mods.getMode(), 'locked');
  assert.equal(mods.tap('ctrl', 3200), 'once');
  assert.equal(mods.getMode(), 'locked');
  assert.deepEqual(mods.getActiveModifiers(), ['ctrl', 'shift']);
  mods.consumeOnce();
  assert.equal(mods.getMode(), 'locked');
  assert.deepEqual(mods.getActiveModifiers(), ['shift']);
  assert.equal(mods.tap('shift', 4000), 'off');
  assert.equal(mods.getMode(), '');
  assert.deepEqual(mods.getActiveModifiers(), []);

  // Authoritative reconciliation against desktop modifiers-state.
  mods.tap('cmd', 5000);
  assert.equal(mods.reconcile(['cmd']), false);
  assert.deepEqual(mods.getStates(), { cmd: 'once', opt: 'off', ctrl: 'off', shift: 'off' });

  // Desktop holds extra modifier -> added as locked while preserving local once.
  assert.equal(mods.reconcile(['cmd', 'opt', 'invalid']), true);
  assert.deepEqual(mods.getStates(), { cmd: 'once', opt: 'locked', ctrl: 'off', shift: 'off' });

  // Desktop releases all (permission denied / watchdog / app-switch) -> clears UI immediately.
  assert.equal(mods.reconcile([]), true);
  assert.deepEqual(mods.getActiveModifiers(), []);
  assert.equal(mods.reconcile([]), false);

  // Restore preserves exact once/locked snapshot on send-failure rollback.
  mods.tap('cmd', 6000);
  mods.tap('shift', 6100);
  mods.tap('shift', 6200);
  const snap = mods.getStates();
  mods.clearAll();
  mods.restore(snap);
  assert.deepEqual(mods.getStates(), { cmd: 'once', opt: 'off', ctrl: 'off', shift: 'locked' });
});

test('virtual keyboard handles IME composition, modifier+ANSI combos, and keydown navigation', () => {
  const sent = [];
  const mods = createModifierController();
  const kbd = createVirtualKeyboardController({
    modifiers: mods,
    onSend: msg => sent.push(msg),
  });

  // IME composition ignores intermediate input events and commits Chinese text on compositionend.
  kbd.handleCompositionStart();
  assert.equal(kbd.isComposing(), true);
  assert.deepEqual(kbd.handleInput({ data: 'n', inputType: 'insertCompositionText' }), {
    clearInput: false,
    sent: false,
  });
  assert.deepEqual(kbd.handleKeyDown({ key: 'Enter' }), {
    preventDefault: false,
    clearInput: false,
    sent: false,
  });
  assert.equal(sent.length, 0);

  kbd.handleCompositionEnd('你好世界');
  assert.equal(kbd.isComposing(), false);
  assert.deepEqual(sent, [{ type: 'text', text: '你好世界' }]);

  // Armed modifier + single ANSI char turns into key+modifiers and consumes once-modifier.
  sent.length = 0;
  mods.tap('cmd', 100);
  kbd.handleInput({ data: 'c', inputType: 'insertText' });
  assert.deepEqual(sent, [{ type: 'key', key: 'c', modifiers: ['cmd'] }]);
  assert.deepEqual(mods.getActiveModifiers(), []);

  // Without modifier, plain text goes as text.
  sent.length = 0;
  kbd.handleInput({ data: 'A', inputType: 'insertText' });
  assert.deepEqual(sent, [{ type: 'text', text: 'A' }]);

  // Locked modifier persists across keydown and regular input.
  sent.length = 0;
  mods.tap('shift', 200);
  mods.tap('shift', 300);
  const kd = kbd.handleKeyDown({ key: 'Tab' }, 350);
  assert.equal(kd.preventDefault, true);
  kbd.handleInput({ data: 'k', inputType: 'insertText' }, 400);
  assert.deepEqual(sent, [
    { type: 'key', key: 'tab', modifiers: ['shift'] },
    { type: 'key', key: 'k', modifiers: ['shift'] },
  ]);
  assert.deepEqual(mods.getActiveModifiers(), ['shift']);

  // Backspace via keydown followed immediately by synthetic beforeinput/input does not double-fire.
  sent.length = 0;
  mods.clearAll();
  kbd.handleKeyDown({ key: 'Backspace' }, 500);
  kbd.handleInput({ inputType: 'deleteContentBackward' }, 505);
  assert.deepEqual(sent, [{ type: 'key', key: 'backspace', modifiers: [] }]);

  // Android soft keyboard deleteContentBackward without keydown still sends backspace.
  sent.length = 0;
  kbd.handleInput({ inputType: 'deleteContentBackward' }, 700);
  assert.deepEqual(sent, [{ type: 'key', key: 'backspace', modifiers: [] }]);
});

test('virtual keyboard deduplicates post-compositionend insertFromComposition and insertText events', () => {
  const sent = [];
  const kbd = createVirtualKeyboardController({
    onSend: msg => sent.push(msg),
  });

  // 1. iOS Safari/Chrome: compositionend('中文') followed by input(insertFromComposition).
  kbd.handleCompositionStart();
  assert.deepEqual(kbd.handleInput({ data: 'zhongwen', inputType: 'insertCompositionText' }, 1000), {
    clearInput: false,
    sent: false,
  });
  assert.deepEqual(kbd.handleCompositionEnd('中文', 1020), { clearInput: true, sent: true });
  assert.deepEqual(kbd.handleInput({ data: '中文', inputType: 'insertFromComposition' }, 1025), {
    clearInput: true,
    sent: false,
  });
  assert.deepEqual(sent, [{ type: 'text', text: '中文' }]);

  // 2. compositionend('你好') followed immediately by insertText('你好') within dedup window.
  sent.length = 0;
  kbd.handleCompositionStart();
  assert.deepEqual(kbd.handleCompositionEnd('你好', 2000), { clearInput: true, sent: true });
  assert.deepEqual(kbd.handleInput({ data: '你好', inputType: 'insertText' }, 2040), {
    clearInput: true,
    sent: false,
  });
  assert.deepEqual(sent, [{ type: 'text', text: '你好' }]);

  // 3. Same text via insertText after dedup window (> 80ms) is sent normally.
  sent.length = 0;
  assert.deepEqual(
    kbd.handleInput({ data: '你好', inputType: 'insertText' }, 2000 + COMPOSITION_DEDUP_MS + 10),
    { clearInput: true, sent: true },
  );
  assert.deepEqual(sent, [{ type: 'text', text: '你好' }]);

  // 4. Different text immediately after compositionend is not suppressed.
  sent.length = 0;
  kbd.handleCompositionStart();
  kbd.handleCompositionEnd('你好', 3000);
  kbd.handleInput({ data: '世界', inputType: 'insertText' }, 3010);
  assert.deepEqual(sent, [
    { type: 'text', text: '你好' },
    { type: 'text', text: '世界' },
  ]);
});

test('dictation controls and caption canSkipPolish integrate across phases', () => {
  assert.deepEqual(deriveDictationControls({ captionPhase: 'idle', canSkipPolish: false }), {
    primary: { label: '语音输入', action: 'start', tone: 'idle', disabled: false },
    showCancel: false,
    showCaptionSkipPolish: false,
  });
  assert.deepEqual(deriveDictationControls({ captionPhase: 'listening', canSkipPolish: false }), {
    primary: { label: '停止', action: 'stop', tone: 'recording', disabled: false },
    showCancel: true,
    showCaptionSkipPolish: false,
  });
  assert.deepEqual(deriveDictationControls({ captionPhase: 'transcribing', canSkipPolish: false }), {
    primary: { label: '转写中…', action: null, tone: 'busy', disabled: true },
    showCancel: true,
    showCaptionSkipPolish: false,
  });
  assert.deepEqual(deriveDictationControls({ captionPhase: 'polishing', canSkipPolish: false }), {
    primary: { label: '润色中…', action: null, tone: 'busy', disabled: true },
    showCancel: true,
    showCaptionSkipPolish: false,
  });
  assert.deepEqual(deriveDictationControls({ captionPhase: 'polishing' }), {
    primary: { label: '跳过润色', action: 'skip-polish', tone: 'ai', disabled: false },
    showCancel: true,
    showCaptionSkipPolish: true,
  });
  assert.deepEqual(deriveDictationControls({ captionPhase: 'polishing', canSkipPolish: true }), {
    primary: { label: '跳过润色', action: 'skip-polish', tone: 'ai', disabled: false },
    showCancel: true,
    showCaptionSkipPolish: true,
  });
  assert.deepEqual(deriveDictationControls({ captionPhase: 'transcribing', canSkipPolish: true }), {
    primary: { label: '转写中…', action: null, tone: 'busy', disabled: true },
    showCancel: true,
    showCaptionSkipPolish: true,
  });

  const parsed = parseCaptionMessage({
    type: 'caption',
    phase: 'transcribing',
    partialText: '测试',
    canSkipPolish: true,
  });
  assert.equal(parsed.canSkipPolish, true);

  const ctrl = createCaptionController();
  const vm = ctrl.applyMessage(
    { type: 'caption', phase: 'transcribing', partialText: '测试', canSkipPolish: true },
    { now: 1000, connected: true, pageVisible: true, oledActive: false },
  );
  assert.equal(vm.canSkipPolish, true);

  const vmBlocked = ctrl.applyMessage(
    { type: 'caption', phase: 'polishing', partialText: '测试', canSkipPolish: false },
    { now: 1200, connected: true, pageVisible: true, oledActive: false },
  );
  assert.equal(vmBlocked.canSkipPolish, false);
});

test('dictation click guard blocks unmute when remote is disabled or control channel is not open', () => {
  const disabled = evaluateDictationClick({
    action: 'start',
    remoteEnabled: false,
    controlReady: true,
    muted: true,
  });
  assert.equal(disabled.allowed, false);
  assert.equal(disabled.shouldUnmute, false);
  assert.equal(disabled.message, null);
  assert.ok(disabled.notice.length > 0);

  const errDisabled = evaluateDictationClick({
    action: 'start',
    remoteEnabled: true,
    remoteErrorCode: 'disabled',
    controlReady: true,
    muted: true,
  });
  assert.equal(errDisabled.allowed, false);
  assert.equal(errDisabled.shouldUnmute, false);
  assert.equal(errDisabled.message, null);

  const notReady = evaluateDictationClick({
    action: 'start',
    remoteEnabled: true,
    controlReady: false,
    muted: true,
  });
  assert.equal(notReady.allowed, false);
  assert.equal(notReady.shouldUnmute, false);
  assert.equal(notReady.message, null);
  assert.ok(notReady.notice.length > 0);

  const ready = evaluateDictationClick({
    action: 'start',
    remoteEnabled: true,
    controlReady: true,
    muted: true,
  });
  assert.deepEqual(ready, {
    allowed: true,
    shouldUnmute: true,
    message: { type: 'dictation', action: 'start' },
    notice: '',
  });
});

test('isPeerHealthy flags closed or broken input channel even while pcm remains open', () => {
  assert.equal(isPeerHealthy(null), false);
  assert.equal(isPeerHealthy({
    pc: { connectionState: 'connected' },
    pcm: { readyState: 'open' },
    input: { readyState: 'open' },
    inputBroken: false,
  }), true);
  assert.equal(isPeerHealthy({
    pc: { connectionState: 'connected' },
    pcm: { readyState: 'open' },
    input: { readyState: 'closed' },
    inputBroken: false,
  }), false);
  assert.equal(isPeerHealthy({
    pc: { connectionState: 'connected' },
    pcm: { readyState: 'open' },
    input: { readyState: 'open' },
    inputBroken: true,
  }), false);
});

test('remote modules and app wiring preserve CSP safety and WebRTC input channel contract', () => {
  const app = readFileSync(new URL('../public/app.js', import.meta.url), 'utf8');
  const trackpadSrc = readFileSync(new URL('../public/trackpad.js', import.meta.url), 'utf8');
  const remoteSrc = readFileSync(new URL('../public/remote.js', import.meta.url), 'utf8');
  const html = readFileSync(new URL('../public/mic.html', import.meta.url), 'utf8');
  const css = readFileSync(new URL('../public/style.css', import.meta.url), 'utf8');

  for (const [name, src] of [['app.js', app], ['trackpad.js', trackpadSrc], ['remote.js', remoteSrc], ['mic.html', html], ['style.css', css]]) {
    assert.doesNotMatch(src, /\.style\.|\bstyle\s*=/i, `${name} must not use inline styling`);
    assert.doesNotMatch(src, /\b(?:inner|outer|insertAdjacent)HTML\b/i, `${name} must never inject HTML strings`);
  }

  assert.match(app, /pc\.createDataChannel\('input',\s*\{\s*ordered:\s*false,\s*maxRetransmits:\s*0\s*\}\)/);
  assert.match(app, /noteRemoteActivity/);
  assert.match(app, /forceReleaseDrag/);
  assert.match(app, /evaluateDictationClick/);
  assert.match(app, /input\.onclose[\s\S]*?retryPeer/);
  assert.match(app, /composing \|\| event\.isComposing \|\| event\.keyCode === 229/);
  assert.match(css, /touch-action:\s*none/);
  assert.match(css, /100dvh/);
  assert.match(css, /overscroll-behavior:\s*none/);
  assert.match(html, /id="trackpad"/);
  assert.match(html, /id="settings-drawer"/);
  assert.match(html, /id="composer-card"/);
  assert.match(html, /id="kbd-toolbar"/);
});

test('remote Cmd+Tab app-switch builders, state parser, keepalive, step coalescing, commit flush, cancel, and fallback', context => {
  context.mock.timers.enable({ apis: ['setTimeout', 'setInterval'] });

  // Strict schema validation on app-switch messages
  assert.deepEqual(buildAppSwitchMessage({ id: 1, seq: 1, action: 'begin' }), {
    type: 'app-switch',
    id: 1,
    seq: 1,
    action: 'begin',
  });
  assert.deepEqual(buildAppSwitchMessage({ id: 1, seq: 2, action: 'step', delta: -2 }), {
    type: 'app-switch',
    id: 1,
    seq: 2,
    action: 'step',
    delta: -2,
  });
  assert.equal(buildAppSwitchMessage({ id: 0, seq: 1, action: 'begin' }), null);
  assert.equal(buildAppSwitchMessage({ id: 1, seq: 0, action: 'begin' }), null);
  assert.equal(buildAppSwitchMessage({ id: 1, seq: 0xFFFFFFFF + 1, action: 'begin' }), null);
  assert.equal(buildAppSwitchMessage({ id: 1, seq: 2, action: 'step', delta: 0 }), null);
  assert.equal(buildAppSwitchMessage({ id: 1, seq: 2, action: 'step', delta: APP_SWITCH_MAX_DELTA + 1 }), null);
  assert.equal(buildAppSwitchMessage({ id: 1, seq: 2, action: 'unknown' }), null);

  // Server app-switch-state parser (byte-exact match with Go appSwitchStateMessage: type/id/state/reason)
  assert.deepEqual(parseAppSwitchStateMessage({ type: 'app-switch-state', id: 7, state: 'started' }), {
    type: 'app-switch-state',
    id: 7,
    state: 'started',
  });
  assert.deepEqual(parseAppSwitchStateMessage({ type: 'app-switch-state', id: 7, state: 'ended', reason: 'committed' }), {
    type: 'app-switch-state',
    id: 7,
    state: 'ended',
    reason: 'committed',
  });
  assert.deepEqual(parseAppSwitchStateMessage({ type: 'app-switch-state', id: 7, state: 'error', reason: 'permission_required' }), {
    type: 'app-switch-state',
    id: 7,
    state: 'error',
    reason: 'permission_required',
  });
  assert.equal(parseAppSwitchStateMessage({ type: 'app-switch-state', id: 0, state: 'started' }), null);
  assert.equal(parseAppSwitchStateMessage({ type: 'app-switch-state', id: '7', state: 'started' }), null);
  assert.equal(parseAppSwitchStateMessage({ type: 'app-switch-state', id: 7, state: 'invalid' }), null);

  // Fallback when system appSwitcher capability is false
  const sent = [];
  let systemEnabled = false;
  const errors = [];
  const snapshots = [];
  const ctrl = createRemoteAppSwitchController({
    sendControl: msg => { sent.push(msg); return true; },
    isSystemEnabled: () => systemEnabled,
    onStateChange: snap => snapshots.push(snap),
    onServerError: err => errors.push(err),
  });
  assert.deepEqual(ctrl.begin(), { started: false, mode: 'fallback', id: 0 });
  assert.deepEqual(sent, []);

  // System mode: begin -> 250ms keepalive -> coalesced steps -> flush before commit
  systemEnabled = true;
  assert.deepEqual(ctrl.begin(), { started: true, mode: 'system', id: 1 });
  assert.deepEqual(sent, [{ type: 'app-switch', id: 1, seq: 1, action: 'begin' }]);
  assert.equal(ctrl.handleStateMessage({ type: 'app-switch-state', id: 1, state: 'started' }), true);
  assert.equal(ctrl.getSnapshot().serverState, 'started');

  // 250ms keepalive fires while holding still
  context.mock.timers.tick(APP_SWITCH_KEEPALIVE_MS);
  assert.deepEqual(sent.at(-1), { type: 'app-switch', id: 1, seq: 2, action: 'keepalive' });

  // Rapid horizontal steps within coalesce window merge into one step message
  ctrl.step(1);
  ctrl.step(1);
  context.mock.timers.tick(30);
  assert.deepEqual(sent.at(-1), { type: 'app-switch', id: 1, seq: 3, action: 'step', delta: 2 });

  // Pending step right before release is flushed BEFORE commit
  ctrl.step(-1);
  assert.equal(ctrl.commit(), true);
  assert.deepEqual(sent.slice(-2), [
    { type: 'app-switch', id: 1, seq: 4, action: 'step', delta: -1 },
    { type: 'app-switch', id: 1, seq: 5, action: 'commit' },
  ]);
  assert.equal(ctrl.isActive(), false);
  // Keepalive stops after commit
  const countAfterCommit = sent.length;
  context.mock.timers.tick(APP_SWITCH_KEEPALIVE_MS * 3);
  assert.equal(sent.length, countAfterCommit);

  // Second gesture increments monotonic u32 id; cancel stops keepalive & drops un-sent step
  sent.length = 0;
  assert.deepEqual(ctrl.begin(), { started: true, mode: 'system', id: 2 });
  ctrl.step(1);
  ctrl.setCancelArmed(true);
  assert.equal(ctrl.getSnapshot().cancelArmed, true);
  assert.equal(ctrl.cancel({ send: true }), true);
  assert.deepEqual(sent, [
    { type: 'app-switch', id: 2, seq: 1, action: 'begin' },
    { type: 'app-switch', id: 2, seq: 2, action: 'cancel' },
  ]);
  context.mock.timers.tick(APP_SWITCH_KEEPALIVE_MS * 3);
  assert.equal(sent.length, 2);

  // Server error stops keepalive and triggers onServerError; stale ids are ignored
  sent.length = 0;
  assert.deepEqual(ctrl.begin(), { started: true, mode: 'system', id: 3 });
  assert.equal(ctrl.handleStateMessage({ type: 'app-switch-state', id: 2, state: 'error', reason: 'stale' }), false);
  assert.equal(ctrl.isActive(), true);
  assert.equal(ctrl.handleStateMessage({ type: 'app-switch-state', id: 3, state: 'error', reason: 'busy' }), true);
  assert.equal(ctrl.isActive(), false);
  assert.equal(errors.length, 1);
  assert.equal(errors[0].reason, 'busy');
  context.mock.timers.tick(APP_SWITCH_KEEPALIVE_MS * 3);
  assert.equal(sent.length, 1);

  // Server ended stops keepalive cleanly without firing onServerError
  sent.length = 0;
  assert.deepEqual(ctrl.begin(), { started: true, mode: 'system', id: 4 });
  assert.equal(ctrl.handleStateMessage({ type: 'app-switch-state', id: 4, state: 'ended', reason: 'timeout' }), true);
  assert.equal(ctrl.isActive(), false);
  assert.equal(errors.length, 1);

  // Channel reset stops keepalive and resets monotonic id back to 1
  assert.deepEqual(ctrl.begin(), { started: true, mode: 'system', id: 5 });
  ctrl.resetChannel();
  assert.equal(ctrl.isActive(), false);
  assert.deepEqual(ctrl.begin(), { started: true, mode: 'system', id: 1 });
  ctrl.cancel({ send: false });
});
