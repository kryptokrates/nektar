<script lang="ts">
  import { CheckCircle2, Lock, Play, Plus, Square } from '@lucide/svelte'
  import { toast } from 'svelte-sonner'
  import {
    deployAutomaton,
    haltAutomaton,
    listAutomatons,
    stepAutomaton,
    type AdjudicationTransition,
    type AutomatonRecord
  } from '../lib/judgeApi'
  import { shortHash } from '../lib/format'
  import SideDrawer from './ui/SideDrawer.svelte'
  import Button from './ui/Button.svelte'
  import ExpandableSection from './ui/ExpandableSection.svelte'
  import XRayAccordion from './ui/XRayAccordion.svelte'

  interface Props {
    open: boolean
    onOpenChange: (open: boolean) => void
    ledger: string
    transitions: AdjudicationTransition[]
  }

  let { open = $bindable(), onOpenChange, ledger, transitions }: Props = $props()

  let automatons = $state<AutomatonRecord[]>([])
  let busy = $state(false)
  let creating = $state(false)

  let lockName = $state('payout-lock-1')
  let startStep = $state('PENDING')
  let endSteps = $state('RELEASED, BLOCKED')
  let triggerRule = $state('can_spend')

  async function refresh() {
    try {
      const res = await listAutomatons(ledger)
      automatons = res.automatons ?? []
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    }
  }

  $effect(() => {
    if (open) {
      void refresh()
    }
  })

  async function createLock() {
    busy = true
    try {
      const finals = endSteps
        .split(',')
        .map((s) => s.trim().toUpperCase())
        .filter(Boolean)
      const init = startStep.trim().toUpperCase() || 'PENDING'
      const pred = triggerRule.trim() || 'can_spend'
      const rules = [
        { fromState: init, symbol: `PROVEN:${pred}`, toState: finals[0] || 'RELEASED' },
        { fromState: init, symbol: `DENIED:${pred}`, toState: finals[1] || finals[0] || 'BLOCKED' }
      ]
      await deployAutomaton({
        id: lockName.trim() || `lock-${Date.now()}`,
        shard: ledger,
        initialState: init,
        finalStates: finals.length > 0 ? finals : ['RELEASED', 'BLOCKED'],
        rules
      })
      toast.success('On-Chain Lock created')
      creating = false
      await refresh()
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      busy = false
    }
  }

  async function advanceWithLatest(item: AutomatonRecord) {
    const latest = [...transitions].reverse().find((t) => t.verdict === 'PROVEN' || t.verdict === 'DENIED')
    if (!latest) {
      toast.error('Run an Approved or Blocked check first so the lock has a verified decision.')
      return
    }
    const matchingRule = item.rules.find(
      (r) => r.fromState === item.currentLabel && r.symbol.startsWith(`${latest.verdict}:`)
    )
    const symbol = matchingRule?.symbol || `${latest.verdict}:can_spend`
    busy = true
    try {
      const updated = await stepAutomaton(item.id, symbol, latest)
      toast.success(`Advanced "${item.id}" to ${updated.currentLabel}`)
      await refresh()
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      busy = false
    }
  }

  async function finishLock(item: AutomatonRecord) {
    busy = true
    try {
      const updated = await haltAutomaton(item.id)
      toast.success(`Completed "${item.id}" in ${updated.currentLabel}`)
      await refresh()
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      busy = false
    }
  }

  function stepIndex(item: AutomatonRecord): number {
    if (item.halted) return 3
    if (item.stepCount > 0) return 2
    return 1
  }
</script>

<SideDrawer
  bind:open
  {onOpenChange}
  title="On-Chain Locks"
  description="Multi-step locks enforced on Bitcoin that only advance on a verified decision."
