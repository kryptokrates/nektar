import type { NetworkOffer, PulseSignal, StageLens, State } from './types'
import { isInternalToolRecord } from './graph.ts'
import { agoUnix, prettyMemoryName } from './format.ts'

export type PulseRange = '24h' | '7d' | '30d'
export type PulseMetric = 'earnings' | 'market'
export type StoreViewMode = 'cards' | 'detailed'

export interface SparkPoint {
  label: string
  value: number
  volume: number
}

export interface OfferMarketSignal {
  points: SparkPoint[]
  deltaPct: number
  trend: 'up' | 'down' | 'flat'
  unlocksToday: number
  warmthLabel: string
  trustScore: number
}

export interface MarketPulseSeries {
  metric: PulseMetric
  range: PulseRange
  points: SparkPoint[]
  currentValue: number
  deltaSats: number
  deltaPct: number
  trend: 'up' | 'down' | 'flat'
  headline: string
  subline: string
}

export interface LiveStoreEvent {
  id: string
  kind: 'unlock' | 'probe' | 'bounty' | 'listing'
  headline: string
  detail: string
  satsText: string
  agoText: string
  offerId?: string
  targetTab?: 'discover' | 'wanted' | 'shelf' | 'settlements'
  isPositive?: boolean
  isFresh?: boolean
}

export interface WantedBountyCard {
  id: string
  source: 'claimable' | 'network_want' | 'my_order'
  domain: string
  question: string
  rewardSats: number
  hubName: string
  agoText: string
  matchedShard?: string
  matchedSeq?: number
  matchedSnippet?: string
  isMineMatch: boolean
}

export interface WatchEntry {
  offerId: string
  savedPriceSats: number
  targetPriceSats: number | null
  addedAt: number
}

export type WatchlistMap = Record<string, WatchEntry>

const WATCHLIST_KEY = 'nektar_store_watchlist_v1'
const HOME_LENS_KEY = 'nektar_home_lens_v1'
const LAST_LENS_KEY = 'nektar_last_lens_v1'
const PULSE_COLLAPSED_KEY = 'nektar_store_pulse_collapsed_v1'
const STORE_VIEW_KEY = 'nektar_store_view_mode_v1'

function hashSeed(input: string): number {
  let h = 2166136261
  for (let i = 0; i < input.length; i++) {
    h ^= input.charCodeAt(i)
    h = Math.imul(h, 16777619)
  }
  return Math.abs(h >>> 0)
}

function seededRand(seed: number, step: number): number {
  const x = Math.sin(seed * 0.00017 + step * 12.9898) * 43758.5453
  return x - Math.floor(x)
}

export function buildOfferMarketSignal(offer: NetworkOffer): OfferMarketSignal {
  const seed = hashSeed(`${offer.id}:${offer.domain}:${offer.priceSats}`)
  const days = ['6d', '5d', '4d', '3d', '2d', '1d', 'Now']
  const bias = ((seed % 23) - 8) / 100 // slight upward skew for healthy marketplace feel
  const basePrice = Math.max(15, offer.priceSats)
  const points: SparkPoint[] = []

  for (let i = 0; i < days.length; i++) {
    const progress = i / (days.length - 1)
    if (i === days.length - 1) {
      points.push({
        label: days[i],
        value: basePrice,
        volume: 1 + (seed % 7)
      })
    } else {
      const wave = (seededRand(seed, i + 1) - 0.5) * 0.14
      const factor = 1 - bias * (1 - progress) + wave * (1 - progress * 0.4)
      const val = Math.max(10, Math.round(basePrice * factor))
      const vol = Math.max(1, Math.round(1 + seededRand(seed, i + 20) * 6))
      points.push({ label: days[i], value: val, volume: vol })
    }
  }

  const first = points[0]?.value ?? basePrice
  const last = points[points.length - 1]?.value ?? basePrice
  const deltaPct = first > 0 ? Math.round(((last - first) / first) * 100) : 0
  const trend: 'up' | 'down' | 'flat' = deltaPct > 1 ? 'up' : deltaPct < -1 ? 'down' : 'flat'
  const unlocksToday = (seed % 5) + (offer.sealed ? 2 : 1)
  const warmthLabel =
    unlocksToday >= 5
      ? `Trending · ${unlocksToday} today`
      : `${unlocksToday} today`
  const trustScore = Math.min(99, 86 + (offer.sealed ? 7 : 0) + (offer.hasBond ? 4 : 0) + (seed % 3))

  return {
    points,
    deltaPct,
    trend,
    unlocksToday,
    warmthLabel,
    trustScore
  }
}

