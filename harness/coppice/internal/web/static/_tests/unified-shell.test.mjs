import test from 'node:test';
import assert from 'node:assert/strict';
import { createBus, escapeHtml, extractFragmentToken, formatAge, stateLabel } from '../core/bus.js';
import { VIEWS, isTypingTarget, resolveInitialView } from '../core/shell.js';
import { groupConversations } from '../views/workbench.js';
import { filterAndSortConversations } from '../views/fleet.js';
import { COYOTE_TIME_MS, formatRelativeTime, formatSyncBadge } from '../views/rooms.js';
import {
  CANOPY_RESIDENTS_FALLBACK,
  buildCanopyLayout,
  canopyStateFingerprint,
  isoToScreen,
  resolveInitialCanopyInspector,
  resolveInitialCanopySkin,
  resolveInitialVRComfort,
  resolveShowMotionGrid,
  routeCanopyHit,
  subscribeCanopyBus,
} from '../views/canopy.js';
import {
  DEFAULT_SAMPLE_INPUT,
  KyotoGardenRenderer,
  SKINS,
  composeKyotoWorld,
  findMotionPath,
  isMotionPositionWalkable,
  sampleGroundElevation,
} from '../core/kyoto_composer.js';

test('extractFragmentToken supports both #token= and #t= fragments', () => {
  assert.equal(extractFragmentToken('#token=abc123'), 'abc123');
  assert.equal(extractFragmentToken('#t=xyz789'), 'xyz789');
  assert.equal(extractFragmentToken('#workbench'), '');
  assert.equal(extractFragmentToken(''), '');
});

test('escapeHtml neutralizes HTML metacharacters', () => {
  assert.equal(escapeHtml(`<script>"&'</script>`), '&lt;script&gt;&quot;&amp;&#39;&lt;/script&gt;');
});

test('formatAge and stateLabel produce canonical coarse labels', () => {
  assert.equal(formatAge(12), 'now');
  assert.equal(formatAge(120), '2m');
  assert.equal(formatAge(420), '5m');
  assert.equal(formatAge(7200), '2h+');
  assert.equal(stateLabel('needs_you'), 'Needs you');
  assert.equal(stateLabel('working'), 'Working');
  assert.equal(stateLabel('idle'), 'Idle');
  assert.equal(stateLabel('done'), 'Done');
  assert.equal(stateLabel('failed'), 'Failed');
});

test('shell defines the five canonical views with Workbench default', () => {
  assert.deepEqual(
    VIEWS.map((v) => v.id),
    ['workbench', 'approvals', 'rooms', 'fleet', 'canopy'],
  );
  assert.equal(resolveInitialView('', ''), 'workbench');
  assert.equal(resolveInitialView('?view=canopy', ''), 'canopy');
  assert.equal(resolveInitialView('', '#rooms'), 'rooms');
  assert.equal(resolveInitialView('?view=unknown', ''), 'workbench');
});

test('isTypingTarget ignores key shortcuts when focused on inputs', () => {
  assert.equal(isTypingTarget({ tagName: 'INPUT' }), true);
  assert.equal(isTypingTarget({ tagName: 'TEXTAREA' }), true);
  assert.equal(isTypingTarget({ tagName: 'SELECT' }), true);
  assert.equal(isTypingTarget({ tagName: 'DIV', isContentEditable: true }), true);
  assert.equal(isTypingTarget({ tagName: 'BUTTON', isContentEditable: false }), false);
});

