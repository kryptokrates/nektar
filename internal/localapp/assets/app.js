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

export function isArchiveOrSystemSpace(sp) {
  const name = String(sp.repo || sp.name || "").toLowerCase();
  const st = String(sp.state || "active").toLowerCase();
  return name.startsWith("proof-") || st === "paused" || st === "archived" || Number(sp.noteCount ?? 0) === 0;
}

export function groupSpaces(spaces, cwdSpace) {
  const pinned = [], projects = [], archive = [];
  const cwdLow = String(cwdSpace || "").toLowerCase();
  for (const sp of spaces || []) {
    const low = String(sp.repo || sp.name || "").toLowerCase();
    if ((cwdLow && low === cwdLow) || low === "personal") pinned.push(sp);
    else if (isArchiveOrSystemSpace(sp)) archive.push(sp);
    else projects.push(sp);
  }
  pinned.sort((a, b) => (String(a.repo).toLowerCase() === cwdLow ? -1 : 1));
  return { pinned, projects, archive };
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
    if (!t) { out.push(""); continue; }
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
  return esc(s).replace(/`([^`]+)`/g, "<code>$1</code>").replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>");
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
    state.activeSpace = match ? match.repo : cwdSp;
  }
}

function renderControlPanel() {
  const online = state.judge.online && state.memory.online;
  const partial = state.judge.online || state.memory.online;

  const dot = document.getElementById("status-dot");
  dot.className = "dot " + (state.host.booting ? "dot-boot" : online ? "dot-ok" : partial ? "dot-warn" : "dot-bad");

  document.getElementById("hero-title").textContent = state.host.booting
    ? "Starting…"
    : online ? "Protected" : partial ? "Partial" : "Stopped";
  const netLabel = state.host.offline ? "Offline" : state.host.network === "test" || state.host.network === "testnet" ? "Testnet" : "";
  document.getElementById("hero-meta").textContent = [netLabel, state.host.version ? `v${state.host.version}` : ""].filter(Boolean).join(" · ");

  document.getElementById("power-label").textContent = partial ? "Stop Nektar" : "Start Nektar";

  renderSpacePicker();
  renderEngineBanner(online);
  renderTiles();
  renderNeedsYou();
  renderTodos();
  renderActivity();
}

function renderSpacePicker() {
  const sel = document.getElementById("space-select");
  const { pinned, projects, archive } = groupSpaces(state.spaces, state.host.cwdSpace);
  const opts = [];
  const push = (sp, suffix = "") => {
    const name = String(sp.repo || sp.name || "");
    opts.push(`<option value="${esc(name)}"${name === state.activeSpace ? " selected" : ""}>${esc(name)}${suffix}</option>`);
  };
  if (pinned.length) opts.push(...pinned.map((s) => {
    const n = String(s.repo || "");
    return `<option value="${esc(n)}"${n === state.activeSpace ? " selected" : ""}>${esc(n)}${n === state.host.cwdSpace ? " ★" : ""}</option>`;
  }));
  else opts.push(`<option value="${esc(state.activeSpace)}" selected>${esc(state.activeSpace)}</option>`);
  if (projects.length) { opts.push(`<optgroup label="Projects">`); projects.forEach((s) => push(s)); opts.push(`</optgroup>`); }
  if (archive.length) { opts.push(`<optgroup label="Archive">`); archive.forEach((s) => push(s)); opts.push(`</optgroup>`); }
  sel.innerHTML = opts.join("");
}

function renderEngineBanner(online) {
  const el = document.getElementById("engine-banner");
  if (online) { el.classList.add("hidden"); return; }
  el.classList.remove("hidden");
  if (state.host.booting) { el.innerHTML = `<span>Starting local engines…</span>`; return; }
  el.innerHTML = `<span>${esc(state.host.bootErr || "Engines stopped")}</span><button id="banner-start-btn" class="primary-btn sm" type="button">Start</button>`;
  const btn = el.querySelector("#banner-start-btn");
  if (btn) btn.onclick = startEngines;
}

function renderTiles() {
  const h = state.hygiene || {};
  const totalNotes = Number(h.publicNotes || 0) + Number(h.workingMemoryNotes || 0) + Number(h.lockedVaultNotes || 0);
  const locked = Number(h.lockedVaultNotes || 0);
  document.getElementById("tile-brain-num").textContent = state.memory.online ? String(totalNotes) : "–";
  const lBadge = document.getElementById("tile-brain-badge");
  if (locked > 0) { lBadge.textContent = `${locked} locked`; lBadge.classList.remove("hidden"); }
  else lBadge.classList.add("hidden");

  const armed = (state.host.armedClients || []).length;
  const blocked = (state.host.gate || []).filter((g) => String(g.decision || "").toUpperCase() === "BLOCKED").length;
  document.getElementById("tile-rules-num").textContent = String(armed);
  const rBadge = document.getElementById("tile-rules-badge");
  if (blocked > 0) { rBadge.textContent = `${blocked} blocked`; rBadge.className = "pill warn"; rBadge.classList.remove("hidden"); }
  else if (armed > 0) { rBadge.textContent = "agents"; rBadge.className = "pill ok"; rBadge.classList.remove("hidden"); }
  else rBadge.classList.add("hidden");

  const activeMkt = (state.wallet.selling || []).length + (state.wallet.mounts || []).filter((m) => m.enabled).length;
  document.getElementById("tile-market-num").textContent = String(activeMkt);
  const mBadge = document.getElementById("market-badge");
  if (activeMkt > 0) { mBadge.textContent = "live"; mBadge.classList.remove("hidden"); }
  else mBadge.classList.add("hidden");
}

function renderNeedsYou() {
  const dismissed = state.host.dismissed || {};
  const nowSec = Math.floor(Date.now() / 1000);
  const isDismissed = (id) => Number(dismissed[id] || 0) > nowSec;
  const items = [];

  for (const e of state.escalations) {
    items.push({ id: `esc:${e.id}`, title: e.summary || e.command || "Approval needed", escId: e.id });
  }
  if (Number(state.hygiene.driftedNotes || 0) > 0 && !isDismissed("drift")) {
    items.push({ id: "drift", title: `${state.hygiene.driftedNotes} drifted`, sheet: "brain" });
  }
  const bal = Number(state.wallet.summary.balanceSats ?? state.judge.balanceSats ?? 0);
  if (state.wallet.hasPaidMounts && bal < (state.wallet.lowAlertSats || 500) && !isDismissed("wallet-low")) {
    items.push({ id: "wallet-low", title: `Wallet low (${formatSats(bal)})`, sheet: "market", subtab: "wallet" });
  }

  const sec = document.getElementById("needs-you-section");
  const list = document.getElementById("needs-you-list");
  if (!items.length) { sec.classList.add("hidden"); return; }
  sec.classList.remove("hidden");
  list.innerHTML = items.map((it) => {
    if (it.escId) {
      return `<div class="alert-row"><span class="alert-title">${esc(it.title)}</span><div class="alert-actions"><button class="primary-btn sm" data-esc="${esc(it.escId)}" data-act="approve">Allow</button><button class="ghost-btn sm" data-esc="${esc(it.escId)}" data-act="deny">Deny</button></div></div>`;
    }
    return `<div class="alert-row"><span class="alert-title">${esc(it.title)}</span><div class="alert-actions"><button class="ghost-btn sm" data-open="${esc(it.sheet)}" data-sub="${esc(it.subtab || "")}">Open</button><button class="icon-btn square sm" data-dismiss="${esc(it.id)}">×</button></div></div>`;
  }).join("");

  list.querySelectorAll("[data-dismiss]").forEach((btn) => {
    btn.onclick = async () => { await apiFetch("/api/host/dismiss", { method: "POST", body: { id: btn.dataset.dismiss } }); refreshAll(); };
  });
  list.querySelectorAll("[data-open]").forEach((btn) => {
    btn.onclick = () => openSheet(btn.dataset.open, { subtab: btn.dataset.sub });
  });
  list.querySelectorAll("[data-esc]").forEach((btn) => {
    btn.onclick = async () => {
      try { await apiFetch(`/api/judge/v1/escalations/${encodeURIComponent(btn.dataset.esc)}/${btn.dataset.act}`, { method: "POST", body: {} }); refreshAll(); }
      catch (e) { showToast(e.message, true); }
    };
  });
}

function renderTodos() {
  const active = (state.todos || []).filter((t) => !t.done);
  document.getElementById("todos-count").textContent = String(active.length);
  const el = document.getElementById("todos-list");
  if (!active.length) { el.innerHTML = `<div class="empty-quiet">No todos</div>`; return; }
  el.innerHTML = active.slice(0, 6).map((t) => `
    <div class="todo-item">
      <input class="todo-check" type="checkbox" data-todo-id="${esc(t.id)}" data-todo-space="${esc(t.space || "")}" data-todo-text="${esc(t.text || "")}" data-todo-src="${esc(t.source || "file")}">
      <span class="todo-text">${esc(t.text || "")}</span>
      <span class="todo-tag">${esc(t.space === "personal" ? "personal" : "")}</span>
    </div>`).join("");
  el.querySelectorAll(".todo-check").forEach((cb) => {
    cb.onchange = async () => {
      try {
        await apiFetch("/api/memory/v1/todos/toggle", { method: "POST", body: { id: cb.dataset.todoId, space: cb.dataset.todoSpace, text: cb.dataset.todoText, source: cb.dataset.todoSrc, done: true } });
        refreshAll();
      } catch (e) { showToast(e.message, true); }
    };
  });
}

function renderActivity() {
  const raw = [];
  for (const g of state.host.gate || []) {
    const blocked = String(g.decision || "").toUpperCase() === "BLOCKED";
    const label = g.ruleSpace || g.category || "Rules";
    raw.push({ ts: (g.atUnix || 0) * 1000, agent: g.agent || "Agent", label, badge: blocked ? "Blocked" : "Allowed", bad: blocked });
  }
  for (const a of (state.accessLog || []).slice(0, 6)) {
    raw.push({ ts: (a.ts || 0) * 1000, agent: a.client || "Agent", label: a.shard || "brain", badge: a.op || "read", bad: false });
  }
  raw.sort((a, b) => (b.ts || 0) - (a.ts || 0));

  // Deduplicate adjacent identical events into crisp "×N" rows.
  const grouped = [];
  for (const ev of raw) {
    const prev = grouped[grouped.length - 1];
    if (prev && prev.agent === ev.agent && prev.label === ev.label && prev.badge === ev.badge) {
      prev.count++;
    } else {
      grouped.push(Object.assign({ count: 1 }, ev));
    }
  }
  const top5 = grouped.slice(0, 5);
  const el = document.getElementById("pulse-list");
  if (!top5.length) { el.innerHTML = `<div class="empty-quiet">No recent activity</div>`; return; }
  el.innerHTML = top5.map((e) => {
    const hhmm = e.ts ? new Date(e.ts).toTimeString().slice(0, 5) : "--:--";
    const cnt = e.count > 1 ? ` ×${e.count}` : "";
    return `<div class="pulse-item" data-open-rc="1">
      <span class="pulse-time">${esc(hhmm)}</span>
      <span class="pulse-topic">${esc(e.agent)}</span>
      <span class="pulse-msg">${esc(e.label)}${cnt}</span>
      <span class="pill ${e.bad ? "bad" : "neutral"}">${esc(e.badge)}</span>
    </div>`;
  }).join("");
  el.querySelectorAll("[data-open-rc]").forEach((row) => { row.onclick = () => openSheet("receipts"); });
}

export function openQuickNoteModal(defaultSpace) {
  const sp = defaultSpace || state.activeSpace || "personal";
  openModal(
    `New Note · ${sp}`,
    `<form id="quick-note-form" class="form-stack">
      <select id="qn-zone" class="select-input">
        <option value="working_memory">Working Memory</option>
        <option value="public">Public</option>
        <option value="locked_vault">Locked Vault</option>
      </select>
      <input id="qn-path" class="text-input" type="text" placeholder="notes/title.md (optional)">
      <textarea id="qn-text" class="textarea-input" required placeholder="Write note…"></textarea>
      <div style="display:flex;justify-content:flex-end;gap:8px">
        <button type="button" class="ghost-btn" id="qn-cancel">Cancel</button>
        <button type="submit" class="primary-btn">Save</button>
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
          await apiFetch("/api/memory/v1/remember", { method: "POST", body: { space: sp, path, text, public: zone === "public", level, clientId: "owner" } });
          closeModal();
          showToast(`Saved`);
          await refreshAll();
        } catch (e) { showToast(e.message, true); }
      };
    }
  );
}

