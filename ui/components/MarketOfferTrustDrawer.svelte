<script lang="ts">
  import type { GovernanceGateDecision } from '../lib/governance'
  import { getJurisdictionPack } from '../lib/governance'
  import type { HubCatalogEntry, NetworkOffer, OfferProbeResult, RecentBuyAudit } from '../lib/types'
  import { operatorJSON, postJSON } from '../lib/api'
  import { formatFreshnessLabel, formatRightsLabel } from '../lib/diff'
  import { HONESTY_NOTICE, SATS_TOOLTIP, fmtSatsLabel, formatHumanTimestamp } from '../lib/copy'
  import { formatFiatApprox } from '../lib/friendlyUx'
  import { agoUnix, shortHash, shortSha } from '../lib/format'
  import { describeHubIncentive } from '../lib/storefront'
  import { clearanceTierForLevel } from '../lib/trust'

  interface Props {
    offer: NetworkOffer
    hub?: HubCatalogEntry | null
    policyReasons?: string[]
    developerMode?: boolean
    showFiatHints?: boolean
    gateDecision: GovernanceGateDecision
    needsOverride: boolean
    acquireBusyId: string | null
    brc100Allowed: boolean
    brc100Code?: 'BRC100_DISCONNECTED' | 'BRC100_NETWORK_MISMATCH' | 'BRC100_IDENTITY_MISMATCH'
    cachedProbe?: OfferProbeResult | null
    unlockedBuy?: RecentBuyAudit & { receiptToken?: string } | null
    ratingBusyId?: string | null
    onBuy: (offer: NetworkOffer, opts: { overridePolicy: boolean }) => void
    onCancelOverride: () => void
    onOpenPolicySettings: () => void
    onOpenWalletSheet: () => void
    onMuteSeller: (sellerPub: string, sellerHandle: string) => void
    onProbed?: (offerId: string, res: OfferProbeResult) => void
    onRateDeal?: (dealId: string, outcome: 'useful' | 'misleading') => void
    onOpenMemory?: (shard: string, seq?: number) => void
    onTestInPlayground?: (shard: string) => void
    onInspectReceipt?: (token: string) => void
    watched?: boolean
    onToggleWatch?: () => void
    onBackMobile?: () => void
    onClose?: () => void
    onToast: (msg: string, isErr?: boolean) => void
  }

  let {
    offer,
    hub = null,
    policyReasons = [],
    developerMode = false,
    showFiatHints = true,
    gateDecision,
    needsOverride,
    acquireBusyId,
    brc100Allowed,
    brc100Code,
    cachedProbe = null,
    unlockedBuy = null,
    ratingBusyId = null,
    onBuy,
    onCancelOverride,
    onOpenPolicySettings,
    onOpenWalletSheet,
    onMuteSeller,
    onProbed,
    onRateDeal,
    onOpenMemory,
    onTestInPlayground,
    onInspectReceipt,
    watched = false,
    onToggleWatch,
    onBackMobile,
    onClose,
    onToast
  }: Props = $props()

  let probeQuestion = $state('')
  let probeOpen = $state(false)
  let probeBusy = $state(false)
  let probeErr = $state('')
  let localProbe = $state<OfferProbeResult | null>(null)
  let lastOfferId = $state('')
  let detailsOpen = $state(false)
  let bfingerBusy = $state(false)
  let bfingerVerified = $state<{ handle: string; identityPubKey?: string; tofuPinned?: boolean } | null>(null)
  let bfingerMismatch = $state<string | null>(null)

  $effect(() => {
    if (offer.id !== lastOfferId) {
      lastOfferId = offer.id
      probeQuestion = ''
      probeOpen = false
      probeErr = ''
      localProbe = null
      bfingerVerified = null
      bfingerMismatch = null
      detailsOpen = false
    }
  })

  function domainKind(domain: string): 'postgres' | 'compliance' | 'security' | 'sre' {
    const d = (domain || '').toLowerCase()
    if (d.includes('postgres') || d.includes('sql') || d.includes('data')) return 'postgres'
    if (d.includes('compliance') || d.includes('audit') || d.includes('legal')) return 'compliance'
    if (d.includes('security') || d.includes('sec')) return 'security'
    return 'sre'
  }

  function domainColor(domain: string): string {
    const k = domainKind(domain)
    if (k === 'postgres') return '#3b82f6'
    if (k === 'compliance') return '#16a34a'
    if (k === 'security') return '#8b5cf6'
    return '#d97706'
  }

  function domainTint(domain: string): string {
    const k = domainKind(domain)
    if (k === 'postgres') return 'rgba(59, 130, 246, 0.14)'
    if (k === 'compliance') return 'rgba(22, 163, 74, 0.14)'
    if (k === 'security') return 'rgba(139, 92, 246, 0.15)'
    return 'rgba(217, 119, 6, 0.15)'
  }

  function shortHubLabel(name: string): string {
    return (name || '')
      .replace(/\s+Public\s+Hub$/i, '')
      .replace(/\s+Relay$/i, '')
      .replace(/\s+Hub$/i, '')
      .trim() || name
  }

  const kind = $derived(domainKind(offer.domain))
  const probeRes = $derived(localProbe ?? cachedProbe ?? null)
  const hasProbe = $derived(Boolean(offer.queryEndpoint && (offer.queryPriceSats ?? 0) > 0))
  const effectiveReasons = $derived(
    policyReasons.length > 0 ? policyReasons : gateDecision.reasons
  )
  const outOfPolicy = $derived(gateDecision.decision === 'DENY' || effectiveReasons.length > 0)
  const stateMode = $derived<'unlocked' | 'probed' | 'encrypted'>(
    unlockedBuy ? 'unlocked' : probeRes ? 'probed' : 'encrypted'
  )
  const jurPack = $derived(getJurisdictionPack(offer.jurisdiction ?? 'global'))
  const clearanceTier = $derived(clearanceTierForLevel(offer.clearanceLevel ?? 0))
  const hubIncentive = $derived(
    hub
      ? describeHubIncentive(hub)
      : describeHubIncentive({ feePreset: 'free', relayFeeBps: 0, queryFeeSats: 0 })
  )
  const shortHubFee = $derived(
    hubIncentive.modelLabel === 'TermsRoute relay'
      ? `${((hub?.relayFeeBps ?? 200) / 100).toFixed((hub?.relayFeeBps ?? 200) % 100 === 0 ? 0 : 1)}% relay`
      : '0% fee'
  )

  const consensusTimeText = $derived.by(() => {
    const ts = offer.consensusTimeUnix ?? offer.updatedAt
    return formatHumanTimestamp(ts) || '—'
  })

  async function verifySellerBfinger() {
    if (bfingerBusy || !offer.sellerHandle) return
    bfingerBusy = true
    bfingerMismatch = null
    try {
      const qs = new URLSearchParams({ handle: offer.sellerHandle })
      if (offer.sellerPub) qs.set('expectedPub', offer.sellerPub)
      const r = await fetch(`/v1/identity/bfinger/resolve?${qs.toString()}`)
      const data = (await r.json().catch(() => ({}))) as {
        ok?: boolean
        matched?: boolean
        code?: string
        handle?: string
        identityPubKey?: string
        tofuPinned?: boolean
        error?: string
      }
      if (r.status === 409 || data.code === 'BFINGER_KEY_MISMATCH' || data.matched === false) {
        bfingerVerified = null
        bfingerMismatch = data.error ?? `${offer.sellerHandle} resolved to a different BSV Identity Key than this listing.`
        onToast(bfingerMismatch, true)
        return
      }
      if (!r.ok || !data.ok) {
        onToast(data.error ?? `Could not resolve ${offer.sellerHandle}`, true)
        return
      }
      bfingerVerified = {
        handle: data.handle ?? offer.sellerHandle,
        identityPubKey: data.identityPubKey ?? offer.sellerPub,
        tofuPinned: data.tofuPinned !== false
      }
      onToast(`Verified ${bfingerVerified.handle}`)
    } finally {
      bfingerBusy = false
    }
  }

  async function copySellerPub() {
    if (!offer.sellerPub) return
    await navigator.clipboard.writeText(offer.sellerPub).catch(() => {})
    onToast('Seller key copied')
  }

  async function runProbeQuery(e?: Event) {
    e?.preventDefault()
    if (probeBusy) return
    const q = probeQuestion.trim() || `Key takeaway from ${offer.title}`
    probeBusy = true
    probeErr = ''
    try {
      if (!brc100Allowed) {
        const r = await postJSON<{
          ok?: boolean
          freeSample?: boolean
          paidSats?: number
          spvVerifiedCount?: number
          item?: OfferProbeResult['item']
          truthNote?: string
          error?: string
        }>('/v1/market/free-preview', { offerId: offer.id, question: q })
        if (!r.ok || r.data.error) {
          probeErr = r.data.error ?? 'Free preview unavailable'
          return
        }
        const next: OfferProbeResult = {
          paidSats: 0,
          spvVerifiedCount: r.data.spvVerifiedCount ?? 1,
          item: r.data.item,
          truthNote: r.data.truthNote
        }
        localProbe = next
        onProbed?.(offer.id, next)
        onToast('Free verified sample loaded (0 sats)')
        return
      }
      if (!hasProbe) return
      const r = await operatorJSON<{
        ok?: boolean
        paidSats?: number
        paymentTxid?: string
        spvVerifiedCount?: number
        item?: OfferProbeResult['item']
        truthNote?: string
        error?: string
      }>(
        'POST',
        '/v1/market/probe-query',
        { offerId: offer.id, question: q, maxSats: offer.queryPriceSats },
        `Test question on ${offer.title}`
      )
      if (!r || !r.ok || r.data.error) {
        probeErr = r?.data.error ?? 'Test question failed'
        return
      }
      const next: OfferProbeResult = {
        paidSats: r.data.paidSats ?? offer.queryPriceSats ?? 0,
        paymentTxid: r.data.paymentTxid,
        spvVerifiedCount: r.data.spvVerifiedCount ?? 0,
        item: r.data.item,
        truthNote: r.data.truthNote
      }
      localProbe = next
      onProbed?.(offer.id, next)
      onToast(`Sample verified (-${fmtSatsLabel(next.paidSats)})`)
    } finally {
      probeBusy = false
    }
  }
