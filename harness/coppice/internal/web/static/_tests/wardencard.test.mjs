import test from 'node:test';
import assert from 'node:assert/strict';
import { reset, element } from './browser-stub.mjs';
import { wardenCard, mountWarden } from '../wardencard.js';

const P = {
  id: 'cmd-0123456789abcdef', tool: 'Bash', cwd: '/work', session: 's1', pane: 'w1:p1',
  detail: 'cat .env', rule: 'this is a secret file.', expires_at: 4e9,
};

const text = (el) => {
  let out = el.textContent || '';
  for (const c of el.children || []) out += ' ' + text(c);
  return out;
};

test('a card shows the exact command, the pane and the rule, and Allow once', () => {
  reset();
  const got = [];
  const li = wardenCard(P, { allow: (p) => got.push(p.id) });
  const t = text(li);
  for (const want of ['Refused for w1:p1', 'cat .env', 'this is a secret file.', '/work', 's1']) {
    assert.ok(t.includes(want), want + ' missing from: ' + t);
  }
  const buttons = [];
  const walk = (e) => { if (e.tagName === 'BUTTON') buttons.push(e); for (const c of e.children || []) walk(c); };
  walk(li);
  assert.deepEqual(buttons.map((b) => b.textContent), ['Allow once']);
  buttons[0].dispatchEvent({ type: 'click' });
  assert.deepEqual(got, ['cmd-0123456789abcdef']);
});

test('the list reads warden.pending, and Allow once sends warden.approve with the id', async () => {
  reset();
  const el = element('ul');
  const calls = [];
  let pending = [P];
  const rpc = async (cmd, params) => {
    calls.push([cmd, params]);
    if (cmd === 'warden.approve') pending = [];
    return cmd === 'warden.pending' ? { proposals: pending } : { approved: true };
  };
  const notes = [];
  const w = mountWarden({ el, rpc, connected: () => true, onNote: (n) => notes.push(n) });
  await w.read();
  assert.equal(el.hidden, false);
  assert.equal(el.children.length, 1);
  const walk = (e, out) => { if (e.tagName === 'BUTTON') out.push(e); for (const c of e.children || []) walk(c, out); return out; };
  walk(el, [])[0].dispatchEvent({ type: 'click' });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.deepEqual(calls.find((c) => c[0] === 'warden.approve'), ['warden.approve', { proposal: 'cmd-0123456789abcdef' }]);
  assert.equal(el.hidden, true);
  assert.ok(notes[0].startsWith('Allowed once'));
});
