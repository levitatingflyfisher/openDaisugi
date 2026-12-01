/* ==========================================================================
   core/bus.js | Shared Live Agent Bus + Cookie Auth + Steward SSE Transport
   Auto-connects to coppice-cockpit (/api/state, /api/events, /api/login,
   /api/steward, /api/steward/history) in live mode, or hydrates gracefully
   from ../pulse/pulse.json in static preview mode.
   ========================================================================== */

export const BACKENDS = ['auto', 'agy', 'opencode', 'local'];

export const BACKEND_LABELS = {
  auto: 'Auto',
  agy: 'Agy',
  opencode: 'OpenCode',
  local: 'Local',
};

export const WORK_JOBS = [
  { id: 'ci_fix', label: 'CI-FIX' },
  { id: 'build', label: 'BUILD' },
  { id: 'visual_qa', label: 'QA' },
  { id: 'docs', label: 'DOCS' },
  { id: 'deploy', label: 'SHIP' },
];

export const BASES = [
  {
    id: 'core_runtime',
    name: 'Core & Warden',
    stationCode: 'CORE',
    color: '#d97706',
    pos: { x: 0.22, y: 0.26 },
  },
  {
    id: 'pando_memory',
    name: 'Pando & Models',
    stationCode: 'FORGE',
    color: '#10b981',
    pos: { x: 0.76, y: 0.24 },
  },
  {
    id: 'daisugi_ux',
    name: 'Daisugi & UX',
    stationCode: 'DAISUGI',
    color: '#38bdf8',
    pos: { x: 0.50, y: 0.50 },
  },
  {
    id: 'harnesses',
    name: 'Harnesses & Doors',
    stationCode: 'DOORS',
    color: '#a855f7',
    pos: { x: 0.22, y: 0.76 },
  },
  {
    id: 'docs_ci',
    name: 'Docs & Release QA',
    stationCode: 'OPS',
    color: '#f43f5e',
    pos: { x: 0.78, y: 0.74 },
  },
];

const DEFAULT_PILLARS = [
  {
    id: 'websites_revenue',
    name: 'Live Websites & Revenue',
    shortName: 'Websites & Cash',
    color: '#9b5117',
    darkColor: '#e59e54',
    northStar: 'Clean deployments, reproducible builds, and live static site checks.',
    progressPct: 88,
    branch: 'master',
    sha: 'a81d4c2',
    dirtyFiles: 0,
    bottleneck: false,
    paused: false,
    blockedCount: 0,
    entities: [],
    stages: { backlog: 1, active: 2, qa: 1, shipped: 5 },
  },
  {
    id: 'local_fleet',
    name: 'Local Fleet & Edge Models',
    shortName: 'Local Fleet',
    color: '#1f6b43',
    darkColor: '#5bc489',
    northStar: 'Unified local-first household app fleet and edge models.',
    progressPct: 84,
    branch: 'master',
    sha: '8eefde8',
    dirtyFiles: 1,
    bottleneck: false,
    paused: false,
    blockedCount: 0,
    entities: [],
    stages: { backlog: 2, active: 3, qa: 1, shipped: 6 },
  },
  {
    id: 'daisugi_ux',
    name: 'openDaisugi & Phone Steward',
    shortName: 'Daisugi & UX',
    color: '#234972',
    darkColor: '#38bdf8',
    northStar: 'Live one-click Phone Steward and modular Command HUD over one Agent Bus.',
    progressPct: 91,
    branch: 'master',
    sha: 'b67e88ea',
    dirtyFiles: 0,
    bottleneck: false,
    paused: false,
    blockedCount: 0,
    entities: [],
    stages: { backlog: 1, active: 3, qa: 1, shipped: 7 },
  },
  {
    id: 'harnesses',
    name: 'Harnesses, Adapters & Doors',
    shortName: 'Harnesses',
    color: '#6b3fa0',
    darkColor: '#c084fc',
    northStar: 'Clean process supervision across agy, opencode, sprig, and local inkling models.',
    progressPct: 86,
    branch: 'master',
    sha: 'fbd8667',
    dirtyFiles: 0,
    bottleneck: true,
    paused: false,
    blockedCount: 1,
    entities: [],
    stages: { backlog: 1, active: 2, qa: 2, shipped: 6 },
  },
  {
    id: 'docs_ci',
    name: 'Docs, Hygiene & Release QA',
    shortName: 'Docs & QA',
    color: '#8f3b31',
    darkColor: '#fb7185',
    northStar: 'Reproducible builds, clean diffs, and pixel-checked mobile + desktop views.',
    progressPct: 80,
    branch: 'master',
    sha: '8d5d82d',
    dirtyFiles: 1,
    bottleneck: true,
    paused: false,
    blockedCount: 1,
    entities: [],
    stages: { backlog: 2, active: 2, qa: 2, shipped: 4 },
  },
];

function nowTime() {
  const d = new Date();
  return d.toTimeString().slice(0, 5);
}

function readAndStripURLToken() {
  if (typeof window === 'undefined') return { urlToken: '', storedToken: '', cleanHash: '' };
  try {
    const u = new URL(window.location.href);
    let urlToken = '';
    let cleanHash = u.hash || '';
    if (u.hash && u.hash.length > 1) {
      const rawHash = u.hash.slice(1);
      if (rawHash.includes('token=')) {
        const hp = new URLSearchParams(rawHash);
        urlToken = (hp.get('token') || '').trim();
        hp.delete('token');
        const nextHash = hp.toString();
        cleanHash = nextHash ? '#' + nextHash : '';
        u.hash = cleanHash;
      }
    }
    if (!urlToken && u.searchParams.has('token')) {
      urlToken = (u.searchParams.get('token') || '').trim();
      u.searchParams.delete('token');
    }
    if (urlToken) {
      window.history.replaceState(null, '', u.pathname + u.search + cleanHash);
      try {
        sessionStorage.setItem('coppice_cockpit_token', urlToken);
      } catch (_) {}
      return { urlToken, storedToken: urlToken, cleanHash };
    }
    const stored = sessionStorage.getItem('coppice_cockpit_token') || '';
    return { urlToken: '', storedToken: stored, cleanHash };
  } catch (_) {
    return { urlToken: '', storedToken: '', cleanHash: '' };
  }
}

function defaultPriorityRow(idx) {
  const presets = [
    { ci_fix: 1, build: 1, visual_qa: 2, docs: 4, deploy: 0 },
    { ci_fix: 1, build: 2, visual_qa: 1, docs: 0, deploy: 3 },
    { ci_fix: 0, build: 1, visual_qa: 1, docs: 2, deploy: 4 },
    { ci_fix: 1, build: 1, visual_qa: 3, docs: 2, deploy: 0 },
    { ci_fix: 2, build: 1, visual_qa: 1, docs: 3, deploy: 2 },
    { ci_fix: 0, build: 2, visual_qa: 1, docs: 1, deploy: 3 },
  ];
  return { ...presets[idx % presets.length] };
}

