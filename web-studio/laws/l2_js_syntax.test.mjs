import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const buildDir = path.resolve(__dirname, '..', 'build');

function collectJsFiles(dir) {
  if (!fs.existsSync(dir)) return [];
  const out = [];
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      out.push(...collectJsFiles(full));
    } else if (/\.(js|mjs)$/i.test(entry.name)) {
      out.push(full);
    }
  }
  return out;
}

test('L2: every JS file in build/ passes node --check cleanly', () => {
  assert.ok(fs.existsSync(buildDir), 'web-studio/build/ directory must exist');
  const jsFiles = collectJsFiles(buildDir);
  assert.ok(jsFiles.length >= 3, `expected at least 3 JS modules, found ${jsFiles.length}`);

  for (const file of jsFiles) {
    const rel = path.relative(buildDir, file);
    assert.doesNotThrow(
      () => execFileSync(process.execPath, ['--check', file], { stdio: 'pipe' }),
      `L2 syntax check failed for ${rel}`
    );
  }
});

test('L2b: index.html has no inline <script>, inline <style>, or inline on* handlers (strict CSP)', () => {
  const indexPath = path.join(buildDir, 'index.html');
  assert.ok(fs.existsSync(indexPath), 'web-studio/build/index.html must exist');
  const html = fs.readFileSync(indexPath, 'utf8');

  assert.equal(/<style[\s>]/i.test(html), false, 'index.html must not contain inline <style> blocks');
  assert.equal(/\son[a-z]+\s*=/i.test(html), false, 'index.html must not contain inline on* event attributes');

  const scriptTags = html.match(/<script\b[^>]*>[\s\S]*?<\/script>/gi) || [];
  assert.ok(scriptTags.length >= 1, 'index.html must load at least one external module script');
  for (const tag of scriptTags) {
    assert.match(tag, /src\s*=\s*["'][^"']+["']/i, `script tag must have src attribute: ${tag}`);
    const inner = tag.replace(/^<script\b[^>]*>/i, '').replace(/<\/script>$/i, '').trim();
    assert.equal(inner, '', 'script tag with src must not contain inline code');
  }
});
