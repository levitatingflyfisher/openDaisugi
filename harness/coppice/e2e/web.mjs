// web.mjs: the web floor, driven in headless chromium like a person would.
//
//   node web.mjs BASE_URL TOKEN SHOTS_DIR
//
// BASE_URL serves the floor and TOKEN signs in, the way a scanned QR does.
// run.sh has made the panes "e2e shell", "e2e ask" (with a warden ask held on
// it) and "e2e trust" (fake-trust.sh, claude's folder trust screen). Every check
// that fails saves a screenshot named after it and exits 1. After the desk
// checks it starts the floor's steward, fake-steward.sh, through rpc.mjs
// on the scratch socket that run.sh exports as $sock, for the phone's chat.
import { chromium } from 'playwright';
import { mkdirSync, readFileSync } from 'node:fs';
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import path from 'node:path';

// rpcCall sends one command to the scratch server as the operator.
function rpcCall(cmd, fields) {
  if (!process.env.sock) throw new Error('no $sock: run web.mjs through run.sh');
  const rpc = fileURLToPath(new URL('./rpc.mjs', import.meta.url));
  return execFileSync('node', [rpc, process.env.sock, 'call', cmd, JSON.stringify(fields)], { encoding: 'utf8' });
}

const [base, token, shots] = process.argv.slice(2);
if (!shots) {
  console.error('usage: node web.mjs BASE_URL TOKEN SHOTS_DIR');
  process.exit(2);
}
mkdirSync(shots, { recursive: true });

// Playwright turns the Chromium sandbox off by default; turn it on. The one
// exception is a CI runner (CI is set there): its kernel forbids the user
// namespaces the sandbox needs, and Chromium then does not start at all. The
// page under test is this repo's own, served on loopback.
const sandbox = !process.env.CI;
if (!sandbox) console.log('e2e: CI is set, so the test browser runs with no sandbox');
const browser = await chromium.launch({ chromiumSandbox: sandbox });
const context = await browser.newContext({ viewport: { width: 1440, height: 900 } });
const page = await context.newPage();
const pageErrors = [];
page.on('pageerror', (e) => pageErrors.push(String(e)));
page.on('console', (m) => {
  if (m.type() === 'error') pageErrors.push(m.text());
});

let failed = 0;
const shot = (name, p = page) => p.screenshot({ path: path.join(shots, `web-${name}.png`) });
// failPage is the page a failed check's screenshot shows.
let failPage = page;
async function check(name, fn) {
  try {
    await fn();
    console.log(`ok   ${name}`);
  } catch (e) {
    failed++;
    console.log(`FAIL ${name}: ${e && e.message ? e.message.split('\n')[0] : e}`);
    try {
      await shot(`FAIL-${name.replace(/[^a-z0-9]+/gi, '-')}`, failPage);
    } catch {
      // The page may be gone; the failure line above is the evidence.
    }
  }
}

// openTile returns the window that shows the pane labelled label. The
// floor has fewer windows than panes, so when none shows it, a click on
// its roster row puts it in one.
async function openTile(label) {
  const t = page.locator('#tiles section').filter({ hasText: label }).first();
  if (!(await t.count())) await page.locator(`#roster >> text=${label}`).first().click();
  await t.waitFor({ timeout: 15000 });
  return t;
}

await check('the floor loads and signs in', async () => {
  await page.goto(`${base}/#t=${token}`, { waitUntil: 'load', timeout: 20000 });
  await page.waitForSelector('#roster', { timeout: 10000 });
});

await check('the roster lists every pane', async () => {
  for (const label of ['e2e shell', 'e2e ask', 'e2e trust']) {
    await page.locator(`#roster >> text=${label}`).first().waitFor({ timeout: 15000 });
  }
  await shot('roster');
});

// The queue is the top of the floor at every width: an agent that waits on the
// owner has a card with its name, the ask and the way to answer, and every
// agent is still one compact row below.
await check('the wide floor lists what needs the owner as cards above the rows', async () => {
  const needs = page.locator('#needs');
  await needs.locator('.card', { hasText: 'e2e ask' }).locator('button', { hasText: /deny/i }).first().waitFor({ timeout: 15000 });
  const trust = needs.locator('.card', { hasText: 'e2e trust' });
  await trust.locator('button', { hasText: 'Trust this folder' }).waitFor({ timeout: 15000 });
  await trust.locator('button', { hasText: 'Not now' }).waitFor({ timeout: 5000 });
  const above = await page.evaluate(() => document.getElementById('needs').getBoundingClientRect().bottom <= document.getElementById('roster').getBoundingClientRect().top + 1);
  if (!above) throw new Error('the cards are not above the rows');
  if (await page.locator('#roster .card.ask').count()) throw new Error('a card sits in the rows too');
  await shot('needs-desk');
});

await check('a tile shows the pane live and takes typed keys', async () => {
  const t = await openTile('e2e shell');
  await t.click();
  await page.keyboard.type('echo typed-in-a-tile', { delay: 10 });
  await page.keyboard.press('Enter');
  await page.waitForFunction(
    // The command line and its output: the text shows twice.
    () => [...document.querySelectorAll('#tiles section')].some((s) => s.textContent.split('typed-in-a-tile').length > 2),
    null,
    { timeout: 15000 },
  );
  await shot('tile');
});

await check('a warden ask shows its ask bar with Deny and Allow', async () => {
  await openTile('e2e ask');
  const bar = page.locator('.askbar:not(.trustbar)').filter({ hasText: 'git push origin main' }).first();
  await bar.waitFor({ timeout: 15000 });
  await bar.locator('button', { hasText: /deny/i }).first().waitFor({ timeout: 5000 });
  await bar.locator('button', { hasText: /allow/i }).first().waitFor({ timeout: 5000 });
  await shot('ask');
});

await check('the trust screen shows both answers, and Trust this folder answers it', async () => {
  await openTile('e2e trust');
  const bar = page.locator('.askbar.trustbar').first();
  await bar.waitFor({ timeout: 20000 });
  const yes = bar.locator('button', { hasText: 'Trust this folder' });
  await bar.locator('button', { hasText: 'Not now' }).waitFor({ timeout: 5000 });
  await shot('trust');
  await yes.click();
  // coppice moves the cursor down to "Yes, I trust this folder" and presses
  // Enter. fake-trust.sh then draws a prompt box, the pane reads idle and
  // the bar goes. Had the answer landed on "No, exit", the pane would end.
  await bar.waitFor({ state: 'detached', timeout: 20000 });
  const trusted = page.locator('#tiles section').filter({ hasText: 'e2e trust' }).first();
  await page.waitForFunction(
    () => [...document.querySelectorAll('#tiles section')].some((s) => s.textContent.includes('e2e trust') && s.textContent.includes('❯') && !s.textContent.includes('Quick safety check')),
    null,
    { timeout: 15000 },
  );
  if (/ended/.test(await trusted.textContent())) throw new Error('the trust pane ended: the answer was not yes');
  await shot('trusted');
});

