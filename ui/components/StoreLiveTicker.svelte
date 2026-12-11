<script lang="ts">
  import { onDestroy } from 'svelte'
  import type { LiveStoreEvent } from '../lib/storePulse'

  interface Props {
    events: LiveStoreEvent[]
    onSelectEvent: (ev: LiveStoreEvent) => void
  }

  let { events, onSelectEvent }: Props = $props()

  let expanded = $state(false)
  let paused = $state(false)
  let activeIdx = $state(0)
  let timer: ReturnType<typeof setInterval> | null = null

  const activeEvent = $derived(events[activeIdx % Math.max(1, events.length)] ?? null)

  $effect(() => {
    if (timer) {
      clearInterval(timer)
      timer = null
    }
    if (events.length <= 1 || paused || expanded) return
    timer = setInterval(() => {
      activeIdx = (activeIdx + 1) % events.length
    }, 4500)
  })

  onDestroy(() => {
    if (timer) clearInterval(timer)
  })

  function kindBadge(kind: LiveStoreEvent['kind']): string {
    if (kind === 'bounty') return 'Bounty'
    if (kind === 'probe') return 'Earned'
    if (kind === 'unlock') return 'Live'
    return 'Hub'
  }
</script>

{#if events.length > 0 && activeEvent}
  <section
    class="ticker-shell"
    class:expanded
    aria-label="Live Store activity"
    data-testid="store-live-ticker"
    onmouseenter={() => (paused = true)}
    onmouseleave={() => (paused = false)}
  >
    <div class="ticker-bar">
      <button
        type="button"
        class="ticker-hit"
        onclick={() => onSelectEvent(activeEvent)}
        data-testid="store-live-ticker-item"
      >
        <span class="live-pulse" class:bounty={activeEvent.kind === 'bounty'} aria-hidden="true"></span>
        <span class="tk-kind xs">{kindBadge(activeEvent.kind)}</span>
        <span class="tk-head">{activeEvent.headline}</span>
        <span class="tk-sats mono num" class:ok={activeEvent.isPositive}>{activeEvent.satsText}</span>
        <span class="tk-ago xs mut2">{activeEvent.agoText}</span>
      </button>

      <button
        type="button"
        class="tk-toggle xs"
        aria-expanded={expanded}
        onclick={() => (expanded = !expanded)}
        data-testid="store-live-ticker-toggle"
      >
        {expanded ? 'Hide feed ▴' : `Live feed (${events.length}) ▾`}
      </button>
    </div>

    {#if expanded}
      <div class="ticker-list" role="group" aria-label="Recent Store events" data-testid="store-live-ticker-list">
        {#each events.slice(0, 6) as ev (ev.id)}
          <button
            type="button"
            class="tl-row"
            class:fresh={ev.isFresh}
            onclick={() => onSelectEvent(ev)}
          >
            <span class="tl-dot" class:ok={ev.isPositive} class:bounty={ev.kind === 'bounty'} aria-hidden="true"></span>
            <div class="tl-body">
              <span class="tl-head">{ev.headline}</span>
              <span class="tl-det xs mut">{ev.detail}</span>
            </div>
            <div class="tl-right">
              <span class="mono num xs" class:ok={ev.isPositive}>{ev.satsText}</span>
              <span class="xs mut2">{ev.agoText}</span>
            </div>
          </button>
        {/each}
      </div>
    {/if}
  </section>
{/if}

<style>
  .ticker-shell {
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 10px;
    overflow: hidden;
  }
  .ticker-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.6rem;
    padding: 0.42rem 0.78rem;
  }
  .ticker-hit {
    flex: 1;
    min-width: 0;
    display: flex;
    align-items: center;
    gap: 0.48rem;
    background: transparent;
    border: 0;
    padding: 0;
    color: var(--ink2);
    font: inherit;
    font-size: 12.5px;
    cursor: pointer;
    text-align: left;
  }
  .ticker-hit:hover .tk-head {
    color: var(--ink);
  }
  .live-pulse {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--ok);
    flex-shrink: 0;
    box-shadow: 0 0 0 3px var(--ok-soft);
  }
  .live-pulse.bounty {
    background: var(--amber);
    box-shadow: 0 0 0 3px var(--amber-soft);
  }
  .tk-kind {
    color: var(--mut);
    font-weight: 600;
    white-space: nowrap;
  }
  .tk-head {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--ink2);
  }
  .tk-sats {
    font-size: 12px;
    font-weight: 600;
    color: var(--ink);
    white-space: nowrap;
    flex-shrink: 0;
  }
  .tk-sats.ok {
    color: var(--ok);
  }
  .tk-ago {
    white-space: nowrap;
    flex-shrink: 0;
  }
  .tk-toggle {
    background: transparent;
    border: 0;
    padding: 0.15rem 0.25rem;
    color: var(--mut);
    font: inherit;
    cursor: pointer;
    white-space: nowrap;
    flex-shrink: 0;
  }
  .tk-toggle:hover {
    color: var(--ink);
  }
  .ticker-list {
    border-top: 1px solid var(--line);
    display: flex;
    flex-direction: column;
  }
  .tl-row {
    width: 100%;
    display: flex;
    align-items: center;
    gap: 0.6rem;
    background: transparent;
    border: 0;
    border-bottom: 1px solid var(--line);
    padding: 0.52rem 0.78rem;
    color: var(--ink);
    font: inherit;
    text-align: left;
    cursor: pointer;
    transition: background-color 140ms var(--ease);
  }
  .tl-row:last-child {
    border-bottom: 0;
  }
  .tl-row:hover {
    background: var(--surf2);
  }
  .tl-row.fresh {
    background: var(--ok-soft);
  }
  .tl-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--mut2);
    flex-shrink: 0;
  }
  .tl-dot.ok {
    background: var(--ok);
  }
  .tl-dot.bounty {
    background: var(--amber);
  }
  .tl-body {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 0.08rem;
  }
  .tl-head {
    font-size: 12.5px;
    font-weight: 500;
    color: var(--ink);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .tl-det {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .tl-right {
    display: flex;
    flex-direction: column;
    align-items: flex-end;
    gap: 0.06rem;
    flex-shrink: 0;
  }
  .xs {
    font-size: 11.5px;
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
  .num {
    font-variant-numeric: tabular-nums;
  }
</style>
