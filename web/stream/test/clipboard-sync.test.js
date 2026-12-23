import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import {
  CLIPBOARD_DEFAULT_MAX_HISTORY,
  CLIPBOARD_HANDOFF_HINT,
  CLIPBOARD_MAX_PREVIEW_LEN,
  buildClipboardPushMessage,
  buildClipboardSetModeMessage,
  createClipboardSyncController,
  parseClipboardSyncMessage,
  sha256Hex,
} from '../public/clipboard-sync.js';

test('sha256Hex matches Node crypto SHA-256 across empty, ASCII, CJK, emoji, and multi-block inputs', () => {
  const samples = [
    '',
    'hello world',
    '你好，Mypeless 剪贴板同步 🚀',
    'x'.repeat(55),
    'x'.repeat(56),
    'x'.repeat(64),
    '多字节跨块测试🎯'.repeat(20),
  ];
  for (const sample of samples) {
    const expected = createHash('sha256').update(sample, 'utf8').digest('hex');
    assert.equal(sha256Hex(sample), expected, `mismatch for length ${sample.length}`);
  }
});

test('parseClipboardSyncMessage parses sync/offer/history messages and sanitizes untrusted metadata', () => {
  assert.equal(parseClipboardSyncMessage(null), null);
  assert.equal(parseClipboardSyncMessage({ type: 'unknown', text: 'a' }), null);
  assert.equal(parseClipboardSyncMessage({ type: 'clipboard-sync', text: '' }), null);

  const syncMsg = parseClipboardSyncMessage({
    type: 'clipboard-sync',
    id: 'clip-1',
    text: '第一行\n第二行\u0000',
    originDeviceId: 'mac-office',
    originName: '  Evlic MacBook\u202E  ',
    originPlatform: 'macOS',
    createdAtMs: 1700000000000,
    mode: 'smart',
    autoWrite: true,
  });
  assert.equal(syncMsg.type, 'clipboard-sync');
  assert.equal(syncMsg.id, 'clip-1');
  assert.equal(syncMsg.text, '第一行\n第二行');
  assert.equal(syncMsg.sha256, sha256Hex('第一行\n第二行'));
  assert.equal(syncMsg.preview, '第一行 第二行');
  assert.equal(syncMsg.originDeviceId, 'mac-office');
  assert.equal(syncMsg.originName, 'Evlic MacBook');
  assert.equal(syncMsg.originPlatform, 'macos');
  assert.equal(syncMsg.mode, 'smart');
  assert.equal(syncMsg.autoWrite, true);

  // clipboard-offer may carry preview + sha256 even without full text, and clamps preview length.
  const offerMsg = parseClipboardSyncMessage({
    type: 'clipboard-offer',
    sha256: sha256Hex('secret-preview').toUpperCase(),
    preview: '长预览'.repeat(100),
    originPlatform: 'bad-os',
    createdAtMs: -5,
  });
  assert.equal(offerMsg.type, 'clipboard-offer');
  assert.equal(offerMsg.sha256, sha256Hex('secret-preview'));
  assert.equal(Array.from(offerMsg.preview).length, CLIPBOARD_MAX_PREVIEW_LEN);
  assert.equal(offerMsg.originPlatform, 'unknown');
  assert.equal(offerMsg.createdAtMs, 0);

  // clipboard-history deduplicates duplicate sha256 entries keeping newest first.
  const histMsg = parseClipboardSyncMessage({
    type: 'clipboard-history',
    mode: 'auto',
    items: [
      { id: 'h1', text: 'alpha' },
      { id: 'h2', text: 'beta' },
      { id: 'h3', text: 'alpha' },
      { id: 'bad', text: '' },
    ],
  });
  assert.equal(histMsg.type, 'clipboard-history');
  assert.equal(histMsg.mode, 'auto');
  assert.equal(histMsg.items.length, 2);
  assert.equal(histMsg.items[0].id, 'h1');
  assert.equal(histMsg.items[1].id, 'h2');
});

test('buildClipboardPushMessage validates non-empty text, computes sha256, and sanitizes originName', () => {
  assert.equal(buildClipboardPushMessage({ text: '' }), null);
  assert.equal(buildClipboardPushMessage({ text: '\u0000' }), null);
  assert.equal(buildClipboardPushMessage({ text: 123 }), null);

  const msg = buildClipboardPushMessage({
    text: '复制到 Mac',
    originName: ' iPhone 16 Pro\u0007 ',
    manual: true,
  });
  assert.deepEqual(msg, {
    type: 'clipboard-push',
    text: '复制到 Mac',
    sha256: sha256Hex('复制到 Mac'),
    originName: 'iPhone 16 Pro',
    manual: true,
  });
});

