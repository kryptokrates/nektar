<script lang="ts">
  import { onMount } from 'svelte'
  import { DropdownMenu } from 'bits-ui'
  import { toast } from 'svelte-sonner'
  import {
    Activity,
    BookOpen,
    CheckCircle2,
    Code2,
    Copy,
    Download,
    KeyRound,
    Lock,
    MoreHorizontal,
    Plus,
    RefreshCw,
    Search,
    ShieldAlert,
    ShieldCheck
  } from '../lib/icons'
  import {
    companionApi,
    type CompanionAccessLog,
    type CompanionClient,
    type CompanionDoorsResponse,
    type CompanionNote,
    type CompanionSpace,
    type CompanionStatus
  } from '../lib/companionApi'
  import { shortHash } from '../lib/format'
  import Button from './ui/Button.svelte'
  import SideDrawer from './ui/SideDrawer.svelte'
  import XRayAccordion from './ui/XRayAccordion.svelte'
  import EscalationQueueBanner from './EscalationQueueBanner.svelte'
  import BrainAppsDrawer from './BrainAppsDrawer.svelte'
  import BrainSecretsDrawer from './BrainSecretsDrawer.svelte'
  import ILangProtocolPanel from './ILangProtocolPanel.svelte'

  interface Props {
    ledger?: string
    liveTick?: number
    onConfirm?: (title: string, detail: string) => Promise<boolean>
    onOpenVaults?: () => void
    onOpenPasses?: () => void
    onTestModeInCheck?: (mode: string) => void
  }

  let {
    ledger = 'default',
    liveTick = 0,
    onConfirm,
    onOpenVaults,
    onOpenPasses,
    onTestModeInCheck
  }: Props = $props()

  let status = $state<CompanionStatus | null>(null)
  let loading = $state(true)
  let busy = $state(false)

  let spaces = $state<CompanionSpace[]>([])
  let selectedSpace = $state('')
  let notes = $state<CompanionNote[]>([])
  let noteSearch = $state('')
  let bootText = $state('')
  let bootTokens = $state(0)
  let handoffOwnerSigned = $state(false)
  let handoffProvenance = $state('')
  let handoffSeq = $state(0)
  let hasHandoffNote = $state(false)

  let clients = $state<CompanionClient[]>([])
  let accessLogs = $state<CompanionAccessLog[]>([])
  let busyClient = $state<string | null>(null)
  let doorsData = $state<CompanionDoorsResponse | null>(null)

  // Calm SideDrawers (matches LawBookView & AuditLedgerView rhythm)
  let appsDrawerOpen = $state(false)
  let secretsDrawerOpen = $state(false)
  let addNoteDrawerOpen = $state(false)
  let protocolDrawerOpen = $state(false)
  let selectedNote = $state<CompanionNote | null>(null)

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
      const [spRes, clRes, logRes] = await Promise.all([
        companionApi.listSpaces(),
        companionApi.dockClients(),
        companionApi.accessLog(30)
      ])
      spaces = spRes.spaces ?? []
      clients = clRes.clients ?? []
      accessLogs = logRes.entries ?? []
      if (!selectedSpace && spaces.length > 0) {
        selectedSpace = spaces[0].repo
      }
      const targetSpace = selectedSpace || 'brain'
      await Promise.all([
        selectedSpace ? loadSpaceDetails(selectedSpace, noteSearch) : Promise.resolve(),
        loadDoors(targetSpace)
      ])
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    }
  }

  async function loadSpaceDetails(space: string, q = '') {
    try {
      const [nRes, bRes] = await Promise.all([
        companionApi.listNotes(space, q),
        companionApi.bootPacket(space).catch(() => null)
      ])
      notes = nRes.notes ?? []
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
    await Promise.all([loadSpaceDetails(repo, noteSearch), loadDoors(repo)])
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
      toast.success(`Sealed ${selectedSpace} on Bitcoin`)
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

  async function toggleClient(c: CompanionClient) {
    busyClient = c.id
    try {
      const res = await companionApi.dockApply({ clients: [c.id], uninstall: c.docked })
      const first = res.results?.[0]
      if (first?.error) {
        toast.error(`${c.label}: ${first.error}`)
      } else {
        toast.success(`${c.label} ${c.docked ? 'disconnected' : 'connected'}`)
      }
      await loadConnectedData()
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busyClient = null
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

  const connectedClientsCount = $derived(clients.filter((c) => c.docked).length)
  const doorCount = $derived(Object.keys(doorsData?.hall?.doors ?? {}).length)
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
          {spaces.length} {spaces.length === 1 ? 'space' : 'spaces'} · {notes.length} {notes.length === 1 ? 'note' : 'notes'} · Connected (v{status.version ?? '0.3.4'}) ✓
        {:else}
          Encrypted, Git-versioned Markdown notes for your AI agents.
        {/if}
      </p>
    </div>

    <div class="flex flex-wrap items-center gap-2.5">
      {#if status?.connected}
        <Button variant="secondary" size="sm" onclick={() => (appsDrawerOpen = true)}>
          <Activity size={15} />
          <span>Apps</span>
          {#if connectedClientsCount > 0}
            <span class="rounded-full bg-[var(--surf2)] px-1.5 py-0.2 text-[11px] font-semibold text-[var(--ink2)] num">
              {connectedClientsCount}
            </span>
          {/if}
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
                  <span>Seal Space on Bitcoin</span>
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
                onSelect={() => (protocolDrawerOpen = true)}
                class="flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-[14px] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
              >
                <Code2 size={15} class="text-[var(--mut)]" />
                <span>Protocol &amp; Safety Packs</span>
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
    <!-- Calm Empty State matching AuditLedgerView -->
    <div class="rounded-2xl border border-dashed border-[var(--line2)] bg-[var(--surf)] px-6 py-10 text-center space-y-4">
      <div class="mx-auto flex h-12 w-12 items-center justify-center rounded-2xl bg-[var(--surf2)] text-[var(--amber)]">
        <BookOpen size={22} />
      </div>
      <div class="space-y-1">
        <p class="m-0 text-[16px] font-semibold text-[var(--ink)]">Start your local Memory companion</p>
        <p class="mx-auto max-w-[46ch] m-0 text-[14px] text-[var(--mut)]">
          Run <code class="font-mono">nektar-memory</code> locally to browse Markdown notes, connect Hermes or Claude, and manage sealed secrets right here.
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
    <!-- Calm Search + Space Switcher Row (matches AuditLedgerView filter bar) -->
    <div class="flex flex-wrap items-center justify-between gap-3">
      <form
        onsubmit={(e) => {
          e.preventDefault()
          if (selectedSpace) void loadSpaceDetails(selectedSpace, noteSearch)
        }}
        class="relative flex-1 min-w-[220px] max-w-[380px]"
      >
        <Search size={16} class="pointer-events-none absolute left-3.5 top-1/2 -translate-y-1/2 text-[var(--mut)]" />
        <input
          bind:value={noteSearch}
          placeholder="Search notes..."
          class="h-10 w-full rounded-xl border border-[var(--line2)] bg-[var(--surf)] pl-10 pr-3.5 text-[14px] text-[var(--ink)] placeholder:text-[var(--mut2)]"
        />
      </form>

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

    <!-- Quiet 1-Line Handoff Status Strip (only shown when handoff/CURRENT.md exists) -->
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

    <!-- Clean 2-Line Clickable Note List (matches LawBookView & AuditLedgerView) -->
    {#if notes.length === 0}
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
        {#each notes as n (n.seq)}
          {@const badge = tierBadge(n)}
          <button
            type="button"
            onclick={() => (selectedNote = n)}
            class="w-full text-left px-5 py-4 hover:bg-[var(--surf2)]/60 transition-colors duration-150 cursor-pointer bg-transparent border-0"
          >
            <div class="flex items-center justify-between gap-3">
              <span class="text-[15px] font-semibold text-[var(--ink)] truncate">
                {n.path || `Note #${n.seq}`}
              </span>
              <div class="flex items-center gap-2 shrink-0">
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

    <!-- Single Collapsed Technical Details Accordion -->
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

<!-- SideDrawer: Read Full Note -->
<SideDrawer
  open={selectedNote !== null}
  onOpenChange={(o) => {
    if (!o) selectedNote = null
  }}
  title={selectedNote?.path || (selectedNote ? `Note #${selectedNote.seq}` : 'Note')}
  description={selectedNote ? `${selectedSpace} · #${selectedNote.seq}` : ''}
>
  {#if selectedNote}
    <div class="space-y-4">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div class="flex items-center gap-2 text-[12.5px]">
          <span class="rounded-full border border-[var(--line2)] bg-[var(--surf2)] px-2.5 py-0.5 font-medium text-[var(--ink2)]">
            {tierBadge(selectedNote).label} (L{selectedNote.level})
          </span>
          {#if selectedNote.anchorTxid}
            <span class="font-mono text-[12px] text-[var(--ok-ink)]">
              tx {shortHash(selectedNote.anchorTxid, 14)}
            </span>
          {/if}
        </div>
        <Button variant="secondary" size="sm" onclick={() => selectedNote && copyText(selectedNote.text)}>
          <Copy size={13} />
          <span>Copy</span>
        </Button>
      </div>
      <pre class="m-0 whitespace-pre-wrap break-words rounded-2xl border border-[var(--line)] bg-[var(--surf2)] p-4 font-mono text-[13px] leading-relaxed text-[var(--ink)]">{selectedNote.text}</pre>
    </div>
  {/if}
</SideDrawer>

<!-- SideDrawer: Add Note -->
<SideDrawer
  bind:open={addNoteDrawerOpen}
  onOpenChange={(o) => (addNoteDrawerOpen = o)}
  title="Add Note"
  description="Wrap sensitive lines in > [!LOCK] to encrypt them automatically."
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

<!-- SideDrawer: Connected AI Apps -->
<BrainAppsDrawer
  bind:open={appsDrawerOpen}
  onOpenChange={(o) => (appsDrawerOpen = o)}
  {clients}
  {accessLogs}
  {busyClient}
  onToggleClient={toggleClient}
/>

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

<!-- SideDrawer: Protocol & Safety Packs (tucked cleanly out of main canvas) -->
<SideDrawer
  bind:open={protocolDrawerOpen}
  onOpenChange={(o) => (protocolDrawerOpen = o)}
  title="Protocol & Safety Packs"
  description="Apply Hermes safety packs, toggle the Robot Judge write gate, or test offline iLang blocks."
  widthClass="max-w-[760px]"
>
  <ILangProtocolPanel
    {ledger}
    {selectedSpace}
    {status}
    onRefreshCompanion={refreshStatusAndData}
    {onOpenVaults}
    {onOpenPasses}
    onOpenDoors={() => {
      protocolDrawerOpen = false
      secretsDrawerOpen = true
    }}
    {onTestModeInCheck}
  />
</SideDrawer>
