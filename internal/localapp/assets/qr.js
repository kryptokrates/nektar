// Pure-JS offline QR Code SVG encoder (Byte mode, ECC Level L, versions 1..6, zero network calls).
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
  for (let i = 255; i < 512; i++) GF_EXP[i] = GF_EXP[i - 255];
})();

function gfMul(a, b) {
  return a === 0 || b === 0 ? 0 : GF_EXP[GF_LOG[a] + GF_LOG[b]];
}

function rsGeneratorPoly(degree) {
  let poly = [1];
  for (let i = 0; i < degree; i++) {
    const next = new Array(poly.length + 1).fill(0);
    const root = GF_EXP[i];
    for (let j = 0; j < poly.length; j++) {
      next[j] ^= poly[j];
      next[j + 1] ^= gfMul(poly[j], root);
    }
    poly = next;
  }
  return poly;
}

function rsRemainder(data, degree) {
  const gen = rsGeneratorPoly(degree);
  const rem = new Uint8Array(degree);
  for (const byte of data) {
    const factor = byte ^ rem[0];
    rem.copyWithin(0, 1);
    rem[degree - 1] = 0;
    for (let i = 0; i < degree; i++) {
      rem[i] ^= gfMul(gen[i + 1], factor);
    }
  }
  return rem;
}

// Version 1..6 parameters for ECC-L (totalDataBytes, ecBytesPerBlock, numBlocks, alignCoords)
const VERSIONS = [
  null,
  { data: 19, ec: 7, blocks: 1, align: [] },
  { data: 34, ec: 10, blocks: 1, align: [6, 18] },
  { data: 55, ec: 15, blocks: 1, align: [6, 22] },
  { data: 80, ec: 20, blocks: 1, align: [6, 26] },
  { data: 108, ec: 26, blocks: 1, align: [6, 30] },
  { data: 136, ec: 18, blocks: 2, align: [6, 34] },
];

function bchFormatBits(mask) {
  // ECC Level L = 01
  const data = (0b01 << 3) | mask;
  let rem = data << 10;
  for (let i = 14; i >= 10; i--) {
    if ((rem >> i) & 1) rem ^= 0x537 << (i - 10);
  }
  return ((data << 10) | rem) ^ 0x5412;
}

