<script lang="ts">
  import {
    verifyAuditBundleHTTP,
    verifyInstanceDAGHTTP,
    verifyLawBookZipHTTP,
    verifyReceiptTokenHTTP
  } from '../lib/judgeApi'

  interface Props {
    initialToken?: string
    initialBundleJSON?: string
    onToast: (msg: string, tone?: 'ok' | 'err') => void
  }

  let { initialToken = '', initialBundleJSON = '', onToast }: Props = $props()

  let mode = $state<'bundle' | 'lawbook' | 'instance' | 'token'>('bundle')
  let bundleText = $state('')
  let instanceText = $state('')
  let tokenText = $state('')
  let zipBase64 = $state('')
  let zipFileName = $state('')
  let replayQuery = $state('')
  let expectedPub = $state('')
  let busy = $state(false)
  let output = $state<Record<string, unknown> | null>(null)
  let errMsg = $state('')

  $effect(() => {
    if (initialBundleJSON) {
      bundleText = initialBundleJSON
      mode = 'bundle'
    }
  })

  $effect(() => {
    if (initialToken) {
      tokenText = initialToken
      mode = 'token'
    }
  })

  async function onPickFile(e: Event) {
    const file = (e.currentTarget as HTMLInputElement).files?.[0]
    if (!file) return
    if (file.name.endsWith('.zip')) {
      mode = 'lawbook'
      zipFileName = file.name
      const buf = new Uint8Array(await file.arrayBuffer())
      let bin = ''
      for (let i = 0; i < buf.length; i++) bin += String.fromCharCode(buf[i])
      zipBase64 = btoa(bin)
      onToast(`Loaded Law Book archive ${file.name} (${buf.length} bytes)`, 'ok')
    } else {
      mode = 'bundle'
      bundleText = await file.text()
      onToast(`Loaded ${file.name}`, 'ok')
    }
  }

  async function runVerify() {
    busy = true
    errMsg = ''
    output = null
    try {
      if (mode === 'bundle') {
        const parsed = JSON.parse(bundleText) as Record<string, unknown>
        output = await verifyAuditBundleHTTP(parsed)
      } else if (mode === 'lawbook') {
        if (!zipBase64) throw new Error('Select a signed .zip Law Book archive first')
        output = await verifyLawBookZipHTTP(zipBase64, replayQuery.trim(), expectedPub.trim())
      } else if (mode === 'instance') {
        const parsed = JSON.parse(instanceText) as Record<string, unknown>
        output = await verifyInstanceDAGHTTP(parsed)
      } else {
        output = await verifyReceiptTokenHTTP(tokenText.trim())
      }
      const ok = Boolean(output?.ok)
      onToast(ok ? 'Cryptographic verification PASSED' : 'Verification FAILED', ok ? 'ok' : 'err')
    } catch (e) {
      errMsg = e instanceof Error ? e.message : String(e)
      onToast(errMsg, 'err')
    } finally {
      busy = false
    }
  }
</script>

