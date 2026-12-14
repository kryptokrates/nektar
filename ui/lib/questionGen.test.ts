import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { generateQuestionCards } from './questionGen.ts'
import type { LawBookContents } from './judgeApi.ts'

describe('questionGen auto-generated plain-English Check cards', () => {
  it('generates guided spend cards with automatic request binding and revocation pairing', () => {
    const contents: LawBookContents = {
      summary: { shard: 'finance', aboxRoot: '0', rulesRoot: '0', factCount: 2, ruleCount: 1, currentEpoch: 1 },
      facts: [
        {
          seq: 1,
          tier: 25,
          domain: 'default',
          epoch: 1,
          hdp: 'a',
          atoms: ['authorized_scope("agent-1", "spend:eur")', 'asserted_fact("tx_limit:eur", 5000, 1)']
        }
      ],
      rules: [
        {
          seq: 2,
          tier: 25,
          domain: 'default',
          epoch: 1,
          hdp: 'b',
          clauses: [
            'can_spend(A, Cur, Amt) :- request_spend(A, Cur, Amt), authorized_scope(A, "spend:eur"), active_fact("tx_limit:eur", Lim, _), Cur = "eur", :le(Amt, Lim), !revoked(A).'
          ]
        }
      ],
      policyRules: [],
      schemas: [],
      domains: [],
      anchors: []
    }

    const cards = generateQuestionCards(contents)
    const spend = cards.find((c) => c.predicate === 'can_spend')
    assert.ok(spend)
    assert.equal(spend.title, 'Can an agent spend money?')
    assert.equal(spend.requiresRequestFact, true)
    assert.equal(
      spend.buildQueryAtom({ agent: 'agent-1', currency: 'eur', amount: '4500' }),
      'can_spend("agent-1", "eur", 4500)'
    )
    assert.equal(
      spend.buildRequestFact?.({ agent: 'agent-1', currency: 'eur', amount: '4500' }),
      'request_spend("agent-1", "eur", 4500)'
    )
    assert.equal(
      spend.buildProhibitionAtom?.({ agent: 'agent-1', currency: 'eur', amount: '4500' }),
      'revoked("agent-1")'
    )
  })
})
