// nektar.run offline verifier Service Worker — caches static shell & verifycore.wasm(.br)
// so .receipt.json verification works offline in the browser after initial visit.
const CACHE_NAME = 'nektar-site-v0.2.0'
const PRECACHE_URLS = [
  '/manifest.webmanifest',
  '/logo.svg',
  '/site.css',
  '/verify/index.html',
  '/verify/verify.worker.js',
  '/verify/wasm_exec.js',
  '/verify/sample.receipt.json'
]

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
            .filter((k) => k.startsWith('nektar-site-') && k !== CACHE_NAME)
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
  if (url.origin !== self.location.origin || url.pathname === '/sw.js') return

  if (/\.(?:wasm|br|gz|js|css|svg|png|ico|webmanifest)$/.test(url.pathname)) {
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
              .then((c) => c.put(req, res.clone()))
              .catch(() => {})
          }
          return res
        })
        .catch(async () => {
          const cached = (await caches.match(req)) || (await caches.match('/verify/index.html'))
          return cached || Response.error()
        })
    )
  }
})
