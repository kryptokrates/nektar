<script lang="ts">
  import type { State } from '../lib/types'
  import type { WantedBountyCard } from '../lib/storePulse'
  import { postJSON } from '../lib/api'
  import { fmtSatsLabel, SATS_TOOLTIP } from '../lib/copy'
  import { prettyMemoryName } from '../lib/format'

  interface Props {
    s: State
    bounties: WantedBountyCard[]
    brc100Allowed: boolean
    onFulfillBounty: (bounty: WantedBountyCard) => void
    onOpenMemory: (shard: string, seq?: number) => void
    onOpenWalletSheet: () => void
    onRefresh: () => Promise<void>
    onToast: (msg: string, isErr?: boolean) => void
  }

  let {
    bounties,
    brc100Allowed,
    onFulfillBounty,
    onOpenMemory,
    onOpenWalletSheet,
    onRefresh,
    onToast
  }: Props = $props()

  let postOpen = $state(false)
  let question = $state('')
  let domain = $state('sre')
  let maxSats = $state('200')
  let posting = $state(false)

  const matchedMine = $derived(bounties.filter((b) => b.isMineMatch))
  const openMarket = $derived(bounties.filter((b) => !b.isMineMatch && b.source !== 'my_order'))
  const myOrders = $derived(bounties.filter((b) => b.source === 'my_order'))

  function domainColor(d: string): string {
    const low = (d || '').toLowerCase()
    if (low.includes('postgres') || low.includes('sql')) return '#3b82f6'
    if (low.includes('compliance') || low.includes('audit')) return '#16a34a'
    if (low.includes('sec') || low.includes('cve')) return '#8b5cf6'
    return '#d97706'
  }

  async function submitBounty(e: Event) {
    e.preventDefault()
    const q = question.trim()
    if (!q || posting) return
    if (!brc100Allowed) {
      onOpenWalletSheet()
      return
    }
    posting = true
    try {
      const sats = Math.max(10, parseInt(maxSats, 10) || 200)
      const r = await postJSON<{ ok?: boolean; error?: string }>('/v1/tools/buyCapsule', {
        question: q,
        domains: [domain.trim() || 'general'],
        maxSats: sats
      })
      if (!r.ok || r.data.ok === false) {
        onToast(r.data.error ?? 'Could not post bounty', true)
        return
      }
      question = ''
      postOpen = false
      onToast(`Bounty posted (${fmtSatsLabel(sats)})`)
      await onRefresh()
    } finally {
      posting = false
    }
  }
</script>

