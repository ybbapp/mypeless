import assert from 'node:assert/strict';
import test from 'node:test';
import { readFile } from 'node:fs/promises';
import {
  FILE_DROP_MAX_BYTES,
  MAX_BATCH_FILES,
  MAX_BATCH_TOTAL_BYTES,
  MAX_FILE_BYTES,
  extractDroppedFiles,
  fallbackFileName,
  formatFileDropError,
  hasFileDragPayload,
  sendFileOverChannel,
  validateFileBatch,
} from '../public/file-drop.js';

function createMockChannel() {
  const listeners = { message: new Set(), close: new Set(), bufferedamountlow: new Set() };
  const sent = [];
  return {
    readyState: 'open',
    bufferedAmount: 0,
    bufferedAmountLowThreshold: 0,
    sent,
    addEventListener(type, fn) {
      listeners[type]?.add(fn);
    },
    removeEventListener(type, fn) {
      listeners[type]?.delete(fn);
    },
    send(payload) {
      sent.push(payload);
    },
    emitMessage(data) {
      for (const fn of [...listeners.message]) fn({ data });
    },
    close() {
      this.readyState = 'closed';
      for (const fn of [...listeners.close]) fn();
    },
  };
}

function makeFakeFile(bytes, { name = '', type = 'image/png' } = {}) {
  const arr = bytes instanceof Uint8Array ? bytes : new TextEncoder().encode(bytes);
  return {
    name,
    type,
    size: arr.byteLength,
    async arrayBuffer() {
      return arr.buffer.slice(arr.byteOffset, arr.byteOffset + arr.byteLength);
    },
  };
}

test('hasFileDragPayload detects iOS image and standard Files drags', () => {
  assert.equal(hasFileDragPayload({ types: ['Files'] }), true);
  assert.equal(hasFileDragPayload({ types: ['public.image'] }), true);
  assert.equal(hasFileDragPayload({ items: [{ kind: 'file' }] }), true);
  assert.equal(hasFileDragPayload({ types: ['text/plain'], items: [{ kind: 'string' }] }), false);
  assert.equal(hasFileDragPayload(null), false);
});

test('extractDroppedFiles normalizes iOS nameless screenshots and item fallbacks', () => {
  const now = new Date(2026, 11, 14, 19, 25, 30);
  const f1 = makeFakeFile('abc', { name: '', type: 'image/png' });
  const extracted = extractDroppedFiles({ files: [f1] }, now);
  assert.equal(extracted.length, 1);
  assert.equal(extracted[0].name, 'screenshot-20261214-192530.png');
  assert.equal(extracted[0].mime, 'image/png');

  const f2 = makeFakeFile('pdf', { name: 'report.pdf', type: 'application/pdf' });
  const fromItems = extractDroppedFiles({
    files: [],
    items: [{ kind: 'file', getAsFile: () => f2 }],
  }, now);
  assert.equal(fromItems.length, 1);
  assert.equal(fromItems[0].name, 'report.pdf');
  assert.match(fallbackFileName('image/heic', now), /^screenshot-20261214-192530\.heic$/);
});

test('sendFileOverChannel chunks binary data, sends sha256, and resolves on Mac ack', async () => {
  const ch = createMockChannel();
  const payload = new Uint8Array(40 * 1024);
  for (let i = 0; i < payload.length; i += 1) payload[i] = i & 0xff;
  const file = makeFakeFile(payload, { name: 'ios-shot.png', type: 'image/png' });
  const progress = [];

  const origSend = ch.send.bind(ch);
  ch.send = data => {
    origSend(data);
    if (typeof data === 'string') {
      const msg = JSON.parse(data);
      if (msg.type === 'file-end') {
        queueMicrotask(() => {
          ch.emitMessage(JSON.stringify({ type: 'file-result', id: msg.id, ok: true, name: 'ios-shot.png' }));
        });
      }
    }
  };

  const res = await sendFileOverChannel(ch, file, {
    chunkBytes: 16 * 1024,
    onProgress: p => progress.push(p),
  });

  assert.equal(res.ok, true);
  assert.equal(res.name, 'ios-shot.png');
  assert.equal(ch.sent.length, 5); // start + 3 chunks (16k, 16k, 8k) + end
  const start = JSON.parse(ch.sent[0]);
  assert.equal(start.type, 'file-start');
  assert.equal(start.size, payload.byteLength);
  assert.equal(start.name, 'ios-shot.png');
  assert.equal(start.sha256.length, 64);
  assert.equal(ch.sent[1].byteLength, 16 * 1024);
  assert.equal(ch.sent[2].byteLength, 16 * 1024);
  assert.equal(ch.sent[3].byteLength, 8 * 1024);
  assert.equal(JSON.parse(ch.sent[4]).type, 'file-end');
  assert.equal(progress[progress.length - 1], 1);
});

