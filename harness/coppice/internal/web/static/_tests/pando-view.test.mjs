import test from 'node:test';
import assert from 'node:assert/strict';
import { reset, element } from './browser-stub.mjs';
import { viewAction, mountViewHost } from '../views.js';
import { mountPando } from '../../../../plugins/pando/pando.js';

const PANDO = {
  store: 'work', branch: '', stores: ['scratch', 'work'],
  status: { messages: 12, not_in_view: 2 },
  view: [{ id: '0+8', text: 'we chose sqlite' }, { id: '8+2', text: 'the site went public' }],
  branches: [{ path: 'fir', state: 'open', messages: 7, newest: 'pando view', venture: 'openDaisugi' }],
  today: { day: '2026-11-11', messages: [{ i: 9, kind: 'user', text: 'first today' }] },
};

function parts() {
  reset();
  const ids = ['bar', 'status', 'strip', 'zoom', 'branches', 'today'];
  return Object.fromEntries(ids.map((k) => [k, element('pando-' + k)]));
}

const clicks = (node) => node.dispatchEvent({ type: 'click' });
const find = (root, pred) => {
  const out = [];
  const walk = (n) => { if (n && typeof n === 'object') { if (pred(n)) out.push(n); (n.children || []).forEach(walk); } };
  walk(root);
  return out;
};

test('the view draws the strip, the branches, today, and says how to read', () => {
  const p = parts();
  const sent = [];
  const v = mountPando(p, { post: (m) => sent.push(m) });
  v.render({ type: 'coppice.data', pando: PANDO });
  const blocks = find(p.strip, (n) => /pando-block/.test(n.className || ''));
  assert.equal(blocks.length, 3, 'two nodes and the waiting messages');
  assert.ok(/today/.test(blocks[1].className), 'the node with a message of today is marked');
  assert.ok(/pending/.test(blocks[2].className));
  assert.match(p.bar.textContent, /1 new today/);
  assert.equal((p.bar.textContent.match(/work/g) || []).length, 1, 'the store is named once');
  assert.match(p.branches.textContent, /openDaisugi/);
  assert.match(p.today.textContent, /first today/);
  assert.match(p.status.textContent, /12 messages/);
  clicks(blocks[0]);
  assert.deepEqual(sent.at(-1), { type: 'pando-zoom', id: 0, n: 8 });
  clicks(find(p.today, (n) => n.dataset && n.dataset.node === '9+1')[0]);
  assert.deepEqual(sent.at(-1), { type: 'pando-zoom', id: 9, n: 1 });
  clicks(find(p.branches, (n) => n.dataset && n.dataset.branch === 'fir')[0]);
  assert.deepEqual(sent.at(-1), { type: 'pando-scope', store: 'work', branch: 'fir' });
});

test('the view never draws a home store, even if one is sent', () => {
  const p = parts();
  const v = mountPando(p, { post() {} });
  v.render({ type: 'coppice.data', pando: { ...PANDO, stores: ['home', 'work'] } });
  assert.doesNotMatch(p.bar.textContent, /home/);
});

test('a zoom shows a node as its two halves and a message word for word', () => {
  const p = parts();
  const sent = [];
  const v = mountPando(p, { post: (m) => sent.push(m) });
  v.render({ type: 'coppice.data', pando: PANDO, pandoZoom: { id: '0+8', children: [{ id: '0+4', text: 'first half' }, { id: '4+4', text: 'second half' }] } });
  assert.equal(p.zoom.hidden, false);
  assert.match(p.zoom.textContent, /first half/);
  clicks(find(p.zoom, (n) => n.dataset && n.dataset.node === '4+4')[0]);
  assert.deepEqual(sent.at(-1), { type: 'pando-zoom', id: 4, n: 4 });
  v.render({ type: 'coppice.data', pando: PANDO, pandoZoom: { id: '4+4', children: [{ id: '4+2', text: 'a' }, { id: '6+2', text: 'b' }] } });
  v.render({ type: 'coppice.data', pando: PANDO, pandoZoom: { id: '4+1', text: 'the words  as  said\nline two' } });
  const pre = find(p.zoom, (n) => n.tagName === 'PRE')[0];
  assert.equal(pre.textContent, 'the words  as  said\nline two');
  // A click on today's list starts a new trail.
  clicks(find(p.today, (n) => n.dataset && n.dataset.node === '9+1')[0]);
  v.render({ type: 'coppice.data', pando: PANDO, pandoZoom: { id: '9+1', text: 'first today' } });
  const head = find(p.zoom, (n) => n.className === 'pando-crumb')[0];
  assert.equal(head.textContent, '9+1');
});

