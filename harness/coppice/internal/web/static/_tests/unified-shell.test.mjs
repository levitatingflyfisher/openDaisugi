import test from 'node:test';
import assert from 'node:assert/strict';
import { createBus, escapeHtml, extractFragmentToken, formatAge, stateLabel } from '../core/bus.js';
import { VIEWS, isTypingTarget, resolveInitialView } from '../core/shell.js';
import { groupConversations } from '../views/workbench.js';
import { filterAndSortConversations } from '../views/fleet.js';
import { COYOTE_TIME_MS, formatRelativeTime } from '../views/rooms.js';
import {
  buildCanopyLayout,
  canopyStateFingerprint,
  isoToScreen,
  resolveInitialCanopySkin,
  subscribeCanopyBus,
} from '../views/canopy.js';
import { SKINS } from '../core/kyoto_composer.js';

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