test('bus exchanges fragment token via POST /api/login and strips URL fragment', async () => {
  const calls = [];
  let replaced = '';
  const fakeFetch = async (url, opts = {}) => {
    calls.push({ url, method: opts.method || 'GET', body: opts.body || '' });
    if (url === '/api/login') {
      return { ok: true, status: 200, async json() { return { ok: true, authenticated: true }; } };
    }
    return {
      ok: true,
      status: 200,
      async json() {
        return {
          revision: 3,
          hostname: 'devbox',
          server_online: true,
          conversations: [{ id: 'w1:p1', title: 'auth-fix', agent: 'claude', workspace: 'coppice', state: 'working' }],
          approvals: [],
          rooms: [],
          workspaces: [{ id: 'coppice', name: 'coppice', conversation_ids: ['w1:p1'], active_count: 1 }],
          host_health: { load_1: 0.42, mem_used_pct: 48 },
        };
      },
    };
  };

  const bus = createBus({
    fetch: fakeFetch,
    WebSocket: null,
    location: { hash: '#token=secret-tok', pathname: '/', search: '', protocol: 'http:', host: '127.0.0.1:9443' },
    history: { replaceState(_s, _t, next) { replaced = next; } },
  });

  await bus.init();
  assert.equal(replaced, '/');
  assert.equal(calls[0].url, '/api/login');
  assert.equal(calls[0].method, 'POST');
  assert.ok(calls[0].body.includes('secret-tok'));
  assert.equal(bus.state.activeConversationId, 'w1:p1');
  bus.setDraft('w1:p1', 'check edge cases');
  assert.equal(bus.getDraft('w1:p1'), 'check edge cases');
});

test('groupConversations separates Needs You, Active, and Recent', () => {
  const groups = groupConversations([
    { id: '1', state: 'idle' },
    { id: '2', state: 'needs_you' },
    { id: '3', state: 'working' },
    { id: '4', state: 'done' },
  ]);
  assert.deepEqual(groups.needs.map((c) => c.id), ['2']);
  assert.deepEqual(groups.active.map((c) => c.id), ['3']);
  assert.deepEqual(groups.recent.map((c) => c.id), ['1', '4']);
});

test('fleet filterAndSortConversations prioritizes Needs You and filters cleanly', () => {
  const items = [
    { id: 'a', title: 'zeta', workspace: 'alpha', agent: 'claude', state: 'idle', context_pct: 20, age_sec: 300 },
    { id: 'b', title: 'beta', workspace: 'coppice', agent: 'agy', state: 'needs_you', context_pct: 84, age_sec: 40 },
    { id: 'c', title: 'alpha', workspace: 'sprig', agent: 'local', state: 'working', context_pct: 55, age_sec: 90 },
  ];
  const sorted = filterAndSortConversations(items, { filter: 'all', sortBy: 'state' });
  assert.deepEqual(sorted.map((c) => c.id), ['b', 'c', 'a']);
  const filtered = filterAndSortConversations(items, { filter: 'all', query: 'sprig' });
  assert.deepEqual(filtered.map((c) => c.id), ['c']);
});

test('rooms helpers keep 120ms coyote time and relative freshness', () => {
  assert.equal(COYOTE_TIME_MS, 120);
  const now = 1_700_000_000_000;
  assert.equal(formatRelativeTime(now - 10_000, now), 'just now');
  assert.equal(formatRelativeTime(now - 180_000, now), '3m ago');
  assert.equal(formatSyncBadge(true, now - 12_000, now), 'Auto-sync on · 12s ago');
  assert.equal(formatSyncBadge(true, 0, now), 'Auto-sync on · pending');
  assert.equal(formatSyncBadge(false, now - 12_000, now), '');
});

test('canopy default starter pack uses public software-factory cast and VR comfort honors query/storage', () => {
  const planner = CANOPY_RESIDENTS_FALLBACK.find((r) => r.id === 'planner');
  assert.ok(planner, 'expected Planner in public software-factory default roster');
  assert.equal(planner.file, 'portraits/packs/software-factory/planner.webp');
  assert.equal(planner.command, 'sprig --persona planner');
  assert.equal(CANOPY_RESIDENTS_FALLBACK.length, 6);
  assert.ok(
    DEFAULT_SAMPLE_INPUT.conversations.some((c) => c.agent === 'Lab Scientist'),
    'expected generic Lab Scientist walking resident in DEFAULT_SAMPLE_INPUT',
  );
  const mem = new Map([['coppice.canopy.vr', '1']]);
  const storage = { getItem: (k) => mem.get(k) ?? null };
  assert.equal(resolveInitialVRComfort('', null), false);
  assert.equal(resolveInitialVRComfort('', storage), true);
  assert.equal(resolveInitialVRComfort('?vr=1', null), true);
  assert.equal(resolveInitialVRComfort('?vr=0', storage), false);
});

