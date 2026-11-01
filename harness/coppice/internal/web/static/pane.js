import { applyFrame, gridToText, drawGrid, measureAdvance, lastContentRow } from './grid.js';
import { stateChip } from './chips.js';
import { mountRecord } from './record.js';
import { cellFor, scrollFollow, fitFor } from './windows.js';
import { READING_FIRST } from './dock.js';
import { ventureOf, toLine, toShort, narrow } from './rail.js';
import { mountChat, CHAT_LIMIT, READING_WHO } from './chat.js';
import { createQueue } from './attachq.js';
import { segments, wardenMark, light, details, stackBarEl, wardenMarkEls, detailsBox, modeDone, modelDone, routeDone, moveLine, moveDone } from './stackbar.js';

// One agent on its own: on a phone, the sheet that slides in over the
// overview; on a wider page, the screen a link to a pane opens.
//
// On a phone, an agent whose transcript the server reads opens on the
// reading view: the conversation as messages, wrapped to the phone, with
// `From the transcript.` and a Screen button above it (READING_FIRST in
// dock.js turns that off). Screen shows the live canvas. The reading view
// does not attach, so no frames stream to a phone that does not draw them;
// the compose bar, the ask bar and the trust bar work the same over it.
//
// The phone asks the server to fit the agent to the sheet (pane.attach
// with fit). The server resizes only when no other client is attached,
// because the same pane may be open in the operator's terminal, and puts
// the old size back when the sheet detaches. The reply's fitted says which
// happened. A wider page never fits: it watches at the size the agent has.
// The text is drawn at a readable cell, at least 7 px wide, and a terminal
// wider than the body scrolls sideways.
//
// The bottom bar types to the agent. The keyboard's own Enter types the
// text into the agent's input and does not press Enter, so the owner can
// read it there first. The Enter button types the text, if any, and
// presses Enter, in one request. The key drawer sends the keys a phone
// keyboard lacks.

// KEYS are the drawer's keys: the name the server knows, the word on the
// button, and what it does.
export const KEYS = [
  { key: 'esc', label: 'Esc', title: 'Escape' },
  { key: 'tab', label: 'Tab', title: 'Tab' },
  { key: 'left', label: '←', title: 'Left arrow' },
  { key: 'up', label: '↑', title: 'Up arrow' },
  { key: 'down', label: '↓', title: 'Down arrow' },
  { key: 'right', label: '→', title: 'Right arrow' },
  { key: 'ctrl+c', label: 'ctrl-c', title: 'Control C: stop what the agent runs' },
  { key: 'enter', label: 'Enter', title: 'Enter' },
];

// attachCommand attaches pane. fit, when given, is {cols, rows}: the size
// the phone asks the agent to take while no one else is attached.
export function attachCommand(pane, fit) {
  const req = { cmd: 'pane.attach', pane: pane.id };
  if (fit) req.fit = { cols: fit.cols, rows: fit.rows };
  return req;
}

// messagesCommand reads the transcript of pane, to learn whether it has
// one and to fill the reading view.
export function messagesCommand(pane) {
  return { cmd: 'pane.messages', pane: pane.id, limit: CHAT_LIMIT };
}

// READING_LINE and SCREEN_LINE head the reading view and the screen of an
// agent with a transcript. FIT_ALONE and FIT_SHARED say what pane.attach's
// fitted answered.
export const READING_LINE = 'From the transcript.';
export const SCREEN_LINE = 'Live screen.';
export const FIT_ALONE = 'Sized to this phone.';
export const FIT_SHARED = 'Not resized: open elsewhere, or sized by hand.';

// fitLine is the sheet line for a reply's fitted: true is alone, false is
// shared, and anything else, a reply with no fit, says nothing.
export function fitLine(fitted) {
  if (fitted === true) return FIT_ALONE;
  if (fitted === false) return FIT_SHARED;
  return '';
}

// barFor is the line above the agent and the button beside it. In the
// reading view it is the transcript line and Screen. On the screen it is
// the fit line, or the screen line for an agent with a transcript, and
// Messages for that agent. Before the view is known it is empty.
export function barFor({ view, transcript, fitted }) {
  if (view === 'reading') return { line: READING_LINE, toggle: 'Screen' };
  if (view !== 'screen') return { line: '', toggle: '' };
  return { line: fitLine(fitted) || (transcript ? SCREEN_LINE : ''), toggle: transcript ? 'Messages' : '' };
}

// viewFor is the view a sheet opens on: the reading view for an agent with
// a transcript on a phone when readingFirst is on, else the screen.
export function viewFor({ phone, readingFirst, transcript }) {
  return phone && readingFirst && transcript ? 'reading' : 'screen';
}

// typeCommand types text into the agent's input with no Enter.
export function typeCommand(pane, text) {
  return { cmd: 'pane.send_text', pane: pane.id, text, enter: false };
}

// enterCommand types text, which may be empty, and presses Enter.
export function enterCommand(pane, text) {
  return { cmd: 'pane.send_text', pane: pane.id, text, enter: true };
}

// HEADLESS_NOTE is what a headless agent's sheet and window say: it has
// no terminal to type into, so it takes whole messages.
export const HEADLESS_NOTE = 'This agent takes whole messages. Type below and press Enter.';

// isHeadless is true for a row whose agent runs headless, through its
// adapter. Raw text and keys would reach its stdin or be refused, and
// would skip the rule that typed text never answers an ask.
export function isHeadless(row) {
  return Boolean(row) && row.kind === 'headless';
}

// typeFor is what the keyboard's Enter in the bar sends for row: typed
// text with no Enter, or for a headless agent the whole message. It is
// null when there is nothing to send.
export function typeFor(row, text) {
  if (!text) return null;
  return isHeadless(row) ? { cmd: 'agent.prompt', pane: row.id, text } : typeCommand(row, text);
}

