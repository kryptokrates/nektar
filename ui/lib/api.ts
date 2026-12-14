type OperatorPrompter = (reason: string) => Promise<string | null>

let prompter: OperatorPrompter | null = null
let csrfInstalled = false

export function installCSRFHeaderInterceptor() {
  if (csrfInstalled || typeof window === 'undefined' || typeof window.fetch !== 'function') return
  csrfInstalled = true
  const desc = Object.getOwnPropertyDescriptor(window, 'fetch')
  if (desc && !desc.writable && !desc.set) return
  const origFetch = window.fetch.bind(window)
  try {
    window.fetch = (input: RequestInfo | URL, init?: RequestInit) => {
      const method = (init?.method ?? (input instanceof Request ? input.method : 'GET')).toUpperCase()
      if (method !== 'GET' && method !== 'HEAD' && method !== 'OPTIONS') {
        const headers = new Headers(init?.headers ?? (input instanceof Request ? input.headers : undefined))
        if (!headers.has('X-Nektar-CSRF')) {
          headers.set('X-Nektar-CSRF', '1')
        }
        init = { ...init, headers }
      }
      return origFetch(input, init)
    }
  } catch {
    // Host environment exposes a read-only or getter-only window.fetch; explicit X-Nektar-CSRF headers remain active.
  }
}

installCSRFHeaderInterceptor()

export function registerOperatorPrompter(fn: OperatorPrompter) {
  prompter = fn
}

function getStoredOperatorToken(): string | undefined {
  try {
    return sessionStorage.getItem('nektar-operator-token') ?? undefined
  } catch {
    return undefined
  }
}

function setStoredOperatorToken(tok: string) {
  try {
    sessionStorage.setItem('nektar-operator-token', tok)
  } catch {}
}

export interface AuthModeInfo {
  authRequired: boolean
  loopbackBrc100: boolean
  walletMode?: string
  network?: string
  desktopAvailable?: boolean
  desktopEndpoint?: string
  desktopNetwork?: string
}

let cachedAuthMode: AuthModeInfo | null = null
let inflightBrc100Unlock: Promise<{ ok: boolean; desktopRequired?: boolean; error?: string }> | null = null

export async function fetchAuthMode(): Promise<AuthModeInfo | null> {
  try {
    const r = await fetch('/v1/auth/mode')
    if (!r.ok) return null
    cachedAuthMode = (await r.json()) as AuthModeInfo
    return cachedAuthMode
  } catch {
    return null
  }
}

export async function unlockLoopbackBrc100(opts?: {
  provider?: string
  endpoint?: string
  auto?: boolean
}): Promise<{ ok: boolean; desktopRequired?: boolean; error?: string }> {
  try {
    const r = await fetch('/v1/auth/brc100', {
      method: 'POST',
      headers: { 'content-type': 'application/json', 'X-Nektar-CSRF': '1' },
      body: JSON.stringify(opts ?? { auto: true })
    })
    const j = (await r.json().catch(() => ({}))) as { ok?: boolean; desktopRequired?: boolean; error?: string }
    return { ok: r.ok && Boolean(j.ok), desktopRequired: j.desktopRequired, error: j.error }
  } catch (e) {
    return { ok: false, error: String(e) }
  }
}

// Single-flight BSV Desktop / loopback BRC-100 session refresh used by all UI API clients
// so stale cookies (e.g. after daemon restart) silently re-authenticate via BSV Desktop
// without ever nagging local users for an operator token.
export async function ensureLoopbackBrc100Session(): Promise<{ ok: boolean; desktopRequired?: boolean; error?: string }> {
  const mode = cachedAuthMode ?? (await fetchAuthMode())
  if (mode && !mode.loopbackBrc100) {
    return { ok: false }
  }
  if (!inflightBrc100Unlock) {
    inflightBrc100Unlock = unlockLoopbackBrc100({ auto: true }).finally(() => {
      inflightBrc100Unlock = null
    })
  }
  return inflightBrc100Unlock
}

export async function operatorFetch(
  method: string,
  url: string,
  payload?: Record<string, unknown>,
  reason = 'Operator authorization required'
): Promise<Response | null> {
  const exec = (tok?: string) =>
    fetch(url, {
      method,
      headers: {
        'X-Nektar-CSRF': '1',
        ...(payload !== undefined ? { 'content-type': 'application/json' } : {}),
        ...(tok ? { authorization: `Bearer ${tok}` } : {})
      },
      ...(payload !== undefined ? { body: JSON.stringify(payload) } : {})
    })

  let res = await exec(getStoredOperatorToken())
  if (res.status === 401 || res.status === 403) {
    const unlocked = await ensureLoopbackBrc100Session()
    if (unlocked.ok) {
      res = await exec(getStoredOperatorToken())
    }
  }
  if (res.status === 401 || res.status === 403) {
    const mode = cachedAuthMode ?? (await fetchAuthMode())
    // On loopback BSV Desktop deployments, never nag for an operator token.
    if (mode?.loopbackBrc100 || !prompter) return res
    const tok = await prompter(reason)
    if (!tok) return null
    setStoredOperatorToken(tok)
    res = await exec(tok)
  }
  return res
}

export async function operatorJSON<T = Record<string, unknown>>(
  method: string,
  url: string,
  payload?: Record<string, unknown>,
  reason = 'Operator authorization required'
): Promise<{ ok: boolean; status: number; data: T & { error?: string } } | null> {
  const res = await operatorFetch(method, url, payload, reason)
  if (!res) return null
  const data = (await res.json().catch(() => ({}))) as T & { error?: string }
  return { ok: res.ok, status: res.status, data }
}

export async function postJSON<T = Record<string, unknown>>(
  url: string,
  payload?: Record<string, unknown>
): Promise<{ ok: boolean; status: number; data: T & { error?: string } }> {
  const res = await fetch(url, {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'X-Nektar-CSRF': '1' },
    body: JSON.stringify(payload ?? {})
  })
  const data = (await res.json().catch(() => ({}))) as T & { error?: string }
  return { ok: res.ok, status: res.status, data }
}

export async function switchNetworkProfile(network: 'main' | 'test') {
  return operatorJSON<{
    ok: boolean
    network: string
    port: number
    url: string
    daemonLive: boolean
    badgeColor: string
  }>('POST', '/v1/network/switch', { network }, 'Switch active Nektar network profile')
}
