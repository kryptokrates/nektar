<script lang="ts">
  import { onDestroy, onMount } from 'svelte'
  import { fade, fly } from 'svelte/transition'
  import { crispFade, panelFly, sheetSlideX } from './lib/motion'
  import type {
    CascadeInboxItem,
    DockClient,
    MarketTapeEvent,
    MemoryDeepLink,
    PlaygroundTab,
    PulseSignal,
    StageLens,
    State,
    UtilitySheet
  } from './lib/types'
  import { fmtSatsLabel, readDeveloperMode, writeDeveloperMode } from './lib/copy'
  import { buildLensHref, buildMemoryHref, parseAppRoute } from './lib/router'
  import { fetchAuthMode, operatorFetch, postJSON, registerOperatorPrompter, unlockLoopbackBrc100, type AuthModeInfo } from './lib/api'
  import {
    applyTheme,
    initTheme,
    resolveTheme,
    subscribeSystemTheme,
    type ResolvedTheme,
    type ThemePreference
  } from './lib/theme'
  import './lib/appTheme.css'
  import { buildAppCommands, createAppEventSource, decideApprovalAction, forgetMemoryAction, type ToastUndoAction } from './lib/appActions'
  import { prettyMemoryName } from './lib/format'
  import { readComplianceMode, writeComplianceMode } from './lib/governance'
  import { isDockLiveState } from './lib/playground'
  import { readPinnedHomeLens, writeLastLens, writePinnedHomeLens } from './lib/storePulse'
  import { readShowFiatHints, writeShowFiatHints } from './lib/friendlyUx'
  import AuthGate from './components/AuthGate.svelte'
  import HeaderBar from './components/HeaderBar.svelte'
  import Workspace from './components/Workspace.svelte'
  import AppsSheet from './components/AppsSheet.svelte'
  import WalletSheet from './components/WalletSheet.svelte'
  import SettingsSheet from './components/SettingsSheet.svelte'
  import CommandPalette from './components/CommandPalette.svelte'
  import OperatorModal from './components/OperatorModal.svelte'

  const initialTheme = initTheme()
  let themePref = $state<ThemePreference>(initialTheme.pref)
  let resolvedTheme = $state<ResolvedTheme>(initialTheme.resolved)
  let complianceMode = $state<boolean>(readComplianceMode())
  let developerMode = $state<boolean>(readDeveloperMode())
  let pinnedHomeLens = $state<StageLens | null>(readPinnedHomeLens())
  let showFiatHints = $state<boolean>(readShowFiatHints())

  function setShowFiatHints(next: boolean) {
    showFiatHints = next
    writeShowFiatHints(next)
  }

  function setComplianceMode(next: boolean) {
    complianceMode = next
    writeComplianceMode(next)
  }

  function setDeveloperMode(next: boolean) {
    developerMode = next
    writeDeveloperMode(next)
  }

  function setThemePref(next: ThemePreference) {
    themePref = next
    resolvedTheme = applyTheme(next)
  }

  function toggleTheme() {
    setThemePref(resolvedTheme === 'dark' ? 'light' : 'dark')
  }

  let s = $state<State | null>(null)
  let dockedApps = $state<DockClient[]>([])
  let needsAuth = $state(false)
  let authMode = $state<AuthModeInfo | null>(null)
  let authInitErr = $state('')
  let autoBrcTried = false
  let live = $state(false)
  let showOfflineBanner = $state(false)
  let offlineTimer: ReturnType<typeof setTimeout> | null = null
  let lens = $state<StageLens>('memories')
  let playgroundTab = $state<PlaygroundTab>('chat')
  let playgroundTabSeq = $state(0)
  let playgroundMemory = $state('')
  let playgroundClientId = $state('')
  let playgroundClientSeq = $state(0)
  let playgroundInitialQuestion = $state('')
  let focusCaptureSeq = $state(0)
  let memoryDeepLink = $state<MemoryDeepLink | null>(null)
  let deepLinkNonce = 0
  let sheet = $state<UtilitySheet>('none')
  let notebookFilter = $state('')
  let hashVerifyToken = $state('')
  let paletteOpen = $state(false)
  let incomingCapsule = $state<File | null>(null)
  let incomingReceiptFile = $state<File | null>(null)
  let incomingFiles = $state<File[]>([])
  let dragDepth = $state(0)
  let toast = $state<{ id: number; msg: string; isErr: boolean; undo?: ToastUndoAction; durationMs: number } | null>(null)
  let toastSeq = 0
  let toastPaused = $state(false)
  let toastTimer: ReturnType<typeof setTimeout> | null = null
  let toastStartedAt = 0
  let toastRemainingMs = 0
  let balanceBumpSats = $state(0)
  let balanceBumpTimer: ReturnType<typeof setTimeout> | null = null
  let prevEarnedSats = -1

  let pulse = $state<PulseSignal | null>(null)
  let pulseSeq = 0
  let loadDebounce: ReturnType<typeof setTimeout> | null = null

  // Cadence timer for Memories Seal Heartbeat (only ticks when Auto mode is active and drafts exist)
  let countdownSec = $state(20)
  let countdownTimer: ReturnType<typeof setInterval> | null = null

  function emitPulse(event: string, tape?: MarketTapeEvent) {
    pulseSeq += 1
    pulse = { seq: pulseSeq, event, ts: Date.now(), tape }
    if (event === 'remember' || event === 'repo_import') {
      countdownSec = s?.anchorPolicy?.cadenceSec ?? 20
    }
  }

  let modalMode = $state<'none' | 'token' | 'confirm'>('none')
  let modalTitle = $state('')
  let modalDetail = $state('')
  let tokenResolver: ((v: string | null) => void) | null = null
  let confirmResolver: ((ok: boolean) => void) | null = null

  function armToastTimer(ms: number) {
    if (toastTimer) clearTimeout(toastTimer)
    toastRemainingMs = Math.max(250, ms)
    toastStartedAt = Date.now()
    toastTimer = setTimeout(() => {
      toast = null
      toastPaused = false
      toastTimer = null
    }, toastRemainingMs)
  }

  function pauseToastTimer() {
    if (!toast || toastPaused) return
    toastPaused = true
    if (toastTimer) {
      clearTimeout(toastTimer)
      toastTimer = null
    }
    const elapsed = Date.now() - toastStartedAt
    toastRemainingMs = Math.max(400, toastRemainingMs - elapsed)
  }

  function resumeToastTimer() {
    if (!toast || !toastPaused) return
    toastPaused = false
    armToastTimer(toastRemainingMs)
  }

  function showToast(msg: string, isErr = false, undo?: ToastUndoAction) {
    const durationMs = undo ? 5500 : 3000
    toastSeq += 1
    toastPaused = false
    toast = { id: toastSeq, msg, isErr, undo, durationMs }
    armToastTimer(durationMs)
  }

  async function runToastUndo() {
    const act = toast?.undo
    if (!act) return
    if (toastTimer) clearTimeout(toastTimer)
    toastTimer = null
    toastPaused = false
    toast = null
    await act.run()
  }

  function promptOperator(reason: string): Promise<string | null> {
    modalTitle = 'Authorization required'
    modalDetail = reason
    modalMode = 'token'
    return new Promise((resolve) => {
      tokenResolver = resolve
    })
  }

  function askConfirm(title: string, detail: string): Promise<boolean> {
    modalTitle = title
    modalDetail = detail
    modalMode = 'confirm'
    return new Promise((resolve) => {
      confirmResolver = resolve
    })
  }

  async function loadDock() {
    try {
      const r = await fetch('/v1/dock/detect')
      if (r.ok) {
        const j = (await r.json()) as { clients?: DockClient[] }
        dockedApps = j.clients ?? []
      }
    } catch {}
  }

  async function load() {
    try {
      let r = await fetch('/state')
      if (r.status === 401) {
        const mode = await fetchAuthMode()
        authMode = mode
        if (mode?.loopbackBrc100 && !autoBrcTried) {
          autoBrcTried = true
          const unlocked = await unlockLoopbackBrc100({ auto: true })
          if (unlocked.ok) {
            r = await fetch('/state')
          } else {
            authInitErr = unlocked.error ?? ''
          }
        }
        if (r.status === 401) {
          needsAuth = true
          return
        }
      }
      if (!r.ok) throw new Error(`state ${r.status}`)
      needsAuth = false
      authInitErr = ''
      const nextState = (await r.json()) as State
      const nextEarned = nextState.receipts?.earned ?? 0
      if (prevEarnedSats >= 0 && nextEarned > prevEarnedSats) {
        balanceBumpSats = nextEarned - prevEarnedSats
        if (balanceBumpTimer) clearTimeout(balanceBumpTimer)
        balanceBumpTimer = setTimeout(() => (balanceBumpSats = 0), 3400)
      }
      prevEarnedSats = nextEarned
      s = nextState
      document.title = 'nektar'
    } catch (e) {
      showToast(String(e), true)
    }
  }

  function scheduleLoad() {
    if (loadDebounce) clearTimeout(loadDebounce)
    loadDebounce = setTimeout(() => {
      loadDebounce = null
      void load()
    }, 180)
  }

  const actionDeps = { showToast, askConfirm, load, getState: () => s }

  function pushAppUrl(href: string, replace = false) {
    if (typeof window === 'undefined' || !href) return
    const cur = window.location.pathname + window.location.search + window.location.hash
    if (cur === href) return
    try {
      if (replace) window.history.replaceState(null, '', href)
      else window.history.pushState(null, '', href)
    } catch {}
  }

  function navigateLens(next: StageLens, replace = false) {
    sheet = 'none'
    lens = next
    writeLastLens(next)
    if (next !== 'memories') {
      memoryDeepLink = null
    }
    pushAppUrl(
      buildLensHref(next, {
        playgroundTab: next === 'playground' ? playgroundTab : undefined,
        verifyToken: next === 'verify' && hashVerifyToken ? hashVerifyToken : undefined
      }),
      replace
    )
  }

  function togglePinStoreHome() {
    const next: StageLens | null = pinnedHomeLens === 'market' ? null : 'market'
    pinnedHomeLens = next
    writePinnedHomeLens(next)
    showToast(next === 'market' ? 'Store pinned as your home tab' : 'Default home reset to Notes')
  }

  function testUnlockedPack(shard: string) {
    sheet = 'none'
    playgroundTab = 'chat'
    playgroundTabSeq += 1
    playgroundMemory = shard
    navigateLens('playground')
  }

  function syncFromLocation() {
    if (typeof window === 'undefined') return
    const route = parseAppRoute(window.location.pathname, window.location.search, window.location.hash)
    sheet = 'none'
    if (route.kind === 'memory') {
      lens = 'memories'
      memoryDeepLink = {
        shard: route.shard,
        seq: route.seq,
        rev: route.rev,
        receipt: route.receipt,
        cite: route.cite,
        quote: route.quote,
        action: route.action,
        fromRev: route.fromRev,
        toRev: route.toRev,
        nonce: ++deepLinkNonce
      }
      if (!route.seq) notebookFilter = route.shard
      return
    }
    memoryDeepLink = null
    if (route.kind === 'verify') {
      lens = 'verify'
      if (route.token) hashVerifyToken = route.token
      return
    }
    if (route.kind === 'playground') {
      lens = 'playground'
      playgroundMemory = route.memory ?? ''
      if (route.tab) {
        playgroundTab = route.tab
        playgroundTabSeq += 1
      }
      return
    }
    if (route.kind === 'market') {
      lens = 'market'
      return
    }
    if (route.kind === 'metrics') {
      lens = 'metrics'
      return
    }
    const cleanPath = (window.location.pathname || '/').replace(/\/+$/, '') || '/'
    if (cleanPath === '/' && pinnedHomeLens === 'market' && marketEnabled) {
      lens = 'market'
      return
    }
    lens = 'memories'
  }

  async function resumeSpendGuard() {
    if (s?.autonomy?.killSwitch) {
      const r = await operatorFetch('POST', '/v1/automation/kill', { enabled: false }, 'Resume trading')
      if (r && r.ok) {
        showToast('Trading resumed')
        await load()
      }
      return
    }
    if (s?.autonomy?.watchdog?.spendPaused) {
      const r = await operatorFetch('POST', '/v1/autonomy/reset', {}, 'Reset safety guard')
      if (r && r.ok) {
        showToast('Safety guard reset')
        await load()
      }
    }
  }

  function handleDragEnter(e: DragEvent) {
    if (e.dataTransfer?.types?.includes('Files')) {
      e.preventDefault()
      dragDepth += 1
    }
  }
  function handleDragOver(e: DragEvent) {
    if (e.dataTransfer?.types?.includes('Files')) e.preventDefault()
  }
  function handleDragLeave(e: DragEvent) {
    if (e.dataTransfer?.types?.includes('Files')) {
      e.preventDefault()
      dragDepth = Math.max(0, dragDepth - 1)
    }
  }
  function handleDrop(e: DragEvent) {
    dragDepth = 0
    const list = Array.from(e.dataTransfer?.files ?? [])
    if (list.length === 0) return
    e.preventDefault()
    const rcp = list.find((f) => {
      const low = f.name.toLowerCase()
      return low.endsWith('.receipt.json') || (low.includes('receipt') && low.endsWith('.json'))
    })
    if (rcp) {
      lens = 'verify'
      incomingReceiptFile = rcp
      return
    }
    lens = 'memories'
    const nkt = list.find((f) => f.name.toLowerCase().endsWith('.nkt'))
    if (nkt) incomingCapsule = nkt
    else incomingFiles = list
  }

  const marketEnabled = $derived(s?.marketEnabled !== false)
  const undockedCount = $derived(dockedApps.filter((c) => c.detected && !c.docked).length)
  const pendingApprovals = $derived(s?.automation?.pending ?? [])
  const cascadeInbox = $derived(s?.cascadeInbox ?? [])
  let cascadeBusy = $state(false)

  function openCascadeItem(item: CascadeInboxItem) {
    const targetSeq = item.newDerivedSeq || item.oldDerivedSeq
    const action = item.status === 'updated' && (item.newRev ?? 0) > 1 ? 'diff' : 'edit'
    const fromRev = item.prevRev || 1
    const toRev = item.newRev || 2
    sheet = 'none'
    lens = 'memories'
    memoryDeepLink = {
      shard: item.derivedShard,
      seq: targetSeq,
      action,
      fromRev: action === 'diff' ? fromRev : undefined,
      toRev: action === 'diff' ? toRev : undefined,
      nonce: ++deepLinkNonce
    }
    pushAppUrl(
      buildMemoryHref({
        shard: item.derivedShard,
        seq: targetSeq,
        action,
        fromRev: action === 'diff' ? fromRev : undefined,
        toRev: action === 'diff' ? toRev : undefined
      })
    )
  }

  async function ackCascadeNotice(ids: string[], ackAll = false) {
    if (cascadeBusy) return
    cascadeBusy = true
    try {
      const r = await postJSON<{ ok?: boolean; error?: string }>('/v1/inbox/cascade/ack', ackAll ? { ackAll: true } : { ids })
      if (!r.ok) {
        showToast(r.data.error ?? 'Could not acknowledge notification', true)
        return
      }
      await load()
    } finally {
      cascadeBusy = false
    }
  }

  async function undoCascadeNotice(item: CascadeInboxItem) {
    if (cascadeBusy) return
    const targetSeq = item.newDerivedSeq || item.oldDerivedSeq
    const prevRev = item.prevRev || 1
    cascadeBusy = true
    try {
      const r = await postJSON<{ ok?: boolean; error?: string }>(
        `/v1/memories/${encodeURIComponent(item.derivedShard)}/fragment/${targetSeq}/restore`,
        { rev: prevRev }
      )
      if (!r.ok) {
        showToast(r.data.error ?? 'Could not undo auto-update', true)
        return
      }
      await postJSON('/v1/inbox/cascade/ack', { ids: [item.id] })
      showToast('Restored previous version')
      await load()
    } finally {
      cascadeBusy = false
    }
  }
  const killSwitchOn = $derived(Boolean(s?.autonomy?.killSwitch))
  const watchdogPaused = $derived(Boolean(s?.autonomy?.watchdog?.spendPaused))
  const totalEntries = $derived(Math.max(s?.memory?.records ?? 0, (s?.feed ?? []).length))
  const queuedCount = $derived(Math.max(0, s?.memory?.unproven ?? totalEntries - (s?.memory?.anchored ?? 0)))
  const autoAnchor = $derived((s?.anchorPolicy?.mode ?? 'auto') === 'auto')
  const cadenceSec = $derived(s?.anchorPolicy?.cadenceSec ?? 20)

  $effect(() => {
    if (!marketEnabled && lens === 'market') lens = 'memories'
  })

  const brc100Ready = $derived(Boolean(s?.treasury?.brc100?.connected && s?.treasury?.brc100?.networkMatched))

  $effect(() => {
    if (queuedCount > 0 && autoAnchor && brc100Ready) {
      if (!countdownTimer) {
        countdownSec = cadenceSec
        countdownTimer = setInterval(() => {
          countdownSec = countdownSec <= 1 ? cadenceSec : countdownSec - 1
        }, 1000)
      }
    } else if (countdownTimer) {
      clearInterval(countdownTimer)
      countdownTimer = null
      countdownSec = cadenceSec
    }
  })

  onDestroy(() => {
    if (countdownTimer) clearInterval(countdownTimer)
    if (offlineTimer) clearTimeout(offlineTimer)
    if (balanceBumpTimer) clearTimeout(balanceBumpTimer)
  })

  const defaultAiClient = $derived(
    dockedApps.find((c) => isDockLiveState(c)) ?? dockedApps.find((c) => c.docked) ?? null
  )

  function openNewNote() {
    sheet = 'none'
    navigateLens('memories')
    focusCaptureSeq += 1
  }

  function openTestAsClient(clientId: string, initialQ = '') {
    sheet = 'none'
    playgroundTab = 'chat'
    playgroundTabSeq += 1
    playgroundClientId = clientId
    playgroundInitialQuestion = initialQ
    playgroundClientSeq += 1
    navigateLens('playground')
  }

  async function quickSaveNote(text: string) {
    const clean = text.trim()
    if (!clean) return
    const target = notebookFilter || 'default'
    const r = await postJSON<{ ok?: boolean; shard?: string; error?: string }>('/v1/remember', {
      text: clean,
      shard: target,
      category: 'fact'
    })
    if (!r.ok) {
      showToast(r.data.error ?? 'Could not save note', true)
      return
    }
    showToast(`Saved to ${prettyMemoryName(r.data.shard ?? target)}`)
    navigateLens('memories')
    await load()
  }

  async function lockDraftsNow() {
    const r = await postJSON<{ ok?: boolean; code?: string; message?: string; error?: string }>('/v1/tools/anchor', {})
    if (!r.ok) {
      if (r.data.code === 'BRC100_REQUIRED') {
        sheet = 'wallet'
      }
      showToast(r.data.error ?? 'Could not lock drafts', true)
      return
    }
    showToast(r.data.message ?? 'Drafts locked')
    await load()
  }

  const commands = $derived(
    buildAppCommands({
      s,
      dockedApps,
      queuedCount,
      marketEnabled,
      resolvedTheme,
      developerMode,
      selectLens: (l) => {
        sheet = 'none'
        navigateLens(l)
      },
      openSheet: (sh) => (sheet = sh),
      selectNotebook: (repo) => {
        sheet = 'none'
        lens = 'memories'
        notebookFilter = repo
      },
      setTheme: setThemePref,
      onNewNote: openNewNote,
      onAskClient: (clientId) => openTestAsClient(clientId),
      onLockDrafts: () => void lockDraftsNow(),
      onToggleDeveloperMode: () => setDeveloperMode(!developerMode)
    })
  )

  let es: EventSource | null = null
  function connectEvents() {
    es?.close()
    es = createAppEventSource({
      onLiveChange: (v) => {
        live = v
        if (v) {
          if (offlineTimer) {
            clearTimeout(offlineTimer)
            offlineTimer = null
          }
          showOfflineBanner = false
        } else if (!offlineTimer) {
          offlineTimer = setTimeout(() => {
            offlineTimer = null
            if (!live) showOfflineBanner = true
          }, 4000)
        }
      },
      onPulse: emitPulse,
      onScheduleLoad: scheduleLoad,
      onDockEvent: () => void loadDock()
    })
  }

  function onGlobalKey(e: KeyboardEvent) {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault()
      paletteOpen = !paletteOpen
    } else if (e.key === 'Escape' && sheet !== 'none') {
      sheet = 'none'
    }
  }

  const liveAgentCount = $derived(dockedApps.filter((c) => isDockLiveState(c)).length)

  const sheetTitle = $derived(
    sheet === 'apps' ? 'Connected AI apps' : sheet === 'wallet' ? 'Your Wallet' : sheet === 'settings' ? 'Settings' : ''
  )

  onMount(() => {
    registerOperatorPrompter(promptOperator)
    syncFromLocation()
    const unsubSystemTheme = subscribeSystemTheme(() => {
      if (themePref === 'system') {
        resolvedTheme = applyTheme('system')
      } else {
        resolvedTheme = resolveTheme(themePref)
      }
    })
    window.addEventListener('hashchange', syncFromLocation)
    window.addEventListener('popstate', syncFromLocation)
    const onVisibility = () => {
      if (document.visibilityState === 'visible' && !needsAuth) {
        scheduleLoad()
        void loadDock()
      }
    }
    const onFocus = () => {
      if (!needsAuth) {
        scheduleLoad()
      }
    }
    document.addEventListener('visibilitychange', onVisibility)
    window.addEventListener('focus', onFocus)
    void (async () => {
      await load()
      if (!needsAuth) {
        connectEvents()
        void loadDock()
      }
    })()
    return () => {
      unsubSystemTheme()
      window.removeEventListener('hashchange', syncFromLocation)
      window.removeEventListener('popstate', syncFromLocation)
      document.removeEventListener('visibilitychange', onVisibility)
      window.removeEventListener('focus', onFocus)
      es?.close()
      if (loadDebounce) clearTimeout(loadDebounce)
    }
  })
