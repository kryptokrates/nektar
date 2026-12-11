import type { FeedFragment, VerifyReceiptPayload } from './types'
import { isInternalToolRecord } from './graph.ts'
import { prettyMemoryName } from './format.ts'

export type ClientNoteVisibility = {
  total: number
  readable: number
  hiddenOnlyMe: number
  skippedDrafts: number
  compact: string
  sentence: (clientLabel?: string) => string
}

export function summarizeClientNoteVisibility(
  feed: FeedFragment[] | undefined,
  clearanceLevel: number,
  allowUnanchored: boolean
): ClientNoteVisibility {
  const clean = (feed ?? []).filter((f) => !isInternalToolRecord(f))
  const total = clean.length
  let readable = 0
  let hiddenOnlyMe = 0
  let skippedDrafts = 0

  for (const f of clean) {
    const level = typeof f.level === 'number' ? f.level : 25
    if (level > clearanceLevel) {
      hiddenOnlyMe += 1
      continue
    }
    if (!allowUnanchored && !f.settled) {
      skippedDrafts += 1
      continue
    }
    readable += 1
  }

  const extras: string[] = []
  if (hiddenOnlyMe > 0) extras.push(`${hiddenOnlyMe} Only Me hidden`)
  if (skippedDrafts > 0) extras.push(`${skippedDrafts} ${skippedDrafts === 1 ? 'draft' : 'drafts'} waiting`)

  const compact =
    total === 0
      ? 'No notes yet'
      : readable === total
        ? `reads all ${total} ${total === 1 ? 'note' : 'notes'}`
        : `reads ${readable} of ${total} notes${extras.length ? ` · ${extras[0]}` : ''}`

  const sentence = (clientLabel?: string) => {
    const subj = clientLabel ? `${clientLabel} can read` : 'Can read'
    if (total === 0) return 'No saved notes yet'
    if (readable === total) {
      return `${subj} all ${total} ${total === 1 ? 'note' : 'notes'}`
    }
    const detail = extras.length > 0 ? ` · ${extras.join(' · ')}` : ''
    return `${subj} ${readable} of ${total} notes${detail}`
  }

  return { total, readable, hiddenOnlyMe, skippedDrafts, compact, sentence }
}

export function buildPlainVerdictSummary(data: VerifyReceiptPayload): string {
  const trust = data.trustReport
  const isBox = data.kind === 'box' || (data.receiptToken ?? '').startsWith('nektarx1.')
  if (isBox) {
    return data.verdict === 'green'
      ? 'Output matches the signed online tool execution.'
      : data.reason || 'Tool execution signature could not be verified.'
  }
  if (data.reason && /invalid receipt|encoding|malformed|decode/i.test(data.reason)) {
    return 'This proof code is incomplete or malformed.'
  }
  if (trust?.keyStatus === 'revoked') {
    return 'The key that signed this proof was revoked.'
  }
  if (trust?.clearanceSatisfied === false) {
    return 'This proof references a private note outside the allowed access level.'
  }
  if (data.verdict === 'red' || data.ok === false) {
    return 'The answer text was altered after locking, or its proof signature does not match.'
  }

  const sources = (data.sources ?? []).filter((s) => s.role !== 'output_rule')
  const count = sources.length
  const lockedCount = sources.filter((s) => Boolean(s.settled)).length
  const uniqueNotebooks = Array.from(new Set(sources.map((s) => prettyMemoryName(s.shard)).filter(Boolean)))
  const notebookTail =
    uniqueNotebooks.length === 1
      ? ` in ${uniqueNotebooks[0]}`
      : uniqueNotebooks.length === 2
        ? ` in ${uniqueNotebooks[0]} & ${uniqueNotebooks[1]}`
        : ''

  if (data.verdict === 'amber') {
    if (count > 0) {
      return `Matches ${count} local ${count === 1 ? 'note' : 'notes'}${notebookTail} · waiting to lock permanently.`
    }
    return 'Saved locally on this computer · waiting to lock permanently.'
  }

  if (count > 0) {
    const lockWord = lockedCount === count ? 'locked ' : ''
    return `Matches ${count} ${lockWord}${count === 1 ? 'note' : 'notes'}${notebookTail} · never altered.`
  }
  return 'Cryptographic proof verified · never altered.'
}
