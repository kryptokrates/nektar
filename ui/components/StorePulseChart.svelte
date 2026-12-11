<script lang="ts">
  import type { State } from '../lib/types'
  import {
    buildMarketPulseSeries,
    pointsToAreaPath,
    pointsToSmoothPath,
    pointsToSvgCoords,
    type PulseMetric,
    type PulseRange
  } from '../lib/storePulse'
  import { SATS_TOOLTIP } from '../lib/copy'

  interface Props {
    s: State
    collapsed?: boolean
    onToggleCollapsed?: () => void
    flashPositive?: boolean
  }

  let { s, collapsed = false, onToggleCollapsed, flashPositive = false }: Props = $props()

  let metric = $state<PulseMetric>('earnings')
  let range = $state<PulseRange>('7d')
  let scrubIdx = $state<number | null>(null)
  let chartEl = $state<SVGSVGElement | null>(null)

  const W = 640
  const H = 108

  const series = $derived(buildMarketPulseSeries(s, metric, range))
  const coords = $derived(pointsToSvgCoords(series.points, W, H, 10, 12))
  const linePath = $derived(pointsToSmoothPath(series.points, W, H, 10, 12))
  const areaPath = $derived(pointsToAreaPath(series.points, W, H, 10, 12))
  const miniLinePath = $derived(pointsToSmoothPath(series.points, 72, 20, 2, 3))

  const activePoint = $derived(
    scrubIdx !== null && coords[scrubIdx] ? coords[scrubIdx] : coords[coords.length - 1] ?? null
  )
  const displayValue = $derived(activePoint ? activePoint.point.value : series.currentValue)
  const displayHeadline = $derived(
    metric === 'earnings' ? `+${displayValue.toLocaleString()} sats` : `${displayValue.toLocaleString()} sats`
  )
  const displayDelta = $derived.by(() => {
    const first = series.points[0]?.value ?? 0
    const delta = displayValue - first
    const pct = first > 0 ? Math.round((delta / first) * 100) : displayValue > 0 ? 100 : 0
    return { delta, pct, up: delta >= 0 }
  })
  const strokeColor = $derived(metric === 'earnings' ? 'var(--ok)' : 'var(--amber)')
  const gradId = $derived(`pulse-grad-${metric}`)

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
  aria-label="Store market pulse"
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
        <span class="pulse-dot" class:ok={metric === 'earnings'} aria-hidden="true"></span>
        <span class="pm-lbl">{metric === 'earnings' ? 'Earnings' : 'Store pulse'}</span>
        <svg viewBox="0 0 72 20" width="72" height="20" class="mini-svg" aria-hidden="true">
          <path d={miniLinePath} fill="none" stroke={strokeColor} stroke-width="1.8" stroke-linecap="round" />
        </svg>
        <strong class="mono num ink" title={SATS_TOOLTIP}>{series.headline}</strong>
        <span class="pm-delta mono num" class:ok={series.deltaSats >= 0} class:bad={series.deltaSats < 0}>
          {series.deltaSats >= 0 ? '↗' : '↘'} {Math.abs(series.deltaPct)}%
        </span>
        <span class="pm-sub xs mut">{series.subline}</span>
        <span class="pm-chev xs mut2">Expand ▾</span>
      </button>
    </div>
  {:else}
    <div class="pulse-head">
      <div class="ph-left">
        <div class="ph-num-row">
          <strong class="ph-val mono num" title={SATS_TOOLTIP} data-testid="store-pulse-value">
            {displayHeadline}
          </strong>
          <span
            class="ph-delta mono num xs"
            class:ok={displayDelta.up}
            class:bad={!displayDelta.up}
          >
            {displayDelta.up ? '↗' : '↘'} {displayDelta.up ? '+' : ''}{displayDelta.pct}%
          </span>
          {#if scrubIdx !== null && activePoint}
            <span class="ph-scrub xs mut" data-testid="store-pulse-scrub-label">
              {activePoint.point.label} · {activePoint.point.volume} {activePoint.point.volume === 1 ? 'event' : 'events'}
            </span>
          {:else}
            <span class="ph-sub xs mut">{series.subline}</span>
          {/if}
        </div>
      </div>

      <div class="ph-controls">
        <div class="seg" role="group" aria-label="Pulse metric">
          <button
            type="button"
            class:on={metric === 'earnings'}
            onclick={() => {
              metric = 'earnings'
              scrubIdx = null
            }}
            data-testid="pulse-metric-earnings"
          >
            Earnings
          </button>
          <button
            type="button"
            class:on={metric === 'market'}
            onclick={() => {
              metric = 'market'
              scrubIdx = null
            }}
            data-testid="pulse-metric-market"
          >
            Demand
          </button>
        </div>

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

        <button
          type="button"
          class="fold-btn xs"
          onclick={() => onToggleCollapsed?.()}
          data-testid="store-pulse-toggle"
          aria-expanded="true"
          title="Collapse chart into compact bar"
        >
          Collapse ▴
        </button>
      </div>
    </div>

    <div class="chart-wrap">
      <div
        class="chart-canvas"
        role="region"
        aria-label="Interactive Store chart scrubber"
        onpointermove={onPointerMove}
        onpointerleave={clearScrub}
      >
        <svg
          bind:this={chartEl}
          viewBox={`0 0 ${W} ${H}`}
          preserveAspectRatio="none"
          class="pulse-svg"
          role="img"
          aria-label={`${metric === 'earnings' ? 'Your Store earnings' : 'Store demand'} over ${range}`}
        >
          <defs>
            <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stop-color={strokeColor} stop-opacity="0.22" />
              <stop offset="100%" stop-color={strokeColor} stop-opacity="0.01" />
            </linearGradient>
          </defs>

          <!-- Quiet horizontal guide hairlines -->
          <line x1="0" y1="22" x2={W} y2="22" stroke="var(--line)" stroke-dasharray="2 4" vector-effect="non-scaling-stroke" />
          <line x1="0" y1="62" x2={W} y2="62" stroke="var(--line)" stroke-dasharray="2 4" vector-effect="non-scaling-stroke" />

          {#if areaPath}
            <path d={areaPath} fill={`url(#${gradId})`} />
          {/if}
          {#if linePath}
            <path
              d={linePath}
              fill="none"
              stroke={strokeColor}
              stroke-width="2.1"
              stroke-linecap="round"
              stroke-linejoin="round"
              vector-effect="non-scaling-stroke"
            />
          {/if}
        </svg>

        {#if activePoint}
          {@const leftPct = (activePoint.x / W) * 100}
          {@const topPct = (activePoint.y / H) * 100}
          {#if scrubIdx !== null}
            <span class="scrub-rule" style={`left:${leftPct}%`} aria-hidden="true"></span>
          {/if}
          <span
            class="live-halo"
            style={`left:${leftPct}%; top:${topPct}%; --dot-col:${strokeColor}`}
            aria-hidden="true"
          ></span>
          <span
            class="live-dot"
            style={`left:${leftPct}%; top:${topPct}%; --dot-col:${strokeColor}`}
            aria-hidden="true"
          ></span>
        {/if}
      </div>

      <div class="x-axis mono xs mut2" aria-hidden="true">
        {#each series.points as pt, i (pt.label + i)}
          <span class:active={scrubIdx === i}>{pt.label}</span>
        {/each}
      </div>
    </div>
  {/if}
</section>

<style>
  .pulse-card {
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: var(--radius-lg);
    padding: 0.78rem 0.95rem 0.65rem;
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
    color: var(--ink2);
    white-space: nowrap;
  }
  .mini-svg {
    flex-shrink: 0;
    overflow: visible;
  }
  .pm-delta {
    font-size: 11.5px;
    font-weight: 600;
    white-space: nowrap;
  }
  .pm-sub {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .pm-chev {
    margin-left: auto;
    white-space: nowrap;
  }
  .pulse-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    flex-wrap: wrap;
  }
  .ph-left {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }
  .ph-num-row {
    display: flex;
    align-items: baseline;
    gap: 0.5rem;
    flex-wrap: wrap;
  }
  .ph-val {
    font-size: 18px;
    font-weight: 700;
    letter-spacing: -0.02em;
    color: var(--ink);
    transition: color 160ms var(--ease);
  }
  .ph-delta {
    font-weight: 600;
  }
  .ph-scrub {
    color: var(--amber);
    font-weight: 500;
  }
  .ph-controls {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    flex-wrap: wrap;
  }
  .seg {
    display: inline-flex;
    align-items: center;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 7px;
    padding: 2px;
    gap: 1px;
  }
  .seg button {
    background: transparent;
    border: 0;
    border-radius: 5px;
    padding: 0.2rem 0.5rem;
    color: var(--mut);
    font: inherit;
    font-size: 11.5px;
    font-weight: 500;
    cursor: pointer;
    transition: background-color 120ms var(--ease), color 120ms var(--ease);
  }
  .seg button:hover {
    color: var(--ink);
  }
  .seg button.on {
    background: var(--surf);
    color: var(--ink);
    font-weight: 600;
  }
  .fold-btn {
    background: transparent;
    border: 0;
    padding: 0.2rem 0.35rem;
    color: var(--mut);
    font: inherit;
    cursor: pointer;
    white-space: nowrap;
  }
  .fold-btn:hover {
    color: var(--ink);
  }
  .chart-wrap {
    display: flex;
    flex-direction: column;
    gap: 0.18rem;
  }
  .chart-canvas {
    position: relative;
    width: 100%;
    height: 92px;
    cursor: crosshair;
    touch-action: none;
  }
  .pulse-svg {
    width: 100%;
    height: 100%;
    display: block;
  }
  .scrub-rule {
    position: absolute;
    top: 4px;
    bottom: 4px;
    width: 1px;
    border-left: 1px dashed var(--line2);
    pointer-events: none;
  }
  .live-halo {
    position: absolute;
    width: 16px;
    height: 16px;
    border-radius: 50%;
    background: var(--dot-col);
    opacity: 0.2;
    transform: translate(-50%, -50%);
    pointer-events: none;
  }
  .live-dot {
    position: absolute;
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: var(--dot-col);
    border: 2px solid var(--surf);
    transform: translate(-50%, -50%);
    pointer-events: none;
  }
  .x-axis {
    display: flex;
    justify-content: space-between;
    padding: 0 4px;
    font-size: 10.5px;
  }
  .x-axis span.active {
    color: var(--ink);
    font-weight: 600;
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
  .bad {
    color: var(--bad);
  }
  .num {
    font-variant-numeric: tabular-nums;
  }
  @media (max-width: 640px) {
    .pm-sub {
      display: none;
    }
  }
</style>
