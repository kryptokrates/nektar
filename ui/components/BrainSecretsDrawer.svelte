<script lang="ts">
  import { Lock, ShieldCheck, Sparkles, Trash2 } from '../lib/icons'
  import { shortHash } from '../lib/format'
  import type { CompanionDoorsResponse } from '../lib/companionApi'
  import Button from './ui/Button.svelte'
  import SideDrawer from './ui/SideDrawer.svelte'
  import XRayAccordion from './ui/XRayAccordion.svelte'

  interface Props {
    open: boolean
    onOpenChange: (open: boolean) => void
    spaceName: string
    doorsData: CompanionDoorsResponse | null
    busy: boolean
    onHarvest: () => void
    onImportDoors: (envText: string) => Promise<boolean>
    onEnrollDevice: (pubHex: string, label: string) => Promise<boolean>
    onRevokeDevice: (pubHex: string) => void
  }

  let {
    open = $bindable(),
    onOpenChange,
    spaceName,
    doorsData,
    busy,
    onHarvest,
    onImportDoors,
    onEnrollDevice,
    onRevokeDevice
  }: Props = $props()

  let ledgerEnvText = $state('')
  let enrollPubHex = $state('')
  let enrollLabel = $state('')

  const doorList = $derived(Object.values(doorsData?.hall?.doors ?? {}))
  const deviceList = $derived(Object.values(doorsData?.hall?.devices ?? {}))

  async function handleImport(e: Event) {
    e.preventDefault()
    if (!ledgerEnvText.trim()) return
    const ok = await onImportDoors(ledgerEnvText)
    if (ok) ledgerEnvText = ''
  }

  async function handleEnroll(e: Event) {
    e.preventDefault()
    if (!enrollPubHex.trim()) return
    const ok = await onEnrollDevice(enrollPubHex.trim(), enrollLabel.trim())
    if (ok) {
      enrollPubHex = ''
      enrollLabel = ''
    }
  }
</script>

<SideDrawer
  {open}
  {onOpenChange}
  title="Secret Doors & Devices"
  description="Encrypted credentials sealed out of Markdown notes and unlocked only for signed tasks."
