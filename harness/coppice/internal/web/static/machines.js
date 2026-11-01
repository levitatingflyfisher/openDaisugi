// Machines: a read-only panel of the boxes on the tailnet that serve the
// floor. One row for each machine: an online dot, its name, its system, and
// under it the profiles that point at it with how fast each answers. It has
// no button that changes anything: adding a box and the access rules stay
// in Tailscale's own console. Under the machines it shows the allotment of
// each GPU: who holds it, who waits, and when it is next free. The pure rules come first; mountMachines
// draws them over the floor as a panel, which is a bottom sheet on a phone
// (the .panel rules of app.css).

// MACHINES_MS is how often an open panel asks again.
export const MACHINES_MS = 5000;

// NO_PROFILE is the line under a machine that no profile points at.
export const NO_PROFILE = 'No profile points here.';

// KEY_NOT_SET is the note on a profile whose key variable is not set. A
// profile that needs no key shows nothing extra.
export const KEY_NOT_SET = 'Key not set.';

// UNKNOWN is the line when the server does not answer. It names the fix.
export const UNKNOWN = 'The machines are not known. Reconnect to the server, then open Machines again.';

// answerText is how a probe reads: the time of its TCP connect, or that
// nothing answered.
export function answerText(p) {
  if (!p || !p.answers) return 'No answer';
  const ms = Number(p.answers_ms);
  return Number.isFinite(ms) ? (ms < 1 ? 'under 1 ms' : Math.round(ms) + ' ms') : 'Answers';
}

// seenText is the last-seen time of an offline machine, local time, or ''.
export function seenText(iso) {
  const d = new Date(String(iso || ''));
  if (!iso || Number.isNaN(d.getTime())) return '';
  const two = (n) => String(n).padStart(2, '0');
  return 'last seen ' + d.getFullYear() + '-' + two(d.getMonth() + 1) + '-' + two(d.getDate()) + ' ' + two(d.getHours()) + ':' + two(d.getMinutes());
}

// describe turns a floor.machines reply into what the panel draws:
// {line, note, rows}. line is the one sentence a tailscale that is absent
// or off gets, with rows empty. note says the profiles were not known.
// A null reply is the server not answering.
export function describe(reply) {
  if (!reply || typeof reply !== 'object') return { line: UNKNOWN, note: '', rows: [] };
  const line = reply.tailscale === 'ok' ? '' : String(reply.line || UNKNOWN);
  const rows = (Array.isArray(reply.machines) ? reply.machines : []).map((m) => {
    const profiles = (Array.isArray(m.profiles) ? m.profiles : []).map((p) => ({
      name: String(p.name || ''), address: String(p.address || ''), text: answerText(p), ok: Boolean(p.answers), keyMissing: p.key_set === false,
    }));
    const voice = m.voice ? { name: 'voice', address: String(m.voice.address || ''), text: answerText(m.voice), ok: Boolean(m.voice.answers) } : null;
    const speak = m.speak ? { name: 'speech', address: String(m.speak.address || ''), text: answerText(m.speak), ok: Boolean(m.speak.answers) } : null;
    return {
      name: String(m.name || ''), os: String(m.os || ''), online: Boolean(m.online), self: Boolean(m.self),
      seen: m.online ? '' : seenText(m.last_seen), profiles, voice, speak,
    };
  });
  return { line, note: reply.profiles_line ? String(reply.profiles_line) : '', rows };
}

// NO_LEASE is the line under a card that nobody holds and nobody waits for.
export const NO_LEASE = 'No lease.';

// WHY says why a next release is known, in the panel's words.
const WHY = { yield: 'end of a grace', declared: 'declared', max_hold: 'max hold' };

// durText is a time in seconds in the largest unit that fits: seconds
// under a minute, minutes under an hour, then hours and minutes.
export function durText(seconds) {
  const s = Math.max(0, Math.floor(Number(seconds)) || 0);
  if (s < 60) return s + ' s';
  if (s < 3600) return Math.floor(s / 60) + ' min';
  const m = Math.floor((s % 3600) / 60);
  return Math.floor(s / 3600) + ' h' + (m ? ' ' + m + ' min' : '');
}

