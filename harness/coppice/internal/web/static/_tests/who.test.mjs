import test from 'node:test';
import assert from 'node:assert/strict';
import { reset, element, TOKEN, freshApp, lastSocket } from './browser-stub.mjs';
import { tellWords } from '../newpane.js';

// Every input that sends words says who they go to: the pane's name and
// venture, in its placeholder and on its send button. The names here are
// made up.

const PANES = [
  { id: 'a', label: 'planner', state: 'idle', harness: 'claude', cwd: '/w/lead-acme', venture: 'Acme', venture_dir: '/w/lead-acme', ts: 1 },
  { id: 'f', label: 'keeper', state: 'idle', harness: 'claude', cwd: '/state/steward', venture: 'steward', venture_dir: '/state/steward', ts: 1 },
];
const settle = () => new Promise((r) => setImmediate(r));
const route = () => global.window.dispatchEvent(new global.CustomEvent('coppice:route'));

async function boot(steward) {
  reset();
  global.window.innerWidth = 390;
  global.window.innerHeight = 844;
  global.localStorage.setItem('coppice.token', TOKEN);
  global.location.hash = '#/roster';
  await freshApp();
  const ws = lastSocket();
  const sent = [];
  ws.send = (data) => {
    const m = JSON.parse(data);
    sent.push(m);
    const answer = (result) => queueMicrotask(() => ws.fire('message', { data: JSON.stringify({ id: m.id, ok: true, result }) }));
    if (m.cmd === 'floor.facts') answer(steward ? { steward: { pane: steward, label: 'keeper' } } : {});
    if (m.cmd === 'pane.messages') {
      queueMicrotask(() => ws.fire('message', { data: JSON.stringify({ id: m.id, ok: false, error: { code: 'bad_request', message: 'no transcript' } }) }));
    }
  };
  ws.simulateOpen();
  const list = sent.find((m) => m.cmd === 'pane.list');
  ws.fire('message', { data: JSON.stringify({ id: list.id, ok: true, result: { panes: PANES } }) });
  for (let i = 0; i < 4; i++) await settle();
  return { ws, sent };
}

test('the chat bar names the steward pane it sends to', () => {
  assert.deepEqual(tellWords(PANES[1]), { placeholder: 'To keeper (steward)', short: 'To keeper', button: 'Send to keeper (steward)' });
  // With no steward yet the words start one.
  assert.deepEqual(tellWords(null), { placeholder: 'To the steward', short: 'To the steward', button: 'Send to the steward' });
});

test('on a phone the chat bar says who it sends to', async () => {
  await boot('f');
  global.window.dispatchEvent(new global.CustomEvent('coppice:facts'));
  await settle();
  // A phone is narrow: the field names the agent alone, and the button
  // carries the venture too.
  assert.equal(element('tell-text').placeholder, 'To keeper');
  assert.equal(element('tell-send').textContent, 'Send to keeper (steward)');
});

test('an agent sheet says who its words go to, in the field and on the send button', async () => {
  await boot('');
  global.location.hash = '#/pane/a';
  route();
  for (let i = 0; i < 4; i++) await settle();
  assert.equal(element('text').placeholder, 'To planner');
  assert.equal(element('send-enter').textContent, 'Send to planner (Acme)');
});
