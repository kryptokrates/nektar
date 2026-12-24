import {
  state,
  esc,
  formatSats,
  formatAge,
  apiFetch,
  showToast,
  openModal,
  closeModal,
  switchTab,
  openOverflowView,
  applyTheme,
  getThemePref,
  refreshAll,
} from "./app.js";
import { renderQRCodeSVG } from "./qr.js";

const HONESTY_NOTICE =
  "Selective disclosure, not real-world truth: proofs establish that a fragment or Active Law verdict was recorded before its timestamp and never altered.";

/* ---------------- 4. PROOFS TAB (ZERO PATH PROMPTS) ---------------- */
export async function renderProofsView() {
  const root = document.getElementById("view-proofs");
  if (!root) return;
  const sp = state.activeSpace || "personal";
  const shard = sp.replace(/\//g, "-").toLowerCase();
  const transitions = await apiFetch(`/api/judge/v1/ledger/${encodeURIComponent(shard)}/transitions`).catch(() => ({ transitions: [] }));

  const verdictsHTML = (transitions.transitions || []).slice(-14).reverse().map((tr) =>
    `<div class="list-row">
      <div style="min-width:0;flex:1">
        <span class="pill ${tr.verdict === "DENIED" ? "pill-bad" : tr.verdict === "PROVEN" ? "pill-ok" : "pill-warn"}">${esc(tr.verdict)}</span>
        <code class="mono">${esc(tr.queryAtom || "")}</code>
        <div class="section-sub mono">RulesRoot ${(tr.rulesRoot || "").slice(0, 16)}…</div>
      </div>
    </div>`
  ).join("");

  const accessHTML = (state.accessLog || []).slice(0, 14).map((a) =>
    `<div class="list-row">
      <span><strong>${esc(a.client)}</strong> ${esc(a.op)} <code class="mono">${esc(a.shard)}${a.seq ? `#${a.seq}` : ""}</code></span>
      <span class="section-sub">${formatAge(a.ts)}</span>
    </div>`
  ).join("");

  root.innerHTML = `
    <section class="stage">
      <div class="stage-head">
        <div>
          <strong>Offline Proof &amp; Receipt Verifier</strong>
          <span class="section-sub"> · Drag &amp; drop <code>.proof.html</code>, <code>.receipt.json</code>, or <code>.zip</code> — or paste <code>nektarr1.*</code></span>
        </div>
        <div style="display:flex;gap:6px">
          <button id="pf-export-html" class="primary-btn sm" type="button">Export .proof.html</button>
          <button id="pf-copy-pr" class="ghost-btn sm" type="button">Copy PR Proof</button>
        </div>
      </div>
      <div style="padding:16px 18px;display:flex;flex-direction:column;gap:10px">
        <div id="pf-dropzone" class="dropzone">
          <div style="font-weight:600;margin-bottom:4px">Drop a <code>.proof.html</code> Proof Card, <code>.receipt.json</code>, or <code>.zip</code> bundle here</div>
          <div class="section-sub" style="margin-bottom:10px">Verified 100% offline in memory (zero hosted verifier links, zero filesystem path prompts)</div>
          <label class="ghost-btn sm" style="cursor:pointer">
            <span>Choose File…</span>
            <input id="pf-file-in" type="file" accept=".html,.json,.zip" hidden>
          </label>
        </div>
        <form id="pf-token-form" class="inline-form">
          <input id="pf-token-in" class="text-input mono" type="text" placeholder="Or paste nektarr1.* / nektarp1.* receipt token…">
          <button class="primary-btn sm" type="submit">Verify Offline</button>
        </form>
        <div id="pf-verify-out" class="section-sub">${esc(HONESTY_NOTICE)}</div>
      </div>
    </section>

    <div class="mid-grid">
      <section class="card">
        <div class="section-head"><h2 class="section-title">Signed Active Law Verdicts (${(transitions.transitions || []).length})</h2></div>
        <div class="stack-list">${verdictsHTML || `<div class="empty-quiet">No signed adjudication transitions in <code>${esc(sp)}</code> yet.</div>`}</div>
      </section>
      <section class="card">
        <div class="section-head"><h2 class="section-title">Secret-Free Fragment Access Log</h2></div>
        <div class="stack-list">${accessHTML || `<div class="empty-quiet">No recent fragment reads or writes logged.</div>`}</div>
      </section>
    </div>`;

  root.querySelector("#pf-export-html").onclick = async () => {
    try { const r = await apiFetch("/api/host/proof", { method: "POST", body: {} }); showToast(r.detail); }
    catch (e) { showToast(e.message, true); }
  };
  root.querySelector("#pf-copy-pr").onclick = async () => {
    try { const r = await apiFetch("/api/host/proof", { method: "POST", body: { copyPr: true, space: sp } }); showToast(r.detail); }
    catch (e) { showToast(e.message, true); }
  };

  const outEl = root.querySelector("#pf-verify-out");
  const verifyFileInMemory = (file) => {
    if (!file) return;
    outEl.textContent = `Verifying ${file.name} offline…`;
    const reader = new FileReader();
    reader.onload = async () => {
      const bytes = new Uint8Array(reader.result);
      let bin = "";
      for (let i = 0; i < bytes.length; i += 8192) {
        bin += String.fromCharCode(...bytes.subarray(i, i + 8192));
      }
      try {
        const r = await apiFetch("/api/host/verify", {
          method: "POST",
          body: { filename: file.name, payloadBase64: btoa(bin) },
        });
        outEl.innerHTML = `<span class="pill ${r.ok ? "pill-ok" : "pill-bad"}">${r.ok ? "VERIFIED OFFLINE" : "TAMPER / INVALID"}</span> <pre>${esc(r.detail || "")}</pre>`;
      } catch (e) { outEl.textContent = e.message; }
    };
    reader.readAsArrayBuffer(file);
  };

  const dz = root.querySelector("#pf-dropzone");
  dz.ondragover = (e) => { e.preventDefault(); dz.classList.add("drag-over"); };
  dz.ondragleave = () => dz.classList.remove("drag-over");
  dz.ondrop = (e) => { e.preventDefault(); dz.classList.remove("drag-over"); verifyFileInMemory(e.dataTransfer?.files?.[0]); };
  root.querySelector("#pf-file-in").onchange = (e) => verifyFileInMemory(e.target.files?.[0]);

  root.querySelector("#pf-token-form").onsubmit = async (ev) => {
    ev.preventDefault();
    const val = root.querySelector("#pf-token-in").value.trim();
    if (!val) return;
    outEl.textContent = "Verifying signature & Merkle inclusion offline…";
    try {
      const r = await apiFetch("/api/host/verify", { method: "POST", body: { input: val } });
      outEl.innerHTML = `<span class="pill ${r.ok ? "pill-ok" : "pill-bad"}">${r.ok ? "VERIFIED OFFLINE" : "FAILED"}</span> <pre>${esc(r.detail || "")}</pre>`;
    } catch (e) { outEl.textContent = e.message; }
  };
}

/* ---------------- OVERFLOW VIEWS: AGENTS · CREATOR ORACLES (#SEQ-BASED) · SETTINGS ---------------- */
export async function renderOverflowView() {
  const root = document.getElementById("view-overflow");
  if (!root) return;
  if (state.overflowView === "agents") return renderAgentsView(root);
  if (state.overflowView === "oracles") return renderCreatorOraclesView(root);
  return renderSettingsView(root);
}

async function renderAgentsView(root) {
  const doc = await apiFetch("/api/judge/v1/tools/doctor", { method: "POST", body: {} }).catch(() => ({ checks: [] }));
  const workingSpaces = state.spaces.filter((s) => !String(s.repo || s.name).startsWith("proof-")).map((s) => s.repo || s.name);

  root.innerHTML = `
    <div class="card">
      <div class="section-head">
        <div><strong>Connected AI Agents &amp; Space Isolation</strong></div>
        <div style="display:flex;gap:6px">
          <button id="ag-wire-all" class="primary-btn sm" type="button">Connect All Detected</button>
          <button id="ag-back" class="ghost-btn sm" type="button">← Live</button>
        </div>
      </div>
      <div class="mid-grid">
        <div class="stack-list">${
          (state.clients || []).map((c) => {
            const g = state.grants[c.id];
            const scope = g?.spaces?.length ? g.spaces.join(", ") : "All active Spaces (Locked Vault excluded)";
            return `<div class="list-row">
              <div style="flex:1">
                <strong>${esc(c.label || c.id)}</strong> ${c.docked ? `<span class="pill pill-ok">Connected</span>` : `<span class="pill">Unwired</span>`}
                <div class="section-sub">Spaces: ${esc(scope)}</div>
              </div>
              <div style="display:flex;gap:5px">
                <button type="button" class="ghost-btn sm" data-viewas-ag="${esc(c.id)}">View as</button>
                <button type="button" class="ghost-btn sm" data-grant-ag="${esc(c.id)}" data-grant-lbl="${esc(c.label || c.id)}">Spaces…</button>
                <button type="button" class="ghost-btn sm" data-wire-ag="${esc(c.id)}">${c.docked ? "Re-sync" : "Connect"}</button>
              </div>
            </div>`;
          }).join("") || `<div class="empty-quiet">No local AI clients detected yet.</div>`
        }</div>
        <div class="stack-list">${
          (doc.checks || []).slice(0, 9).map((c) =>
            `<div class="list-row"><span><strong>${esc(c.name)}</strong> · <span class="section-sub">${esc(c.detail || "")}</span></span><span class="pill ${c.status === "green" ? "pill-ok" : c.status === "red" ? "pill-bad" : "pill-warn"}">${esc(c.status)}</span></div>`
          ).join("") || `<div class="empty-quiet">All local health checks green.</div>`
        }</div>
      </div>
    </div>`;

  root.querySelector("#ag-back").onclick = () => switchTab("live");
  root.querySelector("#ag-wire-all").onclick = async () => {
    try { const r = await apiFetch("/api/host/connect-agent", { method: "POST", body: { agentId: "" } }); showToast(r.detail); await refreshAll(); renderAgentsView(root); }
    catch (e) { showToast(e.message, true); }
  };
  root.querySelectorAll("[data-viewas-ag]").forEach((b) => {
    b.onclick = () => switchTab("memory", { viewer: "agent", clientId: b.dataset.viewasAg });
  });
  root.querySelectorAll("[data-wire-ag]").forEach((b) => {
    b.onclick = async () => {
      try { const r = await apiFetch("/api/host/connect-agent", { method: "POST", body: { agentId: b.dataset.wireAg } }); showToast(r.detail); await refreshAll(); renderAgentsView(root); }
      catch (e) { showToast(e.message, true); }
    };
  });
  root.querySelectorAll("[data-grant-ag]").forEach((b) => {
    b.onclick = () => {
      const id = b.dataset.grantAg;
      const cur = new Set(state.grants[id]?.spaces || []);
      openModal(
        `Space Scope · ${b.dataset.grantLbl}`,
        `<form id="grant-form" class="form-stack">
          <div class="section-sub">Tick specific Spaces to isolate this agent, or leave unchecked to grant all non-paused working Spaces (Locked Vault stays isolated).</div>
          <div class="stack-list">${workingSpaces.map((s) => `<label class="todo-item"><input type="checkbox" class="gr-cb" value="${esc(s)}" ${cur.has(s) ? "checked" : ""}><span>${esc(s)}</span></label>`).join("")}</div>
          <div style="display:flex;justify-content:flex-end;gap:8px"><button class="primary-btn sm" type="submit">Save Scope</button></div>
        </form>`,
        (m) => {
          m.querySelector("#grant-form").onsubmit = async (ev) => {
            ev.preventDefault();
            const spaces = Array.from(m.querySelectorAll(".gr-cb:checked")).map((c) => c.value);
            await apiFetch("/api/memory/v1/dock/grants", { method: "POST", body: { clientId: id, spaces } });
            closeModal();
            showToast(`Updated Space scope for ${id}`);
            await refreshAll();
            renderAgentsView(root);
          };
        }
      );
    };
  });
}

async function renderCreatorOraclesView(root) {
  const sp = state.activeSpace || "personal";
  const sub = state.overflowSubtab || "publish";

  root.innerHTML = `
    <div class="card">
      <div class="section-head">
        <div>
          <strong>Creator Expansion · Live Pay-Per-Answer BRC-105 Oracles</strong>
          <div class="section-sub">Zero <code>.zip</code> copy-piracy: raw fragments stay on your machine; buyers only receive matched <code>[Public]</code> answers + <code>nektarr1.*</code> receipts.</div>
        </div>
        <button id="or-back" class="ghost-btn sm" type="button">← Live</button>
      </div>
      <div class="seg-control" style="margin-bottom:12px">
        ${[
          ["publish", `Publish Fragments (${sp})`],
          ["discover", "Discover & Trusted Mounts"],
          ["selling", `Active Oracles (${(state.wallet.selling || []).length})`],
          ["pools", "3-Payer Anti-Poisoning Pools"],
          ["wallet", `Wallet & SpendGuard (${formatSats(state.judge.balanceSats || 0)})`],
        ].map(([id, lbl]) => `<button type="button" class="seg-btn ${sub === id ? "active" : ""}" data-or-tab="${id}">${esc(lbl)}</button>`).join("")}
      </div>
      <div id="or-pane">Loading…</div>
    </div>`;

  root.querySelector("#or-back").onclick = () => switchTab("live");
  root.querySelectorAll("[data-or-tab]").forEach((b) => {
    b.onclick = () => { state.overflowSubtab = b.dataset.orTab; renderCreatorOraclesView(root); };
  });

  const pane = root.querySelector("#or-pane");
  if (sub === "publish") {
    const vr = await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/fragments?limit=100`).catch(() => ({ fragments: [] }));
    const eligible = (vr.fragments || []).filter((f) => f.accessZone !== "Locked Vault" && f.visible);
    pane.innerHTML = `<form id="or-pub-form" class="form-stack">
      <label class="field-label">1. Select Memory Fragments by <code>#seq</code> to secret-scan &amp; promote to [Public] (Locked Vault fragments are excluded)</label>
      <div class="stack-list" style="max-height:210px;overflow-y:auto">${
        eligible.length
          ? eligible.map((f) => `<label class="list-row" style="cursor:pointer">
              <div style="display:flex;align-items:center;gap:8px;min-width:0;flex:1">
                <input type="checkbox" class="or-seq-cb" value="${f.seq}" ${f.accessZone === "Public" ? "checked" : ""}>
                <span class="frag-seq">#${f.seq}</span>
                <span class="pill mono">${esc(f.domain || "default")}</span>
                <span style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc((f.previewText || "").split("\n")[0] || `Fragment #${f.seq}`)}</span>
              </div>
              <span class="pill ${f.accessZone === "Public" ? "pill-ok" : "pill-amber"}">${f.accessZone === "Public" ? "Public" : "Promote → Public"}</span>
            </label>`).join("")
          : `<div class="empty-quiet">No eligible non-Vault fragments in <code>${esc(sp)}</code> yet.</div>`
      }</div>
      <div class="mid-grid">
        <div><label class="field-label">Oracle Title</label><input id="or-title" class="text-input" type="text" value="${esc(sp)} Live Oracle" required></div>
        <div><label class="field-label">Price per Answer (sats)</label><input id="or-price" class="text-input" type="number" min="1" value="25" required></div>
      </div>
      <input id="or-sum" class="text-input" type="text" placeholder="Short description shown on Overlay Hub…">
      <div style="display:flex;justify-content:flex-end"><button class="primary-btn sm" type="submit">Secret-Scan Fragments &amp; Publish Live Oracle</button></div>
    </form>`;
    pane.querySelector("#or-pub-form").onsubmit = async (ev) => {
      ev.preventDefault();
      const seqs = Array.from(pane.querySelectorAll(".or-seq-cb:checked")).map((c) => Number(c.value));
      if (!seqs.length) return showToast("Select at least one fragment #seq", true);
      const shard = sp.toLowerCase().replace(/[^a-z0-9_-]+/g, "-").replace(/^-+|-+$/g, "") || "personal";
      try {
        await apiFetch(`/api/host/promote-public?space=${encodeURIComponent(sp)}`, {
          method: "POST",
          body: { seqs, syncToRules: true },
        });
        await apiFetch("/api/judge/v1/offers/publish", {
          method: "POST",
          body: {
            shard,
            title: pane.querySelector("#or-title").value.trim(),
            summary: pane.querySelector("#or-sum").value.trim(),
            tunnel: true,
            verdictPriceSats: Number(pane.querySelector("#or-price").value || 25),
            allowPublicMemory: true,
            memorySpace: sp,
          },
        });
        showToast("Published Live Oracle on Overlay");
        await refreshAll();
        state.overflowSubtab = "selling";
        renderCreatorOraclesView(root);
      } catch (e) { showToast(e.message, true); }
    };
  } else if (sub === "discover") {
    const disc = await apiFetch("/api/judge/v1/offers/discover").catch(() => ({ offers: [] }));
    const mounts = new Map((state.wallet.mounts || []).map((m) => [`${m.hubUrl}|${m.offerId}`.toLowerCase(), m]));
    pane.innerHTML = `<div class="stack-list">${
      (disc.offers || []).map((item) => {
        const o = item.offer || {};
        const mnt = mounts.get(`${item.hubUrl}|${o.id}`.toLowerCase());
        return `<div class="list-row">
          <div><strong>${esc(o.title || o.id)}</strong> <span class="pill">${formatSats(o.verdictPriceSats)}/answer</span> ${mnt?.enabled ? `<span class="pill pill-ok">TRUSTED MOUNT</span>` : ""}<div class="section-sub">${esc(o.summary || "")} · ${esc(item.hubUrl)}</div></div>
          <button type="button" class="${mnt?.enabled ? "ghost-btn danger-subtle" : "primary-btn"} sm" data-mnt="${esc(o.id)}" data-hub="${esc(item.hubUrl)}" data-price="${o.verdictPriceSats}" data-title="${esc(o.title || o.id)}" data-on="${mnt?.enabled ? "1" : "0"}">${mnt?.enabled ? "Unmount" : "Trusted Mount"}</button>
        </div>`;
      }).join("") || `<div class="empty-quiet">No external Live Oracles discovered on connected Hubs right now.</div>`
    }</div>`;
    pane.querySelectorAll("[data-mnt]").forEach((b) => {
      b.onclick = async () => {
        try {
          if (b.dataset.on === "1") {
            await apiFetch(`/api/judge/v1/offers/mounts?hubUrl=${encodeURIComponent(b.dataset.hub)}&offerId=${encodeURIComponent(b.dataset.mnt)}`, { method: "DELETE" });
          } else {
            await apiFetch("/api/judge/v1/offers/mounts", { method: "POST", body: { hubUrl: b.dataset.hub, offerId: b.dataset.mnt, title: b.dataset.title, maxPriceSats: Math.max(Number(b.dataset.price || 25), 1), enabled: true } });
          }
          await refreshAll();
          renderCreatorOraclesView(root);
        } catch (e) { showToast(e.message, true); }
      };
    });
  } else if (sub === "selling") {
    const selling = state.wallet.selling || [];
    pane.innerHTML = `<div class="stack-list">${
      selling.map((s) => `<div class="list-row">
        <div><strong>${esc(s.space)}</strong> <span class="pill pill-ok">${formatSats(s.priceSats)}/answer</span><div class="section-sub">${s.answers || 0} answers · Earned ${formatSats(s.sats || 0)}</div></div>
        <button type="button" class="ghost-btn danger-subtle sm" data-rev-off="${esc(s.offerId)}" data-hub="${esc(s.hubUrl || "")}" data-sp="${esc(s.space)}">Stop Oracle</button>
      </div>`).join("") || `<div class="empty-quiet">No active Live Oracles running.</div>`
    }</div>`;
    pane.querySelectorAll("[data-rev-off]").forEach((b) => {
      b.onclick = async () => {
        await apiFetch("/api/judge/v1/offers/revoke", { method: "DELETE", body: { hubUrl: b.dataset.hub, offerId: b.dataset.revOff, shard: b.dataset.sp } });
        await refreshAll();
        renderCreatorOraclesView(root);
      };
    });
  } else if (sub === "pools") {
    const pool = await apiFetch("/api/judge/v1/pool/submissions").catch(() => ({ submissions: [] }));
    pane.innerHTML = `<div class="stack-list">${
      (pool.submissions || []).map((s) => `<div class="list-row"><div><strong>${esc(s.title || s.id)}</strong><div class="section-sub">Status: ${esc(s.status || "quarantined")} · Independent Payers: ${(s.endorsements || []).length}/3</div></div></div>`).join("") ||
      `<div class="empty-quiet">No community pool submissions in local 3-payer anti-poisoning quarantine.</div>`
    }</div>`;
  } else {
    const addr = state.judge.fundAddress || "";
    const sg = state.judge.spendGuard || {};
    const qrSVG = addr ? renderQRCodeSVG(addr, 128) : "";
    pane.innerHTML = `<div class="mid-grid">
      <div class="card">
        <div class="section-title">Balance &amp; SpendGuard</div>
        <div style="font-size:22px;font-weight:700;margin:6px 0">${formatSats(state.judge.balanceSats || 0)}</div>
        <div class="section-sub">SpendGuard daily cap: ${formatSats(sg.spentToday || 0)} / ${formatSats(sg.maxPerDay || 0)}</div>
        <div class="section-sub">Local Memory &amp; Active Law usage is always $0 / 0 sats.</div>
      </div>
      <div class="card" style="text-align:center">
        <div class="section-title">Funding Address</div>
        ${qrSVG ? `<div class="qr-box">${qrSVG}</div>` : ""}
        <div class="section-sub mono" style="word-break:break-all">${esc(addr || "Start engines to view address")}</div>
      </div>
    </div>`;
  }
}

