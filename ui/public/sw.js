// nektar PWA Service Worker — caches immutable dashboard shell & verifier assets
// while bypassing all live daemon API, SSE, MCP, and auth endpoints.
const CACHE_NAME = 'nektar-shell-v0.6.0'
const PRECACHE_URLS = [
  '/manifest.webmanifest',
  '/logo.svg',
  '/icon-192.png',
  '/favicon.ico'
]

function isBypassPath(pathname) {
  return (
    pathname === '/sw.js' ||
    pathname === '/state' ||
    pathname === '/events' ||
    pathname === '/pair' ||
    pathname === '/verify' ||
    pathname === '/mcp' ||
    pathname === '/metrics' ||
    pathname === '/healthz' ||
    pathname === '/readyz' ||
    pathname.startsWith('/v1/') ||
    pathname.startsWith('/mcp/') ||
    pathname.startsWith('/.well-known/') ||
    pathname.startsWith('/chirp/')
  )
}

function isCacheableStaticAsset(pathname) {
  return (
    pathname.startsWith('/assets/') ||
    /\.(?:wasm|br|svg|png|ico|webmanifest)$/.test(pathname) ||
    pathname.endsWith('/wasm_exec.js')
  )
}

self.addEventListener('install', (event) => {
  self.skipWaiting()
  event.waitUntil(
    caches.open(CACHE_NAME).then(async (cache) => {
      await Promise.all(
        PRECACHE_URLS.map(async (u) => {
          try {
            const res = await fetch(u, { credentials: 'same-origin' })
            if (res.ok) {
              await cache.put(u, res)
            }
          } catch {}
        })
      )
    })
  )
})

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) =>
        Promise.all(
          keys
            .filter((k) => k.startsWith('nektar-shell-') && k !== CACHE_NAME)
            .map((k) => caches.delete(k))
        )
      )
      .then(() => self.clients.claim())
  )
})

self.addEventListener('fetch', (event) => {
  const req = event.request
  if (req.method !== 'GET') return
  const url = new URL(req.url)
  if (url.origin !== self.location.origin) return
  if (isBypassPath(url.pathname)) return

  if (isCacheableStaticAsset(url.pathname)) {
    event.respondWith(
      caches.open(CACHE_NAME).then(async (cache) => {
        const hit = await cache.match(req)
        if (hit) return hit
        const res = await fetch(req)
        if (res.ok && res.type === 'basic') {
          cache.put(req, res.clone()).catch(() => {})
        }
        return res
      })
    )
    return
  }

  if (req.mode === 'navigate') {
    event.respondWith(
      fetch(req)
        .then((res) => {
          if (res.ok && res.type === 'basic') {
            caches
              .open(CACHE_NAME)
              .then((c) => c.put('/', res.clone()))
              .catch(() => {})
          }
          return res
        })
        .catch(async () => {
          const cached = await caches.match('/')
          return cached || Response.error()
        })
    )
  }
})
