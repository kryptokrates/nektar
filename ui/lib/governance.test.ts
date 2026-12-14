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
  domains: ['hermes', 'dev', 'crypto'],
  maxPerDeal: 250,
  maxPerDay: 20000,
  zeroConfMax: 1000,
  sortPreference: 'policy_fit',
  piiScrubMode: 'redact',
  requireAnchored: true,
  killSwitch: false
}

const baseGov: GovernanceRuntimeConfig = {
  activeJurisdictions: ['global', 'wallet_spend_guard'],
  deprecationHorizonDays: 30,
  quorumRequired: 2,
  quorumTotal: 3,
  quorumCoSigners: ['02a1..f9', '03b4..c1'],
  pinnedSnapshotRoot: 'snap:894127',
  pinnedEmbedderId: '',
  deterministicRetrieval: true,
  combinedPolicyHash: 'dag:0000'
}

test('JURISDICTION_PACKS map every Hermes-first preset to canonical backend .ilang packs', () => {
  assert.equal(JURISDICTION_PACKS.length, 5)
  for (const p of JURISDICTION_PACKS) {
    assert.ok(p.ilangSource.startsWith('::ILANG::v5.0'))
    assert.ok(p.ilangSource.includes('::BOUNDARY{'))
  }
  const spendGuard = getJurisdictionPack('wallet_spend_guard')
  assert.equal(spendGuard.ilangPackId, 'wallet_spend_guard')
  assert.equal(spendGuard.minKeyEpoch, 2)
  assert.equal(spendGuard.requireQuorum, true)

  const pool = getJurisdictionPack('community_md_pool')
  assert.equal(pool.ilangPackId, 'community_md_pool')
  assert.equal(pool.requireQuorum, true)
})

test('detectPolicyConflicts flags Hermes safety pack SPV, quorum, and secret-block conflicts', () => {
  const conflicts = detectPolicyConflicts(
    { ...baseSpend, requireAnchored: false, piiScrubMode: 'redact' },
    {
      ...baseGov,
      activeJurisdictions: ['wallet_spend_guard', 'overnight_autopilot', 'web_chat_shield'],
      deprecationHorizonDays: 90,
      quorumRequired: 1
    }
  )
  assert.ok(conflicts.some((c) => c.id === 'conflict-spv-wallet_spend_guard'))
  assert.ok(conflicts.some((c) => c.id === 'conflict-quorum-wallet_spend_guard'))
  assert.ok(conflicts.some((c) => c.id === 'conflict-autopilot-horizon'))
  assert.ok(conflicts.some((c) => c.id === 'conflict-webshield-pii'))
})

test('computeCombinedPolicyHash and builder presets remain deterministic', () => {
  const h = computeCombinedPolicyHash(baseSpend.policyHash ?? '', baseGov.activeJurisdictions, 30, 2)
  assert.equal(h.startsWith('dag:'), true)
  assert.equal(h, computeCombinedPolicyHash(baseSpend.policyHash ?? '', ['wallet_spend_guard', 'global'], 30, 2))

  const p = getBuilderPreset(detectBuilderPreset({ piiScrubMode: 'block', requireAnchored: true, complianceMode: false }))
  assert.equal(p.id, 'secret_safe')
})
