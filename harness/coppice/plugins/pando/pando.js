// The Pando view: the memory of every chat, as a picture. A strip shows the
// summary tree from the oldest node on the left to the newest on the
// right, each node as wide as the messages it holds. A tile shows each
// branch and its venture. A list shows what was said today. A click on any
// of them opens it, a node to its two halves and a message word for word.
//
// The view runs in a sandbox and holds no token. The floor page reads
// Pando with its own token and posts it here; the view posts back a store
// or branch to show (pando-scope) and a node to open (pando-zoom). The home
// store is never sent to the floor page, so it is never drawn.

// parseNode reads a node name, "first+count".
export function parseNode(name) {
  const m = /^(\d+)\+(\d+)$/.exec(String(name || ''));
  return m ? { first: Number(m[1]), count: Number(m[2]) } : null;
}

// stripBlocks turns the view lines into blocks for the strip, oldest first.
// A block's weight is the square root of its message count, so a small new
// node stays wide enough to click. today marks a block that holds a message
// logged today. The messages not in the view yet end the strip as one block
// that cannot be opened.
export function stripBlocks(view, status, today) {
  const todayIds = (Array.isArray(today) ? today : []).map((m) => m && m.i).filter(Number.isInteger);
  const blocks = [];
  for (const row of Array.isArray(view) ? view : []) {
    const node = parseNode(row && row.id);
    if (!node) continue;
    blocks.push({
      id: row.id, first: node.first, count: node.count, text: String(row.text || ''),
      weight: Math.sqrt(node.count), today: todayIds.some((i) => i >= node.first && i < node.first + node.count),
    });
  }
  blocks.sort((a, b) => a.first - b.first);
  const n = blocks.length;
  blocks.forEach((b, k) => { b.age = n > 1 ? k / (n - 1) : 1; });
  const waiting = status && Number.isInteger(status.not_in_view) ? status.not_in_view : 0;
  if (waiting > 0) {
    blocks.push({ id: '', first: -1, count: waiting, text: waiting + ' new, not summed up yet', weight: Math.sqrt(waiting), today: false, age: 1, pending: true });
  }
  return blocks;
}

// ventureHue is a steady hue for a venture's name, so a venture keeps its
// colour from one look to the next.
export function ventureHue(name) {
  let h = 0;
  for (const ch of String(name || '')) h = (h * 31 + ch.codePointAt(0)) % 360;
  return h;
}

// branchTiles sorts the branches, open ones first, then by size.
export function branchTiles(branches) {
  return (Array.isArray(branches) ? branches : [])
    .filter((b) => b && typeof b.path === 'string')
    .map((b) => ({ path: b.path, venture: b.venture || '', state: b.state || '', messages: Number(b.messages) || 0, newest: String(b.newest || '') }))
    .sort((a, b) => (a.state === 'open' ? 0 : 1) - (b.state === 'open' ? 0 : 1) || b.messages - a.messages || a.path.localeCompare(b.path));
}

// crumbs are the steps from the store down to the branch shown.
export function crumbs(store, branch) {
  const out = [{ label: store, branch: '' }];
  const parts = String(branch || '').split('/').filter(Boolean);
  parts.forEach((p, k) => out.push({ label: p, branch: parts.slice(0, k + 1).join('/') }));
  return out;
}

const WAITING = 'Open this view from the floor page. It shows the memory the floor page reads.';

function el(doc, tag, cls, text) {
  const e = doc.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined) e.textContent = text;
  return e;
}

