export type Brc100Provider = 'BSV Desktop' | 'Metanet Desktop' | 'Embedded BRC-100' | null

export interface Brc100WalletState {
  custodyMode: 'brc100-readonly' | 'embedded' | string
  connected: boolean
  provider: Brc100Provider
  endpoint: string
  identityPubKey: string | null
  walletNetwork: 'testnet' | 'main' | null
  networkMatched: boolean
  readOnlySats: number
  confirmedSats: number
  lastConnectedAt?: number | null
  bfingerHandle?: string | null
  bfingerDomain?: string | null
  identityPinned?: boolean
  pinnedIdentityPub?: string | null
  identityMismatch?: boolean
  identityMismatchReason?: string
}

export interface Brc100GateCheck {
  allowed: boolean
  code?: 'BRC100_DISCONNECTED' | 'BRC100_NETWORK_MISMATCH' | 'BRC100_IDENTITY_MISMATCH'
  reason?: string
}

function normalizeNet(net: string | null | undefined): 'testnet' | 'main' | null {
  if (!net) return null
  const low = net.trim().toLowerCase()
  if (low === 'main' || low === 'mainnet') return 'main'
  if (low === 'test' || low === 'testnet' || low === 'memory' || low === 'regtest') return 'testnet'
  return null
}

export function canSignWithBrc100(
  brc100:
    | Pick<Brc100WalletState, 'connected' | 'walletNetwork' | 'networkMatched' | 'identityMismatch' | 'identityMismatchReason'>
    | null
    | undefined,
  activeNetwork?: string
): Brc100GateCheck {
  if (!brc100 || !brc100.connected) {
    return {
      allowed: false,
      code: 'BRC100_DISCONNECTED',
      reason: 'BRC-100 Wallet required to sign. Connect to approve transactions.'
    }
  }
  if (brc100.identityMismatch) {
    return {
      allowed: false,
      code: 'BRC100_IDENTITY_MISMATCH',
      reason:
        brc100.identityMismatchReason ||
        'BSV Desktop identity key does not match this workspace. Switch profile to sign.'
    }
  }
  const activeNorm = normalizeNet(activeNetwork)
  const walletNorm = normalizeNet(brc100.walletNetwork)
  const matched = activeNorm && walletNorm ? activeNorm === walletNorm : Boolean(brc100.networkMatched)
  if (!matched) {
    return {
      allowed: false,
      code: 'BRC100_NETWORK_MISMATCH',
      reason: `BRC-100 network mismatch (wallet: ${walletNorm ?? 'unknown'}, node: ${activeNorm ?? 'unknown'}). Switch wallet network to sign.`
    }
  }
  return { allowed: true }
}
