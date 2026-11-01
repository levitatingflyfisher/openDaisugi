import test from 'node:test';
import assert from 'node:assert/strict';
import { reset, element, TOKEN, freshApp, lastSocket, liveTimers } from './browser-stub.mjs';
import { endedMessage, ENDED_CLEAR_MS } from '../floor.js';
import { readFileSync } from 'node:fs';
import { foldLine } from '../dock.js';

// The whole page at phone size: the overview is home, an agent's sheet
// slides in over it and never hides it, the sheet goes back, and an agent
// that ends under its sheet takes the owner home with the line that says so.

function p(id, state, ask) {
  return { id, label: id, state, harness: 'claude', cwd: '/w/' + id, ts: 1, ask };
}

const PANES = [p('a', 'working'), p('b', 'blocked', { id: 't1', summary: 'ls', tier: 'undoable' }), p('c', 'idle'),
  { ...p('h', 'idle'), kind: 'headless', harness: 'sprig' }];
const settle = () => new Promise((r) => setImmediate(r));
const route = () => global.window.dispatchEvent(new global.CustomEvent('coppice:route'));

async function boot(width, height) {
  reset();
  global.window.innerWidth = width;
  global.window.innerHeight = height;
  global.localStorage.setItem('coppice.token', TOKEN);
  global.location.hash = '#/roster';
  await freshApp();
  const ws = lastSocket();
  const sent = [];
  // An agent with no transcript opens on its screen: the sheet's first ask,
  // for the transcript, is refused.
  ws.send = (data) => {
    const m = JSON.parse(data);
    sent.push(m);
    if (m.cmd === 'pane.messages') {
      queueMicrotask(() => ws.fire('message', { data: JSON.stringify({ id: m.id, ok: false, error: { code: 'bad_request', message: m.pane + ' has no transcript to read. Its hook reported none.' } }) }));
    }
  };
  ws.simulateOpen();
  const list = sent.find((m) => m.cmd === 'pane.list');
  ws.fire('message', { data: JSON.stringify({ id: list.id, ok: true, result: { panes: PANES } }) });
  await settle();
  return { ws, sent };
}

test('a phone opens an agent as a sheet over the overview, which stays drawn', async () => {
  const { sent } = await boot(390, 844);
  assert.equal(element('screen-roster').hidden, false);
  assert.equal(element('needs').hidden, false, 'the queue that needs you is not at the top');
  assert.deepEqual(element('needs').querySelectorAll('.ask').map((li) => li.dataset.row), ['b']);
  const row = element('roster').querySelector('[data-row="a"]');
  row.dispatchEvent({ type: 'click' });
  assert.equal(global.location.hash, '#/pane/a');
  route();
  await settle();
  assert.equal(element('screen-pane').hidden, false);
  assert.equal(element('screen-roster').hidden, false, 'the sheet hid the overview');
  assert.equal(element('sheet-edge').hidden, false);
  assert.equal(element('back').hidden, true);
  const attach = sent.filter((m) => m.cmd === 'pane.attach').pop();
  assert.equal(attach.pane, 'a');
  assert.equal(attach.cols, undefined, 'the phone sized the pane');
});

test('the sheet goes back by stepping back when a tap opened it, and by replacing a cold link', async () => {
  await boot(390, 844);
  let backs = 0;
  global.history.back = () => {
    backs += 1;
    global.location.hash = '#/roster';
    route();
  };
  global.location.hash = '#/pane/a';
  route();
  await settle();
  element('sheet-edge').dispatchEvent({ type: 'click' });
  assert.equal(backs, 1, 'a sheet a tap opened did not step back');
  assert.equal(element('screen-pane').hidden, true);
  // A cold link: the page boots straight into the sheet.
  reset();
  global.window.innerWidth = 390;
  global.window.innerHeight = 844;
  global.localStorage.setItem('coppice.token', TOKEN);
  global.location.hash = '#/pane/b';
  await freshApp();
  backs = 0;
  element('sheet-back').dispatchEvent({ type: 'click' });
  assert.equal(backs, 0, 'a cold link stepped back off the page');
  assert.equal(global.location.hash, '#/roster');
  assert.equal(element('screen-pane').hidden, true);
  delete global.history.back;
});

