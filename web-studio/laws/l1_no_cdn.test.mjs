import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const buildDir = path.resolve(__dirname, '..', 'build');

function collectFiles(dir) {
  if (!fs.existsSync(dir)) return [];
  const out = [];
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      out.push(...collectFiles(full));
    } else if (/\.(html|css|js|mjs|svg)$/i.test(entry.name)) {
      out.push(full);
    }
  }
  return out;
}

test('L1: build/ exists and has zero external CDN script, stylesheet, font, or URL imports', () => {
  assert.ok(fs.existsSync(buildDir), 'web-studio/build/ directory must exist');
  const files = collectFiles(buildDir);
  assert.ok(files.length >= 4, `expected at least 4 build files, found ${files.length}`);

  const forbiddenPatterns = [
    /<script[^>]+src\s*=\s*["']https?:\/\//i,
    /<link[^>]+href\s*=\s*["']https?:\/\//i,
    /@import\s+(?:url\()?\s*["']?https?:\/\//i,
    /url\(\s*["']?https?:\/\//i,
    /fonts\.googleapis\.com/i,
    /fonts\.gstatic\.com/i,
    /cdn\.jsdelivr\.net/i,
    /unpkg\.com/i,
    /cdnjs\.cloudflare\.com/i,
    /esm\.sh/i,
  ];

  for (const file of files) {
    const content = fs.readFileSync(file, 'utf8');
    const rel = path.relative(buildDir, file);
    for (const pattern of forbiddenPatterns) {
      assert.equal(
        pattern.test(content),
        false,
        `L1 violation in ${rel}: matched forbidden external CDN pattern ${pattern}`
      );
    }
  }
});
