<script lang="ts">
  import { DropdownMenu } from 'bits-ui'
  import {
    Activity,
    Check,
    ChevronDown,
    Lock,
    MoreHorizontal,
    Moon,
    Plus,
    Search,
    Settings,
    ShieldCheck,
    ShoppingBag,
    Sun,
    Upload,
    Wallet
  } from '../lib/icons'
  import type { Brc100WalletState, SpendSafetySummary, StageLens, UtilitySheet } from '../lib/types'
  import type { ResolvedTheme, ThemePreference } from '../lib/theme'
  import { formatFiatApprox } from '../lib/friendlyUx'

  interface Props {
    lens: StageLens
    activeLedger: string
    knownLedgers: string[]
    showOfflineBanner?: boolean
    brc100?: Brc100WalletState
    spendSafety?: SpendSafetySummary
    theme: ResolvedTheme
    themePref: ThemePreference
    onChangeTheme: (pref: ThemePreference) => void
    onSelectLens: (next: StageLens) => void
    onChangeLedger: (next: string) => void
    onCreateLedger: () => void
    onImportZip: () => void
    onOpenCommand: () => void
    onToggleSheet: (next: UtilitySheet) => void
    onOpenSafety?: () => void
    onOpenStore: () => void
    onOpenVaults: () => void
  }

  let {
    lens,
    activeLedger,
    knownLedgers,
    showOfflineBanner = false,
    brc100,
    spendSafety,
    theme,
    themePref,
    onChangeTheme,
    onSelectLens,
    onChangeLedger,
    onCreateLedger,
    onImportZip,
    onOpenCommand,
    onToggleSheet,
    onOpenSafety,
    onOpenStore,
    onOpenVaults
  }: Props = $props()

  const tabs: Array<{ id: StageLens; label: string }> = [
    { id: 'lawbook', label: 'Rules' },
    { id: 'adjudicate', label: 'Check' },
    { id: 'ledger', label: 'History' },
    { id: 'verify', label: 'Verify' },
    { id: 'brain', label: 'Brain' }
  ]

  function prettyRulebookName(slug: string): string {
    if (!slug || slug === 'default') return 'Default Rulebook'
    return slug
      .split(/[-_]+/)
      .filter(Boolean)
      .map((s) => s.charAt(0).toUpperCase() + s.slice(1))
      .join(' ')
  }

  const allRulebooks = $derived(Array.from(new Set([activeLedger, 'default', ...knownLedgers])))
  const balanceHint = $derived(formatFiatApprox(brc100?.readOnlySats ?? 0))
  const vaultAlertCount = $derived(
    (spendSafety?.pendingEscalations ?? 0) +
      (spendSafety?.uncertainCount ?? 0) +
      (spendSafety?.frozenCount ?? 0)
  )
</script>

