<script lang="ts">
  import { slide } from 'svelte/transition'
  import type { CitedSource, VerifyReceiptPayload } from '../lib/types'
  import { HONESTY_NOTICE, fmtSatsLabel, SATS_TOOLTIP, formatHumanTimestamp } from '../lib/copy'
  import { downloadReceiptBundle, postJSON, proveReceiptBundle } from '../lib/api'
  import { prettyMemoryName, shortHash, shortSha } from '../lib/format'
  import { clearanceTierForLevel, evaluateFourPointTrust } from '../lib/trust'
  import { accordionSlide } from '../lib/motion'
  import { buildProofChainNodes, buildWocBlockUrl, buildWocTxUrl } from '../lib/proofChain'

  interface Props {
    data: VerifyReceiptPayload
    token?: string
    verifyUrl?: string
    network?: string
    developerMode?: boolean
    borderless?: boolean
    stampAnimate?: boolean
    onOpenSource?: (shard: string, seq?: number) => void
    onOpenMemory?: (shard: string, seq?: number) => void
    onRefresh?: () => Promise<void>
    onToast?: (msg: string, isErr?: boolean) => void
  }

  let {
    data,
    token = '',
    verifyUrl = '',
    network = '',
    developerMode = false,
    borderless = false,
    stampAnimate = false,
    onOpenSource,
    onOpenMemory,
    onRefresh,
    onToast
  }: Props = $props()

  let xray = $state(false)
  let pinnedCite = $state<number | null>(null)
  let hoveredCite = $state<number | null>(null)
  const activeCite = $derived(hoveredCite ?? pinnedCite)
  let showProof = $state(false)
  let moreMenuOpen = $state(false)
  let exporting = $state(false)
  let savingDerived = $state(false)
  let savedDerived = $state<{ shard: string; seq: number } | null>(null)
  let asOfBlock = $state<number | null>(null)
  let asOfBusy = $state(false)
  let overrideData = $state<VerifyReceiptPayload | null>(null)

  let stageEl = $state<HTMLDivElement | null>(null)
  let popPos = $state<{ x: number; y: number; below: boolean; sourceIndex: number; kind?: string } | null>(null)

  const activeData = $derived(overrideData ?? data)
  const isBox = $derived(activeData.kind === 'box' || (token || activeData.receiptToken || '').startsWith('nektarx1.'))
  const effectiveToken = $derived(token || activeData.receiptToken || activeData.receipt?.token || '')
  const effectiveUrl = $derived(
    effectiveToken ? `/verify#${encodeURIComponent(effectiveToken)}` : verifyUrl || activeData.receipt?.verifyUrl || ''
  )

  let lastBaseKey = ''
  $effect(() => {
    const k = `${token}:${data.receiptToken ?? ''}:${data.verdict ?? ''}`
    if (k !== lastBaseKey) {
      lastBaseKey = k
      savedDerived = null
      overrideData = null
      asOfBlock = null
      showProof = data.verdict === 'red' || data.ok === false
    }
  })

  const trust = $derived(activeData.trustReport ?? null)
  const trustChecks = $derived(!isBox ? evaluateFourPointTrust(activeData) : [])
  const passedChecksCount = $derived(trustChecks.filter((c) => c.status === 'pass').length)

  const proofTypeLabel = $derived.by(() => {
    if (isBox) return 'Online tool run'
    if (trust?.zkClearanceHidden || trust?.proofMode === 'zk_private') return 'Private proof'
    if (trust?.proofMode === 'formal_derivation' || trust?.proofMode === 'derivation') return 'Built from saved notes'
    return 'Exact quote'
  })

  const historicalCheckBlocks = $derived.by(() => {
    const set = new Set<number>()
    if (trust?.consensusBlockHeight && trust.consensusBlockHeight > 0) set.add(trust.consensusBlockHeight)
    for (const src of data.sources ?? []) {
      if (src.blockHeight && src.blockHeight > 0) set.add(src.blockHeight)
    }
    return Array.from(set).sort((a, b) => b - a)
  })

  async function selectAsOfBlock(nextBlock: number | null) {
    asOfBlock = nextBlock
    if (!effectiveToken || isBox) return
    if (nextBlock === null) {
      overrideData = null
      return
    }
    asOfBusy = true
    try {
      const r = await fetch(`/v1/verify/${encodeURIComponent(effectiveToken)}?asOfBlock=${nextBlock}`, {
        headers: { accept: 'application/json' }
      })
      if (r.ok) {
        overrideData = (await r.json()) as VerifyReceiptPayload
      }
    } finally {
      asOfBusy = false
    }
  }

  const verdictColor = $derived(
    activeData.verdict === 'green' ? 'ok' : activeData.verdict === 'amber' ? 'amber' : 'bad'
  )

  const hasBroadcastAnchor = $derived(
    Boolean((activeData.citationsMined ?? 0) > 0 || (activeData.sources ?? []).some((s) => Boolean(s.anchorTxid)))
  )

  const zkAtt = $derived(activeData.zkAttestation ?? null)
  const zkTone = $derived<'ok' | 'amber' | 'bad'>(
    !zkAtt ? 'amber' : !zkAtt.policyAllowed ? 'bad' : zkAtt.mainnetEligible ? 'ok' : 'amber'
  )
  const zkTierLabel = $derived(
    !zkAtt
      ? ''
      : zkAtt.zkTier === 'gear2_groth16'
        ? 'Gear 2 · BN254 Groth16 (Experimental)'
        : 'Gear 1 · BN254 PLONK (Experimental)'
  )

  const isInvalidToken = $derived(
    Boolean(activeData.reason && /invalid receipt|encoding|malformed|decode/i.test(activeData.reason))
  )

  const okHeadline = $derived(
    isBox
      ? activeData.verdict === 'green'
        ? 'Verified'
        : 'Verification failed'
      : isInvalidToken
        ? 'Invalid proof'
        : trust?.keyStatus === 'revoked'
          ? 'Key revoked'
          : trust?.clearanceSatisfied === false
            ? 'Private note blocked'
            : zkAtt && !zkAtt.policyAllowed
              ? 'Blocked by safety rule'
              : activeData.verdict === 'green'
                ? trust?.verifiedAsOfBlock
                  ? `Verified · Block #${trust.verifiedAsOfBlock.toLocaleString()}`
                  : 'Verified'
                : activeData.verdict === 'amber'
                  ? hasBroadcastAnchor
                    ? 'Confirming on BSV'
                    : 'Not locked yet'
                  : 'Tampered · Rejected'
  )

  type Segment = { verified: boolean; text: string; sourceIndex?: number; kind?: string }

  const segments = $derived.by<Segment[]>(() => {
    const answer = activeData.receipt?.answer ?? ''
    if (!answer) return []
    const spans = (activeData.verifiedSpans ?? []).slice().sort((a, b) => a.start - b.start)
    if (!spans.length) return [{ verified: false, text: answer }]

    const merged: Array<{ start: number; end: number; sourceIndex: number; kind: string }> = []
    for (const sp of spans) {
      if (sp.start < 0 || sp.end > answer.length || sp.start >= sp.end) continue
      const prev = merged[merged.length - 1]
      if (prev && sp.start < prev.end) continue
      if (prev && prev.sourceIndex === sp.sourceIndex) {
        const gap = answer.slice(prev.end, sp.start)
        if (/^[\s,;:()–—-]{1,4}$/.test(gap) || /^\s+(?:of|for|in|on|to|at|by|the|a|an|is|was|for|and|or|under|with|after)\s+$/i.test(gap)) {
          prev.end = sp.end
          if (sp.kind === 'paraphrase') prev.kind = 'paraphrase'
          continue
        }
      }
      merged.push({ start: sp.start, end: sp.end, sourceIndex: sp.sourceIndex, kind: sp.kind || 'verbatim' })
    }

    const out: Segment[] = []
    let pos = 0
    for (const sp of merged) {
      if (sp.start > pos) out.push({ verified: false, text: answer.slice(pos, sp.start) })
      out.push({ verified: true, text: answer.slice(sp.start, sp.end), sourceIndex: sp.sourceIndex, kind: sp.kind })
      pos = sp.end
    }
    if (pos < answer.length) out.push({ verified: false, text: answer.slice(pos) })
    return out
  })

  const sources = $derived<CitedSource[]>(activeData.sources ?? [])
  const chainNodes = $derived(
    buildProofChainNodes(activeData, {
      network,
      passedChecks: passedChecksCount,
      totalChecks: trustChecks.length
    })
  )
  const uniqueAnchorTxs = $derived.by(() => {
    const seen = new Set<string>()
    const out: Array<{ txid: string; url: string }> = []
    for (const src of sources) {
      if (src.anchorTxid && !seen.has(src.anchorTxid)) {
        seen.add(src.anchorTxid)
        const url = buildWocTxUrl(src.anchorTxid, network)
        out.push({ txid: src.anchorTxid, url })
      }
    }
    return out
  })

  const hoveredSource = $derived<CitedSource | null>(
    popPos ? sources.find((s) => s.index === popPos!.sourceIndex) ?? null : null
  )

  function showPopoverForEl(el: HTMLElement, sourceIndex?: number, kind?: string) {
    if (!sourceIndex) return
    hoveredCite = sourceIndex
    if (!stageEl) {
      popPos = { x: 16, y: 0, below: true, sourceIndex, kind }
      return
    }
    const stageRect = stageEl.getBoundingClientRect()
    const rects = el.getClientRects()
    const baseRect = el.getBoundingClientRect()
    const placeBelow = baseRect.bottom + 180 <= window.innerHeight || baseRect.top < 240
    const anchorRect =
      rects.length > 0 ? (placeBelow ? rects[rects.length - 1] : rects[0]) : baseRect
    const cardW = Math.min(340, Math.max(240, stageRect.width - 16))
    const centerX = anchorRect.left - stageRect.left + anchorRect.width / 2
    const clampedX = Math.max(cardW / 2, Math.min(stageRect.width - cardW / 2, centerX))
    const relTop = anchorRect.top - stageRect.top
    const relBottom = anchorRect.bottom - stageRect.top
    popPos = {
      x: clampedX,
      y: placeBelow ? relBottom + 10 : relTop - 10,
      below: placeBelow,
      sourceIndex,
      kind
    }
  }

  function clearPopover() {
    hoveredCite = null
    popPos = null
  }

  async function copy(val: string, label: string) {
    if (!val) return
    await navigator.clipboard.writeText(val).catch(() => {})
    onToast?.(`${label} copied`)
  }

  async function exportBundle() {
    if (!effectiveToken || isBox || exporting) return
    exporting = true
    try {
      let res = await proveReceiptBundle({ token: effectiveToken })
      if (!res.ok && res.error && res.error.toLowerCase().includes('allow-unanchored')) {
        res = await proveReceiptBundle({ token: effectiveToken, allowUnanchored: true })
      }
      if (!res.ok || !res.bundle) {
        onToast?.(res.error ?? 'Could not export proof file', true)
        return
      }
      const fname = downloadReceiptBundle(res.bundle, `proof-${shortSha(effectiveToken.replace(/^nektar[rx]1\./, ''))}`)
      onToast?.(`Downloaded ${fname}`)
    } finally {
      exporting = false
    }
  }

  async function saveAsDerivedKnowledge() {
    if (!effectiveToken || isBox || savingDerived) return
    savingDerived = true
    try {
      const r = await postJSON<{ ok?: boolean; shard?: string; seq?: number; error?: string }>(
        '/v1/remember',
        { fromReceipt: effectiveToken }
      )
      if (!r.ok || !r.data.shard || !r.data.seq) {
        onToast?.(r.data.error ?? 'Could not save to your notes', true)
        return
      }
      savedDerived = { shard: r.data.shard, seq: r.data.seq }
      onToast?.(`Saved to your notes (${prettyMemoryName(r.data.shard)})`)
      if (onRefresh) await onRefresh()
    } finally {
      savingDerived = false
    }
  }

  const downloadDisabled = $derived(exporting || activeData.ok === false || activeData.verdict === 'red')
  const issuedTimeLabel = $derived(formatHumanTimestamp(activeData.receipt?.timestamp))
  const verdictAnimKey = $derived(`${effectiveToken}:${activeData.verdict ?? ''}:${activeData.reason ?? ''}`)
  const hasVerifiedSpans = $derived(segments.some((s) => s.verified))
