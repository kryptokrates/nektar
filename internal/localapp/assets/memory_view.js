import {
  state,
  esc,
  formatAge,
  renderMarkdownSafe,
  apiFetch,
  showToast,
  openModal,
  closeModal,
  switchTab,
  openNewFragmentModal,
  openNewRuledOutModal,
  openPromoteToLawModal,
  refreshAll,
} from "./app.js";

const memoryState = {
  space: "",
  viewerKind: "owner",
  viewerClient: "",
  viewerKeyring: "",
  query: "",
  since: "",
  domain: "",
  zone: "",
  ruledOutOnly: false,
  whyOpen: false,
  selectedSeq: 0,
  revealedVaultSeq: 0,
  revealedVaultText: "",
  keyrings: [],
  viewRes: null,
  viewError: "",
  recallExplain: null,
  lineage: null,
  moreOpen: false,
};

export async function renderMemoryView(opts = {}) {
  const root = document.getElementById("view-memory");
  if (!root) return;

  const sp = state.activeSpace || "personal";
  if (memoryState.space !== sp) {
    memoryState.space = sp;
    memoryState.selectedSeq = 0;
    memoryState.revealedVaultSeq = 0;
    memoryState.revealedVaultText = "";
  }
  if (opts.viewer) {
    memoryState.viewerKind = opts.viewer;
    memoryState.viewerClient = opts.clientId || "claude";
    memoryState.viewerKeyring = opts.clearanceRoot || "";
  }
  if (opts.zone !== undefined) memoryState.zone = opts.zone;
  if (opts.selectSeq) memoryState.selectedSeq = Number(opts.selectSeq);

  await loadMemoryData(sp);
  paintMemoryStage(root, sp);
}

