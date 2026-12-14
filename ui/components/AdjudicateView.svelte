<script lang="ts">
  import { untrack } from 'svelte'
  import {
    CalendarClock,
    CheckCircle2,
    Code2,
    KeyRound,
    Link2,
    ShieldAlert,
    Sparkles,
    Upload
  } from '../lib/icons'
  import { toast } from 'svelte-sonner'
  import {
    assertLawBookFacts,
    getLawBookContents,
    listAccessPasses,
    runAdjudicate,
    type AccessPassRecord,
    type AdjudicateResponse,
    type LawBookContents
  } from '../lib/judgeApi'
  import { generateQuestionCards, type GeneratedQuestionCard } from '../lib/questionGen'
  import { formatDateShort } from '../lib/humanize'
  import { classifyApiFailure, type FailurePresentation } from '../lib/failurePresentation'
  import Button from './ui/Button.svelte'
  import ExpandableSection from './ui/ExpandableSection.svelte'
  import FailureBanner from './ui/FailureBanner.svelte'
  import ModalDialog from './ui/ModalDialog.svelte'
  import EscalationQueueBanner from './EscalationQueueBanner.svelte'
  import VerdictHeroCard from './VerdictHeroCard.svelte'
  import ProofGraphDrawer from './ProofGraphDrawer.svelte'

  interface Props {
    ledger: string
    liveTick?: number
    initialQueryAtom?: string
    initialAtAnchor?: number
    initialPass?: AccessPassRecord | null
    initialILangMode?: string
    onRefreshState?: () => void
    onOpenVaults?: () => void
    onSendToVerify: (bundleJSON: string) => void
  }

  let {
    ledger,
    liveTick = 0,
    initialQueryAtom = '',
    initialAtAnchor,
    initialPass = null,
    initialILangMode = '',
    onRefreshState,
    onOpenVaults,
    onSendToVerify
  }: Props = $props()

  let contents = $state<LawBookContents | null>(null)
  let passes = $state<AccessPassRecord[]>([])
  let selectedCardId = $state('')
  let fieldValues = $state<Record<string, string>>({})

  // Quiet inline context controls
  let selectedPassId = $state('owner')
  let selectedAnchor = $state<string>('latest')
  let selectedILangMode = $state<string>('')
  let partnerProofs = $state<Array<{ label: string; delegation: Record<string, unknown> }>>([])
  let partnerModalOpen = $state(false)
  let partnerProofText = $state('')

  // Optional Glass Wall phrasing preview (strictly collapsed)
  let previewAiWording = $state(false)
  let aiWordingMode = $state<'safe' | 'tampered'>('safe')
  let useRawQuery = $state(false)
  let rawQueryText = $state('')

  let busy = $state(false)
  let result = $state<AdjudicateResponse | null>(null)
  let checkFailure = $state<FailurePresentation | null>(null)
  let graphOpen = $state(false)

  const questionCards = $derived(generateQuestionCards(contents))
  const activeCard = $derived<GeneratedQuestionCard>(
    questionCards.find((c) => c.id === selectedCardId) ?? questionCards[0]
  )
  const activePasses = $derived(passes.filter((p) => p.status === 'active'))
  const anchors = $derived(contents?.anchors ?? [])

  async function refreshContext() {
    try {
      const [c, p] = await Promise.all([getLawBookContents(ledger), listAccessPasses(ledger)])
      contents = c
      passes = p.passes ?? []
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    }
  }

  $effect(() => {
    void ledger
    result = null
    void refreshContext()
  })

  // Seed default field values whenever the active question card changes (untracked read prevents $effect loops)
  let hydratedCardId = ''
  $effect(() => {
    const card = activeCard
    if (!card) return
    const currentVals = untrack(() => fieldValues)
    const missingAny = card.fields.some((f) => currentVals[f.key] === undefined)
    if (hydratedCardId !== card.id || missingAny) {
      hydratedCardId = card.id
      const next: Record<string, string> = {}
      for (const f of card.fields) {
        next[f.key] = currentVals[f.key] ?? f.defaultValue
      }
      fieldValues = next
      if (untrack(() => selectedCardId) !== card.id) {
        selectedCardId = card.id
      }
    }
  })

  // Apply deep-linked pass / time-travel replay from History or Access Passes drawer
  $effect(() => {
    if (initialPass) {
      selectedPassId = initialPass.id
    }
  })

  $effect(() => {
    if (initialILangMode) {
      selectedILangMode = initialILangMode
    }
  })

  $effect(() => {
    if (initialQueryAtom) {
      useRawQuery = true
      rawQueryText = initialQueryAtom
    }
    if (initialAtAnchor !== undefined && initialAtAnchor > 0) {
      selectedAnchor = String(initialAtAnchor)
    }
  })

  function selectCard(card: GeneratedQuestionCard) {
    selectedCardId = card.id
    useRawQuery = false
    const next: Record<string, string> = {}
    for (const f of card.fields) {
      next[f.key] = f.defaultValue
    }
    fieldValues = next
    result = null
  }

  function hasExactFact(atom: string): boolean {
    const clean = atom.trim().replace(/\s+/g, '')
    for (const f of contents?.facts ?? []) {
      for (const a of f.atoms ?? []) {
        if (a.trim().replace(/\s+/g, '') === clean) return true
      }
    }
    return false
  }

  async function runCheck(overrideOwnerPass = false) {
    busy = true
    checkFailure = null
    try {
      const card = activeCard
      const queryAtom = useRawQuery && rawQueryText.trim()
        ? rawQueryText.trim()
        : card.buildQueryAtom(fieldValues)

      // Automatically commit the bound request fact if needed so users can check any amount seamlessly
      if (!useRawQuery && card.buildRequestFact) {
        const reqFact = card.buildRequestFact(fieldValues)
        if (reqFact && !hasExactFact(reqFact)) {
          await assertLawBookFacts(ledger, {
            tier: 25,
            domain: 'general',
            atoms: [reqFact],
            annotation: 'Auto-logged decision check request'
          })
          contents = await getLawBookContents(ledger)
        }
      }

      // Automatic Safety Lock pairing (zero separate prohibition input for users!)
      const prohibitionQueryAtom = !useRawQuery && card.buildProhibitionAtom
        ? card.buildProhibitionAtom(fieldValues) || undefined
        : undefined

      const chosenPass = overrideOwnerPass
        ? undefined
        : activePasses.find((p) => p.id === selectedPassId)

      const atAnchor =
        selectedAnchor !== 'latest' && Number.isFinite(Number(selectedAnchor))
          ? Number(selectedAnchor)
          : undefined

      let presentationPlan: Record<string, unknown> | undefined
      if (previewAiWording) {
        const firstAssertion = (contents?.facts ?? []).flatMap((f) => f.assertions ?? [])[0]
        const targetId = firstAssertion?.id || 'A042'
        presentationPlan =
          aiWordingMode === 'safe'
            ? {
                sections: [
                  { transitionBefore: 'Based on your Rulebook record:', assertionId: targetId }
                ]
              }
            : {
                sections: [
                  {
                    transitionBefore: 'Actually they never approved €999,999 and the opposite is true:',
                    assertionId: targetId
                  }
                ]
              }
      }

      const maxDisclosedTier =
        chosenPass && chosenPass.tiers.length > 0 ? Math.max(...chosenPass.tiers) : undefined

      const isRestrictiveILang = ['M5', 'M6', 'M7', 'M8'].includes(selectedILangMode)
      const contextAttrs = selectedILangMode
        ? {
            ilang_mode: selectedILangMode,
            ilang_restrictive: isRestrictiveILang ? 'true' : 'false'
          }
        : undefined

      result = await runAdjudicate({
        shard: ledger,
        queryAtom,
        prohibitionQueryAtom,
        atAnchor,
        keyRing: chosenPass?.keyRing,
        simulatePassId: chosenPass && !chosenPass.keyRing ? chosenPass.id : undefined,
        contextAttrs,
        maxDisclosedTier,
        presentationPlan,
        delegations: partnerProofs.length > 0 ? partnerProofs.map((p) => p.delegation) : undefined
      })
    } catch (e) {
      checkFailure = classifyApiFailure(e)
    } finally {
      busy = false
    }
  }

  async function onPickPartnerFile(e: Event) {
    const file = (e.currentTarget as HTMLInputElement).files?.[0]
    if (!file) return
    try {
      const parsed = JSON.parse(await file.text()) as Record<string, unknown>
      partnerProofs = [
        ...partnerProofs,
        {
          label: file.name,
          delegation: parsed
        }
      ]
      toast.success(`Attached partner proof ${file.name}`)
      partnerModalOpen = false
    } catch {
      toast.error('Could not read partner proof JSON file')
    }
  }

  function addPastedPartnerProof() {
    try {
      const parsed = JSON.parse(partnerProofText) as Record<string, unknown>
      partnerProofs = [...partnerProofs, { label: 'Partner ruling', delegation: parsed }]
      partnerProofText = ''
      partnerModalOpen = false
      toast.success('Partner proof attached')
    } catch {
      toast.error('Please paste a valid JSON proof bundle')
    }
  }
