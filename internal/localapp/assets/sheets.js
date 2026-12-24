import {
  state,
  esc,
  formatSats,
  formatAge,
  groupSpaces,
  renderMarkdownSafe,
  apiFetch,
  showToast,
  openModal,
  closeModal,
  openQuickNoteModal,
  refreshAll,
  applyTheme,
  getThemePref,
} from "./app.js";
import { renderQRCodeSVG } from "./qr.js";

const HONESTY_NOTICE =
  "Receipts prove a note or rule verdict was recorded before its timestamp and never altered. They establish selective disclosure from the locked archive — not external real-world truth.";

const sheetState = {
  kind: "",
  showArchiveSpaces: false,
  brainSubtab: "files",
  brainHistoryFilter: "",
  selectedCommit: "",
  selectedFromCommit: "",
  selectedFile: "",
  revealedFileKey: "",
  revealedText: "",
  marketSubtab: "discover",
  agentsSubtab: "agents",
  receiptsSubtab: "verdicts",
  ruleBuilderOpen: false,
};

export function openSheet(kind, opts = {}) {
  sheetState.kind = kind;
  sheetState.revealedFileKey = "";
  sheetState.revealedText = "";
  if (opts.subtab) sheetState.marketSubtab = opts.subtab;
  sheetState.ruleBuilderOpen = Boolean(opts.builder);
  document.getElementById("sheet-backdrop").classList.remove("hidden");
  document.getElementById("sheet-back-btn").onclick = closeSheet;
  renderSheet();
}

export function closeSheet() {
  sheetState.kind = "";
  sheetState.revealedFileKey = "";
  sheetState.revealedText = "";
  document.getElementById("sheet-backdrop").classList.add("hidden");
}

export function refreshActiveSheet() {
  // Do not overwrite active forms while user is typing inside a wizard.
  if (!sheetState.kind) return;
  const activeTag = document.activeElement ? document.activeElement.tagName : "";
  if (activeTag === "INPUT" || activeTag === "TEXTAREA" || activeTag === "SELECT") return;
  if (sheetState.kind === "sell" || sheetState.ruleBuilderOpen) return;
  renderSheet();
}

function setSheetHeader(title, actionsHTML = "") {
  document.getElementById("sheet-title").textContent = title;
  document.getElementById("sheet-actions").innerHTML = actionsHTML;
}

async function renderSheet() {
  switch (sheetState.kind) {
    case "brain":
      return renderBrainSheet();
    case "rules":
      return renderRulesSheet();
    case "sell":
      return renderSellWizardSheet();
    case "market":
      return renderMarketSheet();
    case "agents":
      return renderAgentsSheet();
    case "receipts":
      return renderReceiptsSheet();
    case "settings":
      return renderSettingsSheet();
  }
}

