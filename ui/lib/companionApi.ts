// Typed same-origin client for the headless `nektar-memory` companion daemon
// proxied through `nektar` at `/v1/companion/status` and `/v1/companion/memory/*`.
import { ensureLoopbackBrc100Session } from './api'

export interface CompanionStatus {
  connected: boolean
  baseUrl: string
  version?: string
  network?: string
  identityPub?: string
  sessionCount?: number
  judge?: {
    configured?: boolean
    connected?: boolean
    baseUrl?: string
    version?: string
    identityPub?: string
    network?: string
    policyGate?: boolean
    policyShard?: string
    error?: string
  }
  ilangCanon?: {
    schema?: string
    license?: string
    specCommit?: string
    dictCommit?: string
    runtimeSha256?: string
    offline?: boolean
  }
  startCommand: string
  error?: string
}

export interface CompanionSpace {
  repo: string
  branch: string
  commitCount: number
  fileCount: number
  fragmentCount: number
  anchorCount: number
  headAnchorTxid?: string
  updatedAt: number
  latestMessage?: string
  state: string
}

export interface CompanionNote {
  shard: string
  seq: number
  path?: string
  text: string
  hdp: string
  level: number
  public?: boolean
  anchorTxid?: string
  createdAt: number
}

export interface CompanionClient {
  id: string
  label: string
  tier: string
  tierLabel: string
  summary: string
  configPath: string
  detected: boolean
  docked: boolean
  oneClick: boolean
}

interface CompanionDoorEntry {
  name: string
  vault: string
  uri: string
  version: number
  contentId: string
  door?: string
  kind?: string
  scope?: string[]
  top?: boolean
  grantMode?: string
  stale?: boolean
  lastVerifiedAt?: number
  why?: string
  updatedAt: number
}

interface CompanionDeviceRecord {
  pubHex: string
  label?: string
  active: boolean
  epoch: number
  updatedAt: number
}

export interface CompanionDoorsResponse {
  ok: boolean
  hall: {
    vault: string
    hall: string
    epoch: number
    revocationSmtRoot: string
    devices: Record<string, CompanionDeviceRecord>
    doors: Record<string, CompanionDoorEntry>
  }
  blogs: {
    stream: string
    batchCount: number
    lastCommit?: string
    intervalRoot?: string
  }
}

export interface CompanionAccessLog {
  id: number
  ts: number
  client: string
  op: string
  shard: string
  tool?: string
  receipt?: string
}

export interface CompanionFV5Result {
  mode: string
  step?: string
  decidingDim?: string
  name?: string
  reason?: string
  actionScore?: number
  restrictive?: boolean
  tightenClass?: 'allow_normal' | 'confirm' | 'escalate' | 'stop' | string
}

interface CompanionILangValidationIssue {
  line?: number
  severity: 'error' | 'warning' | string
  code: string
  message: string
}

interface CompanionILangJudgeBlock {
  version: string
  vector: Record<string, number>
  mode: string
  computedMode: string
  confidence?: number
  reason?: string
  modeMatch: boolean
}

interface CompanionILangProgressEntry {
  phase?: string
  status?: string
  done?: string[]
  next?: string[]
  blockers?: string[]
  raw?: string
}

export interface CompanionILangValidationResult {
  ok: boolean
  strict: boolean
  canonSha256: string
  errors: number
  warnings: number
  judgeBlocks?: CompanionILangJudgeBlock[]
  progress?: CompanionILangProgressEntry[]
  issues?: CompanionILangValidationIssue[]
}

export interface CompanionHandoffReviewResult {
  space: string
  branch: string
  committed: boolean
  seq?: number
  commitHash?: string
  receiptToken?: string
  receiptCallout?: string
  review: {
    status: 'clean' | 'for_owner' | 'rejected' | string
    reasons?: string[]
    droppedSections?: string[]
    validation?: CompanionILangValidationResult
  }
}

