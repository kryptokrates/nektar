<script lang="ts">
  import { slide } from 'svelte/transition'
  import { accordionSlide } from '../lib/motion'
  import type { HubCatalogEntry, NetworkOffer } from '../lib/types'
  import {
    buildOfferMarketSignal,
    pointsToAreaPath,
    pointsToSmoothPath,
    pointsToSvgCoords,
    type WatchlistMap
  } from '../lib/storePulse'
  import { describeHubIncentive } from '../lib/storefront'
  import { fmtSatsLabel, SATS_TOOLTIP } from '../lib/copy'

  interface Props {
    offers: NetworkOffer[]
    hubByUrl: Map<string, HubCatalogEntry>
    matchesOffer: (offerId: string) => boolean
    reasonsByOfferId: Map<string, string[]>
    watchlist: WatchlistMap
    acquireBusyId: string | null
    brc100Allowed: boolean
    onToggleWatch: (offer: NetworkOffer) => void
    onSetTargetPrice: (offer: NetworkOffer, targetSats: number | null) => void
    onBuy: (offer: NetworkOffer, opts: { overridePolicy: boolean }) => void
    onOpenModal: (offerId: string) => void
    onOpenWalletSheet: () => void
  }

  let {
    offers,
    hubByUrl,
    matchesOffer,
    reasonsByOfferId,
    watchlist,
    acquireBusyId,
    brc100Allowed,
    onToggleWatch,
    onSetTargetPrice,
    onBuy,
    onOpenModal,
    onOpenWalletSheet
  }: Props = $props()

  let expandedId = $state<string | null>(null)
  let scrubIdx = $state<number | null>(null)
  let targetDraft = $state('')

  function domainColor(domain: string): string {
    const d = (domain || '').toLowerCase()
    if (d.includes('postgres') || d.includes('sql') || d.includes('data')) return '#3b82f6'
    if (d.includes('compliance') || d.includes('audit') || d.includes('legal')) return '#16a34a'
    if (d.includes('security') || d.includes('sec')) return '#8b5cf6'
    return '#d97706'
  }

  function shortHandle(handle: string): string {
    const clean = (handle || '').trim()
    if (!clean) return '@seller'
    const at = clean.indexOf('@')
    return at > 0 ? `@${clean.slice(0, at)}` : clean
  }

  function shortHubFee(offer: NetworkOffer): string {
    const hub = hubByUrl.get(offer.hubUrl)
    if (!hub) return '0%'
    const inc = describeHubIncentive(hub)
    if (inc.modelLabel === 'TermsRoute relay') {
      const m = inc.feeDetail.match(/(\d+(?:\.\d+)?%)/)
      return m ? m[1] : '2%'
    }
    return '0%'
  }

  function toggleRow(offer: NetworkOffer) {
    if (expandedId === offer.id) {
      expandedId = null
      scrubIdx = null
      return
    }
    expandedId = offer.id
    scrubIdx = null
    const existing = watchlist[offer.id]
    targetDraft = String(existing?.targetPriceSats ?? Math.max(10, Math.round(offer.priceSats * 0.85)))
  }

  function handleChartMove(e: PointerEvent, total: number) {
    const el = e.currentTarget as SVGSVGElement
    const rect = el.getBoundingClientRect()
    if (rect.width <= 0 || total <= 1) return
    const rel = Math.max(0, Math.min(1, (e.clientX - rect.left) / rect.width))
    scrubIdx = Math.round(rel * (total - 1))
  }
</script>

