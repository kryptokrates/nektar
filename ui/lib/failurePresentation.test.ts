import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import {
  BRC326_SCHEMA,
  allowsBlindRetry,
  classifyApiFailure,
  humanSourceBadge
} from './failurePresentation.ts'

describe('BRC-326 failure presentation classifier', () => {
  it('preserves structured server BRC-326 uncertain-delivery payloads and forbids blind retry', () => {
    const f = classifyApiFailure({
      code: 'ERR_BROADCAST_UNCERTAIN',
      error: 'ERR_BROADCAST_UNCERTAIN: timeout',
      failure: {
        schema: BRC326_SCHEMA,
        class: 'uncertain-delivery',
        fault: 'none',
        retry: 'check-first',
        code: 'ERR_BROADCAST_UNCERTAIN',
        source: 'bsv-broadcast',
        title: 'Outcome Unknown — Check Transaction Before Retrying',
        guidance: 'Check the txid and vault balance first.',
        txid: 'aabbcc',
        vaultId: 'v1',
        balanceSats: 5000,
        reservationSeq: 3
      }
    })
    assert.equal(f.class, 'uncertain-delivery')
    assert.equal(f.retry, 'check-first')
    assert.equal(f.txid, 'aabbcc')
    assert.equal(f.vaultId, 'v1')
    assert.equal(f.balanceSats, 5000)
    assert.equal(f.reservationSeq, 3)
    assert.equal(allowsBlindRetry(f), false)
    assert.equal(humanSourceBadge(f), 'Outcome Unknown')
  })

  it('strictly separates standing policy-blocked from human permission-denied', () => {
    const policy = classifyApiFailure({ code: 'ERR_BRC181_POLICY_REJECTED', error: 'over period cap' })
    const manifest = classifyApiFailure({ code: 'ERR_CAPABILITY_DENIED', error: 'capability denied' })
    const human = classifyApiFailure({ code: 'ERR_OPERATOR_DECLINED', error: 'operator declined' })

    assert.equal(policy.class, 'policy-blocked')
    assert.equal(policy.fault, 'none')
    assert.equal(humanSourceBadge(policy), 'Blocked by Spend Policy')
    assert.equal(allowsBlindRetry(policy), false)

    assert.equal(manifest.class, 'policy-blocked')
    assert.equal(manifest.fault, 'none')
    assert.equal(humanSourceBadge(manifest), 'Blocked by Capability Manifest')

    assert.equal(human.class, 'permission-denied')
    assert.equal(human.fault, 'user')
    assert.equal(humanSourceBadge(human), 'Declined by Operator')
    assert.equal(allowsBlindRetry(human), false)
  })

  it('maps remaining BRC-326 core classes accurately', () => {
    assert.equal(classifyApiFailure({ code: 'ERR_VAULT_ALREADY_SPENT', error: 'spent' }).class, 'insufficient-funds')
    assert.equal(classifyApiFailure({ code: 'ERR_AUTH_REQUIRED', error: 'auth' }, 401).class, 'locked')
    assert.equal(allowsBlindRetry(classifyApiFailure({ code: 'ERR_AUTH_REQUIRED', error: 'auth' }, 401)), true)
    assert.equal(classifyApiFailure(new TypeError('Failed to fetch')).class, 'unreachable')
    assert.equal(classifyApiFailure({ error: 'busy' }, 503).class, 'unavailable')
    assert.equal(classifyApiFailure({ code: 'ERR_VAULT_TX_TOPOLOGY', error: 'bad tx' }, 400).class, 'invalid-request')
  })
})
