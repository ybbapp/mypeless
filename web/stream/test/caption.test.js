import assert from 'node:assert/strict';
import test from 'node:test';
import {
  CAPTION_CANCELLED_HOLD_MS,
  CAPTION_ERROR_HOLD_MS,
  CAPTION_MAX_LINES,
  CAPTION_MAX_MODEL_LEN,
  CAPTION_MAX_PROVIDER_LEN,
  CAPTION_MAX_STT_MODEL_LEN,
  CAPTION_MAX_TEXT_LEN,
  CAPTION_MODEL_BADGE_MAX_CHARS,
  CAPTION_PHASES,
  CAPTION_SUCCESS_HOLD_MS,
  captionHoldDurationMs,
  commonPrefixLength,
  computeCaptionLineMetrics,
  computePopStep,
  createCaptionController,
  createCaptionPopQueue,
  deriveCaptionOledPolicy,
  formatCaptionModelBadge,
  formatModelDisplayName,
  formatProviderName,
  isCaptionStreamingPhase,
  isCaptionTerminalPhase,
  isLatinWordGrapheme,
  parseCaptionMessage,
  sanitizeCaptionText,
  sanitizeMetaLabel,
  splitGraphemes,
} from '../public/caption.js';

test('parseCaptionMessage validates protocol fields and sanitizes untrusted values safely', () => {
  for (const phase of CAPTION_PHASES) {
    const parsed = parseCaptionMessage({
      type: 'caption',
      phase,
      mode: 'translate',
      partialText: '你好\r\n\r\n世界\u202e\u0007',
      polishedText: 'Hello\tworld\n\n\nline2',
      aiModel: '  gpt-4o-mini\u202e\n ',
      aiProvider: ' openai ',
      sttModel: ' Apple   Speech ',
      autoPolish: true,
    });
    assert.ok(parsed, `phase ${phase} should parse`);
    assert.equal(parsed.phase, phase);
    assert.equal(parsed.mode, 'translate');
    assert.equal(parsed.partialText, '你好\n世界');
    assert.equal(parsed.polishedText, 'Hello world\nline2');
    assert.equal(parsed.aiModel, 'gpt-4o-mini');
    assert.equal(parsed.aiProvider, 'openai');
    assert.equal(parsed.sttModel, 'Apple Speech');
    assert.equal(parsed.autoPolish, true);
  }

  // Invalid or unrelated payloads are rejected.
  for (const bad of [
    null,
    undefined,
    'caption',
    [],
    { type: 'mute', phase: 'listening' },
    { type: 'caption' },
    { type: 'caption', phase: 'unknown-phase' },
    { type: 'caption', phase: 123 },
  ]) {
    assert.equal(parseCaptionMessage(bad), null, `should reject ${JSON.stringify(bad)}`);
  }

  // Unknown mode defaults to ptt; non-string text/model fields degrade safely to empty strings.
  const coerced = parseCaptionMessage({
    type: 'caption',
    phase: 'listening',
    mode: 'invalid-mode',
    partialText: 42,
    polishedText: { nested: true },
    aiModel: null,
    aiProvider: ['openai'],
    sttModel: undefined,
    autoPolish: 0,
  });
  assert.deepEqual(coerced, {
    type: 'caption',
    phase: 'listening',
    mode: 'ptt',
    partialText: '',
    polishedText: '',
    aiModel: '',
    aiProvider: '',
    sttModel: '',
    autoPolish: false,
  });

  // Length clamping never splits surrogate pairs or emoji clusters.
  const longEmoji = '🚀'.repeat(CAPTION_MAX_TEXT_LEN + 25);
  const clampedText = sanitizeCaptionText(longEmoji);
  assert.equal(splitGraphemes(clampedText).length, CAPTION_MAX_TEXT_LEN);
  assert.ok(!clampedText.includes('\uFFFD'));

  const longModel = 'a'.repeat(CAPTION_MAX_MODEL_LEN + 30);
  assert.equal(sanitizeMetaLabel(longModel, CAPTION_MAX_MODEL_LEN).length, CAPTION_MAX_MODEL_LEN);
  const longProvider = 'p'.repeat(CAPTION_MAX_PROVIDER_LEN + 10);
  assert.equal(sanitizeMetaLabel(longProvider, CAPTION_MAX_PROVIDER_LEN).length, CAPTION_MAX_PROVIDER_LEN);
  const longStt = 's'.repeat(CAPTION_MAX_STT_MODEL_LEN + 10);
  assert.equal(sanitizeMetaLabel(longStt, CAPTION_MAX_STT_MODEL_LEN).length, CAPTION_MAX_STT_MODEL_LEN);

  // HTML-like text is preserved as plain string (never interpreted as markup).
  const xss = parseCaptionMessage({
    type: 'caption',
    phase: 'polishing',
    polishedText: '<img src=x onerror=alert(1)>',
    aiModel: '<script>alert(1)</script>',
  });
  assert.equal(xss.polishedText, '<img src=x onerror=alert(1)>');
  assert.equal(xss.aiModel, '<script>alert(1)</script>');
});