// enterFor is what the Enter button sends for row: the text and Enter in
// one request, a bare Enter with no text, or for a headless agent the
// whole message, and nothing when it is empty.
export function enterFor(row, text) {
  if (isHeadless(row)) return text ? { cmd: 'agent.prompt', pane: row.id, text } : null;
  return enterCommand(row, text);
}

export function keysCommand(pane, key) {
  return { cmd: 'pane.send_keys', pane: pane.id, keys: [key] };
}

// stateOf reads the state off a coppice-server object. Both shapes that
// carry one are flat and use the same field names: a pane.list row and a
// state event both put state, source, harness, ts, and ask straight on the
// object, not nested under a wrapper. Read the nested shape here and
// st.state is undefined for every pane, the whole roster paints unknown,
// and Allow and Deny never appears on the pane the operator just tapped.
export function stateOf(row) {
  if (!row) return { state: 'unknown', source: '', harness: 'unknown', ts: 0, ask: null };
  return {
    state: row.state || 'unknown',
    source: row.source || '',
    harness: row.harness || 'unknown',
    ts: row.ts || 0,
    ask: row.ask || null,
    detail: row.detail || '',
  };
}

// TRUST_RULE is the manifest rule that sees Claude Code's folder trust
// screen. The server names it in a state's detail.
const TRUST_RULE = 'rule=coppice_first_run_trust ';

// trustFor is true when st shows Claude's folder trust screen and no ask.
export function trustFor(st) {
  return Boolean(st) && st.state === 'blocked' && !st.ask && String(st.detail || '').includes(TRUST_RULE);
}

// TRUST_TEXT is the line above the two trust answers.
export const TRUST_TEXT = 'Claude asks to trust this folder.';

// TRUST_YES and TRUST_NO are the two trust answers. Not now presses Esc,
// which ends Claude, and its title says so.
export const TRUST_YES = { label: 'Trust this folder', title: 'Choose "Yes, I trust this folder" on Claude\'s screen.' };
export const TRUST_NO = { label: 'Not now', title: 'Press Esc on Claude\'s screen. This ends Claude.' };

// trustCommand answers the trust screen of pane: yes trusts the folder,
// and no is not now.
export function trustCommand(pane, yes) {
  return { cmd: 'pane.trust', pane, trust: Boolean(yes) };
}

// trustDone is what the page says once an answer went.
export function trustDone(yes) {
  return yes ? 'Trusted the folder. Claude starts.' : 'Not now. Claude ends.';
}

// queuedLine is what the page says when the server queued a prompt until
// the agent is ready, or '' when it sent it at once.
export function queuedLine(res) {
  if (!res || !res.note) return '';
  const note = String(res.note);
  return note.charAt(0).toUpperCase() + note.slice(1) + '. It goes by itself.';
}

// QUESTION_REFUSAL is in the server's refusal of a prompt to a pane that
// waits on a question on its screen. The server adds the fix after it.
export const QUESTION_REFUSAL = ' is waiting on a question on its screen. Answer it first';

// questionMessage is the refusal as a message with a fix: a button that
// shows the pane and its question.
export function questionMessage(text, pane) {
  return { text: String(text || ''), actions: [{ kind: 'open', label: 'Show the question', pane }] };
}

// isQuestionRefusal is true for the server's refusal of a prompt to a
// pane that waits on a question.
export function isQuestionRefusal(e) {
  return Boolean(e) && typeof e.message === 'string' && e.message.includes(QUESTION_REFUSAL);
}

// needsYou is true for a pane the operator must answer now: a blocked
// pane whose ask no steward holds.
export function needsYou(row) {
  if (!row) return false;
  const st = stateOf(row).state;
  if (st === 'blocked') return !row.held;
  return st === 'idle' && askOpen(row);
}

// answeredAsks holds the questions the owner answered from a card, as
// "pane|line". A card for one is gone until the agent asks something else.
const answeredAsks = new Set();

// askKey names one question of one agent.
const askKey = (row) => String(row.id) + '|' + String(row.last_ask !== undefined ? row.last_ask : row.lastAsk);

// askOpen is true for a row whose agent is idle on a question the owner has
// not answered. It reads a pane.list row (last_ask) or a roster row (lastAsk).
export function askOpen(row) {
  const line = row.last_ask !== undefined ? row.last_ask : row.lastAsk;
  return typeof line === 'string' && line !== '' && !answeredAsks.has(askKey(row));
}

// forgetAnswered lets an agent's answered questions count again: it went to
// work, so the next question it asks is a new one even in the same words.
export function forgetAnswered(id) {
  const prefix = String(id) + '|';
  for (const k of Array.from(answeredAsks)) if (k.startsWith(prefix)) answeredAsks.delete(k);
}

// markAnswered takes the question of row out of the owner's queue.
export function markAnswered(row) {
  answeredAsks.add(askKey(row));
}

// waitedText is how long a hold has lasted, in the coarsest unit that is
// not zero.
function waitedText(seconds) {
  const s = Math.max(0, Math.floor(seconds));
  if (s < 60) return s + 's';
  if (s < 3600) return Math.floor(s / 60) + 'm';
  return Math.floor(s / 3600) + 'h';
}

// heldLine is the line a held ask shows: the task whose steward hears it,
// and how long it has waited there when the hold says when it began.
export function heldLine(held, nowSeconds) {
  const task = (held && (held.task_label || held.task)) || 'a task';
  const line = 'waiting on ' + task + "'s steward";
  if (!held || typeof held.since !== 'number') return line;
  return line + ' · ' + waitedText(nowSeconds - held.since);
}

// askFor decides what the Allow and Deny box shows. Pure, so the decision
// the operator depends on is testable against a real pane.list row rather
// than only through the DOM.
export function askFor(st) {
  if (st.state !== 'blocked' || !st.ask) return { visible: false, summary: '', askId: '', tier: 'permanent', held: false };
  return {
    visible: true,
    summary: st.ask.summary || st.ask.tool || 'blocked',
    askId: st.ask.id || '',
    tier: tierOf(st.ask),
    held: st.ask.holder === 'harness',
  };
}

