import type {
  CanonicalAssertionInput,
  DerivationStep,
  LawBookFactItem
} from './judgeApi.ts'

export interface HumanFactView {
  id: string
  title: string
  subtitle: string
  category: 'limit' | 'mandate' | 'block' | 'assertion' | 'request' | 'schema' | 'fact'
  privacyLabel: 'Public' | 'Team' | 'Confidential'
  folderLabel: string
  evidenceRef?: string
  validRangeLabel?: string
  rawAtoms: string[]
  seq: number
  tier: number
  epoch: number
  hdp: string
  annotation?: string
}

export interface HumanRuleView {
  id: string
  title: string
  summary: string
  kind: 'safety' | 'rule'
  isSystemDefault?: boolean
  privacyLabel: 'Public' | 'Team' | 'Confidential'
  folderLabel: string
  headPredicate: string
  rawClause: string
  seq?: number
  tier: number
}

export interface HumanWhyStep {
  label: string
  detail: string
  kind: 'fact' | 'rule' | 'check_absent' | 'conclusion'
  rawAtom: string
}

export function privacyLabelForTier(tier: number): 'Public' | 'Team' | 'Confidential' {
  if (tier <= 0) return 'Public'
  if (tier <= 50) return 'Team'
  return 'Confidential'
}

export function folderLabelForDomain(domain?: string): string {
  const clean = (domain || '').trim()
  if (!clean || clean === 'default' || clean === 'general') return 'General'
  return clean
    .split(/[/_-]+/)
    .filter(Boolean)
    .map((p) => p.charAt(0).toUpperCase() + p.slice(1))
    .join(' / ')
}

function formatCurrencyAmount(amount: string | number, currency?: string): string {
  const num = typeof amount === 'number' ? amount : Number(amount)
  const formatted = Number.isFinite(num) ? num.toLocaleString('en-US') : String(amount)
  const cur = (currency || '').trim().toUpperCase()
  if (cur === 'EUR') return `€${formatted}`
  if (cur === 'USD') return `$${formatted}`
  if (cur === 'GBP') return `£${formatted}`
  if (cur === 'CHF') return `CHF ${formatted}`
  return cur ? `${formatted} ${cur}` : formatted
}

export function prettyPredicate(pred: string): string {
  return (pred || '')
    .trim()
    .replace(/^can_/, 'allow ')
    .replace(/_/g, ' ')
    .replace(/\s+/g, ' ')
}

export function parseSimpleAtom(raw: string): { pred: string; args: string[] } | null {
  const clean = (raw || '').trim().replace(/\.$/, '')
  const m = /^([a-zA-Z0-9_:]+)\((.*)\)$/.exec(clean)
  if (!m) return null
  const pred = m[1]
  const body = m[2].trim()
  if (!body) return { pred, args: [] }
  const args: string[] = []
  let cur = ''
  let inQuotes = false
  let depth = 0
  for (let i = 0; i < body.length; i++) {
    const ch = body[i]
    if (ch === '"' && body[i - 1] !== '\\') {
      inQuotes = !inQuotes
      cur += ch
      continue
    }
    if (!inQuotes) {
      if (ch === '(' || ch === '[') depth++
      if (ch === ')' || ch === ']') depth = Math.max(0, depth - 1)
      if (ch === ',' && depth === 0) {
        args.push(unquoteArg(cur))
        cur = ''
        continue
      }
    }
    cur += ch
  }
  if (cur.trim() !== '') args.push(unquoteArg(cur))
  return { pred, args }
}