test('canopy buildCanopyLayout maps workspaces, figures, approval lanterns, and room tea pavilions', () => {
  const layout = buildCanopyLayout({
    workspaces: [{ id: 'coppice', name: 'coppice', conversation_ids: ['w1:p1', 'w1:p2'], active_count: 2, needs_you_count: 1 }],
    conversations: [
      { id: 'w1:p1', title: 'auth-fix', agent: 'claude', workspace: 'coppice', state: 'needs_you' },
      { id: 'w1:p2', title: 'parser', agent: 'agy', workspace: 'coppice', state: 'working' },
    ],
    approvals: [{ id: 'ask-1', conversation_id: 'w1:p1', workspace: 'coppice', tool: 'Bash', summary: 'go test' }],
    rooms: [{ name: 'release-qa', event_count: 5, heads: ['a', 'b'] }],
  }, 42);
  assert.equal(layout.pavilions.length, 1);
  assert.equal(layout.figures.length, 2);
  assert.equal(layout.lanterns.length, 1);
  assert.equal(layout.teaPavilions.length, 1);
  assert.equal(layout.teaPavilions[0].branched, true);
  assert.ok(layout.stats.pathTiles > 0, 'expected A*-routed rock path tiles');
  const p = isoToScreen(2, 2);
  assert.equal(p.x, 0);
  assert.equal(p.y, 64);
});

test('canopy skin resolver supports Kyoto and Roman Villa persistence and query override', () => {
  assert.ok(SKINS.kyoto && SKINS['roman-villa']);
  const mem = new Map([['coppice.canopy.skin', 'roman-villa']]);
  const storage = { getItem: (k) => mem.get(k) ?? null };
  assert.equal(resolveInitialCanopySkin('', null), 'kyoto');
  assert.equal(resolveInitialCanopySkin('', storage), 'roman-villa');
  assert.equal(resolveInitialCanopySkin('?skin=kyoto', storage), 'kyoto');
  assert.equal(resolveInitialCanopySkin('?skin=roman-villa', null), 'roman-villa');
  assert.equal(resolveInitialCanopySkin('?skin=unknown', storage), 'roman-villa');
});

test('canopy buildCanopyLayout renders all three Willow rooms and refreshes on rooms bus events', async () => {
  const layout = buildCanopyLayout({
    workspaces: [
      { id: 'coppice', name: 'coppice', conversation_ids: ['w1:p1'], active_count: 1, needs_you_count: 0 },
      { id: 'pando', name: 'pando', conversation_ids: [], active_count: 0, needs_you_count: 0 },
    ],
    conversations: [
      { id: 'w1:p1', title: 'sync-fix', agent: 'claude', workspace: 'coppice', state: 'working' },
    ],
    approvals: [],
    rooms: [
      { name: 'release-qa', event_count: 5, heads: ['a', 'b'], latest_summary: 'QA signoff checklist' },
      { name: 'design-review', event_count: 2, heads: ['c'], latest_summary: 'Typography polish' },
      { name: 'ops-handoff', event_count: 9, heads: ['d'], latest_summary: 'Rollout notes' },
    ],
  }, 42);

  assert.equal(layout.teaPavilions.length, 3);
  assert.deepEqual(
    layout.teaPavilions.map((tp) => tp.name),
    ['release-qa', 'design-review', 'ops-handoff'],
  );
  assert.equal(layout.teaPavilions[0].branched, true);
  assert.equal(layout.teaPavilions[0].headsCount, 2);
  assert.equal(layout.teaPavilions[0].latestSummary, 'QA signoff checklist');
  assert.equal(layout.teaPavilions[1].eventCount, 2);
  assert.equal(layout.teaPavilions[2].eventCount, 9);

  // Verify bus 'rooms' updates trigger Canopy layout refresh with updated fingerprint
  let roomsPayload = [
    { name: 'release-qa', event_count: 5, heads: ['a', 'b'], latest_summary: 'QA signoff checklist' },
  ];
  const fakeFetch = async (url) => {
    if (url === '/api/willow/rooms') {
      return { ok: true, status: 200, async json() { return { ok: true, rooms: roomsPayload }; } };
    }
    return {
      ok: true,
      status: 200,
      async json() {
        return {
          revision: 1,
          hostname: 'devbox',
          server_online: true,
          conversations: [],
          approvals: [],
          rooms: roomsPayload,
          workspaces: [],
        };
      },
    };
  };

  const bus = createBus({ fetch: fakeFetch, WebSocket: null });
  let refreshes = 0;
  let lastFp = '';
  let lastRoomNames = [];
  const unsub = subscribeCanopyBus(bus, (st) => {
    const fp = canopyStateFingerprint(st, 42);
    if (fp !== lastFp) {
      lastFp = fp;
      refreshes += 1;
      lastRoomNames = buildCanopyLayout(st, 42).teaPavilions.map((tp) => tp.name);
    }
  });

  await bus.fetchRooms();
  assert.equal(refreshes, 1);
  assert.deepEqual(lastRoomNames, ['release-qa']);

  roomsPayload = [
    { name: 'release-qa', event_count: 5, heads: ['a', 'b'], latest_summary: 'QA signoff checklist' },
    { name: 'design-review', event_count: 2, heads: ['c'], latest_summary: 'Typography polish' },
    { name: 'ops-handoff', event_count: 9, heads: ['d'], latest_summary: 'Rollout notes' },
  ];
  await bus.fetchRooms();
  assert.equal(refreshes, 2);
  assert.deepEqual(lastRoomNames, ['release-qa', 'design-review', 'ops-handoff']);
  unsub();
});