function makeInitialState(initialToken) {
  return {
    theme: 'dark',
    activeTargetId: 'steward',
    selectedAgentIds: ['worker-a'],
    selectedPillarId: 'daisugi_ux',
    selectedRepo: '',
    transportMode: 'snapshot', // 'live' | 'snapshot' | 'demo'
    transportLabel: 'Snapshot',
    liveConnected: false,
    authRequired: false,
    authenticated: false,
    authToken: initialToken || '',
    lastUpdated: nowTime(),
    hostname: 'local-host',
    adapters: ['agy', 'codex', 'opencode', 'pi', 'sprig'],
    observers: [
      {
        name: 'hermes',
        read_only: true,
        available: false,
        status: 'standby',
        message_count: 0,
        note: 'connect live coppice-cockpit for direct SQLite observation',
      },
    ],
    host: {
      cpu_cores: 8,
      load_1: 0.42,
      load_5: 0.38,
      load_15: 0.35,
      mem_total_mb: 32768,
      mem_used_mb: 11240,
      mem_avail_mb: 21528,
      mem_used_pct: 34,
      disk_total_gb: 950.0,
      disk_free_gb: 420.5,
      disk_used_pct: 56,
      running_procs: 2,
      total_procs: 318,
      uptime_sec: 86400,
    },
    siteHealth: null,
    pulseMeta: {
      title: 'Workshop Pulse: Live Fleet',
      generatedAt: 'static seed',
      summary: {
        entities: 6,
        pillars: 5,
        avg_progress: 85,
        ready: 4,
        owner_calls: 2,
        owner_gates: 2,
        repos_scanned: 5,
        repos_touched_today: 3,
        repos_dirty: 0,
        live_previews: 4,
        live_domains: 0,
      },
    },
    pillars: DEFAULT_PILLARS.map((p) => ({ ...p, entities: [], stages: { ...p.stages } })),
    recentCommits: [
      {
        repo: 'openDaisugi',
        branch: 'master',
        sha: 'b67e88ea',
        subject: 'Live Phone Steward and modular Command HUD',
        commit_date: '2026-11-24',
        commit_ts: 1795470000,
        dirty_files: 0,
      },
    ],
    controls: {
      pinned_tasks: [],
      paused_lanes: [],
      active_skin: 'steward',
      steward_notes: [],
    },
    audit: [],
    pairing: {
      url: typeof window !== 'undefined' ? window.location.origin + '/' : 'http://127.0.0.1:8787/',
      tailscale: false,
      tailscale_http: false,
      tailscale_cmd: 'coppice-cockpit --bind-tailscale-http --addr <tailscale-ip>:8091',
      qr_endpoint: '',
      token_required: false,
    },
    resources: {
      quotaPct: 74,
      localGpuPct: 34,
      supplyUsed: 6,
      supplyMax: 12,
      activeBackend: 'auto',
    },
    stewardTurns: [],
    stewardBusy: false,
    steward: {
      id: 'steward',
      name: 'Floor Steward',
      role: 'Live Workshop Coordinator',
      thread: [
        {
          id: 'sm-welcome',
          sender: 'steward',
          author: 'Floor Steward',
          backend: 'auto',
          time: nowTime(),
          paragraphs: [
            'Phone Steward is online. Tap a quick prompt below or type directly to run a live bounded Steward turn with workshop pulse context and automatic Pando logging.',
          ],
        },
      ],
    },
    agents: [
      {
        id: 'worker-a',
        name: 'Steward',
        role: 'Floor Coordinator',
        station: 'DAISUGI',
        base: 'daisugi_ux',
        backend: 'agy',
        status: 'working',
        task: 'Streaming live SSE telemetry and Steward turns over coppice-cockpit',
        progress: 91,
        contextPct: 34,
        elapsedSec: 215,
        controlGroup: 1,
        color: '#38bdf8',
        priorities: defaultPriorityRow(0),
        sparkline: [54, 62, 69, 76, 82, 86, 89, 91],
        checklist: [
          { text: 'Verify live Steward /api/steward SSE streaming', done: true },
          { text: 'Check live domain health check-in', done: true },
          { text: 'Clear pending owner approvals', done: false },
        ],
        artifacts: [{ title: 'Live State JSON', subtitle: 'Current bus snapshot', href: './api/state' }],
        logs: ['[live] Heartbeat nominal across 5 lanes', '[live] Steward runner armed (agy / opencode / local)'],
        chat: [{ id: 'c-a-1', sender: 'agent', author: 'Steward', backend: 'agy', time: nowTime(), text: 'Standing by. Tap any approval card or send an order.' }],
      },
      {
        id: 'worker-b',
        name: 'Builder',
        role: 'Local Fleet',
        station: 'FLEET',
        base: 'local_fleet',
        backend: 'agy',
        status: 'working',
        task: 'Verifying local-first monorepo tests and backup round-trips',
        progress: 86,
        contextPct: 44,
        elapsedSec: 480,
        controlGroup: 2,
        color: '#34d399',
        priorities: defaultPriorityRow(1),
        sparkline: [60, 68, 72, 76, 80, 83, 85, 86],
        checklist: [
          { text: 'Run fleet conformance checks', done: true },
          { text: 'Verify encrypted backup round-trips', done: true },
        ],
        artifacts: [],
        logs: ['[live] Fleet conformance passing', '[live] Backup UI verified on mobile viewport'],
        chat: [{ id: 'c-b-1', sender: 'agent', author: 'Builder', backend: 'agy', time: nowTime(), text: 'Local fleet is green.' }],
      },
      {
        id: 'worker-c',
        name: 'Publisher',
        role: 'Sites & Publishing',
        station: 'SITES',
        base: 'websites_revenue',
        backend: 'opencode',
        status: 'working',
        task: 'Monitoring live HTTPS domains and storefront conversion polish',
        progress: 89,
        contextPct: 39,
        elapsedSec: 340,
        controlGroup: 3,
        color: '#e59e54',
        priorities: defaultPriorityRow(2),
        sparkline: [70, 74, 78, 80, 84, 86, 88, 89],
        checklist: [
          { text: 'Verify hosted domains HTTP 200 and TLS > 85d', done: true },
          { text: 'Check robots.txt and llms.txt endpoints', done: true },
        ],
        artifacts: [],
        logs: ['[live] Live domains green', '[live] Zero external trackers confirmed'],
        chat: [{ id: 'c-c-1', sender: 'agent', author: 'Publisher', backend: 'opencode', time: nowTime(), text: 'All sites green with 90d TLS margin.' }],
      },
      {
        id: 'worker-d',
        name: 'Warden',
        role: 'Harnesses & Doors',
        station: 'DOORS',
        base: 'harnesses',
        backend: 'opencode',
        status: 'blocked',
        task: 'Waiting on owner sign-off for Tailscale CGNAT bind rollout',
        progress: 82,
        contextPct: 68,
        elapsedSec: 610,
        controlGroup: 4,
        color: '#c084fc',
        priorities: defaultPriorityRow(3),
        sparkline: [55, 62, 68, 74, 79, 81, 82, 82],
        checklist: [
          { text: 'Restrict --bind-tailscale-http strictly to 100.64.0.0/10', done: true },
          { text: 'Owner approval to enable systemd user service', done: false },
        ],
        artifacts: [],
        logs: ['[approval] Ready for owner decision on Tailscale bind', '[test] Race suite 100% green'],
        chat: [{ id: 'c-d-1', sender: 'agent', author: 'Warden', backend: 'opencode', time: nowTime(), text: 'Approval needed: enable coppice-cockpit.service on 100.64.0.10:8091?' }],
      },
      {
        id: 'worker-e',
        name: 'Inspector',
        role: 'Visual QA & Hygiene',
        station: 'OPS',
        base: 'docs_ci',
        backend: 'local',
        status: 'blocked',
        task: 'Pixel-checking 390px phone Triage Deck and 1440px Command HUD',
        progress: 80,
        contextPct: 52,
        elapsedSec: 290,
        controlGroup: 5,
        color: '#fb7185',
        priorities: defaultPriorityRow(4),
        sparkline: [48, 55, 62, 68, 72, 75, 78, 80],
        checklist: [
          { text: 'Verify 0px horizontal overflow at 390x844', done: true },
          { text: 'Sign off desktop 1440x900 Command HUD density', done: false },
        ],
        artifacts: [],
        logs: ['[qa] 0 console errors across all 5 modular skins', '[approval] Awaiting morning owner review'],
        chat: [{ id: 'c-e-1', sender: 'agent', author: 'Inspector', backend: 'local', time: nowTime(), text: 'Ready for your morning sign-off.' }],
      },
    ],
    cards: [
      {
        id: 'card-tailscale-unit',
        agentId: 'worker-d',
        pillar: 'harnesses',
        title: 'Enable coppice-cockpit on Tailscale :8091',
        summary: 'Plain HTTP strictly fenced to 100.64.0.0/10 WireGuard interface with HttpOnly cookie auth.',
        impact: 'One-Click Phone Steward',
        reversibility: 'Reversible via systemctl',
        diff: '+ --bind-tailscale-http --addr 100.64.0.10:8091\n+ HttpOnly SameSite=Strict cookie from #token=\n  Tests: go test -race PASS',
        status: 'pending',
        createdAt: nowTime(),
      },
      {
        id: 'card-release-qa',
        agentId: 'worker-e',
        pillar: 'docs_ci',
        title: 'Approve responsive viewport QA sweep',
        summary: 'Zero horizontal overflow across 390px phone and 1440px desktop views with clean console output.',
        impact: 'Release QA',
        reversibility: 'Read-only check',
        diff: '  390x844 phone   : 0px overflow\n  1440x900 desktop: PASS\n  console errors  : 0',
        status: 'pending',
        createdAt: nowTime(),
      },
    ],
    willowRooms: [],
    activeWillowRoom: '',
    willowViews: {},
    willowExpandedBlobs: {},
    willowPending: {},
    willowDrafts: {},
    willowErrors: {},
    willowSettledIds: {},
    willowImpact: {},
    willowDrawerOpen: false,
    willowLoading: false,
    willowSyncing: false,
    willowAuthor: 'human',
  };
}

