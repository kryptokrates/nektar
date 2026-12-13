<script lang="ts">
  import type { Snippet } from 'svelte'
  import { Collapsible } from 'bits-ui'
  import { ChevronDown } from '../../lib/icons'
  import { cn } from '../../lib/cn'

  interface Props {
    label: string
    hint?: string
    open?: boolean
    class?: string
    children: Snippet
  }

  let {
    label,
    hint = '',
    open = $bindable(false),
    class: className = '',
    children
  }: Props = $props()
</script>

<Collapsible.Root bind:open class={cn('rounded-xl border border-[var(--line)] bg-[var(--surf)]', className)}>
  <Collapsible.Trigger
    class="flex w-full items-center justify-between gap-3 px-4 py-3.5 text-left text-[15px] font-medium text-[var(--ink)] hover:bg-[var(--surf2)] rounded-xl cursor-pointer transition-colors duration-150"
  >
    <span class="flex flex-col items-start gap-0.5 sm:flex-row sm:items-center sm:gap-2.5 min-w-0">
      <span class="leading-snug">{label}</span>
      {#if hint}
        <span class="text-[13px] font-normal text-[var(--mut)] leading-snug">{hint}</span>
      {/if}
    </span>
    <ChevronDown
      size={17}
      class={cn('shrink-0 text-[var(--mut)] transition-transform duration-150', open && 'rotate-180')}
    />
  </Collapsible.Trigger>
  <Collapsible.Content class="px-4 pb-4 pt-1 border-t border-[var(--line)]">
    {@render children()}
  </Collapsible.Content>
</Collapsible.Root>
