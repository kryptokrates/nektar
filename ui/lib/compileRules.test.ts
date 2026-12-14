import { describe, it } from 'node:test'
import assert from 'node:assert/strict'
import {
  checkSentenceSchemaMismatch,
  compileBlockAgentFact,
  compileGrantMandateFact,
  compileILangBoundary,
  compileSpendingLimitFact,
  compileTypedSentenceFact,
  compileVisualRule,
  ILANG_RESTRICTIVE_FORBID_RULE
} from './compileRules.ts'

describe('compileRules visual builders', () => {
  it('warns gently when object type mismatches predicate_schema and suggests correct relationship', () => {
    const schemas = [
      { predicate: 'favourite_phone', subjectType: 'person', objectType: 'smartphone' },
      { predicate: 'favourite_car', subjectType: 'person', objectType: 'vehicle' }
    ]
    const warn = checkSentenceSchemaMismatch('favourite_car', 'person', 'iPhone 17', '', schemas)
    assert.ok(warn)
    assert.equal(warn.suggestedPredicate, 'favourite_phone')
    assert.match(warn.message, /smartphone, not a vehicle/)

    const ok = checkSentenceSchemaMismatch('favourite_phone', 'person', 'iPhone 17', '', schemas)
    assert.equal(ok, null)
  })

  it('compiles spending limits, key mandates, L0 blocks, and typed sentences into valid payloads', () => {
    const lim = compileSpendingLimitFact('eur', 5000, 2)
    assert.equal(lim.atoms[0], 'asserted_fact("tx_limit:eur", 5000, 2)')

    const mandate = compileGrantMandateFact('agent-1', 'spend:eur')
    assert.equal(mandate.atoms[0], 'authorized_scope("agent-1", "spend:eur")')

    const blk = compileBlockAgentFact('agent-9')
    assert.equal(blk.tier, 0)
    assert.equal(blk.atoms[0], 'revoked("agent-9")')

    const sent = compileTypedSentenceFact({
      subject: 'Alice',
      subjectType: 'person',
      predicate: 'favourite phone',
      object: 'iPhone 17',
      evidenceRef: 'E042'
    })
    assert.equal(sent.assertions[0].predicate, 'favourite_phone')
    assert.equal(sent.assertions[0].objectType, 'smartphone')
    assert.equal(sent.assertions[0].evidenceRef, 'E042')
  })

  it('compiles IF/THEN blocks including fn:sum aggregation and L0 PolicyDAG hard stops', () => {
    const cap = compileVisualRule({
      kind: 'custom_if_then',
      actionName: 'payout',
      outcome: 'custom_allow',
      customActionLabel: 'release payout',
      tier: 25,
      domain: 'finance',
      conditions: [
        { id: '0', field: 'mandate_scope', operator: 'equals', value: 'release_payout' },
        { id: '1', field: 'total_spent_le', operator: 'at_most', value: '5000' },
        { id: '2', field: 'not_blocked', operator: 'not_in', value: 'blocked' }
      ]
    })
    assert.equal(cap.target, 'rules')
    assert.equal(cap.clauses.length, 2)
    assert.match(cap.clauses[0], /do fn:group_by\(A\), let Total = fn:sum\(EvAmt\)/)
    assert.match(cap.clauses[1], /can_release_payout\(A, Amt\)/)
    assert.match(cap.clauses[1], /authorized_scope\(A, "release_payout"\)/)
    assert.match(cap.clauses[1], /!revoked\(A\)/)

    const stop = compileVisualRule({
      kind: 'hard_stop',
      actionName: 'block',
      outcome: 'hard_stop',
      tier: 0,
      domain: 'default',
      conditions: [{ id: '1', field: 'ilang_restrictive', operator: 'equals', value: 'true' }]
    })
    assert.equal(stop.target, 'policy')
    assert.equal(stop.tier, 0)
    assert.equal(stop.clauses[0], ILANG_RESTRICTIVE_FORBID_RULE)

    const bnd = compileILangBoundary({
      title: 'Protect Secrets',
      kind: 'tool_target',
      toolClass: 'file_write',
      targetPattern: '.env',
      rationale: 'Never allow agents to edit environment files'
    })
    assert.match(bnd.policyClause, /^forbid\(P, A, R\) :- requested_action\(P, A, R\), context_attr\("gate_tool_class", "file_write"\)/)
    assert.match(bnd.policyClause, /:string:contains\(Target, "\.env"\)/)
    assert.match(bnd.ilangMarkdown, /^::BOUNDARY\{id:BND-PROTECT_SECRETS, authority:@RUNTIME, layer:A, enforce:M8/)
  })
})