function classifyEntityStage(entity) {
  const pct = Number(entity.progress_pct || 0);
  const st = String(entity.status || '').toLowerCase();
  if (st.includes('blocked')) return 'qa';
  if (pct >= 90) return 'shipped';
  if (pct >= 75) return 'active';
  return 'backlog';
}

function hasRealOwnerCall(entity) {
  const c = String(entity.owner_call || '').trim();
  if (!c) return false;
  return !/^none\b/i.test(c);
}

function mapPulseToState(state, pulse, liveSnap = null) {
  if (!pulse) return;

  state.pulseMeta = {
    title: pulse.title || 'Workshop Pulse',
    generatedAt: pulse.generated_at || nowTime(),
    summary: pulse.summary || state.pulseMeta.summary,
  };

  const pausedSet = new Set((state.controls && state.controls.paused_lanes) || []);
  const entities = Array.isArray(pulse.entities) ? pulse.entities : [];
  const repos = Array.isArray(pulse.repos) ? pulse.repos : [];
  const rawPillars = Array.isArray(pulse.pillars) && pulse.pillars.length > 0 ? pulse.pillars : DEFAULT_PILLARS;

  state.pillars = rawPillars.map((p, idx) => {
    const pid = p.id;
    const pEntities = entities.filter((e) => e.pillar === pid);
    const avgPct =
      pEntities.length > 0
        ? Math.round(pEntities.reduce((acc, e) => acc + (Number(e.progress_pct) || 0), 0) / pEntities.length)
        : 80 + idx * 2;
    const stages = { backlog: 0, active: 0, qa: 0, shipped: 0 };
    let blockedCount = 0;
    for (const ent of pEntities) {
      const stage = classifyEntityStage(ent);
      stages[stage] += 1;
      if (String(ent.status || '').includes('blocked')) {
        blockedCount += 1;
      }
    }
    const sampleRepo = repos[idx] || repos[0] || { branch: 'master', sha: 'HEAD', dirty_files: 0 };
    const isPaused = pausedSet.has(pid);

    return {
      id: pid,
      name: p.name || pid,
      shortName: p.short_name || p.shortName || p.name || pid,
      color: p.color || '#38bdf8',
      darkColor: p.dark_color || p.darkColor || p.color || '#38bdf8',
      northStar: p.north_star || p.northStar || '',
      progressPct: avgPct,
      branch: sampleRepo.branch || 'master',
      sha: sampleRepo.sha || 'HEAD',
      dirtyFiles: Number(sampleRepo.dirty_files || 0),
      blockedCount,
      bottleneck: isPaused || blockedCount > 0,
      paused: isPaused,
      entities: pEntities.map((e) => ({
        slug: e.slug,
        name: e.name,
        role: e.role || e.category || 'lead',
        progressPct: Number(e.progress_pct || 0),
        status: e.status || 'ready',
        statusLabel: e.status_label || e.status || 'ready',
        latestShipped: e.latest_shipped || '',
        ownerCall: e.owner_call || '',
        domainOrRepo: e.domain_or_repo || '',
        stage: classifyEntityStage(e),
      })),
      stages,
    };
  });

  state.pillars.slice(0, BASES.length).forEach((p, idx) => {
    BASES[idx].id = p.id;
    BASES[idx].name = p.shortName;
    BASES[idx].color = p.darkColor || p.color;
  });

  const existingById = new Map(state.agents.map((a) => [a.id, a]));
  const picked = entities.slice(0, 6);
  if (picked.length > 0) {
    const backends = ['agy', 'opencode', 'agy', 'local', 'agy', 'opencode'];
    state.agents = picked.map((ent, idx) => {
      const id = ent.slug || `lead-${idx + 1}`;
      const prev = existingById.get(id);
      const baseObj = BASES.find((b) => b.id === ent.pillar) || BASES[idx % BASES.length];
      const isBlocked = String(ent.status || '').toLowerCase().includes('blocked');
      const isPaused = pausedSet.has(ent.pillar) || pausedSet.has(id);
      const status = isPaused ? 'idle' : isBlocked ? 'blocked' : 'working';
      const wins = Array.isArray(ent.today_wins) ? ent.today_wins : [];
      const p0s = Array.isArray(ent.p0) ? ent.p0 : [];
      const checklist = [
        ...wins.slice(0, 2).map((w) => ({ text: w.slice(0, 84), done: true })),
        ...p0s.slice(0, 1).map((t) => ({ text: t.slice(0, 84), done: false })),
      ];
      if (checklist.length === 0) {
        checklist.push({ text: (ent.latest_shipped || ent.north_star || 'Active lane work').slice(0, 84), done: ent.progress_pct >= 85 });
      }
      const artifacts = Array.isArray(ent.preview_links)
        ? ent.preview_links.slice(0, 3).map((l) => ({ title: l.label, subtitle: ent.domain_or_repo || ent.role || '', href: l.href }))
        : prev?.artifacts || [];

      return {
        id,
        name: (ent.name || id).split('(')[0].trim(),
        role: ent.role || ent.category || 'Workshop Lead',
        station: baseObj.stationCode,
        base: baseObj.id,
        backend: prev?.backend || backends[idx % backends.length],
        status,
        task: ent.owner_call || ent.latest_shipped || ent.north_star || 'Active workshop dispatch',
        progress: Number(ent.progress_pct || 80),
        contextPct: prev?.contextPct ?? (26 + ((idx * 11) % 44)),
        elapsedSec: prev?.elapsedSec ?? (180 + idx * 145),
        controlGroup: (idx % 5) + 1,
        color: baseObj.color,
        priorities: prev?.priorities || defaultPriorityRow(idx),
        sparkline: prev?.sparkline || [52, 58, 64, 70, 74, 79, Math.max(20, Number(ent.progress_pct || 80) - 3), Number(ent.progress_pct || 80)],
        checklist,
        artifacts,
        logs: prev?.logs || [
          `[${pulse.generated_at || nowTime()}] ${ent.status_label || ent.status}`,
          `[${pulse.generated_at || nowTime()}] ${(ent.latest_shipped || ent.north_star || '').slice(0, 96)}`,
        ],
        chat: prev?.chat || [
          {
            id: `c-${id}-init`,
            sender: 'agent',
            author: (ent.name || id).split('(')[0].trim(),
            backend: backends[idx % backends.length],
            time: nowTime(),
            text: ent.latest_shipped || ent.north_star || 'Standing by on live workshop pulse.',
          },
        ],
      };
    });
    if (!state.agents.some((a) => state.selectedAgentIds.includes(a.id))) {
      state.selectedAgentIds = [state.agents[0].id];
    }
    state.resources.supplyUsed = state.agents.length;
  }

  const answered = new Map(state.cards.filter((c) => c.status !== 'pending').map((c) => [c.id, c]));
  const realCards = [];
  for (const ent of entities) {
    if (!hasRealOwnerCall(ent)) continue;
    const cid = `approval-${ent.slug}`;
    if (answered.has(cid)) {
      realCards.push(answered.get(cid));
      continue;
    }
    const agId = state.agents.some((a) => a.id === ent.slug) ? ent.slug : state.agents[0].id;
    realCards.push({
      id: cid,
      agentId: agId,
      pillar: ent.pillar || 'daisugi_ux',
      title: `${(ent.name || ent.slug).split('(')[0].trim()}: ${ent.owner_call}`,
      summary: ent.latest_shipped || ent.north_star || 'Owner decision',
      impact: ent.priority_tier || ent.status_label || 'Owner Call',
      reversibility: 'Owner decision',
      diff: `pillar: ${ent.pillar}\nstatus: ${ent.status_label || ent.status}\nrepo: ${ent.domain_or_repo || 'workshop'}\nlatest: ${(ent.latest_shipped || '').slice(0, 96)}`,
      status: 'pending',
      createdAt: (pulse.generated_at || nowTime()).slice(-5),
    });
    if (realCards.length >= 8) break;
  }
  if (realCards.length > 0) {
    state.cards = realCards;
  }

  if ((!liveSnap || !liveSnap.recent_commits || liveSnap.recent_commits.length === 0) && repos.length > 0) {
    state.recentCommits = [...repos]
      .sort((a, b) => (b.commit_ts || 0) - (a.commit_ts || 0))
      .slice(0, 12);
  }
}

