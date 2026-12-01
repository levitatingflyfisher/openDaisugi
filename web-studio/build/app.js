/**
 * app.js
 * Orchestrates Tab 1 (Coppice Operator Console) and Tab 2 (Interactive Action-DAG Studio).
 * Preserves scroll position on state updates, enforces strict state provenance,
 * persists custom DAGs and theme locally, and handles keyboard shortcuts.
 */

import {
  TIERS,
  SAMPLE_DAGS,
  cloneDag,
  createEmptyDag,
  addEdgeSafe,
  removeEdge,
  addNodeToDag,
  removeNodeFromDag,
  autoLayoutDag,
  promoteNodeTier,
  simulateMiss,
  foldAdjacentScripts,
  computeDagCost,
  topologicalLevels,
  serializeDagJson,
  parseDagJson,
  serializeDagYaml,
  parseDagYaml,
} from './dag-engine.js';
import {
  resolvePaneState,
  verifyEditedAction,
  createInitialCoppiceState,
} from './coppice-state.js';
import { DagCanvas } from './dag-canvas.js';

const STORAGE_DAGS_KEY = 'coppice-studio-dags-v1';
const STORAGE_THEME_KEY = 'coppice-studio-theme-v1';

/* ---------------- App State ---------------- */

const coppice = createInitialCoppiceState();
const openEditors = new Map(); // approvalId -> { draft, check }

let activeTab = 'coppice';
let dags = loadSavedDags();
let activeDagIndex = 0;
let selectedNodeId = dags[0]?.steps[0]?.id || null;
let ioFormat = 'yaml';
let walkTimer = null;

const compileLogEntries = [
  {
    time: nowHHMMSS(),
    text: 'Loaded 3 sample Action-DAGs. Select any Frontier/Local LLM node to promote via CPU-ARC or simulate a shadow miss.',
  },
];

/* ---------------- DOM References ---------------- */

const el = {
  tabBtns: document.querySelectorAll('.tab-btn'),
  mobileNavBtns: document.querySelectorAll('.bottom-nav-btn'),
  viewCoppice: document.getElementById('view-coppice'),
  viewStudio: document.getElementById('view-studio'),
  headerApprovalBadge: document.getElementById('header-approval-badge'),
  mobileApprovalBadge: document.getElementById('mobile-approval-badge'),
  btnTheme: document.getElementById('btn-theme'),
  themeLabel: document.getElementById('theme-label'),
  btnShortcuts: document.getElementById('btn-shortcuts'),
  shortcutsModal: document.getElementById('shortcuts-modal'),
  btnShortcutsClose: document.getElementById('btn-shortcuts-close'),

  // Coppice Console
  rosterSearch: document.getElementById('roster-search'),
  rosterCount: document.getElementById('roster-count'),
  rosterList: document.getElementById('roster-list'),
  consoleScrollCol: document.getElementById('console-scroll-col'),
  detailPaneName: document.getElementById('detail-pane-name'),
  detailPaneMeta: document.getElementById('detail-pane-meta'),
  detailStateBadge: document.getElementById('detail-state-badge'),
  btnToggleSource: document.getElementById('btn-toggle-source'),
  detailMetricsRow: document.getElementById('detail-metrics-row'),
  composerForm: document.getElementById('composer-form'),
  composerTargetName: document.getElementById('composer-target-name'),
  composerDeliveryStatus: document.getElementById('composer-delivery-status'),
  composerInput: document.getElementById('composer-input'),
  approvalsSection: document.getElementById('approvals-section'),
  approvalsCount: document.getElementById('approvals-count'),
  approvalsList: document.getElementById('approvals-list'),
  timelineFilters: document.getElementById('timeline-filters'),
  timelineList: document.getElementById('timeline-list'),

  // Action-DAG Studio
  dagSelect: document.getElementById('dag-select'),
  btnNewDag: document.getElementById('btn-new-dag'),
  addNodeBtns: document.querySelectorAll('[data-add-tier]'),
  btnFoldScripts: document.getElementById('btn-fold-scripts'),
  btnRunWalk: document.getElementById('btn-run-walk'),
  btnAutoLayout: document.getElementById('btn-auto-layout'),
  btnFitView: document.getElementById('btn-fit-view'),
  btnIoModal: document.getElementById('btn-io-modal'),
  btnResetSamples: document.getElementById('btn-reset-samples'),
  dagRollupBar: document.getElementById('dag-rollup-bar'),
  studioBanner: document.getElementById('studio-banner'),
  dagCanvasHost: document.getElementById('dag-canvas-host'),
  btnZoomIn: document.getElementById('btn-zoom-in'),
  btnZoomOut: document.getElementById('btn-zoom-out'),
  zoomReadout: document.getElementById('zoom-readout'),
  compileLog: document.getElementById('compile-log'),
  inspectorPanel: document.getElementById('inspector-panel'),
  inspectorSubtitle: document.getElementById('inspector-subtitle'),
  inspectorBody: document.getElementById('inspector-body'),
  btnCloseInspector: document.getElementById('btn-close-inspector'),

  // IO Modal
  ioModal: document.getElementById('io-modal'),
  btnIoClose: document.getElementById('btn-io-close'),
  ioTabBtns: document.querySelectorAll('[data-io-format]'),
  ioTextarea: document.getElementById('io-textarea'),
  ioError: document.getElementById('io-error'),
  btnIoCopy: document.getElementById('btn-io-copy'),
  btnIoDownload: document.getElementById('btn-io-download'),
  btnIoImport: document.getElementById('btn-io-import'),
};