/* ---------------- 1. BRAIN SHEET ---------------- */
async function renderBrainSheet() {
  const sp = state.activeSpace || "personal";
  const spObj = state.spaces.find((s) => s.repo === sp) || { repo: sp, state: "active" };
  const spPaused = spObj.state === "paused";

  setSheetHeader(
    `Brain · ${sp}`,
    `<button id="br-new-note" class="primary-btn sm" type="button">+ Save Note</button>
     <button id="br-pause-space" class="ghost-btn sm" type="button">${spPaused ? "Resume Space" : "Pause Space"}</button>
     <button id="br-handoff-key" class="ghost-btn sm" type="button">Share Handoff Key…</button>
     <button id="br-sell-space" class="ghost-btn sm" type="button">Sell on Overlay…</button>`
  );

  const body = document.getElementById("sheet-body");
  let tree = { files: [], edits: [] };
  let notesData = { notes: [], stats: {} };
  try {
    [tree, notesData] = await Promise.all([
      apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/tree`),
      apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/notes?limit=60`),
    ]);
  } catch {}

  const files = tree.files || [];
  if (!sheetState.selectedFile && files.length) sheetState.selectedFile = files[0].path;
  const selFile = files.find((f) => f.path === sheetState.selectedFile) || files[0] || null;
  const { pinned, projects, archive } = groupSpaces(state.spaces, state.host.cwdSpace);

  const renderSpaceGroup = (label, list) =>
    !list.length
      ? ""
      : `<div class="section-title" style="margin-top:6px">${esc(label)}</div>` +
        list
          .map(
            (s) =>
              `<div class="list-row clickable ${s.repo === sp ? "selected" : ""}" data-pick-space="${esc(s.repo)}">
                <span><strong>${esc(s.repo)}</strong>${s.state === "paused" ? ' <span class="pill pill-warn">PAUSED</span>' : ""}</span>
                <span class="section-sub">${Number(s.noteCount || 0)}</span>
              </div>`
          )
          .join("");

  let otherWalletBanner = "";
  const stats = notesData.stats || {};
  if (Number(stats.otherWalletNotes || 0) > 0) {
    const signers = (stats.otherWalletSigners || []).map((k) => `${k}…`).join(", ");
    otherWalletBanner = `<div class="banner banner-info" style="margin-bottom:8px">
      <span>${stats.otherWalletNotes} note(s) in this Space are sealed under another wallet key (${esc(signers || "different signer")}).</span>
    </div>`;
  }

  const fileRows = files.length
    ? files
        .map((f) => {
          const z = f.level >= 80 ? ["Locked Vault", "zone-vault"] : f.level === 0 ? ["Public", "zone-public"] : ["Working Memory", "zone-work"];
          const pausedTag = f.paused ? ` <span class="pill pill-warn">PAUSED</span>` : "";
          return `<div class="list-row clickable ${selFile && selFile.path === f.path ? "selected" : ""}" data-pick-file="${esc(f.path)}">
            <div style="min-width:0;flex:1">
              <div style="font-weight:600;overflow:hidden;text-overflow:ellipsis">${esc(f.path)}${pausedTag}</div>
              <div class="section-sub">${esc(f.lastAuthor || "local")} · ${formatAge(f.updatedAt)}</div>
            </div>
            <span class="zone-badge ${z[1]}">${z[0]}</span>
          </div>`;
        })
        .join("")
    : `<div class="section-sub">No files in ${esc(sp)} yet. Click + Save Note to create one.</div>`;

  body.innerHTML = `${otherWalletBanner}
    <div style="display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap">
      <div class="subtabs">
        <button class="subtab ${sheetState.brainSubtab !== "history" ? "active" : ""}" data-br-tab="files" type="button">Files (${files.length})</button>
        <button class="subtab ${sheetState.brainSubtab === "history" ? "active" : ""}" data-br-tab="history" type="button">History (${(tree.edits || []).length})</button>
      </div>
      ${sheetState.brainSubtab === "history" && sheetState.brainHistoryFilter
        ? `<button id="br-clear-filter" class="ghost-btn sm" type="button">Filter: ${esc(sheetState.brainHistoryFilter)} ×</button>`
        : ""}
    </div>
    <div id="br-main-area"></div>`;

  body.querySelectorAll("[data-br-tab]").forEach((btn) => {
    btn.onclick = () => {
      sheetState.brainSubtab = btn.dataset.brTab;
      if (btn.dataset.brTab === "files") sheetState.brainHistoryFilter = "";
      renderBrainSheet();
    };
  });
  const clrBtn = document.getElementById("br-clear-filter");
  if (clrBtn) {
    clrBtn.onclick = () => { sheetState.brainHistoryFilter = ""; renderBrainSheet(); };
  }

  document.getElementById("br-new-note").onclick = () => openQuickNoteModal(sp);
  document.getElementById("br-sell-space").onclick = () => openSheet("sell");
  document.getElementById("br-pause-space").onclick = async () => {
    await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/state`, {
      method: "POST",
      body: { state: spPaused ? "active" : "paused" },
    });
    showToast(spPaused ? `${sp} resumed` : `${sp} paused`);
    await refreshAll();
    renderBrainSheet();
  };
  document.getElementById("br-handoff-key").onclick = () => openHandoffKeyModal(sp);

  if (sheetState.brainSubtab === "history") {
    await renderBrainHistory(sp, tree.edits || []);
    return;
  }

  const area = document.getElementById("br-main-area");
  area.innerHTML = `
    <div class="split-pane">
      <div class="pane-col">
        ${renderSpaceGroup("PINNED", pinned)}
        ${renderSpaceGroup("PROJECTS", projects)}
        <button id="br-toggle-arch" class="ghost-btn sm" type="button" style="margin-top:6px">
          ${sheetState.showArchiveSpaces ? "▾ Hide" : "▸ Show"} Archive (${archive.length})
        </button>
        ${sheetState.showArchiveSpaces ? renderSpaceGroup("ARCHIVE & SYSTEM", archive) : ""}
        <div class="row-divider"></div>
        <div class="section-title">Files (${files.length})</div>
        ${fileRows}
      </div>
      <div id="br-reader-pane" class="pane-col">Loading…</div>
    </div>`;

  document.getElementById("br-toggle-arch").onclick = () => {
    sheetState.showArchiveSpaces = !sheetState.showArchiveSpaces;
    renderBrainSheet();
  };
  area.querySelectorAll("[data-pick-space]").forEach((el) => {
    el.onclick = () => {
      state.activeSpace = el.dataset.pickSpace;
      state.spaceUserSelected = true;
      sheetState.selectedFile = "";
      sheetState.selectedCommit = "";
      sheetState.revealedFileKey = "";
      renderBrainSheet();
    };
  });
  area.querySelectorAll("[data-pick-file]").forEach((el) => {
    el.onclick = () => {
      sheetState.selectedFile = el.dataset.pickFile;
      sheetState.revealedFileKey = "";
      sheetState.revealedText = "";
      renderBrainSheet();
    };
  });

  await renderBrainReader(sp, selFile);
}

function renderDiffLinesHTML(diffText) {
  if (!diffText) return `<div class="diff-line ctx">(no text diff)</div>`;
  return String(diffText)
    .split("\n")
    .map((line) => {
      let cls = "ctx";
      if (line.startsWith("@@")) cls = "hunk";
      else if (line.startsWith("+") && !line.startsWith("+++")) cls = "add";
      else if (line.startsWith("-") && !line.startsWith("---")) cls = "del";
      return `<div class="diff-line ${cls}">${esc(line)}</div>`;
    })
    .join("");
}

async function renderBrainHistory(sp, allEdits) {
  const area = document.getElementById("br-main-area");
  const filterPath = sheetState.brainHistoryFilter;
  const edits = filterPath
    ? allEdits.filter((e) => (e.paths || []).includes(filterPath))
    : allEdits;

  if (!edits.length) {
    area.innerHTML = `<div class="list-card empty-quiet">No commits recorded yet.</div>`;
    return;
  }
  if (!sheetState.selectedCommit || !edits.some((e) => e.commitHash === sheetState.selectedCommit)) {
    sheetState.selectedCommit = edits[0].commitHash;
    sheetState.selectedFromCommit = edits[0].fromCommit || "";
  }

  const listHTML = edits
    .map((e) => {
      const sel = e.commitHash === sheetState.selectedCommit;
      const actCls = e.action === "added" ? "pill-ok" : e.action === "removed" ? "pill-bad" : "pill-warn";
      const shortSha = (e.commitHash || "").slice(0, 7);
      return `<div class="list-row clickable ${sel ? "selected" : ""}" data-commit="${esc(e.commitHash)}" data-from="${esc(e.fromCommit || "")}">
        <div style="min-width:0;flex:1">
          <div style="font-size:13px;font-weight:600;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(e.message || e.action || "edit")}</div>
          <div class="section-sub mono">${esc(shortSha)} · ${esc(e.author || "local")} · ${formatAge(e.timestamp)}</div>
        </div>
        <span class="pill ${actCls}">${esc(e.action || "edit")}</span>
      </div>`;
    })
    .join("");

  area.innerHTML = `
    <div class="split-pane">
      <div class="pane-col" style="max-height:540px;overflow-y:auto">${listHTML}</div>
      <div id="br-diff-pane" class="pane-col"><div class="empty-quiet">Loading diff…</div></div>
    </div>`;

  area.querySelectorAll("[data-commit]").forEach((el) => {
    el.onclick = () => {
      sheetState.selectedCommit = el.dataset.commit;
      sheetState.selectedFromCommit = el.dataset.from || "";
      renderBrainHistory(sp, allEdits);
    };
  });

  const diffPane = document.getElementById("br-diff-pane");
  const cur = edits.find((e) => e.commitHash === sheetState.selectedCommit) || edits[0];
  try {
    const qs = new URLSearchParams({ to: cur.commitHash });
    if (cur.fromCommit) qs.set("from", cur.fromCommit);
    const res = await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/diff?${qs.toString()}`);
    const changes = (res.changes || []).filter((c) => !filterPath || c.path === filterPath);
    if (!changes.length) {
      diffPane.innerHTML = `<div class="list-card empty-quiet">No readable text changes in this commit.</div>`;
      return;
    }
    diffPane.innerHTML = `
      <div class="evidence-bar">
        <strong>${esc(cur.author || "local")}</strong>
        <span class="mono">${esc((cur.commitHash || "").slice(0, 10))}</span>
        <span>${formatAge(cur.timestamp)}</span>
        <span>${changes.length} file(s)</span>
      </div>` +
      changes
        .map((c) => {
          const rawDiff = c.diffText || (c.newText ? c.newText.split("\n").map((l) => "+" + l).join("\n") : "");
          return `<div class="diff-box">
            <div class="diff-head">
              <span class="mono">${esc(c.path)}</span>
              <span class="pill ${c.kind === "add" || c.kind === "added" ? "pill-ok" : c.kind === "del" || c.kind === "removed" ? "pill-bad" : "pill-warn"}">${esc(c.kind || "modified")}</span>
            </div>
            <div class="diff-lines">${renderDiffLinesHTML(rawDiff)}</div>
          </div>`;
        })
        .join("");
  } catch (e) {
    diffPane.innerHTML = `<div class="list-card empty-quiet">${esc(e.message)}</div>`;
  }
}

