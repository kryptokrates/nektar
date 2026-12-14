<script lang="ts">
  import { onMount } from 'svelte'
  import { slide } from 'svelte/transition'
  import type {
    HubCatalogEntry,
    PiiScrubMode,
    PolicySortPreference,
    PulseSignal,
    State
  } from '../lib/types'
  import { SATS_TOOLTIP } from '../lib/copy'
  import { formatFiatApprox } from '../lib/friendlyUx'
  import { operatorFetch, operatorJSON, postJSON, switchNetworkProfile } from '../lib/api'
  import { getCapabilityManifest, type CapabilityManifestDoc } from '../lib/judgeApi'
  import { agoUnix, fmtBytes, prettyMemoryName, shortHash, shortHost } from '../lib/format'
  import { accordionSlide } from '../lib/motion'
  import type { ResolvedTheme, ThemePreference } from '../lib/theme'
  import { clearanceTierForLevel } from '../lib/trust'
  import {
    BUILDER_PRESETS,
    JURISDICTION_PACKS,
    computeCombinedPolicyHash,
    detectBuilderPreset,
    detectPolicyConflicts,
    getBuilderPreset,
    type BuilderPresetId,
    type JurisdictionId,
    type SpendPolicyConfig
  } from '../lib/governance'

  interface Props {
    s: State
    live: boolean
    pulse: PulseSignal | null
    marketEnabled: boolean
    extensionsEnabled?: boolean
    onChangeExtensionsEnabled?: (next: boolean) => void
    complianceMode?: boolean
    onChangeComplianceMode?: (next: boolean) => void
    developerMode?: boolean
    onChangeDeveloperMode?: (next: boolean) => void
    showFiatHints?: boolean
    onChangeShowFiatHints?: (next: boolean) => void
    isStorePinnedHome?: boolean
    onTogglePinStoreHome?: () => void
    themePref: ThemePreference
    resolvedTheme: ResolvedTheme
    onChangeTheme: (next: ThemePreference) => void
    onRefresh: () => Promise<void>
    onToast: (msg: string, isErr?: boolean) => void
    onConfirm: (title: string, detail: string) => Promise<boolean>
    onOpenMetrics?: () => void
    onOpenWallet?: () => void
  }

  let {
    s,
    live,
    pulse,
    marketEnabled,
    extensionsEnabled = false,
    onChangeExtensionsEnabled,
    complianceMode = false,
    onChangeComplianceMode,
    developerMode = false,
    onChangeDeveloperMode,
    showFiatHints = true,
    onChangeShowFiatHints,
    isStorePinnedHome = false,
    onTogglePinStoreHome,
    themePref,
    resolvedTheme,
    onChangeTheme,
    onRefresh,
    onToast,
    onConfirm,
    onOpenMetrics,
    onOpenWallet
  }: Props = $props()

  let switchBusy = $state(false)
  let switchMsg = $state('')
  let backingUp = $state(false)
  let backupDirInput = $state('')
  let editingBackupDir = $state(false)
  let hubs = $state<HubCatalogEntry[]>([])
  let addHubUrl = $state('')
  let hubBusy = $state('')
  let showAdvanced = $state(false)
  let showDev = $state(false)
  let showRaw = $state(false)
  let showManifest = $state(false)
  let manifestDoc = $state<CapabilityManifestDoc | null>(null)
  let manifestLoading = $state(false)

  async function toggleManifestInspect() {
    showManifest = !showManifest
    if (showManifest && !manifestDoc && !manifestLoading) {
      manifestLoading = true
      try {
        manifestDoc = await getCapabilityManifest()
      } catch {
        onToast('Could not load capability manifest', true)
      } finally {
        manifestLoading = false
      }
    }
  }

  async function copyManifestJSON() {
    if (!manifestDoc) return
    await navigator.clipboard.writeText(JSON.stringify(manifestDoc, null, 2)).catch(() => {})
    onToast('Capability manifest JSON copied')
  }

  function prettyProfileLabel(profile?: string): string {
    switch ((profile || 'judge').toLowerCase()) {
      case 'strict-readonly':
      case 'readonly':
        return 'Strict Read-Only'
      case 'operator':
        return 'Full Operator'
      default:
        return 'Judge (Default)'
    }
  }

  const manifestGroups = $derived.by(() => {
    const order = ['READ', 'VERIFY', 'OPS', 'CRYPTO', 'IDENTITY', 'NETWORK', 'SPEND', 'ADMIN']
    const byTier = new Map<string, CapabilityManifestDoc['capabilities']>()
    for (const c of manifestDoc?.capabilities ?? []) {
      const list = byTier.get(c.tier) ?? []
      list.push(c)
      byTier.set(c.tier, list)
    }
    return order.filter((t) => byTier.has(t)).map((tier) => ({ tier, items: byTier.get(tier) ?? [] }))
  })

  // Builder guardrails & PolicyDAG draft state
  let roleBuyer = $state(true)
  let roleSeller = $state(true)
  let maxPerDeal = $state('250')
  let maxPerDay = $state('5000')
  let zeroConfMax = $state('1000')
  let domainsText = $state('go, typescript, devops, postgres')
  let sortPreference = $state<PolicySortPreference>('policy_fit')
  let piiScrubMode = $state<PiiScrubMode>('redact')
  let requireAnchored = $state(false)
  let killSwitch = $state(false)
  let policyBusy = $state(false)
  let anchorPolicyBusy = $state(false)
  let keyBusy = $state(false)
  let govBusy = $state(false)
  let lastSyncedPolicyHash = $state('')
  let lastSyncedGovKey = $state('')

  // Advanced compliance, key horizon, quorum & deterministic retrieval state
  let activeJurisdictions = $state<JurisdictionId[]>(['global'])
  let deprecationHorizonDays = $state<number>(90)
  let quorumRequired = $state<number>(1)
  let quorumTotal = $state<number>(1)
  let deterministicRetrieval = $state<boolean>(true)

  $effect(() => {
    if (complianceMode) showAdvanced = true
  })

  const activePreset = $derived<BuilderPresetId>(
    detectBuilderPreset({
      piiScrubMode,
      requireAnchored,
      complianceMode
    })
  )

  function applyPreset(id: BuilderPresetId) {
    const p = getBuilderPreset(id)
    piiScrubMode = p.piiScrubMode
    requireAnchored = p.requireAnchored
    deterministicRetrieval = p.deterministicRetrieval
    maxPerDeal = String(p.maxPerDeal)
    maxPerDay = String(p.maxPerDay)
    onChangeComplianceMode?.(p.enableComplianceMode)
    if (p.enableComplianceMode) showAdvanced = true
    void saveGovernancePatch(
      {
        deterministicRetrieval: p.deterministicRetrieval
      },
      `${p.label} preset loaded. Click Save rules to persist your limits.`
    )
  }

  const activePolicy = $derived(s.marketBook?.activePolicy)
  const brc100 = $derived(s.treasury.brc100)
  const governance = $derived(s.governance ?? null)
  const keyLifecycle = $derived(s.keyLifecycle ?? null)
  const accessAudit = $derived(s.accessAudit ?? [])
  const isMain = $derived(s.network === 'main' || s.network === 'mainnet')
  const anchorMode = $derived(s.anchorPolicy?.mode ?? 'auto')
  const cadenceSec = $derived(s.anchorPolicy?.cadenceSec ?? 20)

  $effect(() => {
    const g = governance
    if (!g) return
    const k = `${(g.activeJurisdictions ?? []).join(',')}:${g.deprecationHorizonDays}:${g.quorumRequired}/${g.quorumTotal}:${g.deterministicRetrieval}`
    if (k !== lastSyncedGovKey) {
      lastSyncedGovKey = k
      activeJurisdictions = (g.activeJurisdictions?.length ? [...g.activeJurisdictions] : ['global']) as JurisdictionId[]
      deprecationHorizonDays = g.deprecationHorizonDays ?? 90
      quorumRequired = g.quorumRequired ?? 1
      quorumTotal = g.quorumTotal ?? 1
      deterministicRetrieval = g.deterministicRetrieval !== false
    }
  })

  $effect(() => {
    const ap = activePolicy
    const apRoles = ap?.roles ?? []
    const apDomains = ap?.domains ?? []
    const key = ap
      ? `${ap.policyHash || ap.policyId}:${ap.maxPerDeal}:${ap.maxPerDay}:${ap.zeroConfMax}:${ap.sortPreference}:${ap.piiScrubMode}:${ap.requireAnchored}:${ap.killSwitch}:${apRoles.join(',')}:${apDomains.join(',')}`
      : ''
    if (ap && key !== lastSyncedPolicyHash) {
      lastSyncedPolicyHash = key
      roleBuyer = apRoles.includes('buyer')
      roleSeller = apRoles.includes('seller')
      maxPerDeal = String(ap.maxPerDeal)
      maxPerDay = String(ap.maxPerDay)
      zeroConfMax = String(ap.zeroConfMax ?? 1000)
      domainsText = apDomains.join(', ')
      sortPreference = ap.sortPreference ?? 'policy_fit'
      piiScrubMode = ap.piiScrubMode ?? 'redact'
      requireAnchored = ap.requireAnchored !== false
      killSwitch = Boolean(ap.killSwitch || s.autonomy?.killSwitch)
    }
  })

  const draftRoles = $derived(
    [roleBuyer ? 'buyer' : '', roleSeller ? 'seller' : ''].filter(Boolean)
  )
  const draftDomains = $derived(
    domainsText
      .split(',')
      .map((d) => d.trim().toLowerCase())
      .filter(Boolean)
  )
  const draftSpendConfig = $derived<SpendPolicyConfig>({
    policyId: activePolicy?.policyId ?? 'pol-default-both',
    policyHash: activePolicy?.policyHash,
    roles: draftRoles,
    domains: draftDomains,
    maxPerDeal: Math.max(1, parseInt(maxPerDeal, 10) || 1),
    maxPerDay: Math.max(1, parseInt(maxPerDay, 10) || 1),
    zeroConfMax: Math.max(0, parseInt(zeroConfMax, 10) || 0),
    sortPreference,
    piiScrubMode,
    requireAnchored,
    killSwitch
  })
  const livePolicyDagRules = $derived.by(() => {
    const lines = [
      `# Committed PolicyDAG (Mangle Datalog · Paper §14)`,
      `spend_cap_per_deal(${draftSpendConfig.maxPerDeal}).`,
      `spend_cap_per_day(${draftSpendConfig.maxPerDay}).`,
      `zero_conf_cap(${draftSpendConfig.zeroConfMax}).`,
      `pii_scrub_mode("${draftSpendConfig.piiScrubMode}").`,
      `require_anchored(${draftSpendConfig.requireAnchored ? 'true' : 'false'}).`,
      `kill_switch(${draftSpendConfig.killSwitch ? 'true' : 'false'}).`,
      `quorum_threshold(${quorumRequired}, ${quorumTotal}).`,
      `key_horizon_days(${deprecationHorizonDays}).`
    ]
    for (const r of draftSpendConfig.roles) lines.push(`role_enabled("${r}").`)
    for (const j of activeJurisdictions) lines.push(`jurisdiction_pack("${j}").`)
    lines.push(
      `allow_buy(Offer, Price) :- role_enabled("buyer"), kill_switch(false), Price <= ${draftSpendConfig.maxPerDeal}.`
    )
    return lines.join('\n')
  })
  const policyConflicts = $derived(
    detectPolicyConflicts(draftSpendConfig, {
      activeJurisdictions,
      deprecationHorizonDays,
      quorumRequired,
      quorumTotal
    })
  )
  const liveCombinedPolicyHash = $derived(
    computeCombinedPolicyHash(
      activePolicy?.policyHash || 'policydag-default',
      activeJurisdictions,
      deprecationHorizonDays,
      quorumRequired
    )
  )
  const policyDirty = $derived(
    !activePolicy ||
      activePolicy.maxPerDeal !== draftSpendConfig.maxPerDeal ||
      activePolicy.maxPerDay !== draftSpendConfig.maxPerDay ||
      (activePolicy.zeroConfMax ?? 1000) !== draftSpendConfig.zeroConfMax ||
      activePolicy.sortPreference !== draftSpendConfig.sortPreference ||
      activePolicy.piiScrubMode !== draftSpendConfig.piiScrubMode ||
      activePolicy.requireAnchored !== draftSpendConfig.requireAnchored ||
      activePolicy.killSwitch !== draftSpendConfig.killSwitch ||
      (activePolicy.roles ?? []).join(',') !== draftSpendConfig.roles.join(',') ||
      (activePolicy.domains ?? []).join(',') !== draftSpendConfig.domains.join(',')
  )

  async function saveGovernancePatch(patch: Record<string, unknown>, okMsg: string) {
    if (govBusy) return
    govBusy = true
    try {
      const r = await postJSON<{ ok?: boolean; error?: string }>('/v1/governance', patch)
      if (!r.ok || r.data.error) {
        onToast(r.data.error ?? 'Could not update governance settings', true)
        return
      }
      onToast(okMsg)
      await onRefresh()
    } finally {
      govBusy = false
    }
  }

  function toggleJurisdiction(id: JurisdictionId) {
    const exists = activeJurisdictions.includes(id)
    let next: JurisdictionId[]
    if (exists) {
      next = activeJurisdictions.filter((x) => x !== id)
      if (next.length === 0) next = ['global']
    } else {
      next = [...activeJurisdictions, id]
    }
    activeJurisdictions = next
    void saveGovernancePatch(
      { activeJurisdictions: next },
      `Active jurisdictions updated (${next.length} pack${next.length === 1 ? '' : 's'})`
    )
  }

  function setDeprecationHorizon(days: number) {
    deprecationHorizonDays = days
    void saveGovernancePatch({ deprecationHorizonDays: days }, `Key deprecation horizon set to ${days}d`)
  }

  function setQuorumThreshold(req: number, tot: number) {
    quorumRequired = req
    quorumTotal = tot
    void saveGovernancePatch({ quorumRequired: req, quorumTotal: tot }, `Quorum threshold set to ${req}-of-${tot} MuSig2`)
  }

  function autoResolvePolicyConflicts() {
    if (activeJurisdictions.includes('web_chat_shield') || activeJurisdictions.includes('wallet_spend_guard')) {
      piiScrubMode = 'block'
    }
    if (activeJurisdictions.includes('wallet_spend_guard') || activeJurisdictions.includes('community_md_pool')) {
      requireAnchored = true
      if ((parseInt(zeroConfMax, 10) || 0) > 500) zeroConfMax = '500'
    }
    if (activeJurisdictions.includes('overnight_autopilot')) {
      requireAnchored = true
    }
    onToast('Adjusted safety rules to resolve conflicts · click Save rules')
  }

  async function savePolicyRules(e?: Event) {
    e?.preventDefault()
    if (policyBusy) return
    const body: Record<string, unknown> = {
      roles: draftSpendConfig.roles,
      domains: draftSpendConfig.domains,
      maxPerDeal: draftSpendConfig.maxPerDeal,
      maxPerDay: draftSpendConfig.maxPerDay,
      zeroConfMax: draftSpendConfig.zeroConfMax,
      sortPreference: draftSpendConfig.sortPreference,
      piiScrubMode: draftSpendConfig.piiScrubMode,
      requireAnchored: draftSpendConfig.requireAnchored,
      killSwitch: draftSpendConfig.killSwitch
    }
    if (isMain && extensionsEnabled) {
      const ok = await onConfirm(
        'Save Mainnet spending rules',
        `Update Mainnet limits to ${draftSpendConfig.maxPerDeal} sats/purchase and ${draftSpendConfig.maxPerDay} sats/day?`
      )
      if (!ok) return
    }
    policyBusy = true
    try {
      const r = await operatorFetch('POST', '/v1/policies', body, 'Save spending & privacy rules')
      if (r && r.ok) {
        await postJSON('/v1/governance', {
          deterministicRetrieval,
          activeJurisdictions
        })
        onToast('Spending & privacy rules saved')
        await onRefresh()
      } else if (r) {
        const j = (await r.json().catch(() => ({}))) as { error?: string }
        onToast(j.error ?? 'Could not save rules', true)
      }
    } finally {
      policyBusy = false
    }
  }

  async function toggleAutoLock(auto: boolean) {
    if (anchorPolicyBusy) return
    anchorPolicyBusy = true
    try {
      const mode = auto ? 'auto' : 'manual'
      const r = await operatorJSON<{ ok?: boolean; error?: string }>('POST', '/v1/anchor/policy', { mode }, 'Update locking schedule')
      if (!r || !r.ok) {
        if (r) onToast(r.data.error ?? 'Could not update auto-lock setting', true)
        return
      }
      onToast(auto ? `Auto-lock every ${cadenceSec}s enabled` : 'Manual locking enabled')
      await onRefresh()
    } finally {
      anchorPolicyBusy = false
    }
  }

  async function copyPolicyDagRules() {
    await navigator.clipboard.writeText(livePolicyDagRules).catch(() => {})
    onToast('PolicyDAG rules copied')
  }

  async function rotateSigningKey() {
    if (keyBusy) return
    keyBusy = true
    try {
      const r = await postJSON<{ ok?: boolean; keyLifecycle?: { activeEpoch: number }; error?: string }>(
        '/v1/security/keys/rotate',
        { reason: 'Scheduled operator rotation' }
      )
      if (!r.ok || r.data.error) {
        onToast(r.data.error ?? 'Could not rotate signing key', true)
        return
      }
      const nextEpoch = r.data.keyLifecycle?.activeEpoch ?? (keyLifecycle?.activeEpoch ?? 0) + 1
      onToast(`Rotated to Epoch #${nextEpoch} · prior proofs remain valid`)
      await onRefresh()
    } finally {
      keyBusy = false
    }
  }

  async function revokeSigningKey() {
    if (keyBusy || !keyLifecycle) return
    const curEpoch = keyLifecycle.activeEpoch
    const ok = await onConfirm(
      `Revoke signing key Epoch #${curEpoch}?`,
      `Receipts signed under Epoch #${curEpoch} will fail verification immediately, and a fresh replacement Epoch #${curEpoch + 1} will be issued.`
    )
    if (!ok) return
    keyBusy = true
    try {
      const r = await postJSON<{ ok?: boolean; keyLifecycle?: { activeEpoch: number }; error?: string }>(
        '/v1/security/keys/revoke',
        { epoch: curEpoch, reason: 'Operator emergency revocation' }
      )
      if (!r.ok || r.data.error) {
        onToast(r.data.error ?? 'Could not revoke signing key', true)
        return
      }
      const nextEpoch = r.data.keyLifecycle?.activeEpoch ?? curEpoch + 1
      onToast(`Revoked Epoch #${curEpoch} · issued replacement Epoch #${nextEpoch}`)
      await onRefresh()
    } finally {
      keyBusy = false
    }
  }

  async function loadExtras() {
    if (marketEnabled) {
      try {
        const hr = await fetch('/v1/hubs')
        if (hr.ok) {
          const j = (await hr.json()) as { hubs?: HubCatalogEntry[] }
          hubs = j.hubs ?? []
        }
      } catch {}
    }
  }

  onMount(() => {
    void loadExtras()
  })

  let lastSeq = 0
  $effect(() => {
    if (!pulse || pulse.seq === lastSeq) return
    lastSeq = pulse.seq
    if (pulse.event === 'host_joined' || pulse.event === 'host_left' || pulse.event === 'hub_joined' || pulse.event === 'hub_left') {
      void loadExtras()
    }
  })

  async function switchNet(target: 'main' | 'test') {
    switchBusy = true
    switchMsg = ''
    try {
      const res = await switchNetworkProfile(target)
      if (!res || !res.ok) {
        switchMsg = res?.data?.error ?? 'Could not switch'
        return
      }
      if (res.data.daemonLive && res.data.url) {
        window.location.href = res.data.url
        return
      }
      switchMsg = `Switched profile (port ${res.data.port})`
    } finally {
      switchBusy = false
    }
  }

  const backupTargetPath = $derived(
    (s.autonomy?.backup?.target ?? '').replace(/^local:/, '')
  )

  async function runBackup() {
    backingUp = true
    try {
      const r = await operatorFetch('POST', '/v1/autonomy/backup', {}, 'Create encrypted backup')
      if (r && r.ok) {
        onToast('Backup created')
        await onRefresh()
      }
    } finally {
      backingUp = false
    }
  }

  async function saveBackupConfig(runNow = true) {
    if (backingUp) return
    backingUp = true
    try {
      const r = await operatorFetch(
        'POST',
        '/v1/autonomy/backup/config',
        { dir: backupDirInput.trim(), runNow },
        'Configure encrypted backups'
      )
      if (r && r.ok) {
        editingBackupDir = false
        onToast(runNow ? 'Encrypted backup enabled & snapshot saved' : 'Encrypted backup folder saved')
        await onRefresh()
      }
    } finally {
      backingUp = false
    }
  }

  async function joinHub(url: string) {
    const clean = url.trim()
    if (!clean || hubBusy) return
    hubBusy = clean
    try {
      const r = await operatorFetch('POST', '/v1/hubs', { url: clean }, `Connect ${shortHost(clean)}`)
      if (r && r.ok) {
        addHubUrl = ''
        onToast(`Connected ${shortHost(clean)}`)
        await Promise.all([loadExtras(), onRefresh()])
      }
    } finally {
      hubBusy = ''
    }
  }

  async function leaveHub(url: string) {
    if (hubBusy) return
    hubBusy = url
    try {
      const r = await operatorFetch('DELETE', `/v1/hubs?url=${encodeURIComponent(url)}`, undefined, `Disconnect ${shortHost(url)}`)
      if (r && r.ok) {
        onToast(`Disconnected ${shortHost(url)}`)
        await Promise.all([loadExtras(), onRefresh()])
      }
    } finally {
      hubBusy = ''
    }
  }