test('formatCaptionModelBadge formats AI provider/model formally, hides provider on compact/overflow, and falls back to STT model', () => {
  assert.equal(formatProviderName('openai'), 'OpenAI');
  assert.equal(formatProviderName('deepseek'), 'DeepSeek');
  assert.equal(formatProviderName('codex'), 'Codex');
  assert.equal(formatProviderName('gemini'), 'Google');
  assert.equal(formatProviderName('happeny'), 'Happeny');
  assert.equal(formatProviderName('302ai'), '302.AI');
  assert.equal(formatProviderName('omlx'), 'oMLX');
  assert.equal(formatProviderName('custom'), '');
  assert.equal(formatProviderName('custom-llm'), 'custom-llm');
  assert.equal(formatProviderName('localhost'), 'localhost');

  assert.equal(formatModelDisplayName('happeny/gpt-6-luna'), 'GPT-6 Luna');
  assert.equal(formatModelDisplayName('openai/gpt-4o-mini'), 'GPT-4o Mini');
  assert.equal(formatModelDisplayName('anthropic/claude-3.7-sonnet-20250219'), 'Claude 3.7 Sonnet');
  assert.equal(formatModelDisplayName('claude-sonnet-4-5'), 'Claude Sonnet 4.5');
  assert.equal(formatModelDisplayName('claude-opus-4-1'), 'Claude Opus 4.1');
  assert.equal(formatModelDisplayName('gemini-2.0-flash-lite'), 'Gemini 2.0 Flash Lite');
  assert.equal(formatModelDisplayName('deepseek-chat'), 'DeepSeek Chat');
  assert.equal(formatModelDisplayName('deepseek-r1'), 'DeepSeek R1');
  assert.equal(formatModelDisplayName('qwen2.5-72b-instruct'), 'Qwen 2.5 72B');
  assert.equal(formatModelDisplayName('llama-3.3-70b-instruct'), 'Llama 3.3 70B');
  assert.equal(formatModelDisplayName('glm-4-flash'), 'GLM-4 Flash');
  assert.equal(formatModelDisplayName('kimi-k2'), 'Kimi K2');
  assert.equal(formatModelDisplayName('doubao-1.5-pro'), 'Doubao 1.5 Pro');
  assert.equal(formatModelDisplayName('my-proxy/custom-default'), 'custom-default');

  // Formal Model · Provider order (model first, provider second).
  assert.deepEqual(
    formatCaptionModelBadge({
      phase: 'polishing',
      autoPolish: true,
      aiProvider: 'openai',
      aiModel: 'gpt-4o-mini',
      sttModel: 'Apple Speech',
    }),
    {
      kind: 'ai',
      text: '✦ GPT-4o Mini · OpenAI',
      ariaLabel: 'AI 模型：GPT-4o Mini · OpenAI',
    },
  );

  // Vendor-prefixed Codex and gateway models normalize cleanly.
  assert.equal(
    formatCaptionModelBadge({
      phase: 'polishing',
      autoPolish: true,
      aiProvider: 'codex',
      aiModel: 'happeny/gpt-6-luna',
    }).text,
    '✦ GPT-6 Luna · Codex',
  );
  assert.equal(
    formatCaptionModelBadge({
      phase: 'polishing',
      autoPolish: true,
      aiProvider: 'custom',
      aiModel: 'happeny/gpt-6-luna',
    }).text,
    '✦ GPT-6 Luna · Happeny',
  );
  assert.equal(
    formatCaptionModelBadge({
      phase: 'polishing',
      autoPolish: true,
      aiProvider: 'gemini',
      aiModel: 'gemini-2.5-flash',
    }).text,
    '✦ Gemini 2.5 Flash · Google',
  );
  assert.equal(
    formatCaptionModelBadge({
      phase: 'polishing',
      autoPolish: true,
      aiProvider: 'openai',
      aiModel: 'openai/gpt-4o-mini',
    }).text,
    '✦ GPT-4o Mini · OpenAI',
  );

  // Explicit compact: true hides "· Provider Name" while preserving formal model name.
  assert.deepEqual(
    formatCaptionModelBadge({
      phase: 'polishing',
      autoPolish: true,
      aiProvider: 'openai',
      aiModel: 'gpt-4o-mini',
      compact: true,
    }),
    {
      kind: 'ai',
      text: '✦ GPT-4o Mini',
      ariaLabel: 'AI 模型：GPT-4o Mini',
    },
  );

  // Exceeding compact character budget (default 28 or custom maxChars) auto-hides "· Provider Name".
  assert.equal(CAPTION_MODEL_BADGE_MAX_CHARS, 28);
  assert.equal(
    formatCaptionModelBadge({
      phase: 'polishing',
      autoPolish: true,
      aiProvider: 'openrouter',
      aiModel: 'anthropic/claude-3.7-sonnet-20250219',
    }).text,
    '✦ Claude 3.7 Sonnet',
  );
  assert.equal(
    formatCaptionModelBadge({
      phase: 'polishing',
      autoPolish: true,
      aiProvider: 'openrouter',
      aiModel: 'anthropic/claude-3.7-sonnet-20250219',
      maxChars: 40,
    }).text,
    '✦ Claude 3.7 Sonnet · OpenRouter',
  );

  // Model only.
  assert.equal(
    formatCaptionModelBadge({
      phase: 'listening',
      autoPolish: true,
      aiModel: 'gpt-4o-mini',
    }).text,
    '✦ GPT-4o Mini',
  );

  // autoPolish off & no aiModel -> falls back to sttModel.
  assert.deepEqual(
    formatCaptionModelBadge({
      phase: 'listening',
      mode: 'ptt',
      autoPolish: false,
      aiModel: '',
      sttModel: 'Apple Speech',
    }),
    {
      kind: 'stt',
      text: 'Apple Speech',
      ariaLabel: '语音识别：Apple Speech',
    },
  );

  // autoPolish off in ptt listening prefers STT model when sttModel is available.
  assert.equal(
    formatCaptionModelBadge({
      phase: 'listening',
      mode: 'ptt',
      autoPolish: false,
      aiModel: 'gpt-4o-mini',
      sttModel: 'Apple Speech',
    }).kind,
    'stt',
  );

  // Translate mode still shows AI model even if autoPolish flag is false.
  assert.equal(
    formatCaptionModelBadge({
      phase: 'listening',
      mode: 'translate',
      autoPolish: false,
      aiModel: 'gpt-4o-mini',
      aiProvider: 'openai',
      sttModel: 'Apple Speech',
    }).text,
    '✦ GPT-4o Mini · OpenAI',
  );

  // Empty metadata yields kind: none.
  assert.deepEqual(formatCaptionModelBadge({}), { kind: 'none', text: '', ariaLabel: '' });
});

