export interface LawBookStateSummary {
  shard: string
  aboxRoot: string
  rulesRoot: string
  policyRoot?: string
  factCount: number
  ruleCount: number
  currentEpoch: number
}

export interface CanonicalAssertionInput {
  id?: string
  subject: string
  subjectType?: string
  predicate: string
  object: string
  objectType: string
  polarity?: string
  evidenceRef?: string
}

export interface CompiledSpan {
  kind: 'verified_fact' | 'transition'
  text: string
  assertionId?: string
  assertionHash?: string
  evidenceRef?: string
  templateId?: string
  templateHash?: string
}

export interface OutputDAG {
  nodes: Array<{ id: string; kind: string; atom: string; factRef?: string; ruleHash?: string; topoIndex: number }>
  edges?: Array<{ fromId: string; toId: string }>
  terminalNodeId: string
  derivationDigest: string
  signerPub?: string
  signatureHex?: string
}

export interface CompiledOutput {
  mode: 'slot_compiled' | 'deterministic_fallback'
  fallbackReason?: string
  spans: CompiledSpan[]
  renderedText: string
  templateRegistryRoot: string
  outputDigest: string
  outputDag?: OutputDAG
}

export interface DerivationNode {
  atom: string
  factRef?: { shard: string; seq: number }
  factHdp?: string
  negated?: boolean
  step?: DerivationStep
}

export interface DerivationStep {
  derivedAtom: string
  ruleHash: string
  ruleText?: string
  bindings?: Record<string, string>
  premises: DerivationNode[]
}

export interface AdjudicationTransition {
  v: number
  id: string
  shard: string
  seq: number
  queryAtom: string
  atAnchor?: number
  preStateRoot: string
  inputDigest: string
  aboxRoot: string
  rulesRoot: string
  policyRoot: string
  clearanceRoot: string
  verdict: 'PROVEN' | 'DENIED' | 'UNPROVABLE'
  derivationDigest: string
  outputDigest: string
  postStateRoot: string
  revocationSmtRoot?: string
  derivedTier?: number
  anchorBatchN?: number
  anchorTxid?: string
  timestampMs: number
  signerPub?: string
  signatureHex?: string
}

export interface AdjudicateResponse {
  verdict: 'PROVEN' | 'DENIED' | 'UNPROVABLE'
  queryAtom: string
  shard: string
  atAnchor: number
  proof?: DerivationStep
  derivationDigest: string
  transition: AdjudicationTransition
  aboxRoot: string
  rulesRoot: string
  policyRoot?: string
  clearanceRoot: string
  provenAssertions?: CanonicalAssertionInput[]
  compiledOutput?: CompiledOutput
  derivedTier?: number
  partiallyRedacted?: boolean
  authzReceipt?: { decision: string; policyHash: string; issuerPub: string }
  receiptToken: string
  bundle?: Record<string, unknown>
  attestationOnly?: boolean
  honestyNote?: string
  truthNote: string
}

export interface LawBookListing {
  id: string
  shard: string
  title: string
  description?: string
  priceSats: number
  sellerPub: string
  publishedAt: number
  manifest: {
    format: string
    shard: string
    factCount: number
    ruleCount: number
    aboxRoot: string
    rulesRoot: string
  }
}

export interface AutomatonRecord {
  id: string
  shard?: string
  currentLabel: string
  finalStates: string[]
  rules: Array<{ fromState: string; symbol: string; toState: string }>
  deltaRootHex: string
  finalRootHex: string
  stateQHex: string
  stepCount: number
  historyRootHex: string
  halted: boolean
  lockingScriptHex: string
  deployTxid?: string
  lastStepTxid?: string
  haltTxid?: string
  outpoint?: string
}

export interface DomainEdge {
  parent: string
  child: string
}

export interface BfingerHandleStatus {
  registered: boolean
  fingerProof?: {
    handle: string
    identityPubHex: string
    seq: number
    carrierTxId: string
    tokenTxId: string
  }
}

async function reqJSON<T>(url: string, init?: RequestInit): Promise<T> {
  const r = await fetch(url, {
    ...init,
    headers: {
      'content-type': 'application/json',
      'X-Nektar-CSRF': '1',
      ...(init?.headers ?? {})
    }
  })
  const data = (await r.json().catch(() => ({}))) as { error?: string } & T
  if (!r.ok) {
    throw new Error(data.error || `HTTP ${r.status}`)
  }
  return data
}

export const getLawBookState = (shard: string) =>
  reqJSON<LawBookStateSummary>(`/v1/lawbook/${encodeURIComponent(shard)}/state`)

export const assertLawBookFacts = (
  shard: string,
  payload: {
    tier: number
    domain?: string
    atoms?: string[]
    assertions?: CanonicalAssertionInput[]
    annotation?: string
    anchor?: boolean
  }
) =>
  reqJSON<Record<string, unknown>>(`/v1/lawbook/${encodeURIComponent(shard)}/facts`, {
    method: 'POST',
    body: JSON.stringify(payload)
  })

export const commitLawBookRules = (
  shard: string,
  payload: { tier: number; domain?: string; rules: string[]; anchor?: boolean }
) =>
  reqJSON<Record<string, unknown>>(`/v1/lawbook/${encodeURIComponent(shard)}/rules`, {
    method: 'POST',
    body: JSON.stringify(payload)
  })

export const commitPolicyDAG = (name: string, rules: string[]) =>
  reqJSON<{ ok: boolean; policyRoot: string; ruleCount: number }>(`/v1/policies/dag`, {
    method: 'POST',
    body: JSON.stringify({ name, rules })
  })