</script>

<div class="sheet-body">
  <!-- Card 1: Appearance & Home -->
  <div class="sec" data-testid="settings-card-appearance">
    <div class="row-hd">
      <div class="pol-title">
        <strong>Appearance &amp; home</strong>
        <span class="xs mut">
          {themePref === 'system' ? `Following system (${resolvedTheme})` : themePref === 'light' ? 'Light theme' : 'Dark theme'}
        </span>
      </div>
      <div class="seg" role="group" aria-label="Theme preference">
        <button
          type="button"
          class:on={themePref === 'system'}
          aria-pressed={themePref === 'system'}
          onclick={() => onChangeTheme('system')}
        >System</button>
        <button
          type="button"
          class:on={themePref === 'light'}
          aria-pressed={themePref === 'light'}
          onclick={() => onChangeTheme('light')}
        >Light</button>
        <button
          type="button"
          class:on={themePref === 'dark'}
          aria-pressed={themePref === 'dark'}
          onclick={() => onChangeTheme('dark')}
        >Dark</button>
      </div>
    </div>

    {#if extensionsEnabled && marketEnabled && onTogglePinStoreHome}
      <div class="row-hd">
        <span class="xs mut">Default starting tab</span>
        <div class="seg" role="group" aria-label="Default starting tab">
          <button
            type="button"
            class:on={!isStorePinnedHome}
            onclick={() => {
              if (isStorePinnedHome) onTogglePinStoreHome?.()
            }}
          >Spaces</button>
          <button
            type="button"
            class:on={isStorePinnedHome}
            onclick={() => {
              if (!isStorePinnedHome) onTogglePinStoreHome?.()
            }}
          >Store</button>
        </div>
      </div>
    {/if}

    {#if extensionsEnabled && onChangeShowFiatHints}
      <label class="chk">
        <input
          type="checkbox"
          checked={showFiatHints}
          data-testid="settings-toggle-fiat-hints"
          onchange={(e) => onChangeShowFiatHints?.(e.currentTarget.checked)}
        />
        <span class="sm">Show approximate USD hints (&lt;1¢) next to sats</span>
      </label>
    {/if}
  </div>

  <!-- Card 1b: Allowed Node Capabilities (BRC-179 Pinned Exposure Profile) -->
  <div class="sec" data-testid="settings-capabilities-card">
    <div class="row-hd">
      <div class="pol-title">
        <strong>Allowed Node Capabilities</strong>
        <span class="xs mut">
          {prettyProfileLabel(s.spendSafety?.capabilityProfile)}
          {#if (s.spendSafety?.capabilityCount ?? 0) > 0}
            · {s.spendSafety?.enabledCount ?? 0} of {s.spendSafety?.capabilityCount ?? 0} actions enabled
          {/if}
        </span>
      </div>
      <span class="xs ok" data-testid="capability-pin-badge">Pinned &amp; Verified ✓</span>
    </div>
    <span class="xs mut">
      Every exposed tool and vault action is checked against this build’s signed exposure profile before authentication runs. Private key export is permanently absent.
    </span>
    <div class="row-hd">
      <button
        type="button"
        class="link-acc"
        data-testid="toggle-manifest-inspect"
        onclick={() => void toggleManifestInspect()}
      >
        {showManifest ? 'Hide Capability Manifest ▾' : 'Inspect Capability Manifest ▸'}
      </button>
      {#if s.spendSafety?.capabilityFingerprint}
        <code class="xs mut mono">{shortHash(s.spendSafety.capabilityFingerprint, 10, 8)}</code>
      {/if}
    </div>

    {#if showManifest}
      <div class="pol-group" data-testid="brc179-manifest-xray">
        {#if manifestLoading}
          <span class="xs mut">Loading signed capability manifest…</span>
        {:else if manifestDoc}
          <div class="row-hd">
            <span class="xs mono mut">{manifestDoc.schema} · v{manifestDoc.manifest_version}</span>
            <button type="button" class="link-acc" onclick={() => void copyManifestJSON()}>Copy JSON</button>
          </div>
          <div class="xs mono mut" style="word-break: break-all;">
            SHA-256 Pin: {manifestDoc.fingerprint}
          </div>
          <div class="hl-list audit-scroll" style="max-height: 220px;">
            {#each manifestGroups as grp (grp.tier)}
              <div class="xs mut" style="padding: 6px 0 2px; font-weight: 600;">{grp.tier}</div>
              {#each grp.items as cap (cap.id)}
                {@const enabled = cap.allow !== null ? cap.allow : cap.tier === 'READ' || cap.tier === 'VERIFY'}
                <div class="hl-row" style="justify-content: space-between; gap: 8px;">
                  <span class="xs mono ink2" style="word-break: break-all;">{cap.id}</span>
                  <span class="xs mono" class:ok={enabled} class:mut={!enabled}>
                    {enabled ? 'enabled' : 'off'}
                  </span>
                </div>
              {/each}
            {/each}
          </div>
        {/if}
      </div>
    {/if}
  </div>

  <!-- Card 2: Privacy & Notarization (+ Optional Spending Safety when Extensions enabled) -->
  <form class="sec pol-sec" onsubmit={savePolicyRules} data-testid="governance-policy-section">
    {#if extensionsEnabled}
      <div class="pol-group">
        <div class="row-hd">
          <div class="pol-title">
            <strong>Spending safety</strong>
            <span class="xs mut">Keep automated rulebook actions comfortably inside your budget</span>
          </div>
          {#if policyConflicts.length > 0}
            <span class="xs bad">{policyConflicts.length} {policyConflicts.length === 1 ? 'alert' : 'alerts'}</span>
          {/if}
        </div>

        <div class="cap-grid-2">
          <label class="fld">
            <span class="xs mut" title={SATS_TOOLTIP}>
              Max per pack {showFiatHints ? `(${formatFiatApprox(parseInt(maxPerDeal, 10) || 0)})` : '(sats)'}
            </span>
            <input type="number" min="1" class="in num" bind:value={maxPerDeal} aria-label="Max per purchase (sats)" />
          </label>
          <label class="fld">
            <span class="xs mut" title={SATS_TOOLTIP}>
              Max per day {showFiatHints ? `(${formatFiatApprox(parseInt(maxPerDay, 10) || 0)})` : '(sats)'}
            </span>
            <input type="number" min="1" class="in num" bind:value={maxPerDay} aria-label="Max per day (sats)" />
          </label>
        </div>

        <label class="chk" class:danger-chk={killSwitch}>
          <input type="checkbox" bind:checked={killSwitch} />
          <span class="sm">Pause all spending (emergency stop)</span>
        </label>
      </div>
    {/if}

    <div class="pol-group">
      <div class="pol-title">
        <strong>Privacy &amp; notarization</strong>
        <span class="xs mut">Scrub personal info before sharing and notarize new drafts automatically</span>
      </div>

      <div class="row-hd">
        <span class="xs mut">Personal info before sharing</span>
        <div class="seg" role="group" aria-label="Remove personal info mode">
          <button
            type="button"
            class:on={piiScrubMode === 'redact'}
            onclick={() => (piiScrubMode = 'redact')}
          >Auto-remove</button>
          <button
            type="button"
            class:on={piiScrubMode === 'block'}
            onclick={() => (piiScrubMode = 'block')}
          >Block sharing</button>
        </div>
      </div>

      <label class="chk">
        <input type="checkbox" bind:checked={requireAnchored} />
        <span class="sm">Only let AI cite notarized notes</span>
      </label>

      <label class="chk">
        <input
          type="checkbox"
          checked={anchorMode === 'auto'}
          disabled={anchorPolicyBusy}
          onchange={(e) => void toggleAutoLock(e.currentTarget.checked)}
        />
        <span class="sm">Auto-notarize new drafts every {cadenceSec} seconds</span>
      </label>
    </div>

    <div class="row-hd pol-foot">
      <span class="xs" class:amber={policyDirty} class:mut={!policyDirty}>
        {policyDirty ? 'Unsaved changes' : 'Active across all connected AI apps'}
      </span>
      <button type="submit" class="btn-pri" disabled={policyBusy}>
        {policyBusy ? 'Saving…' : 'Save rules'}
      </button>
    </div>
  </form>

  <!-- Card 3: Extensions & Developer Mode -->
  <div class="sec" data-testid="settings-extensions-section">
    <div class="pol-title">
      <strong>Extensions</strong>
      <span class="xs mut">Optional Store, Wallet, and technical inspection tools</span>
    </div>

    {#if onChangeExtensionsEnabled}
      <label class="chk">
        <input
          type="checkbox"
          checked={extensionsEnabled}
          data-testid="settings-toggle-extensions"
          onchange={(e) => onChangeExtensionsEnabled?.(e.currentTarget.checked)}
        />
        <span class="sm"><strong>Enable Rulebook Store &amp; Wallet</strong></span>
      </label>
      <span class="xs mut">Reveals additional Store and Wallet controls for signed Rulebook archives.</span>
    {/if}

    {#if extensionsEnabled}
      <div class="row-hd">
        <div class="pol-title">
          <strong>Network profile</strong>
          <span class="xs mut">
            {isMain ? 'BSV Mainnet' : 'BSV Testnet'}
            {#if !live} · Reconnecting{/if}
          </span>
        </div>
      </div>

      <div class="row-hd">
        <div class="net-row">
          {#if isMain}
            <button type="button" class="btn-ghost" disabled={switchBusy} onclick={() => void switchNet('test')}>
              Switch to Testnet
            </button>
          {:else}
            <button type="button" class="btn-ghost" disabled={switchBusy} onclick={() => void switchNet('main')}>
              Switch to Mainnet
            </button>
          {/if}
        </div>
        {#if onOpenWallet}
          <button type="button" class="link-acc" onclick={onOpenWallet}>Open Wallet →</button>
        {/if}
      </div>
      {#if switchMsg}<span class="amber sm">{switchMsg}</span>{/if}
    {/if}

    <div class="dev-toggle-box">
      <label class="chk">
        <input
          type="checkbox"
          checked={developerMode}
          data-testid="toggle-developer-mode"
          onchange={(e) => onChangeDeveloperMode?.(e.currentTarget.checked)}
        />
        <span class="sm"><strong>Developer / Technical mode</strong></span>
      </label>
      <span class="xs mut">Show Git branches, AI activity wire, CLI/JSON views, compliance rules, and raw hashes.</span>
    </div>
  </div>

  <!-- 4. Progressive Disclosure: Advanced & Audit Log (Collapsed by Default) -->
  <section class="sec" aria-label="Advanced and audit log">
    <button
      type="button"
      class="adv-toggle"
      aria-expanded={showAdvanced}
      data-testid="advanced-compliance-toggle"
      onclick={() => (showAdvanced = !showAdvanced)}
    >
      <div class="pol-title">
        <strong>Advanced &amp; Audit Log</strong>
        <span class="xs mut">Activity history, backups, PolicyDAG rules &amp; signing keys</span>
      </div>
      <span class="xs mut adv-caret">{showAdvanced ? 'Hide ▾' : 'Show ▸'}</span>
    </button>

    {#if showAdvanced}
      <div class="adv-stack" transition:slide={accordionSlide(190)} data-testid="advanced-compliance-panel">
        <!-- Activity Audit Log -->
        <div class="pol-group" data-testid="access-audit-section">
          <div class="row-hd">
            <span class="grp-lbl">Recent AI access log</span>
            <span class="xs mono mut num">{accessAudit.length} events</span>
          </div>
          {#if accessAudit.length > 0}
            <div class="hl-list audit-scroll" role="list" aria-label="Recent memory access events">
              {#each accessAudit.slice(0, 12) as entry (entry.id)}
                {@const reqTier = clearanceTierForLevel(entry.requiredClearance)}
                <div class="hl-row audit-row" role="listitem" data-testid="access-audit-row">
                  <div class="audit-left">
                    <div class="hl-main">
                      <strong class="xs">{entry.actor}</strong>
                      <span class="mut2 xs">·</span>
                      <span class="mono xs ink2">
                        {prettyMemoryName(entry.shard)}{entry.seq ? ` #${entry.seq}` : ''}
                      </span>
                    </div>
                    <div class="xs mut audit-sub">
                      <span>{reqTier.label} note</span>
                      {#if entry.detail}
                        <span aria-hidden="true">·</span>
                        <span>{entry.detail}</span>
                      {/if}
                    </div>
                  </div>
                  <div class="audit-right">
                    <span
                      class="xs mono"
                      class:ok={entry.outcome === 'allowed'}
                      class:amber={entry.outcome === 'blocked_spv'}
                      class:bad={entry.outcome === 'blocked_clearance'}
                    >
                      {entry.outcome === 'allowed'
                        ? 'Allowed'
                        : entry.outcome === 'blocked_spv'
                          ? 'Blocked · Draft'
                          : `Blocked · ${reqTier.label}`}
                    </span>
                    <span class="mono xs mut num">{agoUnix(entry.at)}</span>
                  </div>
                </div>
              {/each}
            </div>
          {:else}
            <p class="xs mut">No AI reads recorded yet.</p>
          {/if}
        </div>

        <!-- Builder Presets & Extra Budget Controls -->
        <div class="pol-group" data-testid="builder-safety-presets">
          <div class="row-hd">
            <span class="grp-lbl">Safety preset</span>
            <div class="seg" role="group" aria-label="Agent safety preset">
              {#each BUILDER_PRESETS as preset (preset.id)}
                <button
                  type="button"
                  class:on={activePreset === preset.id}
                  aria-pressed={activePreset === preset.id}
                  disabled={govBusy}
                  data-testid={`preset-btn-${preset.id}`}
                  onclick={() => applyPreset(preset.id)}
                >
                  {preset.label}
                </button>
              {/each}
            </div>
          </div>
          <p class="xs mut">{getBuilderPreset(activePreset).summary}</p>
          <label class="fld">
            <span class="xs mut">Instant spend cap (sats)</span>
            <input type="number" min="0" class="in num" bind:value={zeroConfMax} aria-label="Zero-conf max (sats)" />
          </label>
          <label class="fld">
            <span class="xs mut">Preferred topics</span>
            <input type="text" class="in" bind:value={domainsText} placeholder="go, typescript, devops" aria-label="Preferred domains" />
          </label>
          <div class="chk-row">
            <label class="chk"><input type="checkbox" bind:checked={roleBuyer} /><span class="sm">Allow buying packs</span></label>
            <label class="chk"><input type="checkbox" bind:checked={roleSeller} /><span class="sm">Allow selling my packs</span></label>
          </div>
        </div>

        {#if marketEnabled && extensionsEnabled}
          <div class="pol-group">
            <div class="row-hd">
              <span class="grp-lbl">Store sources ({hubs.filter((h) => h.connected).length})</span>
              {#if onOpenMetrics}
                <button type="button" class="link-acc" onclick={onOpenMetrics}>Node Metrics →</button>
              {/if}
            </div>
            <form
              class="inline-row"
              onsubmit={(e) => {
                e.preventDefault()
                void joinHub(addHubUrl)
              }}
            >
              <input type="url" class="in" bind:value={addHubUrl} placeholder="https://overlay.example.com" />
              <button type="submit" class="btn-ghost" disabled={!addHubUrl.trim() || Boolean(hubBusy)}>Add</button>
            </form>
            {#if hubs.length > 0}
              <div class="hub-list">
                {#each hubs as h (h.url)}
                  <div class="hub-row">
                    <span>{shortHost(h.url)}</span>
                    {#if h.connected}
                      <button type="button" class="link-mut" disabled={hubBusy === h.url} onclick={() => void leaveHub(h.url)}>Disconnect</button>
                    {:else}
                      <button type="button" class="link-acc" disabled={hubBusy === h.url || !h.reachable} onclick={() => void joinHub(h.url)}>Connect</button>
                    {/if}
                  </div>
                {/each}
              </div>
            {/if}
          </div>
        {/if}

        <div class="pol-group" data-testid="encrypted-backup-section">
          <div class="row-hd">
            <span class="grp-lbl">Backups &amp; local search</span>
            <div class="row-actions">
              {#if s.autonomy?.backup?.configured}
                <button
                  type="button"
                  class="link-mut"
                  onclick={() => {
                    if (!editingBackupDir) backupDirInput = backupTargetPath
                    editingBackupDir = !editingBackupDir
                  }}
                >
                  {editingBackupDir ? 'Cancel' : 'Change folder'}
                </button>
                <button type="button" class="btn-ghost" disabled={backingUp} onclick={() => void runBackup()}>
                  {backingUp ? 'Backing up…' : 'Backup now'}
                </button>
              {/if}
            </div>
          </div>
          {#if !s.autonomy?.backup?.configured || editingBackupDir}
            <form
              class="inline-row"
              onsubmit={(e) => {
                e.preventDefault()
                void saveBackupConfig(!s.autonomy?.backup?.configured)
              }}
            >
              <input
                type="text"
                class="in"
                data-testid="backup-dir-input"
                bind:value={backupDirInput}
                placeholder="Default backups folder (or custom folder path)"
              />
              <button type="submit" class="btn-ghost" data-testid="backup-enable-btn" disabled={backingUp}>
                {backingUp ? 'Saving…' : s.autonomy?.backup?.configured ? 'Save folder' : 'Enable & Backup'}
              </button>
            </form>
          {/if}
          <p class="mut xs">
            Deterministic Mangle Datalog engine active.
            {' · '}
            {#if s.autonomy?.backup?.configured}
              {s.autonomy.backup.totalBackups} encrypted backups{s.autonomy.backup.lastSizeBytes ? ` (${fmtBytes(s.autonomy.backup.lastSizeBytes)})` : ''}{s.autonomy.backup.lastBackupAt ? ` · ${agoUnix(s.autonomy.backup.lastBackupAt)}` : ''}{backupTargetPath ? ` · ${backupTargetPath}` : ''}
            {:else}
              Automatic BRC-42 encrypted backups off · enable above to protect your notes &amp; state.
            {/if}
          </p>
        </div>

        <div class="pol-group">
          <label class="chk">
            <input
              type="checkbox"
              checked={complianceMode}
              data-testid="toggle-compliance-mode"
              onchange={(e) => onChangeComplianceMode?.(e.currentTarget.checked)}
            />
            <span class="sm">Show compliance &amp; jurisdiction details across Spaces and Store</span>
          </label>
          <label class="chk">
            <input
              type="checkbox"
              checked={deterministicRetrieval}
              disabled={govBusy}
              data-testid="toggle-deterministic-retrieval"
              onchange={(e) => {
                deterministicRetrieval = e.currentTarget.checked
                void saveGovernancePatch(
                  { deterministicRetrieval },
                  deterministicRetrieval ? 'Pinned search model active' : 'Dynamic search enabled'
                )
              }}
            />
            <span class="sm">Pin search model (prevent silent recall drift)</span>
          </label>
        </div>

        <div class="pol-group" data-testid="jurisdiction-packs-group">
          <div class="row-hd">
            <span class="grp-lbl">Compliance rule packs (PolicyDAG)</span>
            <code class="mono xs hash-tag" title={liveCombinedPolicyHash} data-testid="combined-policy-hash">
              PolicyDAGRoot: {shortHash(liveCombinedPolicyHash, 8, 4)}
            </code>
          </div>
          <div class="jur-grid" role="group" aria-label="Jurisdiction compliance packs">
            {#each JURISDICTION_PACKS as pack (pack.id)}
              {@const active = activeJurisdictions.includes(pack.id)}
              <button
                type="button"
                class="jur-btn"
                class:on={active}
                aria-pressed={active}
                disabled={govBusy}
                data-testid={`jur-toggle-${pack.id}`}
                onclick={() => toggleJurisdiction(pack.id)}
              >
                <span class="jur-head">
                  <strong>{pack.label}</strong>
                  <span class="mono xs" class:ok={active} class:mut={!active}>{active ? 'Active' : 'Off'}</span>
                </span>
                <span class="xs mut">{pack.summary}</span>
              </button>
            {/each}
          </div>

          {#if policyConflicts.length > 0}
            <div class="conflict-box" role="alert" data-testid="policy-conflict-alert">
              <div class="row-hd">
                <strong class="xs bad">PolicyDAG conflict detected</strong>
                <button type="button" class="link-acc xs" onclick={autoResolvePolicyConflicts}>
                  Auto-resolve draft →
                </button>
              </div>
              {#each policyConflicts as c (c.id)}
                <div class="conflict-row xs">
                  <span class="mono" class:bad={c.severity === 'error'} class:amber={c.severity === 'warn'}>
                    {c.severity === 'error' ? 'BLOCK' : 'WARN'}
                  </span>
                  <span class="ink2">{c.ruleA} ↔ {c.ruleB}</span>
                  <span class="mut">· {c.message}</span>
                </div>
              {/each}
            </div>
          {/if}
        </div>

        <div class="pol-dsl-box">
          <div class="row-hd">
            <span class="grp-lbl">Active PolicyDAG rules (Mangle)</span>
            <button type="button" class="link-acc xs" onclick={() => void copyPolicyDagRules()}>Copy rules</button>
          </div>
          <pre class="pol-code mono" data-testid="policydag-rules-preview">{livePolicyDagRules}</pre>
        </div>

        {#if keyLifecycle}
          <div class="pol-group" data-testid="key-lifecycle-section">
            <div class="row-hd">
              <span class="grp-lbl">Signing key lifecycle</span>
              <span class="xs mono ok">Epoch #{keyLifecycle.activeEpoch} · Active</span>
            </div>
            <div class="kl-meta xs mono mut">
              <span>{keyLifecycle.scheme}</span>
              <span aria-hidden="true">·</span>
              <span>Key {keyLifecycle.activePubPrefix}</span>
              {#if keyLifecycle.revokedEpochs.length > 0}
                <span aria-hidden="true">·</span>
                <span class="bad">{keyLifecycle.revokedEpochs.length} revoked</span>
              {/if}
            </div>
            <div class="kl-acts">
              <button
                type="button"
                class="btn-ghost"
                data-testid="rotate-key-btn"
                disabled={keyBusy}
                onclick={() => void rotateSigningKey()}
              >
                {keyBusy ? 'Working…' : 'Rotate key'}
              </button>
              <button
                type="button"
                class="btn-danger-ghost"
                data-testid="revoke-key-btn"
                disabled={keyBusy}
                onclick={() => void revokeSigningKey()}
              >
                Revoke Epoch #{keyLifecycle.activeEpoch}
              </button>
            </div>
            <div class="row-hd" data-testid="key-horizon-quorum">
              <span class="xs mut">Auto-rotate horizon (δᵢ)</span>
              <div class="seg" role="group" aria-label="Key deprecation horizon">
                {#each [14, 30, 90] as days (days)}
                  <button
                    type="button"
                    class:on={deprecationHorizonDays === days}
                    disabled={govBusy}
                    onclick={() => setDeprecationHorizon(days)}
                  >{days}d</button>
                {/each}
              </div>
            </div>
            <div class="row-hd">
              <span class="xs mut">Multi-party signing quorum (MuSig2)</span>
              <div class="seg" role="group" aria-label="Quorum co-signer threshold">
                <button
                  type="button"
                  class:on={quorumRequired === 1 && quorumTotal === 1}
                  disabled={govBusy}
                  onclick={() => setQuorumThreshold(1, 1)}
                >1-of-1</button>
                <button
                  type="button"
                  class:on={quorumRequired === 2 && quorumTotal === 3}
                  disabled={govBusy}
                  onclick={() => setQuorumThreshold(2, 3)}
                >2-of-3</button>
                <button
                  type="button"
                  class:on={quorumRequired === 3 && quorumTotal === 5}
                  disabled={govBusy}
                  onclick={() => setQuorumThreshold(3, 5)}
                >3-of-5</button>
              </div>
            </div>
          </div>
        {/if}

        <div class="pol-group">
          <button type="button" class="fold-btn" onclick={() => (showDev = !showDev)}>
            {showDev ? 'Hide node identity & JSON ▾' : 'Node identity & raw state JSON ▸'}
          </button>
          {#if showDev}
            <dl class="tech-kv mono">
              <dt>Identity</dt><dd>{shortHash(s.pub, 14, 10)}</dd>
              <dt>Metrics</dt>
              <dd>
                {#if onOpenMetrics}
                  <button type="button" class="link-acc" onclick={onOpenMetrics}>Open Metrics dashboard →</button>
                  <span class="mut"> · </span>
                {/if}
                <a class="link-acc" href="/v1/metrics" target="_blank" rel="noreferrer">/v1/metrics ↗</a>
              </dd>
            </dl>
            <button type="button" class="fold-btn" onclick={() => (showRaw = !showRaw)}>
              {showRaw ? 'Hide raw JSON ▾' : 'Inspect raw node state JSON ▸'}
            </button>
            {#if showRaw}
              <pre class="raw mono">{JSON.stringify(s, null, 2)}</pre>
            {/if}
          {/if}
        </div>
      </div>
    {/if}
  </section>
</div>

<style>
  .adv-toggle {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    width: 100%;
    background: transparent;
    border: 0;
    padding: 0.15rem 0;
    color: var(--ink);
    cursor: pointer;
    text-align: left;
  }
  .adv-caret {
    white-space: nowrap;
    flex-shrink: 0;
  }
  .adv-stack {
    display: flex;
    flex-direction: column;
    gap: 0.85rem;
    padding-top: 0.45rem;
  }
  .sheet-body {
    display: flex;
    flex-direction: column;
    gap: 1.1rem;
  }
  .sec {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    padding-bottom: 0.9rem;
    border-bottom: 1px solid var(--line);
  }
  .sec:last-child {
    border-bottom: 0;
  }
  .sec p {
    margin: 0;
  }
  .row-hd,
  .net-row,
  .inline-row,
  .hub-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.55rem;
    flex-wrap: wrap;
  }
  .row-actions {
    display: inline-flex;
    align-items: center;
    gap: 0.5rem;
  }
  .chk {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    color: var(--ink2);
    cursor: pointer;
  }
  .chk input {
    accent-color: var(--amber);
    margin: 0;
  }
  .in {
    flex: 1;
    min-width: 150px;
    background: var(--bg-deep);
    border: 1px solid var(--line2);
    border-radius: 7px;
    color: var(--ink);
    padding: 0.4rem 0.65rem;
    font-size: var(--text-sm);
  }
  .hub-list {
    display: flex;
    flex-direction: column;
  }
  .hub-row {
    padding: 0.42rem 0;
    border-top: 1px solid var(--line);
    font-size: var(--text-sm);
  }
  .btn-pri {
    background: var(--amber);
    color: var(--on-amber);
    border: 0;
    border-radius: 7px;
    padding: 0.38rem 0.8rem;
    font-size: var(--text-sm);
    font-weight: 600;
    cursor: pointer;
  }
  .btn-ghost {
    background: transparent;
    color: var(--ink2);
    border: 1px solid var(--line2);
    border-radius: 7px;
    padding: 0.36rem 0.75rem;
    font-size: var(--text-sm);
    cursor: pointer;
  }
  .link-acc,
  .link-mut,
  .fold-btn {
    background: none;
    border: 0;
    padding: 0;
    font-size: var(--text-sm);
    cursor: pointer;
    text-decoration: none;
    text-align: left;
  }
  .link-acc {
    color: var(--amber);
  }
  .link-mut,
  .fold-btn {
    color: var(--mut);
  }
  .tech-kv {
    margin: 0;
    display: grid;
    grid-template-columns: 76px minmax(0, 1fr);
    gap: 0.25rem 0.6rem;
    font-size: var(--text-sm);
  }
  .tech-kv dt {
    color: var(--mut2);
  }
  .tech-kv dd {
    margin: 0;
    color: var(--ink2);
  }
  .raw {
    margin: 0;
    padding: 0.65rem;
    max-height: 260px;
    overflow: auto;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 8px;
    font-size: 12px;
    color: var(--ink2);
  }
  .sm {
    font-size: var(--text-sm);
  }
  .xs {
    font-size: 12px;
  }
  .mut {
    color: var(--mut);
  }
  .amber {
    color: var(--amber);
  }

  .pol-sec {
    gap: 0.78rem;
  }
  .pol-title {
    display: flex;
    flex-direction: column;
    gap: 0.12rem;
  }
  .hash-tag {
    padding: 0.16rem 0.48rem;
    border-radius: 5px;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    color: var(--ink2);
  }
  .pol-group {
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
    padding: 0.65rem 0.75rem;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 8px;
  }
  .grp-lbl {
    font-size: 12.5px;
    font-weight: 600;
    color: var(--ink2);
  }
  .chk-row {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
  }
  .cap-grid-2 {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 0.55rem;
  }
  .dev-toggle-box {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    padding-top: 0.35rem;
  }
  .fld {
    display: flex;
    flex-direction: column;
    gap: 0.28rem;
  }
  .seg {
    display: inline-flex;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 7px;
    padding: 2px;
    gap: 2px;
  }
  .seg button {
    background: transparent;
    border: 0;
    border-radius: 5px;
    color: var(--mut);
    font-size: 12px;
    padding: 0.22rem 0.55rem;
    cursor: pointer;
  }
  .seg button.on {
    background: var(--amber-soft);
    color: var(--ink);
    font-weight: 600;
  }
  .danger-chk {
    color: var(--bad);
  }
  .pol-dsl-box {
    display: flex;
    flex-direction: column;
    gap: 0.38rem;
  }
  .pol-code {
    margin: 0;
    padding: 0.72rem 0.8rem;
    max-height: 240px;
    overflow: auto;
    background: var(--code-bg);
    border: 1px solid var(--line2);
    border-radius: 8px;
    font-size: 11.5px;
    line-height: 1.5;
    color: var(--code-ink);
    white-space: pre-wrap;
    word-break: break-word;
  }
  .pol-foot {
    padding-top: 0.15rem;
  }
  .jur-grid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 0.45rem;
  }
  .jur-btn {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 0.16rem;
    text-align: left;
    padding: 0.5rem 0.6rem;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 7px;
    color: var(--ink);
    cursor: pointer;
    transition: border-color 140ms var(--ease), background-color 140ms var(--ease);
  }
  .jur-btn:hover:not(:disabled) {
    border-color: var(--line2);
  }
  .jur-btn.on {
    border-color: var(--amber);
    background: var(--amber-soft);
  }
  .jur-head {
    display: flex;
    width: 100%;
    align-items: center;
    justify-content: space-between;
    gap: 0.4rem;
    font-size: 12.5px;
  }
  .conflict-box {
    display: flex;
    flex-direction: column;
    gap: 0.32rem;
    padding: 0.5rem 0.6rem;
    background: var(--bad-soft);
    border: 1px solid var(--bad-line);
    border-radius: 7px;
  }
  .conflict-row {
    display: flex;
    flex-wrap: wrap;
    gap: 0.35rem;
    line-height: 1.4;
  }
  .ok {
    color: var(--ok);
  }
  .bad {
    color: var(--bad);
  }
  .mut2 {
    color: var(--mut2);
  }
  .ink2 {
    color: var(--ink2);
  }
  .kl-meta {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 0.4rem;
  }
  .kl-acts {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 0.5rem;
  }
  .btn-danger-ghost {
    background: transparent;
    color: var(--bad);
    border: 1px solid var(--bad-line);
    border-radius: 7px;
    padding: 0.36rem 0.75rem;
    font-size: var(--text-sm);
    cursor: pointer;
  }
  .btn-danger-ghost:hover:not(:disabled) {
    background: var(--bad-soft);
  }
  .btn-danger-ghost:disabled {
    opacity: 0.5;
    cursor: default;
  }
  .hl-list {
    display: flex;
    flex-direction: column;
    border-top: 1px solid var(--line);
    margin-top: 0.15rem;
  }
  .audit-scroll {
    max-height: 260px;
    overflow-y: auto;
  }
  .hl-row {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.6rem;
    padding: 0.45rem 0;
    border-bottom: 1px solid var(--line);
  }
  .hl-row:last-child {
    border-bottom: 0;
  }
  .hl-main {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 0.32rem;
    min-width: 0;
  }
  .audit-row {
    align-items: flex-start;
  }
  .audit-left {
    display: flex;
    flex-direction: column;
    gap: 0.12rem;
    min-width: 0;
  }
  .audit-sub {
    display: flex;
    flex-wrap: wrap;
    gap: 0.32rem;
    line-height: 1.35;
  }
  .audit-right {
    display: flex;
    flex-direction: column;
    align-items: flex-end;
    gap: 0.1rem;
    flex-shrink: 0;
    white-space: nowrap;
  }
</style>
