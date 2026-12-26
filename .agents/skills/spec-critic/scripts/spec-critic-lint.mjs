#!/usr/bin/env node
// spec-critic-lint.mjs — Deterministic Altitude, Word-Budget, Falsifiability & Contradiction Linter
// Evaluates docs/specs/*.md (or --file <draft.md>) against the 3-layer progressive-disclosure spec standard
// in <1s with zero external dependencies.
//
// Usage:
//   node .agents/skills/spec-critic/scripts/spec-critic-lint.mjs [rootDir] [--with-siblings] [--pretty]
//   node .agents/skills/spec-critic/scripts/spec-critic-lint.mjs --file <path.md> [--altitude L1-thesis|L1-blueprint|L2-behavioral] [--pretty]

import fs from 'node:fs';
import path from 'node:path';

const SKIP_DIRS = new Set([
  '.git', '.state', '.tools', 'node_modules', 'vendor', 'dist', 'build',
  'ui_dist', 'target', 'scratch', 'testdata', 'videos', 'out',
]);

const SIBLING_REPOS = ['nektar', 'nektar-core', 'nektar-memory', 'nektar-hermes', 'nektar-obsidian'];

const WORD_CAPS = {
  'L1-thesis': 650,
  'L1-blueprint': 750,
  'L2-behavioral': 1050,
};

// Forbidden technical/plumbing tokens inside L1 (00 completely; 01 Sections 1-4 above Section 5 routing table)
const L1_FORBIDDEN_JARGON = [
  { label: 'daemon port (:18420/:18422/:18430)', re: /:(?:18420|18422|18430|18432)\b/ },
  { label: 'low-level crypto/storage/protocol acronym', re: /\b(?:GGM|CBOR|BRC-\d+|SPV|FTS5|WAL|ECDSA|HKDF|AtomicBEEF|BUMP|MMR|CLKA|RunRepoTx|mangle-go)\b/ },
  { label: 'academic paper citation (belong in PROOFS.md)', re: /\barXiv:\d+\.\d+/i },
  { label: 'source code path', re: /\b(?:internal\/[A-Za-z0-9_/-]+|cmd\/[A-Za-z0-9_/-]+|[A-Za-z0-9_-]+\.(?:go|ts|py|mjs))\b/ },
  { label: 'raw wire Access Level integers', re: /\b(?:wire\s+(?:tier\s+)?(?:0|25|80)|Level\s+(?:25|80)|Tier-(?:0|25|80))\b/i },
];

const WEASEL_WORDS_RE = /\b(appropriately|gracefully|seamlessly|as needed|properly handles|handles errors properly|cleanly handles|robustly|etc\.)\b/i;

// Line-number citations (`file.go:123` or `(:123)`) are banned in L2 behavioral specs
const L2_BANNED_LINE_CITE_RE = /`(?:[A-Za-z0-9_./-]+\.(?:go|ts|js|mjs|py):\d+(?:-\d+)?|:(?!(?:18420|18422|18430|18432)\b)\d+(?:-\d+)?(?:\s*,\s*\d+)*)`/;

function parseArgs(argv) {
  const opts = { rootDir: process.cwd(), withSiblings: false, pretty: false, singleFile: null, altitudeOverride: null };
  const pos = [];
  for (let i = 2; i < argv.length; i++) {
    const a = argv[i];
    if (a === '--with-siblings') opts.withSiblings = true;
    else if (a === '--pretty') opts.pretty = true;
    else if (a === '--file' && argv[i + 1]) opts.singleFile = path.resolve(argv[++i]);
    else if (a === '--altitude' && argv[i + 1]) opts.altitudeOverride = argv[++i];
    else if (!a.startsWith('-')) pos.push(a);
  }
  if (pos.length > 0) opts.rootDir = path.resolve(pos[0]);
  return opts;
}

function toPosix(p) {
  return p.split(path.sep).join('/');
}

function parseFrontmatter(mdText) {
  const fm = {};
  const m = mdText.match(/^---\r?\n([\s\S]*?)\r?\n---\r?\n/);
  if (!m) return { frontmatter: fm, body: mdText, bodyStartLine: 1 };
  for (const line of m[1].split(/\r?\n/)) {
    const idx = line.indexOf(':');
    if (idx > 0) fm[line.slice(0, idx).trim()] = line.slice(idx + 1).trim();
  }
  return { frontmatter: fm, body: mdText.slice(m[0].length), bodyStartLine: m[0].split(/\r?\n/).length };
}

