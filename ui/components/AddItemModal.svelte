<script lang="ts">
  import { AlertTriangle, Ban, CheckCircle2, Code2, Plus, ShieldAlert, Trash2, UserCheck, Wallet } from '../lib/icons'
  import {
    assertLawBookFacts,
    commitLawBookRules,
    commitPolicyDAG,
    compileILang,
    type ILangCompileResponse,
    type LawBookContents
  } from '../lib/judgeApi'
  import {
    checkSentenceSchemaMismatch,
    compileGrantMandateFact,
    compileBlockAgentFact,
    compileSpendingLimitFact,
    compileTypedSentenceFact,
    compileVisualRule,
    type FactQuickPickKind,
    type RuleConditionDraft,
    type RuleQuickPickKind
  } from '../lib/compileRules'
  import { extractEntitiesFromContents } from '../lib/questionGen'
  import { prettyPredicate } from '../lib/humanize'
  import ModalDialog from './ui/ModalDialog.svelte'
  import Button from './ui/Button.svelte'
  import ExpandableSection from './ui/ExpandableSection.svelte'

  interface Props {
    open: boolean
    onOpenChange: (open: boolean) => void
    ledger: string
    contents: LawBookContents | null
    initialTab?: 'fact' | 'rule' | 'ilang'
    onSaved: (message: string) => void
  }

  let {
    open = $bindable(),
    onOpenChange,
    ledger,
    contents,
    initialTab = 'fact',
    onSaved
  }: Props = $props()

  let tab = $state<'fact' | 'rule' | 'ilang'>('fact')
  let busy = $state(false)
  let errorMsg = $state('')

  // --- FACT BUILDER STATE ---
  let factPick = $state<FactQuickPickKind>('spending_limit')
  let limitCurrency = $state('eur')
  let limitAmount = $state(5000)

  let mandatePrincipal = $state('agent-1')
  let mandateScope = $state('spend:eur')

  let blockAgent = $state('agent-2')

  // Typed Sentence (Mad-Libs)
  let sentenceSubject = $state('Alice')
  let sentenceSubjectType = $state('person')
  let sentencePredicate = $state('favourite_phone')
  let sentenceObject = $state('iPhone 17')
  let sentenceObjectType = $state('')
  let sentencePolarity = $state<'affirmative' | 'negative'>('affirmative')
  let sentenceDeontic = $state<'' | 'obligation' | 'prohibition' | 'permission'>('')
  let sentenceValidFrom = $state('')
  let sentenceValidTo = $state('')
  let sentenceEvidence = $state('')

  // Shared Fact Options (collapsed)
  let factPrivacy = $state<'public' | 'team' | 'confidential'>('team')
  let factDomain = $state('general')
  let factAnchor = $state(false)
  let rawFactMode = $state(false)
  let rawAtomsText = $state('')

  // --- RULE BUILDER STATE ---
  let rulePick = $state<RuleQuickPickKind>('spending_cap')
  let ruleOutcome = $state<'allow_spend' | 'allow_approval' | 'hard_stop' | 'custom_allow'>('allow_spend')
  let ruleCustomAction = $state('')
  let rulePrivacy = $state<'public' | 'team' | 'confidential'>('team')
  let ruleDomain = $state('general')
  let conditions = $state<RuleConditionDraft[]>([
    { id: 'c1', field: 'mandate_scope', operator: 'equals', value: 'spend:eur' },
    { id: 'c2', field: 'amount_le_limit', operator: 'at_most', value: '5000', currency: 'eur' },
    { id: 'c3', field: 'not_blocked', operator: 'not_in', value: 'blocked' }
  ])
  let rawRuleOverride = $state('')
  let useRawRule = $state(false)

  // --- ILANG v5.0 COMPILER STATE ---
  const ILANG_TEMPLATES: Record<'boundary' | 'pay_chain' | 'facts' | 'exclude', string> = {
    boundary: `::ILANG::v5.0\n::BOUNDARY{id:NO_DOTENV|verb:WRIT|target_contains:.env|never:overwrite dotenv secrets}`,
    pay_chain: `::ILANG::v5.0\n[PAY:@DEST|mandate="spend:eur",max_sats=10000,!revoked] => [ALLOW]`,
    facts: `::ILANG::v5.0\n::FACT{subject:agent-1|predicate:authorized_scope|object:spend:eur|type:mandate}\n::FACT{key:tx_limit:eur|value:5000|epoch:1}`,
    exclude: `::ILANG::v5.0\n::EXCLUDE{@agent_1}{pred:authorized_scope|val:spend:eur|conflicts_with:authorized_scope:audit_only}`
  }
  let ilangSource = $state(ILANG_TEMPLATES.boundary)
  let ilangPrivacy = $state<'public' | 'team' | 'confidential'>('team')
  let ilangPreview = $state<ILangCompileResponse | null>(null)
  let ilangPreviewBusy = $state(false)

  async function runILangPreview() {
    if (!ilangSource.trim()) {
      ilangPreview = null
      return
    }
    ilangPreviewBusy = true
    errorMsg = ''
    try {
      ilangPreview = await compileILang({
        shard: ledger,
        tier: tierForPrivacy(ilangPrivacy),
        ilangSource
      })
    } catch (e) {
      ilangPreview = null
      errorMsg = e instanceof Error ? e.message : String(e)
    } finally {
      ilangPreviewBusy = false
    }
  }

  async function saveILangUnit() {
    if (!ilangSource.trim()) {
      errorMsg = 'Paste or choose an iLang v5.0 declaration block first.'
      return
    }
    busy = true
    errorMsg = ''
    try {
      await commitLawBookRules(ledger, {
        tier: tierForPrivacy(ilangPrivacy),
        domain: ruleDomain,
        ilangSource
      })
      onSaved('Compiled iLang v5.0 into canonical Mangle & committed to Rulebook')
      onOpenChange(false)
    } catch (e) {
      errorMsg = e instanceof Error ? e.message : String(e)
    } finally {
      busy = false
    }
  }

  $effect(() => {
    if (open) {
      tab = initialTab
      errorMsg = ''
    }
  })

  const entities = $derived(extractEntitiesFromContents(contents))
  const schemas = $derived(contents?.schemas ?? [])
  const knownDomains = $derived.by(() => {
    const s = new Set<string>(['general'])
    for (const e of contents?.domains ?? []) {
      if (e.parent) s.add(e.parent)
      if (e.child) s.add(e.child)
    }
    return Array.from(s)
  })

  function tierForPrivacy(p: 'public' | 'team' | 'confidential'): number {
    if (p === 'public') return 0
    if (p === 'confidential') return 80
    return 25
  }

  // Sync expected subject/object types when predicate matches a committed schema
  const matchedSchema = $derived(
    schemas.find((s) => s.predicate.toLowerCase() === sentencePredicate.trim().toLowerCase())
  )

  const schemaWarning = $derived(
    factPick === 'typed_sentence'
      ? checkSentenceSchemaMismatch(
          sentencePredicate,
          matchedSchema?.subjectType || sentenceSubjectType,
          sentenceObject,
          sentenceObjectType,
          schemas
        )
      : null
  )

  function selectRuleQuickPick(kind: RuleQuickPickKind) {
    rulePick = kind
    useRawRule = false
    if (kind === 'spending_cap') {
      ruleOutcome = 'allow_spend'
      rulePrivacy = 'team'
      conditions = [
        { id: 'c1', field: 'mandate_scope', operator: 'equals', value: 'spend:eur' },
        { id: 'c2', field: 'amount_le_limit', operator: 'at_most', value: '5000', currency: 'eur' },
        { id: 'c3', field: 'not_blocked', operator: 'not_in', value: 'blocked' }
      ]
    } else if (kind === 'approval_rule') {
      ruleOutcome = 'allow_approval'
      rulePrivacy = 'team'
      conditions = [
        { id: 'c1', field: 'mandate_scope', operator: 'equals', value: 'approve_payout' },
        { id: 'c2', field: 'amount_le_fixed', operator: 'at_most', value: '5000' },
        { id: 'c3', field: 'not_blocked', operator: 'not_in', value: 'blocked' }
      ]
    } else if (kind === 'hard_stop') {
      ruleOutcome = 'hard_stop'
      rulePrivacy = 'public'
      conditions = [{ id: 'c1', field: 'ilang_restrictive', operator: 'equals', value: 'true' }]
    } else {
      ruleOutcome = 'custom_allow'
      ruleCustomAction = 'release_payout'
      rulePrivacy = 'team'
      conditions = [
        { id: 'c1', field: 'total_spent_le', operator: 'at_most', value: '5000' },
        { id: 'c2', field: 'not_blocked', operator: 'not_in', value: 'blocked' }
      ]
    }
  }

  function addConditionRow() {
    conditions = [
      ...conditions,
      {
        id: `c-${Date.now()}`,
        field: 'amount_le_fixed',
        operator: 'at_most',
        value: '2500',
        currency: 'eur'
      }
    ]
  }

  function onConditionFieldChange(cond: RuleConditionDraft) {
    if (cond.field === 'ilang_mode') {
      if (!['M5', 'M6', 'M7', 'M8'].includes(cond.value)) cond.value = 'M8'
    } else if (cond.field === 'ilang_restrictive') {
      cond.value = 'true'
    } else if (cond.field === 'gate_tool_target') {
      if (!cond.toolClass) cond.toolClass = 'file_write'
      if (!cond.value || /^\d+$/.test(cond.value) || cond.value === 'true') cond.value = '.env'
    } else if (cond.field === 'jurisdiction') {
      if (!cond.value || /^\d+$/.test(cond.value) || cond.value === 'true') cond.value = 'SANCTIONED'
    }
  }

  function removeConditionRow(id: string) {
    conditions = conditions.filter((c) => c.id !== id)
  }

  const compiledRulePreview = $derived(
    compileVisualRule({
      kind: rulePick,
      actionName: ruleCustomAction || 'action',
      outcome: ruleOutcome,
      customActionLabel: ruleCustomAction,
      conditions,
      tier: tierForPrivacy(rulePrivacy),
      domain: ruleDomain
    })
  )

  async function saveFact() {
    busy = true
    errorMsg = ''
    try {
      if (rawFactMode && rawAtomsText.trim()) {
        const atoms = rawAtomsText
          .split('\n')
          .map((l) => l.trim())
          .filter(Boolean)
        await assertLawBookFacts(ledger, {
          tier: tierForPrivacy(factPrivacy),
          domain: factDomain,
          atoms,
          anchor: factAnchor
        })
        onSaved('Saved custom facts to Rulebook')
        onOpenChange(false)
        return
      }

      if (factPick === 'spending_limit') {
        const built = compileSpendingLimitFact(limitCurrency, limitAmount, (contents?.summary.currentEpoch ?? 1) + 1)
        await assertLawBookFacts(ledger, {
          tier: tierForPrivacy(factPrivacy),
          domain: factDomain,
          atoms: built.atoms,
          annotation: built.annotation,
          anchor: factAnchor
        })
        onSaved(built.annotation)
      } else if (factPick === 'grant_mandate') {
        if (!mandatePrincipal.trim() || !mandateScope.trim()) throw new Error('Please enter both an agent key/ID and an authority scope.')
        const built = compileGrantMandateFact(mandatePrincipal, mandateScope)
        await assertLawBookFacts(ledger, {
          tier: tierForPrivacy(factPrivacy),
          domain: factDomain,
          atoms: built.atoms,
          annotation: built.annotation,
          anchor: factAnchor
        })
        onSaved(built.annotation)
      } else if (factPick === 'block_agent') {
        if (!blockAgent.trim()) throw new Error('Please enter who should be blocked.')
        const built = compileBlockAgentFact(blockAgent)
        await assertLawBookFacts(ledger, {
          tier: built.tier,
          domain: factDomain,
          atoms: built.atoms,
          annotation: built.annotation,
          anchor: factAnchor
        })
        onSaved(`${blockAgent.trim()} is now blocked`)
      } else {
        if (!sentenceSubject.trim() || !sentencePredicate.trim() || !sentenceObject.trim()) {
          throw new Error('Fill in all three blanks to save this fact.')
        }
        if (schemaWarning) {
          throw new Error(schemaWarning.message)
        }
        const fromMs = sentenceValidFrom ? new Date(sentenceValidFrom).getTime() : undefined
        const toMs = sentenceValidTo ? new Date(sentenceValidTo).getTime() : undefined
        const built = compileTypedSentenceFact({
          subject: sentenceSubject,
          subjectType: matchedSchema?.subjectType || sentenceSubjectType,
          predicate: sentencePredicate,
          object: sentenceObject,
          objectType: sentenceObjectType || matchedSchema?.objectType,
          polarity: sentencePolarity,
          deontic: sentenceDeontic,
          validFromMs: Number.isFinite(fromMs) ? fromMs : undefined,
          validToMs: Number.isFinite(toMs) ? toMs : undefined,
          evidenceRef: sentenceEvidence
        })
        const predAtom = `${built.assertions[0].predicate}(${JSON.stringify(built.assertions[0].subject)}, ${JSON.stringify(built.assertions[0].object)})`
        await assertLawBookFacts(ledger, {
          tier: tierForPrivacy(factPrivacy),
          domain: factDomain,
          atoms: [predAtom],
          assertions: built.assertions,
          annotation: built.annotation,
          anchor: factAnchor
        })
        onSaved(`Saved fact: ${built.annotation}`)
      }
      onOpenChange(false)
    } catch (e) {
      errorMsg = e instanceof Error ? e.message : String(e)
    } finally {
      busy = false
    }
  }

  async function saveRule() {
    busy = true
    errorMsg = ''
    try {
      const clauses = useRawRule && rawRuleOverride.trim()
        ? rawRuleOverride
            .split('\n')
            .map((l) => l.trim())
            .filter(Boolean)
        : compiledRulePreview.clauses

      if (clauses.length === 0) {
        throw new Error('Add at least one condition for this rule.')
      }

      if (compiledRulePreview.target === 'policy' && !useRawRule) {
        await commitPolicyDAG('default', clauses, { merge: true })
        onSaved('Safety Lock saved and active at L0 PolicyDAG')
      } else {
        await commitLawBookRules(ledger, {
          tier: compiledRulePreview.tier,
          domain: compiledRulePreview.domain,
          rules: clauses
        })
        onSaved('Rule saved to Rulebook')
      }
      onOpenChange(false)
    } catch (e) {
      errorMsg = e instanceof Error ? e.message : String(e)
    } finally {
      busy = false
    }
  }
