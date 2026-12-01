// Calm A2UI v1.0-aligned Declarative Liquid Inspector renderer for Canopy.
// Strictly fail-closed component catalog: zero eval, zero new Function, zero
// unsanitized innerHTML, zero inline style attributes (strict style-src 'self'
// and img-src 'self' CSP compliance).

export const A2UI_VERSION = 'a2ui-1.0';
export const ALLOWED_SURFACE_COMPONENTS = Object.freeze([
  'ImageAnnotator',
  'ApprovalDiff',
  'ParamForm',
  'DataCard',
]);

const ID_RE = /^[a-zA-Z0-9._-]{1,64}$/;
const HASH_RE = /^[a-zA-Z0-9._:-]{1,128}$/;
const MEDIA_URL_RE = /^\/api\/media\/[0-9a-f]{64}(\?thumb=1)?$/;
const MEDIA_HANDLE_RE = /^media:\/\/sha256:([0-9a-f]{64})$/;
const ALLOWED_FORM_KINDS = new Set(['range', 'checkbox', 'select', 'text', 'number']);
const ALLOWED_TONES = new Set(['ok', 'warn', 'danger', 'neutral']);

export function clamp01(n) {
  const v = Number(n);
  if (!Number.isFinite(v)) return 0;
  if (v < 0) return 0;
  if (v > 1) return 1;
  return Math.round(v * 10000) / 10000;
}

export function resolveSafeSameOriginMediaUrl(raw) {
  const s = String(raw || '').trim();
  if (!s) return '';
  if (MEDIA_URL_RE.test(s)) return s;
  const mh = MEDIA_HANDLE_RE.exec(s);
  if (mh) return `/api/media/${mh[1]}`;
  return '';
}

function cleanShortText(raw, maxLen = 160) {
  const s = String(raw ?? '').replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f]/g, '').trim();
  return s.length > maxLen ? s.slice(0, maxLen) : s;
}

function normalizeBox(raw) {
  if (!raw || typeof raw !== 'object') return null;
  const x = clamp01(raw.x);
  const y = clamp01(raw.y);
  const w = clamp01(raw.w);
  const h = clamp01(raw.h);
  if (w <= 0 || h <= 0) return null;
  const label = cleanShortText(raw.label || '', 80);
  return { x, y, w: Math.min(w, clamp01(1 - x)), h: Math.min(h, clamp01(1 - y)), label };
}

function validateImageAnnotator(comp, idx) {
  const mediaUrl = resolveSafeSameOriginMediaUrl(comp.media_url || comp.media_uri || comp.src);
  if (!mediaUrl) {
    return { ok: false, reason: 'ImageAnnotator requires same-origin /api/media/<sha256> URL' };
  }
  const boxes = Array.isArray(comp.boxes)
    ? comp.boxes.map(normalizeBox).filter(Boolean).slice(0, 32)
    : [];
  return {
    ok: true,
    component: {
      type: 'ImageAnnotator',
      id: ID_RE.test(String(comp.id || '')) ? String(comp.id) : `annotator_${idx + 1}`,
      label: cleanShortText(comp.label || 'Annotate image region', 120),
      media_url: mediaUrl,
      boxes,
      requiresUserActivation: true,
    },
  };
}

function validateApprovalDiff(comp, idx) {
  const baseHash = cleanShortText(comp.base_hash || 'HEAD', 128);
  if (!HASH_RE.test(baseHash)) {
    return { ok: false, reason: 'ApprovalDiff base_hash is invalid' };
  }
  const diff = String(comp.diff || '').slice(0, 64 * 1024);
  if (!diff.trim()) {
    return { ok: false, reason: 'ApprovalDiff diff text is empty' };
  }
  return {
    ok: true,
    component: {
      type: 'ApprovalDiff',
      id: ID_RE.test(String(comp.id || '')) ? String(comp.id) : `diff_${idx + 1}`,
      file: cleanShortText(comp.file || '', 160),
      summary: cleanShortText(comp.summary || '', 200),
      base_hash: baseHash,
      diff,
      allow_comment: comp.allow_comment !== false,
      requiresUserActivation: true,
    },
  };
}

