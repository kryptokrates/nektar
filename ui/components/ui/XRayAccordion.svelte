<script lang="ts">
  import type { Snippet } from 'svelte'
  import { Accordion } from 'bits-ui'
  import { ChevronDown, Code2 } from '../../lib/icons'

  interface Props {
    title?: string
    subtitle?: string
    children: Snippet
  }

  let {
    title = 'Technical proof details',
    subtitle = 'For auditors and engineers',
    children
  }: Props = $props()
</script>

<Accordion.Root type="single" class="rounded-xl border border-[var(--line)] bg-[var(--surf2)]/50">
  <Accordion.Item value="xray" class="border-0">
    <Accordion.Header>
      <Accordion.Trigger
        class="group flex w-full items-center justify-between gap-3 px-4 py-3.5 text-left cursor-pointer rounded-xl hover:bg-[var(--surf2)] transition-colors duration-150"
      >
        <span class="flex items-center gap-2.5 min-w-0">
          <Code2 size={16} class="shrink-0 text-[var(--mut)]" />
          <span class="text-[13px] font-semibold text-[var(--ink2)]">{title}</span>
          {#if subtitle}
            <span class="text-[13px] text-[var(--mut)] hidden sm:inline">{subtitle}</span>
          {/if}
        </span>
        <ChevronDown
          size={16}
          class="shrink-0 text-[var(--mut)] transition-transform duration-150 group-data-[state=open]:rotate-180"
        />
      </Accordion.Trigger>
    </Accordion.Header>
    <Accordion.Content class="px-4 pb-4 pt-2 border-t border-[var(--line)]">
      {@render children()}
    </Accordion.Content>
  </Accordion.Item>
</Accordion.Root>
