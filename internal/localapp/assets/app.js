import { renderLiveView } from "./live_hub.js";
import { renderMemoryView } from "./memory_view.js";
import { renderLawView } from "./law_view.js";
import { renderProofsView, renderOverflowView } from "./proofs_market.js";

function resolveBootConfig() {
  const injected = window.__NEKTAR_BOOT__ || {};
  let session = injected.session || "";
  let initialTab = injected.initialSheet || "";
  if (window.location.hash && window.location.hash.length > 1) {
    const params = new URLSearchParams(window.location.hash.slice(1));
    if (params.get("s")) session = params.get("s");
    if (params.get("tab")) initialTab = params.get("tab");
    try {
      window.history.replaceState(null, "", window.location.pathname + window.location.search);
    } catch {}
  }
  return { session, initialTab };
}

const boot = resolveBootConfig();

export const state = {
  host: {},
  judge: { online: false },
  memory: { online: false },
  wallet: { summary: {}, payments: [], selling: [], mounts: [], hasPaidMounts: false },
  spaces: [],
  hygiene: {},
  defenseDigest: {},
  activeLaw: { activeLaw: [], authority: [] },
  doorsHall: { doors: {} },
  todos: [],
  clients: [],
  grants: {},
  escalations: [],
  ruleDrafts: [],
  undoQueue: [],
  accessLog: [],
  activeSpace: "personal",
  spaceUserSelected: false,
  activeTab: "live",
  overflowView: "",
  overflowSubtab: "",
  memoryOpts: {},
  lawOpts: {},
  lastPulseAgent: "",
  lastPulseAt: 0,
  lastPulseByAgent: {},
  lastPulseZoneAt: {},
  lastPulseLawAt: 0,
  lastPulseLawKind: "",
  liveEvents: [],
};

export function esc(val) {
  return String(val ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

export function formatSats(n) {
  return `${Number(n || 0).toLocaleString("en-US")} sats`;
}

export function formatAge(unixSecOrMs) {
  if (!unixSecOrMs) return "";
  const ms = unixSecOrMs > 1e11 ? unixSecOrMs : unixSecOrMs * 1000;
  const diff = Math.max(0, Math.floor((Date.now() - ms) / 1000));
  if (diff < 60) return `${diff}s`;
  if (diff < 3600) return `${Math.floor(diff / 60)}m`;
  if (diff < 86400) return `${Math.floor(diff / 3600)}h`;
  return `${Math.floor(diff / 86400)}d`;
}

export function groupSpaces(spaces, cwdSpace) {
  const pinned = [], projects = [], archive = [];
  const cwdLow = String(cwdSpace || "").toLowerCase();
  for (const sp of spaces || []) {
    const low = String(sp.repo || sp.name || "").toLowerCase();
    const st = String(sp.state || "active").toLowerCase();
    const isArch = low.startsWith("proof-") || st === "paused" || st === "archived";
    if ((cwdLow && low === cwdLow) || low === "personal") pinned.push(sp);
    else if (isArch) archive.push(sp);
    else projects.push(sp);
  }
  pinned.sort((a, b) => (String(a.repo || a.name).toLowerCase() === cwdLow ? -1 : 1));
  return { pinned, projects, archive };
}

function inlineFormat(s) {
  return esc(s)
    .replace(/\[🔒 SEALED LOCKED VAULT SPAN\]/g, `<span class="lock-chip">🔒 Sealed in Locked Vault</span>`)
    .replace(/\[SEALED IN LOCKED VAULT\]/g, `<span class="lock-chip">🔒 Sealed in Locked Vault</span>`)
    .replace(/\{\{NEKTAR_LOCK:[^}]+\}\}/g, `<span class="lock-chip">🔒 Sealed Locked Vault Span</span>`)
    .replace(/\{\{([A-Z0-9_]{3,})\}\}/g, `<span class="door-chip">🔑 {{$1}}</span>`)
    .replace(/`([^`]+)`/g, "<code>$1</code>")
    .replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>");
}

export function renderMarkdownSafe(raw) {
  const lines = String(raw || "").replace(/\r\n/g, "\n").split("\n");
  const out = [];
  let inCode = false, codeBuf = [];
  for (const line of lines) {
    if (line.trim().startsWith("```")) {
      if (inCode) { out.push(`<pre>${esc(codeBuf.join("\n"))}</pre>`); codeBuf = []; inCode = false; }
      else inCode = true;
      continue;
    }
    if (inCode) { codeBuf.push(line); continue; }
    const t = line.trim();
    if (!t) continue;
    if (t.startsWith("### ")) out.push(`<h3>${inlineFormat(t.slice(4))}</h3>`);
    else if (t.startsWith("## ")) out.push(`<h2>${inlineFormat(t.slice(3))}</h2>`);
    else if (t.startsWith("# ")) out.push(`<h1>${inlineFormat(t.slice(2))}</h1>`);
    else if (t.startsWith("- [x] ") || t.startsWith("- [X] ")) out.push(`<p>☑ <s>${inlineFormat(t.slice(6))}</s></p>`);
    else if (t.startsWith("- [ ] ")) out.push(`<p>☐ ${inlineFormat(t.slice(6))}</p>`);
    else if (t.startsWith("- ") || t.startsWith("* ")) out.push(`<p>• ${inlineFormat(t.slice(2))}</p>`);
    else if (t.startsWith("> [!LOCK]")) out.push(`<p><span class="lock-chip">🔒 [!LOCK] Vault Span</span> ${inlineFormat(t.slice(9))}</p>`);
    else if (t.startsWith("> ")) out.push(`<p class="section-sub">│ ${inlineFormat(t.slice(2))}</p>`);
    else if (t.startsWith("::")) out.push(`<p><code class="mono">${esc(t)}</code></p>`);
    else out.push(`<p>${inlineFormat(line)}</p>`);
  }
  if (inCode && codeBuf.length) out.push(`<pre>${esc(codeBuf.join("\n"))}</pre>`);
  return `<div class="md-body">${out.join("\n")}</div>`;
}

