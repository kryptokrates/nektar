<script lang="ts">
  import { slide } from 'svelte/transition'
  import type {
    DockClient,
    DockGrantView,
    FeedFragment,
    MemoryDeepLink,
    PendingUndoEntry,
    PulseSignal,
    State,
    ThreadNode
  } from '../lib/types'
  import { downloadReceiptBundle, operatorJSON, postJSON, proveReceiptBundle } from '../lib/api'
  import { agoUnix, prettyMemoryName, shortSha } from '../lib/format'
  import { buildNotebooks, buildSeals, describeFact, isInternalToolRecord } from '../lib/graph'
  import { accordionSlide } from '../lib/motion'
  import { buildMemoryHref, parseWikiMemoryLinks, splitHighlightedSegments } from '../lib/router'
  import { clearanceTierForLevel } from '../lib/trust'
  import { simulateAppPreview } from '../lib/visibility'
  import {
    describeVoiceError,
    getSpeechRecognitionCtor,
    isVoiceInputSupported,
    mergeVoiceTranscript,
    type SpeechRecognitionInstance
  } from '../lib/voiceInput'
  import ImportModal from './ImportModal.svelte'
  import SharePackModal from './SharePackModal.svelte'
  import ThreadPanel from './ThreadPanel.svelte'
  import TraceTimeline from './TraceTimeline.svelte'

  interface Props {
    s: State
    dockedApps: DockClient[]
    grants: Record<string, DockGrantView>
    pulse: PulseSignal | null
    activeSpace: string
    previewClientId?: string
    focusCaptureSeq?: number
    memoryDeepLink?: MemoryDeepLink | null
    incomingFiles?: File[]
    developerMode?: boolean
    marketEnabled?: boolean
    queuedCount?: number
    countdownSec?: number
    onSelectSpace: (space: string) => void
    onPreviewClientChange?: (clientId: string) => void
    onClearMemoryDeepLink?: () => void
    onClearIncomingFiles?: () => void
    onNavigateUrl: (href: string, replace?: boolean) => void
    onOpenVerifyToken: (token: string) => void
    onForgetFact: (shard: string, seq: number) => void
    onRefresh: () => Promise<void>
    onToast: (msg: string, isErr?: boolean) => void
  }

  let {
    s,
    dockedApps = [],
    grants = {},
    pulse,
    activeSpace = '',
    previewClientId = '',
    focusCaptureSeq = 0,
    memoryDeepLink = null,
    incomingFiles = [],
    developerMode = false,
    marketEnabled = false,
    queuedCount = 0,
    countdownSec = 20,
    onSelectSpace,
    onPreviewClientChange,
    onClearMemoryDeepLink,
    onClearIncomingFiles,
    onNavigateUrl,
    onOpenVerifyToken,
    onForgetFact,
    onRefresh,
    onToast
  }: Props = $props()

  let stageMode = $state<'notes' | 'traces'>('notes')
  let searchQuery = $state('')
  let searchedFeed = $state<FeedFragment[] | null>(null)
  let searchTimer: ReturnType<typeof setTimeout> | null = null

  // Composer state
  let draftText = $state('')
  let draftLocked = $state(false)
  let composerSpace = $state('personal')
  let savingNote = $state(false)
  let captureEl = $state<HTMLTextAreaElement | null>(null)
  let creatingSpace = $state(false)
  let newSpaceName = $state('')
  let customSpaces = $state<string[]>([])

  // Voice dictation
  let voiceSupported = $state(false)
  let voiceRecording = $state(false)
  let voiceRec: SpeechRecognitionInstance | null = null

  // Modals, lineage drawers & side inspector
  let importOpen = $state(false)
  let importInitialFile = $state<File | null>(null)
  let shareOpen = $state(false)
  let openLineageKeys = $state<Record<string, boolean>>({})
  let busyKey = $state('')
  let proving = $state(false)
  let anchoring = $state(false)

  // Pending 5-min auto-capture Undo queue
  let pendingUndo = $state<PendingUndoEntry[]>([])
  let undoBusy = $state('')

  // ThreadPanel inspector state
  let threadStack = $state<Exclude<ThreadNode, null>[]>([])
  let hydratedFact = $state<FeedFragment | null>(null)

  const currentThread = $derived<ThreadNode>(
    threadStack.length > 0 ? threadStack[threadStack.length - 1] : null
  )

  $effect(() => {
    voiceSupported = isVoiceInputSupported()
  })

  $effect(() => {
    if (focusCaptureSeq > 0 && captureEl) {
      captureEl.focus()
    }
  })

  $effect(() => {
    if (activeSpace) {
      composerSpace = activeSpace
    }
  })

  $effect(() => {
    if (incomingFiles.length > 0) {
      importInitialFile = incomingFiles[0]
      importOpen = true
      onClearIncomingFiles?.()
    }
  })

  async function loadPendingUndo() {
    try {
      const res = await operatorJSON<{ entries?: PendingUndoEntry[] }>(
        'GET',
        '/v1/notes/pending-undo',
        undefined,
        'Load pending auto-captured notes'
      )
      if (res?.ok) {
        pendingUndo = res.data.entries ?? []
      }
    } catch {}
  }

  let lastPulseSeq = -1
  $effect(() => {
    const seq = pulse?.seq ?? 0
    if (seq !== lastPulseSeq) {
      lastPulseSeq = seq
      void loadPendingUndo()
    }
  })

  function hydrateFactIfNeeded(shard: string, seq: number) {
    const inFeed = (s.feed ?? []).find((f) => f.shard === shard && f.seq === seq)
    if (inFeed) {
      hydratedFact = inFeed
      return
    }
    void fetch(`/v1/memory-fragment?shard=${encodeURIComponent(shard)}&seq=${seq}`)
      .then(async (r) => {
        const j = (await r.json().catch(() => null)) as { entry?: FeedFragment; error?: string } | null
        if (!r.ok || !j?.entry) {
          threadStack = []
          onToast(j?.error ?? 'Memory fragment not found', true)
          return
        }
        hydratedFact = j.entry
      })
      .catch(() => {})
  }

  // Hydrate deep-linked note (`/m/<shard>/<seq>`)
  let lastDeepNonce = -1
  $effect(() => {
    if (!memoryDeepLink || memoryDeepLink.nonce === lastDeepNonce) return
    lastDeepNonce = memoryDeepLink.nonce
    if (memoryDeepLink.shard && !memoryDeepLink.seq) {
      onSelectSpace(memoryDeepLink.shard)
      return
    }
    if (memoryDeepLink.shard && memoryDeepLink.seq) {
      threadStack = [
        {
          kind: 'fact',
          shard: memoryDeepLink.shard,
          seq: memoryDeepLink.seq
        }
      ]
      hydrateFactIfNeeded(memoryDeepLink.shard, memoryDeepLink.seq)
    }
  })

  // Server-backed search when query or space is active so notes beyond top-60 stay reachable
  $effect(() => {
    void s.feed
    const q = searchQuery.trim()
    const sp = activeSpace.trim()
    if (searchTimer) clearTimeout(searchTimer)
    if (!q && !sp) {
      searchedFeed = null
      return
    }
    searchTimer = setTimeout(() => {
      const qs = new URLSearchParams()
      if (sp) qs.set('memory', sp)
      if (q) qs.set('q', q)
      qs.set('limit', '100')
      void fetch(`/v1/feed?${qs.toString()}`)
        .then((r) => (r.ok ? r.json() : null))
        .then((j: { entries?: FeedFragment[] } | null) => {
          if (j?.entries) searchedFeed = j.entries
        })
        .catch(() => {})
    }, 100)
  })

  const notebooks = $derived(buildNotebooks(s))
  const seals = $derived(buildSeals(s))

  const allSpaceIds = $derived.by(() => {
    const ordered: string[] = ['personal']
    const seen = new Set<string>(['personal'])
    for (const sp of customSpaces) {
      if (sp && !seen.has(sp)) {
        seen.add(sp)
        ordered.push(sp)
      }
    }
    for (const nb of notebooks) {
      if (!nb.id || nb.id.startsWith('__') || nb.id === 'skills' || seen.has(nb.id)) continue
      seen.add(nb.id)
      ordered.push(nb.id)
    }
    return ordered
  })

  const countBySpace = $derived.by(() => {
    const map = new Map<string, number>()
    for (const nb of notebooks) {
      map.set(nb.id, nb.count)
    }
    for (const f of s.feed ?? []) {
      if (isInternalToolRecord(f)) continue
      if (!map.has(f.shard)) {
        map.set(f.shard, (map.get(f.shard) ?? 0) + 1)
      }
    }
    return map
  })

  const baseNotes = $derived.by(() => {
    const src = searchedFeed ?? s.feed ?? []
    const q = searchQuery.trim().toLowerCase()
    return src.filter((f) => {
      if (isInternalToolRecord(f)) return false
      if (activeSpace && f.shard !== activeSpace) return false
      if (!q) return true
      return (
        (f.text ?? '').toLowerCase().includes(q) ||
        f.shard.toLowerCase().includes(q) ||
        (f.commitHash ?? '').toLowerCase().startsWith(q)
      )
    })
  })

  const previewApp = $derived(
    previewClientId ? dockedApps.find((c) => c.id === previewClientId) ?? null : null
  )
  const previewGrant = $derived(
    previewClientId
      ? grants[previewClientId] ?? grants[previewClientId.toLowerCase()]
      : undefined
  )
  const previewSimulation = $derived(
    previewApp ? simulateAppPreview(baseNotes, previewApp.label, previewGrant) : null
  )
  const displayedNotes = $derived(
    previewSimulation ? previewSimulation.visibleNotes : baseNotes
  )

  const latestReaderByNote = $derived.by(() => {
    const out = new Map<string, { actor: string; at: number }>()
    for (const ev of s.accessAudit ?? []) {
      if (ev.outcome !== 'allowed' || !ev.actor || ev.actor === 'owner') continue
      const key = ev.seq ? `${ev.shard}#${ev.seq}` : ev.shard
      const cur = out.get(key)
      if (!cur || ev.at > cur.at) {
        out.set(key, { actor: ev.actor, at: ev.at })
      }
    }
    return out
  })

  function formatAuthorLabel(f: FeedFragment): string {
    const raw = (f.source || '').trim()
    if (!raw || raw === 'operator' || raw === 'user' || raw === 'cli' || raw === 'dashboard') {
      return 'Saved by you'
    }
    const clean = raw
      .replace(/^dock:/, '')
      .replace(/^hook:/, '')
      .replace(/^mcp:/, '')
      .replace(/^import:/, 'Imported · ')
    if (clean.startsWith('Imported')) return clean
    const matchApp = dockedApps.find((a) => a.id.toLowerCase() === clean.toLowerCase())
    return `Saved by ${matchApp?.label || clean}`
  }

  function formatReaderLabel(f: FeedFragment): string | null {
    const exact = latestReaderByNote.get(`${f.shard}#${f.seq}`) ?? latestReaderByNote.get(f.shard)
    if (!exact) return null
    const clean = exact.actor.replace(/^dock:/, '').replace(/^mcp:/, '')
    const matchApp = dockedApps.find((a) => a.id.toLowerCase() === clean.toLowerCase())
    return `Read by ${matchApp?.label || clean} ${agoUnix(exact.at)}`
  }

  function toggleVoiceDictation() {
    if (voiceRecording && voiceRec) {
      voiceRec.stop()
      voiceRecording = false
      return
    }
    const Ctor = getSpeechRecognitionCtor()
    if (!Ctor) {
      onToast(describeVoiceError('unsupported'), true)
      return
    }
    const prefix = draftText
    const rec = new Ctor()
    rec.continuous = false
    rec.interimResults = true
    rec.lang = 'en-US'
    rec.onstart = () => (voiceRecording = true)
    rec.onend = () => (voiceRecording = false)
    rec.onerror = (ev) => {
      voiceRecording = false
      const msg = describeVoiceError(ev.error)
      if (msg) onToast(msg, true)
    }
    rec.onresult = (ev) => {
      let fin = ''
      let interim = ''
      for (let i = ev.resultIndex; i < ev.results.length; i += 1) {
        const res = ev.results[i]
        const txt = res?.[0]?.transcript ?? ''
        if (res?.isFinal) fin += txt
        else interim += txt
      }
      draftText = mergeVoiceTranscript(prefix, fin, interim)
    }
    voiceRec = rec
    rec.start()
  }

  async function saveNewNote(e?: Event) {
    e?.preventDefault()
    const clean = draftText.trim()
    if (!clean || savingNote) return
    const targetSpace = activeSpace || composerSpace || 'personal'
    const isExplicitLock = /^>\s*\[!LOCK\]/i.test(clean)
    const level = draftLocked || isExplicitLock ? 80 : 25
    savingNote = true
    try {
      const r = await postJSON<{ ok?: boolean; shard?: string; seq?: number; error?: string }>(
        '/v1/remember',
        {
          shard: targetSpace,
          text: clean,
          level,
          category: 'fact'
        }
      )
      if (!r.ok) {
        onToast(r.data.error ?? 'Could not save note', true)
        return
      }
      draftText = ''
      draftLocked = false
      searchedFeed = null
      onToast(
        level >= 80
          ? `Saved Locked note in ${prettyMemoryName(r.data.shard ?? targetSpace)}`
          : `Saved in ${prettyMemoryName(r.data.shard ?? targetSpace)}`
      )
      await onRefresh()
    } finally {
      savingNote = false
    }
  }

  function submitNewSpace(e: Event) {
    e.preventDefault()
    const raw = newSpaceName
      .trim()
      .toLowerCase()
      .replace(/\s+/g, '-')
      .replace(/[^a-z0-9/_-]+/g, '')
      .replace(/^\/+|\/+$/g, '')
    if (!raw) return
    if (!customSpaces.includes(raw)) {
      customSpaces = [...customSpaces, raw]
    }
    composerSpace = raw
    onSelectSpace(raw)
    newSpaceName = ''
    creatingSpace = false
  }

  async function togglePauseNote(f: FeedFragment) {
    const key = `pause:${f.shard}#${f.seq}`
    if (busyKey) return
    busyKey = key
    try {
      const nextPaused = !f.paused
      const res = await operatorJSON<{ ok?: boolean; error?: string }>(
        'POST',
        '/v1/notes/pause',
        { space: f.shard, seq: f.seq, paused: nextPaused },
        nextPaused ? 'Pause note for AI apps' : 'Resume note for AI apps'
      )
      if (!res || !res.ok) {
        onToast(res?.data?.error ?? 'Could not update note visibility', true)
        return
      }
      searchedFeed = null
      onToast(nextPaused ? 'Note paused (hidden from AI apps)' : 'Note active for AI apps')
      await onRefresh()
    } finally {
      busyKey = ''
    }
  }

  async function toggleLockNote(f: FeedFragment) {
    const key = `lock:${f.shard}#${f.seq}`
    if (busyKey) return
    const info = describeFact(f)
    if (info.placeholder) {
      onToast('Cannot change lock state while note text is redacted', true)
      return
    }
    const nextLocked = (f.level ?? 25) < 80
    busyKey = key
    try {
      const r = await postJSON<{ ok?: boolean; error?: string }>('/v1/remember', {
        shard: f.shard,
        text: f.text,
        supersedes: f.seq,
        level: nextLocked ? 80 : 25,
        commitMessage: nextLocked ? 'lock note (L80)' : 'make note private (L25)'
      })
      if (!r.ok) {
        onToast(r.data.error ?? 'Could not update lock level', true)
        return
      }
      searchedFeed = null
      onToast(nextLocked ? 'Note locked (withheld from AI apps by default)' : 'Note set to Private (readable by connected AI apps)')
      await onRefresh()
    } finally {
      busyKey = ''
    }
  }

  async function proveNote(f: FeedFragment) {
    if (proving) return
    proving = true
    try {
      const needsUnanchored = !f.settled && !f.anchorTxid
      let res = await proveReceiptBundle({
        memory: f.shard,
        seq: f.seq,
        ...(needsUnanchored ? { allowUnanchored: true } : {})
      })
      if (!res.ok && !needsUnanchored) {
        res = await proveReceiptBundle({ memory: f.shard, seq: f.seq, allowUnanchored: true })
      }
      if (!res.ok || !res.bundle) {
        onToast(res.error ?? 'Could not generate receipt', true)
        return
      }
      if (res.receiptToken) {
        onOpenVerifyToken(res.receiptToken)
        return
      }
      const fname = downloadReceiptBundle(res.bundle, `${f.shard}-${shortSha(f.hdp || String(f.seq))}`)
      onToast(`Downloaded ${fname}`)
    } finally {
      proving = false
    }
  }

  async function anchorSpaceNow(space: string) {
    if (anchoring) return
    anchoring = true
    try {
      const r = await postJSON<{ ok?: boolean; message?: string; error?: string }>('/v1/tools/anchor', {
        ...(space ? { shard: space } : {})
      })
      if (!r.ok) {
        onToast(r.data.error ?? 'Could not notarize drafts', true)
        return
      }
      onToast(r.data.message ?? 'Notarized pending drafts')
      await onRefresh()
    } finally {
      anchoring = false
    }
  }

  async function undoCapturedNote(entry: PendingUndoEntry) {
    if (undoBusy) return
    undoBusy = entry.id
    try {
      const res = await operatorJSON<{ ok?: boolean; error?: string }>(
        'POST',
        '/v1/notes/undo',
        { id: entry.id },
        'Undo auto-captured note'
      )
      if (!res || !res.ok) {
        onToast(res?.data?.error ?? 'Undo window expired', true)
        await loadPendingUndo()
        return
      }
      onToast('Auto-captured note removed before notarization')
      searchedFeed = null
      await Promise.all([loadPendingUndo(), onRefresh()])
    } finally {
      undoBusy = ''
    }
  }

  function openInspector(f: FeedFragment) {
    hydratedFact = f
    threadStack = [{ kind: 'fact', shard: f.shard, seq: f.seq }]
    onNavigateUrl(buildMemoryHref({ shard: f.shard, seq: f.seq }))
  }

  function closeInspector() {
    threadStack = []
    hydratedFact = null
    onClearMemoryDeepLink?.()
    onNavigateUrl(activeSpace ? `/m/${encodeURIComponent(activeSpace)}` : '/', true)
  }

  function toggleLineage(f: FeedFragment) {
    const k = `${f.shard}#${f.seq}`
    openLineageKeys = { ...openLineageKeys, [k]: !openLineageKeys[k] }
  }

  const previewableApps = $derived(
    dockedApps.filter((c) => c.docked || c.detected)
  )