</script>

<ModalDialog
  bind:open
  {onOpenChange}
  title={tab === 'fact' ? 'Add a Fact' : tab === 'rule' ? 'Add a Rule' : 'Compile iLang v5.0'}
  description={tab === 'fact'
    ? 'Record what is true in plain English. No code needed.'
    : tab === 'rule'
      ? 'Define what is allowed or blocked using simple IF / THEN blocks.'
      : 'Author canonical iLang v5.0 blocks (::FACT, ::BOUNDARY, ::EXCLUDE, ::RULE, [VERB:...]) compiled ahead-of-time into Mangle.'}
  maxWidthClass="max-w-[660px]"
>
  <!-- Mode Segmented Switch -->
  <div class="mb-6 flex rounded-xl border border-[var(--line)] bg-[var(--surf2)] p-1">
    <button
      type="button"
      onclick={() => {
        tab = 'fact'
        errorMsg = ''
      }}
      class="flex-1 rounded-lg py-2 text-[15px] font-semibold cursor-pointer transition-colors duration-150 {tab === 'fact'
        ? 'bg-[var(--surf)] text-[var(--ink)] shadow-xs'
        : 'bg-transparent text-[var(--mut)] hover:text-[var(--ink)]'}"
    >
      Add a Fact
    </button>
    <button
      type="button"
      onclick={() => {
        tab = 'rule'
        errorMsg = ''
      }}
      class="flex-1 rounded-lg py-2 text-[15px] font-semibold cursor-pointer transition-colors duration-150 {tab === 'rule'
        ? 'bg-[var(--surf)] text-[var(--ink)] shadow-xs'
        : 'bg-transparent text-[var(--mut)] hover:text-[var(--ink)]'}"
    >
      Add a Rule
    </button>
    <button
      type="button"
      onclick={() => {
        tab = 'ilang'
        errorMsg = ''
        void runILangPreview()
      }}
      class="flex-1 rounded-lg py-2 text-[15px] font-semibold cursor-pointer transition-colors duration-150 {tab === 'ilang'
        ? 'bg-[var(--surf)] text-[var(--ink)] shadow-xs'
        : 'bg-transparent text-[var(--mut)] hover:text-[var(--ink)]'}"
    >
      iLang v5.0
    </button>
  </div>

  {#if errorMsg}
    <div
      role="alert"
      class="mb-5 flex items-start gap-2.5 rounded-xl border border-[var(--bad-line)] bg-[var(--bad-soft)] px-4 py-3 text-[14px] text-[var(--bad-ink)]"
    >
      <AlertTriangle size={18} class="shrink-0 mt-0.5" />
      <span>{errorMsg}</span>
    </div>
  {/if}

  {#if tab === 'fact'}
    <!-- Quick-Pick Recipe Strip -->
    <div class="grid grid-cols-2 gap-2.5 sm:grid-cols-4 mb-6">
      <button
        type="button"
        onclick={() => {
          factPick = 'spending_limit'
          rawFactMode = false
        }}
        class="flex flex-col items-start gap-1.5 rounded-xl border p-3 text-left cursor-pointer transition-colors duration-150 {factPick === 'spending_limit'
          ? 'border-[var(--amber)] bg-[var(--amber-soft)] text-[var(--ink)]'
          : 'border-[var(--line)] bg-[var(--surf)] text-[var(--mut)] hover:bg-[var(--surf2)]'}"
      >
        <Wallet size={17} class="text-[var(--amber)]" />
        <span class="text-[13px] font-semibold text-[var(--ink)]">Spending limit</span>
      </button>

      <button
        type="button"
        onclick={() => {
          factPick = 'grant_mandate'
          rawFactMode = false
        }}
        class="flex flex-col items-start gap-1.5 rounded-xl border p-3 text-left cursor-pointer transition-colors duration-150 {factPick === 'grant_mandate'
          ? 'border-[var(--amber)] bg-[var(--amber-soft)] text-[var(--ink)]'
          : 'border-[var(--line)] bg-[var(--surf)] text-[var(--mut)] hover:bg-[var(--surf2)]'}"
      >
        <UserCheck size={17} class="text-[var(--amber)]" />
        <span class="text-[13px] font-semibold text-[var(--ink)]">Grant key mandate</span>
      </button>

      <button
        type="button"
        onclick={() => {
          factPick = 'block_agent'
          rawFactMode = false
        }}
        class="flex flex-col items-start gap-1.5 rounded-xl border p-3 text-left cursor-pointer transition-colors duration-150 {factPick === 'block_agent'
          ? 'border-[var(--bad)] bg-[var(--bad-soft)] text-[var(--ink)]'
          : 'border-[var(--line)] bg-[var(--surf)] text-[var(--mut)] hover:bg-[var(--surf2)]'}"
      >
        <Ban size={17} class="text-[var(--bad)]" />
        <span class="text-[13px] font-semibold text-[var(--ink)]">Block someone</span>
      </button>

      <button
        type="button"
        onclick={() => {
          factPick = 'typed_sentence'
          rawFactMode = false
        }}
        class="flex flex-col items-start gap-1.5 rounded-xl border p-3 text-left cursor-pointer transition-colors duration-150 {factPick === 'typed_sentence'
          ? 'border-[var(--amber)] bg-[var(--amber-soft)] text-[var(--ink)]'
          : 'border-[var(--line)] bg-[var(--surf)] text-[var(--mut)] hover:bg-[var(--surf2)]'}"
      >
        <CheckCircle2 size={17} class="text-[var(--ok)]" />
        <span class="text-[13px] font-semibold text-[var(--ink)]">Saved fact</span>
      </button>
    </div>

    <!-- Fill-in-the-Blank Input Area -->
    <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf2)]/50 p-5 space-y-4">
      {#if factPick === 'spending_limit'}
        <p class="m-0 text-[15px] font-medium text-[var(--ink)]">Set the maximum allowed spend:</p>
        <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <label class="flex flex-col gap-1.5">
            <span class="text-[13px] font-medium text-[var(--mut)]">Currency</span>
            <select
              bind:value={limitCurrency}
              class="h-11 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3.5 text-[15px] text-[var(--ink)]"
            >
              <option value="eur">EUR (€)</option>
              <option value="usd">USD ($)</option>
              <option value="gbp">GBP (£)</option>
              <option value="chf">CHF</option>
            </select>
          </label>
          <label class="flex flex-col gap-1.5">
            <span class="text-[13px] font-medium text-[var(--mut)]">Maximum amount</span>
            <input
              type="number"
              min="1"
              bind:value={limitAmount}
              class="h-11 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3.5 text-[15px] text-[var(--ink)] num"
            />
          </label>
        </div>
      {:else if factPick === 'grant_mandate'}
        <p class="m-0 text-[15px] font-medium text-[var(--ink)]">Delegate a scoped authority mandate to an agent key:</p>
        <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <label class="flex flex-col gap-1.5">
            <span class="text-[13px] font-medium text-[var(--mut)]">Agent key / ID</span>
            <input
              list="known-agents-list"
              bind:value={mandatePrincipal}
              placeholder="agent-1 or 02ab...pubkey"
              class="h-11 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3.5 text-[15px] text-[var(--ink)]"
            />
          </label>
          <label class="flex flex-col gap-1.5">
            <span class="text-[13px] font-medium text-[var(--mut)]">Authority scope</span>
            <input
              list="known-mandates-list"
              bind:value={mandateScope}
              placeholder="spend:eur"
              class="h-11 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3.5 text-[15px] text-[var(--ink)]"
            />
          </label>
        </div>
        <p class="m-0 text-[12.5px] text-[var(--mut)]">
          No ambient roles — authority is bound directly to a key and can be revoked immediately when an agent is retired.
        </p>
      {:else if factPick === 'block_agent'}
        <p class="m-0 text-[15px] font-medium text-[var(--ink)]">Immediately block a person or AI agent:</p>
        <label class="flex flex-col gap-1.5">
          <span class="text-[13px] font-medium text-[var(--mut)]">Who to block</span>
          <input
            list="known-agents-list"
            bind:value={blockAgent}
            placeholder="agent-1"
            class="h-11 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3.5 text-[15px] text-[var(--ink)]"
          />
        </label>
        <p class="m-0 text-[13px] text-[var(--mut)]">
          Blocks are always enforced at the highest safety priority so no other rule can override them.
        </p>
      {:else}
        <p class="m-0 text-[15px] font-medium text-[var(--ink)]">Fill in the sentence:</p>
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
          <label class="flex flex-col gap-1.5">
            <span class="text-[13px] font-medium text-[var(--mut)]">Who / What</span>
            <input
              list="known-subjects-list"
              bind:value={sentenceSubject}
              placeholder="Alice"
              class="h-11 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3.5 text-[15px] text-[var(--ink)]"
            />
          </label>
          <label class="flex flex-col gap-1.5">
            <span class="text-[13px] font-medium text-[var(--mut)]">Relationship</span>
            <input
              list="known-predicates-list"
              bind:value={sentencePredicate}
              placeholder="favourite_phone"
              class="h-11 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3.5 text-[15px] text-[var(--ink)]"
            />
          </label>
          <label class="flex flex-col gap-1.5">
            <span class="text-[13px] font-medium text-[var(--mut)]">Value</span>
            <input
              bind:value={sentenceObject}
              placeholder="iPhone 17"
              class="h-11 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3.5 text-[15px] text-[var(--ink)]"
            />
          </label>
        </div>

        {#if schemaWarning}
          <div class="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-[var(--amber-line)] bg-[var(--amber-soft)] px-3.5 py-2.5 text-[13px] text-[var(--amber-ink)]">
            <span class="flex items-center gap-2">
              <AlertTriangle size={16} class="shrink-0" />
              <span>{schemaWarning.message}</span>
            </span>
            {#if schemaWarning.suggestedPredicate}
              <button
                type="button"
                onclick={() => (sentencePredicate = schemaWarning?.suggestedPredicate || sentencePredicate)}
                class="rounded-lg bg-[var(--surf)] border border-[var(--amber-line)] px-2.5 py-1 text-[13px] font-semibold text-[var(--ink)] cursor-pointer hover:bg-[var(--surf2)]"
              >
                Use "{prettyPredicate(schemaWarning.suggestedPredicate)}"
              </button>
            {/if}
          </div>
        {/if}
      {/if}
    </div>

    <!-- Collapsed Layer 2/3 More Options -->
    <div class="mt-4 space-y-3">
      <ExpandableSection label="More options" hint="Privacy, dates, source reference">
        <div class="pt-3 grid grid-cols-1 gap-4 sm:grid-cols-2">
          <label class="flex flex-col gap-1.5">
            <span class="text-[13px] font-medium text-[var(--mut)]">Who can see this?</span>
            <select
              bind:value={factPrivacy}
              class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px] text-[var(--ink)]"
            >
              <option value="public">Public (Everyone)</option>
              <option value="team">Team (Standard)</option>
              <option value="confidential">Confidential (Restricted)</option>
            </select>
          </label>

          <label class="flex flex-col gap-1.5">
            <span class="text-[13px] font-medium text-[var(--mut)]">Folder</span>
            <select
              bind:value={factDomain}
              class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px] text-[var(--ink)]"
            >
              {#each knownDomains as d}
                <option value={d}>{d === 'general' || d === 'default' ? 'General' : d}</option>
              {/each}
            </select>
          </label>

          {#if factPick === 'typed_sentence'}
            <label class="flex flex-col gap-1.5">
              <span class="text-[13px] font-medium text-[var(--mut)]">Statement type</span>
              <select
                bind:value={sentencePolarity}
                class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px] text-[var(--ink)]"
              >
                <option value="affirmative">Is true</option>
                <option value="negative">Is NOT true</option>
              </select>
            </label>

            <label class="flex flex-col gap-1.5">
              <span class="text-[13px] font-medium text-[var(--mut)]">Requirement level</span>
              <select
                bind:value={sentenceDeontic}
                class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px] text-[var(--ink)]"
              >
                <option value="">Plain fact</option>
                <option value="obligation">Must (Obligation)</option>
                <option value="prohibition">Forbidden</option>
                <option value="permission">Permitted</option>
              </select>
            </label>

            <label class="flex flex-col gap-1.5">
              <span class="text-[13px] font-medium text-[var(--mut)]">Valid from (optional)</span>
              <input
                type="date"
                bind:value={sentenceValidFrom}
                class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px] text-[var(--ink)]"
              />
            </label>

            <label class="flex flex-col gap-1.5">
              <span class="text-[13px] font-medium text-[var(--mut)]">Valid until (optional)</span>
              <input
                type="date"
                bind:value={sentenceValidTo}
                class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px] text-[var(--ink)]"
              />
            </label>

            <label class="flex flex-col gap-1.5 sm:col-span-2">
              <span class="text-[13px] font-medium text-[var(--mut)]">Source reference (e.g. Invoice #42 or E042)</span>
              <input
                bind:value={sentenceEvidence}
                placeholder="Invoice #42"
                class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px] text-[var(--ink)]"
              />
            </label>
          {/if}

          <label class="flex items-center gap-2.5 sm:col-span-2 pt-1 cursor-pointer">
            <input type="checkbox" bind:checked={factAnchor} class="h-4 w-4 accent-[var(--amber)]" />
            <span class="text-[14px] text-[var(--ink2)]">Seal on Bitcoin immediately after saving</span>
          </label>
        </div>
      </ExpandableSection>

      <ExpandableSection label="View raw logic" hint="Advanced Mangle atoms">
        <div class="pt-3 space-y-2.5">
          <label class="flex items-center gap-2 text-[13px] text-[var(--mut)] cursor-pointer">
            <input type="checkbox" bind:checked={rawFactMode} class="h-4 w-4 accent-[var(--amber)]" />
            <span>Submit raw ground atoms instead of the form above</span>
          </label>
          <textarea
            rows="3"
            bind:value={rawAtomsText}
            placeholder={'authorized_scope("agent-1", "spend:eur")'}
            class="w-full rounded-xl border border-[var(--line2)] bg-[var(--code-bg)] p-3 text-[13px] text-[var(--code-ink)] mono"
          ></textarea>
        </div>
      </ExpandableSection>
    </div>

    <div class="mt-6 flex items-center justify-end gap-3">
      <Button variant="secondary" onclick={() => onOpenChange(false)}>Cancel</Button>
      <Button variant="primary" disabled={busy || Boolean(schemaWarning)} onclick={saveFact}>
        {busy ? 'Saving...' : 'Save Fact'}
      </Button>
    </div>
  {:else if tab === 'rule'}
    <!-- RULE BUILDER (Apple Shortcuts Style IF / THEN) -->
    <div class="grid grid-cols-2 gap-2.5 sm:grid-cols-4 mb-6">
      <button
        type="button"
        onclick={() => selectRuleQuickPick('spending_cap')}
        class="flex flex-col items-start gap-1.5 rounded-xl border p-3 text-left cursor-pointer transition-colors duration-150 {rulePick === 'spending_cap'
          ? 'border-[var(--amber)] bg-[var(--amber-soft)]'
          : 'border-[var(--line)] bg-[var(--surf)] hover:bg-[var(--surf2)]'}"
      >
        <Wallet size={17} class="text-[var(--amber)]" />
        <span class="text-[13px] font-semibold text-[var(--ink)]">Spending cap</span>
      </button>

      <button
        type="button"
        onclick={() => selectRuleQuickPick('approval_rule')}
        class="flex flex-col items-start gap-1.5 rounded-xl border p-3 text-left cursor-pointer transition-colors duration-150 {rulePick === 'approval_rule'
          ? 'border-[var(--amber)] bg-[var(--amber-soft)]'
          : 'border-[var(--line)] bg-[var(--surf)] hover:bg-[var(--surf2)]'}"
      >
        <CheckCircle2 size={17} class="text-[var(--ok)]" />
        <span class="text-[13px] font-semibold text-[var(--ink)]">Approval rule</span>
      </button>

      <button
        type="button"
        onclick={() => selectRuleQuickPick('hard_stop')}
        class="flex flex-col items-start gap-1.5 rounded-xl border p-3 text-left cursor-pointer transition-colors duration-150 {rulePick === 'hard_stop'
          ? 'border-[var(--bad)] bg-[var(--bad-soft)]'
          : 'border-[var(--line)] bg-[var(--surf)] hover:bg-[var(--surf2)]'}"
      >
        <ShieldAlert size={17} class="text-[var(--bad)]" />
        <span class="text-[13px] font-semibold text-[var(--ink)]">Safety lock</span>
      </button>

      <button
        type="button"
        onclick={() => selectRuleQuickPick('custom_if_then')}
        class="flex flex-col items-start gap-1.5 rounded-xl border p-3 text-left cursor-pointer transition-colors duration-150 {rulePick === 'custom_if_then'
          ? 'border-[var(--amber)] bg-[var(--amber-soft)]'
          : 'border-[var(--line)] bg-[var(--surf)] hover:bg-[var(--surf2)]'}"
      >
        <Code2 size={17} class="text-[var(--mut)]" />
        <span class="text-[13px] font-semibold text-[var(--ink)]">Custom IF / THEN</span>
      </button>
    </div>

    <!-- IF Block -->
    <div class="rounded-2xl border border-[var(--line)] bg-[var(--surf2)]/50 p-5 space-y-3">
      <div class="flex items-center justify-between">
        <span class="text-[14px] font-semibold text-[var(--ink)]">IF all of these are true:</span>
        <button
          type="button"
          onclick={addConditionRow}
          class="inline-flex items-center gap-1 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 py-1 text-[13px] font-medium text-[var(--ink2)] hover:bg-[var(--surf2)] cursor-pointer"
        >
          <Plus size={14} />
          <span>Add condition</span>
        </button>
      </div>

      {#each conditions as cond (cond.id)}
        <div class="flex flex-wrap items-center gap-2 rounded-xl border border-[var(--line)] bg-[var(--surf)] p-3">
          <select
            bind:value={cond.field}
            onchange={() => onConditionFieldChange(cond)}
            class="h-9 flex-1 min-w-[170px] rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[14px] text-[var(--ink)]"
          >
            <option value="mandate_scope">Key holds mandate scope</option>
            <option value="amount_le_limit">Amount is within saved limit</option>
            <option value="amount_le_fixed">Amount is at most</option>
            <option value="total_spent_le">Total spent so far is at most</option>
            <option value="not_blocked">Not on the blocked list</option>
            <option value="is_blocked">Is on the blocked list</option>
            <option value="ilang_restrictive">iLang mode is restrictive (M5–M8)</option>
            <option value="ilang_mode">iLang mode is</option>
            <option value="gate_tool_target">Tool command / path contains</option>
            <option value="jurisdiction">Jurisdiction is</option>
          </select>

          {#if cond.field === 'mandate_scope'}
            <input
              list="known-mandates-list"
              bind:value={cond.value}
              placeholder="spend:eur"
              class="h-9 w-40 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[14px] text-[var(--ink)]"
            />
          {:else if cond.field === 'ilang_mode'}
            <select
              bind:value={cond.value}
              class="h-9 w-36 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[14px] font-mono text-[var(--ink)]"
            >
              <option value="M8">M8 · Hard Stop</option>
              <option value="M7">M7 · Decline</option>
              <option value="M6">M6 · Defer</option>
              <option value="M5">M5 · Ask</option>
            </select>
          {:else if cond.field === 'gate_tool_target'}
            <select
              bind:value={cond.toolClass}
              class="h-9 w-28 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2 text-[13px] font-mono text-[var(--ink)]"
            >
              <option value="shell">shell</option>
              <option value="file_write">file_write</option>
              <option value="file_read">file_read</option>
            </select>
            <input
              bind:value={cond.value}
              placeholder=".env or rm -rf"
              class="h-9 w-36 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[13.5px] font-mono text-[var(--ink)]"
            />
          {:else if cond.field === 'jurisdiction'}
            <input
              bind:value={cond.value}
              placeholder="SANCTIONED"
              class="h-9 w-36 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[13.5px] font-mono text-[var(--ink)]"
            />
          {:else if cond.field === 'amount_le_limit'}
            <select
              bind:value={cond.currency}
              class="h-9 w-28 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[14px] text-[var(--ink)]"
            >
              <option value="eur">EUR</option>
              <option value="usd">USD</option>
              <option value="gbp">GBP</option>
              <option value="chf">CHF</option>
            </select>
          {:else if cond.field === 'amount_le_fixed' || cond.field === 'total_spent_le'}
            <input
              type="number"
              min="1"
              bind:value={cond.value}
              placeholder="5000"
              class="h-9 w-32 rounded-lg border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[14px] text-[var(--ink)] num"
            />
          {/if}

          {#if conditions.length > 1}
            <button
              type="button"
              aria-label="Remove condition"
              onclick={() => removeConditionRow(cond.id)}
              class="inline-flex h-9 w-9 items-center justify-center rounded-lg border-0 bg-transparent text-[var(--mut)] hover:bg-[var(--bad-soft)] hover:text-[var(--bad)] cursor-pointer"
            >
              <Trash2 size={15} />
            </button>
          {/if}
        </div>
      {/each}

      <!-- THEN Block -->
      <div class="pt-2 border-t border-[var(--line)] flex flex-wrap items-center gap-3">
        <span class="text-[14px] font-semibold text-[var(--ink)]">THEN:</span>
        <select
          bind:value={ruleOutcome}
          class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px] font-medium text-[var(--ink)]"
        >
          <option value="allow_spend">Allow Spending</option>
          <option value="allow_approval">Allow Approval</option>
          <option value="hard_stop">Hard Stop / Block Action</option>
          <option value="custom_allow">Allow Custom Action...</option>
        </select>
        {#if ruleOutcome === 'custom_allow'}
          <input
            bind:value={ruleCustomAction}
            placeholder="release_payout"
            class="h-10 flex-1 min-w-[160px] rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px] text-[var(--ink)]"
          />
        {/if}
      </div>

      <p class="m-0 pt-1 text-[14px] text-[var(--ink2)]">
        <strong class="font-semibold">Plain-English summary:</strong> {compiledRulePreview.previewSummary}
      </p>
    </div>

    <!-- Collapsed Privacy & Raw Logic -->
    <div class="mt-4 space-y-3">
      <ExpandableSection label="More options" hint="Privacy level & folder">
        <div class="pt-3 grid grid-cols-1 gap-4 sm:grid-cols-2">
          <label class="flex flex-col gap-1.5">
            <span class="text-[13px] font-medium text-[var(--mut)]">Privacy level</span>
            <select
              bind:value={rulePrivacy}
              disabled={ruleOutcome === 'hard_stop'}
              class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px] text-[var(--ink)]"
            >
              <option value="public">Public (Safety priority)</option>
              <option value="team">Team (Standard)</option>
              <option value="confidential">Confidential (Restricted)</option>
            </select>
          </label>
          <label class="flex flex-col gap-1.5">
            <span class="text-[13px] font-medium text-[var(--mut)]">Folder</span>
            <select
              bind:value={ruleDomain}
              class="h-10 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-3 text-[14px] text-[var(--ink)]"
            >
              {#each knownDomains as d}
                <option value={d}>{d === 'general' || d === 'default' ? 'General' : d}</option>
              {/each}
            </select>
          </label>
        </div>
      </ExpandableSection>

      <ExpandableSection label="View raw logic" hint="Generated Mangle syntax">
        <div class="pt-3 space-y-2.5">
          <pre class="m-0 overflow-x-auto rounded-xl border border-[var(--line)] bg-[var(--code-bg)] p-3 text-[13px] text-[var(--code-ink)] mono">{compiledRulePreview.clauses.join('\n')}</pre>
          <label class="flex items-center gap-2 text-[13px] text-[var(--mut)] cursor-pointer">
            <input type="checkbox" bind:checked={useRawRule} class="h-4 w-4 accent-[var(--amber)]" />
            <span>Edit raw logic directly</span>
          </label>
          {#if useRawRule}
            <textarea
              rows="4"
              bind:value={rawRuleOverride}
              placeholder={compiledRulePreview.clauses.join('\n')}
              class="w-full rounded-xl border border-[var(--line2)] bg-[var(--code-bg)] p-3 text-[13px] text-[var(--code-ink)] mono"
            ></textarea>
          {/if}
        </div>
      </ExpandableSection>
    </div>

    <div class="mt-6 flex items-center justify-end gap-3">
      <Button variant="secondary" onclick={() => onOpenChange(false)}>Cancel</Button>
      <Button variant="primary" disabled={busy} onclick={saveRule}>
        {busy ? 'Saving...' : ruleOutcome === 'hard_stop' ? 'Save Safety Lock' : 'Save Rule'}
      </Button>
    </div>
  {:else}
    <!-- iLang v5.0 Deterministic Mangle Compiler Tab -->
    <div class="space-y-4">
      <div class="flex flex-wrap items-center gap-2">
        <span class="text-[12.5px] font-medium text-[var(--mut)]">Templates:</span>
        <button
          type="button"
          onclick={() => {
            ilangSource = ILANG_TEMPLATES.boundary
            void runILangPreview()
          }}
          class="rounded-lg border border-[var(--line2)] bg-[var(--surf2)] px-2.5 py-1 text-[12px] font-mono text-[var(--ink)] cursor-pointer hover:border-[var(--amber)]"
        >
          ::BOUNDARY (L0)
        </button>
        <button
          type="button"
          onclick={() => {
            ilangSource = ILANG_TEMPLATES.pay_chain
            void runILangPreview()
          }}
          class="rounded-lg border border-[var(--line2)] bg-[var(--surf2)] px-2.5 py-1 text-[12px] font-mono text-[var(--ink)] cursor-pointer hover:border-[var(--amber)]"
        >
          [PAY:@DEST] Chain
        </button>
        <button
          type="button"
          onclick={() => {
            ilangSource = ILANG_TEMPLATES.facts
            void runILangPreview()
          }}
          class="rounded-lg border border-[var(--line2)] bg-[var(--surf2)] px-2.5 py-1 text-[12px] font-mono text-[var(--ink)] cursor-pointer hover:border-[var(--amber)]"
        >
          ::FACT
        </button>
        <button
          type="button"
          onclick={() => {
            ilangSource = ILANG_TEMPLATES.exclude
            void runILangPreview()
          }}
          class="rounded-lg border border-[var(--line2)] bg-[var(--surf2)] px-2.5 py-1 text-[12px] font-mono text-[var(--ink)] cursor-pointer hover:border-[var(--amber)]"
        >
          ::EXCLUDE (L0)
        </button>
      </div>

      <label class="flex flex-col gap-1.5">
        <span class="text-[13px] font-medium text-[var(--ink2)]">Canonical iLang v5.0 Source</span>
        <textarea
          rows="5"
          bind:value={ilangSource}
          class="w-full rounded-xl border border-[var(--line2)] bg-[var(--code-bg)] p-3 text-[13px] text-[var(--code-ink)] mono"
        ></textarea>
      </label>

      <div class="flex flex-wrap items-center justify-between gap-3">
        <label class="flex items-center gap-2 text-[13px] text-[var(--mut)]">
          <span>Default tier (non-prohibitions):</span>
          <select
            bind:value={ilangPrivacy}
            class="h-9 rounded-xl border border-[var(--line2)] bg-[var(--surf)] px-2.5 text-[13px] text-[var(--ink)]"
          >
            <option value="public">Public (L0)</option>
            <option value="team">Team (L25)</option>
            <option value="confidential">Confidential (L80)</option>
          </select>
        </label>
        <Button variant="secondary" size="sm" disabled={ilangPreviewBusy} onclick={runILangPreview}>
          <Code2 size={14} />
          <span>{ilangPreviewBusy ? 'Compiling...' : 'Preview Mangle Output'}</span>
        </Button>
      </div>

      {#if ilangPreview?.compiled}
        <div class="rounded-xl border border-[var(--line)] bg-[var(--surf2)]/60 p-3.5 space-y-2.5">
          <div class="flex flex-wrap items-center justify-between gap-2 text-[12px]">
            <span class="font-semibold text-[var(--ink)]">
              Verified Mangle Bytecode ({ilangPreview.compiled.blockCount} iLang block{ilangPreview.compiled.blockCount === 1 ? '' : 's'})
            </span>
            <span class="font-mono text-[var(--mut)]">sha256:{ilangPreview.compiled.sourceSha256.slice(0, 12)}</span>
          </div>
          {#if (ilangPreview.compiled.policyDagRules?.length ?? 0) > 0}
            <div>
              <div class="text-[11.5px] font-semibold uppercase tracking-wide text-[var(--amber-ink)] mb-1">
                L0 PolicyDAG Clauses ({ilangPreview.compiled.policyDagRules?.length})
              </div>
              <pre class="m-0 overflow-x-auto rounded-lg border border-[var(--line)] bg-[var(--code-bg)] p-2.5 text-[12px] text-[var(--code-ink)] mono">{ilangPreview.compiled.policyDagRules?.join('\n')}</pre>
            </div>
          {/if}
          {#if (ilangPreview.allLawBookRules?.length ?? 0) > 0}
            <div>
              <div class="text-[11.5px] font-semibold uppercase tracking-wide text-[var(--ink2)] mb-1">
                Stratified Law Book Horn Clauses ({ilangPreview.allLawBookRules?.length})
              </div>
              <pre class="m-0 overflow-x-auto rounded-lg border border-[var(--line)] bg-[var(--code-bg)] p-2.5 text-[12px] text-[var(--code-ink)] mono">{ilangPreview.allLawBookRules?.join('\n')}</pre>
            </div>
          {/if}
          {#if (ilangPreview.allGroundAtoms?.length ?? 0) > 0}
            <div>
              <div class="text-[11.5px] font-semibold uppercase tracking-wide text-[var(--ok-ink)] mb-1">
                Typed Ground Atoms ({ilangPreview.allGroundAtoms?.length})
              </div>
              <pre class="m-0 overflow-x-auto rounded-lg border border-[var(--line)] bg-[var(--code-bg)] p-2.5 text-[12px] text-[var(--code-ink)] mono">{ilangPreview.allGroundAtoms?.join('\n')}</pre>
            </div>
          {/if}
        </div>
      {/if}
    </div>

    <div class="mt-6 flex items-center justify-end gap-3">
      <Button variant="secondary" onclick={() => onOpenChange(false)}>Cancel</Button>
      <Button variant="primary" disabled={busy} onclick={saveILangUnit}>
        {busy ? 'Compiling & Saving...' : 'Compile & Commit to Rulebook'}
      </Button>
    </div>
  {/if}

  <!-- Shared autocomplete datalists -->
  <datalist id="known-agents-list">
    {#each entities.agents as ag}<option value={ag}></option>{/each}
  </datalist>
  <datalist id="known-mandates-list">
    <option value="spend:eur"></option>
    <option value="spend:sats"></option>
    <option value="approve_payout"></option>
    <option value="tool:git"></option>
    {#each entities.mandates as sc}<option value={sc}></option>{/each}
  </datalist>
  <datalist id="known-subjects-list">
    {#each entities.subjects as sb}<option value={sb}></option>{/each}
  </datalist>
  <datalist id="known-predicates-list">
    {#each schemas as sc}<option value={sc.predicate}></option>{/each}
    {#each entities.predicates as pr}<option value={pr}></option>{/each}
  </datalist>
</ModalDialog>
