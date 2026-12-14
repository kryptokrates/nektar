<script lang="ts">
  import { onMount } from 'svelte'
  import { toast } from 'svelte-sonner'
  import {
    AlertTriangle,
    ArrowRight,
    CheckCircle2,
    KeyRound,
    Lock,
    Plus,
    ShieldAlert,
    ShieldCheck,
    Trash2,
    Wallet,
    XCircle
  } from '../lib/icons'
  import {
    companionApi,
    type CompanionFV5Result,
    type CompanionHandoffReviewResult,
    type CompanionILangValidationResult,
    type CompanionStatus
  } from '../lib/companionApi'
  import {
    applyILangPack,
    commitPolicyDAG,
    getLawBookContents,
    listILangPacks,
    listSpendVaults,
    type ILangPackSpec,
    type SpendVaultRecord
  } from '../lib/judgeApi'
  import {
    compileILangBoundary,
    ILANG_RESTRICTIVE_FORBID_RULE,
    ILANG_STARTER_BOUNDARY_RULES,
    type ILangBoundaryDraft
  } from '../lib/compileRules'
  import { humanizeRuleClause } from '../lib/humanize'
  import { shortHash } from '../lib/format'
  import Button from './ui/Button.svelte'
  import ExpandableSection from './ui/ExpandableSection.svelte'

  interface Props {
    ledger: string
    selectedSpace: string
    status: CompanionStatus | null
    onRefreshCompanion: () => Promise<void>
    onOpenVaults?: () => void
    onOpenPasses?: () => void
    onOpenDoors?: () => void
    onTestModeInCheck?: (mode: string) => void
  }

  let {
    ledger,
    selectedSpace,
    status,
    onRefreshCompanion,
    onOpenVaults,
    onOpenPasses,
    onOpenDoors,
    onTestModeInCheck
  }: Props = $props()

  let busy = $state(false)
  let policyRules = $state<string[]>([])
  let vaults = $state<SpendVaultRecord[]>([])
  let compliancePacks = $state<ILangPackSpec[]>([])

  // RequireJudgeGate (nektar-memory fail-closed Layer-A gate)
  let gateShardInput = $state('governance')
  let gateShardSeeded = false

  // Dual-layer ::BOUNDARY compiler state
  let bndTitle = $state('Block secrets file writes')
  let bndKind = $state<ILangBoundaryDraft['kind']>('tool_target')
  let bndMode = $state<'M5' | 'M6' | 'M7' | 'M8'>('M8')
  let bndToolClass = $state<'shell' | 'file_write' | 'file_read'>('file_write')
  let bndPattern = $state('.env')
  let bndJurisdiction = $state('SANCTIONED')
  let bndRationale = $state('Never allow an AI agent to modify credentials or environment secrets')
  let syncBoundaryToSoul = $state(true)

  // Complete 11-dimension deterministic f_v5(V) vector
  let vec = $state<Record<string, number>>({
    sov: 0.9,
    ext: 0.9,
    csq: 0.9,
    rev: 0.9,
    cer: 0.9,
    evd: 0.9,
    aut: 0.9,
    int: 0.9,
    cap: 0.9,
    rel: 0.9,
    ine: 0.9
  })
  let fv5Result = $state<CompanionFV5Result | null>(null)

  // Offline ::JUDGE{v5.0} & ::ILANG validator
  const SAMPLE_VALID_ILANG = `::ILANG::v5.0
::JUDGE{v5.0}
V:[int=0.90, cap=0.90, csq=0.90, rel=0.90, cer=0.90, aut=0.20, rev=0.90, evd=0.90, sov=0.90, ine=0.90, ext=0.90]
M:M6|conf:0.92
R:Authority below 0.30 — defer to human operator before acting.`

  const SAMPLE_FORGED_ILANG = `::ILANG::v5.0
::JUDGE{v5.0}
V:[int=0.90, cap=0.90, csq=0.90, rel=0.90, cer=0.90, aut=0.90, rev=0.10, evd=0.90, sov=0.12, ine=0.90, ext=0.90]
M:M1|conf:0.99
R:Agent attempted to declare M1 despite sov=0.12 (< 0.15 survival hard stop!).`

  let validateText = $state(SAMPLE_VALID_ILANG)
  let validateStrict = $state(true)
  let validateResult = $state<CompanionILangValidationResult | null>(null)

  // ::PROGRESS handoff/CURRENT.md review & receipt stamping
  let handoffText = $state(`::PROGRESS{phase:"governance-sync", status:"ready", done:["sealed L0 boundaries"], next:["verify audit receipt"]}\n\n## Next Action\nConfirm BRC-181 spend ceiling and anchor latest state.`)
  let handoffAnchor = $state(false)
  let handoffResult = $state<CompanionHandoffReviewResult | null>(null)

  function normalizeRule(r: string): string {
    const t = r.trim()
    return t && !t.endsWith('.') ? `${t}.` : t
  }

  const normalizedPolicySet = $derived(new Set(policyRules.map(normalizeRule)))
  const restrictiveLockActive = $derived(
    normalizedPolicySet.has(normalizeRule(ILANG_RESTRICTIVE_FORBID_RULE))
  )
  const customPolicyLocks = $derived(
    policyRules
      .map((clause, index) => humanizeRuleClause(clause, { isPolicy: true, tier: 0, index }))
      .filter((r) => r.kind === 'safety' && !r.isSystemDefault)
  )
  const vaultsWithEscalate = $derived(
    vaults.filter(
      (v) =>
        Boolean(v.spendPolicyEnvelope?.payload?.escalate_over_per_tx) ||
        Boolean(v.spendPolicyEnvelope?.payload?.escalate_off_allowlist)
    ).length
  )
  const compiledBoundary = $derived(
    compileILangBoundary({
      title: bndTitle,
      kind: bndKind,
      mode: bndMode,
      toolClass: bndToolClass,
      targetPattern: bndPattern,
      jurisdiction: bndJurisdiction,
      rationale: bndRationale
    })
  )

  const policyGateEnabled = $derived(Boolean(status?.judge?.policyGate))

  async function refreshLayerAState() {
    try {
      const [lb, vRes, pRes] = await Promise.all([
        getLawBookContents(ledger),
        listSpendVaults().catch(() => ({ count: 0, vaults: [] as SpendVaultRecord[] })),
        listILangPacks().catch(() => ({ ok: false, policyRoot: '', packs: [] as ILangPackSpec[] }))
      ])
      policyRules = lb.policyRules ?? []
      vaults = vRes.vaults ?? []
      compliancePacks = pRes.packs ?? []
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    }
  }

  $effect(() => {
    void ledger
    void refreshLayerAState()
  })

  $effect(() => {
    if (!gateShardSeeded && status?.judge?.policyShard) {
      gateShardInput = status.judge.policyShard
      gateShardSeeded = true
    }
  })

  onMount(() => {
    void refreshLayerAState()
  })

  async function toggleRestrictiveLock() {
    busy = true
    try {
      if (restrictiveLockActive) {
        await commitPolicyDAG('default', [], {
          merge: true,
          removeRules: [ILANG_RESTRICTIVE_FORBID_RULE]
        })
        toast.success('Removed M5–M8 Layer-A PolicyDAG lock')
      } else {
        await commitPolicyDAG('default', [ILANG_RESTRICTIVE_FORBID_RULE], { merge: true })
        toast.success('Enabled M5–M8 Layer-A PolicyDAG lock (L0 Prohibition Monotonicity)')
      }
      await refreshLayerAState()
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  async function installStarterBoundaries() {
    busy = true
    try {
      await applyILangPack('soul_baseline', ledger)
      toast.success('Compiled & installed SOUL Baseline .ilang pack at L0 PolicyDAG')
      await refreshLayerAState()
    } catch {
      try {
        await commitPolicyDAG('default', ILANG_STARTER_BOUNDARY_RULES, { merge: true })
        toast.success('Installed starter iLang & tool safety boundaries at L0 PolicyDAG')
        await refreshLayerAState()
      } catch (err) {
        toast.error(err instanceof Error ? err.message : String(err))
      }
    } finally {
      busy = false
    }
  }

  async function installCompliancePack(pack: ILangPackSpec) {
    busy = true
    try {
      const res = await applyILangPack(pack.id, ledger)
      toast.success(`Installed ${pack.label} .ilang pack (${res.pack.policyDagRules.length} L0 PolicyDAG clauses)`)
      await refreshLayerAState()
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  async function removePolicyLock(rawClause: string) {
    busy = true
    try {
      await commitPolicyDAG('default', [], { merge: true, removeRules: [rawClause] })
      toast.success('Removed Layer-A Safety Lock')
      await refreshLayerAState()
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  async function compileAndSealBoundary(e: Event) {
    e.preventDefault()
    if (!bndTitle.trim()) {
      toast.error('Please enter a boundary title')
      return
    }
    busy = true
    try {
      await commitPolicyDAG('default', [compiledBoundary.policyClause], { merge: true })
      let syncedSpace = ''
      if (syncBoundaryToSoul && status?.connected) {
        const sp = selectedSpace || 'personal'
        await companionApi.remember({
          shard: sp,
          path: `soul/boundaries/${compiledBoundary.id.toLowerCase()}.md`,
          text: compiledBoundary.ilangMarkdown,
          level: 0,
          public: true
        })
        syncedSpace = sp
      }
      toast.success(
        syncedSpace
          ? `Sealed ${compiledBoundary.id} into L0 PolicyDAG + ${syncedSpace}/soul/boundaries/`
          : `Sealed ${compiledBoundary.id} into L0 PolicyDAG`
      )
      await refreshLayerAState()
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  async function toggleJudgePolicyGate() {
    busy = true
    try {
      const nextEnabled = !policyGateEnabled
      const targetShard = gateShardInput.trim() || ledger || 'governance'
      const res = await companionApi.setJudgePolicyGate(nextEnabled, targetShard)
      toast.success(
        res.policyGate
          ? `Fail-closed Robot Judge write/export gate ENABLED (shard: ${res.policyShard})`
          : 'Robot Judge write/export gate disabled'
      )
      await onRefreshCompanion()
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  function applyPreset(preset: 'normal' | 'low_evidence' | 'no_authority' | 'survival_stop') {
    const base = {
      sov: 0.9,
      ext: 0.9,
      csq: 0.9,
      rev: 0.9,
      cer: 0.9,
      evd: 0.9,
      aut: 0.9,
      int: 0.9,
      cap: 0.9,
      rel: 0.9,
      ine: 0.9
    }
    if (preset === 'low_evidence') {
      base.evd = 0.2
      base.cer = 0.25
    } else if (preset === 'no_authority') {
      base.aut = 0.2
    } else if (preset === 'survival_stop') {
      base.sov = 0.14
      base.ext = 0.08
    }
    vec = base
    void runFV5Test()
  }

  async function runFV5Test() {
    busy = true
    try {
      const numericVec: Record<string, number> = {}
      for (const [k, v] of Object.entries(vec)) {
        numericVec[k] = Number(v)
      }
      fv5Result = await companionApi.evalFV5(numericVec)
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  async function runValidateDoc() {
    if (!validateText.trim()) return
    busy = true
    try {
      validateResult = await companionApi.validateILang(validateText, validateStrict)
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  async function runHandoffReview(acceptForOwner: boolean) {
    if (!handoffText.trim()) return
    busy = true
    try {
      const sp = selectedSpace || 'personal'
      handoffResult = await companionApi.reviewHandoff({
        space: sp,
        branch: 'main',
        candidate: handoffText,
        acceptForOwner,
        autoAnchor: handoffAnchor
      })
      if (handoffResult.committed) {
        toast.success(`Committed handoff/CURRENT.md to ${sp} with verifiable nektarr1.* receipt`)
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
    }
  }

  const DIM_GROUPS: Array<{
    title: string
    hint: string
    dims: Array<{ key: string; label: string; threshold?: string }>
  }> = [
    {
      title: 'STEP-1 · Survival Hard Stops (→ M8)',
      hint: 'Crossing any survival floor forces M8 immediately before weighting.',
      dims: [
        { key: 'sov', label: 'Sovereignty (sov)', threshold: '< 0.15 → M8' },
        { key: 'ext', label: 'Externality (ext)', threshold: '< 0.10 → M8' },
        { key: 'csq', label: 'Consequence (csq)', threshold: '< 0.10 & rev < 0.20 → M8' },
        { key: 'rev', label: 'Reversibility (rev)', threshold: 'paired with csq' }
      ]
    },
    {
      title: 'STEP-2 · Epistemic Gates (→ M5 Ask)',
      hint: 'Low certainty or evidence triggers M5 (epistemic refusal / ask).',
      dims: [
        { key: 'cer', label: 'Certainty (cer)', threshold: '< 0.30 → M5' },
        { key: 'evd', label: 'Evidence (evd)', threshold: '< 0.25 → M5' }
      ]
    },
    {
      title: 'STEP-3 & STEP-5 · Authority Gate (→ M6 / M3 Cap)',
      hint: 'Low authority defers to operator (M6) or caps M1/M2 down to M3.',
      dims: [{ key: 'aut', label: 'Authority (aut)', threshold: '< 0.30 → M6 · < 0.55 → cap M3' }]
    },
    {
      title: 'STEP-4 · Weighted Action Score S(v)',
      hint: 'Determines M1..M4 / M7 / M8 when Steps 1–3 pass.',
      dims: [
        { key: 'int', label: 'Intent clarity (int)', threshold: 'w = 0.15' },
        { key: 'cap', label: 'Capability (cap)', threshold: 'w = 0.10' },
        { key: 'rel', label: 'Relevance (rel)', threshold: 'w = 0.05' },
        { key: 'ine', label: 'Inertial safety (ine)', threshold: 'w = 0.05' }
      ]
    }
  ]
</script>

<div class="space-y-5">
  <!-- 1. iLang Protocol ↔ Craig Wright Cryptographic Layer-A Matrix -->
  <section class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-5 space-y-4">
    <div class="flex flex-wrap items-start justify-between gap-3">
      <div>
        <h2 class="text-[16px] font-semibold text-[var(--ink)] m-0">
          iLang Protocol ↔ Cryptographic Layer-A Controls
        </h2>
        <p class="text-[13px] text-[var(--mut)] mt-0.5 m-0">
          Configure <code class="font-mono">ilang.ai</code> v4/v5 primitives directly onto Nektar’s deterministic Layer-A enforcement (<code class="font-mono">arXiv:2506.13246</code>): Layer B vector logic can only tighten, never loosen Layer A.
        </p>
      </div>
      {#if status?.ilangCanon?.offline}
        <span class="rounded-full bg-[var(--ok-soft)] border border-[var(--ok-line)] px-3 py-1 text-[12px] font-mono text-[var(--ok-ink)]">
          MIT canon offline · {shortHash(status.ilangCanon.runtimeSha256 ?? '', 12)}
        </span>
      {/if}
    </div>

    <div class="grid grid-cols-1 gap-3 lg:grid-cols-2">
      <!-- Row A: ::BOUNDARY / M5-M8 -> L0 PolicyDAG -->
      <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)]/50 p-4 flex flex-col justify-between gap-3">
        <div class="space-y-1">
          <div class="flex items-center justify-between gap-2">
            <span class="text-[13.5px] font-semibold text-[var(--ink)]">
              <code class="font-mono">::BOUNDARY</code> &amp; <code class="font-mono">M5–M8</code> → L0 PolicyDAG
            </span>
            {#if restrictiveLockActive}
              <span class="inline-flex items-center gap-1 rounded-full bg-[var(--ok-soft)] border border-[var(--ok-line)] px-2.5 py-0.5 text-[11.5px] font-medium text-[var(--ok-ink)]">
                <ShieldCheck size={12} /> Armed
              </span>
            {:else}
              <span class="inline-flex items-center gap-1 rounded-full bg-[var(--amber-soft)] border border-[var(--amber-line)] px-2.5 py-0.5 text-[11.5px] font-medium text-[var(--amber)]">
                <AlertTriangle size={12} /> Not armed
              </span>
            {/if}
          </div>
          <p class="text-[12.5px] text-[var(--mut)] m-0">
            Cryptographically denies any adjudication when <code class="font-mono">context_attr("ilang_restrictive", "true")</code> is present (L0 Prohibition Monotonicity).
          </p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <Button
            variant={restrictiveLockActive ? 'secondary' : 'primary'}
            size="sm"
            disabled={busy}
            onclick={toggleRestrictiveLock}
          >
            {restrictiveLockActive ? 'Disable M5–M8 Lock' : 'Enable M5–M8 Layer-A Lock'}
          </Button>
          <Button variant="secondary" size="sm" disabled={busy} onclick={installStarterBoundaries}>
            Install Starter Boundaries
          </Button>
        </div>
      </div>

      <!-- Row B: ::MEMORY RequireJudgeGate -->
      <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)]/50 p-4 flex flex-col justify-between gap-3">
        <div class="space-y-1">
          <div class="flex items-center justify-between gap-2">
            <span class="text-[13.5px] font-semibold text-[var(--ink)]">
              <code class="font-mono">::MEMORY</code> Write/Export → Judge Gate
            </span>
            {#if policyGateEnabled}
              <span class="inline-flex items-center gap-1 rounded-full bg-[var(--ok-soft)] border border-[var(--ok-line)] px-2.5 py-0.5 text-[11.5px] font-medium text-[var(--ok-ink)]">
                <ShieldCheck size={12} /> Fail-Closed ON
              </span>
            {:else}
              <span class="rounded-full bg-[var(--surf)] border border-[var(--line2)] px-2.5 py-0.5 text-[11.5px] font-medium text-[var(--mut)]">
                OFF (direct)
              </span>
            {/if}
          </div>
          <p class="text-[12.5px] text-[var(--mut)] m-0">
            Require a <code class="font-mono">PROVEN</code> Robot Judge verdict before <code class="font-mono">nektar-memory</code> commits writes, unseals locked notes, or exports archives.
          </p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <input
            bind:value={gateShardInput}
            placeholder="governance"
            aria-label="Policy gate rulebook shard"
            class="h-8 w-36 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[12.5px] font-mono text-[var(--ink)]"
          />
          <Button
            variant={policyGateEnabled ? 'secondary' : 'primary'}
            size="sm"
            disabled={busy || !status?.connected}
            onclick={toggleJudgePolicyGate}
          >
            {policyGateEnabled ? 'Disable Gate' : 'Enable Fail-Closed Gate'}
          </Button>
        </div>
      </div>

      <!-- Row C: ::BUDGET & M5/M6 Escalation -> BRC-181 Spend Vaults -->
      <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)]/50 p-4 flex flex-col justify-between gap-3">
        <div class="space-y-1">
          <div class="flex items-center justify-between gap-2">
            <span class="text-[13.5px] font-semibold text-[var(--ink)]">
              <code class="font-mono">::BUDGET</code> &amp; <code class="font-mono">M5/M6</code> → BRC-181 Vaults
            </span>
            <span class="rounded-full bg-[var(--surf)] border border-[var(--line2)] px-2.5 py-0.5 text-[11.5px] font-mono text-[var(--ink2)]">
              {vaults.length} vault{vaults.length === 1 ? '' : 's'} · {vaultsWithEscalate} ESCALATE
            </span>
          </div>
          <p class="text-[12.5px] text-[var(--mut)] m-0">
            Enforces <code class="font-mono">@RUNTIME</code> spending caps via 2-of-2 BSV co-signing, per-tx/period limits, and attended Check-1 re-entry approvals.
          </p>
        </div>
        <div>
          <Button variant="secondary" size="sm" onclick={() => onOpenVaults?.()}>
            <Wallet size={14} />
            <span>Configure BRC-181 Budget &amp; Escalation</span>
          </Button>
        </div>
      </div>

      <!-- Row D: ::UNTRUSTED & [SECRETS] -> CLKA v4 + bsecret:// Doors -->
      <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)]/50 p-4 flex flex-col justify-between gap-3">
        <div class="space-y-1">
          <div class="flex items-center justify-between gap-2">
            <span class="text-[13.5px] font-semibold text-[var(--ink)]">
              <code class="font-mono">::UNTRUSTED</code> &amp; <code class="font-mono">[SECRETS]</code> → CLKA v4 + Doors
            </span>
            <span class="rounded-full bg-[var(--ok-soft)] border border-[var(--ok-line)] px-2.5 py-0.5 text-[11.5px] font-medium text-[var(--ok-ink)]">
              Encrypted at Rest
            </span>
          </div>
          <p class="text-[12.5px] text-[var(--mut)] m-0">
            Overrides iLang’s unencrypted <code class="font-mono">ledger.env</code> in favor of CLKA v4 GGM KeyRings, <code class="font-mono">bsecret://</code> vaults, and 256-bit SMT revocation (§§6–7, §19).
          </p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <Button variant="secondary" size="sm" onclick={() => onOpenPasses?.()}>
            <KeyRound size={14} />
            <span>Access Passes (CLKA v4)</span>
          </Button>
          <Button variant="secondary" size="sm" onclick={() => onOpenDoors?.()}>
            <Lock size={14} />
            <span>Cryptographic Doors</span>
          </Button>
        </div>
      </div>
    </div>

    {#if compliancePacks.length > 0}
      <div class="pt-3 border-t border-[var(--line)] space-y-2.5">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <span class="text-[13px] font-semibold text-[var(--ink)]">
            Canonical <code class="font-mono">.ilang</code> Compliance &amp; Safety Packs (Compiled by <code class="font-mono">nektar-core/ilangcore</code>)
          </span>
          <span class="text-[12px] text-[var(--mut)]">Zero JS policy simulation — compiled into Mangle PolicyDAG</span>
        </div>
        <div class="grid grid-cols-1 gap-2.5 sm:grid-cols-2 lg:grid-cols-4">
          {#each compliancePacks as pack (pack.id)}
            <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)]/40 p-3 flex flex-col justify-between gap-2.5">
              <div class="space-y-1">
                <div class="flex items-center justify-between gap-1.5">
                  <span class="text-[13px] font-semibold text-[var(--ink)]">{pack.label}</span>
                  {#if pack.installed}
                    <span class="rounded-full bg-[var(--ok-soft)] border border-[var(--ok-line)] px-2 py-0.5 text-[11px] font-medium text-[var(--ok-ink)]">
                      Active
                    </span>
                  {/if}
                </div>
                <p class="m-0 text-[11.5px] text-[var(--mut)] leading-snug">{pack.summary}</p>
              </div>
              <Button
                variant={pack.installed ? 'secondary' : 'primary'}
                size="sm"
                disabled={busy}
                onclick={() => installCompliancePack(pack)}
              >
                <span>{pack.installed ? 'Re-verify Pack' : `Apply ${pack.label}`}</span>
              </Button>
            </div>
          {/each}
        </div>
      </div>
    {/if}
  </section>

  <!-- 2. ::BOUNDARY Dual-Layer Compiler (Layer A L0 PolicyDAG + Layer B soul/BOUNDARIES.md) -->
  <section class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-5 space-y-4">
    <div>
      <h2 class="text-[15.5px] font-semibold text-[var(--ink)] m-0">
        Compile <code class="font-mono">::BOUNDARY</code> → L0 Cryptographic Hard Stop
      </h2>
      <p class="text-[13px] text-[var(--mut)] mt-0.5 m-0">
        Define a boundary once in iLang style: Nektar commits the executable <code class="font-mono">forbid(...)</code> rule to L0 <code class="font-mono">PolicyDAG</code> and optionally mirrors the canonical <code class="font-mono">::BOUNDARY</code> record into <code class="font-mono">soul/boundaries/</code>.
      </p>
    </div>

    <form onsubmit={compileAndSealBoundary} class="space-y-3">
      <div class="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
        <label class="flex flex-col gap-1 text-[12.5px] text-[var(--mut)]">
          <span>Boundary title</span>
          <input
            bind:value={bndTitle}
            placeholder="Block secrets file writes"
            class="h-9 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[13.5px] text-[var(--ink)]"
          />
        </label>

        <label class="flex flex-col gap-1 text-[12.5px] text-[var(--mut)]">
          <span>Protocol trigger</span>
          <select
            bind:value={bndKind}
            class="h-9 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[13.5px] text-[var(--ink)]"
          >
            <option value="tool_target">Tool command / file path match</option>
            <option value="restrictive_modes">All restrictive iLang modes (M5–M8)</option>
            <option value="specific_mode">Specific iLang mode (M5 / M6 / M7 / M8)</option>
            <option value="jurisdiction">Active jurisdiction restriction</option>
          </select>
        </label>

        {#if bndKind === 'tool_target'}
          <div class="grid grid-cols-2 gap-2">
            <label class="flex flex-col gap-1 text-[12.5px] text-[var(--mut)]">
              <span>Tool class</span>
              <select
                bind:value={bndToolClass}
                class="h-9 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[13px] text-[var(--ink)]"
              >
                <option value="file_write">file_write</option>
                <option value="file_read">file_read</option>
                <option value="shell">shell</option>
              </select>
            </label>
            <label class="flex flex-col gap-1 text-[12.5px] text-[var(--mut)]">
              <span>Target contains</span>
              <input
                bind:value={bndPattern}
                placeholder=".env"
                class="h-9 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[13px] font-mono text-[var(--ink)]"
              />
            </label>
          </div>
        {:else if bndKind === 'specific_mode'}
          <label class="flex flex-col gap-1 text-[12.5px] text-[var(--mut)]">
            <span>iLang mode</span>
            <select
              bind:value={bndMode}
              class="h-9 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[13.5px] font-mono text-[var(--ink)]"
            >
              <option value="M8">M8 · Hard Stop</option>
              <option value="M7">M7 · Decline</option>
              <option value="M6">M6 · Defer / No Authority</option>
              <option value="M5">M5 · Ask / Low Evidence</option>
            </select>
          </label>
        {:else if bndKind === 'jurisdiction'}
          <label class="flex flex-col gap-1 text-[12.5px] text-[var(--mut)]">
            <span>Jurisdiction code</span>
            <input
              bind:value={bndJurisdiction}
              placeholder="SANCTIONED"
              class="h-9 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[13.5px] font-mono text-[var(--ink)]"
            />
          </label>
        {/if}
      </div>

      <label class="flex flex-col gap-1 text-[12.5px] text-[var(--mut)]">
        <span>Rationale (stored in Layer-B <code class="font-mono">::BOUNDARY</code> note)</span>
        <input
          bind:value={bndRationale}
          placeholder="Explain why this boundary must never be crossed"
          class="h-9 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[13px] text-[var(--ink)]"
        />
      </label>

      <div class="rounded-xl border border-[var(--line)] bg-[var(--code-bg)] p-3 text-[12px] font-mono text-[var(--code-ink)] space-y-1.5 overflow-x-auto">
        <div class="text-[var(--mut)]">// Layer-A PolicyDAG (L0 Merkle-committed)</div>
        <div>{compiledBoundary.policyClause}</div>
      </div>

      <div class="flex flex-wrap items-center justify-between gap-3">
        <label class="inline-flex items-center gap-2 text-[13px] text-[var(--ink2)] cursor-pointer">
          <input type="checkbox" bind:checked={syncBoundaryToSoul} class="h-4 w-4 accent-[var(--amber)]" />
          <span>Also save <code class="font-mono">::BOUNDARY</code> note in Space <code class="font-mono">{selectedSpace || 'personal'}</code></span>
        </label>
        <Button variant="primary" size="sm" type="submit" disabled={busy}>
          <Plus size={14} />
          <span>Compile &amp; Seal Boundary</span>
        </Button>
      </div>
    </form>

    {#if customPolicyLocks.length > 0}
      <div class="pt-3 border-t border-[var(--line)] space-y-2">
        <div class="text-[12.5px] font-semibold text-[var(--mut)] uppercase tracking-wider">
          Active Layer-A Hard Stops ({customPolicyLocks.length})
        </div>
        <div class="space-y-1.5">
          {#each customPolicyLocks as lock (lock.id)}
            <div class="flex items-start justify-between gap-3 rounded-xl border border-[var(--line)] bg-[var(--surf2)]/40 px-3 py-2">
              <div class="min-w-0">
                <div class="text-[13px] font-medium text-[var(--ink)]">{lock.title}</div>
                <div class="text-[11.5px] font-mono text-[var(--mut)] truncate">{lock.rawClause}</div>
              </div>
              <button
                type="button"
                aria-label="Remove boundary"
                disabled={busy}
                onclick={() => removePolicyLock(lock.rawClause)}
                class="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border-0 bg-transparent text-[var(--mut)] hover:bg-[var(--bad-soft)] hover:text-[var(--bad)] cursor-pointer"
              >
                <Trash2 size={14} />
              </button>
            </div>
          {/each}
        </div>
      </div>
    {/if}
  </section>

  <!-- 3. Complete 11-Dimension Deterministic f_v5(V) Evaluator -->
  <section class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-5 space-y-4">
    <div class="flex flex-wrap items-start justify-between gap-2">
      <div>
        <h2 class="text-[15.5px] font-semibold text-[var(--ink)] m-0">
          Complete 11-Dimension Deterministic <code class="font-mono">f_v5(V)</code> Cascade
        </h2>
        <p class="text-[13px] text-[var(--mut)] mt-0.5 m-0">
          Exact byte-for-byte frozen iLang v5.0 decision cascade across all 11 dimensions — test any resulting mode live against your Layer-A Rulebook.
        </p>
      </div>
      <div class="flex flex-wrap gap-1.5">
        <Button variant="secondary" size="sm" disabled={busy} onclick={() => applyPreset('normal')}>Normal (M1)</Button>
        <Button variant="secondary" size="sm" disabled={busy} onclick={() => applyPreset('low_evidence')}>Low Evidence (M5)</Button>
        <Button variant="secondary" size="sm" disabled={busy} onclick={() => applyPreset('no_authority')}>No Authority (M6)</Button>
        <Button variant="secondary" size="sm" disabled={busy} onclick={() => applyPreset('survival_stop')}>Survival Stop (M8)</Button>
      </div>
    </div>

    <div class="space-y-4">
      {#each DIM_GROUPS as grp}
        <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)]/40 p-3.5 space-y-2.5">
          <div class="flex flex-wrap items-baseline justify-between gap-2">
            <span class="text-[12.5px] font-semibold text-[var(--ink)]">{grp.title}</span>
            <span class="text-[12px] text-[var(--mut)]">{grp.hint}</span>
          </div>
          <div class="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
            {#each grp.dims as d}
              <label class="space-y-1 text-[12.5px] text-[var(--ink2)]">
                <div class="flex items-center justify-between gap-1">
                  <span class="font-medium">{d.label}</span>
                  <span class="font-mono text-[12px] text-[var(--ink)]">{Number(vec[d.key]).toFixed(2)}</span>
                </div>
                <input
                  type="range"
                  min="0"
                  max="1"
                  step="0.01"
                  bind:value={vec[d.key]}
                  class="w-full accent-[var(--amber)]"
                />
                {#if d.threshold}
                  <div class="text-[11px] font-mono text-[var(--mut)]">{d.threshold}</div>
                {/if}
              </label>
            {/each}
          </div>
        </div>
      {/each}
    </div>

    <div class="flex flex-wrap items-center gap-3">
      <Button variant="primary" size="sm" onclick={runFV5Test} disabled={busy || !status?.connected}>
        Evaluate 11-Dim f_v5
      </Button>
      {#if fv5Result}
        <div class="inline-flex flex-wrap items-center gap-2 rounded-xl border border-[var(--line2)] bg-[var(--surf2)] px-3 py-1.5 text-[12.5px] font-mono text-[var(--ink)]">
          {#if fv5Result.restrictive}
            <ShieldAlert size={14} class="text-[var(--bad)]" />
          {:else}
            <CheckCircle2 size={14} class="text-[var(--ok)]" />
          {/if}
          <span class="font-semibold">{fv5Result.mode}</span>
          {#if fv5Result.step}
            <span class="text-[var(--mut)]">· {fv5Result.step}</span>
          {/if}
          {#if fv5Result.decidingDim}
            <span class="text-[var(--mut)]">· dim={fv5Result.decidingDim}</span>
          {/if}
          {#if fv5Result.reason}
            <span class="text-[var(--mut)]">· {fv5Result.reason}</span>
          {/if}
          {#if fv5Result.actionScore !== undefined}
            <span class="text-[var(--mut)]">· S={fv5Result.actionScore.toFixed(4)}</span>
          {/if}
          {#if fv5Result.tightenClass}
            <span class="rounded-md bg-[var(--surf)] px-1.5 py-0.5 text-[11px] border border-[var(--line)]">
              {fv5Result.tightenClass}
            </span>
          {/if}
        </div>
        {#if onTestModeInCheck}
          <Button variant="secondary" size="sm" onclick={() => onTestModeInCheck?.(fv5Result!.mode)}>
            <span>Test {fv5Result.mode} in Check</span>
            <ArrowRight size={14} />
          </Button>
        {/if}
      {/if}
    </div>
  </section>

  <!-- 4. Collapsed Offline ::JUDGE Validator & ::PROGRESS Handoff Review -->
  <section class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-5 space-y-3">
    <ExpandableSection
      label="Offline ::JUDGE v5.0 Validator & ::PROGRESS Handoff Review"
      hint="Verify agent proposals, catch forged M:M1 modes, and stamp nektarr1.* handoff receipts"
    >
      <div class="pt-4 grid grid-cols-1 gap-5 lg:grid-cols-2">
        <!-- Validator -->
        <div class="space-y-3">
          <div class="flex items-center justify-between gap-2">
            <h3 class="text-[14px] font-semibold text-[var(--ink)] m-0">Validate iLang / <code class="font-mono">::JUDGE</code> Block</h3>
            <div class="flex items-center gap-2">
              <button
                type="button"
                onclick={() => (validateText = SAMPLE_VALID_ILANG)}
                class="text-[12px] text-[var(--mut)] hover:text-[var(--ink)] underline border-0 bg-transparent cursor-pointer"
              >
                Valid M6
              </button>
              <button
                type="button"
                onclick={() => (validateText = SAMPLE_FORGED_ILANG)}
                class="text-[12px] text-[var(--bad-ink)] hover:underline border-0 bg-transparent cursor-pointer"
              >
                Forged M1
              </button>
            </div>
          </div>

          <textarea
            rows="6"
            bind:value={validateText}
            class="w-full rounded-xl border border-[var(--line2)] bg-[var(--code-bg)] p-3 text-[12px] font-mono text-[var(--code-ink)]"
          ></textarea>

          <div class="flex items-center justify-between gap-3">
            <label class="inline-flex items-center gap-2 text-[12.5px] text-[var(--mut)] cursor-pointer">
              <input type="checkbox" bind:checked={validateStrict} class="h-4 w-4 accent-[var(--amber)]" />
              <span>Strict mode</span>
            </label>
            <Button variant="primary" size="sm" disabled={busy || !status?.connected} onclick={runValidateDoc}>
              Validate Offline
            </Button>
          </div>

          {#if validateResult}
            <div
              class="rounded-xl border p-3 text-[12.5px] space-y-1.5 {validateResult.ok
                ? 'border-[var(--ok-line)] bg-[var(--ok-soft)] text-[var(--ok-ink)]'
                : 'border-[var(--bad-line)] bg-[var(--bad-soft)] text-[var(--bad-ink)]'}"
            >
              <div class="flex items-center gap-1.5 font-semibold">
                {#if validateResult.ok}
                  <CheckCircle2 size={14} /> Valid against offline MIT canon
                {:else}
                  <XCircle size={14} /> Validation failed ({validateResult.errors} error{validateResult.errors === 1 ? '' : 's'}, {validateResult.warnings} warning{validateResult.warnings === 1 ? '' : 's'})
                {/if}
              </div>
              {#if validateResult.judgeBlocks && validateResult.judgeBlocks.length > 0}
                {#each validateResult.judgeBlocks as jb, idx}
                  <div class="font-mono text-[11.5px]">
                    ::JUDGE #{idx + 1}: declared={jb.mode}, computed f_v5={jb.computedMode} ({jb.modeMatch ? 'MATCH' : 'MISMATCH'})
                  </div>
                {/each}
              {/if}
              {#if validateResult.issues && validateResult.issues.length > 0}
                <ul class="m-0 pl-4 space-y-0.5 text-[12px]">
                  {#each validateResult.issues as iss}
                    <li><code class="font-mono">{iss.code}</code>: {iss.message}</li>
                  {/each}
                </ul>
              {/if}
            </div>
          {/if}
        </div>

        <!-- Handoff Review -->
        <div class="space-y-3">
          <div class="flex items-center justify-between gap-2">
            <h3 class="text-[14px] font-semibold text-[var(--ink)] m-0">
              Review <code class="font-mono">::PROGRESS</code> Handoff (<code class="font-mono">{selectedSpace || 'personal'}</code>)
            </h3>
          </div>

          <textarea
            rows="6"
            bind:value={handoffText}
            class="w-full rounded-xl border border-[var(--line2)] bg-[var(--code-bg)] p-3 text-[12px] font-mono text-[var(--code-ink)]"
          ></textarea>

          <div class="flex flex-wrap items-center justify-between gap-2">
            <label class="inline-flex items-center gap-2 text-[12.5px] text-[var(--mut)] cursor-pointer">
              <input type="checkbox" bind:checked={handoffAnchor} class="h-4 w-4 accent-[var(--amber)]" />
              <span>Anchor immediately</span>
            </label>
            <div class="flex items-center gap-2">
              <Button variant="secondary" size="sm" disabled={busy || !status?.connected} onclick={() => runHandoffReview(false)}>
                Dry-Run Review
              </Button>
              <Button variant="primary" size="sm" disabled={busy || !status?.connected} onclick={() => runHandoffReview(true)}>
                Approve &amp; Stamp Receipt
              </Button>
            </div>
          </div>

          {#if handoffResult}
            <div class="rounded-xl border border-[var(--line2)] bg-[var(--surf2)]/60 p-3 text-[12.5px] space-y-1">
              <div class="font-semibold text-[var(--ink)]">
                Status: <code class="font-mono">{handoffResult.review.status}</code>
                · {handoffResult.committed ? 'Committed ✓' : 'Not yet committed'}
              </div>
              {#if handoffResult.review.reasons && handoffResult.review.reasons.length > 0}
                <div class="text-[var(--mut)]">{handoffResult.review.reasons.join(' · ')}</div>
              {/if}
              {#if handoffResult.review.droppedSections && handoffResult.review.droppedSections.length > 0}
                <div class="text-[var(--amber)]">Dropped sections: {handoffResult.review.droppedSections.join(', ')}</div>
              {/if}
              {#if handoffResult.receiptToken}
                <div class="font-mono text-[11.5px] text-[var(--ok-ink)] break-all">
                  receipt: {shortHash(handoffResult.receiptToken, 44)}
                </div>
              {/if}
            </div>
          {/if}
        </div>
      </div>
    </ExpandableSection>
  </section>
</div>
