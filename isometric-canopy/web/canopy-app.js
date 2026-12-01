/* Canopy Unified Web UI (Recommended Remix)
 * - Living Kyoto Sanctuary Island (smooth diamond, generous breathing room,
 *   zero hopping SVG people/drones, diegetic amber lanterns & lit stone paths)
 * - Unified Steward Conversation & Triage Desk (58/42 desktop, 3-detent mobile sheet)
 * - Pure Kyoto canvas in ?embed=1 with CanopyBridge.postMessage(repoId) for Flutter
 * - Real live-streaming voice captions (/api/voice/partial -> /api/voice/transcribe)
 *   + Voice #6 sentence-streaming playback (/api/voice/tts/stream) + <15ms barge-in
 */
(function () {
  'use strict';

  const auth = window.canopyAuth || {
    fetch: (p, init) => fetch(p, init),
    wsProtocols: () => ['canopy.v1'],
    loadMedia: () => {},
  };

  const urlParams = new URLSearchParams(location.search);
  const IS_EMBED = urlParams.get('embed') === '1';
  const prefersReducedMotion =
    window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;

  if (IS_EMBED) {
    document.body.classList.add('is-embed');
  }

  const $ = (id) => document.getElementById(id);

  function esc(text) {
    return String(text == null ? '' : text)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;');
  }

  // Exact Kyoto sprite & terrain metadata from skins/kyoto-garden/
  const SPRITE_META = {
    k01: { file: './skins/kyoto-garden/sprites/k01.webp', fb: './skins/kyoto-garden/sprites/k01.png', w: 470, h: 512, ax: 0.4989, ay: 0.8845 },
    k02: { file: './skins/kyoto-garden/sprites/k02.webp', fb: './skins/kyoto-garden/sprites/k02.png', w: 512, h: 504, ax: 0.4996, ay: 0.8856 },
    k03: { file: './skins/kyoto-garden/sprites/k03.webp', fb: './skins/kyoto-garden/sprites/k03.png', w: 512, h: 432, ax: 0.4998, ay: 0.8833 },
    k04: { file: './skins/kyoto-garden/sprites/k04.webp', fb: './skins/kyoto-garden/sprites/k04.png', w: 512, h: 510, ax: 0.4995, ay: 0.8761 },
    k05: { file: './skins/kyoto-garden/sprites/k05.webp', fb: './skins/kyoto-garden/sprites/k05.png', w: 512, h: 465, ax: 0.4986, ay: 0.8841 },
    k06: { file: './skins/kyoto-garden/sprites/k06.webp', fb: './skins/kyoto-garden/sprites/k06.png', w: 512, h: 499, ax: 0.4991, ay: 0.8820 },
  };

  const TERRAIN_META = {
    meadow_a:       { file: './skins/kyoto-garden/terrain/meadow_a.webp',       fb: './skins/kyoto-garden/terrain/meadow_a.png',       w: 256, h: 128, ax: 128, ay: 64 },
    meadow_b:       { file: './skins/kyoto-garden/terrain/meadow_b.webp',       fb: './skins/kyoto-garden/terrain/meadow_b.png',       w: 256, h: 128, ax: 128, ay: 64 },
    plaza:          { file: './skins/kyoto-garden/terrain/plaza.webp',          fb: './skins/kyoto-garden/terrain/plaza.png',          w: 256, h: 128, ax: 128, ay: 64 },
    water:          { file: './skins/kyoto-garden/terrain/water.webp',          fb: './skins/kyoto-garden/terrain/water.png',          w: 256, h: 128, ax: 128, ay: 64 },
    meadow_terrace: { file: './skins/kyoto-garden/terrain/meadow_terrace.webp', fb: './skins/kyoto-garden/terrain/meadow_terrace.png', w: 256, h: 148, ax: 128, ay: 64 },
    grove_trees:    { file: './skins/kyoto-garden/terrain/grove_trees.webp',    fb: './skins/kyoto-garden/terrain/grove_trees.png',    w: 256, h: 220, ax: 128, ay: 182 },
    grove_small:    { file: './skins/kyoto-garden/terrain/grove_small.webp',    fb: './skins/kyoto-garden/terrain/grove_small.png',    w: 256, h: 192, ax: 128, ay: 154 },
    grove_cypress:  { file: './skins/kyoto-garden/terrain/grove_cypress.webp',  fb: './skins/kyoto-garden/terrain/grove_cypress.png',  w: 256, h: 220, ax: 128, ay: 182 },
  };

  // Generously spaced Kyoto pavilion slots around central Steward Hall
  // Mathematically collision-free across both 1440x900 (58% pane) and 390x844 (upper half)
  const PAVILION_SLOTS = [
    { slot: 'nw', sprite: 'k01', wx: -270, wy: -295, scale: 0.68, lanternOffsetY: -18, pathCtrl: { x: -195, y: -115 } },
    { slot: 'ne', sprite: 'k02', wx: 270,  wy: -295, scale: 0.68, lanternOffsetY: -20, pathCtrl: { x: 205,  y: -115 } },
    { slot: 'w',  sprite: 'k04', wx: -520, wy: 60,   scale: 0.67, lanternOffsetY: -22, pathCtrl: { x: -265, y: 100 } },
    { slot: 'e',  sprite: 'k06', wx: 520,  wy: 55,   scale: 0.67, lanternOffsetY: -20, pathCtrl: { x: 265,  y: 95 } },
    { slot: 'se', sprite: 'k05', wx: 270,  wy: 350,  scale: 0.68, lanternOffsetY: -12, pathCtrl: { x: 175,  y: 220 } },
  ];

  const STEWARD_HALL = {
    id: '__steward__',
    repoId: '',
    name: 'Steward Hall',
    sprite: 'k03',
    wx: 0,
    wy: 14,
    scale: 0.72,
    isSteward: true,
    depth: 14,
  };

  const DEFAULT_REPOS = [
    { id: 'openDaisugi', branch: 'master', dirty: false, active_agents: 1, status: 'working' },
    { id: 'sprig', branch: 'main', dirty: false, active_agents: 0, status: 'idle' },
    { id: 'coppice', branch: 'main', dirty: false, active_agents: 0, status: 'idle' },
    { id: 'pando', branch: 'main', dirty: false, active_agents: 0, status: 'idle' },
    { id: 'canopy-app', branch: 'main', dirty: false, active_agents: 0, status: 'idle' },
  ];

  const PRIORITY_FLAGSHIPS = [
    'opendaisugi',
    'sprig',
    'coppice',
    'pando',
    'canopy-app',
  ];

  const state = {
    night: false,
    detent: 'half', // peek | half | full (mobile <= 900px)
    focusedRepo: '', // '' means Workshop (All)
    hoveredId: null,
    v1: null,
    items: [],
    swarm: null,
    buildings: [STEWARD_HALL],
    paths: {},
    dissolveMap: {}, // repoId -> 0..1 golden lantern extinguish progress
    pulsePaths: {},  // repoId -> timestamp ms
    attachments: [],
    triageExpanded: false,
    lastUndo: null,
    undoTimer: null,
    talkBack: false,
    speaking: false,
    speakingItemId: null,
    listening: false,
    polishing: false,
    liveCaption: '',
    sending: false,
    sendingPrompt: '',
    errorMsg: '',
    ws: null,
    wsRetryMs: 2000,
    cam: { x: 0, y: -30, zoom: 0.52, tx: 0, ty: -30, tzoom: 0.52 },
    homeCam: { x: 0, y: -30, zoom: 0.52 },
    userPanned: false,
    stageW: 800,
    stageH: 800,
    dragMoved: false,
  };

  const images = {};
  const terrainTiles = [];
  const groves = [];
  const koiFish = [
    { gx: -2.0, gy: -0.5, phase: 0.3, speed: 0.22, color: '#e26a3c' },
    { gx: -0.6, gy: 2.1,  phase: 2.1, speed: 0.18, color: '#f6f2e8' },
    { gx: 0.1,  gy: -3.2, phase: 3.9, speed: 0.20, color: '#e99038' },
  ];

  function isoToWorld(gx, gy) {
    return { x: (gx - gy) * 128, y: (gx + gy) * 64 };
  }

  function quadPoint(p0, p1, p2, t) {
    const u = 1 - t;
    return {
      x: u * u * p0.x + 2 * u * t * p1.x + t * t * p2.x,
      y: u * u * p0.y + 2 * u * t * p1.y + t * t * p2.y,
    };
  }

  function buildKyotoIsland() {
    terrainTiles.length = 0;
    groves.length = 0;

    // Smooth 11x11 diamond Kyoto sanctuary (gx, gy in -5..5 -> zero sawtooth edges)
    const waterSet = new Set([
      '-1,-5', '-1,-4', '0,-4', '0,-3', '0,-2',
      '-1,-2', '-2,-1', '-2,0', '-2,1', '-1,2',
      '-1,3', '0,3', '0,4', '0,5',
    ]);
    const plazaSet = new Set([
      '0,0', '-1,0', '1,0', '0,-1', '0,1', '-1,-1', '1,-1',
    ]);

    for (let gx = -5; gx <= 5; gx++) {
      for (let gy = -5; gy <= 5; gy++) {
        const key = `${gx},${gy}`;
        let type = ((gx * 7 + gy * 13) & 1) === 0 ? 'meadow_a' : 'meadow_b';
        if (plazaSet.has(key)) type = 'plaza';
        if (waterSet.has(key)) type = 'water';
        if ((gx === 5 || gy === 5) && type !== 'water' && type !== 'plaza') {
          type = 'meadow_terrace';
        }
        const pos = isoToWorld(gx, gy);
        terrainTiles.push({ gx, gy, wx: pos.x, wy: pos.y, type, depth: pos.y });
      }
    }
    terrainTiles.sort((a, b) => a.depth - b.depth);

    // Sheltering crimson maple, bamboo & black pine groves around outer corners
    const groveSpec = [
      { gx: -4.4, gy: -3.2, type: 'grove_trees', s: 0.88 },
      { gx: -3.9, gy: -4.4, type: 'grove_small', s: 0.78 },
      { gx: 2.3,  gy: -4.5, type: 'grove_trees', s: 0.88 },
      { gx: 4.3,  gy: -3.1, type: 'grove_small', s: 0.82 },
      { gx: -4.5, gy: 0.7,  type: 'grove_small', s: 0.82 },
      { gx: -3.8, gy: 4.1,  type: 'grove_trees', s: 0.90 },
      { gx: -1.6, gy: 4.4,  type: 'grove_small', s: 0.82 },
      { gx: 4.5,  gy: 1.1,  type: 'grove_cypress', s: 0.82 },
      { gx: 4.5,  gy: -0.6, type: 'grove_small', s: 0.78 },
    ];
    groveSpec.forEach((g) => {
      const p = isoToWorld(g.gx, g.gy);
      groves.push({ wx: p.x, wy: p.y, type: g.type, s: g.s, depth: p.y });
    });
  }

  function cleanProjectName(rawId) {
    const clean = String(rawId || '').trim();
    if (!clean || /^code\s*\(\d+\)$/i.test(clean)) return '';
    return clean;
  }

  function isWaitingItem(item) {
    if (!item) return false;
    const st = String(item.status || '').toLowerCase();
    if (st === 'approved' || st === 'denied' || st === 'snoozed' || st === 'archived') {
      return false;
    }
    const verdict = item.warden && item.warden.verdict;
    return item.kind === 'warden_ask' || verdict === 'ask' || (item.priority === 'P0' && st === 'unread');
  }

  function waitingItemsFor(repoFilter) {
    return state.items.filter((it) => {
      if (!isWaitingItem(it)) return false;
      if (repoFilter && String(it.repo || '').toLowerCase() !== repoFilter.toLowerCase()) {
        return false;
      }
      return true;
    });
  }

  function activeRepoSet() {
    const active = new Set();
    const repos = (state.v1 && Array.isArray(state.v1.repos) ? state.v1.repos : []) || [];
    repos.forEach((r) => {
      if (r && (Number(r.active_agents || 0) > 0 || r.status === 'working')) {
        active.add(String(r.id || '').toLowerCase());
      }
    });
    const workers = (state.swarm && Array.isArray(state.swarm.workers) ? state.swarm.workers : []) || [];
    workers.forEach((w) => {
      if (w && w.repo && (w.state === 'working' || w.state === 'running')) {
        active.add(String(w.repo).toLowerCase());
      }
    });
    return active;
  }

  function selectFlagshipRepos() {
    const raw = (state.v1 && Array.isArray(state.v1.repos) && state.v1.repos.length)
      ? state.v1.repos
      : DEFAULT_REPOS;
    const active = activeRepoSet();
    const waitingCounts = {};
    waitingItemsFor('').forEach((it) => {
      const k = String(it.repo || '').toLowerCase();
      waitingCounts[k] = (waitingCounts[k] || 0) + 1;
    });

    const cleaned = [];
    const seen = new Set();
    for (const r of raw) {
      const name = cleanProjectName(r && r.id);
      if (!name) continue;
      const key = name.toLowerCase();
      if (seen.has(key)) continue;
      seen.add(key);
      cleaned.push({ ...r, id: name });
    }

    cleaned.sort((a, b) => {
      const ak = a.id.toLowerCase();
      const bk = b.id.toLowerCase();
      const aw = waitingCounts[ak] || 0;
      const bw = waitingCounts[bk] || 0;
      if (aw !== bw) return bw - aw;
      const aa = active.has(ak) ? 1 : 0;
      const ba = active.has(bk) ? 1 : 0;
      if (aa !== ba) return ba - aa;
      const ap = PRIORITY_FLAGSHIPS.indexOf(ak);
      const bp = PRIORITY_FLAGSHIPS.indexOf(bk);
      if (ap !== -1 && bp !== -1) return ap - bp;
      if (ap !== -1) return -1;
      if (bp !== -1) return 1;
      if (Boolean(a.dirty) !== Boolean(b.dirty)) return a.dirty ? -1 : 1;
      return a.id.localeCompare(b.id);
    });

    const picked = cleaned.slice(0, PAVILION_SLOTS.length);
    if (
      state.focusedRepo &&
      !picked.some((r) => r.id.toLowerCase() === state.focusedRepo.toLowerCase())
    ) {
      const found = cleaned.find((r) => r.id.toLowerCase() === state.focusedRepo.toLowerCase());
      if (found && picked.length) {
        picked[picked.length - 1] = found;
      }
    }
    return picked;
  }

  function rebuildBuildings() {
    const flagships = selectFlagshipRepos();
    const waitingByRepo = {};
    waitingItemsFor('').forEach((it) => {
      const k = String(it.repo || '').toLowerCase();
      waitingByRepo[k] = (waitingByRepo[k] || 0) + 1;
    });

    const list = [{ ...STEWARD_HALL, pending: 0 }];
    const paths = {};

    flagships.forEach((repo, idx) => {
      const slot = PAVILION_SLOTS[idx];
      if (!slot) return;
      const pending = waitingByRepo[repo.id.toLowerCase()] || 0;
      const b = {
        id: repo.id,
        repoId: repo.id,
        name: repo.id,
        branch: repo.branch || 'main',
        dirty: Boolean(repo.dirty),
        sprite: slot.sprite,
        wx: slot.wx,
        wy: slot.wy,
        scale: slot.scale,
        lanternOffsetY: slot.lanternOffsetY,
        depth: slot.wx * 0.0001 + slot.wy,
        pending,
        isSteward: false,
      };
      list.push(b);

      // Curved Kyoto tobi-ishi stepping-stone path from Steward Hall
      const p0 = { x: STEWARD_HALL.wx, y: STEWARD_HALL.wy + 14 };
      const p2 = { x: b.wx, y: b.wy + 12 };
      const p1 = slot.pathCtrl;
      const stones = [];
      const count = 10;
      for (let i = 1; i < count; i++) {
        const t = i / count;
        const pt = quadPoint(p0, p1, p2, t);
        const next = quadPoint(p0, p1, p2, Math.min(1, t + 0.03));
        const angle = Math.atan2(next.y - pt.y, next.x - pt.x);
        stones.push({
          x: pt.x,
          y: pt.y,
          rx: 12 + ((i * 5) % 4),
          ry: 7 + ((i * 3) % 2),
          angle: angle * 0.25,
          t,
        });
      }
      paths[b.id] = { p0, p1, p2, stones };
    });

    state.buildings = list;
    state.paths = paths;
    rebuildHotspots();
  }

  // Accessible semantic buttons overlaid on pavilion footprints
  function rebuildHotspots() {
    const host = $('pavilion-hotspots');
    if (!host) return;
    host.innerHTML = '';
    state.buildings.forEach((b) => {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'pavilion-hotspot';
      btn.dataset.buildingId = b.id;
      btn.setAttribute(
        'aria-label',
        b.isSteward ? 'Steward Hall, show full workshop' : `Focus ${b.name}`
      );
      btn.addEventListener('pointerenter', () => {
        state.hoveredId = b.id;
      });
      btn.addEventListener('pointerleave', () => {
        if (state.hoveredId === b.id) state.hoveredId = null;
      });
      btn.addEventListener('click', (ev) => {
        ev.stopPropagation();
        if (state.dragMoved) return;
        onSelectBuilding(b);
      });
      host.appendChild(btn);
    });
    positionHotspots();
  }

  function isMobileViewport() {
    return !IS_EMBED && window.innerWidth <= 900;
  }

  function visibleStageCenterY() {
    if (!isMobileViewport()) return state.stageH * 0.50;
    const desk = $('steward-desk');
    const deskH = desk ? desk.getBoundingClientRect().height : state.stageH * 0.48;
    const openH = Math.max(180, state.stageH - deskH);
    return openH * 0.52;
  }

  function computeHomeCamera() {
    const w = Math.max(1, state.stageW);
    const h = Math.max(1, state.stageH);
    let availW = w;
    let availH = h;

    if (isMobileViewport()) {
      const desk = $('steward-desk');
      const deskH = desk ? desk.getBoundingClientRect().height : h * 0.48;
      availH = Math.max(210, h - deskH);
    }

    // World bounding box covering all 6 pavilions + top amber lanterns + bottom nameplates
    const worldW = 1480;
    const worldH = 1140;
    const padX = isMobileViewport() ? 22 : 64;
    const padY = isMobileViewport() ? 28 : 72;
    const zoom = Math.max(
      0.22,
      Math.min(0.60, Math.min((availW - padX) / worldW, (availH - padY) / worldH))
    );
    return { x: 0, y: -52, zoom };
  }

  function worldToScreen(wx, wy) {
    const cx = state.stageW * 0.5;
    const cy = visibleStageCenterY();
    return {
      x: cx + (wx - state.cam.x) * state.cam.zoom,
      y: cy + (wy - state.cam.y) * state.cam.zoom,
    };
  }

  function screenToWorld(sx, sy) {
    const cx = state.stageW * 0.5;
    const cy = visibleStageCenterY();
    return {
      x: (sx - cx) / state.cam.zoom + state.cam.x,
      y: (sy - cy) / state.cam.zoom + state.cam.y,
    };
  }

  function positionHotspots() {
    const host = $('pavilion-hotspots');
    if (!host) return;
    host.querySelectorAll('.pavilion-hotspot').forEach((btn) => {
      const b = state.buildings.find((x) => x.id === btn.dataset.buildingId);
      if (!b) return;
      const meta = SPRITE_META[b.sprite];
      const pt = worldToScreen(b.wx, b.wy - meta.h * b.scale * 0.34);
      const bw = Math.max(54, meta.w * b.scale * 0.70 * state.cam.zoom);
      const bh = Math.max(54, meta.h * b.scale * 0.78 * state.cam.zoom);
      btn.style.left = `${pt.x}px`;
      btn.style.top = `${pt.y}px`;
      btn.style.width = `${bw}px`;
      btn.style.height = `${bh}px`;
    });
  }

  function updateRecenterButton() {
    const btn = $('recenter-btn');
    if (!btn) return;
    const moved =
      Math.abs(state.cam.tx - state.homeCam.x) > 35 ||
      Math.abs(state.cam.ty - state.homeCam.y) > 35 ||
      Math.abs(state.cam.tzoom - state.homeCam.zoom) > 0.05;
    btn.hidden = !moved;
  }

  function resetCamera() {
    state.userPanned = false;
    state.homeCam = computeHomeCamera();
    state.cam.tx = state.homeCam.x;
    state.cam.ty = state.homeCam.y;
    state.cam.tzoom = state.homeCam.zoom;
    updateRecenterButton();
  }

  function notifyEmbedBridge(repoId) {
    if (window.CanopyBridge && typeof window.CanopyBridge.postMessage === 'function') {
      try {
        window.CanopyBridge.postMessage(String(repoId || ''));
      } catch (_) {}
    }
    if (window.parent && window.parent !== window) {
      try {
        window.parent.postMessage({ type: 'canopy:focusRepo', repo: String(repoId || '') }, '*');
      } catch (_) {}
    }
  }

  function setFocusedRepo(repoId, opts) {
    const o = opts || {};
    const next = cleanProjectName(repoId);
    state.focusedRepo = next;
    state.triageExpanded = false;

    const b = next
      ? state.buildings.find((x) => !x.isSteward && x.repoId.toLowerCase() === next.toLowerCase())
      : null;

    if (b) {
      // Gentle framing shift toward the focused pavilion without clipping edges
      state.cam.tx = b.wx * 0.36;
      state.cam.ty = state.homeCam.y + b.wy * 0.24;
      state.cam.tzoom = Math.min(0.68, state.homeCam.zoom * 1.12);
      state.userPanned = true;
    } else {
      resetCamera();
    }

    updateRecenterButton();
    if (!o.silentBridge) {
      notifyEmbedBridge(next);
    }
    if (!IS_EMBED) {
      renderDeskHeader();
      renderTriageRibbon();
      renderStream();
      updateComposerPlaceholder();
    }
  }

  function onSelectBuilding(b) {
    if (!b || b.isSteward) {
      setFocusedRepo('');
      return;
    }
    if (state.focusedRepo.toLowerCase() === b.repoId.toLowerCase()) {
      setFocusedRepo('');
    } else {
      setFocusedRepo(b.repoId);
    }
  }

  // Expose bridge helper for Flutter WebView -> Web sync
  window.canopyFocusRepo = function (repoId) {
    setFocusedRepo(repoId || '', { silentBridge: true });
  };
  window.canopyRefresh = function () {
    return refreshAll();
  };

  /* =========================================================================
     KYOTO CANVAS RENDERER (ZERO HOPPING PEOPLE / DRONES)
     ========================================================================= */
  const canvas = $('kyoto-canvas');
  const ctx = canvas ? canvas.getContext('2d') : null;

  function resizeCanvas() {
    const stage = $('kyoto-stage');
    if (!stage || !canvas || !ctx) return;
    const rect = stage.getBoundingClientRect();
    const w = Math.max(1, rect.width);
    const h = Math.max(1, rect.height);
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    state.stageW = w;
    state.stageH = h;
    canvas.width = Math.round(w * dpr);
    canvas.height = Math.round(h * dpr);
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    state.homeCam = computeHomeCamera();
    if (!state.userPanned && !state.focusedRepo) {
      state.cam.tx = state.homeCam.x;
      state.cam.ty = state.homeCam.y;
      state.cam.tzoom = state.homeCam.zoom;
    }
  }

  function drawRoundedRect(x, y, w, h, r) {
    ctx.beginPath();
    ctx.moveTo(x + r, y);
    ctx.arcTo(x + w, y, x + w, y + h, r);
    ctx.arcTo(x + w, y + h, x, y + h, r);
    ctx.arcTo(x, y + h, x, y, r);
    ctx.arcTo(x, y, x + w, y, r);
    ctx.closePath();
  }

  function drawSteppingStonePath(buildingId, now, isLit) {
    const path = state.paths[buildingId];
    if (!path) return;
    const pulseUntil = state.pulsePaths[buildingId] || 0;
    const isPulsing = now < pulseUntil;
    const glowStrength = isLit ? (isPulsing ? 1.0 : 0.78) : 0;

    if (glowStrength > 0) {
      ctx.save();
      ctx.beginPath();
      ctx.moveTo(path.p0.x, path.p0.y);
      ctx.quadraticCurveTo(path.p1.x, path.p1.y, path.p2.x, path.p2.y);
      ctx.strokeStyle = `rgba(232, 168, 66, ${0.24 * glowStrength})`;
      ctx.lineWidth = 22;
      ctx.lineCap = 'round';
      ctx.stroke();

      ctx.strokeStyle = `rgba(248, 206, 108, ${0.44 * glowStrength})`;
      ctx.lineWidth = 7;
      ctx.stroke();
      ctx.restore();
    }

    const wavePhase = (now * 0.00052) % 1;
    path.stones.forEach((st) => {
      ctx.save();
      ctx.translate(st.x, st.y);
      ctx.rotate(st.angle);

      ctx.fillStyle = state.night ? 'rgba(8, 12, 16, 0.36)' : 'rgba(32, 46, 30, 0.22)';
      ctx.beginPath();
      ctx.ellipse(0, 3, st.rx + 1.5, st.ry + 1, 0, 0, Math.PI * 2);
      ctx.fill();

      let fill = state.night ? '#51606b' : '#d6d1c3';
      let stroke = state.night ? 'rgba(210, 166, 98, 0.26)' : 'rgba(84, 78, 66, 0.34)';
      if (glowStrength > 0) {
        const dist = Math.abs(((st.t - wavePhase + 1) % 1) - 0.5);
        const pulse = prefersReducedMotion ? 0.6 : Math.max(0, 1 - dist * 4.5);
        fill = pulse > 0.35 ? '#f8e2ae' : '#e8d9b8';
        stroke = `rgba(218, 146, 44, ${0.48 + pulse * 0.45})`;
      }

      ctx.fillStyle = fill;
      ctx.beginPath();
      ctx.ellipse(0, 0, st.rx, st.ry, 0, 0, Math.PI * 2);
      ctx.fill();
      ctx.strokeStyle = stroke;
      ctx.lineWidth = glowStrength > 0 ? 1.8 : 1.1;
      ctx.stroke();
      ctx.restore();
    });

    if (glowStrength > 0 && !prefersReducedMotion) {
      const moteCount = isPulsing ? 4 : 3;
      for (let i = 0; i < moteCount; i++) {
        const t = (now * 0.0003 + i / moteCount) % 1;
        const pt = quadPoint(path.p0, path.p1, path.p2, t);
        const fade = Math.sin(t * Math.PI);
        const r = 15 * fade + 4;
        const grad = ctx.createRadialGradient(pt.x, pt.y - 3, 1, pt.x, pt.y - 3, r);
        grad.addColorStop(0, `rgba(255, 245, 204, ${0.92 * fade})`);
        grad.addColorStop(0.45, `rgba(238, 168, 56, ${0.62 * fade})`);
        grad.addColorStop(1, 'rgba(238, 168, 56, 0)');
        ctx.fillStyle = grad;
        ctx.beginPath();
        ctx.arc(pt.x, pt.y - 3, r, 0, Math.PI * 2);
        ctx.fill();
      }
    }
  }

  function drawKoiStreamLife(now) {
    const sec = now * 0.001;
    koiFish.forEach((f) => {
      const drift = prefersReducedMotion ? 0 : Math.sin(sec * f.speed + f.phase) * 0.32;
      const p = isoToWorld(f.gx + drift * 0.25, f.gy + drift);
      const ang = Math.cos(sec * f.speed + f.phase) > 0 ? 0.52 : -2.6;
      ctx.save();
      ctx.translate(p.x, p.y);
      ctx.rotate(ang);
      ctx.fillStyle = f.color;
      ctx.globalAlpha = state.night ? 0.65 : 0.85;
      ctx.beginPath();
      ctx.ellipse(0, 0, 9.5, 3.8, 0, 0, Math.PI * 2);
      ctx.fill();
      const r = 10 + ((sec * 9 + f.phase * 6) % 18);
      ctx.strokeStyle = 'rgba(255, 255, 255, 0.24)';
      ctx.lineWidth = 1.6;
      ctx.beginPath();
      ctx.ellipse(0, 0, r, r * 0.5, 0, 0, Math.PI * 2);
      ctx.stroke();
      ctx.restore();
    });
  }

  function drawPaperLanternScreen(sx, sy, count, alpha, now, isHighlighted) {
    if (alpha <= 0.01) return;
    const bob = prefersReducedMotion ? 0 : Math.sin(now * 0.0022 + sx * 0.02) * 3;
    const ly = sy + bob + (isHighlighted ? -4 : 0);

    ctx.save();
    ctx.globalAlpha = alpha;

    // Subtle tether down toward roof ridge
    ctx.strokeStyle = 'rgba(184, 108, 36, 0.42)';
    ctx.lineWidth = 1.2;
    ctx.beginPath();
    ctx.moveTo(sx, ly + 15);
    ctx.lineTo(sx, sy + 28);
    ctx.stroke();

    // Warm candlelight halo
    const haloR = isHighlighted ? 44 : 36;
    const pulse = prefersReducedMotion ? 1 : 0.93 + Math.sin(now * 0.0028 + sx) * 0.07;
    const halo = ctx.createRadialGradient(sx, ly, 3, sx, ly, haloR * pulse);
    halo.addColorStop(0, 'rgba(252, 206, 104, 0.62)');
    halo.addColorStop(0.5, 'rgba(234, 144, 42, 0.24)');
    halo.addColorStop(1, 'rgba(234, 144, 42, 0)');
    ctx.fillStyle = halo;
    ctx.beginPath();
    ctx.arc(sx, ly, haloR * pulse, 0, Math.PI * 2);
    ctx.fill();

    // Kyoto chochin paper body
    const lw = 26;
    const lh = 30;
    const bodyGrad = ctx.createRadialGradient(sx - 2, ly - 3, 2, sx, ly, 19);
    bodyGrad.addColorStop(0, '#fff4cf');
    bodyGrad.addColorStop(0.5, '#f7bc52');
    bodyGrad.addColorStop(1, '#d26b1f');
    ctx.fillStyle = bodyGrad;
    drawRoundedRect(sx - lw / 2, ly - lh / 2, lw, lh, 11);
    ctx.fill();
    ctx.strokeStyle = 'rgba(128, 56, 18, 0.55)';
    ctx.lineWidth = 1.1;
    ctx.stroke();

    // Timber top & bottom caps
    ctx.fillStyle = '#2d2015';
    drawRoundedRect(sx - 8, ly - lh / 2 - 2.5, 16, 4, 2);
    ctx.fill();
    drawRoundedRect(sx - 7, ly + lh / 2 - 1.5, 14, 3.5, 1.8);
    ctx.fill();

    // High-contrast numeral
    ctx.fillStyle = '#1f160d';
    ctx.font = '700 13.5px "Inter", system-ui, sans-serif';
    ctx.textAlign = 'center';
    ctx.textBaseline = 'middle';
    ctx.fillText(String(count), sx, ly + 0.5);

    ctx.restore();
  }

  function drawNameplateScreen(sx, sy, b, isSelected, isHovered, isLit) {
    const compact = isMobileViewport() || state.stageW < 460;
    const label = b.name;
    const fontSize = compact ? 10 : 12.5;
    const pillH = compact ? 20 : 25;
    const padX = compact ? 7 : 11;
    const showDot = isLit && !b.pending && !b.isSteward;

    ctx.save();
    ctx.font = `600 ${fontSize}px "Inter", system-ui, sans-serif`;
    const textW = ctx.measureText(label).width;
    const pillW = textW + padX * 2 + (showDot ? 11 : 0);
    const px = Math.round(sx - pillW / 2);
    const py = Math.round(sy - pillH / 2);

    ctx.fillStyle = isSelected
      ? (state.night ? '#de6d43' : '#1e231e')
      : state.night
        ? 'rgba(23, 21, 19, 0.90)'
        : 'rgba(250, 246, 238, 0.94)';
    drawRoundedRect(px, py, pillW, pillH, pillH / 2);
    ctx.fill();

    ctx.strokeStyle = isSelected
      ? (state.night ? '#de6d43' : '#1e231e')
      : (isHovered || b.pending > 0)
        ? 'rgba(181, 72, 34, 0.48)'
        : state.night
          ? 'rgba(222, 178, 114, 0.28)'
          : 'rgba(94, 78, 58, 0.24)';
    ctx.lineWidth = isSelected || isHovered ? 1.5 : 1;
    ctx.stroke();

    let tx = sx;
    if (showDot) {
      ctx.fillStyle = isSelected ? '#f8cf7a' : '#d8831f';
      ctx.beginPath();
      ctx.arc(px + padX + 3, sy, 3.2, 0, Math.PI * 2);
      ctx.fill();
      tx += 5.5;
    }

    ctx.fillStyle = isSelected
      ? '#faf6ee'
      : state.night
        ? '#f3eee6'
        : '#1e231e';
    ctx.textAlign = 'center';
    ctx.textBaseline = 'middle';
    ctx.fillText(label, tx, sy + 0.5);
    ctx.restore();
  }

  function renderFrame(now) {
    if (!ctx) return;
    const w = state.stageW;
    const h = state.stageH;
    ctx.clearRect(0, 0, w, h);

    // Smooth camera spring
    const ease = prefersReducedMotion ? 1 : 0.12;
    state.cam.x += (state.cam.tx - state.cam.x) * ease;
    state.cam.y += (state.cam.ty - state.cam.y) * ease;
    state.cam.zoom += (state.cam.tzoom - state.cam.zoom) * ease;

    // Calm mist sky vignette
    const grad = ctx.createRadialGradient(w * 0.5, h * 0.42, 40, w * 0.5, h * 0.5, Math.max(w, h) * 0.72);
    if (state.night) {
      grad.addColorStop(0, 'rgba(30, 50, 62, 0.45)');
      grad.addColorStop(0.65, 'rgba(16, 26, 34, 0.25)');
      grad.addColorStop(1, 'rgba(8, 14, 20, 0.55)');
    } else {
      grad.addColorStop(0, 'rgba(247, 249, 242, 0.52)');
      grad.addColorStop(0.65, 'rgba(218, 228, 218, 0.14)');
      grad.addColorStop(1, 'rgba(178, 194, 182, 0.30)');
    }
    ctx.fillStyle = grad;
    ctx.fillRect(0, 0, w, h);

    const activeRepos = activeRepoSet();
    const cy = visibleStageCenterY();

    ctx.save();
    ctx.translate(w * 0.5, cy);
    ctx.scale(state.cam.zoom, state.cam.zoom);
    ctx.translate(-state.cam.x, -state.cam.y);

    // Subtle island elevation shadow
    const sh = ctx.createRadialGradient(0, 70, 240, 0, 70, 1080);
    sh.addColorStop(0, state.night ? 'rgba(0, 0, 0, 0.40)' : 'rgba(38, 56, 44, 0.17)');
    sh.addColorStop(0.75, state.night ? 'rgba(0, 0, 0, 0.16)' : 'rgba(38, 56, 44, 0.07)');
    sh.addColorStop(1, 'rgba(0, 0, 0, 0)');
    ctx.fillStyle = sh;
    ctx.beginPath();
    ctx.ellipse(0, 80, 1080, 560, 0, 0, Math.PI * 2);
    ctx.fill();

    // 1. Smooth Kyoto island tiles
    for (const tile of terrainTiles) {
      const img = images[tile.type];
      const meta = TERRAIN_META[tile.type];
      if (!img) continue;
      ctx.drawImage(img, tile.wx - meta.ax - 1, tile.wy - meta.ay - 0.5, meta.w + 2, meta.h + 1);
    }

    // 2. Calm koi fish in the turquoise stream
    drawKoiStreamLife(now);

    // 3. Curved stepping-stone paths (animated gold glow ONLY when focused or active work)
    state.buildings.forEach((b) => {
      if (b.isSteward) return;
      const isFocused = state.focusedRepo.toLowerCase() === b.repoId.toLowerCase();
      const isActive = activeRepos.has(b.repoId.toLowerCase());
      drawSteppingStonePath(b.id, now, isFocused || isActive);
    });

    // 4. Depth-sorted groves + flagship Kyoto pavilions (ZERO hopping people/drones)
    const renderables = [
      ...groves.map((g) => ({ kind: 'grove', depth: g.depth, data: g })),
      ...state.buildings.map((b) => ({ kind: 'building', depth: b.depth, data: b })),
    ];
    renderables.sort((a, b) => a.depth - b.depth);

    for (const item of renderables) {
      if (item.kind === 'grove') {
        const g = item.data;
        const img = images[g.type];
        const meta = TERRAIN_META[g.type];
        if (!img) continue;
        ctx.drawImage(img, g.wx - meta.ax * g.s, g.wy - meta.ay * g.s, meta.w * g.s, meta.h * g.s);
        continue;
      }

      const b = item.data;
      const img = images[b.sprite];
      const meta = SPRITE_META[b.sprite];
      if (!img) continue;

      const isSelected = !b.isSteward && state.focusedRepo.toLowerCase() === b.repoId.toLowerCase();
      const isHovered = state.hoveredId === b.id;
      const isActive = !b.isSteward && activeRepos.has(b.repoId.toLowerCase());

      if (isSelected || isHovered || isActive || (b.isSteward && state.listening)) {
        ctx.save();
        const r = isSelected ? 190 : 165;
        const halo = ctx.createRadialGradient(b.wx, b.wy - 8, 36, b.wx, b.wy - 8, r);
        if (isSelected || isHovered) {
          halo.addColorStop(0, 'rgba(248, 198, 96, 0.48)');
          halo.addColorStop(0.65, 'rgba(216, 124, 42, 0.16)');
          halo.addColorStop(1, 'rgba(216, 124, 42, 0)');
        } else {
          halo.addColorStop(0, 'rgba(244, 196, 98, 0.24)');
          halo.addColorStop(1, 'rgba(244, 196, 98, 0)');
        }
        ctx.fillStyle = halo;
        ctx.beginPath();
        ctx.ellipse(b.wx, b.wy - 6, r, r * 0.52, 0, 0, Math.PI * 2);
        ctx.fill();
        ctx.restore();
      }

      const lift = isSelected ? -6 : isHovered ? -4 : 0;
      const dw = meta.w * b.scale;
      const dh = meta.h * b.scale;
      ctx.drawImage(img, b.wx - dw * meta.ax, b.wy - dh * meta.ay + lift, dw, dh);
    }

    // Subtle night moonlight tint on world layer only (lanterns & nameplates shine brightly above)
    if (state.night) {
      ctx.fillStyle = 'rgba(10, 22, 36, 0.34)';
      ctx.fillRect(-1800, -1400, 3600, 2800);
    }

    ctx.restore();

    // 5. Screen-space crisp grounded nameplates (guaranteed zero overlap & mobile legibility)
    for (const b of state.buildings) {
      const compact = isMobileViewport() || state.stageW < 460;
      const pt = worldToScreen(b.wx, b.wy + (compact ? 30 : 38));
      const isSelected = !b.isSteward && state.focusedRepo.toLowerCase() === b.repoId.toLowerCase();
      const isHovered = state.hoveredId === b.id;
      const isLit = !b.isSteward && (isSelected || activeRepos.has(b.repoId.toLowerCase()));
      drawNameplateScreen(pt.x, pt.y, b, isSelected, isHovered, isLit);
    }

    // 6. Screen-space hovering amber paper lanterns ONLY above buildings with waiting triage
    for (const b of state.buildings) {
      if (b.isSteward) continue;
      const key = b.repoId.toLowerCase();
      const dissolve = state.dissolveMap[key] || 0;
      if (b.pending > 0 || dissolve > 0) {
        const meta = SPRITE_META[b.sprite];
        const roofTopWorldY = b.wy - meta.h * b.scale * meta.ay + (b.lanternOffsetY || -18);
        const pt = worldToScreen(b.wx, roofTopWorldY);
        if (dissolve > 0) {
          const nextD = Math.min(1, dissolve + 0.045);
          state.dissolveMap[key] = nextD >= 1 ? 0 : nextD;
          drawPaperLanternScreen(pt.x, pt.y - 18 - nextD * 26, 1, 1 - nextD, now, false);
        } else {
          const isHl =
            state.focusedRepo.toLowerCase() === key || state.hoveredId === b.id;
          drawPaperLanternScreen(pt.x, pt.y - 18, b.pending, 1, now, isHl);
        }
      }
    }

    positionHotspots();
    requestAnimationFrame(renderFrame);
  }

  /* =========================================================================
     API & LIVE DATA WIRING
     ========================================================================= */
  async function apiJson(path, opts) {
    const res = await auth.fetch(path, opts);
    if (res.status === 401) {
      showAuthBanner();
      throw Object.assign(new Error('Unauthorized'), { status: 401 });
    }
    if (!res.ok) {
      let detail = `HTTP ${res.status}`;
      try {
        const j = await res.json();
        detail = (j && j.error && (j.error.message || j.error)) || detail;
      } catch (_) {}
      throw Object.assign(new Error(String(detail)), { status: res.status });
    }
    return res.json();
  }

  function showAuthBanner() {
    const dot = $('status-dot');
    if (dot) {
      dot.className = 'status-dot is-auth';
      dot.title = 'Token required';
    }
    const banner = $('auth-banner');
    if (banner) banner.hidden = false;
  }

  async function refreshAll() {
    try {
      const [v1, streamRes, swarmRes] = await Promise.all([
        apiJson('/api/v1/state', { cache: 'no-store' }),
        apiJson('/api/v1/stream?limit=60&sse=0', { cache: 'no-store' }),
        apiJson('/api/v1/swarm?room=%23swarm', { cache: 'no-store' }),
      ]);
      state.v1 = v1;
      state.items = Array.isArray(streamRes.items) ? streamRes.items : [];
      state.swarm = swarmRes;
      rebuildBuildings();
      if (!IS_EMBED) {
        renderDeskHeader();
        renderTriageRibbon();
        renderStream();
        updateComposerPlaceholder();
      }
    } catch (_) {
      if (state.buildings.length <= 1) {
        rebuildBuildings();
        if (!IS_EMBED) {
          renderDeskHeader();
          renderTriageRibbon();
          renderStream();
        }
      }
    }
  }

  function connectWs() {
    if (state.ws && state.ws.readyState <= 1) return;
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const url = `${proto}//${location.host}/ws/v1/events`;
    try {
      const ws = new WebSocket(url, auth.wsProtocols());
      state.ws = ws;
      ws.onopen = () => {
        state.wsRetryMs = 2000;
      };
      ws.onmessage = (ev) => {
        try {
          const msg = JSON.parse(ev.data || '{}');
          if (['stream_item', 'triage_update', 'swarm_update', 'state_delta'].includes(msg.type)) {
            void refreshAll();
          }
        } catch (_) {}
      };
      ws.onclose = () => {
        state.ws = null;
        setTimeout(connectWs, Math.min(state.wsRetryMs, 15000));
        state.wsRetryMs = Math.min(state.wsRetryMs * 1.5, 15000);
      };
      ws.onerror = () => {};
    } catch (_) {}
  }

  /* =========================================================================
     STEWARD DESK RENDERING (HEADER, TRIAGE RIBBON, UNDO, STREAM)
     ========================================================================= */
  function renderDeskHeader() {
    const dot = $('status-dot');
    const modeEl = $('desk-mode-label');
    const isSandbox = Boolean(state.v1 && (state.v1.dry_run || state.v1.mode === 'sandbox'));

    if (dot && state.v1) {
      dot.className = `status-dot ${isSandbox ? 'is-sandbox' : 'is-live'}`;
      dot.title = isSandbox ? 'Sandbox' : 'Live';
    }
    if (modeEl) {
      modeEl.textContent = !state.v1 ? 'Offline' : isSandbox ? 'Sandbox' : 'Live';
    }

    const sep = $('scope-sep');
    const pill = $('scope-pill');
    const repoNameEl = $('scope-repo-name');
    const strip = $('scope-strip');
    const stripText = $('scope-strip-text');

    if (state.focusedRepo) {
      if (sep) sep.hidden = false;
      if (pill) pill.hidden = false;
      if (repoNameEl) repoNameEl.textContent = state.focusedRepo;
      const b = state.buildings.find(
        (x) => !x.isSteward && x.repoId.toLowerCase() === state.focusedRepo.toLowerCase()
      );
      if (strip && stripText) {
        strip.hidden = false;
        const meta = b ? ` · ${b.branch || 'main'}${b.dirty ? ' · modified' : ''}` : '';
        stripText.innerHTML = `Focused on <strong>${esc(state.focusedRepo)}</strong>${esc(meta)}`;
      }
    } else {
      if (sep) sep.hidden = true;
      if (pill) pill.hidden = true;
      if (strip) strip.hidden = true;
    }
  }

  function renderTriageRibbon() {
    const ribbon = $('triage-ribbon');
    if (!ribbon) return;
    const waiting = waitingItemsFor(state.focusedRepo);
    if (!waiting.length) {
      ribbon.hidden = true;
      return;
    }
    const top = waiting[0];
    ribbon.hidden = false;
    $('triage-count').textContent = `1 OF ${waiting.length}`;
    const repoLabel = cleanProjectName(top.repo) || 'Workshop';
    $('triage-summary').innerHTML = `<strong>${esc(repoLabel)}:</strong> ${esc(top.title || top.body || 'Waiting for approval')}`;
    const detail = $('triage-detail');
    if (detail) {
      detail.textContent = top.body || top.spoken_brief || '';
      detail.hidden = !state.triageExpanded;
    }
    const toggle = $('triage-toggle-btn');
    if (toggle) toggle.setAttribute('aria-expanded', String(state.triageExpanded));
  }

  function showUndo(message, itemId, repoId) {
    state.lastUndo = { itemId, repoId };
    $('undo-text').textContent = message;
    $('undo-bar').hidden = false;
    if (state.undoTimer) clearTimeout(state.undoTimer);
    state.undoTimer = setTimeout(() => {
      $('undo-bar').hidden = true;
      state.lastUndo = null;
    }, 6500);
  }

  async function resolveTopTriage(action) {
    const waiting = waitingItemsFor(state.focusedRepo);
    if (!waiting.length) return;
    const item = waiting[0];
    const repoKey = String(item.repo || '').toLowerCase();
    try {
      await apiJson('/api/v1/triage', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ item_id: item.id, action }),
      });
      state.dissolveMap[repoKey] = 0.01;
      if (action === 'approve') {
        state.pulsePaths[item.repo] = performance.now() + 2800;
      }
      showUndo(
        action === 'approve'
          ? `Approved: ${item.title || item.repo}`
          : `Saved for later: ${item.title || item.repo}`,
        item.id,
        item.repo
      );
      await refreshAll();
    } catch (err) {
      showError(err && err.message ? err.message : 'Could not update approval.');
    }
  }

  function renderStream() {
    const inner = $('stream-inner');
    if (!inner) return;

    const visible = state.items
      .filter((it) => {
        if (it.status === 'archived') return false;
        if (state.focusedRepo && String(it.repo || '').toLowerCase() !== state.focusedRepo.toLowerCase()) {
          return false;
        }
        return true;
      })
      .slice()
      .reverse();

    let html = '';
    if (!visible.length) {
      const pavilions = state.buildings.filter((b) => !b.isSteward);
      const intro = state.focusedRepo
        ? `Everything is quiet in ${state.focusedRepo}. Speak or write below and I will handle it directly.`
        : 'The workshop is quiet and ready. Select any pavilion in the Kyoto garden to focus our thread, or speak below and I will route the work.';
      html += `<article class="turn turn-steward">
        <div class="turn-meta"><span class="speaker-name">Steward</span>${state.focusedRepo ? `<span class="repo-tag">${esc(state.focusedRepo)}</span>` : ''}</div>
        <p class="turn-body">${esc(intro)}</p>
        ${
          !state.focusedRepo && pavilions.length
            ? `<div class="pavilion-links">${pavilions
                .map(
                  (p) => `<div class="pavilion-link-row"><button type="button" class="pavilion-link-btn" data-focus-repo="${esc(p.repoId)}">${esc(p.name)}</button>${esc(p.branch || 'main')}${p.dirty ? ' · modified' : ' · clean'}</div>`
                )
                .join('')}</div>`
            : ''
        }
      </article>`;
    } else {
      html += visible
        .map((it) => {
          const isUser = it.author === 'operator' || it.author === 'you';
          const repoTag = cleanProjectName(it.repo);
          if (isUser) {
            return `<article class="turn turn-user">
              <div class="user-bubble">${esc(it.body || it.title || '')}</div>
              <div class="turn-meta">You${repoTag ? ` · ${esc(repoTag)}` : ''}</div>
            </article>`;
          }
          const isSpeakingThis = state.speaking && state.speakingItemId === it.id;
          const bodyText = it.title && it.title !== it.body ? `${it.title}\n${it.body || ''}` : (it.body || it.title || '');
          return `<article class="turn turn-steward" data-item-id="${esc(it.id)}">
            <div class="turn-meta">
              <span class="speaker-name">${esc(it.author === 'sprig' ? 'Steward' : (it.author || 'Steward'))}</span>
              ${repoTag ? `<button type="button" class="repo-tag" data-focus-repo="${esc(repoTag)}">${esc(repoTag)}</button>` : ''}
            </div>
            <p class="turn-body">${esc(bodyText)}</p>
            <div class="turn-actions">
              <button type="button" class="turn-link-btn" data-speak-id="${esc(it.id)}">${isSpeakingThis ? 'Stop' : 'Listen'}</button>
            </div>
          </article>`;
        })
        .join('');
    }

    if (state.sending) {
      html += `<article class="turn turn-user">
        <div class="user-bubble">${esc(state.sendingPrompt || 'Sending…')}</div>
        <div class="turn-meta">Sending…</div>
      </article>
      <div class="turn-pending">Steward is thinking…</div>`;
    }

    inner.innerHTML = html;
    const scroller = $('stream-scroll');
    if (scroller) {
      requestAnimationFrame(() => {
        scroller.scrollTop = visible.length > 0 || state.sending ? scroller.scrollHeight : 0;
      });
    }
  }

  function updateComposerPlaceholder() {
    const input = $('composer-input');
    const note = $('composer-scope-note');
    if (input) {
      input.placeholder = state.focusedRepo
        ? `Ask Steward about ${state.focusedRepo}…`
        : 'Talk to Steward…';
    }
    if (note) {
      note.textContent = state.focusedRepo
        ? `Focused on ${state.focusedRepo}`
        : 'Steward routes work across the workshop';
    }
  }

  function showError(msg) {
    state.errorMsg = String(msg || '');
    const box = $('composer-error');
    const txt = $('composer-error-text');
    if (box && txt) {
      txt.textContent = state.errorMsg;
      box.hidden = !state.errorMsg;
    }
  }

  function renderAttachments() {
    const strip = $('attachments-strip');
    if (!strip) return;
    if (!state.attachments.length) {
      strip.hidden = true;
      strip.innerHTML = '';
      return;
    }
    strip.hidden = false;
    strip.innerHTML = state.attachments
      .map(
        (a, i) => `<span class="att-chip">${esc(a.filename)} <button type="button" data-rm-att="${i}" aria-label="Remove attachment">&times;</button></span>`
      )
      .join('');
  }

  /* =========================================================================
     VOICE #6 STREAMING PLAYBACK + <15ms BARGE-IN + LIVE VOICE CAPTIONS
     ========================================================================= */
  let ttsAbort = null;
  let ttsAudioCtx = null;
  let ttsSources = [];
  let mediaRecorder = null;
  let mediaStream = null;
  let recordedChunks = [];
  let partialInFlight = false;
  let partialCancelled = false;
  let webSpeechRec = null;

  function decodeBase64ToArrayBuffer(b64) {
    const bin = atob(b64);
    const bytes = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
    return bytes.buffer;
  }

  function stopSpeech() {
    if (ttsAbort) {
      try { ttsAbort.abort(); } catch (_) {}
      ttsAbort = null;
    }
    for (const src of ttsSources) {
      try { src.stop(); } catch (_) {}
    }
    ttsSources = [];
    if ('speechSynthesis' in window) window.speechSynthesis.cancel();
    state.speaking = false;
    state.speakingItemId = null;
    const stopBtn = $('stop-speech-btn');
    if (stopBtn) stopBtn.hidden = true;
    if (!IS_EMBED) renderStream();
  }

  function fallbackBrowserSpeak(clean, itemId) {
    if (!clean || !('speechSynthesis' in window)) {
      stopSpeech();
      return;
    }
    window.speechSynthesis.cancel();
    const utt = new SpeechSynthesisUtterance(clean);
    state.speaking = true;
    state.speakingItemId = itemId || null;
    const stopBtn = $('stop-speech-btn');
    if (stopBtn) stopBtn.hidden = false;
    utt.onend = utt.onerror = () => stopSpeech();
    window.speechSynthesis.speak(utt);
  }

  async function speakText(text, itemId) {
    const clean = String(text || '').trim();
    if (!clean) return;
    stopSpeech();

    state.speaking = true;
    state.speakingItemId = itemId || null;
    const stopBtn = $('stop-speech-btn');
    if (stopBtn) stopBtn.hidden = false;
    if (!IS_EMBED) renderStream();

    const ac = new AbortController();
    ttsAbort = ac;
    const myAbort = ac;

    try {
      const AudioCtx = window.AudioContext || window.webkitAudioContext;
      if (!AudioCtx || !window.ReadableStream) {
        fallbackBrowserSpeak(clean, itemId);
        return;
      }
      if (!ttsAudioCtx) ttsAudioCtx = new AudioCtx();
      if (ttsAudioCtx.state === 'suspended') await ttsAudioCtx.resume();

      const resp = await auth.fetch('/api/voice/tts/stream', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', Accept: 'application/x-ndjson' },
        body: JSON.stringify({ text: clean, format: 'wav' }),
        signal: ac.signal,
      });
      if (!resp.ok || !resp.body) {
        fallbackBrowserSpeak(clean, itemId);
        return;
      }

      const reader = resp.body.getReader();
      const decoder = new TextDecoder();
      let buf = '';
      let nextPlayAt = ttsAudioCtx.currentTime + 0.025;
      let playedAny = false;
      let pendingNodes = 0;
      let streamDone = false;

      const checkDone = () => {
        if (streamDone && pendingNodes <= 0 && ttsAbort === myAbort) {
          stopSpeech();
        }
      };

      const scheduleChunk = async (ev) => {
        if (myAbort.signal.aborted || !ev || !ev.audio_b64) return;
        const arrBuf = decodeBase64ToArrayBuffer(ev.audio_b64);
        const audioBuf = await ttsAudioCtx.decodeAudioData(arrBuf);
        if (myAbort.signal.aborted) return;
        const src = ttsAudioCtx.createBufferSource();
        src.buffer = audioBuf;
        src.connect(ttsAudioCtx.destination);
        const startAt = Math.max(ttsAudioCtx.currentTime + 0.015, nextPlayAt);
        nextPlayAt = startAt + audioBuf.duration;
        playedAny = true;
        pendingNodes++;
        ttsSources.push(src);
        src.onended = () => {
          pendingNodes = Math.max(0, pendingNodes - 1);
          ttsSources = ttsSources.filter((s) => s !== src);
          checkDone();
        };
        src.start(startAt);
      };

      while (true) {
        const { done, value } = await reader.read();
        if (done || myAbort.signal.aborted) break;
        buf += decoder.decode(value, { stream: true });
        let nl;
        while ((nl = buf.indexOf('\n')) >= 0) {
          const line = buf.slice(0, nl).trim();
          buf = buf.slice(nl + 1);
          if (!line) continue;
          try {
            const ev = JSON.parse(line);
            if (ev.type === 'chunk') await scheduleChunk(ev);
          } catch (_) {}
        }
      }
      streamDone = true;
      if (!playedAny && !myAbort.signal.aborted) {
        fallbackBrowserSpeak(clean, itemId);
      } else {
        checkDone();
      }
    } catch (_) {
      if (!myAbort.signal.aborted) fallbackBrowserSpeak(clean, itemId);
    }
  }

  function renderVoiceCaptionBar() {
    const bar = $('voice-caption-bar');
    const status = $('voice-status-label');
    const liveText = $('voice-live-text');
    const box = $('composer-form');
    const btn = $('voice-btn');
    const btnLabel = $('voice-btn-label');
    const waves = $('voice-waves');

    const active = state.listening || state.polishing;
    if (bar) bar.hidden = !active;
    if (box) box.classList.toggle('is-listening', active);
    if (btn) btn.setAttribute('aria-pressed', String(state.listening));
    if (btnLabel) btnLabel.textContent = state.listening ? 'Done' : 'Speak';
    if (waves) waves.hidden = !state.listening;
    if (status) {
      status.textContent = state.polishing ? 'Polishing…' : 'Listening…';
    }
    if (liveText) {
      const text = state.liveCaption.trim();
      liveText.innerHTML =
        (text ? esc(text) : 'Speak naturally, words appear live here') +
        (state.listening ? '<span class="voice-caret" aria-hidden="true"></span>' : '');
    }
  }

  function stopMediaTracks() {
    if (mediaStream) {
      try { mediaStream.getTracks().forEach((t) => t.stop()); } catch (_) {}
      mediaStream = null;
    }
    mediaRecorder = null;
  }

  function cancelVoiceCapture() {
    partialCancelled = true;
    state.listening = false;
    state.polishing = false;
    state.liveCaption = '';
    if (mediaRecorder && mediaRecorder.state === 'recording') {
      try { mediaRecorder.stop(); } catch (_) {}
    }
    if (webSpeechRec) {
      try { webSpeechRec.abort(); } catch (_) {}
      webSpeechRec = null;
    }
    stopMediaTracks();
    recordedChunks = [];
    renderVoiceCaptionBar();
  }

  async function sendPartialSnapshot(mimeType) {
    if (partialInFlight || partialCancelled || !state.listening || !recordedChunks.length) return;
    partialInFlight = true;
    try {
      const blob = new Blob(recordedChunks, { type: mimeType || 'audio/webm' });
      if (blob.size < 1200) return;
      const resp = await auth.fetch('/api/voice/partial', {
        method: 'POST',
        headers: { 'Content-Type': blob.type || 'audio/webm' },
        body: blob,
      });
      if (!resp.ok || partialCancelled || !state.listening) return;
      const data = await resp.json();
      const partial = String((data && (data.text || data.raw_transcript || data.cleaned_transcript)) || '').trim();
      if (partial && state.listening) {
        state.liveCaption = partial;
        renderVoiceCaptionBar();
      }
    } catch (_) {
    } finally {
      partialInFlight = false;
    }
  }

  async function toggleVoiceCapture() {
    // Instant <15ms barge-in
    if (state.speaking) stopSpeech();

    if (state.listening) {
      if (mediaRecorder && mediaRecorder.state === 'recording') {
        try { mediaRecorder.stop(); } catch (_) {}
      } else if (webSpeechRec) {
        try { webSpeechRec.stop(); } catch (_) {}
      }
      return;
    }

    showError('');
    partialCancelled = false;
    state.liveCaption = '';

    if (navigator.mediaDevices && navigator.mediaDevices.getUserMedia && typeof MediaRecorder !== 'undefined') {
      try {
        const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
        mediaStream = stream;
        const mime = MediaRecorder.isTypeSupported('audio/webm;codecs=opus')
          ? 'audio/webm;codecs=opus'
          : MediaRecorder.isTypeSupported('audio/webm')
            ? 'audio/webm'
            : '';
        const rec = mime ? new MediaRecorder(stream, { mimeType: mime }) : new MediaRecorder(stream);
        recordedChunks = [];
        mediaRecorder = rec;
        state.listening = true;
        state.polishing = false;
        renderVoiceCaptionBar();

        rec.ondataavailable = (ev) => {
          if (ev.data && ev.data.size > 0) {
            recordedChunks.push(ev.data);
            void sendPartialSnapshot(rec.mimeType || mime || 'audio/webm');
          }
        };

        rec.onstop = async () => {
          stopMediaTracks();
          if (partialCancelled) {
            state.listening = false;
            state.polishing = false;
            renderVoiceCaptionBar();
            return;
          }
          const chunksCopy = recordedChunks.slice();
          recordedChunks = [];
          if (!chunksCopy.length) {
            state.listening = false;
            state.polishing = false;
            renderVoiceCaptionBar();
            return;
          }

          state.listening = false;
          state.polishing = true;
          renderVoiceCaptionBar();

          try {
            const blob = new Blob(chunksCopy, { type: rec.mimeType || mime || 'audio/webm' });
            const resp = await auth.fetch('/api/voice/transcribe', {
              method: 'POST',
              headers: { 'Content-Type': blob.type || 'audio/webm' },
              body: blob,
            });
            const data = await resp.json();
            const transcript = String(
              (data && (data.cleaned_transcript || data.text || data.raw_transcript)) || state.liveCaption || ''
            ).trim();
            if (transcript) {
              const inp = $('composer-input');
              if (inp) {
                inp.value = transcript;
                autoSizeInput();
                inp.focus();
              }
            }
          } catch (_) {
            if (state.liveCaption.trim()) {
              const inp = $('composer-input');
              if (inp) {
                inp.value = state.liveCaption.trim();
                autoSizeInput();
              }
            }
          } finally {
            state.polishing = false;
            state.liveCaption = '';
            renderVoiceCaptionBar();
          }
        };

        // Slice every 1000ms for real live-streaming partial captions
        rec.start(1000);
        return;
      } catch (_) {
        stopMediaTracks();
      }
    }

    const SR = window.SpeechRecognition || window.webkitSpeechRecognition;
    if (SR) {
      const rec = new SR();
      webSpeechRec = rec;
      rec.lang = 'en-US';
      rec.interimResults = true;
      state.listening = true;
      renderVoiceCaptionBar();
      rec.onresult = (ev) => {
        let interim = '';
        for (let i = 0; i < ev.results.length; i++) {
          interim += ev.results[i][0].transcript;
        }
        state.liveCaption = interim.trim();
        renderVoiceCaptionBar();
      };
      rec.onend = () => {
        const finalText = state.liveCaption.trim();
        state.listening = false;
        state.liveCaption = '';
        webSpeechRec = null;
        renderVoiceCaptionBar();
        if (finalText && !partialCancelled) {
          const inp = $('composer-input');
          if (inp) {
            inp.value = finalText;
            autoSizeInput();
            inp.focus();
          }
        }
      };
      rec.onerror = () => cancelVoiceCapture();
      rec.start();
      return;
    }

    showError('Microphone unavailable in this browser. Type below or open over localhost / HTTPS.');
  }

  async function sendChat(rawText) {
    const text = String(rawText || '').trim();
    if (!text && !state.attachments.length) return;
    if (state.sending) return;

    showError('');
    state.sending = true;
    state.sendingPrompt = text || 'Inspect attached image.';
    const sendBtn = $('send-btn');
    if (sendBtn) sendBtn.disabled = true;
    renderStream();

    const ac = new AbortController();
    const timeoutId = setTimeout(() => ac.abort(), 120000); // 120s chat timeout

    try {
      const repo = state.focusedRepo || (state.buildings[1] && state.buildings[1].repoId) || 'openDaisugi';
      const attachmentIds = [];
      for (const att of state.attachments) {
        const up = await apiJson('/api/v1/multimodal', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            mime_type: att.mimeType,
            data_b64: att.dataB64,
            filename: att.filename,
            room: '#main',
            repo,
            dispatch: false,
          }),
          signal: ac.signal,
        });
        if (up && up.attachment && up.attachment.id) attachmentIds.push(up.attachment.id);
      }

      const res = await apiJson('/api/v1/chat', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          prompt: state.sendingPrompt,
          room: '#main',
          repo,
          wire: 'gemini',
          thinking_level: 'high',
          attachment_ids: attachmentIds,
          talk_back: state.talkBack,
        }),
        signal: ac.signal,
      });

      state.attachments = [];
      renderAttachments();
      await refreshAll();
      if (state.talkBack && res && (res.spoken_brief || res.answer)) {
        void speakText(res.spoken_brief || res.answer, res.item && res.item.id);
      }
    } catch (err) {
      showError(
        err && err.name === 'AbortError'
          ? 'Request timed out after 120 seconds.'
          : (err && err.message) || 'Could not reach Canopy daemon.'
      );
    } finally {
      clearTimeout(timeoutId);
      state.sending = false;
      state.sendingPrompt = '';
      if (sendBtn) sendBtn.disabled = false;
      renderStream();
    }
  }

  function addFileAttachment(file) {
    if (!file) return;
    const reader = new FileReader();
    reader.onload = () => {
      const url = String(reader.result || '');
      const idx = url.indexOf(',');
      if (idx < 0) return;
      state.attachments.push({
        filename: file.name || 'clipboard.png',
        mimeType: file.type || 'image/png',
        dataB64: url.slice(idx + 1),
      });
      renderAttachments();
    };
    reader.readAsDataURL(file);
  }

  function autoSizeInput() {
    const inp = $('composer-input');
    if (!inp) return;
    inp.style.height = 'auto';
    inp.style.height = `${Math.min(110, inp.scrollHeight)}px`;
  }

  /* =========================================================================
     MOBILE 3-DETENT DRAGGABLE SHEET (PEEK / HALF / FULL)
     ========================================================================= */
  function setDetent(next) {
    if (!['peek', 'half', 'full'].includes(next)) return;
    state.detent = next;
    const shell = $('canopy-shell');
    if (shell) shell.setAttribute('data-detent', next);
    const btn = $('sheet-detent-btn');
    if (btn) {
      btn.setAttribute('aria-label', next === 'full' ? 'Lower sheet' : 'Expand sheet');
    }
    setTimeout(() => {
      state.homeCam = computeHomeCamera();
      if (!state.userPanned && !state.focusedRepo) {
        state.cam.tx = state.homeCam.x;
        state.cam.ty = state.homeCam.y;
        state.cam.tzoom = state.homeCam.zoom;
      }
    }, 60);
  }

  function wireSheetDrag() {
    const zone = $('sheet-drag-zone');
    if (!zone) return;
    let dragging = false;
    let startY = 0;

    zone.addEventListener('pointerdown', (ev) => {
      dragging = true;
      startY = ev.clientY;
      zone.setPointerCapture(ev.pointerId);
    });
    zone.addEventListener('pointerup', (ev) => {
      if (!dragging) return;
      dragging = false;
      const dy = ev.clientY - startY;
      if (Math.abs(dy) < 18) {
        setDetent(state.detent === 'half' ? 'full' : state.detent === 'full' ? 'peek' : 'half');
      } else if (dy < 0) {
        setDetent(state.detent === 'peek' ? 'half' : 'full');
      } else {
        setDetent(state.detent === 'full' ? 'half' : 'peek');
      }
    });
  }

  /* =========================================================================
     CANVAS POINTER INTERACTION (PAN, ZOOM, CLICK BUILDING OR SKY)
     ========================================================================= */
  function hitTestBuilding(clientX, clientY) {
    if (!canvas) return null;
    const rect = canvas.getBoundingClientRect();
    const w = screenToWorld(clientX - rect.left, clientY - rect.top);
    const sorted = state.buildings.slice().sort((a, b) => b.depth - a.depth);
    for (const b of sorted) {
      const meta = SPRITE_META[b.sprite];
      const dw = meta.w * b.scale;
      const dh = meta.h * b.scale;
      const left = b.wx - dw * meta.ax;
      const top = b.wy - dh * meta.ay - (b.pending > 0 ? 55 : 0);
      const right = left + dw;
      const bottom = b.wy + dh * (1 - meta.ay) + 52;
      if (w.x >= left + dw * 0.08 && w.x <= right - dw * 0.08 && w.y >= top && w.y <= bottom) {
        return b;
      }
    }
    return null;
  }

  function wireCanvasEvents() {
    if (!canvas) return;
    let down = false;
    let startX = 0;
    let startY = 0;
    let camStartX = 0;
    let camStartY = 0;

    canvas.addEventListener('pointerdown', (e) => {
      down = true;
      state.dragMoved = false;
      startX = e.clientX;
      startY = e.clientY;
      camStartX = state.cam.tx;
      camStartY = state.cam.ty;
      canvas.setPointerCapture(e.pointerId);
    });

    canvas.addEventListener('pointermove', (e) => {
      if (down) {
        const dx = e.clientX - startX;
        const dy = e.clientY - startY;
        if (Math.hypot(dx, dy) > 6) {
          state.dragMoved = true;
          canvas.classList.add('is-dragging');
          state.userPanned = true;
          state.cam.tx = Math.max(-520, Math.min(520, camStartX - dx / state.cam.zoom));
          state.cam.ty = Math.max(-420, Math.min(420, camStartY - dy / state.cam.zoom));
          updateRecenterButton();
        }
        return;
      }
      const hit = hitTestBuilding(e.clientX, e.clientY);
      state.hoveredId = hit ? hit.id : null;
      canvas.classList.toggle('is-hovering', Boolean(hit));
    });

    canvas.addEventListener('pointerup', (e) => {
      const wasDrag = state.dragMoved;
      down = false;
      canvas.classList.remove('is-dragging');
      if (!wasDrag) {
        const hit = hitTestBuilding(e.clientX, e.clientY);
        if (hit) {
          onSelectBuilding(hit);
        } else if (state.focusedRepo) {
          // Clicking sky returns cleanly to Workshop (All)
          setFocusedRepo('');
        }
      }
      setTimeout(() => { state.dragMoved = false; }, 0);
    });

    canvas.addEventListener(
      'wheel',
      (e) => {
        e.preventDefault();
        const factor = e.deltaY > 0 ? 0.93 : 1.07;
        state.cam.tzoom = Math.max(0.24, Math.min(0.95, state.cam.tzoom * factor));
        state.userPanned = true;
        updateRecenterButton();
      },
      { passive: false }
    );
  }

  function wireUiEvents() {
    $('theme-toggle-btn')?.addEventListener('click', () => {
      state.night = !state.night;
      document.body.classList.toggle('is-night', state.night);
      const btn = $('theme-toggle-btn');
      if (btn) {
        btn.setAttribute('aria-pressed', String(state.night));
        btn.setAttribute('aria-label', state.night ? 'Switch to day lighting' : 'Switch to night lighting');
      }
    });

    $('brand-reset-btn')?.addEventListener('click', () => setFocusedRepo(''));
    $('recenter-btn')?.addEventListener('click', () => setFocusedRepo(''));
    $('scope-root-btn')?.addEventListener('click', () => setFocusedRepo(''));
    $('scope-clear-btn')?.addEventListener('click', () => setFocusedRepo(''));
    $('show-all-btn')?.addEventListener('click', () => setFocusedRepo(''));

    $('auth-dismiss-btn')?.addEventListener('click', () => {
      const b = $('auth-banner');
      if (b) b.hidden = true;
    });

    $('talkback-btn')?.addEventListener('click', () => {
      state.talkBack = !state.talkBack;
      const btn = $('talkback-btn');
      if (btn) btn.setAttribute('aria-pressed', String(state.talkBack));
    });

    $('stop-speech-btn')?.addEventListener('click', stopSpeech);

    $('sheet-detent-btn')?.addEventListener('click', () => {
      setDetent(state.detent === 'full' ? 'half' : 'full');
    });

    $('triage-toggle-btn')?.addEventListener('click', () => {
      state.triageExpanded = !state.triageExpanded;
      renderTriageRibbon();
    });
    $('triage-approve-btn')?.addEventListener('click', () => void resolveTopTriage('approve'));
    $('triage-later-btn')?.addEventListener('click', () => void resolveTopTriage('snooze'));

    $('undo-btn')?.addEventListener('click', async () => {
      if (!state.lastUndo) return;
      const { itemId } = state.lastUndo;
      $('undo-bar').hidden = true;
      state.lastUndo = null;
      try {
        await apiJson('/api/v1/triage', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ item_id: itemId, action: 'unread' }),
        });
        await refreshAll();
      } catch (_) {}
    });

    $('stream-inner')?.addEventListener('click', (ev) => {
      const focusEl = ev.target.closest('[data-focus-repo]');
      if (focusEl) {
        setFocusedRepo(focusEl.getAttribute('data-focus-repo') || '');
        return;
      }
      const speakEl = ev.target.closest('[data-speak-id]');
      if (speakEl) {
        const id = speakEl.getAttribute('data-speak-id');
        if (state.speaking && state.speakingItemId === id) {
          stopSpeech();
          return;
        }
        const item = state.items.find((x) => x.id === id);
        if (item) void speakText(item.spoken_brief || `${item.title || ''}. ${item.body || ''}`, id);
      }
    });

    $('composer-error-close')?.addEventListener('click', () => showError(''));
    $('voice-btn')?.addEventListener('click', () => void toggleVoiceCapture());
    $('voice-cancel-btn')?.addEventListener('click', cancelVoiceCapture);

    $('attach-btn')?.addEventListener('click', () => $('file-input')?.click());
    $('file-input')?.addEventListener('change', (ev) => {
      const file = ev.target.files && ev.target.files[0];
      if (file) addFileAttachment(file);
      ev.target.value = '';
    });

    $('attachments-strip')?.addEventListener('click', (ev) => {
      const rm = ev.target.closest('[data-rm-att]');
      if (!rm) return;
      state.attachments.splice(Number(rm.getAttribute('data-rm-att')), 1);
      renderAttachments();
    });

    const inp = $('composer-input');
    inp?.addEventListener('input', autoSizeInput);
    inp?.addEventListener('keydown', (ev) => {
      if (ev.key === 'Enter' && !ev.shiftKey) {
        ev.preventDefault();
        $('composer-form')?.requestSubmit();
      }
    });
    inp?.addEventListener('paste', (ev) => {
      const items = (ev.clipboardData && ev.clipboardData.items) || [];
      for (const item of items) {
        if (item.type && item.type.startsWith('image/')) {
          addFileAttachment(item.getAsFile());
        }
      }
    });

    $('composer-form')?.addEventListener('submit', (ev) => {
      ev.preventDefault();
      if (state.listening) {
        void toggleVoiceCapture();
        return;
      }
      const val = inp ? inp.value : '';
      if (inp) {
        inp.value = '';
        autoSizeInput();
      }
      void sendChat(val);
    });

    window.addEventListener('keydown', (ev) => {
      if (ev.key === 'Escape') {
        if (state.listening) cancelVoiceCapture();
        else if (state.focusedRepo) setFocusedRepo('');
      }
    });
  }

  function loadAsset(key, meta) {
    return new Promise((resolve) => {
      const img = new Image();
      img.decoding = 'async';
      img.onload = () => {
        images[key] = img;
        resolve();
      };
      img.onerror = () => {
        const fb = new Image();
        fb.onload = () => {
          images[key] = fb;
          resolve();
        };
        fb.onerror = () => resolve();
        fb.src = meta.fb;
      };
      img.src = meta.file;
    });
  }

  function boot() {
    buildKyotoIsland();
    rebuildBuildings();
    wireCanvasEvents();
    wireUiEvents();
    wireSheetDrag();

    window.addEventListener('resize', resizeCanvas);
    resizeCanvas();
    state.cam.x = state.homeCam.x;
    state.cam.y = state.homeCam.y;
    state.cam.zoom = state.homeCam.zoom;

    const loads = [
      ...Object.entries(SPRITE_META).map(([k, m]) => loadAsset(k, m)),
      ...Object.entries(TERRAIN_META).map(([k, m]) => loadAsset(k, m)),
    ];

    Promise.all(loads).then(() => {
      window.__CANOPY_READY = true;
      requestAnimationFrame(renderFrame);
    });

    void refreshAll();
    connectWs();
    setInterval(refreshAll, 30000);

    if ('serviceWorker' in navigator && !IS_EMBED) {
      navigator.serviceWorker.register('./sw.js').catch(() => {});
    }
  }

  // Expose minimal inspection surface for tests & visual QA
  window.canopyUnified = {
    getState: () => ({
      focusedRepo: state.focusedRepo,
      night: state.night,
      detent: state.detent,
      listening: state.listening,
      buildings: state.buildings.map((b) => b.name),
    }),
    focusRepo: (r) => setFocusedRepo(r),
    setDetent,
    previewVoiceCaption: (captionText) => {
      state.listening = true;
      state.polishing = false;
      state.liveCaption = String(captionText || '');
      renderVoiceCaptionBar();
    },
    clearVoicePreview: () => {
      state.listening = false;
      state.polishing = false;
      state.liveCaption = '';
      renderVoiceCaptionBar();
    },
  };

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', boot);
  } else {
    boot();
  }
})();
