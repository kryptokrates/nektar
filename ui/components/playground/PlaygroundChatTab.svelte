<script lang="ts">
  import { onDestroy } from 'svelte'
  import { fade, fly } from 'svelte/transition'
  import type {
    DockClient,
    PlaygroundResolvedCommit,
    PlaygroundToolTrace,
    PlaygroundTurn,
    ProofMode,
    State
  } from '../../lib/types'
  import { downloadReceiptBundle, mcpJsonRpc, postJSON, proveReceiptBundle } from '../../lib/api'
  import { firstLine, prettyMemoryName } from '../../lib/format'
  import { isInternalToolRecord } from '../../lib/graph'
  import { crispFade, panelFly, prefersReducedMotion } from '../../lib/motion'
  import {
    buildAiTargetOptions,
    buildCliMarkdownPreview,
    buildStarterPrompts,
    CONNECT_AI_SENTINEL,
    parseMcpGroundedResult,
    pickDefaultAiTargetId,
    suggestedClearanceForTarget,
    type DockRollupSummary
  } from '../../lib/playground'
  import {
    describeVoiceError,
    getSpeechRecognitionCtor,
    mergeVoiceTranscript,
    type SpeechRecognitionInstance
  } from '../../lib/voiceInput'
  import { summarizeClientNoteVisibility } from '../../lib/visibility'
  import { CLEARANCE_TIERS, clearanceTierForLevel } from '../../lib/trust'
  import type { ResolvedTheme } from '../../lib/theme'
  import McpAppFrame from '../McpAppFrame.svelte'

  interface Props {
    s: State
    dockedApps: DockClient[]
    dockSummary: DockRollupSummary
    scopedMemory?: string
    initialClientId?: string
    initialClientSeq?: number
    initialQuestion?: string
    onClearScopedMemory?: () => void
    marketEnabled: boolean
    developerMode?: boolean
    theme: ResolvedTheme
    mcpReady: boolean
    mcpToolCount: number
    mcpAppResourceUri: string
    onOpenMemory: (shard: string, seq?: number, opts?: { receipt?: string; cite?: number }) => void
    onCreateOutputRule?: () => void
    onInspectReceipt: (token: string) => void
    onOpenAppsSheet: () => void
    onOpenDocksTab: () => void
    onAskMarket: (question: string) => Promise<void>
    onRefresh: () => Promise<void>
    onToast: (msg: string, isErr?: boolean) => void
  }

  let {
    s,
    dockedApps = [],
    dockSummary,
    scopedMemory = '',
    initialClientId = '',
    initialClientSeq = 0,
    initialQuestion = '',
    onClearScopedMemory,
    marketEnabled,
    developerMode = false,
    theme,
    mcpReady,
    mcpToolCount,
    mcpAppResourceUri,
    onOpenMemory,
    onCreateOutputRule,
    onInspectReceipt,
    onOpenAppsSheet,
    onOpenDocksTab,
    onAskMarket,
    onRefresh,
    onToast
  }: Props = $props()

  type RenderView = 'app' | 'cli' | 'json'

  type OutputChoice = 'natural' | 'exact' | 'bullets' | 'table' | 'json'

  let mode = $state<'local' | 'live-llm'>('local')
  let selectedTargetId = $state<string>('')
  let userPickedTarget = $state<boolean>(false)
  let outputChoice = $state<OutputChoice>('natural')

  let voiceListening = $state<boolean>(false)
  let voiceRec: SpeechRecognitionInstance | null = null
  let voiceBaseText = ''
  let questionInputEl = $state<HTMLInputElement | null>(null)

  const aiTargetOptions = $derived(buildAiTargetOptions(dockedApps))
  const connectedAiTargets = $derived(aiTargetOptions.filter((o) => o.kind === 'connected'))
  const builtinAiTargets = $derived(aiTargetOptions.filter((o) => o.kind !== 'connected'))
  const activeTarget = $derived(
    aiTargetOptions.find((o) => o.id === selectedTargetId) ??
      aiTargetOptions.find((o) => o.id === pickDefaultAiTargetId(aiTargetOptions)) ??
      aiTargetOptions[0]
  )

  $effect(() => {
    const opts = aiTargetOptions
    if (opts.length === 0) return
    const exists = opts.some((o) => o.id === selectedTargetId)
    if (!exists || (!userPickedTarget && selectedTargetId !== pickDefaultAiTargetId(opts))) {
      const nextId = pickDefaultAiTargetId(opts)
      selectedTargetId = nextId
      const nextTarget = opts.find((o) => o.id === nextId)
      if (nextTarget) {
        mode = nextTarget.kind === 'live-llm' ? 'live-llm' : 'local'
      }
    }
  })

  let lastAppliedInitialClientSeq = 0
  $effect(() => {
    if (initialClientSeq > 0 && initialClientSeq !== lastAppliedInitialClientSeq) {
      lastAppliedInitialClientSeq = initialClientSeq
      if (initialClientId) {
        const hit = aiTargetOptions.find((o) => o.id === initialClientId)
        if (hit) {
          userPickedTarget = true
          selectedTargetId = hit.id
          mode = hit.kind === 'live-llm' ? 'live-llm' : 'local'
          const suggested = suggestedClearanceForTarget(hit)
          if (suggested !== null) callerClearance = suggested
        }
      }
      if (initialQuestion.trim()) {
        questionInput = initialQuestion.trim()
      }
      requestAnimationFrame(() => questionInputEl?.focus())
    }
  })

  function handleSelectAiTarget(nextId: string) {
    if (nextId === CONNECT_AI_SENTINEL) {
      onOpenAppsSheet()
      return
    }
    const target = aiTargetOptions.find((o) => o.id === nextId)
    if (!target) return
    userPickedTarget = true
    selectedTargetId = target.id
    mode = target.kind === 'live-llm' ? 'live-llm' : 'local'
    const suggested = suggestedClearanceForTarget(target)
    if (suggested !== null) {
      callerClearance = suggested
    }
  }

  function stopVoiceInput(abort = false) {
    const rec = voiceRec
    voiceRec = null
    voiceListening = false
    if (!rec) return
    try {
      if (abort) rec.abort()
      else rec.stop()
    } catch {
      // Ignore already-stopped recognition instances
    }
  }

  function toggleVoiceInput() {
    if (voiceListening) {
      stopVoiceInput(false)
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
      voiceBaseText = questionInput.trim()
      let finalized = ''

      rec.onstart = () => {
        voiceListening = true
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
        questionInput = mergeVoiceTranscript(voiceBaseText, finalized, interim)
      }
      rec.onerror = (ev) => {
        const msg = describeVoiceError(ev.error)
        voiceRec = null
        voiceListening = false
        if (msg) onToast(msg, true)
      }
      rec.onend = () => {
        voiceRec = null
        voiceListening = false
        questionInputEl?.focus()
      }
      voiceRec = rec
      rec.start()
    } catch {
      voiceRec = null
      voiceListening = false
      onToast(describeVoiceError('unsupported'), true)
    }
  }

  onDestroy(() => {
    stopVoiceInput(true)
  })

  $effect(() => {
    if (!developerMode && outputChoice === 'json') {
      outputChoice = 'natural'
    }
  })
  let scope = $state<'all' | 'mine' | 'bought'>('all')
  let callerClearance = $state<number>(25)
  let allowUnanchored = $state<boolean>(false)
  let proofMode = $state<ProofMode>('exact')
  let pinnedSnapshot = $state<boolean>(true)
  let optionsOpen = $state<boolean>(false)
  let advOptionsOpen = $state<boolean>(false)
  let traceOpen = $state<boolean>(false)
  let showDerivationTree = $state<boolean>(false)
  let showProtocolLog = $state<boolean>(false)
  let questionInput = $state('')
  let asking = $state(false)
  let pendingQuestion = $state('')
  let seeding = $state(false)
  let proving = $state(false)
  let savingDerivedTurnId = $state<string | null>(null)
  let turns = $state<PlaygroundTurn[]>([])
  let activeTurnId = $state<string | null>(null)
  let renderViewByTurn = $state<Record<string, RenderView>>({})
  let chatScrollEl = $state<HTMLDivElement | null>(null)

  type TimePreset = 'now' | '15m' | '1h' | '24h' | 'custom'
  let selectedMemories = $state<string[]>([])
  let topicMenuOpen = $state<boolean>(false)
  let topicSearch = $state<string>('')
  let topicWrapEl = $state<HTMLDivElement | null>(null)
  let timePreset = $state<TimePreset>('now')
  let presetAnchoredUnix = $state<number>(0)
  let customDateTimeLocal = $state<string>('')
  let previewCommits = $state<PlaygroundResolvedCommit[]>([])
  let previewTotalCandidates = $state<number>(0)
  let commitsPreviewLoading = $state<boolean>(false)

  let lastAppliedScopedProp = ''
  $effect(() => {
    const incoming = (scopedMemory ?? '').trim()
    if (incoming !== lastAppliedScopedProp) {
      lastAppliedScopedProp = incoming
      if (incoming) {
        selectedMemories = [incoming]
      }
    }
  })

  function isTopicCandidateName(name: string): boolean {
    const clean = (name ?? '').trim()
    if (!clean) return false
    const low = clean.toLowerCase()
    if (low.startsWith('__') || low === 'output-rules' || low.startsWith('output-rules/')) return false
    if (low === 'skills' || low.startsWith('skills/') || low.startsWith('code-') || low.startsWith('repo-')) return false
    return true
  }

  const cleanFeed = $derived((s.feed ?? []).filter((f) => !isInternalToolRecord(f)))
  const boughtFacts = $derived(cleanFeed.filter((f) => f.origin === 'bought'))
  const mineFacts = $derived(cleanFeed.filter((f) => f.origin !== 'bought'))
  const starterPrompts = $derived(buildStarterPrompts(s.feed))
  const activeClearanceTier = $derived(clearanceTierForLevel(callerClearance))
  const activeVisibility = $derived(summarizeClientNoteVisibility(s.feed, callerClearance, allowUnanchored))

  const topicOptions = $derived.by(() => {
    const counts = new Map<string, number>()
    for (const r of s.repos ?? []) {
      if (isTopicCandidateName(r.repo) && (r.fragmentCount ?? 0) > 0) {
        counts.set(r.repo, r.fragmentCount ?? 0)
      }
    }
    const feedCounts = new Map<string, number>()
    for (const f of cleanFeed) {
      if (!isTopicCandidateName(f.shard)) continue
      feedCounts.set(f.shard, (feedCounts.get(f.shard) ?? 0) + 1)
    }
    for (const [sh, cnt] of feedCounts) {
      counts.set(sh, Math.max(counts.get(sh) ?? 0, cnt))
    }
    for (const sel of selectedMemories) {
      if (isTopicCandidateName(sel) && !counts.has(sel)) {
        counts.set(sel, 0)
      }
    }
    return Array.from(counts.entries())
      .map(([shard, count]) => ({ shard, label: prettyMemoryName(shard), count }))
      .sort((a, b) => a.label.localeCompare(b.label))
  })

  const totalTopicNotes = $derived(topicOptions.reduce((sum, opt) => sum + opt.count, 0))

  const filteredTopicOptions = $derived.by(() => {
    const q = topicSearch.trim().toLowerCase()
    if (!q) return topicOptions
    return topicOptions.filter(
      (opt) => opt.label.toLowerCase().includes(q) || opt.shard.toLowerCase().includes(q)
    )
  })

  const selectedTopicsSummary = $derived.by(() => {
    if (selectedMemories.length === 0) return 'All topics'
    if (selectedMemories.length === 1) return prettyMemoryName(selectedMemories[0])
    if (selectedMemories.length === 2) {
      return `${prettyMemoryName(selectedMemories[0])} +1`
    }
    return `${selectedMemories.length} topics`
  })

  function toDateTimeLocalValue(unixSec: number): string {
    const d = new Date(unixSec * 1000)
    const pad = (n: number) => String(n).padStart(2, '0')
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
  }

  function formatShortAsOf(unixSec: number): string {
    if (!unixSec || unixSec <= 0) return 'Now'
    const d = new Date(unixSec * 1000)
    const now = new Date()
    const sameDay =
      d.getFullYear() === now.getFullYear() &&
      d.getMonth() === now.getMonth() &&
      d.getDate() === now.getDate()
    const timePart = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
    if (sameDay) return timePart
    const datePart = d.toLocaleDateString([], { month: 'short', day: 'numeric' })
    return `${datePart}, ${timePart}`
  }

  const effectiveAsOfUnix = $derived.by(() => {
    if (timePreset === 'now') return 0
    if (timePreset === 'custom') {
      if (!customDateTimeLocal) return 0
      const ms = Date.parse(customDateTimeLocal)
      if (!Number.isFinite(ms) || ms <= 0) return 0
      // Include the entire selected minute (:59) so commits made during that minute resolve cleanly.
      return Math.floor(ms / 1000) + 59
    }
    return presetAnchoredUnix
  })

  const activeTimeSummaryLabel = $derived.by(() => {
    if (timePreset === 'now' || effectiveAsOfUnix <= 0) return 'Now'
    if (timePreset === '15m') return '15m ago'
    if (timePreset === '1h') return '1h ago'
    if (timePreset === '24h') return '24h ago'
    return `As of ${formatShortAsOf(effectiveAsOfUnix)}`
  })

  function selectTimePreset(preset: TimePreset) {
    timePreset = preset
    const nowSec = Math.floor(Date.now() / 1000)
    if (preset === '15m') presetAnchoredUnix = nowSec - 15 * 60
    else if (preset === '1h') presetAnchoredUnix = nowSec - 3600
    else if (preset === '24h') presetAnchoredUnix = nowSec - 86400
    else if (preset === 'custom') {
      if (!customDateTimeLocal) {
        customDateTimeLocal = toDateTimeLocalValue(nowSec - 3600)
      }
    } else {
      presetAnchoredUnix = 0
    }
  }

  function resetTimeToNow() {
    timePreset = 'now'
    presetAnchoredUnix = 0
  }

  function toggleTopicMemory(shard: string) {
    if (selectedMemories.includes(shard)) {
      const next = selectedMemories.filter((m) => m !== shard)
      selectedMemories = next
      if (next.length === 0 && scopedMemory) {
        lastAppliedScopedProp = ''
        onClearScopedMemory?.()
      }
    } else {
      selectedMemories = [...selectedMemories, shard]
    }
  }

  function clearSelectedMemories() {
    selectedMemories = []
    topicSearch = ''
    if (scopedMemory) {
      lastAppliedScopedProp = ''
      onClearScopedMemory?.()
    }
  }

  $effect(() => {
    const asOf = effectiveAsOfUnix
    const memKey = selectedMemories.join(',')
    const drafts = allowUnanchored ? '1' : '0'
    if (asOf <= 0) {
      previewCommits = []
      previewTotalCandidates = selectedMemories.length > 0 ? selectedMemories.length : topicOptions.length
      commitsPreviewLoading = false
      return
    }
    let cancelled = false
    commitsPreviewLoading = true
    const qs = new URLSearchParams({ asOf: String(asOf), allowDrafts: drafts })
    if (memKey) qs.set('memories', memKey)
    fetch(`/v1/playground/commits-preview?${qs.toString()}`)
      .then((r) => (r.ok ? r.json() : null))
      .then((j: { commits?: PlaygroundResolvedCommit[]; totalCandidates?: number } | null) => {
        if (cancelled || !j) return
        previewCommits = Array.isArray(j.commits) ? j.commits : []
        previewTotalCandidates =
          typeof j.totalCandidates === 'number'
            ? j.totalCandidates
            : selectedMemories.length || topicOptions.length
      })
      .catch(() => {
        if (!cancelled) previewCommits = []
      })
      .finally(() => {
        if (!cancelled) commitsPreviewLoading = false
      })
    return () => {
      cancelled = true
    }
  })

  function handleWindowPointerDown(e: MouseEvent) {
    if (!topicMenuOpen || !topicWrapEl) return
    if (!topicWrapEl.contains(e.target as Node)) {
      topicMenuOpen = false
    }
  }

  function handleWindowKeyDown(e: KeyboardEvent) {
    if (e.key === 'Escape') {
      if (topicMenuOpen) topicMenuOpen = false
      if (voiceListening) stopVoiceInput(false)
    }
  }

  const inspectedTurn = $derived<PlaygroundTurn | null>(
    (activeTurnId ? turns.find((t) => t.id === activeTurnId) : null) ?? turns[turns.length - 1] ?? null
  )
  const inspectedFactualSources = $derived(
    (inspectedTurn?.sources ?? []).filter((src) => src.role !== 'output_rule')
  )
  const inspectedFactualCount = $derived(
    inspectedTurn?.grounded
      ? inspectedFactualSources.length > 0
        ? inspectedFactualSources.length
        : (inspectedTurn.recalledFragments?.length ?? 0)
      : 0
  )
  const displayedTraceFragments = $derived.by(() => {
    if (!inspectedTurn) return []
    const recalled = inspectedTurn.recalledFragments ?? []
    if (inspectedTurn.grounded && inspectedFactualSources.length > 0) {
      const seen = new Set<string>()
      const out: Array<{ shard: string; seq: number; text: string; settled: boolean; matchMode?: string; vectorScore?: number }> = []
      for (const src of inspectedFactualSources) {
        const key = `${src.shard}#${src.seq}`
        if (seen.has(key)) continue
        seen.add(key)
        const matched = recalled.find((f) => f.shard === src.shard && f.seq === src.seq)
        out.push({
          shard: src.shard,
          seq: src.seq,
          text: matched?.text || src.snippet || src.matchedText || src.label || `${src.shard}#${src.seq}`,
          settled: matched ? matched.settled : Boolean(src.settled),
          matchMode: matched?.matchMode,
          vectorScore: matched?.vectorScore
        })
      }
      return out
    }
    return recalled
  })

  function formatMatchModeBadge(mode?: string, vectorScore?: number): string {
    const m = (mode || '').trim().toLowerCase()
    if (!m) return ''
    const pct = vectorScore && vectorScore > 0 ? ` ${Math.round(vectorScore * 100)}%` : ''
    if (m === 'hybrid') return `hybrid${pct}`
    if (m === 'semantic') return `semantic${pct}`
    if (m === 'graph') return 'graph'
    if (m === 'keyword') return 'keyword'
    return m
  }

  function getRenderView(turnId: string): RenderView {
    return renderViewByTurn[turnId] ?? 'app'
  }

  function setRenderView(turnId: string, view: RenderView) {
    renderViewByTurn = { ...renderViewByTurn, [turnId]: view }
  }

  function appendProtocolTrace(turnId: string, step: PlaygroundToolTrace) {
    turns = turns.map((t) => {
      if (t.id !== turnId) return t
      const prev = t.toolTrace ?? []
      if (prev.some((x) => x.tool === step.tool && x.detail === step.detail)) return t
      return { ...t, toolTrace: [...prev, step] }
    })
    if (turns[turns.length - 1]?.id === turnId) {
      setTimeout(scrollBottom, 60)
    }
  }

  async function seedSampleFact() {
    if (seeding) return
    seeding = true
    try {
      const r = await mcpJsonRpc<{ structuredContent?: { ok?: boolean } }>(
        'tools/call',
        {
          name: 'remember',
          arguments: {
            memory: 'refund-policy',
            text: 'Customer #4821 approved for $500 refund under enterprise SLA policy v2.3.'
          }
        },
        `seed-${Date.now()}`
      )
      if (!r.ok || r.data.error) {
        onToast(r.data.error?.message ?? 'Could not seed sample fact', true)
        return
      }
      onToast('Saved sample fact in refund-policy')
      await onRefresh()
    } finally {
      seeding = false
    }
  }

  async function submitQuestion(e?: Event, overrideQ?: string) {
    e?.preventDefault()
    if (voiceListening) stopVoiceInput(false)
    const q = (overrideQ ?? questionInput).trim()
    if (!q || asking) return
    asking = true
    pendingQuestion = q
    if (!overrideQ) questionInput = ''
    scrollBottom()

    const turnId = `turn-${Date.now()}-${Math.random().toString(36).slice(2, 6)}`
    const target = activeTarget
    const targetClientId = target?.kind === 'connected' ? target.id : mode === 'live-llm' ? 'live-llm' : 'local-mcp'
    const clientLabel =
      target?.kind === 'connected'
        ? target.label
        : mode === 'live-llm'
          ? 'Live AI'
          : 'Local notes'
    const clientProtocol = `MCP · ${mcpToolCount} tools`
    const runClearance = callerClearance
    const runAllowUnanchored = allowUnanchored
    const runProofMode = proofMode
    const runPinnedSnapshot = pinnedSnapshot
    const runStyle = outputChoice === 'natural' ? 'natural' : 'exact'
    const runFormat = outputChoice === 'natural' ? 'auto' : outputChoice
    const runMemories = [...selectedMemories]
    const runAsOfUnix = effectiveAsOfUnix
    const recentHistory = turns.slice(-4).map((t) => ({
      question: t.question,
      answer: t.provenAnswer || t.answer || '',
      citedRefs: (t.sources ?? [])
        .filter((src) => src.role !== 'output_rule' && Boolean(src.shard) && Boolean(src.seq))
        .map((src) => `${src.shard}#${src.seq}`)
    }))

    try {
      if (mode === 'local') {
        const tCall = performance.now()
        const rpcArgs: Record<string, unknown> = {
          question: q,
          scope,
          style: runStyle,
          format: runFormat,
          callerClearance: runClearance,
          allowUnanchored: runAllowUnanchored,
          proofMode: runProofMode,
          pinnedSnapshot: runPinnedSnapshot,
          ...(runMemories.length > 0 ? { memories: runMemories } : {}),
          ...(runAsOfUnix > 0 ? { asOfUnix: runAsOfUnix } : {}),
          ...(recentHistory.length > 0 ? { history: recentHistory } : {}),
          ...(runProofMode === 'zk_private' ? { privateMode: true } : {})
        }
        if (runMemories.length === 1) rpcArgs.memory = runMemories[0]
        const rpc = await mcpJsonRpc<{
          structuredContent?: Record<string, unknown>
          content?: Array<{ type?: string; text?: string }>
        }>(
          'tools/call',
          {
            name: 'groundedAnswer',
            arguments: rpcArgs
          },
          turnId
        )
        const rpcMs = Math.max(1, Math.round(performance.now() - tCall))
        const sc = parseMcpGroundedResult(rpc.data.result as Parameters<typeof parseMcpGroundedResult>[0])

        if (!rpc.ok || rpc.data.error || !sc) {
          const errMsg = rpc.data.error?.message ?? `MCP call failed (${rpc.status})`
          const errTurn: PlaygroundTurn = {
            id: turnId,
            question: q,
            createdAt: Date.now(),
            clientId: targetClientId,
            clientLabel,
            clientProtocol,
            mode: 'local',
            modelLabel: target?.kind === 'connected' ? `${clientLabel} · MCP` : 'Nektar Local Recall',
            scope,
            selectedMemories: runMemories,
            asOfUnix: runAsOfUnix || undefined,
            callerClearance: runClearance,
            allowUnanchored: runAllowUnanchored,
            mcpApp: { resourceUri: mcpAppResourceUri, mimeType: 'text/html;profile=mcp-app', toolName: 'groundedAnswer' },
            grounded: false,
            verdict: 'red',
            answer: errMsg,
            error: errMsg,
            truthNote: 'Proofs confirm recorded and unaltered — never objective truth.',
            recalledFragments: [],
            toolTrace: [{ tool: 'mcp tools/call', ms: rpcMs, detail: errMsg }]
          }
          pendingQuestion = ''
          asking = false
          turns = [...turns, errTurn]
          activeTurnId = turnId
          onToast(errMsg, true)
          return
        }

        const turn: PlaygroundTurn = {
          id: turnId,
          question: q,
          createdAt: Date.now(),
          clientId: targetClientId,
          clientLabel,
          clientProtocol,
          mode: 'local',
          modelLabel: sc.modelLabel ?? (target?.kind === 'connected' ? `${clientLabel} · MCP` : 'Nektar Local Recall'),
          scope,
          selectedMemories: sc.selectedMemories ?? (runMemories.length > 0 ? runMemories : undefined),
          asOfUnix: sc.asOfUnix ?? (runAsOfUnix > 0 ? runAsOfUnix : undefined),
          resolvedCommits: sc.resolvedCommits,
          callerClearance: sc.callerClearance ?? runClearance,
          allowUnanchored: sc.allowUnanchored ?? runAllowUnanchored,
          hiddenByClearance: sc.hiddenByClearance ?? 0,
          blockedUnanchored: sc.blockedUnanchored ?? 0,
          proofMode: sc.proofMode ?? runProofMode,
          pinnedSnapshot: sc.pinnedSnapshot ?? runPinnedSnapshot,
          automatonSteps: sc.automatonSteps ?? [],
          derivationSteps: sc.derivationSteps ?? [],
          mcpApp: { resourceUri: mcpAppResourceUri, mimeType: 'text/html;profile=mcp-app', toolName: 'groundedAnswer' },
          grounded: Boolean(sc.grounded),
          verdict: sc.verdict ?? (sc.grounded ? 'green' : 'ungrounded'),
          answer: sc.answer ?? '',
          provenAnswer: sc.provenAnswer,
          provenVerifiedSpans: sc.provenVerifiedSpans ?? [],
          presentation: sc.presentation,
          appliedOutputRule: sc.appliedOutputRule,
          linkedAnswer: sc.linkedAnswer,
          refLinkedAnswer: sc.refLinkedAnswer,
          footer: sc.footer,
          receiptToken: sc.receiptToken,
          verifyUrl: sc.verifyUrl,
          verifiedSpans: sc.verifiedSpans ?? [],
          sources: sc.sources ?? [],
          citationsChecked: sc.citationsChecked,
          citationsMined: sc.citationsMined,
          truthNote: sc.truthNote,
          recalledFragments: sc.recalledFragments ?? [],
          toolTrace: [
            {
              tool: target?.kind === 'connected' ? `${clientLabel} → /mcp` : 'POST /mcp',
              ms: rpcMs,
              detail: `groundedAnswer (${runProofMode === 'zk_private' ? 'Private ZK' : clearanceTierForLevel(runClearance).label} · ${runAllowUnanchored ? '+ Drafts' : 'Sealed only'}${runPinnedSnapshot ? ' · Pinned' : ''})`
            },
            ...(sc.toolTrace ?? [])
          ]
        }
        pendingQuestion = ''
        asking = false
        turns = [...turns, turn]
        activeTurnId = turnId
        scrollBottom()
        void onRefresh()
        return
      }

      const r = await postJSON<{
        mode?: 'local' | 'live-llm'
        modelLabel?: string
        mcpApp?: { resourceUri: string; mimeType: string; toolName: string }
        grounded?: boolean
        verdict?: string
        answer?: string
        provenAnswer?: string
        provenVerifiedSpans?: PlaygroundTurn['provenVerifiedSpans']
        presentation?: PlaygroundTurn['presentation']
        appliedOutputRule?: PlaygroundTurn['appliedOutputRule']
        linkedAnswer?: string
        refLinkedAnswer?: string
        footer?: string
        receiptToken?: string
        verifyUrl?: string
        verifiedSpans?: PlaygroundTurn['verifiedSpans']
        sources?: PlaygroundTurn['sources']
        citationsChecked?: number
        citationsMined?: number
        truthNote?: string
        recalledFragments?: PlaygroundTurn['recalledFragments']
        toolTrace?: PlaygroundTurn['toolTrace']
        callerClearance?: number
        allowUnanchored?: boolean
        hiddenByClearance?: number
        blockedUnanchored?: number
        proofMode?: ProofMode
        pinnedSnapshot?: boolean
        selectedMemories?: string[]
        asOfUnix?: number
        resolvedCommits?: PlaygroundResolvedCommit[]
        automatonSteps?: PlaygroundTurn['automatonSteps']
        derivationSteps?: PlaygroundTurn['derivationSteps']
        error?: string
      }>('/v1/playground/ask', {
        question: q,
        mode,
        style: runStyle,
        format: runFormat,
        scope,
        notebook: runMemories.length === 1 ? runMemories[0] : undefined,
        memories: runMemories.length > 0 ? runMemories : undefined,
        asOfUnix: runAsOfUnix > 0 ? runAsOfUnix : undefined,
        clientId: target?.kind === 'connected' ? target.id : undefined,
        clientLabel,
        callerClearance: runClearance,
        allowUnanchored: runAllowUnanchored,
        proofMode: runProofMode,
        pinnedSnapshot: runPinnedSnapshot,
        ...(recentHistory.length > 0 ? { history: recentHistory } : {})
      })

      if (!r.ok || r.data.error) {
        const errMsg = r.data.error ?? `Request failed (${r.status})`
        const errTurn: PlaygroundTurn = {
          id: turnId,
          question: q,
          createdAt: Date.now(),
          clientId: 'live-llm',
          clientLabel,
          clientProtocol,
          mode,
          modelLabel: 'Live LLM',
          scope,
          selectedMemories: runMemories,
          asOfUnix: runAsOfUnix || undefined,
          callerClearance: runClearance,
          allowUnanchored: runAllowUnanchored,
          mcpApp: { resourceUri: mcpAppResourceUri, mimeType: 'text/html;profile=mcp-app', toolName: 'groundedAnswer' },
          grounded: false,
          verdict: 'red',
          answer: errMsg,
          error: errMsg,
          truthNote: 'Proofs confirm recorded and unaltered — never objective truth.',
          recalledFragments: [],
          toolTrace: []
        }
        pendingQuestion = ''
        asking = false
        turns = [...turns, errTurn]
        activeTurnId = turnId
        onToast(errMsg, true)
        return
      }

      const turn: PlaygroundTurn = {
        id: turnId,
        question: q,
        createdAt: Date.now(),
        clientId: 'live-llm',
        clientLabel,
        clientProtocol,
        mode: r.data.mode ?? mode,
        modelLabel: r.data.modelLabel ?? 'Live LLM',
        scope,
        selectedMemories: r.data.selectedMemories ?? (runMemories.length > 0 ? runMemories : undefined),
        asOfUnix: r.data.asOfUnix ?? (runAsOfUnix > 0 ? runAsOfUnix : undefined),
        resolvedCommits: r.data.resolvedCommits,
        callerClearance: r.data.callerClearance ?? runClearance,
        allowUnanchored: r.data.allowUnanchored ?? runAllowUnanchored,
        hiddenByClearance: r.data.hiddenByClearance ?? 0,
        blockedUnanchored: r.data.blockedUnanchored ?? 0,
        proofMode: r.data.proofMode ?? runProofMode,
        pinnedSnapshot: r.data.pinnedSnapshot ?? runPinnedSnapshot,
        automatonSteps: r.data.automatonSteps ?? [],
        derivationSteps: r.data.derivationSteps ?? [],
        mcpApp: r.data.mcpApp ?? { resourceUri: mcpAppResourceUri, mimeType: 'text/html;profile=mcp-app', toolName: 'groundedAnswer' },
        grounded: Boolean(r.data.grounded),
        verdict: r.data.verdict ?? (r.data.grounded ? 'green' : 'ungrounded'),
        answer: r.data.answer ?? '',
        provenAnswer: r.data.provenAnswer,
        provenVerifiedSpans: r.data.provenVerifiedSpans ?? [],
        presentation: r.data.presentation,
        appliedOutputRule: r.data.appliedOutputRule,
        linkedAnswer: r.data.linkedAnswer,
        refLinkedAnswer: r.data.refLinkedAnswer,
        footer: r.data.footer,
        receiptToken: r.data.receiptToken,
        verifyUrl: r.data.verifyUrl,
        verifiedSpans: r.data.verifiedSpans ?? [],
        sources: r.data.sources ?? [],
        citationsChecked: r.data.citationsChecked,
        citationsMined: r.data.citationsMined,
        truthNote: r.data.truthNote,
        recalledFragments: r.data.recalledFragments ?? [],
        toolTrace: r.data.toolTrace ?? []
      }
      pendingQuestion = ''
      asking = false
      turns = [...turns, turn]
      activeTurnId = turnId
      scrollBottom()
      void onRefresh()
    } finally {
      asking = false
      pendingQuestion = ''
    }
  }

  function scrollBottom() {
    requestAnimationFrame(() => {
      if (!chatScrollEl) return
      chatScrollEl.scrollTo({
        top: chatScrollEl.scrollHeight,
        behavior: prefersReducedMotion() ? 'auto' : 'smooth'
      })
    })
  }

  async function rememberFromMcpApp(text: string, retestQuestion: string) {
    const clean = text.trim()
    if (!clean) return
    const r = await mcpJsonRpc<{ structuredContent?: { ok?: boolean } }>(
      'tools/call',
      { name: 'remember', arguments: { memory: 'default', text: clean } },
      `rem-${Date.now()}`
    )
    if (!r.ok || r.data.error) {
      onToast(r.data.error?.message ?? 'Could not save memory', true)
      return
    }
    onToast('Saved via MCP remember — re-testing…')
    await onRefresh()
    if (retestQuestion.trim()) {
      await submitQuestion(undefined, retestQuestion)
    }
  }

  async function saveTurnAsDerivedKnowledge(turn: PlaygroundTurn) {
    if (!turn.receiptToken || savingDerivedTurnId) return
    savingDerivedTurnId = turn.id
    try {
      const r = await postJSON<{
        ok?: boolean
        shard?: string
        seq?: number
        error?: string
      }>('/v1/remember', { fromReceipt: turn.receiptToken, derivedQuestion: turn.question })
      if (!r.ok || !r.data.shard || !r.data.seq) {
        onToast(r.data.error ?? 'Could not save derived memory', true)
        return
      }
      const derived = { shard: r.data.shard, seq: r.data.seq, aorgKind: 'derived' as const }
      turns = turns.map((t) => (t.id === turn.id ? { ...t, derivedVertex: derived } : t))
      onToast(`Saved to ${prettyMemoryName(derived.shard)}`)
      await onRefresh()
    } finally {
      savingDerivedTurnId = null
    }
  }

  async function retryWithGates(question: string, nextClearance?: number, nextAllowUnanchored?: boolean) {
    if (typeof nextClearance === 'number') callerClearance = nextClearance
    if (typeof nextAllowUnanchored === 'boolean') allowUnanchored = nextAllowUnanchored
    await submitQuestion(undefined, question)
  }

  async function copyText(txt: string, label: string) {
    await navigator.clipboard.writeText(txt).catch(() => {})
    onToast(`${label} copied`)
  }

  async function exportTurnReceipt(turn: PlaygroundTurn) {
    if (!turn.receiptToken || proving) return
    proving = true
    try {
      let res = await proveReceiptBundle({ token: turn.receiptToken })
      if (!res.ok && res.error?.toLowerCase().includes('allow-unanchored')) {
        res = await proveReceiptBundle({ token: turn.receiptToken, allowUnanchored: true })
      }
      if (!res.ok || !res.bundle) {
        onToast(res.error ?? 'Could not export .receipt.json', true)
        return
      }
      const fname = downloadReceiptBundle(res.bundle, 'playground-receipt')
      onToast(`Downloaded ${fname}`)
    } finally {
      proving = false
    }
  }