test('an agent that ends under its sheet takes the owner home with Resume and Forget', async () => {
  const { ws } = await boot(390, 844);
  global.location.hash = '#/pane/a';
  route();
  await settle();
  ws.fire('message', { data: JSON.stringify({ event: 'state', pane: 'a', state: 'done', source: 'process' }) });
  await settle();
  assert.equal(global.location.hash, '#/roster');
  assert.match(element('status').textContent, /a ended/);
  const fixes = element('status-fix').querySelectorAll('button').map((b) => b.textContent);
  assert.deepEqual(fixes, ['Resume', 'Forget']);
});

// coppice:gone is what the pane screen sends when its agent ends. The
// page goes back to the overview, says the agent ended with its exit
// code once the ended list gives it, and gives the focus back to the row.
test('coppice:gone under an open sheet goes home with the exit code and the focus on the row', async () => {
  const { ws, sent } = await boot(390, 844);
  global.location.hash = '#/pane/a';
  route();
  await settle();
  let focused = null;
  const row = element('roster').querySelector('[data-row="a"]');
  row.focus = () => { focused = 'row a'; };
  global.window.dispatchEvent(new global.CustomEvent('coppice:gone', { detail: { pane: 'a', label: 'a' } }));
  await settle();
  assert.equal(global.location.hash, '#/roster');
  assert.equal(element('screen-pane').hidden, true);
  assert.equal(focused, 'row a', 'the focus did not go back to the row');
  const ended = sent.filter((m) => m.cmd === 'pane.list' && m.ended === true).pop();
  assert.ok(ended, 'the ended list was never read');
  ws.fire('message', { data: JSON.stringify({ id: ended.id, ok: true, result: { panes: [{ id: 'a', label: 'a', exit_code: 3, ended_at: 1 }] } }) });
  await settle();
  assert.equal(element('status').textContent, 'a ended (exit 3)');
  const fixes = element('status-fix').querySelectorAll('button').map((b) => b.textContent);
  assert.deepEqual(fixes, ['Resume', 'Forget']);
});

test('the Enter button sends the text and Enter in one request, and the keyboard Enter only types', async () => {
  const { ws, sent } = await boot(390, 844);
  global.location.hash = '#/pane/a';
  route();
  await settle();
  element('text').value = 'hello';
  element('compose').dispatchEvent({ type: 'submit', preventDefault() {} });
  await settle();
  element('text').value = 'go';
  element('send-enter').dispatchEvent({ type: 'click' });
  await settle();
  const first = sent.filter((m) => m.cmd === 'pane.send_text');
  assert.equal(first.length, 1, 'the second send went before the first was answered');
  ws.fire('message', { data: JSON.stringify({ id: first[0].id, ok: true, result: { sent: 5 } }) });
  await settle();
  const texts = sent.filter((m) => m.cmd === 'pane.send_text').map((m) => [m.text, m.enter]);
  assert.deepEqual(texts, [['hello', false], ['go', true]]);
  assert.equal(element('text').value, '', 'the field kept typed text');
});

test('a wide page covers the floor with the pane screen and keeps it drawn under', async () => {
  await boot(1200, 900);
  global.location.hash = '#/pane/a';
  route();
  await settle();
  assert.equal(element('screen-roster').hidden, false);
  assert.equal(element('sheet-edge').hidden, true);
});