function validateParamForm(comp, idx) {
  if (!Array.isArray(comp.fields) || comp.fields.length === 0) {
    return { ok: false, reason: 'ParamForm requires at least one field' };
  }
  const fields = [];
  for (const rawField of comp.fields.slice(0, 24)) {
    if (!rawField || typeof rawField !== 'object') continue;
    const name = String(rawField.name || '').trim();
    const kind = String(rawField.kind || rawField.type || '').trim().toLowerCase();
    if (!ID_RE.test(name) || !ALLOWED_FORM_KINDS.has(kind)) continue;
    const label = cleanShortText(rawField.label || name, 100);
    if (kind === 'range' || kind === 'number') {
      const min = Number.isFinite(Number(rawField.min)) ? Number(rawField.min) : 0;
      const max = Number.isFinite(Number(rawField.max)) ? Number(rawField.max) : 100;
      const step = Number.isFinite(Number(rawField.step)) && Number(rawField.step) > 0 ? Number(rawField.step) : 1;
      const rawVal = Number.isFinite(Number(rawField.value)) ? Number(rawField.value) : min;
      const value = Math.min(max, Math.max(min, rawVal));
      fields.push({
        name,
        kind,
        label,
        min,
        max,
        step,
        value,
        unit: cleanShortText(rawField.unit || '', 16),
      });
    } else if (kind === 'checkbox') {
      fields.push({ name, kind, label, value: Boolean(rawField.value) });
    } else if (kind === 'select') {
      const options = Array.isArray(rawField.options)
        ? rawField.options
            .slice(0, 24)
            .map((opt) => {
              if (typeof opt === 'string') {
                const v = cleanShortText(opt, 80);
                return v ? { value: v, label: v } : null;
              }
              if (opt && typeof opt === 'object') {
                const v = cleanShortText(opt.value ?? '', 80);
                const l = cleanShortText(opt.label ?? v, 80);
                return v ? { value: v, label: l || v } : null;
              }
              return null;
            })
            .filter(Boolean)
        : [];
      if (options.length === 0) continue;
      const desired = cleanShortText(rawField.value ?? '', 80);
      const value = options.some((o) => o.value === desired) ? desired : options[0].value;
      fields.push({ name, kind, label, options, value });
    } else {
      fields.push({
        name,
        kind: 'text',
        label,
        value: cleanShortText(rawField.value ?? '', 240),
        placeholder: cleanShortText(rawField.placeholder || '', 120),
      });
    }
  }
  if (fields.length === 0) {
    return { ok: false, reason: 'ParamForm contains no valid fields' };
  }
  return {
    ok: true,
    component: {
      type: 'ParamForm',
      id: ID_RE.test(String(comp.id || '')) ? String(comp.id) : `form_${idx + 1}`,
      title: cleanShortText(comp.title || '', 120),
      submit_label: cleanShortText(comp.submit_label || 'Apply', 40),
      fields,
      requiresUserActivation: true,
    },
  };
}

function validateDataCard(comp, idx) {
  const kpis = Array.isArray(comp.kpis)
    ? comp.kpis
        .slice(0, 8)
        .filter((k) => k && typeof k === 'object')
        .map((k) => ({
          label: cleanShortText(k.label || '', 64),
          value: cleanShortText(k.value ?? '', 48),
          delta: cleanShortText(k.delta || '', 32),
          tone: ALLOWED_TONES.has(String(k.tone || '')) ? String(k.tone) : 'neutral',
        }))
        .filter((k) => k.label || k.value)
    : [];

  const columns = Array.isArray(comp.columns)
    ? comp.columns
        .slice(0, 8)
        .filter((c) => c && typeof c === 'object' && ID_RE.test(String(c.key || '')))
        .map((c) => ({
          key: String(c.key),
          label: cleanShortText(c.label || c.key, 48),
          numeric: Boolean(c.numeric),
        }))
    : [];

  const rows = Array.isArray(comp.rows)
    ? comp.rows
        .slice(0, 50)
        .filter((r) => r && typeof r === 'object')
        .map((r) => {
          const cleanRow = {};
          for (const col of columns) {
            const val = r[col.key];
            if (typeof val === 'number' && Number.isFinite(val)) {
              cleanRow[col.key] = val;
            } else if (typeof val === 'boolean') {
              cleanRow[col.key] = val;
            } else {
              cleanRow[col.key] = cleanShortText(val ?? '', 120);
            }
          }
          return cleanRow;
        })
    : [];

  if (kpis.length === 0 && columns.length === 0) {
    return { ok: false, reason: 'DataCard requires kpis or columns' };
  }
  return {
    ok: true,
    component: {
      type: 'DataCard',
      id: ID_RE.test(String(comp.id || '')) ? String(comp.id) : `card_${idx + 1}`,
      title: cleanShortText(comp.title || '', 120),
      kpis,
      columns,
      rows,
    },
  };
}

/**
 * Validates an incoming A2UI v1.0 surface JSON payload fail-closed.
 * Unknown/malicious component types are dropped and recorded in `rejected`.
 */
