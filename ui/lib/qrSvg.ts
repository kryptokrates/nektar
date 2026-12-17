// Zero-dependency offline ISO/IEC 18004 QR Code (Byte Mode, ECC Level L, Versions 1..16) -> crisp SVG path.
// Used for local BSV funding addresses (`bitcoin:...`) and multi-device pairing codes (`nektarsync1...`)
// without sending any sensitive data to external QR APIs.

const GF_EXP = new Uint8Array(512)
const GF_LOG = new Uint8Array(256)
{
  let x = 1
  for (let i = 0; i < 255; i++) {
    GF_EXP[i] = x
    GF_LOG[x] = i
    x <<= 1
    if (x & 0x100) x ^= 0x11d
  }
  for (let i = 255; i < 512; i++) GF_EXP[i] = GF_EXP[i - 255]
}

function gfMul(a: number, b: number): number {
  return a === 0 || b === 0 ? 0 : GF_EXP[GF_LOG[a] + GF_LOG[b]]
}

function rsGeneratorPoly(degree: number): Uint8Array {
  let poly: Uint8Array = new Uint8Array([1])
  for (let i = 0; i < degree; i++) {
    const next = new Uint8Array(poly.length + 1)
    const root = GF_EXP[i]
    for (let j = 0; j < poly.length; j++) {
      next[j] ^= poly[j]
      next[j + 1] ^= gfMul(poly[j], root)
    }
    poly = next
  }
  return poly
}

function rsRemainder(data: Uint8Array, ecCount: number): Uint8Array {
  const gen = rsGeneratorPoly(ecCount)
  const res = new Uint8Array(ecCount)
  for (let i = 0; i < data.length; i++) {
    const factor = data[i] ^ res[0]
    res.copyWithin(0, 1)
    res[ecCount - 1] = 0
    if (factor !== 0) {
      for (let j = 0; j < ecCount; j++) {
        res[j] ^= gfMul(gen[j + 1], factor)
      }
    }
  }
  return res
}

// Level-L capacity table for Versions 1..16:
// [totalCodewords, ecPerBlock, numBlocksGroup1, dataPerBlockG1, numBlocksGroup2, dataPerBlockG2, alignmentCenters]
interface VersionSpec {
  total: number
  ecPerBlock: number
  g1Blocks: number
  g1Data: number
  g2Blocks: number
  g2Data: number
  align: number[]
}

const VERSIONS: VersionSpec[] = [
  { total: 26, ecPerBlock: 7, g1Blocks: 1, g1Data: 19, g2Blocks: 0, g2Data: 0, align: [] }, // V1
  { total: 44, ecPerBlock: 10, g1Blocks: 1, g1Data: 34, g2Blocks: 0, g2Data: 0, align: [6, 18] }, // V2
  { total: 70, ecPerBlock: 15, g1Blocks: 1, g1Data: 55, g2Blocks: 0, g2Data: 0, align: [6, 22] }, // V3
  { total: 100, ecPerBlock: 20, g1Blocks: 1, g1Data: 80, g2Blocks: 0, g2Data: 0, align: [6, 26] }, // V4
  { total: 134, ecPerBlock: 26, g1Blocks: 1, g1Data: 108, g2Blocks: 0, g2Data: 0, align: [6, 30] }, // V5
  { total: 172, ecPerBlock: 18, g1Blocks: 2, g1Data: 68, g2Blocks: 0, g2Data: 0, align: [6, 34] }, // V6
  { total: 196, ecPerBlock: 20, g1Blocks: 2, g1Data: 78, g2Blocks: 0, g2Data: 0, align: [6, 22, 38] }, // V7
  { total: 242, ecPerBlock: 24, g1Blocks: 2, g1Data: 97, g2Blocks: 0, g2Data: 0, align: [6, 24, 42] }, // V8
  { total: 292, ecPerBlock: 30, g1Blocks: 2, g1Data: 116, g2Blocks: 0, g2Data: 0, align: [6, 26, 46] }, // V9
  { total: 346, ecPerBlock: 18, g1Blocks: 2, g1Data: 68, g2Blocks: 2, g2Data: 69, align: [6, 28, 50] }, // V10
  { total: 404, ecPerBlock: 20, g1Blocks: 4, g1Data: 81, g2Blocks: 0, g2Data: 0, align: [6, 30, 54] }, // V11
  { total: 466, ecPerBlock: 24, g1Blocks: 2, g1Data: 92, g2Blocks: 2, g2Data: 93, align: [6, 32, 58] }, // V12
  { total: 532, ecPerBlock: 26, g1Blocks: 4, g1Data: 107, g2Blocks: 0, g2Data: 0, align: [6, 34, 62] }, // V13
  { total: 581, ecPerBlock: 30, g1Blocks: 3, g1Data: 115, g2Blocks: 1, g2Data: 116, align: [6, 26, 46, 66] }, // V14
  { total: 655, ecPerBlock: 22, g1Blocks: 5, g1Data: 87, g2Blocks: 1, g2Data: 88, align: [6, 26, 48, 70] }, // V15
  { total: 733, ecPerBlock: 24, g1Blocks: 5, g1Data: 98, g2Blocks: 1, g2Data: 99, align: [6, 26, 50, 74] } // V16
]