test('a headless agent\'s sheet sends whole messages and hides the keys it cannot take', async () => {
  const { ws, sent } = await boot(390, 844);
  global.location.hash = '#/pane/h';
  route();
  await settle();
  assert.equal(element('keys-toggle').hidden, true, 'the key drawer shows for a headless agent');
  assert.equal(element('keys').hidden, true);
  assert.match(element('pane-note').textContent, /whole messages/);
  assert.equal(element('pane-note').hidden, false);
  element('text').value = 'tidy the docs';
  element('compose').dispatchEvent({ type: 'submit', preventDefault() {} });
  await settle();
  const first = sent.filter((m) => m.cmd === 'agent.prompt');
  assert.deepEqual(first.map((m) => [m.pane, m.text]), [['h', 'tidy the docs']]);
  ws.fire('message', { data: JSON.stringify({ id: first[0].id, ok: true, result: {} }) });
  await settle();
  element('text').value = 'and then stop';
  element('send-enter').dispatchEvent({ type: 'click' });
  await settle();
  assert.deepEqual(sent.filter((m) => m.cmd === 'agent.prompt').map((m) => m.text), ['tidy the docs', 'and then stop']);
  assert.equal(sent.filter((m) => m.cmd === 'pane.send_text' || m.cmd === 'pane.send_keys').length, 0, 'raw text reached a headless agent');
  // A pty agent's sheet keeps its keys and no note.
  global.location.hash = '#/pane/a';
  route();
  await settle();
  assert.equal(element('keys-toggle').hidden, false);
  assert.equal(element('pane-note').hidden, true);
});

test('an open sheet is a modal dialog over an inert overview, and the edge stays live', async () => {
  await boot(390, 844);
  let focused = null;
  element('sheet-back').focus = () => { focused = 'sheet-back'; };
  global.location.hash = '#/pane/a';
  route();
  await settle();
  const sheet = element('screen-pane');
  assert.equal(sheet.getAttribute('role'), 'dialog');
  assert.equal(sheet.getAttribute('aria-modal'), 'true');
  assert.equal(sheet.getAttribute('aria-labelledby'), 'pane-label');
  assert.equal(element('screen-roster').inert, true);
  assert.equal(element('bar').inert, true);
  assert.notEqual(element('sheet-edge').inert, true);
  assert.equal(focused, 'sheet-back');
  const row = element('roster').querySelector('[data-row="a"]');
  row.focus = () => { focused = 'row a'; };
  global.location.hash = '#/roster';
  route();
  await settle();
  assert.equal(element('screen-roster').inert, false);
  assert.equal(element('bar').inert, false);
  assert.equal(sheet.getAttribute('role'), null);
  assert.equal(focused, 'row a', 'the focus did not go back to the row');
});

test('a view open over the overview closes when a sheet slides in', async () => {
  await boot(390, 844);
  global.window.coppice.journal('');
  assert.equal(element('overlay').hidden, false, 'the journal did not open');
  global.location.hash = '#/pane/a';
  route();
  await settle();
  assert.equal(element('overlay').hidden, true, 'the view stayed open over the sheet');
  global.window.coppice.journal('a');
  assert.equal(element('overlay').hidden, false, 'the journal from the sheet did not open');
});

// Voice on a headless agent's sheet lands in its message field and is not
// sent: the owner reads it and sends it as one whole message.
test('voice text lands in a headless agent\'s message field and is not sent', async () => {
  global.navigator.mediaDevices = { getUserMedia: async () => ({ getTracks: () => [{ stop() {} }] }) };
  global.MediaRecorder = class {
    constructor() { this.mimeType = 'audio/webm'; this.l = {}; }
    addEventListener(name, fn) { this.l[name] = fn; }
    start() {}
    stop() {
      queueMicrotask(() => {
        if (this.l.dataavailable) this.l.dataavailable({ data: new Blob(['clip']) });
        if (this.l.stop) this.l.stop();
      });
    }
  };
  const { sent } = await boot(390, 844);
  const api = global.window.coppice.api;
  global.window.coppice.api = async (path, options) => (String(path).startsWith('/api/voice/transcribe')
    ? { text: 'tidy the docs' }
    : api(path, options));
  global.location.hash = '#/pane/h';
  route();
  await settle();
  element('text').value = '';
  element('record').dispatchEvent({ type: 'click' });
  await settle();
  element('record').dispatchEvent({ type: 'click' });
  await settle();
  await settle();
  assert.equal(element('text').value, 'tidy the docs');
  assert.equal(sent.filter((m) => ['agent.prompt', 'pane.send_text', 'pane.send_keys'].includes(m.cmd)).length, 0,
    'voice text was sent before the owner sent it');
  delete global.MediaRecorder;
  delete global.navigator.mediaDevices;
});

