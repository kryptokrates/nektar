// Hard size limit and optional .br / .gz precompressor for the browser receipt verifier (site/verify/*.wasm).
//
// Usage: node site/verify/size-budget.mjs [--write-precompressed] <lite.wasm> [full.wasm]
//
// Fails (exit 1) when a build exceeds its gzipped or Brotli budget. On GitHub Actions it emits `::error`
// workflow annotations, which render as a tooltip on the failing step / PR "Files changed" view with
// the exact remediation steps below.
import { readFileSync, statSync, writeFileSync } from 'node:fs';
import { brotliCompressSync, constants as zlibConstants, gzipSync } from 'node:zlib';

const MiB = 1024 * 1024;

// Hard limits (gzip -9 and brotli -9). Lower these whenever the verifier slims down; never raise them silently.
// Note: go-sdk/transaction transitively links net/http + crypto/tls (~4.1 MiB br floor in Go 1.27 js/wasm);
// Mangle/ANTLR4, Zstd, go-sdk/wallet, testify,prose NLP, agenthooks, and goredact are strictly excluded from lite.
export const BUDGETS = {
  lite: { gz: 5.5 * MiB, br: 4.8 * MiB }, // default build: no NLP model, no Mangle/ANTLR/Zstd/wallet (tag nektar_lite)
  full: { gz: 11.0 * MiB, br: 10.2 * MiB }, // fallback build: includes prose POS/NER + full Mangle Datalog engine
};

const HELP = {
  lite: [
    'The lite browser verifier (cmd/verifywasm built with -tags nektar_lite) grew past its hard limit.',
    'What to do:',
    '1) Find the new dependency: GOOS=js GOARCH=wasm go list -tags nektar_lite -deps ./cmd/verifywasm | sort > after.txt and diff against master.',
    '2) Trace why it is linked: walk `go list -deps -json` from ./cmd/verifywasm, or check which internal/verifycore import pulls it in.',
    '3) Keep verifycore lean: do not import internal/store, memory, wallet, chain, server, hooks, bstack, zstd, agenthooks, goredact, or mangle-go.',
    '4) If a helper file in core/policy/reasoning/contracts drags in a heavy package but is NOT on the verification path, add `//go:build !nektar_lite` to that file (only if it has no init()).',
    '5) Only if the growth is intentional and reviewed: lower other code first; raising BUDGETS in site/verify/size-budget.mjs requires sign-off in the PR description.',
  ],
  full: [
    'The full browser verifier (cmd/verifywasm without tags) grew past its hard limit.',
    'What to do:',
    '1) Diff deps: GOOS=js GOARCH=wasm go list -deps ./cmd/verifywasm against master.',
    '2) The full build only adds tsawler/prose + TauCeti/mangle-go on top of the lite build; any other growth belongs in the lite budget fixes above.',
    '3) Raising BUDGETS in site/verify/size-budget.mjs requires sign-off in the PR description.',
  ],
};

const isCI = process.env.GITHUB_ACTIONS === 'true';
const fmt = (n) => (n / MiB).toFixed(2) + ' MiB';
const esc = (s) => s.replace(/%/g, '%25').replace(/\r/g, '%0D').replace(/\n/g, '%0A');

const rawArgs = process.argv.slice(2);
const writePrecompressed = rawArgs.includes('--write-precompressed');
const paths = rawArgs.filter((a) => a !== '--write-precompressed');
const [litePath, fullPath] = paths;
if (!litePath) {
  console.error('usage: node size-budget.mjs [--write-precompressed] <lite.wasm> [full.wasm]');
  process.exit(2);
}

let failed = false;
for (const [kind, path] of [['lite', litePath], ['full', fullPath]]) {
  if (!path) continue;
  const buf = readFileSync(path);
  const raw = statSync(path).size;
  const gzBuf = gzipSync(buf, { level: 9 });
  const brBuf = brotliCompressSync(buf, {
    params: { [zlibConstants.BROTLI_PARAM_QUALITY]: 9 },
  });
  if (writePrecompressed) {
    writeFileSync(`${path}.gz`, gzBuf);
    writeFileSync(`${path}.br`, brBuf);
  }
  const gz = gzBuf.length;
  const br = brBuf.length;
  const budget = BUDGETS[kind];
  const gzPct = ((gz / budget.gz) * 100).toFixed(0);
  const brPct = ((br / budget.br) * 100).toFixed(0);
  const line = `${kind} verifier: ${fmt(br)} brotli (${brPct}% of ${fmt(budget.br)}) · ${fmt(gz)} gzip (${gzPct}% of ${fmt(budget.gz)}) · raw ${fmt(raw)}`;
  if (gz > budget.gz || br > budget.br) {
    failed = true;
    const msg = `${line}\n\n${HELP[kind].join('\n')}`;
    if (isCI) {
      console.log(`::error file=site/verify/size-budget.mjs,title=Browser verifier too large (${kind})::${esc(msg)}`);
    }
    console.error(`FAIL ${msg}\n`);
  } else {
    if (isCI && (gz > budget.gz * 0.95 || br > budget.br * 0.95)) {
      console.log(`::warning file=site/verify/size-budget.mjs,title=Browser verifier near limit (${kind})::${esc(line)}`);
    }
    console.log(`ok   ${line}`);
  }
  if (process.env.GITHUB_STEP_SUMMARY) {
    const { appendFileSync } = await import('node:fs');
    appendFileSync(process.env.GITHUB_STEP_SUMMARY, `- ${gz > budget.gz || br > budget.br ? '❌' : '✅'} ${line}\n`);
  }
}
process.exit(failed ? 1 : 0);
