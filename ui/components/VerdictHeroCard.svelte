<script lang="ts">
  import { Popover } from 'bits-ui'
  import {
    AlertTriangle,
    ArrowRight,
    CheckCircle2,
    Copy,
    Download,
    GitBranch,
    HelpCircle,
    Info,
    Link2,
    Lock,
    ShieldAlert,
    XCircle
  } from '../lib/icons'
  import { toast } from 'svelte-sonner'
  import type { AdjudicateResponse } from '../lib/judgeApi'
  import { humanizeDerivation, humanizeVerdictHeadline } from '../lib/humanize'
  import { shortHash } from '../lib/format'
  import { buildOfflineVerifyUrl, fetchPublicAuditBundle } from '../lib/shareLink'
  import Button from './ui/Button.svelte'
  import ExpandableSection from './ui/ExpandableSection.svelte'
  import XRayAccordion from './ui/XRayAccordion.svelte'

  interface Props {
    result: AdjudicateResponse
    onUnlockHigherPass?: () => void
    onInspectGraph: () => void
    onSendToVerify: (bundleJSON: string) => void
  }

  let { result, onUnlockHigherPass, onInspectGraph, onSendToVerify }: Props = $props()

  const hero = $derived(
    humanizeVerdictHeadline(result.verdict, result.queryAtom, Boolean(result.partiallyRedacted))
  )
  const whySteps = $derived(humanizeDerivation(result.proof))
  const factCount = $derived(whySteps.filter((s) => s.kind === 'fact' || s.kind === 'check_absent').length)
  const ruleCount = $derived(whySteps.filter((s) => s.kind === 'rule' || s.kind === 'conclusion').length)

  const subtitle = $derived.by(() => {
    if (result.partiallyRedacted) {
      return 'This decision is valid, but confidential details are locked behind a higher Access Pass.'
    }
    if (result.verdict === 'PROVEN') {
      return `Proven by ${Math.max(ruleCount, 1)} ${ruleCount === 1 ? 'rule' : 'rules'} and ${factCount} verified ${factCount === 1 ? 'fact' : 'facts'}.`
    }
    if (result.verdict === 'DENIED') {
      return 'Stopped by a Safety Lock in your Rulebook.'
    }
    return 'No rule permits this request. The Judge stayed silent instead of guessing.'
  })

  function downloadReceipt() {
    if (!result.bundle) return
    const blob = new Blob([JSON.stringify(result.bundle, null, 2)], { type: 'application/json' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `nektar-${result.shard}-${result.verdict.toLowerCase()}.receipt.json`
    a.click()
    URL.revokeObjectURL(url)
    toast.success('Proof receipt downloaded')
  }

  async function copyVerificationCode() {
    if (!result.receiptToken) return
    try {
      await navigator.clipboard.writeText(result.receiptToken)
      toast.success('Verification code copied')
    } catch {
      toast.error('Clipboard copy unavailable')
    }
  }

  let sharingLink = $state(false)
  async function copyOfflineVerifyLink() {
    if (sharingLink) return
    sharingLink = true
    try {
      // Always prefer server-redacted public AuditBundle so private Tier-80 secrets never enter a URL!
      let bundle: Record<string, unknown> | null = null
      if (result.receiptToken) {
        bundle = await fetchPublicAuditBundle(result.receiptToken)
      }
      if (!bundle && result.bundle && typeof result.bundle === 'object' && !result.partiallyRedacted) {
        bundle = result.bundle as Record<string, unknown>
      }
      if (!bundle) {
        toast.error('No offline proof bundle available — download .receipt.json instead')
        return
      }
      const built = await buildOfflineVerifyUrl(bundle)
      if (!built.ok) {
        toast.error(built.reason)
        return
      }
      await navigator.clipboard.writeText(built.url)
      toast.success(`Offline verify link copied (${(built.compressedBytes / 1024).toFixed(1)} KB, zero upload)`)
    } catch {
      toast.error('Could not build offline verify link — download .receipt.json instead')
    } finally {
      sharingLink = false
    }
  }
</script>

<div class="space-y-5">
  <!-- Giant Traffic-Light Hero Banner -->
  <section
    aria-live="polite"
    class="rounded-2xl border p-7 shadow-[var(--shadow-card)] {hero.tone === 'ok'
      ? 'border-[var(--ok-line)] bg-[var(--ok-soft)]'
      : hero.tone === 'bad'
        ? 'border-[var(--bad-line)] bg-[var(--bad-soft)]'
        : hero.tone === 'warn'
          ? 'border-[var(--amber-line)] bg-[var(--amber-soft)]'
          : 'border-[var(--neutral-line)] bg-[var(--neutral-soft)]'}"
  >
    <div class="flex flex-wrap items-start justify-between gap-4">
      <div class="flex items-start gap-4 min-w-0">
        <div
          class="flex h-12 w-12 shrink-0 items-center justify-center rounded-2xl {hero.tone === 'ok'
            ? 'bg-[var(--ok)] text-white'
            : hero.tone === 'bad'
              ? 'bg-[var(--bad)] text-white'
              : hero.tone === 'warn'
                ? 'bg-[var(--amber)] text-white'
                : 'bg-[var(--ink2)] text-[var(--surf)]'}"
        >
          {#if hero.tone === 'ok'}
            <CheckCircle2 size={26} />
          {:else if hero.tone === 'bad'}
            <XCircle size={26} />
          {:else if hero.tone === 'warn'}
            <Lock size={24} />
          {:else}
            <HelpCircle size={26} />
          {/if}
        </div>

        <div class="min-w-0">
          <div
            class="text-[13px] font-bold tracking-wide uppercase {hero.tone === 'ok'
              ? 'text-[var(--ok-ink)]'
              : hero.tone === 'bad'
                ? 'text-[var(--bad-ink)]'
                : hero.tone === 'warn'
                  ? 'text-[var(--amber-ink)]'
                  : 'text-[var(--neutral-ink)]'}"
          >
            {hero.badge}
          </div>
          <h2 class="mt-1 mb-0 text-[24px] sm:text-[26px] font-bold tracking-tight text-[var(--ink)]">
            {hero.headline}
          </h2>
          <p class="mt-1.5 mb-0 text-[15px] text-[var(--ink2)]">{subtitle}</p>
        </div>
      </div>

      {#if result.partiallyRedacted && onUnlockHigherPass}
        <Button variant="primary" size="sm" onclick={onUnlockHigherPass}>
          <Lock size={15} />
          <span>Unlock with Higher Pass</span>
        </Button>
      {/if}
    </div>

    {#if result.attestationOnly}
      <div class="mt-5 flex items-start gap-2.5 rounded-xl border border-[var(--line2)] bg-[var(--surf)]/80 px-4 py-3 text-[13px] text-[var(--ink2)]">
        <Info size={16} class="shrink-0 mt-0.5 text-[var(--mut)]" />
        <span>
          Signed non-derivation attestation. To replay this independently offline, pair this proof receipt with the full Rulebook <code>.zip</code> snapshot.
        </span>
      </div>
    {/if}
  </section>

  <!-- Verified Human Answer Card (Output-as-a-Compiler) -->
  {#if result.compiledOutput && result.compiledOutput.spans.length > 0}
    <section class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-6 shadow-[var(--shadow-card)] space-y-4">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <h3 class="m-0 text-[16px] font-semibold text-[var(--ink)]">Verified Answer</h3>
        {#if result.compiledOutput.mode === 'deterministic_fallback'}
          <span class="inline-flex items-center gap-1.5 rounded-full border border-[var(--amber-line)] bg-[var(--amber-soft)] px-3 py-1 text-[13px] font-medium text-[var(--amber-ink)]">
            <AlertTriangle size={14} />
            <span>AI phrasing rejected · showing exact verified record</span>
          </span>
        {/if}
      </div>

      <div class="text-[16px] leading-relaxed text-[var(--ink)] flex flex-wrap items-baseline gap-x-1.5 gap-y-2">
        {#each result.compiledOutput.spans as sp}
          {#if sp.kind === 'verified_fact'}
            <span class="inline-flex items-baseline gap-1.5">
              <span class="font-medium text-[var(--ink)] underline decoration-[var(--ok)] decoration-2 underline-offset-4">
                {sp.text}
              </span>
              {#if sp.evidenceRef || sp.assertionId}
                <Popover.Root>
                  <Popover.Trigger
                    class="inline-flex items-center gap-1 rounded-full border border-[var(--ok-line)] bg-[var(--ok-soft)] px-2 py-0.5 text-[12px] font-semibold text-[var(--ok-ink)] cursor-pointer hover:bg-[var(--ok-soft-hi)]"
                  >
                    <span>{sp.evidenceRef || sp.assertionId} ✓</span>
                  </Popover.Trigger>
                  <Popover.Portal>
                    <Popover.Content
                      sideOffset={6}
                      class="z-60 w-[290px] rounded-xl border border-[var(--line2)] bg-[var(--popover-bg)] p-4 text-[var(--ink)] shadow-[var(--shadow-pop)] space-y-2"
                    >
                      <div class="text-[13px] font-semibold text-[var(--ok-ink)]">Verified source record</div>
                      <p class="m-0 text-[14px] text-[var(--ink)]">{sp.text}</p>
                      <div class="pt-2 border-t border-[var(--line)] text-[12px] text-[var(--mut)] mono space-y-0.5">
                        {#if sp.evidenceRef}<div>Source: {sp.evidenceRef}</div>{/if}
                        {#if sp.assertionId}<div>Assertion: {sp.assertionId}</div>{/if}
                        {#if sp.assertionHash}<div>Hash: {shortHash(sp.assertionHash)}</div>{/if}
                      </div>
                    </Popover.Content>
                  </Popover.Portal>
                </Popover.Root>
              {/if}
            </span>
          {:else}
            <span class="text-[var(--mut)]">{sp.text}</span>
          {/if}
        {/each}
      </div>
    </section>
  {/if}

  <!-- Layer 2: 1-Click Plain-English "Why this decision?" -->
  {#if whySteps.length > 0}
    <ExpandableSection label="Why this decision?" hint={`${whySteps.length} plain-English steps`}>
      <ol class="m-0 mt-3 space-y-2.5 pl-0 list-none">
        {#each whySteps as step, idx}
          <li class="flex items-start gap-3 rounded-xl border border-[var(--line)] bg-[var(--surf2)]/40 px-4 py-3">
            <span
              class="mt-0.5 flex h-6 w-6 shrink-0 items-center justify-center rounded-full text-[12px] font-bold {step.kind === 'conclusion'
                ? 'bg-[var(--ok)] text-white'
                : step.kind === 'check_absent'
                  ? 'bg-[var(--bad-soft)] text-[var(--bad-ink)]'
                  : 'bg-[var(--surf)] border border-[var(--line2)] text-[var(--ink2)]'}"
            >
              {idx + 1}
            </span>
            <div class="min-w-0">
              <p class="m-0 text-[15px] font-medium text-[var(--ink)]">{step.label}</p>
              <p class="mt-0.5 mb-0 text-[13px] text-[var(--mut)]">{step.detail}</p>
            </div>
          </li>
        {/each}
      </ol>
    </ExpandableSection>
  {/if}

  <!-- Clean Action Row -->
  <div class="flex flex-wrap items-center gap-2.5">
    {#if result.bundle}
      <Button variant="secondary" size="sm" onclick={downloadReceipt}>
        <Download size={15} />
        <span>Download Proof</span>
      </Button>
    {/if}
    {#if result.receiptToken}
      <Button variant="secondary" size="sm" onclick={copyVerificationCode}>
        <Copy size={15} />
        <span>Copy Code</span>
      </Button>
      <Button variant="secondary" size="sm" disabled={sharingLink} onclick={copyOfflineVerifyLink}>
        <Link2 size={15} />
        <span>{sharingLink ? 'Preparing link…' : 'Copy Verify Link'}</span>
      </Button>
    {/if}
    {#if result.proof}
      <Button variant="secondary" size="sm" onclick={onInspectGraph}>
        <GitBranch size={15} />
        <span>View Proof Tree</span>
      </Button>
    {/if}
    {#if result.bundle}
      <Button
        variant="ghost"
        size="sm"
        onclick={() => onSendToVerify(JSON.stringify(result.bundle, null, 2))}
      >
        <span>Check in Verify Tab</span>
        <ArrowRight size={15} />
      </Button>
    {/if}
  </div>

  <!-- Layer 3: Strictly Collapsed Technical Proof X-Ray -->
  <XRayAccordion title="Technical proof details" subtitle="Merkle roots, query atom & receipt digest">
    <div class="space-y-2.5 text-[13px] text-[var(--code-ink)] mono">
      <div>Query: {result.queryAtom}</div>
      <div>Verdict: {result.verdict} · DerivedTier: L{result.derivedTier ?? 0}</div>
      <div>PostStateRoot: {result.transition.postStateRoot}</div>
      <div>DerivationDigest: {result.derivationDigest}</div>
      <div>ABoxRoot: {result.aboxRoot}</div>
      <div>RulesRoot (Ψ): {result.rulesRoot}</div>
      {#if result.policyRoot}<div>PolicyRoot (π): {result.policyRoot}</div>{/if}
      <div>ClearanceRoot (K): {result.clearanceRoot}</div>
      {#if result.truthNote}
        <p class="mt-2 mb-0 text-[13px] text-[var(--mut)] font-sans">{result.truthNote}</p>
      {/if}
    </div>
  </XRayAccordion>
</div>
