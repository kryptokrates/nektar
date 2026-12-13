<script lang="ts">
  import type { Brc100WalletState, StageLens, UtilitySheet } from '../lib/types'
  import { fmtSats } from '../lib/format'
  import type { ResolvedTheme } from '../lib/theme'

  interface Props {
    lens: StageLens
    sheet: UtilitySheet
    network?: string
    showOfflineBanner?: boolean
    brc100?: Brc100WalletState
    theme: ResolvedTheme
    onToggleTheme: () => void
    onSelectLens: (next: StageLens) => void
    onToggleSheet: (next: UtilitySheet) => void
  }

  let {
    lens,
    sheet,
    network = 'main',
    showOfflineBanner = false,
    brc100,
    theme,
    onToggleTheme,
    onSelectLens,
    onToggleSheet
  }: Props = $props()

  const tabs: Array<{ id: StageLens; label: string }> = [
    { id: 'lawbook', label: 'Law Book' },
    { id: 'adjudicate', label: 'Adjudicate' },
    { id: 'ledger', label: 'Audit Ledger' },
    { id: 'verify', label: 'Verify' }
  ]

  const readOnlySats = $derived(brc100?.readOnlySats ?? 0)
  const walletConnected = $derived(Boolean(brc100?.connected))
</script>

<header class="hdr">
  <div class="hdr-left">
    <button class="brand" onclick={() => onSelectLens('lawbook')} title="Nektar Robot Judge">
      <span class="brand-mark" aria-hidden="true">⚖</span>
      <span class="brand-name">nektar</span>
      <span class="brand-badge">ROBOT JUDGE</span>
    </button>
    {#if showOfflineBanner}
      <span class="pill warn">offline</span>
    {/if}
  </div>

  <nav class="nav" aria-label="Primary Console Navigation">
    {#each tabs as tab}
      <button
        class="nav-tab"
        class:active={lens === tab.id}
        aria-current={lens === tab.id ? 'page' : undefined}
        onclick={() => onSelectLens(tab.id)}
      >
        {tab.label}
      </button>
    {/each}
  </nav>

  <div class="hdr-right">
    <span class="net-pill" title="Active BSV Network">{network}</span>
    <button
      class="icon-btn"
      class:active={lens === 'metrics'}
      onclick={() => onSelectLens('metrics')}
      title="Node Telemetry"
    >
      Telemetry
    </button>
    <button
      class="wallet-btn"
      class:active={sheet === 'wallet'}
      onclick={() => onToggleSheet('wallet')}
      title="BSV Wallet & SpendGuard"
    >
      <span class="dot" class:on={walletConnected}></span>
      {fmtSats(readOnlySats)}
    </button>
    <button class="icon-btn" onclick={onToggleTheme} title="Toggle Theme">
      {theme === 'dark' ? '☀' : '☾'}
    </button>
    <button
      class="icon-btn"
      class:active={sheet === 'settings'}
      onclick={() => onToggleSheet('settings')}
      title="Node Settings & KILL Switch"
    >
      ⚙
    </button>
  </div>
</header>

<style>
  .hdr {
    position: sticky;
    top: 0;
    z-index: 40;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 1rem;
    padding: 0.65rem 1.25rem;
    background: var(--header-bg);
    backdrop-filter: blur(12px);
    border-bottom: 1px solid var(--line);
  }
  .hdr-left,
  .hdr-right {
    display: flex;
    align-items: center;
    gap: 0.55rem;
  }
  .brand {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    border: 0;
    background: transparent;
    color: var(--ink);
    cursor: pointer;
    padding: 0.2rem 0.4rem;
    border-radius: 8px;
  }
  .brand-mark {
    color: var(--amber);
    font-size: 1.15rem;
  }
  .brand-name {
    font-weight: 700;
    letter-spacing: -0.02em;
    font-size: 1.05rem;
  }
  .brand-badge {
    font-size: 0.62rem;
    font-weight: 700;
    letter-spacing: 0.08em;
    padding: 0.14rem 0.42rem;
    border-radius: 999px;
    background: var(--amber-soft);
    color: var(--amber-hi);
    border: 1px solid var(--amber-line);
  }
  .nav {
    display: flex;
    align-items: center;
    gap: 0.25rem;
    background: var(--surf);
    border: 1px solid var(--line);
    padding: 0.22rem;
    border-radius: 10px;
  }
  .nav-tab {
    border: 0;
    background: transparent;
    color: var(--mut);
    font-size: 0.84rem;
    font-weight: 600;
    padding: 0.42rem 0.85rem;
    border-radius: 7px;
    cursor: pointer;
    transition: background 120ms ease, color 120ms ease;
  }
  .nav-tab:hover {
    color: var(--ink);
    background: var(--hover);
  }
  .nav-tab.active {
    background: var(--amber-soft-hi);
    color: var(--amber-ink);
  }
  .net-pill,
  .pill.warn {
    font-size: 0.7rem;
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.06em;
    padding: 0.22rem 0.5rem;
    border-radius: 999px;
    border: 1px solid var(--line2);
    color: var(--mut);
  }
  .pill.warn {
    color: var(--amber-hi);
    border-color: var(--amber-line);
    background: var(--amber-soft);
  }
  .wallet-btn,
  .icon-btn {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    border: 1px solid var(--line2);
    background: var(--surf);
    color: var(--ink2);
    font-size: 0.78rem;
    font-weight: 600;
    padding: 0.35rem 0.65rem;
    border-radius: 8px;
    cursor: pointer;
  }
  .wallet-btn:hover,
  .icon-btn:hover,
  .wallet-btn.active,
  .icon-btn.active {
    border-color: var(--amber-line);
    color: var(--ink);
    background: var(--surf2);
  }
  .dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: var(--mut2);
  }
  .dot.on {
    background: var(--ok);
  }
  @media (max-width: 820px) {
    .hdr {
      flex-wrap: wrap;
      padding: 0.6rem 0.75rem;
    }
    .nav {
      order: 3;
      width: 100%;
      justify-content: space-between;
    }
    .nav-tab {
      flex: 1;
      text-align: center;
      padding: 0.42rem 0.4rem;
      font-size: 0.78rem;
    }
  }
</style>
