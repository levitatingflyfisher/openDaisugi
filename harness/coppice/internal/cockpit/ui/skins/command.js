/* ==========================================================================
   skins/command.js | Modular HUD Skin 1: True StarCraft II Edge-Locked HUD
   Grounded ontology only: real work / git diffs / logs occupy the center 70%;
   edge-locked bottom deck holds Territory Minimap with live alert pings,
   [1-5] Pillar Control Groups, F1 Next-Blocked jump, and 2x2 Command Card;
   top resource strip shows RAM / Load / Site-Health. Zero void canvas.
   ========================================================================== */

import { escapeHtml } from '../core/bus.js';
import { renderWillowPavilionStrip } from './rooms.js';

export default {
  id: 'command',
  name: 'Command HUD',
  shortName: 'HUD',
  icon: '⌖',
  description: 'Edge-locked command chrome over real diffs/logs: Territory Minimap, [1-5] groups, F1 jump',

  mount(root, bus, host) {
    root.innerHTML = `
      <div class="cmd-root">
        <!-- Top Resource Strip -->
        <div class="cmd-topbar">
          <div class="cmd-top-left" id="cmd-top-left"></div>
          <div class="cmd-resources" id="cmd-resources"></div>
        </div>

        <!-- 70%+ Center Real Work Viewport -->
        <div class="cmd-center">
          <section class="cmd-work-pane">
            <div class="cmd-pane-head">
              <span id="cmd-work-title">TERRITORY WORKBENCH</span>
              <span id="cmd-work-meta" class="cmd-mono-dim"></span>
            </div>
            <div class="cmd-work-body" id="cmd-work-body"></div>
          </section>

          <aside class="cmd-approval-pane" id="cmd-approval-pane"></aside>
        </div>

        <!-- Bottom Edge-Locked Command Console -->
        <div class="cmd-deck">
          <!-- Territory Minimap with Alert Pings -->
          <div class="cmd-minimap" id="cmd-minimap" aria-label="Territory Minimap"></div>

          <!-- [1-5] Pillar Control Groups + Selected Units -->
          <div class="cmd-groups-panel">
            <div class="cmd-group-row" id="cmd-group-row"></div>
            <div class="cmd-unit-strip" id="cmd-unit-strip"></div>
          </div>

          <!-- 2x2 Tactical Command Card -->
          <div class="cmd-card-grid" id="cmd-card-grid">
            <button type="button" class="cmd-act-btn ok" data-act="approve"><kbd>Y</kbd> Approve</button>
            <button type="button" class="cmd-act-btn warn" data-act="defer"><kbd>D</kbd> Defer</button>
            <button type="button" class="cmd-act-btn info" data-act="refresh"><kbd>R</kbd> Pulse</button>
            <button type="button" class="cmd-act-btn danger" data-act="toggle-pause"><kbd>P</kbd> Hold</button>
          </div>
        </div>
      </div>
    `;

    const topLeftEl = root.querySelector('#cmd-top-left');
    const resourcesEl = root.querySelector('#cmd-resources');
    const workTitleEl = root.querySelector('#cmd-work-title');
    const workMetaEl = root.querySelector('#cmd-work-meta');
    const workBodyEl = root.querySelector('#cmd-work-body');
    const approvalPaneEl = root.querySelector('#cmd-approval-pane');
    const minimapEl = root.querySelector('#cmd-minimap');
    const groupRowEl = root.querySelector('#cmd-group-row');
    const unitStripEl = root.querySelector('#cmd-unit-strip');
    const cardGridEl = root.querySelector('#cmd-card-grid');

    function selectedPillar() {
      return bus.getPillar(bus.state.selectedPillarId) || bus.state.pillars[0];
    }

    function render() {
      const st = bus.state;
      const p = selectedPillar();
      const pending = bus.getPendingCards();
      const running = st.agents.filter((a) => a.status === 'working').length;
      const rooms = st.willowRooms || [];
      const branchedRooms = rooms.filter((rm) => Array.isArray(rm.heads) && rm.heads.length > 1).length;
      const sh = st.siteHealth;

      topLeftEl.innerHTML = `
        <strong>COMMAND HUD</strong>
        <span class="lamp lamp-go">${running} ACTIVE</span>
        <span class="lamp ${pending.length > 0 ? 'lamp-hold' : 'lamp-neutral'}">${pending.length} BLOCKED</span>
        ${
          rooms.length > 0
            ? `<span class="lamp ${branchedRooms > 0 ? 'lamp-hold' : 'lamp-neutral'}">${
                branchedRooms > 0 ? `${branchedRooms} BRANCHED` : `${rooms.length} ROOM${rooms.length === 1 ? '' : 'S'}`
              }</span>`
            : ''
        }
      `;

      resourcesEl.innerHTML = `
        <span>RAM <strong>${st.host.mem_used_pct || 0}%</strong></span>
        <span>LOAD <strong>${Number(st.host.load_1 || 0).toFixed(2)}</strong></span>
        <span>DISK <strong>${st.host.disk_free_gb || 0}G</strong></span>
        <span class="lamp ${!sh || sh.degraded === 0 ? 'lamp-go' : 'lamp-hold'}">${sh && sh.total ? `SITES ${sh.green}/${sh.total}` : `${(st.adapters || []).length} ADAPTERS`}</span>
      `;

      // Center Real Work Viewport: commits, work orders, live logs for focused Territory
      workTitleEl.textContent = `TERRITORY: ${(p?.name || 'Workspace').toUpperCase()}`;
      workMetaEl.textContent = `${p?.branch || 'master'} @ ${p?.sha || 'HEAD'} · ${p?.progressPct || 0}%`;

      const commits = (st.recentCommits || []).slice(0, 6);
      const pillarAgents = st.agents.filter((a) => a.base === p?.id);
      const focusedAgent = pillarAgents[0] || st.agents[0];
      const entities = (p?.entities || []).slice(0, 6);

      workBodyEl.innerHTML = `
        <div class="cmd-pipeline-row">
          <div class="cmd-stage-chip">Backlog <strong>${p?.stages?.backlog || 0}</strong></div>
          <span class="cmd-arrow">-&gt;</span>
          <div class="cmd-stage-chip active">Worktree <strong>${p?.stages?.active || 0}</strong></div>
          <span class="cmd-arrow">-&gt;</span>
          <div class="cmd-stage-chip ${p?.bottleneck ? 'warn' : ''}">Review / QA <strong>${p?.stages?.qa || 0}</strong></div>
          <span class="cmd-arrow">-&gt;</span>
          <div class="cmd-stage-chip ok">Shipped <strong>${p?.stages?.shipped || 0}</strong></div>
        </div>

        <div id="cmd-willow-pavilions"></div>

        <div class="cmd-section-label">LIVE GIT ACTIVITY &amp; WORK ORDERS</div>
        <div class="cmd-commit-list">
          ${commits
            .map(
              (c) => `
            <div class="cmd-commit-row">
              <code>${escapeHtml(c.sha || 'HEAD')}</code>
              <strong>${escapeHtml(c.repo)}</strong>
              <span class="cmd-branch">${escapeHtml(c.branch || 'main')}</span>
              <span class="cmd-subj">${escapeHtml(c.subject || 'Latest commit')}</span>
              ${c.dirty_files ? `<span class="lamp lamp-hold">${c.dirty_files} dirty</span>` : ''}
            </div>`
            )
            .join('')}
        </div>

        ${
          entities.length > 0
            ? `<div class="cmd-section-label">TERRITORY ENTITIES (${entities.length})</div>
               <div class="cmd-entity-list">
                 ${entities
                   .map(
                     (e) => `
                   <div class="cmd-entity-row">
                     <strong>${escapeHtml(e.name)}</strong>
                     <span class="cmd-mono-dim">${e.progressPct}% · ${escapeHtml(e.statusLabel)}</span>
                     <span class="cmd-subj">${escapeHtml(e.ownerCall || e.latestShipped || '')}</span>
                   </div>`
                   )
                   .join('')}
               </div>`
            : ''
        }

        ${
          focusedAgent && focusedAgent.logs?.length
            ? `<div class="cmd-section-label">INSPECTION LOG (${escapeHtml(focusedAgent.name)})</div>
               <pre class="cmd-log-box">${escapeHtml(focusedAgent.logs.slice(-5).join('\n'))}</pre>`
            : ''
        }
      `;

      renderWillowPavilionStrip(workBodyEl.querySelector('#cmd-willow-pavilions'), bus, {
        skin: 'command',
        onOpenConsole: () => host.activate('rooms'),
      });

      // Right drawer: the top approval waiting on you
      const topApproval = pending.find((c) => c.pillar === p?.id) || pending[0];
      if (topApproval) {
        approvalPaneEl.innerHTML = `
          <div class="cmd-approval-head">WAITING ON YOU</div>
          <h3 class="cmd-approval-title">${escapeHtml(topApproval.title)}</h3>
          <p class="cmd-approval-sum">${escapeHtml(topApproval.summary)}</p>
          <pre class="cmd-approval-diff">${escapeHtml(topApproval.diff || '')}</pre>
          <div class="cmd-approval-btns">
            <button type="button" class="btn btn-ok" id="cmd-approval-approve">Approve [Y]</button>
            <button type="button" class="btn btn-ghost" id="cmd-approval-defer">Defer [D]</button>
          </div>
          <button type="button" class="btn btn-ghost cmd-steward-link" id="cmd-approval-ask">Ask Steward about this approval</button>
        `;
        approvalPaneEl.querySelector('#cmd-approval-approve')?.addEventListener('click', () => bus.answerCard(topApproval.id, 'approved'));
        approvalPaneEl.querySelector('#cmd-approval-defer')?.addEventListener('click', () => bus.answerCard(topApproval.id, 'deferred'));
        approvalPaneEl.querySelector('#cmd-approval-ask')?.addEventListener('click', () => {
          host.activate('steward');
          bus.sendStewardMessage(`Review approval: ${topApproval.title}`);
        });
      } else {
        approvalPaneEl.innerHTML = `
          <div class="cmd-approval-head ok">NOTHING WAITING</div>
          <p class="cmd-approval-sum">No blocking owner approvals in this territory. Use [1-5] to inspect other pillars or tap Steward Chat for a live run.</p>
          <button type="button" class="btn btn-primary cmd-steward-link" id="cmd-open-steward">Open Steward Chat</button>
        `;
        approvalPaneEl.querySelector('#cmd-open-steward')?.addEventListener('click', () => host.activate('steward'));
      }

      // Bottom-Left Territory Minimap with live red alert pings
      minimapEl.innerHTML = st.pillars
        .slice(0, 5)
        .map((pl, idx) => {
          const isSel = pl.id === p?.id;
          const hasPing = pl.bottleneck || pending.some((c) => c.pillar === pl.id);
          return `
            <button type="button" class="cmd-mini-cell ${isSel ? 'selected' : ''} ${hasPing ? 'ping' : ''}" data-mini-idx="${idx + 1}">
              <span class="cmd-mini-num">${idx + 1}</span>
              <span class="cmd-mini-name">${escapeHtml(pl.shortName.slice(0, 10))}</span>
              ${hasPing ? '<span class="cmd-ping-dot" aria-label="Alert ping">!</span>' : ''}
            </button>
          `;
        })
        .join('');
      for (const cell of minimapEl.querySelectorAll('[data-mini-idx]')) {
        cell.addEventListener('click', () => bus.selectPillarByIndex(Number(cell.dataset.miniIdx)));
      }

      // Control Groups [1-5] + F1 Next Blocked
      groupRowEl.innerHTML =
        st.pillars
          .slice(0, 5)
          .map((pl, idx) => {
            const isSel = pl.id === p?.id;
            const hasPing = pl.bottleneck || pending.some((c) => c.pillar === pl.id);
            return `<button type="button" class="cmd-grp-btn ${isSel ? 'active' : ''} ${hasPing ? 'alert' : ''}" data-grp="${idx + 1}">[${idx + 1}] ${escapeHtml(pl.shortName.slice(0, 11))}${hasPing ? '!' : ''}</button>`;
          })
          .join('') +
        `<button type="button" class="cmd-grp-btn f1" id="cmd-f1-btn">F1: NEXT (${pending.length})</button>`;

      for (const b of groupRowEl.querySelectorAll('[data-grp]')) {
        b.addEventListener('click', () => bus.selectPillarByIndex(Number(b.dataset.grp)));
      }
      groupRowEl.querySelector('#cmd-f1-btn')?.addEventListener('click', () => bus.jumpNextBlocked());

      // Selected group unit strip
      const units = pillarAgents.length > 0 ? pillarAgents : st.agents.slice(0, 3);
      unitStripEl.innerHTML = units
        .map(
          (ag) => `
          <span class="cmd-unit-pill ${ag.status}">
            <i class="cmd-unit-dot"></i>
            <strong>${escapeHtml(ag.name)}</strong>
            <span>${ag.progress}% · ${ag.contextPct}% ctx</span>
          </span>`
        )
        .join('');

      const pauseBtn = cardGridEl.querySelector('[data-act="toggle-pause"]');
      if (pauseBtn) {
        pauseBtn.innerHTML = p?.paused ? '<kbd>P</kbd> Resume' : '<kbd>P</kbd> Hold';
      }
    }

    for (const btn of cardGridEl.querySelectorAll('[data-act]')) {
      btn.addEventListener('click', () => {
        const act = btn.dataset.act;
        const p = selectedPillar();
        const pending = bus.getPendingCards();
        if (act === 'approve' && pending[0]) bus.answerCard(pending[0].id, 'approved');
        else if (act === 'defer' && pending[0]) bus.answerCard(pending[0].id, 'deferred');
        else if (act === 'refresh') bus.runQuickAction('status_summary');
        else if (act === 'toggle-pause' && p) {
          if (p.paused) bus.resumeLane(p.id);
          else bus.pauseLane(p.id);
        }
      });
    }

    const unsub = bus.subscribe((_st, kind) => {
      if (kind !== 'tick') render();
    });
    render();
    return () => unsub();
  },

  onKey(e, bus) {
    if (/^[1-5]$/.test(e.key)) {
      e.preventDefault();
      bus.selectPillarByIndex(Number(e.key));
      return true;
    }
    const pending = bus.getPendingCards();
    if (e.key === 'y' && pending[0]) {
      e.preventDefault();
      bus.answerCard(pending[0].id, 'approved');
      return true;
    }
    if (e.key === 'd' && pending[0]) {
      e.preventDefault();
      bus.answerCard(pending[0].id, 'deferred');
      return true;
    }
    if (e.key === 'r') {
      e.preventDefault();
      bus.runQuickAction('status_summary');
      return true;
    }
    if (e.key === 'p') {
      const p = bus.getPillar(bus.state.selectedPillarId);
      if (p) {
        e.preventDefault();
        if (p.paused) bus.resumeLane(p.id);
        else bus.pauseLane(p.id);
        return true;
      }
    }
    return false;
  },
};
