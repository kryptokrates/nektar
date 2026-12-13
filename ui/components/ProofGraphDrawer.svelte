<script lang="ts">
  import type { Component } from 'svelte'
  import type { DerivationStep } from '../lib/judgeApi'
  import SideDrawer from './ui/SideDrawer.svelte'

  interface Props {
    open: boolean
    onOpenChange: (open: boolean) => void
    proof: DerivationStep | null
  }

  let { open = $bindable(), onOpenChange, proof }: Props = $props()

  let CanvasComp = $state<Component<{ proof: DerivationStep }> | null>(null)
  let loading = $state(false)

  $effect(() => {
    if (open && !CanvasComp && !loading) {
      loading = true
      void import('./ProofGraphCanvas.svelte')
        .then((mod) => {
          CanvasComp = mod.default
        })
        .finally(() => {
          loading = false
        })
    }
  })
</script>

<SideDrawer
  bind:open
  {onOpenChange}
  title="Visual Proof Tree"
  description="Interactive map showing every fact and rule that led to this verdict."
  widthClass="max-w-[780px]"
>
  {#if !proof}
    <p class="text-[15px] text-[var(--mut)]">No derivation proof tree is available for this decision.</p>
  {:else if loading || !CanvasComp}
    <div class="flex h-[460px] items-center justify-center rounded-2xl border border-[var(--line)] bg-[var(--surf2)]/40 text-[15px] text-[var(--mut)]">
      Loading visual proof tree...
    </div>
  {:else}
    {@const Graph = CanvasComp}
    <div class="space-y-4">
      <Graph {proof} />
      <div class="flex flex-wrap items-center gap-4 text-[13px] text-[var(--mut)]">
        <span class="inline-flex items-center gap-1.5">
          <span class="h-3 w-3 rounded-full bg-[#15803d]"></span> Final Verdict
        </span>
        <span class="inline-flex items-center gap-1.5">
          <span class="h-3 w-3 rounded-full bg-[#d97706]"></span> Matched Rule
        </span>
        <span class="inline-flex items-center gap-1.5">
          <span class="h-3 w-3 rounded-full bg-[#64748b]"></span> Saved Fact
        </span>
        <span class="inline-flex items-center gap-1.5">
          <span class="h-3 w-3 rounded-full bg-[#dc2626]"></span> Checked Not Blocked
        </span>
      </div>
    </div>
  {/if}
</SideDrawer>