async function loadMemoryData(sp) {
  memoryState.viewError = "";
  const [krRes, viewRes] = await Promise.all([
    apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/keyrings`).catch(() => ({ keyrings: [] })),
    apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/view-as`, {
      method: "POST",
      body: {
        space: sp,
        viewerKind: memoryState.viewerKind,
        clientId: memoryState.viewerClient,
        clearanceRoot: memoryState.viewerKeyring,
        query: memoryState.query,
        domain: memoryState.domain,
        zone: memoryState.zone,
        limit: 120,
      },
    }).catch((err) => {
      memoryState.viewError = String(err?.message || "Could not load notes for this space.");
      return { fragments: [], currentEpoch: 1, activeLawCount: 0, visibleCount: 0, sealedCount: 0 };
    }),
  ]);
  memoryState.keyrings = krRes.keyrings || [];
  memoryState.viewRes = viewRes;

  if (memoryState.query && memoryState.whyOpen) {
    memoryState.recallExplain = await apiFetch("/api/memory/v1/recall", {
      method: "POST",
      body: {
        space: sp,
        query: memoryState.query,
        domain: memoryState.domain,
        since: memoryState.since,
        explain: true,
        ownerView: memoryState.viewerKind === "owner",
        limit: 20,
      },
    }).catch(() => null);
  } else {
    memoryState.recallExplain = null;
  }

  const frags = viewRes.fragments || [];
  if (!memoryState.selectedSeq || !frags.some((f) => f.seq === memoryState.selectedSeq)) {
    memoryState.selectedSeq = frags.length ? frags[0].seq : 0;
  }
  if (memoryState.selectedSeq > 0) {
    memoryState.lineage = await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/fragments/${memoryState.selectedSeq}/lineage`).catch(() => null);
  } else {
    memoryState.lineage = null;
  }
}

function firstLineSummary(text, fallback) {
  const clean = String(text || "")
    .replace(/^\[⚠[^\]]+\]\s*/g, "")
    .split("\n")
    .map((l) => l.replace(/^[#>*\-\s]+/, "").trim())
    .find((l) => l.length > 0);
  return clean ? clean.slice(0, 88) : fallback;
}

function zoneBadgeClass(z) {
  if (z === "Public") return "zone-public";
  if (z === "Locked Vault") return "zone-vault";
  return "zone-work";
}

function basisLabel(basis) {
  switch (String(basis || "")) {
    case "agent_unverified": return "Saved by AI (unverified)";
    case "grounded": return "Verified against code";
    case "owner_asserted":
    default: return "Saved by you";
  }
}

function hasExplainSignals(exp) {
  return Boolean(exp && Array.isArray(exp.signals) && exp.signals.length > 0);
}

function paintMemoryStage(root, sp) {
  const vr = memoryState.viewRes || { fragments: [] };
  const allFrags = vr.fragments || [];
  const isRuledOut = (f) => f && (f.class === "ruled_out" || String(f.previewText || "").includes("::EXCLUDE{"));
  const frags = memoryState.ruledOutOnly ? allFrags.filter(isRuledOut) : allFrags;
  const sel = frags.find((f) => f.seq === memoryState.selectedSeq) || null;
  const laws = (state.activeLaw && state.activeLaw.activeLaw) || [];
  const spObj = state.spaces.find((s) => (s.repo || s.name) === sp) || { state: "active" };
  const spPaused = spObj.state === "paused";
  const otherWithNotes = (state.spaces || []).filter((s) => (s.repo || s.name) !== sp && Number(s.noteCount || 0) > 0);

  const viewerVal = memoryState.viewerKind === "agent"
    ? `agent:${memoryState.viewerClient}`
    : memoryState.viewerKind === "keyring"
      ? `keyring:${memoryState.viewerKeyring}`
      : memoryState.viewerKind;
  const filterVal = memoryState.ruledOutOnly ? "__ruled_out__" : (memoryState.zone || "");

  const agentNames = { claude: "Claude", cursor: "Cursor", codex: "Codex", hermes: "Hermes", gemini: "Gemini" };
  const agentOpts = Object.entries(agentNames).map(([id, label]) =>
    `<option value="agent:${id}"${viewerVal === `agent:${id}` ? " selected" : ""}>Viewing as: ${label}</option>`
  ).join("");
  const krOpts = memoryState.keyrings.map((k) => {
    const root8 = String(k.clearanceRoot || "").slice(0, 8);
    const st = k.revokedUnix > 0 ? "revoked" : `E${k.minEpoch}..E${k.maxEpoch}`;
    const val = `keyring:${k.clearanceRoot}`;
    return `<option value="${esc(val)}"${viewerVal === val ? " selected" : ""}>Viewing as Key: ${esc(k.label || root8)} (${st})</option>`;
  }).join("");

  const activeViewerName = memoryState.viewerKind === "agent"
    ? (agentNames[memoryState.viewerClient] || memoryState.viewerClient)
    : memoryState.viewerKind === "untrusted"
      ? "a stranger's webpage"
      : memoryState.viewerKind === "keyring"
        ? "a shared Handoff Key"
        : "You";

  const activeLawStrip = laws.length
    ? `<div class="active-law-strip">
        <div>
          <strong style="color:var(--ok)">${laws.length} Hard Rule${laws.length > 1 ? "s" : ""} active</strong>
          <span class="section-sub"> — blocked automatically outside the AI: </span>
          ${laws.slice(0, 3).map((g) => `<span class="pill pill-ok mono">#${g.seq} ${esc((g.targetPattern || g.templateKind || "rule").slice(0, 26))}</span>`).join(" ")}
        </div>
        <button id="br-go-law" class="ghost-btn sm" type="button">Test Rules →</button>
      </div>`
    : "";

  const viewAsBanner = memoryState.viewerKind !== "owner"
    ? `<div class="banner banner-warn">
        <div>
          <strong>Viewing as ${esc(activeViewerName)}</strong>
          <span class="section-sub"> — ${vr.visibleCount || 0} note(s) visible · ${vr.sealedCount || 0} hidden.</span>
        </div>
        <button id="br-reset-owner" class="primary-btn sm" type="button">Back to You</button>
      </div>`
    : "";

  const errBanner = memoryState.viewError
    ? `<div class="banner banner-bad">
        <div><strong>Couldn't load notes for ${esc(sp)}:</strong> ${esc(memoryState.viewError)}</div>
        <button id="br-retry-load" class="ghost-btn sm" type="button">Retry</button>
      </div>`
    : "";

  let whyBanner = "";
  if (memoryState.whyOpen && memoryState.recallExplain) {
    const sup = memoryState.recallExplain.suppressed || {};
    const supParts = [
      sup.lockedWithheld ? `${sup.lockedWithheld} secret(s) hidden` : "",
      sup.paused ? `${sup.paused} paused` : "",
      sup.superseded ? `${sup.superseded} replaced` : "",
      sup.timeFiltered ? `${sup.timeFiltered} older than filter` : "",
      sup.domainFiltered ? `${sup.domainFiltered} other topic` : "",
      sup.authorityDemoted ? `${sup.authorityDemoted} conflicting note(s) ranked lower` : "",
    ].filter(Boolean);
    whyBanner = `<div class="banner banner-info">
      <div>
        <strong>Why these notes matched</strong>
        <span class="section-sub"> — exact keyword, code link &amp; Boss Note matching (zero AI guessing). ${esc(supParts.join(" · ") || "Nothing hidden.")}</span>
      </div>
    </div>`;
  }

  const streamHTML = frags.length
    ? frags.map((f) => {
        const isSel = sel && sel.seq === f.seq;
        const exp = memoryState.recallExplain?.explanations?.[`${sp}#${f.seq}`];
        const sigPills = hasExplainSignals(exp)
          ? exp.signals.slice(0, 2).map((s) => `<span class="pill mono">${esc(s.kind)}</span>`).join("")
          : "";
        const summary = f.visible
          ? firstLineSummary(f.previewText, `Note #${f.seq}`)
          : (f.sealReason || "Hidden from this viewer");
        const dom = f.domain && f.domain !== "default" ? `<span class="pill mono">${esc(f.domain)}</span>` : "";
        return `<button type="button" class="frag-card ${isSel ? "selected" : ""} ${!f.visible && memoryState.viewerKind !== "owner" ? "sealed-dim" : ""}" data-frag-seq="${f.seq}">
          <div class="frag-top">
            <span class="frag-seq">#${f.seq}</span>
            <span class="frag-hdp">${formatAge(f.createdAt)}</span>
          </div>
          <div class="frag-summary">${esc(summary)}</div>
          <div class="frag-meta">
            <span class="pill ${zoneBadgeClass(f.accessZone)}">${esc(f.accessZone)}</span>
            ${dom}
            ${isRuledOut(f) ? `<span class="pill pill-bad">Ruled Out</span>` : ""}
            ${f.enforcedGate ? `<span class="pill pill-ok">Hard Rule</span>` : ""}
            ${f.isAuthority ? `<span class="pill pill-amber">Boss Note</span>` : ""}
            ${f.authorityConflictSeq ? `<span class="pill pill-bad">Conflicts #${f.authorityConflictSeq}</span>` : ""}
            ${f.freshnessStatus === "drifted" || f.freshnessStatus === "stale" ? `<span class="pill pill-warn">${isRuledOut(f) ? "Re-check" : "Code changed"}</span>` : ""}
            ${f.paused ? `<span class="pill pill-warn">Paused</span>` : ""}
            ${sigPills}
          </div>
        </button>`;
      }).join("")
    : `<div class="card mem-empty-list">
        <div class="section-sub"><strong>No notes here${memoryState.query ? " match your search" : ""}.</strong></div>
        <div style="display:flex;flex-direction:column;gap:6px;margin-top:10px">
          <button id="br-empty-add" class="primary-btn sm" type="button">+ Save a note</button>
          ${otherWithNotes.slice(0, 3).map((o) => {
            const oname = o.repo || o.name;
            return `<button type="button" class="ghost-btn sm" data-switch-space="${esc(oname)}">Open ${esc(oname)} (${o.noteCount}) →</button>`;
          }).join("")}
        </div>
      </div>`;

  const moreOpenCls = memoryState.moreOpen ? "" : " hidden";
  root.innerHTML = `
    ${activeLawStrip}
    ${errBanner}
    ${viewAsBanner}
    <div class="card" style="padding:10px 14px">
      <div class="memory-toolbar">
        <input id="br-q" class="text-input" style="flex:1;min-width:180px" type="text" value="${esc(memoryState.query)}" placeholder="Search notes…">
        <select id="br-filter" class="select-input" style="width:154px">
          <option value=""${filterVal === "" ? " selected" : ""}>All notes</option>
          <option value="Working Memory"${filterVal === "Working Memory" ? " selected" : ""}>Working Memory</option>
          <option value="Public"${filterVal === "Public" ? " selected" : ""}>Public</option>
          <option value="Locked Vault"${filterVal === "Locked Vault" ? " selected" : ""}>Locked Vault</option>
          <option value="__ruled_out__"${filterVal === "__ruled_out__" ? " selected" : ""}>Ruled Out</option>
        </select>
        <select id="br-viewas" class="select-input" style="width:190px">
          <option value="owner"${viewerVal === "owner" ? " selected" : ""}>Viewing as: You</option>
          ${agentOpts}
          <option value="untrusted"${viewerVal === "untrusted" ? " selected" : ""}>Viewing as: Stranger (Web)</option>
          ${krOpts}
        </select>
        <div class="menu-wrap">
          <button id="br-more-btn" class="ghost-btn sm" type="button">More ▾</button>
          <div id="br-more-pop" class="popover${moreOpenCls}" style="min-width:236px">
            <div style="padding:4px 8px 6px">
              <label class="field-label" style="margin-bottom:3px">Date range</label>
              <select id="br-since" class="select-input">
                <option value=""${memoryState.since === "" ? " selected" : ""}>All time</option>
                <option value="24h"${memoryState.since === "24h" ? " selected" : ""}>Last 24 hours</option>
                <option value="7d"${memoryState.since === "7d" ? " selected" : ""}>Last 7 days</option>
                <option value="30d"${memoryState.since === "30d" ? " selected" : ""}>Last 30 days</option>
              </select>
            </div>
            <div class="pop-sep"></div>
            <button id="br-ro-new" class="pop-item" type="button"><span>+ Rule out a bad idea…</span></button>
            <button id="br-why-btn" class="pop-item" type="button"><span>${memoryState.whyOpen ? "Hide match reasons" : "Why these results?"}</span></button>
            <button id="br-keys-btn" class="pop-item" type="button"><span>Shared Keys</span><span class="pill">${memoryState.keyrings.length}</span></button>
            <button id="br-triage-btn" class="pop-item" type="button"><span>Health Check</span></button>
            <div class="pop-sep"></div>
            <button id="br-pause-sp" class="pop-item" type="button"><span>${spPaused ? "Resume space for AI" : "Pause space for AI"}</span></button>
          </div>
        </div>
      </div>
    </div>
    ${whyBanner}
    <div class="memory-grid">
      <div class="frag-stream">${streamHTML}</div>
      <div class="stage" id="br-detail-stage">${renderSelectedFragmentHTML(sp, sel, otherWithNotes)}</div>
    </div>`;

  bindBrainEvents(root, sp, sel, spPaused);
}

function renderSelectedFragmentHTML(sp, sel, otherWithNotes) {
  if (!sel) {
    return `<div class="md-preview-body mem-empty-state">
      <div>
        <h3 style="margin:0 0 6px;font-size:16px">Your shared AI notes live here.</h3>
        <div class="section-sub" style="max-width:440px;margin:0 auto">Save a decision, fix, or rule once — every connected AI remembers it, while secrets inside <code>[!LOCK]</code> stay hidden.</div>
        <div style="display:flex;gap:8px;justify-content:center;flex-wrap:wrap;margin-top:14px">
          <button id="br-empty-add-main" class="primary-btn sm" type="button">+ Save a note</button>
          ${(otherWithNotes || []).slice(0, 2).map((o) => {
            const oname = o.repo || o.name;
            return `<button type="button" class="ghost-btn sm" data-switch-space="${esc(oname)}">Open ${esc(oname)} (${o.noteCount}) →</button>`;
          }).join("")}
        </div>
      </div>
    </div>`;
  }
  const lin = memoryState.lineage || {};
  const isVault = sel.accessZone === "Locked Vault";
  const vaultRevealed = isVault && memoryState.revealedVaultSeq === sel.seq;

  let bodyHTML = "";
  if (!sel.visible && !vaultRevealed) {
    bodyHTML = `<div class="banner banner-warn">
      <div>
        <strong>${esc(sel.sealReason || "Hidden note")}</strong>
        <div class="section-sub">${
          isVault && memoryState.viewerKind === "owner"
            ? "Hidden from all AI search, chat bots, and shared keys. You can peek at it briefly here."
            : "This viewer doesn't have permission to read this note."
        }</div>
      </div>
      ${isVault && memoryState.viewerKind === "owner" && sel.path ? `<button id="br-reveal-vault" class="primary-btn sm" type="button">Reveal briefly</button>` : ""}
    </div>`;
  } else {
    const mdText = vaultRevealed ? memoryState.revealedVaultText : sel.previewText;
    bodyHTML = `${vaultRevealed ? `<div class="banner banner-warn" style="margin-bottom:10px"><span>Shown briefly in memory only — switching notes hides it again.</span></div>` : ""}
      ${renderMarkdownSafe(mdText)}`;
  }

  const vertices = (lin.vertices || []).map((v) =>
    `<button type="button" class="pill ${v.seq === sel.seq ? "pill-amber" : ""} mono" style="cursor:pointer" data-jump-seq="${v.seq}">
      #${v.seq} (${esc(v.relation)})
    </button>`
  ).join(" → ");

  const fr = lin.freshness || {};
  const driftDetail = fr.driftedFiles?.length
    ? `Code changed: ${fr.driftedFiles.join(", ")}`
    : fr.missingFiles?.length
      ? `File missing: ${fr.missingFiles.join(", ")}`
      : "Matches current code";
  const decayNote = lin.decayRemainingSec
    ? ` · expires in ${Math.ceil(lin.decayRemainingSec / 86400)}d if unverified`
    : "";
  const domChip = sel.domain && sel.domain !== "default"
    ? `<span class="pill mono">${esc(sel.domain)}</span>`
    : "";

  return `
    <div class="stage-head">
      <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap">
        <span class="frag-seq" style="font-size:15px">#${sel.seq}</span>
        <span class="section-sub">${esc(sp)} · ${formatAge(sel.createdAt)}</span>
      </div>
      <div style="display:flex;gap:5px;flex-wrap:wrap">
        <span class="pill ${zoneBadgeClass(sel.accessZone)}">${esc(sel.accessZone)}</span>
        ${domChip}
        ${sel.isAuthority ? `<span class="pill pill-amber">Boss Note</span>` : ""}
        ${sel.enforcedGate ? `<span class="pill pill-ok">Hard Rule</span>` : ""}
      </div>
    </div>
    <div class="md-preview-body">${bodyHTML}</div>
    <div class="spine-bar">
      <div class="section-sub">
        <strong>${esc(basisLabel(lin.epistemicBasis || sel.epistemicBasis))}</strong>${esc(decayNote)} · ${esc(driftDetail)}
      </div>
      <div style="display:flex;gap:6px;flex-wrap:wrap;padding-top:2px">
        ${!isVault ? `<button id="br-act-law" class="primary-btn sm" type="button">Make Hard Rule…</button>` : ""}
        ${!isVault ? `<button id="br-act-auth" class="ghost-btn sm" type="button">${sel.isAuthority ? "Unpin Boss Note" : "Pin as Boss Note"}</button>` : ""}
        ${(lin.epistemicBasis === "agent_unverified" || sel.authorityConflictSeq) ? `<button id="br-act-confirm" class="ghost-btn sm" type="button">Verify note</button>` : ""}
        ${sel.visible && !isVault ? `<button id="br-act-sup" class="ghost-btn sm" type="button">Edit…</button>` : ""}
        ${!isVault ? `<button id="br-act-refute" class="ghost-btn danger-subtle sm" type="button">Mark Wrong</button>` : ""}
        <button id="br-act-pause" class="ghost-btn sm" type="button">${sel.paused ? "Resume for AI" : "Pause for AI"}</button>
      </div>
      <details class="tech-details">
        <summary>Technical details</summary>
        <div class="section-sub mono" style="margin-top:6px;display:flex;flex-direction:column;gap:4px">
          <div>Ref: ${esc(sp)}#${sel.seq} · Epoch E${sel.epoch || 1} · HDP ${(sel.hdp || "").slice(0, 20)}…</div>
          ${lin.commitHash ? `<div>Commit: ${esc(lin.commitHash.slice(0, 14))}</div>` : ""}
          ${sel.anchorTxid ? `<div>BSV Tx: ${esc(sel.anchorTxid.slice(0, 18))}…</div>` : ""}
          ${vertices ? `<div style="display:flex;align-items:center;gap:4px;flex-wrap:wrap">History: ${vertices}</div>` : ""}
        </div>
      </details>
    </div>`;
}

function bindBrainEvents(root, sp, sel, spPaused) {
  const gl = root.querySelector("#br-go-law");
  if (gl) gl.onclick = () => switchTab("law");

  const rst = root.querySelector("#br-reset-owner");
  if (rst) rst.onclick = () => {
    memoryState.viewerKind = "owner";
    memoryState.viewerClient = "";
    memoryState.viewerKeyring = "";
    renderMemoryView();
  };
  const retry = root.querySelector("#br-retry-load");
  if (retry) retry.onclick = () => renderMemoryView();

  root.querySelectorAll("#br-empty-add, #br-empty-add-main").forEach((b) => {
    b.onclick = () => openNewFragmentModal({ space: sp });
  });
  root.querySelectorAll("[data-switch-space]").forEach((b) => {
    b.onclick = async () => {
      state.activeSpace = b.dataset.switchSpace;
      state.spaceUserSelected = true;
      await refreshAll();
      renderMemoryView();
    };
  });

  const moreBtn = root.querySelector("#br-more-btn");
  const morePop = root.querySelector("#br-more-pop");
  if (moreBtn && morePop) {
    moreBtn.onclick = (e) => {
      e.stopPropagation();
      memoryState.moreOpen = !memoryState.moreOpen;
      morePop.classList.toggle("hidden", !memoryState.moreOpen);
    };
  }

  const qIn = root.querySelector("#br-q");
  qIn.onchange = () => { memoryState.query = qIn.value.trim(); if (memoryState.query) memoryState.whyOpen = true; renderMemoryView(); };
  root.querySelector("#br-since").onchange = (e) => { memoryState.since = e.target.value; memoryState.moreOpen = false; memoryState.whyOpen = Boolean(memoryState.query); renderMemoryView(); };
  root.querySelector("#br-filter").onchange = (e) => {
    const v = e.target.value;
    if (v === "__ruled_out__") {
      memoryState.ruledOutOnly = true;
      memoryState.zone = "";
    } else {
      memoryState.ruledOutOnly = false;
      memoryState.zone = v;
    }
    memoryState.selectedSeq = 0;
    renderMemoryView();
  };
  root.querySelector("#br-viewas").onchange = (e) => {
    const v = e.target.value;
    if (v.startsWith("agent:")) { memoryState.viewerKind = "agent"; memoryState.viewerClient = v.slice(6); memoryState.viewerKeyring = ""; }
    else if (v.startsWith("keyring:")) { memoryState.viewerKind = "keyring"; memoryState.viewerKeyring = v.slice(8); memoryState.viewerClient = ""; }
    else { memoryState.viewerKind = v; memoryState.viewerClient = ""; memoryState.viewerKeyring = ""; }
    memoryState.revealedVaultSeq = 0;
    renderMemoryView();
  };
  root.querySelector("#br-ro-new").onclick = () => { memoryState.moreOpen = false; openNewRuledOutModal({ space: sp }); };
  root.querySelector("#br-why-btn").onclick = () => { memoryState.moreOpen = false; memoryState.whyOpen = !memoryState.whyOpen; renderMemoryView(); };
  root.querySelector("#br-keys-btn").onclick = () => { memoryState.moreOpen = false; openHandoffKeysManagerModal(sp); };
  root.querySelector("#br-triage-btn").onclick = () => { memoryState.moreOpen = false; openHygieneTriageModal(sp); };
  root.querySelector("#br-pause-sp").onclick = async () => {
    memoryState.moreOpen = false;
    await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/state`, { method: "POST", body: { state: spPaused ? "active" : "paused" } });
    showToast(spPaused ? `${sp} resumed` : `${sp} paused for AI agents`);
    await refreshAll();
    renderMemoryView();
  };

  root.querySelectorAll("[data-frag-seq]").forEach((btn) => {
    btn.onclick = () => {
      memoryState.selectedSeq = Number(btn.dataset.fragSeq);
      memoryState.revealedVaultSeq = 0;
      memoryState.revealedVaultText = "";
      renderMemoryView();
    };
  });
  root.querySelectorAll("[data-jump-seq]").forEach((btn) => {
    btn.onclick = () => {
      memoryState.selectedSeq = Number(btn.dataset.jumpSeq);
      renderMemoryView();
    };
  });

  if (!sel) return;
  const rev = root.querySelector("#br-reveal-vault");
  if (rev) {
    rev.onclick = async () => {
      try {
        const res = await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/file?path=${encodeURIComponent(sel.path)}&locked=1`);
        memoryState.revealedVaultSeq = sel.seq;
        memoryState.revealedVaultText = res.text || "";
        paintMemoryStage(root, sp);
      } catch (e) { showToast(e.message, true); }
    };
  }
  const actLaw = root.querySelector("#br-act-law");
  if (actLaw) actLaw.onclick = () => openPromoteToLawModal(sp, sel.seq, sel.previewText);

  const actAuth = root.querySelector("#br-act-auth");
  if (actAuth) {
    actAuth.onclick = async () => {
      try {
        await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/fragments/${sel.seq}/authority`, {
          method: "POST",
          body: { pinned: !sel.isAuthority },
        });
        showToast(sel.isAuthority ? `Unpinned ${sp}#${sel.seq}` : `Pinned ${sp}#${sel.seq} as Legislative Authority (§9)`);
        await refreshAll();
        renderMemoryView();
      } catch (e) { showToast(e.message, true); }
    };
  }
  const actConf = root.querySelector("#br-act-confirm");
  if (actConf) {
    actConf.onclick = async () => {
      try {
        await apiFetch("/api/memory/v1/hygiene/confirm", { method: "POST", body: { space: sp, seq: sel.seq } });
        showToast(`Confirmed ${sp}#${sel.seq} as Owner`);
        renderMemoryView();
      } catch (e) { showToast(e.message, true); }
    };
  }
  const actSup = root.querySelector("#br-act-sup");
  if (actSup) actSup.onclick = () => openNewFragmentModal({ space: sp, supersedes: sel.seq, domain: sel.domain, initialText: sel.previewText });

  const actRef = root.querySelector("#br-act-refute");
  if (actRef) {
    actRef.onclick = () => {
      openModal(
        `Refute Fragment ${sp}#${sel.seq}`,
        `<div class="form-stack">
          <div class="section-sub">Retracts <code>${esc(sp)}#${sel.seq}</code> append-only (history stays auditable).</div>
          <label class="field-label">Why is this wrong or ruled out?</label>
          <input id="rf-why" class="text-input" type="text" value="Refuted by Owner in Memory view">
          <label class="section-sub" style="display:flex;align-items:center;gap:8px;cursor:pointer">
            <input id="rf-ro" type="checkbox" checked>
            Also save a <strong>Ruled Out</strong> warning so future AIs stop retrying it
          </label>
          <div style="display:flex;justify-content:flex-end;gap:8px">
            <button id="rf-cancel" type="button" class="ghost-btn sm">Cancel</button>
            <button id="rf-go" type="button" class="primary-btn sm">Refute</button>
          </div>
        </div>`,
        (mroot) => {
          mroot.querySelector("#rf-cancel").onclick = closeModal;
          mroot.querySelector("#rf-go").onclick = async () => {
            const why = mroot.querySelector("#rf-why").value.trim() || "Refuted by Owner";
            const saveRO = mroot.querySelector("#rf-ro").checked;
            try {
              await apiFetch("/api/memory/v1/hygiene/supersede", { method: "POST", body: { space: sp, seq: sel.seq, newText: "", reason: why } });
              if (saveRO) {
                await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/ruled-out`, {
                  method: "POST",
                  body: { space: sp, rejected: firstLineSummary(sel.previewText, `Fragment #${sel.seq}`), reason: why },
                });
              }
              closeModal();
              showToast(saveRO ? `Refuted ${sp}#${sel.seq} & saved Ruled Out warning` : `Refuted fragment ${sp}#${sel.seq}`);
              memoryState.selectedSeq = 0;
              await refreshAll();
              renderMemoryView();
            } catch (e) { showToast(e.message, true); }
          };
        }
      );
    };
  }
  const actPause = root.querySelector("#br-act-pause");
  if (actPause) {
    actPause.onclick = async () => {
      await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/notes/${sel.seq}/pause`, {
        method: "POST",
        body: { paused: !sel.paused },
      });
      showToast(sel.paused ? `Fragment #${sel.seq} resumed` : `Fragment #${sel.seq} paused for AI agents`);
      renderMemoryView();
    };
  }
}

