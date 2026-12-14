export const FILE_DROP_MAX_BYTES = 25 * 1024 * 1024;
export const FILE_DROP_CHUNK_BYTES = 16 * 1024;
export const FILE_DROP_HIGH_WATER = 256 * 1024;
export const FILE_DROP_ACK_TIMEOUT_MS = 15000;

const MIME_EXT_MAP = Object.freeze({
  'image/png': '.png',
  'image/jpeg': '.jpg',
  'image/jpg': '.jpg',
  'image/gif': '.gif',
  'image/webp': '.webp',
  'image/heic': '.heic',
  'image/heif': '.heif',
  'image/tiff': '.tiff',
  'application/pdf': '.pdf',
  'text/plain': '.txt',
  'application/zip': '.zip',
});

const FILE_DRAG_TYPES = new Set([
  'Files',
  'public.image',
  'public.file-url',
  'application/x-moz-file',
]);

export function hasFileDragPayload(dataTransfer) {
  if (!dataTransfer) return false;
  const items = dataTransfer.items;
  if (items && typeof items.length === 'number') {
    for (let i = 0; i < items.length; i += 1) {
      if (items[i]?.kind === 'file') return true;
    }
  }
  const types = dataTransfer.types;
  if (types) {
    for (let i = 0; i < types.length; i += 1) {
      if (FILE_DRAG_TYPES.has(types[i])) return true;
    }
  }
  return Boolean(dataTransfer.files && dataTransfer.files.length > 0);
}

export function fallbackFileName(mime = '', now = new Date()) {
  const baseMime = String(mime || '').split(';')[0].trim().toLowerCase();
  const ext = MIME_EXT_MAP[baseMime] ?? '';
  const pad = n => String(n).padStart(2, '0');
  const stamp = `${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}-${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`;
  if (baseMime.startsWith('image/')) {
    return `screenshot-${stamp}${ext || '.png'}`;
  }
  return `file-${stamp}${ext}`;
}

export function normalizeDroppedFile(file, now = new Date()) {
  if (!file || typeof file.arrayBuffer !== 'function') return null;
  const mime = typeof file.type === 'string' ? file.type.trim() : '';
  const rawName = typeof file.name === 'string' ? file.name.trim() : '';
  const name = rawName || fallbackFileName(mime, now);
  const size = Number.isFinite(file.size) ? file.size : 0;
  return { file, name, mime, size };
}

export function extractDroppedFiles(dataTransfer, now = new Date()) {
  if (!dataTransfer) return [];
  const raw = [];
  if (dataTransfer.files && dataTransfer.files.length > 0) {
    for (let i = 0; i < dataTransfer.files.length; i += 1) {
      if (dataTransfer.files[i]) raw.push(dataTransfer.files[i]);
    }
  } else if (dataTransfer.items && dataTransfer.items.length > 0) {
    for (let i = 0; i < dataTransfer.items.length; i += 1) {
      const item = dataTransfer.items[i];
      if (item?.kind === 'file' && typeof item.getAsFile === 'function') {
        const f = item.getAsFile();
        if (f) raw.push(f);
      }
    }
  }
  const out = [];
  for (const file of raw) {
    const normalized = normalizeDroppedFile(file, now);
    if (normalized) out.push(normalized);
  }
  return out;
}

export function formatFileDropError(code = '') {
  switch (String(code || '')) {
    case 'remote_disabled':
      return '请在 Mac 端开启「允许局域网手机遥控」';
    case 'accessibility_required':
      return '请在 Mac 开启辅助功能权限后再发送';
    case 'file_too_large':
      return '单个文件不能超过 25 MB';
    case 'empty_file':
      return '无法发送空文件';
    case 'checksum_mismatch':
    case 'size_mismatch':
      return '传输校验失败，请重试';
    case 'channel_unavailable':
      return '当前连接暂不支持文件直传，请重连或更新 Mac 客户端';
    case 'disconnected':
      return '请先连接 Mac 再拖入文件';
    case 'timeout':
      return '发送超时，请确认局域网连接正常';
    default:
      return '发送失败，请重试';
  }
}

async function sha256Hex(buffer, cryptoObj = globalThis.crypto) {
  if (!cryptoObj?.subtle?.digest) return '';
  try {
    const digest = await cryptoObj.subtle.digest('SHA-256', buffer);
    return Array.from(new Uint8Array(digest), b => b.toString(16).padStart(2, '0')).join('');
  } catch {
    return '';
  }
}

function makeTransferId(cryptoObj = globalThis.crypto) {
  if (typeof cryptoObj?.getRandomValues === 'function') {
    const bytes = new Uint8Array(8);
    cryptoObj.getRandomValues(bytes);
    return `f_${Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('')}`;
  }
  return `f_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 8)}`;
}

