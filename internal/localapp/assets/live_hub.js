import {
  state,
  esc,
  formatSats,
  formatAge,
  apiFetch,
  showToast,
  switchTab,
  openOverflowView,
  openNewFragmentModal,
  refreshAll,
} from "./app.js";

const liveFilterState = {
  agent: "",
  zone: "",
  outcome: "",
};

const KNOWN_AGENT_LABELS = {
  claude: "Claude Code",
  cursor: "Cursor",
  codex: "Codex CLI",
  gemini: "Gemini CLI",
  antigravity: "Antigravity",
  hermes: "Hermes",
  openclaw: "OpenClaw",
};

const NON_AGENT_IDS = new Set([
  "gate", "judge", "memory", "owner", "http", "cli", "local", "share", "system", "agent", "mcp", "ui", "api", "desktop",
]);

function normAgentID(raw) {
  let s = String(raw || "").toLowerCase().trim();
  s = s.replace(/^(mcp|dock|hook|http|local|cli)[:/]+/, "");
  const slug = s.replace(/[\s_]+/g, "-");
  if (["claude", "claude-code", "claudecode"].includes(slug)) return "claude";
  if (["claude-desktop", "claudedesktop"].includes(slug)) return "claude-desktop";
  if (["codex", "codex-cli", "codexcli"].includes(slug)) return "codex";
  if (["gemini", "gemini-cli", "geminicli"].includes(slug)) return "gemini";
  if (["antigravity", "agy"].includes(slug)) return "antigravity";
  if (["hermes", "hermes-agent", "hermesagent"].includes(slug)) return "hermes";
  if (["openclaw", "open-claw", "openbot", "open-bot"].includes(slug)) return "openclaw";
  if (["cursor", "cursor-ide"].includes(slug)) return "cursor";
  return slug;
}

function collectConnectedAgents(nowMs) {
  const byId = new Map();
  const upsert = (rawId, patch) => {
    const id = normAgentID(rawId);
    if (!id || NON_AGENT_IDS.has(id)) return;
    const prev = byId.get(id) || {
      id,
      label: KNOWN_AGENT_LABELS[id] || String(rawId || id),
      docked: false,
      armed: false,
      calls: 0,
      lastSeenMs: 0,
    };
    if (patch.label && !KNOWN_AGENT_LABELS[id]) prev.label = patch.label;
    if (patch.docked) prev.docked = true;
    if (patch.armed) prev.armed = true;
    if (patch.calls && patch.calls > prev.calls) prev.calls = patch.calls;
    if (patch.lastSeenMs && patch.lastSeenMs > prev.lastSeenMs) prev.lastSeenMs = patch.lastSeenMs;
    byId.set(id, prev);
  };

  for (const c of state.clients || []) {
    const ls = Number(c.lastSeenAt || c.lastSeenUnix || 0);
    const seen = Boolean(c.docked || c.calls > 0 || ls > 0);
    if (!seen) continue;
    upsert(c.id || c.name, {
      label: c.label || "",
      docked: Boolean(c.docked),
      calls: Number(c.calls || 0),
      lastSeenMs: ls > 0 ? (ls > 1e12 ? ls : ls * 1000) : 0,
    });
  }
  for (const rawArmed of state.host.armedClients || []) {
    upsert(rawArmed, { armed: true });
  }
  for (const g of state.host.gate || []) {
    upsert(g.agent, { lastSeenMs: Number(g.atUnix || 0) * 1000 });
  }
  for (const a of state.accessLog || []) {
    upsert(a.client, { lastSeenMs: Number(a.ts || 0) * 1000 });
  }
  for (const ev of state.liveEvents || []) {
    upsert(ev.agent, { lastSeenMs: Number(ev.ts || 0) });
  }

  const list = Array.from(byId.values()).map((a) => {
    const pulseAt = Number((state.lastPulseByAgent && state.lastPulseByAgent[a.id]) || 0);
    const hot = nowMs - pulseAt < 4000;
    const statusParts = [];
    if (a.docked && a.armed) statusParts.push("MCP + hooks");
    else if (a.docked) statusParts.push("connected");
    else if (a.armed) statusParts.push("hooks armed");
    else statusParts.push("seen live");
    if (a.lastSeenMs > 0) statusParts.push(formatAge(Math.floor(a.lastSeenMs / 1000)));
    else if (a.calls > 0) statusParts.push(`${a.calls} session(s)`);
    return Object.assign(a, { hot, sub: statusParts.join(" · ") });
  });
  list.sort((a, b) => (b.lastSeenMs - a.lastSeenMs) || a.label.localeCompare(b.label));
  return list;
}

