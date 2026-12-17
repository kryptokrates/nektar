<script lang="ts">
  import { onMount } from 'svelte'
  import type { Brc100Provider, State } from '../lib/types'
  import { operatorFetch, operatorJSON, postJSON } from '../lib/api'
  import { fmtSatsLabel, fmtSignedSatsLabel, SATS_TOOLTIP } from '../lib/copy'
  import { formatFiatApprox } from '../lib/friendlyUx'
  import { shortHash } from '../lib/format'
  import { buildQrSvgDataUri } from '../lib/qrSvg'

  interface WalletAction {
    txid?: string
    satoshis?: number
    status?: string
    description?: string
    isOutgoing?: boolean
    labels?: string[]
  }

  interface Props {
    s: State
    marketEnabled: boolean
    developerMode?: boolean
    showFiatHints?: boolean
    onChangeShowFiatHints?: (next: boolean) => void
    onRefresh: () => Promise<void>
    onToast: (msg: string, isErr?: boolean) => void
    onConfirm: (title: string, detail: string) => Promise<boolean>
    onOpenSettings?: () => void
    onOpenVaults?: () => void
  }

  let {
    s,
    marketEnabled,
    developerMode = false,
    showFiatHints = true,
    onChangeShowFiatHints,
    onRefresh,
    onToast,
    onConfirm,
    onOpenSettings,
    onOpenVaults
  }: Props = $props()

  let busy = $state(false)
  let actions = $state<WalletAction[]>([])
  const selectedProvider: Exclude<Brc100Provider, null | 'Embedded BRC-100'> = 'BSV Desktop'
  let showTech = $state(false)

  // Safety guardrail presets (synced from active spend policy)
  let profile = $state<'secure' | 'standard' | 'easy'>('standard')
  let maxPerDeal = $state('250')
  let maxPerDay = $state('20000')
  let lastCapSync = $state('')

  const brc100 = $derived(s.treasury.brc100)
  const connected = $derived(Boolean(brc100?.connected))
  const identityPinned = $derived(Boolean(brc100?.identityPinned))
  const identityMismatch = $derived(Boolean(brc100?.identityMismatch))
  const networkMatched = $derived(Boolean(brc100?.connected && brc100?.networkMatched && !brc100?.identityMismatch))
  const readOnlySats = $derived(brc100?.readOnlySats ?? s.treasury.sats ?? 0)
  const confirmedSats = $derived(brc100?.confirmedSats ?? s.treasury.confirmedSats ?? 0)
  const endpoint = $derived(brc100?.endpoint ?? 'http://127.0.0.1:3321')
  const isEmbedded = $derived((brc100?.custodyMode ?? s.treasury.walletMode) === 'embedded')
  const killSwitchOn = $derived(Boolean(s.autonomy?.killSwitch))
  const activePolicies = $derived((s.settings?.policies ?? []).filter((p) => p.active && !p.revokedAt))
  const bfingerHandle = $derived(s.identity?.handle ?? brc100?.bfingerHandle ?? null)
  const isBfingerVerified = $derived(s.identity?.source === 'bfinger')

  const spentToday = $derived(s.treasury.spendGuard?.spentToday ?? s.treasury.dailySpent ?? 0)
  const dailyCap = $derived(Math.max(1, s.marketBook?.activePolicy?.maxPerDay ?? s.treasury.spendGuard?.maxPerDay ?? 20000))
  const spendPct = $derived(Math.min(100, Math.round((spentToday / dailyCap) * 100)))
  const fundAddr = $derived(s.treasury.address ?? '')
  const fundQrUri = $derived(fundAddr ? buildQrSvgDataUri(`bitcoin:${fundAddr}`) : null)

  async function copyFundAddress() {
    if (!fundAddr) return
    try {
      await navigator.clipboard.writeText(fundAddr)
      onToast('Funding address copied')
    } catch {
      onToast('Clipboard unavailable', true)
    }
  }

  $effect(() => {
    const ap = s.marketBook?.activePolicy
    const sg = s.treasury.spendGuard
    const deal = ap?.maxPerDeal ?? s.treasury.perDealCapSats ?? 250
    const day = ap?.maxPerDay ?? sg?.maxPerDay ?? 20000
    const key = `${deal}:${day}`
    if (key !== lastCapSync) {
      lastCapSync = key
      maxPerDeal = String(deal)
      maxPerDay = String(day)
      profile = deal <= 300 ? 'secure' : deal <= 2500 ? 'standard' : 'easy'
    }
  })

  async function loadActions() {
    try {
      const r = await fetch('/v1/wallet/actions?limit=25')
      if (r.ok) {
        const j = (await r.json()) as { actions?: WalletAction[] }
        actions = j.actions ?? []
      }
    } catch {}
  }

  onMount(() => {
    void loadActions()
  })

  async function connectBrc100() {
    if (busy) return
    busy = true
    try {
      const r = await operatorJSON<{ ok?: boolean; brc100?: { provider?: string }; desktopAvailable?: boolean; error?: string }>(
        'POST',
        '/v1/wallet/brc100/connect',
        { provider: selectedProvider, endpoint },
        'Connect wallet'
      )
      if (!r) return
      if (!r.ok || !r.data.ok) {
        onToast(r.data.error ?? 'Could not connect wallet', true)
        return
      }
      const prov = r.data.brc100?.provider || selectedProvider
      onToast(`Connected ${prov}`)
      await onRefresh()
      await loadActions()
    } finally {
      busy = false
    }
  }

  async function disconnectBrc100() {
    if (busy) return
    busy = true
    try {
      const r = await operatorJSON<{ ok?: boolean; error?: string }>(
        'POST',
        '/v1/wallet/brc100/disconnect',
        {},
        'Disconnect wallet'
      )
      if (!r) return
      if (!r.ok) {
        onToast(r.data.error ?? 'Disconnect failed', true)
        return
      }
      onToast('Wallet disconnected · you can still read & browse')
      await onRefresh()
    } finally {
      busy = false
    }
  }

  async function refreshBalance() {
    if (busy) return
    busy = true
    try {
      const r = await postJSON<{ ok?: boolean; balanceSats?: number; error?: string }>('/v1/wallet/sync', {})
      if (!r.ok) {
        onToast(r.data.error ?? 'Refresh failed', true)
        return
      }
      onToast('Balance updated')
      await onRefresh()
      await loadActions()
    } finally {
      busy = false
    }
  }

  async function copyIdentityKey() {
    const key = brc100?.identityPubKey
    if (!key) return
    await navigator.clipboard.writeText(key).catch(() => {})
    onToast('BSV Identity Key copied')
  }

  function pickPreset(p: 'secure' | 'standard' | 'easy') {
    profile = p
    if (p === 'secure') {
      maxPerDeal = '250'
      maxPerDay = '2000'
    } else if (p === 'standard') {
      maxPerDeal = '2000'
      maxPerDay = '20000'
    } else {
      maxPerDeal = '5000'
      maxPerDay = '50000'
    }
  }

  async function saveLimits() {
    busy = true
    try {
      const body: Record<string, unknown> = {
        preset: profile === 'secure' ? 'buyer' : 'both',
        profile,
        maxPerDeal: Math.max(1, parseInt(maxPerDeal, 10) || 250),
        maxPerDay: Math.max(1, parseInt(maxPerDay, 10) || 20000),
        zeroConfMax: profile === 'secure' ? 0 : 1000
      }
      if (s.network === 'main') {
        const ok = await onConfirm('Update spending limits', `Allow up to ${body.maxPerDeal} sats per purchase and ${body.maxPerDay} sats per day?`)
        if (!ok) return
      }
      const r = await operatorFetch('POST', '/v1/policies', body, 'Save spending limits')
      if (r && r.ok) {
        onToast('Spending limits updated')
        await onRefresh()
      }
    } finally {
      busy = false
    }
  }

  async function toggleKill() {
    const next = !killSwitchOn
    const r = await operatorFetch('POST', '/v1/automation/kill', { enabled: next }, next ? 'Pause spending' : 'Resume spending')
    if (r && r.ok) {
      onToast(next ? 'All spending paused' : 'Spending resumed')
      await onRefresh()
    }
  }

  const visibleActions = $derived(
    actions.filter((a) => {
      const d = (a.description ?? '').toLowerCase()
      return !d.includes('fuel fan-out') && !d.includes('fuel pool')
    })
  )
