/* ==========================================================================
   skins/colony.js | Modular HUD Skin 2: RimWorld Colony Strip + Priority Matrix
   Top horizontal Agent Pawn Strip with status rings & context-window fuel bars,
   declarative 1-4 Work Priority Policy Matrix toggleable with Diff/Log Drawer,
   and right-edge Blocking Alert Stack.
   ========================================================================== */

import { WORK_JOBS, escapeHtml } from '../core/bus.js';

export default {
  id: 'colony',
  name: 'Colony Strip',
  shortName: 'Colony',
  icon: '◫',
  description: 'RimWorld top Agent Pawn bar with fuel rings, 1-4 Work Priority Matrix, and alert stack',

  mount(root, bus, host) {
    let centerMode = 'matrix'; // 'matrix' | 'inspect'

    root.innerHTML = `
      <div class="col-root">
        <!-- Top Agent Pawn Strip -->
        <div class="col-pawn-strip" id="col-pawn-strip" aria-label="Active Agent Pawns"></div>

        <!-- Main Workspace: Priority Matrix / Diff Drawer + Right-Edge Alert Stack -->
        <div class="col-main">
          <section class="col-board">
            <div class="col-board-head">
              <div class="col-mode-tabs">
                <button type="button" class="col-mtab active" data-cmode="matrix">1-4 Work Priorities</button>
                <button type="button" class="col-mtab" data-cmode="inspect">Inspect Diff &amp; Logs</button>
              </div>
              <span class="col-hint">Click any cell to cycle 1 (highest) -&gt; 4 -&gt; off</span>
            </div>
            <div class="col-board-body" id="col-board-body"></div>
          </section>

          <aside class="col-alerts">
            <div class="col-alerts-head">
              <span>BLOCKING ALERTS</span>
              <span id="col-alerts-count">0</span>
            </div>
            <div class="col-alerts-list" id="col-alerts-list"></div>
          </aside>
        </div>
      </div>
    `;

    const pawnStripEl = root.querySelector('#col-pawn-strip');
    const boardBodyEl = root.querySelector('#col-board-body');
    const alertsCountEl = root.querySelector('#col-alerts-count');
    const alertsListEl = root.querySelector('#col-alerts-list');
    const modeTabs = root.querySelectorAll('[data-cmode]');

    for (const btn of modeTabs) {
      btn.addEventListener('click', () => {
        centerMode = btn.dataset.cmode;
        modeTabs.forEach((b) => b.classList.toggle('active', b.dataset.cmode === centerMode));
        render();
      });
    }

    function render() {
      const st = bus.state;
      const selId = st.selectedAgentIds[0] || st.agents[0]?.id;

      // Top Pawn Strip
      pawnStripEl.innerHTML = st.agents
        .map((ag) => {
          const ringCls = ag.status === 'blocked' ? 'blocked' : ag.status === 'idle' ? 'idle' : 'working';
          const fuelColor = ag.contextPct > 75 ? 'var(--danger)' : ag.contextPct > 55 ? 'var(--warn)' : 'var(--ok)';
          const fuelLeft = Math.max(8, 100 - (ag.contextPct || 20));
          return `
            <button type="button" class="col-pawn ${ringCls} ${ag.id === selId ? 'selected' : ''}" data-pawn="${escapeHtml(ag.id)}">
              <div class="col-pawn-top">
                <span class="col-pawn-ring"></span>
                <strong>${escapeHtml(ag.name)}</strong>
              </div>
              <div class="col-pawn-sub">${escapeHtml(ag.station)} · ${ag.status === 'blocked' ? 'NEEDS YOU' : `${ag.progress}%`}</div>
              <div class="col-fuel-track" title="Context window headroom">
                <span style="width:${fuelLeft}%;background:${fuelColor}"></span>
              </div>
            </button>
          `;
        })
        .join('');

      for (const btn of pawnStripEl.querySelectorAll('[data-pawn]')) {
        btn.addEventListener('click', () => {
          bus.selectAgents([btn.dataset.pawn]);
          centerMode = 'inspect';
          modeTabs.forEach((b) => b.classList.toggle('active', b.dataset.cmode === centerMode));
          render();
        });
      }

      // Center Panel
      if (centerMode === 'matrix') {
        boardBodyEl.innerHTML = `
          <div class="col-matrix-wrap">
            <table class="col-matrix">
              <thead>
                <tr>
                  <th>PAWN</th>
                  ${WORK_JOBS.map((j) => `<th>${escapeHtml(j.label)}</th>`).join('')}
                </tr>
              </thead>
              <tbody>
                ${st.agents
                  .map((ag) => {
                    const pr = ag.priorities || {};
                    return `
                      <tr>
                        <td class="col-m-pawn">
                          <strong>${escapeHtml(ag.name)}</strong>
                          <small>${escapeHtml(ag.station)}</small>
                        </td>
                        ${WORK_JOBS.map((j) => {
                          const lvl = Number(pr[j.id] || 0);
                          return `<td><button type="button" class="col-prio-cell p-${lvl}" data-ag="${escapeHtml(ag.id)}" data-job="${j.id}">${lvl > 0 ? lvl : '-'}</button></td>`;
                        }).join('')}
                      </tr>
                    `;
                  })
                  .join('')}
              </tbody>
            </table>
          </div>
        `;

        for (const cell of boardBodyEl.querySelectorAll('.col-prio-cell')) {
          cell.addEventListener('click', () => {
            const ag = bus.getAgent(cell.dataset.ag);
            if (!ag) return;
            const cur = Number((ag.priorities || {})[cell.dataset.job] || 0);
            const next = (cur + 1) % 5;
            bus.setPawnPriority(ag.id, cell.dataset.job, next);
          });
        }
      } else {
        const ag = bus.getAgent(selId) || st.agents[0];
        const approval = bus.getPendingCards(ag?.id)[0];
        boardBodyEl.innerHTML = ag
          ? `
            <div class="col-inspect">
              <div class="col-inspect-head">
                <div>
                  <strong>${escapeHtml(ag.name)}</strong>
                  <span class="col-mono-dim">${escapeHtml(ag.role)} · ${escapeHtml(ag.station)} · ${escapeHtml(ag.backend)}</span>
                </div>
                <span class="lamp ${ag.status === 'blocked' ? 'lamp-hold' : 'lamp-go'}">${escapeHtml(ag.status.toUpperCase())}</span>
              </div>
              <p class="col-inspect-task">${escapeHtml(ag.task)}</p>
              <pre class="cmd-log-box">${escapeHtml((ag.logs || []).join('\n') || 'No recent log lines')}</pre>
              ${
                approval
                  ? `<div class="col-inline-approval">
                      <strong>Waiting on you: ${escapeHtml(approval.title)}</strong>
                      <div class="tr-card-actions" style="margin-top:8px">
                        <button type="button" class="btn btn-ok" id="col-aprv">Approve</button>
                        <button type="button" class="btn btn-ghost" id="col-defr">Defer</button>
                      </div>
                    </div>`
                  : ''
              }
            </div>
          `
          : '';
        if (approval) {
          boardBodyEl.querySelector('#col-aprv')?.addEventListener('click', () => bus.answerCard(approval.id, 'approved'));
          boardBodyEl.querySelector('#col-defr')?.addEventListener('click', () => bus.answerCard(approval.id, 'deferred'));
        }
      }

      // Right-Edge Blocking Alert Stack
      const pending = bus.getPendingCards();
      alertsCountEl.textContent = String(pending.length);
      if (pending.length === 0) {
        alertsListEl.innerHTML = `<div class="col-alert-empty">All colony pawns clear. Zero blocking alerts.</div>`;
      } else {
        alertsListEl.innerHTML = pending
          .map(
            (c) => `
          <div class="col-alert-card">
            <div class="col-alert-title">${escapeHtml(c.title)}</div>
            <div class="col-alert-sub">${escapeHtml(c.summary.slice(0, 90))}</div>
            <div class="col-alert-btns">
              <button type="button" class="btn btn-ok" data-ca="approve" data-cid="${escapeHtml(c.id)}">Approve</button>
              <button type="button" class="btn btn-ghost" data-ca="defer" data-cid="${escapeHtml(c.id)}">Defer</button>
              <button type="button" class="btn btn-ghost" data-ca="chat" data-cid="${escapeHtml(c.id)}">Chat</button>
            </div>
          </div>`
          )
          .join('');
        for (const b of alertsListEl.querySelectorAll('[data-ca]')) {
          b.addEventListener('click', () => {
            const cid = b.dataset.cid;
            if (b.dataset.ca === 'approve') bus.answerCard(cid, 'approved');
            else if (b.dataset.ca === 'defer') bus.answerCard(cid, 'deferred');
            else {
              const card = pending.find((x) => x.id === cid);
              host.activate('steward');
              if (card) bus.sendStewardMessage(`Review colony alert: ${card.title}`);
            }
          });
        }
      }
    }

    const unsub = bus.subscribe((_st, kind) => {
      if (kind !== 'tick') render();
    });
    render();
    return () => unsub();
  },
};
