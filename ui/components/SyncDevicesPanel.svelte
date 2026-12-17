<script lang="ts">
  import { onMount } from 'svelte'
  import { AlertTriangle, CheckCircle2, Copy, Link2, RefreshCw, ShieldOff } from '../lib/icons'
  import {
    createSyncPairCode,
    fetchSyncStatus,
    fmtSyncBytes,
    joinSyncGroup,
    revokeSyncDevice,
    triggerSyncNow,
    updateSyncTransport,
    type SyncPeerStatus,
    type SyncStatusPayload
  } from '../lib/syncApi'
  import { buildQrSvgDataUri } from '../lib/qrSvg'
  import Button from './ui/Button.svelte'

  interface Props {
    onToast: (msg: string, isErr?: boolean) => void
    onConfirm: (title: string, detail: string) => Promise<boolean>
    onRefreshParent?: () => Promise<void>
  }

  let { onToast, onConfirm, onRefreshParent }: Props = $props()

  let status = $state<SyncStatusPayload | null>(null)
  let loading = $state(true)
  let busy = $state(false)

  let pairCode = $state('')
  let pairExpiresAt = $state(0)
  let joinInput = $state('')
  let deviceLabel = $state('')

  const pairQrUri = $derived(pairCode ? buildQrSvgDataUri(pairCode) : null)

  const directPeersCount = $derived(status?.p2p?.connectedDirect ?? 0)
  const peerByKey = $derived.by(() => {
    const map = new Map<string, SyncPeerStatus>()
    for (const p of status?.p2p?.peers ?? []) {
      if (p.deviceId) map.set(p.deviceId.toLowerCase(), p)
      if (p.pubHex) map.set(p.pubHex.toLowerCase(), p)
    }
    return map
  })

  async function refresh() {
    loading = true
    try {
      status = await fetchSyncStatus()
    } finally {
      loading = false
    }
  }

  onMount(() => {
    void refresh()
  })

  async function handlePair() {
    if (busy) return
    busy = true
    try {
      const res = await createSyncPairCode(deviceLabel)
      if (!res.ok || !res.token) {
        onToast(res.error ?? 'Could not create pairing code', true)
        return
      }
      pairCode = res.token
      pairExpiresAt = res.expiresAt ?? Math.floor(Date.now() / 1000) + 600
      onToast('Pairing code ready (valid 10 minutes)')
      await refresh()
    } finally {
      busy = false
    }
  }

  async function handleCopyPairCode() {
    if (!pairCode) return
    try {
      await navigator.clipboard.writeText(pairCode)
      onToast('Pairing code copied')
    } catch {
      onToast('Clipboard unavailable', true)
    }
  }

  async function handleJoin() {
    const clean = joinInput.trim()
    if (!clean || busy) return
    busy = true
    try {
      const res = await joinSyncGroup(clean, deviceLabel)
      if (!res.ok) {
        onToast(res.error ?? 'Could not pair device', true)
        return
      }
      joinInput = ''
      const count = res.appliedShards?.length ?? 0
      onToast(count > 0 ? `Paired! Synced ${count} rulebook(s)` : 'Paired! Live sync active')
      await refresh()
      await onRefreshParent?.()
    } finally {
      busy = false
    }
  }

  async function handleSyncNow() {
    if (busy) return
    busy = true
    try {
      const res = await triggerSyncNow()
      if (!res.ok) {
        onToast(res.error ?? 'Sync failed', true)
        return
      }
      onToast(`Synced (${res.pushed ?? 0} pushed, ${res.pulled ?? 0} pulled)`)
      await refresh()
      await onRefreshParent?.()
    } finally {
      busy = false
    }
  }

  async function handleModeChange(mode: 'auto' | 'p2p' | 'ring') {
    if (busy || status?.transport === mode) return
    busy = true
    try {
      const res = await updateSyncTransport(mode)
      if (!res.ok) {
        onToast(res.error ?? 'Could not update sync mode', true)
        return
      }
      onToast(`Sync mode set to ${mode}`)
      await refresh()
    } finally {
      busy = false
    }
  }

  async function handleRevoke(deviceId: string, label: string) {
    if (busy) return
    const ok = await onConfirm(
      'Revoke paired device',
      `Remove "${label}" (${deviceId}) and rotate the group encryption key? That device will no longer decrypt future updates.`
    )
    if (!ok) return
    busy = true
    try {
      const res = await revokeSyncDevice(deviceId)
      if (!res.ok) {
        onToast(res.error ?? 'Could not revoke device', true)
        return
      }
      onToast(`Device revoked · sync key rotated to epoch ${res.newEpoch ?? '?'}`)
      await refresh()
    } finally {
      busy = false
    }
  }

  function peerBadge(deviceId: string, pubHex: string, revokedAt?: number): { text: string; tone: 'ok' | 'mut' | 'bad' } {
    if (revokedAt) return { text: 'Revoked', tone: 'bad' }
    if (deviceId === status?.localDeviceId) return { text: 'This device', tone: 'ok' }
    const p = peerByKey.get(deviceId.toLowerCase()) ?? peerByKey.get(pubHex.toLowerCase())
    if (p?.connected) {
      const path = p.path === 'direct-lan-quic' ? 'Direct LAN' : p.path === 'direct-wan-quic' ? 'Direct WAN' : p.path || 'Direct P2P'
      return { text: p.latencyMs ? `${path} · ${p.latencyMs} ms` : path, tone: 'ok' }
    }
    return { text: 'Offline / Hub fallback', tone: 'mut' }
  }
