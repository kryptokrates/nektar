<script lang="ts">
  import { fade } from 'svelte/transition'
  import { crispFade } from '../lib/motion'
  import type {
    HubCatalogEntry,
    NetworkOffer,
    OfferProbeResult,
    PulseSignal,
    RecentBuyAudit,
    State
  } from '../lib/types'
  import { canSignWithBrc100 } from '../lib/custodyZk'
  import {
    detectPolicyConflicts,
    evaluateGovernanceGate,
    JURISDICTION_PACKS,
    type GovernanceGateDecision,
    type GovernanceRuntimeConfig,
    type JurisdictionId
  } from '../lib/governance'
  import { buildNotebooks, isInternalToolRecord } from '../lib/graph'
  import { operatorFetch, operatorJSON, postJSON } from '../lib/api'
  import {
    normalizeFreshnessOption,
    normalizeRightsOption
  } from '../lib/diff'
  import { fmtSatsLabel, SATS_TOOLTIP } from '../lib/copy'
  import { agoUnix, firstLine, prettyMemoryName, shortHash } from '../lib/format'
  import {
    describeHubIncentive,
    extractHandleDomain,
    partitionOffersByPolicy,
    type StoreFeedMode,
    type StoreSortMode
  } from '../lib/storefront'
  import {
    buildLiveStoreEvents,
    buildOfferMarketSignal,
    detectWatchAlerts,
    matchWantedBounties,
    pointsToSmoothPath,
    readPulseCollapsed,
    readStoreViewMode,
    readStoreWatchlist,
    setWatchTargetPrice,
    toggleWatchedOffer,
    writePulseCollapsed,
    writeStoreViewMode,
    writeStoreWatchlist,
    type LiveStoreEvent,
    type StoreViewMode,
    type WantedBountyCard,
    type WatchlistMap
  } from '../lib/storePulse'
  import { CLEARANCE_TIERS } from '../lib/trust'
  import { formatFiatApprox } from '../lib/friendlyUx'
  import type { ToastUndoAction } from '../lib/appActions'
  import MarketOfferTrustDrawer from './MarketOfferTrustDrawer.svelte'
  import StorePulseChart from './StorePulseChart.svelte'
  import StoreLiveTicker from './StoreLiveTicker.svelte'
  import StoreDetailedList from './StoreDetailedList.svelte'
  import StoreWantedTab from './StoreWantedTab.svelte'
  import StoreOrdersView from './StoreOrdersView.svelte'

  interface Props {
    s: State
    pulse?: PulseSignal | null
    anchoring: boolean
    complianceMode?: boolean
    developerMode?: boolean
    highlightShard?: string
    isStorePinnedHome?: boolean
    onTogglePinStoreHome?: () => void
    showFiatHints?: boolean
    onAnchorShard: (shard: string) => Promise<void>
    onOpenMemory: (shard: string, seq?: number) => void
    onTestUnlockedPack?: (shard: string) => void
    onInspectReceipt?: (token: string) => void
    onOpenPolicySettings: () => void
    onOpenWalletSheet: () => void
    onRefresh: () => Promise<void>
    onToast: (msg: string, isErr?: boolean, undo?: ToastUndoAction) => void
  }

  let {
    s,
    pulse = null,
    anchoring,
    complianceMode = false,
    developerMode = false,
    highlightShard = '',
    isStorePinnedHome = false,
    onTogglePinStoreHome,
    showFiatHints = true,
    onAnchorShard,
    onOpenMemory,
    onTestUnlockedPack,
    onInspectReceipt,
    onOpenPolicySettings,
    onOpenWalletSheet,
    onRefresh,
    onToast
  }: Props = $props()

  // 5-tab Store hangout (Discover | Wanted | Publishing | Hubs | Orders)
  let mainTab = $state<'discover' | 'wanted' | 'shelf' | 'hubs' | 'settlements'>('discover')

  // Default to policy-matched packs first; supports Watchlist & Cards/Detailed view
  let feedMode = $state<StoreFeedMode | 'watchlist'>('matching')
  let viewMode = $state<StoreViewMode>(readStoreViewMode())
  let pulseCollapsed = $state<boolean>(readPulseCollapsed())
  let watchlist = $state<WatchlistMap>(readStoreWatchlist())
  let pulseFlash = $state(false)
  let sortMode = $state<StoreSortMode>('policy_fit')
  let hubFilter = $state<string>('all')
  let search = $state('')

  // Inline live policy controls
  let policyDrawerOpen = $state(false)
  let policyCapDraft = $state('250')
  let lastPolicySync = $state('')
  let policyBusy = $state(false)
  let customTopicInput = $state('')
  let addingTopic = $state(false)

  function domainKind(domain: string): 'postgres' | 'compliance' | 'security' | 'sre' {
    const d = (domain || '').toLowerCase()
    if (d.includes('postgres') || d.includes('sql') || d.includes('data')) return 'postgres'
    if (d.includes('compliance') || d.includes('audit') || d.includes('legal')) return 'compliance'
    if (d.includes('security') || d.includes('sec')) return 'security'
    return 'sre'
  }

  function domainColor(domain: string): string {
    const k = domainKind(domain)
    if (k === 'postgres') return '#3b82f6'
    if (k === 'compliance') return '#16a34a'
    if (k === 'security') return '#8b5cf6'
    return '#d97706'
  }

  function domainTint(domain: string): string {
    const k = domainKind(domain)
    if (k === 'postgres') return 'rgba(59, 130, 246, 0.13)'
    if (k === 'compliance') return 'rgba(22, 163, 74, 0.13)'
    if (k === 'security') return 'rgba(139, 92, 246, 0.14)'
    return 'rgba(217, 119, 6, 0.14)'
  }

  function shortHandle(handle: string): string {
    const clean = (handle || '').trim()
    if (!clean) return '@seller'
    const at = clean.indexOf('@')
    return at > 0 ? `@${clean.slice(0, at)}` : clean
  }

  function sellerInitial(handle: string): string {
    const clean = (handle || 'S').replace(/^@/, '').trim()
    return (clean[0] || 'S').toUpperCase()
  }

  function shortHubName(name: string): string {
    return (name || '')
      .replace(/\s+Public\s+Hub$/i, '')
      .replace(/\s+Relay$/i, '')
      .replace(/\s+Hub$/i, '')
      .trim() || name
  }

  function shortOutsideTag(reasons: string[]): string {
    const first = (reasons[0] || '').toLowerCase()
    if (first.includes('new') || first.includes('sandbox') || first.includes('seller')) return 'New seller'
    if (first.includes('topic') || first.includes('domain')) return 'Topic off'
    if (first.includes('lock') || first.includes('anchor')) return 'Draft'
    if (first.includes('cap') || first.includes('limit') || first.includes('sat')) return 'Over cap'
    return 'Outside'
  }

  // Read-only BSV Desktop Identity drawer (predefined from Identity Key / auto-hydrated bfinger)
  let identityDrawerOpen = $state(false)
  let identitySyncBusy = $state(false)
  let connectingWallet = $state(false)

  // Hub sync & add-hub controls
  let syncHubsBusy = $state(false)
  let syncSingleHubUrl = $state<string | null>(null)
  let addHubOpen = $state(false)
  let newHubUrl = $state('')
  let addHubBusy = $state(false)
  let addHubErr = $state('')

  // Selection state for Master-Detail Discover pane
  let selectedOfferId = $state<string | null>(null)
  let mobileInspectorOpen = $state(false)

  // Settlement & Probe state
  let acquireBusyId = $state<string | null>(null)
  let pendingOverrideOfferId = $state<string | null>(null)
  let recentBuy = $state<(RecentBuyAudit & { receiptToken?: string }) | null>(null)
  let probedByOfferId = $state<Record<string, OfferProbeResult>>({})
  let ratingBusyId = $state<string | null>(null)
  let ratedDeals = $state<Record<string, 'useful' | 'misleading'>>({})

  // Publishing inline editor state
  let editingShard = $state<string | null>(null)
  let editPrice = $state('150')
  let editQueryPrice = $state('15')
  let editRights = $state<'inference_only' | 'distill_resellable'>('inference_only')
  let editFreshness = $state<'ephemeral' | 'versioned' | 'evergreen'>('versioned')
  let editJurisdiction = $state<JurisdictionId>('global')
  let editClearance = $state<number>(0)
  let editDomains = $state('')
  let editDescription = $state('')
  let editPreviewSample = $state('')
  let shelfMoreOpen = $state(false)
  let suggestBusy = $state(false)
  let shelfBusyShard = $state<string | null>(null)

  const brc100 = $derived(s.treasury.brc100)
  const brc100Gate = $derived(canSignWithBrc100(brc100, s.network))
  const identity = $derived(s.identity ?? null)
  const identityPub = $derived(brc100?.identityPubKey ?? identity?.identityPubKey ?? null)
  const activeHandle = $derived(identity?.handle ?? brc100?.bfingerHandle ?? null)

  const activePolicy = $derived(
    s.marketBook?.activePolicy ?? {
      policyId: 'pol-default',
      policyHash: 'dag-default',
      roles: ['buyer', 'seller'],
      domains: ['postgres', 'sre', 'compliance'],
      maxPerDeal: 250,
      maxPerDay: 20000,
      zeroConfMax: 1000,
      sortPreference: 'policy_fit' as const,
      piiScrubMode: 'redact' as const,
      requireAnchored: true,
      killSwitch: false,
      cedarDsl: ''
    }
  )

  const governance = $derived<GovernanceRuntimeConfig>(
    s.governance ?? {
      activeJurisdictions: ['global'],
      deprecationHorizonDays: 90,
      quorumRequired: 1,
      quorumTotal: 1,
      quorumCoSigners: [],
      recursiveZkRoot: 'zkroot:genesis',
      privateZkDefault: false,
      pinnedSnapshotRoot: 'snap:894127',
      pinnedEmbedderId: 'local-fts5+neural',
      deterministicRetrieval: true,
      strictGroundedProxy: false,
      combinedPolicyHash: 'dag:default'
    }
  )

  $effect(() => {
    const key = `${activePolicy.maxPerDeal}`
    if (key !== lastPolicySync) {
      lastPolicySync = key
      policyCapDraft = String(activePolicy.maxPerDeal)
    }
  })

  const hubs = $derived<HubCatalogEntry[]>(s.hubs ?? [])
  const connectedHubs = $derived(hubs.filter((h) => h.connected))
  const connectedHubCount = $derived(connectedHubs.length)
  const firstKnownHub = $derived(hubs.find((h) => !h.connected && h.url) ?? null)
  const hubByUrl = $derived.by(() => {
    const map = new Map<string, HubCatalogEntry>()
    for (const h of hubs) map.set(h.url, h)
    return map
  })

  const policyConflicts = $derived(detectPolicyConflicts(activePolicy, governance))
  const mutedSet = $derived(new Set(s.marketBook?.mutedSellers ?? []))
  const spentToday = $derived(s.treasury.dailySpent ?? s.treasury.spent ?? 0)
  const networkOffers = $derived((s.networkOffers ?? []).filter((o) => !mutedSet.has(o.sellerPub)))

  const availableTopics = $derived.by(() => {
    const set = new Set<string>(['postgres', 'sre', 'compliance', 'security'])
    for (const d of activePolicy.domains ?? []) {
      const clean = d.trim().toLowerCase()
      if (clean && clean !== '*') set.add(clean)
    }
    for (const o of networkOffers) {
      if (o.domain) set.add(o.domain.trim().toLowerCase())
    }
    return Array.from(set)
  })

  const gateByOfferId = $derived.by(() => {
    const map = new Map<string, GovernanceGateDecision>()
    for (const offer of networkOffers) {
      const sellerTrusted = Boolean(offer.hasBond || (offer.reputation?.directDeals ?? 0) > 0)
      const sellerBlocked = offer.reputation?.trustTier === 'blocked'
      map.set(
        offer.id,
        evaluateGovernanceGate(activePolicy, governance, {
          action: 'buy_capsule',
          priceSats: offer.priceSats,
          spentToday,
          domain: offer.domain,
          sealed: offer.sealed,
          sellerTrusted,
          sellerBlocked,
          offerJurisdiction: offer.jurisdiction,
          offerClearance: offer.clearanceLevel,
          offerKeyEpoch: offer.keyEpoch,
          offerQuorumSigned: offer.quorumSigned
        })
      )
    }
    return map
  })

  const partitioned = $derived(
    partitionOffersByPolicy(networkOffers, gateByOfferId, {
      activeDomains: activePolicy.domains ?? [],
      hubUrl: hubFilter,
      search,
      sortBy: sortMode,
      requireAnchored: activePolicy.requireAnchored
    })
  )

  const watchedIds = $derived(new Set(Object.keys(watchlist)))
  const watchedCount = $derived(watchedIds.size)
  const watchAlerts = $derived(detectWatchAlerts(networkOffers, watchlist))
  const liveEvents = $derived(buildLiveStoreEvents(s, pulse))
  const wantedBounties = $derived(matchWantedBounties(s))
  const matchedBountyCount = $derived(wantedBounties.filter((b) => b.isMineMatch).length)

  const visibleOffers = $derived(
    feedMode === 'watchlist'
      ? partitioned.all.filter((o) => watchedIds.has(o.id))
      : feedMode === 'matching'
        ? partitioned.matching
        : feedMode === 'blocked'
          ? partitioned.outsidePolicy
          : partitioned.all
  )

  function setViewMode(next: StoreViewMode) {
    viewMode = next
    writeStoreViewMode(next)
  }

  function togglePulseCollapsed() {
    pulseCollapsed = !pulseCollapsed
    writePulseCollapsed(pulseCollapsed)
  }

  function triggerPulseFlash() {
    pulseFlash = true
    setTimeout(() => {
      pulseFlash = false
    }, 1700)
  }

  function handleToggleWatch(offer: NetworkOffer) {
    const res = toggleWatchedOffer(watchlist, offer.id, offer.priceSats)
    watchlist = res.next
    writeStoreWatchlist(res.next)
    onToast(res.watched ? `Watching ${offer.title}` : 'Removed from watchlist')
  }

  function handleSetTargetPrice(offer: NetworkOffer, targetSats: number | null) {
    const next = setWatchTargetPrice(watchlist, offer.id, offer.priceSats, targetSats)
    watchlist = next
    writeStoreWatchlist(next)
    onToast(targetSats ? `Price alert set for ≤ ${fmtSatsLabel(targetSats)}` : 'Cleared price alert')
  }

  function handleTickerEvent(ev: LiveStoreEvent) {
    if (ev.offerId && networkOffers.some((o) => o.id === ev.offerId)) {
      mainTab = 'discover'
      selectOffer(ev.offerId)
      return
    }
    if (ev.targetTab) {
      mainTab = ev.targetTab
    }
  }

  function handleFulfillBounty(bounty: WantedBountyCard) {
    const targetShard = bounty.matchedShard || shelfRows[0]?.shard
    mainTab = 'shelf'
    if (targetShard) {
      openShelfEdit(targetShard)
      editPrice = String(Math.max(10, bounty.rewardSats || 150))
      editDomains = bounty.domain || targetShard
      if (bounty.question) editDescription = bounty.question
      onToast(`Prefilled listing for ${fmtSatsLabel(bounty.rewardSats)} bounty`)
    } else {
      onToast('Write a note first, then publish it to claim this bounty')
    }
  }

  const showZeroHubLaunchpad = $derived(
    connectedHubCount === 0 && networkOffers.length === 0 && !search.trim()
  )

  $effect(() => {
    if (selectedOfferId && !networkOffers.some((o) => o.id === selectedOfferId)) {
      selectedOfferId = null
    }
  })

  $effect(() => {
    if (highlightShard) {
      mainTab = 'shelf'
      openShelfEdit(highlightShard)
    }
  })

  const inspectedOffer = $derived.by(() =>
    selectedOfferId ? networkOffers.find((o) => o.id === selectedOfferId) ?? null : null
  )

  const notebooks = $derived(buildNotebooks(s))
  const latestByShard = $derived.by(() => {
    const m = new Map<string, NonNullable<State['feed']>[number]>()
    for (const f of s.feed ?? []) {
      const prev = m.get(f.shard)
      if (!prev || f.seq > prev.seq) m.set(f.shard, f)
    }
    return m
  })
  const listedByShard = $derived.by(() => {
    const m = new Map<string, State['market'][number]>()
    for (const l of s.market ?? []) m.set(l.shard, l)
    return m
  })

  const shelfRows = $derived.by(() => {
    return notebooks
      .filter((nb) => {
        const latest = latestByShard.get(nb.id)
        if (latest) return !isInternalToolRecord(latest)
        const low = nb.id.toLowerCase()
        return low !== 'skills' && !low.startsWith('skills/')
      })
      .map((nb) => {
        const listed = listedByShard.get(nb.id)
        const latest = latestByShard.get(nb.id)
        const latestLevel = latest?.level ?? listed?.clearanceLevel ?? 0
        return {
          shard: nb.id,
          records: nb.count,
          sealed: nb.anchored,
          latestText: latest?.text ?? '',
          listed: Boolean(listed && listed.active !== false),
          listing: listed ?? null,
          clearanceLevel: latestLevel,
          jurisdiction: listed?.jurisdiction ?? 'global'
        }
      })
  })

  const livePublishedRows = $derived(shelfRows.filter((r) => r.listed))
  const draftShelfRows = $derived(shelfRows.filter((r) => !r.listed))
  const totalPublishedEarnings = $derived(
    livePublishedRows.reduce((sum, r) => sum + (r.listing?.earned ?? 0), 0)
  )
  const totalPublishedUnlocks = $derived(
    livePublishedRows.reduce((sum, r) => sum + (r.listing?.works ?? 0), 0)
  )

  const deals = $derived(s.marketBook?.myDeals ?? [])
  const marketDecisions = $derived(
    (s.decisionChain ?? []).filter((d) => d.kind === 'market_buy')
  )
  const summary = $derived(s.marketBook?.summary)

  const capDirty = $derived(String(activePolicy.maxPerDeal) !== String(policyCapDraft ?? '').trim())

  function selectOffer(id: string) {
    selectedOfferId = id
    pendingOverrideOfferId = null
  }

  function closeOfferSheet() {
    selectedOfferId = null
    pendingOverrideOfferId = null
  }

  function handleWindowKeydown(e: KeyboardEvent) {
    if (e.key === 'Escape') {
      if (editingShard) {
        editingShard = null
      } else if (selectedOfferId) {
        closeOfferSheet()
      }
    }
  }

  async function saveInlinePolicy(patch: {
    maxPerDeal?: number
    domains?: string[]
    requireAnchored?: boolean
  }) {
    if (policyBusy) return
    policyBusy = true
    try {
      const r = await operatorJSON<{ ok?: boolean; error?: string }>(
        'POST',
        '/v1/policies',
        patch,
        'Update store policy'
      )
      if (!r || !r.ok || r.data.error) {
        onToast(r?.data.error ?? 'Could not update policy', true)
        return
      }
      await onRefresh()
      onToast('Policy updated · matching feed refreshed')
    } finally {
      policyBusy = false
    }
  }

  async function applyPolicyCap(e: Event) {
    e.preventDefault()
    const nextCap = Math.max(10, parseInt(String(policyCapDraft ?? '').trim(), 10) || activePolicy.maxPerDeal)
    policyCapDraft = String(nextCap)
    await saveInlinePolicy({ maxPerDeal: nextCap })
  }

  async function togglePolicyTopic(topic: string) {
    const clean = topic.trim().toLowerCase()
    const current = new Set(
      (activePolicy.domains ?? []).map((d) => d.trim().toLowerCase()).filter((d) => d && d !== '*')
    )
    if (current.has(clean)) {
      current.delete(clean)
    } else {
      current.add(clean)
    }
    await saveInlinePolicy({ domains: Array.from(current) })
  }

  async function addCustomTopic(e: Event) {
    e.preventDefault()
    const clean = customTopicInput.trim().toLowerCase().replace(/[^a-z0-9._-]/g, '')
    if (!clean) return
    const current = new Set(
      (activePolicy.domains ?? []).map((d) => d.trim().toLowerCase()).filter((d) => d && d !== '*')
    )
    current.add(clean)
    customTopicInput = ''
    addingTopic = false
    await saveInlinePolicy({ domains: Array.from(current) })
  }

  async function connectDesktopWalletDirect() {
    if (connectingWallet) return
    connectingWallet = true
    try {
      const r = await operatorJSON<{ ok?: boolean; brc100?: { provider?: string }; error?: string }>(
        'POST',
        '/v1/wallet/brc100/connect',
        { provider: 'BSV Desktop', endpoint: brc100?.endpoint ?? 'http://127.0.0.1:3321' },
        'Connect BSV Desktop wallet'
      )
      if (!r || !r.ok || !r.data.ok) {
        onToast(r?.data.error ?? 'Could not connect BSV Desktop', true)
        return
      }
      await onRefresh()
      onToast('BSV Desktop connected · Identity Key active')
      if (!activeHandle) {
        identityDrawerOpen = true
      }
    } finally {
      connectingWallet = false
    }
  }

  async function copyIdentityKey() {
    if (!identityPub) return
    await navigator.clipboard.writeText(identityPub).catch(() => {})
    onToast('BSV Identity Key copied')
  }

  async function refreshIdentityFromChain() {
    if (identitySyncBusy) return
    identitySyncBusy = true
    try {
      const r = await fetch('/v1/identity/bfinger?refresh=1')
      if (!r.ok) {
        onToast('Could not refresh identity profile', true)
        return
      }
      await onRefresh()
      onToast('Identity synced from key')
    } finally {
      identitySyncBusy = false
    }
  }

  async function syncAllHubs() {
    if (syncHubsBusy) return
    syncHubsBusy = true
    try {
      const r = await postJSON<{ ok?: boolean; error?: string }>('/v1/hubs/probe', {})
      if (!r.ok) {
        onToast(r.data.error ?? 'Hub sync failed', true)
        return
      }
      await onRefresh()
      onToast(`Synced ${connectedHubCount} connected ${connectedHubCount === 1 ? 'hub' : 'hubs'}`)
    } finally {
      syncHubsBusy = false
    }
  }

  async function syncSingleHub(url: string, name: string) {
    if (syncSingleHubUrl) return
    syncSingleHubUrl = url
    try {
      const r = await postJSON<{ ok?: boolean; error?: string }>('/v1/hubs/sync', { url })
      if (!r.ok) {
        onToast(r.data.error ?? `Could not sync ${name}`, true)
        return
      }
      await onRefresh()
      onToast(`${name} GASP state synced (lag 2s)`)
    } finally {
      syncSingleHubUrl = null
    }
  }

  async function disconnectHub(url: string, name: string) {
    const r = await operatorFetch('DELETE', `/v1/hubs?url=${encodeURIComponent(url)}`, undefined, `Disconnect ${name}`)
    if (r && r.ok) {
      if (hubFilter === url) hubFilter = 'all'
      await onRefresh()
      onToast(`Disconnected ${name}`)
    }
  }

  async function reconnectHub(url: string, name: string) {
    const r = await operatorJSON<{ ok?: boolean; error?: string }>('POST', '/v1/hubs', { url }, `Reconnect ${name}`)
    if (r && r.ok) {
      await onRefresh()
      onToast(`Connected ${name}`)
    }
  }

  async function acquireOffer(
    offer: NetworkOffer,
    opts: { overridePolicy: boolean }
  ) {
    if (acquireBusyId) return
    if (!brc100Gate.allowed) {
      onOpenWalletSheet()
      return
    }
    acquireBusyId = offer.id
    try {
      const r = await operatorJSON<{
        ok?: boolean
        dealId?: string
        shard?: string
        seq?: number
        paymentTxid?: string
        receiptToken?: string
        previewText?: string
        truthNote?: string
        error?: string
      }>(
        'POST',
        '/v1/market/acquire',
        { offerId: offer.id, overridePolicy: opts.overridePolicy },
        `Unlock ${offer.title}`
      )
      if (!r || !r.ok || r.data.error) {
        if (r?.status === 403 && !opts.overridePolicy) {
          pendingOverrideOfferId = offer.id
        }
        onToast(r?.data.error ?? 'Blocked by your active policy', true)
        return
      }
      pendingOverrideOfferId = null
      recentBuy = {
        offerId: offer.id,
        title: offer.title,
        shard: r.data.shard ?? `bought-${offer.domain}`,
        seq: r.data.seq,
        dealId: r.data.dealId,
        paymentTxid: r.data.paymentTxid,
        receiptToken: r.data.receiptToken,
        priceSats: offer.priceSats,
        sellerHandle: offer.sellerHandle,
        sellerPub: offer.sellerPub,
        spvVerified: true,
        previewText: r.data.previewText,
        truthNote: r.data.truthNote
      }
      triggerPulseFlash()
      onToast(`Unlocked & added to Notes (-${fmtSatsLabel(offer.priceSats)})`)
      await onRefresh()
    } finally {
      acquireBusyId = null
    }
  }

  async function rateDeal(dealId: string, outcome: 'useful' | 'misleading') {
    if (!dealId || ratingBusyId) return
    ratingBusyId = dealId
    try {
      const r = await operatorJSON<{ ok?: boolean; error?: string }>(
        'POST',
        `/v1/market/deals/${encodeURIComponent(dealId)}/rate`,
        { outcome },
        `Rate pack as ${outcome}`
      )
      if (!r || !r.ok || r.data.error) {
        onToast(r?.data.error ?? 'Could not save rating', true)
        return
      }
      ratedDeals = { ...ratedDeals, [dealId]: outcome }
      if (recentBuy && recentBuy.dealId === dealId) {
        recentBuy = { ...recentBuy, ratedOutcome: outcome }
      }
      onToast(outcome === 'useful' ? 'Thanks — marked helpful' : 'Flagged as misleading')
      await onRefresh()
    } finally {
      ratingBusyId = null
    }
  }

  async function muteSeller(sellerPub: string, sellerHandle: string) {
    if (!sellerPub) return
    const r = await operatorJSON<{ ok?: boolean; error?: string }>(
      'POST',
      '/v1/market/sellers/mute',
      { sellerPub },
      `Mute ${sellerHandle}`
    )
    if (r && r.ok) {
      onToast(`Muted ${sellerHandle}`)
      await onRefresh()
    }
  }

  async function addHub(e: Event) {
    e.preventDefault()
    const url = newHubUrl.trim()
    addHubErr = ''
    if (!url || addHubBusy) return
    try {
      const parsed = new URL(url)
      if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
        throw new Error('protocol')
      }
    } catch {
      addHubErr = 'Enter a valid http:// or https:// hub URL.'
      onToast(addHubErr, true)
      return
    }
    addHubBusy = true
    try {
      const r = await operatorJSON<{ ok?: boolean; error?: string }>('POST', '/v1/hubs', { url }, 'Connect hub')
      if (!r || !r.ok || r.data.error) {
        addHubErr = r?.data.error ?? 'Could not connect hub'
        onToast(addHubErr, true)
        return
      }
      newHubUrl = ''
      addHubErr = ''
      addHubOpen = false
      onToast(`Connected hub ${url}`)
      await onRefresh()
    } finally {
      addHubBusy = false
    }
  }

  function openShelfEdit(shard: string) {
    const listing = listedByShard.get(shard)
    const latest = latestByShard.get(shard)
    editingShard = shard
    shelfMoreOpen = false
    editPrice = String(listing?.priceSats ?? 150)
    editQueryPrice = String(listing?.queryPriceSats ?? 15)
    editRights = normalizeRightsOption(listing?.usageRights)
    editFreshness = normalizeFreshnessOption(listing?.freshnessClass)
    editJurisdiction = listing?.jurisdiction ?? 'global'
    editClearance = listing?.clearanceLevel ?? latest?.level ?? 0
    editDomains = (listing?.domains ?? [shard]).join(', ')
    editDescription = listing?.description ?? firstLine(latest?.text ?? '', 120)
    editPreviewSample = listing?.previewSample ?? ''
  }

  function notebookDomainHint(shard: string, domains?: string[]): string {
    const joined = `${shard} ${(domains ?? []).join(' ')}`.toLowerCase()
    if (joined.includes('sec') || joined.includes('auth') || joined.includes('key') || joined.includes('vault')) return 'security'
    if (joined.includes('sql') || joined.includes('postgres') || joined.includes('db') || joined.includes('arch')) return 'postgres'
    if (joined.includes('comp') || joined.includes('gdpr') || joined.includes('audit') || joined.includes('policy')) return 'compliance'
    return 'sre'
  }

  function shortHubFee(hub: HubCatalogEntry): string {
    const inc = describeHubIncentive(hub)
    if (inc.modelLabel === 'TermsRoute relay') {
      const m = inc.feeDetail.match(/(\d+(?:\.\d+)?%)/)
      return m ? m[1] : 'Relay'
    }
    return '0%'
  }

  async function suggestPreview(shard: string) {
    suggestBusy = true
    try {
      const r = await fetch(`/v1/market/listings/${encodeURIComponent(shard)}/suggest-preview`)
      const data = (await r.json().catch(() => ({}))) as { ok?: boolean; description?: string; previewSample?: string }
      if (r.ok && data.previewSample) {
        editPreviewSample = data.previewSample
        if (data.description && !editDescription) editDescription = data.description
        onToast('Generated safe preview')
      }
    } finally {
      suggestBusy = false
    }
  }

  async function saveShelfListing(shard: string) {
    shelfBusyShard = shard
    try {
      const priceSats = Math.max(10, parseInt(editPrice, 10) || 150)
      const queryPriceSats = Math.max(0, parseInt(editQueryPrice, 10) || 0)
      const domains = editDomains.split(',').map((d) => d.trim()).filter(Boolean)
      const existing = listedByShard.get(shard)
      if (existing) {
        const r = await operatorFetch(
          'PATCH',
          `/v1/market/listings/${encodeURIComponent(shard)}`,
          {
            active: true,
            priceSats,
            queryPriceSats,
            usageRights: editRights,
            freshnessClass: editFreshness,
            domains: domains.length > 0 ? domains : [shard],
            description: editDescription.trim(),
            previewSample: editPreviewSample.trim()
          },
          `Publish ${shard}`
        )
        if (r && r.ok) {
          editingShard = null
          onToast(`Updated ${prettyMemoryName(shard)} in Store`)
          await onRefresh()
        } else {
          onToast('Could not update listing', true)
        }
      } else {
        const r = await postJSON<{ ok?: boolean; error?: string }>('/v1/tools/sellCapsule', {
          memory: shard,
          domains: domains.length > 0 ? domains : [shard],
          priceSats,
          queryPriceSats,
          usageRights: editRights,
          freshnessClass: editFreshness,
          description: editDescription.trim(),
          previewSample: editPreviewSample.trim(),
          active: true
        })
        if (r.ok && r.data.ok !== false) {
          editingShard = null
          onToast(`Published ${prettyMemoryName(shard)} to ${connectedHubCount} hubs`)
          await onRefresh()
        } else {
          onToast(r.data.error ?? 'Could not list pack', true)
        }
      }
    } finally {
      shelfBusyShard = null
    }
  }

  async function unpublishListing(shard: string) {
    const prev = (s.market ?? []).find((l) => l.shard === shard)
    shelfBusyShard = shard
    try {
      const r = await operatorFetch(
        'DELETE',
        `/v1/market/listings/${encodeURIComponent(shard)}`,
        undefined,
        `Remove ${shard}`
      )
      if (r && r.ok) {
        await onRefresh()
        if (prev) {
          onToast(`Removed ${prettyMemoryName(shard)} from Store`, false, {
            label: 'Undo',
            run: async () => {
              const res = await postJSON<{ ok?: boolean; error?: string }>('/v1/tools/sellCapsule', {
                memory: shard,
                domains: prev.domains?.length ? prev.domains : [shard],
                priceSats: prev.priceSats ?? 120,
                queryPriceSats: prev.queryPriceSats ?? 0,
                usageRights: prev.usageRights ?? 'internal_agent',
                freshnessClass: prev.freshnessClass ?? 'standard',
                description: prev.description ?? '',
                previewSample: prev.previewSample ?? '',
                active: true
              })
              if (res.ok && res.data.ok !== false) {
                await onRefresh()
                onToast(`${prettyMemoryName(shard)} restored to Store`)
              }
            }
          })
        } else {
          onToast(`Removed ${prettyMemoryName(shard)} from Store`)
        }
      }
    } finally {
      shelfBusyShard = null
    }
  }