export async function apiFetch(path, opts = {}) {
  const headers = Object.assign({}, opts.headers || {}, { "X-Nektar-App-Session": boot.session || "" });
  if (opts.body && typeof opts.body !== "string") {
    headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(opts.body);
  }
  const resp = await fetch(path, Object.assign({}, opts, { headers }));
  const text = await resp.text();
  let data = {};
  try { data = text ? JSON.parse(text) : {}; } catch { data = { raw: text }; }
  if (!resp.ok) {
    const err = new Error(data.error || data.reason || `HTTP ${resp.status}`);
    err.status = resp.status;
    err.data = data;
    throw err;
  }
  return data;
}

let toastTimer = null;
export function showToast(msg, isErr = false) {
  const el = document.getElementById("toast");
  if (!el) return;
  el.textContent = String(msg || "");
  el.className = isErr ? "toast err" : "toast";
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => el.classList.add("hidden"), 3400);
}

export function openModal(title, html, onMount) {
  document.getElementById("modal-title").textContent = title;
  const body = document.getElementById("modal-body");
  body.innerHTML = html;
  document.getElementById("modal-backdrop").classList.remove("hidden");
  if (onMount) onMount(body);
}

export function closeModal() {
  document.getElementById("modal-backdrop").classList.add("hidden");
  document.getElementById("modal-body").innerHTML = "";
}

async function safeGet(path, fallback = {}) {
  try { return await apiFetch(path); } catch { return fallback; }
}

export async function refreshAll() {
  const sp = state.activeSpace || "personal";
  const [host, jSt, wPay, escRes, draftRes, mHealth, spRes, hygRes, defRes, lawRes, doorsRes, tdRes, clRes, grRes, graceRes, accRes, roCandRes] =
    await Promise.all([
      safeGet("/api/host/state", {}),
      safeGet("/api/judge/v1/status", { offline: true }),
      safeGet("/api/judge/v1/wallet/payments?limit=30", {}),
      safeGet("/api/judge/v1/escalations", {}),
      safeGet("/api/judge/v1/rules/drafts?status=pending", { drafts: [] }),
      safeGet("/api/memory/v1/health", { offline: true }),
      safeGet("/api/memory/v1/spaces", {}),
      safeGet("/api/memory/v1/hygiene/summary", {}),
      safeGet(`/api/memory/v1/hygiene/defense-digest?space=${encodeURIComponent(sp)}`, {}),
      safeGet(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/active-law`, {}),
      safeGet(`/api/memory/v1/doors/${encodeURIComponent(sp)}`, {}),
      safeGet("/api/memory/v1/todos", {}),
      safeGet("/api/memory/v1/dock/clients", {}),
      safeGet("/api/memory/v1/dock/grants", {}),
      safeGet("/api/memory/v1/grace", {}),
      safeGet("/api/memory/v1/access-log?limit=200", {}),
      safeGet(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/ruled-out/candidates?limit=4`, {}),
    ]);

  state.host = host || {};
  state.judge = Object.assign({ online: !jSt.offline && Boolean(jSt.network || jSt.ok || jSt.identityPub) }, jSt);
  state.memory = Object.assign({ online: !mHealth.offline && Boolean(mHealth.ok) }, mHealth);
  state.wallet = {
    summary: wPay.summary || {},
    payments: wPay.payments || [],
    selling: wPay.selling || [],
    mounts: wPay.mounts || [],
    hasPaidMounts: Boolean(wPay.hasPaidMounts),
    lowAlertSats: Number(wPay.lowAlertSats || 0),
  };
  state.spaces = spRes.spaces || [];
  state.hygiene = hygRes.summary || hygRes || {};
  state.defenseDigest = defRes || {};
  state.activeLaw = lawRes || { activeLaw: [], authority: [] };
  state.doorsHall = (doorsRes && doorsRes.hall) || { doors: {} };
  state.todos = tdRes.todos || [];
  state.clients = clRes.clients || [];
  state.grants = grRes.grants || {};
  state.escalations = (escRes.escalations || []).filter((e) => !e.status || e.status === "pending");
  state.ruleDrafts = (draftRes.drafts || []).filter((d) => !d.status || d.status === "pending");
  state.undoQueue = graceRes.items || graceRes.pending || [];
  state.accessLog = accRes.entries || accRes.records || [];
  state.ruledOutCandidates = roCandRes.candidates || [];

  if (!state.spaceUserSelected) {
    const cwdSp = state.host.cwdSpace || "personal";
    const match = state.spaces.find((s) => String(s.repo || s.name).toLowerCase() === cwdSp.toLowerCase());
    state.activeSpace = match ? (match.repo || match.name) : cwdSp;
  }

  renderShellChrome();
  renderCurrentView(false);
}

