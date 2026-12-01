/* ==========================================================================
   skins/session.js | Modular HUD Skin 3: Ableton Live Session Matrix
   Venture x Stage live clip launcher (Research, Build, QA, Deploy).
   Desktop shows the full portfolio matrix + slide-out diff drawer; phone
   switches cleanly to a 1-venture swipe/pill strip with zero overflow.
   ========================================================================== */

import { escapeHtml } from '../core/bus.js';

const MATRIX_STAGES = [
  { id: 'backlog', label: 'RESEARCH', key: 'backlog' },
  { id: 'active', label: 'BUILD', key: 'active' },
  { id: 'qa', label: 'QA / APPROVAL', key: 'qa' },
  { id: 'shipped', label: 'DEPLOY', key: 'shipped' },
];

export default {
  id: 'session',
  name: 'Session Matrix',
  shortName: 'Matrix',
  icon: '▦',
  description: 'Ableton Live Venture x Stage clip launcher grid with live track meters',

  mount(root, bus, host) {
    let selectedCell = null; // { pillarId, stageKey }

    root.innerHTML = `
      <div class="ses-root">
        <!-- Mobile 1-Venture Selector Pills (< 840px) -->
        <div class="ses-mob-picker" id="ses-mob-picker"></div>

        <div class="ses-layout">
          <div class="ses-grid-wrap">
            <div class="ses-matrix" id="ses-matrix"></div>
            <div class="ses-meters" id="ses-meters"></div>
          </div>

          <aside class="ses-drawer" id="ses-drawer"></aside>
        </div>
      </div>
    `;

    const mobPickerEl = root.querySelector('#ses-mob-picker');
    const matrixEl = root.querySelector('#ses-matrix');
    const metersEl = root.querySelector('#ses-meters');
    const drawerEl = root.querySelector('#ses-drawer');

    function render() {
      const st = bus.state;
      const pillars = st.pillars.slice(0, 5);
      const pending = bus.getPendingCards();
      const focusPillar = bus.getPillar(st.selectedPillarId) || pillars[0];

      // Mobile Venture Pills
      mobPickerEl.innerHTML = pillars
        .map(
          (p) =>
            `<button type="button" class="ses-mpill ${p.id === focusPillar?.id ? 'active' : ''}" data-mp="${escapeHtml(p.id)}">${escapeHtml(p.shortName)}</button>`
        )
        .join('');
      for (const b of mobPickerEl.querySelectorAll('[data-mp]')) {
        b.addEventListener('click', () => {
          bus.selectPillar(b.dataset.mp);
          selectedCell = { pillarId: b.dataset.mp, stageKey: 'active' };
          render();
        });
      }

      // Desktop Matrix (Columns = Ventures, Rows = Stages) + Mobile single-column highlight
      const headerRow = `
        <div class="ses-row ses-row-head">
          <div class="ses-stage-lbl">STAGE</div>
          ${pillars
            .map(
              (p) => `
            <div class="ses-col-head ${p.id === focusPillar?.id ? 'mob-active' : ''}" style="border-top-color:${escapeHtml(p.darkColor || p.color)}">
              <strong>${escapeHtml(p.shortName)}</strong>
              <span>${p.progressPct}%</span>
            </div>`
            )
            .join('')}
        </div>
      `;

      const stageRows = MATRIX_STAGES.map((stage) => {
        const cells = pillars
          .map((p) => {
            const count = Number((p.stages || {})[stage.key] || 0);
            const hasApproval = stage.key === 'qa' && (p.bottleneck || pending.some((c) => c.pillar === p.id));
            const isPaused = p.paused;
            const isSelected = selectedCell && selectedCell.pillarId === p.id && selectedCell.stageKey === stage.key;
            let stateCls = 'idle';
            let badge = 'Hold';
            if (isPaused) {
              stateCls = 'paused';
              badge = 'Paused';
            } else if (hasApproval) {
              stateCls = 'approval';
              badge = '! APPROVAL';
            } else if (stage.key === 'shipped' && count > 0) {
              stateCls = 'done';
              badge = `OK (${count})`;
            } else if (count > 0) {
              stateCls = 'playing';
              badge = `RUN (${count})`;
            }
            const levelPct = isPaused ? 10 : hasApproval ? 92 : Math.min(100, Math.max(16, count * 24));
            return `
              <button type="button" class="ses-clip ${stateCls} ${isSelected ? 'selected' : ''} ${p.id === focusPillar?.id ? 'mob-active' : ''}" data-pid="${escapeHtml(p.id)}" data-stage="${stage.key}">
                <span class="ses-clip-top">${escapeHtml(badge)}</span>
                <span class="ses-clip-sub">${escapeHtml(p.branch || 'master')}</span>
                <span class="ses-clip-meter"><i style="width:${levelPct}%"></i></span>
              </button>
            `;
          })
          .join('');
        return `
          <div class="ses-row">
            <div class="ses-stage-lbl">${escapeHtml(stage.label)}</div>
            ${cells}
          </div>
        `;
      }).join('');

      matrixEl.innerHTML = headerRow + stageRows;

      for (const clip of matrixEl.querySelectorAll('.ses-clip')) {
        clip.addEventListener('click', () => {
          bus.selectPillar(clip.dataset.pid);
          selectedCell = { pillarId: clip.dataset.pid, stageKey: clip.dataset.stage };
          render();
        });
      }

      // Live Track Meters Strip
      metersEl.innerHTML = pillars
        .map((p) => {
          const approvalCount = pending.filter((c) => c.pillar === p.id).length;
          return `
            <div class="ses-meter-chip ${approvalCount > 0 ? 'approval' : ''}">
              <span>${escapeHtml(p.shortName.slice(0, 12))}</span>
              <strong>${approvalCount > 0 ? `${approvalCount} WAITING` : `${p.progressPct}%`}</strong>
            </div>
          `;
        })
        .join('');

      // Slide-Out Inspection Drawer
      const activePid = selectedCell?.pillarId || focusPillar?.id;
      const activeStage = selectedCell?.stageKey || 'active';
      const p = bus.getPillar(activePid) || pillars[0];
      const approval = pending.find((c) => c.pillar === p?.id);
      const stageLabel = (MATRIX_STAGES.find((s) => s.key === activeStage) || MATRIX_STAGES[1]).label;

      drawerEl.innerHTML = p
        ? `
          <div class="ses-drawer-head">
            <span class="tr-kicker">${escapeHtml(stageLabel)} CLIP</span>
            <h3>${escapeHtml(p.name)}</h3>
          </div>
          <p class="ses-drawer-desc">${escapeHtml(p.northStar || 'Live venture lane synced from Workshop Pulse.')}</p>
          <pre class="cmd-log-box">branch : ${escapeHtml(p.branch || 'master')}
commit : ${escapeHtml(p.sha || 'HEAD')}
dirty  : ${p.dirtyFiles || 0} files
status : ${p.paused ? 'PAUSED' : p.bottleneck ? 'HOLD / APPROVAL' : 'RUNNING'}</pre>
          <div class="ses-drawer-actions">
            <button type="button" class="btn ${p.paused ? 'btn-ok' : 'btn-ghost'}" id="ses-toggle-lane">${p.paused ? 'Resume Track' : 'Pause Track'}</button>
            <button type="button" class="btn btn-primary" id="ses-ask-steward">Steward Brief</button>
          </div>
          ${
            approval
              ? `<div class="col-inline-approval" style="margin-top:10px">
                  <strong>Approval: ${escapeHtml(approval.title)}</strong>
                  <div class="tr-card-actions" style="margin-top:8px">
                    <button type="button" class="btn btn-ok" id="ses-aprv">Approve</button>
                    <button type="button" class="btn btn-ghost" id="ses-defr">Defer</button>
                  </div>
                </div>`
              : ''
          }
        `
        : '';

      if (p) {
        drawerEl.querySelector('#ses-toggle-lane')?.addEventListener('click', () => {
          if (p.paused) bus.resumeLane(p.id);
          else bus.pauseLane(p.id);
        });
        drawerEl.querySelector('#ses-ask-steward')?.addEventListener('click', () => {
          host.activate('steward');
          bus.sendStewardMessage(`Summarize ${p.name} (${stageLabel} stage) and next steps.`);
        });
      }
      if (approval) {
        drawerEl.querySelector('#ses-aprv')?.addEventListener('click', () => bus.answerCard(approval.id, 'approved'));
        drawerEl.querySelector('#ses-defr')?.addEventListener('click', () => bus.answerCard(approval.id, 'deferred'));
      }
    }

    const unsub = bus.subscribe((_st, kind) => {
      if (kind !== 'tick') render();
    });
    render();
    return () => unsub();
  },
};