test('createClipboardSyncController maintains 10-item deduplicated ring buffer with top promotion', async () => {
  const ctrl = createClipboardSyncController({
    mode: 'manual',
    maxHistory: CLIPBOARD_DEFAULT_MAX_HISTORY,
  });

  for (let i = 1; i <= 12; i += 1) {
    await ctrl.handleMessage({
      type: 'clipboard-sync',
      id: `item-${i}`,
      text: `clip-${i}`,
      originPlatform: 'macos',
    });
  }

  let st = ctrl.getState();
  assert.equal(st.history.length, 10);
  assert.equal(st.history[0].text, 'clip-12');
  assert.equal(st.history[9].text, 'clip-3');
  assert.equal(st.latestOffer.text, 'clip-12');

  // Re-receiving an existing sha256 promotes it to index 0 without duplicating.
  await ctrl.handleMessage({
    type: 'clipboard-sync',
    id: 'item-5-again',
    text: 'clip-5',
    originPlatform: 'macos',
  });
  st = ctrl.getState();
  assert.equal(st.history.length, 10);
  assert.equal(st.history[0].text, 'clip-5');
  assert.equal(st.history.filter(x => x.text === 'clip-5').length, 1);
});

test('createClipboardSyncController supports smart/auto/manual/off modes and silent Handoff deduplication', async () => {
  let clockMs = 10_000;
  const applied = [];
  const pushed = [];
  let shouldRejectApply = false;

  const ctrl = createClipboardSyncController({
    mode: 'smart',
    deviceId: 'iphone-1',
    originName: 'My iPhone',
    clientPlatform: 'ios',
    handoffWindowMs: 15_000,
    now: () => clockMs,
    onPush: msg => { pushed.push(msg); return true; },
    onApplyClipboard: async text => {
      if (shouldRejectApply) throw new Error('NotAllowedError');
      applied.push(text);
      return true;
    },
    onReadClipboard: async () => '来自手机本机剪贴板',
  });

  // 1. Smart mode with macOS origin flags Handoff hint and exposes Offer when autoWrite is false.
  const res1 = await ctrl.handleMessage({
    type: 'clipboard-sync',
    text: 'Mac 剪贴板文本',
    originDeviceId: 'mac-1',
    originPlatform: 'macos',
    autoWrite: false,
  });
  assert.equal(res1.action, 'offer');
  assert.equal(applied.length, 0);
  assert.equal(ctrl.getState().hasOffer, true);
  assert.equal(ctrl.getState().handoffConflict, true);
  assert.equal(ctrl.getState().handoffHint, CLIPBOARD_HANDOFF_HINT);

  // One-tap copy Offer to local clipboard records local hash & clears Offer.
  const copyRes = await ctrl.copyOfferToLocal();
  assert.equal(copyRes.ok, true);
  assert.deepEqual(applied, ['Mac 剪贴板文本']);
  assert.equal(ctrl.getState().hasOffer, false);

  // 2. Handoff / echo dedup: same hash arriving within window silently dedupes with NO offer and NO re-write.
  clockMs += 2000;
  const dedupRes = await ctrl.handleMessage({
    type: 'clipboard-sync',
    text: 'Mac 剪贴板文本',
    originDeviceId: 'mac-1',
    originPlatform: 'macos',
    autoWrite: true,
  });
  assert.equal(dedupRes.action, 'deduped');
  assert.equal(dedupRes.deduped, true);
  assert.equal(applied.length, 1);
  assert.equal(ctrl.getState().hasOffer, false);

  // Explicit local Handoff detection also suppresses remote prompt & write-back.
  ctrl.recordLocalClipboard('Handoff 已经同步过');
  const handoffDedup = await ctrl.handleMessage({
    type: 'clipboard-sync',
    text: 'Handoff 已经同步过',
    originDeviceId: 'mac-1',
    originPlatform: 'macos',
    autoWrite: true,
  });
  assert.equal(handoffDedup.action, 'deduped');
  assert.equal(applied.length, 1);
  assert.equal(ctrl.getState().hasOffer, false);

  // 3. Auto mode writes automatically; if browser blocks clipboard write, degrades to one-tap Offer bar.
  assert.equal(ctrl.setMode('auto'), true);
  const autoOk = await ctrl.handleMessage({
    type: 'clipboard-sync',
    text: '自动写入内容',
    originDeviceId: 'mac-1',
    originPlatform: 'macos',
  });
  assert.equal(autoOk.action, 'auto-applied');
  assert.deepEqual(applied, ['Mac 剪贴板文本', '自动写入内容']);
  assert.equal(ctrl.getState().hasOffer, false);

  shouldRejectApply = true;
  const autoFallback = await ctrl.handleMessage({
    type: 'clipboard-sync',
    text: 'iOS 后台受限内容',
    originDeviceId: 'mac-1',
    originPlatform: 'macos',
  });
  assert.equal(autoFallback.action, 'offer-fallback');
  assert.equal(ctrl.getState().hasOffer, true);
  assert.equal(ctrl.getState().latestOffer.text, 'iOS 后台受限内容');
  shouldRejectApply = false;

  // 4. One-tap push local clipboard to desktop & echo suppression on return.
  const pushRes = await ctrl.pushLocalClipboard();
  assert.equal(pushRes.ok, true);
  assert.equal(pushed.length, 1);
  assert.equal(pushed[0].text, '来自手机本机剪贴板');
  assert.equal(pushed[0].manual, true);

  const echoRes = await ctrl.handleMessage({
    type: 'clipboard-sync',
    text: '来自手机本机剪贴板',
    originDeviceId: 'iphone-1',
    originPlatform: 'ios',
  });
  assert.equal(echoRes.action, 'deduped');
  assert.equal(applied.length, 2);

  // Copy any history item by sha256 or id.
  const histCopy = await ctrl.copyHistoryItemToLocal(sha256Hex('iOS 后台受限内容'));
  assert.equal(histCopy.ok, true);
  assert.equal(applied[applied.length - 1], 'iOS 后台受限内容');

  // 5. Off mode blocks incoming sync/offers and outgoing pushes.
  assert.equal(ctrl.setMode('off'), true);
  const offRecv = await ctrl.handleMessage({
    type: 'clipboard-sync',
    text: '已关闭不应处理',
    originDeviceId: 'mac-1',
    originPlatform: 'macos',
  });
  assert.equal(offRecv.action, 'off');
  assert.equal(ctrl.getState().hasOffer, false);
  assert.equal(ctrl.pushText('不应推送').ok, false);
});

