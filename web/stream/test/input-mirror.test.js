import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import {
  INPUT_MIRROR_DEFAULT_DEBOUNCE_MS,
  INPUT_MIRROR_MAX_TEXT_LEN,
  INPUT_MIRROR_SECURE_NOTICE,
  buildInputMirrorEdit,
  buildInputMirrorRequest,
  clampInputSelection,
  createInputMirrorController,
  parseInputMirrorState,
} from '../public/input-mirror.js';

function createFakeClock(start = 1000) {
  let current = start;
  let nextId = 1;
  const timers = new Map();
  return {
    now: () => current,
    scheduleTimer(fn, ms) {
      const id = nextId++;
      timers.set(id, { fn, due: current + ms });
      return id;
    },
    clearTimer(id) {
      timers.delete(id);
    },
    advance(ms) {
      current += ms;
      for (const [id, entry] of [...timers.entries()]) {
        if (entry.due <= current) {
          timers.delete(id);
          entry.fn();
        }
      }
    },
    pendingCount() {
      return timers.size;
    },
  };
}

test('parseInputMirrorState validates bounds, enforces 0 <= selStart <= selEnd <= len, and redacts secure fields', () => {
  assert.equal(parseInputMirrorState(null), null);
  assert.equal(parseInputMirrorState({ type: 'other' }), null);

  // Clamps out-of-range and inverted selections strictly into [0, len].
  const clamped = parseInputMirrorState({
    type: 'input-mirror-state',
    active: true,
    editable: true,
    secure: false,
    text: 'hello\u0000',
    selStart: 100,
    selEnd: 2,
    appName: '  Notes\u202E  ',
    bundleId: 'com.apple.Notes',
    truncated: false,
    revision: 7,
  });
  assert.deepEqual(clamped, {
    type: 'input-mirror-state',
    active: true,
    editable: true,
    secure: false,
    text: 'hello',
    selStart: 5,
    selEnd: 5,
    appName: 'Notes',
    bundleId: 'com.apple.Notes',
    truncated: false,
    revision: 7,
  });

  const negBounds = clampInputSelection(-10, -5, 4);
  assert.deepEqual(negBounds, { selStart: 0, selEnd: 0 });
  const invBounds = clampInputSelection(3, 1, 5);
  assert.deepEqual(invBounds, { selStart: 3, selEnd: 3 });

  // Password field NEVER leaks plaintext even if host sent non-empty text.
  const secureState = parseInputMirrorState({
    type: 'input-mirror-state',
    active: true,
    editable: true,
    secure: true,
    text: 'SuperSecretPassword!',
    selStart: 4,
    selEnd: 12,
    appName: '1Password',
    bundleId: 'com.1password.1password',
    revision: 3,
  });
  assert.equal(secureState.secure, true);
  assert.equal(secureState.text, '');
  assert.equal(secureState.selStart, 0);
  assert.equal(secureState.selEnd, 0);

  // Oversized text is truncated safely and flagged.
  const huge = parseInputMirrorState({
    type: 'input-mirror-state',
    active: true,
    editable: true,
    text: 'a'.repeat(INPUT_MIRROR_MAX_TEXT_LEN + 50),
    selStart: INPUT_MIRROR_MAX_TEXT_LEN + 50,
    selEnd: INPUT_MIRROR_MAX_TEXT_LEN + 50,
    bundleId: 'bad/<script>',
    revision: -3,
  });
  assert.equal(huge.text.length, INPUT_MIRROR_MAX_TEXT_LEN);
  assert.equal(huge.selStart, INPUT_MIRROR_MAX_TEXT_LEN);
  assert.equal(huge.selEnd, INPUT_MIRROR_MAX_TEXT_LEN);
  assert.equal(huge.truncated, true);
  assert.equal(huge.bundleId, '');
  assert.equal(huge.revision, 0);
});

test('buildInputMirrorEdit and buildInputMirrorRequest build clean clamped payloads', () => {
  assert.deepEqual(buildInputMirrorRequest(), { type: 'input-mirror-request' });
  assert.deepEqual(
    buildInputMirrorEdit({ text: 'abc\u0000d', selStart: 1, selEnd: 99, baseRev: 4 }),
    { type: 'input-mirror-edit', text: 'abcd', selStart: 1, selEnd: 4, baseRev: 4 },
  );
  assert.equal(buildInputMirrorEdit({ text: 123, baseRev: 0 }), null);
  assert.equal(buildInputMirrorEdit({ text: 'ok', baseRev: -1 }), null);
  assert.equal(buildInputMirrorEdit({ text: 'ok', baseRev: true }), null);
});

