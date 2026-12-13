import assert from 'node:assert/strict'
import test from 'node:test'
import type { FeedFragment, VerifyReceiptPayload } from './types'
import { buildPlainVerdictSummary, simulateAppPreview, summarizeClientNoteVisibility } from './visibility.ts'

const sampleFeed: FeedFragment[] = [
  { shard: 'refund-policy', seq: 1, hdp: 'h1', text: 'Refund $500.', level: 25, batchN: 1, createdAt: 1, settled: true },
  { shard: 'incident-runbook', seq: 1, hdp: 'h2', text: 'Drain PgBouncer.', level: 25, batchN: 1, createdAt: 2, settled: true },
  { shard: 'security-ops', seq: 1, hdp: 'h3', text: 'Locked secret.', level: 80, batchN: 1, createdAt: 3, settled: true },
  { shard: 'architecture-notes', seq: 1, hdp: 'h4', text: 'Draft note.', level: 25, batchN: 0, createdAt: 4, settled: false }
]

test('summarizeClientNoteVisibility counts readable, Locked withheld, and waiting drafts accurately', () => {
  const std = summarizeClientNoteVisibility(sampleFeed, 25, false)
  assert.equal(std.total, 4)
  assert.equal(std.readable, 2)
  assert.equal(std.hiddenLocked, 1)
  assert.equal(std.skippedDrafts, 1)
  assert.match(std.sentence('Claude Code'), /Claude Code can read 2 of 4 notes · 1 Locked withheld · 1 draft waiting/)
  assert.equal(std.compact, 'reads 2 of 4 notes · 1 Locked withheld')

  const unlockedWithDrafts = summarizeClientNoteVisibility(sampleFeed, 80, true)
  assert.equal(unlockedWithDrafts.readable, 4)
  assert.equal(unlockedWithDrafts.hiddenLocked, 0)
  assert.equal(unlockedWithDrafts.sentence('Cursor'), 'Cursor can read all 4 notes')
})

test('simulateAppPreview simulates per-app DockGrant and Locked withholding with zero LLM calls', () => {
  const sim = simulateAppPreview(sampleFeed, 'Cursor', {
    clientId: 'cursor',
    allowRw: ['*'],
    clearance: 25,
    lockedActive: false,
    hooksWiredActive: true,
    paused: false
  })
  assert.equal(sim.visibleNotes.length, 3)
  assert.equal(sim.withheldLockedCount, 1)
  assert.match(sim.banner, /1 Locked note withheld from Cursor/)

  const paused = simulateAppPreview(sampleFeed, 'Claude Desktop', {
    clientId: 'claude-desktop',
    allowRw: ['*'],
    clearance: 25,
    lockedActive: false,
    hooksWiredActive: false,
    paused: true
  })
  assert.equal(paused.visibleNotes.length, 0)
  assert.equal(paused.paused, true)
  assert.match(paused.banner, /paused/)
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
  assert.equal(buildPlainVerdictSummary(green), 'Matches 2 notarized notes in incident runbook · never altered.')

  const amber: VerifyReceiptPayload = {
    ok: true,
    verdict: 'amber',
    sources: [{ index: 1, shard: 'architecture-notes', seq: 1, settled: false }]
  }
  assert.match(buildPlainVerdictSummary(amber), /waiting for automatic notarization/i)

  const tampered: VerifyReceiptPayload = {
    ok: false,
    verdict: 'red',
    reason: 'Hash mismatch'
  }
  assert.match(buildPlainVerdictSummary(tampered), /altered after notarization/i)
})
