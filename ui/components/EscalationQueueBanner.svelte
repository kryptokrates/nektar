<script lang="ts">
  import {
    AlertTriangle,
    Ban,
    CheckCircle2,
    Clock,
    ShieldCheck
  } from '../lib/icons'
  import { toast } from 'svelte-sonner'
  import {
    decideEscalation,
    listEscalations,
    type EscalationRecord
  } from '../lib/judgeApi'
  import {
    classifyApiFailure,
    type FailurePresentation
  } from '../lib/failurePresentation'
  import { fmtSatsLabel } from '../lib/copy'
  import { shortHash } from '../lib/format'
  import Button from './ui/Button.svelte'
  import FailureBanner from './ui/FailureBanner.svelte'

  interface Props {
    liveTick?: number
    vaultId?: string
    onDecided?: () => void
    onOpenVaults?: () => void
  }

  let { liveTick = 0, vaultId = '', onDecided, onOpenVaults }: Props = $props()

  let pending = $state<EscalationRecord[]>([])
  let busyId = $state('')
  let outcomeFailure = $state<FailurePresentation | null>(null)
  let outcomeSuccess = $state<{ title: string; txid?: string } | null>(null)

  async function refresh() {
    try {
      const res = await listEscalations({
        status: 'pending',
        vaultId: vaultId || undefined,
        limit: 20
      })
      pending = res.escalations ?? []
    } catch {
      // Quietly ignore if strict-readonly or offline; Layer 1 stays uncluttered
      pending = []
    }
  }

  $effect(() => {
    void liveTick
    void vaultId
    void refresh()
  })

  function isDoorEscalation(esc: EscalationRecord): boolean {
    return esc.kind === 'door_unlock'
  }

  function isILangEscalation(esc: EscalationRecord): boolean {
    return esc.kind === 'ilang_judge'
  }

  function triggerHeadline(esc: EscalationRecord): string {
    switch (esc.escalationKind) {
      case 'ilang_m3':
        return 'iLang M3 · Per-Item Confirmation Required'
      case 'ilang_m5':
        return 'iLang M5 · Insufficient Evidence / Ask Human'
      case 'ilang_m6':
        return 'iLang M6 · Outside Agent Authority / Defer'
      case 'top_door':
        return 'Crown-Jewel Top Door'
      case 'top_door_and_unsigned_handoff':
        return 'Crown-Jewel Top Door + Unconfirmed Handoff'
      case 'unsigned_handoff_door':
        return 'Unconfirmed Handoff — Agent edited next:'
      case 'replayed_handoff_door':
        return 'Stale Handoff Replay Hold'
      case 'over_per_tx_and_off_allowlist':
        return 'Over single-transaction limit AND new destination'
      case 'off_allowlist':
        return 'New destination not on allowlist'
      default:
        return 'Over single-transaction limit'
    }
  }

  const hasDoorItems = $derived(pending.some((e) => e.kind === 'door_unlock'))
  const hasILangItems = $derived(pending.some((e) => e.kind === 'ilang_judge'))
  const hasSpendItems = $derived(pending.some((e) => e.kind !== 'door_unlock' && e.kind !== 'ilang_judge'))
  const queueNoun = $derived(
    [hasDoorItems, hasILangItems, hasSpendItems].filter(Boolean).length > 1
      ? 'Approval'
      : hasILangItems
        ? 'iLang Judgment'
        : hasDoorItems
          ? 'Door Unlock'
          : 'Spend'
  )

  function minutesRemaining(expiresAt: number): string {
    const leftSec = Math.max(0, expiresAt - Math.floor(Date.now() / 1000))
    const mins = Math.ceil(leftSec / 60)
    return mins <= 1 ? '< 1 min left' : `${mins} min left`
  }

  async function handleDecide(esc: EscalationRecord, approve: boolean) {
    busyId = esc.id
    outcomeFailure = null
    outcomeSuccess = null
    try {
      const res = await decideEscalation(esc.id, approve)
      if (res.status === 'approved_executed') {
        const txid = res.vaultResult?.txid || res.autonomousResult?.txid || res.escalation.resultTxid
        if (isDoorEscalation(esc)) {
          outcomeSuccess = {
            title: `Approved single-use unlock for ${esc.destSummary}`,
            txid
          }
          toast.success('Door unlock approved after revocation & Rulebook re-check')
        } else if (isILangEscalation(esc)) {
          outcomeSuccess = {
            title: `Approved single-use iLang referral for ${esc.destSummary}`,
            txid
          }
          toast.success('iLang referral approved after PolicyDAG & Rulebook Check-1 re-check')
        } else {
          outcomeSuccess = {
            title: `Approved and executed ${fmtSatsLabel(esc.amountSats)} spend`,
            txid
          }
          toast.success('Spend approved after full limit re-check')
        }
      } else if (res.failure) {
        outcomeFailure = res.failure
        if (res.failure.class === 'permission-denied') {
          toast.info(
            isDoorEscalation(esc)
              ? 'Door unlock request declined'
              : isILangEscalation(esc)
                ? 'iLang referral declined'
                : 'Spend request declined'
          )
        } else if (res.failure.class === 'uncertain-delivery') {
          toast.warning('Broadcast outcome unknown — check transaction before retrying')
        } else {
          toast.error(res.failure.title)
        }
      }
      await refresh()
      onDecided?.()
    } catch (e) {
      outcomeFailure = classifyApiFailure(e)
      await refresh()
    } finally {
      busyId = ''
    }
  }
