<script lang="ts">
  import { shortHash } from '../lib/format'
  import type { CompanionAccessLog, CompanionClient } from '../lib/companionApi'
  import Button from './ui/Button.svelte'
  import SideDrawer from './ui/SideDrawer.svelte'

  interface Props {
    open: boolean
    onOpenChange: (open: boolean) => void
    clients: CompanionClient[]
    accessLogs: CompanionAccessLog[]
    busyClient: string | null
    onToggleClient: (c: CompanionClient) => void
  }

  let {
    open = $bindable(),
    onOpenChange,
    clients,
    accessLogs,
    busyClient,
    onToggleClient
  }: Props = $props()
</script>

<SideDrawer
  {open}
  {onOpenChange}
  title="Connected AI Apps"
  description="One-click encrypted memory wiring for Hermes, Claude, Cursor, Codex, and Gemini."
>
  <div class="space-y-6">
    {#if clients.length === 0}
      <p class="m-0 py-6 text-center text-[14px] text-[var(--mut)]">
        No local AI clients detected yet.
      </p>
    {:else}
      <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] divide-y divide-[var(--line)]">
        {#each clients as c (c.id)}
          <div class="flex items-center justify-between gap-3 px-4 py-3.5">
            <div class="min-w-0">
              <div class="flex items-center gap-2">
                <span class="text-[14.5px] font-semibold text-[var(--ink)]">{c.label}</span>
                {#if c.docked}
                  <span class="rounded-full bg-[var(--ok-soft)] border border-[var(--ok-line)] px-2 py-0.5 text-[11px] font-medium text-[var(--ok-ink)]">
                    Connected
                  </span>
                {:else if c.detected}
                  <span class="rounded-full bg-[var(--amber-soft)] border border-[var(--amber-line)] px-2 py-0.5 text-[11px] font-medium text-[var(--amber-ink)]">
                    Detected
                  </span>
                {/if}
              </div>
              <p class="mt-0.5 mb-0 text-[12.5px] text-[var(--mut)] truncate">
                {c.summary || c.tierLabel}
              </p>
            </div>
            {#if c.oneClick}
              <Button
                variant={c.docked ? 'secondary' : 'primary'}
                size="sm"
                disabled={busyClient === c.id}
                onclick={() => onToggleClient(c)}
              >
                {c.docked ? 'Disconnect' : 'Connect'}
              </Button>
            {/if}
          </div>
        {/each}
      </div>
    {/if}

    {#if accessLogs.length > 0}
      <section class="space-y-2.5">
        <h3 class="m-0 text-[13px] font-semibold uppercase tracking-wide text-[var(--mut)]">
          Recent Activity
        </h3>
        <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] divide-y divide-[var(--line)]">
          {#each accessLogs.slice(0, 12) as entry (entry.id)}
            <div class="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5 text-[13px]">
              <div class="flex items-center gap-2">
                <span class="font-medium text-[var(--ink)]">{entry.client || 'mcp'}</span>
                <span class="font-mono text-[12px] text-[var(--mut)]">{entry.op}</span>
                {#if entry.shard}
                  <span class="rounded-md bg-[var(--surf2)] px-1.5 py-0.5 font-mono text-[11.5px] text-[var(--ink2)]">
                    {entry.shard}
                  </span>
                {/if}
              </div>
              {#if entry.receipt}
                <span class="font-mono text-[11.5px] text-[var(--ok-ink)]">
                  {shortHash(entry.receipt, 16)}
                </span>
              {/if}
            </div>
          {/each}
        </div>
      </section>
    {/if}
  </div>
</SideDrawer>