</script>

<svelte:window onmousedown={handleWindowPointerDown} onkeydown={handleWindowKeyDown} />

<div class="chat-layout" class:trace-open={traceOpen}>
  <!-- Main Grounded Chat Column -->
  <section class="chat-main" class:pop-open={optionsOpen && topicMenuOpen} aria-label="Local MCP Grounding Simulator">
    <!-- Single Calm Top Bar -->
    <header class="chat-bar" data-testid="playground-preflight">
      <div class="cb-row">
        <div class="cb-left">
          <strong class="cb-title">Test AI</strong>
          <span class="mut xs" data-testid="playground-visibility-summary" title={activeVisibility.sentence(activeTarget?.label)}>
            {activeTarget?.label ?? 'Local notes'}
            · {proofMode === 'zk_private' ? 'Private proof' : activeVisibility.compact}
            {#if scope !== 'all'}· {scope === 'mine' ? 'Mine' : 'Bought'}{/if}
          </span>
          <span class="mut xs scope-inline-wrap" data-testid="playground-scoped-memory">
            ·
            <button
              type="button"
              class="inline-scope-pill"
              class:active={selectedMemories.length > 0}
              title="Choose which memory topics AI should follow"
              onclick={() => {
                optionsOpen = true
                topicMenuOpen = true
              }}
            >
              {selectedTopicsSummary}
            </button>
            {#if selectedMemories.length > 0}
              <button
                type="button"
                class="mini-clear"
                onclick={clearSelectedMemories}
                aria-label="Clear topic filter"
              >×</button>
            {/if}
          </span>
          {#if timePreset !== 'now' && effectiveAsOfUnix > 0}
            <span class="mut xs scope-inline-wrap" data-testid="playground-asof-summary">
              ·
              <button
                type="button"
                class="inline-scope-pill active"
                title={previewCommits.length > 0
                  ? previewCommits.map((c) => `${c.memory}@${c.shortHash}`).join(', ')
                  : 'Point-in-time Git commit snapshot'}
                onclick={() => (optionsOpen = true)}
              >
                {activeTimeSummaryLabel}
              </button>
              <button
                type="button"
                class="mini-clear"
                onclick={resetTimeToNow}
                aria-label="Reset time filter to now"
              >×</button>
            </span>
          {/if}
        </div>

        <div class="cb-controls">
          {#if cleanFeed.length === 0}
            <button type="button" class="mini-act" disabled={seeding} onclick={() => void seedSampleFact()}>
              {seeding ? 'Adding…' : 'Add example note'}
            </button>
          {/if}
          {#if turns.length > 0}
            <button
              type="button"
              class="link-act"
              onclick={() => {
                turns = []
                activeTurnId = null
              }}
            >
              Clear
            </button>
          {/if}
          <button
            type="button"
            class="bar-toggle"
            class:on={optionsOpen}
            aria-expanded={optionsOpen}
            data-testid="playground-options-toggle"
            onclick={() => {
              optionsOpen = !optionsOpen
              if (!optionsOpen) topicMenuOpen = false
            }}
          >
            Scope &amp; time {optionsOpen ? '▴' : '▾'}
          </button>
          <button
            type="button"
            class="bar-toggle"
            class:on={traceOpen}
            aria-expanded={traceOpen}
            data-testid="playground-trace-toggle"
            onclick={() => (traceOpen = !traceOpen)}
          >
            How it answered{#if inspectedTurn} · {inspectedTurn.grounded ? `${inspectedFactualCount} ${inspectedFactualCount === 1 ? 'note' : 'notes'}` : '0'}{/if} {traceOpen ? '◂' : '▸'}
          </button>
        </div>
      </div>

      {#if optionsOpen}
        <div class="cb-drawer" data-testid="playground-options-drawer">
          <!-- Row 1: Scope (Topics · Who is asking · Include drafts) -->
          <div class="cb-drawer-row">
            <div class="gate-ctrl topic-pop-wrap" bind:this={topicWrapEl}>
              <span class="gate-lbl xs mut">Topics</span>
              <button
                type="button"
                class="topic-trigger xs"
                class:on={topicMenuOpen || selectedMemories.length > 0}
                aria-expanded={topicMenuOpen}
                aria-haspopup="listbox"
                data-testid="playground-topics-trigger"
                onclick={() => (topicMenuOpen = !topicMenuOpen)}
              >
                <span>{selectedMemories.length === 0 ? `All topics (${topicOptions.length})` : selectedTopicsSummary}</span>
                <span class="mut" aria-hidden="true">{topicMenuOpen ? '▴' : '▾'}</span>
              </button>

              {#if topicMenuOpen}
                <div class="topic-popover" role="listbox" aria-multiselectable="true" data-testid="playground-topics-popover">
                  {#if topicOptions.length > 6}
                    <input
                      type="search"
                      class="topic-search xs"
                      placeholder="Filter topics…"
                      aria-label="Filter topics"
                      bind:value={topicSearch}
                    />
                  {/if}
                  <button
                    type="button"
                    class="topic-opt xs"
                    class:sel={selectedMemories.length === 0}
                    onclick={() => {
                      clearSelectedMemories()
                      topicMenuOpen = false
                    }}
                  >
                    <span class="topic-chk" aria-hidden="true">{selectedMemories.length === 0 ? '✓' : ''}</span>
                    <span class="topic-name">All topics ({topicOptions.length})</span>
                    <span class="topic-cnt mono mut">{totalTopicNotes}</span>
                  </button>
                  <div class="topic-list">
                    {#each filteredTopicOptions as opt (opt.shard)}
                      {@const checked = selectedMemories.includes(opt.shard)}
                      <button
                        type="button"
                        class="topic-opt xs"
                        class:sel={checked}
                        data-testid={`topic-opt-${opt.shard}`}
                        onclick={() => toggleTopicMemory(opt.shard)}
                      >
                        <span class="topic-chk" aria-hidden="true">{checked ? '✓' : ''}</span>
                        <span class="topic-name">{opt.label}</span>
                        <span class="topic-cnt mono mut">{opt.count}</span>
                      </button>
                    {:else}
                      <div class="xs mut topic-empty">No matching topics</div>
                    {/each}
                  </div>
                </div>
              {/if}
            </div>

            <div class="gate-ctrl">
              <span class="gate-lbl xs mut">Who is asking</span>
              <div class="seg seg-sm" role="group" aria-label="Who can read these notes" data-testid="playground-clearance-seg">
                {#each CLEARANCE_TIERS as tier (tier.id)}
                  <button
                    type="button"
                    class:on={activeClearanceTier.id === tier.id}
                    aria-pressed={activeClearanceTier.id === tier.id}
                    title={tier.description}
                    onclick={() => (callerClearance = tier.level)}
                  >
                    {tier.label}
                  </button>
                {/each}
              </div>
            </div>

            <label
              class="pin-chk xs"
              data-testid="playground-spv-seg"
              title="Let AI also read notes that aren't locked on BSV yet"
            >
              <input type="checkbox" bind:checked={allowUnanchored} />
              <span class={allowUnanchored ? 'ink2' : 'mut'}>Include drafts</span>
            </label>
          </div>

          <!-- Row 2: Time & Output (From time · Answer style · Advanced) -->
          <div class="cb-drawer-row">
            <div class="gate-ctrl">
              <span class="gate-lbl xs mut">From time</span>
              <div class="seg seg-sm" role="group" aria-label="Point-in-time history" data-testid="playground-time-seg">
                <button
                  type="button"
                  class:on={timePreset === 'now'}
                  aria-pressed={timePreset === 'now'}
                  onclick={() => selectTimePreset('now')}
                >
                  Now
                </button>
                <button
                  type="button"
                  class:on={timePreset === '15m'}
                  aria-pressed={timePreset === '15m'}
                  title="Select latest Git commit per topic from 15 minutes ago"
                  onclick={() => selectTimePreset('15m')}
                >
                  15m
                </button>
                <button
                  type="button"
                  class:on={timePreset === '1h'}
                  aria-pressed={timePreset === '1h'}
                  title="Select latest Git commit per topic from 1 hour ago"
                  onclick={() => selectTimePreset('1h')}
                >
                  1h
                </button>
                <button
                  type="button"
                  class:on={timePreset === '24h'}
                  aria-pressed={timePreset === '24h'}
                  title="Select latest Git commit per topic from 24 hours ago"
                  onclick={() => selectTimePreset('24h')}
                >
                  24h
                </button>
                <button
                  type="button"
                  class:on={timePreset === 'custom'}
                  aria-pressed={timePreset === 'custom'}
                  title="Pick an exact date and time"
                  onclick={() => selectTimePreset('custom')}
                >
                  Pick…
                </button>
              </div>
              {#if timePreset === 'custom'}
                <input
                  type="datetime-local"
                  class="dt-in xs mono"
                  aria-label="As of date and time"
                  data-testid="playground-asof-input"
                  bind:value={customDateTimeLocal}
                />
              {/if}
              {#if effectiveAsOfUnix > 0}
                <span
                  class="commits-pill xs mono"
                  class:amber={previewCommits.length === 0 && !commitsPreviewLoading}
                  data-testid="playground-commits-badge"
                  title={previewCommits.length > 0
                    ? previewCommits.map((c) => `${c.memory}@${c.shortHash} (seq #${c.seq})`).join('\n')
                    : 'No commits existed at or before this timestamp'}
                >
                  {commitsPreviewLoading
                    ? '…'
                    : timePreset === 'custom'
                      ? `${previewCommits.length}/${previewTotalCandidates}`
                      : `${previewCommits.length}/${previewTotalCandidates} ${previewCommits.length === 1 ? 'commit' : 'commits'}`}
                </span>
              {/if}
            </div>

            <div class="gate-ctrl">
              <span class="gate-lbl xs mut">Answer style</span>
              <div class="seg seg-sm" role="group" aria-label="Answer style" data-testid="playground-style-seg">
                <button
                  type="button"
                  class:on={outputChoice === 'natural'}
                  aria-pressed={outputChoice === 'natural'}
                  title="Rephrase naturally (checked by Epistemic-Drift Gate) or auto-apply output-rules"
                  onclick={() => (outputChoice = 'natural')}
                >
                  Natural
                </button>
                <button
                  type="button"
                  class:on={outputChoice === 'exact'}
                  aria-pressed={outputChoice === 'exact'}
                  title="Deterministic zero-drift exact sentences from your saved notes"
                  onclick={() => (outputChoice = 'exact')}
                >
                  Exact
                </button>
                <button
                  type="button"
                  class:on={outputChoice === 'bullets'}
                  aria-pressed={outputChoice === 'bullets'}
                  title="Deterministic zero-drift bullet list"
                  onclick={() => (outputChoice = 'bullets')}
                >
                  Bullets
                </button>
                <button
                  type="button"
                  class:on={outputChoice === 'table'}
                  aria-pressed={outputChoice === 'table'}
                  title="Deterministic zero-drift table"
                  onclick={() => (outputChoice = 'table')}
                >
                  Table
                </button>
                {#if developerMode}
                  <button
                    type="button"
                    class:on={outputChoice === 'json'}
                    aria-pressed={outputChoice === 'json'}
                    title="Deterministic zero-drift JSON array"
                    onclick={() => (outputChoice = 'json')}
                  >
                    JSON
                  </button>
                {/if}
              </div>
              {#if inspectedTurn?.presentation?.lockedByRule && inspectedTurn.appliedOutputRule}
                <button
                  type="button"
                  class="pf-link amber xs"
                  data-testid="locked-by-output-rules-badge"
                  onclick={() => onOpenMemory(inspectedTurn.appliedOutputRule!.shard, inspectedTurn.appliedOutputRule!.seq)}
                >
                  Locked by {prettyMemoryName(inspectedTurn.appliedOutputRule.shard)} →
                </button>
              {/if}
            </div>

            {#if !developerMode}
              <button
                type="button"
                class="pf-link xs"
                aria-expanded={advOptionsOpen}
                onclick={() => (advOptionsOpen = !advOptionsOpen)}
              >
                {advOptionsOpen ? 'Hide advanced ▾' : 'Advanced ▸'}
              </button>
            {/if}
          </div>

          <!-- Row 3: Advanced (Note source · Answer engine · Pin snapshot · Output rule) -->
          {#if advOptionsOpen || developerMode}
            <div class="cb-drawer-row">
              {#if boughtFacts.length > 0 || developerMode}
                <div class="gate-ctrl">
                  <span class="gate-lbl xs mut">Note source</span>
                  <div class="seg seg-sm" role="group" aria-label="Note scope">
                    <button type="button" class:on={scope === 'all'} aria-pressed={scope === 'all'} onclick={() => (scope = 'all')}>
                      All ({cleanFeed.length})
                    </button>
                    <button type="button" class:on={scope === 'mine'} aria-pressed={scope === 'mine'} onclick={() => (scope = 'mine')}>
                      Mine ({mineFacts.length})
                    </button>
                    <button type="button" class:on={scope === 'bought'} aria-pressed={scope === 'bought'} onclick={() => (scope = 'bought')}>
                      Bought ({boughtFacts.length})
                    </button>
                  </div>
                </div>
              {/if}

              <label class="pin-chk xs" data-testid="playground-pin-toggle" title="Use a pinned snapshot so results stay consistent">
                <input type="checkbox" bind:checked={pinnedSnapshot} />
                <span class={pinnedSnapshot ? 'ink2' : 'mut'}>Pin snapshot</span>
              </label>

              {#if onCreateOutputRule && !(inspectedTurn?.presentation?.lockedByRule && inspectedTurn.appliedOutputRule)}
                <button
                  type="button"
                  class="pf-link xs"
                  data-testid="create-output-rule-btn"
                  title="Save a reusable formatting rule in your output-rules notebook"
                  onclick={() => onCreateOutputRule()}
                >
                  + Output formatting rule
                </button>
              {/if}

              {#if developerMode}
                <button type="button" class="pf-link xs" onclick={onOpenDocksTab}>
                  <span
                    class="dot"
                    class:ok={dockSummary.live > 0 && dockSummary.needsAttention === 0}
                    class:warn={dockSummary.needsAttention > 0}
                  ></span>
                  Connected AI apps ({dockSummary.live} live) →
                </button>
              {/if}
            </div>
          {/if}
        </div>
      {/if}
    </header>

    <!-- Conversation Stream -->
    <div class="chat-stream" bind:this={chatScrollEl}>
      {#if turns.length === 0 && !pendingQuestion}
        <div class="chat-empty">
          <div class="ce-head">
            <h2>Ask your notes</h2>
            <p class="mut">
              Every answer cites your saved notes and creates a proof you can verify. Use <strong class="ink">Scope &amp; time</strong> above to pick topics, time-travel to an earlier commit, or test access rules.
            </p>
          </div>
          <div class="starter-grid">
            {#each starterPrompts as sp, idx (sp.prompt)}
              <button
                type="button"
                class="starter-card"
                disabled={asking}
                in:fly={panelFly({ y: 7, duration: 190, delay: Math.min(idx * 35, 140) })}
                onclick={() => void submitQuestion(undefined, sp.prompt)}
              >
                <div class="sc-top">
                  <span class="sc-lbl">{sp.label}</span>
                  {#if sp.tag === 'bought'}
                    <span class="xs ok mono">Bought</span>
                  {/if}
                </div>
                <span class="sc-q mut sm">{sp.prompt}</span>
              </button>
            {/each}
          </div>
        </div>
      {:else}
        <div class="turns">
          {#each turns as turn (turn.id)}
            {@const isFocused = inspectedTurn?.id === turn.id}
            {@const rView = getRenderView(turn.id)}
            <div class="turn-pair" data-testid="playground-turn" in:fly={panelFly({ y: 10, duration: 220 })}>
              <div class="user-msg">
                <div class="um-bubble">
                  <p>{turn.question}</p>
                </div>
              </div>

              <div
                class="assistant-bubble"
                class:focused={isFocused}
                onclick={() => (activeTurnId = turn.id)}
                role="presentation"
              >
                {#if rView === 'app'}
                  <div in:fade={crispFade(140)}>
                    <McpAppFrame
                      resourceUri={turn.mcpApp?.resourceUri || mcpAppResourceUri}
                      {turn}
                      {marketEnabled}
                      {theme}
                      focused={isFocused}
                      onFocus={() => (activeTurnId = turn.id)}
                      {onOpenMemory}
                      {onInspectReceipt}
                      onRememberFact={rememberFromMcpApp}
                      {onAskMarket}
                      onCopyReceipt={(tok) => void copyText(`receipt: ${tok}`, 'Receipt')}
                      onProtocolEvent={appendProtocolTrace}
                    />
                  </div>
                {:else if rView === 'cli'}
                  <div
                    class="cli-preview"
                    data-testid="cli-markdown-preview"
                    in:fade={crispFade(140)}
                  >
                    <pre class="mono">{buildCliMarkdownPreview(turn)}</pre>
                  </div>
                {:else}
                  <div
                    class="cli-preview"
                    data-testid="raw-json-preview"
                    in:fade={crispFade(140)}
                  >
                    <pre class="mono">{JSON.stringify(
                      {
                        grounded: turn.grounded,
                        verdict: turn.verdict,
                        callerClearance: turn.callerClearance,
                        allowUnanchored: turn.allowUnanchored,
                        hiddenByClearance: turn.hiddenByClearance,
                        blockedUnanchored: turn.blockedUnanchored,
                        modelLabel: turn.modelLabel,
                        receiptToken: turn.receiptToken,
                        citationsChecked: turn.citationsChecked,
                        citationsMined: turn.citationsMined,
                        sources: turn.sources,
                        toolTrace: turn.toolTrace
                      },
                      null,
                      2
                    )}</pre>
                  </div>
                {/if}

                <div class="bubble-format-bar">
                  <div class="bf-left">
                    {#if turn.receiptToken}
                      <button
                        type="button"
                        class="bf-btn bf-verify"
                        data-testid="turn-inspect-tamper-btn"
                        onclick={(e) => {
                          e.stopPropagation()
                          onInspectReceipt(turn.receiptToken!)
                        }}
                      >
                        View proof →
                      </button>
                    {/if}
                    {#if turn.grounded && turn.receiptToken}
                      <span class="bf-sep" aria-hidden="true">·</span>
                      {#if turn.derivedVertex}
                        <button
                          type="button"
                          class="bf-btn bf-saved"
                          data-testid="turn-saved-note-link"
                          onclick={(e) => {
                            e.stopPropagation()
                            onOpenMemory(turn.derivedVertex!.shard, turn.derivedVertex!.seq)
                          }}
                        >
                          Saved in {prettyMemoryName(turn.derivedVertex.shard)} →
                        </button>
                      {:else}
                        <button
                          type="button"
                          class="bf-btn bf-save"
                          data-testid="turn-save-as-note-btn"
                          disabled={savingDerivedTurnId === turn.id}
                          onclick={(e) => {
                            e.stopPropagation()
                            void saveTurnAsDerivedKnowledge(turn)
                          }}
                        >
                          {savingDerivedTurnId === turn.id ? 'Saving…' : 'Save as note'}
                        </button>
                      {/if}
                    {/if}
                    {#if (turn.hiddenByClearance ?? 0) > 0 && (turn.callerClearance ?? 25) < 80}
                      <button
                        type="button"
                        class="bf-btn bf-verify"
                        data-testid="turn-include-vault-btn"
                        disabled={asking}
                        onclick={(e) => {
                          e.stopPropagation()
                          void retryWithGates(turn.question, 80, turn.allowUnanchored)
                        }}
                      >
                        {turn.hiddenByClearance} {turn.hiddenByClearance === 1 ? 'note' : 'notes'} in Only Me · Include vault →
                      </button>
                    {/if}
                  </div>
                  {#if developerMode}
                    <div class="bf-right">
                      {#if rView === 'cli'}
                        <button
                          type="button"
                          class="bf-btn bf-copy"
                          onclick={(e) => {
                            e.stopPropagation()
                            void copyText(buildCliMarkdownPreview(turn), 'CLI markdown')
                          }}
                        >
                          Copy
                        </button>
                        <span class="bf-sep" aria-hidden="true">·</span>
                      {/if}
                      <div class="bf-group" role="group" aria-label="Answer preview format">
                        <button
                          type="button"
                          class="bf-btn"
                          class:on={rView === 'app'}
                          aria-pressed={rView === 'app'}
                          onclick={(e) => {
                            e.stopPropagation()
                            setRenderView(turn.id, 'app')
                          }}
                        >
                          MCP App
                        </button>
                        <span class="bf-sep" aria-hidden="true">·</span>
                        <button
                          type="button"
                          class="bf-btn"
                          class:on={rView === 'cli'}
                          aria-pressed={rView === 'cli'}
                          onclick={(e) => {
                            e.stopPropagation()
                            setRenderView(turn.id, 'cli')
                          }}
                        >
                          CLI Markdown
                        </button>
                        <span class="bf-sep" aria-hidden="true">·</span>
                        <button
                          type="button"
                          class="bf-btn"
                          class:on={rView === 'json'}
                          aria-pressed={rView === 'json'}
                          onclick={(e) => {
                            e.stopPropagation()
                            setRenderView(turn.id, 'json')
                          }}
                        >
                          Raw JSON
                        </button>
                      </div>
                    </div>
                  {/if}
                </div>
              </div>
            </div>
          {/each}

          {#if asking && pendingQuestion}
            <div class="turn-pair pending-turn" aria-live="polite" in:fly={panelFly({ y: 8, duration: 190 })}>
              <div class="user-msg">
                <div class="um-bubble">
                  <p>{pendingQuestion}</p>
                </div>
              </div>
              <div class="thinking-card">
                <span class="think-dot" aria-hidden="true"></span>
                <span class="shimmer-txt sm">
                  {activeTarget?.kind === 'connected'
                    ? `Asking ${activeTarget.label} against your notes…`
                    : mode === 'local'
                      ? 'Checking your saved notes and building proof…'
                      : 'Asking Live AI using your saved notes…'}
                </span>
              </div>
            </div>
          {/if}
        </div>
      {/if}
    </div>

    <!-- Bottom Composer -->
    <form class="chat-composer" onsubmit={(e) => void submitQuestion(e)}>
      <div class="composer-shell" class:recording={voiceListening}>
        <label class="sr-only" for="pg-chat-question">Ask a question about your notes</label>
        <input
          bind:this={questionInputEl}
          id="pg-chat-question"
          type="text"
          class="chat-in"
          bind:value={questionInput}
          placeholder={voiceListening
            ? 'Listening… speak your question'
            : activeTarget?.kind === 'connected'
              ? `Ask ${activeTarget.label} about your notes…`
              : 'Ask a question about your notes…'}
          disabled={asking}
        />

        <button
          type="button"
          class="voice-btn"
          class:listening={voiceListening}
          aria-label={voiceListening ? 'Stop voice dictation' : 'Dictate question by voice'}
          aria-pressed={voiceListening}
          title={voiceListening ? 'Stop dictation (Esc)' : 'Voice input (speech to text)'}
          data-testid="pg-voice-btn"
          disabled={asking}
          onclick={toggleVoiceInput}
        >
          {#if voiceListening}
            <span class="voice-eq" data-testid="pg-voice-eq" aria-hidden="true">
              <span></span>
              <span></span>
              <span></span>
              <span></span>
            </span>
            <span class="voice-lbl">Stop</span>
          {:else}
            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M12 2a3 3 0 0 0-3 3v7a3 3 0 0 0 6 0V5a3 3 0 0 0-3-3Z" />
              <path d="M19 10v2a7 7 0 0 1-14 0v-2" />
              <line x1="12" x2="12" y1="19" y2="22" />
            </svg>
          {/if}
        </button>

        <label class="sr-only" for="pg-ai-target">Choose connected AI</label>
        <select
          id="pg-ai-target"
          class="ai-target-sel"
          aria-label="Choose connected AI"
          data-testid="pg-ai-target-select"
          title="Choose which connected AI app or engine to test"
          value={activeTarget?.id ?? 'local-recall'}
          disabled={asking}
          onchange={(e) => {
            const val = e.currentTarget.value
            if (val === CONNECT_AI_SENTINEL) {
              e.currentTarget.value = activeTarget?.id ?? 'local-recall'
              onOpenAppsSheet()
              return
            }
            handleSelectAiTarget(val)
          }}
        >
          {#if connectedAiTargets.length > 0}
            <optgroup label="Connected AI apps">
              {#each connectedAiTargets as opt (opt.id)}
                <option value={opt.id}>{opt.label}</option>
              {/each}
            </optgroup>
          {/if}
          <optgroup label="Built-in">
            {#each builtinAiTargets as opt (opt.id)}
              <option value={opt.id}>{opt.label}</option>
            {/each}
          </optgroup>
          <option value={CONNECT_AI_SENTINEL}>+ Connect AI app…</option>
        </select>

        <button type="submit" class="btn-pri" disabled={asking || !questionInput.trim()}>
          {asking ? 'Thinking…' : 'Ask'}
        </button>
      </div>
    </form>
  </section>

  <!-- Collapsible Right-Side Answer Inspector -->
  {#if traceOpen}
    <aside class="trace-rail" aria-label="How this answer was built" data-testid="playground-trace-rail">
      <div class="tr-head">
        <div class="tr-title">
          <span class="kicker">How it answered</span>
          {#if inspectedTurn}
            <span class="mut xs mono">
              {inspectedTurn.grounded ? `${inspectedFactualCount} ${inspectedFactualCount === 1 ? 'note' : 'notes'} cited` : '0 matched'}
            </span>
          {/if}
        </div>
        {#if inspectedTurn?.receiptToken}
          <div class="tr-acts">
            <button
              type="button"
              class="link-act"
              disabled={proving}
              onclick={() => void exportTurnReceipt(inspectedTurn)}
            >
              {proving ? '…' : 'Download proof'}
            </button>
            <button type="button" class="link-act amber" onclick={() => onInspectReceipt(inspectedTurn.receiptToken!)}>
              View proof →
            </button>
          </div>
        {/if}
      </div>

      {#if !inspectedTurn}
        <div class="empty-trace xs mut">
          Ask a question on the left to see which notes were used and how the proof was built.
        </div>
      {:else}
        {#if inspectedTurn.grounded && inspectedTurn.receiptToken}
          <div class="tr-save-bar">
            {#if inspectedTurn.derivedVertex}
              <button
                type="button"
                class="save-done-btn xs"
                data-testid="derived-saved-link"
                onclick={() => onOpenMemory(inspectedTurn.derivedVertex!.shard, inspectedTurn.derivedVertex!.seq)}
              >
                <span class="ok">Saved to my notes</span>
                <span class="mono mut">→ {prettyMemoryName(inspectedTurn.derivedVertex.shard)}</span>
              </button>
            {:else}
              <span class="xs mut">Save this answer as a note</span>
              <button
                type="button"
                class="save-kn-btn"
                data-testid="save-derived-btn"
                disabled={savingDerivedTurnId === inspectedTurn.id}
                onclick={() => void saveTurnAsDerivedKnowledge(inspectedTurn)}
              >
                {savingDerivedTurnId === inspectedTurn.id ? 'Saving…' : 'Save to my notes'}
              </button>
            {/if}
          </div>
        {/if}

        {#if (inspectedTurn.hiddenByClearance ?? 0) > 0 || (inspectedTurn.blockedUnanchored ?? 0) > 0}
          <div class="gate-notice" data-testid="trace-gate-notice">
            {#if (inspectedTurn.hiddenByClearance ?? 0) > 0}
              <div class="gn-row">
                <span class="xs amber">
                  <strong>{inspectedTurn.hiddenByClearance}</strong> {inspectedTurn.hiddenByClearance === 1 ? 'note' : 'notes'} hidden above {clearanceTierForLevel(inspectedTurn.callerClearance ?? 25).label} access
                </span>
                {#if (inspectedTurn.callerClearance ?? 25) < 80}
                  <button
                    type="button"
                    class="link-act amber xs"
                    disabled={asking}
                    onclick={() => void retryWithGates(inspectedTurn.question, 80, inspectedTurn.allowUnanchored)}
                  >
                    Include Only Me notes →
                  </button>
                {/if}
              </div>
            {/if}
            {#if (inspectedTurn.blockedUnanchored ?? 0) > 0}
              <div class="gn-row">
                <span class="xs amber">
                  <strong>{inspectedTurn.blockedUnanchored}</strong> unlocked {inspectedTurn.blockedUnanchored === 1 ? 'draft' : 'drafts'} skipped
                </span>
                {#if !inspectedTurn.allowUnanchored}
                  <button
                    type="button"
                    class="link-act amber xs"
                    disabled={asking}
                    onclick={() => void retryWithGates(inspectedTurn.question, inspectedTurn.callerClearance, true)}
                  >
                    Include drafts →
                  </button>
                {/if}
              </div>
            {/if}
          </div>
        {/if}

        {#if inspectedTurn.appliedOutputRule}
          <div class="recalled-list" data-testid="trace-output-rule">
            <button
              type="button"
              class="rec-item"
              onclick={() => onOpenMemory(inspectedTurn.appliedOutputRule!.shard, inspectedTurn.appliedOutputRule!.seq)}
            >
              <div class="ri-top">
                <strong class="ri-name amber">
                  Formatting rule applied · {prettyMemoryName(inspectedTurn.appliedOutputRule.shard)} #{inspectedTurn.appliedOutputRule.seq}
                </strong>
                <span class="xs" class:ok={inspectedTurn.appliedOutputRule.settled} class:amber={!inspectedTurn.appliedOutputRule.settled}>
                  {inspectedTurn.appliedOutputRule.settled ? 'Locked' : 'Draft'}
                </span>
              </div>
              {#if inspectedTurn.appliedOutputRule.snippet}
                <p class="ri-snip">{firstLine(inspectedTurn.appliedOutputRule.snippet, 96)}</p>
              {/if}
            </button>
          </div>
        {/if}

        {#if (inspectedTurn.asOfUnix ?? 0) > 0}
          <div class="commit-snap-box" data-testid="trace-commit-snapshot">
            <div class="cs-head xs">
              <strong class="amber">As of {formatShortAsOf(inspectedTurn.asOfUnix!)}</strong>
              <span class="mono mut">
                {inspectedTurn.resolvedCommits?.length ?? 0} {(inspectedTurn.resolvedCommits?.length ?? 0) === 1 ? 'commit' : 'commits'}
              </span>
            </div>
            {#if inspectedTurn.resolvedCommits && inspectedTurn.resolvedCommits.length > 0}
              <div class="cs-tags">
                {#each inspectedTurn.resolvedCommits as rc (rc.memory)}
                  <span class="cs-tag xs mono" title={`${rc.memory} @ ${rc.commitHash} (seq #${rc.seq})`}>
                    {prettyMemoryName(rc.memory)}@{rc.shortHash}
                  </span>
                {/each}
              </div>
            {:else}
              <span class="xs mut">No topic commits existed at or before this time.</span>
            {/if}
          </div>
        {/if}

        <!-- 1. Cited Notes -->
        <div class="recalled-list">
          {#each displayedTraceFragments as frag, idx (`${inspectedTurn.id}-${frag.shard}#${frag.seq}`)}
            <button
              type="button"
              class="rec-item"
              in:fly={panelFly({ y: 6, duration: 180, delay: Math.min(idx * 32, 160) })}
              onclick={() => onOpenMemory(frag.shard, frag.seq)}
            >
              <div class="ri-top">
                <strong class="ri-name">{prettyMemoryName(frag.shard)} <span class="mut xs mono">#{frag.seq}</span></strong>
                <span class="ri-meta">
                  {#if frag.matchMode}
                    <span
                      class="ri-mode xs mono"
                      class:ri-mode-vec={frag.matchMode === 'semantic' || frag.matchMode === 'hybrid'}
                      title={frag.vectorScore ? `Vector similarity ${Math.round(frag.vectorScore * 100)}%` : `Matched via ${frag.matchMode}`}
                    >
                      {formatMatchModeBadge(frag.matchMode, frag.vectorScore)}
                    </span>
                  {/if}
                  <span class="xs" class:ok={frag.settled} class:amber={!frag.settled}>
                    {frag.settled ? 'Locked' : 'Draft'}
                  </span>
                </span>
              </div>
              <p class="ri-snip">{firstLine(frag.text, 96)}</p>
            </button>
          {:else}
            <div class="empty-trace xs mut">
              No matching notes found ({clearanceTierForLevel(inspectedTurn.callerClearance ?? 25).label} access · {inspectedTurn.allowUnanchored ? 'including drafts' : 'locked only'}).
            </div>
          {/each}
        </div>

        <!-- 2. Expandable Proof & Derivation -->
        {#if inspectedTurn.derivationSteps && inspectedTurn.derivationSteps.length > 0}
          <div class="deriv-box">
            <button
              type="button"
              class="deriv-toggle"
              data-testid="trace-derivation-toggle"
              aria-expanded={showDerivationTree}
              onclick={() => (showDerivationTree = !showDerivationTree)}
            >
              <span class="xs">
                <strong>Why?</strong> · {inspectedTurn.derivationSteps.length}-step derivation
                {#if inspectedTurn.proofMode === 'zk_private'}
                  <span class="ok"> · Private ZK</span>
                {/if}
              </span>
              <span class="mut xs">{showDerivationTree ? '▾' : '▸'}</span>
            </button>
            {#if showDerivationTree}
              <div class="deriv-tree" data-testid="trace-derivation-tree">
                {#each inspectedTurn.derivationSteps as ds (ds.step)}
                  <div class="deriv-step">
                    <div class="ds-top mono xs">
                      <span class="amber ds-rule">#{ds.step} · {ds.rule}</span>
                      <span class="ds-meta" class:ok={ds.causalClosed} class:bad={!ds.causalClosed}>
                        {ds.premiseBlock ? `Block #${ds.premiseBlock.toLocaleString()}` : 'τ'} · {ds.causalClosed ? 'causal ✓' : 'causal ✗'}
                      </span>
                    </div>
                    <div class="xs mut">Premise: <span class="ink2 mono">{ds.premiseRef}</span></div>
                    <div class="xs ink2">→ {ds.conclusion}</div>
                  </div>
                {/each}
              </div>
            {/if}
          </div>
        {/if}

        <!-- 3. Expandable Protocol & Automaton Log -->
        {#if (inspectedTurn.automatonSteps && inspectedTurn.automatonSteps.length > 0) || (inspectedTurn.toolTrace && inspectedTurn.toolTrace.length > 0)}
          <div class="deriv-box">
            <button
              type="button"
              class="deriv-toggle"
              data-testid="trace-protocol-toggle"
              aria-expanded={showProtocolLog}
              onclick={() => (showProtocolLog = !showProtocolLog)}
            >
              <span class="xs">Protocol &amp; automaton log ({inspectedTurn.toolTrace?.length ?? 0})</span>
              <span class="mut xs">{showProtocolLog ? '▾' : '▸'}</span>
            </button>
            {#if showProtocolLog}
              {#if inspectedTurn.automatonSteps && inspectedTurn.automatonSteps.length > 0}
                <div class="auto-strip" data-testid="trace-automaton-bar">
                  <div class="auto-nodes mono xs">
                    {#each inspectedTurn.automatonSteps as st, sIdx (st.state)}
                      {#if sIdx > 0}<span class="mut2" aria-hidden="true">→</span>{/if}
                      <span
                        class="auto-node"
                        class:ok={st.status === 'done'}
                        class:amber={st.status === 'active'}
                        class:bad={st.status === 'rejected'}
                        title={st.detail}
                      >
                        {st.label}
                      </span>
                    {/each}
                  </div>
                </div>
              {/if}
              {#if inspectedTurn.toolTrace && inspectedTurn.toolTrace.length > 0}
                <div class="trace-steps">
                  {#each inspectedTurn.toolTrace as step, idx (`${inspectedTurn.id}-${idx}-${step.tool}`)}
                    {@const isGateStep = step.tool === 'spv-gate' || step.tool === 'clearance-gate'}
                    <div class="ts-row" class:gate-step={isGateStep}>
                      <span class="ts-tool mono" class:amber={isGateStep && /blocked|hidden/i.test(step.detail)}>{step.tool}</span>
                      <span class="ts-ms mono num mut">{step.ms}ms</span>
                      <span class="ts-det xs mut">{step.detail}</span>
                    </div>
                  {/each}
                </div>
              {/if}
            {/if}
          </div>
        {/if}
      {/if}
    </aside>
  {/if}
</div>

<style>
  .sr-only {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip: rect(0 0 0 0);
    white-space: nowrap;
  }
  .chat-layout {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: 1rem;
    align-items: start;
    max-width: 880px;
    margin: 0 auto;
  }
  .chat-layout.trace-open {
    max-width: none;
    grid-template-columns: minmax(0, 1fr) 320px;
  }
  .chat-main {
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: var(--radius);
    display: flex;
    flex-direction: column;
    min-height: 580px;
    max-height: calc(100vh - 168px);
    overflow: hidden;
  }
  .chat-main.pop-open {
    overflow: visible;
  }
  .scope-inline-wrap {
    display: inline-flex;
    align-items: center;
    gap: 0.24rem;
  }
  .inline-scope-pill {
    background: none;
    border: 0;
    padding: 0.04rem 0.22rem;
    border-radius: 4px;
    font: inherit;
    color: var(--mut);
    cursor: pointer;
    transition: color 130ms var(--ease), background-color 130ms var(--ease);
  }
  .inline-scope-pill:hover {
    color: var(--ink);
    background: var(--surf2);
  }
  .inline-scope-pill.active {
    color: var(--amber);
    font-weight: 600;
  }
  .mini-clear {
    background: none;
    border: 0;
    padding: 0 0.2rem;
    font-size: 12px;
    line-height: 1;
    color: var(--mut);
    cursor: pointer;
    border-radius: 3px;
  }
  .mini-clear:hover {
    color: var(--ink);
    background: var(--surf2);
  }
  .topic-pop-wrap {
    position: relative;
  }
  .topic-trigger {
    display: inline-flex;
    align-items: center;
    gap: 0.38rem;
    background: var(--surf2);
    border: 1px solid var(--line);
    border-radius: 6px;
    padding: 0.2rem 0.52rem;
    color: var(--ink2);
    font-weight: 500;
    cursor: pointer;
    white-space: nowrap;
    transition: border-color 140ms var(--ease), color 140ms var(--ease);
  }
  .topic-trigger:hover {
    color: var(--ink);
    border-color: var(--line2);
  }
  .topic-trigger.on {
    color: var(--ink);
    border-color: var(--amber-line);
  }
  .topic-popover {
    position: absolute;
    top: calc(100% + 5px);
    left: 0;
    z-index: 60;
    width: 228px;
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: 8px;
    padding: 0.32rem;
    box-shadow: 0 10px 28px rgba(0, 0, 0, 0.26);
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
  }
  .topic-search {
    width: 100%;
    box-sizing: border-box;
    background: var(--surf2);
    border: 1px solid var(--line);
    border-radius: 5px;
    padding: 0.24rem 0.44rem;
    color: var(--ink);
    margin-bottom: 0.14rem;
  }
  .topic-list {
    display: flex;
    flex-direction: column;
    gap: 0.12rem;
    max-height: 196px;
    overflow-y: auto;
  }
  .topic-opt {
    display: flex;
    align-items: center;
    gap: 0.38rem;
    width: 100%;
    background: transparent;
    border: 0;
    border-radius: 5px;
    padding: 0.26rem 0.42rem;
    color: var(--ink2);
    cursor: pointer;
    text-align: left;
  }
  .topic-opt:hover {
    background: var(--row-hover);
    color: var(--ink);
  }
  .topic-opt.sel {
    color: var(--ink);
    font-weight: 600;
  }
  .topic-chk {
    width: 13px;
    color: var(--amber);
    font-weight: 700;
    flex-shrink: 0;
  }
  .topic-name {
    flex: 1;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .topic-cnt {
    font-size: 10.5px;
    flex-shrink: 0;
  }
  .topic-empty {
    padding: 0.35rem 0.45rem;
  }
  .dt-in {
    background: var(--surf2);
    border: 1px solid var(--line);
    border-radius: 6px;
    padding: 0.1rem 0.28rem;
    font-size: 10.5px;
    color: var(--ink);
    height: 23px;
    width: 142px;
  }
  .commits-pill {
    color: var(--mut);
    background: var(--surf2);
    border: 1px solid var(--line);
    border-radius: 5px;
    padding: 0.1rem 0.34rem;
    font-size: 10.5px;
    white-space: nowrap;
  }
  .commit-snap-box {
    display: flex;
    flex-direction: column;
    gap: 0.32rem;
    padding: 0.52rem 0.85rem;
    border-bottom: 1px solid var(--line);
    background: var(--surf2);
  }
  .cs-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.4rem;
  }
  .cs-tags {
    display: flex;
    flex-wrap: wrap;
    gap: 0.26rem;
  }
  .cs-tag {
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 4px;
    padding: 0.08rem 0.36rem;
    color: var(--ink2);
  }
  .bar-toggle {
    background: transparent;
    border: 1px solid var(--line2);
    border-radius: 6px;
    padding: 0.24rem 0.62rem;
    font-size: 12px;
    font-weight: 500;
    color: var(--ink2);
    cursor: pointer;
    white-space: nowrap;
    transition: border-color 140ms var(--ease), color 140ms var(--ease), background-color 140ms var(--ease);
  }
  .bar-toggle:hover {
    color: var(--ink);
    border-color: var(--ink2);
  }
  .bar-toggle.on {
    background: var(--surf2);
    color: var(--ink);
    border-color: var(--amber-line);
  }
  .cb-drawer {
    display: flex;
    flex-direction: column;
    gap: 0.55rem;
    padding-top: 0.6rem;
    border-top: 1px solid var(--line);
  }
  .cb-drawer-row {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 0.42rem 0.56rem;
  }
  .pf-link {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    background: none;
    border: 0;
    padding: 0;
    color: var(--mut);
    cursor: pointer;
    margin-left: auto;
  }
  .pf-link:hover {
    color: var(--ink);
  }
  .dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--mut);
    opacity: 0.5;
    flex-shrink: 0;
  }
  .dot.ok {
    background: var(--ok);
    opacity: 1;
  }
  .dot.warn {
    background: var(--amber);
    opacity: 1;
  }
  .mini-act {
    background: none;
    border: 1px solid var(--line2);
    border-radius: 4px;
    padding: 0.1rem 0.42rem;
    font-size: 11px;
    color: var(--amber);
    cursor: pointer;
  }
  .mini-act:hover:not(:disabled) {
    border-color: var(--amber);
  }
  .chat-bar {
    display: flex;
    flex-direction: column;
    gap: 0.48rem;
    padding: 0.62rem 0.95rem;
    border-bottom: 1px solid var(--line);
  }
  .cb-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 0.55rem;
  }
  .gate-ctrl {
    display: inline-flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 0.42rem;
  }
  .gate-lbl {
    font-weight: 500;
    white-space: nowrap;
  }
  .pin-chk {
    display: inline-flex;
    align-items: center;
    gap: 0.32rem;
    cursor: pointer;
    user-select: none;
  }
  .pin-chk input {
    accent-color: var(--amber);
    margin: 0;
  }
  .auto-strip {
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    padding: 0.55rem 0.85rem;
    border-bottom: 1px solid var(--line);
    background: var(--surf2);
  }
  .auto-nodes {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 0.28rem;
  }
  .auto-node {
    font-weight: 600;
  }
  .deriv-box {
    border-bottom: 1px solid var(--line);
  }
  .deriv-toggle {
    width: 100%;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    background: transparent;
    border: 0;
    padding: 0.52rem 0.85rem;
    color: var(--ink2);
    cursor: pointer;
    text-align: left;
  }
  .deriv-toggle:hover {
    background: var(--row-hover);
  }
  .deriv-tree {
    display: flex;
    flex-direction: column;
    gap: 0.42rem;
    padding: 0 0.85rem 0.65rem;
  }
  .deriv-step {
    display: flex;
    flex-direction: column;
    gap: 0.18rem;
    padding: 0.48rem 0.6rem;
    background: var(--surf2);
    border: 1px solid var(--line);
    border-radius: 6px;
  }
  .ds-top {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.14rem 0.5rem;
  }
  .ds-rule {
    word-break: break-word;
  }
  .ds-meta {
    white-space: nowrap;
    font-size: 10.5px;
  }
  .bad {
    color: var(--bad);
  }
  .mut {
    color: var(--mut);
  }
  .mut2 {
    color: var(--mut2);
  }
  .ink2 {
    color: var(--ink2);
  }
  .cb-left {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 0.45rem;
  }
  .cb-title {
    font-size: 13.5px;
    font-weight: 600;
  }
  .cb-controls {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 0.5rem;
  }
  .ink {
    color: var(--ink);
    font-weight: 600;
  }
  .seg {
    display: inline-flex;
    background: var(--surf2);
    border: 1px solid var(--line);
    border-radius: 6px;
    padding: 2px;
  }
  .seg button {
    background: none;
    border: 0;
    padding: 0.22rem 0.56rem;
    border-radius: 4px;
    font-size: 11.5px;
    color: var(--mut);
    cursor: pointer;
    white-space: nowrap;
    transition: background-color 140ms var(--ease), color 140ms var(--ease), transform 110ms var(--ease);
  }
  .seg button:hover {
    color: var(--ink);
  }
  .seg button:active {
    transform: scale(0.97);
  }
  .seg-sm button {
    padding: 0.13rem 0.38rem;
    font-size: 11px;
  }
  .seg button.on {
    background: var(--surf);
    color: var(--ink);
    font-weight: 600;
    box-shadow: 0 1px 2px rgba(0, 0, 0, 0.14);
  }
  .chat-stream {
    flex: 1;
    overflow-y: auto;
    padding: 1rem 1.05rem;
    display: flex;
    flex-direction: column;
    gap: 1rem;
  }
  .chat-empty {
    margin: auto 0;
    display: flex;
    flex-direction: column;
    gap: 1rem;
    max-width: 680px;
  }
  .ce-head h2 {
    margin: 0 0 0.35rem;
    font-size: 17px;
    font-weight: 600;
  }
  .ce-head p {
    margin: 0;
    font-size: 13px;
    line-height: 1.5;
  }
  .starter-grid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 0.6rem;
  }
  .starter-card {
    text-align: left;
    background: var(--surf2);
    border: 1px solid var(--line);
    border-radius: var(--radius);
    padding: 0.68rem 0.8rem;
    cursor: pointer;
    display: flex;
    flex-direction: column;
    gap: 0.28rem;
    transition:
      border-color 160ms var(--ease),
      background-color 160ms var(--ease),
      transform 150ms var(--ease);
  }
  .starter-card:hover:not(:disabled) {
    border-color: var(--amber);
    transform: translateY(-1px);
  }
  .starter-card:active:not(:disabled) {
    transform: scale(0.985);
  }
  .thinking-card {
    display: inline-flex;
    align-items: center;
    gap: 0.55rem;
    align-self: flex-start;
    padding: 0.58rem 0.85rem;
    background: var(--surf2);
    border: 1px solid var(--line);
    border-radius: 10px 10px 10px 2px;
  }
  .think-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--amber);
    flex-shrink: 0;
    animation: nektar-sonar 1.4s cubic-bezier(0.22, 1, 0.36, 1) infinite;
  }
  .shimmer-txt {
    display: inline-block;
    background: linear-gradient(90deg, var(--mut) 0%, var(--ink) 46%, var(--mut) 92%);
    background-size: 200% 100%;
    -webkit-background-clip: text;
    background-clip: text;
    color: transparent;
    animation: nektar-shimmer 2.1s linear infinite;
  }
  .sc-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.4rem;
  }
  .sc-lbl {
    font-size: 12.5px;
    font-weight: 600;
    color: var(--ink);
  }
  .sc-q {
    color: var(--mut);
    line-height: 1.38;
  }
  .turns {
    display: flex;
    flex-direction: column;
    gap: 1rem;
  }
  .turn-pair {
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
  }
  .user-msg {
    display: flex;
    justify-content: flex-end;
  }
  .um-bubble {
    max-width: 82%;
    background: var(--surf2);
    border: 1px solid var(--line);
    border-radius: 10px 10px 2px 10px;
    padding: 0.55rem 0.8rem;
  }
  .um-bubble p {
    margin: 0;
    font-size: 13.5px;
    line-height: 1.45;
  }
  .assistant-bubble {
    position: relative;
    width: 100%;
    max-width: 88%;
    background: var(--surf2);
    border: 1px solid var(--line);
    border-radius: 10px 10px 10px 2px;
  }
  .cli-preview {
    padding: 0.65rem 0.85rem 0.25rem;
    overflow-x: auto;
  }
  .cli-preview pre {
    margin: 0;
    font-size: 12px;
    line-height: 1.5;
    white-space: pre-wrap;
    word-break: break-word;
    color: var(--ink);
  }
  .bubble-format-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 0.45rem;
    padding: 0.34rem 0.85rem 0.45rem;
    border-top: 1px solid var(--line);
    background: var(--bg-deep);
    opacity: 0.85;
    transition: opacity 150ms var(--ease);
  }
  .assistant-bubble:hover .bubble-format-bar,
  .assistant-bubble:focus-within .bubble-format-bar {
    opacity: 1;
  }
  .bf-left,
  .bf-right {
    display: inline-flex;
    align-items: center;
    gap: 0.32rem;
  }
  .bf-group {
    display: inline-flex;
    align-items: center;
    gap: 0.28rem;
  }
  .bf-btn {
    background: none;
    border: 0;
    padding: 1px 2px;
    font-family: var(--sans);
    font-size: 11px;
    font-weight: 400;
    color: var(--mut);
    cursor: pointer;
    white-space: nowrap;
    transition: color 130ms var(--ease);
  }
  .bf-btn:hover {
    color: var(--ink);
  }
  .bf-btn.on {
    color: var(--ink2);
    font-weight: 600;
  }
  .bf-btn.bf-verify {
    color: var(--amber);
    font-weight: 600;
  }
  .bf-btn.bf-verify:hover {
    text-decoration: underline;
    text-underline-offset: 2px;
  }
  .bf-btn.bf-save {
    color: var(--ink2);
    font-weight: 500;
  }
  .bf-btn.bf-save:hover:not(:disabled) {
    color: var(--ink);
    text-decoration: underline;
    text-underline-offset: 2px;
  }
  .bf-btn.bf-saved {
    color: var(--ok);
    font-weight: 600;
  }
  .bf-btn.bf-saved:hover {
    text-decoration: underline;
    text-underline-offset: 2px;
  }
  .bf-sep {
    font-size: 10px;
    color: var(--mut);
    opacity: 0.45;
    user-select: none;
  }
  .chat-composer {
    padding: 0.68rem 0.9rem;
    border-top: 1px solid var(--line);
    background: var(--surf2);
  }
  .composer-shell {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: 9px;
    padding: 0.28rem 0.32rem 0.28rem 0.78rem;
    transition: border-color 140ms var(--ease), box-shadow 140ms var(--ease);
  }
  .composer-shell:focus-within {
    border-color: var(--amber);
    box-shadow: 0 0 0 2px var(--amber-soft);
  }
  .composer-shell.recording {
    border-color: var(--bad);
    box-shadow: 0 0 0 2px rgba(220, 38, 38, 0.16);
    animation: pg-rec-halo 1.9s ease-in-out infinite;
  }
  .chat-in {
    flex: 1;
    min-width: 0;
    background: transparent;
    border: 0;
    padding: 0.42rem 0.25rem 0.42rem 0;
    color: var(--ink);
    font-size: 13.5px;
  }
  .chat-in:focus {
    outline: none;
  }
  .voice-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 0.34rem;
    height: 30px;
    min-width: 30px;
    padding: 0 0.42rem;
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
  .voice-btn:hover:not(:disabled) {
    color: var(--ink);
    background: var(--surf2);
  }
  .voice-btn.listening {
    color: var(--bad);
    background: rgba(220, 38, 38, 0.12);
    padding: 0 0.56rem;
  }
  .voice-btn:disabled {
    opacity: 0.45;
    cursor: default;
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
    animation: pg-eq-bounce 780ms ease-in-out infinite;
  }
  .voice-eq span:nth-child(1) { animation-delay: 0ms; }
  .voice-eq span:nth-child(2) { animation-delay: 140ms; }
  .voice-eq span:nth-child(3) { animation-delay: 280ms; }
  .voice-eq span:nth-child(4) { animation-delay: 90ms; }
  @keyframes pg-eq-bounce {
    0%, 100% { transform: scaleY(0.28); opacity: 0.72; }
    50% { transform: scaleY(1); opacity: 1; }
  }
  @keyframes pg-rec-halo {
    0%, 100% { box-shadow: 0 0 0 2px rgba(220, 38, 38, 0.16); }
    50% { box-shadow: 0 0 0 4px rgba(220, 38, 38, 0.24); }
  }
  @media (prefers-reduced-motion: reduce) {
    .composer-shell.recording,
    .voice-eq span {
      animation: none;
    }
  }
  .voice-lbl {
    white-space: nowrap;
  }
  .ai-target-sel {
    field-sizing: content;
    min-width: 78px;
    max-width: 148px;
    background: transparent;
    border: 0;
    border-left: 1px solid var(--line);
    border-radius: 0;
    color: var(--mut);
    font-size: 12px;
    font-weight: 500;
    padding: 0.28rem 0.35rem 0.28rem 0.55rem;
    text-overflow: ellipsis;
    cursor: pointer;
    flex-shrink: 0;
    outline: none;
    transition: color 130ms var(--ease);
  }
  .ai-target-sel:hover,
  .ai-target-sel:focus-visible {
    color: var(--ink);
  }
  .ai-target-sel option,
  .ai-target-sel optgroup {
    background: var(--surf);
    color: var(--ink);
  }
  .btn-pri {
    background: var(--amber);
    color: var(--on-amber);
    border: 0;
    border-radius: 6px;
    padding: 0.44rem 0.92rem;
    font-size: 13px;
    font-weight: 600;
    cursor: pointer;
    white-space: nowrap;
    flex-shrink: 0;
    transition: filter 140ms var(--ease), transform 110ms var(--ease);
  }
  .btn-pri:hover:not(:disabled) {
    filter: brightness(1.06);
  }
  .btn-pri:active:not(:disabled) {
    transform: scale(0.97);
  }
  .btn-pri:disabled {
    opacity: 0.5;
    cursor: default;
  }
  .trace-rail {
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: var(--radius);
    display: flex;
    flex-direction: column;
    overflow: hidden;
  }
  .tr-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 0.32rem 0.5rem;
    padding: 0.62rem 0.85rem;
    border-bottom: 1px solid var(--line);
  }
  .tr-title {
    display: flex;
    align-items: baseline;
    gap: 0.4rem;
    white-space: nowrap;
  }
  .tr-acts {
    display: flex;
    align-items: center;
    gap: 0.6rem;
  }
  .kicker {
    font-size: 10.5px;
    font-weight: 700;
    letter-spacing: 0.06em;
    color: var(--mut);
  }
  .link-act {
    background: none;
    border: 0;
    padding: 0;
    color: var(--mut);
    font-size: 12px;
    font-weight: 500;
    cursor: pointer;
    white-space: nowrap;
  }
  .link-act:hover:not(:disabled) {
    color: var(--ink);
  }
  .link-act.amber {
    color: var(--amber);
  }
  .empty-trace {
    padding: 0.9rem;
    line-height: 1.5;
  }
  .tr-save-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    padding: 0.52rem 0.85rem;
    border-bottom: 1px solid var(--line);
    background: var(--surf2);
  }
  .save-kn-btn {
    background: transparent;
    border: 1px solid var(--amber-line);
    border-radius: 5px;
    padding: 0.22rem 0.56rem;
    font-size: 11.5px;
    font-weight: 600;
    color: var(--amber);
    cursor: pointer;
    white-space: nowrap;
    transition: background-color 140ms var(--ease), border-color 140ms var(--ease);
  }
  .save-kn-btn:hover:not(:disabled) {
    background: var(--amber-soft);
    border-color: var(--amber);
  }
  .save-kn-btn:disabled {
    opacity: 0.55;
    cursor: default;
  }
  .save-done-btn {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.45rem;
    width: 100%;
    background: none;
    border: 0;
    padding: 0;
    text-align: left;
    cursor: pointer;
  }
  .save-done-btn:hover .mono {
    color: var(--ink);
  }
  .gate-notice {
    display: flex;
    flex-direction: column;
    gap: 0.4rem;
    padding: 0.58rem 0.85rem;
    border-bottom: 1px solid var(--line);
    background: var(--amber-soft);
  }
  .gn-row {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 0.22rem;
    line-height: 1.4;
  }
  .trace-steps {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
    padding: 0.7rem 0.85rem;
    border-bottom: 1px solid var(--line);
  }
  .ts-row {
    display: grid;
    grid-template-columns: auto 1fr;
    gap: 0.1rem 0.45rem;
    align-items: baseline;
  }
  .ts-tool {
    font-size: 11.5px;
    font-weight: 600;
    color: var(--ink);
  }
  .ts-tool.amber {
    color: var(--amber);
  }
  .ts-ms {
    justify-self: end;
    font-size: 11px;
  }
  .ts-det {
    grid-column: 1 / -1;
    line-height: 1.35;
  }
  .recalled-list {
    display: flex;
    flex-direction: column;
    padding: 0.55rem;
    gap: 0.45rem;
    max-height: 400px;
    overflow-y: auto;
  }
  .rec-item {
    text-align: left;
    background: var(--surf2);
    border: 1px solid var(--line);
    border-radius: 6px;
    padding: 0.55rem 0.68rem;
    cursor: pointer;
    display: flex;
    flex-direction: column;
    gap: 0.22rem;
    transition: border-color 140ms var(--ease), transform 140ms var(--ease);
  }
  .rec-item:hover {
    border-color: var(--line2);
    transform: translateY(-1px);
  }
  .rec-item:active {
    transform: scale(0.985);
  }
  .ri-top {
    display: flex;
    justify-content: space-between;
    align-items: baseline;
    gap: 0.4rem;
  }
  .ri-meta {
    display: inline-flex;
    align-items: baseline;
    gap: 0.35rem;
    white-space: nowrap;
  }
  .ri-mode {
    font-size: 10px;
    padding: 0.05rem 0.32rem;
    border-radius: 4px;
    border: 1px solid var(--line);
    color: var(--mut);
    background: var(--surf);
  }
  .ri-mode-vec {
    border-color: var(--amber-line);
    color: var(--amber);
    background: var(--amber-soft);
  }
  .ri-name {
    font-size: 12.5px;
    color: var(--ink);
  }
  .ri-snip {
    margin: 0;
    font-size: 12px;
    color: var(--ink2);
    line-height: 1.4;
  }
  @media (max-width: 960px) {
    .chat-layout {
      grid-template-columns: 1fr;
    }
    .starter-grid {
      grid-template-columns: 1fr;
    }
  }
</style>
