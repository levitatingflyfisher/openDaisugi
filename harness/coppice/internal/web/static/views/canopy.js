// View 5: Canopy (Embedded Kyoto Zen Garden 2.5D Dimetric Spatial Map)
// Driven by core/kyoto_composer.js with Pack A (stepping-stone paths, arched
// hinoki bridges, karesansui sand, koi pools, mossy stream banks), Pack B
// (hexagonal Willow Room pavilion k10_willow_room_pavilion, stone toro lanterns,
// tsukubai basin, cedar torii gate, bamboo fences, sakura, moso bamboo), and
// base Kyoto pavilions/flora.
// Maps live bus.state workspaces -> pavilions, conversations -> active figures,
// pending approvals -> glowing amber lanterns, rooms -> Willow pavilions.
// All context inspection lives in one unified, closed-by-default Selection Inspector.

import { escapeHtml, stateLabel } from '../core/bus.js';
import {
  attachMediaTray,
  extractEventAttachments,
  renderAttachmentStripHtml,
} from '../core/media_tray.js';
import { formatRelativeTime, formatSyncBadge } from './rooms.js';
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

export function resolveInitialCanopyInspector(search = '') {
  try {
    const params = new URLSearchParams(search || '');
    const panel = (params.get('panel') || '').trim().toLowerCase();
    if (panel === 'room') {
      return { open: true, mode: 'room', targetId: (params.get('room') || '').trim() };
    }
    if (panel === 'approval' || panel === 'approvals') {
      return { open: true, mode: 'approval', targetId: (params.get('approval') || '').trim() };
    }
    if (panel === 'workspace') {
      return { open: true, mode: 'workspace', targetId: (params.get('workspace') || '').trim() };
    }
    if (panel === 'residents') {
      return { open: true, mode: 'residents', targetId: (params.get('resident') || '').trim().toLowerCase() };
    }
    const drawer = (params.get('drawer') || '').trim().toLowerCase();
    if (drawer === '1' || drawer === 'true') {
      return { open: true, mode: 'residents', targetId: (params.get('resident') || '').trim().toLowerCase() };
    }
  } catch {
    // Ignore malformed query strings
  }
  return { open: false, mode: null, targetId: '' };
}

export function matchResidentForName(name, residents = []) {
  const needle = String(name || '').trim().toLowerCase();
  if (!needle || !Array.isArray(residents)) return null;
  return (
    residents.find(
      (r) =>
        String(r.id || '').toLowerCase() === needle ||
        String(r.slug || '').toLowerCase() === needle ||
        String(r.name || '').toLowerCase() === needle,
    ) || null
  );
}

