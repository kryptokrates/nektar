<script lang="ts">
  import type { Snippet } from 'svelte'
  import { Dialog } from 'bits-ui'
  import { X } from '../../lib/icons'
  import { cn } from '../../lib/cn'

  interface Props {
    open: boolean
    onOpenChange: (open: boolean) => void
    title: string
    description?: string
    maxWidthClass?: string
    children: Snippet
  }

  let {
    open = $bindable(),
    onOpenChange,
    title,
    description = '',
    maxWidthClass = 'max-w-[640px]',
    children
  }: Props = $props()
</script>

<Dialog.Root {open} {onOpenChange}>
  <Dialog.Portal>
    <Dialog.Overlay
      class="fixed inset-0 z-50 bg-[var(--backdrop)] backdrop-blur-xs transition-opacity duration-150"
    />
    <Dialog.Content
      class={cn(
        'fixed left-1/2 top-1/2 z-50 w-[calc(100vw-2rem)] -translate-x-1/2 -translate-y-1/2 max-h-[90vh] overflow-y-auto rounded-2xl border border-[var(--line2)] bg-[var(--surf)] p-6 text-[var(--ink)] shadow-[var(--shadow-card)] focus:outline-none',
        maxWidthClass
      )}
    >
      <div class="flex items-start justify-between gap-4 pb-4 border-b border-[var(--line)]">
        <div class="space-y-1">
          <Dialog.Title class="text-[20px] font-semibold tracking-tight text-[var(--ink)]">
            {title}
          </Dialog.Title>
          {#if description}
            <Dialog.Description class="text-[13px] text-[var(--mut)]">
              {description}
            </Dialog.Description>
          {/if}
        </div>
        <Dialog.Close
          aria-label="Close dialog"
          class="inline-flex h-9 w-9 shrink-0 items-center justify-center rounded-xl border border-[var(--line)] bg-[var(--surf)] text-[var(--mut)] hover:bg-[var(--surf2)] hover:text-[var(--ink)] cursor-pointer transition-colors duration-150"
        >
          <X size={18} />
        </Dialog.Close>
      </div>
      <div class="pt-5">
        {@render children()}
      </div>
    </Dialog.Content>
  </Dialog.Portal>
</Dialog.Root>