await check('at 1440 the chat bar sits at the foot of the rail, above Recent, and no chat shows', async () => {
  const tell = page.locator('#rail #tell');
  await tell.waitFor({ state: 'visible', timeout: 5000 });
  if (await page.locator('#chat').isVisible()) throw new Error('the chat shows on the desk');
  if (await page.locator('#agents-fold').isVisible()) throw new Error('the agents fold shows on the desk');
  const box = await tell.boundingBox();
  const rail = await page.locator('#rail').boundingBox();
  if (box.x + box.width > rail.x + rail.width + 1) throw new Error('the chat bar is not in the rail');
  await shot('desk', page);
});

// The New form and Settings are panels over the floor. The rail and a
// window stay drawn while they are open, Esc and x close them, and More in
// the New menu makes an agent without the floor leaving.
const tileCount = () => page.locator('#tiles section').count();
const floorDrawn = async (what) => {
  if (!(await page.locator('#screen-roster').isVisible())) throw new Error(`the floor is hidden ${what}`);
  if (!(await page.locator('#rail').isVisible())) throw new Error(`the rail is hidden ${what}`);
  if ((await tileCount()) < 1) throw new Error(`no window is drawn ${what}`);
};

await check('More in the New menu opens the form over the floor, and a created agent shows', async () => {
  await page.locator('#new-menu-btn').click();
  await page.locator('#new-menu >> text=More').first().click();
  await page.locator('#screen-new').waitFor({ state: 'visible', timeout: 5000 });
  await floorDrawn('with the New form open');
  const form = await page.locator('#screen-new').boundingBox();
  const rail = await page.locator('#rail').boundingBox();
  if (form.x < rail.x + rail.width - 1) throw new Error('the New form covers the rail');
  await shot('new-panel');
  const dir = path.join(process.env.E2E_DIR || '', 'proj', 'alpha');
  await page.locator('#new-cwd').fill(dir);
  await page.locator('#new-label').fill('e2e more');
  await page.locator('#new-command').fill('bash');
  await page.locator('#create').click();
  await page.locator('#roster >> text=e2e more').first().waitFor({ timeout: 15000 });
  await floorDrawn('after the New form made an agent');
});

await check('Esc and the x close the New form and Settings, and the floor stays drawn', async () => {
  let step = 'start';
  try {
    await page.evaluate(() => { location.hash = '#/roster'; });
    step = 'open Settings';
    await page.locator('#go-settings').click();
    await page.locator('#screen-settings').waitFor({ state: 'visible', timeout: 5000 });
    if (await page.locator('#screen-new').isVisible()) throw new Error('two panels show');
    await floorDrawn('with Settings open');
    step = 'Esc closes Settings';
    await page.keyboard.press('Escape');
    await page.locator('#screen-settings').waitFor({ state: 'hidden', timeout: 5000 });
    step = 'open New';
    await page.locator('#new-menu-btn').click();
    await page.locator('#new-menu >> text=More').first().click();
    await page.locator('#screen-new').waitFor({ state: 'visible', timeout: 5000 });
    step = 'the x closes New';
    await page.locator('#new-close').click();
    await page.locator('#screen-new').waitFor({ state: 'hidden', timeout: 5000 });
    await floorDrawn('after the panels closed');
  } catch (e) {
    throw new Error(`${step}: ${e.message}`);
  }
});

// Machines is a read-only panel: a row for each box on the (fake) tailnet,
// its profiles under it with the time each answers, and no control but x.
await check('Machines lists the boxes and their profiles, read only, and Esc closes it', async () => {
  await page.evaluate(() => { location.hash = '#/roster'; });
  await page.locator('#go-machines').click();
  await page.locator('#machines').waitFor({ state: 'visible', timeout: 5000 });
  await page.locator('#machines-list >> text=nas').first().waitFor({ timeout: 10000 });
  const text = await page.locator('#machines').innerText();
  for (const want of ['box', 'gpu', 'laptop', 'nas', 'desk', 'dead', 'No profile points here.', 'No answer', 'Key not set.', 'last seen']) {
    if (!text.includes(want)) throw new Error(`the panel lacks "${want}": ${text}`);
  }
  if (!/desk[\s\S]*?(\d+ ms|under 1 ms)/.test(text)) throw new Error(`desk shows no answer time: ${text}`);
  const controls = await page.locator('#machines button, #machines input, #machines select').count();
  if (controls !== 1) throw new Error(`the panel has ${controls} controls, not just the x`);
  await floorDrawn('with Machines open');
  await shot('machines');
  await page.keyboard.press('Escape');
  await page.locator('#machines').waitFor({ state: 'hidden', timeout: 5000 });
});