/* ---------------- Utilities ---------------- */

function nowHHMMSS() {
  const d = new Date();
  return d.toTimeString().slice(0, 8);
}

function esc(str) {
  return String(str ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

function preserveScroll(fn) {
  const winY = window.scrollY;
  const colY = el.consoleScrollCol ? el.consoleScrollCol.scrollTop : 0;
  const rosterY = el.rosterList ? el.rosterList.scrollTop : 0;
  fn();
  if (el.consoleScrollCol) el.consoleScrollCol.scrollTop = colY;
  if (el.rosterList) el.rosterList.scrollTop = rosterY;
  if (window.scrollY !== winY) window.scrollTo(0, winY);
}

function loadSavedDags() {
  try {
    const raw = localStorage.getItem(STORAGE_DAGS_KEY);
    if (raw) {
      const parsed = JSON.parse(raw);
      if (Array.isArray(parsed) && parsed.length >= 3) return parsed;
    }
  } catch {
    // ignore storage errors
  }
  return SAMPLE_DAGS.map(cloneDag);
}

function persistDags() {
  try {
    localStorage.setItem(STORAGE_DAGS_KEY, JSON.stringify(dags));
  } catch {
    // ignore quota errors
  }
}

function getActiveDag() {
  return dags[activeDagIndex] || dags[0];
}

function setActiveDag(nextDag) {
  dags[activeDagIndex] = nextDag;
  persistDags();
}

/* ---------------- Theme Management ---------------- */

function applyTheme(mode) {
  if (mode === 'dark' || mode === 'light') {
    document.documentElement.setAttribute('data-theme', mode);
    el.themeLabel.textContent = mode === 'dark' ? 'Light' : 'Dark';
  } else {
    document.documentElement.removeAttribute('data-theme');
    const prefersDark = window.matchMedia('(prefers-color-scheme: dark)').matches;
    el.themeLabel.textContent = prefersDark ? 'Light' : 'Dark';
  }
}

function initTheme() {
  let saved = null;
  try {
    saved = localStorage.getItem(STORAGE_THEME_KEY);
  } catch {
    // ignore
  }
  applyTheme(saved);
}

function toggleTheme() {
  const curAttr = document.documentElement.getAttribute('data-theme');
  const isDark =
    curAttr === 'dark' ||
    (!curAttr && window.matchMedia('(prefers-color-scheme: dark)').matches);
  const next = isDark ? 'light' : 'dark';
  try {
    localStorage.setItem(STORAGE_THEME_KEY, next);
  } catch {
    // ignore
  }
  applyTheme(next);
}

/* ---------------- Navigation ---------------- */

function switchTab(tab) {
  activeTab = tab;
  const isCoppice = tab === 'coppice';
  el.viewCoppice.hidden = !isCoppice;
  el.viewStudio.hidden = isCoppice;
  el.inspectorPanel.classList.remove('is-mobile-open');

  el.tabBtns.forEach((btn) => {
    const active = btn.dataset.tab === tab;
    btn.classList.toggle('is-active', active);
    btn.setAttribute('aria-selected', String(active));
  });

  el.mobileNavBtns.forEach((btn) => {
    const nav = btn.dataset.mobileNav;
    btn.classList.toggle(
      'is-active',
      (isCoppice && nav === 'console') || (!isCoppice && nav === 'studio')
    );
  });

  if (!isCoppice) {
    renderStudio();
    requestAnimationFrame(() => dagCanvas.fitView());
  }
}

/* ---------------- Tab 1: Coppice Console Rendering ---------------- */

function renderCoppiceConsole() {
  preserveScroll(() => {
    renderApprovalBadges();
    renderRoster();
    renderSelectedPaneDetail();
    renderApprovals();
    renderTimeline();
  });
}

function renderApprovalBadges() {
  const pendingCount = coppice.approvals.filter((a) => a.status === 'pending').length;
  for (const badge of [el.headerApprovalBadge, el.mobileApprovalBadge]) {
    badge.textContent = String(pendingCount);
    badge.classList.toggle('is-zero', pendingCount === 0);
  }
  el.approvalsCount.textContent = `${pendingCount} waiting`;
  el.approvalsCount.classList.toggle('count-pill-warn', pendingCount > 0);
}

function renderRoster() {
  const q = (el.rosterSearch.value || '').trim().toLowerCase();
  const filtered = coppice.panes.filter((p) => {
    if (!q) return true;
    const resolved = resolvePaneState(p);
    const hay = `${p.name} ${p.workspace} ${p.harness} ${p.model} ${resolved.state} ${resolved.source} ${p.envelope.name}`.toLowerCase();
    return hay.includes(q);
  });

  el.rosterCount.textContent = `${filtered.length}/${coppice.panes.length} panes`;
  el.rosterList.innerHTML = '';

  if (filtered.length === 0) {
    el.rosterList.innerHTML = `<div class="panel-note">No panes match "${esc(q)}".</div>`;
    return;
  }

  for (const pane of filtered) {
    const resolved = resolvePaneState(pane);
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = `pane-card ${pane.id === coppice.selectedPaneId ? 'is-selected' : ''}`;
    btn.setAttribute('role', 'listitem');

    const costLabel =
      pane.costTodayUsd === 0 && pane.compiledHits > 0
        ? `$0.00 · ${pane.compiledHits} compiled hits`
        : `$${pane.costTodayUsd.toFixed(2)} · ${pane.tokensToday.toLocaleString()} tok`;

    btn.innerHTML = `
      <div class="pane-card-top">
        <div>
          <div class="pane-name">${esc(pane.name)}</div>
          <div class="pane-workspace">${esc(pane.workspace)}</div>
        </div>
        <span class="state-badge state-${esc(resolved.state)}" title="${esc(resolved.reason)}">${esc(resolved.badgeText)}</span>
      </div>
      <div class="pane-tags">
        <span class="tag">${esc(pane.harness)}</span>
        <span class="tag">${esc(pane.model)}</span>
        <span class="tag tag-z3">Z3: ${esc(pane.envelope.name)}</span>
      </div>
      <div class="pane-cost-row">
        <span>${esc(costLabel)}</span>
        <span>${esc(pane.lastEventAt)}</span>
      </div>
    `;

    btn.addEventListener('click', () => {
      coppice.selectedPaneId = pane.id;
      renderCoppiceConsole();
    });

    el.rosterList.appendChild(btn);
  }
}

function renderSelectedPaneDetail() {
  const pane = coppice.panes.find((p) => p.id === coppice.selectedPaneId) || coppice.panes[0];
  if (!pane) return;

  const resolved = resolvePaneState(pane);
  el.detailPaneName.textContent = pane.name;
  el.detailPaneMeta.textContent = `${pane.workspace} · ${pane.harness} · ${pane.model}`;
  el.detailStateBadge.className = `state-badge state-${resolved.state}`;
  el.detailStateBadge.textContent = resolved.badgeText;
  el.detailStateBadge.title = resolved.reason;

  el.btnToggleSource.textContent = resolved.trusted
    ? 'Simulate Missing Source'
    : 'Restore warden-hook';

  el.composerTargetName.textContent = `${pane.name} (${pane.workspace})`;

  el.detailMetricsRow.innerHTML = `
    <div class="metric-box">
      <span class="metric-label">State Provenance</span>
      <span class="metric-value">${esc(resolved.source)}</span>
    </div>
    <div class="metric-box">
      <span class="metric-label">Tokens / Cost Today</span>
      <span class="metric-value">${pane.tokensToday.toLocaleString()} · $${pane.costTodayUsd.toFixed(2)}</span>
    </div>
    <div class="metric-box">
      <span class="metric-label">Compiled $0 Hits</span>
      <span class="metric-value">${pane.compiledHits}</span>
    </div>
    <div class="metric-box">
      <span class="metric-label">Z3 Envelope</span>
      <span class="metric-value">${esc(pane.envelope.summary)}</span>
    </div>
  `;
}

function renderApprovals() {
  const pending = coppice.approvals.filter((a) => a.status === 'pending');
  el.approvalsList.innerHTML = '';

  if (pending.length === 0) {
    el.approvalsList.innerHTML = `
      <div class="all-clear-card">All clear: 0 actions waiting on Warden.</div>
    `;
    return;
  }

  for (const ask of pending) {
    const editorState = openEditors.get(ask.id);
    const card = document.createElement('article');
    card.className = 'approval-card';

    card.innerHTML = `
      <div class="approval-top">
        <strong>${esc(ask.paneLabel)}</strong>
        <span class="mono-meta">${esc(ask.harness)} · ${esc(ask.createdAt)}</span>
      </div>
      <pre class="approval-cmd">${esc(ask.command)}</pre>
      <div class="clause-box">
        <span class="clause-code">Z3 clause: ${esc(ask.clause)}</span>
        <span>${esc(ask.reason)}</span>
      </div>
      <div class="approval-actions">
        <button type="button" class="btn btn-primary" data-approve="${esc(ask.id)}">Approve</button>
        <button type="button" class="btn btn-danger" data-deny="${esc(ask.id)}">Deny</button>
        <button type="button" class="btn" data-edit="${esc(ask.id)}">${editorState ? 'Close Editor' : 'Edit & Re-verify'}</button>
      </div>
    `;

    if (editorState) {
      const box = document.createElement('div');
      box.className = 'edit-verify-box';
      const checkHtml = editorState.check
        ? `<div class="clause-box ${editorState.check.allowed ? 'is-sat' : ''}">
             <span class="clause-code">${editorState.check.allowed ? 'PRECHECK OK' : 'PRECHECK BLOCKED'} · ${esc(editorState.check.clause)}</span>
             <span>${esc(editorState.check.reason)}</span>
           </div>`
        : '';

      box.innerHTML = `
        <label class="panel-note" for="edit-cmd-${esc(ask.id)}">Edit command and re-verify against Z3 envelope (suggested safe fix: <code>${esc(ask.suggestedFix)}</code>)</label>
        <input type="text" id="edit-cmd-${esc(ask.id)}" class="text-input" value="${esc(editorState.draft)}">
        ${checkHtml}
        <div class="edit-verify-row">
          <button type="button" class="btn btn-sm" data-use-fix="${esc(ask.id)}">Use Suggested Fix</button>
          <button type="button" class="btn btn-sm btn-accent" data-reverify="${esc(ask.id)}">Re-verify Z3</button>
          <button type="button" class="btn btn-sm btn-primary" data-commit-edit="${esc(ask.id)}" ${editorState.check?.allowed ? '' : 'disabled'}>Approve Edited</button>
        </div>
      `;
      card.appendChild(box);
    }

    el.approvalsList.appendChild(card);
  }

  // Bind approval actions
  el.approvalsList.querySelectorAll('[data-approve]').forEach((btn) => {
    btn.addEventListener('click', () => resolveApproval(btn.dataset.approve, 'approved'));
  });
  el.approvalsList.querySelectorAll('[data-deny]').forEach((btn) => {
    btn.addEventListener('click', () => resolveApproval(btn.dataset.deny, 'denied'));
  });
  el.approvalsList.querySelectorAll('[data-edit]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const id = btn.dataset.edit;
      if (openEditors.has(id)) {
        openEditors.delete(id);
      } else {
        const ask = coppice.approvals.find((a) => a.id === id);
        if (ask) {
          openEditors.set(id, {
            draft: ask.command,
            check: verifyEditedAction(ask.command, ask.envelope),
          });
        }
      }
      renderCoppiceConsole();
    });
  });

  el.approvalsList.querySelectorAll('[data-use-fix]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const id = btn.dataset.useFix;
      const ask = coppice.approvals.find((a) => a.id === id);
      if (!ask) return;
      openEditors.set(id, {
        draft: ask.suggestedFix,
        check: verifyEditedAction(ask.suggestedFix, ask.envelope),
      });
      renderCoppiceConsole();
    });
  });

  el.approvalsList.querySelectorAll('[data-reverify]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const id = btn.dataset.reverify;
      const ask = coppice.approvals.find((a) => a.id === id);
      const input = document.getElementById(`edit-cmd-${id}`);
      if (!ask || !input) return;
      const draft = input.value;
      openEditors.set(id, {
        draft,
        check: verifyEditedAction(draft, ask.envelope),
      });
      renderCoppiceConsole();
    });
  });

  el.approvalsList.querySelectorAll('[data-commit-edit]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const id = btn.dataset.commitEdit;
      const ed = openEditors.get(id);
      if (!ed || !ed.check?.allowed) return;
      resolveApproval(id, 'edited', ed.draft, ed.check.clause);
    });
  });
}

