import assert from 'node:assert/strict'
import test from 'node:test'
import type { FeedFragment, VerifyReceiptPayload } from './types'
import { buildPlainVerdictSummary, summarizeClientNoteVisibility } from './visibility.ts'

const sampleFeed: FeedFragment[] = [
  { shard: 'refund-policy', seq: 1, hdp: 'h1', text: 'Refund $500.', level: 25, batchN: 1, createdAt: 1, settled: true },
  { shard: 'incident-runbook', seq: 1, hdp: 'h2', text: 'Drain PgBouncer.', level: 25, batchN: 1, createdAt: 2, settled: true },
  { shard: 'security-ops', seq: 1, hdp: 'h3', text: 'Only Me secret.', level: 80, batchN: 1, createdAt: 3, settled: true },
  { shard: 'architecture-notes', seq: 1, hdp: 'h4', text: 'Draft note.', level: 25, batchN: 0, createdAt: 4, settled: false }
]

test('summarizeClientNoteVisibility counts readable, Only Me hidden, and waiting drafts accurately', () => {
  const std = summarizeClientNoteVisibility(sampleFeed, 25, false)
  assert.equal(std.total, 4)
  assert.equal(std.readable, 2)
  assert.equal(std.hiddenOnlyMe, 1)
  assert.equal(std.skippedDrafts, 1)
  assert.match(std.sentence('Claude Code'), /Claude Code can read 2 of 4 notes · 1 Only Me hidden · 1 draft waiting/)
  assert.equal(std.compact, 'reads 2 of 4 notes · 1 Only Me hidden')

  const vaultWithDrafts = summarizeClientNoteVisibility(sampleFeed, 80, true)
  assert.equal(vaultWithDrafts.readable, 4)
  assert.equal(vaultWithDrafts.hiddenOnlyMe, 0)
  assert.equal(vaultWithDrafts.sentence('Cursor'), 'Cursor can read all 4 notes')
})

test('buildPlainVerdictSummary produces 1-second plain-English verdict lines', () => {
  const green: VerifyReceiptPayload = {
    ok: true,
    verdict: 'green',
    sources: [
      { index: 1, shard: 'incident-runbook', seq: 1, settled: true },
      { index: 2, shard: 'incident-runbook', seq: 2, settled: true }
    ]
  }
  assert.equal(buildPlainVerdictSummary(green), 'Matches 2 locked notes in incident runbook · never altered.')

  const amber: VerifyReceiptPayload = {
    ok: true,
    verdict: 'amber',
    sources: [{ index: 1, shard: 'architecture-notes', seq: 1, settled: false }]
  }
  assert.match(buildPlainVerdictSummary(amber), /waiting to lock permanently/i)

  const tampered: VerifyReceiptPayload = {
    ok: false,
    verdict: 'red',
    reason: 'Hash mismatch'
  }
  assert.match(buildPlainVerdictSummary(tampered), /altered after locking/i)
})
