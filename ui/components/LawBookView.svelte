<script lang="ts">
  import { DropdownMenu } from 'bits-ui'
  import {
    ArrowRight,
    CheckCircle2,
    Code2,
    Download,
    KeyRound,
    Lock,
    MoreHorizontal,
    Plus,
    RefreshCw,
    ShieldAlert,
    Upload
  } from '../lib/icons'
  import { toast } from 'svelte-sonner'
  import {
    commitPolicyDAG,
    explainRules,
    getLawBookContents,
    importLawBookZip,
    rotateLawBookEpoch,
    type AccessPassRecord,
    type LawBookContents,
    type RuleExplanation
  } from '../lib/judgeApi'
  import {
    humanizeFactRecord,
    humanizeRuleClause,
    type HumanFactView,
    type HumanRuleView
  } from '../lib/humanize'
  import type { StarterTemplateSpec } from '../lib/starters'
  import { shortHash } from '../lib/format'
  import Button from './ui/Button.svelte'
  import SideDrawer from './ui/SideDrawer.svelte'
  import XRayAccordion from './ui/XRayAccordion.svelte'
  import WelcomeStarter from './WelcomeStarter.svelte'
  import AddItemModal from './AddItemModal.svelte'
  import AccessPassDrawer from './AccessPassDrawer.svelte'

  interface Props {
    ledger: string
    knownLedgers: string[]
    openAddTrigger?: number
    openPassesTrigger?: number
    onChangeLedger: (next: string) => void
    onGoToCheck: (pass?: AccessPassRecord) => void
    onOpenStore: () => void
    onCreateLedger: () => void
  }

  let {
    ledger,
    knownLedgers,
    openAddTrigger = 0,
    openPassesTrigger = 0,
    onChangeLedger,
    onGoToCheck,
    onOpenStore,
    onCreateLedger
  }: Props = $props()

  let contents = $state<LawBookContents | null>(null)
  let loading = $state(true)
  let busy = $state(false)
  let justSeededPrompt = $state<string | null>(null)

  let addModalOpen = $state(false)
  let addModalTab = $state<'fact' | 'rule'>('fact')
  let passesOpen = $state(false)
  let xrayOpen = $state(false)

  let selectedFact = $state<HumanFactView | null>(null)
  let selectedRule = $state<HumanRuleView | null>(null)
  let ruleExplainLang = $state<'en' | 'de'>('en')
  let ruleExplanation = $state<RuleExplanation | null>(null)
  let ruleExplainLoading = $state(false)
  let showSystemFacts = $state(false)
  let showSystemRules = $state(false)
  let importInput: HTMLInputElement | null = $state(null)

  $effect(() => {
    const rule = selectedRule
    const lang = ruleExplainLang
    if (!rule?.rawClause) {
      ruleExplanation = null
      return
    }
    let cancelled = false
    ruleExplainLoading = true
    void explainRules([rule.rawClause], lang)
      .then((res) => {
        if (!cancelled) ruleExplanation = res.explanations?.[0] ?? null
      })
      .catch(() => {
        if (!cancelled) ruleExplanation = null
      })
      .finally(() => {
        if (!cancelled) ruleExplainLoading = false
      })
    return () => {
      cancelled = true
    }
  })

  async function refresh() {
    loading = true
    try {
      contents = await getLawBookContents(ledger)
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      loading = false
    }
  }

  $effect(() => {
    void ledger
    justSeededPrompt = null
    void refresh()
  })

  let lastAddTrigger = 0
  $effect(() => {
    if (openAddTrigger > lastAddTrigger) {
      lastAddTrigger = openAddTrigger
      addModalTab = 'fact'
      addModalOpen = true
    }
  })

  let lastPassesTrigger = 0
  $effect(() => {
    if (openPassesTrigger > lastPassesTrigger) {
      lastPassesTrigger = openPassesTrigger
      passesOpen = true
    }
  })

  const allHumanRules = $derived.by(() => {
    const out: HumanRuleView[] = []
    for (let i = 0; i < (contents?.policyRules ?? []).length; i++) {
      out.push(humanizeRuleClause(contents!.policyRules[i], { isPolicy: true, tier: 0, index: i }))
    }
    for (const r of contents?.rules ?? []) {
      for (let i = 0; i < r.clauses.length; i++) {
        out.push(humanizeRuleClause(r.clauses[i], { tier: r.tier, domain: r.domain, seq: r.seq, index: i }))
      }
    }
    return out
  })

  const userRules = $derived(allHumanRules.filter((r) => !r.isSystemDefault))
  const systemRuleCount = $derived(allHumanRules.length - userRules.length)
  const visibleRules = $derived(showSystemRules ? allHumanRules : userRules)

  const allHumanFacts = $derived.by(() =>
    (contents?.facts ?? []).flatMap((f) => humanizeFactRecord(f))
  )

  const primaryFacts = $derived(
    allHumanFacts.filter((f) => showSystemFacts || (f.category !== 'request' && f.category !== 'schema'))
  )
  const hiddenCount = $derived(allHumanFacts.length - primaryFacts.length)

  const isEmpty = $derived(
    !loading && contents !== null && allHumanFacts.length === 0 && userRules.length === 0
  )

  const sealedCount = $derived((contents?.anchors ?? []).length)

  function prettyName(slug: string): string {
    if (!slug || slug === 'default') return 'Default Rulebook'
    return slug
      .split(/[-_]+/)
      .filter(Boolean)
      .map((s) => s.charAt(0).toUpperCase() + s.slice(1))
      .join(' ')
  }

  async function handleSeedTemplate(tpl: StarterTemplateSpec) {
    busy = true
    try {
      await tpl.seed(ledger)
      toast.success(`${tpl.title} is ready`)
      justSeededPrompt = tpl.sampleCheckLabel
      await refresh()
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      busy = false
    }
  }

  async function handleImportFile(e: Event) {
    const file = (e.currentTarget as HTMLInputElement).files?.[0]
    if (!file) return
    busy = true
    try {
      const buf = new Uint8Array(await file.arrayBuffer())
      let bin = ''
      for (let i = 0; i < buf.length; i++) bin += String.fromCharCode(buf[i])
      const res = await importLawBookZip(ledger, btoa(bin))
      toast.success(`Imported ${res.importedFacts} facts and ${res.importedRules} rules`)
      await refresh()
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err))
    } finally {
      busy = false
      ;(e.currentTarget as HTMLInputElement).value = ''
    }
  }

  async function handleRemovePolicyLock(rawClause: string) {
    busy = true
    try {
      await commitPolicyDAG('default', [], { merge: true, removeRules: [rawClause] })
      toast.success('Safety Lock removed from L0 PolicyDAG')
      selectedRule = null
      await refresh()
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      busy = false
    }
  }

  async function handleRotateEpoch() {
    busy = true
    try {
      const res = await rotateLawBookEpoch(ledger)
      toast.success(`Access window rotated to version ${res.epoch}`)
      await refresh()
    } catch (e) {
      toast.error(e instanceof Error ? e.message : String(e))
    } finally {
      busy = false
    }
  }
