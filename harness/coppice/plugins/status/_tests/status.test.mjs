import test from 'node:test';
import assert from 'node:assert/strict';
import { statusRows, NO_PANE, ASLEEP } from '../status.js';

// The steward's rows, joined to the live panes. The names are made up.
const LEADS = [
  { lead: 'Ann', venture: 'Acme', doing: 'The asks', finished: 'Acme 1.2 out', waits: 'Nobody' },
  { lead: 'Bo', venture: 'Zeta tools', doing: 'Idle', finished: '', waits: 'Board: two rows' },
  { lead: 'Cy', venture: 'Gone', doing: 'Away', finished: '', waits: 'Owner' },
];
const PANES = [
  { id: 'p1', label: 'helper', venture: 'Acme', state: 'idle' },
  { id: 'p2', label: 'Ann', venture: 'Acme', state: 'blocked' },
  { id: 'p3', label: 'bo', venture: 'zeta', state: 'working' },
  { id: 'p4', label: 'zz', venture: 'Zeta Tools', state: 'done' },
];

test('a row takes the neediest live pane of its venture or its label', () => {
  const r = statusRows(LEADS, PANES);
  assert.equal(r.length, 3);
  assert.deepEqual(r[0], { ...LEADS[0], pane: 'p2', state: 'blocked' });
  // Bo's label matches p3 and his venture matches p4 (done): the working
  // pane is the neediest live one.
  assert.equal(r[1].pane, 'p3');
  assert.equal(r[1].state, 'working');
});

test('a row with no live pane is still a row, and says so', () => {
  const r = statusRows(LEADS, PANES);
  assert.equal(r[2].pane, '');
  assert.equal(r[2].state, NO_PANE);
});

test('no rows and no panes give no rows', () => {
  assert.deepEqual(statusRows([], PANES), []);
  assert.deepEqual(statusRows(undefined, undefined), []);
});

test('a lead with no live pane but one asleep reads asleep, with the time it fell asleep', () => {
  const asleep = [{ id: 'p9', label: 'Cy', since: 1700000000 }];
  const r = statusRows(LEADS, PANES, asleep);
  assert.equal(r[2].state, ASLEEP);
  assert.equal(r[2].asleep, 1700000000);
  assert.equal(r[2].pane, '');
  // A live pane wins over one asleep.
  const both = statusRows(LEADS, PANES, [{ id: 'p8', label: 'Ann', since: 1 }]);
  assert.equal(both[0].state, 'blocked');
});