test('bus createConversation and sendPrompt use HTTP endpoints and surface errors honestly', async () => {
  const calls = [];
  const toasts = [];
  let failNext = false;
  const fakeFetch = async (url, opts = {}) => {
    calls.push({ url, method: opts.method || 'GET', body: opts.body || '' });
    if (url === '/api/conversations') {
      if (failNext) {
        return {
          ok: false,
          status: 503,
          async json() {
            return { ok: false, code: 'server_offline', error: 'coppice-server is not running.' };
          },
        };
      }
      return {
        ok: true,
        status: 200,
        async json() {
          return { ok: true, id: 'w1:p1', pane: 'w1:p1', label: 'fresh-start', agent: 'shell' };
        },
      };
    }
    if (url === '/api/conversations/w1%3Ap1/message') {
      return { ok: true, status: 200, async json() { return { ok: true, pane: 'w1:p1' }; } };
    }
    return {
      ok: true,
      status: 200,
      async json() {
        return {
          revision: 2,
          hostname: 'devbox',
          server_online: true,
          conversations: [{ id: 'w1:p1', title: 'fresh-start', agent: 'shell', workspace: 'work', kind: 'pty', state: 'idle' }],
          approvals: [],
          rooms: [],
          workspaces: [],
        };
      },
    };
  };

  const bus = createBus({ fetch: fakeFetch, WebSocket: null });
  bus.onToast((t) => toasts.push(t));

  const created = await bus.createConversation({ title: 'fresh-start', agent: 'auto', workspace: '' });
  assert.equal(created.ok, true);
  assert.equal(created.id, 'w1:p1');
  assert.equal(bus.state.activeConversationId, 'w1:p1');
  assert.equal(calls[0].url, '/api/conversations');

  const sent = await bus.sendPrompt('w1:p1', 'hello from workbench');
  assert.equal(sent.ok, true);
  assert.equal(calls.some((c) => c.url === '/api/conversations/w1%3Ap1/message'), true);

  failNext = true;
  const failed = await bus.createConversation({ title: 'offline', agent: 'auto', workspace: '' });
  assert.equal(failed.ok, false);
  assert.equal(failed.code, 'server_offline');
  assert.equal(toasts.some((t) => t.kind === 'error' && t.message.includes('coppice-server')), true);
});

