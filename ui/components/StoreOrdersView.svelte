<script lang="ts">
  import { slide } from 'svelte/transition'
  import type { DecisionChainEntry, State } from '../lib/types'
  import type { SparkPoint, StoreViewMode } from '../lib/storePulse'
  import { pointsToSmoothPath } from '../lib/storePulse'
  import { fmtSatsLabel, fmtSignedSatsLabel, formatHumanTimestamp, SATS_TOOLTIP } from '../lib/copy'
  import { formatFiatApprox } from '../lib/friendlyUx'
  import { agoUnix, prettyMemoryName, shortHash, shortSha } from '../lib/format'
  import { accordionSlide } from '../lib/motion'
  import { buildWocBlockUrl, buildWocTxUrl } from '../lib/proofChain'

  type DealItem = NonNullable<State['marketBook']>['myDeals'][number]
  type SummaryItem = NonNullable<State['marketBook']>['summary']

  interface Props {
    deals: DealItem[]
    summary?: SummaryItem
    marketDecisions: DecisionChainEntry[]
    network?: string
    viewMode: StoreViewMode
    showFiatHints?: boolean
    ratedDeals: Record<string, string>
    onViewModeChange: (next: StoreViewMode) => void
    onOpenMemory: (shard: string) => void
    onRateDeal: (dealId: string, verdict: 'useful') => void
    onInspectReceipt?: (token: string) => void
    onToast?: (msg: string, isErr?: boolean) => void
  }

  let {
    deals,
    summary,
    marketDecisions,
    network = '',
    viewMode,
    showFiatHints = true,
    ratedDeals,
    onViewModeChange,
    onOpenMemory,
    onRateDeal,
    onInspectReceipt,
    onToast
  }: Props = $props()

  let roleFilter = $state<'all' | 'seller' | 'buyer'>('all')
  let expandedId = $state<string | null>(null)

  const soldCount = $derived(deals.filter((d) => d.role === 'seller').length)
  const boughtCount = $derived(deals.filter((d) => d.role === 'buyer').length)

  const filteredDeals = $derived.by(() => {
    if (roleFilter === 'seller') return deals.filter((d) => d.role === 'seller')
    if (roleFilter === 'buyer') return deals.filter((d) => d.role === 'buyer')
    return deals
  })

  // Cumulative net sats sparkline for the Net KPI tile
  const netSparkPath = $derived.by(() => {
    if (deals.length === 0) return ''
    const ordered = [...deals].sort((a, b) => a.at - b.at)
    const pts: SparkPoint[] = [{ label: '0', value: 0, volume: 0 }]
    let acc = 0
    for (let i = 0; i < ordered.length; i++) {
      acc += ordered[i].deltaSats
      pts.push({ label: String(i + 1), value: acc, volume: 1 })
    }
    if (pts.length === 2) pts.push({ label: '2', value: acc, volume: 1 })
    return pointsToSmoothPath(pts, 64, 20, 2, 3)
  })

  function toggleExpand(id: string) {
    expandedId = expandedId === id ? null : id
  }

  async function copyText(val: string, label: string) {
    if (!val) return
    await navigator.clipboard.writeText(val).catch(() => {})
    onToast?.(`${label} copied`)
  }
</script>

