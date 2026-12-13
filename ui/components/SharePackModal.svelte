<script lang="ts">
  import { fade } from 'svelte/transition'
  import type { PackSharePreview } from '../lib/types'
  import { postJSON } from '../lib/api'
  import { fmtBytes, prettyMemoryName } from '../lib/format'
  import { crispFade } from '../lib/motion'

  interface Props {
    open: boolean
    spaces: string[]
    initialSpace?: string
    onClose: () => void
    onToast: (msg: string, isErr?: boolean) => void
  }

  let { open, spaces = [], initialSpace = 'personal', onClose, onToast }: Props = $props()

  let selectedSpace = $state('personal')
  let exportFormat = $state<'zip' | 'md'>('zip')
  let withTraces = $state(false)
  let preview = $state<PackSharePreview | null>(null)
  let previewBusy = $state(false)
  let exportBusy = $state(false)
  let errMsg = $state('')

  const availableSpaces = $derived(
    Array.from(new Set([...(initialSpace ? [initialSpace] : []), 'personal', ...spaces])).filter(Boolean)
  )

  $effect(() => {
    if (open) {
      selectedSpace = initialSpace || availableSpaces[0] || 'personal'
      void refreshPreview()
    }
  })

  async function refreshPreview() {
    if (!selectedSpace) return
    previewBusy = true
    errMsg = ''
    try {
      const r = await postJSON<{ pack?: PackSharePreview; error?: string }>('/v1/tools/memory', {
        action: 'share',
        memory: selectedSpace,
        format: exportFormat,
        withTraces: exportFormat === 'zip' && withTraces,
        dryRun: true
      })
      if (!r.ok || !r.data.pack) {
        errMsg = r.data.error ?? 'Could not preview Space export'
        preview = null
        return
      }
      preview = r.data.pack
    } finally {
      previewBusy = false
    }
  }

  async function downloadPack() {
    if (!selectedSpace || exportBusy) return
    exportBusy = true
    errMsg = ''
    try {
      const r = await postJSON<{
        pack?: PackSharePreview
        archiveBase64?: string
        capsuleBase64?: string
        contentType?: string
        filename?: string
        error?: string
      }>('/v1/tools/memory', {
        action: 'share',
        memory: selectedSpace,
        format: exportFormat,
        withTraces: exportFormat === 'zip' && withTraces,
        dryRun: false
      })
      const b64 = r.data.archiveBase64 ?? r.data.capsuleBase64
      if (!r.ok || !b64) {
        errMsg = r.data.error ?? 'Could not export Space archive'
        return
      }
      const raw = atob(b64)
      const bytes = new Uint8Array(raw.length)
      for (let i = 0; i < raw.length; i += 1) bytes[i] = raw.charCodeAt(i)
      const mime =
        r.data.contentType ?? (exportFormat === 'md' ? 'text/markdown; charset=utf-8' : 'application/zip')
      const blob = new Blob([bytes], { type: mime })
      const safeName = selectedSpace.replace(/[^a-zA-Z0-9._-]+/g, '-') || 'space'
      const filename = r.data.filename ?? `${safeName}.${exportFormat}`
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = filename
      a.click()
      URL.revokeObjectURL(url)
      onToast(`Downloaded ${filename}`)
      onClose()
    } finally {
      exportBusy = false
    }
  }
</script>

