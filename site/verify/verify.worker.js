/* Nektar receipt verifier worker.
 * Runs internal/verifycore (the same Go code as `nektar verify`) compiled to js/wasm off the main thread.
 * Protocol: postMessage({id, text}) -> postMessage({id, result}) | postMessage({id, error}).
 */
/* global Go, nektarVerifyReceipt */
importScripts('./wasm_exec.js');

let ready = null;

function boot() {
  if (ready) return ready;
  ready = (async () => {
    const go = new Go();
    const url = './verifycore.wasm';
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
  const { id, text, warm } = e.data || {};
  try {
    await boot();
    if (warm) {
      self.postMessage({ id, warmed: true });
      return;
    }
    const result = JSON.parse(nektarVerifyReceipt(String(text || '')));
    self.postMessage({ id, result });
  } catch (err) {
    self.postMessage({ id, error: String((err && err.message) || err) });
  }
};
