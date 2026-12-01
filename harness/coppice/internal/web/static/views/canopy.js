// View 5: Canopy (Embedded Kyoto Zen Garden 2.5D Dimetric Spatial Map)
// Driven by core/kyoto_composer.js with Pack A (stepping-stone paths, arched
// hinoki bridges, karesansui sand, koi pools, mossy stream banks), Pack B
// (hexagonal Willow Room pavilion k10_willow_room_pavilion, stone toro lanterns,
// tsukubai basin, cedar torii gate, bamboo fences, sakura, moso bamboo), and
// base Kyoto pavilions/flora.
// Maps live bus.state workspaces -> pavilions, conversations -> active figures,
// pending approvals -> glowing amber lanterns, rooms -> Willow pavilions.

import { escapeHtml, stateLabel } from '../core/bus.js';
import {
  KyotoGardenRenderer,
  SKINS,
  composeKyotoWorld,
  isoToWorld,
  loadGardenAssets,
} from '../core/kyoto_composer.js';

export const CANOPY_SKIN_STORAGE_KEY = 'coppice.canopy.skin';
export const CANOPY_VR_STORAGE_KEY = 'coppice.canopy.vr';

export const CANOPY_RESIDENTS_FALLBACK = [
  {
    id: 'planner',
    slug: 'planner',
    pack: 'software-factory',
    source: 'pack',
    name: 'Planner',
    title: 'Architecture & Spec',
    badge: 'PLAN',
    accent: '#2d7d9a',
    command: 'sprig --persona planner',
    domain: 'Task decomposition, interface contracts, migration sequencing, and scope discipline',
    quote: 'Write the interface contract and acceptance test first; then build only what proves it.',
    file: 'portraits/packs/software-factory/planner.webp',
    file128: 'portraits/packs/software-factory/planner-128.webp',
  },
  {
    id: 'builder',
    slug: 'builder',
    pack: 'software-factory',
    source: 'pack',
    name: 'Builder',
    title: 'Implementation Engineer',
    badge: 'BUILD',
    accent: '#b86b35',
    command: 'sprig --persona builder',
    domain: 'Focused code changes, bug fixes, refactoring, and clean dependency hygiene',
    quote: 'Read the file first, keep the diff narrow, and leave the tree cleaner than you found it.',
    file: 'portraits/packs/software-factory/builder.webp',
    file128: 'portraits/packs/software-factory/builder-128.webp',
  },
  {
    id: 'verifier',
    slug: 'verifier',
    pack: 'software-factory',
    source: 'pack',
    name: 'Verifier',
    title: 'Formal & Test QA',
    badge: 'VERIFY',
    accent: '#2e8b57',
    command: 'sprig --persona verifier',
    domain: 'Property testing, Z3 envelope verification, regression suites, and counterexample search',
    quote: 'Unverified code is a hypothesis. Reproduce the failure, lock it in a test, then prove the fix.',
    file: 'portraits/packs/software-factory/verifier.webp',
    file128: 'portraits/packs/software-factory/verifier-128.webp',
  },
  {
    id: 'systems-perf',
    slug: 'systems-perf',
    pack: 'software-factory',
    source: 'pack',
    name: 'Systems Perf',
    title: 'Roofline & Runtime',
    badge: 'PERF',
    accent: '#3ca374',
    command: 'sprig --persona systems-perf',
    domain: 'Memory bandwidth, CPU roofline bounds, latency profiling, storage engines, and sync hot paths',
    quote: 'Count the bytes moved and the syscalls spent before touching a single loop.',
    file: 'portraits/packs/software-factory/systems-perf.webp',
    file128: 'portraits/packs/software-factory/systems-perf-128.webp',
  },
  {
    id: 'warden-auditor',
    slug: 'warden-auditor',
    pack: 'software-factory',
    source: 'pack',
    name: 'Warden Auditor',
    title: 'Security & Policy',
    badge: 'WARDEN',
    accent: '#3b6ea5',
    command: 'sprig --persona warden-auditor',
    domain: 'Fail-closed Warden envelopes, least-privilege capabilities, secret hygiene, and outbound approval gates',
    quote: 'Default deny, verify every boundary, and require human eyes on irreversible actions.',
    file: 'portraits/packs/software-factory/warden-auditor.webp',
    file128: 'portraits/packs/software-factory/warden-auditor-128.webp',
  },
  {
    id: 'release-ops',
    slug: 'release-ops',
    pack: 'software-factory',
    source: 'pack',
    name: 'Release Ops',
    title: 'CI & Deployment',
    badge: 'OPS',
    accent: '#c85a32',
    command: 'sprig --persona release-ops',
    domain: 'Build reproducibility, release signing, CI pipelines, rollback checks, and service health',
    quote: 'Green tests, clean checksums, verified rollback plan, then ship.',
    file: 'portraits/packs/software-factory/release-ops.webp',
    file128: 'portraits/packs/software-factory/release-ops-128.webp',
  },
];

export function resolveInitialVRComfort(search = '', storage = null) {
  try {
    const params = new URLSearchParams(search || '');
    const q = (params.get('vr') || '').trim().toLowerCase();
    if (q === '1' || q === 'true') return true;
    if (q === '0' || q === 'false') return false;
  } catch {
    // Ignore malformed query strings
  }
  try {
    const saved = storage && typeof storage.getItem === 'function' ? storage.getItem(CANOPY_VR_STORAGE_KEY) : '';
    if (saved === '1' || saved === 'true') return true;
  } catch {
    // Ignore storage access errors
  }
  return false;
}

export function resolveInitialCanopySkin(search = '', storage = null) {
  try {
    const params = new URLSearchParams(search || '');
    const fromQuery = params.get('skin');
    if (fromQuery && SKINS[fromQuery]) return fromQuery;
  } catch {
    // Ignore malformed query strings
  }
  try {
    const saved = storage && typeof storage.getItem === 'function' ? storage.getItem(CANOPY_SKIN_STORAGE_KEY) : '';
    if (saved && SKINS[saved]) return saved;
  } catch {
    // Ignore storage access errors
  }
  return 'kyoto';
}

export function resolveShowMotionGrid(search = '') {
  try {
    const params = new URLSearchParams(search || '');
    const val = (params.get('grid') || '').trim().toLowerCase();
    return val === '1' || val === 'true';
  } catch {
    return false;
  }
}

export function isoToScreen(gx, gy) {
  return isoToWorld(gx, gy, 0);
}