// who is the owner of a lease or a waiter and, when it gave one, its
// label. The owner is what the server proved; the label is free text.
function who(x) {
  return [String(x.owner || ''), String(x.holder || '')].filter(Boolean).join(' · ');
}

function leaseLine(l) {
  const yielding = l.state === 'yielding';
  let time = durText(l.held_s);
  if (yielding) time = 'held ' + time + ', ' + durText(l.grace_s) + ' of grace left';
  else if (Number(l.estimate_s) > 0) time += ' of ' + durText(l.estimate_s) + ' declared';
  if (!yielding && l.yield === 'hold') time += ', hold';
  return { text: [yielding ? 'Yielding' : 'Held', String(l.band || ''), who(l), time].join(' · '), down: yielding };
}

function waiterLine(w) {
  const time = durText(w.wait_s) + (w.floored ? ', has the floor' : '');
  return { text: ['Waiting ' + Number(w.position || 0), String(w.band || ''), who(w), time].join(' · '), down: false };
}

// describeAllotment turns an allotment.status reply into what the panel
// draws: {cards, notes}. Each card is {head, lines}: who holds it, who
// waits in the order of service, what is loaded with no lease, and when
// it is next free. A server with no ledger, a refusal and a reply of
// another shape draw nothing: the block is extra, never an error.
export function describeAllotment(reply) {
  const none = { cards: [], notes: [] };
  if (!reply || typeof reply !== 'object' || reply.refused || !Array.isArray(reply.cards)) return none;
  const notes = (Array.isArray(reply.notes) ? reply.notes : []).map(String);
  const cards = reply.cards.map((c) => {
    const loaded = (Array.isArray(c.loaded) ? c.loaded : []).map((m) => String(m.model || '')).filter(Boolean);
    const source = c.resident_source ? ' (' + String(c.resident_source) + ')' : '';
    const head = [
      [String(c.host || ''), 'gpu', String(c.gpu || '')].filter(Boolean).join(' '),
      (Number(c.vram_total_mb || 0) / 1024).toFixed(1) + ' GB',
      (loaded.length ? 'loaded ' + loaded.join(', ') : 'nothing loaded') + source,
    ].join(' · ');
    const leases = Array.isArray(c.leases) ? c.leases : [];
    const queue = Array.isArray(c.queue) ? c.queue : [];
    const lines = [...leases.map(leaseLine), ...queue.map(waiterLine)];
    const stray = (Array.isArray(c.unleased) ? c.unleased : []).map((m) => String(m.model || '')).filter(Boolean);
    if (stray.length) lines.push({ text: 'Loaded with no lease: ' + stray.join(', '), down: false });
    if (leases.length === 0 && queue.length === 0) lines.unshift({ text: NO_LEASE, down: false });
    else if (c.next_release_s === null || c.next_release_s === undefined) lines.push({ text: 'Next release: not known', down: false });
    else lines.push({ text: 'Next release: in about ' + durText(c.next_release_s) + ' (' + (WHY[c.next_release_why] || 'not known why') + ')', down: false });
    return { head, lines };
  });
  return { cards, notes };
}

function make(tag, className, text) {
  const el = document.createElement(tag);
  if (className) el.className = className;
  if (text !== undefined) el.textContent = text;
  return el;
}

function probeEl(p) {
  const li = make('li', 'machine-profile ' + (p.ok ? 'up' : 'down'));
  li.append(make('span', 'machine-profile-name', p.name), make('span', 'muted machine-address', p.address), make('span', 'machine-answer', p.text));
  if (p.keyMissing) li.append(make('span', 'machine-key', KEY_NOT_SET));
  return li;
}

// machinesEl draws the rows of describe(...) into list.
export function paintMachines(list, view) {
  list.textContent = '';
  for (const r of view.rows) {
    const li = make('li', 'machine ' + (r.online ? 'up' : 'down'));
    const head = make('div', 'machine-head');
    const dot = make('span', 'dot ' + (r.online ? 'dot-working' : 'dot-idle'));
    dot.setAttribute('role', 'img');
    dot.setAttribute('aria-label', r.online ? 'online' : 'offline');
    head.append(dot, make('strong', 'machine-name', r.name), make('span', 'muted machine-os', [r.os, r.self ? 'this box' : '', r.seen].filter(Boolean).join(' · ')));
    li.append(head);
    const ul = make('ul', 'machine-profiles');
    for (const p of r.profiles) ul.append(probeEl(p));
    if (r.voice) ul.append(probeEl(r.voice));
    if (r.speak) ul.append(probeEl(r.speak));
    if (r.profiles.length === 0 && !r.voice && !r.speak) ul.append(make('li', 'muted machine-none', view.note ? 'Profiles not known.' : NO_PROFILE));
    li.append(ul);
    list.append(li);
  }
}

