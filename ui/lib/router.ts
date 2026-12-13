import type { MemoryDeepLinkAction, StageLens } from './types.ts'

export type AppRoute =
  | {
      kind: 'memory'
      shard: string
      seq?: number
      rev?: string
      receipt?: string
      cite?: number
      quote?: string
      action?: MemoryDeepLinkAction
      fromRev?: number
      toRev?: number
    }
  | { kind: 'apps' }
  | { kind: 'verify'; token?: string }
  | { kind: 'market'; shard?: string }
  | { kind: 'metrics' }
  | { kind: 'spaces' }
  | { kind: 'welcome' }

export type MemoryHrefOptions = {
  origin?: string
  shard: string
  seq?: number
  rev?: string
  receipt?: string
  cite?: number
  quote?: string
  action?: MemoryDeepLinkAction
  fromRev?: number
  toRev?: number
}

export type MemoryTextSegment =
  | { kind: 'text'; text: string }
  | { kind: 'link'; text: string; shard: string; seq?: number }

const VALID_ACTIONS = new Set<MemoryDeepLinkAction>(['edit', 'diff'])

function decodeSegment(seg: string): string {
  try {
    return decodeURIComponent(seg)
  } catch {
    return seg
  }
}

function escapeShardPath(shard: string): string {
  return shard
    .trim()
    .replace(/^\/+|\/+$/g, '')
    .split('/')
    .filter(Boolean)
    .map((s) => encodeURIComponent(s))
    .join('/')
}

function parsePositiveInt(raw: string | null): number | undefined {
  if (!raw) return undefined
  if (!/^\d+$/.test(raw.trim())) return undefined
  const n = Number.parseInt(raw.trim(), 10)
  return Number.isSafeInteger(n) && n > 0 ? n : undefined
}

/**
 * Parses browser location (`pathname`, `search`, `hash`) into a typed Nektar SPA route
 * across the 3-tab control plane (`Spaces · Apps · Verify`) plus `/welcome` and opt-in `/market`.
 */
