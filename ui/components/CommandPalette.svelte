<script lang="ts">
  interface CommandItem {
    id: string
    label: string
    hint: string
    group?: string
    run: () => void
  }

  interface Props {
    open: boolean
    commands: CommandItem[]
    defaultAiLabel?: string
    onQuickSaveNote?: (text: string) => void
    onQuickAskAi?: (text: string) => void
    onClose: () => void
  }

  let { open, commands, defaultAiLabel = 'your AI', onQuickSaveNote, onQuickAskAi, onClose }: Props = $props()

  let q = $state('')
  let selectedIdx = $state(0)
  let inputEl = $state<HTMLInputElement | null>(null)

  const filtered = $derived.by<CommandItem[]>(() => {
    const raw = q.trim()
    const t = raw.toLowerCase()
    const staticMatches = t
      ? commands.filter((c) => `${c.label} ${c.hint} ${c.group ?? ''}`.toLowerCase().includes(t))
      : commands

    if (raw.length < 2 || (!onQuickSaveNote && !onQuickAskAi)) {
      return staticMatches
    }

    const preview = raw.length > 52 ? `${raw.slice(0, 51)}…` : raw
    const instant: CommandItem[] = []
    if (onQuickSaveNote) {
      instant.push({
        id: 'instant-save-note',
        group: 'Instant action',
        label: `Save “${preview}” as a note`,
        hint: 'Notes',
        run: () => onQuickSaveNote(raw)
      })
    }
    if (onQuickAskAi) {
      instant.push({
        id: 'instant-ask-ai',
        group: 'Instant action',
        label: `Ask ${defaultAiLabel}: “${preview}”`,
        hint: 'Test AI',
        run: () => onQuickAskAi(raw)
      })
    }

    return staticMatches.length > 0 ? [...staticMatches, ...instant] : instant
  })

  $effect(() => {
    if (open) {
      q = ''
      selectedIdx = 0
      setTimeout(() => inputEl?.focus(), 10)
    }
  })

  $effect(() => {
    if (selectedIdx >= filtered.length) selectedIdx = Math.max(0, filtered.length - 1)
  })

  function pick(c: CommandItem) {
    onClose()
    c.run()
  }

  function onKey(e: KeyboardEvent) {
    if (!open) return
    if (e.key === 'Escape') {
      e.preventDefault()
      onClose()
    } else if (e.key === 'ArrowDown') {
      e.preventDefault()
      if (filtered.length > 0) selectedIdx = (selectedIdx + 1) % filtered.length
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      if (filtered.length > 0) selectedIdx = (selectedIdx - 1 + filtered.length) % filtered.length
    } else if (e.key === 'Enter' && filtered.length > 0) {
      e.preventDefault()
      pick(filtered[selectedIdx] ?? filtered[0])
    }
  }
</script>

{#if open}
  <!-- svelte-ignore a11y_click_events_have_key_events -->
  <!-- svelte-ignore a11y_no_static_element_interactions -->
  <div class="overlay" onclick={onClose}>
    <div
      class="palette"
      data-testid="command-palette"
      role="dialog"
      aria-modal="true"
      aria-label="Quick actions"
      tabindex="-1"
      onclick={(e) => e.stopPropagation()}
      onkeydown={onKey}
    >
      <div class="ptop">
        <svg viewBox="0 0 24 24" width="16" height="16" class="sico" aria-hidden="true">
          <circle cx="11" cy="11" r="7" fill="none" stroke="currentColor" stroke-width="1.8" />
          <path d="M20 20l-3.5-3.5" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" />
        </svg>
        <input
          bind:this={inputEl}
          bind:value={q}
          class="pin"
          placeholder="Type a note, question, or jump anywhere…"
        />
        <kbd class="esc">Esc</kbd>
      </div>

      <div class="plist" role="listbox">
        {#each filtered as c, i (c.id)}
          {#if c.group && (i === 0 || filtered[i - 1]?.group !== c.group)}
            <div class="pgroup" aria-hidden="true">{c.group}</div>
          {/if}
          <button
            type="button"
            class="pitem"
            class:sel={i === selectedIdx}
            role="option"
            aria-selected={i === selectedIdx}
            onmouseenter={() => (selectedIdx = i)}
            onclick={() => pick(c)}
          >
            <span class="plbl">{c.label}</span>
            <span class="phint">{c.hint}</span>
          </button>
        {:else}
          <div class="pempty">No matching action</div>
        {/each}
      </div>
    </div>
  </div>
{/if}

<style>
  .overlay {
    position: fixed;
    inset: 0;
    z-index: 80;
    background: var(--backdrop-strong);
    backdrop-filter: blur(4px);
    display: flex;
    align-items: flex-start;
    justify-content: center;
    padding: 11vh 1rem 1rem;
  }
  .palette {
    width: min(540px, 100%);
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: var(--radius-lg);
    box-shadow: var(--shadow-card);
    overflow: hidden;
  }
  .ptop {
    display: flex;
    align-items: center;
    gap: 0.65rem;
    padding: 0 0.85rem;
    border-bottom: 1px solid var(--line);
  }
  .sico {
    color: var(--mut2);
    flex-shrink: 0;
  }
  .pin {
    flex: 1;
    min-width: 0;
    background: transparent;
    border: 0;
    color: var(--ink);
    padding: 0.88rem 0;
    font: inherit;
    font-size: var(--text-body);
    outline: none;
  }
  .pin::placeholder {
    color: var(--mut2);
  }
  .esc {
    font-family: 'JetBrains Mono', ui-monospace, monospace;
    font-size: 11px;
    color: var(--mut2);
    border: 1px solid var(--line);
    border-radius: 5px;
    padding: 1px 6px;
  }
  .plist {
    max-height: 360px;
    overflow-y: auto;
    padding: 0.35rem 0.4rem 0.45rem;
    display: flex;
    flex-direction: column;
    gap: 2px;
  }
  .pgroup {
    font-size: 11px;
    font-weight: 600;
    color: var(--mut2);
    padding: 0.5rem 0.72rem 0.18rem;
    letter-spacing: 0.01em;
  }
  .pgroup:first-child {
    padding-top: 0.25rem;
  }
  .pitem {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 1rem;
    background: transparent;
    border: 0;
    color: var(--ink2);
    font: inherit;
    font-size: var(--text-sm);
    padding: 0.54rem 0.72rem;
    border-radius: 8px;
    cursor: pointer;
    text-align: left;
    transition: background-color 120ms var(--ease), color 120ms var(--ease);
  }
  .pitem.sel {
    background: var(--surf2);
    color: var(--ink);
  }
  .pitem.sel .plbl {
    color: var(--amber);
    font-weight: 600;
  }
  .plbl {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .phint {
    color: var(--mut2);
    font-size: 12px;
    white-space: nowrap;
    flex-shrink: 0;
  }
  .pempty {
    padding: 1.25rem;
    text-align: center;
    color: var(--mut);
    font-size: var(--text-sm);
  }
</style>
