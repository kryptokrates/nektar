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
  index?: number
  subject: string
  subjectType?: string
  predicate: string
  object: string
  objectType: string
  polarity?: 'affirmative' | 'negative' | string
  deontic?: '' | 'obligation' | 'prohibition' | 'recommendation' | 'permission' | string
  quantifier?: string
  temporal?: string
  validFromMs?: number
  validToMs?: number
  evidenceRef?: string
  assertionHash?: string
}

export interface LawBookFactItem {
  seq: number
  tier: number
  domain: string
  epoch: number
  hdp: string
  atoms?: string[]
  assertions?: CanonicalAssertionInput[]
  annotation?: string
}

export interface LawBookRuleItem {
  seq: number
  tier: number
  domain: string
  epoch: number
  hdp: string
  clauses: string[]
}

export interface PredicateSchemaItem {
  predicate: string
  subjectType: string
  objectType: string
}

export interface DomainEdge {
  parent: string
  child: string
}

export interface LawBookAnchorItem {
  n: number
  size: number
  rootHex: string
  txid?: string
  settled: boolean
  blockHeight?: number
  createdAt: number
}

export interface LawBookContents {
  summary: LawBookStateSummary
  facts: LawBookFactItem[]
  rules: LawBookRuleItem[]
  policyRules: string[]
  schemas: PredicateSchemaItem[]
  domains: DomainEdge[]
  anchors: LawBookAnchorItem[]
  signerHandle?: string
}

export interface LawBookImportResult {
  ok: boolean
  shard: string
  importedFacts: number
  importedRules: number
  importedPolicy: number
  issuerHandle?: string
  issuerPubHex?: string
  aboxRoot: string
  rulesRoot: string
}