function resolveApproval(askId, decision, editedCmd = null, verifiedClause = null) {
  const ask = coppice.approvals.find((a) => a.id === askId);
  if (!ask) return;
  ask.status = decision;
  openEditors.delete(askId);

  const pane = coppice.panes.find((p) => p.id === ask.paneId);
  if (pane && pane.source === 'warden-hook') {
    pane.rawState = decision === 'denied' ? 'idle' : 'running';
    pane.lastEventAt = nowHHMMSS();
  }

  const finalCmd = editedCmd || ask.command;
  coppice.events.unshift({
    id: `ev-${Date.now()}`,
    time: nowHHMMSS(),
    paneId: ask.paneId,
    paneLabel: pane ? pane.name : ask.paneLabel,
    category: decision === 'denied' ? 'denied' : 'allowed',
    verdict: decision === 'denied' ? 'Denied' : decision === 'edited' ? 'Edited (pre-checked)' : 'Approved',
    summary:
      decision === 'denied'
        ? `Operator denied: ${finalCmd}`
        : decision === 'edited'
          ? `Operator edited & re-verified: ${finalCmd}`
          : `Operator approved override: ${finalCmd}`,
    clause: verifiedClause || ask.clause,
    latencyMs: 3,
    costDelta: '$0.00',
  });

  renderCoppiceConsole();
}

