#!/usr/bin/env node
// comprehension-radar.mjs — Zero-dependency Cognitive & Intent Debt pre-scanner
// Grounded in Addy Osmani's "Agentic Engineering: Loops, Harnesses, and the Software Factory".
//
// Read-only scan (default):
//   node scripts/comprehension-radar.mjs [rootDir] [--with-siblings] [--days 30] [--top 15] [--pretty]
//
// Record calibrated subsystem (only when explicitly invoked with --record):
//   node scripts/comprehension-radar.mjs [rootDir] --record <pkgPath> [--repo <repoName>] [--status CALIBRATED] [--spec <specPath>] [--notes "..."]

import fs from 'node:fs';
import path from 'node:path';
import { execFileSync } from 'node:child_process';

const SKIP_DIRS = new Set([
  '.git',
  '.agents',
  '.agent',
  '.claude',
  '.claude-plugin',
  '.cursor-plugin',
  '.github',
  '.state',
  '.tools',
  'node_modules',
  'vendor',
  'dist',
  'build',
  'ui_dist',
  'target',
  'scratch',
  'testdata',
  'site',
  'deploy',
  'infra',
  'videos',
  'out',
]);

const CODE_EXTS = new Set(['.go', '.ts', '.tsx', '.js', '.mjs', '.py', '.rs']);

const NEKTAR_TIERS = {
  T4: new Set([
    'nektar-core:wallet',
    'nektar-core:guard',
    'nektar-core:contracts',
    'nektar-core:lattice',
    'nektar-core:chain',
    'nektar-core:receipt',
    'nektar-core:artifactsig',
    'nektar:internal/reasoning',
    'nektar:internal/policy',
    'nektar:internal/verifycore',
    'nektar:internal/spendpolicy',
    'nektar:internal/vault',
    'nektar:internal/automaton',
    'nektar:internal/capmanifest',
    'nektar:internal/shellcanon',
    'nektar:internal/render',
    'nektar:contracts',
    'nektar:contracts/src',
  ]),
  T3: new Set([
    'nektar-core:store',
    'nektar-core:memrepo',
    'nektar-core:memengine',
    'nektar-core:hub',
    'nektar-core:p2pgasp',
    'nektar-core:fabric',
    'nektar-core:bstack',
    'nektar-core:archive',
    'nektar-core:backup',
    'nektar-core:autonomy',
    'nektar:internal/judge',
    'nektar:internal/verdictstore',
    'nektar:internal/server',
    'nektar:internal/offers',
    'nektar-memory:internal/judgebridge',
    'nektar-memory:internal/doors',
    'nektar-memory:internal/hooks',
  ]),
  T2: new Set([
    'nektar:cmd/nektar',
    'nektar:cmd/verifywasm',
    'nektar:pkg/proofgate',
    'nektar-core:module',
    'nektar-core:discovery',
    'nektar-core:core',
    'nektar-core:eventbus',
    'nektar-core:ilangcore',
    'nektar-memory:internal/service',
    'nektar-memory:internal/server',
    'nektar-memory:internal/materialize',
    'nektar-memory:internal/ingest',
    'nektar-memory:internal/ilang',
    'nektar-memory:internal/memindex',
    'nektar-memory:internal/extract',
    'nektar-memory:internal/importer',
    'nektar-memory:internal/dock',
    'nektar-memory:internal/gitremote',
    'nektar-memory:cmd/nektar-memory',
  ]),
};