// The status line honors a timed clear: a good exit's ended line goes
// after ENDED_CLEAR_MS, a bad exit's stays, and a later line is never
// cleared by an older timer.
test('a good exit\'s ended line on the status line clears after its time, a bad one stays', async () => {
  await boot(390, 844);
  const status = global.window.coppice.status;
  const timed = () => liveTimers().filter((t) => t.ms === ENDED_CLEAR_MS);
  const before = timed().length;
  status(endedMessage('w1:p1', 'fine', 0));
  assert.equal(element('status').textContent, 'fine ended (exit 0)');
  const mine = timed().slice(before);
  assert.equal(mine.length, 1, 'no timer for a good exit');
  mine[0].fn();
  assert.equal(element('status').textContent, '');
  const n = timed().length;
  status(endedMessage('w1:p1', 'bad', 3));
  assert.equal(timed().length, n, 'a bad exit set a timer');
  status(endedMessage('w1:p1', 'fine', 0));
  const older = timed().slice(-1)[0];
  status('Allowed.');
  older.fn();
  assert.equal(element('status').textContent, 'Allowed.', 'an old timer cleared a newer line');
});

// The phone's home with the chat. From the top: the facts line, the cards
// that need you, the agents fold, the chat. The chat bar is docked at the
// bottom. On a wide page the bar sits at the foot of the rail, above
// Recent, and no chat shows there yet.

const html = readFileSync(new URL('../index.html', import.meta.url), 'utf8');
const css = readFileSync(new URL('../app.css', import.meta.url), 'utf8');

test('home reads from the top: facts, the cards that need you, the agents fold, the chat, then the bar above Recent', () => {
  const at = (id) => {
    const i = html.indexOf('id="' + id + '"');
    assert.ok(i >= 0, id + ' is not in index.html');
    return i;
  };
  assert.ok(at('facts') < at('needs'));
  assert.ok(at('needs') < at('agents-fold'));
  assert.ok(at('agents-fold') < at('roster'));
  assert.ok(at('roster') < at('chat'));
  assert.ok(at('chat') < at('tell'));
  assert.ok(at('tell') < at('recent'), 'the bar is not above Recent');
  // The bar says who it sends to before the page knows the steward pane.
  assert.match(html, /<input id="tell-text"[^>]*placeholder="To the steward"/);
  assert.match(html, /<button id="tell-send" type="submit">Send to the steward<\/button>/);
});