test('grapheme splitting, common-prefix diff, and pop queue handle CJK, English, Emoji, and STT revisions', () => {
  const mixed = splitGraphemes('你好 Hi 🚀👨‍👩‍👧‍👦👍🏽🇨🇳!');
  assert.deepEqual(mixed, ['你', '好', ' ', 'H', 'i', ' ', '🚀', '👨‍👩‍👧‍👦', '👍🏽', '🇨🇳', '!']);
  assert.equal(isLatinWordGrapheme('A'), true);
  assert.equal(isLatinWordGrapheme('9'), true);
  assert.equal(isLatinWordGrapheme('-'), true);
  assert.equal(isLatinWordGrapheme('你'), false);
  assert.equal(isLatinWordGrapheme(' '), false);
  assert.equal(isLatinWordGrapheme('🚀'), false);

  assert.equal(commonPrefixLength(['我', '想', '去', '公', '元'], ['我', '想', '去', '公', '园', '玩']), 4);

  const queue = createCaptionPopQueue();

  // Initial streaming text pops grapheme-by-grapheme.
  const d1 = queue.setTarget('我想去公元🚀');
  assert.equal(d1.prefixLength, 0);
  assert.equal(d1.truncated, false);
  assert.equal(d1.pendingCount, 6);

  const popped = [];
  for (let i = 0; i < 6; i++) {
    const step = queue.step();
    assert.equal(step.newlyPopped.length, 1);
    popped.push(step.newlyPopped[0]);
  }
  assert.deepEqual(popped, ['我', '想', '去', '公', '元', '🚀']);
  assert.equal(queue.snapshot().displayedText, '我想去公元🚀');

  // Mid-utterance STT revision preserves common prefix "我想去公" without replaying it.
  const d2 = queue.setTarget('我想去公园玩🎉');
  assert.equal(d2.prefixLength, 4);
  assert.equal(d2.truncated, true);
  assert.equal(d2.displayedText, '我想去公');
  assert.equal(d2.pendingCount, 3);

  const revisedPop = [];
  while (true) {
    const step = queue.step();
    revisedPop.push(...step.newlyPopped);
    if (step.done) break;
  }
  assert.deepEqual(revisedPop, ['园', '玩', '🎉']);
  assert.equal(queue.snapshot().displayedText, '我想去公园玩🎉');

  // Revision that shortens text cleanly truncates with zero pending chars.
  const d3 = queue.setTarget('我想去');
  assert.equal(d3.prefixLength, 3);
  assert.equal(d3.truncated, true);
  assert.equal(d3.pendingCount, 0);
  assert.equal(d3.displayedText, '我想去');

  // Adaptive pacing speeds up for larger backlogs.
  assert.equal(computePopStep(3).count, 1);
  assert.equal(computePopStep(3).delayMs, 36);
  assert.equal(computePopStep(12).delayMs, 24);
  assert.equal(computePopStep(25).delayMs, 16);
  assert.ok(computePopStep(60).count >= 2);
  assert.equal(computePopStep(20, { reducedMotion: true }).count, 20);
  assert.equal(computePopStep(20, { reducedMotion: true }).delayMs, 0);

  // Reduced motion snaps immediately.
  const reducedQueue = createCaptionPopQueue({ reducedMotion: true });
  const dr = reducedQueue.setTarget('立即展示全部内容✨');
  assert.equal(dr.immediate, true);
  assert.equal(dr.pendingCount, 0);
  assert.equal(dr.displayedText, '立即展示全部内容✨');
});