test('buildClipboardSetModeMessage validates smart/auto/manual/off modes and rejects invalid values', () => {
  assert.deepEqual(buildClipboardSetModeMessage('smart'), { type: 'clipboard-set-mode', mode: 'smart' });
  assert.deepEqual(buildClipboardSetModeMessage('AUTO'), { type: 'clipboard-set-mode', mode: 'auto' });
  assert.deepEqual(buildClipboardSetModeMessage(' manual '), { type: 'clipboard-set-mode', mode: 'manual' });
  assert.deepEqual(buildClipboardSetModeMessage('off'), { type: 'clipboard-set-mode', mode: 'off' });

  assert.equal(buildClipboardSetModeMessage(''), null);
  assert.equal(buildClipboardSetModeMessage('invalid'), null);
  assert.equal(buildClipboardSetModeMessage(null), null);
  assert.equal(buildClipboardSetModeMessage(undefined), null);
  assert.equal(buildClipboardSetModeMessage(123), null);
});

test('clipboard-history and clipboard-sync from Mac update controller mode accurately', async () => {
  const ctrl = createClipboardSyncController({ mode: 'smart', clientPlatform: 'android' });
  assert.equal(ctrl.getState().mode, 'smart');

  const histRes = await ctrl.handleMessage({
    type: 'clipboard-history',
    mode: 'manual',
    items: [{ id: 'h1', text: 'from mac', originPlatform: 'macos' }],
  });
  assert.equal(histRes.action, 'history');
  assert.equal(ctrl.getState().mode, 'manual');

  const syncRes = await ctrl.handleMessage({
    type: 'clipboard-sync',
    id: 's1',
    text: 'switched to auto',
    originPlatform: 'macos',
    mode: 'auto',
  });
  assert.equal(syncRes.action, 'auto-applied');
  assert.equal(ctrl.getState().mode, 'auto');

  const offRes = await ctrl.handleMessage({
    type: 'clipboard-sync',
    id: 's2',
    text: 'disabled remotely',
    originPlatform: 'macos',
    mode: 'off',
  });
  assert.equal(offRes.action, 'off');
  assert.equal(ctrl.getState().mode, 'off');

  // Mac re-enabling mode via clipboard-history restores active mode.
  await ctrl.handleMessage({
    type: 'clipboard-history',
    mode: 'smart',
    items: [],
  });
  assert.equal(ctrl.getState().mode, 'smart');
});

test('clipboard-sync.js strictly complies with CSP (no innerHTML or inline style mutation)', async () => {
  const src = await readFile(new URL('../public/clipboard-sync.js', import.meta.url), 'utf8');
  assert.equal(/innerHTML|outerHTML|insertAdjacentHTML|\.style\.|setAttribute\(\s*['"]style['"]/.test(src), false);
});
