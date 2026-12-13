<script lang="ts">
  import { slide } from 'svelte/transition'
  import type { TraceView } from '../lib/types'
  import { operatorJSON } from '../lib/api'
  import { agoUnix, prettyMemoryName, shortHash } from '../lib/format'
  import { accordionSlide } from '../lib/motion'

  interface Props {
    space?: string
    noteSeq?: number
    sessionId?: string
    refreshKey?: number
    compact?: boolean
    developerMode?: boolean
  }

  let {
    space = '',
    noteSeq,
    sessionId = '',
    refreshKey = 0,
    compact = false,
    developerMode = false
  }: Props = $props()

  let traces = $state<TraceView[]>([])
  let loading = $state(false)
  let errMsg = $state('')
  let expandedSeqs = $state<Record<string, boolean>>({})

  function formatEventKind(kind: string, toolName?: string): string {
    const base =
      kind === 'session_start'
        ? 'Session started'
        : kind === 'prompt_prefetch'
          ? 'Context prefetched'
          : kind === 'post_tool'
            ? 'Tool transition'
            : kind === 'pre_compact'
              ? 'Compaction checkpoint'
              : kind === 'grounded_answer'
                ? 'Grounded citation'
                : kind === 'wrap_exec'
                  ? 'Wrapped CLI execution'
                  : kind
    return toolName ? `${base} · ${toolName}` : base
  }

  function formatClientName(raw: string): string {
    const clean = (raw || '').replace(/^dock:/, '').replace(/^hook:/, '').trim()
    if (!clean) return 'Agent'
    return clean
      .split(/[-_]+/)
      .map((w) => (w ? w[0].toUpperCase() + w.slice(1) : ''))
      .join(' ')
  }

  function isZeroHash(h: string): boolean {
    return !h || /^0+$/.test(h)
  }

  function splitPayloadLines(payload: string): Array<{ kind: 'add' | 'del' | 'hunk' | 'ctx'; text: string }> {
    return payload.split('\n').map((line) => {
      if (line.startsWith('+++') || line.startsWith('---') || line.startsWith('@@')) {
        return { kind: 'hunk', text: line }
      }
      if (line.startsWith('+')) return { kind: 'add', text: line }
      if (line.startsWith('-')) return { kind: 'del', text: line }
      return { kind: 'ctx', text: line }
    })
  }

  async function fetchTraces() {
    loading = true
    errMsg = ''
    try {
      const qs = new URLSearchParams()
      if (space) qs.set('space', space)
      if (noteSeq && noteSeq > 0) qs.set('note', String(noteSeq))
      if (sessionId) qs.set('session', sessionId)
      qs.set('payload', '1')
      qs.set('limit', noteSeq ? '40' : '80')
      const res = await operatorJSON<{ traces?: TraceView[]; error?: string }>(
        'GET',
        `/v1/traces?${qs.toString()}`,
        undefined,
        'Inspect execution traces'
      )
      if (!res || !res.ok) {
        errMsg = res?.data?.error ?? 'Could not load execution traces'
        traces = []
        return
      }
      traces = res.data.traces ?? []
    } catch (e) {
      errMsg = String(e)
      traces = []
    } finally {
      loading = false
    }
  }

  $effect(() => {
    void space
    void noteSeq
    void sessionId
    void refreshKey
    void fetchTraces()
  })

  function togglePayload(key: string) {
    expandedSeqs = { ...expandedSeqs, [key]: !expandedSeqs[key] }
  }
</script>

