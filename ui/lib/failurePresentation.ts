export const BRC326_SCHEMA = 'brc-326/failure/v1' as const

type FailureClass =
  | 'insufficient-funds'
  | 'locked'
  | 'permission-denied'
  | 'policy-blocked'
  | 'unreachable'
  | 'invalid-request'
  | 'uncertain-delivery'
  | 'unavailable'

type FailureFault = 'none' | 'user' | 'application' | 'wallet' | 'network'
type FailureRetry = 'safe' | 'unsafe' | 'check-first'

export interface FailurePresentation {
  schema: string
  class: FailureClass
  fault: FailureFault
  retry: FailureRetry
  code: string
  source?: string
  title: string
  guidance: string
  txid?: string
  vaultId?: string
  balanceSats?: number
  reservationSeq?: number
  escalationId?: string
  rawError?: string
}

export class ApiFailureError extends Error {
  readonly status: number
  readonly code: string
  readonly failure: FailurePresentation

  constructor(status: number, code: string, message: string, failure: FailurePresentation) {
    super(message || failure.title)
    this.name = 'ApiFailureError'
    this.status = status
    this.code = code
    this.failure = failure
  }
}

function isFailurePresentation(v: unknown): v is FailurePresentation {
  if (!v || typeof v !== 'object') return false
  const obj = v as Record<string, unknown>
  return (
    obj.schema === BRC326_SCHEMA &&
    typeof obj.class === 'string' &&
    typeof obj.fault === 'string' &&
    typeof obj.retry === 'string' &&
    typeof obj.title === 'string'
  )
}

/**
 * Per BRC-326, applications MUST NOT offer a blind Retry control for `uncertain-delivery`
 * (`retry: check-first`), `policy-blocked`, `permission-denied`, `invalid-request`, or `insufficient-funds`.
 */
export function allowsBlindRetry(failure: FailurePresentation): boolean {
  return failure.retry === 'safe'
}

export function humanSourceBadge(failure: FailurePresentation): string {
  switch (failure.class) {
    case 'uncertain-delivery':
      return 'Outcome Unknown'
    case 'permission-denied':
      if (failure.source === 'bsv-desktop' || failure.code === 'ERR_WALLET_USER_DECLINED') {
        return 'Declined in BSV Desktop'
      }
      return 'Declined by Operator'
    case 'policy-blocked':
      if (failure.source === 'brc179-manifest' || failure.code === 'ERR_CAPABILITY_DENIED') {
        return 'Blocked by Capability Manifest'
      }
      if (failure.source === 'brc181-spend-policy' || failure.code === 'ERR_BRC181_POLICY_REJECTED') {
        return 'Blocked by Spend Policy'
      }
      if (failure.source === 'mangle-rulebook' || failure.code === 'ERR_SPEND_NOT_PROVEN') {
        return 'Blocked by Rulebook'
      }
      return 'Blocked by Policy'
    case 'insufficient-funds':
      return 'Low Balance'
    case 'locked':
      return 'Sign-In Required'
    case 'invalid-request':
      return 'Invalid Request'
    case 'unreachable':
      return 'Connection Issue'
    case 'unavailable':
      return 'Temporarily Unavailable'
  }
}