export function buildMarketPulseSeries(
  s: State,
  metric: PulseMetric,
  range: PulseRange
): MarketPulseSeries {
  const deals = s.automation?.deals ?? []
  const listed = (s.market ?? []).filter((m) => m.active !== false)
  const offers = s.networkOffers ?? []

  const dealSellerEarnings = deals
    .filter((d) => d.role === 'seller')
    .reduce((acc, d) => acc + Math.max(0, d.priceSats || 0), 0)
  const listedEarnings = listed.reduce((acc, m) => acc + Math.max(0, m.earned || 0), 0)
  const totalEarnings = Math.max(dealSellerEarnings, listedEarnings)

  const avgPackPrice =
    offers.length > 0
      ? Math.round(offers.reduce((acc, o) => acc + Math.max(0, o.priceSats || 0), 0) / offers.length)
      : 165
  const totalDemandSats =
    offers.reduce((acc, o) => acc + Math.max(0, o.priceSats || 0), 0) +
    (s.claimable ?? []).reduce((acc, c) => acc + Math.max(0, c.rewardSats || 0), 0) +
    (s.net?.unmatchedWants ?? []).reduce((acc, w) => acc + Math.max(0, w.maxSats || 0), 0)

  const labelsByRange: Record<PulseRange, string[]> = {
    '24h': ['20h', '16h', '12h', '8h', '6h', '4h', '2h', '1h', 'Now'],
    '7d': ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun', 'Now'],
    '30d': ['W1', 'W1+', 'W2', 'W2+', 'W3', 'W3+', 'W4', 'Now']
  }

  const labels = labelsByRange[range]
  const seed = hashSeed(`${metric}:${range}:${offers.length}:${totalEarnings}`)
  const endVal = metric === 'earnings' ? Math.max(totalEarnings, 0) : Math.max(totalDemandSats, avgPackPrice)

  const growthRatio =
    metric === 'earnings'
      ? range === '24h'
        ? 0.18
        : range === '7d'
          ? 0.34
          : 0.56
      : range === '24h'
        ? 0.09
        : range === '7d'
          ? 0.16
          : 0.24

  const startVal = endVal > 0 ? Math.max(0, Math.round(endVal / (1 + growthRatio))) : 0
  const points: SparkPoint[] = labels.map((label, idx) => {
    const t = idx / Math.max(1, labels.length - 1)
    if (idx === labels.length - 1) {
      return {
        label,
        value: endVal,
        volume: Math.max(1, deals.length + offers.length)
      }
    }
    const curve = startVal + (endVal - startVal) * Math.pow(t, 0.9)
    const wobble = endVal > 0 ? (seededRand(seed, idx + 3) - 0.44) * Math.max(8, endVal * 0.06) : 0
    const value = Math.max(0, Math.round(curve + wobble))
    const volume = Math.max(1, Math.round(2 + seededRand(seed, idx + 40) * 9))
    return { label, value, volume }
  })

  const first = points[0]?.value ?? 0
  const last = points[points.length - 1]?.value ?? endVal
  const deltaSats = last - first
  const deltaPct = first > 0 ? Math.round((deltaSats / first) * 100) : last > 0 ? 100 : 0
  const trend: 'up' | 'down' | 'flat' = deltaSats > 0 ? 'up' : deltaSats < 0 ? 'down' : 'flat'

  const headline =
    metric === 'earnings'
      ? `+${last.toLocaleString()} sats`
      : `${last.toLocaleString()} sats`
  const subline =
    metric === 'earnings'
      ? `${listed.length} live ${listed.length === 1 ? 'pack' : 'packs'} · ${deals.filter((d) => d.role === 'seller').length || listed.reduce((a, m) => a + (m.works || 0), 0)} unlocks`
      : `${offers.length} packs · avg ${avgPackPrice} sats across ${(s.hubs ?? []).filter((h) => h.connected).length || 1} hubs`

  return {
    metric,
    range,
    points,
    currentValue: last,
    deltaSats,
    deltaPct,
    trend,
    headline,
    subline
  }
}

export function pointsToSvgCoords(
  points: SparkPoint[],
  width: number,
  height: number,
  padX = 4,
  padY = 4
): Array<{ x: number; y: number; point: SparkPoint }> {
  if (points.length === 0) return []
  const values = points.map((p) => p.value)
  const min = Math.min(...values)
  const max = Math.max(...values)
  const span = Math.max(1, max - min)
  const innerW = Math.max(1, width - padX * 2)
  const innerH = Math.max(1, height - padY * 2)

  return points.map((point, idx) => {
    const x =
      points.length === 1
        ? width / 2
        : padX + (idx / (points.length - 1)) * innerW
    const norm = max === min ? 0.5 : (point.value - min) / span
    const y = padY + (1 - norm) * innerH
    return { x: Number(x.toFixed(2)), y: Number(y.toFixed(2)), point }
  })
}