/* ---------------- ACTIVE HANDOFF KEYS LIFECYCLE & EPOCH ROTATION MODAL ---------------- */
function openHandoffKeysManagerModal(space) {
  const rowsHTML = memoryState.keyrings.length
    ? memoryState.keyrings.map((k) => {
        const revoked = k.revokedUnix > 0;
        const root12 = String(k.clearanceRoot || "").slice(0, 12);
        return `<div class="list-row">
          <div style="min-width:0;flex:1">
            <div><strong>${esc(k.label || `Key ${root12}`)}</strong> <span class="pill ${revoked ? "pill-bad" : "pill-ok"}">${revoked ? "REVOKED" : `Epochs E${k.minEpoch}..E${k.maxEpoch}`}</span></div>
            <div class="section-sub mono">Zones: ${esc(k.allowedZonesJson || "")} · Domains: ${esc(k.domainsJson || "")} · Root: ${esc(root12)}…</div>
          </div>
          <div style="display:flex;gap:5px">
            <button type="button" class="ghost-btn sm" data-sim-kr="${esc(k.clearanceRoot)}">View as</button>
            ${!revoked ? `<button type="button" class="ghost-btn danger-subtle sm" data-rev-kr="${esc(k.clearanceRoot)}">Revoke &amp; Rotate</button>` : ""}
          </div>
        </div>`;
      }).join("")
    : `<div class="empty-quiet">No scoped Handoff Keys minted for <code>${esc(space)}</code> yet.</div>`;

  openModal(
    `Scoped Handoff Keys & GGM Epochs · ${space}`,
    `<div class="form-stack">
      <div class="banner banner-info">
        <span><strong>Keyless Lattice Scoping (Zero Master Key):</strong> Handoff Keys derive bounded GGM keys for <code>[MinEpoch..MaxEpoch]</code> and selected Domains only. Locked Vault is mathematically unreachable.</span>
      </div>
      <form id="mint-kr-form" class="card form-stack" style="padding:11px 13px">
        <div class="section-title">Mint New Scoped Handoff Key</div>
        <div class="mid-grid">
          <input id="mk-label" class="text-input" type="text" placeholder="Label (e.g. Auditor / Contractor)">
          <input id="mk-dom" class="text-input mono" type="text" value="default" placeholder="Domains (comma-separated)">
        </div>
        <div class="mid-grid">
          <select id="mk-pub" class="select-input">
            <option value="0">Public + Working Memory</option>
            <option value="1">Public Zone Only</option>
          </select>
          <button type="submit" class="primary-btn sm">Mint Key &amp; Copy Handoff</button>
        </div>
      </form>
      <div class="section-title">Issued Handoff Keys (Secret-Free Metadata)</div>
      <div class="stack-list" style="max-height:220px;overflow-y:auto">${rowsHTML}</div>
      <div class="section-sub">Honest Cryptographic Notice: Revoking blocks live queries &amp; child delegations immediately and advances Space to <code>MaxEpoch + 1</code> so future fragments stay unreadable; any offline <code>.zip</code> already exported retains historical read access to <code>Min..Max</code>.</div>
    </div>`,
    (root) => {
      root.querySelector("#mint-kr-form").onsubmit = async (ev) => {
        ev.preventDefault();
        const doms = root.querySelector("#mk-dom").value.split(",").map((s) => s.trim()).filter(Boolean);
        try {
          await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(space)}/keyring`, {
            method: "POST",
            body: {
              space,
              label: root.querySelector("#mk-label").value.trim(),
              publicOnly: root.querySelector("#mk-pub").value === "1",
              allowedDomains: doms.length ? doms : ["default"],
            },
          });
          await apiFetch("/api/host/handoff", { method: "POST", body: { space } }).catch(() => {});
          closeModal();
          showToast(`Minted scoped Handoff Key for ${space}`);
          renderMemoryView();
        } catch (e) { showToast(e.message, true); }
      };
      root.querySelectorAll("[data-sim-kr]").forEach((b) => {
        b.onclick = () => {
          closeModal();
          memoryState.viewerKind = "keyring";
          memoryState.viewerKeyring = b.dataset.simKr;
          renderMemoryView();
        };
      });
      root.querySelectorAll("[data-rev-kr]").forEach((b) => {
        b.onclick = async () => {
          try {
            const r = await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(space)}/keyrings/revoke`, {
              method: "POST",
              body: { clearanceRoot: b.dataset.revKr, rotateEpoch: true },
            });
            closeModal();
            showToast(`Revoked key & rotated ${space} to Epoch E${r.newBrainEpoch || "next"}`);
            renderMemoryView();
          } catch (e) { showToast(e.message, true); }
        };
      });
    }
  );
}

