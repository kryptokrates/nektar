import test from 'node:test'
import assert from 'node:assert/strict'
import { buildOfflineVerifyUrl } from './shareLink.ts'

test('buildOfflineVerifyUrl compresses bundle into zero-upload #bundle= URL and round-trips via DecompressionStream', async () => {
  const sample = {
    version: '1',
    receiptToken: 'nektarr1.abc123',
    verdict: 'PROVEN',
    queryAtom: 'allow_spend(60, "dinner")',
    truthNote: 'Recorded, unaltered, derivable.'
  }
  const built = await buildOfflineVerifyUrl(sample)
  assert.equal(built.ok, true)
  if (!built.ok) return
  assert.ok(built.url.startsWith('https://nektar.run/verify#bundle='))
  const encoded = built.url.split('#bundle=')[1]
  const pad = '='.repeat((4 - (encoded.length % 4)) % 4)
  const b64 = encoded.replace(/-/g, '+').replace(/_/g, '/') + pad
  const bytes = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0))
  const ds = new DecompressionStream('deflate-raw')
  const w = ds.writable.getWriter()
  void w.write(bytes)
  void w.close()
  const roundTrip = JSON.parse(await new Response(ds.readable).text())
  assert.deepEqual(roundTrip, sample)
})
