// Unified shell controller for coppice web.
// Mounts the 5 canonical views (Workbench, Approvals, Rooms, Fleet, Canopy),
// handles keys 1-5 and : command palette, theme switching, auth sign-in, and
// the Pairing QR modal.

import { createBus, escapeHtml } from './bus.js';
import workbenchView from '../views/workbench.js';
import approvalsView from '../views/approvals.js';
import roomsView from '../views/rooms.js';
import fleetView from '../views/fleet.js';
import canopyView from '../views/canopy.js';

export const VIEWS = [
  { id: 'workbench', key: '1', label: 'Workbench', mod: workbenchView },
  { id: 'approvals', key: '2', label: 'Approvals', mod: approvalsView },
  { id: 'rooms', key: '3', label: 'Rooms', mod: roomsView },
  { id: 'fleet', key: '4', label: 'Fleet', mod: fleetView },
  { id: 'canopy', key: '5', label: 'Canopy', mod: canopyView },
];

export function isTypingTarget(el) {
  if (!el) return false;
  const tag = String(el.tagName || '').toUpperCase();
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true;
  return Boolean(el.isContentEditable);
}

export function resolveInitialView(search, hash) {
  const params = new URLSearchParams(String(search || ''));
  const qv = (params.get('view') || '').toLowerCase();
  if (VIEWS.some((v) => v.id === qv)) return qv;
  const cleanHash = String(hash || '').replace(/^#/, '').toLowerCase();
  if (VIEWS.some((v) => v.id === cleanHash)) return cleanHash;
  return 'workbench';
}

function bootShell() {
  const stage = document.getElementById('view-stage');
  if (!stage) return;

  const bus = createBus();
  const hostPill = document.getElementById('host-pill');
  const navBadge = document.getElementById('nav-approvals-badge');
  const mobileBadge = document.getElementById('mobile-approvals-badge');
  const serverBanner = document.getElementById('server-banner');
  const serverBannerText = document.getElementById('server-banner-text');
  const serverBannerRetry = document.getElementById('server-banner-retry');
  const authModal = document.getElementById('auth-modal');
  const authForm = document.getElementById('auth-form');
  const authInput = document.getElementById('auth-token-input');
  const authError = document.getElementById('auth-error');
  const paletteModal = document.getElementById('palette-modal');
  const paletteInput = document.getElementById('palette-input');
  const paletteList = document.getElementById('palette-list');
  const paletteClose = document.getElementById('palette-close');
  const pairModal = document.getElementById('pair-modal');
  const pairClose = document.getElementById('pair-close');
  const pairImg = document.getElementById('pair-qr-img');
  const pairUrlText = document.getElementById('pair-url-text');
  const pairCmdText = document.getElementById('pair-cmd-text');
  const pairCopyBtn = document.getElementById('pair-copy-btn');
  const settingsModal = document.getElementById('settings-modal');
  const settingsClose = document.getElementById('settings-close');
  const settingsRescan = document.getElementById('settings-rescan');
  const settingsBody = document.getElementById('settings-body');
  const toastStack = document.getElementById('toast-stack');

  let activeViewId = '';
  let unmountActive = null;
  let activeModule = null;
  let paletteItems = [];
  let paletteIndex = 0;

  // Theme management
  function applyTheme(theme) {
    const next = theme === 'dark' ? 'dark' : 'light';
    document.documentElement.dataset.theme = next;
    try {
      localStorage.setItem('coppice-theme', next);
    } catch (_) {
      // Ignore storage failures.
    }
    window.dispatchEvent(new CustomEvent('coppice:theme', { detail: { theme: next } }));
  }

  function initTheme() {
    let saved = '';
    try {
      saved = localStorage.getItem('coppice-theme') || '';
    } catch (_) {
      saved = '';
    }
    if (saved === 'dark' || saved === 'light') {
      applyTheme(saved);
      return;
    }
    const prefersDark =
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-color-scheme: dark)').matches;
    applyTheme(prefersDark ? 'dark' : 'light');
  }

  function showToast(message, kind = 'info') {
    const el = document.createElement('div');
    el.className = `toast ${kind === 'error' ? 'error' : ''}`;
    el.textContent = message;
    toastStack.appendChild(el);
    setTimeout(() => el.remove(), 3400);
  }

  bus.onToast(({ message, kind }) => showToast(message, kind));

  const host = {
    activate(viewId, opts = {}) {
      if (opts.conversationId) {
        bus.selectConversation(opts.conversationId);
      }
      if (opts.roomName) {
        bus.selectRoom(opts.roomName);
      }
      mountView(viewId);
    },
    openConversation(conversationId) {
      bus.selectConversation(conversationId);
      mountView('workbench');
    },
    openRoom(roomName) {
      bus.selectRoom(roomName);
      mountView('rooms');
    },
    openPairModal() {
      openPair();
    },
    getTheme() {
      return document.documentElement.dataset.theme === 'dark' ? 'dark' : 'light';
    },
  };

  function mountView(viewId) {
    const entry = VIEWS.find((v) => v.id === viewId) || VIEWS[0];
    if (activeViewId === entry.id && unmountActive) return;

    if (typeof unmountActive === 'function') {
      try {
        unmountActive();
      } catch (_) {
        // Keep view switching resilient.
      }
      unmountActive = null;
    }
    stage.innerHTML = '';
    activeViewId = entry.id;
    activeModule = entry.mod;

    for (const btn of document.querySelectorAll('[data-view]')) {
      if (btn.dataset.view === activeViewId) {
        btn.setAttribute('aria-current', 'page');
      } else {
        btn.removeAttribute('aria-current');
      }
    }

    unmountActive = entry.mod.mount(stage, bus, host) || null;
  }

  function syncChrome() {
    const st = bus.state;
    const apCount = st.approvals.length;
    for (const b of [navBadge, mobileBadge]) {
      if (!b) continue;
      if (apCount > 0) {
        b.hidden = false;
        b.textContent = String(apCount);
      } else {
        b.hidden = true;
        b.textContent = '0';
      }
    }

    const failedCount = st.conversations.filter((c) => c.state === 'failed').length;
    const workingCount = st.conversations.filter((c) => c.state === 'working').length;
    hostPill.className = 'status-pill';
    if (!st.serverOnline) {
      hostPill.classList.add('state-failed');
      hostPill.textContent = 'Server offline';
    } else if (apCount > 0) {
      hostPill.classList.add('state-needs_you');
      hostPill.textContent = `${apCount} need${apCount === 1 ? 's' : ''} you`;
    } else if (failedCount > 0) {
      hostPill.classList.add('state-failed');
      hostPill.textContent = `${failedCount} failed`;
    } else if (workingCount > 0) {
      hostPill.classList.add('state-working');
      hostPill.textContent = `${workingCount} working`;
    } else {
      hostPill.classList.add('state-idle');
      hostPill.textContent = 'All clear';
    }

    if (!st.serverOnline && st.serverError && !st.authRequired) {
      serverBanner.hidden = false;
      serverBannerText.textContent = st.serverError;
    } else {
      serverBanner.hidden = true;
    }

    authModal.hidden = !st.authRequired;
    if (st.authRequired && document.activeElement !== authInput) {
      setTimeout(() => authInput?.focus(), 0);
    }
  }

  // Pairing Modal
  function openPair() {
    const p = bus.state.pairing || {};
    const url = p.url || window.location.origin + '/';
    pairUrlText.textContent = url;
    pairCmdText.textContent = p.tailscale_cmd || 'coppice web serve --tls tailscale --qr';
    pairImg.src = `${p.qr_endpoint || '/api/qr.svg'}?v=${Date.now()}`;
    pairModal.hidden = false;
  }

  function closePair() {
    pairModal.hidden = true;
  }

  function renderSettings(data, errMsg = '') {
    if (!settingsBody) return;
    if (errMsg) {
      settingsBody.innerHTML = `<div class="form-error">${escapeHtml(errMsg)}</div>`;
      return;
    }
    if (!data) {
      settingsBody.innerHTML = `<div class="muted-text">Probing local runtimes (40 ms loopback)...</div>`;
      return;
    }
    const runtimes = Array.isArray(data.local_runtimes) ? data.local_runtimes : [];
    const clis = Array.isArray(data.installed_clis) ? data.installed_clis : [];
    const notes = data.cloud_notes || {};
    const orNote = notes.openrouter_pkce || {};
    const voiceNote = notes.gemini_live_voice || {};

    settingsBody.innerHTML = `
      <section class="settings-section">
        <div class="field-label">Local Loopback Runtimes (${Number(data.probe_timeout_ms || 40)} ms probe)</div>
        <div class="settings-grid">
          ${runtimes
            .map(
              (rt) => `
            <div class="settings-row">
              <div>
                <strong>${escapeHtml(rt.name)}</strong>
                <div class="muted-text fl-mono">${escapeHtml(rt.endpoint)}</div>
                ${
                  Array.isArray(rt.models) && rt.models.length > 0
                    ? `<div class="muted-text">${escapeHtml(rt.models.slice(0, 4).join(', '))}</div>`
                    : ''
                }
              </div>
              <span class="status-pill ${rt.online ? 'state-working' : 'state-idle'}">
                ${rt.online ? `Online (${Number(rt.latency_ms || 0)}ms)` : 'Offline'}
              </span>
            </div>`,
            )
            .join('')}
        </div>
      </section>
      <section class="settings-section">
        <div class="field-label">Installed Agent CLIs</div>
        <div class="settings-cli-row">
          ${clis
            .map(
              (c) => `
            <span class="status-pill ${c.installed ? 'state-working' : 'state-idle'}" title="${escapeHtml(c.path || 'not on PATH')}">
              ${escapeHtml(c.binary)}: ${c.installed ? 'ready' : 'missing'}
            </span>`,
            )
            .join('')}
        </div>
      </section>
      <section class="settings-section">
        <div class="field-label">Cloud OAuth & Voice Modes</div>
        <div class="settings-note">
          <strong>${escapeHtml(orNote.title || 'OpenRouter OAuth PKCE')}</strong>
          <p class="muted-text">${escapeHtml(orNote.summary || 'Use PKCE browser auth to provision a scoped key without pasting secrets.')}</p>
        </div>
        <div class="settings-note">
          <strong>${escapeHtml(voiceNote.title || 'Gemini 4 Live Voice Mode')}</strong>
          <p class="muted-text">${escapeHtml(voiceNote.summary || 'Bidirectional voice streaming with local Whisper + Kokoro fallback.')}</p>
        </div>
      </section>
    `;
  }

  async function openSettings() {
    if (!settingsModal) return;
    settingsModal.hidden = false;
    renderSettings(bus.state.discoveredBackends);
    const res = await bus.discoverBackends();
    if (res.ok) {
      renderSettings(res.data);
    } else if (!bus.state.discoveredBackends) {
      renderSettings(null, res.error);
    }
  }

  function closeSettings() {
    if (settingsModal) settingsModal.hidden = true;
  }

  // Command Palette
  function buildPaletteItems(query) {
    const q = String(query || '').trim().toLowerCase();
    const items = [];
    for (const v of VIEWS) {
      items.push({
        label: `View: ${v.label}`,
        kind: `Key ${v.key}`,
        run: () => host.activate(v.id),
      });
    }
    for (const c of bus.state.conversations) {
      items.push({
        label: c.title,
        kind: `${c.workspace} · ${c.agent}`,
        run: () => host.openConversation(c.id),
      });
    }
    for (const r of bus.state.rooms) {
      items.push({
        label: `Room: ${r.name}`,
        kind: 'Room',
        run: () => host.openRoom(r.name),
      });
    }
    items.push({
      label: 'Toggle light / dark theme',
      kind: 'Action',
      run: () => applyTheme(host.getTheme() === 'dark' ? 'light' : 'dark'),
    });
    items.push({
      label: 'Open Backends & Settings',
      kind: 'Action',
      run: () => openSettings(),
    });
    items.push({
      label: 'Open mobile pairing QR',
      kind: 'Action',
      run: () => openPair(),
    });
    items.push({
      label: 'Refresh state',
      kind: 'Action',
      run: () => bus.fetchState(),
    });

    if (!q) return items;
    return items.filter(
      (it) => it.label.toLowerCase().includes(q) || it.kind.toLowerCase().includes(q),
    );
  }

  function renderPalette() {
    paletteItems = buildPaletteItems(paletteInput.value);
    if (paletteIndex >= paletteItems.length) {
      paletteIndex = Math.max(0, paletteItems.length - 1);
    }
    paletteList.innerHTML = paletteItems
      .map(
        (it, i) => `
      <button type="button" class="palette-row ${i === paletteIndex ? 'selected' : ''}" data-pal-idx="${i}" role="option">
        <span>${escapeHtml(it.label)}</span>
        <span class="palette-row-kind">${escapeHtml(it.kind)}</span>
      </button>`,
      )
      .join('');
    for (const row of paletteList.querySelectorAll('[data-pal-idx]')) {
      row.addEventListener('click', () => {
        const idx = Number(row.dataset.palIdx);
        closePalette();
        paletteItems[idx]?.run();
      });
    }
  }

  function openPalette() {
    paletteModal.hidden = false;
    paletteInput.value = '';
    paletteIndex = 0;
    renderPalette();
    paletteInput.focus();
  }

  function closePalette() {
    paletteModal.hidden = true;
  }

  // Event wiring
  for (const btn of document.querySelectorAll('[data-view]')) {
    btn.addEventListener('click', () => mountView(btn.dataset.view));
  }
  document.getElementById('btn-settings')?.addEventListener('click', openSettings);
  document.getElementById('btn-pair')?.addEventListener('click', openPair);
  document.getElementById('btn-palette')?.addEventListener('click', openPalette);
  document.getElementById('btn-theme')?.addEventListener('click', () => {
    applyTheme(host.getTheme() === 'dark' ? 'light' : 'dark');
  });
  serverBannerRetry?.addEventListener('click', () => bus.fetchState());

  pairClose?.addEventListener('click', closePair);
  pairModal?.addEventListener('click', (e) => {
    if (e.target === pairModal) closePair();
  });
  settingsClose?.addEventListener('click', closeSettings);
  settingsModal?.addEventListener('click', (e) => {
    if (e.target === settingsModal) closeSettings();
  });
  settingsRescan?.addEventListener('click', async () => {
    renderSettings(null);
    const res = await bus.discoverBackends();
    renderSettings(res.ok ? res.data : null, res.ok ? '' : res.error);
  });
  pairCopyBtn?.addEventListener('click', async () => {
    const txt = pairUrlText.textContent || '';
    if (!txt) return;
    try {
      await navigator.clipboard.writeText(txt);
      showToast('Pairing URL copied.');
    } catch (_) {
      showToast('Copy failed; select the URL manually.', 'error');
    }
  });

  paletteClose?.addEventListener('click', closePalette);
  paletteModal?.addEventListener('click', (e) => {
    if (e.target === paletteModal) closePalette();
  });
  paletteInput?.addEventListener('input', () => {
    paletteIndex = 0;
    renderPalette();
  });
  paletteInput?.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') {
      e.preventDefault();
      closePalette();
      return;
    }
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      paletteIndex = Math.min(paletteItems.length - 1, paletteIndex + 1);
      renderPalette();
      return;
    }
    if (e.key === 'ArrowUp') {
      e.preventDefault();
      paletteIndex = Math.max(0, paletteIndex - 1);
      renderPalette();
      return;
    }
    if (e.key === 'Enter' && paletteItems[paletteIndex]) {
      e.preventDefault();
      const fn = paletteItems[paletteIndex].run;
      closePalette();
      fn();
    }
  });

  authForm?.addEventListener('submit', async (e) => {
    e.preventDefault();
    authError.hidden = true;
    const res = await bus.login(authInput.value);
    if (!res.ok) {
      authError.textContent = res.error;
      authError.hidden = false;
      return;
    }
    authInput.value = '';
  });

  window.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') {
      if (!paletteModal.hidden) {
        e.preventDefault();
        closePalette();
        return;
      }
      if (!pairModal.hidden) {
        e.preventDefault();
        closePair();
        return;
      }
      if (settingsModal && !settingsModal.hidden) {
        e.preventDefault();
        closeSettings();
        return;
      }
    }
    if (!paletteModal.hidden || !pairModal.hidden || !authModal.hidden || (settingsModal && !settingsModal.hidden)) return;
    if (e.metaKey || e.ctrlKey || e.altKey) return;
    if (isTypingTarget(document.activeElement)) return;

    if (e.key === ':') {
      e.preventDefault();
      openPalette();
      return;
    }
    const byKey = VIEWS.find((v) => v.key === e.key);
    if (byKey) {
      e.preventDefault();
      mountView(byKey.id);
      return;
    }
    if (activeModule && typeof activeModule.onKey === 'function') {
      activeModule.onKey(e, bus, host);
    }
  });

  bus.subscribe(() => syncChrome());

  initTheme();
  mountView(resolveInitialView(window.location.search, window.location.hash));
  bus.init();

  if ('serviceWorker' in navigator) {
    navigator.serviceWorker.register('/sw.js', { type: 'module' }).catch(() => {});
  }
}

if (typeof document !== 'undefined') {
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', bootShell, { once: true });
  } else {
    bootShell();
  }
}