export interface CompanionSessionCapsule {
  sessionId: string
  client: string
  space: string
  cwd?: string
  branch?: string
  promptGoal: string
  filesTouched?: string[]
  commandsRun?: string[]
  outcomeSummary?: string
  toolCount: number
  promotedSeq?: number
  createdAt: number
  updatedAt: number
}

export interface CompanionGraphEdge {
  srcSeq: number
  srcPath?: string
  dstTarget: string
  rawTarget?: string
  dstSeq?: number
  dstPath?: string
  kind: string
}

export interface CompanionNoteConnections {
  shard: string
  seq: number
  path?: string
  tags?: string[]
  outgoing?: CompanionGraphEdge[]
  backlinks?: CompanionGraphEdge[]
}

export interface CompanionSpaceGraph {
  space: string
  nodes: Array<{
    seq: number
    path?: string
    title?: string
    tags?: string[]
    outgoingCount: number
    backlinkCount: number
  }>
  edges: CompanionGraphEdge[]
  tags?: Array<{ tag: string; count: number }>
  unresolvedLinks?: CompanionGraphEdge[]
  orphanSeqs?: number[]
}

export interface CompanionConsolidateReport {
  ok: boolean
  filesScanned: number
  similarityThreshold: number
  duplicates?: Array<{
    fileA: string
    fileB: string
    similarity: number
    simHashHamming: number
    kind: string
  }>
  conflicts?: Array<{
    key: string
    kind: string
    entries: Array<{
      file: string
      line: number
      value: string
      by?: string
      conf?: string
      raw: string
    }>
  }>
  brokenWikiLinks?: Array<{
    file: string
    line: number
    target: string
  }>
  hygiene?: {
    constantsChecked: number
    exclusionsChecked: number
    decays?: Array<{ file: string; line: number; kind: string; rule: string; ageDays: number; text: string }>
    missingEdges?: Array<{ file: string; line: number; key: string; field: string; target: string }>
    orphanFacts?: Array<{ file: string; line: number; key: string }>
    staleFiles?: Array<{ file: string; staleAfter: string }>
  }
}

async function companionJSON<T>(url: string, init?: RequestInit): Promise<T> {
  const headers: Record<string, string> = {
    'X-Nektar-CSRF': '1',
    ...(init?.headers ? (init.headers as Record<string, string>) : {})
  }
  if (init?.body && !headers['Content-Type']) {
    headers['Content-Type'] = 'application/json'
  }
  let resp = await fetch(url, { ...init, headers })
  if (resp.status === 401 || resp.status === 403) {
    const unlocked = await ensureLoopbackBrc100Session()
    if (unlocked.ok) {
      resp = await fetch(url, { ...init, headers })
    }
  }
  const txt = await resp.text()
  let data: unknown = {}
  if (txt) {
    try {
      data = JSON.parse(txt)
    } catch {
      throw new Error(`HTTP ${resp.status}: ${txt.slice(0, 180)}`)
    }
  }
  if (!resp.ok) {
    const errMsg = (data as { error?: string })?.error || `HTTP ${resp.status}`
    throw new Error(errMsg)
  }
  return data as T
}

