import test from 'node:test'
import assert from 'node:assert/strict'
import {
  describeHubIncentive,
  extractHandleDomain,
  formatBfingerHandle,
  offerMatchesDomains,
  partitionOffersByPolicy,
  validateBfingerLocalPart
} from './storefront.ts'
import type { GovernanceGateDecision } from './governance'
import type { NetworkOffer } from './types'

function makeOffer(overrides: Partial<NetworkOffer>): NetworkOffer {
  const dom = overrides.domain ?? 'postgres'
  return {
    id: 'offer-1',
    title: 'Sample Pack',
    summary: 'Summary',
    domain: dom,
    domains: [dom],
    sellerHandle: 'alice@hub.nektar.run',
    sellerPub: '02aabbcc',
    hubUrl: 'https://hub.nektar.run',
    hubName: 'Nektar Public Hub',
    priceSats: 150,
    records: 4,
    sealed: true,
    updatedAt: 1700000000,
    deliveredText: 'Verified text',
    ...overrides
  }
}

function makeGate(decision: 'ALLOW' | 'DENY', reasons: string[] = []): GovernanceGateDecision {
  return {
    decision,
    spendPolicyOk: decision === 'ALLOW',
    policyDagOk: decision === 'ALLOW',
    jurisdictionOk: decision === 'ALLOW',
    combinedHash: 'dag:test',
    reasons,
    violatedRules: decision === 'ALLOW' ? [] : ['cap'],
    conflicts: []
  }
}

test('validateBfingerLocalPart accepts clean handles and rejects invalid input', () => {
  assert.deepEqual(validateBfingerLocalPart('nedzo'), { ok: true, value: 'nedzo' })
  assert.deepEqual(validateBfingerLocalPart(' @SRE_Guild.1 '), { ok: true, value: 'sre_guild.1' })
  assert.equal(validateBfingerLocalPart('').ok, false)
  assert.equal(validateBfingerLocalPart('a').ok, false)
  assert.equal(validateBfingerLocalPart('bad@domain.com').ok, false)
  assert.equal(validateBfingerLocalPart('-starts-dash').ok, false)
})

test('extractHandleDomain and formatBfingerHandle normalize hub URLs', () => {
  assert.equal(extractHandleDomain('https://eu-overlay.nektar.run/v1'), 'eu-overlay.nektar.run')
  assert.equal(extractHandleDomain(''), 'hub.nektar.run')
  assert.equal(formatBfingerHandle('Nedzo', 'https://hub.nektar.run/'), 'nedzo@hub.nektar.run')
})

test('describeHubIncentive differentiates TermsRoute and Sponsored hubs', () => {
  const terms = describeHubIncentive({
    feePreset: 'termsroute',
    relayFeeBps: 200,
    queryFeeSats: 2
  })
  assert.equal(terms.modelLabel, 'TermsRoute relay')
  assert.match(terms.feeDetail, /2% settlement relay/)
  assert.match(terms.feeDetail, /2 sat\/probe/)

  const free = describeHubIncentive({
    feePreset: 'free',
    relayFeeBps: 0,
    queryFeeSats: 0,
    sponsorBalanceSats: 148000
  })
  assert.equal(free.modelLabel, 'Sponsored public hub')
  assert.equal(free.feeDetail, '0% relay fee')
  assert.match(free.alignmentNote, /148,000/)
})

test('partitionOffersByPolicy separates matching vs blocked by cap, topic, and hub', () => {
  const o1 = makeOffer({ id: 'o1', domain: 'postgres', priceSats: 180, hubUrl: 'https://hub.nektar.run' })
  const o2 = makeOffer({ id: 'o2', domain: 'compliance', priceSats: 260, hubUrl: 'https://eu-overlay.nektar.run' })
  const o3 = makeOffer({ id: 'o3', domain: 'finance', priceSats: 90, hubUrl: 'https://hub.nektar.run' })

  const gates = new Map<string, GovernanceGateDecision>([
    ['o1', makeGate('ALLOW')],
    ['o2', makeGate('DENY', ['Price 260 sats exceeds per-deal cap 250 sats'])],
    ['o3', makeGate('ALLOW')]
  ])

  const res = partitionOffersByPolicy([o1, o2, o3], gates, {
    activeDomains: ['postgres', 'compliance'],
    hubUrl: 'all',
    search: '',
    requireAnchored: true
  })

  assert.deepEqual(
    res.matching.map((o) => o.id),
    ['o1']
  )
  assert.deepEqual(
    res.outsidePolicy.map((o) => o.id),
    ['o3', 'o2']
  )
  assert.equal(res.matchesOffer('o1'), true)
  assert.equal(res.matchesOffer('o2'), false)
  assert.equal(res.matchesOffer('o3'), false)
  assert.match((res.reasonsByOfferId.get('o3') ?? []).join(' '), /Topic "finance"/)

  // Filtering by hub narrows results accurately
  const euOnly = partitionOffersByPolicy([o1, o2, o3], gates, {
    activeDomains: ['postgres', 'compliance'],
    hubUrl: 'https://eu-overlay.nektar.run',
    search: ''
  })
  assert.deepEqual(
    euOnly.all.map((o) => o.id),
    ['o2']
  )
})

test('offerMatchesDomains allows everything when activeDomains is empty or wildcard', () => {
  const o = makeOffer({ domain: 'security', domains: ['security', 'sre'] })
  assert.equal(offerMatchesDomains(o, []), true)
  assert.equal(offerMatchesDomains(o, ['*']), true)
  assert.equal(offerMatchesDomains(o, ['sre']), true)
  assert.equal(offerMatchesDomains(o, ['compliance']), false)
})