// HELD_BY_HARNESS is what an ask a harness holds itself says above Deny
// and Allow. The warden has no file for such an ask, so the page answers it
// through coppice-server with agent.allow or agent.deny, as the operator.
export const HELD_BY_HARNESS = 'The harness holds this ask itself. Deny or allow here, and coppice-server answers it.';

// heldTierLine is the tier line of an ask a harness holds: where the
// answer goes, then the same tier rule every ask has.
export function heldTierLine(tier, name) {
  return HELD_BY_HARNESS + ' ' + tierLine(tier, name);
}

// heldAnswer is the request that answers an ask a harness holds: the verb
// and its fields. A permanent allow carries the typed pane name as
// confirm, as the server asks.
export function heldAnswer(pane, askId, decision, confirm) {
  const fields = { pane, ask: askId, reason: decision === 'allow' ? 'allowed from the phone' : 'denied from the phone' };
  if (confirm) fields.confirm = confirm;
  return { cmd: decision === 'allow' ? 'agent.allow' : 'agent.deny', fields };
}

// tierOf is 'undoable' only when the ask says so. A missing or unknown
// tier is 'permanent', the same as on the server.
export function tierOf(ask) {
  return ask && ask.tier === 'undoable' ? 'undoable' : 'permanent';
}

// paneName is what the operator types to allow a permanent ask: the
// pane's label, or its id when it has none. The server uses the same rule.
export function paneName(row) {
  return (row && (row.label || row.id)) || '';
}

// tierLine is the sentence that says how to answer an ask of this tier.
export function tierLine(tier, name) {
  if (tier === 'undoable') return 'Undoable. Deny is the default.';
  return 'This cannot be undone. Deny is the default. To allow, type ' + name + ' and press Enter.';
}

// verdictLine is what the ask bar says under the summary when the ask
// carries the warden's own verdict. It is '' when there is none.
export function verdictLine(ask) {
  const warden = ask && ask.warden;
  if (!warden || typeof warden !== 'object') return '';
  if (warden.verdict === 'deny') return warden.rule === undefined || warden.rule === null ? 'The warden says no' : 'The warden says no, rule ' + warden.rule;
  if (warden.verdict === 'allow') return 'The warden says yes';
  return '';
}

// answerBody is the body the answer route takes. confirm and scope go
// only when set.
export function answerBody(askId, decision, { pane, reason, confirm } = {}) {
  const body = { tool_use_id: askId, decision };
  if (pane) body.pane = pane;
  body.reason = reason || (decision === 'allow' ? 'allowed from the phone' : 'denied from the phone');
  if (confirm) body.confirm = confirm;
  return body;
}

// denyButton is the Deny control. It is always the first control, so a
// tap in the usual place denies.
export function denyButton(onDeny, className = 'deny') {
  const b = document.createElement('button');
  b.className = className;
  b.textContent = 'Deny';
  b.addEventListener('click', (e) => { stop(e); onDeny(); });
  return b;
}

// drafts holds what the operator has typed into a name field, by ask id.
// The floor bar and the phone card are rebuilt on every refresh, and the
// typed text must survive that, but never carry over to another ask.
const drafts = new Map();

// allowControl is Allow on an undoable ask. On a permanent ask it is a
// field for the pane name: Enter with the name allows, and any other text
// allows nothing and says why. A rebuilt field for the same ask keeps the
// typed text, and the focus when the old field had it.
export function allowControl(tier, name, onAllow, status, askId = '') {
  if (tier === 'undoable') {
    const b = document.createElement('button');
    b.className = 'allow';
    b.textContent = 'Allow';
    b.addEventListener('click', (e) => { stop(e); onAllow(''); });
    return b;
  }
  const input = document.createElement('input');
  input.className = 'ask-name';
  input.type = 'text';
  input.placeholder = 'type the pane name';
  input.title = 'Type ' + name + ' and press Enter to allow';
  input.dataset.askId = askId;
  if (askId && drafts.has(askId)) input.value = drafts.get(askId);
  const had = typeof document !== 'undefined' ? document.activeElement : null;
  if (askId && had && had.dataset && had.dataset.askId === askId && had !== input) {
    setTimeout(() => { if (typeof input.focus === 'function') input.focus(); }, 0);
  }
  input.addEventListener('input', () => { if (askId) drafts.set(askId, input.value); });
  input.addEventListener('click', stop);
  input.addEventListener('keydown', (e) => {
    stop(e);
    if (e.key !== 'Enter') return;
    const typed = String(input.value || '').trim();
    if (typed !== name) {
      status('That is not the pane name. Type ' + name + ' to allow.');
      return;
    }
    if (typeof e.preventDefault === 'function') e.preventDefault();
    drafts.delete(askId);
    onAllow(typed);
  });
  return input;
}

function stop(e) {
  if (e && typeof e.stopPropagation === 'function') e.stopPropagation();
}

let current = null;   // { id }
let currentName = ''; // the pane name a permanent allow needs
let grid = null;
let advance = 0;      // the measured glyph advance, once a canvas exists
let follow = {};      // autoTop and lastX from the last cursor follow
let seen = false;     // a pane list has held the open pane
let openSeg = '';     // the stack segment whose details show
let headless = false; // the open agent runs headless and takes whole messages
let view = '';        // '' before a sheet opens, then pending, reading or screen
let transcript = false; // the server reads a transcript for the open agent
let attached = false; // this page holds an attach on the open agent
let fitted = null;    // the last attach's fitted: true, false, or null with no fit
let fitSent = null;   // the width the last fit was worked out at
let attachQ = null;   // the attach and detach queue of the current socket
let queueOn = null;   // the socket it sends on: a new socket holds no old attach
let reading = null;   // the reading view's message list
let readingOn = null; // the list element reading draws into
// outbox chains every send, so the agent gets text and keys in the order
// they were typed even though the server answers each request on its own.
let outbox = Promise.resolve();

