<script lang="ts">
  import { onDestroy, onMount } from 'svelte'
  import { Toaster, toast } from 'svelte-sonner'
  import type { StageLens, State, UtilitySheet } from './lib/types'
  import type { AccessPassRecord } from './lib/judgeApi'
  import { importLawBookZip } from './lib/judgeApi'
  import { buildLensHref, parseAppRoute } from './lib/router'
  import {
    fetchAuthMode,
    registerOperatorPrompter,
    unlockLoopbackBrc100,
    type AuthModeInfo
  } from './lib/api'
  import {
    applyTheme,
    initTheme,
    subscribeSystemTheme,
    type ResolvedTheme,
    type ThemePreference
  } from './lib/theme'
  import './lib/appTheme.css'
  import AuthGate from './components/AuthGate.svelte'
  import HeaderBar from './components/HeaderBar.svelte'
  import LawBookView from './components/LawBookView.svelte'
  import AdjudicateView from './components/AdjudicateView.svelte'
  import AuditLedgerView from './components/AuditLedgerView.svelte'
  import VerifyView from './components/VerifyView.svelte'
  import BrainView from './components/BrainView.svelte'
  import OperatorModal from './components/OperatorModal.svelte'
  import SettingsSheet from './components/SettingsSheet.svelte'
  import WalletSheet from './components/WalletSheet.svelte'
  import TelemetryDashboard from './components/TelemetryDashboard.svelte'
  import StoreDrawer from './components/StoreDrawer.svelte'
  import SpendVaultsDrawer from './components/SpendVaultsDrawer.svelte'
  import SideDrawer from './components/ui/SideDrawer.svelte'
  import ModalDialog from './components/ui/ModalDialog.svelte'
  import Button from './components/ui/Button.svelte'
  import CommandPalette from './components/ui/CommandPalette.svelte'

  const initialTheme = initTheme()
  let themePref = $state<ThemePreference>(initialTheme.pref)
  let resolvedTheme = $state<ResolvedTheme>(initialTheme.resolved)

  function setThemePref(next: ThemePreference) {
    themePref = next
    resolvedTheme = applyTheme(next)
  }

  let s = $state<State | null>(null)
  let needsAuth = $state(false)
  let authMode = $state<AuthModeInfo | null>(null)
  let showOfflineBanner = $state(false)

  let lens = $state<StageLens>('lawbook')
  let activeLedger = $state('default')
  let sheet = $state<UtilitySheet>('none')
  let storeOpen = $state(false)
  let vaultsOpen = $state(false)
  let liveTick = $state(0)
  let commandOpen = $state(false)
  let newRulebookOpen = $state(false)
  let newRulebookInput = $state('')

  let openAddTrigger = $state(0)
  let openPassesTrigger = $state(0)
  let verifyToken = $state('')
  let verifyBundleJSON = $state('')
  let replayQueryAtom = $state('')
  let replayAtAnchor = $state<number | undefined>(undefined)
  let checkPass = $state<AccessPassRecord | null>(null)
  let checkILangMode = $state('')
  let globalImportInput: HTMLInputElement | null = $state(null)

  let opModalMode = $state<'none' | 'token' | 'confirm'>('none')
  let opModalTitle = $state('')
  let opModalReason = $state('')
  let opModalResolve: ((tok: string | null) => void) | null = null
  let confirmResolve: ((ok: boolean) => void) | null = null

  function requestConfirm(title: string, detail: string): Promise<boolean> {
    opModalTitle = title
    opModalReason = detail
    opModalMode = 'confirm'
    return new Promise<boolean>((resolve) => {
      confirmResolve = resolve
    })
  }

  function navigateLens(next: StageLens, push = true) {
    lens = next
    sheet = 'none'
    if (push && typeof window !== 'undefined') {
      const href = buildLensHref(next, activeLedger)
      if (window.location.pathname + window.location.search !== href) {
        window.history.pushState({}, '', href)
      }
    }
  }

  function toggleSheet(next: UtilitySheet) {
    sheet = sheet === next ? 'none' : next
  }

  function applyLocationRoute() {
    if (typeof window === 'undefined') return
    const r = parseAppRoute(window.location.pathname, window.location.search, window.location.hash)
    if (r.kind === 'verify') {
      lens = 'verify'
      if (r.token) verifyToken = r.token
      return
    }
    if (r.kind === 'brain') {
      lens = 'brain'
      return
    }
    if (r.kind === 'metrics') {
      lens = 'metrics'
      return
    }
    lens = r.kind
    if (r.shard) activeLedger = r.shard
  }

  async function loadState() {
    try {
      const r = await fetch('/state')
      if (r.status === 401 || r.status === 403) {
        needsAuth = true
        authMode = await fetchAuthMode()
        return
      }
      if (!r.ok) {
        showOfflineBanner = true
        return
      }
      s = (await r.json()) as State
      needsAuth = false
      showOfflineBanner = false
    } catch {
      showOfflineBanner = true
    }
  }

  function handleGlobalKeydown(e: KeyboardEvent) {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault()
      commandOpen = !commandOpen
    }
  }

  async function handleGlobalImportZip(e: Event) {
    const file = (e.currentTarget as HTMLInputElement).files?.[0]
    if (!file) return
    try {
      const buf = new Uint8Array(await file.arrayBuffer())
      let bin = ''
      for (let i = 0; i < buf.length; i++) bin += String.fromCharCode(buf[i])
      const res = await importLawBookZip(activeLedger, btoa(bin))
      toast.success(`Imported ${res.importedFacts} facts and ${res.importedRules} rules`)
      activeLedger = res.shard
      navigateLens('lawbook')
      await loadState()
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      ;(e.currentTarget as HTMLInputElement).value = ''
    }
  }

  function createRulebook() {
    const clean = newRulebookInput
      .trim()
      .toLowerCase()
      .replace(/[^a-z0-9_-]+/g, '-')
      .replace(/^-+|-+$/g, '')
    if (!clean) return
    activeLedger = clean
    newRulebookInput = ''
    newRulebookOpen = false
    navigateLens('lawbook')
    toast.success(`Switched to "${clean}"`)
  }

  let unsubSysTheme: (() => void) | null = null
  let eventSource: EventSource | null = null

  function connectLiveEvents() {
    if (typeof window === 'undefined' || typeof EventSource === 'undefined') return
    if (eventSource) return
    try {
      const es = new EventSource('/events')
      es.onmessage = (ev) => {
        try {
          const parsed = JSON.parse(ev.data || '{}') as { event?: string }
          const kind = parsed.event || ''
          if (!kind || kind === 'connected') return
          liveTick += 1
          if (
            kind.startsWith('brc181_') ||
            kind.startsWith('vault_') ||
            kind === 'kill_switch' ||
            kind === 'policy_updated'
          ) {
            void loadState()
          }
        } catch {}
      }
      es.onerror = () => {
        // Browser EventSource auto-reconnects calmly
      }
      eventSource = es
    } catch {}
  }

  onMount(() => {
    registerOperatorPrompter((reason) => {
      opModalTitle = 'Authorization Required'
      opModalReason = reason
      opModalMode = 'token'
      return new Promise<string | null>((resolve) => {
        opModalResolve = resolve
      })
    })
    applyLocationRoute()
    unsubSysTheme = subscribeSystemTheme(() => {
      if (themePref === 'system') resolvedTheme = applyTheme('system')
    })
    window.addEventListener('popstate', applyLocationRoute)
    window.addEventListener('keydown', handleGlobalKeydown)
    void (async () => {
      authMode = await fetchAuthMode()
      if (authMode?.authRequired && authMode.loopbackBrc100) {
        await unlockLoopbackBrc100({ auto: true })
      }
      await loadState()
      if (!needsAuth) {
        connectLiveEvents()
      }
    })()
  })

  onDestroy(() => {
    unsubSysTheme?.()
    eventSource?.close()
    eventSource = null
    if (typeof window !== 'undefined') {
      window.removeEventListener('popstate', applyLocationRoute)
      window.removeEventListener('keydown', handleGlobalKeydown)
    }
  })

  const knownLedgers = $derived.by(() => {
    const names = (s?.repos ?? []).map((rp) => rp.repo).filter(Boolean)
    return names.length > 0 ? names : ['default']
  })
