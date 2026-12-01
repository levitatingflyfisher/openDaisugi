// web.mjs: the unified coppice operator web console, driven in headless
// chromium like an operator would.
//
//   node web.mjs BASE_URL TOKEN SHOTS_DIR
//
// BASE_URL serves the web console and TOKEN signs in via #t=TOKEN, the way a
// scanned pairing link does. run.sh has already started the scratch server and
// created the panes "e2e shell", "e2e ask" (with a warden ask held on it) and
// "e2e trust" (fake-trust.sh showing claude's folder trust screen). Every
// check that fails saves a screenshot named after it and causes exit 1.
import { chromium } from 'playwright';
import { chmodSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import path from 'node:path';

// rpcCall sends one command to the scratch server as the operator.
function rpcCall(cmd, fields = {}) {
  if (!process.env.sock) throw new Error('no $sock: run web.mjs through run.sh');
  const rpc = fileURLToPath(new URL('./rpc.mjs', import.meta.url));
  return execFileSync('node', [rpc, process.env.sock, 'call', cmd, JSON.stringify(fields)], { encoding: 'utf8' });
}

// rpcReport sends a warden state report for one pane on the scratch server.
function rpcReport(pane, fields, state, detail) {
  if (!process.env.sock) throw new Error('no $sock: run web.mjs through run.sh');
  const rpc = fileURLToPath(new URL('./rpc.mjs', import.meta.url));
  return execFileSync('node', [rpc, process.env.sock, 'report', pane, JSON.stringify(fields), state, detail], { encoding: 'utf8' });
}

// writeWardenAsk writes a warden ask file with 0700/0600 permissions so
// POST /api/ask/answer validates and records a real answer file on disk.
function writeWardenAsk(toolUseId, nonce, tier = 'undoable') {
  const e2eDir = process.env.E2E_DIR;
  if (!e2eDir) throw new Error('no $E2E_DIR: run web.mjs through run.sh');
  const wardenRoot = path.join(e2eDir, 'warden');
  const asksDir = path.join(wardenRoot, 'asks');
  mkdirSync(asksDir, { recursive: true, mode: 0o700 });
  chmodSync(wardenRoot, 0o700);
  chmodSync(asksDir, 0o700);
  const now = Math.floor(Date.now() / 1000);
  const filePath = path.join(asksDir, `${toolUseId}.json`);
  writeFileSync(
    filePath,
    JSON.stringify({
      toolUseId,
      nonce,
      postedAt: now,
      deadline: now + 3600,
      tier,
      toolName: 'Bash',
      detail: 'git push origin main',
    }),
    { mode: 0o600 },
  );
  chmodSync(filePath, 0o600);
  return {
    askPath: filePath,
    answerPath: path.join(wardenRoot, 'answers', `${toolUseId}.json`),
  };
}

const [base, token, shots] = process.argv.slice(2);
if (!shots) {
  console.error('usage: node web.mjs BASE_URL TOKEN SHOTS_DIR');
  process.exit(2);
}
mkdirSync(shots, { recursive: true });

// Playwright turns the Chromium sandbox off by default; turn it on unless CI
// is set, where container kernels forbid user namespaces.
const sandbox = !process.env.CI;
if (!sandbox) console.log('e2e: CI is set, so the test browser runs with no sandbox');
const browser = await chromium.launch({ chromiumSandbox: sandbox });
const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
const page = await context.newPage();
const pageErrors = [];
page.on('pageerror', (e) => pageErrors.push(`desk pageerror: ${String(e)}`));
page.on('console', (m) => {
  if (m.type() === 'error') pageErrors.push(`desk console.error: ${m.text()}`);
});

let passed = 0;
let failed = 0;
const shot = (name, p = page) => p.screenshot({ path: path.join(shots, `web-${name}.png`) });
let failPage = page;

async function check(name, fn) {
  try {
    await fn();
    passed++;
    console.log(`ok   ${name}`);
  } catch (e) {
    failed++;
    console.log(`FAIL ${name}: ${e && e.message ? e.message.split('\n')[0] : e}`);
    try {
      await shot(`FAIL-${name.replace(/[^a-z0-9]+/gi, '-')}`, failPage);
    } catch {
      // The page may be closed; the failure line above is the evidence.
    }
  }
}

async function selectWorkbenchConv(pg, title) {
  const item = pg.locator('#wb-list [data-conv-id]', { hasText: title }).first();
  await item.waitFor({ state: 'visible', timeout: 15000 });
  await item.click();
  await pg.locator('#wb-header h1', { hasText: title }).waitFor({ timeout: 10000 });
}

// ---------------------------------------------------------------------------
// Desktop (1440x900)
// ---------------------------------------------------------------------------

await check('desktop loads and signs in via fragment token', async () => {
  await page.goto(`${base}/#t=${token}`, { waitUntil: 'load', timeout: 20000 });
  await page.locator('#app').waitFor({ state: 'visible', timeout: 10000 });
  await page.locator('#wb-layout').waitFor({ state: 'visible', timeout: 10000 });
  await page.locator('#auth-modal').waitFor({ state: 'hidden', timeout: 10000 });
  await page.waitForFunction(() => window.location.hash === '', null, { timeout: 5000 });
  await page.locator('#nav-approvals-badge', { hasText: '1' }).waitFor({ state: 'visible', timeout: 15000 });
  await page.locator('#host-pill', { hasText: '1 needs you' }).waitFor({ state: 'visible', timeout: 15000 });
});

await check('shell navigation tabs, theme toggle, palette, pair and settings modals work', async () => {
  for (const [view, label] of [
    ['workbench', 'Workbench'],
    ['approvals', 'Approvals'],
    ['rooms', 'Rooms'],
    ['fleet', 'Fleet'],
    ['canopy', 'Canopy'],
  ]) {
    await page.locator(`.view-nav .nav-tab[data-view="${view}"]`, { hasText: label }).waitFor({ state: 'visible', timeout: 5000 });
  }

  // Theme toggle persists to dataset.theme and localStorage.
  const initialTheme = await page.evaluate(() => document.documentElement.dataset.theme);
  await page.locator('#btn-theme').click();
  const nextTheme = await page.evaluate(() => document.documentElement.dataset.theme);
  if (nextTheme === initialTheme) throw new Error(`theme did not toggle from ${initialTheme}`);
  const storedTheme = await page.evaluate(() => localStorage.getItem('coppice-theme'));
  if (storedTheme !== nextTheme) throw new Error(`stored theme ${storedTheme} !== ${nextTheme}`);
  await page.locator('#btn-theme').click();

  // Command palette opens via button and filters items, closes via Esc.
  await page.locator('#btn-palette').click();
  await page.locator('#palette-modal').waitFor({ state: 'visible', timeout: 5000 });
  await page.locator('#palette-input').fill('Canopy');
  await page.locator('#palette-list .palette-row', { hasText: 'View: Canopy' }).first().waitFor({ state: 'visible', timeout: 5000 });
  await page.keyboard.press('Escape');
  await page.locator('#palette-modal').waitFor({ state: 'hidden', timeout: 5000 });

  // Command palette also opens via ':' hotkey when focus is not on an input.
  await page.locator('.brand-name').click();
  await page.keyboard.press(':');
  await page.locator('#palette-modal').waitFor({ state: 'visible', timeout: 5000 });
  await page.locator('#palette-close').click();
  await page.locator('#palette-modal').waitFor({ state: 'hidden', timeout: 5000 });

  // Pair modal loads QR SVG and pairing URL.
  await page.locator('#btn-pair').click();
  await page.locator('#pair-modal').waitFor({ state: 'visible', timeout: 5000 });
  await page.waitForFunction(() => {
    const img = document.getElementById('pair-qr-img');
    return img && img.complete && img.naturalWidth > 0;
  }, null, { timeout: 10000 });
  const pairUrl = (await page.locator('#pair-url-text').textContent()) || '';
  if (!pairUrl.includes('127.0.0.1')) throw new Error(`unexpected pairing URL: ${pairUrl}`);
  await shot('pair-modal');
  await page.keyboard.press('Escape');
  await page.locator('#pair-modal').waitFor({ state: 'hidden', timeout: 5000 });

  // Settings modal probes local runtimes and CLIs.
  await page.locator('#btn-settings').click();
  await page.locator('#settings-modal').waitFor({ state: 'visible', timeout: 5000 });
  await page.locator('#settings-body', { hasText: 'Local Loopback Runtimes' }).waitFor({ timeout: 10000 });
  await page.locator('#settings-body', { hasText: 'Installed Agent CLIs' }).waitFor({ timeout: 5000 });
  await shot('settings-modal');
  await page.locator('#settings-close').click();
  await page.locator('#settings-modal').waitFor({ state: 'hidden', timeout: 5000 });
});

await check('workbench lists all run.sh panes, shows live PTY and executes typed command', async () => {
  for (const title of ['e2e shell', 'e2e ask', 'e2e trust']) {
    await page.locator('#wb-list [data-conv-id]', { hasText: title }).first().waitFor({ state: 'visible', timeout: 15000 });
  }

  // e2e trust shows Claude's trust screen in the live PTY mirror and enters Needs You.
  await selectWorkbenchConv(page, 'e2e trust');
  await page.locator('#wb-pty-mirror').waitFor({ timeout: 15000 });
  await page.waitForFunction(
    () => (document.getElementById('wb-pty-mirror')?.textContent || '').includes('Yes, I trust this folder'),
    null,
    { timeout: 15000 },
  );
  await page.locator('#wb-list [data-conv-id].needs', { hasText: 'e2e trust' }).first().waitFor({ timeout: 15000 });
  await shot('workbench-trust');

  // e2e ask shows the inline approval banner above the composer; plain Enter never approves.
  await selectWorkbenchConv(page, 'e2e ask');
  const banner = page.locator('#wb-approval-slot .wb-inline-approval');
  await banner.waitFor({ state: 'visible', timeout: 10000 });
  await banner.locator('.wb-ap-cmd', { hasText: 'git push origin main' }).waitFor({ timeout: 5000 });
  await banner.locator('#wb-ap-allow', { hasText: 'Approve command' }).waitFor({ timeout: 5000 });
  await banner.locator('#wb-ap-deny', { hasText: 'Deny' }).waitFor({ timeout: 5000 });
  await page.locator('#wb-input').click();
  await page.locator('#wb-input').press('Enter');
  await banner.waitFor({ state: 'visible', timeout: 5000 });
  await shot('workbench-ask');

  // e2e shell attaches live PTY, takes typed command via composer, and echoes output.
  await selectWorkbenchConv(page, 'e2e shell');
  await page.locator('#wb-ws-indicator', { hasText: 'Live' }).waitFor({ timeout: 10000 });
  await page.locator('#wb-pty-canvas').waitFor({ state: 'visible', timeout: 10000 });
  await page.locator('#wb-input').fill('echo typed-in-workbench');
  await page.locator('#wb-input').press('Enter');
  await page.waitForFunction(
    () => (document.getElementById('wb-pty-mirror')?.textContent || '').split('typed-in-workbench').length > 2,
    null,
    { timeout: 15000 },
  );
  await shot('workbench');

  // Draft persists across conversation switches and shows the draft indicator.
  await page.locator('#wb-input').fill('unsent workbench draft');
  await selectWorkbenchConv(page, 'e2e ask');
  await page.locator('#wb-list [data-conv-id]', { hasText: 'e2e shell' }).locator('.wb-draft-dot', { hasText: 'draft' }).waitFor({ timeout: 5000 });
  await selectWorkbenchConv(page, 'e2e shell');
  const restored = await page.locator('#wb-input').inputValue();
  if (restored !== 'unsent workbench draft') throw new Error(`draft not restored: ${JSON.stringify(restored)}`);
  await page.locator('#wb-input').fill('');
});

await check('workbench creates a new conversation from the sidebar form', async () => {
  const dir = path.join(process.env.E2E_DIR || '', 'proj', 'alpha');
  await page.locator('#wb-new-toggle').click();
  await page.locator('#wb-new-form').waitFor({ state: 'visible', timeout: 5000 });
  await page.locator('#wb-new-title').fill('e2e created');
  await page.locator('#wb-new-agent').selectOption('shell');
  await page.locator('#wb-new-ws').fill(dir);
  await page.locator('#wb-new-submit').click();
  await page.locator('#wb-new-form').waitFor({ state: 'hidden', timeout: 10000 });
  await page.locator('#wb-list [data-conv-id]', { hasText: 'e2e created' }).first().waitFor({ state: 'visible', timeout: 15000 });
  await page.locator('#wb-header h1', { hasText: 'e2e created' }).waitFor({ timeout: 10000 });
});

await check('fleet renders host metrics, filters conversations and opens selected row in workbench', async () => {
  await page.locator('.view-nav .nav-tab[data-view="fleet"]').click();
  await page.locator('#fl-host', { hasText: 'Load' }).waitFor({ state: 'visible', timeout: 10000 });
  await page.locator('#fl-host', { hasText: 'RAM' }).waitFor({ timeout: 5000 });
  for (const title of ['e2e shell', 'e2e ask', 'e2e trust', 'e2e created']) {
    await page.locator('.fl-table tbody tr[data-fl-conv]', { hasText: title }).first().waitFor({ state: 'visible', timeout: 10000 });
  }
  await shot('fleet');

  // Filter to Needs You and verify e2e ask and e2e trust remain.
  await page.locator('[data-fl-filter="needs_you"]').click();
  await page.locator('.fl-table tbody tr[data-fl-conv]', { hasText: 'e2e ask' }).first().waitFor({ timeout: 5000 });
  await page.locator('.fl-table tbody tr[data-fl-conv]', { hasText: 'e2e trust' }).first().waitFor({ timeout: 5000 });
  await page.locator('[data-fl-filter="all"]').click();

  // Search filters by conversation title and clicking row opens Workbench.
  await page.locator('#fl-search').fill('e2e shell');
  const matching = await page.locator('.fl-table tbody tr[data-fl-conv]').count();
  if (matching !== 1) throw new Error(`expected 1 matching fleet row for e2e shell, got ${matching}`);
  await page.locator('.fl-table tbody tr[data-fl-conv]', { hasText: 'e2e shell' }).first().click();
  await page.locator('#wb-header h1', { hasText: 'e2e shell' }).waitFor({ timeout: 10000 });
});

await check('rooms creates willow rooms, posts messages and guards unsent drafts', async () => {
  await page.locator('.view-nav .nav-tab[data-view="rooms"]').click();
  await page.locator('#rm-new-btn').waitFor({ state: 'visible', timeout: 10000 });

  // Create release-qa room and post a message.
  await page.locator('#rm-new-btn').click();
  await page.locator('#rm-new-name').fill('release-qa');
  await page.locator('#rm-new-form button[type="submit"]').click();
  await page.locator('#rm-list [data-rm-name="release-qa"]').waitFor({ state: 'visible', timeout: 10000 });
  await page.locator('#rm-head .rm-detail-title', { hasText: 'release-qa' }).waitFor({ timeout: 10000 });

  await page.locator('#rm-input').fill('Ship checklist ready');
  await page.locator('#rm-post-btn').click();
  await page.locator('#rm-feed .rm-event', { hasText: 'Ship checklist ready' }).first().waitFor({ state: 'visible', timeout: 10000 });
  await shot('rooms');

  // Create second room and verify unsent-draft guard when switching back.
  await page.locator('#rm-new-btn').click();
  await page.locator('#rm-new-name').fill('ops-handoff');
  await page.locator('#rm-new-form button[type="submit"]').click();
  await page.locator('#rm-head .rm-detail-title', { hasText: 'ops-handoff' }).waitFor({ timeout: 10000 });

  // Click composer so pointer leaves the room list and any 120ms coyote-time
  // hover tooltip closes before clicking release-qa.
  await page.locator('#rm-input').click();
  await page.locator('#rm-input').fill('pending handoff note');
  await page.waitForTimeout(200);
  await page.locator('#rm-list [data-rm-name="release-qa"]').click();
  await page.locator('.rm-guard-banner').waitFor({ state: 'visible', timeout: 5000 });
  await page.locator('#rm-guard-go').click();
  await page.locator('#rm-head .rm-detail-title', { hasText: 'release-qa' }).waitFor({ timeout: 5000 });
});

await check('canopy renders spatial canvas, switches skins, opens inspector and accessible list', async () => {
  await page.locator('.view-nav .nav-tab[data-view="canopy"]').click();
  await page.locator('#cn-canvas').waitFor({ state: 'visible', timeout: 10000 });
  await page.waitForTimeout(500);

  const drawn = await page.evaluate(() => {
    const c = document.getElementById('cn-canvas');
    if (!c || c.width === 0 || c.height === 0) return 0;
    const ctx = c.getContext('2d');
    const px = ctx.getImageData(0, 0, c.width, c.height).data;
    const seen = new Set();
    for (let i = 0; i < px.length; i += 4 * 127) {
      seen.add(`${px[i]},${px[i + 1]},${px[i + 2]}`);
    }
    return seen.size;
  });
  if (drawn < 6) throw new Error(`canopy canvas looks blank (${drawn} distinct colors)`);
  await shot('canopy-kyoto');

  // RAM pill popover opens cleanly.
  await page.locator('#cn-ram-pill').click();
  await page.locator('#cn-ram-popover').waitFor({ state: 'visible', timeout: 5000 });
  await page.locator('#cn-ram-pill').click();
  await page.locator('#cn-ram-popover').waitFor({ state: 'hidden', timeout: 5000 });

  // Switch skin to Roman Villa and back to Kyoto.
  await page.locator('#cn-skin-roman').click();
  await page.waitForFunction(
    () => document.getElementById('cn-skin-roman')?.getAttribute('aria-pressed') === 'true',
    null,
    { timeout: 5000 },
  );
  await page.waitForTimeout(400);
  await shot('canopy-roman');
  await page.locator('#cn-skin-kyoto').click();
  await page.waitForFunction(
    () => document.getElementById('cn-skin-kyoto')?.getAttribute('aria-pressed') === 'true',
    null,
    { timeout: 5000 },
  );

  // Speed-Run HUD toggles open and closed.
  await page.locator('#cn-speedrun-toggle').click();
  await page.locator('#cn-speedrun-hud').waitFor({ state: 'visible', timeout: 5000 });
  await page.locator('#cn-speedrun-toggle').click();
  await page.locator('#cn-speedrun-hud').waitFor({ state: 'hidden', timeout: 5000 });

  // Residents inspector and Willow rooms legend inspector open cleanly.
  await page.locator('#cn-residents-toggle').click();
  await page.locator('#cn-inspector').waitFor({ state: 'visible', timeout: 5000 });
  await page.locator('#cn-inspector', { hasText: 'Planner' }).waitFor({ timeout: 5000 });
  await shot('canopy-inspector');
  await page.locator('#cn-legend-rooms').click();
  await page.locator('#cn-inspector', { hasText: 'release-qa' }).waitFor({ timeout: 5000 });

  // Accessible list renders live state and toggles back to map.
  await page.locator('#cn-list-toggle').click();
  await page.locator('#cn-list-view').waitFor({ state: 'visible', timeout: 5000 });
  await page.locator('#cn-list-view', { hasText: 'release-qa' }).waitFor({ timeout: 5000 });
  await page.locator('#cn-list-toggle').click();
  await page.locator('#cn-list-view').waitFor({ state: 'hidden', timeout: 5000 });
});

await check('approvals shows pending warden ask, records decision on disk and clears when resolved', async () => {
  await page.locator('.view-nav .nav-tab[data-view="approvals"]').click();
  await page.locator('#ap-view .ap-card').waitFor({ state: 'visible', timeout: 10000 });
  await page.locator('.ap-card h2', { hasText: 'e2e ask' }).waitFor({ timeout: 5000 });
  await page.locator('.ap-card .ap-code', { hasText: 'git push origin main' }).waitFor({ timeout: 5000 });
  await page.locator('#ap-allow-once').waitFor({ state: 'visible', timeout: 5000 });
  await page.locator('#ap-allow-task').waitFor({ state: 'visible', timeout: 5000 });
  await page.locator('#ap-deny').waitFor({ state: 'visible', timeout: 5000 });
  await shot('approvals-pending');

  // Put the matching warden ask file on disk so POST /api/ask/answer writes the
  // real answer file with nonce verification, then resolve the pane state.
  const nonce = 'e2e-nonce-toolu1';
  const { answerPath } = writeWardenAsk('toolu_e2e1', nonce, 'undoable');
  await page.locator('#ap-allow-once').click();
  await page.locator('.ap-side-panel .ap-resolved-row', { hasText: 'Approved' }).first().waitFor({ timeout: 10000 });

  const ans = JSON.parse(readFileSync(answerPath, 'utf8'));
  if (ans.decision !== 'allow' || ans.nonce !== nonce || ans.toolUseId !== 'toolu_e2e1') {
    throw new Error(`unexpected warden answer file: ${JSON.stringify(ans)}`);
  }

  // Simulate the warden hook clearing the ask after consuming the answer file.
  const askPane = process.env.ask;
  if (!askPane) throw new Error('missing $ask pane id from run.sh');
  rpcReport(askPane, { mode: 'enforcing', verdict: { decision: 'allow', tool: 'Bash' }, ask: null }, 'idle', 'verdict=allow');

  await page.locator('#ap-view .empty-state h2', { hasText: 'No pending approvals' }).waitFor({ timeout: 15000 });
  await page.waitForFunction(
    () => {
      const b = document.getElementById('nav-approvals-badge');
      return Boolean(b && b.hidden && b.textContent === '0');
    },
    null,
    { timeout: 10000 },
  );
  await shot('approvals-clear');
});

await check('fake steward starts, appears in workbench and replies to a sent message', async () => {
  rpcCall('floor.steward', { harness: 'claude' });
  await page.locator('.view-nav .nav-tab[data-view="workbench"]').click();
  await page.locator('#wb-list [data-conv-id]', { hasText: 'steward' }).first().waitFor({ state: 'visible', timeout: 20000 });
  await selectWorkbenchConv(page, 'steward');
  await page.waitForFunction(
    () => (document.getElementById('wb-pty-mirror')?.textContent || '').includes('\u276f'),
    null,
    { timeout: 15000 },
  );

  // Verify the steward's initial transcript reply arrived in floor.chat.
  const deadline1 = Date.now() + 20000;
  let initialChat = '';
  while (Date.now() < deadline1) {
    initialChat = rpcCall('floor.chat', { limit: 10 });
    if (initialChat.includes('I can see e2e shell on the floor.')) break;
    await page.waitForTimeout(300);
  }
  if (!initialChat.includes('I can see e2e shell on the floor.')) {
    throw new Error(`steward greeting missing from floor.chat: ${initialChat.slice(0, 400)}`);
  }

  // Send a real message through the Workbench composer to the steward.
  await page.locator('#wb-input').fill('please look at the e2e parser');
  await page.locator('#wb-input').press('Enter');

  const deadline2 = Date.now() + 25000;
  let replyChat = '';
  while (Date.now() < deadline2) {
    replyChat = rpcCall('floor.chat', { limit: 15 });
    if (replyChat.includes('please look at the e2e parser') && replyChat.includes('Got it. I asked e2e shell to look.')) break;
    await page.waitForTimeout(300);
  }
  if (!replyChat.includes('Got it. I asked e2e shell to look.')) {
    throw new Error(`steward reply missing from floor.chat: ${replyChat.slice(0, 500)}`);
  }
  await shot('workbench-steward');
});

// ---------------------------------------------------------------------------
// Mobile (390x844, touch)
// ---------------------------------------------------------------------------

const phone = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });
const p = await phone.newPage();
failPage = p;
p.on('pageerror', (e) => pageErrors.push(`mobile pageerror: ${String(e)}`));
p.on('console', (m) => {
  if (m.type() === 'error') pageErrors.push(`mobile console.error: ${m.text()}`);
});

