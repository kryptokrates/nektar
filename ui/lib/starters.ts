import { applyILangPack, assertLawBookFacts, commitLawBookRules } from './judgeApi.ts'

export interface StarterTemplateSpec {
  id:
    | 'hermes_core_safety'
    | 'overnight_autopilot'
    | 'web_chat_shield'
    | 'wallet_spend_guard'
    | 'community_md_pool'
  ilangPackId:
    | 'soul_baseline'
    | 'overnight_autopilot'
    | 'web_chat_shield'
    | 'wallet_spend_guard'
    | 'community_md_pool'
  title: string
  category: string
  description: string
  sampleCheckLabel: string
  icon: 'shield' | 'clock' | 'alert' | 'wallet' | 'book'
  seed: (shard: string) => Promise<void>
}

export const STARTER_TEMPLATES: StarterTemplateSpec[] = [
  {
    id: 'hermes_core_safety',
    ilangPackId: 'soul_baseline',
    title: 'Everyday Computer Safety',
    category: 'Daily Use',
    description:
      'Block accidental folder deletions, protect password files, and keep your private keys off-limits.',
    sampleCheckLabel: 'Check if your assistant can run a safe command',
    icon: 'shield',
    async seed(shard: string) {
      await applyILangPack('soul_baseline', shard)
      await assertLawBookFacts(shard, {
        tier: 25,
        domain: 'general',
        atoms: [
          'authorized_scope("hermes", "terminal:safe")',
          'request_action("hermes", "git_status")'
        ],
        annotation: 'Everyday Computer Safety starter facts'
      })
      await commitLawBookRules(shard, {
        tier: 25,
        domain: 'general',
        rules: [
          'can_run(A, Act) :- request_action(A, Act), authorized_scope(A, "terminal:safe"), !revoked(A).'
        ]
      })
    }
  },
  {
    id: 'overnight_autopilot',
    ilangPackId: 'overnight_autopilot',
    title: 'Overnight & Background Guard',
    category: 'While You Sleep',
    description:
      'Keep scheduled tasks and helper assistants safe — block admin commands, risky downloads, and settings edits.',
    sampleCheckLabel: 'Check if a scheduled task can run safely',
    icon: 'clock',
    async seed(shard: string) {
      await applyILangPack('overnight_autopilot', shard)
      await assertLawBookFacts(shard, {
        tier: 25,
        domain: 'general',
        atoms: [
          'authorized_scope("cron-worker", "job:readonly")',
          'request_action("cron-worker", "nightly_digest")'
        ],
        annotation: 'Overnight & Background Guard starter facts'
      })
      await commitLawBookRules(shard, {
        tier: 25,
        domain: 'general',
        rules: [
          'can_run_job(A, Job) :- request_action(A, Job), authorized_scope(A, "job:readonly"), !revoked(A).'
        ]
      })
    }
  },
  {
    id: 'web_chat_shield',
    ilangPackId: 'web_chat_shield',
    title: 'Web & Chat Protection',
    category: 'Web & Messaging',
    description:
      'Stop sneaky instructions from websites or chat messages from stealing passwords or changing your rules.',
    sampleCheckLabel: 'Check if your assistant can reply to a public message',
    icon: 'alert',
    async seed(shard: string) {
      await applyILangPack('web_chat_shield', shard)
      await assertLawBookFacts(shard, {
        tier: 25,
        domain: 'general',
        atoms: [
          'authorized_scope("chat-agent", "channel:reply")',
          'request_action("chat-agent", "reply_public")'
        ],
        annotation: 'Web & Chat Protection starter facts'
      })
      await commitLawBookRules(shard, {
        tier: 25,
        domain: 'general',
        rules: [
          'can_reply(A, Act) :- request_action(A, Act), authorized_scope(A, "channel:reply"), !revoked(A).'
        ]
      })
    }
  },
  {
    id: 'wallet_spend_guard',
    ilangPackId: 'wallet_spend_guard',
    title: 'Spending Limit Guard',
    category: 'Money & Payments',
    description:
      'Set a hard spending cap, require your approval on larger payouts, and keep wallet files locked away.',
    sampleCheckLabel: 'Check if your assistant is allowed to make a small payment',
    icon: 'wallet',
    async seed(shard: string) {
      await applyILangPack('wallet_spend_guard', shard)
      await assertLawBookFacts(shard, {
        tier: 25,
        domain: 'general',
        atoms: [
          'authorized_scope("hermes-agent", "spend:sats")',
          'asserted_fact("tx_limit:sats", 5000, 1)',
          'request_spend("hermes-agent", "sats", 1000)'
        ],
        annotation: 'Spending Limit Guard starter facts'
      })
      await commitLawBookRules(shard, {
        tier: 25,
        domain: 'general',
        rules: [
          'can_spend(A, Cur, Amt) :- request_spend(A, Cur, Amt), authorized_scope(A, "spend:sats"), active_fact("tx_limit:sats", Lim, _), Cur = "sats", :le(Amt, Lim), !revoked(A).'
        ]
      })
    }
  },
  {
    id: 'community_md_pool',
    ilangPackId: 'community_md_pool',
    title: 'Shared Notes Guard',
    category: 'Team & Community',
    description:
      'Protect shared note collections from fake edits — require verified contributors and keep personal rules locked.',
    sampleCheckLabel: 'Check if a verified contributor can publish a shared note',
    icon: 'book',
    async seed(shard: string) {
      await applyILangPack('community_md_pool', shard)
      await assertLawBookFacts(shard, {
        tier: 25,
        domain: 'general',
        atoms: [
          'authorized_scope("contributor-1", "pool:submit")',
          'asserted_fact("pool_min_tip:sats", 100, 1)',
          'request_pool_submit("contributor-1", 250)'
        ],
        annotation: 'Shared Notes Guard starter facts'
      })
      await commitLawBookRules(shard, {
        tier: 25,
        domain: 'general',
        rules: [
          'can_publish_md(A, Tip) :- request_pool_submit(A, Tip), authorized_scope(A, "pool:submit"), active_fact("pool_min_tip:sats", MinTip, _), :ge(Tip, MinTip), !revoked(A).'
        ]
      })
    }
  }
]