function renderShellChrome() {
  const online = state.judge.online && state.memory.online;
  const partial = state.judge.online || state.memory.online;
  const dot = document.getElementById("status-dot");
  dot.className = "dot " + (state.host.booting ? "dot-boot" : online ? "dot-ok" : partial ? "dot-warn" : "dot-bad");
  document.getElementById("power-label").textContent = partial ? "Stop Nektar" : "Start Nektar";

  const h = state.hygiene || {};
  const totalFrags = Number(h.publicNotes || 0) + Number(h.workingMemoryNotes || 0) + Number(h.lockedVaultNotes || 0);
  const curSpObj = (state.spaces || []).find((s) => (s.repo || s.name) === state.activeSpace);
  const spFrags = curSpObj && typeof curSpObj.noteCount === "number" ? curSpObj.noteCount : totalFrags;
  const bBadge = document.getElementById("badge-memory");
  if (spFrags > 0) {
    bBadge.textContent = String(spFrags);
    bBadge.title = `${spFrags} note(s) in ${state.activeSpace || "this space"} (${totalFrags} total)`;
    bBadge.classList.remove("hidden");
  } else bBadge.classList.add("hidden");

  const lawCnt = ((state.activeLaw && state.activeLaw.activeLaw) || []).length + (state.ruleDrafts || []).length;
  const lBadge = document.getElementById("badge-law");
  if (lawCnt > 0) { lBadge.textContent = String(lawCnt); lBadge.classList.remove("hidden"); }
  else lBadge.classList.add("hidden");

  const activeOracles = (state.wallet.selling || []).length + (state.wallet.mounts || []).filter((m) => m.enabled).length;
  document.getElementById("oracle-live-dot").classList.toggle("hidden", activeOracles === 0);
  document.getElementById("oracle-menu-pill").classList.toggle("hidden", activeOracles === 0);

  const banner = document.getElementById("engine-banner");
  if (online) {
    banner.classList.add("hidden");
  } else {
    banner.classList.remove("hidden");
    banner.innerHTML = state.host.booting
      ? `<span>Starting local Memory &amp; Active Law engines…</span>`
      : `<span>${esc(state.host.bootError || "Local engines stopped")}</span><button id="banner-start-btn" class="primary-btn sm" type="button">Start Nektar</button>`;
    const sb = banner.querySelector("#banner-start-btn");
    if (sb) sb.onclick = startEngines;
  }

  const sel = document.getElementById("space-select");
  const { pinned, projects, archive } = groupSpaces(state.spaces, state.host.cwdSpace);
  const optHTML = [];
  const pushOpt = (sp) => {
    const name = String(sp.repo || sp.name || "");
    const star = name === state.host.cwdSpace ? " ★" : "";
    optHTML.push(`<option value="${esc(name)}"${name === state.activeSpace ? " selected" : ""}>${esc(name)}${star}</option>`);
  };
  if (pinned.length) pinned.forEach(pushOpt);
  else optHTML.push(`<option value="${esc(state.activeSpace)}" selected>${esc(state.activeSpace)}</option>`);
  if (projects.length) { optHTML.push(`<optgroup label="Projects">`); projects.forEach(pushOpt); optHTML.push(`</optgroup>`); }
  if (archive.length) { optHTML.push(`<optgroup label="Archive">`); archive.forEach(pushOpt); optHTML.push(`</optgroup>`); }
  sel.innerHTML = optHTML.join("");
}

function renderCurrentView(forceInteractiveReset = false) {
  const activeTag = document.activeElement ? document.activeElement.tagName : "";
  if (!forceInteractiveReset && (activeTag === "INPUT" || activeTag === "TEXTAREA" || activeTag === "SELECT")) {
    return;
  }
  const views = ["live", "memory", "law", "proofs", "overflow"];
  for (const v of views) {
    const sec = document.getElementById(`view-${v}`);
    if (sec) sec.classList.toggle("hidden", (state.overflowView ? "overflow" : state.activeTab) !== v);
  }
  document.querySelectorAll(".pill-tab").forEach((b) => {
    b.classList.toggle("on", !state.overflowView && b.dataset.tab === state.activeTab);
  });

  if (state.overflowView) {
    renderOverflowView();
    return;
  }
  switch (state.activeTab) {
    case "memory":
      renderMemoryView(state.memoryOpts);
      state.memoryOpts = {};
      break;
    case "law":
      renderLawView(state.lawOpts);
      state.lawOpts = {};
      break;
    case "proofs":
      renderProofsView();
      break;
    default:
      renderLiveView();
  }
}

