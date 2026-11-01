import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const cssPath = path.resolve(__dirname, '..', 'build', 'styles.css');

test('L6: CSS defines mobile responsive rules (<= 640px) and >= 44px touch targets', () => {
  assert.ok(fs.existsSync(cssPath), 'web-studio/build/styles.css must exist');
  const css = fs.readFileSync(cssPath, 'utf8');

  // Must contain a media query targeting <= 640px
  const mobileMediaMatch = css.match(/@media[^{]*max-width\s*:\s*(\d+)px/gi) || [];
  assert.ok(mobileMediaMatch.length >= 1, 'CSS must include a @media (max-width: <=640px) rule');
  const widths = mobileMediaMatch.map((m) => Number(m.match(/(\d+)px/i)[1]));
  assert.ok(widths.some((w) => w <= 640), `expected a mobile breakpoint <= 640px, found: ${widths.join(', ')}`);

  // Must enforce >= 44px touch target sizing (min-height: 44px or var(--touch-min) >= 44px)
  const touchVarMatch = css.match(/--touch-min\s*:\s*(\d+)px/i);
  const directMinHeights = [...css.matchAll(/min-height\s*:\s*(\d+)px/gi)].map((m) => Number(m[1]));
  const has44TouchVar = touchVarMatch && Number(touchVarMatch[1]) >= 44;
  const has44MinHeight = directMinHeights.some((px) => px >= 44);
  assert.ok(
    has44TouchVar || has44MinHeight,
    'CSS must define >= 44px touch targets via --touch-min or min-height: 44px+'
  );

  // Must support both light and dark themes
  assert.match(css, /prefers-color-scheme\s*:\s*dark/i, 'CSS must support prefers-color-scheme: dark');
  assert.match(css, /data-theme\s*=\s*["']?dark["']?/i, 'CSS must support explicit dark theme toggle');
  assert.match(css, /data-theme\s*=\s*["']?light["']?/i, 'CSS must support explicit light theme toggle');

  // Must include bottom navigation layout rule for phone
  assert.match(css, /\.bottom-nav\b/i, 'CSS must style the phone .bottom-nav');
});
