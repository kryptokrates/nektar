import type { CitedSource, VerifyReceiptPayload } from './types.ts'
import { prettyMemoryName, shortSha } from './format.ts'

const GENESIS_BLOCK_HASH = '000000000019d6689c085ae165831e934ff763ae46a2a6c172b3f1b60a8ce26f'

function isMainnetNetwork(network?: string): boolean {
  const n = (network ?? '').trim().toLowerCase()
  return n === 'main' || n === 'mainnet'
}

function wocBaseUrl(network?: string): string {
  return isMainnetNetwork(network) ? 'https://whatsonchain.com' : 'https://test.whatsonchain.com'
}

export function buildWocTxUrl(txid?: string, network?: string): string {
  const clean = (txid ?? '').trim()
  if (!clean || !/^[0-9a-fA-F]{16,}$/.test(clean)) return ''
  return `${wocBaseUrl(network)}/tx/${encodeURIComponent(clean)}`
}

export function buildWocBlockUrl(blockHeight?: number | null, network?: string): string {
  if (typeof blockHeight !== 'number' || !Number.isFinite(blockHeight) || blockHeight < 0) return ''
  return `${wocBaseUrl(network)}/block-height/${Math.floor(blockHeight)}`
}

type ProofChainNodeKind = 'answer' | 'source' | 'rule' | 'block' | 'genesis'
type ProofChainTone = 'ok' | 'amber' | 'bad' | 'muted'

export interface ProofChainNode {
  id: string
  kind: ProofChainNodeKind
  tone: ProofChainTone
  title: string
  subtitle?: string
  isBranch?: boolean
  dashedBelow?: boolean
  source?: CitedSource
  txid?: string
  txShort?: string
  wocTxUrl?: string
  blockHeight?: number
  wocBlockUrl?: string
  badge?: string
}