</script>

<aside class="modal-card" data-testid={`offer-inspector-${offer.id}`} aria-label="Knowledge pack details">
  <!-- 1. Visual Hero Header -->
  <header class="m-hd">
    <div
      class="m-icon"
      style={`background:${domainTint(offer.domain)}; color:${domainColor(offer.domain)}`}
      aria-hidden="true"
    >
      {#if kind === 'postgres'}
        <svg viewBox="0 0 20 20" width="22" height="22" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
          <ellipse cx="10" cy="5.5" rx="6" ry="2.5" />
          <path d="M4 5.5v9c0 1.4 2.7 2.5 6 2.5s6-1.1 6-2.5v-9" />
          <path d="M4 10c0 1.4 2.7 2.5 6 2.5s6-1.1 6-2.5" />
        </svg>
      {:else if kind === 'compliance'}
        <svg viewBox="0 0 20 20" width="22" height="22" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
          <path d="M10 2.5l6 2.5v5c0 3.7-2.6 6.4-6 7.5-3.4-1.1-6-3.8-6-7.5V5l6-2.5z" />
          <path d="M7.3 10.2l1.8 1.8 3.7-3.8" />
        </svg>
      {:else if kind === 'security'}
        <svg viewBox="0 0 20 20" width="22" height="22" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
          <rect x="4.5" y="9" width="11" height="8" rx="2" />
          <path d="M7 9V6.5a3 3 0 0 1 6 0V9" />
          <circle cx="10" cy="13" r="1" fill="currentColor" stroke="none" />
        </svg>
      {:else}
        <svg viewBox="0 0 20 20" width="22" height="22" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">
          <path d="M2.5 10.5h3.2l2-5.5 3.6 10 2-4.5h4.2" />
        </svg>
      {/if}
    </div>

    <div class="m-hd-copy">
      <h3 class="m-title">{offer.title}</h3>
      <div class="m-author xs">
        <button
          type="button"
          class="author-btn"
          title={offer.sellerPub ? `Copy BSV key (${offer.sellerPub})` : offer.sellerHandle}
          onclick={() => void copySellerPub()}
        >
          {offer.sellerHandle}
        </button>
        <button
          type="button"
          class="verify-chip"
          class:verified={Boolean(bfingerVerified)}
          class:mismatch={Boolean(bfingerMismatch)}
          disabled={bfingerBusy}
          onclick={() => void verifySellerBfinger()}
          data-testid="verify-seller-bfinger-btn"
          title="Verify bfinger handle against pinned BSV Identity Key"
        >
          {#if bfingerMismatch}
            ✕ Key mismatch
          {:else if bfingerVerified}
            ✓ Pinned
          {:else if bfingerBusy}
            …
          {:else}
            Verify
          {/if}
        </button>
      </div>
      {#if bfingerMismatch}
        <div class="bad xs" role="alert" data-testid="bfinger-mismatch-alert">{bfingerMismatch}</div>
      {/if}
    </div>

    {#if onClose}
      <button
        type="button"
        class="close-x"
        aria-label="Close pack details"
        onclick={onClose}
        data-testid="offer-sheet-close"
      >
        ✕
      </button>
    {/if}
  </header>

  <div class="m-body">
    <!-- 2. 3 Crisp Visual Metric Tiles -->
    <div class="stat-strip">
      <div class="stat-tile" title={SATS_TOOLTIP}>
        <strong class="stat-val mono num" class:bad={outOfPolicy}>{fmtSatsLabel(offer.priceSats)}</strong>
        <span class="stat-lbl xs mut">
          {showFiatHints ? `Unlock · ${formatFiatApprox(offer.priceSats)}` : 'Unlock'}
        </span>
      </div>
      <div class="stat-tile">
        <strong class="stat-val num">{offer.records} notes</strong>
        <span class="stat-lbl xs" class:ok={offer.sealed} class:amber={!offer.sealed}>
          {offer.sealed ? '● Locked' : 'Draft'}
        </span>
      </div>
      <div class="stat-tile" title={hub?.gaspLagSec !== undefined ? `${offer.hubName} · ${hub.gaspLagSec}s GASP sync` : offer.hubName}>
        <strong class="stat-val">{shortHubLabel(offer.hubName)}</strong>
        <span class="stat-lbl xs amber mono num">{shortHubFee}</span>
      </div>
    </div>

    {#if outOfPolicy && effectiveReasons.length > 0}
      <div class="policy-note xs bad">
        {effectiveReasons[0]}
      </div>
    {/if}

    <!-- 3. Clean Editorial Preview -->
    {#if offer.previewSample}
      <p class="m-preview sm">
        “{offer.previewSample}”
      </p>
    {/if}

    <!-- 4. Progressive Disclosure: Free Sample (without wallet) or Paid Probe -->
    {#if (probeOpen || probeRes) && (hasProbe || !brc100Allowed)}
      <div class="sub-box">
        <form class="probe-row" onsubmit={runProbeQuery}>
          <input
            type="text"
            class="in-probe"
            bind:value={probeQuestion}
            placeholder={brc100Allowed ? 'Ask a sample question…' : 'Ask 1 free preview question (no wallet needed)…'}
            disabled={probeBusy}
            aria-label="Test question"
            data-testid="offer-probe-input"
          />
          <button
            type="submit"
            class="row-act pri"
            disabled={probeBusy || (brc100Allowed && !probeQuestion.trim())}
            data-testid="offer-probe-submit"
          >
            {probeBusy ? '…' : brc100Allowed ? `Ask · ${offer.queryPriceSats}s` : 'Try free'}
          </button>
        </form>
        {#if probeErr}
          <div class="bad xs">{probeErr}</div>
        {/if}
        {#if probeRes}
          <div class="probe-out" data-testid="probe-sample-card">
            <div class="xs ok">
              {probeRes.paidSats === 0
                ? `Free verified sample · 0 sats`
                : `Verified (${probeRes.spvVerifiedCount}) · -${fmtSatsLabel(probeRes.paidSats)}`}
            </div>
            {#if probeRes.item?.text}
              <p class="sm probe-txt">{probeRes.item.text}</p>
            {:else}
              <p class="xs mut m0">No matching notes found.</p>
            {/if}
            {#if probeRes.paidSats === 0 && !brc100Allowed}
              <div class="xs mut">Want all {offer.records} notes? Connect your wallet below to unlock.</div>
            {/if}
          </div>
        {/if}
      </div>
    {/if}

    <!-- 5. Progressive Disclosure: Technical Details (only shown when toggled) -->
    {#if detailsOpen}
      <div class="sub-box" data-testid="offer-governance-gate">
        {#if developerMode}
          <div class="gate-grid mono xs">
            <div class="gate-item">
              <span class="mut">SpendGuard</span>
              <strong class:ok={gateDecision.cedarOk} class:bad={!gateDecision.cedarOk}>
                {gateDecision.cedarOk ? 'Pass' : 'Deny'}
              </strong>
            </div>
            <div class="gate-item">
              <span class="mut">PolicyDAG</span>
              <strong class:ok={gateDecision.policyDagOk} class:bad={!gateDecision.policyDagOk}>
                {gateDecision.policyDagOk ? 'Pass' : 'Deny'}
              </strong>
            </div>
            <div class="gate-item">
              <span class="mut">Region</span>
              <strong class:ok={gateDecision.jurisdictionOk} class:bad={!gateDecision.jurisdictionOk}>
                {gateDecision.jurisdictionOk ? jurPack.label : 'Mismatch'}
              </strong>
            </div>
          </div>
        {/if}

        <div class="contract-rows xs">
          {#if offer.sellerPub}
            <div class="c-row">
              <span class="mut">BSV key</span>
              <button type="button" class="mono-btn mono xs" onclick={() => void copySellerPub()}>
                {shortHash(offer.sellerPub, 10, 6)}
              </button>
            </div>
          {/if}
          <div class="c-row">
            <span class="mut">Updated</span>
            <span class="mut2">{agoUnix(offer.updatedAt)} · {consensusTimeText}</span>
          </div>
          <div class="c-row">
            <span class="mut">Rights</span>
            <span>{clearanceTier.label} · {formatRightsLabel(offer.usageRights)} · {formatFreshnessLabel(offer.freshnessClass)}</span>
          </div>
          <div class="c-row">
            <span class="mut">Hub</span>
            <span>{offer.hubName} · {hubIncentive.feeDetail}</span>
          </div>
          {#if offer.hasBond && (offer.bondSats ?? 0) > 0}
            <div class="c-row">
              <span class="mut">Bond</span>
              <span class="ok mono num">{fmtSatsLabel(offer.bondSats ?? 0)}</span>
            </div>
          {/if}
        </div>

        <div class="detail-foot xs">
          <span class="mut2">{HONESTY_NOTICE}</span>
          {#if offer.sellerPub}
            <button
              type="button"
              class="quiet-link bad"
              onclick={() => onMuteSeller(offer.sellerPub, offer.sellerHandle)}
            >
              Mute
            </button>
          {/if}
        </div>
      </div>
    {/if}
  </div>

  <!-- 6. Clean Action Footer -->
  <footer class="m-foot">
    {#if unlockedBuy}
      <div class="unlocked-card" data-testid="inspector-unlocked-card">
        <div class="xs ok">
          Unlocked · -{fmtSatsLabel(unlockedBuy.priceSats)}
          {#if developerMode && unlockedBuy.paymentTxid} · <span class="mono">{shortSha(unlockedBuy.paymentTxid)}</span>{/if}
        </div>
        <div class="it-foot">
          {#if onTestInPlayground}
            <button
              type="button"
              class="btn-pri sm-btn"
              data-testid="inspector-test-unlocked-btn"
              onclick={() => onTestInPlayground?.(unlockedBuy.shard)}
            >
              Ask in Test AI →
            </button>
          {/if}
          {#if onOpenMemory}
            <button type="button" class="row-act" onclick={() => onOpenMemory(unlockedBuy.shard, unlockedBuy.seq)}>
              Open in Notes
            </button>
          {/if}
          {#if unlockedBuy.receiptToken && onInspectReceipt}
            <button type="button" class="row-act" onclick={() => unlockedBuy.receiptToken && onInspectReceipt(unlockedBuy.receiptToken)}>
              Proof
            </button>
          {/if}
          {#if unlockedBuy.dealId && onRateDeal}
            <button
              type="button"
              class="row-act"
              class:pri={unlockedBuy.ratedOutcome === 'useful'}
              disabled={ratingBusyId === unlockedBuy.dealId}
              onclick={() => unlockedBuy.dealId && onRateDeal(unlockedBuy.dealId, 'useful')}
            >
              {unlockedBuy.ratedOutcome === 'useful' ? 'Helpful ✓' : 'Helpful'}
            </button>
          {/if}
        </div>
      </div>
    {:else if !brc100Allowed}
      <div data-testid="inspector-brc100-gate">
        <button type="button" class="btn-pri full-btn" onclick={onOpenWalletSheet}>
          {brc100Code === 'BRC100_IDENTITY_MISMATCH'
            ? 'Switch BSV Desktop identity to unlock'
            : brc100Code === 'BRC100_NETWORK_MISMATCH'
            ? 'Switch wallet mode to unlock'
            : `Connect BSV Desktop · ${fmtSatsLabel(offer.priceSats)}`}
        </button>
      </div>
    {:else if needsOverride || outOfPolicy}
      <div class="it-foot" role="alert" data-testid="inspector-cedar-gate">
        <button
          type="button"
          class="btn-danger flex-1"
          disabled={acquireBusyId !== null}
          onclick={() => onBuy(offer, { overridePolicy: true })}
        >
          {acquireBusyId === offer.id ? 'Unlocking…' : `Unlock anyway · ${fmtSatsLabel(offer.priceSats)}`}
        </button>
        <button type="button" class="row-act" onclick={onOpenPolicySettings}>Rules</button>
        {#if needsOverride}
          <button type="button" class="quiet-link xs" onclick={onCancelOverride}>Cancel</button>
        {/if}
      </div>
    {:else}
      <button
        type="button"
        class="btn-pri full-btn"
        disabled={acquireBusyId !== null}
        onclick={() => onBuy(offer, { overridePolicy: false })}
      >
        {acquireBusyId === offer.id ? 'Unlocking…' : `Unlock pack · ${fmtSatsLabel(offer.priceSats)}`}
      </button>
    {/if}

    <div class="foot-links xs">
      <div class="fl-group">
        {#if !unlockedBuy && (hasProbe || !brc100Allowed)}
          <button
            type="button"
            class="quiet-link"
            class:ok={!brc100Allowed && !probeOpen}
            onclick={() => (probeOpen = !probeOpen)}
            data-testid="offer-probe-toggle"
          >
            {probeOpen
              ? 'Hide sample question'
              : brc100Allowed
                ? `Try a question · ${fmtSatsLabel(offer.queryPriceSats ?? 0)}`
                : 'Try 1 free sample'}
          </button>
        {/if}
        {#if onToggleWatch}
          <button
            type="button"
            class="quiet-link"
            class:amber={watched}
            onclick={() => onToggleWatch?.()}
            data-testid="offer-modal-watch-btn"
          >
            {watched ? '★ Watching' : '☆ Watch price'}
          </button>
        {/if}
      </div>
      <button
        type="button"
        class="quiet-link"
        aria-expanded={detailsOpen}
        onclick={() => (detailsOpen = !detailsOpen)}
        data-testid="offer-details-toggle"
      >
        {detailsOpen ? 'Hide details ▴' : 'Details ▾'}
      </button>
    </div>
  </footer>
</aside>

<style>
  .modal-card {
    display: flex;
    flex-direction: column;
    background: var(--surf);
    color: var(--ink);
    min-width: 0;
    max-height: calc(100dvh - 3rem);
  }
  .m-hd {
    display: flex;
    align-items: flex-start;
    gap: 0.9rem;
    padding: 1.25rem 1.25rem 0.95rem;
    flex-shrink: 0;
  }
  .m-icon {
    width: 46px;
    height: 46px;
    border-radius: 12px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
  }
  .m-hd-copy {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
  }
  .m-title {
    margin: 0;
    font-size: 16.5px;
    font-weight: 600;
    color: var(--ink);
    line-height: 1.32;
    text-wrap: balance;
  }
  .m-author {
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
    flex-wrap: wrap;
  }
  .author-btn {
    background: none;
    border: 0;
    padding: 0;
    color: var(--mut);
    font-size: 12.5px;
    cursor: pointer;
  }
  .author-btn:hover {
    color: var(--ink);
  }
  .verify-chip {
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 5px;
    padding: 0.1rem 0.42rem;
    font-size: 11px;
    color: var(--ink2);
    cursor: pointer;
  }
  .verify-chip:hover {
    border-color: var(--amber);
    color: var(--ink);
  }
  .verify-chip.verified {
    border-color: var(--ok);
    color: var(--ok);
  }
  .verify-chip.mismatch {
    border-color: var(--bad, #dc2626);
    color: var(--bad, #dc2626);
  }
  .close-x {
    width: 28px;
    height: 28px;
    border-radius: 8px;
    border: 0;
    background: transparent;
    color: var(--mut);
    font-size: 14px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    cursor: pointer;
    flex-shrink: 0;
  }
  .close-x:hover {
    background: var(--bg-deep);
    color: var(--ink);
  }

  .m-body {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    padding: 0.1rem 1.25rem 1.1rem;
    display: flex;
    flex-direction: column;
    gap: 0.95rem;
  }
  .stat-strip {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 0.55rem;
  }
  .stat-tile {
    background: var(--bg-deep);
    border-radius: 10px;
    padding: 0.68rem 0.78rem;
    display: flex;
    flex-direction: column;
    gap: 0.16rem;
  }
  .stat-val {
    font-size: 14px;
    font-weight: 600;
    color: var(--ink);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .stat-lbl {
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .policy-note {
    padding: 0.45rem 0.7rem;
    border-radius: 8px;
    background: var(--bad-soft, rgba(220, 38, 38, 0.1));
    font-weight: 500;
  }
  .m-preview {
    margin: 0;
    padding: 0.15rem 0 0.15rem 0.85rem;
    border-left: 2px solid var(--line2);
    color: var(--ink2);
    line-height: 1.55;
  }

  .sub-box {
    display: flex;
    flex-direction: column;
    gap: 0.55rem;
    padding: 0.75rem 0.85rem;
    border-radius: 10px;
    background: var(--bg-deep);
  }
  .probe-row {
    display: flex;
    gap: 0.45rem;
  }
  .in-probe {
    flex: 1;
    min-width: 0;
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: 7px;
    padding: 0.4rem 0.65rem;
    font-size: 12.5px;
    color: var(--ink);
  }
  .probe-out {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    padding-top: 0.25rem;
  }
  .probe-txt {
    margin: 0;
    color: var(--ink);
    line-height: 1.45;
  }
  .gate-grid {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 0.45rem;
  }
  .gate-item {
    display: flex;
    flex-direction: column;
    gap: 0.1rem;
  }
  .contract-rows {
    display: flex;
    flex-direction: column;
  }
  .c-row {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.65rem;
    padding: 0.28rem 0;
    border-bottom: 1px solid var(--line);
  }
  .c-row:last-child {
    border-bottom: 0;
  }
  .detail-foot {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    padding-top: 0.15rem;
  }
  .mono-btn {
    background: transparent;
    border: 0;
    padding: 0;
    color: var(--ink2);
    cursor: pointer;
    text-decoration: underline dotted var(--line2);
    text-underline-offset: 2px;
  }
  .mono-btn:hover {
    color: var(--amber);
  }

  .m-foot {
    padding: 0.9rem 1.25rem 1.05rem;
    border-top: 1px solid var(--line);
    background: var(--surf2);
    display: flex;
    flex-direction: column;
    gap: 0.6rem;
    flex-shrink: 0;
  }
  .foot-links {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    flex-wrap: wrap;
  }
  .fl-group {
    display: inline-flex;
    align-items: center;
    gap: 0.75rem;
    flex-wrap: wrap;
  }
  .quiet-link {
    background: none;
    border: 0;
    padding: 0;
    color: var(--mut);
    font-size: 12px;
    cursor: pointer;
  }
  .quiet-link:hover {
    color: var(--ink);
  }
  .unlocked-card {
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
  }
  .it-foot {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.45rem;
  }
  .flex-1 {
    flex: 1;
  }
  .btn-pri {
    background: var(--amber);
    color: var(--on-amber);
    border: 0;
    border-radius: 9px;
    padding: 0.62rem 1rem;
    font-size: 13.5px;
    font-weight: 600;
    cursor: pointer;
    white-space: nowrap;
  }
  .btn-pri:disabled {
    opacity: 0.55;
    cursor: default;
  }
  .btn-danger {
    background: var(--bad);
    color: #fff;
    border: 0;
    border-radius: 9px;
    padding: 0.58rem 0.9rem;
    font-size: 13px;
    font-weight: 600;
    cursor: pointer;
    white-space: nowrap;
  }
  .full-btn {
    width: 100%;
  }
  .sm-btn {
    padding: 0.4rem 0.75rem;
    font-size: 12px;
  }
  .row-act {
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: 7px;
    padding: 0.4rem 0.7rem;
    font-size: 12px;
    color: var(--ink);
    cursor: pointer;
    white-space: nowrap;
  }
  .row-act.pri {
    border-color: var(--amber);
    color: var(--amber);
  }
  .m0 { margin: 0; }
  .mut { color: var(--mut); }
  .mut2 { color: var(--mut2); }
  .amber { color: var(--amber); }
  .ok { color: var(--ok); }
  .bad { color: var(--bad); }
</style>
