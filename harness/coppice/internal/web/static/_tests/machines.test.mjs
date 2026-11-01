import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { describe, answerText, seenText, paintMachines, mountMachines, NO_PROFILE, MACHINES_MS, KEY_NOT_SET, durText, describeAllotment, paintAllotment, NO_LEASE } from '../machines.js';
import { reset, element } from './browser-stub.mjs';

const REPLY = {
  tailscale: 'ok',
  machines: [
    { name: 'box', online: true, os: 'linux', self: true, profiles: [] },
    { name: 'gpu', online: true, os: 'linux', self: false, profiles: [{ name: 'desk', address: 'gpu.tail1.ts.net:8000', answers: true, answers_ms: 12 }], voice: { address: 'gpu:9000', answers: false, answers_ms: null } },
    { name: 'nas', online: false, os: 'windows', self: false, last_seen: '2026-10-01T10:00:00Z', profiles: [{ name: 'dead', address: '127.0.0.5:9', answers: false, answers_ms: null, key_set: false }] },
  ],
};

test('a probe reads as its connect time, or as no answer', () => {
  assert.equal(answerText({ answers: true, answers_ms: 12 }), '12 ms');
  assert.equal(answerText({ answers: true, answers_ms: 0 }), 'under 1 ms');
  assert.equal(answerText({ answers: false, answers_ms: null }), 'No answer');
  assert.equal(answerText(null), 'No answer');
});

test('a machine that is offline shows when it was last seen; a bad time shows nothing', () => {
  assert.match(seenText('2026-10-01T10:00:00Z'), /^last seen 2026-10-0\d \d\d:\d\d$/);
  assert.equal(seenText('nonsense'), '');
  assert.equal(seenText(''), '');
});

test('describe lists every machine with its profiles and its voice', () => {
  const v = describe(REPLY);
  assert.equal(v.line, '');
  assert.deepEqual(v.rows.map((r) => [r.name, r.online, r.self]), [['box', true, true], ['gpu', true, false], ['nas', false, false]]);
  assert.deepEqual(v.rows[1].profiles.map((p) => [p.name, p.text, p.ok]), [['desk', '12 ms', true]]);
  assert.deepEqual([v.rows[1].voice.name, v.rows[1].voice.text], ['voice', 'No answer']);
  assert.match(v.rows[2].seen, /^last seen /);
  assert.equal(v.rows[1].seen, '');
});

test('describe lists a speech server under its machine', () => {
  const v = describe({ tailscale: 'ok', machines: [{ name: 'gpu', online: true, os: 'linux', profiles: [], speak: { address: 'gpu:8880', answers: true, answers_ms: 4 } }] });
  assert.deepEqual([v.rows[0].speak.name, v.rows[0].speak.address, v.rows[0].speak.ok], ['speech', 'gpu:8880', true]);
});

test('tailscale absent or off is one line with the fix, and no rows', () => {
  const line = 'Tailscale is not on this box. Install Tailscale, then open Machines again.';
  const v = describe({ tailscale: 'absent', machines: [], line });
  assert.equal(v.line, line);
  assert.deepEqual(v.rows, []);
  assert.match(describe(null).line, /^The machines are not known\. Reconnect to the server, then open Machines again\.$/);
});

test('a machine with no profile says so, and with unknown profiles it does not claim that', () => {
  const list = document.createElement('ul');
  paintMachines(list, describe(REPLY));
  const box = list.children[0];
  const none = box.children[1].children[0];
  assert.equal(none.textContent, NO_PROFILE);
  paintMachines(list, describe({ ...REPLY, profiles_line: 'The agent profiles are not known. Check that daisugi runs, then open Machines again.' }));
  assert.equal(list.children[0].children[1].children[0].textContent, 'Profiles not known.');
});

test('a profile whose key is not set says so; one that needs no key shows nothing extra', () => {
  const list = document.createElement('ul');
  paintMachines(list, describe(REPLY));
  const texts = (li) => JSON.stringify(li);
  assert.match(texts(list.children[2]), new RegExp(KEY_NOT_SET));
  assert.doesNotMatch(texts(list.children[1]), new RegExp(KEY_NOT_SET));
});

test('the panel has no control that changes anything', () => {
  const html = readFileSync(new URL('../index.html', import.meta.url), 'utf8');
  const panel = html.slice(html.indexOf('id="machines"'), html.indexOf('</section>', html.indexOf('id="machines"')));
  assert.deepEqual([...panel.matchAll(/<(button|input|select|form|textarea)\b/g)].map((m) => m[1]), ['button']);
  assert.match(panel, /id="machines-close"/);
});