export function validateSurfacePayload(raw) {
  const rejected = [];
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
    return { ok: false, error: 'Surface payload must be a JSON object.', surface: null, rejected };
  }
  if (String(raw.version || '').trim() !== A2UI_VERSION) {
    return {
      ok: false,
      error: `Unsupported surface version "${String(raw.version || '')}". Expected "${A2UI_VERSION}".`,
      surface: null,
      rejected,
    };
  }
  const surfaceId = String(raw.surface_id || '').trim();
  if (!ID_RE.test(surfaceId)) {
    return { ok: false, error: 'Invalid surface_id.', surface: null, rejected };
  }
  const title = cleanShortText(raw.title || '', 160);
  if (!title) {
    return { ok: false, error: 'Surface title is required.', surface: null, rejected };
  }
  if (!Array.isArray(raw.components) || raw.components.length === 0) {
    return { ok: false, error: 'Surface requires a non-empty components array.', surface: null, rejected };
  }

  const components = [];
  for (let i = 0; i < Math.min(raw.components.length, 16); i++) {
    const item = raw.components[i];
    if (!item || typeof item !== 'object') {
      rejected.push({ index: i, type: 'invalid', reason: 'Component entry must be an object' });
      continue;
    }
    const type = String(item.type || '').trim();
    if (!ALLOWED_SURFACE_COMPONENTS.includes(type)) {
      rejected.push({ index: i, type: type || 'unknown', reason: 'Component type not in A2UI allowlist' });
      continue;
    }
    let res = null;
    if (type === 'ImageAnnotator') res = validateImageAnnotator(item, i);
    else if (type === 'ApprovalDiff') res = validateApprovalDiff(item, i);
    else if (type === 'ParamForm') res = validateParamForm(item, i);
    else if (type === 'DataCard') res = validateDataCard(item, i);

    if (res && res.ok) {
      components.push(res.component);
    } else {
      rejected.push({ index: i, type, reason: res?.reason || 'Validation failed' });
    }
  }

  if (components.length === 0) {
    return {
      ok: false,
      error: 'No valid allow-listed components remained after validation.',
      surface: null,
      rejected,
    };
  }

  return {
    ok: true,
    error: '',
    rejected,
    surface: {
      version: A2UI_VERSION,
      surface_id: surfaceId,
      title,
      subtitle: cleanShortText(raw.subtitle || '', 160),
      components,
    },
  };
}

export function buildAnnotateUIEvent(surfaceId, widgetId, mediaUrl, boxes) {
  const cleanBoxes = (Array.isArray(boxes) ? boxes : [])
    .map(normalizeBox)
    .filter(Boolean)
    .map((b) => (b.label ? b : { x: b.x, y: b.y, w: b.w, h: b.h }));
  return {
    type: 'ui_event',
    surface_id: String(surfaceId || ''),
    widget_id: String(widgetId || 'annotator_1'),
    action: 'annotate',
    media_url: resolveSafeSameOriginMediaUrl(mediaUrl),
    boxes: cleanBoxes,
  };
}

export function buildApprovalDiffUIEvent(surfaceId, widgetId, action, baseHash, comment = '') {
  const act = action === 'approve' || action === 'deny' || action === 'comment' ? action : 'comment';
  const ev = {
    type: 'ui_event',
    surface_id: String(surfaceId || ''),
    widget_id: String(widgetId || 'diff_1'),
    action: act,
    base_hash: cleanShortText(baseHash || '', 128),
  };
  const cleanComment = cleanShortText(comment || '', 500);
  if (cleanComment) {
    ev.comment = cleanComment;
  }
  return ev;
}

export function buildParamFormUIEvent(surfaceId, widgetId, values) {
  const clean = {};
  if (values && typeof values === 'object') {
    for (const [k, v] of Object.entries(values)) {
      if (!ID_RE.test(k)) continue;
      if (typeof v === 'boolean') clean[k] = v;
      else if (typeof v === 'number' && Number.isFinite(v)) clean[k] = v;
      else clean[k] = cleanShortText(v ?? '', 240);
    }
  }
  return {
    type: 'ui_event',
    surface_id: String(surfaceId || ''),
    widget_id: String(widgetId || 'form_1'),
    action: 'submit',
    values: clean,
  };
}

export function sortDataCardRows(rows, key, numeric = false, dir = 'asc') {
  const list = Array.isArray(rows) ? [...rows] : [];
  const mul = dir === 'desc' ? -1 : 1;
  list.sort((a, b) => {
    const av = a?.[key];
    const bv = b?.[key];
    if (numeric || (typeof av === 'number' && typeof bv === 'number')) {
      const an = Number(av);
      const bn = Number(bv);
      const aOk = Number.isFinite(an);
      const bOk = Number.isFinite(bn);
      if (aOk && bOk) return (an - bn) * mul;
    }
    return String(av ?? '').localeCompare(String(bv ?? ''), undefined, { numeric: true }) * mul;
  });
  return list;
}