export function buildComposerInput(state) {
  const conversations = Array.isArray(state?.conversations) ? state.conversations : [];
  const approvals = Array.isArray(state?.approvals) ? state.approvals : [];
  const rooms = Array.isArray(state?.rooms) ? state.rooms : [];
  let workspaces = Array.isArray(state?.workspaces) ? state.workspaces : [];

  if (workspaces.length === 0 && conversations.length > 0) {
    const byName = new Map();
    for (const c of conversations) {
      const name = c.workspace || 'workspace';
      if (!byName.has(name)) {
        byName.set(name, {
          id: name.toLowerCase(),
          name,
          conversation_ids: [],
          active_count: 0,
          needs_you_count: 0,
        });
      }
      const ws = byName.get(name);
      ws.conversation_ids.push(c.id);
      if (c.state === 'working' || c.state === 'needs_you') ws.active_count++;
      if (c.state === 'needs_you') ws.needs_you_count++;
    }
    workspaces = Array.from(byName.values());
  }

  const wsIdByName = new Map();
  const mappedWorkspaces = workspaces.map((ws, idx) => {
    const id = String(ws.id || ws.name || `ws-${idx}`);
    wsIdByName.set(String(ws.name || '').toLowerCase(), id);
    const wsConvs = conversations.filter(
      (c) => (ws.conversation_ids || []).includes(c.id) || String(c.workspace || '').toLowerCase() === String(ws.name || '').toLowerCase(),
    );
    const primaryConv =
      wsConvs.find((c) => c.state === 'needs_you') ||
      wsConvs.find((c) => c.state === 'working') ||
      wsConvs[0] ||
      null;
    const categories = ['platform', 'craft', 'knowledge', 'docs', 'apps', 'sanctuary'];
    return {
      id,
      name: ws.name || id,
      category: categories[idx % categories.length],
      status: ws.needs_you_count > 0 ? 'building' : ws.active_count > 0 ? 'active' : 'calm',
      summary: `${wsConvs.length} conversation${wsConvs.length === 1 ? '' : 's'}`,
      activeAgents: Number(ws.active_count || 0),
      primaryConversationId: primaryConv ? primaryConv.id : '',
    };
  });

  const mappedConversations = conversations.map((c) => {
    const wsId = wsIdByName.get(String(c.workspace || '').toLowerCase()) || String(c.workspace || '').toLowerCase();
    return {
      id: c.id,
      title: c.title || c.id,
      agent: c.agent || 'agent',
      workspace: c.workspace || '',
      workspaceId: wsId,
      state: c.state || 'idle',
      summary: c.last_message || '',
    };
  });

  const mappedApprovals = approvals.map((a) => {
    const wsId = wsIdByName.get(String(a.workspace || '').toLowerCase()) || String(a.workspace || '').toLowerCase();
    return {
      id: a.id || a.tool_use_id,
      workspaceId: wsId,
      conversationId: a.conversation_id || '',
      title: a.tool || 'Approval',
      detail: a.summary || a.command || 'Approval needed',
      priority: a.tier === 'permanent' ? 'high' : 'normal',
    };
  });

  const mappedRooms = rooms.map((rm) => {
    const heads = Array.isArray(rm.heads) ? rm.heads : [];
    const eventCount = Number(rm.event_count || 0);
    return {
      id: rm.name,
      name: rm.name,
      subtitle: `${eventCount} event${eventCount === 1 ? '' : 's'}`,
      role: rm.latest_summary || 'Shared Willow room pavilion',
      latestSummary: rm.latest_summary || '',
      heads,
      headsCount: heads.length,
      status: heads.length > 1 ? 'active' : 'calm',
      eventCount,
      branched: heads.length > 1,
      hasRemote: Boolean(rm.has_remote),
    };
  });

  return {
    workspaces: mappedWorkspaces,
    conversations: mappedConversations,
    approvals: mappedApprovals,
    rooms: mappedRooms,
  };
}

// Deterministic layout summary helper used by Accessible List view and unit tests.
export function buildCanopyLayout(state, seed = 42) {
  const input = buildComposerInput(state);
  const world = composeKyotoWorld(input, { seed });
  const pavilions = world.pavilions
    .filter((p) => p.kind === 'workspace')
    .map((p) => ({
      kind: 'workspace',
      id: p.id,
      name: p.name,
      gx: p.gx,
      gy: p.gy,
      spriteId: p.spriteId,
      conversationCount: (p.conversations || []).length,
      activeCount: Number(p.data?.activeAgents || 0),
      needsCount: (p.approvals || []).length,
      primaryConversationId: p.data?.primaryConversationId || p.conversations?.[0]?.id || '',
    }));
  const teaPavilions = world.pavilions
    .filter((p) => p.kind === 'room')
    .map((p) => ({
      kind: 'room',
      id: p.id,
      name: p.name,
      gx: p.gx,
      gy: p.gy,
      spriteId: 'k10_willow_room_pavilion',
      eventCount: Number(p.data?.eventCount || 0),
      headsCount: Number(p.data?.headsCount || p.data?.heads?.length || 0),
      branched: Boolean(p.data?.branched),
      latestSummary: p.data?.latestSummary || '',
    }));
  const figures = world.visitors.map((v) => ({
    kind: 'conversation',
    id: v.id,
    title: v.title,
    agent: v.name,
    workspace: v.data?.workspace || '',
    state: v.state,
    gx: v.gx,
    gy: v.gy,
  }));
  const lanterns = world.pavilions
    .filter((p) => p.approvals && p.approvals.length > 0)
    .map((p) => ({
      kind: 'approval',
      id: p.approvals[0].id,
      conversationId: p.approvals[0].conversationId || p.data?.primaryConversationId || '',
      workspace: p.name,
      count: p.approvals.length,
      summary: p.approvals[0].detail || p.approvals[0].title,
      gx: p.gx,
      gy: p.gy,
    }));
  return { pavilions, figures, lanterns, teaPavilions, stats: world.stats };
}

export function canopyStateFingerprint(st, seed = 42) {
  const ws = (st?.workspaces || []).map((w) => `${w.id}:${w.active_count}:${w.needs_you_count}`).join(',');
  const cv = (st?.conversations || []).map((c) => `${c.id}:${c.state}`).join(',');
  const ap = (st?.approvals || []).map((a) => a.id).join(',');
  const rm = (st?.rooms || [])
    .map((r) => {
      const headsLen = Array.isArray(r.heads) ? r.heads.length : 0;
      return `${r.name}:${Number(r.event_count || 0)}:${headsLen}:${r.latest_summary || ''}`;
    })
    .join(',');
  return `${seed}|${ws}|${cv}|${ap}|${rm}`;
}

