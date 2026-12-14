<script lang="ts">
  import {
    AlertTriangle,
    CheckCircle2,
    Lock,
    Plus,
    RefreshCw,
    ShieldAlert,
    ShieldCheck,
    ShieldOff
  } from '../lib/icons'
  import { toast } from 'svelte-sonner'
  import {
    createSpendVault,
    freezeVaultPolicy,
    getVaultPolicyStatus,
    listSpendVaults,
    reconcileVaultReservation,
    retryVaultAutomaton,
    signAndAttachVaultPolicy,
    unfreezeVaultPolicy,
    type AllowanceSnapshot,
    type HeldReservation,
    type PolicyChangeSummary,
    type SpendVaultRecord
  } from '../lib/judgeApi'
  import {
    BRC326_SCHEMA,
    classifyApiFailure,
    type FailurePresentation
  } from '../lib/failurePresentation'
  import { fmtSatsLabel } from '../lib/copy'
  import { shortHash } from '../lib/format'
  import SideDrawer from './ui/SideDrawer.svelte'
  import Button from './ui/Button.svelte'
  import ConfirmDialog from './ui/ConfirmDialog.svelte'
  import FailureBanner from './ui/FailureBanner.svelte'
  import XRayAccordion from './ui/XRayAccordion.svelte'

  interface Props {
    open: boolean
    onOpenChange: (open: boolean) => void
    ledger: string
    liveTick?: number
    defaultAgentPubKey?: string
    embedded?: boolean
    onUpdated?: () => void
  }

  let {
    open = $bindable(),
    onOpenChange,
    ledger,
    liveTick = 0,
    defaultAgentPubKey = '',
    embedded = false,
    onUpdated
  }: Props = $props()

  let vaults = $state<SpendVaultRecord[]>([])
  let snapshots = $state<Record<string, AllowanceSnapshot>>({})
  let loading = $state(false)
  let busy = $state(false)
  let activeFailure = $state<FailurePresentation | null>(null)

  // Create vault form
  let creatingVault = $state(false)
  let newVaultId = $state('agent-vault-1')
  let newAgentPub = $state('')

  $effect(() => {
    if (defaultAgentPubKey && !newAgentPub.trim()) {
      newAgentPub = defaultAgentPubKey
    }
  })
  let newDepositSats = $state('5000')
  let newMaxFee = $state('500')

  // Guided Sign & Attach Spend Policy editor
  let editingVaultId = $state<string | null>(null)
  let polPerTx = $state('1000')
  let polPeriodCap = $state('5000')
  let polTotalBudget = $state('20000')
  let polMaxFee = $state('500')
  let polRateLimit = $state('10')
  let polBurstPerS = $state('3')
  let polAllowText = $state('')
  let polEscalatePerTx = $state(true)
  let polEscalateOffAllow = $state(false)
  let polPurpose = $state('Autonomous agent spend limits')
  let pendingDiff = $state<PolicyChangeSummary | null>(null)

  // Confirm dialogs (Unfreeze & Layer-3 manual reconciliation override)
  let unfreezeTarget = $state<SpendVaultRecord | null>(null)
  let manualOverrideTarget = $state<{
    vault: SpendVaultRecord
    res: HeldReservation
    confirmOnChain: boolean
  } | null>(null)

  async function refresh() {
    loading = true
    try {
      const list = await listSpendVaults()
      vaults = list.vaults ?? []
      const nextSnaps: Record<string, AllowanceSnapshot> = {}
      await Promise.all(
        vaults
          .filter((v) => Boolean(v.spendPolicyEnvelope))
          .map(async (v) => {
            try {
              nextSnaps[v.id] = await getVaultPolicyStatus(v.id)
            } catch {}
          })
      )
      snapshots = nextSnaps
    } catch (e) {
      activeFailure = classifyApiFailure(e)
    } finally {
      loading = false
    }
  }

  $effect(() => {
    if (open) {
      void liveTick
      void refresh()
    }
  })

  function openPolicyEditor(v: SpendVaultRecord) {
    editingVaultId = v.id
    pendingDiff = null
    const p = v.spendPolicyEnvelope?.payload
    polPerTx = String(p?.per_tx_cap ?? 1000)
    polPeriodCap = String(p?.period_cap ?? 5000)
    polTotalBudget = String(p?.total_budget ?? Math.max(v.balanceSats, 5000))
    polMaxFee = String(p?.max_fee ?? 500)
    polRateLimit = String(p?.rate_limit ?? 10)
    polBurstPerS = String(p?.cb_burst_per_s ?? 3)
    polAllowText = (p?.dest_allowlist ?? []).join(', ')
    polEscalatePerTx = Boolean(p?.escalate_over_per_tx ?? true)
    polEscalateOffAllow = Boolean(p?.escalate_off_allowlist ?? false)
    polPurpose = p?.purpose || `Spend limits for ${v.id}`
  }

  function buildPolicyPayload(dryRun: boolean) {
    const allow = polAllowText
      .split(/[\n,]+/)
      .map((s) => s.trim())
      .filter(Boolean)
    return {
      perTxCap: Math.max(1, parseInt(polPerTx, 10) || 1000),
      periodCap: Math.max(1, parseInt(polPeriodCap, 10) || 5000),
      totalBudget: Math.max(1, parseInt(polTotalBudget, 10) || 20000),
      maxFee: Math.max(1, parseInt(polMaxFee, 10) || 500),
      rateLimit: Math.max(1, parseInt(polRateLimit, 10) || 10),
      cbBurstPerS: Math.max(0, parseInt(polBurstPerS, 10) || 0),
      escalateOverPerTx: polEscalatePerTx,
      escalateOffAllowlist: polEscalateOffAllow,
      allowDestinations: allow,
      purpose: polPurpose.trim() || 'Spend limits',
      dryRun
    }
  }

  async function handleCreateVault() {
    busy = true
    activeFailure = null
    try {
      await createSpendVault({
        id: newVaultId.trim() || `vault-${Date.now()}`,
        shard: ledger,
        agentPubHex: newAgentPub.trim(),
        depositSats: Math.max(1000, parseInt(newDepositSats, 10) || 5000),
        maxFeeSats: Math.max(0, parseInt(newMaxFee, 10) || 500)
      })
      toast.success(`Created Spend Vault "${newVaultId.trim()}"`)
      creatingVault = false
      await refresh()
      onUpdated?.()
    } catch (e) {
      activeFailure = classifyApiFailure(e)
    } finally {
      busy = false
    }
  }

  async function handlePreviewOrSavePolicy(vault: SpendVaultRecord, confirmSave: boolean) {
    busy = true
    activeFailure = null
    try {
      if (!confirmSave && vault.spendPolicyEnvelope) {
        const dry = await signAndAttachVaultPolicy(vault.id, buildPolicyPayload(true))
        const hasWidened = (dry.diff?.widenedBounds?.length ?? 0) > 0 || (dry.diff?.addedDestinations?.length ?? 0) > 0
        if (hasWidened) {
          pendingDiff = dry.diff ?? null
          return
        }
      }
      await signAndAttachVaultPolicy(vault.id, buildPolicyPayload(false))
      toast.success(`Signed and attached spend limits to "${vault.id}"`)
      editingVaultId = null
      pendingDiff = null
      await refresh()
      onUpdated?.()
    } catch (e) {
      activeFailure = classifyApiFailure(e)
    } finally {
      busy = false
    }
  }

  async function handleFreeze(vault: SpendVaultRecord) {
    busy = true
    activeFailure = null
    try {
      await freezeVaultPolicy(vault.id, 'Operator emergency freeze')
      toast.success(`Froze spending on "${vault.id}"`)
      await refresh()
      onUpdated?.()
    } catch (e) {
      activeFailure = classifyApiFailure(e)
    } finally {
      busy = false
    }
  }

  async function confirmUnfreeze() {
    if (!unfreezeTarget) return
    busy = true
    activeFailure = null
    try {
      await unfreezeVaultPolicy(unfreezeTarget.id)
      toast.success(`Resumed spending on "${unfreezeTarget.id}"`)
      unfreezeTarget = null
      await refresh()
      onUpdated?.()
    } catch (e) {
      activeFailure = classifyApiFailure(e)
    } finally {
      busy = false
    }
  }

  async function handleCheckChainReconcile(vault: SpendVaultRecord, res: HeldReservation, manualConfirm?: boolean) {
    busy = true
    activeFailure = null
    try {
      const out = await reconcileVaultReservation(vault.id, res.seq, manualConfirm)
      if (out.outcome === 'confirmed_on_chain') {
        toast.success(`Transaction confirmed on chain · Vault "${vault.id}" updated`)
      } else if (out.outcome === 'not_found_rolled_back') {
        toast.success(`Transaction not found on chain · Reservation #${res.seq} rolled back safely`)
      } else if (out.outcome === 'still_uncertain' && out.failure) {
        activeFailure = out.failure
        toast.warning('Still uncertain — keeping reservation held safely')
      } else {
        toast.info('Reservation already reconciled')
      }
      manualOverrideTarget = null
      await refresh()
      onUpdated?.()
    } catch (e) {
      activeFailure = classifyApiFailure(e)
    } finally {
      busy = false
    }
  }

  async function handleRetryAutomaton(vault: SpendVaultRecord) {
    busy = true
    activeFailure = null
    try {
      await retryVaultAutomaton(vault.id)
      toast.success(`Replayed pending On-Chain Lock steps for "${vault.id}"`)
      await refresh()
      onUpdated?.()
    } catch (e) {
      activeFailure = classifyApiFailure(e)
    } finally {
      busy = false
    }
  }

  function uncertainFailureFor(vault: SpendVaultRecord, hr: HeldReservation): FailurePresentation {
    return {
      schema: BRC326_SCHEMA,
      class: 'uncertain-delivery',
      fault: 'none',
      retry: 'check-first',
      code: 'ERR_BROADCAST_UNCERTAIN',
      source: 'bsv-broadcast',
      title: 'Outcome Unknown — Check Transaction Before Retrying',
      guidance:
        'Delivery of this spend could not be confirmed. Funds remain reserved fail-closed until chain reconciliation confirms whether the transaction landed.',
      txid: hr.txid,
      vaultId: vault.id,
      balanceSats: vault.balanceSats,
      reservationSeq: hr.seq
    }
  }

  function pct(used: number, maxVal: number): number {
    if (!maxVal || maxVal <= 0) return 0
    return Math.min(100, Math.round((used / maxVal) * 100))
  }
