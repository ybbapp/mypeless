export const CAPTION_PHASES = Object.freeze([
  'idle',
  'listening',
  'transcribing',
  'polishing',
  'injecting',
  'success',
  'error',
  'cancelled',
]);

export const CAPTION_MODES = Object.freeze(['ptt', 'translate']);
export const CAPTION_MAX_LINES = 3;
export const CAPTION_SUCCESS_HOLD_MS = 3500;
export const CAPTION_CANCELLED_HOLD_MS = 1800;
export const CAPTION_ERROR_HOLD_MS = 2800;
export const CAPTION_MAX_TEXT_LEN = 4000;
export const CAPTION_MAX_MODEL_LEN = 80;
export const CAPTION_MAX_PROVIDER_LEN = 40;
export const CAPTION_MAX_STT_MODEL_LEN = 64;
export const CAPTION_MODEL_BADGE_MAX_CHARS = 28;

const PHASE_SET = new Set(CAPTION_PHASES);
const CONTROL_AND_BIDI_TEXT_RE = /[\u0000-\u0008\u000B\u000C\u000E-\u001F\u007F\u200E\u200F\u202A-\u202E\u2066-\u2069]/g;
const CONTROL_AND_BIDI_META_RE = /[\u0000-\u001F\u007F\u200E\u200F\u202A-\u202E\u2066-\u2069]/g;

const PROVIDER_DISPLAY_NAMES = Object.freeze({
  custom: '',
  codex: 'Codex',
  openai: 'OpenAI',
  'api.openai.com': 'OpenAI',
  anthropic: 'Anthropic',
  'api.anthropic.com': 'Anthropic',
  claude: 'Anthropic',
  deepseek: 'DeepSeek',
  'api.deepseek.com': 'DeepSeek',
  openrouter: 'OpenRouter',
  'openrouter.ai': 'OpenRouter',
  gemini: 'Google',
  google: 'Google',
  'generativelanguage.googleapis.com': 'Google',
  groq: 'Groq',
  'api.groq.com': 'Groq',
  ollama: 'Ollama',
  omlx: 'oMLX',
  happeny: 'Happeny',
  '302ai': '302.AI',
  '302.ai': '302.AI',
  'api.302.ai': '302.AI',
  moonshot: 'Moonshot',
  kimi: 'Moonshot',
  'api.moonshot.cn': 'Moonshot',
  siliconflow: 'SiliconFlow',
  'api.siliconflow.cn': 'SiliconFlow',
  zhipu: 'Zhipu',
  'bigmodel.cn': 'Zhipu',
  'open.bigmodel.cn': 'Zhipu',
  volcengine: 'Volcengine',
  ark: 'Volcengine',
  aliyun: 'Aliyun',
  dashscope: 'Aliyun',
  'dashscope.aliyuncs.com': 'Aliyun',
  mistral: 'Mistral',
  'api.mistral.ai': 'Mistral',
  xai: 'xAI',
  'api.x.ai': 'xAI',
  azure: 'Azure',
});

const graphemeSegmenter = typeof Intl !== 'undefined' && typeof Intl.Segmenter === 'function'
  ? new Intl.Segmenter('zh-CN', { granularity: 'grapheme' })
  : null;

export function splitGraphemes(text) {
  if (typeof text !== 'string' || text.length === 0) return [];
  if (graphemeSegmenter) {
    const result = [];
    for (const part of graphemeSegmenter.segment(text)) {
      result.push(part.segment);
    }
    return result;
  }
  return Array.from(text);
}