</script>

<div class="xray" class:borderless>
  <!-- Clean Verdict Header + Icon-First Action Cluster -->
  {#key verdictAnimKey}
    <div
      class="ok-bar {verdictColor}"
      class:stamp-in={stampAnimate}
      data-verdict={verdictColor}
      data-testid="receipt-verdict-bar"
      role="status"
      aria-live="polite"
    >
      <div class="ok-left">
        <span class="ok-glyph {verdictColor}" class:draw={stampAnimate} aria-hidden="true">
          <svg viewBox="0 0 24 24" width="15" height="15">
            {#if verdictColor === 'ok'}
              <path
                class="stamp-check-path"
                d="M5.5 12.5l4.2 4.2L18.5 7.5"
                fill="none"
                stroke="currentColor"
                stroke-width="2.5"
                stroke-linecap="round"
                stroke-linejoin="round"
              />
            {:else if verdictColor === 'amber'}
              <path d="M12 7v5l3.5 2.2" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" />
            {:else}
              <path
                class="stamp-x-path"
                d="M7 7l10 10M17 7L7 17"
                fill="none"
                stroke="currentColor"
                stroke-width="2.4"
                stroke-linecap="round"
              />
            {/if}
          </svg>
        </span>

        <div class="ok-copy">
          <div class="ok-title-line">
            <strong class="ok-title {verdictColor}">{okHeadline}</strong>
            {#if trustChecks.length > 0}
              <span class="ok-pill {verdictColor} mono" data-testid="receipt-checks-pill">
                {passedChecksCount}/{trustChecks.length} OK
              </span>
            {/if}
            {#if trust?.zkClearanceHidden || trust?.proofMode === 'zk_private'}
              <span class="ok-pill ok">Private</span>
            {/if}
          </div>
          {#if issuedTimeLabel || (isBox && activeData.receipt?.paidSats)}
            <span class="ok-sub mut xs" data-testid="receipt-proof-mode">
              {#if !isBox && issuedTimeLabel}
                {issuedTimeLabel}
              {:else if isBox && activeData.receipt?.paidSats}
                <span title={SATS_TOOLTIP}>{fmtSatsLabel(activeData.receipt.paidSats)}</span>
              {/if}
            </span>
          {/if}
        </div>
      </div>

      <!-- Compact Icon-First Action Cluster -->
      <div class="ok-actions">
        {#if hasVerifiedSpans}
          <button
            type="button"
            class="ico-act"
            class:on={xray}
            aria-pressed={xray}
            aria-label="Highlight verified words"
            title="Highlight verified words"
            data-testid="verify-xray-toggle"
            onclick={() => (xray = !xray)}
          >
            <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="m9 11-6 6v3h9l3-3" />
              <path d="m22 12-4.6 4.6a2 2 0 0 1-2.8 0l-5.2-5.2a2 2 0 0 1 0-2.8L14 4" />
            </svg>
          </button>
        {/if}

        {#if effectiveToken && !isBox && activeData.ok !== false && activeData.verdict !== 'red'}
          {#if savedDerived}
            <button
              type="button"
              class="ico-act ok"
              aria-label={`Open saved note in ${prettyMemoryName(savedDerived.shard)}`}
              title={`Saved in ${prettyMemoryName(savedDerived.shard)} — click to open`}
              data-testid="verify-derived-saved-link"
              onclick={() => (onOpenMemory ?? onOpenSource)?.(savedDerived!.shard, savedDerived!.seq)}
            >
              <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <polyline points="20 6 9 17 4 12" />
              </svg>
            </button>
          {:else}
            <button
              type="button"
              class="ico-act"
              data-testid="verify-save-derived-btn"
              disabled={savingDerived}
              aria-label="Save to my notes"
              title="Save verified answer to my notes"
              onclick={() => void saveAsDerivedKnowledge()}
            >
              <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <path d="m19 21-7-4-7 4V5a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2v16z" />
              </svg>
            </button>
          {/if}
        {/if}

        {#if effectiveToken && !isBox}
          <button
            type="button"
            class="act-pri"
            disabled={downloadDisabled}
            title={downloadDisabled ? 'Cannot download failed proof' : 'Download offline proof file (.receipt.json)'}
            onclick={() => void exportBundle()}
          >
            <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
              <polyline points="7 10 12 15 17 10" />
              <line x1="12" y1="15" x2="12" y2="3" />
            </svg>
            <span>{exporting ? '…' : 'Proof'}</span>
          </button>
        {/if}

        {#if effectiveToken || effectiveUrl}
          <div class="more-wrap">
            <button
              type="button"
              class="ico-act"
              class:on={moreMenuOpen}
              aria-expanded={moreMenuOpen}
              aria-label="More proof actions"
              title="Copy code or share link"
              onclick={() => (moreMenuOpen = !moreMenuOpen)}
            >
              ⋯
            </button>
            {#if moreMenuOpen}
              <div class="more-menu" role="menu">
                {#if effectiveToken}
                  <button
                    type="button"
                    role="menuitem"
                    onclick={() => {
                      moreMenuOpen = false
                      void copy(effectiveToken, 'Proof code')
                    }}
                  >
                    <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                      <rect x="9" y="9" width="13" height="13" rx="2" ry="2" />
                      <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
                    </svg>
                    <span>Copy proof code</span>
                  </button>
                {/if}
                {#if effectiveUrl}
                  <a href={effectiveUrl} target="_blank" rel="noreferrer" onclick={() => (moreMenuOpen = false)}>
                    <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                      <path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" />
                      <polyline points="15 3 21 3 21 9" />
                      <line x1="10" y1="14" x2="21" y2="3" />
                    </svg>
                    <span>Share link</span>
                  </a>
                {/if}
              </div>
            {/if}
          </div>
        {/if}
      </div>
    </div>
  {/key}

  <!-- Hero Answer (Pure Focus, Zero Clutter) -->
  {#if isBox}
    <div class="box-out-wrap">
      <div class="box-title">
        <strong>{activeData.receipt?.box || activeData.receipt?.skill || 'Online tool'}</strong>
        {#if developerMode && activeData.receipt?.version}<span class="mut">v{activeData.receipt.version}</span>{/if}
      </div>
      {#if activeData.receipt?.output}
        <pre class="box-out mono">{activeData.receipt.output}</pre>
      {/if}
    </div>
  {:else if activeData.receipt?.answer}
    <div class="answer-stage" bind:this={stageEl}>
      <p class="answer-hero" class:xray-on={xray}>
        {#each segments as seg, idx (idx)}
          {#if seg.verified}
            <button
              type="button"
              class="v-phrase"
              class:paraphrase={seg.kind === 'paraphrase'}
              class:active={activeCite === seg.sourceIndex}
              onmouseenter={(e) => showPopoverForEl(e.currentTarget, seg.sourceIndex, seg.kind)}
              onfocus={(e) => showPopoverForEl(e.currentTarget, seg.sourceIndex, seg.kind)}
              onmouseleave={clearPopover}
              onblur={clearPopover}
              onclick={() => {
                pinnedCite = pinnedCite === seg.sourceIndex ? null : (seg.sourceIndex ?? null)
                const src = sources.find((s) => s.index === seg.sourceIndex)
                if (src && onOpenSource) onOpenSource(src.shard, src.seq)
              }}
            >
              {seg.text}
            </button>
          {:else}
            <span class="ai-glue">{seg.text}</span>
          {/if}
        {/each}
      </p>

      {#if popPos && hoveredSource}
        <div
          class="mem-popover"
          class:below={popPos.below}
          role="tooltip"
          style={`left: ${popPos.x}px; top: ${popPos.y}px;`}
        >
          <div class="mp-top">
            <span class="mp-head">
              <strong>{prettyMemoryName(hoveredSource.shard)}</strong>
              {#if hoveredSource.rev && hoveredSource.rev > 1}
                <span class="mut xs">v{hoveredSource.rev}</span>
              {/if}
            </span>
            <span class="mp-state" class:ok={hoveredSource.settled} class:amber={!hoveredSource.settled}>
              {hoveredSource.settled ? 'Locked' : 'Draft'}
            </span>
          </div>
          {#if hoveredSource.snippet}
            <p class="mp-snip">“{hoveredSource.snippet}”</p>
          {/if}
        </div>
      {/if}
    </div>
  {:else if activeData.reason}
    <p class="reason">{activeData.reason}</p>
  {/if}

  <!-- Structured GitHub-Style Provenance Chain Back to Bitcoin Genesis -->
  <section class="chain-sec" aria-label="Proof chain to Bitcoin Genesis" data-testid="proof-genesis-chain">
    <div class="chain-graph">
      {#each chainNodes as node, idx (node.id)}
        {@const isFirst = idx === 0}
        {@const isLast = idx === chainNodes.length - 1}
        {@const isSourceRow = Boolean(node.source)}
        <div
          class="cg-row"
          class:clickable={isSourceRow}
          class:glow={Boolean(node.source && activeCite === node.source.index)}
          data-node-kind={node.kind}
          onmouseenter={() => {
            if (node.source) hoveredCite = node.source.index
          }}
          onmouseleave={() => {
            if (node.source) hoveredCite = null
          }}
        >
          <!-- GitHub-Style SVG Commit Rail -->
          <div class="cg-rail" aria-hidden="true">
            <svg viewBox="0 0 26 42" width="26" height="42" preserveAspectRatio="none" class="cg-svg">
              {#if !isFirst}
                <line
                  x1="11"
                  y1="0"
                  x2="11"
                  y2="16"
                  class="cg-line {node.tone}"
                  class:dashed={chainNodes[idx - 1]?.dashedBelow}
                />
              {/if}
              {#if !isLast}
                <line
                  x1="11"
                  y1="26"
                  x2="11"
                  y2="42"
                  class="cg-line {node.tone}"
                  class:dashed={node.dashedBelow}
                />
              {/if}
              {#if node.isBranch}
                <path d="M11 8 C11 16, 19 14, 19 21" fill="none" class="cg-line {node.tone}" />
                <circle cx="19" cy="21" r="3.6" class="cg-dot {node.tone}" />
              {:else if node.kind === 'genesis'}
                <circle cx="11" cy="21" r="6.5" class="cg-halo {node.tone}" />
                <circle cx="11" cy="21" r="3.4" class="cg-dot {node.tone}" />
              {:else if node.kind === 'answer'}
                <circle cx="11" cy="21" r="6.8" class="cg-halo {node.tone}" />
                <circle cx="11" cy="21" r="4" class="cg-dot {node.tone}" />
              {:else}
                <circle cx="11" cy="21" r="3.8" class="cg-dot {node.tone}" class:hollow={node.tone === 'amber' || node.tone === 'muted'} />
              {/if}
            </svg>
            {#if !isLast}
              <span class="cg-stem {node.tone}" class:dashed={node.dashedBelow}></span>
            {/if}
          </div>

          <!-- Node Body (Icon Before Text + Direct WhatsOnChain Links) -->
          <div class="cg-body">
            <div class="cg-main">
              {#if node.source}
                <button
                  type="button"
                  class="cg-title-btn"
                  onclick={() => onOpenSource?.(node.source!.shard, node.source!.seq)}
                >
                  <span class="cg-ico {node.tone}" aria-hidden="true">
                    {#if node.kind === 'rule'}
                      <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                        <path d="M12 3v18M3 12h18" />
                      </svg>
                    {:else}
                      <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                        <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
                        <polyline points="14 2 14 8 20 8" />
                      </svg>
                    {/if}
                  </span>
                  <span class="cg-title">{node.title}</span>
                  {#if node.badge}
                    <span class="cg-tag xs">{node.badge}</span>
                  {/if}
                </button>
              {:else}
                <div class="cg-title-static">
                  <span class="cg-ico {node.tone}" aria-hidden="true">
                    {#if node.kind === 'answer'}
                      {#if node.tone === 'bad'}
                        <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round">
                          <path d="M18 6 6 18M6 6l12 12" />
                        </svg>
                      {:else}
                        <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round">
                          <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />
                          <path d="m9 12 2 2 4-4" />
                        </svg>
                      {/if}
                    {:else if node.kind === 'block'}
                      <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                        <path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z" />
                        <polyline points="3.27 6.96 12 12.01 20.73 6.96" />
                        <line x1="12" y1="22.08" x2="12" y2="12" />
                      </svg>
                    {:else}
                      <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                        <circle cx="12" cy="12" r="9" />
                        <circle cx="12" cy="12" r="3" />
                      </svg>
                    {/if}
                  </span>
                  <span class="cg-title">{node.title}</span>
                  {#if node.badge}
                    <span class="cg-tag {node.tone} xs mono">{node.badge}</span>
                  {/if}
                </div>
              {/if}

              {#if node.subtitle}
                <p class="cg-sub">{node.subtitle}</p>
              {/if}
            </div>

            <!-- Right-aligned WhatsOnChain Links + Quick Open -->
            <div class="cg-links">
              {#if node.kind === 'block' && node.wocBlockUrl && node.blockHeight}
                <a
                  class="woc-link mono"
                  href={node.wocBlockUrl}
                  target="_blank"
                  rel="noreferrer"
                  data-testid="woc-block-link"
                  title={`View BSV Block #${node.blockHeight.toLocaleString()} on WhatsOnChain`}
                >
                  <svg viewBox="0 0 24 24" width="11" height="11" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                    <path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" />
                    <polyline points="15 3 21 3 21 9" />
                    <line x1="10" y1="14" x2="21" y2="3" />
                  </svg>
                  <span>Block</span>
                </a>
              {/if}

              {#if node.wocTxUrl && node.txShort}
                <a
                  class="woc-link mono"
                  href={node.wocTxUrl}
                  target="_blank"
                  rel="noreferrer"
                  data-testid="woc-tx-link"
                  title={`View TX ${node.txid} on WhatsOnChain`}
                >
                  <svg viewBox="0 0 24 24" width="11" height="11" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                    <path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71" />
                    <path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71" />
                  </svg>
                  <span>{node.txShort}</span>
                </a>
              {/if}

              {#if node.kind === 'genesis' && node.wocBlockUrl}
                <a
                  class="woc-link mono"
                  href={node.wocBlockUrl}
                  target="_blank"
                  rel="noreferrer"
                  data-testid="woc-genesis-link"
                  title="View Bitcoin Genesis Block #0 on WhatsOnChain"
                >
                  <svg viewBox="0 0 24 24" width="11" height="11" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                    <path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" />
                    <polyline points="15 3 21 3 21 9" />
                    <line x1="10" y1="14" x2="21" y2="3" />
                  </svg>
                  <span>#0</span>
                </a>
              {/if}

              {#if node.source}
                <button
                  type="button"
                  class="cg-open"
                  aria-label={`Open ${node.title}`}
                  title={`Open note in ${node.title}`}
                  onclick={() => onOpenSource?.(node.source!.shard, node.source!.seq)}
                >
                  →
                </button>
              {/if}
            </div>
          </div>
        </div>
      {/each}
    </div>
  </section>

  <!-- Quiet Footer + Expandable Metadata Drawer -->
  <div class="x-foot">
    <p class="honesty">
      <svg viewBox="0 0 24 24" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" class="hon-ico" aria-hidden="true">
        <circle cx="12" cy="12" r="10" />
        <line x1="12" y1="16" x2="12" y2="12" />
        <line x1="12" y1="8" x2="12.01" y2="8" />
      </svg>
      <span>{HONESTY_NOTICE}</span>
    </p>
    <button
      type="button"
      class="tech-btn"
      aria-expanded={showProof}
      data-testid="verify-details-toggle"
      onclick={() => (showProof = !showProof)}
    >
      <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" class="tech-chev" class:open={showProof} aria-hidden="true">
        <polyline points="6 9 12 15 18 9" />
      </svg>
      <span>{showProof ? 'Less' : 'More'}</span>
    </button>
  </div>

  <!-- Expandable Full Metadata & Technical Proof Drawer -->
  {#if showProof}
    <div class="verify-details-panel" transition:slide={accordionSlide(200)} data-testid="verify-details-panel">
      {#if effectiveToken && !isBox && historicalCheckBlocks.length > 0}
        <div class="vd-asof">
          <span class="xs mut">Re-check at earlier block</span>
          <label class="asof-wrap">
            <select
              class="asof-sel mono"
              disabled={asOfBusy}
              value={asOfBlock === null ? 'latest' : String(asOfBlock)}
              data-testid="verify-as-of-block-select"
              onchange={(e) => {
                const v = e.currentTarget.value
                void selectAsOfBlock(v === 'latest' ? null : Number(v))
              }}
            >
              <option value="latest">{issuedTimeLabel ? `Latest (${issuedTimeLabel})` : 'Latest'}</option>
              {#each historicalCheckBlocks as bh (bh)}
                <option value={String(bh)}>Block #{bh.toLocaleString()}</option>
              {/each}
            </select>
          </label>
        </div>
      {/if}

      {#if trustChecks.length > 0}
        <section class="trust-checks" aria-label="4-point trust report" data-testid="four-point-trust">
          {#each trustChecks as item (item.id)}
            <div class="tc-row" data-status={item.status}>
              <span class="tc-ico {item.status === 'pass' ? 'ok' : item.status === 'warn' ? 'amber' : 'bad'}" aria-hidden="true">
                <svg viewBox="0 0 20 20" width="15" height="15">
                  {#if item.status === 'pass'}
                    <path d="M4.5 10.5l3.6 3.6 7.4-7.6" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round" />
                  {:else if item.status === 'warn'}
                    <path d="M10 4.2l6.2 11.2H3.8L10 4.2zM10 8.5v3.2M10 13.7h.01" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" />
                  {:else}
                    <path d="M5.5 5.5l9 9M14.5 5.5l-9 9" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" />
                  {/if}
                </svg>
              </span>
              <div class="tc-body">
                <strong class="tc-title">{item.title}</strong>
                <span class="tc-sum sm mut">{item.summary}</span>
              </div>
            </div>
          {/each}
        </section>
      {/if}

      {#if zkAtt}
        <section class="zk-block {zkTone}" aria-label="Zero-Knowledge Proof attestation" data-testid="receipt-zk-attestation">
          <div class="zk-top">
            <span class="zk-left">
              <span class="zk-kicker">Experimental ZK proof</span>
              <span class="mut2" aria-hidden="true">·</span>
              <span class="zk-tier mono">{zkTierLabel}</span>
            </span>
            <span class="zk-qual mono num {zkTone}">
              {zkAtt.policyAllowed ? zkAtt.trustQualifier : `Blocked · ${zkAtt.trustQualifier}`}
            </span>
          </div>
          <div class="zk-meta mono xs num">
            <span>Circuit <strong class="ink2">{zkAtt.zkCircuitId}</strong></span>
            {#if zkAtt.covenantName}
              <span class="mut2">·</span>
              <span>Covenant <strong class="ink2">{zkAtt.covenantName}</strong></span>
            {/if}
            <span class="mut2">·</span>
            <span title={zkAtt.zkProofCommit}>Commit <strong class="ink2">{shortHash(zkAtt.zkProofCommit, 10, 6)}</strong></span>
          </div>
          <p class="zk-note">{zkAtt.policyNote}</p>
        </section>
      {/if}

      <dl class="tech-kv mono">
        {#if uniqueAnchorTxs.length > 0}
          <dt>Anchor TX</dt>
          <dd class="kv-links">
            {#each uniqueAnchorTxs as tx (tx.txid)}
              {#if tx.url}
                <a class="exp-link" href={tx.url} target="_blank" rel="noreferrer">
                  {shortHash(tx.txid, 14, 8)} ↗
                </a>
              {:else}
                <span>{shortHash(tx.txid, 14, 8)}</span>
              {/if}
            {/each}
          </dd>
        {/if}
        {#if effectiveToken}
          <dt>Proof code</dt>
          <dd>{shortHash(effectiveToken, 20, 12)}</dd>
        {/if}
        <dt>Proof mode</dt>
        <dd>{proofTypeLabel}</dd>
        {#if activeData.reason}
          <dt>Check</dt>
          <dd>{activeData.reason}</dd>
        {/if}
        {#if activeData.citationsChecked !== undefined}
          <dt>Citations</dt>
          <dd>{activeData.citationsChecked} checked · {activeData.citationsMined ?? 0} sealed</dd>
        {/if}
        {#if trust}
          <dt>RFC 9162</dt>
          <dd>Checkpoint #{trust.rfc9162LogSize} · {trust.rfc9162Verified ? 'consistency verified' : 'failed'}</dd>
          {#if trust.consensusBlockHeight}
            {@const blockHref = buildWocBlockUrl(trust.consensusBlockHeight, network)}
            <dt>Consensus</dt>
            <dd>
              {#if blockHref}
                <a class="exp-link" href={blockHref} target="_blank" rel="noreferrer">
                  Block #{trust.consensusBlockHeight.toLocaleString()} ↗
                </a>
              {:else}
                Block #{trust.consensusBlockHeight.toLocaleString()}
              {/if}
              {#if trust.verifiedAsOfBlock} · checked as of #{trust.verifiedAsOfBlock.toLocaleString()}{/if}
            </dd>
          {/if}
          <dt>Key epoch</dt>
          <dd>Epoch #{trust.keyEpoch} · {trust.keyStatus}{trust.quorumLabel ? ` · ${trust.quorumLabel}` : ''}</dd>
          <dt>Clearance</dt>
          <dd>
            {trust.zkClearanceHidden
              ? 'Hidden via Zero-Knowledge proof · satisfied'
              : `${clearanceTierForLevel(trust.clearanceRequired).label} (L${trust.clearanceRequired}) · ${trust.clearanceSatisfied ? 'respected' : 'blocked'}`}
          </dd>
          {#if trust.automatonState}
            <dt>Automaton</dt>
            <dd>{trust.automatonState}</dd>
          {/if}
          {#if trust.combinedPolicyHash}
            <dt>Policy hash</dt>
            <dd>{shortHash(trust.combinedPolicyHash, 14, 8)}</dd>
          {/if}
          <dt>Envelope</dt>
          <dd>{trust.envelopeScheme}</dd>
          {#if trust.premiseAncestorsVerified > 0}
            <dt>Lineage</dt>
            <dd>{trust.premiseAncestorsVerified} source {trust.premiseAncestorsVerified === 1 ? 'ancestor' : 'ancestors'} verified</dd>
          {/if}
        {/if}
        {#if zkAtt}
          <dt>ZK Scheme</dt>
          <dd>{zkAtt.zkScheme} · {zkAtt.zkCircuitId}</dd>
          <dt>ZK Commit</dt>
          <dd>{shortHash(zkAtt.zkProofCommit, 16, 10)}</dd>
          <dt>ZK Audit</dt>
          <dd>{zkAtt.trustQualifier}</dd>
        {/if}
        {#if activeData.receipt?.inputSha256}
          <dt>Input hash</dt>
          <dd>{shortHash(activeData.receipt.inputSha256, 14, 8)}</dd>
        {/if}
        {#if activeData.receipt?.outputSha256}
          <dt>Output hash</dt>
          <dd>{shortHash(activeData.receipt.outputSha256, 14, 8)}</dd>
        {/if}
        {#if activeData.receipt?.paymentTxId}
          {@const payHref = buildWocTxUrl(activeData.receipt.paymentTxId, network)}
          <dt>Payment TX</dt>
          <dd>
            {#if payHref}
              <a class="exp-link" href={payHref} target="_blank" rel="noreferrer">
                {shortHash(activeData.receipt.paymentTxId, 14, 8)} ↗
              </a>
            {:else}
              {shortHash(activeData.receipt.paymentTxId, 14, 8)}
            {/if}
          </dd>
        {/if}
      </dl>
    </div>
  {/if}
</div>

<style>
  .xray {
    display: flex;
    flex-direction: column;
    gap: 1rem;
    padding: 1.15rem 1.25rem;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: var(--radius-lg);
  }
  .xray.borderless {
    padding: 0;
    background: transparent;
    border: 0;
    border-radius: 0;
  }

  /* Compact Verdict Header + Icon Actions */
  .ok-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.75rem;
    flex-wrap: wrap;
    padding-bottom: 0.85rem;
    border-bottom: 1px solid var(--line);
  }
  .ok-left {
    display: flex;
    align-items: center;
    gap: 0.65rem;
    min-width: 0;
  }
  .ok-bar.stamp-in {
    animation: pop 220ms var(--ease);
  }
  .ok-bar.bad.stamp-in {
    animation: verdict-tamper-shake 360ms cubic-bezier(0.36, 0.07, 0.19, 0.97);
  }
  @keyframes pop {
    0% { opacity: 0; transform: translateY(2px); }
    100% { opacity: 1; transform: translateY(0); }
  }
  @keyframes verdict-tamper-shake {
    0%, 100% { transform: translateX(0); }
    18% { transform: translateX(-5px); }
    38% { transform: translateX(5px); }
    58% { transform: translateX(-3px); }
    78% { transform: translateX(2px); }
  }
  .ok-glyph {
    width: 28px;
    height: 28px;
    border-radius: 50%;
    display: grid;
    place-items: center;
    flex-shrink: 0;
  }
  .ok-glyph.draw.ok {
    animation: stamp-ring-pop 280ms cubic-bezier(0.22, 1, 0.36, 1);
  }
  .ok-glyph.draw .stamp-check-path {
    stroke-dasharray: 24;
    stroke-dashoffset: 24;
    animation: stamp-stroke-draw 280ms 50ms cubic-bezier(0.22, 1, 0.36, 1) forwards;
  }
  .ok-glyph.draw .stamp-x-path {
    stroke-dasharray: 32;
    stroke-dashoffset: 32;
    animation: stamp-stroke-draw 240ms 40ms cubic-bezier(0.22, 1, 0.36, 1) forwards;
  }
  @keyframes stamp-ring-pop {
    0% { transform: scale(0.76); opacity: 0.4; }
    65% { transform: scale(1.08); opacity: 1; }
    100% { transform: scale(1); opacity: 1; }
  }
  @keyframes stamp-stroke-draw {
    to { stroke-dashoffset: 0; }
  }
  @media (prefers-reduced-motion: reduce) {
    .ok-bar.stamp-in,
    .ok-bar.bad.stamp-in,
    .ok-glyph.draw.ok,
    .ok-glyph.draw .stamp-check-path,
    .ok-glyph.draw .stamp-x-path {
      animation: none;
    }
    .ok-glyph.draw .stamp-check-path,
    .ok-glyph.draw .stamp-x-path {
      stroke-dashoffset: 0;
    }
  }
  .ok-glyph.ok {
    background: var(--ok-soft-hi);
    border: 1.5px solid var(--ok);
    color: var(--ok);
  }
  .ok-glyph.amber {
    background: var(--amber-soft);
    border: 1.5px solid var(--amber);
    color: var(--amber);
  }
  .ok-glyph.bad {
    background: var(--bad-soft);
    border: 1.5px solid var(--bad);
    color: var(--bad);
  }
  .ok-copy {
    display: flex;
    flex-direction: column;
    gap: 0.08rem;
    min-width: 0;
  }
  .ok-title-line {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    flex-wrap: wrap;
  }
  .ok-title {
    font-size: 15px;
    font-weight: 600;
    letter-spacing: -0.01em;
  }
  .ok-title.ok { color: var(--ok); }
  .ok-title.amber { color: var(--amber); }
  .ok-title.bad { color: var(--bad); }
  .ok-pill {
    font-size: 11px;
    font-weight: 600;
    padding: 0.06rem 0.44rem;
    border-radius: 999px;
    line-height: 1.4;
  }
  .ok-pill.ok {
    background: var(--ok-soft);
    color: var(--ok);
    border: 1px solid var(--ok-line);
  }
  .ok-pill.amber {
    background: var(--amber-soft);
    color: var(--amber);
    border: 1px solid var(--amber-line);
  }
  .ok-pill.bad {
    background: var(--bad-soft);
    color: var(--bad);
    border: 1px solid var(--bad-line);
  }
  .ok-sub {
    line-height: 1.3;
  }

  .ok-actions {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    margin-left: auto;
  }
  .ico-act {
    width: 30px;
    height: 30px;
    display: grid;
    place-items: center;
    background: transparent;
    border: 1px solid var(--line);
    border-radius: 7px;
    color: var(--mut);
    font-size: 14px;
    cursor: pointer;
    transition: border-color 140ms var(--ease), color 140ms var(--ease), background-color 140ms var(--ease);
  }
  .ico-act:hover:not(:disabled) {
    border-color: var(--line2);
    color: var(--ink);
    background: var(--bg-deep);
  }
  .ico-act.on {
    border-color: var(--amber-line);
    background: var(--amber-soft);
    color: var(--amber);
  }
  .ico-act.ok {
    border-color: var(--ok-line);
    background: var(--ok-soft);
    color: var(--ok);
  }
  .ico-act:disabled {
    opacity: 0.45;
    cursor: default;
  }
  .act-pri {
    display: inline-flex;
    align-items: center;
    gap: 0.34rem;
    height: 30px;
    background: var(--amber);
    color: var(--on-amber);
    border: 0;
    border-radius: 7px;
    padding: 0 0.72rem;
    font-size: 12.5px;
    font-weight: 600;
    cursor: pointer;
  }
  .act-pri:disabled {
    opacity: 0.45;
    cursor: default;
  }
  .more-wrap {
    position: relative;
  }
  .more-menu {
    position: absolute;
    right: 0;
    top: calc(100% + 6px);
    z-index: 30;
    min-width: 165px;
    padding: 0.3rem;
    border-radius: 8px;
    background: var(--popover-bg);
    border: 1px solid var(--line2);
    box-shadow: var(--shadow-pop);
    display: flex;
    flex-direction: column;
  }
  .more-menu button,
  .more-menu a {
    display: inline-flex;
    align-items: center;
    gap: 0.48rem;
    width: 100%;
    text-align: left;
    background: none;
    border: 0;
    border-radius: 6px;
    padding: 0.4rem 0.55rem;
    font-size: 12.5px;
    color: var(--ink2);
    text-decoration: none;
    cursor: pointer;
  }
  .more-menu button:hover,
  .more-menu a:hover {
    background: var(--surf2);
    color: var(--ink);
  }

  /* Hero Grounded Answer */
  .answer-stage {
    position: relative;
    padding: 0.15rem 0 0.2rem;
  }
  .answer-hero {
    margin: 0;
    font-size: 1.24rem;
    font-weight: 450;
    line-height: 1.62;
    letter-spacing: -0.012em;
    color: var(--ink);
  }
  .v-phrase {
    display: inline;
    text-align: left;
    background: transparent;
    border: 0;
    border-radius: 3px;
    color: var(--ink);
    font: inherit;
    padding: 0.02rem 0.08rem;
    cursor: pointer;
    box-decoration-break: clone;
    -webkit-box-decoration-break: clone;
    text-decoration: underline;
    text-decoration-color: var(--amber-line);
    text-underline-offset: 4px;
    text-decoration-thickness: 1.5px;
    transition: background-color 140ms var(--ease), text-decoration-color 140ms var(--ease);
  }
  .v-phrase.paraphrase {
    text-decoration-style: dotted;
  }
  .v-phrase:hover,
  .v-phrase:focus-visible,
  .v-phrase.active {
    background: var(--amber-soft-hi);
    text-decoration-color: var(--amber);
    outline: none;
  }
  .ai-glue {
    transition: opacity 180ms var(--ease);
  }
  .answer-hero.xray-on .ai-glue {
    opacity: 0.22;
  }
  .mem-popover {
    position: absolute;
    z-index: 40;
    width: min(320px, calc(100% - 8px));
    transform: translate(-50%, -100%);
    pointer-events: none;
    background: var(--popover-bg);
    border: 1px solid var(--amber-line);
    border-radius: 10px;
    padding: 0.65rem 0.78rem;
    box-shadow: var(--shadow-pop);
    display: flex;
    flex-direction: column;
    gap: 0.3rem;
    animation: pop 130ms var(--ease);
  }
  .mem-popover.below {
    transform: translate(-50%, 0);
  }
  .mp-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
  }
  .mp-head {
    display: inline-flex;
    align-items: baseline;
    gap: 0.35rem;
    font-size: 13px;
    color: var(--ink);
  }
  .mp-state {
    font-size: 11px;
    font-weight: 600;
  }
  .mp-snip {
    margin: 0;
    font-size: 12.5px;
    line-height: 1.48;
    color: var(--ink2);
  }
  .reason {
    margin: 0;
    color: var(--ink2);
    font-size: var(--text-body);
  }

  /* GitHub-Style Provenance Chain to Bitcoin Genesis */
  .chain-sec {
    padding-top: 0.75rem;
    border-top: 1px solid var(--line);
  }
  .chain-graph {
    display: flex;
    flex-direction: column;
  }
  .cg-row {
    display: grid;
    grid-template-columns: 26px minmax(0, 1fr);
    gap: 0.45rem;
    align-items: stretch;
    border-radius: 8px;
    transition: background-color 140ms var(--ease);
  }
  .cg-row.clickable:hover,
  .cg-row.glow {
    background: var(--bg-deep);
  }
  .cg-rail {
    position: relative;
    display: flex;
    flex-direction: column;
    align-items: center;
  }
  .cg-svg {
    display: block;
    flex-shrink: 0;
  }
  .cg-line {
    stroke: var(--line2);
    stroke-width: 1.75;
  }
  .cg-line.ok { stroke: var(--ok-line); }
  .cg-line.amber { stroke: var(--amber-line); }
  .cg-line.bad { stroke: var(--bad-line); }
  .cg-line.dashed {
    stroke-dasharray: 2.5 3;
  }
  .cg-stem {
    flex: 1;
    width: 1.75px;
    margin-left: -4px;
    background: var(--line2);
  }
  .cg-stem.ok { background: var(--ok-line); }
  .cg-stem.amber { background: var(--amber-line); }
  .cg-stem.bad { background: var(--bad-line); }
  .cg-stem.dashed {
    background: transparent;
    border-left: 1.75px dashed var(--ok-line);
    width: 0;
  }
  .cg-stem.muted.dashed {
    border-left-color: var(--line2);
  }
  .cg-stem.bad.dashed {
    border-left-color: var(--bad-line);
  }
  .cg-halo {
    fill: transparent;
    stroke-width: 1.25;
  }
  .cg-halo.ok { fill: var(--ok-soft); stroke: var(--ok-line); }
  .cg-halo.amber { fill: var(--amber-soft); stroke: var(--amber-line); }
  .cg-halo.bad { fill: var(--bad-soft); stroke: var(--bad-line); }
  .cg-halo.muted { fill: var(--surf2); stroke: var(--line2); }
  .cg-dot {
    fill: var(--mut);
    stroke: var(--surf);
    stroke-width: 1.2;
  }
  .cg-dot.ok { fill: var(--ok); }
  .cg-dot.amber { fill: var(--amber); }
  .cg-dot.bad { fill: var(--bad); }
  .cg-dot.muted { fill: var(--mut2); }
  .cg-dot.hollow {
    fill: var(--surf);
    stroke-width: 1.8;
  }
  .cg-dot.amber.hollow { stroke: var(--amber); }
  .cg-dot.muted.hollow { stroke: var(--mut2); }

  .cg-body {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.65rem;
    padding: 0.44rem 0.55rem 0.44rem 0.1rem;
    min-width: 0;
  }
  .cg-main {
    display: flex;
    flex-direction: column;
    gap: 0.14rem;
    min-width: 0;
    flex: 1;
  }
  .cg-title-btn,
  .cg-title-static {
    display: inline-flex;
    align-items: center;
    gap: 0.42rem;
    min-width: 0;
    text-align: left;
    background: none;
    border: 0;
    padding: 0;
    color: var(--ink);
    font-size: 13.5px;
    font-weight: 600;
    line-height: 1.3;
  }
  .cg-title-btn {
    cursor: pointer;
  }
  .cg-title-btn:hover .cg-title {
    color: var(--amber);
  }
  .cg-ico {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    color: var(--mut);
  }
  .cg-ico.ok { color: var(--ok); }
  .cg-ico.amber { color: var(--amber); }
  .cg-ico.bad { color: var(--bad); }
  .cg-title {
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .cg-tag {
    padding: 0.04rem 0.36rem;
    border-radius: 999px;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    color: var(--mut);
    font-weight: 500;
    flex-shrink: 0;
  }
  .cg-tag.ok {
    background: var(--ok-soft);
    border-color: var(--ok-line);
    color: var(--ok);
  }
  .cg-tag.bad {
    background: var(--bad-soft);
    border-color: var(--bad-line);
    color: var(--bad);
  }
  .cg-sub {
    margin: 0;
    padding-left: 1.24rem;
    font-size: 12px;
    color: var(--mut);
    line-height: 1.4;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .cg-links {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    flex-shrink: 0;
  }
  .woc-link {
    display: inline-flex;
    align-items: center;
    gap: 0.24rem;
    padding: 0.16rem 0.44rem;
    border-radius: 6px;
    border: 1px solid var(--line);
    background: var(--bg-deep);
    color: var(--ink2);
    font-size: 11px;
    text-decoration: none;
    white-space: nowrap;
    transition: border-color 140ms var(--ease), color 140ms var(--ease);
  }
  .woc-link:hover {
    border-color: var(--amber);
    color: var(--amber);
  }
  .cg-open {
    width: 24px;
    height: 24px;
    display: grid;
    place-items: center;
    background: transparent;
    border: 0;
    border-radius: 6px;
    color: var(--mut);
    font-size: 13px;
    cursor: pointer;
  }
  .cg-open:hover {
    background: var(--surf2);
    color: var(--amber);
  }

  /* Box Output */
  .box-out-wrap {
    display: flex;
    flex-direction: column;
    gap: 0.4rem;
  }
  .box-title {
    display: flex;
    gap: 0.45rem;
    align-items: baseline;
  }
  .box-out {
    margin: 0;
    padding: 0.65rem 0.8rem;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 8px;
    font-size: var(--text-sm);
    color: var(--ink2);
    white-space: pre-wrap;
    word-break: break-word;
  }

  /* Quiet Footer + Expandable More */
  .x-foot {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 0.75rem;
    padding-top: 0.65rem;
    border-top: 1px solid var(--line);
  }
  .honesty {
    margin: 0;
    display: inline-flex;
    align-items: flex-start;
    gap: 0.36rem;
    font-size: 11.5px;
    line-height: 1.42;
    color: var(--mut2);
    min-width: 0;
  }
  .hon-ico {
    flex-shrink: 0;
    margin-top: 2px;
    opacity: 0.8;
  }
  .tech-btn {
    display: inline-flex;
    align-items: center;
    gap: 0.24rem;
    background: transparent;
    border: 1px solid var(--line);
    border-radius: 6px;
    padding: 0.2rem 0.5rem;
    color: var(--mut);
    font-size: 12px;
    font-weight: 500;
    cursor: pointer;
    flex-shrink: 0;
    transition: border-color 140ms var(--ease), color 140ms var(--ease);
  }
  .tech-btn:hover {
    border-color: var(--line2);
    color: var(--ink);
  }
  .tech-chev {
    transition: transform 180ms var(--ease);
  }
  .tech-chev.open {
    transform: rotate(180deg);
  }

  /* Expandable Metadata Panel */
  .verify-details-panel {
    display: flex;
    flex-direction: column;
    gap: 0.85rem;
    padding-top: 0.35rem;
  }
  .vd-asof {
    display: flex;
    align-items: center;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 0.5rem;
    padding: 0.5rem 0.7rem;
    background: var(--surf2);
    border: 1px solid var(--line);
    border-radius: 7px;
  }
  .asof-wrap {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
  }
  .asof-sel {
    background: var(--bg-deep);
    border: 1px solid var(--line2);
    border-radius: 6px;
    padding: 0.22rem 0.45rem;
    color: var(--ink);
    font-size: 12px;
    cursor: pointer;
    outline: none;
  }
  .asof-sel:focus-visible {
    border-color: var(--amber);
  }
  .trust-checks {
    display: flex;
    flex-direction: column;
    border-top: 1px solid var(--line);
  }
  .tc-row {
    display: grid;
    grid-template-columns: 18px minmax(0, 1fr);
    gap: 0.6rem;
    align-items: start;
    padding: 0.52rem 0.1rem;
    border-bottom: 1px solid var(--line);
  }
  .tc-ico {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    margin-top: 2px;
  }
  .tc-body {
    display: flex;
    flex-direction: column;
    gap: 0.08rem;
    min-width: 0;
  }
  .tc-title {
    font-size: 13px;
    font-weight: 600;
    color: var(--ink);
    line-height: 1.3;
  }
  .tc-sum {
    line-height: 1.4;
  }
  .tech-kv {
    margin: 0;
    padding: 0.65rem 0.8rem;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 8px;
    display: grid;
    grid-template-columns: 96px minmax(0, 1fr);
    gap: 0.3rem 0.65rem;
    font-size: 12px;
  }
  .tech-kv dt {
    color: var(--mut2);
  }
  .tech-kv dd {
    margin: 0;
    color: var(--ink2);
    word-break: break-all;
  }
  .kv-links {
    display: flex;
    flex-wrap: wrap;
    gap: 0.35rem 0.65rem;
  }
  .exp-link {
    color: var(--amber);
    text-decoration: none;
  }
  .exp-link:hover {
    text-decoration: underline;
  }
  .zk-block {
    display: flex;
    flex-direction: column;
    gap: 0.36rem;
    padding: 0.72rem 0.2rem;
    border-top: 1px solid var(--line);
    border-bottom: 1px solid var(--line);
  }
  .zk-block.bad {
    border-top-color: var(--bad-line);
    border-bottom-color: var(--bad-line);
  }
  .zk-top {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.45rem 0.75rem;
    flex-wrap: wrap;
  }
  .zk-left {
    display: inline-flex;
    align-items: baseline;
    gap: 0.4rem;
    flex-wrap: wrap;
  }
  .zk-kicker {
    font-size: 10.5px;
    font-weight: 700;
    letter-spacing: 0.06em;
    color: var(--mut);
  }
  .zk-tier {
    font-size: 12px;
    font-weight: 600;
    color: var(--ink);
  }
  .zk-qual {
    font-size: 11.5px;
    font-weight: 600;
  }
  .zk-meta {
    display: flex;
    align-items: center;
    gap: 0.42rem;
    flex-wrap: wrap;
    color: var(--mut);
  }
  .zk-note {
    margin: 0;
    font-size: 12.5px;
    line-height: 1.48;
    color: var(--ink2);
  }
  .xs { font-size: 11.5px; }
  .sm { font-size: var(--text-sm); }
  .ok { color: var(--ok); }
  .amber { color: var(--amber); }
  .bad { color: var(--bad); }
  .mut { color: var(--mut); }
  .mut2 { color: var(--mut2); }
  .ink2 { color: var(--ink2); font-weight: 500; }
</style>
