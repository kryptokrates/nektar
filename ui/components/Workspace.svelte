<script lang="ts">
  import { onMount } from 'svelte'
  import type {
    BoxCatalogItem,
    DockClient,
    FeedFragment,
    MemoryDeepLink,
    MemoryDeepLinkAction,
    MemoryModality,
    PlaygroundTab,
    PulseSignal,
    StageLens,
    State,
    ThreadNode,
    VerifyReceiptPayload
  } from '../lib/types'
  import {
    buildNotebooks,
    buildSeals,
    deduplicateFacts,
    describeFact,
    isInternalToolRecord
  } from '../lib/graph'
  import { downloadReceiptBundle, operatorJSON, postJSON, proveReceiptBundle } from '../lib/api'
  import { canSignWithBrc100 } from '../lib/custodyZk'
  import { agoUnix, bytesToBase64, firstLine, fmtSats, prettyMemoryName } from '../lib/format'
  import { buildLensHref, buildMemoryHref } from '../lib/router'
  import { CLEARANCE_TIERS, clearanceTierForLevel, type ClearanceTierId } from '../lib/trust'
  import { detectOntologyConflict, projectFragmentsAtBlock } from '../lib/governance'
  import { isDockLiveState } from '../lib/playground'
  import type { ResolvedTheme } from '../lib/theme'
  import ThreadPanel from './ThreadPanel.svelte'
  import ReceiptXRay from './ReceiptXRay.svelte'
  import MarketDashboard from './MarketDashboard.svelte'
  import PlaygroundView from './PlaygroundView.svelte'
  import TelemetryDashboard from './TelemetryDashboard.svelte'
  import AgentStatusStrip from './AgentStatusStrip.svelte'
  import QuickstartStoryCard from './QuickstartStoryCard.svelte'

  interface Props {
    s: State
    dockedApps: DockClient[]
    pulse: PulseSignal | null
    lens: StageLens
    playgroundTab?: PlaygroundTab
    playgroundTabSeq?: number
    playgroundMemory?: string
    memoryDeepLink?: MemoryDeepLink | null
    marketEnabled: boolean
    complianceMode?: boolean
    developerMode?: boolean
    theme: ResolvedTheme
    notebookFilter: string
    queuedCount: number
    countdownSec: number
    initialVerifyToken: string
    incomingFiles: File[]
    incomingCapsule: File | null
    incomingReceiptFile: File | null
    onClearVerifyToken: () => void
    onClearMemoryDeepLink?: () => void
    onClearIncoming: () => void
    onNotebookFilterChange: (nb: string) => void
    onSelectLens: (l: StageLens) => void
    onNavigateUrl?: (href: string, replace?: boolean) => void
    onPlaygroundTabChange?: (tab: PlaygroundTab) => void
    onPlaygroundMemoryChange?: (shard: string) => void
    onOpenAppsSheet: () => void
    onOpenWalletSheet: () => void
    onOpenSettingsSheet: () => void
    onRefreshDock: () => Promise<void>
    onForgetFact: (shard: string, seq: number) => void
    onRefresh: () => Promise<void>
    onToast: (msg: string, isErr?: boolean) => void
  }

  let {
    s,
    dockedApps,
    pulse,
    lens,
    playgroundTab = 'chat',
    playgroundTabSeq = 0,
    playgroundMemory = '',
    memoryDeepLink = null,
    marketEnabled,
    complianceMode = false,
    developerMode = false,
    theme,
    notebookFilter,
    queuedCount,
    countdownSec,
    initialVerifyToken,
    incomingFiles,
    incomingCapsule,
    incomingReceiptFile,
    onClearVerifyToken,
    onClearMemoryDeepLink,
    onClearIncoming,
    onNotebookFilterChange,
    onSelectLens,
    onNavigateUrl,
    onPlaygroundTabChange,
    onPlaygroundMemoryChange,
    onOpenAppsSheet,
    onOpenWalletSheet,
    onOpenSettingsSheet,
    onRefreshDock,
    onForgetFact,
    onRefresh,
    onToast
  }: Props = $props()

  let selected = $state<ThreadNode>(null)
  let history = $state<ThreadNode[]>([])
  let hydratedFact = $state<FeedFragment | null>(null)
  let activeDeepLink = $state<MemoryDeepLink | null>(null)
  let hydrateReqId = 0

  function selectNode(next: ThreadNode, push = false, skipUrlSync = false) {
    if (push && selected) history = [...history, selected]
    else if (!push) history = []
    selected = next
    if (!skipUrlSync && next?.kind === 'fact') {
      if (
        activeDeepLink &&
        (activeDeepLink.shard !== next.shard || (activeDeepLink.seq && activeDeepLink.seq !== next.seq))
      ) {
        activeDeepLink = null
      }
      onNavigateUrl?.(
        buildMemoryHref({
          shard: next.shard,
          seq: next.seq,
          receipt: activeDeepLink?.receipt,
          cite: activeDeepLink?.cite,
          rev: activeDeepLink?.rev
        })
      )
    }
  }

  function goBack() {
    if (history.length === 0) return
    const prev = history[history.length - 1]
    history = history.slice(0, -1)
    selected = prev
    if (prev?.kind === 'fact') {
      onNavigateUrl?.(buildMemoryHref({ shard: prev.shard, seq: prev.seq }))
    }
  }

  const notebooks = $derived(buildNotebooks(s))
  const totalNotebookNotes = $derived(notebooks.reduce((sum, nb) => sum + nb.count, 0))
  const seals = $derived(buildSeals(s))
  const anchorMode = $derived(s.anchorPolicy?.mode ?? 'auto')
  const cadenceSec = $derived(s.anchorPolicy?.cadenceSec ?? 20)
  const ringCirc = 2 * Math.PI * 6
  const ringOffset = $derived(
    queuedCount > 0 && anchorMode === 'auto'
      ? ringCirc * (1 - Math.max(0, Math.min(cadenceSec, cadenceSec - countdownSec)) / cadenceSec)
      : 0
  )

  const listedByShard = $derived.by(() => {
    const m = new Map<string, State['market'][number]>()
    for (const l of s.market ?? []) m.set(l.shard, l)
    return m
  })

  const cascadeByCoord = $derived.by(() => {
    const m = new Map<string, NonNullable<State['cascadeInbox']>[number]>()
    for (const item of s.cascadeInbox ?? []) {
      const seq = item.newDerivedSeq || item.oldDerivedSeq
      const key = `${item.derivedShard}#${seq}`
      if (!m.has(key)) m.set(key, item)
    }
    return m
  })

  // Memories state
  let rememberText = $state('')
  let rememberShard = $state('default')
  let newNotebookMode = $state(false)
  let newNotebookName = $state('')
  let rememberInputEl = $state<HTMLInputElement | null>(null)
  let rememberLevel = $state<number>(25)
  let rememberModality = $state<MemoryModality>('fact')
  let rememberSla = $state('')
  let rememberSourceCoord = $state('')
  let rememberOptsOpen = $state(false)
  let rememberBusy = $state(false)
  let originFilter = $state<'all' | 'mine' | 'bought'>('all')
  let clearanceFilter = $state<'all' | ClearanceTierId>('all')
  let memFiltersOpen = $state(false)
  let asOfBlock = $state<number | null>(null)
  let searchQuery = $state('')
  let remoteFeed = $state<FeedFragment[] | null>(null)
  let feedReqId = 0
  let importOpen = $state(false)
  let importSource = $state('')
  let importBusy = $state(false)
  let fileInputEl = $state<HTMLInputElement | null>(null)

  // Inline 1-way Share / Subscriptions drawer state
  interface SyncSubscriptionRow {
    subId: string
    role?: string
    mode?: string
    shard: string
    targetShard?: string
    buyerPub?: string
    sellerPub?: string
    feedUrl?: string
    lastBlogsSeq?: number
    active: boolean
  }
  interface SyncStatusPayload {
    enabled?: boolean
    identityPub?: string
    headCommits?: Record<string, string>
    subscriptions?: SyncSubscriptionRow[]
  }
  let shareOpen = $state(false)
  let syncBusy = $state(false)
  let sharePeerInput = $state('')
  let shareMutual = $state(false)
  let shareInviteOut = $state('')
  let followInviteInput = $state('')
  let syncStatus = $state<SyncStatusPayload | null>(null)

  const activeShareMemory = $derived(
    notebookFilter ? notebookFilter : newNotebookMode ? sanitizeNotebookSlug(newNotebookName) || 'default' : rememberShard || 'default'
  )
  const activeHeadCommit = $derived(syncStatus?.headCommits?.[activeShareMemory] ?? '')
  const activeSubscribers = $derived(
    (syncStatus?.subscriptions ?? []).filter(
      (r) => r.active && r.role === 'subscriber' && r.shard === activeShareMemory
    )
  )
  const activeFollowedPeers = $derived(
    (syncStatus?.subscriptions ?? []).filter(
      (r) => r.active && r.role === 'buyer' && (r.targetShard === activeShareMemory || r.shard === activeShareMemory)
    )
  )

  async function refreshSyncStatus() {
    const res = await operatorJSON<SyncStatusPayload>('GET', '/v1/sync/status', undefined, 'Load subscription status')
    if (res?.ok && res.data) {
      syncStatus = res.data
    }
  }

  $effect(() => {
    if (shareOpen) {
      void refreshSyncStatus()
    }
  })

  async function shareActiveMemory() {
    const peer = sharePeerInput.trim()
    if (!peer || syncBusy) return
    syncBusy = true
    try {
      const res = await operatorJSON<{ inviteToken?: string; bboxSent?: boolean; mutualRequested?: boolean; error?: string }>(
        'POST',
        '/v1/sync',
        { action: 'share', memory: activeShareMemory, peer, mutual: shareMutual },
        `Share ${prettyMemoryName(activeShareMemory)} Shareable notes`
      )
      if (!res?.ok) {
        onToast(res?.data?.error || 'Could not share Memory stream', true)
        return
      }
      shareInviteOut = res.data.inviteToken ?? ''
      await operatorJSON('POST', '/v1/sync', { action: 'push', memory: activeShareMemory }, 'Publish Shareable commits')
      sharePeerInput = ''
      await refreshSyncStatus()
      onToast(
        res.data.bboxSent
          ? `Shared ${prettyMemoryName(activeShareMemory)} (Shareable notes only)${res.data.mutualRequested ? ' & requested mutual stream' : ''}`
          : 'Invite token generated (copy to share with peer)'
      )
    } finally {
      syncBusy = false
    }
  }

  async function followInviteStream() {
    const invite = followInviteInput.trim()
    if (!invite || syncBusy) return
    syncBusy = true
    try {
      const res = await operatorJSON<{ ok?: boolean; error?: string }>(
        'POST',
        '/v1/sync',
        { action: 'join', invite, memory: activeShareMemory },
        `Follow 1-way stream into ${prettyMemoryName(activeShareMemory)}`
      )
      if (!res?.ok) {
        onToast(res?.data?.error || 'Invalid or unauthorized invite token', true)
        return
      }
      followInviteInput = ''
      await refreshSyncStatus()
      await onRefresh()
      onToast(`Following peer stream into ${prettyMemoryName(activeShareMemory)}`)
    } finally {
      syncBusy = false
    }
  }

  async function revokeSubscriber(peerPub: string) {
    if (!peerPub || syncBusy) return
    syncBusy = true
    try {
      const res = await operatorJSON<{ newEpoch?: number; error?: string }>(
        'POST',
        '/v1/sync',
        { action: 'revoke', memory: activeShareMemory, peer: peerPub },
        `Revoke subscriber from ${prettyMemoryName(activeShareMemory)}`
      )
      if (!res?.ok) {
        onToast(res?.data?.error || 'Revoke failed', true)
        return
      }
      await refreshSyncStatus()
      onToast(`Revoked subscriber · rotated key to epoch #${res.data.newEpoch ?? '?'}`)
    } finally {
      syncBusy = false
    }
  }

  async function syncSubscriptionsNow() {
    if (syncBusy) return
    syncBusy = true
    try {
      const res = await operatorJSON<{ error?: string }>(
        'POST',
        '/v1/sync',
        { action: 'now', memory: activeShareMemory },
        'Sync Memory commits'
      )
      if (!res?.ok) {
        onToast(res?.data?.error || 'Sync failed', true)
        return
      }
      await refreshSyncStatus()
      await onRefresh()
      onToast(`Synced ${prettyMemoryName(activeShareMemory)}`)
    } finally {
      syncBusy = false
    }
  }

  // First-60-seconds interactive storyline card (auto-hides once complete or dismissed)
  const QS_DISMISS_KEY = 'nektar.quickstart.dismissed'
  const QS_SAVED_KEY = 'nektar.quickstart.saved'
  const SAMPLE_SHARDS = new Set(['welcome', 'architecture-notes', 'incident-runbook', 'security-policy', 'refund-policy'])
  let qsDismissed = $state<boolean>(
    typeof window !== 'undefined' && window.localStorage?.getItem(QS_DISMISS_KEY) === '1'
  )
  let qsUserSaved = $state<boolean>(
    typeof window !== 'undefined' && window.localStorage?.getItem(QS_SAVED_KEY) === '1'
  )
  let qsProving = $state(false)
  function dismissQuickstart() {
    qsDismissed = true
    try {
      window.localStorage.setItem(QS_DISMISS_KEY, '1')
    } catch {}
  }
  function markQuickstartSaved() {
    qsUserSaved = true
    try {
      window.localStorage.setItem(QS_SAVED_KEY, '1')
    } catch {}
  }

  $effect(() => {
    if (notebookFilter) {
      rememberShard = notebookFilter
      newNotebookMode = false
    }
  })

  // Anchor timing controls & BRC-100 signing gate
  let anchoring = $state(false)
  let policyBusy = $state(false)
  let proving = $state(false)
  let brc100Prompt = $state<string | null>(null)
  const brc100Gate = $derived(canSignWithBrc100(s.treasury.brc100, s.network))
  $effect(() => {
    if (brc100Gate.allowed) brc100Prompt = null
  })

  // Verify view state
  let verifyInput = $state('')
  let verifyBusy = $state(false)
  let verifyErr = $state('')
  let externalVerify = $state<{ data: VerifyReceiptPayload; token: string; url: string } | null>(null)
  let verifyPickerEl = $state<HTMLInputElement | null>(null)

  const verifySamples = $derived.by(() => {
    const list = s.receipts?.list ?? []
    const spv = list.find((r) => r.token && !r.zkTier)
    const g1 = list.find((r) => r.token && r.zkTier === 'gear1_plonk')
    const g2 = list.find((r) => r.token && r.zkTier === 'gear2_groth16')
    return [
      spv?.token ? { id: 'spv', label: 'Latest answer proof', token: spv.token } : null,
      s.zk?.enabled && g1?.token ? { id: 'g1', label: 'Private proof (PLONK · Exp)', token: g1.token } : null,
      s.zk?.enabled && g2?.token ? { id: 'g2', label: 'Private proof (Groth16 · Exp)', token: g2.token } : null
    ].filter((x): x is { id: string; label: string; token: string } => Boolean(x))
  })

  // Market dashboard highlight state & WASM tools catalog
  let marketHighlightShard = $state('')
  let marketBusy = $state(false)
  let boxes = $state<BoxCatalogItem[]>([])

  async function loadBoxes() {
    if (!marketEnabled) return
    try {
      const r = await fetch('/v1/boxes/catalog')
      if (r.ok) {
        const j = (await r.json()) as { boxes?: BoxCatalogItem[] }
        boxes = j.boxes ?? []
      }
    } catch {}
  }

  onMount(() => {
    void loadBoxes()
  })

  const isFiltered = $derived(Boolean(notebookFilter || searchQuery.trim()))
  $effect(() => {
    const nb = notebookFilter
    const q = searchQuery.trim()
    const _seq = pulse?.seq ?? 0
    void _seq
    if (!nb && !q) {
      remoteFeed = null
      return
    }
    const id = ++feedReqId
    const t = setTimeout(() => {
      const p = new URLSearchParams({ limit: '60' })
      if (nb) p.set('memory', nb)
      if (q) p.set('q', q)
      void fetch(`/v1/feed?${p.toString()}`)
        .then((r) => (r.ok ? r.json() : null))
        .then((j: { entries?: FeedFragment[] } | null) => {
          if (id === feedReqId) remoteFeed = j?.entries ?? []
        })
        .catch(() => {
          if (id === feedReqId) remoteFeed = null
        })
    }, q ? 160 : 0)
    return () => clearTimeout(t)
  })

  const preCommitCheck = $derived(
    rememberText.trim().length >= 8
      ? detectOntologyConflict(rememberText, s.feed ?? [])
      : { consistent: true as const }
  )

  const historicalBlocks = $derived.by(() => {
    const heights = new Set<number>()
    for (const f of s.feed ?? []) {
      if (f.blockHeight && f.blockHeight > 0) heights.add(f.blockHeight)
      if (f.retractedAtBlock && f.retractedAtBlock > 0) heights.add(f.retractedAtBlock)
    }
    return Array.from(heights).sort((a, b) => b - a)
  })

  const allCleanFacts = $derived.by(() => {
    const rawBase = isFiltered && remoteFeed !== null ? remoteFeed : (s.feed ?? [])
    const base = asOfBlock !== null ? projectFragmentsAtBlock(rawBase, asOfBlock) : rawBase
    const q = searchQuery.trim().toLowerCase()
    const filtered = base.filter((f) => {
      if (isInternalToolRecord(f)) return false
      if (notebookFilter && f.shard !== notebookFilter) return false
      if (!q) return true
      return `${f.shard} ${f.text} ${f.purchase?.sellerHandle ?? ''} ${f.purchase?.offerTitle ?? ''}`.toLowerCase().includes(q)
    })
    return deduplicateFacts(filtered)
  })

  const originCounts = $derived.by(() => {
    let bought = 0
    let mine = 0
    for (const grp of allCleanFacts) {
      if (grp.fact.origin === 'bought') bought += 1
      else mine += 1
    }
    return { all: allCleanFacts.length, mine, bought }
  })

  const visibleFacts = $derived.by(() => {
    return allCleanFacts.filter((g) => {
      if (originFilter === 'bought' && g.fact.origin !== 'bought') return false
      if (originFilter === 'mine' && g.fact.origin === 'bought') return false
      if (clearanceFilter !== 'all' && clearanceTierForLevel(g.fact.level).id !== clearanceFilter) return false
      return true
    })
  })

  let lastLens = $state<StageLens | null>(null)
  $effect(() => {
    if (lens === lastLens && (selected !== null || lens !== 'memories')) return
    lastLens = lens
    history = []
    if (lens === 'memories' && !memoryDeepLink && !activeDeepLink && selected === null && visibleFacts.length > 0) {
      selected = { kind: 'fact', shard: visibleFacts[0].fact.shard, seq: visibleFacts[0].fact.seq }
    } else if (lens === 'market') {
      void loadBoxes()
      selected = null
    } else if (lens !== 'memories') {
      selected = null
    }
  })

  let lastHandledDeepLinkNonce = 0
  $effect(() => {
    if (!memoryDeepLink || memoryDeepLink.nonce === lastHandledDeepLinkNonce) return
    lastHandledDeepLinkNonce = memoryDeepLink.nonce
    void openMemoryInWorkspace(memoryDeepLink.shard, memoryDeepLink.seq, {
      receipt: memoryDeepLink.receipt,
      cite: memoryDeepLink.cite,
      rev: memoryDeepLink.rev,
      quote: memoryDeepLink.quote,
      action: memoryDeepLink.action,
      fromRev: memoryDeepLink.fromRev,
      toRev: memoryDeepLink.toRev,
      fromPopstate: true
    })
  })

  // Keep older hydrated fragments fresh whenever SSE mutations arrive (edit, anchor, restore).
  let lastHydratePulseSeq = 0
  $effect(() => {
    const pSeq = pulse?.seq ?? 0
    if (!pSeq || pSeq === lastHydratePulseSeq || !hydratedFact) return
    lastHydratePulseSeq = pSeq
    const sh = hydratedFact.shard
    const sq = hydratedFact.seq
    void fetch(`/v1/memory-fragment?shard=${encodeURIComponent(sh)}&seq=${sq}`)
      .then((r) => (r.ok ? r.json() : null))
      .then((j: { ok?: boolean; entry?: FeedFragment } | null) => {
        if (j?.ok && j.entry && hydratedFact?.shard === sh && hydratedFact?.seq === sq) {
          hydratedFact = j.entry
        }
      })
      .catch(() => {})
  })

  $effect(() => {
    if (initialVerifyToken) {
      const tok = initialVerifyToken
      onClearVerifyToken()
      verifyInput = tok
      void verifyTokenOrJson(tok)
    }
  })
  $effect(() => {
    if (incomingReceiptFile) {
      const f = incomingReceiptFile
      onClearIncoming()
      void verifyBundleFile(f)
    }
  })
  $effect(() => {
    if (incomingFiles.length > 0) {
      const list = [...incomingFiles]
      onClearIncoming()
      void ingestFiles(list)
    }
  })
  $effect(() => {
    if (incomingCapsule) {
      const f = incomingCapsule
      onClearIncoming()
      void importCapsuleFile(f)
    }
  })

  async function setAnchorMode(mode: 'auto' | 'manual') {
    if (policyBusy || anchorMode === mode) return
    policyBusy = true
    try {
      const r = await operatorJSON<{ ok?: boolean; error?: string }>('POST', '/v1/anchor/policy', { mode }, 'Update anchor schedule')
      if (!r || !r.ok) {
        if (r) onToast(r.data.error ?? 'Could not update anchor schedule', true)
        return
      }
      onToast(mode === 'auto' ? `Auto-seal enabled (${cadenceSec}s)` : 'Manual sealing enabled')
      await onRefresh()
    } finally {
      policyBusy = false
    }
  }

  const qsLiveAgents = $derived(dockedApps.filter((c) => isDockLiveState(c)).length)
  const qsDockedCount = $derived(dockedApps.filter((c) => c.docked || c.health === 'verified').length)
  const qsAgentDone = $derived(qsLiveAgents > 0 || qsDockedCount > 0)
  const qsMemoryDone = $derived(
    qsUserSaved || (s.feed ?? []).some((f) => !isInternalToolRecord(f) && !SAMPLE_SHARDS.has(f.shard))
  )
  const qsProofDone = $derived((s.receipts?.list ?? []).length > 0)
  const showQuickstart = $derived(!qsDismissed && !(qsAgentDone && qsMemoryDone && qsProofDone))

  function sanitizeNotebookSlug(raw: string): string {
    return (
      raw
        .trim()
        .toLowerCase()
        .replace(/[^a-z0-9._/-]+/g, '-')
        .replace(/^-+|-+$/g, '') || 'default'
    )
  }

  async function saveFact(e?: Event) {
    e?.preventDefault()
    const text = rememberText.trim()
    if (!text || rememberBusy) return
    rememberBusy = true
    try {
      const shard = newNotebookMode ? sanitizeNotebookSlug(newNotebookName) : rememberShard || notebookFilter || 'default'
      let refinesPayload: Array<{ targetShard: string; targetSeq: number; kind: string; reason: string }> | undefined
      if (rememberSourceCoord.includes('#')) {
        const [tSh, tSqRaw] = rememberSourceCoord.split('#')
        const tSq = parseInt(tSqRaw, 10)
        if (tSh && tSq > 0) {
          refinesPayload = [{ targetShard: tSh, targetSeq: tSq, kind: 'derived_from', reason: 'linked_in_composer' }]
        }
      }
      const r = await postJSON<{ seq?: number; shard?: string; error?: string }>('/v1/remember', {
        shard,
        text,
        level: rememberLevel,
        modality: rememberModality,
        slaDeadline: rememberModality === 'obligation' && rememberSla.trim() ? rememberSla.trim() : undefined,
        refines: refinesPayload,
        autoAnchor: false
      })
      if (!r.ok) {
        onToast(r.data.error ?? 'Could not save', true)
        return
      }
      rememberText = ''
      rememberSla = ''
      rememberSourceCoord = ''
      if (newNotebookMode) {
        rememberShard = r.data.shard || shard
        newNotebookName = ''
        newNotebookMode = false
      }
      await onRefresh()
      markQuickstartSaved()
      if (r.data.seq) selectNode({ kind: 'fact', shard: r.data.shard || shard, seq: r.data.seq })
      const tierLbl = clearanceTierForLevel(rememberLevel).label
      onToast(
        anchorMode === 'auto'
          ? `Saved in ${prettyMemoryName(r.data.shard || shard)} (${tierLbl}) · locking shortly`
          : `Saved in ${prettyMemoryName(r.data.shard || shard)} (${tierLbl})`
      )
    } finally {
      rememberBusy = false
    }
  }

  function prefillQuickstartMemory(sample: string) {
    rememberText = sample
    rememberInputEl?.focus()
  }

  async function runQuickstartProof() {
    if (qsProving) return
    const existingTok = (s.receipts?.list ?? []).find((r) => r.token)?.token
    if (existingTok) {
      verifyInput = existingTok
      onSelectLens('verify')
      await verifyTokenOrJson(existingTok)
      return
    }
    const cleanFeed = (s.feed ?? []).filter((f) => !isInternalToolRecord(f))
    const targetFact = cleanFeed.find((f) => f.shard !== 'welcome') ?? cleanFeed[0]
    if (!targetFact) {
      prefillQuickstartMemory('Customer #4821 is approved for a $500 refund under our support policy.')
      onToast('Save a note first, then see how the proof works')
      return
    }
    qsProving = true
    try {
      const askRes = await postJSON<{ grounded?: boolean; receiptToken?: string; error?: string }>('/v1/playground/ask', {
        question: firstLine(targetFact.text, 120),
        mode: 'local',
        scope: 'all',
        notebook: targetFact.shard
      })
      const tok = askRes.data.receiptToken
      if (!askRes.ok || !tok) {
        onToast(askRes.data.error ?? 'Open Test AI to try your notes first', true)
        onSelectLens('playground')
        return
      }
      await onRefresh()
      verifyInput = tok
      onSelectLens('verify')
      await verifyTokenOrJson(tok)
      onToast('Proof ready · try clicking "Simulate a fake edit"')
    } finally {
      qsProving = false
    }
  }

  async function ingestFiles(files: File[]) {
    importBusy = true
    try {
      const docs: Array<{ path: string; markdown: string; mediaType?: string }> = []
      for (const f of files.slice(0, 24)) {
        const txt = await f.text()
        if (txt.trim()) docs.push({ path: f.name, markdown: txt, mediaType: f.type || 'text/plain' })
      }
      if (docs.length === 0) return
      const res = await operatorJSON<{ createdFragments?: number }>(
        'POST',
        '/v1/tools/ingest',
        { extractedDocs: docs, scrubPrivate: true, autoAnchor: false, ...(notebookFilter ? { repo: notebookFilter } : {}) },
        'Import files'
      )
      if (!res || !res.ok) {
        if (res) onToast(res.data.error ?? 'Import failed', true)
        return
      }
      importOpen = false
      onToast(`Imported ${res.data.createdFragments ?? docs.length} items`)
      await onRefresh()
    } finally {
      importBusy = false
    }
  }

  async function importSourcePath() {
    const src = importSource.trim()
    if (!src || importBusy) return
    importBusy = true
    try {
      const res = await operatorJSON<{ createdFragments?: number }>(
        'POST',
        '/v1/tools/ingest',
        { source: src, scrubPrivate: true, autoAnchor: false },
        'Import source'
      )
      if (!res || !res.ok) {
        if (res) onToast(res.data.error ?? 'Import failed', true)
        return
      }
      importSource = ''
      importOpen = false
      onToast(`Imported ${res.data.createdFragments ?? 1} items`)
      await onRefresh()
    } finally {
      importBusy = false
    }
  }

  async function importCapsuleFile(f: File) {
    importBusy = true
    try {
      const bytes = new Uint8Array(await f.arrayBuffer())
      const b64 = bytesToBase64(bytes)
      const ins = await fetch('/v1/capsules/inspect', {
        method: 'POST',
        headers: { 'content-type': 'application/octet-stream' },
        body: bytes
      })
      const info = (await ins.json().catch(() => ({}))) as { repo?: string; branch?: string; verification?: { ok?: boolean; reason?: string }; error?: string }
      if (!ins.ok || !info.verification?.ok) {
        onToast(info.verification?.reason || info.error || 'Capsule failed offline verification', true)
        return
      }
      const imp = await operatorJSON(
        'POST',
        '/v1/capsules/import',
        { capsuleBase64: b64, targetRepo: info.repo || 'imported', targetBranch: info.branch || 'main', mergeIntoMain: true },
        'Import verified capsule'
      )
      if (imp && imp.ok) {
        onToast(`Imported ${prettyMemoryName(info.repo || 'capsule')}`)
        await onRefresh()
      }
    } finally {
      importBusy = false
    }
  }

  async function anchorShard(shard?: string) {
    if (anchoring) return
    if (!brc100Gate.allowed) {
      brc100Prompt =
        brc100Gate.reason ??
        'Connect your wallet to lock notes permanently.'
      return
    }
    const targets = shard
      ? [shard]
      : Array.from(new Set((s.feed ?? []).filter((f) => !f.anchorTxid && !f.settled).map((f) => f.shard))).slice(0, 6)
    if (targets.length === 0) return
    anchoring = true
    try {
      for (const sh of targets) {
        const r = await operatorJSON('POST', '/v1/tools/anchor', { shard: sh }, `Lock ${prettyMemoryName(sh)}`)
        if (!r) return
        if (r.status === 409) {
          brc100Prompt = r.data.error ?? 'Connect your wallet to lock notes.'
          return
        }
        if (!r.ok) {
          onToast(r.data.error ?? 'Locking failed', true)
          return
        }
      }
      brc100Prompt = null
      onToast('Locked & tamper-proof')
      await onRefresh()
    } finally {
      anchoring = false
    }
  }

  async function proveFact(f: FeedFragment) {
    if (proving) return
    proving = true
    try {
      let res = await proveReceiptBundle({ memory: f.shard, seq: f.seq })
      if (!res.ok && res.error && res.error.toLowerCase().includes('allow-unanchored')) {
        res = await proveReceiptBundle({ memory: f.shard, seq: f.seq, allowUnanchored: true })
      }
      if (!res.ok || !res.bundle) {
        onToast(res.error ?? 'Could not create proof', true)
        return
      }
      const fname = downloadReceiptBundle(res.bundle, `${f.shard}-${f.seq}`)
      await verifyBundleObject(res.bundle, false)
      onToast(`Downloaded ${fname}`)
      await onRefresh()
    } finally {
      proving = false
    }
  }

  async function verifyBundleObject(bundle: Record<string, unknown>, stayInVerify = true) {
    verifyBusy = true
    verifyErr = ''
    try {
      const r = await fetch('/v1/verify/bundle', {
        method: 'POST',
        headers: { 'content-type': 'application/json', 'X-Nektar-CSRF': '1' },
        body: JSON.stringify(bundle)
      })
      const j = (await r.json().catch(() => ({}))) as {
        ok?: boolean
        verdict?: 'green' | 'amber' | 'red'
        reason?: string
        error?: string
        receiptToken?: string
        answer?: string
        truthNote?: string
        claimProofsVerified?: boolean | number
        premiseAncestorsVerified?: number
        trustReport?: VerifyReceiptPayload['trustReport']
        verifiedSpans?: Array<{ start: number; end: number; sourceIndex: number; text?: string }>
        citations?: Array<{ shard: string; seq: number; anchorTxId?: string; blockHeight?: number; unanchoredDraft?: boolean; preview?: string }>
      }
      if (!r.ok && j.error) {
        verifyErr = j.error
        return
      }
      const cites = j.citations ?? []
      externalVerify = {
        token: j.receiptToken ?? '',
        url: j.receiptToken ? `/verify#${encodeURIComponent(j.receiptToken)}` : '/verify',
        data: {
          ok: j.ok,
          kind: 'memory',
          verdict: j.verdict ?? (j.ok ? 'green' : 'red'),
          reason: j.reason ?? j.error,
          truthNote: j.truthNote,
          receiptToken: j.receiptToken,
          citationsChecked: cites.length,
          citationsMined: cites.filter((c) => Boolean(c.anchorTxId) && !c.unanchoredDraft).length,
          claimProofsVerified: j.claimProofsVerified,
          premiseAncestorsVerified: j.premiseAncestorsVerified,
          trustReport: j.trustReport,
          verifiedSpans: j.verifiedSpans,
          sources: cites.map((c, idx) => ({
            index: idx + 1,
            shard: c.shard,
            seq: c.seq,
            snippet: c.preview,
            settled: Boolean(c.blockHeight && c.blockHeight > 0),
            anchorTxid: c.anchorTxId,
            blockHeight: c.blockHeight
          })),
          receipt: { answer: j.answer, token: j.receiptToken }
        }
      }
      if (!stayInVerify) {
        selectNode({ kind: 'proof', key: j.receiptToken || '__external__', token: j.receiptToken }, true)
      }
    } finally {
      verifyBusy = false
    }
  }

  async function verifyBundleFile(f: File) {
    verifyErr = ''
    try {
      const parsed = JSON.parse(await f.text()) as Record<string, unknown>
      await verifyBundleObject(parsed, true)
    } catch {
      verifyErr = 'Could not read proof file.'
    }
  }

  async function verifyTokenOrJson(raw: string) {
    const clean = raw.trim()
    if (!clean) return
    if (clean.startsWith('{')) {
      try {
        await verifyBundleObject(JSON.parse(clean) as Record<string, unknown>, true)
        return
      } catch {
        verifyErr = 'Invalid JSON.'
        return
      }
    }
    verifyBusy = true
    verifyErr = ''
    try {
      const r = await postJSON<VerifyReceiptPayload>('/v1/verify', { token: clean })
      if (!r.ok && !r.data.verdict) {
        verifyErr = r.data.error ?? 'Could not check proof'
        return
      }
      externalVerify = { data: r.data, token: clean, url: `/verify#${encodeURIComponent(clean)}` }
      tamperActive = false
      lastCleanToken = clean
    } finally {
      verifyBusy = false
    }
  }

  let tamperActive = $state(false)
  let tamperDiff = $state<{ before: string; after: string } | null>(null)
  let lastCleanToken = $state('')

  async function tamperCurrentProof() {
    const tok = externalVerify?.token || lastCleanToken
    if (!tok || verifyBusy) return
    verifyBusy = true
    verifyErr = ''
    try {
      let res = await proveReceiptBundle({ token: tok })
      if (!res.ok && res.error && res.error.toLowerCase().includes('allow-unanchored')) {
        res = await proveReceiptBundle({ token: tok, allowUnanchored: true })
      }
      if (!res.ok || !res.bundle) {
        onToast(res.error ?? 'Could not prepare proof for fake-edit simulation', true)
        return
      }
      const mutated = JSON.parse(JSON.stringify(res.bundle)) as Record<string, unknown>
      let beforeText = ''
      let afterText = ''
      const receiptObj = mutated.receipt as Record<string, unknown> | undefined
      if (receiptObj && typeof receiptObj.answer === 'string') {
        const origAns = receiptObj.answer
        beforeText = firstLine(origAns, 90)
        receiptObj.answer = origAns.includes('$500') ? origAns.replace('$500', '$5000') : `${origAns} [fake edit]`
        afterText = firstLine(receiptObj.answer as string, 90)
      }
      if (typeof mutated.answer === 'string') {
        const origAns = mutated.answer
        if (!beforeText) beforeText = firstLine(origAns, 90)
        mutated.answer = origAns.includes('$500') ? origAns.replace('$500', '$5000') : `${origAns} [fake edit]`
        if (!afterText) afterText = firstLine(mutated.answer as string, 90)
      }
      const citations = mutated.citations
      if (Array.isArray(citations) && citations.length > 0 && typeof citations[0]?.preview === 'string') {
        const orig = citations[0].preview as string
        if (!beforeText) beforeText = firstLine(orig, 90)
        citations[0].preview = orig.includes('$500') ? orig.replace('$500', '$5000') : `${orig} [fake edit]`
        if (!afterText) afterText = firstLine(citations[0].preview as string, 90)
      } else if (citations && typeof citations === 'object') {
        const entries = Object.values(citations as Record<string, Record<string, unknown>>)
        if (entries.length > 0 && entries[0]) {
          const rawData = entries[0].data
          if (typeof rawData === 'string' && rawData.length > 0) {
            try {
              const decoded = atob(rawData)
              if (!beforeText) beforeText = firstLine(decoded, 90)
              const edited = decoded.includes('$500') ? decoded.replace('$500', '$5000') : `${decoded} [fake edit]`
              if (!afterText) afterText = firstLine(edited, 90)
              entries[0].data = btoa(edited)
            } catch {
              entries[0].data = `${rawData.slice(0, -1)}${rawData.endsWith('A') ? 'B' : 'A'}`
            }
          }
          if (typeof entries[0].hdp === 'string' && entries[0].hdp.length > 2) {
            entries[0].hdp = `${entries[0].hdp.startsWith('0') ? '1' : '0'}${entries[0].hdp.slice(1)}`
          }
        }
      }
      if (typeof mutated.bundleHash === 'string' && mutated.bundleHash.length > 2) {
        mutated.bundleHash = `${mutated.bundleHash.startsWith('0') ? '1' : '0'}${mutated.bundleHash.slice(1)}`
      }
      tamperDiff = {
        before: beforeText || 'Saved original wording',
        after: afterText || `${beforeText || 'Original'} [1 word changed]`
      }
      lastCleanToken = tok
      await verifyBundleObject(mutated, true)
      tamperActive = true
    } finally {
      verifyBusy = false
    }
  }

  async function restoreCleanProof() {
    if (!lastCleanToken || verifyBusy) return
    tamperActive = false
    tamperDiff = null
    verifyInput = lastCleanToken
    await verifyTokenOrJson(lastCleanToken)
  }

  async function askMarket(e?: Event, overrideQuestion?: string) {
    e?.preventDefault()
    const q = (overrideQuestion ?? '').trim()
    if (!q || marketBusy) return
    if (!brc100Gate.allowed) {
      onToast(brc100Gate.reason ?? 'Connect your wallet to post requests', true)
      onOpenWalletSheet()
      return
    }
    marketBusy = true
    try {
      const r = await postJSON<{ ok?: boolean; mode?: string; error?: string }>('/v1/tools/buyCapsule', {
        question: q,
        domains: ['general'],
        maxSats: 150
      })
      if (r.status === 409) {
        onToast(r.data.error ?? 'Connect your wallet to post requests', true)
        onOpenWalletSheet()
        return
      }
      if (!r.ok || r.data.ok === false) {
        onToast(r.data.error ?? 'Could not post request', true)
        return
      }
      onToast('Knowledge request posted')
      await onRefresh()
    } finally {
      marketBusy = false
    }
  }

  function openShelfForShard(shard: string) {
    marketHighlightShard = shard
    onSelectLens('market')
  }

  type OpenMemoryOpts = {
    receipt?: string
    cite?: number
    rev?: string
    quote?: string
    action?: MemoryDeepLinkAction
    fromRev?: number
    toRev?: number
    fromPopstate?: boolean
  }

  let localDeepLinkNonce = 10_000

  async function openMemoryInWorkspace(shard: string, seq?: number, opts?: OpenMemoryOpts) {
    const cleanShard = (shard || '').trim()
    if (!cleanShard) return
    const switchedLens = lens !== 'memories'
    originFilter = 'all'
    if (notebookFilter && notebookFilter !== cleanShard) onNotebookFilterChange('')
    if (switchedLens) onSelectLens('memories')

    const nextLink: MemoryDeepLink | null =
      opts?.receipt || opts?.rev || opts?.quote || opts?.action || opts?.fromRev || opts?.toRev
        ? {
            shard: cleanShard,
            seq,
            rev: opts.rev,
            receipt: opts.receipt,
            cite: opts.cite,
            quote: opts.quote,
            action: opts.action,
            fromRev: opts.fromRev,
            toRev: opts.toRev,
            nonce: ++localDeepLinkNonce
          }
        : null
    activeDeepLink = nextLink

    const list = [...(remoteFeed ?? []), ...(s.feed ?? [])]
    const hit =
      (seq ? list.find((f) => f.shard === cleanShard && f.seq === seq) : null) ??
      (!seq ? list.find((f) => f.shard === cleanShard) : null)

    if (hit) {
      hydratedFact = null
      selectNode({ kind: 'fact', shard: hit.shard, seq: hit.seq }, false, true)
      if (!opts?.fromPopstate) {
        onNavigateUrl?.(
          buildMemoryHref({
            shard: hit.shard,
            seq: hit.seq,
            receipt: opts?.receipt,
            cite: opts?.cite,
            rev: opts?.rev,
            quote: opts?.quote,
            action: opts?.action,
            fromRev: opts?.fromRev,
            toRev: opts?.toRev
          }),
          switchedLens
        )
      }
      return
    }

    // Fragment is older than the top-60 feed (or shard-only deep link) — hydrate on demand!
    const reqId = ++hydrateReqId
    try {
      const qs = new URLSearchParams({ shard: cleanShard })
      if (seq && seq > 0) qs.set('seq', String(seq))
      const r = await fetch(`/v1/memory-fragment?${qs.toString()}`)
      if (reqId !== hydrateReqId) return
      if (!r.ok) {
        onToast(`Memory ${seq ? `${cleanShard}#${seq}` : cleanShard} was not found`, true)
        return
      }
      const j = (await r.json()) as { ok?: boolean; entry?: FeedFragment }
      if (!j.ok || !j.entry) {
        onToast(`Memory ${seq ? `${cleanShard}#${seq}` : cleanShard} unavailable`, true)
        return
      }
      hydratedFact = j.entry
      if (activeDeepLink && !activeDeepLink.seq) {
        activeDeepLink = { ...activeDeepLink, seq: j.entry.seq }
      }
      selectNode({ kind: 'fact', shard: j.entry.shard, seq: j.entry.seq }, false, true)
      if (!opts?.fromPopstate) {
        onNavigateUrl?.(
          buildMemoryHref({
            shard: j.entry.shard,
            seq: j.entry.seq,
            receipt: opts?.receipt,
            cite: opts?.cite,
            rev: opts?.rev,
            quote: opts?.quote,
            action: opts?.action,
            fromRev: opts?.fromRev,
            toRev: opts?.toRev
          }),
          switchedLens
        )
      }
    } catch {
      if (reqId === hydrateReqId) {
        onToast(`Could not load memory ${cleanShard}`, true)
      }
    }
  }

  function inspectReceiptInVerify(tok: string) {
    if (!tok) return
    const switchedLens = lens !== 'verify'
    verifyInput = tok
    if (switchedLens) onSelectLens('verify')
    onNavigateUrl?.(buildLensHref('verify', { verifyToken: tok }), switchedLens)
    void verifyTokenOrJson(tok)
  }

  function testMemoryInPlayground(shard: string) {
    onSelectLens('playground')
    onPlaygroundMemoryChange?.(shard)
    onToast(`Test AI scoped to ${prettyMemoryName(shard)}`)
  }

  function openCreateOutputRule() {
    onSelectLens('memories')
    if (notebooks.some((n) => n.id === 'output-rules')) {
      newNotebookMode = false
      rememberShard = 'output-rules'
    } else {
      newNotebookMode = true
      newNotebookName = 'output-rules'
    }
    requestAnimationFrame(() => rememberInputEl?.focus())
  }

  function isSelected(n: ThreadNode): boolean {
    if (!selected || !n || selected.kind !== n.kind) return false
    if (selected.kind === 'fact' && n.kind === 'fact') return selected.shard === n.shard && selected.seq === n.seq
    if (selected.kind === 'proof' && n.kind === 'proof') return selected.key === n.key
    return false
  }
</script>

<input
  bind:this={fileInputEl}
  type="file"
  multiple
  class="hidden"
  onchange={(e) => {
    const inp = e.currentTarget as HTMLInputElement
    const list = Array.from(inp.files ?? [])
    inp.value = ''
    if (list.length === 1 && list[0].name.toLowerCase().endsWith('.nkt')) void importCapsuleFile(list[0])
    else if (list.length > 0) void ingestFiles(list)
  }}
/>

<input
  bind:this={verifyPickerEl}
  type="file"
  accept=".json,application/json"
  class="hidden"
  onchange={(e) => {
    const inp = e.currentTarget as HTMLInputElement
    const f = inp.files?.[0] ?? null
    inp.value = ''
    if (f) void verifyBundleFile(f)
  }}
/>

{#if lens === 'playground'}
  <PlaygroundView
    {s}
    {dockedApps}
    {pulse}
    initialTab={playgroundTab}
    initialTabSeq={playgroundTabSeq}
    scopedMemory={playgroundMemory}
    onClearScopedMemory={() => onPlaygroundMemoryChange?.('')}
    onTabChange={onPlaygroundTabChange}
    {marketEnabled}
    {developerMode}
    {theme}
    onOpenMemory={(sh, seq, opts) => void openMemoryInWorkspace(sh, seq, opts)}
    onCreateOutputRule={openCreateOutputRule}
    onInspectReceipt={inspectReceiptInVerify}
    {onOpenAppsSheet}
    {onRefreshDock}
    onAskMarket={async (q) => {
      onSelectLens('market')
      await askMarket(undefined, q)
    }}
    {onRefresh}
    {onToast}
  />
{:else if lens === 'metrics'}
  <TelemetryDashboard {onRefresh} {onToast} />
{:else if lens === 'verify'}
  <section class="verify-solo" aria-label="Check proof">
    <p class="lens-sub mut sm">Check if an AI answer really came from saved notes — and was never edited.</p>

    {#if externalVerify}
      <form
        class="omnibar"
        onsubmit={(e) => {
          e.preventDefault()
          void verifyTokenOrJson(verifyInput)
        }}
      >
        <label class="sr-only" for="verify-input">Proof code or proof file</label>
        <input
          id="verify-input"
          type="text"
          class="omni-in"
          bind:value={verifyInput}
          placeholder="Paste a proof code or JSON…"
          disabled={verifyBusy}
        />
        <button type="button" class="sub-btn" disabled={verifyBusy} onclick={() => verifyPickerEl?.click()}>
          Choose file
        </button>
        {#if verifyInput.trim()}
          <button type="submit" class="omni-go" disabled={verifyBusy}>{verifyBusy ? 'Checking…' : 'Check proof'}</button>
        {/if}
      </form>
    {/if}

    {#if verifyErr}
      <p class="bad sm">{verifyErr}</p>
    {/if}

    {#if externalVerify && (verifySamples.length > 0 || externalVerify.token || lastCleanToken)}
      <div class="sample-row" role="group" aria-label="Sample proofs">
        {#if verifySamples.length > 0}
          <span class="mut sm">Try another proof:</span>
          {#each verifySamples as sample, idx (sample.id)}
            {#if idx > 0}<span class="mut sm" aria-hidden="true">·</span>{/if}
            <button
              type="button"
              class="sample-btn"
              class:active={externalVerify?.token === sample.token && !tamperActive}
              onclick={() => {
                tamperActive = false
                tamperDiff = null
                verifyInput = sample.token
                void verifyTokenOrJson(sample.token)
              }}
            >
              {sample.label}
            </button>
          {/each}
        {/if}
        {#if externalVerify.token || lastCleanToken}
          {#if verifySamples.length > 0}<span class="mut sm" aria-hidden="true">·</span>{/if}
          {#if tamperActive}
            <button type="button" class="sample-btn active" disabled={verifyBusy} onclick={() => void restoreCleanProof()}>
              Undo fake edit
            </button>
          {:else}
            <button type="button" class="sample-btn bad-sample" disabled={verifyBusy} onclick={() => void tamperCurrentProof()}>
              Simulate a fake edit
            </button>
          {/if}
        {/if}
      </div>
    {/if}

    {#if tamperActive && externalVerify}
      <div class="tamper-banner" role="status" data-testid="tamper-demo-banner">
        <div class="tb-top">
          <strong>✕ Rejected: Tampering detected</strong>
          <button type="button" class="sample-btn active" disabled={verifyBusy} onclick={() => void restoreCleanProof()}>
            Undo fake edit
          </button>
        </div>
        {#if tamperDiff}
          <div class="tb-diff xs">
            <div><span class="mut">Before:</span> <span class="ink2">{tamperDiff.before}</span></div>
            <div><span class="bad">Fake edit:</span> <span class="bad">{tamperDiff.after}</span></div>
          </div>
        {:else}
          <div class="xs mut">We changed 1 letter inside the saved proof and Nektar immediately rejected it.</div>
        {/if}
      </div>
    {/if}

    {#if externalVerify}
      <ReceiptXRay
        data={externalVerify.data}
        token={externalVerify.token}
        verifyUrl={externalVerify.url}
        {developerMode}
        stampAnimate
        onOpenSource={(shard, seq) =>
          void openMemoryInWorkspace(shard, seq, { receipt: externalVerify?.token || undefined })
        }
        onOpenMemory={(shard, seq) => void openMemoryInWorkspace(shard, seq)}
        {onRefresh}
        {onToast}
      />
    {:else}
      <div class="drop-card">
        <button type="button" class="drop-area" onclick={() => verifyPickerEl?.click()}>
          <svg viewBox="0 0 120 36" width="120" height="36" class="drop-chain" aria-hidden="true">
            <line x1="26" y1="18" x2="52" y2="18" stroke="currentColor" stroke-width="1.5" stroke-dasharray="3 3" />
            <line x1="68" y1="18" x2="94" y2="18" stroke="currentColor" stroke-width="1.5" stroke-dasharray="3 3" />
            <circle cx="18" cy="18" r="7" fill="none" stroke="currentColor" stroke-width="1.6" />
            <circle cx="60" cy="18" r="7" fill="none" stroke="currentColor" stroke-width="1.6" />
            <circle cx="102" cy="18" r="7" fill="none" stroke="currentColor" stroke-width="1.6" />
          </svg>
          <strong>Drop a proof file here, or paste a proof code</strong>
          <span>Checks offline that the answer matches saved notes and nothing was edited.</span>
        </button>

        <form
          class="omnibar drop-paste"
          onsubmit={(e) => {
            e.preventDefault()
            void verifyTokenOrJson(verifyInput)
          }}
        >
          <label class="sr-only" for="verify-input">Paste a proof code</label>
          <input
            id="verify-input"
            type="text"
            class="omni-in"
            bind:value={verifyInput}
            placeholder="Paste a proof code here…"
            disabled={verifyBusy}
          />
          <button type="button" class="sub-btn" disabled={verifyBusy} onclick={() => verifyPickerEl?.click()}>
            Choose file
          </button>
          <button type="submit" class="omni-go" disabled={verifyBusy || !verifyInput.trim()}>
            {verifyBusy ? 'Checking…' : 'Check proof'}
          </button>
        </form>

        {#if verifySamples.length > 0}
          <div class="drop-samples">
            <button
              type="button"
              class="btn-pri"
              data-testid="verify-load-sample-btn"
              onclick={() => {
                const first = verifySamples[0]
                tamperActive = false
                tamperDiff = null
                verifyInput = first.token
                void verifyTokenOrJson(first.token)
              }}
            >
              Try a sample proof
            </button>
          </div>
        {/if}
      </div>
    {/if}
  </section>
{:else if lens === 'market' && marketEnabled}
  <section class="market-solo" aria-label="Store dashboard">
    <MarketDashboard
      {s}
      {boxes}
      {anchoring}
      {complianceMode}
      {developerMode}
      highlightShard={marketHighlightShard}
      onAnchorShard={(sh) => anchorShard(sh)}
      onOpenMemory={openMemoryInWorkspace}
      onInspectReceipt={inspectReceiptInVerify}
      onOpenPolicySettings={onOpenSettingsSheet}
      {onOpenWalletSheet}
      {onRefresh}
      {onToast}
    />
  </section>
{:else}
  {#if lens === 'memories'}
    {#if developerMode}
      <AgentStatusStrip
        clients={dockedApps}
        latestEvent={s.xray?.[0] ?? null}
        {onOpenAppsSheet}
        onOpenPlaygroundDocks={() => {
          onPlaygroundTabChange?.('docks')
          onSelectLens('playground')
        }}
        onOpenLiveWire={() => {
          onPlaygroundTabChange?.('wire')
          onSelectLens('playground')
        }}
        {onRefreshDock}
        {onToast}
      />
    {/if}
    {#if showQuickstart}
      <QuickstartStoryCard
        agentDone={qsAgentDone}
        memoryDone={qsMemoryDone}
        proofDone={qsProofDone}
        liveAgentCount={qsLiveAgents}
        dockedCount={qsDockedCount}
        provingBusy={qsProving}
        onConnectAgent={onOpenAppsSheet}
        onTrySampleMemory={prefillQuickstartMemory}
        onProveDemo={() => void runQuickstartProof()}
        onDismiss={dismissQuickstart}
      />
    {/if}
  {/if}
  <div class="split">
    <section class="list-col" aria-label="Notes list">
      {#if lens === 'memories'}
        <p class="lens-sub mut sm">Write rules your AI must follow — locked so nothing can be silently edited.</p>

        <!-- Calm Capture Bar -->
        <form class="omnibar" onsubmit={saveFact}>
          {#if newNotebookMode}
            <input
              type="text"
              class="nb-new-in mono"
              bind:value={newNotebookName}
              placeholder="new-notebook"
              aria-label="New notebook name"
              data-testid="capture-new-notebook-input"
              disabled={rememberBusy}
            />
            <button
              type="button"
              class="omni-ico nb-cancel"
              title="Use existing notebook"
              aria-label="Cancel new notebook"
              onclick={() => {
                newNotebookMode = false
                newNotebookName = ''
              }}
            >
              ×
            </button>
          {:else}
            <select
              class="nb-target-sel mono"
              value={rememberShard}
              aria-label="Target notebook"
              data-testid="capture-notebook-select"
              disabled={rememberBusy}
              onchange={(e) => {
                const v = e.currentTarget.value
                if (v === '__new__') {
                  newNotebookMode = true
                  newNotebookName = ''
                } else {
                  rememberShard = v
                }
              }}
            >
              {#if !notebooks.some((n) => n.id === 'default')}
                <option value="default">in default</option>
              {/if}
              {#each notebooks as nb (nb.id)}
                <option value={nb.id}>in {nb.name}</option>
              {/each}
              <option value="__new__">+ New notebook…</option>
            </select>
          {/if}
          <label class="sr-only" for="remember-input">Write a note or rule</label>
          <input
            id="remember-input"
            bind:this={rememberInputEl}
            type="text"
            class="omni-in"
            bind:value={rememberText}
            placeholder={(!newNotebookMode && rememberShard === 'output-rules') || (newNotebookMode && sanitizeNotebookSlug(newNotebookName) === 'output-rules')
              ? 'Example: Use bullets and never use JSON  (or: format: table)'
              : 'Write a note or rule for your AI…'}
            disabled={rememberBusy}
          />
          {#if rememberText.trim()}
            <button type="submit" class="omni-go" disabled={rememberBusy}>{rememberBusy ? 'Saving…' : 'Save'}</button>
          {/if}
        </form>

        <div class="cap-util-row">
          <div class="cap-util-left">
            <button
              type="button"
              class="cap-opt-link xs"
              class:on={rememberOptsOpen || rememberModality !== 'fact' || rememberLevel !== 25 || Boolean(rememberSourceCoord)}
              onclick={() => (rememberOptsOpen = !rememberOptsOpen)}
              aria-expanded={rememberOptsOpen}
              data-testid="remember-options-toggle"
            >
              {rememberOptsOpen ? 'Hide options ▴' : 'More options ▾'}
              {#if rememberLevel !== 25}
                <span class="amber">· {clearanceTierForLevel(rememberLevel).label}</span>
              {/if}
              {#if rememberSourceCoord}
                <span class="ok">· Linked</span>
              {/if}
            </button>
            {#if rememberText.trim().length > 0 && !rememberOptsOpen}
              <span class="xs mut2" title={clearanceTierForLevel(rememberLevel).description}>
                Access: {clearanceTierForLevel(rememberLevel).label}
              </span>
            {/if}
          </div>
          <div class="cap-util-right">
            <button
              type="button"
              class="cap-opt-link xs"
              class:on={shareOpen || activeSubscribers.length > 0 || activeFollowedPeers.length > 0}
              aria-expanded={shareOpen}
              onclick={() => (shareOpen = !shareOpen)}
              data-testid="memories-share-toggle"
            >
              {shareOpen ? 'Close sharing ▴' : 'Share / Subscriptions'}
              {#if activeSubscribers.length > 0 || activeFollowedPeers.length > 0}
                <span class="ok">· {activeSubscribers.length + activeFollowedPeers.length}</span>
              {/if}
            </button>
            <button
              type="button"
              class="cap-opt-link xs"
              class:on={importOpen}
              aria-expanded={importOpen}
              onclick={() => (importOpen = !importOpen)}
              data-testid="memories-import-toggle"
            >
              {importOpen ? 'Close import ▴' : '+ Import'}
            </button>
          </div>
        </div>

        {#if rememberOptsOpen}
          <div class="sub-bar cap-opts" data-testid="remember-options-drawer">
            <label class="cap-lbl xs mut">
              <span>Note type</span>
              <select
                id="remember-modality"
                class="omni-lvl"
                bind:value={rememberModality}
                disabled={rememberBusy}
                data-testid="remember-modality-select"
              >
                <option value="fact">Fact</option>
                <option value="hypothesis">Draft / Idea</option>
                <option value="obligation">Rule / Must-do</option>
              </select>
            </label>
            <label class="cap-lbl xs mut">
              <span>Who can read this</span>
              <select
                id="remember-clearance"
                class="omni-lvl"
                bind:value={rememberLevel}
                disabled={rememberBusy}
                title={clearanceTierForLevel(rememberLevel).description}
                data-testid="remember-clearance-select"
              >
                {#each CLEARANCE_TIERS as tier (tier.id)}
                  <option value={tier.level}>{tier.label}</option>
                {/each}
              </select>
            </label>
            <label class="cap-lbl xs mut">
              <span>Builds on note</span>
              <select
                id="remember-source-note"
                class="omni-lvl"
                bind:value={rememberSourceCoord}
                disabled={rememberBusy}
                data-testid="remember-source-select"
              >
                <option value="">Auto-detect / None</option>
                {#each (s.feed ?? []).filter((x) => !isInternalToolRecord(x)).slice(0, 24) as srcOpt (`${srcOpt.shard}#${srcOpt.seq}`)}
                  <option value={`${srcOpt.shard}#${srcOpt.seq}`}>
                    {prettyMemoryName(srcOpt.shard)}: {firstLine(srcOpt.text, 44)}
                  </option>
                {/each}
              </select>
            </label>
            {#if rememberModality === 'obligation'}
              <input
                id="remember-sla"
                type="text"
                class="sub-in mono"
                bind:value={rememberSla}
                placeholder="Optional deadline (e.g. before deploy)…"
                aria-label="Rule deadline"
                disabled={rememberBusy}
              />
            {/if}
          </div>
        {/if}

        {#if shareOpen}
          <div class="sub-bar share-drawer" data-testid="memories-share-drawer">
            <div class="share-head xs">
              <span class="ink2">
                <strong>{prettyMemoryName(activeShareMemory)}</strong> · shares <span class="amber">Shareable</span> notes only (<em>My AI Apps</em> &amp; <em>Only Me</em> stay on your devices)
              </span>
              <div class="share-head-right">
                {#if activeHeadCommit}
                  <span class="mono mut2" title={`Current Git HEAD commit: ${activeHeadCommit}`}>
                    HEAD {activeHeadCommit.slice(0, 10)}
                  </span>
                {/if}
                <button type="button" class="sub-btn" disabled={syncBusy} onclick={() => void syncSubscriptionsNow()}>
                  {syncBusy ? 'Syncing…' : 'Sync now'}
                </button>
              </div>
            </div>

            <div class="share-row">
              <input
                type="text"
                class="sub-in mono"
                bind:value={sharePeerInput}
                placeholder="Share 1-way stream with peer pubkey or handle@nektar.run…"
                aria-label="Peer pubkey or handle"
                disabled={syncBusy}
              />
              <label class="xs mut share-chk" title="Also send a 1-way request asking this peer to share their stream back">
                <input type="checkbox" bind:checked={shareMutual} disabled={syncBusy} />
                <span>Ask peer to share back</span>
              </label>
              <button
                type="button"
                class="sub-btn"
                disabled={syncBusy || !sharePeerInput.trim()}
                onclick={() => void shareActiveMemory()}
              >
                Share
              </button>
            </div>

            {#if shareInviteOut}
              <div class="share-row xs">
                <input type="text" class="sub-in mono" readonly value={shareInviteOut} aria-label="Generated invite token" />
                <button
                  type="button"
                  class="sub-btn"
                  onclick={() => {
                    void navigator.clipboard?.writeText(shareInviteOut)
                    onToast('Copied encrypted 1-way invite token')
                  }}
                >
                  Copy invite
                </button>
              </div>
            {/if}

            <div class="share-row">
              <input
                type="text"
                class="sub-in mono"
                bind:value={followInviteInput}
                placeholder="Follow a peer’s 1-way invite token into this Memory…"
                aria-label="Follow invite token"
                disabled={syncBusy}
              />
              <button
                type="button"
                class="sub-btn"
                disabled={syncBusy || !followInviteInput.trim()}
                onclick={() => void followInviteStream()}
              >
                Follow
              </button>
            </div>

            {#if activeSubscribers.length > 0 || activeFollowedPeers.length > 0}
              <div class="share-lists xs">
                {#each activeSubscribers as sub (sub.subId)}
                  <div class="share-pill">
                    <span class="mut">Subscriber</span>
                    <span class="mono">{(sub.buyerPub ?? '').slice(0, 14)}…</span>
                    <button
                      type="button"
                      class="pc-link bad"
                      disabled={syncBusy}
                      onclick={() => void revokeSubscriber(sub.buyerPub ?? '')}
                    >
                      Revoke
                    </button>
                  </div>
                {/each}
                {#each activeFollowedPeers as fsub (fsub.subId)}
                  <div class="share-pill">
                    <span class="ok">Following</span>
                    <span class="mono">{(fsub.sellerPub ?? '').slice(0, 14)}…</span>
                    {#if fsub.lastBlogsSeq}
                      <span class="mut2 mono">seq #{fsub.lastBlogsSeq}</span>
                    {/if}
                  </div>
                {/each}
              </div>
            {/if}
          </div>
        {/if}

        {#if importOpen}
          <div class="sub-bar">
            <input
              type="text"
              class="sub-in"
              bind:value={importSource}
              placeholder="Paste URL or folder path…"
              aria-label="Import source URL or path"
              onkeydown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault()
                  void importSourcePath()
                }
              }}
            />
            <button type="button" class="sub-btn" disabled={importBusy || !importSource.trim()} onclick={() => void importSourcePath()}>
              Import
            </button>
            <button type="button" class="sub-btn" disabled={importBusy} onclick={() => fileInputEl?.click()}>
              Choose files
            </button>
          </div>
        {/if}

        {#if !preCommitCheck.consistent && preCommitCheck.reason}
          <div class="precommit-warn" role="alert" data-testid="precommit-conflict-warn">
            <strong class="amber xs">Conflicts with an earlier note</strong>
            <div class="pc-row xs">
              <span class="ink2">{preCommitCheck.reason}</span>
              {#if preCommitCheck.conflictingShard && preCommitCheck.conflictingSeq}
                <button
                  type="button"
                  class="pc-link mono"
                  onclick={() =>
                    selectNode({
                      kind: 'fact',
                      shard: preCommitCheck.conflictingShard!,
                      seq: preCommitCheck.conflictingSeq!
                    })
                  }
                >
                  Open {prettyMemoryName(preCommitCheck.conflictingShard!)} →
                </button>
              {/if}
            </div>
          </div>
        {/if}

        <!-- Calm Draft Status Banner (only visible when drafts exist) -->
        {#if queuedCount > 0 || developerMode}
          <div class="seal-bar" role="region" aria-label="Draft locking status">
            <div class="sb-left">
              {#if queuedCount > 0}
                <svg viewBox="0 0 16 16" width="16" height="16" class="cadence-ring" aria-hidden="true">
                  <circle cx="8" cy="8" r="6" class="cr-bg" />
                  {#if anchorMode === 'auto'}
                    <circle cx="8" cy="8" r="6" class="cr-fg" stroke-dasharray={ringCirc} stroke-dashoffset={ringOffset} />
                  {/if}
                </svg>
                <span class="sb-status">
                  <strong class="amber num">{queuedCount} {queuedCount === 1 ? 'draft' : 'drafts'}</strong>
                  <span class="mut">
                    {#if anchorMode === 'auto' && brc100Gate.allowed}
                      · locking automatically in <span class="mono">{countdownSec}s</span>
                    {:else}
                      · saved locally · waiting to lock
                    {/if}
                  </span>
                </span>
              {:else}
                <span class="sealed-dot" aria-hidden="true"></span>
                <span class="sb-status mut">All notes locked</span>
              {/if}
            </div>

            <div class="sb-right">
              {#if developerMode}
                <div class="seg" role="group" aria-label="Locking schedule">
                  <button
                    type="button"
                    class:on={anchorMode === 'auto'}
                    aria-pressed={anchorMode === 'auto'}
                    disabled={policyBusy}
                    onclick={() => void setAnchorMode('auto')}
                  >
                    Auto {cadenceSec}s
                  </button>
                  <button
                    type="button"
                    class:on={anchorMode === 'manual'}
                    aria-pressed={anchorMode === 'manual'}
                    disabled={policyBusy}
                    onclick={() => void setAnchorMode('manual')}
                  >
                    Manual
                  </button>
                </div>
              {/if}
              {#if queuedCount > 0}
                <button type="button" class="seal-now" disabled={anchoring} onclick={() => void anchorShard()}>
                  {anchoring ? 'Locking…' : 'Lock now'}
                </button>
              {/if}
            </div>
          </div>
        {/if}

        {#if brc100Prompt && !brc100Gate.allowed}
          <div class="brc-gate-bar" role="status" aria-live="polite">
            <span class="bg-dot" aria-hidden="true"></span>
            <span class="bg-txt sm">{brc100Prompt}</span>
            <div class="bg-acts">
              <button type="button" class="seal-now" onclick={onOpenWalletSheet}>Connect wallet</button>
              <button type="button" class="bg-dismiss" onclick={() => (brc100Prompt = null)} aria-label="Dismiss wallet prompt">×</button>
            </div>
          </div>
        {/if}

        <!-- Search + Filters Row -->
        <div class="list-toolbar">
          <input type="search" class="sub-in" bind:value={searchQuery} placeholder="Search notes…" aria-label="Search notes" />
          <button
            type="button"
            class="sub-btn"
            class:on={memFiltersOpen || clearanceFilter !== 'all' || asOfBlock !== null}
            aria-expanded={memFiltersOpen}
            data-testid="memories-filters-toggle"
            onclick={() => (memFiltersOpen = !memFiltersOpen)}
          >
            Filters{#if clearanceFilter !== 'all' || asOfBlock !== null} · active{/if} {memFiltersOpen ? '▴' : '▾'}
          </button>
        </div>

        {#if memFiltersOpen}
          <div class="sub-bar filters-drawer" data-testid="memories-filters-drawer">
            <label class="cap-lbl xs mut">
              <span>Who can read this</span>
              <select
                id="clearance-filter"
                class="ob-sel"
                bind:value={clearanceFilter}
                data-testid="clearance-filter-select"
              >
                <option value="all">All</option>
                {#each CLEARANCE_TIERS as tier (tier.id)}
                  <option value={tier.id}>{tier.label}</option>
                {/each}
              </select>
            </label>

            {#if historicalBlocks.length > 0 && (developerMode || asOfBlock !== null)}
              <label class="cap-lbl xs mut">
                <span>View at checkpoint</span>
                <select
                  id="time-travel-select"
                  class="ob-sel mono"
                  value={asOfBlock === null ? 'latest' : String(asOfBlock)}
                  onchange={(e) => {
                    const v = e.currentTarget.value
                    asOfBlock = v === 'latest' ? null : Number(v)
                  }}
                  data-testid="time-travel-select"
                  title="Inspect your notes as they existed at an earlier checkpoint"
                >
                  <option value="latest">Latest</option>
                  {#each historicalBlocks as bh (bh)}
                    <option value={String(bh)}>Block #{bh.toLocaleString()}</option>
                  {/each}
                </select>
              </label>
            {/if}
          </div>
        {/if}

        <!-- Notebook Filter Pills -->
        {#if notebooks.length > 1}
          <div class="nb-bar" role="group" aria-label="Filter by notebook" data-testid="notebook-pill-bar">
            <button
              type="button"
              class="nb-pill"
              class:on={!notebookFilter}
              aria-pressed={!notebookFilter}
              onclick={() => onNotebookFilterChange('')}
            >
              All <span class="mono num">{searchQuery.trim() ? originCounts.all : totalNotebookNotes}</span>
            </button>
            {#each notebooks.slice(0, 10) as nb (nb.id)}
              <button
                type="button"
                class="nb-pill"
                class:on={notebookFilter === nb.id}
                aria-pressed={notebookFilter === nb.id}
                onclick={() => onNotebookFilterChange(notebookFilter === nb.id ? '' : nb.id)}
              >
                {nb.name} <span class="mono num">{nb.count}</span>
              </button>
            {/each}
          </div>
        {/if}

        <!-- Ownership / Count Row -->
        {#if originCounts.bought > 0 || notebooks.length <= 1}
          <div class="origin-bar" role="group" aria-label="Filter by ownership">
            {#if originCounts.bought > 0}
              <button
                type="button"
                class="ob-btn"
                class:on={originFilter === 'mine'}
                aria-pressed={originFilter === 'mine'}
                onclick={() => (originFilter = originFilter === 'mine' ? 'all' : 'mine')}
              >
                Mine <span class="mono num">{originCounts.mine}</span>
              </button>
              <button
                type="button"
                class="ob-btn has-bought"
                class:on={originFilter === 'bought'}
                aria-pressed={originFilter === 'bought'}
                onclick={() => (originFilter = originFilter === 'bought' ? 'all' : 'bought')}
              >
                Bought <span class="mono num">{originCounts.bought}</span>
              </button>
            {:else}
              <span class="xs mut">
                {visibleFacts.length} {visibleFacts.length === 1 ? 'note' : 'notes'}{#if notebookFilter} in <strong class="ink2">{prettyMemoryName(notebookFilter)}</strong>{/if}
              </span>
            {/if}
          </div>
        {/if}

        {#if asOfBlock !== null}
          <div class="tt-banner" role="status" data-testid="time-travel-banner">
            <span class="amber xs mono">Historical snapshot · Block #{asOfBlock.toLocaleString()}</span>
            <button type="button" class="pc-link xs" onclick={() => (asOfBlock = null)}>Return to Latest →</button>
          </div>
        {/if}

        <!-- Clean, Unboxed Note Rows -->
        <div class="rows" role="listbox" aria-label="Saved notes">
          {#each visibleFacts as grp (`${grp.fact.shard}#${grp.fact.seq}`)}
            {@const f = grp.fact}
            {@const info = describeFact(f)}
            {@const listed = listedByShard.get(f.shard)}
            {@const cascadeHit = cascadeByCoord.get(`${f.shard}#${f.seq}`)}
            {@const active = isSelected({ kind: 'fact', shard: f.shard, seq: f.seq })}
            <button
              type="button"
              role="option"
              aria-selected={active}
              class="mem-row"
              class:active
              onclick={() => selectNode({ kind: 'fact', shard: f.shard, seq: f.seq })}
            >
              <span class="mem-glyph" class:sealed={info.sealed} class:draft={!info.sealed} aria-hidden="true"></span>
              <div class="mr-main">
                <span class="mr-txt" class:dim={info.locked}>{info.title}</span>
                <span class="mr-sub">
                  <span>{prettyMemoryName(f.shard)}</span>
                  {#if !qsUserSaved && SAMPLE_SHARDS.has(f.shard)}
                    <span class="mut">· Sample</span>
                  {/if}
                  {#if cascadeHit}
                    {#if cascadeHit.status === 'updated'}
                      <span class="ok" data-testid="note-cascade-badge">
                        · Auto-updated{#if cascadeHit.oldEntity && cascadeHit.newEntity} ({cascadeHit.oldEntity} → {cascadeHit.newEntity}){/if}
                      </span>
                    {:else}
                      <span class="amber" data-testid="note-cascade-badge">· Source changed · review</span>
                    {/if}
                  {:else if f.aorgKind === 'derived'}
                    <span class="ok">· Linked</span>
                  {/if}
                  {#if f.retracted}
                    <span class="bad">· Outdated</span>
                  {:else if !info.sealed}
                    <span class="amber">· Draft</span>
                  {:else if f.origin === 'bought'}
                    <span class="ok">· Bought</span>
                  {:else if listed?.active}
                    <span class="ok">· Listed in Store</span>
                  {/if}
                  {#if f.createdAt}<span>· {agoUnix(f.createdAt)}</span>{/if}
                </span>
              </div>
            </button>
          {:else}
            <div class="empty">
              {originFilter === 'bought'
                ? 'No bought packs yet. Unlock a knowledge pack in Store and it appears here.'
                : 'Type above to save your first note or rule.'}
            </div>
          {/each}
        </div>
      {/if}
    </section>

    <ThreadPanel
      {s}
      {seals}
      node={selected}
      {hydratedFact}
      deepLink={activeDeepLink}
      canBack={history.length > 0}
      {marketEnabled}
      {developerMode}
      {externalVerify}
      {proving}
      {anchoring}
      onBack={goBack}
      onNavigate={(next) => selectNode(next, true)}
      onOpenShelf={openShelfForShard}
      onOpenMemory={(sh, seq, opts) => void openMemoryInWorkspace(sh, seq, opts)}
      onInspectReceipt={inspectReceiptInVerify}
      onTestInPlayground={testMemoryInPlayground}
      onDismissDeepLink={() => {
        activeDeepLink = null
        onClearMemoryDeepLink?.()
        if (selected?.kind === 'fact') {
          onNavigateUrl?.(buildMemoryHref({ shard: selected.shard, seq: selected.seq }), true)
        }
      }}
      onProveFact={proveFact}
      onAnchorShard={(sh) => anchorShard(sh)}
      {onForgetFact}
      {onRefresh}
      {onToast}
    />
  </div>
{/if}

<style>
  .omni-lvl {
    background: transparent;
    border: 0;
    border-left: 1px solid var(--line);
    padding: 0 0.45rem;
    height: 24px;
    color: var(--ink2);
    font-size: 12px;
    font-weight: 500;
    cursor: pointer;
    outline: none;
  }
  .omni-lvl:hover,
  .omni-lvl:focus-visible {
    color: var(--ink);
  }
  .omni-lvl option {
    background: var(--surf);
    color: var(--ink);
  }
  .ob-sel {
    margin-left: auto;
    background: transparent;
    border: 1px solid var(--line);
    border-radius: 6px;
    padding: 0.18rem 0.45rem;
    color: var(--ink2);
    font-size: 12px;
    cursor: pointer;
    outline: none;
  }
  .ob-sel:hover,
  .ob-sel:focus-visible {
    border-color: var(--line2);
    color: var(--ink);
  }
  .ob-sel option {
    background: var(--surf);
    color: var(--ink);
  }
  .precommit-warn {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    padding: 0.5rem 0.7rem;
    background: var(--amber-soft);
    border: 1px solid var(--amber-line);
    border-radius: 8px;
  }
  .pc-row {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.5rem;
    flex-wrap: wrap;
  }
  .pc-link {
    background: none;
    border: 0;
    padding: 0;
    color: var(--amber);
    cursor: pointer;
    font-size: 12px;
  }
  .pc-link:hover {
    text-decoration: underline;
  }
  .tt-banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    padding: 0.42rem 0.65rem;
    background: var(--amber-soft);
    border: 1px solid var(--amber-line);
    border-radius: 7px;
  }
  .bad {
    color: var(--bad);
  }
  .hidden {
    display: none;
  }
  .sr-only {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip: rect(0 0 0 0);
    white-space: nowrap;
  }

  /* Verify Solo Portal */
  .verify-solo {
    max-width: 720px;
    margin: 0 auto;
    padding: 2rem 1.4rem 3.2rem;
    display: flex;
    flex-direction: column;
    gap: 1.15rem;
  }
  .drop-area {
    padding: 3.1rem 1.5rem;
    border: 1.5px dashed var(--line2);
    border-radius: var(--radius-lg);
    background: var(--surf);
    color: var(--ink);
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 0.55rem;
    cursor: pointer;
    transition: border-color 140ms var(--ease);
  }
  .drop-area:hover {
    border-color: var(--amber);
  }
  .drop-chain {
    color: var(--mut);
    margin-bottom: 0.2rem;
  }
  .drop-area span {
    font-size: var(--text-sm);
    color: var(--mut);
  }
  .sample-row {
    display: flex;
    align-items: center;
    justify-content: flex-start;
    gap: 0.5rem;
    flex-wrap: wrap;
    padding: 0 0.2rem;
  }
  .sample-btn {
    background: none;
    border: 0;
    padding: 0;
    color: var(--amber);
    font-size: var(--text-sm);
    font-weight: 500;
    cursor: pointer;
  }
  .sample-btn:hover,
  .sample-btn.active {
    text-decoration: underline;
    color: var(--ink);
  }
  .sample-btn.bad-sample {
    color: var(--bad);
  }
  .sample-btn.bad-sample:hover {
    color: #fecaca;
  }
  .brc-gate-bar {
    display: flex;
    align-items: center;
    gap: 0.6rem;
    flex-wrap: wrap;
    padding: 0.55rem 0.75rem;
    background: var(--amber-soft);
    border: 1px solid var(--amber-line);
    border-radius: 9px;
  }
  .bg-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--amber);
    flex-shrink: 0;
  }
  .bg-txt {
    flex: 1;
    min-width: 180px;
    color: var(--ink2);
  }
  .bg-acts {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    margin-left: auto;
  }
  .bg-dismiss {
    background: none;
    border: 0;
    color: var(--mut);
    font-size: 16px;
    line-height: 1;
    cursor: pointer;
    padding: 0.1rem 0.25rem;
  }
  .bg-dismiss:hover {
    color: var(--ink);
  }

  /* Market Full-Width Terminal */
  .market-solo {
    max-width: 1320px;
    margin: 0 auto;
    padding: 1.15rem 1.4rem 3rem;
  }

  /* Split Workspace */
  .split {
    max-width: 1180px;
    margin: 0 auto;
    padding: 1.25rem 1.4rem 3rem;
    display: grid;
    grid-template-columns: minmax(0, 1.32fr) minmax(360px, 1.08fr);
    gap: 0;
    align-items: start;
  }

  .list-col {
    min-width: 0;
    padding-right: 1.5rem;
    border-right: 1px solid var(--line);
    min-height: calc(100vh - 96px);
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
  }

  .omnibar {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    padding: 0.25rem 0.35rem 0.25rem 0.85rem;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 10px;
  }
  .omnibar:focus-within {
    border-color: var(--line2);
  }
  .omni-in {
    flex: 1;
    min-width: 0;
    background: transparent;
    border: 0;
    color: var(--ink);
    font-size: var(--text-body);
    padding: 0.45rem 0;
    outline: none;
  }
  .omni-in::placeholder {
    color: var(--mut2);
  }
  .omni-ico {
    width: 30px;
    height: 30px;
    display: grid;
    place-items: center;
    background: transparent;
    border: 0;
    border-radius: 7px;
    color: var(--mut);
    cursor: pointer;
    flex-shrink: 0;
  }
  .omni-ico:hover {
    background: var(--surf2);
    color: var(--ink);
  }
  .omni-go {
    background: var(--amber);
    color: var(--on-amber);
    border: 0;
    border-radius: 7px;
    padding: 0.36rem 0.78rem;
    font-size: var(--text-sm);
    font-weight: 600;
    cursor: pointer;
    white-space: nowrap;
  }
  .omni-go:disabled {
    opacity: 0.45;
  }

  /* Seal Heartbeat & Cadence Bar */
  .seal-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.65rem;
    flex-wrap: wrap;
    padding: 0.45rem 0.2rem;
    border-bottom: 1px solid var(--line);
  }
  .sb-left {
    display: flex;
    align-items: center;
    gap: 0.48rem;
    min-width: 0;
  }
  .sb-status {
    font-size: var(--text-sm);
  }
  .cadence-ring {
    transform: rotate(-90deg);
    flex-shrink: 0;
  }
  .cr-bg {
    fill: none;
    stroke: var(--line2);
    stroke-width: 1.7;
  }
  .cr-fg {
    fill: none;
    stroke: var(--amber);
    stroke-width: 1.9;
    stroke-linecap: round;
    transition: stroke-dashoffset 450ms linear;
  }
  .sealed-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--ok);
    flex-shrink: 0;
  }
  .sb-right {
    display: flex;
    align-items: center;
    gap: 0.5rem;
  }

  /* Segmented Controls */
  .seg {
    display: inline-flex;
    align-items: center;
    padding: 2px;
    border-radius: 8px;
    background: var(--bg-deep);
    border: 1px solid var(--line);
  }
  .seg button {
    border: 0;
    background: transparent;
    color: var(--mut);
    font-size: 12px;
    font-weight: 500;
    padding: 0.24rem 0.55rem;
    border-radius: 6px;
    cursor: pointer;
    white-space: nowrap;
    transition: background-color 140ms var(--ease), color 140ms var(--ease);
  }
  .seg button.on {
    background: var(--surf2);
    color: var(--ink);
    font-weight: 600;
  }

  .seal-now {
    background: var(--amber);
    color: var(--on-amber);
    border: 0;
    border-radius: 6px;
    padding: 0.28rem 0.65rem;
    font-size: 12px;
    font-weight: 600;
    cursor: pointer;
    white-space: nowrap;
  }
  .seal-now:disabled {
    opacity: 0.45;
  }

  .sub-bar {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    flex-wrap: wrap;
  }
  .sub-in {
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 8px;
    color: var(--ink);
    padding: 0.4rem 0.68rem;
    font-size: var(--text-sm);
    flex: 1;
    min-width: 160px;
  }
  .sub-btn {
    background: transparent;
    border: 1px solid var(--line2);
    border-radius: 7px;
    color: var(--ink2);
    padding: 0.36rem 0.72rem;
    font-size: var(--text-sm);
    cursor: pointer;
    white-space: nowrap;
  }
  .sub-btn:hover {
    border-color: var(--amber);
    color: var(--ink);
  }

  /* Origin Filter Bar (All | Mine | Bought) */
  .origin-bar {
    display: flex;
    align-items: center;
    gap: 0.3rem;
    padding: 0.1rem 0.1rem 0.2rem;
  }
  .ob-btn {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    background: transparent;
    border: 1px solid transparent;
    border-radius: 7px;
    padding: 0.25rem 0.58rem;
    color: var(--mut);
    font-size: 12.5px;
    font-weight: 500;
    cursor: pointer;
    transition: background-color 130ms var(--ease), color 130ms var(--ease), border-color 130ms var(--ease);
  }
  .ob-btn:hover {
    color: var(--ink2);
    background: var(--surf);
  }
  .ob-btn.on {
    background: var(--surf);
    border-color: var(--line2);
    color: var(--ink);
    font-weight: 600;
  }
  .ob-btn.has-bought {
    color: var(--ok);
  }
  .ob-btn span {
    font-size: 11.5px;
    opacity: 0.78;
  }

  /* Clean Unboxed List Rows (Zero left accent bars, zero tag soup) */
  .rows {
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .mem-row {
    width: 100%;
    display: grid;
    grid-template-columns: 14px minmax(0, 1fr);
    gap: 0.65rem;
    align-items: start;
    padding: 0.78rem 0.85rem;
    border: 1px solid transparent;
    border-radius: 9px;
    background: transparent;
    color: var(--ink);
    text-align: left;
    cursor: pointer;
    transition: background-color 120ms var(--ease), border-color 120ms var(--ease);
  }
  .mem-row:hover {
    background: var(--row-hover);
  }
  .mem-row.active {
    background: var(--surf);
    border-color: var(--line2);
  }

  .mem-glyph {
    width: 8px;
    height: 8px;
    margin-top: 6px;
    border-radius: 50%;
    justify-self: center;
  }
  .mem-glyph.sealed {
    background: var(--ok);
  }
  .mem-glyph.draft {
    border: 1.8px solid var(--amber);
    background: transparent;
  }

  .mr-main {
    display: flex;
    flex-direction: column;
    gap: 0.24rem;
    min-width: 0;
  }
  .mr-txt {
    font-size: var(--text-body);
    line-height: 1.48;
    color: var(--ink);
    display: -webkit-box;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }
  .mr-txt.dim {
    color: var(--ink2);
  }
  .mr-sub {
    display: flex;
    align-items: center;
    gap: 0.38rem;
    font-size: 12.5px;
    color: var(--mut);
    flex-wrap: wrap;
  }

  .empty {
    padding: 2.2rem 0.5rem;
    color: var(--mut);
    font-size: var(--text-sm);
  }

  .cap-opts,
  .filters-drawer {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 0.65rem 1rem;
  }
  .cap-lbl {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
  }
  .nb-target-sel {
    max-width: 132px;
    background: var(--surf2);
    border: 1px solid var(--line);
    border-radius: 7px;
    color: var(--ink2);
    font-size: 12px;
    padding: 0.28rem 0.45rem;
    cursor: pointer;
    flex-shrink: 0;
  }
  .nb-new-in {
    width: 118px;
    background: var(--bg-deep);
    border: 1px solid var(--amber);
    border-radius: 7px;
    color: var(--ink);
    font-size: 12px;
    padding: 0.28rem 0.48rem;
    outline: none;
    flex-shrink: 0;
  }
  .nb-cancel {
    width: 24px;
    height: 24px;
    font-size: 14px;
  }
  .nb-bar {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    flex-wrap: wrap;
  }
  .nb-pill {
    display: inline-flex;
    align-items: center;
    gap: 0.32rem;
    padding: 0.22rem 0.56rem;
    border-radius: 7px;
    border: 1px solid var(--line);
    background: var(--surf);
    color: var(--mut);
    font-size: 12px;
    cursor: pointer;
    transition: border-color 140ms var(--ease), color 140ms var(--ease), background-color 140ms var(--ease);
  }
  .nb-pill:hover {
    border-color: var(--line2);
    color: var(--ink);
  }
  .nb-pill.on {
    border-color: var(--amber-line);
    background: var(--amber-soft);
    color: var(--ink);
    font-weight: 600;
  }
  .tamper-banner {
    display: flex;
    flex-direction: column;
    gap: 0.4rem;
    padding: 0.72rem 0.9rem;
    border-radius: var(--radius);
    border: 1px solid var(--bad-line);
    background: var(--bad-soft);
    color: var(--bad-ink);
    font-size: var(--text-sm);
  }
  .tb-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.6rem;
    flex-wrap: wrap;
  }
  .tb-diff {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    padding: 0.48rem 0.62rem;
    border-radius: 7px;
    background: var(--bg-deep);
    border: 1px solid var(--line);
  }
  .lens-sub {
    margin: 0;
    line-height: 1.42;
  }
  .cap-util-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    padding: 0 0.15rem;
  }
  .cap-util-left,
  .cap-util-right {
    display: flex;
    align-items: center;
    gap: 0.75rem;
    min-width: 0;
  }
  .share-drawer {
    flex-direction: column;
    align-items: stretch;
    gap: 0.5rem;
  }
  .share-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    flex-wrap: wrap;
  }
  .share-head-right {
    display: flex;
    align-items: center;
    gap: 0.5rem;
  }
  .share-row {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    flex-wrap: wrap;
  }
  .share-chk {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    white-space: nowrap;
  }
  .share-lists {
    display: flex;
    flex-wrap: wrap;
    gap: 0.4rem;
  }
  .share-pill {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    padding: 0.2rem 0.5rem;
    border-radius: 6px;
    border: 1px solid var(--line);
    background: var(--bg);
  }
  .cap-opt-link {
    background: none;
    border: 0;
    padding: 0;
    color: var(--mut);
    cursor: pointer;
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
  }
  .cap-opt-link:hover,
  .cap-opt-link.on {
    color: var(--ink);
  }
  .list-toolbar {
    display: flex;
    align-items: center;
    gap: 0.45rem;
  }
  .sub-btn.on {
    border-color: var(--amber);
    color: var(--amber);
  }
  .drop-card {
    display: flex;
    flex-direction: column;
    gap: 0.85rem;
  }
  .drop-paste {
    padding: 0.25rem 0.35rem 0.25rem 0.85rem;
  }
  .drop-samples {
    display: flex;
    justify-content: center;
  }
  .btn-pri {
    background: var(--amber);
    color: var(--on-amber);
    border: 0;
    border-radius: 8px;
    padding: 0.5rem 1rem;
    font-size: var(--text-sm);
    font-weight: 600;
    cursor: pointer;
  }
  .btn-pri:disabled {
    opacity: 0.5;
    cursor: default;
  }
  .ink2 {
    color: var(--ink2);
  }

  .sm {
    font-size: var(--text-sm);
  }
  .ok {
    color: var(--ok);
  }
  .amber {
    color: var(--amber);
  }
  .bad {
    color: var(--bad);
  }
  .mut {
    color: var(--mut);
  }

  @media (max-width: 900px) {
    .market-solo {
      padding: 0.9rem 0.9rem 2.5rem;
    }
    .split {
      grid-template-columns: 1fr;
      padding: 1rem 1rem 3rem;
    }
    .list-col {
      padding-right: 0;
      border-right: 0;
      min-height: 0;
    }
  }
</style>