export function switchTab(tab, opts = {}) {
  const map = { now: "live", live: "live", memory: "memory", brain: "memory", rules: "law", law: "law", receipts: "proofs", proofs: "proofs" };
  if (tab === "agents" || tab === "market" || tab === "sell" || tab === "oracles" || tab === "settings") {
    openOverflowView(tab === "market" || tab === "sell" ? "oracles" : tab, opts);
    return;
  }
  state.overflowView = "";
  state.activeTab = map[tab] || "live";
  if (state.activeTab === "memory") state.memoryOpts = opts;
  if (state.activeTab === "law") state.lawOpts = opts;
  renderCurrentView(true);
}

export function openOverflowView(kind, opts = {}) {
  state.overflowView = kind;
  state.overflowSubtab = opts.subtab || "";
  renderCurrentView(true);
}

export async function startEngines() {
  try {
    showToast("Starting Memory & Active Law…");
    await apiFetch("/api/host/start-engines", { method: "POST", body: {} });
    await refreshAll();
  } catch (e) { showToast(e.message, true); }
}

/* ---------------- + FRAGMENT MODAL (100% FRAGMENT-FIRST, ZERO FILE PATHS) ---------------- */
export function openNewFragmentModal(opts = {}) {
  const sp = opts.space || state.activeSpace || "personal";
  const supSeq = Number(opts.supersedes || 0);
  const initText = opts.initialText || "";
  openModal(
    supSeq > 0 ? `Supersede Fragment ${sp}#${supSeq}` : `New Memory Fragment · ${sp}`,
    `<form id="frag-create-form" class="form-stack">
      <div class="mid-grid">
        <div>
          <label class="field-label">Access Zone</label>
          <select id="fc-zone" class="select-input">
            <option value="working_memory" selected>Working Memory (shared across local agents)</option>
            <option value="public">Public (safe for Memory-Packs &amp; Oracles)</option>
            <option value="locked_vault">Locked Vault (hidden from search &amp; exports)</option>
          </select>
        </div>
        <div>
          <label class="field-label">Domain Lattice Tag</label>
          <input id="fc-domain" class="text-input mono" type="text" value="${esc(opts.domain || "default")}" placeholder="default, auth, billing, infra…">
        </div>
      </div>
      <div>
        <div class="section-head" style="margin-bottom:5px">
          <label class="field-label" style="margin:0">Fragment Markdown (wrap secrets in <code>&gt; [!LOCK]</code>)</label>
          <div class="seg-control">
            <button type="button" class="seg-btn active" data-fc-mode="write">Write</button>
            <button type="button" class="seg-btn" data-fc-mode="preview">.md Preview</button>
          </div>
        </div>
        <textarea id="fc-text" class="textarea-input" required placeholder="::DECIDE @auth{choice: &quot;passkeys&quot;, why: &quot;phishing-resistant&quot;}&#10;&#10;> [!LOCK]&#10;> RECOVERY_PIN=9941-2208">${esc(initText)}</textarea>
        <div id="fc-md-preview" class="card hidden" style="min-height:118px;max-height:220px;overflow-y:auto"></div>
      </div>
      <div id="fc-dryrun-out" class="banner banner-info hidden"></div>
      <div style="display:flex;justify-content:space-between;gap:8px;flex-wrap:wrap">
        <button type="button" class="ghost-btn sm" id="fc-dryrun-btn">Preview Protection (Dry-Run)</button>
        <div style="display:flex;gap:8px">
          <button type="button" class="ghost-btn sm" id="fc-cancel">Cancel</button>
          <button type="submit" class="primary-btn sm">${supSeq > 0 ? `Commit Superseding Fragment` : `Commit Fragment`}</button>
        </div>
      </div>
    </form>`,
    (root) => {
      root.querySelector("#fc-cancel").onclick = closeModal;
      const ta = root.querySelector("#fc-text");
      const pv = root.querySelector("#fc-md-preview");
      root.querySelectorAll("[data-fc-mode]").forEach((btn) => {
        btn.onclick = () => {
          root.querySelectorAll("[data-fc-mode]").forEach((b) => b.classList.toggle("active", b === btn));
          const isPrev = btn.dataset.fcMode === "preview";
          ta.classList.toggle("hidden", isPrev);
          pv.classList.toggle("hidden", !isPrev);
          if (isPrev) pv.innerHTML = renderMarkdownSafe(ta.value);
        };
      });
      const buildPayload = (dryRun) => {
        const zone = root.querySelector("#fc-zone").value;
        return {
          space: sp,
          domain: root.querySelector("#fc-domain").value.trim() || "default",
          text: ta.value.trim(),
          public: zone === "public",
          level: zone === "public" ? 0 : zone === "locked_vault" ? 80 : 25,
          supersedes: supSeq > 0 ? supSeq : undefined,
          clientId: "owner",
          dryRun,
        };
      };
      root.querySelector("#fc-dryrun-btn").onclick = async () => {
        const out = root.querySelector("#fc-dryrun-out");
        if (!ta.value.trim()) return;
        out.classList.remove("hidden");
        out.textContent = "Simulating protection checks (0 DB writes)…";
        try {
          const r = await apiFetch("/api/memory/v1/remember", { method: "POST", body: buildPayload(true) });
          const doors = (r.secretDoorPlaceholders || []).join(", ") || "none";
          out.innerHTML = `<div>
            <span class="pill ${r.ok ? "pill-ok" : "pill-bad"}">${esc(r.policyVerdict || "PROVEN")}</span>
            <strong>Zero-Write Preview:</strong> ${Number(r.lockedSpansSiphoned || 0)} <code>[!LOCK]</code> span(s) sealed · Secret Doors: <code>${esc(doors)}</code> · ${Number(r.compiledFactAtoms?.length || 0)} fact atom(s)${r.authorityConflictSeq ? ` · <span class="pill pill-warn">Conflicts #${r.authorityConflictSeq}</span>` : ""}
            ${r.policyError ? `<div class="section-sub" style="color:var(--bad)">${esc(r.policyError)}</div>` : ""}
          </div>`;
        } catch (e) {
          out.textContent = e.message;
        }
      };
      root.querySelector("#frag-create-form").onsubmit = async (ev) => {
        ev.preventDefault();
        if (!ta.value.trim()) return;
        try {
          const res = await apiFetch("/api/memory/v1/remember", { method: "POST", body: buildPayload(false) });
          closeModal();
          showToast(`Committed fragment ${sp}#${res.seq}`);
          await refreshAll();
          if (state.activeTab === "memory") renderMemoryView({ selectSeq: res.seq });
        } catch (e) { showToast(e.message, true); }
      };
    }
  );
}