function chooseVersion(byteLen: number): number {
  for (let v = 1; v <= VERSIONS.length; v++) {
    const spec = VERSIONS[v - 1]
    const dataCap = spec.g1Blocks * spec.g1Data + spec.g2Blocks * spec.g2Data
    const countBits = v <= 9 ? 8 : 16
    const neededBytes = Math.ceil((4 + countBits + byteLen * 8) / 8)
    if (neededBytes <= dataCap) return v
  }
  return -1
}

function encodeCodewords(payload: Uint8Array, ver: number): Uint8Array {
  const spec = VERSIONS[ver - 1]
  const dataCap = spec.g1Blocks * spec.g1Data + spec.g2Blocks * spec.g2Data
  const bits: number[] = []
  const pushBits = (val: number, len: number) => {
    for (let i = len - 1; i >= 0; i--) bits.push((val >>> i) & 1)
  }
  pushBits(0b0100, 4) // Byte mode
  pushBits(payload.length, ver <= 9 ? 8 : 16)
  for (let i = 0; i < payload.length; i++) pushBits(payload[i], 8)
  const capBits = dataCap * 8
  const term = Math.min(4, capBits - bits.length)
  for (let i = 0; i < term; i++) bits.push(0)
  while (bits.length % 8 !== 0) bits.push(0)
  const data = new Uint8Array(dataCap)
  for (let i = 0; i < bits.length / 8; i++) {
    let b = 0
    for (let j = 0; j < 8; j++) b = (b << 1) | bits[i * 8 + j]
    data[i] = b
  }
  const padBytes = [0xec, 0x11]
  for (let i = bits.length / 8, p = 0; i < dataCap; i++, p++) data[i] = padBytes[p & 1]

  const blocks: Uint8Array[] = []
  const ecs: Uint8Array[] = []
  let off = 0
  for (let i = 0; i < spec.g1Blocks; i++) {
    const blk = data.slice(off, off + spec.g1Data)
    off += spec.g1Data
    blocks.push(blk)
    ecs.push(rsRemainder(blk, spec.ecPerBlock))
  }
  for (let i = 0; i < spec.g2Blocks; i++) {
    const blk = data.slice(off, off + spec.g2Data)
    off += spec.g2Data
    blocks.push(blk)
    ecs.push(rsRemainder(blk, spec.ecPerBlock))
  }

  const out = new Uint8Array(spec.total)
  let outIdx = 0
  const maxDataLen = Math.max(spec.g1Data, spec.g2Data)
  for (let i = 0; i < maxDataLen; i++) {
    for (const blk of blocks) {
      if (i < blk.length) out[outIdx++] = blk[i]
    }
  }
  for (let i = 0; i < spec.ecPerBlock; i++) {
    for (const ec of ecs) out[outIdx++] = ec[i]
  }
  return out
}

function bchFormatBits(mask: number): number {
  // ECC level L = 01 (bits 14..13), mask = 0..7 (bits 12..10)
  const data = (0b01 << 3) | (mask & 7)
  let rem = data << 10
  for (let i = 4; i >= 0; i--) {
    if (rem & (1 << (i + 10))) rem ^= 0x537 << i
  }
  return ((data << 10) | rem) ^ 0x5412
}

function bchVersionBits(ver: number): number {
  let rem = ver << 12
  for (let i = 5; i >= 0; i--) {
    if (rem & (1 << (i + 12))) rem ^= 0x1f25 << i
  }
  return (ver << 12) | rem
}

export interface QrMatrix {
  size: number
  modules: Uint8Array // row-major 0|1
}