>
  <div class="space-y-6">
    <div class="flex items-center justify-between gap-3">
      <span class="text-[14px] text-[var(--mut)]">{automatons.length} active lock(s)</span>
      <Button variant="primary" size="sm" onclick={() => (creating = !creating)}>
        <Plus size={15} />
        <span>{creating ? 'Close Form' : 'New Lock'}</span>
      </Button>
    </div>

    {#if creating}
      <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf2)]/50 p-5 space-y-4">
        <h3 class="m-0 text-[15px] font-semibold text-[var(--ink)]">Create an On-Chain Lock</h3>
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <label class="flex flex-col gap-1">
            <span class="text-[13px] text-[var(--mut)]">Lock name</span>
            <input
              bind:value={lockName}
              class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px]"
            />
          </label>
          <label class="flex flex-col gap-1">
            <span class="text-[13px] text-[var(--mut)]">Decision rule name</span>
            <input
              bind:value={triggerRule}
              class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px]"
            />
          </label>
          <label class="flex flex-col gap-1">
            <span class="text-[13px] text-[var(--mut)]">Starting stage</span>
            <input
              bind:value={startStep}
              class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px]"
            />
          </label>
          <label class="flex flex-col gap-1">
            <span class="text-[13px] text-[var(--mut)]">Final stages (comma separated)</span>
            <input
              bind:value={endSteps}
              class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px]"
            />
          </label>
        </div>
        <div class="flex justify-end">
          <Button variant="primary" size="sm" disabled={busy} onclick={createLock}>
            {busy ? 'Creating...' : 'Create On-Chain Lock'}
          </Button>
        </div>
      </div>
    {/if}

    {#if automatons.length === 0 && !creating}
      <div class="rounded-2xl border border-dashed border-[var(--line2)] bg-[var(--surf2)]/40 p-8 text-center">
        <div class="mx-auto mb-3 flex h-11 w-11 items-center justify-center rounded-xl bg-[var(--surf)] text-[var(--amber)] border border-[var(--line)]">
          <Lock size={20} />
        </div>
        <p class="m-0 text-[15px] font-semibold text-[var(--ink)]">No On-Chain Locks yet</p>
        <p class="mt-1.5 mb-0 text-[14px] text-[var(--mut)]">
          Create a lock to tie multi-step escrows or approvals directly to verified Rulebook verdicts.
        </p>
      </div>
    {:else}
      <div class="space-y-4">
        {#each automatons as item (item.id)}
          {@const stage = stepIndex(item)}
          <article class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-5 shadow-xs space-y-4">
            <div class="flex items-start justify-between gap-3">
              <div>
                <h3 class="m-0 text-[16px] font-semibold text-[var(--ink)]">{item.id}</h3>
                <p class="mt-1 mb-0 text-[13px] text-[var(--mut)]">
                  Step {stage} of 3 · Current stage: <strong class="text-[var(--ink)]">{item.currentLabel}</strong>
                </p>
              </div>
              {#if item.halted}
                <span class="inline-flex items-center gap-1 rounded-full bg-[var(--ok-soft)] px-2.5 py-0.5 text-[12px] font-semibold text-[var(--ok-ink)]">
                  <CheckCircle2 size={13} />
                  <span>Finished</span>
                </span>
              {/if}
            </div>

            <!-- 3-Step Visual Progress Bar -->
            <div class="grid grid-cols-3 gap-2">
              {#each ['Open', 'Decision Verified', 'Finished'] as lbl, idx}
                <div class="space-y-1.5">
                  <div
                    class="h-2 rounded-full {idx + 1 <= stage ? 'bg-[var(--ok)]' : 'bg-[var(--surf2)]'}"
                  ></div>
                  <div class="text-[12px] text-[var(--mut)]">{lbl}</div>
                </div>
              {/each}
            </div>

            {#if !item.halted}
              <div class="flex flex-wrap gap-2">
                <Button variant="secondary" size="sm" disabled={busy} onclick={() => advanceWithLatest(item)}>
                  <Play size={14} />
                  <span>Advance with Latest Decision</span>
                </Button>
                {#if item.finalStates.includes(item.currentLabel)}
                  <Button variant="primary" size="sm" disabled={busy} onclick={() => finishLock(item)}>
                    <Square size={14} />
                    <span>Finish Lock</span>
                  </Button>
                {/if}
              </div>
            {/if}

            <XRayAccordion title="Bitcoin script details" subtitle="">
              <div class="space-y-1 text-[13px] text-[var(--mut)] mono">
                <div>DeltaRoot: {shortHash(item.deltaRootHex)}</div>
                <div>FinalRoot: {shortHash(item.finalRootHex)}</div>
                <div>HistoryRoot: {shortHash(item.historyRootHex)}</div>
                <div>LockingScript: {shortHash(item.lockingScriptHex)} ({item.lockingScriptHex.length / 2} bytes)</div>
                {#if item.txid}<div>BSV TxID: {shortHash(item.txid)}</div>{/if}
              </div>
            </XRayAccordion>
          </article>
        {/each}
      </div>
    {/if}
  </div>
</SideDrawer>
