import assert from 'node:assert/strict'
import test from 'node:test'
import {
  buildLensHref,
  buildMemoryHref,
  parseAppRoute,
  parseWikiMemoryLinks,
  splitHighlightedSegments
} from './router.ts'

test('parseAppRoute parses /m/<shard>/<seq> including nested Spaces and citation query params', () => {
  const r1 = parseAppRoute('/m/refund-policy/3', '?receipt=nektarr1.abc123&cite=2&rev=6f73607', '')
  assert.deepEqual(r1, {
    kind: 'memory',
    shard: 'refund-policy',
    seq: 3,
    rev: '6f73607',
    receipt: 'nektarr1.abc123',
    cite: 2,
    quote: undefined,
    action: undefined,
    fromRev: undefined,
    toRev: undefined
  })

  const r2 = parseAppRoute('/m/project/apollo-api/14', '?action=diff&from=1&to=4', '')
  assert.equal(r2.kind, 'memory')
  if (r2.kind === 'memory') {
    assert.equal(r2.shard, 'project/apollo-api')
    assert.equal(r2.seq, 14)
    assert.equal(r2.action, 'diff')
    assert.equal(r2.fromRev, 1)
    assert.equal(r2.toRev, 4)
  }

  const r3 = parseAppRoute('/m/architecture', '', '')
  assert.equal(r3.kind, 'memory')
  if (r3.kind === 'memory') {
    assert.equal(r3.shard, 'architecture')
    assert.equal(r3.seq, undefined)
  }
})

test('parseAppRoute supports 3-tab routes (/ , /apps , /verify) plus /welcome and /market', () => {
  assert.deepEqual(parseAppRoute('/', '', ''), { kind: 'spaces' })
  assert.deepEqual(parseAppRoute('/apps', '', ''), { kind: 'apps' })
  assert.deepEqual(parseAppRoute('/welcome', '', ''), { kind: 'welcome' })
  assert.deepEqual(parseAppRoute('/', '', '#nektarr1.legacyToken999'), {
    kind: 'verify',
    token: 'nektarr1.legacyToken999'
  })
  assert.deepEqual(parseAppRoute('/verify/nektarr1.pathToken888', '', ''), {
    kind: 'verify',
    token: 'nektarr1.pathToken888'
  })
  assert.deepEqual(parseAppRoute('/market', '?shard=ops-playbook', ''), {
    kind: 'market',
    shard: 'ops-playbook'
  })
  assert.deepEqual(parseAppRoute('/telemetry', '', ''), { kind: 'metrics' })
  assert.equal(buildLensHref('apps'), '/apps')
  assert.equal(buildLensHref('metrics'), '/telemetry')
})

test('buildMemoryHref and buildLensHref round-trip cleanly', () => {
  const href = buildMemoryHref({
    origin: 'http://127.0.0.1:18420',
    shard: 'project/apollo-api',
    seq: 7,
    receipt: 'nektarr1.tok123',
    cite: 1
  })
  assert.equal(href, 'http://127.0.0.1:18420/m/project/apollo-api/7?receipt=nektarr1.tok123&cite=1')

  const u = new URL(href)
  const parsed = parseAppRoute(u.pathname, u.search, u.hash)
  assert.equal(parsed.kind, 'memory')
  if (parsed.kind === 'memory') {
    assert.equal(parsed.shard, 'project/apollo-api')
    assert.equal(parsed.seq, 7)
    assert.equal(parsed.receipt, 'nektarr1.tok123')
    assert.equal(parsed.cite, 1)
  }

  assert.equal(buildLensHref('spaces'), '/')
  assert.equal(buildLensHref('verify', { verifyToken: 'nektarr1.abc' }), '/verify/nektarr1.abc')
})

test('parseWikiMemoryLinks parses wiki syntax and inline /m/ paths safely', () => {
  const segs = parseWikiMemoryLinks(
    'See [[refund-policy#3]] or [[architecture|Arch Notes]] and http://127.0.0.1:18420/m/project/v1/2.'
  )
  assert.deepEqual(segs, [
    { kind: 'text', text: 'See ' },
    { kind: 'link', text: 'refund-policy#3', shard: 'refund-policy', seq: 3 },
    { kind: 'text', text: ' or ' },
    { kind: 'link', text: 'Arch Notes', shard: 'architecture', seq: undefined },
    { kind: 'text', text: ' and ' },
    { kind: 'link', text: 'project/v1#2', shard: 'project/v1', seq: 2 },
    { kind: 'text', text: '.' }
  ])
})

test('splitHighlightedSegments highlights cited quote case-insensitively without mutating prose', () => {
  const segs = splitHighlightedSegments('Enterprise accounts qualify for a 45-day full refund.', '45-DAY FULL REFUND')
  assert.deepEqual(segs, [
    { text: 'Enterprise accounts qualify for a ', highlight: false },
    { text: '45-day full refund', highlight: true },
    { text: '.', highlight: false }
  ])
})
