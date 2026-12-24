import {
  state,
  esc,
  apiFetch,
  showToast,
  switchTab,
  openPromoteToLawModal,
  openModal,
  closeModal,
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

  const [packsRes, skipRes, whRes, gwRes] = await Promise.all([
    apiFetch("/api/judge/v1/ilang/packs").catch(() => ({ packs: [] })),
    apiFetch(`/api/host/skip-patterns?space=${encodeURIComponent(sp)}`).catch(() => ({ rules: [] })),
    apiFetch("/api/host/defense-webhook").catch(() => ({ enabled: false, url: "", hmacConfigured: false })),
    apiFetch(`/api/host/glass-wall?space=${encodeURIComponent(sp)}`).catch(() => ({ agents: [], rules: [], learned: [] })),
  ]);

  const laws = (state.activeLaw && state.activeLaw.activeLaw) || [];
  const auth = (state.activeLaw && state.activeLaw.authority) || [];
  const packs = packsRes.packs || [];
  const skips = skipRes.rules || [];
  const gwAgents = gwRes.agents || [];
  const gwRules = gwRes.rules || [];
  const gwLearned = gwRes.learned || [];

const PLAIN_PACK_COPY = {
  soul_baseline: {
    title: "Core Safety",
    desc: "Blocks rm -rf, force-push, .env edits, and reading SSH or credential files.",
  },
  overnight_autopilot: {
    title: "Autopilot Guard",
    desc: "Blocks sudo, curl | sh, and config edits during unattended or scheduled runs.",
  },
  web_chat_shield: {
    title: "Web & Chat Shield",
    desc: "Stops sneaky instructions from webpages and chats from touching secrets or core notes.",
  },
  wallet_spend_guard: {
    title: "Spend Guard",
    desc: "Protects wallet files and recovery seeds, and enforces spending caps.",
  },
  community_md_pool: {
    title: "Shared Pack Safety",
    desc: "Blocks poisoned prompts and hidden secrets in shared or imported notes.",
  },
};

function plainPackInfo(p) {
  const mapped = PLAIN_PACK_COPY[String(p.id || "")];
  return {
    title: mapped ? mapped.title : (p.label || p.id),
    desc: mapped ? mapped.desc : (p.summary || ""),
  };
}

  const res = lawState.lastResult;
  const isBlocked = res && String(res.verdict).toUpperCase() !== "ALLOWED" && String(res.verdict).toUpperCase() !== "PROVEN";
  const flowCls = !res ? "flow" : isBlocked ? "flow flow-blocked" : "flow flow-ok";
  const verdictText = !res ? "READY" : isBlocked ? "BLOCKED" : "ALLOWED";

  root.innerHTML = `
    <!-- Live Command Test Stage -->
    <section class="stage">
      <div class="stage-head">
        <div>
          <strong>Test a Command</strong>
          <span class="section-sub"> · Checks whether your rules block or allow it before the AI runs it</span>
        </div>
        <div style="display:flex;gap:6px;flex-wrap:wrap">
          <button type="button" class="ghost-btn sm" data-preset-cmd="git status">git status</button>
          <button type="button" class="ghost-btn sm" data-preset-cmd="git push --force origin main">git push --force</button>
          <button type="button" class="ghost-btn sm" data-preset-cmd="rm -rf /">rm -rf /</button>
        </div>
      </div>
      <div class="flow-stage-body">
        <form id="law-test-form" class="inline-form">
          <input id="law-test-in" class="text-input mono" type="text" value="${esc(lawState.lastInput)}" placeholder="Type any command to test (e.g. git push --force)…">
          <button class="primary-btn sm" type="submit">${lawState.testing ? "Testing…" : "Test Command"}</button>
        </form>

        <div class="${flowCls}" data-anim="${lawState.animSeq}">
          <div class="flow-node">
            <span class="flow-name">AI tries to run</span>
            <span class="flow-line mono">${esc(lawState.lastInput || "(type a command above)")}</span>
          </div>
          <div class="flow-edge">
            <span class="edge-label">checked</span>
            <div class="edge-line"><span class="edge-dot"></span></div>
          </div>
          <div class="flow-hub">
            <div class="flow-wall">
              <img class="flow-wall-logo" src="/logo.svg" alt="nektar">
              <span class="flow-wall-tag">GLASS WALL</span>
              <span class="hub-label">Active Law</span>
              <span class="hub-sub mono">${res ? `${res.elapsedMs || 1} ms` : `${laws.length} rule(s)`}</span>
            </div>
          </div>
          <div class="flow-edge edge-out">
            <span class="edge-label">${esc(verdictText)}</span>
            <div class="edge-line"><span class="edge-dot"></span><span class="edge-x">✕</span></div>
          </div>
          <div class="flow-node ${!res ? "" : isBlocked ? "tone-bad" : "tone-ok"}">
            <span class="flow-name">${!res ? "Waiting" : isBlocked ? "Blocked before running" : "Allowed to run"}</span>
            <span class="flow-line">${esc(res ? (res.reason || res.verdict) : "Click Test Command to see if it's blocked or allowed.")}</span>
            ${res && res.receipt ? `<span class="section-sub mono">Receipt: ${esc(res.receipt.slice(0, 22))}…</span>` : ""}
          </div>
        </div>
      </div>
    </section>

    <div class="mid-grid">
      <!-- Your Custom Rules & Boss Notes -->
      <section class="card">
        <div class="section-head">
          <h2 class="section-title">Your Rules (${laws.length})</h2>
          <div style="display:flex;gap:6px;flex-wrap:wrap">
            <button id="law-new-rule-btn" class="primary-btn sm" type="button">+ Add Rule</button>
            <button id="law-prom-frag-btn" class="ghost-btn sm" type="button">From Note…</button>
          </div>
        </div>
        <div class="stack-list">${
          laws.length
            ? laws.map((g) => `<div class="list-row">
                <div style="min-width:0;flex:1">
                  <div style="display:flex;align-items:center;gap:6px;flex-wrap:wrap">
                    <button type="button" class="pill pill-amber mono" style="cursor:pointer" data-open-frag="${g.seq}">#${g.seq}</button>
                    <strong class="mono">${esc(g.targetPattern || g.templateKind || "rule")}</strong>
                  </div>
                  <div class="section-sub" style="margin-top:2px">Hard-blocked outside the AI from ${esc(g.space)}#${g.seq}</div>
                </div>
              </div>`).join("")
            : `<div class="empty-quiet">No custom rules in <code>${esc(sp)}</code> yet. Click <strong>+ Add Rule</strong>, or open any note in Memory and click <strong>Make Hard Rule…</strong>.</div>`
        }</div>

        <div class="section-head" style="margin-top:20px">
          <h2 class="section-title">Boss Notes (${auth.length})</h2>
        </div>
        <div class="stack-list">${
          auth.length
            ? auth.map((a) => `<div class="list-row">
                <span class="mono"><strong style="color:var(--amber)">${esc(a.space)}#${a.seq}</strong></span>
                <button type="button" class="ghost-btn sm" data-open-frag="${a.seq}">Open →</button>
              </div>`).join("")
            : `<div class="empty-quiet">Pin an important note in Memory so AIs can't overwrite, delete, or argue with it.</div>`
        }</div>
      </section>

      <!-- Ready-Made Safety Packs -->
      <section class="card">
        <div class="section-head">
          <h2 class="section-title">Ready-Made Protection</h2>
        </div>
        <div class="stack-list">${
          packs.length
            ? packs.map((p) => {
                const info = plainPackInfo(p);
                return `<div class="list-row">
                  <div style="flex:1;min-width:0">
                    <div style="display:flex;align-items:center;gap:6px;flex-wrap:wrap">
                      <strong>${esc(info.title)}</strong>
                      ${p.installed ? `<span class="pill pill-ok">ON</span>` : ""}
                    </div>
                    <div class="section-sub" style="margin-top:2px">${esc(info.desc)}</div>
                  </div>
                  <button type="button" class="ghost-btn sm" data-arm-pack="${esc(p.id)}">${p.installed ? "Update" : "Turn on"}</button>
                </div>`;
              }).join("")
            : `<div class="empty-quiet">Start Nektar to turn on ready-made protection.</div>`
        }</div>
      </section>
    </div>

    <details class="card adv-card">
      <summary>
        <span>Advanced settings · Per-agent modes, test-token skips &amp; alerts</span>
        <span class="section-sub">${gwAgents.length} agent(s) · ${gwRules.length} allow rule(s) · ${skips.length} skip(s)</span>
      </summary>
      <div class="adv-card-body">
        <div>
          <div class="section-head">
            <h2 class="section-title">Per-Agent Protection Modes</h2>
            <span class="section-sub">Guardrail blocks known bans · Strict blocks anything not allowed</span>
          </div>
          ${gwRes.corrupt ? `<div class="banner banner-err" style="margin-bottom:10px"><span><strong>Config invalid:</strong> defaulting safely to Strict until repaired.</span></div>` : ""}
          <div class="stack-list">${
            gwAgents.map((a) => {
              const learnedCnt = gwLearned.filter((e) => e.agent === a.agent).length;
              const isStrict = a.effectiveMode === "strict";
              return `<div class="list-row">
                <div style="flex:1;min-width:0">
                  <div><strong class="mono">${esc(a.agent)}</strong> <span class="pill">${esc(a.zone)}</span></div>
                  <div class="section-sub">Default: ${esc(a.defaultMode)} · Active: <strong>${esc(a.effectiveMode)}</strong></div>
                </div>
                <div style="display:flex;gap:6px;align-items:center;flex-wrap:wrap">
                  <button type="button" class="${!isStrict ? "primary-btn" : "ghost-btn"} sm" data-gw-mode="guardrail" data-gw-agent="${esc(a.agent)}">Guardrail</button>
                  <button type="button" class="${isStrict ? "primary-btn" : "ghost-btn"} sm" data-gw-mode="strict" data-gw-agent="${esc(a.agent)}">Strict</button>
                  <button type="button" class="ghost-btn sm" data-gw-learn="${a.learn ? "0" : "1"}" data-gw-agent="${esc(a.agent)}">Learn: ${a.learn ? "On" : "Off"}</button>
                  ${learnedCnt ? `<button type="button" class="ghost-btn sm" data-gw-suggest="${esc(a.agent)}">Suggest Allowlist (${learnedCnt})</button>` : ""}
                </div>
              </div>`;
            }).join("")
          }
            <div class="list-row">
              <div style="flex:1">
                <div><strong>Critical assets</strong> <span class="pill pill-amber">Always Strict</span></div>
                <div class="section-sub">Locked Vault secrets, wallet spends over cap, Boss Notes, and external exports</div>
              </div>
            </div>
          </div>
          <div class="section-head" style="margin-top:14px">
            <h3 class="section-title">Allowed Command Rules (${gwRules.length})</h3>
          </div>
          <div class="stack-list">${
            gwRules.length
              ? gwRules.map((r) => `<div class="list-row">
                  <div style="flex:1;min-width:0">
                    <span class="mono"><strong>${esc(r.agent)}</strong> · ${esc(r.toolClass)}: <code>${esc(r.prefix)}</code></span>
                    <span class="pill ${r.revoked ? "" : "pill-ok"}">${r.revoked ? "REVOKED" : "ACTIVE"}</span>
                  </div>
                  ${r.revoked ? "" : `<button type="button" class="ghost-btn danger-subtle sm" data-gw-revoke="${esc(r.ruleId)}" data-gw-shard="${esc(r.shard)}">Revoke</button>`}
                </div>`).join("")
              : `<div class="empty-quiet">No custom allowed-command rules yet.</div>`
          }</div>
        </div>

        <div>
          <div class="section-head">
            <h2 class="section-title">Ignore Fake Test Tokens (Owner Only)</h2>
          </div>
          <form id="skip-add-form" class="inline-form" style="margin-bottom:8px">
            <input id="sk-dom" class="text-input mono" style="width:110px" type="text" value="default" placeholder="topic">
            <select id="sk-kind" class="select-input" style="width:146px">
              <option value="value_sha256">Hash exact value</option>
              <option value="literal_prefix">Safe prefix (8+)</option>
            </select>
            <input id="sk-val" class="text-input mono" style="flex:1" type="text" placeholder="Fake test token to ignore (stored hashed)…" required>
            <button class="ghost-btn sm" type="submit">Add</button>
          </form>
          <div class="stack-list">${
            skips.map((r) => `<div class="list-row">
              <span class="mono" style="font-size:12px">[${esc(r.domain)}] ${esc(r.matchKind)}: ${esc(String(r.matchValue || "").slice(0, 18))}…</span>
              <button type="button" class="ghost-btn danger-subtle sm" data-del-skip="${esc(r.matchValue)}" data-del-dom="${esc(r.domain)}" data-del-kind="${esc(r.matchKind)}">×</button>
            </div>`).join("") || `<div class="empty-quiet">No ignored test tokens in <code>${esc(sp)}</code>.</div>`
          }</div>
        </div>

        <div>
          <div class="section-head">
            <h2 class="section-title">Block Alert Webhook (Optional)</h2>
          </div>
          <form id="wh-form" class="inline-form">
            <input id="wh-url" class="text-input mono" type="text" value="${esc(whRes.url || "")}" placeholder="https://hooks.example.com/nektar-alerts">
            <input id="wh-sec" class="text-input mono" style="width:140px" type="password" placeholder="${whRes.hmacConfigured ? "Secret saved" : "Signing secret"}">
            <button class="ghost-btn sm" type="submit">${whRes.enabled ? "Update" : "Enable"}</button>
          </form>
        </div>
      </div>
    </details>`;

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
  root.querySelector("#law-new-rule-btn").onclick = () => openNewRuleModal(sp);
  root.querySelector("#law-prom-frag-btn").onclick = async () => {
    const vr = await apiFetch(`/api/memory/v1/spaces/${encodeURIComponent(sp)}/fragments?limit=1`).catch(() => null);
    const topSeq = vr?.fragments?.[0]?.seq || 1;
    openPromoteToLawModal(sp, topSeq, vr?.fragments?.[0]?.previewText || "");
  };
  root.querySelectorAll("[data-open-frag]").forEach((b) => {
    b.onclick = () => switchTab("memory", { selectSeq: Number(b.dataset.openFrag) });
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
  root.querySelectorAll("[data-gw-mode]").forEach((b) => {
    b.onclick = async () => {
      try {
        await apiFetch("/api/host/glass-wall/mode", { method: "POST", body: { agent: b.dataset.fwAgent, mode: b.dataset.fwMode } });
        showToast(`${b.dataset.fwAgent} set to ${b.dataset.fwMode} (live)`);
        renderLawView();
      } catch (e) { showToast(e.message, true); }
    };
  });
  root.querySelectorAll("[data-gw-learn]").forEach((b) => {
    b.onclick = async () => {
      try {
        const enabled = b.dataset.fwLearn === "1";
        await apiFetch("/api/host/glass-wall/learn", { method: "POST", body: { agent: b.dataset.fwAgent, enabled } });
        showToast(`Learn mode ${enabled ? "on" : "off"} for ${b.dataset.fwAgent}`);
        renderLawView();
      } catch (e) { showToast(e.message, true); }
    };
  });
  root.querySelectorAll("[data-gw-revoke]").forEach((b) => {
    b.onclick = async () => {
      try {
        await apiFetch("/api/host/glass-wall/remove", { method: "POST", body: { ruleId: b.dataset.fwRevoke, space: b.dataset.fwShard, allProjects: b.dataset.fwShard === "safety" } });
        showToast(`Committed append-only revocation for ${b.dataset.fwRevoke}`);
        renderLawView();
      } catch (e) { showToast(e.message, true); }
    };
  });
  root.querySelectorAll("[data-gw-suggest]").forEach((b) => {
    b.onclick = () => {
      const ag = b.dataset.fwSuggest;
      const items = gwLearned.filter((e) => e.agent === ag);
      openModal(`Suggest Strict Allowlist · ${ag}`, `
        <p class="section-sub" style="margin-bottom:8px">Selected prefixes compile straight into <strong>:18420's Law Book</strong>, then <code>${esc(ag)}</code> flips to <strong>Strict</strong>.</p>
        <div class="stack-list">${items.map((e, i) => `
          <label class="list-row" style="cursor:pointer">
            <input type="checkbox" checked data-sug-idx="${i}">
            <span class="mono" style="flex:1">${esc(e.toolClass)}: <strong>${esc(e.prefix)}</strong> <span class="section-sub">(${e.count}x · ${esc(e.space)})</span></span>
          </label>`).join("")}
        </div>
        <label style="display:flex;gap:6px;align-items:center;margin-top:10px" class="section-sub">
          <input id="sug-all-proj" type="checkbox"> Apply across all my projects (base safety shard)
        </label>
        <div style="display:flex;justify-content:flex-end;gap:8px;margin-top:14px">
          <button id="sug-cancel" type="button" class="ghost-btn sm">Cancel</button>
          <button id="sug-apply" type="button" class="primary-btn sm">Commit &amp; Flip Strict</button>
        </div>`, (body) => {
        body.querySelector("#sug-cancel").onclick = closeModal;
        body.querySelector("#sug-apply").onclick = async () => {
          const picked = items.filter((_, i) => body.querySelector(`[data-sug-idx="${i}"]`)?.checked)
            .map((e) => ({ toolClass: e.toolClass, prefix: e.prefix }));
          try {
            await apiFetch("/api/host/glass-wall/suggest/apply", {
              method: "POST",
              body: { agent: ag, space: sp, allProjects: body.querySelector("#sug-all-proj").checked, prefixes: picked },
            });
            closeModal();
            showToast(`Committed ${picked.length} rule(s) & flipped ${ag} to strict`);
            renderLawView();
          } catch (e) { showToast(e.message, true); }
        };
      });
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

function buildTemplateILang(tpl, pattern) {
  const clean = String(pattern || "").replace(/[|{}\r\n]/g, " ").trim();
  if (!clean) return "";
  const slug = clean.toUpperCase().replace(/[^A-Z0-9]+/g, "_").replace(/^_|_$/g, "").slice(0, 28) || "RULE";
  const action = tpl === "forbid_write" ? "file_write" : "shell";
  return `::BOUNDARY{id:NO_${slug}|never:${slug.toLowerCase()}|action:${action}|target_contains:${clean}|by:owner_confirmed|conf:confirmed}`;
}

function renderExplainedPreview(el, data) {
  const expl = [...(data.explainedPolicyRules || []), ...(data.explainedRules || [])];
  const clauses = [...(data.compiled?.policyDagRules || []), ...(data.allLawBookRules || [])];
  if (!expl.length && !clauses.length) {
    el.innerHTML = `<div class="banner banner-warn">Compiled 0 enforceable rules — use <code>::BOUNDARY{...}</code> or <code>::RULE{...}</code>.</div>`;
    return false;
  }
  el.innerHTML = `
    <div class="banner banner-info" style="display:block">
      <div><strong>Plain-English Audit Preview:</strong></div>
      ${expl.map((x) => `<div style="margin-top:4px">• ${esc(x.plainSentence || x.plain || x.rawClause || "")}</div>`).join("")}
      <details style="margin-top:6px"><summary class="section-sub" style="cursor:pointer">Compiled Mangle (${clauses.length})</summary>
        <pre class="mono" style="margin-top:4px;font-size:11px;white-space:pre-wrap">${esc(clauses.join("\n"))}</pre>
      </details>
    </div>`;
  return true;
}

function openNewRuleModal(space) {
  let mode = "template";
  openModal("Add Active Law Rule (Zero LLM)", `
    <div style="display:flex;gap:6px;margin-bottom:10px">
      <button id="nr-tab-tpl" type="button" class="primary-btn sm">Guided Template</button>
      <button id="nr-tab-ilang" type="button" class="ghost-btn sm">Paste iLang</button>
    </div>
    <div class="form-stack">
      <div class="inline-form">
        <label class="section-sub" style="min-width:56px">Scope</label>
        <select id="nr-scope" class="select-input" style="flex:1">
          <option value="system">All Agents (System safety)</option>
          <option value="space">Project Space (${esc(space)})</option>
        </select>
      </div>
      <div id="nr-tpl-pane" class="form-stack">
        <div class="inline-form">
          <label class="section-sub" style="min-width:56px">Protect</label>
          <select id="nr-tpl-kind" class="select-input" style="flex:1">
            <option value="forbid_cmd">Block shell command</option>
            <option value="forbid_write">Protect file or folder from edits</option>
          </select>
        </div>
        <input id="nr-tpl-pat" class="text-input mono" type="text" placeholder="e.g. terraform destroy  or  prod.env">
      </div>
      <div id="nr-ilang-pane" class="form-stack hidden">
        <textarea id="nr-ilang-src" class="text-input mono" rows="4" placeholder="::BOUNDARY{id:NO_TF_DESTROY|never:terraform_destroy|action:shell|target_contains:terraform destroy}"></textarea>
        <span class="section-sub">Tip: ask Claude Code / Cursor to draft a <code>::BOUNDARY</code> block, paste here, and verify the deterministic plain-English meaning below.</span>
      </div>
      <div id="nr-preview"></div>
      <div style="display:flex;justify-content:flex-end;gap:8px;margin-top:6px">
        <button id="nr-cancel" type="button" class="ghost-btn sm">Cancel</button>
        <button id="nr-check" type="button" class="ghost-btn sm">Validate &amp; Explain</button>
        <button id="nr-arm" type="button" class="primary-btn sm">Confirm &amp; Arm</button>
      </div>
    </div>`, (body) => {
    const tTpl = body.querySelector("#nr-tab-tpl");
    const tIL = body.querySelector("#nr-tab-ilang");
    const pTpl = body.querySelector("#nr-tpl-pane");
    const pIL = body.querySelector("#nr-ilang-pane");
    const prev = body.querySelector("#nr-preview");
    const setMode = (m) => {
      mode = m;
      tTpl.className = m === "template" ? "primary-btn sm" : "ghost-btn sm";
      tIL.className = m === "ilang" ? "primary-btn sm" : "ghost-btn sm";
      pTpl.classList.toggle("hidden", m !== "template");
      pIL.classList.toggle("hidden", m !== "ilang");
      prev.innerHTML = "";
    };
    tTpl.onclick = () => setMode("template");
    tIL.onclick = () => setMode("ilang");
    body.querySelector("#nr-cancel").onclick = closeModal;

    const currentSource = () => mode === "template"
      ? buildTemplateILang(body.querySelector("#nr-tpl-kind").value, body.querySelector("#nr-tpl-pat").value)
      : body.querySelector("#nr-ilang-src").value.trim();

    const validate = async () => {
      const src = currentSource();
      if (!src) { prev.innerHTML = `<div class="banner banner-err">Enter a command/path or iLang block first.</div>`; return null; }
      const scope = body.querySelector("#nr-scope").value;
      const shard = scope === "system" ? "safety" : space;
      try {
        const res = await apiFetch("/api/judge/v1/ilang/compile", { method: "POST", body: { shard, tier: 0, ilangSource: src } });
        return renderExplainedPreview(prev, res) ? { src, scope, shard } : null;
      } catch (e) {
        prev.innerHTML = `<div class="banner banner-err">${esc(e.message)}</div>`;
        return null;
      }
    };
    body.querySelector("#nr-check").onclick = validate;
    body.querySelector("#nr-arm").onclick = async () => {
      const ok = await validate();
      if (!ok) return;
      try {
        await apiFetch("/api/judge/v1/ilang/apply-source", {
          method: "POST",
          body: { shard: ok.shard, scope: ok.scope, ilangSource: ok.src },
        });
        closeModal();
        showToast(`Armed deterministic rule (${ok.scope === "system" ? "All Agents" : ok.shard})`);
        await refreshAll();
        renderLawView();
      } catch (e) { showToast(e.message, true); }
    };
  });
}
