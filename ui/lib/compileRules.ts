import type { CanonicalAssertionInput, PredicateSchemaItem } from './judgeApi.ts'
import { prettyPredicate } from './humanize.ts'

export type FactQuickPickKind = 'spending_limit' | 'grant_mandate' | 'block_agent' | 'typed_sentence'
export type RuleQuickPickKind = 'spending_cap' | 'approval_rule' | 'hard_stop' | 'custom_if_then'

/** Canonical L0 PolicyDAG hard stop coupling iLang restrictive modes (M5–M8) to cryptographic Layer A. */
export const ILANG_RESTRICTIVE_FORBID_RULE =
  'forbid(P, A, R) :- requested_action(P, A, R), context_attr("ilang_restrictive", "true").'

/** Starter L0 PolicyDAG boundaries matching `nektar gate init` (iLang M5–M8 + destructive/secret tool stops). */
export const ILANG_STARTER_BOUNDARY_RULES: string[] = [
  ILANG_RESTRICTIVE_FORBID_RULE,
  'forbid(P, A, R) :- requested_action(P, A, R), context_attr("gate_tool_class", "shell"), context_attr("gate_target", Cmd), :string:contains(Cmd, "rm -rf").',
  'forbid(P, A, R) :- requested_action(P, A, R), context_attr("gate_tool_class", "shell"), context_attr("gate_target", Cmd), :string:starts_with(Cmd, "git push --force").',
  'forbid(P, A, R) :- requested_action(P, A, R), context_attr("gate_tool_class", "file_write"), context_attr("gate_target", Path), :string:contains(Path, ".env").',
  'forbid(P, A, R) :- requested_action(P, A, R), context_attr("gate_tool_class", "file_read"), context_attr("gate_target", Path), :string:contains(Path, "/.config/nektar/creds").'
]

export interface RuleConditionDraft {
  id: string
  field:
    | 'mandate_scope'
    | 'amount_le_limit'
    | 'amount_le_fixed'
    | 'total_spent_le'
    | 'not_blocked'
    | 'is_blocked'
    | 'ilang_restrictive'
    | 'ilang_mode'
    | 'gate_tool_target'
    | 'jurisdiction'
  operator: 'equals' | 'at_most' | 'not_in' | 'in'
  value: string
  currency?: string
  toolClass?: 'shell' | 'file_write' | 'file_read'
}

export interface ILangBoundaryDraft {
  title: string
  kind: 'restrictive_modes' | 'specific_mode' | 'tool_target' | 'jurisdiction'
  mode?: 'M5' | 'M6' | 'M7' | 'M8'
  toolClass?: 'shell' | 'file_write' | 'file_read'
  targetPattern?: string
  jurisdiction?: string
  rationale?: string
}

export interface CompiledILangBoundary {
  id: string
  policyClause: string
  ilangMarkdown: string
  summary: string
}

/**
 * Compiles an iLang v5 `::BOUNDARY` definition atomically into BOTH:
 * 1. An executable Layer-A L0 `PolicyDAG` `forbid(P, A, R)` clause (cryptographically enforced by Nektar).
 * 2. A canonical iLang v5 `::BOUNDARY{...}` Markdown record for `soul/BOUNDARIES.md` (Mem-Forever Space).
 */