function renderTimeline() {
  const filter = coppice.timelineFilter;
  const items = coppice.events.filter((ev) => filter === 'all' || ev.category === filter);

  el.timelineFilters.querySelectorAll('.chip').forEach((c) => {
    c.classList.toggle('is-active', c.dataset.filter === filter);
  });

  el.timelineList.innerHTML = '';
  if (items.length === 0) {
    el.timelineList.innerHTML = `<div class="panel-note">No journal events for filter "${esc(filter)}".</div>`;
    return;
  }

  for (const ev of items) {
    const row = document.createElement('div');
    row.className = 'timeline-item';
    row.innerHTML = `
      <div class="timeline-time">${esc(ev.time)}</div>
      <div>
        <div class="timeline-summary"><strong>${esc(ev.paneLabel)}</strong>: ${esc(ev.summary)}</div>
        <div class="timeline-sub">${esc(ev.clause)} · ${ev.latencyMs} ms</div>
      </div>
      <div class="timeline-right">
        <span class="verdict-pill verdict-${esc(ev.category)}">${esc(ev.verdict)}</span>
        <span class="mono-meta">${esc(ev.costDelta)}</span>
      </div>
    `;
    el.timelineList.appendChild(row);
  }
}

/* ---------------- Tab 2: Action-DAG Studio ---------------- */

const dagCanvas = new DagCanvas(el.dagCanvasHost, {
  onSelectNode: (nodeId) => {
    selectedNodeId = nodeId;
    dagCanvas.render(getActiveDag(), selectedNodeId);
    renderInspector();
    if (window.innerWidth <= 640) {
      el.inspectorPanel.classList.add('is-mobile-open');
    }
  },
  onNodeMove: (nodeId, x, y) => {
    const dag = cloneDag(getActiveDag());
    const step = dag.steps.find((s) => s.id === nodeId);
    if (step) {
      step.x = x;
      step.y = y;
      setActiveDag(dag);
    }
  },
  onConnectEdge: (fromId, toId) => {
    const res = addEdgeSafe(getActiveDag(), fromId, toId);
    if (!res.ok) {
      showStudioBanner(res.error, 'error');
      pushCompileLog(`REJECTED: ${res.error}`);
      return;
    }
    setActiveDag(res.dag);
    showStudioBanner(`Wired edge: ${fromId} -> ${toId}`, 'ok');
    pushCompileLog(`Wired edge ${fromId} -> ${toId} (acyclic verified)`);
    renderStudio();
  },
  onDeleteEdge: (fromId, toId) => {
    const next = removeEdge(getActiveDag(), fromId, toId);
    setActiveDag(next);
    showStudioBanner(`Removed edge: ${fromId} -> ${toId}`, 'warn');
    pushCompileLog(`Deleted edge ${fromId} -> ${toId}`);
    renderStudio();
  },
  onWiringChange: (fromId) => {
    if (fromId) {
      showStudioBanner(`Wiring from '${fromId}': click any target node's left input port (Esc to cancel)`, 'warn');
    } else {
      hideStudioBanner();
    }
  },
  onZoomChange: (pct) => {
    el.zoomReadout.textContent = `${pct}%`;
  },
});

