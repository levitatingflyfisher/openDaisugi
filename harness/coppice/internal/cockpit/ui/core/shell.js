/* ==========================================================================
   core/shell.js | Concept D Phone-First Steward + 5 Modular Command HUD Skins
   Primary tabs: Steward Chat | Triage Deck | Command HUD (5 hot-swappable skins:
   Command HUD, Colony Strip, Session Matrix, Belt Graph, Vim Deck).
   ========================================================================== */

import { AgentBus, BACKENDS, escapeHtml } from './bus.js';
import stewardPlugin from '../skins/steward.js';
import roomsPlugin, { COYOTE_TIME_MS, renderWillowRoomDetail } from '../skins/rooms.js';
import triagePlugin from '../skins/triage.js';
import commandPlugin from '../skins/command.js';
import colonyPlugin from '../skins/colony.js';
import sessionPlugin from '../skins/session.js';
import factorioPlugin from '../skins/factorio.js';
import vimdeckPlugin from '../skins/vimdeck.js';

const HUD_SKIN_IDS = new Set(['command', 'colony', 'session', 'factorio', 'vimdeck']);
const HASH_ALIASES = {
  starcraft: 'command',
  hud: 'command',
  minecraft: 'colony',
  kitchen: 'session',
  matrix: 'session',
  belts: 'factorio',
  willow: 'rooms',
  shared: 'rooms',
  console: 'rooms',
};

function fallbackQrSvg() {
  const cells = [
    [0,0],[1,0],[2,0],[3,0],[4,0],[5,0],[6,0],[0,1],[6,1],[0,2],[2,2],[3,2],[4,2],[6,2],[0,3],[2,3],[3,3],[4,3],[6,3],[0,4],[2,4],[3,4],[4,4],[6,4],[0,5],[6,5],[0,6],[1,6],[2,6],[3,6],[4,6],[5,6],[6,6],
    [14,0],[15,0],[16,0],[17,0],[18,0],[19,0],[20,0],[14,1],[20,1],[14,2],[16,2],[17,2],[18,2],[20,2],[14,3],[16,3],[17,3],[18,3],[20,3],[14,4],[16,4],[17,4],[18,4],[20,4],[14,5],[20,5],[14,6],[15,6],[16,6],[17,6],[18,6],[19,6],[20,6],
    [0,14],[1,14],[2,14],[3,14],[4,14],[5,14],[6,14],[0,15],[6,15],[0,16],[2,16],[3,16],[4,16],[6,16],[0,17],[2,17],[3,17],[4,17],[6,17],[0,18],[2,18],[3,18],[4,18],[6,18],[0,19],[6,19],[0,20],[1,20],[2,20],[3,20],[4,20],[5,20],[6,20],
    [8,2],[10,2],[12,2],[9,4],[11,4],[8,6],[10,6],[12,6],[8,8],[9,8],[11,8],[13,8],[15,8],[18,8],[10,10],[12,10],[14,10],[16,10],[19,10],
    [8,12],[9,12],[11,12],[14,12],[17,12],[20,12],[9,14],[11,14],[13,14],[15,14],[18,14],[10,16],[12,16],[15,16],[17,16],[19,16],[8,18],[11,18],[14,18],[16,18],[20,18],[9,20],[12,20],[15,20],[18,20],[20,20]
  ];
  const d = cells.map(([x, y]) => `M${x + 2},${y + 2}h1v1h-1z`).join('');
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 25 25" shape-rendering="crispEdges" role="img" aria-label="Start live Canopy server for scannable QR"><rect width="25" height="25" fill="#ffffff"/><path fill="#111827" d="${d}"/></svg>`;
}

