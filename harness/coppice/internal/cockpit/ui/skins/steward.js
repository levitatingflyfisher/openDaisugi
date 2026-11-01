/* ==========================================================================
   skins/steward.js | Concept D Tab 1: Live Phone Steward Chat
   Phone-first live chat with Floor Steward, 1-tap quick prompts,
   backend selector (Auto / Agy / OpenCode / Local), live SSE streaming cards,
   and safe 1-tap owner actions.
   ========================================================================== */

import { BACKENDS, BACKEND_LABELS, escapeHtml } from '../core/bus.js';

const QUICK_PROMPTS = [
  { id: 'rollcall', label: 'Morning Roll Call', type: 'chat', text: 'Give me a concise Morning Roll Call: active work, site health, and top priorities.' },
  { id: 'sites', label: 'Site Health', type: 'quick', action: 'check_sites', text: 'Check Live Sites' },
  { id: 'waiting', label: "What's Waiting on Me?", type: 'chat', text: "What's waiting on me right now? List only owner decisions in priority order." },
  { id: 'trellis', label: 'Trellis Reading Sync', type: 'quick', action: 'trellis_feed', text: 'View Trellis Reading Feed' },
  { id: 'pulse', label: 'Refresh Pulse', type: 'quick', action: 'refresh_pulse', text: 'Refresh Pulse' },
  { id: 'repo', label: 'Inspect Repo', type: 'quick', action: 'inspect_repo', text: 'Inspect Repo Status' },
];

function formatTurnTime(ts) {
  if (!ts) return '';
  try {
    return new Date(ts).toTimeString().slice(0, 5);
  } catch (_) {
    return '';
  }
}

function renderReplyText(raw) {
  const safe = escapeHtml(raw || '');
  return safe
    .split('\n')
    .map((line) => {
      if (line.startsWith('- ') || line.startsWith('* ')) {
        return `<div class="st-bullet">${line}</div>`;
      }
      return `<div>${line || '&nbsp;'}</div>`;
    })
    .join('');
}

