<script lang="ts">
  import { Command, Dialog } from 'bits-ui'
  import {
    BookOpen,
    CheckCircle2,
    Clock,
    KeyRound,
    Lock,
    Plus,
    Search,
    Settings,
    ShieldCheck,
    ShoppingBag,
    Wallet
  } from '../../lib/icons'
  import type { StageLens, UtilitySheet } from '../../lib/types'

  interface QuickActionItem {
    id: string
    label: string
    hint: string
    group: 'navigate' | 'actions' | 'tools'
    onRun: () => void
  }

  interface Props {
    open: boolean
    onOpenChange: (open: boolean) => void
    onNavigate: (lens: StageLens) => void
    onOpenSheet: (sheet: UtilitySheet) => void
    onOpenAdd: () => void
    onOpenPasses: () => void
    onOpenStore: () => void
    onOpenVaults: () => void
  }

  let {
    open = $bindable(),
    onOpenChange,
    onNavigate,
    onOpenSheet,
    onOpenAdd,
    onOpenPasses,
    onOpenStore,
    onOpenVaults
  }: Props = $props()

  function runAndClose(fn: () => void) {
    onOpenChange(false)
    fn()
  }

  const items: QuickActionItem[] = [
    { id: 'nav-rules', label: 'Open Rules & Facts', hint: 'Rulebook', group: 'navigate', onRun: () => onNavigate('lawbook') },
    { id: 'nav-check', label: 'Check a Decision', hint: 'Check', group: 'navigate', onRun: () => onNavigate('adjudicate') },
    { id: 'nav-history', label: 'View Decision History', hint: 'History', group: 'navigate', onRun: () => onNavigate('ledger') },
    { id: 'nav-verify', label: 'Verify a Proof File', hint: 'Verify', group: 'navigate', onRun: () => onNavigate('verify') },
    { id: 'nav-brain', label: 'Open Working Brain', hint: 'Spaces · Agents · Doors', group: 'navigate', onRun: () => onNavigate('brain') },
    { id: 'act-add', label: 'Add a Fact or Rule', hint: 'Sentence builder', group: 'actions', onRun: () => onOpenAdd() },
    { id: 'act-passes', label: 'Manage Access Passes', hint: 'Share folders safely', group: 'actions', onRun: () => onOpenPasses() },
    { id: 'act-vaults', label: 'Manage Spend Vaults & Limits', hint: '2-of-2 caps & freeze', group: 'actions', onRun: () => onOpenVaults() },
    { id: 'act-store', label: 'Browse Rulebook Store', hint: 'Verified templates', group: 'actions', onRun: () => onOpenStore() },
    { id: 'tool-wallet', label: 'Wallet & Balance', hint: 'Funds & limits', group: 'tools', onRun: () => onOpenSheet('wallet') },
    { id: 'tool-settings', label: 'Settings & Safety Stop', hint: 'Preferences', group: 'tools', onRun: () => onOpenSheet('settings') }
  ]
</script>