// Thesis-role classification aligned with docs/specs/00-product-thesis.md (§3 & §6):
// - CORE_WEDGE: Pillars 1+2 (Shared Brain + Immune System across daytime IDEs & 24/7 assistants)
// - CONTINUITY_TEAM: Pillar 3 (Scoped Handoff Keys / KeyRing)
// - CREATOR_EXPANSION: Pillar 4 (Optional BSV Live Oracles & 3-Payer Community Pools)
// - FROZEN_OFF_THESIS: Frozen autonomous crypto-banking surface (deprioritized unless churned!)
const NEKTAR_THESIS_ROLES = {
  FROZEN_OFF_THESIS: new Set([
    'nektar:internal/vault',
    'nektar:internal/spendpolicy',
    'nektar:internal/capmanifest',
    'nektar:internal/automaton',
    'nektar:contracts',
    'nektar:contracts/src',
  ]),
  CREATOR_EXPANSION: new Set([
    'nektar:internal/verdictstore',
    'nektar:internal/offers',
    'nektar:pkg/proofgate',
    'nektar:examples/community-md-pool',
    'nektar-core:wallet',
    'nektar-core:guard',
    'nektar-core:chain',
    'nektar-core:bstack',
    'nektar-core:hub',
    'nektar-core:p2pgasp',
    'nektar-core:fabric',
    'nektar-core:discovery',
  ]),
  CONTINUITY_TEAM: new Set([
    'nektar-core:lattice',
    'nektar-core:archive',
    'nektar-core:backup',
  ]),
  CORE_WEDGE: new Set([
    'nektar:cmd/nektar',
    'nektar:cmd/verifywasm',
    'nektar:internal/judge',
    'nektar:internal/reasoning',
    'nektar:internal/policy',
    'nektar:internal/verifycore',
    'nektar:internal/ilangpack',
    'nektar:internal/shellcanon',
    'nektar:internal/render',
    'nektar:internal/server',
    'nektar-core:store',
    'nektar-core:memrepo',
    'nektar-core:memengine',
    'nektar-core:receipt',
    'nektar-core:artifactsig',
    'nektar-core:ilangcore',
    'nektar-core:core',
    'nektar-memory:cmd/nektar-memory',
    'nektar-memory:internal/service',
    'nektar-memory:internal/memindex',
    'nektar-memory:internal/judgebridge',
    'nektar-memory:internal/hooks',
    'nektar-memory:internal/doors',
    'nektar-memory:internal/materialize',
    'nektar-memory:internal/ingest',
    'nektar-memory:internal/ilang',
    'nektar-memory:internal/extract',
    'nektar-memory:internal/server',
  ]),
};

function classifyThesisRole(repoName, pkgPath, specTier, hasRecentChurn) {
  const key = `${repoName}:${pkgPath}`;
  if (NEKTAR_THESIS_ROLES.FROZEN_OFF_THESIS.has(key)) {
    // Routine drills skip frozen packages, but any fresh churn flags UNAUTHORIZED_CREEP priority!
    return {
      role: 'FROZEN_OFF_THESIS',
      multiplier: hasRecentChurn ? 1.15 : 0.35,
    };
  }
  if (specTier === 'expansion' || NEKTAR_THESIS_ROLES.CREATOR_EXPANSION.has(key)) {
    return { role: 'CREATOR_EXPANSION', multiplier: 0.75 };
  }
  if (NEKTAR_THESIS_ROLES.CONTINUITY_TEAM.has(key)) {
    return { role: 'CONTINUITY_TEAM', multiplier: 0.95 };
  }
  if (NEKTAR_THESIS_ROLES.CORE_WEDGE.has(key)) {
    return { role: 'CORE_WEDGE', multiplier: 1.0 };
  }
  return { role: 'SUPPORTING', multiplier: 0.85 };
}

function expandBraces(pattern) {
  const m = pattern.match(/^(.*?)\{([^{}]+)\}(.*)$/);
  if (!m) return [pattern];
  const [, prefix, inner, suffix] = m;
  const out = [];
  for (const part of inner.split(',')) {
    for (const rest of expandBraces(`${prefix}${part.trim()}${suffix}`)) {
      out.push(rest);
    }
  }
  return out;
}

function normalizeSpecPkgPath(subPath) {
  const clean = subPath.replace(/^\/+|\/+$/g, '').replace(/\.[a-z0-9]+$/i, '');
  const parts = clean.split('/').filter(Boolean);
  if (parts.length === 0) return '.';
  if (['internal', 'cmd', 'pkg', 'examples', 'packages', 'apps', 'src', 'contracts'].includes(parts[0])) {
    return parts.length >= 2 ? `${parts[0]}/${parts[1]}` : parts[0];
  }
  return parts[0];
}

