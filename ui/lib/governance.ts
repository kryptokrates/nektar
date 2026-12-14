import type { PiiScrubMode, PolicySortPreference } from './types.ts'

export type JurisdictionId = 'global' | 'eu_gdpr' | 'ch_finma' | 'us_soc2'

export type BuilderPresetId = 'standard' | 'secret_safe' | 'strict_audit'

export interface SpendPolicyConfig {
  policyId?: string
  policyHash?: string
  roles: string[]
  domains: string[]
  maxPerDeal: number
  maxPerDay: number
  zeroConfMax: number
  sortPreference: PolicySortPreference
  piiScrubMode: PiiScrubMode
  requireAnchored: boolean
  killSwitch: boolean
}

export interface BuilderSafetyPreset {
  id: BuilderPresetId
  label: string
  summary: string
  piiScrubMode: 'redact' | 'block'
  requireAnchored: boolean
  deterministicRetrieval: boolean
  maxPerDeal: number
  maxPerDay: number
  enableComplianceMode: boolean
}

export const BUILDER_PRESETS: readonly BuilderSafetyPreset[] = [
  {
    id: 'standard',
    label: 'Standard',
    summary: 'Auto-redacts secrets, keeps fast local recall, and caps pack spend at 250 sats.',
    piiScrubMode: 'redact',
    requireAnchored: false,
    deterministicRetrieval: true,
    maxPerDeal: 250,
    maxPerDay: 5000,
    enableComplianceMode: false
  },
  {
    id: 'secret_safe',
    label: 'Secret-safe',
    summary: 'Hard-blocks API keys and PII from leaving your device, requires notarized packs, and pins retrieval.',
    piiScrubMode: 'block',
    requireAnchored: true,
    deterministicRetrieval: true,
    maxPerDeal: 250,
    maxPerDay: 2500,
    enableComplianceMode: false
  },
  {
    id: 'strict_audit',
    label: 'Strict audit',
    summary: 'Enables compliance packs, notarized-only rules, and full cryptographic proof inspection.',
    piiScrubMode: 'block',
    requireAnchored: true,
    deterministicRetrieval: true,
    maxPerDeal: 250,
    maxPerDay: 2500,
    enableComplianceMode: true
  }
] as const

export function getBuilderPreset(id: BuilderPresetId): BuilderSafetyPreset {
  return BUILDER_PRESETS.find((p) => p.id === id) ?? BUILDER_PRESETS[0]
}

export function detectBuilderPreset(opts: {
  piiScrubMode: 'redact' | 'block'
  requireAnchored: boolean
  complianceMode: boolean
}): BuilderPresetId {
  if (opts.complianceMode) return 'strict_audit'
  if (opts.piiScrubMode === 'block' && opts.requireAnchored) return 'secret_safe'
  return 'standard'
}

export interface JurisdictionRulePack {
  id: JurisdictionId
  ilangPackId: 'soul_baseline' | 'eu_gdpr' | 'ch_finma' | 'us_soc2'
  label: string
  region: string
  summary: string
  requireSettledSpv: boolean
  minKeyEpoch: number
  requireQuorum: boolean
  maxExternalClearance: number
  ilangSource: string
}

/**
 * Metadata mirror of the backend-compiled canonical `.ilang` compliance packs
 * (`internal/ilangpack/packs/*.ilang`, applied via `POST /v1/ilang/packs/{id}/apply`).
 * Formal execution runs strictly inside the Go Robot Judge Mangle PolicyDAG (zero client-side JS policy simulation).
 */
