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

const brainState = {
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
  recallExplain: null,
  lineage: null,
};

export async function renderBrainView(opts = {}) {
  const root = document.getElementById("view-brain");
  if (!root) return;

  const sp = state.activeSpace || "personal";
  if (brainState.space !== sp) {
    brainState.space = sp;
    brainState.selectedSeq = 0;
    brainState.revealedVaultSeq = 0;
    brainState.revealedVaultText = "";
  }
  if (opts.viewer) {
    brainState.viewerKind = opts.viewer;
    brainState.viewerClient = opts.clientId || "claude";
    brainState.viewerKeyring = opts.clearanceRoot || "";
  }
  if (opts.zone !== undefined) brainState.zone = opts.zone;
  if (opts.selectSeq) brainState.selectedSeq = Number(opts.selectSeq);

  await loadBrainData(sp);
  paintBrainStage(root, sp);
}

async function loadBrainData(sp) {
  const [krRes, viewRes] = await Promise.all([
    apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/keyrings`).catch(() => ({ keyrings: [] })),
    apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/view-as`, {
      method: "POST",
      body: {
        space: sp,
        viewerKind: brainState.viewerKind,
        clientId: brainState.viewerClient,
        clearanceRoot: brainState.viewerKeyring,
        query: brainState.query,
        domain: brainState.domain,
        zone: brainState.zone,
        limit: 120,
      },
    }).catch(() => ({ fragments: [], currentEpoch: 1, activeLawCount: 0, visibleCount: 0, sealedCount: 0 })),
  ]);
  brainState.keyrings = krRes.keyrings || [];
  brainState.viewRes = viewRes;

  if (brainState.query && brainState.whyOpen) {
    brainState.recallExplain = await apiFetch("/api/memory/v1/recall", {
      method: "POST",
      body: {
        space: sp,
        query: brainState.query,
        domain: brainState.domain,
        since: brainState.since,
        explain: true,
        ownerView: brainState.viewerKind === "owner",
        limit: 20,
      },
    }).catch(() => null);
  } else {
    brainState.recallExplain = null;
  }

  const frags = viewRes.fragments || [];
  if (!brainState.selectedSeq || !frags.some((f) => f.seq === brainState.selectedSeq)) {
    brainState.selectedSeq = frags.length ? frags[0].seq : 0;
  }
  if (brainState.selectedSeq > 0) {
    brainState.lineage = await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/fragments/${brainState.selectedSeq}/lineage`).catch(() => null);
  } else {
    brainState.lineage = null;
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

function paintBrainStage(root, sp) {
  const vr = brainState.viewRes || { fragments: [] };
  const allFrags = vr.fragments || [];
  const isRuledOut = (f) => f && (f.class === "ruled_out" || String(f.previewText || "").includes("::EXCLUDE{"));
  const frags = brainState.ruledOutOnly ? allFrags.filter(isRuledOut) : allFrags;
  const sel = frags.find((f) => f.seq === brainState.selectedSeq) || null;
  const laws = (state.activeLaw && state.activeLaw.activeLaw) || [];
  const spObj = state.spaces.find((s) => (s.repo || s.name) === sp) || { state: "active" };
  const spPaused = spObj.state === "paused";

  const viewerVal = brainState.viewerKind === "agent"
    ? `agent:${brainState.viewerClient}`
    : brainState.viewerKind === "keyring"
      ? `keyring:${brainState.viewerKeyring}`
      : brainState.viewerKind;

  const agentOpts = ["claude", "cursor", "codex", "hermes", "gemini"].map((id) =>
    `<option value="agent:${id}"${viewerVal === `agent:${id}` ? " selected" : ""}>View as Agent: ${id}</option>`
  ).join("");
  const krOpts = brainState.keyrings.map((k) => {
    const root8 = String(k.clearanceRoot || "").slice(0, 8);
    const st = k.revokedUnix > 0 ? "REVOKED" : `E${k.minEpoch}..E${k.maxEpoch}`;
    const val = `keyring:${k.clearanceRoot}`;
    return `<option value="${esc(val)}"${viewerVal === val ? " selected" : ""}>View as Key ${esc(k.label || root8)} (${st})</option>`;
  }).join("");

  const activeLawStrip = laws.length
    ? `<div class="active-law-strip">
        <div>
          <strong style="color:var(--ok)">ENFORCED ACTIVE LAW (${laws.length} gate${laws.length > 1 ? "s" : ""})</strong>
          <span class="section-sub"> — Mechanically enforced outside the LLM by <code>nektar gate</code>: </span>
          ${laws.slice(0, 3).map((g) => `<span class="pill pill-ok mono">#${g.seq} ${esc(g.templateKind || "rule")}: ${esc((g.targetPattern || "").slice(0, 26))}</span>`).join(" ")}
        </div>
        <button id="br-go-law" class="ghost-btn sm" type="button">Test Gate →</button>
      </div>`
    : "";

  let whyBanner = "";
  if (brainState.whyOpen && brainState.recallExplain) {
    const sup = brainState.recallExplain.suppressed || {};
    const supParts = [
      sup.lockedWithheld ? `${sup.lockedWithheld} Locked Vault withheld` : "",
      sup.paused ? `${sup.paused} paused` : "",
      sup.superseded ? `${sup.superseded} superseded` : "",
      sup.timeFiltered ? `${sup.timeFiltered} outside time bound` : "",
      sup.domainFiltered ? `${sup.domainFiltered} other domain` : "",
      sup.authorityDemoted ? `${sup.authorityDemoted} Authority-conflicting demoted` : "",
    ].filter(Boolean);
    whyBanner = `<div class="banner banner-info">
      <div>
        <strong>Deterministic RRF Retrieval (Zero LLM / Zero Embeddings):</strong>
        BM25 FTS5 + &lt;2 ms CodePins + Concept Clusters + Shingle Cosine + 1.35× Authority boost.
        <div class="section-sub">Secret-free withheld summary: ${esc(supParts.join(" · ") || "0 fragments withheld")}</div>
      </div>
    </div>`;
  }

  const streamHTML = frags.length
    ? frags.map((f) => {
        const isSel = sel && sel.seq === f.seq;
        const exp = brainState.recallExplain?.explanations?.[`${sp}#${f.seq}`];
        const sigPills = (exp?.signals || []).slice(0, 3).map((s) =>
          `<span class="pill mono">${esc(s.kind)}:${Number(s.score || 0).toFixed(2)}</span>`
        ).join("");
        const summary = f.visible
          ? firstLineSummary(f.previewText, `Fragment #${f.seq}`)
          : (f.sealReason || "Sealed fragment");
        return `<button type="button" class="frag-card ${isSel ? "selected" : ""} ${!f.visible && brainState.viewerKind !== "owner" ? "sealed-dim" : ""}" data-frag-seq="${f.seq}">
          <div class="frag-top">
            <span class="frag-seq">#${f.seq}</span>
            <span class="frag-hdp">HDP ${(f.hdp || "").slice(0, 10)} · E${f.epoch || 1}</span>
          </div>
          <div class="frag-summary">${esc(summary)}</div>
          <div class="frag-meta">
            <span class="pill ${zoneBadgeClass(f.accessZone)}">${esc(f.accessZone)}</span>
            <span class="pill mono">${esc(f.domain || "default")}</span>
            ${isRuledOut(f) ? `<span class="pill pill-bad">RULED OUT</span>` : ""}
            ${f.enforcedGate ? `<span class="pill pill-ok">ACTIVE LAW</span>` : ""}
            ${f.isAuthority ? `<span class="pill pill-amber">AUTHORITY</span>` : ""}
            ${f.authorityConflictSeq ? `<span class="pill pill-bad">⚠ CONFLICTS #${f.authorityConflictSeq}</span>` : ""}
            ${f.freshnessStatus === "drifted" || f.freshnessStatus === "stale" ? `<span class="pill pill-warn">${isRuledOut(f) ? "RE-CHECK" : esc(f.freshnessStatus)}</span>` : ""}
            ${f.paused ? `<span class="pill pill-warn">PAUSED</span>` : ""}
            ${sigPills}
          </div>
        </button>`;
      }).join("")
    : `<div class="card empty-quiet">No matching Memory Fragments in <code>${esc(sp)}</code>. Click <strong>+ Fragment</strong> to commit one.</div>`;

  root.innerHTML = `
    ${activeLawStrip}
    <div class="card" style="padding:10px 14px">
      <div class="brain-toolbar">
        <input id="br-q" class="text-input" style="flex:1;min-width:170px" type="text" value="${esc(brainState.query)}" placeholder="Search fragments, symbols, ::FACTs…">
        <select id="br-since" class="select-input" style="width:116px">
          <option value=""${brainState.since === "" ? " selected" : ""}>All time</option>
          <option value="24h"${brainState.since === "24h" ? " selected" : ""}>Last 24h</option>
          <option value="7d"${brainState.since === "7d" ? " selected" : ""}>Last 7d</option>
          <option value="30d"${brainState.since === "30d" ? " selected" : ""}>Last 30d</option>
        </select>
        <select id="br-zone" class="select-input" style="width:142px">
          <option value=""${brainState.zone === "" ? " selected" : ""}>All Zones</option>
          <option value="Working Memory"${brainState.zone === "Working Memory" ? " selected" : ""}>Working Memory</option>
          <option value="Public"${brainState.zone === "Public" ? " selected" : ""}>Public</option>
          <option value="Locked Vault"${brainState.zone === "Locked Vault" ? " selected" : ""}>Locked Vault</option>
        </select>
        <select id="br-viewas" class="select-input" style="width:205px">
          <option value="owner"${viewerVal === "owner" ? " selected" : ""}>View as: You (Owner)</option>
          ${agentOpts}
          <option value="untrusted"${viewerVal === "untrusted" ? " selected" : ""}>View as: Untrusted Webpage/DM</option>
          ${krOpts}
        </select>
        <button id="br-ro-btn" class="${brainState.ruledOutOnly ? "primary-btn" : "ghost-btn"} sm" type="button">Ruled Out</button>
        <button id="br-ro-new" class="ghost-btn sm" type="button">+ Ruled Out</button>
        <button id="br-why-btn" class="ghost-btn sm" type="button">${brainState.whyOpen ? "Hide Signals" : "Why these?"}</button>
        <button id="br-keys-btn" class="ghost-btn sm" type="button">Handoff Keys (${brainState.keyrings.length})</button>
        <button id="br-triage-btn" class="ghost-btn sm" type="button">Hygiene</button>
        <button id="br-pause-sp" class="ghost-btn sm" type="button">${spPaused ? "Resume Space" : "Pause"}</button>
      </div>
      ${brainState.viewerKind !== "owner" ? `<div class="section-sub" style="margin-top:6px">Simulating <strong>${esc(vr.viewerLabel || brainState.viewerKind)}</strong>: <strong>${vr.visibleCount || 0}</strong> readable · <strong>${vr.sealedCount || 0}</strong> mathematically sealed/hidden · Space Epoch <code>E${vr.currentEpoch || 1}</code></div>` : ""}
    </div>
    ${whyBanner}
    <div class="brain-grid">
      <div class="frag-stream">${streamHTML}</div>
      <div class="stage" id="br-detail-stage">${renderSelectedFragmentHTML(sp, sel)}</div>
    </div>`;

  bindBrainEvents(root, sp, sel, spPaused);
}

function renderSelectedFragmentHTML(sp, sel) {
  if (!sel) {
    return `<div class="md-preview-body"><div class="empty-quiet">Select a Memory Fragment on the left to inspect its rendered <code>.md</code> Preview, cryptographic HDP commitment, and AORG vertex lineage.</div></div>`;
  }
  const lin = brainState.lineage || {};
  const isVault = sel.accessZone === "Locked Vault";
  const vaultRevealed = isVault && brainState.revealedVaultSeq === sel.seq;

  let bodyHTML = "";
  if (!sel.visible && !vaultRevealed) {
    bodyHTML = `<div class="banner banner-warn">
      <div>
        <strong>${esc(sel.sealReason || "Sealed Fragment")}</strong>
        <div class="section-sub">${
          isVault && brainState.viewerKind === "owner"
            ? "Hidden from AI search, chat bots, and Handoff Keys. Decrypt in RAM on this screen only (auto-wipes on navigation)."
            : "This viewer lacks cryptographic GGM epoch/domain keys or PolicyDAG clearance to open this fragment."
        }</div>
      </div>
      ${isVault && brainState.viewerKind === "owner" && sel.path ? `<button id="br-reveal-vault" class="primary-btn sm" type="button">Reveal in RAM</button>` : ""}
    </div>`;
  } else {
    const mdText = vaultRevealed ? brainState.revealedVaultText : sel.previewText;
    bodyHTML = `${vaultRevealed ? `<div class="banner banner-warn" style="margin-bottom:10px"><span>Revealed in RAM only — switching fragments immediately wipes plaintext.</span></div>` : ""}
      ${renderMarkdownSafe(mdText)}`;
  }

  const vertices = (lin.vertices || []).map((v) =>
    `<button type="button" class="pill ${v.seq === sel.seq ? "pill-amber" : ""} mono" style="cursor:pointer" data-jump-seq="${v.seq}">
      #${v.seq} (${esc(v.relation)}) · E${v.epoch}
    </button>`
  ).join(" → ");

  const fr = lin.freshness || {};
  const driftDetail = fr.driftedFiles?.length
    ? `Drifted code: ${fr.driftedFiles.join(", ")}`
    : fr.missingFiles?.length
      ? `Missing code: ${fr.missingFiles.join(", ")}`
      : "CodePins fresh (<2 ms)";
  const decayNote = lin.decayRemainingSec
    ? ` · Unverified decay in ${Math.ceil(lin.decayRemainingSec / 86400)}d`
    : "";

  return `
    <div class="stage-head">
      <div>
        <span class="frag-seq" style="font-size:15px">${esc(sp)}#${sel.seq}</span>
        <span class="section-sub mono"> · HDP ${(sel.hdp || "").slice(0, 16)}… · Epoch E${sel.epoch || 1} · ${formatAge(sel.createdAt)}</span>
      </div>
      <div style="display:flex;gap:5px;flex-wrap:wrap">
        <span class="pill ${zoneBadgeClass(sel.accessZone)}">${esc(sel.accessZone)}</span>
        <span class="pill mono">domain:${esc(sel.domain || "default")}</span>
        ${sel.isAuthority ? `<span class="pill pill-amber">AUTHORITY §9</span>` : ""}
        ${sel.enforcedGate ? `<span class="pill pill-ok">ENFORCED GATE</span>` : ""}
      </div>
    </div>
    <div class="md-preview-body">${bodyHTML}</div>
    <div class="spine-bar">
      <div class="section-sub mono">
        Basis: <strong>${esc(lin.epistemicBasis || sel.epistemicBasis || "owner_asserted")}</strong>${esc(decayNote)} · ${esc(driftDetail)}
        ${lin.commitHash ? ` · Commit ${esc(lin.commitHash.slice(0, 10))}` : ""}
        ${sel.anchorTxid ? ` · BSV Tx ${esc(sel.anchorTxid.slice(0, 12))}…` : ""}
      </div>
      ${vertices ? `<div style="display:flex;align-items:center;gap:5px;flex-wrap:wrap"><span class="section-sub">AORG Lineage:</span> ${vertices}</div>` : ""}
      <div style="display:flex;gap:6px;flex-wrap:wrap;padding-top:2px">
        ${!isVault ? `<button id="br-act-law" class="primary-btn sm" type="button">Promote to Active Law…</button>` : ""}
        ${!isVault ? `<button id="br-act-auth" class="ghost-btn sm" type="button">${sel.isAuthority ? "Unpin Authority" : "Pin Authority (§9)"}</button>` : ""}
        ${(lin.epistemicBasis === "agent_unverified" || sel.authorityConflictSeq) ? `<button id="br-act-confirm" class="ghost-btn sm" type="button">Confirm as Owner</button>` : ""}
        ${sel.visible && !isVault ? `<button id="br-act-sup" class="ghost-btn sm" type="button">Supersede…</button>` : ""}
        ${!isVault ? `<button id="br-act-refute" class="ghost-btn danger-subtle sm" type="button">Refute</button>` : ""}
        <button id="br-act-pause" class="ghost-btn sm" type="button">${sel.paused ? "Resume for Agents" : "Pause for Agents"}</button>
      </div>
    </div>`;
}

function bindBrainEvents(root, sp, sel, spPaused) {
  const gl = root.querySelector("#br-go-law");
  if (gl) gl.onclick = () => switchTab("law");

  const qIn = root.querySelector("#br-q");
  qIn.onchange = () => { brainState.query = qIn.value.trim(); if (brainState.query) brainState.whyOpen = true; renderBrainView(); };
  root.querySelector("#br-since").onchange = (e) => { brainState.since = e.target.value; brainState.whyOpen = Boolean(brainState.query); renderBrainView(); };
  root.querySelector("#br-zone").onchange = (e) => { brainState.zone = e.target.value; renderBrainView(); };
  root.querySelector("#br-viewas").onchange = (e) => {
    const v = e.target.value;
    if (v.startsWith("agent:")) { brainState.viewerKind = "agent"; brainState.viewerClient = v.slice(6); brainState.viewerKeyring = ""; }
    else if (v.startsWith("keyring:")) { brainState.viewerKind = "keyring"; brainState.viewerKeyring = v.slice(8); brainState.viewerClient = ""; }
    else { brainState.viewerKind = v; brainState.viewerClient = ""; brainState.viewerKeyring = ""; }
    brainState.revealedVaultSeq = 0;
    renderBrainView();
  };
  root.querySelector("#br-ro-btn").onclick = () => { brainState.ruledOutOnly = !brainState.ruledOutOnly; brainState.selectedSeq = 0; renderBrainView(); };
  root.querySelector("#br-ro-new").onclick = () => openNewRuledOutModal({ space: sp });
  root.querySelector("#br-why-btn").onclick = () => { brainState.whyOpen = !brainState.whyOpen; renderBrainView(); };
  root.querySelector("#br-keys-btn").onclick = () => openHandoffKeysManagerModal(sp);
  root.querySelector("#br-triage-btn").onclick = () => openHygieneTriageModal(sp);
  root.querySelector("#br-pause-sp").onclick = async () => {
    await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/state`, { method: "POST", body: { state: spPaused ? "active" : "paused" } });
    showToast(spPaused ? `${sp} resumed` : `${sp} paused for AI agents`);
    await refreshAll();
    renderBrainView();
  };

  root.querySelectorAll("[data-frag-seq]").forEach((btn) => {
    btn.onclick = () => {
      brainState.selectedSeq = Number(btn.dataset.fragSeq);
      brainState.revealedVaultSeq = 0;
      brainState.revealedVaultText = "";
      renderBrainView();
    };
  });
  root.querySelectorAll("[data-jump-seq]").forEach((btn) => {
    btn.onclick = () => {
      brainState.selectedSeq = Number(btn.dataset.jumpSeq);
      renderBrainView();
    };
  });

  if (!sel) return;
  const rev = root.querySelector("#br-reveal-vault");
  if (rev) {
    rev.onclick = async () => {
      try {
        const res = await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/file?path=${encodeURIComponent(sel.path)}&locked=1`);
        brainState.revealedVaultSeq = sel.seq;
        brainState.revealedVaultText = res.text || "";
        paintBrainStage(root, sp);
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
        renderBrainView();
      } catch (e) { showToast(e.message, true); }
    };
  }
  const actConf = root.querySelector("#br-act-confirm");
  if (actConf) {
    actConf.onclick = async () => {
      try {
        await apiFetch("/api/memory/v1/hygiene/confirm", { method: "POST", body: { space: sp, seq: sel.seq } });
        showToast(`Confirmed ${sp}#${sel.seq} as Owner`);
        renderBrainView();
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
          <input id="rf-why" class="text-input" type="text" value="Refuted by Owner in Brain view">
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
              brainState.selectedSeq = 0;
              await refreshAll();
              renderBrainView();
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
      renderBrainView();
    };
  }
}

/* ---------------- ACTIVE HANDOFF KEYS LIFECYCLE & EPOCH ROTATION MODAL ---------------- */
function openHandoffKeysManagerModal(space) {
  const rowsHTML = brainState.keyrings.length
    ? brainState.keyrings.map((k) => {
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
          renderBrainView();
        } catch (e) { showToast(e.message, true); }
      };
      root.querySelectorAll("[data-sim-kr]").forEach((b) => {
        b.onclick = () => {
          closeModal();
          brainState.viewerKind = "keyring";
          brainState.viewerKeyring = b.dataset.simKr;
          renderBrainView();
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
            renderBrainView();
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