const dpr = () => (typeof window !== 'undefined' && Number(window.devicePixelRatio) > 0 ? Number(window.devicePixelRatio) : 1);

// say puts one message on the status line. An error keeps its fix.
const say = (msg) => window.coppice.status(msg);

// repaint draws the grid at a cell that fits the body's width, never below
// the readable size, and keeps the cursor in sight.
function repaint() {
  if (!grid) return;
  const canvas = document.getElementById('grid');
  const wrap = document.getElementById('canvas-wrap');
  const ctx = canvas.getContext('2d');
  if (!advance) advance = measureAdvance(ctx);
  const cell = cellFor(Number(wrap && wrap.clientWidth) || 0, grid.cols, advance, dpr());
  drawGrid(ctx, grid, cell);
  document.getElementById('grid-text').textContent = gridToText(grid);
  if (!wrap) return;
  const at = scrollFollow({
    shownW: Number(wrap.clientWidth) || 0, shownH: Number(wrap.clientHeight) || 0,
    cols: grid.cols, rows: grid.rows, cellW: cell.w, cellH: cell.h, cursor: grid.cursor, contentRow: lastContentRow(grid),
    top: wrap.scrollTop, left: wrap.scrollLeft, autoTop: follow.autoTop, lastX: follow.lastX,
  });
  if (at.top !== (Number(wrap.scrollTop) || 0)) wrap.scrollTop = at.top;
  if (at.left !== (Number(wrap.scrollLeft) || 0)) wrap.scrollLeft = at.left;
  follow = { autoTop: at.autoTop, lastX: at.lastX };
}

// Frames come faster than a screen draws, so the grid draws at most once
// per animation frame. Without requestAnimationFrame it draws at once.
let frameAsked = false;
function schedule() {
  if (typeof requestAnimationFrame !== 'function') {
    repaint();
    return;
  }
  if (frameAsked) return;
  frameAsked = true;
  requestAnimationFrame(() => {
    frameAsked = false;
    repaint();
  });
}

function setAsk(st) {
  const box = document.getElementById('ask');
  const chip = document.getElementById('pane-chip');
  const c = stateChip(st.state);
  chip.textContent = c.word;
  chip.className = 'chip ' + c.cls;
  const dot = document.getElementById('pane-dot');
  if (dot) dot.className = 'dot dot-' + c.word;
  document.getElementById('pane-source').textContent = st.source ? 'source ' + st.source : '';
  const ask = askFor(st);
  // A new ask starts with an empty name field, so text typed for the last
  // ask can never allow this one.
  if (box.dataset.askId !== ask.askId) document.getElementById('ask-name').value = '';
  document.getElementById('ask-summary').textContent = ask.summary;
  const paneId = current ? current.id : currentName;
  const tierEl = document.getElementById('ask-tier');
  tierEl.textContent = !ask.visible ? '' : ask.held ? heldTierLine(ask.tier, currentName || paneId) : tierLine(ask.tier, currentName);
  document.getElementById('allow').hidden = ask.tier !== 'undoable';
  document.getElementById('ask-name').hidden = ask.tier === 'undoable';
  document.getElementById('deny').hidden = false;
  box.dataset.held = ask.held ? '1' : '';
  box.dataset.askId = ask.askId;
  box.dataset.tier = ask.tier;
  box.hidden = !ask.visible;
  const trust = document.getElementById('trust');
  if (trust) trust.hidden = !trustFor(st);
}

// answerTrust answers the trust screen of the open pane.
// Both buttons stay off while one answer is on its way, so a second tap
// cannot send a second answer.
async function answerTrust(yes) {
  if (!current) return;
  const buttons = ['trust-yes', 'trust-no'].map((id) => document.getElementById(id)).filter(Boolean);
  if (buttons.some((b) => b.disabled)) return;
  for (const b of buttons) b.disabled = true;
  try {
    await queue(trustCommand(current.id, yes));
    say(trustDone(yes));
  } catch (e) {
    say(e);
  } finally {
    for (const b of buttons) b.disabled = false;
  }
}


// modeAsking is true while the daisugi details ask before Watch only.
let modeAsking = false;

// setMode sends agent.set_mode for the pane on screen and says the new
// mode on the status line.
async function setMode(row, mode) {
  const pane = row && row.id;
  if (!pane) return;
  try {
    await window.coppice.rpc('agent.set_mode', { pane, mode });
    say(modeDone(row.label || pane, mode));
  } catch (e) {
    say(e);
  }
}

// swapAsking is the route the route details ask about: '' for none.
let swapAsking = '';
// swapLine is the replay cost line the loop details ask with.
let swapLine = '';

// swap sends the model or route swap for the pane on screen and says
// when it lands. A route swap resumes the agent as a new pane, so the
// page follows the floor's own events to it.
async function swap(row, kind, value) {
  const pane = row && row.id;
  if (!pane) return;
  const label = row.label || pane;
  try {
    if (kind === 'model') {
      const res = await window.coppice.rpc('agent.set_model', { pane, model: value });
      say(modelDone(label, value, res && res.when));
    } else if (kind === 'loop') {
      const res = await window.coppice.rpc('agent.move', { pane, harness: value });
      say(moveDone(label, value, res));
    } else {
      await window.coppice.rpc('agent.set_route', { pane, route: value });
      say(routeDone(label, value));
    }
  } catch (e) {
    say(e);
  }
}

