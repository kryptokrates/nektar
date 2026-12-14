import test from 'node:test'
import assert from 'node:assert/strict'
import {
  JURISDICTION_PACKS,
  computeCombinedPolicyHash,
  detectBuilderPreset,
  detectPolicyConflicts,
  getBuilderPreset,
  getJurisdictionPack,
  type GovernanceRuntimeConfig,
  type SpendPolicyConfig
} from './governance.ts'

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
  pinnedEmbedderId: '',
  deterministicRetrieval: true,
  combinedPolicyHash: 'dag:0000'
}

test('JURISDICTION_PACKS map every preset to canonical backend .ilang compliance modules', () => {
  assert.equal(JURISDICTION_PACKS.length, 4)
  for (const p of JURISDICTION_PACKS) {
    assert.ok(p.ilangSource.startsWith('::ILANG::v5.0'))
    assert.ok(p.ilangSource.includes('::BOUNDARY{'))
  }
  const finma = getJurisdictionPack('ch_finma')
  assert.equal(finma.ilangPackId, 'ch_finma')
  assert.equal(finma.minKeyEpoch, 3)
  assert.equal(finma.requireQuorum, true)
})

test('detectPolicyConflicts flags CH-FINMA SPV and quorum conflicts against local UI settings', () => {
  const conflicts = detectPolicyConflicts(
    { ...baseSpend, requireAnchored: false },
    { ...baseGov, activeJurisdictions: ['ch_finma', 'us_soc2'], deprecationHorizonDays: 90, quorumRequired: 1 }
  )
  assert.ok(conflicts.some((c) => c.id === 'conflict-spv-ch_finma'))
  assert.ok(conflicts.some((c) => c.id === 'conflict-finma-quorum'))
  assert.ok(conflicts.some((c) => c.id === 'conflict-soc2-horizon'))
})

test('computeCombinedPolicyHash and builder presets remain deterministic', () => {
  const h = computeCombinedPolicyHash(baseSpend.policyHash ?? '', baseGov.activeJurisdictions, 30, 2)
  assert.equal(h.startsWith('dag:'), true)
  assert.equal(h, computeCombinedPolicyHash(baseSpend.policyHash ?? '', ['ch_finma', 'global'], 30, 2))

  const p = getBuilderPreset(detectBuilderPreset({ piiScrubMode: 'block', requireAnchored: true, complianceMode: false }))
  assert.equal(p.id, 'secret_safe')
})