function showStudioBanner(message, level = 'ok') {
  el.studioBanner.hidden = false;
  el.studioBanner.className = `studio-banner is-${level}`;
  el.studioBanner.textContent = message;
}

function hideStudioBanner() {
  el.studioBanner.hidden = true;
}

function pushCompileLog(text) {
  compileLogEntries.unshift({ time: nowHHMMSS(), text });
  if (compileLogEntries.length > 18) compileLogEntries.pop();
  renderCompileLog();
}

function renderCompileLog() {
  el.compileLog.innerHTML = compileLogEntries
    .map((e) => `<div class="compile-log-entry"><strong>${esc(e.time)}</strong> ${esc(e.text)}</div>`)
    .join('');
}

function renderDagSelector() {
  el.dagSelect.innerHTML = '';
  dags.forEach((d, idx) => {
    const opt = document.createElement('option');
    opt.value = String(idx);
    opt.textContent = `${d.name} (${d.steps.length} steps)`;
    if (idx === activeDagIndex) opt.selected = true;
    el.dagSelect.appendChild(opt);
  });
}

function renderRollupBar() {
  const dag = getActiveDag();
  const r = computeDagCost(dag);
  const latStr = r.totalLatencyMs >= 1000
    ? `${(r.totalLatencyMs / 1000).toFixed(2)}s`
    : `${r.totalLatencyMs}ms`;

  el.dagRollupBar.innerHTML = `
    <span class="rollup-item"><span class="rollup-label">Baseline Frontier:</span><span class="rollup-val">$${r.baselineFrontierUsd.toFixed(3)} (${r.baselineTokens.toLocaleString()} tok)</span></span>
    <span class="rollup-item"><span class="rollup-label">Compiled Now:</span><span class="rollup-val">$${r.compiledUsd.toFixed(3)} (${r.totalTokens.toLocaleString()} tok)</span></span>
    <span class="rollup-item"><span class="rollup-val rollup-val-saved">${r.savedPct}% Saved ($${r.savedUsd.toFixed(3)}/run)</span></span>
    <span class="rollup-item"><span class="rollup-label">Latency:</span><span class="rollup-val">${latStr}</span></span>
    <span class="rollup-item"><span class="rollup-label">$0 Steps:</span><span class="rollup-val">${r.zeroCostNodes}/${r.totalNodes}</span></span>
    <span class="rollup-item"><span class="rollup-label">Z3 Bounded:</span><span class="rollup-val">${r.boundedNodes}/${r.totalNodes}</span></span>
  `;
}

