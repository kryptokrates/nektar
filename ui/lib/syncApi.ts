import { operatorJSON, postJSON } from './api'

interface SyncDeviceRecord {
  deviceId: string
  label: string
  pubHex: string
  addedAt: number
  revokedAt?: number
}

export interface SyncPeerStatus {
  deviceId: string
  label?: string
  pubHex: string
  connected: boolean
  path?: string
  remoteAddr?: string
  latencyMs?: number
  lastSeenAt?: number
  bytesSent?: number
  bytesRecv?: number
  envelopesSent?: number
  envelopesRecv?: number
}

interface SyncP2PStatus {
  enabled: boolean
  quicListenAddr?: string
  externalAddr?: string
  connectedDirect: number
  directBytesSent: number
  directBytesRecv: number
  directEnvelopesSent: number
  directEnvelopesRecv: number
  turnFallbacks?: number
  peers?: SyncPeerStatus[]
}

interface SyncConflictRecord {
  shard: string
  quarantineBranch?: string
  reason: string
  occurredAt: number
}

export interface SyncStatusPayload {
  paired: boolean
  running: boolean
  sseConnected: boolean
  activeHub?: string
  groupId?: string
  localDeviceId?: string
  localLabel?: string
  localPubHex?: string
  epoch?: number
  transport?: 'auto' | 'p2p' | 'ring' | string
  hubUrls?: string[]
  devices?: SyncDeviceRecord[]
  syncedShards?: number
  lastPushAt?: number
  lastPullAt?: number
  hubBytesSent?: number
  lastError?: string
  conflicts?: SyncConflictRecord[]
  p2p?: SyncP2PStatus
}

export function fmtSyncBytes(n: number): string {
  const v = Math.max(0, Number(n) || 0)
  if (v < 1024) return `${v} B`
  if (v < 1024 * 1024) return `${(v / 1024).toFixed(1)} KB`
  return `${(v / (1024 * 1024)).toFixed(2)} MB`
}

export async function fetchSyncStatus(): Promise<SyncStatusPayload | null> {
  const r = await fetch('/v1/sync/status', { headers: { Accept: 'application/json' } })
  if (!r.ok) return null
  const j = (await r.json()) as { status?: SyncStatusPayload }
  return j.status ?? null
}

export async function createSyncPairCode(label?: string): Promise<{ ok: boolean; token?: string; expiresAt?: number; error?: string }> {
  const body = label && label.trim() ? { label: label.trim() } : {}
  const r = await operatorJSON<{ ok?: boolean; token?: string; expiresAt?: number; error?: string }>(
    'POST',
    '/v1/sync/pair',
    body,
    'Create device pairing code'
  )
  if (!r) return { ok: false, error: 'Cancelled' }
  return { ok: r.ok && r.data.ok !== false, token: r.data.token, expiresAt: r.data.expiresAt, error: r.data.error }
}

export async function joinSyncGroup(token: string, label?: string): Promise<{ ok: boolean; appliedShards?: string[]; error?: string }> {
  const body: Record<string, string> = { token: token.trim() }
  if (label && label.trim()) body.label = label.trim()
  const r = await operatorJSON<{ ok?: boolean; result?: { appliedShards?: string[] }; error?: string }>(
    'POST',
    '/v1/sync/join',
    body,
    'Pair this device'
  )
  if (!r) return { ok: false, error: 'Cancelled' }
  return { ok: r.ok && r.data.ok !== false, appliedShards: r.data.result?.appliedShards, error: r.data.error }
}

export async function triggerSyncNow(): Promise<{ ok: boolean; pushed?: number; pulled?: number; error?: string }> {
  const r = await postJSON<{ ok?: boolean; result?: { pushedShards?: number; pulledFrames?: number }; error?: string }>(
    '/v1/sync/now',
    {}
  )
  return {
    ok: r.ok && r.data.ok !== false,
    pushed: r.data.result?.pushedShards ?? 0,
    pulled: r.data.result?.pulledFrames ?? 0,
    error: r.data.error
  }
}

export async function updateSyncTransport(transport: 'auto' | 'p2p' | 'ring'): Promise<{ ok: boolean; error?: string }> {
  const r = await operatorJSON<{ ok?: boolean; error?: string }>(
    'POST',
    '/v1/sync/config',
    { transport },
    'Update sync transport mode'
  )
  if (!r) return { ok: false, error: 'Cancelled' }
  return { ok: r.ok && r.data.ok !== false, error: r.data.error }
}

export async function revokeSyncDevice(target: string): Promise<{ ok: boolean; newEpoch?: number; error?: string }> {
  const r = await operatorJSON<{ ok?: boolean; rotation?: { newEpoch?: number }; error?: string }>(
    'POST',
    '/v1/sync/revoke',
    { target },
    'Revoke paired device'
  )
  if (!r) return { ok: false, error: 'Cancelled' }
  return { ok: r.ok && r.data.ok !== false, newEpoch: r.data.rotation?.newEpoch, error: r.data.error }
}