function mount(rpc) {
  reset();
  const timers = [];
  const d = {
    el: element('machines'), list: document.createElement('ul'), line: document.createElement('p'), note: document.createElement('p'),
    close: element('machines-close'), rpc, connected: () => true, keys: () => 'rail',
    later: (fn, ms) => { timers.push({ fn, ms }); return timers.length - 1; }, cancel: (id) => { if (timers[id]) timers[id].fn = null; },
  };
  return { d, timers, up: mountMachines(d) };
}

test('opening the panel reads the verb, draws it, and reads again on a timer; closing stops it', async () => {
  const asked = [];
  const { d, timers, up } = mount(async (cmd) => { asked.push(cmd); return REPLY; });
  up.open();
  assert.equal(d.el.hidden, false);
  await up.read();
  assert.deepEqual(asked.slice(0, 1), ['floor.machines']);
  assert.equal(d.list.children.length, 3);
  assert.equal(d.line.hidden, true);
  assert.equal(timers[timers.length - 1].ms, MACHINES_MS);
  up.close();
  assert.equal(d.el.hidden, true);
  assert.equal(timers[timers.length - 1].fn, null);
});

test('a refusal or a dead socket says the machines are not known', async () => {
  const { d, up } = mount(async () => { throw new Error('closed'); });
  up.open();
  await up.read();
  assert.match(d.line.textContent, /Reconnect to the server/);
  assert.equal(d.line.hidden, false);
});

test('Esc closes the panel except while the keys are in a window; the x closes it', async () => {
  const { d, up } = mount(async () => REPLY);
  up.open();
  d.keys = () => 'window';
  document.dispatchEvent({ type: 'keydown', key: 'Escape' });
  assert.equal(up.isOpen(), true);
  d.keys = () => 'rail';
  document.dispatchEvent({ type: 'keydown', key: 'Escape' });
  assert.equal(up.isOpen(), false);
  up.open();
  d.close.dispatchEvent({ type: 'click' });
  assert.equal(up.isOpen(), false);
});

// The allotment block: who holds each GPU, who waits, and when it is next
// free. STATUS is the shape of an allotment.status result.
const STATUS = {
  epoch: 3,
  cards: [{
    host: 'box', gpu: '0', vram_total_mb: 10000, vram_free_mb: 0,
    loaded: [{ model: 'granite4.2:8b', vram_mb: 7088 }, { model: 'stray', vram_mb: 900 }],
    resident_source: 'observed',
    unleased: [{ model: 'stray', vram_mb: 900 }],
    leases: [{ token: 7, owner: 'pane:w1:p12', holder: 'bench-x', band: 'lead', state: 'held', yield: 'hold', estimate_s: 2400, held_s: 1260, remaining_s: 40 }],
    queue: [
      { seq: 9, owner: 'local:pando', holder: 'follower', band: 'scavenger', position: 1, wait_s: 180, bucket: 5 },
      { seq: 8, owner: 'pane:w1:p9', holder: 'garden-distill', band: 'idle', position: 2, wait_s: 2460, bucket: 4 },
    ],
    next_release_s: 1140, next_release_why: 'declared',
  }],
};

test('a time reads in the largest unit that fits', () => {
  assert.equal(durText(0), '0 s');
  assert.equal(durText(45), '45 s');
  assert.equal(durText(180), '3 min');
  assert.equal(durText(1140), '19 min');
  assert.equal(durText(7200), '2 h');
  assert.equal(durText(9540), '2 h 39 min');
  assert.equal(durText(-5), '0 s');
  assert.equal(durText('soon'), '0 s');
});

test('the allotment block names the card, each holder, each waiter in order, and the next release', () => {
  const v = describeAllotment(STATUS);
  assert.equal(v.cards.length, 1);
  const c = v.cards[0];
  assert.equal(c.head, 'box gpu 0 · 9.8 GB · loaded granite4.2:8b, stray (observed)');
  assert.deepEqual(c.lines.map((l) => l.text), [
    'Held · lead · pane:w1:p12 · bench-x · 21 min of 40 min declared, hold',
    'Waiting 1 · scavenger · local:pando · follower · 3 min',
    'Waiting 2 · idle · pane:w1:p9 · garden-distill · 41 min',
    'Loaded with no lease: stray',
    'Next release: in about 19 min (declared)',
  ]);
});