async function renderBrainReader(sp, file) {
  const pane = document.getElementById("br-reader-pane");
  if (!pane) return;
  if (!file) {
    pane.innerHTML = `<div class="section-sub">Select a note on the left to read its formatted Markdown and provenance.</div>`;
    return;
  }
  const fKey = `${sp}:${file.path}`;
  const isVault = file.level >= 80;
  const zName = isVault ? "Locked Vault" : file.level === 0 ? "Public" : "Working Memory";
  const zCls = isVault ? "zone-vault" : file.level === 0 ? "zone-public" : "zone-work";
  const seq = Number(file.latestSeq || file.lockedSeq || 0);

  const pauseBtn =
    seq > 0
      ? `<button id="br-pause-note" class="ghost-btn sm" type="button">${file.paused ? "Resume Note for Agents" : "Pause Note for Agents"}</button>`
      : "";

  if (isVault && sheetState.revealedFileKey !== fKey) {
    pane.innerHTML = `
      <div class="section-head">
        <div>
          <strong>${esc(file.path)}</strong>
          <div class="section-sub">Written by ${esc(file.lastAuthor || "owner")} · ${formatAge(file.updatedAt)}</div>
        </div>
        <div style="display:flex;gap:6px"><span class="zone-badge ${zCls}">${zName}</span>${pauseBtn}</div>
      </div>
      <div class="banner banner-info" style="margin-top:12px">
        <div>
          <strong>Sealed in Locked Vault</strong>
          <div class="section-sub">Hidden from AI search, chat bots, and exports. Reveal decrypts in RAM on this screen only and auto-seals when you navigate away.</div>
        </div>
        <button id="br-reveal-btn" class="primary-btn sm" type="button">Reveal in RAM</button>
      </div>`;
    document.getElementById("br-reveal-btn").onclick = async () => {
      try {
        const res = await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/file?path=${encodeURIComponent(file.path)}&locked=1`);
        sheetState.revealedFileKey = fKey;
        sheetState.revealedText = res.text || "";
        renderBrainReader(sp, file);
      } catch (e) {
        showToast(e.message, true);
      }
    };
  } else {
    let text = sheetState.revealedText;
    if (!isVault) {
      try {
        const res = await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/file?path=${encodeURIComponent(file.path)}`);
        text = res.text || "";
      } catch (e) {
        text = `Error loading file: ${e.message}`;
      }
    }
    const drifted = String(text).trim().startsWith("[⚠ CODE-DRIFTED:");
    pane.innerHTML = `
      <div class="section-head">
        <div>
          <strong>${esc(file.path)}</strong>
          <div class="section-sub">Evidence: Written by <strong>${esc(file.lastAuthor || "local")}</strong> · ${file.edits || 1} revision(s) · ${drifted ? "⚠ Code drifted" : "✓ Verified"}</div>
        </div>
        <div style="display:flex;gap:6px;align-items:center">
          <button id="br-file-history" class="ghost-btn sm" type="button">History</button>
          ${file.paused ? '<span class="pill pill-warn">PAUSED</span>' : ""}
          <span class="zone-badge ${zCls}">${zName}</span>
          ${pauseBtn}
        </div>
      </div>
      ${isVault ? `<div class="banner banner-warn"><span>Revealed in RAM — navigating away seals immediately.</span></div>` : ""}
      <div class="row-divider"></div>
      ${renderMarkdownSafe(text)}`;
  }

  const fhBtn = document.getElementById("br-file-history");
  if (fhBtn) {
    fhBtn.onclick = () => {
      sheetState.brainSubtab = "history";
      sheetState.brainHistoryFilter = file.path;
      sheetState.selectedCommit = "";
      renderBrainSheet();
    };
  }
  const pBtn = document.getElementById("br-pause-note");
  if (pBtn && seq > 0) {
    pBtn.onclick = async () => {
      await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/notes/${seq}/pause`, {
        method: "POST",
        body: { paused: !file.paused },
      });
      showToast(file.paused ? "Note resumed for AI agents" : "Note paused (AI agents will ignore it)");
      renderBrainSheet();
    };
  }
}

function openHandoffKeyModal(space) {
  openModal(
    `Share Scoped Handoff Key · ${space}`,
    `<form id="hk-form" class="form-stack">
      <p class="section-sub">Mint a time-bounded, read-only Handoff Key (.zip bundle) without sharing your master key. Locked Vault secrets are mathematically excluded.</p>
      <div>
        <label class="field-label">Allowed Access Zone</label>
        <select id="hk-zone" class="select-input">
          <option value="25">Public + Working Memory (teammate / second agent)</option>
          <option value="0">Public Only (external auditor)</option>
        </select>
      </div>
      <div>
        <label class="field-label">Expires In</label>
        <select id="hk-ttl" class="select-input">
          <option value="86400">24 hours</option>
          <option value="604800" selected>7 days</option>
          <option value="2592000">30 days</option>
        </select>
      </div>
      <div style="display:flex;justify-content:flex-end;gap:8px">
        <button type="button" class="ghost-btn" id="hk-cancel">Cancel</button>
        <button type="submit" class="primary-btn">Copy Context Handoff</button>
      </div>
    </form>`,
    (root) => {
      root.querySelector("#hk-cancel").onclick = closeModal;
      root.querySelector("#hk-form").onsubmit = async (ev) => {
        ev.preventDefault();
        try {
          const maxLevel = Number(root.querySelector("#hk-zone").value);
          const ttlSeconds = Number(root.querySelector("#hk-ttl").value);
          await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(space)}/keyring`, {
            method: "POST",
            body: { maxLevel, ttlSeconds },
          });
          await apiFetch("/api/host/handoff", { method: "POST", body: { space } });
          closeModal();
          showToast(`Minted scoped Handoff Key & copied handoff packet for ${space}`);
        } catch (e) {
          showToast(e.message, true);
        }
      };
    }
  );
}

