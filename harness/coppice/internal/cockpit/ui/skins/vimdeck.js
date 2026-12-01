/* ==========================================================================
   skins/vimdeck.js | Vim-Deck (Keyboard-First Modal Command Console)
   3-pane split (Agents + Sparklines | Priority Approvals | Direct Stream + Audit)
   with Vim modal bindings (j/k, h/l, a, d, i, /, :, v, Esc) & mobile tabs.
   ========================================================================== */

import { escapeHtml, formatElapsed } from '../core/bus.js';

function sparklineSvg(points = [20, 40, 35, 60, 75], color = '#10b981') {
  const w = 66;
  const h = 20;
  const step = w / Math.max(1, points.length - 1);
  const coords = points
    .map((v, i) => `${(i * step).toFixed(1)},${(h - Math.max(2, (v / 100) * (h - 3))).toFixed(1)}`)
    .join(' ');
  return `<svg width="${w}" height="${h}" viewBox="0 0 ${w} ${h}" fill="none" aria-hidden="true">
    <polyline points="${coords}" stroke="${color}" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/>
  </svg>`;
}

export default {
  id: 'vimdeck',
  name: 'Vim-Deck',
  shortName: 'Vim',
  icon: '❯_',
  description: 'Keyboard-first modal split console (j/k, h/l, a/d, i, /, :)',

  mount(root, bus) {
    let mode = 'NORMAL';
    let activePane = 0;
    let agentIdx = 0;
    let cardIdx = 0;
    let filterQuery = '';

    root.innerHTML = `
      <div class="vim-root">
        <div class="vim-topbar">
          <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap">
            <span class="vim-mode-pill" id="vim-mode-pill">NORMAL</span>
            <span id="vim-pane-label" style="color:var(--fg-muted)">PANE 1/3: AGENTS</span>
            <span id="vim-filter-badge" style="color:var(--warn)" hidden></span>
          </div>
          <div class="vim-hints">
            <span><kbd>j/k</kbd> move</span>
            <span><kbd>h/l</kbd> pane</span>
            <span><kbd>a</kbd> approve</span>
            <span><kbd>d</kbd> defer</span>
            <span><kbd>i</kbd> prompt</span>
            <span><kbd>/</kbd> filter</span>
            <span><kbd>:</kbd> ex-cmd</span>
          </div>
        </div>

        <div class="vim-mobile-panes" id="vim-mob-panes">
          <button type="button" class="vim-mob-btn active" data-mp="0">1: Agents</button>
          <button type="button" class="vim-mob-btn" data-mp="1">2: Approvals</button>
          <button type="button" class="vim-mob-btn" data-mp="2">3: Stream</button>
        </div>

        <div class="vim-grid">
          <section class="vim-pane active-pane mobile-visible" data-pane="0">
            <div class="vim-pane-head"><span>Agents + Activity</span><span id="vim-ag-count">6</span></div>
            <div class="vim-pane-body" id="vim-agents-list"></div>
          </section>

          <section class="vim-pane" data-pane="1">
            <div class="vim-pane-head"><span>Priority Approvals</span><span id="vim-card-count">0</span></div>
            <div class="vim-pane-body" id="vim-cards-list"></div>
          </section>

          <section class="vim-pane" data-pane="2">
            <div class="vim-pane-head"><span id="vim-stream-title">Direct Stream</span><span id="vim-stream-meta"></span></div>
            <div class="vim-pane-body" id="vim-stream-list"></div>
          </section>
        </div>

        <form class="vim-cmdline" id="vim-cmdline">
          <span id="vim-cmd-prefix" style="color:var(--accent);font-weight:800">&gt;</span>
          <input type="text" id="vim-cmd-input" placeholder="Press i to prompt active agent, / to filter, : for ex-command palette..." autocomplete="off">
          <button type="submit" class="btn btn-primary" style="min-height:34px;padding:4px 12px">Send</button>
        </form>
      </div>
    `;

    const modePill = root.querySelector('#vim-mode-pill');
    const paneLabel = root.querySelector('#vim-pane-label');
    const filterBadge = root.querySelector('#vim-filter-badge');
    const mobBtns = root.querySelectorAll('[data-mp]');
    const panes = root.querySelectorAll('.vim-pane');
    const agentsListEl = root.querySelector('#vim-agents-list');
    const cardsListEl = root.querySelector('#vim-cards-list');
    const streamListEl = root.querySelector('#vim-stream-list');
    const agCountEl = root.querySelector('#vim-ag-count');
    const cardCountEl = root.querySelector('#vim-card-count');
    const streamTitleEl = root.querySelector('#vim-stream-title');
    const streamMetaEl = root.querySelector('#vim-stream-meta');
    const cmdPrefix = root.querySelector('#vim-cmd-prefix');
    const cmdInput = root.querySelector('#vim-cmd-input');
    const cmdForm = root.querySelector('#vim-cmdline');

    function filteredAgents() {
      const q = filterQuery.toLowerCase();
      return bus.state.agents.filter(
        (a) => !q || a.name.toLowerCase().includes(q) || a.role.toLowerCase().includes(q) || a.station.toLowerCase().includes(q) || a.task.toLowerCase().includes(q)
      );
    }

    function filteredCards() {
      const q = filterQuery.toLowerCase();
      const sorted = [...bus.state.cards].sort((a, b) => (a.status === 'pending' ? -1 : 1) - (b.status === 'pending' ? -1 : 1));
      return sorted.filter((c) => !q || c.title.toLowerCase().includes(q) || c.summary.toLowerCase().includes(q) || c.agentId.toLowerCase().includes(q));
    }

    function setMode(next) {
      mode = next;
      modePill.textContent = mode;
      modePill.className = `vim-mode-pill ${mode === 'INSERT' ? 'insert' : mode === 'FILTER' ? 'filter' : ''}`;
      if (mode === 'FILTER') {
        cmdPrefix.textContent = '/';
        cmdInput.value = filterQuery;
        cmdInput.placeholder = 'Type fuzzy filter across agents & approvals (Enter or Esc)...';
        cmdInput.focus();
      } else if (mode === 'INSERT') {
        const ag = filteredAgents()[agentIdx] || bus.state.agents[0];
        cmdPrefix.textContent = `>${ag ? ag.name : 'steward'}`;
        cmdInput.value = '';
        cmdInput.placeholder = `Message ${ag ? ag.name : 'Steward'} directly...`;
        cmdInput.focus();
      } else {
        cmdPrefix.textContent = '>';
        cmdInput.blur();
      }
    }

    function render() {
      const agents = filteredAgents();
      const cards = filteredCards();
      agentIdx = Math.max(0, Math.min(agents.length - 1, agentIdx));
      cardIdx = Math.max(0, Math.min(cards.length - 1, cardIdx));

      const paneNames = ['AGENTS', 'PRIORITY APPROVALS', 'DIRECT STREAM'];
      paneLabel.textContent = `PANE ${activePane + 1}/3: ${paneNames[activePane]}`;

      filterBadge.hidden = !filterQuery;
      filterBadge.textContent = `FILTER: /${filterQuery}/`;

      panes.forEach((p, idx) => {
        p.classList.toggle('active-pane', idx === activePane);
        p.classList.toggle('mobile-visible', idx === activePane);
      });
      mobBtns.forEach((b) => b.classList.toggle('active', Number(b.dataset.mp) === activePane));

      agCountEl.textContent = `${agents.length} online`;
      cardCountEl.textContent = `${bus.getPendingCards().length} pending`;

      agentsListEl.innerHTML = agents
        .map((ag, idx) => {
          const sel = idx === agentIdx;
          const spColor = ag.status === 'blocked' ? '#f59e0b' : ag.status === 'working' ? '#10b981' : '#94a3b8';
          return `
            <div class="vim-row ${sel ? 'selected' : ''}" data-ag-idx="${idx}">
              <span class="status-dot ${ag.status}"></span>
              <div style="min-width:0">
                <div style="display:flex;align-items:center;gap:6px;flex-wrap:wrap">
                  <strong>${escapeHtml(ag.name)}</strong>
                  <span class="pill-badge backend-${ag.backend}">${escapeHtml(ag.backend)}</span>
                  <span style="font-size:.7rem;color:var(--fg-muted)">${formatElapsed(ag.elapsedSec)}</span>
                </div>
                <div style="font-size:.72rem;color:var(--fg-muted);white-space:nowrap;overflow:hidden;text-overflow:ellipsis">${escapeHtml(ag.task)}</div>
              </div>
              <div style="display:flex;flex-direction:column;align-items:flex-end;gap:2px">
                ${sparklineSvg(ag.sparkline, spColor)}
                <span style="font-size:.68rem;color:var(--fg-muted)">${ag.progress}%</span>
              </div>
            </div>`;
        })
        .join('');

      for (const row of agentsListEl.querySelectorAll('[data-ag-idx]')) {
        row.addEventListener('click', () => {
          activePane = 0;
          agentIdx = Number(row.dataset.agIdx);
          const ag = agents[agentIdx];
          if (ag) bus.selectAgents([ag.id]);
          render();
        });
      }

      cardsListEl.innerHTML = cards
        .map((c, idx) => {
          const sel = idx === cardIdx;
          const ag = bus.getAgent(c.agentId);
          return `
            <div class="vim-card-row ${sel ? 'selected' : ''}" data-card-idx="${idx}">
              <div style="display:flex;align-items:center;justify-content:space-between;gap:6px">
                <strong style="color:${c.status === 'pending' ? 'var(--warn)' : 'var(--ok)'}">[${c.status.toUpperCase()}] ${escapeHtml(ag ? ag.name : c.agentId)}</strong>
                <span style="font-size:.7rem;color:var(--fg-muted)">${escapeHtml(c.createdAt)}</span>
              </div>
              <div style="font-weight:700">${escapeHtml(c.title)}</div>
              <div style="font-size:.73rem;color:var(--fg-muted);font-family:var(--font-sans)">${escapeHtml(c.summary)}</div>
              ${
                c.status === 'pending'
                  ? `<div style="display:flex;gap:6px;margin-top:3px">
                      <button type="button" class="btn btn-ok" style="min-height:28px;padding:2px 9px;font-size:.72rem" data-vc-act="approved" data-vc-id="${c.id}">[a] Approve</button>
                      <button type="button" class="btn btn-warn" style="min-height:28px;padding:2px 9px;font-size:.72rem" data-vc-act="deferred" data-vc-id="${c.id}">[d] Defer</button>
                    </div>`
                  : ''
              }
            </div>`;
        })
        .join('');

      for (const row of cardsListEl.querySelectorAll('[data-card-idx]')) {
        row.addEventListener('click', () => {
          activePane = 1;
          cardIdx = Number(row.dataset.cardIdx);
          render();
        });
      }
      for (const btn of cardsListEl.querySelectorAll('[data-vc-act]')) {
        btn.addEventListener('click', (e) => {
          e.stopPropagation();
          bus.answerCard(btn.dataset.vcId, btn.dataset.vcAct);
        });
      }

      const activeAg = agents[agentIdx] || bus.state.agents[0];
      if (activeAg) {
        streamTitleEl.textContent = `Stream: ${activeAg.name} (${activeAg.station})`;
        streamMetaEl.textContent = `${activeAg.progress}% | ${activeAg.backend}`;
        const commits = (bus.state.recentCommits || [])
          .slice(0, 3)
          .map((c) => `<div class="vim-stream-item log">[git] ${escapeHtml(c.repo)}@${escapeHtml(c.sha)} ${escapeHtml(c.subject || '')}</div>`);
        const items = [
          ...activeAg.logs.map((l) => `<div class="vim-stream-item log">${escapeHtml(l)}</div>`),
          ...commits,
          ...activeAg.chat.map(
            (m) =>
              `<div class="vim-stream-item"><strong>${escapeHtml(m.author)}</strong> <small style="color:var(--fg-muted)">${escapeHtml(m.time)}</small><br>${escapeHtml(m.text)}</div>`
          ),
        ];
        streamListEl.innerHTML = items.join('');
        streamListEl.scrollTop = streamListEl.scrollHeight;
      }
    }

    for (const mb of mobBtns) {
      mb.addEventListener('click', () => {
        activePane = Number(mb.dataset.mp);
        render();
      });
    }

    cmdInput.addEventListener('focus', () => {
      if (mode === 'NORMAL') setMode('INSERT');
    });

    cmdInput.addEventListener('input', () => {
      if (mode === 'FILTER') {
        filterQuery = cmdInput.value.trim();
        render();
      }
    });

    cmdInput.addEventListener('keydown', (e) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        if (mode === 'FILTER' && !cmdInput.value) filterQuery = '';
        setMode('NORMAL');
        render();
      }
    });

    cmdForm.addEventListener('submit', (e) => {
      e.preventDefault();
      const val = cmdInput.value.trim();
      if (mode === 'FILTER') {
        filterQuery = val;
        setMode('NORMAL');
        render();
        return;
      }
      if (!val) return;
      const ag = filteredAgents()[agentIdx] || bus.state.agents[0];
      bus.sendMessage(ag ? ag.id : 'steward', val);
      cmdInput.value = '';
      setMode('NORMAL');
    });

    this._handleKey = (e) => {
      if (mode !== 'NORMAL') return;
      const agents = filteredAgents();
      const cards = filteredCards();

      if (e.key === 'j') {
        e.preventDefault();
        if (activePane === 0) agentIdx = Math.min(agents.length - 1, agentIdx + 1);
        else if (activePane === 1) cardIdx = Math.min(cards.length - 1, cardIdx + 1);
        else streamListEl.scrollTop += 60;
        if (activePane === 0 && agents[agentIdx]) bus.selectAgents([agents[agentIdx].id]);
        render();
      } else if (e.key === 'k') {
        e.preventDefault();
        if (activePane === 0) agentIdx = Math.max(0, agentIdx - 1);
        else if (activePane === 1) cardIdx = Math.max(0, cardIdx - 1);
        else streamListEl.scrollTop -= 60;
        if (activePane === 0 && agents[agentIdx]) bus.selectAgents([agents[agentIdx].id]);
        render();
      } else if (e.key === 'h') {
        e.preventDefault();
        activePane = Math.max(0, activePane - 1);
        render();
      } else if (e.key === 'l') {
        e.preventDefault();
        activePane = Math.min(2, activePane + 1);
        render();
      } else if (e.key === 'a') {
        e.preventDefault();
        const c = (activePane === 1 ? cards[cardIdx] : null) || bus.getPendingCards()[0];
        if (c && c.status === 'pending') bus.answerCard(c.id, 'approved');
      } else if (e.key === 'd') {
        e.preventDefault();
        const c = (activePane === 1 ? cards[cardIdx] : null) || bus.getPendingCards()[0];
        if (c && c.status === 'pending') bus.answerCard(c.id, 'deferred');
      } else if (e.key === 'i') {
        e.preventDefault();
        setMode('INSERT');
      } else if (e.key === '/') {
        e.preventDefault();
        setMode('FILTER');
      } else if (e.key === 'Escape') {
        filterQuery = '';
        render();
      } else if (e.key === 'Enter' && activePane === 0 && agents[agentIdx]) {
        activePane = 2;
        render();
      }
    };

    render();

    const unsub = bus.subscribe((_state, kind) => {
      if (kind !== 'tick' || mode === 'NORMAL') render();
    });

    return () => {
      unsub();
      this._handleKey = null;
    };
  },

  onKey(e) {
    if (this._handleKey) this._handleKey(e);
  },
};