export function subscribeCanopyBus(bus, onRefresh) {
  return bus.subscribe((st, kind) => {
    if (!kind || kind === 'state' || kind === 'rooms') {
      onRefresh(st, kind || 'state');
    }
  });
}

let cachedAssetsPromise = null;

function getGardenAssets() {
  if (!cachedAssetsPromise) {
    cachedAssetsPromise = loadGardenAssets({
      baseUrl: '/skins/kyoto-garden',
      floraBaseUrl: '/skins/kyoto-garden/base_flora',
      packPathsUrl: '/skins/kyoto-garden/pack_paths',
      packFloraUrl: '/skins/kyoto-garden/pack_flora_props',
      romanVillaUrl: '/skins/roman-villa',
    });
  }
  return cachedAssetsPromise;
}

export default {
  id: 'canopy',
  name: 'Canopy',

  mount(root, bus, host) {
    let listMode = false;
    let lighting = host.getTheme() === 'dark' ? 'night' : 'day';
    const initialSearch = typeof window !== 'undefined' ? window.location.search : '';
    const initialStorage = typeof window !== 'undefined' ? window.localStorage : null;
    let skin = resolveInitialCanopySkin(initialSearch, initialStorage);
    let vrComfort = resolveInitialVRComfort(initialSearch, initialStorage);
    let residents = [...CANOPY_RESIDENTS_FALLBACK];
    let packs = [
      { id: 'software-factory', name: 'Software Factory', count: 6 },
      { id: 'research-lab', name: 'Research Lab', count: 5 },
      { id: 'craft-studio', name: 'Craft Studio', count: 5 },
    ];
    let avatars = CANOPY_RESIDENTS_FALLBACK.map((r) => ({
      id: `${r.pack || 'software-factory'}/${r.id}`,
      pack: r.pack || 'software-factory',
      name: r.name,
      file: r.file,
      file128: r.file128,
    }));
    let activePack = 'software-factory';
    let overlayActive = false;
    let personasLoadedFromAPI = false;
    let personasLoadingFromAPI = false;
    let activeResidentId = 'planner';
    let requestedResidentId = '';
    let requestedPack = '';
    let drawerOpen = false;
    let creatingResident = false;
    let selectedNewAvatar = 'software-factory/planner';
    try {
      const sp = new URLSearchParams(initialSearch);
      const reqRes = (sp.get('resident') || '').trim().toLowerCase();
      if (reqRes) {
        requestedResidentId = reqRes;
        if (residents.some((r) => r.id === reqRes)) activeResidentId = reqRes;
      }
      const reqPack = (sp.get('pack') || '').trim().toLowerCase();
      if (reqPack) requestedPack = reqPack;
      const reqDrawer = (sp.get('drawer') || '').trim().toLowerCase();
      if (reqDrawer === '1' || reqDrawer === 'true') drawerOpen = true;
    } catch {
      // Ignore query parse failures
    }
    let seed = 42;
    let isVisible = true;
    let isMounted = true;
    let dragging = false;
    let movedDuringDrag = false;
    let dragStartX = 0;
    let dragStartY = 0;
    let lastFingerprint = '';
    let world = null;
    let selectedItem = null;
    let roomCycleIndex = 0;

    root.innerHTML = `
      <div class="cn-view ${vrComfort ? 'vr-comfort' : ''}" id="cn-view">
        <div class="cn-toolbar" role="toolbar" aria-label="Canopy controls">
          <div class="cn-toolbar-left">
            <strong class="cn-brand-title">Canopy</strong>
            <div class="cn-skin-toggle" role="group" aria-label="Canopy skin">
              <button type="button" class="cn-skin-btn cn-hit" id="cn-skin-kyoto" data-skin="kyoto" aria-pressed="true">Kyoto</button>
              <button type="button" class="cn-skin-btn cn-hit" id="cn-skin-roman" data-skin="roman-villa" aria-pressed="false">Roman Villa</button>
            </div>
            <button type="button" class="btn btn-ghost cn-hit" id="cn-light-day">Day</button>
            <button type="button" class="btn btn-ghost cn-hit" id="cn-light-golden">Golden</button>
            <button type="button" class="btn btn-ghost cn-hit" id="cn-light-night">Night</button>
            <button type="button" class="btn btn-ghost cn-hit" id="cn-reseed" title="Re-seed garden layout">Re-seed</button>
          </div>
          <div class="cn-toolbar-right">
            <button type="button" class="btn ${vrComfort ? 'btn-primary' : 'btn-ghost'} cn-hit" id="cn-vr-toggle" aria-pressed="${vrComfort ? 'true' : 'false'}" title="Quest VR arm's-length typography and 54px hit targets">Quest VR</button>
            <button type="button" class="btn btn-ghost cn-hit" id="cn-residents-toggle" aria-expanded="${drawerOpen ? 'true' : 'false'}" title="Open Steward transmission and garden residents">Residents (${residents.length})</button>
            <button type="button" class="btn btn-ghost cn-hit cn-zoom-btn" id="cn-zoom-out" aria-label="Zoom out">-</button>
            <button type="button" class="btn btn-ghost cn-hit" id="cn-zoom-reset">Reset</button>
            <button type="button" class="btn btn-ghost cn-hit cn-zoom-btn" id="cn-zoom-in" aria-label="Zoom in">+</button>
            <button type="button" class="btn btn-primary cn-hit" id="cn-list-toggle">Accessible list</button>
          </div>
        </div>

        <div class="cn-stage" id="cn-stage">
          <canvas class="cn-canvas" id="cn-canvas" aria-label="Kyoto Garden workspace map"></canvas>

          <section class="cn-tx-banner" id="cn-tx-banner" aria-label="Steward transmission banner"></section>

          <aside class="cn-tx-drawer ${drawerOpen ? 'open' : ''}" id="cn-tx-drawer" aria-label="Garden residents and Steward transmissions" ${drawerOpen ? '' : 'hidden'}></aside>

          <div class="cn-legend">
            <span class="cn-legend-item"><span class="cn-dot working"></span>Active figure</span>
            <span class="cn-legend-item"><span class="cn-dot needs"></span>Approval lantern</span>
            <button type="button" class="cn-legend-item cn-legend-btn cn-hit" id="cn-legend-rooms" title="Inspect Willow rooms or open Rooms">
              <span class="cn-dot room"></span><span id="cn-legend-rooms-label">Willow rooms (0)</span>
            </button>
          </div>
          <div class="cn-inspector" id="cn-inspector" hidden></div>
        </div>

        <div class="cn-list-view" id="cn-list-view" hidden></div>
      </div>
    `;

    const viewEl = root.querySelector('#cn-view');
    const stageEl = root.querySelector('#cn-stage');
    const canvas = root.querySelector('#cn-canvas');
    const inspectorEl = root.querySelector('#cn-inspector');
    const txBannerEl = root.querySelector('#cn-tx-banner');
    const txDrawerEl = root.querySelector('#cn-tx-drawer');
    const vrToggleBtn = root.querySelector('#cn-vr-toggle');
    const residentsToggleBtn = root.querySelector('#cn-residents-toggle');
    const listViewEl = root.querySelector('#cn-list-view');
    const listToggleBtn = root.querySelector('#cn-list-toggle');
    const legendRoomsBtn = root.querySelector('#cn-legend-rooms');
    const legendRoomsLabel = root.querySelector('#cn-legend-rooms-label');
    const skinBtns = {
      kyoto: root.querySelector('#cn-skin-kyoto'),
      'roman-villa': root.querySelector('#cn-skin-roman'),
    };
    const lightBtns = {
      day: root.querySelector('#cn-light-day'),
      golden: root.querySelector('#cn-light-golden'),
      night: root.querySelector('#cn-light-night'),
    };

    const showMotionGrid = resolveShowMotionGrid(
      typeof window !== 'undefined' ? window.location.search : '',
    );

    const renderer = new KyotoGardenRenderer(canvas, {
      atmosphere: lighting,
      skin,
      showPaths: true,
      showLabels: true,
      showMotionGrid,
    });

    function activeResident() {
      return residents.find((r) => r.id === activeResidentId) || residents[0] || CANOPY_RESIDENTS_FALLBACK[0];
    }

    function portraitSrc(res, compact = false) {
      const f = compact ? res.file128 || res.file : res.file || res.file128;
      if (!f) return '/portraits/packs/software-factory/planner-128.webp';
      return f.startsWith('/') ? f : `/${f}`;
    }

    function applyPersonasPayload(payload) {
      if (!isMounted || !payload) return;
      const list = Array.isArray(payload.personas)
        ? payload.personas
        : Array.isArray(payload.portraits)
          ? payload.portraits
          : [];
      if (list.length === 0) return;
      if (Array.isArray(payload.packs) && payload.packs.length > 0) {
        packs = payload.packs;
      }
      if (Array.isArray(payload.avatars) && payload.avatars.length > 0) {
        avatars = payload.avatars;
        if (!avatars.some((a) => a.id === selectedNewAvatar)) {
          selectedNewAvatar = avatars[0].id;
        }
      }
      if (payload.active_pack) activePack = payload.active_pack;
      overlayActive = Boolean(payload.overlay_active);
      residents = [...list];
      if (requestedResidentId && residents.some((r) => r.id === requestedResidentId)) {
        activeResidentId = requestedResidentId;
        requestedResidentId = '';
      } else if (!residents.some((r) => r.id === activeResidentId)) {
        activeResidentId = residents[0].id;
      }
      renderTransmissionUI();
    }

    async function loadPersonas(packOverride = '') {
      if (typeof fetch !== 'function') return;
      const q = packOverride ? `?pack=${encodeURIComponent(packOverride)}` : '';
      personasLoadingFromAPI = true;
      try {
        const res = await fetch(`/api/personas${q}`, { credentials: 'same-origin' });
        if (res.ok) {
          personasLoadedFromAPI = true;
          applyPersonasPayload(await res.json());
          return;
        }
      } catch {
        // Fallback to static pack manifest below
      } finally {
        personasLoadingFromAPI = false;
      }
      const staticUrl =
        packOverride && packOverride !== 'overlay'
          ? `/portraits/packs/${encodeURIComponent(packOverride)}/manifest.json`
          : '/portraits/manifest.json';
      try {
        const res = await fetch(staticUrl);
        if (res.ok) {
          applyPersonasPayload(await res.json());
        }
      } catch {
        // Keep built-in fallback roster.
      }
    }

    function renderTransmissionUI() {
      const cur = activeResident();
      if (residentsToggleBtn) {
        residentsToggleBtn.textContent = `Residents (${residents.length})`;
        residentsToggleBtn.setAttribute('aria-expanded', String(drawerOpen));
        residentsToggleBtn.classList.toggle('btn-primary', drawerOpen);
        residentsToggleBtn.classList.toggle('btn-ghost', !drawerOpen);
      }
      if (txBannerEl && cur) {
        txBannerEl.hidden = drawerOpen;
        const apCount = (bus.state.approvals || []).length;
        const roomCount = (bus.state.rooms || []).length;
        const statusLine =
          apCount > 0
            ? `${apCount} approval${apCount === 1 ? '' : 's'} waiting · ${roomCount} Willow room${roomCount === 1 ? '' : 's'}`
            : cur.quote;
        txBannerEl.innerHTML = `
          <div class="cn-tx-banner-row">
            <img class="cn-tx-avatar" src="${escapeHtml(portraitSrc(cur, true))}" alt="${escapeHtml(cur.name)} portrait" width="64" height="64">
            <div class="cn-tx-copy">
              <div class="cn-tx-meta">
                <span class="cn-tx-badge" style="--res-accent:${escapeHtml(cur.accent || '#3b6ea5')}">${escapeHtml(cur.badge || 'RESIDENT')}</span>
                <strong>${escapeHtml(cur.name)}</strong>
                <span class="muted-text">${escapeHtml(cur.title || '')}</span>
              </div>
              <div class="cn-tx-quote">${escapeHtml(statusLine)}</div>
            </div>
            <div class="cn-tx-actions">
              <button type="button" class="btn btn-ghost cn-hit" id="cn-tx-cycle" title="Switch spotlight resident">Next</button>
              <button type="button" class="btn btn-primary cn-hit" id="cn-tx-open">${drawerOpen ? 'Hide' : 'Roster'}</button>
            </div>
          </div>
        `;
        txBannerEl.querySelector('#cn-tx-cycle')?.addEventListener('click', () => {
          const idx = Math.max(0, residents.findIndex((r) => r.id === activeResidentId));
          const next = residents[(idx + 1) % residents.length];
          if (next) activeResidentId = next.id;
          renderTransmissionUI();
        });
        txBannerEl.querySelector('#cn-tx-open')?.addEventListener('click', () => {
          setDrawerOpen(!drawerOpen);
        });
      }
      if (txDrawerEl && cur) {
        txDrawerEl.hidden = !drawerOpen;
        txDrawerEl.classList.toggle('open', drawerOpen);
        if (!drawerOpen) return;
        const packLabel =
          activePack === 'overlay'
            ? 'Personal Overlay'
            : (packs.find((p) => p.id === activePack)?.name || activePack);
        const packPills = [
          ...(overlayActive ? [{ id: 'overlay', name: 'Personal Overlay' }] : []),
          ...packs.map((p) => ({ id: p.id, name: p.name })),
        ];
        txDrawerEl.innerHTML = `
          <div class="cn-drawer-head">
            <div>
              <strong>Garden Residents</strong>
              <div class="muted-text">${residents.length} residents · ${escapeHtml(packLabel)}</div>
            </div>
            <div class="cn-drawer-head-actions">
              <button type="button" class="btn ${creatingResident ? 'btn-primary' : 'btn-ghost'} cn-hit" id="cn-new-res-toggle">${creatingResident ? 'Cancel' : '+ New Resident'}</button>
              <button type="button" class="btn btn-ghost cn-hit" id="cn-drawer-close" aria-label="Close residents drawer">Close</button>
            </div>
          </div>
          <div class="cn-pack-bar" role="group" aria-label="Starter packs">
            ${packPills
              .map(
                (p) =>
                  `<button type="button" class="cn-pack-pill ${p.id === activePack ? 'active' : ''}" data-pack-id="${escapeHtml(p.id)}">${escapeHtml(p.name)}</button>`,
              )
              .join('')}
          </div>
          ${
            creatingResident
              ? `
          <form class="cn-new-form" id="cn-new-res-form">
            <div class="cn-new-row">
              <label class="cn-field">
                <span>Name</span>
                <input type="text" id="cn-new-name" name="name" placeholder="e.g. Spec Auditor" required maxlength="48">
              </label>
              <label class="cn-field">
                <span>Role</span>
                <input type="text" id="cn-new-role" name="role" placeholder="e.g. Formal Reviewer" required maxlength="64">
              </label>
            </div>
            <div class="cn-new-row">
              <label class="cn-field">
                <span>Profile</span>
                <select id="cn-new-profile" name="profile">
                  <option value="default">default (standard tools)</option>
                  <option value="freehand">freehand (single bash + meter)</option>
                </select>
              </label>
              <label class="cn-field">
                <span>Pando Store</span>
                <input type="text" id="cn-new-pando" name="pando_store" value="work" maxlength="32">
              </label>
            </div>
            <label class="cn-field">
              <span>Voice / Quote</span>
              <input type="text" id="cn-new-quote" name="quote" placeholder="Check invariants before shipping." maxlength="140">
            </label>
            <div class="cn-field">
              <span>Pixel Avatar</span>
              <div class="cn-avatar-picker" role="radiogroup" aria-label="Pixel avatar library">
                ${avatars
                  .map(
                    (av) => `
                  <button type="button" class="cn-avatar-opt ${av.id === selectedNewAvatar ? 'selected' : ''}" data-avatar-id="${escapeHtml(av.id)}" title="${escapeHtml(av.name)} (${escapeHtml(av.pack)})">
                    <img src="${escapeHtml(av.file128.startsWith('/') ? av.file128 : '/' + av.file128)}" alt="${escapeHtml(av.name)}" width="40" height="40">
                  </button>`,
                  )
                  .join('')}
              </div>
            </div>
            <div class="cn-insp-actions">
              <button type="submit" class="btn btn-primary cn-hit" id="cn-new-submit">Create SOUL.md Resident</button>
            </div>
          </form>
          `
              : `
          <div class="cn-drawer-spotlight" style="--res-accent:${escapeHtml(cur.accent || '#3b6ea5')}">
            <img class="cn-spotlight-portrait" src="${escapeHtml(portraitSrc(cur, false))}" alt="${escapeHtml(cur.name)} hi-bit portrait" width="96" height="96">
            <div class="cn-spotlight-body">
              <div class="cn-tx-meta">
                <span class="cn-tx-badge" style="--res-accent:${escapeHtml(cur.accent || '#3b6ea5')}">${escapeHtml(cur.badge || 'RESIDENT')}</span>
                <strong class="cn-spotlight-name">${escapeHtml(cur.name)}</strong>
              </div>
              <div class="cn-spotlight-title">${escapeHtml(cur.title || '')}</div>
              <p class="cn-spotlight-quote">"${escapeHtml(cur.quote || '')}"</p>
              <div class="cn-spotlight-domain muted-text">${escapeHtml(cur.domain || '')}</div>
              <div class="cn-insp-actions">
                <button type="button" class="btn btn-primary cn-hit" id="cn-copy-consult">Copy ${escapeHtml(cur.command || `sprig --persona ${cur.id}`)}</button>
              </div>
            </div>
          </div>
          `
          }
          <div class="cn-roster-grid" role="list" aria-label="Canopy garden residents">
            ${residents
              .map(
                (r) => `
              <button type="button" class="cn-roster-card cn-hit ${r.id === cur.id ? 'active' : ''}" data-res-id="${escapeHtml(r.id)}" role="listitem">
                <img class="cn-roster-thumb" src="${escapeHtml(portraitSrc(r, true))}" alt="${escapeHtml(r.name)}" width="48" height="48">
                <div class="cn-roster-text">
                  <strong>${escapeHtml(r.name)}</strong>
                  <span class="muted-text">${escapeHtml(r.title || r.badge || '')}</span>
                </div>
              </button>`,
              )
              .join('')}
          </div>
        `;
        txDrawerEl.querySelector('#cn-drawer-close')?.addEventListener('click', () => setDrawerOpen(false));
        txDrawerEl.querySelector('#cn-new-res-toggle')?.addEventListener('click', () => {
          creatingResident = !creatingResident;
          renderTransmissionUI();
        });
        for (const pbtn of txDrawerEl.querySelectorAll('[data-pack-id]')) {
          pbtn.addEventListener('click', () => {
            const pid = pbtn.dataset.packId;
            if (!pid) return;
            creatingResident = false;
            loadPersonas(pid);
          });
        }
        for (const avBtn of txDrawerEl.querySelectorAll('[data-avatar-id]')) {
          avBtn.addEventListener('click', () => {
            selectedNewAvatar = avBtn.dataset.avatarId || selectedNewAvatar;
            for (const other of txDrawerEl.querySelectorAll('[data-avatar-id]')) {
              other.classList.toggle('selected', other === avBtn);
            }
          });
        }
        txDrawerEl.querySelector('#cn-new-res-form')?.addEventListener('submit', async (ev) => {
          ev.preventDefault();
          const nameInput = txDrawerEl.querySelector('#cn-new-name');
          const roleInput = txDrawerEl.querySelector('#cn-new-role');
          const profileInput = txDrawerEl.querySelector('#cn-new-profile');
          const pandoInput = txDrawerEl.querySelector('#cn-new-pando');
          const quoteInput = txDrawerEl.querySelector('#cn-new-quote');
          const payload = {
            name: (nameInput?.value || '').trim(),
            role: (roleInput?.value || '').trim(),
            title: (roleInput?.value || '').trim(),
            profile: (profileInput?.value || 'default').trim(),
            pando_store: (pandoInput?.value || 'work').trim(),
            quote: (quoteInput?.value || '').trim(),
            avatar: selectedNewAvatar,
          };
          if (!payload.name) return;
          try {
            const res = await fetch('/api/personas', {
              method: 'POST',
              credentials: 'same-origin',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify(payload),
            });
            const data = await res.json();
            if (!res.ok || !data?.ok) {
              bus.toast(data?.error || 'Could not create resident.', 'error');
              return;
            }
            creatingResident = false;
            requestedResidentId = data.persona?.slug || '';
            bus.toast(`Created resident ${data.persona?.name || payload.name} (~/.opendaisugi/personas/${data.persona?.slug})`);
            await loadPersonas(activePack === 'overlay' ? 'overlay' : '');
          } catch {
            bus.toast('Failed to save resident via /api/personas.', 'error');
          }
        });
        txDrawerEl.querySelector('#cn-copy-consult')?.addEventListener('click', async () => {
          const cmd = cur.command || `sprig --persona ${cur.id}`;
          try {
            await navigator.clipboard.writeText(cmd);
            bus.toast(`Copied ${cmd}`);
          } catch {
            bus.toast(`Use ${cmd} in terminal or Workbench.`);
          }
        });
        for (const btn of txDrawerEl.querySelectorAll('[data-res-id]')) {
          btn.addEventListener('click', () => {
            activeResidentId = btn.dataset.resId;
            creatingResident = false;
            renderTransmissionUI();
          });
        }
      }
    }

    function setDrawerOpen(open) {
      drawerOpen = Boolean(open);
      renderTransmissionUI();
    }

    function applyVRComfort(enabled) {
      vrComfort = Boolean(enabled);
      viewEl?.classList.toggle('vr-comfort', vrComfort);
      if (vrToggleBtn) {
        vrToggleBtn.setAttribute('aria-pressed', String(vrComfort));
        vrToggleBtn.classList.toggle('btn-primary', vrComfort);
        vrToggleBtn.classList.toggle('btn-ghost', !vrComfort);
      }
      try {
        window.localStorage.setItem(CANOPY_VR_STORAGE_KEY, vrComfort ? '1' : '0');
      } catch {
        // Ignore storage errors
      }
    }

    function syncSkinButtons() {
      const meta = SKINS[skin] || SKINS.kyoto;
      canvas.setAttribute('aria-label', `${meta.label} workspace map`);
      for (const [id, btn] of Object.entries(skinBtns)) {
        if (!btn) continue;
        const active = id === skin;
        btn.classList.toggle('active', active);
        btn.setAttribute('aria-pressed', String(active));
      }
    }

    function applySkin(nextSkin) {
      if (!SKINS[nextSkin]) return;
      skin = nextSkin;
      syncSkinButtons();
      renderer.setSkin(skin);
      try {
        window.localStorage.setItem(CANOPY_SKIN_STORAGE_KEY, skin);
      } catch {
        // Ignore storage errors
      }
    }

    function syncLightButtons() {
      for (const [mode, btn] of Object.entries(lightBtns)) {
        if (!btn) continue;
        btn.classList.toggle('btn-primary', mode === lighting);
        btn.classList.toggle('btn-ghost', mode !== lighting);
      }
    }

    function navigateToRooms(roomName = '') {
      if (typeof window !== 'undefined' && window.location) {
        if (window.location.hash !== '#rooms') {
          try {
            window.history.replaceState(null, '', `${window.location.pathname}${window.location.search}#rooms`);
          } catch {
            window.location.hash = '#rooms';
          }
        }
      }
      if (roomName) {
        host.openRoom(roomName);
      } else {
        host.activate('rooms');
      }
    }

    function updateLegend() {
      const count = Array.isArray(bus.state.rooms) ? bus.state.rooms.length : 0;
      if (legendRoomsLabel) {
        legendRoomsLabel.textContent = `Willow rooms (${count})`;
      }
      if (legendRoomsBtn) {
        legendRoomsBtn.title =
          count === 0
            ? 'No Willow rooms yet. Click to open Rooms and create or join one.'
            : `Click to focus Willow room pavilions (${count})`;
      }
    }

    function rebuildWorld(recenter = false) {
      updateLegend();
      const fp = canopyStateFingerprint(bus.state, seed);
      if (!recenter && world && fp === lastFingerprint) return;
      lastFingerprint = fp;
      const input = buildComposerInput(bus.state);
      world = composeKyotoWorld(input, { seed });
      renderer.setWorld(world, recenter);
      if (selectedItem && selectedItem.kind === 'room') {
        const refreshed = world.pavilions.find((p) => p.kind === 'room' && p.name === selectedItem.name) || null;
        selectedItem = refreshed;
        renderer.selectedId = refreshed ? refreshed.id : null;
        updateInspector(selectedItem, Boolean(selectedItem));
      }
    }

    function renderAccessibleList() {
      const layout = buildCanopyLayout(bus.state, seed);
      const cards = [];
      for (const pav of layout.pavilions) {
        cards.push(`
          <button type="button" class="cn-list-card ${pav.needsCount > 0 ? 'needs' : ''}" data-open-conv="${escapeHtml(pav.primaryConversationId)}">
            <div class="wb-conv-top">
              <strong>${escapeHtml(pav.name)}</strong>
              <span class="status-pill ${pav.needsCount > 0 ? 'state-needs_you' : pav.activeCount > 0 ? 'state-working' : 'state-idle'}">
                ${pav.needsCount > 0 ? `${pav.needsCount} approval` : `${pav.conversationCount} conv`}
              </span>
            </div>
            <div class="muted-text">Workspace pavilion · Click to open in Workbench</div>
          </button>
        `);
      }
      for (const fig of layout.figures) {
        cards.push(`
          <button type="button" class="cn-list-card ${fig.state === 'needs_you' ? 'needs' : ''}" data-open-conv="${escapeHtml(fig.id)}">
            <div class="wb-conv-top">
              <strong>${escapeHtml(fig.title)}</strong>
              <span class="status-pill state-${escapeHtml(fig.state)}">${escapeHtml(stateLabel(fig.state))}</span>
            </div>
            <div class="muted-text">${escapeHtml(fig.workspace)} · Agent: ${escapeHtml(fig.agent)}</div>
          </button>
        `);
      }
      for (const tp of layout.teaPavilions) {
        cards.push(`
          <button type="button" class="cn-list-card" data-open-room="${escapeHtml(tp.name)}">
            <div class="wb-conv-top">
              <strong>Room: ${escapeHtml(tp.name)}</strong>
              <span class="status-pill state-idle">${tp.eventCount} event${tp.eventCount === 1 ? '' : 's'}</span>
            </div>
            <div class="muted-text">Willow room pavilion · Click to open in Rooms</div>
          </button>
        `);
      }

      listViewEl.innerHTML =
        cards.length === 0
          ? `<div class="empty-state"><h3>Empty garden</h3><p class="muted-text">Start a conversation in Workbench or create a Room to populate Canopy.</p></div>`
          : `<div class="cn-list-grid">${cards.join('')}</div>`;

      for (const btn of listViewEl.querySelectorAll('[data-open-conv]')) {
        btn.addEventListener('click', () => {
          const cid = btn.dataset.openConv;
          if (cid) host.openConversation(cid);
          else host.activate('workbench');
        });
      }
      for (const btn of listViewEl.querySelectorAll('[data-open-room]')) {
        btn.addEventListener('click', () => host.openRoom(btn.dataset.openRoom));
      }
    }

    function updateInspector(hit, pinned = false) {
      if (!hit) {
        inspectorEl.hidden = true;
        return;
      }
      inspectorEl.hidden = false;
      if (hit.kind === 'room') {
        const eventCount = Number(hit.data?.eventCount ?? 0);
        const headsCount = Number(hit.data?.headsCount ?? (Array.isArray(hit.data?.heads) ? hit.data.heads.length : 0));
        const branched = Boolean(hit.data?.branched || headsCount > 1);
        const badgeText = branched
          ? `${headsCount} branches`
          : `${Math.max(1, headsCount)} head`;
        const summary = String(hit.data?.latestSummary || '').trim() || 'No messages yet.';
        inspectorEl.innerHTML = `
          <div class="cn-insp-head">
            <strong>Room: ${escapeHtml(hit.name)}</strong>
            <span class="status-pill ${branched ? 'state-needs_you' : 'state-working'}">${escapeHtml(badgeText)}</span>
          </div>
          <div class="muted-text">${eventCount} event${eventCount === 1 ? '' : 's'}</div>
          <div class="cn-insp-summary">${escapeHtml(summary)}</div>
          <div class="cn-insp-actions">
            <button type="button" class="btn btn-primary btn-sm" id="cn-open-room-btn">Open Room</button>
            ${pinned ? `<button type="button" class="btn btn-ghost btn-sm" id="cn-close-insp-btn">Close</button>` : ''}
          </div>
        `;
        inspectorEl.querySelector('#cn-open-room-btn')?.addEventListener('click', (ev) => {
          ev.stopPropagation();
          navigateToRooms(hit.name);
        });
        inspectorEl.querySelector('#cn-close-insp-btn')?.addEventListener('click', (ev) => {
          ev.stopPropagation();
          selectedItem = null;
          renderer.selectedId = null;
          renderer.renderOnce();
          updateInspector(null);
        });
      } else if (hit.kind === 'workspace') {
        const appr = (hit.approvals || []).length;
        inspectorEl.innerHTML = `
          <strong>${escapeHtml(hit.name)}</strong>
          <div class="muted-text">${(hit.conversations || []).length} conversation(s)${appr > 0 ? ` · ${appr} approval waiting` : ''}</div>
          <div class="muted-text">Click to open in Workbench</div>
        `;
      } else {
        inspectorEl.innerHTML = `
          <strong>${escapeHtml(hit.title || hit.name || 'Conversation')}</strong>
          <div class="muted-text">${escapeHtml(hit.name || '')} · ${escapeHtml(stateLabel(hit.state))}</div>
          <div class="muted-text">Click to open in Workbench</div>
        `;
      }
    }

    function syncPaused() {
      renderer.setPaused(!isMounted || !isVisible || document.hidden || listMode);
    }

    // Pointer pan & click-to-open
    canvas.addEventListener('pointerdown', (e) => {
      dragging = true;
      movedDuringDrag = false;
      dragStartX = e.clientX;
      dragStartY = e.clientY;
      canvas.classList.add('dragging');
      canvas.setPointerCapture(e.pointerId);
    });

    canvas.addEventListener('pointermove', (e) => {
      if (dragging) {
        const dx = e.clientX - dragStartX;
        const dy = e.clientY - dragStartY;
        if (Math.abs(dx) > 4 || Math.abs(dy) > 4) movedDuringDrag = true;
        renderer.camera.x -= dx / renderer.camera.zoom;
        renderer.camera.y -= dy / renderer.camera.zoom;
        dragStartX = e.clientX;
        dragStartY = e.clientY;
        renderer.renderOnce();
        return;
      }
      const rect = canvas.getBoundingClientRect();
      const hit = renderer.hitTest(e.clientX - rect.left, e.clientY - rect.top);
      renderer.hoveredId = hit ? hit.id : null;
      canvas.style.cursor = hit ? 'pointer' : 'grab';
      if (selectedItem) {
        updateInspector(selectedItem, true);
      } else {
        updateInspector(hit, false);
      }
    });

    canvas.addEventListener('pointerup', (e) => {
      dragging = false;
      canvas.classList.remove('dragging');
      if (!movedDuringDrag) {
        const rect = canvas.getBoundingClientRect();
        const hit = renderer.hitTest(e.clientX - rect.left, e.clientY - rect.top);
        if (hit) {
          if (hit.kind === 'room') {
            selectedItem = hit;
            renderer.selectedId = hit.id;
            renderer.renderOnce();
            updateInspector(hit, true);
          } else if (hit.kind === 'workspace') {
            selectedItem = null;
            renderer.selectedId = null;
            const cid = hit.data?.primaryConversationId || hit.conversations?.[0]?.id || '';
            if (cid) host.openConversation(cid);
            else host.activate('workbench');
          } else if (hit.id) {
            selectedItem = null;
            renderer.selectedId = null;
            host.openConversation(hit.id);
          }
        } else if (selectedItem) {
          selectedItem = null;
          renderer.selectedId = null;
          renderer.renderOnce();
          updateInspector(null);
        }
      }
    });

    legendRoomsBtn?.addEventListener('click', () => {
      const roomPavs = world ? world.pavilions.filter((p) => p.kind === 'room') : [];
      if (roomPavs.length === 0) {
        navigateToRooms();
        return;
      }
      const target = roomPavs[roomCycleIndex % roomPavs.length];
      roomCycleIndex = (roomCycleIndex + 1) % roomPavs.length;
      selectedItem = target;
      renderer.selectedId = target.id;
      const anchor = isoToWorld(target.gx, target.gy, target.elev || 0);
      renderer.camera.x = anchor.x;
      renderer.camera.y = anchor.y - 24;
      renderer.renderOnce();
      updateInspector(target, true);
    });

    canvas.addEventListener(
      'wheel',
      (e) => {
        e.preventDefault();
        const factor = e.deltaY < 0 ? 1.12 : 0.89;
        renderer.camera.targetZoom = Math.max(0.36, Math.min(2.2, renderer.camera.targetZoom * factor));
        renderer.camera.zoom = renderer.camera.targetZoom;
        renderer.renderOnce();
      },
      { passive: false },
    );

    // Toolbar controls
    vrToggleBtn?.addEventListener('click', () => applyVRComfort(!vrComfort));
    residentsToggleBtn?.addEventListener('click', () => setDrawerOpen(!drawerOpen));
    skinBtns.kyoto.addEventListener('click', () => applySkin('kyoto'));
    skinBtns['roman-villa'].addEventListener('click', () => applySkin('roman-villa'));
    lightBtns.day.addEventListener('click', () => {
      lighting = 'day';
      syncLightButtons();
      renderer.setAtmosphere(lighting);
    });
    lightBtns.golden.addEventListener('click', () => {
      lighting = 'golden';
      syncLightButtons();
      renderer.setAtmosphere(lighting);
    });
    lightBtns.night.addEventListener('click', () => {
      lighting = 'night';
      syncLightButtons();
      renderer.setAtmosphere(lighting);
    });
    root.querySelector('#cn-reseed').addEventListener('click', () => {
      seed = ((seed * 37 + 17) % 9999) + 1;
      rebuildWorld(true);
      if (listMode) renderAccessibleList();
    });
    root.querySelector('#cn-zoom-in').addEventListener('click', () => {
      renderer.camera.targetZoom = Math.min(2.2, renderer.camera.targetZoom * 1.18);
      renderer.camera.zoom = renderer.camera.targetZoom;
      renderer.renderOnce();
    });
    root.querySelector('#cn-zoom-out').addEventListener('click', () => {
      renderer.camera.targetZoom = Math.max(0.36, renderer.camera.targetZoom * 0.84);
      renderer.camera.zoom = renderer.camera.targetZoom;
      renderer.renderOnce();
    });
    root.querySelector('#cn-zoom-reset').addEventListener('click', () => {
      renderer.centerCamera();
      renderer.renderOnce();
    });
    listToggleBtn.addEventListener('click', () => {
      listMode = !listMode;
      stageEl.hidden = listMode;
      listViewEl.hidden = !listMode;
      listToggleBtn.textContent = listMode ? 'Canvas map' : 'Accessible list';
      syncPaused();
      if (listMode) {
        renderAccessibleList();
      } else {
        renderer.resize();
        renderer.centerCamera();
        renderer.renderOnce();
      }
    });

    const onVisChange = () => syncPaused();
    const onResize = () => {
      if (listMode) return;
      renderer.resize();
      renderer.centerCamera();
      renderer.renderOnce();
    };
    const onTheme = (e) => {
      lighting = e.detail?.theme === 'dark' ? 'night' : 'day';
      syncLightButtons();
      renderer.setAtmosphere(lighting);
    };

    document.addEventListener('visibilitychange', onVisChange);
    window.addEventListener('resize', onResize);
    window.addEventListener('coppice:theme', onTheme);

    let observer = null;
    if (typeof IntersectionObserver !== 'undefined') {
      observer = new IntersectionObserver((entries) => {
        isVisible = entries.some((en) => en.isIntersecting);
        syncPaused();
      });
      observer.observe(stageEl);
    }

    const unsub = subscribeCanopyBus(bus, () => {
      rebuildWorld(false);
      renderTransmissionUI();
      if (listMode) renderAccessibleList();
    });
    const unsubAuthPersonas = bus.subscribe((st, kind) => {
      if (!personasLoadedFromAPI && !personasLoadingFromAPI && !st?.authRequired && (kind === 'auth' || kind === 'state')) {
        loadPersonas(requestedPack);
      }
    });

    syncSkinButtons();
    syncLightButtons();
    applyVRComfort(vrComfort);
    renderTransmissionUI();
    renderer.resize();
    rebuildWorld(true);
    renderer.start();

    loadPersonas(requestedPack);

    getGardenAssets()
      .then((assets) => {
        if (!isMounted) return;
        renderer.setAssets(assets);
      })
      .catch(() => {
        // Fallback procedural rendering already active.
      });

    return () => {
      isMounted = false;
      renderer.stop();
      unsub();
      unsubAuthPersonas();
      if (observer) observer.disconnect();
      document.removeEventListener('visibilitychange', onVisChange);
      window.removeEventListener('resize', onResize);
      window.removeEventListener('coppice:theme', onTheme);
    };
  },
};
