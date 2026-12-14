<script lang="ts">
  import { onMount } from 'svelte'
  import { toast } from 'svelte-sonner'
  import {
    Activity,
    BookOpen,
    CheckCircle2,
    Copy,
    Download,
    FolderTree,
    GitBranch,
    KeyRound,
    Lock,
    Plus,
    RefreshCw,
    Search,
    ShieldAlert,
    ShieldCheck,
    Sparkles,
    Trash2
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
  import XRayAccordion from './ui/XRayAccordion.svelte'
  import EscalationQueueBanner from './EscalationQueueBanner.svelte'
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

  type SubTab = 'spaces' | 'apps' | 'doors' | 'ilang'
  let subTab = $state<SubTab>('spaces')

  let status = $state<CompanionStatus | null>(null)
  let loading = $state(true)
  let busy = $state(false)

  // Spaces & Mem-Forever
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
  let handoffScopeInput = $state('')
  let showAddNote = $state(false)
  let newNotePath = $state('memory/note.md')
  let newNoteText = $state('')
  let newNoteTier = $state(25)

  // Connected Agents & Apps
  let clients = $state<CompanionClient[]>([])
  let accessLogs = $state<CompanionAccessLog[]>([])
  let busyClient = $state<string | null>(null)

  // Cryptographic Doors & L80 blogs
  let doorsData = $state<CompanionDoorsResponse | null>(null)
  let ledgerEnvText = $state('')
  let enrollPubHex = $state('')
  let enrollLabel = $state('')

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
      hasHandoffNote = (nRes.notes ?? []).some((n) => (n.path ?? '').toLowerCase() === 'handoff/current.md') || Boolean(bRes?.handoffProvenance)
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
      showAddNote = false
      selectedSpace = sp
      toast.success(`Saved encrypted note to ${sp}`)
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
      toast.success(`Anchored ${selectedSpace}`)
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
      const res = await companionApi.signHandoff({
        space: sp,
        scope: handoffScopeInput.trim() || undefined
      })
      toast.success(`Signed handoff/CURRENT.md with BRC-100 owner key (seq #${res.result.handoffSeq})`)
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
        toast.info(`Scanned ${res.report.filesScanned} file(s) in ${sp} — zero unencrypted secrets found`)
      } else {
        toast.success(`Vaulted ${n} secret(s) into bsecret://${sp}/* and replaced with {{DOOR}} tokens`)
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

  async function submitImportDoors(e: Event) {
    e.preventDefault()
    if (!ledgerEnvText.trim()) return
    busy = true
    try {
      const sp = selectedSpace || 'brain'
      const res = await companionApi.doorsImport(sp, ledgerEnvText)
      ledgerEnvText = ''
      toast.success(`Sealed ${res.report.importedCount} door(s) into bsecret:// + borg`)
      await loadDoors(sp)
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  async function submitEnrollDevice(e: Event) {
    e.preventDefault()
    if (!enrollPubHex.trim()) return
    busy = true
    try {
      const sp = selectedSpace || 'brain'
      doorsData = await companionApi.doorsEnroll(sp, enrollPubHex.trim(), enrollLabel.trim())
      enrollPubHex = ''
      enrollLabel = ''
      toast.success('Device key enrolled in borg hall')
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  async function revokeDevice(pubHex: string) {
    const ok = onConfirm
      ? await onConfirm('Revoke device key?', `Device ${shortHash(pubHex, 16)} will immediately lose access to all bsecret:// doors and rotate the hall epoch.`)
      : true
    if (!ok) return
    busy = true
    try {
      const sp = selectedSpace || 'brain'
      doorsData = await companionApi.doorsRevoke(sp, pubHex)
      toast.success('Device revoked and revocation root rotated')
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  function copyCmd(text: string) {
    void navigator.clipboard.writeText(text).catch(() => {})
    toast.success('Copied to clipboard')
  }

  onMount(() => {
    void refreshStatusAndData()
  })

  $effect(() => {
    if (liveTick > 0 && status?.connected) {
      void loadConnectedData()
    }
  })

  const doorList = $derived(Object.values(doorsData?.hall?.doors ?? {}))
  const deviceList = $derived(Object.values(doorsData?.hall?.devices ?? {}))
  const gitRemoteSnippet = $derived(
    `git remote add nektar nektar://${selectedSpace || 'my-brain'}\ngit push nektar main`
  )
</script>

<div class="mx-auto max-w-[960px] px-4 py-6 sm:px-8 space-y-6">
  <!-- Attended Escalation Banner (surfaces held Top-Door & Prompt-Injection door_unlock holds right inside Brain!) -->
  <EscalationQueueBanner
    {liveTick}
    {onOpenVaults}
    onDecided={() => {
      if (status?.connected) void loadConnectedData()
    }}
  />

  <!-- Header & Companion Status -->
  <div class="flex flex-wrap items-start justify-between gap-4">
    <div>
      <h1 class="text-[22px] font-bold tracking-tight text-[var(--ink)] m-0">Working Brain</h1>
      <p class="mt-1 text-[14px] text-[var(--mut)] m-0">
        Encrypted Git Markdown, Mem-Forever brains, 100% offline MIT iLang, connected agents, and cryptographic doors — managed from this single console.
      </p>
    </div>
    <div class="flex items-center gap-2">
      {#if status?.connected}
        <span class="inline-flex items-center gap-1.5 rounded-full border border-[var(--ok-line)] bg-[var(--ok-soft)] px-3 py-1 text-[12.5px] font-medium text-[var(--ok-ink)]">
          <CheckCircle2 size={14} />
          <span>nektar-memory v{status.version ?? '0.2.0'}</span>
        </span>
      {:else}
        <span class="inline-flex items-center gap-1.5 rounded-full border border-[var(--line2)] bg-[var(--surf2)] px-3 py-1 text-[12.5px] font-medium text-[var(--mut)]">
          <span>Companion offline</span>
        </span>
      {/if}
      <Button variant="secondary" size="sm" onclick={() => refreshStatusAndData()} disabled={loading}>
        <RefreshCw size={14} class={loading ? 'animate-spin' : ''} />
        <span>Refresh</span>
      </Button>
    </div>
  </div>

  {#if !loading && !status?.connected}
    <!-- Calm Zero-Noise Offline Card when nektar-memory is not running -->
    <section class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-6 space-y-4">
      <div class="flex items-start gap-3">
        <div class="rounded-xl bg-[var(--amber-soft)] p-2.5 text-[var(--amber-ink)]">
          <BookOpen size={20} />
        </div>
        <div class="space-y-1">
          <h2 class="text-[16px] font-semibold text-[var(--ink)] m-0">Start your local Working Brain companion</h2>
          <p class="text-[14px] text-[var(--mut)] m-0">
            Your Robot Judge stays 100% pure on <code class="font-mono">:18420</code>. Start the headless <code class="font-mono">nektar-memory</code> companion to manage Markdown Spaces, 100% offline MIT iLang, Hermes / Claude / Cursor MCP docking, and <code class="font-mono">bsecret://</code> doors right inside this tab.
          </p>
        </div>
      </div>

      <div class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-[var(--line)] bg-[var(--surf2)] px-3.5 py-2.5">
        <code class="text-[13.5px] font-mono text-[var(--ink)]">{status?.startCommand ?? 'nektar-memory up'}</code>
        <Button variant="secondary" size="sm" onclick={() => copyCmd(status?.startCommand ?? 'nektar-memory up')}>
          <Copy size={14} />
          <span>Copy</span>
        </Button>
      </div>

      <p class="text-[12.5px] text-[var(--mut)] m-0">
        Looking for <code class="font-mono">git push nektar main</code>? Install helpers once with <code class="font-mono">nektar-memory remote-install</code>.
      </p>
    </section>
  {:else if status?.connected}
    <!-- Sub-Navigation Pills -->
    <div class="flex flex-wrap items-center gap-1.5 rounded-xl border border-[var(--line)] bg-[var(--surf2)] p-1 w-fit">
      <button
        type="button"
        onclick={() => (subTab = 'spaces')}
        class="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-[13.5px] font-medium cursor-pointer transition-colors {subTab === 'spaces'
          ? 'bg-[var(--surf)] text-[var(--ink)] shadow-xs'
          : 'text-[var(--mut)] hover:text-[var(--ink)]'}"
      >
        <FolderTree size={14} />
        <span>Spaces ({spaces.length})</span>
      </button>
      <button
        type="button"
        onclick={() => (subTab = 'apps')}
        class="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-[13.5px] font-medium cursor-pointer transition-colors {subTab === 'apps'
          ? 'bg-[var(--surf)] text-[var(--ink)] shadow-xs'
          : 'text-[var(--mut)] hover:text-[var(--ink)]'}"
      >
        <Activity size={14} />
        <span>Agents &amp; Apps ({clients.filter((c) => c.docked).length})</span>
      </button>
      <button
        type="button"
        onclick={() => (subTab = 'doors')}
        class="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-[13.5px] font-medium cursor-pointer transition-colors {subTab === 'doors'
          ? 'bg-[var(--surf)] text-[var(--ink)] shadow-xs'
          : 'text-[var(--mut)] hover:text-[var(--ink)]'}"
      >
        <KeyRound size={14} />
        <span>Doors &amp; Logs ({doorList.length})</span>
      </button>
      <button
        type="button"
        onclick={() => (subTab = 'ilang')}
        class="inline-flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-[13.5px] font-medium cursor-pointer transition-colors {subTab === 'ilang'
          ? 'bg-[var(--surf)] text-[var(--ink)] shadow-xs'
          : 'text-[var(--mut)] hover:text-[var(--ink)]'}"
      >
        <Sparkles size={14} />
        <span>Offline iLang</span>
      </button>
    </div>

    {#if subTab === 'spaces'}
      <div class="grid grid-cols-1 gap-5 md:grid-cols-[240px_1fr]">
        <!-- Space Sidebar -->
        <aside class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-3.5 space-y-2 h-fit">
          <div class="flex items-center justify-between px-1">
            <span class="text-[12.5px] font-semibold uppercase tracking-wide text-[var(--mut)]">Spaces</span>
            <button
              type="button"
              onclick={() => (showAddNote = !showAddNote)}
              class="inline-flex items-center gap-1 rounded-lg px-2 py-1 text-[12.5px] font-medium text-[var(--amber-ink)] hover:bg-[var(--amber-soft)] cursor-pointer"
            >
              <Plus size={13} />
              <span>Note</span>
            </button>
          </div>
          {#if spaces.length === 0}
            <p class="px-1 py-3 text-[13px] text-[var(--mut)] m-0">No Spaces yet. Save a note or push via <code class="font-mono">git push nektar main</code>.</p>
          {:else}
            {#each spaces as sp (sp.repo)}
              <button
                type="button"
                onclick={() => selectSpace(sp.repo)}
                class="w-full text-left rounded-xl px-3 py-2.5 transition-colors cursor-pointer {selectedSpace === sp.repo
                  ? 'bg-[var(--surf2)] text-[var(--ink)] border border-[var(--line2)]'
                  : 'text-[var(--ink2)] hover:bg-[var(--surf2)] border border-transparent'}"
              >
                <div class="flex items-center justify-between gap-2">
                  <span class="text-[14px] font-medium truncate">{sp.repo}</span>
                  <span class="text-[11.5px] font-mono text-[var(--mut)]">{sp.fragmentCount}</span>
                </div>
                <div class="mt-0.5 flex items-center gap-2 text-[11.5px] text-[var(--mut)]">
                  <span>{sp.branch || 'main'}</span>
                  <span>·</span>
                  <span>{sp.anchorCount} anchored</span>
                </div>
              </button>
            {/each}
          {/if}
        </aside>

        <!-- Active Space Details -->
        <div class="space-y-4">
          {#if showAddNote}
            <form onsubmit={submitNewNote} class="rounded-2xl border border-[var(--line2)] bg-[var(--surf)] p-4 space-y-3">
              <div class="flex flex-wrap items-center gap-2">
                <input
                  bind:value={newNotePath}
                  placeholder="memory/note.md"
                  class="flex-1 min-w-[180px] h-9 rounded-xl border border-[var(--line)] bg-[var(--surf2)] px-3 text-[13.5px] font-mono text-[var(--ink)]"
                />
                <select
                  bind:value={newNoteTier}
                  class="h-9 rounded-xl border border-[var(--line)] bg-[var(--surf2)] px-3 text-[13px] text-[var(--ink)]"
                >
                  <option value={25}>Private (L25)</option>
                  <option value={80}>Locked Vault (L80)</option>
                  <option value={0}>Public (L0)</option>
                </select>
              </div>
              <textarea
                bind:value={newNoteText}
                rows={4}
                placeholder="Write Markdown content… wrap sensitive lines in > [!LOCK] to seal automatically at L80."
                class="w-full rounded-xl border border-[var(--line)] bg-[var(--surf2)] p-3 text-[13.5px] font-mono text-[var(--ink)]"
              ></textarea>
              <div class="flex justify-end gap-2">
                <Button variant="secondary" size="sm" onclick={() => (showAddNote = false)}>Cancel</Button>
                <Button variant="primary" size="sm" type="submit" disabled={busy || !newNoteText.trim()}>Save Note</Button>
              </div>
            </form>
          {/if}

          <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-4 space-y-3">
            <div class="flex flex-wrap items-center justify-between gap-2">
              <form
                onsubmit={(e) => {
                  e.preventDefault()
                  if (selectedSpace) void loadSpaceDetails(selectedSpace, noteSearch)
                }}
                class="flex flex-1 min-w-[200px] items-center gap-2"
              >
                <div class="relative flex-1">
                  <Search size={14} class="absolute left-3 top-1/2 -translate-y-1/2 text-[var(--mut)]" />
                  <input
                    bind:value={noteSearch}
                    placeholder="Search notes (FTS5)…"
                    class="w-full h-9 rounded-xl border border-[var(--line)] bg-[var(--surf2)] pl-8 pr-3 text-[13.5px] text-[var(--ink)]"
                  />
                </div>
                <Button variant="secondary" size="sm" type="submit">Search</Button>
              </form>
              {#if selectedSpace}
                <div class="flex items-center gap-1.5">
                  <Button variant="secondary" size="sm" onclick={anchorActiveSpace} disabled={busy}>
                    <GitBranch size={14} />
                    <span>Anchor</span>
                  </Button>
                  <a
                    href={`/v1/companion/memory/spaces/${encodeURIComponent(selectedSpace)}/export`}
                    class="inline-flex h-8 items-center gap-1.5 rounded-xl border border-[var(--line)] bg-[var(--surf2)] px-3 text-[13px] font-medium text-[var(--ink)] hover:bg-[var(--surf)] no-underline"
                  >
                    <Download size={14} />
                    <span>.zip</span>
                  </a>
                </div>
              {/if}
            </div>

            {#if hasHandoffNote}
              <div class="flex flex-wrap items-center justify-between gap-2.5 rounded-xl border border-[var(--line)] bg-[var(--surf2)] px-3.5 py-2.5">
                <div class="flex flex-wrap items-center gap-2 text-[12.5px]">
                  {#if handoffOwnerSigned}
                    <span class="inline-flex items-center gap-1 rounded-full border border-[var(--ok-line)] bg-[var(--ok-soft)] px-2.5 py-0.5 font-medium text-[var(--ok-ink)]">
                      <ShieldCheck size={13} />
                      <span>Owner Confirmed (BRC-100){handoffSeq ? ` · seq #${handoffSeq}` : ''}</span>
                    </span>
                    <span class="text-[var(--mut)]">Standing non-top <code class="font-mono">next:@DOOR</code> unlocks authorized</span>
                  {:else}
                    <span class="inline-flex items-center gap-1 rounded-full border border-[var(--amber-line)] bg-[var(--amber-soft)] px-2.5 py-0.5 font-medium text-[var(--amber-ink)]">
                      <ShieldAlert size={13} />
                      <span>{handoffProvenance || 'Agent Draft'} — Door Unlocks Escalate</span>
                    </span>
                  {/if}
                </div>
                <div class="flex flex-wrap items-center gap-1.5">
                  <input
                    bind:value={handoffScopeInput}
                    placeholder="scope (optional, e.g. deploy,db)"
                    class="h-8 w-[195px] rounded-lg border border-[var(--line)] bg-[var(--surf)] px-2.5 font-mono text-[12px] text-[var(--ink)]"
                  />
                  <Button variant="secondary" size="sm" onclick={signActiveHandoff} disabled={busy}>
                    <ShieldCheck size={13} />
                    <span>Sign &amp; Confirm Handoff</span>
                  </Button>
                </div>
              </div>
            {/if}

            {#if notes.length === 0}
              <p class="py-4 text-[13.5px] text-[var(--mut)] text-center m-0">No notes found in this Space.</p>
            {:else}
              <div class="space-y-2.5">
                {#each notes as n (n.seq)}
                  <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)] p-3.5 space-y-1.5">
                    <div class="flex flex-wrap items-center justify-between gap-2 text-[12px] text-[var(--mut)]">
                      <span class="font-mono text-[var(--ink2)]">{n.path || `#${n.seq}`}</span>
                      <div class="flex items-center gap-2">
                        <span class="rounded-full border border-[var(--line2)] px-2 py-0.5 text-[11px] font-medium {n.level >= 80 ? 'text-[var(--amber-ink)] bg-[var(--amber-soft)]' : 'text-[var(--mut)]'}">
                          {n.level >= 80 ? 'Locked (L80)' : n.public ? 'Public (L0)' : `Private (L${n.level})`}
                        </span>
                        {#if n.anchorTxid}
                          <span class="font-mono text-[11px]">tx {shortHash(n.anchorTxid, 10)}</span>
                        {/if}
                      </div>
                    </div>
                    <pre class="m-0 whitespace-pre-wrap break-words font-mono text-[12.5px] text-[var(--ink)] max-h-[160px] overflow-y-auto">{n.text}</pre>
                  </div>
                {/each}
              </div>
            {/if}

            <XRayAccordion
              title="git-remote-nektar & Session Boot Packet"
              subtitle={`Filtered Remote · ~${bootTokens || 400} tokens`}
            >
              <div class="space-y-3 text-[12.5px]">
                <p class="m-0 text-[var(--mut)]">
                  <code class="font-mono">nektar://</code> works even with <code class="font-mono">core.hooksPath=engine/no-hooks</code>. Because <code class="font-mono">&gt; [!LOCK]</code> blocks become <code class="font-mono">[!LOCKED]</code> stubs and L80 <code class="font-mono">log/**</code> is withheld on clone, cloned commit SHAs intentionally differ from raw GitHub <code class="font-mono">origin</code>.
                </p>
                <div class="flex items-center justify-between gap-2 rounded-xl border border-[var(--line)] bg-[var(--surf)] p-2.5">
                  <pre class="m-0 font-mono text-[12px] text-[var(--ink)]">{gitRemoteSnippet}</pre>
                  <Button variant="secondary" size="sm" onclick={() => copyCmd(gitRemoteSnippet)}>
                    <Copy size={13} />
                    <span>Copy</span>
                  </Button>
                </div>
                {#if bootText}
                  <div class="rounded-xl border border-[var(--line)] bg-[var(--surf)] p-3">
                    <div class="text-[11.5px] font-medium text-[var(--mut)] mb-1">Session Boot Packet (~{bootTokens} tokens)</div>
                    <pre class="m-0 whitespace-pre-wrap font-mono text-[11.5px] text-[var(--ink2)] max-h-[180px] overflow-y-auto">{bootText}</pre>
                  </div>
                {/if}
              </div>
            </XRayAccordion>
          </div>
        </div>
      </div>

    {:else if subTab === 'apps'}
      <!-- Connected Agents & Apps -->
      <div class="space-y-4">
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {#each clients as c (c.id)}
            <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-4 flex flex-col justify-between gap-3">
              <div class="space-y-1">
                <div class="flex items-center justify-between gap-2">
                  <span class="text-[14.5px] font-semibold text-[var(--ink)]">{c.label}</span>
                  {#if c.docked}
                    <span class="rounded-full bg-[var(--ok-soft)] border border-[var(--ok-line)] px-2 py-0.5 text-[11.5px] font-medium text-[var(--ok-ink)]">Connected</span>
                  {:else if c.detected}
                    <span class="rounded-full bg-[var(--amber-soft)] border border-[var(--amber-line)] px-2 py-0.5 text-[11.5px] font-medium text-[var(--amber-ink)]">Detected</span>
                  {:else}
                    <span class="rounded-full bg-[var(--surf2)] border border-[var(--line)] px-2 py-0.5 text-[11.5px] text-[var(--mut)]">Available</span>
                  {/if}
                </div>
                <p class="text-[12.5px] text-[var(--mut)] m-0">{c.summary || c.tierLabel}</p>
              </div>
              <div class="flex items-center justify-between border-t border-[var(--line)] pt-2.5">
                <span class="text-[11.5px] font-mono text-[var(--mut)]">{c.tier}</span>
                {#if c.oneClick}
                  <Button
                    variant={c.docked ? 'secondary' : 'primary'}
                    size="sm"
                    disabled={busyClient === c.id}
                    onclick={() => toggleClient(c)}
                  >
                    {c.docked ? 'Disconnect' : 'Connect'}
                  </Button>
                {/if}
              </div>
            </div>
          {/each}
        </div>

        {#if accessLogs.length > 0}
          <section class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-4 space-y-2.5">
            <h2 class="text-[14.5px] font-semibold text-[var(--ink)] m-0">Recent Agent Activity</h2>
            <div class="divide-y divide-[var(--line)]">
              {#each accessLogs.slice(0, 15) as entry (entry.id)}
                <div class="py-2 flex flex-wrap items-center justify-between gap-2 text-[12.5px]">
                  <div class="flex items-center gap-2">
                    <span class="font-medium text-[var(--ink)]">{entry.client || 'mcp'}</span>
                    <span class="font-mono text-[var(--mut)]">{entry.op}</span>
                    {#if entry.shard}
                      <span class="rounded-md bg-[var(--surf2)] px-1.5 py-0.5 font-mono text-[11.5px] text-[var(--ink2)]">{entry.shard}</span>
                    {/if}
                  </div>
                  {#if entry.receipt}
                    <span class="font-mono text-[11.5px] text-[var(--ok-ink)]">{shortHash(entry.receipt, 18)}</span>
                  {/if}
                </div>
              {/each}
            </div>
          </section>
        {/if}
      </div>

    {:else if subTab === 'doors'}
      <!-- Cryptographic Machine Doors (bsecret:// + borg + 256-bit SMT) & L80 blogs -->
      <div class="grid grid-cols-1 gap-5 md:grid-cols-2">
        <section class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-4 space-y-3.5">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div>
              <h2 class="text-[15px] font-semibold text-[var(--ink)] m-0 flex items-center gap-2">
                <Lock size={15} class="text-[var(--amber)]" />
                <span>Cryptographic Doors (<code class="font-mono">bsecret://</code>)</span>
              </h2>
              <p class="text-[12.5px] text-[var(--mut)] mt-0.5 m-0">
                Just-in-Time <code class="font-mono">next:</code> + <code class="font-mono">scope:</code> gated by Robot Judge. Top Doors require operator approval.
              </p>
            </div>
            <div class="flex items-center gap-2">
              <Button variant="secondary" size="sm" onclick={harvestSpaceDoors} disabled={busy}>
                <Sparkles size={13} />
                <span>Harvest Secrets → bsecret://</span>
              </Button>
              <span class="font-mono text-[12px] text-[var(--mut)]">Epoch {doorsData?.hall?.epoch ?? 1}</span>
            </div>
          </div>

          {#if doorList.length === 0}
            <p class="text-[13px] text-[var(--mut)] py-2 m-0">No doors sealed yet for <code class="font-mono">{selectedSpace || 'brain'}</code>.</p>
          {:else}
            <div class="space-y-1.5">
              {#each doorList as d (d.name)}
                <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)] px-3 py-2 text-[12.5px] space-y-1">
                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <div class="flex flex-wrap items-center gap-1.5">
                      <span class="font-mono font-medium text-[var(--ink)]">{d.uri}</span>
                      {#if d.top}
                        <span class="rounded-full border border-[var(--amber-line)] bg-[var(--amber-soft)] px-2 py-0.2 text-[10.5px] font-semibold text-[var(--amber-ink)]">Top Door</span>
                      {/if}
                      {#if d.kind}
                        <span class="rounded-full border border-[var(--line2)] px-1.5 py-0.2 font-mono text-[10.5px] text-[var(--mut)]">{d.kind}</span>
                      {/if}
                      {#if d.stale}
                        <span class="rounded-full border border-[var(--line2)] bg-[var(--surf)] px-1.5 py-0.2 text-[10.5px] text-[var(--mut)]" title="Unverified for >90 days">90d Stale</span>
                      {/if}
                    </div>
                    <span class="font-mono text-[11.5px] text-[var(--mut)]">v{d.version} · {shortHash(d.contentId, 10)}</span>
                  </div>
                  {#if d.scope && d.scope.length > 0}
                    <div class="flex flex-wrap items-center gap-1 text-[11px] text-[var(--mut)]">
                      <span>Scope:</span>
                      {#each d.scope as sc (sc)}
                        <span class="rounded bg-[var(--surf)] border border-[var(--line)] px-1.5 py-0.2 font-mono text-[var(--ink2)]">{sc}</span>
                      {/each}
                    </div>
                  {/if}
                </div>
              {/each}
            </div>
          {/if}

          <form onsubmit={submitImportDoors} class="space-y-2 border-t border-[var(--line)] pt-3">
            <span class="text-[12.5px] font-medium text-[var(--mut)]">Import <code class="font-mono">KEY=VALUE</code> lines (plaintext never displayed again)</span>
            <textarea
              bind:value={ledgerEnvText}
              rows={3}
              placeholder="GITHUB_DOOR=..."
              class="w-full rounded-xl border border-[var(--line)] bg-[var(--surf2)] p-2.5 font-mono text-[12.5px] text-[var(--ink)]"
            ></textarea>
            <Button variant="primary" size="sm" type="submit" disabled={busy || !ledgerEnvText.trim()}>Seal Into Doors</Button>
          </form>
        </section>

        <section class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-4 space-y-3.5">
          <div>
            <h2 class="text-[15px] font-semibold text-[var(--ink)] m-0 flex items-center gap-2">
              <ShieldCheck size={15} class="text-[var(--ok)]" />
              <span>Authorized Devices (<code class="font-mono">borg</code>) &amp; L80 <code class="font-mono">blogs</code></span>
            </h2>
            <p class="text-[12px] font-mono text-[var(--mut)] mt-0.5 m-0">
              SMT Root: {shortHash(doorsData?.hall?.revocationSmtRoot ?? '', 20)} · L80 log batches: {doorsData?.blogs?.batchCount ?? 0}
            </p>
          </div>

          <div class="space-y-1.5">
            {#each deviceList as dev (dev.pubHex)}
              <div class="flex items-center justify-between gap-2 rounded-xl border border-[var(--line)] bg-[var(--surf2)] px-3 py-2 text-[12.5px]">
                <div class="min-w-0">
                  <div class="font-medium text-[var(--ink)] truncate">{dev.label || 'Device'}</div>
                  <div class="font-mono text-[11px] text-[var(--mut)]">{shortHash(dev.pubHex, 20)}</div>
                </div>
                {#if dev.active}
                  <Button variant="secondary" size="sm" onclick={() => revokeDevice(dev.pubHex)} disabled={busy}>
                    <Trash2 size={13} />
                    <span>Revoke</span>
                  </Button>
                {:else}
                  <span class="rounded-full bg-[var(--bad-soft)] px-2 py-0.5 text-[11px] font-medium text-[var(--bad-ink)]">Revoked</span>
                {/if}
              </div>
            {/each}
          </div>

          <form onsubmit={submitEnrollDevice} class="space-y-2 border-t border-[var(--line)] pt-3">
            <input
              bind:value={enrollLabel}
              placeholder="Device label (e.g. travel-laptop)"
              class="w-full h-9 rounded-xl border border-[var(--line)] bg-[var(--surf2)] px-3 text-[13px] text-[var(--ink)]"
            />
            <div class="flex gap-2">
              <input
                bind:value={enrollPubHex}
                placeholder="66-hex compressed BRC-100 pubkey"
                class="flex-1 h-9 rounded-xl border border-[var(--line)] bg-[var(--surf2)] px-3 font-mono text-[12px] text-[var(--ink)]"
              />
              <Button variant="secondary" size="sm" type="submit" disabled={busy || !enrollPubHex.trim()}>Enroll</Button>
            </div>
          </form>
        </section>
      </div>

    {:else}
      <ILangProtocolPanel
        {ledger}
        {selectedSpace}
        {status}
        onRefreshCompanion={refreshStatusAndData}
        {onOpenVaults}
        {onOpenPasses}
        onOpenDoors={() => (subTab = 'doors')}
        {onTestModeInCheck}
      />
    {/if}
  {/if}
</div>