/* ==========================================================================
   Pluggable Transports: LiveSSETransport | WorkshopSnapshotTransport
   ========================================================================== */

export class LiveSSETransport {
  constructor(bus) {
    this.bus = bus;
    this.name = 'LIVE · SSE';
    this.es = null;
    this.timer = null;
    this.connected = false;
  }

  async connect() {
    this.disconnect();
    // Exchange URL/session token for an HttpOnly cookie BEFORE opening EventSource
    // so SSE immediately receives authenticated steward_turn frames on mobile Safari/Chrome.
    if (this.bus.state.authToken) {
      await this.login(this.bus.state.authToken, { silent: true });
    }
    await this._fetchState();
    await this._fetchStewardHistory();
    await this.bus.fetchWillowRooms({ silent: true });
    this._openSSE();

    this.timer = setInterval(() => {
      for (const ag of this.bus.state.agents) {
        if (ag.status === 'working' || ag.status === 'blocked') {
          ag.elapsedSec += 1;
        }
      }
      this.bus.emit('tick');
    }, 1500);
  }

  _openSSE() {
    if (this.es) {
      this.es.close();
      this.es = null;
    }
    try {
      this.es = new EventSource('./api/events');
      this.es.addEventListener('snapshot', (ev) => {
        try {
          const snap = JSON.parse(ev.data);
          this.connected = true;
          this.bus._applyLiveSnapshot(snap);
        } catch (_) {}
      });
      this.es.addEventListener('steward_turn', (ev) => {
        try {
          const stEv = JSON.parse(ev.data);
          this.bus._applyStewardStreamEvent(stEv);
        } catch (_) {}
      });
      this.es.onopen = () => {
        this.connected = true;
        this.bus.state.liveConnected = true;
        this.bus.state.transportLabel = 'LIVE · SSE';
        this.bus.emit('state');
      };
      this.es.onerror = () => {
        this.connected = false;
        this.bus.state.liveConnected = false;
        this.bus.state.transportLabel = 'LIVE · RETRY';
        this.bus.emit('state');
      };
    } catch (_) {
      this.connected = false;
    }
  }

  disconnect() {
    if (this.es) {
      this.es.close();
      this.es = null;
    }
    if (this.timer) {
      clearInterval(this.timer);
      this.timer = null;
    }
    this.connected = false;
  }

  async login(token, opts = {}) {
    const clean = String(token || '').trim();
    if (!clean) return false;
    try {
      const res = await fetch('./api/login', {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ token: clean }),
      });
      if (!res.ok) {
        if (!opts.silent) this.bus.notifyToast('Invalid token', 'danger');
        return false;
      }
      this.bus.state.authToken = '';
      this.bus.state.authenticated = true;
      try {
        sessionStorage.removeItem('coppice_cockpit_token');
      } catch (_) {}
      if (!opts.silent) {
        this.bus.notifyToast('Steward session unlocked (HttpOnly cookie)', 'ok');
        this._openSSE();
        await this._fetchStewardHistory();
        await this.bus.fetchWillowRooms({ silent: true });
      }
      this.bus.emit('state');
      return true;
    } catch (_) {
      if (!opts.silent) this.bus.notifyToast('Login request failed', 'warn');
      return false;
    }
  }

  async _fetchState() {
    try {
      const res = await fetch('./api/state', { cache: 'no-store', credentials: 'same-origin' });
      if (!res.ok) return;
      const snap = await res.json();
      this.connected = true;
      this.bus._applyLiveSnapshot(snap);
    } catch (_) {}
  }

  async _fetchStewardHistory() {
    try {
      const headers = {};
      if (this.bus.state.authToken) {
        headers.Authorization = `Bearer ${this.bus.state.authToken}`;
      }
      const res = await fetch('./api/steward/history', {
        cache: 'no-store',
        credentials: 'same-origin',
        headers,
      });
      if (res.status === 401) {
        this.bus.state.authenticated = false;
        this.bus.emit('state');
        return;
      }
      if (!res.ok) return;
      const data = await res.json();
      this.bus.state.authenticated = true;
      if (Array.isArray(data.turns)) {
        this.bus.state.stewardTurns = data.turns;
      }
      this.bus.emit('state');
    } catch (_) {}
  }

  _authHeaders() {
    const headers = { 'Content-Type': 'application/json' };
    if (this.bus.state.authToken) {
      headers.Authorization = `Bearer ${this.bus.state.authToken}`;
    }
    return headers;
  }

  async sendSteward(payload) {
    this.bus.state.stewardBusy = true;
    this.bus.emit('state');
    try {
      const res = await fetch('./api/steward', {
        method: 'POST',
        credentials: 'same-origin',
        headers: this._authHeaders(),
        body: JSON.stringify(payload),
      });
      const data = await res.json().catch(() => ({}));
      if (res.status === 401) {
        this.bus.state.authenticated = false;
        this.bus.state.stewardBusy = false;
        this.bus.notifyToast('Unlock session token first to run Steward', 'warn');
        this.bus.emit('state');
        return null;
      }
      if (!res.ok && !data.turn) {
        this.bus.state.stewardBusy = false;
        this.bus.notifyToast(data.error || `Steward request failed (${res.status})`, 'danger');
        this.bus.emit('state');
        return null;
      }
      if (data.turn) {
        this.bus._upsertStewardTurn(data.turn);
        if (data.turn.status !== 'running') {
          this.bus.state.stewardBusy = false;
        }
      }
      this.bus.emit('state');
      return data.turn || null;
    } catch (_) {
      this.bus.state.stewardBusy = false;
      this.bus.notifyToast('Could not reach /api/steward', 'warn');
      this.bus.emit('state');
      return null;
    }
  }

  async dispatch(intent, payload) {
    const actionMap = {
      pin_task: () => ({ action: 'pin_task', task: payload.task }),
      pause_lane: () => ({ action: 'pause_lane', lane: payload.lane }),
      resume_lane: () => ({ action: 'resume_lane', lane: payload.lane }),
      note_steward: () => ({ action: 'note_steward', note: payload.note }),
      switch_skin: () => ({ action: 'switch_skin', skin: payload.skin }),
    };

    if (actionMap[intent]) {
      const body = actionMap[intent]();
      try {
        const res = await fetch('./api/action', {
          method: 'POST',
          credentials: 'same-origin',
          headers: this._authHeaders(),
          body: JSON.stringify(body),
        });
        const data = await res.json().catch(() => ({}));
        if (!res.ok) {
          if (intent !== 'switch_skin') {
            this.bus.notifyToast(data.error || `Action failed (HTTP ${res.status})`, 'danger');
          }
          return;
        }
        if (data.controls) {
          this.bus.state.controls = data.controls;
          this.bus._syncPausedFlags();
        }
        this.bus.emit('state');
      } catch (_) {
        if (intent !== 'switch_skin') {
          this.bus.notifyToast('Could not reach coppice-cockpit /api/action', 'warn');
        }
      }
      return;
    }

    if (intent === 'sendMessage' && payload.targetId === 'steward') {
      await this.sendSteward({
        message: payload.text,
        backend: payload.backend || this.bus.state.resources.activeBackend,
        repo: payload.repo || this.bus.state.selectedRepo,
        async: true,
      });
    }
  }
}

export class WorkshopSnapshotTransport {
  constructor(bus) {
    this.bus = bus;
    this.name = 'Snapshot';
    this.timer = null;
    this.tickCount = 0;
  }

  connect() {
    this.disconnect();
    this._hydratePulse();
    this.timer = setInterval(() => this._tick(), 1500);
  }

  disconnect() {
    if (this.timer) {
      clearInterval(this.timer);
      this.timer = null;
    }
  }