// mountPando draws what the floor page posts into the parts of the page.
// parts holds bar, status, strip, zoom, branches and today. post sends one
// message to the floor page.
export function mountPando(parts, { post, doc = globalThis.document }) {
  const { bar, status, strip, zoom, branches, today } = parts;
  status.textContent = WAITING;
  let shown = null;
  // trail is the nodes opened, from the first click down to the one shown.
  let trail = [];
  // open asks for a node. A click in the zoom goes one step down the trail;
  // a click on the strip or on today's list starts a new one.
  const open = (name, fromTop) => {
    const node = parseNode(name);
    if (!node) return;
    const at = trail.indexOf(name);
    trail = fromTop ? [name] : at >= 0 ? trail.slice(0, at + 1) : [...trail, name];
    post({ type: 'pando-zoom', id: node.first, n: node.count });
  };
  const scope = (store, branch) => {
    trail = [];
    post({ type: 'pando-scope', store, branch });
  };
  const drawBar = (p) => {
    bar.textContent = '';
    const stores = [...new Set([p.store, ...(Array.isArray(p.stores) ? p.stores : [])])].filter((s) => s && s !== 'home');
    for (const s of stores) {
      const b = el(doc, 'button', 'pando-store', s);
      b.type = 'button';
      b.setAttribute('aria-pressed', String(s === p.store));
      b.addEventListener('click', () => { if (s !== p.store) scope(s, ''); });
      bar.append(b);
    }
    // The steps down to the branch shown, when one is.
    if (p.branch) {
      const crumb = el(doc, 'span', 'pando-crumb');
      crumbs(p.store, p.branch).forEach((c, k, all) => {
        const b = el(doc, 'button', '', c.label);
        b.type = 'button';
        b.addEventListener('click', () => scope(p.store, c.branch));
        crumb.append(b, k < all.length - 1 ? ' / ' : '');
      });
      bar.append(crumb);
    }
    const n = (p.today && Array.isArray(p.today.messages)) ? p.today.messages.length : 0;
    bar.append(el(doc, 'span', 'pando-new', n ? n + ' new today' : 'nothing new today'));
  };
  const drawStrip = (p) => {
    strip.textContent = '';
    const blocks = stripBlocks(p.view, p.status, p.today && p.today.messages);
    for (const b of blocks) {
      const e = el(doc, b.pending ? 'div' : 'button', 'pando-block' + (b.today ? ' today' : '') + (b.pending ? ' pending' : ''));
      e.style.setProperty ? e.style.setProperty('--w', String(b.weight)) : (e.style['--w'] = String(b.weight));
      e.style.setProperty ? e.style.setProperty('--age', String(b.age)) : (e.style['--age'] = String(b.age));
      e.title = (b.id ? b.id + '  ' : '') + b.text;
      e.setAttribute('aria-label', b.text);
      if (!b.pending) {
        e.type = 'button';
        e.dataset.node = b.id;
        e.addEventListener('click', () => open(b.id, true));
      }
      strip.append(e);
    }
    return blocks.length;
  };
  const drawBranches = (p) => {
    branches.textContent = '';
    for (const t of branchTiles(p.branches)) {
      const li = el(doc, 'li');
      const b = el(doc, 'button');
      b.type = 'button';
      b.dataset.branch = t.path;
      b.style.setProperty ? b.style.setProperty('--hue', String(ventureHue(t.venture || t.path))) : (b.style['--hue'] = String(ventureHue(t.venture || t.path)));
      b.append(el(doc, 'span', 'pando-count', String(t.messages)));
      b.append(el(doc, 'span', 'pando-venture', t.venture || 'no folder'), ' ');
      b.append(el(doc, 'span', 'pando-path', t.path + (t.state && t.state !== 'open' ? ' (' + t.state + ')' : '')));
      b.append(el(doc, 'span', 'pando-newest', t.newest));
      b.addEventListener('click', () => scope(p.store, t.path));
      li.append(b);
      branches.append(li);
    }
  };
  const drawToday = (p) => {
    today.textContent = '';
    for (const m of (p.today && Array.isArray(p.today.messages)) ? p.today.messages : []) {
      if (!m || !Number.isInteger(m.i)) continue;
      const li = el(doc, 'li');
      const b = el(doc, 'button');
      b.type = 'button';
      b.dataset.node = m.i + '+1';
      b.append(el(doc, 'span', 'pando-kind', String(m.kind || '')), String(m.text || '').replace(/\s+/g, ' ').slice(0, 300));
      b.addEventListener('click', () => open(m.i + '+1', true));
      li.append(b);
      today.append(li);
    }
  };
  const drawZoom = (z) => {
    zoom.textContent = '';
    zoom.hidden = !z;
    if (!z) return;
    const head = el(doc, 'p', 'pando-crumb');
    trail.forEach((name, k) => {
      const b = el(doc, 'button', '', name);
      b.type = 'button';
      b.addEventListener('click', () => open(name));
      head.append(b, k < trail.length - 1 ? ' › ' : '');
    });
    zoom.append(head);
    if (z.error) { zoom.append(el(doc, 'p', '', z.error)); return; }
    if (Array.isArray(z.children)) {
      const ol = el(doc, 'ol');
      for (const c of z.children) {
        const li = el(doc, 'li');
        const b = el(doc, 'button');
        b.type = 'button';
        b.dataset.node = c.id;
        b.append(el(doc, 'span', 'pando-id', c.id), String(c.text || ''));
        b.addEventListener('click', () => open(c.id));
        li.append(b);
        ol.append(li);
      }
      zoom.append(ol);
      return;
    }
    zoom.append(el(doc, 'pre', '', String(z.text ?? '')));
  };
  const render = (data) => {
    if (!data || data.type !== 'coppice.data') return;
    const p = data.pando && typeof data.pando === 'object' ? data.pando : null;
    const note = typeof data.notice === 'string' ? data.notice : '';
    if (!p) { status.textContent = note || 'Reading the memory…'; return; }
    if (!shown || shown.store !== p.store || (shown.branch || '') !== (p.branch || '')) trail = [];
    shown = p;
    drawBar(p);
    const n = drawStrip(p);
    drawBranches(p);
    drawToday(p);
    const z = data.pandoZoom && typeof data.pandoZoom === 'object' ? data.pandoZoom : null;
    if (z && !trail.includes(z.id)) trail = [z.id];
    drawZoom(z);
    const msgs = p.status && Number.isInteger(p.status.messages) ? p.status.messages : 0;
    status.textContent = note || (n ? msgs + ' messages. Click any part to read it.' : 'Nothing in this memory yet.');
  };
  return { render };
}

function boot() {
  const framed = window.parent && window.parent !== window;
  const id = (k) => document.getElementById('pando-' + k);
  const view = mountPando(
    { bar: id('bar'), status: id('status'), strip: id('strip'), zoom: id('zoom'), branches: id('branches'), today: id('today') },
    { post: (msg) => { if (framed) window.parent.postMessage(msg, '*'); } },
  );
  window.addEventListener('message', (e) => {
    if (framed && e.source === window.parent) view.render(e.data);
  });
  window.addEventListener('keydown', (e) => {
    if (framed && e.key === 'Escape' && !e.defaultPrevented) window.parent.postMessage({ type: 'close' }, '*');
  });
}

// A page boots once its body exists. A plain import, as in a test, does
// not.
if (typeof document !== 'undefined' && document.body) {
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', boot);
  else boot();
}