export function classifyApiFailure(input: unknown, fallbackStatus = 0): FailurePresentation {
  if (input instanceof ApiFailureError) {
    return input.failure
  }
  if (isFailurePresentation(input)) {
    return input
  }

  let code = ''
  let rawError = ''
  let txid: string | undefined
  let vaultId: string | undefined
  let balanceSats: number | undefined
  let reservationSeq: number | undefined

  if (input && typeof input === 'object') {
    const obj = input as Record<string, unknown>
    if (isFailurePresentation(obj.failure)) {
      return {
        ...obj.failure,
        rawError: typeof obj.error === 'string' ? obj.error : obj.failure.rawError
      }
    }
    if (typeof obj.code === 'string') code = obj.code
    if (typeof obj.error === 'string') rawError = obj.error
    else if (input instanceof Error) rawError = input.message
    if (typeof obj.txid === 'string' && obj.txid) txid = obj.txid
    if (typeof obj.vaultId === 'string' && obj.vaultId) vaultId = obj.vaultId
    if (typeof obj.vaultBalanceSats === 'number') balanceSats = obj.vaultBalanceSats
    if (typeof obj.reservationSeq === 'number') reservationSeq = obj.reservationSeq
  } else if (typeof input === 'string') {
    rawError = input
  }

  const low = `${code} ${rawError}`.toLowerCase()

  if (code === 'ERR_BROADCAST_UNCERTAIN' || low.includes('err_broadcast_uncertain') || low.includes('broadcast outcome uncertain')) {
    return {
      schema: BRC326_SCHEMA,
      class: 'uncertain-delivery',
      fault: 'none',
      retry: 'check-first',
      code: code || 'ERR_BROADCAST_UNCERTAIN',
      source: 'bsv-broadcast',
      title: 'Outcome Unknown — Check Transaction Before Retrying',
      guidance:
        'The transaction was signed and submitted, but delivery could not be confirmed. Check the transaction ID and vault balance before retrying to avoid a duplicate spend.',
      txid,
      vaultId,
      balanceSats,
      reservationSeq,
      rawError
    }
  }

  if (code === 'ERR_OPERATOR_DECLINED' || low.includes('operator declined')) {
    return {
      schema: BRC326_SCHEMA,
      class: 'permission-denied',
      fault: 'user',
      retry: 'unsafe',
      code: code || 'ERR_OPERATOR_DECLINED',
      source: 'operator-decision',
      title: 'Declined by Operator',
      guidance: 'An operator explicitly declined this request. It will not retry automatically.',
      vaultId,
      rawError
    }
  }

  if (code === 'ERR_CAPABILITY_DENIED' || low.includes('capability denied')) {
    return {
      schema: BRC326_SCHEMA,
      class: 'policy-blocked',
      fault: 'none',
      retry: 'unsafe',
      code: 'ERR_CAPABILITY_DENIED',
      source: 'brc179-manifest',
      title: 'Blocked by Capability Manifest',
      guidance: 'This action is turned off in this node’s pinned exposure profile. You were not asked to approve it.',
      rawError
    }
  }

  if (
    code === 'ERR_BRC181_POLICY_REJECTED' ||
    code === 'ERR_ESCALATION_POLICY_CHANGED' ||
    code === 'ERR_VAULT_EXCESSIVE_FEE' ||
    low.includes('err_brc181_policy_rejected') ||
    low.includes('circuit breaker') ||
    low.includes('over period cap') ||
    low.includes('over per-tx cap') ||
    low.includes('rate limit exceeded') ||
    low.includes('frozen:')
  ) {
    return {
      schema: BRC326_SCHEMA,
      class: 'policy-blocked',
      fault: 'none',
      retry: 'unsafe',
      code: code || 'ERR_BRC181_POLICY_REJECTED',
      source: 'brc181-spend-policy',
      title: 'Blocked by Spend Policy',
      guidance: 'Stopped automatically by the standing spend policy — no human approval prompt was shown.',
      vaultId,
      rawError
    }
  }

  if (code === 'ERR_SPEND_NOT_PROVEN' || code === 'ERR_CREDENTIAL_REVOKED' || low.includes('err_spend_not_proven')) {
    return {
      schema: BRC326_SCHEMA,
      class: 'policy-blocked',
      fault: 'none',
      retry: 'unsafe',
      code: code || 'ERR_SPEND_NOT_PROVEN',
      source: 'mangle-rulebook',
      title: 'Blocked by Rulebook',
      guidance: 'Stopped automatically by your Rulebook rules without signing.',
      vaultId,
      rawError
    }
  }

  if (code === 'ERR_VAULT_ALREADY_SPENT' || low.includes('insufficient funds') || low.includes('exceeds vault balance')) {
    return {
      schema: BRC326_SCHEMA,
      class: 'insufficient-funds',
      fault: 'none',
      retry: 'check-first',
      code: code || 'ERR_INSUFFICIENT_FUNDS',
      source: 'vault-balance',
      title: 'Insufficient Spendable Balance',
      guidance: 'Check the current balance or fund the vault before attempting another spend.',
      vaultId,
      balanceSats,
      rawError
    }
  }

  if (fallbackStatus === 401 || code === 'ERR_AUTH_REQUIRED' || code === 'ERR_AGENT_TOKEN_INVALID') {
    return {
      schema: BRC326_SCHEMA,
      class: 'locked',
      fault: 'none',
      retry: 'safe',
      code: code || 'ERR_AUTH_REQUIRED',
      source: 'auth',
      title: 'Sign-In Required',
      guidance: 'Unlock your session or reconnect your wallet to continue.',
      rawError
    }
  }

  if (low.includes('failed to fetch') || low.includes('networkerror') || low.includes('econnrefused')) {
    return {
      schema: BRC326_SCHEMA,
      class: 'unreachable',
      fault: 'network',
      retry: 'safe',
      code: code || 'ERR_UNREACHABLE',
      source: 'network',
      title: 'Cannot Reach Local Node',
      guidance: 'Check that your Nektar daemon is running and try again.',
      rawError
    }
  }

  if (fallbackStatus === 503 || fallbackStatus === 502) {
    return {
      schema: BRC326_SCHEMA,
      class: 'unavailable',
      fault: 'wallet',
      retry: 'safe',
      code: code || `HTTP_${fallbackStatus}`,
      source: 'wallet',
      title: 'Service Temporarily Unavailable',
      guidance: 'The wallet or node service is temporarily busy. Wait a moment and check again.',
      rawError
    }
  }

  return {
    schema: BRC326_SCHEMA,
    class: 'invalid-request',
    fault: 'application',
    retry: 'unsafe',
    code: code || (fallbackStatus ? `HTTP_${fallbackStatus}` : 'ERR_INVALID_REQUEST'),
    source: 'request-validation',
    title: 'Request Could Not Be Completed',
    guidance: 'Verify the input details or expand Technical details below for exact diagnostics.',
    vaultId,
    rawError
  }
}
