<script lang="ts">
  import { onDestroy } from 'svelte'
  import type { State } from '../lib/types'
  import {
    buildDemandByTopic,
    buildMarketPulseSeries,
    pointsToAreaPath,
    pointsToSmoothPath,
    pointsToSvgCoords,
    type PulseRange
  } from '../lib/storePulse'
  import { fmtSatsLabel, SATS_TOOLTIP } from '../lib/copy'
  import { interpolateNumber, prefersReducedMotion } from '../lib/motion'

  interface Props {
    s: State
    collapsed?: boolean
    onToggleCollapsed?: () => void
    onOpenWanted?: () => void
    flashPositive?: boolean
  }

  let {
    s,
    collapsed = false,
    onToggleCollapsed,
    onOpenWanted,
    flashPositive = false
  }: Props = $props()

  let range = $state<PulseRange>('30d')
  let scrubIdx = $state<number | null>(null)
  let chartEl = $state<SVGSVGElement | null>(null)

  const W = 440
  const H = 96

  const earnSeries = $derived(buildMarketPulseSeries(s, 'earnings', range))
  const demand = $derived(buildDemandByTopic(s))

  const coords = $derived(pointsToSvgCoords(earnSeries.points, W, H, 8, 12))
  const linePath = $derived(pointsToSmoothPath(earnSeries.points, W, H, 8, 12))
  const areaPath = $derived(pointsToAreaPath(earnSeries.points, W, H, 8, 12))
  const miniLinePath = $derived(pointsToSmoothPath(earnSeries.points, 72, 20, 2, 3))

  const activePoint = $derived(
    scrubIdx !== null && coords[scrubIdx] ? coords[scrubIdx] : coords[coords.length - 1] ?? null
  )
  const displayValue = $derived(activePoint ? activePoint.point.value : earnSeries.currentValue)

  let rolledValue = $state<number | null>(null)
  let currentRolledVal: number | null = null
  let rollRaf: number | null = null
  let lastTargetValue: number | null = null

  function cancelRoll() {
    if (rollRaf !== null && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(rollRaf)
    }
    rollRaf = null
  }

  $effect(() => {
    const target = displayValue
    const isScrubbing = scrubIdx !== null
    if (
      isScrubbing ||
      lastTargetValue === null ||
      lastTargetValue === target ||
      prefersReducedMotion() ||
      typeof requestAnimationFrame !== 'function'
    ) {
      cancelRoll()
      if (currentRolledVal !== target) {
        currentRolledVal = target
        rolledValue = target
      }
      lastTargetValue = target
      return
    }
    const startVal = currentRolledVal ?? lastTargetValue
    lastTargetValue = target
    cancelRoll()
    const durationMs = 240
    const startTs = performance.now()
    const tick = (now: number) => {
      const progress = Math.min(1, (now - startTs) / durationMs)
      const next = interpolateNumber(startVal, target, progress)
      currentRolledVal = next
      rolledValue = next
      if (progress < 1) {
        rollRaf = requestAnimationFrame(tick)
      } else {
        rollRaf = null
      }
    }
    rollRaf = requestAnimationFrame(tick)
  })

  onDestroy(() => cancelRoll())

  const shownValue = $derived(scrubIdx !== null ? displayValue : (rolledValue ?? displayValue))
  const displayHeadline = $derived(`+${shownValue.toLocaleString()} sats`)
  const maxTopicSats = $derived(
    demand.topics.reduce((m, t) => Math.max(m, t.totalSats), 1)
  )

  function onPointerMove(e: PointerEvent) {
    if (!chartEl || coords.length === 0) return
    const rect = chartEl.getBoundingClientRect()
    if (rect.width <= 0) return
    const relX = Math.max(0, Math.min(1, (e.clientX - rect.left) / rect.width))
    const idx = Math.round(relX * (coords.length - 1))
    scrubIdx = Math.max(0, Math.min(coords.length - 1, idx))
  }

  function clearScrub() {
    scrubIdx = null
  }
</script>

