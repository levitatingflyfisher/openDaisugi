/* ==========================================================================
   skins/rooms.js | Canopy Shared Rooms Console & Shared Room Pavilion Helpers
   Provides:
   1. Shared Rooms tab for Canopy (?view=console & #rooms): room sidebar,
      + New Room / Join Invite URI actions, live causal branch feed with
      optimistic posting, clickable [Expand full blob] wired to
      /api/willow/rooms/{name}/show/{id}, zero-friction Enter-to-post human
      composer, and 1-click Sync with kinetic micro-impact feedback.
   2. Reusable Shared Room Building / Pavilion renderer with high information
      scent (summary, participant/model pills, parallel branch / transport
      badge, event count + relative freshness) and 120 ms coyote-time hover
      preview for Canopy map views and the slide-over Shared Room Drawer.
   ========================================================================== */

import { escapeHtml } from '../core/bus.js';

export const COYOTE_TIME_MS = 120;

const MODEL_PEER_RE = /^(bot[-_]|sprig|agy|claude|gpt|gemini|opencode|codex|local|steward|model|llm)/i;

function formatEventTime(hlcMs) {
  if (!hlcMs) return '';
  try {
    return new Date(Number(hlcMs)).toTimeString().slice(0, 5);
  } catch (_) {
    return '';
  }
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

function isModelParticipant(name) {
  return MODEL_PEER_RE.test(String(name || '').trim());
}

function renderParticipantPills(participants, maxShow = 3) {
  const list = Array.isArray(participants) ? participants.filter(Boolean) : [];
  if (list.length === 0) {
    return `<span class="wl-pav-peer muted">no peers yet</span>`;
  }
  const shown = list.slice(0, maxShow);
  const extra = list.length - shown.length;
  const pills = shown
    .map((p) => {
      const cls = isModelParticipant(p) ? 'model' : 'human';
      return `<span class="wl-pav-peer ${cls}" title="${escapeHtml(p)}">${escapeHtml(p)}</span>`;
    })
    .join('');
  const overflow = extra > 0 ? `<span class="wl-pav-peer more">+${extra}</span>` : '';
  return `${pills}${overflow}`;
}

function renderBranchStatusBadge(rm) {
  const headsCount = Array.isArray(rm?.heads) ? rm.heads.length : 0;
  if (headsCount > 1) {
    return `<span class="wl-pav-badge branched">${headsCount} PARALLEL BRANCHES</span>`;
  }
  if (rm?.has_remote) {
    const tr = rm.remote_transport ? ` &middot; ${escapeHtml(String(rm.remote_transport).toUpperCase())}` : '';
    return `<span class="wl-pav-badge synced">SYNCED${tr}</span>`;
  }
  return `<span class="wl-pav-badge local">LOCAL</span>`;
}

function activeImpactClass(bus, roomName) {
  const imp = bus?.state?.willowImpact?.[roomName];
  if (!imp) return '';
  if (Date.now() - Number(imp.ts || 0) > 300) return '';
  if (imp.kind === 'merge') return 'willow-impact-merge';
  if (imp.kind === 'deny') return 'willow-impact-deny';
  return '';
}

/**
 * Renders the Shared Room Building / Pavilion strip for Canopy map views.
 * Every Pavilion card surfaces high information scent before clicking:
 * latest 1-line summary snippet, participant/model pills (up to 3 + +N),
 * active branch or transport indicator, event count + relative freshness,
 * and a 120 ms coyote-time hover preview.
 */
export function renderWillowPavilionStrip(container, bus, opts = {}) {
  if (!container) return;
  const rooms = bus.state.willowRooms || [];
  const compact = Boolean(opts.compact);
  const skinTag = opts.skin ? String(opts.skin) : '';

  const cardsHtml =
    rooms.length === 0
      ? `<div class="wl-pavilion-empty">
           <span>No Willow Shared Rooms yet.</span>
           <button type="button" class="btn btn-ghost wl-pav-new-btn" data-wl-new="1">+ New Room</button>
         </div>`
      : rooms
          .map((rm) => {
            const heads = Array.isArray(rm.heads) ? rm.heads : [];
            const headsCount = heads.length;
            const participants = Array.isArray(rm.participants) ? rm.participants : [];
            const evCount = Number(rm.event_count || 0);
            const parallel = headsCount > 1;
            const isActive = bus.state.activeWillowRoom === rm.name && bus.state.willowDrawerOpen;
            const impactCls = activeImpactClass(bus, rm.name);
            const freshness = formatRelativeTime(rm.last_activity);
            const summaryText = String(rm.latest_summary || '').trim();
            const fallbackSummary =
              evCount === 0 ? 'Empty room. Click to start the thread.' : 'Open Pavilion to inspect causal feed.';
            const allPeersLabel = participants.length > 0 ? participants.join(', ') : 'No peers yet';

            return `
              <div class="wl-pavilion-wrap ${compact ? 'compact' : ''}" data-wl-wrap="${escapeHtml(rm.name)}">
                <button type="button" class="wl-pavilion ${parallel ? 'branched' : ''} ${isActive ? 'selected' : ''} ${compact ? 'compact' : ''} ${impactCls}" data-wl-room="${escapeHtml(rm.name)}" title="Open Shared Room Pavilion: ${escapeHtml(rm.name)}">
                  <div class="wl-pav-roof">
                    <span class="wl-pav-gable" aria-hidden="true"></span>
                    ${renderBranchStatusBadge(rm)}
                  </div>
                  <div class="wl-pav-name">
                    <span class="wl-pav-glyph" aria-hidden="true">⌂</span>
                    <strong>${escapeHtml(rm.name)}</strong>
                  </div>
                  <div class="wl-pav-summary ${summaryText ? '' : 'empty'}">${escapeHtml(summaryText || fallbackSummary)}</div>
                  <div class="wl-pav-peers" aria-label="Room participants">
                    ${renderParticipantPills(participants, 3)}
                  </div>
                  <div class="wl-pav-stats">
                    <span>${evCount} evt${evCount === 1 ? '' : 's'}</span>
                    <span>&middot;</span>
                    <span class="wl-pav-fresh">${escapeHtml(freshness)}</span>
                  </div>
                </button>
                <div class="wl-pav-hover-preview" role="tooltip" aria-hidden="true">
                  <div class="wl-pav-prev-head">
                    <strong>${escapeHtml(rm.name)}</strong>
                    <span>${parallel ? `${headsCount} parallel branches` : rm.has_remote ? `Synced (${escapeHtml(rm.remote_transport || 'remote')})` : 'Local room'}</span>
                  </div>
                  <div class="wl-pav-prev-sum">${escapeHtml(summaryText || fallbackSummary)}</div>
                  <div class="wl-pav-prev-meta">
                    <span>Peers: ${escapeHtml(allPeersLabel)}</span>
                    ${rm.digest ? `<code>${escapeHtml(shortHash(rm.digest, 10))}</code>` : ''}
                  </div>
                </div>
              </div>`;
          })
          .join('');

  container.innerHTML = `
    <div class="wl-pavilion-section ${skinTag ? `skin-${escapeHtml(skinTag)}` : ''}">
      <div class="wl-pavilion-head">
        <span class="wl-pavilion-title">SHARED ROOM PAVILIONS (${rooms.length})</span>
        <div class="wl-pavilion-actions">
          <button type="button" class="wl-mini-btn" data-wl-refresh="1" title="Refresh Shared Rooms">Refresh</button>
          <button type="button" class="wl-mini-btn accent" data-wl-new="1" title="Open Shared Rooms Console">+ Room</button>
        </div>
      </div>
      <div class="wl-pavilion-grid ${compact ? 'compact' : ''}">
        ${cardsHtml}
      </div>
    </div>
  `;

  // Wire 120 ms coyote-time forgiveness on Pavilion hover previews so a 1-pixel
  // cursor slip never flickers or drops the preview prematurely.
  for (const wrap of container.querySelectorAll('[data-wl-wrap]')) {
    const previewEl = wrap.querySelector('.wl-pav-hover-preview');
    const btn = wrap.querySelector('[data-wl-room]');
    let hideTimer = null;

    const showPreview = () => {
      if (hideTimer) {
        clearTimeout(hideTimer);
        hideTimer = null;
      }
      wrap.classList.add('is-hover-preview');
      previewEl?.setAttribute('aria-hidden', 'false');
    };

    const scheduleHidePreview = () => {
      if (hideTimer) clearTimeout(hideTimer);
      hideTimer = setTimeout(() => {
        wrap.classList.remove('is-hover-preview');
        previewEl?.setAttribute('aria-hidden', 'true');
        hideTimer = null;
      }, COYOTE_TIME_MS);
    };

    wrap.addEventListener('mouseenter', showPreview);
    wrap.addEventListener('mouseleave', scheduleHidePreview);
    btn?.addEventListener('focusin', showPreview);
    btn?.addEventListener('focusout', scheduleHidePreview);
    btn?.addEventListener('click', () => {
      if (hideTimer) {
        clearTimeout(hideTimer);
        hideTimer = null;
      }
      wrap.classList.remove('is-hover-preview');
      bus.openWillowDrawer(btn.dataset.wlRoom);
    });
  }

  container.querySelector('[data-wl-refresh]')?.addEventListener('click', () => {
    bus.fetchWillowRooms();
  });
  for (const btn of container.querySelectorAll('[data-wl-new]')) {
    btn.addEventListener('click', () => {
      if (typeof opts.onOpenConsole === 'function') {
        opts.onOpenConsole();
      } else {
        bus.openWillowDrawer('');
      }
    });
  }
}

/**
 * Renders the interactive Shared Room feed, optimistic pending cards, inline
 * actionable error banner, compacted blob expander, human Enter-to-post
 * composer, and 1-click Sync bar into targetEl.
 * Shared by both the Shared Rooms console tab and the slide-over Pavilion Drawer.
 */
export function renderWillowRoomDetail(targetEl, bus, roomName, opts = {}) {
  if (!targetEl) return;
  const st = bus.state;
  const view = roomName ? st.willowViews[roomName] : null;
  const roomSummary = (st.willowRooms || []).find((r) => r.name === roomName) || null;

  // Snapshot active focus, cursor range, and scroll stickiness before redrawing.
  const prevActive = typeof document !== 'undefined' ? document.activeElement : null;
  const prevFocusId =
    prevActive && targetEl.contains(prevActive) && prevActive.id ? prevActive.id : '';
  const prevSelStart =
    prevFocusId && typeof prevActive.selectionStart === 'number' ? prevActive.selectionStart : null;
  const prevSelEnd =
    prevFocusId && typeof prevActive.selectionEnd === 'number' ? prevActive.selectionEnd : null;
  const prevFeedEl = targetEl.querySelector('#wl-feed-scroll');
  const prevWasNearBottom = prevFeedEl
    ? prevFeedEl.scrollHeight - prevFeedEl.scrollTop - prevFeedEl.clientHeight < 64
    : true;
  const prevScrollTop = prevFeedEl ? prevFeedEl.scrollTop : 0;

  if (!roomName) {
    targetEl.innerHTML = `
      <div class="wl-empty-stage">
        <div class="wl-empty-icon" aria-hidden="true">⌂</div>
        <h3>Select or create a Shared Room</h3>
        <p>Willow rooms sync humans and models over a content-addressed causal hash graph with 32 KiB bounded views.</p>
      </div>
    `;
    return;
  }

  const verifiedEvents = Array.isArray(view?.events) ? view.events : [];
  const pendingEvents = Array.isArray(st.willowPending?.[roomName]) ? st.willowPending[roomName] : [];
  const allEvents = [...verifiedEvents, ...pendingEvents];
  const heads = Array.isArray(view?.heads) ? view.heads : roomSummary?.heads || [];
  const participants = Array.isArray(view?.participants) ? view.participants : roomSummary?.participants || [];
  const hasRemote = Boolean(view?.has_remote ?? roomSummary?.has_remote);
  const remoteTransport = view?.remote_transport || roomSummary?.remote_transport || '';
  const digest = view?.digest || roomSummary?.digest || '';
  const totalEvents = (view?.total_events ?? roomSummary?.event_count ?? verifiedEvents.length) + pendingEvents.length;
  const compactedCount = view?.compacted?.count || 0;
  const parallelBranches = heads.length > 1;
  const roomError = st.willowErrors?.[roomName] || null;
  const impactCls = activeImpactClass(bus, roomName);
  const draftText = bus.getWillowDraft(roomName);
  const draftGuardActive = Boolean(opts.draftGuardActive && draftText.trim().length > 0);
  const freshness = formatRelativeTime(view?.last_activity || roomSummary?.last_activity);

  const feedHtml =
    st.willowLoading && !view && pendingEvents.length === 0
      ? `<div class="wl-feed-empty">Loading room view...</div>`
      : allEvents.length === 0
        ? `<div class="wl-feed-empty">No events in <strong>${escapeHtml(roomName)}</strong> yet. Type below and press Enter to start the causal graph.</div>`
        : allEvents
            .map((ev) => {
              const isPending = Boolean(ev.pending);
              const payload = ev.payload || {};
              const summary = String(payload.summary || '').trim();
              const text = String(payload.text || '');
              const isCompacted = !isPending && Boolean(payload.compacted);
              const blobBytes = Number(payload.blob_bytes || text.length || 0);
              const model = payload.model ? String(payload.model) : '';
              const replyTo = payload.reply_to ? String(payload.reply_to) : '';
              const parentCount = Array.isArray(ev.parents) ? ev.parents.length : 0;
              const blobKey = `${roomName}:${ev.event_id}`;
              const expanded = !isPending && st.willowExpandedBlobs[blobKey];
              const isSettled = !isPending && bus.isWillowEventSettled(ev.event_id);
              const kindCls =
                ev.kind === 'bot_reply' ? 'bot' : ev.kind === 'system' ? 'sys' : ev.kind === 'lease' ? 'lease' : 'human';
              const msgClasses = [
                'wl-event-card',
                'willow-msg',
                `kind-${kindCls}`,
                isPending ? 'willow-pending' : '',
                isSettled ? 'willow-settled' : '',
              ]
                .filter(Boolean)
                .join(' ');

              return `
                <article class="${msgClasses}" ${isPending ? `data-pending-id="${escapeHtml(ev.tempId || ev.event_id)}"` : `data-ev-id="${escapeHtml(ev.event_id)}"`}>
                  <div class="wl-ev-head">
                    <div class="wl-ev-who">
                      <strong class="wl-ev-author">${escapeHtml(ev.author)}</strong>
                      <span class="wl-kind-badge kind-${kindCls}">${escapeHtml(ev.kind)}</span>
                      ${isPending ? `<span class="wl-pending-badge">sending...</span>` : ''}
                      ${model ? `<span class="wl-model-badge">${escapeHtml(model)}</span>` : ''}
                      ${replyTo ? `<span class="wl-branch-tag">reply ${escapeHtml(shortHash(replyTo, 6))}</span>` : ''}
                      ${parentCount > 1 ? `<span class="wl-branch-tag merge">merge ${parentCount}</span>` : ''}
                    </div>
                    <div class="wl-ev-meta">
                      ${
                        isPending
                          ? `<code class="wl-pending-hash">verifying</code>`
                          : `<code title="${escapeHtml(ev.event_id)}">${escapeHtml(shortHash(ev.event_id, 8))}</code>`
                      }
                      <span>${escapeHtml(formatEventTime(ev.hlc_ms))}</span>
                    </div>
                  </div>
                  ${summary ? `<div class="wl-ev-summary">${escapeHtml(summary)}</div>` : ''}
                  ${
                    isCompacted
                      ? `<div class="wl-blob-box">
                           <div class="wl-blob-bar">
                             <span class="wl-blob-meta">Compacted blob &middot; ${escapeHtml(formatBytes(blobBytes))}</span>
                             <button type="button" class="wl-expand-btn" data-expand-ev="${escapeHtml(ev.event_id)}">
                               ${expanded ? 'Hide full blob' : '[Expand full blob]'}
                             </button>
                           </div>
                           ${expanded ? `<pre class="wl-blob-full">${escapeHtml(expanded.text || '')}</pre>` : ''}
                         </div>`
                      : text && text !== summary
                        ? `<div class="wl-ev-body">${escapeHtml(text)}</div>`
                        : ''
                  }
                </article>`;
            })
            .join('');

  const errorBannerHtml = roomError
    ? `
      <div class="wl-error-banner" role="alert">
        <div class="wl-error-body">
          <div class="wl-error-title"><strong>Action refused:</strong> ${escapeHtml(roomError.message)}</div>
          ${roomError.hint ? `<div class="wl-error-hint">${escapeHtml(roomError.hint)}</div>` : ''}
        </div>
        <button type="button" class="wl-error-dismiss" id="wl-error-dismiss" aria-label="Dismiss error">&times;</button>
      </div>`
    : '';

  const draftGuardHtml = draftGuardActive
    ? `
      <div class="wl-draft-guard" role="status" aria-live="assertive">
        <span>Unsent draft in composer. Press Esc or click Close again to close while keeping draft, or discard below.</span>
        <div class="wl-draft-guard-actions">
          <button type="button" class="wl-mini-btn" id="wl-draft-keep">Keep editing</button>
          <button type="button" class="wl-mini-btn danger" id="wl-draft-discard">Discard &amp; close</button>
        </div>
      </div>`
    : '';

  targetEl.innerHTML = `
    <div class="wl-room-panel ${impactCls}">
      <div class="wl-room-header">
        <div class="wl-room-title-wrap">
          <div class="wl-room-title-row">
            <span class="wl-pav-glyph" aria-hidden="true">⌂</span>
            <h3>${escapeHtml(roomName)}</h3>
            <span class="lamp ${parallelBranches ? 'lamp-hold' : 'lamp-go'}">
              ${parallelBranches ? `${heads.length} PARALLEL BRANCHES` : hasRemote ? 'SYNCED' : 'LOCAL'}
            </span>
            ${compactedCount > 0 ? `<span class="lamp lamp-neutral">${compactedCount} COMPACTED</span>` : ''}
          </div>
          <div class="wl-room-meta">
            <span>${totalEvents} event${totalEvents === 1 ? '' : 's'}</span>
            <span>&middot;</span>
            <span>${participants.length} peer${participants.length === 1 ? '' : 's'}</span>
            <span>&middot;</span>
            <span>${escapeHtml(freshness)}</span>
            ${digest ? `<span>&middot;</span><code>${escapeHtml(shortHash(digest, 12))}</code>` : ''}
            ${hasRemote ? `<span>&middot;</span><span class="wl-remote-pill">remote: ${escapeHtml(remoteTransport || 'saved')}</span>` : ''}
          </div>
        </div>
        <div class="wl-room-actions">
          <button type="button" class="btn btn-ghost wl-act-btn" id="wl-refresh-room">Refresh</button>
          <button type="button" class="btn ${hasRemote ? 'btn-primary' : 'btn-ghost'} wl-act-btn" id="wl-sync-room" ${st.willowSyncing ? 'disabled' : ''} title="${hasRemote ? 'Sync room with saved remote' : 'No remote configured in room.json'}">
            ${st.willowSyncing ? 'Syncing...' : 'Sync'}
          </button>
          ${opts.onClose ? `<button type="button" class="palette-close" id="wl-drawer-close" aria-label="Close">Esc</button>` : ''}
        </div>
      </div>

      ${
        participants.length > 0
          ? `<div class="wl-peer-strip">
               ${participants
                 .map(
                   (p) =>
                     `<span class="wl-peer-chip ${isModelParticipant(p) ? 'model' : ''}">${escapeHtml(p)}</span>`
                 )
                 .join('')}
             </div>`
          : ''
      }

      <div class="wl-feed-scroll" id="wl-feed-scroll" role="log" aria-live="polite">
        ${feedHtml}
      </div>

      ${errorBannerHtml}
      ${draftGuardHtml}

      <form class="wl-composer" id="wl-composer">
        <div class="wl-composer-top">
          <label class="wl-author-wrap">
            <span>As</span>
            <input type="text" id="wl-author-input" value="${escapeHtml(st.willowAuthor || 'human')}" autocomplete="off" spellcheck="false" aria-label="Author name">
          </label>
          <span class="wl-composer-hint">Enter posts instantly &middot; Shift+Enter for newline</span>
        </div>
        <div class="wl-composer-row">
          <textarea id="wl-msg-input" rows="1" placeholder="Post to ${escapeHtml(roomName)}..." autocomplete="off"></textarea>
          <button type="submit" class="btn btn-primary wl-send-btn">Post</button>
        </div>
      </form>
    </div>
  `;

  targetEl.querySelector('#wl-refresh-room')?.addEventListener('click', () => {
    bus.fetchWillowRoomView(roomName);
    bus.fetchWillowRooms({ silent: true });
  });

  targetEl.querySelector('#wl-sync-room')?.addEventListener('click', () => {
    bus.syncWillowRoom(roomName);
  });

  if (opts.onClose) {
    targetEl.querySelector('#wl-drawer-close')?.addEventListener('click', () => opts.onClose());
  }

  targetEl.querySelector('#wl-error-dismiss')?.addEventListener('click', () => {
    bus.clearWillowError(roomName);
  });

  targetEl.querySelector('#wl-draft-keep')?.addEventListener('click', () => {
    if (typeof opts.onKeepEditing === 'function') opts.onKeepEditing();
    targetEl.querySelector('#wl-msg-input')?.focus();
  });

  targetEl.querySelector('#wl-draft-discard')?.addEventListener('click', () => {
    if (typeof opts.onDiscardAndClose === 'function') opts.onDiscardAndClose();
  });

  for (const btn of targetEl.querySelectorAll('[data-expand-ev]')) {
    btn.addEventListener('click', () => {
      bus.showWillowEvent(roomName, btn.dataset.expandEv);
    });
  }

  const authorInput = targetEl.querySelector('#wl-author-input');
  const msgInput = targetEl.querySelector('#wl-msg-input');
  const form = targetEl.querySelector('#wl-composer');

  if (msgInput) {
    msgInput.value = draftText;
  }

  if (authorInput) {
    authorInput.addEventListener('change', () => {
      bus.state.willowAuthor = authorInput.value.trim() || 'human';
    });
    authorInput.addEventListener('input', () => {
      if (typeof opts.onComposerActivity === 'function') opts.onComposerActivity();
    });
  }

  const submitPost = () => {
    const text = (msgInput?.value || '').trim();
    if (!text) return;
    const author = (authorInput?.value || bus.state.willowAuthor || 'human').trim() || 'human';
    bus.state.willowAuthor = author;
    // Clear composer and saved draft immediately so the user can keep typing.
    msgInput.value = '';
    bus.setWillowDraft(roomName, '');
    if (typeof opts.onComposerActivity === 'function') opts.onComposerActivity();
    // Append optimistic pending card synchronously (< 1 ms) and dispatch POST.
    bus.postWillowMessage(roomName, { author, text, kind: 'human' });
  };

  if (form) {
    form.addEventListener('submit', (e) => {
      e.preventDefault();
      submitPost();
    });
  }

  if (msgInput) {
    msgInput.addEventListener('input', () => {
      bus.setWillowDraft(roomName, msgInput.value);
      if (typeof opts.onComposerActivity === 'function') opts.onComposerActivity();
    });
    msgInput.addEventListener('keydown', (e) => {
      if (e.key !== 'Escape' && typeof opts.onComposerActivity === 'function') {
        opts.onComposerActivity();
      }
      if (e.key === 'Enter' && !e.shiftKey) {
        e.preventDefault();
        submitPost();
      }
    });
  }

  // Restore focus & selection range cleanly so optimistic swaps or SSE updates
  // never interrupt typing.
  if (prevFocusId) {
    const restored = targetEl.querySelector(`#${prevFocusId}`);
    if (restored) {
      restored.focus();
      if (
        prevSelStart !== null &&
        prevSelEnd !== null &&
        typeof restored.setSelectionRange === 'function'
      ) {
        const len = restored.value.length;
        restored.setSelectionRange(Math.min(prevSelStart, len), Math.min(prevSelEnd, len));
      }
    }
  }

  const feedEl = targetEl.querySelector('#wl-feed-scroll');
  if (feedEl) {
    if (!opts.preserveScroll || prevWasNearBottom || pendingEvents.length > 0) {
      feedEl.scrollTop = feedEl.scrollHeight;
    } else {
      feedEl.scrollTop = prevScrollTop;
    }
  }
}

export default {
  id: 'rooms',
  name: 'Shared Rooms',
  shortName: 'Rooms',
  icon: '⌂',
  description: 'Willow BFT shared rooms: causal branch feed, compacted blob expansion, human composer, and sync',

  mount(root, bus) {
    let createMode = ''; // '' | 'new' | 'join'

    root.innerHTML = `
      <div class="wl-console">
        <aside class="wl-sidebar" aria-label="Shared Rooms Sidebar">
          <div class="wl-side-head">
            <div>
              <strong>SHARED ROOMS</strong>
              <span class="wl-side-sub" id="wl-side-count">0 rooms</span>
            </div>
            <div class="wl-side-btns">
              <button type="button" class="wl-mini-btn accent" id="wl-btn-new">+ New Room</button>
              <button type="button" class="wl-mini-btn" id="wl-btn-join">Join URI</button>
            </div>
          </div>

          <form class="wl-inline-form" id="wl-create-form" hidden>
            <input type="text" id="wl-create-input" autocomplete="off" spellcheck="false" placeholder="Room name (e.g. team-launch)">
            <div class="wl-inline-actions">
              <button type="submit" class="btn btn-primary wl-mini-submit" id="wl-create-submit">Create</button>
              <button type="button" class="btn btn-ghost wl-mini-submit" id="wl-create-cancel">Cancel</button>
            </div>
          </form>

          <div class="wl-room-list" id="wl-room-list" role="listbox" aria-label="Local Willow Rooms"></div>
        </aside>

        <section class="wl-detail-col" id="wl-detail-col"></section>
      </div>
    `;

    const sideCountEl = root.querySelector('#wl-side-count');
    const btnNew = root.querySelector('#wl-btn-new');
    const btnJoin = root.querySelector('#wl-btn-join');
    const createForm = root.querySelector('#wl-create-form');
    const createInput = root.querySelector('#wl-create-input');
    const createSubmit = root.querySelector('#wl-create-submit');
    const createCancel = root.querySelector('#wl-create-cancel');
    const roomListEl = root.querySelector('#wl-room-list');
    const detailColEl = root.querySelector('#wl-detail-col');

    function openInlineForm(mode) {
      createMode = mode;
      createForm.hidden = !mode;
      if (mode === 'new') {
        createInput.placeholder = 'Room name (e.g. team-launch)';
        createSubmit.textContent = 'Create';
      } else if (mode === 'join') {
        createInput.placeholder = 'willow://http/team?target=http://...';
        createSubmit.textContent = 'Join';
      }
      if (mode) {
        createInput.value = '';
        setTimeout(() => createInput.focus(), 10);
      }
    }

    btnNew.addEventListener('click', () => openInlineForm(createMode === 'new' ? '' : 'new'));
    btnJoin.addEventListener('click', () => openInlineForm(createMode === 'join' ? '' : 'join'));
    createCancel.addEventListener('click', () => openInlineForm(''));

    createForm.addEventListener('submit', async (e) => {
      e.preventDefault();
      const val = createInput.value.trim();
      if (!val) return;
      if (createMode === 'new') {
        await bus.createWillowRoom(val);
      } else if (createMode === 'join') {
        await bus.joinWillowRoom(val);
      }
      openInlineForm('');
    });

    function render() {
      const st = bus.state;
      const rooms = st.willowRooms || [];
      sideCountEl.textContent = `${rooms.length} room${rooms.length === 1 ? '' : 's'}`;

      if (!st.activeWillowRoom && rooms.length > 0) {
        st.activeWillowRoom = rooms[0].name;
      }

      if (rooms.length === 0) {
        roomListEl.innerHTML = `<div class="wl-list-empty">No local rooms found yet. Create one or join a <code>willow://</code> invite URI.</div>`;
      } else {
        roomListEl.innerHTML = rooms
          .map((rm) => {
            const active = rm.name === st.activeWillowRoom;
            const participants = Array.isArray(rm.participants) ? rm.participants : [];
            const evCount = Number(rm.event_count || 0);
            const freshness = formatRelativeTime(rm.last_activity);
            const summaryText = String(rm.latest_summary || '').trim();
            const impactCls = activeImpactClass(bus, rm.name);
            return `
              <button type="button" class="wl-room-item ${active ? 'active' : ''} ${impactCls}" data-select-room="${escapeHtml(rm.name)}" role="option" aria-selected="${active ? 'true' : 'false'}">
                <div class="wl-ri-top">
                  <strong>${escapeHtml(rm.name)}</strong>
                  ${renderBranchStatusBadge(rm)}
                </div>
                <div class="wl-ri-sum ${summaryText ? '' : 'empty'}">${escapeHtml(summaryText || (evCount === 0 ? 'Empty room' : 'Inspect latest events'))}</div>
                <div class="wl-ri-peers">
                  ${renderParticipantPills(participants, 3)}
                </div>
                <div class="wl-ri-sub">
                  <span>${evCount} evt${evCount === 1 ? '' : 's'}</span>
                  <span>&middot;</span>
                  <span>${escapeHtml(freshness)}</span>
                </div>
              </button>`;
          })
          .join('');

        for (const btn of roomListEl.querySelectorAll('[data-select-room]')) {
          btn.addEventListener('click', () => {
            const target = btn.dataset.selectRoom;
            bus.state.activeWillowRoom = target;
            bus.fetchWillowRoomView(target);
            render();
          });
        }
      }

      const activeName = st.activeWillowRoom;
      renderWillowRoomDetail(detailColEl, bus, activeName, { preserveScroll: true });
    }

    const unsub = bus.subscribe((_st, kind) => {
      if (kind !== 'tick') render();
    });

    bus.fetchWillowRooms({ silent: true }).then((rooms) => {
      const target = bus.state.activeWillowRoom || rooms[0]?.name || '';
      if (target) {
        bus.fetchWillowRoomView(target);
      }
      render();
    });

    render();
    return () => unsub();
  },
};
