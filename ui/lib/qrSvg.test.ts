import test from 'node:test'
import assert from 'node:assert/strict'
import { buildQrMatrix, buildQrSvgDataUri } from './qrSvg.ts'

test('buildQrMatrix generates valid finder patterns for bitcoin URI and long pairing code', () => {
  const small = buildQrMatrix('bitcoin:1A1zP1eP5QGefi2DMPTfTL5SLmv7DivfNa')
  assert.ok(small)
  assert.ok(small.size >= 25)
  // Top-left 7x7 finder outer border must be dark (1), inner ring light (0), center 3x3 dark (1)
  assert.equal(small.modules[0], 1)
  assert.equal(small.modules[1 * small.size + 1], 0)
  assert.equal(small.modules[3 * small.size + 3], 1)

  const pairCode = 'nektarsync1.' + 'A'.repeat(180)
  const big = buildQrMatrix(pairCode)
  assert.ok(big)
  assert.ok(big.size >= 49)
})

test('buildQrSvgDataUri returns crisp inline SVG data URI with zero external URLs', () => {
  const uri = buildQrSvgDataUri('nektarsync1.test-token-123')
  assert.ok(uri)
  assert.ok(uri.startsWith('data:image/svg+xml;charset=utf-8,'))
  const decoded = decodeURIComponent(uri.slice('data:image/svg+xml;charset=utf-8,'.length))
  assert.ok(decoded.includes('<svg xmlns="http://www.w3.org/2000/svg"'))
  assert.ok(decoded.includes('<path d="M'))
  assert.ok(!decoded.includes('https://'))
})