<div class="detail-table" role="list" aria-label="Detailed Store listings" data-testid="store-detailed-list">
  <div class="dt-head xs mut2" aria-hidden="true">
    <span>Pack</span>
    <span class="c-spark">7D trend</span>
    <span class="c-num">Price</span>
    <span class="c-num c-hide-sm">Probe</span>
    <span class="c-num c-hide-sm">Hub fee</span>
    <span class="c-act"></span>
  </div>

  {#each offers as offer (offer.id)}
    {@const sig = buildOfferMarketSignal(offer)}
    {@const isMatch = matchesOffer(offer.id)}
    {@const isOpen = expandedId === offer.id}
    {@const watched = Boolean(watchlist[offer.id])}
    {@const sparkLine = pointsToSmoothPath(sig.points, 68, 22, 2, 3)}
    {@const stroke = sig.trend === 'down' ? 'var(--amber)' : 'var(--ok)'}
    <div class="dt-item" class:open={isOpen} class:outside={!isMatch} role="listitem" data-testid={`detailed-row-${offer.id}`}>
      <div class="dt-row">
        <button
          type="button"
          class="dt-main"
          aria-expanded={isOpen}
          onclick={() => toggleRow(offer)}
        >
          <span class="dt-pack">
            <span class="d-dot" style={`background:${domainColor(offer.domain)}`} aria-hidden="true"></span>
            <span class="dt-pack-text">
              <strong class="dt-title">{offer.title}</strong>
              <span class="dt-sub xs mut">
                {shortHandle(offer.sellerHandle)} · {offer.records} notes · {sig.warmthLabel}
              </span>
            </span>
          </span>

          <span class="c-spark">
            <svg viewBox="0 0 68 22" width="68" height="22" aria-hidden="true">
              <path d={sparkLine} fill="none" stroke={stroke} stroke-width="1.7" stroke-linecap="round" />
            </svg>
            <span class="mono num xs" class:ok={sig.trend === 'up'} class:amber={sig.trend === 'down'} class:mut={sig.trend === 'flat'}>
              {sig.deltaPct > 0 ? `+${sig.deltaPct}%` : sig.deltaPct < 0 ? `${sig.deltaPct}%` : '0%'}
            </span>
          </span>

          <span class="c-num mono num dt-price" class:bad={!isMatch} title={SATS_TOOLTIP}>
            {fmtSatsLabel(offer.priceSats)}
          </span>

          <span class="c-num c-hide-sm mono num xs mut">
            {offer.queryPriceSats ? `${offer.queryPriceSats} sats` : '—'}
          </span>

          <span class="c-num c-hide-sm mono num xs mut">
            {shortHubFee(offer)}
          </span>
        </button>

        <div class="c-act">
          <button
            type="button"
            class="star-btn"
            class:on={watched}
            aria-label={watched ? `Remove ${offer.title} from watchlist` : `Watch ${offer.title}`}
            title={watched ? 'Watching · click to remove' : 'Watch for price drops'}
            onclick={() => onToggleWatch(offer)}
            data-testid={`detailed-watch-${offer.id}`}
          >
            {watched ? '★' : '☆'}
          </button>
          <button
            type="button"
            class="chev-btn xs"
            aria-label={isOpen ? 'Collapse details' : 'Expand details'}
            onclick={() => toggleRow(offer)}
          >
            {isOpen ? '▴' : '▾'}
          </button>
        </div>
      </div>

      {#if isOpen}
        {@const bigCoords = pointsToSvgCoords(sig.points, 360, 62, 6, 8)}
        {@const bigLine = pointsToSmoothPath(sig.points, 360, 62, 6, 8)}
        {@const bigArea = pointsToAreaPath(sig.points, 360, 62, 6, 8)}
        {@const pt = scrubIdx !== null && bigCoords[scrubIdx] ? bigCoords[scrubIdx] : bigCoords[bigCoords.length - 1]}
        {@const reasons = reasonsByOfferId.get(offer.id) ?? []}
        <div class="dt-drawer" transition:slide={accordionSlide(200)} data-testid={`detailed-drawer-${offer.id}`}>
          <div class="dd-chart-col">
            <div class="dd-chart-hd xs">
              <span class="mut">7-day price &amp; demand</span>
              {#if pt}
                <span class="mono num ink">
                  {pt.point.label}: <strong>{pt.point.value} sats</strong> · {pt.point.volume} unlocks
                </span>
              {/if}
            </div>
            <svg
              viewBox="0 0 360 62"
              class="dd-svg"
              role="img"
              aria-label={`7-day price trend for ${offer.title}`}
              onpointermove={(e) => handleChartMove(e, bigCoords.length)}
              onpointerleave={() => (scrubIdx = null)}
            >
              <defs>
                <linearGradient id={`ddg-${offer.id}`} x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0%" stop-color={stroke} stop-opacity="0.22" />
                  <stop offset="100%" stop-color={stroke} stop-opacity="0.01" />
                </linearGradient>
              </defs>
              <path d={bigArea} fill={`url(#ddg-${offer.id})`} />
              <path d={bigLine} fill="none" stroke={stroke} stroke-width="2" stroke-linecap="round" />
              {#if pt}
                <circle cx={pt.x} cy={pt.y} r="3.4" fill={stroke} stroke="var(--surf)" stroke-width="1.5" />
              {/if}
            </svg>
          </div>

          <div class="dd-info-col">
            {#if offer.previewSample || offer.summary}
              <p class="dd-quote">“{offer.previewSample || offer.summary}”</p>
            {/if}

            <div class="dd-meta xs mut">
              <span class="ok">Trust {sig.trustScore}%</span>
              <span>·</span>
              <span>{offer.sealed ? 'Locked on BSV' : 'Local draft'}</span>
              <span>·</span>
              <span>{offer.hubName}</span>
              {#if reasons.length > 0}
                <span>·</span>
                <span class="bad">{reasons[0]}</span>
              {/if}
            </div>

            <div class="dd-actions">
              <form
                class="alert-form"
                onsubmit={(e) => {
                  e.preventDefault()
                  const v = parseInt(targetDraft, 10)
                  onSetTargetPrice(offer, Number.isFinite(v) && v > 0 ? v : null)
                }}
              >
                <label class="xs mut" for={`alert-${offer.id}`}>Ping ≤</label>
                <input
                  id={`alert-${offer.id}`}
                  type="number"
                  min="10"
                  step="5"
                  class="in-alert mono num xs"
                  bind:value={targetDraft}
                />
                <button type="submit" class="btn-ghost xs">Set alert</button>
              </form>

              <div class="dd-cta-group">
                <button type="button" class="btn-ghost xs" onclick={() => onOpenModal(offer.id)}>
                  Full details →
                </button>
                {#if brc100Allowed}
                  <button
                    type="button"
                    class="btn-pri xs"
                    disabled={acquireBusyId === offer.id}
                    onclick={() => onBuy(offer, { overridePolicy: !isMatch })}
                  >
                    {acquireBusyId === offer.id ? 'Unlocking…' : `Unlock · ${fmtSatsLabel(offer.priceSats)}`}
                  </button>
                {:else}
                  <button type="button" class="btn-pri xs" onclick={onOpenWalletSheet}>
                    Connect BSV · {fmtSatsLabel(offer.priceSats)}
                  </button>
                {/if}
              </div>
            </div>
          </div>
        </div>
      {/if}
    </div>
  {/each}
</div>

<style>
  .detail-table {
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: var(--radius-lg);
    overflow: hidden;
  }
  .dt-head {
    display: grid;
    grid-template-columns: minmax(0, 1.8fr) 120px 84px 72px 66px 64px;
    align-items: center;
    gap: 0.65rem;
    padding: 0.5rem 0.9rem;
    border-bottom: 1px solid var(--line);
    font-weight: 600;
  }
  .dt-item {
    border-bottom: 1px solid var(--line);
  }
  .dt-item:last-child {
    border-bottom: 0;
  }
  .dt-item.open {
    background: var(--bg-deep);
  }
  .dt-row {
    display: grid;
    grid-template-columns: minmax(0, 1fr) 64px;
    align-items: center;
    padding-right: 0.6rem;
    transition: background-color 120ms var(--ease);
  }
  .dt-row:hover,
  .dt-item.open .dt-row {
    background: var(--surf2);
  }
  .dt-main {
    display: grid;
    grid-template-columns: minmax(0, 1.8fr) 120px 84px 72px 66px;
    align-items: center;
    gap: 0.65rem;
    background: transparent;
    border: 0;
    padding: 0.68rem 0.55rem 0.68rem 0.9rem;
    color: var(--ink);
    font: inherit;
    text-align: left;
    cursor: pointer;
    min-width: 0;
  }
  .dt-pack {
    display: flex;
    align-items: flex-start;
    gap: 0.55rem;
    min-width: 0;
  }
  .d-dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    margin-top: 6px;
    flex-shrink: 0;
  }
  .dt-pack-text {
    display: flex;
    flex-direction: column;
    gap: 0.12rem;
    min-width: 0;
  }
  .dt-title {
    font-size: 13.5px;
    font-weight: 600;
    color: var(--ink);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .dt-sub {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .c-spark {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
  }
  .c-num {
    text-align: right;
    white-space: nowrap;
  }
  .dt-price {
    font-size: 13px;
    font-weight: 600;
    color: var(--ink);
  }
  .c-act {
    display: inline-flex;
    align-items: center;
    justify-content: flex-end;
    gap: 0.2rem;
  }
  .star-btn,
  .chev-btn {
    background: transparent;
    border: 0;
    border-radius: 6px;
    padding: 0.25rem 0.35rem;
    color: var(--mut);
    font: inherit;
    font-size: 14px;
    cursor: pointer;
  }
  .star-btn:hover,
  .chev-btn:hover {
    color: var(--ink);
    background: var(--surf2);
  }
  .star-btn.on {
    color: var(--amber);
    animation: detail-star-pop 240ms cubic-bezier(0.22, 1, 0.36, 1);
  }
  @keyframes detail-star-pop {
    0% { transform: scale(0.75); }
    55% { transform: scale(1.28); }
    100% { transform: scale(1); }
  }
  @media (prefers-reduced-motion: reduce) {
    .star-btn.on {
      animation: none;
    }
  }
  .dt-drawer {
    display: grid;
    grid-template-columns: minmax(210px, 0.9fr) minmax(0, 1.35fr);
    gap: 1rem;
    padding: 0.75rem 0.95rem 0.9rem;
    border-top: 1px solid var(--line);
  }
  .dd-chart-col {
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 9px;
    padding: 0.55rem 0.68rem;
  }
  .dd-chart-hd {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.5rem;
    flex-wrap: wrap;
  }
  .dd-svg {
    width: 100%;
    height: 58px;
    display: block;
    cursor: crosshair;
  }
  .dd-info-col {
    display: flex;
    flex-direction: column;
    justify-content: space-between;
    gap: 0.5rem;
    min-width: 0;
  }
  .dd-quote {
    margin: 0;
    font-size: 12.5px;
    line-height: 1.48;
    color: var(--ink2);
  }
  .dd-meta {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    flex-wrap: wrap;
  }
  .dd-actions {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.6rem;
    flex-wrap: wrap;
  }
  .alert-form {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
  }
  .in-alert {
    width: 60px;
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: 6px;
    padding: 0.24rem 0.38rem;
    color: var(--ink);
    outline: none;
  }
  .in-alert:focus {
    border-color: var(--amber);
  }
  .dd-cta-group {
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
  }
  .btn-pri {
    background: var(--amber);
    color: var(--on-amber);
    border: 0;
    border-radius: 7px;
    padding: 0.34rem 0.72rem;
    font: inherit;
    font-weight: 600;
    cursor: pointer;
    white-space: nowrap;
  }
  .btn-pri:disabled {
    opacity: 0.5;
  }
  .btn-ghost {
    background: transparent;
    border: 1px solid var(--line2);
    border-radius: 7px;
    padding: 0.28rem 0.58rem;
    color: var(--ink2);
    font: inherit;
    cursor: pointer;
    white-space: nowrap;
  }
  .btn-ghost:hover {
    border-color: var(--amber);
    color: var(--amber);
  }
  .xs {
    font-size: 11.5px;
  }
  .ink {
    color: var(--ink);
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
  .num {
    font-variant-numeric: tabular-nums;
  }
  @media (max-width: 760px) {
    .dt-head,
    .dt-main {
      grid-template-columns: minmax(0, 1.5fr) 104px 76px;
    }
    .c-hide-sm {
      display: none;
    }
    .dt-drawer {
      grid-template-columns: 1fr;
    }
  }
</style>