async function startEngines() {
  try {
    showToast("Starting…");
    await apiFetch("/api/host/start-engines", { method: "POST", body: {} });
    await refreshAll();
  } catch (e) { showToast(e.message, true); }
}

export function getThemePref() {
  return localStorage.getItem("nektar.theme") || "auto";
}

export function applyTheme(pref) {
  localStorage.setItem("nektar.theme", pref);
  const sysDark = window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;
  document.documentElement.dataset.theme = pref === "auto" ? (sysDark ? "dark" : "light") : pref;
}

function initTheme() {
  applyTheme(getThemePref());
}

function connectSSE() {
  try {
    const es = new EventSource(`/api/memory/events?s=${encodeURIComponent(boot.session || "")}`);
    es.onmessage = () => refreshAll();
  } catch {}
}

function closePopovers() {
  document.getElementById("add-menu").classList.add("hidden");
  document.getElementById("more-menu").classList.add("hidden");
}

function bindEvents() {
  document.getElementById("home-brand-btn").onclick = () => closePopovers();
  document.getElementById("space-select").onchange = (e) => { state.activeSpace = e.target.value; state.spaceUserSelected = true; renderControlPanel(); };

  document.getElementById("add-menu-btn").onclick = (ev) => {
    ev.stopPropagation();
    const m = document.getElementById("add-menu");
    const wasHidden = m.classList.contains("hidden");
    closePopovers();
    if (wasHidden) m.classList.remove("hidden");
  };
  document.getElementById("more-menu-btn").onclick = (ev) => {
    ev.stopPropagation();
    const m = document.getElementById("more-menu");
    const wasHidden = m.classList.contains("hidden");
    closePopovers();
    if (wasHidden) m.classList.remove("hidden");
  };
  document.addEventListener("click", closePopovers);

  document.querySelectorAll("[data-add]").forEach((btn) => {
    btn.onclick = () => {
      closePopovers();
      if (btn.dataset.add === "note") openQuickNoteModal(state.activeSpace);
      else if (btn.dataset.add === "rule") openSheet("rules", { builder: true });
      else if (btn.dataset.add === "sell") openSheet("sell");
    };
  });
  document.querySelectorAll("[data-nav]").forEach((btn) => {
    btn.onclick = () => { closePopovers(); openSheet(btn.dataset.nav); };
  });

  document.getElementById("open-settings-btn").onclick = () => openSheet("settings");
  document.getElementById("power-btn").onclick = async () => {
    closePopovers();
    if (state.judge.online || state.memory.online) {
      await apiFetch("/api/host/stop-engines", { method: "POST", body: {} });
    } else {
      await startEngines();
    }
  };

  document.getElementById("tile-brain").onclick = () => openSheet("brain");
  document.getElementById("tile-rules").onclick = () => openSheet("rules");
  document.getElementById("tile-market").onclick = () => openSheet("market");
  document.getElementById("open-receipts-link").onclick = () => openSheet("receipts");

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
      if (idx > 1) { targetSpace = raw.slice(1, idx).trim(); raw = raw.slice(idx + 1).trim(); }
    }
    try {
      await apiFetch("/api/memory/v1/todos", { method: "POST", body: { space: targetSpace, text: raw } });
      inp.value = "";
      document.getElementById("todo-form").classList.add("hidden");
      await refreshAll();
    } catch (e) { showToast(e.message, true); }
  };
  document.getElementById("modal-close").onclick = closeModal;
}

initTheme();
bindEvents();
refreshAll().then(() => { if (boot.initialSheet) openSheet(boot.initialSheet); });
connectSSE();
setInterval(refreshAll, 5000);
