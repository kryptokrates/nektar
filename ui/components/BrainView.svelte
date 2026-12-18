<script lang="ts">
  import { onMount } from 'svelte'
  import { DropdownMenu } from 'bits-ui'
  import { toast } from 'svelte-sonner'
  import {
    AlertTriangle,
    ArrowRight,
    BookCheck,
    BookOpen,
    CheckCircle2,
    Clock,
    Copy,
    Download,
    KeyRound,
    Link2,
    Lock,
    MoreHorizontal,
    Plus,
    RefreshCw,
    Search,
    ShieldAlert,
    ShieldCheck,
    Trash2
  } from '../lib/icons'
  import {
    companionApi,
    type CompanionConsolidateReport,
    type CompanionDoorsResponse,
    type CompanionNote,
    type CompanionNoteConnections,
    type CompanionSessionCapsule,
    type CompanionSpace,
    type CompanionSpaceGraph,
    type CompanionStatus
  } from '../lib/companionApi'
  import { shortHash } from '../lib/format'
  import Button from './ui/Button.svelte'
  import SideDrawer from './ui/SideDrawer.svelte'
  import XRayAccordion from './ui/XRayAccordion.svelte'
  import EscalationQueueBanner from './EscalationQueueBanner.svelte'
  import BrainSecretsDrawer from './BrainSecretsDrawer.svelte'

  interface Props {
    ledger?: string
    liveTick?: number
    onConfirm?: (title: string, detail: string) => Promise<boolean>
    onOpenVaults?: () => void
    onOpenSafety?: () => void
    onOpenPasses?: () => void
    onTestModeInCheck?: (mode: string) => void
  }

  let {
    ledger: _ledger = 'default',
    liveTick = 0,
    onConfirm,
    onOpenVaults,
    onOpenSafety,
    onOpenPasses: _onOpenPasses,
    onTestModeInCheck: _onTestModeInCheck
  }: Props = $props()

  type BrainSubView = 'notes' | 'sessions' | 'graph'

  let status = $state<CompanionStatus | null>(null)
  let loading = $state(true)
  let busy = $state(false)

  let subView = $state<BrainSubView>('notes')
  let spaces = $state<CompanionSpace[]>([])
  let selectedSpace = $state('')
  let notes = $state<CompanionNote[]>([])
  let sessions = $state<CompanionSessionCapsule[]>([])
  let graphData = $state<CompanionSpaceGraph | null>(null)
  let noteSearch = $state('')
  let activeTagFilter = $state('')

  let bootText = $state('')
  let bootTokens = $state(0)
  let handoffOwnerSigned = $state(false)
  let handoffProvenance = $state('')
  let handoffSeq = $state(0)
  let hasHandoffNote = $state(false)

  let doorsData = $state<CompanionDoorsResponse | null>(null)

  // Calm SideDrawers (matches LawBookView & AuditLedgerView rhythm)
  let secretsDrawerOpen = $state(false)
  let addNoteDrawerOpen = $state(false)
  let consolidateDrawerOpen = $state(false)
  let consolidateLoading = $state(false)
  let consolidateReport = $state<CompanionConsolidateReport | null>(null)

  let selectedNote = $state<CompanionNote | null>(null)
  let selectedNoteConn = $state<CompanionNoteConnections | null>(null)
  let selectedSession = $state<CompanionSessionCapsule | null>(null)

  // New note composer state
  let newNotePath = $state('memory/note.md')
  let newNoteText = $state('')
  let newNoteTier = $state(25)

  async function refreshStatusAndData() {
    loading = true
    try {
      const st = await companionApi.status()
      status = st
      if (st.connected) {
        await loadConnectedData()
      }
    } catch {
      status = {
        connected: false,
        baseUrl: 'http://127.0.0.1:18422',
        startCommand: 'nektar-memory up'
      }
    } finally {
      loading = false
    }
  }

  async function loadConnectedData() {
    try {
      const spRes = await companionApi.listSpaces()
      spaces = spRes.spaces ?? []
      if (!selectedSpace && spaces.length > 0) {
        selectedSpace = spaces[0].repo
      }
      const targetSpace = selectedSpace || 'personal'
      await Promise.all([
        selectedSpace ? loadSpaceDetails(selectedSpace, noteSearch) : loadSessionsOnly('', noteSearch),
        loadDoors(targetSpace)
      ])
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    }
  }

  async function loadSessionsOnly(space: string, q = '') {
    try {
      const sRes = await companionApi.listSessions(space, q).catch(() => ({ ok: true, count: 0, sessions: [] }))
      sessions = sRes.sessions ?? []
    } catch {
      sessions = []
    }
  }

  async function loadSpaceDetails(space: string, q = '') {
    try {
      const [nRes, bRes, sRes, gRes] = await Promise.all([
        companionApi.listNotes(space, q),
        companionApi.bootPacket(space).catch(() => null),
        companionApi.listSessions(space, q).catch(() => ({ ok: true, count: 0, sessions: [] })),
        companionApi.spaceGraph(space).catch(() => null)
      ])
      notes = nRes.notes ?? []
      sessions = sRes.sessions ?? []
      graphData = gRes
      bootText = bRes?.bootMarkdown ?? bRes?.text ?? ''
      bootTokens = bRes?.approxTokens ?? 0
      handoffOwnerSigned = Boolean(bRes?.handoffOwnerSigned)
      handoffProvenance = bRes?.handoffProvenance ?? ''
      handoffSeq = bRes?.handoffSeq ?? 0
      hasHandoffNote =
        (nRes.notes ?? []).some((n) => (n.path ?? '').toLowerCase() === 'handoff/current.md') ||
        Boolean(bRes?.handoffProvenance)
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    }
  }

  async function loadDoors(space: string) {
    try {
      doorsData = await companionApi.doorsStatus(space)
    } catch {
      doorsData = null
    }
  }

  async function selectSpace(repo: string) {
    selectedSpace = repo
    activeTagFilter = ''
    await Promise.all([loadSpaceDetails(repo, noteSearch), loadDoors(repo)])
  }

  async function openNoteDrawer(n: CompanionNote) {
    selectedNote = n
    selectedNoteConn = null
    if (n.level < 80 && selectedSpace) {
      try {
        selectedNoteConn = await companionApi.noteConnections(selectedSpace, n.seq, n.path ?? '')
      } catch {
        selectedNoteConn = null
      }
    }
  }

  function jumpToNoteSeq(seq?: number) {
    if (!seq) return
    const found = notes.find((n) => n.seq === seq)
    if (found) {
      void openNoteDrawer(found)
    }
  }

  async function runConsolidateCheck() {
    const sp = selectedSpace || 'personal'
    consolidateDrawerOpen = true
    consolidateLoading = true
    try {
      consolidateReport = await companionApi.consolidateBrain(sp, 0.8)
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      consolidateLoading = false
    }
  }

  async function handlePromoteSession(cap: CompanionSessionCapsule) {
    busy = true
    try {
      const target = selectedSpace || cap.space || 'personal'
      const res = await companionApi.promoteSession(cap.sessionId, target)
      toast.success(`Promoted session to ${res.path}`)
      selectedSession = null
      await loadConnectedData()
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  async function handleDeleteSession(cap: CompanionSessionCapsule) {
    const ok = onConfirm
      ? await onConfirm('Forget coding session?', `Remove local session capsule "${cap.sessionId}" from search?`)
      : true
    if (!ok) return
    busy = true
    try {
      await companionApi.deleteSession(cap.sessionId)
      toast.success('Removed session capsule')
      selectedSession = null
      if (selectedSpace) {
        await loadSpaceDetails(selectedSpace, noteSearch)
      } else {
        await loadSessionsOnly('', noteSearch)
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  async function submitNewNote(e: Event) {
    e.preventDefault()
    if (!newNoteText.trim()) return
    busy = true
    try {
      const sp = selectedSpace || 'personal'
      await companionApi.remember({
        shard: sp,
        path: newNotePath.trim() || undefined,
        text: newNoteText,
        level: Number(newNoteTier),
        public: Number(newNoteTier) === 0
      })
      newNoteText = ''
      addNoteDrawerOpen = false
      selectedSpace = sp
      toast.success(`Saved note to ${sp}`)
      await loadConnectedData()
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  async function anchorActiveSpace() {
    if (!selectedSpace) return
    busy = true
    try {
      await companionApi.anchorSpace(selectedSpace)
      toast.success(`Timestamped & sealed snapshot for ${selectedSpace}`)
      await loadConnectedData()
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  async function signActiveHandoff() {
    const sp = selectedSpace || 'brain'
    busy = true
    try {
      const res = await companionApi.signHandoff({ space: sp })
      toast.success(`Handoff signed with your key (seq #${res.result.handoffSeq})`)
      await loadSpaceDetails(sp, noteSearch)
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  async function harvestSpaceDoors() {
    const sp = selectedSpace || 'brain'
    busy = true
    try {
      const res = await companionApi.doorsHarvest(sp, false)
      const n = res.report.secretsVaulted
      if (n === 0) {
        toast.info(`Scanned ${res.report.filesScanned} file(s) — no exposed secrets found`)
      } else {
        toast.success(`Sealed ${n} secret(s) into encrypted Secret Doors`)
      }
      await Promise.all([loadSpaceDetails(sp, noteSearch), loadDoors(sp)])
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  async function handleImportDoors(envText: string): Promise<boolean> {
    busy = true
    try {
      const sp = selectedSpace || 'brain'
      const res = await companionApi.doorsImport(sp, envText)
      toast.success(`Sealed ${res.report.importedCount} secret(s)`)
      await loadDoors(sp)
      return true
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
      return false
    } finally {
      busy = false
    }
  }

  async function handleEnrollDevice(pubHex: string, label: string): Promise<boolean> {
    busy = true
    try {
      const sp = selectedSpace || 'brain'
      doorsData = await companionApi.doorsEnroll(sp, pubHex, label)
      toast.success('Device key enrolled')
      return true
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
      return false
    } finally {
      busy = false
    }
  }

  async function revokeDevice(pubHex: string) {
    const ok = onConfirm
      ? await onConfirm('Revoke device key?', `Device ${shortHash(pubHex, 16)} will immediately lose access to all sealed secrets.`)
      : true
    if (!ok) return
    busy = true
    try {
      const sp = selectedSpace || 'brain'
      doorsData = await companionApi.doorsRevoke(sp, pubHex)
      toast.success('Device key revoked')
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  function copyText(text: string) {
    void navigator.clipboard.writeText(text).catch(() => {})
    toast.success('Copied to clipboard')
  }

  function notePreview(text: string): string {
    const clean = text.replace(/\s+/g, ' ').trim()
    return clean.length > 140 ? `${clean.slice(0, 140)}…` : clean
  }

  function formatRelTime(unixSec: number): string {
    if (!unixSec) return ''
    const diff = Math.max(0, Math.floor(Date.now() / 1000) - unixSec)
    if (diff < 60) return 'just now'
    if (diff < 3600) return `${Math.floor(diff / 60)}m ago`
    if (diff < 86400) return `${Math.floor(diff / 3600)}h ago`
    return `${Math.floor(diff / 86400)}d ago`
  }

  function tierBadge(n: CompanionNote): { label: string; locked: boolean } {
    if (n.level >= 80) return { label: 'Locked', locked: true }
    if (n.public) return { label: 'Public', locked: false }
    return { label: 'Private', locked: false }
  }

  onMount(() => {
    void refreshStatusAndData()
  })

  $effect(() => {
    if (liveTick > 0 && status?.connected) {
      void loadConnectedData()
    }
  })

  const doorCount = $derived(Object.keys(doorsData?.hall?.doors ?? {}).length)
  const graphNodesSorted = $derived(
    [...(graphData?.nodes ?? [])].sort(
      (a, b) => b.outgoingCount + b.backlinkCount - (a.outgoingCount + a.backlinkCount)
    )
  )
  const visibleNotes = $derived(
    activeTagFilter
      ? notes.filter((n) => {
          const node = graphData?.nodes?.find((gn) => gn.seq === n.seq)
          return node?.tags?.includes(activeTagFilter)
        })
      : notes
  )
  const gitRemoteSnippet = $derived(
    `git remote add nektar nektar://${selectedSpace || 'my-brain'}\ngit push nektar main`
  )
</script>

<div class="page-column space-y-7">
  <EscalationQueueBanner
    {liveTick}
    {onOpenVaults}
    onDecided={() => {
      if (status?.connected) void loadConnectedData()
    }}
  />

  <!-- Calm Page Header (1:1 visual match with Rules & History tabs) -->
  <div class="flex flex-wrap items-start justify-between gap-4 pb-6 border-b border-[var(--line)]">
    <div>
      <h1 class="m-0 text-[24px] font-bold tracking-tight text-[var(--ink)]">Memory</h1>
      <p class="mt-1 mb-0 text-[14px] text-[var(--mut)]">
        {#if status?.connected}
          {spaces.length} {spaces.length === 1 ? 'space' : 'spaces'} · {notes.length} {notes.length === 1 ? 'note' : 'notes'} · {sessions.length} {sessions.length === 1 ? 'session' : 'sessions'} · v{status.version ?? '0.1.0'} ✓
        {:else}
          Encrypted, secret-safe, Git-versioned Markdown memory across your AI coding tools.
        {/if}
      </p>
    </div>

    <div class="flex flex-wrap items-center gap-2.5">
      {#if status?.connected}
        <Button variant="secondary" size="sm" onclick={() => void runConsolidateCheck()}>
          <BookCheck size={15} />
          <span>Check Health</span>
        </Button>

        <Button variant="secondary" size="sm" onclick={() => (secretsDrawerOpen = true)}>
          <KeyRound size={15} />
          <span>Secrets</span>
          {#if doorCount > 0}
            <span class="rounded-full bg-[var(--surf2)] px-1.5 py-0.2 text-[11px] font-semibold text-[var(--ink2)] num">
              {doorCount}
            </span>
          {/if}
        </Button>

        <Button variant="primary" size="sm" onclick={() => (addNoteDrawerOpen = true)}>
          <Plus size={16} />
          <span>Add Note</span>
        </Button>

        <DropdownMenu.Root>
          <DropdownMenu.Trigger
            aria-label="Memory actions"
            class="inline-flex h-9 w-9 items-center justify-center rounded-xl border border-[var(--line2)] bg-[var(--surf)] text-[var(--mut)] hover:bg-[var(--surf2)] hover:text-[var(--ink)] cursor-pointer transition-colors duration-150"
          >
            <MoreHorizontal size={17} />
          </DropdownMenu.Trigger>
          <DropdownMenu.Portal>
            <DropdownMenu.Content
              sideOffset={6}
              align="end"
              class="z-50 min-w-[230px] rounded-xl border border-[var(--line2)] bg-[var(--popover-bg)] p-1.5 text-[var(--ink)] shadow-[var(--shadow-pop)]"
            >
              {#if selectedSpace}
                <DropdownMenu.Item
                  onSelect={() => void anchorActiveSpace()}
                  class="flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-[14px] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
                >
                  <ShieldCheck size={15} class="text-[var(--mut)]" />
                  <span>Timestamp &amp; Seal Snapshot</span>
                </DropdownMenu.Item>
                <DropdownMenu.Item
                  onSelect={() => {
                    window.location.href = `/v1/companion/memory/spaces/${encodeURIComponent(selectedSpace)}/export`
                  }}
                  class="flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-[14px] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
                >
                  <Download size={15} class="text-[var(--mut)]" />
                  <span>Download Signed .zip</span>
                </DropdownMenu.Item>
                <DropdownMenu.Separator class="my-1.5 h-px bg-[var(--line)]" />
              {/if}
              <DropdownMenu.Item
                onSelect={() => onOpenSafety?.()}
                class="flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-[14px] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
              >
                <ShieldCheck size={15} class="text-[var(--mut)]" />
                <span>Safety Settings</span>
              </DropdownMenu.Item>
              <DropdownMenu.Item
                onSelect={() => void refreshStatusAndData()}
                class="flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-[14px] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
              >
                <RefreshCw size={15} class="text-[var(--mut)]" />
                <span>Refresh</span>
              </DropdownMenu.Item>
            </DropdownMenu.Content>
          </DropdownMenu.Portal>
        </DropdownMenu.Root>
      {:else}
        <Button variant="secondary" size="sm" onclick={() => void refreshStatusAndData()} disabled={loading}>
          <RefreshCw size={14} class={loading ? 'animate-spin' : ''} />
          <span>Refresh</span>
        </Button>
      {/if}
    </div>
  </div>

  {#if !loading && !status?.connected}
    <div class="rounded-2xl border border-dashed border-[var(--line2)] bg-[var(--surf)] px-6 py-10 text-center space-y-4">
      <div class="mx-auto flex h-12 w-12 items-center justify-center rounded-2xl bg-[var(--surf2)] text-[var(--amber)]">
        <BookOpen size={22} />
      </div>
      <div class="space-y-1">
        <p class="m-0 text-[16px] font-semibold text-[var(--ink)]">Start your local Memory companion</p>
        <p class="mx-auto max-w-[48ch] m-0 text-[14px] text-[var(--mut)]">
          Run <code class="font-mono">nektar-memory</code> locally to browse encrypted Markdown notes, coding sessions, <code class="font-mono">[[wikilinks]]</code>, and sealed secrets right here.
        </p>
      </div>
      <div class="mx-auto flex max-w-[420px] items-center justify-between gap-2 rounded-xl border border-[var(--line)] bg-[var(--surf2)] px-3.5 py-2">
        <code class="text-[13.5px] font-mono text-[var(--ink)]">{status?.startCommand ?? 'nektar-memory up'}</code>
        <Button variant="secondary" size="sm" onclick={() => copyText(status?.startCommand ?? 'nektar-memory up')}>
          <Copy size={14} />
          <span>Copy</span>
        </Button>
      </div>
    </div>
  {:else if status?.connected}
    <!-- Search + SubView Switcher + Space Switcher Row -->
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex flex-wrap items-center gap-2.5 flex-1 min-w-[260px]">
        <form
          onsubmit={(e) => {
            e.preventDefault()
            if (selectedSpace) {
              void loadSpaceDetails(selectedSpace, noteSearch)
            } else {
              void loadSessionsOnly('', noteSearch)
            }
          }}
          class="relative flex-1 min-w-[200px] max-w-[340px]"
        >
          <Search size={16} class="pointer-events-none absolute left-3.5 top-1/2 -translate-y-1/2 text-[var(--mut)]" />
          <input
            bind:value={noteSearch}
            placeholder={subView === 'sessions' ? 'Search coding sessions...' : 'Search notes & links...'}
            class="h-10 w-full rounded-xl border border-[var(--line2)] bg-[var(--surf)] pl-10 pr-3.5 text-[14px] text-[var(--ink)] placeholder:text-[var(--mut2)]"
          />
        </form>

        <div class="inline-flex rounded-xl border border-[var(--line)] bg-[var(--surf2)] p-1">
          <button
            type="button"
            onclick={() => (subView = 'notes')}
            class="rounded-lg px-3 py-1.5 text-[13px] font-medium cursor-pointer transition-colors {subView === 'notes'
              ? 'bg-[var(--surf)] text-[var(--ink)] shadow-xs'
              : 'bg-transparent text-[var(--mut)] hover:text-[var(--ink)]'}"
          >
            Notes <span class="ml-1 text-[11.5px] text-[var(--mut)] num">{notes.length}</span>
          </button>
          <button
            type="button"
            onclick={() => (subView = 'sessions')}
            class="rounded-lg px-3 py-1.5 text-[13px] font-medium cursor-pointer transition-colors {subView === 'sessions'
              ? 'bg-[var(--surf)] text-[var(--ink)] shadow-xs'
              : 'bg-transparent text-[var(--mut)] hover:text-[var(--ink)]'}"
          >
            Sessions <span class="ml-1 text-[11.5px] text-[var(--mut)] num">{sessions.length}</span>
          </button>
          <button
            type="button"
            onclick={() => (subView = 'graph')}
            class="rounded-lg px-3 py-1.5 text-[13px] font-medium cursor-pointer transition-colors {subView === 'graph'
              ? 'bg-[var(--surf)] text-[var(--ink)] shadow-xs'
              : 'bg-transparent text-[var(--mut)] hover:text-[var(--ink)]'}"
          >
            Graph <span class="ml-1 text-[11.5px] text-[var(--mut)] num">{graphData?.edges?.length ?? 0}</span>
          </button>
        </div>
      </div>

      {#if spaces.length > 0}
        <div class="inline-flex flex-wrap rounded-xl border border-[var(--line)] bg-[var(--surf2)] p-1">
          {#each spaces as sp (sp.repo)}
            <button
              type="button"
              onclick={() => void selectSpace(sp.repo)}
              class="rounded-lg px-3 py-1.5 text-[13px] font-medium cursor-pointer transition-colors duration-150 {selectedSpace === sp.repo
                ? 'bg-[var(--surf)] text-[var(--ink)] shadow-xs'
                : 'bg-transparent text-[var(--mut)] hover:text-[var(--ink)]'}"
            >
              {sp.repo}
              <span class="ml-1 text-[11.5px] text-[var(--mut)] num">{sp.fragmentCount}</span>
            </button>
          {/each}
        </div>
      {/if}
    </div>

    {#if hasHandoffNote}
      <div class="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-[var(--line)] bg-[var(--surf)] px-4 py-3">
        <div class="flex items-center gap-2.5 text-[13.5px]">
          {#if handoffOwnerSigned}
            <CheckCircle2 size={16} class="text-[var(--ok)] shrink-0" />
            <span class="font-medium text-[var(--ink)]">Handoff signed by your key</span>
            {#if handoffSeq}
              <span class="text-[12.5px] font-mono text-[var(--mut)]">seq #{handoffSeq}</span>
            {/if}
          {:else}
            <ShieldAlert size={16} class="text-[var(--amber)] shrink-0" />
            <span class="font-medium text-[var(--ink)]">
              {handoffProvenance || 'Unsigned agent draft'}
            </span>
            <span class="text-[13px] text-[var(--mut)]">· Secret unlocks require human approval</span>
          {/if}
        </div>
        <Button variant="secondary" size="sm" onclick={signActiveHandoff} disabled={busy}>
          <ShieldCheck size={14} />
          <span>Sign Handoff</span>
        </Button>
      </div>
    {/if}

    {#if subView === 'notes'}
      {#if activeTagFilter}
        <div class="flex items-center gap-2 text-[13px]">
          <span class="text-[var(--mut)]">Filtered by tag:</span>
          <button
            type="button"
            onclick={() => (activeTagFilter = '')}
            class="inline-flex items-center gap-1.5 rounded-full border border-[var(--line2)] bg-[var(--surf2)] px-2.5 py-0.5 font-mono text-[12px] text-[var(--ink)] cursor-pointer"
          >
            #{activeTagFilter} ×
          </button>
        </div>
      {/if}

      {#if visibleNotes.length === 0}
        <div class="rounded-2xl border border-dashed border-[var(--line2)] bg-[var(--surf)] px-6 py-12 text-center">
          <div class="mx-auto mb-3 flex h-12 w-12 items-center justify-center rounded-2xl bg-[var(--surf2)] text-[var(--mut)]">
            <BookOpen size={22} />
          </div>
          <p class="m-0 text-[16px] font-semibold text-[var(--ink)]">No notes in this space yet</p>
          <p class="mt-1.5 mb-0 text-[14px] text-[var(--mut)]">
            Click <strong class="text-[var(--ink)]">Add Note</strong> or push a Markdown brain via <code class="font-mono">git push nektar main</code>.
          </p>
        </div>
      {:else}
        <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] divide-y divide-[var(--line)] overflow-hidden">
          {#each visibleNotes as n (n.seq)}
            {@const badge = tierBadge(n)}
            {@const gNode = graphData?.nodes?.find((gn) => gn.seq === n.seq)}
            <button
              type="button"
              onclick={() => void openNoteDrawer(n)}
              class="w-full text-left px-5 py-4 hover:bg-[var(--surf2)]/60 transition-colors duration-150 cursor-pointer bg-transparent border-0"
            >
              <div class="flex items-center justify-between gap-3">
                <span class="text-[15px] font-semibold text-[var(--ink)] truncate">
                  {n.path || `Note #${n.seq}`}
                </span>
                <div class="flex items-center gap-2 shrink-0">
                  {#if gNode && (gNode.outgoingCount > 0 || gNode.backlinkCount > 0)}
                    <span class="inline-flex items-center gap-1 text-[12px] text-[var(--mut)] num">
                      <Link2 size={12} />
                      {gNode.outgoingCount + gNode.backlinkCount}
                    </span>
                  {/if}
                  {#if n.anchorTxid}
                    <span class="text-[12px] text-[var(--ok-ink)] font-medium">Sealed ✓</span>
                  {/if}
                  <span
                    class="inline-flex items-center gap-1 rounded-full px-2.5 py-0.5 text-[11.5px] font-medium border {badge.locked
                      ? 'border-[var(--amber-line)] bg-[var(--amber-soft)] text-[var(--amber-ink)]'
                      : 'border-[var(--line2)] bg-[var(--surf2)] text-[var(--mut)]'}"
                  >
                    {#if badge.locked}<Lock size={11} />{/if}
                    <span>{badge.label}</span>
                  </span>
                </div>
              </div>
              <p class="mt-1 mb-0 text-[13.5px] text-[var(--mut)] truncate">
                {notePreview(n.text)}
              </p>
            </button>
          {/each}
        </div>
      {/if}
    {:else if subView === 'sessions'}
      {#if sessions.length === 0}
        <div class="rounded-2xl border border-dashed border-[var(--line2)] bg-[var(--surf)] px-6 py-12 text-center">
          <div class="mx-auto mb-3 flex h-12 w-12 items-center justify-center rounded-2xl bg-[var(--surf2)] text-[var(--mut)]">
            <Clock size={22} />
          </div>
          <p class="m-0 text-[16px] font-semibold text-[var(--ink)]">No coding sessions captured yet</p>
          <p class="mt-1.5 mb-0 max-w-[50ch] mx-auto text-[14px] text-[var(--mut)]">
            Run <code class="font-mono">nektar-memory dock</code> once — completed Claude Code, Cursor, Codex, and Gemini sessions are indexed locally and scrubbed of secrets automatically.
          </p>
        </div>
      {:else}
        <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] divide-y divide-[var(--line)] overflow-hidden">
          {#each sessions as cap (cap.sessionId)}
            <button
              type="button"
              onclick={() => (selectedSession = cap)}
              class="w-full text-left px-5 py-4 hover:bg-[var(--surf2)]/60 transition-colors duration-150 cursor-pointer bg-transparent border-0"
            >
              <div class="flex items-center justify-between gap-3">
                <span class="text-[15px] font-semibold text-[var(--ink)] truncate">
                  {cap.promptGoal || cap.sessionId}
                </span>
                <div class="flex items-center gap-2 shrink-0 text-[12px] text-[var(--mut)]">
                  {#if cap.promotedSeq}
                    <span class="rounded-full border border-[var(--line2)] bg-[var(--surf2)] px-2 py-0.5 text-[11px] font-medium text-[var(--ok-ink)]">
                      Note #{cap.promotedSeq}
                    </span>
                  {/if}
                  <span class="rounded-full border border-[var(--line2)] bg-[var(--surf2)] px-2.5 py-0.5 font-medium text-[var(--ink2)]">
                    {cap.client}
                  </span>
                  <span class="num">{formatRelTime(cap.updatedAt)}</span>
                </div>
              </div>
              <p class="mt-1 mb-0 text-[13.5px] text-[var(--mut)] truncate">
                {#if cap.filesTouched && cap.filesTouched.length > 0}
                  <span class="font-mono text-[12.5px] text-[var(--ink2)]">{cap.filesTouched.slice(0, 3).join(', ')}</span>
                  {#if cap.filesTouched.length > 3}
                    <span> +{cap.filesTouched.length - 3} more</span>
                  {/if}
                  {#if cap.outcomeSummary}
                    <span> · {cap.outcomeSummary}</span>
                  {/if}
                {:else}
                  {cap.outcomeSummary || `${cap.toolCount} tool step(s)`}
                {/if}
              </p>
            </button>
          {/each}
        </div>
      {/if}
    {:else if subView === 'graph'}
      <div class="space-y-4">
        {#if graphData?.tags && graphData.tags.length > 0}
          <div class="flex flex-wrap items-center gap-2 rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-4">
            <span class="text-[12.5px] font-medium text-[var(--mut)] mr-1">Tags:</span>
            {#each graphData.tags as t (t.tag)}
              <button
                type="button"
                onclick={() => {
                  activeTagFilter = t.tag
                  subView = 'notes'
                }}
                class="rounded-full border border-[var(--line2)] bg-[var(--surf2)] px-2.5 py-1 font-mono text-[12px] text-[var(--ink)] hover:border-[var(--ink)] cursor-pointer"
              >
                #{t.tag} <span class="text-[var(--mut)] num">{t.count}</span>
              </button>
            {/each}
          </div>
        {/if}

        {#if graphNodesSorted.length === 0}
          <div class="rounded-2xl border border-dashed border-[var(--line2)] bg-[var(--surf)] px-6 py-12 text-center">
            <div class="mx-auto mb-3 flex h-12 w-12 items-center justify-center rounded-2xl bg-[var(--surf2)] text-[var(--mut)]">
              <Link2 size={22} />
            </div>
            <p class="m-0 text-[16px] font-semibold text-[var(--ink)]">No [[wikilinks]] or Markdown links yet</p>
            <p class="mt-1.5 mb-0 text-[14px] text-[var(--mut)]">
              Link notes with <code class="font-mono">[[Note Title]]</code> or <code class="font-mono">#tags</code> to traverse 1-hop context automatically during recall.
            </p>
          </div>
        {:else}
          <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] divide-y divide-[var(--line)] overflow-hidden">
            {#each graphNodesSorted as gn (gn.seq)}
              <button
                type="button"
                onclick={() => jumpToNoteSeq(gn.seq)}
                class="w-full text-left px-5 py-3.5 hover:bg-[var(--surf2)]/60 transition-colors cursor-pointer bg-transparent border-0 flex items-center justify-between gap-3"
              >
                <div class="min-w-0">
                  <div class="text-[14.5px] font-semibold text-[var(--ink)] truncate">
                    {gn.title || gn.path || `Note #${gn.seq}`}
                  </div>
                  {#if gn.path}
                    <div class="font-mono text-[12px] text-[var(--mut)] truncate">{gn.path}</div>
                  {/if}
                </div>
                <div class="flex items-center gap-3 shrink-0 text-[12.5px] text-[var(--mut)] num">
                  <span>{gn.outgoingCount} outgoing</span>
                  <span>·</span>
                  <span class="font-medium text-[var(--ink2)]">{gn.backlinkCount} backlinks</span>
                </div>
              </button>
            {/each}
          </div>
        {/if}

        {#if graphData?.unresolvedLinks && graphData.unresolvedLinks.length > 0}
          <div class="rounded-2xl border border-[var(--amber-line)] bg-[var(--amber-soft)]/40 p-4 space-y-2">
            <div class="text-[13px] font-semibold text-[var(--amber-ink)]">
              Unresolved [[WikiLinks]] ({graphData.unresolvedLinks.length})
            </div>
            <div class="flex flex-wrap gap-2">
              {#each graphData.unresolvedLinks as ul (`${ul.srcSeq}-${ul.dstTarget}`)}
                <span class="rounded-lg border border-[var(--amber-line)] bg-[var(--surf)] px-2.5 py-1 font-mono text-[12px] text-[var(--ink)]">
                  [[{ul.rawTarget || ul.dstTarget}]] <span class="text-[var(--mut)]">from {ul.srcPath || `#${ul.srcSeq}`}</span>
                </span>
              {/each}
            </div>
          </div>
        {/if}
      </div>
    {/if}

    <XRayAccordion
      title="Git sync (nektar://) & session boot summary"
      subtitle={`~${bootTokens || 400} tokens`}
    >
      <div class="space-y-3 text-[13px]">
        <div class="flex items-center justify-between gap-2 rounded-xl border border-[var(--line)] bg-[var(--surf)] p-3">
          <pre class="m-0 font-mono text-[12px] text-[var(--ink)]">{gitRemoteSnippet}</pre>
          <Button variant="secondary" size="sm" onclick={() => copyText(gitRemoteSnippet)}>
            <Copy size={13} />
            <span>Copy</span>
          </Button>
        </div>
        {#if bootText}
          <div class="rounded-xl border border-[var(--line)] bg-[var(--surf)] p-3">
            <div class="text-[12px] font-medium text-[var(--mut)] mb-1.5">Session boot summary (~{bootTokens} tokens)</div>
            <pre class="m-0 whitespace-pre-wrap font-mono text-[12px] text-[var(--ink2)] max-h-[200px] overflow-y-auto">{bootText}</pre>
          </div>
        {/if}
      </div>
    </XRayAccordion>
  {/if}
</div>

<!-- SideDrawer: Read Full Note + Backlinks & Outgoing Wikilinks -->
<SideDrawer
  open={selectedNote !== null}
  onOpenChange={(o) => {
    if (!o) {
      selectedNote = null
      selectedNoteConn = null
    }
  }}
  title={selectedNote?.path || (selectedNote ? `Note #${selectedNote.seq}` : 'Note')}
  description={selectedNote ? `${selectedSpace} · #${selectedNote.seq}` : ''}
>
  {#if selectedNote}
    <div class="space-y-4">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div class="flex flex-wrap items-center gap-2 text-[12.5px]">
          <span class="rounded-full border border-[var(--line2)] bg-[var(--surf2)] px-2.5 py-0.5 font-medium text-[var(--ink2)]">
            {tierBadge(selectedNote).label} (L{selectedNote.level})
          </span>
          {#if selectedNote.anchorTxid}
            <span class="font-mono text-[12px] text-[var(--ok-ink)]">
              tx {shortHash(selectedNote.anchorTxid, 14)}
            </span>
          {/if}
          {#if selectedNoteConn?.tags}
            {#each selectedNoteConn.tags as tag (tag)}
              <span class="rounded-full bg-[var(--surf2)] px-2 py-0.5 font-mono text-[11.5px] text-[var(--mut)]">#{tag}</span>
            {/each}
          {/if}
        </div>
        <Button variant="secondary" size="sm" onclick={() => selectedNote && copyText(selectedNote.text)}>
          <Copy size={13} />
          <span>Copy</span>
        </Button>
      </div>

      <pre class="m-0 whitespace-pre-wrap break-words rounded-2xl border border-[var(--line)] bg-[var(--surf2)] p-4 font-mono text-[13px] leading-relaxed text-[var(--ink)]">{selectedNote.text}</pre>

      {#if selectedNoteConn && ((selectedNoteConn.backlinks?.length ?? 0) > 0 || (selectedNoteConn.outgoing?.length ?? 0) > 0)}
        <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-4 space-y-3 text-[13px]">
          {#if selectedNoteConn.backlinks && selectedNoteConn.backlinks.length > 0}
            <div class="space-y-1.5">
              <div class="text-[12px] font-semibold uppercase tracking-wide text-[var(--mut)]">
                Backlinks ({selectedNoteConn.backlinks.length})
              </div>
              <div class="flex flex-wrap gap-2">
                {#each selectedNoteConn.backlinks as bl (`in-${bl.srcSeq}-${bl.dstTarget}`)}
                  <button
                    type="button"
                    onclick={() => jumpToNoteSeq(bl.srcSeq)}
                    class="inline-flex items-center gap-1.5 rounded-lg border border-[var(--line2)] bg-[var(--surf2)] px-2.5 py-1 font-mono text-[12px] text-[var(--ink)] hover:border-[var(--ink)] cursor-pointer"
                  >
                    <Link2 size={12} />
                    <span>{bl.srcPath || `Note #${bl.srcSeq}`}</span>
                  </button>
                {/each}
              </div>
            </div>
          {/if}

          {#if selectedNoteConn.outgoing && selectedNoteConn.outgoing.length > 0}
            <div class="space-y-1.5">
              <div class="text-[12px] font-semibold uppercase tracking-wide text-[var(--mut)]">
                Linked Notes ({selectedNoteConn.outgoing.length})
              </div>
              <div class="flex flex-wrap gap-2">
                {#each selectedNoteConn.outgoing as out (`out-${out.dstTarget}-${out.kind}`)}
                  <button
                    type="button"
                    disabled={!out.dstSeq}
                    onclick={() => jumpToNoteSeq(out.dstSeq)}
                    class="inline-flex items-center gap-1.5 rounded-lg border border-[var(--line2)] bg-[var(--surf2)] px-2.5 py-1 font-mono text-[12px] {out.dstSeq
                      ? 'text-[var(--ink)] hover:border-[var(--ink)] cursor-pointer'
                      : 'text-[var(--mut)] opacity-75 cursor-default'}"
                  >
                    <ArrowRight size={12} />
                    <span>{out.dstPath || out.rawTarget || out.dstTarget}</span>
                  </button>
                {/each}
              </div>
            </div>
          {/if}
        </div>
      {/if}
    </div>
  {/if}
</SideDrawer>

<!-- SideDrawer: Inspect Passive Coding Session Capsule -->
<SideDrawer
  open={selectedSession !== null}
  onOpenChange={(o) => {
    if (!o) selectedSession = null
  }}
  title={selectedSession?.promptGoal || 'Coding Session'}
  description={selectedSession ? `${selectedSession.client} · ${selectedSession.space} · ${formatRelTime(selectedSession.updatedAt)}` : ''}
>
  {#if selectedSession}
    <div class="space-y-4 text-[13.5px]">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <span class="font-mono text-[12px] text-[var(--mut)]">{selectedSession.sessionId}</span>
        <div class="flex items-center gap-2">
          <Button variant="secondary" size="sm" onclick={() => selectedSession && void handleDeleteSession(selectedSession)} disabled={busy}>
            <Trash2 size={13} />
            <span>Forget</span>
          </Button>
          <Button variant="primary" size="sm" onclick={() => selectedSession && void handlePromoteSession(selectedSession)} disabled={busy}>
            <Plus size={14} />
            <span>{selectedSession.promotedSeq ? 'Promote Again' : 'Promote to Note'}</span>
          </Button>
        </div>
      </div>

      {#if selectedSession.outcomeSummary}
        <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf2)] p-4 space-y-1">
          <div class="text-[12px] font-semibold uppercase tracking-wide text-[var(--mut)]">Outcome</div>
          <p class="m-0 text-[var(--ink)] leading-relaxed">{selectedSession.outcomeSummary}</p>
        </div>
      {/if}

      {#if selectedSession.filesTouched && selectedSession.filesTouched.length > 0}
        <div class="space-y-1.5">
          <div class="text-[12px] font-semibold uppercase tracking-wide text-[var(--mut)]">
            Files Touched ({selectedSession.filesTouched.length})
          </div>
          <div class="flex flex-wrap gap-1.5">
            {#each selectedSession.filesTouched as fp (fp)}
              <span class="rounded-lg border border-[var(--line2)] bg-[var(--surf2)] px-2.5 py-1 font-mono text-[12px] text-[var(--ink)]">
                {fp}
              </span>
            {/each}
          </div>
        </div>
      {/if}

      {#if selectedSession.commandsRun && selectedSession.commandsRun.length > 0}
        <div class="space-y-1.5">
          <div class="text-[12px] font-semibold uppercase tracking-wide text-[var(--mut)]">
            Commands ({selectedSession.commandsRun.length})
          </div>
          <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)] p-3 space-y-1 font-mono text-[12px] text-[var(--ink2)]">
            {#each selectedSession.commandsRun as cmd (cmd)}
              <div class="truncate">$ {cmd}</div>
            {/each}
          </div>
        </div>
      {/if}
    </div>
  {/if}
</SideDrawer>

<!-- SideDrawer: Zero-LLM Consolidate Health Check -->
<SideDrawer
  bind:open={consolidateDrawerOpen}
  onOpenChange={(o) => (consolidateDrawerOpen = o)}
  title="Memory Health & Consolidation"
  description={`Zero-LLM duplicate, conflicting-fact, and broken-wikilink check for ${selectedSpace || 'personal'}.`}
>
  <div class="space-y-4 text-[13.5px]">
    {#if consolidateLoading}
      <p class="text-[var(--mut)]">Scanning {selectedSpace || 'space'} deterministically…</p>
    {:else if consolidateReport}
      <div class="flex items-center justify-between rounded-2xl border border-[var(--line)] bg-[var(--surf2)] px-4 py-3">
        <div class="flex items-center gap-2.5">
          {#if consolidateReport.ok}
            <CheckCircle2 size={18} class="text-[var(--ok)]" />
            <span class="font-semibold text-[var(--ink)]">Clean — no duplicates, conflicts, or broken links</span>
          {:else}
            <AlertTriangle size={18} class="text-[var(--amber)]" />
            <span class="font-semibold text-[var(--ink)]">Issues found across {consolidateReport.filesScanned} file(s)</span>
          {/if}
        </div>
        <Button variant="secondary" size="sm" onclick={() => void runConsolidateCheck()}>
          <RefreshCw size={13} />
          <span>Re-scan</span>
        </Button>
      </div>

      {#if consolidateReport.conflicts && consolidateReport.conflicts.length > 0}
        <div class="space-y-2">
          <div class="text-[12px] font-semibold uppercase tracking-wide text-[var(--amber-ink)]">
            Conflicting Active Facts ({consolidateReport.conflicts.length})
          </div>
          {#each consolidateReport.conflicts as cf (cf.key)}
            <div class="rounded-xl border border-[var(--amber-line)] bg-[var(--surf)] p-3 space-y-1.5">
              <div class="font-mono text-[12.5px] font-semibold text-[var(--ink)]">{cf.kind}: {cf.key}</div>
              {#each cf.entries as ent (`${ent.file}:${ent.line}`)}
                <div class="font-mono text-[12px] text-[var(--mut)]">
                  {ent.file}:{ent.line} → <span class="text-[var(--ink)]">{ent.value}</span>
                </div>
              {/each}
            </div>
          {/each}
        </div>
      {/if}

      {#if consolidateReport.duplicates && consolidateReport.duplicates.length > 0}
        <div class="space-y-2">
          <div class="text-[12px] font-semibold uppercase tracking-wide text-[var(--mut)]">
            Near-Duplicate Notes ({consolidateReport.duplicates.length})
          </div>
          {#each consolidateReport.duplicates as dup (`${dup.fileA}-${dup.fileB}`)}
            <div class="rounded-xl border border-[var(--line)] bg-[var(--surf)] p-3 font-mono text-[12px]">
              <div class="text-[var(--ink)]">{dup.fileA} ↔ {dup.fileB}</div>
              <div class="text-[var(--mut)] mt-0.5">{Math.round(dup.similarity * 100)}% shingle match ({dup.kind})</div>
            </div>
          {/each}
        </div>
      {/if}

      {#if consolidateReport.brokenWikiLinks && consolidateReport.brokenWikiLinks.length > 0}
        <div class="space-y-2">
          <div class="text-[12px] font-semibold uppercase tracking-wide text-[var(--mut)]">
            Broken [[WikiLinks]] ({consolidateReport.brokenWikiLinks.length})
          </div>
          {#each consolidateReport.brokenWikiLinks as bw (`${bw.file}:${bw.line}:${bw.target}`)}
            <div class="rounded-xl border border-[var(--line)] bg-[var(--surf)] px-3 py-2 font-mono text-[12px] text-[var(--ink)]">
              [[{bw.target}]] <span class="text-[var(--mut)]">in {bw.file}:{bw.line}</span>
            </div>
          {/each}
        </div>
      {/if}
    {/if}
  </div>
</SideDrawer>

<!-- SideDrawer: Add Note -->
<SideDrawer
  bind:open={addNoteDrawerOpen}
  onOpenChange={(o) => (addNoteDrawerOpen = o)}
  title="Add Note"
  description="Use [[Note Title]] or #tags to connect notes, and wrap secrets in > [!LOCK]."
>
  <form onsubmit={submitNewNote} class="space-y-4">
    <label class="flex flex-col gap-1.5">
      <span class="text-[13px] font-medium text-[var(--mut)]">File path</span>
      <input
        bind:value={newNotePath}
        placeholder="memory/note.md"
        class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3.5 text-[14px] font-mono text-[var(--ink)]"
      />
    </label>
    <label class="flex flex-col gap-1.5">
      <span class="text-[13px] font-medium text-[var(--mut)]">Privacy</span>
      <select
        bind:value={newNoteTier}
        class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3.5 text-[14px] text-[var(--ink)]"
      >
        <option value={25}>Private (your AI + you)</option>
        <option value={80}>Locked (encrypted vault — hidden from AI)</option>
        <option value={0}>Public</option>
      </select>
    </label>
    <label class="flex flex-col gap-1.5">
      <span class="text-[13px] font-medium text-[var(--mut)]">Markdown content</span>
      <textarea
        bind:value={newNoteText}
        rows={8}
        placeholder="Write your note..."
        class="w-full rounded-xl border border-[var(--line2)] bg-[var(--surf)] p-3.5 text-[14px] font-mono text-[var(--ink)]"
      ></textarea>
    </label>
    <div class="flex justify-end gap-2 pt-2">
      <Button variant="secondary" size="sm" onclick={() => (addNoteDrawerOpen = false)}>Cancel</Button>
      <Button variant="primary" size="sm" type="submit" disabled={busy || !newNoteText.trim()}>
        {busy ? 'Saving...' : 'Save Note'}
      </Button>
    </div>
  </form>
</SideDrawer>

<!-- SideDrawer: Secret Doors & Devices -->
<BrainSecretsDrawer
  bind:open={secretsDrawerOpen}
  onOpenChange={(o) => (secretsDrawerOpen = o)}
  spaceName={selectedSpace || 'brain'}
  {doorsData}
  {busy}
  onHarvest={harvestSpaceDoors}
  onImportDoors={handleImportDoors}
  onEnrollDevice={handleEnrollDevice}
  onRevokeDevice={revokeDevice}
/>
