import test from 'node:test'
import assert from 'node:assert/strict'
import { canSignWithBrc100 } from './custodyZk.ts'

test('canSignWithBrc100 blocks disconnected wallets', () => {
  const res = canSignWithBrc100(null, 'main')
  assert.equal(res.allowed, false)
  assert.equal(res.code, 'BRC100_DISCONNECTED')
})

test('canSignWithBrc100 blocks pinned identity mismatch before network check', () => {
  const res = canSignWithBrc100(
    {
      connected: true,
      walletNetwork: 'main',
      networkMatched: true,
      identityMismatch: true,
      identityMismatchReason: 'BSV Desktop unlocked as another profile.'
    },
    'main'
  )
  assert.equal(res.allowed, false)
  assert.equal(res.code, 'BRC100_IDENTITY_MISMATCH')
  assert.match(res.reason ?? '', /another profile/)
})

test('canSignWithBrc100 blocks network mismatch and allows matching connected wallet', () => {
  const mismatch = canSignWithBrc100(
    { connected: true, walletNetwork: 'testnet', networkMatched: false },
    'main'
  )
  assert.equal(mismatch.allowed, false)
  assert.equal(mismatch.code, 'BRC100_NETWORK_MISMATCH')

  const ok = canSignWithBrc100(
    { connected: true, walletNetwork: 'main', networkMatched: true, identityMismatch: false },
    'main'
  )
  assert.equal(ok.allowed, true)
})