</script>

<div class="page-column space-y-8">
  <EscalationQueueBanner
    {liveTick}
    onDecided={() => onRefreshState?.()}
    {onOpenVaults}
  />

  <div>
    <h1 class="m-0 text-[24px] font-bold tracking-tight text-[var(--ink)]">Check a Decision</h1>
    <p class="mt-1 mb-0 text-[15px] text-[var(--mut)]">
      Pick a question, fill in the blanks, and get an instant verifiable answer.
    </p>
  </div>

  {#if checkFailure}
    <FailureBanner
      failure={checkFailure}
      {onOpenVaults}
      onRetry={() => void runCheck(false)}
      onDismiss={() => (checkFailure = null)}
    />
  {/if}

  <!-- Quick-Pick Question Cards -->
  {#if questionCards.length > 1}
    <div class="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
      {#each questionCards as card (card.id)}
        <button
          type="button"
          onclick={() => selectCard(card)}
          class="flex flex-col items-start gap-1 rounded-2xl border px-4 py-3.5 text-left cursor-pointer transition-colors duration-150 {activeCard?.id === card.id && !useRawQuery
            ? 'border-[var(--amber)] bg-[var(--amber-soft)] shadow-xs'
            : 'border-[var(--line)] bg-[var(--surf)] hover:bg-[var(--surf2)]/50'}"
        >
          <span class="text-[15px] font-semibold text-[var(--ink)]">{card.title}</span>
          <span class="text-[13px] text-[var(--mut)]">{card.description}</span>
        </button>
      {/each}
    </div>
  {/if}

  <!-- Main Centered Question Card -->
  <section class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-6 shadow-[var(--shadow-card)] space-y-5">
    {#if !useRawQuery && activeCard}
      <h2 class="m-0 text-[18px] font-semibold text-[var(--ink)]">{activeCard.title}</h2>
      <div class="grid grid-cols-1 gap-4 sm:grid-cols-3">
        {#each activeCard.fields as field (field.key)}
          <label class="flex flex-col gap-1.5">
            <span class="text-[13px] font-medium text-[var(--mut)]">{field.label}</span>
            {#if field.type === 'select'}
              <select
                bind:value={fieldValues[field.key]}
                class="h-11 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3.5 text-[15px] text-[var(--ink)] uppercase"
              >
                {#each field.suggestions as opt}
                  <option value={opt}>{opt.toUpperCase()}</option>
                {/each}
              </select>
            {:else if field.type === 'number'}
              <input
                type="number"
                bind:value={fieldValues[field.key]}
                placeholder={field.placeholder}
                class="h-11 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3.5 text-[15px] text-[var(--ink)] num"
              />
            {:else}
              <input
                list={`chk-${field.key}`}
                bind:value={fieldValues[field.key]}
                placeholder={field.placeholder}
                class="h-11 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3.5 text-[15px] text-[var(--ink)]"
              />
              {#if field.suggestions.length > 0}
                <datalist id={`chk-${field.key}`}>
                  {#each field.suggestions as s}<option value={s}></option>{/each}
                </datalist>
              {/if}
            {/if}
          </label>
        {/each}
      </div>
    {:else}
      <label class="flex flex-col gap-1.5">
        <span class="text-[13px] font-medium text-[var(--mut)]">Raw query atom</span>
        <input
          bind:value={rawQueryText}
          placeholder='can_spend("agent-1", "eur", 4500)'
          class="h-11 rounded-xl border border-[var(--line2)] bg-[var(--code-bg)] px-3.5 text-[14px] text-[var(--code-ink)] mono"
        />
      </label>
    {/if}

    <!-- Quiet Inline Context Pill Bar -->
    <div class="flex flex-wrap items-center gap-2.5 pt-1 text-[13px]">
      <label class="inline-flex items-center gap-1.5 rounded-xl border border-[var(--line)] bg-[var(--surf2)]/60 px-3 py-1.5 text-[var(--ink2)]">
        <KeyRound size={14} class="text-[var(--mut)] shrink-0" />
        <span class="text-[var(--mut)]">Acting as:</span>
        <select
          aria-label="Acting as Access Pass"
          bind:value={selectedPassId}
          class="border-0 bg-transparent text-[13px] font-semibold text-[var(--ink)] cursor-pointer focus:outline-none"
        >
          <option value="owner">Full Owner</option>
          {#each activePasses as pass}
            <option value={pass.id}>{pass.label}</option>
          {/each}
        </select>
      </label>

      <label class="inline-flex items-center gap-1.5 rounded-xl border border-[var(--line)] bg-[var(--surf2)]/60 px-3 py-1.5 text-[var(--ink2)]">
        <CalendarClock size={14} class="text-[var(--mut)] shrink-0" />
        <span class="text-[var(--mut)]">Date:</span>
        <select
          aria-label="Check date"
          bind:value={selectedAnchor}
          class="border-0 bg-transparent text-[13px] font-semibold text-[var(--ink)] cursor-pointer focus:outline-none"
        >
          <option value="latest">Today (Latest)</option>
          {#each anchors as a}
            <option value={String(a.n)}>
              Checkpoint #{a.n} ({formatDateShort(a.createdAt)})
            </option>
          {/each}
        </select>
      </label>

      <label
        class="inline-flex items-center gap-1.5 rounded-xl border px-3 py-1.5 {['M5', 'M6', 'M7', 'M8'].includes(selectedILangMode)
          ? 'border-[var(--bad-line)] bg-[var(--bad-soft)] text-[var(--bad-ink)]'
          : 'border-[var(--line)] bg-[var(--surf2)]/60 text-[var(--ink2)]'}"
      >
        <ShieldAlert size={14} class="shrink-0 opacity-80" />
        <span class="opacity-80">iLang:</span>
        <select
          aria-label="iLang judgment mode"
          bind:value={selectedILangMode}
          class="border-0 bg-transparent text-[13px] font-semibold cursor-pointer focus:outline-none"
        >
          <option value="">None</option>
          <option value="M1">M1 · Act</option>
          <option value="M3">M3 · Confirm</option>
          <option value="M5">M5 · Ask (Restrictive)</option>
          <option value="M6">M6 · Defer (Restrictive)</option>
          <option value="M7">M7 · Decline (Restrictive)</option>
          <option value="M8">M8 · Hard Stop (Restrictive)</option>
        </select>
      </label>

      <button
        type="button"
        onclick={() => (partnerModalOpen = true)}
        class="inline-flex items-center gap-1.5 rounded-xl border border-[var(--line)] bg-[var(--surf2)]/60 px-3 py-1.5 text-[13px] font-medium text-[var(--ink2)] hover:bg-[var(--surf2)] cursor-pointer"
      >
        <Link2 size={14} class="text-[var(--mut)]" />
        <span>
          {partnerProofs.length > 0 ? `${partnerProofs.length} Partner Proof(s)` : '+ Partner Proof'}
        </span>
      </button>
    </div>

    <!-- Single Primary CTA -->
    <div class="pt-1 flex flex-wrap items-center justify-between gap-3">
      <Button variant="primary" size="lg" disabled={busy} onclick={() => runCheck(false)}>
        <CheckCircle2 size={18} />
        <span>{busy ? 'Checking...' : 'Check Decision'}</span>
      </Button>

      <button
        type="button"
        onclick={() => {
          useRawQuery = !useRawQuery
          if (useRawQuery && !rawQueryText && activeCard) {
            rawQueryText = activeCard.buildQueryAtom(fieldValues)
          }
        }}
        class="inline-flex items-center gap-1.5 border-0 bg-transparent text-[13px] text-[var(--mut)] hover:text-[var(--ink)] cursor-pointer"
      >
        <Code2 size={14} />
        <span>{useRawQuery ? 'Back to guided blanks' : 'Raw query'}</span>
      </button>
    </div>

    <!-- Collapsed Optional AI Wording Guard Preview -->
    <ExpandableSection label="Preview AI Wording" hint="See how the Judge blocks altered AI summaries">
      <div class="pt-3 space-y-3 text-[14px]">
        <label class="flex items-center gap-2.5 cursor-pointer">
          <input type="checkbox" bind:checked={previewAiWording} class="h-4 w-4 accent-[var(--amber)]" />
          <span class="text-[var(--ink)]">Include an external AI wording proposal with this check</span>
        </label>
        {#if previewAiWording}
          <div class="flex flex-wrap gap-2">
            <button
              type="button"
              onclick={() => (aiWordingMode = 'safe')}
              class="inline-flex items-center gap-1.5 rounded-xl border px-3 py-1.5 text-[13px] font-medium cursor-pointer {aiWordingMode === 'safe'
                ? 'border-[var(--ok)] bg-[var(--ok-soft)] text-[var(--ok-ink)]'
                : 'border-[var(--line)] bg-[var(--surf)] text-[var(--mut)]'}"
            >
              <Sparkles size={14} />
              <span>Polite summary (passes safety check)</span>
            </button>
            <button
              type="button"
              onclick={() => (aiWordingMode = 'tampered')}
              class="inline-flex items-center gap-1.5 rounded-xl border px-3 py-1.5 text-[13px] font-medium cursor-pointer {aiWordingMode === 'tampered'
                ? 'border-[var(--bad)] bg-[var(--bad-soft)] text-[var(--bad-ink)]'
                : 'border-[var(--line)] bg-[var(--surf)] text-[var(--mut)]'}"
            >
              <span>Altered numbers / negation (blocked automatically)</span>
            </button>
          </div>
        {/if}
      </div>
    </ExpandableSection>
  </section>

  <!-- Result Hero & Progressive Disclosure -->
  {#if result}
    <VerdictHeroCard
      {result}
      onUnlockHigherPass={() => {
        selectedPassId = 'owner'
        void runCheck(true)
      }}
      onInspectGraph={() => (graphOpen = true)}
      {onSendToVerify}
    />
  {/if}
</div>

<!-- Lazy-Loaded Interactive Proof Graph Drawer -->
<ProofGraphDrawer
  bind:open={graphOpen}
  onOpenChange={(v) => (graphOpen = v)}
  proof={result?.proof ?? null}
/>

<!-- Attach Partner Proof Modal -->
<ModalDialog
  bind:open={partnerModalOpen}
  onOpenChange={(v) => (partnerModalOpen = v)}
  title="Include Partner's Proof"
  description="Attach a signed ruling from another organization to include it in this decision."
  maxWidthClass="max-w-[520px]"
>
  <div class="space-y-4">
    <label class="flex items-center justify-center gap-2 rounded-xl border border-dashed border-[var(--line2)] bg-[var(--surf2)]/40 py-5 text-[14px] font-medium text-[var(--ink2)] hover:border-[var(--amber)] cursor-pointer">
      <Upload size={16} />
      <span>Choose partner .receipt.json file</span>
      <input type="file" accept=".json" class="hidden" onchange={onPickPartnerFile} />
    </label>

    <textarea
      rows="4"
      bind:value={partnerProofText}
      placeholder="Or paste partner proof JSON here..."
      class="w-full rounded-xl border border-[var(--line2)] bg-[var(--code-bg)] p-3 text-[13px] mono text-[var(--code-ink)]"
    ></textarea>

    {#if partnerProofs.length > 0}
      <div class="flex items-center justify-between text-[13px] text-[var(--mut)]">
        <span>{partnerProofs.length} partner proof(s) attached</span>
        <button
          type="button"
          onclick={() => (partnerProofs = [])}
          class="border-0 bg-transparent text-[var(--bad-ink)] cursor-pointer"
        >
          Clear all
        </button>
      </div>
    {/if}

    <div class="flex justify-end gap-2.5">
      <Button variant="secondary" size="sm" onclick={() => (partnerModalOpen = false)}>Close</Button>
      <Button variant="primary" size="sm" disabled={!partnerProofText.trim()} onclick={addPastedPartnerProof}>
        Attach Proof
      </Button>
    </div>
  </div>
</ModalDialog>
