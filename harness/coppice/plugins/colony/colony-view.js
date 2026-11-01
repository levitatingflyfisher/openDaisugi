// The colony on a canvas. With a mouse, a drag box sets the selection to
// the foragers inside it, a click on one forager selects it, and a double
// click opens it. A finger draws no box: a tap opens a forager, a long
// press selects it, and a drag scrolls the page. The floor page acts on the
// selection. The colony only shows it.
// A field no taller than a strip draws one evenly spaced row with each
// label cut to its slot, and a click or a tap there opens the agent. A
// strip never draws a box.
import { connect, boot, stateColor, stateWord } from '../_lib/view.js';
import { place, inBox, bar, quietFor, foragerAt, RADIUS, stripPlace, stripRadius, fitLabel, isStrip } from './colony.js';

const SEED = 1;
const MUTED = '#98a3a0';
const MARK = '#e8eae7';
const BAR_PX = 28;
const MOVE_PX = 4;
// LONG_MS is how long a finger rests on a forager to select it.
const LONG_MS = 500;
const WAITING = 'Open this view from the floor page. It shows what the floor page sends it.';

// clock is the page's own timer, for the long press.
const clock = {
  set: (fn, ms) => setTimeout(fn, ms),
  clear: (id) => clearTimeout(id),
};

export function mountColony(status, canvas, view, now, timer) {
  const time = now || (() => Date.now() / 1000);
  const later = timer || clock;
  let pos = [];
  let box = null;
  // touch is the finger on the field: where it went down, whether it
  // moved, and whether a long press already selected.
  let touch = null;
  status.textContent = WAITING;
  let strip = false;
  let radius = RADIUS;
  const draw = () => {
    const w = canvas.clientWidth || 600;
    const h = canvas.clientHeight || 400;
    const dpr = typeof window !== 'undefined' && Number(window.devicePixelRatio) > 0 ? Number(window.devicePixelRatio) : 1;
    canvas.width = Math.round(w * dpr);
    canvas.height = Math.round(h * dpr);
    const ctx = canvas.getContext('2d');
    if (typeof ctx.setTransform === 'function') ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, w, h);
    const panes = view.panes();
    strip = isStrip(canvas.clientHeight);
    radius = strip ? stripRadius(canvas.clientHeight) : RADIUS;
    pos = strip ? stripPlace(panes, w, h) : place(panes, w, h, SEED);
    const byId = new Map(panes.map((p) => [p.id, p]));
    const sel = new Set(view.sel());
    const t = time();
    ctx.font = (radius > RADIUS ? '13px' : '11px') + ' ui-monospace, Menlo, monospace';
    ctx.textBaseline = 'top';
    for (const p of pos) {
      const pane = byId.get(p.id);
      ctx.beginPath();
      ctx.arc(p.x, p.y, radius, 0, Math.PI * 2);
      ctx.fillStyle = stateColor(stateWord(pane.state));
      ctx.fill();
      if (sel.has(p.id)) {
        ctx.strokeStyle = MARK;
        ctx.beginPath();
        ctx.arc(p.x, p.y, radius + 3, 0, Math.PI * 2);
        ctx.stroke();
      }
      const len = bar(quietFor(pane, view.events(), t));
      if (len !== null) {
        ctx.fillStyle = MUTED;
        ctx.fillRect(p.x - BAR_PX / 2, p.y + radius + (strip ? 1 : 3), Math.max(1, len * BAR_PX), 2);
      }
      ctx.fillStyle = MUTED;
      if (strip) {
        const measure = (s) => ctx.measureText(s).width;
        const label = fitLabel(pane.label || p.id, p.slot - 6, measure);
        ctx.fillText(label, p.x - measure(label) / 2, p.y + radius + 4);
      } else {
        ctx.fillText(pane.label || p.id, p.x - BAR_PX / 2, p.y + radius + 7);
      }
    }
    if (box && !strip) {
      ctx.strokeStyle = MARK;
      ctx.strokeRect(box.x0, box.y0, box.x1 - box.x0, box.y1 - box.y0);
    }
    status.textContent = panes.length ? '' : 'No panes yet.';
  };
  const point = (e) => {
    const r = canvas.getBoundingClientRect();
    return { x: (e.clientX || 0) - r.left, y: (e.clientY || 0) - r.top };
  };
  // stripHit is the forager whose slot holds x on a strip, or ''.
  const stripHit = (x) => {
    const hit = pos.find((p) => Math.abs(p.x - x) <= p.slot / 2);
    return hit ? hit.id : '';
  };
  // hitAt is the forager a tap at p means: its slot on a strip, the dot
  // under it on the field.
  const hitAt = (p) => (strip ? stripHit(p.x) : foragerAt(pos, p.x, p.y));
  const endTouch = () => {
    if (touch && touch.wait !== null) later.clear(touch.wait);
    touch = null;
  };
  const isTouch = (e) => e && (e.pointerType === 'touch' || e.pointerType === 'pen');
  canvas.addEventListener('pointerdown', (e) => {
    const p = point(e);
    if (isTouch(e)) {
      endTouch();
      const t = { x0: p.x, y0: p.y, moved: false, long: false, wait: null };
      touch = t;
      // A finger that rests on a forager on the field selects it. A strip
      // only opens.
      if (!strip) {
        t.wait = later.set(() => {
          t.wait = null;
          if (touch !== t || t.moved) return;
          const id = foragerAt(pos, t.x0, t.y0);
          if (!id) return;
          t.long = true;
          view.setSel([id]);
          draw();
        }, LONG_MS);
      }
      return;
    }
    box = { x0: p.x, y0: p.y, x1: p.x, y1: p.y };
  });
  canvas.addEventListener('pointermove', (e) => {
    const p = point(e);
    if (touch) {
      if (Math.hypot(p.x - touch.x0, p.y - touch.y0) > MOVE_PX * 3) {
        touch.moved = true;
        if (touch.wait !== null) later.clear(touch.wait);
        touch.wait = null;
      }
      return;
    }
    if (!box) return;
    box.x1 = p.x;
    box.y1 = p.y;
    if (!strip) draw();
  });
  canvas.addEventListener('pointercancel', () => {
    endTouch();
    box = null;
    draw();
  });
  canvas.addEventListener('pointerup', () => {
    if (touch) {
      const t = touch;
      endTouch();
      if (t.moved || t.long) return;
      const id = hitAt({ x: t.x0, y: t.y0 });
      if (id) view.openPane(id);
      return;
    }
    const b = box;
    box = null;
    if (!b) return;
    if (strip) {
      // A strip opens the agent in a click; its slot is the target.
      const id = stripHit(b.x0);
      if (id && Math.hypot(b.x1 - b.x0, b.y1 - b.y0) <= MOVE_PX * 3) view.openPane(id);
      return;
    }
    if (Math.hypot(b.x1 - b.x0, b.y1 - b.y0) <= MOVE_PX) {
      const id = foragerAt(pos, b.x0, b.y0);
      view.setSel(id ? [id] : []);
    } else {
      view.setSel(inBox(pos, b));
    }
    draw();
  });
  canvas.addEventListener('dblclick', (e) => {
    const p = point(e);
    const id = foragerAt(pos, p.x, p.y);
    if (id) view.openPane(id);
  });
  view.onData(draw);
  return { draw };
}

boot(() => mountColony(
  document.getElementById('colony-status'),
  document.getElementById('colony-field'),
  connect(window),
));