// The garden is an overlay on the floor. g opens it from the rail, Save
// picture writes a PNG, Expand covers the page, and Esc closes it. The
// shots show the real panes, and then a made-up family with every state.
await check('the garden opens over the floor, saves a PNG picture, expands, and Esc closes it', async () => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.evaluate(() => { location.hash = '#/roster'; });
  await page.locator('#view-list button[data-view=":garden"]').click();
  await page.locator('#garden canvas').waitFor({ state: 'visible', timeout: 5000 });
  await floorDrawn('with the garden open');
  await page.waitForTimeout(400);
  const drawn = await page.evaluate(() => {
    const c = document.querySelector('#garden canvas');
    const px = c.getContext('2d').getImageData(0, 0, c.width, c.height).data;
    const seen = new Set();
    for (let i = 0; i < px.length; i += 4 * 97) seen.add(px[i] + ',' + px[i + 1] + ',' + px[i + 2]);
    return seen.size;
  });
  if (drawn < 6) throw new Error(`the garden canvas holds ${drawn} colours, so it is blank`);
  await shot('garden-dark');
  const out = process.env.GARDEN_SHOTS;
  if (out) await page.screenshot({ path: path.join(out, 'shot-dark.png') });
  const download = page.waitForEvent('download', { timeout: 5000 });
  await page.locator('#garden button', { hasText: 'Save picture' }).click();
  const file = await (await download).path();
  const head = readFileSync(file).subarray(0, 8).toString('hex');
  if (head !== '89504e470d0a1a0a') throw new Error(`the saved picture is not a PNG: ${head}`);
  // Expanded, with a made-up family of agents that shows every state and
  // nested workers. The real panes come back after the shot.
  await page.locator('#garden button', { hasText: 'Expand' }).click();
  const wideBox = await page.locator('#overlay').boundingBox();
  if (wideBox.width < 1400 || wideBox.height < 880) throw new Error(`the expanded garden is ${wideBox.width} by ${wideBox.height}, not the whole page`);
  const real = await page.evaluate(() => {
    const keep = window.coppice.state.panes;
    window.realFacts = window.coppice.facts;
    const row = (id, label, state, extra) => ({ id, label, state, ...extra });
    window.coppice.state.panes = [
      row('z0', 'steward', 'working'),
      row('z1', 'auth rewrite', 'working', { parent_pane: 'z0' }),
      row('z2', 'docs', 'idle', { parent_pane: 'z0' }),
      row('z3', 'run tests', 'blocked', { parent_pane: 'z0', ask: { summary: 'git push' } }),
      row('z4', 'build', 'done', { parent_pane: 'z0' }),
      row('z5', 'deploy', 'idle', { parent_pane: 'z0', warden: { decision: 'deny' } }),
      row('z6', 'lint', 'working', { parent_pane: 'z1' }),
      row('z7', 'fixtures', 'idle', { parent_pane: 'z1' }),
      row('z8', 'fix flaky test', 'working', { parent_pane: 'z3' }),
      row('z9', 'scratch shell', 'idle'),
    ];
    window.coppice.facts = () => ({ steward: { pane: 'z0' } });
    window.dispatchEvent(new CustomEvent('coppice:panes'));
    return keep;
  });
  await page.waitForTimeout(600);
  await shot('garden-wide');
  if (out) await page.screenshot({ path: path.join(out, 'shot-wide.png') });
  await page.evaluate((keep) => {
    const realFacts = window.realFacts;
    delete window.realFacts;
    window.coppice.state.panes = keep;
    window.coppice.facts = realFacts;
    window.dispatchEvent(new CustomEvent('coppice:panes'));
  }, real);
  await page.locator('#garden button', { hasText: 'Shrink' }).click();
  const small = await page.locator('#overlay').boundingBox();
  if (small.width > 1000) throw new Error('Shrink left the garden wide');
  // The keys are in a window; ctrl-space gives them to the rail, where g and Esc work.
  await page.keyboard.press('Control+Space');
  await page.keyboard.press('Escape');
  await page.locator('#garden').waitFor({ state: 'hidden', timeout: 5000 });
  await page.keyboard.press('g');
  await page.locator('#garden canvas').waitFor({ state: 'visible', timeout: 5000 });
  await page.keyboard.press('g');
  await page.locator('#garden').waitFor({ state: 'hidden', timeout: 5000 });
  await floorDrawn('after the garden closed');
});

// The Pando view: the strip of the summary tree, the branch tiles with their
// venture, today's line, and a click that opens a node and then a message
// word for word. The fake daisugi holds one made-up store.
await check('the Pando view draws the memory and opens a node down to a message', async () => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.evaluate(() => { location.hash = '#/view/pando'; });
  const view = page.frameLocator('#view-frame');
  await view.locator('#pando-strip .pando-block').first().waitFor({ timeout: 15000 });
  const blocks = await view.locator('#pando-strip .pando-block').count();
  if (blocks !== 3) throw new Error(`the strip has ${blocks} blocks, want 2 nodes and the waiting messages`);
  await view.locator('#pando-branches', { hasText: 'alpha' }).waitFor({ timeout: 5000 });
  await view.locator('#pando-today', { hasText: 'please look at the e2e parser' }).waitFor({ timeout: 5000 });
  const bar = await view.locator('#pando-bar').innerText();
  if (/\bhome\b/.test(bar)) throw new Error(`the home store shows: ${bar}`);
  await shot('pando');
  const out = process.env.PANDO_SHOTS;
  if (out) await page.screenshot({ path: path.join(out, 'pando-desk.png') });
  await view.locator('#pando-strip button.pando-block').first().click();
  await view.locator('#pando-zoom', { hasText: 'the second half of the work' }).waitFor({ timeout: 10000 });
  await view.locator('#pando-today button[data-node="9+1"]').click();
  await view.locator('#pando-zoom pre', { hasText: 'line two' }).waitFor({ timeout: 10000 });
  await shot('pando-zoom');
  if (out) await page.screenshot({ path: path.join(out, 'pando-zoom.png') });
  await page.evaluate(() => { location.hash = '#/roster'; });
});

// stripTiles reloads the desk at 1440 by height, with the strip pinned or
// not, and says how many windows it draws.
async function stripTiles(height, pinned) {
  await page.setViewportSize({ width: 1440, height });
  await page.evaluate((on) => { if (on) localStorage.setItem('coppice.colony.pinned', '1'); else localStorage.removeItem('coppice.colony.pinned'); }, pinned);
  await page.reload({ waitUntil: 'load' });
  await page.waitForSelector('#tiles', { timeout: 10000 });
  await page.waitForTimeout(900);
  return tileCount();
}
for (const height of [760, 820, 900, 1000]) {
  await check(`the pinned colony strip never removes a window at 1440 by ${height}`, async () => {
    try {
      const without = await stripTiles(height, false);
      const withStrip = await stripTiles(height, true);
      await shot(`strip-pinned-${height}`);
      if (withStrip < without) throw new Error(`the strip took ${without - withStrip} window(s): ${without} without, ${withStrip} with it`);
    } finally {
      await page.evaluate(() => localStorage.removeItem('coppice.colony.pinned'));
      await page.setViewportSize({ width: 1440, height: 900 });
      await page.reload({ waitUntil: 'load' });
      await page.waitForSelector('#tiles', { timeout: 10000 });
    }
  });
}

// The floor's steward for the chat: fake-steward.sh, the claude table. The
// desk checks ran before it, so their windows never held it. No sentence
// goes in first: floor.chat holds the tracked steward's replies anyway.
await check('the floor starts the fake steward', async () => {
  rpcCall('floor.steward', { harness: 'claude' });
});