export function createDemoSurface(mediaUrl = '') {
  const safeMedia = resolveSafeSameOriginMediaUrl(mediaUrl);
  const components = [];
  if (safeMedia) {
    components.push({
      type: 'ImageAnnotator',
      id: 'annot_demo',
      label: 'Drag a normalized [0, 1] bounding box over a region of interest',
      media_url: safeMedia,
      boxes: [],
    });
  }
  components.push({
    type: 'ApprovalDiff',
    id: 'diff_demo',
    file: 'harness/coppice/internal/web/system_ram.go',
    summary: 'Add /proc/meminfo fallback when ram-checkin hud.json is stale',
    base_hash: 'a7375d03',
    diff: [
      '@@ -168,4 +168,7 @@ func (s *Server) readSystemRAM() SystemRAMSnapshot {',
      ' func (s *Server) readSystemRAM() SystemRAMSnapshot {',
      ' \tnow := s.opts.Now()',
      '-\treturn readRAMFromHUD(s.ramHUDPath(), now)',
      '+\tif snap, ok := readRAMFromHUD(s.ramHUDPath(), now); ok {',
      '+\t\treturn snap',
      '+\t}',
      '+\treturn readRAMFromProc(s.procDir(), now)',
      ' }',
    ].join('\n'),
  });
  components.push({
    type: 'ParamForm',
    id: 'params_demo',
    title: 'Runtime Tuning',
    submit_label: 'Apply Parameters',
    fields: [
      { name: 'poll_seconds', kind: 'range', label: 'RAM Poll Interval', min: 5, max: 60, step: 5, value: 15, unit: 's' },
      { name: 'speech_brief', kind: 'checkbox', label: 'Hands-Free Speech Brief', value: true },
      {
        name: 'triage_filter',
        kind: 'select',
        label: 'Default Triage Bucket',
        value: 'needs',
        options: [
          { value: 'needs', label: 'Needs Attention' },
          { value: 'active', label: 'Active Sessions' },
          { value: 'done', label: 'Completed' },
        ],
      },
    ],
  });
  components.push({
    type: 'DataCard',
    id: 'telemetry_demo',
    title: 'Local Model Roofline',
    kpis: [
      { label: 'Context Fold', value: '-27.5%', delta: '+6.3pp acc', tone: 'ok' },
      { label: 'Active VRAM', value: '6.9 GiB', delta: '10 GiB cap', tone: 'neutral' },
      { label: 'Audio TTFA', value: '340 ms', delta: 'local CPU', tone: 'ok' },
    ],
    columns: [
      { key: 'model', label: 'Model', numeric: false },
      { key: 'vram', label: 'VRAM (GiB)', numeric: true },
      { key: 'tok_s', label: 'Tok/s', numeric: true },
    ],
    rows: [
      { model: 'Gemma 4 E4B-it', vram: 6.9, tok_s: 98 },
      { model: 'Gemma 4 E2B-it', vram: 3.9, tok_s: 134 },
      { model: 'Pixtral 12B Q4', vram: 8.8, tok_s: 64 },
    ],
  });
  return {
    version: A2UI_VERSION,
    surface_id: 'demo_liquid_inspector',
    title: 'Liquid Inspector Surface',
    subtitle: 'Declarative A2UI v1.0 catalog (zero eval)',
    components,
  };
}

function el(tag, className = '', text = '') {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== '') node.textContent = String(text);
  return node;
}

function checkUserActivation(ev, opts) {
  if (opts?.allowSyntheticActivation) return true;
  if (!ev) return false;
  return ev.isTrusted !== false;
}