function unquoteArg(raw: string): string {
  const t = raw.trim()
  if (t.length >= 2 && t.startsWith('"') && t.endsWith('"')) {
    return t.slice(1, -1).replace(/\\"/g, '"')
  }
  return t
}

export function humanizeAtom(rawAtom: string): {
  title: string
  subtitle: string
  category: HumanFactView['category']
} {
  const parsed = parseSimpleAtom(rawAtom)
  if (!parsed) {
    return { title: rawAtom.trim(), subtitle: 'Recorded fact', category: 'fact' }
  }
  const { pred, args } = parsed

  if ((pred === 'asserted_fact' || pred === 'active_fact') && args.length >= 2) {
    const key = args[0]
    const val = args[1]
    if (key.startsWith('tx_limit:')) {
      const cur = key.slice('tx_limit:'.length)
      return {
        title: `Spending limit for ${cur.toUpperCase()} is ${formatCurrencyAmount(val, cur)}`,
        subtitle: 'Spending limit',
        category: 'limit'
      }
    }
    if (key.startsWith('approval_limit:')) {
      const cur = key.slice('approval_limit:'.length)
      return {
        title: `Approval limit for ${cur.toUpperCase()} is ${formatCurrencyAmount(val, cur)}`,
        subtitle: 'Approval limit',
        category: 'limit'
      }
    }
    return {
      title: `${prettyPredicate(key.replace(/:/g, ' '))} is ${val}`,
      subtitle: 'Recorded value',
      category: 'fact'
    }
  }

  if (pred === 'tx_limit' && args.length >= 2) {
    return {
      title: `Spending limit for ${args[0].toUpperCase()} is ${formatCurrencyAmount(args[1], args[0])}`,
      subtitle: 'Spending limit',
      category: 'limit'
    }
  }

  if (pred === 'authorized_scope' && args.length >= 2) {
    return {
      title: `${args[0]} authorized for ${args[1]}`,
      subtitle: 'Delegated key mandate',
      category: 'mandate'
    }
  }

  // Read-only backward compatibility for legacy role atoms in older shards
  if ((pred === 'entity_role' || pred === 'agent_role') && args.length >= 2) {
    return {
      title: `${args[0]} authorized (${args[1]})`,
      subtitle: 'Legacy authorization record',
      category: 'mandate'
    }
  }

  if (pred === 'revoked' && args.length >= 1) {
    return {
      title: `${args[0]} is blocked`,
      subtitle: 'Safety block',
      category: 'block'
    }
  }

  if (pred === 'forbid' && args.length >= 1) {
    return {
      title: `Blocked: ${args.join(' ')}`,
      subtitle: 'Safety lock',
      category: 'block'
    }
  }

  if (pred === 'request_spend' && args.length >= 3) {
    return {
      title: `Spend request: ${args[0]} for ${formatCurrencyAmount(args[2], args[1])}`,
      subtitle: 'Logged spend check',
      category: 'request'
    }
  }

  if (pred === 'request_tx' && args.length >= 2) {
    return {
      title: `Approval request: ${args[0]} for ${formatCurrencyAmount(args[1])}`,
      subtitle: 'Logged approval check',
      category: 'request'
    }
  }

  if (pred === 'spend_event' && args.length >= 3) {
    return {
      title: `${args[0]} spent ${formatCurrencyAmount(args[2])} (${args[1]})`,
      subtitle: 'Recorded spend event',
      category: 'fact'
    }
  }

  if (pred === 'has_newer_revision' && args.length >= 2) {
    const key = args[0]
    const label = key.startsWith('tx_limit:')
      ? `the ${key.slice('tx_limit:'.length).toUpperCase()} spending limit`
      : prettyPredicate(key.replace(/:/g, ' '))
    return {
      title: `${label} has a newer version`,
      subtitle: 'Version check',
      category: 'fact'
    }
  }

  if (pred === 'retracted_key' && args.length >= 1) {
    const key = args[0]
    const label = key.startsWith('tx_limit:')
      ? `the ${key.slice('tx_limit:'.length).toUpperCase()} spending limit`
      : prettyPredicate(key.replace(/:/g, ' '))
    return {
      title: `${label} was removed`,
      subtitle: 'Removal check',
      category: 'block'
    }
  }

  if (pred === 'predicate_schema' && args.length >= 3) {
    return {
      title: `Type rule: "${prettyPredicate(args[0])}" links a ${args[1]} to a ${args[2]}`,
      subtitle: 'Automatic type guard',
      category: 'schema'
    }
  }

  if (pred === 'assertion' && args.length >= 6) {
    const subj = args[1]
    const rel = prettyPredicate(args[3])
    const obj = args[4]
    const pol = args[6] === 'negative' ? 'is NOT' : 'is'
    return {
      title: `${subj}'s ${rel} ${pol} ${obj}`,
      subtitle: 'Verified fact',
      category: 'assertion'
    }
  }

  if (args.length === 2) {
    return {
      title: `${args[0]} · ${prettyPredicate(pred)} · ${args[1]}`,
      subtitle: 'Recorded fact',
      category: 'fact'
    }
  }
  if (args.length === 1) {
    return {
      title: `${args[0]} is ${prettyPredicate(pred)}`,
      subtitle: 'Recorded fact',
      category: 'fact'
    }
  }
  return {
    title: `${prettyPredicate(pred)}: ${args.join(', ')}`,
    subtitle: 'Recorded fact',
    category: 'fact'
  }
}

function formatValidityWindow(a: CanonicalAssertionInput): string | undefined {
  const fmt = (ms: number) =>
    new Date(ms).toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' })
  if (a.validFromMs && a.validToMs) return `${fmt(a.validFromMs)} to ${fmt(a.validToMs)}`
  if (a.validToMs) return `Valid until ${fmt(a.validToMs)}`
  if (a.validFromMs) return `Valid from ${fmt(a.validFromMs)}`
  return undefined
}

function humanizeAssertion(a: CanonicalAssertionInput): string {
  const rel = prettyPredicate(a.predicate)
  const neg = a.polarity === 'negative'
  const deonticPrefix =
    a.deontic === 'obligation'
      ? 'Must: '
      : a.deontic === 'prohibition'
        ? 'Forbidden: '
        : a.deontic === 'permission'
          ? 'Permitted: '
          : ''
  if (neg) {
    return `${deonticPrefix}${a.subject}'s ${rel} is NOT ${a.object}`
  }
  return `${deonticPrefix}${a.subject}'s ${rel} is ${a.object}`
}

export function humanizeFactRecord(item: LawBookFactItem): HumanFactView[] {
  const privacyLabel = privacyLabelForTier(item.tier)
  const folderLabel = folderLabelForDomain(item.domain)
  const views: HumanFactView[] = []

  if (item.assertions && item.assertions.length > 0) {
    for (let i = 0; i < item.assertions.length; i++) {
      const a = item.assertions[i]
      const validRangeLabel = formatValidityWindow(a)
      const parts: string[] = [privacyLabel]
      if (folderLabel !== 'General') parts.push(folderLabel)
      if (a.evidenceRef) parts.push(`Source ${a.evidenceRef}`)
      if (validRangeLabel) parts.push(validRangeLabel)
      views.push({
        id: `fact-${item.seq}-a-${i}`,
        title: humanizeAssertion(a),
        subtitle: parts.join(' · '),
        category: 'assertion',
        privacyLabel,
        folderLabel,
        evidenceRef: a.evidenceRef,
        validRangeLabel,
        rawAtoms: item.atoms ?? [],
        seq: item.seq,
        tier: item.tier,
        epoch: item.epoch,
        hdp: item.hdp,
        annotation: item.annotation
      })
    }
    return views
  }

  const atoms = (item.atoms ?? []).filter((a) => !a.trim().startsWith('assertion('))
  for (let i = 0; i < atoms.length; i++) {
    const h = humanizeAtom(atoms[i])
    // Hide low-level ephemeral check logs (`request_spend`, `request_tx`) and internal schema helpers from top-level clutter when filtered,
    // while tagging their category cleanly so the UI can collapse them.
    const parts = [h.subtitle, privacyLabel]
    if (folderLabel !== 'General') parts.push(folderLabel)
    views.push({
      id: `fact-${item.seq}-${i}`,
      title: h.title,
      subtitle: parts.join(' · '),
      category: h.category,
      privacyLabel,
      folderLabel,
      rawAtoms: [atoms[i]],
      seq: item.seq,
      tier: item.tier,
      epoch: item.epoch,
      hdp: item.hdp,
      annotation: item.annotation
    })
  }
  return views
}

export function humanizeRuleClause(
  clause: string,
  opts: { isPolicy?: boolean; tier?: number; domain?: string; seq?: number; index?: number } = {}
): HumanRuleView {
  const clean = (clause || '').trim()
  const tier = opts.tier ?? 0
  const privacyLabel = privacyLabelForTier(tier)
  const folderLabel = folderLabelForDomain(opts.domain)
  const [headRaw, bodyRaw = ''] = clean.split(':-').map((s) => s.trim())
  const head = parseSimpleAtom(headRaw)
  const headPred = head?.pred ?? 'rule'
  const isSafety = headPred === 'forbid' || headPred === 'deny' || headPred === 'deontic_violation'
  const isBuiltInDefaultForbid = headPred === 'forbid' && clean.includes('code-')
  const isSystemDefault =
    Boolean(opts.isPolicy) &&
    (headPred === 'permit' || headPred === 'level_ok' || isBuiltInDefaultForbid)

  // Extract human-friendly conditions from the rule body
  const conditions: string[] = []
  const body = bodyRaw.replace(/\.$/, '')

  if (/authorized_scope\([^,]+,\s*"([^"]+)"\)/.test(body)) {
    const scope = /authorized_scope\([^,]+,\s*"([^"]+)"\)/.exec(body)?.[1]
    if (scope) conditions.push(`key holds mandate ${scope}`)
  } else if (/entity_role\([^,]+,\s*"([^"]+)"\)/.test(body)) {
    const legacy = /entity_role\([^,]+,\s*"([^"]+)"\)/.exec(body)?.[1]
    if (legacy) conditions.push(`key matches legacy ${legacy}`)
  } else if (/agent_role\([^,]+,\s*"([^"]+)"\)/.test(body)) {
    const legacy = /agent_role\([^,]+,\s*"([^"]+)"\)/.exec(body)?.[1]
    if (legacy) conditions.push(`key matches legacy ${legacy}`)
  }

  if (/fn:sum\(/.test(body)) {
    conditions.push('total spent is calculated automatically')
  }
  if (/tx_limit:([a-zA-Z]+)/.test(body)) {
    const cur = /tx_limit:([a-zA-Z]+)/.exec(body)?.[1]
    conditions.push(`amount is within the ${cur ? cur.toUpperCase() : ''} spending limit`.trim())
  } else if (/tx_limit\(/.test(body)) {
    conditions.push('amount is within the spending limit')
  } else if (/:le\([^,]+,\s*(\d+)\)/.test(body)) {
    const lim = /:le\([^,]+,\s*(\d+)\)/.exec(body)?.[1]
    if (lim) conditions.push(`amount is at most ${Number(lim).toLocaleString('en-US')}`)
  } else if (/:lt\([^,]+,\s*(\d+)\)/.test(body)) {
    const lim = /:lt\([^,]+,\s*(\d+)\)/.exec(body)?.[1]
    if (lim) conditions.push(`amount is under ${Number(lim).toLocaleString('en-US')}`)
  } else if (/:gt\([^,]+,\s*(\d+)\)/.test(body)) {
    const lim = /:gt\([^,]+,\s*(\d+)\)/.exec(body)?.[1]
    if (lim) conditions.push(`amount is over ${Number(lim).toLocaleString('en-US')}`)
  } else if (/:le\(/.test(body)) {
    conditions.push('amount is within the allowed limit')
  }

  if (/context_attr\("ilang_restrictive",\s*"true"\)/.test(body)) {
    conditions.push('iLang judgment mode is restrictive (M5–M8)')
  }
  const ilangModeMatch = /context_attr\("ilang_mode",\s*"(M[1-8])"\)/.exec(body)
  if (ilangModeMatch) {
    conditions.push(`iLang mode is ${ilangModeMatch[1]}`)
  }
  const toolClassMatch = /context_attr\("gate_tool_class",\s*"([^"]+)"\)/.exec(body)
  const targetContainsMatch = /:string:(?:contains|starts_with)\([^,]+,\s*"([^"]+)"\)/.exec(body)
  if (toolClassMatch && targetContainsMatch) {
    conditions.push(`${toolClassMatch[1]} target matches "${targetContainsMatch[1]}"`)
  } else if (toolClassMatch) {
    conditions.push(`tool class is "${toolClassMatch[1]}"`)
  }
  const jurMatch = /active_jurisdiction\("([^"]+)"\)/.exec(body)
  if (jurMatch) {
    conditions.push(`jurisdiction is ${jurMatch[1]}`)
  }
  if (/context_attr\("actor_revoked",\s*"true"\)/.test(body)) {
    conditions.push('actor is flagged revoked')
  }
  const princTypeMatch = /principal_type\([^,]+,\s*"([^"]+)"\)/.exec(body)
  if (princTypeMatch) {
    conditions.push(`principal type is ${princTypeMatch[1]}`)
  }
  if (/!revoked\(/.test(body)) {
    conditions.push('not on the blocked list')
  } else if (/revoked\(/.test(body)) {
    conditions.push('is on the blocked list')
  }

  if (/!forbid\(/.test(body)) {
    conditions.push('no safety lock applies')
  }

  if (/action\([^,]+,\s*"([^"]+)"\)/.test(body)) {
    const act = /action\([^,]+,\s*"([^"]+)"\)/.exec(body)?.[1]
    if (act) conditions.push(`action is "${act}"`)
  }

  let title = ''
  if (isSystemDefault) {
    const act = head?.args?.[1] || ''
    if (headPred === 'permit' && act === 'read') {
      title = 'Built-in guard: allow reading only within approved privacy clearance'
    } else if (headPred === 'permit' && act === 'write') {
      title = 'Built-in guard: allow writing only within approved privacy clearance'
    } else if (headPred === 'permit' && act === 'sell') {
      title = 'Built-in guard: allow selling only distilled, permitted records'
    } else if (headPred === 'forbid' && clean.includes('code-')) {
      title = 'Built-in safety lock: never sell private code records by default'
    } else if (headPred === 'level_ok') {
      title = 'Built-in guard: enforce privacy clearance hierarchy'
    } else {
      title = `Built-in access guard (${prettyPredicate(headPred)}${act ? ` ${act}` : ''})`
    }
  } else if (isSafety) {
    if (conditions.length > 0) {
      title = `Block when ${conditions.join(' and ')}`
    } else {
      title = `Safety Lock: ${prettyPredicate(headPred)}`
    }
  } else if (headPred === 'can_spend') {
    title =
      conditions.length > 0
        ? `Allow spending when ${conditions.join(', ')}`
        : 'Allow spending when conditions match'
  } else if (headPred === 'can_approve') {
    title =
      conditions.length > 0
        ? `Allow approval when ${conditions.join(', ')}`
        : 'Allow approval when conditions match'
  } else if (headPred === 'total_spend') {
    title = 'Track total amount spent per agent'
  } else {
    const actionLabel = prettyPredicate(headPred)
    const cap = actionLabel.charAt(0).toUpperCase() + actionLabel.slice(1)
    title = conditions.length > 0 ? `${cap} when ${conditions.join(', ')}` : cap
  }

  const summaryParts = [isSafety ? 'Safety Lock' : 'Rule', privacyLabel]
  if (folderLabel !== 'General') summaryParts.push(folderLabel)

  return {
    id: `rule-${opts.isPolicy ? 'pol' : (opts.seq ?? 0)}-${opts.index ?? 0}`,
    title,
    summary: summaryParts.join(' · '),
    kind: isSafety ? 'safety' : 'rule',
    isSystemDefault,
    privacyLabel,
    folderLabel,
    headPredicate: headPred,
    rawClause: clean,
    seq: opts.seq,
    tier
  }
}