</script>

{#snippet vaultBody()}
  <div class="space-y-5">
    {#if activeFailure}
      <FailureBanner
        failure={activeFailure}
        onDismiss={() => (activeFailure = null)}
      />
    {/if}

    <div class="flex items-center justify-between gap-3">
      <span class="text-[14px] text-[var(--mut)]">
        {vaults.length} {vaults.length === 1 ? 'vault' : 'vaults'} configured
      </span>
      <div class="flex items-center gap-2">
        <Button variant="secondary" size="sm" disabled={loading} onclick={() => void refresh()}>
          <RefreshCw size={14} />
          <span>Refresh</span>
        </Button>
        <Button variant="primary" size="sm" onclick={() => (creatingVault = !creatingVault)}>
          <Plus size={14} />
          <span>{creatingVault ? 'Close' : 'New Vault'}</span>
        </Button>
      </div>
    </div>

    {#if creatingVault}
      <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf2)]/50 p-4 space-y-3.5">
        <h3 class="m-0 text-[15px] font-semibold text-[var(--ink)]">Create Co-Signed Spend Vault</h3>
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <label class="flex flex-col gap-1">
            <span class="text-[13px] text-[var(--mut)]">Vault ID</span>
            <input
              bind:value={newVaultId}
              placeholder="agent-vault-1"
              class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px]"
            />
          </label>
          <label class="flex flex-col gap-1">
            <span class="text-[13px] text-[var(--mut)]">Initial Deposit (sats)</span>
            <input
              type="number"
              min="1000"
              bind:value={newDepositSats}
              class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px] num"
            />
          </label>
          <label class="flex flex-col gap-1 sm:col-span-2">
            <div class="flex items-center justify-between gap-2">
              <span class="text-[13px] text-[var(--mut)]">
                {defaultAgentPubKey ? 'BSV Desktop Public Key (or paste another agent key)' : 'Agent Public Key'}
              </span>
              {#if defaultAgentPubKey && newAgentPub.trim() !== defaultAgentPubKey}
                <button
                  type="button"
                  onclick={() => (newAgentPub = defaultAgentPubKey)}
                  class="rounded-md border border-[var(--line2)] bg-[var(--surf)] px-2 py-0.5 text-[11.5px] font-medium text-[var(--amber)] hover:bg-[var(--amber-soft)] cursor-pointer"
                >
                  Use BSV Desktop key
                </button>
              {/if}
            </div>
            <input
              bind:value={newAgentPub}
              placeholder={defaultAgentPubKey || '02...'}
              class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[13px] mono"
            />
          </label>
          <label class="flex flex-col gap-1">
            <span class="text-[13px] text-[var(--mut)]">Max Miner Fee (sats)</span>
            <input
              type="number"
              min="100"
              bind:value={newMaxFee}
              class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px] num"
            />
          </label>
        </div>
        <div class="flex justify-end gap-2">
          <Button variant="secondary" size="sm" onclick={() => (creatingVault = false)}>Cancel</Button>
          <Button variant="primary" size="sm" disabled={busy || !newAgentPub.trim()} onclick={handleCreateVault}>
            {busy ? 'Funding...' : 'Create & Fund Vault'}
          </Button>
        </div>
      </div>
    {/if}

    {#if vaults.length === 0 && !creatingVault}
      <div class="rounded-2xl border border-dashed border-[var(--line2)] bg-[var(--surf2)]/40 p-8 text-center space-y-2">
        <div class="mx-auto flex h-11 w-11 items-center justify-center rounded-xl border border-[var(--line)] bg-[var(--surf)] text-[var(--amber)]">
          <Lock size={20} />
        </div>
        <p class="m-0 text-[15px] font-semibold text-[var(--ink)]">No Spend Vaults yet</p>
        <p class="m-0 text-[14px] text-[var(--mut)]">
          Create a 2-of-2 vault so autonomous agents can only move funds when both your Rulebook and signed spending caps allow it.
        </p>
      </div>
    {:else}
      <div class="space-y-4">
        {#each vaults as vault (vault.id)}
          {@const snap = snapshots[vault.id]}
          {@const uncertainList = snap?.uncertainReservations ?? []}
          {@const hasUncertain = uncertainList.length > 0}
          <article
            data-testid={`spend-vault-card-${vault.id}`}
            class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-4 sm:p-5 shadow-xs space-y-4"
          >
            <div class="flex flex-wrap items-start justify-between gap-3">
              <div class="min-w-0">
                <div class="flex flex-wrap items-center gap-2">
                  <h3 class="m-0 text-[16px] font-semibold text-[var(--ink)]">{vault.id}</h3>
                  {#if hasUncertain}
                    <span class="inline-flex items-center gap-1 rounded-full border border-[var(--amber-line)] bg-[var(--amber-soft)] px-2.5 py-0.5 text-[12px] font-semibold text-[var(--amber-ink)]">
                      <AlertTriangle size={12} />
                      <span>Check Needed</span>
                    </span>
                  {:else if snap?.frozen}
                    <span class="inline-flex items-center gap-1 rounded-full border border-[var(--bad-line)] bg-[var(--bad-soft)] px-2.5 py-0.5 text-[12px] font-semibold text-[var(--bad-ink)]">
                      <ShieldOff size={12} />
                      <span>Frozen</span>
                    </span>
                  {:else if vault.spent}
                    <span class="rounded-full bg-[var(--neutral-soft)] px-2.5 py-0.5 text-[12px] font-medium text-[var(--mut)]">
                      Empty
                    </span>
                  {:else}
                    <span class="inline-flex items-center gap-1 rounded-full bg-[var(--ok-soft)] px-2.5 py-0.5 text-[12px] font-semibold text-[var(--ok-ink)]">
                      <CheckCircle2 size={12} />
                      <span>Active</span>
                    </span>
                  {/if}
                </div>
                <p class="mt-1 mb-0 text-[13px] text-[var(--mut)]">
                  Balance <strong class="text-[var(--ink)] num">{fmtSatsLabel(vault.balanceSats)}</strong>
                  · Rulebook <strong>{vault.shard}</strong>
                  · {vault.spendCount} {vault.spendCount === 1 ? 'spend' : 'spends'}
                </p>
              </div>
            </div>

            <!-- Uncertain Broadcast Reconciliation Panel (BRC-326 §4.7: NEVER a blind Retry button!) -->
            {#each uncertainList as hr (hr.seq)}
              <div class="space-y-2">
                <FailureBanner
                  failure={uncertainFailureFor(vault, hr)}
                  {busy}
                  onCheckChain={() => handleCheckChainReconcile(vault, hr)}
                />
                <!-- Layer-3 Strictly Contained Emergency Manual Override -->
                <XRayAccordion
                  title="Emergency manual override"
                  subtitle="Only if all chain lookups are unreachable"
                >
                  <div class="space-y-2.5 text-[13px] text-[var(--mut)]">
                    <p class="m-0">
                      Never force a rollback unless you independently verified on a block explorer that transaction
                      <code class="text-[var(--code-ink)]">{hr.txid || '(no txid)'}</code> was rejected.
                    </p>
                    <div class="flex flex-wrap gap-2">
                      <Button
                        variant="secondary"
                        size="sm"
                        disabled={busy}
                        onclick={() => (manualOverrideTarget = { vault, res: hr, confirmOnChain: true })}
                      >
                        Mark Confirmed on Chain
                      </Button>
                      <Button
                        variant="danger"
                        size="sm"
                        disabled={busy}
                        onclick={() => (manualOverrideTarget = { vault, res: hr, confirmOnChain: false })}
                      >
                        Force Rollback Reservation
                      </Button>
                    </div>
                  </div>
                </XRayAccordion>
              </div>
            {/each}

            <!-- BRC-181 Allowance Utilization Meters -->
            {#if snap}
              <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)]/40 p-3.5 space-y-2.5 text-[13px]">
                <div class="space-y-1">
                  <div class="flex items-center justify-between">
                    <span class="text-[var(--mut)]">Total Budget Used</span>
                    <span class="font-medium text-[var(--ink)] num mono">
                      {fmtSatsLabel(snap.spentTotal)} / {fmtSatsLabel(snap.totalBudget)}
                    </span>
                  </div>
                  <div class="h-1.5 rounded-full bg-[var(--line)] overflow-hidden">
                    <div class="h-full rounded-full bg-[var(--amber)]" style={`width: ${pct(snap.spentTotal, snap.totalBudget)}%`}></div>
                  </div>
                </div>
                <div class="space-y-1">
                  <div class="flex items-center justify-between">
                    <span class="text-[var(--mut)]">Rolling Window Spent</span>
                    <span class="font-medium text-[var(--ink)] num mono">
                      {fmtSatsLabel(snap.periodSpent)} / {fmtSatsLabel(snap.periodCap)}
                    </span>
                  </div>
                  <div class="h-1.5 rounded-full bg-[var(--line)] overflow-hidden">
                    <div class="h-full rounded-full bg-[var(--ok)]" style={`width: ${pct(snap.periodSpent, snap.periodCap)}%`}></div>
                  </div>
                </div>
                <div class="flex flex-wrap items-center justify-between gap-2 pt-1 text-[12.5px] text-[var(--mut)]">
                  <span>Single-tx cap: <strong class="text-[var(--ink)] num">{fmtSatsLabel(snap.perTxCap)}</strong></span>
                  <span>Rate: <strong class="text-[var(--ink)] num">{snap.rateCount}/{snap.rateLimit}</strong></span>
                  {#if snap.escalateOverPerTx || snap.escalateOffAllowlist}
                    <span class="text-[var(--amber-ink)] font-medium">Attended approval on</span>
                  {/if}
                </div>
                {#if snap.frozen && snap.freezeReason}
                  <p class="m-0 pt-1 text-[12.5px] text-[var(--bad-ink)]">
                    Freeze reason: {snap.freezeReason}
                  </p>
                {/if}
              </div>
            {/if}

            <!-- Pending Automaton Steps Retry -->
            {#if (vault.pendingAutomatonSteps?.length ?? 0) > 0}
              <div class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-[var(--amber-line)] bg-[var(--amber-soft)] px-3.5 py-2.5 text-[13px]">
                <span class="text-[var(--amber-ink)]">
                  {vault.pendingAutomatonSteps?.length} pending On-Chain Lock step(s) queued after spend.
                </span>
                <Button variant="secondary" size="sm" disabled={busy} onclick={() => handleRetryAutomaton(vault)}>
                  Retry Lock Step
                </Button>
              </div>
            {/if}

            <!-- Vault Actions -->
            <div class="flex flex-wrap items-center gap-2">
              <Button variant="secondary" size="sm" onclick={() => openPolicyEditor(vault)}>
                <ShieldCheck size={14} />
                <span>{vault.spendPolicyEnvelope ? 'Update Spend Limits' : 'Attach Spend Limits'}</span>
              </Button>
              {#if snap}
                {#if snap.frozen}
                  <Button variant="primary" size="sm" disabled={busy} onclick={() => (unfreezeTarget = vault)}>
                    Resume Spending
                  </Button>
                {:else}
                  <Button variant="danger" size="sm" disabled={busy} onclick={() => handleFreeze(vault)}>
                    <ShieldAlert size={14} />
                    <span>Emergency Freeze</span>
                  </Button>
                {/if}
              {/if}
            </div>

            <!-- Guided Sign & Attach Spend Policy Form -->
            {#if editingVaultId === vault.id}
              <div class="rounded-xl border border-[var(--line2)] bg-[var(--surf2)]/50 p-4 space-y-3.5">
                <h4 class="m-0 text-[14px] font-semibold text-[var(--ink)]">
                  {vault.spendPolicyEnvelope ? 'Supersede Signed Spend Limits' : 'Sign & Attach Spend Limits'}
                </h4>
                <div class="grid grid-cols-2 gap-2.5">
                  <label class="flex flex-col gap-1">
                    <span class="text-[12px] text-[var(--mut)]">Single-tx cap (sats)</span>
                    <input type="number" min="1" bind:value={polPerTx} class="h-9 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[13px] num" />
                  </label>
                  <label class="flex flex-col gap-1">
                    <span class="text-[12px] text-[var(--mut)]">Rolling window cap (sats)</span>
                    <input type="number" min="1" bind:value={polPeriodCap} class="h-9 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[13px] num" />
                  </label>
                  <label class="flex flex-col gap-1">
                    <span class="text-[12px] text-[var(--mut)]">Lifetime total budget (sats)</span>
                    <input type="number" min="1" bind:value={polTotalBudget} class="h-9 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[13px] num" />
                  </label>
                  <label class="flex flex-col gap-1">
                    <span class="text-[12px] text-[var(--mut)]">Max miner fee (sats)</span>
                    <input type="number" min="1" bind:value={polMaxFee} class="h-9 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[13px] num" />
                  </label>
                  <label class="flex flex-col gap-1">
                    <span class="text-[12px] text-[var(--mut)]">Max actions / min</span>
                    <input type="number" min="1" bind:value={polRateLimit} class="h-9 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[13px] num" />
                  </label>
                  <label class="flex flex-col gap-1">
                    <span class="text-[12px] text-[var(--mut)]">Burst freeze (actions/s)</span>
                    <input type="number" min="0" bind:value={polBurstPerS} class="h-9 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[13px] num" />
                  </label>
                </div>

                <label class="flex flex-col gap-1">
                  <span class="text-[12px] text-[var(--mut)]">Allowed recipient BSV addresses (comma separated)</span>
                  <input
                    bind:value={polAllowText}
                    placeholder="1A1z..., p2pkh:..."
                    class="h-9 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[13px] mono"
                  />
                </label>

                <div class="space-y-1.5 text-[13px]">
                  <label class="flex items-center gap-2 cursor-pointer">
                    <input type="checkbox" bind:checked={polEscalatePerTx} class="h-4 w-4 accent-[var(--amber)]" />
                    <span class="text-[var(--ink)]">Ask me before blocking spends over the single-tx cap</span>
                  </label>
                  <label class="flex items-center gap-2 cursor-pointer">
                    <input type="checkbox" bind:checked={polEscalateOffAllow} class="h-4 w-4 accent-[var(--amber)]" />
                    <span class="text-[var(--ink)]">Ask me before blocking spends to new destinations</span>
                  </label>
                </div>

                {#if pendingDiff}
                  <div class="rounded-xl border border-[var(--amber-line)] bg-[var(--amber-soft)] p-3 text-[13px] space-y-1.5">
                    <div class="font-semibold text-[var(--amber-ink)]">Review Widened Limits Before Signing</div>
                    {#each pendingDiff.widenedBounds ?? [] as w}
                      <div class="mono text-[12px] text-[var(--ink)]">+ {w}</div>
                    {/each}
                    {#each pendingDiff.addedDestinations ?? [] as d}
                      <div class="mono text-[12px] text-[var(--ink)]">+ Allow {d}</div>
                    {/each}
                  </div>
                {/if}

                <div class="flex justify-end gap-2">
                  <Button
                    variant="secondary"
                    size="sm"
                    onclick={() => {
                      editingVaultId = null
                      pendingDiff = null
                    }}
                  >
                    Cancel
                  </Button>
                  <Button
                    variant="primary"
                    size="sm"
                    disabled={busy}
                    onclick={() => handlePreviewOrSavePolicy(vault, Boolean(pendingDiff))}
                  >
                    {busy ? 'Signing...' : pendingDiff ? 'Confirm & Sign Update' : 'Sign & Attach'}
                  </Button>
                </div>
              </div>
            {/if}

            <XRayAccordion title="Vault & BRC-181 policy details" subtitle="2-of-2 script, outpoint & signed digest">
              <div class="space-y-1 text-[12.5px] text-[var(--code-ink)] mono break-all">
                <div>AgentPub: {vault.agentPubHex}</div>
                <div>Active UTXO: {vault.txid ? `${shortHash(vault.txid, 12, 8)}:${vault.vout}` : '(spent)'}</div>
                <div>LockingScript: {shortHash(vault.lockingScriptHex, 14, 10)}</div>
                {#if vault.spendPolicyDigestHex}
                  <div>BRC-181 Digest: {vault.spendPolicyDigestHex}</div>
                {/if}
                {#if snap}
                  <div>Policy Version: issued_at={snap.issuedAt} · nonce={snap.nonce}</div>
                {/if}
                {#if (vault.spendPolicyEnvelope?.payload?.dest_allowlist?.length ?? 0) > 0}
                  <div>Allowlist: {vault.spendPolicyEnvelope?.payload?.dest_allowlist.join(', ')}</div>
                {/if}
              </div>
            </XRayAccordion>
          </article>
        {/each}
      </div>
    {/if}
  </div>
{/snippet}

{#if embedded}
  {@render vaultBody()}
{:else}
  <SideDrawer
    bind:open
    {onOpenChange}
    title="Spending Limits"
    description="Set spending caps and approvals protected by your Rulebook."
  >
    {@render vaultBody()}
  </SideDrawer>
{/if}

<ConfirmDialog
  open={Boolean(unfreezeTarget)}
  title={`Resume spending on "${unfreezeTarget?.id || ''}"?`}
  description="This clears the latched emergency freeze so the agent can spend within its signed limits again."
  confirmLabel="Resume Spending"
  {busy}
  onConfirm={confirmUnfreeze}
  onCancel={() => (unfreezeTarget = null)}
/>

<ConfirmDialog
  open={Boolean(manualOverrideTarget)}
  title={manualOverrideTarget?.confirmOnChain
    ? 'Confirm transaction as settled on chain?'
    : 'Force rollback of uncertain reservation?'}
  description={manualOverrideTarget?.confirmOnChain
    ? `This marks txid ${manualOverrideTarget?.res.txid || '(unknown)'} as settled and keeps the ledger debit permanent.`
    : `DANGER: Only force rollback if you independently confirmed txid ${manualOverrideTarget?.res.txid || '(unknown)'} was rejected by BSV. Rolling back a transaction that later mines can cause a double-spend.`}
  confirmLabel={manualOverrideTarget?.confirmOnChain ? 'Mark Confirmed' : 'Force Rollback'}
  destructive={!manualOverrideTarget?.confirmOnChain}
  {busy}
  onConfirm={() => {
    if (manualOverrideTarget) {
      void handleCheckChainReconcile(
        manualOverrideTarget.vault,
        manualOverrideTarget.res,
        manualOverrideTarget.confirmOnChain
      )
    }
  }}
  onCancel={() => (manualOverrideTarget = null)}
/>
