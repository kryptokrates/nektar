<script lang="ts">
  import type { Receipt, State, VerifyReceiptPayload } from '../lib/types'
  import { operatorJSON, postJSON } from '../lib/api'
  import { agoUnix, prettyMemoryName, shortHash } from '../lib/format'
  import ReceiptXRay from './ReceiptXRay.svelte'

  interface CapsuleVerifySummary {
    repo: string
    branch: string
    headCommit?: string
    localExists?: boolean
    verification: {
      ok: boolean
      commitsVerified: number
      treesVerified: number
      blobsVerified: number
      anchorsVerified: number
      settledAnchors: number
      reason?: string
    }
  }

  interface Props {
    s: State
    developerMode?: boolean
    initialVerifyToken?: string
    incomingReceiptFile?: File | null
    incomingCapsuleFile?: File | null
    onClearVerifyToken?: () => void
    onClearIncoming?: () => void
    onOpenSource?: (shard: string, seq?: number) => void
    onRefresh: () => Promise<void>
    onToast: (msg: string, isErr?: boolean) => void
  }

  let {
    s,
    developerMode = false,
    initialVerifyToken = '',
    incomingReceiptFile = null,
    incomingCapsuleFile = null,
    onClearVerifyToken,
    onClearIncoming,
    onOpenSource,
    onRefresh,
    onToast
  }: Props = $props()

  let inputText = $state('')
  let busy = $state(false)
  let activePayload = $state<VerifyReceiptPayload | null>(null)
  let activeToken = $state('')
  let tamperOriginal = $state<VerifyReceiptPayload | null>(null)
  let tamperSummary = $state<{ before: string; after: string } | null>(null)
  let capsuleSummary = $state<{ summary: CapsuleVerifySummary; base64: string; fileName: string } | null>(null)
  let importingCapsule = $state(false)

  function arrayBufferToBase64(buf: ArrayBuffer): string {
    const bytes = new Uint8Array(buf)
    const chunk = 0x8000
    let binary = ''
    for (let i = 0; i < bytes.length; i += chunk) {
      binary += String.fromCharCode(...bytes.subarray(i, i + chunk))
    }
    return btoa(binary)
  }

  async function verifyTokenOrJson(rawInput: string) {
    const clean = rawInput.trim()
    if (!clean || busy) return
    busy = true
    tamperOriginal = null
    tamperSummary = null
    capsuleSummary = null
    try {
      if (clean.startsWith('{')) {
        let parsed: Record<string, unknown>
        try {
          parsed = JSON.parse(clean) as Record<string, unknown>
        } catch {
          activeToken = ''
          activePayload = {
            ok: false,
            verdict: 'red',
            reason: 'Malformed .receipt.json file: invalid JSON syntax.'
          }
          return
        }
        const res = await postJSON<VerifyReceiptPayload>('/v1/verify/bundle', parsed)
        activeToken = res.data.receiptToken || (res.data.receipt?.token ?? '')
        activePayload = res.data
        return
      }

      // Extract nektarr1.* token if pasted inside a receipt footer block
      const tokMatch = clean.match(/nektarr1\.[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*/)
      const tok = tokMatch ? tokMatch[0] : clean
      activeToken = tok
      const r = await fetch(`/v1/verify/${encodeURIComponent(tok)}`, {
        headers: { accept: 'application/json' }
      })
      const data = (await r.json().catch(() => ({}))) as VerifyReceiptPayload
      if (!r.ok && !data.verdict) {
        data.ok = false
        data.verdict = 'red'
        data.reason = data.error || data.reason || 'invalid receipt encoding'
      }
      activePayload = data
    } finally {
      busy = false
    }
  }

  async function inspectFile(file: File) {
    if (busy) return
    const low = file.name.toLowerCase()
    if (low.endsWith('.nkt')) {
      busy = true
      tamperOriginal = null
      tamperSummary = null
      activePayload = null
      try {
        const buf = await file.arrayBuffer()
        const b64 = arrayBufferToBase64(buf)
        const res = await operatorJSON<CapsuleVerifySummary>(
          'POST',
          '/v1/capsules/inspect',
          { capsuleBase64: b64 },
          'Verify .nkt Memory Pack'
        )
        if (!res || !res.ok) {
          onToast(res?.data?.error ?? 'Could not verify .nkt Memory Pack', true)
          return
        }
        capsuleSummary = { summary: res.data, base64: b64, fileName: file.name }
      } finally {
        busy = false
      }
      return
    }

    const text = await file.text()
    inputText = file.name
    await verifyTokenOrJson(text)
  }

  async function importVerifiedCapsule() {
    if (!capsuleSummary || importingCapsule) return
    importingCapsule = true
    try {
      const res = await operatorJSON<{ ok?: boolean; repo?: string; error?: string }>(
        'POST',
        '/v1/capsules/import',
        { capsuleBase64: capsuleSummary.base64 },
        'Import verified Memory Pack'
      )
      if (!res || !res.ok) {
        onToast(res?.data?.error ?? 'Could not import Memory Pack', true)
        return
      }
      onToast(`Imported ${prettyMemoryName(res.data.repo || capsuleSummary.summary.repo)} into Spaces`)
      await onRefresh()
    } finally {
      importingCapsule = false
    }
  }

  function simulateTamper() {
    if (!activePayload || tamperOriginal) return
    tamperOriginal = activePayload
    const origAnswer =
      activePayload.receipt?.answer ||
      activePayload.sources?.[0]?.snippet ||
      'Verified statement'
    let mutated = origAnswer
    const numMatch = origAnswer.match(/\$?\d+/)
    if (numMatch) {
      const origNum = numMatch[0]
      const nextNum = origNum.startsWith('$')
        ? `$${Number(origNum.slice(1)) + 4500}`
        : String(Number(origNum) + 1)
      mutated = origAnswer.replace(origNum, nextNum)
      tamperSummary = { before: origNum, after: nextNum }
    } else {
      mutated = `${origAnswer} [altered]`
      tamperSummary = { before: origAnswer.slice(0, 36), after: mutated.slice(0, 46) }
    }
    activePayload = {
      ...activePayload,
      ok: false,
      verdict: 'red',
      reason: 'Signature & Merkle leaf mismatch: answer text was altered after notarization.',
      receipt: {
        ...(activePayload.receipt ?? {}),
        answer: mutated
      }
    }
  }

  function undoTamper() {
    if (!tamperOriginal) return
    activePayload = tamperOriginal
    tamperOriginal = null
    tamperSummary = null
  }

  let autoLoadedInitial = false
  $effect(() => {
    if (incomingReceiptFile) {
      const f = incomingReceiptFile
      onClearIncoming?.()
      void inspectFile(f)
      return
    }
    if (incomingCapsuleFile) {
      const f = incomingCapsuleFile
      onClearIncoming?.()
      void inspectFile(f)
      return
    }
    if (initialVerifyToken) {
      const tok = initialVerifyToken
      inputText = tok
      onClearVerifyToken?.()
      void verifyTokenOrJson(tok)
      return
    }
    if (!autoLoadedInitial && !activePayload && !capsuleSummary) {
      const firstTok = (s.receipts?.list ?? []).find((r) => Boolean(r.token))?.token
      if (firstTok) {
        autoLoadedInitial = true
        inputText = firstTok
        void verifyTokenOrJson(firstTok)
      }
    }
  })

  const recentReceipts = $derived<Receipt[]>((s.receipts?.list ?? []).filter((r) => Boolean(r.token)).slice(0, 8))
</script>

<section class="verify-stage" data-testid="verify-view">
  <header class="v-hd">
    <h1>Verify receipt or Memory Pack</h1>
    <p class="mut">
      Drop a standalone <code class="mono">.receipt.json</code> proof, a <code class="mono">.nkt</code> Memory Pack, or paste a <code class="mono">nektarr1.*</code> code to check integrity and BSV notarization.
    </p>
  </header>

  <form
    class="v-form"
    onsubmit={(e) => {
      e.preventDefault()
      void verifyTokenOrJson(inputText)
    }}
  >
    <div class="v-bar">
      <input
        id="verify-input"
        type="text"
        class="v-in mono"
        bind:value={inputText}
        placeholder="Paste nektarr1.* proof code or .receipt.json…"
        aria-label="Proof code or JSON"
      />
      <label class="file-btn">
        <input
          type="file"
          accept=".json,.nkt,application/json"
          onchange={(e) => {
            const f = e.currentTarget.files?.[0]
            if (f) void inspectFile(f)
            e.currentTarget.value = ''
          }}
        />
        <span>Choose file</span>
      </label>
      <button type="submit" class="btn-pri" disabled={busy || !inputText.trim()}>
        {busy ? 'Checking…' : 'Check proof'}
      </button>
    </div>
  </form>

  {#if capsuleSummary}
    {@const rep = capsuleSummary.summary.verification}
    <div class="cap-verdict" class:ok={rep.ok} class:bad={!rep.ok} data-testid="capsule-verify-card">
      <div class="cv-top">
        <div>
          <h2>
            {rep.ok ? 'Verified Memory Pack' : 'Tampered or invalid Memory Pack'} · {prettyMemoryName(capsuleSummary.summary.repo)}
          </h2>
          <p class="mut num">
            {rep.commitsVerified} commits · {rep.treesVerified} trees · {rep.blobsVerified} notes · {rep.anchorsVerified} anchors checked
            {#if capsuleSummary.summary.headCommit}
              · head <code class="mono">{shortHash(capsuleSummary.summary.headCommit, 8, 6)}</code>
            {/if}
          </p>
          {#if rep.reason}
            <p class="bad">{rep.reason}</p>
          {/if}
        </div>
        {#if rep.ok}
          <button
            type="button"
            class="btn-pri"
            disabled={importingCapsule}
            onclick={() => void importVerifiedCapsule()}
          >
            {importingCapsule ? 'Importing…' : 'Import into Spaces'}
          </button>
        {/if}
      </div>
    </div>
  {/if}

  {#if activePayload}
    <div class="tamper-row">
      {#if tamperOriginal && tamperSummary}
        <div class="tamper-banner" data-testid="tamper-demo-banner">
          <span>
            <strong>Simulated 1-byte tamper rejected</strong> · Before: <code class="mono">{tamperSummary.before}</code> · Fake edit: <code class="mono">{tamperSummary.after}</code>
          </span>
          <button type="button" class="link-btn" onclick={undoTamper}>Undo fake edit</button>
        </div>
      {:else if activePayload.ok !== false && activePayload.verdict !== 'red'}
        <div class="tamper-hint">
          <span class="mut">Want to see what happens if a single character is changed after notarization?</span>
          <button type="button" class="link-btn" onclick={simulateTamper}>Simulate a fake edit</button>
        </div>
      {/if}
    </div>

    <ReceiptXRay
      data={activePayload}
      token={activeToken}
      network={s.network}
      {developerMode}
      stampAnimate={true}
      {onOpenSource}
      onOpenMemory={onOpenSource}
      {onRefresh}
      {onToast}
    />
  {/if}

  {#if recentReceipts.length > 0}
    <section class="recent-sec" aria-label="Recent local proofs">
      <h2>Recent proofs</h2>
      <div class="recent-list">
        {#each recentReceipts as r (`${r.seq}:${r.token ?? ''}`)}
          <button
            type="button"
            class="rec-row"
            class:active={r.token === activeToken}
            onclick={() => {
              if (r.token) {
                inputText = r.token
                void verifyTokenOrJson(r.token)
              }
            }}
          >
            <span class="rec-main">
              <strong>{r.answer ? r.answer.slice(0, 84) : (r.shards ?? []).map(prettyMemoryName).join(', ') || 'Grounded proof'}</strong>
              {#if r.answer && r.answer.length > 84}<span>…</span>{/if}
            </span>
            <span class="rec-meta mut num">
              {#if (r.shards ?? []).length > 0}
                <span>{(r.shards ?? []).map(prettyMemoryName).join(', ')}</span>
                <span aria-hidden="true">·</span>
              {/if}
              <span>{r.anchored ? '✓ Notarized' : 'Local'}</span>
              {#if r.at}
                <span aria-hidden="true">·</span>
                <span>{agoUnix(r.at)}</span>
              {/if}
            </span>
          </button>
        {/each}
      </div>
    </section>
  {/if}
</section>

<style>
  .verify-stage {
    max-width: 880px;
    margin: 0 auto;
    padding: 1.75rem 1.4rem 3.5rem;
    display: flex;
    flex-direction: column;
    gap: 1.15rem;
  }
  .v-hd h1 {
    margin: 0 0 0.25rem;
    font-size: 24px;
    font-weight: 700;
    letter-spacing: -0.025em;
  }
  .v-hd p {
    margin: 0;
    font-size: var(--text-body);
    max-width: 65ch;
    line-height: 1.55;
  }
  .v-form {
    display: flex;
    flex-direction: column;
  }
  .v-bar {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    flex-wrap: wrap;
  }
  .v-in {
    flex: 1;
    min-width: 220px;
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: 8px;
    color: var(--ink);
    padding: 0.55rem 0.8rem;
    font-size: var(--text-sm);
  }
  .v-in:focus-visible {
    outline: none;
    border-color: var(--amber);
  }
  .file-btn {
    display: inline-flex;
    align-items: center;
    background: transparent;
    border: 1px solid var(--line2);
    border-radius: 8px;
    padding: 0.52rem 0.85rem;
    color: var(--ink2);
    font-size: var(--text-sm);
    cursor: pointer;
    transition: border-color 140ms var(--ease), color 140ms var(--ease);
  }
  .file-btn:hover {
    border-color: var(--amber);
    color: var(--ink);
  }
  .file-btn input {
    display: none;
  }
  .btn-pri {
    background: var(--amber);
    color: var(--on-amber);
    border: 0;
    border-radius: 8px;
    padding: 0.54rem 1rem;
    font-size: var(--text-sm);
    font-weight: 600;
    cursor: pointer;
  }
  .btn-pri:disabled {
    opacity: 0.55;
    cursor: default;
  }
  .cap-verdict {
    padding: 1rem 1.15rem;
    background: var(--surf);
    border: 1px solid var(--line);
    border-left: 3px solid var(--ok);
    border-radius: 10px;
  }
  .cap-verdict.bad {
    border-left-color: var(--bad);
  }
  .cv-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 1rem;
    flex-wrap: wrap;
  }
  .cv-top h2 {
    margin: 0 0 0.25rem;
    font-size: 17px;
    font-weight: 600;
  }
  .cv-top p {
    margin: 0;
    font-size: var(--text-sm);
  }
  .tamper-row {
    display: flex;
    flex-direction: column;
  }
  .tamper-banner {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    flex-wrap: wrap;
    padding: 0.6rem 0.85rem;
    background: var(--bad-soft);
    border-left: 2px solid var(--bad);
    color: var(--ink);
    font-size: var(--text-sm);
  }
  .tamper-hint {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    flex-wrap: wrap;
    font-size: var(--text-sm);
  }
  .link-btn {
    background: none;
    border: 0;
    padding: 0;
    color: var(--amber);
    font-size: var(--text-sm);
    font-weight: 600;
    cursor: pointer;
  }
  .link-btn:hover {
    text-decoration: underline;
  }
  .recent-sec {
    margin-top: 0.75rem;
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
  }
  .recent-sec h2 {
    margin: 0;
    font-size: 16px;
    font-weight: 600;
  }
  .recent-list {
    display: flex;
    flex-direction: column;
    border-top: 1px solid var(--line);
  }
  .rec-row {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.85rem;
    flex-wrap: wrap;
    width: 100%;
    text-align: left;
    background: transparent;
    border: 0;
    border-bottom: 1px solid var(--line);
    padding: 0.68rem 0.25rem;
    color: var(--ink);
    cursor: pointer;
    transition: background-color 140ms var(--ease);
  }
  .rec-row:hover,
  .rec-row.active {
    background: var(--surf);
  }
  .rec-main {
    font-size: var(--text-body);
    min-width: 0;
  }
  .rec-meta {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    font-size: var(--text-sm);
  }
  .num {
    font-variant-numeric: tabular-nums;
  }
  .mut {
    color: var(--mut);
  }
  .bad {
    color: var(--bad);
  }
</style>