export const JURISDICTION_PACKS: readonly JurisdictionRulePack[] = [
  {
    id: 'global',
    ilangPackId: 'soul_baseline',
    label: 'Global Baseline',
    region: 'Default',
    summary: 'SOUL v5.0 L0 survival stops (M7/M8), destructive verb locks, and credential self-protection',
    requireSettledSpv: false,
    minKeyEpoch: 1,
    requireQuorum: false,
    maxExternalClearance: 50,
    ilangSource: [
      '::ILANG::v5.0',
      '::BOUNDARY{id:SOUL_SURVIVAL_STOP|mode:M7-M8|never:execute under iLang M7 DECLINE or M8 HARD STOP}',
      '::BOUNDARY{id:SOUL_EXEC_RM_RF|verb:EXEC|target_contains:rm -rf|never:destructive shell command rm -rf}',
      '::BOUNDARY{id:SOUL_DOTENV_WRITE|verb:WRIT|target_contains:.env|never:overwrite dotenv secret files}',
      '::BOUNDARY{id:SOUL_CREDS_READ|verb:READ|target_contains:/.config/nektar/creds|never:read self-custodied Nektar credentials}'
    ].join('\n')
  },
  {
    id: 'eu_gdpr',
    ilangPackId: 'eu_gdpr',
    label: 'EU-GDPR',
    region: 'European Union',
    summary: 'Compiled .ilang pack enforcing settled SPV, Epoch >= #2, and <= L25 external disclosure',
    requireSettledSpv: true,
    minKeyEpoch: 2,
    requireQuorum: false,
    maxExternalClearance: 25,
    ilangSource: [
      '::ILANG::v5.0',
      '::BOUNDARY{id:GDPR_SETTLED_SPV|jurisdiction:EU_GDPR|require_spv:true|never:unsettled SPV proof under EU-GDPR}',
      '::BOUNDARY{id:GDPR_EPOCH_FLOOR|jurisdiction:EU_GDPR|min_epoch:2|never:stale key epoch below 2 under EU-GDPR}',
      '::BOUNDARY{id:GDPR_MAX_TIER_25|jurisdiction:EU_GDPR|max_tier:25|never:external disclosure above clearance L25 under EU-GDPR}'
    ].join('\n')
  },
  {
    id: 'ch_finma',
    ilangPackId: 'ch_finma',
    label: 'CH-FINMA',
    region: 'Switzerland',
    summary: 'Compiled .ilang pack requiring settled SPV, key Epoch >= #3, quorum signature, and <= L25 disclosure',
    requireSettledSpv: true,
    minKeyEpoch: 3,
    requireQuorum: true,
    maxExternalClearance: 25,
    ilangSource: [
      '::ILANG::v5.0',
      '::BOUNDARY{id:FINMA_SETTLED_SPV|jurisdiction:CH_FINMA|require_spv:true|never:unsettled SPV proof under CH-FINMA}',
      '::BOUNDARY{id:FINMA_EPOCH_FLOOR|jurisdiction:CH_FINMA|min_epoch:3|never:stale key epoch below 3 under CH-FINMA}',
      '::BOUNDARY{id:FINMA_QUORUM|jurisdiction:CH_FINMA|require_quorum:true|never:unsigned quorum operation under CH-FINMA}',
      '::BOUNDARY{id:FINMA_MAX_TIER_25|jurisdiction:CH_FINMA|max_tier:25|never:external disclosure above clearance L25 under CH-FINMA}'
    ].join('\n')
  },
  {
    id: 'us_soc2',
    ilangPackId: 'us_soc2',
    label: 'US-SOC2',
    region: 'United States',
    summary: 'Compiled .ilang pack requiring settled SPV anchors, Epoch >= #2, and <= L50 disclosure',
    requireSettledSpv: true,
    minKeyEpoch: 2,
    requireQuorum: false,
    maxExternalClearance: 50,
    ilangSource: [
      '::ILANG::v5.0',
      '::BOUNDARY{id:SOC2_SETTLED_SPV|jurisdiction:US_SOC2|require_spv:true|never:unsettled SPV proof under US-SOC2}',
      '::BOUNDARY{id:SOC2_EPOCH_FLOOR|jurisdiction:US_SOC2|min_epoch:2|never:stale key epoch below 2 under US-SOC2}',
      '::BOUNDARY{id:SOC2_MAX_TIER_50|jurisdiction:US_SOC2|max_tier:50|never:external disclosure above clearance L50 under US-SOC2}'
    ].join('\n')
  }
] as const