async function renderSettingsView(root) {
  const pref = getThemePref();
  const disc = state.host.discipline || {};
  const freezeVal = Array.isArray(disc.freezePaths) ? disc.freezePaths.join(", ") : "";
  const online = state.judge.online || state.memory.online;
  const bak = await apiFetch("/api/judge/v1/ops/backup/status").catch(() => ({}));
  const bakSt = bak.status || bak || {};

  root.innerHTML = `
    <div class="card form-stack">
      <div class="section-head">
        <strong>Settings &amp; Brand Theme</strong>
        <button id="st-back" class="ghost-btn sm" type="button">← Live</button>
      </div>
      <div class="list-row">
        <div><strong>Appearance</strong><div class="section-sub">Unified Espresso &amp; Honey Dark (default) or Warm Parchment Light</div></div>
        <div class="seg-control">
          <button type="button" class="seg-btn ${pref === "dark" ? "active" : ""}" data-th="dark">Espresso Dark</button>
          <button type="button" class="seg-btn ${pref === "light" ? "active" : ""}" data-th="light">Warm Parchment</button>
          <button type="button" class="seg-btn ${pref === "auto" ? "active" : ""}" data-th="auto">System</button>
        </div>
      </div>
      <div class="list-row">
        <div><strong>Offline Mode</strong><div class="section-sub">Disable external Hub 32-byte timestamping</div></div>
        <button id="st-off" class="ghost-btn sm" type="button">${state.host.offline ? "Go Online" : "Go Offline"}</button>
      </div>
      <form id="st-frz" class="list-row">
        <div><strong>Freeze Edit Scopes</strong><div class="section-sub">Lock AI file edits to comma-separated folders</div></div>
        <div class="inline-form">
          <input id="st-frz-in" class="text-input mono" type="text" value="${esc(freezeVal)}" placeholder="internal/, cmd/">
          <button class="ghost-btn sm" type="submit">Save</button>
        </div>
      </form>
      <div class="list-row">
        <div><strong>Encrypted Local Backups</strong><div class="section-sub">${bakSt.totalBackups ? `${bakSt.totalBackups} saved · ${formatAge(bakSt.lastBackupAt)}` : "None yet"}</div></div>
        <button id="st-bak" class="ghost-btn sm" type="button">Backup Now</button>
      </div>
      <div class="list-row">
        <div><strong>Runtime</strong><div class="section-sub mono">v${esc(state.host.version || "")} · ${esc(state.host.network || "main")} · ${esc(state.host.dataDir || "")}</div></div>
        <button id="st-pwr" class="ghost-btn danger-subtle sm" type="button">${online ? "Stop Nektar" : "Start Nektar"}</button>
      </div>
    </div>`;

  root.querySelector("#st-back").onclick = () => switchTab("live");
  root.querySelectorAll("[data-th]").forEach((b) => {
    b.onclick = () => { applyTheme(b.dataset.th); renderSettingsView(root); };
  });
  root.querySelector("#st-off").onclick = async () => {
    try {
      const r = await apiFetch("/api/host/mode", { method: "POST", body: { mode: "Offline", arg: state.host.offline ? "online" : "offline" } });
      showToast(r.detail);
      refreshAll();
    } catch (e) { showToast(e.message, true); }
  };
  root.querySelector("#st-frz").onsubmit = async (ev) => {
    ev.preventDefault();
    const arg = root.querySelector("#st-frz-in").value.trim();
    try {
      await apiFetch("/api/host/mode", { method: "POST", body: { mode: arg ? "Freeze" : "Guardrail", arg } });
      showToast(arg ? `Frozen to ${arg}` : "Cleared freeze");
      refreshAll();
    } catch (e) { showToast(e.message, true); }
  };
  root.querySelector("#st-bak").onclick = async () => {
    try { await apiFetch("/api/judge/v1/ops/backup/now", { method: "POST", body: {} }); showToast("Encrypted backup saved"); renderSettingsView(root); }
    catch (e) { showToast(e.message, true); }
  };
  root.querySelector("#st-pwr").onclick = async () => {
    await apiFetch(online ? "/api/host/stop-engines" : "/api/host/start-engines", { method: "POST", body: {} });
    refreshAll();
  };
}
