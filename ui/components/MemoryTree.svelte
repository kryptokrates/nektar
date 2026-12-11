<script lang="ts">
  import type {
    FeedFragment,
    FragmentClaim,
    FragmentRevision,
    MemoryBacklink,
    MemoryDeepLink,
    Receipt,
    RepoBlob,
    RepoCommit,
    RepoTreeEntry,
    State,
    VerifyReceiptPayload
  } from '../lib/types'
  import { downloadReceiptBundle, operatorFetch, operatorJSON, postJSON, proveReceiptBundle } from '../lib/api'
  import {
    buildInlineDiffStream,
    computeClientDiff,
    enrichDiffLines,
    formatFreshnessLabel,
    formatRightsLabel,
    normalizeFreshnessOption,
    normalizeRightsOption,
    summarizeInlineDiff
  } from '../lib/diff'
  import { fmtSatsLabel, SATS_TOOLTIP } from '../lib/copy'
  import { agoUnix, decodeInline, firstLine, fmtBytes, prettyMemoryName, shortHash, shortSha } from '../lib/format'
  import { receiptKey, type FactConnections } from '../lib/graph'
  import { buildMemoryHref, parseWikiMemoryLinks, splitHighlightedSegments } from '../lib/router'
  import { CLEARANCE_TIERS, clearanceTierForLevel, splitIntoAtomicClaims } from '../lib/trust'
  import { modalityLabel } from '../lib/governance'
  import { buildWocBlockUrl, buildWocTxUrl } from '../lib/proofChain'

  interface Props {
    s: State
    fact: FeedFragment
    links: FactConnections
    deepLink?: MemoryDeepLink | null
    marketEnabled: boolean
    developerMode?: boolean
    proving: boolean
    anchoring: boolean
    onAnchorShard: (shard: string) => Promise<void>
    onProveFact: (f: FeedFragment) => Promise<void>
    onOpenProof: (r: Receipt) => void
    onOpenMemory?: (shard: string, seq?: number, opts?: { receipt?: string; cite?: number }) => void
    onInspectReceipt?: (token: string) => void
    onTestInPlayground?: (shard: string) => void
    onDismissDeepLink?: () => void
    onOpenShelf: (shard: string) => void
    onForgetFact: (shard: string, seq: number) => void
    onRefresh: () => Promise<void>
    onToast: (msg: string, isErr?: boolean) => void
  }

  let {
    s,
    fact,
    links,
    deepLink = null,
    marketEnabled,
    developerMode = false,
    proving,
    anchoring,
    onAnchorShard,
    onProveFact,
    onOpenProof,
    onOpenMemory,
    onInspectReceipt,
    onTestInPlayground,
    onDismissDeepLink,
    onOpenShelf,
    onForgetFact,
    onRefresh,
    onToast
  }: Props = $props()

  const activeBranch = $derived(fact.activeBranch || 'main')
  const branches = $derived(fact.branches && fact.branches.length > 0 ? fact.branches : ['main'])

  // Ordered newest -> oldest for top-down Git commit rail
  const allRevisions = $derived.by<FragmentRevision[]>(() => {
    if (fact.revisions && fact.revisions.length > 0) {
      return [...fact.revisions].reverse()
    }
    return [
      {
        rev: 1,
        branch: 'main',
        commitHash: fact.commitHash || fact.hdp,
        text: fact.text,
        message: 'Initial memory',
        author: 'local',
        timestamp: fact.createdAt,
        anchorTxid: fact.anchorTxid,
        blockHeight: fact.blockHeight,
        settled: Boolean(fact.settled),
        diff: [{ op: '+', text: fact.text }]
      }
    ]
  })

  let branchFilterOnly = $state(false)
  const revisions = $derived.by(() => {
    if (!branchFilterOnly || branches.length <= 1) return allRevisions
    return allRevisions.filter((r) => (r.branch || 'main') === activeBranch)
  })

  const latestRev = $derived(revisions[0] ?? allRevisions[0])
  const isSealed = $derived(Boolean(fact.settled || fact.anchorTxid))
  const isAutoAnchor = $derived((s.anchorPolicy?.mode ?? 'auto') === 'auto')
  const clearanceTier = $derived(clearanceTierForLevel(fact.level))

  const claimsList = $derived.by<FragmentClaim[]>(() => {
    if (fact.claims && fact.claims.length > 0) return fact.claims
    return splitIntoAtomicClaims(fact.text || '').map((c) => ({
      index: c.index,
      text: c.text,
      active: true,
      status: 'active' as const
    }))
  })
  const activeClaimsCount = $derived(claimsList.filter((c) => c.active).length)
  const retiredClaimsCount = $derived(claimsList.filter((c) => !c.active).length)

  // Interactive claim state
  let selectedClaimIdx = $state<number | null>(null)
  let claimSupersedeIdx = $state<number | null>(null)
  let claimReplacementDraft = $state('')
  let claimBusy = $state(false)
  let claimProvingIdx = $state<number | null>(null)
  let scopeBusy = $state(false)

  async function changeNoteScope(e: Event) {
    const sel = e.currentTarget as HTMLSelectElement
    const nextLevel = Number(sel.value)
    if (!Number.isFinite(nextLevel) || nextLevel === clearanceTier.level || scopeBusy) {
      sel.value = String(clearanceTier.level)
      return
    }
    scopeBusy = true
    try {
      const targetTier = clearanceTierForLevel(nextLevel)
      const res = await operatorFetch(
        'POST',
        `/v1/memories/${encodeURIComponent(fact.shard)}/fragment/${fact.seq}/scope`,
        { level: nextLevel },
        `Set note access to ${targetTier.label}`
      )
      if (!res) {
        sel.value = String(clearanceTier.level)
        return
      }
      const j = (await res.json().catch(() => ({}))) as { ok?: boolean; error?: string; fragment?: { seq?: number } }
      if (!res.ok || j.error) {
        sel.value = String(clearanceTier.level)
        onToast(j.error ?? 'Could not change note access', true)
        return
      }
      onToast(`Access set to ${targetTier.label}`)
      await onRefresh()
      if (j.fragment?.seq && j.fragment.seq !== fact.seq) {
        onOpenMemory?.(fact.shard, j.fragment.seq)
      }
    } finally {
      scopeBusy = false
    }
  }

  // Revision history collapsed by default so claims & clearance own the inspector
  let showHistory = $state(false)
  let lineageOpen = $state(false)

  let expandedRev = $state<number | null>(null)
  let diffMode = $state<'inline' | 'lines'>('inline')
  let lastFactKey = $state('')

  // Compare two revisions state
  let compareOpen = $state(false)
  let compareFromRev = $state<number>(1)
  let compareToRev = $state<number>(1)

  // Branch & Git toolbar progressive disclosure
  let gitControlsOpen = $state(false)
  let branchFormOpen = $state(false)
  let newBranchName = $state('')
  let branchBusy = $state(false)
  let restoreBusyRev = $state<number | null>(null)
  let moreMenuOpen = $state(false)
  const showGitControls = $derived(
    developerMode || gitControlsOpen || branches.length > 1 || branchFormOpen || compareOpen
  )

  // Direct Market publish & conditions state
  let marketEditOpen = $state(false)
  let publishBusy = $state(false)
  let priceDraft = $state('150')
  let rightsDraft = $state<'inference_only' | 'distill_resellable'>('inference_only')
  let freshnessDraft = $state<'ephemeral' | 'versioned' | 'evergreen'>('versioned')

  const isListedLive = $derived(Boolean(links.listing?.active))

  // Reset contextual panels when switching memories
  $effect(() => {
    const key = `${fact.shard}#${fact.seq}:${allRevisions.length}:${activeBranch}`
    if (key !== lastFactKey) {
      lastFactKey = key
      expandedRev = allRevisions.length > 1 ? allRevisions[0].rev : null
      compareFromRev = allRevisions[allRevisions.length - 1]?.rev ?? 1
      compareToRev = allRevisions[0]?.rev ?? 1
      editing = false
      gitControlsOpen = false
      branchFormOpen = false
      linkMenuOpen = false
      moreMenuOpen = false
      showFiles = false
      showTech = false
      showHistory = false
      lineageOpen = false
      selectedClaimIdx = null
      claimSupersedeIdx = null
      claimReplacementDraft = ''
      shredConfirm = false
    }
  })

  // Notebook Share & Sync state (always bound to the inspected notebook fact.shard)
  interface SyncSubscriptionRow {
    subId: string
    role: string
    shard: string
    targetShard?: string
    buyerPub?: string
    sellerPub?: string
    lastBlogsSeq?: number
    active: boolean
  }
  interface SyncStatusPayload {
    enabled?: boolean
    identityPub?: string
    headCommits?: Record<string, string>
    subscriptions?: SyncSubscriptionRow[]
  }
  let shareOpen = $state(false)
  let syncBusy = $state(false)
  let sharePeerInput = $state('')
  let shareMutual = $state(false)
  let shareInviteOut = $state('')
  let followInviteInput = $state('')
  let syncStatus = $state<SyncStatusPayload | null>(null)
  let lastShareShard = $state('')

  const activeHeadCommit = $derived(syncStatus?.headCommits?.[fact.shard] ?? '')
  const activeSubscribers = $derived(
    (syncStatus?.subscriptions ?? []).filter((r) => r.active && r.role === 'subscriber' && r.shard === fact.shard)
  )
  const activeFollowedPeers = $derived(
    (syncStatus?.subscriptions ?? []).filter(
      (r) => r.active && r.role === 'buyer' && (r.targetShard === fact.shard || r.shard === fact.shard)
    )
  )
  const activeShareCount = $derived(activeSubscribers.length + activeFollowedPeers.length)

  async function refreshSyncStatus() {
    const res = await operatorJSON<SyncStatusPayload>('GET', '/v1/sync/status', undefined, 'Load sync status')
    if (res?.ok && res.data) {
      syncStatus = res.data
    }
  }

  $effect(() => {
    const sh = fact.shard
    if (sh !== lastShareShard) {
      lastShareShard = sh
      shareInviteOut = ''
      void refreshSyncStatus()
    }
  })

  $effect(() => {
    if (shareOpen) {
      void refreshSyncStatus()
    }
  })

  async function shareCurrentNotebook() {
    const peer = sharePeerInput.trim()
    if (!peer || syncBusy) return
    syncBusy = true
    try {
      const res = await operatorJSON<{ inviteToken?: string; bboxSent?: boolean; mutualRequested?: boolean; error?: string }>(
        'POST',
        '/v1/sync',
        { action: 'share', memory: fact.shard, peer, mutual: shareMutual },
        `Share ${prettyMemoryName(fact.shard)}`
      )
      if (!res?.ok) {
        onToast(res?.data?.error || 'Could not share notebook', true)
        return
      }
      shareInviteOut = res.data.inviteToken ?? ''
      await operatorJSON('POST', '/v1/sync', { action: 'push', memory: fact.shard }, 'Sync shared commits')
      sharePeerInput = ''
      await refreshSyncStatus()
      onToast(
        res.data.bboxSent
          ? `Shared ${prettyMemoryName(fact.shard)} with ${peer}${res.data.mutualRequested ? ' & asked them to share back' : ''}`
          : 'Invite token created — copy to share with your peer'
      )
    } finally {
      syncBusy = false
    }
  }

  async function followInviteStream() {
    const invite = followInviteInput.trim()
    if (!invite || syncBusy) return
    syncBusy = true
    try {
      const res = await operatorJSON<{ ok?: boolean; error?: string }>(
        'POST',
        '/v1/sync',
        { action: 'join', invite, memory: fact.shard },
        `Follow peer into ${prettyMemoryName(fact.shard)}`
      )
      if (!res?.ok) {
        onToast(res?.data?.error || 'Invalid or unauthorized invite token', true)
        return
      }
      followInviteInput = ''
      await refreshSyncStatus()
      await onRefresh()
      onToast(`Following peer stream in ${prettyMemoryName(fact.shard)}`)
    } finally {
      syncBusy = false
    }
  }

  async function revokeSubscriber(peerPub: string) {
    if (!peerPub || syncBusy) return
    syncBusy = true
    try {
      const res = await operatorJSON<{ newEpoch?: number; error?: string }>(
        'POST',
        '/v1/sync',
        { action: 'revoke', memory: fact.shard, peer: peerPub },
        `Revoke access to ${prettyMemoryName(fact.shard)}`
      )
      if (!res?.ok) {
        onToast(res?.data?.error || 'Could not revoke access', true)
        return
      }
      await refreshSyncStatus()
      onToast(`Revoked access · rotated key to epoch #${res.data.newEpoch ?? '?'}`)
    } finally {
      syncBusy = false
    }
  }

  async function syncNotebookNow() {
    if (syncBusy) return
    syncBusy = true
    try {
      const res = await operatorJSON<{ error?: string }>(
        'POST',
        '/v1/sync',
        { action: 'now', memory: fact.shard },
        'Sync notebook commits'
      )
      if (!res?.ok) {
        onToast(res?.data?.error || 'Sync failed', true)
        return
      }
      await refreshSyncStatus()
      await onRefresh()
      onToast(`Synced ${prettyMemoryName(fact.shard)}`)
    } finally {
      syncBusy = false
    }
  }

  function findSourceFact(shard: string, seq?: number): FeedFragment | null {
    if (!shard) return null
    const list = s.feed ?? []
    if (typeof seq === 'number') {
      const exact = list.find((item) => item.shard === shard && item.seq === seq)
      if (exact) return exact
    }
    return list.find((item) => item.shard === shard) ?? null
  }

  let retractBusy = $state(false)
  let shredConfirm = $state(false)

  async function ackPendingCascadeForFact() {
    const ids = (s.cascadeInbox ?? [])
      .filter(
        (item) =>
          item.derivedShard === fact.shard &&
          (item.newDerivedSeq === fact.seq || item.oldDerivedSeq === fact.seq)
      )
      .map((item) => item.id)
      .filter(Boolean)
    if (ids.length > 0) {
      await postJSON('/v1/inbox/cascade/ack', { ids }).catch(() => {})
    }
  }

  async function retractMemory() {
    if (retractBusy || fact.retracted) return
    retractBusy = true
    try {
      const r = await postJSON<{ ok?: boolean; retractedAtBlock?: number; error?: string }>('/v1/tools/forget', {
        shard: fact.shard,
        seq: fact.seq,
        gdprShred: false,
        reason: 'Operator non-destructive retraction'
      })
      if (!r.ok || r.data.error) {
        onToast(r.data.error ?? 'Could not retract memory', true)
        return
      }
      await ackPendingCascadeForFact()
      onToast(
        r.data.retractedAtBlock
          ? `Marked outdated (as of Block #${r.data.retractedAtBlock.toLocaleString('en-US')}) · older proofs stay verifiable`
          : 'Marked outdated · older proofs stay verifiable'
      )
      await onRefresh()
    } finally {
      retractBusy = false
    }
  }

  async function shredMemoryGdpr() {
    if (retractBusy) return
    retractBusy = true
    try {
      const r = await postJSON<{ ok?: boolean; error?: string }>('/v1/tools/forget', {
        shard: fact.shard,
        seq: fact.seq,
        gdprShred: true,
        reason: 'GDPR cryptographic key shred'
      })
      if (!r.ok || r.data.error) {
        onToast(r.data.error ?? 'Could not shred decryption key', true)
        return
      }
      await ackPendingCascadeForFact()
      shredConfirm = false
      onToast('Decryption key shredded (GDPR) · ciphertext unrecoverable')
      await onRefresh()
    } finally {
      retractBusy = false
    }
  }

  async function supersedeClaim(claim: FragmentClaim, e: Event) {
    e.preventDefault()
    const nextText = claimReplacementDraft.trim()
    if (!nextText || claimBusy) return
    claimBusy = true
    try {
      const r = await postJSON<{
        ok?: boolean
        error?: string
        fragment?: { shard?: string; seq?: number; cascadedDerivations?: Array<{ status?: string }> }
      }>(
        `/v1/memories/${encodeURIComponent(fact.shard)}/fragment/${fact.seq}/claim`,
        { claimIndex: claim.index, action: 'supersede', replacementText: nextText }
      )
      if (!r.ok) {
        onToast(r.data.error ?? 'Could not update claim', true)
        return
      }
      claimSupersedeIdx = null
      selectedClaimIdx = null
      claimReplacementDraft = ''
      await ackPendingCascadeForFact()
      onDismissDeepLink?.()
      const cascadedCount = (r.data.fragment?.cascadedDerivations ?? []).filter((c) => c.status === 'updated').length
      onToast(
        cascadedCount > 0
          ? `Sentence updated · ${cascadedCount} linked ${cascadedCount === 1 ? 'note' : 'notes'} auto-updated`
          : 'Sentence updated'
      )
      await onRefresh()
      if (claimsList.length <= 1 && r.data.fragment?.seq && r.data.fragment.seq !== fact.seq) {
        onOpenMemory?.(r.data.fragment.shard || fact.shard, r.data.fragment.seq)
      }
    } finally {
      claimBusy = false
    }
  }

  async function contradictClaim(claim: FragmentClaim) {
    if (claimBusy) return
    claimBusy = true
    try {
      const r = await postJSON<{ ok?: boolean; error?: string }>(
        `/v1/memories/${encodeURIComponent(fact.shard)}/fragment/${fact.seq}/claim`,
        { claimIndex: claim.index, action: 'contradict' }
      )
      if (!r.ok) {
        onToast(r.data.error ?? 'Could not contradict claim', true)
        return
      }
      selectedClaimIdx = null
      claimSupersedeIdx = null
      await ackPendingCascadeForFact()
      onDismissDeepLink?.()
      onToast('Sentence marked outdated')
      await onRefresh()
    } finally {
      claimBusy = false
    }
  }

  async function proveSingleClaim(claim: FragmentClaim) {
    if (claimProvingIdx !== null) return
    claimProvingIdx = claim.index
    try {
      const res = await proveReceiptBundle({
        memory: fact.shard,
        seq: fact.seq,
        claim: claim.index,
        allowUnanchored: !isSealed
      })
      if (!res.ok || !res.bundle) {
        onToast(res.error ?? 'Could not prove selected claim', true)
        return
      }
      const fname = downloadReceiptBundle(res.bundle, `${fact.shard}-${fact.seq}-claim-${claim.index + 1}`)
      onToast(`Downloaded selective proof ${fname}`)
      await onRefresh()
    } finally {
      claimProvingIdx = null
    }
  }

  // Deep-link Citation Context, auto-focus (?rev=, ?action=edit|diff), Copy Link menu, and Backlinks
  let linkMenuOpen = $state(false)
  let citeReceipt = $state<VerifyReceiptPayload | null>(null)
  let citeLoading = $state(false)
  let backlinks = $state<MemoryBacklink[]>([])
  let lastAppliedLinkNonce = 0
  let citeReqId = 0
  let backlinkReqId = 0

  $effect(() => {
    const tok = deepLink?.receipt?.trim() || ''
    if (!tok) {
      citeReceipt = null
      citeLoading = false
      return
    }
    const id = ++citeReqId
    citeLoading = true
    void fetch(`/v1/verify/${encodeURIComponent(tok)}`, { headers: { accept: 'application/json' } })
      .then((r) => (r.ok ? r.json() : null))
      .then((j) => {
        if (id === citeReqId && j) citeReceipt = j as VerifyReceiptPayload
      })
      .catch(() => {
        if (id === citeReqId) citeReceipt = null
      })
      .finally(() => {
        if (id === citeReqId) citeLoading = false
      })
  })

  $effect(() => {
    const sh = fact.shard
    const sq = fact.seq
    const id = ++backlinkReqId
    void fetch(`/v1/memory-backlinks?shard=${encodeURIComponent(sh)}&seq=${sq}`)
      .then((r) => (r.ok ? r.json() : null))
      .then((j: { backlinks?: MemoryBacklink[] } | null) => {
        if (id === backlinkReqId) backlinks = j?.backlinks ?? []
      })
      .catch(() => {
        if (id === backlinkReqId) backlinks = []
      })
  })

  $effect(() => {
    if (!deepLink || deepLink.nonce === lastAppliedLinkNonce) return
    if (deepLink.shard !== fact.shard || (deepLink.seq && deepLink.seq !== fact.seq)) return
    lastAppliedLinkNonce = deepLink.nonce

    if (deepLink.rev) {
      const targetRev = deepLink.rev.toLowerCase()
      const hit = allRevisions.find(
        (r) =>
          (r.commitHash && r.commitHash.toLowerCase().startsWith(targetRev)) ||
          String(r.rev) === targetRev
      )
      if (hit) {
        expandedRev = hit.rev
        showHistory = true
      }
    }
    if (deepLink.action === 'edit') {
      startEdit()
    } else if (deepLink.action === 'diff' && allRevisions.length > 1) {
      compareOpen = true
      showHistory = true
      if (deepLink.fromRev && allRevisions.some((r) => r.rev === deepLink.fromRev)) {
        compareFromRev = deepLink.fromRev
      }
      if (deepLink.toRev && allRevisions.some((r) => r.rev === deepLink.toRev)) {
        compareToRev = deepLink.toRev
      }
    }
  })

  const matchedCiteSource = $derived.by(() => {
    const srcs = citeReceipt?.sources ?? []
    if (srcs.length === 0) return null
    if (deepLink?.cite) {
      const byIdx = srcs.find((x) => x.index === deepLink.cite)
      if (byIdx) return byIdx
    }
    return srcs.find((x) => x.shard === fact.shard && x.seq === fact.seq) ?? srcs[0] ?? null
  })

  const highlightedQuote = $derived(
    (deepLink?.quote || matchedCiteSource?.matchedText || '').trim()
  )

  async function copyMemoryLink(kind: 'url' | 'rev' | 'md' | 'wiki') {
    const origin = typeof window !== 'undefined' ? window.location.origin : 'http://127.0.0.1:18420'
    const baseHref = buildMemoryHref({ origin, shard: fact.shard, seq: fact.seq })
    let out = baseHref
    let label = 'Memory link'
    if (kind === 'rev') {
      const sha = shortSha(latestRev?.commitHash || fact.commitHash || fact.hdp || '')
      out = buildMemoryHref({ origin, shard: fact.shard, seq: fact.seq, rev: sha || undefined })
      label = 'Pinned revision link'
    } else if (kind === 'md') {
      out = `[${fact.shard}#${fact.seq}](${baseHref})`
      label = 'Markdown link'
    } else if (kind === 'wiki') {
      out = `[[${fact.shard}#${fact.seq}]]`
      label = 'Wiki reference'
    }
    linkMenuOpen = false
    await navigator.clipboard.writeText(out).catch(() => {})
    onToast(`${label} copied`)
  }

  // Sync draft market fields whenever listing changes
  $effect(() => {
    priceDraft = String(links.listing?.priceSats ?? 150)
    rightsDraft = normalizeRightsOption(links.listing?.usageRights)
    freshnessDraft = normalizeFreshnessOption(links.listing?.freshnessClass)
  })

  const compareDiff = $derived.by(() => {
    if (!compareOpen) return []
    const base = allRevisions.find((r) => r.rev === compareFromRev)
    const target = allRevisions.find((r) => r.rev === compareToRev)
    if (!base || !target) return []
    return computeClientDiff(base.text, target.text)
  })

  // Inline revision editor
  let editing = $state(false)
  let editDraft = $state('')
  let editMsg = $state('')
  let editBusy = $state(false)

  function startEdit() {
    editDraft = fact.text
    editMsg = ''
    editing = true
  }

  async function saveRevision(e: Event) {
    e.preventDefault()
    const clean = editDraft.trim()
    if (!clean || editBusy) return
    editBusy = true
    try {
      const r = await fetch(`/v1/memories/${encodeURIComponent(fact.shard)}/fragment/${fact.seq}`, {
        method: 'PUT',
        headers: { 'content-type': 'application/json', 'X-Nektar-CSRF': '1' },
        body: JSON.stringify({ text: clean, message: editMsg.trim() || undefined })
      })
      const j = (await r.json().catch(() => ({}))) as {
        error?: string
        shard?: string
        seq?: number
        cascadedDerivations?: Array<{ status?: string }>
      }
      if (!r.ok) {
        onToast(j.error ?? 'Could not save revision', true)
        return
      }
      editing = false
      await ackPendingCascadeForFact()
      onDismissDeepLink?.()
      const cascadedCount = (j.cascadedDerivations ?? []).filter((c) => c.status === 'updated').length
      if (cascadedCount > 0) {
        onToast(`Saved · ${cascadedCount} linked ${cascadedCount === 1 ? 'note' : 'notes'} auto-updated`)
      } else {
        onToast(isAutoAnchor ? 'Saved · locking shortly' : 'Saved new version')
      }
      await onRefresh()
      if (j.seq && j.seq !== fact.seq) {
        onOpenMemory?.(j.shard || fact.shard, j.seq)
      }
    } finally {
      editBusy = false
    }
  }

  async function createBranch(e: Event) {
    e.preventDefault()
    const name = newBranchName.trim()
    if (!name || branchBusy) return
    branchBusy = true
    try {
      const r = await postJSON<{ ok?: boolean; error?: string }>(
        `/v1/memories/${encodeURIComponent(fact.shard)}/fragment/${fact.seq}/branch`,
        { name }
      )
      if (!r.ok) {
        onToast(r.data.error ?? 'Could not create branch', true)
        return
      }
      newBranchName = ''
      branchFormOpen = false
      onToast(`Switched to new branch '${name}'`)
      await onRefresh()
    } finally {
      branchBusy = false
    }
  }

  async function checkoutBranch(branch: string) {
    if (!branch || branch === activeBranch || branchBusy) return
    branchBusy = true
    try {
      const r = await postJSON<{ ok?: boolean; error?: string }>(
        `/v1/memories/${encodeURIComponent(fact.shard)}/fragment/${fact.seq}/checkout`,
        { branch }
      )
      if (!r.ok) {
        onToast(r.data.error ?? 'Could not switch branch', true)
        return
      }
      onToast(`Checked out '${branch}'`)
      await onRefresh()
    } finally {
      branchBusy = false
    }
  }

  async function restoreRevision(rev: number) {
    if (restoreBusyRev !== null) return
    restoreBusyRev = rev
    try {
      const r = await postJSON<{ ok?: boolean; shard?: string; seq?: number; error?: string }>(
        `/v1/memories/${encodeURIComponent(fact.shard)}/fragment/${fact.seq}/restore`,
        { rev }
      )
      if (!r.ok) {
        onToast(r.data.error ?? `Could not restore v${rev}`, true)
        return
      }
      await ackPendingCascadeForFact()
      onDismissDeepLink?.()
      onToast(`Restored v${rev} as new revision on ${activeBranch}`)
      await onRefresh()
      if (r.data.seq && r.data.seq !== fact.seq) {
        onOpenMemory?.(r.data.shard || fact.shard, r.data.seq)
      }
    } finally {
      restoreBusyRev = null
    }
  }

  async function toggleMarketPublish() {
    if (publishBusy) return
    publishBusy = true
    try {
      if (isListedLive) {
        const r = await operatorFetch(
          'PATCH',
          `/v1/market/listings/${encodeURIComponent(fact.shard)}`,
          { active: false },
          'Pause Market listing'
        )
        if (r && r.ok) {
          onToast(`${prettyMemoryName(fact.shard)} paused in Store`)
          await onRefresh()
        }
      } else {
        if (!isSealed) {
          await onAnchorShard(fact.shard)
        }
        const priceSats = Math.max(1, parseInt(priceDraft, 10) || 150)
        const r = await postJSON<{ ok?: boolean; error?: string }>('/v1/tools/sellCapsule', {
          memory: fact.shard,
          domains: links.listing?.domains?.length ? links.listing.domains : [fact.shard],
          priceSats,
          usageRights: rightsDraft,
          freshnessClass: freshnessDraft,
          description: fact.text.slice(0, 140),
          active: true
        })
        if (!r.ok || r.data.ok === false) {
          onToast(r.data.error ?? 'Could not list in Store', true)
          return
        }
        onToast(`Listed in Store (${fmtSatsLabel(priceSats)})`)
        await onRefresh()
      }
    } finally {
      publishBusy = false
    }
  }

  async function saveMarketConditions(e: Event) {
    e.preventDefault()
    if (publishBusy) return
    publishBusy = true
    try {
      const priceSats = Math.max(1, parseInt(priceDraft, 10) || 150)
      if (links.listing) {
        const r = await operatorFetch(
          'PATCH',
          `/v1/market/listings/${encodeURIComponent(fact.shard)}`,
          {
            priceSats,
            usageRights: rightsDraft,
            freshnessClass: freshnessDraft,
            active: true
          },
          'Update Store listing'
        )
        if (r && r.ok) {
          marketEditOpen = false
          onToast(`Updated listing (${fmtSatsLabel(priceSats)} · ${formatRightsLabel(rightsDraft)})`)
          await onRefresh()
        }
      } else {
        if (!isSealed) await onAnchorShard(fact.shard)
        const r = await postJSON<{ ok?: boolean; error?: string }>('/v1/tools/sellCapsule', {
          memory: fact.shard,
          domains: [fact.shard],
          priceSats,
          usageRights: rightsDraft,
          freshnessClass: freshnessDraft,
          description: fact.text.slice(0, 140),
          active: true
        })
        if (r.ok && r.data.ok !== false) {
          marketEditOpen = false
          onToast(`Listed in Store (${fmtSatsLabel(priceSats)})`)
          await onRefresh()
        }
      }
    } finally {
      publishBusy = false
    }
  }

  // Open or generate a live proof directly in Check Proof
  let viewProofBusy = $state(false)
  async function viewNoteProof() {
    if (viewProofBusy) return
    const existing = links.proofs[0]
    if (existing) {
      if (existing.token && onInspectReceipt) onInspectReceipt(existing.token)
      else onOpenProof(existing)
      return
    }
    viewProofBusy = true
    try {
      const res = await proveReceiptBundle({ memory: fact.shard, seq: fact.seq, allowUnanchored: !isSealed })
      const tok = typeof res.bundle?.receiptToken === 'string' ? res.bundle.receiptToken : ''
      if (!res.ok || !tok) {
        onToast(res.error ?? 'Could not prepare proof', true)
        return
      }
      await onRefresh()
      if (onInspectReceipt) onInspectReceipt(tok)
      else await onProveFact(fact)
    } finally {
      viewProofBusy = false
    }
  }

  // Copy proof code directly from sealed memory
  let copyBusy = $state(false)
  async function copyProofCode() {
    if (copyBusy) return
    const existingTok = links.proofs[0]?.token
    if (existingTok) {
      await navigator.clipboard.writeText(existingTok).catch(() => {})
      onToast('Proof code copied')
      return
    }
    copyBusy = true
    try {
      const res = await proveReceiptBundle({ memory: fact.shard, seq: fact.seq, allowUnanchored: !isSealed })
      const tok = typeof res.bundle?.receiptToken === 'string' ? res.bundle.receiptToken : ''
      if (!res.ok || !tok) {
        onToast(res.error ?? 'Could not copy proof code', true)
        return
      }
      await navigator.clipboard.writeText(tok).catch(() => {})
      onToast('Proof code copied')
      await onRefresh()
    } finally {
      copyBusy = false
    }
  }

  // Quiet disclosure: Files & technical details
  let showFiles = $state(false)
  let showTech = $state(false)
  let repoLoading = $state(false)
  let repoEntries = $state<RepoTreeEntry[]>([])
  let repoBlobs = $state<Record<string, RepoBlob>>({})
  let repoCommits = $state<RepoCommit[]>([])
  let activeFilePath = $state<string | null>(null)

  async function toggleFiles() {
    showFiles = !showFiles
    if (!showFiles) return
    repoLoading = true
    try {
      const r = await fetch(`/v1/memories/${encodeURIComponent(fact.shard)}`)
      if (!r.ok) return
      const data = (await r.json()) as {
        commits?: RepoCommit[]
        tree?: { entries?: RepoTreeEntry[] }
        blobs?: Record<string, RepoBlob>
      }
      repoCommits = data.commits ?? []
      repoEntries = data.tree?.entries ?? []
      repoBlobs = data.blobs ?? {}
    } finally {
      repoLoading = false
    }
  }

  async function exportCapsule() {
    const url = `/v1/memories/${encodeURIComponent(fact.shard)}/capsule?branch=${encodeURIComponent(activeBranch)}&download=1`
    const r = await operatorFetch('GET', url, undefined, `Export ${fact.shard}.nkt`)
    if (!r || !r.ok) {
      onToast('Export failed', true)
      return
    }
    const blob = await r.blob()
    const a = document.createElement('a')
    a.href = URL.createObjectURL(blob)
    a.download = `${fact.shard}.nkt`
    a.click()
    URL.revokeObjectURL(a.href)
    onToast(`Exported ${fact.shard}.nkt`)
  }

  function explorerUrl(txid?: string): string {
    return buildWocTxUrl(txid, s.network)
  }

  function blockExplorerUrl(height?: number): string {
    return buildWocBlockUrl(height, s.network)
  }

  const activeFileEntry = $derived(repoEntries.find((e) => e.path === activeFilePath) ?? null)
  const activeFileText = $derived(
    activeFileEntry && repoBlobs[activeFileEntry.blobHash] ? decodeInline(repoBlobs[activeFileEntry.blobHash].inline) : ''
  )