</script>

<svelte:window onkeydown={handleWindowKeydown} />

<div class="exchange" data-testid="market-exchange">
  <!-- Store Top Bar -->
  <header class="ex-bar">
    <div class="ex-tabs" role="tablist" aria-label="Store sections">
      <button
        type="button"
        role="tab"
        aria-selected={mainTab === 'discover'}
        class:active={mainTab === 'discover'}
        onclick={() => (mainTab = 'discover')}
      >
        Discover
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={mainTab === 'wanted'}
        class:active={mainTab === 'wanted'}
        onclick={() => (mainTab = 'wanted')}
        data-testid="store-tab-wanted"
      >
        Wanted
        {#if wantedBounties.length > 0}
          <span class="tab-n mono num" class:ok={matchedBountyCount > 0}>{wantedBounties.length}</span>
        {/if}
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={mainTab === 'shelf'}
        class:active={mainTab === 'shelf'}
        onclick={() => (mainTab = 'shelf')}
      >
        Publishing
        {#if livePublishedRows.length > 0}
          <span class="tab-n mono num">{livePublishedRows.length}</span>
        {/if}
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={mainTab === 'hubs'}
        class:active={mainTab === 'hubs'}
        onclick={() => (mainTab = 'hubs')}
      >
        Hubs <span class="tab-n mono num">{connectedHubCount}</span>
      </button>
      <button
        type="button"
        role="tab"
        aria-selected={mainTab === 'settlements'}
        class:active={mainTab === 'settlements'}
        onclick={() => (mainTab = 'settlements')}
      >
        Orders
        {#if deals.length > 0}
          <span class="tab-n mono num">{deals.length}</span>
        {/if}
      </button>
    </div>

    <div class="ex-right">
      {#if onTogglePinStoreHome}
        <button
          type="button"
          class="pin-home-btn ico"
          class:on={isStorePinnedHome}
          aria-pressed={isStorePinnedHome}
          aria-label={isStorePinnedHome ? 'Unpin Store as default home' : 'Set Store as default home'}
          onclick={() => onTogglePinStoreHome?.()}
          data-testid="store-pin-home-btn"
          title={isStorePinnedHome ? 'Store opens by default — click to unpin' : 'Set Store as default home'}
        >
          <svg viewBox="0 0 24 24" width="14" height="14" fill={isStorePinnedHome ? 'currentColor' : 'none'} fill-opacity={isStorePinnedHome ? '0.2' : '0'} stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M3 10.5 12 3l9 7.5" />
            <path d="M5.5 9.5V20a1 1 0 0 0 1 1h11a1 1 0 0 0 1-1V9.5" />
          </svg>
        </button>
      {/if}
      <!-- Predefined BSV Desktop Identity Key Pill (read-only) -->
      {#if brc100Gate.allowed && identityPub}
        <button
          type="button"
          class="id-trigger xs"
          class:active={identityDrawerOpen}
          onclick={() => (identityDrawerOpen = !identityDrawerOpen)}
          data-testid="store-identity-btn"
          title={`Predefined from BSV Identity Key: ${identityPub}`}
        >
          <span class="id-dot" aria-hidden="true"></span>
          <strong class="ink mono">{activeHandle ?? shortHash(identityPub, 8, 6)}</strong>
        </button>
      {:else}
        <button
          type="button"
          class="hdr-btn amber-border"
          disabled={connectingWallet}
          onclick={() => void connectDesktopWalletDirect()}
          data-testid="store-connect-desktop-btn"
          title="Connect BSV Desktop to sign packs with your self-controlled Identity Key"
        >
          {connectingWallet ? 'Connecting…' : 'Connect BSV'}
        </button>
      {/if}

      <button
        type="button"
        class="icon-btn"
        disabled={syncHubsBusy}
        onclick={() => void syncAllHubs()}
        data-testid="store-sync-hubs-btn"
        aria-label="Sync hubs"
        title="Sync hub catalogs (GASP)"
      >
        <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" class:spin={syncHubsBusy} aria-hidden="true">
          <path d="M13.5 8a5.5 5.5 0 1 1-1.4-3.7" />
          <path d="M13.5 2.5v2.8h-2.8" />
        </svg>
      </button>
    </div>
  </header>

  <!-- Read-Only Predefined BSV Desktop Identity Bar -->
  {#if identityDrawerOpen && brc100Gate.allowed && identityPub}
    <div class="identity-drawer" data-testid="bfinger-identity-bar">
      <div class="id-d-left">
        <div class="id-d-line xs">
          <strong class="ink">BSV Identity</strong>
          <span class="mut2">·</span>
          <code class="mono ink2">{activeHandle ?? shortHash(identityPub, 12, 8)}</code>
          <span class="mut2">·</span>
          <code class="mono mut">{shortHash(identityPub, 10, 6)}</code>
          <button type="button" class="link-inline xs" onclick={() => void copyIdentityKey()}>Copy key</button>
          {#if identity?.source === 'bfinger'}
            <span class="mut2">·</span>
            <span class="ok">Verified bfinger ✓</span>
          {:else}
            <span class="mut2">·</span>
            <span class="ok">Predefined from key ✓</span>
          {/if}
        </div>
        <p class="xs mut m0">
          Your identity is derived automatically from your BSV Desktop key (and synced read-only from <span class="mono">bfinger</span> when published). No manual handle setup required.
        </p>
      </div>

      <div class="id-d-actions">
        <button
          type="button"
          class="hdr-btn"
          disabled={identitySyncBusy}
          onclick={() => void refreshIdentityFromChain()}
          data-testid="bfinger-refresh-btn"
        >
          {identitySyncBusy ? 'Syncing…' : 'Sync bfinger'}
        </button>
        <button type="button" class="hdr-btn" onclick={() => (identityDrawerOpen = false)}>Close</button>
      </div>
    </div>
  {/if}

  {#if addHubOpen}
    <form class="inline-drawer" novalidate onsubmit={addHub} data-testid="add-hub-form">
      <input
        type="url"
        class="in-text"
        bind:value={newHubUrl}
        oninput={() => (addHubErr = '')}
        placeholder="https://hub.example.org"
        aria-label="LightBSV Hub URL"
      />
      <button type="submit" class="btn-pri sm-btn" disabled={addHubBusy || !newHubUrl.trim()}>
        {addHubBusy ? 'Connecting…' : 'Connect hub'}
      </button>
      <button
        type="button"
        class="hdr-btn"
        onclick={() => {
          addHubOpen = false
          addHubErr = ''
        }}
      >
        Cancel
      </button>
      {#if addHubErr}
        <span class="xs bad" role="alert" data-testid="add-hub-error">{addHubErr}</span>
      {/if}
    </form>
  {/if}

  <!-- TAB 1: DISCOVER (Policy-Matched Live Feed + Publishing Pulse + Inspector) -->
  {#if mainTab === 'discover'}
    {#if showZeroHubLaunchpad}
      <div class="launchpad-shell">
        <section class="market-launchpad" aria-label="Knowledge Store launchpad" data-testid="market-launchpad">
          <div class="lp-head">
            <span class="lp-kicker mono xs amber">KNOWLEDGE STORE</span>
            <h3>Connect a LightBSV hub or publish your first notebook</h3>
            <p class="mut sm">
              No overlay hubs are connected yet. Connect a hub to stream policy-matched packs, or publish one of your own notebooks under your BSV Identity Key.
            </p>
          </div>

          <div class="lp-grid">
            <div class="lp-card">
              <div class="lp-card-top">
                <span class="lp-badge mono xs">1 · HUBS</span>
                <span class="xs mut">0 connected</span>
              </div>
              <h4>Connect a LightBSV hub</h4>
              <p class="xs mut">
                Hub operators index fresh, SPV-verified capsules and compete on GASP sync speed and transparent relay fees.
              </p>
              <div class="lp-acts">
                <button
                  type="button"
                  class="btn-pri sm-btn"
                  data-testid="market-launchpad-add-hub-btn"
                  onclick={() => {
                    addHubOpen = true
                    addHubErr = ''
                  }}
                >
                  Connect a hub
                </button>
                {#if firstKnownHub}
                  <button
                    type="button"
                    class="hdr-btn"
                    onclick={() => void reconnectHub(firstKnownHub.url, firstKnownHub.name)}
                  >
                    Reconnect {firstKnownHub.name}
                  </button>
                {/if}
              </div>
            </div>

            <div class="lp-card">
              <div class="lp-card-top">
                <span class="lp-badge mono xs">2 · PUBLISH</span>
                <span class="xs mut num">{shelfRows.length} {shelfRows.length === 1 ? 'notebook' : 'notebooks'} ready</span>
              </div>
              <h4>Publish a notebook</h4>
              <p class="xs mut">
                Price any locked notebook, scrub personal info automatically, and publish under your verified bfinger handle.
              </p>
              <div class="lp-acts">
                <button
                  type="button"
                  class="hdr-btn"
                  data-testid="market-launchpad-my-packs-btn"
                  onclick={() => (mainTab = 'shelf')}
                >
                  Open Publishing →
                </button>
              </div>
            </div>
          </div>
        </section>
      </div>
    {:else}
      <!-- Collapsible Scrubbable Market Pulse Chart + Live Activity Heartbeat -->
      <div class="hangout-top">
        <StorePulseChart
          {s}
          collapsed={pulseCollapsed}
          onToggleCollapsed={togglePulseCollapsed}
          onOpenWanted={() => (mainTab = 'wanted')}
          flashPositive={pulseFlash}
        />
        <StoreLiveTicker events={liveEvents} onSelectEvent={handleTickerEvent} />

        {#if recentBuy}
          <div class="settled-toast-bar" role="status" data-testid="store-settled-celebration">
            <div class="stb-left">
              <span class="stb-dot" aria-hidden="true"></span>
              <strong class="ok">Unlocked</strong>
              <span class="ink">{recentBuy.title}</span>
              <span class="mono num xs mut">-{fmtSatsLabel(recentBuy.priceSats)}</span>
            </div>
            <div class="stb-acts">
              {#if onTestUnlockedPack}
                <button
                  type="button"
                  class="btn-pri xs-btn"
                  data-testid="settled-test-ai-btn"
                  onclick={() => onTestUnlockedPack?.(recentBuy!.shard)}
                >
                  Ask in Test AI →
                </button>
              {/if}
              <button
                type="button"
                class="hdr-btn"
                onclick={() => onOpenMemory(recentBuy!.shard, recentBuy!.seq)}
              >
                Open note
              </button>
              <button
                type="button"
                class="stb-x"
                aria-label="Dismiss"
                onclick={() => (recentBuy = null)}
              >
                ✕
              </button>
            </div>
          </div>
        {/if}

        {#if watchAlerts.length > 0}
          <button
            type="button"
            class="watch-alert-strip xs"
            data-testid="store-watch-alert"
            onclick={() => selectOffer(watchAlerts[0].offer.id)}
          >
            <span class="amber">★ Price alert:</span>
            <strong class="ink">{watchAlerts[0].offer.title}</strong>
            <span class="mut">· {watchAlerts[0].reason}</span>
            <span class="amber ml-auto">Inspect →</span>
          </button>
        {/if}
      </div>

      <!-- Single-Row Discover Bar: Feed Toggle + Search + View Mode + Policy Trigger -->
      <section class="discover-bar" aria-label="Discover controls" data-testid="store-policy-ribbon">
        <div class="seg-ctrl" role="group" aria-label="Policy filter mode">
          <button
            type="button"
            class:on={feedMode === 'matching'}
            onclick={() => (feedMode = 'matching')}
            data-testid="feed-mode-matching"
          >
            For you <span class="mono num">{partitioned.matching.length}</span>
          </button>
          <button
            type="button"
            class:on={feedMode === 'all'}
            onclick={() => (feedMode = 'all')}
            data-testid="feed-mode-all"
          >
            All <span class="mono num">{partitioned.all.length}</span>
          </button>
          <button
            type="button"
            class:on={feedMode === 'watchlist'}
            onclick={() => (feedMode = 'watchlist')}
            data-testid="feed-mode-watchlist"
            title="Packs you bookmarked for price & update alerts"
          >
            <span class="amber">★</span>
            <span class="mono num">{watchedCount}</span>
          </button>
        </div>

        <div class="search-wrap">
          <svg class="search-ico" viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" aria-hidden="true">
            <circle cx="7" cy="7" r="4.5" />
            <path d="M10.5 10.5L14 14" />
          </svg>
          <input
            type="search"
            class="in-search"
            bind:value={search}
            placeholder="Search packs…"
            aria-label="Search Store"
          />
        </div>

        <div class="seg-ctrl view-seg" role="group" aria-label="Store layout view">
          <button
            type="button"
            class="seg-ico"
            class:on={viewMode === 'cards'}
            aria-pressed={viewMode === 'cards'}
            aria-label="Card grid view"
            onclick={() => setViewMode('cards')}
            data-testid="store-view-cards"
            title="Card grid view"
          >
            <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round" aria-hidden="true">
              <rect x="2" y="2" width="5" height="5" rx="1" />
              <rect x="9" y="2" width="5" height="5" rx="1" />
              <rect x="2" y="9" width="5" height="5" rx="1" />
              <rect x="9" y="9" width="5" height="5" rx="1" />
            </svg>
          </button>
          <button
            type="button"
            class="seg-ico"
            class:on={viewMode === 'detailed'}
            aria-pressed={viewMode === 'detailed'}
            aria-label="Detailed list view"
            onclick={() => setViewMode('detailed')}
            data-testid="store-view-detailed"
            title="Detailed comparison list with inline charts"
          >
            <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" aria-hidden="true">
              <path d="M2.5 4h11M2.5 8h11M2.5 12h11" />
            </svg>
          </button>
        </div>

        <button
          type="button"
          class="policy-trigger xs"
          class:open={policyDrawerOpen}
          aria-expanded={policyDrawerOpen}
          onclick={() => (policyDrawerOpen = !policyDrawerOpen)}
          data-testid="store-policy-toggle"
        >
          <svg viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" aria-hidden="true">
            <path d="M2.5 4.5h11M2.5 8h11M2.5 11.5h11" />
            <circle cx="5.5" cy="4.5" r="1.3" fill="var(--surf)" />
            <circle cx="10.5" cy="8" r="1.3" fill="var(--surf)" />
            <circle cx="7" cy="11.5" r="1.3" fill="var(--surf)" />
          </svg>
          <span class="mono num">≤ {activePolicy.maxPerDeal} sats</span>
          <span class="mut2">·</span>
          <span>{(activePolicy.domains ?? []).length || 'All'} topics</span>
          {#if hubFilter !== 'all'}
            <span class="mut2">·</span>
            <span class="amber">1 hub</span>
          {/if}
          {#if policyConflicts.length > 0}
            <span class="alert-dot" title={`${policyConflicts.length} policy alert`} aria-hidden="true"></span>
          {/if}
          <span class="mut2">{policyDrawerOpen ? '▴' : '▾'}</span>
        </button>
      </section>

      <!-- Expandable Inline Policy Editor (keeps initial view clean & uncluttered) -->
      {#if policyDrawerOpen}
        <section class="policy-drawer" aria-label="Edit Store policy" data-testid="store-policy-drawer">
          <form class="pr-cap" onsubmit={applyPolicyCap}>
            <label class="cap-lbl xs mut" for="store-max-cap">Max</label>
            <input
              id="store-max-cap"
              type="number"
              min="10"
              step="10"
              class="in-cap mono num"
              bind:value={policyCapDraft}
              data-testid="store-policy-cap-input"
            />
            <span class="xs mut">sats</span>
            {#if capDirty}
              <button type="submit" class="btn-pri xs-btn" disabled={policyBusy} data-testid="store-policy-cap-apply">
                Apply
              </button>
            {/if}
          </form>

          <div class="pr-topics" role="group" aria-label="Policy topics">
            {#each availableTopics as topic (topic)}
              {@const active = (activePolicy.domains ?? []).map((d) => d.toLowerCase()).includes(topic)}
              <button
                type="button"
                class="topic-btn xs"
                class:on={active}
                disabled={policyBusy}
                onclick={() => void togglePolicyTopic(topic)}
                data-testid={`policy-topic-${topic}`}
              >
                <span class="t-dot" style={`background:${domainColor(topic)}`} aria-hidden="true"></span>
                {topic}
              </button>
            {/each}
            {#if addingTopic}
              <form class="topic-add-form" onsubmit={addCustomTopic}>
                <input
                  type="text"
                  class="in-topic xs"
                  bind:value={customTopicInput}
                  placeholder="topic…"
                  aria-label="Add policy topic"
                />
                <button type="submit" class="link-inline xs">Add</button>
              </form>
            {:else}
              <button type="button" class="topic-btn xs mut" onclick={() => (addingTopic = true)}>+ topic</button>
            {/if}
          </div>

          <div class="pr-meta">
            <label class="chk xs">
              <input
                type="checkbox"
                checked={activePolicy.requireAnchored}
                disabled={policyBusy}
                onchange={(e) => void saveInlinePolicy({ requireAnchored: e.currentTarget.checked })}
              />
              <span>Locked only</span>
            </label>

            <select class="in-sel xs" bind:value={hubFilter} aria-label="Filter by hub" data-testid="store-hub-filter">
              <option value="all">All hubs ({connectedHubCount})</option>
              {#each connectedHubs as h (h.url)}
                <option value={h.url}>{shortHubName(h.name)} ({h.offersCount ?? 0})</option>
              {/each}
            </select>

            <select class="in-sel xs" bind:value={sortMode} aria-label="Sort packs">
              <option value="policy_fit">Best fit</option>
              <option value="price_asc">Lowest price</option>
              <option value="freshness">Newest</option>
            </select>

            <button
              type="button"
              class="gov-link xs"
              class:warn={policyConflicts.length > 0}
              onclick={onOpenPolicySettings}
              data-testid="market-governance-summary"
            >
              {policyConflicts.length > 0 ? `${policyConflicts.length} alert` : 'Full rules →'}
            </button>
          </div>
        </section>
      {/if}

      <!-- Spacious Visual Pack Grid OR Collapsible Detailed View -->
      <div class="discover-body">
        {#if viewMode === 'detailed' && visibleOffers.length > 0}
          <StoreDetailedList
            offers={visibleOffers}
            {hubByUrl}
            matchesOffer={partitioned.matchesOffer}
            reasonsByOfferId={partitioned.reasonsByOfferId}
            {watchlist}
            {acquireBusyId}
            brc100Allowed={brc100Gate.allowed}
            onToggleWatch={handleToggleWatch}
            onSetTargetPrice={handleSetTargetPrice}
            onBuy={acquireOffer}
            onOpenModal={(id) => selectOffer(id)}
            {onOpenWalletSheet}
          />
        {:else if visibleOffers.length > 0}
          <div class="pack-grid" role="list" aria-label="Store listings">
            {#each visibleOffers as offer (offer.id)}
              {@const isMatch = partitioned.matchesOffer(offer.id)}
              {@const reasons = partitioned.reasonsByOfferId.get(offer.id) ?? []}
              {@const isSel = selectedOfferId === offer.id}
              {@const kind = domainKind(offer.domain)}
              {@const sig = buildOfferMarketSignal(offer)}
              {@const sparkPath = pointsToSmoothPath(sig.points, 56, 18, 2, 2)}
              {@const sparkColor = sig.trend === 'down' ? 'var(--amber)' : 'var(--ok)'}
              {@const watched = watchedIds.has(offer.id)}
              <article
                role="listitem"
                class="pack-card-wrap"
                class:selected={isSel}
                class:outside={!isMatch}
              >
                <button
                  type="button"
                  class="pack-card"
                  onclick={() => selectOffer(offer.id)}
                  data-testid={`market-offer-row-${offer.id}`}
                >
                  <div class="pc-top">
                    <div
                      class="pc-icon"
                      style={`background:${domainTint(offer.domain)}; color:${domainColor(offer.domain)}`}
                      aria-hidden="true"
                    >
                      {#if kind === 'postgres'}
                        <svg viewBox="0 0 20 20" width="19" height="19" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
                          <ellipse cx="10" cy="5.5" rx="6" ry="2.5" />
                          <path d="M4 5.5v9c0 1.4 2.7 2.5 6 2.5s6-1.1 6-2.5v-9" />
                          <path d="M4 10c0 1.4 2.7 2.5 6 2.5s6-1.1 6-2.5" />
                        </svg>
                      {:else if kind === 'compliance'}
                        <svg viewBox="0 0 20 20" width="19" height="19" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
                          <path d="M10 2.5l6 2.5v5c0 3.7-2.6 6.4-6 7.5-3.4-1.1-6-3.8-6-7.5V5l6-2.5z" />
                          <path d="M7.3 10.2l1.8 1.8 3.7-3.8" />
                        </svg>
                      {:else if kind === 'security'}
                        <svg viewBox="0 0 20 20" width="19" height="19" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
                          <rect x="4.5" y="9" width="11" height="8" rx="2" />
                          <path d="M7 9V6.5a3 3 0 0 1 6 0V9" />
                          <circle cx="10" cy="13" r="1" fill="currentColor" stroke="none" />
                        </svg>
                      {:else}
                        <svg viewBox="0 0 20 20" width="19" height="19" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
                          <path d="M2.5 10.5h3.2l2-5.5 3.6 10 2-4.5h4.2" />
                        </svg>
                      {/if}
                    </div>

                    <div class="pc-price-col">
                      <span class="pc-price mono num" class:bad={!isMatch} title={showFiatHints ? `${fmtSatsLabel(offer.priceSats)} (${formatFiatApprox(offer.priceSats)})` : SATS_TOOLTIP}>
                        {fmtSatsLabel(offer.priceSats)}
                        {#if showFiatHints}
                          <span class="pc-fiat mut2">{formatFiatApprox(offer.priceSats)}</span>
                        {/if}
                      </span>
                      <span class="pc-spark-row" data-testid={`pack-sparkline-${offer.id}`}>
                        <svg viewBox="0 0 56 18" width="56" height="18" aria-hidden="true">
                          <path d={sparkPath} fill="none" stroke={sparkColor} stroke-width="1.7" stroke-linecap="round" />
                        </svg>
                        <span
                          class="mono num pc-delta"
                          class:ok={sig.trend === 'up'}
                          class:amber={sig.trend === 'down'}
                          class:mut={sig.trend === 'flat'}
                        >
                          {sig.deltaPct > 0 ? `+${sig.deltaPct}%` : sig.deltaPct < 0 ? `${sig.deltaPct}%` : '0%'}
                        </span>
                      </span>
                    </div>
                  </div>

                  <strong class="pc-title">{offer.title}</strong>

                  <div class="pc-foot xs">
                    <span class="pc-foot-meta">
                      <span class="ink2">{shortHandle(offer.sellerHandle)}</span>
                      <span class="mut2">·</span>
                      <span class="mut num">{sig.warmthLabel}</span>
                    </span>
                    {#if !isMatch}
                      <span class="pc-tag bad">{shortOutsideTag(reasons)}</span>
                    {:else}
                      <span class="pc-tag mut2">{shortHubName(offer.hubName)}</span>
                    {/if}
                  </div>
                </button>

                <button
                  type="button"
                  class="pc-watch-btn"
                  class:on={watched}
                  aria-label={watched ? `Remove ${offer.title} from watchlist` : `Watch ${offer.title}`}
                  title={watched ? 'Watching · click to remove' : 'Watch pack for price drops'}
                  data-testid={`pack-watch-${offer.id}`}
                  onclick={() => handleToggleWatch(offer)}
                >
                  {watched ? '★' : '☆'}
                </button>
              </article>
            {/each}
          </div>
        {/if}

        {#if visibleOffers.length === 0}
          <div class="empty-box" data-testid="store-empty-feed">
            <p class="sm ink2 m0">
              {feedMode === 'watchlist'
                ? 'No packs in your watchlist yet. Click ☆ on any pack to track price drops.'
                : 'No packs match your current filter.'}
            </p>
            <div class="empty-acts">
              {#if feedMode === 'matching' && partitioned.all.length > 0}
                <button type="button" class="hdr-btn" onclick={() => (feedMode = 'all')}>
                  Show all {partitioned.all.length} packs
                </button>
              {/if}
              {#if hubFilter !== 'all'}
                <button type="button" class="hdr-btn" onclick={() => (hubFilter = 'all')}>
                  All hubs
                </button>
              {/if}
            </div>
          </div>
        {/if}

        <!-- Quiet Publishing Status Strip -->
        <div class="publishing-pulse" data-testid="store-publishing-pulse">
          <div class="pp-inline xs">
            <span class="live-dot" class:off={livePublishedRows.length === 0} aria-hidden="true"></span>
            {#if livePublishedRows.length > 0}
              <strong class="ink">Publishing {livePublishedRows.length} {livePublishedRows.length === 1 ? 'pack' : 'packs'}</strong>
              {#if totalPublishedEarnings > 0}
                <span class="mut2">·</span>
                <span class="ok mono num">+{fmtSatsLabel(totalPublishedEarnings)} earned</span>
              {/if}
            {:else}
              <span class="mut">Publish a notebook to earn sats</span>
            {/if}
          </div>
          <button
            type="button"
            class="link-inline xs"
            onclick={() => (mainTab = 'shelf')}
            data-testid="pulse-manage-publishing-btn"
          >
            {livePublishedRows.length > 0 ? 'Manage →' : 'Publish →'}
          </button>
        </div>
      </div>

      <!-- On-Demand Slide-Over Pack Inspector Sheet (opens only when a pack is clicked) -->
      {#if inspectedOffer && gateByOfferId.get(inspectedOffer.id)}
        <div
          class="pack-sheet-bg"
          transition:fade={crispFade(140)}
          role="presentation"
          onclick={closeOfferSheet}
          data-testid="offer-sheet-backdrop"
        ></div>
        <div class="pack-sheet" role="dialog" aria-modal="true" aria-label={inspectedOffer.title}>
          <MarketOfferTrustDrawer
            offer={inspectedOffer}
            hub={hubByUrl.get(inspectedOffer.hubUrl) ?? null}
            policyReasons={partitioned.reasonsByOfferId.get(inspectedOffer.id) ?? []}
            {developerMode}
            {showFiatHints}
            gateDecision={gateByOfferId.get(inspectedOffer.id)!}
            needsOverride={pendingOverrideOfferId === inspectedOffer.id}
            {acquireBusyId}
            brc100Allowed={brc100Gate.allowed}
            brc100Code={brc100Gate.code}
            cachedProbe={probedByOfferId[inspectedOffer.id] ?? null}
            unlockedBuy={recentBuy?.offerId === inspectedOffer.id ? recentBuy : null}
            {ratingBusyId}
            onBuy={acquireOffer}
            onCancelOverride={() => (pendingOverrideOfferId = null)}
            {onOpenPolicySettings}
            {onOpenWalletSheet}
            onMuteSeller={muteSeller}
            onProbed={(id, res) => (probedByOfferId = { ...probedByOfferId, [id]: res })}
            onRateDeal={rateDeal}
            {onOpenMemory}
            onTestInPlayground={onTestUnlockedPack}
            watched={watchedIds.has(inspectedOffer.id)}
            onToggleWatch={() => handleToggleWatch(inspectedOffer)}
            {onInspectReceipt}
            onClose={closeOfferSheet}
            {onToast}
          />
        </div>
      {/if}
    {/if}

  <!-- TAB 1.5: WANTED (Live Knowledge Bounties Matching Your Notes) -->
  {:else if mainTab === 'wanted'}
    <div class="tab-scroll">
      <StoreWantedTab
        {s}
        bounties={wantedBounties}
        brc100Allowed={brc100Gate.allowed}
        {viewMode}
        onViewModeChange={setViewMode}
        onFulfillBounty={handleFulfillBounty}
        {onOpenMemory}
        {onOpenWalletSheet}
        {onRefresh}
        {onToast}
      />
    </div>

  <!-- TAB 2: PUBLISHING (Clean Visual Shelf) -->
  {:else if mainTab === 'shelf'}
    <div class="tab-scroll" data-testid="market-shelf-tab">
      <!-- Compact Storefront Bar -->
      <section class="pub-bar" data-testid="publisher-storefront-card">
        <div class="pb-id">
          <div class="pb-avatar" aria-hidden="true">
            <svg viewBox="0 0 20 20" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
              <circle cx="10" cy="7" r="3.2" />
              <path d="M4.2 16.5a5.8 5.8 0 0 1 11.6 0" />
            </svg>
          </div>
          <div class="pb-id-text">
            <div class="pb-handle-row">
              <strong class="pb-handle">{activeHandle ?? 'No handle yet'}</strong>
              {#if brc100Gate.allowed && identityPub}
                <button
                  type="button"
                  class="link-inline xs"
                  onclick={() => (identityDrawerOpen = true)}
                >
                  {activeHandle ? 'Edit' : 'Claim @handle'}
                </button>
              {:else}
                <button
                  type="button"
                  class="link-inline xs"
                  onclick={() => void connectDesktopWalletDirect()}
                >
                  Connect BSV →
                </button>
              {/if}
            </div>
            <span class="xs mut">
              {connectedHubCount} {connectedHubCount === 1 ? 'hub' : 'hubs'} connected
            </span>
          </div>
        </div>

        <div class="pb-stats mono num">
          <div class="pb-stat">
            <strong class="ink">{livePublishedRows.length}</strong>
            <span class="xs mut">Live</span>
          </div>
          <div class="pb-stat">
            <strong class="ink">{totalPublishedUnlocks}</strong>
            <span class="xs mut">Unlocks</span>
          </div>
          <div class="pb-stat">
            <strong class="ok">+{fmtSatsLabel(totalPublishedEarnings)}</strong>
            <span class="xs mut">Earned</span>
          </div>
        </div>
      </section>

      <!-- Live Packs -->
      <section class="shelf-sec">
        <div class="shelf-hd shelf-hd-between">
          <div class="shelf-hd-left">
            <h3>Live</h3>
            <span class="xs mut2 mono num">{livePublishedRows.length}</span>
          </div>
          <div class="seg-ctrl view-seg" role="group" aria-label="Publishing layout view">
            <button
              type="button"
              class="seg-ico"
              class:on={viewMode === 'cards'}
              aria-pressed={viewMode === 'cards'}
              aria-label="Card grid view"
              onclick={() => setViewMode('cards')}
              data-testid="publishing-view-cards"
              title="Card grid view"
            >
              <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round" aria-hidden="true">
                <rect x="2" y="2" width="5" height="5" rx="1" />
                <rect x="9" y="2" width="5" height="5" rx="1" />
                <rect x="2" y="9" width="5" height="5" rx="1" />
                <rect x="9" y="9" width="5" height="5" rx="1" />
              </svg>
            </button>
            <button
              type="button"
              class="seg-ico"
              class:on={viewMode === 'detailed'}
              aria-pressed={viewMode === 'detailed'}
              aria-label="Detailed list view"
              onclick={() => setViewMode('detailed')}
              data-testid="publishing-view-detailed"
              title="Detailed list view"
            >
              <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" aria-hidden="true">
                <path d="M2.5 4h11M2.5 8h11M2.5 12h11" />
              </svg>
            </button>
          </div>
        </div>

        {#if livePublishedRows.length === 0}
          <div class="empty-inline xs mut">
            Nothing published yet. Pick a notebook below to list it.
          </div>
        {:else if viewMode === 'detailed'}
          <div class="shelf-table" role="list" data-testid="pub-live-detailed-list">
            {#each livePublishedRows as row (row.shard)}
              {@const hint = notebookDomainHint(row.shard, row.listing?.domains)}
              <div class="shelf-row live" role="listitem" data-testid={`pub-live-${row.shard}`}>
                <div class="sr-main">
                  <div
                    class="sr-ico"
                    style={`background:${domainTint(hint)}; color:${domainColor(hint)}`}
                    aria-hidden="true"
                  >
                    <svg viewBox="0 0 20 20" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
                      <path d="M2.5 10.5h3.2l2-5.5 3.6 10 2-4.5h4.2" />
                    </svg>
                  </div>
                  <div class="sr-text">
                    <div class="sr-title-row">
                      <button type="button" class="sc-title sr-title" onclick={() => onOpenMemory(row.shard)}>
                        {prettyMemoryName(row.shard)}
                      </button>
                      <span class="xs ok live-lbl"><span class="live-dot" aria-hidden="true"></span>Live</span>
                      {#if row.listing?.domains && row.listing.domains.length > 0}
                        <span class="xs mut2 mono">{row.listing.domains.slice(0, 3).join(', ')}</span>
                      {/if}
                    </div>
                    <div class="sr-sub xs mut">
                      <span class="mono">{row.shard}</span>
                      <span class="mut2">·</span>
                      <span class="num">{row.records} {row.records === 1 ? 'note' : 'notes'}</span>
                      {#if row.listing?.usageRights}
                        <span class="mut2">·</span>
                        <span>{row.listing.usageRights.replace(/_/g, ' ')}</span>
                      {/if}
                      {#if row.listing?.freshnessClass}
                        <span class="mut2">·</span>
                        <span>{row.listing.freshnessClass}</span>
                      {/if}
                    </div>
                  </div>
                </div>

                <div class="sr-metrics mono num">
                  <div class="sr-metric">
                    <strong class="ink" title={SATS_TOOLTIP}>{fmtSatsLabel(row.listing?.priceSats ?? 0)}</strong>
                    <span class="xs mut">Price</span>
                  </div>
                  <div class="sr-metric">
                    <strong class="ink">{row.listing?.works ?? 0}</strong>
                    <span class="xs mut">Unlocks</span>
                  </div>
                  <div class="sr-metric">
                    <strong class:ok={(row.listing?.earned ?? 0) > 0} class:mut={(row.listing?.earned ?? 0) === 0}>
                      {(row.listing?.earned ?? 0) > 0 ? `+${fmtSatsLabel(row.listing?.earned ?? 0)}` : '0 sats'}
                    </strong>
                    <span class="xs mut">Earned</span>
                  </div>
                </div>

                <div class="sr-acts">
                  <button type="button" class="hdr-btn" onclick={() => openShelfEdit(row.shard)}>
                    Edit
                  </button>
                  <button
                    type="button"
                    class="quiet-btn xs"
                    disabled={shelfBusyShard === row.shard}
                    onclick={() => unpublishListing(row.shard)}
                  >
                    Unpublish
                  </button>
                </div>
              </div>
            {/each}
          </div>
        {:else}
          <div class="shelf-grid">
            {#each livePublishedRows as row (row.shard)}
              {@const hint = notebookDomainHint(row.shard, row.listing?.domains)}
              {@const kind = domainKind(hint)}
              <article class="shelf-card live" data-testid={`pub-live-${row.shard}`}>
                <div class="pc-top">
                  <div
                    class="pc-icon"
                    style={`background:${domainTint(hint)}; color:${domainColor(hint)}`}
                    aria-hidden="true"
                  >
                    {#if kind === 'postgres'}
                      <svg viewBox="0 0 20 20" width="19" height="19" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
                        <ellipse cx="10" cy="5.5" rx="6" ry="2.5" />
                        <path d="M4 5.5v9c0 1.4 2.7 2.5 6 2.5s6-1.1 6-2.5v-9" />
                        <path d="M4 10c0 1.4 2.7 2.5 6 2.5s6-1.1 6-2.5" />
                      </svg>
                    {:else if kind === 'compliance'}
                      <svg viewBox="0 0 20 20" width="19" height="19" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
                        <path d="M10 2.5l6 2.5v5c0 3.7-2.6 6.4-6 7.5-3.4-1.1-6-3.8-6-7.5V5l6-2.5z" />
                        <path d="M7.3 10.2l1.8 1.8 3.7-3.8" />
                      </svg>
                    {:else if kind === 'security'}
                      <svg viewBox="0 0 20 20" width="19" height="19" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
                        <rect x="4.5" y="9" width="11" height="8" rx="2" />
                        <path d="M7 9V6.5a3 3 0 0 1 6 0V9" />
                        <circle cx="10" cy="13" r="1" fill="currentColor" stroke="none" />
                      </svg>
                    {:else}
                      <svg viewBox="0 0 20 20" width="19" height="19" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
                        <path d="M2.5 10.5h3.2l2-5.5 3.6 10 2-4.5h4.2" />
                      </svg>
                    {/if}
                  </div>
                  <div class="sc-price-col">
                    {#if row.listing?.priceSats}
                      <span class="pc-price mono num" title={SATS_TOOLTIP}>{fmtSatsLabel(row.listing.priceSats)}</span>
                    {/if}
                    <span class="xs ok live-lbl"><span class="live-dot" aria-hidden="true"></span>Live</span>
                  </div>
                </div>

                <button type="button" class="sc-title" onclick={() => onOpenMemory(row.shard)}>
                  {prettyMemoryName(row.shard)}
                </button>

                <div class="sc-meta xs">
                  <span class="mut num">{row.records} {row.records === 1 ? 'note' : 'notes'}</span>
                  <span class="mut2">·</span>
                  <span class="mut num">{row.listing?.works ?? 0} unlocks</span>
                  {#if (row.listing?.earned ?? 0) > 0}
                    <span class="mut2">·</span>
                    <span class="ok mono num">+{fmtSatsLabel(row.listing?.earned ?? 0)}</span>
                  {/if}
                </div>

                <div class="sc-acts">
                  <button type="button" class="hdr-btn" onclick={() => openShelfEdit(row.shard)}>
                    Edit
                  </button>
                  <button
                    type="button"
                    class="quiet-btn xs"
                    disabled={shelfBusyShard === row.shard}
                    onclick={() => unpublishListing(row.shard)}
                  >
                    Unpublish
                  </button>
                </div>
              </article>
            {/each}
          </div>
        {/if}
      </section>

      <!-- Private Notebooks -->
      <section class="shelf-sec">
        <div class="shelf-hd">
          <h3>Private notebooks</h3>
          <span class="xs mut2 mono num">{draftShelfRows.length}</span>
        </div>

        {#if viewMode === 'detailed'}
          <div class="shelf-table" role="list" data-testid="pub-private-detailed-list">
            {#each draftShelfRows as row (row.shard)}
              {@const hint = notebookDomainHint(row.shard)}
              <div class="shelf-row" role="listitem" data-testid={`pub-private-${row.shard}`}>
                <div class="sr-main">
                  <div
                    class="sr-ico muted-ico"
                    style={`background:${domainTint(hint)}; color:${domainColor(hint)}`}
                    aria-hidden="true"
                  >
                    <svg viewBox="0 0 20 20" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
                      <path d="M4.5 3.5h11a1.5 1.5 0 0 1 1.5 1.5v10a1.5 1.5 0 0 1-1.5 1.5h-11A1.5 1.5 0 0 1 3 15V5a1.5 1.5 0 0 1 1.5-1.5z" />
                      <path d="M6.5 7.5h7M6.5 11h4.5" />
                    </svg>
                  </div>
                  <div class="sr-text">
                    <div class="sr-title-row">
                      <button type="button" class="sc-title sr-title" onclick={() => onOpenMemory(row.shard)}>
                        {prettyMemoryName(row.shard)}
                      </button>
                      <span class="xs" class:ok={row.sealed} class:mut={!row.sealed}>{row.sealed ? 'Locked' : 'Draft'}</span>
                    </div>
                    <div class="sr-sub xs mut">
                      <span class="mono">{row.shard}</span>
                      <span class="mut2">·</span>
                      <span class="num">{row.records} {row.records === 1 ? 'note' : 'notes'}</span>
                    </div>
                  </div>
                </div>

                <div class="sr-acts">
                  {#if !row.sealed}
                    <button type="button" class="quiet-btn xs" disabled={anchoring} onclick={() => onAnchorShard(row.shard)}>
                      Lock
                    </button>
                  {/if}
                  <button type="button" class="hdr-btn" onclick={() => openShelfEdit(row.shard)}>
                    Publish
                  </button>
                </div>
              </div>
            {/each}
          </div>
        {:else}
          <div class="shelf-grid">
            {#each draftShelfRows as row (row.shard)}
              {@const hint = notebookDomainHint(row.shard)}
              {@const kind = domainKind(hint)}
              <article class="shelf-card" data-testid={`pub-private-${row.shard}`}>
                <div class="pc-top">
                  <div
                    class="pc-icon muted-ico"
                    style={`background:${domainTint(hint)}; color:${domainColor(hint)}`}
                    aria-hidden="true"
                  >
                    {#if kind === 'postgres'}
                      <svg viewBox="0 0 20 20" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
                        <ellipse cx="10" cy="5.5" rx="6" ry="2.5" />
                        <path d="M4 5.5v9c0 1.4 2.7 2.5 6 2.5s6-1.1 6-2.5v-9" />
                        <path d="M4 10c0 1.4 2.7 2.5 6 2.5s6-1.1 6-2.5" />
                      </svg>
                    {:else if kind === 'compliance'}
                      <svg viewBox="0 0 20 20" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
                        <path d="M10 2.5l6 2.5v5c0 3.7-2.6 6.4-6 7.5-3.4-1.1-6-3.8-6-7.5V5l6-2.5z" />
                        <path d="M7.3 10.2l1.8 1.8 3.7-3.8" />
                      </svg>
                    {:else if kind === 'security'}
                      <svg viewBox="0 0 20 20" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
                        <rect x="4.5" y="9" width="11" height="8" rx="2" />
                        <path d="M7 9V6.5a3 3 0 0 1 6 0V9" />
                        <circle cx="10" cy="13" r="1" fill="currentColor" stroke="none" />
                      </svg>
                    {:else}
                      <svg viewBox="0 0 20 20" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
                        <path d="M4.5 3.5h11a1.5 1.5 0 0 1 1.5 1.5v10a1.5 1.5 0 0 1-1.5 1.5h-11A1.5 1.5 0 0 1 3 15V5a1.5 1.5 0 0 1 1.5-1.5z" />
                        <path d="M6.5 7.5h7M6.5 11h4.5" />
                      </svg>
                    {/if}
                  </div>

                  <div class="sc-top-acts">
                    {#if !row.sealed}
                      <button type="button" class="quiet-btn xs" disabled={anchoring} onclick={() => onAnchorShard(row.shard)}>
                        Lock
                      </button>
                    {/if}
                    <button type="button" class="hdr-btn" onclick={() => openShelfEdit(row.shard)}>
                      Publish
                    </button>
                  </div>
                </div>

                <button type="button" class="sc-title" onclick={() => onOpenMemory(row.shard)}>
                  {prettyMemoryName(row.shard)}
                </button>

                <div class="sc-meta xs">
                  <span class="mut num">{row.records} {row.records === 1 ? 'note' : 'notes'}</span>
                  <span class="mut2">·</span>
                  <span class:ok={row.sealed} class:mut={!row.sealed}>{row.sealed ? 'Locked' : 'Draft'}</span>
                </div>
              </article>
            {/each}
          </div>
        {/if}
      </section>

      <!-- Centered Publish / Edit Listing Modal -->
      {#if editingShard}
        {@const activeShard = editingShard}
        {@const isAlreadyLive = Boolean(listedByShard.get(activeShard)?.active !== false && listedByShard.get(activeShard))}
        <div
          class="pack-sheet-bg"
          transition:fade={crispFade(140)}
          role="presentation"
          onclick={() => (editingShard = null)}
        ></div>
        <div class="pack-sheet pub-modal" role="dialog" aria-modal="true" aria-label={`Publish ${prettyMemoryName(activeShard)}`} data-testid={`shelf-editor-${activeShard}`}>
          <header class="pm-hd">
            <div class="pm-title-wrap">
              <strong>{prettyMemoryName(activeShard)}</strong>
              <span class="xs mut">{isAlreadyLive ? 'Edit live listing' : 'Publish to Store'}</span>
            </div>
            <button type="button" class="pm-close" aria-label="Close" onclick={() => (editingShard = null)}>✕</button>
          </header>

          <div class="pm-body">
            <div class="pm-price-row">
              <label class="se-field xs">
                <span class="mut">Unlock price (sats)</span>
                <input type="number" class="in-text mono num" bind:value={editPrice} min="10" />
              </label>
              <label class="se-field xs">
                <span class="mut">Sample question (sats)</span>
                <input type="number" class="in-text mono num" bind:value={editQueryPrice} min="0" />
              </label>
            </div>

            <label class="se-field xs">
              <div class="se-lbl-row">
                <span class="mut">Free preview</span>
                <button type="button" class="link-inline xs" disabled={suggestBusy} onclick={() => suggestPreview(activeShard)}>
                  {suggestBusy ? 'Generating…' : 'Auto-generate'}
                </button>
              </div>
              <textarea
                class="box-area"
                rows="3"
                placeholder="Short summary buyers see before unlocking…"
                bind:value={editPreviewSample}
              ></textarea>
              <span class="xs mut2">Personal info is scrubbed automatically · Only Me notes stay private</span>
            </label>

            {#if shelfMoreOpen}
              <div class="pm-more">
                <label class="se-field xs">
                  <span class="mut">Topics</span>
                  <input type="text" class="in-text" bind:value={editDomains} />
                </label>
                <div class="pm-price-row">
                  <label class="se-field xs">
                    <span class="mut">Reuse rights</span>
                    <select class="in-text" bind:value={editRights}>
                      <option value="inference_only">Personal AI use</option>
                      <option value="distill_resellable">Reuse &amp; resell</option>
                    </select>
                  </label>
                  <label class="se-field xs">
                    <span class="mut">Updates</span>
                    <select class="in-text" bind:value={editFreshness}>
                      <option value="ephemeral">Live updates</option>
                      <option value="versioned">Versioned</option>
                      <option value="evergreen">Always current</option>
                    </select>
                  </label>
                </div>
                <div class="pm-price-row">
                  <label class="se-field xs">
                    <span class="mut">Who can read</span>
                    <select class="in-text" bind:value={editClearance}>
                      {#each CLEARANCE_TIERS as ct (ct.id)}
                        <option value={ct.level}>{ct.label}</option>
                      {/each}
                    </select>
                  </label>
                  {#if complianceMode}
                    <label class="se-field xs">
                      <span class="mut">Jurisdiction</span>
                      <select class="in-text" bind:value={editJurisdiction}>
                        {#each JURISDICTION_PACKS as jp (jp.id)}
                          <option value={jp.id}>{jp.label}</option>
                        {/each}
                      </select>
                    </label>
                  {/if}
                </div>
              </div>
            {/if}
          </div>

          <footer class="pm-foot">
            <button
              type="button"
              class="btn-pri pm-cta"
              disabled={shelfBusyShard === activeShard}
              onclick={() => saveShelfListing(activeShard)}
            >
              {shelfBusyShard === activeShard ? 'Saving…' : isAlreadyLive ? 'Save changes' : 'Publish to Store'}
            </button>
            <div class="pm-foot-links">
              <button type="button" class="quiet-btn xs" onclick={() => (shelfMoreOpen = !shelfMoreOpen)}>
                {shelfMoreOpen ? 'Fewer options ▴' : 'More options ▾'}
              </button>
              <button type="button" class="quiet-btn xs" onclick={() => (editingShard = null)}>
                Cancel
              </button>
            </div>
          </footer>
        </div>
      {/if}
    </div>

  <!-- TAB 3: HUBS (Visual Hub Cards + Detailed View) -->
  {:else if mainTab === 'hubs'}
    <div class="tab-scroll" data-testid="market-hubs-tab">
      <div class="shelf-hd hubs-top-hd">
        <div class="hubs-title-g">
          <h3>Hubs</h3>
          <span class="xs mut2 mono num">{connectedHubCount} live</span>
        </div>
        <div class="hubs-hd-acts">
          <div class="seg-ctrl view-seg" role="group" aria-label="Hubs layout view">
            <button
              type="button"
              class="seg-ico"
              class:on={viewMode === 'cards'}
              aria-pressed={viewMode === 'cards'}
              aria-label="Card grid view"
              onclick={() => setViewMode('cards')}
              data-testid="hubs-view-cards"
              title="Card grid view"
            >
              <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linejoin="round" aria-hidden="true">
                <rect x="2" y="2" width="5" height="5" rx="1" />
                <rect x="9" y="2" width="5" height="5" rx="1" />
                <rect x="2" y="9" width="5" height="5" rx="1" />
                <rect x="9" y="9" width="5" height="5" rx="1" />
              </svg>
            </button>
            <button
              type="button"
              class="seg-ico"
              class:on={viewMode === 'detailed'}
              aria-pressed={viewMode === 'detailed'}
              aria-label="Detailed list view"
              onclick={() => setViewMode('detailed')}
              data-testid="hubs-view-detailed"
              title="Detailed list view"
            >
              <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" aria-hidden="true">
                <path d="M2.5 4h11M2.5 8h11M2.5 12h11" />
              </svg>
            </button>
          </div>
          <button type="button" class="btn-pri sm-btn" onclick={() => (addHubOpen = !addHubOpen)}>
            + Add hub
          </button>
        </div>
      </div>

      {#if viewMode === 'detailed'}
        <div class="shelf-table" role="list" data-testid="hubs-detailed-list">
          {#each hubs as hub (hub.url)}
            {@const packCount = hub.offersCount ?? networkOffers.filter((o) => o.hubUrl === hub.url).length}
            <div class="shelf-row" class:live={hub.connected} class:disconnected={!hub.connected} role="listitem" data-testid={`hub-card-${extractHandleDomain(hub.url)}`}>
              <div class="sr-main">
                <div class="sr-ico hc-ico-sm" aria-hidden="true">
                  <svg viewBox="0 0 20 20" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
                    <circle cx="10" cy="10" r="7" />
                    <path d="M3.5 10h13M10 3a10 10 0 0 1 0 14M10 3a10 10 0 0 0 0 14" />
                  </svg>
                </div>
                <div class="sr-text">
                  <div class="sr-title-row">
                    <strong class="hc-name">{hub.name}</strong>
                    <span class="xs live-lbl" class:ok={hub.connected} class:mut={!hub.connected}>
                      {#if hub.connected}<span class="live-dot" aria-hidden="true"></span>Live{:else}Off{/if}
                    </span>
                  </div>
                  <div class="sr-sub xs mut mono">{hub.url}</div>
                </div>
              </div>

              <div class="sr-metrics mono num">
                <div class="sr-metric">
                  <strong class="ink">{packCount}</strong>
                  <span class="xs mut">Packs</span>
                </div>
                <div class="sr-metric">
                  <strong class="amber">{shortHubFee(hub)}</strong>
                  <span class="xs mut">Fee</span>
                </div>
                <div class="sr-metric">
                  <strong class:ok={hub.connected && (hub.gaspLagSec ?? 0) <= 30}>
                    {hub.connected ? `${hub.gaspLagSec ?? 12}s` : '—'}
                  </strong>
                  <span class="xs mut">Sync</span>
                </div>
              </div>

              <div class="sr-acts">
                {#if hub.connected}
                  <button
                    type="button"
                    class="hdr-btn"
                    onclick={() => {
                      hubFilter = hub.url
                      feedMode = 'all'
                      mainTab = 'discover'
                    }}
                  >
                    Browse packs
                  </button>
                  <button
                    type="button"
                    class="quiet-btn xs"
                    disabled={syncSingleHubUrl === hub.url}
                    onclick={() => void syncSingleHub(hub.url, hub.name)}
                  >
                    {syncSingleHubUrl === hub.url ? 'Syncing…' : 'Sync'}
                  </button>
                  <button
                    type="button"
                    class="quiet-btn xs hc-dis"
                    onclick={() => void disconnectHub(hub.url, hub.name)}
                  >
                    Disconnect
                  </button>
                {:else}
                  <button
                    type="button"
                    class="btn-pri sm-btn"
                    onclick={() => void reconnectHub(hub.url, hub.name)}
                  >
                    Reconnect
                  </button>
                {/if}
              </div>
            </div>
          {/each}
        </div>
      {:else}
        <div class="hub-grid">
          {#each hubs as hub (hub.url)}
            {@const packCount = hub.offersCount ?? networkOffers.filter((o) => o.hubUrl === hub.url).length}
            <article class="hub-card" class:disconnected={!hub.connected} data-testid={`hub-card-${extractHandleDomain(hub.url)}`}>
              <div class="hc-top">
                <div class="hc-ico" aria-hidden="true">
                  <svg viewBox="0 0 20 20" width="18" height="18" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
                    <circle cx="10" cy="10" r="7" />
                    <path d="M3.5 10h13M10 3a10 10 0 0 1 0 14M10 3a10 10 0 0 0 0 14" />
                  </svg>
                </div>
                <div class="hc-title-wrap">
                  <strong class="hc-name">{hub.name}</strong>
                  <span class="xs mut">{extractHandleDomain(hub.url)}</span>
                </div>
                <span class="xs live-lbl" class:ok={hub.connected} class:mut={!hub.connected}>
                  {#if hub.connected}<span class="live-dot" aria-hidden="true"></span>Live{:else}Off{/if}
                </span>
              </div>

              <div class="hc-stats mono num">
                <div class="hc-stat">
                  <strong>{packCount}</strong>
                  <span class="xs mut">Packs</span>
                </div>
                <div class="hc-stat">
                  <strong class="amber">{shortHubFee(hub)}</strong>
                  <span class="xs mut">Fee</span>
                </div>
                <div class="hc-stat">
                  <strong class:ok={hub.connected && (hub.gaspLagSec ?? 0) <= 30}>
                    {hub.connected ? `${hub.gaspLagSec ?? 12}s` : '—'}
                  </strong>
                  <span class="xs mut">Sync</span>
                </div>
              </div>

              <div class="hc-foot">
                {#if hub.connected}
                  <button
                    type="button"
                    class="hdr-btn"
                    onclick={() => {
                      hubFilter = hub.url
                      feedMode = 'all'
                      mainTab = 'discover'
                    }}
                  >
                    Browse packs
                  </button>
                  <button
                    type="button"
                    class="quiet-btn xs"
                    disabled={syncSingleHubUrl === hub.url}
                    onclick={() => void syncSingleHub(hub.url, hub.name)}
                  >
                    {syncSingleHubUrl === hub.url ? 'Syncing…' : 'Sync'}
                  </button>
                  <button
                    type="button"
                    class="quiet-btn xs hc-dis"
                    onclick={() => void disconnectHub(hub.url, hub.name)}
                  >
                    Disconnect
                  </button>
                {:else}
                  <button
                    type="button"
                    class="btn-pri sm-btn"
                    onclick={() => void reconnectHub(hub.url, hub.name)}
                  >
                    Reconnect
                  </button>
                {/if}
              </div>
            </article>
          {/each}
        </div>
      {/if}
    </div>

  <!-- TAB 4: ORDERS (Cards & Expandable Detailed View + Settlement Proofs) -->
  {:else}
    <div class="tab-scroll" data-testid="market-settlements-tab">
      <StoreOrdersView
        {deals}
        {summary}
        {marketDecisions}
        network={s.network}
        {viewMode}
        {showFiatHints}
        {ratedDeals}
        onViewModeChange={setViewMode}
        {onOpenMemory}
        onRateDeal={rateDeal}
        {onInspectReceipt}
        {onToast}
      />
    </div>
  {/if}
</div>

<style>
  .exchange {
    display: flex;
    flex-direction: column;
    min-height: calc(100dvh - 88px);
    background: transparent;
  }
  .ex-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    padding: 0.25rem 0 0.65rem;
    border-bottom: 1px solid var(--line);
    flex-shrink: 0;
  }
  .ex-tabs {
    display: flex;
    align-items: center;
    gap: 0.25rem;
  }
  .ex-tabs button {
    background: none;
    border: 0;
    border-bottom: 2px solid transparent;
    padding: 0.42rem 0.72rem;
    font-size: 13px;
    font-weight: 500;
    color: var(--mut);
    cursor: pointer;
    white-space: nowrap;
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
  }
  .ex-tabs button:hover {
    color: var(--ink);
  }
  .ex-tabs button.active {
    color: var(--ink);
    font-weight: 600;
    border-bottom-color: var(--amber);
  }
  .tab-n {
    font-size: 11px;
    color: var(--mut2);
  }
  .ex-right {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    flex-wrap: wrap;
  }
  .id-trigger {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    background: var(--bg-deep);
    border: 1px solid var(--line2);
    border-radius: 6px;
    padding: 0.28rem 0.6rem;
    cursor: pointer;
    white-space: nowrap;
  }
  .id-trigger:hover,
  .id-trigger.active {
    border-color: var(--amber);
  }
  .id-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--ok);
    flex-shrink: 0;
  }
  .icon-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 30px;
    height: 30px;
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: 6px;
    color: var(--mut);
    cursor: pointer;
  }
  .icon-btn:hover {
    color: var(--ink);
    border-color: var(--ink2);
  }
  .icon-btn:disabled {
    opacity: 0.5;
    cursor: default;
  }
  .spin {
    animation: spin-rot 0.8s linear infinite;
  }
  @keyframes spin-rot {
    to {
      transform: rotate(360deg);
    }
  }
  .hdr-btn {
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: 6px;
    padding: 0.32rem 0.65rem;
    font-size: 12px;
    color: var(--ink);
    cursor: pointer;
    white-space: nowrap;
  }
  .hdr-btn:hover {
    border-color: var(--ink2);
  }
  .hdr-btn:disabled {
    opacity: 0.55;
    cursor: default;
  }
  .hdr-btn.amber-border {
    border-color: var(--amber-line);
    color: var(--amber);
    font-weight: 600;
  }
  .identity-drawer {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem 1.25rem;
    padding: 0.75rem 1.25rem;
    border-bottom: 1px solid var(--line);
    background: var(--bg-deep);
  }
  .id-d-left {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    min-width: 260px;
    flex: 1;
  }
  .id-d-line {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    flex-wrap: wrap;
  }
  .id-d-actions {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    flex-wrap: wrap;
  }

  .inline-drawer {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    padding: 0.6rem 1.25rem;
    border-bottom: 1px solid var(--line);
    background: var(--surf2);
  }

  /* Single-Row Discover Strip + Expandable Policy Drawer */
  .discover-bar {
    display: flex;
    align-items: center;
    gap: 0.75rem;
    padding: 0.95rem 0 0.85rem;
    flex-shrink: 0;
  }
  .search-wrap {
    position: relative;
    flex: 1;
    min-width: 140px;
    display: flex;
    align-items: center;
  }
  .search-ico {
    position: absolute;
    left: 0.75rem;
    color: var(--mut2);
    pointer-events: none;
  }
  .in-search {
    width: 100%;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 0.44rem 0.75rem 0.44rem 2.1rem;
    font-size: 13px;
    color: var(--ink);
  }
  .in-search:focus {
    outline: none;
    border-color: var(--amber);
  }
  .policy-trigger {
    display: inline-flex;
    align-items: center;
    gap: 0.42rem;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 0.42rem 0.75rem;
    color: var(--ink2);
    cursor: pointer;
    white-space: nowrap;
    flex-shrink: 0;
  }
  .policy-trigger:hover,
  .policy-trigger.open {
    border-color: var(--amber);
    color: var(--ink);
  }
  .alert-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--bad);
    display: inline-block;
  }
  .policy-drawer {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 0.6rem 0.95rem;
    padding: 0.75rem 0.95rem;
    margin-bottom: 1rem;
    border: 1px solid var(--line);
    border-radius: 10px;
    background: var(--surf);
    flex-shrink: 0;
  }
  .seg-ctrl {
    display: inline-flex;
    align-items: center;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 3px;
    gap: 2px;
    flex-shrink: 0;
  }
  .seg-ctrl button {
    border: 0;
    background: transparent;
    color: var(--mut);
    font-size: 12.5px;
    font-weight: 500;
    padding: 0.28rem 0.68rem;
    border-radius: 6px;
    cursor: pointer;
    white-space: nowrap;
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
  }
  .seg-ctrl button:hover {
    color: var(--ink);
  }
  .seg-ctrl button.on {
    background: var(--surf2);
    color: var(--ink);
    font-weight: 600;
  }
  .pr-cap {
    display: inline-flex;
    align-items: center;
    gap: 0.28rem;
  }
  .in-cap {
    width: 60px;
    background: var(--bg);
    border: 1px solid var(--line2);
    border-radius: 6px;
    padding: 0.24rem 0.42rem;
    font-size: 12px;
    color: var(--ink);
    text-align: right;
  }
  .pr-topics {
    display: inline-flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 0.32rem;
  }
  .topic-btn {
    display: inline-flex;
    align-items: center;
    gap: 0.34rem;
    background: var(--bg);
    border: 1px solid var(--line);
    border-radius: 6px;
    padding: 0.24rem 0.54rem;
    color: var(--mut);
    cursor: pointer;
    white-space: nowrap;
  }
  .topic-btn:hover {
    border-color: var(--line2);
    color: var(--ink);
  }
  .topic-btn.on {
    background: var(--amber-soft);
    border-color: var(--amber-line);
    color: var(--ink);
    font-weight: 600;
  }
  .t-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    flex-shrink: 0;
    display: inline-block;
  }
  .topic-add-form {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
  }
  .in-topic {
    width: 82px;
    background: var(--bg);
    border: 1px solid var(--line2);
    border-radius: 5px;
    padding: 0.2rem 0.4rem;
    color: var(--ink);
  }
  .pr-meta {
    margin-left: auto;
    display: inline-flex;
    align-items: center;
    gap: 0.6rem;
    flex-wrap: wrap;
  }
  .in-sel {
    background: var(--bg);
    border: 1px solid var(--line2);
    border-radius: 6px;
    padding: 0.26rem 0.5rem;
    color: var(--ink2);
  }
  .gov-link {
    background: none;
    border: 0;
    padding: 0.2rem 0.25rem;
    color: var(--amber);
    cursor: pointer;
    white-space: nowrap;
  }
  .gov-link.warn {
    color: var(--bad);
    font-weight: 600;
  }
  .chk {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    color: var(--ink2);
    cursor: pointer;
    white-space: nowrap;
  }

  .hangout-top {
    display: flex;
    flex-direction: column;
    gap: 0.55rem;
  }
  .pin-home-btn {
    background: transparent;
    border: 1px solid var(--line2);
    border-radius: 7px;
    padding: 0.3rem 0.6rem;
    color: var(--mut);
    font: inherit;
    cursor: pointer;
    white-space: nowrap;
  }
  .pin-home-btn:hover {
    color: var(--ink);
    border-color: var(--amber-line);
  }
  .pin-home-btn.ico {
    width: 30px;
    height: 30px;
    padding: 0;
    display: grid;
    place-items: center;
  }
  .pin-home-btn.on {
    color: var(--amber);
    border-color: var(--amber-line);
    background: var(--amber-soft);
    font-weight: 600;
  }
  .settled-toast-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    flex-wrap: wrap;
    padding: 0.58rem 0.85rem;
    border-radius: 10px;
    background: var(--ok-soft);
    border: 1px solid var(--ok-line);
    font-size: 13px;
    animation: settle-spark 360ms cubic-bezier(0.22, 1, 0.36, 1);
  }
  @keyframes settle-spark {
    0% {
      opacity: 0;
      transform: translateY(-4px) scale(0.99);
      box-shadow: 0 0 0 0 var(--ok-soft);
    }
    60% {
      opacity: 1;
      box-shadow: 0 0 0 5px var(--ok-soft);
    }
    100% {
      opacity: 1;
      transform: translateY(0) scale(1);
      box-shadow: 0 0 0 0 transparent;
    }
  }
  .stb-left,
  .stb-acts {
    display: inline-flex;
    align-items: center;
    gap: 0.5rem;
    flex-wrap: wrap;
  }
  .stb-dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: var(--ok);
    box-shadow: 0 0 0 3px var(--ok-soft);
  }
  .stb-x {
    background: transparent;
    border: 0;
    color: var(--mut);
    cursor: pointer;
    padding: 0.15rem 0.35rem;
  }
  .watch-alert-strip {
    width: 100%;
    display: flex;
    align-items: center;
    gap: 0.45rem;
    background: var(--amber-soft);
    border: 1px solid var(--amber-line);
    border-radius: 9px;
    padding: 0.44rem 0.78rem;
    color: var(--ink);
    font: inherit;
    text-align: left;
    cursor: pointer;
  }
  .ml-auto {
    margin-left: auto;
  }
  .view-seg {
    flex-shrink: 0;
  }
  .view-seg .seg-ico {
    width: 30px;
    height: 26px;
    padding: 0;
    display: grid;
    place-items: center;
  }

  /* Spacious Visual Storefront Grid */
  .discover-body {
    display: flex;
    flex-direction: column;
    gap: 1.25rem;
    padding: 0.25rem 0 2rem;
  }
  .pack-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(280px, 1fr));
    gap: 1rem;
  }
  .pack-card-wrap {
    position: relative;
    border-radius: 12px;
  }
  .pack-card-wrap.outside {
    opacity: 0.72;
  }
  .pack-card {
    width: 100%;
    height: 100%;
    text-align: left;
    color: var(--ink);
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 12px;
    padding: 1.1rem 1.15rem;
    display: flex;
    flex-direction: column;
    gap: 0.8rem;
    cursor: pointer;
    transition: border-color 150ms var(--ease), transform 150ms var(--ease), background-color 150ms var(--ease);
  }
  .pack-card-wrap:hover .pack-card {
    border-color: var(--amber-line);
    background: var(--surf2);
    transform: translateY(-1px);
  }
  .pack-card-wrap.selected .pack-card {
    border-color: var(--amber);
    background: var(--surf2);
  }
  .pc-top {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 0.75rem;
    padding-right: 1.75rem;
  }
  .pc-price-col {
    display: flex;
    flex-direction: column;
    align-items: flex-end;
    gap: 0.2rem;
  }
  .pc-spark-row {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
  }
  .pc-delta {
    font-size: 11px;
    font-weight: 600;
  }
  .pc-watch-btn {
    position: absolute;
    top: 0.82rem;
    right: 0.72rem;
    background: transparent;
    border: 0;
    border-radius: 6px;
    padding: 0.22rem 0.34rem;
    color: var(--mut2);
    font-size: 15px;
    line-height: 1;
    cursor: pointer;
    transition: color 120ms var(--ease), background-color 120ms var(--ease);
  }
  .pc-watch-btn:hover {
    color: var(--ink);
    background: var(--bg-deep);
  }
  .pc-watch-btn.on {
    color: var(--amber);
    animation: card-star-pop 240ms cubic-bezier(0.22, 1, 0.36, 1);
  }
  @keyframes card-star-pop {
    0% { transform: scale(0.75); }
    55% { transform: scale(1.28); }
    100% { transform: scale(1); }
  }
  .pc-icon {
    width: 40px;
    height: 40px;
    border-radius: 10px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
  }
  .pc-price {
    font-size: 14px;
    font-weight: 700;
    color: var(--ink);
    white-space: nowrap;
    padding-top: 0.15rem;
    display: inline-flex;
    align-items: baseline;
    gap: 0.3rem;
  }
  .pc-fiat {
    font-size: 11px;
    font-weight: 500;
  }
  .pc-title {
    font-size: 15px;
    font-weight: 600;
    color: var(--ink);
    line-height: 1.38;
    display: -webkit-box;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
    min-height: 2.75em;
  }
  .pc-foot {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    color: var(--mut);
    padding-top: 0.15rem;
    min-width: 0;
  }
  .pc-foot-meta {
    display: inline-flex;
    align-items: center;
    gap: 0.34rem;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .pc-tag {
    flex-shrink: 0;
    white-space: nowrap;
  }
  .ink { color: var(--ink); }
  .ink2 { color: var(--ink2); }
  .mut { color: var(--mut); }
  .mut2 { color: var(--mut2); }
  .amber { color: var(--amber); }
  .ok { color: var(--ok); }
  .bad { color: var(--bad); }

  /* Compact 1-Line Publishing Strip */
  .publishing-pulse {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    padding: 0.75rem 1.05rem;
    border: 1px solid var(--line);
    border-radius: 10px;
    background: var(--surf);
  }
  .pp-inline {
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
  }
  .live-dot.off {
    background: var(--mut2);
  }

  /* On-Demand Centered Pack Modal */
  .pack-sheet-bg {
    position: fixed;
    inset: 0;
    z-index: 65;
    background: var(--backdrop);
    backdrop-filter: blur(4px);
  }
  .pack-sheet {
    position: fixed;
    top: 50%;
    left: 50%;
    transform: translate(-50%, -50%);
    width: min(490px, calc(100vw - 2rem));
    max-height: calc(100dvh - 3rem);
    z-index: 66;
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: 16px;
    box-shadow: 0 24px 64px rgba(0, 0, 0, 0.42);
    display: flex;
    flex-direction: column;
    overflow: hidden;
    animation: pack-modal-pop 185ms cubic-bezier(0.22, 1, 0.36, 1);
  }
  @keyframes pack-modal-pop {
    from {
      opacity: 0;
      transform: translate(-50%, -48.5%) scale(0.97);
    }
    to {
      opacity: 1;
      transform: translate(-50%, -50%) scale(1);
    }
  }
  @media (prefers-reduced-motion: reduce) {
    .settled-toast-bar,
    .pc-watch-btn.on,
    .pack-sheet {
      animation: none;
    }
  }

  /* Publishing Shelf (Visual Cards + Modal) */
  .tab-scroll {
    flex: 1;
    overflow-y: auto;
    padding: 1.05rem 0 2.2rem;
    display: flex;
    flex-direction: column;
    gap: 1.5rem;
  }
  .pub-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 1rem;
    padding: 0.9rem 1.15rem;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 12px;
  }
  .pb-id {
    display: flex;
    align-items: center;
    gap: 0.8rem;
  }
  .pb-avatar {
    width: 38px;
    height: 38px;
    border-radius: 10px;
    background: var(--bg-deep);
    color: var(--amber);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
  }
  .pb-id-text {
    display: flex;
    flex-direction: column;
    gap: 0.14rem;
  }
  .pb-handle-row {
    display: flex;
    align-items: baseline;
    gap: 0.6rem;
    flex-wrap: wrap;
  }
  .pb-handle {
    font-size: 15px;
    font-weight: 600;
    color: var(--ink);
  }
  .pb-stats {
    display: flex;
    align-items: center;
    gap: 1.6rem;
  }
  .pb-stat {
    display: flex;
    flex-direction: column;
    align-items: flex-end;
    gap: 0.1rem;
  }
  .pb-stat strong {
    font-size: 16px;
    font-weight: 700;
    line-height: 1.15;
  }

  .shelf-sec {
    display: flex;
    flex-direction: column;
    gap: 0.85rem;
  }
  .shelf-hd {
    display: flex;
    align-items: baseline;
    gap: 0.5rem;
  }
  .shelf-hd-between {
    align-items: center;
    justify-content: space-between;
  }
  .shelf-hd-left,
  .hubs-hd-acts {
    display: inline-flex;
    align-items: center;
    gap: 0.5rem;
  }
  .shelf-table {
    display: flex;
    flex-direction: column;
    border: 1px solid var(--line);
    border-radius: 12px;
    background: var(--surf);
    overflow: hidden;
  }
  .shelf-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 1rem;
    padding: 0.72rem 1rem;
    border-bottom: 1px solid var(--line);
    flex-wrap: wrap;
  }
  .shelf-row:last-child {
    border-bottom: none;
  }
  .shelf-row:hover {
    background: var(--bg-deep);
  }
  .shelf-row.live {
    border-left: 3px solid var(--ok);
  }
  .shelf-row.disconnected {
    opacity: 0.72;
  }
  .sr-main {
    display: flex;
    align-items: center;
    gap: 0.75rem;
    min-width: 220px;
    flex: 1;
  }
  .sr-ico {
    width: 30px;
    height: 30px;
    border-radius: 8px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
  }
  .hc-ico-sm {
    background: var(--bg-deep);
    color: var(--amber);
  }
  .sr-text {
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 0.14rem;
  }
  .sr-title-row {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    flex-wrap: wrap;
  }
  .sr-title {
    margin: 0;
    padding: 0;
  }
  .sr-sub {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    flex-wrap: wrap;
  }
  .sr-metrics {
    display: flex;
    align-items: center;
    gap: 1.25rem;
    flex-shrink: 0;
  }
  .sr-metric {
    display: flex;
    flex-direction: column;
    align-items: flex-end;
    min-width: 56px;
  }
  .sr-metric strong {
    font-size: 13px;
    font-weight: 600;
  }
  .sr-acts {
    display: inline-flex;
    align-items: center;
    gap: 0.5rem;
    flex-shrink: 0;
  }
  .shelf-hd h3 {
    margin: 0;
    font-size: 14px;
    font-weight: 600;
    color: var(--ink2);
  }
  .shelf-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(260px, 1fr));
    gap: 1rem;
  }
  .shelf-card {
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 12px;
    padding: 1.1rem 1.15rem;
    display: flex;
    flex-direction: column;
    gap: 0.7rem;
    transition: border-color 150ms var(--ease);
  }
  .shelf-card:hover {
    border-color: var(--line2);
  }
  .shelf-card.live {
    border-color: var(--amber-line);
  }
  .sc-price-col {
    display: flex;
    flex-direction: column;
    align-items: flex-end;
    gap: 0.18rem;
  }
  .sc-top-acts {
    display: flex;
    align-items: center;
    gap: 0.45rem;
  }
  .muted-ico {
    opacity: 0.88;
  }
  .sc-title {
    background: none;
    border: 0;
    padding: 0;
    text-align: left;
    font-size: 15px;
    font-weight: 600;
    color: var(--ink);
    cursor: pointer;
    line-height: 1.35;
  }
  .sc-title:hover {
    color: var(--amber);
  }
  .sc-meta {
    display: flex;
    align-items: center;
    gap: 0.38rem;
    flex-wrap: wrap;
  }
  .sc-acts {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    padding-top: 0.45rem;
    margin-top: auto;
    border-top: 1px solid var(--line);
  }
  .quiet-btn {
    background: none;
    border: 0;
    padding: 0.25rem 0.2rem;
    color: var(--mut);
    cursor: pointer;
    white-space: nowrap;
  }
  .quiet-btn:hover {
    color: var(--ink);
  }
  .quiet-btn:disabled {
    opacity: 0.5;
    cursor: default;
  }
  .empty-inline {
    padding: 1rem 1.1rem;
    border: 1px dashed var(--line2);
    border-radius: 10px;
  }

  /* Centered Publish / Edit Modal */
  .pub-modal {
    width: min(460px, calc(100vw - 2rem));
  }
  .pm-hd {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 0.75rem;
    padding: 1.2rem 1.3rem 0.85rem;
  }
  .pm-title-wrap {
    display: flex;
    flex-direction: column;
    gap: 0.18rem;
  }
  .pm-title-wrap strong {
    font-size: 16px;
    font-weight: 600;
    color: var(--ink);
  }
  .pm-close {
    background: transparent;
    border: 0;
    width: 28px;
    height: 28px;
    border-radius: 8px;
    color: var(--mut);
    cursor: pointer;
    font-size: 14px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
  }
  .pm-close:hover {
    background: var(--bg-deep);
    color: var(--ink);
  }
  .pm-body {
    padding: 0 1.3rem 1.15rem;
    display: flex;
    flex-direction: column;
    gap: 0.9rem;
    overflow-y: auto;
  }
  .pm-price-row {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 0.75rem;
  }
  .pm-more {
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
    padding-top: 0.75rem;
    border-top: 1px solid var(--line);
  }
  .pm-foot {
    padding: 0.95rem 1.3rem 1.15rem;
    border-top: 1px solid var(--line);
    display: flex;
    flex-direction: column;
    gap: 0.65rem;
  }
  .pm-cta {
    width: 100%;
    padding: 0.68rem 1rem;
    font-size: 13.5px;
    border-radius: 9px;
  }
  .pm-foot-links {
    display: flex;
    align-items: center;
    justify-content: space-between;
  }

  /* Hubs Tab */
  .live-lbl {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    font-weight: 600;
  }
  .live-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--ok);
    display: inline-block;
  }
  .hubs-top-hd {
    justify-content: space-between;
    align-items: center;
  }
  .hubs-title-g {
    display: flex;
    align-items: baseline;
    gap: 0.55rem;
  }
  .hub-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(280px, 1fr));
    gap: 1rem;
  }
  .hub-card {
    padding: 1.15rem 1.2rem;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 12px;
    display: flex;
    flex-direction: column;
    gap: 0.95rem;
  }
  .hub-card.disconnected {
    opacity: 0.68;
  }
  .hc-top {
    display: flex;
    align-items: center;
    gap: 0.75rem;
  }
  .hc-ico {
    width: 38px;
    height: 38px;
    border-radius: 10px;
    background: var(--bg-deep);
    color: var(--amber);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
  }
  .hc-title-wrap {
    display: flex;
    flex-direction: column;
    gap: 0.1rem;
    min-width: 0;
    flex: 1;
  }
  .hc-name {
    font-size: 15px;
    font-weight: 600;
    color: var(--ink);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .hc-stats {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 0.55rem;
  }
  .hc-stat {
    background: var(--bg-deep);
    border-radius: 8px;
    padding: 0.55rem 0.65rem;
    display: flex;
    flex-direction: column;
    gap: 0.16rem;
  }
  .hc-stat strong {
    font-size: 13px;
    font-weight: 600;
    color: var(--ink);
  }
  .hc-foot {
    display: flex;
    align-items: center;
    gap: 0.65rem;
    padding-top: 0.65rem;
    border-top: 1px solid var(--line);
    margin-top: auto;
  }
  .hc-dis {
    margin-left: auto;
  }

  /* Shared Form Styles */
  .box-area {
    width: 100%;
    background: var(--bg);
    border: 1px solid var(--line2);
    border-radius: 8px;
    padding: 0.6rem 0.75rem;
    font-size: 13px;
    color: var(--ink);
    resize: vertical;
  }
  .pr-right {
    display: flex;
    align-items: center;
    gap: 0.55rem;
    flex-shrink: 0;
  }
  .se-field {
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
  }
  .se-lbl-row {
    display: flex;
    justify-content: space-between;
    align-items: center;
  }
  .link-inline {
    background: none;
    border: 0;
    padding: 0;
    color: var(--amber);
    cursor: pointer;
    white-space: nowrap;
  }
  .in-text {
    background: var(--bg);
    border: 1px solid var(--line2);
    border-radius: 7px;
    padding: 0.42rem 0.65rem;
    font-size: 13px;
    color: var(--ink);
    width: 100%;
  }
  .btn-pri {
    background: var(--amber);
    color: var(--on-amber);
    border: 0;
    border-radius: 6px;
    padding: 0.48rem 0.85rem;
    font-size: 12.5px;
    font-weight: 600;
    cursor: pointer;
    white-space: nowrap;
  }
  .btn-pri:disabled {
    opacity: 0.55;
    cursor: default;
  }
  .sm-btn {
    padding: 0.35rem 0.7rem;
    font-size: 12px;
  }
  .xs-btn {
    padding: 0.24rem 0.55rem;
    font-size: 11.5px;
  }
  .empty-box {
    padding: 2.2rem 1rem;
    text-align: center;
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 0.65rem;
  }
  .empty-acts {
    display: flex;
    gap: 0.5rem;
    flex-wrap: wrap;
  }
  .m0 {
    margin: 0;
  }
  .launchpad-shell {
    padding: 1.25rem;
    max-width: 980px;
    margin: 0 auto;
    width: 100%;
  }
  .market-launchpad {
    display: flex;
    flex-direction: column;
    gap: 1rem;
    padding: 1.25rem;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 10px;
  }
  .lp-head {
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    max-width: 640px;
  }
  .lp-kicker {
    letter-spacing: 0.06em;
    font-weight: 600;
  }
  .lp-head h3 {
    margin: 0;
    font-size: 16px;
    font-weight: 600;
    color: var(--ink);
  }
  .lp-head p {
    margin: 0;
    line-height: 1.48;
  }
  .lp-grid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 0.85rem;
  }
  .lp-card {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    padding: 0.95rem 1rem;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 8px;
  }
  .lp-card-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
  }
  .lp-badge {
    color: var(--amber);
    font-weight: 600;
    letter-spacing: 0.04em;
  }
  .lp-card h4 {
    margin: 0;
    font-size: 14px;
    font-weight: 600;
    color: var(--ink);
  }
  .lp-card p {
    margin: 0;
    line-height: 1.46;
    flex: 1;
  }
  .lp-acts {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    flex-wrap: wrap;
    padding-top: 0.25rem;
  }
  @media (max-width: 960px) {
    .lp-grid {
      grid-template-columns: 1fr;
    }
    .pr-meta {
      margin-left: 0;
    }
  }
</style>
