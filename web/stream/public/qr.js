// Minimal ISO/IEC 18004 QR Code encoder (Byte mode, Error Correction Level M, Versions 1..6).
// Zero external dependencies; strictly CSP-safe.

const VERSION_SPECS = [
  // [version, totalDataCodewords, ecPerBlock, blocks, alignmentCenters]
  // EC Level M (00 -> format bits 00)
  { version: 1, dataBytes: 16, ecBytes: 10, blocks: 1, align: [] },
  { version: 2, dataBytes: 28, ecBytes: 16, blocks: 1, align: [6, 18] },
  { version: 3, dataBytes: 44, ecBytes: 26, blocks: 1, align: [6, 22] },
  { version: 4, dataBytes: 64, ecBytes: 18, blocks: 2, align: [6, 26] },
  { version: 5, dataBytes: 86, ecBytes: 24, blocks: 2, align: [6, 30] },
  { version: 6, dataBytes: 108, ecBytes: 16, blocks: 4, align: [6, 34] },
];

// GF(256) with primitive polynomial 0x11d
const GF_EXP = new Uint8Array(512);
const GF_LOG = new Uint8Array(256);
(() => {
  let x = 1;
  for (let i = 0; i < 255; i++) {
    GF_EXP[i] = x;
    GF_LOG[x] = i;
    x <<= 1;
    if (x & 0x100) x ^= 0x11d;
  }
  for (let i = 255; i < 512; i++) {
    GF_EXP[i] = GF_EXP[i - 255];
  }
})();

function gfMul(a, b) {
  if (a === 0 || b === 0) return 0;
  return GF_EXP[GF_LOG[a] + GF_LOG[b]];
}

function rsGenerator(degree) {
  let poly = [1];
  for (let i = 0; i < degree; i++) {
    const next = new Array(poly.length + 1).fill(0);
    const factor = GF_EXP[i];
    for (let j = 0; j < poly.length; j++) {
      next[j] ^= poly[j];
      next[j + 1] ^= gfMul(poly[j], factor);
    }
    poly = next;
  }
  return poly;
}

function rsRemainder(data, ecCount) {
  const gen = rsGenerator(ecCount);
  const rem = new Uint8Array(ecCount);
  for (let i = 0; i < data.length; i++) {
    const factor = data[i] ^ rem[0];
    rem.copyWithin(0, 1);
    rem[ecCount - 1] = 0;
    if (factor !== 0) {
      for (let j = 0; j < ecCount; j++) {
        rem[j] ^= gfMul(gen[j + 1], factor);
      }
    }
  }
  return rem;
}

function appendBits(bits, value, length) {
  for (let i = length - 1; i >= 0; i--) {
    bits.push((value >>> i) & 1);
  }
}

function buildCodewords(bytes, spec) {
  const bits = [];
  // Byte mode indicator = 0100
  appendBits(bits, 0b0100, 4);
  // Character count (8 bits for versions 1..9 in Byte mode)
  appendBits(bits, bytes.length, 8);
  for (const b of bytes) {
    appendBits(bits, b, 8);
  }
  const capacityBits = spec.dataBytes * 8;
  // Terminator (up to 4 zero bits)
  appendBits(bits, 0, Math.min(4, capacityBits - bits.length));
  // Pad to byte boundary
  while (bits.length % 8 !== 0) bits.push(0);

  const data = [];
  for (let i = 0; i < bits.length; i += 8) {
    let val = 0;
    for (let j = 0; j < 8; j++) val = (val << 1) | bits[i + j];
    data.push(val);
  }
  const padBytes = [0xec, 0x11];
  let padIdx = 0;
  while (data.length < spec.dataBytes) {
    data.push(padBytes[padIdx]);
    padIdx ^= 1;
  }

  // Split into equal blocks (Versions 1..6 EC-M all divide evenly!)
  const blockSize = spec.dataBytes / spec.blocks;
  const dataBlocks = [];
  const ecBlocks = [];
  for (let b = 0; b < spec.blocks; b++) {
    const slice = data.slice(b * blockSize, (b + 1) * blockSize);
    dataBlocks.push(slice);
    ecBlocks.push(rsRemainder(slice, spec.ecBytes));
  }

  const interleaved = [];
  for (let i = 0; i < blockSize; i++) {
    for (let b = 0; b < spec.blocks; b++) interleaved.push(dataBlocks[b][i]);
  }
  for (let i = 0; i < spec.ecBytes; i++) {
    for (let b = 0; b < spec.blocks; b++) interleaved.push(ecBlocks[b][i]);
  }
  return interleaved;
}

