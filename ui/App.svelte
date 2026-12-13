<script lang="ts">
  import { onDestroy, onMount } from 'svelte'
  import type { StageLens, State, UtilitySheet } from './lib/types'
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
  import OperatorModal from './components/OperatorModal.svelte'
  import SettingsSheet from './components/SettingsSheet.svelte'
  import WalletSheet from './components/WalletSheet.svelte'
  import TelemetryDashboard from './components/TelemetryDashboard.svelte'

  const initialTheme = initTheme()
  let themePref = $state<ThemePreference>(initialTheme.pref)
  let resolvedTheme = $state<ResolvedTheme>(initialTheme.resolved)

  function setThemePref(next: ThemePreference) {
    themePref = next
    resolvedTheme = applyTheme(next)
  }

  function toggleTheme() {
    setThemePref(resolvedTheme === 'dark' ? 'light' : 'dark')
  }

  let s = $state<State | null>(null)
  let needsAuth = $state(false)
  let authMode = $state<AuthModeInfo | null>(null)
  let showOfflineBanner = $state(false)

  let lens = $state<StageLens>('lawbook')
  let activeLedger = $state('default')
  let sheet = $state<UtilitySheet>('none')
  let verifyToken = $state('')
  let verifyBundleJSON = $state('')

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

  let toast = $state<{ msg: string; tone: 'ok' | 'err' } | null>(null)
  let toastTimer: ReturnType<typeof setTimeout> | null = null

  function showToast(msg: string, tone: 'ok' | 'err' = 'ok') {
    toast = { msg, tone }
    if (toastTimer) clearTimeout(toastTimer)
    toastTimer = setTimeout(() => {
      toast = null
    }, 4500)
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

  let unsubSysTheme: (() => void) | null = null

  onMount(() => {
    registerOperatorPrompter((reason) => {
      opModalTitle = 'Operator Authorization Required'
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
    void (async () => {
      authMode = await fetchAuthMode()
      if (authMode?.authRequired && authMode.loopbackBrc100) {
        await unlockLoopbackBrc100({ auto: true })
      }
      await loadState()
    })()
  })

  onDestroy(() => {
    unsubSysTheme?.()
    if (typeof window !== 'undefined') {
      window.removeEventListener('popstate', applyLocationRoute)
    }
    if (toastTimer) clearTimeout(toastTimer)
  })

  const knownLedgers = $derived.by(() => {
    const names = (s?.repos ?? []).map((rp) => rp.repo).filter(Boolean)
    return names.length > 0 ? names : ['default']
  })
</script>

<svelte:head>
  <title>nektar — Robot Judge Console</title>
</svelte:head>

{#if needsAuth}
  <AuthGate
    {authMode}
    onUnlocked={() => {
      needsAuth = false
      void loadState()
    }}
  />
{:else}
  <div class="shell">
    <HeaderBar
      {lens}
      {sheet}
      network={s?.network || 'main'}
      {showOfflineBanner}
      brc100={s?.treasury?.brc100}
      theme={resolvedTheme}
      onToggleTheme={toggleTheme}
      onSelectLens={(next) => navigateLens(next)}
      onToggleSheet={toggleSheet}
    />

    <main class="stage">
      {#if lens === 'lawbook'}
        <LawBookView
          ledger={activeLedger}
          {knownLedgers}
          onChangeLedger={(next) => (activeLedger = next)}
          onToast={showToast}
        />
      {:else if lens === 'adjudicate'}
        <AdjudicateView
          ledger={activeLedger}
          onSendToVerify={(bundleJSON) => {
            verifyBundleJSON = bundleJSON
            navigateLens('verify')
          }}
          onToast={showToast}
        />
      {:else if lens === 'ledger'}
        <AuditLedgerView ledger={activeLedger} onToast={showToast} />
      {:else if lens === 'verify'}
        <VerifyView initialToken={verifyToken} initialBundleJSON={verifyBundleJSON} onToast={showToast} />
      {:else if lens === 'metrics'}
        <TelemetryDashboard
          onRefresh={loadState}
          onToast={(msg, isErr) => showToast(msg, isErr ? 'err' : 'ok')}
        />
      {/if}
    </main>

    {#if sheet === 'wallet' && s}
      <div class="sheet-wrap">
        <div class="sheet-bar">
          <strong>BSV Wallet &amp; SpendGuard</strong>
          <button class="sheet-x" onclick={() => (sheet = 'none')}>✕</button>
        </div>
        <WalletSheet
          {s}
          marketEnabled={false}
          developerMode={true}
          showFiatHints={false}
          onRefresh={loadState}
          onToast={(msg, isErr) => showToast(msg, isErr ? 'err' : 'ok')}
          onConfirm={requestConfirm}
          onOpenSettings={() => (sheet = 'settings')}
        />
      </div>
    {:else if sheet === 'settings' && s}
      <div class="sheet-wrap">
        <div class="sheet-bar">
          <strong>Node Settings &amp; Safety Controls</strong>
          <button class="sheet-x" onclick={() => (sheet = 'none')}>✕</button>
        </div>
        <SettingsSheet
          {s}
          live={!showOfflineBanner}
          pulse={null}
          marketEnabled={false}
          complianceMode={true}
          developerMode={true}
          showFiatHints={false}
          {themePref}
          {resolvedTheme}
          onChangeTheme={setThemePref}
          onRefresh={loadState}
          onToast={(msg, isErr) => showToast(msg, isErr ? 'err' : 'ok')}
          onConfirm={requestConfirm}
          onOpenMetrics={() => {
            sheet = 'none'
            navigateLens('metrics')
          }}
          onOpenWallet={() => (sheet = 'wallet')}
        />
      </div>
    {/if}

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

    {#if toast}
      <div class="toast" class:err={toast.tone === 'err'} role="status">
        {toast.msg}
      </div>
    {/if}
  </div>
{/if}

<style>
  .shell {
    min-height: 100vh;
    background: var(--bg);
    color: var(--ink);
    display: flex;
    flex-direction: column;
  }
  .stage {
    flex: 1;
  }
  .sheet-wrap {
    position: fixed;
    top: 0;
    right: 0;
    bottom: 0;
    width: min(520px, 100vw);
    z-index: 60;
    background: var(--bg);
    border-left: 1px solid var(--line2);
    box-shadow: var(--shadow-sheet);
    overflow-y: auto;
    padding: 0.75rem 1rem 2rem;
  }
  .sheet-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding-bottom: 0.65rem;
    margin-bottom: 0.75rem;
    border-bottom: 1px solid var(--line);
  }
  .sheet-x {
    border: 1px solid var(--line2);
    background: var(--surf);
    color: var(--ink);
    border-radius: 6px;
    padding: 0.25rem 0.55rem;
    cursor: pointer;
  }
  .toast {
    position: fixed;
    right: 1.25rem;
    bottom: 1.25rem;
    z-index: 90;
    background: var(--surf2);
    color: var(--ink);
    border: 1px solid var(--ok-line);
    padding: 0.65rem 1rem;
    border-radius: 10px;
    font-size: 0.84rem;
    box-shadow: var(--shadow-toast);
    max-width: 460px;
  }
  .toast.err {
    border-color: var(--bad-line);
    color: var(--bad-ink);
  }
</style>