// The chat is a window on the desk, and takes a window the way an agent
// does: only a free one. The desk is full here, so the steward's roster row
// says it holds a reply, and a click on the row puts the chat in a window
// with the reply, drawn from floor.chat, and a line of its own. Screen in
// its header shows the steward's terminal (its canvas), and Chat returns.
await check('with no free window the steward row shows its reply, and its window draws the chat', async () => {
  const mark = page.locator('#roster .reply');
  await mark.first().waitFor({ timeout: 40000 });
  if (await page.locator('#tiles .chat-window').count()) throw new Error('the chat took a window that was not free');
  // The rail draws again on every beat, so the click goes to the row in the page.
  await page.evaluate(() => document.querySelector('#roster .reply').closest('li').click());
  const win = page.locator('#tiles .chat-window');
  await win.locator('.msg-agent', { hasText: 'I can see e2e shell' }).first().waitFor({ timeout: 10000 });
  await win.locator('.prompt-input').waitFor({ timeout: 5000 });
  if (await win.locator('canvas').count()) throw new Error('the chat window still holds the terminal canvas');
  await shot('desk-chat');
});

await check('Screen in the chat window header shows the steward terminal, and Chat returns', async () => {
  await page.locator('#tiles .chat-window .screen-toggle').click();
  const term = page.locator('#tiles section:has(.screen-toggle) canvas');
  await term.first().waitFor({ timeout: 5000 });
  if (await page.locator('#tiles .chat-window').count()) throw new Error('the chat window stayed after Screen');
  await page.locator('#tiles .screen-toggle', { hasText: 'Chat' }).click();
  await page.locator('#tiles .chat-window .msg-agent').first().waitFor({ timeout: 5000 });
});

// The phone. Every check below runs on one 390 x 844 page with touch.
const phone = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });
const p = await phone.newPage();
failPage = p;
p.on('pageerror', (e) => pageErrors.push(String(e)));
p.on('console', (m) => {
  if (m.type() === 'error') pageErrors.push(m.text());
});
// speechFrames are the binary frames the phone's socket receives: each is
// one sentence of speech from the fake speech server.
const speechFrames = [];
p.on('websocket', (ws) => ws.on('framereceived', (e) => {
  if (typeof e.payload !== 'string') speechFrames.push(Buffer.from(e.payload));
}));
const sideways = async () => {
  const scroll = await p.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  if (scroll > 1) throw new Error(`the page scrolls sideways by ${scroll}px at 390px`);
};

await check('a phone-sized page shows the roster in its fold', async () => {
  await p.goto(`${base}/#t=${token}`, { waitUntil: 'load', timeout: 20000 });
  await p.locator('#agents-fold').waitFor({ timeout: 15000 });
  await p.waitForFunction(() => /agents/.test(document.getElementById('agents-fold').textContent), null, { timeout: 15000 });
  await p.locator('#agents-fold').click();
  await p.locator('#roster >> text=e2e shell').first().waitFor({ timeout: 15000 });
  await sideways();
  await shot('phone-roster', p);
  await p.locator('#agents-fold').click();
});

await check('the phone chat shows the fake steward\'s reply', async () => {
  await p.locator('#chat-list .msg-agent', { hasText: 'I can see e2e shell' }).first().waitFor({ timeout: 30000 });
});

await check('home reads facts, needs-you cards, the fold, the chat, with the chat bar docked at the bottom', async () => {
  // Earlier checks add chat lines, and the home may sit scrolled down to
  // its chat; the order is read from the top, so scroll every container
  // of the home back first.
  await p.evaluate(() => {
    for (let el = document.querySelector('#facts'); el; el = el.parentElement) el.scrollTop = 0;
    window.scrollTo(0, 0);
  });
  const top = async (sel) => {
    const b = await p.locator(sel).first().boundingBox();
    if (!b) throw new Error(`${sel} is not on screen`);
    return b.y;
  };
  const order = [['#facts', await top('#facts')], ['#needs', await top('#needs')], ['#agents-fold', await top('#agents-fold')], ['#chat', await top('#chat')]];
  for (let i = 1; i < order.length; i++) {
    if (!(order[i - 1][1] < order[i][1])) throw new Error(`${order[i - 1][0]} is not above ${order[i][0]}: ${JSON.stringify(order)}`);
  }
  const bar = await p.locator('#tell').boundingBox();
  if (Math.abs(bar.y + bar.height - 844) > 2) throw new Error(`the chat bar ends at ${bar.y + bar.height}, not at the bottom`);
  await sideways();
});

await check('a sentence shows in the chat at once as sent, then read', async () => {
  const words = 'please look at the e2e parser';
  await p.locator('#tell-text').fill(words);
  await p.locator('#tell-send').click();
  const line = p.locator('#chat-list .msg-owner', { hasText: words }).last();
  await line.waitFor({ timeout: 5000 });
  await p.waitForFunction((w) => [...document.querySelectorAll('#chat-list .msg-owner')]
    .some((li) => li.textContent.includes(w) && / sent/.test(li.querySelector('.msg-head').textContent)), words, { timeout: 5000, polling: 50 });
  await shot('phone-chat-sent', p);
  await p.waitForFunction((w) => [...document.querySelectorAll('#chat-list .msg-owner')]
    .some((li) => li.textContent.includes(w) && /read/.test(li.querySelector('.msg-head').textContent)), words, { timeout: 30000 });
  await p.locator('#chat-list .msg-agent', { hasText: 'I asked e2e shell' }).first().waitFor({ timeout: 10000 });
  await sideways();
  await shot('phone-chat', p);
});

await check('a typed sentence is answered in text only: the socket carries no speech frame', async () => {
  // The reply row is on screen first, so the check does not pass before the
  // reply could have been spoken; then a moment for any audio to arrive.
  await p.locator('#chat-list .msg-agent', { hasText: 'I asked e2e shell' }).first().waitFor({ timeout: 30000 });
  await p.waitForTimeout(1500);
  if (speechFrames.length) throw new Error(`${speechFrames.length} speech frame(s) came for a typed sentence`);
});

