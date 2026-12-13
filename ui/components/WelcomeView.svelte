<script lang="ts">
  import type { DockClient, RescueImportReport, VerifyReceiptPayload } from '../lib/types'
  import { operatorJSON, postJSON } from '../lib/api'

  interface Props {
    dockedApps: DockClient[]
    onRefreshDock: () => Promise<void>
    onRefresh: () => Promise<void>
    onFinish: () => void
    onToast: (msg: string, isErr?: boolean) => void
  }

  let { dockedApps = [], onRefreshDock, onRefresh, onFinish, onToast }: Props = $props()

  let step = $state<1 | 2 | 3>(1)
  let busy = $state(false)
  let scanReport = $state<RescueImportReport | null>(null)
  let probeResult = $state<{ ok: boolean; summary: string; receiptToken?: string } | null>(null)
  let verifyResult = $state<VerifyReceiptPayload | null>(null)

  const detectedApps = $derived(dockedApps.filter((c) => c.detected || c.docked))
  const undockedCount = $derived(dockedApps.filter((c) => c.detected && !c.docked).length)

  function arrayBufferToBase64(buf: ArrayBuffer): string {
    const bytes = new Uint8Array(buf)
    const chunk = 0x8000
    let binary = ''
    for (let i = 0; i < bytes.length; i += chunk) {
      binary += String.fromCharCode(...bytes.subarray(i, i + chunk))
    }
    return btoa(binary)
  }

  async function scanLocalMemories() {
    if (busy) return
    busy = true
    try {
      const res = await operatorJSON<RescueImportReport>(
        'POST',
        '/v1/import/scan',
        { dryRun: false },
        'Scan and import local memories'
      )
      if (!res || !res.ok) {
        onToast(res?.data?.error ?? 'Could not scan local files', true)
        return
      }
      scanReport = res.data
      onToast(`Rescued ${res.data.importedCount} ${res.data.importedCount === 1 ? 'note' : 'notes'}`)
      await onRefresh()
    } finally {
      busy = false
    }
  }

  async function importZipFile(file: File) {
    if (busy) return
    busy = true
    try {
      const buf = await file.arrayBuffer()
      const b64 = arrayBufferToBase64(buf)
      const res = await operatorJSON<RescueImportReport>(
        'POST',
        '/v1/import',
        { zipBase64: b64, dryRun: false },
        'Import archive'
      )
      if (!res || !res.ok) {
        onToast(res?.data?.error ?? 'Could not import archive', true)
        return
      }
      scanReport = res.data
      onToast(`Imported ${res.data.importedCount} ${res.data.importedCount === 1 ? 'note' : 'notes'}`)
      await onRefresh()
    } finally {
      busy = false
    }
  }

  async function connectAllDetected() {
    if (busy) return
    busy = true
    try {
      const res = await operatorJSON<{ ok?: boolean; updated?: string[]; error?: string }>(
        'POST',
        '/v1/dock/apply',
        { client: 'auto' },
        'Connect detected AI apps'
      )
      if (!res || !res.ok) {
        onToast(res?.data?.error ?? 'Could not connect AI apps', true)
        return
      }
      onToast('Connected detected AI apps')
      await onRefreshDock()
    } finally {
      busy = false
    }
  }

  async function runFirstReceiptCheck() {
    if (busy) return
    busy = true
    try {
      const pRes = await postJSON<{
        ok?: boolean
        count?: number
        ttfcMs?: number
        receiptToken?: string
        error?: string
      }>('/v1/dock/probe', {})
      if (!pRes.ok) {
        onToast(pRes.data.error ?? 'Could not run verification check', true)
        return
      }
      const tok = pRes.data.receiptToken
      probeResult = {
        ok: Boolean(pRes.data.ok),
        summary: `Verified local memory engine in ${pRes.data.ttfcMs ?? 0} ms (${pRes.data.count ?? 0} notes indexed)`,
        receiptToken: tok
      }
      if (tok) {
        const vr = await fetch(`/v1/verify/${encodeURIComponent(tok)}`, {
          headers: { accept: 'application/json' }
        })
        if (vr.ok) {
          verifyResult = (await vr.json()) as VerifyReceiptPayload
        }
      }
      await onRefresh()
    } finally {
      busy = false
    }
  }
</script>