  async login() {
    this.bus.state.authenticated = true;
    this.bus.emit('state');
    return true;
  }

  async _hydratePulse() {
    for (const url of ['../pulse/pulse.json']) {
      try {
        const res = await fetch(url, { cache: 'no-store' });
        if (!res.ok) continue;
        const pulse = await res.json();
        this.bus.state.transportMode = 'snapshot';
        this.bus.state.transportLabel = `Snapshot ${String(pulse.generated_at || '').slice(-5)}`.trim();
        this.bus.state.lastUpdated = pulse.generated_at || nowTime();
        mapPulseToState(this.bus.state, pulse, null);
        this.bus.emit('state');
        return;
      } catch (_) {}
    }
    this.bus.state.transportMode = 'demo';
    this.bus.state.transportLabel = 'Demo Sim';
    this.bus.emit('state');
  }

  _tick() {
    this.tickCount += 1;
    const st = this.bus.state;
    for (const ag of st.agents) {
      if (ag.status === 'working' || ag.status === 'blocked') {
        ag.elapsedSec += 1;
      }
      if (this.tickCount % 3 === 0) {
        const last = ag.sparkline[ag.sparkline.length - 1] || 60;
        const drift = ag.status === 'working' ? Math.random() * 6 - 2 : -1;
        ag.sparkline = [...ag.sparkline.slice(1), Math.max(12, Math.min(99, Math.round(last + drift)))];
      }
    }
    this.bus.emit('tick');
  }

  async sendSteward(payload) {
    const id = 'snap-' + Date.now();
    const backend = payload.backend || 'auto';
    const turn = {
      id,
      timestamp: new Date().toISOString(),
      message: payload.message || payload.quick_action || 'Status check',
      reply: '',
      backend,
      backend_used: 'snapshot-preview',
      repo: payload.repo || '',
      quick_action: payload.quick_action || '',
      status: 'running',
      pando_logged: false,
    };
    this.bus._upsertStewardTurn(turn);
    this.bus.state.stewardBusy = true;
    this.bus.emit('state');

    setTimeout(() => {
      const pending = this.bus.getPendingCards().length;
      const rooms = (this.bus.state.willowRooms || []).length;
      const reply =
        payload.quick_action === 'room_digest'
          ? `Snapshot Room Digest: ${rooms} shared room(s) indexed. Connect to live coppice-cockpit to inspect live causal branches.`
          : `Snapshot preview reply for "${turn.message}". ${pending} pending approval(s) waiting in Triage Deck. Launch coppice-cockpit live to run real agy/opencode/local turns.`;
      this.bus._upsertStewardTurn({
        ...turn,
        status: 'done',
        reply,
        duration_ms: 140,
      });
      this.bus.state.stewardBusy = false;
      this.bus.emit('state');
    }, 180);
    return turn;
  }

  dispatch(intent, payload) {
    if (intent === 'sendMessage') {
      const { targetId, text, backend } = payload;
      if (targetId === 'steward') {
        this.sendSteward({ message: text, backend });
        return;
      }
      setTimeout(() => {
        const ag = this.bus.getAgent(targetId);
        if (ag) {
          ag.chat.push({
            id: 'c-' + Date.now(),
            sender: 'agent',
            author: ag.name,
            backend: backend || ag.backend,
            time: nowTime(),
            text: `Copy: "${text}". Active progress ${ag.progress}% (${ag.status.toUpperCase()}).`,
          });
          ag.logs.push(`[${nowTime()}] Order: ${text}`);
        }
        this.bus.emit('state');
      }, 150);
    }
  }
}

/* ==========================================================================
   Headless AgentBus
   ========================================================================== */

export class AgentBus {
  constructor() {
    const { storedToken } = readAndStripURLToken();
    this.state = makeInitialState(storedToken);
    this.listeners = new Set();
    this.toastListeners = new Set();
    this._willowImpactSeq = 0;

    this.liveTransport = new LiveSSETransport(this);
    this.snapshotTransport = new WorkshopSnapshotTransport(this);

    const modeMeta =
      typeof document !== 'undefined'
        ? document.querySelector('meta[name="coppice-mode"]')?.getAttribute('content')
        : 'static';
    const params = typeof window !== 'undefined' ? new URLSearchParams(window.location.search) : new URLSearchParams();
    const startLive = modeMeta === 'live' || params.get('mode') === 'live';

    if (startLive) {
      this.state.transportMode = 'live';
      this.state.transportLabel = 'LIVE · SSE';
      this.transport = this.liveTransport;
    } else {
      this.state.transportMode = 'snapshot';
      this.state.transportLabel = 'Snapshot';
      this.state.authenticated = true;
      this.transport = this.snapshotTransport;
    }
    this.transport.connect();
  }

  subscribe(fn) {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  }

  onToast(fn) {
    this.toastListeners.add(fn);
    return () => this.toastListeners.delete(fn);
  }

  notifyToast(message, tone = 'info') {
    for (const fn of this.toastListeners) fn({ message, tone, id: Date.now() + Math.random() });
  }

  emit(kind = 'state') {
    for (const fn of this.listeners) fn(this.state, kind);
  }

  _applyLiveSnapshot(snap) {
    const st = this.state;
    st.transportMode = 'live';
    st.transportLabel = 'LIVE · SSE';
    st.liveConnected = true;
    st.authRequired = Boolean(snap.auth_required);
    if (!st.authRequired) {
      st.authenticated = true;
    }
    st.hostname = snap.hostname || st.hostname;
    st.lastUpdated = snap.timestamp ? new Date(snap.timestamp).toTimeString().slice(0, 8) : nowTime();
    if (Array.isArray(snap.adapters)) st.adapters = snap.adapters;
    if (Array.isArray(snap.observers)) st.observers = snap.observers;
    if (snap.host) {
      st.host = snap.host;
      st.resources.localGpuPct = snap.host.mem_used_pct || st.resources.localGpuPct;
    }
    if (snap.site_health) {
      st.siteHealth = snap.site_health;
    }
    if (Array.isArray(snap.recent_commits) && snap.recent_commits.length > 0) {
      st.recentCommits = snap.recent_commits;
    }
    if (snap.controls) {
      st.controls = snap.controls;
    }
    if (Array.isArray(snap.audit)) {
      st.audit = snap.audit;
    }
    if (snap.pairing) {
      st.pairing = snap.pairing;
    }
    if (Array.isArray(snap.willow_rooms)) {
      st.willowRooms = snap.willow_rooms;
      if (!st.activeWillowRoom && st.willowRooms.length > 0) {
        st.activeWillowRoom = st.willowRooms[0].name;
      }
    }
    if (snap.pulse) {
      mapPulseToState(st, snap.pulse, snap);
    }
    this._syncPausedFlags();
    this.emit('state');
  }

  _applyStewardStreamEvent(ev) {
    if (!ev || !ev.turn) return;
    this._upsertStewardTurn(ev.turn);
    if (ev.phase === 'start' || ev.phase === 'delta') {
      this.state.stewardBusy = true;
    } else if (ev.phase === 'done' || ev.phase === 'error') {
      this.state.stewardBusy = false;
    }
    this.emit('steward');
  }

  _upsertStewardTurn(turn) {
    if (!turn || !turn.id) return;
    const list = this.state.stewardTurns || [];
    const idx = list.findIndex((t) => t.id === turn.id);
    if (idx >= 0) {
      list[idx] = { ...list[idx], ...turn };
    } else {
      list.push(turn);
      if (list.length > 50) list.shift();
    }
    this.state.stewardTurns = list;
  }

  _syncPausedFlags() {
    const pausedSet = new Set((this.state.controls && this.state.controls.paused_lanes) || []);
    for (const p of this.state.pillars) {
      p.paused = pausedSet.has(p.id);
      p.bottleneck = p.paused || (p.blockedCount || 0) > 0 || (p.entities || []).some((e) => String(e.status).includes('blocked'));
    }
    for (const ag of this.state.agents) {
      if (pausedSet.has(ag.base) || pausedSet.has(ag.id)) {
        ag.status = 'idle';
      }
    }
  }

  async loginWithToken(token) {
    return this.transport.login(token);
  }

  setAuthToken(token) {
    this.loginWithToken(token);
  }