function renderInspector() {
  const dag = getActiveDag();
  const step = dag.steps.find((s) => s.id === selectedNodeId);

  if (!step) {
    el.inspectorSubtitle.textContent = 'Select any node on the canvas to edit or compile.';
    el.inspectorBody.innerHTML = `
      <div class="panel-note">
        Click any node card to inspect its Z3 envelope bounds, edit its prompt/script body, promote it down 1 JIT tier (CPU-ARC), or simulate a shadow-check miss.
      </div>
    `;
    return;
  }

  const tier = TIERS[step.tier] || TIERS.frontier_llm;
  el.inspectorSubtitle.textContent = `${step.id} · ${tier.label}`;

  const tierOptions = Object.values(TIERS)
    .map((t) => `<option value="${esc(t.id)}" ${t.id === step.tier ? 'selected' : ''}>${esc(t.label)}</option>`)
    .join('');

  const depChips =
    step.depends_on.length > 0
      ? step.depends_on
          .map(
            (d) =>
              `<button type="button" class="chip" data-del-dep="${esc(d)}" title="Click to remove edge ${esc(d)} -> ${esc(step.id)}">${esc(d)} ×</button>`
          )
          .join('')
      : '<span class="panel-note">No upstream dependencies (root step).</span>';

  const canPromote = ['frontier_llm', 'local_llm', 'cpu_arc_script'].includes(step.tier);
  const canMiss = ['local_llm', 'cpu_arc_script', 'plain_script'].includes(step.tier);

  el.inspectorBody.innerHTML = `
    <div class="jit-sim-card">
      <h3>JIT Compilation Simulator (ADR-0036)</h3>
      <button type="button" class="btn btn-primary" id="btn-promote-node" ${canPromote ? '' : 'disabled'}>
        Promote Down 1 Tier (CPU-ARC)
      </button>
      <button type="button" class="btn btn-warn" id="btn-simulate-miss" ${canMiss ? '' : 'disabled'}>
        Simulate Miss -&gt; Auto-Demote
      </button>
    </div>

    <div class="field-group">
      <label for="insp-label">Label</label>
      <input type="text" id="insp-label" class="text-input" value="${esc(step.label)}">
    </div>

    <div class="field-row-2">
      <div class="field-group">
        <label for="insp-id">Step ID</label>
        <input type="text" id="insp-id" class="text-input" value="${esc(step.id)}">
      </div>
      <div class="field-group">
        <label for="insp-tier">JIT Tier</label>
        <select id="insp-tier" class="select-input">${tierOptions}</select>
      </div>
    </div>

    <div class="field-row-2">
      <div class="field-group">
        <label for="insp-latency">Latency (ms)</label>
        <input type="number" id="insp-latency" class="text-input" min="0" value="${step.latency_ms}">
      </div>
      <div class="field-group">
        <label for="insp-cost">Cost (USD)</label>
        <input type="number" id="insp-cost" class="text-input" min="0" step="0.001" value="${step.cost_usd}">
      </div>
    </div>

    <div class="field-group">
      <label for="insp-body">Prompt / Script Body</label>
      <textarea id="insp-body" class="code-textarea" rows="5">${esc(step.body)}</textarea>
    </div>

    <div class="field-group">
      <label for="insp-read">Z3 file_read (comma-separated globs)</label>
      <input type="text" id="insp-read" class="text-input" value="${esc((step.envelope_scope?.file_read || []).join(', '))}">
    </div>

    <div class="field-group">
      <label for="insp-write">Z3 file_write (comma-separated globs)</label>
      <input type="text" id="insp-write" class="text-input" value="${esc((step.envelope_scope?.file_write || []).join(', '))}">
    </div>

    <label class="checkbox-row">
      <input type="checkbox" id="insp-net" ${step.envelope_scope?.network ? 'checked' : ''}>
      <span>Z3 permissions.network = true</span>
    </label>

    <div class="field-group">
      <label>Incoming Dependencies (click to disconnect)</label>
      <div class="edge-chip-list">${depChips}</div>
    </div>

    <div class="field-row-2">
      <button type="button" class="btn btn-accent" id="btn-save-node">Apply Edits</button>
      <button type="button" class="btn btn-danger" id="btn-delete-node">Delete Node</button>
    </div>
  `;

  document.getElementById('btn-promote-node')?.addEventListener('click', () => {
    const res = promoteNodeTier(getActiveDag(), step.id);
    if (!res.ok) {
      showStudioBanner(res.message, 'warn');
      return;
    }
    setActiveDag(res.dag);
    showStudioBanner(res.message, 'ok');
    pushCompileLog(res.message);
    renderStudio();
  });

  document.getElementById('btn-simulate-miss')?.addEventListener('click', () => {
    const res = simulateMiss(getActiveDag(), step.id);
    if (!res.ok) {
      showStudioBanner(res.message, 'warn');
      return;
    }
    setActiveDag(res.dag);
    showStudioBanner(res.message, res.demoted ? 'error' : 'warn');
    pushCompileLog(res.message);
    renderStudio();
  });

  el.inspectorBody.querySelectorAll('[data-del-dep]').forEach((chip) => {
    chip.addEventListener('click', () => {
      const depId = chip.dataset.delDep;
      setActiveDag(removeEdge(getActiveDag(), depId, step.id));
      pushCompileLog(`Disconnected ${depId} -> ${step.id}`);
      renderStudio();
    });
  });

  document.getElementById('btn-save-node')?.addEventListener('click', () => {
    const nextDag = cloneDag(getActiveDag());
    const target = nextDag.steps.find((s) => s.id === step.id);
    if (!target) return;

    const newId = document.getElementById('insp-id').value.trim().replace(/[^a-zA-Z0-9_-]/g, '-');
    if (!newId) {
      showStudioBanner('Step ID cannot be empty', 'error');
      return;
    }
    if (newId !== step.id && nextDag.steps.some((s) => s.id === newId)) {
      showStudioBanner(`Duplicate step ID '${newId}' rejected`, 'error');
      return;
    }
    if (newId !== step.id) {
      for (const s of nextDag.steps) {
        s.depends_on = s.depends_on.map((d) => (d === step.id ? newId : d));
      }
      target.id = newId;
      selectedNodeId = newId;
    }

    const chosenTier = document.getElementById('insp-tier').value;
    target.label = document.getElementById('insp-label').value.trim() || target.id;
    target.tier = chosenTier;
    target.kind = TIERS[chosenTier]?.kind || target.kind;
    target.latency_ms = Math.max(0, Number(document.getElementById('insp-latency').value) || 0);
    target.cost_usd = Math.max(0, Number(document.getElementById('insp-cost').value) || 0);
    target.body = document.getElementById('insp-body').value;
    target.envelope_scope.file_read = document
      .getElementById('insp-read')
      .value.split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    target.envelope_scope.file_write = document
      .getElementById('insp-write')
      .value.split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    target.envelope_scope.network = document.getElementById('insp-net').checked;

    setActiveDag(nextDag);
    showStudioBanner(`Saved changes to '${target.label}'`, 'ok');
    pushCompileLog(`Updated node '${target.id}' (${TIERS[target.tier]?.short || target.tier})`);
    renderStudio();
  });

  document.getElementById('btn-delete-node')?.addEventListener('click', () => {
    const nextDag = removeNodeFromDag(getActiveDag(), step.id);
    setActiveDag(nextDag);
    selectedNodeId = nextDag.steps[0]?.id || null;
    showStudioBanner(`Deleted node '${step.label}'`, 'warn');
    pushCompileLog(`Deleted node '${step.id}' and its incident edges`);
    renderStudio();
  });
}

function renderStudio() {
  renderDagSelector();
  renderRollupBar();
  dagCanvas.render(getActiveDag(), selectedNodeId);
  renderInspector();
  renderCompileLog();
}