await check('a sentence the mic filled is answered aloud: the speech server\'s audio arrives as one binary frame', async () => {
  const words = 'now look at the e2e lexer';
  // record.js does this when the mic puts words in the bar.
  await p.evaluate(() => window.coppice.speech.markVoiced());
  await p.locator('#tell-text').fill(words);
  await p.locator('#tell-send').click();
  await p.waitForFunction((w) => [...document.querySelectorAll('#chat-list .msg-owner')]
    .some((li) => li.textContent.includes(w) && /read/.test(li.querySelector('.msg-head').textContent)), words, { timeout: 30000 });
  const t0 = Date.now();
  while (speechFrames.length === 0) {
    if (Date.now() - t0 > 30000) {
      // Say what the chat held, so a miss can be read.
      let rows = '';
      try { rows = rpcCall('floor.chat', { limit: 8 }).replace(/\s+/g, ' ').slice(0, 900); } catch { /* the chat could not be read */ }
      const st = await p.evaluate(() => JSON.stringify({ mode: window.coppice.speech.mode(), debug: window.coppice.speech.debug(), status: document.getElementById('status').textContent }));
      throw new Error(`no speech frame came for a voiced sentence: ${st} ${rows}`);
    }
    await p.waitForTimeout(100);
  }
  const f = speechFrames[0];
  const n = f.readUInt32BE(0);
  const head = JSON.parse(f.subarray(4, 4 + n).toString('utf8'));
  if (head.event !== 'speech' || head.type !== 'audio/mpeg' || typeof head.id !== 'string') throw new Error(`header ${JSON.stringify(head)}`);
  const audio = f.subarray(4 + n).toString('utf8');
  if (audio !== 'ID3 fake audio') throw new Error(`audio ${JSON.stringify(audio)}`);
  // Headless chromium cannot play those bytes: the page says so and the
  // browser's voice takes the reply.
  await p.waitForFunction(() => /browser's voice/.test(document.getElementById('status').textContent), null, { timeout: 10000 });
  await shot('phone-speech', p);
});

await check('Settings shows where replies are spoken and holds the Read replies aloud choice', async () => {
  await p.evaluate(() => { location.hash = '#/settings'; });
  await p.locator('#screen-settings').waitFor({ state: 'visible', timeout: 5000 });
  await p.waitForFunction(() => /Speech server http:\/\/127\.0\.0\.1:\d+\/v1\/audio\/speech\. Model kokoro, voice af_heart\./
    .test(document.getElementById('set-speech').textContent), null, { timeout: 10000 });
  await p.locator('#set-read-aloud').check();
  const stored = await p.evaluate(() => localStorage.getItem('coppice.readAloud'));
  if (stored !== '1') throw new Error(`the choice was not kept: ${stored}`);
  await p.locator('#set-read-aloud').uncheck();
  await p.evaluate(() => { location.hash = '#/roster'; });
});

await check('on a phone Settings rises from the bottom over the home, and the x closes it', async () => {
  await p.evaluate(() => { location.hash = '#/settings'; });
  await p.locator('#screen-settings').waitFor({ state: 'visible', timeout: 5000 });
  if (!(await p.locator('#screen-roster').isVisible())) throw new Error('the home is hidden under Settings');
  await p.waitForTimeout(400);
  const box = await p.locator('#screen-settings').boundingBox();
  if (Math.abs(box.y + box.height - 844) > 2) throw new Error(`the sheet ends at ${box.y + box.height}, not at the bottom`);
  if (box.y < 100) throw new Error('the sheet covers the whole home');
  await sideways();
  await shot('phone-settings', p);
  await p.locator('#settings-close').click();
  await p.locator('#screen-settings').waitFor({ state: 'hidden', timeout: 5000 });
});

await check('on a phone Machines rises from the bottom over the home, and the x closes it', async () => {
  await p.evaluate(() => { location.hash = '#/roster'; });
  await p.locator('#go-machines').click();
  await p.locator('#machines').waitFor({ state: 'visible', timeout: 5000 });
  await p.locator('#machines-list >> text=gpu').first().waitFor({ timeout: 10000 });
  await p.waitForTimeout(400);
  const box = await p.locator('#machines').boundingBox();
  if (Math.abs(box.y + box.height - 844) > 2) throw new Error(`the sheet ends at ${box.y + box.height}, not at the bottom`);
  await sideways();
  await shot('phone-machines', p);
  await p.locator('#machines-close').click();
  await p.locator('#machines').waitFor({ state: 'hidden', timeout: 5000 });
});

// swipeRight drags one finger right across the sheet, as a thumb does.
async function swipeRight(page, y) {
  const cdp = await page.context().newCDPSession(page);
  const at = (x) => [{ x, y }];
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: at(80) });
  for (const x of [110, 160, 220, 280]) await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: at(x) });
  await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
}

// The shell agent is open in a desk window, so the phone shares it.
await check('the desk holds the shell agent, so the phone\'s sheet does not resize it', async () => {
  await openTile('e2e shell');
  await page.waitForTimeout(500);
});

await check('a chip opens the agent\'s sheet, it takes typed words, and a swipe right goes back with no reload', async () => {
  await p.evaluate(() => { window.__noReload = 'kept'; });
  const chip = p.locator('#chat-list .chip-agent', { hasText: 'e2e shell' }).last();
  await chip.click();
  await p.locator('#screen-pane').waitFor({ state: 'visible', timeout: 10000 });
  await p.waitForFunction(() => document.getElementById('pane-label').textContent.includes('e2e shell'), null, { timeout: 10000 });
  await p.locator('#text').fill('echo typed-in-a-sheet');
  await p.locator('#send-enter').click();
  await p.waitForFunction(() => document.getElementById('grid-text').textContent.split('typed-in-a-sheet').length > 2, null, { timeout: 15000 });
  await sideways();
  await p.waitForFunction(() => document.getElementById('view-line').textContent === 'Not resized: open elsewhere, or sized by hand.', null, { timeout: 10000 });
  await shot('phone-sheet', p);
  await swipeRight(p, 300);
  await p.locator('#screen-pane').waitFor({ state: 'hidden', timeout: 10000 });
  if ((await p.evaluate(() => window.__noReload)) !== 'kept') throw new Error('the page reloaded');
  await p.locator('#chat-list .msg-agent').first().waitFor({ timeout: 5000 });
  await sideways();
});

// openSheetOf opens the sheet of the agent labelled label on the phone page.
async function openSheetOf(label) {
  const id = await p.evaluate((l) => window.coppice.state.panes.find((x) => x.label === l).id, label);
  await p.evaluate((i) => { location.hash = '#/pane/' + encodeURIComponent(i); }, id);
  await p.locator('#screen-pane').waitFor({ state: 'visible', timeout: 10000 });
  await p.waitForFunction((l) => document.getElementById('pane-label').textContent.includes(l), label, { timeout: 10000 });
}
async function closeSheet() {
  await swipeRight(p, 300);
  await p.locator('#screen-pane').waitFor({ state: 'hidden', timeout: 10000 });
}