function drawFinder(grid, reserved, top, left, size) {
  for (let dy = -1; dy <= 7; dy++) {
    for (let dx = -1; dx <= 7; dx++) {
      const y = top + dy;
      const x = left + dx;
      if (y < 0 || y >= size || x < 0 || x >= size) continue;
      const inside = dy >= 0 && dy <= 6 && dx >= 0 && dx <= 6;
      const dark = inside && (
        dy === 0 || dy === 6 || dx === 0 || dx === 6 ||
        (dy >= 2 && dy <= 4 && dx >= 2 && dx <= 4)
      );
      grid[y][x] = dark;
      reserved[y][x] = true;
    }
  }
}

function drawAlignment(grid, reserved, cy, cx) {
  for (let dy = -2; dy <= 2; dy++) {
    for (let dx = -2; dx <= 2; dx++) {
      const dark = Math.max(Math.abs(dx), Math.abs(dy)) !== 1;
      grid[cy + dy][cx + dx] = dark;
      reserved[cy + dy][cx + dx] = true;
    }
  }
}

function reserveFormatAreas(reserved, size) {
  for (let i = 0; i <= 8; i++) {
    reserved[8][i] = true;
    reserved[i][8] = true;
  }
  for (let i = 0; i < 8; i++) {
    reserved[8][size - 1 - i] = true;
    reserved[size - 1 - i][8] = true;
  }
}

function formatBitsFor(ecLevelBits, maskId) {
  const data = (ecLevelBits << 3) | maskId;
  let rem = data << 10;
  const poly = 0x537;
  for (let bit = 14; bit >= 10; bit--) {
    if ((rem >>> bit) & 1) {
      rem ^= poly << (bit - 10);
    }
  }
  return ((data << 10) | rem) ^ 0x5412;
}

function writeFormatInfo(grid, size, maskId) {
  // EC Level M format indicator bits = 00
  const bits = formatBitsFor(0b00, maskId);
  // Copy 1: around top-left finder
  const coordsA = [
    [8, 0], [8, 1], [8, 2], [8, 3], [8, 4], [8, 5], [8, 7], [8, 8],
    [7, 8], [5, 8], [4, 8], [3, 8], [2, 8], [1, 8], [0, 8],
  ];
  // Copy 2: bottom-left & top-right
  const coordsB = [
    [size - 1, 8], [size - 2, 8], [size - 3, 8], [size - 4, 8],
    [size - 5, 8], [size - 6, 8], [size - 7, 8],
    [8, size - 8], [8, size - 7], [8, size - 6], [8, size - 5],
    [8, size - 4], [8, size - 3], [8, size - 2], [8, size - 1],
  ];
  for (let i = 0; i < 15; i++) {
    const dark = ((bits >>> (14 - i)) & 1) === 1;
    const [ay, ax] = coordsA[i];
    const [by, bx] = coordsB[i];
    grid[ay][ax] = dark;
    grid[by][bx] = dark;
  }
}