  async sendStewardMessage(text, opts = {}) {
    const clean = String(text || '').trim();
    if (!clean) return null;
    const backend = opts.backend || this.state.resources.activeBackend || 'auto';
    const repo = opts.repo !== undefined ? opts.repo : this.state.selectedRepo;
    return this.transport.sendSteward({
      message: clean,
      backend,
      repo,
      async: true,
    });
  }

  async runQuickAction(quickAction, opts = {}) {
    return this.transport.sendSteward({
      quick_action: quickAction,
      message: opts.message || '',
      repo: opts.repo !== undefined ? opts.repo : this.state.selectedRepo,
      target: opts.target || '',
      backend: 'auto',
      async: false,
    });
  }

  setSelectedRepo(repo) {
    this.state.selectedRepo = String(repo || '').trim();
    this.emit('state');
  }

  getAgent(id) {
    return this.state.agents.find((a) => a.id === id) || null;
  }

  getPillar(id) {
    return this.state.pillars.find((p) => p.id === id) || this.state.pillars[0] || null;
  }

  selectPillar(id) {
    if (this.state.pillars.some((p) => p.id === id)) {
      this.state.selectedPillarId = id;
      this.emit('state');
    }
  }

  selectPillarByIndex(oneBasedIdx) {
    const p = this.state.pillars[oneBasedIdx - 1];
    if (p) {
      this.state.selectedPillarId = p.id;
      const ag = this.state.agents.find((a) => a.base === p.id);
      if (ag) this.state.selectedAgentIds = [ag.id];
      this.notifyToast(`Control Group [${oneBasedIdx}]: ${p.shortName}`, 'info');
      this.emit('state');
    }
  }

  jumpNextBlocked() {
    const pending = this.getPendingCards();
    if (pending.length > 0) {
      const card = pending[0];
      if (card.pillar) this.state.selectedPillarId = card.pillar;
      if (card.agentId && this.getAgent(card.agentId)) {
        this.state.selectedAgentIds = [card.agentId];
      }
      this.notifyToast(`F1 Waiting on you: ${card.title.slice(0, 56)}`, 'warn');
      this.emit('state');
      return card;
    }
    const blockedAgent = this.state.agents.find((a) => a.status === 'blocked');
    if (blockedAgent) {
      this.state.selectedAgentIds = [blockedAgent.id];
      this.state.selectedPillarId = blockedAgent.base;
      this.notifyToast(`F1 Focused: ${blockedAgent.name}`, 'warn');
      this.emit('state');
      return blockedAgent;
    }
    this.notifyToast('Nothing waiting: zero blocked units', 'ok');
    return null;
  }

  getPendingCards(agentId = null) {
    return this.state.cards.filter((c) => c.status === 'pending' && (!agentId || c.agentId === agentId));
  }

  setTheme(mode) {
    this.state.theme = mode === 'light' ? 'light' : 'dark';
    document.documentElement.setAttribute('data-theme', this.state.theme);
    this.emit('theme');
  }

  toggleTheme() {
    this.setTheme(this.state.theme === 'dark' ? 'light' : 'dark');
  }

  selectTarget(targetId) {
    this.state.activeTargetId = targetId;
    if (targetId !== 'steward') {
      this.state.selectedAgentIds = [targetId];
    }
    this.emit('state');
  }

  selectAgents(ids) {
    const valid = ids.filter((id) => this.getAgent(id));
    if (valid.length > 0) {
      this.state.selectedAgentIds = valid;
      this.state.activeTargetId = valid[0];
      this.emit('state');
    }
  }

  setBackend(backend) {
    const norm = String(backend || '').toLowerCase();
    if (!BACKENDS.includes(norm)) return;
    this.state.resources.activeBackend = norm;
    this.notifyToast(`Steward backend: ${BACKEND_LABELS[norm] || norm}`, 'ok');
    this.emit('state');
  }

  setPawnPriority(agentId, jobId, nextLevel) {
    const ag = this.getAgent(agentId);
    if (!ag) return;
    if (!ag.priorities) ag.priorities = defaultPriorityRow(0);
    ag.priorities[jobId] = nextLevel;
    this.emit('state');
  }

  pinTask(task) {
    const clean = String(task || '').trim();
    if (!clean) return;
    const pinned = this.state.controls.pinned_tasks || [];
    const idx = pinned.indexOf(clean);
    if (idx >= 0) {
      pinned.splice(idx, 1);
      this.notifyToast(`Unpinned: ${clean}`, 'info');
    } else {
      pinned.push(clean);
      this.notifyToast(`Pinned: ${clean}`, 'ok');
    }
    this.state.controls.pinned_tasks = [...pinned];
    this.transport.dispatch('pin_task', { task: clean });
    this.emit('state');
  }

  pauseLane(lane) {
    const clean = String(lane || '').trim();
    if (!clean) return;
    const set = new Set(this.state.controls.paused_lanes || []);
    set.add(clean);
    this.state.controls.paused_lanes = [...set];
    this._syncPausedFlags();
    this.notifyToast(`Paused lane: ${clean}`, 'warn');
    this.transport.dispatch('pause_lane', { lane: clean });
    this.emit('state');
  }

  resumeLane(lane) {
    const clean = String(lane || '').trim();
    if (!clean) return;
    const set = new Set(this.state.controls.paused_lanes || []);
    set.delete(clean);
    this.state.controls.paused_lanes = [...set];
    this._syncPausedFlags();
    for (const ag of this.state.agents) {
      if (ag.base === clean && ag.status === 'idle') ag.status = 'working';
    }
    this.notifyToast(`Resumed lane: ${clean}`, 'ok');
    this.transport.dispatch('resume_lane', { lane: clean });
    this.emit('state');
  }

  noteSteward(note) {
    const clean = String(note || '').trim();
    if (!clean) return;
    this.transport.dispatch('note_steward', { note: clean });
    this.notifyToast('Steward note recorded', 'ok');
    this.emit('state');
  }

  switchSkinAction(skin) {
    this.state.controls.active_skin = skin;
    if (this.state.transportMode === 'live' && (!this.state.authRequired || this.state.authenticated)) {
      this.transport.dispatch('switch_skin', { skin });
    }
  }

  sendMessage(targetId, text, backend = null) {
    const clean = String(text || '').trim();
    if (!clean) return;
    if (targetId === 'steward') {
      this.sendStewardMessage(clean, { backend: backend || this.state.resources.activeBackend });
      return;
    }
    const ag = this.getAgent(targetId);
    if (!ag) return;
    ag.chat.push({
      id: 'u-' + Date.now(),
      sender: 'user',
      author: 'You',
      backend: backend || this.state.resources.activeBackend,
      time: nowTime(),
      text: clean,
    });
    this.emit('state');
    this.transport.dispatch('sendMessage', { targetId, text: clean, backend: backend || this.state.resources.activeBackend });
  }

  answerCard(cardId, decision, note = '') {
    const card = this.state.cards.find((c) => c.id === cardId);
    if (!card) return;
    card.status = decision;
    card.decisionNote = note;
    card.decidedAt = nowTime();

    const ag = this.getAgent(card.agentId);
    if (ag) {
      const stillBlocked = this.getPendingCards(ag.id).length > 0;
      if (!stillBlocked) {
        ag.status = decision === 'denied' ? 'idle' : 'working';
      }
      ag.logs.push(`[${nowTime()}] Approval ${decision.toUpperCase()}: ${card.title}`);
    }

    this.notifyToast(`Approval ${decision}:${card.title.slice(0, 48)}`, decision === 'approved' ? 'ok' : 'warn');
    if (this.state.transportMode === 'live' && (!this.state.authRequired || this.state.authenticated)) {
      const qa = decision === 'approved' ? 'approve_queue' : 'defer_queue';
      this.runQuickAction(qa, { target: card.title });
    }
    this.emit('state');
  }