<section class="page">
  <div class="panel">
    <div class="hdr-row">
      <h2>Zero-Trust Cryptographic Verifier (Canonical <code>mangle-go</code>)</h2>
      <div class="seg">
        <button class:active={mode === 'bundle'} onclick={() => (mode = 'bundle')}>.receipt.json</button>
        <button class:active={mode === 'lawbook'} onclick={() => (mode = 'lawbook')}>Law Book .zip</button>
        <button class:active={mode === 'instance'} onclick={() => (mode = 'instance')}>InstanceDAG .json</button>
        <button class:active={mode === 'token'} onclick={() => (mode = 'token')}>nektarr1.* Token</button>
      </div>
    </div>

    <p class="hint">
      Verifies cryptographic selective disclosure proofs, per-tier ABox negation &amp; epoch-range proofs,
      v2 PolicyDAG forbid-completeness, Output Compiler spans, and independent <code>UNPROVABLE</code> Law Book <code>.zip</code> replay.
    </p>

    <div class="file-row">
      <input type="file" accept=".json,.zip" onchange={onPickFile} />
      {#if zipFileName}
        <span class="fn">{zipFileName}</span>
      {/if}
    </div>

    {#if mode === 'bundle'}
      <textarea rows="8" class="mono" bind:value={bundleText} placeholder="Paste standalone .receipt.json AuditBundle..."></textarea>
    {:else if mode === 'lawbook'}
      <div class="row2">
        <label class="fld">
          <span>Replay Query Atom (optional — independently verifies PROVEN or UNPROVABLE offline!)</span>
          <input class="mono" bind:value={replayQuery} placeholder='can_spend("agent-1", "eur", 9000)' />
        </label>
        <label class="fld">
          <span>Expected Issuer PubKey Hex (optional pin)</span>
          <input class="mono" bind:value={expectedPub} placeholder="02..." />
        </label>
      </div>
    {:else if mode === 'instance'}
      <textarea rows="8" class="mono" bind:value={instanceText} placeholder="Paste portable InstanceDAG JSON bundle (§17)..."></textarea>
    {:else}
      <input class="mono" bind:value={tokenText} placeholder="nektarr1..." />
    {/if}

    <button class="btn-pri" disabled={busy} onclick={runVerify}>
      {busy ? 'Verifying...' : 'Verify Proof Artifact'}
    </button>

    {#if errMsg}
      <div class="err-box">{errMsg}</div>
    {/if}

    {#if output}
      <div class="res-box" class:ok={Boolean(output.ok)} class:bad={!Boolean(output.ok)}>
        <div class="res-head">
          <strong>{output.ok ? 'VERIFIED ✓' : 'REJECTED ✗'}</strong>
          {#if output.adjudicationVerdict || output.verdict}
            <span class="badge">{String(output.adjudicationVerdict || output.verdict)}</span>
          {/if}
          {#if output.handleVerified}
            <span class="badge">bfinger SPV ✓ {String(output.signerHandle || '')}</span>
          {/if}
          {#if output.authzReceiptVerified}
            <span class="badge">azr\x01 Authz ✓</span>
          {/if}
          {#if output.compiledOutputVerified}
            <span class="badge">§18 OutputDAG ✓</span>
          {/if}
          {#if output.partiallyRedacted}
            <span class="badge warn">PARTIALLY_REDACTED_ATTESTATION</span>
          {:else if output.attestationOnly}
            <span class="badge warn">ATTESTATION ONLY — PAIR WITH .ZIP FOR REPLAY</span>
          {/if}
        </div>
        <pre class="mono">{JSON.stringify(output, null, 2)}</pre>
      </div>
    {/if}
  </div>
</section>

<style>
  .page {
    display: flex;
    flex-direction: column;
    gap: 1rem;
    max-width: 1220px;
    margin: 0 auto;
    padding: 1.25rem;
  }
  .panel {
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 12px;
    padding: 1rem 1.15rem;
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
  }
  .hdr-row {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 0.75rem;
    flex-wrap: wrap;
  }
  h2 {
    margin: 0;
    font-size: 0.96rem;
    color: var(--ink);
  }
  .hint {
    margin: 0;
    font-size: 0.82rem;
    color: var(--mut);
  }
  .seg {
    display: inline-flex;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 2px;
  }
  .seg button {
    border: 0;
    background: transparent;
    color: var(--mut);
    font-size: 0.76rem;
    font-weight: 600;
    padding: 0.3rem 0.65rem;
    border-radius: 6px;
    cursor: pointer;
  }
  .seg button.active {
    background: var(--amber-soft-hi);
    color: var(--amber-ink);
  }
  .file-row {
    display: flex;
    align-items: center;
    gap: 0.75rem;
  }
  .fn {
    font-size: 0.8rem;
    color: var(--amber-hi);
  }
  .row2 {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 0.65rem;
  }
  .fld {
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
    font-size: 0.76rem;
    color: var(--mut);
  }
  input,
  textarea {
    background: var(--code-bg);
    color: var(--ink);
    border: 1px solid var(--line2);
    border-radius: 8px;
    padding: 0.45rem 0.6rem;
    font-size: 0.84rem;
  }
  .mono {
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
    font-size: 0.8rem;
  }
  .btn-pri {
    align-self: flex-start;
    border: 1px solid var(--amber-line);
    background: var(--amber);
    color: var(--on-amber);
    border-radius: 8px;
    font-size: 0.83rem;
    font-weight: 700;
    padding: 0.5rem 1rem;
    cursor: pointer;
  }
  .err-box {
    background: var(--bad-soft);
    border: 1px solid var(--bad-line);
    color: var(--bad-ink);
    padding: 0.65rem 0.9rem;
    border-radius: 8px;
    font-size: 0.83rem;
  }
  .res-box {
    border-radius: 10px;
    padding: 0.85rem 1rem;
    border: 1px solid var(--line2);
    background: var(--code-bg);
  }
  .res-box.ok {
    border-color: var(--ok-line);
  }
  .res-box.bad {
    border-color: var(--bad-line);
  }
  .res-head {
    display: flex;
    align-items: center;
    gap: 0.6rem;
    margin-bottom: 0.5rem;
    flex-wrap: wrap;
  }
  .badge {
    font-size: 0.7rem;
    font-weight: 700;
    padding: 0.16rem 0.5rem;
    border-radius: 999px;
    background: var(--surf2);
    color: var(--ink);
  }
  .badge.warn {
    background: var(--amber-soft);
    color: var(--amber-ink);
  }
  pre {
    margin: 0;
    max-height: 360px;
    overflow: auto;
    color: var(--code-ink);
    white-space: pre-wrap;
  }
</style>