export function humanizeQuery(queryAtom: string): string {
  const parsed = parseSimpleAtom(queryAtom)
  if (!parsed) return queryAtom
  const { pred, args } = parsed
  if (pred === 'can_spend' && args.length >= 3) {
    return `${formatCurrencyAmount(args[2], args[1])} spend for ${args[0]}`
  }
  if (pred === 'can_approve' && args.length >= 2) {
    return `${formatCurrencyAmount(args[1])} approval for ${args[0]}`
  }
  if (pred === 'revoked' && args.length >= 1) {
    return `Check if ${args[0]} is blocked`
  }
  if (args.length === 2) {
    return `${args[0]}'s ${prettyPredicate(pred)} is ${args[1]}`
  }
  return `${prettyPredicate(pred)} (${args.join(', ')})`
}

export function humanizeVerdictHeadline(
  verdict: 'PROVEN' | 'DENIED' | 'UNPROVABLE',
  queryAtom: string,
  partiallyRedacted = false
): { badge: string; headline: string; tone: 'ok' | 'bad' | 'neutral' | 'warn' } {
  const q = humanizeQuery(queryAtom)
  if (verdict === 'PROVEN' && partiallyRedacted) {
    return {
      badge: 'Verified · Some Details Locked',
      headline: `Approved: ${q}`,
      tone: 'warn'
    }
  }
  if (verdict === 'PROVEN') {
    return {
      badge: 'Approved',
      headline: `Approved: ${q}`,
      tone: 'ok'
    }
  }
  if (verdict === 'DENIED') {
    return {
      badge: 'Blocked',
      headline: `Blocked: ${q}`,
      tone: 'bad'
    }
  }
  return {
    badge: 'Not Enough Proof',
    headline: `Could not approve: ${q}`,
    tone: 'neutral'
  }
}

