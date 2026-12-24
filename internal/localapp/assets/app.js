import { openSheet, refreshActiveSheet } from "./sheets.js";

const boot = window.__NEKTAR_BOOT__ || { session: "", initialSheet: "" };

export const state = {
  host: {},
  judge: { online: false },
  memory: { online: false },
  wallet: { summary: {}, payments: [], selling: [], mounts: [], hasPaidMounts: false },
  spaces: [],
  hygiene: {},
  impact: {},
  todos: [],
  clients: [],
  grants: {},
  escalations: [],
  undoQueue: [],
  accessLog: [],
  doctor: { checks: [] },
  liveEvents: [],
  activeSpace: "personal",
  spaceUserSelected: false,
  activeSheet: "",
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
  const num = Number(n || 0);
  return `${num.toLocaleString("en-US")} sats`;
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

export function isArchiveOrSystemSpace(sp) {
  const name = String(sp.repo || sp.name || "").toLowerCase();
  const st = String(sp.state || "active").toLowerCase();
  const notes = Number(sp.noteCount ?? 0);
  return name.startsWith("proof-") || st === "paused" || st === "archived" || notes === 0;
}

export function groupSpaces(spaces, cwdSpace) {
  const pinned = [];
  const projects = [];
  const archive = [];
  const cwdLow = String(cwdSpace || "").toLowerCase();
  for (const sp of spaces || []) {
    const name = String(sp.repo || sp.name || "");
    const low = name.toLowerCase();
    if ((cwdLow && low === cwdLow) || low === "personal") {
      pinned.push(sp);
    } else if (isArchiveOrSystemSpace(sp)) {
      archive.push(sp);
    } else {
      projects.push(sp);
    }
  }
  pinned.sort((a, b) => (String(a.repo).toLowerCase() === cwdLow ? -1 : 1));
  return { pinned, projects, archive };
}

export function renderMarkdownSafe(raw) {
  const clean = String(raw || "").replace(/\r\n/g, "\n");
  const lines = clean.split("\n");
  const out = [];
  let inCode = false;
  let codeBuf = [];
  for (const line of lines) {
    if (line.trim().startsWith("```")) {
      if (inCode) {
        out.push(`<pre>${esc(codeBuf.join("\n"))}</pre>`);
        codeBuf = [];
        inCode = false;
      } else {
        inCode = true;
      }
      continue;
    }
    if (inCode) {
      codeBuf.push(line);
      continue;
    }
    const t = line.trim();
    if (!t) {
      out.push("");
      continue;
    }
    if (t.startsWith("### ")) out.push(`<h3>${inlineFormat(t.slice(4))}</h3>`);
    else if (t.startsWith("## ")) out.push(`<h2>${inlineFormat(t.slice(3))}</h2>`);
    else if (t.startsWith("# ")) out.push(`<h1>${inlineFormat(t.slice(2))}</h1>`);
    else if (t.startsWith("- [x] ") || t.startsWith("- [X] ")) out.push(`<p>☑ <s>${inlineFormat(t.slice(6))}</s></p>`);
    else if (t.startsWith("- [ ] ")) out.push(`<p>☐ ${inlineFormat(t.slice(6))}</p>`);
    else if (t.startsWith("- ") || t.startsWith("* ")) out.push(`<p>• ${inlineFormat(t.slice(2))}</p>`);
    else if (t.startsWith("> ")) out.push(`<p class="section-sub">│ ${inlineFormat(t.slice(2))}</p>`);
    else out.push(`<p>${inlineFormat(line)}</p>`);
  }
  if (inCode && codeBuf.length) out.push(`<pre>${esc(codeBuf.join("\n"))}</pre>`);
  return `<div class="md-body">${out.join("\n")}</div>`;
}

function inlineFormat(s) {
  return esc(s)
    .replace(/`([^`]+)`/g, "<code>$1</code>")
    .replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>");
}

export async function apiFetch(path, opts = {}) {
  const headers = Object.assign({}, opts.headers || {}, {
    "X-Nektar-App-Session": boot.session || "",
  });
  if (opts.body && typeof opts.body !== "string") {
    headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(opts.body);
  }
  const resp = await fetch(path, Object.assign({}, opts, { headers }));
  const text = await resp.text();
  let data = {};
  try {
    data = text ? JSON.parse(text) : {};
  } catch {
    data = { raw: text };
  }
  if (!resp.ok) {
    const msg = data.error || data.reason || `HTTP ${resp.status}`;
    const err = new Error(msg);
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
  toastTimer = setTimeout(() => el.classList.add("hidden"), 4200);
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
  try {
    return await apiFetch(path);
  } catch {
    return fallback;
  }
}

export async function refreshAll() {
  const [host, jSt, wPay, escRes, mHealth, spRes, hygRes, impRes, tdRes, clRes, grRes, graceRes, accRes] =
    await Promise.all([
      safeGet("/api/host/state", {}),
      safeGet("/api/judge/v1/status", { offline: true }),
      safeGet("/api/judge/v1/wallet/payments?limit=30", {}),
      safeGet("/api/judge/v1/escalations", {}),
      safeGet("/api/memory/v1/health", { offline: true }),
      safeGet("/api/memory/v1/spaces", {}),
      safeGet("/api/memory/v1/hygiene/summary", {}),
      safeGet("/api/memory/v1/stats/impact", {}),
      safeGet("/api/memory/v1/todos", {}),
      safeGet("/api/memory/v1/dock/clients", {}),
      safeGet("/api/memory/v1/dock/grants", {}),
      safeGet("/api/memory/v1/grace", {}),
      safeGet("/api/memory/v1/access-log?limit=12", {}),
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
    activeWallet: Boolean(wPay.activeWallet),
  };
  state.spaces = spRes.spaces || [];
  state.hygiene = hygRes.summary || {};
  state.impact = impRes || {};
  state.todos = tdRes.todos || [];
  state.clients = clRes.clients || [];
  state.grants = grRes.grants || {};
  state.escalations = (escRes.escalations || []).filter((e) => !e.status || e.status === "pending");
  state.undoQueue = graceRes.items || graceRes.pending || [];
  state.accessLog = accRes.entries || accRes.records || [];

  reconcileActiveSpace();
  renderControlPanel();
  refreshActiveSheet();
}

function reconcileActiveSpace() {
  const cwdSp = state.host.cwdSpace || "personal";
  if (!state.spaceUserSelected) {
    const match = state.spaces.find((s) => String(s.repo).toLowerCase() === cwdSp.toLowerCase());
    if (match) state.activeSpace = match.repo;
    else if (cwdSp) state.activeSpace = cwdSp;
  }
}

function renderControlPanel() {
  const bothOnline = state.judge.online && state.memory.online;
  const dot = document.getElementById("status-dot");
  dot.className = bothOnline ? "dot dot-ok" : state.host.booting ? "dot dot-boot" : "dot dot-bad";

  document.getElementById("version-badge").textContent = state.host.version ? `v${state.host.version}` : "";
  const badges = [];
  if (state.host.offline) badges.push(`<span class="pill pill-warn">OFFLINE</span>`);
  const net = String(state.judge.network || state.host.network || "").toUpperCase();
  if (net === "TESTNET" || net === "REGTEST") badges.push(`<span class="pill pill-warn">${esc(net)}</span>`);
  document.getElementById("env-badges").innerHTML = badges.join(" ");

  const powerBtn = document.getElementById("power-btn");
  powerBtn.textContent = bothOnline ? "Stop" : "Start";
  powerBtn.className = bothOnline ? "icon-btn danger-subtle" : "primary-btn sm";

  const banner = document.getElementById("engine-banner");
  if (state.host.booting) {
    banner.classList.remove("hidden");
    banner.innerHTML = `<span>Starting headless Brain &amp; Rules engines…</span>`;
  } else if (!bothOnline) {
    banner.classList.remove("hidden");
    banner.innerHTML = `<span>Local engines are stopped.</span><button id="banner-start-btn" class="primary-btn sm" type="button">Start Brain &amp; Rules</button>`;
    document.getElementById("banner-start-btn").onclick = startEngines;
  } else {
    banner.classList.add("hidden");
  }

  renderSpacePicker();
  renderCoreRows();
  renderNeedsYou();
  renderTodos();
  renderPulseAndToday();
  renderMarketBadge();
}

function renderSpacePicker() {
  const sel = document.getElementById("space-select");
  const { pinned, projects } = groupSpaces(state.spaces, state.host.cwdSpace);
  const opts = [];
  const seen = new Set();
  const pushOpt = (name, noteCount) => {
    if (!name || seen.has(name)) return;
    seen.add(name);
    const isCwd = String(name).toLowerCase() === String(state.host.cwdSpace || "").toLowerCase();
    const suffix = noteCount !== undefined ? ` (${noteCount})` : "";
    opts.push(`<option value="${esc(name)}" ${name === state.activeSpace ? "selected" : ""}>${esc(name)}${isCwd ? " ★" : ""}${suffix}</option>`);
  };
  pushOpt(state.host.cwdSpace || "personal");
  for (const s of pinned) pushOpt(s.repo, s.noteCount);
  for (const s of projects) pushOpt(s.repo, s.noteCount);
  if (!seen.has(state.activeSpace)) pushOpt(state.activeSpace);
  sel.innerHTML = opts.join("");
}

function renderCoreRows() {
  const mode = state.host.mode || "Guardrail";
  document.getElementById("mode-guardrail").classList.toggle("active", mode === "Guardrail");
  document.getElementById("mode-strict").classList.toggle("active", mode === "Strict");
  const armedCnt = (state.host.armedClients || []).length;
  document.getElementById("protection-summary").textContent = state.judge.online
    ? `${mode} · ${armedCnt || "baseline"} client hook(s) armed`
    : "Stopped";

  const hyg = state.hygiene || {};
  const totalNotes = Number(hyg.publicNotes || 0) + Number(hyg.workingMemoryNotes || 0) + Number(hyg.lockedVaultNotes || 0);
  const drifted = Number(hyg.driftedNotes || 0);
  const vault = Number(hyg.lockedVaultNotes || 0);
  document.getElementById("brain-summary").innerHTML = state.memory.online
    ? `<strong>${totalNotes}</strong> notes` +
      (drifted > 0 ? ` · <span class="warn-ink">${drifted} drifted</span>` : " · 0 drifted") +
      ` · <span class="zone-badge zone-vault">${vault} Locked Vault</span>`
    : "Stopped";

  const docked = (state.clients || []).filter((c) => c.docked || (state.host.armedClients || []).includes(c.id));
  const pillsEl = document.getElementById("agents-pills");
  if (!docked.length) {
    pillsEl.innerHTML = `<span class="section-sub">No agents connected yet — click Manage to wire Claude/Cursor/Hermes</span>`;
    return;
  }
  pillsEl.innerHTML = docked
    .slice(0, 5)
    .map((c) => {
      const g = state.grants[c.id];
      const scopeTag = g && g.spaces && g.spaces.length ? ` (${g.spaces.length} space)` : "";
      return `<span class="pill pill-ok">● ${esc(c.label || c.id)}${esc(scopeTag)}</span>`;
    })
    .join("");
}

function computeAlerts() {
  const alerts = [];
  const dis = state.host.dismissed || {};
  for (const e of state.escalations) {
    alerts.push({
      kind: "approval",
      id: e.id,
      title: e.summary || e.action || "Agent action waiting for approval",
      detail: `Space: ${e.space || state.activeSpace}`,
    });
  }
  for (const u of state.undoQueue) {
    alerts.push({
      kind: "undo",
      id: u.id,
      title: `Recent auto-save: ${u.preview || u.space}`,
      detail: `${u.remainingSec || ""}s left in 5-min pre-anchor undo window`,
    });
  }
  const drifted = Number(state.hygiene.driftedNotes || 0);
  if (drifted > 0 && dis["drifted"] !== `drifted:${drifted}`) {
    alerts.push({
      kind: "drifted",
      key: "drifted",
      fp: `drifted:${drifted}`,
      title: `${drifted} note(s) drifted after source code changed`,
      detail: "Review or pause outdated notes in Brain",
    });
  }
  const cutoff = Math.floor(Date.now() / 1000) - 86400;
  const recentBlocks = (state.host.gate || []).filter((g) => String(g.decision).toUpperCase() !== "ALLOWED" && g.atUnix >= cutoff);
  if (recentBlocks.length > 0 && dis["blocks24h"] !== `b:${recentBlocks.length}:${recentBlocks[0].atUnix}`) {
    alerts.push({
      kind: "blocked",
      key: "blocks24h",
      fp: `b:${recentBlocks.length}:${recentBlocks[0].atUnix}`,
      title: `${recentBlocks.length} risky agent action(s) blocked in last 24h`,
      detail: `Latest: ${recentBlocks[0].agent || "Agent"} — ${recentBlocks[0].why || recentBlocks[0].category}`,
    });
  }
  // Smart Wallet Low: ONLY when active Trusted Mounts or real outgoing sats spending exist!
  const w = state.wallet;
  const spendable = Number(state.judge.balanceSats || 0);
  const hasSpendOrMounts = w.hasPaidMounts || Number(w.summary.countOut || 0) > 0 || w.lowAlertSats > 0;
  const threshold = w.lowAlertSats > 0 ? w.lowAlertSats : Math.max(5000, 7 * Number(w.summary.recentDailySpend || 0));
  if (state.judge.online && hasSpendOrMounts && spendable < threshold) {
    const fp = `${Math.floor(spendable / 100)}:${threshold}`;
    if (dis["wallet_low"] !== fp) {
      alerts.push({
        kind: "wallet_low",
        key: "wallet_low",
        fp,
        title: `Wallet low — ${formatSats(spendable)} left (alert under ${formatSats(threshold)})`,
        detail: "Active Trusted Mounts use sats per query — fund wallet in Market",
      });
    }
  }
  return alerts;
}

function renderNeedsYou() {
  const alerts = computeAlerts();
  const sec = document.getElementById("needs-you-section");
  if (!alerts.length) {
    sec.classList.add("hidden");
    return;
  }
  sec.classList.remove("hidden");
  document.getElementById("needs-you-count").textContent = String(alerts.length);
  const list = document.getElementById("needs-you-list");
  list.innerHTML = alerts
    .map((a, idx) => {
      let btns = "";
      if (a.kind === "approval") {
        btns = `<button class="primary-btn sm" data-act="allow" data-idx="${idx}">Allow</button><button class="ghost-btn sm danger-subtle" data-act="deny" data-idx="${idx}">Deny</button>`;
      } else if (a.kind === "undo") {
        btns = `<button class="ghost-btn sm" data-act="undo" data-idx="${idx}">Undo</button>`;
      } else if (a.kind === "drifted") {
        btns = `<button class="ghost-btn sm" data-act="brain" data-idx="${idx}">Review</button>`;
      } else if (a.kind === "blocked") {
        btns = `<button class="ghost-btn sm" data-act="rules" data-idx="${idx}">Inspect</button>`;
      } else if (a.kind === "wallet_low") {
        btns = `<button class="ghost-btn sm" data-act="wallet" data-idx="${idx}">Fund</button>`;
      }
      if (a.key) {
        btns += `<button class="icon-btn sm" title="Dismiss" data-act="dismiss" data-idx="${idx}">×</button>`;
      }
      return `<div class="alert-item"><div class="alert-text"><div class="alert-title">${esc(a.title)}</div><div class="alert-detail">${esc(a.detail)}</div></div><div class="alert-actions">${btns}</div></div>`;
    })
    .join("");

  list.querySelectorAll("button[data-act]").forEach((btn) => {
    btn.onclick = async () => {
      const a = alerts[Number(btn.dataset.idx)];
      const act = btn.dataset.act;
      try {
        if (act === "allow" || act === "deny") {
          await apiFetch(`/api/judge/v1/escalations/${encodeURIComponent(a.id)}/decide`, {
            method: "POST",
            body: { approve: act === "allow" },
          });
          showToast(act === "allow" ? "Approved once" : "Denied");
        } else if (act === "undo") {
          await apiFetch("/api/memory/v1/grace/undo", { method: "POST", body: { id: a.id } });
          showToast("Undone before anchoring");
        } else if (act === "dismiss") {
          await apiFetch("/api/host/dismiss", { method: "POST", body: { key: a.key, fingerprint: a.fp } });
        } else if (act === "brain") {
          openSheet("brain");
          return;
        } else if (act === "rules") {
          openSheet("rules");
          return;
        } else if (act === "wallet") {
          openSheet("market", { subtab: "wallet" });
          return;
        }
        await refreshAll();
      } catch (e) {
        showToast(e.message, true);
      }
    };
  });
}

function renderTodos() {
  const relevantSpaces = new Set([String(state.activeSpace).toLowerCase(), "personal"]);
  const filtered = (state.todos || []).filter((t) => relevantSpaces.has(String(t.space || "").toLowerCase()));
  const items = filtered.length ? filtered : (state.todos || []).slice(0, 8);
  document.getElementById("todos-count").textContent = String(items.length);
  const el = document.getElementById("todos-list");
  if (!items.length) {
    el.innerHTML = `<div class="section-sub">No open tasks in ${esc(state.activeSpace)} or personal. Click + Add to save one into todos.md.</div>`;
    return;
  }
  el.innerHTML = items
    .slice(0, 10)
    .map(
      (t) => `<label class="todo-item">
        <input type="checkbox" data-space="${esc(t.space)}" data-id="${esc(t.id)}">
        <span class="todo-body">
          <span>${esc(t.text)}</span>
          <div class="todo-meta">${esc(t.space)} · ${t.origin === "handoff" ? "from agent handoff" : "you"}</div>
        </span>
      </label>`
    )
    .join("");

  el.querySelectorAll('input[type="checkbox"]').forEach((cb) => {
    cb.onchange = async () => {
      try {
        await apiFetch("/api/memory/v1/todos/done", {
          method: "POST",
          body: { space: cb.dataset.space, id: cb.dataset.id },
        });
        showToast("Checked off safely in todos.md");
        await refreshAll();
      } catch (e) {
        cb.checked = false;
        showToast(e.message, true);
      }
    };
  });
}

function renderPulseAndToday() {
  const verified = Number(state.impact.verifiedToday || 0);
  const cutoff = Math.floor(Date.now() / 1000) - 86400;
  const blocks = (state.host.gate || []).filter((g) => String(g.decision).toUpperCase() !== "ALLOWED" && g.atUnix >= cutoff).length;
  const sum = state.wallet.summary || {};
  let stats = `Today: ${verified} verified · ${blocks} blocked`;
  if (Number(sum.todayIn || 0) > 0 || Number(sum.todayOut || 0) > 0) {
    stats += ` · +${sum.todayIn || 0} / -${sum.todayOut || 0} sats`;
  }
  document.getElementById("today-stats").textContent = stats;

  const events = [];
  for (const ev of state.liveEvents.slice(0, 5)) {
    events.push({ ts: ev.ts, topic: ev.topic || "Live", msg: ev.summary });
  }
  for (const g of (state.host.gate || []).slice(0, 5)) {
    events.push({
      ts: (g.atUnix || 0) * 1000,
      topic: String(g.decision).toUpperCase() === "ALLOWED" ? (g.agent || "Rule") : "Blocked",
      msg: `${g.agent || "Agent"}: ${g.why || g.category || "Pre-tool rule check"}`,
    });
  }
  for (const a of (state.accessLog || []).slice(0, 5)) {
    events.push({
      ts: (a.ts || 0) * 1000,
      topic: a.client || "Agent",
      msg: `${a.op || "accessed"} ${a.shard || "brain"}${a.seq ? " #" + a.seq : ""}`,
    });
  }
  events.sort((a, b) => (b.ts || 0) - (a.ts || 0));
  const top5 = events.slice(0, 5);
  const el = document.getElementById("pulse-list");
  if (!top5.length) {
    el.innerHTML = `<div class="section-sub">Quiet &amp; clean — recalls, saved fixes, and blocked commands appear here live.</div>`;
    return;
  }
  el.innerHTML = top5
    .map((e) => {
      const d = e.ts ? new Date(e.ts).toTimeString().slice(0, 5) : "--:--";
      return `<div class="pulse-item"><span class="pulse-time">${esc(d)}</span><span class="pulse-topic">${esc(e.topic)}</span><span class="pulse-msg">${esc(e.msg)}</span></div>`;
    })
    .join("");
}

function renderMarketBadge() {
  const badge = document.getElementById("market-badge");
  const sellCnt = (state.wallet.selling || []).length;
  const mountCnt = (state.wallet.mounts || []).filter((m) => m.enabled).length;
  if (sellCnt + mountCnt > 0) {
    badge.textContent = `${sellCnt + mountCnt} active`;
    badge.classList.remove("hidden");
  } else {
    badge.classList.add("hidden");
  }
}

export function openQuickNoteModal(defaultSpace) {
  const sp = defaultSpace || state.activeSpace || "personal";
  openModal(
    `Save Note to ${sp}`,
    `<form id="quick-note-form" class="form-stack">
      <div>
        <label class="field-label">Access Zone</label>
        <select id="qn-zone" class="select-input">
          <option value="working_memory">Working Memory (shared across your local AI agents)</option>
          <option value="public">Public (safe for Proof Cards &amp; Overlay selling)</option>
          <option value="locked_vault">Locked Vault (sealed secret — hidden from AI search &amp; exports)</option>
        </select>
      </div>
      <div>
        <label class="field-label">File Path (optional)</label>
        <input id="qn-path" class="text-input" type="text" placeholder="notes/decision.md">
      </div>
      <div>
        <label class="field-label">Markdown Note</label>
        <textarea id="qn-text" class="textarea-input" required placeholder="Write note, decision, or secret…"></textarea>
      </div>
      <div style="display:flex;justify-content:flex-end;gap:8px">
        <button type="button" class="ghost-btn" id="qn-cancel">Cancel</button>
        <button type="submit" class="primary-btn">Save Encrypted</button>
      </div>
    </form>`,
    (root) => {
      root.querySelector("#qn-cancel").onclick = closeModal;
      root.querySelector("#quick-note-form").onsubmit = async (ev) => {
        ev.preventDefault();
        const zone = root.querySelector("#qn-zone").value;
        const path = root.querySelector("#qn-path").value.trim();
        const text = root.querySelector("#qn-text").value.trim();
        if (!text) return;
        const level = zone === "public" ? 0 : zone === "locked_vault" ? 80 : 25;
        try {
          await apiFetch("/api/memory/v1/remember", {
            method: "POST",
            body: { space: sp, path, text, public: zone === "public", level, clientId: "owner" },
          });
          closeModal();
          showToast(`Saved into ${sp}`);
          await refreshAll();
        } catch (e) {
          showToast(e.message, true);
        }
      };
    }
  );
}

async function startEngines() {
  try {
    showToast("Starting Brain & Rules…");
    await apiFetch("/api/host/start-engines", { method: "POST", body: {} });
    await refreshAll();
    showToast("Brain & Rules running");
  } catch (e) {
    showToast(e.message, true);
  }
}

function initTheme() {
  const saved = localStorage.getItem("nektar.theme") || "auto";
  applyTheme(saved);
  document.getElementById("theme-btn").onclick = () => {
    const cur = localStorage.getItem("nektar.theme") || "auto";
    const next = cur === "auto" ? "light" : cur === "light" ? "dark" : "auto";
    localStorage.setItem("nektar.theme", next);
    applyTheme(next);
  };
}

function applyTheme(pref) {
  const sysDark = window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;
  const resolved = pref === "auto" ? (sysDark ? "dark" : "light") : pref;
  document.documentElement.dataset.theme = resolved;
  document.getElementById("theme-btn").textContent = pref === "auto" ? "Auto" : pref === "dark" ? "Dark" : "Light";
}

function connectSSE() {
  try {
    const es = new EventSource(`/api/memory/events?s=${encodeURIComponent(boot.session || "")}`);
    es.onmessage = (ev) => {
      try {
        const d = JSON.parse(ev.data);
        state.liveEvents.unshift({ ts: Date.now(), topic: d.topic || "Brain", summary: d.summary || ev.data });
        state.liveEvents = state.liveEvents.slice(0, 15);
        refreshAll();
      } catch {}
    };
  } catch {}
}

function bindEvents() {
  document.getElementById("space-select").onchange = (e) => {
    state.activeSpace = e.target.value;
    state.spaceUserSelected = true;
    renderControlPanel();
  };
  document.getElementById("mode-guardrail").onclick = async () => {
    await apiFetch("/api/host/mode", { method: "POST", body: { mode: "Guardrail" } });
    showToast("Protection: Guardrail");
    refreshAll();
  };
  document.getElementById("mode-strict").onclick = async () => {
    await apiFetch("/api/host/mode", { method: "POST", body: { mode: "Strict" } });
    showToast("Protection: Strict (require-verify + TDD)");
    refreshAll();
  };
  document.getElementById("power-btn").onclick = async () => {
    if (state.judge.online || state.memory.online) {
      openModal(
        "Stop Nektar Completely?",
        `<p class="section-sub">Closing <strong>[×]</strong> keeps Brain &amp; Rules protecting your AI agents silently in the Windows tray. Only stop completely if you want to disarm protection.</p>
         <div style="display:flex;justify-content:flex-end;gap:8px;margin-top:14px">
           <button id="stop-cancel" class="ghost-btn" type="button">Keep Protecting</button>
           <button id="stop-confirm" class="primary-btn" style="background:var(--bad);border-color:var(--bad)" type="button">Stop Engines &amp; Exit</button>
         </div>`,
        (r) => {
          r.querySelector("#stop-cancel").onclick = closeModal;
          r.querySelector("#stop-confirm").onclick = async () => {
            closeModal();
            await apiFetch("/api/host/stop-engines", { method: "POST", body: {} });
          };
        }
      );
    } else {
      await startEngines();
    }
  };
  document.getElementById("quick-note-btn").onclick = () => openQuickNoteModal(state.activeSpace);
  document.getElementById("open-brain-btn").onclick = () => openSheet("brain");
  document.getElementById("open-rules-btn").onclick = () => openSheet("rules");
  document.getElementById("open-agents-btn").onclick = () => openSheet("agents");
  document.getElementById("btn-new-rule").onclick = () => openSheet("rules", { builder: true });
  document.getElementById("btn-sell-space").onclick = () => openSheet("sell");
  document.getElementById("btn-market").onclick = () => openSheet("market");
  document.getElementById("btn-receipts").onclick = () => openSheet("receipts");

  document.getElementById("toggle-add-todo").onclick = () => {
    const f = document.getElementById("todo-form");
    f.classList.toggle("hidden");
    if (!f.classList.contains("hidden")) document.getElementById("todo-input").focus();
  };
  document.getElementById("todo-form").onsubmit = async (ev) => {
    ev.preventDefault();
    const inp = document.getElementById("todo-input");
    let raw = inp.value.trim();
    if (!raw) return;
    let targetSpace = state.activeSpace || "personal";
    if (raw.startsWith("@")) {
      const idx = raw.indexOf(" ");
      if (idx > 1) {
        targetSpace = raw.slice(1, idx).trim();
        raw = raw.slice(idx + 1).trim();
      }
    }
    try {
      await apiFetch("/api/memory/v1/todos", { method: "POST", body: { space: targetSpace, text: raw } });
      inp.value = "";
      document.getElementById("todo-form").classList.add("hidden");
      showToast(`Added todo to ${targetSpace}`);
      await refreshAll();
    } catch (e) {
      showToast(e.message, true);
    }
  };
  document.getElementById("modal-close").onclick = closeModal;
}

initTheme();
bindEvents();
refreshAll().then(() => {
  if (boot.initialSheet) openSheet(boot.initialSheet);
});
connectSSE();
setInterval(refreshAll, 5000);