test('createInputMirrorController debounces edits & selection changes and suppresses stale echo jitter', () => {
  const clock = createFakeClock();
  const sent = [];
  const ctrl = createInputMirrorController({
    onSendEdit(msg) {
      sent.push(msg);
      return true;
    },
    debounceMs: INPUT_MIRROR_DEFAULT_DEBOUNCE_MS,
    now: clock.now,
    scheduleTimer: clock.scheduleTimer,
    clearTimer: clock.clearTimer,
  });

  // Initial state is seamless fallback to composer.
  assert.equal(ctrl.getState().mode, 'fallback');
  assert.equal(ctrl.getState().fallbackToComposer, true);

  // Desktop focuses an editable field.
  ctrl.applyRemoteState({
    type: 'input-mirror-state',
    active: true,
    editable: true,
    secure: false,
    text: 'hello',
    selStart: 5,
    selEnd: 5,
    appName: 'Safari',
    bundleId: 'com.apple.Safari',
    revision: 1,
  });
  assert.equal(ctrl.getState().mode, 'mirror');
  assert.equal(ctrl.getState().fallbackToComposer, false);

  // Rapid local typing debounces to a single wire edit.
  ctrl.handleLocalInput({ value: 'hello ', selectionStart: 6, selectionEnd: 6 });
  clock.advance(40);
  assert.equal(sent.length, 0);
  // Desktop snapshot arriving mid-typing must NOT clobber local draft.
  ctrl.applyRemoteState({
    type: 'input-mirror-state',
    active: true,
    editable: true,
    text: 'hello',
    selStart: 5,
    selEnd: 5,
    bundleId: 'com.apple.Safari',
    revision: 1,
  });
  assert.equal(ctrl.getState().text, 'hello ');
  assert.equal(ctrl.getState().hasPendingRemote, true);

  ctrl.handleLocalInput({ value: 'hello world', selectionStart: 11, selectionEnd: 11 });
  clock.advance(INPUT_MIRROR_DEFAULT_DEBOUNCE_MS);
  assert.equal(sent.length, 1);
  assert.deepEqual(sent[0], {
    type: 'input-mirror-edit',
    text: 'hello world',
    selStart: 11,
    selEnd: 11,
    baseRev: 1,
  });

  // Stale desktop snapshot with baseRev <= 1 arriving right after send is suppressed (anti-echo).
  clock.advance(50);
  ctrl.applyRemoteState({
    type: 'input-mirror-state',
    active: true,
    editable: true,
    text: 'hello',
    selStart: 5,
    selEnd: 5,
    bundleId: 'com.apple.Safari',
    revision: 1,
  });
  assert.equal(ctrl.getState().text, 'hello world');
  assert.equal(ctrl.getState().dirty, true);

  // Desktop acknowledges with matching text & rev 2 -> clears dirty cleanly.
  ctrl.applyRemoteState({
    type: 'input-mirror-state',
    active: true,
    editable: true,
    text: 'hello world',
    selStart: 11,
    selEnd: 11,
    bundleId: 'com.apple.Safari',
    revision: 2,
  });
  assert.equal(ctrl.getState().dirty, false);
  assert.equal(ctrl.getState().revision, 2);

  // Selection-only sync debounces back to desktop with clamped range.
  assert.equal(ctrl.handleSelectionChange(0, 5), true);
  assert.equal(ctrl.handleSelectionChange(0, 5), false); // no-op when unchanged
  clock.advance(INPUT_MIRROR_DEFAULT_DEBOUNCE_MS);
  assert.equal(sent.length, 2);
  assert.deepEqual(sent[1], {
    type: 'input-mirror-edit',
    text: 'hello world',
    selStart: 0,
    selEnd: 5,
    baseRev: 2,
  });
});