</script>

<svelte:head>
  <title>nektar · Rulebook &amp; Decision Checker</title>
</svelte:head>

<Toaster position="bottom-right" theme={resolvedTheme} richColors />

<input
  bind:this={globalImportInput}
  type="file"
  accept=".zip"
  class="hidden"
  onchange={handleGlobalImportZip}
/>

{#if needsAuth}
  <AuthGate
    {authMode}
    onUnlocked={() => {
      needsAuth = false
      void loadState()
      connectLiveEvents()
    }}
  />
{:else}
  <div class="min-h-screen bg-[var(--bg)] text-[var(--ink)] flex flex-col">
    <HeaderBar
      {lens}
      {activeLedger}
      {knownLedgers}
      {showOfflineBanner}
      brc100={s?.treasury?.brc100}
      spendSafety={s?.spendSafety}
      theme={resolvedTheme}
      {themePref}
      onChangeTheme={setThemePref}
      onSelectLens={(next) => navigateLens(next)}
      onChangeLedger={(next) => {
        activeLedger = next
        replayQueryAtom = ''
        replayAtAnchor = undefined
        checkILangMode = ''
      }}
      onCreateLedger={() => (newRulebookOpen = true)}
      onImportZip={() => globalImportInput?.click()}
      onOpenCommand={() => (commandOpen = true)}
      onToggleSheet={toggleSheet}
      onOpenStore={() => (storeOpen = true)}
      onOpenVaults={() => (vaultsOpen = true)}
    />

    <main class="flex-1">
      {#if lens === 'lawbook'}
        <LawBookView
          ledger={activeLedger}
          {knownLedgers}
          {openAddTrigger}
          {openPassesTrigger}
          onChangeLedger={(next) => (activeLedger = next)}
          onGoToCheck={(pass) => {
            checkPass = pass ?? null
            replayQueryAtom = ''
            replayAtAnchor = undefined
            navigateLens('adjudicate')
          }}
          onOpenStore={() => (storeOpen = true)}
          onCreateLedger={() => (newRulebookOpen = true)}
        />
      {:else if lens === 'adjudicate'}
        <AdjudicateView
          ledger={activeLedger}
          {liveTick}
          initialQueryAtom={replayQueryAtom}
          initialAtAnchor={replayAtAnchor}
          initialPass={checkPass}
          initialILangMode={checkILangMode}
          onRefreshState={loadState}
          onOpenVaults={() => (vaultsOpen = true)}
          onSendToVerify={(bundleJSON) => {
            verifyBundleJSON = bundleJSON
            navigateLens('verify')
          }}
        />
      {:else if lens === 'ledger'}
        <AuditLedgerView
          ledger={activeLedger}
          {liveTick}
          spendSafety={s?.spendSafety}
          onRefreshState={loadState}
          onOpenVaults={() => (vaultsOpen = true)}
          onReplayAtDate={(queryAtom, atAnchor) => {
            replayQueryAtom = queryAtom
            replayAtAnchor = atAnchor
            navigateLens('adjudicate')
          }}
        />
      {:else if lens === 'verify'}
        <VerifyView initialToken={verifyToken} initialBundleJSON={verifyBundleJSON} />
      {:else if lens === 'brain'}
        <BrainView
          ledger={activeLedger}
          {liveTick}
          onConfirm={requestConfirm}
          onOpenVaults={() => (vaultsOpen = true)}
          onOpenPasses={() => {
            navigateLens('lawbook')
            openPassesTrigger += 1
          }}
          onTestModeInCheck={(mode) => {
            checkILangMode = mode
            navigateLens('adjudicate')
          }}
        />
      {:else if lens === 'metrics'}
        <TelemetryDashboard
          onRefresh={loadState}
          onToast={(msg, isErr) => (isErr ? toast.error(msg) : toast.success(msg))}
        />
      {/if}
    </main>

    <!-- Command Palette (⌘K) -->
    <CommandPalette
      bind:open={commandOpen}
      onOpenChange={(v) => (commandOpen = v)}
      onNavigate={(next) => navigateLens(next)}
      onOpenSheet={(next) => (sheet = next)}
      onOpenAdd={() => {
        navigateLens('lawbook')
        openAddTrigger += 1
      }}
      onOpenPasses={() => {
        navigateLens('lawbook')
        openPassesTrigger += 1
      }}
      onOpenStore={() => (storeOpen = true)}
      onOpenVaults={() => (vaultsOpen = true)}
    />

    <!-- Spend Vaults & Limits Drawer -->
    <SpendVaultsDrawer
      bind:open={vaultsOpen}
      onOpenChange={(v) => (vaultsOpen = v)}
      ledger={activeLedger}
      {liveTick}
      onUpdated={() => {
        liveTick += 1
        void loadState()
      }}
    />

    <!-- Rulebook Store Drawer -->
    <StoreDrawer
      bind:open={storeOpen}
      onOpenChange={(v) => (storeOpen = v)}
      {activeLedger}
      onImportedRulebook={(sh) => {
        activeLedger = sh
        navigateLens('lawbook')
        void loadState()
      }}
    />

    <!-- Wallet Slide-Over Drawer -->
    <SideDrawer
      open={sheet === 'wallet' && Boolean(s)}
      onOpenChange={(v) => !v && (sheet = 'none')}
      title="Wallet & Balance"
      description="Funds and automatic spend limits"
    >
      {#if s}
        <WalletSheet
          {s}
          marketEnabled={false}
          developerMode={false}
          showFiatHints={true}
          onRefresh={loadState}
          onToast={(msg, isErr) => (isErr ? toast.error(msg) : toast.success(msg))}
          onConfirm={requestConfirm}
          onOpenSettings={() => (sheet = 'settings')}
          onOpenVaults={() => {
            sheet = 'none'
            vaultsOpen = true
          }}
        />
      {/if}
    </SideDrawer>

    <!-- Settings Slide-Over Drawer -->
    <SideDrawer
      open={sheet === 'settings' && Boolean(s)}
      onOpenChange={(v) => !v && (sheet = 'none')}
      title="Settings & Safety Stop"
      description="Appearance, backups, and emergency stop controls"
    >
      {#if s}
        <SettingsSheet
          {s}
          live={!showOfflineBanner}
          pulse={null}
          marketEnabled={false}
          complianceMode={true}
          developerMode={false}
          showFiatHints={true}
          {themePref}
          {resolvedTheme}
          onChangeTheme={setThemePref}
          onRefresh={loadState}
          onToast={(msg, isErr) => (isErr ? toast.error(msg) : toast.success(msg))}
          onConfirm={requestConfirm}
          onOpenMetrics={() => {
            sheet = 'none'
            navigateLens('metrics')
          }}
          onOpenWallet={() => (sheet = 'wallet')}
        />
      {/if}
    </SideDrawer>

    <!-- Create New Rulebook Modal -->
    <ModalDialog
      bind:open={newRulebookOpen}
      onOpenChange={(v) => (newRulebookOpen = v)}
      title="New Rulebook"
      description="Organize a separate set of rules and facts (for example: finance, hr, or ops)."
      maxWidthClass="max-w-[440px]"
    >
      <div class="space-y-4">
        <label class="flex flex-col gap-1.5">
          <span class="text-[13px] font-medium text-[var(--mut)]">Rulebook name</span>
          <input
            bind:value={newRulebookInput}
            placeholder="company-spending"
            onkeydown={(e) => e.key === 'Enter' && createRulebook()}
            class="h-11 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3.5 text-[15px] text-[var(--ink)]"
          />
        </label>
        <div class="flex justify-end gap-2.5">
          <Button variant="secondary" size="sm" onclick={() => (newRulebookOpen = false)}>Cancel</Button>
          <Button variant="primary" size="sm" disabled={!newRulebookInput.trim()} onclick={createRulebook}>
            Create Rulebook
          </Button>
        </div>
      </div>
    </ModalDialog>

    <OperatorModal
      mode={opModalMode}
      title={opModalTitle}
      detail={opModalReason}
      onResolveToken={(tok) => {
        opModalMode = 'none'
        opModalResolve?.(tok)
        opModalResolve = null
      }}
      onResolveConfirm={(ok) => {
        opModalMode = 'none'
        confirmResolve?.(ok)
        confirmResolve = null
      }}
    />
  </div>
{/if}
