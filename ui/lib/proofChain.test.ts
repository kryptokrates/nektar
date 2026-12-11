import test from 'node:test'
import assert from 'node:assert/strict'
import { buildProofChainNodes, buildWocBlockUrl, buildWocTxUrl } from './proofChain.ts'
import type { VerifyReceiptPayload } from './types.ts'

const SAMPLE_TX = '9f3a8c7e2b1d4f6a0c8e7d5b3a1f9c2e4d6b8a0f1e3c5a7b9d2e4f6a8c0b1d3e'

test('buildWocTxUrl formats mainnet and testnet WhatsOnChain URLs', () => {
  assert.equal(buildWocTxUrl(SAMPLE_TX, 'main'), `https://whatsonchain.com/tx/${SAMPLE_TX}`)
  assert.equal(buildWocTxUrl(SAMPLE_TX, 'mainnet'), `https://whatsonchain.com/tx/${SAMPLE_TX}`)
  assert.equal(buildWocTxUrl(SAMPLE_TX, 'testnet'), `https://test.whatsonchain.com/tx/${SAMPLE_TX}`)
  assert.equal(buildWocTxUrl(SAMPLE_TX, 'memory'), `https://test.whatsonchain.com/tx/${SAMPLE_TX}`)
  assert.equal(buildWocTxUrl('', 'main'), '')
  assert.equal(buildWocTxUrl('not-a-hex-tx', 'main'), '')
})

test('buildWocBlockUrl formats block heights including Genesis Block #0', () => {
  assert.equal(buildWocBlockUrl(0, 'main'), 'https://whatsonchain.com/block-height/0')
  assert.equal(buildWocBlockUrl(894127, 'main'), 'https://whatsonchain.com/block-height/894127')
  assert.equal(buildWocBlockUrl(894127, 'test'), 'https://test.whatsonchain.com/block-height/894127')
  assert.equal(buildWocBlockUrl(undefined, 'main'), '')
  assert.equal(buildWocBlockUrl(-1, 'main'), '')
})

test('buildProofChainNodes builds full Answer -> Source(s) -> BSV Block -> Genesis chain', () => {
  const payload: VerifyReceiptPayload = {
    ok: true,
    kind: 'memory',
    verdict: 'green',
    receiptToken: 'nektarr1.abc123',
    sources: [
      {
        index: 1,
        shard: 'refund-policy',
        seq: 1,
        snippet: 'Customer #4821 approved for $500 refund.',
        settled: true,
        anchorTxid: SAMPLE_TX,
        blockHeight: 894127,
        rev: 2
      },
      {
        index: 2,
        shard: 'incident-runbook',
        seq: 4,
        snippet: 'Drain PgBouncer for 15s.',
        settled: true,
        anchorTxid: SAMPLE_TX,
        blockHeight: 894120
      }
    ],
    receipt: { answer: 'Customer #4821 approved for $500 refund.' }
  }

  const nodes = buildProofChainNodes(payload, { network: 'main', passedChecks: 4, totalChecks: 4 })
  assert.equal(nodes.length, 5)
  assert.equal(nodes[0].kind, 'answer')
  assert.equal(nodes[0].badge, '4/4')
  assert.equal(nodes[1].kind, 'source')
  assert.equal(nodes[1].isBranch, false)
  assert.equal(nodes[1].wocTxUrl, `https://whatsonchain.com/tx/${SAMPLE_TX}`)
  assert.equal(nodes[2].kind, 'source')
  assert.equal(nodes[2].isBranch, true)
  assert.equal(nodes[3].kind, 'block')
  assert.equal(nodes[3].title, 'BSV Block #894,127')
  assert.equal(nodes[3].wocBlockUrl, 'https://whatsonchain.com/block-height/894127')
  assert.equal(nodes[3].wocTxUrl, `https://whatsonchain.com/tx/${SAMPLE_TX}`)
  assert.equal(nodes[4].kind, 'genesis')
  assert.equal(nodes[4].tone, 'ok')
  assert.equal(nodes[4].wocBlockUrl, 'https://whatsonchain.com/block-height/0')
})

test('buildProofChainNodes handles tampered red verdict cleanly', () => {
  const payload: VerifyReceiptPayload = {
    ok: false,
    kind: 'memory',
    verdict: 'red',
    reason: 'Tampering detected',
    sources: [{ index: 1, shard: 'default', seq: 1, snippet: 'Edited note', settled: true, blockHeight: 894100 }],
    receipt: { answer: 'Edited answer' }
  }
  const nodes = buildProofChainNodes(payload, { network: 'testnet', passedChecks: 1, totalChecks: 4 })
  assert.equal(nodes[0].tone, 'bad')
  assert.equal(nodes[nodes.length - 1].kind, 'genesis')
  assert.equal(nodes[nodes.length - 1].tone, 'bad')
  assert.match(nodes[nodes.length - 1].subtitle ?? '', /broken/i)
})