<div class="ord-wrap" data-testid="orders-view-root">
  <!-- Enriched 4-Tile KPI Strip -->
  <div class="ord-kpis">
    <div class="ord-kpi">
      <div class="kpi-top">
        <span class="kpi-ico ok" aria-hidden="true">
          <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round">
            <line x1="7" y1="17" x2="17" y2="7" />
            <polyline points="7 7 17 7 17 17" />
          </svg>
        </span>
        <span class="xs mut">Earned</span>
        <span class="xs mut2 mono num kpi-count">{soldCount} {soldCount === 1 ? 'sale' : 'sales'}</span>
      </div>
      <div class="kpi-val-row">
        <strong class="ok mono num" title={SATS_TOOLTIP}>+{fmtSatsLabel(summary?.totalEarnedSats ?? 0)}</strong>
        {#if showFiatHints && (summary?.totalEarnedSats ?? 0) > 0}
          <span class="xs mut2 mono">{formatFiatApprox(summary?.totalEarnedSats ?? 0)}</span>
        {/if}
      </div>
    </div>

    <div class="ord-kpi">
      <div class="kpi-top">
        <span class="kpi-ico amber" aria-hidden="true">
          <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round">
            <line x1="17" y1="7" x2="7" y2="17" />
            <polyline points="17 17 7 17 7 7" />
          </svg>
        </span>
        <span class="xs mut">Spent</span>
        <span class="xs mut2 mono num kpi-count">{boughtCount} {boughtCount === 1 ? 'buy' : 'buys'}</span>
      </div>
      <div class="kpi-val-row">
        <strong class="ink mono num" title={SATS_TOOLTIP}>
          {(summary?.totalSpentSats ?? 0) > 0 ? '-' : ''}{fmtSatsLabel(summary?.totalSpentSats ?? 0)}
        </strong>
        {#if showFiatHints && (summary?.totalSpentSats ?? 0) > 0}
          <span class="xs mut2 mono">{formatFiatApprox(summary?.totalSpentSats ?? 0)}</span>
        {/if}
      </div>
    </div>

    <div class="ord-kpi">
      <div class="kpi-top">
        <span class="kpi-ico" aria-hidden="true">
          <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
            <polyline points="22 7 13.5 15.5 8.5 10.5 2 17" />
            <polyline points="16 7 22 7 22 13" />
          </svg>
        </span>
        <span class="xs mut">Net flow</span>
      </div>
      <div class="kpi-val-row">
        <strong
          class="mono num"
          class:ok={(summary?.netSats ?? 0) > 0}
          class:ink={(summary?.netSats ?? 0) <= 0}
          title={SATS_TOOLTIP}
        >
          {(summary?.netSats ?? 0) > 0 ? '+' : ''}{fmtSatsLabel(summary?.netSats ?? 0)}
        </strong>
        {#if netSparkPath}
          <svg viewBox="0 0 64 20" width="64" height="20" class="kpi-spark" aria-hidden="true">
            <path d={netSparkPath} fill="none" stroke={(summary?.netSats ?? 0) >= 0 ? 'var(--ok)' : 'var(--amber)'} stroke-width="1.8" stroke-linecap="round" />
          </svg>
        {/if}
      </div>
    </div>

    <div class="ord-kpi">
      <div class="kpi-top">
        <span class="kpi-ico ok" aria-hidden="true">
          <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
            <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />
            <path d="m9 12 2 2 4-4" />
          </svg>
        </span>
        <span class="xs mut">Settled</span>
        <span class="xs mut2 mono num kpi-count">{marketDecisions.length} {marketDecisions.length === 1 ? 'proof' : 'proofs'}</span>
      </div>
      <div class="kpi-val-row">
        <strong class="ink mono num">{deals.length}</strong>
        <span class="xs mut">{deals.length === 1 ? 'order' : 'orders'}</span>
      </div>
    </div>
  </div>

  <!-- Orders Toolbar: Role Filter Pills + Cards / Detailed Switcher -->
  <div class="ord-bar">
    <div class="ord-filters" role="group" aria-label="Filter orders">
      <button
        type="button"
        class="of-pill"
        class:on={roleFilter === 'all'}
        aria-pressed={roleFilter === 'all'}
        onclick={() => (roleFilter = 'all')}
      >
        All <span class="mono num">{deals.length}</span>
      </button>
      <button
        type="button"
        class="of-pill"
        class:on={roleFilter === 'seller'}
        aria-pressed={roleFilter === 'seller'}
        onclick={() => (roleFilter = 'seller')}
      >
        Sold <span class="mono num">{soldCount}</span>
      </button>
      <button
        type="button"
        class="of-pill"
        class:on={roleFilter === 'buyer'}
        aria-pressed={roleFilter === 'buyer'}
        onclick={() => (roleFilter = 'buyer')}
      >
        Bought <span class="mono num">{boughtCount}</span>
      </button>
    </div>

    <div class="view-seg" role="group" aria-label="Orders layout">
      <button
        type="button"
        class="seg-ico"
        class:on={viewMode === 'cards'}
        aria-pressed={viewMode === 'cards'}
        aria-label="Cards view"
        title="Cards view"
        data-testid="orders-view-cards"
        onclick={() => onViewModeChange('cards')}
      >
        <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <rect x="3" y="3" width="7" height="7" rx="1.2" />
          <rect x="14" y="3" width="7" height="7" rx="1.2" />
          <rect x="3" y="14" width="7" height="7" rx="1.2" />
          <rect x="14" y="14" width="7" height="7" rx="1.2" />
        </svg>
      </button>
      <button
        type="button"
        class="seg-ico"
        class:on={viewMode === 'detailed'}
        aria-pressed={viewMode === 'detailed'}
        aria-label="Detailed list view"
        title="Detailed list view"
        data-testid="orders-view-detailed"
        onclick={() => onViewModeChange('detailed')}
      >
        <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <line x1="8" y1="6" x2="21" y2="6" />
          <line x1="8" y1="12" x2="21" y2="12" />
          <line x1="8" y1="18" x2="21" y2="18" />
          <circle cx="4" cy="6" r="1" fill="currentColor" stroke="none" />
          <circle cx="4" cy="12" r="1" fill="currentColor" stroke="none" />
          <circle cx="4" cy="18" r="1" fill="currentColor" stroke="none" />
        </svg>
      </button>
    </div>
  </div>

  <!-- Orders Content: Cards (Kacheln) OR Expandable Detailed Table -->
  {#if filteredDeals.length === 0}
    <div class="ord-empty">
      <svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
        <path d="M6 2 3 6v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2V6l-3-4z" />
        <line x1="3" y1="6" x2="21" y2="6" />
        <path d="M16 10a4 4 0 0 1-8 0" />
      </svg>
      <span class="sm mut">
        {roleFilter === 'seller'
          ? 'No completed sales yet.'
          : roleFilter === 'buyer'
            ? 'No purchased packs yet.'
            : 'No orders yet.'}
      </span>
    </div>
  {:else if viewMode === 'cards'}
    <!-- CARDS VIEW (Kacheln) -->
    <div class="ord-grid" role="list" aria-label="Order cards" data-testid="orders-cards-grid">
      {#each filteredDeals as d (d.id)}
        {@const wocUrl = buildWocTxUrl(d.txid, network)}
        {@const isSeller = d.role === 'seller'}
        <article class="ord-card" role="listitem">
          <div class="oc-top">
            <div class="oc-id">
              <span class="dir-ico" class:ok={isSeller} class:amber={!isSeller} aria-hidden="true">
                {#if isSeller}
                  <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round">
                    <line x1="7" y1="17" x2="17" y2="7" />
                    <polyline points="7 7 17 7 17 17" />
                  </svg>
                {:else}
                  <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round">
                    <line x1="17" y1="7" x2="7" y2="17" />
                    <polyline points="17 17 7 17 7 7" />
                  </svg>
                {/if}
              </span>
              <div class="oc-title-wrap">
                <strong class="ink oc-title">{prettyMemoryName(d.shard)}</strong>
                <span class="xs mut">
                  {isSeller ? 'Sold' : 'Bought'} · {agoUnix(d.at)}
                </span>
              </div>
            </div>

            <div class="oc-price">
              <strong class="mono num" class:ok={d.deltaSats >= 0} class:ink={d.deltaSats < 0} title={SATS_TOOLTIP}>
                {fmtSignedSatsLabel(d.deltaSats)}
              </strong>
              {#if showFiatHints}
                <span class="xs mut2 mono">{formatFiatApprox(Math.abs(d.deltaSats || d.priceSats))}</span>
              {/if}
            </div>
          </div>

          <p class="oc-preview">
            {d.deliveredPreview || d.cause || 'Atomic BRC-29 + BRC-369 knowledge settlement'}
          </p>

          <div class="oc-chips">
            <span class="oc-chip ok">
              <svg viewBox="0 0 24 24" width="11" height="11" fill="none" stroke="currentColor" stroke-width="2.3" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <polyline points="20 6 9 17 4 12" />
              </svg>
              <span>Settled</span>
            </span>
            {#if wocUrl && d.txid}
              <a
                class="woc-chip mono"
                href={wocUrl}
                target="_blank"
                rel="noreferrer"
                data-testid="order-woc-tx"
                title={`View TX ${d.txid} on WhatsOnChain`}
              >
                <svg viewBox="0 0 24 24" width="11" height="11" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71" />
                  <path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71" />
                </svg>
                <span>{shortSha(d.txid)}</span>
              </a>
            {/if}
            {#if d.counterpartyPub}
              <span class="oc-chip mono" title={d.counterpartyPub}>
                <svg viewBox="0 0 24 24" width="11" height="11" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <path d="M20 21v-2a4 4 0 0 0-4-4H8a4 4 0 0 0-4 4v2" />
                  <circle cx="12" cy="7" r="4" />
                </svg>
                <span>{shortHash(d.counterpartyPub, 6, 4)}</span>
              </span>
            {/if}
          </div>

          <div class="oc-foot">
            <span class="xs mut2">{formatHumanTimestamp(d.at) || agoUnix(d.at)}</span>
            <div class="oc-acts">
              {#if d.canRate && !ratedDeals[d.id]}
                <button
                  type="button"
                  class="oc-btn"
                  title="Mark pack helpful"
                  onclick={() => onRateDeal(d.id, 'useful')}
                >
                  <svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                    <path d="M7 10v12" />
                    <path d="M15 5.88 14 10h5.83a2 2 0 0 1 1.92 2.56l-2.33 8A2 2 0 0 1 17.5 22H4a2 2 0 0 1-2-2v-8a2 2 0 0 1 2-2h2.76a2 2 0 0 0 1.79-1.11L12 2h0a3.13 3.13 0 0 1 3 3.88Z" />
                  </svg>
                  <span>Helpful</span>
                </button>
              {/if}
              <button
                type="button"
                class="oc-btn pri"
                onclick={() => onOpenMemory(d.shard)}
              >
                <svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" />
                  <polyline points="15 3 21 3 21 9" />
                  <line x1="10" y1="14" x2="21" y2="3" />
                </svg>
                <span>Open</span>
              </button>
            </div>
          </div>
        </article>
      {/each}
    </div>
  {:else}
    <!-- DETAILED VIEW (Structured Collapsible Rows) -->
    <div class="ord-table" role="list" aria-label="Detailed orders list" data-testid="orders-detailed-list">
      <div class="ot-head xs mut2" aria-hidden="true">
        <span>Pack</span>
        <span>Type</span>
        <span>Settlement TX</span>
        <span>When</span>
        <span class="r">Amount</span>
        <span class="r"></span>
      </div>

      {#each filteredDeals as d (d.id)}
        {@const open = expandedId === d.id}
        {@const wocUrl = buildWocTxUrl(d.txid, network)}
        {@const isSeller = d.role === 'seller'}
        <div class="ot-item" class:open role="listitem">
          <div class="ot-row">
            <button
              type="button"
              class="ot-expand"
              aria-expanded={open}
              onclick={() => toggleExpand(d.id)}
              data-testid={`order-detail-row-${d.id}`}
            >
              <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" class="ot-chev" class:open aria-hidden="true">
                <polyline points="9 18 15 12 9 6" />
              </svg>
              <span class="ot-name ink">{prettyMemoryName(d.shard)}</span>
            </button>

            <span class="ot-type">
              <span class="dir-pill" class:ok={isSeller} class:amber={!isSeller}>
                {isSeller ? '↗ Sold' : '↙ Bought'}
              </span>
            </span>

            <span class="ot-tx">
              {#if wocUrl && d.txid}
                <a
                  class="woc-chip mono"
                  href={wocUrl}
                  target="_blank"
                  rel="noreferrer"
                  data-testid="order-woc-tx"
                  title={`View TX ${d.txid} on WhatsOnChain`}
                >
                  <svg viewBox="0 0 24 24" width="11" height="11" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                    <path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71" />
                    <path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71" />
                  </svg>
                  <span>{shortSha(d.txid)}</span>
                </a>
              {:else}
                <span class="xs mut2">—</span>
              {/if}
            </span>

            <span class="ot-when xs mut">{agoUnix(d.at)}</span>

            <span class="ot-amt r mono num" class:ok={d.deltaSats >= 0} class:ink={d.deltaSats < 0} title={SATS_TOOLTIP}>
              {fmtSignedSatsLabel(d.deltaSats)}
            </span>

            <div class="ot-acts">
              <button
                type="button"
                class="ico-open"
                aria-label={`Open ${prettyMemoryName(d.shard)}`}
                title={`Open ${prettyMemoryName(d.shard)}`}
                onclick={() => onOpenMemory(d.shard)}
              >
                <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" />
                  <polyline points="15 3 21 3 21 9" />
                  <line x1="10" y1="14" x2="21" y2="3" />
                </svg>
              </button>
            </div>
          </div>

          {#if open}
            <div class="ot-drawer" transition:slide={accordionSlide(160)} data-testid="order-detail-drawer">
              <div class="ot-drawer-grid">
                <div class="ot-d-block">
                  <span class="xs mut2">Summary</span>
                  <p class="ot-d-txt">
                    {d.deliveredPreview || d.cause || 'Atomic BRC-29 + BRC-369 knowledge settlement'}
                  </p>
                </div>
                <dl class="ot-kv mono xs">
                  <dt>Settled</dt>
                  <dd>{formatHumanTimestamp(d.at) || agoUnix(d.at)}</dd>
                  {#if d.cause}
                    <dt>Type</dt>
                    <dd>{d.cause}</dd>
                  {/if}
                  {#if d.counterpartyPub}
                    <dt>Counterparty</dt>
                    <dd>
                      <button
                        type="button"
                        class="copy-inline mono"
                        title="Copy counterparty key"
                        onclick={() => void copyText(d.counterpartyPub ?? '', 'Counterparty key')}
                      >
                        {shortHash(d.counterpartyPub, 12, 8)}
                      </button>
                    </dd>
                  {/if}
                  {#if d.txid}
                    <dt>BSV TX</dt>
                    <dd>
                      {#if wocUrl}
                        <a class="exp-link" href={wocUrl} target="_blank" rel="noreferrer">
                          {shortHash(d.txid, 14, 8)} ↗
                        </a>
                      {:else}
                        {shortHash(d.txid, 14, 8)}
                      {/if}
                    </dd>
                  {/if}
                </dl>
              </div>
              <div class="ot-d-acts">
                <button type="button" class="oc-btn pri" onclick={() => onOpenMemory(d.shard)}>
                  Open in Notes →
                </button>
                {#if d.canRate && !ratedDeals[d.id]}
                  <button type="button" class="oc-btn" onclick={() => onRateDeal(d.id, 'useful')}>
                    Helpful
                  </button>
                {/if}
              </div>
            </div>
          {/if}
        </div>
      {/each}
    </div>
  {/if}

  <!-- Settlement Proofs (Structured Section with WhatsOnChain Block Links) -->
  {#if marketDecisions.length > 0}
    <section class="proofs-sec" aria-label="Settlement proofs" data-testid="orders-settlement-proofs">
      <div class="ps-head">
        <span class="ps-title">
          <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" class="ok" aria-hidden="true">
            <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />
            <path d="m9 12 2 2 4-4" />
          </svg>
          <strong>Settlement proofs</strong>
          <span class="xs mut2 mono num">{marketDecisions.length}</span>
        </span>
      </div>

      <div class:ps-grid={viewMode === 'cards'} class:ps-list={viewMode === 'detailed'}>
        {#each marketDecisions as dec (dec.id)}
          {@const blockHref = buildWocBlockUrl(dec.blockHeight, network)}
          <div class="ps-card">
            <div class="ps-main">
              <strong class="ink sm">{dec.summary}</strong>
              <div class="ps-meta xs mut">
                {#if blockHref && dec.blockHeight}
                  <a
                    class="woc-chip mono"
                    href={blockHref}
                    target="_blank"
                    rel="noreferrer"
                    data-testid="order-proof-block-link"
                    title={`View Block #${dec.blockHeight.toLocaleString()} on WhatsOnChain`}
                  >
                    <svg viewBox="0 0 24 24" width="10" height="10" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                      <path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" />
                      <polyline points="15 3 21 3 21 9" />
                      <line x1="10" y1="14" x2="21" y2="3" />
                    </svg>
                    <span>#{dec.blockHeight.toLocaleString()}</span>
                  </a>
                {:else if dec.blockHeight}
                  <span class="mono">Block #{dec.blockHeight.toLocaleString()}</span>
                {/if}
                <span>· {agoUnix(dec.at)}</span>
              </div>
            </div>
            {#if dec.receiptToken && onInspectReceipt}
              <button
                type="button"
                class="oc-btn"
                onclick={() => dec.receiptToken && onInspectReceipt(dec.receiptToken)}
              >
                <svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                  <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />
                </svg>
                <span>Proof</span>
              </button>
            {/if}
          </div>
        {/each}
      </div>
    </section>
  {/if}
</div>

<style>
  .ord-wrap {
    display: flex;
    flex-direction: column;
    gap: 1.05rem;
    padding: 0.75rem 0 2rem;
  }

  /* 4-Tile KPI Strip */
  .ord-kpis {
    display: grid;
    grid-template-columns: repeat(4, minmax(0, 1fr));
    gap: 0.7rem;
  }
  .ord-kpi {
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 11px;
    padding: 0.78rem 0.92rem;
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
  }
  .kpi-top {
    display: flex;
    align-items: center;
    gap: 0.38rem;
  }
  .kpi-ico {
    width: 22px;
    height: 22px;
    border-radius: 6px;
    display: grid;
    place-items: center;
    background: var(--bg-deep);
    color: var(--mut);
    flex-shrink: 0;
  }
  .kpi-ico.ok {
    background: var(--ok-soft);
    color: var(--ok);
  }
  .kpi-ico.amber {
    background: var(--amber-soft);
    color: var(--amber);
  }
  .kpi-count {
    margin-left: auto;
  }
  .kpi-val-row {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.45rem;
  }
  .kpi-val-row strong {
    font-size: 17px;
    font-weight: 700;
    letter-spacing: -0.01em;
  }
  .kpi-spark {
    flex-shrink: 0;
    opacity: 0.9;
  }

  /* Filter & Layout Bar */
  .ord-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.65rem;
    flex-wrap: wrap;
  }
  .ord-filters {
    display: inline-flex;
    align-items: center;
    gap: 0.25rem;
  }
  .of-pill {
    display: inline-flex;
    align-items: center;
    gap: 0.32rem;
    padding: 0.28rem 0.65rem;
    border-radius: 8px;
    border: 1px solid transparent;
    background: transparent;
    color: var(--mut);
    font-size: 12.5px;
    font-weight: 500;
    cursor: pointer;
    transition: background-color 130ms var(--ease), color 130ms var(--ease), border-color 130ms var(--ease);
  }
  .of-pill:hover {
    background: var(--surf);
    color: var(--ink);
  }
  .of-pill.on {
    background: var(--surf);
    border-color: var(--line2);
    color: var(--ink);
    font-weight: 600;
  }
  .view-seg {
    display: inline-flex;
    align-items: center;
    padding: 2px;
    border-radius: 8px;
    background: var(--bg-deep);
    border: 1px solid var(--line);
  }
  .seg-ico {
    width: 28px;
    height: 26px;
    display: grid;
    place-items: center;
    border: 0;
    border-radius: 6px;
    background: transparent;
    color: var(--mut);
    cursor: pointer;
    transition: background-color 130ms var(--ease), color 130ms var(--ease);
  }
  .seg-ico:hover {
    color: var(--ink);
  }
  .seg-ico.on {
    background: var(--surf);
    color: var(--ink);
    box-shadow: 0 1px 2px rgba(0, 0, 0, 0.08);
  }

  .ord-empty {
    display: flex;
    flex-direction: column;
    align-items: center;
    gap: 0.5rem;
    padding: 2.5rem 1rem;
    background: var(--surf);
    border: 1px dashed var(--line2);
    border-radius: 12px;
    color: var(--mut);
  }

  /* CARDS VIEW (Kacheln) */
  .ord-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(300px, 1fr));
    gap: 0.85rem;
  }
  .ord-card {
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 12px;
    padding: 0.95rem 1.05rem;
    display: flex;
    flex-direction: column;
    gap: 0.7rem;
    transition: border-color 140ms var(--ease), transform 140ms var(--ease);
  }
  .ord-card:hover {
    border-color: var(--line2);
  }
  .oc-top {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 0.65rem;
  }
  .oc-id {
    display: flex;
    align-items: center;
    gap: 0.6rem;
    min-width: 0;
  }
  .dir-ico {
    width: 32px;
    height: 32px;
    border-radius: 9px;
    display: grid;
    place-items: center;
    flex-shrink: 0;
  }
  .dir-ico.ok {
    background: var(--ok-soft);
    color: var(--ok);
    border: 1px solid var(--ok-line);
  }
  .dir-ico.amber {
    background: var(--amber-soft);
    color: var(--amber);
    border: 1px solid var(--amber-line);
  }
  .oc-title-wrap {
    display: flex;
    flex-direction: column;
    gap: 0.08rem;
    min-width: 0;
  }
  .oc-title {
    font-size: 14px;
    font-weight: 600;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .oc-price {
    display: flex;
    flex-direction: column;
    align-items: flex-end;
    gap: 0.06rem;
    flex-shrink: 0;
  }
  .oc-price strong {
    font-size: 14.5px;
    font-weight: 700;
  }
  .oc-preview {
    margin: 0;
    font-size: 12.5px;
    line-height: 1.48;
    color: var(--ink2);
    display: -webkit-box;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }
  .oc-chips {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 0.38rem;
  }
  .oc-chip,
  .woc-chip {
    display: inline-flex;
    align-items: center;
    gap: 0.26rem;
    padding: 0.14rem 0.44rem;
    border-radius: 6px;
    border: 1px solid var(--line);
    background: var(--bg-deep);
    color: var(--mut);
    font-size: 11px;
    text-decoration: none;
    white-space: nowrap;
  }
  .oc-chip.ok {
    background: var(--ok-soft);
    border-color: var(--ok-line);
    color: var(--ok);
    font-weight: 600;
  }
  .woc-chip {
    color: var(--ink2);
    transition: border-color 130ms var(--ease), color 130ms var(--ease);
  }
  .woc-chip:hover {
    border-color: var(--amber);
    color: var(--amber);
  }
  .oc-foot {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    padding-top: 0.6rem;
    border-top: 1px solid var(--line);
    margin-top: auto;
  }
  .oc-acts {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
  }
  .oc-btn {
    display: inline-flex;
    align-items: center;
    gap: 0.28rem;
    padding: 0.26rem 0.58rem;
    border-radius: 7px;
    border: 1px solid var(--line2);
    background: transparent;
    color: var(--ink2);
    font-size: 12px;
    font-weight: 500;
    cursor: pointer;
    white-space: nowrap;
    transition: border-color 130ms var(--ease), color 130ms var(--ease), background-color 130ms var(--ease);
  }
  .oc-btn:hover {
    border-color: var(--amber);
    color: var(--ink);
  }
  .oc-btn.pri {
    background: var(--bg-deep);
    color: var(--ink);
  }

  /* DETAILED VIEW */
  .ord-table {
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 11px;
    overflow: hidden;
  }
  .ot-head,
  .ot-row {
    display: grid;
    grid-template-columns: minmax(160px, 1.8fr) 92px 118px 80px 104px 36px;
    gap: 0.65rem;
    align-items: center;
    padding: 0.58rem 0.9rem;
  }
  .ot-head {
    border-bottom: 1px solid var(--line);
    background: var(--bg-deep);
    font-weight: 500;
  }
  .ot-item + .ot-item {
    border-top: 1px solid var(--line);
  }
  .ot-row {
    padding-top: 0.68rem;
    padding-bottom: 0.68rem;
    transition: background-color 120ms var(--ease);
  }
  .ot-row:hover {
    background: var(--row-hover);
  }
  .ot-expand {
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
    background: none;
    border: 0;
    padding: 0;
    color: var(--ink);
    font-size: 13.5px;
    font-weight: 600;
    text-align: left;
    cursor: pointer;
    min-width: 0;
  }
  .ot-name {
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .ot-chev {
    color: var(--mut);
    flex-shrink: 0;
    transition: transform 160ms var(--ease);
  }
  .ot-chev.open {
    transform: rotate(90deg);
    color: var(--amber);
  }
  .dir-pill {
    display: inline-flex;
    align-items: center;
    padding: 0.08rem 0.42rem;
    border-radius: 999px;
    font-size: 11px;
    font-weight: 600;
    white-space: nowrap;
  }
  .dir-pill.ok {
    background: var(--ok-soft);
    color: var(--ok);
  }
  .dir-pill.amber {
    background: var(--amber-soft);
    color: var(--amber);
  }
  .ot-amt {
    font-size: 13px;
    font-weight: 600;
  }
  .r {
    text-align: right;
  }
  .ot-acts {
    display: flex;
    justify-content: flex-end;
  }
  .ico-open {
    width: 28px;
    height: 28px;
    display: grid;
    place-items: center;
    border-radius: 6px;
    border: 1px solid var(--line);
    background: transparent;
    color: var(--mut);
    cursor: pointer;
  }
  .ico-open:hover {
    border-color: var(--amber);
    color: var(--amber);
  }
  .ot-drawer {
    padding: 0.75rem 0.95rem 0.9rem 2.2rem;
    background: var(--bg-deep);
    border-top: 1px solid var(--line);
    display: flex;
    flex-direction: column;
    gap: 0.7rem;
  }
  .ot-drawer-grid {
    display: grid;
    grid-template-columns: minmax(0, 1.3fr) minmax(0, 1fr);
    gap: 0.9rem;
    align-items: start;
  }
  .ot-d-block {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
  }
  .ot-d-txt {
    margin: 0;
    font-size: 12.5px;
    line-height: 1.5;
    color: var(--ink2);
  }
  .ot-kv {
    margin: 0;
    display: grid;
    grid-template-columns: 92px minmax(0, 1fr);
    gap: 0.26rem 0.55rem;
  }
  .ot-kv dt {
    color: var(--mut2);
  }
  .ot-kv dd {
    margin: 0;
    color: var(--ink2);
    word-break: break-all;
  }
  .copy-inline {
    background: none;
    border: 0;
    padding: 0;
    color: var(--ink2);
    cursor: pointer;
    font-size: inherit;
  }
  .copy-inline:hover {
    color: var(--amber);
    text-decoration: underline;
  }
  .exp-link {
    color: var(--amber);
    text-decoration: none;
  }
  .exp-link:hover {
    text-decoration: underline;
  }
  .ot-d-acts {
    display: flex;
    align-items: center;
    gap: 0.45rem;
  }

  /* Settlement Proofs Section */
  .proofs-sec {
    display: flex;
    flex-direction: column;
    gap: 0.55rem;
    padding-top: 0.4rem;
  }
  .ps-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
  }
  .ps-title {
    display: inline-flex;
    align-items: center;
    gap: 0.42rem;
    font-size: 13px;
    color: var(--ink);
  }
  .ps-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(380px, 1fr));
    gap: 0.7rem;
  }
  .ps-list {
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
  }
  .ps-card {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    padding: 0.72rem 0.9rem;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 10px;
  }
  .ps-main {
    display: flex;
    flex-direction: column;
    gap: 0.22rem;
    min-width: 0;
  }
  .ps-meta {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    flex-wrap: wrap;
  }

  .ink { color: var(--ink); }
  .ink2 { color: var(--ink2); }
  .ok { color: var(--ok); }
  .amber { color: var(--amber); }
  .mut { color: var(--mut); }
  .mut2 { color: var(--mut2); }
  .sm { font-size: var(--text-sm); }
  .xs { font-size: 11.5px; }

  @media (max-width: 900px) {
    .ord-kpis {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
    .ot-head {
      display: none;
    }
    .ot-row {
      grid-template-columns: minmax(0, 1fr) auto auto;
    }
    .ot-type,
    .ot-tx,
    .ot-when {
      display: none;
    }
    .ot-drawer-grid {
      grid-template-columns: 1fr;
    }
  }
</style>
