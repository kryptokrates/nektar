<script lang="ts">
  import { onMount } from 'svelte'
  import type {
    DockClient,
    DockGrantView,
    DockVerifyClientReport,
    FeedFragment
  } from '../lib/types'
  import { operatorJSON, postJSON } from '../lib/api'
  import { isDockLiveState } from '../lib/appActions'
  import { agoUnix, prettyMemoryName } from '../lib/format'
  import { simulateAppPreview } from '../lib/visibility'

  interface Props {
    dockedApps: DockClient[]
    grants: Record<string, DockGrantView>
    spaces: string[]
    feed: FeedFragment[]
    developerMode?: boolean
    onRefreshDock: () => Promise<void>
    onGrantsChanged: () => Promise<void>
    onPreviewInSpaces?: (clientId: string) => void
    onOpenVerifyToken?: (token: string) => void
    onToast: (msg: string, isErr?: boolean) => void
  }

  let {
    dockedApps = [],
    grants = {},
    spaces = [],
    feed = [],
    developerMode = false,
    onRefreshDock,
    onGrantsChanged,
    onPreviewInSpaces,
    onOpenVerifyToken,
    onToast
  }: Props = $props()

  let filterMode = $state<'detected' | 'all'>('detected')
  let applyBusy = $state('')
  let grantBusy = $state('')
  let probeBusy = $state('')
  let probeResults = $state<
    Record<string, { ok: boolean; summary: string; receiptToken?: string; latencyMs?: number }>
  >({})
  let mcpUrl = $state('http://127.0.0.1:18420/mcp')

  onMount(() => {
    if (typeof window !== 'undefined') {
      mcpUrl = `${window.location.origin}/mcp`
    }
  })

  const detectedApps = $derived(dockedApps.filter((c) => c.detected || c.docked))
  const visibleApps = $derived(
    filterMode === 'detected' && detectedApps.length > 0 ? detectedApps : dockedApps
  )
  const connectedCount = $derived(dockedApps.filter((c) => c.docked || isDockLiveState(c)).length)
  const readyToConnectCount = $derived(dockedApps.filter((c) => c.detected && !c.docked).length)

  function grantFor(id: string): DockGrantView | undefined {
    return grants[id] ?? grants[id.toLowerCase()]
  }

  function currentSpacesOption(g?: DockGrantView): string {
    const rw = g?.allowRw ?? ['*']
    if (rw.includes('*') || rw.length === 0) return '*'
    return rw[0]
  }

  function currentLockedOption(g?: DockGrantView): string {
    if (!g?.lockedActive) return 'off'
    if (g.lockedExpires === 'never') return 'forever'
    return 'active'
  }

  async function applyDock(client: string, uninstall = false) {
    if (applyBusy) return
    applyBusy = client
    try {
      const res = await operatorJSON<{ ok?: boolean; updated?: string[]; errors?: string[]; error?: string }>(
        'POST',
        '/v1/dock/apply',
        { client, uninstall },
        uninstall ? `Disconnect ${client}` : `Connect ${client}`
      )
      if (!res || !res.ok || (res.data.errors && res.data.errors.length > 0)) {
        const msg = res?.data?.errors?.[0] ?? res?.data?.error ?? 'Could not update app connection'
        onToast(msg, true)
        return
      }
      onToast(
        uninstall
          ? `Disconnected ${client}`
          : client === 'auto'
            ? `Connected ${res.data.updated?.length || 'detected'} AI apps`
            : `Connected ${client}`
      )
      await Promise.all([onRefreshDock(), onGrantsChanged()])
    } finally {
      applyBusy = ''
    }
  }

  async function updateGrant(client: string, patch: Record<string, unknown>, msg: string) {
    grantBusy = `${client}:${Object.keys(patch).join(',')}`
    try {
      const res = await operatorJSON<{ ok?: boolean; error?: string }>(
        'POST',
        '/v1/dock/grants',
        { client, ...patch },
        `Update ${client} permissions`
      )
      if (!res || !res.ok) {
        onToast(res?.data?.error ?? 'Could not update permissions', true)
        return
      }
      onToast(msg)
      await onGrantsChanged()
    } finally {
      grantBusy = ''
    }
  }

  async function testConnection(clientId: string, label: string) {
    if (probeBusy) return
    probeBusy = clientId
    try {
      if (clientId === '__daemon__') {
        const res = await postJSON<{
          ok?: boolean
          count?: number
          ttfcMs?: number
          receiptToken?: string
          verified?: boolean
          error?: string
        }>('/v1/dock/probe', {})
        const ok = Boolean(res.ok && res.data.ok)
        probeResults = {
          ...probeResults,
          [clientId]: {
            ok,
            summary: ok
              ? `MCP stdio & recall healthy (${res.data.ttfcMs ?? 0} ms · ${res.data.count ?? 0} notes readable)`
              : res.data.error ?? 'Probe failed',
            receiptToken: res.data.receiptToken,
            latencyMs: res.data.ttfcMs
          }
        }
        onToast(ok ? `${label} connection verified` : 'Connection check reported an issue', !ok)
        return
      }

      const vRes = await postJSON<{
        clients?: DockVerifyClientReport[]
        error?: string
      }>('/v1/dock/verify', { client: clientId, runHooks: true })
      const rep = vRes.data.clients?.[0]
      if (!vRes.ok || !rep) {
        // Fallback to daemon-level probe
        const pRes = await postJSON<{ ok?: boolean; ttfcMs?: number; receiptToken?: string }>('/v1/dock/probe', {})
        const ok = Boolean(pRes.ok && pRes.data.ok)
        probeResults = {
          ...probeResults,
          [clientId]: {
            ok,
            summary: ok ? `Local MCP engine responded in ${pRes.data.ttfcMs ?? 0} ms` : 'Check failed',
            receiptToken: pRes.data.receiptToken
          }
        }
        return
      }
      const ok = rep.overall === 'verified' || rep.overall === 'ready' || rep.overall === 'waiting_app'
      const layerNote = (rep.layers ?? [])
        .filter((l) => l.status !== 'na')
        .map((l) => `${l.name}: ${l.status}`)
        .join(' · ')
      probeResults = {
        ...probeResults,
        [clientId]: {
          ok,
          summary: layerNote || rep.overall
        }
      }
      onToast(ok ? `${label} verified` : `${label} needs attention`, !ok)
      await onRefreshDock()
    } finally {
      probeBusy = ''
    }
  }

  async function copyMcpUrl() {
    await navigator.clipboard.writeText(mcpUrl).catch(() => {})
    onToast('Copied MCP endpoint URL')
  }

  const spaceOptions = $derived(
    Array.from(new Set(['personal', ...spaces.filter((s) => s !== 'personal')])).filter(Boolean)
  )