function runDagWalk() {
  if (walkTimer) {
    clearTimeout(walkTimer);
    walkTimer = null;
  }
  const dag = getActiveDag();
  if (dag.steps.length === 0) {
    showStudioBanner('Add at least one node before running a DAG walk.', 'warn');
    return;
  }
  let levels;
  try {
    levels = topologicalLevels(dag);
  } catch (err) {
    showStudioBanner(err.message, 'error');
    return;
  }

  let waveIdx = 0;
  const stepWave = () => {
    if (waveIdx >= levels.length) {
      dagCanvas.setActiveWave([]);
      const cost = computeDagCost(dag);
      showStudioBanner(
        `DAG walk complete: ${dag.steps.length}/${dag.steps.length} Z3-verified (${cost.zeroCostNodes} at $0, ${cost.savedPct}% saved vs Frontier)`,
        'ok'
      );
      pushCompileLog(`Completed ${levels.length}-wave DAG walk ($${cost.compiledUsd.toFixed(3)} total)`);
      walkTimer = null;
      return;
    }
    const wave = levels[waveIdx];
    dagCanvas.setActiveWave(wave);
    showStudioBanner(`Wave ${waveIdx + 1}/${levels.length}: Z3 verify & execute [${wave.join(', ')}]`, 'ok');
    waveIdx += 1;
    walkTimer = setTimeout(stepWave, 850);
  };
  stepWave();
}

/* ---------------- Export / Import Modal ---------------- */

function openIoModal(format = ioFormat) {
  ioFormat = format;
  el.ioModal.hidden = false;
  el.ioError.hidden = true;
  el.ioTabBtns.forEach((b) => b.classList.toggle('is-active', b.dataset.ioFormat === ioFormat));
  const dag = getActiveDag();
  el.ioTextarea.value = ioFormat === 'yaml' ? serializeDagYaml(dag) : serializeDagJson(dag);
}

function closeIoModal() {
  el.ioModal.hidden = true;
}

/* ---------------- Event Binding ---------------- */

el.tabBtns.forEach((btn) => {
  btn.addEventListener('click', () => switchTab(btn.dataset.tab));
});

el.mobileNavBtns.forEach((btn) => {
  btn.addEventListener('click', () => {
    const dest = btn.dataset.mobileNav;
    if (dest === 'console') {
      switchTab('coppice');
      window.scrollTo({ top: 0, behavior: 'smooth' });
    } else if (dest === 'approvals') {
      switchTab('coppice');
      el.approvalsSection.scrollIntoView({ behavior: 'smooth', block: 'start' });
    } else if (dest === 'studio') {
      switchTab('studio');
    } else if (dest === 'inspector') {
      switchTab('studio');
      el.inspectorPanel.classList.add('is-mobile-open');
    }
  });
});

el.btnCloseInspector.addEventListener('click', () => {
  el.inspectorPanel.classList.remove('is-mobile-open');
});

el.btnTheme.addEventListener('click', toggleTheme);
el.btnShortcuts.addEventListener('click', () => {
  el.shortcutsModal.hidden = false;
});
el.btnShortcutsClose.addEventListener('click', () => {
  el.shortcutsModal.hidden = true;
});

el.rosterSearch.addEventListener('input', renderRoster);

el.btnToggleSource.addEventListener('click', () => {
  const pane = coppice.panes.find((p) => p.id === coppice.selectedPaneId);
  if (!pane) return;
  const resolved = resolvePaneState(pane);
  if (resolved.trusted) {
    pane._savedSource = pane.source;
    pane.source = null;
  } else {
    pane.source = pane._savedSource || 'warden-hook';
    if (!pane.rawState) pane.rawState = 'idle';
  }
  renderCoppiceConsole();
});

el.composerForm.addEventListener('submit', (e) => {
  e.preventDefault();
  const text = el.composerInput.value.trim();
  const pane = coppice.panes.find((p) => p.id === coppice.selectedPaneId);
  if (!text || !pane) return;

  el.composerInput.value = '';
  el.composerDeliveryStatus.textContent = `Delivered directly at ${nowHHMMSS()}`;
  coppice.events.unshift({
    id: `ev-${Date.now()}`,
    time: nowHHMMSS(),
    paneId: pane.id,
    paneLabel: pane.name,
    category: 'allowed',
    verdict: 'Sent',
    summary: `Operator prompt delivered now: "${text}"`,
    clause: `Z3: direct_steer(${pane.envelope.name})`,
    latencyMs: 6,
    costDelta: '$0.00',
  });
  renderCoppiceConsole();
});

el.timelineFilters.querySelectorAll('.chip').forEach((chip) => {
  chip.addEventListener('click', () => {
    coppice.timelineFilter = chip.dataset.filter;
    renderCoppiceConsole();
  });
});

// Studio Controls
el.dagSelect.addEventListener('change', () => {
  activeDagIndex = Number(el.dagSelect.value) || 0;
  selectedNodeId = getActiveDag().steps[0]?.id || null;
  hideStudioBanner();
  renderStudio();
  requestAnimationFrame(() => dagCanvas.fitView());
});

el.btnNewDag.addEventListener('click', () => {
  const custom = createEmptyDag(`custom-dag-${dags.length + 1}`);
  dags.push(custom);
  activeDagIndex = dags.length - 1;
  selectedNodeId = null;
  persistDags();
  showStudioBanner(`Created empty DAG '${custom.name}'. Add nodes above to build your graph.`, 'ok');
  pushCompileLog(`Created new empty DAG '${custom.name}'`);
  renderStudio();
});

