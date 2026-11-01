/* ==========================================================================
   skins/triage.js | Concept D Tab 2: 1-Thumb Triage Deck + NASA GO/HOLD Lamps
   Exception-only Decision Cards for anything waiting on the owner, paired with
   crisp GO/HOLD fleet lamps across all venture pillars and all 7 live domains.
   ========================================================================== */

import { escapeHtml } from '../core/bus.js';

export default {
  id: 'triage',
  name: 'Triage Deck',
  shortName: 'Triage',
  icon: '☑',
  description: 'One-thumb owner Decision Cards plus NASA/Linear GO/HOLD fleet health lamps',

  mount(root, bus, host) {
    let activeCardIndex = 0;

    root.innerHTML = `
      <div class="tr-root">
        <div class="tr-layout">
          <!-- Primary Column: Decision Card Deck -->
          <section class="tr-deck-col">
            <div class="tr-section-head">
              <div>
                <span class="tr-kicker">OWNER TRIAGE DECK</span>
                <h2 id="tr-deck-title">Pending Decisions</h2>
              </div>
              <div class="tr-deck-nav">
                <button type="button" class="ctrl-chip" id="tr-prev-btn" aria-label="Previous card">&lt;</button>
                <span class="tr-counter" id="tr-counter">0 / 0</span>
                <button type="button" class="ctrl-chip" id="tr-next-btn" aria-label="Next card">&gt;</button>
              </div>
            </div>

            <div id="tr-active-card-slot"></div>

            <!-- Safe 1-Tap Actions Bar -->
            <div class="tr-quick-bar">
              <button type="button" class="tr-qbtn" data-qa="refresh_pulse">Refresh Pulse</button>
              <button type="button" class="tr-qbtn" data-qa="check_sites">Check 7 Sites</button>
              <button type="button" class="tr-qbtn" data-qa="inspect_repo">Repo Status</button>
              <button type="button" class="tr-qbtn" data-qa="trellis_feed">Trellis Feed</button>
            </div>

            <!-- Recently Resolved -->
            <div class="tr-resolved" id="tr-resolved"></div>
          </section>

          <!-- Secondary Column: NASA / Linear GO / HOLD Fleet Lamps -->
          <aside class="tr-fleet-col">
            <div class="tr-panel">
              <div class="tr-panel-head">
                <span>FLEET GO / HOLD LAMPS</span>
                <span id="tr-host-summary" class="tr-mono-dim"></span>
              </div>
              <div class="tr-lamp-grid" id="tr-pillar-lamps"></div>
            </div>

            <div class="tr-panel">
              <div class="tr-panel-head">
                <span>LIVE DOMAIN CHECK-IN</span>
                <span id="tr-sites-badge" class="tr-mono-dim"></span>
              </div>
              <div class="tr-domain-list" id="tr-domain-list"></div>
            </div>
          </aside>
        </div>
      </div>
    `;

    const deckTitleEl = root.querySelector('#tr-deck-title');
    const counterEl = root.querySelector('#tr-counter');
    const prevBtn = root.querySelector('#tr-prev-btn');
    const nextBtn = root.querySelector('#tr-next-btn');
    const cardSlotEl = root.querySelector('#tr-active-card-slot');
    const resolvedEl = root.querySelector('#tr-resolved');
    const pillarLampsEl = root.querySelector('#tr-pillar-lamps');
    const hostSummaryEl = root.querySelector('#tr-host-summary');
    const sitesBadgeEl = root.querySelector('#tr-sites-badge');
    const domainListEl = root.querySelector('#tr-domain-list');

    for (const btn of root.querySelectorAll('[data-qa]')) {
      btn.addEventListener('click', () => {
        const qa = btn.dataset.qa;
        bus.runQuickAction(qa);
        host.activate('steward');
      });
    }

    prevBtn.addEventListener('click', () => {
      const pending = bus.getPendingCards();
      if (pending.length > 0) {
        activeCardIndex = (activeCardIndex - 1 + pending.length) % pending.length;
        render();
      }
    });

    nextBtn.addEventListener('click', () => {
      const pending = bus.getPendingCards();
      if (pending.length > 0) {
        activeCardIndex = (activeCardIndex + 1) % pending.length;
        render();
      }
    });

    function render() {
      const st = bus.state;
      const pending = bus.getPendingCards();
      const resolved = st.cards.filter((c) => c.status !== 'pending');

      if (activeCardIndex >= pending.length) {
        activeCardIndex = Math.max(0, pending.length - 1);
      }

      deckTitleEl.textContent = pending.length > 0 ? `${pending.length} Gate${pending.length === 1 ? '' : 's'} Waiting on You` : 'All Clear';
      counterEl.textContent = pending.length > 0 ? `${activeCardIndex + 1} / ${pending.length}` : '0 / 0';
      prevBtn.disabled = pending.length <= 1;
      nextBtn.disabled = pending.length <= 1;

      if (pending.length === 0) {
        cardSlotEl.innerHTML = `
          <div class="tr-clear-card">
            <div class="tr-clear-lamp">GO</div>
            <h3>Zero Blocking Owner Gates</h3>
            <p>All active venture lanes are running cleanly. Open Steward Chat for a roll call or switch to Command HUD to inspect live commits.</p>
            <div class="tr-card-actions">
              <button type="button" class="btn btn-primary" id="tr-go-steward">Open Steward Chat</button>
              <button type="button" class="btn btn-ghost" id="tr-go-hud">Open Command HUD</button>
            </div>
          </div>
        `;
        cardSlotEl.querySelector('#tr-go-steward')?.addEventListener('click', () => host.activate('steward'));
        cardSlotEl.querySelector('#tr-go-hud')?.addEventListener('click', () => host.activate('command'));
      } else {
        const c = pending[activeCardIndex];
        const pillar = st.pillars.find((p) => p.id === c.pillar);
        const agent = bus.getAgent(c.agentId);
        cardSlotEl.innerHTML = `
          <article class="tr-decision-card">
            <div class="tr-card-top">
              <span class="tr-card-tag">${escapeHtml((pillar?.shortName || c.impact || 'OWNER GATE').toUpperCase())}</span>
              <span class="tr-card-index">CARD ${activeCardIndex + 1} OF ${pending.length}</span>
            </div>
            <h3 class="tr-card-title">${escapeHtml(c.title)}</h3>
            <p class="tr-card-summary">${escapeHtml(c.summary)}</p>
            <pre class="tr-card-diff">${escapeHtml(c.diff || 'No diff preview attached')}</pre>
            <div class="tr-card-meta">
              <span>Lead: <strong>${escapeHtml(agent ? agent.name : c.agentId)}</strong></span>
              <span>${escapeHtml(c.reversibility || 'Owner call')}</span>
            </div>
            <div class="tr-card-actions">
              <button type="button" class="btn btn-ok tr-thumb-btn" id="tr-approve">Approve</button>
              <button type="button" class="btn btn-ghost tr-thumb-btn" id="tr-defer">Defer</button>
              <button type="button" class="btn btn-ghost tr-thumb-btn" id="tr-ask">Ask Steward</button>
            </div>
          </article>
        `;
        cardSlotEl.querySelector('#tr-approve')?.addEventListener('click', () => bus.answerCard(c.id, 'approved'));
        cardSlotEl.querySelector('#tr-defer')?.addEventListener('click', () => bus.answerCard(c.id, 'deferred'));
        cardSlotEl.querySelector('#tr-ask')?.addEventListener('click', () => {
          host.activate('steward');
          bus.sendStewardMessage(`Brief me on this gate before I approve it: ${c.title}`);
        });
      }

      if (resolved.length > 0) {
        resolvedEl.innerHTML = `
          <div class="tr-resolved-head">DECIDED THIS SESSION (${resolved.length})</div>
          <div class="tr-resolved-list">
            ${resolved
              .map(
                (r) => `
              <div class="tr-resolved-row">
                <span class="lamp ${r.status === 'approved' ? 'lamp-go' : 'lamp-neutral'}">${escapeHtml(r.status.toUpperCase())}</span>
                <span class="tr-resolved-title">${escapeHtml(r.title)}</span>
              </div>`
              )
              .join('')}
          </div>
        `;
      } else {
        resolvedEl.innerHTML = '';
      }

      // Fleet GO/HOLD lamps
      hostSummaryEl.textContent = `RAM ${st.host.mem_used_pct || 0}% · LD ${Number(st.host.load_1 || 0).toFixed(2)}`;
      pillarLampsEl.innerHTML = st.pillars
        .map((p) => {
          const status = p.paused ? 'PAUSED' : p.bottleneck ? 'HOLD' : 'GO';
          const cls = p.paused ? 'lamp-neutral' : p.bottleneck ? 'lamp-hold' : 'lamp-go';
          return `
            <button type="button" class="tr-lamp-card" data-pillar="${escapeHtml(p.id)}">
              <div class="tr-lamp-top">
                <span class="tr-lamp-name">${escapeHtml(p.shortName)}</span>
                <span class="lamp ${cls}">${status}</span>
              </div>
              <div class="tr-lamp-sub">
                <span>${p.progressPct}%</span>
                <span>${escapeHtml(p.branch || 'master')} · ${escapeHtml(p.sha || 'HEAD')}</span>
              </div>
              <div class="tr-bar"><span style="width:${Math.min(100, p.progressPct)}%;background:${escapeHtml(p.darkColor || p.color)}"></span></div>
            </button>
          `;
        })
        .join('');

      for (const el of pillarLampsEl.querySelectorAll('[data-pillar]')) {
        el.addEventListener('click', () => {
          bus.selectPillar(el.dataset.pillar);
          host.activate('command');
        });
      }

      // Live Domain Check-In Strip
      const sh = st.siteHealth;
      if (sh && sh.total > 0) {
        sitesBadgeEl.textContent = `${sh.green}/${sh.total} GREEN · TLS ${Math.round(sh.min_tls_days || 0)}d`;
        if (Array.isArray(sh.domains) && sh.domains.length > 0) {
          domainListEl.innerHTML = sh.domains
            .map(
              (d) => `
            <div class="tr-domain-row">
              <span class="lamp ${d.ok ? 'lamp-go' : 'lamp-hold'}">${d.ok ? 'GO' : 'HOLD'}</span>
              <span class="tr-domain-name">${escapeHtml(d.domain)}</span>
              <span class="tr-mono-dim">${d.home_status || 200} · ${Math.round(d.tls_days || 0)}d</span>
            </div>`
            )
            .join('');
        } else {
          domainListEl.innerHTML = `<div class="tr-mono-dim">All ${sh.green}/${sh.total} live domains passing HTTPS + AI bots check.</div>`;
        }
      } else {
        sitesBadgeEl.textContent = 'No check-in loaded';
        domainListEl.innerHTML = `<div class="tr-mono-dim">Tap "Check 7 Sites" to read live domain check-in health.</div>`;
      }
    }

    const unsub = bus.subscribe((_st, kind) => {
      if (kind !== 'tick') render();
    });
    render();
    return () => unsub();
  },

  onKey(e, bus) {
    const pending = bus.getPendingCards();
    if (pending.length === 0) return false;
    if (e.key === 'y' || e.key === 'a') {
      e.preventDefault();
      bus.answerCard(pending[0].id, 'approved');
      return true;
    }
    if (e.key === 'd') {
      e.preventDefault();
      bus.answerCard(pending[0].id, 'deferred');
      return true;
    }
    return false;
  },
};
