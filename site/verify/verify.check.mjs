// CI check for the js/wasm receipt verifier (site/verify/verifycore.wasm).
// Usage: node site/verify/verify.check.mjs <wasm_exec.js> <verifycore.wasm> <receipt.json>...
// Asserts: every real receipt verifies (ok=true), a 1-character edit fails, and junk input fails.
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { resolve } from 'node:path';

const [, , wasmExecPath, wasmPath, ...receipts] = process.argv;
if (!wasmExecPath || !wasmPath || receipts.length === 0) {
  console.error('usage: node verify.check.mjs <wasm_exec.js> <verifycore.wasm> <receipt.json>...');
  process.exit(2);
}
createRequire(import.meta.url)(resolve(wasmExecPath));
const go = new globalThis.Go();
const { instance } = await WebAssembly.instantiate(readFileSync(wasmPath), go.importObject);
go.run(instance);

const verify = (text) => JSON.parse(globalThis.nektarVerifyReceipt(text));
let failed = 0;
const expect = (cond, msg) => {
  process.stdout.write(`${cond ? 'ok  ' : 'FAIL'} ${msg}\n`);
  if (!cond) failed++;
};

for (const path of receipts) {
  const text = readFileSync(path, 'utf8');
  const good = verify(text);
  expect(good.ok === true && good.headersVerified === false, `${path}: verifies (verdict=${good.verdict}, ${good.elapsedMs}ms) ${good.ok ? '' : good.reason}`);
  const i = text.indexOf('"answer"');
  const j = text.indexOf('"', text.indexOf(':', i) + 1) + 1;
  const flipped = text.slice(0, j) + (text[j] === 'X' ? 'Y' : 'X') + text.slice(j + 1);
  const bad = verify(flipped);
  expect(bad.ok !== true && bad.verdict === 'red', `${path}: 1-character edit is rejected (${bad.reason})`);
}
const junk = verify('{"hello":1}');
expect(junk.ok !== true, 'junk JSON is rejected');
process.stdout.write(`${failed ? `${failed} check(s) failed` : 'all wasm verifier checks passed'}\n`);
process.exit(failed ? 1 : 0);
