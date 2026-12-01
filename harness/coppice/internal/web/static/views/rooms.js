// View 3: Rooms (Willow Shared Rooms)
// Room sidebar with 120ms coyote-time hover preview, causal branch feed,
// optimistic posting, [Expand full blob], 1-click Sync, and unsent-draft guard.

import { escapeHtml } from '../core/bus.js';
import {
  attachMediaTray,
  extractEventAttachments,
  renderAttachmentStripHtml,
} from '../core/media_tray.js';

export const COYOTE_TIME_MS = 120;

export function formatSyncBadge(autoSync, lastSyncAt, nowMs = Date.now()) {
  if (!autoSync) return '';
  const ts = Number(lastSyncAt || 0);
  if (!Number.isFinite(ts) || ts <= 0) return 'Auto-sync on · pending';
  const diffSec = Math.max(0, Math.floor((nowMs - ts) / 1000));
  if (diffSec < 60) return `Auto-sync on · ${diffSec}s ago`;
  if (diffSec < 3600) return `Auto-sync on · ${Math.floor(diffSec / 60)}m ago`;
  return `Auto-sync on · ${Math.floor(diffSec / 3600)}h ago`;
}

export function formatRelativeTime(hlcMs, nowMs = Date.now()) {
  const ts = Number(hlcMs || 0);
  if (!Number.isFinite(ts) || ts <= 0) return 'new';
  const diffSec = Math.max(0, Math.floor((nowMs - ts) / 1000));
  if (diffSec < 45) return 'just now';
  if (diffSec < 3600) return `${Math.floor(diffSec / 60)}m ago`;
  if (diffSec < 86400) return `${Math.floor(diffSec / 3600)}h ago`;
  return `${Math.floor(diffSec / 86400)}d ago`;
}

function formatBytes(n) {
  const num = Number(n || 0);
  if (num >= 1024 * 1024) return `${(num / (1024 * 1024)).toFixed(1)} MiB`;
  if (num >= 1024) return `${(num / 1024).toFixed(1)} KiB`;
  return `${num} B`;
}

function shortHash(h, n = 8) {
  const s = String(h || '');
  return s.length > n ? s.slice(0, n) : s;
}

