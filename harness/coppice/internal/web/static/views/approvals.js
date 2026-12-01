// View 2: Approvals
// Exception-only decision cards across all conversations, wired to
// POST /api/ask/answer with action_digest and permanent-tier type-to-confirm.
// Plain Enter NEVER approves.

import { escapeHtml } from '../core/bus.js';

export default {
  id: 'approvals',
  name: 'Approvals',

  mount(root, bus, host) {
    let activeIdx = 0;
    let confirmText = '';
    let busy = false;

    root.innerHTML = `<div class="ap-view" id="ap-view"></div>`;
    const container = root.querySelector('#ap-view');

    function render() {
      const st = bus.state;
      const pending = st.approvals || [];
      const decided = st.decidedApprovals || [];

      if (activeIdx >= pending.length) {
        activeIdx = Math.max(0, pending.length - 1);
      }
      const current = pending[activeIdx] || null;

      if (pending.length === 0) {
        container.innerHTML = `
          <div class="ap-grid">
            <section>
              <div class="ap-head">
                <h1>Approvals</h1>
                <span class="status-pill state-idle">All clear</span>
              </div>
              <div class="empty-state">
                <h2>No pending approvals</h2>
                <p class="muted-text">All running conversations are clear. When Warden blocks a command for review, it will appear here and inline in Workbench.</p>
                <div class="ap-actions">
                  <button type="button" class="btn btn-primary" id="ap-go-wb">Open Workbench</button>
                  <button type="button" class="btn btn-ghost" id="ap-go-fleet">Inspect Fleet</button>
                </div>
              </div>
            </section>
            <aside class="ap-side-panel">
              <div class="ap-side-title">Decided this session (${decided.length})</div>
              ${
                decided.length === 0
                  ? `<div class="muted-text">No decisions recorded yet.</div>`
                  : decided
                      .map(
                        (d) => `
                      <div class="ap-resolved-row">
                        <span>${escapeHtml(d.title)}: ${escapeHtml(d.summary)}</span>
                        <span class="status-pill ${d.decision === 'allow' ? 'state-working' : 'state-failed'}">${escapeHtml(d.decision === 'allow' ? 'Approved' : 'Denied')}</span>
                      </div>`,
                      )
                      .join('')
              }
            </aside>
          </div>
        `;
        container.querySelector('#ap-go-wb')?.addEventListener('click', () => host.activate('workbench'));
        container.querySelector('#ap-go-fleet')?.addEventListener('click', () => host.activate('fleet'));
        return;
      }

      const isPerm = current.tier === 'permanent';
      const titleName = current.conversation_title || current.conversation_id;
      const preview = current.diff || current.command || current.summary || 'No command preview attached.';
      const canApprove = !busy && (!isPerm || confirmText.trim() === titleName);

      container.innerHTML = `
        <div class="ap-grid">
          <section>
            <div class="ap-head">
              <h1>${pending.length} Approval${pending.length === 1 ? '' : 's'} Waiting</h1>
              <div class="ap-pager">
                <button type="button" class="btn btn-ghost btn-sm" id="ap-prev" ${pending.length <= 1 ? 'disabled' : ''}>Prev</button>
                <span>${activeIdx + 1} / ${pending.length}</span>
                <button type="button" class="btn btn-ghost btn-sm" id="ap-next" ${pending.length <= 1 ? 'disabled' : ''}>Next</button>
              </div>
            </div>

            <article class="ap-card ${isPerm ? 'permanent' : ''}">
              <div class="ap-card-top">
                <span class="status-pill ${isPerm ? 'state-failed' : 'state-needs_you'}">
                  ${isPerm ? 'Permanent action' : 'Undoable action'}
                </span>
                <span class="fl-mono">${escapeHtml(current.workspace)} · ${escapeHtml(current.agent)}</span>
              </div>
              <h2>${escapeHtml(current.conversation_title || current.conversation_id)}</h2>
              <p class="muted-text">${escapeHtml(current.summary || 'Warden paused this tool call for operator review.')}</p>
              <pre class="ap-code">${escapeHtml(preview)}</pre>
              <div class="ap-meta-row">
                <span>Tool: <strong>${escapeHtml(current.tool || 'Command')}</strong></span>
                <span>Digest: <code>${escapeHtml(current.action_digest || 'live')}</code></span>
                <span>Shortcuts: <code>Y</code> approve undoable · <code>D</code> deny</span>
              </div>
              ${
                isPerm
                  ? `<div>
                       <label class="field-label" for="ap-confirm-input">Type <strong>${escapeHtml(titleName)}</strong> to confirm permanent approval</label>
                       <input id="ap-confirm-input" class="text-input" type="text" value="${escapeHtml(confirmText)}" placeholder="${escapeHtml(titleName)}">
                     </div>`
                  : ''
              }
              <div class="ap-actions">
                <button type="button" class="btn btn-approve" id="ap-allow-once" ${canApprove ? '' : 'disabled'}>Approve once</button>
                ${
                  isPerm
                    ? ''
                    : `<button type="button" class="btn btn-ghost" id="ap-allow-task" ${busy ? 'disabled' : ''}>Approve for task</button>`
                }
                <button type="button" class="btn btn-danger" id="ap-deny" ${busy ? 'disabled' : ''}>Deny</button>
                <button type="button" class="btn btn-ghost" id="ap-open-wb">Open in Workbench</button>
              </div>
            </article>
          </section>

          <aside class="ap-side-panel">
            <div class="ap-side-title">Queue (${pending.length})</div>
            <div class="ap-queue-list">
              ${pending
                .map(
                  (ap, i) => `
                <button type="button" class="ap-queue-row ${i === activeIdx ? 'active' : ''}" data-ap-idx="${i}">
                  <strong>${escapeHtml(ap.conversation_title || ap.conversation_id)}</strong>
                  <span class="muted-text">${escapeHtml(ap.tool || 'Tool')}: ${escapeHtml(ap.summary || ap.command || '')}</span>
                </button>`,
                )
                .join('')}
            </div>

            <div class="ap-side-title">Decided this session (${decided.length})</div>
            ${
              decided.length === 0
                ? `<div class="muted-text">No decisions yet.</div>`
                : decided
                    .map(
                      (d) => `
                    <div class="ap-resolved-row">
                      <span>${escapeHtml(d.title)}</span>
                      <span class="status-pill ${d.decision === 'allow' ? 'state-working' : 'state-failed'}">${escapeHtml(d.decision === 'allow' ? 'Approved' : 'Denied')}</span>
                    </div>`,
                    )
                    .join('')
            }
          </aside>
        </div>
      `;

      container.querySelector('#ap-prev')?.addEventListener('click', () => {
        activeIdx = (activeIdx - 1 + pending.length) % pending.length;
        confirmText = '';
        render();
      });
      container.querySelector('#ap-next')?.addEventListener('click', () => {
        activeIdx = (activeIdx + 1) % pending.length;
        confirmText = '';
        render();
      });

      for (const btn of container.querySelectorAll('[data-ap-idx]')) {
        btn.addEventListener('click', () => {
          activeIdx = Number(btn.dataset.apIdx);
          confirmText = '';
          render();
        });
      }

      const confirmInput = container.querySelector('#ap-confirm-input');
      const allowOnceBtn = container.querySelector('#ap-allow-once');
      if (confirmInput) {
        confirmInput.addEventListener('input', () => {
          confirmText = confirmInput.value;
          if (allowOnceBtn) {
            allowOnceBtn.disabled = busy || confirmText.trim() !== titleName;
          }
        });
        confirmInput.addEventListener('keydown', (e) => {
          if (e.key === 'Enter') e.preventDefault();
        });
      }

      allowOnceBtn?.addEventListener('click', async () => {
        busy = true;
        render();
        const res = await bus.answerApproval(current, 'allow', {
          scope: 'once',
          confirm: isPerm ? confirmText.trim() : '',
        });
        busy = false;
        if (res.ok) confirmText = '';
        render();
      });

      container.querySelector('#ap-allow-task')?.addEventListener('click', async () => {
        busy = true;
        render();
        await bus.answerApproval(current, 'allow', { scope: 'task' });
        busy = false;
        render();
      });

      container.querySelector('#ap-deny')?.addEventListener('click', async () => {
        busy = true;
        render();
        await bus.answerApproval(current, 'deny', { scope: 'once' });
        busy = false;
        confirmText = '';
        render();
      });

      container.querySelector('#ap-open-wb')?.addEventListener('click', () => {
        host.openConversation(current.conversation_id);
      });
    }

    const unsub = bus.subscribe(() => render());
    render();
    return () => unsub();
  },

  onKey(e, bus) {
    const pending = bus.state.approvals || [];
    if (pending.length === 0) return false;
    const first = pending[0];
    if ((e.key === 'y' || e.key === 'Y') && first.tier !== 'permanent') {
      e.preventDefault();
      bus.answerApproval(first, 'allow', { scope: 'once' });
      return true;
    }
    if (e.key === 'd' || e.key === 'D') {
      e.preventDefault();
      bus.answerApproval(first, 'deny', { scope: 'once' });
      return true;
    }
    return false;
  },
};
