<script lang="ts">
  import { onDestroy } from 'svelte'
  import { Clock, Wallet } from '../lib/icons'
  import type { PendingWalletApproval } from '../lib/types'
  import { fmtSatsLabel } from '../lib/copy'

  interface Props {
    approvals?: PendingWalletApproval[]
  }

  let { approvals = [] }: Props = $props()

  let nowSec = $state(Math.floor(Date.now() / 1000))
  let timer: ReturnType<typeof setInterval> | null = null

  $effect(() => {
    if (approvals.length > 0 && !timer) {
      nowSec = Math.floor(Date.now() / 1000)
      timer = setInterval(() => {
        nowSec = Math.floor(Date.now() / 1000)
      }, 1000)
    } else if (approvals.length === 0 && timer) {
      clearInterval(timer)
      timer = null
    }
  })

  onDestroy(() => {
    if (timer) {
      clearInterval(timer)
      timer = null
    }
  })

  function elapsedLabel(startedAt: number): string {
    const secs = Math.max(1, nowSec - startedAt)
    if (secs < 60) return `${secs}s`
    const mins = Math.floor(secs / 60)
    const rem = secs % 60
    return `${mins}m ${rem}s`
  }
</script>

{#if approvals.length > 0}
  <div
    role="status"
    aria-live="polite"
    class="border-b border-amber-300/70 dark:border-amber-700/60 bg-amber-50/90 dark:bg-amber-950/40 px-4 py-3"
  >
    <div class="mx-auto max-w-5xl flex flex-col gap-2">
      {#each approvals as item (item.id)}
        <div class="flex flex-wrap items-center justify-between gap-3 text-sm">
          <div class="flex items-start gap-2.5 min-w-0">
            <span
              class="mt-0.5 inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-full bg-amber-200/80 dark:bg-amber-900/70 text-amber-900 dark:text-amber-200"
            >
              <Wallet class="h-3.5 w-3.5" />
            </span>
            <div class="min-w-0">
              <div class="font-semibold text-amber-950 dark:text-amber-100">
                Waiting for BSV Desktop confirmation
              </div>
              <div class="text-xs text-amber-900/90 dark:text-amber-200/90">
                Please open your BSV Desktop window to approve
                <span class="font-medium">{item.action}</span>{#if item.satoshis && item.satoshis > 0}
                  ({fmtSatsLabel(item.satoshis)}){/if}. If no popup appeared, open BSV Desktop →
                Spending Limits or Activity.
              </div>
            </div>
          </div>
          <span
            class="inline-flex items-center gap-1.5 rounded-full border border-amber-300 dark:border-amber-700 bg-white/70 dark:bg-amber-950/80 px-2.5 py-1 text-xs font-medium text-amber-900 dark:text-amber-200 tabular-nums shrink-0"
          >
            <Clock class="h-3.5 w-3.5 animate-pulse" />
            {elapsedLabel(item.startedAt)}
          </span>
        </div>
      {/each}
    </div>
  </div>
{/if}