export function renderQRCodeSVG(text, pixelSize = 148) {
  const bytes = new TextEncoder().encode(String(text || ""));
  let ver = 1;
  while (ver < VERSIONS.length && bytes.length + 2 > VERSIONS[ver].data) ver++;
  if (ver >= VERSIONS.length) return "";
  const spec = VERSIONS[ver];

  const bits = [];
  const pushBits = (val, len) => {
    for (let i = len - 1; i >= 0; i--) bits.push((val >> i) & 1);
  };
  pushBits(0b0100, 4); // Byte mode
  pushBits(bytes.length, 8);
  for (const b of bytes) pushBits(b, 8);
  const capBits = spec.data * 8;
  pushBits(0, Math.min(4, capBits - bits.length));
  while (bits.length % 8 !== 0) bits.push(0);

  const dataWords = new Uint8Array(spec.data);
  for (let i = 0; i < bits.length / 8; i++) {
    let v = 0;
    for (let b = 0; b < 8; b++) v = (v << 1) | bits[i * 8 + b];
    dataWords[i] = v;
  }
  let padIdx = 0;
  for (let i = bits.length / 8; i < spec.data; i++) {
    dataWords[i] = padIdx++ % 2 === 0 ? 0xec : 0x11;
  }

  const blockLen = spec.data / spec.blocks;
  const dBlocks = [];
  const eBlocks = [];
  for (let b = 0; b < spec.blocks; b++) {
    const slice = dataWords.slice(b * blockLen, (b + 1) * blockLen);
    dBlocks.push(slice);
    eBlocks.push(rsRemainder(slice, spec.ec));
  }
  const finalWords = [];
  for (let i = 0; i < blockLen; i++) {
    for (let b = 0; b < spec.blocks; b++) finalWords.push(dBlocks[b][i]);
  }
  for (let i = 0; i < spec.ec; i++) {
    for (let b = 0; b < spec.blocks; b++) finalWords.push(eBlocks[b][i]);
  }

  const size = ver * 4 + 17;
  const mod = Array.from({ length: size }, () => new Uint8Array(size));
  const isFn = Array.from({ length: size }, () => new Uint8Array(size));

  const setFn = (x, y, dark) => {
    if (x < 0 || y < 0 || x >= size || y >= size) return;
    mod[y][x] = dark ? 1 : 0;
    isFn[y][x] = 1;
  };
  const finder = (ox, oy) => {
    for (let dy = -1; dy <= 7; dy++) {
      for (let dx = -1; dx <= 7; dx++) {
        const inOuter = dx >= 0 && dx <= 6 && dy >= 0 && dy <= 6;
        const onRing = dx === 0 || dx === 6 || dy === 0 || dy === 6;
        const inCore = dx >= 2 && dx <= 4 && dy >= 2 && dy <= 4;
        setFn(ox + dx, oy + dy, inOuter && (onRing || inCore));
      }
    }
  };
  finder(0, 0);
  finder(size - 7, 0);
  finder(0, size - 7);

  for (let i = 8; i < size - 8; i++) {
    setFn(i, 6, i % 2 === 0);
    setFn(6, i, i % 2 === 0);
  }
  for (const ay of spec.align) {
    for (const ax of spec.align) {
      if ((ax === 6 && ay === 6) || (ax === 6 && ay === size - 7) || (ax === size - 7 && ay === 6)) continue;
      for (let dy = -2; dy <= 2; dy++) {
        for (let dx = -2; dx <= 2; dx++) {
          setFn(ax + dx, ay + dy, Math.max(Math.abs(dx), Math.abs(dy)) !== 1);
        }
      }
    }
  }
  setFn(8, size - 8, true);
  for (let i = 0; i < 9; i++) {
    if (i !== 6) {
      isFn[8][i] = 1;
      isFn[i][8] = 1;
    }
  }
  for (let i = 0; i < 8; i++) {
    isFn[8][size - 1 - i] = 1;
    isFn[size - 1 - i][8] = 1;
  }

  let bitIdx = 0;
  const totalBits = finalWords.length * 8;
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    for (let vert = 0; vert < size; vert++) {
      for (let j = 0; j < 2; j++) {
        const x = right - j;
        const upward = ((right + 1) & 2) === 0;
        const y = upward ? size - 1 - vert : vert;
        if (!isFn[y][x] && bitIdx < totalBits) {
          const dark = ((finalWords[bitIdx >> 3] >> (7 - (bitIdx & 7))) & 1) === 1;
          mod[y][x] = dark ? 1 : 0;
          bitIdx++;
        }
      }
    }
  }

  // Mask 0: (x + y) % 2 === 0
  for (let y = 0; y < size; y++) {
    for (let x = 0; x < size; x++) {
      if (!isFn[y][x] && (x + y) % 2 === 0) mod[y][x] ^= 1;
    }
  }
  const fmt = bchFormatBits(0);
  for (let i = 0; i <= 5; i++) setFn(8, i, ((fmt >> i) & 1) === 1);
  setFn(8, 7, ((fmt >> 6) & 1) === 1);
  setFn(8, 8, ((fmt >> 7) & 1) === 1);
  setFn(7, 8, ((fmt >> 8) & 1) === 1);
  for (let i = 9; i < 15; i++) setFn(14 - i, 8, ((fmt >> i) & 1) === 1);
  for (let i = 0; i < 8; i++) setFn(size - 1 - i, 8, ((fmt >> i) & 1) === 1);
  for (let i = 8; i < 15; i++) setFn(8, size - 15 + i, ((fmt >> i) & 1) === 1);

  let paths = "";
  for (let y = 0; y < size; y++) {
    for (let x = 0; x < size; x++) {
      if (mod[y][x]) paths += `M${x + 2},${y + 2}h1v1h-1z`;
    }
  }
  const vb = size + 4;
  return `<svg xmlns="http://www.w3.org/2000/svg" width="${pixelSize}" height="${pixelSize}" viewBox="0 0 ${vb} ${vb}" shape-rendering="crispEdges"><rect width="${vb}" height="${vb}" fill="#fff"/><path d="${paths}" fill="#111"/></svg>`;
}