/* ---------------- 2. RULES & 3-STEP BUILDER SHEET ---------------- */
async function renderRulesSheet() {
  const sp = state.activeSpace || "personal";
  setSheetHeader(
    "Rules & Protection",
    `<button id="rl-toggle-builder" class="primary-btn sm" type="button">${sheetState.ruleBuilderOpen ? "Close Builder" : "+ New Rule"}</button>`
  );
  const body = document.getElementById("sheet-body");

  let packsRes = { packs: [] };
  let spaceContents = { rules: [] };
  try {
    [packsRes, spaceContents] = await Promise.all([
      apiFetch("/api/judge/v1/ilang/packs"),
      apiFetch(`/api/judge/v1/lawbook/${encodeURIComponent(sp.replace(/\//g, "-"))}/contents`).catch(() => ({ rules: [] })),
    ]);
  } catch {}

  const packs = packsRes.packs || [];
  const builderHTML = sheetState.ruleBuilderOpen
    ? `<section class="card section-card" style="margin-bottom:12px;border-color:var(--amber-line)">
        <div class="section-title">3-STEP GUIDED RULE BUILDER (ZERO DATALOG)</div>
        <div class="mid-grid">
          <div>
            <label class="field-label">1. Where does this rule apply?</label>
            <select id="rb-scope" class="select-input">
              <option value="system">All AI Agents (System-wide Policy)</option>
              <option value="space">Project Space (${esc(sp)})</option>
            </select>
          </div>
          <div>
            <label class="field-label">2. What do you want to protect?</label>
            <select id="rb-tpl" class="select-input">
              <option value="cmd">Block dangerous shell command</option>
              <option value="path">Protect sensitive file or folder</option>
              <option value="freeze">Freeze folder against AI edits</option>
            </select>
          </div>
        </div>
        <div>
          <label class="field-label">Target command or path (e.g. <code>terraform destroy</code> or <code>migrations/</code>)</label>
          <input id="rb-target" class="text-input" type="text" placeholder="terraform destroy">
        </div>
        <div id="rb-preview" class="banner banner-info">Enter a target above to preview deterministic plain-English rule meaning.</div>
        <div style="display:flex;justify-content:flex-end;gap:8px">
          <button id="rb-preview-btn" class="ghost-btn sm" type="button">Preview Meaning</button>
          <button id="rb-arm-btn" class="primary-btn sm" type="button">Confirm &amp; Arm Rule</button>
        </div>
      </section>`
    : "";

  const packsHTML = packs
    .map(
      (p) => `<div class="list-row">
        <div style="flex:1">
          <div style="font-weight:600">${esc(p.label || p.id)} ${p.installed ? '<span class="pill pill-ok">ARMED</span>' : ""}</div>
          <div class="section-sub">${esc(p.summary || "")}</div>
        </div>
        <button class="ghost-btn sm" data-arm-pack="${esc(p.id)}">${p.installed ? "Re-sync Hooks" : "Arm Pack"}</button>
      </div>`
    )
    .join("");

  const projRules = (spaceContents.rules || [])
    .map((r) => `<div class="list-row"><code>${esc(r.ruleText || r)}</code></div>`)
    .join("");

  body.innerHTML = `${builderHTML}
    <section class="card section-card" style="margin-bottom:12px">
      <div class="section-title">LIVE RULE DRY-RUN TESTER</div>
      <form id="rl-test-form" class="inline-form">
        <input id="rl-test-input" class="text-input" type="text" placeholder="Test any shell command (e.g. rm -rf / or git status)…">
        <button class="primary-btn sm" type="submit">Test</button>
      </form>
      <div id="rl-test-out" class="section-sub">Runs outside the LLM against your live Rules in &lt;15 ms.</div>
    </section>
    <div class="mid-grid">
      <section class="card section-card">
        <div class="section-title">SYSTEM · ALL AGENTS (1-CLICK SAFETY PACKS)</div>
        <div class="stack-list">${packsHTML || '<div class="section-sub">Start Rules daemon to view packs.</div>'}</div>
      </section>
      <section class="card section-card">
        <div class="section-title">PROJECT SPACE RULES · ${esc(sp.toUpperCase())}</div>
        <div class="stack-list">${projRules || '<div class="section-sub">No project-only custom clauses in this Space yet.</div>'}</div>
      </section>
    </div>`;

  document.getElementById("rl-toggle-builder").onclick = () => {
    sheetState.ruleBuilderOpen = !sheetState.ruleBuilderOpen;
    renderRulesSheet();
  };
  body.querySelectorAll("[data-arm-pack]").forEach((btn) => {
    btn.onclick = async () => {
      try {
        showToast(`Arming ${btn.dataset.armPack}…`);
        const res = await apiFetch("/api/host/pack", { method: "POST", body: { packId: btn.dataset.armPack } });
        showToast(res.detail || "Pack armed & IDE hooks synced");
        await refreshAll();
        renderRulesSheet();
      } catch (e) {
        showToast(e.message, true);
      }
    };
  });
  document.getElementById("rl-test-form").onsubmit = async (ev) => {
    ev.preventDefault();
    const inp = document.getElementById("rl-test-input").value.trim();
    if (!inp) return;
    const outEl = document.getElementById("rl-test-out");
    outEl.textContent = "Testing…";
    try {
      const res = await apiFetch("/api/host/test-rule", { method: "POST", body: { space: sp, input: inp } });
      const r = res.result || {};
      const blocked = String(r.verdict).toUpperCase() !== "ALLOWED" && String(r.verdict).toUpperCase() !== "PROVEN";
      outEl.innerHTML = `<span class="pill ${blocked ? "pill-bad" : "pill-ok"}">${esc(r.verdict)}</span> ${esc(r.reason || "")} (${r.elapsedMs || 0} ms)`;
    } catch (e) {
      outEl.textContent = e.message;
    }
  };

  if (sheetState.ruleBuilderOpen) bindRuleBuilder(sp);
}

function buildClauseFromTemplate(tpl, target) {
  const clean = target.replace(/"/g, "").trim();
  if (!clean) return "";
  if (tpl === "cmd") return `forbid_tool_call("exec", "${clean}").`;
  if (tpl === "path") return `forbid_path_write("${clean}").`;
  return "";
}

function bindRuleBuilder(sp) {
  const previewEl = document.getElementById("rb-preview");
  const getInputs = () => ({
    scope: document.getElementById("rb-scope").value,
    tpl: document.getElementById("rb-tpl").value,
    target: document.getElementById("rb-target").value.trim(),
  });
  document.getElementById("rb-preview-btn").onclick = async () => {
    const { tpl, target } = getInputs();
    if (!target) return;
    if (tpl === "freeze") {
      previewEl.textContent = `Plain English: Freeze path "${target}" — block AI file edits inside "${target}" until unfrozen.`;
      return;
    }
    const clause = buildClauseFromTemplate(tpl, target);
    try {
      const ex = await apiFetch("/api/judge/v1/rules/explain", { method: "POST", body: { rules: [clause], lang: "en" } });
      const sentence = (ex.explanations && ex.explanations[0] && ex.explanations[0].plainSentence) || clause;
      previewEl.textContent = `Plain English: ${sentence}`;
    } catch (e) {
      previewEl.textContent = e.message;
    }
  };
  document.getElementById("rb-arm-btn").onclick = async () => {
    const { scope, tpl, target } = getInputs();
    if (!target) return showToast("Enter a command or path first", true);
    try {
      if (tpl === "freeze") {
        await apiFetch("/api/host/mode", { method: "POST", body: { mode: "Freeze", arg: target } });
      } else {
        const clause = buildClauseFromTemplate(tpl, target);
        const shard = scope === "system" ? "safety" : sp.replace(/\//g, "-").toLowerCase();
        await apiFetch(`/api/judge/v1/lawbook/${encodeURIComponent(shard)}/rules`, {
          method: "POST",
          body: { shard, tier: 0, domain: "general", path: "rules/custom_ui.mg", rules: [clause] },
        });
      }
      sheetState.ruleBuilderOpen = false;
      showToast("Rule armed outside the LLM");
      await refreshAll();
      renderRulesSheet();
    } catch (e) {
      showToast(e.message, true);
    }
  };
}

/* ---------------- 3. SELL SPACE WIZARD SHEET ---------------- */
async function renderSellWizardSheet() {
  const sp = state.activeSpace || "personal";
  setSheetHeader(`Sell Space on Overlay · ${sp}`);
  const body = document.getElementById("sheet-body");

  let tree = { files: [] };
  try {
    tree = await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/tree`);
  } catch {}
  const eligible = (tree.files || []).filter((f) => f.level < 80 && !f.lockedSeq && !f.lockedParts);
  const pubCount = eligible.filter((f) => f.level === 0).length;

  const checklist = eligible.length
    ? eligible
        .map(
          (f) => `<label class="todo-item">
            <input type="checkbox" class="sell-file-cb" value="${esc(f.path)}" ${f.level === 0 ? "checked" : ""}>
            <span class="todo-body">
              <strong>${esc(f.path)}</strong>
              <span class="zone-badge ${f.level === 0 ? "zone-public" : "zone-work"}">${f.level === 0 ? "Already Public" : "Promote to Public"}</span>
            </span>
          </label>`
        )
        .join("")
    : `<div class="section-sub">No notes in ${esc(sp)} yet (Locked Vault items are never listed or sold). Save a note first.</div>`;

  body.innerHTML = `<form id="sell-wizard-form" class="card section-card form-stack">
    <div class="banner banner-info">
      <span><strong>Zero .zip Piracy:</strong> Your raw database stays on this machine. External buyers pay sats per answer over Nektar's NAT-free Overlay tunnel and only ever receive matched <strong>[Public]</strong> answers + a signed <code>nektarr1.*</code> receipt. Working Memory &amp; Locked Vault stay unreachable.</span>
    </div>
    <div>
      <label class="field-label">1. Select notes to answer from (${pubCount} currently Public — secret scan runs before promotion)</label>
      <div class="card" style="padding:8px;max-height:200px;overflow-y:auto">${checklist}</div>
    </div>
    <div class="mid-grid">
      <div>
        <label class="field-label">2. Offer Title</label>
        <input id="sw-title" class="text-input" type="text" value="${esc(sp)} Knowledge Oracle" required>
      </div>
      <div>
        <label class="field-label">Price per Answer (sats)</label>
        <input id="sw-price" class="text-input" type="number" min="1" value="25" required>
      </div>
    </div>
    <div>
      <label class="field-label">Short Description (shown in Market → Discover)</label>
      <input id="sw-summary" class="text-input" type="text" placeholder="Verified specialist notes &amp; rules…">
    </div>
    <div style="display:flex;justify-content:flex-end;gap:8px">
      <button type="button" class="ghost-btn" id="sw-cancel">Cancel</button>
      <button type="submit" class="primary-btn">Scan Secrets &amp; Publish Live Offer</button>
    </div>
  </form>`;

  document.getElementById("sw-cancel").onclick = closeSheet;
  document.getElementById("sell-wizard-form").onsubmit = async (ev) => {
    ev.preventDefault();
    const checked = Array.from(body.querySelectorAll(".sell-file-cb:checked")).map((c) => c.value);
    if (!checked.length) return showToast("Tick at least one note to include as [Public]", true);
    const title = document.getElementById("sw-title").value.trim();
    const price = Number(document.getElementById("sw-price").value || 10);
    const summary = document.getElementById("sw-summary").value.trim();
    const shard = sp.toLowerCase().replace(/[^a-z0-9_-]+/g, "-").replace(/^-+|-+$/g, "") || "personal";
    try {
      showToast("Running secret scan & syncing Public notes…");
      await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/promote-public`, {
        method: "POST",
        body: { paths: checked, syncToRules: true },
      });
      await apiFetch("/api/judge/v1/offers/publish", {
        method: "POST",
        body: {
          shard,
          title,
          summary,
          tunnel: true,
          verdictPriceSats: price,
          allowPublicMemory: true,
          memorySpace: sp,
        },
      });
      showToast(`Published ${title} (${formatSats(price)}/answer) on Overlay`);
      await refreshAll();
      openSheet("market", { subtab: "selling" });
    } catch (e) {
      showToast(e.message, true);
    }
  };
}