export class PluginHost {
  constructor(bus) {
    this.bus = bus;
    this.plugins = [];
    this.activePlugin = null;
    this.lastHudSkin = 'command';
    this.unmountCurrent = null;

    this.stageEl = document.getElementById('plugin-stage');
    this.desktopNavEl = document.getElementById('shell-tabs-desktop');
    this.mobileNavEl = document.getElementById('shell-tabs-mobile');
    this.hudSkinBarEl = document.getElementById('hud-skin-bar');
    this.alertsBtn = document.getElementById('shell-alerts-btn');
    this.alertsCountEl = document.getElementById('shell-alerts-count');
    this.qrBtn = document.getElementById('shell-qr-btn');
    this.themeBtn = document.getElementById('shell-theme-btn');
    this.themeIconEl = document.getElementById('shell-theme-icon');
    this.paletteBtn = document.getElementById('shell-palette-btn');
    this.transportPill = document.getElementById('shell-transport-pill');
    this.transportLabel = document.getElementById('shell-transport-label');

    this.paletteBackdrop = document.getElementById('cmd-palette-backdrop');
    this.paletteInput = document.getElementById('cmd-palette-input');
    this.paletteList = document.getElementById('cmd-palette-list');
    this.paletteClose = document.getElementById('cmd-palette-close');

    this.transportBackdrop = document.getElementById('transport-backdrop');
    this.transportBody = document.getElementById('transport-body');
    this.transportClose = document.getElementById('transport-close');

    this.willowDrawerBackdrop = document.getElementById('willow-drawer-backdrop');
    this.willowDrawerBody = document.getElementById('willow-drawer-body');

    this.toastStack = document.getElementById('toast-stack');

    this.paletteItems = [];
    this.paletteIndex = 0;

    // Shared Room Drawer coyote-time (~120 ms) and unsent-draft safe-close guard.
    this._willowDrawerWasOpen = false;
    this._willowDrawerOpenedAt = 0;
    this._willowLastInputAt = 0;
    this._willowBackdropDown = false;
    this._willowDraftGuardAt = 0;
    this._willowDraftGuardTimer = null;

    this._bindGlobalControls();
    this._bindKeyboard();
    this.bus.subscribe((_st, kind) => {
      this._syncHeader();
      if (kind !== 'tick') {
        this._syncWillowDrawer();
      }
    });
    this.bus.onToast((t) => this._showToast(t));
  }

  registerPlugin(plugin) {
    if (!plugin || !plugin.id || typeof plugin.mount !== 'function') {
      throw new Error('Invalid plugin definition');
    }
    this.plugins.push(plugin);
    this._renderNav();
  }

  resolveId(rawId) {
    const key = String(rawId || '').trim().toLowerCase();
    const mapped = HASH_ALIASES[key] || key;
    if (this.plugins.some((p) => p.id === mapped)) return mapped;
    return this.plugins[0]?.id || 'steward';
  }

  activate(pluginId, opts = {}) {
    const resolved = this.resolveId(pluginId);
    const next = this.plugins.find((p) => p.id === resolved) || this.plugins[0];
    if (!next) return;
    if (this.activePlugin && this.activePlugin.id === next.id) return;

    if (typeof this.unmountCurrent === 'function') {
      try {
        this.unmountCurrent();
      } catch (err) {
        console.error('Plugin unmount error:', err);
      }
      this.unmountCurrent = null;
    }

    if (HUD_SKIN_IDS.has(next.id)) {
      this.lastHudSkin = next.id;
    }

    this.stageEl.innerHTML = '';
    this.activePlugin = next;
    const cleanup = next.mount(this.stageEl, this.bus, this);
    this.unmountCurrent =
      typeof cleanup === 'function' ? cleanup : typeof next.unmount === 'function' ? () => next.unmount() : null;

    if (location.hash !== '#' + next.id) {
      history.replaceState(null, '', '#' + next.id);
    }

    if (opts.syncServer !== false) {
      this.bus.switchSkinAction(next.id);
    }
    this._renderNav();
    this._syncHeader();
  }

