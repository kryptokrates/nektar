import type { GovernanceGateDecision } from './governance'
import type { HubCatalogEntry, NetworkOffer } from './types'

export type StoreFeedMode = 'matching' | 'all' | 'blocked'
export type StoreSortMode = 'policy_fit' | 'price_asc' | 'freshness'

const BFINGER_LOCAL_RE = /^[a-z0-9][a-z0-9._-]{1,31}$/

export function validateBfingerLocalPart(
  raw: string
): { ok: true; value: string } | { ok: false; error: string } {
  const cleaned = raw.trim().toLowerCase().replace(/^@/, '')
  if (!cleaned) {
    return { ok: false, error: 'Enter a handle name (e.g. nedzo or sre-team).' }
  }
  if (cleaned.includes('@')) {
    return { ok: false, error: 'Enter only the name before @ — the hub domain is added automatically.' }
  }
  if (cleaned.length < 2) {
    return { ok: false, error: 'Handle must be at least 2 characters.' }
  }
  if (cleaned.length > 32) {
    return { ok: false, error: 'Handle must be 32 characters or fewer.' }
  }
  if (!BFINGER_LOCAL_RE.test(cleaned)) {
    return {
      ok: false,
      error: 'Use lowercase letters, numbers, dots, hyphens, or underscores starting with a letter or number.'
    }
  }
  return { ok: true, value: cleaned }
}

