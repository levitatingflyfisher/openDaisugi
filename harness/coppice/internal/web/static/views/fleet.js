// View 4: Fleet
// High data-ink Stephen Few operational table:
// Conversation | Workspace | Agent | State | Age | Pending Approval | Context %
// Clicking any row opens that conversation in Workbench.

import { escapeHtml, formatAge, stateLabel } from '../core/bus.js';

const STATE_ORDER = { needs_you: 0, failed: 1, working: 2, idle: 3, done: 4 };

export function filterAndSortConversations(conversations, { filter = 'all', query = '', sortBy = 'state' } = {}) {
  const q = String(query || '').trim().toLowerCase();
  const list = (conversations || []).filter((c) => {
    if (filter === 'needs_you' && c.state !== 'needs_you') return false;
    if (filter === 'working' && c.state !== 'working') return false;
    if (filter === 'idle' && c.state !== 'idle' && c.state !== 'done') return false;
    if (!q) return true;
    return (
      String(c.title || '').toLowerCase().includes(q) ||
      String(c.workspace || '').toLowerCase().includes(q) ||
      String(c.agent || '').toLowerCase().includes(q)
    );
  });

  return [...list].sort((a, b) => {
    switch (sortBy) {
      case 'workspace':
        return String(a.workspace || '').localeCompare(String(b.workspace || ''));
      case 'context':
        return Number(b.context_pct || 0) - Number(a.context_pct || 0);
      case 'age':
        return Number(a.age_sec || 0) - Number(b.age_sec || 0);
      case 'title':
        return String(a.title || '').localeCompare(String(b.title || ''));
      default: {
        const da = STATE_ORDER[a.state] ?? 9;
        const db = STATE_ORDER[b.state] ?? 9;
        if (da !== db) return da - db;
        return String(a.title || '').localeCompare(String(b.title || ''));
      }
    }
  });
}

function formatUptime(sec) {
  const s = Number(sec || 0);
  if (s <= 0) return '-';
  const d = Math.floor(s / 86400);
  const h = Math.floor((s % 86400) / 3600);
  if (d > 0) return `${d}d ${h}h`;
  const m = Math.floor((s % 3600) / 60);
  return h > 0 ? `${h}h ${m}m` : `${m}m`;
}

