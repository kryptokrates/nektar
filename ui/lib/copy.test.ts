import assert from 'node:assert/strict'
import test from 'node:test'
import {
  HONESTY_NOTICE,
  SATS_TOOLTIP,
  fmtSatsLabel,
  fmtSignedSatsLabel,
  formatHumanTimestamp,
  humanExecutionMode,
  readDeveloperMode,
  writeDeveloperMode
} from './copy.ts'

test('fmtSatsLabel and fmtSignedSatsLabel always render full sats unit', () => {
  assert.equal(fmtSatsLabel(180), '180 sats')
  assert.equal(fmtSatsLabel(1250), '1,250 sats')
  assert.equal(fmtSignedSatsLabel(45), '+45 sats')
  assert.equal(fmtSignedSatsLabel(-18), '-18 sats')
  assert.match(SATS_TOOLTIP, /fraction of a cent/i)
})

test('HONESTY_NOTICE clearly preserves the Nektar honesty rule in plain English', () => {
  assert.match(HONESTY_NOTICE, /saved before this date and never edited/i)
  assert.match(HONESTY_NOTICE, /does not prove the writer told the truth/i)
  assert.match(HONESTY_NOTICE, /verify which AI model ran/i)
})

test('humanExecutionMode translates wazero and tee strings to plain English', () => {
  assert.equal(humanExecutionMode('hosted-wazero'), 'Runs safely online')
  assert.equal(humanExecutionMode('hosted'), 'Runs safely online')
  assert.equal(humanExecutionMode('tee-only'), 'Runs in secure enclave')
  assert.equal(humanExecutionMode('both'), 'Runs in secure enclave')
})

test('formatHumanTimestamp formats unix seconds cleanly', () => {
  const formatted = formatHumanTimestamp(1765290120)
  assert.ok(formatted.includes('·'))
  assert.equal(formatHumanTimestamp(0), '')
})

test('developerMode persists via localStorage and defaults false in non-browser context', () => {
  assert.equal(readDeveloperMode(), false)
  const store = new Map<string, string>()
  const prevWin = (globalThis as { window?: unknown }).window
  ;(globalThis as { window?: unknown }).window = {
    localStorage: {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => {
        store.set(k, v)
      }
    }
  }
  try {
    assert.equal(readDeveloperMode(), false)
    writeDeveloperMode(true)
    assert.equal(readDeveloperMode(), true)
    writeDeveloperMode(false)
    assert.equal(readDeveloperMode(), false)
  } finally {
    if (prevWin === undefined) delete (globalThis as { window?: unknown }).window
    else (globalThis as { window?: unknown }).window = prevWin
  }
})