<header class="sticky top-0 z-40 border-b border-[var(--line)] bg-[var(--header-bg)] backdrop-blur-md">
  <div class="mx-auto flex max-w-[960px] flex-wrap items-center justify-between gap-3 px-4 py-3 sm:px-8">
    <!-- Brand + Quiet Rulebook Switcher -->
    <div class="flex items-center gap-3 min-w-0">
      <button
        type="button"
        onclick={() => onSelectLens('lawbook')}
        class="inline-flex items-center gap-2 border-0 bg-transparent p-1 text-[var(--ink)] cursor-pointer rounded-lg hover:bg-[var(--surf2)] transition-colors duration-150"
      >
        <img
          src="/logo.svg"
          alt=""
          width="28"
          height="28"
          class="h-7 w-7 rounded-lg shrink-0"
        />
        <span class="text-[18px] font-bold tracking-tight">nektar</span>
      </button>

      <span class="h-4 w-px bg-[var(--line2)] hidden sm:inline-block" aria-hidden="true"></span>

      <DropdownMenu.Root>
        <DropdownMenu.Trigger
          aria-label="Switch Rulebook"
          class="inline-flex h-9 max-w-[200px] items-center gap-1.5 rounded-xl border border-[var(--line)] bg-[var(--surf)] px-3 text-[13px] font-medium text-[var(--ink2)] hover:bg-[var(--surf2)] hover:text-[var(--ink)] cursor-pointer transition-colors duration-150"
        >
          <span class="truncate">{prettyRulebookName(activeLedger)}</span>
          <ChevronDown size={14} class="shrink-0 text-[var(--mut)]" />
        </DropdownMenu.Trigger>
        <DropdownMenu.Portal>
          <DropdownMenu.Content
            sideOffset={6}
            align="start"
            class="z-50 min-w-[230px] rounded-xl border border-[var(--line2)] bg-[var(--popover-bg)] p-1.5 text-[var(--ink)] shadow-[var(--shadow-pop)]"
          >
            <div class="px-2.5 py-1.5 text-[13px] font-medium text-[var(--mut)]">Your Rulebooks</div>
            {#each allRulebooks as rb}
              <DropdownMenu.Item
                onSelect={() => onChangeLedger(rb)}
                class="flex items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-[14px] text-[var(--ink)] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
              >
                <span class="truncate">{prettyRulebookName(rb)}</span>
                {#if rb === activeLedger}
                  <Check size={15} class="text-[var(--amber)] shrink-0" />
                {/if}
              </DropdownMenu.Item>
            {/each}
            <DropdownMenu.Separator class="my-1.5 h-px bg-[var(--line)]" />
            <DropdownMenu.Item
              onSelect={onCreateLedger}
              class="flex items-center gap-2 rounded-lg px-2.5 py-2 text-[14px] text-[var(--ink)] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
            >
              <Plus size={15} class="text-[var(--amber)]" />
              <span>New Rulebook</span>
            </DropdownMenu.Item>
            <DropdownMenu.Item
              onSelect={onImportZip}
              class="flex items-center gap-2 rounded-lg px-2.5 py-2 text-[14px] text-[var(--ink)] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
            >
              <Upload size={15} class="text-[var(--mut)]" />
              <span>Import .zip Rulebook</span>
            </DropdownMenu.Item>
          </DropdownMenu.Content>
        </DropdownMenu.Portal>
      </DropdownMenu.Root>

      {#if showOfflineBanner}
        <span class="rounded-full bg-[var(--amber-soft)] border border-[var(--amber-line)] px-2.5 py-0.5 text-[13px] font-medium text-[var(--amber-ink)]">
          Offline
        </span>
      {/if}
    </div>

    <!-- 4 Calm Primary Tabs -->
    <nav
      aria-label="Primary Navigation"
      class="order-3 flex w-full items-center gap-1 rounded-xl border border-[var(--line)] bg-[var(--surf2)] p-1 sm:order-none sm:w-auto"
    >
      {#each tabs as tab}
        <button
          type="button"
          aria-current={lens === tab.id ? 'page' : undefined}
          onclick={() => onSelectLens(tab.id)}
          class="flex-1 sm:flex-initial rounded-lg px-3.5 py-1.5 text-[14px] font-medium cursor-pointer transition-colors duration-150 {lens === tab.id
            ? 'bg-[var(--surf)] text-[var(--ink)] shadow-xs'
            : 'bg-transparent text-[var(--mut)] hover:text-[var(--ink)]'}"
        >
          {tab.label}
        </button>
      {/each}
    </nav>

    <!-- Quiet Right Controls: Search (⌘K) + More Menu -->
    <div class="flex items-center gap-1.5">
      <button
        type="button"
        onclick={onOpenCommand}
        aria-label="Quick search"
        title="Quick jump (Ctrl+K)"
        class="inline-flex h-9 items-center gap-2 rounded-xl border border-[var(--line)] bg-[var(--surf)] px-2.5 text-[13px] text-[var(--mut)] hover:bg-[var(--surf2)] hover:text-[var(--ink)] cursor-pointer transition-colors duration-150"
      >
        <Search size={15} />
        <span class="hidden md:inline">⌘K</span>
      </button>

      <DropdownMenu.Root>
        <DropdownMenu.Trigger
          aria-label="More options"
          class="relative inline-flex h-9 w-9 items-center justify-center rounded-xl border border-[var(--line)] bg-[var(--surf)] text-[var(--mut)] hover:bg-[var(--surf2)] hover:text-[var(--ink)] cursor-pointer transition-colors duration-150"
        >
          <MoreHorizontal size={18} />
          {#if vaultAlertCount > 0}
            <span
              aria-label={`${vaultAlertCount} spend safety alert(s)`}
              class="absolute -right-0.5 -top-0.5 h-2.5 w-2.5 rounded-full bg-[var(--amber)] ring-2 ring-[var(--surf)]"
            ></span>
          {/if}
        </DropdownMenu.Trigger>
        <DropdownMenu.Portal>
          <DropdownMenu.Content
            sideOffset={6}
            align="end"
            class="z-50 min-w-[240px] rounded-xl border border-[var(--line2)] bg-[var(--popover-bg)] p-1.5 text-[var(--ink)] shadow-[var(--shadow-pop)]"
          >
            <DropdownMenu.Item
              onSelect={() => onToggleSheet('settings')}
              class="flex items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-[14px] font-medium text-[var(--ink)] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
            >
              <span class="flex items-center gap-2.5">
                <Settings size={15} class="text-[var(--amber)]" />
                <span>Settings</span>
              </span>
              {#if vaultAlertCount > 0}
                <span class="rounded-full bg-[var(--amber-soft)] border border-[var(--amber-line)] px-2 py-0.5 text-[11.5px] font-semibold text-[var(--amber-ink)] num">
                  {vaultAlertCount}
                </span>
              {/if}
            </DropdownMenu.Item>

            <DropdownMenu.Separator class="my-1.5 h-px bg-[var(--line)]" />

            <DropdownMenu.Item
              onSelect={() => onOpenSafety?.()}
              class="flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-[14px] text-[var(--ink)] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
            >
              <ShieldCheck size={15} class="text-[var(--mut)]" />
              <span>Safety Rules</span>
            </DropdownMenu.Item>

            <DropdownMenu.Item
              onSelect={() => onToggleSheet('wallet')}
              class="flex items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-[14px] text-[var(--ink)] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
            >
              <span class="flex items-center gap-2.5">
                <Wallet size={15} class="text-[var(--mut)]" />
                <span>Wallet &amp; Balance</span>
              </span>
              <span class="text-[13px] text-[var(--mut)] num">{balanceHint}</span>
            </DropdownMenu.Item>

            <DropdownMenu.Item
              onSelect={onOpenVaults}
              class="flex items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-[14px] text-[var(--ink)] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
            >
              <span class="flex items-center gap-2.5">
                <Lock size={15} class="text-[var(--mut)]" />
                <span>Spending Limits</span>
              </span>
              {#if vaultAlertCount > 0}
                <span class="rounded-full bg-[var(--amber-soft)] border border-[var(--amber-line)] px-2 py-0.5 text-[11.5px] font-semibold text-[var(--amber-ink)] num">
                  {vaultAlertCount}
                </span>
              {:else if (spendSafety?.vaultCount ?? 0) > 0}
                <span class="text-[12.5px] text-[var(--mut)] num">{spendSafety?.vaultCount}</span>
              {/if}
            </DropdownMenu.Item>

            <DropdownMenu.Item
              onSelect={onOpenStore}
              class="flex items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-[14px] text-[var(--ink)] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
            >
              <span class="flex items-center gap-2.5">
                <ShoppingBag size={15} class="text-[var(--mut)]" />
                <span>Rulebook Store</span>
              </span>
            </DropdownMenu.Item>

            <DropdownMenu.Item
              onSelect={() => onSelectLens('metrics')}
              class="flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-[14px] text-[var(--ink)] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
            >
              <Activity size={15} class="text-[var(--mut)]" />
              <span>System Status</span>
            </DropdownMenu.Item>

            <DropdownMenu.Separator class="my-1.5 h-px bg-[var(--line)]" />

            <DropdownMenu.Item
              onSelect={() => onChangeTheme(theme === 'dark' ? 'light' : 'dark')}
              class="flex items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-[14px] text-[var(--ink)] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
            >
              <span class="flex items-center gap-2.5">
                {#if theme === 'dark'}
                  <Sun size={15} class="text-[var(--amber)]" />
                  <span>Switch to Light Mode</span>
                {:else}
                  <Moon size={15} class="text-[var(--mut)]" />
                  <span>Switch to Dark Mode</span>
                {/if}
              </span>
              <span class="text-[13px] text-[var(--mut)] capitalize">{themePref}</span>
            </DropdownMenu.Item>
          </DropdownMenu.Content>
        </DropdownMenu.Portal>
      </DropdownMenu.Root>
    </div>
  </div>
</header>