function renderImageAnnotatorWidget(surfaceId, comp, onEmit, opts) {
  const card = el('section', 'ls-widget ls-annotator');
  card.dataset.widgetId = comp.id;

  const head = el('div', 'ls-widget-head');
  head.appendChild(el('strong', 'ls-widget-title', comp.label || 'Image Annotator'));
  const countPill = el('span', 'status-pill state-idle', `${comp.boxes.length} box${comp.boxes.length === 1 ? '' : 'es'}`);
  head.appendChild(countPill);
  card.appendChild(head);

  const stage = el('div', 'ls-annot-stage');
  const img = document.createElement('img');
  img.className = 'ls-annot-img';
  img.src = comp.media_url;
  img.alt = comp.label || 'Annotated media';
  img.draggable = false;

  const canvas = document.createElement('canvas');
  canvas.className = 'ls-annot-canvas';
  canvas.setAttribute('aria-label', 'Click and drag to draw normalized bounding boxes');

  stage.appendChild(img);
  stage.appendChild(canvas);
  card.appendChild(stage);

  const controls = el('div', 'ls-annot-controls');
  const labelInput = document.createElement('input');
  labelInput.type = 'text';
  labelInput.className = 'text-input ls-annot-label-input';
  labelInput.placeholder = 'Optional box label (e.g. align_button)';
  labelInput.maxLength = 80;
  labelInput.setAttribute('aria-label', 'Bounding box label');
  controls.appendChild(labelInput);

  const boxList = el('div', 'ls-annot-list');
  controls.appendChild(boxList);

  const actions = el('div', 'ls-widget-actions');
  const clearBtn = el('button', 'btn btn-ghost cn-hit', 'Clear');
  clearBtn.type = 'button';
  const undoBtn = el('button', 'btn btn-ghost cn-hit', 'Undo');
  undoBtn.type = 'button';
  const sendBtn = el('button', 'btn btn-primary cn-hit ls-send-annot', 'Send Annotations');
  sendBtn.type = 'button';
  sendBtn.disabled = comp.boxes.length === 0;
  actions.appendChild(undoBtn);
  actions.appendChild(clearBtn);
  actions.appendChild(sendBtn);
  controls.appendChild(actions);
  card.appendChild(controls);

  let boxes = comp.boxes.map((b) => ({ ...b }));
  let draft = null;
  let dragging = false;

  function syncCanvasSize() {
    const rect = stage.getBoundingClientRect();
    const w = Math.max(1, Math.round(rect.width));
    const h = Math.max(1, Math.round(rect.height));
    const dpr = typeof window !== 'undefined' && window.devicePixelRatio ? Math.min(2, window.devicePixelRatio) : 1;
    if (canvas.width !== Math.round(w * dpr) || canvas.height !== Math.round(h * dpr)) {
      canvas.width = Math.round(w * dpr);
      canvas.height = Math.round(h * dpr);
    }
    const ctx = canvas.getContext('2d');
    if (ctx) {
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    }
    return { ctx, w, h };
  }

  function redraw() {
    const { ctx, w, h } = syncCanvasSize();
    if (ctx) {
      ctx.clearRect(0, 0, w, h);
      const drawOne = (b, idx, isDraft) => {
        const px = b.x * w;
        const py = b.y * h;
        const pw = b.w * w;
        const ph = b.h * h;
        ctx.save();
        ctx.lineWidth = isDraft ? 2 : 2.5;
        ctx.strokeStyle = isDraft ? '#e89e3c' : '#275e52';
        ctx.fillStyle = isDraft ? 'rgba(232, 158, 60, 0.16)' : 'rgba(39, 94, 82, 0.18)';
        ctx.fillRect(px, py, pw, ph);
        ctx.strokeRect(px, py, pw, ph);
        if (!isDraft) {
          const tag = b.label ? `#${idx + 1} ${b.label}` : `#${idx + 1}`;
          ctx.font = '600 11px system-ui, sans-serif';
          const tw = Math.min(w - 8, ctx.measureText(tag).width + 10);
          const ty = py >= 20 ? py - 20 : py + 2;
          ctx.fillStyle = '#275e52';
          ctx.fillRect(px, ty, tw, 18);
          ctx.fillStyle = '#fcfbf7';
          ctx.fillText(tag, px + 5, ty + 13);
        }
        ctx.restore();
      };
      boxes.forEach((b, i) => drawOne(b, i, false));
      if (draft) drawOne(draft, boxes.length, true);
    }

    countPill.textContent = `${boxes.length} box${boxes.length === 1 ? '' : 'es'}`;
    sendBtn.disabled = boxes.length === 0;
    undoBtn.disabled = boxes.length === 0;
    clearBtn.disabled = boxes.length === 0;

    boxList.textContent = '';
    boxes.forEach((b, i) => {
      const chip = el('div', 'ls-annot-chip');
      const coords = `(${b.x.toFixed(2)}, ${b.y.toFixed(2)}, ${b.w.toFixed(2)}x${b.h.toFixed(2)})`;
      chip.appendChild(el('span', 'ls-annot-chip-idx', `#${i + 1}`));
      chip.appendChild(el('span', 'ls-annot-chip-txt', b.label ? `${b.label} ${coords}` : coords));
      boxList.appendChild(chip);
    });
  }

  function pointerToNorm(e) {
    const rect = canvas.getBoundingClientRect();
    if (rect.width <= 0 || rect.height <= 0) return { x: 0, y: 0 };
    return {
      x: clamp01((e.clientX - rect.left) / rect.width),
      y: clamp01((e.clientY - rect.top) / rect.height),
    };
  }

  let origin = { x: 0, y: 0 };

  canvas.addEventListener('pointerdown', (e) => {
    e.preventDefault();
    dragging = true;
    origin = pointerToNorm(e);
    draft = { x: origin.x, y: origin.y, w: 0, h: 0, label: '' };
    if (typeof canvas.setPointerCapture === 'function') {
      try {
        canvas.setPointerCapture(e.pointerId);
      } catch (_) {
        // Ignore synthetic pointer capture errors.
      }
    }
    redraw();
  });

  canvas.addEventListener('pointermove', (e) => {
    if (!dragging || !draft) return;
    const cur = pointerToNorm(e);
    const x = Math.min(origin.x, cur.x);
    const y = Math.min(origin.y, cur.y);
    const w = Math.abs(cur.x - origin.x);
    const h = Math.abs(cur.y - origin.y);
    draft = { x: clamp01(x), y: clamp01(y), w: clamp01(w), h: clamp01(h), label: '' };
    redraw();
  });

  function finishDrag() {
    if (!dragging) return;
    dragging = false;
    if (draft && draft.w >= 0.015 && draft.h >= 0.015 && boxes.length < 32) {
      const lbl = cleanShortText(labelInput.value, 80);
      boxes.push({ x: draft.x, y: draft.y, w: draft.w, h: draft.h, label: lbl });
      labelInput.value = '';
    }
    draft = null;
    redraw();
  }

  canvas.addEventListener('pointerup', finishDrag);
  canvas.addEventListener('pointercancel', () => {
    dragging = false;
    draft = null;
    redraw();
  });

  img.addEventListener('load', () => redraw());

  undoBtn.addEventListener('click', () => {
    boxes.pop();
    redraw();
  });

  clearBtn.addEventListener('click', () => {
    boxes = [];
    redraw();
  });

  sendBtn.addEventListener('click', (e) => {
    if (!checkUserActivation(e, opts) || boxes.length === 0) return;
    const uiEvent = buildAnnotateUIEvent(surfaceId, comp.id, comp.media_url, boxes);
    onEmit(uiEvent, sendBtn);
  });

  if (typeof requestAnimationFrame === 'function') {
    requestAnimationFrame(() => redraw());
  }

  return card;
}