{#if open}
  <!-- svelte-ignore a11y_click_events_have_key_events -->
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <div class="modal-bg" transition:fade={crispFade(140)} onclick={onClose}>
    <div
      class="modal"
      role="dialog"
      tabindex="-1"
      aria-modal="true"
      aria-labelledby="share-pack-title"
      data-testid="share-pack-modal"
      onclick={(e) => e.stopPropagation()}
    >
      <header class="m-hd">
        <div>
          <h2 id="share-pack-title">Export Space</h2>
          <p class="mut">
            Standard Markdown notes with hidden offline proofs. Opens in Obsidian, VS Code, Claude, or any ZIP viewer. Locked notes and secrets never leave.
          </p>
        </div>
        <button type="button" class="close-btn" onclick={onClose} aria-label="Close">✕</button>
      </header>

      <label class="fld">
        <span>Space to export</span>
        <select
          class="sel"
          bind:value={selectedSpace}
          onchange={() => void refreshPreview()}
          data-testid="share-pack-space-select"
        >
          {#each availableSpaces as sp (sp)}
            <option value={sp}>{prettyMemoryName(sp)}</option>
          {/each}
        </select>
      </label>

      <div class="fmt-row" role="radiogroup" aria-label="Export format">
        <button
          type="button"
          class="fmt-pill"
          class:on={exportFormat === 'zip'}
          data-testid="share-format-zip"
          onclick={() => {
            exportFormat = 'zip'
            void refreshPreview()
          }}
        >
          <strong>.zip Archive</strong>
          <span>Markdown + offline proofs</span>
        </button>
        <button
          type="button"
          class="fmt-pill"
          class:on={exportFormat === 'md'}
          data-testid="share-format-md"
          onclick={() => {
            exportFormat = 'md'
            void refreshPreview()
          }}
        >
          <strong>.md Markdown</strong>
          <span>Plain text for any editor or AI</span>
        </button>
      </div>

      {#if exportFormat === 'zip'}
        <label class="chk">
          <input
            type="checkbox"
            bind:checked={withTraces}
            data-testid="share-pack-with-traces"
            onchange={() => void refreshPreview()}
          />
          <span>Include execution traces (<code class="mono">traces/*.jsonl</code>)</span>
        </label>
      {/if}

      {#if previewBusy}
        <p class="mut sm">Inspecting Space contents…</p>
      {:else if errMsg}
        <p class="bad sm" role="alert">{errMsg}</p>
      {:else if preview}
        <div class="pv-box num" data-testid="share-pack-preview">
          <div class="pv-line">
            <strong>{(preview.included ?? []).length}</strong>
            <span>{(preview.included ?? []).length === 1 ? 'note' : 'notes'} included</span>
            {#if exportFormat === 'zip' && withTraces && (preview.includedTraces ?? 0) > 0}
              <span aria-hidden="true">·</span>
              <strong>{preview.includedTraces}</strong>
              <span>{preview.includedTraces === 1 ? 'trace' : 'traces'} included</span>
            {/if}
            {#if preview.sizeBytes}
              <span aria-hidden="true">·</span>
              <span class="mut">{fmtBytes(preview.sizeBytes)}</span>
            {/if}
          </div>
          <div class="pv-sub mut">
            {#if (preview.excludedLocked ?? 0) > 0}
              <span>{preview.excludedLocked} Locked withheld</span>
            {:else}
              <span>0 Locked notes exposed</span>
            {/if}
            {#if (preview.excludedSecrets?.length ?? 0) > 0}
              <span aria-hidden="true">·</span>
              <span class="amber">{preview.excludedSecrets?.length} secret-bearing excluded</span>
            {/if}
            {#if (preview.excludedPii?.length ?? 0) > 0}
              <span aria-hidden="true">·</span>
              <span>{preview.excludedPii?.length} personal-info excluded</span>
            {/if}
          </div>
        </div>
      {/if}

      <div class="m-actions">
        <button type="button" class="btn-sec" onclick={onClose}>Cancel</button>
        <button
          type="button"
          class="btn-pri"
          disabled={exportBusy || previewBusy || Boolean(errMsg)}
          data-testid="share-pack-download-btn"
          onclick={() => void downloadPack()}
        >
          {exportBusy ? 'Exporting…' : exportFormat === 'md' ? 'Download .md' : 'Download .zip'}
        </button>
      </div>
    </div>
  </div>
{/if}

<style>
  .modal-bg {
    position: fixed;
    inset: 0;
    z-index: 80;
    background: var(--backdrop);
    backdrop-filter: blur(3px);
    display: grid;
    place-items: center;
    padding: 1.25rem;
  }
  .modal {
    width: min(500px, 100%);
    background: var(--bg);
    border: 1px solid var(--line2);
    border-radius: var(--radius-lg, 12px);
    padding: 1.3rem 1.4rem;
    display: flex;
    flex-direction: column;
    gap: 0.95rem;
    box-shadow: var(--shadow-sheet);
  }
  .m-hd {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 1rem;
  }
  .m-hd h2 {
    margin: 0 0 0.2rem;
    font-size: 18px;
    font-weight: 600;
    letter-spacing: -0.02em;
  }
  .m-hd p {
    margin: 0;
    font-size: var(--text-sm);
    line-height: 1.48;
  }
  .close-btn {
    background: none;
    border: 0;
    color: var(--mut);
    font-size: 16px;
    cursor: pointer;
    padding: 0.2rem 0.35rem;
  }
  .close-btn:hover {
    color: var(--ink);
  }
  .fld {
    display: flex;
    flex-direction: column;
    gap: 0.32rem;
    font-size: var(--text-sm);
    color: var(--ink2);
  }
  .sel {
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: 8px;
    color: var(--ink);
    padding: 0.5rem 0.7rem;
    font: inherit;
    font-size: var(--text-body);
  }
  .fmt-row {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 0.55rem;
  }
  .fmt-pill {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 0.14rem;
    padding: 0.58rem 0.72rem;
    border-radius: 8px;
    border: 1px solid var(--line2);
    background: var(--surf);
    color: var(--ink);
    cursor: pointer;
    text-align: left;
  }
  .fmt-pill strong {
    font-size: var(--text-sm);
    font-weight: 600;
  }
  .fmt-pill span {
    font-size: 12px;
    color: var(--mut);
  }
  .fmt-pill.on {
    border-color: var(--amber);
    background: color-mix(in srgb, var(--amber) 9%, var(--surf));
  }
  .chk {
    display: inline-flex;
    align-items: center;
    gap: 0.45rem;
    font-size: var(--text-sm);
    color: var(--ink2);
    cursor: pointer;
  }
  .chk input {
    accent-color: var(--amber);
  }
  .pv-box {
    padding-top: 0.8rem;
    border-top: 1px solid var(--line);
    display: flex;
    flex-direction: column;
    gap: 0.28rem;
    font-size: var(--text-sm);
  }
  .pv-line,
  .pv-sub {
    display: flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 0.38rem;
  }
  .m-actions {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: 0.55rem;
    padding-top: 0.25rem;
  }
  .btn-pri {
    background: var(--amber);
    color: var(--on-amber);
    border: 0;
    border-radius: 8px;
    padding: 0.48rem 0.95rem;
    font-size: var(--text-sm);
    font-weight: 600;
    cursor: pointer;
  }
  .btn-pri:disabled {
    opacity: 0.55;
    cursor: default;
  }
  .btn-sec {
    background: transparent;
    color: var(--ink2);
    border: 1px solid var(--line2);
    border-radius: 8px;
    padding: 0.46rem 0.85rem;
    font-size: var(--text-sm);
    cursor: pointer;
  }
  .sm {
    margin: 0;
    font-size: var(--text-sm);
  }
  .num {
    font-variant-numeric: tabular-nums;
  }
  .mut {
    color: var(--mut);
  }
  .amber {
    color: var(--amber);
  }
  .bad {
    color: var(--bad);
  }
</style>