const assertNoOverflow = async (label) => {
  const scroll = await p.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  if (scroll > 1) throw new Error(`${label}: horizontal overflow of ${scroll}px at 390px`);
};

await check('mobile signs in via fragment token with zero horizontal overflow', async () => {
  await p.goto(`${base}/#t=${token}`, { waitUntil: 'load', timeout: 20000 });
  await p.locator('#app').waitFor({ state: 'visible', timeout: 10000 });
  await p.locator('#auth-modal').waitFor({ state: 'hidden', timeout: 10000 });
  await p.locator('.mobile-nav').waitFor({ state: 'visible', timeout: 10000 });
  await p.locator('#wb-layout.list-collapsed').waitFor({ timeout: 10000 });
  await assertNoOverflow('mobile initial workbench');
});

await check('mobile workbench opens sidebar, selects e2e shell and executes typed command', async () => {
  await p.locator('#wb-list-toggle').click();
  await p.locator('#wb-list [data-conv-id]', { hasText: 'e2e shell' }).first().waitFor({ state: 'visible', timeout: 10000 });
  await p.locator('#wb-list [data-conv-id]', { hasText: 'steward' }).first().waitFor({ state: 'visible', timeout: 10000 });
  await p.locator('#wb-list [data-conv-id]', { hasText: 'e2e shell' }).first().click();
  await p.locator('#wb-header h1', { hasText: 'e2e shell' }).waitFor({ timeout: 10000 });
  await p.locator('#wb-layout.list-collapsed').waitFor({ timeout: 5000 });

  await p.locator('#wb-input').fill('echo typed-on-mobile');
  await p.locator('#wb-send-btn').click();
  await p.waitForFunction(
    () => (document.getElementById('wb-pty-mirror')?.textContent || '').split('typed-on-mobile').length > 2,
    null,
    { timeout: 15000 },
  );
  await assertNoOverflow('mobile workbench');
  await shot('mobile-workbench', p);
});