test('createInputMirrorController protects IME composition and reconciles after composition ends', () => {
  const clock = createFakeClock();
  const sent = [];
  const ctrl = createInputMirrorController({
    onSendEdit: msg => { sent.push(msg); return true; },
    debounceMs: 90,
    now: clock.now,
    scheduleTimer: clock.scheduleTimer,
    clearTimer: clock.clearTimer,
  });

  ctrl.applyRemoteState({
    type: 'input-mirror-state',
    active: true,
    editable: true,
    text: '前缀',
    selStart: 2,
    selEnd: 2,
    bundleId: 'com.apple.Notes',
    revision: 3,
  });

  // Start IME composition: intermediate pinyin must not be sent or overwritten by remote snapshots.
  ctrl.handleCompositionStart();
  ctrl.handleLocalInput({ text: "前缀ni'hao", selStart: 8, selEnd: 8, isComposing: true });
  clock.advance(200);
  assert.equal(sent.length, 0);

  // Remote snapshot arrives during IME composition -> queued, does not overwrite local draft.
  ctrl.applyRemoteState({
    type: 'input-mirror-state',
    active: true,
    editable: true,
    text: '前缀（桌面已更新）',
    selStart: 9,
    selEnd: 9,
    bundleId: 'com.apple.Notes',
    revision: 4,
  });
  assert.equal(ctrl.getState().composing, true);
  assert.equal(ctrl.getState().text, "前缀ni'hao");
  assert.equal(ctrl.getState().hasPendingRemote, true);

  // Case 1: User commits Chinese text -> local edit wins and syncs with latest revision.
  ctrl.handleCompositionEnd({ text: '前缀你好', selStart: 4, selEnd: 4 });
  assert.equal(ctrl.getState().composing, false);
  clock.advance(90);
  assert.equal(sent.length, 1);
  assert.deepEqual(sent[0], {
    type: 'input-mirror-edit',
    text: '前缀你好',
    selStart: 4,
    selEnd: 4,
    baseRev: 4,
  });

  // Case 2: User starts composition, remote updates, then user cancels composition (text unchanged) -> reconciles to queued remote snapshot.
  ctrl.applyRemoteState({
    type: 'input-mirror-state',
    active: true,
    editable: true,
    text: '原文本',
    selStart: 3,
    selEnd: 3,
    bundleId: 'com.apple.Notes',
    revision: 5,
  });
  ctrl.handleCompositionStart();
  ctrl.applyRemoteState({
    type: 'input-mirror-state',
    active: true,
    editable: true,
    text: '桌面最新文本',
    selStart: 6,
    selEnd: 6,
    bundleId: 'com.apple.Notes',
    revision: 6,
  });
  ctrl.handleCompositionEnd({ text: '原文本', selStart: 3, selEnd: 3 });
  assert.equal(ctrl.getState().text, '桌面最新文本');
  assert.equal(ctrl.getState().revision, 6);
  assert.equal(ctrl.getState().hasPendingRemote, false);
});

test('createInputMirrorController enforces password security and seamless fallback for non-mirrorable apps (Terminal)', () => {
  const sent = [];
  const ctrl = createInputMirrorController({
    onSendEdit: msg => { sent.push(msg); return true; },
  });

  // Switch to password field -> wipes plaintext, exposes security notice, blocks local edits.
  ctrl.applyRemoteState({
    type: 'input-mirror-state',
    active: true,
    editable: true,
    secure: true,
    text: 'top-secret',
    selStart: 0,
    selEnd: 10,
    appName: 'Safari',
    bundleId: 'com.apple.Safari',
    revision: 1,
  });
  let st = ctrl.getState();
  assert.equal(st.mode, 'secure');
  assert.equal(st.secure, true);
  assert.equal(st.text, '');
  assert.equal(st.secureNotice, INPUT_MIRROR_SECURE_NOTICE);
  assert.equal(st.fallbackToComposer, false);
  assert.equal(ctrl.handleLocalInput({ text: 'abc', selStart: 3, selEnd: 3 }), false);
  assert.equal(ctrl.handleSelectionChange(0, 1), false);
  assert.equal(sent.length, 0);

  // Switch to Terminal (active: false) -> seamless fallback flag enabled.
  ctrl.applyRemoteState({
    type: 'input-mirror-state',
    active: false,
    editable: false,
    secure: false,
    appName: 'Terminal',
    bundleId: 'com.apple.Terminal',
    revision: 0,
  });
  st = ctrl.getState();
  assert.equal(st.mode, 'fallback');
  assert.equal(st.fallbackToComposer, true);
  assert.equal(st.appName, 'Terminal');
  assert.equal(st.secureNotice, '');

  // Disconnect resets cleanly to fallback.
  ctrl.handleDisconnect();
  st = ctrl.getState();
  assert.equal(st.mode, 'fallback');
  assert.equal(st.active, false);
  assert.equal(st.appName, '');
});

test('input-mirror.js strictly complies with CSP (no innerHTML or inline style mutation)', async () => {
  const src = await readFile(new URL('../public/input-mirror.js', import.meta.url), 'utf8');
  assert.equal(/innerHTML|outerHTML|insertAdjacentHTML|\.style\.|setAttribute\(\s*['"]style['"]/.test(src), false);
});