export function isLatinWordGrapheme(grapheme) {
  return typeof grapheme === 'string' && /^[A-Za-z0-9'_-]$/.test(grapheme);
}

function clampGraphemes(text, maxLen) {
  if (!text || text.length <= maxLen) return text;
  const graphemes = splitGraphemes(text);
  if (graphemes.length <= maxLen) return text;
  return graphemes.slice(0, maxLen).join('');
}

export function sanitizeCaptionText(value, maxLen = CAPTION_MAX_TEXT_LEN) {
  if (typeof value !== 'string') return '';
  const cleaned = value
    .replace(/\r\n?/g, '\n')
    .replace(CONTROL_AND_BIDI_TEXT_RE, '')
    .replace(/\t/g, ' ')
    .replace(/\n{2,}/g, '\n')
    .replace(/^\n+|\n+$/g, '');
  return clampGraphemes(cleaned, maxLen);
}

export function sanitizeMetaLabel(value, maxLen = CAPTION_MAX_MODEL_LEN) {
  if (typeof value !== 'string') return '';
  const cleaned = value
    .replace(CONTROL_AND_BIDI_META_RE, '')
    .replace(/\s+/g, ' ')
    .trim();
  return clampGraphemes(cleaned, maxLen);
}

export function parseCaptionMessage(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  if (raw.type !== 'caption') return null;
  if (typeof raw.phase !== 'string' || !PHASE_SET.has(raw.phase)) return null;
  const mode = raw.mode === 'translate' ? 'translate' : 'ptt';
  const parsed = {
    type: 'caption',
    phase: raw.phase,
    mode,
    partialText: sanitizeCaptionText(raw.partialText, CAPTION_MAX_TEXT_LEN),
    polishedText: sanitizeCaptionText(raw.polishedText, CAPTION_MAX_TEXT_LEN),
    aiModel: sanitizeMetaLabel(raw.aiModel, CAPTION_MAX_MODEL_LEN),
    aiProvider: sanitizeMetaLabel(raw.aiProvider, CAPTION_MAX_PROVIDER_LEN),
    sttModel: sanitizeMetaLabel(raw.sttModel, CAPTION_MAX_STT_MODEL_LEN),
    autoPolish: Boolean(raw.autoPolish),
  };
  if (typeof raw.canSkipPolish === 'boolean') {
    parsed.canSkipPolish = raw.canSkipPolish;
  }
  return parsed;
}

export function isCaptionStreamingPhase(phase) {
  return phase === 'listening' || phase === 'transcribing' || phase === 'polishing';
}

export function isCaptionTerminalPhase(phase) {
  return phase === 'success' || phase === 'error' || phase === 'cancelled';
}

export function captionHoldDurationMs(phase) {
  if (phase === 'success') return CAPTION_SUCCESS_HOLD_MS;
  if (phase === 'cancelled') return CAPTION_CANCELLED_HOLD_MS;
  if (phase === 'error') return CAPTION_ERROR_HOLD_MS;
  return 0;
}

export function formatProviderName(provider) {
  const clean = sanitizeMetaLabel(provider, CAPTION_MAX_PROVIDER_LEN);
  if (!clean) return '';
  let key = clean.toLowerCase().replace(/^https?:\/\//, '');
  const slash = key.indexOf('/');
  if (slash >= 0) key = key.slice(0, slash);
  const colon = key.indexOf(':');
  if (colon >= 0) key = key.slice(0, colon);

  if (Object.prototype.hasOwnProperty.call(PROVIDER_DISPLAY_NAMES, key)) {
    return PROVIDER_DISPLAY_NAMES[key];
  }
  if (key.endsWith('.bigmodel.cn')) return 'Zhipu';
  if (key.endsWith('.volces.com')) return 'Volcengine';
  if (key.endsWith('.aliyuncs.com')) return 'Aliyun';
  return clean;
}

function stripModelVendorPrefix(raw) {
  const s = typeof raw === 'string' ? raw.trim() : '';
  if (!s) return '';
  const idx = s.lastIndexOf('/');
  if (idx >= 0 && idx + 1 < s.length) {
    return s.slice(idx + 1).trim();
  }
  return s;
}

function isBareModelSlug(s) {
  if (!s || /[\s]/.test(s)) return false;
  if (s.includes('/')) return true;
  const low = s.toLowerCase();
  if (low === s) {
    if (s.includes('-') || s.includes('_')) return true;
    if (low === 'o1' || low === 'o3' || low === 'o4') return true;
  }
  return false;
}

function isValidMonthDay(mm, dd) {
  if (!/^\d{2}$/.test(mm) || !/^\d{2}$/.test(dd)) return false;
  const m = Number(mm);
  const d = Number(dd);
  return m >= 1 && m <= 12 && d >= 1 && d <= 31;
}

function isCompactDateToken(tok) {
  if (/^20\d{6}$/.test(tok)) {
    return isValidMonthDay(tok.slice(4, 6), tok.slice(6, 8));
  }
  if (/^\d{6}$/.test(tok)) {
    return isValidMonthDay(tok.slice(2, 4), tok.slice(4, 6));
  }
  return false;
}

function stripTrailingDateTokens(parts) {
  const out = parts.slice();
  while (out.length > 1) {
    const last = out[out.length - 1];
    if (isCompactDateToken(last)) {
      out.pop();
      continue;
    }
    if (
      out.length > 3
      && /^20\d{2}$/.test(out[out.length - 3])
      && isValidMonthDay(out[out.length - 2], out[out.length - 1])
    ) {
      out.splice(out.length - 3, 3);
      continue;
    }
    break;
  }
  return out;
}

function stripTrailingInstruct(parts) {
  if (parts.length > 1 && parts[parts.length - 1].toLowerCase() === 'instruct') {
    return parts.slice(0, -1);
  }
  return parts;
}

function mergeSingleDigitVersionPairs(parts) {
  const out = [];
  for (let i = 0; i < parts.length; i += 1) {
    if (i + 1 < parts.length && /^\d$/.test(parts[i]) && /^\d$/.test(parts[i + 1])) {
      out.push(`${parts[i]}.${parts[i + 1]}`);
      i += 1;
      continue;
    }
    out.push(parts[i]);
  }
  return out;
}

function formatModelToken(tok) {
  if (!tok) return '';
  const low = tok.toLowerCase();
  if (/^\d+(?:\.\d+)?[bk]$/.test(low)) {
    return `${low.slice(0, -1)}${low.slice(-1).toUpperCase()}`;
  }
  if (/^[vrk]\d+(?:\.\d+)?$/.test(low)) {
    return `${low[0].toUpperCase()}${low.slice(1)}`;
  }
  if (/^\d+(?:\.\d+)?$/.test(low)) {
    return low;
  }
  if (low === 'ai' || low === 'vl' || low === 'moe' || low === 'oss' || low === 'xl' || low === 'xxl') {
    return low.toUpperCase();
  }
  if (/^[a-z]/.test(low)) {
    return low[0].toUpperCase() + low.slice(1);
  }
  return tok;
}

function formatKnownModelFamily(base) {
  const low = base.toLowerCase();
  const split = () => base.split(/[-_]+/).filter(Boolean);

  if (low.startsWith('gpt-')) {
    const parts = split();
    const rest = stripTrailingDateTokens(parts.slice(1));
    if (rest.length === 0) return 'GPT';
    const ver = /^\d+o$/i.test(rest[0]) ? rest[0].toLowerCase() : rest[0];
    return ['GPT-' + ver, ...rest.slice(1).map(formatModelToken)].join(' ');
  }

  if (/^o[134](?:$|[-_])/.test(low)) {
    const parts = split();
    const rest = stripTrailingDateTokens(parts.slice(1));
    return [parts[0].toLowerCase(), ...rest.map(formatModelToken)].join(' ');
  }

  if (low.startsWith('claude-')) {
    const parts = split();
    const rest = mergeSingleDigitVersionPairs(stripTrailingDateTokens(parts.slice(1)));
    return ['Claude', ...rest.map(formatModelToken)].join(' ');
  }

  if (low.startsWith('gemini-')) {
    const parts = split();
    const rest = stripTrailingDateTokens(parts.slice(1));
    return ['Gemini', ...rest.map(formatModelToken)].join(' ');
  }

  if (low.startsWith('deepseek-')) {
    const parts = split();
    const rest = stripTrailingDateTokens(parts.slice(1));
    return ['DeepSeek', ...rest.map(formatModelToken)].join(' ');
  }

  if (low.startsWith('qwen-') || /^qwen\d/.test(low)) {
    const parts = split();
    let rest = parts.slice(1);
    if (parts[0].length > 4) rest = [parts[0].slice(4), ...rest];
    rest = stripTrailingInstruct(stripTrailingDateTokens(rest));
    return ['Qwen', ...rest.map(formatModelToken)].join(' ');
  }

  if (low.startsWith('llama-') || /^llama\d/.test(low)) {
    const parts = split();
    let rest = parts.slice(1);
    if (parts[0].length > 5) rest = [parts[0].slice(5), ...rest];
    rest = stripTrailingInstruct(stripTrailingDateTokens(rest));
    return ['Llama', ...rest.map(formatModelToken)].join(' ');
  }

  if (low.startsWith('glm-')) {
    const parts = split();
    const rest = stripTrailingDateTokens(parts.slice(1));
    if (rest.length === 0) return 'GLM';
    return ['GLM-' + rest[0], ...rest.slice(1).map(formatModelToken)].join(' ');
  }

  if (low.startsWith('kimi-')) {
    const parts = split();
    const rest = stripTrailingDateTokens(parts.slice(1));
    return ['Kimi', ...rest.map(formatModelToken)].join(' ');
  }

  if (low.startsWith('doubao-')) {
    const parts = split();
    const rest = stripTrailingDateTokens(parts.slice(1));
    return ['Doubao', ...rest.map(formatModelToken)].join(' ');
  }

  return '';
}

export function formatModelDisplayName(id, displayName = '') {
  const cleanId = sanitizeMetaLabel(id, CAPTION_MAX_MODEL_LEN);
  const cleanDn = sanitizeMetaLabel(displayName, CAPTION_MAX_MODEL_LEN);
  const idBase = stripModelVendorPrefix(cleanId);
  const dnBase = stripModelVendorPrefix(cleanDn);

  if (
    dnBase
    && cleanDn.toLowerCase() !== cleanId.toLowerCase()
    && dnBase.toLowerCase() !== idBase.toLowerCase()
    && !isBareModelSlug(dnBase)
  ) {
    return dnBase;
  }

  const base = idBase || dnBase;
  if (!base) return '';
  if (/\s/.test(base)) return base;

  const formatted = formatKnownModelFamily(base);
  if (formatted) return formatted;
  if (dnBase && dnBase.toLowerCase() !== base.toLowerCase()) return dnBase;
  return base;
}

export function splitModelAndProvider(provider = '', modelID = '', displayName = '') {
  const cleanModel = sanitizeMetaLabel(modelID, CAPTION_MAX_MODEL_LEN);
  const cleanDn = sanitizeMetaLabel(displayName, CAPTION_MAX_MODEL_LEN);
  let modelName = formatModelDisplayName(cleanModel, cleanDn);
  let providerName = formatProviderName(provider);
  if (!providerName) {
    const slash = cleanModel.indexOf('/');
    if (slash > 0 && slash + 1 < cleanModel.length) {
      providerName = formatProviderName(cleanModel.slice(0, slash));
    }
  }
  if (modelName && providerName && modelName.toLowerCase() === providerName.toLowerCase()) {
    modelName = providerName;
    providerName = '';
  }
  return { modelName, providerName };
}

export function formatCaptionModelBadge({
  phase = 'idle',
  mode = 'ptt',
  autoPolish = false,
  aiModel = '',
  aiProvider = '',
  sttModel = '',
  polishedText = '',
  compact = false,
  maxChars = CAPTION_MODEL_BADGE_MAX_CHARS,
} = {}) {
  const cleanModel = sanitizeMetaLabel(aiModel, CAPTION_MAX_MODEL_LEN);
  const cleanProviderRaw = sanitizeMetaLabel(aiProvider, CAPTION_MAX_PROVIDER_LEN);
  const cleanStt = sanitizeMetaLabel(sttModel, CAPTION_MAX_STT_MODEL_LEN);
  const aiRelevant = Boolean(autoPolish)
    || mode === 'translate'
    || phase === 'polishing'
    || Boolean(polishedText);

  const { modelName, providerName } = splitModelAndProvider(cleanProviderRaw, cleanModel);

  if (modelName && (aiRelevant || !cleanStt)) {
    const fullCore = providerName ? `${modelName} · ${providerName}` : modelName;
    const budget = Number.isFinite(maxChars) && maxChars > 0 ? Math.trunc(maxChars) : 0;
    const hideProvider = Boolean(compact) || (budget > 0 && fullCore.length > budget);
    const core = providerName && !hideProvider ? fullCore : modelName;
    return {
      kind: 'ai',
      text: `✦ ${core}`,
      ariaLabel: `AI 模型：${core}`,
    };
  }

  if (providerName && aiRelevant) {
    return {
      kind: 'ai',
      text: `✦ ${providerName}`,
      ariaLabel: `AI 服务商：${providerName}`,
    };
  }

  if (cleanStt) {
    return {
      kind: 'stt',
      text: cleanStt,
      ariaLabel: `语音识别：${cleanStt}`,
    };
  }

  return {
    kind: 'none',
    text: '',
    ariaLabel: '',
  };
}

export function commonPrefixLength(a, b) {
  const limit = Math.min(a.length, b.length);
  let i = 0;
  while (i < limit && a[i] === b[i]) i += 1;
  return i;
}

export function computePopStep(remainingCount, { reducedMotion = false } = {}) {
  if (!Number.isFinite(remainingCount) || remainingCount <= 0) {
    return { count: 0, delayMs: 0 };
  }
  const remaining = Math.trunc(remainingCount);
  if (reducedMotion) {
    return { count: remaining, delayMs: 0 };
  }
  if (remaining <= 6) return { count: 1, delayMs: 36 };
  if (remaining <= 16) return { count: 1, delayMs: 24 };
  if (remaining <= 36) return { count: 1, delayMs: 16 };
  if (remaining <= 80) return { count: 2, delayMs: 16 };
  return { count: Math.min(remaining, Math.ceil(remaining / 18)), delayMs: 16 };
}

export function createCaptionPopQueue({ reducedMotion = false } = {}) {
  let displayed = [];
  let target = [];
  let reduce = Boolean(reducedMotion);

  return {
    setReducedMotion(next) {
      reduce = Boolean(next);
    },

    setTarget(text, { reset = false, immediate = false } = {}) {
      const nextTarget = splitGraphemes(typeof text === 'string' ? text : '');
      const prevLength = displayed.length;
      let prefixLength = 0;
      let truncated = false;

      if (reset) {
        displayed = [];
        truncated = prevLength > 0;
      } else {
        prefixLength = commonPrefixLength(displayed, nextTarget);
        truncated = prefixLength < prevLength;
        if (truncated) {
          displayed = displayed.slice(0, prefixLength);
        }
      }

      target = nextTarget;

      if (immediate || reduce) {
        const popped = target.slice(displayed.length);
        displayed = target.slice();
        return {
          prefixLength,
          truncated,
          popped,
          pendingCount: 0,
          displayedText: displayed.join(''),
          immediate: true,
        };
      }

      return {
        prefixLength,
        truncated,
        popped: [],
        pendingCount: target.length - displayed.length,
        displayedText: displayed.join(''),
        immediate: false,
      };
    },

    step() {
      const pending = target.length - displayed.length;
      if (pending <= 0) {
        return {
          newlyPopped: [],
          startIndex: displayed.length,
          pendingCount: 0,
          nextDelayMs: 0,
          done: true,
        };
      }
      const { count } = computePopStep(pending, { reducedMotion: reduce });
      const startIndex = displayed.length;
      const newlyPopped = target.slice(startIndex, startIndex + count);
      displayed.push(...newlyPopped);
      const remaining = target.length - displayed.length;
      const nextDelayMs = remaining > 0
        ? computePopStep(remaining, { reducedMotion: reduce }).delayMs
        : 0;
      return {
        newlyPopped,
        startIndex,
        pendingCount: remaining,
        nextDelayMs,
        done: remaining === 0,
      };
    },

    flush() {
      const startIndex = displayed.length;
      const newlyPopped = target.slice(startIndex);
      if (newlyPopped.length > 0) {
        displayed.push(...newlyPopped);
      }
      return {
        newlyPopped,
        startIndex,
        displayedText: displayed.join(''),
      };
    },

    clear() {
      displayed = [];
      target = [];
    },

    snapshot() {
      return {
        displayed: displayed.slice(),
        target: target.slice(),
        pendingCount: target.length - displayed.length,
        displayedText: displayed.join(''),
        targetText: target.join(''),
      };
    },
  };
}

export function computeCaptionLineMetrics({
  contentHeight = 0,
  lineHeight = 28,
  maxVisibleLines = CAPTION_MAX_LINES,
} = {}) {
  const safeLineHeight = Number.isFinite(lineHeight) && lineHeight > 0 ? lineHeight : 28;
  const safeMaxLines = Number.isFinite(maxVisibleLines) && maxVisibleLines >= 1
    ? Math.trunc(maxVisibleLines)
    : CAPTION_MAX_LINES;
  const safeHeight = Number.isFinite(contentHeight) && contentHeight > 0 ? contentHeight : 0;
  const totalLines = safeHeight === 0
    ? 0
    : Math.max(1, Math.floor((safeHeight + safeLineHeight * 0.28) / safeLineHeight));
  const scrollLines = Math.max(0, totalLines - safeMaxLines);
  const scrollTop = Math.round(scrollLines * safeLineHeight);
  return {
    totalLines,
    scrollLines,
    scrollTop,
    hasScrolled: scrollLines > 0,
  };
}

export function deriveCaptionOledPolicy({
  captionPhase = 'idle',
  connected = false,
  pageVisible = true,
  oledActive = false,
} = {}) {
  const canRender = Boolean(connected) && Boolean(pageVisible) && !oledActive;
  return {
    canRender,
    pauseAutoBlackout: canRender && isCaptionStreamingPhase(captionPhase),
    shouldWakeOled: false,
  };
}

function emptyCaptionPayload() {
  return {
    phase: 'idle',
    mode: 'ptt',
    partialText: '',
    polishedText: '',
    aiModel: '',
    aiProvider: '',
    sttModel: '',
    autoPolish: false,
    canSkipPolish: false,
  };
}

function buildActiveView(payload, { sessionSeq, immediate = false }) {
  const { phase, mode, partialText, polishedText } = payload;
  const canSkipPolish = payload.canSkipPolish === true || (phase === 'polishing' && payload.canSkipPolish !== false);
  const isTranslate = mode === 'translate';
  const modelBadge = formatCaptionModelBadge(payload);

  if (phase === 'listening') {
    if (!partialText) {
      return {
        visible: true,
        tone: 'listening',
        phase,
        mode,
        canSkipPolish,
        badgeLabel: isTranslate ? '实时翻译 · 聆听中' : '正在聆听',
        badgeIcon: 'dot',
        showThinkingDots: false,
        cursorStyle: 'none',
        modelBadge,
        textMode: 'placeholder',
        text: isTranslate ? '请开始说话，将实时翻译…' : '请开始说话…',
        streamKey: `${sessionSeq}:stt-wait`,
        immediate: true,
      };
    }
    return {
      visible: true,
      tone: 'listening',
      phase,
      mode,
      canSkipPolish,
      badgeLabel: isTranslate ? '实时翻译' : '实时转写',
      badgeIcon: 'dot',
      showThinkingDots: false,
      cursorStyle: 'stt',
      modelBadge,
      textMode: 'stream',
      text: partialText,
      streamKey: `${sessionSeq}:stt`,
      immediate,
    };
  }

  if (phase === 'transcribing') {
    if (!partialText) {
      return {
        visible: true,
        tone: 'listening',
        phase,
        mode,
        canSkipPolish,
        badgeLabel: '语音识别中',
        badgeIcon: 'dot',
        showThinkingDots: true,
        cursorStyle: 'none',
        modelBadge,
        textMode: 'placeholder',
        text: '正在识别语音…',
        streamKey: `${sessionSeq}:stt-wait`,
        immediate: true,
      };
    }
    return {
      visible: true,
      tone: 'listening',
      phase,
      mode,
      canSkipPolish,
      badgeLabel: '语音识别中',
      badgeIcon: 'dot',
      showThinkingDots: false,
      cursorStyle: 'stt',
      modelBadge,
      textMode: 'stream',
      text: partialText,
      streamKey: `${sessionSeq}:stt`,
      immediate,
    };
  }

  if (phase === 'polishing') {
    if (!polishedText) {
      return {
        visible: true,
        tone: 'thinking',
        phase,
        mode,
        canSkipPolish,
        badgeLabel: isTranslate ? 'AI 翻译思考中' : 'AI 润色思考中',
        badgeIcon: 'spark',
        showThinkingDots: true,
        cursorStyle: 'none',
        modelBadge,
        textMode: partialText ? 'preview' : 'placeholder',
        text: partialText || (isTranslate ? 'AI 正在准备翻译…' : 'AI 正在整理内容…'),
        streamKey: `${sessionSeq}:thinking`,
        immediate: true,
      };
    }
    return {
      visible: true,
      tone: 'polishing',
      phase,
      mode,
      canSkipPolish,
      badgeLabel: isTranslate ? 'AI 翻译中' : 'AI 润色中',
      badgeIcon: 'spark',
      showThinkingDots: false,
      cursorStyle: 'ai',
      modelBadge,
      textMode: 'stream',
      text: polishedText,
      streamKey: `${sessionSeq}:ai`,
      immediate,
    };
  }

  if (phase === 'injecting') {
    const hasPolished = Boolean(polishedText);
    const text = hasPolished ? polishedText : partialText;
    return {
      visible: Boolean(text),
      tone: hasPolished ? 'polishing' : 'listening',
      phase,
      mode,
      canSkipPolish,
      badgeLabel: '正在输入',
      badgeIcon: hasPolished ? 'spark' : 'dot',
      showThinkingDots: false,
      cursorStyle: 'none',
      modelBadge,
      textMode: text ? 'stream' : 'empty',
      text,
      streamKey: `${sessionSeq}:${hasPolished ? 'ai' : 'stt'}`,
      immediate,
    };
  }

  if (phase === 'success') {
    const hasPolished = Boolean(polishedText);
    const text = hasPolished ? polishedText : partialText;
    const badgeLabel = isTranslate
      ? '翻译完成'
      : hasPolished
        ? '润色完成'
        : '识别完成';
    return {
      visible: true,
      tone: 'success',
      phase,
      mode,
      canSkipPolish: false,
      badgeLabel,
      badgeIcon: 'check',
      showThinkingDots: false,
      cursorStyle: 'none',
      modelBadge,
      textMode: text ? 'stream' : 'feedback',
      text: text || '已完成语音输入',
      streamKey: `${sessionSeq}:${hasPolished ? 'ai' : 'stt'}`,
      immediate,
    };
  }

  if (phase === 'cancelled') {
    return {
      visible: true,
      tone: 'cancelled',
      phase,
      mode,
      canSkipPolish: false,
      badgeLabel: '已取消',
      badgeIcon: 'none',
      showThinkingDots: false,
      cursorStyle: 'none',
      modelBadge: { kind: 'none', text: '', ariaLabel: '' },
      textMode: 'feedback',
      text: '已取消本次语音输入',
      streamKey: `${sessionSeq}:cancelled`,
      immediate: true,
    };
  }

  if (phase === 'error') {
    return {
      visible: true,
      tone: 'error',
      phase,
      mode,
      canSkipPolish: false,
      badgeLabel: '处理失败',
      badgeIcon: 'none',
      showThinkingDots: false,
      cursorStyle: 'none',
      modelBadge,
      textMode: 'feedback',
      text: '语音识别或 AI 处理出错，请重试',
      streamKey: `${sessionSeq}:error`,
      immediate: true,
    };
  }

  return null;
}

function hiddenViewModel(phase = 'idle', mode = 'ptt') {
  return {
    visible: false,
    tone: 'idle',
    phase,
    mode,
    canSkipPolish: false,
    badgeLabel: '',
    badgeIcon: 'none',
    showThinkingDots: false,
    cursorStyle: 'none',
    modelBadge: { kind: 'none', text: '', ariaLabel: '' },
    textMode: 'empty',
    text: '',
    streamKey: '0:idle',
    immediate: true,
    pauseAutoBlackout: false,
    shouldWakeOled: false,
    holdRemainingMs: 0,
  };
}

export function createCaptionController() {
  let payload = emptyCaptionPayload();
  let env = { connected: false, pageVisible: true, oledActive: false };
  let sessionSeq = 0;
  let holdUntil = 0;
  let holdSnapshot = null;
  let immediateOnNextRender = false;

  function canDisplay() {
    return Boolean(env.connected && env.pageVisible && !env.oledActive);
  }

  function clearHold() {
    holdUntil = 0;
    holdSnapshot = null;
  }

  function buildViewModel(now = Date.now()) {
    const activeDisplay = canDisplay();

    if (holdSnapshot && now >= holdUntil) {
      clearHold();
      if (isCaptionTerminalPhase(payload.phase)) {
        payload = emptyCaptionPayload();
      }
    }

    if (!activeDisplay) {
      return hiddenViewModel(payload.phase, payload.mode);
    }

    const immediate = immediateOnNextRender;
    immediateOnNextRender = false;

    if (holdSnapshot && now < holdUntil) {
      const view = buildActiveView(holdSnapshot.payload, {
        sessionSeq: holdSnapshot.sessionSeq,
        immediate,
      });
      if (!view) return hiddenViewModel('idle', payload.mode);
      return {
        ...view,
        pauseAutoBlackout: false,
        shouldWakeOled: false,
        holdRemainingMs: Math.max(0, holdUntil - now),
      };
    }

    if (payload.phase === 'idle') {
      return hiddenViewModel('idle', payload.mode);
    }

    const view = buildActiveView(payload, { sessionSeq, immediate });
    if (!view || !view.visible) {
      return hiddenViewModel(payload.phase, payload.mode);
    }

    const policy = deriveCaptionOledPolicy({
      captionPhase: payload.phase,
      connected: env.connected,
      pageVisible: env.pageVisible,
      oledActive: env.oledActive,
    });

    return {
      ...view,
      pauseAutoBlackout: policy.pauseAutoBlackout,
      shouldWakeOled: false,
      holdRemainingMs: 0,
    };
  }

  return {
    applyMessage(raw, { now = Date.now(), connected, pageVisible, oledActive } = {}) {
      if (connected !== undefined) env.connected = Boolean(connected);
      if (pageVisible !== undefined) env.pageVisible = Boolean(pageVisible);
      if (oledActive !== undefined) env.oledActive = Boolean(oledActive);

      const parsed = parseCaptionMessage(raw);
      if (!parsed) return null;

      const prevPhase = payload.phase;
      const nextPhase = parsed.phase;

      if (nextPhase === 'idle') {
        payload = parsed;
        if (holdSnapshot && now < holdUntil && canDisplay()) {
          return buildViewModel(now);
        }
        clearHold();
        return buildViewModel(now);
      }

      if (isCaptionTerminalPhase(nextPhase)) {
        if (prevPhase === 'idle' || isCaptionTerminalPhase(prevPhase)) {
          sessionSeq += 1;
        }
        payload = parsed;
        if (canDisplay()) {
          const duration = captionHoldDurationMs(nextPhase);
          holdUntil = now + duration;
          holdSnapshot = { payload: parsed, sessionSeq };
        } else {
          // Do not keep stale terminal banners when the screen is off or hidden.
          clearHold();
          payload = emptyCaptionPayload();
        }
        return buildViewModel(now);
      }

      // Active streaming or injecting phase.
      const startingFresh = prevPhase === 'idle'
        || isCaptionTerminalPhase(prevPhase)
        || (nextPhase === 'listening' && (prevPhase === 'polishing' || prevPhase === 'injecting'));

      if (startingFresh) {
        sessionSeq += 1;
        clearHold();
      } else if (holdSnapshot) {
        clearHold();
      }

      payload = parsed;
      return buildViewModel(now);
    },

    setEnvironment({ connected, pageVisible, oledActive, now = Date.now() } = {}) {
      const wasDisplayable = canDisplay();
      if (connected !== undefined) env.connected = Boolean(connected);
      if (pageVisible !== undefined) env.pageVisible = Boolean(pageVisible);
      if (oledActive !== undefined) env.oledActive = Boolean(oledActive);

      if (!env.connected) {
        payload = emptyCaptionPayload();
        clearHold();
        immediateOnNextRender = false;
        return buildViewModel(now);
      }

      const nowDisplayable = canDisplay();
      if (!wasDisplayable && nowDisplayable) {
        // Woke from OLED blackout or returned to foreground while an utterance is active:
        // settle existing text immediately instead of replaying from the beginning.
        immediateOnNextRender = true;
      }
      if (!nowDisplayable && holdSnapshot) {
        clearHold();
      }
      return buildViewModel(now);
    },

    expireHold(now = Date.now()) {
      if (holdSnapshot && now >= holdUntil) {
        clearHold();
        if (isCaptionTerminalPhase(payload.phase)) {
          payload = emptyCaptionPayload();
        }
      }
      return buildViewModel(now);
    },

    reset() {
      payload = emptyCaptionPayload();
      clearHold();
      immediateOnNextRender = false;
      return hiddenViewModel('idle', 'ptt');
    },

    getViewModel(now = Date.now()) {
      return buildViewModel(now);
    },

    isPausingAutoBlackout() {
      return deriveCaptionOledPolicy({
        captionPhase: payload.phase,
        connected: env.connected,
        pageVisible: env.pageVisible,
        oledActive: env.oledActive,
      }).pauseAutoBlackout;
    },

    getPhase() {
      return payload.phase;
    },
  };
}

// Keep only the latest snapshot while ownership or PCM is still pending.
export function createCaptionInbox() {
  let pending = null;
  return {
    take(isController, pcmState, message) {
      if (message) pending = message;
      if (!isController || pcmState !== 'open') return null;
      const latest = pending;
      pending = null;
      return latest;
    },
  };
}