export function buildProofChainNodes(
  data: VerifyReceiptPayload,
  opts?: { network?: string; passedChecks?: number; totalChecks?: number }
): ProofChainNode[] {
  const network = opts?.network
  const isBox = data.kind === 'box' || (data.receiptToken || data.receipt?.token || '').startsWith('nektarx1.')
  const verdictTone: ProofChainTone =
    data.verdict === 'green' ? 'ok' : data.verdict === 'amber' ? 'amber' : 'bad'

  const sources = data.sources ?? []
  const factualSources = sources.filter((s) => s.role !== 'output_rule')
  const ruleSources = sources.filter((s) => s.role === 'output_rule')

  const nodes: ProofChainNode[] = []

  // 1. Head node: the Answer / Proof receipt
  const headBadge =
    typeof opts?.passedChecks === 'number' && typeof opts?.totalChecks === 'number' && opts.totalChecks > 0
      ? `${opts.passedChecks}/${opts.totalChecks}`
      : verdictTone === 'ok'
        ? 'OK'
        : verdictTone === 'amber'
          ? 'Draft'
          : 'Failed'

  const payTx = data.receipt?.paymentTxId
  nodes.push({
    id: 'head',
    kind: 'answer',
    tone: verdictTone,
    title: isBox
      ? verdictTone === 'ok'
        ? 'Tool output verified'
        : 'Tool verification failed'
      : verdictTone === 'ok'
        ? 'Answer verified'
        : verdictTone === 'amber'
          ? 'Saved locally'
          : 'Tampering detected',
    subtitle: isBox
      ? data.receipt?.box || data.receipt?.skill || 'WASM Box'
      : factualSources.length > 0
        ? `Grounded in ${factualSources.length} ${factualSources.length === 1 ? 'note' : 'notes'}`
        : undefined,
    txid: payTx,
    txShort: payTx ? shortSha(payTx) : undefined,
    wocTxUrl: buildWocTxUrl(payTx, network),
    badge: headBadge
  })

  // 2. Cited source notes (GitHub commit-branch style when multiple)
  factualSources.forEach((src, idx) => {
    const srcTone: ProofChainTone = verdictTone === 'bad' ? 'bad' : src.settled || src.anchorTxid ? 'ok' : 'amber'
    const tx = src.anchorTxid
    nodes.push({
      id: `src-${src.shard}-${src.seq}-${idx}`,
      kind: 'source',
      tone: srcTone,
      title: prettyMemoryName(src.shard),
      subtitle: src.snippet,
      isBranch: idx > 0,
      source: src,
      txid: tx,
      txShort: tx ? shortSha(tx) : undefined,
      wocTxUrl: buildWocTxUrl(tx, network),
      blockHeight: src.blockHeight,
      wocBlockUrl: buildWocBlockUrl(src.blockHeight, network),
      badge: src.origin === 'bought' ? 'Bought' : src.rev && src.rev > 1 ? `v${src.rev}` : undefined
    })
  })

  // 3. Optional formatting rule source
  ruleSources.forEach((ruleSrc, idx) => {
    const tx = ruleSrc.anchorTxid
    nodes.push({
      id: `rule-${ruleSrc.shard}-${ruleSrc.seq}-${idx}`,
      kind: 'rule',
      tone: ruleSrc.settled || ruleSrc.anchorTxid ? 'ok' : 'amber',
      title: `${prettyMemoryName(ruleSrc.shard)} (rule)`,
      subtitle: ruleSrc.snippet,
      isBranch: true,
      source: ruleSrc,
      txid: tx,
      txShort: tx ? shortSha(tx) : undefined,
      wocTxUrl: buildWocTxUrl(tx, network),
      blockHeight: ruleSrc.blockHeight,
      wocBlockUrl: buildWocBlockUrl(ruleSrc.blockHeight, network)
    })
  })

  // 4. On-chain BSV Block Anchor node
  const primaryTx =
    factualSources.find((s) => Boolean(s.anchorTxid))?.anchorTxid ||
    sources.find((s) => Boolean(s.anchorTxid))?.anchorTxid ||
    data.receipt?.paymentTxId
  const minedHeights = sources
    .map((s) => s.blockHeight)
    .filter((h): h is number => typeof h === 'number' && h > 0)
  const blockHeight =
    (minedHeights.length > 0 ? Math.max(...minedHeights) : undefined) ??
    (data.trustReport?.consensusBlockHeight && data.trustReport.consensusBlockHeight > 0
      ? data.trustReport.consensusBlockHeight
      : undefined)

  const hasOnChainBlock = typeof blockHeight === 'number' && blockHeight > 0
  const hasBroadcastTx = Boolean(primaryTx)
  const blockTone: ProofChainTone =
    verdictTone === 'bad'
      ? 'bad'
      : hasOnChainBlock
        ? 'ok'
        : hasBroadcastTx
          ? 'amber'
          : 'muted'

  nodes.push({
    id: 'block',
    kind: 'block',
    tone: blockTone,
    title: hasOnChainBlock
      ? `BSV Block #${blockHeight.toLocaleString('en-US')}`
      : hasBroadcastTx
        ? 'BSV Transaction (confirming)'
        : 'Not yet anchored on BSV',
    subtitle: hasOnChainBlock
      ? 'Merkle proof sealed in block header'
      : hasBroadcastTx
        ? 'Broadcast · awaiting next block'
        : 'Lock note to anchor on Bitcoin (BSV)',
    dashedBelow: true,
    txid: primaryTx,
    txShort: primaryTx ? shortSha(primaryTx) : undefined,
    wocTxUrl: buildWocTxUrl(primaryTx, network),
    blockHeight,
    wocBlockUrl: buildWocBlockUrl(blockHeight, network)
  })

  // 5. Terminal root node: Bitcoin Genesis Block #0
  const genesisLinked = hasOnChainBlock && verdictTone !== 'bad'
  nodes.push({
    id: 'genesis',
    kind: 'genesis',
    tone: verdictTone === 'bad' ? 'bad' : genesisLinked ? 'ok' : 'muted',
    title: 'Genesis Block #0',
    subtitle:
      verdictTone === 'bad'
        ? 'Chain broken — proof altered'
        : genesisLinked
          ? 'SPV header chain verified to genesis'
          : 'Linked once sealed in a BSV block',
    blockHeight: 0,
    wocBlockUrl: buildWocBlockUrl(0, network),
    txShort: GENESIS_BLOCK_HASH.slice(0, 10)
  })

  return nodes
}