/* ---------------- 4. MARKET & WALLET SHEET ---------------- */
async function renderMarketSheet() {
  const sub = sheetState.marketSubtab || "discover";
  setSheetHeader("Overlay Market & Sats", `<button id="mk-sell-btn" class="primary-btn sm" type="button">+ Sell a Space</button>`);
  document.getElementById("mk-sell-btn").onclick = () => openSheet("sell");
  const body = document.getElementById("sheet-body");

  const tabs = [
    ["discover", "Discover"],
    ["selling", `Selling (${(state.wallet.selling || []).length})`],
    ["pools", "Community Pools"],
    ["wallet", `Wallet (${formatSats(state.judge.balanceSats || 0)})`],
  ]
    .map(([id, lbl]) => `<button class="seg-btn ${sub === id ? "active" : ""}" data-mk-tab="${id}" type="button">${esc(lbl)}</button>`)
    .join("");

  let content = `<div class="section-sub">Loading…</div>`;
  body.innerHTML = `<div class="seg-control" style="margin-bottom:12px">${tabs}</div><div id="mk-pane">${content}</div>`;
  body.querySelectorAll("[data-mk-tab]").forEach((b) => {
    b.onclick = () => {
      sheetState.marketSubtab = b.dataset.mkTab;
      renderMarketSheet();
    };
  });

  const pane = document.getElementById("mk-pane");
  if (sub === "discover") {
    const disc = await apiFetch("/api/judge/v1/offers/discover").catch(() => ({ offers: [] }));
    const mountsByKey = new Map((state.wallet.mounts || []).map((m) => [`${m.hubUrl}|${m.offerId}`.toLowerCase(), m]));
    const list = disc.offers || [];
    pane.innerHTML = `
      <div class="banner banner-info" style="margin-bottom:10px">
        <span><strong>Buyer Safety (Trusted Mount):</strong> AI agents (Claude, Cursor, Hermes) can ONLY spend sats on offers you explicitly enable below as a <strong>Trusted Mount</strong> within your max-sats cap and SpendGuard daily limit.</span>
      </div>
      <div class="stack-list">${
        list.length
          ? list
              .map((item) => {
                const o = item.offer || {};
                const key = `${item.hubUrl}|${o.id}`.toLowerCase();
                const mnt = mountsByKey.get(key);
                return `<div class="list-row">
                  <div style="flex:1">
                    <div style="font-weight:600">${esc(o.title || o.id)} <span class="pill">${formatSats(o.verdictPriceSats)}/answer</span> ${mnt && mnt.enabled ? '<span class="pill pill-ok">TRUSTED MOUNT</span>' : ""}</div>
                    <div class="section-sub">${esc(o.summary || o.shard || "")} · Hub: ${esc(item.hubUrl)}</div>
                  </div>
                  <div style="display:flex;gap:6px">
                    <button class="ghost-btn sm" data-ask-offer="${esc(o.id)}" data-hub="${esc(item.hubUrl)}" data-price="${o.verdictPriceSats}">Ask</button>
                    <button class="${mnt && mnt.enabled ? "ghost-btn danger-subtle" : "primary-btn"} sm" data-mount-offer="${esc(o.id)}" data-hub="${esc(item.hubUrl)}" data-title="${esc(o.title || o.id)}" data-price="${o.verdictPriceSats}" data-mounted="${mnt && mnt.enabled ? "1" : "0"}">
                      ${mnt && mnt.enabled ? "Unmount" : "Trusted Mount"}
                    </button>
                  </div>
                </div>`;
              })
              .join("")
          : '<div class="section-sub">No external offers discovered on connected Hubs right now.</div>'
      }</div>`;

    pane.querySelectorAll("[data-mount-offer]").forEach((btn) => {
      btn.onclick = async () => {
        const offerId = btn.dataset.mountOffer;
        const hubUrl = btn.dataset.hub;
        try {
          if (btn.dataset.mounted === "1") {
            await apiFetch(`/api/judge/v1/offers/mounts?hubUrl=${encodeURIComponent(hubUrl)}&offerId=${encodeURIComponent(offerId)}`, { method: "DELETE" });
            showToast(`Unmounted ${offerId}`);
          } else {
            const cap = Math.max(Number(btn.dataset.price || 25), 1);
            await apiFetch("/api/judge/v1/offers/mounts", {
              method: "POST",
              body: { hubUrl, offerId, title: btn.dataset.title, maxPriceSats: cap, enabled: true },
            });
            showToast(`Trusted Mount enabled (capped at ${formatSats(cap)}/answer)`);
          }
          await refreshAll();
          renderMarketSheet();
        } catch (e) {
          showToast(e.message, true);
        }
      };
    });

    pane.querySelectorAll("[data-ask-offer]").forEach((btn) => {
      btn.onclick = () => {
        openModal(
          `Query Oracle · ${btn.dataset.askOffer}`,
          `<form id="ask-oracle-form" class="form-stack">
            <label class="field-label">Question (Public Memory) or Ground Atom</label>
            <input id="ao-q" class="text-input" type="text" placeholder="What is the 2026 Swiss VAT rate?" required>
            <div id="ao-res" class="section-sub">Max price: ${formatSats(btn.dataset.price)}</div>
            <div style="display:flex;justify-content:flex-end;gap:8px">
              <button type="button" class="ghost-btn" id="ao-close">Close</button>
              <button type="submit" class="primary-btn">Pay &amp; Ask</button>
            </div>
          </form>`,
          (r) => {
            r.querySelector("#ao-close").onclick = closeModal;
            r.querySelector("#ask-oracle-form").onsubmit = async (ev) => {
              ev.preventDefault();
              const q = r.querySelector("#ao-q").value.trim();
              const out = r.querySelector("#ao-res");
              out.textContent = "Querying & verifying receipt offline…";
              try {
                const isAtom = q.includes("(") && q.endsWith(")");
                const res = await apiFetch("/api/judge/v1/offers/query", {
                  method: "POST",
                  body: {
                    hubUrl: btn.dataset.hub,
                    offerId: btn.dataset.askOffer,
                    queryAtom: isAtom ? q : "",
                    publicQuery: isAtom ? "" : q,
                    maxPriceSats: Number(btn.dataset.price || 50),
                  },
                });
                const snips = ((res.result && res.result.publicSnippets) || []).map((s) => `• ${s.path}: ${s.text}`).join("\n");
                out.innerHTML = `<strong>Verdict: ${esc(res.result.verdict)}</strong> (${formatSats(res.result.paidSats)})<pre>${esc(snips || res.result.receiptToken || "")}</pre>`;
                refreshAll();
              } catch (e) {
                out.textContent = e.message;
              }
            };
          }
        );
      };
    });
  } else if (sub === "selling") {
    const selling = state.wallet.selling || [];
    pane.innerHTML = selling.length
      ? `<div class="stack-list">${selling
          .map(
            (s) => `<div class="list-row">
              <div>
                <strong>${esc(s.space)}</strong> <span class="pill pill-ok">${formatSats(s.priceSats)}/answer</span>
                <div class="section-sub">${s.answers || 0} paid answers · Earned ${formatSats(s.sats || 0)} · ${esc(s.hubUrl || "Overlay tunnel")}</div>
              </div>
              <button class="ghost-btn sm danger-subtle" data-revoke="${esc(s.offerId)}" data-space="${esc(s.space)}" data-hub="${esc(s.hubUrl || "")}">Stop Selling</button>
            </div>`
          )
          .join("")}</div>`
      : `<div class="card section-card"><div class="section-sub">You are not selling any Spaces yet. Click <strong>+ Sell a Space</strong> to monetize selected [Public] notes over Nektar's NAT-free Overlay tunnel.</div></div>`;
    pane.querySelectorAll("[data-revoke]").forEach((btn) => {
      btn.onclick = async () => {
        try {
          await apiFetch("/api/judge/v1/offers/revoke", {
            method: "DELETE",
            body: { hubUrl: btn.dataset.hub, offerId: btn.dataset.revoke, shard: btn.dataset.space },
          });
          showToast(`Stopped selling ${btn.dataset.space}`);
          await refreshAll();
          renderMarketSheet();
        } catch (e) {
          showToast(e.message, true);
        }
      };
    });
  } else if (sub === "pools") {
    const pool = await apiFetch("/api/judge/v1/pool/submissions").catch(() => ({ submissions: [] }));
    const subs = pool.submissions || [];
    pane.innerHTML = `
      <div class="banner banner-info" style="margin-bottom:10px">
        <span><strong>3-Payer Anti-Poisoning Pool:</strong> Community Markdown notes stay quarantined until &ge;3 independent paying BSV wallets endorse them and secret/prompt-injection checks pass.</span>
      </div>
      <div class="stack-list">${
        subs.length
          ? subs.map((s) => `<div class="list-row"><div><strong>${esc(s.title || s.id)}</strong><div class="section-sub">Status: ${esc(s.status || "quarantined")} · Endorsements: ${(s.endorsements || []).length}/3</div></div></div>`).join("")
          : '<div class="section-sub">No community pool submissions in local quarantine.</div>'
      }</div>`;
  } else {
    const addr = state.judge.fundAddress || "";
    const sum = state.wallet.summary || {};
    const sg = state.judge.spendGuard || {};
    const qrSVG = addr ? renderQRCodeSVG(addr, 136) : "";
    const payments = (state.wallet.payments || [])
      .slice(0, 20)
      .map(
        (p) => `<div class="list-row">
          <div><strong>${p.direction === "in" ? "+" : "-"}${formatSats(p.sats)}</strong> · ${esc(p.space || p.offerId || p.kind)}<div class="section-sub">${esc(p.txid || "")}</div></div>
          <span class="section-sub">${formatAge(p.createdAt)}</span>
        </div>`
      )
      .join("");
    pane.innerHTML = `
      <div class="mid-grid" style="margin-bottom:12px">
        <div class="card section-card">
          <div class="section-title">BALANCE &amp; SPENDGUARD (SATS ONLY)</div>
          <div style="font-size:22px;font-weight:700">${formatSats(state.judge.balanceSats || 0)}</div>
          <div class="section-sub">Earned: ${formatSats(sum.totalIn || 0)} (${formatSats(sum.todayIn || 0)} today) · Spent: ${formatSats(sum.totalOut || 0)} (${formatSats(sum.todayOut || 0)} today)</div>
          <div class="section-sub">SpendGuard daily cap: ${formatSats(sg.spentToday || 0)} / ${formatSats(sg.maxPerDay || 0)}</div>
          <div class="section-sub">Outbound transfers/sweeps remain CLI-only (<code>nektar system wallet</code>) for safety.</div>
        </div>
        <div class="card section-card" style="align-items:center;text-align:center">
          <div class="section-title">FUNDING ADDRESS</div>
          ${qrSVG ? `<div class="qr-box">${qrSVG}</div>` : ""}
          <code style="font-size:11.5px;word-break:break-all">${esc(addr || "Start Rules daemon to view funding address")}</code>
        </div>
      </div>
      <div class="section-title" style="margin-bottom:6px">SETTLED PAYMENTS LEDGER</div>
      <div class="stack-list">${payments || '<div class="section-sub">No settled satoshi payments yet (local Nektar usage is $0 / 0 sats).</div>'}</div>`;
  }
}