<Dialog.Root {open} {onOpenChange}>
  <Dialog.Portal>
    <Dialog.Overlay class="fixed inset-0 z-70 bg-[var(--backdrop)] backdrop-blur-xs" />
    <Dialog.Content
      class="fixed left-1/2 top-[18%] z-70 w-[calc(100vw-2rem)] max-w-[540px] -translate-x-1/2 overflow-hidden rounded-2xl border border-[var(--line2)] bg-[var(--surf)] text-[var(--ink)] shadow-[var(--shadow-card)] focus:outline-none"
    >
      <Dialog.Title class="sr-only">Quick jump search</Dialog.Title>
      <Command.Root class="flex flex-col">
        <div class="flex items-center gap-3 border-b border-[var(--line)] px-4 py-3.5">
          <Search size={18} class="text-[var(--mut)] shrink-0" />
          <Command.Input
            placeholder="Jump to Rules, Check, Access Passes, Verify..."
            class="w-full border-0 bg-transparent text-[15px] text-[var(--ink)] placeholder:text-[var(--mut2)] focus:outline-none"
          />
          <kbd class="rounded-md border border-[var(--line2)] bg-[var(--surf2)] px-2 py-0.5 text-[13px] text-[var(--mut)]">
            Esc
          </kbd>
        </div>

        <Command.List class="max-h-[340px] overflow-y-auto p-2">
          <Command.Empty class="py-8 text-center text-[15px] text-[var(--mut)]">
            No matching actions found.
          </Command.Empty>

          <Command.Group>
            <Command.GroupHeading class="px-3 py-1.5 text-[13px] font-medium text-[var(--mut)]">
              Views
            </Command.GroupHeading>
            <Command.GroupItems>
              {#each items.filter((i) => i.group === 'navigate') as item}
                <Command.Item
                  value={`${item.label} ${item.hint}`}
                  onSelect={() => runAndClose(item.onRun)}
                  class="flex items-center justify-between gap-3 rounded-xl px-3 py-2.5 text-[15px] text-[var(--ink)] cursor-pointer data-[selected]:bg-[var(--surf2)]"
                >
                  <span class="flex items-center gap-2.5">
                    {#if item.id === 'nav-rules'}
                      <BookOpen size={16} class="text-[var(--mut)]" />
                    {:else if item.id === 'nav-check'}
                      <CheckCircle2 size={16} class="text-[var(--mut)]" />
                    {:else if item.id === 'nav-history'}
                      <Clock size={16} class="text-[var(--mut)]" />
                    {:else}
                      <ShieldCheck size={16} class="text-[var(--mut)]" />
                    {/if}
                    <span>{item.label}</span>
                  </span>
                  <span class="text-[13px] text-[var(--mut)]">{item.hint}</span>
                </Command.Item>
              {/each}
            </Command.GroupItems>
          </Command.Group>

          <Command.Separator class="my-1.5 h-px bg-[var(--line)]" />

          <Command.Group>
            <Command.GroupHeading class="px-3 py-1.5 text-[13px] font-medium text-[var(--mut)]">
              Quick Actions
            </Command.GroupHeading>
            <Command.GroupItems>
              {#each items.filter((i) => i.group === 'actions') as item}
                <Command.Item
                  value={`${item.label} ${item.hint}`}
                  onSelect={() => runAndClose(item.onRun)}
                  class="flex items-center justify-between gap-3 rounded-xl px-3 py-2.5 text-[15px] text-[var(--ink)] cursor-pointer data-[selected]:bg-[var(--surf2)]"
                >
                  <span class="flex items-center gap-2.5">
                    {#if item.id === 'act-add'}
                      <Plus size={16} class="text-[var(--amber)]" />
                    {:else if item.id === 'act-passes'}
                      <KeyRound size={16} class="text-[var(--mut)]" />
                    {:else if item.id === 'act-vaults'}
                      <Lock size={16} class="text-[var(--amber)]" />
                    {:else}
                      <ShoppingBag size={16} class="text-[var(--mut)]" />
                    {/if}
                    <span>{item.label}</span>
                  </span>
                  <span class="text-[13px] text-[var(--mut)]">{item.hint}</span>
                </Command.Item>
              {/each}
            </Command.GroupItems>
          </Command.Group>

          <Command.Separator class="my-1.5 h-px bg-[var(--line)]" />

          <Command.Group>
            <Command.GroupHeading class="px-3 py-1.5 text-[13px] font-medium text-[var(--mut)]">
              System
            </Command.GroupHeading>
            <Command.GroupItems>
              {#each items.filter((i) => i.group === 'tools') as item}
                <Command.Item
                  value={`${item.label} ${item.hint}`}
                  onSelect={() => runAndClose(item.onRun)}
                  class="flex items-center justify-between gap-3 rounded-xl px-3 py-2.5 text-[15px] text-[var(--ink)] cursor-pointer data-[selected]:bg-[var(--surf2)]"
                >
                  <span class="flex items-center gap-2.5">
                    {#if item.id === 'tool-wallet'}
                      <Wallet size={16} class="text-[var(--mut)]" />
                    {:else}
                      <Settings size={16} class="text-[var(--mut)]" />
                    {/if}
                    <span>{item.label}</span>
                  </span>
                  <span class="text-[13px] text-[var(--mut)]">{item.hint}</span>
                </Command.Item>
              {/each}
            </Command.GroupItems>
          </Command.Group>
        </Command.List>
      </Command.Root>
    </Dialog.Content>
  </Dialog.Portal>
</Dialog.Root>
