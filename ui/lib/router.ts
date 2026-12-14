import type { StageLens } from './types.ts'

export type AppRoute =
  | { kind: 'lawbook'; shard?: string }
  | { kind: 'adjudicate'; shard?: string }
  | { kind: 'ledger'; shard?: string }
  | { kind: 'verify'; token?: string }
  | { kind: 'brain'; sub?: string }
  | { kind: 'metrics' }

function decodeSegment(seg: string): string {
  try {
    return decodeURIComponent(seg)
  } catch {
    return seg
  }
}

/**
 * Parses browser location (`pathname`, `search`, `hash`) into a typed Nektar v0.6.0 unified route
 * across the 5-tab control plane (`Rules · Check · History · Verify · Brain`) plus `/telemetry`.
 */
export function parseAppRoute(pathname: string, search = '', hash = ''): AppRoute {
  const cleanHash = decodeSegment((hash || '').replace(/^#/, '').trim())
  if (cleanHash.startsWith('nektarr1.')) {
    return { kind: 'verify', token: cleanHash }
  }

  const p = (pathname || '/').replace(/\/+$/, '') || '/'
  const qs = new URLSearchParams(search || '')
  const shard = (qs.get('ledger') || qs.get('shard') || '').trim() || undefined

  if (p === '/adjudicate') return { kind: 'adjudicate', shard }
  if (p === '/ledger') return { kind: 'ledger', shard }
  if (p === '/telemetry' || p === '/metrics') return { kind: 'metrics' }
  if (p === '/brain' || p.startsWith('/brain/')) {
    const sub = p.startsWith('/brain/') ? decodeSegment(p.slice('/brain/'.length)) : undefined
    return { kind: 'brain', sub }
  }
  if (p === '/verify' || p.startsWith('/verify/')) {
    const rest = p.startsWith('/verify/') ? decodeSegment(p.slice('/verify/'.length)) : ''
    const token = rest.startsWith('nektarr1.') ? rest : (qs.get('token') || '').trim() || undefined
    return { kind: 'verify', token }
  }
  return { kind: 'lawbook', shard }
}

export function buildLensHref(lens: StageLens, shard?: string): string {
  const q = shard ? `?ledger=${encodeURIComponent(shard)}` : ''
  switch (lens) {
    case 'lawbook':
      return `/lawbook${q}`
    case 'adjudicate':
      return `/adjudicate${q}`
    case 'ledger':
      return `/ledger${q}`
    case 'verify':
      return '/verify'
    case 'brain':
      return '/brain'
    case 'metrics':
      return '/telemetry'
  }
}