// previewMove asks what a move to harness carries and, on an answer, opens
// the question with that cost. The server starts nothing yet.
async function previewMove(row, to) {
  const pane = row && row.id;
  if (!pane) return;
  try {
    const res = await window.coppice.rpc('agent.move', { pane, harness: to, preview: true });
    swapAsking = to;
    swapLine = moveLine(res, to);
    paintStack(row);
  } catch (e) {
    say(e);
  }
}

// paintStack draws the stack bar, the warden mark and an open segment's
// details from the pane's row, the way a window's header does.
function paintStack(row) {
  const line = document.getElementById('pane-stack');
  const warden = document.getElementById('pane-warden');
  const box = document.getElementById('pane-details');
  if (!line || !warden || !box) return;
  const facts = typeof window.coppice.facts === 'function' ? window.coppice.facts() : null;
  const segs = segments(row, facts);
  if (!segs.some((s) => s.key === openSeg)) openSeg = '';
  const toggle = (key) => {
    openSeg = !key || openSeg === key ? '' : key;
    modeAsking = false;
    swapAsking = '';
    swapLine = '';
    paintStack(row);
  };
  const parts = [];
  if (segs.length) parts.push(stackBarEl(segs, { open: openSeg, lit: light(row), onSeg: toggle }));
  else if (row && row.harness && row.harness !== 'unknown') {
    const word = document.createElement('span');
    word.className = 'muted';
    word.textContent = row.harness;
    parts.push(word);
  }
  const cwd = document.createElement('span');
  cwd.className = 'muted cwd';
  cwd.textContent = ventureOf(row);
  parts.push(cwd);
  line.replaceChildren(...parts);
  const mark = wardenMark(row && row.warden);
  warden.replaceChildren(...(mark ? wardenMarkEls(mark, () => toggle('daisugi')) : []));
  const pane = current ? current.id : '';
  const journal = typeof window.coppice.journal === 'function' && pane ? () => window.coppice.journal(pane) : null;
  const mode = {
    onSwap: (kind, value) => swap(row, kind, value),
    swapAsking,
    swapLine,
    onMovePreview: (to) => previewMove(row, to),
    onSwapAsk: (v) => {
      swapAsking = v;
      if (!v) swapLine = '';
      paintStack(row);
    },
    onMode: (m) => setMode(row, m),
    asking: modeAsking,
    onAsk: (on) => {
      modeAsking = on;
      paintStack(row);
    },
  };
  box.replaceChildren(...(openSeg ? [detailsBox(details(openSeg, row, facts, Date.now() / 1000), { onJournal: journal, onClose: () => toggle(openSeg), ...mode })] : []));
  box.hidden = !openSeg;
}

// GONE is what a link to an ask the pane no longer shows says.
export const GONE = 'That ask is gone. The warden timed out, or another client answered it.';

// askMark says what a link to ask wanted finds on a pane whose ask box
// holds shown: 'here' when it is that ask, 'gone' when the pane is known
// and shows another ask or none, and '' when there is nothing to say yet.
export function askMark(wanted, shown, known) {
  if (!wanted) return '';
  if (shown === wanted) return 'here';
  return known ? 'gone' : '';
}

// marked is the link and the answer markAsk last acted on, so a repaint
// neither scrolls again nor says gone twice.
let marked = '';

// markAsk marks the ask box when the route names the ask it shows, and
// brings it into view once. A link to another ask marks nothing and says
// it is gone. known is false before the pane's row has landed.
function markAsk(known) {
  const box = document.getElementById('ask');
  const r = window.coppice.route(location.hash);
  const result = r.screen === 'pane' ? askMark(r.ask, box.dataset.askId, known) : '';
  const classes = String(box.className || '').split(/\s+/).filter((c) => c && c !== 'here');
  if (result === 'here') classes.push('here');
  box.className = classes.join(' ');
  const key = (r.ask || '') + ' ' + result;
  if (!result || key === marked) return;
  // An ask this link already found and that then left, answered here or
  // elsewhere, is not news.
  const found = marked === (r.ask || '') + ' here';
  marked = key;
  if (found) return;
  if (result === 'here') {
    if (typeof box.scrollIntoView === 'function') box.scrollIntoView({ block: 'center' });
  } else {
    say(GONE);
  }
}

// paintPane fills the header, the stack bar and the ask box from a
// pane.list row. info is undefined when the row is not known yet, and
// stateOf reads that the same way it reads a missing row: unknown, no ask.
function paintPane(paneId, info) {
  currentName = paneName(info || { id: paneId });
  paintKind(isHeadless(info));
  paintWho(info || { id: paneId });
  document.getElementById('pane-label').textContent = currentName;
  setAsk(stateOf(info));
  paintStack(info || null);
  markAsk(Boolean(info));
}

// paintKind shows the key drawer for an agent with a terminal, and for a
// headless one hides it and says the agent takes whole messages.
function paintKind(on) {
  headless = on;
  const toggle = document.getElementById('keys-toggle');
  const drawer = document.getElementById('keys');
  const note = document.getElementById('pane-note');
  if (toggle) toggle.hidden = on;
  if (drawer && on) {
    drawer.hidden = true;
    if (toggle) toggle.setAttribute('aria-expanded', 'false');
  }
  if (note) {
    note.textContent = on ? HEADLESS_NOTE : '';
    note.hidden = !on;
  }
}

// paintWho says who the compose bar sends to: the agent's name and venture,
// in the field and on the send button.
function paintWho(row) {
  const box = document.getElementById('text');
  const send = document.getElementById('send-enter');
  const to = toLine(row);
  // On a phone the field names the agent alone; the button below keeps
  // the venture, so the name is whole somewhere.
  const hint = narrow() ? toShort(row) : to;
  if (box && box.placeholder !== hint) {
    box.placeholder = hint;
    if (typeof box.setAttribute === 'function') box.setAttribute('aria-label', to);
  }
  const words = 'Send ' + to.charAt(0).toLowerCase() + to.slice(1);
  if (send && send.textContent !== words) {
    send.textContent = words;
    // The title keeps the words whole where the button cuts them short.
    send.title = words + '. It types the text, if any, and presses Enter.';
  }
}

