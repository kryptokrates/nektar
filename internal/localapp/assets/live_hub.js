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

export function renderLiveView() {
  const root = document.getElementById("view-live");
  if (!root) return;

  const sp = state.activeSpace || "personal";
  const h = state.hygiene || {};
  const totalFrags = Number(h.publicNotes || 0) + Number(h.workingMemoryNotes || 0) + Number(h.lockedVaultNotes || 0);
  const lockedCnt = Number(h.lockedVaultNotes || 0);
  const doorsCnt = Object.keys((state.doorsHall && state.doorsHall.doors) || {}).length;
  const lawCnt = ((state.activeLaw && state.activeLaw.activeLaw) || []).length;

  const dig = state.defenseDigest || {};
  const gateBlocked = (state.host.gate || []).filter((g) => String(g.decision || "").toUpperCase() === "BLOCKED").length;
  const defBlocked = Number(dig.blockedInjections || 0) + Number(dig.blockedSizeAnomalies || 0) + Number(dig.blockedTamperAttempts || 0);
  const totalBlocked24h = gateBlocked + defBlocked;

  // Pick 3 representative agents on the left of the Startpage Hub SVG.
  const docked = (state.clients || []).filter((c) => c.docked);
  const defaults = [
    { id: "claude", label: "Claude Code", sub: "saves & recalls fragments" },
    { id: "cursor", label: "Cursor", sub: "recalls verified fixes" },
    { id: "hermes", label: "Hermes", sub: "guarded 24/7 assistant" },
  ];
  const slots = [0, 1, 2].map((i) => {
    const c = docked[i] || (state.clients || [])[i] || defaults[i];
    const id = c.id || defaults[i].id;
    const hot = Date.now() - (state.lastPulseAt || 0) < 4000 && String(state.lastPulseAgent || "").toLowerCase().includes(id);
    const sub = c.docked ? (c.calls ? `${c.calls} session(s) · connected` : "connected · MCP + hooks") : (c.sub || "click to connect");
    return { id, label: c.label || id, sub, hot };
  });

  const onlineLabel = state.judge.online && state.memory.online
    ? "Protected · Brain & Active Law"
    : state.host.booting ? "Starting engines…" : "Stopped";

  root.innerHTML = `
    <section class="stage">
      <div class="stage-head">
        <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap">
          <span class="pill ${state.judge.online && state.memory.online ? "pill-ok" : "pill-warn"}">${esc(onlineLabel)}</span>
          <span class="section-sub mono">${esc(sp)} · ${totalFrags} fragment(s) · ${lawCnt} Active Law gate(s)</span>
        </div>
        <div style="display:flex;align-items:center;gap:6px">
          <span class="section-sub">${state.host.offline ? "Offline mode" : "Local loopback only"} · v${esc(state.host.version || "")}</span>
        </div>
      </div>

      <div class="dia-wrap" aria-label="Interactive Nektar Hub">
        <svg class="dia" viewBox="0 22 1000 326" role="img">
          <defs>
            <radialGradient id="liveHubGlow" cx="50%" cy="50%" r="50%">
              <stop offset="0%" stop-color="#f7991b" stop-opacity="0.28" />
              <stop offset="100%" stop-color="#f7991b" stop-opacity="0" />
            </radialGradient>
          </defs>

          <text class="dia-group" x="150" y="46" text-anchor="middle">Connected agents · click to simulate View-As</text>
          <text class="dia-group bad" x="850" y="72" text-anchor="middle">Enforced outside the LLM</text>
          <text class="dia-group vault" x="850" y="336" text-anchor="middle">Mathematically isolated</text>

          <path id="lpA" class="dia-line ok" d="M260 100 C350 100 360 196 436 196" />
          <path id="lpB" class="dia-line ok" d="M260 196 L436 196" />
          <path id="lpC" class="dia-line ok" d="M260 292 C350 292 360 196 436 196" />
          <path id="lpD" class="dia-line bad" d="M740 118 C650 118 640 196 564 196" />
          <path id="lpE" class="dia-line warn" d="M740 274 C650 274 640 196 564 196" />

          <circle class="dia-dot" r="4.8"><animateMotion dur="2.4s" repeatCount="indefinite" keyPoints="0;1;0" keyTimes="0;0.5;1" calcMode="linear"><mpath href="#lpA" /></animateMotion></circle>
          <circle class="dia-dot" r="4.8"><animateMotion dur="2.4s" begin="0.8s" repeatCount="indefinite" keyPoints="0;1;0" keyTimes="0;0.5;1" calcMode="linear"><mpath href="#lpB" /></animateMotion></circle>
          <circle class="dia-dot" r="4.8"><animateMotion dur="2.4s" begin="1.6s" repeatCount="indefinite" keyPoints="0;1;0" keyTimes="0;0.5;1" calcMode="linear"><mpath href="#lpC" /></animateMotion></circle>
          <circle class="dia-dot bad" r="4.8"><animateMotion dur="1.8s" repeatCount="indefinite" keyPoints="0;0.47" keyTimes="0;1" calcMode="linear"><mpath href="#lpD" /></animateMotion></circle>
          <circle class="dia-dot warn" r="4.8"><animateMotion dur="1.8s" begin="0.9s" repeatCount="indefinite" keyPoints="0;0.47" keyTimes="0;1" calcMode="linear"><mpath href="#lpE" /></animateMotion></circle>

          ${slots.map((s, idx) => {
            const y = [72, 168, 264][idx];
            return `<g class="dia-node ${s.hot ? "pulse-hot" : ""}" data-hub-agent="${esc(s.id)}">
              <rect x="40" y="${y}" width="220" height="56" rx="12" />
              <text class="dia-name" x="58" y="${y + 24}">${esc(s.label)}</text>
              <text class="dia-sub" x="58" y="${y + 43}">${esc(s.sub)}</text>
            </g>`;
          }).join("")}

          <g class="dia-node bad" id="hub-node-denied">
            <rect x="740" y="90" width="220" height="56" rx="12" />
            <text class="dia-name" x="758" y="114">Active Law Gate</text>
            <text class="dia-sub" x="758" y="133">${totalBlocked24h} blocked (24h) · ${lawCnt} armed</text>
          </g>
          <g class="dia-node warn" id="hub-node-vault">
            <rect x="740" y="246" width="220" height="56" rx="12" />
            <text class="dia-name" x="758" y="270">Locked Vault &amp; Doors</text>
            <text class="dia-sub" x="758" y="289">${lockedCnt} [!LOCK] · ${doorsCnt} Secret Doors</text>
          </g>

          <g class="dia-badge bad"><circle cx="647" cy="158" r="13" /><path d="M642 153 L652 163 M652 153 L642 163" /></g>
          <text class="dia-tag bad" x="647" y="186" text-anchor="middle">DENIED</text>
          <g class="dia-badge warn"><circle cx="647" cy="236" r="13" /><rect x="641.5" y="235" width="11" height="8" rx="1.5" /><path d="M644 235 v-3 a3 3 0 0 1 6 0 v3" /></g>
          <text class="dia-tag warn" x="647" y="218" text-anchor="middle">HIDDEN</text>

          <g class="dia-hub-hit" id="hub-center-core">
            <circle cx="500" cy="196" r="112" fill="url(#liveHubGlow)" />
            <circle class="dia-hub" cx="500" cy="196" r="58" />
            <image href="/logo.svg" x="470" y="166" width="60" height="60" />
            <text class="dia-name" x="500" y="282" text-anchor="middle">${esc(sp)}</text>
            <text class="dia-sub" x="500" y="301" text-anchor="middle">${totalFrags} fragments · click to inspect</text>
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
          <h2 class="section-title">Live Fragment &amp; Gate Pulse</h2>
          <button id="live-all-proofs" class="ghost-btn sm" type="button">Proofs →</button>
        </div>
        <div id="live-pulse-list"></div>
      </section>
    </div>`;

  root.querySelector("#hub-center-core").onclick = () => switchTab("brain");
  root.querySelector("#hub-node-denied").onclick = () => switchTab("law");
  root.querySelector("#hub-node-vault").onclick = () => switchTab("brain", { zone: "Locked Vault" });
  root.querySelectorAll("[data-hub-agent]").forEach((g) => {
    g.onclick = () => switchTab("brain", { viewer: "agent", clientId: g.dataset.hubAgent });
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
  renderLivePulse(root.querySelector("#live-pulse-list"));
}

function renderNeedsYouAndDefenseDigest(container) {
  const rows = [];
  const dismissed = state.host.dismissed || {};

  for (const e of state.escalations) {
    rows.push(`<div class="alert-row">
      <span><strong>Operator Confirmation Held:</strong> ${esc(e.summary || e.command || e.id)}</span>
      <div style="display:flex;gap:6px">
        <button class="primary-btn sm" data-esc="${esc(e.id)}" data-act="approve" type="button">Allow</button>
        <button class="ghost-btn sm" data-esc="${esc(e.id)}" data-act="deny" type="button">Deny</button>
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
      <button class="ghost-btn sm" data-go-brain="1" type="button">Review in Brain →</button>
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
        await apiFetch(`/api/judge/v1/escalations/${encodeURIComponent(b.dataset.esc)}/${b.dataset.act}`, { method: "POST", body: {} });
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
  const gb = container.querySelector("[data-go-brain]");
  if (gb) gb.onclick = () => switchTab("brain");
  const gw = container.querySelector("[data-go-wallet]");
  if (gw) gw.onclick = () => openOverflowView("oracles", { subtab: "wallet" });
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

function renderLivePulse(el) {
  const raw = [];
  for (const g of state.host.gate || []) {
    const blocked = String(g.decision || "").toUpperCase() === "BLOCKED";
    raw.push({
      ts: (g.atUnix || 0) * 1000,
      agent: g.agent || "gate",
      label: g.why || g.ruleSpace || g.category || "Active Law",
      badge: blocked ? "DENIED" : "PROVEN",
      cls: blocked ? "pill-bad" : "pill-ok",
      tab: "law",
    });
  }
  for (const a of (state.accessLog || []).slice(0, 10)) {
    const fragRef = a.seq ? `${a.shard}#${a.seq}` : (a.shard || "brain");
    raw.push({
      ts: (a.ts || 0) * 1000,
      agent: a.client || "agent",
      label: fragRef,
      badge: a.op || "recall",
      cls: "",
      tab: "brain",
      seq: a.seq || 0,
    });
  }
  raw.sort((a, b) => (b.ts || 0) - (a.ts || 0));
  const grouped = [];
  for (const ev of raw) {
    const prev = grouped[grouped.length - 1];
    if (prev && prev.agent === ev.agent && prev.label === ev.label && prev.badge === ev.badge) prev.count++;
    else grouped.push(Object.assign({ count: 1 }, ev));
  }
  const top = grouped.slice(0, 6);
  if (!top.length) {
    el.innerHTML = `<div class="empty-quiet">Waiting for live agent fragment recall or Active Law gate checks…</div>`;
    return;
  }
  el.innerHTML = top.map((e, i) => `
    <div class="pulse-item" data-pulse-idx="${i}">
      <span class="pulse-time">${e.ts ? new Date(e.ts).toTimeString().slice(0, 5) : "--:--"}</span>
      <span class="pulse-topic">${esc(e.agent)}</span>
      <span class="pulse-msg mono">${esc(e.label)}${e.count > 1 ? ` ×${e.count}` : ""}</span>
      <span class="pill ${e.cls}">${esc(e.badge)}</span>
    </div>`).join("");
  el.querySelectorAll("[data-pulse-idx]").forEach((row) => {
    const item = top[Number(row.dataset.pulseIdx)];
    row.onclick = () => item.tab === "law" ? switchTab("law") : switchTab("brain", item.seq ? { selectSeq: item.seq } : {});
  });
}