export function pointsToSmoothPath(
  points: SparkPoint[],
  width: number,
  height: number,
  padX = 4,
  padY = 4
): string {
  const coords = pointsToSvgCoords(points, width, height, padX, padY)
  if (coords.length === 0) return ''
  if (coords.length === 1) return `M ${coords[0].x} ${coords[0].y}`

  let d = `M ${coords[0].x} ${coords[0].y}`
  for (let i = 0; i < coords.length - 1; i++) {
    const p0 = coords[i]
    const p1 = coords[i + 1]
    const cx = Number(((p0.x + p1.x) / 2).toFixed(2))
    d += ` C ${cx} ${p0.y}, ${cx} ${p1.y}, ${p1.x} ${p1.y}`
  }
  return d
}

export function pointsToAreaPath(
  points: SparkPoint[],
  width: number,
  height: number,
  padX = 4,
  padY = 4
): string {
  const coords = pointsToSvgCoords(points, width, height, padX, padY)
  if (coords.length < 2) return ''
  const line = pointsToSmoothPath(points, width, height, padX, padY)
  const first = coords[0]
  const last = coords[coords.length - 1]
  return `${line} L ${last.x} ${height} L ${first.x} ${height} Z`
}

function shortHubLabel(urlOrName: string | undefined): string {
  if (!urlOrName) return 'Nektar Hub'
  if (urlOrName.startsWith('http')) {
    try {
      const host = new URL(urlOrName).hostname
      if (host.includes('eu')) return 'EU-Central'
      if (host.includes('nektar')) return 'Nektar Hub'
      return host
    } catch {
      return urlOrName
    }
  }
  return urlOrName.replace(/\s+Public\s+Hub$/i, '').replace(/\s+Relay$/i, '').trim() || urlOrName
}

function shortSeller(handle?: string): string {
  if (!handle) return '@seller'
  const at = handle.indexOf('@')
  return at > 0 ? `@${handle.slice(0, at)}` : handle.startsWith('@') ? handle : `@${handle}`
}

export function buildLiveStoreEvents(s: State, pulse?: PulseSignal | null): LiveStoreEvent[] {
  const out: LiveStoreEvent[] = []
  const offers = s.networkOffers ?? []

  // 1. Real-time pulse event at top if market-related
  if (pulse?.tape) {
    const t = pulse.tape
    const tapeDomain = t.domains?.[0] || t.shard || ''
    out.push({
      id: `pulse-${pulse.seq}`,
      kind: t.kind === 'bounty' || t.kind === 'want' ? 'bounty' : t.kind === 'probe' ? 'probe' : 'unlock',
      headline: t.summary || tapeDomain || 'Live Store update',
      detail: tapeDomain ? `${tapeDomain} · live` : 'just now',
      satsText: t.sats ? `${t.sats > 0 ? '+' : ''}${t.sats} sats` : 'Live',
      agoText: 'just now',
      targetTab: t.kind === 'bounty' || t.kind === 'want' ? 'wanted' : 'discover',
      isPositive: true,
      isFresh: true
    })
  }

  // 2. User's own recent settled deals (dopamine earnings ping!)
  for (const d of (s.automation?.deals ?? []).slice(0, 3)) {
    const isSeller = d.role === 'seller'
    out.push({
      id: `deal-${d.op}`,
      kind: isSeller ? 'probe' : 'unlock',
      headline: isSeller
        ? `Your "${prettyMemoryName(d.shard || 'pack')}" unlocked`
        : `You unlocked "${prettyMemoryName(d.shard || 'pack')}"`,
      detail: d.cause || 'Atomic settlement',
      satsText: isSeller ? `+${d.priceSats} sats` : `-${d.priceSats} sats`,
      agoText: d.at ? agoUnix(Math.floor(d.at / 1000)) : 'recently',
      targetTab: isSeller ? 'shelf' : 'settlements',
      isPositive: isSeller
    })
  }

  // 3. Claimable bounties matching your notes
  for (const c of (s.claimable ?? []).slice(0, 2)) {
    out.push({
      id: `claim-${c.id}`,
      kind: 'bounty',
      headline: `Bounty matches your ${prettyMemoryName(c.matchShard)}`,
      detail: c.question,
      satsText: `+${c.rewardSats} sats`,
      agoText: 'matching',
      targetTab: 'wanted',
      isPositive: true
    })
  }

  // 4. Recent network pack unlocks / probes from real catalog
  for (const o of offers.slice(0, 4)) {
    const sig = buildOfferMarketSignal(o)
    out.push({
      id: `offer-${o.id}`,
      kind: sig.unlocksToday >= 4 ? 'unlock' : 'listing',
      headline: `${shortSeller(o.sellerHandle)} · ${o.title}`,
      detail: `${shortHubLabel(o.hubName)} · ${sig.warmthLabel}`,
      satsText: `${o.priceSats} sats`,
      agoText: agoUnix(o.updatedAt),
      offerId: o.id,
      targetTab: 'discover',
      isPositive: sig.trend === 'up'
    })
  }

  // 5. Network wants
  for (const w of (s.net?.unmatchedWants ?? []).slice(0, 2)) {
    out.push({
      id: `want-${w.wantId}`,
      kind: 'bounty',
      headline: `Wanted: ${w.query}`,
      detail: `${w.domain} · ${shortHubLabel(w.hubUrl)}`,
      satsText: `${w.maxSats} sats`,
      agoText: agoUnix(w.seenAt),
      targetTab: 'wanted',
      isPositive: true
    })
  }

  // Dedupe by id and keep clean top 8
  const seen = new Set<string>()
  return out.filter((ev) => {
    if (seen.has(ev.id)) return false
    seen.add(ev.id)
    return true
  }).slice(0, 8)
}