// gone tells the page the open agent has ended, so nobody stays on a dead
// screen. The page takes the owner back to the floor with the line that
// says so.
function gone(paneId) {
  const info = (window.coppice.state.panes || []).find((p) => p && p.id === paneId);
  const label = (info && info.label) || currentName || paneId;
  window.dispatchEvent(new CustomEvent('coppice:gone', { detail: { pane: paneId, label } }));
}

// answer posts one decision for the ask the box shows. An allow on an
// ask that is not undoable needs the pane name typed in the name field,
// and anything else posts nothing.
async function answer(decision) {
  const box = document.getElementById('ask');
  const askId = box.dataset.askId;
  if (!askId) return;
  const body = { tool_use_id: askId, decision, reason: 'answered from the phone' };
  if (current) body.pane = current.id;
  if (decision === 'allow' && box.dataset.tier !== 'undoable') {
    const typed = String(document.getElementById('ask-name').value || '').trim();
    if (!currentName || typed !== currentName) {
      say('That is not the pane name. Type ' + (currentName || 'the pane name') + ' to allow.');
      return;
    }
    body.confirm = typed;
  }
  try {
    if (box.dataset.held) {
      // The harness holds this ask, so coppice-server answers it.
      if (!current) return;
      const req = heldAnswer(current.id, askId, decision, body.confirm);
      await window.coppice.rpc(req.cmd, req.fields);
    } else {
      await window.coppice.api('/api/ask/answer', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      });
    }
    say(decision === 'allow' ? 'Allowed.' : 'Denied.');
    box.dataset.askId = '';
    box.hidden = true;
  } catch (e) {
    say(e);
  }
}

// queue sends one request after every send before it has been answered.
function queue(req) {
  const { cmd, ...fields } = req;
  const sent = outbox.then(() => window.coppice.rpc(cmd, fields));
  outbox = sent.catch(() => {});
  return sent;
}

// typeText sends what the field holds. With enter it presses Enter after
// the text, or alone when the field is empty; without, it types the text
// and presses nothing. The field clears at once, so a second tap cannot
// send the text twice, and gets the text back if the send fails.
async function typeText(enter) {
  const box = document.getElementById('text');
  const text = String(box.value || '');
  if (!current) return;
  const row = { ...current, kind: headless ? 'headless' : 'pty' };
  const req = enter ? enterFor(row, text) : typeFor(row, text);
  if (!req) return;
  box.value = '';
  try {
    const res = await queue(req);
    const line = queuedLine(res);
    // The status line names where the words went, so a line about the
    // chat never sits over words typed to this agent.
    if (line) say(line);
    else say('Sent to ' + (currentName || row.id) + '.');
  } catch (e) {
    if (!box.value) box.value = text;
    say(isQuestionRefusal(e) ? questionMessage(e.message, current && current.id) : e);
  }
}

// forget clears what the open agent's view held.
function forget() {
  view = '';
  transcript = false;
  attached = false;
  fitted = null;
  fitSent = null;
  if (reading) reading.reset();
}

// queueFor is the attach and detach queue of the current socket. Every
// pane.attach and pane.detach the sheet sends goes through it, so the
// requests for one agent run in order. See attachq.js.
function queueFor() {
  const ws = window.coppice.state.ws;
  if (!attachQ || queueOn !== ws) {
    queueOn = ws;
    // The queue sends only while this socket is the page's.
    attachQ = createQueue((cmd, fields) => window.coppice.rpc(cmd, fields), () => window.coppice.state.ws === ws, () => Boolean(ws) && ws.readyState === WebSocket.OPEN);
  }
  return attachQ;
}

// runOnPane puts fn on the chain of an agent, behind the attaches and
// detaches ahead of it. The floor's windows send theirs this way, so the
// floor and the sheet never race for one agent.
export function runOnPane(pane, fn) {
  return queueFor().run(pane, fn);
}

// close detaches whatever pane is open. Leaving a pane attached while the
// operator is on another screen keeps frames streaming to a phone that is
// not showing them, which costs the battery the whole feature exists to
// save. It also puts back the size a fit changed. It returns a promise that
// settles once the queue has answered every request for the agent. The
// reading view holds no attach, so there is nothing to detach for it.
export function close() {
  if (reading) reading.stopListening();
  if (!current) return Promise.resolve();
  const sheet = current;
  current = null;
  grid = null;
  forget();
  return queueFor().leave(sheet.id);
}

// detached clears current and the grid the way close does, but sends
// nothing: the socket that would have carried pane.detach is already gone.
// Call this when the socket closes. Without it, a reconnect while parked
// on a pane finds current still set to the pane it was showing, open()'s
// same-pane guard reads that as the same repeat route event it exists to
// ignore, and no pane.attach is ever sent on the new socket. The grid then
// stays frozen on the last frame before the drop until the operator routes
// away and back.
export function detached() {
  current = null;
  grid = null;
  attachQ = null;
  forget();
}

// release hands the open pane back to the floor. It clears current with
// no detach and returns the pane id and its grid, or null when no pane is
// open. The floor adopts the attach and the server never sees a change.
//
// A reading view holds no attach, so there is nothing to hand over: it
// returns null, and the floor adopts nothing.
export function release() {
  if (!current) return null;
  const sheet = current;
  const handed = attached ? { id: sheet.id, grid } : null;
  current = null;
  grid = null;
  forget();
  // The floor owns the attach from here. The queue drops it, so a request
  // still on its way never detaches what the floor holds. A fit the sheet
  // asked for stays with this connection until the floor detaches.
  if (handed) queueFor().handOver(sheet.id);
  return handed;
}

const byId = (id) => (typeof document !== 'undefined' ? document.getElementById(id) : null);

