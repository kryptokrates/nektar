import type { LawBookContents } from './judgeApi.ts'
import { parseSimpleAtom, prettyPredicate } from './humanize.ts'
import { quoteMangleString } from './compileRules.ts'

interface QuestionFieldSpec {
  key: string
  label: string
  type: 'text' | 'number' | 'select'
  placeholder: string
  defaultValue: string
  suggestions: string[]
}

export interface GeneratedQuestionCard {
  id: string
  title: string
  description: string
  predicate: string
  fields: QuestionFieldSpec[]
  requiresRequestFact: boolean
  buildQueryAtom: (values: Record<string, string>) => string
  buildRequestFact?: (values: Record<string, string>) => string | null
  buildProhibitionAtom?: (values: Record<string, string>) => string | null
}

export interface ExtractedEntities {
  agents: string[]
  currencies: string[]
  mandates: string[]
  subjects: string[]
  objects: string[]
  predicates: string[]
  sampleAmounts: string[]
}

export function extractEntitiesFromContents(contents: LawBookContents | null): ExtractedEntities {
  const agents = new Set<string>()
  const currencies = new Set<string>()
  const mandates = new Set<string>()
  const subjects = new Set<string>()
  const objects = new Set<string>()
  const predicates = new Set<string>()
  const sampleAmounts = new Set<string>()

  if (!contents) {
    return { agents: [], currencies: ['eur'], mandates: [], subjects: [], objects: [], predicates: [], sampleAmounts: [] }
  }

  for (const s of contents.schemas ?? []) {
    if (s.predicate) predicates.add(s.predicate)
  }

  for (const f of contents.facts ?? []) {
    for (const a of f.assertions ?? []) {
      if (a.subject) subjects.add(a.subject)
      if (a.object) objects.add(a.object)
      if (a.predicate) predicates.add(a.predicate)
    }
    for (const raw of f.atoms ?? []) {
      const p = parseSimpleAtom(raw)
      if (!p) continue
      if (p.pred === 'authorized_scope' && p.args.length >= 2) {
        agents.add(p.args[0])
        mandates.add(p.args[1])
      } else if ((p.pred === 'entity_role' || p.pred === 'agent_role') && p.args.length >= 2) {
        agents.add(p.args[0])
      } else if (p.pred === 'revoked' && p.args.length >= 1) {
        agents.add(p.args[0])
      } else if (p.pred === 'asserted_fact' && p.args.length >= 2) {
        if (p.args[0].startsWith('tx_limit:')) {
          currencies.add(p.args[0].slice('tx_limit:'.length).toLowerCase())
          const lim = Number(p.args[1])
          if (Number.isFinite(lim) && lim > 0) {
            sampleAmounts.add(String(Math.max(1, Math.round(lim * 0.9))))
          }
        }
      } else if (p.pred === 'request_spend' && p.args.length >= 3) {
        agents.add(p.args[0])
        currencies.add(p.args[1].toLowerCase())
        sampleAmounts.add(p.args[2])
      } else if (p.pred === 'request_tx' && p.args.length >= 2) {
        agents.add(p.args[0])
        sampleAmounts.add(p.args[1])
      }
    }
  }

  if (currencies.size === 0) currencies.add('eur')

  return {
    agents: Array.from(agents),
    currencies: Array.from(currencies),
    mandates: Array.from(mandates),
    subjects: Array.from(subjects),
    objects: Array.from(objects),
    predicates: Array.from(predicates),
    sampleAmounts: Array.from(sampleAmounts)
  }
}

/**
 * Auto-generates plain-English Question Cards from the active Rulebook's rules & assertions,
 * including automatic L0 safety-lock pairing (`revoked(...)`) and automatic request-fact binding.
 */