test('a lease that was asked to yield shows its grace, and a floored waiter says so', () => {
  const v = describeAllotment({ cards: [{ host: 'box', gpu: '0', vram_total_mb: 6144, loaded: [], resident_source: 'reported',
    leases: [{ owner: 'local:pando', holder: 'follower', band: 'scavenger', state: 'yielding', held_s: 45, grace_s: 25 }],
    queue: [{ owner: 'local:x', holder: '', band: 'scavenger', position: 1, wait_s: 7300, floored: true }],
    next_release_s: 25, next_release_why: 'yield' }] });
  assert.equal(v.cards[0].head, 'box gpu 0 · 6.0 GB · nothing loaded (reported)');
  assert.deepEqual(v.cards[0].lines.map((l) => [l.text, l.down]), [
    ['Yielding · scavenger · local:pando · follower · held 45 s, 25 s of grace left', true],
    ['Waiting 1 · scavenger · local:x · 2 h 1 min, has the floor', false],
    ['Next release: in about 25 s (end of a grace)', false],
  ]);
});

test('an empty card says no lease, and a next release that is not known says so', () => {
  const v = describeAllotment({ cards: [{ host: 'box', gpu: '0', vram_total_mb: 10000, loaded: [], leases: [], queue: [], next_release_s: null }] });
  assert.deepEqual(v.cards[0].lines.map((l) => l.text), [NO_LEASE]);
  const held = describeAllotment({ cards: [{ host: 'box', gpu: '0', vram_total_mb: 10000, loaded: [], queue: [],
    leases: [{ owner: 'local', holder: 'bench', band: 'lead', state: 'held', held_s: 600 }], next_release_s: null }] });
  assert.deepEqual(held.cards[0].lines.map((l) => l.text), ['Held · lead · local · bench · 10 min', 'Next release: not known']);
  const turn = describeAllotment({ cards: [{ host: 'box', gpu: '0', vram_total_mb: 10000, loaded: [], leases: [{ owner: 'local', holder: 'a', band: 'lead', state: 'held', held_s: 600 }],
    queue: [{ owner: 'local:b', holder: 'b', band: 'lead', position: 1, wait_s: 5 }], next_release_s: 1200, next_release_why: 'max_hold' }] });
  assert.equal(turn.cards[0].lines.at(-1).text, 'Next release: in about 20 min (max hold)');
});

test('a server with no ledger, a refusal and a reply of another shape draw nothing; notes are kept', () => {
  assert.deepEqual(describeAllotment(null), { cards: [], notes: [] });
  assert.deepEqual(describeAllotment(REPLY), { cards: [], notes: [] });
  assert.deepEqual(describeAllotment({ refused: { code: 'not_arbiter', message: 'm' }, cards: [] }), { cards: [], notes: [] });
  const v = describeAllotment({ cards: [], notes: ['the arbiter runs the default policy with no card: x.'] });
  assert.deepEqual(v, { cards: [], notes: ['the arbiter runs the default policy with no card: x.'] });
});

test('the block is drawn under the machines as text, never as markup', () => {
  const list = document.createElement('ul');
  paintMachines(list, describe(REPLY));
  const evil = structuredClone(STATUS);
  evil.cards[0].leases[0].holder = '<img src=x onerror=alert(1)>';
  paintAllotment(list, describeAllotment(evil));
  assert.equal(list.children.length, 4);
  const card = list.children[3];
  assert.equal(card.children[0].textContent, 'box gpu 0 · 9.8 GB · loaded granite4.2:8b, stray (observed)');
  assert.equal(card.children[1].children.length, 5);
  assert.match(card.children[1].children[0].textContent, /<img src=x onerror=alert\(1\)>/);
  // Painting again replaces the block; it does not stack a second one.
  paintMachines(list, describe(REPLY));
  paintAllotment(list, describeAllotment(STATUS));
  assert.equal(list.children.length, 4);
});

test('an open panel reads the ledger with the machines, and a server that lacks the verb changes nothing', async () => {
  const asked = [];
  const { d, up } = mount(async (cmd) => { asked.push(cmd); return cmd === 'allotment.status' ? STATUS : REPLY; });
  up.open();
  await up.read();
  assert.deepEqual(asked.slice(0, 2), ['floor.machines', 'allotment.status']);
  assert.equal(d.list.children.length, 4);
  up.close();
  const old = mount(async (cmd) => { if (cmd === 'allotment.status') throw new Error('no command "allotment.status"'); return REPLY; });
  old.up.open();
  await old.up.read();
  assert.equal(old.d.list.children.length, 3);
  assert.equal(old.d.line.hidden, true);
});