async function openHygieneTriageModal(space) {
  openModal(`Fragment Hygiene Triage · ${space}`, `<div class="section-sub">Scanning AORG fragment clusters &amp; ::FACT consistency…</div>`);
  try {
    const rep = await apiFetch("/api/memory/v1/brain/consolidate", { method: "POST", body: { space } });
    const dups = rep.duplicates || [];
    const confs = rep.conflicts || [];
    document.getElementById("modal-body").innerHTML = `<div class="form-stack">
      <div class="banner ${rep.ok ? "banner-info" : "banner-warn"}">
        <span><strong>Consolidation Audit:</strong> ${dups.length} near-duplicate cluster(s) · ${confs.length} structured conflict(s)</span>
      </div>
      <div class="stack-list">${
        [...confs.map((c) => `<div class="list-row"><span style="color:var(--bad)">Conflict: ${esc(JSON.stringify(c))}</span></div>`),
         ...dups.map((d) => `<div class="list-row"><span>Duplicate cluster: ${esc(JSON.stringify(d))}</span></div>`)].join("") ||
        `<div class="empty-quiet">All fragments in <code>${esc(space)}</code> are clean and consistent.</div>`
      }</div>
    </div>`;
  } catch (e) {
    document.getElementById("modal-body").innerHTML = `<div class="section-sub">${esc(e.message)}</div>`;
  }
}