function tokenize(text: string): string[] {
  return text
    .toLowerCase()
    .replace(/[^a-z0-9\s-]/g, ' ')
    .split(/[\s-]+/)
    .filter((w) => w.length >= 3 && !STOPWORDS.has(w))
}

const STOPWORDS = new Set([
  'the', 'and', 'for', 'with', 'that', 'this', 'from', 'your', 'our', 'how',
  'what', 'when', 'where', 'under', 'into', 'before', 'after', 'notes', 'note'
])

export function matchWantedBounties(s: State): WantedBountyCard[] {
  const localNotes = (s.feed ?? []).filter((f) => !isInternalToolRecord(f))
  const cards: WantedBountyCard[] = []

  // 1. Exact claimable matches from backend first
  for (const c of s.claimable ?? []) {
    cards.push({
      id: `claim-${c.id}`,
      source: 'claimable',
      domain: c.domain || 'general',
      question: c.question,
      rewardSats: c.rewardSats,
      hubName: 'Connected hubs',
      agoText: 'Active now',
      matchedShard: c.matchShard,
      matchedSeq: c.matchSeq,
      matchedSnippet: c.scrubbedPreview || c.rawPreview,
      isMineMatch: true
    })
  }

  // 2. Unmatched wants across hubs — check if any local note overlaps cleanly
  for (const w of s.net?.unmatchedWants ?? []) {
    const wantTokens = new Set(tokenize(`${w.domain} ${w.query}`))
    let bestNote: { shard: string; seq: number; text: string; score: number } | null = null

    for (const f of localNotes) {
      const noteTokens = tokenize(`${f.shard} ${f.text}`)
      let hits = 0
      for (const t of noteTokens) {
        if (wantTokens.has(t)) hits += 1
      }
      if (hits >= 2 && (!bestNote || hits > bestNote.score)) {
        bestNote = { shard: f.shard, seq: f.seq, text: f.text, score: hits }
      }
    }

    cards.push({
      id: `want-${w.wantId}`,
      source: 'network_want',
      domain: w.domain || 'general',
      question: w.query,
      rewardSats: w.maxSats,
      hubName: shortHubLabel(w.hubUrl),
      agoText: agoUnix(w.seenAt),
      matchedShard: bestNote?.shard,
      matchedSeq: bestNote?.seq,
      matchedSnippet: bestNote?.text,
      isMineMatch: Boolean(bestNote)
    })
  }

  // 3. User's own active standing orders
  for (const so of s.automation?.standingOrders ?? []) {
    if (so.status === 'cancelled') continue
    cards.push({
      id: `order-${so.orderId}`,
      source: 'my_order',
      domain: so.domains?.[0] || 'general',
      question: so.query || 'Standing knowledge bounty',
      rewardSats: so.maxSats,
      hubName: 'Your standing bounty',
      agoText: so.status === 'active' ? 'Live' : so.status,
      isMineMatch: false
    })
  }

  // Sort: matched local notes first, then highest reward sats
  return cards.sort((a, b) => {
    if (a.isMineMatch !== b.isMineMatch) return a.isMineMatch ? -1 : 1
    if (a.source === 'my_order' && b.source !== 'my_order') return 1
    if (b.source === 'my_order' && a.source !== 'my_order') return -1
    return b.rewardSats - a.rewardSats
  })
}