// The desk page closes, so no other client holds the shell agent and the
// phone may fit it to the sheet.
await check('alone, the shell agent is fitted to the phone and draws with no sideways scroll', async () => {
  await page.close();
  await p.waitForTimeout(600);
  await openSheetOf('e2e shell');
  await p.waitForFunction(() => document.getElementById('view-line').textContent === 'Sized to this phone.', null, { timeout: 10000 });
  // The agent redraws at its new size, and the first frame of that size is
  // what the check reads.
  await p.waitForFunction(() => {
    const w = document.getElementById('canvas-wrap');
    return document.getElementById('grid-text').textContent.trim().length > 0 && w.scrollWidth <= w.clientWidth + 1;
  }, null, { timeout: 15000 });
  const wrap = await p.evaluate(() => {
    const w = document.getElementById('canvas-wrap');
    return { scroll: w.scrollWidth, shown: w.clientWidth };
  });
  if (wrap.scroll > wrap.shown + 1) throw new Error(`the screen scrolls sideways: ${wrap.scroll}px in ${wrap.shown}px`);
  await sideways();
  await p.locator('#text').fill('echo fitted-to-phone');
  await p.locator('#send-enter').click();
  await p.waitForFunction(() => document.getElementById('grid-text').textContent.split('fitted-to-phone').length > 2, null, { timeout: 15000 });
  await shot('phone-fit', p);
  await closeSheet();
});

// The fake steward has a transcript, so its sheet opens on the reading view.
await check('an agent with a transcript opens on the reading view, and the compose bar types into it', async () => {
  await openSheetOf('steward');
  await p.locator('#reading').waitFor({ state: 'visible', timeout: 10000 });
  if (await p.locator('#canvas-wrap').isVisible()) throw new Error('the screen shows over the reading view');
  const line = await p.locator('#view-line').textContent();
  if (line !== 'From the transcript.') throw new Error(`the line is ${JSON.stringify(line)}`);
  await p.locator('#view-toggle', { hasText: 'Screen' }).waitFor({ timeout: 5000 });
  await p.locator('#reading-list .msg-text', { hasText: 'I can see e2e shell on the floor.' }).first().waitFor({ timeout: 10000 });
  await sideways();
  await shot('phone-reading', p);
  const replies = () => p.evaluate(() => [...document.querySelectorAll('#reading-list .msg-agent .msg-text')].filter((e) => e.textContent.includes('Got it.')).length);
  const before = await replies();
  await p.locator('#text').fill('hello from the reading view');
  await p.locator('#send-enter').click();
  await p.locator('#reading-list .msg-owner', { hasText: 'hello from the reading view' }).first().waitFor({ timeout: 30000 });
  await p.waitForFunction((n) => [...document.querySelectorAll('#reading-list .msg-agent .msg-text')].filter((e) => e.textContent.includes('Got it.')).length > n, before, { timeout: 30000 });
  await sideways();
});

await check('Screen shows the live canvas, and Messages brings the reading view back', async () => {
  await p.locator('#view-toggle', { hasText: 'Screen' }).click();
  await p.locator('#canvas-wrap').waitFor({ state: 'visible', timeout: 10000 });
  await p.locator('#reading').waitFor({ state: 'hidden', timeout: 5000 });
  await p.waitForFunction(() => /\u276f/.test(document.getElementById('grid-text').textContent), null, { timeout: 15000 });
  await shot('phone-reading-screen', p);
  await p.locator('#view-toggle', { hasText: 'Messages' }).click();
  await p.locator('#reading').waitFor({ state: 'visible', timeout: 10000 });
  await closeSheet();
});

// A second trust screen, for the phone: the desk answered the first.
await check('the trust agent\'s bar shows over its view on the phone', async () => {
  const here = path.dirname(fileURLToPath(import.meta.url));
  const screen = path.join(here, '..', 'testdata', 'screens', 'claude', 'blocked-10.txt');
  rpcCall('pane.create', {
    cwd: path.join(process.env.E2E_DIR, 'proj', 'alpha'), kind: 'pty', harness: 'claude', label: 'e2e trust phone',
    cmd_argv: ['bash', path.join(here, 'fake-trust.sh'), screen],
  });
  await p.waitForFunction(() => (window.coppice.state.panes || []).some((x) => x.label === 'e2e trust phone'), null, { timeout: 15000 });
  await openSheetOf('e2e trust phone');
  const bar = p.locator('#trust');
  await bar.waitFor({ state: 'visible', timeout: 20000 });
  await bar.locator('#trust-no').waitFor({ state: 'visible', timeout: 5000 });
  await bar.locator('#trust-yes').waitFor({ state: 'visible', timeout: 5000 });
  if (!(await p.locator('#canvas-wrap').isVisible())) throw new Error('the trust agent shows no view under its bar');
  await sideways();
  await shot('phone-trust', p);
});

// The phone at 390 x 844 with a card open, from the owner's first use: the
// page scrolls the same way everywhere, the inputs say who they send to,
// the floor names a venture and never a folder, and the circles row has
// room and draws no selection box.

// home goes back to the phone's home and waits for the card that needs you.
async function home() {
  await p.evaluate(() => { location.hash = '#/roster'; });
  await p.locator('#screen-pane').waitFor({ state: 'hidden', timeout: 10000 });
  await p.locator('#needs .card', { hasText: 'e2e ask' }).first().waitFor({ timeout: 15000 });
}

// scrollTraps lists every box on the phone's home that scrolls on its own:
// the page is the one scroller there, so none may.
const scrollTraps = () => p.evaluate(() => {
  const out = [];
  for (const el of document.querySelectorAll('#screen-roster *')) {
    if (!el.getClientRects().length || el.tagName === 'IFRAME') continue;
    const oy = getComputedStyle(el).overflowY;
    if ((oy === 'auto' || oy === 'scroll') && el.scrollHeight > el.clientHeight + 1) out.push(el.id || el.className || el.tagName);
  }
  return out;
});

