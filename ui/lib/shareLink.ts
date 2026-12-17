// Build self-contained zero-upload `https://nektar.run/verify#bundle=<deflate-raw-base64url>`
// links from public/redacted AuditBundles so any recipient can verify a receipt 100% offline in their browser.

const MAX_OFFLINE_LINK_COMPRESSED_BYTES = 16 * 1024

function bytesToBase64Url(bytes: Uint8Array): string {
  let bin = ''
  const chunk = 0x8000
  for (let i = 0; i < bytes.length; i += chunk) {
    bin += String.fromCharCode(...bytes.subarray(i, i + chunk))
  }
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

async function deflateRawBytes(input: Uint8Array): Promise<Uint8Array> {
  if (typeof CompressionStream === 'undefined') {
    throw new Error('Browser CompressionStream unavailable')
  }
  const cs = new CompressionStream('deflate-raw')
  const writer = cs.writable.getWriter()
  const copy = new Uint8Array(input.byteLength)
  copy.set(input)
  void writer.write(copy)
  void writer.close()
  const ab = await new Response(cs.readable).arrayBuffer()
  return new Uint8Array(ab)
}

export async function buildOfflineVerifyUrl(
  bundle: Record<string, unknown>,
  baseUrl = 'https://nektar.run/verify'
): Promise<{ ok: true; url: string; compressedBytes: number } | { ok: false; reason: string }> {
  const jsonText = JSON.stringify(bundle)
  const rawBytes = new TextEncoder().encode(jsonText)
  const deflated = await deflateRawBytes(rawBytes)
  if (deflated.byteLength > MAX_OFFLINE_LINK_COMPRESSED_BYTES) {
    return {
      ok: false,
      reason: `Proof bundle is too large for a URL (${(deflated.byteLength / 1024).toFixed(1)} KB compressed) — download the .receipt.json file instead.`
    }
  }
  const b64url = bytesToBase64Url(deflated)
  return {
    ok: true,
    url: `${baseUrl.replace(/\/+$/, '')}#bundle=${b64url}`,
    compressedBytes: deflated.byteLength
  }
}

export async function fetchPublicAuditBundle(receiptToken: string): Promise<Record<string, unknown> | null> {
  const tok = receiptToken.trim()
  if (!tok.startsWith('nektarr1.')) return null
  const r = await fetch(`/v1/verify/${encodeURIComponent(tok)}?format=bundle`, {
    headers: { Accept: 'application/json' }
  })
  if (!r.ok) return null
  const data = (await r.json()) as Record<string, unknown>
  if (!data || typeof data !== 'object' || data.ok === false || typeof data.error === 'string') {
    return null
  }
  return data
}