<section class="welcome-stage" data-testid="welcome-view">
  <header class="w-hd">
    <h1>Private memory across every AI app</h1>
    <p class="mut">
      Everything stays encrypted on your computer, syncs across your AI tools, and produces offline-verifiable receipts automatically.
    </p>
  </header>

  <div class="w-steps" role="tablist" aria-label="Onboarding steps">
    <button type="button" role="tab" class:on={step === 1} aria-selected={step === 1} onclick={() => (step = 1)}>
      1. Rescue memories
    </button>
    <button type="button" role="tab" class:on={step === 2} aria-selected={step === 2} onclick={() => (step = 2)}>
      2. Connect AI apps
    </button>
    <button type="button" role="tab" class:on={step === 3} aria-selected={step === 3} onclick={() => (step = 3)}>
      3. Verify first receipt
    </button>
  </div>

  {#if step === 1}
    <div class="w-pane" data-testid="welcome-step-1">
      <h2>Bring your existing notes and rules</h2>
      <p class="ink2">
        Scan local <code class="mono">~/.claude</code>, <code class="mono">AGENTS.md</code>, and <code class="mono">.cursor/rules</code> files in one click, or drop a ChatGPT / Claude export archive. Secrets are locked automatically.
      </p>

      <div class="w-actions">
        <button
          type="button"
          class="btn-pri"
          disabled={busy}
          data-testid="welcome-scan-btn"
          onclick={() => void scanLocalMemories()}
        >
          {busy ? 'Scanning…' : 'Scan local Claude, Cursor & AGENTS.md'}
        </button>

        <label class="file-btn">
          <input
            type="file"
            accept=".zip"
            onchange={(e) => {
              const f = e.currentTarget.files?.[0]
              if (f) void importZipFile(f)
              e.currentTarget.value = ''
            }}
          />
          <span>Upload ChatGPT or Claude .zip</span>
        </label>
      </div>

      {#if scanReport}
        <p class="ok num" data-testid="welcome-scan-report">
          Imported {scanReport.importedCount} {scanReport.importedCount === 1 ? 'note' : 'notes'}
          {#if scanReport.lockedCount > 0} · {scanReport.lockedCount} secrets auto-locked{/if}
        </p>
      {/if}

      <div class="w-foot">
        <button type="button" class="link-mut" onclick={onFinish}>Skip setup</button>
        <button type="button" class="btn-sec" onclick={() => (step = 2)}>Continue to AI apps →</button>
      </div>
    </div>
  {:else if step === 2}
    <div class="w-pane" data-testid="welcome-step-2">
      <h2>Connect your AI apps</h2>
      <p class="ink2">
        Detected <strong class="num">{detectedApps.length}</strong> AI {detectedApps.length === 1 ? 'tool' : 'tools'} on this computer. Connecting merges Nektar non-destructively into your existing configs.
      </p>

      {#if detectedApps.length > 0}
        <div class="app-summary-list">
          {#each detectedApps as app (app.id)}
            <div class="app-sum-row">
              <strong>{app.label}</strong>
              <span class:ok={app.docked} class:mut={!app.docked}>
                {app.docked ? 'Connected' : 'Ready to connect'}
              </span>
            </div>
          {/each}
        </div>
      {/if}

      <div class="w-actions">
        <button
          type="button"
          class="btn-pri"
          disabled={busy}
          data-testid="welcome-connect-all-btn"
          onclick={() => void connectAllDetected()}
        >
          {busy ? 'Connecting…' : undockedCount > 0 ? `Connect ${undockedCount} detected apps` : 'Verify connections'}
        </button>
      </div>

      <div class="w-foot">
        <button type="button" class="link-mut" onclick={() => (step = 1)}>← Back</button>
        <button type="button" class="btn-sec" onclick={() => (step = 3)}>Continue to receipt check →</button>
      </div>
    </div>
  {:else}
    <div class="w-pane" data-testid="welcome-step-3">
      <h2>Verify your first cryptographic receipt</h2>
      <p class="ink2">
        Run a live local recall and verify its tamper-evident receipt right now. Zero wallet setup required.
      </p>

      <div class="w-actions">
        <button
          type="button"
          class="btn-pri"
          disabled={busy}
          data-testid="welcome-verify-btn"
          onclick={() => void runFirstReceiptCheck()}
        >
          {busy ? 'Verifying…' : 'Verify first receipt'}
        </button>
      </div>

      {#if probeResult}
        <div class="verdict-box" class:ok={probeResult.ok} data-testid="welcome-verify-result">
          <strong>{probeResult.summary}</strong>
          {#if verifyResult?.receipt?.answer}
            <p class="ink2">“{verifyResult.receipt.answer}”</p>
          {/if}
        </div>
      {/if}

      <div class="w-foot">
        <button type="button" class="link-mut" onclick={() => (step = 2)}>← Back</button>
        <button type="button" class="btn-pri" data-testid="welcome-finish-btn" onclick={onFinish}>
          Open Spaces →
        </button>
      </div>
    </div>
  {/if}
</section>

<style>
  .welcome-stage {
    max-width: 680px;
    margin: 0 auto;
    padding: 2.5rem 1.4rem 4rem;
    display: flex;
    flex-direction: column;
    gap: 1.4rem;
  }
  .w-hd h1 {
    margin: 0 0 0.35rem;
    font-size: clamp(1.75rem, 3.2vw, 2.25rem);
    font-weight: 700;
    letter-spacing: -0.03em;
    line-height: 1.15;
  }
  .w-hd p {
    margin: 0;
    font-size: var(--text-body);
    line-height: 1.55;
    max-width: 60ch;
  }
  .w-steps {
    display: inline-flex;
    flex-wrap: wrap;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 9px;
    padding: 3px;
    gap: 3px;
  }
  .w-steps button {
    flex: 1;
    min-width: 150px;
    background: transparent;
    border: 0;
    border-radius: 7px;
    padding: 0.44rem 0.75rem;
    font-size: var(--text-sm);
    color: var(--mut);
    cursor: pointer;
    transition: background-color 140ms var(--ease), color 140ms var(--ease);
  }
  .w-steps button.on {
    background: var(--amber-soft);
    color: var(--ink);
    font-weight: 600;
  }
  .w-pane {
    padding-top: 0.5rem;
    display: flex;
    flex-direction: column;
    gap: 1rem;
  }
  .w-pane h2 {
    margin: 0;
    font-size: 20px;
    font-weight: 600;
    letter-spacing: -0.02em;
  }
  .w-pane p {
    margin: 0;
    font-size: var(--text-body);
    line-height: 1.58;
    max-width: 62ch;
  }
  .w-actions {
    display: flex;
    align-items: center;
    gap: 0.65rem;
    flex-wrap: wrap;
  }
  .app-summary-list {
    display: flex;
    flex-direction: column;
    border-top: 1px solid var(--line);
  }
  .app-sum-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 0.58rem 0;
    border-bottom: 1px solid var(--line);
    font-size: var(--text-sm);
  }
  .verdict-box {
    padding: 0.85rem 1rem;
    background: var(--surf);
    border-left: 3px solid var(--ok);
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
    font-size: var(--text-sm);
  }
  .w-foot {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    padding-top: 0.85rem;
    border-top: 1px solid var(--line);
  }
  .btn-pri {
    background: var(--amber);
    color: var(--on-amber);
    border: 0;
    border-radius: 8px;
    padding: 0.5rem 1rem;
    font-size: var(--text-sm);
    font-weight: 600;
    cursor: pointer;
  }
  .btn-pri:disabled {
    opacity: 0.55;
    cursor: default;
  }
  .btn-sec,
  .file-btn {
    display: inline-flex;
    align-items: center;
    background: transparent;
    color: var(--ink2);
    border: 1px solid var(--line2);
    border-radius: 8px;
    padding: 0.48rem 0.9rem;
    font-size: var(--text-sm);
    cursor: pointer;
    transition: border-color 140ms var(--ease), color 140ms var(--ease);
  }
  .btn-sec:hover,
  .file-btn:hover {
    border-color: var(--amber);
    color: var(--ink);
  }
  .file-btn input {
    display: none;
  }
  .link-mut {
    background: none;
    border: 0;
    padding: 0;
    color: var(--mut);
    font-size: var(--text-sm);
    cursor: pointer;
  }
  .num {
    font-variant-numeric: tabular-nums;
  }
  .ok {
    color: var(--ok);
  }
  .mut {
    color: var(--mut);
  }
  .ink2 {
    color: var(--ink2);
  }
</style>