export function compileILangBoundary(draft: ILangBoundaryDraft): CompiledILangBoundary {
  const cleanTitle = (draft.title || 'Hard Boundary').trim()
  const slug = sanitizeIdent(cleanTitle, 'boundary').toUpperCase()
  const id = `BND-${slug.slice(0, 18)}`
  const note = (draft.rationale || cleanTitle).trim().replace(/"/g, "'")

  let policyClause = ILANG_RESTRICTIVE_FORBID_RULE
  let scopeTag = 'mode:M5-M8'
  let summary = 'Hard Stop whenever iLang judgment mode is restrictive (M5–M8).'

  if (draft.kind === 'specific_mode') {
    const m = (draft.mode || 'M8').toUpperCase()
    policyClause = `forbid(P, A, R) :- requested_action(P, A, R), context_attr("ilang_mode", ${quoteMangleString(m)}).`
    scopeTag = `mode:${m}`
    summary = `Hard Stop whenever iLang mode is ${m}.`
  } else if (draft.kind === 'tool_target') {
    const tc = draft.toolClass || 'shell'
    const pat = (draft.targetPattern || '.env').trim()
    policyClause = `forbid(P, A, R) :- requested_action(P, A, R), context_attr("gate_tool_class", ${quoteMangleString(tc)}), context_attr("gate_target", Target), :string:contains(Target, ${quoteMangleString(pat)}).`
    scopeTag = `tool:${tc}|match:${pat}`
    summary = `Hard Stop on ${tc} calls targeting "${pat}".`
  } else if (draft.kind === 'jurisdiction') {
    const jur = (draft.jurisdiction || 'SANCTIONED').trim().toUpperCase()
    policyClause = `forbid(P, A, R) :- requested_action(P, A, R), active_jurisdiction(${quoteMangleString(jur)}).`
    scopeTag = `jurisdiction:${jur}`
    summary = `Hard Stop whenever active jurisdiction is ${jur}.`
  }

  const ilangMarkdown = [
    `::BOUNDARY{id:${id}, authority:@RUNTIME, layer:A, enforce:M8, scope:"${scopeTag}"}`,
    `# ${cleanTitle}`,
    `- Rationale: ${note}`,
    `- Layer-A PolicyDAG: \`${policyClause}\``,
    `- Guarantee: Cryptographically enforced at L0 (Prohibition Monotonicity — Layer B cannot override Layer A).`
  ].join('\n')

  return { id, policyClause, ilangMarkdown, summary }
}

export interface RuleBuilderDraft {
  kind: RuleQuickPickKind
  actionName: string
  outcome: 'allow_spend' | 'allow_approval' | 'hard_stop' | 'custom_allow'
  customActionLabel?: string
  conditions: RuleConditionDraft[]
  tier: number
  domain: string
}

export interface CompiledRuleOutput {
  target: 'rules' | 'policy'
  tier: number
  domain: string
  clauses: string[]
  previewSummary: string
}

export interface SchemaMismatchWarning {
  message: string
  suggestedPredicate?: string
  expectedSubjectType?: string
  expectedObjectType?: string
}

function sanitizeIdent(raw: string, fallback = 'item'): string {
  const clean = (raw || '')
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9_]+/g, '_')
    .replace(/^_+|_+$/g, '')
  if (!clean) return fallback
  return /^[0-9]/.test(clean) ? `r_${clean}` : clean
}

export function quoteMangleString(raw: string): string {
  return `"${(raw || '').replace(/\\/g, '\\\\').replace(/"/g, '\\"')}"`
}

/**
 * Infers a friendly object type from a typed value so the Sentence Builder can warn users
 * in plain English before submitting an incompatible predicate/object pair.
 */
function inferFriendlyValueType(value: string): string | null {
  const v = (value || '').trim().toLowerCase()
  if (!v) return null
  if (/(iphone|pixel|galaxy|samsung|android|phone|smartphone)/.test(v)) return 'smartphone'
  if (/(tesla|bmw|audi|porsche|toyota|honda|ford|car|sedan|suv|truck|vehicle)/.test(v)) return 'vehicle'
  if (/(eur|usd|gbp|chf|jpy|btc|bsv)/.test(v)) return 'currency'
  if (/^\d+(\.\d+)?$/.test(v)) return 'number'
  if (/@/.test(v)) return 'email'
  return null
}

/**
 * Checks a typed Fact sentence against committed `predicate_schema/3` definitions and
 * returns a gentle, actionable plain-English warning if the object or subject type mismatches.
 */