export function openNewRuledOutModal(opts = {}) {
  const sp = opts.space || state.activeSpace || "personal";
  openModal(
    `Rule Out a Dead End · ${sp}`,
    `<form id="ro-form" class="form-stack">
      <div class="section-sub">Stops future AI sessions from re-suggesting something you already rejected. Saved as a plain-English warning by default.</div>
      <div>
        <label class="field-label">What we ruled out</label>
        <input id="ro-rejected" class="text-input" required type="text" value="${esc(opts.rejected || "")}" placeholder="e.g. Redis cache for billing retries">
      </div>
      <div>
        <label class="field-label">Why</label>
        <input id="ro-reason" class="text-input" required type="text" value="${esc(opts.reason || "")}" placeholder="e.g. caused double charges on restart">
      </div>
      <div>
        <label class="field-label">Use instead (optional)</label>
        <input id="ro-instead" class="text-input" type="text" value="${esc(opts.useInstead || "")}" placeholder="e.g. SQLite WAL queue">
      </div>
      <label class="section-sub" style="display:flex;align-items:center;gap:8px;cursor:pointer">
        <input id="ro-all" type="checkbox"${opts.allProjects ? " checked" : ""}>
        Apply across <strong>all projects</strong> (Personal Space)
      </label>
      <label class="section-sub" style="display:flex;align-items:center;gap:8px;cursor:pointer">
        <input id="ro-gate" type="checkbox">
        Also enforce in <code>nektar gate</code> (hard-blocks matching tool calls outside the AI)
      </label>
      <div style="display:flex;justify-content:flex-end;gap:8px;padding-top:4px">
        <button type="button" class="ghost-btn sm" id="ro-cancel">Cancel</button>
        <button type="submit" class="primary-btn sm">Save Ruled Out</button>
      </div>
    </form>`,
    (root) => {
      root.querySelector("#ro-cancel").onclick = closeModal;
      root.querySelector("#ro-form").onsubmit = async (ev) => {
        ev.preventDefault();
        try {
          const allProjects = root.querySelector("#ro-all").checked;
          const res = await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/ruled-out`, {
            method: "POST",
            body: {
              space: sp,
              allProjects,
              rejected: root.querySelector("#ro-rejected").value.trim(),
              reason: root.querySelector("#ro-reason").value.trim(),
              useInstead: root.querySelector("#ro-instead").value.trim(),
              enforceGate: root.querySelector("#ro-gate").checked,
            },
          });
          closeModal();
          const label = res.card?.enforcedGate ? "Saved & enforced in gate" : "Saved Ruled Out card";
          showToast(`${label} (${res.card?.space || sp}#${res.card?.seq || ""})`);
          await refreshAll();
          if (state.activeTab === "memory") renderMemoryView({ selectSeq: res.card?.seq });
        } catch (e) { showToast(e.message, true); }
      };
    }
  );
}

/* ---------------- PROMOTE FRAGMENT TO ACTIVE LAW MODAL ---------------- */
export function openPromoteToLawModal(space, seq, previewText = "") {
  openModal(
    `Promote Fragment ${space}#${seq} to Active Law`,
    `<form id="prom-law-form" class="form-stack">
      <div class="banner banner-info">
        <span><strong>Mechanical Enforcement (Not an Invitation):</strong> Compiles fragment <code>${esc(space)}#${seq}</code> into base Public-zone Mangle rules enforced <strong>outside the LLM</strong> by <code>nektar gate</code> before any shell command or file edit executes.</span>
      </div>
      <div>
        <label class="field-label">Enforcement Gate Template</label>
        <select id="pl-tpl" class="select-input">
          <option value="auto">Auto-compile ::BOUNDARY / ::RULE declarations in fragment</option>
          <option value="forbid_cmd">Block shell command substring (PreToolUse exec)</option>
          <option value="forbid_write">Block file/module write target substring (PreToolUse write)</option>
          <option value="mangle">Custom stratified Mangle Horn clause</option>
        </select>
      </div>
      <div id="pl-pat-wrap">
        <label class="field-label">Command / Path Target Substring or Mangle Clause</label>
        <input id="pl-pat" class="text-input mono" type="text" placeholder="e.g. terraform destroy  or  migrations/">
      </div>
      ${previewText ? `<div class="section-sub">Backing fragment preview: <code>${esc(previewText.slice(0, 140))}</code></div>` : ""}
      <div style="display:flex;justify-content:flex-end;gap:8px">
        <button type="button" class="ghost-btn sm" id="pl-cancel">Cancel</button>
        <button type="submit" class="primary-btn sm">Compile &amp; Arm Active Law Gate</button>
      </div>
    </form>`,
    (root) => {
      root.querySelector("#pl-cancel").onclick = closeModal;
      root.querySelector("#prom-law-form").onsubmit = async (ev) => {
        ev.preventDefault();
        const templateKind = root.querySelector("#pl-tpl").value;
        const targetPattern = root.querySelector("#pl-pat").value.trim();
        try {
          const res = await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(space)}/active-law`, {
            method: "POST",
            body: { space, seq: Number(seq), templateKind, targetPattern },
          });
          closeModal();
          showToast(`Armed ${res.rules?.length || 1} Active Law gate(s) from ${space}#${seq}`);
          await refreshAll();
          switchTab("law");
        } catch (e) { showToast(e.message, true); }
      };
    }
  );
}