function buildWorkspaceSpecIndex(repos) {
  const knownRepoNames = new Set(repos.map((r) => r.name));
  // key "<repo>:<pkgPath>" -> { cards: Set<string>, tier: string|null }
  const pkgSpecMap = new Map();
  let freezeEpochTs = 0;

  function addMapping(key, cardRel, tier) {
    if (!pkgSpecMap.has(key)) {
      pkgSpecMap.set(key, { cards: new Set(), tier: null });
    }
    const entry = pkgSpecMap.get(key);
    entry.cards.add(cardRel);
    if (tier === 'expansion' && !entry.tier) entry.tier = 'expansion';
  }

  for (const repo of repos) {
    const specsDir = path.join(repo.dir, 'docs', 'specs');
    if (!fs.existsSync(specsDir)) continue;
    let files = [];
    try {
      files = fs.readdirSync(specsDir).filter((f) => f.endsWith('.md'));
    } catch {
      continue;
    }
    for (const file of files) {
      const cardRel = `docs/specs/${file}`;
      let raw = '';
      try {
        raw = fs.readFileSync(path.join(specsDir, file), 'utf8');
      } catch {
        continue;
      }
      const fmMatch = raw.match(/^---\r?\n([\s\S]*?)\r?\n---/);
      if (!fmMatch) continue;
      const fm = fmMatch[1];
      const subMatch = fm.match(/^subsystem:\s*(.+)$/m);
      const tierMatch = fm.match(/^tier:\s*(\S+)/m);
      const tier = tierMatch ? tierMatch[1].trim().toLowerCase() : null;
      if (!subMatch) continue;
      const subRaw = subMatch[1].trim();
      if (subRaw === 'product-thesis') {
        const ts = Number(runGit(repo.dir, ['log', '-1', '--format=%ct', '--', cardRel])) || 0;
        if (ts > freezeEpochTs) freezeEpochTs = ts;
        continue;
      }

      for (const clause of subRaw.split(/\s*\+\s*/)) {
        for (const expanded of expandBraces(clause.trim())) {
          const clean = expanded.replace(/^\/+|\/+$/g, '');
          if (!clean) continue;
          const segs = clean.split('/');
          let targetRepo = repo.name;
          let relSub = clean;
          if (segs.length >= 2 && knownRepoNames.has(segs[0])) {
            targetRepo = segs[0];
            relSub = segs.slice(1).join('/');
          }
          const pkgGroup = normalizeSpecPkgPath(relSub);
          addMapping(`${targetRepo}:${pkgGroup}`, cardRel, tier);
        }
      }
    }
  }
  return { pkgSpecMap, freezeEpochTs };
}

function parseArgs(argv) {
  const opts = {
    rootDir: process.cwd(),
    withSiblings: false,
    days: 45,
    top: 15,
    pretty: false,
    recordPath: null,
    recordRepo: null,
    recordStatus: 'CALIBRATED',
    recordSpec: null,
    recordNotes: '',
  };
  const positional = [];
  for (let i = 2; i < argv.length; i++) {
    const a = argv[i];
    if (a === '--with-siblings') opts.withSiblings = true;
    else if (a === '--pretty') opts.pretty = true;
    else if (a === '--days' && argv[i + 1]) opts.days = Number(argv[++i]) || 45;
    else if (a === '--top' && argv[i + 1]) opts.top = Number(argv[++i]) || 15;
    else if (a === '--record' && argv[i + 1]) opts.recordPath = argv[++i];
    else if (a === '--repo' && argv[i + 1]) opts.recordRepo = argv[++i];
    else if (a === '--status' && argv[i + 1]) opts.recordStatus = argv[++i];
    else if (a === '--spec' && argv[i + 1]) opts.recordSpec = argv[++i];
    else if (a === '--notes' && argv[i + 1]) opts.recordNotes = argv[++i];
    else if (!a.startsWith('-')) positional.push(a);
  }
  if (positional.length > 0) {
    opts.rootDir = path.resolve(positional[0]);
  }
  return opts;
}

function runGit(cwd, args) {
  try {
    return execFileSync('git', args, {
      cwd,
      encoding: 'utf8',
      stdio: ['ignore', 'pipe', 'ignore'],
      maxBuffer: 32 * 1024 * 1024,
    }).trim();
  } catch {
    return '';
  }
}

function toPosix(p) {
  return p.split(path.sep).join('/');
}

function isTestFile(relPath) {
  return (
    relPath.endsWith('_test.go') ||
    /\.(test|spec)\.(ts|tsx|js|mjs)$/.test(relPath) ||
    /(^|\/)tests?\//.test(relPath) ||
    /test_.*\.py$/.test(relPath)
  );
}

function packageGroupForFile(relPath) {
  const parts = relPath.split('/');
  if (parts.length === 1) return '.';
  if (['internal', 'cmd', 'pkg', 'examples', 'packages', 'apps', 'src', 'contracts'].includes(parts[0])) {
    return parts.length >= 3 ? `${parts[0]}/${parts[1]}` : parts[0];
  }
  return parts[0];
}