<div class="trace-wrap" class:compact data-testid={noteSeq ? 'note-lineage-drawer' : 'space-trace-timeline'}>
  {#if loading && traces.length === 0}
    <p class="trace-empty mut">Loading execution trace chain…</p>
  {:else if errMsg}
    <p class="trace-empty bad">{errMsg}</p>
  {:else if traces.length === 0}
    <div class="trace-empty">
      <p class="ink2">
        {noteSeq
          ? 'No linked execution trace steps recorded for this note.'
          : 'No execution traces recorded yet.'}
      </p>
      {#if !noteSeq}
        <p class="mut">
          Connect Claude Code, Cursor, Codex, or run <code class="mono">nektar wrap -- &lt;cmd&gt;</code> to record hash-chained agent transitions automatically.
        </p>
      {/if}
    </div>
  {:else}
    <div class="trace-list" role="list">
      {#each traces as item (`${item.transition.space}:${item.seq}:${item.transition.id}`)}
        {@const t = item.transition}
        {@const rowKey = `${t.space}#${item.seq}`}
        {@const open = Boolean(expandedSeqs[rowKey])}
        {@const tsSec = Math.floor((t.timestampMs || 0) / 1000)}
        <div class="trace-row" role="listitem" data-testid="trace-step-row">
          <div class="tr-head">
            <div class="tr-main">
              <strong class="tr-title">{formatEventKind(t.eventKind, t.toolName)}</strong>
              {#if t.summary}
                <span class="tr-sum">{t.summary}</span>
              {/if}
            </div>
            <div class="tr-meta">
              <span>{formatClientName(t.client)}</span>
              {#if !space && t.space}
                <span aria-hidden="true">·</span>
                <span>{prettyMemoryName(t.space)}</span>
              {/if}
              {#if item.level >= 80}
                <span aria-hidden="true">·</span>
                <span class="amber">Locked</span>
              {/if}
              <span aria-hidden="true">·</span>
              <span class:ok={Boolean(item.anchorTxid)} class:mut={!item.anchorTxid}>
                {item.anchorTxid ? '✓ Notarized' : 'Local'}
              </span>
              {#if tsSec > 0}
                <span aria-hidden="true">·</span>
                <span class="num mut">{agoUnix(tsSec)}</span>
              {/if}
            </div>
          </div>

          <div class="tr-sub">
            <span class="mono mut">
              {#if isZeroHash(t.prevTraceHash)}
                genesis → {shortHash(item.leaf, 8, 6)}
              {:else}
                {shortHash(t.prevTraceHash, 8, 6)} → {shortHash(item.leaf, 8, 6)}
              {/if}
            </span>
            {#if developerMode && t.sessionId}
              <span class="mono mut">session {shortHash(t.sessionId, 8, 4)} #{t.sessionSeq}</span>
            {/if}
            {#if item.payload}
              <button
                type="button"
                class="tr-diff-btn"
                aria-expanded={open}
                data-testid="trace-payload-toggle"
                onclick={() => togglePayload(rowKey)}
              >
                {open ? 'Hide diff & output' : 'Inspect diff & output'}
              </button>
            {:else if item.payloadPruned}
              <span class="mut">Payload compacted (hash chain intact)</span>
            {/if}
          </div>

          {#if open && item.payload}
            <pre class="tr-payload mono" transition:slide={accordionSlide(160)} data-testid="trace-payload-view">{#each splitPayloadLines(item.payload) as ln}<span class="dl {ln.kind}">{ln.text}\n</span>{/each}</pre>
          {/if}
        </div>
      {/each}
    </div>
  {/if}
</div>

<style>
  .trace-wrap {
    display: flex;
    flex-direction: column;
  }
  .trace-wrap.compact {
    margin-top: 0.55rem;
    padding-left: 0.85rem;
    border-left: 2px solid var(--line2);
  }
  .trace-empty {
    padding: 1.25rem 0;
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
    font-size: var(--text-body);
    max-width: 62ch;
  }
  .trace-empty p {
    margin: 0;
  }
  .trace-list {
    display: flex;
    flex-direction: column;
    border-top: 1px solid var(--line);
  }
  .trace-wrap.compact .trace-list {
    border-top: 0;
  }
  .trace-row {
    display: flex;
    flex-direction: column;
    gap: 0.32rem;
    padding: 0.78rem 0;
    border-bottom: 1px solid var(--line);
  }
  .trace-row:last-child {
    border-bottom: 0;
  }
  .tr-head {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.75rem;
    flex-wrap: wrap;
  }
  .tr-main {
    display: flex;
    align-items: baseline;
    gap: 0.5rem;
    flex-wrap: wrap;
    min-width: 0;
  }
  .tr-title {
    font-size: var(--text-body);
    font-weight: 600;
    color: var(--ink);
  }
  .tr-sum {
    font-size: var(--text-sm);
    color: var(--ink2);
  }
  .tr-meta {
    display: inline-flex;
    align-items: center;
    gap: 0.36rem;
    flex-wrap: wrap;
    font-size: var(--text-sm);
    color: var(--mut);
  }
  .tr-sub {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.65rem;
    flex-wrap: wrap;
    font-size: 13px;
  }
  .tr-diff-btn {
    background: none;
    border: 0;
    padding: 0;
    color: var(--amber);
    font-size: 13px;
    font-weight: 500;
    cursor: pointer;
    transition: opacity 140ms var(--ease);
  }
  .tr-diff-btn:hover {
    opacity: 0.82;
    text-decoration: underline;
  }
  .tr-payload {
    margin: 0.35rem 0 0;
    padding: 0.7rem 0.85rem;
    background: var(--code-bg, var(--bg-deep));
    border: 1px solid var(--line);
    border-radius: 8px;
    font-size: 13px;
    line-height: 1.5;
    max-height: 280px;
    overflow: auto;
    white-space: pre-wrap;
    word-break: break-word;
  }
  .dl.add {
    color: var(--ok);
  }
  .dl.del {
    color: var(--bad);
  }
  .dl.hunk {
    color: var(--amber);
  }
  .dl.ctx {
    color: var(--ink2);
  }
  .num {
    font-variant-numeric: tabular-nums;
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
  .mut {
    color: var(--mut);
  }
  .ink2 {
    color: var(--ink2);
  }
</style>