/* ---------------- MATERIALIZE .MD EXIT MODAL ---------------- */
export function openMaterializeExitModal(defaultSpace) {
  const sp = defaultSpace || state.activeSpace || "personal";
  openModal(
    `Materialize .md Exit · ${sp}`,
    `<form id="mat-exit-form" class="form-stack">
      <p class="section-sub">Zero vendor lock-in: reconstruct clean read-only <code>.md</code> files onto disk from your committed Memory Fragments. Locked Vault secrets remain sealed on device.</p>
      <div>
        <label class="field-label">Destination Directory (blank uses ~/Nektar-Markdown/${esc(sp)})</label>
        <input id="mat-outdir" class="text-input mono" type="text" placeholder="~/Nektar-Markdown/${esc(sp)}">
      </div>
      <div style="display:flex;justify-content:flex-end;gap:8px">
        <button type="button" class="ghost-btn sm" id="mat-cancel">Cancel</button>
        <button type="submit" class="primary-btn sm">Export Plain .md</button>
      </div>
    </form>`,
    (root) => {
      root.querySelector("#mat-cancel").onclick = closeModal;
      root.querySelector("#mat-exit-form").onsubmit = async (ev) => {
        ev.preventDefault();
        try {
          const r = await apiFetch("/api/host/export-md", {
            method: "POST",
            body: { space: sp, outDir: root.querySelector("#mat-outdir").value.trim() },
          });
          closeModal();
          showToast(r.detail || `Exported .md to ${r.outDir}`);
        } catch (e) { showToast(e.message, true); }
      };
    }
  );
}

