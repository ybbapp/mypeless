import { normalizeKeyName } from './remote.js';

export const PREFER_SYSTEM_KEYBOARD_KEY = 'mypeless.preferSystemKeyboard';

export function readPreferSystemKeyboardPref(storage) {
  try {
    return storage?.getItem?.(PREFER_SYSTEM_KEYBOARD_KEY) === '1';
  } catch {
    return false;
  }
}

export function writePreferSystemKeyboardPref(storage, enabled) {
  try {
    storage?.setItem?.(PREFER_SYSTEM_KEYBOARD_KEY, enabled ? '1' : '0');
  } catch {
    // Ignore storage errors (private browsing / quota).
  }
}

export function compoundPunctuation(chinese, swipedUp = false) {
  if (chinese) {
    return swipedUp ? '。' : '，';
  }
  return swipedUp ? '.' : ',';
}

export const BUILTIN_KEYBOARD_LAYOUTS = Object.freeze({
  letters: Object.freeze([
    Object.freeze(['q', 'w', 'e', 'r', 't', 'y', 'u', 'i', 'o', 'p']),
    Object.freeze(['a', 's', 'd', 'f', 'g', 'h', 'j', 'k', 'l']),
    Object.freeze([
      { kind: 'shift', label: '⇧', ariaLabel: '大小写切换', grow: 1.45 },
      'z', 'x', 'c', 'v', 'b', 'n', 'm',
      { kind: 'backspace', label: '⌫', ariaLabel: '退格', grow: 1.45 },
    ]),
    Object.freeze([
      { kind: 'page', page: 'numbers', label: '123', ariaLabel: '数字和符号', grow: 1.25 },
      { kind: 'lang', label: '中/英', ariaLabel: '切换中英文', grow: 1.2 },
      { kind: 'switch-system', label: '🌐', ariaLabel: '切换到系统键盘', grow: 1.05 },
      { kind: 'space', label: '空格', ariaLabel: '空格', grow: 3.3 },
      { kind: 'compound', label: '，', secondaryLabel: '。', ariaLabel: '标点（上滑句号）', grow: 1.05 },
      { kind: 'enter', label: '换行', ariaLabel: '回车', grow: 1.55 },
    ]),
  ]),
  numbers: Object.freeze([
    Object.freeze(['1', '2', '3', '4', '5', '6', '7', '8', '9', '0']),
    Object.freeze(['-', '/', ':', ';', '(', ')', '$', '&', '@', '"']),
    Object.freeze([
      { kind: 'page', page: 'symbols', label: '#+=', ariaLabel: '更多符号', grow: 1.45 },
      '.', ',', '?', '!', "'", '_',
      { kind: 'backspace', label: '⌫', ariaLabel: '退格', grow: 1.45 },
    ]),
    Object.freeze([
      { kind: 'page', page: 'letters', label: 'ABC', ariaLabel: '字母键盘', grow: 1.25 },
      { kind: 'lang', label: '中/英', ariaLabel: '切换中英文', grow: 1.2 },
      { kind: 'switch-system', label: '🌐', ariaLabel: '切换到系统键盘', grow: 1.05 },
      { kind: 'space', label: '空格', ariaLabel: '空格', grow: 3.3 },
      { kind: 'compound', label: '，', secondaryLabel: '。', ariaLabel: '标点（上滑句号）', grow: 1.05 },
      { kind: 'enter', label: '换行', ariaLabel: '回车', grow: 1.55 },
    ]),
  ]),
  symbols: Object.freeze([
    Object.freeze(['[', ']', '{', '}', '#', '%', '^', '*', '+', '=']),
    Object.freeze(['_', '\\', '|', '~', '<', '>', '`', '¥', '€', '•']),
    Object.freeze([
      { kind: 'page', page: 'numbers', label: '123', ariaLabel: '数字键盘', grow: 1.45 },
      '.', ',', '?', '!', "'", '/',
      { kind: 'backspace', label: '⌫', ariaLabel: '退格', grow: 1.45 },
    ]),
    Object.freeze([
      { kind: 'page', page: 'letters', label: 'ABC', ariaLabel: '字母键盘', grow: 1.25 },
      { kind: 'lang', label: '中/英', ariaLabel: '切换中英文', grow: 1.2 },
      { kind: 'switch-system', label: '🌐', ariaLabel: '切换到系统键盘', grow: 1.05 },
      { kind: 'space', label: '空格', ariaLabel: '空格', grow: 3.3 },
      { kind: 'compound', label: '，', secondaryLabel: '。', ariaLabel: '标点（上滑句号）', grow: 1.05 },
      { kind: 'enter', label: '换行', ariaLabel: '回车', grow: 1.55 },
    ]),
  ]),
});