export const rotateLawBookEpoch = (shard: string) =>
  reqJSON<{ shard: string; epoch: number }>(`/v1/lawbook/${encodeURIComponent(shard)}/rotate-epoch`, {
    method: 'POST',
    body: '{}'
  })

export const issueKeyRing = (req: {
  principalPubHex?: string
  grants: Array<{
    shard: string
    minEpoch: number
    maxEpoch: number
    allowedTiers: number[]
    allowedDomains: string[]
  }>
}) =>
  reqJSON<Record<string, unknown>>(`/v1/clearances`, {
    method: 'POST',
    body: JSON.stringify(req)
  })

export const runAdjudicate = (payload: {
  shard: string
  queryAtom: string
  prohibitionQueryAtom?: string
  atAnchor?: number
  maxDisclosedTier?: number
  keyRing?: Record<string, unknown>
  presentationPlan?: Record<string, unknown>
}) =>
  reqJSON<AdjudicateResponse>(`/v1/adjudicate`, {
    method: 'POST',
    body: JSON.stringify(payload)
  })

export const getLawBookDomains = (shard: string) =>
  reqJSON<{ shard: string; edges: DomainEdge[] }>(`/v1/lawbook/${encodeURIComponent(shard)}/domains`)

export const setLawBookDomains = (shard: string, edges: DomainEdge[]) =>
  reqJSON<{ ok: boolean; shard: string; edges: DomainEdge[] }>(
    `/v1/lawbook/${encodeURIComponent(shard)}/domains`,
    {
      method: 'POST',
      body: JSON.stringify({ edges })
    }
  )

export const exportInstanceDAG = (shard: string, predicates: string[]) =>
  reqJSON<Record<string, unknown>>(`/v1/lawbook/${encodeURIComponent(shard)}/instance`, {
    method: 'POST',
    body: JSON.stringify({ predicates })
  })

export const sealKeyRingHTTP = (
  keyRing: Record<string, unknown>,
  mode: 'bbox' | 'bsecret',
  recipientPubHex?: string
) =>
  reqJSON<{ mode: string; envelopeHex: string }>(`/v1/clearances/seal`, {
    method: 'POST',
    body: JSON.stringify({ keyRing, mode, recipientPubHex: recipientPubHex || undefined })
  })

export const getBfingerHandle = () => reqJSON<BfingerHandleStatus>(`/v1/identity/bfinger`)

export const publishBfingerHandle = (handle: string) =>
  reqJSON<{ handle: string; identityPubHex: string; tokenTxId: string; carrierTxId: string }>(
    `/v1/identity/bfinger`,
    {
      method: 'POST',
      body: JSON.stringify({ handle })
    }
  )

export const verifyInstanceDAGHTTP = (bundle: Record<string, unknown>) =>
  reqJSON<Record<string, unknown>>(`/v1/verify/instance`, {
    method: 'POST',
    body: JSON.stringify({ bundle, offlineStructural: true, allowUnanchored: true })
  })

export const listTransitions = (shard: string) =>
  reqJSON<{ shard: string; count: number; transitions: AdjudicationTransition[] }>(
    `/v1/ledger/${encodeURIComponent(shard)}/transitions`
  )

export const anchorShard = (shard: string) =>
  reqJSON<Record<string, unknown>>(`/v1/anchor`, {
    method: 'POST',
    body: JSON.stringify({ shard })
  })

export const deployAutomaton = (spec: {
  id: string
  shard: string
  initialState: string
  finalStates: string[]
  rules: Array<{ fromState: string; symbol: string; toState: string }>
}) =>
  reqJSON<AutomatonRecord>(`/v1/automaton/deploy`, {
    method: 'POST',
    body: JSON.stringify(spec)
  })

export const stepAutomaton = (id: string, symbol: string, transition: AdjudicationTransition) =>
  reqJSON<AutomatonRecord>(`/v1/automaton/step`, {
    method: 'POST',
    body: JSON.stringify({ id, symbol, transition })
  })

export const haltAutomaton = (id: string) =>
  reqJSON<AutomatonRecord>(`/v1/automaton/halt`, {
    method: 'POST',
    body: JSON.stringify({ id })
  })

export const verifyAuditBundleHTTP = (bundle: Record<string, unknown>) =>
  reqJSON<Record<string, unknown>>(`/v1/verify/bundle`, {
    method: 'POST',
    body: JSON.stringify({ bundle, offlineStructural: true, allowUnanchored: true })
  })

export const verifyReceiptTokenHTTP = (token: string) =>
  reqJSON<Record<string, unknown>>(`/v1/verify`, {
    method: 'POST',
    body: JSON.stringify({ receipt: token })
  })

export const verifyLawBookZipHTTP = (zipBase64: string, queryAtom?: string, expectedIssuerPub?: string) =>
  reqJSON<Record<string, unknown>>(`/v1/verify/lawbook`, {
    method: 'POST',
    body: JSON.stringify({ zipBase64, queryAtom: queryAtom || undefined, expectedIssuerPub: expectedIssuerPub || undefined })
  })

export const listStoreCatalog = () =>
  reqJSON<{ count: number; listings: LawBookListing[] }>(`/v1/store/catalog`)

export const publishStoreLawBook = (shard: string, title: string, priceSats: number) =>
  reqJSON<LawBookListing>(`/v1/store/publish`, {
    method: 'POST',
    body: JSON.stringify({ shard, title, priceSats })
  })