  commandAgent(agentId, cmd, payload = {}) {
    const ag = this.getAgent(agentId);
    if (!ag) return;
    const t = nowTime();
    switch (cmd) {
      case 'pause':
      case 'stop':
        ag.status = 'idle';
        ag.logs.push(`[${t}] Placed on hold`);
        this.pauseLane(ag.base);
        return;
      case 'resume':
        ag.status = 'working';
        ag.logs.push(`[${t}] Resumed`);
        this.resumeLane(ag.base);
        return;
      case 'assign': {
        const order = String(payload.task || 'Run verification sweep').trim();
        ag.task = order;
        ag.status = 'working';
        ag.logs.push(`[${t}] Assigned: ${order}`);
        this.notifyToast(`Assigned ${ag.name}: ${order}`, 'ok');
        break;
      }
      case 'toggleChecklist': {
        const idx = payload.index;
        if (ag.checklist[idx]) ag.checklist[idx].done = !ag.checklist[idx].done;
        break;
      }
      default:
        break;
    }
    this.emit('state');
  }

  _willowHeaders(isJson = false) {
    const headers = {};
    if (isJson) headers['Content-Type'] = 'application/json';
    if (this.state.authToken) {
      headers.Authorization = `Bearer ${this.state.authToken}`;
    }
    return headers;
  }

  async fetchWillowRooms(opts = {}) {
    try {
      const res = await fetch('./api/willow/rooms', {
        cache: 'no-store',
        credentials: 'same-origin',
        headers: this._willowHeaders(false),
      });
      if (res.status === 401) {
        this.state.authenticated = false;
        this.emit('willow');
        return [];
      }
      if (!res.ok) return this.state.willowRooms;
      const data = await res.json();
      if (Array.isArray(data.rooms)) {
        this.state.willowRooms = data.rooms;
        if (
          this.state.activeWillowRoom &&
          !data.rooms.some((r) => r.name === this.state.activeWillowRoom)
        ) {
          this.state.activeWillowRoom = data.rooms[0]?.name || '';
        } else if (!this.state.activeWillowRoom && data.rooms.length > 0) {
          this.state.activeWillowRoom = data.rooms[0].name;
        }
        this.emit('willow');
      }
      return this.state.willowRooms;
    } catch (_) {
      if (!opts.silent) this.notifyToast('Could not load Shared Rooms', 'warn');
      return this.state.willowRooms;
    }
  }

  setWillowDraft(name, text) {
    const clean = String(name || '').trim();
    if (!clean) return;
    this.state.willowDrafts[clean] = String(text ?? '');
  }

  getWillowDraft(name) {
    const clean = String(name || '').trim();
    if (!clean) return '';
    return String(this.state.willowDrafts[clean] || '');
  }

  clearWillowError(name) {
    const clean = String(name || '').trim();
    if (!clean) return;
    if (this.state.willowErrors[clean]) {
      delete this.state.willowErrors[clean];
      this.emit('willow');
    }
  }

  isWillowEventSettled(eventId) {
    if (!eventId) return false;
    const exp = this.state.willowSettledIds[eventId];
    if (!exp) return false;
    if (Date.now() > exp) {
      delete this.state.willowSettledIds[eventId];
      return false;
    }
    return true;
  }

  triggerWillowImpact(name, kind) {
    const clean = String(name || '').trim() || '__global__';
    if (kind !== 'merge' && kind !== 'deny') return;
    const seq = ++this._willowImpactSeq;
    this.state.willowImpact[clean] = { kind, seq, ts: Date.now() };
    this.emit('willow');
    setTimeout(() => {
      if (this.state.willowImpact[clean] && this.state.willowImpact[clean].seq === seq) {
        delete this.state.willowImpact[clean];
      }
    }, 260);
  }