function renderApprovalDiffWidget(surfaceId, comp, onEmit, opts) {
  const card = el('section', 'ls-widget ls-diff');
  card.dataset.widgetId = comp.id;

  const head = el('div', 'ls-widget-head');
  head.appendChild(el('strong', 'ls-widget-title', comp.file || 'Unified Diff'));
  head.appendChild(el('code', 'cn-panel-hash', `base ${comp.base_hash}`));
  card.appendChild(head);

  if (comp.summary) {
    card.appendChild(el('p', 'ls-widget-copy', comp.summary));
  }

  const diffBox = el('div', 'ls-diff-code');
  diffBox.setAttribute('role', 'region');
  diffBox.setAttribute('aria-label', 'Unified diff lines');
  const lines = String(comp.diff || '').split('\n');
  for (const line of lines) {
    let cls = 'ls-diff-line';
    if (line.startsWith('+') && !line.startsWith('+++')) cls += ' is-add';
    else if (line.startsWith('-') && !line.startsWith('---')) cls += ' is-del';
    else if (line.startsWith('@@')) cls += ' is-hunk';
    diffBox.appendChild(el('div', cls, line || ' '));
  }
  card.appendChild(diffBox);

  let commentInput = null;
  if (comp.allow_comment) {
    commentInput = document.createElement('input');
    commentInput.type = 'text';
    commentInput.className = 'text-input ls-diff-comment';
    commentInput.placeholder = 'Optional review note...';
    commentInput.maxLength = 500;
    commentInput.setAttribute('aria-label', 'Diff review comment');
    card.appendChild(commentInput);
  }

  const actions = el('div', 'ls-widget-actions');
  const approveBtn = el('button', 'btn btn-approve cn-hit', 'Approve');
  approveBtn.type = 'button';
  const denyBtn = el('button', 'btn btn-danger cn-hit', 'Deny');
  denyBtn.type = 'button';
  const commentBtn = el('button', 'btn btn-ghost cn-hit', 'Comment');
  commentBtn.type = 'button';

  approveBtn.addEventListener('click', (e) => {
    if (!checkUserActivation(e, opts)) return;
    onEmit(buildApprovalDiffUIEvent(surfaceId, comp.id, 'approve', comp.base_hash, commentInput?.value || ''), approveBtn);
  });
  denyBtn.addEventListener('click', (e) => {
    if (!checkUserActivation(e, opts)) return;
    onEmit(buildApprovalDiffUIEvent(surfaceId, comp.id, 'deny', comp.base_hash, commentInput?.value || ''), denyBtn);
  });
  commentBtn.addEventListener('click', (e) => {
    if (!checkUserActivation(e, opts)) return;
    const note = cleanShortText(commentInput?.value || '', 500);
    if (!note) {
      commentInput?.focus();
      return;
    }
    onEmit(buildApprovalDiffUIEvent(surfaceId, comp.id, 'comment', comp.base_hash, note), commentBtn);
  });

  actions.appendChild(approveBtn);
  actions.appendChild(denyBtn);
  if (comp.allow_comment) actions.appendChild(commentBtn);
  card.appendChild(actions);

  return card;
}

