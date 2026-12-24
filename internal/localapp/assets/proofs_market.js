import {
  state,
  esc,
  formatSats,
  formatAge,
  renderMarkdownSafe,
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
  "Receipts prove a note or rule check was recorded at that time and never altered — not whether external claims are true in the real world.";

const proofsState = {
  space: "",
  lastReceiptBySpace: {},
  checkInput: "",
  checkResult: null,
  checking: false,
  issuing: false,
};

function friendlyActor(raw) {
  const s = String(raw || "").toLowerCase().trim().replace(/^(mcp|dock|hook|local|cli)[:/]+/, "");
  if (!s || s === "owner" || s === "cli" || s === "local") return "You";
  if (s.includes("claude")) return "Claude";
  if (s.includes("cursor")) return "Cursor";
  if (s.includes("codex")) return "Codex";
  if (s.includes("gemini")) return "Gemini";
  if (s.includes("antigravity") || s === "agy") return "Antigravity";
  if (s.includes("hermes")) return "Hermes";
  if (s.includes("openclaw") || s.includes("openbot")) return "OpenClaw";
  return raw;
}

function friendlyOp(raw) {
  const op = String(raw || "").toLowerCase();
  if (op === "write" || op === "remember") return "saved";
  if (op === "read" || op === "recall") return "read";
  if (op === "unseal" || op === "unlock") return "revealed";
  if (op === "export" || op === "share") return "shared";
  return op || "accessed";
}

function firstCleanLine(text, fallback) {
  const line = String(text || "")
    .split("\n")
    .map((l) => l.replace(/^[#>*\-\s]+/, "").trim())
    .find((l) => l.length > 0);
  return line ? line.slice(0, 120) : fallback;
}

async function copyTextSafe(txt) {
  if (navigator.clipboard && navigator.clipboard.writeText) {
    try {
      await navigator.clipboard.writeText(txt);
      return true;
    } catch {}
  }
  const ta = document.createElement("textarea");
  ta.value = txt;
  ta.style.position = "fixed";
  ta.style.opacity = "0";
  document.body.appendChild(ta);
  ta.select();
  let ok = false;
  try { ok = document.execCommand("copy"); } catch {}
  document.body.removeChild(ta);
  return ok;
}

/* ---------------- 4. PROOFS TAB (IN-APP PROOF CARD & SINGLE RECEIPT FLOW) ---------------- */
export async function renderProofsView() {
  const root = document.getElementById("view-proofs");
  if (!root) return;
  const sp = state.activeSpace || "personal";
  if (proofsState.space !== sp) {
    proofsState.space = sp;
  }
  const shard = sp.replace(/\//g, "-").toLowerCase();

  const [preview, fragsRes, transitions] = await Promise.all([
    apiFetch("/api/memory/v1/share/preview", {
      method: "POST",
      body: { space: sp, wholeSpace: true, allowDraft: true },
    }).catch(() => null),
    apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/fragments?limit=20`).catch(() => ({ fragments: [] })),
    apiFetch(`/api/judge/v1/ledger/${encodeURIComponent(shard)}/transitions`).catch(() => ({ transitions: [] })),
  ]);

  const frags = (fragsRes && fragsRes.fragments) || [];
  const visibleFrags = frags.filter((f) => f.visible && f.accessZone !== "Locked Vault");
  const lockedFragsCnt = frags.filter((f) => f.accessZone === "Locked Vault").length;
  const lawsCnt = ((state.activeLaw && state.activeLaw.activeLaw) || []).length;

  // Collect unified rule receipts (from live gate events + signed transitions).
  const ruleItems = [];
  for (const g of state.host.gate || []) {
    const blocked = String(g.decision || "").toUpperCase() === "BLOCKED";
    ruleItems.push({
      verdict: blocked ? "Blocked" : "Allowed",
      cls: blocked ? "pill-bad" : "pill-ok",
      summary: String(g.why || g.target || g.category || "Rule check"),
      receipt: String(g.receipt || g.receiptToken || ""),
      ts: Number(g.atUnix || 0),
    });
  }
  for (const tr of (transitions.transitions || []).slice(-14).reverse()) {
    const v = String(tr.verdict || "").toUpperCase();
    const label = v === "DENIED" ? "Blocked" : v === "PROVEN" ? "Allowed" : "Unproven";
    const cls = v === "DENIED" ? "pill-bad" : v === "PROVEN" ? "pill-ok" : "pill-warn";
    ruleItems.push({
      verdict: label,
      cls,
      summary: String(tr.queryAtom || "Rule check"),
      receipt: String(tr.receiptToken || ""),
      ts: Number(tr.timestamp || tr.createdAt || 0),
    });
  }

  let activeReceipt = proofsState.lastReceiptBySpace[sp] || (preview && preview.receiptToken) || "";
  if (!activeReceipt) {
    const withTok = ruleItems.find((r) => r.receipt && r.receipt.startsWith("nektarr1."));
    if (withTok) activeReceipt = withTok.receipt;
  }

  // Auto-mint a genuine nektarr1.* receipt for the space's latest visible note if none cached yet.
  if (!activeReceipt && visibleFrags.length > 0) {
    const top = visibleFrags[0];
    const claimTxt = firstCleanLine(top.previewText, `Note #${top.seq}`);
    const gr = await apiFetch("/api/memory/v1/ground", {
      method: "POST",
      body: {
        claims: [{ text: claimTxt, cites: [{ shard: sp, seq: top.seq }] }],
        allowUnanchoredDraft: true,
      },
    }).catch(() => null);
    if (gr && gr.receiptToken && String(gr.receiptToken).startsWith("nektarr1.")) {
      activeReceipt = gr.receiptToken;
      proofsState.lastReceiptBySpace[sp] = activeReceipt;
    }
  }

  const cardBodyMD = preview && preview.sanitizedMarkdown && preview.sanitizedMarkdown.trim()
    ? preview.sanitizedMarkdown
    : visibleFrags.map((f) => `- **#${f.seq}**: ${firstCleanLine(f.previewText, `Note #${f.seq}`)}`).join("\n");

  const keptBullets = [];
  const lockedKept = Math.max(Number(preview?.lockedBlocksKept || 0), lockedFragsCnt);
  const secretsScrubbed = Number(preview?.secretsScrubbed || 0);
  const privKept = Number(preview?.privateNotesKept || 0);
  keptBullets.push(`${lockedKept} Locked Vault [!LOCK] secret(s) kept strictly on your machine`);
  if (secretsScrubbed > 0) keptBullets.push(`${secretsScrubbed} inline API key(s) automatically scrubbed`);
  if (privKept > 0) keptBullets.push(`${privKept} private workspace note(s) excluded from sharing`);
  keptBullets.push(`${lawsCnt} active hard rule(s) enforced outside the AI`);

  const ruleRowsHTML = ruleItems.slice(0, 12).map((it) => `
    <div class="list-row">
      <div style="min-width:0;flex:1">
        <div style="display:flex;align-items:center;gap:7px;flex-wrap:wrap">
          <span class="pill ${it.cls}">${esc(it.verdict)}</span>
          <span class="mono" style="font-size:12.5px;overflow-wrap:anywhere">${esc(it.summary)}</span>
        </div>
        ${it.receipt ? `<div class="section-sub mono" style="margin-top:3px">${esc(it.receipt.slice(0, 32))}…</div>` : ""}
      </div>
      <div style="display:flex;align-items:center;gap:6px;flex-shrink:0">
        ${it.ts ? `<span class="section-sub">${formatAge(it.ts)}</span>` : ""}
        ${it.receipt ? `<button type="button" class="ghost-btn sm" data-check-rcpt="${esc(it.receipt)}">Check</button>` : ""}
        ${it.receipt ? `<button type="button" class="ghost-btn sm" data-copy-rcpt="${esc(it.receipt)}">Copy</button>` : ""}
      </div>
    </div>`).join("");

  const cleanAccess = (state.accessLog || []).filter((a) => {
    const cl = String(a.client || "").toLowerCase();
    const sh = String(a.shard || "");
    if (cl === "http" && (sh === "*" || !a.seq)) return false;
    return true;
  });
  const accessHTML = cleanAccess.slice(0, 14).map((a) =>
    `<div class="list-row">
      <span><strong>${esc(friendlyActor(a.client))}</strong> ${esc(friendlyOp(a.op))} <code class="mono">${esc(a.shard)}${a.seq ? `#${a.seq}` : ""}</code></span>
      <span class="section-sub">${formatAge(a.ts)}</span>
    </div>`
  ).join("");

  const cr = proofsState.checkResult;
  const checkOutHTML = cr
    ? `<div class="banner ${cr.ok ? "banner-ok" : "banner-err"}" style="align-items:flex-start;flex-direction:column;gap:8px">
        <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap">
          <span class="pill ${cr.ok ? "pill-ok" : "pill-bad"}">${cr.ok ? "Valid Receipt" : "Invalid or Altered"}</span>
          <span>${cr.ok ? "Signature and record hash verified offline on your machine." : "This receipt could not be verified."}</span>
        </div>
        ${cr.detail ? `<details class="tech-details" style="width:100%"><summary>Verification details</summary><pre style="margin:6px 0 0;white-space:pre-wrap;font-size:12px">${esc(cr.detail)}</pre></details>` : ""}
      </div>`
    : `<div class="section-sub">${esc(preview?.truthNote || HONESTY_NOTICE)}</div>`;

  root.innerHTML = `
    <!-- 1. IN-APP PROOF CARD -->
    <section class="stage">
      <div class="stage-head">
        <div>
          <strong>Proof Card · ${esc(sp)}</strong>
          <span class="section-sub"> · Live in-app summary of what's proven vs. kept private</span>
        </div>
        <div style="display:flex;gap:8px;flex-wrap:wrap">
          <button id="pf-copy-receipt" class="primary-btn sm" type="button">${proofsState.issuing ? "Signing…" : "Copy Receipt"}</button>
          <button id="pf-copy-pr" class="ghost-btn sm" type="button">Copy for GitHub PR</button>
        </div>
      </div>
      <div class="proof-card-body">
        <div class="mid-grid">
          <div class="proof-pane proof-pane-shared">
            <div class="section-title" style="color:var(--ok);margin-bottom:8px">Proven in ${esc(sp)} (${visibleFrags.length} note${visibleFrags.length === 1 ? "" : "s"})</div>
            ${cardBodyMD
              ? `<div class="md-body">${renderMarkdownSafe(cardBodyMD)}</div>`
              : `<div class="empty-quiet">No notes saved in <code>${esc(sp)}</code> yet. Save a note in Memory to generate a signed receipt.</div>`}
          </div>
          <div class="proof-pane proof-pane-private">
            <div class="section-title" style="color:var(--vault);margin-bottom:8px">Kept Private on Your Machine</div>
            <ul class="proof-private-list">
              ${keptBullets.map((b) => `<li>${esc(b)}</li>`).join("")}
            </ul>
          </div>
        </div>

        <div class="proof-receipt-bar">
          <div style="min-width:0;flex:1">
            <span class="section-title" style="margin-right:8px">Receipt</span>
            ${activeReceipt
              ? `<code class="mono" style="font-size:12.5px;color:var(--amber-hi);overflow-wrap:anywhere">${esc(activeReceipt)}</code>`
              : `<span class="section-sub">Save a note or run a rule check to mint your first <code>nektarr1.…</code> receipt.</span>`}
          </div>
          ${activeReceipt ? `<div style="display:flex;gap:6px;flex-shrink:0">
            <button type="button" class="ghost-btn sm" data-check-rcpt="${esc(activeReceipt)}">Check</button>
            <button type="button" class="ghost-btn sm" data-copy-rcpt="${esc(activeReceipt)}">Copy</button>
          </div>` : ""}
        </div>
      </div>
    </section>

    <!-- 2. SINGLE RECEIPT CHECKER -->
    <section class="card">
      <div class="section-head">
        <div>
          <h2 class="section-title">Check a Receipt</h2>
          <div class="section-sub" style="margin-top:2px">Paste any <code>nektarr1.…</code> receipt to verify offline that it hasn't been tampered with</div>
        </div>
      </div>
      <form id="pf-token-form" class="inline-form" style="margin-bottom:10px">
        <input id="pf-token-in" class="text-input mono" type="text" value="${esc(proofsState.checkInput)}" placeholder="Paste a nektarr1.… receipt…">
        <button class="primary-btn sm" type="submit">${proofsState.checking ? "Checking…" : "Check Receipt"}</button>
      </form>
      <div id="pf-verify-out">${checkOutHTML}</div>
    </section>

    <!-- 3. RECENT RECEIPTS & ACTIVITY -->
    <div class="mid-grid">
      <section class="card">
        <div class="section-head"><h2 class="section-title">Recent Rule Receipts (${ruleItems.length})</h2></div>
        <div class="stack-list">${ruleRowsHTML || `<div class="empty-quiet">No rule checks in <code>${esc(sp)}</code> yet. Test a command in <strong>Active Law</strong> to get a signed receipt.</div>`}</div>
      </section>
      <section class="card">
        <div class="section-head"><h2 class="section-title">Recent Memory Activity</h2></div>
        <div class="stack-list">${accessHTML || `<div class="empty-quiet">No recent note saves or reads yet.</div>`}</div>
      </section>
    </div>`;

  const runCheck = async (tok) => {
    const val = String(tok || "").trim();
    if (!val) return;
    proofsState.checkInput = val;
    proofsState.checking = true;
    renderProofsView();
    try {
      const r = await apiFetch("/api/host/verify", { method: "POST", body: { input: val } });
      proofsState.checkResult = { ok: Boolean(r.ok), detail: r.detail || "" };
    } catch (e) {
      proofsState.checkResult = { ok: false, detail: e.message };
    } finally {
      proofsState.checking = false;
      renderProofsView();
    }
  };

  root.querySelector("#pf-copy-receipt").onclick = async () => {
    if (activeReceipt) {
      await copyTextSafe(activeReceipt);
      showToast("Copied signed receipt to clipboard");
      return;
    }
    if (!visibleFrags.length) {
      showToast(`Save a note in ${sp} first to mint a receipt`, true);
      return;
    }
    proofsState.issuing = true;
    renderProofsView();
    try {
      const top = visibleFrags[0];
      const claimTxt = firstCleanLine(top.previewText, `Note #${top.seq}`);
      const gr = await apiFetch("/api/memory/v1/ground", {
        method: "POST",
        body: {
          claims: [{ text: claimTxt, cites: [{ shard: sp, seq: top.seq }] }],
          allowUnanchoredDraft: true,
        },
      });
      if (!gr || !gr.receiptToken) throw new Error("Could not sign receipt for this note");
      proofsState.lastReceiptBySpace[sp] = gr.receiptToken;
      await copyTextSafe(gr.receiptToken);
      showToast("Copied signed receipt to clipboard");
    } catch (e) {
      showToast(e.message, true);
    } finally {
      proofsState.issuing = false;
      renderProofsView();
    }
  };

  root.querySelector("#pf-copy-pr").onclick = async () => {
    try {
      const r = await apiFetch("/api/host/proof", { method: "POST", body: { copyPr: true, space: sp } });
      showToast(r.detail || "Copied GitHub PR proof to clipboard");
    } catch (e) {
      showToast(e.message, true);
    }
  };

  root.querySelectorAll("[data-check-rcpt]").forEach((b) => {
    b.onclick = () => runCheck(b.dataset.checkRcpt);
  });
  root.querySelectorAll("[data-copy-rcpt]").forEach((b) => {
    b.onclick = async () => {
      await copyTextSafe(b.dataset.copyRcpt);
      showToast("Copied receipt to clipboard");
    };
  });

  root.querySelector("#pf-token-form").onsubmit = (ev) => {
    ev.preventDefault();
    runCheck(root.querySelector("#pf-token-in").value);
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
