<script lang="ts">
  import { fade } from 'svelte/transition'
  import type { RescueImportReport } from '../lib/types'
  import { operatorJSON } from '../lib/api'
  import { bytesToBase64, prettyMemoryName } from '../lib/format'
  import { crispFade } from '../lib/motion'

  interface Props {
    open: boolean
    spaces: string[]
    defaultSpace?: string
    initialFile?: File | null
    onClose: () => void
    onImported: () => Promise<void>
    onToast: (msg: string, isErr?: boolean) => void
  }

  let {
    open,
    spaces = [],
    defaultSpace = 'personal',
    initialFile = null,
    onClose,
    onImported,
    onToast
  }: Props = $props()

  type ImportMode = 'scan' | 'archive' | 'text'
  let mode = $state<ImportMode>('scan')
  let targetSpace = $state('')
  let pasteText = $state('')
  let includeChats = $state(false)
  let selectedFile = $state<File | null>(null)
  let busy = $state(false)
  let preview = $state<RescueImportReport | null>(null)
  let errMsg = $state('')

  $effect(() => {
    if (open && initialFile) {
      selectedFile = initialFile
      mode = 'archive'
      preview = null
      errMsg = ''
      if (initialFile.name.toLowerCase().endsWith('.zip')) {
        void runArchiveImport(true)
      }
    }
  })

  async function runLocalScan(dryRun: boolean) {
    if (busy) return
    busy = true
    errMsg = ''
    try {
      const res = await operatorJSON<RescueImportReport>(
        'POST',
        '/v1/import/scan',
        { dryRun, ...(targetSpace ? { space: targetSpace } : {}) },
        dryRun ? 'Scan local agent memory files' : 'Import scanned memories'
      )
      if (!res || !res.ok) {
        errMsg = res?.data?.error ?? 'Could not scan local files'
        return
      }
      preview = res.data
      if (!dryRun) {
        onToast(`Imported ${res.data.importedCount} ${res.data.importedCount === 1 ? 'note' : 'notes'}`)
        await onImported()
        onClose()
      }
    } finally {
      busy = false
    }
  }

  async function runArchiveImport(dryRun: boolean) {
    if (!selectedFile || busy) return
    busy = true
    errMsg = ''
    try {
      const low = selectedFile.name.toLowerCase()
      if (low.endsWith('.md') || low.endsWith('.txt')) {
        const text = await selectedFile.text()
        const sp = targetSpace || defaultSpace || 'personal'
        const res = await operatorJSON<RescueImportReport>(
          'POST',
          '/v1/import',
          { format: 'text', space: sp, text, dryRun },
          dryRun ? 'Preview Markdown import' : 'Import Markdown into Nektar'
        )
        if (!res || !res.ok) {
          errMsg = res?.data?.error ?? 'Could not parse Markdown file'
          return
        }
        preview = res.data
        if (!dryRun) {
          onToast(`Imported ${res.data.importedCount} ${res.data.importedCount === 1 ? 'note' : 'notes'}`)
          await onImported()
          onClose()
        }
        return
      }
      const buf = await selectedFile.arrayBuffer()
      const b64 = bytesToBase64(new Uint8Array(buf))
      const res = await operatorJSON<RescueImportReport>(
        'POST',
        '/v1/import',
        {
          zipBase64: b64,
          includeChats,
          dryRun,
          ...(targetSpace ? { space: targetSpace } : {})
        },
        dryRun ? 'Preview archive import' : 'Import archive into Nektar'
      )
      if (!res || !res.ok) {
        errMsg = res?.data?.error ?? 'Could not parse export archive'
        return
      }
      preview = res.data
      if (!dryRun) {
        onToast(`Imported ${res.data.importedCount} ${res.data.importedCount === 1 ? 'note' : 'notes'}`)
        await onImported()
        onClose()
      }
    } finally {
      busy = false
    }
  }

  async function runTextImport() {
    const clean = pasteText.trim()
    if (!clean || busy) return
    busy = true
    errMsg = ''
    try {
      const sp = targetSpace || defaultSpace || 'personal'
      const res = await operatorJSON<RescueImportReport>(
        'POST',
        '/v1/import',
        { format: 'text', space: sp, text: clean, dryRun: false },
        'Import pasted notes'
      )
      if (!res || !res.ok) {
        errMsg = res?.data?.error ?? 'Could not import notes'
        return
      }
      onToast(`Imported ${res.data.importedCount} ${res.data.importedCount === 1 ? 'note' : 'notes'} into ${prettyMemoryName(sp)}`)
      pasteText = ''
      await onImported()
      onClose()
    } finally {
      busy = false
    }
  }

  const spaceChoices = $derived(
    Array.from(new Set(['personal', ...(defaultSpace ? [defaultSpace] : []), ...spaces])).filter(Boolean)
  )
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
      aria-labelledby="import-modal-title"
      data-testid="import-modal"
      onclick={(e) => e.stopPropagation()}
    >
      <header class="m-hd">
        <div>
          <h2 id="import-modal-title">Import existing memories</h2>
          <p class="mut">Rescue instructions and notes locally with automatic secret locking and deduplication.</p>
        </div>
        <button type="button" class="close-btn" onclick={onClose} aria-label="Close">✕</button>
      </header>

      <div class="seg" role="tablist" aria-label="Import source">
        <button
          type="button"
          role="tab"
          class:on={mode === 'scan'}
          aria-selected={mode === 'scan'}
          onclick={() => {
            mode = 'scan'
            preview = null
            errMsg = ''
          }}
        >
          Scan this computer
        </button>
        <button
          type="button"
          role="tab"
          class:on={mode === 'archive'}
          aria-selected={mode === 'archive'}
          onclick={() => {
            mode = 'archive'
            preview = null
            errMsg = ''
          }}
        >
          Import .zip or .md
        </button>
        <button
          type="button"
          role="tab"
          class:on={mode === 'text'}
          aria-selected={mode === 'text'}
          onclick={() => {
            mode = 'text'
            preview = null
            errMsg = ''
          }}
        >
          Paste notes
        </button>
      </div>

      {#if mode === 'scan'}
        <div class="m-body">
          <p class="ink2">
            Finds local <code class="mono">~/.claude/CLAUDE.md</code>, project memory files, <code class="mono">AGENTS.md</code>, and <code class="mono">.cursor/rules/*.mdc</code> without calling any external LLM.
          </p>
          <div class="m-actions">
            <button
              type="button"
              class="btn-sec"
              disabled={busy}
              data-testid="import-scan-preview-btn"
              onclick={() => void runLocalScan(true)}
            >
              {busy ? 'Scanning…' : 'Preview scan'}
            </button>
            <button
              type="button"
              class="btn-pri"
              disabled={busy}
              data-testid="import-scan-commit-btn"
              onclick={() => void runLocalScan(false)}
            >
              {busy ? 'Importing…' : 'Scan & import'}
            </button>
          </div>
        </div>
      {:else if mode === 'archive'}
        <div class="m-body">
          <label class="drop-zone">
            <input
              type="file"
              accept=".zip,.md,.txt,application/zip,text/markdown,text/plain"
              onchange={(e) => {
                const f = e.currentTarget.files?.[0] ?? null
                selectedFile = f
                preview = null
                errMsg = ''
                if (f) {
                  void runArchiveImport(true)
                }
              }}
            />
            {#if selectedFile}
              <strong>{selectedFile.name}</strong>
              <span class="mut">{Math.max(1, Math.round(selectedFile.size / 1024)).toLocaleString()} KB selected</span>
            {:else}
              <strong>Choose a Space .zip archive, ChatGPT/Claude .zip, or .md file</strong>
              <span class="mut">Verified and imported 100% locally on your machine</span>
            {/if}
          </label>

          {#if selectedFile?.name.toLowerCase().endsWith('.zip')}
            <label class="chk">
              <input
                type="checkbox"
                bind:checked={includeChats}
                onchange={() => {
                  if (selectedFile) void runArchiveImport(true)
                }}
              />
              <span>Include full Claude conversation transcripts (off by default for speed)</span>
            </label>
          {/if}

          <div class="m-actions">
            {#if selectedFile?.name.toLowerCase().endsWith('.zip')}
              <button type="button" class="btn-sec" disabled={busy || !selectedFile} onclick={() => void runArchiveImport(true)}>
                {busy ? 'Checking…' : 'Preview'}
              </button>
            {/if}
            <button
              type="button"
              class="btn-pri"
              disabled={busy || !selectedFile}
              data-testid="import-archive-commit-btn"
              onclick={() => void runArchiveImport(false)}
            >
              {busy ? 'Importing…' : 'Import archive'}
            </button>
          </div>
        </div>
      {:else}
        <div class="m-body">
          <label class="fld">
            <span>Target Space</span>
            <select class="sel" bind:value={targetSpace}>
              {#each spaceChoices as sp (sp)}
                <option value={sp}>{prettyMemoryName(sp)}</option>
              {/each}
            </select>
          </label>
          <label class="fld">
            <span>Notes or bullet list</span>
            <textarea
              class="ta"
              rows="6"
              bind:value={pasteText}
              placeholder="Paste bullet points, rules, or markdown paragraphs…"
              data-testid="import-paste-textarea"
            ></textarea>
          </label>
          <div class="m-actions">
            <button
              type="button"
              class="btn-pri"
              disabled={busy || !pasteText.trim()}
              data-testid="import-text-commit-btn"
              onclick={() => void runTextImport()}
            >
              {busy ? 'Importing…' : 'Import notes'}
            </button>
          </div>
        </div>
      {/if}

      {#if errMsg}
        <p class="err" role="alert">{errMsg}</p>
      {/if}

      {#if preview}
        <div class="preview-box" data-testid="import-preview-summary">
          <div class="pv-stats num">
            <span><strong>{preview.importedCount}</strong> new to import</span>
            <span aria-hidden="true">·</span>
            <span class="mut">{preview.skippedDedupCount} already saved</span>
            {#if preview.lockedCount > 0}
              <span aria-hidden="true">·</span>
              <span class="amber">{preview.lockedCount} auto-locked (secrets protected)</span>
            {/if}
          </div>
          {#if Object.keys(preview.bySpace ?? {}).length > 0}
            <div class="pv-spaces mut">
              {#each Object.entries(preview.bySpace) as [sp, cnt] (sp)}
                <span>{prettyMemoryName(sp)}: <strong class="ink2 num">{cnt}</strong></span>
              {/each}
            </div>
          {/if}
        </div>
      {/if}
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
    width: min(560px, 100%);
    max-height: 90vh;
    overflow-y: auto;
    background: var(--bg);
    border: 1px solid var(--line2);
    border-radius: var(--radius-lg, 12px);
    padding: 1.3rem 1.4rem;
    display: flex;
    flex-direction: column;
    gap: 1rem;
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
  .seg {
    display: inline-flex;
    flex-wrap: wrap;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 3px;
    gap: 2px;
  }
  .seg button {
    flex: 1;
    min-width: 130px;
    background: transparent;
    border: 0;
    border-radius: 6px;
    padding: 0.38rem 0.65rem;
    font-size: 13.5px;
    color: var(--mut);
    cursor: pointer;
    transition: background-color 140ms var(--ease), color 140ms var(--ease);
  }
  .seg button.on {
    background: var(--amber-soft);
    color: var(--ink);
    font-weight: 600;
  }
  .m-body {
    display: flex;
    flex-direction: column;
    gap: 0.85rem;
    font-size: var(--text-body);
  }
  .m-body p {
    margin: 0;
    line-height: 1.55;
  }
  .drop-zone {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    padding: 1.15rem;
    border: 1.5px dashed var(--line2);
    border-radius: 10px;
    background: var(--surf);
    cursor: pointer;
    transition: border-color 140ms var(--ease);
  }
  .drop-zone:hover {
    border-color: var(--amber);
  }
  .drop-zone input {
    display: none;
  }
  .fld {
    display: flex;
    flex-direction: column;
    gap: 0.32rem;
    font-size: var(--text-sm);
    color: var(--ink2);
  }
  .sel,
  .ta {
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: 8px;
    color: var(--ink);
    padding: 0.52rem 0.7rem;
    font: inherit;
    font-size: var(--text-body);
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
  .m-actions {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: 0.55rem;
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
  .btn-pri:disabled,
  .btn-sec:disabled {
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
  .preview-box {
    padding-top: 0.85rem;
    border-top: 1px solid var(--line);
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
    font-size: var(--text-sm);
  }
  .pv-stats,
  .pv-spaces {
    display: flex;
    flex-wrap: wrap;
    gap: 0.45rem 0.75rem;
  }
  .err {
    margin: 0;
    color: var(--bad);
    font-size: var(--text-sm);
  }
  .num {
    font-variant-numeric: tabular-nums;
  }
  .mut {
    color: var(--mut);
  }
  .ink2 {
    color: var(--ink2);
  }
  .amber {
    color: var(--amber);
  }
</style>