</script>

{#if pending.length > 0 || outcomeFailure || outcomeSuccess}
  <div class="space-y-3" data-testid="escalation-queue-region">
    {#if outcomeSuccess}
      <div class="flex flex-wrap items-center justify-between gap-3 rounded-2xl border border-[var(--ok-line)] bg-[var(--ok-soft)] px-4 py-3.5">
        <div class="flex items-center gap-2.5 min-w-0">
          <CheckCircle2 size={18} class="text-[var(--ok)] shrink-0" />
          <div class="min-w-0">
            <p class="m-0 text-[14px] font-semibold text-[var(--ok-ink)]">{outcomeSuccess.title}</p>
            {#if outcomeSuccess.txid}
              <p class="m-0 text-[12.5px] text-[var(--ok-ink)]/85 mono truncate">
                {outcomeSuccess.txid.startsWith('nektarr1.') ? 'Receipt' : 'TxID'}: {shortHash(outcomeSuccess.txid, 14, 10)}
              </p>
            {/if}
          </div>
        </div>
        <button
          type="button"
          onclick={() => (outcomeSuccess = null)}
          class="border-0 bg-transparent text-[12px] font-medium text-[var(--ok-ink)] cursor-pointer hover:underline"
        >
          Dismiss
        </button>
      </div>
    {/if}

    {#if outcomeFailure}
      <FailureBanner
        failure={outcomeFailure}
        {onOpenVaults}
        onDismiss={() => (outcomeFailure = null)}
      />
    {/if}

    {#if pending.length > 0}
      <section
        aria-label="Pending spend approvals"
        data-testid="escalation-queue-banner"
        class="rounded-2xl border border-[var(--amber-line)] bg-[var(--amber-soft)] p-5 shadow-[var(--shadow-card)] space-y-4"
      >
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="flex items-start gap-3">
            <div class="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-xl bg-[var(--amber)] text-[var(--on-amber)]">
              <AlertTriangle size={18} />
            </div>
            <div>
              <div class="text-[12px] font-bold uppercase tracking-wide text-[var(--amber-ink)]">
                Approval Needed · {pending.length} Held {queueNoun} {pending.length === 1 ? 'Request' : 'Requests'}
              </div>
              <p class="mt-0.5 mb-0 text-[14px] text-[var(--ink2)]">
                {#if hasILangItems && !hasDoorItems && !hasSpendItems}
                  Held without issuing a <code class="font-mono">PROVEN</code> receipt. Approving re-checks <code class="font-mono">PolicyDAG</code>, <code class="font-mono">RulesRoot</code>, and <code class="font-mono">RevocationSMTRoot</code> before granting a single-use approval.
                {:else if hasDoorItems && !hasSpendItems}
                  Held without decrypting <code class="font-mono">bsecret://</code> secrets. Approving re-checks device <code class="font-mono">RevocationSMTRoot</code> and L0 Rulebook prohibitions before issuing a 5-minute single-use grant.
                {:else}
                  Held without signing or moving funds. Approving re-checks all spending limits, freeze status, and Rulebook rules from the start before broadcast.
                {/if}
              </p>
            </div>
          </div>
          {#if onOpenVaults}
            <Button variant="secondary" size="sm" onclick={onOpenVaults}>
              <span>Inspect Vaults</span>
            </Button>
          {/if}
        </div>

        <div class="space-y-3">
          {#each pending as esc (esc.id)}
            <article
              data-testid={`escalation-item-${esc.id}`}
              class="rounded-xl border border-[var(--line)] bg-[var(--surf)] p-4 space-y-3"
            >
              <div class="flex flex-wrap items-start justify-between gap-3">
                <div class="min-w-0 space-y-1">
                  <div class="flex flex-wrap items-center gap-2">
                    <span class="text-[15px] font-semibold text-[var(--ink)]">
                      {isDoorEscalation(esc)
                        ? `Unlock ${esc.destSummary}`
                        : isILangEscalation(esc)
                          ? `Adjudicate ${esc.destSummary}`
                          : fmtSatsLabel(esc.amountSats)}
                    </span>
                    <span class="rounded-full border border-[var(--amber-line)] bg-[var(--amber-soft)] px-2.5 py-0.5 text-[12px] font-medium text-[var(--amber-ink)]">
                      {triggerHeadline(esc)}
                    </span>
                  </div>
                  {#if isDoorEscalation(esc)}
                    <p class="m-0 text-[13px] text-[var(--mut)] break-words">
                      {#if esc.vaultId}Vault <strong>{esc.vaultId}</strong> · {/if}Device <span class="mono">{shortHash(esc.originToken, 8, 6)}</span>
                      {#if esc.escalationReason} · {esc.escalationReason}{/if}
                    </p>
                  {:else if isILangEscalation(esc)}
                    <p class="m-0 text-[13px] text-[var(--mut)] break-words">
                      Rulebook <strong>{esc.shard || 'default'}</strong>
                      {#if esc.originToken} · Actor <span class="mono">{shortHash(esc.originToken, 8, 6)}</span>{/if}
                      {#if esc.escalationReason} · {esc.escalationReason}{/if}
                    </p>
                  {:else}
                    <p class="m-0 text-[13px] text-[var(--mut)] break-all">
                      To <span class="font-medium text-[var(--ink2)] mono">{esc.destSummary}</span>
                      {#if esc.vaultId} · Vault <strong>{esc.vaultId}</strong>{/if}
                      · Agent <span class="mono">{shortHash(esc.originToken, 8, 6)}</span>
                      · Fee {fmtSatsLabel(esc.feeSats)}
                    </p>
                  {/if}
                </div>

                <span class="inline-flex items-center gap-1 text-[12px] text-[var(--mut)] shrink-0">
                  <Clock size={13} />
                  <span>{minutesRemaining(esc.expiresAt)}</span>
                </span>
              </div>

              <div class="flex flex-wrap items-center gap-2.5 pt-1">
                <Button
                  variant="primary"
                  size="sm"
                  disabled={busyId === esc.id}
                  onclick={() => handleDecide(esc, true)}
                >
                  <ShieldCheck size={14} />
                  <span>{busyId === esc.id ? 'Re-checking...' : 'Approve & Re-Check'}</span>
                </Button>
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={busyId === esc.id}
                  onclick={() => handleDecide(esc, false)}
                >
                  <Ban size={14} />
                  <span>Decline</span>
                </Button>
              </div>
            </article>
          {/each}
        </div>
      </section>
    {/if}
  </div>
{/if}