export const companionApi = {
  status: () => companionJSON<CompanionStatus>('/v1/companion/status'),
  listSpaces: () => companionJSON<{ spaces: CompanionSpace[] }>('/v1/companion/memory/spaces'),
  listNotes: (space: string, q = '') => {
    const qs = q.trim() ? `?q=${encodeURIComponent(q.trim())}` : ''
    return companionJSON<{ space: string; notes: CompanionNote[] }>(
      `/v1/companion/memory/spaces/${encodeURIComponent(space)}/notes${qs}`
    )
  },
  remember: (payload: { shard: string; path?: string; text: string; level: number; public?: boolean }) =>
    companionJSON<Record<string, unknown>>('/v1/companion/memory/remember', {
      method: 'POST',
      body: JSON.stringify(payload)
    }),
  anchorSpace: (space: string) =>
    companionJSON<Record<string, unknown>>(`/v1/companion/memory/spaces/${encodeURIComponent(space)}/anchor`, {
      method: 'POST',
      body: JSON.stringify({})
    }),
  syncWorkspace: (dir: string, space: string, branch = 'main') =>
    companionJSON<Record<string, unknown>>('/v1/companion/memory/sync', {
      method: 'POST',
      body: JSON.stringify({ dir, space, branch })
    }),
  bootPacket: (space: string) =>
    companionJSON<{
      space: string
      bytes?: number
      byteCount?: number
      approxTokens: number
      bootMarkdown?: string
      text?: string
      includedPaths?: string[]
      withheldLocked?: number
      handoffProvenance?: string
      handoffOwnerSigned?: boolean
      handoffSeq?: number
      handoffSeqFloor?: number
      ownerPubHex?: string
    }>(`/v1/companion/memory/brain/boot?space=${encodeURIComponent(space)}`),
  signHandoff: (payload: { space: string; branch?: string; scope?: string; autoAnchor?: boolean }) =>
    companionJSON<{
      ok: boolean
      result: {
        space: string
        ownerPubHex: string
        handoffSeq: number
        expiresAt: string
        receiptToken?: string
      }
    }>('/v1/companion/memory/brain/sign-handoff', {
      method: 'POST',
      body: JSON.stringify(payload)
    }),
  closeHandoff: (payload: { space: string; branch?: string; slug?: string; nextTask?: string }) =>
    companionJSON<{
      ok: boolean
      result: {
        space: string
        archivedPath: string
        newFloorSeq: number
      }
    }>('/v1/companion/memory/brain/handoff-close', {
      method: 'POST',
      body: JSON.stringify(payload)
    }),
  dockClients: () => companionJSON<{ clients: CompanionClient[] }>('/v1/companion/memory/dock/clients'),
  dockApply: (payload: { clients?: string[]; projectDir?: string; uninstall?: boolean }) =>
    companionJSON<{ results: Array<{ client: string; label: string; error?: string; requiresRestart?: boolean }> }>(
      '/v1/companion/memory/dock/apply',
      { method: 'POST', body: JSON.stringify(payload) }
    ),
  accessLog: (limit = 40) => companionJSON<{ entries: CompanionAccessLog[] }>(`/v1/companion/memory/access-log?limit=${limit}`),
  doorsStatus: (space: string) =>
    companionJSON<CompanionDoorsResponse>(`/v1/companion/memory/doors/${encodeURIComponent(space)}`),
  doorsImport: (space: string, ledgerEnv: string) =>
    companionJSON<{ ok: boolean; report: { importedCount: number; revocationSmtRoot: string } }>(
      `/v1/companion/memory/doors/${encodeURIComponent(space)}/import`,
      { method: 'POST', body: JSON.stringify({ ledgerEnv }) }
    ),
  doorsHarvest: (space: string, dryRun = false) =>
    companionJSON<{
      ok: boolean
      report: {
        vault: string
        dryRun: boolean
        filesScanned: number
        filesModified: number
        secretsVaulted: number
        findings?: Array<{ path: string; doorName: string; kind: string; top: boolean; placeholder: string }>
      }
    }>(`/v1/companion/memory/doors/${encodeURIComponent(space)}/harvest`, {
      method: 'POST',
      body: JSON.stringify({ dryRun })
    }),
  doorsEnroll: (space: string, pubHex: string, label: string) =>
    companionJSON<CompanionDoorsResponse>(`/v1/companion/memory/doors/${encodeURIComponent(space)}/enroll`, {
      method: 'POST',
      body: JSON.stringify({ pubHex, label })
    }),
  doorsRevoke: (space: string, pubHex: string) =>
    companionJSON<CompanionDoorsResponse>(`/v1/companion/memory/doors/${encodeURIComponent(space)}/revoke`, {
      method: 'POST',
      body: JSON.stringify({ pubHex })
    }),
  evalFV5: (vector: Record<string, number>) =>
    companionJSON<CompanionFV5Result>('/v1/companion/memory/ilang/fv5', {
      method: 'POST',
      body: JSON.stringify({ vector })
    }),
  validateILang: (text: string, strict = false) =>
    companionJSON<CompanionILangValidationResult>('/v1/companion/memory/ilang/validate', {
      method: 'POST',
      body: JSON.stringify({ text, strict })
    }),
  reviewHandoff: (payload: {
    space: string
    branch?: string
    candidate: string
    acceptForOwner?: boolean
    autoAnchor?: boolean
  }) =>
    companionJSON<CompanionHandoffReviewResult>('/v1/companion/memory/brain/handoff-review', {
      method: 'POST',
      body: JSON.stringify(payload)
    }),
  setJudgePolicyGate: (enabled: boolean, policyShard?: string) =>
    companionJSON<{
      ok: boolean
      policyGate: boolean
      policyShard: string
      judge?: CompanionStatus['judge']
    }>('/v1/companion/memory/judge/policy-gate', {
      method: 'POST',
      body: JSON.stringify({ enabled, policyShard: policyShard?.trim() || undefined })
    }),
  verifyArchive: async (buf: Uint8Array) => {
    const resp = await fetch('/v1/companion/memory/verify/archive', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/zip',
        'X-Nektar-CSRF': '1'
      },
      body: new Blob([buf.buffer as ArrayBuffer], { type: 'application/zip' })
    })
    const data = await resp.json()
    if (!resp.ok) throw new Error(data?.error || `HTTP ${resp.status}`)
    return data as { ok: boolean; verdict: string; kind?: string; reason?: string; truthNote?: string }
  },
  verifyMarkdown: (markdown: string) =>
    companionJSON<{ ok: boolean; verdict: string; kind?: string; reason?: string; truthNote?: string }>(
      '/v1/companion/memory/verify',
      { method: 'POST', body: JSON.stringify({ markdown }) }
    ),
  verifyToken: (token: string) =>
    companionJSON<Record<string, unknown>>(
      '/v1/companion/memory/verify',
      { method: 'POST', body: JSON.stringify({ token }) }
    ),
  listSessions: (space = '', q = '', limit = 30) => {
    const params = new URLSearchParams()
    if (space.trim()) params.set('space', space.trim())
    if (q.trim()) params.set('q', q.trim())
    params.set('limit', String(limit))
    return companionJSON<{ ok: boolean; count: number; sessions: CompanionSessionCapsule[] }>(
      `/v1/companion/memory/sessions?${params.toString()}`
    )
  },
  promoteSession: (sessionId: string, space?: string, path?: string) =>
    companionJSON<{ ok: boolean; sessionId: string; space: string; path: string; seq: number }>(
      `/v1/companion/memory/sessions/${encodeURIComponent(sessionId)}/promote`,
      { method: 'POST', body: JSON.stringify({ space, path }) }
    ),
  deleteSession: (sessionId: string) =>
    companionJSON<{ ok: boolean; sessionId: string }>(
      `/v1/companion/memory/sessions/${encodeURIComponent(sessionId)}`,
      { method: 'DELETE' }
    ),
  spaceGraph: (space: string) =>
    companionJSON<CompanionSpaceGraph>(`/v1/companion/memory/spaces/${encodeURIComponent(space)}/graph`),
  noteConnections: (space: string, seq: number, path = '') => {
    const params = new URLSearchParams({ seq: String(seq) })
    if (path.trim()) params.set('path', path.trim())
    return companionJSON<CompanionNoteConnections>(
      `/v1/companion/memory/spaces/${encodeURIComponent(space)}/connections?${params.toString()}`
    )
  },
  consolidateBrain: (space: string, threshold = 0.8) =>
    companionJSON<CompanionConsolidateReport>('/v1/companion/memory/brain/consolidate', {
      method: 'POST',
      body: JSON.stringify({ space, threshold })
    })
}
