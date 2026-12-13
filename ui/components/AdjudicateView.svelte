<script lang="ts">
  import { runAdjudicate, type AdjudicateResponse, type DerivationStep } from '../lib/judgeApi'
  import { shortHash } from '../lib/format'

  interface Props {
    ledger: string
    onSendToVerify: (bundleJSON: string) => void
    onToast: (msg: string, tone?: 'ok' | 'err') => void
  }

  let { ledger, onSendToVerify, onToast }: Props = $props()

  let queryAtom = $state(`can_spend("agent-1", "eur", 4500)`)
  let prohibitionQuery = $state('')
  let atAnchorStr = $state('')
  let maxDisclosedTierStr = $state('')
  let keyRingText = $state('')
  let planText = $state('')
  let busy = $state(false)
  let result = $state<AdjudicateResponse | null>(null)
  let errMsg = $state('')

  async function executeAdjudicate() {
    busy = true
    errMsg = ''
    try {
      let keyRing: Record<string, unknown> | undefined
      if (keyRingText.trim()) {
        keyRing = JSON.parse(keyRingText) as Record<string, unknown>
      }
      let presentationPlan: Record<string, unknown> | undefined
      if (planText.trim()) {
        presentationPlan = JSON.parse(planText) as Record<string, unknown>
      }
      const atAnchor = atAnchorStr.trim() !== '' ? Number.parseInt(atAnchorStr.trim(), 10) : undefined
      const maxDisclosedTier =
        maxDisclosedTierStr.trim() !== '' ? Number.parseInt(maxDisclosedTierStr.trim(), 10) : undefined
      result = await runAdjudicate({
        shard: ledger,
        queryAtom: queryAtom.trim(),
        prohibitionQueryAtom: prohibitionQuery.trim() || undefined,
        atAnchor: atAnchor !== undefined && !Number.isNaN(atAnchor) ? atAnchor : undefined,
        maxDisclosedTier:
          maxDisclosedTier !== undefined && !Number.isNaN(maxDisclosedTier) ? maxDisclosedTier : undefined,
        keyRing,
        presentationPlan
      })
      onToast(`Verdict: ${result.verdict}`, result.verdict === 'PROVEN' ? 'ok' : 'err')
    } catch (e) {
      errMsg = e instanceof Error ? e.message : String(e)
      onToast(errMsg, 'err')
    } finally {
      busy = false
    }
  }

  function downloadReceipt() {
    if (!result?.bundle) return
    const blob = new Blob([JSON.stringify(result.bundle, null, 2)], { type: 'application/json' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = `nektar-${result.shard}-${result.verdict.toLowerCase()}.receipt.json`
    a.click()
    URL.revokeObjectURL(url)
  }

  function flattenStep(step: DerivationStep, depth = 0): Array<{ depth: number; label: string; meta: string; negated?: boolean }> {
    const rows: Array<{ depth: number; label: string; meta: string; negated?: boolean }> = [
      {
        depth,
        label: step.derivedAtom,
        meta: step.ruleText ? `Rule: ${step.ruleText}` : `RuleHash: ${shortHash(step.ruleHash)}`
      }
    ]
    for (const p of step.premises ?? []) {
      if (p.step) {
        rows.push(...flattenStep(p.step, depth + 1))
      } else {
        rows.push({
          depth: depth + 1,
          label: p.negated ? `!${p.atom}` : p.atom,
          meta: p.negated
            ? 'Stratified Negation (ABox non-membership verified)'
            : p.factRef
              ? `Committed Fact ${p.factRef.shard}#${p.factRef.seq} · HDP ${shortHash(p.factHdp || '')}`
              : 'Committed Ground Atom',
          negated: p.negated
        })
      }
    }
    return rows
  }
</script>

<section class="page">
  <div class="panel">
    <h2>Formal Adjudication Workbench — Ledger: <code>{ledger}</code></h2>
    <p class="hint">
      Pure keyless CLKA/GGM evaluation via canonical <code>mangle-go</code>. Returns strictly
      <strong>PROVEN</strong>, <strong>DENIED</strong>, or hard <strong>UNPROVABLE</strong> silence — zero neural guessing.
    </p>

    <div class="row2">
      <label class="fld">
        <span>Formal Ground Query Atom</span>
        <input class="mono" bind:value={queryAtom} placeholder='can_spend("agent-1", "eur", 4500)' />
      </label>
      <label class="fld">
        <span>Prohibition Query Atom (optional → emits DENIED proof)</span>
        <input class="mono" bind:value={prohibitionQuery} placeholder='revoked("agent-1")' />
      </label>
    </div>

    <div class="row3">
      <label class="fld">
        <span>Historical Checkpoint AtAnchor (optional)</span>
        <input type="number" min="0" bind:value={atAnchorStr} placeholder="latest" />
      </label>
      <label class="fld">
        <span>MaxDisclosedTier (optional → seals higher-tier premises)</span>
        <input type="number" min="0" max="100" bind:value={maxDisclosedTierStr} placeholder="unrestricted" />
      </label>
      <label class="fld">
        <span>Caller Signed GGM KeyRing JSON (optional)</span>
        <textarea rows="2" class="mono" bind:value={keyRingText} placeholder="Leave blank for operator KeyRing..."></textarea>
      </label>
      <label class="fld">
        <span>External LLM PresentationPlan JSON (optional — tested via Output Compiler)</span>
        <textarea rows="2" class="mono" bind:value={planText} placeholder={'{"sections":[...]}'}></textarea>
      </label>
    </div>

    <div class="btn-row">
      <button class="btn-pri" disabled={busy} onclick={executeAdjudicate}>
        {busy ? 'Adjudicating...' : 'Run Deterministic Adjudicate'}
      </button>
      {#if result?.bundle}
        <button class="btn-sec" onclick={downloadReceipt}>Download .receipt.json</button>
        <button class="btn-sec" onclick={() => onSendToVerify(JSON.stringify(result?.bundle, null, 2))}>
          Inspect in Verify Tab →
        </button>
      {/if}
    </div>

    {#if errMsg}
      <div class="err-box">{errMsg}</div>
    {/if}
  </div>

  {#if result}
    <div
      class="verdict-banner"
      class:proven={result.verdict === 'PROVEN'}
      class:denied={result.verdict === 'DENIED'}
      class:unprovable={result.verdict === 'UNPROVABLE'}
    >
      <div class="v-head">
        <span class="v-tag">{result.verdict}</span>
        <code class="v-query">{result.queryAtom}</code>
        {#if result.partiallyRedacted}
          <span class="mode-pill fallback">PARTIALLY_REDACTED_ATTESTATION</span>
        {/if}
        {#if result.authzReceipt}
          <span class="mode-pill">azr\x01 {result.authzReceipt.decision} ✓</span>
        {/if}
      </div>
      <div class="v-meta">
        <span>PostStateRoot q_i: <code>{shortHash(result.transition.postStateRoot)}</code></span>
        <span>DerivationDigest H(Π): <code>{shortHash(result.derivationDigest)}</code></span>
        <span>ClearanceRoot K: <code>{shortHash(result.clearanceRoot)}</code></span>
        {#if result.derivedTier !== undefined}
          <span>DerivedTier: <code>L{result.derivedTier}</code></span>
        {/if}
      </div>
      {#if result.attestationOnly}
        <div class="honesty-callout">
          <strong>Honesty Notice:</strong> {result.honestyNote}
        </div>
      {/if}
    </div>

    {#if result.compiledOutput}
      <div class="panel">
        <div class="comp-hdr">
          <h2>Output-as-a-Compiler Spans (Visual Truth vs Phrasing Separation)</h2>
          <span class="mode-pill" class:fallback={result.compiledOutput.mode === 'deterministic_fallback'}>
            {result.compiledOutput.mode}
          </span>
        </div>
        {#if result.compiledOutput.fallbackReason}
          <p class="fallback-note">
            Untrusted external LLM plan discarded deterministically: <code>{result.compiledOutput.fallbackReason}</code>
          </p>
        {/if}
        <div class="spans">
          {#each result.compiledOutput.spans as sp}
            {#if sp.kind === 'verified_fact'}
              <div class="span-fact">
                <span class="badge-ok">VERIFIED FACT ✓</span>
                <span class="fact-text">{sp.text}</span>
                <span class="fact-meta">
                  {sp.evidenceRef || sp.assertionId} · tmpl {sp.templateId} · hash {shortHash(sp.assertionHash || '')}
                </span>
              </div>
            {:else}
              <div class="span-glue">
                <span class="badge-glue">NON-EVIDENTIAL GLUE</span>
                <em>{sp.text}</em>
              </div>
            {/if}
          {/each}
        </div>
        {#if result.compiledOutput.outputDag}
          <div class="v-meta">
            <span>§18 OutputDAG: <code>{result.compiledOutput.outputDag.nodes.length}</code> node(s) · <code>{result.compiledOutput.outputDag.edges?.length ?? 0}</code> topological edge(s)</span>
            <span>Terminal: <code>{result.compiledOutput.outputDag.terminalNodeId}</code></span>
            {#if result.compiledOutput.outputDag.signatureHex}
              <span>Terminal ECDSA σ_i: <code>{shortHash(result.compiledOutput.outputDag.signatureHex)}</code> ✓</span>
            {/if}
          </div>
        {/if}
      </div>
    {/if}

    {#if result.proof}
      <div class="panel">
        <h2>Formal Derivation Proof Tree (Π)</h2>
        <div class="tree">
          {#each flattenStep(result.proof) as row}
            <div class="tree-row" style={`margin-left: ${row.depth * 18}px`} class:neg={row.negated}>
              <code class="atom">{row.label}</code>
              <span class="tmeta">{row.meta}</span>
            </div>
          {/each}
        </div>
      </div>
    {/if}
  {/if}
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
  .row2 {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 0.65rem;
  }
  .row3 {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(210px, 1fr));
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
  .btn-row {
    display: flex;
    gap: 0.55rem;
    flex-wrap: wrap;
  }
  .btn-pri,
  .btn-sec {
    border-radius: 8px;
    font-size: 0.83rem;
    font-weight: 600;
    padding: 0.5rem 0.95rem;
    cursor: pointer;
  }
  .btn-pri {
    border: 1px solid var(--amber-line);
    background: var(--amber);
    color: var(--on-amber);
  }
  .btn-sec {
    border: 1px solid var(--line2);
    background: var(--surf2);
    color: var(--ink2);
  }
  .err-box {
    background: var(--bad-soft);
    border: 1px solid var(--bad-line);
    color: var(--bad-ink);
    padding: 0.65rem 0.9rem;
    border-radius: 8px;
    font-size: 0.83rem;
  }
  .verdict-banner {
    border-radius: 12px;
    padding: 1rem 1.2rem;
    display: flex;
    flex-direction: column;
    gap: 0.55rem;
    border: 1px solid var(--line2);
  }
  .verdict-banner.proven {
    background: var(--ok-soft);
    border-color: var(--ok-line);
  }
  .verdict-banner.denied {
    background: var(--bad-soft);
    border-color: var(--bad-line);
  }
  .verdict-banner.unprovable {
    background: var(--amber-soft);
    border-color: var(--amber-line);
  }
  .v-head {
    display: flex;
    align-items: center;
    gap: 0.75rem;
    flex-wrap: wrap;
  }
  .v-tag {
    font-size: 0.88rem;
    font-weight: 800;
    letter-spacing: 0.08em;
    padding: 0.25rem 0.65rem;
    border-radius: 6px;
    background: var(--bg-deep);
    color: var(--ink);
  }
  .v-query {
    font-size: 0.92rem;
    color: var(--ink);
  }
  .v-meta {
    display: flex;
    flex-wrap: wrap;
    gap: 1.1rem;
    font-size: 0.76rem;
    color: var(--mut);
  }
  .honesty-callout {
    font-size: 0.8rem;
    color: var(--amber-ink);
    background: rgb(0 0 0 / 18%);
    padding: 0.5rem 0.7rem;
    border-radius: 8px;
  }
  .comp-hdr {
    display: flex;
    align-items: center;
    justify-content: space-between;
  }
  .mode-pill {
    font-size: 0.72rem;
    font-weight: 700;
    padding: 0.2rem 0.55rem;
    border-radius: 999px;
    background: var(--ok-soft);
    color: var(--ok-ink);
    border: 1px solid var(--ok-line);
  }
  .mode-pill.fallback {
    background: var(--amber-soft);
    color: var(--amber-ink);
    border-color: var(--amber-line);
  }
  .fallback-note {
    margin: 0;
    font-size: 0.8rem;
    color: var(--amber-hi);
  }
  .spans {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
  }
  .span-fact {
    background: var(--ok-soft);
    border: 1px solid var(--ok-line);
    border-radius: 8px;
    padding: 0.65rem 0.85rem;
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
  }
  .badge-ok {
    font-size: 0.65rem;
    font-weight: 800;
    letter-spacing: 0.07em;
    color: var(--ok);
  }
  .fact-text {
    font-size: 0.95rem;
    font-weight: 600;
    color: var(--ink);
  }
  .fact-meta {
    font-size: 0.72rem;
    color: var(--mut);
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  }
  .span-glue {
    background: var(--bg-deep);
    border: 1px dashed var(--line2);
    border-radius: 8px;
    padding: 0.45rem 0.8rem;
    display: flex;
    align-items: center;
    gap: 0.6rem;
    color: var(--mut);
    font-size: 0.85rem;
  }
  .badge-glue {
    font-size: 0.62rem;
    font-weight: 700;
    letter-spacing: 0.05em;
    color: var(--mut2);
  }
  .tree {
    display: flex;
    flex-direction: column;
    gap: 0.4rem;
  }
  .tree-row {
    background: var(--bg-deep);
    border-left: 3px solid var(--amber);
    border-radius: 6px;
    padding: 0.45rem 0.7rem;
    display: flex;
    flex-direction: column;
    gap: 0.15rem;
  }
  .tree-row.neg {
    border-left-color: var(--ok);
  }
  .atom {
    font-size: 0.84rem;
    color: var(--ink);
  }
  .tmeta {
    font-size: 0.72rem;
    color: var(--mut);
  }
</style>