// onPhone is true while the page is the phone layout.
const onPhone = () => typeof window.coppice.phone === 'function' && Boolean(window.coppice.phone());

// paintBar draws the line above the agent and the button beside it.
function paintBar() {
  const bar = byId('view-bar');
  if (!bar) return;
  const b = barFor({ view, transcript, fitted });
  const line = byId('view-line');
  const toggle = byId('view-toggle');
  if (line) line.textContent = b.line;
  if (toggle) {
    toggle.textContent = b.toggle;
    toggle.hidden = !b.toggle;
  }
  bar.hidden = !b.line && !b.toggle;
}

// setView shows the reading view, the live screen, or neither while the
// page learns whether the agent has a transcript.
function setView(next) {
  view = next;
  const wrap = byId('canvas-wrap');
  const list = byId('reading');
  if (wrap) wrap.hidden = next !== 'screen';
  if (list) list.hidden = next !== 'reading';
  paintBar();
}

// readingList is the reading view's message list: the chat's list, fed by
// pane.messages for the open agent. Its lines name the agent, carry no sent
// or read marks and make no chips.
function readingList() {
  const list = byId('reading-list');
  if (!reading || readingOn !== list) {
    readingOn = list;
    reading = mountChat({
      list,
      rpc: (cmd, fields) => window.coppice.rpc(cmd, fields),
      panes: () => [],
      open: () => {},
      cmd: 'pane.messages',
      fields: () => ({ pane: current ? current.id : '' }),
      match: (m) => Boolean(current) && m.pane === current.id,
      on: () => view === 'reading',
      who: READING_WHO,
      marks: false,
      chips: false,
      empty: 'No messages yet.',
      scroller: () => byId('reading'),
      speech: () => (window.coppice && window.coppice.speech) || null,
      tag: 'reading',
    });
  }
  return reading;
}

// PROBE_MS is how long a sheet waits to learn whether the agent has a
// transcript before it shows the screen.
const PROBE_MS = 3000;

// probe asks for the agent's transcript. It resolves to the reply, or to
// null when the agent has none, the server refuses, or no answer comes.
function probe(paneId) {
  const { cmd, ...fields } = messagesCommand({ id: paneId });
  const asked = window.coppice.rpc(cmd, fields).catch(() => null);
  const late = new Promise((resolve) => { setTimeout(() => resolve(null), PROBE_MS); });
  return Promise.race([asked, late]);
}

// fitNow works out the size to ask for from the body's size now, or null on
// a page that is not the phone or has no size yet.
function fitNow() {
  if (!onPhone()) return null;
  const wrap = byId('canvas-wrap');
  const canvas = byId('grid');
  if (!wrap || !canvas || typeof canvas.getContext !== 'function') return null;
  if (!advance) advance = measureAdvance(canvas.getContext('2d'));
  const width = Number(wrap.clientWidth) || 0;
  const size = fitFor(width, Number(wrap.clientHeight) || 0, advance, dpr());
  fitSent = size ? width : null;
  return size;
}

// showScreen shows the live screen and attaches to it, asking the server
// to fit the agent to the sheet on a phone. seed is the grid a floor window
// held for the pane. A failed attach does not latch current: the socket may
// still be connecting, and the next coppice:open is the retry. A pane that
// ended is gone, and the page leaves it.
async function showScreen(paneId) {
  const mine = current;
  setView('screen');
  repaint();
  attached = true;
  queueFor().want(paneId, fitNow(), (res, fit) => {
    if (current !== mine) return;
    fitted = fit ? Boolean(res && res.fitted) : null;
    paintBar();
  }, (e) => {
    // A failed attach does not latch current: the socket may still be
    // connecting, and the next coppice:open is the retry.
    if (current === mine) {
      current = null;
      attached = false;
    }
    if (e && (e.code === 'pane_closed' || e.code === 'no_such_pane')) gone(paneId);
    else say(e);
  });
}

// showReading shows the reading view with the messages the probe read.
function showReading(res) {
  transcript = true;
  setView('reading');
  readingList().reset();
  readingList().seed(res && res.messages);
}

// toReading leaves the screen for the reading view. The detach puts back
// the size a fit changed, and the frames stop.
function toReading() {
  if (!current) return;
  const sheet = current;
  attached = false;
  fitted = null;
  grid = null;
  setView('reading');
  // A list hidden and shown again starts at the top. The old lines show at
  // the bottom at once, so the read that follows finds the reader there.
  readingList().paint(true);
  readingList().read();
  queueFor().leave(sheet.id);
}

// open shows one pane. seed is the grid the floor's tile held for this
// pane, when the floor hands its attach over: the picture starts from it
// and later delta frames apply to it. The attach is still sent, and the
// server answers already-attached with the pump still running, so no
// detach and attach pair for one pane ever meets on the wire.
//
// On a phone it first asks for the agent's transcript. An agent that has
// one opens on the reading view, with no attach. Any other opens on the
// screen.
export async function open(paneId, seed) {
  if (current && current.id === paneId) return;   // a repeat route event must not blank the grid
  if (current) close();
  current = { id: paneId };
  const mine = current;
  marked = '';
  grid = seed || null;
  follow = {};
  openSeg = '';
  forget();
  // Another agent's sends never wait on this one's.
  outbox = Promise.resolve();
  const wrap = document.getElementById('canvas-wrap');
  if (wrap) {
    wrap.scrollTop = 0;
    wrap.scrollLeft = 0;
  }
  const info = (window.coppice.state.panes || []).find((p) => p.id === paneId);
  seen = Boolean(info);
  paintPane(paneId, info);
  if (onPhone() && !seed) {
    if (READING_FIRST) {
      setView('pending');
      const res = await probe(paneId);
      if (current !== mine) return;
      if (viewFor({ phone: true, readingFirst: true, transcript: Boolean(res) }) === 'reading') {
        showReading(res);
        return;
      }
    } else {
      // The screen shows at once. The probe only decides whether it offers
      // the reading view.
      probe(paneId).then((res) => {
        if (current !== mine || !res) return;
        transcript = true;
        paintBar();
      });
    }
  }
  showScreen(paneId);
}

