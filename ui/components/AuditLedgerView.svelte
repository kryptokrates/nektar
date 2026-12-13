<script lang="ts">
  import { onMount } from 'svelte'
  import {
    anchorShard,
    deployAutomaton,
    haltAutomaton,
    listTransitions,
    stepAutomaton,
    type AdjudicationTransition,
    type AutomatonRecord
  } from '../lib/judgeApi'
  import { shortHash } from '../lib/format'

  interface Props {
    ledger: string
    onToast: (msg: string, tone?: 'ok' | 'err') => void
  }

  let { ledger, onToast }: Props = $props()

  let transitions = $state<AdjudicationTransition[]>([])
  let busy = $state(false)

  // Decoupled L1 NektarAutomaton covenant workbench
  let autoId = $state('escrow-1')
  let initState = $state('PENDING')
  let finalStates = $state('RELEASED,BLOCKED')
  let rulesSpec = $state('PENDING | PROVEN:can_spend | RELEASED\nPENDING | DENIED:can_spend | BLOCKED')
  let stepSymbol = $state('PROVEN:can_spend')
  let automaton = $state<AutomatonRecord | null>(null)

  async function refresh() {
    try {
      const res = await listTransitions(ledger)
      transitions = res.transitions ?? []
    } catch (e) {
      onToast(String(e), 'err')
    }
  }

  $effect(() => {
    void ledger
    void refresh()
  })

  onMount(() => {
    void refresh()
  })

  async function handleAnchor() {
    busy = true
    try {
      const res = await anchorShard(ledger)
      onToast(`Anchored ${ledger} on BSV (${shortHash(String(res.txid || ''))})`, 'ok')
      await refresh()
    } catch (e) {
      onToast(e instanceof Error ? e.message : String(e), 'err')
    } finally {
      busy = false
    }
  }

  async function handleDeployAutomaton() {
    busy = true
    try {
      const parsedRules = rulesSpec
        .split('\n')
        .map((line) => line.split('|').map((s) => s.trim()))
        .filter((parts) => parts.length === 3)
        .map(([fromState, symbol, toState]) => ({ fromState, symbol, toState }))
      automaton = await deployAutomaton({
        id: autoId.trim(),
        shard: ledger,
        initialState: initState.trim(),
        finalStates: finalStates
          .split(',')
          .map((s) => s.trim())
          .filter(Boolean),
        rules: parsedRules
      })
      onToast(`Deployed L1 NektarAutomaton "${automaton.id}" (${automaton.currentLabel})`, 'ok')
    } catch (e) {
      onToast(e instanceof Error ? e.message : String(e), 'err')
    } finally {
      busy = false
    }
  }

  async function handleStepWithLatest() {
    if (!automaton) return
    const latest = [...transitions].reverse().find((t) => t.verdict === 'PROVEN' || t.verdict === 'DENIED')
    if (!latest) {
      onToast('Run an Adjudicate PROVEN or DENIED verdict first', 'err')
      return
    }
    busy = true
    try {
      automaton = await stepAutomaton(automaton.id, stepSymbol.trim(), latest)
      onToast(`Stepped covenant -> ${automaton.currentLabel} (step #${automaton.stepCount})`, 'ok')
    } catch (e) {
      onToast(e instanceof Error ? e.message : String(e), 'err')
    } finally {
      busy = false
    }
  }

  async function handleHalt() {
    if (!automaton) return
    busy = true
    try {
      automaton = await haltAutomaton(automaton.id)
      onToast(`Halted covenant in accepting state ${automaton.currentLabel}`, 'ok')
    } catch (e) {
      onToast(e instanceof Error ? e.message : String(e), 'err')
    } finally {
      busy = false
    }
  }
</script>