function buildUnifiedEvents() {
  const events = [];
  const seenGate = new Set();

  for (const g of state.host.gate || []) {
    const blocked = String(g.decision || "").toUpperCase() === "BLOCKED";
    const why = String(g.why || g.ruleSpace || g.category || "Active Law");
    const ts = Number(g.atUnix || 0) * 1000;
    const ag = normAgentID(g.agent || "gate");
    const badge = blocked ? "DENIED" : "PROVEN";
    const lowWhy = why.toLowerCase();
    const zone = (lowWhy.includes("vault") || lowWhy.includes("[!lock]")) ? "Locked Vault" : "Active Law";
    seenGate.add(`${ts}|${ag}|${why}`);
    events.push({
      ts,
      agent: ag || "gate",
      zone,
      label: why,
      badge,
      cls: blocked ? "pill-bad" : "pill-ok",
      tab: "law",
      source: "gate",
    });
  }

  for (const a of state.accessLog || []) {
    const fragRef = a.seq ? `${a.shard}#${a.seq}` : (a.shard || "brain");
    const op = String(a.op || "recall").toLowerCase();
    let zone = "Working Memory";
    let badge = op.toUpperCase();
    let cls = "pill-amber";
    if (op === "unseal") { zone = "Locked Vault"; badge = "UNSEAL"; cls = "pill-vault"; }
    else if (op === "export") { zone = "Public"; badge = "EXPORT"; cls = "pill-ok"; }
    else if (op === "read") { badge = "RECALL"; cls = ""; }
    else if (op === "write") { badge = "SAVED"; cls = "pill-ok"; }
    events.push({
      ts: Number(a.ts || 0) * 1000,
      agent: normAgentID(a.client || "agent") || "agent",
      zone,
      label: fragRef,
      badge,
      cls,
      tab: "memory",
      seq: a.seq || 0,
      source: "memory",
    });
  }

  for (const ev of state.liveEvents || []) {
    if (ev.source === "gate" && seenGate.has(`${ev.ts}|${ev.agent}|${ev.label}`)) continue;
    const badge = String(ev.badge || "EVENT").toUpperCase();
    let cls = "";
    if (badge === "DENIED" || badge === "BLOCKED") cls = "pill-bad";
    else if (badge === "PROVEN" || badge === "SAVED") cls = "pill-ok";
    else if (badge === "UNPROVABLE" || badge === "ESCALATED") cls = "pill-amber";
    else if (ev.zone === "Locked Vault") cls = "pill-vault";
    events.push({
      ts: Number(ev.ts || 0),
      agent: normAgentID(ev.agent || ev.source) || ev.source,
      zone: ev.zone || (ev.source === "judge" ? "Active Law" : "Working Memory"),
      label: ev.label || ev.topic || ev.source,
      badge,
      cls,
      tab: ev.source === "memory" ? "memory" : "law",
      source: ev.source,
    });
  }

  events.sort((a, b) => (b.ts || 0) - (a.ts || 0));
  return events;
}