function renderParamFormWidget(surfaceId, comp, onEmit, opts) {
  const form = el('form', 'ls-widget ls-param-form');
  form.dataset.widgetId = comp.id;

  if (comp.title) {
    const head = el('div', 'ls-widget-head');
    head.appendChild(el('strong', 'ls-widget-title', comp.title));
    form.appendChild(head);
  }

  const values = {};
  for (const field of comp.fields) {
    values[field.name] = field.value;
    const row = el('label', 'ls-form-field');
    const top = el('div', 'ls-form-label-row');
    top.appendChild(el('span', 'ls-form-label', field.label));

    if (field.kind === 'range') {
      const readout = el('code', 'ls-range-readout', `${field.value}${field.unit ? ' ' + field.unit : ''}`);
      top.appendChild(readout);
      row.appendChild(top);
      const input = document.createElement('input');
      input.type = 'range';
      input.className = 'ls-range-input';
      input.name = field.name;
      input.min = String(field.min);
      input.max = String(field.max);
      input.step = String(field.step);
      input.value = String(field.value);
      input.addEventListener('input', () => {
        const num = Number(input.value);
        values[field.name] = num;
        readout.textContent = `${num}${field.unit ? ' ' + field.unit : ''}`;
      });
      row.appendChild(input);
    } else if (field.kind === 'checkbox') {
      row.classList.add('is-toggle');
      const input = document.createElement('input');
      input.type = 'checkbox';
      input.className = 'ls-toggle-input';
      input.name = field.name;
      input.checked = Boolean(field.value);
      input.addEventListener('change', () => {
        values[field.name] = input.checked;
      });
      top.appendChild(input);
      row.appendChild(top);
    } else if (field.kind === 'select') {
      row.appendChild(top);
      const sel = document.createElement('select');
      sel.className = 'text-input ls-select-input';
      sel.name = field.name;
      for (const opt of field.options) {
        const o = document.createElement('option');
        o.value = opt.value;
        o.textContent = opt.label;
        if (opt.value === field.value) o.selected = true;
        sel.appendChild(o);
      }
      sel.addEventListener('change', () => {
        values[field.name] = sel.value;
      });
      row.appendChild(sel);
    } else if (field.kind === 'number') {
      row.appendChild(top);
      const input = document.createElement('input');
      input.type = 'number';
      input.className = 'text-input';
      input.name = field.name;
      input.min = String(field.min);
      input.max = String(field.max);
      input.step = String(field.step);
      input.value = String(field.value);
      input.addEventListener('input', () => {
        const num = Number(input.value);
        if (Number.isFinite(num)) values[field.name] = num;
      });
      row.appendChild(input);
    } else {
      row.appendChild(top);
      const input = document.createElement('input');
      input.type = 'text';
      input.className = 'text-input';
      input.name = field.name;
      input.value = String(field.value || '');
      if (field.placeholder) input.placeholder = field.placeholder;
      input.maxLength = 240;
      input.addEventListener('input', () => {
        values[field.name] = input.value;
      });
      row.appendChild(input);
    }
    form.appendChild(row);
  }

  const actions = el('div', 'ls-widget-actions');
  const submitBtn = el('button', 'btn btn-primary cn-hit ls-param-apply', comp.submit_label || 'Apply');
  submitBtn.type = 'submit';
  actions.appendChild(submitBtn);
  form.appendChild(actions);

  form.addEventListener('submit', (e) => {
    e.preventDefault();
    if (!checkUserActivation(e, opts)) return;
    onEmit(buildParamFormUIEvent(surfaceId, comp.id, values), submitBtn);
  });

  return form;
}

