import test from 'node:test';
import assert from 'node:assert/strict';
import {
  A2UI_VERSION,
  ALLOWED_SURFACE_COMPONENTS,
  buildAnnotateUIEvent,
  buildApprovalDiffUIEvent,
  buildParamFormUIEvent,
  clamp01,
  createDemoSurface,
  resolveSafeSameOriginMediaUrl,
  sortDataCardRows,
  validateSurfacePayload,
} from '../core/liquid_surface.js';
import { resolveInitialCanopyInspector } from '../views/canopy.js';

const SAMPLE_SHA = 'a'.repeat(64);
const SAMPLE_MEDIA_URL = `/api/media/${SAMPLE_SHA}`;

test('validateSurfacePayload accepts allow-listed A2UI v1.0 components', () => {
  assert.deepEqual(ALLOWED_SURFACE_COMPONENTS, [
    'ImageAnnotator',
    'ApprovalDiff',
    'ParamForm',
    'DataCard',
  ]);
  const demo = createDemoSurface(SAMPLE_MEDIA_URL);
  const res = validateSurfacePayload(demo);
  assert.equal(res.ok, true);
  assert.equal(res.rejected.length, 0);
  assert.equal(res.surface.version, A2UI_VERSION);
  assert.equal(res.surface.components.length, 4);
  assert.equal(res.surface.components[0].type, 'ImageAnnotator');
  assert.equal(res.surface.components[0].requiresUserActivation, true);
});

test('validateSurfacePayload drops unknown or script components fail-closed', () => {
  const onlyMalicious = validateSurfacePayload({
    version: 'a2ui-1.0',
    surface_id: 'xss_test',
    title: '<script>alert(1)</script>',
    components: [
      { type: 'RawHTML', html: '<script>window.pwn=1</script>' },
      { type: 'Script', code: 'alert(1)' },
      { type: 'Iframe', src: 'https://evil.example' },
    ],
  });
  assert.equal(onlyMalicious.ok, false);
  assert.equal(onlyMalicious.rejected.length, 3);

  const mixed = validateSurfacePayload({
    version: 'a2ui-1.0',
    surface_id: 'mixed_test',
    title: 'Mixed catalog',
    components: [
      { type: 'Script', code: 'alert(1)' },
      {
        type: 'DataCard',
        id: 'kpi_1',
        kpis: [{ label: 'Safe', value: '100%', tone: 'ok' }],
      },
    ],
  });
  assert.equal(mixed.ok, true);
  assert.equal(mixed.rejected.length, 1);
  assert.equal(mixed.surface.components.length, 1);
  assert.equal(mixed.surface.components[0].type, 'DataCard');
});

test('resolveSafeSameOriginMediaUrl allows only same-origin /api/media or media://sha256 handles', () => {
  assert.equal(resolveSafeSameOriginMediaUrl(SAMPLE_MEDIA_URL), SAMPLE_MEDIA_URL);
  assert.equal(resolveSafeSameOriginMediaUrl(`media://sha256:${SAMPLE_SHA}`), SAMPLE_MEDIA_URL);
  assert.equal(resolveSafeSameOriginMediaUrl('https://evil.example/a.png'), '');
  assert.equal(resolveSafeSameOriginMediaUrl('data:image/png;base64,AAAA'), '');
  assert.equal(resolveSafeSameOriginMediaUrl('javascript:alert(1)'), '');
  assert.equal(resolveSafeSameOriginMediaUrl('/api/media/../etc/passwd'), '');

  const badAnnot = validateSurfacePayload({
    version: 'a2ui-1.0',
    surface_id: 'bad_url',
    title: 'Bad image',
    components: [{ type: 'ImageAnnotator', media_url: 'https://evil.example/x.png' }],
  });
  assert.equal(badAnnot.ok, false);
});

test('buildAnnotateUIEvent normalizes and clamps [0, 1] bounding boxes', () => {
  assert.equal(clamp01(-0.5), 0);
  assert.equal(clamp01(1.8), 1);
  const ev = buildAnnotateUIEvent('surf_img_01', 'annot_1', `media://sha256:${SAMPLE_SHA}`, [
    { x: 0.12345, y: 0.25, w: 0.4, h: 0.3, label: 'button_area' },
    { x: 0.2, y: 0.2, w: 0, h: 0.1, label: 'degenerate' },
  ]);
  assert.equal(ev.type, 'ui_event');
  assert.equal(ev.action, 'annotate');
  assert.equal(ev.media_url, SAMPLE_MEDIA_URL);
  assert.equal(ev.boxes.length, 1);
  assert.deepEqual(ev.boxes[0], { x: 0.1235, y: 0.25, w: 0.4, h: 0.3, label: 'button_area' });
});

test('buildApprovalDiffUIEvent and buildParamFormUIEvent produce typed payloads', () => {
  const diffEv = buildApprovalDiffUIEvent('surf_diff', 'diff_1', 'approve', 'a7375d03', 'Looks solid');
  assert.deepEqual(diffEv, {
    type: 'ui_event',
    surface_id: 'surf_diff',
    widget_id: 'diff_1',
    action: 'approve',
    base_hash: 'a7375d03',
    comment: 'Looks solid',
  });

  const formEv = buildParamFormUIEvent('surf_params', 'form_1', {
    poll_seconds: 15,
    speech_brief: true,
    'bad key!': 'dropped',
  });
  assert.equal(formEv.action, 'submit');
  assert.deepEqual(formEv.values, { poll_seconds: 15, speech_brief: true });
});

test('sortDataCardRows sorts numerically and alphabetically in both directions', () => {
  const rows = [
    { model: 'Pixtral', vram: 8.8 },
    { model: 'Gemma E2B', vram: 3.9 },
    { model: 'Gemma E4B', vram: 6.9 },
  ];
  assert.deepEqual(
    sortDataCardRows(rows, 'vram', true, 'asc').map((r) => r.model),
    ['Gemma E2B', 'Gemma E4B', 'Pixtral'],
  );
  assert.deepEqual(
    sortDataCardRows(rows, 'vram', true, 'desc').map((r) => r.model),
    ['Pixtral', 'Gemma E4B', 'Gemma E2B'],
  );
});

test('resolveInitialCanopyInspector parses 5th surface mode with room and demo flags', () => {
  const parsed = resolveInitialCanopyInspector('?panel=surface&demo=1&room=ops&surface=surf_1');
  assert.equal(parsed.open, true);
  assert.equal(parsed.mode, 'surface');
  assert.equal(parsed.targetId, 'surf_1');
  assert.equal(parsed.roomName, 'ops');
  assert.equal(parsed.demo, true);
});
