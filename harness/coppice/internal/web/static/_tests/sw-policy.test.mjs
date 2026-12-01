import test from 'node:test';
import assert from 'node:assert/strict';
import { SHELL, shouldCache } from '../sw-policy.js';

test('SHELL caches the modular shell entrypoint and views', () => {
  for (const p of ['/', '/styles.css', '/core/bus.js', '/core/shell.js', '/core/grid.js', '/views/workbench.js', '/views/canopy.js']) {
    assert.ok(SHELL.includes(p), `SHELL missing ${p}`);
    assert.equal(shouldCache(p), true);
  }
});

test('shouldCache never caches live API routes or lazy skin WebPs', () => {
  for (const p of ['/api/state', '/api/ask/answer', '/api/qr.svg', '/ws', '/skins/kyoto-garden/sprites/k01.webp', '/skins/roman-villa/b01.webp']) {
    assert.equal(shouldCache(p), false);
  }
});