</script>

<div class="spaces-shell" class:with-inspector={Boolean(currentThread)} data-testid="spaces-view">
  <!-- Left Spaces Sidebar -->
  <aside class="spaces-rail" aria-label="Spaces">
    <nav class="rail-list">
      <button
        type="button"
        class="rail-item"
        class:active={activeSpace === ''}
        onclick={() => {
          onSelectSpace('')
          onNavigateUrl('/')
        }}
      >
        <span>All Spaces</span>
        <span class="num mut">{(s.feed ?? []).filter((f) => !isInternalToolRecord(f)).length}</span>
      </button>

      {#each allSpaceIds as sp (sp)}
        <button
          type="button"
          class="rail-item"
          class:active={activeSpace === sp}
          data-testid={`space-item-${sp}`}
          onclick={() => {
            onSelectSpace(sp)
            onNavigateUrl(`/m/${sp.split('/').map(encodeURIComponent).join('/')}`)
          }}
        >
          <span class="rail-name">{prettyMemoryName(sp)}</span>
          <span class="num mut">{countBySpace.get(sp) ?? 0}</span>
        </button>
      {/each}
    </nav>

    {#if creatingSpace}
      <form class="new-space-form" onsubmit={submitNewSpace}>
        <input
          type="text"
          class="ns-in"
          bind:value={newSpaceName}
          placeholder="project/my-app"
          aria-label="New Space name"
        />
        <div class="ns-acts">
          <button type="submit" class="link-btn">Create</button>
          <button type="button" class="link-mut" onclick={() => (creatingSpace = false)}>Cancel</button>
        </div>
      </form>
    {:else}
      <button type="button" class="rail-add" onclick={() => (creatingSpace = true)}>
        + New Space
      </button>
    {/if}

    <div class="rail-foot">
      <button
        type="button"
        class="rail-act"
        data-testid="spaces-open-import-btn"
        onclick={() => {
          importInitialFile = null
          importOpen = true
        }}
      >
        Import…
      </button>
      <button
        type="button"
        class="rail-act"
        data-testid="spaces-open-share-btn"
        onclick={() => (shareOpen = true)}
      >
        Export Space (.zip)…
      </button>
    </div>
  </aside>

  <!-- Main Stage -->
  <section class="spaces-main">
    {#if pendingUndo.length > 0}
      <div class="undo-strip" role="status" data-testid="autocapture-undo-strip">
        {#each pendingUndo.slice(0, 3) as item (item.id)}
          <div class="undo-row">
            <span>
              <strong>Auto-saved to {prettyMemoryName(item.directive.space)}:</strong>
              “{item.directive.text.slice(0, 96)}{item.directive.text.length > 96 ? '…' : ''}”
            </span>
            <button
              type="button"
              class="link-btn"
              disabled={undoBusy === item.id}
              data-testid="autocapture-undo-btn"
              onclick={() => void undoCapturedNote(item)}
            >
              {undoBusy === item.id ? 'Removing…' : 'Undo'}
            </button>
          </div>
        {/each}
      </div>
    {/if}

    <!-- Note Composer -->
    <form class="composer" onsubmit={saveNewNote} data-testid="note-composer">
      <textarea
        id="note-capture-input"
        bind:this={captureEl}
        bind:value={draftText}
        rows={draftText.includes('\n') || draftText.length > 90 ? 3 : 2}
        class="comp-ta"
        placeholder={`Write a note, preference, or project rule for ${prettyMemoryName(activeSpace || composerSpace)}…`}
        onkeydown={(e) => {
          if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
            e.preventDefault()
            void saveNewNote()
          }
        }}
      ></textarea>

      <div class="comp-bar">
        <div class="comp-left">
          {#if !activeSpace}
            <select class="comp-sel" bind:value={composerSpace} aria-label="Target Space">
              {#each allSpaceIds as sp (sp)}
                <option value={sp}>{prettyMemoryName(sp)}</option>
              {/each}
            </select>
          {/if}

          <div class="seg" role="group" aria-label="Note privacy" data-testid="composer-privacy-toggle">
            <button
              type="button"
              class:on={!draftLocked}
              aria-pressed={!draftLocked}
              onclick={() => (draftLocked = false)}
              title="Readable by your connected AI apps on this computer"
            >
              Private
            </button>
            <button
              type="button"
              class:on={draftLocked}
              aria-pressed={draftLocked}
              onclick={() => (draftLocked = true)}
              title="Withheld from all AI apps unless temporarily unlocked in Apps"
            >
              Locked
            </button>
          </div>

          {#if voiceSupported}
            <button
              type="button"
              class="link-mut"
              class:amber={voiceRecording}
              onclick={toggleVoiceDictation}
              aria-label={voiceRecording ? 'Stop voice dictation' : 'Dictate note'}
            >
              {voiceRecording ? 'Stop mic' : 'Dictate'}
            </button>
          {/if}
        </div>

        <div class="comp-right">
          {#if queuedCount > 0}
            <button
              type="button"
              class="notarize-now num"
              disabled={anchoring}
              onclick={() => void anchorSpaceNow(activeSpace)}
              title="Notarize pending drafts immediately"
            >
              {anchoring ? 'Notarizing…' : `Notarizing ${queuedCount} in ${countdownSec}s`}
            </button>
          {/if}
          <button
            type="submit"
            class="btn-pri"
            disabled={savingNote || !draftText.trim()}
            data-testid="save-note-btn"
          >
            {savingNote ? 'Saving…' : 'Save note'}
          </button>
        </div>
      </div>
    </form>

    <!-- Search, Notes | Activity & Traces switch, and Preview as: [App] -->
    <div class="lens-bar">
      <input
        type="search"
        class="search-in"
        bind:value={searchQuery}
        placeholder={activeSpace ? `Search ${prettyMemoryName(activeSpace)}…` : 'Search all Spaces…'}
        aria-label="Search notes"
        data-testid="spaces-search-input"
      />

      <div class="lens-controls">
        <div class="seg" role="group" aria-label="Space view mode" data-testid="spaces-mode-toggle">
          <button
            type="button"
            class:on={stageMode === 'notes'}
            aria-pressed={stageMode === 'notes'}
            onclick={() => (stageMode = 'notes')}
          >
            Notes
          </button>
          <button
            type="button"
            class:on={stageMode === 'traces'}
            aria-pressed={stageMode === 'traces'}
            onclick={() => (stageMode = 'traces')}
          >
            Activity &amp; Traces
          </button>
        </div>

        <label class="preview-wrap">
          <span class="mut">Preview as:</span>
          <select
            class="comp-sel"
            value={previewClientId}
            data-testid="preview-as-app-select"
            onchange={(e) => onPreviewClientChange?.(e.currentTarget.value)}
          >
            <option value="">You (all notes)</option>
            {#each previewableApps as app (app.id)}
              <option value={app.id}>{app.label}</option>
            {/each}
          </select>
        </label>
      </div>
    </div>

    {#if previewSimulation && stageMode === 'notes'}
      <div class="preview-banner" class:amber={previewSimulation.withheldLockedCount > 0 || previewSimulation.paused} data-testid="preview-as-app-banner">
        <span>{previewSimulation.banner}</span>
        <button type="button" class="link-btn" onclick={() => onPreviewClientChange?.('')}>
          Exit preview
        </button>
      </div>
    {/if}

    {#if stageMode === 'traces'}
      <TraceTimeline
        space={activeSpace}
        refreshKey={pulse?.seq ?? 0}
        {developerMode}
      />
    {:else if displayedNotes.length === 0}
      <div class="empty-state" data-testid="spaces-empty-state">
        <h2>
          {previewSimulation
            ? `No notes visible to ${previewApp?.label || 'this app'}`
            : searchQuery.trim()
              ? 'No matching notes'
              : 'Your private memory cabinet is ready'}
        </h2>
        <p class="mut">
          {previewSimulation
            ? previewSimulation.banner
            : searchQuery.trim()
              ? 'Try another search phrase or switch to All Spaces.'
              : 'Write a note above, or rescue your existing Claude, Cursor, ChatGPT, and AGENTS.md memories in one click.'}
        </p>
        {#if !previewSimulation && !searchQuery.trim()}
          <div class="empty-cta">
            <button type="button" class="btn-pri" onclick={() => (importOpen = true)}>
              Import existing memories
            </button>
          </div>
        {/if}
      </div>
    {:else}
      <div class="notes-feed" role="list" data-testid="notes-feed">
        {#each displayedNotes as f (`${f.shard}#${f.seq}`)}
          {@const info = describeFact(f)}
          {@const tier = clearanceTierForLevel(f.level)}
          {@const isLocked = tier.id === 'locked'}
          {@const readerLbl = formatReaderLabel(f)}
          {@const rowKey = `${f.shard}#${f.seq}`}
          {@const lineageOpen = Boolean(openLineageKeys[rowKey])}
          {@const traceCount = f.derivedFromIds?.length ?? 0}
          <article
            class="note-row"
            class:paused={Boolean(f.paused)}
            class:selected={currentThread?.kind === 'fact' && currentThread.shard === f.shard && currentThread.seq === f.seq}
            role="listitem"
            data-testid="note-card"
          >
            <div class="note-prose">
              {#each parseWikiMemoryLinks(info.title) as seg, idx (idx)}
                {#if seg.kind === 'link'}
                  <a
                    href={buildMemoryHref({ shard: seg.shard, seq: seg.seq })}
                    class="wiki-link"
                    onclick={(e) => {
                      e.preventDefault()
                      if (seg.seq) {
                        threadStack = [{ kind: 'fact', shard: seg.shard, seq: seg.seq }]
                        hydrateFactIfNeeded(seg.shard, seg.seq)
                        onNavigateUrl(buildMemoryHref({ shard: seg.shard, seq: seg.seq }))
                      } else {
                        onSelectSpace(seg.shard)
                        onNavigateUrl(`/m/${encodeURIComponent(seg.shard)}`)
                      }
                    }}
                  >{seg.text}</a>
                {:else}
                  {#each splitHighlightedSegments(seg.text, searchQuery.trim()) as part, pIdx (pIdx)}
                    {#if part.highlight}
                      <mark class="hl">{part.text}</mark>
                    {:else}
                      <span>{part.text}</span>
                    {/if}
                  {/each}
                {/if}
              {/each}
            </div>

            <div class="note-foot">
              <div class="note-meta">
                {#if !activeSpace}
                  <button
                    type="button"
                    class="meta-space"
                    onclick={() => onSelectSpace(f.shard)}
                  >
                    {prettyMemoryName(f.shard)}
                  </button>
                  <span aria-hidden="true">·</span>
                {/if}
                <span class:amber={isLocked} class="meta-tier">
                  {isLocked ? 'Locked' : 'Private'}
                </span>
                {#if f.paused}
                  <span aria-hidden="true">·</span>
                  <span class="amber">Paused</span>
                {/if}
                <span aria-hidden="true">·</span>
                <span>{formatAuthorLabel(f)}</span>
                {#if readerLbl}
                  <span aria-hidden="true">·</span>
                  <span>{readerLbl}</span>
                {/if}
                <span aria-hidden="true">·</span>
                <span class:ok={Boolean(f.settled || f.anchorTxid)}>
                  {f.settled || f.anchorTxid ? '✓ Notarized' : 'Notarizing…'}
                </span>
                {#if f.createdAt}
                  <span aria-hidden="true">·</span>
                  <span class="num">{agoUnix(f.createdAt)}</span>
                {/if}
              </div>

              <div class="note-actions">
                <button
                  type="button"
                  class="act-link"
                  disabled={busyKey === `pause:${rowKey}`}
                  data-testid="note-pause-btn"
                  onclick={() => void togglePauseNote(f)}
                >
                  {f.paused ? 'Resume' : 'Pause'}
                </button>
                <button
                  type="button"
                  class="act-link"
                  disabled={busyKey === `lock:${rowKey}`}
                  data-testid="note-lock-btn"
                  onclick={() => void toggleLockNote(f)}
                >
                  {isLocked ? 'Make Private' : 'Lock'}
                </button>
                <button
                  type="button"
                  class="act-link"
                  disabled={proving}
                  data-testid="note-prove-btn"
                  onclick={() => void proveNote(f)}
                >
                  Prove
                </button>
                <button
                  type="button"
                  class="act-link"
                  aria-expanded={lineageOpen}
                  data-testid="note-lineage-toggle"
                  onclick={() => toggleLineage(f)}
                >
                  {traceCount > 0 ? `Lineage · ${traceCount}` : 'Lineage'}
                </button>
                <button
                  type="button"
                  class="act-link"
                  data-testid="note-history-btn"
                  onclick={() => openInspector(f)}
                >
                  History &amp; edit
                </button>
              </div>
            </div>

            {#if lineageOpen}
              <div transition:slide={accordionSlide(170)}>
                <TraceTimeline
                  space={f.shard}
                  noteSeq={f.seq}
                  compact={true}
                  refreshKey={pulse?.seq ?? 0}
                  {developerMode}
                />
              </div>
            {/if}
          </article>
        {/each}
      </div>
    {/if}
  </section>

  <!-- Right Inspector Panel for Revision History, Diffs & Editing -->
  {#if currentThread}
    <aside class="inspector-pane" aria-label="Note history and revisions" data-testid="note-inspector-pane">
      <div class="insp-top">
        <strong>Revision history &amp; editing</strong>
        <button type="button" class="close-btn" onclick={closeInspector} aria-label="Close inspector">✕</button>
      </div>
      <ThreadPanel
        {s}
        {seals}
        node={currentThread}
        {hydratedFact}
        deepLink={memoryDeepLink}
        canBack={threadStack.length > 1}
        {marketEnabled}
        {developerMode}
        externalVerify={null}
        {proving}
        {anchoring}
        onBack={() => {
          if (threadStack.length > 1) threadStack = threadStack.slice(0, -1)
          else closeInspector()
        }}
        onNavigate={(next) => {
          if (!next) closeInspector()
          else threadStack = [...threadStack, next]
        }}
        onOpenShelf={(shard) => {
          onSelectSpace(shard)
          closeInspector()
        }}
        onOpenMemory={(shard, seq) => {
          if (seq) {
            threadStack = [...threadStack, { kind: 'fact', shard, seq }]
            hydrateFactIfNeeded(shard, seq)
            onNavigateUrl(buildMemoryHref({ shard, seq }))
          } else {
            onSelectSpace(shard)
            closeInspector()
          }
        }}
        onInspectReceipt={(token) => onOpenVerifyToken(token)}
        onDismissDeepLink={onClearMemoryDeepLink}
        onProveFact={proveNote}
        onAnchorShard={anchorSpaceNow}
        {onForgetFact}
        {onRefresh}
        {onToast}
      />
    </aside>
  {/if}
</div>

<ImportModal
  open={importOpen}
  spaces={allSpaceIds}
  defaultSpace={activeSpace || 'personal'}
  initialFile={importInitialFile}
  onClose={() => {
    importOpen = false
    importInitialFile = null
  }}
  onImported={async () => {
    searchedFeed = null
    await onRefresh()
  }}
  {onToast}
/>

<SharePackModal
  open={shareOpen}
  spaces={allSpaceIds}
  initialSpace={activeSpace || 'personal'}
  onClose={() => (shareOpen = false)}
  {onToast}
/>

<style>
  .spaces-shell {
    max-width: 1180px;
    margin: 0 auto;
    padding: 1.4rem 1.4rem 3.5rem;
    display: grid;
    grid-template-columns: 210px minmax(0, 1fr);
    gap: 1.75rem;
    align-items: start;
  }
  .spaces-shell.with-inspector {
    grid-template-columns: 196px minmax(0, 1fr) 360px;
    gap: 1.35rem;
  }

  .spaces-rail {
    position: sticky;
    top: 74px;
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
  }
  .rail-list {
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .rail-item {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    width: 100%;
    text-align: left;
    background: transparent;
    border: 0;
    border-radius: 7px;
    padding: 0.44rem 0.6rem;
    color: var(--ink2);
    font-size: var(--text-sm);
    cursor: pointer;
    transition: background-color 140ms var(--ease), color 140ms var(--ease);
  }
  .rail-item:hover {
    background: var(--surf);
    color: var(--ink);
  }
  .rail-item.active {
    background: var(--amber-soft);
    color: var(--ink);
    font-weight: 600;
  }
  .rail-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .rail-add {
    background: none;
    border: 0;
    padding: 0.25rem 0.6rem;
    text-align: left;
    color: var(--mut);
    font-size: var(--text-sm);
    cursor: pointer;
    transition: color 140ms var(--ease);
  }
  .rail-add:hover {
    color: var(--amber);
  }
  .new-space-form {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
    padding: 0.35rem 0.4rem;
  }
  .ns-in {
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: 7px;
    color: var(--ink);
    padding: 0.36rem 0.55rem;
    font-size: 13.5px;
  }
  .ns-acts {
    display: flex;
    gap: 0.6rem;
    font-size: 13px;
  }
  .rail-foot {
    padding-top: 0.65rem;
    border-top: 1px solid var(--line);
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
  }
  .rail-act {
    background: none;
    border: 0;
    padding: 0.32rem 0.6rem;
    text-align: left;
    color: var(--mut);
    font-size: var(--text-sm);
    border-radius: 7px;
    cursor: pointer;
    transition: background-color 140ms var(--ease), color 140ms var(--ease);
  }
  .rail-act:hover {
    background: var(--surf);
    color: var(--ink);
  }

  .spaces-main {
    display: flex;
    flex-direction: column;
    gap: 1.05rem;
    min-width: 0;
  }

  .undo-strip {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
    padding: 0.6rem 0.85rem;
    background: var(--surf);
    border-left: 2px solid var(--amber);
    font-size: var(--text-sm);
  }
  .undo-row {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.75rem;
    flex-wrap: wrap;
  }

  .composer {
    display: flex;
    flex-direction: column;
    gap: 0.55rem;
    padding: 0.85rem 0.95rem;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 10px;
    transition: border-color 150ms var(--ease);
  }
  .composer:focus-within {
    border-color: var(--line2);
  }
  .comp-ta {
    width: 100%;
    background: transparent;
    border: 0;
    color: var(--ink);
    font: inherit;
    font-size: var(--text-body);
    line-height: 1.55;
    resize: vertical;
    padding: 0;
  }
  .comp-ta:focus {
    outline: none;
  }
  .comp-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.65rem;
    flex-wrap: wrap;
    padding-top: 0.45rem;
    border-top: 1px solid var(--line);
  }
  .comp-left,
  .comp-right {
    display: inline-flex;
    align-items: center;
    gap: 0.55rem;
    flex-wrap: wrap;
  }
  .comp-sel {
    background: var(--bg);
    border: 1px solid var(--line2);
    border-radius: 7px;
    color: var(--ink);
    padding: 0.28rem 0.55rem;
    font: inherit;
    font-size: 13.5px;
    cursor: pointer;
  }
  .seg {
    display: inline-flex;
    background: var(--bg);
    border: 1px solid var(--line);
    border-radius: 7px;
    padding: 2px;
    gap: 2px;
  }
  .seg button {
    background: transparent;
    border: 0;
    border-radius: 5px;
    padding: 0.25rem 0.62rem;
    font-size: 13px;
    color: var(--mut);
    cursor: pointer;
    transition: background-color 140ms var(--ease), color 140ms var(--ease);
  }
  .seg button.on {
    background: var(--amber-soft);
    color: var(--ink);
    font-weight: 600;
  }
  .notarize-now {
    background: none;
    border: 0;
    padding: 0;
    color: var(--mut);
    font-size: 13px;
    cursor: pointer;
  }
  .notarize-now:hover {
    color: var(--amber);
  }
  .btn-pri {
    background: var(--amber);
    color: var(--on-amber);
    border: 0;
    border-radius: 8px;
    padding: 0.4rem 0.88rem;
    font-size: var(--text-sm);
    font-weight: 600;
    cursor: pointer;
  }
  .btn-pri:disabled {
    opacity: 0.5;
    cursor: default;
  }

  .lens-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    flex-wrap: wrap;
  }
  .search-in {
    flex: 1;
    min-width: 190px;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 8px;
    color: var(--ink);
    padding: 0.42rem 0.75rem;
    font: inherit;
    font-size: var(--text-sm);
  }
  .search-in:focus {
    outline: none;
    border-color: var(--amber);
  }
  .lens-controls {
    display: inline-flex;
    align-items: center;
    gap: 0.65rem;
    flex-wrap: wrap;
  }
  .preview-wrap {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    font-size: 13.5px;
  }
  .preview-banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    flex-wrap: wrap;
    padding: 0.55rem 0.85rem;
    background: var(--surf);
    border-left: 2px solid var(--ok);
    font-size: var(--text-sm);
  }
  .preview-banner.amber {
    border-left-color: var(--amber);
  }

  .empty-state {
    padding: 2.2rem 0;
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
    max-width: 58ch;
  }
  .empty-state h2 {
    margin: 0;
    font-size: 19px;
    font-weight: 600;
    letter-spacing: -0.02em;
  }
  .empty-state p {
    margin: 0;
    font-size: var(--text-body);
    line-height: 1.55;
  }
  .empty-cta {
    padding-top: 0.4rem;
  }

  .notes-feed {
    display: flex;
    flex-direction: column;
    border-top: 1px solid var(--line);
  }
  .note-row {
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
    padding: 0.95rem 0.15rem;
    border-bottom: 1px solid var(--line);
    transition: background-color 140ms var(--ease);
  }
  .note-row.paused {
    opacity: 0.66;
  }
  .note-row.selected {
    background: var(--surf);
    padding-left: 0.65rem;
    padding-right: 0.65rem;
    border-radius: 8px;
  }
  .note-prose {
    font-size: var(--text-body);
    line-height: 1.62;
    color: var(--ink);
    max-width: 65ch;
    white-space: pre-wrap;
    word-break: break-word;
  }
  .wiki-link {
    color: var(--amber);
    text-decoration: none;
    border-bottom: 1px dotted var(--amber);
  }
  .wiki-link:hover {
    text-decoration: underline;
  }
  mark.hl {
    background: var(--amber-soft);
    color: var(--ink);
    padding: 0 0.16rem;
    border-radius: 3px;
  }

  .note-foot {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.75rem;
    flex-wrap: wrap;
    font-size: 13px;
  }
  .note-meta {
    display: inline-flex;
    align-items: baseline;
    gap: 0.36rem;
    flex-wrap: wrap;
    color: var(--mut);
  }
  .meta-space {
    background: none;
    border: 0;
    padding: 0;
    color: var(--ink2);
    font: inherit;
    font-weight: 600;
    cursor: pointer;
  }
  .meta-space:hover {
    color: var(--amber);
  }
  .meta-tier {
    font-weight: 500;
  }
  .note-actions {
    display: inline-flex;
    align-items: center;
    gap: 0.75rem;
    flex-wrap: wrap;
  }
  .act-link {
    background: none;
    border: 0;
    padding: 0;
    color: var(--mut);
    font: inherit;
    font-size: 13px;
    font-weight: 500;
    cursor: pointer;
    transition: color 140ms var(--ease);
  }
  .act-link:hover:not(:disabled) {
    color: var(--amber);
  }
  .act-link:disabled {
    opacity: 0.5;
    cursor: default;
  }

  .inspector-pane {
    position: sticky;
    top: 74px;
    max-height: calc(100vh - 96px);
    overflow-y: auto;
    padding-left: 1.15rem;
    border-left: 1px solid var(--line);
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
  }
  .insp-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    font-size: var(--text-sm);
  }
  .close-btn {
    background: none;
    border: 0;
    color: var(--mut);
    font-size: 15px;
    cursor: pointer;
    padding: 0.15rem 0.35rem;
  }
  .close-btn:hover {
    color: var(--ink);
  }
  .link-btn {
    background: none;
    border: 0;
    padding: 0;
    color: var(--amber);
    font-size: 13px;
    font-weight: 600;
    cursor: pointer;
  }
  .link-mut {
    background: none;
    border: 0;
    padding: 0;
    color: var(--mut);
    font-size: 13px;
    cursor: pointer;
  }
  .num {
    font-variant-numeric: tabular-nums;
  }
  .ok {
    color: var(--ok);
  }
  .amber {
    color: var(--amber);
  }
  .mut {
    color: var(--mut);
  }

  @media (max-width: 960px) {
    .spaces-shell,
    .spaces-shell.with-inspector {
      grid-template-columns: minmax(0, 1fr);
      gap: 1.1rem;
      padding: 1rem 1rem 3rem;
    }
    .spaces-rail {
      position: static;
      border-bottom: 1px solid var(--line);
      padding-bottom: 0.75rem;
    }
    .rail-list {
      flex-direction: row;
      overflow-x: auto;
      gap: 0.35rem;
    }
    .rail-item {
      width: auto;
      white-space: nowrap;
    }
    .rail-foot {
      flex-direction: row;
      flex-wrap: wrap;
      border-top: 0;
      padding-top: 0;
    }
    .inspector-pane {
      position: static;
      max-height: none;
      padding-left: 0;
      padding-top: 1rem;
      border-left: 0;
      border-top: 1px solid var(--line);
    }
  }
</style>