export function parseAppRoute(pathname: string, search = '', hash = ''): AppRoute {
  const cleanHash = decodeSegment((hash || '').replace(/^#/, '').trim())
  if (cleanHash.startsWith('nektarr1.')) {
    return { kind: 'verify', token: cleanHash }
  }

  const p = (pathname || '/').replace(/\/+$/, '') || '/'
  const qs = new URLSearchParams(search || '')

  if (p === '/welcome') {
    return { kind: 'welcome' }
  }

  if (p === '/apps') {
    return { kind: 'apps' }
  }

  if (p === '/m' || p.startsWith('/m/')) {
    const rest = p.slice(2).replace(/^\/+/, '')
    const parts = rest ? rest.split('/').filter(Boolean).map(decodeSegment) : []
    if (parts.length === 0) return { kind: 'spaces' }

    let shard = ''
    let seq: number | undefined
    const last = parts[parts.length - 1]
    if (parts.length >= 2 && /^\d+$/.test(last)) {
      const parsed = Number.parseInt(last, 10)
      if (Number.isSafeInteger(parsed) && parsed > 0) {
        seq = parsed
        shard = parts.slice(0, -1).join('/')
      }
    }
    if (!shard) {
      shard = parts.join('/')
    }

    const rawAction = (qs.get('action') || '').trim().toLowerCase() as MemoryDeepLinkAction
    const action = VALID_ACTIONS.has(rawAction) ? rawAction : undefined
    const receipt = (qs.get('receipt') || '').trim() || undefined
    const rev = (qs.get('rev') || '').trim() || undefined
    const quote = (qs.get('quote') || '').trim() || undefined
    const cite = parsePositiveInt(qs.get('cite'))
    const fromRev = parsePositiveInt(qs.get('from'))
    const toRev = parsePositiveInt(qs.get('to'))

    return {
      kind: 'memory',
      shard,
      seq,
      rev,
      receipt,
      cite,
      quote,
      action,
      fromRev,
      toRev
    }
  }

  if (p === '/verify' || p.startsWith('/verify/')) {
    const tok = decodeSegment(p.slice('/verify'.length).replace(/^\/+/, '').trim())
    return { kind: 'verify', token: tok || undefined }
  }

  if (p === '/market') {
    const shard = (qs.get('shard') || '').trim() || undefined
    return { kind: 'market', shard }
  }

  if (p === '/telemetry') {
    return { kind: 'metrics' }
  }

  return { kind: 'spaces' }
}

export function buildMemoryHref(opts: MemoryHrefOptions): string {
  const escShard = escapeShardPath(opts.shard)
  if (!escShard) return '/'
  const prefix = (opts.origin || '').trim().replace(/\/+$/, '')
  let path = `${prefix}/m/${escShard}`
  if (opts.seq && opts.seq > 0) {
    path += `/${opts.seq}`
  }
  const qs = new URLSearchParams()
  if (opts.receipt) qs.set('receipt', opts.receipt)
  if (opts.cite && opts.cite > 0) qs.set('cite', String(opts.cite))
  if (opts.rev) qs.set('rev', opts.rev)
  if (opts.quote) qs.set('quote', opts.quote)
  if (opts.action) qs.set('action', opts.action)
  if (opts.fromRev && opts.fromRev > 0) qs.set('from', String(opts.fromRev))
  if (opts.toRev && opts.toRev > 0) qs.set('to', String(opts.toRev))
  const q = qs.toString()
  return q ? `${path}?${q}` : path
}

export function buildLensHref(lens: StageLens, extra?: { verifyToken?: string }): string {
  if (lens === 'apps') return '/apps'
  if (lens === 'verify') {
    return extra?.verifyToken ? `/verify/${encodeURIComponent(extra.verifyToken)}` : '/verify'
  }
  if (lens === 'market') return '/market'
  if (lens === 'metrics') return '/telemetry'
  return '/'
}

const WIKI_AND_LINK_RE =
  /\[\[([a-zA-Z0-9._/-]+)(?:#(\d+))?(?:\|([^\]]+))?\]\]|(?:https?:\/\/(?:127\.0\.0\.1|localhost)(?::\d+)?)?(\/m\/([a-zA-Z0-9._/%-]+?)(?:\/(\d+))?)(?=[)\s.,;!?]|$)/g

export function parseWikiMemoryLinks(text: string): MemoryTextSegment[] {
  if (!text) return []
  const out: MemoryTextSegment[] = []
  let lastIdx = 0
  WIKI_AND_LINK_RE.lastIndex = 0
  let m: RegExpExecArray | null
  while ((m = WIKI_AND_LINK_RE.exec(text)) !== null) {
    if (m.index > lastIdx) {
      out.push({ kind: 'text', text: text.slice(lastIdx, m.index) })
    }
    if (m[1]) {
      const shard = m[1].trim()
      const seq = m[2] ? parsePositiveInt(m[2]) : undefined
      const label = (m[3] || (seq ? `${shard}#${seq}` : shard)).trim()
      out.push({ kind: 'link', text: label, shard, seq })
    } else if (m[5]) {
      const rawShard = m[5].split('/').map(decodeSegment).join('/')
      const seq = m[6] ? parsePositiveInt(m[6]) : undefined
      out.push({
        kind: 'link',
        text: seq ? `${rawShard}#${seq}` : rawShard,
        shard: rawShard,
        seq
      })
    }
    lastIdx = m.index + m[0].length
  }
  if (lastIdx < text.length) {
    out.push({ kind: 'text', text: text.slice(lastIdx) })
  }
  return out
}

export function splitHighlightedSegments(
  text: string,
  quote?: string
): Array<{ text: string; highlight: boolean }> {
  if (!text) return []
  const q = (quote || '').trim()
  if (!q || q.length < 2) return [{ text, highlight: false }]
  const idx = text.toLowerCase().indexOf(q.toLowerCase())
  if (idx < 0) return [{ text, highlight: false }]
  const out: Array<{ text: string; highlight: boolean }> = []
  if (idx > 0) out.push({ text: text.slice(0, idx), highlight: false })
  out.push({ text: text.slice(idx, idx + q.length), highlight: true })
  if (idx + q.length < text.length) out.push({ text: text.slice(idx + q.length), highlight: false })
  return out
}