// pageScrolls is whether the page itself scrolls: it is not held still
// and a scroll to the end moves it.
const pageScrolls = () => p.evaluate(async () => {
  const held = [document.documentElement, document.body].some((el) => getComputedStyle(el).overflowY === 'hidden');
  window.scrollTo(0, 0);
  await new Promise((r) => requestAnimationFrame(r));
  window.scrollTo(0, document.documentElement.scrollHeight);
  await new Promise((r) => requestAnimationFrame(r));
  const moved = window.scrollY > 0;
  return { held, moved, tall: document.documentElement.scrollHeight > window.innerHeight + 1 };
});

await check('on a phone the rail groups a lead by its venture, never its folder', async () => {
  for (const [label, dir] of [['e2e acme', 'lead-acme'], ['e2e zeta', 'lead-zeta']]) {
    rpcCall('pane.create', { cwd: path.join(process.env.E2E_DIR, 'proj', dir), kind: 'pty', label, cmd_argv: ['bash', '--norc', '--noprofile'] });
  }
  await home();
  await p.waitForFunction(() => ['e2e acme', 'e2e zeta'].every((l) => (window.coppice.state.panes || []).some((x) => x.label === l)), null, { timeout: 15000 });
  if ((await p.locator('#agents-fold').getAttribute('aria-expanded')) !== 'true') await p.locator('#agents-fold').click();
  await p.waitForFunction(() => {
    const groups = [...document.querySelectorAll('#roster .glabel')].map((g) => g.textContent);
    return groups.includes('lead Acme') && groups.includes('lead zeta');
  }, null, { timeout: 15000 });
  const words = await p.locator('#rail').textContent();
  if (/lead-acme|lead-zeta/.test(words)) throw new Error('the rail shows a folder name');
  await sideways();
  await shot('phone-ventures', p);
});

await check('on a phone each input says who it sends to, in the field and on the send button', async () => {
  const tell = await p.evaluate(() => [document.getElementById('tell-text').placeholder, document.getElementById('tell-send').textContent]);
  if (!/^To steward\b/.test(tell[0]) || !/^Send to steward\b/.test(tell[1])) throw new Error(`the chat bar says ${JSON.stringify(tell)}`);
  await openSheetOf('e2e acme');
  // On a phone the field names the agent alone; the button keeps the venture.
  await p.waitForFunction(() => document.getElementById('text').placeholder === 'To e2e acme'
    && document.getElementById('send-enter').textContent === 'Send to e2e acme (Acme)', null, { timeout: 10000 });
  if (!(await p.locator('#pane-stack').textContent()).includes('Acme')) throw new Error('the sheet does not name the venture');
  const bar = await p.locator('#compose').boundingBox();
  if (bar.y + bar.height > 844 + 1) throw new Error(`the compose bar ends at ${bar.y + bar.height}, below the screen`);
  await sideways();
  // The sheet slides in; the picture waits for it to land.
  await p.waitForTimeout(500);
  await shot('phone-sheet-who', p);
});

// The steward, on the first phone pictures: the send button cut the label short
// ("Send to e2e acme (Acm…"), and with a real name the venture is lost. The
// button wraps, so the whole name shows, for a label as long as the floor's
// longest.
await check('on a phone the send buttons show the whole name, however long', async () => {
  rpcCall('pane.create', { cwd: path.join(process.env.E2E_DIR, 'proj', 'lead-long'), kind: 'pty', label: 'e2e longest-label', cmd_argv: ['bash', '--norc', '--noprofile'] });
  await home();
  await p.waitForFunction(() => (window.coppice.state.panes || []).some((x) => x.label === 'e2e longest-label'), null, { timeout: 15000 });
  await openSheetOf('e2e longest-label');
  const want = 'Send to e2e longest-label (Long Venture Name Here)';
  await p.waitForFunction((w) => document.getElementById('send-enter').textContent === w, want, { timeout: 10000 });
  const clipped = await p.evaluate(() => {
    const b = document.getElementById('send-enter');
    return { w: b.scrollWidth - b.clientWidth, h: b.scrollHeight - b.clientHeight };
  });
  if (clipped.w > 1 || clipped.h > 1) throw new Error(`the send button clips its label by ${clipped.w} x ${clipped.h} px`);
  const bar = await p.locator('#compose').boundingBox();
  if (bar.y + bar.height > 844 + 1) throw new Error(`the compose bar ends at ${bar.y + bar.height}, below the screen`);
  await sideways();
  await p.waitForTimeout(500);
  await shot('phone-sheet-long-name', p);
});

await check('on a phone home with a card open the page is the one scroller, and the chat\'s end clears the bar', async () => {
  await home();
  const traps = await scrollTraps();
  if (traps.length) throw new Error(`these boxes scroll on their own: ${traps.join(', ')}`);
  const s = await pageScrolls();
  if (s.held) throw new Error('the page is held still');
  if (!s.tall) throw new Error('the home fits the screen, so this check scrolled nothing');
  if (!s.moved) throw new Error('a scroll to the end did not move the page');
  const last = await p.locator('#chat-list > li').last().boundingBox();
  const tell = await p.locator('#tell').boundingBox();
  if (last.y + last.height > tell.y + 1) throw new Error(`the newest line ends at ${last.y + last.height}, under the bar at ${tell.y}`);
  await shot('phone-home-end', p);
  await p.evaluate(() => window.scrollTo(0, 0));
  const deny = await p.locator('#needs .card', { hasText: 'e2e ask' }).locator('button', { hasText: /deny/i }).first().boundingBox();
  const head = await p.locator('#bar').boundingBox();
  if (deny.y < head.y + head.height - 1 || deny.y + deny.height > tell.y) throw new Error('the card\'s Deny is not in view at the top of the page');
  await sideways();
  await shot('phone-home-card', p);
});

await check('on a phone the header is one line and the circles row has room and lets a finger scroll', async () => {
  const tops = await p.evaluate(() => ['title', 'go-new', 'go-machines', 'go-settings']
    .map((id) => document.getElementById(id).getBoundingClientRect()).map((r) => Math.round(r.top + r.height / 2)));
  if (Math.max(...tops) - Math.min(...tops) > 4) throw new Error(`the header wraps: ${tops}`);
  const strip = await p.locator('#strip').boundingBox();
  if (!strip) throw new Error('no circles row on the phone');
  if (strip.height < 72) throw new Error(`the circles row is ${strip.height}px tall, a sliver`);
  const frame = p.frameLocator('#strip-frame');
  await frame.locator('#colony-field').waitFor({ timeout: 10000 });
  const ta = await frame.locator('#colony-field').evaluate((c) => getComputedStyle(c).touchAction);
  if (ta === 'none') throw new Error('the circles row takes every touch');
});