export default {
  id: 'steward',
  name: 'Steward Chat',
  shortName: 'Steward',
  icon: '✦',
  description: 'Phone-first live chat with Floor Steward, 1-tap prompts, and SSE streaming replies',

  mount(root, bus, host) {
    root.innerHTML = `
      <div class="ph-steward">
        <!-- Compact Live Fleet Pulse Bar -->
        <div class="ph-pulse-bar" id="ph-pulse-bar"></div>

        <!-- Inline Token Unlock Strip (only shown if server requires auth and cookie not yet minted) -->
        <div class="ph-auth-banner" id="ph-auth-banner" hidden>
          <div class="ph-auth-copy">
            <strong>Session locked</strong>
            <span>Enter your cockpit token once to mint an HttpOnly session cookie.</span>
          </div>
          <form class="ph-auth-form" id="ph-auth-form">
            <input type="password" id="ph-auth-input" placeholder="Paste token..." autocomplete="off">
            <button type="submit" class="btn btn-primary">Unlock</button>
          </form>
        </div>

        <!-- Live Chat Feed -->
        <div class="ph-chat-scroll" id="ph-chat-scroll" role="log" aria-live="polite"></div>

        <!-- 1-Tap Quick Prompts Rail -->
        <div class="ph-quick-rail" id="ph-quick-rail" aria-label="One-tap Steward prompts">
          ${QUICK_PROMPTS.map(
            (q) =>
              `<button type="button" class="ph-quick-chip" data-qid="${q.id}">${escapeHtml(q.label)}</button>`
          ).join('')}
        </div>

        <!-- Composer Bar -->
        <form class="ph-composer" id="ph-composer">
          <div class="ph-composer-meta">
            <div class="ph-backend-pills" id="ph-backend-pills" role="group" aria-label="Steward backend"></div>
            <select class="ph-repo-select" id="ph-repo-select" aria-label="Focus repository">
              <option value="">All Repos</option>
            </select>
          </div>
          <div class="ph-composer-row">
            <textarea id="ph-chat-input" rows="1" placeholder="Message Floor Steward..." autocomplete="off"></textarea>
            <button type="submit" class="btn btn-primary ph-send-btn" id="ph-send-btn">Send</button>
          </div>
        </form>
      </div>
    `;

    const pulseBarEl = root.querySelector('#ph-pulse-bar');
    const authBannerEl = root.querySelector('#ph-auth-banner');
    const authFormEl = root.querySelector('#ph-auth-form');
    const authInputEl = root.querySelector('#ph-auth-input');
    const scrollEl = root.querySelector('#ph-chat-scroll');
    const quickRailEl = root.querySelector('#ph-quick-rail');
    const backendPillsEl = root.querySelector('#ph-backend-pills');
    const repoSelectEl = root.querySelector('#ph-repo-select');
    const composerEl = root.querySelector('#ph-composer');
    const inputEl = root.querySelector('#ph-chat-input');
    const sendBtn = root.querySelector('#ph-send-btn');

    let lastTurnCount = -1;
    let lastStreamingHash = '';

    function renderPulseBar() {
      const st = bus.state;
      const pending = bus.getPendingCards().length;
      const sh = st.siteHealth;
      const sitesText = sh && sh.total > 0 ? `${sh.green}/${sh.total} SITES GO` : 'SITES READY';
      const sitesOK = !sh || sh.degraded === 0;
      const activeUnits = st.agents.filter((a) => a.status === 'working').length;

      pulseBarEl.innerHTML = `
        <span class="lamp ${sitesOK ? 'lamp-go' : 'lamp-hold'}">${escapeHtml(sitesText)}</span>
        <span class="lamp lamp-neutral">${activeUnits} RUN</span>
        <button type="button" class="lamp ${pending > 0 ? 'lamp-hold' : 'lamp-go'}" id="ph-jump-triage">
          ${pending > 0 ? `${pending} NEED YOU` : '0 GATES'}
        </button>
        <span class="lamp lamp-mono">RAM ${st.host.mem_used_pct || 0}%</span>
      `;
      const jumpBtn = pulseBarEl.querySelector('#ph-jump-triage');
      if (jumpBtn) {
        jumpBtn.addEventListener('click', () => host.activate('triage'));
      }
    }

    function renderControls() {
      const st = bus.state;
      authBannerEl.hidden = !(st.transportMode === 'live' && st.authRequired && !st.authenticated);

      const activeB = st.resources.activeBackend || 'auto';
      backendPillsEl.innerHTML = BACKENDS.map(
        (b) =>
          `<button type="button" class="ph-backend-btn ${activeB === b ? 'active' : ''}" data-backend="${b}">${escapeHtml(BACKEND_LABELS[b] || b)}</button>`
      ).join('');
      for (const btn of backendPillsEl.querySelectorAll('[data-backend]')) {
        btn.addEventListener('click', () => bus.setBackend(btn.dataset.backend));
      }

      // Populate repo selector without clobbering user selection
      const repoNames = Array.from(new Set((st.recentCommits || []).map((c) => c.repo).filter(Boolean))).slice(0, 14);
      const currentOptions = Array.from(repoSelectEl.options).map((o) => o.value).join('|');
      const nextOptions = ['', ...repoNames].join('|');
      if (currentOptions !== nextOptions) {
        repoSelectEl.innerHTML = `<option value="">All Repos</option>${repoNames
          .map((r) => `<option value="${escapeHtml(r)}"${st.selectedRepo === r ? ' selected' : ''}>${escapeHtml(r)}</option>`)
          .join('')}`;
      }
      repoSelectEl.value = st.selectedRepo || '';

      sendBtn.disabled = Boolean(st.stewardBusy);
      sendBtn.textContent = st.stewardBusy ? 'Running...' : 'Send';
    }

    function renderMessages(forceScroll = false) {
      const st = bus.state;
      const turns = st.stewardTurns || [];
      const streamHash = turns.map((t) => `${t.id}:${t.status}:${(t.reply || '').length}`).join('|');
      if (!forceScroll && streamHash === lastStreamingHash && turns.length === lastTurnCount) {
        return;
      }
      const shouldStickBottom = forceScroll || turns.length !== lastTurnCount || streamHash !== lastStreamingHash;
      lastTurnCount = turns.length;
      lastStreamingHash = streamHash;

      const welcomeHtml = `
        <article class="st-bubble st-bubble-steward">
          <div class="st-bubble-head">
            <strong>Floor Steward</strong>
            <span class="st-meta-pill">${st.transportMode === 'live' ? 'LIVE BUS' : 'PREVIEW'}</span>
            <span class="st-meta-time">${escapeHtml(st.lastUpdated || '')}</span>
          </div>
          <div class="st-bubble-body">
            <div>Ready on <strong>${escapeHtml(st.hostname)}</strong>. Tap any 1-tap prompt below or send an instruction directly. Replies stream live over SSE and log to Pando.</div>
          </div>
        </article>
      `;

      const turnsHtml = turns
        .map((t) => {
          const isRunning = t.status === 'running';
          const isErr = t.status === 'error';
          const backendLabel = t.backend_used || t.backend || 'auto';
          const metaTags = [
            `<span class="st-meta-pill">${escapeHtml(backendLabel)}</span>`,
            t.repo ? `<span class="st-meta-pill st-meta-repo">${escapeHtml(t.repo)}</span>` : '',
            t.duration_ms ? `<span class="st-meta-time">${t.duration_ms}ms</span>` : '',
            t.pando_logged ? `<span class="st-meta-pill st-meta-pando">Pando</span>` : '',
          ]
            .filter(Boolean)
            .join('');

          const replyBody = isRunning
            ? `${renderReplyText(t.reply || 'Thinking...')}<span class="st-stream-cursor" aria-label="Streaming"></span>`
            : isErr
              ? `<div class="st-err-box">${escapeHtml(t.error || 'Steward turn failed')}</div>${t.reply ? renderReplyText(t.reply) : ''}`
              : renderReplyText(t.reply || '');

          return `
            <article class="st-bubble st-bubble-user">
              <div class="st-bubble-head">
                <strong>You</strong>
                ${t.quick_action ? `<span class="st-meta-pill">${escapeHtml(t.quick_action)}</span>` : ''}
                <span class="st-meta-time">${escapeHtml(formatTurnTime(t.timestamp))}</span>
              </div>
              <div class="st-bubble-body">${escapeHtml(t.message)}</div>
            </article>
            <article class="st-bubble st-bubble-steward ${isRunning ? 'is-streaming' : ''} ${isErr ? 'is-error' : ''}">
              <div class="st-bubble-head">
                <strong>Floor Steward</strong>
                ${metaTags}
              </div>
              <div class="st-bubble-body">${replyBody}</div>
            </article>
          `;
        })
        .join('');

      scrollEl.innerHTML = welcomeHtml + turnsHtml;
      if (shouldStickBottom) {
        scrollEl.scrollTop = scrollEl.scrollHeight;
      }
    }

    function renderAll(forceScroll = false) {
      renderPulseBar();
      renderControls();
      renderMessages(forceScroll);
    }

    authFormEl.addEventListener('submit', async (e) => {
      e.preventDefault();
      const val = authInputEl.value.trim();
      if (!val) return;
      const ok = await bus.loginWithToken(val);
      if (ok) authInputEl.value = '';
    });

    repoSelectEl.addEventListener('change', () => {
      bus.setSelectedRepo(repoSelectEl.value);
    });

    for (const btn of quickRailEl.querySelectorAll('[data-qid]')) {
      btn.addEventListener('click', () => {
        const q = QUICK_PROMPTS.find((x) => x.id === btn.dataset.qid);
        if (!q) return;
        if (q.type === 'quick') {
          bus.runQuickAction(q.action, { message: q.text, repo: bus.state.selectedRepo });
        } else {
          bus.sendStewardMessage(q.text);
        }
      });
    }

    composerEl.addEventListener('submit', (e) => {
      e.preventDefault();
      const txt = inputEl.value.trim();
      if (!txt) return;
      inputEl.value = '';
      inputEl.style.height = 'auto';
      bus.sendStewardMessage(txt);
    });

    inputEl.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && !e.shiftKey) {
        e.preventDefault();
        composerEl.requestSubmit();
      }
    });

    inputEl.addEventListener('input', () => {
      inputEl.style.height = 'auto';
      inputEl.style.height = Math.min(110, inputEl.scrollHeight) + 'px';
    });

    const unsub = bus.subscribe((_st, kind) => {
      if (kind === 'tick') return;
      renderAll(kind === 'steward');
    });

    renderAll(true);
    return () => unsub();
  },
};
