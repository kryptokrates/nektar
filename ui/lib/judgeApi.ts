import { ensureLoopbackBrc100Session } from './api'
import {
  ApiFailureError,
  classifyApiFailure,
  type FailurePresentation
} from './failurePresentation'

interface LawBookStateSummary {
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

export interface RuleConditionExplanation {
  kind: 'fact' | 'comparison' | 'negation' | 'recursive' | 'aggregation' | string
  summary: string
  raw: string
}

export interface RuleExplanation {
  rawClause: string
  clauseSha256: string
  kind: 'prohibition' | 'permission' | 'helper' | string
  headPredicate: string
  headSummary: string
  plainSentence: string
  conditions: RuleConditionExplanation[]
  missingDataBehavior: string
  recursive?: boolean
  usesNegation?: boolean
  language: string
}

export interface PackParamSpec {
  key: string
  label: string
  kind: 'string' | 'integer' | 'enum'
  default: string
  min?: number
  max?: number
  options?: string[]
  description?: string
}

export interface PackSelfTestOutcome {
  label: string
  queryAtom: string
  expected: 'PROVEN' | 'DENIED' | 'UNPROVABLE'
  actual: 'PROVEN' | 'DENIED' | 'UNPROVABLE'
  passed: boolean
  receiptToken?: string
  verifyUrl?: string
  error?: string
}

interface LawBookRuleItem {
  seq: number
  tier: number
  domain: string
  epoch: number
  hdp: string
  clauses: string[]
  explained?: RuleExplanation[]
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

interface LawBookAnchorItem {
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
  explainedPolicyRules?: RuleExplanation[]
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

interface CompiledSpan {
  kind: 'verified_fact' | 'transition'
  text: string
  assertionId?: string
  assertionHash?: string
  evidenceRef?: string
  templateId?: string
  templateHash?: string
}

interface CompiledOutput {
  mode: 'slot_compiled' | 'deterministic_fallback'
  fallbackReason?: string
  spans: CompiledSpan[]
  renderedText: string
  templateRegistryRoot: string
  outputDigest: string
}

interface DerivationNode {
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
  receiptAnchored?: boolean
  citationsVerified?: number
  truthNote?: string
  receipt?: {
    answer?: string
    issuerPub?: string
    timestamp?: number
    checkResult?: string
    groundingTier?: string
    fragmentRefs?: Array<{ shard: string; seq: number }>
  }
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
  const exec = () =>
    fetch(url, {
      ...init,
      headers: {
        'content-type': 'application/json',
        'X-Nektar-CSRF': '1',
        ...(init?.headers ?? {})
      }
    })
  let r = await exec()
  if (r.status === 401 || r.status === 403) {
    const unlocked = await ensureLoopbackBrc100Session()
    if (unlocked.ok) {
      r = await exec()
    }
  }
  const data = (await r.json().catch(() => ({}))) as {
    error?: string
    code?: string
    failure?: FailurePresentation
  } & T
  if (!r.ok) {
    const failure = classifyApiFailure(data, r.status)
    throw new ApiFailureError(r.status, data.code || failure.code, data.error || failure.title, failure)
  }
  return data
}

export interface HeldReservation {
  seq: number
  debit: number
  reservedCoins?: string[]
  createdAtMs: number
  settled: boolean
  uncertain?: boolean
  txid?: string
  destAddress?: string
  changeVout?: number
  changeSats?: number
}

export interface AllowanceSnapshot {
  accountId: number
  originToken: string
  policyDigestHex: string
  issuedAt: number
  nonce: string
  perTxCap: number
  maxFee: number
  expiryEpoch: number
  escalateOverPerTx: boolean
  escalateOffAllowlist: boolean
  spentTotal: number
  totalBudget: number
  periodSpent: number
  periodCap: number
  rateCount: number
  rateLimit: number
  frozen: boolean
  freezeReason?: string
  activeReservations?: HeldReservation[]
  staleReservations?: HeldReservation[]
  uncertainReservations?: HeldReservation[]
}

interface PendingAutomatonStep {
  automatonId: string
  symbol: string
  spendTxid: string
  lastError: string
  failedAt: number
  attempts: number
}

export interface SpendVaultRecord {
  id: string
  shard: string
  agentPubHex: string
  judgePubHex: string
  lockingScriptHex: string
  predicate: string
  prohibitionPredicate: string
  maxFeeSats?: number
  automatonId?: string
  balanceSats: number
  txid?: string
  vout: number
  spent: boolean
  spendCount: number
  pendingAutomatonSteps?: PendingAutomatonStep[]
  spendPolicyAccountId?: number
  spendPolicyDigestHex?: string
  spendPolicyEnvelope?: {
    payload?: {
      per_tx_cap: number
      period_cap: number
      period_window_s: number
      total_budget: number
      max_fee: number
      rate_limit: number
      rate_window_s: number
      cb_burst_per_s: number
      escalate_over_per_tx: boolean
      escalate_off_allowlist: boolean
      dest_allowlist: string[]
      purpose: string
      issued_at: number
      nonce: string
    }
  }
  updatedAt: number
}

export interface PolicyChangeSummary {
  addedDestinations?: string[]
  removedDestinations?: string[]
  widenedBounds?: string[]
}

export interface SignAndAttachPolicyResult {
  dryRun: boolean
  diff?: PolicyChangeSummary
  vault?: SpendVaultRecord
  allowance?: AllowanceSnapshot
}

export interface EscalationRecord {
  id: string
  kind: 'vault_cosign' | 'autonomous_action' | string
  status:
    | 'pending'
    | 'deciding'
    | 'approved_executed'
    | 'approved_rejected_on_reentry'
    | 'denied'
    | 'uncertain'
    | 'expired'
    | string
  vaultId?: string
  accountId: number
  originToken: string
  shard?: string
  escalationKind: 'over_per_tx' | 'off_allowlist' | 'over_per_tx_and_off_allowlist' | string
  escalationReason: string
  amountSats: number
  feeSats: number
  destSummary: string
  policyDigestHex: string
  requestSha256: string
  resultTxid?: string
  resultError?: string
  operatorNote?: string
  createdAt: number
  expiresAt: number
  decidedAt?: number
}

export interface EscalationDecisionResult {
  status: string
  escalation: EscalationRecord
  vaultResult?: {
    vaultId: string
    txid?: string
    remainingSats: number
    policySpentTotal?: number
  }
  autonomousResult?: {
    txid?: string
    spentTotal: number
  }
  failure?: FailurePresentation
}

export interface VaultReconcileResult {
  vaultId: string
  seq: number
  txid?: string
  outcome: 'confirmed_on_chain' | 'not_found_rolled_back' | 'still_uncertain' | 'already_reconciled' | string
  chainStatus?: string
  manual?: boolean
  vault?: SpendVaultRecord
  allowance?: AllowanceSnapshot
  failure?: FailurePresentation
}

interface CapabilityManifestEntry {
  id: string
  product: string
  surface: string
  method: string
  tier: string
  allow: boolean | null
  description: string
  grounded_in: string
}

export interface CapabilityManifestDoc {
  schema: string
  manifest_version: string
  note: string
  fingerprint: string
  capabilities: CapabilityManifestEntry[]
}

export const getLawBookContents = (shard: string) =>
  reqJSON<LawBookContents>(`/v1/lawbook/${encodeURIComponent(shard)}/contents`)

export const assertLawBookFacts = (
  shard: string,
  payload: {
    tier: number
    domain?: string
    atoms?: string[]
    assertions?: CanonicalAssertionInput[]
    ilangSource?: string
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
  payload: { tier: number; domain?: string; rules?: string[]; ilangSource?: string; anchor?: boolean }
) =>
  reqJSON<Record<string, unknown>>(`/v1/lawbook/${encodeURIComponent(shard)}/rules`, {
    method: 'POST',
    body: JSON.stringify(payload)
  })

export const commitPolicyDAG = (
  name: string,
  rules: string[],
  opts?: { merge?: boolean; removeRules?: string[]; ilangSource?: string }
) =>
  reqJSON<{ ok: boolean; policyRoot: string; ruleCount: number; rules?: string[] }>(`/v1/policies/dag`, {
    method: 'POST',
    body: JSON.stringify({
      name,
      rules,
      ilangSource: opts?.ilangSource,
      merge: opts?.merge,
      removeRules: opts?.removeRules
    })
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
  contextAttrs?: Record<string, string>
  ilangJudgeBlock?: string
  ilangVectorBps?: Record<string, number>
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
    body: JSON.stringify({ token })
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

// Gate 2 Spend Vaults, BRC-181 Policies, Attended Escalations & BRC-179 Manifests
export const listSpendVaults = (shard?: string) =>
  reqJSON<{ count: number; vaults: SpendVaultRecord[] }>(
    shard ? `/v1/vaults?shard=${encodeURIComponent(shard)}` : '/v1/vaults'
  )

export const createSpendVault = (payload: {
  id: string
  shard: string
  agentPubHex: string
  depositSats: number
  maxFeeSats?: number
  automatonId?: string
}) =>
  reqJSON<SpendVaultRecord>('/v1/vaults', {
    method: 'POST',
    body: JSON.stringify(payload)
  })

export const getVaultPolicyStatus = (vaultId: string) =>
  reqJSON<AllowanceSnapshot>(`/v1/vaults/${encodeURIComponent(vaultId)}/policy`)

export const signAndAttachVaultPolicy = (
  vaultId: string,
  payload: {
    accountId?: number
    perTxCap: number
    periodCap: number
    periodWindowS?: number
    totalBudget: number
    maxFee: number
    rateLimit?: number
    rateWindowS?: number
    cbBurstPerS?: number
    escalateOverPerTx?: boolean
    escalateOffAllowlist?: boolean
    allowDestinations: string[]
    purpose?: string
    dryRun?: boolean
  }
) =>
  reqJSON<SignAndAttachPolicyResult>(`/v1/vaults/${encodeURIComponent(vaultId)}/policy/sign-attach`, {
    method: 'POST',
    body: JSON.stringify(payload)
  })

export const freezeVaultPolicy = (vaultId: string, reason = 'Operator emergency freeze') =>
  reqJSON<AllowanceSnapshot>(`/v1/vaults/${encodeURIComponent(vaultId)}/freeze`, {
    method: 'POST',
    body: JSON.stringify({ reason })
  })

export const unfreezeVaultPolicy = (vaultId: string) =>
  reqJSON<AllowanceSnapshot>(`/v1/vaults/${encodeURIComponent(vaultId)}/unfreeze`, {
    method: 'POST',
    body: '{}'
  })

export const reconcileVaultReservation = (vaultId: string, seq: number, manualConfirm?: boolean) =>
  reqJSON<VaultReconcileResult>(
    `/v1/vaults/${encodeURIComponent(vaultId)}/reconcile/${seq}`,
    {
      method: 'POST',
      body: JSON.stringify(manualConfirm === undefined ? {} : { manualConfirm })
    }
  )

export const retryVaultAutomaton = (vaultId: string) =>
  reqJSON<{ ok: boolean; stepTxids?: string[]; vault?: SpendVaultRecord }>(
    `/v1/vaults/${encodeURIComponent(vaultId)}/retry-automaton`,
    {
      method: 'POST',
      body: '{}'
    }
  )

export const listEscalations = (opts?: { status?: string; vaultId?: string; limit?: number }) => {
  const qs = new URLSearchParams()
  if (opts?.status !== undefined) qs.set('status', opts.status)
  if (opts?.vaultId) qs.set('vaultId', opts.vaultId)
  if (opts?.limit) qs.set('limit', String(opts.limit))
  const suffix = qs.toString() ? `?${qs.toString()}` : ''
  return reqJSON<{ count: number; escalations: EscalationRecord[] }>(`/v1/escalations${suffix}`)
}

export const decideEscalation = (id: string, approve: boolean, note?: string) =>
  reqJSON<EscalationDecisionResult>(`/v1/escalations/${encodeURIComponent(id)}/decide`, {
    method: 'POST',
    body: JSON.stringify({ approve, note: note || undefined })
  })

export const getCapabilityManifest = () =>
  reqJSON<CapabilityManifestDoc>('/v1/capabilities/manifest')

interface ILangCompiledUnit {
  sourceSha256: string
  assertions?: CanonicalAssertionInput[]
  groundAtomsL0?: string[]
  groundAtomsTiered?: string[]
  lawBookRulesL0?: string[]
  lawBookRulesTier?: string[]
  policyDagRules?: string[]
  warnings?: string[]
  blockCount: number
}

interface ILangFV5Verdict {
  mode: string
  step: string
  decidingDim?: string
  reason: string
  actionScoreBps: number
  restrictive: boolean
  tightenClass: string
}

export interface ILangCompileResponse {
  ok: boolean
  compiled?: ILangCompiledUnit
  allGroundAtoms?: string[]
  allLawBookRules?: string[]
  fv5Verdict?: ILangFV5Verdict
  fv5Forged?: boolean
  contextAttrs?: Record<string, string>
}

export interface ILangPackSpec {
  id: string
  label: string
  region: string
  jurisdiction?: string
  summary: string
  requireSettledSpv: boolean
  minKeyEpoch: number
  requireQuorum: boolean
  maxExternalClearance: number
  ilangSource: string
  sourceSha256: string
  policyDagRules: string[]
  lawBookRulesL0?: string[]
  parameters?: PackParamSpec[]
  explainedRules?: RuleExplanation[]
  installed?: boolean
  source?: 'hub' | 'builtin-verified'
  hubUrl?: string
  publisherPubHex?: string
  zipSha256?: string
  priceSats?: number
  defaultParams?: Record<string, string>
  publishedAt?: number
}

export interface ApplyPackResponse {
  ok: boolean
  shard?: string
  pack: ILangPackSpec
  resolvedParams?: Record<string, string>
  policyRoot: string
  ruleCount: number
  rules: string[]
  explainedRules?: RuleExplanation[]
  selfTests?: PackSelfTestOutcome[]
  allTestsPassed?: boolean
}

export const explainRules = (rules: string[], lang: 'en' | 'de' = 'en') =>
  reqJSON<{ ok: boolean; count: number; explanations: RuleExplanation[] }>('/v1/rules/explain', {
    method: 'POST',
    body: JSON.stringify({ rules, lang })
  })

export const compileILang = (payload: {
  shard?: string
  tier?: number
  ilangSource: string
  judgeBlock?: string
  vectorBps?: Record<string, number>
}) =>
  reqJSON<ILangCompileResponse>('/v1/ilang/compile', {
    method: 'POST',
    body: JSON.stringify(payload)
  })

export const listILangPacks = (opts?: { includeHub?: boolean; lang?: 'en' | 'de' }) => {
  const qs = new URLSearchParams()
  if (opts?.includeHub) qs.set('includeHub', 'true')
  if (opts?.lang) qs.set('lang', opts.lang)
  const suffix = qs.toString() ? `?${qs.toString()}` : ''
  return reqJSON<{ ok: boolean; policyRoot: string; hubs?: string[]; packs: ILangPackSpec[] }>(
    `/v1/ilang/packs${suffix}`
  )
}

export const applyILangPack = (packId: string, shard?: string) =>
  reqJSON<ApplyPackResponse>(`/v1/ilang/packs/${encodeURIComponent(packId)}/apply`, {
    method: 'POST',
    body: JSON.stringify(shard ? { shard } : {})
  })

export const applyParameterizedPack = (
  packId: string,
  payload: {
    shard?: string
    params?: Record<string, string>
    lang?: 'en' | 'de'
    seedStarterRules?: boolean
    runSelfTests?: boolean
  }
) =>
  reqJSON<ApplyPackResponse>(`/v1/ilang/packs/${encodeURIComponent(packId)}/apply`, {
    method: 'POST',
    body: JSON.stringify(payload)
  })

export const publishDefaultPackToHub = (
  packId: string,
  payload?: { hubUrl?: string; params?: Record<string, string> }
) =>
  reqJSON<{ ok: boolean; published: { hubUrl: string; zipBytes: number; verified: boolean; selfTestsPassed: number } }>(
    `/v1/ilang/packs/${encodeURIComponent(packId)}/publish-hub`,
    {
      method: 'POST',
      body: JSON.stringify(payload ?? {})
    }
  )

export const installPackFromHub = (hubUrl: string, packId: string, shard?: string) =>
  reqJSON<{ ok: boolean; imported: LawBookImportResult }>('/v1/ilang/packs/install-hub', {
    method: 'POST',
    body: JSON.stringify({ hubUrl, packId, shard: shard || undefined })
  })

export interface HubQueryCapability {
  predicate: string
  arity: number
  argNames?: string[]
  kind: 'permission' | 'prohibition' | 'helper' | string
  tier: number
  plainSummary: string
}

export interface HubExpectedVerdictSpec {
  label: string
  queryAtom: string
  prohibitionQueryAtom?: string
  expectedVerdict: 'PROVEN' | 'DENIED' | 'UNPROVABLE'
  note?: string
}

export interface HubRulebookServiceOffer {
  schema: string
  id: string
  title: string
  summary: string
  category?: string
  shard: string
  adjudicateUrl: string
  providerPubHex: string
  providerHandle?: string
  payeePubHex: string
  brc179Fingerprint?: string
  maxPublicTier: number
  verdictPriceSats: number
  paymentProtocol: string
  rulesRoot: string
  policyRoot?: string
  aboxMode: 'pinned' | 'anchored_tip' | string
  aboxRoot?: string
  version: number
  status: string
  supportedVerdicts: string[]
  queryCapabilities: HubQueryCapability[]
  prohibitionPredicates?: string[]
  expectedOutcomes?: HubExpectedVerdictSpec[]
  honestyBoundary: string
  issuedAt: number
  expiresAt: number
  manifestHash: string
  manifestSigHex: string
}

export interface HubDiscoveredOffer {
  hubUrl: string
  offer: HubRulebookServiceOffer
}

export interface QueryPaidHubOfferResult {
  offerId: string
  hubUrl: string
  providerPubHex: string
  shard: string
  queryAtom: string
  verdict: 'PROVEN' | 'DENIED' | 'UNPROVABLE'
  receiptToken?: string
  verifyUrl?: string
  paidSats: number
  idempotentReplay?: boolean
  verifiedOffline: boolean
  rulesRootMatched: boolean
  aboxMode: string
}

export const discoverHubOffers = (hubUrl?: string) =>
  reqJSON<{ ok: boolean; hubs: string[]; count: number; offers: HubDiscoveredOffer[] }>(
    hubUrl ? `/v1/offers/discover?hubUrl=${encodeURIComponent(hubUrl)}` : '/v1/offers/discover'
  )

export const publishHubServiceOffer = (payload: {
  hubUrl?: string
  offerId?: string
  shard: string
  title: string
  summary: string
  adjudicateUrl?: string
  maxPublicTier?: number
  verdictPriceSats: number
  aboxMode?: 'pinned' | 'anchored_tip'
}) =>
  reqJSON<{ ok: boolean; offer: HubRulebookServiceOffer }>('/v1/offers/publish', {
    method: 'POST',
    body: JSON.stringify(payload)
  })

export const queryPaidHubOffer = (payload: {
  hubUrl: string
  offerId: string
  queryAtom: string
  prohibitionQueryAtom?: string
  maxPriceSats: number
}) =>
  reqJSON<{ ok: boolean; result: QueryPaidHubOfferResult }>('/v1/offers/query', {
    method: 'POST',
    body: JSON.stringify(payload)
  })
