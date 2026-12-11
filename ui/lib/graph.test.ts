import test from 'node:test'
import assert from 'node:assert/strict'
import { buildNotebooks, deduplicateFacts, describeFact } from './graph.ts'
import type { FeedFragment, State } from './types.ts'

function mkFrag(overrides: Partial<FeedFragment>): FeedFragment {
  return {
    shard: 'fitness',
    seq: 1,
    text: 'Benchpress is best for chest',
    hdp: 'h1',
    commitHash: 'c1',
    createdAt: 1700000000,
    settled: true,
    ...overrides
  }
}

test('deduplicateFacts preserves distinct encrypted placeholder notes instead of collapsing them to one row', () => {
  const list = [
    mkFrag({ seq: 12, encrypted: true, text: '[encrypted · clka · L0 · epoch 1]' }),
    mkFrag({ seq: 11, encrypted: true, text: '[encrypted · clka · L0 · epoch 1]' }),
    mkFrag({ seq: 10, encrypted: true, text: '[encrypted · clka · L0 · epoch 1]' })
  ]
  const grouped = deduplicateFacts(list)
  assert.equal(grouped.length, 3)
  assert.deepEqual(
    grouped.map((g) => g.fact.seq),
    [12, 11, 10]
  )
  assert.equal(describeFact(list[0]).title, 'Private memory #12 in fitness')
  assert.equal(describeFact(list[0]).placeholder, true)
})

test('deduplicateFacts still groups identical visible plaintext notes with accurate count', () => {
  const list = [
    mkFrag({ seq: 5, text: 'Postgres runs version 16' }),
    mkFrag({ seq: 4, text: 'Postgres runs version 16' }),
    mkFrag({ seq: 3, text: 'Redis runs version 7' })
  ]
  const grouped = deduplicateFacts(list)
  assert.equal(grouped.length, 2)
  assert.equal(grouped[0].count, 2)
  assert.equal(grouped[1].count, 1)
})

test('buildNotebooks uses fragmentCount instead of commitCount and omits empty repos', () => {
  const state = {
    repos: [
      { repo: 'market-ops', fragmentCount: 56, commitCount: 60, anchorCount: 9, updatedAt: 200 },
      { repo: 'empty-repo', fragmentCount: 0, commitCount: 1, anchorCount: 0, updatedAt: 300 },
      { repo: 'fitness', fragmentCount: 12, commitCount: 12, anchorCount: 2, updatedAt: 100 }
    ],
    feed: [],
    market: []
  } as unknown as State

  const nbs = buildNotebooks(state)
  assert.deepEqual(
    nbs.map((n) => ({ id: n.id, count: n.count })),
    [
      { id: 'market-ops', count: 56 },
      { id: 'fitness', count: 12 }
    ]
  )
})