test('the floor accepts a Pando scope only for a store and branch it named, and a zoom only for a real node', () => {
  assert.deepEqual(viewAction({ type: 'pando-scope', store: 'work', branch: 'fir' }, [], [], null, PANDO),
    { kind: 'pando-scope', store: 'work', branch: 'fir' });
  assert.deepEqual(viewAction({ type: 'pando-scope', store: 'scratch', branch: '' }, [], [], null, PANDO),
    { kind: 'pando-scope', store: 'scratch', branch: '' });
  assert.equal(viewAction({ type: 'pando-scope', store: 'home', branch: '' }, [], [], null, { ...PANDO, stores: ['home'] }), null);
  assert.equal(viewAction({ type: 'pando-scope', store: 'work', branch: 'ghost' }, [], [], null, PANDO), null);
  assert.equal(viewAction({ type: 'pando-scope', store: 'scratch', branch: 'fir' }, [], [], null, PANDO), null);
  const inBranch = { ...PANDO, branch: 'fir/laptop', branches: [] };
  assert.deepEqual(viewAction({ type: 'pando-scope', store: 'work', branch: 'fir' }, [], [], null, inBranch),
    { kind: 'pando-scope', store: 'work', branch: 'fir' }, 'a branch above the one shown');
  assert.equal(viewAction({ type: 'pando-scope', store: 'work', branch: 'jos' }, [], [], null, inBranch), null);
  assert.deepEqual(viewAction({ type: 'pando-zoom', id: 8, n: 4 }, [], [], null, PANDO), { kind: 'pando-zoom', id: 8, n: 4 });
  for (const bad of [{ id: 6, n: 4 }, { id: 0, n: 3 }, { id: -1, n: 1 }, { id: '0', n: 1 }, { id: 0, n: 0 }]) {
    assert.equal(viewAction({ type: 'pando-zoom', ...bad }, [], [], null, PANDO), null, JSON.stringify(bad));
  }
  assert.equal(viewAction({ type: 'pando-zoom', id: 0, n: 1 }, [], [], null, null), null, 'no Pando sent, no zoom');
});

test('the host reads Pando for the Pando view, follows a scope, and carries a zoom', async () => {
  reset();
  const calls = [];
  const posted = [];
  const frame = { contentWindow: { postMessage: (m) => posted.push(m) }, dataset: {}, addEventListener() {}, set src(v) { this._s = v; } };
  const api = async (path) => {
    calls.push(path);
    if (path.startsWith('/api/pando/zoom?')) return { id: '0+8', children: [{ id: '0+4', text: 'half' }] };
    if (path.startsWith('/api/pando?')) return path.includes('branch=fir') ? { ...PANDO, branch: 'fir' } : PANDO;
    return { tasks: [], panes: [] };
  };
  // The stub replaces setTimeout, so a turn is waited with setImmediate.
  const tick = () => new Promise((r) => setImmediate(r));
  const host = mountViewHost(frame, {
    api, panes: () => [], go() {}, replace() {}, every: () => 1, cancel() {}, later: (fn) => { fn(); return 1; },
    wants: (id, kind) => id === 'pando' && kind === 'pando',
  });
  await host.show('pando', []);
  assert.ok(calls.includes('/api/pando?store=work'), calls.join(' '));
  const last = () => posted.filter((m) => m.type === 'coppice.data').at(-1);
  assert.equal(last().pando.store, 'work');
  host.onMessage({ source: frame.contentWindow, data: { type: 'pando-zoom', id: 0, n: 8 } });
  await tick();
  assert.ok(calls.includes('/api/pando/zoom?store=work&id=0&n=8'), calls.join(' '));
  assert.equal(last().pandoZoom.children[0].text, 'half');
  host.onMessage({ source: frame.contentWindow, data: { type: 'pando-scope', store: 'work', branch: 'fir' } });
  await tick();
  await tick();
  assert.ok(calls.includes('/api/pando?store=work&branch=fir'), calls.join(' '));
  assert.equal(last().pando.branch, 'fir');
  assert.equal(last().pandoZoom, null, 'a new scope closes the zoom');
  // Another view is never given Pando.
  const other = mountViewHost(frame, { api, panes: () => [], go() {}, replace() {}, every: () => 1, cancel() {}, wants: () => false });
  posted.length = 0;
  await other.show('colony', []);
  assert.equal('pando' in last(), false);
});