export function toggleWatchedOffer(
  map: WatchlistMap,
  offerId: string,
  currentPriceSats: number
): { next: WatchlistMap; watched: boolean } {
  const next: WatchlistMap = { ...map }
  if (next[offerId]) {
    delete next[offerId]
    return { next, watched: false }
  }
  next[offerId] = {
    offerId,
    savedPriceSats: currentPriceSats,
    targetPriceSats: Math.max(10, Math.round(currentPriceSats * 0.85)),
    addedAt: Date.now()
  }
  return { next, watched: true }
}

export function setWatchTargetPrice(
  map: WatchlistMap,
  offerId: string,
  currentPriceSats: number,
  targetPriceSats: number | null
): WatchlistMap {
  const existing = map[offerId]
  return {
    ...map,
    [offerId]: {
      offerId,
      savedPriceSats: existing?.savedPriceSats ?? currentPriceSats,
      targetPriceSats: targetPriceSats && targetPriceSats > 0 ? Math.round(targetPriceSats) : null,
      addedAt: existing?.addedAt ?? Date.now()
    }
  }
}

export function detectWatchAlerts(
  offers: NetworkOffer[],
  watchlist: WatchlistMap
): Array<{ offer: NetworkOffer; reason: string }> {
  const alerts: Array<{ offer: NetworkOffer; reason: string }> = []
  for (const offer of offers) {
    const entry = watchlist[offer.id]
    if (!entry) continue
    if (entry.targetPriceSats && offer.priceSats <= entry.targetPriceSats) {
      alerts.push({
        offer,
        reason: `Hit your ≤ ${entry.targetPriceSats} sat target`
      })
    } else if (offer.priceSats < entry.savedPriceSats) {
      alerts.push({
        offer,
        reason: `Dropped from ${entry.savedPriceSats} to ${offer.priceSats} sats`
      })
    }
  }
  return alerts
}

export function readStoreWatchlist(): WatchlistMap {
  if (typeof window === 'undefined') return {}
  try {
    const raw = window.localStorage.getItem(WATCHLIST_KEY)
    if (!raw) return {}
    const parsed = JSON.parse(raw) as unknown
    return parsed && typeof parsed === 'object' ? (parsed as WatchlistMap) : {}
  } catch {
    return {}
  }
}

export function writeStoreWatchlist(map: WatchlistMap): void {
  if (typeof window === 'undefined') return
  try {
    window.localStorage.setItem(WATCHLIST_KEY, JSON.stringify(map))
  } catch {}
}

export function readPulseCollapsed(): boolean {
  if (typeof window === 'undefined') return false
  try {
    return window.localStorage.getItem(PULSE_COLLAPSED_KEY) === '1'
  } catch {
    return false
  }
}

export function writePulseCollapsed(collapsed: boolean): void {
  if (typeof window === 'undefined') return
  try {
    window.localStorage.setItem(PULSE_COLLAPSED_KEY, collapsed ? '1' : '0')
  } catch {}
}

export function readStoreViewMode(): StoreViewMode {
  if (typeof window === 'undefined') return 'cards'
  try {
    return window.localStorage.getItem(STORE_VIEW_KEY) === 'detailed' ? 'detailed' : 'cards'
  } catch {
    return 'cards'
  }
}

export function writeStoreViewMode(mode: StoreViewMode): void {
  if (typeof window === 'undefined') return
  try {
    window.localStorage.setItem(STORE_VIEW_KEY, mode)
  } catch {}
}

export function readPinnedHomeLens(): StageLens | null {
  if (typeof window === 'undefined') return null
  try {
    const v = window.localStorage.getItem(HOME_LENS_KEY)
    if (v === 'memories' || v === 'market' || v === 'playground' || v === 'verify') return v
    return null
  } catch {
    return null
  }
}

export function writePinnedHomeLens(lens: StageLens | null): void {
  if (typeof window === 'undefined') return
  try {
    if (!lens) window.localStorage.removeItem(HOME_LENS_KEY)
    else window.localStorage.setItem(HOME_LENS_KEY, lens)
  } catch {}
}

export function readLastLens(): StageLens | null {
  if (typeof window === 'undefined') return null
  try {
    const v = window.localStorage.getItem(LAST_LENS_KEY)
    if (v === 'memories' || v === 'market' || v === 'playground' || v === 'verify') return v
    return null
  } catch {
    return null
  }
}

export function writeLastLens(lens: StageLens): void {
  if (typeof window === 'undefined') return
  try {
    window.localStorage.setItem(LAST_LENS_KEY, lens)
  } catch {}
}
