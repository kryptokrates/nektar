import { applyParameterizedPack } from './judgeApi.ts'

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
  seed: (shard: string, params?: Record<string, string>) => Promise<void>
}

async function seedPack(
  packId: StarterTemplateSpec['ilangPackId'],
  shard: string,
  params?: Record<string, string>
): Promise<void> {
  await applyParameterizedPack(packId, {
    shard,
    params,
    lang: 'en',
    seedStarterRules: true,
    runSelfTests: true
  })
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
    seed: (shard, params) => seedPack('soul_baseline', shard, params)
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
    seed: (shard, params) => seedPack('overnight_autopilot', shard, params)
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
    seed: (shard, params) => seedPack('web_chat_shield', shard, params)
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
    seed: (shard, params) => seedPack('wallet_spend_guard', shard, params)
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
    seed: (shard, params) => seedPack('community_md_pool', shard, params)
  }
]