function renderDataCardWidget(comp) {
  const card = el('section', 'ls-widget ls-data-card');
  card.dataset.widgetId = comp.id;

  if (comp.title) {
    const head = el('div', 'ls-widget-head');
    head.appendChild(el('strong', 'ls-widget-title', comp.title));
    card.appendChild(head);
  }

  if (comp.kpis.length > 0) {
    const strip = el('div', 'ls-kpi-strip');
    for (const kpi of comp.kpis) {
      const tile = el('div', `ls-kpi-tile tone-${kpi.tone}`);
      tile.appendChild(el('span', 'ls-kpi-label', kpi.label));
      tile.appendChild(el('strong', 'ls-kpi-value', kpi.value));
      if (kpi.delta) tile.appendChild(el('span', 'ls-kpi-delta', kpi.delta));
      strip.appendChild(tile);
    }
    card.appendChild(strip);
  }

  if (comp.columns.length > 0) {
    let sortKey = comp.columns[0].key;
    let sortDir = 'asc';
    const wrap = el('div', 'ls-table-wrap');
    const table = el('table', 'ls-table');
    const thead = document.createElement('thead');
    const headRow = document.createElement('tr');
    const tbody = document.createElement('tbody');

    function renderBody() {
      const col = comp.columns.find((c) => c.key === sortKey);
      const ordered = sortDataCardRows(comp.rows, sortKey, Boolean(col?.numeric), sortDir);
      tbody.textContent = '';
      for (const row of ordered) {
        const tr = document.createElement('tr');
        for (const c of comp.columns) {
          const td = el('td', c.numeric ? 'is-num' : '', String(row[c.key] ?? ''));
          tr.appendChild(td);
        }
        tbody.appendChild(tr);
      }
      for (const thBtn of headRow.querySelectorAll('button')) {
        const k = thBtn.dataset.sortKey;
        const base = thBtn.dataset.sortLabel || k;
        thBtn.textContent = k === sortKey ? `${base} ${sortDir === 'asc' ? '▲' : '▼'}` : base;
      }
    }

    for (const col of comp.columns) {
      const th = document.createElement('th');
      const btn = el('button', 'ls-sort-btn', col.label);
      btn.type = 'button';
      btn.dataset.sortKey = col.key;
      btn.dataset.sortLabel = col.label;
      btn.addEventListener('click', () => {
        if (sortKey === col.key) {
          sortDir = sortDir === 'asc' ? 'desc' : 'asc';
        } else {
          sortKey = col.key;
          sortDir = 'asc';
        }
        renderBody();
      });
      th.appendChild(btn);
      headRow.appendChild(th);
    }
    thead.appendChild(headRow);
    table.appendChild(thead);
    table.appendChild(tbody);
    wrap.appendChild(table);
    card.appendChild(wrap);
    renderBody();
  }

  return card;
}

/**
 * Renders a validated A2UI v1.0 surface into `container` using strictly safe
 * DOM APIs (textContent only, zero innerHTML, zero eval).
 */
export function renderLiquidSurface(container, rawPayload, opts = {}) {
  if (!container) return { ok: false, error: 'Missing container' };
  container.textContent = '';

  const check = validateSurfacePayload(rawPayload);
  if (!check.ok || !check.surface) {
    const errBox = el('div', 'form-error', check.error || 'Rejected invalid surface payload.');
    container.appendChild(errBox);
    return check;
  }

  const surface = check.surface;
  const onEmit = (uiEvent, triggerBtn) => {
    if (typeof opts.onEvent === 'function') {
      opts.onEvent(uiEvent, surface, triggerBtn);
    }
  };

  if (check.rejected.length > 0) {
    const notice = el(
      'div',
      'ls-rejected-notice',
      `Dropped ${check.rejected.length} disallowed component${check.rejected.length === 1 ? '' : 's'} (strict A2UI v1.0 catalog).`,
    );
    container.appendChild(notice);
  }

  const stack = el('div', 'ls-surface-stack');
  for (const comp of surface.components) {
    if (comp.type === 'ImageAnnotator') {
      stack.appendChild(renderImageAnnotatorWidget(surface.surface_id, comp, onEmit, opts));
    } else if (comp.type === 'ApprovalDiff') {
      stack.appendChild(renderApprovalDiffWidget(surface.surface_id, comp, onEmit, opts));
    } else if (comp.type === 'ParamForm') {
      stack.appendChild(renderParamFormWidget(surface.surface_id, comp, onEmit, opts));
    } else if (comp.type === 'DataCard') {
      stack.appendChild(renderDataCardWidget(comp));
    }
  }
  container.appendChild(stack);

  return check;
}
