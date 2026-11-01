import test from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const coppiceUrl = pathToFileURL(path.resolve(__dirname, '..', 'build', 'coppice-state.js')).href;

test('L5: missing, blank, or unrecognized state source forces unknown and never fakes running/ok', async () => {
  const { resolvePaneState } = await import(coppiceUrl);

  const untrustedInputs = [
    { id: 'p1', rawState: 'running', source: null },
    { id: 'p2', rawState: 'ok', source: undefined },
    { id: 'p3', rawState: 'running', source: '' },
    { id: 'p4', rawState: 'working', source: '   ' },
    { id: 'p5', rawState: 'running', source: 'screen-guess' },
    { id: 'p6', rawState: 'ok', source: 'heuristic-5s' },
    { id: 'p7', rawState: '', source: 'warden-hook' },
    { id: 'p8', rawState: null, source: 'pane-poll' },
  ];

  for (const pane of untrustedInputs) {
    const resolved = resolvePaneState(pane);
    assert.equal(resolved.state, 'unknown', `pane ${pane.id} must resolve to unknown`);
    assert.equal(resolved.source, 'unknown', `pane ${pane.id} must have source=unknown`);
    assert.equal(resolved.trusted, false, `pane ${pane.id} must be marked untrusted`);
    assert.doesNotMatch(resolved.badgeText, /\b(running|ok|working)\b/i, `pane ${pane.id} badge must never fake running/ok`);
    assert.match(resolved.badgeText, /unknown/i, `pane ${pane.id} badge must clearly say unknown`);
  }
});

test('L5b: valid sources (warden-hook, pane-poll) preserve explicit state and source tag', async () => {
  const { resolvePaneState, createInitialCoppiceState } = await import(coppiceUrl);

  const hookPane = resolvePaneState({ id: 'a', rawState: 'waiting', source: 'warden-hook' });
  assert.equal(hookPane.state, 'waiting');
  assert.equal(hookPane.source, 'warden-hook');
  assert.equal(hookPane.trusted, true);
  assert.match(hookPane.badgeText, /warden-hook/);

  const pollPane = resolvePaneState({ id: 'b', rawState: 'idle', source: 'pane-poll' });
  assert.equal(pollPane.state, 'idle');
  assert.equal(pollPane.source, 'pane-poll');
  assert.equal(pollPane.trusted, true);
  assert.match(pollPane.badgeText, /pane-poll/);

  // Initial dataset must include at least one honest unknown-source pane to prove UI renders it
  const initial = createInitialCoppiceState();
  const resolvedAll = initial.panes.map((p) => resolvePaneState(p));
  assert.ok(resolvedAll.some((r) => r.state === 'unknown' && r.source === 'unknown'),
    'initial coppice roster should demonstrate at least one honest unknown-source pane');
  assert.ok(resolvedAll.some((r) => r.source === 'warden-hook'),
    'initial coppice roster should include a warden-hook pane');
});
