<script lang="ts">
  import type { Snippet } from 'svelte'
  import type { HTMLButtonAttributes } from 'svelte/elements'
  import { cn } from '../../lib/cn'

  interface Props extends HTMLButtonAttributes {
    variant?: 'primary' | 'secondary' | 'ghost' | 'danger'
    size?: 'sm' | 'md' | 'lg'
    class?: string
    children: Snippet
  }

  let {
    variant = 'secondary',
    size = 'md',
    class: className = '',
    type = 'button',
    children,
    ...rest
  }: Props = $props()

  const variantClasses: Record<NonNullable<Props['variant']>, string> = {
    primary:
      'bg-[var(--amber)] text-[var(--on-amber)] border border-transparent hover:bg-[var(--amber-hi)] shadow-xs disabled:bg-[var(--surf2)] disabled:text-[var(--mut)] disabled:border-[var(--line2)] disabled:opacity-100 disabled:shadow-none',
    secondary:
      'bg-[var(--surf)] text-[var(--ink)] border border-[var(--line2)] hover:bg-[var(--surf2)]',
    ghost:
      'bg-transparent text-[var(--mut)] border border-transparent hover:bg-[var(--surf2)] hover:text-[var(--ink)]',
    danger:
      'bg-[var(--danger-bg)] text-[var(--on-danger)] border border-transparent hover:bg-[var(--danger-hover)]'
  }

  const sizeClasses: Record<NonNullable<Props['size']>, string> = {
    sm: 'h-9 px-3.5 text-[13px] rounded-xl gap-1.5',
    md: 'h-11 px-5 text-[15px] rounded-xl gap-2',
    lg: 'h-12 px-6 text-[15px] rounded-xl gap-2.5'
  }
</script>

<button
  {type}
  class={cn(
    'inline-flex items-center justify-center font-semibold cursor-pointer select-none whitespace-nowrap transition-colors duration-150 disabled:opacity-50 disabled:cursor-not-allowed',
    variantClasses[variant],
    sizeClasses[size],
    className
  )}
  {...rest}
>
  {@render children()}
</button>