export function checkSentenceSchemaMismatch(
  predicate: string,
  subjectType: string,
  objectValue: string,
  objectType: string,
  schemas: PredicateSchemaItem[]
): SchemaMismatchWarning | null {
  const cleanPred = sanitizeIdent(predicate, '')
  if (!cleanPred) return null
  const matching = schemas.find((s) => sanitizeIdent(s.predicate, '') === cleanPred)
  const inferred = inferFriendlyValueType(objectValue)
  const effectiveObjType = (objectType || inferred || '').trim().toLowerCase()

  if (matching) {
    const reqObj = matching.objectType.trim().toLowerCase()
    const reqSubj = matching.subjectType.trim().toLowerCase()
    if (inferred && reqObj && inferred !== reqObj) {
      const better = schemas.find((s) => s.objectType.trim().toLowerCase() === inferred)
      return {
        message: better
          ? `"${objectValue}" is a ${inferred}, not a ${reqObj}. Did you mean "${prettyPredicate(better.predicate)}"?`
          : `"${objectValue}" looks like a ${inferred}, but "${prettyPredicate(matching.predicate)}" expects a ${reqObj}.`,
        suggestedPredicate: better?.predicate,
        expectedSubjectType: reqSubj,
        expectedObjectType: reqObj
      }
    }
    if (effectiveObjType && reqObj && effectiveObjType !== reqObj) {
      const better = schemas.find((s) => s.objectType.trim().toLowerCase() === effectiveObjType)
      return {
        message: better
          ? `"${prettyPredicate(matching.predicate)}" expects a ${reqObj}, not a ${effectiveObjType}. Did you mean "${prettyPredicate(better.predicate)}"?`
          : `"${prettyPredicate(matching.predicate)}" expects a ${reqObj}.`,
        suggestedPredicate: better?.predicate,
        expectedSubjectType: reqSubj,
        expectedObjectType: reqObj
      }
    }
    if (subjectType && reqSubj && subjectType.trim().toLowerCase() !== reqSubj) {
      return {
        message: `"${prettyPredicate(matching.predicate)}" expects a ${reqSubj} as the subject.`,
        expectedSubjectType: reqSubj,
        expectedObjectType: reqObj
      }
    }
  }
  return null
}

export function compileSpendingLimitFact(currency: string, amount: number, epochVersion = 1): {
  atoms: string[]
  annotation: string
} {
  const cur = (currency || 'eur').trim().toLowerCase()
  const safeAmt = Math.max(0, Math.round(Number(amount) || 0))
  const safeVer = Math.max(1, Math.round(epochVersion))
  return {
    atoms: [`asserted_fact(${quoteMangleString(`tx_limit:${cur}`)}, ${safeAmt}, ${safeVer})`],
    annotation: `Spending limit for ${cur.toUpperCase()} set to ${safeAmt.toLocaleString('en-US')}`
  }
}

export function compileGrantMandateFact(principal: string, scope: string): {
  atoms: string[]
  annotation: string
} {
  const cleanPrincipal = principal.trim()
  const cleanScope = scope.trim().toLowerCase()
  return {
    atoms: [`authorized_scope(${quoteMangleString(cleanPrincipal)}, ${quoteMangleString(cleanScope)})`],
    annotation: `${cleanPrincipal} granted key mandate ${cleanScope}`
  }
}

export function compileBlockAgentFact(agent: string): {
  atoms: string[]
  tier: number
  annotation: string
} {
  const cleanAgent = agent.trim()
  return {
    atoms: [`revoked(${quoteMangleString(cleanAgent)})`],
    tier: 0, // L0 prohibition monotonicity
    annotation: `${cleanAgent} added to blocked list`
  }
}