// refit asks the server again to fit the agent to the sheet, and redraws the
// line from the answer. It runs when the width changed and when someone else
// attaches or leaves, since the server never fits an agent that others hold
// and the sheet cannot know that without asking. It does nothing off the
// phone's screen view. The queue runs it after any request ahead of it.
function refit() {
  if (!current || view !== 'screen' || !attached || fitSent === null) return;
  const fit = fitNow();
  if (fit) queueFor().refit(current.id, fit);
}

export function onEvent(msg) {
  // Someone else opened or left this agent: the fit may have changed hands.
  if (msg.event === 'presence' && current && msg.pane === current.id) refit();
  if (msg.event === 'frame' && current && msg.pane === current.id) {
    grid = applyFrame(grid, msg);
    schedule();
    return;
  }
  // The agent's transcript grew: the reading view reads it again.
  if (msg.event === 'messages' && current && msg.pane === current.id && view === 'reading') {
    readingList().onEvent(msg);
    return;
  }
  if (msg.event === 'state') {
    // A state event is already flat. Wrapping it would break stateOf the
    // same way reading pane.list as nested does.
    const mine = current && msg.pane === current.id;
    if (mine) {
      setAsk(stateOf(msg));
      markAsk(true);
    }
    window.dispatchEvent(new CustomEvent('coppice:state', { detail: msg }));
    if (mine && msg.state === 'done') gone(msg.pane);
  }
}

// holdFocus keeps the focus where it is when a button is pressed, so a
// tap on a drawer key or Enter does not close the phone's keyboard.
function holdFocus(b) {
  b.addEventListener('pointerdown', (e) => { if (e && typeof e.preventDefault === 'function') e.preventDefault(); });
}

export function mountPane() {
  document.getElementById('compose').addEventListener('submit', (e) => {
    if (e && typeof e.preventDefault === 'function') e.preventDefault();
    typeText(false);
  });
  const enter = document.getElementById('send-enter');
  holdFocus(enter);
  enter.addEventListener('click', () => typeText(true));
  document.getElementById('allow').addEventListener('click', () => answer('allow'));
  document.getElementById('deny').addEventListener('click', () => answer('deny'));
  const trustYes = document.getElementById('trust-yes');
  if (trustYes) {
    trustYes.textContent = TRUST_YES.label;
    trustYes.title = TRUST_YES.title;
    trustYes.addEventListener('click', () => answerTrust(true));
  }
  const trustNo = document.getElementById('trust-no');
  if (trustNo) {
    trustNo.textContent = TRUST_NO.label;
    trustNo.title = TRUST_NO.title;
    trustNo.addEventListener('click', () => answerTrust(false));
  }
  document.getElementById('ask-name').addEventListener('keydown', (e) => {
    if (e.key === 'Enter') answer('allow');
  });
  mountRecord();

  const drawer = document.getElementById('keys');
  drawer.replaceChildren(...KEYS.map((k) => {
    const b = document.createElement('button');
    b.type = 'button';
    b.textContent = k.label;
    b.title = k.title;
    b.dataset.key = k.key;
    b.setAttribute('aria-label', k.title);
    holdFocus(b);
    b.addEventListener('click', () => {
      if (!current || headless) return;
      queue(keysCommand(current, k.key)).catch(say);
    });
    return b;
  }));
  const toggle = document.getElementById('keys-toggle');
  toggle.addEventListener('click', () => {
    drawer.hidden = !drawer.hidden;
    toggle.setAttribute('aria-expanded', drawer.hidden ? 'false' : 'true');
  });

  // Screen and Messages switch between the two views of an agent that has
  // a transcript.
  const toggle2 = document.getElementById('view-toggle');
  if (toggle2) {
    toggle2.addEventListener('click', () => {
      if (!current) return;
      if (view === 'reading') showScreen(current.id);
      else if (view === 'screen') toReading();
    });
  }

  // A new width, from a turned phone, draws the grid at a new cell, and on
  // the phone asks the agent to fit the new width.
  window.addEventListener('resize', () => {
    if (!current) return;
    repaint();
    const wrap = document.getElementById('canvas-wrap');
    if (!wrap || (Number(wrap.clientWidth) || 0) === fitSent) return;
    refit();
  });

  // The route change is app.js's to drive: it decides whether the floor
  // hands this pane over or the pane screen attaches on its own.

  // The socket is not open yet when boot() dispatches the first route
  // event, so a pane reached by a cold deep link never attaches from that
  // event alone. Once the socket opens, retry the attach for whatever pane
  // the hash still names.
  window.addEventListener('coppice:open', () => {
    const r = window.coppice.route(location.hash);
    if (r.screen === 'pane') open(r.pane);
  });

  // A pane reached by a cold deep link has no row to read until the first
  // pane.list lands. Once it does, repaint the header and the ask box from
  // it, which is the only way that pane ever learns it is blocked. A pane
  // a list held that a later list lacks has ended.
  window.addEventListener('coppice:panes', () => {
    if (!current) return;
    const info = (window.coppice.state.panes || []).find((p) => p.id === current.id);
    if (info) {
      seen = true;
      paintPane(current.id, info);
    } else if (seen) {
      gone(current.id);
    }
  });
  // The roster merges a state event into its row after this file saw it,
  // so the stack bar and the warden mark draw from the merged row here.
  window.addEventListener('coppice:state', (e) => {
    const msg = e && e.detail;
    if (!current || !msg || msg.pane !== current.id) return;
    const info = (window.coppice.state.panes || []).find((p) => p.id === current.id);
    if (info) paintStack(info);
  });
}