test('bus fetchRoomView silent poll notifies only when digest changes', async () => {
  let digest = 'aaa111';
  let eventCount = 1;
  const fakeFetch = async () => ({
    ok: true,
    status: 200,
    async json() {
      return { ok: true, name: 'sim-room', digest, event_count: eventCount, events: [] };
    },
  });

  const bus = createBus({ fetch: fakeFetch, WebSocket: null });
  let roomNotifies = 0;
  bus.subscribe((_st, kind) => {
    if (kind === 'rooms') roomNotifies += 1;
  });

  await bus.fetchRoomView('sim-room', { silent: true });
  assert.equal(roomNotifies, 1);

  await bus.fetchRoomView('sim-room', { silent: true });
  assert.equal(roomNotifies, 1);

  digest = 'bbb222';
  eventCount = 2;
  await bus.fetchRoomView('sim-room', { silent: true });
  assert.equal(roomNotifies, 2);
});

test('canopy motionGrid classifies walkable paths/bridges and blocks water/buildings/obstacles', () => {
  for (const seed of [7, 42, 108]) {
    const world = composeKyotoWorld(DEFAULT_SAMPLE_INPUT, { seed });
    const grid = world.motionGrid;
    assert.ok(grid, `seed ${seed} exposes motionGrid`);
    assert.ok(grid.stats.reachable > 10, `seed ${seed} has connected walkable tiles`);
    assert.ok(grid.stats.blockedWater > 0, `seed ${seed} blocks stream/canal tiles`);
    assert.ok(grid.stats.blockedBuilding > 0, `seed ${seed} blocks pavilion footprints`);

    // Water tiles that are not bridges must never be walkable
    for (const tile of world.streamTiles) {
      const cell = grid.cells.get(`${tile.gx},${tile.gy}`);
      assert.ok(cell, 'water tile exists in motionGrid');
      if (tile.isBridgeDeck) {
        assert.equal(cell.walkable, true, 'bridge deck tile is walkable');
        assert.equal(cell.surface, 'bridge');
      } else {
        assert.equal(cell.walkable, false, 'non-bridge water tile is blocked');
        assert.equal(cell.reason, 'water');
      }
    }

    // Pavilion centers and solid props (walls/fences/lanterns/boulders/trees) must be blocked
    for (const pav of world.pavilions) {
      const centerCell = grid.cells.get(`${pav.gx},${pav.gy}`);
      assert.equal(centerCell.walkable, false, `pavilion center ${pav.id} is blocked`);
    }
    for (const prop of world.props) {
      const c = grid.cells.get(`${Math.round(prop.gx)},${Math.round(prop.gy)}`);
      if (c) assert.equal(c.walkable, false, `prop ${prop.id} (${prop.kind}) is blocked`);
    }
    for (const tr of world.trees) {
      const c = grid.cells.get(`${Math.round(tr.gx)},${Math.round(tr.gy)}`);
      if (c) assert.equal(c.walkable, false, `tree ${tr.id} is blocked`);
    }

    // Bridge elevation rises smoothly over arched bridges
    for (const br of world.bridges) {
      const mid = sampleGroundElevation(world, br.centerGx, br.centerGy);
      assert.equal(mid.onBridge?.id, br.id);
      if (br.style === 'arch') {
        assert.ok(mid.elev > 0.7, `arched bridge ${br.id} lifts character cleanly over deck`);
      }
    }

    // Every visitor spawns on a walkable reachable tile and stays walkable across 12s of simulation
    const fakeCanvas = { getContext: () => ({}), getBoundingClientRect: () => ({ width: 1280, height: 800 }) };
    const renderer = new KyotoGardenRenderer(fakeCanvas, { world });
    renderer.reducedMotion = false;
    let movedTotal = 0;
    for (const v of world.visitors) {
      assert.equal(isMotionPositionWalkable(grid, v.gx, v.gy), true, `initial visitor ${v.id} is walkable`);
    }
    const startPos = world.visitors.map((v) => ({ x: v.gx, y: v.gy }));
    for (let step = 0; step < 120; step++) {
      renderer.stepSimulation(0.1);
      for (const v of world.visitors) {
        assert.equal(
          isMotionPositionWalkable(grid, v.gx, v.gy),
          true,
          `seed ${seed} step ${step} visitor ${v.id} at (${v.gx.toFixed(2)}, ${v.gy.toFixed(2)}) stayed on walkable cell`,
        );
      }
    }
    world.visitors.forEach((v, idx) => {
      movedTotal += Math.hypot(v.gx - startPos[idx].x, v.gy - startPos[idx].y);
    });
    assert.ok(movedTotal > 2, `seed ${seed} visitors actively walked along the grid`);

    // A* path between two opposite-bank destinations traverses only walkable tiles and aligns with bridge axis
    if (world.bridges.length > 0) {
      const br = world.bridges[0];
      const path = findMotionPath(grid, br.abutments[0], br.abutments[1]);
      assert.ok(path.length >= br.length + 2, 'bridge crossing path links both abutments');
      for (let i = 1; i < path.length; i++) {
        const prev = path[i - 1];
        const cur = path[i];
        assert.equal(Math.abs(cur.gx - prev.gx) + Math.abs(cur.gy - prev.gy), 1, 'cardinal step only');
        if (cur.surface === 'bridge' || prev.surface === 'bridge') {
          if (br.axis === 'x') assert.equal(cur.gy, prev.gy, 'x-bridge crossed along x axis only');
          if (br.axis === 'y') assert.equal(cur.gx, prev.gx, 'y-bridge crossed along y axis only');
        }
      }
    }
  }
});

