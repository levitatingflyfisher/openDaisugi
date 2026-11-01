import test from 'node:test';
import assert from 'node:assert/strict';
import { parseNode, stripBlocks, ventureHue, branchTiles, crumbs } from '../pando.js';

test('a node name reads as first and count, and anything else as nothing', () => {
  assert.deepEqual(parseNode('8+4'), { first: 8, count: 4 });
  assert.equal(parseNode('8'), null);
  assert.equal(parseNode('-1+2'), null);
  assert.equal(parseNode(undefined), null);
});

test('the strip runs oldest to newest, sized by the root of the count, with today marked', () => {
  const view = [{ id: '8+4', text: 'newer' }, { id: '0+8', text: 'older' }, { id: 'bad', text: 'x' }];
  const today = [{ i: 10 }, { i: 'x' }];
  const b = stripBlocks(view, { not_in_view: 0 }, today);
  assert.deepEqual(b.map((x) => x.id), ['0+8', '8+4']);
  assert.equal(b[0].weight, Math.sqrt(8));
  assert.equal(b[1].weight, 2);
  assert.deepEqual(b.map((x) => x.today), [false, true]);
  assert.deepEqual(b.map((x) => x.age), [0, 1]);
});

test('messages not in the view yet end the strip as one block that cannot be opened', () => {
  const b = stripBlocks([{ id: '0+4', text: 'a' }], { not_in_view: 3 }, []);
  assert.equal(b.length, 2);
  assert.equal(b[1].pending, true);
  assert.equal(b[1].id, '');
  assert.match(b[1].text, /^3 new/);
  assert.deepEqual(stripBlocks(null, null, null), []);
});

test('a venture keeps its colour', () => {
  assert.equal(ventureHue('openDaisugi'), ventureHue('openDaisugi'));
  assert.ok(ventureHue('Trefoil') >= 0 && ventureHue('Trefoil') < 360);
  assert.notEqual(ventureHue('openDaisugi'), ventureHue('Trefoil'));
});

test('branch tiles put open branches first, then the largest', () => {
  const t = branchTiles([
    { path: 'a', state: 'closed', messages: 900 },
    { path: 'b', state: 'open', messages: 2, venture: 'Trefoil' },
    { path: 'c', state: 'open', messages: 50 },
    { state: 'open' },
  ]);
  assert.deepEqual(t.map((x) => x.path), ['c', 'b', 'a']);
  assert.equal(t[1].venture, 'Trefoil');
});

test('crumbs step from the store down to the branch', () => {
  assert.deepEqual(crumbs('work', 'fir/laptop'), [
    { label: 'work', branch: '' }, { label: 'fir', branch: 'fir' }, { label: 'laptop', branch: 'fir/laptop' },
  ]);
  assert.deepEqual(crumbs('work', ''), [{ label: 'work', branch: '' }]);
});