</script>

<div class="sheet-body">
  <!-- Wallet Status Card -->
  <div class="brc-card" data-testid="brc100-session-card">
    <div class="sec-hd">
      <div class="brc-title">
        <strong>Your Wallet</strong>
        <span class="xs mut">
          {connected ? (brc100?.provider ?? 'BSV Desktop') : 'Optional'}
          · {s.network === 'main' ? 'Real money mode' : 'Practice mode (free test coins)'}
        </span>
      </div>
      <span class="xs status-lbl" class:ok={connected && networkMatched} class:bad={connected && !networkMatched} class:amber={!connected}>
        {connected ? (identityMismatch ? 'Identity mismatch' : networkMatched ? 'Connected ✓' : 'Mode mismatch') : 'Not connected'}
      </span>
    </div>

    {#if identityMismatch}
      <div class="id-alert xs bad" role="alert" data-testid="wallet-identity-mismatch">
        <strong>Different BSV Desktop identity detected.</strong>
        <span>{brc100?.identityMismatchReason ?? 'Switch back to this workspace’s pinned BSV Desktop profile to sign.'}</span>
      </div>
    {/if}

    {#if connected}
      <div class="id-row xs">
        <span class="mut">Wallet mode</span>
        <span class:ok={networkMatched} class:bad={!networkMatched}>
          {identityMismatch
            ? 'Signing blocked (identity mismatch)'
            : networkMatched
            ? brc100?.walletNetwork === 'main'
              ? 'Real money mode ✓'
              : 'Practice mode (free test coins) ✓'
            : `Wallet=${brc100?.walletNetwork ?? '?'} vs App=${s.network}`}
        </span>
      </div>
      {#if identityPinned && !identityMismatch}
        <div class="id-row xs" data-testid="wallet-identity-pinned">
          <span class="mut">Identity lock</span>
          <span class="ok">Self-controlled · Pinned ✓</span>
        </div>
      {/if}
      {#if brc100?.identityPubKey}
        {#if developerMode}
          <div class="id-row mono xs" data-testid="wallet-identity-key-row">
            <span class="mut">Identity key</span>
            <span class="id-val">
              <code>{shortHash(brc100.identityPubKey, 10, 8)}</code>
              <button type="button" class="link-btn xs" onclick={() => void copyIdentityKey()}>Copy</button>
            </span>
          </div>
        {/if}

        <div class="id-row xs" data-testid="wallet-bfinger-row">
          <span class="mut">Identity</span>
          <span class="id-val">
            <strong class="ink mono">{bfingerHandle ?? shortHash(brc100.identityPubKey, 10, 8)}</strong>
            <span class="xs" class:ok={isBfingerVerified} class:mut={!isBfingerVerified}>
              {isBfingerVerified ? 'bfinger ✓' : 'From key'}
            </span>
          </span>
        </div>
      {/if}
    {:else}
      <p class="mut sm">
        Reading Rulebooks, checking decisions, and verifying proofs offline are free. Connect BSV Desktop when you want to seal decisions on Bitcoin or fund co-signed Spend Vaults.
      </p>
    {/if}

    <div class="acts">
      {#if connected}
        <button type="button" class={networkMatched ? 'btn-ghost' : 'btn-pri'} disabled={busy} onclick={() => void refreshBalance()}>
          {busy ? 'Syncing…' : networkMatched ? 'Refresh balance' : 'Re-check wallet'}
        </button>
        <button type="button" class="btn-ghost" disabled={busy} onclick={() => void disconnectBrc100()}>
          Disconnect
        </button>
      {:else}
        <button type="button" class="btn-pri" disabled={busy} onclick={() => void connectBrc100()}>
          {busy ? 'Connecting…' : `Connect ${selectedProvider}`}
        </button>
      {/if}
    </div>
  </div>

  <!-- Balance & Daily Limit -->
  <div class="bal-block">
    <div class="sec-hd">
      <span class="mut xs">
        {isEmbedded ? 'Built-in local wallet' : 'Connected desktop wallet'}
      </span>
      {#if s.receipts.earned > 0}
        <span class="ok xs mono num" title={SATS_TOOLTIP}>
          +{fmtSatsLabel(s.receipts.earned)}{showFiatHints ? ` (${formatFiatApprox(s.receipts.earned)})` : ''} earned
        </span>
      {/if}
    </div>
    <div class="bal num mono" title={SATS_TOOLTIP}>
      {#if connected}
        <span>{fmtSatsLabel(readOnlySats)}</span>
        {#if showFiatHints}
          <small class="bal-fiat mut" data-testid="wallet-balance-fiat">{formatFiatApprox(readOnlySats)}</small>
        {/if}
      {:else}
        <span class="mut2">—</span> <small>connect wallet to view</small>
      {/if}
    </div>
    <p class="custody-note xs mut">
      Your keys stay on your own device and are never uploaded.
    </p>

    <div class="sg-meter">
      <div class="sec-hd xs num">
        <span class="mut">Daily spending used</span>
        <span class="mono" title={SATS_TOOLTIP}>
          {fmtSatsLabel(spentToday)} / {fmtSatsLabel(dailyCap)}
          {#if showFiatHints}
            <span class="mut2">({formatFiatApprox(dailyCap)})</span>
          {/if}
        </span>
      </div>
      <div class="sg-track" aria-hidden="true">
        <div class="sg-fill" style={`width: ${spendPct}%`}></div>
      </div>
    </div>

    {#if onChangeShowFiatHints}
      <label class="fiat-chk xs mut">
        <input
          type="checkbox"
          checked={showFiatHints}
          data-testid="wallet-toggle-fiat-hints"
          onchange={(e) => onChangeShowFiatHints?.(e.currentTarget.checked)}
        />
        <span>Show approximate USD hints (e.g. &lt;1¢) alongside sats</span>
      </label>
    {/if}
  </div>

  {#if fundAddr && readOnlySats < 1000}
    <div class="sec" data-testid="wallet-funding-qr-card">
      <div class="sec-hd">
        <div class="brc-title">
          <strong>Top Up for Paid Experts (Optional)</strong>
          <span class="xs mut">Local rules, free timestamps &amp; device sync are always 0 sats</span>
        </div>
      </div>
      <div style="display:flex;gap:14px;align-items:center;flex-wrap:wrap;margin-top:10px;">
        {#if fundQrUri}
          <div style="background:#fff;padding:8px;border-radius:10px;border:1px solid var(--line);flex-shrink:0;">
            <img src={fundQrUri} alt="BSV wallet funding QR code" style="width:112px;height:112px;display:block;" />
          </div>
        {/if}
        <div style="flex:1;min-width:180px;">
          <p class="xs mut" style="margin:0 0 8px;">
            Even <strong>1,000 sats (~$0.0005)</strong> covers ~40 paid Hub expert checks. Scan with any BSV wallet or copy your address:
          </p>
          <div style="display:flex;gap:8px;align-items:center;">
            <code class="mono xs" style="word-break:break-all;flex:1;">{fundAddr}</code>
            <button type="button" class="btn-ghost" onclick={() => void copyFundAddress()}>Copy</button>
          </div>
        </div>
      </div>
    </div>
  {/if}

  {#if onOpenVaults}
    <div class="sec" data-testid="wallet-spend-vaults-card">
      <div class="sec-hd">
        <div class="brc-title">
          <strong>Co-Signed Spend Vaults</strong>
          <span class="xs mut">
            {s.spendSafety?.vaultCount ?? 0} {(s.spendSafety?.vaultCount ?? 0) === 1 ? 'vault' : 'vaults'}
            {#if (s.spendSafety?.pendingEscalations ?? 0) > 0}
              · {s.spendSafety?.pendingEscalations} waiting approval
            {/if}
            {#if (s.spendSafety?.uncertainCount ?? 0) > 0}
              · {s.spendSafety?.uncertainCount} uncertain check
            {/if}
            {#if (s.spendSafety?.frozenCount ?? 0) > 0}
              · {s.spendSafety?.frozenCount} frozen
            {/if}
          </span>
        </div>
        <button type="button" class="btn-ghost" onclick={onOpenVaults}>
          Manage →
        </button>
      </div>
    </div>
  {/if}

  {#if marketEnabled}
    <div class="sec">
      <div class="sec-hd">
        <strong>Spending safety</strong>
        <button type="button" class="kill-link" class:paused={killSwitchOn} onclick={() => void toggleKill()}>
          {killSwitchOn ? 'Resume spending' : 'Pause all spending'}
        </button>
      </div>
      <div class="presets">
        <button type="button" class:on={profile === 'secure'} onclick={() => pickPreset('secure')}>Cautious</button>
        <button type="button" class:on={profile === 'standard'} onclick={() => pickPreset('standard')}>Balanced</button>
        <button type="button" class:on={profile === 'easy'} onclick={() => pickPreset('easy')}>Open</button>
      </div>
      <div class="cap-row">
        <label>
          <span class="mut sm" title={SATS_TOOLTIP}>
            Max per pack {showFiatHints ? `(${formatFiatApprox(parseInt(maxPerDeal, 10) || 0)})` : '(sats)'}
          </span>
          <input type="number" class="in num mono" bind:value={maxPerDeal} />
        </label>
        <label>
          <span class="mut sm" title={SATS_TOOLTIP}>
            Max per day {showFiatHints ? `(${formatFiatApprox(parseInt(maxPerDay, 10) || 0)})` : '(sats)'}
          </span>
          <input type="number" class="in num mono" bind:value={maxPerDay} />
        </label>
      </div>
      <div class="sec-hd">
        {#if onOpenSettings}
          <button type="button" class="link-btn sm" onclick={onOpenSettings}>
            All settings →
          </button>
        {:else}
          <span class="mut sm">{activePolicies.length > 0 ? 'Spending rules active' : 'Manual approval mode'}</span>
        {/if}
        <button type="button" class="btn-pri" disabled={busy} onclick={() => void saveLimits()}>Save limits</button>
      </div>
    </div>
  {/if}

  <div class="sec">
    <strong>Recent payments</strong>
    {#if visibleActions.length === 0}
      <p class="mut sm">No payments or locks yet.</p>
    {:else}
      <div class="act-list">
        {#each visibleActions.slice(0, 10) as a, i (a.txid || i)}
          <div class="act-row">
            <span class="act-desc">{(a.description || (a.isOutgoing ? 'Payment sent' : 'Received')).replace(/\bAnchor shard\b/i, 'Locked notes')}</span>
            <span class="num mono sm" class:ok={!a.isOutgoing} title={SATS_TOOLTIP}>
              {fmtSignedSatsLabel(a.isOutgoing ? -Math.abs(a.satoshis ?? 0) : Math.abs(a.satoshis ?? 0))}
            </span>
          </div>
        {/each}
      </div>
    {/if}
  </div>

  <button type="button" class="fold-btn" onclick={() => (showTech = !showTech)}>
    {showTech ? 'Hide technical details ▾' : 'Technical details ▸'}
  </button>

  {#if showTech}
    <dl class="tech-kv mono num">
      <dt>Custody</dt><dd>{brc100?.custodyMode ?? s.treasury.walletMode ?? 'embedded'}</dd>
      <dt>Endpoint</dt><dd>{endpoint}</dd>
      {#if brc100?.identityPubKey}
        <dt>Identity key</dt><dd>{shortHash(brc100.identityPubKey, 12, 8)}</dd>
      {/if}
      <dt>Confirmed</dt><dd>{connected ? fmtSatsLabel(confirmedSats) : 'disconnected'}</dd>
      {#if s.treasury.spendGuard}
        <dt>Broadcast cap</dt><dd>{fmtSatsLabel(s.treasury.spendGuard.spentToday)} / {fmtSatsLabel(s.treasury.spendGuard.maxPerDay)}</dd>
      {/if}
    </dl>
  {/if}
</div>

<style>
  .sheet-body {
    display: flex;
    flex-direction: column;
    gap: 1.15rem;
  }
  .brc-card {
    padding: 0.85rem;
    background: var(--bg-deep);
    border: 1px solid var(--line2);
    border-radius: var(--radius);
    display: flex;
    flex-direction: column;
    gap: 0.65rem;
  }
  .brc-card p {
    margin: 0;
    line-height: 1.45;
  }
  .brc-title {
    display: flex;
    flex-direction: column;
    gap: 0.12rem;
  }
  .status-lbl {
    font-weight: 600;
  }
  .id-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    padding-top: 0.35rem;
    border-top: 1px solid var(--line);
  }
  .id-val {
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
    color: var(--ink2);
  }

  .bal-block {
    display: flex;
    flex-direction: column;
    gap: 0.4rem;
  }
  .bal {
    font-size: 28px;
    font-weight: 700;
    letter-spacing: -0.03em;
    line-height: 1.15;
    display: flex;
    align-items: baseline;
    gap: 0.45rem;
    flex-wrap: wrap;
  }
  .bal-fiat {
    font-size: 13px;
    font-weight: 500;
  }
  .fiat-chk {
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
    cursor: pointer;
    padding-top: 0.25rem;
  }
  .fiat-chk input {
    accent-color: var(--amber);
  }
  .bal small {
    font-size: 13px;
    font-weight: 500;
    color: var(--mut);
  }
  .custody-note {
    margin: 0;
    line-height: 1.45;
  }
  .id-alert {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    padding: 0.55rem 0.7rem;
    border-radius: 8px;
    border: 1px solid rgba(220, 38, 38, 0.35);
    background: rgba(220, 38, 38, 0.08);
    line-height: 1.4;
  }
  .sg-meter {
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    margin-top: 0.25rem;
  }
  .sg-track {
    height: 4px;
    border-radius: 99px;
    background: var(--line);
    overflow: hidden;
  }
  .sg-fill {
    height: 100%;
    background: var(--amber);
    border-radius: 99px;
    transition: width 220ms var(--ease);
  }
  .acts {
    display: flex;
    gap: 0.45rem;
    flex-wrap: wrap;
  }
  .sec-hd {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
  }
  .sec {
    display: flex;
    flex-direction: column;
    gap: 0.65rem;
    padding-top: 0.9rem;
    border-top: 1px solid var(--line);
  }
  .presets {
    display: grid;
    grid-template-columns: repeat(3, 1fr);
    gap: 0.35rem;
  }
  .presets button {
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 7px;
    padding: 0.42rem;
    color: var(--mut);
    font-size: var(--text-sm);
    cursor: pointer;
  }
  .presets button.on {
    border-color: var(--amber-line);
    color: var(--ink);
    background: var(--amber-soft);
    font-weight: 600;
  }
  .cap-row {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 0.55rem;
  }
  .cap-row label {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
  }
  .in {
    width: 100%;
    background: var(--bg-deep);
    border: 1px solid var(--line2);
    border-radius: 7px;
    color: var(--ink);
    padding: 0.42rem 0.65rem;
    font-size: var(--text-sm);
  }
  .act-list {
    display: flex;
    flex-direction: column;
  }
  .act-row {
    display: flex;
    justify-content: space-between;
    gap: 0.75rem;
    padding: 0.5rem 0;
    border-bottom: 1px solid var(--line);
    font-size: var(--text-sm);
  }
  .act-desc {
    color: var(--ink2);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .kill-link {
    background: none;
    border: 0;
    padding: 0;
    color: var(--bad);
    font-size: var(--text-sm);
    cursor: pointer;
  }
  .kill-link.paused {
    color: var(--ok);
  }
  .btn-pri {
    background: var(--amber);
    color: var(--on-amber);
    border: 0;
    border-radius: 7px;
    padding: 0.42rem 0.88rem;
    font-size: var(--text-sm);
    font-weight: 600;
    cursor: pointer;
  }
  .btn-ghost {
    background: transparent;
    color: var(--ink2);
    border: 1px solid var(--line2);
    border-radius: 7px;
    padding: 0.38rem 0.78rem;
    font-size: var(--text-sm);
    cursor: pointer;
  }
  .link-btn,
  .fold-btn {
    background: none;
    border: 0;
    padding: 0;
    font-size: var(--text-sm);
    cursor: pointer;
    text-align: left;
  }
  .link-btn {
    color: var(--amber);
  }
  .fold-btn {
    color: var(--mut);
  }
  .tech-kv {
    margin: 0;
    padding: 0.65rem;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 8px;
    display: grid;
    grid-template-columns: 88px minmax(0, 1fr);
    gap: 0.28rem 0.6rem;
    font-size: 12px;
  }
  .tech-kv dt {
    color: var(--mut2);
  }
  .tech-kv dd {
    margin: 0;
    color: var(--ink2);
    word-break: break-all;
  }
  .xs {
    font-size: 11.5px;
  }
  .sm {
    font-size: var(--text-sm);
  }
  .mut {
    color: var(--mut);
  }
  .mut2 {
    color: var(--mut2);
  }
  .ok {
    color: var(--ok);
  }
  .amber {
    color: var(--amber);
  }
  .bad {
    color: var(--bad);
  }
</style>