export function compileTypedSentenceFact(input: {
  subject: string
  subjectType?: string
  predicate: string
  object: string
  objectType?: string
  polarity?: 'affirmative' | 'negative'
  deontic?: '' | 'obligation' | 'prohibition' | 'permission'
  validFromMs?: number
  validToMs?: number
  evidenceRef?: string
}): {
  assertions: CanonicalAssertionInput[]
  annotation: string
} {
  const pred = sanitizeIdent(input.predicate, 'related_to')
  const objType = (input.objectType || inferFriendlyValueType(input.object) || 'value').trim().toLowerCase()
  const subjType = (input.subjectType || 'entity').trim().toLowerCase()
  const id = `A${Math.abs(hashString(`${input.subject}|${pred}|${input.object}`)).toString(36).slice(0, 6).toUpperCase()}`
  const assertion: CanonicalAssertionInput = {
    id,
    subject: input.subject.trim(),
    subjectType: subjType,
    predicate: pred,
    object: input.object.trim(),
    objectType: objType,
    polarity: input.polarity === 'negative' ? 'negative' : 'affirmative',
    deontic: input.deontic || undefined,
    validFromMs: input.validFromMs || undefined,
    validToMs: input.validToMs || undefined,
    evidenceRef: input.evidenceRef?.trim() || undefined
  }
  return {
    assertions: [assertion],
    annotation: `${assertion.subject} ${prettyPredicate(pred)} ${assertion.object}`
  }
}

function hashString(s: string): number {
  let h = 2166136261
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i)
    h = Math.imul(h, 16777619)
  }
  return h | 0
}

/**
 * Compiles the Apple-Shortcuts-style Visual IF / THEN Rule Builder into strictly valid,
 * stratified `mangle-go` clauses (including integer `|> do fn:group_by, fn:sum` aggregations
 * and L0 `PolicyDAG` Hard Stops).
 */
