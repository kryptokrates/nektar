export function fmtSats(n: number): string {
  return Math.round(n).toLocaleString('en-US')
}

export function fmtCompactSats(n: number): string {
  const sign = n < 0 ? '-' : ''
  const abs = Math.abs(n)
  if (abs < 10_000) return `${sign}${Math.round(abs).toLocaleString('en-US')}`
  if (abs < 1_000_000) return `${sign}${(abs / 1_000).toFixed(abs >= 100_000 ? 0 : 1)}K`
  if (abs < 1_000_000_000) return `${sign}${(abs / 1_000_000).toFixed(abs >= 100_000_000 ? 0 : 1)}M`
  return `${sign}${(abs / 1_000_000_000).toFixed(1)}B`
}

export function fmtBytes(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / (1024 * 1024)).toFixed(2)} MB`
}

export function shortHost(u: string): string {
  return u.replace(/^https?:\/\//, '').replace(/\/.*$/, '')
}

export function shortHash(h: string, head = 10, tail = 6): string {
  if (!h || h.length <= head + tail + 1) return h
  return `${h.slice(0, head)}…${h.slice(-tail)}`
}

export function prettyMemoryName(name: string): string {
  if (!name) return 'Untitled'
  return name
    .replace(/^code-/, '')
    .replace(/^capsules\//, '')
    .replace(/^imported\//, '')
    .replace(/[-_]+/g, ' ')
    .trim()
}

function agoSec(sec: number): string {
  if (sec < 60) return `${Math.max(0, Math.floor(sec))}s`
  const m = Math.floor(sec / 60)
  if (m < 60) return `${m}m`
  const h = Math.floor(m / 60)
  if (h < 24) return `${h}h`
  return `${Math.floor(h / 24)}d`
}

function agoMs(ms: number | null | undefined): string {
  if (!ms) return ''
  const sec = Math.max(0, Math.floor((Date.now() - ms) / 1000))
  return agoSec(sec)
}

export function agoUnix(unixSec: number | null | undefined): string {
  if (!unixSec) return ''
  return agoMs(unixSec > 1e11 ? unixSec : unixSec * 1000)
}