test('sendFileOverChannel rejects oversized files and maps error codes cleanly', async () => {
  const ch = createMockChannel();
  const tooBig = {
    name: 'huge.bin',
    type: 'application/octet-stream',
    size: FILE_DROP_MAX_BYTES + 1,
    async arrayBuffer() {
      return new ArrayBuffer(FILE_DROP_MAX_BYTES + 1);
    },
  };
  const res = await sendFileOverChannel(ch, tooBig);
  assert.equal(res.ok, false);
  assert.equal(res.error, 'file_too_large');
  assert.equal(ch.sent.length, 0);
  assert.match(formatFileDropError('remote_disabled'), /允许局域网手机遥控/);
  assert.match(formatFileDropError('accessibility_required'), /辅助功能/);
});

test('validateFileBatch enforces max 9 files, >25 MiB per-file limit, >100 MiB batch cap, and empty file rejection', () => {
  assert.equal(MAX_BATCH_FILES, 9);
  assert.equal(MAX_FILE_BYTES, 25 * 1024 * 1024);
  assert.equal(MAX_BATCH_TOTAL_BYTES, 100 * 1024 * 1024);

  // 1) Truncates beyond 9 files cleanly.
  const twelve = Array.from({ length: 12 }, (_, idx) => ({ name: `p${idx + 1}.jpg`, size: 1024 }));
  const truncRes = validateFileBatch(twelve);
  assert.equal(truncRes.accepted.length, 9);
  assert.equal(truncRes.skippedCount, 0);
  assert.equal(truncRes.truncatedCount, 3);
  assert.deepEqual(truncRes.reasons, ['max_files']);

  // 2) Rejects >25 MiB per file and empty files while accepting valid items.
  const mixed = [
    { name: 'empty.txt', size: 0 },
    { name: 'too-big.bin', size: MAX_FILE_BYTES + 1 },
    { name: 'ok.png', size: 2048 },
  ];
  const mixedRes = validateFileBatch(mixed);
  assert.equal(mixedRes.accepted.length, 1);
  assert.equal(mixedRes.accepted[0].name, 'ok.png');
  assert.equal(mixedRes.skippedCount, 2);
  assert.equal(mixedRes.truncatedCount, 0);
  assert.deepEqual(mixedRes.reasons, ['empty_file', 'file_too_large']);

  // 3) Enforces <= 100 MiB cumulative total across accepted files.
  const bigBatch = Array.from({ length: 5 }, (_, idx) => ({
    name: `vid-${idx + 1}.mp4`,
    size: 22 * 1024 * 1024,
  }));
  const capRes = validateFileBatch(bigBatch);
  assert.equal(capRes.accepted.length, 4); // 88 MiB accepted; 5th would be 110 MiB > 100 MiB
  assert.equal(capRes.skippedCount, 1);
  assert.equal(capRes.truncatedCount, 0);
  assert.deepEqual(capRes.reasons, ['batch_too_large']);

  // Exact 100 MiB (4 × 25 MiB) passes; 1 extra byte is rejected.
  const exact = [
    { name: 'a.bin', size: MAX_FILE_BYTES },
    { name: 'b.bin', size: MAX_FILE_BYTES },
    { name: 'c.bin', size: MAX_FILE_BYTES },
    { name: 'd.bin', size: MAX_FILE_BYTES },
    { name: 'e.bin', size: 1 },
  ];
  const exactRes = validateFileBatch(exact);
  assert.equal(exactRes.accepted.length, 4);
  assert.equal(exactRes.skippedCount, 1);
  assert.deepEqual(exactRes.reasons, ['batch_too_large']);

  assert.match(formatFileDropError('batch_too_large'), /100 MB/);
  assert.match(formatFileDropError('max_files'), /9 个/);
});

test('file-drop.js complies with strict CSP (no innerHTML or inline style mutation)', async () => {
  const src = await readFile(new URL('../public/file-drop.js', import.meta.url), 'utf8');
  assert.equal(/innerHTML|outerHTML|insertAdjacentHTML|\.style\./.test(src), false);
});