await check('on a phone a sheet with its ask open keeps the screen, the ask and the compose bar in view', async () => {
  await openSheetOf('e2e ask');
  await p.locator('#ask').waitFor({ state: 'visible', timeout: 10000 });
  await p.locator('#text').fill('seq 1 120');
  await p.locator('#send-enter').click();
  await p.waitForFunction(() => /\b120\b/.test(document.getElementById('grid-text').textContent), null, { timeout: 15000 });
  for (const sel of ['#deny', '#allow', '#compose']) {
    const b = await p.locator(sel).boundingBox();
    if (!b || b.y < 0 || b.y + b.height > 844 + 1) throw new Error(`${sel} is not on the screen: ${JSON.stringify(b)}`);
  }
  const wrap = await p.locator('#canvas-wrap').boundingBox();
  if (!wrap || wrap.height < 150) throw new Error(`the screen under the ask is ${wrap && wrap.height}px tall`);
  await sideways();
  await p.waitForTimeout(500);
  await shot('phone-sheet-ask', p);
  await home();
  const s = await pageScrolls();
  if (s.held) throw new Error('the page stayed held after the sheet closed');
});

// The Status view shows the steward's page, what needs the owner
// and one row per lead, and a tap on a lead's row opens that lead's pane.
await check('on a phone the Status view shows the steward\'s page and a row opens its pane', async () => {
  await p.evaluate(() => { location.hash = '#/view/status'; });
  await p.locator('#overlay').waitFor({ state: 'visible', timeout: 10000 });
  const f = p.frameLocator('#view-frame');
  await f.locator('#status-needs li').first().waitFor({ timeout: 15000 });
  const needs = await f.locator('#status-needs').textContent();
  if (!needs.includes("Acme: book the lawyer's hour.")) throw new Error(`needs read ${JSON.stringify(needs)}`);
  const rows = await f.locator('#status-leads li').allTextContents();
  if (rows.length !== 2 || !rows[0].includes('e2e acme (Acme)') || !rows[1].includes('no pane')) {
    throw new Error(`rows read ${JSON.stringify(rows)}`);
  }
  if (!(await f.locator('#status-head').textContent()).includes('12 November, 01:00')) throw new Error('no roll time');
  await sideways();
  await shot('phone-view-status', p);
  await f.locator('#status-leads li.live').first().click();
  await p.waitForFunction(() => document.getElementById('send-enter')
    && /e2e acme/.test(document.getElementById('send-enter').textContent), null, { timeout: 10000 });
  await p.evaluate(() => { location.hash = '#/roster'; });
  await p.waitForTimeout(300);
});

// Every view at 390 x 844 with the card still open: a screenshot each, and
// none scrolls sideways.
await check('on a phone every view opens over the home with no sideways scroll', async () => {
  const ids = await p.evaluate(async () => {
    const r = await window.coppice.api('/api/views');
    return (r.views || []).map((v) => v.id);
  });
  if (!ids.length) throw new Error('no views listed');
  for (const id of ids) {
    await p.evaluate((v) => { location.hash = '#/view/' + v; }, id);
    await p.locator('#overlay').waitFor({ state: 'visible', timeout: 10000 });
    await p.waitForTimeout(500);
    await sideways();
    await shot(`phone-view-${id}`, p);
    await p.locator('#overlay-close').click();
    await p.locator('#overlay').waitFor({ state: 'hidden', timeout: 10000 });
  }
  for (const [name, open] of [['new', () => { location.hash = '#/new'; }], ['settings', () => { location.hash = '#/settings'; }]]) {
    await p.evaluate(open);
    await p.waitForTimeout(400);
    await sideways();
    await shot(`phone-panel-${name}`, p);
    await p.evaluate(() => { location.hash = '#/roster'; });
    await p.waitForTimeout(300);
  }
});

// An agent that finished and ended on a question is a card with a field to
// answer in. Sending the answer types it to the agent, and the card goes.
await check('an idle agent that ends on a question has a card to answer in, on the phone and the desk', async () => {
  const here = path.dirname(fileURLToPath(import.meta.url));
  rpcCall('pane.create', {
    cwd: path.join(process.env.E2E_DIR, 'proj', 'beta'), kind: 'pty', harness: 'claude', label: 'e2e asker',
    cmd_argv: ['bash', path.join(here, 'fake-asker.sh')],
  });
  const card = (pg) => pg.locator('#needs .card', { hasText: 'e2e asker' });
  await card(p).locator('.need-line', { hasText: 'Should I push it to the fake remote?' }).waitFor({ timeout: 30000 });
  // The desk page was closed after its checks, so a new one shows the same card.
  const deskCtx = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  const desk = await deskCtx.newPage();
  await desk.goto(`${base}/#t=${token}`, { waitUntil: 'load', timeout: 20000 });
  await card(desk).locator('.need-line', { hasText: 'Should I push it to the fake remote?' }).waitFor({ timeout: 30000 });
  await shot('desk-needs-question', desk);
  await p.evaluate(() => { location.hash = '#/roster'; });
  await sideways();
  await card(p).scrollIntoViewIfNeeded();
  await shot('phone-needs-question', p);
  const input = card(p).locator('input.need-input');
  await input.fill('yes, push it');
  await card(p).locator('button', { hasText: 'Send' }).click();
  await card(p).waitFor({ state: 'detached', timeout: 15000 });
  await card(desk).waitFor({ state: 'detached', timeout: 15000 });
  await deskCtx.close();
  const said = await p.locator('#status').textContent();
  if (!/Sent to e2e asker\./.test(said)) throw new Error(`the status line said ${JSON.stringify(said)}`);
});

// The owner could not scroll past a card after answering it.
await check('on a phone the page still scrolls after a card is answered', async () => {
  await p.locator('#needs .card', { hasText: 'e2e asker' }).waitFor({ state: 'detached', timeout: 5000 });
  const traps = await scrollTraps();
  if (traps.length) throw new Error(`these boxes scroll on their own: ${traps.join(', ')}`);
  const s = await pageScrolls();
  if (s.held) throw new Error('the page is held still');
  if (s.tall && !s.moved) throw new Error('a scroll to the end did not move the page');
});

await phone.close();

await check('the page raised no script errors', async () => {
  if (pageErrors.length) throw new Error(pageErrors.join(' | '));
});

await browser.close();
console.log(failed ? `${failed} web check(s) failed` : 'web ok');
process.exit(failed ? 1 : 0);
