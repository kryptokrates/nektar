<script lang="ts">
  interface Props {
    agentDone: boolean
    memoryDone: boolean
    proofDone: boolean
    liveAgentCount: number
    dockedCount: number
    provingBusy?: boolean
    onConnectAgent: () => void
    onTrySampleMemory: (text: string) => void
    onProveDemo: () => void
    onDismiss: () => void
  }

  let {
    agentDone,
    memoryDone,
    proofDone,
    liveAgentCount,
    dockedCount,
    provingBusy = false,
    onConnectAgent,
    onTrySampleMemory,
    onProveDemo,
    onDismiss
  }: Props = $props()

  const completedCount = $derived((agentDone ? 1 : 0) + (memoryDone ? 1 : 0) + (proofDone ? 1 : 0))
  const SAMPLE_RULE = 'Customer #4821 is approved for a $500 refund under our support policy.'
</script>

<section class="qs-wrap" aria-label="Getting started" data-testid="quickstart-story-card">
  <div class="qs-head">
    <div class="qs-title-wrap">
      <span class="qs-kicker mono">QUICKSTART · {completedCount}/3</span>
      <p class="qs-sub">Write rules your AI must follow — and prove where every answer came from.</p>
    </div>
    <button
      type="button"
      class="qs-dismiss"
      data-testid="quickstart-dismiss-btn"
      onclick={onDismiss}
      aria-label="Dismiss quickstart guide"
    >
      Dismiss ×
    </button>
  </div>

  <div class="qs-grid">
    <!-- Step 1: Save a note -->
    <div class="qs-step" class:done={memoryDone} data-testid="quickstart-beat-1">
      <div class="qs-step-top">
        <span class="qs-num mono" class:ok={memoryDone}>{memoryDone ? '✓' : '1'}</span>
        <strong>Save a note</strong>
      </div>
      <p class="qs-desc">
        {#if memoryDone}
          Saved. Your connected AI apps can read this rule anytime.
        {:else}
          Write one rule or fact you want your AI to remember.
        {/if}
      </p>
      <button type="button" class="qs-btn" onclick={() => onTrySampleMemory(SAMPLE_RULE)}>
        {memoryDone ? 'Add another note' : 'Try an example note'}
      </button>
    </div>

    <!-- Step 2: Connect an AI app -->
    <div class="qs-step" class:done={agentDone} data-testid="quickstart-beat-2">
      <div class="qs-step-top">
        <span class="qs-num mono" class:ok={agentDone}>{agentDone ? '✓' : '2'}</span>
        <strong>Connect an AI app</strong>
      </div>
      <p class="qs-desc">
        {#if liveAgentCount > 0}
          {liveAgentCount} AI {liveAgentCount === 1 ? 'app' : 'apps'} connected live right now.
        {:else if dockedCount > 0}
          {dockedCount} {dockedCount === 1 ? 'app' : 'apps'} ready. Open your AI app and ask a question.
        {:else}
          Let Claude, Cursor, or ChatGPT read your notes automatically.
        {/if}
      </p>
      <button type="button" class="qs-btn" onclick={onConnectAgent}>
        {agentDone ? 'Manage apps' : 'Connect an app →'}
      </button>
    </div>

    <!-- Step 3: See a live proof -->
    <div class="qs-step" class:done={proofDone} data-testid="quickstart-beat-3">
      <div class="qs-step-top">
        <span class="qs-num mono" class:ok={proofDone}>{proofDone ? '✓' : '3'}</span>
        <strong>See a live proof</strong>
      </div>
      <p class="qs-desc">
        {#if proofDone}
          Proof verified. Click below to simulate a fake edit and watch Nektar catch it.
        {:else}
          See a live proof — and watch it catch a fake edit.
        {/if}
      </p>
      <button type="button" class="qs-btn primary" disabled={provingBusy} onclick={onProveDemo}>
        {provingBusy ? 'Checking…' : proofDone ? 'Open proof demo →' : 'Try a live proof →'}
      </button>
    </div>
  </div>
</section>

<style>
  .qs-wrap {
    max-width: 1180px;
    margin: 0.75rem auto 0;
    padding: 0.85rem 1.05rem 0.95rem;
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: var(--radius-lg);
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
  }
  .qs-head {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 0.8rem;
  }
  .qs-title-wrap {
    display: flex;
    flex-direction: column;
    gap: 0.18rem;
  }
  .qs-kicker {
    font-size: 11px;
    font-weight: 700;
    letter-spacing: 0.05em;
    color: var(--amber);
  }
  .qs-sub {
    margin: 0;
    font-size: var(--text-sm);
    color: var(--ink2);
  }
  .qs-dismiss {
    background: none;
    border: 0;
    padding: 0.15rem 0.3rem;
    color: var(--mut);
    font-size: 12px;
    cursor: pointer;
    white-space: nowrap;
    transition: color 140ms var(--ease);
  }
  .qs-dismiss:hover {
    color: var(--ink);
  }
  .qs-grid {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 0.65rem;
  }
  .qs-step {
    padding: 0.7rem 0.8rem;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: var(--radius);
    display: flex;
    flex-direction: column;
    gap: 0.42rem;
    transition: border-color 140ms var(--ease);
  }
  .qs-step.done {
    border-color: var(--ok-line);
  }
  .qs-step-top {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    font-size: var(--text-sm);
    color: var(--ink);
  }
  .qs-num {
    width: 19px;
    height: 19px;
    border-radius: 50%;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    font-size: 11px;
    font-weight: 700;
    background: var(--surf2);
    color: var(--mut);
    flex-shrink: 0;
  }
  .qs-num.ok {
    background: var(--ok-soft);
    color: var(--ok);
  }
  .qs-desc {
    margin: 0;
    font-size: 12.5px;
    line-height: 1.45;
    color: var(--mut);
    flex: 1;
  }
  .qs-btn {
    align-self: flex-start;
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: 7px;
    padding: 0.3rem 0.62rem;
    font-size: 12px;
    font-weight: 500;
    color: var(--ink2);
    cursor: pointer;
    transition: border-color 140ms var(--ease), color 140ms var(--ease), background-color 140ms var(--ease);
  }
  .qs-btn:hover:not(:disabled) {
    border-color: var(--amber);
    color: var(--ink);
  }
  .qs-btn.primary {
    border-color: var(--amber-line);
    color: var(--amber);
    font-weight: 600;
  }
  .qs-btn.primary:hover:not(:disabled) {
    background: var(--amber-soft);
  }
  .qs-btn:disabled {
    opacity: 0.55;
    cursor: default;
  }
  @media (max-width: 820px) {
    .qs-wrap {
      margin: 0.65rem 1rem 0;
    }
    .qs-grid {
      grid-template-columns: 1fr;
    }
  }
</style>
