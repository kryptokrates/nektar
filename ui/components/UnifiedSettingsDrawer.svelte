<script lang="ts">
  import { Link2, Lock, Settings, ShieldCheck, ShoppingBag, Wallet } from '../lib/icons'
  import type { State } from '../lib/types'
  import type { ResolvedTheme, ThemePreference } from '../lib/theme'
  import { companionApi, type CompanionStatus } from '../lib/companionApi'
  import SideDrawer from './ui/SideDrawer.svelte'
  import SettingsSheet from './SettingsSheet.svelte'
  import WalletSheet from './WalletSheet.svelte'
  import ILangProtocolPanel from './ILangProtocolPanel.svelte'
  import SpendVaultsDrawer from './SpendVaultsDrawer.svelte'
  import StoreDrawer from './StoreDrawer.svelte'
  import SyncDevicesPanel from './SyncDevicesPanel.svelte'

  export type SettingsTab = 'general' | 'sync' | 'safety' | 'wallet' | 'spending' | 'store'

  interface Props {
    open: boolean
    tab: SettingsTab
    onOpenChange: (open: boolean) => void
    onChangeTab: (tab: SettingsTab) => void
    s: State | null
    live: boolean
    activeLedger: string
    liveTick?: number
    themePref: ThemePreference
    resolvedTheme: ResolvedTheme
    onChangeTheme: (pref: ThemePreference) => void
    onRefresh: () => Promise<void>
    onToast: (msg: string, isErr?: boolean) => void
    onConfirm: (title: string, detail: string) => Promise<boolean>
    onOpenMetrics: () => void
    onOpenPasses: () => void
    onOpenBrain: () => void
    onTestModeInCheck: (mode: string) => void
    onImportedRulebook: (shard: string) => void
    onUpdatedVaults: () => void
  }

  let {
    open = $bindable(),
    tab = $bindable('general'),
    onOpenChange,
    onChangeTab,
    s,
    live,
    activeLedger,
    liveTick = 0,
    themePref,
    resolvedTheme,
    onChangeTheme,
    onRefresh,
    onToast,
    onConfirm,
    onOpenMetrics,
    onOpenPasses,
    onOpenBrain,
    onTestModeInCheck,
    onImportedRulebook,
    onUpdatedVaults
  }: Props = $props()

  let companionStatus = $state<CompanionStatus | null>(null)

  async function refreshCompanionStatus() {
    try {
      companionStatus = await companionApi.status()
    } catch {
      companionStatus = null
    }
  }

  $effect(() => {
    if (open && tab === 'safety') {
      void refreshCompanionStatus()
    }
  })

  const spendingAlertCount = $derived(
    (s?.spendSafety?.pendingEscalations ?? 0) +
      (s?.spendSafety?.uncertainCount ?? 0) +
      (s?.spendSafety?.frozenCount ?? 0)
  )

  const TABS: Array<{ id: SettingsTab; label: string }> = [
    { id: 'general', label: 'General' },
    { id: 'sync', label: 'Sync' },
    { id: 'safety', label: 'Safety' },
    { id: 'wallet', label: 'Wallet' },
    { id: 'spending', label: 'Spending' },
    { id: 'store', label: 'Store' }
  ]

  const drawerMeta = $derived.by(() => {
    switch (tab) {
      case 'sync':
        return {
          title: 'Settings',
          description: 'Pair laptops for automatic, end-to-end encrypted multi-device sync (0 sats).'
        }
      case 'safety':
        return {
          title: 'Settings',
          description: 'Turn on built-in protections or add custom never-do rules.'
        }
      case 'wallet':
        return {
          title: 'Settings',
          description: 'Manage your connected BSV Desktop wallet and balance.'
        }
      case 'spending':
        return {
          title: 'Settings',
          description: 'Set spending caps and approval rules for your assistants.'
        }
      case 'store':
        return {
          title: 'Settings',
          description: 'Browse, import, or publish ready-made Rulebooks.'
        }
      default:
        return {
          title: 'Settings',
          description: 'Appearance, backups, safety controls, wallet, and spending limits — all in one place.'
        }
    }
  })
