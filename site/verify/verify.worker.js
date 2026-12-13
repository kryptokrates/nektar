/* Nektar receipt verifier worker.
 * Runs internal/verifycore (the same Go code as `nektar verify`) compiled to js/wasm off the main thread.
 * Protocol: postMessage({id, text}) -> postMessage({id, result}) | postMessage({id, error}).
 *
 * Two builds: `verify.worker.js` loads the lite build (no language model, ~6 MB gz). If a receipt's
 * grounding check needs the language model, the lite build returns needsFullVerifier=true instead of a
 * verdict and the page re-runs it in `verify.worker.js?build=full` (verifycore-full.wasm).
 */
/* global Go, nektarVerifyReceipt, nektarVerifyArchive */
importScripts('./wasm_exec.js');

const BUILD = new URLSearchParams(self.location.search).get('build') === 'full' ? 'full' : 'lite';
const WASM_URL = BUILD === 'full' ? './verifycore-full.wasm' : './verifycore.wasm';
let ready = null;

function boot() {
  if (ready) return ready;
  ready = (async () => {
    const go = new Go();
    const url = WASM_URL;
    let instance;
    if (WebAssembly.instantiateStreaming) {
      try {
        ({ instance } = await WebAssembly.instantiateStreaming(fetch(url), go.importObject));
      } catch (_) {
        instance = null;
      }
    }
    if (!instance) {
      const bytes = await (await fetch(url)).arrayBuffer();
      ({ instance } = await WebAssembly.instantiate(bytes, go.importObject));
    }
    go.run(instance); // registers nektarVerifyReceipt; Go main blocks forever on select{}
    return true;
  })();
  return ready;
}

self.onmessage = async (e) => {
  const { id, text, archiveBase64, warm } = e.data || {};
  try {
    await boot();
    if (warm) {
      self.postMessage({ id, warmed: true });
      return;
    }
    const result = archiveBase64
      ? JSON.parse(nektarVerifyArchive(String(archiveBase64)))
      : JSON.parse(nektarVerifyReceipt(String(text || '')));
    self.postMessage({ id, result });
  } catch (err) {
    self.postMessage({ id, error: String((err && err.message) || err) });
  }
};
