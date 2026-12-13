<script lang="ts">
  import { AlertDialog } from 'bits-ui'
  import Button from './Button.svelte'

  interface Props {
    open: boolean
    title: string
    description: string
    confirmLabel?: string
    cancelLabel?: string
    destructive?: boolean
    busy?: boolean
    onConfirm: () => void
    onCancel: () => void
  }

  let {
    open,
    title,
    description,
    confirmLabel = 'Confirm',
    cancelLabel = 'Cancel',
    destructive = false,
    busy = false,
    onConfirm,
    onCancel
  }: Props = $props()
</script>

<AlertDialog.Root {open} onOpenChange={(next) => !next && onCancel()}>
  <AlertDialog.Portal>
    <AlertDialog.Overlay class="fixed inset-0 z-70 bg-[var(--backdrop-strong)] backdrop-blur-xs" />
    <AlertDialog.Content
      class="fixed left-1/2 top-1/2 z-70 w-[calc(100vw-2rem)] max-w-[440px] -translate-x-1/2 -translate-y-1/2 rounded-2xl border border-[var(--line2)] bg-[var(--surf)] p-6 text-[var(--ink)] shadow-[var(--shadow-card)] focus:outline-none"
    >
      <AlertDialog.Title class="text-[20px] font-semibold tracking-tight text-[var(--ink)]">
        {title}
      </AlertDialog.Title>
      <AlertDialog.Description class="mt-2 text-[15px] text-[var(--mut)] leading-relaxed">
        {description}
      </AlertDialog.Description>
      <div class="mt-6 flex items-center justify-end gap-3">
        <Button variant="secondary" size="sm" disabled={busy} onclick={onCancel}>
          {cancelLabel}
        </Button>
        <Button variant={destructive ? 'danger' : 'primary'} size="sm" disabled={busy} onclick={onConfirm}>
          {busy ? 'Working...' : confirmLabel}
        </Button>
      </div>
    </AlertDialog.Content>
  </AlertDialog.Portal>
</AlertDialog.Root>