/**
 * Flattens a DerivationStep in causal premise-before-conclusion order (§18)
 * so human readers see the supporting facts first and the final conclusion last.
 */
export function humanizeDerivation(step?: DerivationStep | null): HumanWhyStep[] {
  if (!step) return []
  const rows: HumanWhyStep[] = []
  const seen = new Set<string>()

  function walk(node: DerivationStep, isRoot: boolean) {
    for (const p of node.premises ?? []) {
      if (p.step) {
        walk(p.step, false)
      } else if (p.negated) {
        const key = 'neg:' + p.atom
        if (seen.has(key)) continue
        seen.add(key)
        const h = humanizeAtom(p.atom)
        const negText = h.title
          .replace(' is blocked', ' is NOT blocked')
          .replace(' has a newer version', ' is the latest version')
          .replace(' was removed', ' is still active')
        rows.push({
          label: `Checked: ${negText}`,
          detail: 'Verified absent from the Rulebook',
          kind: 'check_absent',
          rawAtom: `!${p.atom}`
        })
      } else {
        const key = 'fact:' + p.atom
        if (seen.has(key)) continue
        seen.add(key)
        const h = humanizeAtom(p.atom)
        rows.push({
          label: h.title,
          detail: p.factRef ? `Saved fact #${p.factRef.seq}` : 'Verified fact',
          kind: 'fact',
          rawAtom: p.atom
        })
      }
    }
    const ruleSummary = node.ruleText ? humanizeRuleClause(node.ruleText).title : humanizeQuery(node.derivedAtom)
    rows.push({
      label: isRoot ? `Final decision: ${humanizeQuery(node.derivedAtom)}` : `Matched rule: ${ruleSummary}`,
      detail: isRoot ? ruleSummary : 'Intermediate step',
      kind: isRoot ? 'conclusion' : 'rule',
      rawAtom: node.derivedAtom
    })
  }

  walk(step, true)
  return rows
}