el.addNodeBtns.forEach((btn) => {
  btn.addEventListener('click', () => {
    const { dag, node } = addNodeToDag(getActiveDag(), btn.dataset.addTier);
    setActiveDag(dag);
    selectedNodeId = node.id;
    showStudioBanner(`Added '${node.label}' (${TIERS[node.tier].short})`, 'ok');
    pushCompileLog(`Added node '${node.id}' [${TIERS[node.tier].short}]`);
    renderStudio();
  });
});

el.btnFoldScripts.addEventListener('click', () => {
  const res = foldAdjacentScripts(getActiveDag());
  if (!res.ok) {
    showStudioBanner(res.message, 'warn');
    return;
  }
  setActiveDag(res.dag);
  selectedNodeId = res.fusedId;
  showStudioBanner(res.message, 'ok');
  pushCompileLog(res.message);
  renderStudio();
});

el.btnRunWalk.addEventListener('click', runDagWalk);

el.btnAutoLayout.addEventListener('click', () => {
  try {
    setActiveDag(autoLayoutDag(getActiveDag()));
    renderStudio();
    requestAnimationFrame(() => dagCanvas.fitView());
    showStudioBanner('Auto-laid out DAG by topological dependency levels.', 'ok');
  } catch (err) {
    showStudioBanner(err.message, 'error');
  }
});

el.btnFitView.addEventListener('click', () => dagCanvas.fitView());
el.btnZoomIn.addEventListener('click', () => dagCanvas.zoomIn());
el.btnZoomOut.addEventListener('click', () => dagCanvas.zoomOut());

el.btnResetSamples.addEventListener('click', () => {
  dags = SAMPLE_DAGS.map(cloneDag);
  activeDagIndex = 0;
  selectedNodeId = dags[0].steps[0]?.id || null;
  persistDags();
  showStudioBanner('Restored the 3 preloaded sample DAGs.', 'ok');
  pushCompileLog('Reset studio DAGs to baseline samples');
  renderStudio();
  requestAnimationFrame(() => dagCanvas.fitView());
});

// IO Modal handlers
el.btnIoModal.addEventListener('click', () => openIoModal(ioFormat));
el.btnIoClose.addEventListener('click', closeIoModal);
el.ioTabBtns.forEach((btn) => {
  btn.addEventListener('click', () => openIoModal(btn.dataset.ioFormat));
});

el.btnIoCopy.addEventListener('click', async () => {
  try {
    await navigator.clipboard.writeText(el.ioTextarea.value);
    showStudioBanner(`Copied ${ioFormat.toUpperCase()} to clipboard.`, 'ok');
  } catch {
    el.ioTextarea.select();
    showStudioBanner('Selected text for copy (Ctrl+C).', 'warn');
  }
});

el.btnIoDownload.addEventListener('click', () => {
  const dag = getActiveDag();
  const ext = ioFormat === 'yaml' ? 'yaml' : 'json';
  const blob = new Blob([el.ioTextarea.value], { type: 'text/plain;charset=utf-8' });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = `${dag.name}.${ext}`;
  a.click();
  URL.revokeObjectURL(url);
});

el.btnIoImport.addEventListener('click', () => {
  el.ioError.hidden = true;
  const raw = el.ioTextarea.value.trim();
  if (!raw) {
    el.ioError.hidden = false;
    el.ioError.textContent = 'Paste a dag.v1 JSON or YAML document first.';
    return;
  }
  try {
    const parsed = raw.startsWith('{') ? parseDagJson(raw) : parseDagYaml(raw);
    setActiveDag(parsed);
    selectedNodeId = parsed.steps[0]?.id || null;
    closeIoModal();
    showStudioBanner(`Imported '${parsed.name}' (${parsed.steps.length} steps, acyclic verified).`, 'ok');
    pushCompileLog(`Imported ${ioFormat.toUpperCase()} DAG '${parsed.name}'`);
    renderStudio();
    requestAnimationFrame(() => dagCanvas.fitView());
  } catch (err) {
    el.ioError.hidden = false;
    el.ioError.textContent = `Validation failed: ${err.message}`;
  }
});

// Keyboard Shortcuts (browser-accurate, zero terminal hints)
document.addEventListener('keydown', (e) => {
  const tag = document.activeElement?.tagName;
  const typing = tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT';

  if (e.key === 'Escape') {
    dagCanvas.cancelWiring();
    closeIoModal();
    el.shortcutsModal.hidden = true;
    el.inspectorPanel.classList.remove('is-mobile-open');
    return;
  }

  if (typing) return;

  if (e.key === '1') {
    switchTab('coppice');
  } else if (e.key === '2') {
    switchTab('studio');
  } else if (e.key === '/') {
    e.preventDefault();
    if (activeTab !== 'coppice') switchTab('coppice');
    el.rosterSearch.focus();
  } else if (e.key === 't') {
    toggleTheme();
  } else if (e.key === '?') {
    el.shortcutsModal.hidden = !el.shortcutsModal.hidden;
  } else if (activeTab === 'studio' && e.key === 'n') {
    const { dag, node } = addNodeToDag(getActiveDag(), 'frontier_llm');
    setActiveDag(dag);
    selectedNodeId = node.id;
    renderStudio();
  } else if (activeTab === 'studio' && e.key === 'f') {
    dagCanvas.fitView();
  } else if (activeTab === 'studio' && e.key === 'a') {
    setActiveDag(autoLayoutDag(getActiveDag()));
    renderStudio();
    requestAnimationFrame(() => dagCanvas.fitView());
  }
});

/* ---------------- Initial Boot ---------------- */

initTheme();
renderCoppiceConsole();
renderStudio();
