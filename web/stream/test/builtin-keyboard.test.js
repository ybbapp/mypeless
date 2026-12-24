import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import {
  BUILTIN_KEYBOARD_LAYOUTS,
  PREFER_SYSTEM_KEYBOARD_KEY,
  compoundPunctuation,
  createBuiltinKeyboardController,
  readPreferSystemKeyboardPref,
  writePreferSystemKeyboardPref,
} from '../public/builtin-keyboard.js';
import { createModifierController } from '../public/remote.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));

test('preferSystemKeyboard preference defaults to false (built-in prioritized) and persists', () => {
  const store = new Map();
  const storage = {
    getItem: key => (store.has(key) ? store.get(key) : null),
    setItem: (key, val) => store.set(key, String(val)),
  };
  assert.equal(readPreferSystemKeyboardPref(storage), false);
  writePreferSystemKeyboardPref(storage, true);
  assert.equal(store.get(PREFER_SYSTEM_KEYBOARD_KEY), '1');
  assert.equal(readPreferSystemKeyboardPref(storage), true);
  writePreferSystemKeyboardPref(storage, false);
  assert.equal(readPreferSystemKeyboardPref(storage), false);
});

test('built-in keyboard controller: Chinese Pinyin composing, desktop candidate decode, compound punctuation, and cursor trackpad', () => {
  const modifiers = createModifierController();
  const keys = [];
  const texts = [];
  const decodeReqs = [];
  const cursorMoves = [];
  let switchedSystem = 0;

  const ctrl = createBuiltinKeyboardController({
    modifiers,
    isMirrorEditing: () => false,
    onSendKey: (key, mods) => {
      keys.push({ key, mods: [...mods] });
      return true;
    },
    onSendText: text => {
      texts.push(text);
      return true;
    },
    onMoveCursor: delta => cursorMoves.push(delta),
    onRequestDecode: req => decodeReqs.push(req),
    onSwitchSystem: () => {
      switchedSystem += 1;
    },
  });

  // Defaults to Chinese mode: typing 'n', 'i' enters Pinyin composing and requests Mac decode
  assert.equal(ctrl.getState().chinese, true);
  ctrl.pressKey('n', 100);
  ctrl.pressKey('i', 120);
  assert.equal(ctrl.getState().composing, true);
  assert.equal(ctrl.getState().raw, 'ni');
  assert.equal(decodeReqs.at(-1).mode, 'zh');
  assert.equal(decodeReqs.at(-1).raw, 'ni');

  // Receive candidates from Mac and pick via Space (picks top candidate)
  ctrl.receiveCandidates({
    gen: decodeReqs.at(-1).gen,
    mode: 'zh',
    available: true,
    candidates: [
      { text: '你', consumed: 2, last: '你' },
      { text: '泥', consumed: 2, last: '泥' },
    ],
  });
  ctrl.pressKey({ kind: 'space' }, 200);
  assert.deepEqual(texts, ['你']);
  assert.equal(ctrl.getState().composing, false);
  // Triggers next-word association decode
  assert.equal(decodeReqs.at(-1).mode, 'assoc');
  assert.equal(decodeReqs.at(-1).prev, '你');

  // Compound punctuation: tap -> '，', swipe up -> '。'
  ctrl.pressKey({ kind: 'compound' }, 250, { swipedUp: false });
  ctrl.pressKey({ kind: 'compound' }, 280, { swipedUp: true });
  assert.deepEqual(texts, ['你', '，', '。']);
  assert.equal(compoundPunctuation(true, false), '，');
  assert.equal(compoundPunctuation(true, true), '。');
  assert.equal(compoundPunctuation(false, false), ',');
  assert.equal(compoundPunctuation(false, true), '.');

  // Spacebar cursor trackpad glide
  ctrl.setTrackpadActive(true);
  assert.equal(ctrl.getState().trackpadActive, true);
  ctrl.moveCursor(-2);
  ctrl.setTrackpadActive(false);
  assert.deepEqual(cursorMoves, [-2]);

  // Switch to English mode: shift once, caps lock, double-space-to-period, English completion
  ctrl.pressKey({ kind: 'lang' }, 300);
  assert.equal(ctrl.getState().chinese, false);
  ctrl.pressKey('h', 320);
  ctrl.pressKey('e', 340);
  assert.equal(decodeReqs.at(-1).mode, 'en');
  assert.equal(decodeReqs.at(-1).raw, 'he');
  ctrl.receiveCandidates({
    gen: decodeReqs.at(-1).gen,
    mode: 'en',
    available: true,
    candidates: [{ text: 'hello', consumed: 2, last: 'hello' }],
  });
  ctrl.pickCandidate(0);
  assert.equal(texts.at(-1), 'hello ');

  // Single shift -> uppercase once, double-tap -> caps lock
  ctrl.pressKey({ kind: 'shift' }, 400);
  ctrl.pressKey('b', 420);
  assert.equal(texts.at(-1), 'B');
  assert.equal(ctrl.getState().shift, 'off');

  ctrl.pressKey({ kind: 'shift' }, 500);
  ctrl.pressKey({ kind: 'shift' }, 650);
  assert.equal(ctrl.getState().shift, 'locked');
  ctrl.pressKey('c', 700);
  assert.equal(texts.at(-1), 'C');

  // Double-space-to-period in English mode
  ctrl.pressKey({ kind: 'shift' }, 720); // turn off caps lock
  ctrl.pressKey('x', 740);
  ctrl.pressKey({ kind: 'space' }, 800);
  ctrl.pressKey({ kind: 'space' }, 950);
  assert.equal(texts.at(-1), '. ');

  // Armed modifier sends real shortcut and consumes once-modifier
  modifiers.tap('cmd', 1100);
  ctrl.pressKey('k', 1120);
  assert.deepEqual(keys.at(-1), { key: 'k', mods: ['cmd'] });
  assert.deepEqual(modifiers.getActiveModifiers(), []);

  // Globe key switches to system keyboard
  ctrl.pressKey({ kind: 'switch-system' }, 1200);
  assert.equal(switchedSystem, 1);
});

