import { assertLawBookFacts, commitLawBookRules } from './judgeApi.ts'

export interface StarterTemplateSpec {
  id: 'spending_guard' | 'approval_checklist' | 'verified_facts'
  title: string
  description: string
  sampleCheckLabel: string
  icon: 'shield' | 'check' | 'book'
  seed: (shard: string) => Promise<void>
}

export const STARTER_TEMPLATES: StarterTemplateSpec[] = [
  {
    id: 'spending_guard',
    title: 'AI Spending Guard',
    description: 'Set daily spending caps and block revoked AI agents automatically.',
    sampleCheckLabel: 'Check if agent-1 can spend €4,500',
    icon: 'shield',
    async seed(shard: string) {
      await assertLawBookFacts(shard, {
        tier: 25,
        domain: 'general',
        atoms: [
          'authorized_scope("agent-1", "spend:eur")',
          'asserted_fact("tx_limit:eur", 5000, 1)',
          'request_spend("agent-1", "eur", 4500)'
        ],
        annotation: 'AI Spending Guard starter facts'
      })
      await commitLawBookRules(shard, {
        tier: 25,
        domain: 'general',
        rules: [
          'can_spend(A, Cur, Amt) :- request_spend(A, Cur, Amt), authorized_scope(A, "spend:eur"), active_fact("tx_limit:eur", Lim, _), Cur = "eur", :le(Amt, Lim), !revoked(A).'
        ]
      })
    }
  },
  {
    id: 'approval_checklist',
    title: 'Approval Checklist',
    description: 'Require an explicit signing mandate and safe cap before any payout is released.',
    sampleCheckLabel: 'Check if alice can approve 3,000',
    icon: 'check',
    async seed(shard: string) {
      await assertLawBookFacts(shard, {
        tier: 25,
        domain: 'general',
        atoms: [
          'authorized_scope("alice", "approve_payout")',
          'request_tx("alice", 3000)'
        ],
        annotation: 'Approval Checklist starter facts'
      })
      await commitLawBookRules(shard, {
        tier: 25,
        domain: 'general',
        rules: [
          'can_approve(A, Amt) :- request_tx(A, Amt), authorized_scope(A, "approve_payout"), :le(Amt, 5000), !revoked(A).'
        ]
      })
    }
  },
  {
    id: 'verified_facts',
    title: 'Verified Facts Book',
    description: 'Store typed facts with sources and automatic type checks so AI cannot misquote them.',
    sampleCheckLabel: 'Check Alice favourite phone fact',
    icon: 'book',
    async seed(shard: string) {
      await assertLawBookFacts(shard, {
        tier: 25,
        domain: 'general',
        atoms: [
          'predicate_schema("favourite_phone", "person", "smartphone")',
          'predicate_schema("favourite_car", "person", "vehicle")',
          'favourite_phone("Alice", "iPhone 17")'
        ],
        assertions: [
          {
            id: 'A042',
            subject: 'Alice',
            subjectType: 'person',
            predicate: 'favourite_phone',
            object: 'iPhone 17',
            objectType: 'smartphone',
            polarity: 'affirmative',
            evidenceRef: 'E042'
          }
        ],
        annotation: 'Verified Facts Book starter'
      })
    }
  }
]