test('canopy resolveShowMotionGrid enables debug grid only when ?grid=1 or ?grid=true', () => {
  assert.equal(resolveShowMotionGrid(''), false);
  assert.equal(resolveShowMotionGrid('?seed=42'), false);
  assert.equal(resolveShowMotionGrid('?grid=0'), false);
  assert.equal(resolveShowMotionGrid('?grid=1'), true);
  assert.equal(resolveShowMotionGrid('?skin=roman-villa&grid=true'), true);
});

test('canopy Selection Inspector defaults closed and routes room, approval, workspace, and resident hits', () => {
  assert.deepEqual(resolveInitialCanopyInspector(''), { open: false, mode: null, targetId: '' });
  assert.deepEqual(resolveInitialCanopyInspector('?drawer=1'), { open: true, mode: 'residents', targetId: '' });
  assert.deepEqual(resolveInitialCanopyInspector('?panel=room&room=garden-tea'), {
    open: true,
    mode: 'room',
    targetId: 'garden-tea',
  });
  assert.deepEqual(resolveInitialCanopyInspector('?panel=approval&approval=ask-7'), {
    open: true,
    mode: 'approval',
    targetId: 'ask-7',
  });

  const sampleState = {
    conversations: [{ id: 'w1:p1', workspace: 'coppice', agent: 'claude', state: 'working' }],
  };
  assert.equal(routeCanopyHit({ kind: 'room', name: 'release-qa' }, sampleState, CANOPY_RESIDENTS_FALLBACK).mode, 'room');
  assert.equal(routeCanopyHit({ kind: 'room', name: 'release-qa' }, sampleState, CANOPY_RESIDENTS_FALLBACK).targetId, 'release-qa');

  const apRoute = routeCanopyHit({ kind: 'approval', approvalId: 'ask-1', workspaceId: 'coppice' }, sampleState, CANOPY_RESIDENTS_FALLBACK);
  assert.equal(apRoute.mode, 'approval');
  assert.equal(apRoute.targetId, 'ask-1');

  const wsRoute = routeCanopyHit({ kind: 'workspace', id: 'coppice', name: 'coppice', data: { primaryConversationId: 'w1:p1' } }, sampleState, CANOPY_RESIDENTS_FALLBACK);
  assert.equal(wsRoute.mode, 'workspace');
  assert.equal(wsRoute.focusConversationId, 'w1:p1');

  const liveFigRoute = routeCanopyHit({ kind: 'conversation', id: 'w1:p1', name: 'auth-fix' }, sampleState, CANOPY_RESIDENTS_FALLBACK);
  assert.equal(liveFigRoute.mode, 'workspace');
  assert.equal(liveFigRoute.focusConversationId, 'w1:p1');

  const residentFigRoute = routeCanopyHit({ kind: 'conversation', id: 'sample-planner', name: 'Planner', data: { agent: 'Planner' } }, sampleState, CANOPY_RESIDENTS_FALLBACK);
  assert.equal(residentFigRoute.mode, 'residents');
  assert.equal(residentFigRoute.residentId, 'planner');
});