</script>

<svelte:window
  onkeydown={onGlobalKey}
  ondragenter={handleDragEnter}
  ondragover={handleDragOver}
  ondragleave={handleDragLeave}
  ondrop={handleDrop}
/>

{#if needsAuth}
  <AuthGate
    {authMode}
    initialError={authInitErr}
    onUnlocked={() => {
      needsAuth = false
      authInitErr = ''
      void load()
      void loadDock()
      connectEvents()
    }}
  />
{:else if !s}
  <div class="boot">Starting nektar…</div>
{:else}
  <div class="app">
    <HeaderBar
      {lens}
      {sheet}
      {marketEnabled}
      {showOfflineBanner}
      {developerMode}
      {showFiatHints}
      {balanceBumpSats}
      {liveAgentCount}
      {undockedCount}
      brc100={s.treasury.brc100}
      theme={resolvedTheme}
      onToggleTheme={toggleTheme}
      onSelectLens={(next) => navigateLens(next)}
      onToggleSheet={(next) => (sheet = next)}
      onOpenPalette={() => (paletteOpen = true)}
    />

    {#if (marketEnabled && killSwitchOn) || watchdogPaused}
      <div class="strip bad" role="alert">
        <div class="strip-inner">
          <span>{marketEnabled && killSwitchOn ? 'All spending is paused.' : (s.autonomy?.watchdog?.pausedReason || 'Spending pause active.')}</span>
          <button type="button" class="strip-btn" onclick={() => void resumeSpendGuard()}>
            {marketEnabled && killSwitchOn ? 'Resume' : 'Reset'}
          </button>
        </div>
      </div>
    {/if}

    {#if marketEnabled && pendingApprovals.length > 0}
      <div class="strip amber" role="status">
        <div class="strip-inner">
          <span>
            Approval needed: {pendingApprovals[0].reason || 'Pending purchase'}
            {#if pendingApprovals[0].maxExtraSats > 0} ({fmtSatsLabel(pendingApprovals[0].maxExtraSats)}){/if}
          </span>
          <div class="strip-acts">
            <button type="button" class="strip-btn" onclick={() => void decideApprovalAction(pendingApprovals[0].id, true, actionDeps)}>Approve</button>
            <button type="button" class="strip-ghost" onclick={() => void decideApprovalAction(pendingApprovals[0].id, false, actionDeps)}>Deny</button>
          </div>
        </div>
      </div>
    {/if}

    {#if cascadeInbox.length > 0}
      {@const topCascade = cascadeInbox[0]}
      {@const isUpdated = topCascade.status === 'updated'}
      <div class="strip" class:ok={isUpdated} class:amber={!isUpdated} role="status" data-testid="cascade-inbox-strip">
        <div class="strip-inner">
          <span class="cascade-msg">
            {#if isUpdated}
              <strong>Linked note auto-updated:</strong>
              <span>“{topCascade.summary}”</span>
              {#if topCascade.oldEntity && topCascade.newEntity}
                <span class="cascade-delta">({topCascade.oldEntity} → {topCascade.newEntity})</span>
              {/if}
            {:else}
              <strong>Linked note needs review:</strong>
              <span>“{topCascade.summary}”</span>
              {#if topCascade.reason}
                <span class="cascade-delta">— {topCascade.reason}</span>
              {/if}
            {/if}
            {#if cascadeInbox.length > 1}
              <span class="cascade-more">+{cascadeInbox.length - 1} more</span>
            {/if}
          </span>
          <div class="strip-acts">
            <button type="button" class="strip-btn" disabled={cascadeBusy} onclick={() => openCascadeItem(topCascade)}>
              {isUpdated ? 'View diff' : 'Review & edit'}
            </button>
            {#if isUpdated && topCascade.prevRev && topCascade.newDerivedSeq}
              <button type="button" class="strip-ghost" disabled={cascadeBusy} onclick={() => void undoCascadeNotice(topCascade)}>
                Undo
              </button>
            {/if}
            {#if cascadeInbox.length > 1}
              <button type="button" class="strip-ghost" disabled={cascadeBusy} onclick={() => void ackCascadeNotice([], true)}>
                Dismiss all
              </button>
            {/if}
            <button
              type="button"
              class="strip-dismiss"
              disabled={cascadeBusy}
              aria-label="Dismiss update notification"
              title="Acknowledge (LightBSV bbox receipt)"
              onclick={() => void ackCascadeNotice([topCascade.id])}
            >
              ✕
            </button>
          </div>
        </div>
      </div>
    {/if}

    <main>
      <Workspace
        {s}
        {dockedApps}
        {pulse}
        {lens}
        {playgroundTab}
        {playgroundTabSeq}
        {playgroundMemory}
        {playgroundClientId}
        {playgroundClientSeq}
        {playgroundInitialQuestion}
        {focusCaptureSeq}
        {memoryDeepLink}
        {marketEnabled}
        {complianceMode}
        {developerMode}
        theme={resolvedTheme}
        {notebookFilter}
        {queuedCount}
        {countdownSec}
        initialVerifyToken={hashVerifyToken}
        {incomingFiles}
        {incomingCapsule}
        {incomingReceiptFile}
        onClearVerifyToken={() => (hashVerifyToken = '')}
        onClearMemoryDeepLink={() => (memoryDeepLink = null)}
        onClearIncoming={() => {
          incomingFiles = []
          incomingCapsule = null
          incomingReceiptFile = null
        }}
        onNotebookFilterChange={(nb) => (notebookFilter = nb)}
        onSelectLens={(l) => navigateLens(l)}
        onNavigateUrl={(href, replace) => pushAppUrl(href, replace)}
        onPlaygroundTabChange={(tab) => {
          playgroundTab = tab
          pushAppUrl(buildLensHref('playground', { playgroundTab: tab }))
        }}
        onPlaygroundMemoryChange={(sh) => {
          playgroundMemory = sh
          pushAppUrl(
            sh ? `/playground?tab=chat&memory=${encodeURIComponent(sh)}` : buildLensHref('playground', { playgroundTab }),
            true
          )
        }}
        isStorePinnedHome={pinnedHomeLens === 'market'}
        onTogglePinStoreHome={togglePinStoreHome}
        {showFiatHints}
        onTestUnlockedPack={testUnlockedPack}
        onOpenAppsSheet={() => (sheet = 'apps')}
        onOpenWalletSheet={() => (sheet = 'wallet')}
        onOpenSettingsSheet={() => (sheet = 'settings')}
        onRefreshDock={loadDock}
        onForgetFact={(sh, seq) => void forgetMemoryAction(sh, seq, actionDeps)}
        onRefresh={load}
        onToast={showToast}
      />
    </main>
  </div>

  {#if sheet !== 'none'}
    <!-- svelte-ignore a11y_click_events_have_key_events -->
    <!-- svelte-ignore a11y_no_static_element_interactions -->
    <div class="sheet-bg" transition:fade={crispFade(150)} onclick={() => (sheet = 'none')}></div>
    <aside
      class="sheet"
      class:wide={sheet === 'settings'}
      transition:fly={sheetSlideX({ x: 36, duration: 210 })}
      aria-label={sheetTitle}
    >
      <header class="sheet-hd">
        <h2>{sheetTitle}</h2>
        <button type="button" class="close-btn" onclick={() => (sheet = 'none')} aria-label="Close">✕</button>
      </header>
      <div class="sheet-content">
        {#if sheet === 'apps'}
          <AppsSheet
            {marketEnabled}
            {developerMode}
            feed={s.feed}
            onDockChanged={() => void loadDock()}
            onTestAsClient={(clientId) => openTestAsClient(clientId)}
            onOpenPlaygroundDocks={() => {
              sheet = 'none'
              playgroundTab = 'docks'
              playgroundTabSeq += 1
              lens = 'playground'
              pushAppUrl(buildLensHref('playground', { playgroundTab: 'docks' }))
            }}
            onToast={showToast}
          />
        {:else if sheet === 'wallet'}
          <WalletSheet
            {s}
            {marketEnabled}
            {developerMode}
            {showFiatHints}
            onChangeShowFiatHints={setShowFiatHints}
            onRefresh={load}
            onToast={showToast}
            onConfirm={askConfirm}
            onOpenSettings={() => (sheet = 'settings')}
          />
        {:else if sheet === 'settings'}
          <SettingsSheet
            {s}
            {live}
            {pulse}
            {marketEnabled}
            {complianceMode}
            onChangeComplianceMode={setComplianceMode}
            {developerMode}
            onChangeDeveloperMode={setDeveloperMode}
            {showFiatHints}
            onChangeShowFiatHints={setShowFiatHints}
            isStorePinnedHome={pinnedHomeLens === 'market'}
            onTogglePinStoreHome={togglePinStoreHome}
            {themePref}
            {resolvedTheme}
            onChangeTheme={setThemePref}
            onRefresh={load}
            onToast={showToast}
            onConfirm={askConfirm}
            onOpenMetrics={() => {
              sheet = 'none'
              lens = 'metrics'
            }}
            onOpenWallet={() => (sheet = 'wallet')}
          />
        {/if}
      </div>
    </aside>
  {/if}

  {#if dragDepth > 0}
    <div class="drop-cover" transition:fade={crispFade(130)} aria-hidden="true">
      <div class="drop-pill">Drop a proof file to verify, or files to remember</div>
    </div>
  {/if}

  <CommandPalette
    open={paletteOpen}
    {commands}
    defaultAiLabel={defaultAiClient?.label || defaultAiClient?.id || 'your AI'}
    onQuickSaveNote={(text) => void quickSaveNote(text)}
    onQuickAskAi={(text) => openTestAsClient(defaultAiClient?.id ?? '', text)}
    onClose={() => (paletteOpen = false)}
  />
  <OperatorModal
    mode={modalMode}
    title={modalTitle}
    detail={modalDetail}
    onResolveToken={(v) => {
      modalMode = 'none'
      tokenResolver?.(v)
      tokenResolver = null
    }}
    onResolveConfirm={(ok) => {
      modalMode = 'none'
      confirmResolver?.(ok)
      confirmResolver = null
    }}
  />

  {#if toast}
    {#key toast.id}
      <div
        class="toast"
        class:err={toast.isErr}
        class:has-undo={Boolean(toast.undo)}
        transition:fly={panelFly({ y: 10, duration: 175 })}
        onmouseenter={pauseToastTimer}
        onmouseleave={resumeToastTimer}
        role="status"
        data-testid="app-toast"
      >
        <span>{toast.msg}</span>
        {#if toast.undo}
          <button
            type="button"
            class="toast-undo"
            data-testid="toast-undo-btn"
            onclick={() => void runToastUndo()}
          >
            {toast.undo.label ?? 'Undo'}
          </button>
          <span
            class="toast-progress"
            class:paused={toastPaused}
            style={`animation-duration: ${toast.durationMs}ms;`}
            data-testid="toast-progress"
            aria-hidden="true"
          ></span>
        {/if}
      </div>
    {/key}
  {/if}
{/if}

<style>
  .boot {
    display: grid;
    place-items: center;
    min-height: 100vh;
    color: var(--mut);
  }
  .app {
    min-height: 100vh;
    display: flex;
    flex-direction: column;
  }

  .strip {
    border-bottom: 1px solid var(--line);
    font-size: var(--text-sm);
  }
  .strip.bad {
    background: var(--bad-soft);
    color: var(--bad-ink);
  }
  .strip.amber {
    background: var(--amber-soft);
    color: var(--amber-ink);
  }
  .strip.ok {
    background: var(--ok-soft, rgba(22, 163, 74, 0.1));
    color: var(--ink);
  }
  .cascade-msg {
    display: inline-flex;
    align-items: baseline;
    gap: 0.35rem;
    flex-wrap: wrap;
  }
  .cascade-delta {
    font-weight: 600;
    color: var(--ok, #16a34a);
  }
  .strip.amber .cascade-delta {
    color: var(--amber-ink);
  }
  .cascade-more {
    font-size: var(--text-xs, 12px);
    opacity: 0.8;
  }
  .strip-dismiss {
    border: 0;
    background: transparent;
    color: inherit;
    opacity: 0.7;
    cursor: pointer;
    padding: 0.2rem 0.45rem;
    font-size: 13px;
    border-radius: 5px;
  }
  .strip-dismiss:hover {
    opacity: 1;
    background: rgba(128, 128, 128, 0.12);
  }
  .strip-inner {
    max-width: 1180px;
    margin: 0 auto;
    padding: 0.5rem 1.4rem;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    flex-wrap: wrap;
  }
  .strip-acts {
    display: flex;
    gap: 0.45rem;
  }
  .strip-btn {
    border: 0;
    border-radius: 6px;
    padding: 0.25rem 0.7rem;
    background: var(--amber);
    color: var(--on-amber);
    font-size: var(--text-sm);
    font-weight: 600;
    cursor: pointer;
  }
  .strip-ghost {
    border: 1px solid var(--line2);
    border-radius: 6px;
    padding: 0.24rem 0.65rem;
    background: transparent;
    color: var(--ink);
    font-size: var(--text-sm);
    cursor: pointer;
  }

  .sheet-bg {
    position: fixed;
    inset: 0;
    z-index: 60;
    background: var(--backdrop);
    backdrop-filter: blur(2px);
  }
  .sheet {
    position: fixed;
    top: 0;
    right: 0;
    bottom: 0;
    width: min(440px, 100vw);
    z-index: 61;
    background: var(--bg);
    border-left: 1px solid var(--line2);
    display: flex;
    flex-direction: column;
    box-shadow: var(--shadow-sheet);
  }
  .sheet.wide {
    width: min(540px, 100vw);
  }
  .sheet-hd {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 0.95rem 1.25rem;
    border-bottom: 1px solid var(--line);
  }
  .sheet-hd h2 {
    margin: 0;
    font-size: 16px;
    font-weight: 600;
  }
  .close-btn {
    background: none;
    border: 0;
    color: var(--mut);
    font-size: 15px;
    cursor: pointer;
    padding: 0.2rem 0.35rem;
  }
  .close-btn:hover {
    color: var(--ink);
  }
  .sheet-content {
    flex: 1;
    overflow-y: auto;
    padding: 1.15rem 1.25rem 2rem;
  }

  .drop-cover {
    position: fixed;
    inset: 0;
    z-index: 95;
    background: var(--drop-bg);
    backdrop-filter: blur(6px);
    display: grid;
    place-items: center;
    pointer-events: none;
  }
  .drop-pill {
    padding: 1.2rem 1.8rem;
    border: 1.5px dashed var(--amber);
    border-radius: var(--radius-lg);
    background: var(--surf);
    color: var(--ink);
    font-weight: 500;
  }

  .toast {
    position: fixed;
    right: 1.25rem;
    bottom: 1.25rem;
    z-index: 110;
    background: var(--toast-bg);
    color: var(--toast-ink);
    padding: 0.5rem 0.85rem;
    border-radius: 9px;
    font-size: var(--text-sm);
    font-weight: 600;
    box-shadow: var(--shadow-toast);
    display: inline-flex;
    align-items: center;
    gap: 0.7rem;
    overflow: hidden;
  }
  .toast.has-undo {
    padding-bottom: 0.62rem;
  }
  .toast.err {
    background: var(--toast-err-bg);
    color: var(--toast-err-ink);
  }
  .toast-undo {
    border: 1px solid currentColor;
    border-radius: 6px;
    background: transparent;
    color: inherit;
    font: inherit;
    font-size: 12px;
    font-weight: 700;
    padding: 0.16rem 0.55rem;
    cursor: pointer;
    opacity: 0.92;
  }
  .toast-undo:hover {
    opacity: 1;
    background: rgba(128, 128, 128, 0.16);
  }
  .toast-progress {
    position: absolute;
    left: 0;
    right: 0;
    bottom: 0;
    height: 2.5px;
    background: currentColor;
    opacity: 0.42;
    transform-origin: left center;
    animation: toast-drain linear forwards;
  }
  .toast-progress.paused {
    animation-play-state: paused;
  }
  @keyframes toast-drain {
    from {
      transform: scaleX(1);
    }
    to {
      transform: scaleX(0);
    }
  }
  @media (prefers-reduced-motion: reduce) {
    .toast-progress {
      animation: none;
    }
  }
</style>