export function routeCanopyHit(hit, state = {}, residents = []) {
  if (!hit) return null;
  if (hit.kind === 'room') {
    return {
      mode: 'room',
      targetId: String(hit.name || hit.id || ''),
      focusConversationId: '',
      residentId: '',
    };
  }
  if (hit.kind === 'approval') {
    return {
      mode: 'approval',
      targetId: String(hit.approvalId || hit.id || ''),
      workspaceId: String(hit.workspaceId || hit.workspace || ''),
      focusConversationId: '',
      residentId: '',
    };
  }
  if (hit.kind === 'workspace') {
    return {
      mode: 'workspace',
      targetId: String(hit.id || hit.name || ''),
      focusConversationId: String(hit.data?.primaryConversationId || hit.conversations?.[0]?.id || ''),
      residentId: '',
    };
  }
  if (hit.kind === 'conversation' || hit.id) {
    const convs = Array.isArray(state?.conversations) ? state.conversations : [];
    const liveConv = convs.find((c) => c.id === hit.id);
    if (liveConv) {
      return {
        mode: 'workspace',
        targetId: String(liveConv.workspace || hit.data?.workspaceId || hit.data?.workspace || liveConv.id),
        focusConversationId: liveConv.id,
        residentId: '',
      };
    }
    const residentHit =
      matchResidentForName(hit.data?.agent, residents) ||
      matchResidentForName(hit.name, residents);
    if (residentHit) {
      return {
        mode: 'residents',
        targetId: residentHit.id,
        focusConversationId: '',
        residentId: residentHit.id,
      };
    }
    return {
      mode: 'workspace',
      targetId: String(hit.data?.workspaceId || hit.data?.workspace || hit.id || ''),
      focusConversationId: String(hit.id || ''),
      residentId: '',
    };
  }
  return null;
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
    if (!kind || kind === 'state' || kind === 'rooms' || kind === 'transcript' || kind === 'selection') {
      onRefresh(st, kind || 'state');
    }
  });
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
    let creatingResident = false;
    let selectedNewAvatar = 'software-factory/planner';

    // Unified Selection Inspector state (closed by default)
    const initialInspector = resolveInitialCanopyInspector(initialSearch);
    let panel = {
      open: initialInspector.open,
      mode: initialInspector.mode,
      targetId: initialInspector.targetId,
      focusConversationId: '',
    };
    let panelHistory = [];
    let panelRenderKey = '';
    let approvalConfirmText = '';
    let approvalBusy = false;
    let lastRoomEventCount = -1;

    try {
      const sp = new URLSearchParams(initialSearch);
      const reqRes = (sp.get('resident') || '').trim().toLowerCase();
      if (reqRes) {
        requestedResidentId = reqRes;
        if (residents.some((r) => r.id === reqRes)) activeResidentId = reqRes;
      }
      const reqPack = (sp.get('pack') || '').trim().toLowerCase();
      if (reqPack) requestedPack = reqPack;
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
    let roomCycleIndex = 0;
    let figureCycleIndex = 0;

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
            <button type="button" class="btn ${panel.open && panel.mode === 'residents' ? 'btn-primary' : 'btn-ghost'} cn-hit" id="cn-residents-toggle" aria-expanded="${panel.open && panel.mode === 'residents' ? 'true' : 'false'}" title="Open Steward transmission and garden residents">Residents (${residents.length})</button>
            <button type="button" class="btn btn-ghost cn-hit cn-zoom-btn" id="cn-zoom-out" aria-label="Zoom out">-</button>
            <button type="button" class="btn btn-ghost cn-hit" id="cn-zoom-reset">Reset</button>
            <button type="button" class="btn btn-ghost cn-hit cn-zoom-btn" id="cn-zoom-in" aria-label="Zoom in">+</button>
            <button type="button" class="btn btn-primary cn-hit" id="cn-list-toggle">Accessible list</button>
          </div>
        </div>

        <div class="cn-stage" id="cn-stage">
          <canvas class="cn-canvas" id="cn-canvas" aria-label="Kyoto Garden workspace map"></canvas>

          <aside class="cn-inspector ${panel.open ? 'open' : ''}" id="cn-inspector" aria-label="Selection inspector" ${panel.open ? '' : 'hidden'}></aside>

          <div class="cn-legend">
            <button type="button" class="cn-legend-item cn-legend-btn cn-hit" id="cn-legend-figures" title="Inspect active workspace or figure">
              <span class="cn-dot working"></span><span id="cn-legend-figures-label">Active figure</span>
            </button>
            <button type="button" class="cn-legend-item cn-legend-btn cn-hit" id="cn-legend-approvals" title="Inspect approval lanterns">
              <span class="cn-dot needs"></span><span id="cn-legend-approvals-label">Approval lantern</span>
            </button>
            <button type="button" class="cn-legend-item cn-legend-btn cn-hit" id="cn-legend-rooms" title="Inspect Willow room pavilions">
              <span class="cn-dot room"></span><span id="cn-legend-rooms-label">Willow rooms (0)</span>
            </button>
          </div>
        </div>

        <div class="cn-list-view" id="cn-list-view" hidden></div>
      </div>
    `;

    const viewEl = root.querySelector('#cn-view');
    const stageEl = root.querySelector('#cn-stage');
    const canvas = root.querySelector('#cn-canvas');
    const panelEl = root.querySelector('#cn-inspector');
    const vrToggleBtn = root.querySelector('#cn-vr-toggle');
    const residentsToggleBtn = root.querySelector('#cn-residents-toggle');
    const listViewEl = root.querySelector('#cn-list-view');
    const listToggleBtn = root.querySelector('#cn-list-toggle');
    const legendFiguresBtn = root.querySelector('#cn-legend-figures');
    const legendFiguresLabel = root.querySelector('#cn-legend-figures-label');
    const legendApprovalsBtn = root.querySelector('#cn-legend-approvals');
    const legendApprovalsLabel = root.querySelector('#cn-legend-approvals-label');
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

    function syncResidentsButton() {
      if (!residentsToggleBtn) return;
      const isResOpen = panel.open && panel.mode === 'residents';
      residentsToggleBtn.textContent = `Residents (${residents.length})`;
      residentsToggleBtn.setAttribute('aria-expanded', String(isResOpen));
      residentsToggleBtn.classList.toggle('btn-primary', isResOpen);
      residentsToggleBtn.classList.toggle('btn-ghost', !isResOpen);
    }

    function openPanel(mode, opts = {}) {
      const targetId = String(opts.targetId || '');
      const focusConversationId = String(opts.focusConversationId || '');
      const pushHistory = Boolean(opts.pushHistory);
      if (pushHistory && panel.open && panel.mode) {
        panelHistory.push({
          mode: panel.mode,
          targetId: panel.targetId,
          focusConversationId: panel.focusConversationId,
        });
        if (panelHistory.length > 8) panelHistory.shift();
      } else if (!pushHistory) {
        panelHistory = [];
      }
      if (opts.residentId && residents.some((r) => r.id === opts.residentId)) {
        activeResidentId = opts.residentId;
      }
      if (mode !== 'residents') {
        creatingResident = false;
      }
      if (mode !== 'approval') {
        approvalConfirmText = '';
      }
      panel = {
        open: true,
        mode,
        targetId,
        focusConversationId,
      };
      lastRoomEventCount = -1;
      panelRenderKey = '';

      if (mode === 'room') {
        const roomName = targetId || bus.state.rooms?.[0]?.name || bus.state.activeRoomName || '';
        panel.targetId = roomName;
        if (roomName) {
          renderer.selectedId = roomName;
          renderer.renderOnce();
          bus.fetchRoomView(roomName);
        }
      } else if (mode === 'workspace') {
        renderer.selectedId = targetId || null;
        renderer.renderOnce();
      } else {
        renderer.selectedId = null;
        renderer.renderOnce();
      }
      syncResidentsButton();
      renderInspector(true);
    }

    function goBackPanel() {
      const prev = panelHistory.pop();
      if (!prev) {
        closePanel();
        return;
      }
      panel = {
        open: true,
        mode: prev.mode,
        targetId: prev.targetId,
        focusConversationId: prev.focusConversationId || '',
      };
      panelRenderKey = '';
      if (panel.mode === 'room' && panel.targetId) {
        renderer.selectedId = panel.targetId;
        bus.fetchRoomView(panel.targetId);
      } else if (panel.mode === 'workspace' && panel.targetId) {
        renderer.selectedId = panel.targetId;
      } else {
        renderer.selectedId = null;
      }
      renderer.renderOnce();
      syncResidentsButton();
      renderInspector(true);
    }

    function closePanel() {
      if (!panel.open) return;
      panel = { open: false, mode: null, targetId: '', focusConversationId: '' };
      panelHistory = [];
      panelRenderKey = '';
      creatingResident = false;
      approvalConfirmText = '';
      renderer.selectedId = null;
      renderer.renderOnce();
      syncResidentsButton();
      renderInspector(true);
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
      syncResidentsButton();
      if (panel.open && panel.mode === 'residents') {
        renderInspector(true);
      }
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

    function panelHeaderHtml(eyebrow, title, subtitle = '', extraActionsHtml = '') {
      const hasBack = panelHistory.length > 0;
      return `
        <div class="cn-panel-head">
          <div class="cn-panel-head-main">
            ${
              hasBack
                ? `<button type="button" class="btn btn-ghost cn-hit cn-panel-back" id="cn-panel-back" aria-label="Back">&larr; Back</button>`
                : ''
            }
            <div class="cn-panel-title-wrap">
              <div class="cn-panel-eyebrow">${escapeHtml(eyebrow)}</div>
              <strong class="cn-panel-title">${escapeHtml(title)}</strong>
              ${subtitle ? `<div class="muted-text cn-panel-subtitle">${escapeHtml(subtitle)}</div>` : ''}
            </div>
          </div>
          <div class="cn-drawer-head-actions">
            ${extraActionsHtml}
            <button type="button" class="btn btn-ghost cn-hit" id="cn-panel-close" aria-label="Close inspector">Close</button>
          </div>
        </div>
      `;
    }

    function wireCommonPanelControls() {
      panelEl.querySelector('#cn-panel-close')?.addEventListener('click', () => closePanel());
      panelEl.querySelector('#cn-panel-back')?.addEventListener('click', () => goBackPanel());
    }

    // -----------------------------------------------------------------------
    // Selection Inspector Mode 1: Room View
    // -----------------------------------------------------------------------
    function buildRoomFeedHtml(roomName) {
      const st = bus.state;
      const view = roomName ? st.roomViews[roomName] : null;
      const verified = Array.isArray(view?.events) ? view.events : [];
      const pending = Array.isArray(st.roomPending[roomName]) ? st.roomPending[roomName] : [];
      const all = [...verified, ...pending];
      const errMsg = st.roomErrors[roomName];

      let html = '';
      if (errMsg) {
        html += `<div class="form-error">${escapeHtml(errMsg)}</div>`;
      }
      if (all.length === 0) {
        html += `<div class="muted-text cn-panel-empty">${st.roomLoading ? 'Loading Willow room feed...' : 'No messages yet. Send a message below to chat with Steward or residents.'}</div>`;
      } else {
        html += all
          .map((ev) => {
            const isPending = Boolean(ev.pending);
            const payload = ev.payload || {};
            const summary = String(payload.summary || '').trim();
            const text = String(payload.text || '');
            const compacted = !isPending && Boolean(payload.compacted);
            const blobKey = `${roomName}:${ev.event_id}`;
            const expanded = st.roomExpandedBlobs[blobKey];
            const blobBytes = Number(payload.blob_bytes || text.length || 0);
            const kind = String(ev.kind || 'human');
            const isBot = kind === 'bot_reply' || kind === 'agent';
            const attachments = extractEventAttachments(payload);

            return `
              <article class="cn-room-msg ${isPending ? 'pending' : ''} ${isBot ? 'is-agent' : ''}">
                <div class="cn-room-msg-head">
                  <div class="cn-room-msg-who">
                    <strong>${escapeHtml(ev.author || 'peer')}</strong>
                    <span class="status-pill ${isBot ? 'state-working' : 'state-idle'}">${escapeHtml(kind)}</span>
                    ${isPending ? `<span class="status-pill state-working">sending...</span>` : ''}
                  </div>
                  <span class="muted-text cn-room-msg-time">${isPending ? 'now' : escapeHtml(formatRelativeTime(ev.hlc_ms))}</span>
                </div>
                ${summary ? `<div class="cn-room-msg-body"><strong>${escapeHtml(summary)}</strong></div>` : ''}
                ${
                  compacted
                    ? `<div class="rm-blob-bar">
                         <span>Compacted blob · ${escapeHtml(formatBytes(blobBytes))}</span>
                         <button type="button" class="btn btn-ghost btn-sm cn-hit" data-expand-ev="${escapeHtml(ev.event_id)}">
                           ${expanded ? 'Hide full blob' : '[Expand full blob]'}
                         </button>
                       </div>
                       ${expanded ? `<pre class="rm-blob-full">${escapeHtml(expanded.text || '')}</pre>` : ''}`
                    : text && text !== summary
                      ? `<div class="cn-room-msg-body">${escapeHtml(text)}</div>`
                      : ''
                }
                ${renderAttachmentStripHtml(attachments)}
              </article>
            `;
          })
          .join('');
      }
      return { html, totalCount: all.length };
    }

    function updateRoomPanelLive(roomName) {
      const st = bus.state;
      const rooms = st.rooms || [];
      const summary = rooms.find((r) => r.name === roomName) || null;
      const view = st.roomViews[roomName] || null;
      const heads = Array.isArray(view?.heads) ? view.heads : summary?.heads || [];
      const hasRemote = Boolean(view?.has_remote ?? summary?.has_remote);
      const autoSyncOn = Boolean(view?.auto_sync ?? summary?.auto_sync ?? true);
      const lastSyncAt = Number(view?.last_sync_at ?? summary?.last_sync_at ?? 0);
      const lastSyncError = String(view?.last_sync_error ?? summary?.last_sync_error ?? '').trim();
      const autoSyncLabel = hasRemote
        ? formatSyncBadge(autoSyncOn, lastSyncAt) || 'Auto-sync on'
        : 'Auto-sync on';

      const badgesEl = panelEl.querySelector('#cn-room-badges');
      if (badgesEl) {
        badgesEl.innerHTML = `
          <span class="status-pill ${lastSyncError ? 'state-needs_you' : 'state-working'}" title="${escapeHtml(lastSyncError || 'Background auto-sync active')}">${escapeHtml(autoSyncLabel)}</span>
          <span class="status-pill ${heads.length > 1 ? 'state-needs_you' : 'state-idle'}">${heads.length > 1 ? `${heads.length} branches` : `${Math.max(1, heads.length)} head`}</span>
          ${view?.digest ? `<code class="cn-panel-hash">${escapeHtml(shortHash(view.digest, 8))}</code>` : ''}
        `;
      }

      const feedEl = panelEl.querySelector('#cn-room-feed');
      if (feedEl) {
        const { html, totalCount } = buildRoomFeedHtml(roomName);
        feedEl.innerHTML = html;
        for (const btn of feedEl.querySelectorAll('[data-expand-ev]')) {
          btn.addEventListener('click', () => bus.expandRoomBlob(roomName, btn.dataset.expandEv));
        }
        if (totalCount !== lastRoomEventCount) {
          lastRoomEventCount = totalCount;
          feedEl.scrollTop = feedEl.scrollHeight;
        }
      }
    }

    function renderRoomPanel(forceFull) {
      const rooms = bus.state.rooms || [];
      const roomName = panel.targetId || rooms[0]?.name || bus.state.activeRoomName || '';
      if (!roomName) {
        panelRenderKey = 'room:empty';
        panelEl.innerHTML = `
          ${panelHeaderHtml('Willow Room', 'Rooms', 'Create a shared room to begin')}
          <div class="cn-panel-body">
            <div class="cn-panel-card">
              <p class="muted-text">No Willow rooms exist yet. Open Rooms to create or join a shared room.</p>
              <div class="cn-insp-actions">
                <button type="button" class="btn btn-primary cn-hit" id="cn-room-open-tab">Open Rooms</button>
              </div>
            </div>
          </div>
        `;
        wireCommonPanelControls();
        panelEl.querySelector('#cn-room-open-tab')?.addEventListener('click', () => navigateToRooms());
        return;
      }

      panel.targetId = roomName;
      const key = `room:${roomName}:${rooms.length}`;
      if (!forceFull && panelRenderKey === key && panelEl.querySelector('#cn-room-feed')) {
        updateRoomPanelLive(roomName);
        return;
      }
      panelRenderKey = key;

      const roomSwitcher =
        rooms.length > 1
          ? `
          <div class="cn-pack-bar" role="group" aria-label="Willow rooms">
            ${rooms
              .map(
                (r) =>
                  `<button type="button" class="cn-pack-pill ${r.name === roomName ? 'active' : ''}" data-switch-room="${escapeHtml(r.name)}">${escapeHtml(r.name)}</button>`,
              )
              .join('')}
          </div>`
          : '';

      panelEl.innerHTML = `
        ${panelHeaderHtml(
          'Willow Room',
          roomName,
          '',
          `<button type="button" class="btn btn-ghost cn-hit" id="cn-room-sync" title="Sync room now">Sync</button>`,
        )}
        <div class="cn-panel-badges" id="cn-room-badges"></div>
        ${roomSwitcher}
        <div class="cn-room-feed" id="cn-room-feed" aria-live="polite"></div>
        <form class="cn-room-composer" id="cn-room-reply-form">
          <div id="cn-room-media-tray" hidden></div>
          <textarea
            id="cn-room-reply-input"
            class="textarea-input cn-panel-textarea"
            rows="2"
            placeholder="Message ${escapeHtml(roomName)}... (Ctrl+V pastes image, Enter to send)"
          >${escapeHtml(bus.getRoomDraft(roomName))}</textarea>
          <div class="cn-room-composer-actions">
            <div class="mt-composer-left">
              <button type="button" class="btn btn-ghost mt-attach-btn cn-hit" id="cn-room-attach-btn" title="Attach image or file" aria-label="Attach image or file">+</button>
              <button type="button" class="btn btn-ghost cn-hit" id="cn-room-open-full">Full Rooms view</button>
            </div>
            <button type="submit" class="btn btn-primary cn-hit" id="cn-room-send-btn">Send</button>
          </div>
        </form>
      `;

      wireCommonPanelControls();
      updateRoomPanelLive(roomName);

      panelEl.querySelector('#cn-room-sync')?.addEventListener('click', () => bus.syncRoom(roomName));
      panelEl.querySelector('#cn-room-open-full')?.addEventListener('click', () => navigateToRooms(roomName));

      for (const btn of panelEl.querySelectorAll('[data-switch-room]')) {
        btn.addEventListener('click', () => {
          const nextRoom = btn.dataset.switchRoom;
          if (!nextRoom || nextRoom === roomName) return;
          openPanel('room', { targetId: nextRoom, pushHistory: false });
        });
      }

      const formEl = panelEl.querySelector('#cn-room-reply-form');
      const inputEl = panelEl.querySelector('#cn-room-reply-input');
      const roomTray = attachMediaTray({
        formEl,
        inputEl,
        traySlotEl: panelEl.querySelector('#cn-room-media-tray'),
        attachBtnEl: panelEl.querySelector('#cn-room-attach-btn'),
        onError: (msg) => bus.toast(msg, 'error'),
      });
      inputEl?.addEventListener('input', () => {
        bus.setRoomDraft(roomName, inputEl.value);
      });
      inputEl?.addEventListener('keydown', (e) => {
        if (e.key === 'Enter' && !e.shiftKey) {
          e.preventDefault();
          formEl?.requestSubmit();
        }
      });
      formEl?.addEventListener('submit', async (e) => {
        e.preventDefault();
        const text = (inputEl?.value || '').trim();
        const handles = roomTray.getHandles();
        if (!text && handles.length === 0) return;
        if (roomTray.hasPending()) {
          bus.toast('Wait for image upload to finish before sending.', 'info');
          return;
        }
        if (inputEl) inputEl.value = '';
        const res = await bus.postRoomMessage(roomName, text, 'operator', handles);
        if (res?.ok) {
          roomTray.clear();
        }
        inputEl?.focus();
      });
    }

    // -----------------------------------------------------------------------
    // Selection Inspector Mode 2: Approval View
    // -----------------------------------------------------------------------
    function renderApprovalPanel() {
      const pending = bus.state.approvals || [];
      const decided = bus.state.decidedApprovals || [];
      panelRenderKey = `approval:${pending.map((a) => a.id).join(',')}:${panel.targetId}:${approvalBusy}`;

      if (pending.length === 0) {
        panelEl.innerHTML = `
          ${panelHeaderHtml('Warden', 'Approval', 'All clear')}
          <div class="cn-panel-body">
            <div class="cn-panel-card">
              <strong>No pending approvals</strong>
              <p class="muted-text">All garden workspaces are clear. When Warden pauses an action for review, its amber lantern lights up here.</p>
            </div>
            ${
              decided.length > 0
                ? `<div class="cn-panel-section-title">Decided this session (${decided.length})</div>
                   <div class="cn-panel-list">
                     ${decided
                       .slice(0, 6)
                       .map(
                         (d) => `
                       <div class="ap-resolved-row">
                         <span>${escapeHtml(d.title)}: ${escapeHtml(d.summary)}</span>
                         <span class="status-pill ${d.decision === 'allow' ? 'state-working' : 'state-failed'}">${escapeHtml(d.decision === 'allow' ? 'Approved' : 'Denied')}</span>
                       </div>`,
                       )
                       .join('')}
                   </div>`
                : ''
            }
          </div>
        `;
        wireCommonPanelControls();
        return;
      }

      let activeIdx = pending.findIndex(
        (a) => a.id === panel.targetId || a.tool_use_id === panel.targetId || a.workspace === panel.targetId,
      );
      if (activeIdx < 0) activeIdx = 0;
      const current = pending[activeIdx];
      panel.targetId = current.id || current.tool_use_id || '';
      const isPerm = current.tier === 'permanent';
      const titleName = current.conversation_title || current.conversation_id || current.workspace || 'action';
      const preview = current.diff || current.command || current.summary || 'No command preview attached.';
      const canApprove = !approvalBusy && (!isPerm || approvalConfirmText.trim() === titleName);

      panelEl.innerHTML = `
        ${panelHeaderHtml(
          'Approval Lantern',
          pending.length === 1 ? 'Approval' : `Approval (${pending.length})`,
          `${current.workspace || 'workspace'} · ${current.agent || 'agent'}`,
        )}
        <div class="cn-panel-body">
          ${
            pending.length > 1
              ? `<div class="cn-pack-bar" role="group" aria-label="Pending approvals">
                   ${pending
                     .map(
                       (ap, idx) =>
                         `<button type="button" class="cn-pack-pill ${idx === activeIdx ? 'active' : ''}" data-ap-pick="${escapeHtml(ap.id || ap.tool_use_id || String(idx))}">${escapeHtml(ap.tool || ap.workspace || `#${idx + 1}`)}</button>`,
                     )
                     .join('')}
                 </div>`
              : ''
          }
          <article class="cn-panel-card ${isPerm ? 'is-permanent' : 'is-amber'}">
            <div class="cn-panel-card-top">
              <span class="status-pill ${isPerm ? 'state-failed' : 'state-needs_you'}">
                ${isPerm ? 'Permanent action' : 'Undoable action'}
              </span>
              <span class="muted-text">${escapeHtml(current.tool || 'Tool')}</span>
            </div>
            <strong class="cn-panel-card-title">${escapeHtml(titleName)}</strong>
            <p class="cn-panel-card-copy">${escapeHtml(current.summary || 'Warden paused this tool call for operator review.')}</p>
            <pre class="cn-panel-code">${escapeHtml(preview)}</pre>
            <div class="cn-panel-meta-row muted-text">
              <span>Digest: <code>${escapeHtml(current.action_digest || 'live')}</code></span>
              ${current.workspace ? `<span>Workspace: <strong>${escapeHtml(current.workspace)}</strong></span>` : ''}
            </div>
            ${
              isPerm
                ? `<label class="cn-field" for="cn-ap-confirm-input">
                     <span>Type <strong>${escapeHtml(titleName)}</strong> to confirm permanent approval</span>
                     <input id="cn-ap-confirm-input" type="text" value="${escapeHtml(approvalConfirmText)}" placeholder="${escapeHtml(titleName)}">
                   </label>`
                : ''
            }
            <div class="cn-panel-actions">
              <button type="button" class="btn btn-approve cn-hit" id="cn-ap-approve-once" ${canApprove ? '' : 'disabled'}>Approve</button>
              ${
                isPerm
                  ? ''
                  : `<button type="button" class="btn btn-ghost cn-hit" id="cn-ap-approve-task" ${approvalBusy ? 'disabled' : ''}>Approve task</button>`
              }
              <button type="button" class="btn btn-danger cn-hit" id="cn-ap-deny" ${approvalBusy ? 'disabled' : ''}>Deny</button>
            </div>
            ${
              current.conversation_id
                ? `<div class="cn-panel-actions-secondary">
                     <button type="button" class="btn btn-ghost cn-hit" id="cn-ap-open-wb">Open in Workbench</button>
                   </div>`
                : ''
            }
          </article>
        </div>
      `;

      wireCommonPanelControls();

      for (const btn of panelEl.querySelectorAll('[data-ap-pick]')) {
        btn.addEventListener('click', () => {
          panel.targetId = btn.dataset.apPick || '';
          approvalConfirmText = '';
          renderApprovalPanel();
        });
      }

      const confirmInput = panelEl.querySelector('#cn-ap-confirm-input');
      const approveBtn = panelEl.querySelector('#cn-ap-approve-once');
      if (confirmInput) {
        confirmInput.addEventListener('input', () => {
          approvalConfirmText = confirmInput.value;
          if (approveBtn) {
            approveBtn.disabled = approvalBusy || approvalConfirmText.trim() !== titleName;
          }
        });
        confirmInput.addEventListener('keydown', (e) => {
          if (e.key === 'Enter') e.preventDefault();
        });
      }

      approveBtn?.addEventListener('click', async () => {
        approvalBusy = true;
        renderApprovalPanel();
        const res = await bus.answerApproval(current, 'allow', {
          scope: 'once',
          confirm: isPerm ? approvalConfirmText.trim() : '',
        });
        approvalBusy = false;
        if (res.ok) approvalConfirmText = '';
        renderApprovalPanel();
      });

      panelEl.querySelector('#cn-ap-approve-task')?.addEventListener('click', async () => {
        approvalBusy = true;
        renderApprovalPanel();
        await bus.answerApproval(current, 'allow', { scope: 'task' });
        approvalBusy = false;
        renderApprovalPanel();
      });

      panelEl.querySelector('#cn-ap-deny')?.addEventListener('click', async () => {
        approvalBusy = true;
        renderApprovalPanel();
        await bus.answerApproval(current, 'deny', { scope: 'once' });
        approvalBusy = false;
        approvalConfirmText = '';
        renderApprovalPanel();
      });

      panelEl.querySelector('#cn-ap-open-wb')?.addEventListener('click', () => {
        if (current.conversation_id) host.openConversation(current.conversation_id);
        else host.activate('approvals');
      });
    }

    // -----------------------------------------------------------------------
    // Selection Inspector Mode 3: Workspace / Active Figure View
    // -----------------------------------------------------------------------
    function renderWorkspacePanel() {
      const st = bus.state;
      const convs = st.conversations || [];
      const approvals = st.approvals || [];
      const workspaces = st.workspaces || [];

      let targetWs =
        workspaces.find(
          (w) =>
            String(w.id || '').toLowerCase() === panel.targetId.toLowerCase() ||
            String(w.name || '').toLowerCase() === panel.targetId.toLowerCase(),
        ) || null;
      let focusConv =
        (panel.focusConversationId && convs.find((c) => c.id === panel.focusConversationId)) ||
        convs.find((c) => c.id === panel.targetId) ||
        null;

      if (!targetWs && focusConv) {
        targetWs =
          workspaces.find(
            (w) =>
              (w.conversation_ids || []).includes(focusConv.id) ||
              String(w.name || '').toLowerCase() === String(focusConv.workspace || '').toLowerCase(),
          ) || {
            id: focusConv.workspace || focusConv.id,
            name: focusConv.workspace || focusConv.title || 'Workspace',
            conversation_ids: [focusConv.id],
          };
      }
      if (!targetWs && world) {
        const pav = world.pavilions.find(
          (p) =>
            p.kind === 'workspace' &&
            (String(p.id).toLowerCase() === panel.targetId.toLowerCase() ||
              String(p.name).toLowerCase() === panel.targetId.toLowerCase()),
        );
        if (pav) {
          targetWs = {
            id: pav.id,
            name: pav.name,
            conversation_ids: (pav.conversations || []).map((c) => c.id),
            sampleSummary: pav.summary || '',
          };
        }
      }

      const wsName = targetWs?.name || panel.targetId || 'Workspace';
      const wsConvs = convs.filter(
        (c) =>
          (targetWs?.conversation_ids || []).includes(c.id) ||
          String(c.workspace || '').toLowerCase() === wsName.toLowerCase(),
      );
      if (!focusConv) {
        focusConv =
          wsConvs.find((c) => c.state === 'needs_you') ||
          wsConvs.find((c) => c.state === 'working') ||
          wsConvs[0] ||
          null;
      }
      if (focusConv) {
        panel.focusConversationId = focusConv.id;
      }

      const wsApprovals = approvals.filter(
        (a) =>
          String(a.workspace || '').toLowerCase() === wsName.toLowerCase() ||
          (focusConv && a.conversation_id === focusConv.id),
      );
      const matchedRes = focusConv ? matchResidentForName(focusConv.agent, residents) : null;
      const localLines = focusConv ? st.localTranscripts[focusConv.id] || [] : [];

      panelRenderKey = `ws:${wsName}:${focusConv?.id || ''}:${wsConvs.length}:${wsApprovals.length}:${localLines.length}`;

      panelEl.innerHTML = `
        ${panelHeaderHtml(
          'Workspace Pavilion',
          wsName,
          `${wsConvs.length} active pane${wsConvs.length === 1 ? '' : 's'}`,
        )}
        <div class="cn-panel-body">
          ${
            wsApprovals.length > 0
              ? `<button type="button" class="cn-panel-alert cn-hit" id="cn-ws-open-approval">
                   <span><strong>${wsApprovals.length} approval${wsApprovals.length === 1 ? '' : 's'} waiting</strong> in ${escapeHtml(wsName)}</span>
                   <span class="status-pill state-needs_you">Review &rarr;</span>
                 </button>`
              : ''
          }
          ${
            wsConvs.length > 1
              ? `<div class="cn-pack-bar" role="group" aria-label="Workspace conversations">
                   ${wsConvs
                     .map(
                       (c) =>
                         `<button type="button" class="cn-pack-pill ${focusConv && c.id === focusConv.id ? 'active' : ''}" data-ws-conv="${escapeHtml(c.id)}">${escapeHtml(c.title || c.id)}</button>`,
                     )
                     .join('')}
                 </div>`
              : ''
          }
          ${
            focusConv
              ? `
            <article class="cn-panel-card">
              <div class="cn-panel-card-top">
                <strong>${escapeHtml(focusConv.title || focusConv.id)}</strong>
                <span class="status-pill state-${escapeHtml(focusConv.state || 'idle')}">${escapeHtml(stateLabel(focusConv.state || 'idle'))}</span>
              </div>
              <div class="muted-text">Agent: ${escapeHtml(focusConv.agent || 'agent')} · Pane: <code>${escapeHtml(focusConv.id)}</code></div>
              <p class="cn-panel-card-copy">${escapeHtml(focusConv.last_message || 'Active pane attached to Coppice.')}</p>
              ${
                localLines.length > 0
                  ? `<div class="cn-ws-recent">
                       ${localLines
                         .slice(-3)
                         .map(
                           (ln) =>
                             `<div class="cn-ws-line"><strong>${escapeHtml(ln.role)}:</strong> ${escapeHtml(ln.text)}${renderAttachmentStripHtml(ln.attachments)}</div>`,
                         )
                         .join('')}
                     </div>`
                  : ''
              }
              <div class="cn-panel-actions">
                <button type="button" class="btn btn-primary cn-hit" id="cn-ws-open-wb">Open in Workbench</button>
                ${
                  matchedRes
                    ? `<button type="button" class="btn btn-ghost cn-hit" id="cn-ws-open-res">Resident: ${escapeHtml(matchedRes.name)}</button>`
                    : ''
                }
              </div>
            </article>
            <form class="cn-room-composer" id="cn-ws-msg-form">
              <div id="cn-ws-media-tray" hidden></div>
              <textarea
                id="cn-ws-msg-input"
                class="textarea-input cn-panel-textarea"
                rows="2"
                placeholder="Send quick message to ${escapeHtml(focusConv.title || focusConv.id)}... (Ctrl+V pastes image)"
              >${escapeHtml(bus.getDraft(focusConv.id))}</textarea>
              <div class="cn-room-composer-actions">
                <div class="mt-composer-left">
                  <button type="button" class="btn btn-ghost mt-attach-btn cn-hit" id="cn-ws-attach-btn" title="Attach image or file" aria-label="Attach image or file">+</button>
                  <span class="muted-text">Enter to send</span>
                </div>
                <button type="submit" class="btn btn-primary cn-hit" id="cn-ws-send-btn">Send message</button>
              </div>
            </form>
            `
              : `
            <div class="cn-panel-card">
              <strong>${escapeHtml(wsName)}</strong>
              <p class="muted-text">${escapeHtml(targetWs?.sampleSummary || 'No live conversations attached to this pavilion yet.')}</p>
              <div class="cn-panel-actions">
                <button type="button" class="btn btn-primary cn-hit" id="cn-ws-open-wb">Open Workbench</button>
              </div>
            </div>
            `
          }
        </div>
      `;

      wireCommonPanelControls();

      panelEl.querySelector('#cn-ws-open-approval')?.addEventListener('click', () => {
        openPanel('approval', {
          targetId: wsApprovals[0]?.id || wsApprovals[0]?.tool_use_id || wsName,
          pushHistory: true,
        });
      });

      for (const btn of panelEl.querySelectorAll('[data-ws-conv]')) {
        btn.addEventListener('click', () => {
          panel.focusConversationId = btn.dataset.wsConv || '';
          renderWorkspacePanel();
        });
      }

      panelEl.querySelector('#cn-ws-open-wb')?.addEventListener('click', () => {
        if (focusConv?.id) host.openConversation(focusConv.id);
        else host.activate('workbench');
      });

      panelEl.querySelector('#cn-ws-open-res')?.addEventListener('click', () => {
        if (matchedRes) {
          openPanel('residents', { targetId: matchedRes.id, residentId: matchedRes.id, pushHistory: true });
        }
      });

      const msgForm = panelEl.querySelector('#cn-ws-msg-form');
      const msgInput = panelEl.querySelector('#cn-ws-msg-input');
      const wsTray = attachMediaTray({
        formEl: msgForm,
        inputEl: msgInput,
        traySlotEl: panelEl.querySelector('#cn-ws-media-tray'),
        attachBtnEl: panelEl.querySelector('#cn-ws-attach-btn'),
        onError: (msg) => bus.toast(msg, 'error'),
      });
      msgInput?.addEventListener('input', () => {
        if (focusConv?.id) bus.setDraft(focusConv.id, msgInput.value);
      });
      msgInput?.addEventListener('keydown', (e) => {
        if (e.key === 'Enter' && !e.shiftKey) {
          e.preventDefault();
          msgForm?.requestSubmit();
        }
      });
      msgForm?.addEventListener('submit', async (e) => {
        e.preventDefault();
        if (!focusConv?.id) return;
        const text = (msgInput?.value || '').trim();
        const handles = wsTray.getHandles();
        if (!text && handles.length === 0) return;
        if (wsTray.hasPending()) {
          bus.toast('Wait for image upload to finish before sending.', 'info');
          return;
        }
        if (msgInput) msgInput.value = '';
        const res = await bus.sendPrompt(focusConv.id, text, handles);
        if (res?.ok) {
          wsTray.clear();
        }
        msgInput?.focus();
      });
    }

    // -----------------------------------------------------------------------
    // Selection Inspector Mode 4: Residents & Transmissions View
    // -----------------------------------------------------------------------
    function renderResidentsPanel() {
      const cur = activeResident();
      if (!cur) return;
      const packLabel =
        activePack === 'overlay'
          ? 'Personal Overlay'
          : packs.find((p) => p.id === activePack)?.name || activePack;
      const packPills = [
        ...(overlayActive ? [{ id: 'overlay', name: 'Personal Overlay' }] : []),
        ...packs.map((p) => ({ id: p.id, name: p.name })),
      ];
      const apCount = (bus.state.approvals || []).length;
      const roomCount = (bus.state.rooms || []).length;
      const txStatus =
        apCount > 0
          ? `${apCount} approval${apCount === 1 ? '' : 's'} waiting · ${roomCount} Willow room${roomCount === 1 ? '' : 's'}`
          : `${roomCount} Willow room${roomCount === 1 ? '' : 's'} · Garden calm`;

      panelRenderKey = `residents:${activePack}:${cur.id}:${residents.length}:${creatingResident}`;

      panelEl.innerHTML = `
        ${panelHeaderHtml(
          'Transmissions',
          'Residents',
          `${residents.length} residents · ${packLabel}`,
          `<button type="button" class="btn ${creatingResident ? 'btn-primary' : 'btn-ghost'} cn-hit" id="cn-new-res-toggle">${creatingResident ? 'Cancel' : '+ New Resident'}</button>`,
        )}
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
        <div class="cn-drawer-spotlight">
          <img class="cn-spotlight-portrait" src="${escapeHtml(portraitSrc(cur, false))}" alt="${escapeHtml(cur.name)} hi-bit portrait" width="88" height="88">
          <div class="cn-spotlight-body">
            <div class="cn-tx-meta">
              <span class="cn-tx-badge">${escapeHtml(cur.badge || 'RESIDENT')}</span>
              <strong class="cn-spotlight-name">${escapeHtml(cur.name)}</strong>
            </div>
            <div class="cn-spotlight-title">${escapeHtml(cur.title || '')}</div>
            <div class="muted-text cn-tx-status">${escapeHtml(txStatus)}</div>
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

      wireCommonPanelControls();

      panelEl.querySelector('#cn-new-res-toggle')?.addEventListener('click', () => {
        creatingResident = !creatingResident;
        renderResidentsPanel();
      });

      for (const pbtn of panelEl.querySelectorAll('[data-pack-id]')) {
        pbtn.addEventListener('click', () => {
          const pid = pbtn.dataset.packId;
          if (!pid) return;
          creatingResident = false;
          loadPersonas(pid);
        });
      }

      for (const avBtn of panelEl.querySelectorAll('[data-avatar-id]')) {
        avBtn.addEventListener('click', () => {
          selectedNewAvatar = avBtn.dataset.avatarId || selectedNewAvatar;
          for (const other of panelEl.querySelectorAll('[data-avatar-id]')) {
            other.classList.toggle('selected', other === avBtn);
          }
        });
      }

      panelEl.querySelector('#cn-new-res-form')?.addEventListener('submit', async (ev) => {
        ev.preventDefault();
        const nameInput = panelEl.querySelector('#cn-new-name');
        const roleInput = panelEl.querySelector('#cn-new-role');
        const profileInput = panelEl.querySelector('#cn-new-profile');
        const pandoInput = panelEl.querySelector('#cn-new-pando');
        const quoteInput = panelEl.querySelector('#cn-new-quote');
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

      panelEl.querySelector('#cn-copy-consult')?.addEventListener('click', async () => {
        const cmd = cur.command || `sprig --persona ${cur.id}`;
        try {
          await navigator.clipboard.writeText(cmd);
          bus.toast(`Copied ${cmd}`);
        } catch {
          bus.toast(`Use ${cmd} in terminal or Workbench.`);
        }
      });

      for (const btn of panelEl.querySelectorAll('[data-res-id]')) {
        btn.addEventListener('click', () => {
          activeResidentId = btn.dataset.resId;
          creatingResident = false;
          renderResidentsPanel();
        });
      }
    }

    function isTypingInsidePanel() {
      if (typeof document === 'undefined') return false;
      const active = document.activeElement;
      if (!active || !panelEl.contains(active)) return false;
      const tag = String(active.tagName || '').toUpperCase();
      return tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT';
    }

    function renderInspector(forceFull = false) {
      syncResidentsButton();
      if (!panelEl) return;
      panelEl.hidden = !panel.open;
      panelEl.classList.toggle('open', panel.open);
      if (!panel.open) return;

      if (panel.mode === 'room') {
        renderRoomPanel(forceFull);
        return;
      }
      if (!forceFull && isTypingInsidePanel()) {
        return;
      }
      if (panel.mode === 'approval') {
        renderApprovalPanel();
      } else if (panel.mode === 'workspace') {
        renderWorkspacePanel();
      } else {
        renderResidentsPanel();
      }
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
      const convCount = Array.isArray(bus.state.conversations) ? bus.state.conversations.length : 0;
      const apCount = Array.isArray(bus.state.approvals) ? bus.state.approvals.length : 0;
      const roomCount = Array.isArray(bus.state.rooms) ? bus.state.rooms.length : 0;

      if (legendFiguresLabel) {
        legendFiguresLabel.textContent = convCount > 0 ? `Active figures (${convCount})` : 'Active figure';
      }
      if (legendApprovalsLabel) {
        legendApprovalsLabel.textContent = apCount > 0 ? `Approval lanterns (${apCount})` : 'Approval lantern';
      }
      if (legendRoomsLabel) {
        legendRoomsLabel.textContent = `Willow rooms (${roomCount})`;
      }
      if (legendRoomsBtn) {
        legendRoomsBtn.title =
          roomCount === 0
            ? 'No Willow rooms yet. Click to open Room panel.'
            : `Click to focus Willow room pavilions (${roomCount})`;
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

    function syncPaused() {
      renderer.setPaused(!isMounted || !isVisible || document.hidden || listMode);
    }

    function handleCanvasHit(hit) {
      const routed = routeCanopyHit(hit, bus.state, residents);
      if (!routed) {
        closePanel();
        return;
      }
      openPanel(routed.mode, {
        targetId: routed.targetId,
        focusConversationId: routed.focusConversationId,
        residentId: routed.residentId,
        pushHistory: false,
      });
    }

    // Pointer pan & click-to-inspect in Selection Inspector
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
    });

    canvas.addEventListener('pointerup', (e) => {
      dragging = false;
      canvas.classList.remove('dragging');
      if (!movedDuringDrag) {
        const rect = canvas.getBoundingClientRect();
        const hit = renderer.hitTest(e.clientX - rect.left, e.clientY - rect.top);
        if (hit) {
          handleCanvasHit(hit);
        } else if (panel.open) {
          closePanel();
        }
      }
    });

    legendFiguresBtn?.addEventListener('click', () => {
      const wsPavs = world ? world.pavilions.filter((p) => p.kind === 'workspace') : [];
      const convs = bus.state.conversations || [];
      if (convs.length > 0) {
        const target = convs[figureCycleIndex % convs.length];
        figureCycleIndex = (figureCycleIndex + 1) % convs.length;
        openPanel('workspace', {
          targetId: target.workspace || target.id,
          focusConversationId: target.id,
          pushHistory: false,
        });
        return;
      }
      if (wsPavs.length > 0) {
        const target = wsPavs[figureCycleIndex % wsPavs.length];
        figureCycleIndex = (figureCycleIndex + 1) % wsPavs.length;
        const anchor = isoToWorld(target.gx, target.gy, target.elev || 0);
        renderer.camera.x = anchor.x;
        renderer.camera.y = anchor.y - 24;
        renderer.renderOnce();
        openPanel('workspace', {
          targetId: target.id,
          focusConversationId: target.data?.primaryConversationId || '',
          pushHistory: false,
        });
        return;
      }
      openPanel('residents', { pushHistory: false });
    });

    legendApprovalsBtn?.addEventListener('click', () => {
      const pending = bus.state.approvals || [];
      openPanel('approval', {
        targetId: pending[0]?.id || pending[0]?.tool_use_id || '',
        pushHistory: false,
      });
    });

    legendRoomsBtn?.addEventListener('click', () => {
      const roomPavs = world ? world.pavilions.filter((p) => p.kind === 'room') : [];
      if (roomPavs.length === 0) {
        openPanel('room', { targetId: bus.state.rooms?.[0]?.name || '', pushHistory: false });
        return;
      }
      const target = roomPavs[roomCycleIndex % roomPavs.length];
      roomCycleIndex = (roomCycleIndex + 1) % roomPavs.length;
      const anchor = isoToWorld(target.gx, target.gy, target.elev || 0);
      renderer.camera.x = anchor.x;
      renderer.camera.y = anchor.y - 24;
      renderer.renderOnce();
      openPanel('room', { targetId: target.name, pushHistory: false });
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
    residentsToggleBtn?.addEventListener('click', () => {
      if (panel.open && panel.mode === 'residents') {
        closePanel();
      } else {
        openPanel('residents', { pushHistory: false });
      }
    });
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

    const onKeyDown = (e) => {
      if (e.key !== 'Escape' || !panel.open) return;
      const paletteModal = document.getElementById('palette-modal');
      const pairModal = document.getElementById('pair-modal');
      const settingsModal = document.getElementById('settings-modal');
      if (
        (paletteModal && !paletteModal.hidden) ||
        (pairModal && !pairModal.hidden) ||
        (settingsModal && !settingsModal.hidden)
      ) {
        return;
      }
      e.preventDefault();
      closePanel();
    };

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

    window.addEventListener('keydown', onKeyDown);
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

    const roomPollTimer = setInterval(() => {
      if (!isMounted || !isVisible || (typeof document !== 'undefined' && document.hidden)) return;
      if (panel.open && panel.mode === 'room' && panel.targetId) {
        bus.fetchRoomView(panel.targetId, { silent: true });
      }
    }, 2500);

    const unsub = subscribeCanopyBus(bus, () => {
      rebuildWorld(false);
      renderInspector(false);
      if (listMode) renderAccessibleList();
    });
    const unsubAuthPersonas = bus.subscribe((st, kind) => {
      if (!personasLoadedFromAPI && !personasLoadingFromAPI && !st?.authRequired && (kind === 'auth' || kind === 'state')) {
        if (!bus.state.authRequired && bus.state.revision > 0) {
      loadPersonas(requestedPack);
    }
      }
    });

    syncSkinButtons();
    syncLightButtons();
    applyVRComfort(vrComfort);
    renderer.resize();
    rebuildWorld(true);
    if (panel.open && panel.mode === 'room' && panel.targetId) {
      bus.fetchRoomView(panel.targetId);
    }
    renderInspector(true);
    renderer.start();

    if (!bus.state.authRequired && bus.state.revision > 0) {
      loadPersonas(requestedPack);
    }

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
      clearInterval(roomPollTimer);
      renderer.stop();
      unsub();
      unsubAuthPersonas();
      if (observer) observer.disconnect();
      window.removeEventListener('keydown', onKeyDown);
      document.removeEventListener('visibilitychange', onVisChange);
      window.removeEventListener('resize', onResize);
      window.removeEventListener('coppice:theme', onTheme);
    };
  },
};
