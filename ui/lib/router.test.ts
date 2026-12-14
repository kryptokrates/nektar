import assert from 'node:assert/strict'
import { describe, it } from 'node:test'
import { buildLensHref, parseAppRoute } from './router.ts'

describe('Unified Nektar 5-tab router', () => {
  it('routes root and /lawbook to lawbook lens', () => {
    assert.deepEqual(parseAppRoute('/'), { kind: 'lawbook', shard: undefined })
    assert.deepEqual(parseAppRoute('/lawbook', '?ledger=governor'), { kind: 'lawbook', shard: 'governor' })
  })

  it('routes /adjudicate, /ledger, /verify, /brain, and /telemetry', () => {
    assert.deepEqual(parseAppRoute('/adjudicate', '?ledger=claims'), { kind: 'adjudicate', shard: 'claims' })
    assert.deepEqual(parseAppRoute('/ledger', '?ledger=claims'), { kind: 'ledger', shard: 'claims' })
    assert.deepEqual(parseAppRoute('/verify', '', '#nektarr1.abc123'), { kind: 'verify', token: 'nektarr1.abc123' })
    assert.deepEqual(parseAppRoute('/brain'), { kind: 'brain', sub: undefined })
    assert.deepEqual(parseAppRoute('/telemetry'), { kind: 'metrics' })
    assert.deepEqual(parseAppRoute('/metrics'), { kind: 'metrics' })
  })

  it('builds canonical lens URLs without Prometheus /metrics collision', () => {
    assert.equal(buildLensHref('lawbook', 'ops'), '/lawbook?ledger=ops')
    assert.equal(buildLensHref('adjudicate', 'ops'), '/adjudicate?ledger=ops')
    assert.equal(buildLensHref('ledger', 'ops'), '/ledger?ledger=ops')
    assert.equal(buildLensHref('verify'), '/verify')
    assert.equal(buildLensHref('brain'), '/brain')
    assert.equal(buildLensHref('metrics'), '/telemetry')
  })
})
