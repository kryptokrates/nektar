import type { DockGrantView, FeedFragment, VerifyReceiptPayload } from './types'
import { isInternalToolRecord } from './graph.ts'
import { prettyMemoryName } from './format.ts'

export type ClientNoteVisibility = {
  total: number
  readable: number
  hiddenLocked: number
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
  let hiddenLocked = 0
  let skippedDrafts = 0

  for (const f of clean) {
    const level = typeof f.level === 'number' ? f.level : 25
    if (level > clearanceLevel) {
      hiddenLocked += 1
      continue
    }
    if (!allowUnanchored && !f.settled) {
      skippedDrafts += 1
      continue
    }
    readable += 1
  }

  const extras: string[] = []
  if (hiddenLocked > 0) extras.push(`${hiddenLocked} Locked withheld`)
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

  return { total, readable, hiddenLocked, skippedDrafts, compact, sentence }
}

export type AppPreviewSimulation = {
  visibleNotes: FeedFragment[]
  withheldLockedCount: number
  withheldSpaceCount: number
  paused: boolean
  banner: string
}

function grantAllowsSpaceRead(grant: DockGrantView | undefined, space: string): boolean {
  if (!grant) return true
  const rw = grant.allowRw ?? ['*']
  const ro = grant.allowRo ?? []
  const list = [...rw, ...ro]
  if (list.length === 0) return false
  for (const pat of list) {
    const p = pat.trim()
    if (p === '*') return true
    if (p.endsWith('/*') && space.startsWith(p.slice(0, -1))) return true
    if (p.toLowerCase() === space.toLowerCase()) return true
  }
  return false
}

/**
 * Zero-LLM "Preview as: [App]" simulator: evaluates a docked app's live DockGrant
 * (`paused`, `allowRw`/`allowRo`, `lockedActive`/`clearance`) against a list of Notes.
 */
export function simulateAppPreview(
  notes: FeedFragment[],
  appLabel: string,
  grant?: DockGrantView
): AppPreviewSimulation {
  if (grant?.paused) {
    return {
      visibleNotes: [],
      withheldLockedCount: 0,
      withheldSpaceCount: notes.length,
      paused: true,
      banner: `${appLabel} is paused · 0 notes visible`
    }
  }
  const clearance = grant?.lockedActive ? 80 : (grant?.clearance ?? 25)
  const visibleNotes: FeedFragment[] = []
  let withheldLockedCount = 0
  let withheldSpaceCount = 0

  let withheldPausedCount = 0

  for (const n of notes) {
    if (n.paused) {
      withheldPausedCount += 1
      continue
    }
    if (!grantAllowsSpaceRead(grant, n.shard)) {
      withheldSpaceCount += 1
      continue
    }
    const lvl = typeof n.level === 'number' ? n.level : 25
    if (lvl > clearance) {
      withheldLockedCount += 1
      continue
    }
    visibleNotes.push(n)
  }

  const parts: string[] = [`${appLabel} sees ${visibleNotes.length} ${visibleNotes.length === 1 ? 'note' : 'notes'}`]
  if (withheldLockedCount > 0) {
    parts.push(`${withheldLockedCount} Locked ${withheldLockedCount === 1 ? 'note' : 'notes'} withheld from ${appLabel}`)
  }
  if (withheldPausedCount > 0) {
    parts.push(`${withheldPausedCount} paused`)
  }
  if (withheldSpaceCount > 0) {
    parts.push(`${withheldSpaceCount} outside allowed Spaces`)
  }
  return {
    visibleNotes,
    withheldLockedCount,
    withheldSpaceCount,
    paused: false,
    banner: parts.join(' · ')
  }
}

export function buildPlainVerdictSummary(data: VerifyReceiptPayload): string {
  const trust = data.trustReport
  if (data.reason && /invalid receipt|encoding|malformed|decode/i.test(data.reason)) {
    return 'This proof code is incomplete or malformed.'
  }
  if (trust?.keyStatus === 'revoked') {
    return 'The key that signed this proof was revoked.'
  }
  if (trust?.clearanceSatisfied === false) {
    return 'This proof references a Locked note outside the allowed access level.'
  }
  if (data.verdict === 'red' || data.ok === false) {
    return 'The answer text was altered after notarization, or its proof signature does not match.'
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
      return `Matches ${count} local ${count === 1 ? 'note' : 'notes'}${notebookTail} · waiting for automatic notarization.`
    }
    return 'Saved locally on this computer · waiting for automatic notarization.'
  }

  if (count > 0) {
    const lockWord = lockedCount === count ? 'notarized ' : ''
    return `Matches ${count} ${lockWord}${count === 1 ? 'note' : 'notes'}${notebookTail} · never altered.`
  }
  return 'Cryptographic proof verified · never altered.'
}
