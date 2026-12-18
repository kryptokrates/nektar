/* Nektar v0.4 Robot Judge offline verifier worker.
 * Runs internal/verifycore (the exact same canonical Google Mangle Go engine as `nektar verify`)
 * compiled to js/wasm off the main thread. Zero dual-engine fallback — one single canonical engine.
 * Protocol:
 *   postMessage({id, text})                         -> nektarVerifyReceipt(text)
 *   postMessage({id, lawBookBase64, queryAtom})     -> nektarVerifyLawBook(lawBookBase64, queryAtom)
 *   postMessage({id, archiveBase64})                -> nektarVerifyArchive(archiveBase64)
 */
/* global Go, nektarVerifyReceipt, nektarVerifyArchive, nektarVerifyLawBook */
importScripts('./wasm_exec.js');

const WASM_URL = './verifycore.wasm';
let ready = null;

function boot() {
  if (ready) return ready;
  ready = (async () => {
    const go = new Go();
    let instance;
    if (WebAssembly.instantiateStreaming) {
      try {
        ({ instance } = await WebAssembly.instantiateStreaming(fetch(WASM_URL), go.importObject));
      } catch (_) {
        instance = null;
      }
    }
    if (!instance) {
      const bytes = await (await fetch(WASM_URL)).arrayBuffer();
      ({ instance } = await WebAssembly.instantiate(bytes, go.importObject));
    }
    go.run(instance); // registers nektarVerifyReceipt, nektarVerifyLawBook, nektarVerifyArchive
    return true;
  })();
  return ready;
}

self.onmessage = async (e) => {
  const { id, text, zipBuffer, archiveBase64, lawBookBase64, queryAtom, expectedPub, warm } = e.data || {};
  try {
    await boot();
    if (warm) {
      self.postMessage({ id, warmed: true });
      return;
    }
    let raw;
    if (zipBuffer instanceof ArrayBuffer && typeof nektarVerifyZipBytes === 'function') {
      raw = nektarVerifyZipBytes(new Uint8Array(zipBuffer), String(queryAtom || ''), String(expectedPub || ''));
    } else if (lawBookBase64 && typeof nektarVerifyLawBook === 'function') {
      raw = nektarVerifyLawBook(String(lawBookBase64), String(queryAtom || ''));
    } else if (archiveBase64) {
      raw = nektarVerifyArchive(String(archiveBase64));
    } else {
      raw = nektarVerifyReceipt(String(text || ''));
    }
    self.postMessage({ id, result: JSON.parse(raw) });
  } catch (err) {
    self.postMessage({ id, error: String((err && err.message) || err) });
  }
};