/* ---------------- 5. AGENTS & HEALTH SHEET ---------------- */
async function renderAgentsSheet() {
  setSheetHeader("Connected AI Agents & System Health", `<button id="ag-connect-all" class="primary-btn sm" type="button">Connect All Detected</button>`);
  document.getElementById("ag-connect-all").onclick = async () => {
    try {
      const r = await apiFetch("/api/host/connect-agent", { method: "POST", body: { agentId: "" } });
      showToast(r.detail || "Connected detected AI agents");
      await refreshAll();
      renderAgentsSheet();
    } catch (e) {
      showToast(e.message, true);
    }
  };
  const body = document.getElementById("sheet-body");
  const [doc, hubsRes, syncRes] = await Promise.all([
    apiFetch("/api/judge/v1/tools/doctor", { method: "POST", body: {} }).catch(() => ({ checks: [] })),
    apiFetch("/api/judge/v1/hubs").catch(() => ({ hubs: [] })),
    apiFetch("/api/judge/v1/sync/status").catch(() => ({})),
  ]);

  const workingSpaces = state.spaces.filter((s) => !String(s.repo).startsWith("proof-")).map((s) => s.repo);
  const agentsHTML = (state.clients || [])
    .map((c) => {
      const g = state.grants[c.id];
      const restricted = g && g.spaces && g.spaces.length > 0;
      return `<div class="list-row">
        <div style="flex:1">
          <strong>${esc(c.label || c.id)}</strong> ${c.docked ? '<span class="pill pill-ok">Connected</span>' : '<span class="pill">Not wired</span>'}
          <div class="section-sub">Space Access: <strong>${restricted ? esc(g.spaces.join(", ")) : "All working Spaces (Locked Vault excluded)"}</strong></div>
        </div>
        <div style="display:flex;gap:6px">
          <button class="ghost-btn sm" data-perm-agent="${esc(c.id)}" data-perm-label="${esc(c.label || c.id)}">Spaces…</button>
          <button class="ghost-btn sm" data-wire-agent="${esc(c.id)}">${c.docked ? "Re-sync" : "Connect"}</button>
        </div>
      </div>`;
    })
    .join("");

  const checksHTML = (doc.checks || [])
    .slice(0, 10)
    .map((c) => {
      const cls = c.status === "green" ? "pill-ok" : c.status === "red" ? "pill-bad" : "pill-warn";
      return `<div class="list-row"><span><strong>${esc(c.name)}</strong> — <span class="section-sub">${esc(c.detail || "")}</span></span><span class="pill ${cls}">${esc(String(c.status || "info").toUpperCase())}</span></div>`;
    })
    .join("");

  body.innerHTML = `
    <div class="mid-grid">
      <section class="card section-card">
        <div class="section-title">PER-AGENT SPACE PERMISSIONS</div>
        <div class="stack-list">${agentsHTML || '<div class="section-sub">No local AI clients detected.</div>'}</div>
      </section>
      <section class="card section-card">
        <div class="section-title">HEALTH, WALLET MODE &amp; SYNC</div>
        <div class="section-sub">Wallet mode: <strong>${esc(state.judge.walletMode || "embedded")}</strong> · Multi-device sync: <strong>${syncRes.paired ? "Paired" : "Single device"}</strong> · Hubs: <strong>${(hubsRes.hubs || []).length}</strong></div>
        <div class="stack-list">${checksHTML || '<div class="section-sub">Health checks clean.</div>'}</div>
      </section>
    </div>`;

  body.querySelectorAll("[data-wire-agent]").forEach((btn) => {
    btn.onclick = async () => {
      try {
        const r = await apiFetch("/api/host/connect-agent", { method: "POST", body: { agentId: btn.dataset.wireAgent } });
        showToast(r.detail);
        await refreshAll();
        renderAgentsSheet();
      } catch (e) {
        showToast(e.message, true);
      }
    };
  });

  body.querySelectorAll("[data-perm-agent]").forEach((btn) => {
    btn.onclick = () => {
      const id = btn.dataset.permAgent;
      const cur = new Set(((state.grants[id] && state.grants[id].spaces) || []));
      const boxes = workingSpaces
        .map(
          (sp) => `<label class="todo-item"><input type="checkbox" class="ag-sp-cb" value="${esc(sp)}" ${cur.has(sp) ? "checked" : ""}><span>${esc(sp)}</span></label>`
        )
        .join("");
      openModal(
        `Space Access · ${btn.dataset.permLabel}`,
        `<form id="ag-perm-form" class="form-stack">
          <p class="section-sub">Leave all unchecked to allow all non-paused working Spaces (default), or tick specific Spaces to isolate this agent. Locked Vault stays inaccessible either way.</p>
          <div class="card" style="padding:8px;max-height:220px;overflow-y:auto">${boxes || "No Spaces yet."}</div>
          <div style="display:flex;justify-content:space-between;gap:8px">
            <button type="button" class="ghost-btn sm" id="ag-all-btn">Allow All Working Spaces</button>
            <button type="submit" class="primary-btn sm">Save Permissions</button>
          </div>
        </form>`,
        (r) => {
          r.querySelector("#ag-all-btn").onclick = async () => {
            await apiFetch("/api/memory/v1/dock/grants", { method: "POST", body: { clientId: id, spaces: [] } });
            closeModal();
            showToast(`${id}: allowed all working Spaces`);
            await refreshAll();
            renderAgentsSheet();
          };
          r.querySelector("#ag-perm-form").onsubmit = async (ev) => {
            ev.preventDefault();
            const picked = Array.from(r.querySelectorAll(".ag-sp-cb:checked")).map((c) => c.value);
            await apiFetch("/api/memory/v1/dock/grants", { method: "POST", body: { clientId: id, spaces: picked } });
            closeModal();
            showToast(picked.length ? `${id} restricted to ${picked.length} Space(s)` : `${id}: allowed all working Spaces`);
            await refreshAll();
            renderAgentsSheet();
          };
        }
      );
    };
  });
}

