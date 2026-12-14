<script lang="ts">
  import {
    ArrowRight,
    CheckCircle2,
    Clock,
    HelpCircle,
    Lock,
    RotateCcw,
    Search,
    ShieldCheck,
    XCircle
  } from '../lib/icons'
  import { toast } from 'svelte-sonner'
  import {
    anchorShard,
    getLawBookContents,
    listTransitions,
    type AdjudicationTransition
  } from '../lib/judgeApi'
  import {
    dayGroupLabel,
    formatDateShort,
    formatTimeShort,
    humanizeQuery,
    humanizeVerdictHeadline
  } from '../lib/humanize'
  import { shortHash } from '../lib/format'
  import type { SpendSafetySummary } from '../lib/types'
  import Button from './ui/Button.svelte'
  import SideDrawer from './ui/SideDrawer.svelte'
  import XRayAccordion from './ui/XRayAccordion.svelte'
  import AutomatonDrawer from './AutomatonDrawer.svelte'
  import EscalationQueueBanner from './EscalationQueueBanner.svelte'

  interface Props {
    ledger: string
    liveTick?: number
    spendSafety?: SpendSafetySummary
    onRefreshState?: () => void
    onOpenVaults?: () => void
    onReplayAtDate: (queryAtom: string, atAnchor?: number) => void
  }

  let {
    ledger,
    liveTick = 0,
    spendSafety,
    onRefreshState,
    onOpenVaults,
    onReplayAtDate
  }: Props = $props()

  const vaultAlerts = $derived(
    (spendSafety?.pendingEscalations ?? 0) +
      (spendSafety?.uncertainCount ?? 0) +
      (spendSafety?.frozenCount ?? 0)
  )

  let transitions = $state<AdjudicationTransition[]>([])
  let signerHandle = $state('')
  let busy = $state(false)
  let filterVerdict = $state<'ALL' | 'PROVEN' | 'DENIED' | 'UNPROVABLE'>('ALL')
  let searchQuery = $state('')
  let selected = $state<AdjudicationTransition | null>(null)
  let locksOpen = $state(false)

  async function refresh() {
    try {
      const [res, contents] = await Promise.all([listTransitions(ledger), getLawBookContents(ledger)])
      transitions = res.transitions ?? []
      signerHandle = contents.signerHandle || ''
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    }
  }

  $effect(() => {
    void ledger
    void liveTick
    void refresh()
  })

  async function handleSealOnBitcoin() {
    busy = true
    try {
      await anchorShard(ledger)
      toast.success('Latest decisions sealed on Bitcoin')
      await refresh()
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      busy = false
    }
  }

  const filtered = $derived.by(() => {
    const q = searchQuery.trim().toLowerCase()
    return [...transitions].reverse().filter((tr) => {
      if (filterVerdict !== 'ALL' && tr.verdict !== filterVerdict) return false
      if (!q) return true
      const text = `${humanizeQuery(tr.queryAtom)} ${tr.queryAtom} ${tr.verdict} ${tr.actorPubHex ?? ''} ${tr.clearanceRoot}`.toLowerCase()
      return text.includes(q)
    })
  })

  const grouped = $derived.by(() => {
    const groups: Array<{ label: 'Today' | 'Yesterday' | 'Earlier'; items: AdjudicationTransition[] }> = [
      { label: 'Today', items: [] },
      { label: 'Yesterday', items: [] },
      { label: 'Earlier', items: [] }
    ]
    for (const tr of filtered) {
      const g = dayGroupLabel(tr.timestampMs)
      groups.find((x) => x.label === g)?.items.push(tr)
    }
    return groups.filter((g) => g.items.length > 0)
  })
</script>