function classifyBlastRadius(repoName, pkgPath) {
  const key = `${repoName}:${pkgPath}`;
  if (NEKTAR_TIERS.T4.has(key)) return { tier: 'T4', weight: 3.0, reason: 'custody/satoshi/formal-soundness' };
  if (NEKTAR_TIERS.T3.has(key)) return { tier: 'T3', weight: 2.2, reason: 'durable-state/consensus/wire-contract' };
  if (NEKTAR_TIERS.T2.has(key)) return { tier: 'T2', weight: 1.5, reason: 'sync/cli-routing/middleware' };

  const lower = `${repoName}/${pkgPath}`.toLowerCase();
  if (/(example|demo|testkit|e2e|telemetry|buildinfo|mock|bench|doc)/.test(lower)) {
    return { tier: 'T1', weight: 1.0, reason: 'tooling/test/examples' };
  }
  if (/(wallet|custody|crypto|lattice|vault|auth|policy|guard|reasoning|verify|covenant|contract|spend|key|ledger|sign)/.test(lower)) {
    return { tier: 'T4', weight: 3.0, reason: 'high-stakes-security/money/formal' };
  }
  if (/(store|db|repo|engine|judge|hub|gasp|fabric|server|api|sync|backup|archive|doors|bridge)/.test(lower)) {
    return { tier: 'T3', weight: 2.2, reason: 'durable-state/network-boundary' };
  }
  return { tier: 'T2', weight: 1.5, reason: 'application/domain' };
}

function discoverRepos(rootDir, withSiblings) {
  const repos = [{ name: path.basename(rootDir), dir: rootDir }];
  if (!withSiblings) return repos;

  const seen = new Set([path.resolve(rootDir).toLowerCase()]);
  const parentDir = path.dirname(rootDir);

  // Check ../go.work if present
  const goWorkPath = path.join(parentDir, 'go.work');
  if (fs.existsSync(goWorkPath)) {
    const raw = fs.readFileSync(goWorkPath, 'utf8');
    for (const line of raw.split(/\r?\n/)) {
      const m = line.trim().match(/^(?:use\s+)?(\.\/[^\s)]+|[a-zA-Z0-9_.-]+)$/);
      if (m) {
        const candidate = path.resolve(parentDir, m[1]);
        const key = candidate.toLowerCase();
        if (!seen.has(key) && fs.existsSync(path.join(candidate, '.git'))) {
          seen.add(key);
          repos.push({ name: path.basename(candidate), dir: candidate });
        }
      }
    }
  }

  // Also check known Nektar siblings explicitly
  for (const sib of ['nektar', 'nektar-core', 'nektar-memory']) {
    const candidate = path.resolve(parentDir, sib);
    const key = candidate.toLowerCase();
    if (!seen.has(key) && fs.existsSync(path.join(candidate, '.git'))) {
      seen.add(key);
      repos.push({ name: sib, dir: candidate });
    }
  }
  return repos;
}

function countMatches(text, regex) {
  const m = text.match(regex);
  return m ? m.length : 0;
}