export default {
  id: 'rooms',
  name: 'Rooms',

  mount(root, bus) {
    let newOpen = false;
    let guardedSwitchTarget = '';
    let lastRoomRendered = '';

    root.innerHTML = `
      <div class="rm-layout">
        <aside class="rm-sidebar" aria-label="Shared rooms">
          <div class="rm-sidebar-head">
            <span class="wb-sidebar-title">Rooms</span>
            <div class="topbar-right">
              <button type="button" class="btn btn-ghost btn-sm" id="rm-refresh">Refresh</button>
              <button type="button" class="btn btn-primary btn-sm" id="rm-new-btn">+ Room</button>
            </div>
          </div>
          <form class="rm-new-row" id="rm-new-form" hidden>
            <input id="rm-new-name" class="text-input" type="text" placeholder="room-name" required>
            <button type="submit" class="btn btn-primary btn-sm">Create</button>
          </form>
          <div class="rm-list" id="rm-list"></div>
        </aside>

        <section class="rm-main" aria-label="Room causal feed">
          <div class="rm-detail-head" id="rm-head"></div>
          <div id="rm-guard-slot"></div>
          <div class="rm-feed" id="rm-feed"></div>
          <form class="rm-composer" id="rm-composer">
            <div id="rm-media-tray" hidden></div>
            <div class="rm-composer-row">
              <button type="button" class="btn btn-ghost mt-attach-btn" id="rm-attach-btn" title="Attach image or file" aria-label="Attach image or file">+</button>
              <textarea
                id="rm-input"
                class="textarea-input wb-composer-input"
                rows="2"
                placeholder="Post to room... (Paste image with Ctrl+V, Enter to post, Shift+Enter for newline)"
              ></textarea>
              <button type="submit" class="btn btn-primary" id="rm-post-btn">Post message</button>
            </div>
          </form>
        </section>
      </div>
    `;

    const listEl = root.querySelector('#rm-list');
    const headEl = root.querySelector('#rm-head');
    const guardSlot = root.querySelector('#rm-guard-slot');
    const feedEl = root.querySelector('#rm-feed');
    const composerForm = root.querySelector('#rm-composer');
    const mediaTraySlot = root.querySelector('#rm-media-tray');
    const attachBtn = root.querySelector('#rm-attach-btn');
    const inputEl = root.querySelector('#rm-input');
    const postBtn = root.querySelector('#rm-post-btn');

    const mediaTray = attachMediaTray({
      formEl: composerForm,
      inputEl,
      traySlotEl: mediaTraySlot,
      attachBtnEl: attachBtn,
      onError: (msg) => bus.toast(msg, 'error'),
    });
    const newBtn = root.querySelector('#rm-new-btn');
    const newForm = root.querySelector('#rm-new-form');
    const newNameEl = root.querySelector('#rm-new-name');

    root.querySelector('#rm-refresh').addEventListener('click', () => bus.fetchRooms());

    newBtn.addEventListener('click', () => {
      newOpen = !newOpen;
      newForm.hidden = !newOpen;
      if (newOpen) newNameEl.focus();
    });

    newForm.addEventListener('submit', async (e) => {
      e.preventDefault();
      const res = await bus.createRoom(newNameEl.value);
      if (res.ok) {
        newNameEl.value = '';
        newOpen = false;
        newForm.hidden = true;
      }
    });

    inputEl.addEventListener('input', () => {
      const rm = bus.state.activeRoomName;
      if (rm) {
        bus.setRoomDraft(rm, inputEl.value);
        if (guardedSwitchTarget && inputEl.value.trim() === '') {
          guardedSwitchTarget = '';
          renderGuard();
        }
      }
    });

    inputEl.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && !e.shiftKey) {
        e.preventDefault();
        composerForm.requestSubmit();
      }
    });

    composerForm.addEventListener('submit', async (e) => {
      e.preventDefault();
      const rm = bus.state.activeRoomName;
      const text = inputEl.value.trim();
      const handles = mediaTray.getHandles();
      if (!rm || (!text && handles.length === 0)) return;
      if (mediaTray.hasPending()) {
        bus.toast('Wait for image upload to finish before posting.', 'info');
        return;
      }
      guardedSwitchTarget = '';
      inputEl.value = '';
      const res = await bus.postRoomMessage(rm, text, 'operator', handles);
      if (res?.ok) {
        mediaTray.clear();
      }
      inputEl.focus();
    });

    function requestRoomSwitch(targetName) {
      const current = bus.state.activeRoomName;
      if (targetName === current) return;
      const unsent = current ? bus.getRoomDraft(current).trim() : '';
      if (unsent.length > 0 && guardedSwitchTarget !== targetName) {
        guardedSwitchTarget = targetName;
        renderGuard();
        return;
      }
      guardedSwitchTarget = '';
      bus.selectRoom(targetName);
    }

    function renderGuard() {
      if (!guardedSwitchTarget) {
        guardSlot.innerHTML = '';
        return;
      }
      guardSlot.innerHTML = `
        <div class="rm-guard-banner" role="alert">
          <span>Unsent draft in <strong>${escapeHtml(bus.state.activeRoomName)}</strong> (preserved if you switch).</span>
          <div class="topbar-right">
            <button type="button" class="btn btn-ghost btn-sm" id="rm-guard-stay">Stay</button>
            <button type="button" class="btn btn-primary btn-sm" id="rm-guard-go">Switch to ${escapeHtml(guardedSwitchTarget)}</button>
          </div>
        </div>
      `;
      guardSlot.querySelector('#rm-guard-stay')?.addEventListener('click', () => {
        guardedSwitchTarget = '';
        renderGuard();
      });
      guardSlot.querySelector('#rm-guard-go')?.addEventListener('click', () => {
        const dest = guardedSwitchTarget;
        guardedSwitchTarget = '';
        renderGuard();
        bus.selectRoom(dest);
      });
    }

    function render() {
      const st = bus.state;
      const rooms = st.rooms || [];
      const activeName = st.activeRoomName;
      const activeSummary = rooms.find((r) => r.name === activeName) || null;
      const view = activeName ? st.roomViews[activeName] : null;

      if (rooms.length === 0) {
        listEl.innerHTML = `<div class="muted-text">No shared rooms yet. Click + Room to create one.</div>`;
      } else {
        listEl.innerHTML = rooms
          .map((rm) => {
            const heads = Array.isArray(rm.heads) ? rm.heads : [];
            const branchLabel =
              heads.length > 1
                ? `${heads.length} branches`
                : rm.has_remote
                  ? `Synced`
                  : 'Local';
            const peers = Array.isArray(rm.participants) && rm.participants.length > 0
              ? rm.participants.join(', ')
              : 'No peers yet';
            return `
              <div class="rm-item-wrap" data-rm-wrap="${escapeHtml(rm.name)}">
                <button
                  type="button"
                  class="rm-item ${rm.name === activeName ? 'active' : ''}"
                  data-rm-name="${escapeHtml(rm.name)}"
                >
                  <div class="rm-item-top">
                    <span class="rm-item-name">${escapeHtml(rm.name)}</span>
                    <span class="status-pill ${heads.length > 1 ? 'state-needs_you' : 'state-idle'}">${escapeHtml(branchLabel)}</span>
                  </div>
                  <div class="rm-item-sum">${escapeHtml(rm.latest_summary || 'No messages yet.')}</div>
                  <div class="rm-item-meta">
                    <span>${Number(rm.event_count || 0)} event${Number(rm.event_count || 0) === 1 ? '' : 's'}</span>
                    <span>${escapeHtml(formatRelativeTime(rm.last_activity))}</span>
                  </div>
                </button>
                <div class="rm-hover-tip" role="tooltip">
                  <strong>${escapeHtml(rm.name)}</strong>
                  <div class="muted-text">Peers: ${escapeHtml(peers)}</div>
                </div>
              </div>
            `;
          })
          .join('');
      }

      // Wire 120ms coyote-time hover previews and click switch
      for (const wrap of listEl.querySelectorAll('[data-rm-wrap]')) {
        let hideTimer = null;
        const show = () => {
          if (hideTimer) {
            clearTimeout(hideTimer);
            hideTimer = null;
          }
          wrap.classList.add('is-hover');
        };
        const hide = () => {
          if (hideTimer) clearTimeout(hideTimer);
          hideTimer = setTimeout(() => {
            wrap.classList.remove('is-hover');
            hideTimer = null;
          }, COYOTE_TIME_MS);
        };
        wrap.addEventListener('mouseenter', show);
        wrap.addEventListener('mouseleave', hide);
        const btn = wrap.querySelector('[data-rm-name]');
        btn?.addEventListener('click', () => {
          wrap.classList.remove('is-hover');
          requestRoomSwitch(btn.dataset.rmName);
        });
      }

      // Room header & feed
      if (!activeName) {
        headEl.innerHTML = `
          <div>
            <h1 class="rm-detail-title">Rooms</h1>
            <div class="rm-detail-meta"><span>Shared causal feeds over Willow</span></div>
          </div>
        `;
        feedEl.innerHTML = `
          <div class="empty-state">
            <h2>Select or create a Room</h2>
            <p class="muted-text">Shared rooms synchronize humans and agents over a content-addressed Willow causal graph.</p>
          </div>
        `;
        inputEl.disabled = true;
        postBtn.disabled = true;
        if (attachBtn) attachBtn.disabled = true;
        renderGuard();
        return;
      }

      const heads = Array.isArray(view?.heads) ? view.heads : activeSummary?.heads || [];
      const digest = view?.digest || activeSummary?.digest || '';
      const transport = view?.remote_transport || activeSummary?.remote_transport || '';
      const hasRemote = Boolean(view?.has_remote ?? activeSummary?.has_remote);
      const autoSyncOn = Boolean(view?.auto_sync ?? activeSummary?.auto_sync ?? hasRemote);
      const lastSyncAt = Number(view?.last_sync_at ?? activeSummary?.last_sync_at ?? 0);
      const lastSyncError = String(view?.last_sync_error ?? activeSummary?.last_sync_error ?? '').trim();
      const autoSyncLabel = hasRemote ? formatSyncBadge(autoSyncOn, lastSyncAt) : '';

      headEl.innerHTML = `
        <div>
          <h1 class="rm-detail-title">${escapeHtml(activeName)}</h1>
          <div class="rm-detail-meta">
            <span>Protocol: Willow</span>
            <span>·</span>
            <span>${heads.length > 1 ? `${heads.length} parallel branches` : `${Math.max(1, heads.length)} head`}</span>
            ${hasRemote ? `<span>·</span><span>Remote: ${escapeHtml(transport || 'configured')}</span>` : ''}
            ${autoSyncLabel ? `<span>·</span><span class="status-pill ${lastSyncError ? 'state-needs_you' : 'state-working'}" title="${escapeHtml(lastSyncError || 'Background auto-sync active')}">${escapeHtml(autoSyncLabel)}</span>` : ''}
            ${digest ? `<span>·</span><code>${escapeHtml(shortHash(digest, 10))}</code>` : ''}
          </div>
        </div>
        <div class="topbar-right">
          <button type="button" class="btn btn-ghost btn-sm" id="rm-sync-btn">Sync now</button>
        </div>
      `;
      headEl.querySelector('#rm-sync-btn')?.addEventListener('click', () => bus.syncRoom(activeName));

      const verified = Array.isArray(view?.events) ? view.events : [];
      const pending = Array.isArray(st.roomPending[activeName]) ? st.roomPending[activeName] : [];
      const all = [...verified, ...pending];
      const errMsg = st.roomErrors[activeName];

      let html = '';
      if (errMsg) {
        html += `<div class="form-error">${escapeHtml(errMsg)}</div>`;
      }
      if (all.length === 0) {
        html += `<div class="muted-text">${st.roomLoading ? 'Loading room feed...' : 'No messages in this room yet. Type below to start the thread.'}</div>`;
      } else {
        html += all
          .map((ev) => {
            const isPending = Boolean(ev.pending);
            const payload = ev.payload || {};
            const summary = String(payload.summary || '').trim();
            const text = String(payload.text || '');
            const compacted = !isPending && Boolean(payload.compacted);
            const blobKey = `${activeName}:${ev.event_id}`;
            const expanded = st.roomExpandedBlobs[blobKey];
            const blobBytes = Number(payload.blob_bytes || text.length || 0);
            const parents = Array.isArray(ev.parents) ? ev.parents.length : 0;
            const attachments = extractEventAttachments(payload);

            return `
              <article class="rm-event ${isPending ? 'pending' : ''}">
                <div class="rm-ev-head">
                  <div>
                    <span class="rm-ev-author">${escapeHtml(ev.author || 'peer')}</span>
                    <span class="status-pill state-idle">${escapeHtml(ev.kind || 'human')}</span>
                    ${parents > 1 ? `<span class="status-pill state-working">merge ${parents}</span>` : ''}
                    ${isPending ? `<span class="status-pill state-working">sending...</span>` : ''}
                  </div>
                  <span class="rm-ev-hash">${isPending ? 'pending' : escapeHtml(shortHash(ev.event_id, 8))}</span>
                </div>
                ${summary ? `<div class="rm-ev-body"><strong>${escapeHtml(summary)}</strong></div>` : ''}
                ${
                  compacted
                    ? `<div class="rm-blob-bar">
                         <span>Compacted blob · ${escapeHtml(formatBytes(blobBytes))}</span>
                         <button type="button" class="btn btn-ghost btn-sm" data-expand-ev="${escapeHtml(ev.event_id)}">
                           ${expanded ? 'Hide full blob' : '[Expand full blob]'}
                         </button>
                       </div>
                       ${expanded ? `<pre class="rm-blob-full">${escapeHtml(expanded.text || '')}</pre>` : ''}`
                    : text && text !== summary
                      ? `<div class="rm-ev-body">${escapeHtml(text)}</div>`
                      : ''
                }
                ${renderAttachmentStripHtml(attachments)}
              </article>
            `;
          })
          .join('');
      }
      feedEl.innerHTML = html;

      for (const btn of feedEl.querySelectorAll('[data-expand-ev]')) {
        btn.addEventListener('click', () => bus.expandRoomBlob(activeName, btn.dataset.expandEv));
      }

      if (activeName !== lastRoomRendered) {
        lastRoomRendered = activeName;
        inputEl.value = bus.getRoomDraft(activeName);
        if (!view) {
          bus.fetchRoomView(activeName);
        }
      }
      inputEl.disabled = false;
      postBtn.disabled = false;
      if (attachBtn) attachBtn.disabled = false;
      renderGuard();
    }

    const unsub = bus.subscribe(() => render());
    if (bus.state.activeRoomName && !bus.state.roomViews[bus.state.activeRoomName]) {
      bus.fetchRoomView(bus.state.activeRoomName);
    }
    const pollTimer = setInterval(() => {
      if (typeof document !== 'undefined' && document.hidden) return;
      const active = bus.state.activeRoomName;
      if (active) {
        bus.fetchRoomView(active, { silent: true });
      }
    }, 2500);
    render();
    return () => {
      clearInterval(pollTimer);
      mediaTray.destroy();
      unsub();
    };
  },
};
