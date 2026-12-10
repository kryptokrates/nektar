import { fmtSats } from './format.ts'

export const HONESTY_NOTICE =
  'This proves the note was saved before this date and never edited. It does not prove the writer told the truth, or verify which AI model ran internally.'

export const SATS_TOOLTIP = '1 sat = a tiny fraction of a cent'

export function fmtSatsLabel(n: number): string {
  return `${fmtSats(n)} sats`
}

export function fmtSignedSatsLabel(n: number): string {
  const sign = n < 0 ? '-' : '+'
  return `${sign}${fmtSats(Math.abs(n))} sats`
}

const DEVELOPER_MODE_KEY = 'nektar.developerMode'

export function readDeveloperMode(): boolean {
  if (typeof window === 'undefined') return false
  try {
    return window.localStorage.getItem(DEVELOPER_MODE_KEY) === '1'
  } catch {
    return false
  }
}

export function writeDeveloperMode(enabled: boolean): void {
  if (typeof window === 'undefined') return
  try {
    window.localStorage.setItem(DEVELOPER_MODE_KEY, enabled ? '1' : '0')
  } catch {}
}

export function humanExecutionMode(mode?: string): string {
  const clean = (mode ?? '').trim().toLowerCase()
  if (clean === 'tee-only' || clean === 'tee' || clean === 'both') {
    return 'Runs in secure enclave'
  }
  return 'Runs safely online'
}

export function formatHumanTimestamp(unixSec?: number | null): string {
  if (!unixSec || !Number.isFinite(unixSec) || unixSec <= 0) return ''
  const ms = unixSec > 1e11 ? unixSec : unixSec * 1000
  const d = new Date(ms)
  if (Number.isNaN(d.getTime())) return ''
  const datePart = d.toLocaleDateString('en-US', {
    month: 'short',
    day: 'numeric',
    year: 'numeric'
  })
  const timePart = d.toLocaleTimeString('en-US', {
    hour: '2-digit',
    minute: '2-digit',
    hour12: false
  })
  return `${datePart} · ${timePart}`
}