<section
  class="pulse-card"
  class:collapsed
  class:flash={flashPositive}
  aria-label="Store earnings and live demand"
  data-testid="store-pulse-chart"
>
  {#if collapsed}
    <div class="pulse-mini-row">
      <button
        type="button"
        class="pulse-mini-trigger"
        onclick={() => onToggleCollapsed?.()}
        data-testid="store-pulse-toggle"
        aria-expanded="false"
      >
        <span class="pulse-dot ok" aria-hidden="true"></span>
        <span class="pm-lbl">Earnings</span>
        <svg viewBox="0 0 72 20" width="72" height="20" class="mini-svg" aria-hidden="true">
          <path d={miniLinePath} fill="none" stroke="var(--ok)" stroke-width="1.8" stroke-linecap="round" />
        </svg>
        <strong class="mono num ink" title={SATS_TOOLTIP}>{earnSeries.headline}</strong>
        <span class="pm-sub xs mut">{earnSeries.subline}</span>
        <span class="mut2">·</span>
        <span class="xs amber mono num">{fmtSatsLabel(demand.totalSats)} open demand</span>
        <span class="pm-chev xs mut2" aria-hidden="true">
          <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">
            <path d="m4 6 4 4 4-4" />
          </svg>
        </span>
      </button>
    </div>
  {:else}
    <div class="pulse-split">
      <!-- LEFT CHART: Real Timestamped Earnings & Cashflow -->
      <div class="pulse-pane">
        <div class="pane-head">
          <div class="pane-title-col">
            <div class="pane-kicker xs mut">EARNINGS &amp; CASHFLOW</div>
            <div class="ph-num-row">
              <strong class="ph-val mono num ok" title={SATS_TOOLTIP} data-testid="store-pulse-value">
                {displayHeadline}
              </strong>
              {#if earnSeries.totalSpentSats > 0}
                <span class="xs mut mono num">
                  · -{earnSeries.totalSpentSats.toLocaleString()} spent ·
                  <span class:ok={earnSeries.netSats >= 0} class:bad={earnSeries.netSats < 0}>
                    {earnSeries.netSats >= 0 ? '+' : ''}{earnSeries.netSats.toLocaleString()} net
                  </span>
                </span>
              {/if}
            </div>
            <div class="pane-sub xs mut">
              {#if scrubIdx !== null && activePoint}
                <span data-testid="store-pulse-scrub-label">
                  {activePoint.point.label} · {activePoint.point.volume} {activePoint.point.volume === 1 ? 'sale' : 'sales'} in window
                </span>
              {:else}
                <span>
                  {earnSeries.subline}
                  {#if earnSeries.deltaSats > 0}
                    · <span class="ok mono num">+{earnSeries.deltaSats.toLocaleString()} sats in {range}</span>
                  {:else}
                    · <span class="mut2">0 new in {range}</span>
                  {/if}
                </span>
              {/if}
            </div>
          </div>

          <div class="pane-acts">
            <div class="seg" role="group" aria-label="Time range">
              {#each (['24h', '7d', '30d'] as const) as r (r)}
                <button
                  type="button"
                  class:on={range === r}
                  onclick={() => {
                    range = r
                    scrubIdx = null
                  }}
                  data-testid={`pulse-range-${r}`}
                >
                  {r.toUpperCase()}
                </button>
              {/each}
            </div>
          </div>
        </div>

        <div class="chart-wrap">
          <div
            class="chart-canvas"
            role="region"
            aria-label="Interactive earnings scrubber"
            onpointermove={onPointerMove}
            onpointerleave={clearScrub}
          >
            <svg
              bind:this={chartEl}
              viewBox={`0 0 ${W} ${H}`}
              preserveAspectRatio="none"
              class="pulse-svg"
              role="img"
              aria-label={`Real cumulative Store earnings over ${range}`}
            >
              <defs>
                <linearGradient id="pulse-grad-earnings" x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0%" stop-color="var(--ok)" stop-opacity="0.22" />
                  <stop offset="100%" stop-color="var(--ok)" stop-opacity="0.01" />
                </linearGradient>
              </defs>

              <line x1="0" y1="22" x2={W} y2="22" stroke="var(--line)" stroke-dasharray="2 4" vector-effect="non-scaling-stroke" />
              <line x1="0" y1="60" x2={W} y2="60" stroke="var(--line)" stroke-dasharray="2 4" vector-effect="non-scaling-stroke" />

              {#key range}
                <g class="chart-series-fade">
                  {#if areaPath}
                    <path d={areaPath} fill="url(#pulse-grad-earnings)" />
                  {/if}
                  {#if linePath}
                    <path
                      d={linePath}
                      fill="none"
                      stroke="var(--ok)"
                      stroke-width="2.1"
                      stroke-linecap="round"
                      stroke-linejoin="round"
                      vector-effect="non-scaling-stroke"
                    />
                  {/if}
                </g>
              {/key}
            </svg>

            {#if activePoint}
              {@const leftPct = (activePoint.x / W) * 100}
              {@const topPct = (activePoint.y / H) * 100}
              {#if scrubIdx !== null}
                <span class="scrub-rule" style={`left:${leftPct}%`} aria-hidden="true"></span>
              {/if}
              <span
                class="live-halo"
                class:breathing={scrubIdx === null}
                style={`left:${leftPct}%; top:${topPct}%; --dot-col:var(--ok)`}
                aria-hidden="true"
              ></span>
              <span
                class="live-dot"
                style={`left:${leftPct}%; top:${topPct}%; --dot-col:var(--ok)`}
                aria-hidden="true"
              ></span>
            {/if}
          </div>

          <div class="x-axis mono xs mut2" aria-hidden="true">
            {#each earnSeries.points as pt, i (pt.label + i)}
              <span class:active={scrubIdx === i}>{pt.label}</span>
            {/each}
          </div>
        </div>
      </div>

      <!-- RIGHT CHART: Real Live Demand by Topic (What buyers are paying for now) -->
      <div class="pulse-pane demand-pane">
        <div class="pane-head">
          <div class="pane-title-col">
            <div class="pane-kicker xs mut">OPEN DEMAND BY TOPIC</div>
            <div class="ph-num-row">
              <strong class="ph-val mono num amber" title={SATS_TOOLTIP} data-testid="store-demand-value">
                {fmtSatsLabel(demand.totalSats)}
              </strong>
              {#if demand.matchCount > 0}
                <span class="match-pill xs ok mono num">
                  ★ {demand.matchCount} {demand.matchCount === 1 ? 'matches' : 'match'} your notes
                </span>
              {/if}
            </div>
            <div class="pane-sub xs mut">
              {demand.bountyCount} live {demand.bountyCount === 1 ? 'bounty' : 'bounties'} · {demand.offerCount} {demand.offerCount === 1 ? 'pack' : 'packs'} across connected hubs
            </div>
          </div>

          <div class="pane-acts">
            {#if onOpenWanted && demand.bountyCount > 0}
              <button type="button" class="link-mini xs" onclick={onOpenWanted}>
                Wanted →
              </button>
            {/if}
            <button
              type="button"
              class="fold-btn"
              onclick={() => onToggleCollapsed?.()}
              data-testid="store-pulse-toggle"
              aria-expanded="true"
              aria-label="Collapse Store pulse charts"
              title="Collapse charts into compact bar"
            >
              <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d="m4 10 4-4 4 4" />
              </svg>
            </button>
          </div>
        </div>

        {#if demand.topics.length === 0}
          <div class="demand-empty xs mut">
            No live bounties or offers yet. Connect a hub or publish a notebook to start seeing real demand.
          </div>
        {:else}
          <div class="topic-bars" aria-label="Top topics by live satoshi demand" data-testid="store-demand-bars">
            {#each demand.topics as row (row.topic)}
              {@const pct = Math.max(6, Math.round((row.totalSats / maxTopicSats) * 100))}
              {@const isMatch = row.matchCount > 0}
              <button
                type="button"
                class="tb-row"
                onclick={() => onOpenWanted?.()}
                title={`${row.topic}: ${fmtSatsLabel(row.totalSats)} (${row.bountyCount} bounties, ${row.offerCount} packs)`}
              >
                <span class="tb-name xs" class:ok={isMatch}>
                  {#if isMatch}<span aria-hidden="true">★ </span>{/if}{row.topic}
                </span>
                <span class="tb-track" aria-hidden="true">
                  <span
                    class="tb-fill"
                    class:match={isMatch}
                    style={`width:${pct}%`}
                  ></span>
                </span>
                <span class="tb-meta xs mono num">
                  <strong class:ok={isMatch} class:ink={!isMatch}>{row.totalSats.toLocaleString()}s</strong>
                  <span class="mut2">
                    ({row.bountyCount > 0 ? `${row.bountyCount}w` : `${row.offerCount}p`})
                  </span>
                </span>
              </button>
            {/each}
          </div>
        {/if}
      </div>
    </div>
  {/if}
</section>

<style>
  .pulse-card {
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: var(--radius-lg);
    padding: 0.78rem 0.95rem 0.72rem;
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
    transition: border-color 220ms var(--ease), box-shadow 220ms var(--ease);
  }
  .pulse-card.collapsed {
    padding: 0.48rem 0.85rem;
  }
  .pulse-card.flash {
    border-color: var(--ok-line);
    box-shadow: 0 0 0 2px var(--ok-soft);
  }
  .pulse-split {
    display: grid;
    grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
    gap: 1.15rem;
    align-items: stretch;
  }
  .pulse-pane {
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
  }
  .demand-pane {
    border-left: 1px solid var(--line);
    padding-left: 1.15rem;
  }
  .pane-head {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 0.65rem;
  }
  .pane-title-col {
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 0.14rem;
  }
  .pane-kicker {
    letter-spacing: 0.06em;
    font-weight: 600;
    font-size: 10px;
  }
  .pane-sub {
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .pane-acts {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    flex-shrink: 0;
  }
  .pulse-mini-row {
    display: flex;
    align-items: center;
  }
  .pulse-mini-trigger {
    width: 100%;
    display: flex;
    align-items: center;
    gap: 0.58rem;
    background: transparent;
    border: 0;
    padding: 0.1rem 0;
    color: var(--ink);
    font: inherit;
    font-size: 12.5px;
    cursor: pointer;
    text-align: left;
  }
  .pulse-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--amber);
    flex-shrink: 0;
  }
  .pulse-dot.ok {
    background: var(--ok);
  }
  .pm-lbl {
    font-weight: 600;
    color: var(--ink);
  }
  .mini-svg {
    flex-shrink: 0;
    overflow: visible;
  }
  .pm-sub {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .pm-chev {
    margin-left: auto;
    display: inline-flex;
    align-items: center;
  }
  .ph-num-row {
    display: flex;
    align-items: baseline;
    gap: 0.45rem;
    flex-wrap: wrap;
  }
  .ph-val {
    font-size: 17px;
    font-weight: 700;
    letter-spacing: -0.02em;
    color: var(--ink);
  }
  .match-pill {
    padding: 0.1rem 0.42rem;
    border-radius: 999px;
    background: var(--ok-soft);
    border: 1px solid var(--ok-line);
    font-weight: 600;
  }
  .link-mini {
    background: transparent;
    border: 1px solid var(--line);
    border-radius: 7px;
    padding: 0.22rem 0.5rem;
    color: var(--amber);
    font: inherit;
    font-weight: 600;
    cursor: pointer;
  }
  .link-mini:hover {
    border-color: var(--amber);
  }
  .seg {
    display: inline-flex;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 2px;
    gap: 2px;
  }
  .seg button {
    border: 0;
    background: transparent;
    color: var(--mut);
    font: inherit;
    font-size: 11px;
    font-weight: 600;
    padding: 0.18rem 0.46rem;
    border-radius: 6px;
    cursor: pointer;
  }
  .seg button:hover {
    color: var(--ink);
  }
  .seg button.on {
    background: var(--surf);
    color: var(--ink);
    box-shadow: 0 1px 2px rgba(0, 0, 0, 0.18);
  }
  .fold-btn {
    width: 26px;
    height: 26px;
    border: 1px solid var(--line);
    border-radius: 7px;
    background: var(--bg-deep);
    color: var(--mut);
    display: inline-flex;
    align-items: center;
    justify-content: center;
    cursor: pointer;
  }
  .fold-btn:hover {
    color: var(--ink);
    border-color: var(--line2);
  }
  .chart-wrap {
    display: flex;
    flex-direction: column;
    gap: 0.22rem;
  }
  .chart-canvas {
    position: relative;
    height: 96px;
    width: 100%;
    cursor: crosshair;
  }
  .pulse-svg {
    display: block;
    width: 100%;
    height: 100%;
    overflow: visible;
  }
  .scrub-rule {
    position: absolute;
    top: 4px;
    bottom: 4px;
    width: 1px;
    background: var(--line2);
    pointer-events: none;
  }
  .live-halo,
  .live-dot {
    position: absolute;
    transform: translate(-50%, -50%);
    border-radius: 50%;
    pointer-events: none;
  }
  .live-halo {
    width: 14px;
    height: 14px;
    background: var(--dot-col, var(--ok));
    opacity: 0.2;
  }
  .live-halo.breathing {
    animation: pulseHalo 2.4s ease-in-out infinite;
  }
  .live-dot {
    width: 6px;
    height: 6px;
    background: var(--dot-col, var(--ok));
    box-shadow: 0 0 0 2px var(--surf);
  }
  @keyframes pulseHalo {
    0%, 100% {
      transform: translate(-50%, -50%) scale(0.95);
      opacity: 0.16;
    }
    50% {
      transform: translate(-50%, -50%) scale(1.35);
      opacity: 0.3;
    }
  }
  .x-axis {
    display: flex;
    justify-content: space-between;
    font-size: 10px;
    padding: 0 2px;
  }
  .x-axis span.active {
    color: var(--ink);
    font-weight: 600;
  }
  .topic-bars {
    display: flex;
    flex-direction: column;
    gap: 0.34rem;
    justify-content: center;
    flex: 1;
  }
  .tb-row {
    width: 100%;
    display: grid;
    grid-template-columns: minmax(76px, 118px) minmax(60px, 1fr) auto;
    align-items: center;
    gap: 0.6rem;
    padding: 0.22rem 0.35rem;
    border: 0;
    border-radius: 6px;
    background: transparent;
    color: var(--ink);
    font: inherit;
    text-align: left;
    cursor: pointer;
  }
  .tb-row:hover {
    background: var(--bg-deep);
  }
  .tb-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-weight: 500;
    color: var(--ink);
  }
  .tb-track {
    height: 7px;
    border-radius: 999px;
    background: var(--bg-deep);
    overflow: hidden;
    display: block;
  }
  .tb-fill {
    display: block;
    height: 100%;
    border-radius: 999px;
    background: linear-gradient(90deg, var(--amber), rgba(217, 119, 6, 0.55));
    transition: width 260ms var(--ease);
  }
  .tb-fill.match {
    background: linear-gradient(90deg, var(--ok), rgba(34, 197, 94, 0.55));
  }
  .tb-meta {
    display: inline-flex;
    align-items: baseline;
    gap: 0.25rem;
    white-space: nowrap;
  }
  .demand-empty {
    flex: 1;
    display: flex;
    align-items: center;
    padding: 0.6rem 0.2rem;
    line-height: 1.45;
  }
  .ink { color: var(--ink); }
  .ok { color: var(--ok); }
  .amber { color: var(--amber); }
  .bad { color: var(--bad); }
  .mut { color: var(--mut); }
  .mut2 { color: var(--mut2); }

  @media (max-width: 820px) {
    .pulse-split {
      grid-template-columns: 1fr;
      gap: 0.95rem;
    }
    .demand-pane {
      border-left: 0;
      border-top: 1px solid var(--line);
      padding-left: 0;
      padding-top: 0.85rem;
    }
  }
</style>