export default {
  id: 'fleet',
  name: 'Fleet',

  mount(root, bus, host) {
    let filter = 'all';
    let query = '';
    let sortBy = 'state';

    root.innerHTML = `
      <div class="fl-view">
        <div class="fl-container">
          <div class="fl-host-strip" id="fl-host"></div>
          <div class="fl-toolbar">
            <div class="fl-filters" role="group" aria-label="Filter conversations">
              <button type="button" class="fl-chip active" data-fl-filter="all">All</button>
              <button type="button" class="fl-chip" data-fl-filter="needs_you">Needs you</button>
              <button type="button" class="fl-chip" data-fl-filter="working">Working</button>
              <button type="button" class="fl-chip" data-fl-filter="idle">Idle / Done</button>
            </div>
            <input type="search" id="fl-search" class="text-input fl-search" placeholder="Filter by conversation, workspace, agent...">
          </div>
          <div class="fl-table-wrap" id="fl-table-wrap"></div>
        </div>
      </div>
    `;

    const hostEl = root.querySelector('#fl-host');
    const wrapEl = root.querySelector('#fl-table-wrap');
    const searchEl = root.querySelector('#fl-search');

    for (const chip of root.querySelectorAll('[data-fl-filter]')) {
      chip.addEventListener('click', () => {
        filter = chip.dataset.flFilter;
        for (const c of root.querySelectorAll('[data-fl-filter]')) {
          c.classList.toggle('active', c === chip);
        }
        render();
      });
    }

    searchEl.addEventListener('input', () => {
      query = searchEl.value;
      render();
    });

    function render() {
      const st = bus.state;
      const hh = st.hostHealth || {};
      const rows = filterAndSortConversations(st.conversations, { filter, query, sortBy });
      const needsCount = st.conversations.filter((c) => c.state === 'needs_you').length;
      const workingCount = st.conversations.filter((c) => c.state === 'working').length;

      hostEl.innerHTML = `
        <div>
          <strong>${escapeHtml(st.hostname || 'localhost')}</strong>
          <span class="muted-text"> · ${st.conversations.length} conversations (${workingCount} working, ${needsCount} need you)</span>
        </div>
        <div class="fl-host-metrics">
          <span>Load <strong>${Number(hh.load_1 || 0).toFixed(2)}</strong></span>
          <span>RAM <strong>${Number(hh.mem_used_pct || 0)}%</strong></span>
          <span>Disk free <strong>${Number(hh.disk_free_gb || 0).toFixed(1)} GB</strong></span>
          <span>Uptime <strong>${escapeHtml(formatUptime(hh.uptime_sec))}</strong></span>
        </div>
      `;

      if (rows.length === 0) {
        wrapEl.innerHTML = `
          <div class="empty-state">
            <h3>No matching conversations</h3>
            <p class="muted-text">Adjust the filter or open Workbench to start a conversation.</p>
          </div>
        `;
        return;
      }

      wrapEl.innerHTML = `
        <table class="fl-table">
          <thead>
            <tr>
              <th><button type="button" class="fl-sort-btn" data-sort="title">Conversation</button></th>
              <th><button type="button" class="fl-sort-btn" data-sort="workspace">Workspace</button></th>
              <th>Agent</th>
              <th><button type="button" class="fl-sort-btn" data-sort="state">State</button></th>
              <th><button type="button" class="fl-sort-btn" data-sort="age">Age</button></th>
              <th>Pending Approval</th>
              <th><button type="button" class="fl-sort-btn" data-sort="context">Context %</button></th>
            </tr>
          </thead>
          <tbody>
            ${rows
              .map((c) => {
                const ctx = Math.max(0, Math.min(100, Number(c.context_pct || 0)));
                const apText = c.pending_approval
                  ? `${c.pending_approval.tool || 'Tool'}: ${c.pending_approval.summary || 'review'}`
                  : '-';
                return `
                  <tr class="row-${escapeHtml(c.state)}" data-fl-conv="${escapeHtml(c.id)}" tabindex="0">
                    <td data-label="Conversation"><strong>${escapeHtml(c.title)}</strong></td>
                    <td data-label="Workspace" class="fl-mono">${escapeHtml(c.workspace)}</td>
                    <td data-label="Agent" class="fl-mono">${escapeHtml(c.agent)}</td>
                    <td data-label="State"><span class="status-pill state-${escapeHtml(c.state)}">${escapeHtml(stateLabel(c.state))}</span></td>
                    <td data-label="Age" class="fl-mono">${escapeHtml(formatAge(c.age_sec))}</td>
                    <td data-label="Pending Approval">${escapeHtml(apText)}</td>
                    <td data-label="Context %">
                      <div class="fl-ctx-cell">
                        <progress class="fl-ctx-bar ${ctx >= 80 ? 'high' : ''}" max="100" value="${ctx}"></progress>
                        <span>${ctx}%</span>
                      </div>
                    </td>
                  </tr>
                `;
              })
              .join('')}
          </tbody>
        </table>
      `;

      for (const btn of wrapEl.querySelectorAll('[data-sort]')) {
        btn.addEventListener('click', () => {
          sortBy = btn.dataset.sort;
          render();
        });
      }

      for (const tr of wrapEl.querySelectorAll('[data-fl-conv]')) {
        const open = () => host.openConversation(tr.dataset.flConv);
        tr.addEventListener('click', open);
        tr.addEventListener('keydown', (e) => {
          if (e.key === 'Enter' || e.key === ' ') {
            e.preventDefault();
            open();
          }
        });
      }
    }

    const unsub = bus.subscribe(() => render());
    render();
    return () => unsub();
  },
};
