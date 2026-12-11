type PolicySortPreference = 'policy_fit' | 'best_price' | 'domain_first'

type PiiScrubMode = 'redact' | 'block'

export interface CedarPolicyConfig {
  policyId: string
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
  activeJurisdictions?: string[]
}

const SANDBOX_MAX_DEAL_SATS = 50

export interface CedarEvaluationContext {
  action: 'buy_capsule' | 'sell_capsule' | 'fill_bid' | 'invoke_box'
  priceSats: number
  spentToday: number
  domain?: string
  sealed?: boolean
  piiRedactions?: number
  sellerTrusted?: boolean
  sellerBlocked?: boolean
}

export interface CedarDecision {
  decision: 'ALLOW' | 'DENY'
  reasons: string[]
  violatedRules: string[]
  policyHash: string
}

function matchesCedarDomain(allowedDomains: string[] | null | undefined, domainOrText?: string): boolean {
  const cleanAllowed = (allowedDomains ?? []).map((d) => d.trim().toLowerCase()).filter(Boolean)
  if (cleanAllowed.length === 0) return true
  const hay = (domainOrText || '').toLowerCase()
  if (!hay) return false
  for (const d of cleanAllowed) {
    if (hay.includes(d) || d.includes(hay)) return true
  }
  return false
}

export function evaluateCedarPolicy(
  cfg: CedarPolicyConfig,
  ctx: CedarEvaluationContext
): CedarDecision {
  const violatedRules: string[] = []
  const reasons: string[] = []
  const policyHash = cfg.policyHash ?? ''

  if (cfg.killSwitch) {
    violatedRules.push('nektar-kill-switch')
    reasons.push('Kill switch active — all trading is paused')
  }

  const isBuy = ctx.action === 'buy_capsule' || ctx.action === 'invoke_box'
  const isSell = ctx.action === 'sell_capsule' || ctx.action === 'fill_bid'
  const roles = cfg.roles ?? []
  const domains = cfg.domains ?? []

  if (isBuy && !roles.includes('buyer')) {
    violatedRules.push('nektar-permit-buy')
    reasons.push('Buyer role disabled in Cedar policy')
  }
  if (isSell && !roles.includes('seller')) {
    violatedRules.push('nektar-permit-sell')
    reasons.push('Seller role disabled in Cedar policy')
  }

  if (isBuy) {
    if (ctx.sellerBlocked) {
      violatedRules.push('nektar-forbid-slashed-seller')
      reasons.push('Seller is slashed or blocked by Mangle trust policy')
    }
    if (ctx.action === 'buy_capsule' && ctx.sellerTrusted === false && ctx.priceSats > SANDBOX_MAX_DEAL_SATS) {
      violatedRules.push('nektar-forbid-untrusted-sandbox')
      reasons.push(`Unknown seller (0 deals, unbonded) exceeds ${SANDBOX_MAX_DEAL_SATS}s newcomer sandbox cap`)
    }
    if (ctx.priceSats > cfg.maxPerDeal) {
      violatedRules.push('nektar-forbid-spend-cap')
      reasons.push(`Price ${ctx.priceSats}s exceeds ${cfg.maxPerDeal}s per-deal cap`)
    }
    if (ctx.spentToday + ctx.priceSats > cfg.maxPerDay) {
      violatedRules.push('nektar-forbid-spend-cap')
      reasons.push(`Daily spend (${ctx.spentToday + ctx.priceSats}s) exceeds ${cfg.maxPerDay}s daily cap`)
    }
    if (cfg.requireAnchored && ctx.sealed === false) {
      violatedRules.push('nektar-forbid-unsealed')
      reasons.push('Offer is not cryptographically sealed on-chain')
    }
  }

  if ((ctx.action === 'buy_capsule' || ctx.action === 'fill_bid') && domains.length > 0) {
    if (!matchesCedarDomain(domains, ctx.domain)) {
      violatedRules.push('nektar-forbid-outside-domains')
      reasons.push(`Domain "${ctx.domain || 'unknown'}" not in allowlist (${domains.join(', ')})`)
    }
  }

  if (isSell && cfg.piiScrubMode === 'block' && (ctx.piiRedactions ?? 0) > 0) {
    violatedRules.push('nektar-permit-sell')
    reasons.push('PII scrubber mode is set to strict block')
  }

  return {
    decision: violatedRules.length === 0 ? 'ALLOW' : 'DENY',
    reasons,
    violatedRules: Array.from(new Set(violatedRules)),
    policyHash
  }
}