/* ---------------- 6. RECEIPTS & OFFLINE VERIFY SHEET ---------------- */
async function renderReceiptsSheet() {
  setSheetHeader(
    "Receipts & Offline Verification",
    `<button id="rc-open-html" class="primary-btn sm" type="button">Export .proof.html</button>
     <button id="rc-copy-pr" class="ghost-btn sm" type="button">Copy PR Proof</button>`
  );
  document.getElementById("rc-open-html").onclick = async () => {
    try {
      const r = await apiFetch("/api/host/proof", { method: "POST", body: {} });
      showToast(r.detail);
    } catch (e) {
      showToast(e.message, true);
    }
  };
  document.getElementById("rc-copy-pr").onclick = async () => {
    try {
      const r = await apiFetch("/api/host/proof", { method: "POST", body: { copyPr: true, space: state.activeSpace } });
      showToast(r.detail);
    } catch (e) {
      showToast(e.message, true);
    }
  };

  const body = document.getElementById("sheet-body");
  const transitions = await apiFetch(`/api/judge/v1/ledger/${encodeURIComponent(state.activeSpace.replace(/\//g, "-"))}/transitions`).catch(() => ({ transitions: [] }));

  const verdictsHTML = (transitions.transitions || [])
    .slice(-15)
    .reverse()
    .map(
      (tr) => `<div class="list-row">
        <div><strong>${esc(tr.verdict)}</strong> · <code>${esc(tr.queryAtom || "")}</code><div class="section-sub">RulesRoot: ${esc((tr.rulesRoot || "").slice(0, 16))}…</div></div>
      </div>`
    )
    .join("");

  const activityHTML = (state.accessLog || [])
    .slice(0, 15)
    .map(
      (a) => `<div class="list-row"><span><strong>${esc(a.client)}</strong> ${esc(a.op)} <code>${esc(a.shard)}</code></span><span class="section-sub">${formatAge(a.ts)}</span></div>`
    )
    .join("");

  body.innerHTML = `
    <section class="card section-card" style="margin-bottom:12px">
      <div class="section-title">VERIFY ANY RECEIPT OFFLINE (nektarr1.* / .proof.html / .zip PATH)</div>
      <form id="rc-verify-form" class="inline-form">
        <input id="rc-verify-input" class="text-input" type="text" placeholder="Paste nektarr1.* token or local .proof.html / .zip file path…" required>
        <button class="primary-btn sm" type="submit">Verify Offline</button>
      </form>
      <div id="rc-verify-out" class="section-sub">${esc(HONESTY_NOTICE)}</div>
    </section>
    <div class="mid-grid">
      <section class="card section-card">
        <div class="section-title">SIGNED RULE VERDICTS (${(transitions.transitions || []).length})</div>
        <div class="stack-list">${verdictsHTML || '<div class="section-sub">No signed Rule transitions in this Space yet.</div>'}</div>
      </section>
      <section class="card section-card">
        <div class="section-title">BRAIN ACTIVITY LOG</div>
        <div class="stack-list">${activityHTML || '<div class="section-sub">No recent Brain reads/writes logged.</div>'}</div>
      </section>
    </div>`;

  document.getElementById("rc-verify-form").onsubmit = async (ev) => {
    ev.preventDefault();
    const val = document.getElementById("rc-verify-input").value.trim();
    if (!val) return;
    const out = document.getElementById("rc-verify-out");
    out.textContent = "Verifying signature & Merkle proofs offline…";
    try {
      const r = await apiFetch("/api/host/verify", { method: "POST", body: { input: val } });
      out.innerHTML = `<span class="pill ${r.ok ? "pill-ok" : "pill-bad"}">${r.ok ? "VERIFIED OFFLINE" : "FAILED"}</span> <pre>${esc(r.detail || "")}</pre>`;
    } catch (e) {
      out.textContent = e.message;
    }
  };
}

