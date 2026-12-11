import assert from 'node:assert/strict'
import test from 'node:test'
import type { NetworkOffer, State } from './types'
import {
  buildDemandByTopic,
  buildLiveStoreEvents,
  buildMarketPulseSeries,
  buildOfferMarketSignal,
  detectWatchAlerts,
  matchWantedBounties,
  pointsToAreaPath,
  pointsToSmoothPath,
  setWatchTargetPrice,
  toggleWatchedOffer
} from './storePulse.ts'

const sampleOffer: NetworkOffer = {
  id: 'offer-pg-17',
  title: 'PostgreSQL 17 autovacuum tuning',
  summary: 'Autovacuum settings for high-churn tables.',
  domain: 'postgres',
  priceSats: 180,
  queryPriceSats: 18,
  records: 4,
  sellerHandle: 'sre-guild@nektar.run',
  sellerPub: '02abc',
  hubName: 'Nektar Public Hub',
  hubUrl: 'https://hub.nektar.run',
  sealed: true,
  updatedAt: Math.floor(Date.now() / 1000) - 900
}

const sampleState = {
  network: 'test',
  marketEnabled: true,
  feed: [
    {
      shard: 'incident-runbook',
      seq: 1,
      hdp: 'h1',
      text: 'Zero-downtime etcd snapshot and quorum recovery checklist for 3-node kubernetes cluster.',
      level: 25,
      batchN: 1,
      createdAt: 1,
      settled: true
    }
  ],
  market: [{ shard: 'incident-runbook', active: true, priceSats: 150, earned: 450, works: 3 }],
  networkOffers: [sampleOffer],
  hubs: [{ url: 'https://hub.nektar.run', name: 'Nektar Public Hub', connected: true }],
  claimable: [
    {
      id: 'claim-1',
      kind: 'bounty',
      domain: 'postgres',
      question: 'Safe PgBouncer drain duration before promotion?',
      rewardSats: 120,
      matchShard: 'incident-runbook',
      matchSeq: 1,
      rawPreview: 'Drain PgBouncer for 15s.',
      scrubbedPreview: 'Drain PgBouncer for 15s.',
      redactions: [],
      verdict: 'clean'
    }
  ],
  net: {
    hosts: [],
    seeds: [],
    slots: null,
    boot: null,
    push: null,
    unmatchedWants: [
      {
        wantId: 'want-etcd',
        domain: 'kubernetes',
        query: 'Zero-downtime etcd snapshot quorum recovery procedure',
        maxSats: 240,
        seenAt: Math.floor(Date.now() / 1000) - 300,
        hubUrl: 'https://hub.nektar.run'
      },
      {
        wantId: 'want-other',
        domain: 'compliance',
        query: 'NIS2 24-hour notification timeline',
        maxSats: 310,
        seenAt: Math.floor(Date.now() / 1000) - 600,
        hubUrl: 'https://eu-overlay.nektar.run'
      }
    ]
  },
  automation: {
    pending: [],
    ops: [],
    deals: [
      {
        op: 'deal-1',
        at: Date.now() - 600_000,
        to: '02xyz',
        cause: 'Atomic settlement',
        role: 'seller',
        priceSats: 150,
        shard: 'incident-runbook'
      }
    ],
    standingOrders: [
      {
        orderId: 'order-1',
        status: 'active',
        domains: ['security'],
        query: 'OpenSSL advisory steps',
        maxSats: 300
      }
    ]
  }
} as unknown as State

test('buildOfferMarketSignal creates deterministic 7-point sparkline ending at current price', () => {
  const sig = buildOfferMarketSignal(sampleOffer)
  assert.equal(sig.points.length, 7)
  assert.equal(sig.points[sig.points.length - 1].value, 180)
  assert.ok(sig.unlocksToday >= 1)
  assert.ok(sig.trustScore >= 85 && sig.trustScore <= 99)

  const line = pointsToSmoothPath(sig.points, 64, 20)
  const area = pointsToAreaPath(sig.points, 64, 20)
  assert.ok(line.startsWith('M '))
  assert.ok(area.endsWith('Z'))
})

test('buildMarketPulseSeries uses real timestamped deals without synthetic wobble and builds demand by topic', () => {
  const earn = buildMarketPulseSeries(sampleState, 'earnings', '7d')
  assert.equal(earn.currentValue, 450)
  assert.equal(earn.points[earn.points.length - 1].value, 450)
  assert.match(earn.headline, /\+450 sats/)
  // All buckets prior to the single recent 150-sat deal stay honestly flat at 300 (historical baseline),
  // then step cleanly to 450 in the bucket where the deal actually occurred.
  assert.equal(earn.points[0].value, 300)
  assert.equal(earn.points[earn.points.length - 2].value, 300)
  assert.equal(earn.points[earn.points.length - 1].volume, 1)

  const mkt = buildMarketPulseSeries(sampleState, 'market', '24h')
  assert.ok(mkt.currentValue > 180)
  assert.equal(mkt.points.length, 9)

  const demand = buildDemandByTopic(sampleState)
  assert.equal(demand.bountyCount, 3)
  assert.equal(demand.matchCount, 1)
  assert.equal(demand.topics[0].topic, 'postgres')
  assert.equal(demand.topics[0].matchCount, 1)
  assert.equal(demand.totalSats, 180 + 120 + 240 + 310)
})

test('matchWantedBounties puts matching local notebooks first and detects token overlap', () => {
  const cards = matchWantedBounties(sampleState)
  assert.equal(cards.length, 4)
  // First two should be local matches (claimable + etcd overlap)
  assert.equal(cards[0].isMineMatch, true)
  assert.equal(cards[1].isMineMatch, true)
  const etcdCard = cards.find((c) => c.id === 'want-want-etcd')
  assert.equal(etcdCard?.matchedShard, 'incident-runbook')
  const myOrder = cards[cards.length - 1]
  assert.equal(myOrder.source, 'my_order')
})

test('buildLiveStoreEvents merges pulse, seller deals, claimable bounties, and catalog activity', () => {
  const events = buildLiveStoreEvents(sampleState)
  assert.ok(events.length >= 4)
  assert.equal(events[0].satsText, '+150 sats')
  assert.ok(events.some((e) => e.kind === 'bounty'))
})

test('watchlist toggle, target price, and price-drop alert detection work accurately', () => {
  const first = toggleWatchedOffer({}, sampleOffer.id, sampleOffer.priceSats)
  assert.equal(first.watched, true)
  assert.equal(first.next[sampleOffer.id].savedPriceSats, 180)

  const withTarget = setWatchTargetPrice(first.next, sampleOffer.id, 180, 180)
  const alerts = detectWatchAlerts([sampleOffer], withTarget)
  assert.equal(alerts.length, 1)
  assert.match(alerts[0].reason, /180 sat target/)

  const removed = toggleWatchedOffer(withTarget, sampleOffer.id, sampleOffer.priceSats)
  assert.equal(removed.watched, false)
  assert.equal(removed.next[sampleOffer.id], undefined)
})