</script>

<div class="space-y-5" data-testid="sync-devices-panel">
  <!-- Hero Status Card -->
  <section class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-5 space-y-4">
    <div class="flex flex-wrap items-start justify-between gap-3">
      <div>
        <div class="flex items-center gap-2">
          <h3 class="m-0 text-[16px] font-semibold text-[var(--ink)]">Multi-Device Sync</h3>
          {#if status?.paired}
            <span
              class="inline-flex items-center gap-1 rounded-full px-2.5 py-0.5 text-[11.5px] font-semibold {directPeersCount > 0
                ? 'bg-[var(--ok-soft)] text-[var(--ok-ink)]'
                : 'bg-[var(--surf2)] text-[var(--mut)]'}"
            >
              {#if directPeersCount > 0}
                <CheckCircle2 size={12} />
                <span>Direct P2P · 0 sats</span>
              {:else if status.sseConnected}
                <span>Hub Live · 0 sats</span>
              {:else}
                <span>Connecting…</span>
              {/if}
            </span>
          {:else if !loading}
            <span class="rounded-full bg-[var(--surf2)] px-2.5 py-0.5 text-[11.5px] font-medium text-[var(--mut)]">
              Not paired
            </span>
          {/if}
        </div>
        <p class="mt-1 mb-0 text-[13.5px] text-[var(--mut)]">
          Keep all your Rulebooks automatically in sync across laptops — end-to-end encrypted, direct device-to-device first, with automatic Hub catch-up when a laptop sleeps.
        </p>
      </div>

      <div class="flex items-center gap-2">
        {#if status?.paired}
          <Button variant="secondary" size="sm" disabled={busy} onclick={handleSyncNow}>
            <RefreshCw size={14} />
            <span>Sync Now</span>
          </Button>
        {/if}
        <Button variant="primary" size="sm" disabled={busy} onclick={handlePair}>
          <Link2 size={14} />
          <span>Pair Another Device</span>
        </Button>
      </div>
    </div>

    {#if status?.paired}
      <div class="grid grid-cols-1 sm:grid-cols-3 gap-3 pt-1">
        <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)]/50 px-3.5 py-2.5">
          <div class="text-[11.5px] text-[var(--mut)]">Synced Rulebooks</div>
          <div class="mt-0.5 text-[18px] font-bold text-[var(--ink)] num">{status.syncedShards ?? 0}</div>
        </div>
        <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)]/50 px-3.5 py-2.5">
          <div class="text-[11.5px] text-[var(--mut)]">Direct P2P Traffic</div>
          <div class="mt-0.5 text-[15px] font-semibold text-[var(--ink)] mono">
            {fmtSyncBytes(status.p2p?.directBytesSent ?? 0)} ↑ · {fmtSyncBytes(status.p2p?.directBytesRecv ?? 0)} ↓
          </div>
        </div>
        <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)]/50 px-3.5 py-2.5">
          <div class="text-[11.5px] text-[var(--mut)]">Hub Fallback</div>
          <div class="mt-0.5 text-[15px] font-semibold text-[var(--ink)] mono">
            {fmtSyncBytes(status.hubBytesSent ?? 0)} sent
          </div>
        </div>
      </div>
    {/if}

    {#if status?.lastError}
      <div class="flex items-start gap-2 rounded-xl border border-[var(--amber-line)] bg-[var(--amber-soft)] px-3.5 py-2.5 text-[13px] text-[var(--amber-ink)]">
        <AlertTriangle size={15} class="shrink-0 mt-0.5" />
        <span>{status.lastError}</span>
      </div>
    {/if}
  </section>

  <!-- Active Pairing Code + Offline SVG QR -->
  {#if pairCode}
    <section class="rounded-2xl border border-[var(--amber-line)] bg-[var(--amber-soft)]/50 p-5 space-y-4" data-testid="sync-pair-qr-card">
      <div class="flex flex-wrap items-start gap-5">
        {#if pairQrUri}
          <div class="shrink-0 rounded-xl border border-[var(--line)] bg-white p-2.5 shadow-xs">
            <img src={pairQrUri} alt="Device pairing QR code" class="h-36 w-36 block" />
          </div>
        {/if}
        <div class="min-w-0 flex-1 space-y-2.5">
          <h4 class="m-0 text-[15px] font-semibold text-[var(--ink)]">
            Pairing Code Ready (expires in {Math.max(1, Math.ceil((pairExpiresAt - Math.floor(Date.now() / 1000)) / 60))} min)
          </h4>
          <p class="m-0 text-[13px] text-[var(--ink2)]">
            On your second laptop, paste this code into <strong>Settings → Sync</strong> or type
            <code class="mono text-[12px]">/nektar sync join &lt;code&gt;</code> in Hermes chat.
          </p>
          <div class="flex items-center gap-2">
            <code class="flex-1 truncate rounded-lg border border-[var(--line)] bg-[var(--surf)] px-3 py-2 text-[12px] mono text-[var(--ink)]">
              {pairCode}
            </code>
            <Button variant="primary" size="sm" onclick={handleCopyPairCode}>
              <Copy size={14} />
              <span>Copy</span>
            </Button>
          </div>
        </div>
      </div>
    </section>
  {/if}

  <!-- Paired Devices List -->
  {#if status?.paired && (status.devices?.length ?? 0) > 0}
    <section class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-5 space-y-3">
      <div class="flex items-center justify-between gap-2">
        <h4 class="m-0 text-[14.5px] font-semibold text-[var(--ink)]">
          Paired Devices ({status.devices?.length ?? 0})
        </h4>
        <span class="text-[12px] text-[var(--mut)]">Key Epoch {status.epoch ?? 1}</span>
      </div>

      <div class="divide-y divide-[var(--line)]">
        {#each status.devices ?? [] as dev (dev.deviceId)}
          {@const badge = peerBadge(dev.deviceId, dev.pubHex, dev.revokedAt)}
          <div class="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-1 last:pb-0">
            <div class="min-w-0">
              <div class="flex items-center gap-2">
                <span class="font-semibold text-[14px] text-[var(--ink)]">{dev.label || dev.deviceId}</span>
                <span
                  class="rounded-full px-2 py-0.5 text-[11px] font-medium {badge.tone === 'ok'
                    ? 'bg-[var(--ok-soft)] text-[var(--ok-ink)]'
                    : badge.tone === 'bad'
                      ? 'bg-[var(--bad-soft)] text-[var(--bad-ink)]'
                      : 'bg-[var(--surf2)] text-[var(--mut)]'}"
                >
                  {badge.text}
                </span>
              </div>
              <div class="mt-0.5 text-[12px] text-[var(--mut)] mono">{dev.deviceId}</div>
            </div>

            {#if !dev.revokedAt && dev.deviceId !== status.localDeviceId}
              <Button
                variant="ghost"
                size="sm"
                disabled={busy}
                onclick={() => handleRevoke(dev.deviceId, dev.label || dev.deviceId)}
              >
                <ShieldOff size={14} />
                <span>Revoke</span>
              </Button>
            {/if}
          </div>
        {/each}
      </div>
    </section>
  {/if}

  <!-- Join Existing Group -->
  <section class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-5 space-y-3">
    <h4 class="m-0 text-[14.5px] font-semibold text-[var(--ink)]">Connect to Another Laptop</h4>
    <p class="m-0 text-[13px] text-[var(--mut)]">
      Have a <code class="mono">nektarsync1…</code> pairing code from your first laptop? Paste it below to start syncing immediately.
    </p>
    <div class="flex flex-col sm:flex-row gap-2">
      <input
        type="text"
        bind:value={joinInput}
        placeholder="Paste nektarsync1… pairing code"
        class="flex-1 rounded-xl border border-[var(--line)] bg-[var(--surf2)] px-3.5 py-2 text-[13.5px] text-[var(--ink)] mono"
      />
      <Button variant="primary" size="sm" disabled={busy || !joinInput.trim()} onclick={handleJoin}>
        <span>Connect</span>
      </Button>
    </div>
  </section>

  <!-- Sync Transport Mode -->
  {#if status?.paired}
    <section class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-5 space-y-3">
      <h4 class="m-0 text-[14.5px] font-semibold text-[var(--ink)]">Connection Mode</h4>
      <div class="grid grid-cols-1 sm:grid-cols-3 gap-2">
        {#each [
          { id: 'auto' as const, title: 'Auto (Recommended)', desc: 'Direct P2P first, Hub catch-up if sleeping' },
          { id: 'p2p' as const, title: 'Direct P2P Only', desc: 'Zero Hub storage · strictly laptop-to-laptop' },
          { id: 'ring' as const, title: 'Hub Only', desc: 'Encrypted Hub mailbox relay only' }
        ] as opt (opt.id)}
          <button
            type="button"
            disabled={busy}
            onclick={() => handleModeChange(opt.id)}
            class="rounded-xl border p-3 text-left cursor-pointer transition-colors {status.transport === opt.id
              ? 'border-[var(--amber)] bg-[var(--amber-soft)]/50'
              : 'border-[var(--line)] bg-[var(--surf2)]/40 hover:border-[var(--line2)]'}"
          >
            <div class="text-[13px] font-semibold text-[var(--ink)]">{opt.title}</div>
            <div class="mt-0.5 text-[11.5px] text-[var(--mut)]">{opt.desc}</div>
          </button>
        {/each}
      </div>
    </section>
  {/if}
</div>