  _renderNav() {
    const activeId = this.activePlugin?.id || 'steward';
    const inHud = HUD_SKIN_IDS.has(activeId);

    // Desktop header: Primary tabs + Modular HUD skin pills
    this.desktopNavEl.innerHTML = this.plugins
      .map((p, i) => {
        const sep = p.id === 'command' ? '<span class="nav-divider" aria-hidden="true"></span>' : '';
        return `${sep}<button type="button" class="skin-tab ${activeId === p.id ? 'active' : ''}" data-plugin="${p.id}" title="${escapeHtml(p.description || p.name)}">
          <span aria-hidden="true">${p.icon}</span>
          <span>${escapeHtml(p.shortName || p.name)}</span>
        </button>`;
      })
      .join('');

    // Phone bottom bar: 4 clean 1-thumb tabs (Steward | Rooms | Triage | Command HUD)
    const pendingCount = this.bus.getPendingCards().length;
    const roomCount = (this.bus.state.willowRooms || []).length;
    const mobileTabs = [
      { id: 'steward', label: 'Steward', icon: '✦', active: activeId === 'steward', badge: '' },
      { id: 'rooms', label: 'Rooms', icon: '⌂', active: activeId === 'rooms', badge: roomCount > 0 ? String(roomCount) : '' },
      { id: 'triage', label: 'Triage', icon: '☑', active: activeId === 'triage', badge: pendingCount > 0 ? String(pendingCount) : '' },
      { id: this.lastHudSkin, label: 'HUD', icon: '⊞', active: inHud, badge: '' },
    ];
    this.mobileNavEl.innerHTML = mobileTabs
      .map(
        (t) => `
      <button type="button" class="mob-tab ${t.active ? 'active' : ''}" data-plugin="${t.id}">
        <span class="mob-icon" aria-hidden="true">${t.icon}</span>
        <span>${escapeHtml(t.label)}${t.badge ? ` <em class="mob-badge">${t.badge}</em>` : ''}</span>
      </button>`
      )
      .join('');

    // Modular HUD Skin Switcher bar (visible when browsing any of the 5 HUD skins)
    const hudSkins = this.plugins.filter((p) => HUD_SKIN_IDS.has(p.id));
    this.hudSkinBarEl.hidden = !inHud;
    this.hudSkinBarEl.innerHTML = hudSkins
      .map(
        (p) => `
      <button type="button" class="hud-skin-pill ${activeId === p.id ? 'active' : ''}" data-plugin="${p.id}">
        <span aria-hidden="true">${p.icon}</span>
        <span>${escapeHtml(p.name)}</span>
      </button>`
      )
      .join('');

    for (const btn of this.desktopNavEl.querySelectorAll('[data-plugin]')) {
      btn.addEventListener('click', () => this.activate(btn.dataset.plugin));
    }
    for (const btn of this.mobileNavEl.querySelectorAll('[data-plugin]')) {
      btn.addEventListener('click', () => this.activate(btn.dataset.plugin));
    }
    for (const btn of this.hudSkinBarEl.querySelectorAll('[data-plugin]')) {
      btn.addEventListener('click', () => this.activate(btn.dataset.plugin));
    }
  }

  _syncHeader() {
    const st = this.bus.state;
    const pending = this.bus.getPendingCards().length;
    this.alertsCountEl.textContent = String(pending);
    this.alertsBtn.classList.toggle('clear', pending === 0);

    this.themeIconEl.textContent = st.theme === 'dark' ? 'Light' : 'Dark';

    const lockTag = st.authRequired && !st.authenticated ? ' · LOCKED' : '';
    this.transportLabel.textContent = (st.transportLabel || (st.transportMode === 'live' ? 'LIVE · SSE' : 'Snapshot')) + lockTag;
    this.transportPill.className = `mode-pill ${
      st.transportMode === 'live'
        ? st.liveConnected
          ? st.authRequired && !st.authenticated
            ? 'mode-warn'
            : 'mode-live'
          : 'mode-warn'
        : 'mode-snapshot'
    }`;

    // Keep mobile triage badge fresh
    const badgeEl = this.mobileNavEl.querySelector('.mob-badge');
    if (badgeEl && pending === 0) {
      this._renderNav();
    } else if (!badgeEl && pending > 0) {
      this._renderNav();
    } else if (badgeEl && badgeEl.textContent !== String(pending)) {
      badgeEl.textContent = String(pending);
    }
  }

