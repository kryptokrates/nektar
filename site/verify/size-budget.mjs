// Hard size limit for the browser receipt verifier (site/verify/*.wasm).
//
// Usage: node site/verify/size-budget.mjs <lite.wasm> [full.wasm]
//
// Fails (exit 1) when a build exceeds its gzipped budget. On GitHub Actions it emits `::error`
// workflow annotations, which render as a tooltip on the failing step / PR "Files changed" view with
// the exact remediation steps below.
import { readFileSync, statSync } from 'node:fs';
import { gzipSync } from 'node:zlib';

const MiB = 1024 * 1024;

// Hard limits (gzip -9). Lower these whenever the verifier slims down; never raise them silently.
export const BUDGETS = {
  lite: 6.5 * MiB, // default build: no language model (tag nektar_lite)
  full: 11 * MiB, //  fallback build: includes the prose POS/NER model for quote-backed paraphrase grounding
};

const HELP = {
  lite: [
    'The lite browser verifier (cmd/verifywasm built with -tags nektar_lite) grew past its hard limit.',
    'What to do:',
    '1) Find the new dependency: GOOS=js GOARCH=wasm go list -tags nektar_lite -deps ./cmd/verifywasm | sort > after.txt and diff against master.',
    '2) Trace why it is linked: walk `go list -deps -json` from ./cmd/verifywasm, or check which internal/verifycore import pulls it in.',
    '3) Keep verifycore lean: do not import internal/store, memory, wallet, chain, server, bstack or anything network/UI-related.',
    '4) If a helper file in core/policy/reasoning drags in a heavy package but is NOT on the verification path, add `//go:build !nektar_lite` to that file (only if it has no init()).',
    '5) Only if the growth is intentional and reviewed: lower other code first; raising BUDGETS in site/verify/size-budget.mjs requires sign-off in the PR description.',
  ],
  full: [
    'The full browser verifier (cmd/verifywasm without tags) grew past its hard limit.',
    'What to do:',
    '1) Diff deps: GOOS=js GOARCH=wasm go list -deps ./cmd/verifywasm against master.',
    '2) The full build only adds the tsawler/prose language model on top of the lite build; any other growth belongs in the lite budget fixes above.',
    '3) Raising BUDGETS in site/verify/size-budget.mjs requires sign-off in the PR description.',
  ],
};

const isCI = process.env.GITHUB_ACTIONS === 'true';
const fmt = (n) => (n / MiB).toFixed(2) + ' MiB';
const esc = (s) => s.replace(/%/g, '%25').replace(/\r/g, '%0D').replace(/\n/g, '%0A');

const [, , litePath, fullPath] = process.argv;
if (!litePath) {
  console.error('usage: node size-budget.mjs <lite.wasm> [full.wasm]');
  process.exit(2);
}

let failed = false;
for (const [kind, path] of [['lite', litePath], ['full', fullPath]]) {
  if (!path) continue;
  const raw = statSync(path).size;
  const gz = gzipSync(readFileSync(path), { level: 9 }).length;
  const budget = BUDGETS[kind];
  const pct = ((gz / budget) * 100).toFixed(0);
  const line = `${kind} verifier: ${fmt(gz)} gzipped (raw ${fmt(raw)}) / hard limit ${fmt(budget)} (${pct}%)`;
  if (gz > budget) {
    failed = true;
    const msg = `${line}\n\n${HELP[kind].join('\n')}`;
    if (isCI) {
      console.log(`::error file=site/verify/size-budget.mjs,title=Browser verifier too large (${kind})::${esc(msg)}`);
    }
    console.error(`FAIL ${msg}\n`);
  } else {
    if (isCI && gz > budget * 0.95) {
      console.log(`::warning file=site/verify/size-budget.mjs,title=Browser verifier near limit (${kind})::${esc(line)}`);
    }
    console.log(`ok   ${line}`);
  }
  if (process.env.GITHUB_STEP_SUMMARY) {
    const { appendFileSync } = await import('node:fs');
    appendFileSync(process.env.GITHUB_STEP_SUMMARY, `- ${gz > budget ? '❌' : '✅'} ${line}\n`);
  }
}
process.exit(failed ? 1 : 0);