export function generateQuestionCards(contents: LawBookContents | null): GeneratedQuestionCard[] {
  const entities = extractEntitiesFromContents(contents)
  const cards: GeneratedQuestionCard[] = []
  const seen = new Set<string>()

  const allClauses = (contents?.rules ?? []).flatMap((r) => r.clauses)
  const defaultAgent = entities.agents[0] || 'agent-1'
  const defaultCurrency = entities.currencies[0] || 'eur'
  const defaultAmt = entities.sampleAmounts[0] || '4500'

  for (const clause of allClauses) {
    const [headRaw, bodyRaw = ''] = clause.split(':-').map((s) => s.trim())
    const head = parseSimpleAtom(headRaw)
    if (!head || seen.has(head.pred)) continue
    if (head.pred === 'total_spend' || head.pred === 'active_fact') continue
    seen.add(head.pred)

    const usesRequestSpend = bodyRaw.includes('request_spend(')
    const usesRequestTx = bodyRaw.includes('request_tx(')
    const usesRevoked = bodyRaw.includes('revoked(')

    if (head.pred === 'can_spend' && head.args.length === 3) {
      cards.push({
        id: 'q-can-spend',
        title: 'Can an agent spend money?',
        description: 'Checks delegated key mandate, spending limit, and revocation blocks.',
        predicate: 'can_spend',
        requiresRequestFact: usesRequestSpend,
        fields: [
          {
            key: 'agent',
            label: 'Agent',
            type: 'text',
            placeholder: 'agent-1',
            defaultValue: defaultAgent,
            suggestions: entities.agents.length > 0 ? entities.agents : ['agent-1']
          },
          {
            key: 'amount',
            label: 'Amount',
            type: 'number',
            placeholder: '4500',
            defaultValue: defaultAmt,
            suggestions: entities.sampleAmounts
          },
          {
            key: 'currency',
            label: 'Currency',
            type: 'select',
            placeholder: 'EUR',
            defaultValue: defaultCurrency,
            suggestions: Array.from(new Set([...entities.currencies, 'eur', 'usd', 'gbp', 'chf']))
          }
        ],
        buildQueryAtom: (v) =>
          `can_spend(${quoteMangleString(v.agent || defaultAgent)}, ${quoteMangleString((v.currency || defaultCurrency).toLowerCase())}, ${Math.round(Number(v.amount || 0))})`,
        buildRequestFact: usesRequestSpend
          ? (v) =>
              `request_spend(${quoteMangleString(v.agent || defaultAgent)}, ${quoteMangleString((v.currency || defaultCurrency).toLowerCase())}, ${Math.round(Number(v.amount || 0))})`
          : undefined,
        buildProhibitionAtom: usesRevoked ? (v) => `revoked(${quoteMangleString(v.agent || defaultAgent)})` : undefined
      })
      continue
    }

    if (head.pred === 'can_approve' && head.args.length === 2) {
      cards.push({
        id: 'q-can-approve',
        title: 'Is an approval allowed?',
        description: 'Checks approver authority, amount cap, and safety blocks.',
        predicate: 'can_approve',
        requiresRequestFact: usesRequestTx,
        fields: [
          {
            key: 'agent',
            label: 'Person / Agent',
            type: 'text',
            placeholder: 'alice',
            defaultValue: defaultAgent,
            suggestions: entities.agents.length > 0 ? entities.agents : ['alice']
          },
          {
            key: 'amount',
            label: 'Amount',
            type: 'number',
            placeholder: '3000',
            defaultValue: entities.sampleAmounts[0] || '3000',
            suggestions: entities.sampleAmounts
          }
        ],
        buildQueryAtom: (v) =>
          `can_approve(${quoteMangleString(v.agent || defaultAgent)}, ${Math.round(Number(v.amount || 0))})`,
        buildRequestFact: usesRequestTx
          ? (v) => `request_tx(${quoteMangleString(v.agent || defaultAgent)}, ${Math.round(Number(v.amount || 0))})`
          : undefined,
        buildProhibitionAtom: usesRevoked ? (v) => `revoked(${quoteMangleString(v.agent || defaultAgent)})` : undefined
      })
      continue
    }

    // Generic rule card
    const fields: QuestionFieldSpec[] = head.args.map((arg, idx) => {
      const lower = arg.toLowerCase()
      const isNum = lower.includes('amt') || lower.includes('limit') || lower.includes('total') || lower.includes('amount')
      return {
        key: `arg_${idx}`,
        label: arg.replace(/_/g, ' '),
        type: isNum ? 'number' : 'text',
        placeholder: isNum ? '1000' : defaultAgent,
        defaultValue: isNum ? defaultAmt : idx === 0 ? defaultAgent : '',
        suggestions: idx === 0 ? entities.agents : []
      }
    })
    cards.push({
      id: `q-${head.pred}`,
      title: `Check: ${prettyPredicate(head.pred)}?`,
      description: 'Checks this rule against your saved facts.',
      predicate: head.pred,
      requiresRequestFact: usesRequestTx && fields.length === 2,
      fields,
      buildQueryAtom: (v) => {
        const renderedArgs = fields.map((f) => {
          const val = (v[f.key] ?? f.defaultValue).trim()
          return f.type === 'number' ? String(Math.round(Number(val || 0))) : quoteMangleString(val)
        })
        return `${head.pred}(${renderedArgs.join(', ')})`
      },
      buildRequestFact:
        usesRequestTx && fields.length === 2
          ? (v) =>
              `request_tx(${quoteMangleString((v.arg_0 ?? defaultAgent).trim())}, ${Math.round(Number(v.arg_1 || 0))})`
          : undefined,
      buildProhibitionAtom: usesRevoked
        ? (v) => `revoked(${quoteMangleString((v.arg_0 ?? defaultAgent).trim())})`
        : undefined
    })
  }

  // Add a "Check a saved fact" card whenever typed assertions exist
  const firstAssertion = (contents?.facts ?? []).flatMap((f) => f.assertions ?? [])[0]
  if (firstAssertion || (contents?.facts ?? []).length > 0) {
    const defSubj = firstAssertion?.subject || entities.subjects[0] || 'Alice'
    const defPred = firstAssertion?.predicate || entities.predicates[0] || 'favourite_phone'
    const defObj = firstAssertion?.object || entities.objects[0] || 'iPhone 17'
    cards.push({
      id: 'q-verified-fact',
      title: 'Check a verified fact',
      description: 'Confirm whether a specific fact is recorded and provable.',
      predicate: defPred,
      requiresRequestFact: false,
      fields: [
        {
          key: 'subject',
          label: 'Who / What',
          type: 'text',
          placeholder: 'Alice',
          defaultValue: defSubj,
          suggestions: entities.subjects
        },
        {
          key: 'predicate',
          label: 'Relationship',
          type: 'text',
          placeholder: 'favourite_phone',
          defaultValue: defPred,
          suggestions: entities.predicates
        },
        {
          key: 'object',
          label: 'Value',
          type: 'text',
          placeholder: 'iPhone 17',
          defaultValue: defObj,
          suggestions: entities.objects
        }
      ],
      buildQueryAtom: (v) => {
        const p = (v.predicate || defPred).trim().toLowerCase().replace(/[^a-z0-9_]+/g, '_')
        return `${p}(${quoteMangleString((v.subject || defSubj).trim())}, ${quoteMangleString((v.object || defObj).trim())})`
      }
    })
  }

  // Fallback starter card if Rulebook is completely empty
  if (cards.length === 0) {
    cards.push({
      id: 'q-default-spend',
      title: 'Can an agent spend money?',
      description: 'Add a spending rule first, or run a check to see honest silence.',
      predicate: 'can_spend',
      requiresRequestFact: false,
      fields: [
        { key: 'agent', label: 'Agent', type: 'text', placeholder: 'agent-1', defaultValue: 'agent-1', suggestions: ['agent-1'] },
        { key: 'amount', label: 'Amount', type: 'number', placeholder: '4500', defaultValue: '4500', suggestions: ['4500', '9000'] },
        { key: 'currency', label: 'Currency', type: 'select', placeholder: 'EUR', defaultValue: 'eur', suggestions: ['eur', 'usd', 'gbp'] }
      ],
      buildQueryAtom: (v) =>
        `can_spend(${quoteMangleString(v.agent || 'agent-1')}, ${quoteMangleString((v.currency || 'eur').toLowerCase())}, ${Math.round(Number(v.amount || 0))})`,
      buildProhibitionAtom: (v) => `revoked(${quoteMangleString(v.agent || 'agent-1')})`
    })
  }

  return cards
}