</script>

<div class="tree-pane">
  <!-- Header + Calm Actions -->
  <header class="tp-head">
    <div class="tp-title">
      <h2>{prettyMemoryName(fact.shard)}</h2>
      <div class="tp-status">
        {#if fact.retracted}
          <span class="bad" data-testid="memory-retracted-badge">
            Outdated{#if developerMode && fact.retractedAtBlock} · Block #{fact.retractedAtBlock.toLocaleString()}{/if}
          </span>
        {:else if isSealed}
          <span class="ok">Locked</span>
        {:else}
          <span class="amber">Draft</span>
        {/if}
        <span class="mut">·</span>
        {#if fact.retracted}
          <span class={fact.level >= 50 ? 'amber' : 'mut'} data-testid="memory-clearance-label">{clearanceTier.label}</span>
        {:else}
          <label class="scope-inline-wrap" title={clearanceTier.description}>
            <span class="sr-only">Who can read this note</span>
            <select
              class="scope-inline-sel {fact.level >= 50 ? 'amber' : ''}"
              value={clearanceTier.level}
              disabled={scopeBusy}
              onchange={changeNoteScope}
              data-testid="memory-clearance-label"
            >
              {#each CLEARANCE_TIERS as ct (ct.id)}
                <option value={ct.level}>{ct.label}</option>
              {/each}
            </select>
          </label>
        {/if}
        {#if allRevisions.length > 1}
          <span class="mut">·</span>
          <span class="mut">v{allRevisions.length}</span>
        {/if}
        {#if developerMode && fact.modality && fact.modality !== 'fact'}
          <span class="mut">·</span>
          <span class="amber" data-testid="memory-modality-label">{modalityLabel(fact.modality)}</span>
        {/if}
      </div>
    </div>

    <div class="git-toolbar" role="toolbar" aria-label="Note actions">
      {#if showGitControls}
        {#if developerMode || branches.length > 1 || branchFormOpen}
          <label class="branch-wrap">
            <span class="sr-only">Active branch</span>
            <svg viewBox="0 0 16 16" width="13" height="13" aria-hidden="true" class="b-ico">
              <circle cx="4.5" cy="3.5" r="1.8" fill="none" stroke="currentColor" stroke-width="1.4" />
              <circle cx="4.5" cy="12.5" r="1.8" fill="none" stroke="currentColor" stroke-width="1.4" />
              <circle cx="11.5" cy="6.5" r="1.8" fill="none" stroke="currentColor" stroke-width="1.4" />
              <path d="M4.5 5.3v5.4M4.5 5.3c0 2.5 5 1.2 7 1.2" fill="none" stroke="currentColor" stroke-width="1.4" />
            </svg>
            <select
              class="branch-sel mono"
              value={activeBranch}
              disabled={branchBusy}
              onchange={(e) => void checkoutBranch(e.currentTarget.value)}
              aria-label="Switch branch"
            >
              {#each branches as br (br)}
                <option value={br}>{br}</option>
              {/each}
            </select>
          </label>

          <button
            type="button"
            class="tool-btn"
            class:on={branchFormOpen}
            aria-expanded={branchFormOpen}
            onclick={() => {
              branchFormOpen = !branchFormOpen
              if (branchFormOpen) compareOpen = false
            }}
          >
            + Branch
          </button>
        {/if}

        {#if allRevisions.length > 1}
          <button
            type="button"
            class="tool-btn"
            class:on={compareOpen}
            aria-expanded={compareOpen}
            onclick={() => {
              compareOpen = !compareOpen
              if (compareOpen) branchFormOpen = false
            }}
          >
            Compare
          </button>
        {/if}

        <div class="link-menu-wrap">
          <button
            type="button"
            class="tool-btn"
            class:on={linkMenuOpen}
            data-testid="copy-memory-link-btn"
            aria-expanded={linkMenuOpen}
            aria-haspopup="menu"
            onclick={() => (linkMenuOpen = !linkMenuOpen)}
          >
            Link ▾
          </button>
          {#if linkMenuOpen}
            <div class="link-pop" role="menu" data-testid="copy-memory-link-menu">
              <button type="button" role="menuitem" onclick={() => void copyMemoryLink('url')}>
                <span>Copy note link</span>
                <span class="mut xs mono">/m/{fact.shard}/{fact.seq}</span>
              </button>
              <button type="button" role="menuitem" onclick={() => void copyMemoryLink('rev')}>
                <span>Copy pinned version link</span>
                <span class="mut xs mono">?rev={shortSha(latestRev?.commitHash || fact.commitHash || '')}</span>
              </button>
              <button type="button" role="menuitem" onclick={() => void copyMemoryLink('md')}>
                <span>Copy Markdown link</span>
                <span class="mut xs mono">[{fact.shard}#{fact.seq}](…)</span>
              </button>
              <button type="button" role="menuitem" onclick={() => void copyMemoryLink('wiki')}>
                <span>Copy Wiki ref</span>
                <span class="mut xs mono">[[{fact.shard}#{fact.seq}]]</span>
              </button>
            </div>
          {/if}
        </div>

        {#if onTestInPlayground}
          <button
            type="button"
            class="tool-btn"
            data-testid="memory-test-playground-btn"
            title="Ask a question about this notebook in Test AI"
            onclick={() => onTestInPlayground?.(fact.shard)}
          >
            Test AI
          </button>
        {/if}
      {:else}
        <div class="link-menu-wrap">
          <button
            type="button"
            class="tool-btn tool-ico"
            class:on={moreMenuOpen}
            data-testid="memory-more-menu-btn"
            aria-expanded={moreMenuOpen}
            aria-haspopup="menu"
            aria-label="More note actions"
            title="More actions"
            onclick={() => (moreMenuOpen = !moreMenuOpen)}
          >
            ⋯
          </button>
          {#if moreMenuOpen}
            <div class="link-pop" role="menu" data-testid="memory-more-menu">
              {#if onTestInPlayground}
                <button
                  type="button"
                  role="menuitem"
                  onclick={() => {
                    moreMenuOpen = false
                    onTestInPlayground?.(fact.shard)
                  }}
                >
                  <span>Ask AI about this</span>
                  <span class="amber xs">→</span>
                </button>
              {/if}
              <button type="button" role="menuitem" onclick={() => { moreMenuOpen = false; void copyMemoryLink('url') }}>
                <span>Copy link to note</span>
              </button>
              <button
                type="button"
                role="menuitem"
                onclick={() => {
                  moreMenuOpen = false
                  gitControlsOpen = true
                  showHistory = true
                }}
              >
                <span>History &amp; versions</span>
              </button>
              {#if marketEnabled}
                <button
                  type="button"
                  role="menuitem"
                  onclick={() => {
                    moreMenuOpen = false
                    marketEditOpen = true
                  }}
                >
                  <span>{isListedLive ? 'Edit Store price' : 'Sell in Store'}</span>
                </button>
              {/if}
              <button type="button" role="menuitem" onclick={() => { moreMenuOpen = false; void exportCapsule() }}>
                <span>Export knowledge pack</span>
              </button>
              {#if !fact.retracted}
                <button type="button" role="menuitem" onclick={() => { moreMenuOpen = false; void retractMemory() }}>
                  <span class="bad">Mark outdated</span>
                </button>
              {/if}
            </div>
          {/if}
        </div>
      {/if}

      <button
        type="button"
        class="tool-btn"
        class:tool-ico={activeShareCount === 0}
        class:on={shareOpen || activeShareCount > 0}
        aria-expanded={shareOpen}
        aria-label={activeShareCount > 0 ? `Share notebook (${activeShareCount} active)` : 'Share notebook'}
        title={activeShareCount > 0 ? `Share & sync (${activeShareCount} connected)` : 'Share & sync notebook'}
        data-testid="memories-share-toggle"
        onclick={() => (shareOpen = !shareOpen)}
      >
        <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M4 12v8a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-8" />
          <polyline points="16 6 12 2 8 6" />
          <line x1="12" y1="2" x2="12" y2="15" />
        </svg>
        {#if activeShareCount > 0}
          <span class="ok mono num">{activeShareCount}</span>
        {/if}
      </button>

      {#if !editing}
        <button
          type="button"
          class="tool-btn tool-ico pri-outline"
          aria-label="Edit note"
          title="Edit note"
          onclick={startEdit}
        >
          <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M12 20h9" />
            <path d="M16.5 3.5a2.12 2.12 0 1 1 3 3L7 19l-4 1 1-4Z" />
          </svg>
        </button>
      {/if}
    </div>
  </header>

  {#if shareOpen}
    <section class="share-card" aria-label="Share and sync notebook" data-testid="memories-share-drawer">
      <div class="sc-head">
        <div class="sc-title-wrap">
          <div class="sc-title-line">
            <strong>Share &amp; sync · {prettyMemoryName(fact.shard)}</strong>
            {#if developerMode && activeHeadCommit}
              <span class="mono xs mut2" title={`Git HEAD: ${activeHeadCommit}`}>HEAD {activeHeadCommit.slice(0, 8)}</span>
            {/if}
          </div>
          <p class="xs mut m0">
            Shares <span class="amber">Shareable</span> notes only — <em>My AI Apps</em> &amp; <em>Only Me</em> stay on your devices.
          </p>
        </div>
        <div class="sc-head-acts">
          <button type="button" class="tool-btn" disabled={syncBusy} onclick={() => void syncNotebookNow()}>
            {syncBusy ? 'Syncing…' : 'Sync now'}
          </button>
          <button
            type="button"
            class="sc-close"
            aria-label="Close share and sync"
            onclick={() => (shareOpen = false)}
          >
            ×
          </button>
        </div>
      </div>

      <form
        class="sc-section"
        onsubmit={(e) => {
          e.preventDefault()
          void shareCurrentNotebook()
        }}
      >
        <label class="sc-lbl xs mut" for="share-peer-in">Share with a peer</label>
        <input
          id="share-peer-in"
          type="text"
          class="sc-input"
          bind:value={sharePeerInput}
          placeholder="Peer handle or public key (e.g. alice@nektar.run)"
          disabled={syncBusy}
        />
        <div class="sc-row-between">
          <label class="xs mut sc-chk">
            <input type="checkbox" bind:checked={shareMutual} disabled={syncBusy} />
            <span>Ask them to share back</span>
          </label>
          <button type="submit" class="btn-pri sc-btn" disabled={syncBusy || !sharePeerInput.trim()}>
            {syncBusy ? 'Sharing…' : 'Share'}
          </button>
        </div>
      </form>

      {#if shareInviteOut}
        <div class="sc-invite-box">
          <input type="text" class="sc-input mono xs" readonly value={shareInviteOut} aria-label="Invite token" />
          <button
            type="button"
            class="tool-btn"
            onclick={() => {
              void navigator.clipboard?.writeText(shareInviteOut)
              onToast('Invite token copied')
            }}
          >
            Copy invite
          </button>
        </div>
      {/if}

      <form
        class="sc-section sc-sep"
        onsubmit={(e) => {
          e.preventDefault()
          void followInviteStream()
        }}
      >
        <label class="sc-lbl xs mut" for="follow-invite-in">Follow a peer's notebook</label>
        <div class="sc-inline">
          <input
            id="follow-invite-in"
            type="text"
            class="sc-input"
            bind:value={followInviteInput}
            placeholder="Paste a peer's invite link or token…"
            disabled={syncBusy}
          />
          <button type="submit" class="tool-btn" disabled={syncBusy || !followInviteInput.trim()}>
            Follow
          </button>
        </div>
      </form>

      {#if activeSubscribers.length > 0 || activeFollowedPeers.length > 0}
        <div class="sc-section sc-sep" data-testid="share-connections-list">
          <span class="sc-lbl xs mut">Active connections</span>
          <div class="sc-peers">
            {#each activeSubscribers as sub (sub.subId)}
              <div class="sc-peer-row xs">
                <div class="sc-peer-main">
                  <span class="mut">Sharing to</span>
                  <strong class="mono">{sub.buyerPub && sub.buyerPub.length > 26 ? `${sub.buyerPub.slice(0, 18)}…` : sub.buyerPub}</strong>
                </div>
                <button
                  type="button"
                  class="sc-revoke bad xs"
                  disabled={syncBusy}
                  onclick={() => void revokeSubscriber(sub.buyerPub ?? '')}
                >
                  Revoke
                </button>
              </div>
            {/each}
            {#each activeFollowedPeers as fsub (fsub.subId)}
              <div class="sc-peer-row xs">
                <div class="sc-peer-main">
                  <span class="ok">Following</span>
                  <strong class="mono">{fsub.sellerPub && fsub.sellerPub.length > 26 ? `${fsub.sellerPub.slice(0, 18)}…` : fsub.sellerPub}</strong>
                  {#if fsub.lastBlogsSeq}
                    <span class="mut2 mono">· #{fsub.lastBlogsSeq}</span>
                  {/if}
                </div>
              </div>
            {/each}
          </div>
        </div>
      {/if}
    </section>
  {/if}

  <!-- Citation Context Banner (shown when landed via ?receipt=nektarr1...&cite=N or Verify/Playground click) -->
  {#if deepLink?.receipt}
    {@const cVerdict = citeReceipt?.verdict || (isSealed ? 'green' : 'amber')}
    <div class="cite-banner" role="region" aria-label="Citation context" data-testid="citation-context-banner">
      <div class="cb-top">
        <div class="cb-left">
          <span class="cb-dot" class:ok={cVerdict === 'green'} class:amber={cVerdict !== 'green'} aria-hidden="true"></span>
          <strong>
            {citeLoading
              ? 'Verifying citing receipt…'
              : cVerdict === 'green'
                ? 'Cited & Verified on BSV'
                : 'Cited & Verified locally'}
          </strong>
          {#if deepLink.cite}
            <span class="mono xs mut">· Claim #{deepLink.cite}</span>
          {/if}
          <span class="mono xs mut">· {shortHash(deepLink.receipt, 12, 6)}</span>
        </div>
        <div class="cb-acts">
          {#if onInspectReceipt}
            <button
              type="button"
              class="text-act accent"
              onclick={() => onInspectReceipt?.(deepLink.receipt!)}
            >
              Inspect receipt →
            </button>
          {/if}
          {#if !editing}
            <button type="button" class="text-act" onclick={startEdit}>Edit to update</button>
          {/if}
          {#if onDismissDeepLink}
            <button
              type="button"
              class="cb-close"
              aria-label="Dismiss citation banner"
              onclick={onDismissDeepLink}
            >
              ×
            </button>
          {/if}
        </div>
      </div>
      {#if citeReceipt?.truthNote}
        <p class="cb-note xs mut">{citeReceipt.truthNote}</p>
      {/if}
    </div>
  {/if}

  <!-- Purchased Provenance Strip (for packs acquired from the Store) -->
  {#if fact.origin === 'bought' && fact.purchase}
    <div class="bought-strip" role="note" aria-label="Purchased pack provenance">
      <div class="bs-top">
        <span class="bs-lbl ok">Bought from {fact.purchase.sellerHandle}</span>
        <span class="mono num xs ok" title={SATS_TOOLTIP}>-{fmtSatsLabel(fact.purchase.priceSats)}</span>
      </div>
      <div class="bs-sub xs mut">
        <span>{fact.purchase.hubName}</span>
        {#if developerMode}
          <span class="mono">· TX {shortSha(fact.purchase.dealTxid)}</span>
        {/if}
        <span>· {agoUnix(fact.purchase.purchasedAt)}</span>
      </div>
    </div>
  {/if}

  <!-- New Branch Inline Bar -->
  {#if branchFormOpen}
    <form class="inline-bar" onsubmit={createBranch}>
      <label class="sr-only" for="new-branch-in">New branch name</label>
      <input
        id="new-branch-in"
        type="text"
        class="msg-in mono"
        bind:value={newBranchName}
        placeholder="Branch name (e.g. policy-v3-draft)"
        disabled={branchBusy}
      />
      <button type="submit" class="btn-pri" disabled={branchBusy || !newBranchName.trim()}>
        {branchBusy ? 'Creating…' : 'Create branch'}
      </button>
      <button type="button" class="btn-ghost" onclick={() => (branchFormOpen = false)}>Cancel</button>
    </form>
  {/if}

  <!-- Inline Editor -->
  {#if editing}
    <form class="edit-box" onsubmit={saveRevision}>
      <label class="sr-only" for="mem-edit-text">Note content</label>
      <textarea id="mem-edit-text" rows="4" class="ta" bind:value={editDraft} placeholder="Update this note…"></textarea>
      <div class="edit-bar">
        <label class="sr-only" for="mem-edit-msg">Version note</label>
        <input
          id="mem-edit-msg"
          type="text"
          class="msg-in"
          bind:value={editMsg}
          placeholder="Optional note on what changed…"
        />
        <button type="submit" class="btn-pri" disabled={editBusy || !editDraft.trim()}>
          {editBusy ? 'Saving…' : 'Save version'}
        </button>
        <button type="button" class="btn-ghost" onclick={() => (editing = false)}>Cancel</button>
      </div>
    </form>
  {:else}
    {@const singleCleanClaim = claimsList.length === 1 && retiredClaimsCount === 0}
    <section class="claims-stage" aria-label="Note sentences" data-testid="memory-body">
      {#if developerMode && !singleCleanClaim}
        <div class="claims-meta">
          <span class="sm mut">
            {activeClaimsCount} active {activeClaimsCount === 1 ? 'sentence' : 'sentences'}
            {#if retiredClaimsCount > 0}
              · {retiredClaimsCount} updated
            {/if}
          </span>
          <span class="xs mut2">Click any sentence to edit or prove</span>
        </div>
      {/if}

      <div class="claims-list" class:single-claim={singleCleanClaim}>
        {#each claimsList as claim (claim.index)}
          {@const isSelectedClaim = selectedClaimIdx === claim.index}
          {@const isSuperseding = claimSupersedeIdx === claim.index}
          {@const segs = parseWikiMemoryLinks(claim.text)}
          <div class="claim-item" class:retired={!claim.active} class:open={isSelectedClaim} data-testid="claim-row">
            <button
              type="button"
              class="claim-btn"
              aria-expanded={isSelectedClaim}
              onclick={() => {
                selectedClaimIdx = isSelectedClaim ? null : claim.index
                if (claimSupersedeIdx !== claim.index) claimSupersedeIdx = null
              }}
            >
              <span class="claim-text" class:struck={!claim.active}>
                {#each segs as seg, sIdx (sIdx)}
                  {#if seg.kind === 'link'}
                    <span
                      role="link"
                      tabindex="0"
                      class="wiki-chip mono"
                      data-testid="wiki-memory-link"
                      title={`Open ${prettyMemoryName(seg.shard)}`}
                      onclick={(ev) => {
                        ev.stopPropagation()
                        onOpenMemory?.(seg.shard, seg.seq)
                      }}
                      onkeydown={(ev) => {
                        if (ev.key === 'Enter' || ev.key === ' ') {
                          ev.preventDefault()
                          ev.stopPropagation()
                          onOpenMemory?.(seg.shard, seg.seq)
                        }
                      }}
                    >
                      {seg.text}
                    </span>
                  {:else}
                    {#each splitHighlightedSegments(seg.text, highlightedQuote) as piece, pIdx (pIdx)}
                      {#if piece.highlight}
                        <mark class="cite-mark" data-testid="cited-quote-mark">{piece.text}</mark>
                      {:else}
                        {piece.text}
                      {/if}
                    {/each}
                  {/if}
                {/each}
              </span>
              {#if !claim.active}
                {@const claimStatus = claim.status ?? (claim.contradicted ? 'contradicted' : 'superseded')}
                <span class="claim-state xs" class:amber={claimStatus === 'superseded'} class:bad={claimStatus === 'contradicted'}>
                  {claimStatus === 'contradicted' ? 'Outdated' : 'Replaced'}
                </span>
              {/if}
            </button>

            {#if isSelectedClaim}
              <div class="claim-acts" data-testid="claim-actions">
                {#if claim.active}
                  <button
                    type="button"
                    class="text-act accent"
                    disabled={claimBusy}
                    onclick={() => {
                      claimSupersedeIdx = isSuperseding ? null : claim.index
                      claimReplacementDraft = claim.text
                    }}
                  >
                    {isSuperseding ? 'Close' : 'Edit sentence'}
                  </button>
                  <span class="mut2 xs" aria-hidden="true">·</span>
                  <button
                    type="button"
                    class="text-act bad-act"
                    disabled={claimBusy}
                    onclick={() => void contradictClaim(claim)}
                  >
                    Mark outdated
                  </button>
                  <span class="mut2 xs" aria-hidden="true">·</span>
                {/if}
                <button
                  type="button"
                  class="text-act"
                  disabled={claimProvingIdx !== null}
                  onclick={() => void proveSingleClaim(claim)}
                >
                  {claimProvingIdx === claim.index ? 'Preparing…' : 'Proof for this sentence'}
                </button>
              </div>

              {#if isSuperseding && claim.active}
                <form class="claim-edit-form" onsubmit={(e) => void supersedeClaim(claim, e)}>
                  <label class="sr-only" for={`claim-replace-${claim.index}`}>Corrected sentence</label>
                  <input
                    id={`claim-replace-${claim.index}`}
                    type="text"
                    class="msg-in"
                    bind:value={claimReplacementDraft}
                    placeholder="Enter updated sentence…"
                    disabled={claimBusy}
                  />
                  <button type="submit" class="btn-pri" disabled={claimBusy || !claimReplacementDraft.trim()}>
                    {claimBusy ? 'Saving…' : 'Save change'}
                  </button>
                </form>
              {/if}
            {/if}
          </div>
        {/each}
      </div>
    </section>
  {/if}

  <!-- Compare Any Two Revisions Panel -->
  {#if compareOpen && allRevisions.length > 1}
    <section class="compare-box" aria-label="Compare two revisions">
      <div class="cmp-bar">
        <span class="mut sm">Compare</span>
        <select class="cmp-sel mono" bind:value={compareFromRev} aria-label="Base revision">
          {#each [...allRevisions].reverse() as r (r.rev)}
            <option value={r.rev}>v{r.rev} ({r.branch || 'main'}) — {r.message.slice(0, 26)}</option>
          {/each}
        </select>
        <span class="mut">→</span>
        <select class="cmp-sel mono" bind:value={compareToRev} aria-label="Target revision">
          {#each allRevisions as r (r.rev)}
            <option value={r.rev}>v{r.rev} ({r.branch || 'main'}) — {r.message.slice(0, 26)}</option>
          {/each}
        </select>
      </div>

      <div class="diff-view mono" role="region" aria-label={`Diff comparing v${compareFromRev} to v${compareToRev}`}>
        {#if compareFromRev === compareToRev}
          <div class="d-line"><span class="d-op"> </span><span class="d-txt mut">Identical revision selected.</span></div>
        {:else}
          {@const cmpInline = buildInlineDiffStream(compareDiff)}
          {@const cmpSummary = summarizeInlineDiff(cmpInline)}
          <div class="d-head">
            <span class="d-stat">
              {#if cmpSummary.addedChars > 0}<span class="ok">+{cmpSummary.addedChars}</span>{/if}
              {#if cmpSummary.addedChars > 0 && cmpSummary.removedChars > 0}<span class="mut2"> / </span>{/if}
              {#if cmpSummary.removedChars > 0}<span class="bad">-{cmpSummary.removedChars}</span>{/if}
              <span class="mut">{cmpSummary.addedChars > 0 || cmpSummary.removedChars > 0 ? ' chars' : cmpSummary.label}</span>
            </span>
            <div class="d-seg" role="group" aria-label="Diff display mode">
              <button type="button" class:on={diffMode === 'inline'} onclick={() => (diffMode = 'inline')}>Inline</button>
              <button type="button" class:on={diffMode === 'lines'} onclick={() => (diffMode = 'lines')}>Lines</button>
            </div>
          </div>
          {#if diffMode === 'inline'}
            <div class="d-inline">
              {#each cmpInline as tok, ti (ti)}
                {#if tok.kind === 'del'}
                  <del class="d-tok del">{tok.text}</del>
                {:else if tok.kind === 'add'}
                  <ins class="d-tok add">{tok.text}</ins>
                {:else}
                  <span class="d-tok eq">{tok.text}</span>
                {/if}
              {/each}
            </div>
          {:else}
            {#each enrichDiffLines(compareDiff) as line, li (li)}
              <div class="d-line" class:add={line.op === '+'} class:del={line.op === '-'}>
                <span class="d-op" aria-hidden="true">{line.op}</span>
                <span class="d-txt">
                  {#each line.spans as sp, si (si)}
                    {#if sp.changed && (line.op === '+' || line.op === '-')}
                      <mark class="d-hl" class:add={line.op === '+'} class:del={line.op === '-'}>{sp.text}</mark>
                    {:else}
                      {sp.text}
                    {/if}
                  {/each}
                </span>
              </div>
            {/each}
          {/if}
        {/if}
      </div>
    </section>
  {/if}

  <!-- Version History (hidden when only 1 version unless opened or Developer Mode) -->
  {#if allRevisions.length > 1 || developerMode || showHistory}
    <section class="git-section" aria-label="Version history">
      <div class="sec-hd">
        <button
          type="button"
          class="hist-toggle"
          data-testid="revision-history-toggle"
          aria-expanded={showHistory}
          onclick={() => (showHistory = !showHistory)}
        >
          <span class="sec-lbl">{revisions.length} {revisions.length === 1 ? 'version saved' : 'versions saved'}</span>
          {#if branches.length > 1 || developerMode}
            <span class="mut sm mono">· {activeBranch}</span>
          {/if}
          <span class="mut sm">{showHistory ? '▾' : '▸'}</span>
        </button>
        {#if showHistory && branches.length > 1}
          <button
            type="button"
            class="foot-btn"
            onclick={() => (branchFilterOnly = !branchFilterOnly)}
          >
            {branchFilterOnly ? 'Show all branches' : `Only ${activeBranch}`}
          </button>
        {/if}
      </div>

    {#if showHistory}
    <div class="git-tree">
      {#each revisions as rev, idx (rev.commitHash)}
        {@const isHead = rev.commitHash === fact.commitHash}
        {@const isLast = idx === revisions.length - 1}
        {@const open = expandedRev === rev.rev}
        {@const revSealed = Boolean(rev.settled || rev.anchorTxid)}
        {@const revBranch = rev.branch || 'main'}
        {@const isSideBranch = revBranch !== 'main'}
        <div class="git-row" class:open>
          <!-- Continuous SVG Branch Rail -->
          <div class="rail" aria-hidden="true">
            <svg viewBox="0 0 28 40" width="28" height="40" preserveAspectRatio="none" class="rail-svg">
              {#if idx > 0}
                <line x1="12" y1="0" x2="12" y2="14" class="rail-line" class:sealed={revSealed} />
              {/if}
              {#if !isLast || open}
                <line x1="12" y1="24" x2="12" y2="40" class="rail-line" class:sealed={revSealed} />
              {/if}
              {#if isSideBranch}
                <path d="M12 10 C12 16, 20 14, 20 19" fill="none" class="rail-branch" />
                <circle cx="20" cy="19" r="3.6" class={revSealed ? 'node-solid ok' : 'node-draft'} />
              {:else if revSealed && isHead}
                <circle cx="12" cy="19" r="7.5" class="node-halo ok" />
                <circle cx="12" cy="19" r="4.2" class="node-solid ok" />
              {:else if revSealed}
                <circle cx="12" cy="19" r="3.8" class="node-solid past" />
              {:else}
                <circle cx="12" cy="19" r="4.8" class="node-draft" />
              {/if}
            </svg>
            {#if !isLast}
              <span class="rail-stem"></span>
            {/if}
          </div>

          <div class="commit-col">
            <div class="commit-head">
              <button
                type="button"
                class="commit-btn"
                aria-expanded={open}
                onclick={() => (expandedRev = open ? null : rev.rev)}
              >
                <div class="c-top">
                  <span class="c-msg">{rev.message}</span>
                  <span class="c-ver mono">v{rev.rev}</span>
                </div>
                <div class="c-meta">
                  <span class="mono">{shortSha(rev.commitHash)}</span>
                  {#if branches.length > 1}
                    <span class="mono" class:amber={isSideBranch}>· {revBranch}</span>
                  {/if}
                  <span>· {agoUnix(rev.timestamp)}</span>
                  {#if revSealed}
                    <span class="ok">· Sealed{rev.blockHeight ? ` #${rev.blockHeight}` : ''}</span>
                    {#if explorerUrl(rev.anchorTxid)}
                      <a
                        class="exp-link mono"
                        href={explorerUrl(rev.anchorTxid)}
                        target="_blank"
                        rel="noreferrer"
                        onclick={(ev) => ev.stopPropagation()}
                        title={`View TX ${rev.anchorTxid} on WhatsOnChain`}
                      >
                        · {shortSha(rev.anchorTxid!)} ↗
                      </a>
                    {/if}
                  {:else}
                    <span class="amber">· Draft</span>
                  {/if}
                  <span class="c-toggle">{open ? 'Hide diff ▾' : 'Diff ▸'}</span>
                </div>
              </button>

              {#if !isHead}
                <button
                  type="button"
                  class="restore-btn"
                  disabled={restoreBusyRev !== null}
                  title={`Restore content from v${rev.rev}`}
                  onclick={() => void restoreRevision(rev.rev)}
                >
                  {restoreBusyRev === rev.rev ? '…' : 'Restore'}
                </button>
              {/if}
            </div>

            {#if open}
              {@const revInline = buildInlineDiffStream(rev.diff)}
              {@const revSummary = summarizeInlineDiff(revInline)}
              <div class="diff-view mono" role="region" aria-label={`Diff for revision v${rev.rev}`}>
                <div class="d-head">
                  <span class="d-stat">
                    {#if revSummary.addedChars > 0}<span class="ok">+{revSummary.addedChars}</span>{/if}
                    {#if revSummary.addedChars > 0 && revSummary.removedChars > 0}<span class="mut2"> / </span>{/if}
                    {#if revSummary.removedChars > 0}<span class="bad">-{revSummary.removedChars}</span>{/if}
                    <span class="mut">{revSummary.addedChars > 0 || revSummary.removedChars > 0 ? ' chars' : revSummary.label}</span>
                  </span>
                  <div class="d-seg" role="group" aria-label="Diff display mode">
                    <button type="button" class:on={diffMode === 'inline'} onclick={() => (diffMode = 'inline')}>Inline</button>
                    <button type="button" class:on={diffMode === 'lines'} onclick={() => (diffMode = 'lines')}>Lines</button>
                  </div>
                </div>
                {#if diffMode === 'inline'}
                  <div class="d-inline">
                    {#each revInline as tok, ti (ti)}
                      {#if tok.kind === 'del'}
                        <del class="d-tok del">{tok.text}</del>
                      {:else if tok.kind === 'add'}
                        <ins class="d-tok add">{tok.text}</ins>
                      {:else}
                        <span class="d-tok eq">{tok.text}</span>
                      {/if}
                    {/each}
                  </div>
                {:else}
                  {#each enrichDiffLines(rev.diff) as line, li (li)}
                    <div class="d-line" class:add={line.op === '+'} class:del={line.op === '-'}>
                      <span class="d-op" aria-hidden="true">{line.op}</span>
                      <span class="d-txt">
                        {#each line.spans as sp, si (si)}
                          {#if sp.changed && (line.op === '+' || line.op === '-')}
                            <mark class="d-hl" class:add={line.op === '+'} class:del={line.op === '-'}>{sp.text}</mark>
                          {:else}
                            {sp.text}
                          {/if}
                        {/each}
                      </span>
                    </div>
                  {/each}
                {/if}
              </div>
            {/if}
          </div>
        </div>
      {/each}
    </div>
    {/if}
    </section>
  {/if}

  <!-- Calm Proof Bar -->
  <section class="proof-bar" aria-label="Proof actions">
    {#if isSealed}
      <div class="pb-row">
        <button type="button" class="btn-pri" disabled={viewProofBusy} onclick={() => void viewNoteProof()}>
          {viewProofBusy ? 'Opening…' : 'View proof'}
        </button>
        <button
          type="button"
          class="btn-ghost ico-proof"
          disabled={proving}
          aria-label={proving ? 'Preparing proof file' : 'Download proof file'}
          title={proving ? 'Preparing proof file…' : 'Download standalone proof file (.receipt.json)'}
          onclick={() => void onProveFact(fact)}
        >
          <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.85" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" />
            <polyline points="7 10 12 15 17 10" />
            <line x1="12" y1="15" x2="12" y2="3" />
          </svg>
        </button>
        {#if developerMode}
          <button type="button" class="text-act" disabled={copyBusy} onclick={() => void copyProofCode()}>
            Copy code
          </button>
        {/if}
      </div>
    {:else}
      <div class="pb-draft">
        <button type="button" class="btn-pri" disabled={anchoring} onclick={() => void onAnchorShard(fact.shard)}>
          {anchoring ? 'Locking…' : 'Lock now'}
        </button>
        <span class="mut sm">
          Saved locally — lock to make it tamper-proof.
        </span>
      </div>
    {/if}

    <!-- Quiet Provenance & Linked Sources (collapsed by default so the note text stays hero) -->
    {#if links.writtenBy || links.recalledBy.length > 0 || fact.aorgKind === 'derived' || (fact.refines && fact.refines.length > 0)}
      <div class="quiet-meta">
        {#if links.writtenBy || links.recalledBy.length > 0}
          <div class="tp-handoff xs mut" data-testid="memory-handoff-line">
            {#if links.writtenBy}
              <span><strong class="handoff-agent">{links.writtenBy}</strong></span>
            {/if}
            {#if links.writtenBy && links.recalledBy.length > 0}
              <span class="handoff-arrow" aria-hidden="true">→</span>
            {/if}
            {#if links.recalledBy.length > 0}
              <span>Used by <strong class="handoff-agent">{links.recalledBy.slice(0, 3).join(', ')}</strong></span>
            {/if}
          </div>
        {/if}

        {#if fact.aorgKind === 'derived' || (fact.refines && fact.refines.length > 0)}
          {@const derivedEdges = fact.refines ?? []}
          {@const activeCascade = (s.cascadeInbox ?? []).find(
            (item) => item.derivedShard === fact.shard && (item.newDerivedSeq === fact.seq || item.oldDerivedSeq === fact.seq)
          )}
          <div class="lineage-fold" data-testid="derived-lineage-strip">
            <div class="lin-head">
              <button
                type="button"
                class="lin-toggle xs"
                aria-expanded={lineageOpen || Boolean(activeCascade)}
                onclick={() => (lineageOpen = !lineageOpen)}
                data-testid="derived-lineage-toggle"
              >
                <span class="ok">Built from {derivedEdges.length} {derivedEdges.length === 1 ? 'note' : 'notes'}</span>
                <span class="mut2">{lineageOpen || Boolean(activeCascade) ? '▴' : '▾'}</span>
              </button>
              {#if activeCascade}
                {#if activeCascade.status === 'updated'}
                  <button
                    type="button"
                    class="lin-link ok xs"
                    data-testid="lineage-cascade-diff-btn"
                    onclick={() => {
                      if (allRevisions.length > 1) {
                        compareOpen = true
                        showHistory = true
                        if (activeCascade.prevRev && allRevisions.some((r) => r.rev === activeCascade.prevRev)) {
                          compareFromRev = activeCascade.prevRev
                        }
                        if (activeCascade.newRev && allRevisions.some((r) => r.rev === activeCascade.newRev)) {
                          compareToRev = activeCascade.newRev
                        }
                      }
                    }}
                  >
                    Auto-updated · View diff
                  </button>
                {:else}
                  <span class="amber xs">Source changed</span>
                {/if}
              {/if}
            </div>
            {#if (lineageOpen || Boolean(activeCascade)) && derivedEdges.length > 0}
              <div class="lin-links">
                {#each derivedEdges as edge, eIdx (`${edge.targetShard}#${edge.targetSeq ?? ''}:${eIdx}`)}
                  {@const edgeClaim = edge.targetClaim ?? edge.claimIndex}
                  {@const srcFact = findSourceFact(edge.targetShard, edge.targetSeq)}
                  {@const srcSnippet = srcFact?.text ? firstLine(srcFact.text, 56) : ''}
                  <button
                    type="button"
                    class="lin-link"
                    title={srcFact?.text || `${prettyMemoryName(edge.targetShard)}${edge.targetSeq ? ` #${edge.targetSeq}` : ''}`}
                    onclick={() => onOpenMemory?.(edge.targetShard, edge.targetSeq)}
                  >
                    <span class="lin-ref">
                      {prettyMemoryName(edge.targetShard)}{#if edge.targetSeq} <span class="mono xs mut">#{edge.targetSeq}</span>{/if}
                    </span>
                    {#if srcSnippet}
                      <span class="lin-snip xs mut">— {srcSnippet}</span>
                    {/if}
                    {#if developerMode && typeof edgeClaim === 'number'}<span class="mono xs mut">· c{edgeClaim + 1}</span>{/if}
                  </button>
                {/each}
              </div>
            {/if}
          </div>
        {/if}
      </div>
    {/if}

    {#if backlinks.length > 0}
      <div class="backlinks-box" data-testid="memory-backlinks">
        <span class="bl-kicker xs mut">Linked by ({backlinks.length})</span>
        <div class="bl-list">
          {#each backlinks as bl (`${bl.shard}#${bl.seq}`)}
            <button
              type="button"
              class="bl-item"
              onclick={() => onOpenMemory?.(bl.shard, bl.seq)}
            >
              <span class="bl-ref xs amber">{prettyMemoryName(bl.shard)}</span>
              <span class="bl-snip xs mut">{bl.snippet}</span>
            </button>
          {/each}
        </div>
      </div>
    {/if}
  </section>

  <!-- Store Status Footer (clean hairline row instead of heavy box) -->
  {#if marketEnabled && (isListedLive || links.listing || marketEditOpen || developerMode)}
    <section class="mkt-strip" aria-label="Store listing" data-testid="memory-market-footer">
      <div class="ms-row">
        {#if developerMode}
          <button
            type="button"
            role="switch"
            aria-checked={isListedLive}
            class="switch-btn"
            class:on={isListedLive}
            disabled={publishBusy}
            onclick={() => void toggleMarketPublish()}
          >
            <span class="sw-track" aria-hidden="true"><span class="sw-thumb"></span></span>
            <span class="sw-label">{isListedLive ? 'In Store' : 'Not listed'}</span>
          </button>
        {/if}

        <div class="ms-meta">
          {#if isListedLive && links.listing}
            <span class="ok xs">In Store</span>
            <span class="mut2">·</span>
            <span class="mono num xs ok" title={SATS_TOOLTIP}>{fmtSatsLabel(links.listing.priceSats ?? 0)}</span>
            {#if developerMode}
              <span class="mut xs">· {formatRightsLabel(links.listing.usageRights)}</span>
              <span class="mut xs">· {formatFreshnessLabel(links.listing.freshnessClass)}</span>
            {/if}
          {:else if links.listing}
            <span class="amber xs">Paused · {fmtSatsLabel(links.listing.priceSats ?? 0)}</span>
          {:else}
            <span class="mut xs">List in Store</span>
          {/if}
        </div>

        <div class="ms-acts">
          <button
            type="button"
            class="text-act"
            aria-expanded={marketEditOpen}
            onclick={() => (marketEditOpen = !marketEditOpen)}
          >
            {marketEditOpen ? 'Close' : isListedLive ? 'Edit price' : 'Sell'}
          </button>
          {#if developerMode}
            <button type="button" class="text-act accent" onclick={() => onOpenShelf(fact.shard)}>
              Store →
            </button>
          {/if}
        </div>
      </div>

      {#if marketEditOpen}
        <form class="cond-form" onsubmit={saveMarketConditions}>
          <label class="cf-fld narrow">
            <span class="mut xs">Price (sats)</span>
            <input type="number" min="1" class="msg-in mono num" bind:value={priceDraft} />
          </label>
          <label class="cf-fld">
            <span class="mut xs">Reuse rights</span>
            <select class="msg-in" bind:value={rightsDraft}>
              <option value="inference_only">Personal AI use only</option>
              <option value="distill_resellable">Reuse &amp; resell</option>
            </select>
          </label>
          <label class="cf-fld">
            <span class="mut xs">Updates</span>
            <select class="msg-in" bind:value={freshnessDraft}>
              <option value="ephemeral">Live updates</option>
              <option value="versioned">Versioned</option>
              <option value="evergreen">Always current</option>
            </select>
          </label>
          <button type="submit" class="btn-pri" disabled={publishBusy}>
            {publishBusy ? 'Saving…' : isListedLive ? 'Save price' : 'Lock & list in Store'}
          </button>
        </form>
      {/if}
    </section>
  {/if}

  <!-- Quiet Disclosure Footer -->
  <footer class="tp-foot">
    <div class="foot-links">
      <button type="button" class="foot-btn" aria-expanded={showFiles} onclick={() => void toggleFiles()}>
        {showFiles ? 'Hide files ▾' : 'Files & export ▸'}
      </button>
      <button type="button" class="foot-btn" aria-expanded={showTech} onclick={() => (showTech = !showTech)}>
        {showTech ? 'Hide details ▾' : 'Technical details ▸'}
      </button>
    </div>

    {#if showFiles}
      <div class="sub-box">
        {#if repoLoading}
          <p class="mut sm">Loading…</p>
        {:else if activeFileEntry}
          <div class="sb-top">
            <button type="button" class="foot-btn" onclick={() => (activeFilePath = null)}>← All files</button>
            <span class="mono sm mut">{activeFileEntry.path}</span>
          </div>
          <pre class="file-pre mono">{activeFileText || '(Binary content)'}</pre>
        {:else}
          <div class="sb-top">
            <span class="mut sm num">{repoEntries.length} files · {repoCommits.length} commits</span>
            <button type="button" class="text-act accent" onclick={() => void exportCapsule()}>Export .nkt</button>
          </div>
          {#each repoEntries.slice(0, 8) as entry (entry.path)}
            <button type="button" class="file-row" onclick={() => (activeFilePath = entry.path)}>
              <span class="mono sm">{entry.path}</span>
              <span class="mut sm num">{fmtBytes(entry.size)}</span>
            </button>
          {/each}
        {/if}
      </div>
    {/if}

    {#if showTech}
      <div class="sub-box">
        <dl class="tech-kv mono">
          <dt>Notebook</dt>
          <dd>{fact.shard} #{fact.seq}</dd>
          <dt>Branch</dt>
          <dd>{activeBranch} ({branches.length} {branches.length === 1 ? 'branch' : 'branches'})</dd>
          {#if latestRev?.commitHash}
            <dt>Head SHA</dt>
            <dd>{shortHash(latestRev.commitHash, 14, 8)}</dd>
          {/if}
          {#if fact.anchorTxid}
            <dt>Seal TX</dt>
            <dd>
              {#if explorerUrl(fact.anchorTxid)}
                <a class="exp-link" href={explorerUrl(fact.anchorTxid)} target="_blank" rel="noreferrer">
                  {shortHash(fact.anchorTxid, 14, 8)} ↗
                </a>
              {:else}
                {shortHash(fact.anchorTxid, 14, 8)}
              {/if}
            </dd>
          {/if}
          {#if fact.blockHeight}
            <dt>Block</dt>
            <dd>
              {#if blockExplorerUrl(fact.blockHeight)}
                <a class="exp-link" href={blockExplorerUrl(fact.blockHeight)} target="_blank" rel="noreferrer">
                  #{fact.blockHeight.toLocaleString()} ↗
                </a>
              {:else}
                #{fact.blockHeight.toLocaleString()}
              {/if}
            </dd>
          {/if}
          {#if fact.modality}
            <dt>Type</dt>
            <dd>{modalityLabel(fact.modality)}{#if fact.slaDeadline}{' · '}{fact.slaDeadline}{/if}</dd>
          {/if}
          {#if fact.quorumRequired}
            <dt>Quorum</dt>
            <dd>{fact.quorumRequired}-of-{Math.max(fact.quorumRequired, s.governance?.quorumTotal ?? 3)}</dd>
          {/if}
          <dt>Visibility</dt>
          <dd>{clearanceTier.label} (L{fact.level}) · {fact.envelopeScheme || 'plaintext-spv'}</dd>
          <dt>Key epoch</dt>
          <dd>Epoch #{fact.keyEpoch ?? 3} · {fact.aorgKind || 'episode'}</dd>
          {#if links.writtenBy || links.recalledBy.length > 0}
            <dt>Agent trace</dt>
            <dd>
              {links.writtenBy ? `Saved by ${links.writtenBy}` : ''}
              {links.writtenBy && links.recalledBy.length > 0 ? ' · ' : ''}
              {links.recalledBy.length > 0 ? `Used by ${links.recalledBy.join(', ')}` : ''}
            </dd>
          {/if}
        </dl>
        <div class="lifecycle-row" data-testid="memory-lifecycle-actions">
          {#if !fact.retracted}
            <button
              type="button"
              class="text-act accent"
              data-testid="retract-memory-btn"
              disabled={retractBusy}
              onclick={() => void retractMemory()}
            >
              {retractBusy ? 'Updating…' : 'Mark outdated (keeps history)'}
            </button>
            <span class="mut2 xs" aria-hidden="true">·</span>
          {:else}
            <span class="xs mut mono">Marked outdated{#if fact.retractedAtBlock} at Block #{fact.retractedAtBlock.toLocaleString('en-US')}{/if} · old proofs stay valid</span>
            <span class="mut2 xs" aria-hidden="true">·</span>
          {/if}
          {#if !shredConfirm}
            <button
              type="button"
              class="danger-link"
              data-testid="gdpr-shred-btn"
              disabled={retractBusy}
              onclick={() => (shredConfirm = true)}
            >
              Permanently wipe key
            </button>
          {:else}
            <span class="xs bad">Destroy local decryption key forever?</span>
            <button
              type="button"
              class="danger-link"
              data-testid="gdpr-shred-confirm"
              disabled={retractBusy}
              onclick={() => void shredMemoryGdpr()}
            >
              Confirm wipe
            </button>
            <button type="button" class="text-act" onclick={() => (shredConfirm = false)}>Cancel</button>
          {/if}
        </div>
      </div>
    {/if}
  </footer>
</div>

<style>
  .sr-only {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip: rect(0 0 0 0);
    white-space: nowrap;
  }

  .tree-pane {
    display: flex;
    flex-direction: column;
    gap: 1rem;
  }
  .lifecycle-row {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 0.45rem;
    padding-top: 0.5rem;
    border-top: 1px solid var(--line);
  }

  .tp-head {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 0.75rem;
    flex-wrap: wrap;
  }
  .tp-title {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    min-width: 0;
  }
  h2 {
    margin: 0;
    font-size: var(--text-heading);
    font-weight: 600;
    letter-spacing: -0.025em;
    color: var(--ink);
  }
  .tp-status {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    font-size: var(--text-sm);
    flex-wrap: wrap;
  }
  .tp-handoff {
    display: flex;
    align-items: center;
    gap: 0.32rem;
    flex-wrap: wrap;
    margin-top: 0.08rem;
  }
  .handoff-agent {
    color: var(--ink2);
    font-weight: 600;
  }
  .handoff-arrow {
    color: var(--amber);
    font-weight: 600;
  }

  /* Git Toolbar */
  .git-toolbar {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    flex-wrap: wrap;
  }
  .branch-wrap {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    padding: 0 0.45rem;
    height: 30px;
    background: var(--bg-deep);
    border: 1px solid var(--line2);
    border-radius: 7px;
    color: var(--ink2);
  }
  .b-ico {
    color: var(--amber);
    flex-shrink: 0;
  }
  .branch-sel {
    background: transparent;
    border: 0;
    color: var(--ink);
    font-size: 12.5px;
    padding: 0 0.2rem 0 0;
    outline: none;
    cursor: pointer;
    max-width: 135px;
  }
  .branch-sel option {
    background: var(--surf);
    color: var(--ink);
  }
  .tool-btn {
    height: 30px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 0.3rem;
    background: transparent;
    border: 1px solid var(--line);
    border-radius: 7px;
    color: var(--ink2);
    padding: 0 0.56rem;
    font-size: 12.5px;
    font-weight: 500;
    cursor: pointer;
    white-space: nowrap;
    transition: border-color 140ms var(--ease), color 140ms var(--ease), background-color 140ms var(--ease);
  }
  .tool-btn.tool-ico {
    width: 30px;
    padding: 0;
  }
  .tool-btn:hover,
  .tool-btn.on {
    border-color: var(--amber);
    color: var(--ink);
    background: var(--amber-soft);
  }
  .tool-btn.pri-outline {
    border-color: var(--line2);
  }
  .btn-ghost.ico-proof {
    width: 34px;
    height: 34px;
    padding: 0;
    display: grid;
    place-items: center;
    flex-shrink: 0;
  }

  .inline-bar {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    flex-wrap: wrap;
    padding: 0.55rem 0.65rem;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: 8px;
  }

  .bought-strip {
    display: flex;
    flex-direction: column;
    gap: 0.22rem;
    padding: 0.58rem 0.78rem;
    background: var(--ok-soft);
    border: 1px solid var(--ok-line);
    border-radius: var(--radius);
  }
  .bs-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    font-size: var(--text-sm);
    font-weight: 600;
  }
  .bs-sub {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    flex-wrap: wrap;
  }

  /* Direct Market Publish Strip (quiet hairline row) */
  .mkt-strip {
    display: flex;
    flex-direction: column;
    gap: 0.65rem;
    padding: 0.65rem 0 0;
    border-top: 1px solid var(--line);
  }
  .ms-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.65rem;
    flex-wrap: wrap;
  }
  .switch-btn {
    display: inline-flex;
    align-items: center;
    gap: 0.5rem;
    background: none;
    border: 0;
    padding: 0;
    cursor: pointer;
    color: var(--ink2);
  }
  .switch-btn:disabled {
    opacity: 0.5;
  }
  .sw-track {
    width: 32px;
    height: 18px;
    border-radius: 99px;
    background: var(--bg-deep);
    border: 1px solid var(--line2);
    display: inline-flex;
    align-items: center;
    padding: 2px;
    transition: background-color 160ms var(--ease), border-color 160ms var(--ease);
  }
  .switch-btn.on .sw-track {
    background: var(--ok-soft-hi);
    border-color: var(--ok);
  }
  .sw-thumb {
    width: 12px;
    height: 12px;
    border-radius: 50%;
    background: var(--mut);
    transition: transform 160ms var(--ease), background-color 160ms var(--ease);
  }
  .switch-btn.on .sw-thumb {
    transform: translateX(14px);
    background: var(--ok);
  }
  .sw-label {
    font-size: var(--text-sm);
    font-weight: 600;
    color: var(--ink);
  }
  .ms-meta {
    display: flex;
    align-items: center;
    gap: 0.32rem;
    font-size: 12.5px;
    flex-wrap: wrap;
  }
  .ms-acts {
    display: flex;
    align-items: center;
    gap: 0.75rem;
    margin-left: auto;
  }

  .cond-form {
    display: flex;
    align-items: flex-end;
    gap: 0.5rem;
    flex-wrap: wrap;
    padding-top: 0.55rem;
    border-top: 1px solid var(--line);
  }
  .cf-fld {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    flex: 1;
    min-width: 110px;
  }
  .cf-fld.narrow {
    flex: 0 0 96px;
    min-width: 96px;
  }

  .share-card {
    display: flex;
    flex-direction: column;
    gap: 0.72rem;
    padding: 0.9rem 1rem;
    border-radius: 10px;
    border: 1px solid var(--line2);
    background: var(--surf);
  }
  .sc-head {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 0.75rem;
  }
  .sc-title-wrap {
    display: flex;
    flex-direction: column;
    gap: 0.2rem;
    min-width: 0;
  }
  .sc-title-line {
    display: flex;
    align-items: baseline;
    gap: 0.45rem;
    flex-wrap: wrap;
    font-size: 13.5px;
    color: var(--ink);
  }
  .sc-head-acts {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    flex-shrink: 0;
  }
  .sc-close {
    width: 26px;
    height: 26px;
    border-radius: 6px;
    border: 1px solid transparent;
    background: transparent;
    color: var(--mut);
    font-size: 16px;
    line-height: 1;
    cursor: pointer;
    display: inline-flex;
    align-items: center;
    justify-content: center;
  }
  .sc-close:hover {
    color: var(--ink);
    background: var(--surf2);
  }
  .sc-section {
    display: flex;
    flex-direction: column;
    gap: 0.42rem;
  }
  .sc-sep {
    padding-top: 0.65rem;
    border-top: 1px solid var(--line);
  }
  .sc-lbl {
    font-weight: 500;
  }
  .sc-input {
    width: 100%;
    background: var(--bg-deep);
    border: 1px solid var(--line2);
    border-radius: 7px;
    padding: 0.44rem 0.68rem;
    font-size: var(--text-sm);
    color: var(--ink);
  }
  .sc-input:focus {
    outline: none;
    border-color: var(--amber);
  }
  .sc-row-between {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.6rem;
    flex-wrap: wrap;
  }
  .sc-chk {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    cursor: pointer;
  }
  .sc-chk input {
    accent-color: var(--amber);
    margin: 0;
  }
  .sc-btn {
    padding: 0.34rem 0.78rem;
    font-size: 12.5px;
  }
  .sc-inline,
  .sc-invite-box {
    display: flex;
    align-items: center;
    gap: 0.45rem;
  }
  .sc-inline .sc-input,
  .sc-invite-box .sc-input {
    flex: 1;
    min-width: 0;
  }
  .sc-peers {
    display: flex;
    flex-direction: column;
    gap: 0.32rem;
  }
  .sc-peer-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.6rem;
    padding: 0.4rem 0.6rem;
    border-radius: 7px;
    border: 1px solid var(--line);
    background: var(--bg-deep);
  }
  .sc-peer-main {
    display: flex;
    align-items: baseline;
    gap: 0.4rem;
    min-width: 0;
    flex-wrap: wrap;
  }
  .sc-revoke {
    background: none;
    border: 0;
    padding: 0.1rem 0.25rem;
    cursor: pointer;
    font-weight: 500;
    flex-shrink: 0;
  }
  .sc-revoke:hover {
    text-decoration: underline;
    text-underline-offset: 2px;
  }
  .m0 {
    margin: 0;
  }

  .quiet-meta {
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
    padding-top: 0.35rem;
  }
  .lineage-fold {
    display: flex;
    flex-direction: column;
    gap: 0.4rem;
  }
  .lin-head {
    display: flex;
    align-items: center;
    gap: 0.5rem;
    flex-wrap: wrap;
  }
  .lin-toggle {
    display: inline-flex;
    align-items: center;
    gap: 0.32rem;
    background: none;
    border: 0;
    padding: 0;
    color: var(--mut);
    cursor: pointer;
    font-weight: 500;
  }
  .lin-toggle:hover {
    text-decoration: underline;
    text-underline-offset: 2px;
  }
  .lin-links {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 0.26rem;
  }
  .lin-link {
    background: none;
    border: 0;
    padding: 0;
    display: inline-flex;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 0.32rem;
    text-align: left;
    color: var(--ink);
    font-size: var(--text-sm);
    font-weight: 500;
    cursor: pointer;
  }
  .lin-ref {
    text-decoration: underline;
    text-decoration-color: var(--line2);
    text-underline-offset: 3px;
  }
  .lin-snip {
    font-weight: 400;
    text-decoration: none;
  }
  .lin-link:hover .lin-ref {
    color: var(--amber);
    text-decoration-color: var(--amber);
  }

  .claims-stage {
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
  }
  .claims-meta {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    flex-wrap: wrap;
  }
  .claims-list {
    display: flex;
    flex-direction: column;
    border-top: 1px solid var(--line);
  }
  .claims-list.single-claim {
    border-top: 0;
  }
  .claims-list.single-claim .claim-item {
    border-bottom: 0;
    border-radius: 8px;
    padding: 0.45rem 0.55rem;
    margin: 0 -0.55rem;
  }
  .claim-item {
    border-bottom: 1px solid var(--line);
    padding: 0.5rem 0.25rem;
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
    transition: background-color 140ms var(--ease);
  }
  .claim-item:hover,
  .claim-item.open {
    background: var(--row-hover);
  }
  .claim-btn {
    width: 100%;
    text-align: left;
    background: none;
    border: 0;
    padding: 0;
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.7rem;
    cursor: pointer;
    color: var(--ink);
  }
  .claim-text {
    font-size: var(--text-body);
    line-height: 1.58;
    color: var(--ink);
    flex: 1;
    min-width: 0;
  }
  .claim-text.struck {
    color: var(--mut);
    text-decoration: line-through;
    text-decoration-color: var(--mut2);
  }
  .claim-state {
    flex-shrink: 0;
    font-weight: 500;
  }
  .claim-acts {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    flex-wrap: wrap;
  }
  .bad-act {
    color: var(--bad);
  }
  .claim-edit-form {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    flex-wrap: wrap;
  }

  .hist-toggle {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    background: none;
    border: 0;
    padding: 0.15rem 0;
    cursor: pointer;
    color: var(--ink2);
  }
  .hist-toggle:hover {
    color: var(--ink);
  }

  .edit-box {
    display: flex;
    flex-direction: column;
    gap: 0.55rem;
  }
  .ta {
    width: 100%;
    background: var(--bg-deep);
    border: 1px solid var(--line2);
    border-radius: 8px;
    color: var(--ink);
    padding: 0.6rem 0.75rem;
    font-size: var(--text-body);
    line-height: 1.55;
    resize: vertical;
  }
  .edit-bar {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    flex-wrap: wrap;
  }
  .msg-in {
    flex: 1;
    min-width: 100px;
    background: var(--bg-deep);
    border: 1px solid var(--line2);
    border-radius: 7px;
    color: var(--ink);
    padding: 0.36rem 0.6rem;
    font-size: var(--text-sm);
  }
  select.msg-in {
    cursor: pointer;
  }
  select.msg-in option {
    background: var(--surf);
    color: var(--ink);
  }

  /* Compare Revisions */
  .compare-box {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    padding: 0.7rem 0.75rem;
    background: var(--surf);
    border: 1px solid var(--line);
    border-radius: var(--radius);
  }
  .cmp-bar {
    display: flex;
    align-items: center;
    gap: 0.45rem;
    flex-wrap: wrap;
  }
  .cmp-sel {
    flex: 1;
    min-width: 145px;
    background: var(--bg-deep);
    border: 1px solid var(--line2);
    border-radius: 6px;
    color: var(--ink);
    padding: 0.32rem 0.5rem;
    font-size: 12px;
  }

  /* Interactive Git Commit & Seal Tree */
  .git-section {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    padding-top: 0.85rem;
    border-top: 1px solid var(--line);
  }
  .sec-hd {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
  }
  .sec-lbl {
    font-size: var(--text-sm);
    font-weight: 600;
    color: var(--ink2);
  }

  .git-tree {
    display: flex;
    flex-direction: column;
  }
  .git-row {
    display: grid;
    grid-template-columns: 28px minmax(0, 1fr);
    gap: 0.4rem;
    align-items: stretch;
  }
  .rail {
    position: relative;
    display: flex;
    flex-direction: column;
    align-items: flex-start;
  }
  .rail-svg {
    width: 28px;
    height: 40px;
    flex-shrink: 0;
  }
  .rail-stem {
    flex: 1;
    width: 1.5px;
    background: var(--line2);
    margin-left: 11.25px;
    margin-top: -2px;
  }
  .rail-line {
    stroke: var(--line2);
    stroke-width: 1.5;
  }
  .rail-line.sealed {
    stroke: var(--ok-line);
  }
  .rail-branch {
    stroke: var(--amber);
    stroke-width: 1.5;
  }
  .node-halo.ok {
    fill: var(--ok-soft-hi);
  }
  .node-solid.ok {
    fill: var(--ok);
  }
  .node-solid.past {
    fill: var(--mut);
  }
  .node-draft {
    fill: var(--bg);
    stroke: var(--amber);
    stroke-width: 2;
  }

  .commit-col {
    min-width: 0;
    padding-bottom: 0.45rem;
  }
  .commit-head {
    display: flex;
    align-items: center;
    gap: 0.35rem;
  }
  .commit-btn {
    flex: 1;
    min-width: 0;
    text-align: left;
    background: transparent;
    border: 0;
    border-radius: 8px;
    padding: 0.38rem 0.52rem;
    color: inherit;
    cursor: pointer;
    display: flex;
    flex-direction: column;
    gap: 0.16rem;
    transition: background-color 140ms var(--ease);
  }
  .commit-btn:hover,
  .git-row.open .commit-btn {
    background: var(--surf);
  }
  .restore-btn {
    flex-shrink: 0;
    background: transparent;
    border: 1px solid var(--line);
    border-radius: 6px;
    color: var(--mut);
    font-size: 11.5px;
    padding: 0.24rem 0.5rem;
    cursor: pointer;
    transition: border-color 140ms var(--ease), color 140ms var(--ease);
  }
  .restore-btn:hover {
    border-color: var(--amber);
    color: var(--amber);
  }
  .c-top {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.5rem;
  }
  .c-msg {
    font-size: var(--text-sm);
    font-weight: 500;
    color: var(--ink);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .c-ver {
    font-size: 12px;
    color: var(--mut2);
    flex-shrink: 0;
  }
  .c-meta {
    display: flex;
    align-items: center;
    gap: 0.35rem;
    font-size: 12px;
    color: var(--mut);
    flex-wrap: wrap;
  }
  .c-toggle {
    margin-left: auto;
    color: var(--mut2);
  }
  .commit-btn:hover .c-toggle {
    color: var(--ink2);
  }

  /* Inline & Intra-Line Surgical Diff */
  .diff-view {
    margin-top: 0.35rem;
    border-radius: 8px;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    overflow: hidden;
    font-size: 12.5px;
    line-height: 1.58;
  }
  .d-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem;
    padding: 0.28rem 0.55rem;
    border-bottom: 1px solid var(--line);
    background: var(--surf);
    font-size: 11px;
  }
  .d-stat {
    display: inline-flex;
    align-items: center;
    gap: 0.15rem;
    font-weight: 600;
  }
  .d-seg {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    padding: 1px;
    border-radius: 5px;
    background: var(--bg-deep);
    border: 1px solid var(--line);
  }
  .d-seg button {
    border: 0;
    background: transparent;
    color: var(--mut);
    font-size: 10.5px;
    font-weight: 500;
    padding: 0.1rem 0.42rem;
    border-radius: 4px;
    cursor: pointer;
  }
  .d-seg button.on {
    background: var(--surf2);
    color: var(--ink);
    font-weight: 600;
  }
  .d-inline {
    padding: 0.5rem 0.65rem;
    white-space: pre-wrap;
    word-break: break-word;
    color: var(--ink2);
  }
  .d-tok.eq {
    color: var(--mut);
  }
  .d-tok.del {
    background: var(--diff-del-hl);
    color: var(--diff-del-ink);
    text-decoration: line-through;
    text-decoration-thickness: 1.5px;
    border-radius: 3px;
    padding: 0.04rem 0.2rem;
  }
  .d-tok.add {
    background: var(--diff-add-hl);
    color: var(--diff-add-ink);
    text-decoration: none;
    border-radius: 3px;
    padding: 0.04rem 0.2rem;
    font-weight: 600;
  }
  .d-tok.del + .d-tok.add {
    margin-left: 0.22rem;
  }
  .bad {
    color: var(--bad);
  }
  .d-line {
    display: grid;
    grid-template-columns: 20px minmax(0, 1fr);
    padding: 0.26rem 0.55rem;
    color: var(--mut);
  }
  .d-line.add {
    background: var(--diff-add-bg);
    color: var(--ink2);
  }
  .d-line.del {
    background: var(--diff-del-bg);
    color: var(--ink2);
  }
  .d-op {
    user-select: none;
    opacity: 0.75;
    font-weight: 600;
  }
  .d-line.add .d-op {
    color: var(--ok);
  }
  .d-line.del .d-op {
    color: var(--bad);
  }
  .d-txt {
    white-space: pre-wrap;
    word-break: break-word;
  }
  .d-hl {
    border-radius: 3px;
    padding: 0.02rem 0.16rem;
    font-weight: 600;
  }
  .d-hl.add {
    background: var(--diff-add-hl);
    color: var(--diff-add-ink);
  }
  .d-hl.del {
    background: var(--diff-del-hl);
    color: var(--diff-del-ink);
    text-decoration: line-through;
  }

  /* Unified Anchor = Proof Bar */
  .proof-bar {
    display: flex;
    flex-direction: column;
    gap: 0.65rem;
    padding-top: 0.85rem;
    border-top: 1px solid var(--line);
  }
  .pb-row {
    display: flex;
    align-items: center;
    gap: 0.55rem;
    flex-wrap: wrap;
  }
  .pb-draft {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 0.4rem;
  }

  /* Quiet Disclosure Footer */
  .tp-foot {
    display: flex;
    flex-direction: column;
    gap: 0.65rem;
    padding-top: 0.85rem;
    border-top: 1px solid var(--line);
  }
  .foot-links {
    display: flex;
    align-items: center;
    gap: 1.1rem;
  }
  .foot-btn,
  .text-act,
  .danger-link {
    background: none;
    border: 0;
    padding: 0;
    font-size: var(--text-sm);
    cursor: pointer;
    text-decoration: none;
  }
  .foot-btn {
    color: var(--mut);
  }
  .foot-btn:hover {
    color: var(--ink);
  }
  .text-act {
    color: var(--ink2);
    font-weight: 500;
  }
  .text-act:hover,
  .text-act.accent {
    color: var(--amber);
  }
  .danger-link {
    color: var(--bad);
    text-align: left;
  }

  .sub-box {
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    padding: 0.7rem;
    background: var(--bg-deep);
    border: 1px solid var(--line);
    border-radius: var(--radius);
  }
  .sb-top {
    display: flex;
    justify-content: space-between;
    align-items: center;
    gap: 0.5rem;
  }
  .file-row {
    width: 100%;
    display: flex;
    justify-content: space-between;
    gap: 0.5rem;
    background: transparent;
    border: 0;
    border-radius: 6px;
    padding: 0.35rem 0.45rem;
    color: var(--ink2);
    cursor: pointer;
    text-align: left;
  }
  .file-row:hover {
    background: var(--surf);
    color: var(--ink);
  }
  .file-pre {
    margin: 0;
    max-height: 200px;
    overflow: auto;
    font-size: 12.5px;
    color: var(--ink2);
    white-space: pre-wrap;
    word-break: break-word;
  }
  .tech-kv {
    margin: 0;
    display: grid;
    grid-template-columns: 82px minmax(0, 1fr);
    gap: 0.25rem 0.6rem;
    font-size: 12.5px;
  }
  .tech-kv dt {
    color: var(--mut2);
  }
  .tech-kv dd {
    margin: 0;
    color: var(--ink2);
    word-break: break-all;
  }
  .exp-link {
    color: var(--amber);
    text-decoration: none;
  }
  .exp-link:hover {
    text-decoration: underline;
  }

  .btn-pri {
    background: var(--amber);
    color: var(--on-amber);
    border: 0;
    border-radius: 7px;
    padding: 0.4rem 0.82rem;
    font-size: var(--text-sm);
    font-weight: 600;
    cursor: pointer;
    white-space: nowrap;
  }
  .btn-pri:disabled {
    opacity: 0.45;
    cursor: default;
  }
  .btn-ghost {
    background: transparent;
    color: var(--ink2);
    border: 1px solid var(--line2);
    border-radius: 7px;
    padding: 0.38rem 0.72rem;
    font-size: var(--text-sm);
    cursor: pointer;
    white-space: nowrap;
  }
  .btn-ghost:hover {
    border-color: var(--amber);
    color: var(--ink);
  }

  .xs {
    font-size: 11.5px;
  }
  .sm {
    font-size: var(--text-sm);
  }
  .ok {
    color: var(--ok);
  }
  .amber {
    color: var(--amber);
  }
  .mut {
    color: var(--mut);
  }

  /* Memory Hyperlinks: Copy Link Popover, Citation Context Banner, Wiki Chips, Backlinks */
  .link-menu-wrap {
    position: relative;
  }
  .link-pop {
    position: absolute;
    right: 0;
    left: auto;
    top: calc(100% + 6px);
    z-index: 30;
    min-width: 220px;
    max-width: min(360px, calc(100vw - 2rem));
    background: var(--surf);
    border: 1px solid var(--line2);
    border-radius: 10px;
    padding: 0.35rem;
    box-shadow: 0 12px 30px rgba(0, 0, 0, 0.32);
    display: flex;
    flex-direction: column;
    gap: 0.14rem;
  }
  .link-pop button {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.85rem;
    width: 100%;
    text-align: left;
    background: transparent;
    border: 0;
    border-radius: 7px;
    padding: 0.48rem 0.65rem;
    color: var(--ink);
    font-size: var(--text-sm);
    cursor: pointer;
    transition: background-color 120ms var(--ease);
  }
  .link-pop button > span:first-child {
    white-space: nowrap;
    flex-shrink: 0;
  }
  .link-pop button > span:last-child {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    max-width: 165px;
  }
  .link-pop button:hover {
    background: var(--surf2);
  }

  .cite-banner {
    background: var(--amber-soft);
    border: 1px solid rgba(247, 153, 27, 0.34);
    border-radius: 10px;
    padding: 0.65rem 0.8rem;
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
  }
  .cb-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 0.65rem;
    flex-wrap: wrap;
  }
  .cb-left {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    flex-wrap: wrap;
    font-size: var(--text-sm);
    color: var(--ink);
  }
  .cb-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    flex-shrink: 0;
  }
  .cb-dot.ok {
    background: var(--ok);
  }
  .cb-dot.amber {
    background: var(--amber);
  }
  .cb-acts {
    display: inline-flex;
    align-items: center;
    gap: 0.65rem;
  }
  .cb-close {
    background: none;
    border: 0;
    color: var(--mut);
    font-size: 15px;
    line-height: 1;
    cursor: pointer;
    padding: 0.1rem 0.25rem;
  }
  .cb-close:hover {
    color: var(--ink);
  }
  .cb-note {
    margin: 0;
    line-height: 1.45;
  }

  .wiki-chip {
    display: inline-flex;
    align-items: center;
    background: var(--amber-soft);
    color: var(--amber);
    border: 1px solid rgba(247, 153, 27, 0.35);
    border-radius: 6px;
    padding: 0.05rem 0.42rem;
    font-size: 0.86em;
    font-weight: 500;
    cursor: pointer;
    vertical-align: baseline;
    transition: background-color 120ms var(--ease), border-color 120ms var(--ease);
  }
  .wiki-chip:hover {
    background: rgba(247, 153, 27, 0.24);
    border-color: var(--amber);
  }
  .cite-mark {
    background: rgba(247, 153, 27, 0.24);
    color: inherit;
    padding: 0.06rem 0.22rem;
    border-radius: 4px;
    border-bottom: 1.5px solid var(--amber);
  }

  .backlinks-box {
    margin-top: 0.75rem;
    padding-top: 0.7rem;
    border-top: 1px solid var(--line);
    display: flex;
    flex-direction: column;
    gap: 0.45rem;
  }
  .bl-kicker {
    letter-spacing: 0.06em;
  }
  .bl-list {
    display: flex;
    flex-direction: column;
    gap: 0.35rem;
  }
  .bl-item {
    display: flex;
    align-items: baseline;
    gap: 0.55rem;
    width: 100%;
    text-align: left;
    background: var(--surf2);
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 0.42rem 0.65rem;
    cursor: pointer;
    transition: border-color 120ms var(--ease);
  }
  .bl-item:hover {
    border-color: var(--amber);
  }
  .bl-ref {
    flex-shrink: 0;
    font-weight: 600;
  }
  .bl-snip {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .scope-inline-wrap {
    display: inline-flex;
    align-items: center;
  }
  .scope-inline-sel {
    background: var(--surf2);
    color: var(--mut);
    border: 1px solid var(--line2);
    border-radius: 6px;
    padding: 0.1rem 0.38rem;
    font: inherit;
    font-size: var(--text-xs, 12px);
    cursor: pointer;
  }
  .scope-inline-sel.amber {
    color: var(--amber);
    border-color: color-mix(in srgb, var(--amber) 45%, var(--line2));
  }
  .scope-inline-sel:hover:not(:disabled) {
    border-color: var(--amber);
    color: var(--ink);
  }
</style>