</script>

<SideDrawer
  bind:open
  {onOpenChange}
  title={drawerMeta.title}
  description={drawerMeta.description}
  widthClass="max-w-[720px]"
>
  <div class="space-y-5">
    <!-- Single Unified Section Bar -->
    <nav
      aria-label="Settings sections"
      class="flex flex-wrap items-center gap-1 rounded-xl border border-[var(--line)] bg-[var(--surf2)] p-1"
    >
      {#each TABS as t (t.id)}
        <button
          type="button"
          onclick={() => onChangeTab(t.id)}
          class="relative inline-flex flex-1 min-w-[84px] items-center justify-center gap-1.5 rounded-lg px-3 py-1.5 text-[13.5px] font-medium cursor-pointer transition-colors duration-150 {tab === t.id
            ? 'bg-[var(--surf)] text-[var(--ink)] shadow-xs'
            : 'bg-transparent text-[var(--mut)] hover:text-[var(--ink)]'}"
        >
          {#if t.id === 'general'}
            <Settings size={14} />
          {:else if t.id === 'sync'}
            <Link2 size={14} />
          {:else if t.id === 'safety'}
            <ShieldCheck size={14} />
          {:else if t.id === 'wallet'}
            <Wallet size={14} />
          {:else if t.id === 'spending'}
            <Lock size={14} />
          {:else}
            <ShoppingBag size={14} />
          {/if}
          <span>{t.label}</span>
          {#if t.id === 'spending' && spendingAlertCount > 0}
            <span class="rounded-full bg-[var(--amber)] px-1.5 py-0.2 text-[10.5px] font-bold text-[var(--on-amber)] num">
              {spendingAlertCount}
            </span>
          {/if}
        </button>
      {/each}
    </nav>

    <!-- Active Section Content -->
    {#if tab === 'general'}
      {#if s}
        <SettingsSheet
          {s}
          {live}
          pulse={null}
          marketEnabled={false}
          complianceMode={true}
          developerMode={false}
          showFiatHints={true}
          {themePref}
          {resolvedTheme}
          {onChangeTheme}
          {onRefresh}
          {onToast}
          {onConfirm}
          onOpenMetrics={() => {
            onOpenChange(false)
            onOpenMetrics()
          }}
          onOpenWallet={() => onChangeTab('wallet')}
        />
      {/if}
    {:else if tab === 'sync'}
      <SyncDevicesPanel {onToast} {onConfirm} onRefreshParent={onRefresh} />
    {:else if tab === 'safety'}
      <ILangProtocolPanel
        ledger={activeLedger}
        selectedSpace="personal"
        status={companionStatus}
        onRefreshCompanion={refreshCompanionStatus}
        onOpenVaults={() => onChangeTab('spending')}
        onOpenPasses={() => {
          onOpenChange(false)
          onOpenPasses()
        }}
        onOpenDoors={() => {
          onOpenChange(false)
          onOpenBrain()
        }}
        onTestModeInCheck={(mode) => {
          onOpenChange(false)
          onTestModeInCheck(mode)
        }}
      />
    {:else if tab === 'wallet'}
      {#if s}
        <WalletSheet
          {s}
          marketEnabled={false}
          developerMode={false}
          showFiatHints={true}
          {onRefresh}
          {onToast}
          {onConfirm}
          onOpenSettings={() => onChangeTab('general')}
          onOpenVaults={() => onChangeTab('spending')}
        />
      {/if}
    {:else if tab === 'spending'}
      <SpendVaultsDrawer
        open={open && tab === 'spending'}
        {onOpenChange}
        ledger={activeLedger}
        {liveTick}
        defaultAgentPubKey={s?.treasury?.brc100?.identityPubKey || ''}
        embedded={true}
        onUpdated={onUpdatedVaults}
      />
    {:else if tab === 'store'}
      <StoreDrawer
        open={open && tab === 'store'}
        {onOpenChange}
        {activeLedger}
        embedded={true}
        onImportedRulebook={(sh) => {
          onOpenChange(false)
          onImportedRulebook(sh)
        }}
      />
    {/if}
  </div>
</SideDrawer>