test('computeCaptionLineMetrics computes whole-line scroll offsets for 3-line viewport', () => {
  assert.equal(CAPTION_MAX_LINES, 3);
  assert.deepEqual(computeCaptionLineMetrics({ contentHeight: 0, lineHeight: 28 }), {
    totalLines: 0,
    scrollLines: 0,
    scrollTop: 0,
    hasScrolled: false,
  });
  assert.deepEqual(computeCaptionLineMetrics({ contentHeight: 28, lineHeight: 28 }), {
    totalLines: 1,
    scrollLines: 0,
    scrollTop: 0,
    hasScrolled: false,
  });
  assert.deepEqual(computeCaptionLineMetrics({ contentHeight: 84, lineHeight: 28 }), {
    totalLines: 3,
    scrollLines: 0,
    scrollTop: 0,
    hasScrolled: false,
  });
  // Small subpixel rounding above 3 lines must not prematurely trigger scroll.
  assert.deepEqual(computeCaptionLineMetrics({ contentHeight: 87, lineHeight: 28 }), {
    totalLines: 3,
    scrollLines: 0,
    scrollTop: 0,
    hasScrolled: false,
  });
  // Line 4 shifts up by exactly 1 line height.
  assert.deepEqual(computeCaptionLineMetrics({ contentHeight: 112, lineHeight: 28 }), {
    totalLines: 4,
    scrollLines: 1,
    scrollTop: 28,
    hasScrolled: true,
  });
  // Line 5 shifts up by exactly 2 line heights.
  assert.deepEqual(computeCaptionLineMetrics({ contentHeight: 140, lineHeight: 28 }), {
    totalLines: 5,
    scrollLines: 2,
    scrollTop: 56,
    hasScrolled: true,
  });
  // Long 10-line dictation shifts by 7 lines.
  assert.deepEqual(computeCaptionLineMetrics({ contentHeight: 280, lineHeight: 28 }), {
    totalLines: 10,
    scrollLines: 7,
    scrollTop: 196,
    hasScrolled: true,
  });
});