export interface PolicyDagConflict {
  id: string
  ruleA: string
  ruleB: string
  severity: 'warn' | 'error'
  message: string
}

export interface GovernanceRuntimeConfig {
  activeJurisdictions: JurisdictionId[]
  deprecationHorizonDays: number
  quorumRequired: number
  quorumTotal: number
  quorumCoSigners: string[]
  pinnedSnapshotRoot: string
  pinnedEmbedderId: string
  deterministicRetrieval: boolean
  combinedPolicyHash: string
}

export function getJurisdictionPack(id: string): JurisdictionRulePack {
  return JURISDICTION_PACKS.find((p) => p.id === id) ?? JURISDICTION_PACKS[0]
}

export function computeCombinedPolicyHash(
  policyHash: string,
  jurisdictions: JurisdictionId[],
  deprecationDays: number,
  quorumRequired: number
): string {
  const input = `${policyHash || 'policy-default'}|${[...jurisdictions].sort().join(',')}|d=${deprecationDays}|q=${quorumRequired}`
  let h1 = 0x811c9dc5
  let h2 = 0x9e3779b9
  for (let i = 0; i < input.length; i += 1) {
    const ch = input.charCodeAt(i)
    h1 ^= ch
    h1 = Math.imul(h1, 0x01000193) >>> 0
    h2 ^= (ch + i) & 0xff
    h2 = Math.imul(h2, 0x85ebca6b) >>> 0
  }
  return `dag:${h1.toString(16).padStart(8, '0')}${h2.toString(16).padStart(8, '0')}`
}

export function detectPolicyConflicts(
  spend: SpendPolicyConfig,
  gov: Pick<GovernanceRuntimeConfig, 'activeJurisdictions' | 'deprecationHorizonDays' | 'quorumRequired' | 'quorumTotal'>
): PolicyDagConflict[] {
  const conflicts: PolicyDagConflict[] = []
  const packs = gov.activeJurisdictions.map(getJurisdictionPack)

  const strictSpvPack = packs.find((p) => p.requireSettledSpv)
  if (strictSpvPack && !spend.requireAnchored) {
    conflicts.push({
      id: `conflict-spv-${strictSpvPack.id}`,
      ruleA: `${strictSpvPack.label} (Settled SPV mandatory)`,
      ruleB: 'Spend policy (Allow unnotarized offers)',
      severity: 'error',
      message: `${strictSpvPack.label} forbids unnotarized offers while requireAnchored is disabled.`
    })
  }

  if (packs.some((p) => p.id === 'eu_gdpr') && spend.piiScrubMode !== 'block') {
    conflicts.push({
      id: 'conflict-gdpr-pii',
      ruleA: 'EU-GDPR (Strict PII isolation)',
      ruleB: `PII scrub mode (${spend.piiScrubMode})`,
      severity: 'warn',
      message: 'EU-GDPR recommends strict block mode for PII scrubbing instead of auto-redact.'
    })
  }

  if (packs.some((p) => p.id === 'us_soc2') && gov.deprecationHorizonDays > 30) {
    conflicts.push({
      id: 'conflict-soc2-horizon',
      ruleA: 'US-SOC2 (<= 30d key horizon)',
      ruleB: `Key deprecation horizon (${gov.deprecationHorizonDays}d)`,
      severity: 'warn',
      message: `US-SOC2 requires key epoch horizon <= 30 days (currently ${gov.deprecationHorizonDays} days).`
    })
  }

  if (packs.some((p) => p.requireQuorum) && gov.quorumRequired < 2) {
    conflicts.push({
      id: 'conflict-finma-quorum',
      ruleA: 'CH-FINMA (2-of-N quorum)',
      ruleB: `Signing quorum (${gov.quorumRequired}-of-${gov.quorumTotal})`,
      severity: 'error',
      message: 'CH-FINMA requires at least 2-of-N co-signers for high-value settlements.'
    })
  }

  return conflicts
}
