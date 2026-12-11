import test from 'node:test'
import assert from 'node:assert/strict'
import {
  countdownStrokeOffset,
  diffTamperedTokens,
  easeOutCubic,
  interpolateNumber
} from './motion.ts'

test('easeOutCubic clamps bounds and eases monotonically', () => {
  assert.equal(easeOutCubic(-0.5), 0)
  assert.equal(easeOutCubic(0), 0)
  assert.equal(easeOutCubic(1), 1)
  assert.equal(easeOutCubic(1.5), 1)
  const mid = easeOutCubic(0.5)
  assert.ok(mid > 0.8 && mid < 0.95, `expected ease-out midpoint ~0.875, got ${mid}`)
})

test('interpolateNumber rolls cleanly between values and snaps at endpoints', () => {
  assert.equal(interpolateNumber(100, 500, 0), 100)
  assert.equal(interpolateNumber(100, 500, 1), 500)
  const halfway = interpolateNumber(100, 500, 0.5)
  assert.equal(halfway, 450)
  assert.equal(interpolateNumber(500, 100, 0.5), 150)
  assert.equal(interpolateNumber(Number.NaN, 250, 0.5), 250)
})

test('countdownStrokeOffset tracks elapsed cadence progress without overflowing', () => {
  const circ = 100
  assert.equal(countdownStrokeOffset(20, 20, circ), 100)
  assert.equal(countdownStrokeOffset(10, 20, circ), 50)
  assert.equal(countdownStrokeOffset(0, 20, circ), 0)
  assert.equal(countdownStrokeOffset(-5, 20, circ), 0)
  assert.equal(countdownStrokeOffset(25, 20, circ), 100)
  assert.equal(countdownStrokeOffset(5, 0, circ), 0)
})

test('diffTamperedTokens pinpoints the exact altered word in a simulated fake edit', () => {
  const tokens = diffTamperedTokens(
    'Customer #4821 approved for $500 refund under SLA policy after the ...',
    'Customer #4821 approved for $5000 refund under SLA policy after the...'
  )
  const changed = tokens.filter((t) => t.changed).map((t) => t.text)
  assert.deepEqual(changed, ['$5000'])
  assert.equal(tokens.map((t) => t.text).join(''), 'Customer #4821 approved for $5000 refund under SLA policy after the...')
})