export function humanizeVerifyError(raw?: string): string {
  const s = (raw || '').toLowerCase()
  if (!s) return 'This file failed the verification check and cannot be trusted.'
  if (s.includes('signature') || s.includes('sig')) {
    return 'Someone changed this file after it was signed, or the signature does not match the author.'
  }
  if (s.includes('bundlehash') || s.includes('digest') || s.includes('hash') || s.includes('hdp') || s.includes('merkle') || s.includes('root')) {
    return 'Someone altered the contents after this proof was sealed.'
  }
  if (s.includes('handle') || s.includes('bfinger')) {
    return 'The author handle on this file does not match its verified cryptographic identity.'
  }
  if (s.includes('unanchored')) {
    return 'This is a local signed draft that has not been sealed on Bitcoin yet.'
  }
  if (s.includes('revoked')) {
    return 'The author key used to sign this file has been revoked.'
  }
  if (s.includes('invalid .receipt.json') || s.includes('json') || s.includes('zip')) {
    return 'This file is not a valid Nektar proof receipt or Rulebook archive.'
  }
  return 'This proof did not pass independent verification. Expand Technical Proof below for exact details.'
}

export function dayGroupLabel(timestampMs: number, nowMs = Date.now()): 'Today' | 'Yesterday' | 'Earlier' {
  const d = new Date(timestampMs)
  const now = new Date(nowMs)
  const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime()
  const startOfYesterday = startOfToday - 24 * 60 * 60 * 1000
  if (d.getTime() >= startOfToday) return 'Today'
  if (d.getTime() >= startOfYesterday) return 'Yesterday'
  return 'Earlier'
}

export function formatTimeShort(timestampMs: number): string {
  const d = new Date(timestampMs)
  if (Number.isNaN(d.getTime())) return ''
  return d.toLocaleTimeString('en-US', { hour: '2-digit', minute: '2-digit', hour12: false })
}

export function formatDateShort(unixOrMs: number): string {
  if (!unixOrMs || unixOrMs <= 0) return ''
  const ms = unixOrMs > 1e11 ? unixOrMs : unixOrMs * 1000
  const d = new Date(ms)
  if (Number.isNaN(d.getTime())) return ''
  return d.toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' })
}
