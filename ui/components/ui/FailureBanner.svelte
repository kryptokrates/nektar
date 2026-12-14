<script lang="ts">
  import {
    AlertTriangle,
    Ban,
    Copy,
    Lock,
    RefreshCw,
    ShieldAlert,
    X,
    XCircle
  } from '../../lib/icons'
  import { toast } from 'svelte-sonner'
  import {
    allowsBlindRetry,
    humanSourceBadge,
    type FailurePresentation
  } from '../../lib/failurePresentation'
  import { fmtSatsLabel } from '../../lib/copy'
  import { shortHash } from '../../lib/format'
  import Button from './Button.svelte'
  import XRayAccordion from './XRayAccordion.svelte'

  interface Props {
    failure: FailurePresentation
    busy?: boolean
    onCheckChain?: () => void
    onOpenVaults?: () => void
    onRetry?: () => void
    onDismiss?: () => void
  }

  let {
    failure,
    busy = false,
    onCheckChain,
    onOpenVaults,
    onRetry,
    onDismiss
  }: Props = $props()

  const badge = $derived(humanSourceBadge(failure))
  const canRetry = $derived(allowsBlindRetry(failure) && Boolean(onRetry))
  const tone = $derived.by<'amber' | 'bad' | 'neutral'>(() => {
    if (failure.class === 'uncertain-delivery' || failure.class === 'insufficient-funds' || failure.class === 'locked') {
      return 'amber'
    }
    if (failure.class === 'permission-denied') {
      return 'neutral'
    }
    return 'bad'
  })

  async function copyTxid() {
    if (!failure.txid) return
    try {
      await navigator.clipboard.writeText(failure.txid)
      toast.success('Transaction ID copied')
    } catch {
      toast.error('Clipboard copy unavailable')
    }
  }
</script>

<div
  role="alert"
  data-testid={`brc326-banner-${failure.class}`}
  class="rounded-2xl border p-4 sm:p-5 space-y-3.5 shadow-xs {tone === 'amber'
    ? 'border-[var(--amber-line)] bg-[var(--amber-soft)]'
    : tone === 'neutral'
      ? 'border-[var(--neutral-line)] bg-[var(--neutral-soft)]'
      : 'border-[var(--bad-line)] bg-[var(--bad-soft)]'}"
>
  <div class="flex items-start justify-between gap-3">
    <div class="flex items-start gap-3 min-w-0">
      <div
        class="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-xl {tone === 'amber'
          ? 'bg-[var(--amber)] text-[var(--on-amber)]'
          : tone === 'neutral'
            ? 'bg-[var(--ink2)] text-[var(--surf)]'
            : 'bg-[var(--bad)] text-white'}"
      >
        {#if failure.class === 'uncertain-delivery' || failure.class === 'insufficient-funds'}
          <AlertTriangle size={18} />
        {:else if failure.class === 'permission-denied'}
          <Ban size={18} />
        {:else if failure.class === 'locked'}
          <Lock size={17} />
        {:else if failure.class === 'policy-blocked'}
          <ShieldAlert size={18} />
        {:else}
          <XCircle size={18} />
        {/if}
      </div>

      <div class="min-w-0 space-y-1">
        <div
          class="text-[12px] font-bold tracking-wide uppercase {tone === 'amber'
            ? 'text-[var(--amber-ink)]'
            : tone === 'neutral'
              ? 'text-[var(--neutral-ink)]'
              : 'text-[var(--bad-ink)]'}"
        >
          {badge}
        </div>
        <h3 class="m-0 text-[16px] font-bold text-[var(--ink)] leading-snug">{failure.title}</h3>
        <p class="m-0 text-[14px] text-[var(--ink2)] leading-relaxed">{failure.guidance}</p>
      </div>
    </div>

    {#if onDismiss}
      <button
        type="button"
        aria-label="Dismiss alert"
        onclick={onDismiss}
        class="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border-0 bg-transparent text-[var(--mut)] hover:bg-[var(--surf)]/60 hover:text-[var(--ink)] cursor-pointer"
      >
        <X size={16} />
      </button>
    {/if}
  </div>

  {#if failure.class === 'uncertain-delivery'}
    <div class="rounded-xl border border-[var(--amber-line)] bg-[var(--surf)]/85 px-3.5 py-2.5 text-[13px] space-y-1.5">
      {#if failure.txid}
        <div class="flex flex-wrap items-center justify-between gap-2">
          <span class="text-[var(--mut)]">Candidate transaction</span>
          <span class="inline-flex items-center gap-1.5 font-medium text-[var(--ink)] mono">
            <code>{shortHash(failure.txid, 12, 10)}</code>
            <button
              type="button"
              onclick={copyTxid}
              aria-label="Copy transaction ID"
              class="inline-flex items-center gap-1 rounded-md border border-[var(--line2)] bg-[var(--surf2)] px-2 py-0.5 text-[12px] text-[var(--ink2)] hover:text-[var(--ink)] cursor-pointer"
            >
              <Copy size={12} />
              <span>Copy</span>
            </button>
          </span>
        </div>
      {/if}
      {#if failure.vaultId}
        <div class="flex items-center justify-between gap-2">
          <span class="text-[var(--mut)]">Spend Vault</span>
          <span class="font-medium text-[var(--ink)]">{failure.vaultId}</span>
        </div>
      {/if}
      {#if typeof failure.balanceSats === 'number'}
        <div class="flex items-center justify-between gap-2">
          <span class="text-[var(--mut)]">Recorded Vault Balance</span>
          <span class="font-semibold text-[var(--ink)] num mono">{fmtSatsLabel(failure.balanceSats)}</span>
        </div>
      {/if}
    </div>
  {/if}

  {#if (failure.class === 'uncertain-delivery' && (onCheckChain || onOpenVaults)) || canRetry}
    <div class="flex flex-wrap items-center gap-2">
      {#if failure.class === 'uncertain-delivery' && onCheckChain}
        <Button variant="primary" size="sm" disabled={busy} onclick={onCheckChain}>
          <RefreshCw size={14} />
          <span>{busy ? 'Checking chain...' : 'Check Chain & Reconcile'}</span>
        </Button>
      {/if}
      {#if failure.class === 'uncertain-delivery' && onOpenVaults}
        <Button variant="secondary" size="sm" onclick={onOpenVaults}>
          <span>View Vault Balance</span>
        </Button>
      {/if}
      {#if canRetry && onRetry}
        <Button variant="secondary" size="sm" disabled={busy} onclick={onRetry}>
          <RefreshCw size={14} />
          <span>Try Again</span>
        </Button>
      {/if}
    </div>
  {/if}

  <XRayAccordion title="Technical failure details" subtitle="Structured classification & diagnostics">
    <div class="space-y-1 text-[12.5px] text-[var(--code-ink)] mono break-all">
      <div>Schema: {failure.schema}</div>
      <div>Class: {failure.class} · Fault: {failure.fault} · Retry: {failure.retry}</div>
      <div>Code: {failure.code}{#if failure.source} · Source: {failure.source}{/if}</div>
      {#if failure.txid}<div>TxID: {failure.txid}</div>{/if}
      {#if failure.reservationSeq}<div>ReservationSeq: {failure.reservationSeq}</div>{/if}
      {#if failure.escalationId}<div>EscalationID: {failure.escalationId}</div>{/if}
      {#if failure.rawError}<div>Detail: {failure.rawError}</div>{/if}
    </div>
  </XRayAccordion>
</div>