>
  <div class="space-y-6">
    <!-- Sealed Secrets Section -->
    <section class="space-y-3">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div class="flex items-center gap-2">
          <Lock size={15} class="text-[var(--amber)]" />
          <h3 class="m-0 text-[15px] font-semibold text-[var(--ink)]">Sealed Secrets ({doorList.length})</h3>
        </div>
        <Button variant="secondary" size="sm" onclick={onHarvest} disabled={busy}>
          <Sparkles size={13} />
          <span>Sweep Notes for Secrets</span>
        </Button>
      </div>

      {#if doorList.length === 0}
        <div class="rounded-2xl border border-dashed border-[var(--line2)] bg-[var(--surf)] px-4 py-6 text-center text-[13.5px] text-[var(--mut)]">
          No secrets sealed yet for <span class="font-mono text-[var(--ink2)]">{spaceName || 'brain'}</span>.
        </div>
      {:else}
        <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] divide-y divide-[var(--line)]">
          {#each doorList as d (d.name)}
            <div class="px-4 py-3 space-y-1">
              <div class="flex flex-wrap items-center justify-between gap-2">
                <div class="flex flex-wrap items-center gap-1.5">
                  <span class="font-mono text-[13.5px] font-medium text-[var(--ink)]">{d.name}</span>
                  {#if d.top}
                    <span class="rounded-full border border-[var(--amber-line)] bg-[var(--amber-soft)] px-2 py-0.5 text-[10.5px] font-semibold text-[var(--amber-ink)]">
                      Human Approval
                    </span>
                  {/if}
                  {#if d.stale}
                    <span class="rounded-full border border-[var(--line2)] bg-[var(--surf2)] px-2 py-0.5 text-[10.5px] text-[var(--mut)]">
                      90d stale
                    </span>
                  {/if}
                </div>
                <span class="font-mono text-[11.5px] text-[var(--mut)]">v{d.version}</span>
              </div>
              {#if d.scope && d.scope.length > 0}
                <div class="flex flex-wrap items-center gap-1 text-[11.5px] text-[var(--mut)]">
                  <span>Scopes:</span>
                  {#each d.scope as sc (sc)}
                    <span class="rounded bg-[var(--surf2)] px-1.5 py-0.5 font-mono text-[var(--ink2)]">{sc}</span>
                  {/each}
                </div>
              {/if}
            </div>
          {/each}
        </div>
      {/if}

      <XRayAccordion title="Import KEY=VALUE secrets" subtitle="Plaintext is sealed and never displayed again">
        <form onsubmit={handleImport} class="space-y-2.5">
          <textarea
            bind:value={ledgerEnvText}
            rows={3}
            placeholder="GITHUB_TOKEN=..."
            class="w-full rounded-xl border border-[var(--line)] bg-[var(--surf2)] p-3 font-mono text-[12.5px] text-[var(--ink)]"
          ></textarea>
          <Button variant="primary" size="sm" type="submit" disabled={busy || !ledgerEnvText.trim()}>
            Seal Secrets
          </Button>
        </form>
      </XRayAccordion>
    </section>

    <!-- Authorized Devices Section -->
    <section class="space-y-3 pt-2 border-t border-[var(--line)]">
      <div class="flex items-center justify-between gap-2">
        <div class="flex items-center gap-2">
          <ShieldCheck size={15} class="text-[var(--ok)]" />
          <h3 class="m-0 text-[15px] font-semibold text-[var(--ink)]">Authorized Devices ({deviceList.length})</h3>
        </div>
        <span class="font-mono text-[11.5px] text-[var(--mut)]">Epoch {doorsData?.hall?.epoch ?? 1}</span>
      </div>

      {#if deviceList.length > 0}
        <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] divide-y divide-[var(--line)]">
          {#each deviceList as dev (dev.pubHex)}
            <div class="flex items-center justify-between gap-2 px-4 py-2.5 text-[13px]">
              <div class="min-w-0">
                <div class="font-medium text-[var(--ink)] truncate">{dev.label || 'Device'}</div>
                <div class="font-mono text-[11.5px] text-[var(--mut)]">{shortHash(dev.pubHex, 20)}</div>
              </div>
              {#if dev.active}
                <Button variant="secondary" size="sm" onclick={() => onRevokeDevice(dev.pubHex)} disabled={busy}>
                  <Trash2 size={13} />
                  <span>Revoke</span>
                </Button>
              {:else}
                <span class="rounded-full bg-[var(--bad-soft)] px-2 py-0.5 text-[11px] font-medium text-[var(--bad-ink)]">
                  Revoked
                </span>
              {/if}
            </div>
          {/each}
        </div>
      {/if}

      <form onsubmit={handleEnroll} class="space-y-2">
        <input
          bind:value={enrollLabel}
          placeholder="Device label (e.g. work-laptop)"
          class="w-full h-9 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[13.5px] text-[var(--ink)]"
        />
        <div class="flex gap-2">
          <input
            bind:value={enrollPubHex}
            placeholder="66-hex device public key"
            class="flex-1 h-9 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 font-mono text-[12px] text-[var(--ink)]"
          />
          <Button variant="secondary" size="sm" type="submit" disabled={busy || !enrollPubHex.trim()}>
            Enroll
          </Button>
        </div>
      </form>

      {#if doorsData?.hall?.revocationSmtRoot}
        <p class="m-0 text-[11.5px] font-mono text-[var(--mut)]">
          Revocation root: {shortHash(doorsData.hall.revocationSmtRoot, 20)} · Log batches: {doorsData?.blogs?.batchCount ?? 0}
        </p>
      {/if}
    </section>
  </div>
</SideDrawer>