/* ---------------- CTRL+K COMMAND & FRAGMENT JUMP PALETTE ---------------- */
function openCommandPalette() {
  const actions = [
    { label: "Go to Live Hub", hint: "Alt+1", run: () => switchTab("live") },
    { label: "Browse Memory Fragments (Memory)", hint: "Alt+2", run: () => switchTab("memory") },
    { label: "Test Command Against Active Law", hint: "Alt+3", run: () => switchTab("law", { focusTest: true }) },
    { label: "Open Proof Card & Check Receipt", hint: "Alt+4", run: () => switchTab("proofs") },
    { label: "+ Commit New Memory Fragment", hint: "New", run: () => openNewFragmentModal() },
    { label: "Simulate 'View as Untrusted Webpage/DM'", hint: "Memory", run: () => switchTab("memory", { viewer: "untrusted" }) },
    { label: "Manage Connected Agents & Health", hint: "Agents", run: () => openOverflowView("agents") },
    { label: "Creator / Live BRC-105 Oracles", hint: "Oracles", run: () => openOverflowView("oracles") },
    { label: "Materialize .md Exit", hint: "Export", run: () => openMaterializeExitModal() },
    { label: "Settings & Appearance", hint: "Prefs", run: () => openOverflowView("settings") },
    ...state.spaces.slice(0, 12).map((s) => {
      const n = s.repo || s.name;
      return {
        label: `Switch Space → ${n}`,
        hint: "Space",
        run: () => { state.activeSpace = n; state.spaceUserSelected = true; refreshAll(); },
      };
    }),
  ];

  openModal(
    "Jump to Fragment, Space, or Action",
    `<div class="form-stack">
      <input id="cmdk-input" class="text-input" type="text" placeholder="Type #seq (e.g. #42), Space name, or command…" autocomplete="off">
      <div id="cmdk-list" class="stack-list" style="max-height:310px;overflow-y:auto"></div>
    </div>`,
    (root) => {
      const inp = root.querySelector("#cmdk-input");
      const list = root.querySelector("#cmdk-list");
      const renderList = () => {
        const q = inp.value.trim();
        const items = [];
        if (/^#?\d+$/.test(q)) {
          const seq = Number(q.replace("#", ""));
          items.push({
            label: `Open Fragment ${state.activeSpace}#${seq}`,
            hint: "Fragment",
            run: () => switchTab("memory", { selectSeq: seq }),
          });
        }
        const low = q.toLowerCase();
        for (const a of actions) {
          if (!low || a.label.toLowerCase().includes(low) || a.hint.toLowerCase().includes(low)) {
            items.push(a);
          }
        }
        list.innerHTML = items.slice(0, 12).map((it, idx) =>
          `<button type="button" class="list-row" style="width:100%;cursor:pointer;text-align:left;color:var(--ink)" data-cmdk-idx="${idx}">
            <span>${esc(it.label)}</span><span class="pill">${esc(it.hint)}</span>
          </button>`
        ).join("");
        list.querySelectorAll("[data-cmdk-idx]").forEach((btn) => {
          btn.onclick = () => { closeModal(); items[Number(btn.dataset.cmdkIdx)].run(); };
        });
      };
      inp.oninput = renderList;
      inp.onkeydown = (e) => {
        if (e.key === "Enter") {
          const first = list.querySelector("[data-cmdk-idx]");
          if (first) first.click();
        }
      };
      renderList();
      setTimeout(() => inp.focus(), 20);
    }
  );
}

/* ---------------- THEME (ESPRESSO & HONEY DARK BY DEFAULT) ---------------- */
export function getThemePref() {
  return localStorage.getItem("nektar.theme.v2") || "dark";
}

export function applyTheme(pref) {
  localStorage.setItem("nektar.theme.v2", pref);
  const sysDark = window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;
  document.documentElement.dataset.theme = pref === "auto" ? (sysDark ? "dark" : "light") : pref;
}

function normalizeAgentKey(raw) {
  const s = String(raw || "").toLowerCase().trim();
  if (["claude", "claude-code", "claudecode"].includes(s)) return "claude";
  if (["codex", "codex-cli", "codexcli"].includes(s)) return "codex";
  if (["gemini", "gemini-cli", "geminicli"].includes(s)) return "gemini";
  if (["antigravity", "agy"].includes(s)) return "antigravity";
  if (["hermes", "hermes-agent", "hermesagent"].includes(s)) return "hermes";
  if (["openclaw", "open-claw", "open_claw", "openbot", "open-bot", "open_bot"].includes(s)) return "openclaw";
  return s;
}