function waitForBufferDrain(channel, highWater = FILE_DROP_HIGH_WATER) {
  if (!channel || channel.readyState !== 'open') return Promise.resolve();
  if ((channel.bufferedAmount ?? 0) <= highWater) return Promise.resolve();
  return new Promise(resolve => {
    let done = false;
    const finish = () => {
      if (done) return;
      done = true;
      clearTimeout(timer);
      if (typeof channel.removeEventListener === 'function') {
        channel.removeEventListener('bufferedamountlow', finish);
        channel.removeEventListener('close', finish);
      }
      resolve();
    };
    const timer = setTimeout(finish, 400);
    if (typeof channel.addEventListener === 'function') {
      try {
        channel.bufferedAmountLowThreshold = Math.floor(highWater / 2);
      } catch {}
      channel.addEventListener('bufferedamountlow', finish, { once: true });
      channel.addEventListener('close', finish, { once: true });
    }
  });
}

export async function sendFileOverChannel(
  channel,
  entry,
  {
    onProgress = null,
    timeoutMs = FILE_DROP_ACK_TIMEOUT_MS,
    chunkBytes = FILE_DROP_CHUNK_BYTES,
    highWater = FILE_DROP_HIGH_WATER,
    cryptoObj = globalThis.crypto,
  } = {},
) {
  if (!channel || channel.readyState !== 'open') {
    return { ok: false, error: 'channel_unavailable', name: entry?.name ?? '' };
  }
  const normalized = entry?.file ? entry : normalizeDroppedFile(entry);
  if (!normalized) {
    return { ok: false, error: 'empty_file', name: '' };
  }
  const buffer = await normalized.file.arrayBuffer();
  const size = buffer.byteLength;
  if (size <= 0) {
    return { ok: false, error: 'empty_file', name: normalized.name };
  }
  if (size > FILE_DROP_MAX_BYTES) {
    return { ok: false, error: 'file_too_large', name: normalized.name };
  }

  const id = makeTransferId(cryptoObj);
  const sha256 = await sha256Hex(buffer, cryptoObj);

  let earlyResult = null;
  let resolveAck = null;
  const ackPromise = new Promise(resolve => {
    resolveAck = resolve;
  });

  const handleMessage = event => {
    const raw = event?.data;
    if (typeof raw !== 'string') return;
    let msg;
    try { msg = JSON.parse(raw); } catch { return; }
    if (msg?.type === 'file-result' && msg.id === id) {
      earlyResult = {
        ok: Boolean(msg.ok),
        name: msg.name || normalized.name,
        error: msg.error || '',
      };
      resolveAck(earlyResult);
    }
  };
  const handleClose = () => {
    earlyResult = { ok: false, name: normalized.name, error: 'disconnected' };
    resolveAck(earlyResult);
  };

  if (typeof channel.addEventListener === 'function') {
    channel.addEventListener('message', handleMessage);
    channel.addEventListener('close', handleClose);
  }

  const cleanup = () => {
    if (typeof channel.removeEventListener === 'function') {
      channel.removeEventListener('message', handleMessage);
      channel.removeEventListener('close', handleClose);
    }
  };

  try {
    channel.send(JSON.stringify({
      type: 'file-start',
      id,
      name: normalized.name,
      mime: normalized.mime,
      size,
      sha256,
    }));

    const bytes = new Uint8Array(buffer);
    let offset = 0;
    while (offset < size) {
      if (earlyResult) break;
      if (channel.readyState !== 'open') {
        return { ok: false, name: normalized.name, error: 'disconnected' };
      }
      if ((channel.bufferedAmount ?? 0) > highWater) {
        await waitForBufferDrain(channel, highWater);
        if (earlyResult) break;
        if (channel.readyState !== 'open') {
          return { ok: false, name: normalized.name, error: 'disconnected' };
        }
      }
      const end = Math.min(offset + chunkBytes, size);
      channel.send(bytes.slice(offset, end).buffer);
      offset = end;
      if (typeof onProgress === 'function') {
        onProgress(offset / size);
      }
    }

    if (!earlyResult) {
      if (channel.readyState !== 'open') {
        return { ok: false, name: normalized.name, error: 'disconnected' };
      }
      channel.send(JSON.stringify({ type: 'file-end', id }));
    }

    let timer = null;
    const timeoutPromise = new Promise(resolve => {
      timer = setTimeout(() => resolve({ ok: false, name: normalized.name, error: 'timeout' }), timeoutMs);
    });
    const result = await Promise.race([ackPromise, timeoutPromise]);
    clearTimeout(timer);
    return result;
  } catch {
    return { ok: false, name: normalized.name, error: 'send_failed' };
  } finally {
    cleanup();
  }
}