  async createWillowRoom(name) {
    const clean = String(name || '').trim();
    if (!clean) return null;
    try {
      const res = await fetch('./api/willow/rooms', {
        method: 'POST',
        credentials: 'same-origin',
        headers: this._willowHeaders(true),
        body: JSON.stringify({ name: clean }),
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) {
        const msg = data.error || `Create room failed (${res.status})`;
        this.notifyToast(msg, 'danger');
        this.triggerWillowImpact(this.state.activeWillowRoom || '__global__', 'deny');
        return null;
      }
      this.state.activeWillowRoom = data.name || clean;
      this.notifyToast(`Room ready: ${this.state.activeWillowRoom}`, 'ok');
      await this.fetchWillowRooms({ silent: true });
      await this.fetchWillowRoomView(this.state.activeWillowRoom);
      return data;
    } catch (_) {
      this.notifyToast('Create room request failed', 'danger');
      this.triggerWillowImpact(this.state.activeWillowRoom || '__global__', 'deny');
      return null;
    }
  }

  async joinWillowRoom(inviteUri) {
    const clean = String(inviteUri || '').trim();
    if (!clean) return null;
    try {
      const res = await fetch('./api/willow/rooms', {
        method: 'POST',
        credentials: 'same-origin',
        headers: this._willowHeaders(true),
        body: JSON.stringify({ invite_uri: clean }),
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) {
        const msg = data.error || `Join room failed (${res.status})`;
        this.notifyToast(msg, 'danger');
        this.triggerWillowImpact(this.state.activeWillowRoom || '__global__', 'deny');
        return null;
      }
      this.state.activeWillowRoom = data.name || data.room_id || '';
      this.notifyToast(`Joined room: ${this.state.activeWillowRoom}`, 'ok');
      await this.fetchWillowRooms({ silent: true });
      if (this.state.activeWillowRoom) {
        await this.fetchWillowRoomView(this.state.activeWillowRoom);
        if ((data.sync?.pulled_events || 0) > 0 || (data.event_count || 0) > 0) {
          this.triggerWillowImpact(this.state.activeWillowRoom, 'merge');
        }
      }
      return data;
    } catch (_) {
      this.notifyToast('Join room request failed', 'danger');
      this.triggerWillowImpact(this.state.activeWillowRoom || '__global__', 'deny');
      return null;
    }
  }

  async fetchWillowRoomView(name, opts = {}) {
    const clean = String(name || '').trim();
    if (!clean) return null;
    this.state.activeWillowRoom = clean;
    if (!opts.silent) {
      this.state.willowLoading = true;
      this.emit('willow');
    }
    try {
      const res = await fetch(`./api/willow/rooms/${encodeURIComponent(clean)}/view`, {
        cache: 'no-store',
        credentials: 'same-origin',
        headers: this._willowHeaders(false),
      });
      const data = await res.json().catch(() => ({}));
      this.state.willowLoading = false;
      if (!res.ok) {
        if (!opts.silent) {
          this.notifyToast(data.error || `Could not open room ${clean}`, 'danger');
        }
        this.emit('willow');
        return null;
      }
      this.state.willowViews[clean] = data;
      this.emit('willow');
      return data;
    } catch (_) {
      this.state.willowLoading = false;
      this.emit('willow');
      return null;
    }
  }

  async postWillowMessage(name, payload) {
    const clean = String(name || '').trim();
    if (!clean) return null;
    const body = {
      author: String(payload?.author || this.state.willowAuthor || 'human').trim() || 'human',
      text: String(payload?.text || ''),
      kind: String(payload?.kind || 'human'),
    };
    if (payload?.summary !== undefined && payload?.summary !== null && String(payload.summary).trim() !== '') {
      body.summary = String(payload.summary).trim();
    }
    if (payload?.reply_to) {
      body.reply_to = String(payload.reply_to).trim();
    }

    // Clear prior inline error and append optimistic pending card synchronously (< 1 ms).
    delete this.state.willowErrors[clean];
    const tempId = `pending-${Date.now()}-${Math.random().toString(36).slice(2, 7)}`;
    const firstLine = body.text.split(/\r?\n/).find((line) => line.trim()) || body.text;
    const previewSummary =
      body.summary || (firstLine.length > 120 ? `${firstLine.slice(0, 117)}...` : firstLine);
    const pendingItem = {
      tempId,
      event_id: tempId,
      author: body.author,
      kind: body.kind,
      hlc_ms: Date.now(),
      parents: [],
      pending: true,
      payload: {
        text: body.text,
        summary: previewSummary,
        reply_to: body.reply_to || '',
      },
    };
    const prevPending = Array.isArray(this.state.willowPending[clean]) ? this.state.willowPending[clean] : [];
    this.state.willowPending[clean] = [...prevPending, pendingItem];
    this.emit('willow');

    const removePending = () => {
      const list = Array.isArray(this.state.willowPending[clean]) ? this.state.willowPending[clean] : [];
      this.state.willowPending[clean] = list.filter((item) => item.tempId !== tempId);
    };

    const rollbackWithError = (message, hint, code) => {
      removePending();
      const existingDraft = String(this.state.willowDrafts[clean] || '');
      this.state.willowDrafts[clean] = existingDraft ? `${body.text}\n${existingDraft}` : body.text;
      this.state.willowErrors[clean] = {
        message,
        hint: hint || '',
        code: code || 'post_failed',
        ts: Date.now(),
      };
      this.notifyToast(message, 'danger');
      this.triggerWillowImpact(clean, 'deny');
    };

    const prevHeadsCount = Array.isArray(this.state.willowViews[clean]?.heads)
      ? this.state.willowViews[clean].heads.length
      : 0;

    try {
      const res = await fetch(`./api/willow/rooms/${encodeURIComponent(clean)}/post`, {
        method: 'POST',
        credentials: 'same-origin',
        headers: this._willowHeaders(true),
        body: JSON.stringify(body),
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) {
        rollbackWithError(
          data.error || `Post rejected (HTTP ${res.status})`,
          data.hint || 'Check the message details and press Enter to retry.',
          data.code || `http_${res.status}`
        );
        return null;
      }

      removePending();
      const verifiedEvent = data.event || null;
      const verifiedId = String(data.event_id || verifiedEvent?.event_id || '').trim();
      if (verifiedEvent && verifiedId) {
        const currentView = this.state.willowViews[clean] || {
          name: clean,
          room_id: clean,
          events: [],
          heads: [],
          participants: [],
          total_events: 0,
          event_count: 0,
        };
        const existingEvents = Array.isArray(currentView.events) ? currentView.events : [];
        const withoutDup = existingEvents.filter((ev) => ev.event_id !== verifiedId);
        const nextParticipants = new Set(Array.isArray(currentView.participants) ? currentView.participants : []);
        if (verifiedEvent.author) nextParticipants.add(verifiedEvent.author);
        this.state.willowViews[clean] = {
          ...currentView,
          events: [...withoutDup, verifiedEvent],
          heads: Array.isArray(data.heads) ? data.heads : currentView.heads,
          digest: data.digest || currentView.digest,
          total_events: data.event_count ?? withoutDup.length + 1,
          event_count: data.event_count ?? withoutDup.length + 1,
          participants: [...nextParticipants],
          last_activity: verifiedEvent.hlc_ms || Date.now(),
        };
        this.state.willowSettledIds[verifiedId] = Date.now() + 900;
        setTimeout(() => {
          delete this.state.willowSettledIds[verifiedId];
        }, 950);

        // Keep room summary strip fresh immediately before background poll returns.
        const rmIdx = (this.state.willowRooms || []).findIndex((r) => r.name === clean);
        if (rmIdx >= 0) {
          const prevRm = this.state.willowRooms[rmIdx];
          const rmPeers = new Set(Array.isArray(prevRm.participants) ? prevRm.participants : []);
          if (verifiedEvent.author) rmPeers.add(verifiedEvent.author);
          const nextSummary = String(verifiedEvent.payload?.summary || previewSummary || prevRm.latest_summary || '');
          this.state.willowRooms[rmIdx] = {
            ...prevRm,
            event_count: data.event_count ?? (prevRm.event_count || 0) + 1,
            heads: Array.isArray(data.heads) ? data.heads : prevRm.heads,
            digest: data.digest || prevRm.digest,
            last_activity: verifiedEvent.hlc_ms || Date.now(),
            latest_summary: nextSummary,
            participants: [...rmPeers],
          };
        }
      }

      const nextHeadsCount = Array.isArray(data.heads) ? data.heads.length : prevHeadsCount;
      if (prevHeadsCount > 1 && nextHeadsCount <= 1) {
        this.triggerWillowImpact(clean, 'merge');
      } else {
        this.emit('willow');
      }

      // Refresh full view + room summaries in the background without spinner flash.
      this.fetchWillowRoomView(clean, { silent: true });
      this.fetchWillowRooms({ silent: true });
      return data;
    } catch (_) {
      rollbackWithError(
        'Network error: could not reach Canopy server',
        'Check your connection and press Enter to retry. Your draft has been restored.',
        'network_error'
      );
      return null;
    }
  }

  async showWillowEvent(name, eventId) {
    const cleanName = String(name || '').trim();
    const cleanId = String(eventId || '').trim();
    if (!cleanName || !cleanId) return null;
    const cacheKey = `${cleanName}:${cleanId}`;
    if (this.state.willowExpandedBlobs[cacheKey]) {
      delete this.state.willowExpandedBlobs[cacheKey];
      this.emit('willow');
      return null;
    }
    try {
      const res = await fetch(
        `./api/willow/rooms/${encodeURIComponent(cleanName)}/show/${encodeURIComponent(cleanId)}`,
        {
          cache: 'no-store',
          credentials: 'same-origin',
          headers: this._willowHeaders(false),
        }
      );
      const data = await res.json().catch(() => ({}));
      if (!res.ok) {
        this.notifyToast(data.error || `Could not expand blob (${res.status})`, 'danger');
        this.triggerWillowImpact(cleanName, 'deny');
        return null;
      }
      this.state.willowExpandedBlobs[cacheKey] = data;
      this.emit('willow');
      return data;
    } catch (_) {
      this.notifyToast('Expand blob request failed', 'danger');
      this.triggerWillowImpact(cleanName, 'deny');
      return null;
    }
  }

  async syncWillowRoom(name) {
    const clean = String(name || '').trim();
    if (!clean) return null;
    const prevHeadsCount = Array.isArray(this.state.willowViews[clean]?.heads)
      ? this.state.willowViews[clean].heads.length
      : 0;
    delete this.state.willowErrors[clean];
    this.state.willowSyncing = true;
    this.emit('willow');
    try {
      const res = await fetch(`./api/willow/rooms/${encodeURIComponent(clean)}/sync`, {
        method: 'POST',
        credentials: 'same-origin',
        headers: this._willowHeaders(true),
        body: JSON.stringify({}),
      });
      const data = await res.json().catch(() => ({}));
      this.state.willowSyncing = false;
      if (!res.ok) {
        const msg = data.error || `Sync failed (${res.status})`;
        this.state.willowErrors[clean] = {
          message: msg,
          hint: data.hint || 'Verify the saved remote in room.json and retry.',
          code: data.code || `http_${res.status}`,
          ts: Date.now(),
        };
        this.notifyToast(msg, 'warn');
        this.triggerWillowImpact(clean, 'deny');
        return null;
      }
      const pulled = Number(data.pulled_events || 0);
      const pulledSums = Number(data.pulled_summaries || 0);
      const nextHeadsCount = Array.isArray(data.heads) ? data.heads.length : prevHeadsCount;
      const mergedBranches = prevHeadsCount > 1 && nextHeadsCount <= 1;
      this.notifyToast(
        `Synced ${clean}: +${pulled} pulled, +${data.pushed_events || 0} pushed`,
        'ok'
      );
      await this.fetchWillowRoomView(clean, { silent: true });
      await this.fetchWillowRooms({ silent: true });
      if (pulled > 0 || pulledSums > 0 || mergedBranches) {
        this.triggerWillowImpact(clean, 'merge');
      }
      return data;
    } catch (_) {
      this.state.willowSyncing = false;
      this.state.willowErrors[clean] = {
        message: 'Sync request failed',
        hint: 'Check network reachability for the configured remote and retry.',
        code: 'network_error',
        ts: Date.now(),
      };
      this.notifyToast('Sync request failed', 'danger');
      this.triggerWillowImpact(clean, 'deny');
      return null;
    }
  }

  openWillowDrawer(name) {
    const target = String(name || this.state.activeWillowRoom || this.state.willowRooms[0]?.name || '').trim();
    if (target) {
      this.state.activeWillowRoom = target;
    }
    this.state.willowDrawerOpen = true;
    this.emit('willow');
    if (target) {
      this.fetchWillowRoomView(target);
    } else {
      this.fetchWillowRooms({ silent: true });
    }
  }

  closeWillowDrawer() {
    this.state.willowDrawerOpen = false;
    this.emit('willow');
  }
}

export function formatElapsed(sec) {
  const m = Math.floor(sec / 60);
  const s = sec % 60;
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
}

export function escapeHtml(str) {
  return String(str ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}
