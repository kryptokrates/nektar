import test from 'node:test'
import assert from 'node:assert/strict'
import {
  buildAutomatonTrace,
  buildDerivationSteps,
  computeCombinedPolicyHash,
  detectBuilderPreset,
  detectOntologyConflict,
  detectPolicyConflicts,
  evaluateGovernanceGate,
  getBuilderPreset,
  modalityLabel,
  projectFragmentsAtBlock,
  type GovernanceRuntimeConfig,
  type SpendPolicyConfig
} from './governance.ts'
import type { FeedFragment } from './types.ts'

const baseSpend: SpendPolicyConfig = {
  policyId: 'pol-test',
  policyHash: 'pol123',
  roles: ['buyer', 'seller'],
  domains: ['postgres', 'sre', 'compliance'],
  maxPerDeal: 250,
  maxPerDay: 20000,
  zeroConfMax: 1000,
  sortPreference: 'policy_fit',
  piiScrubMode: 'redact',
  requireAnchored: true,
  killSwitch: false
}

const baseGov: GovernanceRuntimeConfig = {
  activeJurisdictions: ['global', 'ch_finma'],
  deprecationHorizonDays: 30,
  quorumRequired: 2,
  quorumTotal: 3,
  quorumCoSigners: ['02a1..f9', '03b4..c1'],
  pinnedSnapshotRoot: 'snap:894127',
  pinnedEmbedderId: 'bge-small-en-v1.5@sha256:4f81',
  deterministicRetrieval: true,
  combinedPolicyHash: 'dag:0000'
}

test('detectPolicyConflicts flags CH-FINMA SPV and quorum conflicts', () => {
  const conflicts = detectPolicyConflicts(
    { ...baseSpend, requireAnchored: false },
    { ...baseGov, activeJurisdictions: ['ch_finma', 'us_soc2'], deprecationHorizonDays: 90, quorumRequired: 1 }
  )
  assert.ok(conflicts.some((c) => c.id === 'conflict-spv-ch_finma'))
  assert.ok(conflicts.some((c) => c.id === 'conflict-finma-quorum'))
  assert.ok(conflicts.some((c) => c.id === 'conflict-soc2-horizon'))
})

test('evaluateGovernanceGate enforces SpendPolicy and PolicyDAG and Jurisdiction together', () => {
  const deniedEpoch = evaluateGovernanceGate(baseSpend, baseGov, {
    action: 'buy_capsule',
    priceSats: 150,
    spentToday: 0,
    domain: 'postgres',
    sealed: true,
    sellerTrusted: true,
    offerKeyEpoch: 2,
    offerQuorumSigned: true
  })
  assert.equal(deniedEpoch.decision, 'DENY')
  assert.equal(deniedEpoch.spendPolicyOk, true)
  assert.equal(deniedEpoch.policyDagOk, false)

  const allowed = evaluateGovernanceGate(baseSpend, baseGov, {
    action: 'buy_capsule',
    priceSats: 220,
    spentToday: 0,
    domain: 'postgres',
    sealed: true,
    sellerTrusted: true,
    offerKeyEpoch: 3,
    offerQuorumSigned: true
  })
  assert.equal(allowed.decision, 'ALLOW')
  assert.equal(allowed.combinedHash.startsWith('dag:'), true)
  assert.equal(
    allowed.combinedHash,
    computeCombinedPolicyHash(baseSpend.policyHash ?? '', baseGov.activeJurisdictions, 30, 2)
  )
})

test('detectOntologyConflict catches numeric and negation contradictions pre-commit', () => {
  const existing = [
    {
      shard: 'incident-runbook',
      seq: 1,
      text: 'Primary EU-West Postgres read replica failover requires draining PgBouncer pool for 15s before promoting standby.'
    }
  ]

  const numConflict = detectOntologyConflict(
    'EU-West Postgres failover requires draining PgBouncer pool for 60s before promoting standby.',
    existing
  )
  assert.equal(numConflict.consistent, false)
  assert.equal(numConflict.conflictingShard, 'incident-runbook')

  const negConflict = detectOntologyConflict(
    'Never drain PgBouncer pool before promoting EU-West Postgres standby.',
    existing
  )
  assert.equal(negConflict.consistent, false)

  const clean = detectOntologyConflict('Redis Sentinel quorum uses 3 nodes in eu-central-1.', existing)
  assert.equal(clean.consistent, true)
})

test('buildAutomatonTrace, buildDerivationSteps, presets, and projectFragmentsAtBlock work cleanly', () => {
  const p = getBuilderPreset(detectBuilderPreset({ piiScrubMode: 'block', requireAnchored: true, complianceMode: false }))
  assert.equal(p.id, 'secret_safe')
  assert.equal(modalityLabel('obligation'), 'Rule')

  const trace = buildAutomatonTrace({
    grounded: true,
    clearanceLabel: 'Private',
    spvStrict: true,
    citationsCount: 2,
    proofMode: 'derivation',
    blockHeight: 894127
  })
  assert.equal(trace[0].state, 'q0_init')
  assert.equal(trace[trace.length - 1].state, 'q_accept')

  const steps = buildDerivationSteps(
    'Drain PgBouncer 15s and page SRE over 300s.',
    [
      { index: 1, shard: 'incident-runbook', seq: 1, blockHeight: 894125, snippet: 'Drain PgBouncer 15s' },
      { index: 2, shard: 'incident-runbook', seq: 2, blockHeight: 894126, snippet: 'Page SRE over 300s' }
    ],
    894127
  )
  assert.equal(steps.length, 3)

  const frags: FeedFragment[] = [
    {
      shard: 'refund-policy',
      seq: 1,
      hdp: 'h1',
      text: 'Refund $500',
      level: 25,
      batchN: 0,
      createdAt: 1,
      blockHeight: 100,
      retracted: true,
      retractedAtBlock: 120
    }
  ]
  assert.equal(projectFragmentsAtBlock(frags, 110)[0].retracted, false)
})