</script>

<section class="apps-stage" data-testid="apps-view">
  <header class="apps-hd">
    <div class="apps-hd-text">
      <h1>Connected AI apps</h1>
      <p class="mut">
        One local memory engine across your coding agents and desktop chats.
        <span class="num">{connectedCount} connected</span>
        {#if readyToConnectCount > 0}
          <span> · <span class="amber num">{readyToConnectCount} ready on this computer</span></span>
        {/if}
      </p>
    </div>

    <div class="apps-hd-actions">
      <button
        type="button"
        class="btn-sec"
        disabled={probeBusy === '__daemon__'}
        data-testid="apps-global-test-connection-btn"
        onclick={() => void testConnection('__daemon__', 'Nektar MCP')}
      >
        {probeBusy === '__daemon__' ? 'Testing…' : 'Test Connection'}
      </button>
      {#if readyToConnectCount > 0}
        <button
          type="button"
          class="btn-pri"
          disabled={Boolean(applyBusy)}
          data-testid="apps-connect-all-btn"
          onclick={() => void applyDock('auto')}
        >
          {applyBusy === 'auto' ? 'Connecting…' : `Connect ${readyToConnectCount} detected`}
        </button>
      {/if}
    </div>
  </header>

  {#if probeResults.__daemon__}
    {@const pr = probeResults.__daemon__}
    <div class="probe-banner" class:ok={pr.ok} class:bad={!pr.ok} data-testid="apps-global-probe-result">
      <span>{pr.summary}</span>
      {#if pr.receiptToken && onOpenVerifyToken}
        <button type="button" class="link-btn" onclick={() => onOpenVerifyToken?.(pr.receiptToken!)}>
          Inspect live receipt →
        </button>
      {/if}
    </div>
  {/if}

  <div class="apps-toolbar">
    <div class="seg" role="group" aria-label="Filter AI apps">
      <button
        type="button"
        class:on={filterMode === 'detected'}
        aria-pressed={filterMode === 'detected'}
        onclick={() => (filterMode = 'detected')}
      >
        Detected ({detectedApps.length})
      </button>
      <button
        type="button"
        class:on={filterMode === 'all'}
        aria-pressed={filterMode === 'all'}
        onclick={() => (filterMode = 'all')}
      >
        All supported ({dockedApps.length})
      </button>
    </div>

    <button type="button" class="mcp-copy mono" onclick={() => void copyMcpUrl()} title="Copy local Streamable HTTP MCP URL">
      {mcpUrl} · Copy
    </button>
  </div>

  <div class="apps-list" role="list">
    {#each visibleApps as app (app.id)}
      {@const g = grantFor(app.id)}
      {@const live = isDockLiveState(app)}
      {@const paused = Boolean(g?.paused)}
      {@const sim = simulateAppPreview(feed, app.label, g)}
      {@const appProbe = probeResults[app.id]}
      <div class="app-row" class:paused role="listitem" data-testid={`app-card-${app.id}`}>
        <div class="app-top">
          <div class="app-ident">
            <div class="app-title-line">
              <span
                class="st-dot"
                class:live={live && !paused}
                class:conn={app.docked && !live && !paused}
                class:warn={app.health === 'needs_repair'}
                aria-hidden="true"
              ></span>
              <h2 class="app-name">{app.label}</h2>
              <span class="app-status" class:ok={live && !paused} class:amber={paused || app.health === 'needs_repair'}>
                {#if paused}
                  Paused
                {:else if app.health === 'needs_repair'}
                  Needs repair
                {:else if live}
                  Active
                {:else if app.docked}
                  Connected
                {:else if app.detected}
                  Detected
                {:else}
                  Not installed
                {/if}
              </span>
              {#if g?.hooksWiredActive || app.hooksEnabled}
                <span class="mut">· Lifecycle hooks active</span>
              {/if}
            </div>

            <p class="app-sub mut">
              {sim.banner}
              {#if (app.calls ?? 0) > 0}
                <span> · <span class="num">{app.calls}</span> calls{app.lastTool ? ` (last: ${app.lastTool})` : ''}{app.lastSeenAt ? ` ${agoUnix(Math.floor(app.lastSeenAt / 1000))}` : ''}</span>
              {:else if app.summary}
                <span> · {app.summary}</span>
              {/if}
            </p>

            {#if developerMode && app.configPath}
              <p class="mono mut cfg-path">{app.configPath}</p>
            {/if}
          </div>

          <div class="app-cta">
            <button
              type="button"
              class="btn-sec"
              disabled={probeBusy === app.id}
              data-testid={`app-test-btn-${app.id}`}
              onclick={() => void testConnection(app.id, app.label)}
            >
              {probeBusy === app.id ? 'Testing…' : 'Test Connection'}
            </button>

            {#if app.oneClick}
              {#if app.docked && app.health !== 'needs_repair'}
                <button
                  type="button"
                  class="btn-sec"
                  disabled={applyBusy === app.id}
                  onclick={() => void applyDock(app.id, true)}
                >
                  Disconnect
                </button>
              {:else}
                <button
                  type="button"
                  class="btn-pri"
                  disabled={applyBusy === app.id}
                  data-testid={`app-connect-btn-${app.id}`}
                  onclick={() => void applyDock(app.id, false)}
                >
                  {applyBusy === app.id
                    ? 'Connecting…'
                    : app.health === 'needs_repair'
                      ? 'Repair'
                      : 'Connect'}
                </button>
              {/if}
            {/if}
          </div>
        </div>

        {#if app.docked || g?.stored}
          <div class="app-controls">
            <label class="ctrl-item">
              <span>Spaces allowed</span>
              <select
                class="ctrl-sel"
                value={currentSpacesOption(g)}
                disabled={Boolean(grantBusy)}
                data-testid={`app-spaces-select-${app.id}`}
                onchange={(e) => {
                  const v = e.currentTarget.value
                  const allowRw = v === '*' ? ['*'] : [v]
                  void updateGrant(
                    app.id,
                    { allowRw },
                    v === '*' ? `${app.label} allowed across all Spaces` : `${app.label} scoped to ${prettyMemoryName(v)}`
                  )
                }}
              >
                <option value="*">All Spaces</option>
                {#each spaceOptions as sp (sp)}
                  <option value={sp}>{prettyMemoryName(sp)} only</option>
                {/each}
              </select>
            </label>

            <label class="ctrl-item">
              <span>Locked notes</span>
              <select
                class="ctrl-sel"
                value={currentLockedOption(g)}
                disabled={Boolean(grantBusy)}
                data-testid={`app-locked-select-${app.id}`}
                onchange={(e) => {
                  const v = e.currentTarget.value
                  if (v === 'active') return
                  const msg =
                    v === 'off'
                      ? `Locked notes withheld from ${app.label}`
                      : v === '1h'
                        ? `Unlocked Locked notes for ${app.label} (1 hour)`
                        : v === '8h'
                          ? `Unlocked Locked notes for ${app.label} (8 hours)`
                          : `Unlocked Locked notes for ${app.label}`
                  void updateGrant(app.id, { lockedFor: v }, msg)
                }}
              >
                <option value="off">Withheld (default)</option>
                {#if g?.lockedActive && g?.lockedExpires !== 'never'}
                  <option value="active">Unlocked temporarily</option>
                {/if}
                <option value="1h">Unlock for 1 hour</option>
                <option value="8h">Unlock for 8 hours</option>
                <option value="forever">Always allow</option>
              </select>
            </label>

            <label class="ctrl-chk">
              <input
                type="checkbox"
                checked={paused}
                disabled={Boolean(grantBusy)}
                data-testid={`app-pause-toggle-${app.id}`}
                onchange={(e) =>
                  void updateGrant(
                    app.id,
                    { paused: e.currentTarget.checked },
                    e.currentTarget.checked ? `Paused ${app.label}` : `Resumed ${app.label}`
                  )}
              />
              <span>Pause memory access</span>
            </label>

            <label class="ctrl-chk">
              <input
                type="checkbox"
                checked={Boolean(g?.guardSecrets)}
                disabled={Boolean(grantBusy)}
                data-testid={`app-guard-secrets-toggle-${app.id}`}
                onchange={(e) =>
                  void updateGrant(
                    app.id,
                    { guardSecrets: e.currentTarget.checked },
                    e.currentTarget.checked
                      ? `Blocking secret leaks on ${app.label} shell & network tools`
                      : `Secret leak blocking set to warn-only for ${app.label}`
                  )}
              />
              <span>Block secret leaks</span>
            </label>

            {#if onPreviewInSpaces}
              <button
                type="button"
                class="link-btn"
                onclick={() => onPreviewInSpaces?.(app.id)}
              >
                Preview in Spaces →
              </button>
            {/if}
          </div>
        {/if}

        {#if appProbe}
          <p class="app-probe-line" class:ok={appProbe.ok} class:bad={!appProbe.ok} data-testid={`app-probe-result-${app.id}`}>
            {appProbe.summary}
          </p>
        {/if}
      </div>
    {/each}
  </div>
</section>

<style>
  .apps-stage {
    max-width: 1080px;
    margin: 0 auto;
    padding: 1.75rem 1.4rem 3.5rem;
    display: flex;
    flex-direction: column;
    gap: 1.25rem;
  }
  .apps-hd {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 1rem;
    flex-wrap: wrap;
  }
  .apps-hd-text h1 {
    margin: 0 0 0.25rem;
    font-size: 24px;
    font-weight: 700;
    letter-spacing: -0.025em;
  }
  .apps-hd-text p {
    margin: 0;
    font-size: var(--text-body);
    max-width: 64ch;
  }
  .apps-hd-actions {
    display: flex;
    align-items: center;
    gap: 0.55rem;
    flex-wrap: wrap;
  }
  .probe-banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    flex-wrap: wrap;
    padding: 0.65rem 0.9rem;
    background: var(--surf);
    border-left: 2px solid var(--ok);
    font-size: var(--text-sm);
  }
  .probe-banner.bad {
    border-left-color: var(--bad);
  }
  .apps-toolbar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    flex-wrap: wrap;
  }
  .seg {
    display: inline-flex;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 2px;
    gap: 2px;
  }
  .seg button {
    background: transparent;
    border: 0;
    border-radius: 6px;
    padding: 0.34rem 0.75rem;
    font-size: 13.5px;
    color: var(--mut);
    cursor: pointer;
    transition: background-color 140ms var(--ease), color 140ms var(--ease);
  }
  .seg button.on {
    background: var(--amber-soft);
    color: var(--ink);
    font-weight: 600;
  }
  .mcp-copy {
    background: transparent;
    border: 1px solid var(--line);
    border-radius: 7px;
    padding: 0.34rem 0.68rem;
    color: var(--mut);
    font-size: 13px;
    cursor: pointer;
    transition: color 140ms var(--ease), border-color 140ms var(--ease);
  }
  .mcp-copy:hover {
    color: var(--ink);
    border-color: var(--line2);
  }
  .apps-list {
    display: flex;
    flex-direction: column;
    border-top: 1px solid var(--line);
  }
  .app-row {
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
    padding: 1.05rem 0;
    border-bottom: 1px solid var(--line);
  }
  .app-row.paused {
    opacity: 0.78;
  }
  .app-top {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 1rem;
    flex-wrap: wrap;
  }
  .app-ident {
    display: flex;
    flex-direction: column;
    gap: 0.24rem;
    min-width: 0;
    flex: 1;
  }
  .app-title-line {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    flex-wrap: wrap;
    font-size: var(--text-sm);
  }
  .st-dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: var(--mut2);
    flex-shrink: 0;
  }
  .st-dot.live {
    background: var(--ok);
  }
  .st-dot.conn {
    background: var(--amber);
  }
  .st-dot.warn {
    background: var(--bad);
  }
  .app-name {
    margin: 0;
    font-size: 16px;
    font-weight: 600;
    color: var(--ink);
  }
  .app-status {
    color: var(--mut);
    font-weight: 500;
  }
  .app-sub {
    margin: 0;
    font-size: var(--text-sm);
    line-height: 1.48;
  }
  .cfg-path {
    margin: 0;
    font-size: 13px;
    word-break: break-all;
  }
  .app-cta {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    flex-shrink: 0;
  }
  .app-controls {
    display: flex;
    align-items: center;
    gap: 0.85rem 1.25rem;
    flex-wrap: wrap;
    padding-top: 0.2rem;
    font-size: var(--text-sm);
  }
  .ctrl-item {
    display: inline-flex;
    align-items: center;
    gap: 0.42rem;
    color: var(--mut);
  }
  .ctrl-sel {
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: 7px;
    color: var(--ink);
    padding: 0.28rem 0.52rem;
    font: inherit;
    font-size: 13.5px;
    cursor: pointer;
  }
  .ctrl-chk {
    display: inline-flex;
    align-items: center;
    gap: 0.38rem;
    color: var(--ink2);
    cursor: pointer;
  }
  .ctrl-chk input {
    accent-color: var(--amber);
    margin: 0;
  }
  .app-probe-line {
    margin: 0;
    font-size: 13px;
  }
  .btn-pri {
    background: var(--amber);
    color: var(--on-amber);
    border: 0;
    border-radius: 8px;
    padding: 0.42rem 0.85rem;
    font-size: var(--text-sm);
    font-weight: 600;
    cursor: pointer;
  }
  .btn-sec {
    background: transparent;
    color: var(--ink2);
    border: 1px solid var(--line2);
    border-radius: 8px;
    padding: 0.4rem 0.78rem;
    font-size: var(--text-sm);
    cursor: pointer;
    transition: border-color 140ms var(--ease), color 140ms var(--ease);
  }
  .btn-sec:hover:not(:disabled) {
    border-color: var(--amber);
    color: var(--ink);
  }
  .btn-pri:disabled,
  .btn-sec:disabled {
    opacity: 0.55;
    cursor: default;
  }
  .link-btn {
    background: none;
    border: 0;
    padding: 0;
    color: var(--amber);
    font-size: var(--text-sm);
    font-weight: 500;
    cursor: pointer;
  }
  .link-btn:hover {
    text-decoration: underline;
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
</style>