export function normalizeKeySpec(raw) {
  if (typeof raw === 'string') {
    return { kind: 'char', value: raw, label: raw, secondaryLabel: '', ariaLabel: raw, grow: 1 };
  }
  return {
    kind: raw.kind,
    value: raw.value ?? '',
    page: raw.page ?? '',
    label: raw.label ?? raw.value ?? '',
    secondaryLabel: raw.secondaryLabel ?? '',
    ariaLabel: raw.ariaLabel ?? raw.label ?? raw.value ?? '',
    grow: raw.grow ?? 1,
  };
}

/**
 * Pure controller for the Web built-in soft keyboard.
 * Aligns key interaction and Pinyin/English session semantics with native MypelessKeyboard:
 * - Chinese Pinyin composing + Mac-backed candidate decoding (`ime-decode` / `ime-candidates`)
 * - English word completion + double-space-to-period (`. `)
 * - Compound punctuation key (tap primary, swipe up secondary)
 * - Spacebar long-press cursor trackpad (`moveCursor`)
 * - Smart mode: armed modifiers -> key combo; Mirror active -> synced edit; Direct -> live send.
 */
export function createBuiltinKeyboardController({
  modifiers,
  isMirrorEditing = () => false,
  isSecureField = () => false,
  onSendKey = () => false,
  onSendText = () => false,
  onMirrorInsert = () => {},
  onMirrorDelete = () => {},
  onMirrorEnter = () => {},
  onMoveCursor = () => {},
  onRequestDecode = () => {},
  onSwitchSystem = () => {},
  onHide = () => {},
  onStateChange = () => {},
  onHaptic = () => {},
  doubleTapShiftMs = 380,
  doubleSpacePeriodMs = 350,
} = {}) {
  let page = 'letters';
  let shift = 'off'; // 'off' | 'once' | 'locked'
  let chinese = true;
  let lastShiftAt = -Infinity;
  let lastEnglishSpaceAt = -Infinity;
  let lastSent = '';
  let trackpadActive = false;

  // Pinyin / English candidate session state (aligned with native PinyinSession)
  let raw = '';
  let stack = []; // [{ text, keys, last }]
  let recent = '';
  let generation = 0;
  let candidates = []; // [{ text, consumed, last }]
  let candidateMode = 'zh'; // 'zh' | 'en' | 'assoc'
  let decodeAvailable = true;
  let englishBuffer = '';

  function effectiveChinese() {
    return chinese && !isSecureField();
  }

  function composing() {
    return raw.length > 0 || stack.length > 0;
  }

  function selectedText() {
    return stack.map(seg => seg.text).join('');
  }

  function preedit() {
    const sel = selectedText();
    if (!raw) return sel;
    return sel ? `${sel} ${raw}` : raw;
  }

  function previousWord() {
    return stack.length > 0 ? stack[stack.length - 1].last : recent;
  }

  function getState() {
    return {
      page,
      shift,
      chinese: effectiveChinese(),
      raw,
      preedit: preedit(),
      composing: composing(),
      candidates,
      candidateMode,
      decodeAvailable,
      trackpadActive,
      lastSent,
    };
  }

  function notify() {
    onStateChange(getState());
  }

  function activeModifiers() {
    return modifiers?.getActiveModifiers?.() ?? [];
  }

  function hasModifiers() {
    return activeModifiers().length > 0;
  }

  function sendKeyWithMods(keyName) {
    const mods = activeModifiers();
    const ok = onSendKey(keyName, mods);
    if (ok && mods.length > 0) {
      modifiers?.consumeOnce?.();
    }
    return ok;
  }

  function commitOutput(text) {
    if (!text) return false;
    if (isMirrorEditing()) {
      onMirrorInsert(text);
      return true;
    }
    const ok = onSendText(text);
    if (ok) {
      setLastSent(text);
    }
    return ok;
  }

  function deleteOne() {
    if (isMirrorEditing()) {
      onMirrorDelete();
      return true;
    }
    return onSendKey('backspace', []);
  }

  function clearComposition(nextRecent = '') {
    raw = '';
    stack = [];
    recent = nextRecent;
    candidates = [];
    generation += 1;
  }

  function requestPinyinDecode() {
    if (!effectiveChinese()) return;
    generation += 1;
    if (raw.length > 0) {
      candidateMode = 'zh';
      onRequestDecode({
        gen: generation,
        mode: 'zh',
        raw,
        prev: previousWord(),
        limit: 24,
      });
    } else if (recent) {
      candidateMode = 'assoc';
      onRequestDecode({
        gen: generation,
        mode: 'assoc',
        raw: '',
        prev: recent,
        limit: 16,
      });
    } else {
      candidates = [];
    }
  }

  function requestEnglishDecode() {
    if (effectiveChinese() || isSecureField()) return;
    if (englishBuffer.length < 2) {
      if (candidates.length > 0) {
        candidates = [];
        generation += 1;
      }
      return;
    }
    generation += 1;
    candidateMode = 'en';
    onRequestDecode({
      gen: generation,
      mode: 'en',
      raw: englishBuffer,
      prev: '',
      limit: 8,
    });
  }

  function receiveCandidates(msg) {
    if (!msg || msg.gen !== generation) return;
    if (typeof msg.available === 'boolean') {
      decodeAvailable = msg.available;
    }
    const list = Array.isArray(msg.candidates) ? msg.candidates : [];
    candidates = list
      .filter(item => item && typeof item.text === 'string' && item.text.length > 0)
      .map(item => ({
        text: item.text,
        consumed: Number.isFinite(item.consumed) ? item.consumed : 0,
        last: typeof item.last === 'string' ? item.last : item.text,
      }));
    notify();
  }

  function pickCandidate(index) {
    const item = candidates[index];
    if (!item) return false;
    onHaptic('selection');

    if (candidateMode === 'en' && !effectiveChinese()) {
      const delCount = englishBuffer.length;
      for (let i = 0; i < delCount; i += 1) {
        deleteOne();
      }
      commitOutput(`${item.text} `);
      englishBuffer = '';
      candidates = [];
      generation += 1;
      notify();
      return true;
    }

    if (!composing()) {
      // Association pick
      commitOutput(item.text);
      clearComposition(item.last || item.text);
      requestPinyinDecode();
      notify();
      return true;
    }

    const consumed = Math.min(Math.max(1, item.consumed || raw.length), raw.length);
    const keys = raw.slice(0, consumed);
    raw = raw.slice(consumed);
    if (raw.length === 0) {
      const fullText = selectedText() + item.text;
      commitOutput(fullText);
      clearComposition(item.last || item.text);
      requestPinyinDecode();
      notify();
      return true;
    }

    stack.push({ text: item.text, keys, last: item.last || item.text });
    requestPinyinDecode();
    notify();
    return true;
  }

  function settleComposition() {
    if (!composing()) return;
    const best = candidates.find(c => c.consumed === raw.length);
    const text = selectedText() + (best ? best.text : raw);
    const last = best ? (best.last || best.text) : '';
    commitOutput(text);
    clearComposition(last);
  }

  function reset() {
    page = 'letters';
    shift = 'off';
    lastShiftAt = -Infinity;
    lastEnglishSpaceAt = -Infinity;
    lastSent = '';
    trackpadActive = false;
    englishBuffer = '';
    clearComposition('');
    notify();
  }

  function setLastSent(text) {
    const cleaned = String(text ?? '').replace(/\r/g, '').replace(/\n/g, '↵');
    const chars = Array.from(cleaned);
    lastSent = chars.length > 36 ? `…${chars.slice(-35).join('')}` : cleaned;
    notify();
  }

  function setTrackpadActive(active) {
    const next = Boolean(active) && !composing();
    if (trackpadActive === next) return;
    trackpadActive = next;
    if (next) {
      englishBuffer = '';
      lastEnglishSpaceAt = -Infinity;
      onHaptic('selection');
    }
    notify();
  }

  function moveCursor(delta) {
    if (!delta) return;
    englishBuffer = '';
    onMoveCursor(delta);
    onHaptic('selection');
  }

  function pressKey(rawSpec, now = Date.now(), { swipedUp = false } = {}) {
    const spec = normalizeKeySpec(rawSpec);
    if (spec.kind !== 'shift') lastShiftAt = -Infinity;
    if (spec.kind !== 'space') lastEnglishSpaceAt = -Infinity;

    switch (spec.kind) {
      case 'shift': {
        if (effectiveChinese() && composing() && page === 'letters') {
          // Syllable separator apostrophe while composing Pinyin (matches native Row 2 left key)
          if (raw.length < 64 && raw.length > 0 && !raw.endsWith("'")) {
            raw += "'";
            requestPinyinDecode();
            onHaptic('light');
            notify();
          }
          return { kind: 'apostrophe', raw };
        }
        if (shift === 'once' && now - lastShiftAt <= doubleTapShiftMs) {
          shift = 'locked';
        } else if (shift === 'off') {
          shift = 'once';
        } else {
          shift = 'off';
        }
        lastShiftAt = now;
        onHaptic('selection');
        notify();
        return { kind: 'shift', shift };
      }
      case 'lang': {
        if (composing()) {
          settleComposition();
        }
        if (!isSecureField()) {
          chinese = !chinese;
        }
        page = 'letters';
        shift = 'off';
        englishBuffer = '';
        candidates = [];
        generation += 1;
        onHaptic('selection');
        notify();
        return { kind: 'lang', chinese: effectiveChinese() };
      }
      case 'page': {
        if (composing()) {
          settleComposition();
        }
        if (spec.page && Object.hasOwn(BUILTIN_KEYBOARD_LAYOUTS, spec.page)) {
          page = spec.page;
          if (page !== 'letters' && shift === 'once') {
            shift = 'off';
          }
          englishBuffer = '';
          onHaptic('selection');
          notify();
        }
        return { kind: 'page', page };
      }
      case 'switch-system': {
        if (composing()) settleComposition();
        onHaptic('selection');
        onSwitchSystem();
        return { kind: 'switch-system' };
      }
      case 'hide': {
        if (composing()) settleComposition();
        onHaptic('selection');
        onHide();
        return { kind: 'hide' };
      }
      case 'compound': {
        onHaptic('light');
        if (composing()) {
          settleComposition();
        }
        const punct = compoundPunctuation(effectiveChinese(), swipedUp);
        englishBuffer = '';
        candidates = [];
        const sent = commitOutput(punct);
        notify();
        return { kind: 'compound', text: punct, sent };
      }
      case 'backspace': {
        onHaptic('light');
        if (composing()) {
          if (raw.length > 0) {
            raw = raw.slice(0, -1);
          } else if (stack.length > 0) {
            const seg = stack.pop();
            raw = seg.keys;
          }
          if (!composing()) {
            clearComposition('');
          } else {
            requestPinyinDecode();
          }
          notify();
          return { kind: 'compose-delete', raw };
        }
        if (hasModifiers()) {
          const sent = sendKeyWithMods('backspace');
          return { kind: 'key', key: 'backspace', sent };
        }
        if (!effectiveChinese() && englishBuffer.length > 0) {
          englishBuffer = englishBuffer.slice(0, -1);
          requestEnglishDecode();
        }
        if (isMirrorEditing()) {
          onMirrorDelete();
          notify();
          return { kind: 'mirror-delete' };
        }
        const sent = onSendKey('backspace', []);
        notify();
        return { kind: 'key', key: 'backspace', sent };
      }
      case 'space': {
        onHaptic('light');
        if (composing()) {
          if (candidates.length > 0) {
            pickCandidate(0);
            return { kind: 'pick', index: 0 };
          }
          const text = selectedText() + raw;
          commitOutput(text);
          clearComposition('');
          notify();
          return { kind: 'commit-raw', text };
        }
        if (hasModifiers()) {
          const sent = sendKeyWithMods('space');
          return { kind: 'key', key: 'space', sent };
        }
        // Double-space-to-period in English mode (matches native 350ms rule)
        if (!effectiveChinese() && !isSecureField() && now - lastEnglishSpaceAt <= doubleSpacePeriodMs) {
          lastEnglishSpaceAt = -Infinity;
          englishBuffer = '';
          candidates = [];
          deleteOne();
          commitOutput('. ');
          notify();
          return { kind: 'double-space-period', text: '. ' };
        }
        const hadEnglishWord = !effectiveChinese() && englishBuffer.length > 0;
        englishBuffer = '';
        candidates = [];
        if (hadEnglishWord) {
          lastEnglishSpaceAt = now;
        }
        if (isMirrorEditing()) {
          onMirrorInsert(' ');
          notify();
          return { kind: 'mirror-insert', text: ' ' };
        }
        const sent = onSendKey('space', []);
        notify();
        return { kind: 'key', key: 'space', sent };
      }
      case 'enter': {
        onHaptic('light');
        if (composing()) {
          const text = selectedText() + raw;
          commitOutput(text);
          clearComposition('');
          notify();
          return { kind: 'commit-raw', text };
        }
        englishBuffer = '';
        candidates = [];
        if (isMirrorEditing()) {
          onMirrorEnter();
          notify();
          return { kind: 'mirror-enter' };
        }
        const sent = sendKeyWithMods('enter');
        notify();
        return { kind: 'key', key: 'enter', sent };
      }
      case 'char': {
        onHaptic('light');
        let out = spec.value;
        const isLowerLetter = page === 'letters' && out.length === 1 && /^[a-z]$/i.test(out);

        if (hasModifiers()) {
          if (composing()) settleComposition();
          const normalized = normalizeKeyName(out);
          if (normalized) {
            if (shift === 'once') shift = 'off';
            const sent = sendKeyWithMods(normalized);
            notify();
            return { kind: 'key', key: normalized, sent };
          }
        }

        // Chinese Pinyin composing on lowercase letters (shifted letter commits uppercase English directly, matching native!)
        if (effectiveChinese() && isLowerLetter && shift === 'off') {
          if (raw.length + stack.reduce((acc, seg) => acc + seg.keys.length, 0) < 64) {
            raw += out.toLowerCase();
            requestPinyinDecode();
            notify();
          }
          return { kind: 'compose', raw };
        }

        if (composing()) {
          settleComposition();
        }
        if (page === 'letters' && shift !== 'off' && out.length === 1 && /[a-z]/i.test(out)) {
          out = out.toUpperCase();
        }
        if (shift === 'once') {
          shift = 'off';
        }
        if (!effectiveChinese()) {
          if (out.length === 1 && /[a-zA-Z]/.test(out)) {
            englishBuffer = (englishBuffer + out).slice(-32);
            requestEnglishDecode();
          } else {
            englishBuffer = '';
            candidates = [];
          }
        }
        if (isMirrorEditing()) {
          onMirrorInsert(out);
          notify();
          return { kind: 'mirror-insert', text: out };
        }
        const sent = onSendText(out);
        if (sent) {
          setLastSent(out);
        }
        notify();
        return { kind: 'text', text: out, sent };
      }
      default:
        return { kind: 'noop' };
    }
  }

  return {
    getState,
    reset,
    setLastSent,
    receiveCandidates,
    pickCandidate,
    setTrackpadActive,
    moveCursor,
    pressKey,
  };
}