function maskBit(maskId, r, c) {
  switch (maskId) {
    case 0: return (r + c) % 2 === 0;
    case 1: return r % 2 === 0;
    case 2: return c % 3 === 0;
    case 3: return (r + c) % 3 === 0;
    case 4: return (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0;
    case 5: return ((r * c) % 2) + ((r * c) % 3) === 0;
    case 6: return (((r * c) % 2) + ((r * c) % 3)) % 2 === 0;
    case 7: return (((r + c) % 2) + ((r * c) % 3)) % 2 === 0;
    default: return false;
  }
}

function penaltyScore(grid, size) {
  let score = 0;
  // Rule 1: adjacent modules in row/col with same color
  for (let r = 0; r < size; r++) {
    let run = 1;
    for (let c = 1; c < size; c++) {
      if (grid[r][c] === grid[r][c - 1]) {
        run++;
      } else {
        if (run >= 5) score += 3 + (run - 5);
        run = 1;
      }
    }
    if (run >= 5) score += 3 + (run - 5);
  }
  for (let c = 0; c < size; c++) {
    let run = 1;
    for (let r = 1; r < size; r++) {
      if (grid[r][c] === grid[r - 1][c]) {
        run++;
      } else {
        if (run >= 5) score += 3 + (run - 5);
        run = 1;
      }
    }
    if (run >= 5) score += 3 + (run - 5);
  }
  // Rule 2: 2x2 blocks of same color
  for (let r = 0; r < size - 1; r++) {
    for (let c = 0; c < size - 1; c++) {
      const v = grid[r][c];
      if (v === grid[r][c + 1] && v === grid[r + 1][c] && v === grid[r + 1][c + 1]) {
        score += 3;
      }
    }
  }
  // Rule 4: dark ratio balance
  let dark = 0;
  for (let r = 0; r < size; r++) {
    for (let c = 0; c < size; c++) {
      if (grid[r][c]) dark++;
    }
  }
  const pct = (dark * 100) / (size * size);
  score += Math.floor(Math.abs(pct - 50) / 5) * 10;
  return score;
}

export function encodeQR(text) {
  const bytes = new TextEncoder().encode(String(text ?? ''));
  // Byte mode overhead is 4 + 8 = 12 bits (2 bytes max before terminator)
  const spec = VERSION_SPECS.find(s => bytes.length <= s.dataBytes - 2);
  if (!spec) {
    throw new Error(`QR payload too long (${bytes.length} bytes)`);
  }

  const size = 17 + spec.version * 4;
  const baseGrid = Array.from({ length: size }, () => new Array(size).fill(false));
  const reserved = Array.from({ length: size }, () => new Array(size).fill(false));

  // Finder patterns + separators
  drawFinder(baseGrid, reserved, 0, 0, size);
  drawFinder(baseGrid, reserved, 0, size - 7, size);
  drawFinder(baseGrid, reserved, size - 7, 0, size);

  // Timing patterns
  for (let i = 8; i < size - 8; i++) {
    const dark = i % 2 === 0;
    baseGrid[6][i] = dark;
    reserved[6][i] = true;
    baseGrid[i][6] = dark;
    reserved[i][6] = true;
  }

  // Alignment patterns
  for (const r of spec.align) {
    for (const c of spec.align) {
      if (reserved[r][c]) continue;
      drawAlignment(baseGrid, reserved, r, c);
    }
  }

  // Dark module & format info areas
  reserveFormatAreas(reserved, size);
  baseGrid[4 * spec.version + 9][8] = true;
  reserved[4 * spec.version + 9][8] = true;

  // Place data bits in upward/downward 2-column zig-zag
  const codewords = buildCodewords(bytes, spec);
  let bitIndex = 0;
  const totalBits = codewords.length * 8;
  let upward = true;
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    for (let step = 0; step < size; step++) {
      const r = upward ? size - 1 - step : step;
      for (let dx = 0; dx < 2; dx++) {
        const c = right - dx;
        if (reserved[r][c]) continue;
        let bit = false;
        if (bitIndex < totalBits) {
          bit = ((codewords[bitIndex >>> 3] >>> (7 - (bitIndex & 7))) & 1) === 1;
          bitIndex++;
        }
        baseGrid[r][c] = bit;
      }
    }
    upward = !upward;
  }

  // Try all 8 masks and pick the lowest penalty score
  let bestMask = 0;
  let bestScore = Infinity;
  let bestGrid = null;
  for (let mask = 0; mask < 8; mask++) {
    const candidate = baseGrid.map((row, r) =>
      row.map((val, c) => (reserved[r][c] ? val : maskBit(mask, r, c) ? !val : val)),
    );
    writeFormatInfo(candidate, size, mask);
    const score = penaltyScore(candidate, size);
    if (score < bestScore) {
      bestScore = score;
      bestMask = mask;
      bestGrid = candidate;
    }
  }

  return {
    version: spec.version,
    size,
    mask: bestMask,
    modules: bestGrid,
  };
}

export function renderQRCanvas(canvas, text, { quietZone = 3, darkColor = '#090c11', lightColor = '#ffffff' } = {}) {
  if (!canvas || typeof canvas.getContext !== 'function') return null;
  const qr = encodeQR(text);
  const ctx = canvas.getContext('2d');
  if (!ctx) return qr;

  const total = qr.size + quietZone * 2;
  const px = Math.min(canvas.width, canvas.height);
  const scale = Math.max(1, Math.floor(px / total));
  const drawnSize = total * scale;
  const offsetX = Math.floor((canvas.width - drawnSize) / 2);
  const offsetY = Math.floor((canvas.height - drawnSize) / 2);

  ctx.fillStyle = lightColor;
  ctx.fillRect(0, 0, canvas.width, canvas.height);
  ctx.fillStyle = darkColor;
  for (let r = 0; r < qr.size; r++) {
    for (let c = 0; c < qr.size; c++) {
      if (qr.modules[r][c]) {
        ctx.fillRect(offsetX + (c + quietZone) * scale, offsetY + (r + quietZone) * scale, scale, scale);
      }
    }
  }
  return qr;
}