<div class="wanted-shell" data-testid="store-wanted-tab">
  <div class="w-head">
    <div class="w-title-wrap">
      {#if matchedMine.length > 0}
        <span class="match-dot" aria-hidden="true"></span>
        <strong class="ink">{matchedMine.length} {matchedMine.length === 1 ? 'bounty matches' : 'bounties match'} your local notes</strong>
      {:else}
        <strong class="ink">Live knowledge bounties across your hubs</strong>
      {/if}
    </div>
    <button
      type="button"
      class="btn-post"
      onclick={() => (postOpen = !postOpen)}
      data-testid="wanted-post-toggle"
    >
      {postOpen ? 'Cancel' : '+ Post a bounty'}
    </button>
  </div>

  {#if postOpen}
    <form class="post-form" onsubmit={submitBounty} data-testid="wanted-post-form">
      <input
        type="text"
        class="pf-q"
        bind:value={question}
        placeholder="What verified notes or runbook do you want to buy?"
        aria-label="Bounty request"
        required
      />
      <div class="pf-row">
        <input
          type="text"
          class="pf-dom"
          bind:value={domain}
          placeholder="topic (e.g. kubernetes)"
          aria-label="Topic"
        />
        <label class="pf-sats-wrap xs mut">
          <span>Offer</span>
          <input type="number" min="10" step="10" class="pf-sats mono num" bind:value={maxSats} />
          <span>sats</span>
        </label>
        <button type="submit" class="btn-pri" disabled={posting || !question.trim()}>
          {posting ? 'Posting…' : 'Post bounty'}
        </button>
      </div>
    </form>
  {/if}

  {#if matchedMine.length > 0}
    <section class="w-sec" aria-label="Bounties matching your notes">
      <div class="sec-kicker xs ok">Matching your notes · ready to earn</div>
      <div class="w-grid">
        {#each matchedMine as b (b.id)}
          <article class="w-card match" data-testid={`wanted-match-card-${b.id}`}>
            <div class="wc-top">
              <span class="wc-topic xs">
                <span class="t-dot" style={`background:${domainColor(b.domain)}`} aria-hidden="true"></span>
                <span>{b.domain}</span>
                <span class="mut2">·</span>
                <span class="mut">{b.hubName}</span>
              </span>
              <strong class="wc-reward mono num ok" title={SATS_TOOLTIP}>
                +{fmtSatsLabel(b.rewardSats)}
              </strong>
            </div>

            <p class="wc-q">{b.question}</p>

            {#if b.matchedShard}
              <div class="wc-match-box">
                <div class="wcm-top xs">
                  <span class="ok">Matches your <strong>{prettyMemoryName(b.matchedShard)}</strong></span>
                  {#if b.matchedSeq}
                    <button
                      type="button"
                      class="link-quiet xs"
                      onclick={() => onOpenMemory(b.matchedShard!, b.matchedSeq)}
                    >
                      Open note →
                    </button>
                  {/if}
                </div>
                {#if b.matchedSnippet}
                  <p class="wcm-snip xs mut">“{b.matchedSnippet.slice(0, 120)}{b.matchedSnippet.length > 120 ? '…' : ''}”</p>
                {/if}
              </div>
            {/if}

            <div class="wc-foot">
              <span class="xs mut">Personal info scrubbed automatically before publishing</span>
              <button
                type="button"
                class="btn-pri"
                data-testid={`wanted-fulfill-${b.id}`}
                onclick={() => onFulfillBounty(b)}
              >
                Publish &amp; earn {fmtSatsLabel(b.rewardSats)} →
              </button>
            </div>
          </article>
        {/each}
      </div>
    </section>
  {/if}

  {#if openMarket.length > 0}
    <section class="w-sec" aria-label="Open bounties on hubs">
      <div class="sec-kicker xs mut">Open across hubs</div>
      <div class="w-grid two-col">
        {#each openMarket as b (b.id)}
          <article class="w-card" data-testid={`wanted-open-card-${b.id}`}>
            <div class="wc-top">
              <span class="wc-topic xs">
                <span class="t-dot" style={`background:${domainColor(b.domain)}`} aria-hidden="true"></span>
                <span>{b.domain}</span>
                <span class="mut2">·</span>
                <span class="mut">{b.hubName}</span>
              </span>
              <strong class="wc-reward mono num amber" title={SATS_TOOLTIP}>
                {fmtSatsLabel(b.rewardSats)}
              </strong>
            </div>
            <p class="wc-q">{b.question}</p>
            <div class="wc-foot">
              <span class="xs mut2">{b.agoText}</span>
              <button type="button" class="btn-ghost xs" onclick={() => onFulfillBounty(b)}>
                Publish a notebook →
              </button>
            </div>
          </article>
        {/each}
      </div>
    </section>
  {/if}

  {#if myOrders.length > 0}
    <section class="w-sec" aria-label="Your standing bounties">
      <div class="sec-kicker xs mut">Your active standing bounties</div>
      <div class="w-grid two-col">
        {#each myOrders as b (b.id)}
          <article class="w-card quiet" data-testid={`wanted-my-order-${b.id}`}>
            <div class="wc-top">
              <span class="wc-topic xs">
                <span class="t-dot" style={`background:${domainColor(b.domain)}`} aria-hidden="true"></span>
                <span>{b.domain}</span>
                <span class="mut2">·</span>
                <span class="ok">Auto-watching hubs</span>
              </span>
              <strong class="wc-reward mono num ink" title={SATS_TOOLTIP}>
                ≤ {fmtSatsLabel(b.rewardSats)}
              </strong>
            </div>
            <p class="wc-q">{b.question}</p>
          </article>
        {/each}
      </div>
    </section>
  {/if}
</div>

<style>
  .wanted-shell {
    display: flex;
    flex-direction: column;
    gap: 1rem;
  }
  .w-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    flex-wrap: wrap;
  }
  .w-title-wrap {
    display: inline-flex;
    align-items: center;
    gap: 0.5rem;
    font-size: 13.5px;
  }
  .match-dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    background: var(--ok);
    box-shadow: 0 0 0 3px var(--ok-soft);
  }
  .btn-post {
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: 8px;
    padding: 0.36rem 0.72rem;
    color: var(--ink);
    font: inherit;
    font-size: 12.5px;
    font-weight: 500;
    cursor: pointer;
  }
  .btn-post:hover {
    border-color: var(--amber);
    color: var(--amber);
  }
  .post-form {
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: var(--radius-lg);
    padding: 0.8rem 0.9rem;
    display: flex;
    flex-direction: column;
    gap: 0.6rem;
  }
  .pf-q {
    width: 100%;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 0.55rem 0.75rem;
    color: var(--ink);
    font: inherit;
    font-size: 13.5px;
    outline: none;
  }
  .pf-q:focus,
  .pf-dom:focus,
  .pf-sats:focus {
    border-color: var(--amber);
  }
  .pf-row {
    display: flex;
    align-items: center;
    gap: 0.6rem;
    flex-wrap: wrap;
  }
  .pf-dom {
    flex: 1;
    min-width: 140px;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 7px;
    padding: 0.38rem 0.6rem;
    color: var(--ink);
    font: inherit;
    font-size: 12.5px;
    outline: none;
  }
  .pf-sats-wrap {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
  }
  .pf-sats {
    width: 74px;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 7px;
    padding: 0.36rem 0.5rem;
    color: var(--ink);
    font-size: 12.5px;
    outline: none;
  }
  .w-sec {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
  }
  .sec-kicker {
    font-weight: 600;
    letter-spacing: 0.01em;
  }
  .w-grid {
    display: grid;
    grid-template-columns: 1fr;
    gap: 0.65rem;
  }
  .w-grid.two-col {
    grid-template-columns: repeat(auto-fill, minmax(290px, 1fr));
  }
  .w-card {
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: var(--radius-lg);
    padding: 0.85rem 0.95rem;
    display: flex;
    flex-direction: column;
    gap: 0.55rem;
  }
  .w-card.match {
    border-color: var(--ok-line);
    background: linear-gradient(180deg, var(--ok-soft), var(--surf) 55%);
  }
  .w-card.quiet {
    background: var(--bg-deep);
  }
  .wc-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
  }
  .wc-topic {
    display: inline-flex;
    align-items: center;
    gap: 0.38rem;
    color: var(--ink2);
  }
  .t-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    flex-shrink: 0;
  }
  .wc-reward {
    font-size: 14px;
    font-weight: 700;
    white-space: nowrap;
  }
  .wc-q {
    margin: 0;
    font-size: 14px;
    font-weight: 500;
    line-height: 1.45;
    color: var(--ink);
  }
  .wc-match-box {
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 0.55rem 0.7rem;
    display: flex;
    flex-direction: column;
    gap: 0.25rem;
  }
  .wcm-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
  }
  .wcm-snip {
    margin: 0;
    line-height: 1.4;
  }
  .wc-foot {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.65rem;
    flex-wrap: wrap;
    padding-top: 0.2rem;
  }
  .btn-pri {
    background: var(--amber);
    color: var(--on-amber);
    border: 0;
    border-radius: 7px;
    padding: 0.38rem 0.78rem;
    font: inherit;
    font-size: 12.5px;
    font-weight: 600;
    cursor: pointer;
    white-space: nowrap;
  }
  .btn-pri:disabled {
    opacity: 0.45;
    cursor: not-allowed;
  }
  .btn-ghost {
    background: transparent;
    border: 1px solid var(--line2);
    border-radius: 7px;
    padding: 0.3rem 0.62rem;
    color: var(--ink2);
    font: inherit;
    cursor: pointer;
    white-space: nowrap;
  }
  .btn-ghost:hover {
    border-color: var(--amber);
    color: var(--amber);
  }
  .link-quiet {
    background: transparent;
    border: 0;
    padding: 0;
    color: var(--mut);
    font: inherit;
    cursor: pointer;
  }
  .link-quiet:hover {
    color: var(--ink);
  }
  .xs {
    font-size: 11.5px;
  }
  .ink {
    color: var(--ink);
  }
  .mut {
    color: var(--mut);
  }
  .mut2 {
    color: var(--mut2);
  }
  .ok {
    color: var(--ok);
  }
  .amber {
    color: var(--amber);
  }
  .num {
    font-variant-numeric: tabular-nums;
  }
</style>
