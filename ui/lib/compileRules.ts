import type { CanonicalAssertionInput, PredicateSchemaItem } from './judgeApi.ts'
import { prettyPredicate } from './humanize.ts'

export type FactQuickPickKind = 'spending_limit' | 'assign_role' | 'block_agent' | 'typed_sentence'
export type RuleQuickPickKind = 'spending_cap' | 'approval_rule' | 'hard_stop' | 'custom_if_then'

export interface RuleConditionDraft {
  id: string
  field: 'role' | 'amount_le_limit' | 'amount_le_fixed' | 'total_spent_le' | 'not_blocked' | 'is_blocked'
  operator: 'equals' | 'at_most' | 'not_in' | 'in'
  value: string
  currency?: string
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

export function sanitizeIdent(raw: string, fallback = 'item'): string {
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
export function inferFriendlyValueType(value: string): string | null {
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

export function compileAssignRoleFact(agent: string, role: string): {
  atoms: string[]
  annotation: string
} {
  const cleanAgent = agent.trim()
  const cleanRole = role.trim().toLowerCase()
  return {
    atoms: [`entity_role(${quoteMangleString(cleanAgent)}, ${quoteMangleString(cleanRole)})`],
    annotation: `${cleanAgent} assigned role ${cleanRole}`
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
  const domain = (draft.domain || 'default').trim() || 'default'

  // Hard Stop routes directly to L0 PolicyDAG
  if (draft.outcome === 'hard_stop') {
    const conds: string[] = []
    const humanParts: string[] = []
    for (const c of draft.conditions) {
      if (c.field === 'is_blocked') {
        conds.push('revoked(P)')
        humanParts.push('person is on the blocked list')
      } else if (c.field === 'role' && c.value.trim()) {
        conds.push(`role(P, ${quoteMangleString(c.value.trim().toLowerCase())})`)
        humanParts.push(`role is ${c.value.trim()}`)
      } else if (c.field === 'amount_le_fixed' && Number(c.value) > 0) {
        const cap = Math.round(Number(c.value))
        conds.push(`level(R, L), :gt(L, ${cap})`)
        humanParts.push(`level is over ${cap}`)
      }
    }
    if (conds.length === 0) {
      conds.push('revoked(P)')
      humanParts.push('person is blocked')
    }
    const clause = `forbid(P, A, R) :- principal(P), action(A), resource(R), ${conds.join(', ')}.`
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
    if (c.field === 'role' && c.value.trim()) {
      const role = c.value.trim().toLowerCase()
      bodyAtoms.push(`entity_role(A, ${quoteMangleString(role)})`)
      humanParts.push(`role is ${role}`)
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