  _bindGlobalControls() {
    this.alertsBtn.addEventListener('click', () => {
      this.activate('triage');
      this.bus.jumpNextBlocked();
    });

    this.qrBtn.addEventListener('click', () => this.openTransportModal());
    this.transportPill.addEventListener('click', () => this.openTransportModal());
    this.themeBtn.addEventListener('click', () => this.bus.toggleTheme());
    this.paletteBtn.addEventListener('click', () => this.openPalette());
    this.paletteClose.addEventListener('click', () => this.closePalette());
    this.paletteBackdrop.addEventListener('click', (e) => {
      if (e.target === this.paletteBackdrop) this.closePalette();
    });

    this.transportClose.addEventListener('click', () => this.closeTransportModal());
    this.transportBackdrop.addEventListener('click', (e) => {
      if (e.target === this.transportBackdrop) this.closeTransportModal();
    });

    if (this.willowDrawerBackdrop) {
      this.willowDrawerBackdrop.addEventListener('pointerdown', (e) => {
        this._willowBackdropDown = e.target === this.willowDrawerBackdrop;
      });
      this.willowDrawerBackdrop.addEventListener('click', (e) => {
        const startedOnBackdrop = this._willowBackdropDown;
        this._willowBackdropDown = false;
        if (startedOnBackdrop && e.target === this.willowDrawerBackdrop) {
          this.requestCloseWillowDrawer('backdrop');
        }
      });
    }

    if (this.willowDrawerBody) {
      this.willowDrawerBody.addEventListener('input', () => this._noteWillowDrawerInput());
      this.willowDrawerBody.addEventListener('keydown', (e) => {
        if (e.key !== 'Escape') this._noteWillowDrawerInput();
      });
    }

    this.paletteInput.addEventListener('input', () => this._renderPaletteSuggestions());
    this.paletteInput.addEventListener('keydown', (e) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        this.closePalette();
      } else if (e.key === 'ArrowDown') {
        e.preventDefault();
        this.paletteIndex = Math.min(this.paletteItems.length - 1, this.paletteIndex + 1);
        this._highlightPalette();
      } else if (e.key === 'ArrowUp') {
        e.preventDefault();
        this.paletteIndex = Math.max(0, this.paletteIndex - 1);
        this._highlightPalette();
      } else if (e.key === 'Enter') {
        e.preventDefault();
        const raw = this.paletteInput.value.trim();
        if (raw) this.executeCommand(raw);
        else if (this.paletteItems[this.paletteIndex]) this.executeCommand(this.paletteItems[this.paletteIndex].cmd);
        this.closePalette();
      }
    });
  }

  _bindKeyboard() {
    window.addEventListener('keydown', (e) => {
      if (!this.paletteBackdrop.hidden) return;
      if (this.willowDrawerBackdrop && !this.willowDrawerBackdrop.hidden) {
        if (e.key === 'Escape') {
          e.preventDefault();
          this.requestCloseWillowDrawer('escape');
        }
        return;
      }
      if (!this.transportBackdrop.hidden) {
        if (e.key === 'Escape') this.closeTransportModal();
        return;
      }

      if (e.key === 'F1') {
        e.preventDefault();
        this.bus.jumpNextBlocked();
        return;
      }

      const tag = (e.target && e.target.tagName) || '';
      const isTyping = tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || e.target?.isContentEditable;
      if (isTyping) return;
      if (e.metaKey || e.ctrlKey || e.altKey) return;

      if (e.key === ':') {
        e.preventDefault();
        this.openPalette();
        return;
      }

      if (e.key === 'p') {
        e.preventDefault();
        this.openTransportModal();
        return;
      }

      if (e.key === 't') {
        e.preventDefault();
        this.bus.toggleTheme();
        return;
      }

      // Let active skin handle [1-5] control groups, j/k, etc. first.
      if (this.activePlugin && typeof this.activePlugin.onKey === 'function') {
        const handled = this.activePlugin.onKey(e, this.bus, this);
        if (handled === true) return;
      }
    });
  }

  openPalette(prefill = '') {
    this.paletteBackdrop.hidden = false;
    this.paletteInput.value = prefill;
    this.paletteIndex = 0;
    this._renderPaletteSuggestions();
    setTimeout(() => this.paletteInput.focus(), 10);
  }

  closePalette() {
    this.paletteBackdrop.hidden = true;
  }

  _renderPaletteSuggestions() {
    const q = this.paletteInput.value.trim().toLowerCase();
    const baseCommands = [
      { cmd: 'skin steward', desc: 'Tab 1: Live Phone Steward Chat' },
      { cmd: 'skin rooms', desc: 'Shared Rooms: Willow causal branch feed, blobs, and sync' },
      { cmd: 'skin triage', desc: 'Triage Deck: 1-Thumb Decision Cards + GO/HOLD Fleet Lamps' },
      { cmd: 'skin command', desc: 'HUD 1: Command HUD (Minimap + [1-5] Groups + F1 Jump)' },
      { cmd: 'skin colony', desc: 'HUD 2: Colony Strip (Pawn Bar + 1-4 Priority Matrix)' },
      { cmd: 'skin session', desc: 'HUD 3: Session Matrix (Venture x Stage Clip Launcher)' },
      { cmd: 'skin factorio', desc: 'HUD 4: Belt Graph (Throughput Conveyor View)' },
      { cmd: 'skin vimdeck', desc: 'HUD 5: Vim Deck (Pure Monospace Keyboard Instrument)' },
      { cmd: 'summary', desc: 'Run 1-tap Status Summary' },
      { cmd: 'repo', desc: 'Inspect local git repository status' },
      { cmd: 'digest', desc: 'View Shared Rooms Digest' },
      { cmd: 'approve', desc: 'Approve top pending approval' },
      { cmd: 'defer', desc: 'Defer top pending approval' },
      { cmd: 'pair', desc: 'Open Mobile Pairing QR & Token Login' },
      { cmd: 'theme light', desc: 'Switch to editorial light theme' },
      { cmd: 'theme dark', desc: 'Switch to obsidian dark theme' },
    ];

    this.paletteItems = baseCommands.filter(
      (c) => !q || c.cmd.toLowerCase().includes(q) || c.desc.toLowerCase().includes(q)
    );
    this.paletteIndex = 0;

    this.paletteList.innerHTML = this.paletteItems
      .map(
        (c, i) => `
      <button type="button" class="palette-item ${i === 0 ? 'selected' : ''}" data-cmd="${escapeHtml(c.cmd)}">
        <code>:${escapeHtml(c.cmd)}</code>
        <small>${escapeHtml(c.desc)}</small>
      </button>`
      )
      .join('');

    for (const el of this.paletteList.querySelectorAll('.palette-item')) {
      el.addEventListener('click', () => {
        this.executeCommand(el.dataset.cmd);
        this.closePalette();
      });
    }
  }

  _highlightPalette() {
    const items = this.paletteList.querySelectorAll('.palette-item');
    items.forEach((el, idx) => el.classList.toggle('selected', idx === this.paletteIndex));
  }

  executeCommand(raw) {
    const parts = raw.trim().split(/\s+/);
    const verb = (parts[0] || '').toLowerCase();

    if (verb === 'skin' || verb === 's') {
      const target = (parts[1] || '').toLowerCase();
      const resolved = HASH_ALIASES[target] || target;
      const match = this.plugins.find((p) => p.id.startsWith(resolved) || p.name.toLowerCase().startsWith(resolved));
      if (match) this.activate(match.id);
      else this.bus.notifyToast(`Unknown skin: ${target}`, 'warn');
      return;
    }

    if (verb === 'rooms' || verb === 'willow') {
      this.activate('rooms');
      return;
    }

    if (verb === 'summary' || verb === 'status') {
      this.activate('steward');
      this.bus.runQuickAction('status_summary');
      return;
    }
    if (verb === 'repo') {
      this.activate('steward');
      this.bus.runQuickAction('inspect_repo', { repo: parts[1] || this.bus.state.selectedRepo });
      return;
    }
    if (verb === 'digest') {
      this.activate('steward');
      this.bus.runQuickAction('room_digest');
      return;
    }

    if (verb === 'pause') {
      this.bus.pauseLane(parts[1] || this.bus.state.selectedPillarId);
      return;
    }
    if (verb === 'resume') {
      this.bus.resumeLane(parts[1] || this.bus.state.selectedPillarId);
      return;
    }
    if (verb === 'pin') {
      const task = parts.slice(1).join(' ');
      if (task) this.bus.pinTask(task);
      return;
    }
    if (verb === 'pair' || verb === 'qr') {
      this.openTransportModal();
      return;
    }
    if (verb === 'approve' || verb === 'a') {
      const c = this.bus.getPendingCards()[0];
      if (c) this.bus.answerCard(c.id, 'approved');
      else this.bus.notifyToast('No pending approvals to approve', 'info');
      return;
    }
    if (verb === 'defer' || verb === 'd') {
      const c = this.bus.getPendingCards()[0];
      if (c) this.bus.answerCard(c.id, 'deferred');
      else this.bus.notifyToast('No pending approvals to defer', 'info');
      return;
    }
    if (verb === 'backend' || verb === 'model') {
      const b = BACKENDS.find((x) => x === (parts[1] || '').toLowerCase());
      if (b) this.bus.setBackend(b);
      else this.bus.notifyToast(`Backends: ${BACKENDS.join(', ')}`, 'warn');
      return;
    }
    if (verb === 'theme') {
      const m = (parts[1] || '').toLowerCase();
      if (m === 'dark' || m === 'light') this.bus.setTheme(m);
      else this.bus.toggleTheme();
      return;
    }

    this.activate('steward');
    this.bus.sendStewardMessage(raw);
  }

  openTransportModal() {
    this.transportBackdrop.hidden = false;
    const st = this.bus.state;
    const isLive = st.transportMode === 'live';
    const host = st.host || {};
    const sh = st.siteHealth;
    const adaptersHtml = (st.adapters || []).map((a) => `<span class="pill-badge">${escapeHtml(a)}</span>`).join(' ');
    const qrVisual =
      isLive && st.pairing && st.pairing.qr_endpoint
        ? `<img src="${escapeHtml(st.pairing.qr_endpoint)}" alt="Mobile Pairing QR Code" class="pair-qr-img">`
        : `<div class="pair-qr-svg">${fallbackQrSvg()}</div>`;

    const auditRows = (st.audit || [])
      .slice(-5)
      .reverse()
      .map(
        (e) =>
          `<div><code>#${e.seq}</code> <strong>${escapeHtml(e.action)}</strong> ${escapeHtml(e.target || '')} <span style="color:${e.accepted ? 'var(--ok)' : 'var(--danger)'}">${e.accepted ? 'OK' : 'DENIED'}</span></div>`
      )
      .join('');

    this.transportBody.innerHTML = `
      <div class="pair-grid">
        <div class="pair-qr-box">
          ${qrVisual}
          <div class="pair-qr-caption">${isLive ? 'Scan on Tailscale phone' : 'Start live server for real QR'}</div>
        </div>
        <div class="pair-info-col">
          <div class="transport-card">
            <div style="display:flex;align-items:center;justify-content:space-between;gap:8px;flex-wrap:wrap">
              <strong>Mode: ${isLive ? 'LIVE Canopy (SSE)' : 'Workshop Snapshot'}</strong>
              <span class="pill-badge">${escapeHtml(st.lastUpdated || '')}</span>
            </div>
            <p style="margin:6px 0 0;color:var(--fg-muted);font-size:.82rem">
              ${
                isLive
                  ? `Streaming live telemetry, Shared Rooms, and Steward turns from ${escapeHtml(st.hostname)}.`
                  : 'Connect to live Canopy on Tailscale :8091 for real Steward turns, Shared Rooms, and Pando logging.'
              }
            </p>
            <pre>${escapeHtml(st.pairing?.tailscale_cmd || 'coppice --bind-tailscale-http --addr <tailscale-ip>:8091')}</pre>
          </div>

          <div class="transport-card">
            <strong>Live Host &amp; Site Telemetry</strong>
            <div style="display:flex;gap:5px;flex-wrap:wrap;margin-top:6px">${adaptersHtml}</div>
            <div style="font-family:var(--font-mono);font-size:.75rem;color:var(--fg-muted);margin-top:8px">
              Load ${Number(host.load_1 || 0).toFixed(2)} | RAM ${host.mem_used_pct || 0}% (${host.mem_used_mb || 0}/${host.mem_total_mb || 0} MB) | Disk ${host.disk_free_gb || 0} GB free${sh ? ` | Sites ${sh.green}/${sh.total} GO` : ''}
            </div>
          </div>
        </div>
      </div>

      ${
        isLive
          ? `<div class="transport-card">
              <strong>Session Unlock (Bearer Token -> HttpOnly Cookie)</strong>
              <p style="margin:4px 0 0;font-size:.78rem;color:var(--fg-muted)">
                Status: <strong style="color:${st.authenticated ? 'var(--ok)' : 'var(--warn)'}">${st.authenticated ? 'Authenticated' : 'Locked'}</strong>
              </p>
              <form id="tr-token-form" style="display:flex;gap:6px;margin-top:6px">
                <input type="password" id="tr-token-input" value="" placeholder="Paste Canopy token..." style="flex:1;min-width:0;padding:8px 10px;border-radius:8px;border:1px solid var(--border-strong);background:var(--bg-elev);outline:none">
                <button type="submit" class="btn btn-primary">Unlock</button>
              </form>
            </div>`
          : ''
      }

      ${
        auditRows
          ? `<div class="transport-card">
              <strong>Action Audit Ring (Latest 5)</strong>
              <div style="font-family:var(--font-mono);font-size:.75rem;display:grid;gap:3px;margin-top:6px">${auditRows}</div>
            </div>`
          : ''
      }
    `;

    const tokForm = document.getElementById('tr-token-form');
    if (tokForm) {
      tokForm.addEventListener('submit', async (e) => {
        e.preventDefault();
        const inp = document.getElementById('tr-token-input');
        const ok = await this.bus.loginWithToken(inp ? inp.value : '');
        if (ok) this.closeTransportModal();
      });
    }
  }

  closeTransportModal() {
    this.transportBackdrop.hidden = true;
  }

  _noteWillowDrawerInput() {
    this._willowLastInputAt = Date.now();
    if (this._willowDraftGuardAt > 0) {
      this._clearWillowDraftGuard(false);
    }
  }

  _isWillowDraftGuardActive() {
    return this._willowDraftGuardAt > 0 && Date.now() - this._willowDraftGuardAt < 3000;
  }

  _clearWillowDraftGuard(rerender = true) {
    const wasActive = this._willowDraftGuardAt > 0;
    this._willowDraftGuardAt = 0;
    if (this._willowDraftGuardTimer) {
      clearTimeout(this._willowDraftGuardTimer);
      this._willowDraftGuardTimer = null;
    }
    if (rerender && wasActive && this.bus.state.willowDrawerOpen) {
      this._syncWillowDrawer();
    }
  }

  _hasUnsentWillowDrawerDraft() {
    const room = this.bus.state.activeWillowRoom;
    const saved = room ? this.bus.getWillowDraft(room).trim() : '';
    const liveInput = this.willowDrawerBody?.querySelector('#wl-msg-input');
    const liveVal = liveInput ? String(liveInput.value || '').trim() : '';
    return saved.length > 0 || liveVal.length > 0;
  }

  requestCloseWillowDrawer(source = 'button', opts = {}) {
    if (!this.bus.state.willowDrawerOpen) return false;
    const now = Date.now();
    const activeRoom = this.bus.state.activeWillowRoom;

    // 120 ms coyote-time forgiveness on backdrop clicks and Escape immediately
    // after opening a Pavilion or typing in the drawer composer.
    if (!opts.force && (source === 'backdrop' || source === 'escape')) {
      if (now - this._willowDrawerOpenedAt < COYOTE_TIME_MS) {
        return false;
      }
      if (now - this._willowLastInputAt < COYOTE_TIME_MS) {
        return false;
      }
    }

    // Safe-close guard when an unsent draft exists in the composer so a stray
    // double-click or 1-pixel cursor slip never discards active typing.
    if (!opts.force && this._hasUnsentWillowDrawerDraft()) {
      if (!this._isWillowDraftGuardActive()) {
        this._willowDraftGuardAt = now;
        if (this._willowDraftGuardTimer) clearTimeout(this._willowDraftGuardTimer);
        this._willowDraftGuardTimer = setTimeout(() => {
          this._clearWillowDraftGuard(true);
        }, 3000);
        if (activeRoom) {
          this.bus.triggerWillowImpact(activeRoom, 'deny');
        } else {
          this._syncWillowDrawer();
        }
        return false;
      }
      // Require at least COYOTE_TIME_MS between arming and confirming close so
      // a rapid stray double-click cannot slip past the draft guard.
      if (now - this._willowDraftGuardAt < COYOTE_TIME_MS) {
        return false;
      }
    }

    if (opts.discardDraft && activeRoom) {
      this.bus.setWillowDraft(activeRoom, '');
    }
    this._clearWillowDraftGuard(false);
    this.bus.closeWillowDrawer();
    return true;
  }

  _syncWillowDrawer() {
    if (!this.willowDrawerBackdrop || !this.willowDrawerBody) return;
    const open = Boolean(this.bus.state.willowDrawerOpen);
    if (open && !this._willowDrawerWasOpen) {
      this._willowDrawerOpenedAt = Date.now();
      this._willowBackdropDown = false;
      this._clearWillowDraftGuard(false);
    } else if (!open && this._willowDrawerWasOpen) {
      this._willowBackdropDown = false;
      this._clearWillowDraftGuard(false);
    }
    this._willowDrawerWasOpen = open;
    this.willowDrawerBackdrop.hidden = !open;
    if (!open) return;
    renderWillowRoomDetail(this.willowDrawerBody, this.bus, this.bus.state.activeWillowRoom, {
      preserveScroll: true,
      draftGuardActive: this._isWillowDraftGuardActive(),
      onClose: () => this.requestCloseWillowDrawer('button'),
      onKeepEditing: () => this._clearWillowDraftGuard(true),
      onDiscardAndClose: () => this.requestCloseWillowDrawer('discard', { force: true, discardDraft: true }),
      onComposerActivity: () => this._noteWillowDrawerInput(),
    });
  }

  _showToast(t) {
    const el = document.createElement('div');
    el.className = `toast ${t.tone || ''}`;
    el.textContent = t.message;
    this.toastStack.appendChild(el);
    setTimeout(() => {
      el.style.opacity = '0';
      el.style.transition = 'opacity 0.2s';
      setTimeout(() => el.remove(), 220);
    }, 2800);
  }
}

