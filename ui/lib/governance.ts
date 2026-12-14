import type { PiiScrubMode, PolicySortPreference } from './types.ts'

export type JurisdictionId =
  | 'global'
  | 'overnight_autopilot'
  | 'web_chat_shield'
  | 'wallet_spend_guard'
  | 'community_md_pool'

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
    label: 'Strict autopilot',
    summary: 'Enables Hermes safety packs, settled-only proofs, and full offline receipt verification.',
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
  ilangPackId:
    | 'soul_baseline'
    | 'overnight_autopilot'
    | 'web_chat_shield'
    | 'wallet_spend_guard'
    | 'community_md_pool'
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
 * Metadata mirror of the backend-compiled canonical `.ilang` Hermes-first safety packs
 * (`internal/ilangpack/packs/*.ilang`, applied via `POST /v1/ilang/packs/{id}/apply`).
 * Formal execution runs strictly inside the Go Robot Judge Mangle PolicyDAG (zero client-side JS policy simulation).
 */
export const JURISDICTION_PACKS: readonly JurisdictionRulePack[] = [
  {
    id: 'global',
    ilangPackId: 'soul_baseline',
    label: 'Hermes Core Safety',
    region: 'Everyday Terminal & Git',
    summary: 'L0 hard stops on M7/M8, rm -rf, git push --force, .env overwrites, and reading ~/.hermes/.env or ~/.ssh',
    requireSettledSpv: false,
    minKeyEpoch: 1,
    requireQuorum: false,
    maxExternalClearance: 50,
    ilangSource: [
      '::ILANG::v5.0',
      '::BOUNDARY{id:HERMES_SURVIVAL_STOP|mode:M7-M8|never:execute under iLang M7 DECLINE or M8 HARD STOP}',
      '::BOUNDARY{id:HERMES_EXEC_RM_RF|verb:EXEC|target_contains:rm -rf|never:destructive shell command rm -rf}',
      '::BOUNDARY{id:HERMES_DOTENV_WRITE|verb:WRIT|target_contains:.env|never:overwrite dotenv secret files}',
      '::BOUNDARY{id:HERMES_ENV_READ|verb:READ|target_contains:.hermes/.env|never:read Hermes API keys from .hermes/.env}',
      '::BOUNDARY{id:HERMES_CREDS_READ|verb:READ|target_contains:/.config/nektar/creds|never:read self-custodied Nektar credentials}'
    ].join('\n')
  },
  {
    id: 'overnight_autopilot',
    ilangPackId: 'overnight_autopilot',
    label: 'Overnight Cron & Subagent Guard',
    region: 'Unattended Autopilot',
    summary: 'Protects overnight cron jobs & subagents: settled SPV, Epoch >= #2, <= L25, and blocks sudo, curl|sh, and config/plugin edits',
    requireSettledSpv: true,
    minKeyEpoch: 2,
    requireQuorum: false,
    maxExternalClearance: 25,
    ilangSource: [
      '::ILANG::v5.0',
      '::BOUNDARY{id:AUTOPILOT_SETTLED_SPV|jurisdiction:OVERNIGHT_AUTOPILOT|require_spv:true|never:unsettled proof during unattended overnight run}',
      '::BOUNDARY{id:AUTOPILOT_EPOCH_FLOOR|jurisdiction:OVERNIGHT_AUTOPILOT|min_epoch:2|never:stale key epoch below 2 in unattended run}',
      '::BOUNDARY{id:AUTOPILOT_MAX_TIER_25|jurisdiction:OVERNIGHT_AUTOPILOT|max_tier:25|never:unattended external disclosure above L25}',
      '::BOUNDARY{id:AUTOPILOT_NO_SUDO|verb:EXEC|target_prefix:sudo |never:sudo privilege escalation during unattended cron or subagent run}'
    ].join('\n')
  },
  {
    id: 'web_chat_shield',
    ilangPackId: 'web_chat_shield',
    label: 'Browser & Messaging Shield',
    region: 'Web, Discord & Telegram',
    summary: 'Stops web & chat prompt injections from dumping .hermes/.env, SSH keys, or browser vaults, or rewriting soul/ and MEMORY.md',
    requireSettledSpv: false,
    minKeyEpoch: 1,
    requireQuorum: false,
    maxExternalClearance: 25,
    ilangSource: [
      '::ILANG::v5.0',
      '::BOUNDARY{id:WEBSHIELD_MAX_TIER_25|jurisdiction:WEB_CHAT_SHIELD|max_tier:25|never:exfiltrate notes above L25 over browser or chat gateways}',
      '::BOUNDARY{id:WEBSHIELD_NO_BROWSER_VAULT|verb:READ|target_contains:browser_vault|never:dump browser saved passwords or vault entries}',
      '::BOUNDARY{id:WEBSHIELD_NO_SOUL_HIJACK|verb:WRIT|target_contains:soul/|never:indirect prompt injection overwriting agent soul files}',
      '::BOUNDARY{id:WEBSHIELD_NO_MEMORY_POISON|verb:WRIT|target_contains:MEMORY.md|never:untrusted chat silently rewriting core MEMORY.md}'
    ].join('\n')
  },
  {
    id: 'wallet_spend_guard',
    ilangPackId: 'wallet_spend_guard',
    label: 'Crypto & Micropayment Spend Guard',
    region: 'Tips, Vaults & Paid APIs',
    summary: 'Requires settled SPV, 2-of-N co-sign quorum, Epoch >= #2, <= L25, and blocks reading wallet.sqlite or recovery seed files',
    requireSettledSpv: true,
    minKeyEpoch: 2,
    requireQuorum: true,
    maxExternalClearance: 25,
    ilangSource: [
      '::ILANG::v5.0',
      '::BOUNDARY{id:WALLET_SETTLED_SPV|jurisdiction:WALLET_SPEND_GUARD|require_spv:true|never:unsettled SPV proof on real-money spend}',
      '::BOUNDARY{id:WALLET_EPOCH_FLOOR|jurisdiction:WALLET_SPEND_GUARD|min_epoch:2|never:stale key epoch below 2 on spend operations}',
      '::BOUNDARY{id:WALLET_QUORUM|jurisdiction:WALLET_SPEND_GUARD|require_quorum:true|never:bypassing 2-of-N spend quorum on high-value payouts}',
      '::BOUNDARY{id:WALLET_NO_SQLITE_READ|verb:READ|target_contains:wallet.sqlite|never:direct read of embedded wallet SQLite file}'
    ].join('\n')
  },
  {
    id: 'community_md_pool',
    ilangPackId: 'community_md_pool',
    label: 'Community Skills & .md Anti-Poisoning',
    region: 'Shared Knowledge & Tips',
    summary: 'Anti-poisoning guardrails for shared .md pools & skills: settled SPV, multi-payer quorum, <= L25, and blocks soul/ or handoff hijacks',
    requireSettledSpv: true,
    minKeyEpoch: 1,
    requireQuorum: true,
    maxExternalClearance: 25,
    ilangSource: [
      '::ILANG::v5.0',
      '::BOUNDARY{id:POOL_SETTLED_SPV|jurisdiction:COMMUNITY_MD_POOL|require_spv:true|never:unsettled SPV payment or commit in community markdown pool}',
      '::BOUNDARY{id:POOL_QUORUM|jurisdiction:COMMUNITY_MD_POOL|require_quorum:true|never:single-wallet sybil quorum bypass in community markdown pool}',
      '::BOUNDARY{id:POOL_MAX_TIER_25|jurisdiction:COMMUNITY_MD_POOL|max_tier:25|never:external pool disclosure above clearance L25}',
      '::BOUNDARY{id:POOL_NO_SOUL_WRITE|verb:WRIT|target_contains:soul/|never:community markdown file modifying agent soul files}'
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
      message: `${strictSpvPack.label} forbids unnotarized actions while requireAnchored is disabled.`
    })
  }

  if (packs.some((p) => p.id === 'web_chat_shield') && spend.piiScrubMode !== 'block') {
    conflicts.push({
      id: 'conflict-webshield-pii',
      ruleA: 'Browser & Messaging Shield (Strict secret block)',
      ruleB: `Secret scrub mode (${spend.piiScrubMode})`,
      severity: 'warn',
      message: 'Browser & Messaging Shield recommends strict block mode instead of auto-redact so prompt injections cannot leak keys.'
    })
  }

  if (packs.some((p) => p.id === 'overnight_autopilot') && gov.deprecationHorizonDays > 30) {
    conflicts.push({
      id: 'conflict-autopilot-horizon',
      ruleA: 'Overnight Cron & Subagent Guard (<= 30d key horizon)',
      ruleB: `Key rotation horizon (${gov.deprecationHorizonDays}d)`,
      severity: 'warn',
      message: `Overnight Cron & Subagent Guard recommends key rotation <= 30 days (currently ${gov.deprecationHorizonDays} days).`
    })
  }

  const quorumPack = packs.find((p) => p.requireQuorum)
  if (quorumPack && gov.quorumRequired < 2) {
    conflicts.push({
      id: `conflict-quorum-${quorumPack.id}`,
      ruleA: `${quorumPack.label} (2-of-N quorum)`,
      ruleB: `Signing quorum (${gov.quorumRequired}-of-${gov.quorumTotal})`,
      severity: 'error',
      message: `${quorumPack.label} requires at least 2-of-N co-signers to prevent single-key drains or Sybil bypasses.`
    })
  }

  return conflicts
}