function scanPackageFiles(repoDir) {
  const pkgs = new Map();

  function ensurePkg(pkgPath) {
    if (!pkgs.has(pkgPath)) {
      pkgs.set(pkgPath, {
        path: pkgPath,
        prodFiles: 0,
        testFiles: 0,
        prodLoc: 0,
        testLoc: 0,
        maxFileLoc: 0,
        maxFileName: '',
        concurrencyOps: 0,
        txStateOps: 0,
        branchOps: 0,
        silentIgnoreOps: 0,
        magicThresholds: 0,
        adversarialTestSignals: 0,
        hasLocalDoc: false,
      });
    }
    return pkgs.get(pkgPath);
  }

  function walk(curDir) {
    let entries;
    try {
      entries = fs.readdirSync(curDir, { withFileTypes: true });
    } catch {
      return;
    }
    for (const ent of entries) {
      if (ent.isDirectory()) {
        if (SKIP_DIRS.has(ent.name)) continue;
        walk(path.join(curDir, ent.name));
        continue;
      }
      if (!ent.isFile()) continue;
      const fullPath = path.join(curDir, ent.name);
      const relPath = toPosix(path.relative(repoDir, fullPath));
      const ext = path.extname(ent.name).toLowerCase();

      if (ent.name === 'doc.go' || ent.name.toLowerCase() === 'readme.md') {
        const pkgPath = packageGroupForFile(relPath);
        if (pkgPath !== '.') ensurePkg(pkgPath).hasLocalDoc = true;
      }

      if (!CODE_EXTS.has(ext)) continue;
      const pkgPath = packageGroupForFile(relPath);
      const pkg = ensurePkg(pkgPath);

      let content = '';
      try {
        content = fs.readFileSync(fullPath, 'utf8');
      } catch {
        continue;
      }
      const loc = content.length === 0 ? 0 : content.split(/\r?\n/).length;

      if (isTestFile(relPath)) {
        pkg.testFiles++;
        pkg.testLoc += loc;
        pkg.adversarialTestSignals += countMatches(
          content,
          /\b(Err|Fail|Reject|Deny|Denied|Invalid|Tamper|Corrupt|Rollback|Replay|Race|Timeout|Expire|Malform|Overflow|Forbidden|Fuzz[A-Z])/g
        );
      } else {
        pkg.prodFiles++;
        pkg.prodLoc += loc;
        if (loc > pkg.maxFileLoc) {
          pkg.maxFileLoc = loc;
          pkg.maxFileName = relPath;
        }
        pkg.concurrencyOps += countMatches(
          content,
          /\b(go\s+func|go\s+[a-zA-Z_]\w*\(|sync\.(?:Mutex|RWMutex|WaitGroup|Once|Map)|atomic\.|chan\s+|select\s*\{|errgroup\.|Promise\.all|asyncio\.)/g
        );
        pkg.txStateOps += countMatches(
          content,
          /\b(BeginTx|RunRepoTx|BEGIN\s+IMMEDIATE|Rollback|Commit\(|Savepoint|Transition|StateRoot|Epoch|Reserve|Unlock)/g
        );
        pkg.branchOps += countMatches(content, /\b(if\s+|switch\s+|case\s+|for\s+|catch\s*\()/g);
        pkg.silentIgnoreOps += countMatches(content, /(?:^\s*_\s*=\s*|\bcatch\s*\{\s*\})/gm);
        pkg.magicThresholds += countMatches(
          content,
          /\b(\d+\s*\*\s*time\.(?:Millisecond|Second|Minute|Hour)|setTimeout\([^,]+,\s*\d+|MaxBytesReader\([^,]+,[^,]+,\s*\d+)/g
        );
      }
    }
  }

  walk(repoDir);
  return pkgs;
}

function scanGitChurn(repoDir, days) {
  const raw = runGit(repoDir, [
    'log',
    `--since=${days}.days`,
    '--numstat',
    '--format=COMMIT|%H|%h|%ct|%s',
  ]);
  const pkgChurn = new Map();
  const recentBursts = [];

  if (!raw) return { pkgChurn, recentBursts };

  let current = null;
  function flushCommit() {
    if (!current) return;
    const totalChanged = current.added + current.deleted;
    if (
      (current.prodFilesTouched >= 6 || totalChanged >= 350) &&
      !current.touchedSpecs &&
      current.prodFilesTouched > 0
    ) {
      recentBursts.push({
        hash: current.shortHash,
        subject: current.subject,
        dateIso: new Date(current.ts * 1000).toISOString().slice(0, 10),
        prodFilesTouched: current.prodFilesTouched,
        testFilesTouched: current.testFilesTouched,
        linesAdded: current.added,
        linesDeleted: current.deleted,
        packages: Array.from(current.pkgs).slice(0, 6),
      });
    }
  }

  for (const line of raw.split(/\r?\n/)) {
    if (!line.trim()) continue;
    if (line.startsWith('COMMIT|')) {
      flushCommit();
      const [, fullHash, shortHash, tsStr, ...subjParts] = line.split('|');
      current = {
        fullHash,
        shortHash,
        ts: Number(tsStr) || 0,
        subject: subjParts.join('|'),
        prodFilesTouched: 0,
        testFilesTouched: 0,
        added: 0,
        deleted: 0,
        touchedSpecs: false,
        pkgs: new Set(),
      };
      continue;
    }
    if (!current) continue;
    const parts = line.split('\t');
    if (parts.length < 3) continue;
    const added = Number(parts[0]) || 0;
    const deleted = Number(parts[1]) || 0;
    const filePath = parts[2].replace(/\{[^}]*=>\s*([^}]*)\}/g, '$1');

    if (/^docs\/(specs|initiatives|adr)\//i.test(filePath)) {
      current.touchedSpecs = true;
    }
    const ext = path.extname(filePath).toLowerCase();
    if (!CODE_EXTS.has(ext)) continue;

    const pkgPath = packageGroupForFile(filePath);
    if (!pkgChurn.has(pkgPath)) {
      pkgChurn.set(pkgPath, { commits: 0, added: 0, deleted: 0, lastTs: 0, lastSubject: current.subject, lastHash: current.shortHash });
    }
    const entry = pkgChurn.get(pkgPath);
    if ((current.ts || 0) > (entry.lastTs || 0)) {
      entry.lastTs = current.ts || 0;
    }
    if (!current.pkgs.has(pkgPath)) {
      entry.commits++;
      current.pkgs.add(pkgPath);
    }
    entry.added += added;
    entry.deleted += deleted;

    if (isTestFile(filePath)) current.testFilesTouched++;
    else {
      current.prodFilesTouched++;
      current.added += added;
      current.deleted += deleted;
    }
  }
  flushCommit();

  recentBursts.sort((a, b) => b.linesAdded + b.linesDeleted - (a.linesAdded + a.linesDeleted));
  return { pkgChurn, recentBursts: recentBursts.slice(0, 8) };
}

function auditRepoHarness(repoName, repoDir) {
  const contextFiles = ['AGENTS.md', 'CLAUDE.md', 'GEMINI.md'];
  const foundContext = [];
  for (const cf of contextFiles) {
    const p = path.join(repoDir, cf);
    if (fs.existsSync(p)) {
      const text = fs.readFileSync(p, 'utf8');
      const lines = text.split(/\r?\n/);
      const descriptiveHeadings = lines
        .filter((l) => /^#{1,3}\s+/.test(l))
        .filter((l) => /(vocabulary|package map|quickstart|architecture|directory|overview|commands)/i.test(l));
      const pinkElephants = [];
      const pinkPatterns = [
        { label: 'vague-be-careful', re: /\bbe careful\b/gi },
        { label: 'banned-lib-anchor(gnark/cedar/wazero)', re: /\b(gnark|cedar-go|wazero|snarkjs|circom)\b/gi },
      ];
      for (const pp of pinkPatterns) {
        const hits = countMatches(text, pp.re);
        if (hits > 0) pinkElephants.push(`${pp.label} (${hits}x)`);
      }
      const normativeCount = countMatches(text, /\b(MUST|NEVER|ALWAYS|prohibited|do not|don't)\b/gi);
      foundContext.push({
        file: cf,
        lines: lines.length,
        estTokens: Math.round(text.length / 4),
        over60LineBudget: lines.length > 60,
        descriptiveHeadings,
        pinkElephants,
        normativeDirectives: normativeCount,
      });
    }
  }

  const specsDir = path.join(repoDir, 'docs', 'specs');
  let specCards = [];
  if (fs.existsSync(specsDir)) {
    try {
      specCards = fs.readdirSync(specsDir).filter((f) => f.endsWith('.md'));
    } catch {
      specCards = [];
    }
  }

  const hasArchTest = fs.existsSync(path.join(repoDir, 'arch_test.go'));
  const hasHooks =
    fs.existsSync(path.join(repoDir, '.claude-plugin', 'hooks', 'hooks.json')) ||
    fs.existsSync(path.join(repoDir, '.agents', 'hooks.json'));

  return {
    repo: repoName,
    hasContextFile: foundContext.length > 0,
    contextFiles: foundContext,
    specCardsCount: specCards.length,
    specCards,
    hasArchTest,
    hasHooks,
  };
}

function loadLedger(ledgerPath) {
  if (!fs.existsSync(ledgerPath)) {
    return { schema: 'comprehension-ledger/v1', updatedAt: null, entries: {} };
  }
  try {
    return JSON.parse(fs.readFileSync(ledgerPath, 'utf8'));
  } catch {
    return { schema: 'comprehension-ledger/v1', updatedAt: null, entries: {} };
  }
}

function recordCalibration(opts, repos, ledgerPath) {
  const targetRepoName = opts.recordRepo || path.basename(opts.rootDir);
  const repoObj = repos.find((r) => r.name === targetRepoName) || repos[0];
  const cleanSubpath = toPosix(opts.recordPath).replace(/^\.\/+/, '').replace(/\/+$/, '');
  const commitSha = runGit(repoObj.dir, ['rev-parse', 'HEAD']);
  const treeSha = runGit(repoObj.dir, ['rev-parse', `HEAD:${cleanSubpath}`]);
  if (!commitSha || !treeSha) {
    console.error(`Failed to resolve git HEAD or HEAD:${cleanSubpath} in ${repoObj.dir}`);
    process.exit(1);
  }
  const ledger = loadLedger(ledgerPath);
  const key = `${repoObj.name}:${cleanSubpath}`;
  ledger.updatedAt = new Date().toISOString();
  ledger.entries[key] = {
    repo: repoObj.name,
    path: cleanSubpath,
    status: opts.recordStatus || 'CALIBRATED',
    calibratedAt: ledger.updatedAt,
    commitSha,
    treeSha,
    specCard: opts.recordSpec || ledger.entries[key]?.specCard || null,
    notes: opts.recordNotes || ledger.entries[key]?.notes || '',
  };
  fs.mkdirSync(path.dirname(ledgerPath), { recursive: true });
  fs.writeFileSync(ledgerPath, JSON.stringify(ledger, null, 2) + '\n', 'utf8');
  console.log(JSON.stringify({ recorded: key, entry: ledger.entries[key], ledgerPath }, null, 2));
}

function computeHotspots(repos, ledger, opts) {
  const allHotspots = [];
  const repoAudits = [];
  const burstCommits = [];
  const { pkgSpecMap, freezeEpochTs } = buildWorkspaceSpecIndex(repos);

  for (const repo of repos) {
    const harness = auditRepoHarness(repo.name, repo.dir);
    repoAudits.push(harness);

    const pkgs = scanPackageFiles(repo.dir);
    const { pkgChurn, recentBursts } = scanGitChurn(repo.dir, opts.days);
    for (const b of recentBursts) {
      burstCommits.push({ repo: repo.name, ...b });
    }

    const specSet = new Set(harness.specCards.map((s) => s.replace(/\.md$/i, '').toLowerCase()));

    for (const [pkgPath, m] of pkgs.entries()) {
      if (m.prodLoc < 80) continue; // skip tiny stubs

      const blast = classifyBlastRadius(repo.name, pkgPath);
      const churn = pkgChurn.get(pkgPath) || { commits: 0, added: 0, deleted: 0, lastSubject: null, lastHash: null };

      // Cognitive Load Score (0..10 scale)
      const locFactor = Math.min(3.0, m.prodLoc / 1200);
      const stateConcurrencyFactor = Math.min(
        3.5,
        (m.concurrencyOps * 1.4 + m.txStateOps * 1.1 + m.silentIgnoreOps * 0.5 + m.magicThresholds * 0.4) / 18
      );
      const megaFilePenalty = m.maxFileLoc > 650 ? Math.min(1.5, (m.maxFileLoc - 500) / 400) : 0;
      const branchDensity = m.prodLoc > 0 ? (m.branchOps / m.prodLoc) * 10 : 0;
      const cognitiveLoad = Number((locFactor + stateConcurrencyFactor + megaFilePenalty + Math.min(2.0, branchDensity)).toFixed(2));

      // Churn Velocity Score (0..6 scale)
      const churnChanged = churn.added + churn.deleted;
      const churnVelocity = Number(
        Math.min(6.0, churn.commits * 0.35 + Math.log1p(churnChanged) * 0.45).toFixed(2)
      );

      // Ledger & Spec Card lookup (supports cross-repo Pillar cards via frontmatter `subsystem:` + ledger `specCard`)
      const ledgerKey = `${repo.name}:${pkgPath}`;
      const ledgerEntry = ledger.entries?.[ledgerKey] || null;
      const mappedSpec = pkgSpecMap.get(ledgerKey) || null;
      const matchedSpecCards = new Set(mappedSpec ? Array.from(mappedSpec.cards) : []);
      if (ledgerEntry?.specCard) {
        const candidateAbs = path.join(opts.rootDir, ledgerEntry.specCard);
        if (fs.existsSync(candidateAbs)) {
          matchedSpecCards.add(ledgerEntry.specCard);
        }
      }

      // Spec & Verification Theater Signal
      const slugGuess = pkgPath.replace(/\//g, '-').toLowerCase();
      const baseSlug = path.basename(pkgPath).toLowerCase();
      const hasFilenameSpec = specSet.has(slugGuess) || specSet.has(baseSlug);
      const hasSpecCard = matchedSpecCards.size > 0 || hasFilenameSpec;
      const testRatio = m.prodLoc > 0 ? m.testLoc / m.prodLoc : 0;
      const lowAdversarialTests =
        blast.weight >= 2.2 && (m.testFiles === 0 || (m.adversarialTestSignals < 4 && testRatio < 0.35));

      let intentDeficit = 1.0;
      if (!hasSpecCard && !m.hasLocalDoc) intentDeficit += 0.35;
      else if (!hasSpecCard) intentDeficit += 0.18;
      if (lowAdversarialTests) intentDeficit += 0.25;

      // Ledger Git-Tree Drift check
      let ledgerStatus = 'UNCALIBRATED';
      let driftDetail = null;
      let driftFactor = 1.0;

      if (ledgerEntry && ledgerEntry.treeSha) {
        const curTree = runGit(repo.dir, ['rev-parse', `HEAD:${pkgPath}`]);
        if (curTree && curTree === ledgerEntry.treeSha) {
          ledgerStatus = 'CALIBRATED';
          driftFactor = 0.22;
        } else if (curTree) {
          ledgerStatus = 'DRIFTED';
          driftFactor = 1.35;
          const shortStat = runGit(repo.dir, ['diff', '--shortstat', `${ledgerEntry.commitSha}..HEAD`, '--', pkgPath]);
          const commitsSinceRaw = runGit(repo.dir, ['rev-list', '--count', `${ledgerEntry.commitSha}..HEAD`, '--', pkgPath]);
          driftDetail = {
            calibratedAt: ledgerEntry.calibratedAt,
            sinceCommit: ledgerEntry.commitSha.slice(0, 8),
            commitsSince: Number(commitsSinceRaw) || 1,
            diffStat: shortStat || 'tree changed',
          };
        }
      }

      let postFreezeCreep = ledgerStatus === 'DRIFTED';
      if (!postFreezeCreep && NEKTAR_THESIS_ROLES.FROZEN_OFF_THESIS.has(ledgerKey)) {
        const committedAfterFreeze = freezeEpochTs > 0 && (churn.lastTs || 0) > freezeEpochTs;
        const dirtyFrozenTree = runGit(repo.dir, ['status', '--porcelain', '--', pkgPath]).length > 0;
        postFreezeCreep = committedAfterFreeze || dirtyFrozenTree;
      }
      const thesis = classifyThesisRole(
        repo.name,
        pkgPath,
        mappedSpec?.tier || null,
        postFreezeCreep
      );
      const rawCdi = Number(
        (blast.weight * (cognitiveLoad + churnVelocity) * intentDeficit * driftFactor).toFixed(1)
      );
      const cdi = Number((rawCdi * thesis.multiplier).toFixed(1));

      allHotspots.push({
        id: ledgerKey,
        repo: repo.name,
        path: pkgPath,
        cdi,
        rawCdi,
        thesisRole: thesis.role,
        blastTier: blast.tier,
        blastWeight: blast.weight,
        blastReason: blast.reason,
        ledgerStatus,
        specCards: Array.from(matchedSpecCards),
        driftDetail,
        metrics: {
          prodLoc: m.prodLoc,
          testLoc: m.testLoc,
          prodFiles: m.prodFiles,
          maxFile: `${m.maxFileName} (${m.maxFileLoc} LOC)`,
          cognitiveLoad,
          concurrencyOps: m.concurrencyOps,
          txStateOps: m.txStateOps,
          silentIgnoreOps: m.silentIgnoreOps,
          magicThresholds: m.magicThresholds,
          churnCommits: churn.commits,
          churnLinesChanged: churnChanged,
          churnVelocity,
          hasSpecCard,
          lowAdversarialTests,
          adversarialTestSignals: m.adversarialTestSignals,
        },
      });
    }
  }

  allHotspots.sort((a, b) => b.cdi - a.cdi);
  burstCommits.sort((a, b) => b.linesAdded + b.linesDeleted - (a.linesAdded + a.linesDeleted));

  return {
    scannedAt: new Date().toISOString(),
    windowDays: opts.days,
    reposScanned: repos.map((r) => r.name),
    totalPackagesScored: allHotspots.length,
    calibratedCount: allHotspots.filter((h) => h.ledgerStatus === 'CALIBRATED').length,
    driftedCount: allHotspots.filter((h) => h.ledgerStatus === 'DRIFTED').length,
    topHotspots: allHotspots.slice(0, opts.top),
    verificationTheaterCandidates: allHotspots
      .filter((h) => h.metrics.lowAdversarialTests && h.blastWeight >= 2.2)
      .slice(0, 8)
      .map((h) => ({
        id: h.id,
        blastTier: h.blastTier,
        prodLoc: h.metrics.prodLoc,
        testLoc: h.metrics.testLoc,
        adversarialTestSignals: h.metrics.adversarialTestSignals,
      })),
    recentHighVelocityBursts: burstCommits.slice(0, 10),
    harnessAudit: repoAudits,
  };
}

function main() {
  const opts = parseArgs(process.argv);
  const repos = discoverRepos(opts.rootDir, opts.withSiblings);
  const ledgerPath = path.join(opts.rootDir, '.agents', 'comprehension-ledger.json');

  if (opts.recordPath) {
    recordCalibration(opts, repos, ledgerPath);
    return;
  }

  const ledger = loadLedger(ledgerPath);
  const report = computeHotspots(repos, ledger, opts);
  console.log(JSON.stringify(report, null, 2));
}

main();