export function renderLiveView() {
  const root = document.getElementById("view-live");
  if (!root) return;

  const nowMs = Date.now();
  const cutoff24hSec = Math.floor(nowMs / 1000) - 86400;
  const sp = state.activeSpace || "personal";
  const h = state.hygiene || {};
  const publicCnt = Number(h.publicNotes || 0);
  const workingCnt = Number(h.workingMemoryNotes || 0);
  const lockedCnt = Number(h.lockedVaultNotes || 0);
  const totalFrags = publicCnt + workingCnt + lockedCnt;
  const doorsCnt = Object.keys((state.doorsHall && state.doorsHall.doors) || {}).length;
  const lawCnt = ((state.activeLaw && state.activeLaw.activeLaw) || []).length;

  const dig = state.defenseDigest || {};
  const gateBlocked24h = (state.host.gate || []).filter(
    (g) => String(g.decision || "").toUpperCase() === "BLOCKED" && Number(g.atUnix || 0) >= cutoff24hSec
  ).length;
  const defBlocked = Number(dig.blockedInjections || 0) + Number(dig.blockedSizeAnomalies || 0) + Number(dig.blockedTamperAttempts || 0);
  const totalBlocked24h = gateBlocked24h + defBlocked;

  const agents = collectConnectedAgents(nowMs);
  const maxVisibleAgents = 4;
  const visibleAgents = agents.slice(0, maxVisibleAgents);
  const hiddenAgentCount = Math.max(0, agents.length - visibleAgents.length);
  const leftNodes = visibleAgents.map((a) => Object.assign({}, a, { overflow: false }));
  if (hiddenAgentCount > 0) {
    leftNodes.push({
      id: "__more_agents__",
      label: `+${hiddenAgentCount} more agent(s)`,
      sub: "click to view all & health",
      hot: false,
      overflow: true,
    });
  }
  const rightNodes = [
    {
      id: "hub-node-public",
      cls: "zone-public-node",
      title: "Public Zone",
      sub: `${publicCnt} fragment(s) · safe to share`,
      hot: nowMs - Number((state.lastPulseZoneAt && state.lastPulseZoneAt["Public"]) || 0) < 4000,
    },
    {
      id: "hub-node-working",
      cls: "zone-work-node",
      title: "Working Memory",
      sub: `${workingCnt} private shared fragment(s)`,
      hot: nowMs - Number((state.lastPulseZoneAt && state.lastPulseZoneAt["Working Memory"]) || 0) < 4000,
    },
    {
      id: "hub-node-vault",
      cls: "warn",
      title: "Locked Vault & Doors",
      sub: `${lockedCnt} [!LOCK] · ${doorsCnt} Secret Doors`,
      hot: nowMs - Number((state.lastPulseZoneAt && state.lastPulseZoneAt["Locked Vault"]) || 0) < 4000,
      sealed: true,
    },
  ];

  const rowStep = 64;
  const topPad = 62;
  const bottomPad = 24;
  const maxRows = Math.max(Math.max(1, leftNodes.length), rightNodes.length);
  const innerH = Math.max(226, (maxRows - 1) * rowStep + 56);
  const vbHeight = topPad + innerH + bottomPad;
  const centerY = topPad + innerH / 2;
  const wallW = 164;
  const wallH = 188;
  const wallX = 500 - wallW / 2;
  const wallRight = wallX + wallW;
  const wallTop = centerY - wallH / 2;
  const logoSize = 56;
  const logoX = 500 - logoSize / 2;
  const logoY = wallTop + 26;

  const lawHot = nowMs - Number(state.lastPulseLawAt || 0) < 4000;
  const wallHotCls = lawHot
    ? (state.lastPulseLawKind === "deny"
        ? "wall-hot-deny"
        : state.lastPulseLawKind === "vault"
          ? "wall-hot-vault"
          : "wall-hot-allow")
    : "";
  const glowColor = wallHotCls === "wall-hot-deny"
    ? "#f87171"
    : wallHotCls === "wall-hot-vault"
      ? "#c4b5fd"
      : wallHotCls === "wall-hot-allow"
        ? "#4ade80"
        : "#f7991b";

  const agentY = (idx, total) => {
    const span = (total - 1) * rowStep;
    return centerY - span / 2 + idx * rowStep - 24;
  };
  const rightY = (idx) => {
    const span = (rightNodes.length - 1) * 70;
    return centerY - span / 2 + idx * 70 - 26;
  };

  const onlineLabel = state.judge.online && state.memory.online
    ? "Protected · Memory & Active Law"
    : state.host.booting ? "Starting engines…" : "Stopped";

  root.innerHTML = `
    <section class="stage">
      <div class="stage-head">
        <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap">
          <span class="pill ${state.judge.online && state.memory.online ? "pill-ok" : "pill-warn"}">${esc(onlineLabel)}</span>
          <span class="section-sub mono">${esc(sp)} · ${agents.length} agent(s) · ${totalFrags} fragment(s) · ${lawCnt} Active Law gate(s)</span>
        </div>
        <div style="display:flex;align-items:center;gap:6px">
          <span class="section-sub">${state.host.offline ? "Offline mode" : "Live SSE (Memory + Judge + Gate)"} · v${esc(state.host.version || "")}</span>
        </div>
      </div>

      <div class="dia-wrap" aria-label="Interactive Nektar Hub">
        <svg class="dia" viewBox="0 16 1000 ${vbHeight}" role="img">
          <defs>
            <radialGradient id="liveHubGlow" cx="50%" cy="50%" r="50%">
              <stop offset="0%" stop-color="${glowColor}" stop-opacity="${lawHot ? "0.34" : "0.24"}" />
              <stop offset="100%" stop-color="${glowColor}" stop-opacity="0" />
            </radialGradient>
            <linearGradient id="glassWallFill" x1="0%" y1="0%" x2="100%" y2="100%">
              <stop offset="0%" stop-color="#f6f1e7" stop-opacity="0.09" />
              <stop offset="50%" stop-color="#f7991b" stop-opacity="0.045" />
              <stop offset="100%" stop-color="#110e0d" stop-opacity="0.28" />
            </linearGradient>
            <linearGradient id="glassDividerFade" x1="0%" y1="0%" x2="0%" y2="100%">
              <stop offset="0%" stop-color="${glowColor}" stop-opacity="0" />
              <stop offset="22%" stop-color="${glowColor}" stop-opacity="0.34" />
              <stop offset="78%" stop-color="${glowColor}" stop-opacity="0.34" />
              <stop offset="100%" stop-color="${glowColor}" stop-opacity="0" />
            </linearGradient>
            <clipPath id="wallLogoClip">
              <rect x="${logoX}" y="${logoY}" width="${logoSize}" height="${logoSize}" rx="13" />
            </clipPath>
          </defs>

          <text class="dia-group" x="147" y="38" text-anchor="middle">Connected agents (${agents.length}) · click for View-As</text>
          <text class="dia-group" x="500" y="38" text-anchor="middle">Outside the AI · click for Active Law</text>
          <text class="dia-group" x="853" y="38" text-anchor="middle">3 Access Zones · ${totalFrags} fragment(s)</text>

          <line x1="500" y1="${topPad - 10}" x2="500" y2="${vbHeight - 4}" stroke="url(#glassDividerFade)" stroke-width="1.5" stroke-dasharray="4 4" />

          ${leftNodes.length
            ? leftNodes.map((a, idx) => {
                const y = agentY(idx, leftNodes.length);
                const cy = y + 24;
                if (a.overflow) {
                  return `<g class="dia-node dia-more-node" id="hub-more-agents">
                    <rect x="34" y="${y}" width="226" height="48" rx="11" />
                    <text class="dia-name" x="50" y="${y + 21}">${esc(a.label)}</text>
                    <text class="dia-sub" x="50" y="${y + 37}">${esc(a.sub)}</text>
                  </g>`;
                }
                const targetY = centerY - 54 + (idx / Math.max(1, visibleAgents.length - 1)) * 108;
                const portY = visibleAgents.length === 1 ? centerY : targetY;
                return `<path class="dia-line ok ${a.hot ? "hot" : ""}" d="M260 ${cy} C342 ${cy} 360 ${portY} ${wallX} ${portY}" />
                  <circle class="dia-wall-port ${a.hot ? "hot" : ""}" cx="${wallX}" cy="${portY}" r="3.2" />
                  <g class="dia-node ${a.hot ? "pulse-hot" : ""}" data-hub-agent="${esc(a.id)}">
                    <rect x="34" y="${y}" width="226" height="48" rx="11" />
                    <text class="dia-name" x="50" y="${y + 21}">${esc(a.label)}</text>
                    <text class="dia-sub" x="50" y="${y + 37}">${esc(a.sub)}</text>
                  </g>`;
              }).join("")
            : (() => {
                const y = centerY - 24;
                return `<path class="dia-line ok" d="M260 ${centerY} L${wallX} ${centerY}" />
                <g class="dia-node" id="hub-connect-empty">
                  <rect x="34" y="${y}" width="226" height="48" rx="11" />
                  <text class="dia-name" x="50" y="${y + 21}">No agents connected</text>
                  <text class="dia-sub" x="50" y="${y + 37}">click to connect Claude / Cursor…</text>
                </g>`;
              })()}

          ${rightNodes.map((n, idx) => {
            const y = rightY(idx);
            const cy = y + 26;
            const lineKind = n.cls === "warn" ? "warn" : n.cls === "zone-public-node" ? "pub" : "work";
            const startX = n.sealed ? wallRight + 11 : wallRight;
            const sealBadge = n.sealed
              ? `<g class="dia-badge warn" transform="translate(${wallRight}, ${cy})">
                  <circle cx="0" cy="0" r="10.5" />
                  <rect x="-4" y="-1" width="8" height="6" rx="1.4" />
                  <path d="M-2.6 -1 V-3.2 A2.6 2.6 0 0 1 2.6 -3.2 V-1" />
                </g>`
              : `<circle class="dia-wall-port ${lineKind} ${n.hot ? "hot" : ""}" cx="${wallRight}" cy="${cy}" r="3.2" />`;
            return `<path class="dia-line ${lineKind} ${n.hot ? "hot" : ""}" d="M${startX} ${cy} C642 ${cy} 662 ${cy} 740 ${cy}" />
              ${sealBadge}
              <g class="dia-node ${n.cls} ${n.hot ? "pulse-hot" : ""}" id="${esc(n.id)}">
                <rect x="740" y="${y}" width="226" height="52" rx="11" />
                <text class="dia-name" x="756" y="${y + 22}">${esc(n.title)}</text>
                <text class="dia-sub" x="756" y="${y + 39}">${esc(n.sub)}</text>
              </g>`;
          }).join("")}

          <g class="dia-wall ${wallHotCls}" id="hub-center-core" role="button" aria-label="Open Active Law Gate">
            <ellipse cx="500" cy="${centerY}" rx="124" ry="126" fill="url(#liveHubGlow)" />
            <rect class="dia-wall-pane" x="${wallX}" y="${wallTop}" width="${wallW}" height="${wallH}" rx="18" fill="url(#glassWallFill)" />
            <line class="dia-wall-glint" x1="${wallX + 18}" y1="${wallTop + 1}" x2="${wallRight - 18}" y2="${wallTop + 1}" />
            <image href="/logo.svg" x="${logoX}" y="${logoY}" width="${logoSize}" height="${logoSize}" clip-path="url(#wallLogoClip)" />
            <rect class="dia-wall-logo-ring" x="${logoX}" y="${logoY}" width="${logoSize}" height="${logoSize}" rx="13" />
            <line class="dia-wall-rule" x1="${wallX + 26}" y1="${logoY + logoSize + 18}" x2="${wallRight - 26}" y2="${logoY + logoSize + 18}" />
            <text class="dia-wall-title" x="500" y="${logoY + logoSize + 39}" text-anchor="middle">GLASS WALL</text>
            <text class="dia-wall-sub" x="500" y="${logoY + logoSize + 57}" text-anchor="middle">Active Law · ${lawCnt} armed</text>
            <text class="dia-wall-blocked ${totalBlocked24h > 0 ? "has-blocks" : ""}" x="500" y="${logoY + logoSize + 75}" text-anchor="middle">${totalBlocked24h} blocked (24h)</text>
          </g>
        </svg>
      </div>
    </section>

    <div id="live-needs-you"></div>

    <div class="mid-grid">
      <section class="card">
        <div class="section-head">
          <h2 class="section-title">Fragment Todos <span class="pill" id="live-todo-cnt">0</span></h2>
          <div style="display:flex;gap:6px">
            <button id="live-new-frag" class="ghost-btn sm" type="button">+ Fragment</button>
            <button id="live-add-todo-btn" class="icon-btn sm" type="button" title="Add Fragment Todo">+</button>
          </div>
        </div>
        <form id="live-todo-form" class="inline-form hidden" style="margin-bottom:8px">
          <input id="live-todo-in" class="text-input" type="text" placeholder="Add fragment task for ${esc(sp)}…" autocomplete="off">
          <button class="primary-btn sm" type="submit">Save</button>
        </form>
        <div id="live-todos-list"></div>
      </section>

      <section class="card">
        <div class="section-head">
          <h2 class="section-title">Live Event Stream <span class="pill mono" id="live-pulse-cnt">0</span></h2>
          <button id="live-all-proofs" class="ghost-btn sm" type="button">Proofs →</button>
        </div>
        <div id="live-pulse-filters" class="pulse-filters"></div>
        <div id="live-pulse-list" class="pulse-scroll"></div>
      </section>
    </div>`;

  root.querySelector("#hub-center-core").onclick = () => switchTab("law");
  root.querySelector("#hub-node-public").onclick = () => switchTab("memory", { zone: "Public" });
  root.querySelector("#hub-node-working").onclick = () => switchTab("memory", { zone: "Working Memory" });
  root.querySelector("#hub-node-vault").onclick = () => switchTab("memory", { zone: "Locked Vault" });
  const emptyConn = root.querySelector("#hub-connect-empty");
  if (emptyConn) emptyConn.onclick = () => openOverflowView("agents");
  const moreAgents = root.querySelector("#hub-more-agents");
  if (moreAgents) moreAgents.onclick = () => openOverflowView("agents");
  root.querySelectorAll("[data-hub-agent]").forEach((g) => {
    g.onclick = () => switchTab("memory", { viewer: "agent", clientId: g.dataset.hubAgent });
  });
  root.querySelector("#live-new-frag").onclick = () => openNewFragmentModal({ space: sp });
  root.querySelector("#live-all-proofs").onclick = () => switchTab("proofs");

  const tf = root.querySelector("#live-todo-form");
  root.querySelector("#live-add-todo-btn").onclick = () => {
    tf.classList.toggle("hidden");
    if (!tf.classList.contains("hidden")) root.querySelector("#live-todo-in").focus();
  };
  tf.onsubmit = async (ev) => {
    ev.preventDefault();
    const inp = root.querySelector("#live-todo-in");
    const txt = inp.value.trim();
    if (!txt) return;
    try {
      await apiFetch("/api/memory/v1/todos", { method: "POST", body: { space: sp, text: txt } });
      inp.value = "";
      tf.classList.add("hidden");
      await refreshAll();
    } catch (e) { showToast(e.message, true); }
  };

  renderNeedsYouAndDefenseDigest(root.querySelector("#live-needs-you"));
  renderLiveTodos(root.querySelector("#live-todos-list"), root.querySelector("#live-todo-cnt"));
  renderLivePulse(root.querySelector("#live-pulse-list"), root.querySelector("#live-pulse-filters"), root.querySelector("#live-pulse-cnt"));
}

