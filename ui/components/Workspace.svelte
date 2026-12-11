<script lang="ts">
  import { onDestroy } from 'svelte'
  import type {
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
  import {
    describeVoiceError,
    getSpeechRecognitionCtor,
    mergeVoiceTranscript,
    type SpeechRecognitionInstance
  } from '../lib/voiceInput'
  import { parseInlineNotebookTag, suggestNotebookForNote } from '../lib/friendlyUx'
  import { accordionSlide, diffTamperedTokens } from '../lib/motion'
  import { slide } from 'svelte/transition'
  import type { ToastUndoAction } from '../lib/appActions'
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
    playgroundClientId?: string
    playgroundClientSeq?: number
    playgroundInitialQuestion?: string
    focusCaptureSeq?: number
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
    isStorePinnedHome?: boolean
    onTogglePinStoreHome?: () => void
    showFiatHints?: boolean
    onTestUnlockedPack?: (shard: string) => void
    onOpenAppsSheet: () => void
    onOpenWalletSheet: () => void
    onOpenSettingsSheet: () => void
    onRefreshDock: () => Promise<void>
    onForgetFact: (shard: string, seq: number) => void
    onRefresh: () => Promise<void>
    onToast: (msg: string, isErr?: boolean, undo?: ToastUndoAction) => void
  }

  let {
    s,
    dockedApps,
    pulse,
    lens,
    playgroundTab = 'chat',
    playgroundTabSeq = 0,
    playgroundMemory = '',
    playgroundClientId = '',
    playgroundClientSeq = 0,
    playgroundInitialQuestion = '',
    focusCaptureSeq = 0,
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
    isStorePinnedHome = false,
    onTogglePinStoreHome,
    showFiatHints = true,
    onTestUnlockedPack,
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
  $effect(() => {
    void queuedCount
  })
  let recentlyLockedKeys = $state<Set<string>>(new Set())
  let sealFlashTimer: ReturnType<typeof setTimeout> | null = null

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
  let omnibarMode = $state<'write' | 'search'>('write')
  let searchInputEl = $state<HTMLInputElement | null>(null)
  let searchQuery = $state('')
  let remoteFeed = $state<FeedFragment[] | null>(null)
  let feedReqId = 0

  function enterSearchMode() {
    omnibarMode = 'search'
    rememberOptsOpen = false
    importOpen = false
    requestAnimationFrame(() => searchInputEl?.focus())
  }

  function exitSearchMode(clearQuery = false) {
    if (clearQuery) searchQuery = ''
    omnibarMode = 'write'
    memFiltersOpen = false
    requestAnimationFrame(() => rememberInputEl?.focus())
  }
  let importOpen = $state(false)
  let importSource = $state('')
  let importBusy = $state(false)
  let fileInputEl = $state<HTMLInputElement | null>(null)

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

  let notesVoiceListening = $state(false)
  let notesVoiceRec: SpeechRecognitionInstance | null = null
  let notesVoiceBaseText = ''

  function stopNotesVoice(abort = false) {
    const rec = notesVoiceRec
    notesVoiceRec = null
    notesVoiceListening = false
    if (!rec) return
    try {
      if (abort) rec.abort()
      else rec.stop()
    } catch {}
  }

  function toggleNotesVoice() {
    if (notesVoiceListening) {
      stopNotesVoice(false)
      return
    }
    const Ctor = getSpeechRecognitionCtor()
    if (!Ctor) {
      onToast(describeVoiceError('unsupported'), true)
      return
    }
    try {
      const rec = new Ctor()
      rec.continuous = false
      rec.interimResults = true
      rec.lang = typeof navigator !== 'undefined' && navigator.language ? navigator.language : 'en-US'
      notesVoiceBaseText = rememberText.trim()
      let finalized = ''

      rec.onstart = () => {
        notesVoiceListening = true
      }
      rec.onresult = (ev) => {
        let interim = ''
        let finals = finalized
        for (let i = ev.resultIndex; i < ev.results.length; i += 1) {
          const res = ev.results[i]
          const chunk = res?.[0]?.transcript ?? ''
          if (!chunk) continue
          if (res?.isFinal) finals = `${finals} ${chunk}`.trim()
          else interim = `${interim} ${chunk}`.trim()
        }
        finalized = finals
        rememberText = mergeVoiceTranscript(notesVoiceBaseText, finalized, interim)
      }
      rec.onerror = (ev) => {
        const msg = describeVoiceError(ev.error)
        notesVoiceRec = null
        notesVoiceListening = false
        if (msg) onToast(msg, true)
      }
      rec.onend = () => {
        notesVoiceRec = null
        notesVoiceListening = false
        rememberInputEl?.focus()
      }
      notesVoiceRec = rec
      rec.start()
    } catch {
      notesVoiceRec = null
      notesVoiceListening = false
      onToast(describeVoiceError('unsupported'), true)
    }
  }

  onDestroy(() => {
    stopNotesVoice(true)
    if (sealFlashTimer) clearTimeout(sealFlashTimer)
  })

  let lastAppliedFocusCaptureSeq = 0
  $effect(() => {
    if (focusCaptureSeq > 0 && focusCaptureSeq !== lastAppliedFocusCaptureSeq && lens === 'memories') {
      lastAppliedFocusCaptureSeq = focusCaptureSeq
      omnibarMode = 'write'
      requestAnimationFrame(() => rememberInputEl?.focus())
    }
  })

  let lastSyncedNotebookFilter = ''
  $effect(() => {
    if (notebookFilter !== lastSyncedNotebookFilter) {
      lastSyncedNotebookFilter = notebookFilter
      if (notebookFilter) {
        rememberShard = notebookFilter
        newNotebookMode = false
      } else if (!newNotebookMode) {
        rememberShard = 'default'
      }
    }
  })

  // Anchor timing controls & BRC-100 signing gate
  let anchoring = $state(false)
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
    const spv = list.find((r) => r.token)
    return spv?.token ? [{ id: 'spv', label: 'Latest answer proof', token: spv.token }] : []
  })

  // Market dashboard highlight state
  let marketHighlightShard = $state('')
  let marketBusy = $state(false)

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

  const smartNotebookSuggestion = $derived(
    newNotebookMode
      ? null
      : suggestNotebookForNote(
          rememberText,
          rememberShard || 'default',
          notebooks.map((n) => ({ id: n.id, name: n.name })),
          (s.feed ?? []).map((f) => ({ shard: f.shard, text: f.text }))
        )
  )

  async function saveFact(e?: Event) {
    e?.preventDefault()
    if (notesVoiceListening) stopNotesVoice(false)
    const rawText = rememberText.trim()
    if (!rawText || rememberBusy) return
    rememberBusy = true
    try {
      const parsedTag = parseInlineNotebookTag(
        rawText,
        notebooks.map((n) => ({ id: n.id, name: n.name }))
      )
      const text = parsedTag.cleanedText || rawText
      const shard = newNotebookMode
        ? sanitizeNotebookSlug(newNotebookName)
        : parsedTag.matchedShard ||
          (parsedTag.newSlug ? sanitizeNotebookSlug(parsedTag.newSlug) : null) ||
          rememberShard ||
          notebookFilter ||
          'default'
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
    omnibarMode = 'write'
    rememberText = sample
    requestAnimationFrame(() => rememberInputEl?.focus())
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
    const draftKeys = (s.feed ?? [])
      .filter((f) => !f.anchorTxid && !f.settled && (!shard || f.shard === shard))
      .map((f) => `${f.shard}#${f.seq}`)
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
      if (draftKeys.length > 0) {
        recentlyLockedKeys = new Set(draftKeys)
        if (sealFlashTimer) clearTimeout(sealFlashTimer)
        sealFlashTimer = setTimeout(() => {
          recentlyLockedKeys = new Set()
          sealFlashTimer = null
        }, 2100)
      }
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
    omnibarMode = 'write'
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
    initialClientId={playgroundClientId}
    initialClientSeq={playgroundClientSeq}
    initialQuestion={playgroundInitialQuestion}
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
    {#if !externalVerify}
      <p class="lens-sub mut sm">Check if an AI answer really came from saved notes — and was never edited.</p>
    {/if}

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
        <button
          type="button"
          class="omni-ico"
          disabled={verifyBusy}
          aria-label="Choose proof file"
          title="Choose proof file (.receipt.json)"
          onclick={() => verifyPickerEl?.click()}
        >
          <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
            <polyline points="17 8 12 3 7 8" />
            <line x1="12" y1="3" x2="12" y2="15" />
          </svg>
        </button>
        {#if verifyInput.trim()}
          <button type="submit" class="omni-go" disabled={verifyBusy}>
            <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2.3" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <polyline points="20 6 9 17 4 12" />
            </svg>
            <span>{verifyBusy ? 'Checking…' : 'Check'}</span>
          </button>
        {/if}
      </form>
    {/if}

    {#if verifyErr}
      <p class="bad sm">{verifyErr}</p>
    {/if}

    {#if externalVerify && (verifySamples.length > 0 || externalVerify.token || lastCleanToken)}
      <div class="sample-row" role="group" aria-label="Quick proof actions">
        {#if verifySamples.length > 0}
          {#each verifySamples as sample (sample.id)}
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
              <svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />
              </svg>
              <span>{sample.id === 'spv' ? 'Latest proof' : sample.label}</span>
            </button>
          {/each}
        {/if}
        {#if externalVerify.token || lastCleanToken}
          {#if tamperActive}
            <button type="button" class="sample-btn active" disabled={verifyBusy} onclick={() => void restoreCleanProof()}>
              <svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d="M3 7v6h6" />
                <path d="M21 17a9 9 0 0 0-9-9 9 9 0 0 0-6 2.3L3 13" />
              </svg>
              <span>Undo tamper</span>
            </button>
          {:else}
            <button type="button" class="sample-btn bad-sample" disabled={verifyBusy} onclick={() => void tamperCurrentProof()}>
              <svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2" />
              </svg>
              <span>Test tamper</span>
            </button>
          {/if}
        {/if}
      </div>
    {/if}

    {#if tamperActive && externalVerify}
      <div class="tamper-banner tamper-shake" role="status" data-testid="tamper-demo-banner">
        <div class="tb-top">
          <strong>✕ Rejected: Tampering detected</strong>
          <button type="button" class="sample-btn active" disabled={verifyBusy} onclick={() => void restoreCleanProof()}>
            Undo tamper
          </button>
        </div>
        {#if tamperDiff}
          {@const diffTokens = diffTamperedTokens(tamperDiff.before, tamperDiff.after)}
          <div class="tb-diff xs">
            <div><span class="mut">Before:</span> <span class="ink2">{tamperDiff.before}</span></div>
            <div>
              <span class="bad">Fake edit:</span>
              <span class="ink2">
                {#each diffTokens as tok, i (i)}
                  {#if tok.changed}
                    <mark class="tamper-word" data-testid="tamper-changed-word">{tok.text}</mark>
                  {:else}
                    {tok.text}
                  {/if}
                {/each}
              </span>
            </div>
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
        network={s.network}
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
          <button
            type="button"
            class="omni-ico"
            disabled={verifyBusy}
            aria-label="Choose proof file"
            title="Choose proof file (.receipt.json)"
            onclick={() => verifyPickerEl?.click()}
          >
            <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
              <polyline points="17 8 12 3 7 8" />
              <line x1="12" y1="3" x2="12" y2="15" />
            </svg>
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
{:else if lens === 'market'}
  <section class="market-solo" aria-label="Store dashboard">
    {#if !marketEnabled}
      <div class="strip amber" role="status" style="margin-bottom: 12px; border-radius: 10px;">
        <div class="strip-inner">
          <span>Store trading is in read-only mode. Start Nektar with <code class="mono">nektar serve --enable-market</code> (or <code class="mono">NEKTAR_ENABLE_MARKET=1</code>) to enable live Capsule buying &amp; selling.</span>
        </div>
      </div>
    {/if}
    <MarketDashboard
      {s}
      {pulse}
      {anchoring}
      {complianceMode}
      {developerMode}
      {isStorePinnedHome}
      {onTogglePinStoreHome}
      {showFiatHints}
      highlightShard={marketHighlightShard}
      onAnchorShard={(sh) => anchorShard(sh)}
      onOpenMemory={openMemoryInWorkspace}
      onTestUnlockedPack={onTestUnlockedPack}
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
        <!-- Unified Write & Search Bar -->
        {#if omnibarMode === 'search'}
          <div class="omnibar searching" role="search" aria-label="Search notes" data-testid="notes-search-bar">
            <span class="omni-lead" class:on={Boolean(searchQuery.trim())} aria-hidden="true">
              <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                <circle cx="11" cy="11" r="7" />
                <line x1="21" y1="21" x2="16.65" y2="16.65" />
              </svg>
            </span>
            <label class="sr-only" for="notes-search-input">Search notes</label>
            <input
              id="notes-search-input"
              bind:this={searchInputEl}
              type="search"
              class="omni-in"
              bind:value={searchQuery}
              placeholder="Search notes…"
              aria-label="Search notes"
              onkeydown={(e) => {
                if (e.key === 'Escape') {
                  e.preventDefault()
                  if (searchQuery) searchQuery = ''
                  else exitSearchMode(false)
                }
              }}
            />
            {#if searchQuery}
              <button
                type="button"
                class="omni-ico"
                aria-label="Clear search"
                title="Clear search"
                onclick={() => {
                  searchQuery = ''
                  searchInputEl?.focus()
                }}
              >
                ×
              </button>
            {/if}
            <button
              type="button"
              class="omni-ico"
              class:on={memFiltersOpen || clearanceFilter !== 'all' || asOfBlock !== null}
              aria-expanded={memFiltersOpen}
              aria-label={clearanceFilter !== 'all' || asOfBlock !== null ? 'Filter notes (active)' : 'Filter notes'}
              title="Filter notes by privacy or history"
              data-testid="memories-filters-toggle"
              onclick={() => (memFiltersOpen = !memFiltersOpen)}
            >
              <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <polygon points="22 3 2 3 10 12.46 10 19 14 21 14 12.46 22 3" />
              </svg>
              {#if clearanceFilter !== 'all' || asOfBlock !== null}
                <span class="ico-dot" aria-hidden="true"></span>
              {/if}
            </button>
            <button
              type="button"
              class="omni-ico"
              aria-label="Back to writing notes"
              title="Back to writing notes (Esc)"
              data-testid="omnibar-write-toggle"
              onclick={() => exitSearchMode(false)}
            >
              <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d="M12 20h9" />
                <path d="M16.5 3.5a2.12 2.12 0 1 1 3 3L7 19l-4 1 1-4Z" />
              </svg>
            </button>
          </div>
        {:else}
          <form class="omnibar" class:recording={notesVoiceListening} onsubmit={saveFact}>
            <label class="sr-only" for="remember-input">Write a note or rule</label>
            <input
              id="remember-input"
              bind:this={rememberInputEl}
              type="text"
              class="omni-in"
              bind:value={rememberText}
              placeholder={notesVoiceListening
                ? 'Listening… speak a note or rule'
                : (!newNotebookMode && rememberShard === 'output-rules') || (newNotebookMode && sanitizeNotebookSlug(newNotebookName) === 'output-rules')
                  ? 'Example: Use bullets and never use JSON  (or: format: table)'
                  : 'Write a note or rule for your AI…'}
              disabled={rememberBusy}
              onkeydown={(e) => {
                if (e.key === 'Escape' && notesVoiceListening) {
                  e.preventDefault()
                  stopNotesVoice(false)
                }
              }}
            />
            <button
              type="button"
              class="omni-ico"
              class:on={Boolean(searchQuery.trim()) || clearanceFilter !== 'all' || asOfBlock !== null}
              aria-label="Search notes"
              title={searchQuery.trim() ? `Searching "${searchQuery.trim()}" — click to edit` : 'Search & filter notes'}
              data-testid="omnibar-search-toggle"
              onclick={enterSearchMode}
            >
              <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <circle cx="11" cy="11" r="7" />
                <line x1="21" y1="21" x2="16.65" y2="16.65" />
              </svg>
              {#if searchQuery.trim() || clearanceFilter !== 'all' || asOfBlock !== null}
                <span class="ico-dot" aria-hidden="true"></span>
              {/if}
            </button>
            <button
              type="button"
              class="omni-voice"
              class:listening={notesVoiceListening}
              aria-label={notesVoiceListening ? 'Stop voice dictation' : 'Dictate note by voice'}
              aria-pressed={notesVoiceListening}
              title={notesVoiceListening ? 'Stop dictation (Esc)' : 'Voice input (speech to text)'}
              data-testid="notes-voice-btn"
              disabled={rememberBusy}
              onclick={toggleNotesVoice}
            >
              {#if notesVoiceListening}
                <span class="voice-eq" data-testid="notes-voice-eq" aria-hidden="true">
                  <span></span>
                  <span></span>
                  <span></span>
                  <span></span>
                </span>
                <span>Stop</span>
              {:else}
                <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <path d="M12 2a3 3 0 0 0-3 3v7a3 3 0 0 0 6 0V5a3 3 0 0 0-3-3Z" />
                  <path d="M19 10v2a7 7 0 0 1-14 0v-2" />
                  <line x1="12" x2="12" y1="19" y2="22" />
                </svg>
              {/if}
            </button>
            <button
              type="button"
              class="omni-ico"
              class:on={rememberOptsOpen || rememberModality !== 'fact' || rememberLevel !== 25 || Boolean(rememberSourceCoord)}
              aria-label={rememberOptsOpen ? 'Hide note options' : 'Note options (privacy, type, linked note)'}
              aria-expanded={rememberOptsOpen}
              title={rememberOptsOpen ? 'Hide note options' : 'Note options (privacy, type, linked note)'}
              data-testid="remember-options-toggle"
              onclick={() => (rememberOptsOpen = !rememberOptsOpen)}
            >
              <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" aria-hidden="true">
                <path d="M4 7h4M12 7h8M4 17h10M18 17h2" />
                <circle cx="10" cy="7" r="2" />
                <circle cx="16" cy="17" r="2" />
              </svg>
              {#if rememberModality !== 'fact' || rememberLevel !== 25 || Boolean(rememberSourceCoord)}
                <span class="ico-dot" aria-hidden="true"></span>
              {/if}
            </button>
            <button
              type="button"
              class="omni-ico"
              class:on={importOpen}
              aria-label={importOpen ? 'Close import' : 'Import files or notes'}
              aria-expanded={importOpen}
              title={importOpen ? 'Close import' : 'Import files, URLs, or .nkt pack'}
              data-testid="memories-import-toggle"
              onclick={() => (importOpen = !importOpen)}
            >
              <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d="m21.44 11.05-9.19 9.19a6 6 0 0 1-8.49-8.49l8.57-8.57A4 4 0 1 1 18 8.84l-8.59 8.57a2 2 0 0 1-2.83-2.83l8.49-8.48" />
              </svg>
            </button>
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
                class="nb-target-sel"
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
                  <option value="default">default</option>
                {/if}
                {#each notebooks as nb (nb.id)}
                  <option value={nb.id}>{nb.name}</option>
                {/each}
                <option value="__new__">+ New notebook…</option>
              </select>
            {/if}
            {#if rememberText.trim()}
              <button type="submit" class="omni-go" disabled={rememberBusy}>{rememberBusy ? 'Saving…' : 'Save'}</button>
            {/if}
          </form>
        {/if}

        {#if (omnibarMode === 'write' && (smartNotebookSuggestion || (rememberText.trim().length > 0 && !rememberOptsOpen) || rememberLevel !== 25 || rememberSourceCoord || Boolean(searchQuery.trim()) || clearanceFilter !== 'all'))}
          <div class="cap-util-row">
            <div class="cap-util-left">
              {#if smartNotebookSuggestion}
                <button
                  type="button"
                  class="smart-nb-chip xs"
                  data-testid="smart-notebook-chip"
                  title={smartNotebookSuggestion.reason}
                  onclick={() => {
                    rememberShard = smartNotebookSuggestion.shard
                  }}
                >
                  → {smartNotebookSuggestion.name}
                </button>
              {/if}
              {#if rememberLevel !== 25}
                <span class="xs amber">Access: {clearanceTierForLevel(rememberLevel).label}</span>
              {:else if rememberText.trim().length > 0 && !rememberOptsOpen}
                <span class="xs mut2" title={clearanceTierForLevel(rememberLevel).description}>
                  Access: {clearanceTierForLevel(rememberLevel).label}
                </span>
              {/if}
              {#if rememberSourceCoord}
                <span class="xs ok">· Linked note</span>
              {/if}
              {#if searchQuery.trim()}
                <button
                  type="button"
                  class="smart-nb-chip xs"
                  onclick={() => {
                    searchQuery = ''
                  }}
                >
                  Search: “{searchQuery.trim()}” ×
                </button>
              {/if}
              {#if clearanceFilter !== 'all'}
                <button
                  type="button"
                  class="smart-nb-chip xs"
                  onclick={() => {
                    clearanceFilter = 'all'
                  }}
                >
                  Access filter ×
                </button>
              {/if}
            </div>
          </div>
        {/if}

        {#if omnibarMode === 'write' && rememberOptsOpen}
          <div class="sub-bar cap-opts" transition:slide={accordionSlide(160)} data-testid="remember-options-drawer">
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

        {#if omnibarMode === 'write' && importOpen}
          <div class="sub-bar" transition:slide={accordionSlide(160)}>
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

        {#if omnibarMode === 'write' && !preCommitCheck.consistent && preCommitCheck.reason}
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

        {#if omnibarMode === 'search' && memFiltersOpen}
          <div class="sub-bar filters-drawer" transition:slide={accordionSlide(160)} data-testid="memories-filters-drawer">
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
            {@const justLocked = recentlyLockedKeys.has(`${f.shard}#${f.seq}`)}
            <button
              type="button"
              role="option"
              aria-selected={active}
              class="mem-row"
              class:active
              class:just-locked={justLocked}
              onclick={() => selectNode({ kind: 'fact', shard: f.shard, seq: f.seq })}
            >
              <span class="mem-glyph" class:sealed={info.sealed} class:draft={!info.sealed} class:just-locked={justLocked} aria-hidden="true"></span>
              <div class="mr-main">
                <span class="mr-txt" class:dim={info.locked}>{info.title}</span>
                <span class="mr-sub">
                  <span>{prettyMemoryName(f.shard)}</span>
                  {#if cascadeHit}
                    {#if cascadeHit.status === 'updated'}
                      <span class="ok" data-testid="note-cascade-badge">
                        · Updated{#if cascadeHit.oldEntity && cascadeHit.newEntity} ({cascadeHit.oldEntity} → {cascadeHit.newEntity}){/if}
                      </span>
                    {:else}
                      <span class="amber" data-testid="note-cascade-badge">· Review needed</span>
                    {/if}
                  {/if}
                  {#if f.retracted}
                    <span class="bad">· Outdated</span>
                  {:else if !info.sealed}
                    <span
                      class="unlocked-badge"
                      data-testid="note-unlocked-badge"
                      title={anchorMode === 'auto' && brc100Gate.allowed
                        ? `Not locked yet · auto-locking in ${countdownSec}s`
                        : 'Not locked yet — open note to lock'}
                    >
                      <svg viewBox="0 0 24 24" width="11" height="11" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                        <rect x="3" y="11" width="18" height="11" rx="2" ry="2" />
                        <path d="M7 11V7a5 5 0 0 1 9.9-1" />
                      </svg>
                      Not locked
                    </span>
                  {:else if f.origin === 'bought'}
                    <span class="ok">· Bought</span>
                  {:else if listed?.active}
                    <span class="ok">· Store</span>
                  {/if}
                  {#if grp.count > 1}
                    <span class="mono" title={`${grp.count} identical notes grouped`}>· ×{grp.count}</span>
                  {/if}
                  {#if f.createdAt}<span>· {agoUnix(f.createdAt)}</span>{/if}
                </span>
              </div>
            </button>
          {:else}
            <div class="empty">
              {#if searchQuery.trim()}
                <div class="empty-search">
                  <span>No notes match “{searchQuery.trim()}”.</span>
                  <div class="empty-search-acts">
                    <button type="button" class="pc-link" onclick={() => (searchQuery = '')}>Clear search</button>
                    <span class="mut" aria-hidden="true">·</span>
                    <button
                      type="button"
                      class="pc-link"
                      data-testid="save-search-as-note-btn"
                      onclick={() => {
                        rememberText = searchQuery.trim()
                        searchQuery = ''
                        exitSearchMode(false)
                      }}
                    >
                      Save as a note →
                    </button>
                  </div>
                </div>
              {:else if originFilter === 'bought'}
                No bought packs yet. Unlock a knowledge pack in Store and it appears here.
              {:else}
                Type above to save your first note or rule.
              {/if}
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
  .smart-nb-chip {
    display: inline-flex;
    align-items: center;
    gap: 0.25rem;
    padding: 0.14rem 0.5rem;
    border-radius: 999px;
    border: 1px solid var(--amber-line);
    background: var(--amber-soft);
    color: var(--amber);
    font: inherit;
    font-weight: 600;
    cursor: pointer;
    white-space: nowrap;
  }
  .smart-nb-chip:hover {
    border-color: var(--amber);
    color: var(--ink);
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
    gap: 0.75rem;
    flex-wrap: wrap;
    padding: 0 0.15rem;
  }
  .sample-btn {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    background: none;
    border: 0;
    padding: 0;
    color: var(--mut);
    font-size: 12.5px;
    font-weight: 500;
    cursor: pointer;
    transition: color 130ms var(--ease);
  }
  .sample-btn:hover,
  .sample-btn.active {
    color: var(--ink);
  }
  .sample-btn.bad-sample {
    color: var(--bad);
  }
  .sample-btn.bad-sample:hover {
    color: var(--bad);
    text-decoration: underline;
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
    padding: 0.65rem 1.15rem 0.65rem;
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
  .omnibar.recording {
    border-color: var(--bad);
    box-shadow: 0 0 0 2px rgba(220, 38, 38, 0.14);
    animation: rec-halo 1.9s ease-in-out infinite;
  }
  .omni-voice {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 0.3rem;
    height: 28px;
    min-width: 28px;
    padding: 0 0.36rem;
    background: transparent;
    border: 0;
    border-radius: 6px;
    color: var(--mut);
    font-size: 12px;
    font-weight: 500;
    cursor: pointer;
    flex-shrink: 0;
    transition: color 130ms var(--ease), background-color 130ms var(--ease);
  }
  .omni-voice:hover:not(:disabled) {
    color: var(--ink);
    background: var(--surf2);
  }
  .omni-voice.listening {
    color: var(--bad);
    background: rgba(220, 38, 38, 0.12);
    padding: 0 0.5rem;
  }
  .voice-eq {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    height: 12px;
    flex-shrink: 0;
  }
  .voice-eq span {
    width: 2px;
    height: 100%;
    border-radius: 999px;
    background: var(--bad);
    transform-origin: center;
    animation: eq-bounce 780ms ease-in-out infinite;
  }
  .voice-eq span:nth-child(1) { animation-delay: 0ms; }
  .voice-eq span:nth-child(2) { animation-delay: 140ms; }
  .voice-eq span:nth-child(3) { animation-delay: 280ms; }
  .voice-eq span:nth-child(4) { animation-delay: 90ms; }
  @keyframes eq-bounce {
    0%, 100% { transform: scaleY(0.28); opacity: 0.72; }
    50% { transform: scaleY(1); opacity: 1; }
  }
  @keyframes rec-halo {
    0%, 100% { box-shadow: 0 0 0 2px rgba(220, 38, 38, 0.14); }
    50% { box-shadow: 0 0 0 4px rgba(220, 38, 38, 0.22); }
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
    display: inline-flex;
    align-items: center;
    gap: 0.32rem;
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

  .omnibar.searching {
    border-color: var(--amber-line);
    padding-left: 0.65rem;
  }
  .omni-lead {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    color: var(--mut);
    flex-shrink: 0;
  }
  .omni-lead.on {
    color: var(--amber);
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
  .mem-row.just-locked {
    animation: row-seal-shimmer 780ms cubic-bezier(0.22, 1, 0.36, 1);
  }
  .mem-glyph.sealed {
    background: var(--ok);
  }
  .mem-glyph.just-locked {
    animation: glyph-seal-pop 300ms cubic-bezier(0.22, 1, 0.36, 1);
  }
  .mem-glyph.draft {
    border: 1.8px solid var(--amber);
    background: transparent;
  }
  @keyframes row-seal-shimmer {
    0% {
      background-color: var(--ok-soft);
    }
    100% {
      background-color: transparent;
    }
  }
  @keyframes glyph-seal-pop {
    0% { transform: scale(0.6); }
    65% { transform: scale(1.32); }
    100% { transform: scale(1); }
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
  .unlocked-badge {
    display: inline-flex;
    align-items: center;
    gap: 0.24rem;
    padding: 0.05rem 0.42rem;
    border-radius: 999px;
    background: var(--amber-soft);
    border: 1px solid var(--amber-line);
    color: var(--amber);
    font-size: 11px;
    font-weight: 600;
    line-height: 1.35;
  }

  .empty {
    padding: 2.2rem 0.5rem;
    color: var(--mut);
    font-size: var(--text-sm);
  }
  .empty-search {
    display: flex;
    flex-direction: column;
    gap: 0.55rem;
  }
  .empty-search-acts {
    display: flex;
    align-items: center;
    gap: 0.45rem;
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
    field-sizing: content;
    min-width: 72px;
    max-width: 138px;
    background: transparent;
    border: 0;
    border-left: 1px solid var(--line);
    border-radius: 0;
    color: var(--mut);
    font-size: 12px;
    padding: 0.28rem 0.35rem 0.28rem 0.55rem;
    text-overflow: ellipsis;
    cursor: pointer;
    flex-shrink: 0;
    outline: none;
  }
  .nb-target-sel:hover,
  .nb-target-sel:focus-visible {
    color: var(--ink);
  }
  .nb-target-sel option {
    background: var(--surf);
    color: var(--ink);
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
    gap: 0.2rem;
    flex-wrap: nowrap;
    overflow-x: auto;
    scrollbar-width: none;
    padding-bottom: 0.15rem;
    padding-right: 24px;
    mask-image: linear-gradient(to right, #000 calc(100% - 24px), transparent 100%);
    -webkit-mask-image: linear-gradient(to right, #000 calc(100% - 24px), transparent 100%);
  }
  .nb-bar::-webkit-scrollbar {
    display: none;
  }
  .nb-pill {
    display: inline-flex;
    align-items: center;
    gap: 0.32rem;
    padding: 0.26rem 0.62rem;
    border-radius: 7px;
    border: 1px solid transparent;
    background: transparent;
    color: var(--mut);
    font-size: 12.5px;
    white-space: nowrap;
    flex-shrink: 0;
    cursor: pointer;
    transition: border-color 140ms var(--ease), color 140ms var(--ease), background-color 140ms var(--ease);
  }
  .nb-pill:hover {
    background: var(--surf);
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
  .tamper-banner.tamper-shake {
    animation: tamper-shake 360ms cubic-bezier(0.36, 0.07, 0.19, 0.97);
  }
  .tamper-word {
    background: rgba(220, 38, 38, 0.22);
    color: var(--bad);
    font-weight: 700;
    padding: 0.04rem 0.28rem;
    border-radius: 4px;
    animation: tamper-word-pulse 1.5s ease-in-out 2;
  }
  @keyframes tamper-shake {
    0%, 100% { transform: translateX(0); }
    18% { transform: translateX(-5px); }
    38% { transform: translateX(5px); }
    58% { transform: translateX(-3px); }
    78% { transform: translateX(2.5px); }
  }
  @keyframes tamper-word-pulse {
    0%, 100% { background: rgba(220, 38, 38, 0.2); }
    50% { background: rgba(220, 38, 38, 0.36); }
  }
  @media (prefers-reduced-motion: reduce) {
    .omnibar.recording,
    .voice-eq span,
    .mem-row.just-locked,
    .mem-glyph.just-locked,
    .tamper-banner.tamper-shake,
    .tamper-word {
      animation: none;
    }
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
  .cap-util-left {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 0.55rem;
    min-width: 0;
  }
  .omni-ico {
    position: relative;
  }
  .omni-ico.on {
    color: var(--amber);
    background: var(--amber-soft);
  }
  .ico-dot {
    position: absolute;
    top: 4px;
    right: 4px;
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--amber);
  }
  .sub-btn.on {
    border-color: var(--amber);
    color: var(--amber);
    background: var(--amber-soft);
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