test('caption controller coordinates streaming, AI thinking/polish transition, success hold, and OLED blackout', () => {
  assert.equal(isCaptionStreamingPhase('listening'), true);
  assert.equal(isCaptionStreamingPhase('transcribing'), true);
  assert.equal(isCaptionStreamingPhase('polishing'), true);
  assert.equal(isCaptionStreamingPhase('success'), false);
  assert.equal(isCaptionTerminalPhase('success'), true);
  assert.equal(isCaptionTerminalPhase('cancelled'), true);
  assert.equal(isCaptionTerminalPhase('error'), true);
  assert.equal(captionHoldDurationMs('success'), CAPTION_SUCCESS_HOLD_MS);
  assert.equal(captionHoldDurationMs('cancelled'), CAPTION_CANCELLED_HOLD_MS);
  assert.equal(captionHoldDurationMs('error'), CAPTION_ERROR_HOLD_MS);

  // OLED policy invariant: never wakes OLED, pauses auto-blackout only when lit & streaming.
  assert.deepEqual(
    deriveCaptionOledPolicy({ captionPhase: 'polishing', connected: true, pageVisible: true, oledActive: false }),
    { canRender: true, pauseAutoBlackout: true, shouldWakeOled: false },
  );
  assert.deepEqual(
    deriveCaptionOledPolicy({ captionPhase: 'polishing', connected: true, pageVisible: true, oledActive: true }),
    { canRender: false, pauseAutoBlackout: false, shouldWakeOled: false },
  );
  assert.deepEqual(
    deriveCaptionOledPolicy({ captionPhase: 'success', connected: true, pageVisible: true, oledActive: false }),
    { canRender: true, pauseAutoBlackout: false, shouldWakeOled: false },
  );

  const ctrl = createCaptionController();
  let t = 10_000;

  // 1. Listening (empty) shows placeholder and pauses 30s auto-blackout.
  const vm1 = ctrl.applyMessage(
    {
      type: 'caption',
      phase: 'listening',
      mode: 'ptt',
      partialText: '',
      polishedText: '',
      aiModel: 'gpt-4o-mini',
      aiProvider: 'openai',
      sttModel: 'Apple Speech',
      autoPolish: true,
    },
    { now: t, connected: true, pageVisible: true, oledActive: false },
  );
  assert.equal(vm1.visible, true);
  assert.equal(vm1.tone, 'listening');
  assert.equal(vm1.textMode, 'placeholder');
  assert.equal(vm1.badgeLabel, '正在聆听');
  assert.equal(vm1.modelBadge.text, '✦ GPT-4o Mini · OpenAI');
  assert.equal(vm1.pauseAutoBlackout, true);
  assert.equal(vm1.shouldWakeOled, false);

  // 2. Partial STT text streams in; transcribing keeps the same streamKey so prefix never replays.
  t += 200;
  const vm2 = ctrl.applyMessage(
    {
      type: 'caption',
      phase: 'listening',
      mode: 'ptt',
      partialText: '今天天气不错',
      polishedText: '',
      aiModel: 'gpt-4o-mini',
      aiProvider: 'openai',
      sttModel: 'Apple Speech',
      autoPolish: true,
    },
    { now: t },
  );
  assert.equal(vm2.textMode, 'stream');
  assert.equal(vm2.cursorStyle, 'stt');
  assert.equal(vm2.text, '今天天气不错');

  t += 200;
  const vm3 = ctrl.applyMessage(
    {
      type: 'caption',
      phase: 'transcribing',
      mode: 'ptt',
      partialText: '今天天气不错我想出门',
      polishedText: '',
      aiModel: 'gpt-4o-mini',
      aiProvider: 'openai',
      sttModel: 'Apple Speech',
      autoPolish: true,
    },
    { now: t },
  );
  assert.equal(vm3.streamKey, vm2.streamKey, 'listening -> transcribing must keep streamKey');
  assert.equal(vm3.pauseAutoBlackout, true);

  // 3. Polishing before first AI token: soft preview of partialText + thinking dots + AI model.
  t += 200;
  const vm4 = ctrl.applyMessage(
    {
      type: 'caption',
      phase: 'polishing',
      mode: 'ptt',
      partialText: '今天天气不错我想出门',
      polishedText: '',
      aiModel: 'gpt-4o-mini',
      aiProvider: 'openai',
      sttModel: 'Apple Speech',
      autoPolish: true,
    },
    { now: t },
  );
  assert.equal(vm4.tone, 'thinking');
  assert.equal(vm4.textMode, 'preview');
  assert.equal(vm4.showThinkingDots, true);
  assert.equal(vm4.text, '今天天气不错我想出门');
  assert.equal(vm4.cursorStyle, 'none');
  assert.equal(vm4.immediate, true);
  assert.equal(vm4.pauseAutoBlackout, true);

  // 4. First AI polished token switches streamKey and enters AI streaming mode with AI cursor.
  t += 250;
  const vm5 = ctrl.applyMessage(
    {
      type: 'caption',
      phase: 'polishing',
      mode: 'ptt',
      partialText: '今天天气不错我想出门',
      polishedText: '今天天气很好，',
      aiModel: 'gpt-4o-mini',
      aiProvider: 'openai',
      sttModel: 'Apple Speech',
      autoPolish: true,
    },
    { now: t },
  );
  assert.equal(vm5.tone, 'polishing');
  assert.equal(vm5.textMode, 'stream');
  assert.equal(vm5.cursorStyle, 'ai');
  assert.equal(vm5.showThinkingDots, false);
  assert.notEqual(vm5.streamKey, vm3.streamKey);
  assert.equal(vm5.pauseAutoBlackout, true);

  // 5. Success keeps the same AI streamKey, resumes auto-blackout, and holds for 3.5s even if idle follows.
  t += 400;
  const vm6 = ctrl.applyMessage(
    {
      type: 'caption',
      phase: 'success',
      mode: 'ptt',
      partialText: '今天天气不错我想出门',
      polishedText: '今天天气很好，我想出门散步。',
      aiModel: 'gpt-4o-mini',
      aiProvider: 'openai',
      sttModel: 'Apple Speech',
      autoPolish: true,
    },
    { now: t },
  );
  assert.equal(vm6.visible, true);
  assert.equal(vm6.tone, 'success');
  assert.equal(vm6.badgeLabel, '润色完成');
  assert.equal(vm6.streamKey, vm5.streamKey);
  assert.equal(vm6.pauseAutoBlackout, false);
  assert.equal(vm6.holdRemainingMs, CAPTION_SUCCESS_HOLD_MS);

  // Backend resets to idle 300ms later -> still holds success card!
  t += 300;
  const vmIdleDuringHold = ctrl.applyMessage({ type: 'caption', phase: 'idle' }, { now: t });
  assert.equal(vmIdleDuringHold.visible, true);
  assert.equal(vmIdleDuringHold.tone, 'success');
  assert.equal(vmIdleDuringHold.holdRemainingMs, CAPTION_SUCCESS_HOLD_MS - 300);

  // After 3.5s expires -> collapses cleanly.
  t += CAPTION_SUCCESS_HOLD_MS;
  const vmExpired = ctrl.expireHold(t);
  assert.equal(vmExpired.visible, false);
  assert.equal(vmExpired.tone, 'idle');

  // 6. Translate mode badges & cancelled/error short feedback.
  t += 100;
  const vmTrans = ctrl.applyMessage(
    {
      type: 'caption',
      phase: 'polishing',
      mode: 'translate',
      partialText: '你好世界',
      polishedText: 'Hello, world!',
      aiModel: 'claude-3-5-haiku',
      aiProvider: 'anthropic',
      autoPolish: true,
    },
    { now: t },
  );
  assert.equal(vmTrans.badgeLabel, 'AI 翻译中');
  assert.equal(vmTrans.modelBadge.text, '✦ Claude 3.5 Haiku · Anthropic');

  t += 100;
  const vmCancel = ctrl.applyMessage({ type: 'caption', phase: 'cancelled' }, { now: t });
  assert.equal(vmCancel.visible, true);
  assert.equal(vmCancel.tone, 'cancelled');
  assert.equal(vmCancel.textMode, 'feedback');
  assert.equal(vmCancel.holdRemainingMs, CAPTION_CANCELLED_HOLD_MS);

  t += 100;
  const vmErr = ctrl.applyMessage({ type: 'caption', phase: 'error' }, { now: t });
  assert.equal(vmErr.visible, true);
  assert.equal(vmErr.tone, 'error');
  assert.equal(vmErr.holdRemainingMs, CAPTION_ERROR_HOLD_MS);

  // 7. OLED blackout active: incoming captions stay completely hidden and never wake OLED.
  t += 100;
  const vmOled = ctrl.setEnvironment({ oledActive: true, now: t });
  assert.equal(vmOled.visible, false);
  assert.equal(vmOled.pauseAutoBlackout, false);

  t += 100;
  const vmWhileOled = ctrl.applyMessage(
    {
      type: 'caption',
      phase: 'polishing',
      mode: 'ptt',
      partialText: '黑屏期间的语音',
      polishedText: '黑屏期间的润色文本',
      aiModel: 'gpt-4o-mini',
      autoPolish: true,
    },
    { now: t },
  );
  assert.equal(vmWhileOled.visible, false);
  assert.equal(vmWhileOled.shouldWakeOled, false);
  assert.equal(vmWhileOled.pauseAutoBlackout, false);

  // User wakes OLED while Mac is still polishing -> snaps settled text immediately & pauses auto-blackout.
  t += 100;
  const vmWake = ctrl.setEnvironment({ oledActive: false, now: t });
  assert.equal(vmWake.visible, true);
  assert.equal(vmWake.tone, 'polishing');
  assert.equal(vmWake.text, '黑屏期间的润色文本');
  assert.equal(vmWake.immediate, true);
  assert.equal(vmWake.pauseAutoBlackout, true);

  // Subsequent token after wake pops normally (immediate: false).
  t += 100;
  const vmAfterWake = ctrl.applyMessage(
    {
      type: 'caption',
      phase: 'polishing',
      mode: 'ptt',
      partialText: '黑屏期间的语音',
      polishedText: '黑屏期间的润色文本继续输出',
      aiModel: 'gpt-4o-mini',
      autoPolish: true,
    },
    { now: t },
  );
  assert.equal(vmAfterWake.immediate, false);

  // Terminal phase completing during OLED blackout must NOT flash a stale banner when user wakes later.
  t += 100;
  ctrl.setEnvironment({ oledActive: true, now: t });
  t += 100;
  ctrl.applyMessage(
    { type: 'caption', phase: 'success', polishedText: '旧结果' },
    { now: t },
  );
  t += 500;
  const vmWakeAfterDone = ctrl.setEnvironment({ oledActive: false, now: t });
  assert.equal(vmWakeAfterDone.visible, false);

  // 8. Disconnect clears caption immediately.
  t += 100;
  ctrl.applyMessage({ type: 'caption', phase: 'listening', partialText: '正在说话' }, { now: t });
  const vmDisconnect = ctrl.setEnvironment({ connected: false, now: t + 50 });
  assert.equal(vmDisconnect.visible, false);
  assert.equal(ctrl.getPhase(), 'idle');
});