/* ==========================================================================
   Bootstrap Host & Register Concept D Tabs + All 5 Modular HUD Skins
   ========================================================================== */

const bus = new AgentBus();
const host = new PluginHost(bus);

window.Canopy = { bus, host };
window.CoppiceCockpit = window.Canopy;

host.registerPlugin(stewardPlugin);
host.registerPlugin(roomsPlugin);
host.registerPlugin(triagePlugin);
host.registerPlugin(commandPlugin);
host.registerPlugin(colonyPlugin);
host.registerPlugin(sessionPlugin);
host.registerPlugin(factorioPlugin);
host.registerPlugin(vimdeckPlugin);

const params = new URLSearchParams(location.search);
if (params.get('theme') === 'light') {
  bus.setTheme('light');
} else {
  bus.setTheme('dark');
}

const viewParam = (params.get('view') || '').toLowerCase();
const tabParam = (params.get('tab') || '').toLowerCase();
if (viewParam === 'console') {
  document.getElementById('arcade-root')?.classList.add('canopy-console-mode');
}

const initialHash = location.hash.replace(/^#/, '');
const startId =
  initialHash && !initialHash.includes('token=')
    ? host.resolveId(initialHash)
    : tabParam
      ? host.resolveId(tabParam)
      : viewParam === 'console'
        ? 'rooms'
        : 'steward';
host.activate(startId, { syncServer: false });

window.addEventListener('hashchange', () => {
  const h = location.hash.replace(/^#/, '');
  if (h && !h.includes('token=')) {
    host.activate(h);
  }
});
