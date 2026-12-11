import { fmtSats } from './format.ts'

export interface NotebookLite {
  id: string
  name: string
}

export interface FeedLite {
  shard: string
  text: string
}

export interface InlineTagParseResult {
  cleanedText: string
  matchedShard: string | null
  newSlug: string | null
}

export interface NotebookSuggestion {
  shard: string
  name: string
  reason: string
}

const SHOW_FIAT_KEY = 'nektar_show_fiat_hints_v1'
const DEFAULT_USD_PER_BSV = 50

const STOP_WORDS = new Set([
  'this', 'that', 'with', 'from', 'have', 'will', 'your', 'about', 'into',
  'when', 'what', 'where', 'which', 'their', 'there', 'before', 'after',
  'should', 'would', 'could', 'always', 'never', 'must', 'only', 'note',
  'rule', 'make', 'sure', 'keep', 'need', 'needs', 'using', 'used', 'every',
  'under', 'over', 'more', 'less', 'than', 'also', 'just', 'then', 'them'
])

function tokenize(input: string): string[] {
  return (input || '')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, ' ')
    .split(/\s+/)
    .filter((w) => w.length >= 3 && !STOP_WORDS.has(w) && !/^\d+$/.test(w))
}

function normalizeSlug(input: string): string {
  return input
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
}

/**
 * Formats an approximate real-money USD/cent equivalent for a satoshi amount.
 * Uses honest BSV-scale math (~$50/BSV = 100,000,000 sats) so everyday users
 * immediately feel whether an amount is sub-cent pocket change or dollars.
 */
export function formatFiatApprox(sats: number, usdPerBsv = DEFAULT_USD_PER_BSV): string {
  if (!Number.isFinite(sats) || sats === 0) return '$0'
  const abs = Math.abs(sats)
  const usd = (abs / 100_000_000) * usdPerBsv
  if (usd < 0.01) return '<1¢'
  if (usd < 1) return `~${Math.max(1, Math.round(usd * 100))}¢`
  if (usd < 100) return `~$${usd.toFixed(2)}`
  return `~$${Math.round(usd).toLocaleString('en-US')}`
}

export function formatSatsWithFiat(sats: number, showFiat: boolean, usdPerBsv = DEFAULT_USD_PER_BSV): string {
  const base = `${fmtSats(sats)} sats`
  if (!showFiat) return base
  return `${base} · ${formatFiatApprox(sats, usdPerBsv)}`
}

export function readShowFiatHints(): boolean {
  if (typeof window === 'undefined') return true
  try {
    const raw = window.localStorage.getItem(SHOW_FIAT_KEY)
    if (raw === '0') return false
    return true
  } catch {
    return true
  }
}

export function writeShowFiatHints(enabled: boolean): void {
  if (typeof window === 'undefined') return
  try {
    window.localStorage.setItem(SHOW_FIAT_KEY, enabled ? '1' : '0')
  } catch {}
}

/**
 * Parses an inline notebook hashtag such as `#incident-runbook` or `#security`
 * while explicitly ignoring numeric IDs like `Customer #4821` or `#12`.
 */
export function parseInlineNotebookTag(
  text: string,
  notebooks: NotebookLite[]
): InlineTagParseResult {
  const raw = text || ''
  // Match #tag where tag starts with a letter (so #4821 is never treated as a notebook tag)
  const re = /(?:^|\s)#([a-zA-Z][a-zA-Z0-9_-]{1,31})(?=$|\s|[.,;:!?])/g
  const matches = Array.from(raw.matchAll(re))
  if (matches.length === 0) {
    return { cleanedText: raw.trim(), matchedShard: null, newSlug: null }
  }

  const last = matches[matches.length - 1]
  const tagRaw = last[1]
  const tagSlug = normalizeSlug(tagRaw)

  let matchedShard: string | null = null
  for (const nb of notebooks) {
    const idNorm = normalizeSlug(nb.id)
    const nameNorm = normalizeSlug(nb.name)
    if (idNorm === tagSlug || nameNorm === tagSlug) {
      matchedShard = nb.id
      break
    }
  }
  if (!matchedShard) {
    for (const nb of notebooks) {
      const idNorm = normalizeSlug(nb.id)
      const nameNorm = normalizeSlug(nb.name)
      if (idNorm.includes(tagSlug) || nameNorm.includes(tagSlug)) {
        matchedShard = nb.id
        break
      }
    }
  }

  const cleanedText = raw
    .replace(last[0], last[0].startsWith(' ') ? ' ' : '')
    .replace(/\s{2,}/g, ' ')
    .trim()

  return {
    cleanedText: cleanedText || raw.trim(),
    matchedShard,
    newSlug: matchedShard ? null : tagSlug
  }
}

/**
 * Suggests the best-matching existing notebook for an in-progress note based
 * on keyword overlap with notebook names and existing notes inside each notebook.
 */
export function suggestNotebookForNote(
  text: string,
  currentShard: string,
  notebooks: NotebookLite[],
  feed: FeedLite[]
): NotebookSuggestion | null {
  const trimmed = (text || '').trim()
  if (trimmed.length < 10) return null

  const inline = parseInlineNotebookTag(trimmed, notebooks)
  if (inline.matchedShard && inline.matchedShard !== currentShard) {
    const nb = notebooks.find((n) => n.id === inline.matchedShard)
    if (nb) {
      return { shard: nb.id, name: nb.name, reason: `#${inline.matchedShard}` }
    }
  }

  const queryTokens = Array.from(new Set(tokenize(trimmed)))
  if (queryTokens.length === 0) return null

  let best: { nb: NotebookLite; score: number; hits: string[] } | null = null

  for (const nb of notebooks) {
    if (nb.id === 'default' || nb.id === currentShard) continue

    const nameTokens = new Set(tokenize(`${nb.id} ${nb.name}`))
    const bodyTokens = new Set<string>()
    for (const item of feed) {
      if (item.shard === nb.id) {
        for (const t of tokenize(item.text)) bodyTokens.add(t)
      }
    }

    let score = 0
    const hits: string[] = []
    for (const q of queryTokens) {
      if (nameTokens.has(q)) {
        score += 3
        hits.push(q)
      } else if (bodyTokens.has(q)) {
        score += 1.6
        hits.push(q)
      }
    }

    if (score >= 3 && (!best || score > best.score)) {
      best = { nb, score, hits: hits.slice(0, 2) }
    }
  }

  if (!best) return null
  return {
    shard: best.nb.id,
    name: best.nb.name,
    reason: best.hits.length > 0 ? `Matches ${best.hits.join(', ')}` : 'Similar notes'
  }
}