export interface AccessPassRecord {
  id: string
  label: string
  shard: string
  recipientHandle?: string
  recipientPubHex?: string
  tiers: number[]
  domains: string[]
  minEpoch: number
  maxEpoch: number
  clearanceRoot: string
  issuedAt: number
  expiresAtUnix?: number
  status: 'active' | 'revoked'
  revokedAt?: number
  sealedEnvelopeHex?: string
  keyRing?: Record<string, unknown>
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

export interface CompiledOutput {
  mode: 'slot_compiled' | 'deterministic_fallback'
  fallbackReason?: string
  spans: CompiledSpan[]
  renderedText: string
  templateRegistryRoot: string
  outputDigest: string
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
  actorPubHex?: string
  verdict: 'PROVEN' | 'DENIED' | 'UNPROVABLE'
  derivationDigest: string
  outputDigest: string
  postStateRoot: string
  timestampMs: number
  anchorBatchN?: number
  anchorTxid?: string
  signerPub?: string
  signatureHex?: string
}

export interface AdjudicateResponse {
  verdict: 'PROVEN' | 'DENIED' | 'UNPROVABLE'
  queryAtom: string
  shard: string
  atAnchor: number
  derivedTier?: number
  partiallyRedacted?: boolean
  proof?: DerivationStep
  derivationDigest: string
  transition: AdjudicationTransition
  aboxRoot: string
  rulesRoot: string
  policyRoot?: string
  clearanceRoot: string
  policyProof?: Record<string, unknown>
  authzReceipt?: Record<string, unknown>
  causalityTrail?: string[]
  provenAssertions?: CanonicalAssertionInput[]
  compiledOutput?: CompiledOutput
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
  sellerHandle?: string
  publishedAt: number
  manifest: {
    format: string
    shard: string
    factCount: number
    ruleCount: number
    aboxRoot: string
    rulesRoot: string
    issuerHandle?: string
  }
}

export interface StoreOrderRecord {
  id: string
  listingId: string
  shard: string
  buyerPub?: string
  priceSats: number
  status: string
  escrowTxid?: string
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
  txid?: string
  updatedAt?: number
}

export interface VerifyResultPayload {
  ok: boolean
  verdict?: string
  adjudicationVerdict?: string
  queryAtom?: string
  attestationOnly?: boolean
  honestyNote?: string
  partiallyRedacted?: boolean
  reason?: string
  error?: string
  bundleHash?: string
  receiptHash?: string
  receiptToken?: string
  network?: string
  issuerPub?: string
  signerHandle?: string
  handleVerified?: boolean
  signatureVerified?: boolean
  truthNote?: string
  adjudication?: AdjudicationTransition
  compiledOutput?: CompiledOutput
  independentReplay?: {
    ok: boolean
    queryAtom: string
    verdict: string
    entailed: boolean
    proof?: DerivationStep
    derivationDigest: string
  }
  manifest?: {
    shard: string
    factCount: number
    ruleCount: number
    aboxRoot: string
    rulesRoot: string
    issuerHandle?: string
    issuerPub?: string
    createdAt?: number
  }
  shard?: string
  vertexCount?: number
  edgeCount?: number
  headMmrRoot?: string
  verification?: Record<string, unknown>
  trustReport?: Record<string, unknown>
  [key: string]: unknown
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

export const getLawBookContents = (shard: string) =>
  reqJSON<LawBookContents>(`/v1/lawbook/${encodeURIComponent(shard)}/contents`)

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

export const importLawBookZip = (shard: string, zipBase64: string, expectedIssuerPub?: string) =>
  reqJSON<LawBookImportResult>(`/v1/lawbook/${encodeURIComponent(shard)}/import`, {
    method: 'POST',
    body: JSON.stringify({ zipBase64, expectedIssuerPub: expectedIssuerPub || undefined })
  })

export const rotateLawBookEpoch = (shard: string) =>
  reqJSON<{ shard: string; epoch: number }>(`/v1/lawbook/${encodeURIComponent(shard)}/rotate-epoch`, {
    method: 'POST',
    body: '{}'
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

export const listAccessPasses = (shard?: string) =>
  reqJSON<{ count: number; passes: AccessPassRecord[] }>(
    shard ? `/v1/clearances?shard=${encodeURIComponent(shard)}` : '/v1/clearances'
  )

export const issueKeyRing = (req: {
  label?: string
  recipientHandle?: string
  expiresAtUnix?: number
  sealForRecipient?: boolean
  principalPubHex?: string
  grants: Array<{
    shard: string
    minEpoch: number
    maxEpoch: number
    allowedTiers: number[]
    allowedDomains: string[]
  }>
}) =>
  reqJSON<
    Record<string, unknown> & {
      passId?: string
      sealedEnvelopeHex?: string
      clearanceRoot?: string
      issuerPubHex?: string
      scope?: { principalPubHex?: string }
    }
  >(
    `/v1/clearances`,
    {
      method: 'POST',
      body: JSON.stringify(req)
    }
  )

export const revokeAccessPass = (payload: { shard: string; passId?: string; memberPubHex?: string; groupId?: string }) =>
  reqJSON<{ shard: string; newEpoch: number; revocationSmtRoot?: string; revoked?: boolean }>(
    `/v1/clearances/revoke-rotate`,
    {
      method: 'POST',
      body: JSON.stringify(payload)
    }
  )

export const resolveBfingerHandle = (handle: string) =>
  reqJSON<{ ok?: boolean; handle?: string; identityPub?: string; pubHex?: string; error?: string }>(
    `/v1/identity/bfinger/resolve?handle=${encodeURIComponent(handle)}`
  )

export const runAdjudicate = (payload: {
  shard: string
  queryAtom: string
  prohibitionQueryAtom?: string
  atAnchor?: number
  keyRing?: Record<string, unknown>
  simulatePassId?: string
  presentationPlan?: Record<string, unknown>
  delegations?: Array<Record<string, unknown>>
  maxDisclosedTier?: number
}) =>
  reqJSON<AdjudicateResponse>(`/v1/adjudicate`, {
    method: 'POST',
    body: JSON.stringify(payload)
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

export const listAutomatons = (shard?: string) =>
  reqJSON<{ count: number; automatons: AutomatonRecord[] }>(
    shard ? `/v1/automaton?shard=${encodeURIComponent(shard)}` : '/v1/automaton'
  )

export const deployAutomaton = (spec: {
  id: string
  shard: string
  initialState: string
  finalStates: string[]
  rules: Array<{ fromState: string; symbol: string; toState: string }>
  localOnly?: boolean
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

export const verifyAuditBundleHTTP = (bundle: Record<string, unknown>, zipBase64?: string) =>
  reqJSON<VerifyResultPayload>(`/v1/verify/bundle`, {
    method: 'POST',
    body: JSON.stringify({
      bundle,
      offlineStructural: true,
      allowUnanchored: true,
      zipBase64: zipBase64 || undefined
    })
  })

export const verifyReceiptTokenHTTP = (token: string) =>
  reqJSON<VerifyResultPayload>(`/v1/verify`, {
    method: 'POST',
    body: JSON.stringify({ receipt: token })
  })

export const verifyLawBookZipHTTP = (zipBase64: string, queryAtom?: string, expectedIssuerPub?: string) =>
  reqJSON<VerifyResultPayload>(`/v1/verify/lawbook`, {
    method: 'POST',
    body: JSON.stringify({
      zipBase64,
      queryAtom: queryAtom || undefined,
      expectedIssuerPub: expectedIssuerPub || undefined
    })
  })

export const verifyInstanceDAGHTTP = (dag: Record<string, unknown>) =>
  reqJSON<VerifyResultPayload>(`/v1/verify/instance`, {
    method: 'POST',
    body: JSON.stringify(dag)
  })

export const getStoreConfig = () =>
  reqJSON<{ enabled?: boolean; verdictPriceSats?: number }>(`/v1/store/config`)

export const listStoreCatalog = () =>
  reqJSON<{ count: number; listings: LawBookListing[] }>(`/v1/store/catalog`)

export const publishStoreLawBook = (shard: string, title: string, priceSats: number, description?: string) =>
  reqJSON<LawBookListing>(`/v1/store/publish`, {
    method: 'POST',
    body: JSON.stringify({ shard, title, priceSats, description: description || undefined })
  })

export const createStoreOrder = (listingId: string) =>
  reqJSON<StoreOrderRecord>(`/v1/store/orders`, {
    method: 'POST',
    body: JSON.stringify({ listingId })
  })

export const fundStoreOrder = (orderId: string) =>
  reqJSON<StoreOrderRecord>(`/v1/store/orders/${encodeURIComponent(orderId)}/fund`, {
    method: 'POST',
    body: '{}'
  })

export const completeStoreOrder = (orderId: string) =>
  reqJSON<{ order: StoreOrderRecord; verified: boolean; zipBase64: string }>(
    `/v1/store/orders/${encodeURIComponent(orderId)}/complete`,
    {
      method: 'POST',
      body: JSON.stringify({ orderId })
    }
  )