export function buildQrMatrix(text: string): QrMatrix | null {
  const payload = new TextEncoder().encode(text)
  const ver = chooseVersion(payload.length)
  if (ver < 1) return null
  const size = ver * 4 + 17
  const modules = new Uint8Array(size * size)
  const isFn = new Uint8Array(size * size)

  const setFn = (x: number, y: number, dark: boolean) => {
    if (x < 0 || y < 0 || x >= size || y >= size) return
    const idx = y * size + x
    modules[idx] = dark ? 1 : 0
    isFn[idx] = 1
  }

  const drawFinder = (cx: number, cy: number) => {
    for (let dy = -4; dy <= 4; dy++) {
      for (let dx = -4; dx <= 4; dx++) {
        const dist = Math.max(Math.abs(dx), Math.abs(dy))
        const dark = dist !== 2 && dist !== 4
        setFn(cx + dx, cy + dy, dark)
      }
    }
  }
  drawFinder(3, 3)
  drawFinder(size - 4, 3)
  drawFinder(3, size - 4)

  // Timing patterns
  for (let i = 0; i < size; i++) {
    if (!isFn[6 * size + i]) setFn(i, 6, i % 2 === 0)
    if (!isFn[i * size + 6]) setFn(6, i, i % 2 === 0)
  }

  // Alignment patterns
  const centers = VERSIONS[ver - 1].align
  for (const cy of centers) {
    for (const cx of centers) {
      if ((cx === 6 && cy === 6) || (cx === 6 && cy === size - 7) || (cx === size - 7 && cy === 6)) continue
      for (let dy = -2; dy <= 2; dy++) {
        for (let dx = -2; dx <= 2; dx++) {
          setFn(cx + dx, cy + dy, Math.max(Math.abs(dx), Math.abs(dy)) !== 1)
        }
      }
    }
  }

  // Reserve format & dark module
  for (let i = 0; i <= 8; i++) {
    if (!isFn[8 * size + i]) setFn(i, 8, false)
    if (!isFn[i * size + 8]) setFn(8, i, false)
  }
  for (let i = size - 8; i < size; i++) {
    if (!isFn[8 * size + i]) setFn(i, 8, false)
    if (!isFn[i * size + 8]) setFn(8, i, false)
  }
  setFn(8, size - 8, true)

  // Version info (ver >= 7)
  if (ver >= 7) {
    const vBits = bchVersionBits(ver)
    for (let i = 0; i < 18; i++) {
      const bit = ((vBits >>> i) & 1) === 1
      const a = Math.floor(i / 3)
      const b = size - 11 + (i % 3)
      setFn(a, b, bit)
      setFn(b, a, bit)
    }
  }

  // Place data bits with mask 0 ((x + y) % 2 === 0) — deterministic, fast & universally scannable
  const codewords = encodeCodewords(payload, ver)
  const mask = 0
  let bitIdx = 0
  const totalBits = codewords.length * 8
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5
    for (let vert = 0; vert < size; vert++) {
      for (let j = 0; j < 2; j++) {
        const x = right - j
        const upward = ((right + 1) & 2) === 0
        const y = upward ? size - 1 - vert : vert
        const idx = y * size + x
        if (isFn[idx]) continue
        let dark = false
        if (bitIdx < totalBits) {
          dark = ((codewords[bitIdx >>> 3] >>> (7 - (bitIdx & 7))) & 1) === 1
        }
        bitIdx++
        if ((x + y) % 2 === 0) dark = !dark
        modules[idx] = dark ? 1 : 0
      }
    }
  }

  // Write format info bits for ECC L + mask 0
  const fBits = bchFormatBits(mask)
  for (let i = 0; i <= 5; i++) setFn(8, i, ((fBits >>> i) & 1) === 1)
  setFn(8, 7, ((fBits >>> 6) & 1) === 1)
  setFn(8, 8, ((fBits >>> 7) & 1) === 1)
  setFn(7, 8, ((fBits >>> 8) & 1) === 1)
  for (let i = 9; i < 15; i++) setFn(14 - i, 8, ((fBits >>> i) & 1) === 1)
  for (let i = 0; i < 8; i++) setFn(size - 1 - i, 8, ((fBits >>> i) & 1) === 1)
  for (let i = 8; i < 15; i++) setFn(8, size - 15 + i, ((fBits >>> i) & 1) === 1)

  return { size, modules }
}

export function buildQrSvgDataUri(text: string, quietZone = 4): string | null {
  const mat = buildQrMatrix(text)
  if (!mat) return null
  const dim = mat.size + quietZone * 2
  const parts: string[] = []
  for (let y = 0; y < mat.size; y++) {
    for (let x = 0; x < mat.size; x++) {
      if (mat.modules[y * mat.size + x]) {
        parts.push(`M${x + quietZone},${y + quietZone}h1v1h-1z`)
      }
    }
  }
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${dim} ${dim}" shape-rendering="crispEdges"><rect width="${dim}" height="${dim}" fill="#ffffff"/><path d="${parts.join('')}" fill="#111111"/></svg>`
  return 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg)
}
