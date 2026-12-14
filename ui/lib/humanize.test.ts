import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import {
  dayGroupLabel,
  humanizeAtom,
  humanizeDerivation,
  humanizeFactRecord,
  humanizeQuery,
  humanizeRuleClause,
  humanizeVerdictHeadline,
  humanizeVerifyError,
  privacyLabelForTier
} from './humanize.ts'

describe('humanize bidirectional Mangle-to-English translator', () => {
  it('translates spending limits, key mandates, blocks, and typed facts into plain English', () => {
    const lim = humanizeAtom('asserted_fact("tx_limit:eur", 5000, 1)')
    assert.equal(lim.title, 'Spending limit for EUR is €5,000')
    assert.equal(lim.category, 'limit')

    const mandate = humanizeAtom('authorized_scope("agent-1", "spend:eur")')
    assert.equal(mandate.title, 'agent-1 authorized for spend:eur')
    assert.equal(mandate.category, 'mandate')

    const blk = humanizeAtom('revoked("agent-2")')
    assert.equal(blk.title, 'agent-2 is blocked')
    assert.equal(blk.category, 'block')
  })

  it('maps clearance tiers cleanly to Public / Team / Confidential', () => {
    assert.equal(privacyLabelForTier(0), 'Public')
    assert.equal(privacyLabelForTier(25), 'Team')
    assert.equal(privacyLabelForTier(80), 'Confidential')
  })

  it('humanizes CanonicalAssertion fact records with evidence and dates', () => {
    const rows = humanizeFactRecord({
      seq: 1,
      tier: 25,
      domain: 'finance',
      epoch: 1,
      hdp: 'abc',
      assertions: [
        {
          id: 'A042',
          subject: 'Alice',
          subjectType: 'person',
          predicate: 'favourite_phone',
          object: 'iPhone 17',
          objectType: 'smartphone',
          polarity: 'affirmative',
          evidenceRef: 'E042'
        }
      ]
    })
    assert.equal(rows.length, 1)
    assert.equal(rows[0].title, "Alice's favourite phone is iPhone 17")
    assert.match(rows[0].subtitle, /Source E042/)
    assert.match(rows[0].subtitle, /Finance/)
  })

  it('humanizes stratified Horn clauses and PolicyDAG hard stops', () => {
    const spend = humanizeRuleClause(
      'can_spend(A, Cur, Amt) :- request_spend(A, Cur, Amt), authorized_scope(A, "spend:eur"), active_fact("tx_limit:eur", Lim, _), Cur = "eur", :le(Amt, Lim), !revoked(A).'
    )
    assert.equal(spend.kind, 'rule')
    assert.match(spend.title, /Allow spending/)
    assert.match(spend.title, /spend:eur/i)
    assert.match(spend.title, /not on the blocked list/i)

    const safety = humanizeRuleClause('forbid(P, A, R) :- principal(P), action(A), resource(R), revoked(P).', {
      isPolicy: true
    })
    assert.equal(safety.kind, 'safety')
    assert.match(safety.title, /Block when/)

    const ilangLock = humanizeRuleClause(
      'forbid(P, A, R) :- requested_action(P, A, R), context_attr("ilang_restrictive", "true").',
      { isPolicy: true }
    )
    assert.equal(ilangLock.kind, 'safety')
    assert.equal(ilangLock.isSystemDefault, false)
    assert.match(ilangLock.title, /iLang judgment mode is restrictive \(M5–M8\)/)
  })

  it('emits premise-before-conclusion causal steps for derivation trees', () => {
    const steps = humanizeDerivation({
      derivedAtom: 'can_spend("agent-1", "eur", 4500)',
      ruleHash: 'h1',
      ruleText: 'can_spend(A, Cur, Amt) :- authorized_scope(A, "spend:eur"), !revoked(A).',
      premises: [
        { atom: 'authorized_scope("agent-1", "spend:eur")', factRef: { shard: 'default', seq: 1 } },
        { atom: 'revoked("agent-1")', negated: true }
      ]
    })
    assert.equal(steps.length, 3)
    assert.equal(steps[0].kind, 'fact')
    assert.equal(steps[1].kind, 'check_absent')
    assert.match(steps[1].label, /NOT blocked/)
    assert.equal(steps[2].kind, 'conclusion')
  })

  it('produces friendly verdict headlines, query phrases, tamper errors, and day groups', () => {
    assert.equal(humanizeQuery('can_spend("agent-1", "eur", 4500)'), '€4,500 spend for agent-1')
    assert.equal(humanizeVerdictHeadline('PROVEN', 'can_spend("agent-1", "eur", 4500)', true).tone, 'warn')
    assert.match(humanizeVerifyError('bundleHash mismatch'), /altered the contents/i)
    const now = new Date('2026-12-13T15:00:00Z').getTime()
    assert.equal(dayGroupLabel(now - 1000, now), 'Today')
    assert.equal(dayGroupLabel(now - 30 * 3600 * 1000, now), 'Yesterday')
    assert.equal(dayGroupLabel(now - 5 * 24 * 3600 * 1000, now), 'Earlier')
  })
})