export function extractHandleDomain(hubUrl: string | null | undefined): string {
  if (!hubUrl) return 'hub.nektar.run'
  try {
    const u = new URL(hubUrl)
    return u.hostname || 'hub.nektar.run'
  } catch {
    const stripped = hubUrl.replace(/^https?:\/\//i, '').replace(/\/.*$/, '').trim()
    return stripped || 'hub.nektar.run'
  }
}

export function formatBfingerHandle(localPart: string, domain: string): string {
  const cleanLocal = localPart.trim().toLowerCase().replace(/^@/, '')
  const cleanDomain = domain.trim().toLowerCase().replace(/^https?:\/\//i, '').replace(/\/.*$/, '')
  return `${cleanLocal}@${cleanDomain || 'hub.nektar.run'}`
}

export interface HubIncentiveSummary {
  modelLabel: string
  feeDetail: string
  alignmentNote: string
}

export function describeHubIncentive(
  hub: Pick<HubCatalogEntry, 'feePreset' | 'relayFeeBps' | 'queryFeeSats' | 'sponsorBalanceSats'>
): HubIncentiveSummary {
  const relayBps = Math.max(0, hub.relayFeeBps ?? (hub.feePreset === 'termsroute' ? 200 : 0))
  const queryFee = Math.max(0, hub.queryFeeSats ?? (hub.feePreset === 'termsroute' ? 2 : 0))

  if (hub.feePreset === 'termsroute' || relayBps > 0 || queryFee > 0) {
    const pct = (relayBps / 100).toFixed(relayBps % 100 === 0 ? 0 : 1)
    const parts: string[] = []
    if (relayBps > 0) parts.push(`${pct}% settlement relay`)
    if (queryFee > 0) parts.push(`${queryFee} sat/probe`)
    return {
      modelLabel: 'TermsRoute relay',
      feeDetail: parts.join(' · ') || 'Paid relay',
      alignmentNote: 'Operator earns micro-fees only when indexed packs get probed or settled.'
    }
  }

  return {
    modelLabel: 'Sponsored public hub',
    feeDetail: '0% relay fee',
    alignmentNote:
      hub.sponsorBalanceSats && hub.sponsorBalanceSats > 0
        ? `Public discovery funded by ${hub.sponsorBalanceSats.toLocaleString('en-US')} sat postage pool.`
        : 'Open community overlay with zero relay surcharge.'
  }
}

export interface PartitionOffersOptions {
  activeDomains: string[]
  hubUrl: string
  search: string
  sortBy?: StoreSortMode
  requireAnchored?: boolean
}

export interface PartitionedOffersResult {
  matching: NetworkOffer[]
  outsidePolicy: NetworkOffer[]
  all: NetworkOffer[]
  reasonsByOfferId: Map<string, string[]>
  matchesOffer: (offerId: string) => boolean
}

export function offerMatchesDomains(offer: NetworkOffer, activeDomains: string[]): boolean {
  const normalizedActive = activeDomains
    .map((d) => d.trim().toLowerCase())
    .filter((d) => d && d !== '*')
  if (normalizedActive.length === 0) return true
  const offerDomains = new Set<string>(
    [offer.domain, ...(offer.domains ?? [])]
      .map((d) => (d || '').trim().toLowerCase())
      .filter(Boolean)
  )
  return normalizedActive.some((d) => offerDomains.has(d))
}

export function partitionOffersByPolicy(
  offers: NetworkOffer[],
  gateByOfferId: Map<string, GovernanceGateDecision>,
  opts: PartitionOffersOptions
): PartitionedOffersResult {
  const q = opts.search.trim().toLowerCase()
  const hubFilter = opts.hubUrl.trim()
  const sortBy: StoreSortMode = opts.sortBy ?? 'policy_fit'

  const filtered = offers.filter((o) => {
    if (hubFilter && hubFilter !== 'all' && o.hubUrl !== hubFilter) return false
    if (!q) return true
    const haystack = `${o.title} ${o.summary} ${o.previewSample ?? ''} ${o.domain} ${(o.domains ?? []).join(' ')} ${o.sellerHandle} ${o.hubName}`.toLowerCase()
    return haystack.includes(q)
  })

  const reasonsByOfferId = new Map<string, string[]>()
  const matching: NetworkOffer[] = []
  const outsidePolicy: NetworkOffer[] = []

  for (const offer of filtered) {
    const gate = gateByOfferId.get(offer.id)
    const reasons: string[] = [...(gate?.reasons ?? [])]
    const domainOk = offerMatchesDomains(offer, opts.activeDomains)
    if (!domainOk) {
      reasons.push(`Topic "${offer.domain}" is not in your active policy topics`)
    }
    if (opts.requireAnchored && !offer.sealed) {
      reasons.push('Pack is not locked on BSV yet')
    }

    const dedupReasons = Array.from(new Set(reasons))
    reasonsByOfferId.set(offer.id, dedupReasons)

    const isMatch = (!gate || gate.decision === 'ALLOW') && domainOk && (!opts.requireAnchored || offer.sealed)
    if (isMatch) {
      matching.push(offer)
    } else {
      outsidePolicy.push(offer)
    }
  }

  const sortList = (list: NetworkOffer[]): NetworkOffer[] => {
    return list.slice().sort((a, b) => {
      if (sortBy === 'price_asc') {
        return a.priceSats - b.priceSats || b.updatedAt - a.updatedAt
      }
      if (sortBy === 'freshness') {
        return b.updatedAt - a.updatedAt || a.priceSats - b.priceSats
      }
      // policy_fit: sealed first, probe-enabled next, fresher & lower price preferred
      const score = (o: NetworkOffer) =>
        (o.sealed ? 100 : 0) +
        (o.queryEndpoint && (o.queryPriceSats ?? 0) > 0 ? 15 : 0) +
        (o.hasBond ? 10 : 0) -
        Math.min(40, Math.floor(o.priceSats / 15))
      const diff = score(b) - score(a)
      return diff !== 0 ? diff : b.updatedAt - a.updatedAt
    })
  }

  const sortedMatching = sortList(matching)
  const sortedOutside = sortList(outsidePolicy)
  const all = [...sortedMatching, ...sortedOutside]

  const matchSet = new Set(sortedMatching.map((o) => o.id))

  return {
    matching: sortedMatching,
    outsidePolicy: sortedOutside,
    all,
    reasonsByOfferId,
    matchesOffer: (offerId: string) => matchSet.has(offerId)
  }
}
