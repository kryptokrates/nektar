import test from 'node:test'
import assert from 'node:assert/strict'
import {
  formatFiatApprox,
  formatSatsWithFiat,
  parseInlineNotebookTag,
  suggestNotebookForNote
} from './friendlyUx.ts'

const NOTEBOOKS = [
  { id: 'default', name: 'default' },
  { id: 'incident-runbook', name: 'incident runbook' },
  { id: 'security-ops', name: 'security ops' },
  { id: 'refund-policy', name: 'refund policy' }
]

const FEED = [
  {
    shard: 'incident-runbook',
    text: 'EU-West Postgres failover checklist: drain PgBouncer for 15s and alert on WAL lag above 300s.'
  },
  {
    shard: 'security-ops',
    text: 'Rotate CLKA session keys every 30 days and revoke compromised epochs immediately.'
  },
  {
    shard: 'refund-policy',
    text: 'Customer #4821 approved for $500 refund under enterprise SLA policy v2.3.'
  }
]

test('formatFiatApprox produces honest, reassuring real-money hints across scales', () => {
  assert.equal(formatFiatApprox(0), '$0')
  assert.equal(formatFiatApprox(150), '<1¢')
  assert.equal(formatFiatApprox(250), '<1¢')
  assert.equal(formatFiatApprox(20_000), '~1¢')
  assert.equal(formatFiatApprox(500_000), '~25¢')
  assert.equal(formatFiatApprox(2_000_000), '~$1.00')
  assert.equal(formatSatsWithFiat(150, true), '150 sats · <1¢')
  assert.equal(formatSatsWithFiat(150, false), '150 sats')
})

test('parseInlineNotebookTag matches existing notebooks and ignores numeric ticket IDs', () => {
  const numOnly = parseInlineNotebookTag('Customer #4821 approved for refund', NOTEBOOKS)
  assert.equal(numOnly.matchedShard, null)
  assert.equal(numOnly.newSlug, null)
  assert.equal(numOnly.cleanedText, 'Customer #4821 approved for refund')

  const exact = parseInlineNotebookTag('Drain PgBouncer before promotion #incident-runbook', NOTEBOOKS)
  assert.equal(exact.matchedShard, 'incident-runbook')
  assert.equal(exact.cleanedText, 'Drain PgBouncer before promotion')

  const partial = parseInlineNotebookTag('Rotate API tokens monthly #security', NOTEBOOKS)
  assert.equal(partial.matchedShard, 'security-ops')
  assert.equal(partial.cleanedText, 'Rotate API tokens monthly')

  const fresh = parseInlineNotebookTag('Never deploy on Fridays #team-rules', NOTEBOOKS)
  assert.equal(fresh.matchedShard, null)
  assert.equal(fresh.newSlug, 'team-rules')
  assert.equal(fresh.cleanedText, 'Never deploy on Fridays')
})

test('suggestNotebookForNote recommends the best existing notebook only when confident and different', () => {
  const pgSuggest = suggestNotebookForNote(
    'Postgres replica failover requires checking WAL lag first',
    'default',
    NOTEBOOKS,
    FEED
  )
  assert.ok(pgSuggest)
  assert.equal(pgSuggest.shard, 'incident-runbook')

  // Should not suggest if user already selected that notebook
  const alreadySelected = suggestNotebookForNote(
    'Postgres replica failover requires checking WAL lag first',
    'incident-runbook',
    NOTEBOOKS,
    FEED
  )
  assert.equal(alreadySelected, null)

  // Short or unrelated notes should stay quiet
  assert.equal(suggestNotebookForNote('hi there', 'default', NOTEBOOKS, FEED), null)
  assert.equal(suggestNotebookForNote('Buy groceries after lunch today', 'default', NOTEBOOKS, FEED), null)
})
