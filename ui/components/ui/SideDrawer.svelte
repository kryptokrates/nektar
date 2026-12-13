<script lang="ts">
  import type { Snippet } from 'svelte'
  import { onMount } from 'svelte'
  import { Drawer, DrawerContent, DrawerHandle, DrawerOverlay } from '@abhivarde/svelte-drawer'
  import { X } from '../../lib/icons'
  import { cn } from '../../lib/cn'

  interface Props {
    open: boolean
    onOpenChange: (open: boolean) => void
    title: string
    description?: string
    widthClass?: string
    children: Snippet
  }

  let {
    open = $bindable(),
    onOpenChange,
    title,
    description = '',
    widthClass = 'max-w-[540px]',
    children
  }: Props = $props()

  let isMobile = $state(false)

  onMount(() => {
    const mq = window.matchMedia('(max-width: 767px)')
    const sync = () => (isMobile = mq.matches)
    sync()
    mq.addEventListener('change', sync)
    return () => mq.removeEventListener('change', sync)
  })
</script>

{#if open}
  <Drawer
    {open}
    {onOpenChange}
    direction={isMobile ? 'bottom' : 'right'}
    closeOnEscape={true}
    portal={true}
  >
    <DrawerOverlay blur="sm" class="fixed inset-0 z-55 bg-[var(--backdrop)]" />
    <DrawerContent
      trapFocus={true}
      class={cn(
        'fixed z-60 flex flex-col bg-[var(--surf)] text-[var(--ink)] shadow-[var(--shadow-sheet)] focus:outline-none',
        isMobile
          ? 'inset-x-0 bottom-0 max-h-[88vh] rounded-t-2xl border-t border-[var(--line2)]'
          : `inset-y-0 right-0 w-full ${widthClass} border-l border-[var(--line2)]`
      )}
    >
      {#if isMobile}
        <div class="flex justify-center pt-3 pb-1">
          <DrawerHandle class="h-1.5 w-10 rounded-full bg-[var(--line2)]" />
        </div>
      {/if}
      <div class="flex items-start justify-between gap-4 px-6 py-5 border-b border-[var(--line)] shrink-0">
        <div class="space-y-1 min-w-0">
          <h2 class="m-0 text-[20px] font-semibold tracking-tight text-[var(--ink)] truncate">
            {title}
          </h2>
          {#if description}
            <p class="m-0 text-[13px] text-[var(--mut)]">{description}</p>
          {/if}
        </div>
        <button
          type="button"
          aria-label="Close drawer"
          onclick={() => onOpenChange(false)}
          class="inline-flex h-9 w-9 shrink-0 items-center justify-center rounded-xl border border-[var(--line)] bg-[var(--surf)] text-[var(--mut)] hover:bg-[var(--surf2)] hover:text-[var(--ink)] cursor-pointer transition-colors duration-150"
        >
          <X size={18} />
        </button>
      </div>
      <div class="flex-1 overflow-y-auto px-6 py-5">
        {@render children()}
      </div>
    </DrawerContent>
  </Drawer>
{/if}
