import {
  state,
  esc,
  apiFetch,
  showToast,
  switchTab,
  openPromoteToLawModal,
  refreshAll,
} from "./app.js";

const lawState = {
  lastInput: "git push --force origin main",
  lastResult: null,
  testing: false,
  animSeq: 0,
};

export async function renderLawView(opts = {}) {
  const root = document.getElementById("view-law");
  if (!root) return;
  const sp = state.activeSpace || "personal";

  const [packsRes, skipRes, whRes] = await Promise.all([
    apiFetch("/api/judge/v1/ilang/packs").catch(() => ({ packs: [] })),
    apiFetch(`/api/host/skip-patterns?space=${encodeURIComponent(sp)}`).catch(() => ({ rules: [] })),
    apiFetch("/api/host/defense-webhook").catch(() => ({ enabled: false, url: "", hmacConfigured: false })),
  ]);

  const laws = (state.activeLaw && state.activeLaw.activeLaw) || [];
  const auth = (state.activeLaw && state.activeLaw.authority) || [];
  const packs = packsRes.packs || [];
  const skips = skipRes.rules || [];

  const res = lawState.lastResult;
  const isBlocked = res && String(res.verdict).toUpperCase() !== "ALLOWED" && String(res.verdict).toUpperCase() !== "PROVEN";
  const flowCls = !res ? "flow" : isBlocked ? "flow flow-blocked" : "flow flow-ok";
  const verdictText = !res ? "READY" : isBlocked ? "DENIED" : "PROVEN";

  root.innerHTML = `
    <!-- Startpage .flow Animated Gate Stage -->
    <section class="stage">
      <div class="stage-head">
        <div>
          <strong>Live Pre-Tool Gate Simulator (<code>nektar gate</code>)</strong>
          <span class="section-sub"> · Runs outside the LLM in &lt;15 ms</span>
        </div>
        <div style="display:flex;gap:5px;flex-wrap:wrap">
          <button type="button" class="ghost-btn sm" data-preset-cmd="git status">git status</button>
          <button type="button" class="ghost-btn sm" data-preset-cmd="git push --force origin main">git push --force</button>
          <button type="button" class="ghost-btn sm" data-preset-cmd="rm -rf /">rm -rf /</button>
        </div>
      </div>
      <div class="flow-stage-body">
        <form id="law-test-form" class="inline-form">
          <input id="law-test-in" class="text-input mono" type="text" value="${esc(lawState.lastInput)}" placeholder="Type any shell command or file target to test against Active Law…">
          <button class="primary-btn sm" type="submit">${lawState.testing ? "Testing…" : "Fire Gate Check"}</button>
        </form>

        <div class="${flowCls}" data-anim="${lawState.animSeq}">
          <div class="flow-node">
            <span class="flow-name">AI Agent Tool Call</span>
            <span class="flow-line mono">${esc(lawState.lastInput || "(enter command above)")}</span>
          </div>
          <div class="flow-edge">
            <span class="edge-label">PreToolUse</span>
            <div class="edge-line"><span class="edge-dot"></span></div>
          </div>
          <div class="flow-hub">
            <div class="hub-ring"><img src="/logo.svg" alt="nektar"></div>
            <span class="hub-label">Active Law</span>
            <span class="hub-sub mono">${res ? `${res.elapsedMs || 1} ms` : "mangle-go"}</span>
          </div>
          <div class="flow-edge edge-out">
            <span class="edge-label">${esc(verdictText)}</span>
            <div class="edge-line"><span class="edge-dot"></span><span class="edge-x">✕</span></div>
          </div>
          <div class="flow-node ${!res ? "" : isBlocked ? "tone-bad" : "tone-ok"}">
            <span class="flow-name">${!res ? "Awaiting Check" : isBlocked ? "Blocked Before Execution" : "Permitted to Run"}</span>
            <span class="flow-line">${esc(res ? (res.reason || res.verdict) : "Click Fire Gate Check to watch formal adjudication.")}</span>
            ${res && res.receipt ? `<span class="section-sub mono">Receipt: ${esc(res.receipt.slice(0, 22))}…</span>` : ""}
          </div>
        </div>
      </div>
    </section>

    <div class="mid-grid">
      <!-- Fragment-Backed Active Law Gates -->
      <section class="card">
        <div class="section-head">
          <h2 class="section-title">Fragment-Backed Active Law (${laws.length})</h2>
          <button id="law-prom-frag-btn" class="primary-btn sm" type="button">+ From Fragment #seq</button>
        </div>
        <div class="stack-list">${
          laws.length
            ? laws.map((g) => `<div class="list-row">
                <div style="min-width:0;flex:1">
                  <div>
                    <button type="button" class="pill pill-amber mono" style="cursor:pointer" data-open-frag="${g.seq}">${esc(g.space)}#${g.seq}</button>
                    <span class="pill pill-ok mono">${esc(g.templateKind || "mangle")}</span>
                    <strong class="mono">${esc(g.targetPattern || "")}</strong>
                  </div>
                  <div class="section-sub mono" style="overflow:hidden;text-overflow:ellipsis">${esc(g.ruleText || "")}</div>
                </div>
              </div>`).join("")
            : `<div class="empty-quiet">No fragments promoted to Active Law in <code>${esc(sp)}</code> yet. Promote any fragment in Brain or click <strong>+ From Fragment #seq</strong>.</div>`
        }</div>

        <div class="section-head" style="margin-top:14px">
          <h2 class="section-title">Legislative Authority Fragments §9 (${auth.length})</h2>
        </div>
        <div class="stack-list">${
          auth.length
            ? auth.map((a) => `<div class="list-row">
                <span class="mono"><strong style="color:var(--amber)">${esc(a.space)}#${a.seq}</strong> · HDP ${esc((a.hdp || "").slice(0, 14))}…</span>
                <button type="button" class="ghost-btn sm" data-open-frag="${a.seq}">Inspect →</button>
              </div>`).join("")
            : `<div class="empty-quiet">Pin any architectural spec fragment in Brain as Legislative Authority (§9) to block agent contradictions.</div>`
        }</div>
      </section>

      <!-- 1-Click Safety Packs & Owner-Only Domain Skip Hashes -->
      <section class="card">
        <div class="section-head">
          <h2 class="section-title">1-Click Safety Packs (All Agents)</h2>
        </div>
        <div class="stack-list">${
          packs.length
            ? packs.map((p) => `<div class="list-row">
                <div style="flex:1">
                  <div><strong>${esc(p.label || p.id)}</strong> ${p.installed ? `<span class="pill pill-ok">ARMED</span>` : ""}</div>
                  <div class="section-sub">${esc(p.summary || "")}</div>
                </div>
                <button type="button" class="ghost-btn sm" data-arm-pack="${esc(p.id)}">${p.installed ? "Re-sync" : "Arm"}</button>
              </div>`).join("")
            : `<div class="empty-quiet">Start Nektar engines to manage safety packs.</div>`
        }</div>

        <div class="section-head" style="margin-top:14px">
          <h2 class="section-title">Owner-Only Domain Skip Hashes (Zero Globs)</h2>
        </div>
        <form id="skip-add-form" class="form-stack" style="margin-bottom:8px">
          <div class="inline-form">
            <input id="sk-dom" class="text-input mono" style="width:110px" type="text" value="default" placeholder="domain">
            <select id="sk-kind" class="select-input" style="width:138px">
              <option value="value_sha256">SHA-256 of value</option>
              <option value="literal_prefix">Safe prefix (&ge;8c)</option>
            </select>
            <input id="sk-val" class="text-input mono" style="flex:1" type="text" placeholder="Benign fixture token (hashed)…" required>
            <button class="ghost-btn sm" type="submit">Add</button>
          </div>
        </form>
        <div class="stack-list">${
          skips.map((r) => `<div class="list-row">
            <span class="mono" style="font-size:12px">[${esc(r.domain)}] ${esc(r.matchKind)}: ${esc(String(r.matchValue || "").slice(0, 18))}…</span>
            <button type="button" class="ghost-btn danger-subtle sm" data-del-skip="${esc(r.matchValue)}" data-del-dom="${esc(r.domain)}" data-del-kind="${esc(r.matchKind)}">×</button>
          </div>`).join("") || `<div class="empty-quiet">No Secret Door skip hashes in <code>${esc(sp)}</code> (never writable by AI agents over MCP).</div>`
        }</div>

        <div class="section-head" style="margin-top:14px">
          <h2 class="section-title">24/7 Memory Defense Webhook (Opt-In HMAC)</h2>
        </div>
        <form id="wh-form" class="inline-form">
          <input id="wh-url" class="text-input mono" type="text" value="${esc(whRes.url || "")}" placeholder="https://hooks.example.com/nektar-defense">
          <input id="wh-sec" class="text-input mono" style="width:130px" type="password" placeholder="${whRes.hmacConfigured ? "HMAC set" : "HMAC secret"}">
          <button class="ghost-btn sm" type="submit">${whRes.enabled ? "Update" : "Enable"}</button>
        </form>
      </section>
    </div>`;

  if (opts.focusTest) root.querySelector("#law-test-in").focus();

  const runGateTest = async (cmdStr) => {
    lawState.lastInput = cmdStr;
    lawState.testing = true;
    renderLawView();
    try {
      const r = await apiFetch("/api/host/test-rule", { method: "POST", body: { space: sp, input: cmdStr } });
      lawState.lastResult = r.result || {};
      lawState.animSeq++;
    } catch (e) {
      showToast(e.message, true);
    } finally {
      lawState.testing = false;
      renderLawView();
    }
  };

  root.querySelector("#law-test-form").onsubmit = (ev) => {
    ev.preventDefault();
    const val = root.querySelector("#law-test-in").value.trim();
    if (val) runGateTest(val);
  };
  root.querySelectorAll("[data-preset-cmd]").forEach((b) => {
    b.onclick = () => runGateTest(b.dataset.presetCmd);
  });
  root.querySelector("#law-prom-frag-btn").onclick = async () => {
    const vr = await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/fragments?limit=1`).catch(() => null);
    const topSeq = vr?.fragments?.[0]?.seq || 1;
    openPromoteToLawModal(sp, topSeq, vr?.fragments?.[0]?.previewText || "");
  };
  root.querySelectorAll("[data-open-frag]").forEach((b) => {
    b.onclick = () => switchTab("brain", { selectSeq: Number(b.dataset.openFrag) });
  });
  root.querySelectorAll("[data-arm-pack]").forEach((b) => {
    b.onclick = async () => {
      try {
        showToast(`Arming ${b.dataset.armPack}…`);
        const r = await apiFetch("/api/host/pack", { method: "POST", body: { packId: b.dataset.armPack } });
        showToast(r.detail || "Armed safety pack");
        await refreshAll();
        renderLawView();
      } catch (e) { showToast(e.message, true); }
    };
  });
  root.querySelector("#skip-add-form").onsubmit = async (ev) => {
    ev.preventDefault();
    try {
      await apiFetch(`/api/host/skip-patterns?space=${encodeURIComponent(sp)}`, {
        method: "POST",
        body: {
          domain: root.querySelector("#sk-dom").value.trim() || "default",
          matchKind: root.querySelector("#sk-kind").value,
          value: root.querySelector("#sk-val").value.trim(),
        },
      });
      showToast("Added domain skip hash");
      renderLawView();
    } catch (e) { showToast(e.message, true); }
  };
  root.querySelectorAll("[data-del-skip]").forEach((b) => {
    b.onclick = async () => {
      try {
        await apiFetch(`/api/host/skip-patterns?space=${encodeURIComponent(sp)}`, {
          method: "DELETE",
          body: { domain: b.dataset.delDom, matchKind: b.dataset.delKind, matchValue: b.dataset.delSkip },
        });
        renderLawView();
      } catch (e) { showToast(e.message, true); }
    };
  });
  root.querySelector("#wh-form").onsubmit = async (ev) => {
    ev.preventDefault();
    const url = root.querySelector("#wh-url").value.trim();
    const hmacSecret = root.querySelector("#wh-sec").value.trim();
    try {
      await apiFetch("/api/host/defense-webhook", {
        method: "POST",
        body: { enabled: Boolean(url), url, hmacSecret },
      });
      showToast(url ? "Defense webhook enabled" : "Defense webhook disabled");
      renderLawView();
    } catch (e) { showToast(e.message, true); }
  };
}