/**
 * Mounts the interactive built-in keyboard DOM (Candidate/Preedit Strip + 4-row QWERTY/Num/Sym
 * with compound punctuation swipe-up, spacebar trackpad glide, and accelerated backspace repeat).
 */
export function mountBuiltinKeyboardDOM(container, controller) {
  if (!container || !controller) return { render() {}, stopRepeat() {} };

  let repeatDelay = null;
  let repeatInterval = null;
  let repeatCount = 0;
  let spaceHoldTimer = null;

  function stopRepeat() {
    if (repeatDelay !== null) {
      clearTimeout(repeatDelay);
      repeatDelay = null;
    }
    if (repeatInterval !== null) {
      clearInterval(repeatInterval);
      repeatInterval = null;
    }
    if (spaceHoldTimer !== null) {
      clearTimeout(spaceHoldTimer);
      spaceHoldTimer = null;
    }
    repeatCount = 0;
  }

  function startBackspaceRepeat() {
    stopRepeat();
    repeatDelay = setTimeout(() => {
      repeatDelay = null;
      const tick = () => {
        controller.pressKey({ kind: 'backspace' });
        repeatCount += 1;
        if (repeatCount === 8 && repeatInterval !== null) {
          clearInterval(repeatInterval);
          repeatInterval = setInterval(tick, 45);
        }
      };
      tick();
      repeatInterval = setInterval(tick, 90);
    }, 360);
  }

  const stripEl = document.createElement('div');
  stripEl.className = 'bkbd-strip';
  stripEl.dataset.keepKbd = 'true';

  const keysEl = document.createElement('div');
  keysEl.className = 'bkbd-keys';
  keysEl.dataset.keepKbd = 'true';

  container.textContent = '';
  container.appendChild(stripEl);
  container.appendChild(keysEl);

  let lastLayoutSig = '';

  function renderStrip(state) {
    stripEl.textContent = '';
    if (state.trackpadActive) {
      stripEl.hidden = false;
      const hint = document.createElement('div');
      hint.className = 'bkbd-trackpad-hint';
      hint.textContent = '← 滑动移动光标 →';
      stripEl.appendChild(hint);
      return;
    }
    if (!state.composing && state.candidates.length === 0) {
      stripEl.hidden = true;
      return;
    }
    stripEl.hidden = false;
    if (state.composing && state.preedit) {
      const pre = document.createElement('div');
      pre.className = 'bkbd-preedit';
      pre.textContent = state.preedit;
      stripEl.appendChild(pre);
    }
    const scroller = document.createElement('div');
    scroller.className = 'bkbd-candidates';
    scroller.dataset.keepKbd = 'true';
    state.candidates.forEach((item, index) => {
      const chip = document.createElement('button');
      chip.type = 'button';
      chip.className = index === 0 ? 'bkbd-cand bkbd-cand-primary' : 'bkbd-cand';
      chip.dataset.keepKbd = 'true';
      chip.textContent = item.text;
      chip.addEventListener('pointerdown', event => {
        event.preventDefault();
        controller.pickCandidate(index);
      });
      scroller.appendChild(chip);
    });
    stripEl.appendChild(scroller);
  }

  function renderKeys(state) {
    const sig = `${state.page}|${state.shift}|${state.chinese}|${state.composing}|${state.trackpadActive}`;
    if (sig === lastLayoutSig) return;
    lastLayoutSig = sig;
    stopRepeat();

    const rows = BUILTIN_KEYBOARD_LAYOUTS[state.page] ?? BUILTIN_KEYBOARD_LAYOUTS.letters;
    keysEl.textContent = '';
    container.dataset.page = state.page;
    container.dataset.shift = state.shift;
    container.dataset.chinese = String(state.chinese);
    container.dataset.trackpad = String(state.trackpadActive);

    for (let rowIndex = 0; rowIndex < rows.length; rowIndex += 1) {
      const rowEl = document.createElement('div');
      rowEl.className = 'bkbd-row';
      if (state.page === 'letters' && rowIndex === 1) {
        rowEl.classList.add('bkbd-row-home');
      }
      for (const rawSpec of rows[rowIndex]) {
        const spec = normalizeKeySpec(rawSpec);
        const btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'bkbd-key';
        btn.dataset.keepKbd = 'true';
        btn.dataset.kind = spec.kind;
        if (spec.kind !== 'char' && spec.kind !== 'compound') {
          btn.classList.add('bkbd-key-special');
        }
        if (spec.kind === 'space') btn.classList.add('bkbd-key-space');
        if (spec.kind === 'enter') btn.classList.add('bkbd-key-enter');
        if (spec.kind === 'compound') btn.classList.add('bkbd-key-compound');
        if (spec.kind === 'shift' && state.shift !== 'off' && !(state.chinese && state.composing)) {
          btn.classList.add('bkbd-key-active');
        }
        btn.style.flexGrow = String(spec.grow);
        btn.setAttribute('aria-label', spec.ariaLabel);

        let display = spec.label;
        if (spec.kind === 'char' && state.page === 'letters') {
          display = state.shift !== 'off' ? spec.label.toUpperCase() : spec.label.toLowerCase();
        } else if (spec.kind === 'shift') {
          if (state.chinese && state.composing && state.page === 'letters') {
            display = "'";
            btn.setAttribute('aria-label', '拼音分词');
          } else if (state.shift === 'locked') {
            display = '⇪';
          }
        } else if (spec.kind === 'lang') {
          display = state.chinese ? '中/英' : '英/中';
        } else if (spec.kind === 'space') {
          display = state.chinese ? '空格' : 'space';
        } else if (spec.kind === 'enter') {
          display = state.composing ? '确认' : '换行';
        } else if (spec.kind === 'compound') {
          const pri = compoundPunctuation(state.chinese, false);
          const sec = compoundPunctuation(state.chinese, true);
          const secSpan = document.createElement('span');
          secSpan.className = 'bkbd-key-sub';
          secSpan.textContent = sec;
          const priSpan = document.createElement('span');
          priSpan.className = 'bkbd-key-main';
          priSpan.textContent = pri;
          btn.appendChild(secSpan);
          btn.appendChild(priSpan);
          display = null;
        }
        if (display !== null) {
          btn.textContent = display;
        }

        if (spec.kind === 'compound') {
          let startY = 0;
          let activePointer = null;
          btn.addEventListener('pointerdown', event => {
            event.preventDefault();
            activePointer = event.pointerId;
            startY = event.clientY;
            btn.classList.add('is-pressed');
            btn.setPointerCapture?.(event.pointerId);
          });
          btn.addEventListener('pointermove', event => {
            if (activePointer !== event.pointerId) return;
            btn.dataset.swipedUp = String(startY - event.clientY >= 18);
          });
          const finishCompound = (event, commit) => {
            if (activePointer !== event.pointerId) return;
            const swipedUp = startY - event.clientY >= 18;
            activePointer = null;
            btn.classList.remove('is-pressed');
            delete btn.dataset.swipedUp;
            if (commit) controller.pressKey(spec, Date.now(), { swipedUp });
          };
          btn.addEventListener('pointerup', event => finishCompound(event, true));
          btn.addEventListener('pointercancel', event => finishCompound(event, false));
        } else if (spec.kind === 'space') {
          let activePointer = null;
          let startX = 0;
          let lastX = 0;
          let accum = 0;
          let trackpadEngaged = false;
          btn.addEventListener('pointerdown', event => {
            event.preventDefault();
            activePointer = event.pointerId;
            startX = event.clientX;
            lastX = event.clientX;
            accum = 0;
            trackpadEngaged = false;
            btn.classList.add('is-pressed');
            btn.setPointerCapture?.(event.pointerId);
            if (!controller.getState().composing) {
              spaceHoldTimer = setTimeout(() => {
                spaceHoldTimer = null;
                if (activePointer === event.pointerId) {
                  trackpadEngaged = true;
                  controller.setTrackpadActive(true);
                }
              }, 340);
            }
          });
          btn.addEventListener('pointermove', event => {
            if (activePointer !== event.pointerId) return;
            if (!trackpadEngaged) {
              if (Math.abs(event.clientX - startX) > 12 && spaceHoldTimer !== null) {
                clearTimeout(spaceHoldTimer);
                spaceHoldTimer = null;
              }
              return;
            }
            accum += event.clientX - lastX;
            lastX = event.clientX;
            const stepPx = 14;
            const steps = Math.trunc(accum / stepPx);
            if (steps !== 0) {
              accum -= steps * stepPx;
              controller.moveCursor(steps);
            }
          });
          const finishSpace = (event, commit) => {
            if (activePointer !== event.pointerId) return;
            if (spaceHoldTimer !== null) {
              clearTimeout(spaceHoldTimer);
              spaceHoldTimer = null;
            }
            const wasTrackpad = trackpadEngaged;
            activePointer = null;
            trackpadEngaged = false;
            btn.classList.remove('is-pressed');
            if (wasTrackpad) {
              controller.setTrackpadActive(false);
            } else if (commit) {
              controller.pressKey(spec);
            }
          };
          btn.addEventListener('pointerup', event => finishSpace(event, true));
          btn.addEventListener('pointercancel', event => finishSpace(event, false));
        } else {
          btn.addEventListener('pointerdown', event => {
            event.preventDefault();
            btn.classList.add('is-pressed');
            controller.pressKey(spec);
            if (spec.kind === 'backspace') {
              startBackspaceRepeat();
            }
          });
          const release = () => {
            btn.classList.remove('is-pressed');
            if (spec.kind === 'backspace') stopRepeat();
          };
          btn.addEventListener('pointerup', release);
          btn.addEventListener('pointercancel', release);
          btn.addEventListener('pointerleave', release);
        }

        rowEl.appendChild(btn);
      }
      keysEl.appendChild(rowEl);
    }
  }

  function render() {
    const state = controller.getState();
    renderStrip(state);
    renderKeys(state);
  }

  render();
  return { render, stopRepeat };
}