test('caption controller respects explicit canSkipPolish: false in polishing phase and keeps legacy fallback', () => {
  const ctrl = createCaptionController();
  let t = 1000;

  // Explicit false in polishing (before and after polishedText arrives) hides skip button.
  const vmThinkingBlocked = ctrl.applyMessage(
    { type: 'caption', phase: 'polishing', partialText: '原文', canSkipPolish: false },
    { now: t, connected: true, pageVisible: true, oledActive: false },
  );
  assert.equal(vmThinkingBlocked.canSkipPolish, false);

  t += 100;
  const vmStreamingBlocked = ctrl.applyMessage(
    { type: 'caption', phase: 'polishing', partialText: '原文', polishedText: '润色', canSkipPolish: false },
    { now: t },
  );
  assert.equal(vmStreamingBlocked.canSkipPolish, false);

  // Explicit true enables skip button.
  t += 100;
  const vmExplicitTrue = ctrl.applyMessage(
    { type: 'caption', phase: 'polishing', partialText: '原文', polishedText: '润色中', canSkipPolish: true },
    { now: t },
  );
  assert.equal(vmExplicitTrue.canSkipPolish, true);

  // Legacy payload omitting canSkipPolish during polishing still defaults to true.
  t += 100;
  const vmLegacyThinking = ctrl.applyMessage(
    { type: 'caption', phase: 'polishing', partialText: '旧版服务端' },
    { now: t },
  );
  assert.equal(vmLegacyThinking.canSkipPolish, true);

  t += 100;
  const vmLegacyStreaming = ctrl.applyMessage(
    { type: 'caption', phase: 'polishing', partialText: '旧版服务端', polishedText: '旧版润色' },
    { now: t },
  );
  assert.equal(vmLegacyStreaming.canSkipPolish, true);
});