/* ---------------- 6. SETTINGS SHEET ---------------- */
async function renderSettingsSheet() {
  setSheetHeader("Settings", "");
  const body = document.getElementById("sheet-body");
  const pref = getThemePref();
  const disc = state.host.discipline || {};
  const freezeVal = Array.isArray(disc.freezePaths) ? disc.freezePaths.join(", ") : "";
  const online = state.judge.online || state.memory.online;

  const [backupRes, docRes] = await Promise.all([
    apiFetch("/api/judge/v1/ops/backup/status").catch(() => null),
    apiFetch("/api/judge/v1/doctor").catch(() => null),
  ]);
  const bak = backupRes?.status || backupRes || {};
  const bakLabel = bak.totalBackups ? `${bak.totalBackups} saved · ${formatAge(bak.lastBackupAt)}` : "None yet";
  const docStatus = docRes?.status || (online ? "ok" : "stopped");
  const netName = state.host.network || "main";
  const armedCnt = (state.host.armedClients || []).length;

  body.innerHTML = `
    <section class="list-card">
      <div class="row-item">
        <div><strong>Appearance</strong><div class="section-sub">Light, Dark, or match Windows</div></div>
        <div class="seg-control">
          <button class="seg-btn ${pref === "auto" ? "active" : ""}" data-theme-set="auto" type="button">Auto</button>
          <button class="seg-btn ${pref === "light" ? "active" : ""}" data-theme-set="light" type="button">Light</button>
          <button class="seg-btn ${pref === "dark" ? "active" : ""}" data-theme-set="dark" type="button">Dark</button>
        </div>
      </div>
    </section>

    <section class="list-card">
      <div class="row-item">
        <div><strong>Protection</strong><div class="section-sub">Unified default Rules, verify &amp; secret guard</div></div>
        <span class="pill ${online ? "ok" : "neutral"}">${online ? "Protected" : "Stopped"}</span>
      </div>
      <div class="row-item">
        <div><strong>Offline mode</strong><div class="section-sub">Disable external Hub timestamping</div></div>
        <button id="st-offline-btn" class="ghost-btn sm" type="button">${state.host.offline ? "Go Online" : "Go Offline"}</button>
      </div>
      <form id="st-freeze-form" class="row-item" style="flex-wrap:wrap">
        <div style="flex:1;min-width:180px"><strong>Freeze paths</strong><div class="section-sub">Comma-separated read-only paths</div></div>
        <div style="display:flex;gap:6px;min-width:240px">
          <input id="st-freeze-in" class="text-input" type="text" placeholder="e.g. migrations/, prod/" value="${esc(freezeVal)}">
          <button class="ghost-btn sm" type="submit">Save</button>
        </div>
      </form>
      <div class="row-item">
        <div><strong>Safety packs</strong><div class="section-sub">Re-sync default rules &amp; IDE hooks</div></div>
        <button id="st-pack-btn" class="ghost-btn sm" type="button">Sync</button>
      </div>
    </section>

    <section class="list-card">
      <div class="row-item">
        <div><strong>Agents</strong><div class="section-sub">${armedCnt} connected</div></div>
        <div style="display:flex;gap:6px">
          <button id="st-connect-btn" class="ghost-btn sm" type="button">Connect all</button>
          <button id="st-agents-btn" class="ghost-btn sm" type="button">Manage →</button>
        </div>
      </div>
      <div class="row-item">
        <div><strong>Market &amp; Wallet</strong><div class="section-sub">${formatSats(state.wallet.summary.balanceSats ?? state.judge.balanceSats ?? 0)}</div></div>
        <button id="st-market-btn" class="ghost-btn sm" type="button">Open →</button>
      </div>
      <div class="row-item">
        <div><strong>Encrypted backups</strong><div class="section-sub">${esc(bakLabel)}</div></div>
        <button id="st-backup-btn" class="ghost-btn sm" type="button">Backup now</button>
      </div>
      <div class="row-item">
        <div><strong>Health check</strong><div class="section-sub">Status: ${esc(docStatus)}</div></div>
        <button id="st-doctor-btn" class="ghost-btn sm" type="button">Run Doctor</button>
      </div>
    </section>

    <section class="list-card">
      <div class="row-item">
        <div><strong>Version</strong><div class="section-sub mono">v${esc(state.host.version || "")} · ${esc(netName)}</div></div>
        <span class="pill neutral">${esc(netName)}</span>
      </div>
      <div class="row-item">
        <div><strong>Data folder</strong><div class="section-sub mono">${esc(state.host.dataDir || "")}</div></div>
      </div>
      <div class="row-item">
        <div><strong>Background engines</strong><div class="section-sub">Brain (:18422) &amp; Rules (:18420)</div></div>
        <button id="st-power-btn" class="ghost-btn sm" style="${online ? "color:var(--bad)" : ""}" type="button">${online ? "Stop Nektar" : "Start Nektar"}</button>
      </div>
    </section>`;

  body.querySelectorAll("[data-theme-set]").forEach((btn) => {
    btn.onclick = () => {
      applyTheme(btn.dataset.themeSet);
      renderSettingsSheet();
    };
  });
  document.getElementById("st-offline-btn").onclick = async () => {
    const arg = state.host.offline ? "online" : "offline";
    try {
      const r = await apiFetch("/api/host/mode", { method: "POST", body: { mode: "Offline", arg } });
      showToast(r.detail || "Updated");
      refreshAll();
    } catch (e) { showToast(e.message, true); }
  };
  document.getElementById("st-freeze-form").onsubmit = async (ev) => {
    ev.preventDefault();
    const arg = document.getElementById("st-freeze-in").value.trim();
    try {
      await apiFetch("/api/host/mode", { method: "POST", body: { mode: arg ? "Freeze" : "Strict", arg } });
      showToast(arg ? "Freeze updated" : "Freeze cleared");
      refreshAll();
    } catch (e) { showToast(e.message, true); }
  };
  document.getElementById("st-pack-btn").onclick = async () => {
    try { await apiFetch("/api/host/pack", { method: "POST", body: { packId: "safe-coding" } }); showToast("Safety rules synced"); }
    catch (e) { showToast(e.message, true); }
  };
  document.getElementById("st-connect-btn").onclick = async () => {
    try { await apiFetch("/api/host/connect-agent", { method: "POST", body: { agentId: "" } }); showToast("Agents connected"); refreshAll(); }
    catch (e) { showToast(e.message, true); }
  };
  document.getElementById("st-agents-btn").onclick = () => openSheet("agents");
  document.getElementById("st-market-btn").onclick = () => openSheet("market", { subtab: "wallet" });
  document.getElementById("st-backup-btn").onclick = async () => {
    try { await apiFetch("/api/judge/v1/ops/backup/now", { method: "POST", body: {} }); showToast("Backup saved"); renderSettingsSheet(); }
    catch (e) { showToast(e.message, true); }
  };
  document.getElementById("st-doctor-btn").onclick = () => openSheet("agents");
  document.getElementById("st-power-btn").onclick = async () => {
    try {
      await apiFetch(online ? "/api/host/stop-engines" : "/api/host/start-engines", { method: "POST", body: {} });
      showToast(online ? "Stopped" : "Started");
      refreshAll();
    } catch (e) { showToast(e.message, true); }
  };
}