test('the chat bar is docked at the bottom of a phone, above the keyboard, and the chat is on a phone only', () => {
  assert.match(css, /body\.phone #tell \{[^}]*position: fixed;[^}]*bottom: var\(--kb, 0px\)/);
  assert.match(css, /body:not\(\.phone\) #chat, body:not\(\.phone\) #agents-fold \{ display: none; \}/);
  // The facts line shows on a phone.
  assert.doesNotMatch(css, /body\.phone #facts \{ display: none; \}/);
});

test('the fold line counts the agents and their projects', () => {
  assert.equal(foldLine([]), 'No agents yet');
  assert.equal(foldLine([{ id: 'a', cwd: '/x' }]), '1 agent · 1 project');
  assert.equal(foldLine([{ id: 'a', cwd: '/x' }, { id: 'b', cwd: '/y' }, { id: 'c', cwd: '/y' }, { id: 'd', cwd: '/y', closed: true }]), '3 agents · 2 projects');
  // The steward's scratch directory is no project.
  assert.equal(foldLine([{ id: 'a', cwd: '/x' }, { id: 'f', cwd: '/state/steward' }], 'f'), '2 agents · 1 project');
  // Two folders of one venture are one project, as the rail groups them.
  assert.equal(foldLine([{ id: 'a', cwd: '/w/lead-acme', venture_dir: '/w/lead-acme' }, { id: 'b', cwd: '/w/lead-acme/src', venture_dir: '/w/lead-acme' }]), '2 agents · 1 project');
});

test('the chat chips are 44 px tall to tap, and the minimap does not draw on a phone', () => {
  assert.match(css, /button\.chip-agent \{[^}]*min-height: 44px;/);
  assert.match(css, /body\.phone #minimap-frame \{ display: none; \}/);
  assert.match(html, /<label for="tell-text">Tell the steward<\/label>/);
  assert.doesNotMatch(html, /[Pp]lumbing/);
});

test('words typed in a sheet say which agent they went to, and opening a sheet clears an older line', async () => {
  const { ws, sent } = await boot(390, 844);
  global.window.coppice.status('Sent to steward.');
  global.location.hash = '#/pane/a';
  route();
  await settle();
  assert.equal(element('status').textContent, '', 'the old line stayed over the sheet');
  const attach = sent.filter((m) => m.cmd === 'pane.attach').pop();
  ws.fire('message', { data: JSON.stringify({ id: attach.id, ok: true, result: {} }) });
  await settle();
  element('text').value = 'ls';
  element('send-enter').dispatchEvent({ type: 'click' });
  await settle();
  const send = sent.filter((m) => m.pane === 'a' && m.cmd !== 'pane.attach' && m.cmd !== 'pane.detach').pop();
  assert.ok(send, 'nothing was sent');
  ws.fire('message', { data: JSON.stringify({ id: send.id, ok: true, result: {} }) });
  await settle();
  await settle();
  assert.equal(element('status').textContent, 'Sent to a.');
});

test('a phone folds the agents shut, and a tap opens the fold in place', async () => {
  await boot(390, 844);
  const fold = element('agents-fold');
  assert.match(fold.textContent, /4 agents · 4 projects/);
  assert.equal(fold.getAttribute('aria-expanded'), 'false');
  assert.equal(element('rail').getAttribute('data-fold'), 'shut');
  fold.dispatchEvent({ type: 'click' });
  assert.equal(fold.getAttribute('aria-expanded'), 'true');
  assert.equal(element('rail').getAttribute('data-fold'), 'open');
});

// chatBoot boots a phone and answers its first floor.chat read.
async function chatBoot(messages) {
  const b = await boot(390, 844);
  await settle();
  await settle();
  const read = b.sent.filter((m) => m.cmd === 'floor.chat').pop();
  assert.ok(read, 'the phone never read the chat');
  b.ws.fire('message', { data: JSON.stringify({ id: read.id, ok: true, result: { messages, more: false } }) });
  await settle();
  return b;
}

test('a phone subscribes to messages, reads the chat, and reads it again on a messages event for the chat', async () => {
  const { ws, sent } = await chatBoot([{ id: 'c1', at: 1, role: 'owner', text: 'hi', pane: 'f' }]);
  assert.ok(sent.some((m) => m.cmd === 'events.subscribe' && Array.isArray(m.kinds) && m.kinds.includes('messages')), 'no subscribe to messages');
  assert.match(element('chat-list').textContent, /you.*hi/);
  const before = sent.filter((m) => m.cmd === 'floor.chat').length;
  ws.fire('message', { data: JSON.stringify({ event: 'messages', pane: 'f', chat: true, ts: 2 }) });
  await settle();
  await settle();
  assert.equal(sent.filter((m) => m.cmd === 'floor.chat').length, before + 1);
});

test('a chip in a steward message opens that agent\'s sheet over home, and the sheet goes back', async () => {
  await chatBoot([{ id: 'a1', at: 1, role: 'agent', text: 'Started a on the parser.', pane: 'f' }]);
  const chip = element('chat-list').querySelector('.chip-agent');
  assert.ok(chip, 'no chip in the reply');
  chip.dispatchEvent({ type: 'click', preventDefault() {} });
  assert.equal(global.location.hash, '#/pane/a');
  route();
  await settle();
  assert.equal(element('screen-pane').hidden, false);
  assert.equal(element('screen-roster').hidden, false, 'the sheet hid home');
  element('sheet-edge').dispatchEvent({ type: 'click' });
  assert.equal(global.location.hash, '#/roster');
});

test('a sentence sent from the bar shows in the chat at once, then as sent, and nothing of it is stored', async () => {
  const { ws, sent } = await chatBoot([]);
  const stored = [];
  const real = global.localStorage.setItem;
  global.localStorage.setItem = (k, v) => { stored.push(String(k) + '=' + String(v)); real(k, v); };
  try {
    element('tell-text').value = 'SECRET check the parser';
    element('tell').dispatchEvent({ type: 'submit', preventDefault() {} });
    await settle();
    assert.match(element('chat-list').textContent, /sending.*SECRET check the parser/);
    const talk = sent.filter((m) => m.cmd === 'floor.talk').pop();
    assert.equal(talk.text, 'SECRET check the parser');
    ws.fire('message', { data: JSON.stringify({ id: talk.id, ok: true, result: { pane: 'f', label: 'steward', queued: 1 } }) });
    await settle();
    await settle();
    assert.match(element('chat-list').textContent, /sent.*SECRET check the parser/);
  } finally {
    global.localStorage.setItem = real;
  }
  assert.ok(!stored.some((s) => /SECRET/.test(s)), 'chat text was stored: ' + stored.join(' | '));
});

test('a wide page reads no chat', async () => {
  const { sent } = await boot(1440, 900);
  await settle();
  await settle();
  assert.equal(sent.filter((m) => m.cmd === 'floor.chat').length, 0);
});

test('the phone home is one page that scrolls: no box on it scrolls on its own or holds the page still', async () => {
  const { readFileSync } = await import('node:fs');
  const css = readFileSync(new URL('../app.css', import.meta.url), 'utf8');
  const app = readFileSync(new URL('../app.js', import.meta.url), 'utf8');
  // The old one-screen home held the page still and gave each area its own
  // box: a card that grew could leave the rest out of reach.
  assert.doesNotMatch(css, /body\.phone:has\(#screen-roster:not\(\[hidden\]\)\)[^{]*\{[^}]*overflow: hidden/, 'the home holds the page still');
  assert.doesNotMatch(css, /body\.phone:has\(#screen-roster[^{]*\{[^}]*overflow-y: auto/, 'an area of the home scrolls on its own');
  for (const sel of ['#rail', '#needs', '#envelopes', '#quiet', '#recent', '#view-list', '#agents', '#chat']) {
    assert.match(css, new RegExp('body\\.phone ' + sel.replace('#', '#') + '[,\\s][^{]*\\{[^}]*max-height: none; overflow: visible'), sel + ' is a box of its own on the phone');
  }
  assert.match(app, /scroller: \(\) => null,/, 'the chat scrolls in a box of its own');
  // A scroll to a line keeps it clear of the bar and the chat bar.
  assert.match(css, /html:has\(body\.phone\) \{[^}]*scroll-padding-bottom/);
  assert.match(css, /#envelopes:not\(\[hidden\]\) ~ #quiet \{ display: none; \}/, 'Nothing needs you shows beside a waiting card');
  // Approve stays in sight above the chat bar while a long card scrolls.
  assert.match(css, /body\.phone #envelopes \.card\.envelope \.envelope-actions \{[^}]*bottom: calc\(var\(--tell-h\)/);
});

test('on a phone the circles row has room for a finger, and the bar and its buttons are compact', () => {
  const css = readFileSync(new URL('../app.css', import.meta.url), 'utf8');
  const h = css.match(/body\.phone #strip \{[^}]*height: (\d+)px/);
  assert.ok(h && Number(h[1]) >= 72, 'the circles row is a sliver');
  assert.match(css, /body\.phone #bar button \{[^}]*min-height: 40px/);
  assert.match(css, /body\.phone #queue-head \{ display: none; \}/, 'the queue repeats the facts line');
});