<section class="page">
  <div class="panel">
    <div class="hdr-row">
      <div>
        <h2>Unified v2 AdjudicationTransition Ledger — <code>{ledger}</code></h2>
        <p class="hint">
          Cryptographically chained transitions <code>q_&#123;i-1&#125; → q_i</code> binding InputDigest (σ), ABoxRoot, RulesRoot (Ψ), PolicyRoot (π), ClearanceRoot (K), and DerivationDigest H(Π).
        </p>
      </div>
      <div class="btns">
        <button class="btn-sec" onclick={refresh}>Refresh</button>
        <button class="btn-pri" disabled={busy} onclick={handleAnchor}>Anchor Ledger on BSV</button>
      </div>
    </div>

    {#if transitions.length === 0}
      <p class="empty">No adjudications recorded yet on ledger <code>{ledger}</code>. Run a query on the Adjudicate tab.</p>
    {:else}
      <div class="tr-list">
        {#each [...transitions].reverse() as tr}
          <article class="tr-card">
            <div class="tr-top">
              <span class="seq">#{tr.seq}</span>
              <span
                class="v-pill"
                class:proven={tr.verdict === 'PROVEN'}
                class:denied={tr.verdict === 'DENIED'}
                class:unprovable={tr.verdict === 'UNPROVABLE'}
              >
                {tr.verdict}
              </span>
              <code class="q">{tr.queryAtom}</code>
              <span class="ts">{new Date(tr.timestampMs).toLocaleString()}</span>
            </div>
            <div class="tr-roots">
              <span>q_prev <code>{shortHash(tr.preStateRoot)}</code> → q_post <code>{shortHash(tr.postStateRoot)}</code></span>
              <span>H(Π) <code>{shortHash(tr.derivationDigest)}</code></span>
              <span>ABox <code>{shortHash(tr.aboxRoot)}</code></span>
              <span>Ψ <code>{shortHash(tr.rulesRoot)}</code></span>
              <span>K <code>{shortHash(tr.clearanceRoot)}</code></span>
              {#if tr.revocationSmtRoot}
                <span>SMT <code>{shortHash(tr.revocationSmtRoot)}</code></span>
              {/if}
              {#if tr.derivedTier !== undefined}
                <span>Tier <code>L{tr.derivedTier}</code></span>
              {/if}
              {#if tr.anchorTxid}
                <span>BSV Anchor <code>{shortHash(tr.anchorTxid)}</code></span>
              {/if}
            </div>
          </article>
        {/each}
      </div>
    {/if}
  </div>

  <div class="panel">
    <h2>Decoupled L1 Rúnar <code>NektarAutomaton</code> Covenant Adapter</h2>
    <p class="hint">
      Bitcoin Script enforces finite δ(q_&#123;i-1&#125;, σ_i) = q_i; signed Robot Judge verdicts supply authenticated input symbol σ_i.
    </p>
    <div class="row3">
      <label class="fld"><span>Covenant ID</span><input bind:value={autoId} /></label>
      <label class="fld"><span>Initial State</span><input bind:value={initState} /></label>
      <label class="fld"><span>Final Accepting States (CSV)</span><input bind:value={finalStates} /></label>
    </div>
    <label class="fld">
      <span>Delta Rules (FromState | Symbol | ToState)</span>
      <textarea rows="3" class="mono" bind:value={rulesSpec}></textarea>
    </label>
    <div class="row-step">
      <button class="btn-pri" disabled={busy} onclick={handleDeployAutomaton}>Deploy Covenant</button>
      <input class="mono" bind:value={stepSymbol} placeholder="PROVEN:can_spend" />
      <button class="btn-sec" disabled={busy || !automaton} onclick={handleStepWithLatest}>
        Step with Latest Verdict
      </button>
      <button class="btn-sec" disabled={busy || !automaton} onclick={handleHalt}>Halt Accepting State</button>
    </div>

    {#if automaton}
      <div class="auto-box">
        <div><strong>State:</strong> <code>{automaton.currentLabel}</code> · <strong>Steps:</strong> {automaton.stepCount} · <strong>Halted:</strong> {automaton.halted ? 'YES ✓' : 'NO'}</div>
        <div><strong>DeltaRoot:</strong> <code>{shortHash(automaton.deltaRootHex)}</code> · <strong>FinalRoot:</strong> <code>{shortHash(automaton.finalRootHex)}</code> · <strong>HistoryRoot:</strong> <code>{shortHash(automaton.historyRootHex)}</code></div>
        <div><strong>LockingScript:</strong> <code>{shortHash(automaton.lockingScriptHex)}</code> ({automaton.lockingScriptHex.length / 2} bytes)</div>
        {#if automaton.deployTxid}
          <div>
            <strong>L1 Deploy TxID:</strong> <code>{shortHash(automaton.deployTxid)}</code>
            {#if automaton.lastStepTxid} · <strong>Step TxID:</strong> <code>{shortHash(automaton.lastStepTxid)}</code>{/if}
            {#if automaton.haltTxid} · <strong>Halt TxID:</strong> <code>{shortHash(automaton.haltTxid)}</code>{/if}
            {#if automaton.outpoint} · <strong>UTXO:</strong> <code>{automaton.outpoint}</code>{/if}
          </div>
        {/if}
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
    align-items: flex-start;
    gap: 1rem;
    flex-wrap: wrap;
  }
  .btns {
    display: flex;
    gap: 0.5rem;
  }
  h2 {
    margin: 0;
    font-size: 0.96rem;
    color: var(--ink);
  }
  .hint,
  .empty {
    margin: 0.25rem 0 0;
    font-size: 0.82rem;
    color: var(--mut);
  }
  .tr-list {
    display: flex;
    flex-direction: column;
    gap: 0.55rem;
  }
  .tr-card {
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 9px;
    padding: 0.65rem 0.85rem;
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
  }
  .tr-top {
    display: flex;
    align-items: center;
    gap: 0.6rem;
    flex-wrap: wrap;
  }
  .seq {
    font-size: 0.76rem;
    color: var(--mut);
    font-weight: 700;
  }
  .v-pill {
    font-size: 0.7rem;
    font-weight: 800;
    padding: 0.16rem 0.5rem;
    border-radius: 999px;
  }
  .v-pill.proven {
    background: var(--ok-soft);
    color: var(--ok-ink);
  }
  .v-pill.denied {
    background: var(--bad-soft);
    color: var(--bad-ink);
  }
  .v-pill.unprovable {
    background: var(--amber-soft);
    color: var(--amber-ink);
  }
  .q {
    font-size: 0.86rem;
    color: var(--ink);
  }
  .ts {
    margin-left: auto;
    font-size: 0.74rem;
    color: var(--mut2);
  }
  .tr-roots {
    display: flex;
    flex-wrap: wrap;
    gap: 0.85rem;
    font-size: 0.74rem;
    color: var(--mut);
  }
  .row3 {
    display: grid;
    grid-template-columns: repeat(3, 1fr);
    gap: 0.6rem;
  }
  .row-step {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem;
    align-items: center;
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
  .btn-pri,
  .btn-sec {
    border-radius: 8px;
    font-size: 0.82rem;
    font-weight: 600;
    padding: 0.48rem 0.9rem;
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
  .auto-box {
    background: var(--code-bg);
    border: 1px solid var(--line2);
    border-radius: 8px;
    padding: 0.7rem 0.9rem;
    font-size: 0.8rem;
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    color: var(--ink2);
  }
</style>