await check('mobile navigates approvals, rooms, fleet and canopy with zero overflow', async () => {
  // Approvals
  await p.locator('.mobile-nav .mobile-tab[data-view="approvals"]').click();
  await p.locator('#ap-view').waitFor({ state: 'visible', timeout: 10000 });
  await assertNoOverflow('mobile approvals');
  await shot('mobile-approvals', p);

  // Rooms: verify existing room & post a mobile message
  await p.locator('.mobile-nav .mobile-tab[data-view="rooms"]').click();
  await p.locator('#rm-list [data-rm-name="release-qa"]').waitFor({ state: 'visible', timeout: 10000 });
  await p.locator('#rm-list [data-rm-name="release-qa"]').click();
  await p.locator('#rm-feed .rm-event', { hasText: 'Ship checklist ready' }).first().waitFor({ timeout: 10000 });
  await p.locator('#rm-input').fill('hello from mobile');
  await p.locator('#rm-post-btn').click();
  await p.locator('#rm-feed .rm-event', { hasText: 'hello from mobile' }).first().waitFor({ timeout: 10000 });
  await assertNoOverflow('mobile rooms');
  await shot('mobile-rooms', p);

  // Fleet
  await p.locator('.mobile-nav .mobile-tab[data-view="fleet"]').click();
  await p.locator('.fl-table tbody tr[data-fl-conv]', { hasText: 'e2e shell' }).first().waitFor({ state: 'visible', timeout: 10000 });
  await assertNoOverflow('mobile fleet');
  await shot('mobile-fleet', p);

  // Canopy
  await p.locator('.mobile-nav .mobile-tab[data-view="canopy"]').click();
  await p.locator('#cn-canvas').waitFor({ state: 'visible', timeout: 10000 });
  await p.waitForTimeout(400);
  await assertNoOverflow('mobile canopy');
  await shot('mobile-canopy', p);
});

await phone.close();
await context.close();

await check('zero page errors and zero console errors across desktop and mobile', async () => {
  if (pageErrors.length) throw new Error(pageErrors.join(' | '));
});

await browser.close();
console.log(failed ? `${passed} passed, ${failed} web check(s) failed` : `web ok (${passed} passed, 0 failed)`);
process.exit(failed ? 1 : 0);