</script>

<input
  bind:this={importInput}
  type="file"
  accept=".zip"
  class="hidden"
  onchange={handleImportFile}
/>

<div class="page-column">
  {#if isEmpty}
    <WelcomeStarter
      {ledger}
      {busy}
      onSeedTemplate={handleSeedTemplate}
      onImportZip={() => importInput?.click()}
      {onOpenStore}
      onAddManual={() => {
        addModalTab = 'fact'
        addModalOpen = true
      }}
    />
  {:else}
    <!-- Calm Page Header (1 primary CTA) -->
    <div class="flex flex-wrap items-start justify-between gap-4 pb-6 border-b border-[var(--line)]">
      <div>
        <h1 class="m-0 text-[24px] font-bold tracking-tight text-[var(--ink)]">
          {prettyName(ledger)}
        </h1>
        <p class="mt-1 mb-0 text-[14px] text-[var(--mut)]">
          {userRules.length} {userRules.length === 1 ? 'rule' : 'rules'} · {allHumanFacts.length} {allHumanFacts.length === 1 ? 'fact' : 'facts'}
          {#if sealedCount > 0}
            · Sealed on Bitcoin ✓
          {/if}
          {#if contents?.signerHandle}
            · {contents.signerHandle} ✓
          {/if}
        </p>
      </div>

      <div class="flex items-center gap-2.5">
        <Button variant="secondary" size="sm" onclick={() => (passesOpen = true)}>
          <KeyRound size={15} />
          <span>Access Passes</span>
        </Button>

        <Button
          variant="primary"
          size="sm"
          onclick={() => {
            addModalTab = 'fact'
            addModalOpen = true
          }}
        >
          <Plus size={16} />
          <span>Add</span>
        </Button>

        <DropdownMenu.Root>
          <DropdownMenu.Trigger
            aria-label="Rulebook actions"
            class="inline-flex h-9 w-9 items-center justify-center rounded-xl border border-[var(--line2)] bg-[var(--surf)] text-[var(--mut)] hover:bg-[var(--surf2)] hover:text-[var(--ink)] cursor-pointer transition-colors duration-150"
          >
            <MoreHorizontal size={17} />
          </DropdownMenu.Trigger>
          <DropdownMenu.Portal>
            <DropdownMenu.Content
              sideOffset={6}
              align="end"
              class="z-50 min-w-[230px] rounded-xl border border-[var(--line2)] bg-[var(--popover-bg)] p-1.5 text-[var(--ink)] shadow-[var(--shadow-pop)]"
            >
              <DropdownMenu.Item
                onSelect={() => {
                  window.location.href = `/v1/lawbook/${encodeURIComponent(ledger)}/export`
                }}
                class="flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-[14px] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
              >
                <Download size={15} class="text-[var(--mut)]" />
                <span>Download Signed .zip</span>
              </DropdownMenu.Item>
              <DropdownMenu.Item
                onSelect={() => importInput?.click()}
                class="flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-[14px] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
              >
                <Upload size={15} class="text-[var(--mut)]" />
                <span>Import .zip Rulebook</span>
              </DropdownMenu.Item>
              <DropdownMenu.Item
                onSelect={onCreateLedger}
                class="flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-[14px] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
              >
                <Plus size={15} class="text-[var(--mut)]" />
                <span>Create New Rulebook</span>
              </DropdownMenu.Item>
              <DropdownMenu.Separator class="my-1.5 h-px bg-[var(--line)]" />
              <DropdownMenu.Item
                onSelect={() => (xrayOpen = true)}
                class="flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-[14px] cursor-pointer data-[highlighted]:bg-[var(--surf2)]"
              >
                <Code2 size={15} class="text-[var(--mut)]" />
                <span>Technical Summary</span>
              </DropdownMenu.Item>
            </DropdownMenu.Content>
          </DropdownMenu.Portal>
        </DropdownMenu.Root>
      </div>
    </div>

    <!-- Instant Try-Your-First-Check Callout right after seeding -->
    {#if justSeededPrompt}
      <div class="mt-6 flex flex-wrap items-center justify-between gap-4 rounded-2xl border border-[var(--ok-line)] bg-[var(--ok-soft)] px-5 py-4">
        <div class="flex items-center gap-3">
          <CheckCircle2 size={20} class="text-[var(--ok)] shrink-0" />
          <div>
            <p class="m-0 text-[15px] font-semibold text-[var(--ok-ink)]">Your Rulebook is ready</p>
            <p class="m-0 text-[13px] text-[var(--ok-ink)]/85">{justSeededPrompt}</p>
          </div>
        </div>
        <Button variant="primary" size="sm" onclick={() => onGoToCheck()}>
          <span>Try Your First Check</span>
          <ArrowRight size={15} />
        </Button>
      </div>
    {/if}

    <div class="mt-8 space-y-10">
      <!-- Section 1: Rules & Safety Locks -->
      <section class="space-y-4">
        <div class="flex items-center justify-between gap-3">
          <h2 class="m-0 text-[20px] font-semibold tracking-tight text-[var(--ink)]">
            Rules &amp; Safety Locks
          </h2>
          <button
            type="button"
            onclick={() => {
              addModalTab = 'rule'
              addModalOpen = true
            }}
            class="border-0 bg-transparent text-[14px] font-medium text-[var(--amber)] hover:underline cursor-pointer"
          >
            + Add rule
          </button>
        </div>

        {#if visibleRules.length === 0}
          <div class="rounded-2xl border border-dashed border-[var(--line2)] bg-[var(--surf)] px-6 py-8 text-center">
            <p class="m-0 text-[15px] text-[var(--mut)]">
              No custom rules yet. Add a simple IF / THEN rule to tell the Judge what to allow or block.
            </p>
          </div>
        {:else}
          <div class="space-y-3">
            {#each visibleRules as rule (rule.id)}
              <button
                type="button"
                onclick={() => (selectedRule = rule)}
                class="flex w-full items-center justify-between gap-4 rounded-2xl border border-[var(--line)] bg-[var(--surf)] px-5 py-4 text-left shadow-[var(--shadow-card)] hover:border-[var(--line2)] hover:bg-[var(--surf2)]/40 cursor-pointer transition-colors duration-150"
              >
                <div class="flex items-start gap-3.5 min-w-0">
                  <div
                    class="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-xl {rule.kind === 'safety'
                      ? 'bg-[var(--bad-soft)] text-[var(--bad)]'
                      : 'bg-[var(--amber-soft)] text-[var(--amber)]'}"
                  >
                    {#if rule.kind === 'safety'}
                      <ShieldAlert size={18} />
                    {:else}
                      <CheckCircle2 size={18} />
                    {/if}
                  </div>
                  <div class="min-w-0">
                    <p class="m-0 text-[15px] font-semibold text-[var(--ink)] leading-snug">
                      {rule.title}
                    </p>
                    <p class="mt-1 mb-0 text-[13px] text-[var(--mut)]">{rule.summary}</p>
                  </div>
                </div>
                <ArrowRight size={16} class="shrink-0 text-[var(--mut2)]" />
              </button>
            {/each}
          </div>
        {/if}

        {#if systemRuleCount > 0}
          <button
            type="button"
            onclick={() => (showSystemRules = !showSystemRules)}
            class="border-0 bg-transparent text-[13px] font-medium text-[var(--mut)] hover:text-[var(--ink)] cursor-pointer"
          >
            {showSystemRules
              ? 'Hide built-in node access guards'
              : `Show ${systemRuleCount} built-in node access guard(s)`}
          </button>
        {/if}
      </section>

      <!-- Section 2: Facts -->
      <section class="space-y-4">
        <div class="flex items-center justify-between gap-3">
          <h2 class="m-0 text-[20px] font-semibold tracking-tight text-[var(--ink)]">Facts</h2>
          <button
            type="button"
            onclick={() => {
              addModalTab = 'fact'
              addModalOpen = true
            }}
            class="border-0 bg-transparent text-[14px] font-medium text-[var(--amber)] hover:underline cursor-pointer"
          >
            + Add fact
          </button>
        </div>

        {#if primaryFacts.length === 0 && hiddenCount === 0}
          <div class="rounded-2xl border border-dashed border-[var(--line2)] bg-[var(--surf)] px-6 py-8 text-center">
            <p class="m-0 text-[15px] text-[var(--mut)]">
              No facts recorded yet. Add spending limits, key mandates, or verified facts.
            </p>
          </div>
        {:else}
          <div class="space-y-3">
            {#each primaryFacts as fact (fact.id)}
              <button
                type="button"
                onclick={() => (selectedFact = fact)}
                class="flex w-full items-center justify-between gap-4 rounded-2xl border border-[var(--line)] bg-[var(--surf)] px-5 py-4 text-left shadow-[var(--shadow-card)] hover:border-[var(--line2)] hover:bg-[var(--surf2)]/40 cursor-pointer transition-colors duration-150"
              >
                <div class="flex items-start gap-3.5 min-w-0">
                  <div
                    class="mt-0.5 flex h-9 w-9 shrink-0 items-center justify-center rounded-xl {fact.category === 'block'
                      ? 'bg-[var(--bad-soft)] text-[var(--bad)]'
                      : fact.privacyLabel === 'Confidential'
                        ? 'bg-[var(--amber-soft)] text-[var(--amber)]'
                        : 'bg-[var(--surf2)] text-[var(--ink2)]'}"
                  >
                    {#if fact.category === 'block'}
                      <ShieldAlert size={18} />
                    {:else if fact.privacyLabel === 'Confidential'}
                      <Lock size={17} />
                    {:else}
                      <CheckCircle2 size={17} class="text-[var(--ok)]" />
                    {/if}
                  </div>
                  <div class="min-w-0">
                    <p class="m-0 text-[15px] font-semibold text-[var(--ink)] leading-snug">
                      {fact.title}
                    </p>
                    <p class="mt-1 mb-0 text-[13px] text-[var(--mut)]">{fact.subtitle}</p>
                  </div>
                </div>
                <ArrowRight size={16} class="shrink-0 text-[var(--mut2)]" />
              </button>
            {/each}
          </div>

          {#if hiddenCount > 0 || showSystemFacts}
            <button
              type="button"
              onclick={() => (showSystemFacts = !showSystemFacts)}
              class="border-0 bg-transparent text-[13px] font-medium text-[var(--mut)] hover:text-[var(--ink)] cursor-pointer"
            >
              {showSystemFacts
                ? 'Hide logged checks & type guards'
                : `Show ${hiddenCount} background check log(s) & type guard(s)`}
            </button>
          {/if}
        {/if}
      </section>
    </div>
  {/if}
</div>

<!-- Add Fact / Rule Modal -->
<AddItemModal
  bind:open={addModalOpen}
  onOpenChange={(v) => (addModalOpen = v)}
  {ledger}
  {contents}
  initialTab={addModalTab}
  onSaved={(msg) => {
    toast.success(msg)
    void refresh()
  }}
/>

<!-- Access Pass Wallet Drawer -->
<AccessPassDrawer
  bind:open={passesOpen}
  onOpenChange={(v) => (passesOpen = v)}
  {ledger}
  currentEpoch={contents?.summary.currentEpoch ?? 1}
  domains={contents?.domains ?? []}
  onDomainsUpdated={() => void refresh()}
  onTestPassInCheck={(pass) => onGoToCheck(pass)}
/>

<!-- Layer 2/3 Fact Detail Drawer -->
<SideDrawer
  open={Boolean(selectedFact)}
  onOpenChange={(v) => !v && (selectedFact = null)}
  title="Fact Details"
  description="Saved permanently in your Rulebook"
>
  {#if selectedFact}
    <div class="space-y-5">
      <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf2)]/50 p-5">
        <p class="m-0 text-[17px] font-semibold text-[var(--ink)]">{selectedFact.title}</p>
        <p class="mt-2 mb-0 text-[14px] text-[var(--mut)]">{selectedFact.subtitle}</p>
      </div>

      <dl class="grid grid-cols-2 gap-4 text-[14px]">
        <div>
          <dt class="text-[13px] text-[var(--mut)]">Privacy level</dt>
          <dd class="m-0 mt-0.5 font-medium text-[var(--ink)]">{selectedFact.privacyLabel}</dd>
        </div>
        <div>
          <dt class="text-[13px] text-[var(--mut)]">Folder</dt>
          <dd class="m-0 mt-0.5 font-medium text-[var(--ink)]">{selectedFact.folderLabel}</dd>
        </div>
        {#if selectedFact.evidenceRef}
          <div>
            <dt class="text-[13px] text-[var(--mut)]">Source</dt>
            <dd class="m-0 mt-0.5 font-medium text-[var(--ink)]">{selectedFact.evidenceRef}</dd>
          </div>
        {/if}
        {#if selectedFact.validRangeLabel}
          <div>
            <dt class="text-[13px] text-[var(--mut)]">Valid dates</dt>
            <dd class="m-0 mt-0.5 font-medium text-[var(--ink)]">{selectedFact.validRangeLabel}</dd>
          </div>
        {/if}
      </dl>

      <XRayAccordion title="Technical proof details" subtitle="Mangle atom & hash">
        <div class="space-y-2 text-[13px] text-[var(--mut)] mono">
          <div>Record #{selectedFact.seq} · Tier L{selectedFact.tier} · Epoch {selectedFact.epoch}</div>
          <div>Commitment: {shortHash(selectedFact.hdp)}</div>
          <pre class="m-0 mt-2 overflow-x-auto rounded-lg bg-[var(--code-bg)] p-3 text-[var(--code-ink)]">{selectedFact.rawAtoms.join('\n')}</pre>
        </div>
      </XRayAccordion>
    </div>
  {/if}
</SideDrawer>

<!-- Layer 2/3 Rule Detail Drawer -->
<SideDrawer
  open={Boolean(selectedRule)}
  onOpenChange={(v) => !v && (selectedRule = null)}
  title={selectedRule?.kind === 'safety' ? 'Safety Lock Details' : 'Rule Details'}
  description="Evaluated automatically on every check"
>
  {#if selectedRule}
    <div class="space-y-5">
      <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf2)]/50 p-5">
        <p class="m-0 text-[17px] font-semibold text-[var(--ink)]">{selectedRule.title}</p>
        <p class="mt-2 mb-0 text-[14px] text-[var(--mut)]">{selectedRule.summary}</p>
      </div>

      <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf)] p-4 space-y-3">
        <div class="flex items-center justify-between gap-2">
          <div class="flex items-center gap-2 text-[13px] font-semibold text-[var(--ink)]">
            <CheckCircle2 size={15} class="text-[var(--ok)]" />
            <span>Exact 1:1 Compiled Translation (Zero AI)</span>
          </div>
          <div class="inline-flex rounded-lg border border-[var(--line)] bg-[var(--surf2)] p-0.5 text-[11.5px]">
            <button
              type="button"
              onclick={() => (ruleExplainLang = 'en')}
              class={`rounded-md px-2 py-0.5 border-0 cursor-pointer ${ruleExplainLang === 'en' ? 'bg-[var(--surf)] font-semibold text-[var(--ink)]' : 'bg-transparent text-[var(--mut)]'}`}
            >
              EN
            </button>
            <button
              type="button"
              onclick={() => (ruleExplainLang = 'de')}
              class={`rounded-md px-2 py-0.5 border-0 cursor-pointer ${ruleExplainLang === 'de' ? 'bg-[var(--surf)] font-semibold text-[var(--ink)]' : 'bg-transparent text-[var(--mut)]'}`}
            >
              DE
            </button>
          </div>
        </div>

        {#if ruleExplainLoading}
          <p class="m-0 text-[13px] text-[var(--mut)]">Translating compiled logic...</p>
        {:else if ruleExplanation}
          <p class="m-0 text-[14px] font-medium text-[var(--ink)] leading-relaxed">
            {ruleExplanation.plainSentence}
          </p>
          {#if ruleExplanation.conditions?.length}
            <div class="flex flex-wrap gap-1.5">
              {#each ruleExplanation.conditions as cond}
                <span class="rounded-full border border-[var(--line)] bg-[var(--surf2)] px-2.5 py-0.5 text-[12px] text-[var(--ink2)]">
                  {cond.summary}
                </span>
              {/each}
            </div>
          {/if}
          <p class="m-0 text-[12.5px] text-[var(--mut)] leading-relaxed">
            {ruleExplanation.missingDataBehavior}
          </p>
          <p class="m-0 text-[11.5px] text-[var(--mut)] mono">
            Bound clause SHA-256: {shortHash(ruleExplanation.clauseSha256)}
          </p>
        {/if}
      </div>

      <XRayAccordion title="Raw formal logic" subtitle="Mangle clause">
        <pre class="m-0 overflow-x-auto rounded-lg bg-[var(--code-bg)] p-3 text-[13px] text-[var(--code-ink)] mono whitespace-pre-wrap">{selectedRule.rawClause}</pre>
      </XRayAccordion>

      {#if selectedRule.kind === 'safety' && !selectedRule.isSystemDefault && selectedRule.id.startsWith('rule-pol-')}
        <div class="pt-2 border-t border-[var(--line)] flex justify-end">
          <Button
            variant="danger"
            size="sm"
            disabled={busy}
            onclick={() => selectedRule && handleRemovePolicyLock(selectedRule.rawClause)}
          >
            Remove Safety Lock
          </Button>
        </div>
      {/if}
    </div>
  {/if}
</SideDrawer>

<!-- Layer 3 Rulebook Technical Summary Drawer -->
<SideDrawer
  bind:open={xrayOpen}
  onOpenChange={(v) => (xrayOpen = v)}
  title="Technical Summary"
  description="Cryptographic commitments for auditors and engineers"
>
  {#if contents}
    <div class="space-y-4">
      <div class="rounded-xl border border-[var(--line)] bg-[var(--code-bg)] p-4 space-y-2 text-[13px] text-[var(--code-ink)] mono">
        <div>Rulebook: {contents.summary.shard}</div>
        <div>ABoxRoot: {contents.summary.aboxRoot}</div>
        <div>RulesRoot (Ψ): {contents.summary.rulesRoot}</div>
        <div>PolicyRoot (π): {contents.summary.policyRoot || '(none)'}</div>
        <div>GGM Epoch: {contents.summary.currentEpoch || 1}</div>
        <div>Proof Model: Selective Disclosure (zero ZK-SNARKs)</div>
      </div>

      <div class="pt-2 flex items-center justify-between gap-3">
        <span class="text-[13px] text-[var(--mut)]">Rotate encryption epoch for future writes:</span>
        <Button variant="secondary" size="sm" disabled={busy} onclick={handleRotateEpoch}>
          <RefreshCw size={14} />
          <span>Rotate Epoch</span>
        </Button>
      </div>
    </div>
  {/if}
</SideDrawer>
