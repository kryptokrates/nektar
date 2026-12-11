<script lang="ts">
  import type { Brc100WalletState, StageLens, UtilitySheet } from '../lib/types'
  import { fmtSatsLabel } from '../lib/copy'
  import { formatFiatApprox } from '../lib/friendlyUx'
  import { fmtSats } from '../lib/format'
  import type { ResolvedTheme } from '../lib/theme'

  interface Props {
    lens: StageLens
    sheet: UtilitySheet
    marketEnabled: boolean
    showOfflineBanner?: boolean
    developerMode?: boolean
    showFiatHints?: boolean
    balanceBumpSats?: number
    liveAgentCount?: number
    undockedCount: number
    brc100?: Brc100WalletState
    brcBusy?: boolean
    theme: ResolvedTheme
    onToggleTheme: () => void
    onSelectLens: (next: StageLens) => void
    onToggleSheet: (next: UtilitySheet) => void
    onOpenPalette: () => void
  }

  let {
    lens,
    sheet,
    marketEnabled,
    showOfflineBanner = false,
    developerMode = false,
    showFiatHints = true,
    balanceBumpSats = 0,
    liveAgentCount = 0,
    undockedCount,
    brc100,
    brcBusy = false,
    theme,
    onToggleTheme,
    onSelectLens,
    onToggleSheet,
    onOpenPalette
  }: Props = $props()

  const walletConnected = $derived(Boolean(brc100?.connected))
  const networkMatched = $derived(Boolean(brc100?.connected && brc100?.networkMatched))
  const readOnlySats = $derived(brc100?.readOnlySats ?? 0)
  const bfingerHandle = $derived(brc100?.bfingerHandle ?? null)
  const brcTitle = $derived.by(() => {
    if (walletConnected && networkMatched) {
      const idPart = bfingerHandle ? `${bfingerHandle} · ` : ''
      const fiatPart = showFiatHints ? ` (${formatFiatApprox(readOnlySats)})` : ''
      return `${idPart}Wallet connected · ${fmtSatsLabel(readOnlySats)}${fiatPart} · Open wallet`
    }
    if (walletConnected) {
      return 'Wallet mode mismatch · Open wallet'
    }
    return 'Wallet not connected · Open wallet'
  })

  const tabs = $derived.by<Array<{ id: StageLens; label: string }>>(() => {
    const base: Array<{ id: StageLens; label: string }> = [
      { id: 'memories', label: 'Notes' },
      { id: 'playground', label: 'Test AI' },
      { id: 'verify', label: 'Check Proof' }
    ]
    if (marketEnabled) base.push({ id: 'market', label: 'Store' })
    return base
  })

  let navEl = $state<HTMLElement | null>(null)
  let indicator = $state<{ left: number; width: number; ready: boolean; animated: boolean }>({
    left: 0,
    width: 0,
    ready: false,
    animated: false
  })
  let hasMeasured = false
  let lastLeft = -1
  let lastWidth = -1

  function measureIndicator(allowAnimate: boolean) {
    if (!navEl) return
    const activeBtn = navEl.querySelector<HTMLButtonElement>('.nav-tab.active')
    if (!activeBtn) {
      if (hasMeasured) {
        hasMeasured = false
        lastLeft = -1
        lastWidth = -1
        indicator = { left: 0, width: 0, ready: false, animated: false }
      }
      return
    }
    const inset = activeBtn.offsetWidth > 48 ? 13 : 6
    const nextLeft = Math.round(activeBtn.offsetLeft + inset)
    const nextWidth = Math.max(14, Math.round(activeBtn.offsetWidth - inset * 2))
    const shouldAnimate = allowAnimate && hasMeasured
    if (hasMeasured && nextLeft === lastLeft && nextWidth === lastWidth) return
    hasMeasured = true
    lastLeft = nextLeft
    lastWidth = nextWidth
    indicator = {
      left: nextLeft,
      width: nextWidth,
      ready: true,
      animated: shouldAnimate
    }
  }

  $effect(() => {
    // Re-measure whenever active tab or tab list changes
    void lens
    void tabs.length
    if (!navEl) return
    measureIndicator(true)
  })

  $effect(() => {
    if (!navEl || typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(() => measureIndicator(false))
    ro.observe(navEl)
    return () => ro.disconnect()
  })
</script>

<header class="hdr">
  <div class="hdr-inner">
    <button type="button" class="brand" onclick={() => onSelectLens('memories')} aria-label="Nektar">
      <svg viewBox="0 0 400 400" width="24" height="24" class="logo" aria-hidden="true">
        <rect width="400" height="400" fill="#221e1d" rx="88" />
        <path
          fill="#f7991b"
          d="M 195 55 C 178 55 164 63 157 80 C 153 100 149 112 143 124 C 136 139 115 158 93 186 C 80 206 73 226 72 250 C 71 277 79 306 98 329 C 117 352 150 372 190 377 C 232 380 255 356 259 322 C 261 296 274 273 296 251 C 310 234 318 210 318 186 C 318 158 312 137 302 120 C 292 102 276 84 260 74 C 245 64 218 55 195 55 Z"
        />
        <circle cx="307" cy="78" r="38" fill="#f7991b" />
        <ellipse cx="163" cy="190" rx="20" ry="21" fill="#221e1d" />
        <ellipse cx="231" cy="190" rx="20" ry="21" fill="#221e1d" />
        <path d="M 150 265.5 C 161 279 176 287 196 288 C 216 287 230 278 243 265" fill="none" stroke="#221e1d" stroke-width="24" stroke-linecap="round" />
      </svg>
      <span class="wordmark">nektar</span>
      {#if showOfflineBanner}
        <span class="offline-label" title="Local notes still save normally while offline">Working offline · notes save locally</span>
      {/if}
    </button>

    <nav class="primary-nav" bind:this={navEl} aria-label="Workspace">
      {#each tabs as tab (tab.id)}
        {@const active = lens === tab.id}
        <button
          type="button"
          class="nav-tab"
          class:active
          class:fallback-line={!indicator.ready}
          aria-current={active ? 'page' : undefined}
          onclick={() => onSelectLens(tab.id)}
        >
          {tab.label}
        </button>
      {/each}
      {#if indicator.ready}
        <span
          class="nav-indicator"
          class:animated={indicator.animated}
          data-testid="nav-indicator"
          style={`transform: translateX(${indicator.left}px); width: ${indicator.width}px;`}
          aria-hidden="true"
        ></span>
      {/if}
    </nav>

    <div class="utils">
      <button
        type="button"
        class="agents-btn"
        class:on={sheet === 'apps'}
        onclick={() => onToggleSheet(sheet === 'apps' ? 'none' : 'apps')}
        aria-label="Connected AI apps"
        title={undockedCount > 0 ? `Connected AI apps (${undockedCount} ready to connect)` : 'Connected AI apps'}
        data-testid="header-agents-btn"
      >
        <span class="ag-dot" class:live={liveAgentCount > 0} class:pending={liveAgentCount === 0 && undockedCount > 0} aria-hidden="true"></span>
        <span>AI Apps</span>
        {#if liveAgentCount > 0}
          <span class="ag-count">{liveAgentCount}</span>
        {:else if undockedCount > 0}
          <span class="ag-count pending">+{undockedCount}</span>
        {/if}
      </button>

      <button
        type="button"
        class="util-pill"
        class:on={sheet === 'wallet'}
        class:connected={walletConnected && networkMatched}
        class:mismatch={walletConnected && !networkMatched}
        class:busy={brcBusy}
        disabled={brcBusy}
        onclick={() => onToggleSheet(sheet === 'wallet' ? 'none' : 'wallet')}
        aria-pressed={sheet === 'wallet'}
        aria-label={brcTitle}
        title={brcTitle}
        data-testid="header-wallet-btn"
      >
        <span class="w-dot" class:ok={walletConnected && networkMatched} class:bad={walletConnected && !networkMatched} aria-hidden="true"></span>
        {#if walletConnected && networkMatched}
          <span class="mono num w-bal" data-testid="header-wallet-balance">{fmtSats(readOnlySats)}s</span>
          {#if balanceBumpSats > 0}
            <span class="w-bump mono num" data-testid="header-wallet-bump">+{fmtSats(balanceBumpSats)}</span>
          {/if}
        {:else}
          <span>Wallet</span>
        {/if}
      </button>

      <button
        type="button"
        class="ico-btn"
        class:on={sheet === 'settings'}
        onclick={() => onToggleSheet(sheet === 'settings' ? 'none' : 'settings')}
        aria-pressed={sheet === 'settings'}
        aria-label="Settings"
        title="Settings"
        data-testid="header-settings-btn"
      >
        <svg viewBox="0 0 24 24" width="16" height="16" aria-hidden="true">
          <path d="M4 6.5h4M12 6.5h8M4 12h10M18 12h2M4 17.5h6M14 17.5h6" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" />
          <circle cx="10" cy="6.5" r="2" fill="none" stroke="currentColor" stroke-width="1.7" />
          <circle cx="16" cy="12" r="2" fill="none" stroke="currentColor" stroke-width="1.7" />
          <circle cx="12" cy="17.5" r="2" fill="none" stroke="currentColor" stroke-width="1.7" />
        </svg>
      </button>

      <button
        type="button"
        class="ico-btn"
        onclick={onToggleTheme}
        aria-label={theme === 'dark' ? 'Switch to light theme' : 'Switch to dark theme'}
        title={theme === 'dark' ? 'Switch to light theme' : 'Switch to dark theme'}
        data-testid="header-theme-btn"
      >
        {#if theme === 'dark'}
          <svg viewBox="0 0 24 24" width="16" height="16" aria-hidden="true">
            <circle cx="12" cy="12" r="4" fill="none" stroke="currentColor" stroke-width="1.7" />
            <path d="M12 2.5v2.2M12 19.3v2.2M4.93 4.93l1.56 1.56M17.51 17.51l1.56 1.56M2.5 12h2.2M19.3 12h2.2M4.93 19.07l1.56-1.56M17.51 6.49l1.56-1.56" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" />
          </svg>
        {:else}
          <svg viewBox="0 0 24 24" width="16" height="16" aria-hidden="true">
            <path d="M20.2 14.4A8.3 8.3 0 0 1 9.6 3.8a8.5 8.5 0 1 0 10.6 10.6Z" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linejoin="round" />
          </svg>
        {/if}
      </button>

      <button
        type="button"
        class="kbd-btn mono"
        onclick={onOpenPalette}
        aria-label="Quick search and actions"
        title="Quick search & actions (⌘K / Ctrl+K)"
        data-testid="header-palette-btn"
      >
        ⌘K
      </button>

      {#if developerMode}
        <button
          type="button"
          class="ico-btn"
          class:on={lens === 'metrics'}
          onclick={() => onSelectLens(lens === 'metrics' ? 'memories' : 'metrics')}
          aria-pressed={lens === 'metrics'}
          aria-label="Metrics & telemetry"
          title="Metrics & telemetry"
        >
          <svg viewBox="0 0 24 24" width="17" height="17" aria-hidden="true">
            <path d="M5.5 19v-5.5M12 19V5M18.5 19v-9" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" />
          </svg>
        </button>
      {/if}
    </div>
  </div>
</header>

<style>
  .hdr {
    position: sticky;
    top: 0;
    z-index: 40;
    background: var(--header-bg);
    backdrop-filter: blur(12px);
    border-bottom: 1px solid var(--line);
  }
  .hdr-inner {
    max-width: 1180px;
    margin: 0 auto;
    height: 56px;
    padding: 0 1.4rem;
    display: grid;
    grid-template-columns: auto minmax(0, 1fr) auto;
    align-items: center;
    gap: 1.25rem;
  }

  .brand {
    display: inline-flex;
    align-items: center;
    gap: 0.5rem;
    background: none;
    border: 0;
    padding: 0.2rem 0;
    color: var(--ink);
    cursor: pointer;
    white-space: nowrap;
    flex-shrink: 0;
    transition: opacity 140ms var(--ease);
  }
  .brand:hover {
    opacity: 0.85;
  }
  .logo {
    border-radius: 6px;
    flex-shrink: 0;
  }
  .wordmark {
    font-size: 17px;
    font-weight: 700;
    letter-spacing: -0.03em;
  }
  .offline-label {
    font-size: 11px;
    color: var(--amber);
    font-weight: 500;
    padding: 0.12rem 0.48rem;
    border-radius: 999px;
    background: var(--amber-soft);
    border: 1px solid var(--amber-line);
  }

  .primary-nav {
    position: relative;
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 0.4rem;
    min-width: 0;
  }

  .nav-tab {
    position: relative;
    display: inline-flex;
    align-items: center;
    height: 56px;
    padding: 0 0.9rem;
    background: none;
    border: 0;
    color: var(--mut);
    font-size: var(--text-body);
    font-weight: 500;
    letter-spacing: -0.01em;
    cursor: pointer;
    white-space: nowrap;
    flex-shrink: 0;
    transition: color 150ms var(--ease);
  }
  .nav-tab:hover {
    color: var(--ink2);
  }
  .nav-tab.active {
    color: var(--ink);
    font-weight: 600;
  }
  .nav-tab.active.fallback-line::after {
    content: '';
    position: absolute;
    left: 0.85rem;
    right: 0.85rem;
    bottom: 0;
    height: 2px;
    background: var(--amber);
    border-radius: 2px 2px 0 0;
  }
  .nav-indicator {
    position: absolute;
    left: 0;
    bottom: 0;
    height: 2px;
    background: var(--amber);
    border-radius: 2px 2px 0 0;
    pointer-events: none;
    will-change: transform, width;
  }
  .nav-indicator.animated {
    transition:
      transform 220ms cubic-bezier(0.22, 1, 0.36, 1),
      width 220ms cubic-bezier(0.22, 1, 0.36, 1);
  }

  .utils {
    display: flex;
    align-items: center;
    gap: 0.4rem;
    flex-shrink: 0;
  }

  .util-pill {
    height: 32px;
    padding: 0 0.65rem;
    display: inline-flex;
    align-items: center;
    gap: 0.38rem;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 8px;
    color: var(--ink2);
    font-size: 13px;
    font-weight: 500;
    cursor: pointer;
    white-space: nowrap;
    flex-shrink: 0;
    transition: background-color 140ms var(--ease), color 140ms var(--ease), border-color 140ms var(--ease);
  }
  .util-pill:hover {
    border-color: var(--line2);
    color: var(--ink);
  }
  .util-pill.on {
    border-color: var(--amber);
    color: var(--amber);
  }
  .util-pill:disabled {
    cursor: wait;
    opacity: 0.55;
  }
  .w-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    border: 1.5px solid var(--mut2);
    flex-shrink: 0;
  }
  .w-dot.ok {
    background: var(--ok);
    border-color: var(--ok);
  }
  .w-dot.bad {
    background: var(--bad);
    border-color: var(--bad);
  }
  .agents-btn {
    height: 32px;
    padding: 0 0.62rem;
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 8px;
    color: var(--ink2);
    font-size: 13px;
    font-weight: 500;
    cursor: pointer;
    white-space: nowrap;
    flex-shrink: 0;
    transition: background-color 140ms var(--ease), color 140ms var(--ease), border-color 140ms var(--ease);
  }
  .agents-btn:hover {
    border-color: var(--line2);
    color: var(--ink);
  }
  .agents-btn.on {
    border-color: var(--amber);
    color: var(--amber);
  }
  .ag-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--mut2);
    flex-shrink: 0;
  }
  .ag-dot.live {
    background: var(--ok);
  }
  .ag-dot.pending {
    background: var(--amber);
  }
  .ag-count {
    font-size: 12px;
    color: var(--ok);
    font-weight: 600;
    font-variant-numeric: tabular-nums;
  }
  .ag-count.pending {
    color: var(--amber);
  }
  .ico-btn {
    position: relative;
    width: 34px;
    height: 34px;
    display: grid;
    place-items: center;
    background: transparent;
    border: 1px solid transparent;
    border-radius: 8px;
    color: var(--mut);
    cursor: pointer;
    flex-shrink: 0;
    transition: background-color 140ms var(--ease), color 140ms var(--ease), border-color 140ms var(--ease);
  }
  .ico-btn:hover {
    background: var(--surf);
    color: var(--ink);
  }
  .ico-btn.on {
    background: var(--surf);
    border-color: var(--line2);
    color: var(--amber);
  }
  .kbd-btn {
    height: 28px;
    padding: 0 0.48rem;
    margin-left: 0.25rem;
    background: transparent;
    border: 1px solid var(--line);
    border-radius: 6px;
    color: var(--mut2);
    font-size: 12px;
    cursor: pointer;
    white-space: nowrap;
    flex-shrink: 0;
    transition: color 140ms var(--ease), border-color 140ms var(--ease);
  }
  .kbd-btn:hover {
    color: var(--ink);
    border-color: var(--line2);
  }
  .w-bal {
    font-size: 12.5px;
    font-weight: 600;
    color: var(--ink);
  }
  .w-bump {
    font-size: 11px;
    font-weight: 700;
    color: var(--ok);
    background: var(--ok-soft);
    border-radius: 999px;
    padding: 0.04rem 0.35rem;
    margin-left: 0.1rem;
    animation: wallet-bump-pop 280ms cubic-bezier(0.22, 1, 0.36, 1);
  }
  @keyframes wallet-bump-pop {
    0% {
      opacity: 0;
      transform: translateY(3px) scale(0.86);
    }
    70% {
      opacity: 1;
      transform: translateY(-1px) scale(1.06);
    }
    100% {
      opacity: 1;
      transform: translateY(0) scale(1);
    }
  }
  @media (prefers-reduced-motion: reduce) {
    .nav-indicator.animated {
      transition: none;
    }
    .w-bump {
      animation: none;
    }
  }

  @media (max-width: 720px) {
    .hdr-inner {
      height: auto;
      grid-template-columns: auto auto;
      grid-template-rows: 48px 42px;
      gap: 0;
      padding: 0 1rem;
    }
    .primary-nav {
      grid-column: 1 / -1;
      grid-row: 2;
      justify-content: flex-start;
      gap: 0.15rem;
      border-top: 1px solid var(--line);
      overflow-x: auto;
      scrollbar-width: none;
    }
    .primary-nav::-webkit-scrollbar {
      display: none;
    }
    .nav-tab {
      height: 42px;
      padding: 0 0.52rem;
      font-size: 13.5px;
    }
    .utils {
      justify-self: end;
    }
    .kbd-btn {
      display: none;
    }
  }
  @media (max-width: 520px) {
    .hdr-inner {
      padding: 0 0.65rem;
    }
    .utils {
      gap: 0.2rem;
    }
    .util-pill {
      padding: 0 0.45rem;
      font-size: 12px;
    }
    .ico-btn {
      width: 29px;
      height: 29px;
    }
    .util-lbl {
      display: none;
    }
  }
</style>
