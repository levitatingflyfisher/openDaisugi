import test from 'node:test';
import assert from 'node:assert/strict';
import { ventureOf, whoName, toLine, groupLabel, railEntries, recentLine } from '../rail.js';

// The floor names a pane by its label and its venture, never by a folder.
// The server sends venture and venture_dir on each pane.list row; a row
// without them (an older server) is named by the same rule with no table.

test('a row names its venture from the server', () => {
  assert.equal(ventureOf({ cwd: '/w/lead-acme', venture: 'Acme', venture_dir: '/w/lead-acme' }), 'Acme');
});

test('a row with no venture is named by its folder, with lead- removed', () => {
  assert.equal(ventureOf({ cwd: '/w/lead-zeta' }), 'zeta');
  assert.equal(ventureOf({ cwd: '/w/beta/' }), 'beta');
  assert.equal(ventureOf({ cwd: '' }), '');
  assert.equal(ventureOf(null), '');
});

test('a pane is named by its label and its venture', () => {
  assert.equal(whoName({ label: 'planner', cwd: '/w/lead-acme', venture: 'Acme' }), 'planner (Acme)');
  // A label that is the venture says it once.
  assert.equal(whoName({ label: 'acme', venture: 'Acme' }), 'acme');
  assert.equal(whoName({ label: 'planner' }), 'planner');
  assert.equal(whoName({ id: 'w1:p4' }), 'w1:p4');
});

test('the input says who it sends to', () => {
  assert.equal(toLine({ label: 'planner', venture: 'Acme' }), 'To planner (Acme)');
  assert.equal(toLine(null), '');
});

test('a group of a lead folder reads lead and the venture', () => {
  assert.equal(groupLabel('/w/lead-acme', 'Acme'), 'lead Acme');
  assert.equal(groupLabel('/w/beta', 'beta'), 'beta');
  assert.equal(groupLabel('/w/beta', 'Beta Works'), 'Beta Works');
});

test('the rail groups by venture folder and names the group by its venture', () => {
  const rows = [
    { id: 'a', label: 'planner', state: 'idle', cwd: '/w/lead-acme', venture: 'Acme', venture_dir: '/w/lead-acme' },
    { id: 'b', label: 'helper', state: 'idle', cwd: '/w/lead-acme/src', venture: 'Acme', venture_dir: '/w/lead-acme' },
    { id: 'c', label: 'shell', state: 'idle', cwd: '/w/beta', venture: 'beta', venture_dir: '/w/beta' },
    { id: 'd', label: 'old', state: 'idle', cwd: '/w/lead-zeta' },
  ];
  const entries = railEntries(rows, [], new Set());
  const groups = entries.filter((e) => e.type === 'group');
  assert.deepEqual(groups.map((g) => g.label), ['beta', 'lead Acme', 'lead zeta']);
  const acme = groups.find((g) => g.label === 'lead Acme');
  assert.equal(acme.key, 'dir:/w/lead-acme');
  assert.equal(acme.total, 2);
  assert.ok(!groups.some((g) => /lead-/.test(g.label)), 'no group shows a folder name');
});

test('a Recent row names the venture, not the folder', () => {
  const line = recentLine({ cwd: '/w/lead-acme', venture: 'Acme', exit_code: 0, ended_at: 100 }, 160);
  assert.equal(line, 'Acme · exit 0 · 1m ago');
});