test('built-in keyboard controller: smart mode routes to Input Mirror when active', () => {
  const modifiers = createModifierController();
  const keys = [];
  const texts = [];
  let mirrorBuf = 'Hi';
  let mirrorEnters = 0;

  const ctrl = createBuiltinKeyboardController({
    modifiers,
    isMirrorEditing: () => true,
    onSendKey: (key, mods) => {
      keys.push({ key, mods: [...mods] });
      return true;
    },
    onSendText: text => {
      texts.push(text);
      return true;
    },
    onMirrorInsert: text => {
      mirrorBuf += text;
    },
    onMirrorDelete: () => {
      mirrorBuf = mirrorBuf.slice(0, -1);
    },
    onMirrorEnter: () => {
      mirrorEnters += 1;
    },
  });

  // Switch to English so char goes straight into mirror
  ctrl.pressKey({ kind: 'lang' }, 50);
  ctrl.pressKey('!', 100);
  assert.equal(mirrorBuf, 'Hi!');
  assert.equal(texts.length, 0);

  ctrl.pressKey({ kind: 'space' }, 110);
  assert.equal(mirrorBuf, 'Hi! ');

  ctrl.pressKey({ kind: 'backspace' }, 120);
  assert.equal(mirrorBuf, 'Hi!');

  ctrl.pressKey({ kind: 'enter' }, 130);
  assert.equal(mirrorEnters, 1);

  // Armed modifier still sends shortcut without mutating mirror text
  modifiers.tap('cmd', 200);
  ctrl.pressKey('a', 210);
  assert.equal(mirrorBuf, 'Hi!');
  assert.deepEqual(keys, [{ key: 'a', mods: ['cmd'] }]);
});

test('mic.html includes built-in keyboard panel, switcher button, and settings toggle', () => {
  const html = fs.readFileSync(path.join(__dirname, '../public/mic.html'), 'utf8');
  assert.ok(html.includes('id="builtin-keyboard-panel"'));
  assert.ok(html.includes('id="kbd-source-toggle"'));
  assert.ok(html.includes('id="kbd-direct-status"'));
  assert.ok(html.includes('id="prefer-system-keyboard"'));
  assert.equal(BUILTIN_KEYBOARD_LAYOUTS.letters.length, 4);
  assert.equal(BUILTIN_KEYBOARD_LAYOUTS.numbers.length, 4);
  assert.equal(BUILTIN_KEYBOARD_LAYOUTS.symbols.length, 4);
});