function countProseWords(bodyText) {
  // Exclude fenced mermaid/code diagrams so visual clarity is not penalized as prose bloat
  const withoutFences = bodyText.replace(/```[\s\S]*?```/g, ' ');
  const tokens = withoutFences
    .replace(/[#|>*_`~[\]()-]/g, ' ')
    .split(/\s+/)
    .filter((w) => w.length > 0);
  return tokens.length;
}

function discoverRepos(rootDir, withSiblings) {
  const repos = [{ name: path.basename(rootDir), dir: rootDir }];
  if (withSiblings) {
    const parent = path.dirname(rootDir);
    for (const sib of SIBLING_REPOS) {
      if (sib === repos[0].name) continue;
      const sibDir = path.join(parent, sib);
      if (fs.existsSync(sibDir)) repos.push({ name: sib, dir: sibDir });
    }
  }
  return repos;
}

function collectTestNames(repos) {
  const tests = new Set();
  function walk(dir) {
    let entries;
    try { entries = fs.readdirSync(dir, { withFileTypes: true }); } catch { return; }
    for (const ent of entries) {
      if (SKIP_DIRS.has(ent.name)) continue;
      const abs = path.join(dir, ent.name);
      if (ent.isDirectory()) walk(abs);
      else if (ent.isFile() && (ent.name.endsWith('_test.go') || ent.name.startsWith('test_') || ent.name.endsWith('.test.mjs') || ent.name.endsWith('.test.ts'))) {
        let txt = '';
        try { txt = fs.readFileSync(abs, 'utf8'); } catch { continue; }
        let m;
        const goRe = /\bfunc\s+(Test[A-Za-z0-9_]+)\s*\(/g;
        while ((m = goRe.exec(txt)) !== null) tests.add(m[1]);
        const pyRe = /\bclass\s+(Test[A-Za-z0-9_]+|[A-Za-z0-9_]+Tests)\b|\bdef\s+(test_[A-Za-z0-9_]+)\s*\(/g;
        while ((m = pyRe.exec(txt)) !== null) tests.add(m[1] || m[2]);
      }
    }
  }
  for (const r of repos) walk(r.dir);
  return tests;
}

function inferAltitude(specRel, frontmatter, override) {
  if (override) return override;
  if (frontmatter.altitude) return frontmatter.altitude;
  const base = path.basename(specRel);
  if (base.startsWith('00-')) return 'L1-thesis';
  if (base.startsWith('01-')) return 'L1-blueprint';
  return 'L2-behavioral';
}

function lintSpecFile(absPath, specRel, altitude, knownTests) {
  const raw = fs.readFileSync(absPath, 'utf8');
  const { frontmatter, body, bodyStartLine } = parseFrontmatter(raw);
  const words = countProseWords(body);
  const cap = WORD_CAPS[altitude] || 1050;
  const issues = [];

  if (words > cap) {
    issues.push({
      gate: 'wordBudget',
      severity: 'HIGH',
      spec: specRel,
      line: 1,
      message: `Word count ${words} exceeds ${altitude} cap (${cap} words) — trim prose or extract low-level detail.`,
    });
  }

  const lines = raw.split(/\r?\n/);
  let inRoutingTableSection = false;
  let inCodeFence = false;

  const invariants = [];
  let currentInv = null;

  for (let i = bodyStartLine - 1; i < lines.length; i++) {
    const line = lines[i];
    const lineNo = i + 1;

    if (/^```/.test(line.trim())) {
      inCodeFence = !inCodeFence;
    }

    if (altitude === 'L1-blueprint' && /^##\s+5\.\s+Repository\s+&\s+Spec\s+Routing/i.test(line)) {
      inRoutingTableSection = true;
    }

    // Gate 1: Altitude Fence
    if ((altitude === 'L1-thesis' || (altitude === 'L1-blueprint' && !inRoutingTableSection)) && !inCodeFence) {
      for (const rule of L1_FORBIDDEN_JARGON) {
        const m = line.match(rule.re);
        if (m) {
          issues.push({
            gate: 'altitudeFence',
            severity: 'HIGH',
            spec: specRel,
            line: lineNo,
            message: `${altitude} 30k-foot violation: found ${rule.label} ("${m[0]}") — push down to L2 specs or PROOFS.md.`,
          });
        }
      }
    }

    if (altitude === 'L2-behavioral') {
      const lm = line.match(L2_BANNED_LINE_CITE_RE);
      if (lm) {
        issues.push({
          gate: 'altitudeFence',
          severity: 'HIGH',
          spec: specRel,
          line: lineNo,
          message: `L2 behavioral spec contains brittle line-number citation ${lm[0]} — anchor to package/exported chokepoints and Test* names instead.`,
        });
      }
    }

    // Gate 3: Weasel words
    if (!inCodeFence) {
      const wm = line.match(WEASEL_WORDS_RE);
      if (wm) {
        issues.push({
          gate: 'weaselWords',
          severity: 'MEDIUM',
          spec: specRel,
          line: lineNo,
          message: `Unfalsifiable filler "${wm[0]}" — replace with concrete threshold, status code, or state outcome.`,
        });
      }
    }

    // Track L2 invariants
    const invMatch = line.match(/^-\s+\*\*(I\d+)\s+[—–-]\s+([^:*]+):?\*\*/);
    if (invMatch) {
      if (currentInv) invariants.push(currentInv);
      currentInv = { id: invMatch[1], title: invMatch[2].trim(), line: lineNo, hasChokepoints: false, tests: [], unexportedChokepoints: [] };
      continue;
    }
    if (currentInv) {
      if (/^##\s+/.test(line)) {
        invariants.push(currentInv);
        currentInv = null;
      } else if (/^\s+-\s+Chokepoints?:/i.test(line)) {
        currentInv.hasChokepoints = true;
        // Flag private Go helper citations inside Chokepoints: `( lowercaseFunc )` in Go packages
        const parenRe = /`nektar(?:-core|-memory)?\/[^`]+`\s*\(([^)]+)\)/g;
        let pm;
        while ((pm = parenRe.exec(line)) !== null) {
          const syms = pm[1].match(/`([A-Za-z0-9_.]+)`/g) || [];
          for (const rawSym of syms) {
            const clean = rawSym.replace(/`/g, '');
            const leaf = clean.split('.').pop();
            if (leaf && /^[a-z]/.test(leaf) && leaf !== 'gate') {
              currentInv.unexportedChokepoints.push(clean);
            }
          }
        }
      } else if (/^\s+-\s+Evidence:/i.test(line)) {
        const tm = line.match(/`(Test[A-Za-z0-9_]+|[A-Za-z0-9_]+Tests|test_[A-Za-z0-9_]+)`/g) || [];
        currentInv.tests.push(...tm.map((s) => s.replace(/`/g, '')));
      }
    }
  }
  if (currentInv) invariants.push(currentInv);

  if (altitude === 'L2-behavioral') {
    if (invariants.length === 0) {
      issues.push({
        gate: 'invariantAnchors',
        severity: 'HIGH',
        spec: specRel,
        line: 1,
        message: 'L2 behavioral spec declares zero Hard Invariants (I1..In).',
      });
    }
    for (const inv of invariants) {
      if (!inv.hasChokepoints) {
        issues.push({
          gate: 'invariantAnchors',
          severity: 'HIGH',
          spec: specRel,
          line: inv.line,
          message: `${inv.id} (${inv.title}) is missing a Chokepoints: anchor line.`,
        });
      }
      for (const priv of inv.unexportedChokepoints) {
        issues.push({
          gate: 'altitudeFence',
          severity: 'MEDIUM',
          spec: specRel,
          line: inv.line,
          message: `${inv.id} cites private unexported Go helper "${priv}" in Chokepoints — cite exported package boundary instead.`,
        });
      }
      if (inv.tests.length === 0) {
        issues.push({
          gate: 'invariantAnchors',
          severity: 'HIGH',
          spec: specRel,
          line: inv.line,
          message: `${inv.id} (${inv.title}) is missing an Evidence: Test* anchor.`,
        });
      } else if (knownTests.size > 0) {
        for (const tName of inv.tests) {
          if (!knownTests.has(tName)) {
            issues.push({
              gate: 'invariantAnchors',
              severity: 'HIGH',
              spec: specRel,
              line: inv.line,
              message: `${inv.id} cites non-existent test "${tName}".`,
            });
          }
        }
      }
    }

    if (!/fail[- ]closed|fail[- ]open|REFUSED-|ERR_/i.test(body)) {
      issues.push({
        gate: 'failurePosture',
        severity: 'MEDIUM',
        spec: specRel,
        line: 1,
        message: 'L2 spec does not state an explicit fail-closed/fail-open posture or refusal error contract.',
      });
    }
    if (!/\|\s*Observable Symptom\s*\|/i.test(body)) {
      issues.push({
        gate: 'failurePosture',
        severity: 'LOW',
        spec: specRel,
        line: 1,
        message: 'L2 spec is missing an Observable Symptom / Operator Recovery table.',
      });
    }
  }

  return {
    spec: specRel,
    altitude,
    words,
    wordCap: cap,
    invariants: invariants.length,
    issuesCount: issues.length,
    issues,
  };
}

function auditCrossDocContradictions(rootDir) {
  const targets = [
    'AGENTS.md',
    'README.md',
    'SECURITY.md',
    'CONTRIBUTING.md',
    'docs/ARCHITECTURE.md',
    'docs/PROOFS.md',
    'docs/GUIDE.md',
    'docs/THREAT-MODEL.md',
    'site/llm.txt',
  ];
  const specDir = path.join(rootDir, 'docs', 'specs');
  if (fs.existsSync(specDir)) {
    for (const f of fs.readdirSync(specDir).filter((n) => n.endsWith('.md')).sort()) {
      targets.push(`docs/specs/${f}`);
    }
  }

  const issues = [];
  const negationRe = /\b(removed|retired|deleted|omitted|replaced|instead of|never|not|eliminating|no longer)\b/i;

  for (const rel of targets) {
    const abs = path.join(rootDir, rel);
    if (!fs.existsSync(abs)) continue;
    const lines = fs.readFileSync(abs, 'utf8').split(/\r?\n/);
    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];
      if (/\bVerifyLawBookZip\b|nektar-lawbook-archive\/v2|lawbook_zip/.test(line) && !negationRe.test(line)) {
        issues.push({
          gate: 'crossDocContradictions',
          severity: 'HIGH',
          spec: rel,
          line: i + 1,
          message: 'Active reference to retired .zip Rules verifier/format (replaced by VerifyLawBookJSON / nektar-lawbook/json).',
        });
      }
      if (/\b(Community\s+Pools?|CommunityPoolShard|3-Payer\s+(?:Anti-Poisoning\s+)?(?:Community\s+)?Pools?|pool_quarantine\.go)\b/i.test(line) && !negationRe.test(line)) {
        issues.push({
          gate: 'crossDocContradictions',
          severity: 'HIGH',
          spec: rel,
          line: i + 1,
          message: 'Active reference to removed Community Pools feature (contradicts 00-product-thesis & AGENTS.md removal invariant).',
        });
      }
      if (/docs\/specs\/0(?:1-living-memory|2-immune-system|3-scoped-handoff|4-bsv-brain-pack|5-hooks-secret-doors|6-companion-bridge|7-sqlite-wal)/.test(line)) {
        issues.push({
          gate: 'crossDocContradictions',
          severity: 'HIGH',
          spec: rel,
          line: i + 1,
          message: 'Broken link/reference to retired 01–07 spec card slug (update to 00–05 suite).',
        });
      }
    }
  }
  return issues;
}

function main() {
  const opts = parseArgs(process.argv);
  const repos = discoverRepos(opts.rootDir, opts.withSiblings);
  const knownTests = collectTestNames(repos);

  const fileReports = [];
  let crossIssues = [];

  if (opts.singleFile) {
    const rel = toPosix(path.relative(opts.rootDir, opts.singleFile));
    const { frontmatter } = parseFrontmatter(fs.readFileSync(opts.singleFile, 'utf8'));
    const alt = inferAltitude(rel, frontmatter, opts.altitudeOverride);
    fileReports.push(lintSpecFile(opts.singleFile, rel, alt, knownTests));
  } else {
    const specDir = path.join(opts.rootDir, 'docs', 'specs');
    const files = fs.existsSync(specDir)
      ? fs.readdirSync(specDir).filter((n) => n.endsWith('.md')).sort()
      : [];
    for (const f of files) {
      const abs = path.join(specDir, f);
      const rel = `docs/specs/${f}`;
      const { frontmatter } = parseFrontmatter(fs.readFileSync(abs, 'utf8'));
      const alt = inferAltitude(rel, frontmatter, null);
      fileReports.push(lintSpecFile(abs, rel, alt, knownTests));
    }
    crossIssues = auditCrossDocContradictions(opts.rootDir);
  }

  const allIssues = [...fileReports.flatMap((r) => r.issues), ...crossIssues];
  const out = {
    checkedAt: new Date().toISOString(),
    knownTestsIndexed: knownTests.size,
    totalSpecs: fileReports.length,
    totalIssues: allIssues.length,
    passed: allIssues.length === 0,
    specs: fileReports.map(({ spec, altitude, words, wordCap, invariants, issuesCount }) => ({
      spec,
      altitude,
      words: `${words}/${wordCap}`,
      invariants,
      issuesCount,
    })),
    issues: allIssues,
  };

  process.stdout.write(`${JSON.stringify(out, null, opts.pretty ? 2 : 0)}\n`);
}

main();
