<script lang="ts">
  import { UploadCloud } from '../../lib/icons'
  import { cn } from '../../lib/cn'

  interface Props {
    accept?: string
    multiple?: boolean
    headline?: string
    subtitle?: string
    busy?: boolean
    onFiles: (files: File[]) => void
  }

  let {
    accept = '.json,.zip',
    multiple = true,
    headline = 'Drop any Proof or Rulebook here to check it',
    subtitle = 'Works locally and offline · Accepts receipts, Rulebook .zip files, or both together',
    busy = false,
    onFiles
  }: Props = $props()

  let dragging = $state(false)
  let fileInput: HTMLInputElement | null = $state(null)

  function handleDrop(e: DragEvent) {
    e.preventDefault()
    dragging = false
    if (busy) return
    const list = Array.from(e.dataTransfer?.files ?? [])
    if (list.length > 0) onFiles(list)
  }

  function handleChange(e: Event) {
    const input = e.currentTarget as HTMLInputElement
    const list = Array.from(input.files ?? [])
    if (list.length > 0) onFiles(list)
    input.value = ''
  }
</script>

<div
  role="button"
  tabindex="0"
  aria-label={headline}
  ondragover={(e) => {
    e.preventDefault()
    dragging = true
  }}
  ondragleave={() => (dragging = false)}
  ondrop={handleDrop}
  onclick={() => !busy && fileInput?.click()}
  onkeydown={(e) => {
    if ((e.key === 'Enter' || e.key === ' ') && !busy) {
      e.preventDefault()
      fileInput?.click()
    }
  }}
  class={cn(
    'flex flex-col items-center justify-center text-center rounded-2xl border-2 border-dashed px-8 py-14 cursor-pointer transition-colors duration-150 select-none',
    dragging
      ? 'border-[var(--amber)] bg-[var(--amber-soft)]'
      : 'border-[var(--line2)] bg-[var(--surf)] hover:border-[var(--amber)] hover:bg-[var(--surf2)]/50'
  )}
>
  <input
    bind:this={fileInput}
    type="file"
    {accept}
    {multiple}
    class="hidden"
    onchange={handleChange}
  />
  <div class="mb-4 flex h-14 w-14 items-center justify-center rounded-2xl bg-[var(--surf2)] text-[var(--amber)]">
    <UploadCloud size={28} />
  </div>
  <p class="m-0 text-[20px] font-semibold tracking-tight text-[var(--ink)]">
    {busy ? 'Checking your file...' : headline}
  </p>
  <p class="mt-2 mb-0 max-w-[460px] text-[15px] text-[var(--mut)]">
    {subtitle}
  </p>
</div>