function recordIncomingLiveEvent(source, raw) {
  const topic = String(raw.topic || source || "");
  if (topic === "connected" || topic === "keepalive") return false;
  const p = (raw.payload && typeof raw.payload === "object") ? raw.payload : raw;
  const now = Date.now();
  const ts = Number(p.atUnix || raw.atUnix || 0) > 0
    ? Number(p.atUnix || raw.atUnix) * 1000
    : (Number(raw.ts || 0) > 0 ? Number(raw.ts) * 1000 : now);
  const rawAgent = p.agent || p.client || p.actor || raw.agent || raw.client || (source === "judge" ? "judge" : "");
  const agKey = normalizeAgentKey(rawAgent);

  if (agKey) {
    state.lastPulseAgent = agKey;
    state.lastPulseAt = now;
    state.lastPulseByAgent[agKey] = now;
  }
  const tier = p.derivedTier !== undefined ? Number(p.derivedTier) : (raw.tier !== undefined ? Number(raw.tier) : NaN);
  const kindLow = String(raw.kind || p.verdict || p.decision || p.op || "").toLowerCase();
  const topicLow = topic.toLowerCase();
  let zone = "";
  if (kindLow === "unseal" || topicLow.includes("vault") || topicLow.includes("door") || (!Number.isNaN(tier) && tier >= 80)) {
    zone = "Locked Vault";
  } else if (kindLow === "export" || topicLow.includes("public") || (!Number.isNaN(tier) && tier === 0 && !topicLow.startsWith("adjudication:"))) {
    zone = "Public";
  } else if (topicLow.startsWith("shard:") || source === "memory") {
    zone = "Working Memory";
  }
  if (zone) state.lastPulseZoneAt[zone] = now;
  const rawBadge = String(p.verdict || p.decision || p.op || raw.kind || source || "EVENT").toUpperCase();
  if (rawBadge === "DENIED" || rawBadge === "BLOCKED" || rawBadge === "BLOCK") {
    state.lastPulseLawAt = now;
    state.lastPulseLawKind = "deny";
  } else if (zone === "Locked Vault") {
    state.lastPulseLawAt = now;
    state.lastPulseLawKind = "vault";
  } else if (source === "gate" || source === "judge" || topicLow.startsWith("adjudication:") || topicLow.startsWith("policy:") || topicLow.includes("brc181")) {
    state.lastPulseLawAt = now;
    state.lastPulseLawKind = "allow";
  }

  let badge = rawBadge;
  if (badge === "ALLOW" || badge === "ALLOWED") badge = "PROVEN";
  if (badge === "BLOCK") badge = "BLOCKED";
  if (topicLow.includes("escalation_created")) badge = "ESCALATED";
  const shard = p.shard || p.ruleSpace || p.space || "";
  const label = p.why || (shard ? `${shard}${p.toolClass ? ` · ${p.toolClass}` : ""}` : topic || source);
  const evKey = `${source}|${raw.seq || 0}|${ts}|${agKey}|${badge}|${label}`;
  if (state.liveEvents.some((e) => e.key === evKey)) return true;

  state.liveEvents.unshift({
    key: evKey,
    source,
    ts,
    agent: agKey || source,
    zone,
    badge,
    label,
    topic,
    receipt: p.receipt || "",
  });
  if (state.liveEvents.length > 200) state.liveEvents.length = 200;
  return true;
}

let sseRefreshTimer = null;
function scheduleSSERefresh() {
  clearTimeout(sseRefreshTimer);
  sseRefreshTimer = setTimeout(() => { refreshAll(); }, 220);
}

function connectSSEStream(url, source) {
  try {
    const es = new EventSource(url);
    es.onmessage = (ev) => {
      try {
        const d = JSON.parse(ev.data || "{}");
        if (!recordIncomingLiveEvent(source, d)) return;
      } catch {
        return;
      }
      if (state.activeTab === "live") renderCurrentView(false);
      scheduleSSERefresh();
    };
  } catch {}
}

function connectSSE() {
  const s = encodeURIComponent(boot.session || "");
  connectSSEStream(`/api/host/memory-events?s=${s}`, "memory");
  connectSSEStream(`/api/host/judge-events?s=${s}`, "judge");
  connectSSEStream(`/api/host/gate-events?s=${s}`, "gate");
}

function bindShellEvents() {
  const closeMenus = () => document.getElementById("more-menu").classList.add("hidden");
  document.addEventListener("click", closeMenus);

  document.getElementById("home-brand-btn").onclick = () => switchTab("live");
  document.querySelectorAll(".pill-tab").forEach((btn) => {
    btn.onclick = () => switchTab(btn.dataset.tab);
  });
  document.getElementById("space-select").onchange = (e) => {
    state.activeSpace = e.target.value;
    state.spaceUserSelected = true;
    refreshAll();
  };
  document.getElementById("cmdk-btn").onclick = openCommandPalette;
  document.getElementById("new-fragment-btn").onclick = () => openNewFragmentModal();

  document.getElementById("more-menu-btn").onclick = (ev) => {
    ev.stopPropagation();
    document.getElementById("more-menu").classList.toggle("hidden");
  };
  document.querySelectorAll("[data-overflow]").forEach((btn) => {
    btn.onclick = () => { closeMenus(); openOverflowView(btn.dataset.overflow); };
  });
  document.getElementById("menu-materialize-btn").onclick = () => {
    closeMenus();
    openMaterializeExitModal();
  };
  document.getElementById("power-btn").onclick = async () => {
    closeMenus();
    if (state.judge.online || state.memory.online) {
      await apiFetch("/api/host/stop-engines", { method: "POST", body: {} });
    } else {
      await startEngines();
    }
  };
  document.getElementById("modal-close").onclick = closeModal;

  document.addEventListener("keydown", (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
      e.preventDefault();
      openCommandPalette();
    } else if (e.altKey && ["1", "2", "3", "4"].includes(e.key)) {
      e.preventDefault();
      switchTab(["live", "memory", "law", "proofs"][Number(e.key) - 1]);
    } else if (e.key === "Escape") {
      closeModal();
      closeMenus();
    }
  });
}

applyTheme(getThemePref());
bindShellEvents();
refreshAll().then(() => { if (boot.initialTab) switchTab(boot.initialTab); });
connectSSE();
setInterval(refreshAll, 5000);