<div class="page-column space-y-7">
  <EscalationQueueBanner
    {liveTick}
    onDecided={() => {
      void refresh()
      onRefreshState?.()
    }}
    {onOpenVaults}
  />

  <!-- Calm Top Bar -->
  <div class="flex flex-wrap items-start justify-between gap-4 pb-6 border-b border-[var(--line)]">
    <div>
      <h1 class="m-0 text-[24px] font-bold tracking-tight text-[var(--ink)]">Decision History</h1>
      <p class="mt-1 mb-0 text-[14px] text-[var(--mut)]">
        Every check is permanently logged and tamper-evident. Click any item to inspect or rewind.
      </p>
    </div>

    <div class="flex flex-wrap items-center gap-2.5">
      {#if onOpenVaults}
        <Button variant="secondary" size="sm" onclick={onOpenVaults}>
          <Lock size={15} />
          <span>Spend Vaults</span>
          {#if vaultAlerts > 0}
            <span class="rounded-full bg-[var(--amber)] px-1.5 py-0.2 text-[11px] font-bold text-[var(--on-amber)] num">
              {vaultAlerts}
            </span>
          {/if}
        </Button>
      {/if}
      <Button variant="secondary" size="sm" onclick={() => (locksOpen = true)}>
        <Lock size={15} />
        <span>On-Chain Locks</span>
      </Button>
      <Button variant="primary" size="sm" disabled={busy} onclick={handleSealOnBitcoin}>
        <ShieldCheck size={15} />
        <span>{busy ? 'Sealing...' : 'Seal on Bitcoin'}</span>
      </Button>
    </div>
  </div>

  <!-- Search + Segmented Verdict Filter -->
  <div class="flex flex-wrap items-center justify-between gap-3">
    <div class="relative flex-1 min-w-[220px] max-w-[360px]">
      <Search size={16} class="pointer-events-none absolute left-3.5 top-1/2 -translate-y-1/2 text-[var(--mut)]" />
      <input
        bind:value={searchQuery}
        placeholder="Search decisions, actor key, or mandate..."
        class="h-10 w-full rounded-xl border border-[var(--line2)] bg-[var(--surf)] pl-10 pr-3.5 text-[14px] text-[var(--ink)] placeholder:text-[var(--mut2)]"
      />
    </div>

    <div class="inline-flex rounded-xl border border-[var(--line)] bg-[var(--surf2)] p-1">
      {#each [['ALL', 'All'], ['PROVEN', 'Approved'], ['DENIED', 'Blocked'], ['UNPROVABLE', 'Not Enough Proof']] as [val, lbl]}
        <button
          type="button"
          onclick={() => (filterVerdict = val as typeof filterVerdict)}
          class="rounded-lg px-3 py-1.5 text-[13px] font-medium cursor-pointer transition-colors duration-150 {filterVerdict === val
            ? 'bg-[var(--surf)] text-[var(--ink)] shadow-xs'
            : 'bg-transparent text-[var(--mut)] hover:text-[var(--ink)]'}"
        >
          {lbl}
        </button>
      {/each}
    </div>
  </div>

  <!-- Grouped 2-Line Feed -->
  {#if grouped.length === 0}
    <div class="rounded-2xl border border-dashed border-[var(--line2)] bg-[var(--surf)] px-6 py-12 text-center">
      <div class="mx-auto mb-3 flex h-12 w-12 items-center justify-center rounded-2xl bg-[var(--surf2)] text-[var(--mut)]">
        <Clock size={22} />
      </div>
      <p class="m-0 text-[16px] font-semibold text-[var(--ink)]">No decisions recorded yet</p>
      <p class="mt-1.5 mb-0 text-[15px] text-[var(--mut)]">
        Run a question on the Check tab to see your tamper-proof decision timeline here.
      </p>
    </div>
  {:else}
    <div class="space-y-8">
      {#each grouped as grp}
        <section class="space-y-3">
          <h2 class="m-0 text-[14px] font-semibold text-[var(--mut)]">{grp.label}</h2>
          <div class="space-y-2.5">
            {#each grp.items as tr (tr.id)}
              {@const h = humanizeVerdictHeadline(tr.verdict, tr.queryAtom)}
              <button
                type="button"
                onclick={() => (selected = tr)}
                class="flex w-full items-center justify-between gap-4 rounded-2xl border border-[var(--line)] bg-[var(--surf)] px-5 py-4 text-left shadow-[var(--shadow-card)] hover:border-[var(--line2)] hover:bg-[var(--surf2)]/40 cursor-pointer transition-colors duration-150"
              >
                <div class="flex items-center gap-3.5 min-w-0">
                  <div
                    class="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl {h.tone === 'ok'
                      ? 'bg-[var(--ok-soft)] text-[var(--ok)]'
                      : h.tone === 'bad'
                        ? 'bg-[var(--bad-soft)] text-[var(--bad)]'
                        : 'bg-[var(--neutral-soft)] text-[var(--mut)]'}"
                  >
                    {#if h.tone === 'ok'}
                      <CheckCircle2 size={20} />
                    {:else if h.tone === 'bad'}
                      <XCircle size={20} />
                    {:else}
                      <HelpCircle size={20} />
                    {/if}
                  </div>
                  <div class="min-w-0">
                    <p class="m-0 text-[15px] font-semibold text-[var(--ink)] truncate">{h.headline}</p>
                    <p class="mt-0.5 mb-0 text-[13px] text-[var(--mut)] truncate">
                      {formatTimeShort(tr.timestampMs)}
                      · {tr.anchorTxid ? 'Sealed on Bitcoin ✓' : 'Logged locally'}
                      {#if tr.actorPubHex && tr.actorPubHex !== tr.signerPub}
                        · Agent {shortHash(tr.actorPubHex)}
                      {/if}
                      {#if signerHandle}
                        · Signed by {signerHandle}
                      {/if}
                    </p>
                  </div>
                </div>
                <ArrowRight size={16} class="shrink-0 text-[var(--mut2)]" />
              </button>
            {/each}
          </div>
        </section>
      {/each}
    </div>
  {/if}
</div>

<!-- Decision Receipt Slide-Over Drawer -->
<SideDrawer
  open={Boolean(selected)}
  onOpenChange={(v) => !v && (selected = null)}
  title="Decision Receipt"
  description={selected ? `${formatDateShort(selected.timestampMs)} at ${formatTimeShort(selected.timestampMs)}` : ''}
>
  {#if selected}
    {@const h = humanizeVerdictHeadline(selected.verdict, selected.queryAtom)}
    <div class="space-y-6">
      <div
        class="rounded-2xl border p-5 {h.tone === 'ok'
          ? 'border-[var(--ok-line)] bg-[var(--ok-soft)]'
          : h.tone === 'bad'
            ? 'border-[var(--bad-line)] bg-[var(--bad-soft)]'
            : 'border-[var(--neutral-line)] bg-[var(--neutral-soft)]'}"
      >
        <div class="text-[13px] font-bold uppercase text-[var(--ink2)]">{h.badge}</div>
        <p class="mt-1 mb-0 text-[18px] font-bold text-[var(--ink)]">{h.headline}</p>
        <p class="mt-1.5 mb-0 text-[13px] text-[var(--ink2)]">
          {selected.anchorTxid ? 'Sealed on Bitcoin ✓' : 'Signed and chained locally'}
          {#if signerHandle} · Signed by {signerHandle} ✓{/if}
        </p>
      </div>

      <div class="flex flex-wrap gap-2.5">
        <Button
          variant="primary"
          size="sm"
          onclick={() => {
            const tr = selected
            selected = null
            if (tr) onReplayAtDate(tr.queryAtom, tr.anchorBatchN || tr.atAnchor)
          }}
        >
          <RotateCcw size={15} />
          <span>Re-run at this exact date</span>
        </Button>
      </div>

      <XRayAccordion title="Technical proof details" subtitle="Cryptographic chain & Bitcoin anchor">
        <div class="space-y-1.5 text-[13px] text-[var(--code-ink)] mono break-all">
          <div>Transition #{selected.seq} ({selected.id})</div>
          <div>Query: {selected.queryAtom}</div>
          <div>PreStateRoot: {shortHash(selected.preStateRoot)}</div>
          <div>PostStateRoot: {shortHash(selected.postStateRoot)}</div>
          <div>DerivationDigest: {shortHash(selected.derivationDigest)}</div>
          <div>ABoxRoot: {shortHash(selected.aboxRoot)}</div>
          <div>RulesRoot (Ψ): {shortHash(selected.rulesRoot)}</div>
          <div>PolicyRoot (π): {shortHash(selected.policyRoot)}</div>
          <div>ClearanceRoot (K): {shortHash(selected.clearanceRoot)}</div>
          {#if selected.actorPubHex}
            <div>Actor Identity (P_agent): {selected.actorPubHex}</div>
          {/if}
          {#if selected.signerPub}
            <div>Judge Issuer (P_issuer): {selected.signerPub}</div>
          {/if}
          {#if selected.anchorTxid}
            <div>Bitcoin TxID: {selected.anchorTxid}</div>
          {/if}
        </div>
      </XRayAccordion>
    </div>
  {/if}
</SideDrawer>

<!-- On-Chain Locks Drawer -->
<AutomatonDrawer
  bind:open={locksOpen}
  onOpenChange={(v) => (locksOpen = v)}
  {ledger}
  {transitions}
/>