export function compileVisualRule(draft: RuleBuilderDraft): CompiledRuleOutput {
  const domain = (draft.domain || 'general').trim() || 'general'

  // Hard Stop routes directly to L0 PolicyDAG using real PolicyDAG EDB predicates
  // (`requested_action`, `context_attr`, `active_jurisdiction`, `principal_type`, `resource_level`).
  if (draft.outcome === 'hard_stop') {
    const conds: string[] = []
    const humanParts: string[] = []
    for (const c of draft.conditions) {
      if (c.field === 'ilang_restrictive') {
        conds.push('context_attr("ilang_restrictive", "true")')
        humanParts.push('iLang judgment mode is restrictive (M5–M8)')
      } else if (c.field === 'ilang_mode') {
        const m = (c.value || 'M8').trim().toUpperCase()
        conds.push(`context_attr("ilang_mode", ${quoteMangleString(m)})`)
        humanParts.push(`iLang mode is ${m}`)
      } else if (c.field === 'gate_tool_target' && c.value.trim()) {
        const tc = c.toolClass || 'shell'
        const pat = c.value.trim()
        conds.push(
          `context_attr("gate_tool_class", ${quoteMangleString(tc)}), context_attr("gate_target", Target), :string:contains(Target, ${quoteMangleString(pat)})`
        )
        humanParts.push(`${tc} target contains "${pat}"`)
      } else if (c.field === 'jurisdiction' && c.value.trim()) {
        const jur = c.value.trim().toUpperCase()
        conds.push(`active_jurisdiction(${quoteMangleString(jur)})`)
        humanParts.push(`jurisdiction is ${jur}`)
      } else if (c.field === 'is_blocked') {
        conds.push('context_attr("actor_revoked", "true")')
        humanParts.push('actor is flagged revoked')
      } else if (c.field === 'mandate_scope' && c.value.trim()) {
        const sc = c.value.trim().toLowerCase()
        conds.push(`context_attr("mandate_scope", ${quoteMangleString(sc)})`)
        humanParts.push(`mandate scope is ${sc}`)
      } else if (c.field === 'amount_le_fixed' && Number(c.value) > 0) {
        const cap = Math.round(Number(c.value))
        conds.push(`resource_level(R, ${quoteMangleString(String(cap))})`)
        humanParts.push(`resource clearance level is ${cap}`)
      }
    }
    if (conds.length === 0) {
      conds.push('context_attr("ilang_restrictive", "true")')
      humanParts.push('iLang judgment mode is restrictive (M5–M8)')
    }
    const clause = `forbid(P, A, R) :- requested_action(P, A, R), ${conds.join(', ')}.`
    return {
      target: 'policy',
      tier: 0,
      domain,
      clauses: [clause],
      previewSummary: `Hard Stop: Block action whenever ${humanParts.join(' and ')}.`
    }
  }

  const clauses: string[] = []
  const bodyAtoms: string[] = []
  const humanParts: string[] = []
  let head = ''

  const hasTotalSpent = draft.conditions.some((c) => c.field === 'total_spent_le')

  if (draft.outcome === 'allow_spend') {
    head = 'can_spend(A, Cur, Amt)'
    bodyAtoms.push('request_spend(A, Cur, Amt)')
  } else if (draft.outcome === 'allow_approval') {
    head = 'can_approve(A, Amt)'
    bodyAtoms.push('request_tx(A, Amt)')
  } else {
    const customPred = `can_${sanitizeIdent(draft.customActionLabel || draft.actionName || 'act')}`
    head = `${customPred}(A, Amt)`
    bodyAtoms.push('request_tx(A, Amt)')
  }

  if (hasTotalSpent) {
    clauses.push('total_spend(A, Total) :- spend_event(A, _, EvAmt) |> do fn:group_by(A), let Total = fn:sum(EvAmt).')
  }

  for (const c of draft.conditions) {
    if (c.field === 'mandate_scope' && c.value.trim()) {
      const sc = c.value.trim().toLowerCase()
      bodyAtoms.push(`authorized_scope(A, ${quoteMangleString(sc)})`)
      humanParts.push(`key holds mandate ${sc}`)
    } else if (c.field === 'amount_le_limit') {
      const cur = (c.currency || 'eur').trim().toLowerCase()
      bodyAtoms.push(`active_fact(${quoteMangleString(`tx_limit:${cur}`)}, Lim, _)`)
      if (draft.outcome === 'allow_spend') {
        bodyAtoms.push(`Cur = ${quoteMangleString(cur)}`)
      }
      bodyAtoms.push(':le(Amt, Lim)')
      humanParts.push(`amount is within the ${cur.toUpperCase()} spending limit`)
    } else if (c.field === 'amount_le_fixed' && Number(c.value) > 0) {
      const cap = Math.round(Number(c.value))
      if (draft.outcome === 'allow_spend' && c.currency) {
        bodyAtoms.push(`Cur = ${quoteMangleString(c.currency.trim().toLowerCase())}`)
      }
      bodyAtoms.push(`:le(Amt, ${cap})`)
      humanParts.push(`amount is at most ${cap.toLocaleString('en-US')}`)
    } else if (c.field === 'total_spent_le' && Number(c.value) > 0) {
      const cap = Math.round(Number(c.value))
      bodyAtoms.push('total_spend(A, Total)')
      bodyAtoms.push(`:le(Total, ${cap})`)
      humanParts.push(`total spent is at most ${cap.toLocaleString('en-US')}`)
    } else if (c.field === 'not_blocked') {
      bodyAtoms.push('!revoked(A)')
      humanParts.push('person is not blocked')
    }
  }

  if (bodyAtoms.length === 1) {
    bodyAtoms.push('!revoked(A)')
    humanParts.push('person is not blocked')
  }

  clauses.push(`${head} :- ${bodyAtoms.join(', ')}.`)

  const outcomeLabel =
    draft.outcome === 'allow_spend'
      ? 'Allow spend'
      : draft.outcome === 'allow_approval'
        ? 'Allow approval'
        : `Allow ${prettyPredicate(draft.customActionLabel || draft.actionName || 'action')}`

  return {
    target: 'rules',
    tier: draft.tier,
    domain,
    clauses,
    previewSummary: `${outcomeLabel} when ${humanParts.join(', ')}.`
  }
}