function renderNeedsYouAndDefenseDigest(container) {
  const rows = [];
  const dismissed = state.host.dismissed || {};

  for (const e of state.escalations) {
    if (e.kind === "gate_strict" || e.escalationKind === "gate_strict") {
      const m = String(e.destSummary || "").match(/^([^·]+)·\s*([^:]+):\s*(.*)$/);
      const ag = (m ? m[1] : "agent").trim();
      const tc = (m ? m[2] : "shell").trim();
      const prefMatch = String(e.escalationReason || "").match(/suggest prefix "([^"]+)"/);
      const pref = prefMatch ? prefMatch[1] : (m ? m[3] : "").trim();
      rows.push(`<div class="alert-row" data-esc-row="${esc(e.id)}">
        <div style="flex:1;min-width:0">
          <div><strong>Strict Glass Wall Held:</strong> ${esc(e.destSummary || e.escalationReason || e.id)}</div>
          <label class="section-sub" style="display:inline-flex;gap:4px;align-items:center;margin-top:2px">
            <input type="checkbox" data-esc-allproj="${esc(e.id)}"> All my projects (base safety shard)
          </label>
        </div>
        <div style="display:flex;gap:6px;flex-wrap:wrap">
          <button class="ghost-btn sm" data-esc="${esc(e.id)}" data-act="approve" type="button">Allow Once</button>
          ${pref ? `<button class="primary-btn sm" data-esc-always="${esc(e.id)}" data-esc-ag="${esc(ag)}" data-esc-tc="${esc(tc)}" data-esc-sp="${esc(e.shard || state.activeSpace)}" data-esc-pref="${esc(pref)}" type="button">Allow Always</button>` : ""}
          <button class="ghost-btn sm" data-esc="${esc(e.id)}" data-act="deny" type="button">Deny</button>
        </div>
      </div>`);
      continue;
    }
    rows.push(`<div class="alert-row">
      <span><strong>Operator Confirmation Held:</strong> ${esc(e.summary || e.escalationReason || e.command || e.id)}</span>
      <div style="display:flex;gap:6px">
        <button class="primary-btn sm" data-esc="${esc(e.id)}" data-act="approve" type="button">Allow</button>
        <button class="ghost-btn sm" data-esc="${esc(e.id)}" data-act="deny" type="button">Deny</button>
      </div>
    </div>`);
  }

  for (const d of (state.ruleDrafts || []).slice(0, 4)) {
    const expl = (d.explainedRules || []).map((x) => x.plainSentence || x.rawClause || "").filter(Boolean).join(" · ");
    rows.push(`<div class="alert-row">
      <div style="flex:1;min-width:0">
        <div><strong>Agent Rule Draft (${esc(d.draftedBy || "agent")}):</strong> ${esc(expl || d.prose || d.id)}</div>
        ${d.prose ? `<div class="section-sub">Prose: "${esc(d.prose)}" · Scope: ${esc(d.scope === "system" ? "All Agents" : d.shard)}</div>` : ""}
        <details style="margin-top:3px"><summary class="section-sub" style="cursor:pointer">Inspect iLang draft</summary>
          <pre class="mono" style="font-size:11px;margin-top:4px;white-space:pre-wrap">${esc(d.ilangSource || "")}</pre>
        </details>
      </div>
      <div style="display:flex;gap:6px;flex-wrap:wrap">
        <button class="primary-btn sm" data-draft-id="${esc(d.id)}" data-draft-act="approve" type="button">Confirm &amp; Arm</button>
        <button class="ghost-btn sm" data-draft-id="${esc(d.id)}" data-draft-act="deny" type="button">Dismiss</button>
      </div>
    </div>`);
  }

  for (const u of (state.undoQueue || []).slice(0, 2)) {
    rows.push(`<div class="alert-row">
      <span><strong>5-Min Pre-Anchor Undo Window:</strong> auto-saved fragment #${esc(u.seq || "")} (${esc(u.remainingSec || 0)}s left)</span>
      <button class="ghost-btn sm" data-undo="${esc(u.id || "")}" type="button">Undo Save</button>
    </div>`);
  }

  const dig = state.defenseDigest || {};
  const blocked = Number(dig.blockedInjections || 0) + Number(dig.blockedSizeAnomalies || 0) + Number(dig.blockedTamperAttempts || 0);
  const siphoned = Number(dig.siphonedLockBlocks || 0);
  const harvested = Number(dig.harvestedSecretDoors || 0);
  const authConf = Number(dig.authorityConflicts || 0);
  if (blocked > 0 || siphoned > 0 || harvested > 0 || authConf > 0) {
    const parts = [];
    if (blocked > 0) parts.push(`${blocked} untrusted injection/tamper write(s) blocked`);
    if (siphoned > 0) parts.push(`${siphoned} [!LOCK] span(s) sealed`);
    if (harvested > 0) parts.push(`${harvested} inline key(s) swapped to Secret Doors`);
    if (authConf > 0) parts.push(`${authConf} fragment(s) flagged against Authority`);
    rows.push(`<div class="banner banner-info">
      <span><strong>24h Memory Defense Digest:</strong> ${esc(parts.join(" · "))}</span>
      <button class="ghost-btn sm" data-go-law="1" type="button">Inspect Active Law →</button>
    </div>`);
  }

  if (Number(state.hygiene.driftedNotes || 0) > 0 && !dismissed.drift) {
    rows.push(`<div class="alert-row">
      <span><strong>&lt;2 ms CodePin Drift:</strong> ${state.hygiene.driftedNotes} fragment(s) cite code files edited since commit</span>
      <button class="ghost-btn sm" data-go-memory="1" type="button">Review in Memory →</button>
    </div>`);
  }

  for (const cand of (state.ruledOutCandidates || []).slice(0, 2)) {
    const key = `ro:${cand.sessionId}`;
    if (dismissed[key]) continue;
    rows.push(`<div class="alert-row">
      <span><strong>Failed attempt noticed:</strong> ${esc(cand.rejected)} <span class="section-sub">(${esc(cand.space || state.activeSpace)})</span></span>
      <div style="display:flex;gap:6px">
        <button class="primary-btn sm" data-ro-sid="${esc(cand.sessionId)}" data-ro-sp="${esc(cand.space || state.activeSpace)}" type="button">Save as Ruled Out</button>
        <button class="ghost-btn sm" data-ro-dismiss="${esc(key)}" type="button">Dismiss</button>
      </div>
    </div>`);
  }

  const bal = Number(state.wallet.summary.balanceSats ?? state.judge.balanceSats ?? 0);
  if (state.wallet.hasPaidMounts && bal < (state.wallet.lowAlertSats || 500)) {
    rows.push(`<div class="alert-row">
      <span><strong>Trusted Mount Balance Low:</strong> ${formatSats(bal)}</span>
      <button class="ghost-btn sm" data-go-wallet="1" type="button">Wallet →</button>
    </div>`);
  }

  if (!rows.length) {
    container.innerHTML = "";
    return;
  }
  container.innerHTML = `<div class="stack-list">${rows.join("")}</div>`;
  container.querySelectorAll("[data-esc]").forEach((b) => {
    b.onclick = async () => {
      try {
        await apiFetch(`/api/judge/v1/escalations/${encodeURIComponent(b.dataset.esc)}/decide`, {
          method: "POST",
          body: { approve: b.dataset.act === "approve" },
        });
        showToast(b.dataset.act === "approve" ? "Approved single-use escalation" : "Denied escalation");
        refreshAll();
      } catch (e) { showToast(e.message, true); }
    };
  });
  container.querySelectorAll("[data-esc-always]").forEach((b) => {
    b.onclick = async () => {
      const id = b.dataset.escAlways;
      const allProjects = Boolean(container.querySelector(`[data-esc-allproj="${id}"]`)?.checked);
      try {
        await apiFetch("/api/host/glass-wall/allow", {
          method: "POST",
          body: {
            agent: b.dataset.escAg,
            toolClass: b.dataset.escTc,
            space: b.dataset.escSp,
            allProjects,
            prefix: b.dataset.escPref,
            escalationId: id,
          },
        });
        showToast(`Committed "${b.dataset.escPref}" to Law Book`);
        refreshAll();
      } catch (e) { showToast(e.message, true); }
    };
  });
  container.querySelectorAll("[data-draft-id]").forEach((b) => {
    b.onclick = async () => {
      const approve = b.dataset.draftAct === "approve";
      try {
        await apiFetch(`/api/judge/v1/rules/drafts/${encodeURIComponent(b.dataset.draftId)}/decide`, {
          method: "POST",
          body: { approve },
        });
        showToast(approve ? "Confirmed & armed iLang rule" : "Dismissed rule draft");
        refreshAll();
      } catch (e) { showToast(e.message, true); }
    };
  });
  container.querySelectorAll("[data-undo]").forEach((b) => {
    b.onclick = async () => {
      try {
        await apiFetch("/api/memory/v1/grace/undo", { method: "POST", body: { captureId: b.dataset.undo } });
        showToast("Undid auto-captured fragment");
        refreshAll();
      } catch (e) { showToast(e.message, true); }
    };
  });
  const gl = container.querySelector("[data-go-law]");
  if (gl) gl.onclick = () => switchTab("law");
  const gb = container.querySelector("[data-go-memory]");
  if (gb) gb.onclick = () => switchTab("memory");
  const gw = container.querySelector("[data-go-wallet]");
  if (gw) gw.onclick = () => openOverflowView("oracles", { subtab: "wallet" });
  container.querySelectorAll("[data-ro-sid]").forEach((b) => {
    b.onclick = async () => {
      try {
        await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(b.dataset.roSp)}/ruled-out/from-session`, {
          method: "POST",
          body: { sessionId: b.dataset.roSid, reason: "failed in prior session (confirmed from Needs You)" },
        });
        showToast("Saved Ruled Out card");
        refreshAll();
      } catch (e) { showToast(e.message, true); }
    };
  });
  container.querySelectorAll("[data-ro-dismiss]").forEach((b) => {
    b.onclick = () => {
      state.host.dismissed = { ...(state.host.dismissed || {}), [b.dataset.roDismiss]: true };
      renderNeedsYouAndDefenseDigest(container);
    };
  });
}

function renderLiveTodos(el, cntEl) {
  const active = (state.todos || []).filter((t) => !t.done);
  cntEl.textContent = String(active.length);
  if (!active.length) {
    el.innerHTML = `<div class="empty-quiet">No open fragment todos in active Spaces.</div>`;
    return;
  }
  el.innerHTML = active.slice(0, 6).map((t) => `
    <div class="todo-item">
      <input type="checkbox" data-td-id="${esc(t.id)}" data-td-sp="${esc(t.space || "")}" data-td-txt="${esc(t.text || "")}" data-td-src="${esc(t.source || "memory")}">
      <span style="flex:1">${esc(t.text || "")}</span>
      <span class="pill mono">${esc(t.space || "personal")}${t.seq ? `#${t.seq}` : ""}</span>
    </div>`).join("");
  el.querySelectorAll("input[type=checkbox]").forEach((cb) => {
    cb.onchange = async () => {
      try {
        await apiFetch("/api/memory/v1/todos/toggle", {
          method: "POST",
          body: { id: cb.dataset.tdId, space: cb.dataset.tdSp, text: cb.dataset.tdTxt, source: cb.dataset.tdSrc, done: true },
        });
        refreshAll();
      } catch (e) { showToast(e.message, true); }
    };
  });
}

function renderLivePulse(el, filterBarEl, cntEl) {
  const all = buildUnifiedEvents();
  const agents = Array.from(new Set(all.map((e) => e.agent).filter(Boolean))).sort();
  const outcomes = Array.from(new Set(all.map((e) => e.badge).filter(Boolean))).sort();

  const applyFilter = () => all.filter((e) => {
    if (liveFilterState.agent && e.agent !== liveFilterState.agent) return false;
    if (liveFilterState.zone && e.zone !== liveFilterState.zone) return false;
    if (liveFilterState.outcome && e.badge !== liveFilterState.outcome) return false;
    return true;
  });

  if (filterBarEl) {
    filterBarEl.innerHTML = `
      <select id="pf-agent" class="select-input" aria-label="Filter by agent">
        <option value="">All agents</option>
        ${agents.map((a) => `<option value="${esc(a)}"${liveFilterState.agent === a ? " selected" : ""}>${esc(KNOWN_AGENT_LABELS[a] || a)}</option>`).join("")}
      </select>
      <select id="pf-zone" class="select-input" aria-label="Filter by zone">
        <option value="">All zones</option>
        ${["Public", "Working Memory", "Locked Vault", "Active Law"].map((z) => `<option value="${esc(z)}"${liveFilterState.zone === z ? " selected" : ""}>${esc(z)}</option>`).join("")}
      </select>
      <select id="pf-out" class="select-input" aria-label="Filter by outcome">
        <option value="">All events</option>
        ${outcomes.map((o) => `<option value="${esc(o)}"${liveFilterState.outcome === o ? " selected" : ""}>${esc(o)}</option>`).join("")}
      </select>`;
    filterBarEl.querySelector("#pf-agent").onchange = (ev) => { liveFilterState.agent = ev.target.value; renderLivePulse(el, filterBarEl, cntEl); };
    filterBarEl.querySelector("#pf-zone").onchange = (ev) => { liveFilterState.zone = ev.target.value; renderLivePulse(el, filterBarEl, cntEl); };
    filterBarEl.querySelector("#pf-out").onchange = (ev) => { liveFilterState.outcome = ev.target.value; renderLivePulse(el, filterBarEl, cntEl); };
  }

  const filtered = applyFilter();
  const grouped = [];
  for (const ev of filtered) {
    const prev = grouped[grouped.length - 1];
    if (prev && prev.agent === ev.agent && prev.zone === ev.zone && prev.label === ev.label && prev.badge === ev.badge) prev.count++;
    else grouped.push(Object.assign({ count: 1 }, ev));
  }
  if (cntEl) cntEl.textContent = filtered.length === all.length ? `${all.length}` : `${filtered.length}/${all.length}`;

  if (!grouped.length) {
    el.innerHTML = `<div class="empty-quiet">${all.length ? "No events match these filters." : "Waiting for real agent fragment recalls, saves, or Active Law gate checks…"}</div>`;
    return;
  }
  el.innerHTML = grouped.map((e, i) => `
    <div class="pulse-item" data-pulse-idx="${i}">
      <span class="pulse-time">${e.ts ? new Date(e.ts).toTimeString().slice(0, 8) : "--:--:--"}</span>
      <span class="pulse-topic">${esc(KNOWN_AGENT_LABELS[e.agent] || e.agent)}</span>
      <span class="pulse-zone">${esc(e.zone)}</span>
      <span class="pulse-msg mono">${esc(e.label)}${e.count > 1 ? ` ×${e.count}` : ""}</span>
      <span class="pill ${e.cls}">${esc(e.badge)}</span>
    </div>`).join("");
  el.querySelectorAll("[data-pulse-idx]").forEach((row) => {
    const item = grouped[Number(row.dataset.pulseIdx)];
    row.onclick = () => {
      if (item.tab === "law") switchTab("law");
      else if (["Public", "Working Memory", "Locked Vault"].includes(item.zone)) {
        switchTab("memory", item.seq ? { selectSeq: item.seq, zone: item.zone } : { zone: item.zone });
      } else switchTab("memory", item.seq ? { selectSeq: item.seq } : {});
    };
  });
}