// paintAllotment draws the cards of describeAllotment(...) under the
// machines. It adds to what paintMachines drew, so it is called after it.
// Every value is set as text, never as markup: a holder's label is free
// text an agent wrote.
export function paintAllotment(list, view) {
  for (const c of view.cards) {
    const li = make('li', 'machine allotment');
    li.append(make('div', 'machine-head', c.head));
    const ul = make('ul', 'machine-profiles');
    for (const l of c.lines) ul.append(make('li', 'machine-profile ' + (l.down ? 'down' : 'up'), l.text));
    li.append(ul);
    list.append(li);
  }
  if (view.notes.length > 0) {
    const li = make('li', 'machine allotment');
    li.append(make('div', 'machine-head', 'GPU allotment'));
    const ul = make('ul', 'machine-profiles');
    for (const n of view.notes) ul.append(make('li', 'muted machine-none', n));
    li.append(ul);
    list.append(li);
  }
}

// mountMachines wires the panel. d carries el (the panel), list (its row
// list), line (the one-line message), note (the profiles note), close (the
// x button), rpc(cmd, fields), connected(), keys() (the focus: 'window'
// keeps Esc for the agent), and the timer, later(fn, ms) and cancel(id),
// setTimeout and clearTimeout by default. It returns {open, close, toggle,
// isOpen, read}. An open panel reads again every MACHINES_MS, one read at a
// time, and stops when it closes.
export function mountMachines(d) {
  const later = d.later || ((fn, ms) => setTimeout(fn, ms));
  const cancel = d.cancel || ((id) => clearTimeout(id));
  let shown = false;
  let timer = null;
  let inflight = null;
  const stop = () => { if (timer !== null) { cancel(timer); timer = null; } };
  // One read runs at a time. A caller that asks while one is in flight
  // gets that same read, so awaiting read() always means the panel is drawn.
  const read = () => {
    if (!inflight) inflight = readOnce().finally(() => { inflight = null; });
    return inflight;
  };
  const readOnce = async () => {
    stop();
    let view;
    try {
      view = describe(await d.rpc('floor.machines', {}));
    } catch (e) {
      view = describe(null);
      d.line.title = (e && e.message) || '';
    }
    // The ledger of the GPUs is read with the machines. A server that
    // lacks the verb, or is not the arbiter, simply shows no block.
    let allot = null;
    try {
      allot = await d.rpc('allotment.status', {});
    } catch (e) {
      allot = null;
    }
    if (!shown) return;
    d.line.textContent = view.line;
    d.line.hidden = view.line === '';
    d.note.textContent = view.note;
    d.note.hidden = view.note === '';
    paintMachines(d.list, view);
    paintAllotment(d.list, describeAllotment(allot));
    if (view.rows.length === 0 && view.line === '') {
      d.line.textContent = 'This tailnet lists no machines.';
      d.line.hidden = false;
    }
    stop();
    if (shown && d.connected()) timer = later(read, MACHINES_MS);
  };
  const close = () => {
    if (!shown) return;
    shown = false;
    stop();
    d.el.hidden = true;
  };
  const open = () => {
    if (shown) return;
    shown = true;
    d.el.hidden = false;
    d.line.textContent = 'Reading the tailnet.';
    d.line.hidden = false;
    d.note.hidden = true;
    d.list.textContent = '';
    read();
  };
  d.close.addEventListener('click', close);
  document.addEventListener('keydown', (e) => {
    if (!shown || !e || e.key !== 'Escape' || e.defaultPrevented) return;
    if (d.keys && d.keys() === 'window') return;
    if (typeof e.preventDefault === 'function') e.preventDefault();
    close();
  });
  return { open, close, toggle: () => (shown ? close() : open()), isOpen: () => shown, read };
}
