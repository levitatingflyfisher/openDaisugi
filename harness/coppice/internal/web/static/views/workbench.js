// View 1 (Default): Workbench
// Enforces 1 Conversation = 1 Full-Height Viewport with collapsible left
// Conversation List (Needs You, Active, Recent), live PTY grid.js or
// structured transcript, inline Approval banner directly above composer
// (plain Enter NEVER approves), and per-conversation draft persistence.

import { escapeHtml, formatAge, stateLabel } from '../core/bus.js';
import { drawGrid, gridToText } from '../core/grid.js';
import { attachMediaTray, renderAttachmentStripHtml } from '../core/media_tray.js';

export function groupConversations(conversations) {
  const needs = [];
  const active = [];
  const recent = [];
  for (const c of conversations || []) {
    if (c.state === 'needs_you') needs.push(c);
    else if (c.state === 'working') active.push(c);
    else recent.push(c);
  }
  return { needs, active, recent };
}

export default {
  id: 'workbench',
  name: 'Workbench',

  mount(root, bus, host) {
    let listOpen = typeof window === 'undefined' ? true : window.innerWidth >= 840;
    let newFormOpen = false;
    let confirmDraft = '';
    let lastRenderedConvId = '';
    let pendingBusy = false;

    root.innerHTML = `
      <div class="wb-layout ${listOpen ? '' : 'list-collapsed'}" id="wb-layout">
        <aside class="wb-sidebar" aria-label="Conversations">
          <div class="wb-sidebar-head">
            <span class="wb-sidebar-title">Conversations</span>
            <button type="button" class="btn btn-primary btn-sm" id="wb-new-toggle">Start conversation</button>
          </div>
          <form class="wb-new-form" id="wb-new-form" hidden>
            <label class="field-label" for="wb-new-title">Title</label>
            <input id="wb-new-title" class="text-input" type="text" placeholder="e.g. auth-fix" required>
            <label class="field-label" for="wb-new-agent">Agent</label>
            <select id="wb-new-agent" class="select-input">
              <option value="auto">auto</option>
              <option value="claude">claude</option>
              <option value="codex">codex</option>
              <option value="opencode">opencode</option>
              <option value="sprig">sprig</option>
              <option value="pi">pi</option>
              <option value="agy">agy</option>
              <option value="shell">shell</option>
            </select>
            <label class="field-label" for="wb-new-ws">Workspace path</label>
            <input id="wb-new-ws" class="text-input" type="text" placeholder="optional directory path">
            <div class="form-error" id="wb-new-error" hidden></div>
            <div class="modal-actions">
              <button type="button" class="btn btn-ghost btn-sm" id="wb-new-cancel">Cancel</button>
              <button type="submit" class="btn btn-primary btn-sm" id="wb-new-submit">Create</button>
            </div>
          </form>
          <div class="wb-list-scroll" id="wb-list"></div>
        </aside>

        <section class="wb-main" aria-label="Active conversation">
          <div class="wb-conv-header" id="wb-header"></div>
          <div class="wb-stream" id="wb-stream"></div>
          <div id="wb-approval-slot"></div>
          <form class="wb-composer" id="wb-composer">
            <div id="wb-media-tray" hidden></div>
            <div class="wb-composer-row">
              <button type="button" class="btn btn-ghost mt-attach-btn" id="wb-attach-btn" title="Attach image or file" aria-label="Attach image or file">+</button>
              <textarea
                id="wb-input"
                class="textarea-input wb-composer-input"
                rows="2"
                placeholder="Message agent... (Paste image with Ctrl+V, Enter to send, Shift+Enter for newline)"
              ></textarea>
              <button type="submit" class="btn btn-primary" id="wb-send-btn">Send</button>
            </div>
            <div class="wb-composer-foot">
              <span id="wb-composer-hint">Enter sends message · Ctrl+V pastes image · Plain Enter never approves commands</span>
              <span id="wb-ws-indicator"></span>
            </div>
          </form>
        </section>
      </div>
    `;

    const layoutEl = root.querySelector('#wb-layout');
    const listEl = root.querySelector('#wb-list');
    const headerEl = root.querySelector('#wb-header');
    const streamEl = root.querySelector('#wb-stream');
    const approvalSlot = root.querySelector('#wb-approval-slot');
    const composerForm = root.querySelector('#wb-composer');
    const mediaTraySlot = root.querySelector('#wb-media-tray');
    const attachBtn = root.querySelector('#wb-attach-btn');
    const inputEl = root.querySelector('#wb-input');
    const sendBtn = root.querySelector('#wb-send-btn');

    const mediaTray = attachMediaTray({
      formEl: composerForm,
      inputEl,
      traySlotEl: mediaTraySlot,
      attachBtnEl: attachBtn,
      onError: (msg) => bus.toast(msg, 'error'),
    });
    const hintEl = root.querySelector('#wb-composer-hint');
    const wsIndEl = root.querySelector('#wb-ws-indicator');
    const newToggle = root.querySelector('#wb-new-toggle');
    const newForm = root.querySelector('#wb-new-form');
    const newCancel = root.querySelector('#wb-new-cancel');
    const newSubmit = root.querySelector('#wb-new-submit');
    const newErrEl = root.querySelector('#wb-new-error');

    function setNewError(msg) {
      if (!newErrEl) return;
      const clean = String(msg || '').trim();
      newErrEl.textContent = clean;
      newErrEl.hidden = clean === '';
    }

    function setListOpen(open) {
      listOpen = Boolean(open);
      layoutEl.classList.toggle('list-collapsed', !listOpen);
    }

    newToggle.addEventListener('click', () => {
      newFormOpen = !newFormOpen;
      newForm.hidden = !newFormOpen;
      setNewError('');
      if (newFormOpen) {
        root.querySelector('#wb-new-title')?.focus();
      }
    });

    newCancel.addEventListener('click', () => {
      newFormOpen = false;
      newForm.hidden = true;
      setNewError('');
    });

    newForm.addEventListener('submit', async (e) => {
      e.preventDefault();
      setNewError('');
      const title = root.querySelector('#wb-new-title').value;
      const agent = root.querySelector('#wb-new-agent').value;
      const workspace = root.querySelector('#wb-new-ws').value;
      if (newSubmit) newSubmit.disabled = true;
      const res = await bus.createConversation({ title, agent, workspace });
      if (newSubmit) newSubmit.disabled = false;
      if (!res?.ok) {
        setNewError(res?.error || 'Could not start conversation.');
        return;
      }
      newForm.reset();
      newFormOpen = false;
      newForm.hidden = true;
    });

    inputEl.addEventListener('input', () => {
      const activeId = bus.state.activeConversationId;
      if (activeId) {
        bus.setDraft(activeId, inputEl.value);
      }
    });

    // Plain Enter sends a chat message and NEVER approves a pending approval.
    inputEl.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && !e.shiftKey) {
        e.preventDefault();
        composerForm.requestSubmit();
      }
    });

    composerForm.addEventListener('submit', async (e) => {
      e.preventDefault();
      const activeId = bus.state.activeConversationId;
      const text = inputEl.value.trim();
      const handles = mediaTray.getHandles();
      if (!activeId || (!text && handles.length === 0)) return;
      if (mediaTray.hasPending()) {
        bus.toast('Wait for image upload to finish before sending.', 'info');
        return;
      }
      inputEl.value = '';
      const res = await bus.sendPrompt(activeId, text, handles);
      if (res?.ok) {
        mediaTray.clear();
      } else {
        inputEl.value = text;
      }
      inputEl.focus();
    });

    function renderGroup(label, items, cls = '') {
      if (items.length === 0) return '';
      return `
        <div class="wb-group">
          <div class="wb-group-label ${cls}">
            <span>${escapeHtml(label)}</span>
            <span>${items.length}</span>
          </div>
          <div class="wb-group-items">
            ${items
              .map((c) => {
                const isActive = c.id === bus.state.activeConversationId;
                const hasDraft = bus.getDraft(c.id).trim().length > 0;
                return `
                  <button
                    type="button"
                    class="wb-conv-item ${isActive ? 'active' : ''} ${c.state === 'needs_you' ? 'needs' : ''}"
                    data-conv-id="${escapeHtml(c.id)}"
                  >
                    <div class="wb-conv-top">
                      <span class="wb-conv-title">${escapeHtml(c.title)}</span>
                      <span class="status-pill state-${escapeHtml(c.state)}">${escapeHtml(stateLabel(c.state))}</span>
                    </div>
                    <div class="wb-conv-meta">
                      <span class="wb-conv-ws">${escapeHtml(c.workspace)} · ${escapeHtml(c.agent)}</span>
                      <span>${hasDraft ? '<span class="wb-draft-dot">draft</span>' : escapeHtml(formatAge(c.age_sec))}</span>
                    </div>
                  </button>`;
              })
              .join('')}
          </div>
        </div>
      `;
    }

    function renderApprovalBanner(conv) {
      const ap = conv?.pending_approval;
      if (!ap) {
        approvalSlot.innerHTML = '';
        confirmDraft = '';
        return;
      }
      const isPerm = ap.tier === 'permanent';
      const titleName = conv.title || conv.id;
      const preview = ap.diff || ap.command || ap.summary || 'Pending command';
      const canApprove = !pendingBusy && (!isPerm || confirmDraft.trim() === titleName);

      approvalSlot.innerHTML = `
        <div class="wb-inline-approval ${isPerm ? 'permanent' : ''}" role="region" aria-label="Pending approval">
          <div class="wb-ap-head">
            <span class="wb-ap-kicker">${isPerm ? 'Permanent approval required' : 'Approval needed'} · ${escapeHtml(ap.tool || 'Tool')}</span>
            <span class="wb-ap-note">Use buttons below (Enter never approves)</span>
          </div>
          <div>${escapeHtml(ap.summary || 'Agent requested permission to run an action.')}</div>
          <pre class="wb-ap-cmd">${escapeHtml(preview)}</pre>
          <div class="wb-ap-actions">
            ${
              isPerm
                ? `<input
                     type="text"
                     id="wb-ap-confirm"
                     class="text-input wb-ap-confirm"
                     placeholder="Type ${escapeHtml(titleName)} to allow"
                     value="${escapeHtml(confirmDraft)}"
                   >`
                : ''
            }
            <button type="button" class="btn btn-approve" id="wb-ap-allow" ${canApprove ? '' : 'disabled'}>Approve command</button>
            <button type="button" class="btn btn-danger" id="wb-ap-deny" ${pendingBusy ? 'disabled' : ''}>Deny</button>
            <button type="button" class="btn btn-ghost btn-sm" id="wb-ap-queue">Open Approvals</button>
          </div>
        </div>
      `;

      const confirmInput = approvalSlot.querySelector('#wb-ap-confirm');
      const allowBtn = approvalSlot.querySelector('#wb-ap-allow');
      const denyBtn = approvalSlot.querySelector('#wb-ap-deny');
      const queueBtn = approvalSlot.querySelector('#wb-ap-queue');

      if (confirmInput) {
        confirmInput.addEventListener('input', () => {
          confirmDraft = confirmInput.value;
          if (allowBtn) {
            allowBtn.disabled = pendingBusy || confirmDraft.trim() !== titleName;
          }
        });
        confirmInput.addEventListener('keydown', (e) => {
          if (e.key === 'Enter') {
            e.preventDefault();
          }
        });
      }

      allowBtn?.addEventListener('click', async () => {
        pendingBusy = true;
        render();
        const res = await bus.answerApproval(ap, 'allow', {
          scope: 'once',
          confirm: isPerm ? confirmDraft.trim() : '',
        });
        pendingBusy = false;
        if (res.ok) confirmDraft = '';
        render();
      });

      denyBtn?.addEventListener('click', async () => {
        pendingBusy = true;
        render();
        await bus.answerApproval(ap, 'deny', { scope: 'once' });
        pendingBusy = false;
        confirmDraft = '';
        render();
      });

      queueBtn?.addEventListener('click', () => host.activate('approvals'));
    }

    function renderStream(conv) {
      if (!conv) {
        const offlineNotice =
          !bus.state.serverOnline && bus.state.serverError
            ? `<div class="form-error">${escapeHtml(bus.state.serverError)}</div>`
            : '';
        streamEl.innerHTML = `
          <div class="empty-state">
            <h2>No conversations running</h2>
            ${offlineNotice}
            <p class="muted-text">Start a conversation from the left sidebar or run <code>sprig chat</code> in your workspace to see it live here.</p>
            <button type="button" class="btn btn-primary" id="wb-empty-start">Start conversation</button>
          </div>
        `;
        streamEl.querySelector('#wb-empty-start')?.addEventListener('click', () => {
          setListOpen(true);
          newFormOpen = true;
          newForm.hidden = false;
          setNewError('');
          root.querySelector('#wb-new-title')?.focus();
        });
        return;
      }

      const grid = bus.state.grids[conv.id];
      if (grid) {
        let wrap = streamEl.querySelector('.wb-pty-wrap');
        if (!wrap) {
          streamEl.innerHTML = `
            <div class="wb-pty-wrap">
              <canvas class="wb-pty-canvas" id="wb-pty-canvas"></canvas>
              <pre class="sr-only" id="wb-pty-mirror"></pre>
            </div>
          `;
          wrap = streamEl.querySelector('.wb-pty-wrap');
        }
        const canvas = wrap.querySelector('#wb-pty-canvas');
        const mirror = wrap.querySelector('#wb-pty-mirror');
        const ctx = canvas?.getContext('2d');
        if (ctx) {
          drawGrid(ctx, grid, { w: 8, h: 16, font: 13, dpr: window.devicePixelRatio || 1 });
        }
        if (mirror) {
          mirror.textContent = gridToText(grid);
        }
        return;
      }

      const baseTurns = Array.isArray(conv.transcript) ? conv.transcript : [];
      const localTurns = Array.isArray(bus.state.localTranscripts[conv.id])
        ? bus.state.localTranscripts[conv.id]
        : [];
      const turns = [...baseTurns, ...localTurns];

      if (turns.length === 0) {
        const msg = conv.last_message || 'Session is ready. Send a message below to talk to this agent.';
        streamEl.innerHTML = `
          <article class="wb-turn role-system">
            <div class="wb-turn-head">
              <strong>${escapeHtml(conv.agent)}</strong>
              <span>${escapeHtml(conv.workspace)}</span>
            </div>
            <div class="wb-turn-body">${escapeHtml(msg)}</div>
          </article>
        `;
        return;
      }

      streamEl.innerHTML = turns
        .map((t) => {
          const role = t.role === 'operator' || t.role === 'user' ? 'operator' : t.role === 'system' ? 'system' : 'agent';
          const who = role === 'operator' ? 'You' : role === 'system' ? 'System' : conv.agent;
          return `
            <article class="wb-turn role-${role}">
              <div class="wb-turn-head">
                <strong>${escapeHtml(who)}</strong>
                <span>${escapeHtml(t.at || '')}</span>
              </div>
              ${t.text ? `<div class="wb-turn-body">${escapeHtml(t.text)}</div>` : ''}
              ${renderAttachmentStripHtml(t.attachments)}
            </article>
          `;
        })
        .join('');
      streamEl.scrollTop = streamEl.scrollHeight;
    }

    function render(kind = 'state') {
      const st = bus.state;
      const groups = groupConversations(st.conversations);
      const activeConv = st.conversations.find((c) => c.id === st.activeConversationId) || null;

      if (kind === 'frame' && activeConv && st.grids[activeConv.id]) {
        renderStream(activeConv);
        return;
      }

      // Sidebar list
      if (st.conversations.length === 0) {
        listEl.innerHTML = `<div class="muted-text">No active conversations yet.</div>`;
      } else {
        listEl.innerHTML =
          renderGroup('Needs You', groups.needs, 'needs') +
          renderGroup('Active', groups.active) +
          renderGroup('Recent', groups.recent);
      }

      for (const btn of listEl.querySelectorAll('[data-conv-id]')) {
        btn.addEventListener('click', () => {
          bus.selectConversation(btn.dataset.convId);
          if (window.innerWidth < 840) {
            setListOpen(false);
          }
        });
      }

      // Active header
      if (activeConv) {
        headerEl.innerHTML = `
          <div class="wb-conv-header-left">
            <button type="button" class="btn btn-ghost btn-sm" id="wb-list-toggle" aria-expanded="${listOpen ? 'true' : 'false'}">
              ${listOpen ? 'Hide list' : 'Conversations'}
            </button>
            <div class="wb-conv-heading">
              <h1>${escapeHtml(activeConv.title)}</h1>
              <div class="wb-conv-sub">
                <span>${escapeHtml(activeConv.workspace)}</span>
                <span>·</span>
                <span>Agent: ${escapeHtml(activeConv.agent)}</span>
                <span>·</span>
                <span>Warden: ${escapeHtml(activeConv.warden || 'enforce')}</span>
                <span>·</span>
                <span>Context: ${Number(activeConv.context_pct || 0)}%</span>
              </div>
            </div>
          </div>
          <div class="wb-conv-header-right">
            <span class="status-pill state-${escapeHtml(activeConv.state)}">${escapeHtml(stateLabel(activeConv.state))}</span>
          </div>
        `;
      } else {
        headerEl.innerHTML = `
          <div class="wb-conv-header-left">
            <button type="button" class="btn btn-ghost btn-sm" id="wb-list-toggle" aria-expanded="${listOpen ? 'true' : 'false'}">
              ${listOpen ? 'Hide list' : 'Conversations'}
            </button>
            <div class="wb-conv-heading">
              <h1>Workbench</h1>
              <div class="wb-conv-sub"><span>1 conversation = 1 viewport</span></div>
            </div>
          </div>
        `;
      }

      headerEl.querySelector('#wb-list-toggle')?.addEventListener('click', () => {
        setListOpen(!listOpen);
        render();
      });

      renderStream(activeConv);
      renderApprovalBanner(activeConv);

      // Sync draft input only when switching active conversation
      const curId = activeConv ? activeConv.id : '';
      if (curId !== lastRenderedConvId) {
        lastRenderedConvId = curId;
        inputEl.value = curId ? bus.getDraft(curId) : '';
      }
      inputEl.disabled = !activeConv;
      sendBtn.disabled = !activeConv;
      if (attachBtn) attachBtn.disabled = !activeConv;
      inputEl.placeholder = activeConv
        ? `Message ${activeConv.title}... (Enter to send, Shift+Enter for newline)`
        : 'Select or start a conversation to send a message';

      if (activeConv?.pending_approval) {
        hintEl.textContent = 'Approval pending above · Use Approve command or Deny (Enter never approves)';
      } else {
        hintEl.textContent = 'Enter sends message · Shift+Enter newline · Plain Enter never approves commands';
      }
      wsIndEl.textContent = st.wsConnected ? 'Live' : st.serverOnline ? 'Polling' : 'Offline';
    }

    const unsub = bus.subscribe((_st, kind) => render(kind));
    render();
    return () => {
      mediaTray.destroy();
      unsub();
    };
  },
};
