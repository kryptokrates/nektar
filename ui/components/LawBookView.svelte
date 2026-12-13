<script lang="ts">
  import { onMount } from 'svelte'
  import {
    assertLawBookFacts,
    commitLawBookRules,
    commitPolicyDAG,
    exportInstanceDAG,
    getBfingerHandle,
    getLawBookDomains,
    getLawBookState,
    issueKeyRing,
    listStoreCatalog,
    publishBfingerHandle,
    publishStoreLawBook,
    rotateLawBookEpoch,
    sealKeyRingHTTP,
    setLawBookDomains,
    type BfingerHandleStatus,
    type LawBookListing,
    type LawBookStateSummary
  } from '../lib/judgeApi'
  import { shortHash } from '../lib/format'

  interface Props {
    ledger: string
    knownLedgers: string[]
    onChangeLedger: (next: string) => void
    onToast: (msg: string, tone?: 'ok' | 'err') => void
  }

  let { ledger, knownLedgers, onChangeLedger, onToast }: Props = $props()

  let lbState = $state<LawBookStateSummary | null>(null)
  let busy = $state(false)
  let newLedgerName = $state('')

  // Ground Atom vs Typed CanonicalAssertion editor
  let factMode = $state<'atom' | 'assertion'>('atom')
  let factTier = $state(25)
  let factDomain = $state('default')
  let atomsText = $state(`entity_role("agent-1", "trader")\nasserted_fact("tx_limit:eur", 5000, 1)`)
  let factAnnotation = $state('')
  let factAnchor = $state(false)

  // Typed CanonicalAssertion fields
  let aId = $state('A042')
  let aSubj = $state('Alice')
  let aSubjType = $state('person')
  let aPred = $state('favourite_phone')
  let aObj = $state('iPhone 17')
  let aObjType = $state('smartphone')
  let aEvRef = $state('E042')

  // Rules & PolicyDAG editor
  let ruleKind = $state<'rules' | 'policy'>('rules')
  let ruleTier = $state(25)
  let ruleDomain = $state('default')
  let rulesText = $state(
    `can_spend(A, Cur, Amt) :- request_spend(A, Cur, Amt), entity_role(A, "trader"), active_fact("tx_limit:eur", Lim, _), Cur = "eur", :le(Amt, Lim), !revoked(A).`
  )
  let lastError = $state('')

  // GGM KeyRing Issuer
  let krPrincipal = $state('')
  let krMinEpoch = $state(1)
  let krMaxEpoch = $state(1)
  let krTiers = $state('0,25')
  let krDomains = $state('default')
  let issuedKeyRingJSON = $state('')

  // Lean Formal Store & LightBSV Identity / Domain DAG / InstanceDAG
  let catalog = $state<LawBookListing[]>([])
  let storeTitle = $state('')
  let storePrice = $state(500)
  let domainEdgesSpec = $state('finance -> finance/payroll\nfinance -> finance/treasury')
  let instancePreds = $state('can_spend,entity_role')
  let instanceDAGOut = $state('')
  let sealedEnvelopeHex = $state('')
  let bfingerStatus = $state<BfingerHandleStatus | null>(null)
  let bfingerHandleInput = $state('judge@nektar.run')

  async function refresh() {
    try {
      lbState = await getLawBookState(ledger)
      const cat = await listStoreCatalog()
      catalog = cat.listings ?? []
      bfingerStatus = await getBfingerHandle().catch(() => null)
      const doms = await getLawBookDomains(ledger).catch(() => ({ edges: [] }))
      if (doms.edges && doms.edges.length > 0) {
        domainEdgesSpec = doms.edges.map((e) => `${e.parent} -> ${e.child}`).join('\n')
      }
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

  async function submitFact() {
    busy = true
    lastError = ''
    try {
      if (factMode === 'atom') {
        const atoms = atomsText
          .split('\n')
          .map((l) => l.trim())
          .filter(Boolean)
        await assertLawBookFacts(ledger, {
          tier: factTier,
          domain: factDomain,
          atoms,
          annotation: factAnnotation,
          anchor: factAnchor
        })
      } else {
        await assertLawBookFacts(ledger, {
          tier: factTier,
          domain: factDomain,
          assertions: [
            {
              id: aId,
              subject: aSubj,
              subjectType: aSubjType,
              predicate: aPred,
              object: aObj,
              objectType: aObjType,
              polarity: 'affirmative',
              evidenceRef: aEvRef
            }
          ],
          annotation: factAnnotation,
          anchor: factAnchor
        })
      }
      onToast(`Committed strict formal facts to ${ledger} (L${factTier})`, 'ok')
      await refresh()
    } catch (e) {
      lastError = e instanceof Error ? e.message : String(e)
      onToast(lastError, 'err')
    } finally {
      busy = false
    }
  }

  async function submitRules() {
    busy = true
    lastError = ''
    try {
      const rules = rulesText
        .split('\n')
        .map((l) => l.trim())
        .filter(Boolean)
      if (ruleKind === 'policy') {
        const res = await commitPolicyDAG('default', rules)
        onToast(`Committed v2 PolicyDAG (${res.ruleCount} rules · ${shortHash(res.policyRoot)})`, 'ok')
      } else {
        await commitLawBookRules(ledger, { tier: ruleTier, domain: ruleDomain, rules })
        onToast(`Committed ${rules.length} stratified rule(s) to ${ledger} (L${ruleTier})`, 'ok')
      }
      await refresh()
    } catch (e) {
      lastError = e instanceof Error ? e.message : String(e)
      onToast(lastError, 'err')
    } finally {
      busy = false
    }
  }

  async function handleRotateEpoch() {
    busy = true
    try {
      const res = await rotateLawBookEpoch(ledger)
      onToast(`Rotated ${ledger} GGM lattice to epoch ${res.epoch}`, 'ok')
      await refresh()
    } catch (e) {
      onToast(e instanceof Error ? e.message : String(e), 'err')
    } finally {
      busy = false
    }
  }

  async function handleIssueKeyRing() {
    busy = true
    try {
      const allowedTiers = krTiers
        .split(',')
        .map((v) => Number.parseInt(v.trim(), 10))
        .filter((n) => !Number.isNaN(n))
      const allowedDomains = krDomains
        .split(',')
        .map((v) => v.trim())
        .filter(Boolean)
      const kr = await issueKeyRing({
        principalPubHex: krPrincipal.trim() || undefined,
        grants: [
          {
            shard: ledger,
            minEpoch: krMinEpoch,
            maxEpoch: krMaxEpoch,
            allowedTiers,
            allowedDomains
          }
        ]
      })
      issuedKeyRingJSON = JSON.stringify(kr, null, 2)
      onToast(`Issued signed GGM KeyRing (${shortHash(String(kr.clearanceRoot || ''))})`, 'ok')
    } catch (e) {
      onToast(e instanceof Error ? e.message : String(e), 'err')
    } finally {
      busy = false
    }
  }

  async function handlePublishLawBook() {
    busy = true
    try {
      const listing = await publishStoreLawBook(ledger, storeTitle || `Law Book — ${ledger}`, storePrice)
      onToast(`Published signed Law Book (${listing.priceSats} sats · DisclosureSale)`, 'ok')
      await refresh()
    } catch (e) {
      onToast(e instanceof Error ? e.message : String(e), 'err')
    } finally {
      busy = false
    }
  }

  async function handleSaveDomains() {
    busy = true
    try {
      const edges = domainEdgesSpec
        .split('\n')
        .map((line) => line.split('->').map((s) => s.trim()))
        .filter((p) => p.length === 2 && p[0] && p[1])
        .map(([parent, child]) => ({ parent, child }))
      await setLawBookDomains(ledger, edges)
      onToast(`Committed ${edges.length} GGM Domain DAG edge(s) on ${ledger}`, 'ok')
    } catch (e) {
      onToast(e instanceof Error ? e.message : String(e), 'err')
    } finally {
      busy = false
    }
  }

  async function handleExportInstanceDAG() {
    busy = true
    try {
      const preds = instancePreds
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean)
      const bundle = await exportInstanceDAG(ledger, preds)
      instanceDAGOut = JSON.stringify(bundle, null, 2)
      onToast(`Exported portable InstanceDAG (${preds.length || 'all'} predicate filter)`, 'ok')
    } catch (e) {
      onToast(e instanceof Error ? e.message : String(e), 'err')
    } finally {
      busy = false
    }
  }

  async function handleSealKeyRing(mode: 'bbox' | 'bsecret') {
    if (!issuedKeyRingJSON) return
    busy = true
    try {
      const parsed = JSON.parse(issuedKeyRingJSON) as Record<string, unknown>
      const res = await sealKeyRingHTTP(parsed, mode, krPrincipal.trim() || undefined)
      sealedEnvelopeHex = res.envelopeHex
      onToast(`Sealed GGM KeyRing via LightBSV ${res.mode}`, 'ok')
    } catch (e) {
      onToast(e instanceof Error ? e.message : String(e), 'err')
    } finally {
      busy = false
    }
  }

  async function handleRegisterBfinger() {
    busy = true
    try {
      const fp = await publishBfingerHandle(bfingerHandleInput.trim())
      onToast(`Minted SPV bfinger handle ${fp.handle} (${shortHash(fp.tokenTxId)})`, 'ok')
      await refresh()
    } catch (e) {
      onToast(e instanceof Error ? e.message : String(e), 'err')
    } finally {
      busy = false
    }
  }

  function switchToNewLedger() {
    const clean = newLedgerName.trim().toLowerCase().replace(/[^a-z0-9_-]/g, '')
    if (!clean) return
    onChangeLedger(clean)
    newLedgerName = ''
  }
</script>

<section class="page">
  <div class="top-bar">
    <div class="ledger-picker">
      <label class="lbl" for="lb-select">Law Book Ledger</label>
      <select
        id="lb-select"
        value={ledger}
        onchange={(e) => onChangeLedger((e.currentTarget as HTMLSelectElement).value)}
      >
        {#each Array.from(new Set([ledger, 'default', ...knownLedgers])) as sh}
          <option value={sh}>{sh}</option>
        {/each}
      </select>
      <input
        class="sm-input"
        placeholder="new ledger..."
        bind:value={newLedgerName}
        onkeydown={(e) => e.key === 'Enter' && switchToNewLedger()}
      />
      <button class="btn-sec" onclick={switchToNewLedger}>Open</button>
    </div>

    <div class="actions">
      {#if bfingerStatus?.registered && bfingerStatus.fingerProof}
        <span class="bf-badge" title={`Token Tx: ${bfingerStatus.fingerProof.tokenTxId}`}>
          bfinger ✓ {bfingerStatus.fingerProof.handle}
        </span>
      {/if}
      <button class="btn-sec" disabled={busy} onclick={handleRotateEpoch}>Rotate GGM Epoch</button>
      <a class="btn-pri" href={`/v1/lawbook/${encodeURIComponent(ledger)}/export`} download>
        Export Signed .zip
      </a>
    </div>
  </div>

  {#if lbState}
    <div class="roots-grid">
      <div class="root-card">
        <span class="k">ABoxRoot (Per-Tier)</span>
        <code class="v">{shortHash(lbState.aboxRoot)}</code>
        <span class="sub">{lbState.factCount} ground atom(s)</span>
      </div>
      <div class="root-card">
        <span class="k">RulesRoot (Ψ)</span>
        <code class="v">{shortHash(lbState.rulesRoot)}</code>
        <span class="sub">{lbState.ruleCount} stratified clause(s)</span>
      </div>
      <div class="root-card">
        <span class="k">PolicyRoot (π)</span>
        <code class="v">{shortHash(lbState.policyRoot || '')}</code>
        <span class="sub">v2 Forbid-Complete DAG</span>
      </div>
      <div class="root-card">
        <span class="k">CLKA GGM Epoch</span>
        <code class="v">Epoch {lbState.currentEpoch || 1}</code>
        <span class="sub">Selective Disclosure (No ZK)</span>
      </div>
    </div>
  {/if}

  {#if lastError}
    <div class="err-box" role="alert">
      <strong>Consistency / Formal Gate Rejected Commit:</strong> {lastError}
    </div>
  {/if}

  <div class="two-col">
    <div class="panel">
      <div class="panel-hdr">
        <h2>Commit Ground Facts / Typed Assertions</h2>
        <div class="seg">
          <button class:active={factMode === 'atom'} onclick={() => (factMode = 'atom')}>Mangle Atoms</button>
          <button class:active={factMode === 'assertion'} onclick={() => (factMode = 'assertion')}>
            Typed Assertion
          </button>
        </div>
      </div>

      <div class="row3">
        <label class="fld">
          <span>Clearance Tier</span>
          <select bind:value={factTier}>
            <option value={0}>L0 (Public / Prohibitions)</option>
            <option value={25}>L25 (Standard)</option>
            <option value={80}>L80 (Restricted)</option>
          </select>
        </label>
        <label class="fld">
          <span>CLKA Domain</span>
          <input bind:value={factDomain} placeholder="default" />
        </label>
        <label class="fld chk">
          <input type="checkbox" bind:checked={factAnchor} />
          <span>Anchor on BSV</span>
        </label>
      </div>

      {#if factMode === 'atom'}
        <label class="fld">
          <span>Strict Ground Mangle Atoms (one per line — prose is rejected)</span>
          <textarea rows="5" class="mono" bind:value={atomsText}></textarea>
        </label>
      {:else}
        <div class="row3">
          <label class="fld"><span>ID</span><input bind:value={aId} /></label>
          <label class="fld"><span>Subject</span><input bind:value={aSubj} /></label>
          <label class="fld"><span>SubjectType</span><input bind:value={aSubjType} /></label>
        </div>
        <div class="row3">
          <label class="fld"><span>Predicate</span><input bind:value={aPred} /></label>
          <label class="fld"><span>Object</span><input bind:value={aObj} /></label>
          <label class="fld"><span>ObjectType</span><input bind:value={aObjType} /></label>
        </div>
        <label class="fld"><span>EvidenceRef</span><input bind:value={aEvRef} /></label>
      {/if}

      <label class="fld">
        <span>Non-Executable Display Annotation (optional — never fed to Mangle)</span>
        <input bind:value={factAnnotation} placeholder="Human audit note only..." />
      </label>

      <button class="btn-pri" disabled={busy} onclick={submitFact}>
        Commit to Locked Law Book
      </button>
    </div>

    <div class="panel">
      <div class="panel-hdr">
        <h2>Commit Stratified Horn Clauses / PolicyDAG</h2>
        <div class="seg">
          <button class:active={ruleKind === 'rules'} onclick={() => (ruleKind = 'rules')}>Horn Rules</button>
          <button class:active={ruleKind === 'policy'} onclick={() => (ruleKind = 'policy')}>PolicyDAG v2</button>
        </div>
      </div>

      {#if ruleKind === 'rules'}
        <div class="row2">
          <label class="fld">
            <span>Rule Tier</span>
            <select bind:value={ruleTier}>
              <option value={0}>L0 (Safety / Prohibitions)</option>
              <option value={25}>L25 (Standard)</option>
              <option value={80}>L80 (Restricted)</option>
            </select>
          </label>
          <label class="fld">
            <span>CLKA Domain</span>
            <input bind:value={ruleDomain} placeholder="default" />
          </label>
        </div>
      {/if}

      <label class="fld">
        <span>Mangle Clauses (validated with analysis.Stratify + L0 monotonicity)</span>
        <textarea rows="6" class="mono" bind:value={rulesText}></textarea>
      </label>

      <button class="btn-pri" disabled={busy} onclick={submitRules}>
        {ruleKind === 'policy' ? 'Commit v2 PolicyDAG' : 'Commit Stratified Rules'}
      </button>
    </div>
  </div>

  <div class="two-col">
    <div class="panel">
      <div class="panel-hdr">
        <h2>Issue Signed GGM Binary-HKDF KeyRing</h2>
      </div>
      <div class="row3">
        <label class="fld"><span>MinEpoch</span><input type="number" min="1" bind:value={krMinEpoch} /></label>
        <label class="fld"><span>MaxEpoch</span><input type="number" min="1" bind:value={krMaxEpoch} /></label>
        <label class="fld"><span>Tiers (CSV)</span><input bind:value={krTiers} /></label>
      </div>
      <div class="row2">
        <label class="fld"><span>Domains (CSV)</span><input bind:value={krDomains} /></label>
        <label class="fld"><span>Principal PubKey (optional)</span><input bind:value={krPrincipal} /></label>
      </div>
      <button class="btn-sec" disabled={busy} onclick={handleIssueKeyRing}>Issue KeyRing</button>
      {#if issuedKeyRingJSON}
        <div class="row2">
          <button class="btn-sec" disabled={busy} onclick={() => handleSealKeyRing('bbox')}>
            Seal via bbox (BRC-218 ECDH)
          </button>
          <button class="btn-sec" disabled={busy} onclick={() => handleSealKeyRing('bsecret')}>
            Self-Vault via bsecret (ses\x01)
          </button>
        </div>
        <textarea rows="4" class="mono out-box" readonly value={issuedKeyRingJSON}></textarea>
      {/if}
      {#if sealedEnvelopeHex}
        <textarea rows="2" class="mono out-box" readonly value={sealedEnvelopeHex}></textarea>
      {/if}
    </div>

    <div class="panel">
      <div class="panel-hdr">
        <h2>Formal Law Book Store (DisclosureSale + BRC-369)</h2>
      </div>
      <div class="row2">
        <label class="fld"><span>Listing Title</span><input bind:value={storeTitle} placeholder={`Law Book — ${ledger}`} /></label>
        <label class="fld"><span>Price (sats)</span><input type="number" min="1" bind:value={storePrice} /></label>
      </div>
      <button class="btn-sec" disabled={busy} onclick={handlePublishLawBook}>
        Publish Signed .zip Listing
      </button>
      {#if catalog.length > 0}
        <ul class="cat-list">
          {#each catalog as item}
            <li>
              <strong>{item.title}</strong>
              <span class="meta">{item.shard} · {item.priceSats} sats · ABox {shortHash(item.manifest.aboxRoot)}</span>
            </li>
          {/each}
        </ul>
      {/if}
    </div>
  </div>

  <div class="two-col">
    <div class="panel">
      <div class="panel-hdr">
        <h2>CLKA GGM Domain Dominance DAG &amp; LightBSV <code>bfinger</code> Identity</h2>
      </div>
      <label class="fld">
        <span>Domain Dominance Edges (<code>parent -&gt; child</code>, one per line)</span>
        <textarea rows="3" class="mono" bind:value={domainEdgesSpec}></textarea>
      </label>
      <button class="btn-sec" disabled={busy} onclick={handleSaveDomains}>Commit GGM Domain DAG</button>
      <div class="row2">
        <label class="fld">
          <span>LightBSV <code>bfinger</code> Handle (<code>bf\x01</code> SPV state token)</span>
          <input bind:value={bfingerHandleInput} placeholder="judge@nektar.run" />
        </label>
        <div class="fld chk">
          <button class="btn-sec" disabled={busy} onclick={handleRegisterBfinger}>Mint SPV Handle</button>
        </div>
      </div>
    </div>

    <div class="panel">
      <div class="panel-hdr">
        <h2>Portable Predicate-Filtered <code>InstanceDAG</code> (§17)</h2>
      </div>
      <label class="fld">
        <span>Predicate Filter (CSV — exports Merkle + MMR SPV subgraph without unrelated shards)</span>
        <input class="mono" bind:value={instancePreds} placeholder="can_spend,entity_role" />
      </label>
      <button class="btn-sec" disabled={busy} onclick={handleExportInstanceDAG}>Export InstanceDAG Bundle</button>
      {#if instanceDAGOut}
        <textarea rows="4" class="mono out-box" readonly value={instanceDAGOut}></textarea>
      {/if}
    </div>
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
  .top-bar {
    display: flex;
    flex-wrap: wrap;
    justify-content: space-between;
    align-items: center;
    gap: 0.75rem;
  }
  .ledger-picker,
  .actions {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    flex-wrap: wrap;
  }
  .lbl {
    font-size: 0.78rem;
    font-weight: 600;
    color: var(--mut);
  }
  .bf-badge {
    font-size: 0.74rem;
    font-weight: 700;
    padding: 0.3rem 0.6rem;
    border-radius: 999px;
    background: var(--ok-soft);
    color: var(--ok-ink);
    border: 1px solid var(--ok-line);
  }
  .roots-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(210px, 1fr));
    gap: 0.75rem;
  }
  .root-card {
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 10px;
    padding: 0.8rem 0.95rem;
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
  }
  .root-card .k {
    font-size: 0.72rem;
    text-transform: uppercase;
    letter-spacing: 0.06em;
    color: var(--mut);
  }
  .root-card .v {
    font-size: 0.92rem;
    color: var(--amber-hi);
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  }
  .root-card .sub {
    font-size: 0.75rem;
    color: var(--mut2);
  }
  .err-box {
    background: var(--bad-soft);
    border: 1px solid var(--bad-line);
    color: var(--bad-ink);
    padding: 0.75rem 1rem;
    border-radius: 10px;
    font-size: 0.85rem;
  }
  .two-col {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(380px, 1fr));
    gap: 1rem;
  }
  .panel {
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: 12px;
    padding: 1rem 1.1rem;
    display: flex;
    flex-direction: column;
    gap: 0.75rem;
  }
  .panel-hdr {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
  }
  h2 {
    margin: 0;
    font-size: 0.95rem;
    color: var(--ink);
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
    font-size: 0.75rem;
    font-weight: 600;
    padding: 0.25rem 0.6rem;
    border-radius: 6px;
    cursor: pointer;
  }
  .seg button.active {
    background: var(--amber-soft-hi);
    color: var(--amber-ink);
  }
  .row2 {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 0.6rem;
  }
  .row3 {
    display: grid;
    grid-template-columns: repeat(3, 1fr);
    gap: 0.6rem;
  }
  .fld {
    display: flex;
    flex-direction: column;
    gap: 0.28rem;
    font-size: 0.76rem;
    color: var(--mut);
  }
  .fld.chk {
    flex-direction: row;
    align-items: center;
    padding-top: 1.2rem;
  }
  input,
  select,
  textarea {
    background: var(--code-bg);
    color: var(--ink);
    border: 1px solid var(--line2);
    border-radius: 8px;
    padding: 0.45rem 0.6rem;
    font-size: 0.84rem;
  }
  .sm-input {
    width: 130px;
  }
  .mono {
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
    font-size: 0.8rem;
  }
  .btn-pri,
  .btn-sec {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    text-decoration: none;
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
  .out-box {
    margin-top: 0.25rem;
  }
  .cat-list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
  }
  .cat-list li {
    display: flex;
    flex-direction: column;
    padding: 0.5rem 0.65rem;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 8px;
    font-size: 0.8rem;
  }
  .cat-list .meta {
    color: var(--mut);
    font-size: 0.72rem;
    font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  }
</style>
