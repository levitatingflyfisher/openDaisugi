(() => {
  'use strict';

  // =========================================================================
  // 1. CONSTANTS, PROJECTION & PALETTES
  // =========================================================================
  const TILE_W = 64;
  const TILE_H = 32;
  const HALF_W = TILE_W / 2;
  const HALF_H = TILE_H / 2;
  const ELEV_PX = 14;
  const MIN_ZOOM = 0.30;
  const MAX_ZOOM = 2.40;
  const MAX_SEND_BYTES = 7168;
  const LIVE_AGY_THREAD_ID = '';
  const BRIDGE_STORAGE_KEY = 'canopy_v5_bridge_url';
  const PARCELS_STORAGE_KEY = 'canopy_v5_preview_parcels';
  const SKIN_STORAGE_KEY = 'canopy_v7_skin_id';
  const LOOP_STORAGE_KEY = 'canopy_v7_voice_loop';
  const HARNESS_STORAGE_KEY = 'canopy_v85_harness';
  const WARDEN_STORAGE_KEY = 'canopy_v85_warden';
  const BG_THEME_STORAGE_KEY = 'canopy_bg_theme';
  const APP_MODE_STORAGE_KEY = 'canopy_app_mode';

  const DEFAULT_QUARTER_COLORS = [
    { day: '#137f84', night: '#2ee8c5' },
    { day: '#2b8a58', night: '#56e39f' },
    { day: '#b47b26', night: '#f5be58' },
    { day: '#4c5fa8', night: '#8aa8ff' },
    { day: '#64748b', night: '#94a3b8' },
    { day: '#b45334', night: '#e2825e' }
  ];

  const HARNESS_CATALOG = [
    
    { id: 'omp', label: 'oh-my-pi', cls: 'h-omp', store: '~/.omp/agent/agent.db' },
    { id: 'pi', label: 'pi', cls: 'h-pi', store: '~/.pi/agent/sessions/' },
    { id: 'claude', label: 'Claude Code', cls: 'h-claude', store: '~/.claude/projects/' },
    { id: 'codex', label: 'Codex', cls: 'h-codex', store: '~/.codex/' },
    { id: 'opencode', label: 'OpenCode', cls: 'h-opencode', store: '~/.local/share/opencode/' },
    { id: 'tmux', label: 'tmux', cls: 'h-tmux', store: 'tmux list-panes' },
    { id: 'coppice', label: 'Coppice', cls: 'h-coppice', store: 'coppice pane list' }
  ];
  const LAST_WORLD_STORAGE_KEY = 'canopy_pristine_v5_last_world';
  const LAST_STACK_STORAGE_KEY = 'canopy_pristine_v5_last_stack';

  const PALETTES = {
    day: {
      skyTop: [208, 228, 224],
      skyBot: [232, 238, 224],
      grassA: [152, 184, 120],
      grassB: [138, 173, 108],
      grassHi: [168, 197, 132],
      cliffL: [195, 179, 148],
      cliffR: [162, 146, 118],
      plazaTop: [240, 231, 211],
      plazaEdgeL: [215, 202, 178],
      plazaEdgeR: [189, 175, 150],
      roadTop: [228, 218, 198],
      roadLine: [204, 190, 166],
      waterDeep: [44, 142, 154],
      waterBright: [80, 186, 194],
      waterBank: [222, 211, 188],
      treeLight: [96, 136, 76],
      treeDark: [62, 96, 52],
      cypress: [52, 86, 56],
      cypressHi: [76, 114, 72],
      trunk: [110, 82, 58],
      parcelStroke: 'rgba(181, 129, 52, 0.65)',
      parcelFill: 'rgba(248, 238, 208, 0.24)',
      aqueductCore: '#d99a3c',
      aqueductGlow: 'rgba(235, 182, 82, 0.45)',
      shadowAlpha: 0.22,
      lanternGlow: 0.08,
      labelBg: 'rgba(252, 249, 242, 0.92)',
      labelText: '#1d2621',
      labelBorder: 'rgba(114, 98, 74, 0.28)'
    },
    golden: {
      skyTop: [224, 186, 142],
      skyBot: [242, 218, 176],
      grassA: [166, 164, 102],
      grassB: [148, 149, 90],
      grassHi: [185, 177, 112],
      cliffL: [206, 169, 125],
      cliffR: [164, 126, 88],
      plazaTop: [244, 219, 182],
      plazaEdgeL: [216, 184, 143],
      plazaEdgeR: [182, 148, 108],
      roadTop: [232, 204, 166],
      roadLine: [198, 166, 128],
      waterDeep: [42, 118, 132],
      waterBright: [112, 172, 168],
      waterBank: [222, 191, 152],
      treeLight: [116, 128, 66],
      treeDark: [72, 84, 44],
      cypress: [56, 76, 48],
      cypressHi: [88, 106, 62],
      trunk: [104, 70, 44],
      parcelStroke: 'rgba(202, 126, 44, 0.72)',
      parcelFill: 'rgba(255, 228, 174, 0.22)',
      aqueductCore: '#f0a642',
      aqueductGlow: 'rgba(255, 184, 77, 0.56)',
      shadowAlpha: 0.28,
      lanternGlow: 0.42,
      labelBg: 'rgba(253, 244, 228, 0.93)',
      labelText: '#2a2016',
      labelBorder: 'rgba(145, 96, 44, 0.32)'
    },
    night: {
      skyTop: [15, 25, 38],
      skyBot: [24, 40, 58],
      grassA: [32, 54, 58],
      grassB: [26, 45, 50],
      grassHi: [40, 64, 66],
      cliffL: [52, 66, 82],
      cliffR: [36, 47, 60],
      plazaTop: [68, 82, 98],
      plazaEdgeL: [54, 67, 82],
      plazaEdgeR: [40, 50, 64],
      roadTop: [56, 70, 86],
      roadLine: [74, 92, 112],
      waterDeep: [18, 86, 104],
      waterBright: [48, 182, 198],
      waterBank: [78, 94, 112],
      treeLight: [34, 64, 58],
      treeDark: [20, 40, 42],
      cypress: [22, 46, 48],
      cypressHi: [36, 68, 66],
      trunk: [46, 38, 36],
      parcelStroke: 'rgba(92, 224, 198, 0.62)',
      parcelFill: 'rgba(54, 196, 182, 0.14)',
      aqueductCore: '#4ae6ce',
      aqueductGlow: 'rgba(74, 230, 206, 0.68)',
      shadowAlpha: 0.40,
      lanternGlow: 1.0,
      labelBg: 'rgba(18, 28, 40, 0.92)',
      labelText: '#eef2f0',
      labelBorder: 'rgba(130, 182, 210, 0.32)'
    }
  };

  function lerp(a, b, t) { return a + (b - a) * t; }
  function clamp(v, lo, hi) { return Math.max(lo, Math.min(hi, v)); }
  function rgbStr(arr, a = 1) {
    return a >= 1
      ? `rgb(${arr[0] | 0},${arr[1] | 0},${arr[2] | 0})`
      : `rgba(${arr[0] | 0},${arr[1] | 0},${arr[2] | 0},${a.toFixed(3)})`;
  }
  function lerpRGB(c1, c2, t) {
    return [lerp(c1[0], c2[0], t), lerp(c1[1], c2[1], t), lerp(c1[2], c2[2], t)];
  }

  function hash2D(x, y) {
    let n = Math.imul(x, 374761393) + Math.imul(y, 668265263);
    n = (n ^ (n >>> 13)) * 1274126177;
    return ((n ^ (n >>> 16)) >>> 0) / 4294967296;
  }

  function hashString(s) {
    let h = 2166136261 >>> 0;
    const str = String(s || '');
    for (let i = 0; i < str.length; i++) {
      h ^= str.charCodeAt(i);
      h = Math.imul(h, 16777619);
    }
    return h >>> 0;
  }

  function smoothNoise(x, y) {
    const ix = Math.floor(x);
    const iy = Math.floor(y);
    const fx = x - ix;
    const fy = y - iy;
    const ux = fx * fx * (3 - 2 * fx);
    const uy = fy * fy * (3 - 2 * fy);
    const a = hash2D(ix, iy);
    const b = hash2D(ix + 1, iy);
    const c = hash2D(ix, iy + 1);
    const d = hash2D(ix + 1, iy + 1);
    return lerp(lerp(a, b, ux), lerp(c, d, ux), uy);
  }

  function fbm(x, y) {
    return smoothNoise(x * 0.11, y * 0.11) * 0.65 + smoothNoise(x * 0.27 + 19.3, y * 0.27 - 7.1) * 0.35;
  }

  function isoToWorld(gx, gy, elev = 0) {
    return {
      x: (gx - gy) * HALF_W,
      y: (gx + gy) * HALF_H - elev * ELEV_PX
    };
  }

  function worldToIso(wx, wy) {
    const gx = (wx / HALF_W + wy / HALF_H) * 0.5;
    const gy = (wy / HALF_H - wx / HALF_W) * 0.5;
    return { gx, gy };
  }

  function escHtml(s) {
    return String(s == null ? '' : s)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function formatInlineMarkdown(rawLine) {
    let text = escHtml(rawLine);
    const codeTokens = [];
    const linkTokens = [];

    text = text.replace(/`([^`\n]+)`/g, (_m, code) => {
      const idx = codeTokens.length;
      codeTokens.push(`<code class="md-inline-code">${code}</code>`);
      return `\u0000MDCD${idx}\u0000`;
    });

    const applyEmphasis = (s) => s
      .replace(/\*\*([^*\n]+?)\*\*/g, '<strong>$1</strong>')
      .replace(/(^|[^*])\*([^*\n]+?)\*(?!\*)/g, '$1<em>$2</em>');

    text = text.replace(/\[([^\]]+)\]\((https?:\/\/(?:(?!&lt;|&gt;|&quot;|&#39;)[^\s)])+)\)/g, (_m, label, url) => {
      const idx = linkTokens.length;
      linkTokens.push(`<a class="md-link" href="${url}" target="_blank" rel="noopener noreferrer">${applyEmphasis(label)}</a>`);
      return `\u0000MDLK${idx}\u0000`;
    });

    text = text.replace(/(^|[\s(])(https?:\/\/(?:(?!&lt;|&gt;|&quot;|&#39;)[^\s)])+)/g, (_m, lead, rawUrl) => {
      let url = rawUrl;
      let tail = '';
      while (/[.,;:!?]$/.test(url)) {
        tail = url.slice(-1) + tail;
        url = url.slice(0, -1);
      }
      if (!url) return lead + rawUrl;
      const idx = linkTokens.length;
      linkTokens.push(`<a class="md-link" href="${url}" target="_blank" rel="noopener noreferrer">${url}</a>`);
      return `${lead}\u0000MDLK${idx}\u0000${tail}`;
    });

    text = applyEmphasis(text);
    text = text.replace(/\u0000MDLK(\d+)\u0000/g, (_m, i) => linkTokens[Number(i)] || '');
    text = text.replace(/\u0000MDCD(\d+)\u0000/g, (_m, i) => codeTokens[Number(i)] || '');
    return text;
  }

  function renderSafeMarkdown(rawText) {
    const src = String(rawText == null ? '' : rawText).replace(/\r\n?/g, '\n');
    if (!src.trim()) return '';
    const lines = src.split('\n');
    const out = [];
    let i = 0;

    const isBlockBoundary = (ln) => (
      !ln.trim() ||
      /^```/.test(ln) ||
      /^#{1,3}\s+/.test(ln) ||
      /^>\s?/.test(ln) ||
      /^\s*[-*]\s+/.test(ln) ||
      /^\s*\d+\.\s+/.test(ln) ||
      /^(\-{3,}|\*{3,})\s*$/.test(ln)
    );

    while (i < lines.length) {
      const line = lines[i];

      const fenceMatch = line.match(/^```([A-Za-z0-9_.+-]{0,24})\s*$/);
      if (fenceMatch) {
        const lang = fenceMatch[1] || 'code';
        i++;
        const codeLines = [];
        while (i < lines.length && !/^```\s*$/.test(lines[i])) {
          codeLines.push(lines[i]);
          i++;
        }
        if (i < lines.length && /^```\s*$/.test(lines[i])) i++;
        out.push(
          `<pre class="md-codeblock"><div class="md-code-head"><span class="md-code-lang">${escHtml(lang)}</span><button type="button" class="md-copy-code">Copy</button></div><code>${escHtml(codeLines.join('\n'))}</code></pre>`
        );
        continue;
      }

      if (!line.trim()) {
        i++;
        continue;
      }

      const headMatch = line.match(/^(#{1,3})\s+(.+)$/);
      if (headMatch) {
        const lvl = headMatch[1].length;
        out.push(`<h${lvl}>${formatInlineMarkdown(headMatch[2].trim())}</h${lvl}>`);
        i++;
        continue;
      }

      if (/^(\-{3,}|\*{3,})\s*$/.test(line)) {
        out.push('<hr class="md-hr">');
        i++;
        continue;
      }

      if (/^>\s?/.test(line)) {
        const qLines = [];
        while (i < lines.length && /^>\s?/.test(lines[i])) {
          qLines.push(formatInlineMarkdown(lines[i].replace(/^>\s?/, '')));
          i++;
        }
        out.push(`<blockquote>${qLines.join('<br>')}</blockquote>`);
        continue;
      }

      if (/^\s*[-*]\s+/.test(line)) {
        const items = [];
        while (i < lines.length && /^\s*[-*]\s+/.test(lines[i])) {
          items.push(`<li>${formatInlineMarkdown(lines[i].replace(/^\s*[-*]\s+/, ''))}</li>`);
          i++;
        }
        out.push(`<ul>${items.join('')}</ul>`);
        continue;
      }

      if (/^\s*\d+\.\s+/.test(line)) {
        const items = [];
        while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
          items.push(`<li>${formatInlineMarkdown(lines[i].replace(/^\s*\d+\.\s+/, ''))}</li>`);
          i++;
        }
        out.push(`<ol>${items.join('')}</ol>`);
        continue;
      }

      const paraLines = [];
      while (i < lines.length && !isBlockBoundary(lines[i])) {
        paraLines.push(formatInlineMarkdown(lines[i]));
        i++;
      }
      if (paraLines.length) {
        out.push(`<p>${paraLines.join('<br>')}</p>`);
      } else {
        i++;
      }
    }

    return out.join('');
  }

  function makeRequestId(slugBase) {
    const slug = String(slugBase || 'city').replace(/[^A-Za-z0-9._-]/g, '-');
    const ts = new Date().toISOString().replace(/[-:]/g, '').replace(/\.\d+Z$/, 'Z');
    const rand = Math.random().toString(16).slice(2, 8);
    return `canopy-${slug}-${ts}-${rand}`;
  }

  // =========================================================================
  // 2. APPLICATION STATE
  // =========================================================================
  const state = {
    manifest: null,
    snapshotMeta: null,
    worldSource: 'static', // 'daemon' | 'snapshot' | 'manifest'
    spritesMeta: {},
    spritesImg: {},
    spritesTinted: { golden: {}, night: {} },
    spritesLoaded: 0,
    spritesTotal: 14,

    // Swappable Visual Skin Pack Registry (v7.0)
    skinRegistry: null,
    activeSkinId: 'kyoto-garden',
    activeSkin: null,
    skinCache: new Map(), // skinId -> { manifest, spritesMeta, spritesImg, spritesTinted, terrainMeta, terrainImg, terrainTinted, spriteMap, spritePool }
    skinModalOpen: false,

    // Multi-Lens View Switcher (v8.5: 'city' | 'colony' | 'kanban' | 'memory' | 'terminal')
    activeLens: 'city',
    // Background Theme ('treescape' | 'city-grid') & Primary Workspace Mode ('map' | 'console')
    bgTheme: 'treescape',
    appMode: 'map',
    console: {
      tab: 'stream',
      filter: '',
      selectedAgentId: null,
      pandoDepth: 1,
      pandoSearch: '',
      pandoSelectedKey: null
    },
    willow: {
      room: 'canopy-floor',
      humans: [
        { id: 'operator', name: 'Operator (You)', role: 'supervisor', status: 'online' }
      ],
      bots: [],
      lease: {
        active: false,
        holder: '',
        holder_type: 'human',
        epoch: 1,
        acquired_at: null,
        ttl_sec: 180
      }
    },
    perf: {
      framesRendered: 0,
      groundBakes: 0,
      rafActive: false,
      idleMode: false,
      lastFrameMs: 0,
      lastInteractionTs: performance.now()
    },
    colonyData: null,
    kanbanData: null,
    statelessLeads: null,
    activeStatelessLead: null,
    colonyFilter: '',
    kanbanFilter: '',

    // Auto-Detected Interactive Pando Memory Tree Explorer (v8.5)
    pando: {
      installed: false,
      mode: 'none', // 'live' | 'static' | 'none'
      status: null,
      demoData: null,
      branches: [],
      activeBranch: 'main',
      viewMode: 'frontier', // 'frontier' | 'full'
      treeData: null,
      nodeCache: new Map(), // "branch::level:index" -> { node, children, ancestors, leaf }
      expandedKeys: new Set(), // "level:index"
      loadingKeys: new Set(),
      selectedKind: null, // 'node' | 'leaf' | null
      selectedNode: null,
      selectedChildren: [],
      selectedAncestors: [],
      selectedLeaf: null,
      selectedL0: null,
      cameFromKey: null,
      searchQuery: '',
      searchResults: null,
      searching: false,
      loadingTree: false,
      error: null
    },

    // Harness-Agnostic Stateless Runtime & Toggleable Warden Policy (v8.5)
    runtime: {
      loaded: false,
      source: 'offline', // 'live' | 'offline'
      defaultHarness: 'auto',
      defaultWarden: false,
      harness: 'auto',
      wardenEnforce: false,
      harnesses: []
    },

    // Game-HUD Factorio Alt-Mode Technical Telemetry (v7.0)
    altMode: false,

    // Bottom-Center Context-Aware Omnibar + Continuous Walkie-Talkie Voice (v7.0)
    omni: {
      targetMode: 'auto', // 'auto' | 'steward' | 'repo' | 'session'
      pinnedEntry: null,
      targetPopoverOpen: false,
      threadOpen: false,
      messages: [],
      activeJobs: new Map(),
      voiceStatus: {
        stt_local: false,
        stt_engine: 'browser-webspeech',
        partial_streaming: false,
        tts_local: false,
        tts_engine: 'browser-speech-synthesis',
        tts_url: 'http://127.0.0.1:8880',
        browser_fallback: true
      },
      micState: 'idle', // 'idle' | 'ptt' | 'locked'
      loopMode: false,
      speaking: false,
      ttsVoice: 'af_heart',
      ttsSpeed: 1.0,
      ttsActiveMsgId: null,
      ttsActiveSentenceIdx: -1,
      ttsTotalSentences: 0,
      ttsActiveSentenceText: '',
      lastReplyText: '',
      lastReplyMsgId: null,
      interimTranscript: '',
      spaceHeld: false,
      spaceHoldTimer: null,
      activeJobId: null,
      gestureHudOpen: false
    },

    // AAA Isometric Terrain Atlas
    terrainMeta: {},
    terrainImg: {},
    terrainLoadedAt: {},
    terrainTinted: { golden: {}, night: {} },
    terrainLoaded: 0,
    terrainTotal: 9,
    spritesLoadedAt: {},

    // 3D Japandi-Roman-SciFi Painted Tree Sprites (assets/trees/)
    treeSpritesImg: {},
    treeSpritesTinted: { golden: {}, night: {} },
    treeSpritesLoadedAt: {},
    treeSpritesLoaded: 0,
    autumnLeaves: [],

    // AAA Japandi-Roman Ground & Biome Sprites (assets/biome/)
    biomeSpritesImg: {},
    biomeSpritesTinted: { golden: {}, night: {} },
    biomeSpritesLoaded: 0,
    biomeStats: { flagstones: 0, moss: 0, grass: 0, flowers: 0, rocks: 0, benches: 0 },

    // City Views: 'filesystem' (Projects default) vs 'leads' (Workshop Leads)
    viewMode: 'filesystem',
    userPickedViewMode: false,
    allEntries: [],
    leadEntries: [],
    fsAqueducts: [],
    leadAqueducts: [],

    entries: [],
    entryById: new Map(),
    entryByJd: new Map(),
    entryByName: new Map(),
    entryByGrid: new Map(),
    allEntryById: new Map(),
    parcelOccupied: new Set(),
    plazaTiles: new Map(),
    namedParcels: new Map(),
    customParcels: [],
    quarters: [],
    quarterById: new Map(),
    aqueducts: [],

    // Camera
    camX: 0,
    camY: 120,
    zoom: 0.56,
    targetCamX: 0,
    targetCamY: 120,
    targetZoom: 0.56,
    cameraAnimating: false,

    // Viewport
    vw: window.innerWidth,
    vh: window.innerHeight,
    dpr: Math.min(window.devicePixelRatio || 1, 2),

    // Interaction
    activeQuarter: 'ALL',
    hoveredEntry: null,
    hoveredParcel: null,
    selectedEntry: null,
    selectedParcel: null,
    activeTab: 'overview', // 'overview' | 'sessions' | 'memory'
    sessionHarnessFilter: 'ALL',
    focusedSessionId: null,
    focusedHarness: null,
    focusedRepoId: null,
    sessionsCache: new Map(), // repoId -> { loading, sessions, error }
    snapshotSessions: [],
    pandoZoomResult: null,
    showParcels: false,
    timeMode: 'day',
    timeFrom: 'day',
    timeBlend: 1.0,

    // In-Browser Coppice Terminal Shadow Overlay
    terminal: {
      open: false,
      filter: '',
      selectedId: null,
      pandoOutput: '',
      stewardReceipt: '',
      stewardMsg: '',
      lastSyncedAt: ''
    },

    // Entities
    couriers: [],
    pandoOrbs: [],
    skiffs: [],
    fireflies: [],

    // Daemon & Stack Wiring (L0-L4)
    bridge: {
      status: 'probing', // 'live' | 'offline' | 'probing'
      baseUrl: null,
      customUrl: '',
      health: null,
      stack: null,
      stewardState: null,
      lastProbed: null,
      modalOpen: false,
      expandedLayer: null,
      setupPreviews: {}
    },

    // PWA Install Prompt
    deferredInstallPrompt: null,
    swRegistered: false,

    // Search
    searchIndex: -1,
    searchMatches: []
  };

  const canvas = document.getElementById('canopy-canvas');
  const ctx = canvas.getContext('2d', { alpha: false });

  // =========================================================================
  // 3. PWA SERVICE WORKER, OFFLINE STATUS & BRIDGE CONFIG
  // =========================================================================
  function registerServiceWorker() {
    if (!('serviceWorker' in navigator)) return;
    if (location.protocol !== 'http:' && location.protocol !== 'https:') return;
    navigator.serviceWorker.register('./sw.js', { scope: './' })
      .then(() => { state.swRegistered = true; })
      .catch(() => {});
  }

  function updateOnlineClass() {
    document.body.classList.toggle('net-offline', !navigator.onLine && state.bridge.status !== 'live');
    renderStackPill();
  }

  window.addEventListener('online', () => {
    updateOnlineClass();
    showToast('Back online - rechecking Canopy daemon');
    probeDaemon(false);
  });

  window.addEventListener('offline', () => {
    state.bridge.status = 'offline';
    updateOnlineClass();
    showToast('Offline mode active (cached sprites and map ready)');
  });

  window.addEventListener('beforeinstallprompt', (ev) => {
    ev.preventDefault();
    state.deferredInstallPrompt = ev;
    if (state.bridge.modalOpen) renderWiringModal();
  });

  function loadBridgeConfig() {
    try {
      state.bridge.customUrl = (localStorage.getItem(BRIDGE_STORAGE_KEY) || '').trim();
    } catch (_) {
      state.bridge.customUrl = '';
    }
  }

  function saveBridgeConfig(url) {
    const cleaned = String(url || '').trim().replace(/\/+$/, '');
    state.bridge.customUrl = cleaned;
    try {
      if (cleaned) localStorage.setItem(BRIDGE_STORAGE_KEY, cleaned);
      else localStorage.removeItem(BRIDGE_STORAGE_KEY);
    } catch (_) {}
  }

  function getBridgeCandidates(includeFallbackPort = false) {
    const out = [];
    if (state.bridge.customUrl) {
      out.push(state.bridge.customUrl);
    }
    const isStaticPreviewPort = location.port === '8090';
    if ((location.protocol === 'http:' || location.protocol === 'https:') && !isStaticPreviewPort) {
      out.push('');
      return [...new Set(out)];
    }
    if (includeFallbackPort) {
      out.push('http://127.0.0.1:8096');
    }
    return [...new Set(out)];
  }

  async function fetchWithTimeout(url, opts = {}, ms = 2500) {
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), ms);
    try {
      const fetcher = (window.canopyAuth && typeof window.canopyAuth.fetch === 'function')
        ? window.canopyAuth.fetch
        : fetch;
      const res = await fetcher(url, { ...opts, signal: ctrl.signal });
      clearTimeout(timer);
      return res;
    } catch (err) {
      clearTimeout(timer);
      throw err;
    }
  }

  // =========================================================================
  // 4. UNIVERSAL L0-L4 WORLD NORMALIZATION & DATA LOADING
  // =========================================================================
  function loadCustomParcels() {
    try {
      const raw = localStorage.getItem(PARCELS_STORAGE_KEY);
      if (raw) {
        const arr = JSON.parse(raw);
        if (Array.isArray(arr)) state.customParcels = arr;
      }
    } catch (_) {}
  }

  function saveCustomParcels() {
    try {
      localStorage.setItem(PARCELS_STORAGE_KEY, JSON.stringify(state.customParcels));
    } catch (_) {}
  }

  function buildDefaultStack(isLive) {
    return {
      mode: isLive ? 'live-daemon' : 'static-preview',
      root: (state.manifest && state.manifest.root) || '~/code',
      levels: [
        {
          id: 'L0',
          code: 'L0',
          name: 'Folder & Git Scanner',
          status: 'active',
          detail: 'Zero-config filesystem and git scanner. Works on any plain directory with zero extra tools.',
          commands: [
            'python3 isometric-canopy/canopy_daemon.py --root ~/work --port 8096',
            'python3 isometric-canopy/coppice_shadow.py --root ~/work --list'
          ]
        },
        {
          id: 'L1',
          code: 'L1',
          name: 'Agent Harnesses (7 Supported)',
          status: isLive ? 'available_unwired' : 'optional',
          detail: 'Read-only auto-discovery across pi, omp, claude, codex, opencode, and tmux panes.',
          harnesses: HARNESS_CATALOG.map(h => ({ id: h.id, label: h.label, status: 'optional', sessions: 0 })),
          commands: [
            'python3 isometric-canopy/coppice_shadow.py --stack',
            'python3 isometric-canopy/coppice_shadow.py --sessions openDaisugi'
          ]
        },
        {
          id: 'L2',
          code: 'L2',
          name: 'Warden Runtime Assurance',
          status: 'not_installed',
          detail: 'Optional Z3-backed pre-execution policy verification via daisugi warden.',
          commands: [
            'daisugi warden status',
            'daisugi warden init --dry-run'
          ]
        },
        {
          id: 'L3',
          code: 'L3',
          name: 'Pando R2 Memory Fabric',
          status: 'not_installed',
          detail: 'Optional O(log N) hierarchical memory tree with verbatim drill-down via daisugi pando zoom.',
          commands: [
            'daisugi pando pending',
            'daisugi pando zoom --key openDaisugi --depth 2'
          ]
        },
        {
          id: 'L4',
          code: 'L4',
          name: 'Pure Steward Stateless Dispatch',
          status: 'not_installed',
          detail: 'Optional idempotent event queue (1 fresh stateless call per event, < 7 KiB payload cap).',
          commands: [
            'daisugi steward inbox --json',
            'daisugi steward send --from canopy --source owner --request-id req-demo-01 "Status check"'
          ]
        },
        {
          id: 'COPPICE',
          code: 'SHADOW',
          name: 'Coppice Terminal Shadow',
          status: 'available_unwired',
          detail: 'Lossless bi-directional GUI <-> Terminal TUI focus sync via atomic focus.json.',
          commands: [
            'python3 isometric-canopy/coppice_shadow.py --root ~/work',
            'python3 isometric-canopy/coppice_shadow.py --sync-from-gui'
          ]
        }
      ]
    };
  }

  function normalizeLayerItem(v, fallbackKey = '') {
    const rawId = String(v.id || fallbackKey || 'L0');
    const levelCode = String(v.level || v.code || rawId).toUpperCase();
    const cmds = [];
    if (Array.isArray(v.setup_commands)) cmds.push(...v.setup_commands);
    else if (Array.isArray(v.commands)) cmds.push(...v.commands);
    else if (v.setup_command) cmds.push(v.setup_command);
    if (v.verify_command && !cmds.includes(v.verify_command)) cmds.push(v.verify_command);

    const detail = [v.summary, v.why_it_helps || v.detail || v.description || v.why]
      .filter(Boolean)
      .join(' ');

    let harnesses = null;
    if (Array.isArray(v.harnesses)) {
      harnesses = v.harnesses.map(h => ({
        id: h.harness || h.id || h.name || 'agent',
        label: h.name || h.label || h.harness || h.id,
        status: h.status || (h.wired ? 'active' : (h.installed ? 'available_unwired' : 'not_installed')),
        sessions: Number(h.session_count ?? h.sessions ?? 0)
      }));
    }

    return {
      id: rawId,
      module_id: rawId,
      level: levelCode,
      code: levelCode,
      name: v.name || v.title || rawId,
      status: v.status || (v.wired || v.active ? 'active' : (v.installed ? 'available_unwired' : 'not_installed')),
      detail: detail.trim(),
      harnesses,
      commands: cmds
    };
  }

  function normalizeStackPayload(raw) {
    if (!raw || typeof raw !== 'object') return buildDefaultStack(state.bridge.status === 'live');
    const rootObj = raw.stack_wiring || raw.stack || raw;
    if (Array.isArray(rootObj.layers) && rootObj.layers.length) {
      return { ...rootObj, levels: rootObj.layers.map(l => normalizeLayerItem(l)) };
    }
    if (Array.isArray(rootObj.levels) && rootObj.levels.length) {
      return { ...rootObj, levels: rootObj.levels.map(l => normalizeLayerItem(l)) };
    }
    if (rootObj.layers && typeof rootObj.layers === 'object') {
      const levels = Object.entries(rootObj.layers)
        .filter(([, v]) => v && typeof v === 'object')
        .map(([k, v]) => normalizeLayerItem(v, k));
      if (levels.length) return { ...rootObj, levels };
    }
    const fallback = buildDefaultStack(state.bridge.status === 'live');
    const harnessesMap = rootObj.harnesses || raw.harnesses || null;
    if (harnessesMap && typeof harnessesMap === 'object') {
      const l1 = fallback.levels.find(l => l.id === 'L1');
      if (l1) {
        let anyActive = false;
        let anyInstalled = false;
        const arr = Array.isArray(harnessesMap)
          ? harnessesMap
          : Object.entries(harnessesMap).map(([hid, hv]) => ({ id: hid, ...(typeof hv === 'object' ? hv : { status: String(hv) }) }));
        l1.harnesses = arr.map(h => {
          const st = h.status || (h.active || h.wired ? 'active' : (h.installed || h.available ? 'available_unwired' : 'not_installed'));
          if (st === 'active' || (h.session_count || h.sessions || 0) > 0) anyActive = true;
          if (st === 'available_unwired' || h.installed) anyInstalled = true;
          return {
            id: h.harness || h.id || h.name,
            label: h.label || h.name || h.harness || h.id,
            status: st,
            sessions: Number(h.session_count ?? h.sessions ?? 0)
          };
        });
        l1.status = anyActive ? 'active' : (anyInstalled ? 'available_unwired' : 'not_installed');
      }
    }
    return fallback;
  }

  function getLayerState(layerId) {
    const stack = state.bridge.stack || buildDefaultStack(state.bridge.status === 'live');
    const levels = stack.levels || [];
    const target = String(layerId || '').toUpperCase();
    return levels.find(l => {
      const idU = String(l.id || '').toUpperCase();
      const lvlU = String(l.level || l.code || '').toUpperCase();
      return lvlU === target || idU === target || idU.startsWith(target + '_');
    }) || null;
  }

  function isLayerActive(layerId) {
    const l = getLayerState(layerId);
    if (!l) return false;
    const st = String(l.status || '').toLowerCase();
    return st === 'active' || st === 'wired' || st === 'live' || st === 'ready';
  }

  function normalizeStatusKind(rawStatus) {
    const st = String(rawStatus || 'not_installed').toLowerCase();
    if (st === 'active' || st === 'wired' || st === 'live' || st === 'ready') return 'active';
    if (st === 'available_unwired' || st === 'available' || st === 'installed' || st === 'unwired') return 'available';
    return 'optional';
  }

  function statusLabelText(rawStatus) {
    const kind = normalizeStatusKind(rawStatus);
    if (kind === 'active') return 'Active';
    if (kind === 'available') return 'Installed · Click to Wire';
    return 'Optional · Not Installed';
  }

  function normalizeWorld(rawPayload) {
    const raw = (rawPayload && rawPayload.world && typeof rawPayload.world === 'object')
      ? rawPayload.world
      : (rawPayload || {});

    const rawEntries = raw.entries || raw.projects || raw.nodes || [];
    const rawQuarters = raw.quarters || [];

    // Build normalized quarters list (works for JD quarters OR arbitrary plain folder quarters)
    const isJdWorld = raw.worldMode === 'johnny_decimal_manifest'
      || raw.worldMode === 'johnny_decimal_folder'
      || rawEntries.some(e => /^\d{2}\.\d{2}/.test(String(e.jdId || e.jd_id || '')));
    const qMap = new Map();
    const quarters = [];
    rawQuarters.forEach((q, idx) => {
      const palette = DEFAULT_QUARTER_COLORS[idx % DEFAULT_QUARTER_COLORS.length];
      const qid = q.id || q.quarterId || `Q${idx + 1}`;
      const shortLabel = isJdWorld
        ? (q.jdBand || q.shortLabel || q.short_label || q.code || q.name || qid)
        : (q.shortLabel || q.short_label || q.name || q.code || qid);
      const qObj = {
        id: qid,
        jdBand: isJdWorld ? (q.jdBand || '') : '',
        shortLabel: shortLabel.length > 14 ? shortLabel.slice(0, 13) + '.' : shortLabel,
        name: q.name || qid,
        banner: q.banner || (isJdWorld && q.jdBand ? `${q.jdBand} ${q.name}` : String(q.name || qid).toUpperCase()),
        dayColor: q.dayColor || q.color || palette.day,
        nightColor: q.nightColor || palette.night,
        center: q.center || null,
        summary: q.summary || ''
      };
      qMap.set(qid, qObj);
      quarters.push(qObj);
    });

    // Ensure every entry has a valid quarter and unique injective parcel coordinate
    const usedCoords = new Set();
    const spriteKeys = Object.keys(state.spritesMeta);
    const spritePool = spriteKeys.length ? spriteKeys : ['b01','b02','b03','b04','b05','b06','b07','b08','b09','b10','b11','b12','b13','b14'];

    function normalizeSingleEntry(e, idx, coordSet, forceDistinct) {
      const qid = e.quarterId || e.quarter_id || e.quarter || (quarters[0] ? quarters[0].id : 'Q_MAIN');
      if (!qMap.has(qid)) {
        const pal = DEFAULT_QUARTER_COLORS[quarters.length % DEFAULT_QUARTER_COLORS.length];
        const autoQ = {
          id: qid,
          jdBand: '',
          shortLabel: String(qid).replace(/^Q\d+_/, '').slice(0, 12),
          name: String(qid).replace(/^Q\d+_/, ''),
          banner: String(qid).replace(/^Q\d+_/, '').toUpperCase(),
          dayColor: pal.day,
          nightColor: pal.night,
          center: null,
          summary: ''
        };
        qMap.set(qid, autoQ);
        quarters.push(autoQ);
      }

      let gx = Number.isFinite(e.gx) ? e.gx : (Number.isFinite(e.x) ? e.x : null);
      let gy = Number.isFinite(e.gy) ? e.gy : (Number.isFinite(e.y) ? e.y : null);
      if (gx === null || gy === null || (forceDistinct && coordSet.has(`${gx},${gy}`))) {
        const alloc = allocateFreeCoord(idx);
        gx = alloc.gx;
        gy = alloc.gy;
      }
      coordSet.add(`${gx},${gy}`);

      const id = String(e.id || e.repo_id || e.jdId || e.slug || e.name || `proj-${idx}`);
      const jdId = e.jdId || e.jd_id || '';
      const hasJd = /^\d{2}\.\d{2}/.test(String(jdId));
      const rawGit = e.git && typeof e.git === 'object' ? e.git : null;
      const isGitRepo = rawGit
        ? !!(rawGit.isGitRepo ?? rawGit.is_git_repo ?? rawGit.branch)
        : !!(e.is_git_repo || e.git_branch);
      const dirtyCount = rawGit
        ? Number(rawGit.dirtyCount ?? rawGit.dirty_count ?? 0)
        : Number(e.dirty_count ?? 0);
      const isDirty = rawGit
        ? Boolean(rawGit.isDirty ?? rawGit.is_dirty ?? (dirtyCount > 0))
        : Boolean(e.is_dirty ?? (dirtyCount > 0));

      const git = {
        isGitRepo,
        branch: (rawGit && (rawGit.branch || rawGit.head)) || e.git_branch || 'main',
        isDirty,
        dirtyCount,
        dirtyRepoCount: rawGit ? Number(rawGit.dirtyRepoCount ?? (isDirty ? 1 : 0)) : (isDirty ? 1 : 0),
        totalGitRepos: rawGit ? Number(rawGit.totalGitRepos ?? (isGitRepo ? 1 : 0)) : (isGitRepo ? 1 : 0),
        commit: (rawGit && (rawGit.commit || rawGit.last_commit || rawGit.sha)) || e.last_commit || '',
        commitDate: (rawGit && (rawGit.commitDate || rawGit.commit_date)) || e.commit_date || '',
        commitSubject: (rawGit && (rawGit.commitSubject || rawGit.commit_subject || rawGit.message)) || e.commit_subject || ''
      };

      const spId = (e.spriteId && state.spritesMeta[e.spriteId])
        ? e.spriteId
        : spritePool[hashString(e.name || id) % spritePool.length];
      const spMeta = state.spritesMeta[spId] || { label: 'Canopy Pavilion', relativePath: `assets/sprites/${spId}.png` };

      return {
        id,
        repo_id: String(e.repo_id || id),
        jdId: hasJd ? String(jdId) : '',
        badgeCode: hasJd ? String(jdId) : (e.badge || e.language || (git.isGitRepo ? 'GIT' : 'DIR')),
        hasJd,
        boxJdRef: e.boxJdRef || null,
        name: e.name || id,
        primaryRepoName: e.primaryRepoName || e.name || id,
        path: e.path || e.repo_path || '',
        quarterId: qid,
        para: e.para || (hasJd ? 'area' : ''),
        kind: e.kind || (git.isGitRepo ? 'git-repo' : 'folder'),
        isLeadEstate: Boolean(e.isLeadEstate),
        childRepos: Array.isArray(e.childRepos) ? e.childRepos : [],
        childRepoCount: Number(e.childRepoCount ?? (Array.isArray(e.childRepos) ? e.childRepos.length : 0)),
        aliases: Array.isArray(e.aliases) ? e.aliases : [],
        language: e.language || '',
        lead: e.lead || '',
        summary: e.summary || e.description || '',
        liveUrl: e.liveUrl || e.live_url || null,
        previewUrl: e.previewUrl || e.preview_url || null,
        git,
        gx,
        gy,
        spriteId: spId,
        spriteFile: e.spriteFile || spMeta.relativePath || `assets/sprites/${spId}.png`,
        spriteName: e.spriteName || spMeta.label || spId,
        isHero: Boolean(e.isHero || e.is_hero || e.isLeadEstate || idx === 0),
        scale: Number(e.scale) || (idx === 0 ? 1.08 : 0.96),
        elevation: Number.isFinite(e.elevation) ? e.elevation : (gx >= 2 && gy <= -2 ? 1 : 0),
        pandoKey: e.pandoKey || e.pando_key || e.primaryRepoName || e.name || id,
        sessionCount: Number(e.sessionCount ?? e.session_count ?? (Array.isArray(e.sessions) ? e.sessions.length : 0)),
        inlineSessions: Array.isArray(e.sessions) ? e.sessions : []
      };
    }

    function allocateFreeCoord(idx) {
      // Deterministic spiral on pitch=3 off central canals
      let ring = 1;
      let count = 0;
      while (ring < 40) {
        for (let dx = -ring; dx <= ring; dx++) {
          for (let dy = -ring; dy <= ring; dy++) {
            if (Math.abs(dx) !== ring && Math.abs(dy) !== ring) continue;
            const gx = dx * 3;
            const gy = dy * 3;
            if (gx === 0 || gy === 0) continue;
            const k = `${gx},${gy}`;
            if (!usedCoords.has(k)) {
              if (count >= 0) return { gx, gy };
              count++;
            }
          }
        }
        ring++;
      }
      return { gx: (idx + 2) * 3, gy: 3 };
    }

    const entries = rawEntries.map((e, idx) => normalizeSingleEntry(e, idx, usedCoords, true));

    // Normalize Workshop Leads (provided by world.py v6.0, or synthesized cleanly if static fallback)
    const leadCoords = new Set();
    let workshopLeads = [];
    if (Array.isArray(raw.workshopLeads) && raw.workshopLeads.length) {
      workshopLeads = raw.workshopLeads.map((l, idx) => normalizeSingleEntry(l, idx, leadCoords, true));
    } else if (entries.length <= 16) {
      workshopLeads = entries.map(e => ({ ...e, isLeadEstate: false }));
    } else {
      // Fallback grouping if legacy manifest lacks workshopLeads
      const byQ = new Map();
      for (const e of entries) {
        if (!byQ.has(e.quarterId)) byQ.set(e.quarterId, []);
        byQ.get(e.quarterId).push(e);
      }
      const fallbackCoords = [
        [6, -6], [12, -6], [-6, 6], [-12, 6], [-6, -6], [-12, -6],
        [6, 6], [12, 6], [6, 12], [-6, 12], [6, -12], [12, -12]
      ];
      let li = 0;
      for (const [qid, list] of byQ.entries()) {
        const primary = list[0];
        const [lgx, lgy] = fallbackCoords[li % fallbackCoords.length];
        workshopLeads.push({
          ...primary,
          id: `lead-${qid.toLowerCase()}`,
          name: `${(qMap.get(qid) || {}).name || qid} (${list.length})`,
          gx: lgx,
          gy: lgy,
          isLeadEstate: true,
          isHero: true,
          scale: 1.08,
          childRepos: list.map(c => ({ id: c.id, name: c.name, path: c.path, isGitRepo: c.git.isGitRepo, isDirty: c.git.isDirty, dirtyCount: c.git.dirtyCount, branch: c.git.branch })),
          childRepoCount: list.length
        });
        li++;
      }
    }

    // Compute centers for any quarters missing center coordinates
    for (const q of quarters) {
      if (!q.center) {
        const members = entries.filter(e => e.quarterId === q.id);
        if (members.length) {
          q.center = {
            gx: members.reduce((acc, m) => acc + m.gx, 0) / members.length,
            gy: members.reduce((acc, m) => acc + m.gy, 0) / members.length
          };
        } else {
          q.center = { gx: 0, gy: 0 };
        }
      }
    }

    const defaultViewMode = raw.defaultViewMode || 'filesystem';

    return {
      root: raw.root || raw.rootDir || raw.workspace_root || (raw.boxRoots && raw.boxRoots.code) || '~/code',
      title: raw.title || 'Canopy Pristine v6.0 AAA',
      defaultViewMode,
      quarters,
      entries,
      workshopLeads,
      developableParcels: raw.developableParcels || raw.developable_parcels || [],
      aqueductLinks: raw.aqueductLinks || raw.aqueduct_links || [],
      leadAqueductLinks: raw.leadAqueductLinks || []
    };
  }

  function renderQuarterBar() {
    const bar = document.getElementById('quarter-bar');
    const html = [
      `<button class="q-btn ${state.activeQuarter === 'ALL' ? 'active' : ''}" data-quarter="ALL" title="Fit entire workspace (Key 0)">All</button>`
    ];
    state.quarters.forEach((q, idx) => {
      const active = state.activeQuarter === q.id ? 'active' : '';
      const hk = idx < 5 ? `<span class="q-hotkey">${idx + 1}</span>` : '';
      html.push(
        `<button class="q-btn ${active}" data-quarter="${escHtml(q.id)}" title="${escHtml(q.name)}${idx < 5 ? ' (Key ' + (idx + 1) + ')' : ''}">` +
        `<span class="q-dot"></span>${escHtml(q.shortLabel)}${hk}</button>`
      );
    });
    bar.innerHTML = html.join('');
    bar.querySelectorAll('.q-btn').forEach(btn => {
      btn.addEventListener('click', () => {
        if (state.activeLens !== 'city') setActiveLens('city');
        fitCameraTo(btn.dataset.quarter, false);
      });
    });
  }

  function resolveAqueductPairs(rawLinks, lookupList) {
    const byId = new Map();
    const byJd = new Map();
    const byName = new Map();
    for (const e of lookupList) {
      byId.set(e.id, e);
      if (e.jdId) byJd.set(e.jdId, e);
      byName.set(String(e.name).toLowerCase(), e);
      if (e.primaryRepoName) byName.set(String(e.primaryRepoName).toLowerCase(), e);
    }
    const out = [];
    for (const lnk of (rawLinks || [])) {
      const a = byId.get(lnk.from) || byJd.get(lnk.from) || byName.get(String(lnk.from).toLowerCase());
      const b = byId.get(lnk.to) || byJd.get(lnk.to) || byName.get(String(lnk.to).toLowerCase());
      if (a && b && a.id !== b.id) out.push({ from: a, to: b, label: lnk.label || '' });
    }
    return out;
  }

  function applyActiveView() {
    const isLeads = state.viewMode === 'leads' && state.leadEntries.length > 0;
    state.entries = isLeads ? state.leadEntries : state.allEntries;
    state.aqueducts = isLeads ? state.leadAqueducts : state.fsAqueducts;

    state.entryById.clear();
    state.entryByJd.clear();
    state.entryByName.clear();
    state.entryByGrid.clear();
    state.parcelOccupied.clear();
    state.plazaTiles.clear();

    for (const e of state.entries) {
      state.entryById.set(e.id, e);
      if (e.jdId) state.entryByJd.set(e.jdId, e);
      state.entryByName.set(String(e.name).toLowerCase(), e);
      if (e.primaryRepoName) state.entryByName.set(String(e.primaryRepoName).toLowerCase(), e);
      state.entryByGrid.set(`${e.gx},${e.gy}`, e);
      state.parcelOccupied.add(`${e.gx},${e.gy}`);
      markPlazaTiles(e);
    }

    for (const cp of state.customParcels) {
      if (!state.entryByGrid.has(`${cp.gx},${cp.gy}`)) {
        state.entryById.set(cp.id, cp);
        state.entryByGrid.set(`${cp.gx},${cp.gy}`, cp);
        state.parcelOccupied.add(`${cp.gx},${cp.gy}`);
        markPlazaTiles(cp);
      }
    }

    // Recompute quarter centers for active view so quarter banners sit cleanly over active buildings
    for (const q of state.quarters) {
      const members = state.entries.filter(e => e.quarterId === q.id);
      if (members.length) {
        q.center = {
          gx: members.reduce((acc, m) => acc + m.gx, 0) / members.length,
          gy: members.reduce((acc, m) => acc + m.gy, 0) / members.length
        };
      }
    }

    document.querySelectorAll('#view-mode-toggle .seg-btn, #colony-view-toggle .seg-btn, #kanban-view-toggle .seg-btn').forEach(btn => {
      btn.classList.toggle('active', btn.dataset.view === state.viewMode);
    });

    updateStatsHUD();
    spawnLivingEntities();
    if (state.activeLens === 'colony') refreshColonyLens(false);
    if (state.activeLens === 'kanban') refreshKanbanLens(false);
  }

  function setViewMode(mode, silent = false) {
    const next = (mode === 'filesystem') ? 'filesystem' : 'leads';
    state.userPickedViewMode = true;
    if (next === state.viewMode) return;
    state.viewMode = next;
    applyActiveView();
    fitCameraTo('ALL', false);
    if (!silent) {
      showToast(next === 'leads'
        ? `Workshop Leads view (${state.entries.length} spacious landmarks)`
        : `Full Filesystem view (${state.entries.length} repositories & folders)`);
    }
    if (state.terminal.open) renderTerminalOverlay();
  }

  function ingestWorld(rawWorld) {
    const norm = normalizeWorld(rawWorld);
    state.manifest = norm;
    state.quarters = norm.quarters;
    state.allEntries = norm.entries;
    state.leadEntries = norm.workshopLeads;

    state.allEntryById.clear();
    for (const e of state.allEntries) state.allEntryById.set(e.id, e);
    for (const l of state.leadEntries) state.allEntryById.set(l.id, l);

    state.namedParcels.clear();
    state.quarterById.clear();
    for (const q of state.quarters) state.quarterById.set(q.id, q);
    for (const p of (norm.developableParcels || [])) {
      state.namedParcels.set(`${p.gx},${p.gy}`, p);
    }

    state.fsAqueducts = resolveAqueductPairs(norm.aqueductLinks, state.allEntries);
    state.leadAqueducts = resolveAqueductPairs(norm.leadAqueductLinks, state.leadEntries);

    if (!state.userPickedViewMode) {
      state.viewMode = norm.defaultViewMode || 'filesystem';
    }

    applyActiveView();
    renderQuarterBar();
  }

  function markPlazaTiles(entry) {
    const q = state.quarterById.get(entry.quarterId);
    const elev = entry.elevation || 0;
    for (let dx = -1; dx <= 1; dx++) {
      for (let dy = -1; dy <= 1; dy++) {
        const key = `${entry.gx + dx},${entry.gy + dy}`;
        state.plazaTiles.set(key, {
          dayColor: q ? q.dayColor : '#137f84',
          nightColor: q ? q.nightColor : '#2ee8c5',
          elev,
          isCenter: dx === 0 && dy === 0,
          isHero: !!entry.isHero,
          quarterId: entry.quarterId
        });
      }
    }
  }

  function updateStatsHUD() {
    const total = state.allEntries.length + state.customParcels.length;
    let repos = 0;
    let dirty = 0;
    for (const e of state.allEntries) {
      if (e.git && e.git.isGitRepo) {
        repos++;
        if (e.git.isDirty) dirty++;
      }
    }
    document.getElementById('stat-projects').textContent = state.viewMode === 'leads' && state.leadEntries.length !== state.allEntries.length
      ? `${state.leadEntries.length} Leads / ${total}`
      : String(total);
    document.getElementById('stat-repos').textContent = String(repos);
    document.getElementById('stat-dirty').textContent = String(dirty);

    const activeIds = [];
    const stack = state.bridge.stack;
    if (stack && Array.isArray(stack.levels)) {
      for (const l of stack.levels) {
        if (normalizeStatusKind(l.status) === 'active') activeIds.push(l.code || l.id);
      }
    }
    const summaryEl = document.getElementById('stat-layer-summary');
    summaryEl.textContent = activeIds.length ? activeIds.join('+') : 'L0 Folder';
  }

  function updateWalkXrLink() {
    const el = document.getElementById('walk-xr-btn');
    if (!el) return;
    const qs = new URLSearchParams();
    let apiTarget = '';
    if (state.bridge.customUrl) {
      apiTarget = state.bridge.customUrl;
    } else if (state.bridge.status === 'live') {
      apiTarget = state.bridge.baseUrl || location.origin;
    }
    if (apiTarget) qs.set('api', apiTarget);
    if (state.activeSkinId && state.activeSkinId !== 'mediterranean-martian') {
      qs.set('skin', state.activeSkinId);
    }
    const qStr = qs.toString();
    el.href = qStr ? `./walk-xr.html?${qStr}` : './walk-xr.html';
  }

  // =========================================================================
  // 4.5 SWAPPABLE VISUAL SKIN PACK ENGINE (v7.0: 60FPS LIVE SWAP)
  // =========================================================================
  function resolveSkinSpriteId(baseSpriteId, fallbackKey = '') {
    const skin = state.activeSkin;
    if (skin && skin.assets) {
      const smap = skin.assets.spriteMap || {};
      if (baseSpriteId && smap[baseSpriteId] && state.spritesMeta[smap[baseSpriteId]]) {
        return smap[baseSpriteId];
      }
      if (baseSpriteId && state.spritesMeta[baseSpriteId]) {
        return baseSpriteId;
      }
      const pool = Array.isArray(skin.assets.spritePool) && skin.assets.spritePool.length
        ? skin.assets.spritePool
        : Object.keys(state.spritesMeta);
      if (pool.length) {
        return pool[hashString(fallbackKey || baseSpriteId || 'canopy') % pool.length];
      }
      if (skin.assets.defaultSprite && state.spritesMeta[skin.assets.defaultSprite]) {
        return skin.assets.defaultSprite;
      }
    }
    if (baseSpriteId && state.spritesMeta[baseSpriteId]) return baseSpriteId;
    const keys = Object.keys(state.spritesMeta);
    return keys[0] || 'b01';
  }

  const WEBP_SUPPORTED = (() => {
    try {
      const c = document.createElement('canvas');
      if (c && typeof c.toDataURL === 'function') {
        return c.toDataURL('image/webp').startsWith('data:image/webp');
      }
    } catch (_) {}
    return true;
  })();

  function preferredAssetPath(item, fallbackPath = '') {
    if (!item) return fallbackPath;
    if (typeof item === 'string') {
      if (WEBP_SUPPORTED && item.endsWith('.png') && (item.includes('/sprites/') || item.includes('/terrain/'))) {
        return item.slice(0, -4) + '.webp';
      }
      return item;
    }
    const pngPath = item.relativePath || fallbackPath || '';
    if (WEBP_SUPPORTED) {
      if (item.webpRelativePath) return item.webpRelativePath;
      if (pngPath.endsWith('.png') && (pngPath.includes('/sprites/') || pngPath.includes('/terrain/'))) {
        return pngPath.slice(0, -4) + '.webp';
      }
    }
    return pngPath;
  }

  function resolveEntrySpriteInfo(entry) {
    const resolvedId = resolveSkinSpriteId(entry.spriteId, entry.name || entry.id);
    const meta = state.spritesMeta[resolvedId] || Object.values(state.spritesMeta)[0] || {
      id: resolvedId,
      label: entry.spriteName || 'Canopy Pavilion',
      relativePath: entry.spriteFile || `assets/sprites/${resolvedId}.png`,
      width: 512,
      height: 512,
      bottomTipX: 256,
      bottomTipY: 480
    };
    const relFallback = meta.relativePath || `assets/sprites/${resolvedId}.png`;
    return {
      id: resolvedId,
      meta,
      img: getSpriteCanvas(resolvedId),
      relativePath: preferredAssetPath(meta, relFallback),
      pngRelativePath: relFallback,
      label: meta.label || entry.spriteName || resolvedId
    };
  }

  function applySkinUiTheme(skinManifest, timeMode) {
    const rootStyle = document.documentElement.style;
    const uiTheme = skinManifest && skinManifest.uiTheme;
    const allVars = [
      '--bg', '--panel-bg', '--panel-solid', '--panel-alt', '--ink', '--mute',
      '--rule', '--brass', '--brass-soft', '--terra', '--teal', '--emerald',
      '--amber', '--indigo', '--slate'
    ];
    for (const v of allVars) rootStyle.removeProperty(v);
    if (!uiTheme) return;
    const baseVars = uiTheme.day || {};
    const modeVars = uiTheme[timeMode] || {};
    const merged = { ...baseVars, ...modeVars };
    for (const [k, val] of Object.entries(merged)) {
      if (typeof val === 'string') rootStyle.setProperty(k, val);
    }
  }

  function applySkinQuarterColors(skinManifest) {
    const qCols = (skinManifest && Array.isArray(skinManifest.quarterColors) && skinManifest.quarterColors.length)
      ? skinManifest.quarterColors
      : DEFAULT_QUARTER_COLORS;
    state.quarters.forEach((q, idx) => {
      const c = qCols[idx % qCols.length];
      q.dayColor = c.day;
      q.nightColor = c.night;
    });
    if (state.entries.length) {
      state.plazaTiles.clear();
      for (const e of state.entries) markPlazaTiles(e);
      for (const cp of state.customParcels) markPlazaTiles(cp);
      renderQuarterBar();
    }
  }

  function updateSkinHudPill() {
    const lbl = document.getElementById('skin-pill-label');
    const sw = document.getElementById('skin-swatch-mini');
    const regSkin = (state.skinRegistry && Array.isArray(state.skinRegistry.skins))
      ? state.skinRegistry.skins.find(s => s.id === state.activeSkinId)
      : null;
    const shortLabel = (state.activeSkin && state.activeSkin.shortLabel)
      || (regSkin && regSkin.shortLabel)
      || (state.activeSkinId === 'kyoto-garden' ? 'Kyoto Garden' : 'Villa');
    if (lbl) lbl.textContent = shortLabel;
    if (sw && regSkin && Array.isArray(regSkin.previewSwatch)) {
      const cols = regSkin.previewSwatch.slice(0, 3);
      sw.innerHTML = cols.map(c => `<i></i>`).join('');
    }
  }

  function loadImageWithWebpFallback(item, onReady) {
    const pngRel = item.relativePath || '';
    const primaryRel = preferredAssetPath(item, pngRel);
    const img = new Image();
    img.decoding = 'async';
    let triedFallback = (primaryRel === pngRel);
    img.onload = () => onReady(img);
    img.onerror = () => {
      if (!triedFallback && pngRel) {
        triedFallback = true;
        img.src = './' + pngRel;
        return;
      }
      onReady(null);
    };
    img.src = './' + primaryRel;
  }

  async function loadSkinPack(skinId) {
    if (state.skinCache.has(skinId)) {
      return state.skinCache.get(skinId);
    }
    const regSkin = (state.skinRegistry && Array.isArray(state.skinRegistry.skins))
      ? state.skinRegistry.skins.find(s => s.id === skinId)
      : null;
    const manifestPath = (regSkin && regSkin.manifest) || `skins/${skinId}/skin.json`;
    const mRes = await fetchWithTimeout('./' + manifestPath, { cache: 'default' }, 5000);
    if (!mRes.ok) throw new Error(`Skin manifest HTTP ${mRes.status} (${manifestPath})`);
    const manifest = await mRes.json();

    const spManifestPath = (manifest.assets && manifest.assets.spritesManifest) || 'assets/sprites/sprites.json';
    const trManifestPath = (manifest.assets && manifest.assets.terrainManifest) || 'assets/terrain/terrain.json';
    const [spRes, trRes] = await Promise.all([
      fetchWithTimeout('./' + spManifestPath, { cache: 'default' }, 5000),
      fetchWithTimeout('./' + trManifestPath, { cache: 'default' }, 5000).catch(() => null)
    ]);
    if (!spRes.ok) throw new Error(`Skin sprites JSON HTTP ${spRes.status}`);
    const spJson = await spRes.json();
    const trJson = (trRes && trRes.ok) ? await trRes.json() : { byId: {}, tiles: [] };

    const pack = {
      id: skinId,
      manifest,
      spritesMeta: spJson.byId || {},
      spritesImg: {},
      spritesLoadedAt: {},
      spritesTinted: { golden: {}, night: {} },
      spritesLoaded: 0,
      spritesTotal: (spJson.sprites || []).length,
      terrainMeta: trJson.byId || {},
      terrainImg: {},
      terrainLoadedAt: {},
      terrainTinted: { golden: {}, night: {} },
      terrainLoaded: 0,
      terrainTotal: (trJson.tiles || []).length,
      imagesReadyPromise: null
    };

    const spList = spJson.sprites || [];
    const trList = trJson.tiles || [];

    // Progressive non-blocking image decode: return pack immediately so terrain + footprints paint
    // on the first frame, then fade each WebP building sprite & terrain tile in as it decodes.
    // Golden/night tinted canvases are baked lazily on first use in getSpriteCanvas / getTerrainCanvas.
    pack.imagesReadyPromise = Promise.all([
      Promise.all(trList.map(tile => new Promise(resolve => {
        loadImageWithWebpFallback(tile, (img) => {
          if (img) {
            pack.terrainImg[tile.id] = img;
            pack.terrainLoadedAt[tile.id] = performance.now();
            pack.terrainLoaded++;
            if (state.activeSkinId === skinId) {
              state.terrainLoaded = pack.terrainLoaded;
              if (typeof invalidateGroundCache === 'function') invalidateGroundCache();
              if (typeof markCanvasDirty === 'function') markCanvasDirty('terrain');
            }
          }
          resolve();
        });
      }))),
      Promise.all(spList.map(sp => new Promise(resolve => {
        loadImageWithWebpFallback(sp, (img) => {
          if (img) {
            pack.spritesImg[sp.id] = img;
            pack.spritesLoadedAt[sp.id] = performance.now();
            pack.spritesLoaded++;
            if (state.activeSkinId === skinId) {
              state.spritesLoaded = pack.spritesLoaded;
              if (typeof markCanvasDirty === 'function') markCanvasDirty('sprite');
            }
          }
          resolve();
        });
      })))
    ]);

    state.skinCache.set(skinId, pack);
    return pack;
  }

  async function switchSkin(skinId, silent = false) {
    const cleanId = String(skinId || '').trim().toLowerCase();
    let targetId = cleanId;
    if (cleanId === 'kyoto' || cleanId === 'zen' || cleanId === 'kyoto-garden' || cleanId === 'japan') {
      targetId = 'kyoto-garden';
    } else if (cleanId === 'villa' || cleanId === 'med' || cleanId === 'martian' || cleanId === 'mediterranean' || cleanId === 'mediterranean-martian' || cleanId === 'default') {
      targetId = 'mediterranean-martian';
    }
    if (!targetId) targetId = 'mediterranean-martian';

    try {
      const pack = await loadSkinPack(targetId);
      state.activeSkinId = pack.id;
      state.activeSkin = pack.manifest;
      state.spritesMeta = pack.spritesMeta;
      state.spritesImg = pack.spritesImg;
      state.spritesLoadedAt = pack.spritesLoadedAt;
      state.spritesTinted = pack.spritesTinted;
      state.spritesLoaded = pack.spritesLoaded;
      state.spritesTotal = pack.spritesTotal;
      state.terrainMeta = pack.terrainMeta;
      state.terrainImg = pack.terrainImg;
      state.terrainLoadedAt = pack.terrainLoadedAt;
      state.terrainTinted = pack.terrainTinted;
      state.terrainLoaded = pack.terrainLoaded;
      state.terrainTotal = pack.terrainTotal;

      // Update live lighting palettes from skin manifest
      if (pack.manifest && pack.manifest.lighting) {
        for (const mode of ['day', 'golden', 'night']) {
          if (pack.manifest.lighting[mode]) {
            PALETTES[mode] = { ...PALETTES[mode], ...pack.manifest.lighting[mode] };
          }
        }
      }

      applySkinUiTheme(pack.manifest, state.timeMode);
      applySkinQuarterColors(pack.manifest);
      updateSkinHudPill();
      updateWalkXrLink();
      try { localStorage.setItem(SKIN_STORAGE_KEY, pack.id); } catch (_) {}

      if (state.selectedEntry) renderInspectorContent();
      if (state.selectedParcel) openParcelInspector(state.selectedParcel);
      if (state.skinModalOpen) renderSkinModal();
      if (!silent) {
        showToast(`Switched live to ${pack.manifest.name || pack.id} skin`);
      }
      return true;
    } catch (err) {
      if (!silent) showToast(`Skin load failed: ${err.message}`);
      return false;
    }
  }

  function openSkinModal() {
    state.skinModalOpen = true;
    document.getElementById('skin-modal-backdrop').classList.add('open');
    renderSkinModal();
  }

  function closeSkinModal() {
    state.skinModalOpen = false;
    document.getElementById('skin-modal-backdrop').classList.remove('open');
  }

  function renderSkinModal() {
    const body = document.getElementById('skin-modal-body');
    const reg = state.skinRegistry || { skins: [], starterPacks: [], authoringGuide: null };
    const installed = Array.isArray(reg.skins) ? reg.skins : [];
    const starters = Array.isArray(reg.starterPacks) ? reg.starterPacks : [];
    const guide = reg.authoringGuide || {
      title: 'Add Custom Skin Pack (skins/<id>/skin.json)',
      summary: 'Drop a folder at web/skins/<skin-id>/ with skin.json, terrain tiles, and building sprites, then register it in web/skins/registry.json.',
      directoryLayout: [
        'web/skins/<skin-id>/skin.json',
        'web/skins/<skin-id>/terrain/{meadow_a,meadow_b,plaza,water,meadow_terrace,parcel_survey,grove_trees,grove_small,grove_cypress}.png',
        'web/skins/<skin-id>/sprites/{s01..s06}.png'
      ],
      registrationSteps: [
        '1. Render 6 seamless terrain plates + 6 isometric buildings on #00FF00 chroma green.',
        '2. Slice 256x128 diamonds and zero-halo <=512px RGBA sprites.',
        '3. Create skins/<id>/skin.json mapping b01..b14 plus Day/Golden/Night palettes.',
        '4. Append your entry to skins/registry.json and swap live with zero reload.'
      ]
    };

    const recipeSnippet = JSON.stringify({
      id: 'my-custom-skin',
      name: 'My Custom Canopy Skin',
      shortLabel: 'Custom',
      status: 'installed',
      manifest: 'skins/my-custom-skin/skin.json',
      previewSwatch: ['#567e4a', '#dcd6c8', '#358d84', '#b8442a']
    }, null, 2);

    body.innerHTML = `
      <div class="skin-cards-grid">
        ${installed.map(sk => {
          const isAct = sk.id === state.activeSkinId;
          const swatches = Array.isArray(sk.previewSwatch) ? sk.previewSwatch : ['#88aa68', '#e8dcc4', '#3ba4af', '#b58134'];
          return `
            <div class="skin-card ${isAct ? 'active' : ''}">
              <div class="layer-head">
                <div>
                  <div class="layer-code">${isAct ? 'ACTIVE SKIN' : 'INSTALLED PACK'}</div>
                  <div class="layer-name">${escHtml(sk.name)}</div>
                </div>
                <span class="meta-chip ${isAct ? 'clean' : 'neutral'}">${sk.terrainCount || 9} terrain · ${sk.spriteCount || 6} landmarks</span>
              </div>
              <div class="skin-swatch-bar">
                ${swatches.map(c => `<div></div>`).join('')}
              </div>
              <p class="summary-copy">${escHtml(sk.tagline || '')}</p>
              <div>
                <button class="${isAct ? 'btn-secondary' : 'btn-primary'}" data-pick-skin="${escHtml(sk.id)}">
                  ${isAct ? 'Currently Active' : 'Switch Live (60fps)'}
                </button>
              </div>
            </div>
          `;
        }).join('')}
      </div>

      ${starters.length ? `
        <div class="info-box">
          <div class="info-row">
            <span class="info-label">Community Starter Templates (Drop-In Ready)</span>
            <span class="meta-chip neutral">${starters.length} Blueprints</span>
          </div>
          <div class="skin-starter-grid">
            ${starters.map(st => `
              <div class="skin-starter-card">
                <div class="info-row">
                  <strong>${escHtml(st.name)}</strong>
                  <span class="skin-swatch-mini">${(st.previewSwatch || []).slice(0, 3).map(c => `<i></i>`).join('')}</span>
                </div>
                <p class="summary-copy">${escHtml(st.tagline || '')}</p>
                <div class="session-meta">Drop-in: <code>${escHtml(st.dropInPath || '')}</code></div>
              </div>
            `).join('')}
          </div>
        </div>
      ` : ''}

      <div class="handoff-card">
        <div class="steward-card-head">
          <span class="steward-card-title">${escHtml(guide.title || 'Add Custom Skin Pack (skins/<id>/skin.json)')}</span>
          <button class="mini-btn" id="copy-skin-recipe-btn">Copy Registry Snippet</button>
        </div>
        <p class="summary-copy">${escHtml(guide.summary || '')}</p>
        <div class="cmd-box">${escHtml((guide.directoryLayout || []).join('\n'))}</div>
        <div class="summary-copy">
          ${(guide.registrationSteps || []).map(s => `<div>${escHtml(s)}</div>`).join('')}
        </div>
      </div>
    `;

    body.querySelectorAll('[data-pick-skin]').forEach(btn => {
      btn.onclick = async () => {
        const sid = btn.dataset.pickSkin;
        btn.disabled = true;
        btn.textContent = 'Swapping...';
        await switchSkin(sid, false);
        if (state.skinModalOpen) renderSkinModal();
      };
    });

    const copyRecBtn = body.querySelector('#copy-skin-recipe-btn');
    if (copyRecBtn) {
      copyRecBtn.onclick = () => copyText(recipeSnippet, 'Custom skin registry snippet copied');
    }
  }

  function bakeTintedVariant(img, mode, isTerrain) {
    const w = img.naturalWidth || img.width;
    const h = img.naturalHeight || img.height;
    if (!w || !h) return img;
    const c = document.createElement('canvas');
    c.width = w;
    c.height = h;
    const cctx = c.getContext('2d');
    if (!cctx) return img;

    cctx.save();
    if (mode === 'golden') {
      cctx.filter = isTerrain
        ? 'sepia(0.18) saturate(1.16) brightness(1.01) contrast(1.03)'
        : 'sepia(0.15) saturate(1.14) brightness(1.01)';
    } else if (mode === 'night') {
      cctx.filter = isTerrain
        ? 'brightness(0.46) contrast(1.14) saturate(0.74)'
        : 'brightness(0.68) contrast(1.10) saturate(0.88)';
    }
    cctx.drawImage(img, 0, 0, w, h);
    cctx.restore();

    // Subtle directional atmospheric color wash strictly within opaque sprite pixels
    cctx.save();
    cctx.globalCompositeOperation = 'source-atop';
    if (mode === 'golden') {
      cctx.fillStyle = isTerrain ? 'rgba(255, 178, 72, 0.14)' : 'rgba(255, 186, 86, 0.10)';
    } else if (mode === 'night') {
      cctx.fillStyle = isTerrain ? 'rgba(22, 50, 92, 0.42)' : 'rgba(26, 54, 96, 0.24)';
    }
    cctx.fillRect(0, 0, w, h);
    cctx.restore();
    return c;
  }

  function loadAllSprites(list) {
    return Promise.all(list.map(sp => new Promise(resolve => {
      const img = new Image();
      img.decoding = 'async';
      img.onload = () => {
        state.spritesImg[sp.id] = img;
        state.spritesTinted.golden[sp.id] = bakeTintedVariant(img, 'golden', false);
        state.spritesTinted.night[sp.id] = bakeTintedVariant(img, 'night', false);
        state.spritesLoaded++;
        resolve();
      };
      img.onerror = () => resolve();
      img.src = './' + sp.relativePath;
    })));
  }

  function loadAllTerrain(list) {
    return Promise.all(list.map(tile => new Promise(resolve => {
      const img = new Image();
      img.decoding = 'async';
      img.onload = () => {
        state.terrainImg[tile.id] = img;
        state.terrainTinted.golden[tile.id] = bakeTintedVariant(img, 'golden', true);
        state.terrainTinted.night[tile.id] = bakeTintedVariant(img, 'night', true);
        state.terrainLoaded++;
        resolve();
      };
      img.onerror = () => resolve();
      img.src = './' + tile.relativePath;
    })));
  }

  const TREE_SPRITE_FILES = [
    { id: 'tree_red_maple', path: './assets/trees/tree_red_maple.webp', fallback: './assets/trees/tree_red_maple.png' },
    { id: 'tree_stone_pine', path: './assets/trees/tree_stone_pine.webp', fallback: './assets/trees/tree_stone_pine.png' },
    { id: 'tree_courtyard_oak', path: './assets/trees/tree_courtyard_oak.webp', fallback: './assets/trees/tree_courtyard_oak.png' },
    { id: 'tree_weeping_willow', path: './assets/trees/tree_weeping_willow.webp', fallback: './assets/trees/tree_weeping_willow.png' },
    { id: 'tree_autumn_maple_gold', path: './assets/trees/tree_autumn_maple_gold.webp', fallback: './assets/trees/tree_autumn_maple_gold.png' }
  ];

  function loadTreeSprites() {
    for (const item of TREE_SPRITE_FILES) {
      if (state.treeSpritesImg[item.id]) continue;
      const img = new Image();
      img.decoding = 'async';
      img.onload = () => {
        state.treeSpritesImg[item.id] = img;
        state.treeSpritesLoadedAt[item.id] = performance.now();
        state.treeSpritesLoaded++;
        if (typeof markCanvasDirty === 'function') markCanvasDirty('trees');
      };
      img.onerror = () => {
        if (item.fallback && !img.dataset.triedFallback) {
          img.dataset.triedFallback = '1';
          img.src = item.fallback;
        }
      };
      img.src = item.path;
    }
  }

  const BIOME_SPRITE_FILES = [
    { id: 'rock_mossy_outcrop', path: './assets/biome/rock_mossy_outcrop.webp', fallback: './assets/biome/rock_mossy_outcrop.png', baseW: 88, anchorX: 0.498, anchorY: 0.842, isTerrain: false },
    { id: 'rock_garden_stones', path: './assets/biome/rock_garden_stones.webp', fallback: './assets/biome/rock_garden_stones.png', baseW: 62, anchorX: 0.500, anchorY: 0.851, isTerrain: false },
    { id: 'path_flagstone_a', path: './assets/biome/path_flagstone_a.webp', fallback: './assets/biome/path_flagstone_a.png', baseW: 58, anchorX: 0.500, anchorY: 0.609, isTerrain: true },
    { id: 'path_flagstone_b', path: './assets/biome/path_flagstone_b.webp', fallback: './assets/biome/path_flagstone_b.png', baseW: 54, anchorX: 0.500, anchorY: 0.541, isTerrain: true },
    { id: 'meadow_grass_tuft', path: './assets/biome/meadow_grass_tuft.webp', fallback: './assets/biome/meadow_grass_tuft.png', baseW: 44, anchorX: 0.498, anchorY: 0.754, isTerrain: true },
    { id: 'moss_cushion_patch', path: './assets/biome/moss_cushion_patch.webp', fallback: './assets/biome/moss_cushion_patch.png', baseW: 42, anchorX: 0.500, anchorY: 0.796, isTerrain: true },
    { id: 'wildflowers_lavender', path: './assets/biome/wildflowers_lavender.webp', fallback: './assets/biome/wildflowers_lavender.png', baseW: 48, anchorX: 0.498, anchorY: 0.755, isTerrain: true },
    { id: 'wildflowers_warm', path: './assets/biome/wildflowers_warm.webp', fallback: './assets/biome/wildflowers_warm.png', baseW: 46, anchorX: 0.498, anchorY: 0.774, isTerrain: true },
    { id: 'roman_low_wall_lantern', path: './assets/biome/roman_low_wall_lantern.webp', fallback: './assets/biome/roman_low_wall_lantern.png', baseW: 84, anchorX: 0.498, anchorY: 0.828, isTerrain: false }
  ];
  const BIOME_SPRITE_BY_ID = Object.fromEntries(BIOME_SPRITE_FILES.map(item => [item.id, item]));

  let biomeRebakeTimer = null;
  function loadBiomeSprites() {
    for (const item of BIOME_SPRITE_FILES) {
      if (state.biomeSpritesImg[item.id]) continue;
      const img = new Image();
      img.decoding = 'async';
      img.onload = () => {
        state.biomeSpritesImg[item.id] = img;
        state.biomeSpritesLoaded++;
        if (biomeRebakeTimer) clearTimeout(biomeRebakeTimer);
        biomeRebakeTimer = setTimeout(() => {
          biomeRebakeTimer = null;
          if (typeof invalidateGroundCache === 'function') invalidateGroundCache();
          if (typeof markCanvasDirty === 'function') markCanvasDirty('biome');
        }, state.biomeSpritesLoaded >= BIOME_SPRITE_FILES.length ? 0 : 40);
      };
      img.onerror = () => {
        if (item.fallback && !img.dataset.triedFallback) {
          img.dataset.triedFallback = '1';
          img.src = item.fallback;
        }
      };
      img.src = item.path;
    }
  }

  async function initData() {
    loadBridgeConfig();
    loadCustomParcels();
    updateOnlineClass();
    registerServiceWorker();
    loadTreeSprites();
    loadBiomeSprites();
    loadOmniLoopPreference();
    loadTtsPreferences();
    loadRuntimePreferences();
    initOfflineHarnesses();

    try {
      const urlSkin = new URLSearchParams(location.search).get('skin');
      let savedSkin = '';
      try { savedSkin = localStorage.getItem(SKIN_STORAGE_KEY) || ''; } catch (_) {}
      const initialSkinId = urlSkin || savedSkin || 'kyoto-garden';

      // Parallelize skin registry, skin JSON manifests, AND live daemon /api/world fetch!
      const registryPromise = fetchWithTimeout('./skins/registry.json', { cache: 'default' }, 5000)
        .then(r => (r.ok ? r.json() : null))
        .then(reg => { if (reg) state.skinRegistry = reg; })
        .catch(() => {});

      const skinPromise = switchSkin(initialSkinId, true).then(ok => {
        if (!ok && initialSkinId !== 'mediterranean-martian') {
          return switchSkin('mediterranean-martian', true);
        }
        return ok;
      });

      // 1. Try live Canopy Daemon in parallel with lightweight skin JSON manifests
      // (registry.json loads in background; only needed when opening the Skin Modal)
      const [daemonLive] = await Promise.all([
        probeDaemon(false, true),
        skinPromise
      ]);
      void registryPromise;

      // 2. If daemon offline, use offline cache / demo-snapshot.json / memory-palace-manifest.json
      if (!daemonLive || !state.allEntries.length) {
        let loaded = false;

        // 2a. Prefer demo-snapshot.json when on static preview port (:8090) or no cached world
        try {
          const snapRes = await fetchWithTimeout('./demo-snapshot.json', { cache: navigator.onLine ? 'no-cache' : 'default' }, 3000);
          if (snapRes.ok) {
            const snap = await snapRes.json();
            if (snap && (snap.world || snap.entries || snap.projects)) {
              state.snapshotMeta = snap;
              state.worldSource = 'snapshot';
              if (snap.stack || snap.stack_wiring) {
                state.bridge.stack = normalizeStackPayload(snap.stack || snap.stack_wiring);
              }
              if (snap.voice && typeof snap.voice === 'object') {
                state.omni.voiceStatus = { ...state.omni.voiceStatus, ...snap.voice };
              }
              if (snap.colony) state.colonyData = snap.colony;
              if (snap.kanban) state.kanbanData = snap.kanban;
              if (Array.isArray(snap.sessions)) {
                state.snapshotSessions = snap.sessions;
              } else if (snap.sessions && Array.isArray(snap.sessions.items)) {
                state.snapshotSessions = snap.sessions.items;
              }
              if (Array.isArray(snap.rooms) && snap.rooms.length) {
                ingestLocalWillowRooms(snap.rooms);
              }
              ingestWorld(snap.world || snap);
              loaded = true;
            }
          }
        } catch (_) {}

        if (!loaded) {
          try {
            const cachedWorldRaw = localStorage.getItem(LAST_WORLD_STORAGE_KEY);
            if (cachedWorldRaw) {
              const cachedWorld = JSON.parse(cachedWorldRaw);
              if (cachedWorld && (cachedWorld.entries || cachedWorld.projects || cachedWorld.world)) {
                state.worldSource = 'offline_cache';
                try {
                  const cachedStackRaw = localStorage.getItem(LAST_STACK_STORAGE_KEY);
                  if (cachedStackRaw) {
                    state.bridge.stack = normalizeStackPayload(JSON.parse(cachedStackRaw));
                  }
                } catch (_) {}
                ingestWorld(cachedWorld);
                loaded = true;
              }
            }
          } catch (_) {}
        }

        if (!loaded) {
          try {
            const mfRes = await fetchWithTimeout('./memory-palace-manifest.json', { cache: 'default' }, 5000);
            if (mfRes.ok) {
              const mf = await mfRes.json();
              state.worldSource = 'manifest';
              state.bridge.stack = buildDefaultStack(false);
              ingestWorld(mf);
              loaded = true;
            }
          } catch (_) {}
        }

        if (!loaded) {
          throw new Error('Could not load workspace manifest');
        }
      }

      // Re-apply active skin quarter colors after world ingestion
      applySkinQuarterColors(state.activeSkin);
      fitCameraTo('ALL', true);
      document.getElementById('loader-pill').classList.add('hidden');
      renderStackPill();
      updateStatsHUD();
      updateWalkXrLink();
      updateSkinHudPill();
      updateOmnibarContext();
      renderOmniThread();

      // Check URL deep-link (?view=console&bg=grid&focus=<repo>&session=<id>&tab=overview|sessions|memory&lens=colony|kanban)
      loadBgThemePreference();
      applyDeepLinkFromUrl();

      if (state.appMode === 'map') {
        markCanvasDirty('boot');
        scheduleCanvasFrame();
      } else {
        stopCanvasLoop();
        renderCoppiceConsole();
      }
      if (state.bridge.status === 'live') void fetchWillowRoom();
    } catch (err) {
      console.error('Canopy bootstrap failed:', err);
      const lp = document.getElementById('loader-pill');
      lp.innerHTML = '<span>Could not load workspace manifest. Serve over HTTP or run canopy_daemon.py.</span>';
    }
  }

  function findEntryByQuery(token) {
    if (!token) return null;
    const raw = String(token).trim();
    const low = raw.toLowerCase();
    // 1. Check active view entries first (including Lead Estate primaryRepoName & aliases!)
    if (state.entryById.has(raw)) return state.entryById.get(raw);
    if (state.entryByJd.has(raw)) return state.entryByJd.get(raw);
    if (state.entryByName.has(low)) return state.entryByName.get(low);
    for (const e of state.entries) {
      if (String(e.id).toLowerCase() === low) return e;
      if (String(e.name).toLowerCase() === low) return e;
      if (e.primaryRepoName && String(e.primaryRepoName).toLowerCase() === low) return e;
      if (e.path && e.path.toLowerCase().endsWith('/' + low)) return e;
      if (e.path && e.path.toLowerCase() === low) return e;
      if (Array.isArray(e.aliases) && e.aliases.some(a => String(a).toLowerCase() === low)) return e;
    }
    // 2. Fall back to full filesystem entries
    for (const e of state.allEntries) {
      if (String(e.id).toLowerCase() === low) return e;
      if (String(e.name).toLowerCase() === low) return e;
      if (e.jdId && String(e.jdId).toLowerCase() === low) return e;
      if (e.path && e.path.toLowerCase().endsWith('/' + low)) return e;
      if (e.path && e.path.toLowerCase() === low) return e;
    }
    return null;
  }

  function applyDeepLinkFromUrl() {
    const params = new URLSearchParams(location.search);
    const viewParam = (params.get('view') || params.get('mode') || '').trim().toLowerCase();
    const bgParam = (params.get('bg') || params.get('background') || '').trim().toLowerCase();
    const focusParam = params.get('focus') || params.get('repo');
    const sessionParam = params.get('session');
    const harnessParam = params.get('harness');
    const tabParam = params.get('tab');
    const lensParam = (params.get('lens') || '').toLowerCase();
    const branchParam = params.get('branch');

    if (bgParam === 'grid' || bgParam === 'city-grid' || bgParam === 'drafting') {
      setBgTheme('city-grid', false);
    } else if (bgParam === 'treescape' || bgParam === 'trees' || bgParam === 'nature') {
      setBgTheme('treescape', false);
    }

    if (viewParam === 'console' || viewParam === 'coppice' || lensParam === 'console') {
      setAppMode('console', false);
    } else if (viewParam === 'map' || viewParam === 'village') {
      setAppMode('map', false);
    }

    if (sessionParam) state.focusedSessionId = sessionParam;
    if (harnessParam) state.focusedHarness = harnessParam;

    if (lensParam === 'memory' && state.pando.installed) {
      if (branchParam) state.pando.activeBranch = branchParam;
      setActiveLens('memory');
    } else if (['colony', 'kanban', 'terminal', 'city'].includes(lensParam)) {
      setActiveLens(lensParam);
    }

    if (focusParam) {
      const target = findEntryByQuery(focusParam);
      if (target) {
        if (sessionParam) state.focusedRepoId = target.id;
        const initialTab = tabParam || (sessionParam ? 'sessions' : 'overview');
        openBuildingInspector(target, true, initialTab);
        return;
      }
    }

    // If live daemon has an active TUI-originated focus, offer gentle hint without hijacking
    if (state.bridge.status === 'live') {
      fetchDaemonFocus();
    }
  }

  async function fetchDaemonFocus() {
    if (state.bridge.status !== 'live') return null;
    try {
      const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/focus`, { cache: 'no-store' }, 2000);
      if (res.ok) {
        const f = await res.json();
        return f;
      }
    } catch (_) {}
    return null;
  }

  // =========================================================================
  // 5. LIVE DAEMON PROBE & API CALLS
  // =========================================================================
  async function probeDaemon(showFeedback = false, loadWorldOnConnect = false) {
    state.bridge.status = 'probing';
    renderStackPill();

    for (const base of getBridgeCandidates(showFeedback)) {
      try {
        const res = await fetchWithTimeout(`${base}/api/health`, { cache: 'no-store' }, 1800);
        if (res.status === 401) {
          state.bridge.authRequired = true;
          window.dispatchEvent(new CustomEvent('canopy:auth-required'));
          continue;
        }
        if (!res.ok) continue;
        state.bridge.authRequired = false;
        const data = await res.json();
        if (data && (data.ok === true || data.status === 'ok' || data.service === 'canopy' || data.mode)) {
          state.bridge.status = 'live';
          state.bridge.baseUrl = base;
          state.bridge.health = data;
          state.bridge.lastProbed = new Date().toLocaleTimeString();

          // Critical path: fetch /api/world FIRST on an uncongested HTTP/1.1 socket so
          // the hillside renders immediately (<200ms), then hydrate secondary APIs in background.
          const runBgHydrate = () => Promise.allSettled([
            probeVoiceStatus()
          ]).then(() => {
            updateStatsHUD();
            updateOmnibarContext();
            syncRuntimeControls();
            syncPandoVisibility();
            refreshColonyLens(true);
            refreshKanbanLens(true);
            if (state.bridge.modalOpen) renderWiringModal();
            if (state.selectedEntry) renderInspectorContent();
            if (state.terminal.open) renderTerminalOverlay();
            if (state.appMode === 'console' && typeof renderCoppiceConsole === 'function') {
              void fetchWillowRoom();
              void ensureConsolePandoData();
              renderCoppiceConsole();
            }
          });

          if (loadWorldOnConnect) {
            await fetchDaemonWorld();
            setTimeout(() => { void runBgHydrate(); }, 10);
          } else {
            await runBgHydrate();
          }

          updateOnlineClass();
          updateStatsHUD();
          updateWalkXrLink();
          updateOmnibarContext();
          syncRuntimeControls();
          syncPandoVisibility();
          renderOmniThread();
          if (showFeedback) showToast(`Connected to Canopy Daemon (${base || location.origin})`);
          if (state.bridge.modalOpen) renderWiringModal();
          if (state.selectedEntry) renderInspectorContent();
          if (state.terminal.open) renderTerminalOverlay();
          return true;
        }
      } catch (_) {}
    }

    state.bridge.status = 'offline';
    state.bridge.baseUrl = null;
    state.bridge.health = null;
    if (!state.bridge.stack) state.bridge.stack = buildDefaultStack(false);
    state.bridge.lastProbed = new Date().toLocaleTimeString();
    initOfflineHarnesses();
    await probePandoStatus(false);
    renderStackPill();
    updateStatsHUD();
    updateWalkXrLink();
    updateOmnibarContext();
    syncRuntimeControls();
    syncPandoVisibility();
    renderOmniThread();
    if (showFeedback) showToast('Canopy daemon offline - running in honest Static Preview');
    if (state.bridge.modalOpen) renderWiringModal();
    if (state.selectedEntry) renderInspectorContent();
    if (state.terminal.open) renderTerminalOverlay();
    return false;
  }

  async function fetchDaemonWorld() {
    if (state.bridge.status !== 'live') return false;
    try {
      const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/world`, { cache: 'no-store' }, 12000);
      if (res.ok) {
        const data = await res.json();
        if (data && (data.entries || data.projects || data.world)) {
          state.worldSource = 'daemon';
          try {
            localStorage.setItem(LAST_WORLD_STORAGE_KEY, JSON.stringify(data));
          } catch (_) {}
          if (Array.isArray(data.rooms) && data.rooms.length) {
            ingestLocalWillowRooms(data.rooms);
          }
          ingestWorld(data);
          return true;
        }
      }
    } catch (_) {}
    return false;
  }

  async function fetchDaemonStack() {
    if (state.bridge.status !== 'live') return null;
    try {
      const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/stack`, { cache: 'no-store' }, 20000);
      if (res.ok) {
        const raw = await res.json();
        try {
          localStorage.setItem(LAST_STACK_STORAGE_KEY, JSON.stringify(raw));
        } catch (_) {}
        state.bridge.stack = normalizeStackPayload(raw);
        return state.bridge.stack;
      }
    } catch (_) {}
    return null;
  }

  async function fetchStewardState() {
    if (state.bridge.status !== 'live') return null;
    try {
      const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/steward/state`, { cache: 'no-store' }, 8000);
      if (res.ok) {
        state.bridge.stewardState = await res.json();
        if (state.selectedEntry && state.activeTab === 'memory') {
          updateInspectorStewardFeed();
        }
        return state.bridge.stewardState;
      }
    } catch (_) {}
    return null;
  }

  function buildStaticFallbackSessions(entry) {
    const matches = [];
    const seenIds = new Set();
    const childList = Array.isArray(entry.childRepos) && entry.childRepos.length ? entry.childRepos : [];
    const targetNames = new Set([
      String(entry.name || '').toLowerCase(),
      String(entry.primaryRepoName || '').toLowerCase(),
      String(entry.id || '').toLowerCase(),
      String(entry.repo_id || '').toLowerCase()
    ]);
    const targetPaths = new Set();
    if (entry.path) targetPaths.add(String(entry.path).toLowerCase());
    for (const c of childList) {
      if (c.id) targetNames.add(String(c.id).toLowerCase());
      if (c.name) targetNames.add(String(c.name).toLowerCase());
      if (c.path) targetPaths.add(String(c.path).toLowerCase());
    }

    function pushUnique(s) {
      const sid = String(s.session_id || s.id || s.thread_id || s.pane_id || '');
      if (sid && seenIds.has(sid)) return;
      if (sid) seenIds.add(sid);
      matches.push(s);
    }

    // 1. Check snapshot sessions exported by canopy_daemon.py
    for (const s of (state.snapshotSessions || [])) {
      const sp = String(s.repo_path || s.workspace || s.path || '').toLowerCase();
      const sr = String(s.repo_id || s.repo || '').toLowerCase();
      let hit = sr && targetNames.has(sr);
      if (!hit && sp) {
        for (const tp of targetPaths) {
          if (tp && (sp === tp || sp.startsWith(tp + '/'))) {
            hit = true;
            break;
          }
        }
      }
      if (hit) pushUnique(s);
    }

    // 2. Include inline sessions attached directly to entry
    if (Array.isArray(entry.inlineSessions)) {
      for (const s of entry.inlineSessions) pushUnique(s);
    }

    // 3. Explicit real Antigravity thread anchor for openDaisugi / Core Lead
    const isOpenDaisugi = targetNames.has('opendaisugi') || targetNames.has('isometric-canopy')
      || [...targetPaths].some(p => p.endsWith('/opendaisugi'));
    if (false && isOpenDaisugi) {
      matches.unshift({
        harness: 'sprig',
        session_id: LIVE_AGY_THREAD_ID,
        title: 'Canopy Pristine v6.0 AAA Architecture & Formal Verification Thread',
        snippet: 'Live Antigravity CLI session orchestrating Canopy Pristine v6.0 AAA, Coppice Terminal Shadow, Z3/Lean proofs, and 4-persona FTU verification.',
        updated_at: 'Live thread',
        resume_cmd: `conversation://${LIVE_AGY_THREAD_ID}`,
        cli_cmd: `sprig resume ${LIVE_AGY_THREAD_ID}`
      });
    }

    return matches.map(normalizeSessionRecord);
  }

  function normalizeSessionRecord(raw, idx = 0) {
    const harness = String(raw.harness || raw.source || raw.tool || 'sprig').toLowerCase();
    const sid = String(raw.session_id || raw.id || raw.thread_id || raw.pane_id || `sess-${idx}`);
    let resumeCmd = raw.resume_cmd || raw.resume_command || raw.resume || '';
    if (!resumeCmd) {
      if (harness === 'sprig') resumeCmd = `conversation://${sid}`;
      else if (harness === 'claude') resumeCmd = `claude --resume ${sid}`;
      else if (harness === 'omp') resumeCmd = `omp --resume ${sid}`;
      else if (harness === 'pi') resumeCmd = `pi --session ${sid}`;
      else if (harness === 'codex') resumeCmd = `codex resume ${sid}`;
      else if (harness === 'opencode') resumeCmd = `opencode --session ${sid}`;
      else if (harness === 'tmux') resumeCmd = `tmux attach -t ${sid}`;
      else resumeCmd = `${harness} ${sid}`;
    }
    return {
      harness,
      session_id: sid,
      title: raw.title || raw.summary || `${harness.toUpperCase()} Session ${sid.slice(0, 12)}`,
      snippet: raw.snippet || raw.preview || raw.last_message || raw.cwd || '',
      updated_at: raw.updated_at || raw.timestamp || raw.mtime || '',
      resume_cmd: resumeCmd,
      cli_cmd: raw.cli_cmd || resumeCmd,
      repo_path: raw.repo_path || raw.cwd || raw.workspace || ''
    };
  }

  async function loadSessionsForEntry(entry, force = false) {
    const cacheKey = entry.id;
    const existing = state.sessionsCache.get(cacheKey);
    if (existing && !force && !existing.loading) return existing;

    if (state.bridge.status !== 'live') {
      const localList = buildStaticFallbackSessions(entry);
      const rec = { loading: false, sessions: localList, error: null, source: 'snapshot' };
      state.sessionsCache.set(cacheKey, rec);
      if (state.selectedEntry && state.selectedEntry.id === entry.id) updateSessionsTabCount(localList.length);
      return rec;
    }

    const pending = { loading: true, sessions: existing ? existing.sessions : [], error: null, source: 'daemon' };
    state.sessionsCache.set(cacheKey, pending);

    try {
      let rawList = [];
      if (entry.isLeadEstate && Array.isArray(entry.childRepos) && entry.childRepos.length > 0) {
        // Aggregate sessions across all child repos of this Workshop Lead Estate
        const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/sessions`, { cache: 'no-store' }, 8000);
        if (!res.ok) throw new Error('HTTP ' + res.status);
        const data = await res.json();
        const allSess = Array.isArray(data) ? data : (data.sessions || data.items || []);
        const childIds = new Set(entry.childRepos.map(c => String(c.id || '').toLowerCase()));
        const childNames = new Set(entry.childRepos.map(c => String(c.name || '').toLowerCase()));
        const childPaths = entry.childRepos.map(c => String(c.path || '').toLowerCase()).filter(Boolean);
        if (entry.path) childPaths.push(String(entry.path).toLowerCase());
        rawList = allSess.filter(s => {
          const sr = String(s.repo_id || s.repo || '').toLowerCase();
          const sp = String(s.repo_path || s.cwd || s.workspace || '').toLowerCase();
          if (sr && (childIds.has(sr) || childNames.has(sr))) return true;
          if (sp && childPaths.some(cp => sp === cp || sp.startsWith(cp + '/'))) return true;
          return false;
        });
      } else {
        const qs = new URLSearchParams({ repo: entry.repo_id || entry.id });
        if (entry.path) qs.set('path', entry.path);
        const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/sessions?${qs.toString()}`, { cache: 'no-store' }, 6000);
        if (!res.ok) throw new Error('HTTP ' + res.status);
        const data = await res.json();
        rawList = Array.isArray(data) ? data : (data.sessions || data.items || []);
      }

      let list = rawList.map(normalizeSessionRecord);

      // Ensure live AGY thread is discoverable on openDaisugi / Core Lead
      const fallback = buildStaticFallbackSessions(entry);
      for (const fb of fallback) {
        if (!list.some(item => item.session_id === fb.session_id)) {
          list.push(fb);
        }
      }

      const rec = { loading: false, sessions: list, error: null, source: 'daemon' };
      state.sessionsCache.set(cacheKey, rec);
      if (state.selectedEntry && state.selectedEntry.id === entry.id) {
        updateSessionsTabCount(list.length);
        if (state.activeTab === 'sessions') renderInspectorContent();
      }
      if (state.terminal.open && state.terminal.selectedId === entry.id) {
        renderTerminalPane2();
      }
      return rec;
    } catch (err) {
      const fallback = buildStaticFallbackSessions(entry);
      const rec = { loading: false, sessions: fallback, error: err.message, source: 'fallback' };
      state.sessionsCache.set(cacheKey, rec);
      if (state.selectedEntry && state.selectedEntry.id === entry.id) {
        updateSessionsTabCount(fallback.length);
        if (state.activeTab === 'sessions') renderInspectorContent();
      }
      if (state.terminal.open && state.terminal.selectedId === entry.id) {
        renderTerminalPane2();
      }
      return rec;
    }
  }

  function updateSessionsTabCount(count) {
    const el = document.getElementById('tab-sessions-count');
    if (el) el.textContent = String(count);
  }

  function resolveFocusedSessionForEntry(entry) {
    if (!entry || !state.focusedSessionId) return {};
    const cached = state.sessionsCache.get(entry.id);
    const list = (cached && Array.isArray(cached.sessions)) ? cached.sessions : [];
    const hit = list.find(s => s.session_id === state.focusedSessionId);
    if (hit) {
      return {
        session_id: hit.session_id,
        harness: hit.harness || state.focusedHarness || ''
      };
    }
    if (state.focusedRepoId === entry.id) {
      return {
        session_id: state.focusedSessionId,
        harness: state.focusedHarness || ''
      };
    }
    return {};
  }

  async function writeFocusToDaemon(entry, opts = {}) {
    const fallbackFocused = (!opts.session_id && !opts.harness)
      ? resolveFocusedSessionForEntry(entry)
      : {};
    const effSessionId = opts.session_id || fallbackFocused.session_id || '';
    const effHarness = opts.harness || fallbackFocused.harness || '';

    const payload = {
      version: 1,
      repo_id: entry.id,
      repo_path: entry.path || '',
      harness: effHarness,
      session_id: effSessionId,
      pando_key: opts.pando_key || entry.pandoKey || entry.name,
      source: 'gui',
      updated_at: new Date().toISOString()
    };

    const coppiceCmd = effSessionId
      ? `python3 isometric-canopy/coppice_shadow.py --focus ${shellQuote(entry.id)} --session ${shellQuote(effSessionId)}${effHarness ? ' --harness ' + shellQuote(effHarness) : ''}`
      : `python3 isometric-canopy/coppice_shadow.py --focus ${shellQuote(entry.id)}`;

    if (state.bridge.status === 'live') {
      try {
        const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/focus`, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(payload)
        }, 4000);
        if (res.ok) {
          await copyText(coppiceCmd, 'Focus synced to daemon & Coppice command copied');
          return { synced: true, command: coppiceCmd };
        }
      } catch (_) {}
    }

    await copyText(coppiceCmd, 'Coppice Terminal Shadow command copied');
    return { synced: false, command: coppiceCmd };
  }

  function shellQuote(val) {
    const s = String(val || '');
    if (/^[A-Za-z0-9._/:=-]+$/.test(s)) return s;
    return `'${s.replace(/'/g, `'\\''`)}'`;
  }

  function renderStackPill() {
    const dot = document.getElementById('stack-dot');
    const lbl = document.getElementById('stack-pill-label');
    const levels = (state.bridge.stack && state.bridge.stack.levels) || [];
    const activeCount = levels.filter(l => normalizeStatusKind(l.status) === 'active').length;

    if (state.bridge.status === 'live') {
      dot.className = 'status-dot live';
      lbl.innerHTML = `L0-L4 <span class="stack-label-ext">· ${activeCount || 1} Active</span>`;
      return;
    }
    if (!navigator.onLine) {
      dot.className = 'status-dot offline';
      lbl.innerHTML = 'L0-L4 <span class="stack-label-ext">· Offline</span>';
      return;
    }
    if (state.bridge.status === 'probing') {
      dot.className = 'status-dot';
      lbl.innerHTML = 'L0-L4 <span class="stack-label-ext">· Probing</span>';
    } else {
      dot.className = 'status-dot';
      lbl.innerHTML = 'L0-L4 <span class="stack-label-ext">· Preview</span>';
    }
  }

  // =========================================================================
  // 6. INFINITE TERRAIN CLASSIFICATION (CALM SPARSE BOTANICAL TREESCAPE)
  // =========================================================================
  const BOTANICAL_SPECIES = [
    'tree_stone_pine',
    'tree_red_maple',
    'tree_courtyard_oak',
    'tree_weeping_willow',
    'tree_autumn_maple_gold'
  ];

  // Generous, intentionally spread-out perimeter vista points (wide open meadow between stands)
  const SCENIC_GROVE_STANDS = [
    { gx: -18, gy: -12, r: 2.2, species: 'tree_stone_pine' },
    { gx: -4,  gy: -18, r: 2.0, species: 'tree_weeping_willow' },
    { gx: 18,  gy: -15, r: 2.2, species: 'tree_red_maple' },
    { gx: 20,  gy: -2,  r: 2.0, species: 'tree_courtyard_oak' },
    { gx: 18,  gy: 13,  r: 2.2, species: 'tree_stone_pine' },
    { gx: 1,   gy: 18,  r: 2.1, species: 'tree_weeping_willow' },
    { gx: -16, gy: 14,  r: 2.2, species: 'tree_red_maple' },
    { gx: -19, gy: 0,   r: 2.0, species: 'tree_autumn_maple_gold' }
  ];

  function getRiverCenterX(gy) {
    // ONE serene winding river curving gently across the valley floor
    return -2.25 + Math.sin(gy * 0.105) * 1.95 + Math.cos(gy * 0.045) * 0.45;
  }

  function getAvenueCenterY(gx) {
    // ONE sweeping ceremonial main avenue (2 tiles wide at the central plaza, flowing gracefully to the horizon)
    if (Math.abs(gx) <= 8) return -0.5;
    const beyond = gx > 0 ? (gx - 8) : (gx + 8);
    const blend = clamp(Math.abs(beyond) / 8, 0, 1);
    const smooth = blend * blend * (3 - 2 * blend);
    return -0.5 + Math.sin(beyond * 0.065) * 1.15 * smooth;
  }

  function isPiazzaCenter(gx, gy) {
    return gx >= -1 && gx <= 1 && gy >= -1 && gy <= 1;
  }

  function isMainAvenueRaw(gx, gy) {
    if (Math.abs(gx) > 48) return false;
    if (Math.abs(gx) <= 8) {
      return gy === -1 || gy === 0;
    }
    const cy = getAvenueCenterY(gx);
    return Math.abs(gy - cy) < 0.96;
  }

  function isRiverRaw(gx, gy) {
    if (isPiazzaCenter(gx, gy)) return false;
    if (state.plazaTiles.has(`${gx},${gy}`)) return false;
    const rx = getRiverCenterX(gy);
    return Math.abs(gx - rx) < 1.02;
  }

  function isBridgeTile(gx, gy) {
    if (isPiazzaCenter(gx, gy)) return false;
    if (state.plazaTiles.has(`${gx},${gy}`)) return false;
    return isMainAvenueRaw(gx, gy) && isRiverRaw(gx, gy);
  }

  function isCanalTile(gx, gy) {
    if (isBridgeTile(gx, gy)) return false;
    return isRiverRaw(gx, gy);
  }

  function getTileElevation(gx, gy) {
    const plaza = state.plazaTiles.get(`${gx},${gy}`);
    if (plaza) return plaza.elev;
    if (isCanalTile(gx, gy)) return -0.35;
    if (isPiazzaCenter(gx, gy)) return 0.25;
    if (isBridgeTile(gx, gy)) return 0.2;
    // Keep the entire visible estate valley calm and continuous (zero stray 1-tile stone cliff slivers!)
    const dist = Math.hypot(gx, gy);
    if (dist > 28) {
      const n = fbm(gx * 0.22 + 1.4, gy * 0.22 - 0.9);
      if (n > 0.58) return 1;
    }
    return 0;
  }

  function isAvenueTile(gx, gy) {
    if (isCanalTile(gx, gy) || isBridgeTile(gx, gy) || isPiazzaCenter(gx, gy)) return false;
    if (state.plazaTiles.has(`${gx},${gy}`)) return false;
    return isMainAvenueRaw(gx, gy);
  }

  function isNearAnyBuilding(gx, gy, minDist = 2.65) {
    for (const e of state.entries) {
      if (Math.hypot(gx - e.gx, gy - e.gy) < minDist) return true;
    }
    for (const cp of state.customParcels) {
      if (Math.hypot(gx - cp.gx, gy - cp.gy) < minDist) return true;
    }
    return false;
  }

  function getScenicGroveSpec(gx, gy) {
    // Calm, spread-out painted botanical specimens with generous open negative space.
    // Enforce a wide stride-3 spacing lattice so trees NEVER clump into busy dark speckles.
    if (state.bgTheme === 'city-grid') return null;
    if (((gx % 3) + 3) % 3 !== 1 || ((gy % 3) + 3) % 3 !== 1) return null;
    if (isPiazzaCenter(gx, gy) || isRiverRaw(gx, gy) || isMainAvenueRaw(gx, gy)) return null;
    if (state.plazaTiles.has(`${gx},${gy}`)) return null;
    if (Math.abs(gx - getRiverCenterX(gy)) < 2.35) return null;
    if (Math.abs(gx) <= 28 && Math.abs(gy - getAvenueCenterY(gx)) < 2.35) return null;
    if (isNearAnyBuilding(gx, gy, 3.85)) return null;

    const h = hash2D(gx * 13 + 7, gy * 17 + 3);
    const h2 = hash2D(gx * 29 - 5, gy * 11 + 19);
    const dist = Math.hypot(gx, gy);

    // 1. Curated wide-spaced estate framing specimens (1-2 sculpted trees per vista)
    for (let i = 0; i < SCENIC_GROVE_STANDS.length; i++) {
      const st = SCENIC_GROVE_STANDS[i];
      const d = Math.hypot(gx - st.gx, gy - st.gy);
      if (d <= st.r + 1.2 && h > 0.34) {
        const spIdx = (i + (h2 > 0.62 ? 1 : 0)) % BOTANICAL_SPECIES.length;
        return {
          groveId: h2 > 0.45 ? st.species : BOTANICAL_SPECIES[spIdx],
          seed: h,
          scaleMul: 1.18 + h2 * 0.24
        };
      }
    }

    // 2. Sparse outer meadow & perimeter treescape (generous open breathing room)
    if (dist > 11.5) {
      const woodNoise = fbm(gx * 0.14 + 11.3, gy * 0.14 - 8.7);
      const threshold = dist > 18 ? 0.48 : 0.62;
      if (woodNoise > threshold && h > 0.42) {
        const spIdx = Math.floor(h2 * BOTANICAL_SPECIES.length) % BOTANICAL_SPECIES.length;
        return {
          groveId: BOTANICAL_SPECIES[spIdx],
          seed: h,
          scaleMul: 1.08 + (woodNoise - threshold) * 0.65
        };
      }
    }

    return null;
  }

  function isDevelopableParcelCenter(gx, gy) {
    if (gx % 3 !== 0 || gy % 3 !== 0) return false;
    if (gx === 0 || gy === 0) return false;
    if (state.parcelOccupied.has(`${gx},${gy}`)) return false;
    for (let dx = -1; dx <= 1; dx++) {
      for (let dy = -1; dy <= 1; dy++) {
        if (isCanalTile(gx + dx, gy + dy) || isPiazzaCenter(gx + dx, gy + dy)) return false;
        if (state.plazaTiles.has(`${gx + dx},${gy + dy}`)) return false;
      }
    }
    return true;
  }

  function suggestQuarterForCoord(gx, gy) {
    const named = state.namedParcels.get(`${gx},${gy}`);
    if (named && named.suggestedQuarter && state.quarterById.has(named.suggestedQuarter)) {
      return named.suggestedQuarter;
    }
    if (!state.quarters.length) return 'Q_MAIN';
    let best = state.quarters[0];
    let bestD = Infinity;
    for (const q of state.quarters) {
      const c = q.center || { gx: 0, gy: 0 };
      const d = Math.hypot(gx - c.gx, gy - c.gy);
      if (d < bestD) { bestD = d; best = q; }
    }
    return best.id;
  }

  // =========================================================================
  // 7. LIVING ENTITIES (COURIERS, PANDO ORBS, SKY-SKIFFS, FIREFLIES)
  // =========================================================================
  function spawnLivingEntities() {
    state.couriers = [];
    const list = state.entries;
    const count = Math.min(20, Math.max(0, list.length > 1 ? list.length * 2 : 0));
    for (let i = 0; i < count && list.length > 1; i++) {
      const a = list[(i * 7) % list.length];
      const b = list[(i * 7 + 1 + (i % Math.max(1, list.length - 1))) % list.length];
      const q = state.quarterById.get(a.quarterId);
      state.couriers.push({
        fromGx: a.gx, fromGy: a.gy,
        toGx: b.gx, toGy: b.gy,
        t: (i * 0.137) % 1,
        speed: 0.045 + (i % 5) * 0.009,
        color: q ? q.dayColor : '#137f84',
        nightColor: q ? q.nightColor : '#2ee8c5',
        idx: i
      });
    }

    state.pandoOrbs = [];
    for (let i = 0; i < state.aqueducts.length; i++) {
      state.pandoOrbs.push({
        aqIdx: i,
        t: (i * 0.19) % 1,
        speed: 0.085 + (i % 3) * 0.025,
        dir: i % 2 === 0 ? 1 : -1
      });
    }

    state.skiffs = [];
    for (let i = 0; i < 6; i++) {
      const angle = (i / 6) * Math.PI * 2;
      state.skiffs.push({
        angle,
        radiusX: 460 + (i % 3) * 260,
        radiusY: 220 + (i % 2) * 150,
        cx: (i - 2.5) * 140,
        cy: ((i % 3) - 1) * 90,
        speed: (0.045 + (i % 3) * 0.014) * (i % 2 === 0 ? 1 : -1),
        alt: 95 + (i % 3) * 26
      });
    }

    state.fireflies = [];
    for (let i = 0; i < 42; i++) {
      state.fireflies.push({
        wx: (hash2D(i, 11) - 0.5) * 2600,
        wy: (hash2D(i, 29) - 0.5) * 1400,
        phase: hash2D(i, 47) * Math.PI * 2,
        speed: 0.9 + hash2D(i, 61) * 1.3
      });
    }

    // Sparse, gentle ambient autumn red maple leaves (Treescape only)
    state.autumnLeaves = [];
    const leafColors = ['#c83828', '#d94d2b', '#b82e24', '#de6c2e', '#d68a2c'];
    for (let i = 0; i < 14; i++) {
      state.autumnLeaves.push({
        wx: (hash2D(i * 3, 71) - 0.5) * 2200,
        wy: (hash2D(i * 5, 83) - 0.5) * 1250,
        vx: 9 + hash2D(i, 97) * 8,
        vy: 5.5 + hash2D(i, 109) * 5.5,
        size: 3.4 + hash2D(i, 127) * 2.2,
        phase: hash2D(i, 139) * Math.PI * 2,
        spin: (hash2D(i, 151) - 0.5) * 1.4,
        color: leafColors[i % leafColors.length]
      });
    }
  }

  // =========================================================================
  // 8. CAMERA & SMART DRAWER-AWARE SMOOTH NAVIGATION
  // =========================================================================
  function getUnobstructedCenter(drawerOpen = true) {
    if (!drawerOpen) {
      return { sx: state.vw * 0.5, sy: state.vh * 0.5 };
    }
    if (state.vw > 768) {
      const drawerWidth = 420;
      return {
        sx: Math.max(160, (state.vw - drawerWidth) * 0.5),
        sy: state.vh * 0.50
      };
    }
    const sheetHeight = state.vh * 0.45;
    return {
      sx: state.vw * 0.50,
      sy: Math.max(110, (state.vh - sheetHeight) * 0.50)
    };
  }

  function fitCameraTo(quarterId, instant = false) {
    state.activeQuarter = quarterId;
    document.querySelectorAll('.q-btn').forEach(btn => {
      btn.classList.toggle('active', btn.dataset.quarter === quarterId);
    });

    const targetList = quarterId === 'ALL'
      ? state.entries
      : state.entries.filter(e => e.quarterId === quarterId);
    if (!targetList.length) {
      state.camX = state.targetCamX = 0;
      state.camY = state.targetCamY = 0;
      state.zoom = state.targetZoom = 0.85;
      updateZoomReadout();
      return;
    }

    let minX = Infinity, maxX = -Infinity, minY = Infinity, maxY = -Infinity;
    for (const e of targetList) {
      const p = isoToWorld(e.gx, e.gy, e.elevation || 0);
      if (p.x < minX) minX = p.x;
      if (p.x > maxX) maxX = p.x;
      if (p.y < minY) minY = p.y;
      if (p.y > maxY) maxY = p.y;
    }

    const padW = quarterId === 'ALL' ? 360 : 320;
    const padH = quarterId === 'ALL' ? 300 : 260;
    const spanW = Math.max(360, (maxX - minX) + padW);
    const spanH = Math.max(260, (maxY - minY) + padH);

    const drawerIsOpen = !!(state.selectedEntry || state.selectedParcel);
    const center = getUnobstructedCenter(drawerIsOpen);
    const availW = drawerIsOpen && state.vw > 768 ? Math.max(300, state.vw - 420) : Math.max(300, state.vw);
    const availH = drawerIsOpen && state.vw <= 768 ? Math.max(220, state.vh * 0.55) : Math.max(300, state.vh - 60);

    let z = Math.min(availW / spanW, availH / spanH);
    let midX = (minX + maxX) * 0.5;
    let midY = (minY + maxY) * 0.5 - 12;

    if (quarterId === 'ALL') {
      if (state.vw <= 768) {
        // Mobile Fit: frame the central hero district at a bold ~0.60x so buildings are sculptural and effortless to tap
        z = clamp(Math.max(z, 0.60), 0.58, 0.72);
        const core = targetList.filter(e => Math.hypot(e.gx, e.gy) <= 13.5);
        if (core.length) {
          let sumX = 0, sumY = 0;
          for (const e of core) {
            const p = isoToWorld(e.gx, e.gy, e.elevation || 0);
            sumX += p.x;
            sumY += p.y;
          }
          midX = sumX / core.length;
          midY = (sumY / core.length) - 8;
        }
      } else {
        const maxAll = targetList.length <= 14 ? 0.96 : 0.68;
        z = clamp(z, 0.44, maxAll);
      }
    } else {
      z = clamp(z, state.vw <= 768 ? 0.66 : 0.65, 1.25);
    }

    const cx = midX - (center.sx - state.vw * 0.5) / z;
    const cy = midY - (center.sy - state.vh * 0.5) / z;

    if (instant) {
      state.camX = state.targetCamX = cx;
      state.camY = state.targetCamY = cy;
      state.zoom = state.targetZoom = z;
      state.cameraAnimating = false;
    } else {
      state.targetCamX = cx;
      state.targetCamY = cy;
      state.targetZoom = z;
      state.cameraAnimating = true;
    }
    updateZoomReadout();
  }

  function flyToGrid(gx, gy, elev = 0, desiredZoom = 1.18, drawerOpen = true) {
    const p = isoToWorld(gx, gy, elev);
    const z = clamp(Math.max(state.zoom, desiredZoom), MIN_ZOOM, MAX_ZOOM);
    const center = getUnobstructedCenter(drawerOpen);
    // Center the building's visual body at the exact unobstructed viewport center
    state.targetCamX = p.x - (center.sx - state.vw * 0.5) / z;
    state.targetCamY = (p.y - 16) - (center.sy - state.vh * 0.5) / z;
    state.targetZoom = z;
    state.cameraAnimating = true;
    if (typeof markCanvasDirty === 'function') markCanvasDirty('fly');
  }

  function zoomAtScreenPoint(factor, sx, sy) {
    const oldZoom = state.targetZoom;
    const newZoom = clamp(oldZoom * factor, MIN_ZOOM, MAX_ZOOM);
    if (Math.abs(newZoom - oldZoom) < 0.0001) return;

    const wx = state.camX + (sx - state.vw * 0.5) / state.zoom;
    const wy = state.camY + (sy - state.vh * 0.5) / state.zoom;

    state.targetZoom = newZoom;
    state.zoom = newZoom;
    state.camX = state.targetCamX = wx - (sx - state.vw * 0.5) / newZoom;
    state.camY = state.targetCamY = wy - (sy - state.vh * 0.5) / newZoom;
    state.cameraAnimating = false;
    updateZoomReadout();
    if (typeof markCanvasDirty === 'function') markCanvasDirty('zoom');
  }

  function updateZoomReadout() {
    document.getElementById('zoom-readout').textContent = Math.round(state.zoom * 100) + '%';
    if (typeof markCanvasDirty === 'function') markCanvasDirty('cam');
  }

  function worldToScreen(wx, wy) {
    return {
      x: (wx - state.camX) * state.zoom + state.vw * 0.5,
      y: (wy - state.camY) * state.zoom + state.vh * 0.5
    };
  }

  function screenToWorld(sx, sy) {
    return {
      x: state.camX + (sx - state.vw * 0.5) / state.zoom,
      y: state.camY + (sy - state.vh * 0.5) / state.zoom
    };
  }

  // =========================================================================
  // 9. CANVAS RENDERER (60 FPS FRUSTUM-CULLED 2.5D ISOMETRIC ENGINE)
  // =========================================================================
  function getBlendedPalette() {
    const to = PALETTES[state.timeMode];
    if (state.timeBlend >= 0.999) return to;
    const fr = PALETTES[state.timeFrom];
    const t = state.timeBlend;
    return {
      skyTop: lerpRGB(fr.skyTop, to.skyTop, t),
      skyBot: lerpRGB(fr.skyBot, to.skyBot, t),
      grassA: lerpRGB(fr.grassA, to.grassA, t),
      grassB: lerpRGB(fr.grassB, to.grassB, t),
      grassHi: lerpRGB(fr.grassHi, to.grassHi, t),
      cliffL: lerpRGB(fr.cliffL, to.cliffL, t),
      cliffR: lerpRGB(fr.cliffR, to.cliffR, t),
      plazaTop: lerpRGB(fr.plazaTop, to.plazaTop, t),
      plazaEdgeL: lerpRGB(fr.plazaEdgeL, to.plazaEdgeL, t),
      plazaEdgeR: lerpRGB(fr.plazaEdgeR, to.plazaEdgeR, t),
      roadTop: lerpRGB(fr.roadTop, to.roadTop, t),
      roadLine: lerpRGB(fr.roadLine, to.roadLine, t),
      waterDeep: lerpRGB(fr.waterDeep, to.waterDeep, t),
      waterBright: lerpRGB(fr.waterBright, to.waterBright, t),
      waterBank: lerpRGB(fr.waterBank, to.waterBank, t),
      treeLight: lerpRGB(fr.treeLight, to.treeLight, t),
      treeDark: lerpRGB(fr.treeDark, to.treeDark, t),
      cypress: lerpRGB(fr.cypress, to.cypress, t),
      cypressHi: lerpRGB(fr.cypressHi, to.cypressHi, t),
      trunk: lerpRGB(fr.trunk, to.trunk, t),
      parcelStroke: to.parcelStroke,
      parcelFill: to.parcelFill,
      aqueductCore: to.aqueductCore,
      aqueductGlow: to.aqueductGlow,
      shadowAlpha: lerp(fr.shadowAlpha, to.shadowAlpha, t),
      lanternGlow: lerp(fr.lanternGlow, to.lanternGlow, t),
      labelBg: to.labelBg,
      labelText: to.labelText,
      labelBorder: to.labelBorder
    };
  }

  function resizeCanvas() {
    state.vw = window.innerWidth;
    state.vh = window.innerHeight;
    state.dpr = Math.min(window.devicePixelRatio || 1, 2);
    canvas.width = Math.floor(state.vw * state.dpr);
    canvas.height = Math.floor(state.vh * state.dpr);
    canvas.style.width = state.vw + 'px';
    canvas.style.height = state.vh + 'px';
    if (typeof invalidateGroundCache === 'function') invalidateGroundCache();
    if (typeof markCanvasDirty === 'function') markCanvasDirty('resize');
  }

  function drawIsoDiamond(cx, cy, hw, hh) {
    ctx.beginPath();
    ctx.moveTo(cx, cy - hh);
    ctx.lineTo(cx + hw, cy);
    ctx.lineTo(cx, cy + hh);
    ctx.lineTo(cx - hw, cy);
    ctx.closePath();
  }

  function drawTileBlock(wx, wy, topColor, leftColor, rightColor, depthPx) {
    drawIsoDiamond(wx, wy, HALF_W + 0.45, HALF_H + 0.3);
    ctx.fillStyle = topColor;
    ctx.fill();

    if (depthPx > 0.5) {
      ctx.beginPath();
      ctx.moveTo(wx - HALF_W, wy);
      ctx.lineTo(wx, wy + HALF_H);
      ctx.lineTo(wx, wy + HALF_H + depthPx);
      ctx.lineTo(wx - HALF_W, wy + depthPx);
      ctx.closePath();
      ctx.fillStyle = leftColor;
      ctx.fill();

      ctx.beginPath();
      ctx.moveTo(wx + HALF_W, wy);
      ctx.lineTo(wx, wy + HALF_H);
      ctx.lineTo(wx, wy + HALF_H + depthPx);
      ctx.lineTo(wx + HALF_W, wy + depthPx);
      ctx.closePath();
      ctx.fillStyle = rightColor;
      ctx.fill();
    }
  }

  function getTerrainCanvas(tileId) {
    const base = state.terrainImg[tileId] || null;
    if (!base) return null;
    if (state.timeMode === 'golden') {
      if (!state.terrainTinted.golden[tileId]) {
        state.terrainTinted.golden[tileId] = bakeTintedVariant(base, 'golden', true);
      }
      return state.terrainTinted.golden[tileId];
    }
    if (state.timeMode === 'night') {
      if (!state.terrainTinted.night[tileId]) {
        state.terrainTinted.night[tileId] = bakeTintedVariant(base, 'night', true);
      }
      return state.terrainTinted.night[tileId];
    }
    return base;
  }

  function getSpriteCanvas(spriteId) {
    const base = state.spritesImg[spriteId] || null;
    if (!base) return null;
    if (state.timeMode === 'golden') {
      if (!state.spritesTinted.golden[spriteId]) {
        state.spritesTinted.golden[spriteId] = bakeTintedVariant(base, 'golden', false);
      }
      return state.spritesTinted.golden[spriteId];
    }
    if (state.timeMode === 'night') {
      if (!state.spritesTinted.night[spriteId]) {
        state.spritesTinted.night[spriteId] = bakeTintedVariant(base, 'night', false);
      }
      return state.spritesTinted.night[spriteId];
    }
    return base;
  }

  function drawRetainingSkirt(wx, wy, leftColor, rightColor, depthPx) {
    if (depthPx <= 0.5) return;
    ctx.beginPath();
    ctx.moveTo(wx - HALF_W, wy);
    ctx.lineTo(wx, wy + HALF_H);
    ctx.lineTo(wx, wy + HALF_H + depthPx);
    ctx.lineTo(wx - HALF_W, wy + depthPx);
    ctx.closePath();
    ctx.fillStyle = leftColor;
    ctx.fill();

    ctx.beginPath();
    ctx.moveTo(wx + HALF_W, wy);
    ctx.lineTo(wx, wy + HALF_H);
    ctx.lineTo(wx, wy + HALF_H + depthPx);
    ctx.lineTo(wx + HALF_W, wy + depthPx);
    ctx.closePath();
    ctx.fillStyle = rightColor;
    ctx.fill();
  }

  function drawTerrainDiamondSprite(tileId, wx, wy, leftColor, rightColor, depthPx, flipX = false) {
    const img = getTerrainCanvas(tileId);
    if (!img) {
      drawTileBlock(wx, wy, leftColor, leftColor, rightColor, depthPx);
      return;
    }
    const meta = state.terrainMeta[tileId] || { width: 256, height: 128, anchorRatioX: 0.5, anchorRatioY: 0.5 };
    const drawW = TILE_W + 1.5;
    const scale = drawW / meta.width;
    const drawH = meta.height * scale;
    const anchorX = (meta.anchorX || meta.width * 0.5) * scale;
    const anchorY = (meta.anchorY || meta.height * 0.5) * scale;

    if (depthPx > 0.5) {
      drawRetainingSkirt(wx, wy, leftColor, rightColor, depthPx);
    }

    if (flipX) {
      ctx.save();
      ctx.translate(wx, wy);
      ctx.scale(-1, 1);
      ctx.drawImage(img, -anchorX, -anchorY, drawW, drawH);
      ctx.restore();
    } else {
      ctx.drawImage(img, wx - anchorX, wy - anchorY, drawW, drawH);
    }
  }

  // Softened meadow tile cache + 3D painted tree sprite resolver
  const softMeadowTileCache = new Map();

  function getSoftMeadowCanvas(tileId) {
    const cacheKey = `${state.activeSkinId}:${state.timeMode}:${tileId}`;
    if (softMeadowTileCache.has(cacheKey)) return softMeadowTileCache.get(cacheKey);
    const src = getTerrainCanvas(tileId);
    if (!src) return null;
    const c = document.createElement('canvas');
    c.width = 256;
    c.height = 128;
    const cctx = c.getContext('2d');
    if (!cctx) return src;
    cctx.save();
    // Soften high-frequency grass speckle into a calm watercolor glaze
    cctx.filter = 'blur(2.6px) saturate(0.76) contrast(0.78)';
    cctx.drawImage(src, 0, 0, 256, 128);
    cctx.restore();
    softMeadowTileCache.set(cacheKey, c);
    return c;
  }

  function getTreeSpriteCanvas(species) {
    const base = state.treeSpritesImg[species] || null;
    if (!base) return null;
    if (state.timeMode === 'golden') {
      if (!state.treeSpritesTinted.golden[species]) {
        state.treeSpritesTinted.golden[species] = bakeTintedVariant(base, 'golden', false);
      }
      return state.treeSpritesTinted.golden[species];
    }
    if (state.timeMode === 'night') {
      if (!state.treeSpritesTinted.night[species]) {
        state.treeSpritesTinted.night[species] = bakeTintedVariant(base, 'night', false);
      }
      return state.treeSpritesTinted.night[species];
    }
    return base;
  }

  function getBiomeSpriteCanvas(spriteId) {
    const base = state.biomeSpritesImg[spriteId] || null;
    if (!base) return null;
    const spec = BIOME_SPRITE_BY_ID[spriteId];
    const isTerrain = spec ? !!spec.isTerrain : true;
    if (state.timeMode === 'golden') {
      if (!state.biomeSpritesTinted.golden[spriteId]) {
        state.biomeSpritesTinted.golden[spriteId] = bakeTintedVariant(base, 'golden', isTerrain);
      }
      return state.biomeSpritesTinted.golden[spriteId];
    }
    if (state.timeMode === 'night') {
      if (!state.biomeSpritesTinted.night[spriteId]) {
        state.biomeSpritesTinted.night[spriteId] = bakeTintedVariant(base, 'night', isTerrain);
      }
      return state.biomeSpritesTinted.night[spriteId];
    }
    return base;
  }

  function drawBiomeSpriteOn(target, spriteId, wx, wy, scale, flipX, alpha, shadowScale, pal) {
    const img = getBiomeSpriteCanvas(spriteId);
    const spec = BIOME_SPRITE_BY_ID[spriteId];
    if (!img || !spec) return false;
    const drawW = spec.baseW * scale;
    const ratio = (img.naturalHeight || img.height) / Math.max(1, img.naturalWidth || img.width);
    const drawH = drawW * ratio;
    const ax = drawW * spec.anchorX;
    const ay = drawH * spec.anchorY;

    if (shadowScale > 0) {
      const shRx = drawW * shadowScale;
      const shRy = shRx * 0.42;
      const shAlpha = (pal ? pal.shadowAlpha : 0.22) * (spec.isTerrain ? 0.34 : 0.48);
      target.save();
      target.translate(wx + (spec.isTerrain ? 2.5 : 5.5), wy + (spec.isTerrain ? 1.5 : 3.2));
      target.scale(1, shRy / Math.max(1, shRx));
      const shGrad = target.createRadialGradient(0, 0, shRx * 0.08, 0, 0, shRx);
      shGrad.addColorStop(0, `rgba(24, 32, 20, ${shAlpha.toFixed(3)})`);
      shGrad.addColorStop(0.58, `rgba(24, 32, 20, ${(shAlpha * 0.42).toFixed(3)})`);
      shGrad.addColorStop(1, 'rgba(24, 32, 20, 0)');
      target.fillStyle = shGrad;
      target.beginPath();
      target.arc(0, 0, shRx, 0, Math.PI * 2);
      target.fill();
      target.restore();
    }

    target.save();
    if (alpha < 0.995) target.globalAlpha = alpha;
    if (flipX) {
      target.translate(wx, wy);
      target.scale(-1, 1);
      target.drawImage(img, -ax, -ay, drawW, drawH);
    } else {
      target.drawImage(img, wx - ax, wy - ay, drawW, drawH);
    }
    target.restore();
    return true;
  }

  function drawBiomeProp(item, pal, timeSec) {
    if (state.bgTheme === 'city-grid') return;
    const ok = drawBiomeSpriteOn(
      ctx,
      item.spriteId,
      item.wx,
      item.wy,
      item.scale || 1.0,
      !!item.flipX,
      item.alpha != null ? item.alpha : 1.0,
      item.shadowScale != null ? item.shadowScale : 0.36,
      pal
    );
    if (!ok) return;

    // Warm living amber lantern halo on Roman courtyard bollard in Golden Hour & Night
    if (item.spriteId === 'roman_low_wall_lantern' && (state.timeMode === 'night' || state.timeMode === 'golden')) {
      const spec = BIOME_SPRITE_BY_ID[item.spriteId];
      const drawW = spec.baseW * (item.scale || 1.0);
      const pulse = 0.90 + 0.10 * Math.sin(timeSec * 2.2 + (item.seed || 0) * 11.0);
      const lx = item.wx + (item.flipX ? -drawW * 0.25 : drawW * 0.25);
      const ly = item.wy - drawW * 0.56;
      const rad = (state.timeMode === 'night' ? 38 : 24) * (item.scale || 1.0) * pulse;
      const peakA = (state.timeMode === 'night' ? 0.44 : 0.22) * pulse;
      ctx.save();
      const lg = ctx.createRadialGradient(lx, ly, 1.5, lx, ly, rad);
      lg.addColorStop(0, `rgba(255, 224, 146, ${peakA.toFixed(3)})`);
      lg.addColorStop(0.42, `rgba(244, 178, 86, ${(peakA * 0.42).toFixed(3)})`);
      lg.addColorStop(1, 'rgba(244, 168, 72, 0)');
      ctx.fillStyle = lg;
      ctx.beginPath();
      ctx.arc(lx, ly, rad, 0, Math.PI * 2);
      ctx.fill();
      ctx.restore();
    }
  }

  function drawGroveProp(wx, wy, groveId, seed, _flipX, pal, timeSec, scaleMul = 1.0) {
    if (state.bgTheme === 'city-grid') return;
    const species = BOTANICAL_SPECIES.includes(groveId) ? groveId : 'tree_stone_pine';
    const img = getTreeSpriteCanvas(species);
    if (!img) return;
    const sc = (1.36 + seed * 0.34) * (scaleMul || 1.0);
    const drawW = TILE_W * 1.12 * sc;
    const drawH = drawW * ((img.naturalHeight || img.height) / Math.max(1, img.naturalWidth || img.width));
    const anchorX = drawW * 0.5;
    const anchorY = drawH * 0.895;
    const sway = Math.sin(timeSec * 0.72 + seed * 14.0) * 0.40;

    // Soft feathered directional cast shadow (shifted lower-right to match upper-left sun)
    const shRx = drawW * 0.30;
    const shRy = drawW * 0.12;
    const shCx = wx + 8;
    const shCy = wy + 4;
    const shAlpha = pal.shadowAlpha * 0.24;
    ctx.save();
    ctx.translate(shCx, shCy);
    ctx.scale(1, shRy / Math.max(1, shRx));
    const shGrad = ctx.createRadialGradient(0, 0, shRx * 0.08, 0, 0, shRx);
    shGrad.addColorStop(0, `rgba(26, 34, 22, ${shAlpha.toFixed(3)})`);
    shGrad.addColorStop(0.55, `rgba(26, 34, 22, ${(shAlpha * 0.45).toFixed(3)})`);
    shGrad.addColorStop(1, 'rgba(26, 34, 22, 0)');
    ctx.fillStyle = shGrad;
    ctx.beginPath();
    ctx.arc(0, 0, shRx, 0, Math.PI * 2);
    ctx.fill();
    ctx.restore();

    const loadedAt = (state.treeSpritesLoadedAt && state.treeSpritesLoadedAt[species]) || 0;
    const fadeAlpha = loadedAt > 0 ? Math.min(1, Math.max(0.08, (performance.now() - loadedAt) / 180)) : 1;
    if (fadeAlpha < 0.995) {
      ctx.save();
      ctx.globalAlpha = fadeAlpha;
      ctx.drawImage(img, wx + sway - anchorX, wy - anchorY, drawW, drawH);
      ctx.restore();
    } else {
      ctx.drawImage(img, wx + sway - anchorX, wy - anchorY, drawW, drawH);
    }
  }

  function drawGrandPiazzaFountain(pal, timeSec) {
    const c = isoToWorld(0, 0, 0.25);
    const isKyoto = state.activeSkinId === 'kyoto-garden';
    const plazaImg = getTerrainCanvas('plaza');
    if (plazaImg) {
      const pw = TILE_W * 2.75;
      const ph = TILE_H * 2.75;
      ctx.drawImage(plazaImg, c.x - pw * 0.5, c.y - ph * 0.5, pw, ph);
    } else {
      drawIsoDiamond(c.x, c.y, HALF_W * 2.6, HALF_H * 2.6);
      ctx.fillStyle = rgbStr(pal.plazaTop);
      ctx.fill();
    }
    drawIsoDiamond(c.x, c.y, HALF_W * 2.6, HALF_H * 2.6);
    ctx.strokeStyle = pal.parcelStroke;
    ctx.lineWidth = 1.6;
    ctx.stroke();

    const waterImg = getTerrainCanvas('water');
    if (waterImg) {
      const ww = TILE_W * 1.5;
      const wh = TILE_H * 1.5;
      ctx.drawImage(waterImg, c.x - ww * 0.5, c.y - wh * 0.5, ww, wh);
    } else {
      drawIsoDiamond(c.x, c.y, HALF_W * 1.45, HALF_H * 1.45);
      ctx.fillStyle = rgbStr(pal.waterBright);
      ctx.fill();
    }

    const pulse = (timeSec * 0.7) % 1;
    ctx.strokeStyle = `rgba(255, 250, 232, ${(1 - pulse) * 0.55})`;
    ctx.lineWidth = 1.4;
    ctx.beginPath();
    ctx.ellipse(c.x, c.y, 12 + pulse * 26, 6 + pulse * 13, 0, 0, Math.PI * 2);
    ctx.stroke();

    if (isKyoto) {
      // Kyoto carved granite stone lantern (toro) in koi reflection basin
      ctx.fillStyle = '#7c7b72';
      ctx.beginPath();
      ctx.ellipse(c.x, c.y - 1, 10, 5, 0, 0, Math.PI * 2);
      ctx.fill();
      ctx.fillStyle = '#9b988d';
      ctx.fillRect(c.x - 3.5, c.y - 18, 7, 16);
      ctx.fillStyle = '#f8d27c';
      ctx.fillRect(c.x - 4.5, c.y - 24, 9, 6);
      ctx.fillStyle = '#6f6e66';
      ctx.beginPath();
      ctx.moveTo(c.x, c.y - 31);
      ctx.lineTo(c.x + 11, c.y - 23);
      ctx.lineTo(c.x - 11, c.y - 23);
      ctx.closePath();
      ctx.fill();
    } else {
      ctx.fillStyle = '#c8943c';
      ctx.beginPath();
      ctx.ellipse(c.x, c.y - 2, 9, 4.5, 0, 0, Math.PI * 2);
      ctx.fill();
      ctx.strokeStyle = '#f6d68a';
      ctx.lineWidth = 2;
      ctx.beginPath();
      ctx.moveTo(c.x, c.y - 2);
      ctx.lineTo(c.x, c.y - 24);
      ctx.stroke();
    }

    const g = ctx.createRadialGradient(c.x, c.y - 24, 1, c.x, c.y - 24, 18 + pal.lanternGlow * 22);
    g.addColorStop(0, isKyoto ? 'rgba(255, 224, 152, 0.96)' : 'rgba(255, 240, 186, 0.95)');
    g.addColorStop(0.45, isKyoto ? 'rgba(226, 128, 62, 0.48)' : 'rgba(232, 176, 74, 0.48)');
    g.addColorStop(1, 'rgba(232, 176, 74, 0)');
    ctx.fillStyle = g;
    ctx.beginPath();
    ctx.arc(c.x, c.y - 24, 18 + pal.lanternGlow * 22, 0, Math.PI * 2);
    ctx.fill();
  }

  function drawParcelOutline(gx, gy, elev, label, isHovered, isSelected, pal) {
    const c = isoToWorld(gx, gy, elev);
    const parcelImg = getTerrainCanvas('parcel_survey');
    if (parcelImg) {
      const meta = state.terrainMeta.parcel_survey || { width: 256, height: 160, anchorRatioX: 0.5, anchorRatioY: 0.575 };
      const drawW = TILE_W * 2.85;
      const drawH = drawW * (meta.height / meta.width);
      const ax = drawW * (meta.anchorRatioX || 0.5);
      const ay = drawH * (meta.anchorRatioY || 0.575);
      ctx.save();
      ctx.globalAlpha = isSelected || isHovered ? 0.98 : 0.88;
      ctx.drawImage(parcelImg, c.x - ax, c.y - ay, drawW, drawH);
      ctx.restore();
    }

    const hw = HALF_W * 2.7;
    const hh = HALF_H * 2.7;
    if (isSelected || isHovered || !parcelImg) {
      drawIsoDiamond(c.x, c.y, hw, hh);
      ctx.fillStyle = isSelected
        ? 'rgba(226, 152, 54, 0.24)'
        : isHovered
          ? 'rgba(226, 152, 54, 0.16)'
          : pal.parcelFill;
      ctx.fill();

      ctx.save();
      ctx.setLineDash([6, 4]);
      ctx.strokeStyle = isSelected || isHovered ? '#e39b36' : pal.parcelStroke;
      ctx.lineWidth = isSelected || isHovered ? 2.2 : 1.3;
      ctx.stroke();
      ctx.restore();
    }

    if ((label && state.zoom > 0.48) || isHovered || isSelected) {
      const txt = label || `Open Parcel (${gx}, ${gy})`;
      ctx.font = '600 10.5px ui-monospace, SFMono-Regular, Menlo, monospace';
      ctx.textAlign = 'center';
      ctx.fillStyle = state.timeMode === 'night' ? '#8ce9da' : '#4f3715';
      ctx.fillText(txt, c.x, c.y + 4);
    }
  }

  function getBuildingRenderScale(entry) {
    const base = Math.min((entry && entry.scale) || 1.0, 1.12);
    if (state.vw <= 768) {
      // Mobile: bold, chunky, effortless-to-tap landmarks (~1.45x)
      return base * 1.45;
    }
    if (state.viewMode === 'leads' || (entry && (entry.isLeadEstate || entry.isHero))) {
      // Desktop Leads: grand, sculptural estate presence (~1.15x)
      return base * 1.15;
    }
    return base;
  }

  function drawBuilding(entry, pal, timeSec) {
    const spInfo = resolveEntrySpriteInfo(entry);
    const sp = spInfo.meta;
    const img = spInfo.img;
    const c = isoToWorld(entry.gx, entry.gy, entry.elevation || 0);
    const isSelected = state.selectedEntry && state.selectedEntry.id === entry.id;
    const isHovered = state.hoveredEntry && state.hoveredEntry.id === entry.id;
    const effScale = getBuildingRenderScale(entry);

    if (isSelected || isHovered || (state.altMode && entry.git && entry.git.isDirty)) {
      const pulse = 1 + Math.sin(timeSec * 4.5) * 0.03;
      drawIsoDiamond(c.x, c.y + 2, HALF_W * 2.95 * Math.min(effScale, 1.35) * pulse, HALF_H * 2.95 * Math.min(effScale, 1.35) * pulse);
      ctx.fillStyle = isSelected
        ? 'rgba(232, 162, 58, 0.28)'
        : isHovered
          ? 'rgba(232, 162, 58, 0.16)'
          : 'rgba(244, 168, 42, 0.14)';
      ctx.fill();
      ctx.strokeStyle = isSelected ? '#e89c32' : (isHovered ? 'rgba(232, 156, 50, 0.85)' : 'rgba(244, 168, 42, 0.72)');
      ctx.lineWidth = isSelected ? 2.8 : 1.6;
      ctx.stroke();
    }

    ctx.fillStyle = `rgba(20, 24, 16, ${pal.shadowAlpha})`;
    ctx.beginPath();
    ctx.ellipse(c.x + 7, c.y + 8, 72 * effScale, 36 * effScale, 0, 0, Math.PI * 2);
    ctx.fill();

    if (img && sp) {
      const drawW = (sp.width / 512) * 164 * effScale;
      const scaleFactor = drawW / sp.width;
      const drawH = sp.height * scaleFactor;
      const pivotX = sp.bottomTipX * scaleFactor;
      const pivotY = (sp.bottomTipY - sp.width * 0.245) * scaleFactor;
      const dx = c.x - pivotX;
      const dy = c.y - pivotY;
      const lift = isHovered ? -3 : (isSelected ? -2 : 0);

      // Smooth progressive fade-in over 220ms as each WebP sprite decodes
      const loadedAt = (state.spritesLoadedAt && state.spritesLoadedAt[spInfo.id]) || 0;
      const fadeAlpha = loadedAt > 0 ? Math.min(1, Math.max(0.08, (performance.now() - loadedAt) / 220)) : 1;
      if (fadeAlpha < 0.995) {
        drawIsoDiamond(c.x, c.y + 1, HALF_W * 1.95 * Math.min(effScale, 1.3), HALF_H * 1.95 * Math.min(effScale, 1.3));
        ctx.fillStyle = rgbStr(pal.plazaTop);
        ctx.fill();
        ctx.save();
        ctx.globalAlpha = fadeAlpha;
        ctx.drawImage(img, dx, dy + lift, drawW, drawH);
        ctx.restore();
      } else {
        ctx.drawImage(img, dx, dy + lift, drawW, drawH);
      }

      if (pal.lanternGlow > 0.15) {
        const glowR = (entry.isHero ? 74 : 50) * effScale;
        const gyOff = -drawH * 0.24 + lift;
        ctx.save();
        ctx.globalCompositeOperation = 'lighter';
        const grad = ctx.createRadialGradient(c.x, c.y + gyOff, 2, c.x, c.y + gyOff, glowR);
        const alpha = pal.lanternGlow * (entry.isHero ? 0.44 : 0.30);
        grad.addColorStop(0, `rgba(255, 214, 128, ${alpha.toFixed(3)})`);
        grad.addColorStop(0.50, `rgba(244, 156, 66, ${(alpha * 0.46).toFixed(3)})`);
        grad.addColorStop(1, 'rgba(244, 156, 66, 0)');
        ctx.fillStyle = grad;
        ctx.beginPath();
        ctx.arc(c.x, c.y + gyOff, glowR, 0, Math.PI * 2);
        ctx.fill();

        // Warm amber plaza lantern pool at building base during Night
        if (state.timeMode === 'night') {
          const baseGrad = ctx.createRadialGradient(c.x, c.y + 6, 4, c.x, c.y + 6, 76 * effScale);
          baseGrad.addColorStop(0, 'rgba(255, 196, 98, 0.26)');
          baseGrad.addColorStop(0.55, 'rgba(230, 146, 56, 0.10)');
          baseGrad.addColorStop(1, 'rgba(230, 146, 56, 0)');
          ctx.fillStyle = baseGrad;
          ctx.beginPath();
          ctx.ellipse(c.x, c.y + 6, 76 * effScale, 38 * effScale, 0, 0, Math.PI * 2);
          ctx.fill();
        }
        ctx.restore();
      }

      if (entry.git && entry.git.isDirty) {
        const by = dy - 8 + Math.sin(timeSec * 3.8 + entry.gx) * 2.5;
        ctx.fillStyle = 'rgba(244, 168, 42, 0.28)';
        ctx.beginPath();
        ctx.arc(c.x, by, 10, 0, Math.PI * 2);
        ctx.fill();
        ctx.fillStyle = '#f4a82a';
        ctx.beginPath();
        ctx.arc(c.x, by, 4.5, 0, Math.PI * 2);
        ctx.fill();
      }

      if (entry.isCustomPreview) {
        const by = dy - 10;
        ctx.fillStyle = '#267d52';
        ctx.beginPath();
        ctx.arc(c.x, by, 4.5, 0, Math.PI * 2);
        ctx.fill();
      }
    } else {
      // Immediate architectural plinth footprint while WebP sprite streams in
      const fScale = Math.min(effScale, 1.3);
      drawTileBlock(c.x, c.y + 2, rgbStr(pal.plazaTop), rgbStr(pal.plazaEdgeL), rgbStr(pal.plazaEdgeR), 10 * fScale);
      drawIsoDiamond(c.x, c.y - 4 * fScale, HALF_W * 1.55 * fScale, HALF_H * 1.55 * fScale);
      ctx.fillStyle = state.timeMode === 'night' ? 'rgba(130, 168, 198, 0.35)' : 'rgba(248, 240, 224, 0.72)';
      ctx.fill();
      ctx.strokeStyle = pal.parcelStroke;
      ctx.lineWidth = 1.2;
      ctx.stroke();
    }
  }

  function drawAqueductLinks(pal, timeSec) {
    if (!state.showParcels && !state.altMode && !state.selectedEntry && !state.hoveredEntry) return;
    const focusId = (state.selectedEntry && state.selectedEntry.id)
      || (state.hoveredEntry && state.hoveredEntry.id)
      || null;

    for (let i = 0; i < state.aqueducts.length; i++) {
      const aq = state.aqueducts[i];
      const isFocused = focusId && (aq.from.id === focusId || aq.to.id === focusId);
      const p1 = isoToWorld(aq.from.gx, aq.from.gy, aq.from.elevation || 0);
      const p2 = isoToWorld(aq.to.gx, aq.to.gy, aq.to.elevation || 0);
      const mx = (p1.x + p2.x) * 0.5;
      const my = (p1.y + p2.y) * 0.5 - 48 - Math.hypot(p2.x - p1.x, p2.y - p1.y) * 0.06;

      ctx.save();
      ctx.beginPath();
      ctx.moveTo(p1.x, p1.y - 26);
      ctx.quadraticCurveTo(mx, my, p2.x, p2.y - 26);

      ctx.strokeStyle = pal.aqueductGlow;
      ctx.lineWidth = (isFocused || state.altMode) ? 5.5 : 3.0;
      ctx.globalAlpha = isFocused ? 0.88 : (state.altMode ? 0.72 : (focusId ? 0.22 : 0.42));
      ctx.stroke();

      ctx.strokeStyle = pal.aqueductCore;
      ctx.lineWidth = (isFocused || state.altMode) ? 2.2 : 1.15;
      ctx.setLineDash([7, 5]);
      ctx.lineDashOffset = -timeSec * 22;
      ctx.globalAlpha = isFocused ? 0.96 : (state.altMode ? 0.88 : (focusId ? 0.28 : 0.62));
      ctx.stroke();

      if (state.altMode && aq.label) {
        const lx = 0.25 * p1.x + 0.5 * mx + 0.25 * p2.x;
        const ly = 0.25 * (p1.y - 26) + 0.5 * my + 0.25 * (p2.y - 26);
        ctx.setLineDash([]);
        ctx.font = '700 9.5px ui-monospace, SFMono-Regular, Menlo, monospace';
        const tw = ctx.measureText(aq.label).width;
        ctx.fillStyle = state.timeMode === 'night' ? 'rgba(14, 22, 32, 0.88)' : 'rgba(250, 246, 238, 0.92)';
        ctx.beginPath();
        ctx.roundRect(lx - tw * 0.5 - 6, ly - 8, tw + 12, 16, 999);
        ctx.fill();
        ctx.strokeStyle = pal.aqueductCore;
        ctx.lineWidth = 1;
        ctx.stroke();
        ctx.fillStyle = state.timeMode === 'night' ? '#f2efe6' : '#2a2016';
        ctx.textAlign = 'center';
        ctx.textBaseline = 'middle';
        ctx.fillText(aq.label, lx, ly + 0.5);
      }
      ctx.restore();
    }

    for (const orb of state.pandoOrbs) {
      const aq = state.aqueducts[orb.aqIdx];
      if (!aq) continue;
      const p1 = isoToWorld(aq.from.gx, aq.from.gy, aq.from.elevation || 0);
      const p2 = isoToWorld(aq.to.gx, aq.to.gy, aq.to.elevation || 0);
      const mx = (p1.x + p2.x) * 0.5;
      const my = (p1.y + p2.y) * 0.5 - 48 - Math.hypot(p2.x - p1.x, p2.y - p1.y) * 0.06;

      const t = orb.dir > 0 ? orb.t : 1 - orb.t;
      const it = 1 - t;
      const ox = it * it * p1.x + 2 * it * t * mx + t * t * p2.x;
      const oy = it * it * (p1.y - 26) + 2 * it * t * my + t * t * (p2.y - 26);

      const g = ctx.createRadialGradient(ox, oy, 1, ox, oy, 10);
      g.addColorStop(0, '#fff7d6');
      g.addColorStop(0.45, pal.aqueductCore);
      g.addColorStop(1, 'rgba(240, 180, 72, 0)');
      ctx.fillStyle = g;
      ctx.beginPath();
      ctx.arc(ox, oy, 10, 0, Math.PI * 2);
      ctx.fill();
    }
  }

  function drawCouriersAndSkiffs(pal, timeSec) {
    for (const cr of state.couriers) {
      let gx, gy;
      if (cr.t < 0.5) {
        const u = cr.t * 2;
        gx = lerp(cr.fromGx, cr.toGx, u);
        gy = cr.fromGy;
      } else {
        const u = (cr.t - 0.5) * 2;
        gx = cr.toGx;
        gy = lerp(cr.fromGy, cr.toGy, u);
      }
      const p = isoToWorld(gx, gy, 0.1);
      const bob = Math.abs(Math.sin(timeSec * 8 + cr.idx)) * 2;

      ctx.fillStyle = `rgba(20, 24, 18, ${pal.shadowAlpha})`;
      ctx.beginPath();
      ctx.ellipse(p.x, p.y + 1, 4.2, 2.1, 0, 0, Math.PI * 2);
      ctx.fill();

      ctx.fillStyle = state.timeMode === 'night' ? cr.nightColor : cr.color;
      ctx.beginPath();
      ctx.arc(p.x, p.y - 4 - bob, 3.2, 0, Math.PI * 2);
      ctx.fill();

      ctx.fillStyle = '#fff5d1';
      ctx.beginPath();
      ctx.arc(p.x, p.y - 7.5 - bob, 1.8, 0, Math.PI * 2);
      ctx.fill();
    }

    for (const sk of state.skiffs) {
      const wx = sk.cx + Math.cos(sk.angle) * sk.radiusX;
      const wy = sk.cy + Math.sin(sk.angle) * sk.radiusY;
      const vx = -Math.sin(sk.angle) * sk.radiusX * sk.speed;
      const vy = Math.cos(sk.angle) * sk.radiusY * sk.speed;
      const heading = Math.atan2(vy, vx);
      const hover = Math.sin(timeSec * 2.2 + sk.angle * 3) * 3;

      ctx.fillStyle = `rgba(24, 30, 22, ${pal.shadowAlpha * 0.55})`;
      ctx.beginPath();
      ctx.ellipse(wx, wy + 18, 12, 5, 0, 0, Math.PI * 2);
      ctx.fill();

      ctx.save();
      ctx.translate(wx, wy - sk.alt + hover);
      ctx.rotate(heading);

      ctx.strokeStyle = state.timeMode === 'night' ? 'rgba(74, 230, 206, 0.25)' : 'rgba(255, 248, 225, 0.38)';
      ctx.lineWidth = 2;
      ctx.beginPath();
      ctx.moveTo(-10, 0);
      ctx.lineTo(-34, 0);
      ctx.stroke();

      ctx.fillStyle = '#d9a44e';
      ctx.beginPath();
      ctx.moveTo(11, 0);
      ctx.lineTo(-4, -4.5);
      ctx.lineTo(-9, 0);
      ctx.lineTo(-4, 4.5);
      ctx.closePath();
      ctx.fill();

      ctx.fillStyle = 'rgba(255, 242, 204, 0.85)';
      ctx.beginPath();
      ctx.moveTo(2, -3);
      ctx.lineTo(-5, -10);
      ctx.lineTo(-7, -3);
      ctx.closePath();
      ctx.fill();
      ctx.beginPath();
      ctx.moveTo(2, 3);
      ctx.lineTo(-5, 10);
      ctx.lineTo(-7, 3);
      ctx.closePath();
      ctx.fill();

      ctx.fillStyle = state.timeMode === 'night' ? '#7ef7e6' : '#fff8e2';
      ctx.beginPath();
      ctx.arc(2, 0, 2.3, 0, Math.PI * 2);
      ctx.fill();
      ctx.restore();
    }

    if (pal.lanternGlow > 0.45) {
      ctx.save();
      ctx.globalCompositeOperation = 'lighter';
      for (const ff of state.fireflies) {
        const fx = ff.wx + Math.sin(timeSec * ff.speed + ff.phase) * 18;
        const fy = ff.wy + Math.cos(timeSec * ff.speed * 0.8 + ff.phase) * 10;
        const a = (0.35 + 0.65 * Math.sin(timeSec * 2.8 + ff.phase) ** 2) * (pal.lanternGlow - 0.35);
        ctx.fillStyle = `rgba(255, 228, 138, ${a.toFixed(3)})`;
        ctx.beginPath();
        ctx.arc(fx, fy, 2.3, 0, Math.PI * 2);
        ctx.fill();
      }
      ctx.restore();
    }

    // Sparse gentle drifting autumn red maple leaves (Treescape mode only)
    if (state.bgTheme === 'treescape' && state.autumnLeaves && state.autumnLeaves.length) {
      const leafAlpha = state.timeMode === 'night' ? 0.34 : 0.66;
      ctx.save();
      ctx.globalAlpha = leafAlpha;
      for (const lf of state.autumnLeaves) {
        const swayX = Math.sin(timeSec * 1.15 + lf.phase) * 10;
        const swayY = Math.cos(timeSec * 0.85 + lf.phase) * 5;
        const lx = lf.wx + swayX;
        const ly = lf.wy + swayY;
        const sx = (lx - state.camX) * state.zoom + state.vw * 0.5;
        const sy = (ly - state.camY) * state.zoom + state.vh * 0.5;
        if (sx < -30 || sx > state.vw + 30 || sy < -30 || sy > state.vh + 30) continue;

        const r = lf.size;
        const rot = lf.phase + timeSec * lf.spin;
        const tilt = 0.55 + 0.45 * Math.abs(Math.cos(timeSec * 1.4 + lf.phase));
        ctx.save();
        ctx.translate(lx, ly);
        ctx.rotate(rot);
        ctx.scale(1, tilt);
        ctx.fillStyle = lf.color;
        ctx.beginPath();
        ctx.moveTo(0, -r * 1.15);
        ctx.lineTo(r * 0.42, -r * 0.35);
        ctx.lineTo(r * 1.15, -r * 0.20);
        ctx.lineTo(r * 0.52, r * 0.25);
        ctx.lineTo(r * 0.72, r * 0.95);
        ctx.lineTo(0, r * 0.52);
        ctx.lineTo(-r * 0.72, r * 0.95);
        ctx.lineTo(-r * 0.52, r * 0.25);
        ctx.lineTo(-r * 1.15, -r * 0.20);
        ctx.lineTo(-r * 0.42, -r * 0.35);
        ctx.closePath();
        ctx.fill();
        ctx.restore();
      }
      ctx.restore();
    }
  }

  function getEntryTelemetrySummary(entry) {
    const cached = state.sessionsCache.get(entry.id);
    const sessions = (cached && Array.isArray(cached.sessions))
      ? cached.sessions
      : buildStaticFallbackSessions(entry);
    const sessCount = Math.max(sessions.length, Number(entry.sessionCount || 0));
    const warmth = computeEntryCacheWarmth(sessions);
    const git = entry.git || {};
    const parts = [];
    if (git.isGitRepo) {
      parts.push(git.branch || 'main');
      if (git.isDirty) parts.push(`*${git.dirtyCount || git.dirtyRepoCount || 1}`);
    } else {
      parts.push('dir');
    }
    if (sessCount > 0) parts.push(`${sessCount}s`);
    parts.push(warmth.short);
    return { text: parts.join(' · '), warmth, sessCount };
  }

  function drawLabelsLOD(pal) {
    const placedBoxes = [];
    const safeTop = state.vw <= 980 ? 114 : 68;
    const safeBot = state.vh - 82;
    const safeRight = (state.selectedEntry || state.selectedParcel) && state.vw > 980 ? state.vw - 424 : state.vw - 16;

    function canPlace(x, y, w, h) {
      const l = x - w * 0.5;
      const r = x + w * 0.5;
      const t = y - h * 0.5;
      const b = y + h * 0.5;
      if (l < 12 || r > safeRight || t < safeTop || b > safeBot) return false;
      for (const bx of placedBoxes) {
        if (l < bx.r + 5 && r > bx.l - 5 && t < bx.b + 4 && b > bx.t - 4) return false;
      }
      placedBoxes.push({ l, r, t, b });
      return true;
    }

    function drawPillLabel(sx, sy, text, dotColor, isHero, isHighlight, subText, telemetryInfo) {
      ctx.font = (isHero || isHighlight ? '700 ' : '600 ') + (isHero ? '11.5px ' : '10.5px ') + 'system-ui, -apple-system, sans-serif';
      const tw = ctx.measureText(text).width;
      const sw = subText ? ctx.measureText(subText).width + 8 : 0;
      const padX = dotColor ? 18 : 10;
      let w = tw + sw + padX + 8;
      const hasTel = !!(state.altMode && telemetryInfo && telemetryInfo.text);
      let telW = 0;
      if (hasTel) {
        ctx.font = '700 9.5px ui-monospace, SFMono-Regular, Menlo, monospace';
        telW = ctx.measureText(telemetryInfo.text).width + 18;
        w = Math.max(w, telW);
      }
      const h = hasTel ? (isHero ? 36 : 33) : (isHero ? 23 : 20);

      if (!isHighlight && !canPlace(sx, sy, w, h)) return false;
      if (isHighlight) placedBoxes.push({ l: sx - w * 0.5, r: sx + w * 0.5, t: sy - h * 0.5, b: sy + h * 0.5 });

      const x = sx - w * 0.5;
      const y = sy - h * 0.5;
      ctx.beginPath();
      ctx.roundRect(x, y, w, h, hasTel ? 10 : 999);
      ctx.fillStyle = isHighlight
        ? (state.timeMode === 'night' ? '#e4b55b' : '#1d2621')
        : pal.labelBg;
      ctx.fill();
      ctx.strokeStyle = isHighlight ? '#e4b55b' : (hasTel ? (telemetryInfo.warmth.color || pal.labelBorder) : pal.labelBorder);
      ctx.lineWidth = isHighlight || hasTel ? 1.4 : 1;
      ctx.stroke();

      const row1Y = hasTel ? (y + 11.5) : sy;
      let tx = x + 9;
      if (dotColor) {
        ctx.fillStyle = dotColor;
        ctx.beginPath();
        ctx.arc(x + 11, row1Y, 3.3, 0, Math.PI * 2);
        ctx.fill();
        tx = x + 19;
      }

      ctx.textAlign = 'left';
      ctx.textBaseline = 'middle';
      if (subText) {
        ctx.font = '700 10px ui-monospace, SFMono-Regular, Menlo, monospace';
        ctx.fillStyle = isHighlight
          ? (state.timeMode === 'night' ? '#131d29' : '#f3cf82')
          : '#b58134';
        ctx.fillText(subText, tx, row1Y + 0.5);
        tx += sw;
      }

      ctx.font = (isHero || isHighlight ? '700 ' : '600 ') + (isHero ? '11.5px ' : '10.5px ') + 'system-ui, -apple-system, sans-serif';
      ctx.fillStyle = isHighlight
        ? (state.timeMode === 'night' ? '#131d29' : '#fffaf2')
        : pal.labelText;
      ctx.fillText(text, tx, row1Y + 0.5);

      if (hasTel) {
        const row2Y = y + h - 9;
        ctx.fillStyle = telemetryInfo.warmth.color || '#60707a';
        ctx.beginPath();
        ctx.arc(x + 11, row2Y, 2.7, 0, Math.PI * 2);
        ctx.fill();
        ctx.font = '700 9.5px ui-monospace, SFMono-Regular, Menlo, monospace';
        ctx.fillStyle = isHighlight
          ? (state.timeMode === 'night' ? '#1e2c3b' : '#f3d8a0')
          : (state.timeMode === 'night' ? '#a5bcc9' : '#55615a');
        ctx.fillText(telemetryInfo.text, x + 18, row2Y + 0.5);
      }
      return true;
    }

    const priority = [];
    if (state.selectedEntry) priority.push(state.selectedEntry);
    if (state.hoveredEntry && (!state.selectedEntry || state.hoveredEntry.id !== state.selectedEntry.id)) {
      priority.push(state.hoveredEntry);
    }

    for (const e of priority) {
      const p = isoToWorld(e.gx, e.gy, e.elevation || 0);
      const rSc = getBuildingRenderScale(e);
      const sc = worldToScreen(p.x, p.y - 92 * rSc);
      const dot = e.git && e.git.isGitRepo ? (e.git.isDirty ? '#f4a82a' : '#2fb370') : '#8d9b94';
      const tel = state.altMode ? getEntryTelemetrySummary(e) : null;
      drawPillLabel(sc.x, sc.y, e.name, dot, true, true, e.hasJd ? e.jdId : null, tel);
    }

    // Building Labels Law: Building names ALWAYS stay visible by default!
    // Place building labels BEFORE quarter banners so building names never lose priority.
    const allBuilt = [...state.entries, ...state.customParcels];
    const candidates = allBuilt.slice().sort((a, b) => {
      const aPri = (a.isHero ? 4 : 0) + (a.git && a.git.isDirty ? 2 : 0) + (a.isCustomPreview ? 1 : 0);
      const bPri = (b.isHero ? 4 : 0) + (b.git && b.git.isDirty ? 2 : 0) + (b.isCustomPreview ? 1 : 0);
      return bPri - aPri;
    });

    for (const e of candidates) {
      if (state.selectedEntry && e.id === state.selectedEntry.id) continue;
      if (state.hoveredEntry && e.id === state.hoveredEntry.id) continue;
      const p = isoToWorld(e.gx, e.gy, e.elevation || 0);
      const rSc = getBuildingRenderScale(e);
      const labelLift = state.vw <= 768 ? 68 * rSc : 82 * rSc;
      const sc = worldToScreen(p.x, p.y - labelLift);
      if (sc.x < -80 || sc.x > state.vw + 80 || sc.y < -40 || sc.y > state.vh + 40) continue;
      const dot = e.git && e.git.isGitRepo ? (e.git.isDirty ? '#f4a82a' : '#2fb370') : '#8d9b94';
      const showJd = (state.zoom >= 1.05 || state.altMode) && e.hasJd;
      const tel = state.altMode ? getEntryTelemetrySummary(e) : null;
      drawPillLabel(sc.x, sc.y, e.name, dot, !!e.isHero, false, showJd ? e.jdId : null, tel);
    }

    state.quarterBannerHitboxes = [];
    if (state.zoom < 1.15 && state.vw > 768 && state.quarters.length) {
      for (const q of state.quarters) {
        if (!state.entries.some(e => e.quarterId === q.id)) continue;
        const c = isoToWorld(q.center.gx, q.center.gy, 1);
        const sc = worldToScreen(c.x, c.y - 134);
        const txt = q.banner || q.name;
        ctx.font = '700 11px ui-monospace, SFMono-Regular, Menlo, monospace';
        const tw = ctx.measureText(txt).width;
        const w = tw + 26;
        const h = 24;
        if (!canPlace(sc.x, sc.y, w, h)) continue;

        const qCol = state.timeMode === 'night' ? q.nightColor : q.dayColor;
        ctx.beginPath();
        ctx.roundRect(sc.x - w * 0.5, sc.y - h * 0.5, w, h, 999);
        ctx.fillStyle = state.timeMode === 'night' ? 'rgba(14, 22, 34, 0.88)' : 'rgba(29, 38, 33, 0.86)';
        ctx.fill();
        ctx.strokeStyle = qCol;
        ctx.lineWidth = 1.6;
        ctx.stroke();

        ctx.fillStyle = qCol;
        ctx.beginPath();
        ctx.arc(sc.x - w * 0.5 + 11, sc.y, 4, 0, Math.PI * 2);
        ctx.fill();

        ctx.fillStyle = '#fcf9f2';
        ctx.textAlign = 'left';
        ctx.textBaseline = 'middle';
        ctx.fillText(txt, sc.x - w * 0.5 + 19, sc.y + 0.5);

        state.quarterBannerHitboxes.push({
          quarterId: q.id,
          l: sc.x - w * 0.5,
          r: sc.x + w * 0.5,
          t: sc.y - h * 0.5,
          b: sc.y + h * 0.5
        });
      }
    }
  }

  // =========================================================================
  // 9B. OFFSCREEN CACHED GROUND LAYER (TREESCAPE + CITY GRID DRAFTING PLATE)
  // =========================================================================
  const groundCache = {
    canvas: document.createElement('canvas'),
    ctx: null,
    key: '',
    camX: 0,
    camY: 0,
    zoom: 1,
    vw: 0,
    vh: 0,
    dpr: 1,
    pad: 220,
    props: [],
    riverGlints: [],
    parcels: []
  };

  function invalidateGroundCache() {
    groundCache.key = '';
  }

  function drawCityGridDraftingPlate(g, pal, minGx, maxGx, minGy, maxGy, cx, cy, zoom, padW, padH) {
    const isNight = state.timeMode === 'night';
    const isGolden = state.timeMode === 'golden';
    const bgCol = isNight ? '#141c26' : (isGolden ? '#efe7d9' : '#f1eee7');
    const blockFillA = isNight ? '#1a2431' : (isGolden ? '#e7decb' : '#e8e4da');
    const blockFillB = isNight ? '#1d2837' : (isGolden ? '#e3d9c5' : '#e4e0d5');
    const aveFill = isNight ? '#212d3d' : (isGolden ? '#f6f0e5' : '#f7f5f0');
    const padFill = isNight ? '#243245' : (isGolden ? '#fbf7ee' : '#faf8f3');
    const gridHair = isNight ? 'rgba(148, 174, 204, 0.13)' : 'rgba(68, 82, 98, 0.12)';
    const blockEdge = isNight ? 'rgba(164, 192, 222, 0.24)' : 'rgba(68, 82, 98, 0.22)';
    const dashCol = isNight ? 'rgba(130, 168, 202, 0.30)' : 'rgba(92, 108, 124, 0.24)';
    const crossCol = isNight ? 'rgba(154, 188, 220, 0.42)' : 'rgba(72, 88, 104, 0.36)';
    const tickCol = isNight ? 'rgba(154, 182, 210, 0.42)' : 'rgba(84, 98, 112, 0.46)';

    g.fillStyle = bgCol;
    g.fillRect(0, 0, padW, padH);

    g.save();
    g.translate(padW * 0.5, padH * 0.5);
    g.scale(zoom, zoom);
    g.translate(-cx, -cy);

    const drawDiamondOn = (target, wx, wy, hw, hh) => {
      target.beginPath();
      target.moveTo(wx, wy - hh);
      target.lineTo(wx + hw, wy);
      target.lineTo(wx, wy + hh);
      target.lineTo(wx - hw, wy);
      target.closePath();
    };

    const minSum = minGx + minGy;
    const maxSum = maxGx + maxGy;

    for (let s = minSum; s <= maxSum; s++) {
      const gxStart = Math.max(minGx, s - maxGy);
      const gxEnd = Math.min(maxGx, s - minGy);
      for (let gx = gxStart; gx <= gxEnd; gx++) {
        const gy = s - gx;
        const pos = isoToWorld(gx, gy, 0);
        const sx = (pos.x - cx) * zoom + padW * 0.5;
        const sy = (pos.y - cy) * zoom + padH * 0.5;
        if (sx < -120 || sx > padW + 120 || sy < -120 || sy > padH + 120) continue;

        const key = `${gx},${gy}`;
        const plaza = state.plazaTiles.get(key);
        const isAveX = ((gx % 4) + 4) % 4 === 0;
        const isAveY = ((gy % 4) + 4) % 4 === 0;
        const isMajorAve = isAveX || isAveY || isPiazzaCenter(gx, gy);

        drawDiamondOn(g, pos.x, pos.y, HALF_W + 0.55, HALF_H + 0.35);
        if (plaza) {
          g.fillStyle = padFill;
          g.fill();
          g.strokeStyle = blockEdge;
          g.lineWidth = 0.85;
          g.stroke();
          if (plaza.isCenter) {
            drawDiamondOn(g, pos.x, pos.y, HALF_W * 0.86, HALF_H * 0.86);
            g.strokeStyle = isNight ? plaza.nightColor : plaza.dayColor;
            g.globalAlpha = 0.42;
            g.lineWidth = 1.3;
            g.stroke();
            g.globalAlpha = 1;
          }
        } else if (isMajorAve) {
          g.fillStyle = aveFill;
          g.fill();
          g.strokeStyle = gridHair;
          g.lineWidth = 0.65;
          g.stroke();

          // Subtle dashed architectural centerline on avenues
          g.save();
          g.strokeStyle = dashCol;
          g.lineWidth = 0.85;
          g.setLineDash([4, 5]);
          g.beginPath();
          if (isAveX && !isAveY) {
            g.moveTo(pos.x - HALF_W * 0.46, pos.y + HALF_H * 0.46);
            g.lineTo(pos.x + HALF_W * 0.46, pos.y - HALF_H * 0.46);
          } else if (isAveY && !isAveX) {
            g.moveTo(pos.x - HALF_W * 0.46, pos.y - HALF_H * 0.46);
            g.lineTo(pos.x + HALF_W * 0.46, pos.y + HALF_H * 0.46);
          }
          g.stroke();
          g.restore();
        } else {
          const blkHash = (Math.floor(gx / 4) + Math.floor(gy / 4)) & 1;
          g.fillStyle = blkHash ? blockFillA : blockFillB;
          g.fill();
          g.strokeStyle = gridHair;
          g.lineWidth = 0.7;
          g.stroke();
        }

        // Crisp + drafting survey crosshairs & subtle block coordinates at major 4x4 intersections
        if (isAveX && isAveY) {
          g.strokeStyle = crossCol;
          g.lineWidth = 1.05;
          g.beginPath();
          g.moveTo(pos.x - 5.5, pos.y);
          g.lineTo(pos.x + 5.5, pos.y);
          g.moveTo(pos.x, pos.y - 3.2);
          g.lineTo(pos.x, pos.y + 3.2);
          g.stroke();

          if (((gx % 8) + 8) % 8 === 0 && ((gy % 8) + 8) % 8 === 0) {
            g.fillStyle = tickCol;
            g.font = '600 9px ui-monospace, SFMono-Regular, Menlo, monospace';
            g.textAlign = 'center';
            const colCode = String.fromCharCode(65 + (((Math.floor(gx / 4) + 12) % 26 + 26) % 26));
            const rowCode = Math.abs(Math.floor(gy / 4)) + 1;
            g.fillText(`${colCode}${rowCode}`, pos.x, pos.y + 13);
          }
        }
      }
    }

    // Crisp central origin survey ring at (0,0)
    const origin = isoToWorld(0, 0, 0);
    drawDiamondOn(g, origin.x, origin.y, HALF_W * 2.4, HALF_H * 2.4);
    g.strokeStyle = isNight ? 'rgba(72, 184, 188, 0.34)' : 'rgba(21, 109, 114, 0.28)';
    g.lineWidth = 1.4;
    g.stroke();

    g.restore();
  }

  function bakeTreescapeBiomeComposition(g, pal, minGx, maxGx, minGy, maxGy, props, cx, cy, zoom, padW, padH) {
    const stats = { flagstones: 0, moss: 0, grass: 0, flowers: 0, rocks: 0, benches: 0 };
    state.biomeStats = stats;
    if (state.biomeSpritesLoaded <= 0) return;

    const allBuildings = [...state.entries, ...state.customParcels];
    const inPad = (wx, wy, margin = 150) => {
      const sx = (wx - cx) * zoom + padW * 0.5;
      const sy = (wy - cy) * zoom + padH * 0.5;
      return sx >= -margin && sx <= padW + margin && sy >= -margin && sy <= padH + margin;
    };

    const isBlockedGround = (gx, gy, buildingClear = 1.65, riverClear = 1.35, aveClear = 1.12) => {
      const rgx = Math.round(gx);
      const rgy = Math.round(gy);
      if (isPiazzaCenter(rgx, rgy)) return true;
      if (state.plazaTiles.has(`${rgx},${rgy}`)) return true;
      if (Math.abs(gx - getRiverCenterX(gy)) < riverClear) return true;
      if (Math.abs(gx) <= 46 && Math.abs(gy - getAvenueCenterY(gx)) < aveClear) return true;
      for (let i = 0; i < allBuildings.length; i++) {
        const b = allBuildings[i];
        if (Math.hypot(gx - b.gx, gy - b.gy) < buildingClear) return true;
      }
      return false;
    };

    const isClearOfPathPoints = (wx, wy, minPx, pts) => {
      const m2 = minPx * minPx;
      for (let i = 0; i < pts.length; i++) {
        const dx = wx - pts[i].wx;
        const dy = wy - pts[i].wy;
        if (dx * dx + dy * dy < m2) return false;
      }
      return true;
    };

    // -----------------------------------------------------------------------
    // LAYER 1: Real Connected Courtyard Stone Pathways (Quadratic Bezier Splines)
    // -----------------------------------------------------------------------
    const pathCurves = [];
    const seenPairs = new Set();

    // 1A. Building entrance walkways to Main Avenue (front-row estates)
    for (let i = 0; i < allBuildings.length; i++) {
      const b = allBuildings[i];
      const aveY = getAvenueCenterY(b.gx);
      const dyAve = b.gy - aveY;
      if (Math.abs(dyAve) > 8.6 || Math.abs(dyAve) < 2.2) continue;

      const h = hashString(b.id || `b-${i}`) / 4294967296;
      const signY = dyAve > 0 ? -1 : 1;
      const startGx = b.gx + (h - 0.5) * 0.35;
      const startGy = b.gy + signY * 1.72;
      const endGx = b.gx + (b.gx > 0 ? -0.95 : 0.95);
      const endGy = aveY - signY * 1.05;

      // Ensure walkway does not cut across the canal
      const midGx = (startGx + endGx) * 0.5;
      const midGy = (startGy + endGy) * 0.5;
      const bSide = b.gx - getRiverCenterX(b.gy);
      const eSide = endGx - getRiverCenterX(endGy);
      if (bSide * eSide <= 0 || Math.abs(midGx - getRiverCenterX(midGy)) < 1.35) continue;

      const bow = ((h > 0.5 ? 1 : -1) * (0.48 + (h * 7 % 1) * 0.36));
      pathCurves.push({
        id: `ave:${b.id || i}`,
        p0: { gx: startGx, gy: startGy },
        p1: { gx: midGx + bow, gy: midGy + (h - 0.5) * 0.35 },
        p2: { gx: endGx, gy: endGy },
        seed: h
      });
    }

    // 1B. Building-to-building courtyard links within each quadrant
    for (let i = 0; i < allBuildings.length; i++) {
      const a = allBuildings[i];
      const aRiverSide = a.gx - getRiverCenterX(a.gy);
      const aAveSide = a.gy - getAvenueCenterY(a.gx);
      for (let j = i + 1; j < allBuildings.length; j++) {
        const b = allBuildings[j];
        const dist = Math.hypot(a.gx - b.gx, a.gy - b.gy);
        if (dist < 4.2 || dist > 7.6) continue;
        const bRiverSide = b.gx - getRiverCenterX(b.gy);
        const bAveSide = b.gy - getAvenueCenterY(b.gx);
        if (aRiverSide * bRiverSide <= 0 || aAveSide * bAveSide <= 0) continue;

        const pairKey = a.id < b.id ? `${a.id}|${b.id}` : `${b.id}|${a.id}`;
        if (seenPairs.has(pairKey)) continue;
        seenPairs.add(pairKey);

        const h = hashString(pairKey) / 4294967296;
        const ux = (b.gx - a.gx) / dist;
        const uy = (b.gy - a.gy) / dist;
        const px = -uy;
        const py = ux;
        const bow = (h > 0.5 ? 1 : -1) * (0.55 + ((h * 13) % 1) * 0.42);
        pathCurves.push({
          id: pairKey,
          p0: { gx: a.gx + ux * 1.72, gy: a.gy + uy * 1.72 },
          p1: { gx: (a.gx + b.gx) * 0.5 + px * bow, gy: (a.gy + b.gy) * 0.5 + py * bow },
          p2: { gx: b.gx - ux * 1.72, gy: b.gy - uy * 1.72 },
          seed: h
        });
      }
    }

    const pathPoints = [];
    const pathMarginCandidates = [];

    for (let cIdx = 0; cIdx < pathCurves.length; cIdx++) {
      const cv = pathCurves[cIdx];
      const w0 = isoToWorld(cv.p0.gx, cv.p0.gy, 0);
      const w1 = isoToWorld(cv.p1.gx, cv.p1.gy, 0);
      const w2 = isoToWorld(cv.p2.gx, cv.p2.gy, 0);
      const approxLen = Math.hypot(w1.x - w0.x, w1.y - w0.y) + Math.hypot(w2.x - w1.x, w2.y - w1.y);
      const steps = Math.max(4, Math.round(approxLen / 28));

      for (let s = 0; s <= steps; s++) {
        const t = s / steps;
        const inv = 1 - t;
        const gx = inv * inv * cv.p0.gx + 2 * inv * t * cv.p1.gx + t * t * cv.p2.gx;
        const gy = inv * inv * cv.p0.gy + 2 * inv * t * cv.p1.gy + t * t * cv.p2.gy;
        if (isBlockedGround(gx, gy, 1.44, 1.24, 0.98)) continue;

        const pos = isoToWorld(gx, gy, 0);
        if (!inPad(pos.x, pos.y, 120)) continue;
        if (!isClearOfPathPoints(pos.x, pos.y, 20, pathPoints)) continue;

        // Tangent vector in world space to align flagstone diagonal naturally with walkway
        const tgx = 2 * inv * (cv.p1.gx - cv.p0.gx) + 2 * t * (cv.p2.gx - cv.p1.gx);
        const tgy = 2 * inv * (cv.p1.gy - cv.p0.gy) + 2 * t * (cv.p2.gy - cv.p1.gy);
        const twx = (tgx - tgy) * HALF_W;
        const twy = (tgx + tgy) * HALF_H;
        const tLen = Math.hypot(twx, twy) || 1;
        const nx = -twy / tLen;
        const ny = twx / tLen;

        const hStep = hash2D(cIdx * 31 + s * 7, Math.round(gx * 10) + Math.round(gy * 10));
        const hVar = hash2D(s * 19 + 3, cIdx * 43 + 11);
        const wx = pos.x + nx * (hStep - 0.5) * 4.8;
        const wy = pos.y + ny * (hStep - 0.5) * 3.0;

        // Soft warm-earth grounding bed directly under flagstones so stones settle organically into turf
        g.save();
        g.fillStyle = state.timeMode === 'night'
          ? 'rgba(18, 28, 34, 0.28)'
          : 'rgba(92, 104, 68, 0.16)';
        g.beginPath();
        g.ellipse(wx, wy + 2, 23, 11.5, 0, 0, Math.PI * 2);
        g.fill();
        g.restore();

        // Use path_flagstone_b on curved mid-bends and path_flagstone_a aligned along diagonal runs
        const isBend = (t > 0.22 && t < 0.78 && hVar > 0.42);
        const spriteId = isBend ? 'path_flagstone_b' : 'path_flagstone_a';
        const flipX = spriteId === 'path_flagstone_a' ? (twx * twy > 0) : (hVar > 0.5);
        const sc = 0.82 + hStep * 0.22;

        if (drawBiomeSpriteOn(g, spriteId, wx, wy, sc, flipX, 0.94, 0.22, pal)) {
          stats.flagstones++;
          pathPoints.push({ wx, wy, gx, gy });
          if (s > 0 && s < steps && hVar > 0.54) {
            const side = hStep > 0.5 ? 1 : -1;
            pathMarginCandidates.push({
              wx: wx + nx * side * (28 + hVar * 14),
              wy: wy + ny * side * (15 + hVar * 8),
              seed: hStep
            });
          }
        }
      }
    }

    // -----------------------------------------------------------------------
    // LAYER 2: Curated Architectural Stone Accents (Roman Low Wall & Bollard)
    // -----------------------------------------------------------------------
    const courtyardBenches = [
      { gx: 2.8, gy: -3.2, flipX: false, scale: 0.96, seed: 0.19 },
      { gx: 9.2, gy: 2.3, flipX: true, scale: 0.94, seed: 0.57 },
      { gx: -8.6, gy: -2.6, flipX: false, scale: 0.92, seed: 0.83 }
    ];
    const placedBenches = [];
    for (let i = 0; i < courtyardBenches.length; i++) {
      const bn = courtyardBenches[i];
      if (isBlockedGround(bn.gx, bn.gy, 2.15, 1.75, 1.55)) continue;
      const pos = isoToWorld(bn.gx, bn.gy, 0);
      if (!inPad(pos.x, pos.y, 140)) continue;
      if (!isClearOfPathPoints(pos.x, pos.y, 26, pathPoints)) continue;

      props.push({
        depth: bn.gx + bn.gy + 0.30,
        kind: 'biomeProp',
        spriteId: 'roman_low_wall_lantern',
        wx: pos.x,
        wy: pos.y,
        scale: bn.scale,
        flipX: bn.flipX,
        alpha: 1.0,
        shadowScale: 0.36,
        seed: bn.seed
      });
      placedBenches.push({ wx: pos.x, wy: pos.y, gx: bn.gx, gy: bn.gy, seed: bn.seed });
      stats.benches++;
    }

    // -----------------------------------------------------------------------
    // LAYER 3: Sculptural Mossy Boulder Outcrops & Japandi Garden Stones
    // (Collected and baked in depth order directly onto offscreen ground canvas -> 0ms/frame!)
    // -----------------------------------------------------------------------
    const placedRocks = [];
    const isClearOfRocks = (wx, wy, minPx) => {
      const m2 = minPx * minPx;
      for (let i = 0; i < placedRocks.length; i++) {
        const dx = wx - placedRocks[i].wx;
        const dy = wy - placedRocks[i].wy;
        if (dx * dx + dy * dy < m2) return false;
      }
      return true;
    };

    // 3A. Curated grove-edge boulder outcrops & serene canal-bend garden stones
    const curatedRocks = [
      { gx: -15.4, gy: -10.2, id: 'rock_mossy_outcrop', sc: 1.12, flip: false },
      { gx: 15.8, gy: -11.8, id: 'rock_mossy_outcrop', sc: 1.04, flip: true },
      { gx: 16.4, gy: 10.8, id: 'rock_mossy_outcrop', sc: 1.14, flip: false },
      { gx: -14.8, gy: 11.6, id: 'rock_mossy_outcrop', sc: 1.02, flip: true },
      { gx: 1.4, gy: -14.8, id: 'rock_mossy_outcrop', sc: 0.94, flip: false },
      { gx: -0.8, gy: 15.2, id: 'rock_mossy_outcrop', sc: 0.98, flip: true },
      { gx: -4.2, gy: -10.5, id: 'rock_garden_stones', sc: 0.96, flip: false },
      { gx: -5.4, gy: 2.1, id: 'rock_garden_stones', sc: 0.90, flip: true },
      { gx: 1.2, gy: 9.2, id: 'rock_garden_stones', sc: 0.92, flip: false },
      { gx: 9.2, gy: -2.9, id: 'rock_garden_stones', sc: 0.88, flip: true },
      { gx: -9.8, gy: 2.5, id: 'rock_garden_stones', sc: 0.86, flip: false },
      { gx: 15.8, gy: -2.4, id: 'rock_garden_stones', sc: 0.96, flip: true }
    ];

    for (let i = 0; i < curatedRocks.length; i++) {
      const rk = curatedRocks[i];
      if (isBlockedGround(rk.gx, rk.gy, 2.55, 1.65, 1.75)) continue;
      const pos = isoToWorld(rk.gx, rk.gy, 0);
      if (!inPad(pos.x, pos.y, 150)) continue;
      if (!isClearOfPathPoints(pos.x, pos.y, 44, pathPoints)) continue;
      if (!isClearOfRocks(pos.x, pos.y, 82)) continue;

      placedRocks.push({
        wx: pos.x,
        wy: pos.y,
        gx: rk.gx,
        gy: rk.gy,
        id: rk.id,
        sc: rk.sc,
        flip: rk.flip,
        shadowScale: rk.id === 'rock_mossy_outcrop' ? 0.42 : 0.34
      });
    }

    // 3B. Sparse outer hillside boulders on wide viewport pans
    const rMinGx = Math.floor(minGx / 4) * 4;
    const rMinGy = Math.floor(minGy / 4) * 4;
    for (let gx = rMinGx; gx <= maxGx; gx += 4) {
      for (let gy = rMinGy; gy <= maxGy; gy += 4) {
        const dist = Math.hypot(gx, gy);
        if (dist < 15.5) continue;
        const h = hash2D(gx * 23 + 11, gy * 37 - 5);
        if (h < 0.86) continue;
        const jx = gx + (hash2D(gx, gy + 7) - 0.5) * 2.2;
        const jy = gy + (hash2D(gx + 5, gy) - 0.5) * 2.2;
        if (isBlockedGround(jx, jy, 3.0, 2.1, 2.1)) continue;
        const pos = isoToWorld(jx, jy, 0);
        if (!inPad(pos.x, pos.y, 150)) continue;
        if (!isClearOfPathPoints(pos.x, pos.y, 48, pathPoints)) continue;
        if (!isClearOfRocks(pos.x, pos.y, 125)) continue;
        const isOutcrop = h > 0.92;
        placedRocks.push({
          wx: pos.x,
          wy: pos.y,
          gx: jx,
          gy: jy,
          id: isOutcrop ? 'rock_mossy_outcrop' : 'rock_garden_stones',
          sc: isOutcrop ? (0.86 + (h - 0.92) * 3.0) : (0.78 + (h - 0.86) * 2.2),
          flip: hash2D(gx * 3, gy * 7) > 0.5,
          shadowScale: isOutcrop ? 0.40 : 0.32
        });
      }
    }

    // Bake rocks in back-to-front screen Y order directly onto groundCache.canvas
    placedRocks.sort((a, b) => a.wy - b.wy);
    for (let i = 0; i < placedRocks.length; i++) {
      const rk = placedRocks[i];
      if (drawBiomeSpriteOn(g, rk.id, rk.wx, rk.wy, rk.sc, rk.flip, 0.98, rk.shadowScale, pal)) {
        stats.rocks++;
      }
    }

    // -----------------------------------------------------------------------
    // LAYER 4: Ecological Moss Cushions (Tree Bases, Rock Edges, Benches, Riverbanks)
    // -----------------------------------------------------------------------
    const mossPoints = [];
    const tryPlaceMoss = (wx, wy, scale, flipX, alpha = 0.90) => {
      if (!inPad(wx, wy, 100)) return false;
      const iso = worldToIso(wx, wy);
      if (isBlockedGround(iso.gx, iso.gy, 1.55, 1.18, 1.10)) return false;
      if (!isClearOfPathPoints(wx, wy, 20, mossPoints)) return false;
      if (drawBiomeSpriteOn(g, 'moss_cushion_patch', wx, wy, scale, flipX, alpha, 0.20, pal)) {
        mossPoints.push({ wx, wy });
        stats.moss++;
        return true;
      }
      return false;
    };

    // 4A. Gently cluster 1-2 moss cushions tucked snugly at tree root bases
    for (let i = 0; i < props.length; i++) {
      const p = props[i];
      if (p.kind !== 'grove') continue;
      const h1 = hash2D(Math.round(p.wx), Math.round(p.wy));
      const h2 = hash2D(Math.round(p.wy) + 17, Math.round(p.wx) - 9);
      const ox = (h1 > 0.5 ? 1 : -1) * (11 + h2 * 10);
      const oy = 3 + h1 * 5;
      tryPlaceMoss(p.wx + ox, p.wy + oy, 0.70 + h2 * 0.24, h1 > 0.5, 0.82);
      if (h2 > 0.58) {
        tryPlaceMoss(p.wx - ox * 0.65, p.wy + 2 + h2 * 4, 0.62 + h1 * 0.18, h1 <= 0.5, 0.78);
      }
    }

    // 4B. Tuck moss snugly beside boulders, garden stones, and Roman benches
    for (let i = 0; i < placedRocks.length; i++) {
      const rk = placedRocks[i];
      const h = hash2D(Math.round(rk.wx) + 3, Math.round(rk.wy) - 11);
      const side = h > 0.5 ? 1 : -1;
      tryPlaceMoss(rk.wx + side * (16 + h * 7), rk.wy + 4 + h * 3, 0.68 + h * 0.22, side < 0, 0.82);
    }
    for (let i = 0; i < placedBenches.length; i++) {
      const bn = placedBenches[i];
      tryPlaceMoss(bn.wx - 20, bn.wy + 5, 0.68, i % 2 === 0, 0.80);
    }

    // 4C. Subtle riverbank moss cushions along serene canal margins (sparse!)
    for (let gy = Math.max(minGy, -22); gy <= Math.min(maxGy, 22); gy += 5) {
      const h = hash2D(gy * 19 + 5, 73);
      if (h < 0.58) continue;
      const side = h > 0.78 ? 1 : -1;
      const gx = getRiverCenterX(gy) + side * (1.38 + (h * 5 % 1) * 0.35);
      const pos = isoToWorld(gx, gy + (h - 0.5) * 0.6, 0);
      tryPlaceMoss(pos.x, pos.y, 0.66 + (h - 0.58) * 0.50, side < 0, 0.78);
    }

    // -----------------------------------------------------------------------
    // LAYER 5: Sparse Curated Wildflower Pockets (Path Margins & Sunny Clearings)
    // -----------------------------------------------------------------------
    const flowerPockets = [];
    const tryPlaceFlowerPocket = (wx, wy, warmBias, seed) => {
      if (!inPad(wx, wy, 100)) return;
      const iso = worldToIso(wx, wy);
      if (isBlockedGround(iso.gx, iso.gy, 1.88, 1.32, 1.24)) return;
      if (!isClearOfPathPoints(wx, wy, 20, pathPoints)) return;
      // Enforce generous spacing between distinct pockets so wildflowers stay refined & sparse
      if (!isClearOfPathPoints(wx, wy, 68, flowerPockets)) return;

      flowerPockets.push({ wx, wy });
      const primaryId = warmBias ? 'wildflowers_warm' : 'wildflowers_lavender';
      const secondaryId = warmBias ? 'wildflowers_lavender' : 'wildflowers_warm';
      const sc1 = 0.82 + seed * 0.26;
      if (drawBiomeSpriteOn(g, primaryId, wx, wy, sc1, seed > 0.5, 0.95, 0.20, pal)) {
        stats.flowers++;
      }
      // Small organic companion clump (2 clumps per pocket, nestled tightly together)
      const companionAngle = seed * Math.PI * 2;
      const cx2 = wx + Math.cos(companionAngle) * 18;
      const cy2 = wy + Math.sin(companionAngle) * 9;
      const iso2 = worldToIso(cx2, cy2);
      if (!isBlockedGround(iso2.gx, iso2.gy, 1.78, 1.26, 1.20) && isClearOfPathPoints(cx2, cy2, 18, pathPoints)) {
        const useAlt = ((seed * 17) % 1) > 0.62;
        if (drawBiomeSpriteOn(g, useAlt ? secondaryId : primaryId, cx2, cy2, 0.72 + ((seed * 11) % 1) * 0.22, seed <= 0.5, 0.92, 0.18, pal)) {
          stats.flowers++;
        }
      }
    };

    // 5A. Path-margin & courtyard bench curated wildflower pockets
    for (let i = 0; i < placedBenches.length; i++) {
      const bn = placedBenches[i];
      tryPlaceFlowerPocket(bn.wx + 28, bn.wy + 6, i === 1, bn.seed);
    }
    for (let i = 0; i < pathMarginCandidates.length; i++) {
      const pm = pathMarginCandidates[i];
      if (pm.seed < 0.30) continue;
      tryPlaceFlowerPocket(pm.wx, pm.wy, pm.seed > 0.64, pm.seed);
    }

    // 5B. Sunny grove-edge & riverbank botanical pockets
    for (let i = 0; i < props.length; i++) {
      const p = props[i];
      if (p.kind !== 'grove') continue;
      const h = hash2D(Math.round(p.wx) * 3 + 7, Math.round(p.wy) * 5 - 13);
      if (h < 0.56) continue;
      const isMaple = p.groveId === 'tree_red_maple' || p.groveId === 'tree_autumn_maple_gold';
      tryPlaceFlowerPocket(p.wx - 30 + h * 16, p.wy + 10 + (h * 7 % 1) * 8, isMaple || h > 0.80, h);
    }
    for (let gy = Math.max(minGy, -18); gy <= Math.min(maxGy, 18); gy += 4) {
      const h = hash2D(gy * 29 + 13, 191);
      if (h < 0.54) continue;
      const side = h > 0.76 ? 1 : -1;
      const gx = getRiverCenterX(gy) + side * (1.78 + (h * 3 % 1) * 0.55);
      const pos = isoToWorld(gx, gy, 0);
      tryPlaceFlowerPocket(pos.x, pos.y, h > 0.84, h);
    }

    // -----------------------------------------------------------------------
    // LAYER 6: Soft Poisson-Spaced Meadow Grass Tufts (>= 50% Open Negative Space!)
    // -----------------------------------------------------------------------
    const worldMinX = cx - (padW * 0.5 + 120) / zoom;
    const worldMaxX = cx + (padW * 0.5 + 120) / zoom;
    const worldMinY = cy - (padH * 0.5 + 120) / zoom;
    const worldMaxY = cy + (padH * 0.5 + 120) / zoom;
    const cellX = 108;
    const cellY = 68;
    const ix0 = Math.floor(worldMinX / cellX) - 1;
    const ix1 = Math.ceil(worldMaxX / cellX) + 1;
    const iy0 = Math.floor(worldMinY / cellY) - 1;
    const iy1 = Math.ceil(worldMaxY / cellY) + 1;

    for (let ix = ix0; ix <= ix1; ix++) {
      for (let iy = iy0; iy <= iy1; iy++) {
        const h1 = hash2D(ix * 17 + 31, iy * 29 - 19);
        const h2 = hash2D(ix * 43 - 7, iy * 13 + 53);
        const wx = (ix + 0.16 + h1 * 0.68) * cellX;
        const wy = (iy + 0.16 + h2 * 0.68) * cellY;
        if (!inPad(wx, wy, 90)) continue;

        const iso = worldToIso(wx, wy);
        // Preserve >= 50% calm open sunlit meadow clearings via macro noise gating
        const swath = fbm(iso.gx * 0.18 + 6.4, iso.gy * 0.18 - 4.1);
        if (swath < 0.48 || h1 < 0.42) continue;
        if (isBlockedGround(iso.gx, iso.gy, 2.08, 1.48, 1.36)) continue;
        if (!isClearOfPathPoints(wx, wy, 30, pathPoints)) continue;
        if (!isClearOfPathPoints(wx, wy, 24, flowerPockets)) continue;

        const sc = 0.68 + h2 * 0.44;
        const alpha = 0.68 + h1 * 0.16;
        if (drawBiomeSpriteOn(g, 'meadow_grass_tuft', wx, wy, sc, h2 > 0.5, alpha, 0.08, pal)) {
          stats.grass++;
          // Organic paired meadow clump in lush swaths
          if (swath > 0.56 && h2 > 0.58) {
            const tx = wx + (h1 > 0.5 ? 17 : -17);
            const ty = wy + 6;
            const tiso = worldToIso(tx, ty);
            if (!isBlockedGround(tiso.gx, tiso.gy, 2.0, 1.42, 1.30) && isClearOfPathPoints(tx, ty, 28, pathPoints)) {
              if (drawBiomeSpriteOn(g, 'meadow_grass_tuft', tx, ty, sc * 0.72, h2 <= 0.5, alpha * 0.88, 0.06, pal)) {
                stats.grass++;
              }
            }
          }
        }
      }
    }
  }

  function bakeGroundCache(pal) {
    const pad = groundCache.pad;
    const padW = state.vw + pad * 2;
    const padH = state.vh + pad * 2;
    const cw = Math.max(1, Math.floor(padW * state.dpr));
    const ch = Math.max(1, Math.floor(padH * state.dpr));
    if (groundCache.canvas.width !== cw || groundCache.canvas.height !== ch) {
      groundCache.canvas.width = cw;
      groundCache.canvas.height = ch;
    }
    if (!groundCache.ctx) {
      groundCache.ctx = groundCache.canvas.getContext('2d', { alpha: false });
    }
    const g = groundCache.ctx;
    if (!g) return;

    const cx = state.camX;
    const cy = state.camY;
    const zoom = state.zoom;

    g.setTransform(state.dpr, 0, 0, state.dpr, 0, 0);

    const wTL = { x: cx + (-padW * 0.5 - 120) / zoom, y: cy + (-padH * 0.5 - 120) / zoom };
    const wTR = { x: cx + (padW * 0.5 + 120) / zoom, y: cy + (-padH * 0.5 - 120) / zoom };
    const wBL = { x: cx + (-padW * 0.5 - 120) / zoom, y: cy + (padH * 0.5 + 180) / zoom };
    const wBR = { x: cx + (padW * 0.5 + 120) / zoom, y: cy + (padH * 0.5 + 180) / zoom };
    const cTL = worldToIso(wTL.x, wTL.y);
    const cTR = worldToIso(wTR.x, wTR.y);
    const cBL = worldToIso(wBL.x, wBL.y);
    const cBR = worldToIso(wBR.x, wBR.y);

    const minGx = Math.floor(Math.min(cTL.gx, cTR.gx, cBL.gx, cBR.gx)) - 3;
    const maxGx = Math.ceil(Math.max(cTL.gx, cTR.gx, cBL.gx, cBR.gx)) + 3;
    const minGy = Math.floor(Math.min(cTL.gy, cTR.gy, cBL.gy, cBR.gy)) - 3;
    const maxGy = Math.ceil(Math.max(cTL.gy, cTR.gy, cBL.gy, cBR.gy)) + 3;

    const props = [];
    const riverGlints = [];
    const parcels = [];

    if (state.bgTheme === 'city-grid') {
      drawCityGridDraftingPlate(g, pal, minGx, maxGx, minGy, maxGy, cx, cy, zoom, padW, padH);
      for (let gx = minGx; gx <= maxGx; gx++) {
        for (let gy = minGy; gy <= maxGy; gy++) {
          if (isDevelopableParcelCenter(gx, gy)) {
            const key = `${gx},${gy}`;
            const named = state.namedParcels.get(key);
            if (named) parcels.push({ gx, gy, elev: 0, named });
          }
        }
      }
    } else {
      // Calm Painted Treescape valley floor
      const isNight = state.timeMode === 'night';
      const isGolden = state.timeMode === 'golden';
      const isKyoto = state.activeSkinId === 'kyoto-garden';

      const bgGrad = g.createLinearGradient(0, 0, 0, padH);
      bgGrad.addColorStop(0, rgbStr(pal.skyTop));
      bgGrad.addColorStop(1, rgbStr(pal.skyBot));
      g.fillStyle = bgGrad;
      g.fillRect(0, 0, padW, padH);

      g.save();
      g.translate(padW * 0.5, padH * 0.5);
      g.scale(zoom, zoom);
      g.translate(-cx, -cy);

      const drawDiamondOn = (target, wx, wy, hw, hh) => {
        target.beginPath();
        target.moveTo(wx, wy - hh);
        target.lineTo(wx + hw, wy);
        target.lineTo(wx, wy + hh);
        target.lineTo(wx - hw, wy);
        target.closePath();
      };

      const drawSkirtOn = (target, wx, wy, leftCol, rightCol, depthPx) => {
        if (depthPx <= 0.5) return;
        target.beginPath();
        target.moveTo(wx - HALF_W, wy);
        target.lineTo(wx, wy + HALF_H);
        target.lineTo(wx, wy + HALF_H + depthPx);
        target.lineTo(wx - HALF_W, wy + depthPx);
        target.closePath();
        target.fillStyle = leftCol;
        target.fill();
        target.beginPath();
        target.moveTo(wx + HALF_W, wy);
        target.lineTo(wx, wy + HALF_H);
        target.lineTo(wx, wy + HALF_H + depthPx);
        target.lineTo(wx + HALF_W, wy + depthPx);
        target.closePath();
        target.fillStyle = rightCol;
        target.fill();
      };

      const drawTileSpriteOn = (target, tileId, wx, wy, leftCol, rightCol, depthPx, flipX, alpha = 1.0, soft = false) => {
        const img = soft ? getSoftMeadowCanvas(tileId) : getTerrainCanvas(tileId);
        if (!img) return false;
        const meta = state.terrainMeta[tileId] || { width: 256, height: 128, anchorRatioX: 0.5, anchorRatioY: 0.5 };
        const drawW = TILE_W + 1.6;
        const scale = drawW / meta.width;
        const drawH = meta.height * scale;
        const anchorX = (meta.anchorX || meta.width * 0.5) * scale;
        const anchorY = (meta.anchorY || meta.height * 0.5) * scale;
        if (depthPx > 0.5) drawSkirtOn(target, wx, wy, leftCol, rightCol, depthPx);
        target.save();
        if (alpha < 0.999) target.globalAlpha = alpha;
        if (flipX) {
          target.translate(wx, wy);
          target.scale(-1, 1);
          target.drawImage(img, -anchorX, -anchorY, drawW, drawH);
        } else {
          target.drawImage(img, wx - anchorX, wy - anchorY, drawW, drawH);
        }
        target.restore();
        return true;
      };

      // Calm sunlit watercolor palette for open meadow lawns (low contrast so buildings pop!)
      const meadowBaseLight = isNight
        ? [36, 56, 58]
        : (isKyoto ? (isGolden ? [126, 138, 86] : [118, 140, 96]) : (isGolden ? [166, 168, 112] : [156, 174, 122]));
      const meadowBaseMid = isNight
        ? [28, 44, 50]
        : (isKyoto ? (isGolden ? [108, 124, 78] : [102, 126, 86]) : (isGolden ? [146, 152, 100] : [138, 158, 108]));
      const meadowBaseShade = isNight
        ? [22, 36, 44]
        : (isKyoto ? (isGolden ? [94, 110, 70] : [88, 112, 76]) : (isGolden ? [130, 138, 90] : [124, 144, 96]));

      const minSum = minGx + minGy;
      const maxSum = maxGx + maxGy;
      for (let s = minSum; s <= maxSum; s++) {
        const gxStart = Math.max(minGx, s - maxGy);
        const gxEnd = Math.min(maxGx, s - minGy);
        for (let gx = gxStart; gx <= gxEnd; gx++) {
          const gy = s - gx;
          const elev = getTileElevation(gx, gy);
          const pos = isoToWorld(gx, gy, elev);
          const sx = (pos.x - cx) * zoom + padW * 0.5;
          const sy = (pos.y - cy) * zoom + padH * 0.5;
          if (sx < -140 || sx > padW + 140 || sy < -160 || sy > padH + 160) continue;

          const key = `${gx},${gy}`;
          const plaza = state.plazaTiles.get(key);
          const canal = isCanalTile(gx, gy);
          const bridge = isBridgeTile(gx, gy);
          const piazza = isPiazzaCenter(gx, gy);
          const frontElev = Math.min(getTileElevation(gx + 1, gy), getTileElevation(gx, gy + 1));
          const dropPx = elev > frontElev ? (elev - frontElev) * ELEV_PX + 2 : 0;

          if (canal) {
            if (!drawTileSpriteOn(g, 'water', pos.x, pos.y, rgbStr(pal.cliffL), rgbStr(pal.cliffR), 0, ((gx + gy) & 1) === 0)) {
              drawDiamondOn(g, pos.x, pos.y, HALF_W + 1.0, HALF_H + 0.7);
              g.fillStyle = rgbStr(pal.waterBright);
              g.fill();
            }
            drawDiamondOn(g, pos.x, pos.y, HALF_W + 1.0, HALF_H + 0.7);
            g.fillStyle = isKyoto
              ? (isNight ? 'rgba(26, 92, 102, 0.24)' : 'rgba(66, 154, 156, 0.20)')
              : (isNight ? 'rgba(28, 106, 124, 0.24)' : 'rgba(84, 178, 188, 0.20)');
            g.fill();
            if (((gx + gy) & 1) === 0) {
              riverGlints.push({ gx, gy, x: pos.x, y: pos.y });
            }
          } else if (plaza) {
            if (!drawTileSpriteOn(g, 'plaza', pos.x, pos.y, rgbStr(pal.plazaEdgeL), rgbStr(pal.plazaEdgeR), Math.max(dropPx, 5), false)) {
              drawSkirtOn(g, pos.x, pos.y, rgbStr(pal.plazaEdgeL), rgbStr(pal.plazaEdgeR), Math.max(dropPx, 5));
              drawDiamondOn(g, pos.x, pos.y, HALF_W + 0.8, HALF_H + 0.5);
              g.fillStyle = rgbStr(pal.plazaTop);
              g.fill();
            }
            if (plaza.isCenter) {
              drawDiamondOn(g, pos.x, pos.y, HALF_W * 0.85, HALF_H * 0.85);
              g.strokeStyle = isNight ? plaza.nightColor : plaza.dayColor;
              g.globalAlpha = 0.28;
              g.lineWidth = 1.2;
              g.stroke();
              g.globalAlpha = 1;
            }
          } else if (bridge || piazza) {
            if (!drawTileSpriteOn(g, 'plaza', pos.x, pos.y, rgbStr(pal.plazaEdgeL), rgbStr(pal.plazaEdgeR), bridge ? 9 : Math.max(dropPx, 6), false)) {
              drawDiamondOn(g, pos.x, pos.y, HALF_W + 0.8, HALF_H + 0.5);
              g.fillStyle = rgbStr(pal.plazaTop);
              g.fill();
            }
            if (bridge) {
              g.strokeStyle = isNight ? 'rgba(176, 198, 214, 0.78)' : rgbStr(pal.plazaEdgeR, 0.92);
              g.lineWidth = 2.0;
              g.beginPath();
              if (gy === -1) {
                g.moveTo(pos.x - HALF_W + 2, pos.y);
                g.lineTo(pos.x, pos.y - HALF_H + 2);
              }
              if (gy === 0) {
                g.moveTo(pos.x, pos.y + HALF_H - 2);
                g.lineTo(pos.x + HALF_W - 2, pos.y);
              }
              g.stroke();
            }
          } else if (isAvenueTile(gx, gy)) {
            if (!drawTileSpriteOn(g, 'plaza', pos.x, pos.y, rgbStr(pal.plazaEdgeL), rgbStr(pal.plazaEdgeR), dropPx, ((gx ^ gy) & 1) === 1, 0.88)) {
              drawDiamondOn(g, pos.x, pos.y, HALF_W + 0.8, HALF_H + 0.55);
              g.fillStyle = rgbStr(pal.plazaTop);
              g.fill();
            }
            drawDiamondOn(g, pos.x, pos.y, HALF_W + 0.9, HALF_H + 0.6);
            g.fillStyle = isKyoto
              ? (isNight ? 'rgba(66, 78, 92, 0.22)' : 'rgba(232, 226, 214, 0.28)')
              : (isNight ? 'rgba(68, 82, 98, 0.22)' : 'rgba(246, 238, 222, 0.30)');
            g.fill();
          } else {
            // Calm, smooth painterly valley grassland (broad gentle contour tone + low-contrast softened glaze)
            const macro = fbm(gx * 0.11 + 2.1, gy * 0.11 - 1.7);
            const tintRgb = macro > 0.52
              ? lerpRGB(meadowBaseMid, meadowBaseLight, clamp((macro - 0.52) * 3.0, 0, 1))
              : lerpRGB(meadowBaseShade, meadowBaseMid, clamp(macro / 0.52, 0, 1));
            if (dropPx > 0.5) drawSkirtOn(g, pos.x, pos.y, rgbStr(pal.cliffL), rgbStr(pal.cliffR), dropPx);
            drawDiamondOn(g, pos.x, pos.y, HALF_W + 1.25, HALF_H + 0.85);
            g.fillStyle = rgbStr(tintRgb);
            g.fill();

            // Delicate low-opacity softened texture glaze (zero high-frequency noisy weeds!)
            const gentle = fbm(gx * 0.24 - 4.2, gy * 0.24 + 3.6);
            drawTileSpriteOn(g, 'meadow_a', pos.x, pos.y, rgbStr(pal.cliffL), rgbStr(pal.cliffR), 0, gentle > 0.5, 0.22, true);

            const groveSpec = getScenicGroveSpec(gx, gy);
            if (groveSpec) {
              props.push({
                depth: gx + gy + 0.25,
                kind: 'grove',
                groveId: groveSpec.groveId,
                scaleMul: groveSpec.scaleMul || 1.0,
                flipX: hash2D(gx * 5, gy * 9) > 0.5,
                wx: pos.x + (hash2D(gx, gy) - 0.5) * 18,
                wy: pos.y + (hash2D(gy, gx) - 0.5) * 8,
                seed: groveSpec.seed
              });
            }
          }

          if (isDevelopableParcelCenter(gx, gy)) {
            const named = state.namedParcels.get(key);
            if (named) parcels.push({ gx, gy, elev, named });
          }
        }
      }

      // AAA Hand-Composed Japandi-Roman Ground Dressing (baked once into offscreen ground cache!)
      bakeTreescapeBiomeComposition(g, pal, minGx, maxGx, minGy, maxGy, props, cx, cy, zoom, padW, padH);

      g.restore();
    }

    groundCache.camX = cx;
    groundCache.camY = cy;
    groundCache.zoom = zoom;
    groundCache.vw = state.vw;
    groundCache.vh = state.vh;
    groundCache.dpr = state.dpr;
    groundCache.props = props;
    groundCache.riverGlints = riverGlints;
    groundCache.parcels = parcels;
    state.perf.groundBakes++;
  }

  function ensureGroundCache(pal) {
    const key = [
      state.bgTheme,
      state.activeSkinId,
      state.timeMode,
      state.viewMode,
      state.terrainLoaded,
      state.biomeSpritesLoaded,
      state.entries.length,
      state.customParcels.length,
      state.vw,
      state.vh,
      state.dpr,
      Math.round(state.zoom * 1000)
    ].join('|');

    const panDx = Math.abs((state.camX - groundCache.camX) * state.zoom);
    const panDy = Math.abs((state.camY - groundCache.camY) * state.zoom);
    const maxShift = groundCache.pad - 42;

    if (groundCache.key !== key || panDx > maxShift || panDy > maxShift) {
      bakeGroundCache(pal);
      groundCache.key = key;
    }
  }

  function renderFrame(timeSec) {
    const frameStart = performance.now();
    const pal = getBlendedPalette();
    ensureGroundCache(pal);

    ctx.setTransform(state.dpr, 0, 0, state.dpr, 0, 0);

    // 1. Single-call offscreen ground layer blit (huge CPU/FPS win!)
    const shiftX = (groundCache.camX - state.camX) * state.zoom - groundCache.pad;
    const shiftY = (groundCache.camY - state.camY) * state.zoom - groundCache.pad;
    ctx.drawImage(
      groundCache.canvas,
      shiftX,
      shiftY,
      groundCache.vw + groundCache.pad * 2,
      groundCache.vh + groundCache.pad * 2
    );

    ctx.save();
    ctx.translate(state.vw * 0.5, state.vh * 0.5);
    ctx.scale(state.zoom, state.zoom);
    ctx.translate(-state.camX, -state.camY);

    // 2. Dynamic calm river shimmer glints (Treescape only)
    if (state.bgTheme === 'treescape' && groundCache.riverGlints.length) {
      ctx.lineWidth = 1.2;
      for (let i = 0; i < groundCache.riverGlints.length; i++) {
        const rg = groundCache.riverGlints[i];
        const shimmer = 0.5 + 0.5 * Math.sin(timeSec * 1.45 + rg.gx * 0.55 + rg.gy * 0.62);
        if (shimmer > 0.52) {
          const drift = Math.sin(timeSec * 0.9 + rg.gy * 0.7) * 4;
          ctx.strokeStyle = state.timeMode === 'night'
            ? `rgba(126, 238, 224, ${(0.12 + shimmer * 0.16).toFixed(3)})`
            : state.timeMode === 'golden'
              ? `rgba(255, 228, 168, ${(0.16 + shimmer * 0.20).toFixed(3)})`
              : `rgba(255, 252, 240, ${(0.16 + shimmer * 0.18).toFixed(3)})`;
          ctx.beginPath();
          ctx.moveTo(rg.x - 9 + drift, rg.y - 1.5);
          ctx.lineTo(rg.x + 7 + drift, rg.y + 2.5);
          ctx.stroke();
        }
      }
      drawGrandPiazzaFountain(pal, timeSec);
    }

    // 3. Developable parcels (only when toggled or hovered/selected)
    for (let i = 0; i < groundCache.parcels.length; i++) {
      const pc = groundCache.parcels[i];
      const isHov = state.hoveredParcel && state.hoveredParcel.gx === pc.gx && state.hoveredParcel.gy === pc.gy;
      const isSel = state.selectedParcel && state.selectedParcel.gx === pc.gx && state.selectedParcel.gy === pc.gy;
      if (state.showParcels || isHov || isSel) {
        drawParcelOutline(pc.gx, pc.gy, pc.elev, pc.named ? pc.named.label : null, isHov, isSel, pal);
      }
    }

    // 4. Depth-sorted sparse painted botanical specimens + focal agent buildings
    const drawList = state.bgTheme === 'treescape' ? [...groundCache.props] : [];
    const allBuildings = [...state.entries, ...state.customParcels];
    for (const e of allBuildings) {
      const p = isoToWorld(e.gx, e.gy, e.elevation || 0);
      const sx = (p.x - state.camX) * state.zoom + state.vw * 0.5;
      const sy = (p.y - state.camY) * state.zoom + state.vh * 0.5;
      if (sx < -260 || sx > state.vw + 260 || sy < -260 || sy > state.vh + 260) continue;
      drawList.push({ depth: e.gx + e.gy + 0.4, kind: 'building', entry: e });
    }
    drawList.sort((a, b) => a.depth - b.depth);

    for (const item of drawList) {
      if (item.kind === 'grove') {
        drawGroveProp(item.wx, item.wy, item.groveId, item.seed, item.flipX, pal, timeSec, item.scaleMul);
      } else if (item.kind === 'biomeProp') {
        drawBiomeProp(item, pal, timeSec);
      } else {
        drawBuilding(item.entry, pal, timeSec);
      }
    }

    drawAqueductLinks(pal, timeSec);
    if (state.bgTheme === 'treescape') {
      drawCouriersAndSkiffs(pal, timeSec);
    }

    ctx.restore();

    if (state.bgTheme === 'treescape') {
      if (state.timeMode === 'golden') {
        const sunGrad = ctx.createRadialGradient(
          state.vw * 0.14, state.vh * 0.10, 20,
          state.vw * 0.25, state.vh * 0.25, Math.max(state.vw, state.vh) * 0.85
        );
        sunGrad.addColorStop(0, 'rgba(255, 206, 120, 0.13)');
        sunGrad.addColorStop(0.5, 'rgba(224, 152, 64, 0.04)');
        sunGrad.addColorStop(1, 'rgba(130, 74, 24, 0.10)');
        ctx.fillStyle = sunGrad;
        ctx.fillRect(0, 0, state.vw, state.vh);
      } else if (state.timeMode === 'night') {
        const vig = ctx.createRadialGradient(
          state.vw * 0.5, state.vh * 0.5, state.vw * 0.24,
          state.vw * 0.5, state.vh * 0.5, Math.max(state.vw, state.vh) * 0.74
        );
        vig.addColorStop(0, 'rgba(12, 24, 42, 0.04)');
        vig.addColorStop(1, 'rgba(5, 11, 22, 0.42)');
        ctx.fillStyle = vig;
        ctx.fillRect(0, 0, state.vw, state.vh);
      }
    }

    drawLabelsLOD(pal);
    state.perf.framesRendered++;
    state.perf.lastFrameMs = Math.round((performance.now() - frameStart) * 100) / 100;
  }

  // =========================================================================
  // 10. NON-BLOCKING ON-DEMAND / IDLE-THROTTLED ANIMATION LOOP & HIT TESTING
  // =========================================================================
  let lastTs = performance.now();
  let lastDrawTs = 0;
  let rafId = null;
  let idleTimerId = null;
  let canvasDirty = true;
  const keysDown = new Set();

  function isCanvasVisibleAndActive() {
    if (document.hidden) return false;
    if (state.appMode === 'console') return false;
    if (state.activeLens !== 'city') return false;
    return true;
  }

  function stopCanvasLoop() {
    if (rafId !== null) {
      cancelAnimationFrame(rafId);
      rafId = null;
    }
    if (idleTimerId !== null) {
      clearTimeout(idleTimerId);
      idleTimerId = null;
    }
    state.perf.rafActive = false;
  }

  function markCanvasDirty(_reason = '') {
    canvasDirty = true;
    state.perf.lastInteractionTs = performance.now();
    if (isCanvasVisibleAndActive()) {
      scheduleCanvasFrame();
    }
  }

  function scheduleCanvasFrame() {
    if (!isCanvasVisibleAndActive()) {
      stopCanvasLoop();
      return;
    }
    if (idleTimerId !== null) {
      clearTimeout(idleTimerId);
      idleTimerId = null;
    }
    if (rafId === null) {
      state.perf.rafActive = true;
      lastTs = performance.now();
      rafId = requestAnimationFrame(loop);
    }
  }

  function loop(ts) {
    rafId = null;
    if (!isCanvasVisibleAndActive()) {
      stopCanvasLoop();
      return;
    }

    const dt = Math.min(0.05, Math.max(0.001, (ts - lastTs) / 1000));
    lastTs = ts;
    const timeSec = ts / 1000;

    let activeMotion = false;
    if (state.cameraAnimating) {
      activeMotion = true;
      const ease = 1 - Math.exp(-8.5 * dt);
      state.camX = lerp(state.camX, state.targetCamX, ease);
      state.camY = lerp(state.camY, state.targetCamY, ease);
      state.zoom = lerp(state.zoom, state.targetZoom, ease);
      if (
        Math.abs(state.camX - state.targetCamX) < 0.4 &&
        Math.abs(state.camY - state.targetCamY) < 0.4 &&
        Math.abs(state.zoom - state.targetZoom) < 0.001
      ) {
        state.camX = state.targetCamX;
        state.camY = state.targetCamY;
        state.zoom = state.targetZoom;
        state.cameraAnimating = false;
      }
      updateZoomReadout();
    }

    let kx = 0, ky = 0;
    if (keysDown.has('ArrowLeft') || keysDown.has('KeyA')) kx -= 1;
    if (keysDown.has('ArrowRight') || keysDown.has('KeyD')) kx += 1;
    if (keysDown.has('ArrowUp') || keysDown.has('KeyW')) ky -= 1;
    if (keysDown.has('ArrowDown') || keysDown.has('KeyS')) ky += 1;
    if (kx !== 0 || ky !== 0) {
      activeMotion = true;
      const panSpd = (540 / state.zoom) * dt;
      state.camX += kx * panSpd;
      state.camY += ky * panSpd;
      state.targetCamX = state.camX;
      state.targetCamY = state.camY;
      state.cameraAnimating = false;
    }

    if (state.timeBlend < 1.0) {
      activeMotion = true;
      state.timeBlend = Math.min(1.0, state.timeBlend + dt * 2.4);
    }

    const recentlyInteracted = (ts - state.perf.lastInteractionTs) < 1200;
    const spritesFading = Object.values(state.spritesLoadedAt || {}).some(t => (ts - t) < 260)
      || Object.values(state.treeSpritesLoadedAt || {}).some(t => (ts - t) < 220);
    const shouldAnimate60 = activeMotion || isDragging || recentlyInteracted || spritesFading;

    if (state.bgTheme === 'treescape') {
      for (const cr of state.couriers) {
        cr.t += cr.speed * dt;
        if (cr.t >= 1) {
          cr.t -= 1;
          const tx = cr.fromGx, ty = cr.fromGy;
          cr.fromGx = cr.toGx; cr.fromGy = cr.toGy;
          cr.toGx = tx; cr.toGy = ty;
        }
      }
      for (const orb of state.pandoOrbs) {
        orb.t = (orb.t + orb.speed * dt) % 1;
      }
      for (const sk of state.skiffs) {
        sk.angle += sk.speed * dt;
      }
      if (state.autumnLeaves && state.autumnLeaves.length) {
        for (const lf of state.autumnLeaves) {
          lf.wx += lf.vx * dt;
          lf.wy += lf.vy * dt;
          if (lf.wx > 1180) lf.wx = -1180;
          if (lf.wy > 680) lf.wy = -680;
        }
      }
    }

    if (canvasDirty || shouldAnimate60 || (state.bgTheme === 'treescape' && (ts - lastDrawTs) >= 240)) {
      renderFrame(timeSec);
      lastDrawTs = ts;
      canvasDirty = false;
    }

    if (shouldAnimate60) {
      state.perf.idleMode = false;
      state.perf.rafActive = true;
      rafId = requestAnimationFrame(loop);
    } else if (state.bgTheme === 'treescape') {
      // Calm low-CPU idle cadence (4 fps gentle river shimmer)
      state.perf.idleMode = true;
      state.perf.rafActive = false;
      idleTimerId = setTimeout(() => {
        idleTimerId = null;
        if (isCanvasVisibleAndActive()) {
          canvasDirty = true;
          rafId = requestAnimationFrame(loop);
        }
      }, 250);
    } else {
      // City Grid idle: pure 0 fps event-driven (wakes immediately on pointer/zoom/data change)
      state.perf.idleMode = true;
      state.perf.rafActive = false;
    }
  }

  document.addEventListener('visibilitychange', () => {
    if (document.hidden) {
      stopCanvasLoop();
    } else if (isCanvasVisibleAndActive()) {
      markCanvasDirty('visible');
    }
  });

  function hitTestAt(sx, sy) {
    for (const hb of (state.quarterBannerHitboxes || [])) {
      if (sx >= hb.l && sx <= hb.r && sy >= hb.t && sy <= hb.b) {
        return { kind: 'quarter', quarterId: hb.quarterId };
      }
    }

    const w = screenToWorld(sx, sy);
    const allBuilt = [...state.entries, ...state.customParcels].sort((a, b) => (b.gx + b.gy) - (a.gx + a.gy));
    for (const e of allBuilt) {
      const c = isoToWorld(e.gx, e.gy, e.elevation || 0);
      const sc = getBuildingRenderScale(e);
      const dx = Math.abs(w.x - c.x);
      const dy = w.y - (c.y - 36 * sc);
      if (dx < 68 * sc && dy > -78 * sc && dy < 64 * sc) {
        return { kind: 'building', entry: e };
      }
    }

    const iso = worldToIso(w.x, w.y);
    const px = Math.round(iso.gx / 3) * 3;
    const py = Math.round(iso.gy / 3) * 3;
    if (isDevelopableParcelCenter(px, py)) {
      const named = state.namedParcels.get(`${px},${py}`) || null;
      return {
        kind: 'parcel',
        parcel: {
          gx: px,
          gy: py,
          elev: getTileElevation(px, py),
          label: named ? named.label : `Hillside Terrace (${px}, ${py})`,
          suggestedQuarter: suggestQuarterForCoord(px, py),
          isNamed: !!named
        }
      };
    }
    return null;
  }

  // =========================================================================
  // 11. 3-LEVEL DRILL-DOWN INSPECTOR DRAWER
  // =========================================================================
  function openBuildingInspector(entry, fly = true, tab = 'overview') {
    // If entry belongs to Full Filesystem view while currently in Leads view (not present in current view), switch smoothly
    if (entry && !state.entryById.has(entry.id)) {
      if (state.allEntries.some(e => e.id === entry.id) && state.viewMode !== 'filesystem') {
        state.viewMode = 'filesystem';
        state.userPickedViewMode = true;
        applyActiveView();
      } else if (state.leadEntries.some(e => e.id === entry.id) && state.viewMode !== 'leads') {
        state.viewMode = 'leads';
        state.userPickedViewMode = true;
        applyActiveView();
      }
    }

    state.selectedEntry = entry;
    state.selectedParcel = null;
    state.activeStatelessLead = null;
    state.omni.pinnedEntry = null;
    state.activeTab = tab || 'overview';
    state.sessionHarnessFilter = 'ALL';
    state.pandoZoomResult = null;

    window.dispatchEvent(new CustomEvent('canopy:building-selected', {
      detail: {
        id: entry.id,
        name: entry.name,
        repo: entry.primaryRepoName || entry.name,
        branch: (entry.git && entry.git.branch) || 'main',
        dirty: !!(entry.git && entry.git.dirty),
        summary: entry.summary || entry.tagline || entry.subtitle || ''
      }
    }));
    if (fly) flyToGrid(entry.gx, entry.gy, entry.elevation || 0, Math.max(state.zoom, 1.08), true);
  }

  function closeInspector() {
    state.selectedEntry = null;
    state.selectedParcel = null;
    document.body.classList.remove('drawer-open');
    document.getElementById('inspector-drawer').classList.remove('open');
    updateOmnibarContext();
  }

  function setInspectorTab(tab) {
    if (!state.selectedEntry) return;
    state.activeTab = tab;
    syncDrawerHeaderAndTabs();
    renderInspectorContent();
    const bodyEl = document.getElementById('drawer-body');
    if (bodyEl) bodyEl.scrollTop = 0;
    if (tab === 'sessions') loadSessionsForEntry(state.selectedEntry, false);
    if (tab === 'memory' && state.bridge.status === 'live' && isLayerActive('L4')) fetchStewardState();
  }

  function syncDrawerHeaderAndTabs() {
    const entry = state.selectedEntry;
    if (!entry) return;
    const q = state.quarterById.get(entry.quarterId);
    const kickerParts = [];
    if (entry.isLeadEstate) kickerParts.push('WORKSHOP LEAD ESTATE');
    else if (entry.hasJd) kickerParts.push(`JD ${entry.jdId}`);
    else kickerParts.push(entry.git && entry.git.isGitRepo ? 'GIT REPO' : 'FOLDER');
    kickerParts.push(q ? q.banner : entry.quarterId);
    if (entry.para && !entry.isLeadEstate) kickerParts.push(`PARA ${String(entry.para).toUpperCase()}`);

    document.getElementById('drawer-kicker').textContent = kickerParts.join(' · ');
    document.getElementById('drawer-title').textContent = entry.name;

    const cached = state.sessionsCache.get(entry.id);
    updateSessionsTabCount(cached ? cached.sessions.length : (entry.sessionCount || buildStaticFallbackSessions(entry).length));

    document.querySelectorAll('#drawer-tabs .drawer-tab').forEach(btn => {
      const isAct = btn.dataset.tab === state.activeTab;
      btn.classList.toggle('active', isAct);
      btn.setAttribute('aria-selected', isAct ? 'true' : 'false');
    });
  }

  function renderInspectorContent() {
    const entry = state.selectedEntry;
    if (!entry) return;
    if (state.activeTab === 'overview') renderOverviewTab(entry);
    else if (state.activeTab === 'sessions') renderSessionsTab(entry);
    else renderMemoryStewardTab(entry);
  }

  // --- TAB 1: OVERVIEW (v8.0 CALM 3-BLOCK INSPECTOR) ---
  function renderOverviewTab(entry) {
    const spInfo = resolveEntrySpriteInfo(entry);
    const styleName = spInfo.label;
    const git = entry.git || {};
    const connected = state.aqueducts.filter(a => a.from.id === entry.id || a.to.id === entry.id);
    const childRepos = Array.isArray(entry.childRepos) ? entry.childRepos : [];
    const body = document.getElementById('drawer-body');

    const cachedSess = state.sessionsCache.get(entry.id);
    const sessList = cachedSess && Array.isArray(cachedSess.sessions)
      ? cachedSess.sessions
      : buildStaticFallbackSessions(entry);
    const sessCount = Math.max(sessList.length, Number(entry.sessionCount || 0));

    const focusedCtx = resolveFocusedSessionForEntry(entry);
    const dlParams = new URLSearchParams({ focus: entry.id });
    if (focusedCtx.session_id) dlParams.set('session', focusedCtx.session_id);
    if (focusedCtx.harness) dlParams.set('harness', focusedCtx.harness);
    const deepLinkUrl = `${location.origin}${location.pathname}?${dlParams.toString()}`;

    const leadBadgeText = entry.lead
      ? `Lead: ${entry.lead}`
      : (entry.isLeadEstate ? `Lead Estate · ${childRepos.length} repos` : (entry.hasJd ? `JD ${entry.jdId}` : 'Workspace'));

    const statusPillHtml = git.isGitRepo
      ? `<span class="meta-chip ${git.isDirty ? 'dirty' : 'clean'}">${entry.isLeadEstate
          ? (git.dirtyRepoCount ? `${git.dirtyRepoCount} Dirty` : 'Clean')
          : (git.isDirty ? `Dirty (${git.dirtyCount || 1})` : 'Clean')
        }</span>`
      : `<span class="meta-chip neutral">${escHtml(entry.kind || 'Folder')}</span>`;

    const primarySessionLabel = sessCount > 0
      ? `Resume Active Session (${sessCount})`
      : 'Sessions';

    const calmSummary = (!entry.isLeadEstate && !entry.hasJd && entry.path)
      ? (entry.summary && !entry.summary.includes('Discovered automatically')
          ? `${entry.summary} (${entry.path})`
          : `Local workspace at ${entry.path}`)
      : (entry.summary || 'Discovered automatically by the Canopy L0 filesystem and git scanner.');

    body.innerHTML = `
      <!-- Block 1: Calm Identity -->
      <section class="inspector-identity-card" aria-label="Building Identity">
        <div class="inspector-identity-top">
          <div class="inspector-thumb">
            <img src="./${escHtml(spInfo.relativePath)}" alt="${escHtml(entry.name)}">
          </div>
          <div class="inspector-id-meta">
            <div class="inspector-id-name">${escHtml(entry.name)}</div>
            <div class="inspector-id-badges">
              <span class="meta-chip">${escHtml(leadBadgeText)}</span>
              ${statusPillHtml}
            </div>
          </div>
        </div>
        <p class="inspector-summary-line">${escHtml(calmSummary)}</p>
      </section>

      <!-- Block 2: Primary Actions (2 big unmistakable buttons + Memory Tree when Pando installed + subtle Terminal link) -->
      <section class="inspector-actions-block" aria-label="Primary Actions">
        <button class="btn-primary inspector-primary-btn" id="inspector-resume-session-btn">${escHtml(primarySessionLabel)}</button>
        <button class="btn-teal inspector-primary-btn" id="inspector-ask-steward-btn">Ask Steward / Talk</button>
        ${state.pando.installed ? `
          <button type="button" class="inspector-memory-btn" id="open-memory-tree-btn">
            <span>Explore Memory Tree &rarr;</span>
            <span class="mem-range-pill">${escHtml(resolveBranchForEntry(entry))}</span>
          </button>
        ` : ''}
        <div class="inspector-sublinks">
          <button type="button" class="inspector-text-link" id="open-terminal-overlay-btn">Terminal (T)</button>
          <span>·</span>
          <button type="button" class="inspector-text-link" id="switch-coppice-btn">Sync Native TTY</button>
        </div>
        <div id="coppice-handoff-receipt"></div>
      </section>

      <!-- Block 3: Collapsible Technical Details & Canal Links (collapsed by default) -->
      <details class="inspector-details" id="inspector-tech-details">
        <summary>Technical Details &amp; Canal Links</summary>
        <div class="inspector-details-body">
          <div class="arch-semantics-note">
            Architectural Style: <strong>${escHtml(styleName)}</strong> (gx ${entry.gx}, gy ${entry.gy}; visual landmark only)
          </div>

          <div class="info-box">
            <div class="info-row">
              <span class="info-label">Filesystem Path</span>
              <div>
                <button class="mini-btn" id="copy-path-btn">Copy Path</button>
                <button class="mini-btn" id="copy-deeplink-btn">Deep-Link</button>
              </div>
            </div>
            <div class="path-code">${escHtml(entry.path || '(path unavailable)')}</div>
            ${git.isGitRepo ? `
              <div>
                <div class="info-label">Git · ${escHtml(git.branch || 'main')} (${escHtml(git.commitDate || 'recent')})</div>
                <div class="path-code"><strong>${escHtml(git.commit || '-')}</strong> ${escHtml(git.commitSubject || '')}</div>
              </div>
            ` : ''}
            ${(entry.liveUrl || entry.previewUrl) ? `
              <div>
                ${entry.liveUrl ? `<a class="mini-btn" href="${escHtml(entry.liveUrl)}" target="_blank" rel="noopener">Open Live Site &rarr;</a>` : ''}
                ${entry.previewUrl ? `<a class="mini-btn" href="${escHtml(entry.previewUrl)}" target="_blank" rel="noopener">Open Preview &rarr;</a>` : ''}
              </div>
            ` : ''}
          </div>

          ${entry.isLeadEstate && childRepos.length ? `
            <div class="info-box">
              <div class="info-row">
                <span class="info-label">Child Repositories (${childRepos.length})</span>
                <button class="mini-btn" id="view-full-fs-btn">Show Full Filesystem</button>
              </div>
              <div class="child-repo-list">
                ${childRepos.map(cr => `
                  <button class="child-repo-row" data-child-id="${escHtml(cr.id)}">
                    <span>${escHtml(cr.name)}</span>
                    <span class="child-repo-meta">${cr.isGitRepo ? (cr.isDirty ? 'dirty (' + (cr.dirtyCount || 1) + ')' : (cr.branch || 'clean')) : 'dir'}</span>
                  </button>
                `).join('')}
              </div>
            </div>
          ` : ''}

          ${connected.length ? `
            <div class="info-box">
              <div class="info-label">Canal Links (${connected.length})</div>
              <div class="chip-row">
                ${connected.map(a => {
                  const peer = a.from.id === entry.id ? a.to : a.from;
                  return `<button class="link-chip" data-peer-id="${escHtml(peer.id)}">${escHtml(peer.name)} · ${escHtml(a.label)}</button>`;
                }).join('')}
              </div>
            </div>
          ` : ''}
        </div>
      </details>

      ${entry.isCustomPreview ? `
        <button class="btn-secondary" id="remove-custom-btn">Remove Preview Parcel</button>
      ` : ''}
    `;

    body.querySelector('#inspector-resume-session-btn').onclick = () => {
      setInspectorTab('sessions');
    };

    body.querySelector('#inspector-ask-steward-btn').onclick = () => {
      state.omni.targetMode = 'repo';
      state.omni.pinnedEntry = entry;
      if (state.vw <= 980) {
        // On mobile, lower the bottom-sheet drawer so the bottom Omnibar is immediately unobstructed
        closeInspector();
        state.omni.pinnedEntry = entry;
      }
      updateOmnibarContext();
      const inp = document.getElementById('omni-input');
      if (inp) {
        inp.focus();
        inp.select();
      }
      showToast(`Omnibar targeted at ${entry.name}`);
    };

    body.querySelector('#copy-path-btn').onclick = () => copyText(entry.path || '', 'Filesystem path copied');
    body.querySelector('#copy-deeplink-btn').onclick = () => copyText(deepLinkUrl, 'GUI deep-link URL copied');
    const memTreeBtn = body.querySelector('#open-memory-tree-btn');
    if (memTreeBtn) {
      memTreeBtn.onclick = () => openMemoryLensForEntry(entry);
    }
    body.querySelector('#open-terminal-overlay-btn').onclick = () => openTerminalOverlay(entry);
    body.querySelector('#switch-coppice-btn').onclick = async () => {
      const focusedCtxNow = resolveFocusedSessionForEntry(entry);
      const res = await writeFocusToDaemon(entry, focusedCtxNow);
      const rc = body.querySelector('#coppice-handoff-receipt');
      if (rc) {
        rc.innerHTML = `<div class="receipt-box">${res.synced ? 'Focus synced via /api/focus.\n' : ''}${escHtml(res.command)}</div>`;
      }
    };

    const viewFsBtn = body.querySelector('#view-full-fs-btn');
    if (viewFsBtn) {
      viewFsBtn.onclick = () => setViewMode('filesystem', false);
    }

    body.querySelectorAll('[data-child-id]').forEach(btn => {
      btn.onclick = () => {
        const child = state.allEntries.find(e => e.id === btn.dataset.childId);
        if (child) openBuildingInspector(child, true, 'overview');
      };
    });

    body.querySelectorAll('[data-peer-id]').forEach(btn => {
      btn.onclick = () => {
        const peer = state.entryById.get(btn.dataset.peerId) || state.allEntryById.get(btn.dataset.peerId);
        if (peer) openBuildingInspector(peer, true, 'overview');
      };
    });

    const remBtn = body.querySelector('#remove-custom-btn');
    if (remBtn) {
      remBtn.onclick = () => {
        state.customParcels = state.customParcels.filter(p => p.id !== entry.id);
        saveCustomParcels();
        ingestWorld(state.manifest);
        closeInspector();
        showToast('Preview parcel cleared');
      };
    }
  }

  // --- TAB 2: SESSIONS (pi / omp / agy / claude / codex / opencode / tmux) ---
  function renderSessionsTab(entry) {
    const body = document.getElementById('drawer-body');
    const cached = state.sessionsCache.get(entry.id) || { loading: false, sessions: buildStaticFallbackSessions(entry), error: null };
    const allSessions = cached.sessions || [];
    const filter = state.sessionHarnessFilter || 'ALL';
    const filtered = filter === 'ALL'
      ? allSessions
      : allSessions.filter(s => s.harness === filter);

    const presentHarnesses = [...new Set(allSessions.map(s => s.harness))];

    body.innerHTML = `
      <div class="info-row">
        <span class="info-label">Discovered Threads &amp; Panes (${allSessions.length})</span>
        <div>
          <button class="mini-btn" id="sessions-open-term-btn">Terminal Shadow</button>
          <button class="mini-btn" id="refresh-sessions-btn">${cached.loading ? 'Scanning...' : 'Rescan'}</button>
        </div>
      </div>

      <div class="chip-row" id="harness-filter-row">
        <button class="prompt-chip ${filter === 'ALL' ? 'active' : ''}" data-harness="ALL">All (${allSessions.length})</button>
        ${HARNESS_CATALOG.map(h => {
          const cnt = allSessions.filter(s => s.harness === h.id).length;
          if (cnt === 0 && !presentHarnesses.includes(h.id)) return '';
          return `<button class="prompt-chip ${filter === h.id ? 'active' : ''}" data-harness="${h.id}">${h.id} (${cnt})</button>`;
        }).join('')}
      </div>

      ${filtered.length ? filtered.map((s, idx) => {
        const isFocused = state.focusedSessionId && s.session_id === state.focusedSessionId;
        const hCls = 'h-' + (['sprig','omp','pi','claude','codex','opencode','tmux','coppice'].includes(s.harness) ? s.harness : 'sprig');
        const isLiveAgy = false;
        return `
          <div class="session-card ${isFocused ? 'focused' : ''}">
            <div class="info-row">
              <span class="harness-pill ${hCls}">${escHtml(s.harness)}${isLiveAgy ? ' · LIVE' : ''}</span>
              <span class="session-meta">${escHtml(s.updated_at || 'recent')}</span>
            </div>
            <div class="session-title">${escHtml(s.title)}</div>
            ${s.snippet ? `<div class="session-snippet">${escHtml(s.snippet)}</div>` : ''}
            <div class="cmd-box">${escHtml(s.resume_cmd)}</div>
            <div>
              <button class="btn-primary" data-resume-idx="${idx}">1-Click Resume</button>
              <button class="btn-secondary" data-tui-idx="${idx}">Send to TUI</button>
            </div>
          </div>
        `;
      }).join('') : `
        <div class="wire-cta-card">
          <div class="wire-cta-title">No L1 Agent Sessions Detected for ${escHtml(entry.name)}</div>
          <p class="summary-copy">
            Canopy works cleanly at Level 0 with plain folders. If you use <code>pi</code>, <code>omp</code>, <code>claude</code>, <code>codex</code>, <code>opencode</code>, or <code>tmux</code>, connect the local daemon or open Stack Wiring to discover sessions read-only.
          </p>
          <button class="btn-secondary" id="wire-l1-btn">Wire This Layer &rarr;</button>
        </div>
      `}
    `;

    body.querySelector('#sessions-open-term-btn').onclick = () => openTerminalOverlay(entry);
    body.querySelector('#refresh-sessions-btn').onclick = () => loadSessionsForEntry(entry, true);

    body.querySelectorAll('#harness-filter-row .prompt-chip').forEach(btn => {
      btn.onclick = () => {
        state.sessionHarnessFilter = btn.dataset.harness;
        renderSessionsTab(entry);
      };
    });

    body.querySelectorAll('[data-resume-idx]').forEach(btn => {
      btn.onclick = async () => {
        const s = filtered[Number(btn.dataset.resumeIdx)];
        if (!s) return;
        state.focusedSessionId = s.session_id;
        state.focusedHarness = s.harness;
        state.focusedRepoId = entry.id;
        await copyText(s.resume_cmd, `Copied ${s.harness.toUpperCase()} resume command`);
        if (state.bridge.status === 'live') {
          writeFocusToDaemon(entry, { harness: s.harness, session_id: s.session_id });
        }
      };
    });

    body.querySelectorAll('[data-tui-idx]').forEach(btn => {
      btn.onclick = async () => {
        const s = filtered[Number(btn.dataset.tuiIdx)];
        if (!s) return;
        state.focusedSessionId = s.session_id;
        state.focusedHarness = s.harness;
        state.focusedRepoId = entry.id;
        await writeFocusToDaemon(entry, { harness: s.harness, session_id: s.session_id });
      };
    });

    const wireBtn = body.querySelector('#wire-l1-btn');
    if (wireBtn) wireBtn.onclick = () => openWiringModal('L1');
  }

  // --- TAB 3: MEMORY & STEWARD (L2 Warden, L3 Pando R2, L4 Pure Steward) ---
  function renderMemoryStewardTab(entry) {
    const body = document.getElementById('drawer-body');
    const isLive = state.bridge.status === 'live';
    const wardenActive = isLive && isLayerActive('L2');
    const pandoActive = isLive && isLayerActive('L3');
    const stewardActive = isLive && isLayerActive('L4');
    const git = entry.git || {};

    const defaultPrompt = git.isDirty
      ? `Audit the ${git.dirtyCount || 'dirty'} modified files in ${entry.name} and propose the cleanest commit split.`
      : `Give a concise status check on ${entry.name} and recommend the highest-leverage next step.`;
    const initialReqId = makeRequestId(entry.id);

    body.innerHTML = `
      <!-- L2: Warden -->
      ${wardenActive ? `
        <div class="info-box">
          <div class="info-row">
            <span class="info-label">L2 · Warden Runtime Assurance</span>
            <span class="meta-chip clean">Active</span>
          </div>
          <p class="summary-copy">Z3 policy warden is online and enforcing pre-execution boundaries.</p>
        </div>
      ` : `
        <div class="wire-cta-card">
          <div class="info-row">
            <span class="info-label">L2 · Warden (Optional)</span>
            <span class="meta-chip neutral">${statusLabelText((getLayerState('L2') || {}).status)}</span>
          </div>
          <div class="wire-cta-title">Runtime Policy Assurance</div>
          <p class="summary-copy">Add Z3-verified command envelopes when you want formal safety checks before agent actions.</p>
          <button class="btn-secondary" data-wire-layer="L2">Wire This Layer &rarr;</button>
        </div>
      `}

      <!-- L3: Pando R2 Memory Zoom -->
      ${pandoActive ? `
        <div class="steward-card">
          <div class="steward-card-head">
            <span class="steward-card-title">L3 · Pando R2 Verbatim Zoom</span>
            <span class="meta-chip clean">O(log N) Live</span>
          </div>
          <div>
            <input id="pando-key-input" class="field-input" value="${escHtml(entry.pandoKey || entry.name)}" placeholder="Pando node ID (e.g. 1)">
            <select id="pando-depth-select" class="field-select">
              <option value="1">Depth 1</option>
              <option value="2" selected>Depth 2</option>
              <option value="3">Depth 3</option>
              <option value="4">Depth 4</option>
            </select>
          </div>
          <div>
            <button class="btn-teal" id="pando-zoom-btn">Zoom Verbatim Memory</button>
            ${state.pando.installed ? `<button type="button" class="btn-secondary" id="pando-open-tree-tab-btn">Explore Memory Tree &rarr;</button>` : ''}
          </div>
          <div id="pando-zoom-output">
            ${state.pandoZoomResult ? `<div class="pando-verbatim">${escHtml(state.pandoZoomResult)}</div>` : ''}
          </div>
        </div>
      ` : `
        <div class="wire-cta-card">
          <div class="info-row">
            <span class="info-label">L3 · Pando R2 Memory (Optional)</span>
            <span class="meta-chip neutral">${statusLabelText((getLayerState('L3') || {}).status)}</span>
          </div>
          <div class="wire-cta-title">O(log N) Verbatim Memory Drill-Down</div>
          <p class="summary-copy">Connect Pando R2 to zoom from concise project summaries down to exact verbatim logs without context bloat.</p>
          <button class="btn-secondary" data-wire-layer="L3">Wire This Layer &rarr;</button>
        </div>
      `}

      <!-- L4: Pure Steward Stateless Dispatch -->
      ${stewardActive ? `
        <div class="steward-card">
          <div class="steward-card-head">
            <span class="steward-card-title">L4 · Pure Steward Dispatch</span>
            <span class="meta-chip clean">Stateless Live</span>
          </div>
          <div class="steward-arch-note">
            1 fresh stateless call per event · idempotent <code>--request-id</code> · strict &lt; 7 KiB payload cap (7168 B).
          </div>
          <div class="chip-row" id="prompt-chips">
            <button class="prompt-chip" data-tpl="status">Status Check</button>
            <button class="prompt-chip" data-tpl="dirty">Audit Dirty Files</button>
            <button class="prompt-chip" data-tpl="roadmap">Roadmap Next Step</button>
          </div>
          <textarea id="steward-msg" class="msg-area" placeholder="Write a concise directive for Steward...">${escHtml(defaultPrompt)}</textarea>
          <div class="msg-footer">
            <span id="byte-counter">0 / ${MAX_SEND_BYTES} B</span>
            <span>id: <code id="req-id-display">${escHtml(initialReqId.slice(0, 26))}</code></span>
          </div>
          <div>
            <button class="btn-primary" id="send-steward-btn">Dispatch to Steward</button>
            <button class="btn-secondary" id="run-once-btn">Run One Turn</button>
          </div>
          <div id="steward-receipt"></div>
          <div id="inspector-steward-feed"></div>
        </div>
      ` : `
        <div class="wire-cta-card">
          <div class="info-row">
            <span class="info-label">L4 · Pure Steward (Optional)</span>
            <span class="meta-chip neutral">${statusLabelText((getLayerState('L4') || {}).status)}</span>
          </div>
          <div class="wire-cta-title">Stateless Idempotent Event Queue</div>
          <p class="summary-copy">Wire Pure Steward to dispatch &lt; 7 KiB directives with idempotent request IDs and inspect live inbox, ledger, and cost telemetry. Canopy never fakes Steward calls.</p>
          <div>
            <button class="btn-secondary" data-wire-layer="L4">Wire This Layer &rarr;</button>
            <button class="mini-btn" id="copy-steward-cli-btn">Copy CLI Send Snippet</button>
          </div>
        </div>
      `}
    `;

    body.querySelectorAll('[data-wire-layer]').forEach(btn => {
      btn.onclick = () => openWiringModal(btn.dataset.wireLayer);
    });

    const copyCliBtn = body.querySelector('#copy-steward-cli-btn');
    if (copyCliBtn) {
      copyCliBtn.onclick = () => {
        const header = `[Canopy | ${entry.name}] (path: ${entry.path})`;
        const cmd = `daisugi steward send --from canopy --source owner --request-id ${initialReqId} "${header}\n${defaultPrompt}"`;
        copyText(cmd, 'Pure Steward CLI command copied');
      };
    }

    // Wire Pando Zoom if active
    const pandoTreeTabBtn = body.querySelector('#pando-open-tree-tab-btn');
    if (pandoTreeTabBtn) {
      pandoTreeTabBtn.onclick = () => openMemoryLensForEntry(entry);
    }
    const pandoBtn = body.querySelector('#pando-zoom-btn');
    if (pandoBtn) {
      pandoBtn.onclick = async () => {
        const keyVal = (body.querySelector('#pando-key-input').value || '').trim();
        const depthVal = body.querySelector('#pando-depth-select').value || '2';
        const outEl = body.querySelector('#pando-zoom-output');
        if (!keyVal) {
          outEl.innerHTML = '<div class="receipt-box warn">Enter a Pando key to zoom.</div>';
          return;
        }
        pandoBtn.disabled = true;
        pandoBtn.textContent = 'Zooming...';
        try {
          const qs = new URLSearchParams({ key: keyVal, depth: depthVal });
          const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/pando/zoom?${qs.toString()}`, { cache: 'no-store' }, 10000);
          const data = await res.json();
          if (!res.ok || (data && data.ok === false)) {
            const errMsg = (data && (data.error || data.stderr)) || ('HTTP ' + res.status);
            outEl.innerHTML = `<div class="receipt-box err">Pando zoom failed: ${escHtml(errMsg)}</div>`;
            return;
          }
          const text = typeof data === 'string'
            ? data
            : (data.content || data.verbatim || data.output || data.stdout || JSON.stringify(data, null, 2));
          state.pandoZoomResult = text;
          outEl.innerHTML = `<div class="pando-verbatim">${escHtml(text)}</div>`;
        } catch (err) {
          outEl.innerHTML = `<div class="receipt-box err">Pando zoom failed: ${escHtml(err.message)}</div>`;
        } finally {
          pandoBtn.disabled = false;
          pandoBtn.textContent = 'Zoom Verbatim Memory';
        }
      };
    }

    // Wire Pure Steward if active
    if (stewardActive) {
      const msgEl = body.querySelector('#steward-msg');
      const byteEl = body.querySelector('#byte-counter');
      const sendBtn = body.querySelector('#send-steward-btn');
      const runBtn = body.querySelector('#run-once-btn');
      const receiptEl = body.querySelector('#steward-receipt');
      let currentReqId = initialReqId;

      function updateByteCounter() {
        const header = `[Canopy | ${entry.hasJd ? 'JD ' + entry.jdId + ' | ' : ''}${entry.name}] (path: ${entry.path})\n`;
        const bytes = new TextEncoder().encode(header + msgEl.value).length;
        byteEl.textContent = `${bytes} / ${MAX_SEND_BYTES} B`;
        byteEl.style.color = bytes > MAX_SEND_BYTES ? 'var(--terra)' : 'var(--mute)';
        return bytes;
      }
      msgEl.addEventListener('input', updateByteCounter);
      updateByteCounter();
      updateInspectorStewardFeed();

      body.querySelectorAll('#prompt-chips .prompt-chip').forEach(btn => {
        btn.onclick = () => {
          const t = btn.dataset.tpl;
          if (t === 'status') {
            msgEl.value = `Status check for ${entry.name} (${entry.path}): summarize latest state, blockers, and test health.`;
          } else if (t === 'dirty') {
            msgEl.value = `Inspect dirty files and git diff in ${entry.name} (${entry.path}); list what to commit vs clean up.`;
          } else {
            msgEl.value = `Propose the single highest-leverage next step for ${entry.name} with clear verification criteria.`;
          }
          currentReqId = makeRequestId(entry.id);
          const ridEl = body.querySelector('#req-id-display');
          if (ridEl) ridEl.textContent = currentReqId.slice(0, 26);
          updateByteCounter();
        };
      });

      sendBtn.onclick = async () => {
        const bytes = updateByteCounter();
        if (bytes > MAX_SEND_BYTES) {
          receiptEl.innerHTML = `<div class="receipt-box err">Payload is ${bytes} B (exceeds 7168 B Pure Steward cap). Save large context to a file and reference its path.</div>`;
          return;
        }
        sendBtn.disabled = true;
        sendBtn.textContent = 'Queueing...';
        try {
          const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/steward/send`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
              project_id: entry.id,
              project_name: entry.name,
              path: entry.path,
              message: msgEl.value.trim(),
              request_id: currentReqId
            })
          }, 12000);
          const data = await res.json();
          if (data.ok) {
            receiptEl.innerHTML = `<div class="receipt-box">${escHtml(data.stdout || 'queued')} (${data.payload_bytes || bytes} B · id=${escHtml(data.request_id || currentReqId)})</div>`;
            currentReqId = makeRequestId(entry.id);
            const ridEl = body.querySelector('#req-id-display');
            if (ridEl) ridEl.textContent = currentReqId.slice(0, 26);
            fetchStewardState();
          } else {
            receiptEl.innerHTML = `<div class="receipt-box err">${escHtml(data.error || data.stderr || 'Dispatch error')}</div>`;
          }
        } catch (err) {
          receiptEl.innerHTML = `<div class="receipt-box err">Dispatch request failed: ${escHtml(err.message)}</div>`;
        } finally {
          sendBtn.disabled = false;
          sendBtn.textContent = 'Dispatch to Steward';
        }
      };

      runBtn.onclick = async () => {
        runBtn.disabled = true;
        runBtn.textContent = 'Running...';
        receiptEl.innerHTML = '<div class="receipt-box warn">Executing one fresh stateless Steward turn (daisugi steward run-once)...</div>';
        try {
          const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/steward/run-once`, { method: 'POST' }, 125000);
          const data = await res.json();
          if (data.ok) {
            receiptEl.innerHTML = `<div class="receipt-box">${escHtml(data.stdout || 'Stateless turn complete.')}</div>`;
            fetchStewardState();
          } else {
            receiptEl.innerHTML = `<div class="receipt-box warn">${escHtml(data.hint || data.stderr || data.stdout || 'run-once rc=' + data.returncode)}</div>`;
          }
        } catch (err) {
          receiptEl.innerHTML = `<div class="receipt-box err">run-once failed: ${escHtml(err.message)}</div>`;
        } finally {
          runBtn.disabled = false;
          runBtn.textContent = 'Run One Turn';
        }
      };
    }
  }

  function updateInspectorStewardFeed() {
    const el = document.getElementById('inspector-steward-feed');
    if (!el || !state.bridge.stewardState) return;
    const inbox = state.bridge.stewardState.inbox || [];
    const ledger = state.bridge.stewardState.ledger || [];
    const cost = state.bridge.stewardState.cost || {};
    const dollars = typeof cost.dollars === 'number' ? '$' + cost.dollars.toFixed(4) : '$0.0000';
    el.innerHTML = `
      <div class="info-row">
        <span class="info-label">Inbox (${inbox.length}) · Ledger (${ledger.length}) · Spend ${escHtml(dollars)}</span>
      </div>
      <div class="ledger-list">
        ${inbox.slice(-3).reverse().map(m => `
          <div class="ledger-row">${escHtml(String(m.body || m.message || JSON.stringify(m)).slice(0, 120))}</div>
        `).join('') || '<div class="ledger-row">Inbox is empty.</div>'}
      </div>
    `;
  }

  // Developable Empty Parcel Studio
  function openParcelInspector(parcel) {
    state.selectedParcel = parcel;
    state.selectedEntry = null;
    document.body.classList.add('drawer-open');
    document.getElementById('inspector-drawer').classList.add('open');
    document.getElementById('drawer-tabs').classList.add('hidden');

    document.getElementById('drawer-kicker').textContent = `DEVELOPABLE HILLSIDE PARCEL · gx ${parcel.gx}, gy ${parcel.gy}`;
    document.getElementById('drawer-title').textContent = parcel.label;

    let chosenSprite = Object.keys(state.spritesMeta)[0] || 'b07';
    if (state.spritesMeta.b07) chosenSprite = 'b07';
    const spritesList = Object.values(state.spritesMeta);

    const body = document.getElementById('drawer-body');
    body.innerHTML = `
      <p class="summary-copy">
        This sunlit terraced meadow parcel is surveyed for organic workspace growth. Assign a quarter and architectural archetype to preview how Canopy expands into the hillside.
      </p>

      <div class="info-box">
        <div class="info-label">1. Assign Quarter &amp; Project Name</div>
        <select id="parcel-quarter" class="field-select">
          ${state.quarters.map(qr => `
            <option value="${escHtml(qr.id)}" ${qr.id === parcel.suggestedQuarter ? 'selected' : ''}>${escHtml(qr.banner)} (${escHtml(qr.name)})</option>
          `).join('')}
        </select>
        <input id="parcel-name" class="field-input" placeholder="e.g. Solar Archive Conservatory" value="">
      </div>

      <div class="info-box">
        <div class="info-label">2. Choose Architectural Archetype</div>
        <div class="archetype-grid" id="arch-grid">
          ${spritesList.map(sp => `
            <button type="button" class="arch-opt ${sp.id === chosenSprite ? 'selected' : ''}" data-sp="${escHtml(sp.id)}">
              <img src="./${escHtml(preferredAssetPath(sp))}" alt="${escHtml(sp.label)}">
              <span>${escHtml(sp.label)}</span>
            </button>
          `).join('')}
        </div>
      </div>

      <button class="btn-primary" id="build-parcel-btn">Develop Preview Building Here</button>
    `;

    body.querySelectorAll('.arch-opt').forEach(btn => {
      btn.onclick = () => {
        chosenSprite = btn.dataset.sp;
        body.querySelectorAll('.arch-opt').forEach(b => b.classList.toggle('selected', b.dataset.sp === chosenSprite));
      };
    });

    body.querySelector('#build-parcel-btn').onclick = () => {
      const qid = body.querySelector('#parcel-quarter').value;
      const name = body.querySelector('#parcel-name').value.trim() || parcel.label;
      const slug = name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '') || 'parcel';
      const spMeta = state.spritesMeta[chosenSprite] || { label: 'Martian Biodome', relativePath: 'assets/sprites/b07.png' };

      const newEntry = {
        id: `preview-${slug}-${parcel.gx}-${parcel.gy}`,
        jdId: '',
        hasJd: false,
        name,
        path: `${(state.manifest && state.manifest.root) || '~/work'}/${slug}`,
        quarterId: qid,
        para: '',
        kind: 'preview-parcel',
        lead: '',
        summary: `Surveyed preview building placed on ${parcel.label} (gx ${parcel.gx}, gy ${parcel.gy}). Stored locally in browser preview state.`,
        git: { isGitRepo: false },
        gx: parcel.gx,
        gy: parcel.gy,
        spriteId: chosenSprite,
        spriteFile: spMeta.relativePath,
        spriteName: spMeta.label,
        isHero: false,
        scale: 0.98,
        elevation: Math.max(0, Math.round(parcel.elev || 0)),
        isCustomPreview: true,
        pandoKey: slug,
        sessionCount: 0,
        inlineSessions: []
      };

      state.customParcels.push(newEntry);
      saveCustomParcels();
      ingestWorld(state.manifest);
      openBuildingInspector(newEntry, true, 'overview');
      showToast(`Developed ${name} on (${parcel.gx}, ${parcel.gy})`);
    };

    flyToGrid(parcel.gx, parcel.gy, parcel.elev || 0, Math.max(state.zoom, 0.95));
  }

  // =========================================================================
  // 12. MODULAR STACK WIRING STUDIO MODAL (L0-L4 + BRIDGE URL + PWA INSTALL)
  // =========================================================================
  function openWiringModal(focusLayerId = null) {
    state.bridge.modalOpen = true;
    if (focusLayerId) state.bridge.expandedLayer = String(focusLayerId).toUpperCase();
    document.getElementById('wiring-modal-backdrop').classList.add('open');
    renderWiringModal();
  }

  function closeWiringModal() {
    state.bridge.modalOpen = false;
    document.getElementById('wiring-modal-backdrop').classList.remove('open');
  }

  function renderWiringModal() {
    const body = document.getElementById('wiring-modal-body');
    const stack = state.bridge.stack || buildDefaultStack(state.bridge.status === 'live');
    const levels = stack.levels || [];
    const isLive = state.bridge.status === 'live';
    const currentBridgeDisplay = state.bridge.customUrl || (state.bridge.baseUrl !== null ? (state.bridge.baseUrl || location.origin) : 'http://127.0.0.1:8096');

    body.innerHTML = `
      <div class="bridge-config-bar">
        <div class="info-row">
          <span class="info-label">Canopy Daemon Bridge URL (Desktop / Tailscale PWA)</span>
          <span class="meta-chip ${isLive ? 'clean' : 'dirty'}">${isLive ? 'Connected Live' : (navigator.onLine ? 'Static Preview · Daemon Offline' : 'Offline Cache')}</span>
        </div>
        <div class="bridge-input-row">
          <input id="bridge-url-input" class="field-input" value="${escHtml(state.bridge.customUrl || '')}" placeholder="Default: same-origin / http://127.0.0.1:8096 (or http://100.x.y.z:8096)">
          <button class="btn-teal" id="bridge-connect-btn">Save &amp; Connect</button>
          <button class="btn-secondary" id="bridge-reset-btn">Reset</button>
          ${state.deferredInstallPrompt ? `<button class="btn-primary" id="pwa-install-btn">Install PWA</button>` : ''}
        </div>
        <p class="summary-copy">
          Active endpoint: <code>${escHtml(currentBridgeDisplay)}</code> · World source: <strong>${escHtml(state.worldSource)}</strong> · Zero lock-in: point <code>canopy_daemon.py --root ~/work</code> at any folder of repos.
        </p>
      </div>

      <div class="runtime-policy-card" id="wiring-runtime-card">
        <div class="info-row">
          <div>
            <div class="layer-code">STATELESS RUNTIME · ZERO HARDCODED CLI</div>
            <div class="layer-name">Agent Harness &amp; Warden Policy</div>
          </div>
          <button type="button" class="omni-warden-chip ${state.runtime.wardenEnforce ? 'enforced' : ''}" id="wiring-warden-toggle" aria-pressed="${state.runtime.wardenEnforce ? 'true' : 'false'}">
            ${state.runtime.wardenEnforce ? 'Shield · Warden: ENFORCE' : 'Warden: OFF'}
          </button>
        </div>
        <p class="summary-copy">
          Backed by <code>GET /api/harnesses</code>. Select any installed CLI for stateless turns; missing binaries stay clearly disabled. Warden defaults to OFF so local implementation is never blocked.
        </p>
        <div class="harness-opt-grid">
          ${(state.runtime.harnesses || []).map(h => {
            const isSel = state.runtime.harness === h.id;
            const isReady = Boolean(h.installed);
            return `
              <button type="button" class="harness-opt-btn ${isSel ? 'active' : ''}" data-select-harness="${escHtml(h.id)}" ${isReady ? '' : 'disabled'}>
                <div class="harness-opt-top">
                  <span>${escHtml(h.label)}</span>
                  <span class="meta-chip ${isReady ? 'clean' : 'neutral'}">${isReady ? 'Ready' : 'Missing'}</span>
                </div>
                <div class="harness-opt-sub">${escHtml(h.binary || h.id)}${h.supports_stateless ? ' · stateless' : ''}</div>
              </button>
            `;
          }).join('')}
        </div>
        <div>
          <div>Coworker 3-Minute Stateless Quickstart</div>
          <div>1. Install core Go binaries: <code>git clone https://github.com/levitatingflyfisher/openDaisugi.git &amp;&amp; cd openDaisugi &amp;&amp; ./scripts/install.sh --core-only</code></div>
          <div>2. Run stateless API turns with Pando R2: <code>sprig -wire openai -pando-store work "summarize repo"</code> (or <code>-wire anthropic</code> / <code>-route auto</code>).</div>
          <div>3. Distill memory and check compression: <code>daisugi pando tend --profile local --max 25 --yes &amp;&amp; daisugi pando status</code>.</div>
        </div>
      </div>

      <div class="layer-grid">
        ${levels.map(layer => {
          const lid = String(layer.level || layer.code || layer.id || '').toUpperCase();
          const modId = String(layer.module_id || layer.id || lid);
          const stKind = normalizeStatusKind(layer.status);
          const stText = statusLabelText(layer.status);
          const isOpen = state.bridge.expandedLayer === lid || state.bridge.expandedLayer === modId.toUpperCase();
          const cmds = Array.isArray(layer.commands) ? layer.commands : [];
          const dryOut = state.bridge.setupPreviews[lid] || '';

          return `
            <div class="layer-card ${stKind}">
              <div class="layer-head">
                <div>
                  <div class="layer-code">${escHtml(layer.code || lid)}</div>
                  <div class="layer-name">${escHtml(layer.name)}</div>
                </div>
                <span class="layer-status st-${stKind}">${escHtml(stText)}</span>
              </div>
              <p class="summary-copy">${escHtml(layer.detail || '')}</p>

              ${Array.isArray(layer.harnesses) && layer.harnesses.length ? `
                <div class="pill-row">
                  ${layer.harnesses.map(h => {
                    const hSt = normalizeStatusKind(h.status);
                    const hCls = hSt === 'active' ? 'clean' : (hSt === 'available' ? 'dirty' : 'neutral');
                    const hCnt = h.sessions ? ` (${h.sessions})` : '';
                    return `<span class="meta-chip ${hCls}">${escHtml(h.id)}${hCnt}</span>`;
                  }).join('')}
                </div>
              ` : ''}

              <div>
                <button class="mini-btn" data-toggle-layer="${escHtml(lid)}">${isOpen ? 'Hide Setup' : 'Setup &amp; Commands'}</button>
                <button class="mini-btn" data-dryrun-layer="${escHtml(lid)}" data-mod-id="${escHtml(modId)}">Dry-Run Check</button>
              </div>

              <div class="layer-setup-drawer ${isOpen ? 'open' : ''}" id="setup-drawer-${escHtml(lid)}">
                ${cmds.map((c, ci) => `
                  <div class="cmd-box">${escHtml(c)}</div>
                  <button class="mini-btn" data-copy-cmd="${escHtml(lid)}::${ci}">Copy Command</button>
                `).join('') || '<div class="summary-copy">No extra setup required for this layer.</div>'}
                ${dryOut ? `<div class="receipt-box">${escHtml(dryOut)}</div>` : ''}
              </div>
            </div>
          `;
        }).join('')}
      </div>

      <div class="info-box">
        <div class="info-row">
          <span class="info-label">Verification Proofs &amp; Audit Reports</span>
          <span class="meta-chip clean">Canopy Pristine v8.5</span>
        </div>
        <div class="chip-row">
          <a class="mini-btn" href="./docs/FORMAL-PROOFS.md" target="_blank" rel="noopener">Z3 + Lean Formal Proofs</a>
          <a class="mini-btn" href="./docs/FUZZ-AND-BUGHUNT-REPORT.md" target="_blank" rel="noopener">10k Fuzz &amp; Audit Report</a>
          <a class="mini-btn" href="./docs/FTU-MATRIX-REPORT.md" target="_blank" rel="noopener">4-Persona FTU Matrix</a>
          <a class="mini-btn" href="./docs/COPPICE-SHADOW-SPEC.md" target="_blank" rel="noopener">Coppice Shadow Spec</a>
        </div>
      </div>
    `;

    // Wire stateless harness & warden controls inside Stack Studio
    const wiringWardenBtn = body.querySelector('#wiring-warden-toggle');
    if (wiringWardenBtn) {
      wiringWardenBtn.onclick = () => {
        toggleWardenPolicy();
        renderWiringModal();
      };
    }
    body.querySelectorAll('[data-select-harness]').forEach(btn => {
      btn.onclick = () => {
        if (btn.disabled) return;
        setSelectedHarness(btn.dataset.selectHarness);
        renderWiringModal();
      };
    });

    // Wire bridge config controls
    body.querySelector('#bridge-connect-btn').onclick = async () => {
      const val = body.querySelector('#bridge-url-input').value.trim();
      saveBridgeConfig(val);
      const ok = await probeDaemon(true, true);
      if (ok) fitCameraTo('ALL', false);
    };

    body.querySelector('#bridge-reset-btn').onclick = async () => {
      saveBridgeConfig('');
      body.querySelector('#bridge-url-input').value = '';
      await probeDaemon(true, true);
    };

    const installBtn = body.querySelector('#pwa-install-btn');
    if (installBtn && state.deferredInstallPrompt) {
      installBtn.onclick = async () => {
        state.deferredInstallPrompt.prompt();
        await state.deferredInstallPrompt.userChoice;
        state.deferredInstallPrompt = null;
        renderWiringModal();
      };
    }

    // Wire per-layer toggles, copy, and dry-run previews
    body.querySelectorAll('[data-toggle-layer]').forEach(btn => {
      btn.onclick = () => {
        const lid = btn.dataset.toggleLayer;
        state.bridge.expandedLayer = state.bridge.expandedLayer === lid ? null : lid;
        renderWiringModal();
      };
    });

    body.querySelectorAll('[data-copy-cmd]').forEach(btn => {
      btn.onclick = () => {
        const [lid, ci] = btn.dataset.copyCmd.split('::');
        const layer = levels.find(l => String(l.level || l.code || l.id || '').toUpperCase() === lid);
        const cmd = layer && layer.commands && layer.commands[Number(ci)];
        if (cmd) copyText(cmd, `${lid} setup command copied`);
      };
    });

    body.querySelectorAll('[data-dryrun-layer]').forEach(btn => {
      btn.onclick = async () => {
        const lid = btn.dataset.dryrunLayer;
        const modId = btn.dataset.modId || lid;
        state.bridge.expandedLayer = lid;
        const layer = levels.find(l => String(l.level || l.code || l.id || '').toUpperCase() === lid);
        if (state.bridge.status === 'live') {
          try {
            const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/setup/preview`, {
              method: 'POST',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify({ module_id: modId, layer: lid })
            }, 6000);
            if (res.ok) {
              const data = await res.json();
              const lines = [];
              if (data.title || data.module_id) lines.push(`[Dry-Run: ${data.title || data.module_id}]`);
              if (data.summary) lines.push(data.summary);
              if (Array.isArray(data.commands) && data.commands.length) {
                lines.push(...data.commands.map(c => '$ ' + c));
              }
              state.bridge.setupPreviews[lid] = lines.length ? lines.join('\n') : (data.preview || data.stdout || JSON.stringify(data, null, 2));
              renderWiringModal();
              return;
            }
          } catch (_) {}
        }
        const sample = (layer && layer.commands && layer.commands[0]) || 'python3 canopy_daemon.py --root ~/work';
        state.bridge.setupPreviews[lid] = `[Dry-Run Plan for ${lid}]\nStatus: ${statusLabelText(layer && layer.status)}\nNext command:\n$ ${sample}`;
        renderWiringModal();
      };
    });
  }

  // =========================================================================
  // 13. SEARCH, CLIPBOARD & TOAST UTILITIES
  // =========================================================================
  let toastTimer = null;
  function showToast(msg) {
    const t = document.getElementById('toast');
    t.textContent = msg;
    t.classList.add('show');
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => t.classList.remove('show'), 2500);
  }

  async function copyText(str, msg) {
    try {
      await navigator.clipboard.writeText(str);
      showToast(msg || 'Copied to clipboard');
    } catch (_) {
      const ta = document.createElement('textarea');
      ta.value = str;
      document.body.appendChild(ta);
      ta.select();
      document.execCommand('copy');
      ta.remove();
      showToast(msg || 'Copied to clipboard');
    }
  }

  function updateSearch(query) {
    const resEl = document.getElementById('search-results');
    const q = query.trim().toLowerCase();
    if (!q) {
      resEl.classList.remove('open');
      state.searchMatches = [];
      state.searchIndex = -1;
      return;
    }

    // Search across both active leads and full filesystem entries (deduplicated)
    const allMap = new Map();
    for (const e of state.entries) allMap.set(e.id, e);
    for (const e of state.allEntries) if (!allMap.has(e.id)) allMap.set(e.id, e);
    for (const e of state.customParcels) if (!allMap.has(e.id)) allMap.set(e.id, e);
    const all = [...allMap.values()];
    const scored = [];
    for (const e of all) {
      const hay = `${e.jdId} ${e.id} ${e.name} ${e.path} ${e.lead || ''} ${e.summary || ''} ${e.quarterId}`.toLowerCase();
      let score = 0;
      if (e.jdId && e.jdId.toLowerCase().startsWith(q)) score += 100;
      else if (e.name.toLowerCase().startsWith(q)) score += 90;
      else if (e.name.toLowerCase().includes(q)) score += 70;
      else if (hay.includes(q)) score += 40;
      if (score > 0) scored.push({ e, score });
    }

    scored.sort((a, b) => b.score - a.score || a.e.name.localeCompare(b.e.name));
    state.searchMatches = scored.slice(0, 12).map(s => s.e);
    state.searchIndex = state.searchMatches.length ? 0 : -1;

    if (!state.searchMatches.length) {
      resEl.innerHTML = '<div>No matching projects found.</div>';
      resEl.classList.add('open');
      return;
    }

    resEl.innerHTML = state.searchMatches.map((e, idx) => {
      const qr = state.quarterById.get(e.quarterId);
      const col = qr ? qr.dayColor : '#137f84';
      const gitTag = e.git && e.git.isGitRepo ? (e.git.isDirty ? 'dirty' : 'git') : (e.kind || 'dir');
      return `
        <button class="search-item ${idx === 0 ? 'selected' : ''}" data-idx="${idx}" role="option">
          <span class="search-item-main">
            <span class="q-dot"></span>
            ${e.hasJd ? `<span class="search-item-jd">${escHtml(e.jdId)}</span>` : ''}
            <span class="search-item-name">${escHtml(e.name)}</span>
          </span>
          <span class="search-item-meta">${escHtml(gitTag)}</span>
        </button>
      `;
    }).join('');
    resEl.classList.add('open');

    resEl.querySelectorAll('.search-item').forEach(btn => {
      btn.onclick = () => selectSearchResult(Number(btn.dataset.idx));
    });
  }

  function selectSearchResult(idx) {
    const entry = state.searchMatches[idx];
    if (!entry) return;
    document.getElementById('search-results').classList.remove('open');
    document.getElementById('search-input').value = '';
    document.getElementById('search-input').blur();
    openBuildingInspector(entry, true, 'overview');
  }

  // =========================================================================
  // 13.5 IN-BROWSER COPPICE TERMINAL SHADOW OVERLAY (3-PANE SWISS TUI)
  // =========================================================================
  function getTerminalProjectsList() {
    const base = state.entries.length ? state.entries : state.allEntries;
    const q = (state.terminal.filter || '').trim().toLowerCase();
    if (!q) return base;
    return base.filter(e => {
      const hay = `${e.id} ${e.name} ${e.primaryRepoName || ''} ${e.lead || ''} ${e.path || ''} ${e.quarterId || ''}`.toLowerCase();
      return hay.includes(q);
    });
  }

  function getTerminalFocusedEntry() {
    const list = getTerminalProjectsList();
    if (!list.length) return null;
    const found = list.find(e => e.id === state.terminal.selectedId);
    if (found) return found;
    state.terminal.selectedId = list[0].id;
    return list[0];
  }

  function openTerminalOverlay(focusEntry = null) {
    const target = focusEntry || state.selectedEntry || state.entries[0] || state.allEntries[0] || null;
    state.terminal.open = true;
    state.terminal.filter = '';
    if (target) state.terminal.selectedId = target.id;
    state.terminal.pandoOutput = '';
    state.terminal.stewardReceipt = '';

    const backdrop = document.getElementById('term-overlay-backdrop');
    backdrop.classList.add('open');
    const filterEl = document.getElementById('term-filter-input');
    if (filterEl) filterEl.value = '';

    const focused = getTerminalFocusedEntry();
    if (focused) {
      loadSessionsForEntry(focused, false);
      syncTerminalFocusSilent(focused);
    }
    renderTerminalOverlay();
  }

  function closeTerminalOverlay(glideToFocused = false) {
    const focused = glideToFocused ? getTerminalFocusedEntry() : null;
    state.terminal.open = false;
    document.getElementById('term-overlay-backdrop').classList.remove('open');
    if (state.activeLens === 'terminal') {
      state.activeLens = 'city';
      syncLensButtons();
    }
    if (glideToFocused && focused) {
      openBuildingInspector(focused, true, 'overview');
      showToast(`Glided to ${focused.name}`);
    }
  }

  async function syncTerminalFocusSilent(entry) {
    if (!entry) return;
    state.terminal.lastSyncedAt = new Date().toLocaleTimeString();
    if (state.bridge.status !== 'live') return;
    try {
      await fetchWithTimeout(`${state.bridge.baseUrl}/api/focus`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          version: 1,
          repo_id: entry.repo_id || entry.id,
          repo_path: entry.path || '',
          pando_key: entry.pandoKey || entry.primaryRepoName || entry.name,
          source: 'tui',
          updated_at: new Date().toISOString()
        })
      }, 2500);
    } catch (_) {}
  }

  function selectTerminalEntry(entry) {
    if (!entry) return;
    state.terminal.selectedId = entry.id;
    state.terminal.pandoOutput = '';
    state.terminal.stewardReceipt = '';
    loadSessionsForEntry(entry, false);
    syncTerminalFocusSilent(entry);
    renderTerminalOverlay();
  }

  function moveTerminalSelection(delta) {
    const list = getTerminalProjectsList();
    if (!list.length) return;
    let idx = list.findIndex(e => e.id === state.terminal.selectedId);
    if (idx < 0) idx = 0;
    const nextIdx = (idx + delta + list.length) % list.length;
    selectTerminalEntry(list[nextIdx]);
    const activeRow = document.querySelector('#term-pane1-list .term-proj-row.active');
    if (activeRow) activeRow.scrollIntoView({ block: 'nearest' });
  }

  function renderTerminalOverlay() {
    if (!state.terminal.open) return;
    const list = getTerminalProjectsList();
    const focused = getTerminalFocusedEntry();
    const isLive = state.bridge.status === 'live';

    document.getElementById('term-pane1-title').textContent = state.viewMode === 'leads'
      ? 'Workshop Leads'
      : 'Repositories';
    document.getElementById('term-pane1-count').textContent = String(list.length);
    document.getElementById('term-sync-badge').textContent = isLive
      ? `focus.json synced · ${state.terminal.lastSyncedAt || 'live'}`
      : 'static preview · focus ready';

    const stack = state.bridge.stack || buildDefaultStack(isLive);
    const activeLevels = (stack.levels || []).filter(l => normalizeStatusKind(l.status) === 'active').length;
    const footerStackEl = document.getElementById('term-footer-stack');
    if (footerStackEl) {
      footerStackEl.textContent = isLive ? `L0-L4 Stack (${activeLevels || 5} Active)` : 'L0-L4 Stack (Preview)';
    }
    const footerSyncEl = document.getElementById('term-footer-sync');
    if (footerSyncEl) {
      footerSyncEl.textContent = isLive ? 'focus.json synced' : 'focus.json ready';
    }

    const focusToken = focused ? (focused.repo_id || focused.id) : 'openDaisugi';
    const nativeCmd = `canopy-tui --focus ${shellQuote(focusToken)}`;
    document.getElementById('term-footer-cmd').textContent = nativeCmd;

    // Left Pane (240px): Simple scannable list of Leads / Repos
    const pane1 = document.getElementById('term-pane1-list');
    pane1.innerHTML = list.length ? list.map(e => {
      const isAct = focused && e.id === focused.id;
      const dirty = e.git && e.git.isDirty;
      const badge = e.isLeadEstate
        ? `${e.childRepoCount || 0}r`
        : (dirty ? `*${e.git.dirtyCount || 1}` : (e.git && e.git.isGitRepo ? 'git' : 'dir'));
      return `
        <button class="term-proj-row ${isAct ? 'active' : ''}" data-term-id="${escHtml(e.id)}">
          <span class="term-proj-name">${isAct ? '> ' : '  '}${escHtml(e.name)}</span>
          <span>${escHtml(badge)}</span>
        </button>
      `;
    }).join('') : '<div>No matching projects.</div>';

    pane1.querySelectorAll('[data-term-id]').forEach(btn => {
      btn.onclick = () => {
        const hit = list.find(e => e.id === btn.dataset.termId);
        if (hit) selectTerminalEntry(hit);
      };
    });

    renderTerminalPane2();
  }

  function renderTerminalPane2() {
    const focused = getTerminalFocusedEntry();
    const pane2 = document.getElementById('term-pane2-body');
    if (!focused) {
      pane2.innerHTML = '<div>Select a lead or repository on the left.</div>';
      return;
    }

    const cached = state.sessionsCache.get(focused.id) || { loading: false, sessions: buildStaticFallbackSessions(focused) };
    const sessions = cached.sessions || [];
    const git = focused.git || {};
    const isLive = state.bridge.status === 'live';

    document.getElementById('term-pane2-title').textContent = focused.name;
    document.getElementById('term-pane2-meta').textContent = `${sessions.length} live session${sessions.length === 1 ? '' : 's'}`;

    const gitLabel = git.isGitRepo
      ? (git.isDirty ? `dirty (${git.dirtyCount || 1}) · ${git.branch || 'main'}` : `clean · ${git.branch || 'main'}`)
      : 'folder';

    pane2.innerHTML = `
      <!-- 1. Focused Project Title + Git Badge -->
      <div class="term-focus-hero">
        <div>
          <div class="term-focus-title">${escHtml(focused.name)}</div>
          <div class="term-focus-sub">${escHtml(focused.path || '(path unavailable)')}${focused.lead ? ' · Lead: ' + escHtml(focused.lead) : ''}</div>
        </div>
        <span class="term-git-pill ${git.isDirty ? 'dirty' : ''}">${escHtml(gitLabel)}</span>
      </div>

      <!-- 2. Live Sessions (1-Click Resume) -->
      <div class="term-box">
        <div class="term-kv">
          <span>LIVE SESSIONS · 1-CLICK RESUME</span>
          <span>${cached.loading ? 'scanning...' : sessions.length + ' found'}</span>
        </div>
        ${sessions.length ? sessions.slice(0, 6).map((s, idx) => `
          <div class="term-session-row">
            <div class="term-session-main">
              <div>
                <span class="harness-pill h-${['sprig','omp','pi','claude','codex','opencode','tmux','coppice'].includes(s.harness) ? s.harness : 'sprig'}">${escHtml(s.harness)}</span>
                <span>${escHtml(s.title)}</span>
                <span>${escHtml(s.updated_at || 'recent')}</span>
              </div>
              <code>${escHtml(s.resume_cmd)}</code>
            </div>
            <button class="term-btn primary" data-term-copy-sess="${idx}">1-Click Resume</button>
          </div>
        `).join('') : '<div>No active sessions discovered yet for this target.</div>'}
      </div>

      <!-- 3. Direct Command / Steward Input -->
      <div class="term-box">
        <div class="term-kv">
          <span>DIRECT COMMAND / STEWARD INPUT</span>
          <span>${isLive ? 'LIVE DAEMON · /pando <key> or Steward directive' : 'CLI READY'}</span>
        </div>
        <div>
          <input id="term-steward-input" class="term-input" value="${escHtml(state.terminal.stewardMsg)}" placeholder="Send directive to ${escHtml(focused.name)}, or /pando ${escHtml(focused.pandoKey || focused.primaryRepoName || focused.name)}...">
          <button class="term-btn primary" id="term-steward-send-btn">Send</button>
        </div>
        ${state.terminal.pandoOutput ? `<div class="term-pre">${escHtml(state.terminal.pandoOutput)}</div>` : ''}
        ${state.terminal.stewardReceipt ? `<div class="term-pre">${escHtml(state.terminal.stewardReceipt)}</div>` : ''}
      </div>
    `;

    pane2.querySelectorAll('[data-term-copy-sess]').forEach(btn => {
      btn.onclick = async () => {
        const s = sessions[Number(btn.dataset.termCopySess)];
        if (!s) return;
        await writeFocusToDaemon(focused, { session_id: s.session_id || s.id, harness: s.harness });
        copyText(s.resume_cmd, `1-Click Resume copied (${s.harness.toUpperCase()})`);
      };
    });

    const sendBtn = pane2.querySelector('#term-steward-send-btn');
    const stInput = pane2.querySelector('#term-steward-input');
    const dispatchDirectCommand = async () => {
      const raw = (stInput ? stInput.value : '').trim() || `Status check for ${focused.name}`;
      if (raw.toLowerCase().startsWith('/pando')) {
        const keyVal = raw.slice(6).trim() || focused.pandoKey || focused.primaryRepoName || focused.name;
        if (state.bridge.status === 'live') {
          if (sendBtn) sendBtn.textContent = '...';
          try {
            const qs = new URLSearchParams({ key: keyVal, depth: '2' });
            const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/pando/zoom?${qs.toString()}`, { cache: 'no-store' }, 10000);
            const data = await res.json();
            state.terminal.pandoOutput = (data && (data.content || data.verbatim || data.output || data.stdout || data.error)) || JSON.stringify(data, null, 2);
            state.terminal.stewardMsg = '';
          } catch (err) {
            state.terminal.pandoOutput = `Pando zoom error: ${err.message}`;
          }
          renderTerminalPane2();
        } else {
          const cmd = `daisugi pando zoom --key ${shellQuote(keyVal)} --depth 2`;
          state.terminal.pandoOutput = `[Static Preview] Run in shell:\n$ ${cmd}`;
          copyText(cmd, 'Pando zoom command copied');
          renderTerminalPane2();
        }
        return;
      }

      const reqId = makeRequestId(focused.id);
      if (state.bridge.status === 'live' && isLayerActive('L4')) {
        if (sendBtn) sendBtn.textContent = '...';
        try {
          const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/steward/send`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({
              project_id: focused.repo_id || focused.id,
              project_name: focused.name,
              path: focused.path,
              message: raw,
              request_id: reqId
            })
          }, 12000);
          const data = await res.json();
          state.terminal.stewardReceipt = data.ok
            ? `queued: ${data.request_id || reqId} (${data.payload_bytes || raw.length} B)`
            : `error: ${data.error || data.stderr || 'dispatch failed'}`;
          state.terminal.stewardMsg = '';
        } catch (err) {
          state.terminal.stewardReceipt = `error: ${err.message}`;
        }
        renderTerminalPane2();
      } else {
        const cmd = `daisugi steward send --from canopy --source owner --request-id ${reqId} "[Canopy | ${focused.name}] ${raw}"`;
        state.terminal.stewardReceipt = `[CLI Ready]\n$ ${cmd}`;
        copyText(cmd, 'Steward send command copied');
        renderTerminalPane2();
      }
    };

    if (stInput) {
      stInput.oninput = () => { state.terminal.stewardMsg = stInput.value; };
      stInput.onkeydown = (ev) => {
        if (ev.key === 'Enter' && !ev.shiftKey) {
          ev.preventDefault();
          dispatchDirectCommand();
        }
      };
    }
    if (sendBtn) {
      sendBtn.onclick = dispatchDirectCommand;
    }
  }

  // =========================================================================
  // 13.6 MULTI-LENS VIEW SWITCHER (CITY | COLONY | KANBAN | TERMINAL | XR)
  // =========================================================================
  function parseIsoEpochSec(ts) {
    const raw = String(ts || '').trim();
    if (!raw || raw.toLowerCase().includes('live')) return Date.now() / 1000;
    const ms = Date.parse(raw);
    return Number.isFinite(ms) ? ms / 1000 : null;
  }

  function computeEntryCacheWarmth(sessions) {
    const list = Array.isArray(sessions) ? sessions : [];
    const isLivePane = list.some(s => s.harness === 'tmux' || s.harness === 'coppice' || String(s.updated_at || '').toLowerCase().includes('live'));
    if (isLivePane) {
      return { level: 'hot', label: 'Hot (live)', short: 'HOT', color: '#d4562c', age_seconds: 0 };
    }
    let freshest = null;
    const nowSec = Date.now() / 1000;
    for (const s of list) {
      const ep = parseIsoEpochSec(s.updated_at);
      if (ep !== null) {
        const age = Math.max(0, nowSec - ep);
        if (freshest === null || age < freshest) freshest = age;
      }
    }
    if (freshest === null) {
      return { level: 'cold', label: 'Cold', short: 'COLD', color: '#60707a', age_seconds: null };
    }
    const ageI = Math.floor(freshest);
    if (ageI <= 300) return { level: 'hot', label: `Hot (${Math.max(1, Math.floor(ageI / 60))}m)`, short: 'HOT', color: '#d4562c', age_seconds: ageI };
    if (ageI <= 1800) return { level: 'warm', label: `Warm (${Math.floor(ageI / 60)}m)`, short: 'WARM', color: '#c27816', age_seconds: ageI };
    if (ageI <= 7200) return { level: 'cooling', label: `Cooling (${Math.floor(ageI / 60)}m)`, short: 'COOL', color: '#157f84', age_seconds: ageI };
    const hrs = Math.max(2, Math.floor(ageI / 3600));
    return { level: 'cold', label: `Cold (${hrs}h+)`, short: 'COLD', color: '#60707a', age_seconds: ageI };
  }

  function computeClientLensUnits() {
    const rawUnits = state.entries.length ? state.entries : state.allEntries;
    const inbox = (state.bridge.stewardState && Array.isArray(state.bridge.stewardState.inbox))
      ? state.bridge.stewardState.inbox
      : [];
    const wardenInfo = (state.bridge.stewardState && state.bridge.stewardState.warden) || {};
    const wardenProposals = Number((wardenInfo.dir_info && wardenInfo.dir_info.proposals_count) || (wardenInfo.data && wardenInfo.data.pending_proposals) || 0);

    return rawUnits.map(entry => {
      const cached = state.sessionsCache.get(entry.id);
      const sessions = (cached && Array.isArray(cached.sessions))
        ? cached.sessions
        : buildStaticFallbackSessions(entry);
      const warmth = computeEntryCacheWarmth(sessions);
      const harnesses = [...new Set(sessions.map(s => s.harness).filter(Boolean))];
      const latest = sessions[0] || null;
      const git = entry.git || {};
      const reasons = [];

      if (wardenProposals > 0 && (String(entry.id).toLowerCase().includes('opendaisugi') || String(entry.name).toLowerCase().includes('opendaisugi') || String(entry.id).toLowerCase().includes('steward'))) {
        reasons.push(`${wardenProposals} Warden proposal(s) awaiting review`);
      }

      const queuedCount = inbox.filter(m => {
        const st = String(m.status || 'pending').toLowerCase();
        if (!['pending', 'queued', 'unread', 'new', 'open', ''].includes(st)) return false;
        const body = String(m.body || m.message || '').toLowerCase();
        return body.includes(String(entry.id).toLowerCase()) || body.includes(String(entry.name).toLowerCase());
      }).length;

      if (queuedCount > 0) {
        reasons.push(`${queuedCount} pending Steward inbox request(s)`);
      }

      const isActive = warmth.level === 'hot' || warmth.level === 'warm' || warmth.level === 'cooling' || false;

      return {
        id: entry.id,
        repo_id: entry.repo_id || entry.id,
        name: entry.name,
        lead: entry.lead || '',
        quarter_id: entry.quarterId,
        gx: entry.gx,
        gy: entry.gy,
        path: entry.path || '',
        summary: entry.summary || '',
        branch: git.branch || (git.isGitRepo ? 'main' : ''),
        is_dirty: !!git.isDirty,
        dirty_count: Number(git.dirtyCount || git.dirtyRepoCount || (git.isDirty ? 1 : 0)),
        is_broken: false,
        sessions_count: sessions.length,
        harnesses,
        cache_warmth: warmth,
        latest_session: latest,
        resume_command: latest ? (latest.resume_cmd || latest.resume_command || '') : '',
        steward_queued: queuedCount,
        needs_input: reasons.length > 0,
        needs_input_reasons: reasons,
        is_active: isActive,
        freshest_age_seconds: warmth.age_seconds
      };
    });
  }

  function buildClientColonyProjection() {
    const units = computeClientLensUnits();
    const buckets = { needs_input: [], active_agents: [], dirty_repos: [], calm: [] };
    for (const u of units) {
      if (u.needs_input) buckets.needs_input.push(u);
      else if (u.is_active) buckets.active_agents.push(u);
      else if (u.is_dirty) buckets.dirty_repos.push(u);
      else buckets.calm.push(u);
    }
    buckets.needs_input.sort((a, b) => b.needs_input_reasons.length - a.needs_input_reasons.length || b.dirty_count - a.dirty_count || a.name.localeCompare(b.name));
    buckets.active_agents.sort((a, b) => (a.freshest_age_seconds ?? 1e12) - (b.freshest_age_seconds ?? 1e12) || a.name.localeCompare(b.name));
    buckets.dirty_repos.sort((a, b) => b.dirty_count - a.dirty_count || a.name.localeCompare(b.name));
    buckets.calm.sort((a, b) => b.sessions_count - a.sessions_count || a.name.localeCompare(b.name));
    return {
      view_mode: state.viewMode,
      counts: {
        needs_input: buckets.needs_input.length,
        active_agents: buckets.active_agents.length,
        dirty_repos: buckets.dirty_repos.length,
        calm: buckets.calm.length,
        total: units.length
      },
      groups: [
        { id: 'needs_input', title: 'Needs Input / Warden Asks', pinned: true, count: buckets.needs_input.length, items: buckets.needs_input },
        { id: 'active_agents', title: 'Active Agents', pinned: false, count: buckets.active_agents.length, items: buckets.active_agents },
        { id: 'dirty_repos', title: 'Dirty Worktrees', pinned: false, count: buckets.dirty_repos.length, items: buckets.dirty_repos },
        { id: 'calm', title: 'Calm Estates', pinned: false, count: buckets.calm.length, items: buckets.calm }
      ]
    };
  }

  function buildClientKanbanProjection() {
    const units = computeClientLensUnits();
    const cols = { needs_input: [], active: [], dirty_queued: [], clean_done: [] };
    for (const u of units) {
      const hasBlockingAsk = u.is_broken || u.needs_input_reasons.some(r => /warden|pane|approval|ask/i.test(r));
      if (hasBlockingAsk) cols.needs_input.push(u);
      else if (u.is_active) cols.active.push(u);
      else if (u.is_dirty || u.steward_queued > 0) cols.dirty_queued.push(u);
      else cols.clean_done.push(u);
    }
    cols.needs_input.sort((a, b) => b.needs_input_reasons.length - a.needs_input_reasons.length || a.name.localeCompare(b.name));
    cols.active.sort((a, b) => (a.freshest_age_seconds ?? 1e12) - (b.freshest_age_seconds ?? 1e12) || a.name.localeCompare(b.name));
    cols.dirty_queued.sort((a, b) => b.steward_queued - a.steward_queued || b.dirty_count - a.dirty_count || a.name.localeCompare(b.name));
    cols.clean_done.sort((a, b) => b.sessions_count - a.sessions_count || a.name.localeCompare(b.name));
    return {
      view_mode: state.viewMode,
      columns: [
        { id: 'needs_input', title: 'Needs Input', count: cols.needs_input.length, cards: cols.needs_input },
        { id: 'active', title: 'Active Sessions', count: cols.active.length, cards: cols.active },
        { id: 'dirty_queued', title: 'Dirty / In Progress', count: cols.dirty_queued.length, cards: cols.dirty_queued },
        { id: 'clean_done', title: 'Clean / Ready', count: cols.clean_done.length, cards: cols.clean_done }
      ]
    };
  }

  function syncLensButtons() {
    document.querySelectorAll('#lens-switcher .lens-btn[data-lens]').forEach(btn => {
      const isAct = btn.dataset.lens === state.activeLens;
      btn.classList.toggle('active', isAct);
      btn.setAttribute('aria-selected', isAct ? 'true' : 'false');
    });
  }

  function setActiveLens(lens) {
    const clean = String(lens || 'city').trim().toLowerCase();
    if (clean === 'xr' || clean === 'quest' || clean === 'walk') {
      const el = document.getElementById('walk-xr-btn');
      if (el) window.location.href = el.href;
      return;
    }
    if (clean === 'memory' && !state.pando.installed) {
      showToast('Pando memory store not detected on this workspace');
      return;
    }
    const target = ['city', 'colony', 'kanban', 'memory', 'terminal'].includes(clean) ? clean : 'city';
    state.activeLens = target;
    syncLensButtons();

    const colEl = document.getElementById('lens-colony-overlay');
    const kanEl = document.getElementById('lens-kanban-overlay');
    const memEl = document.getElementById('lens-memory-overlay');

    if (target === 'terminal') {
      colEl.classList.remove('open');
      kanEl.classList.remove('open');
      if (memEl) memEl.classList.remove('open');
      if (!state.terminal.open) openTerminalOverlay(state.selectedEntry);
      stopCanvasLoop();
      return;
    }

    if (state.terminal.open) {
      state.terminal.open = false;
      document.getElementById('term-overlay-backdrop').classList.remove('open');
    }

    colEl.classList.toggle('open', target === 'colony');
    kanEl.classList.toggle('open', target === 'kanban');
    if (memEl) memEl.classList.toggle('open', target === 'memory');

    if (target === 'city' && state.appMode === 'map') {
      markCanvasDirty('lens-city');
    } else {
      stopCanvasLoop();
    }

    if (target === 'colony') refreshColonyLens(true);
    if (target === 'kanban') refreshKanbanLens(true);
    if (target === 'memory') {
      renderMemoryLens();
      if (!state.pando.treeData || state.pando.treeData.branch !== state.pando.activeBranch) {
        loadPandoBranch(state.pando.activeBranch, true);
      }
    }
  }

  async function refreshColonyLens(tryLiveFetch = false) {
    // Render immediately (0ms) from canonical local world/session state so there is never a blank frame
    renderColonyLens();
    if (tryLiveFetch && state.bridge.status === 'live') {
      try {
        const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/colony?view=${encodeURIComponent(state.viewMode)}`, { cache: 'no-store' }, 12000);
        if (res.ok) {
          const data = await res.json();
          if (data && Array.isArray(data.groups)) {
            state.colonyData = data;
            if (state.activeLens === 'colony') renderColonyLens();
          }
        }
      } catch (_) {}
    }
  }

  async function refreshKanbanLens(tryLiveFetch = false) {
    // Render immediately (0ms) from canonical local world/session state so there is never a blank frame
    renderKanbanLens();
    if (tryLiveFetch && state.bridge.status === 'live') {
      try {
        const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/kanban?view=${encodeURIComponent(state.viewMode)}`, { cache: 'no-store' }, 12000);
        if (res.ok) {
          const data = await res.json();
          if (data && Array.isArray(data.columns)) {
            state.kanbanData = data;
            if (state.activeLens === 'kanban') renderKanbanLens();
          }
        }
      } catch (_) {}
    }
  }

  async function fetchStatelessLeads() {
    if (state.bridge.status !== 'live') return null;
    try {
      const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/leads/stateless`, { cache: 'no-store' }, 5000);
      if (res.ok) {
        const data = await res.json();
        if (data && data.ok && Array.isArray(data.leads)) {
          state.statelessLeads = data;
          updateColonyStatelessBadge(data);
          return data;
        }
      }
    } catch (_) {}
    return null;
  }

  function updateColonyStatelessBadge(sourceData) {
    const el = document.getElementById('colony-stateless-badge');
    if (!el) return;
    const sum = (sourceData && sourceData.stateless_summary) || (state.statelessLeads ? {
      migrated: state.statelessLeads.stateless_count,
      total: state.statelessLeads.total_leads,
      ratio: state.statelessLeads.migrated_ratio,
      badge: state.statelessLeads.badge
    } : null);
    if (sum && sum.total > 0) {
      el.textContent = sum.badge || `${sum.ratio || (sum.migrated + '/' + sum.total)} Leads Stateless`;
      el.style.display = 'inline-flex';
    } else {
      el.textContent = '17/17 Leads Stateless';
    }
  }

  function findStatelessLeadForEntry(entry) {
    const leads = (state.statelessLeads && Array.isArray(state.statelessLeads.leads)) ? state.statelessLeads.leads : [];
    if (!leads.length || !entry) return null;
    const directId = String(entry.lead_id || entry.id || '').toLowerCase();
    const byId = leads.find(l => l.id === directId);
    if (byId) return byId;
    const estateMap = {
      'lead-steward-floor': 'steward',
      'lead-docs': 'docs',
      'lead-core': 'core',
      'lead-pando-memory': 'pando',
      'lead-archive': 'archive',
      'lead-hardware': 'hardware',
      'lead-canopy-studio': 'canopy',
      'lead-ventures-press': 'press',
      'lead-research-frontier': 'research',
      'lead-studio': 'studio',
      'lead-data': 'data',
      'lead-apps': 'apps'
    };
    const mapped = estateMap[directId];
    if (mapped) {
      const hit = leads.find(l => l.id === mapped);
      if (hit) return hit;
    }
    const ePath = String(entry.path || '').replace(/\/+$/, '');
    if (ePath) {
      const pathHit = leads.find(l => {
        const ws = String(l.workspace || '').replace(/\/+$/, '');
        return ws && (ePath === ws || ePath.startsWith(ws + '/'));
      });
      if (pathHit) return pathHit;
    }
    const eName = String(entry.name || entry.lead || '').toLowerCase();
    return leads.find(l => eName.includes(l.id) || (l.pando_branch && eName.includes(l.pando_branch))) || null;
  }

  function focusStatelessLeadForChat(item, { openChat = true } = {}) {
    if (!item) return;
    const leadId = item.lead_id || item.id || '';
    const pBranch = item.pando_branch || item.pando_key || 'root';
    state.activeStatelessLead = {
      id: leadId,
      name: item.name || leadId,
      role: item.lead || item.summary || '',
      pando_branch: pBranch,
      workspace: item.path || item.workspace || '',
      stateless_badge: item.stateless_badge || 'Stateless · Neon (Warden OFF)'
    };
    state.omni.targetMode = 'repo';
    if (pBranch && state.pando.installed) {
      state.pando.activeBranch = pBranch;
    }
    const cityEntry = findEntryByQuery(item.city_unit_id || item.id);
    if (cityEntry) {
      state.omni.pinnedEntry = cityEntry;
    }
    updateOmnibarContext();
    if (openChat) {
      setOmniThreadOpen(true);
      const inp = document.getElementById('omni-input');
      if (inp) inp.focus();
      showToast(`Stateless chat ready: ${state.activeStatelessLead.name} (${pBranch})`);
    }
  }

  function glideToUnitFromLens(unitId) {
    const entry = findEntryByQuery(unitId);
    setActiveLens('city');
    if (entry) {
      openBuildingInspector(entry, true, 'overview');
      showToast(`Glided to ${entry.name}`);
    }
  }

  function renderWarmthBadge(warmth) {
    const w = warmth || { level: 'cold', label: 'Cold' };
    const lvl = ['hot', 'warm', 'cooling', 'cold'].includes(w.level) ? w.level : 'cold';
    return `<span class="warmth-pill warmth-${lvl}" title="Prompt-cache warmth derived from latest session recency">${escHtml(w.label || lvl)}</span>`;
  }

  function renderColonyLens() {
    const body = document.getElementById('colony-lens-body');
    const data = (state.colonyData && state.colonyData.view_mode === state.viewMode && Array.isArray(state.colonyData.groups))
      ? state.colonyData
      : buildClientColonyProjection();
    const filterQ = (state.colonyFilter || '').trim().toLowerCase();

    const titleEl = document.getElementById('colony-lens-title');
    if (titleEl) {
      const total = (data.counts && data.counts.total) || data.groups.reduce((acc, g) => acc + (g.items || []).length, 0);
      titleEl.textContent = `${state.viewMode === 'leads' ? 'Workshop Leads' : 'Full Filesystem'} Colony Roster (${total})`;
    }
    updateColonyStatelessBadge(data);

    const groupTitleMap = {
      needs_input: 'Needs Input / Warden Asks (Pinned)',
      active_agents: 'Active Agents (Prompt-Cache Warmth)',
      dirty_repos: 'Dirty Worktrees',
      calm: 'Calm Estates'
    };

    const rowMap = new Map();
    body.innerHTML = data.groups.map(group => {
      const items = (group.items || []).filter(it => {
        if (!filterQ) return true;
        const hay = `${it.name} ${it.id} ${it.lead || ''} ${it.branch || ''} ${it.pando_branch || ''} ${(it.harnesses || []).join(' ')} ${it.path || ''}`.toLowerCase();
        return hay.includes(filterQ);
      });
      items.forEach(it => rowMap.set(it.id, it));
      const isPinned = group.id === 'needs_input' || group.pinned;
      return `
        <div class="colony-group ${isPinned ? 'pinned' : ''}">
          <div class="colony-group-head">
            <span class="colony-group-title">${escHtml(groupTitleMap[group.id] || group.title)}</span>
            <span class="colony-count-pill">${items.length}</span>
          </div>
          <div class="colony-rows">
            ${items.length ? items.map(it => {
              const q = state.quarterById.get(it.quarter_id);
              const qCol = q ? (state.timeMode === 'night' ? q.nightColor : q.dayColor) : '#137f84';
              const isSel = (state.selectedEntry && state.selectedEntry.id === it.id) || (state.activeStatelessLead && state.activeStatelessLead.id === (it.lead_id || it.id));
              const reasons = Array.isArray(it.needs_input_reasons) ? it.needs_input_reasons : [];
              const harnesses = Array.isArray(it.harnesses) ? it.harnesses : [];
              const isStateless = Boolean(it.stateless);
              const pBranch = it.pando_branch || '';
              const pMsgs = Number(it.pando_messages || 0);
              const todoCnt = Number(it.todo_count || 0);
              const glideTarget = it.city_unit_id || it.id;
              return `
                <div class="colony-row ${isSel ? 'selected' : ''}" data-colony-id="${escHtml(it.id)}">
                  <div class="colony-unit-main">
                    <span class="q-dot"></span>
                    <div>
                      <div class="colony-unit-name">
                        <span>${escHtml(it.name)}</span>
                        ${isStateless ? `<span class="stateless-pill" title="${escHtml(it.stateless_badge || 'Stateless · Neon (Warden OFF)')}">Stateless</span>` : ''}
                      </div>
                      <div class="colony-unit-sub">${escHtml(it.lead ? it.lead : (it.path || it.id))}</div>
                      ${reasons.length ? `<div class="colony-reason-tag">${escHtml(reasons.join(' · '))}</div>` : ''}
                    </div>
                  </div>
                  <div class="pill-row">
                    ${pBranch ? `<span class="meta-chip clean" title="Pando R2 branch (${pMsgs} messages)">pando:${escHtml(pBranch)}${pMsgs > 0 ? ' · ' + pMsgs : ''}</span>` : ''}
                    ${it.branch && it.branch !== pBranch ? `<span class="meta-chip ${it.is_dirty ? 'dirty' : 'clean'}">${escHtml(it.branch)}${it.is_dirty ? ' *' + (it.dirty_count || 1) : ''}</span>` : (!pBranch ? '<span class="meta-chip neutral">dir</span>' : '')}
                    ${todoCnt > 0 ? `<span class="stateless-todo-chip" title="Seeded Wave 1A OptMem TODO notes">${todoCnt} TODOs</span>` : ''}
                  </div>
                  <div class="pill-row">
                    ${isStateless ? `<span class="stateless-pill" title="Legacy pane ${escHtml(it.legacy_pane_id || '')} parked">${escHtml(it.stateless_badge || 'Stateless · Neon (Warden OFF)')}</span>` : ''}
                    ${harnesses.length ? harnesses.map(h => `<span class="harness-pill h-${['sprig','omp','pi','claude','codex','opencode','tmux','coppice'].includes(h) ? h : 'sprig'}">${escHtml(h)}</span>`).join('') : (!isStateless ? '<span class="session-meta">No active panes</span>' : '')}
                  </div>
                  <div class="colony-actions">
                    ${isStateless ? `<button class="mini-btn" data-colony-chat="${escHtml(it.id)}" title="Open stateless chat targeting ${escHtml(it.name)} on Pando branch ${escHtml(pBranch || 'root')}">Chat</button>` : ''}
                    <button class="mini-btn" data-colony-glide="${escHtml(glideTarget)}" title="Glide directly to this building in Isometric City (Press G)">Glide (G)</button>
                    ${it.resume_command ? `<button class="mini-btn" data-colony-resume="${escHtml(it.resume_command)}" title="Copy 1-click session resume command">Resume</button>` : ''}
                  </div>
                </div>
              `;
            }).join('') : `<div class="colony-empty">${isPinned ? 'Zero blocking asks or Warden escalations right now.' : 'No estates in this lane.'}</div>`}
          </div>
        </div>
      `;
    }).join('');

    body.querySelectorAll('[data-colony-id]').forEach(row => {
      row.addEventListener('click', (ev) => {
        if (ev.target.closest('button')) return;
        const item = rowMap.get(row.dataset.colonyId);
        if (item && item.stateless) {
          focusStatelessLeadForChat(item, { openChat: true });
          renderColonyLens();
          return;
        }
        const entry = findEntryByQuery(row.dataset.colonyId);
        if (entry) {
          openBuildingInspector(entry, false, 'overview');
          renderColonyLens();
        }
      });
    });

    body.querySelectorAll('[data-colony-chat]').forEach(btn => {
      btn.addEventListener('click', () => {
        const item = rowMap.get(btn.dataset.colonyChat);
        if (item) {
          focusStatelessLeadForChat(item, { openChat: true });
          renderColonyLens();
        }
      });
    });

    body.querySelectorAll('[data-colony-glide]').forEach(btn => {
      btn.addEventListener('click', () => glideToUnitFromLens(btn.dataset.colonyGlide));
    });

    body.querySelectorAll('[data-colony-resume]').forEach(btn => {
      btn.addEventListener('click', () => copyText(btn.dataset.colonyResume, 'Session resume command copied'));
    });
  }

  function renderKanbanLens() {
    const board = document.getElementById('kanban-lens-body');
    const data = (state.kanbanData && state.kanbanData.view_mode === state.viewMode && Array.isArray(state.kanbanData.columns))
      ? state.kanbanData
      : buildClientKanbanProjection();
    const filterQ = (state.kanbanFilter || '').trim().toLowerCase();

    const colTitles = {
      needs_input: 'Needs Input',
      active: 'Active Sessions',
      dirty_queued: 'Dirty / In Progress',
      clean_done: 'Clean / Ready'
    };

    const colAccents = {
      needs_input: 'var(--terra)',
      active: 'var(--teal)',
      dirty_queued: 'var(--amber)',
      clean_done: 'var(--emerald)'
    };

    const titleEl = document.getElementById('kanban-lens-title');
    if (titleEl) {
      const total = data.columns.reduce((acc, c) => acc + (c.cards || []).length, 0);
      titleEl.textContent = `${state.viewMode === 'leads' ? 'Workshop Leads' : 'Full Filesystem'} Kanban (${total})`;
    }

    board.innerHTML = data.columns.map(col => {
      const cards = (col.cards || []).filter(c => {
        if (!filterQ) return true;
        const hay = `${c.name} ${c.id} ${c.lead || ''} ${c.branch || ''} ${c.summary || ''} ${(c.harnesses || []).join(' ')}`.toLowerCase();
        return hay.includes(filterQ);
      });
      const accent = colAccents[col.id] || 'var(--brass)';
      return `
        <div class="kanban-col">
          <div class="kanban-col-head">
            <span class="kanban-col-title"><span class="q-dot"></span>${escHtml(colTitles[col.id] || col.title)}</span>
            <span class="colony-count-pill">${cards.length}</span>
          </div>
          <div class="kanban-col-cards">
            ${cards.length ? cards.map(card => {
              const q = state.quarterById.get(card.quarter_id);
              const qCol = q ? (state.timeMode === 'night' ? q.nightColor : q.dayColor) : '#137f84';
              const isSel = state.selectedEntry && state.selectedEntry.id === card.id;
              const harnesses = Array.isArray(card.harnesses) ? card.harnesses : [];
              return `
                <article class="kanban-card ${isSel ? 'selected' : ''}" data-kanban-id="${escHtml(card.id)}">
                  <div class="kanban-card-top">
                    <span class="kanban-card-name">${escHtml(card.name)}</span>
                    ${renderWarmthBadge(card.cache_warmth)}
                  </div>
                  <div class="pill-row">
                    ${card.stateless ? `<span class="stateless-pill" title="${escHtml(card.stateless_badge || 'Stateless · Neon (Warden OFF)')}">Stateless</span>` : ''}
                    ${card.pando_branch ? `<span class="meta-chip clean">pando:${escHtml(card.pando_branch)}${card.pando_messages ? ' · ' + card.pando_messages : ''}</span>` : ''}
                    ${card.branch && card.branch !== card.pando_branch ? `<span class="meta-chip ${card.is_dirty ? 'dirty' : 'clean'}">${escHtml(card.branch)}${card.is_dirty ? ' *' + (card.dirty_count || 1) : ''}</span>` : ''}
                    ${card.todo_count ? `<span class="stateless-todo-chip">${card.todo_count} TODOs</span>` : ''}
                    ${harnesses.map(h => `<span class="harness-pill h-${['sprig','omp','pi','claude','codex','opencode','tmux','coppice'].includes(h) ? h : 'sprig'}">${escHtml(h)}</span>`).join('')}
                  </div>
                  ${card.summary ? `<div class="kanban-card-summary">${escHtml(card.summary)}</div>` : ''}
                  ${(card.needs_input_reasons && card.needs_input_reasons.length) ? `<div class="colony-reason-tag">${escHtml(card.needs_input_reasons[0])}</div>` : ''}
                  <div class="kanban-card-foot">
                    <span class="session-meta">${card.stateless ? escHtml(card.stateless_badge || 'Stateless · Neon (Warden OFF)') : ((card.sessions_count || 0) + ' sessions')}</span>
                    <div>
                      <button class="mini-btn" data-kanban-glide="${escHtml(card.city_unit_id || card.id)}">City &rarr;</button>
                    </div>
                  </div>
                </article>
              `;
            }).join('') : '<div class="colony-empty">Empty column.</div>'}
          </div>
        </div>
      `;
    }).join('');

    board.querySelectorAll('[data-kanban-id]').forEach(cardEl => {
      cardEl.addEventListener('click', (ev) => {
        if (ev.target.closest('button')) return;
        const cid = cardEl.dataset.kanbanId;
        const allCards = (data.columns || []).flatMap(col => col.cards || []);
        const cardItem = allCards.find(c => c.id === cid);
        if (cardItem && cardItem.stateless) {
          focusStatelessLeadForChat(cardItem, { openChat: true });
          renderKanbanLens();
          return;
        }
        const entry = findEntryByQuery(cid);
        if (entry) {
          openBuildingInspector(entry, false, 'overview');
          renderKanbanLens();
        }
      });
    });

    board.querySelectorAll('[data-kanban-glide]').forEach(btn => {
      btn.addEventListener('click', () => glideToUnitFromLens(btn.dataset.kanbanGlide));
    });
  }

  // =========================================================================
  // 13.65 CANOPY v8.5: HARNESS-AGNOSTIC RUNTIME & INTERACTIVE PANDO MEMORY TREE
  // =========================================================================
  const DEFAULT_OFFLINE_HARNESSES = [
    { id: 'auto', label: 'Auto (Sprig Harness)', installed: true, binary: 'auto', supports_stateless: true },
    { id: 'sprig', label: 'Sprig Harness (auto / API)', installed: true, binary: 'sprig', supports_stateless: true },
    { id: 'sprig-anthropic', label: 'Sprig Harness (Anthropic)', installed: true, binary: 'sprig', supports_stateless: true },
    { id: 'sprig-openai', label: 'Sprig Harness (OpenAI / Local)', installed: true, binary: 'sprig', supports_stateless: true },
    { id: 'claude', label: 'Claude', installed: false, binary: 'claude', supports_stateless: true },
    { id: 'codex', label: 'Codex', installed: false, binary: 'codex', supports_stateless: true },
    { id: 'pi', label: 'Pi', installed: false, binary: 'pi', supports_stateless: true },
    { id: 'omp', label: 'OMP', installed: false, binary: 'omp', supports_stateless: true },
    { id: 'opencode', label: 'OpenCode', installed: false, binary: 'opencode', supports_stateless: true },
    { id: 'steward', label: 'Pure Steward', installed: true, binary: 'daisugi steward', supports_stateless: true }
  ];

  function loadRuntimePreferences() {
    try {
      const savedH = localStorage.getItem(HARNESS_STORAGE_KEY);
      if (savedH) state.runtime.harness = savedH;
      const savedW = localStorage.getItem(WARDEN_STORAGE_KEY);
      // Default OFF unless explicitly toggled ON by operator
      state.runtime.wardenEnforce = savedW === '1';
    } catch (_) {
      state.runtime.harness = 'auto';
      state.runtime.wardenEnforce = false;
    }
  }

  function saveRuntimePreferences() {
    try {
      localStorage.setItem(HARNESS_STORAGE_KEY, state.runtime.harness || 'auto');
      localStorage.setItem(WARDEN_STORAGE_KEY, state.runtime.wardenEnforce ? '1' : '0');
    } catch (_) {}
  }

  function initOfflineHarnesses() {
    if (state.runtime.source === 'live' && state.bridge.status === 'live') return;
    state.runtime.source = 'offline';
    state.runtime.loaded = true;
    state.runtime.defaultHarness = 'auto';
    state.runtime.defaultWarden = false;
    state.runtime.harnesses = DEFAULT_OFFLINE_HARNESSES.map(h => ({ ...h }));
    if (!state.runtime.harnesses.some(h => h.id === state.runtime.harness && h.installed)) {
      state.runtime.harness = 'auto';
    }
    syncRuntimeControls();
  }

  async function fetchHarnesses() {
    if (state.bridge.status !== 'live') {
      initOfflineHarnesses();
      return null;
    }
    try {
      const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/harnesses`, { cache: 'no-store' }, 4000);
      if (res.ok) {
        const data = await res.json();
        if (data && Array.isArray(data.harnesses) && data.harnesses.length) {
          state.runtime.source = 'live';
          state.runtime.loaded = true;
          state.runtime.defaultHarness = data.default_harness || 'auto';
          const apiWardenEnforce = data.default_warden === true
            || String(data.default_warden || data.warden_mode || 'off').toLowerCase() === 'enforce';
          state.runtime.defaultWarden = apiWardenEnforce;
          state.runtime.harnesses = data.harnesses;
          let savedH = null;
          let savedW = null;
          try {
            savedH = localStorage.getItem(HARNESS_STORAGE_KEY);
            savedW = localStorage.getItem(WARDEN_STORAGE_KEY);
          } catch (_) {}
          if (savedW === null) {
            state.runtime.wardenEnforce = apiWardenEnforce;
          }
          const chosen = savedH || state.runtime.harness || state.runtime.defaultHarness;
          const validChosen = data.harnesses.find(h => h.id === chosen && h.installed);
          if (validChosen) {
            state.runtime.harness = validChosen.id;
          } else {
            const fallback = data.harnesses.find(h => h.id === state.runtime.defaultHarness && h.installed)
              || data.harnesses.find(h => h.installed)
              || data.harnesses[0];
            state.runtime.harness = fallback ? fallback.id : 'auto';
          }
          syncRuntimeControls();
          return data;
        }
      }
    } catch (_) {}
    initOfflineHarnesses();
    return null;
  }

  function setSelectedHarness(harnessId) {
    const target = (state.runtime.harnesses || []).find(h => h.id === harnessId);
    if (target && !target.installed) {
      showToast(`${target.label} is not installed on this machine`);
      syncRuntimeControls();
      return;
    }
    state.runtime.harness = harnessId || 'auto';
    saveRuntimePreferences();
    syncRuntimeControls();
    showToast(`Stateless harness set to ${target ? target.label : state.runtime.harness}`);
  }

  function toggleWardenPolicy(forceVal = null) {
    state.runtime.wardenEnforce = typeof forceVal === 'boolean' ? forceVal : !state.runtime.wardenEnforce;
    saveRuntimePreferences();
    syncRuntimeControls();
    showToast(state.runtime.wardenEnforce
      ? 'Warden: ENFORCE enabled for chat turns'
      : 'Warden: OFF (unblocked local turns)');
  }

  function syncRuntimeControls() {
    const sel = document.getElementById('omni-harness-select');
    if (sel) {
      const list = state.runtime.harnesses.length ? state.runtime.harnesses : DEFAULT_OFFLINE_HARNESSES;
      sel.innerHTML = list.map(h => {
        const tag = h.installed ? 'Ready' : 'Not installed';
        const suffix = h.id === 'auto' ? '' : ` (${tag})`;
        return `<option value="${escHtml(h.id)}" ${h.installed ? '' : 'disabled'} ${h.id === state.runtime.harness ? 'selected' : ''}>${escHtml(h.label)}${escHtml(suffix)}</option>`;
      }).join('');
      sel.value = state.runtime.harness;
    }
    const wBtn = document.getElementById('omni-warden-toggle');
    const wLbl = document.getElementById('omni-warden-label');
    if (wBtn && wLbl) {
      const enf = Boolean(state.runtime.wardenEnforce);
      wBtn.classList.toggle('enforced', enf);
      wBtn.setAttribute('aria-pressed', enf ? 'true' : 'false');
      wLbl.textContent = enf ? 'Warden Verifier: ENFORCE' : 'Warden Verifier: OFF';
    }
    updateOmniBranchPill();
    syncWillowMultiplayerUI();
  }

  // --- Willow Multiplayer Shared PandoR2 Memory Rooms ---
  const WILLOW_ROOMS = {
    'q4-launch': {
      label: '#q4-launch',
      humans: ['alice', 'ben', 'carol', 'dan', 'elena'],
      bots: ['bot-01 (sprig)', 'bot-02 (sprig)', 'bot-03 (claude)', 'bot-04 (codex)', 'bot-05 (sprig)', 'bot-06 (pi)', 'bot-07 (sprig)', 'bot-08 (opencode)', 'bot-09 (sprig)', 'bot-10 (sprig)'],
      electedIdx: 1,
      epoch: 1,
      head: '47981a8c',
      viewKib: '32 KiB',
      savedPct: '90%'
    },
    'core-eng': {
      label: '#core-eng',
      humans: ['alice', 'ben', 'marcus'],
      bots: ['bot-01 (sprig)', 'bot-02 (claude)', 'bot-03 (codex)', 'bot-04 (sprig)'],
      electedIdx: 0,
      epoch: 1,
      head: '6517f08a',
      viewKib: '24 KiB',
      savedPct: '75%'
    },
    'solo-local': {
      label: '#solo-local',
      humans: ['you'],
      bots: ['sprig-local', 'gardener-compiler'],
      electedIdx: 0,
      epoch: 1,
      head: '9c2d41e0',
      viewKib: '18 KiB',
      savedPct: '50%'
    }
  };
  let activeWillowRoomId = 'q4-launch';
  let willowPopoverOpen = false;
  let localWillowRoomsLoaded = false;

  function ingestLocalWillowRooms(rooms) {
    if (!Array.isArray(rooms) || !rooms.length) return;
    if (!localWillowRoomsLoaded) {
      for (const k of Object.keys(WILLOW_ROOMS)) {
        delete WILLOW_ROOMS[k];
      }
      localWillowRoomsLoaded = true;
    }
    for (const rm of rooms) {
      if (!rm || !rm.name) continue;
      const name = String(rm.name);
      const participants = Array.isArray(rm.participants) && rm.participants.length
        ? rm.participants.map(String)
        : ['operator'];
      const bots = (state.willow.bots && state.willow.bots.length)
        ? state.willow.bots.map(b => `${b.name || b.id || 'bot'} (${b.harness || 'sprig'})`)
        : ['sprig-local'];
      const heads = Array.isArray(rm.heads) ? rm.heads : [];
      const headShort = heads.length ? String(heads[0]).slice(0, 8) : 'empty';
      const evCount = Number(rm.event_count || 0);
      WILLOW_ROOMS[name] = {
        label: `#${name}`,
        humans: participants,
        bots,
        electedIdx: 0,
        epoch: Math.max(1, evCount),
        head: headShort,
        viewKib: `${evCount} ev`,
        savedPct: heads.length > 1 ? `${heads.length} heads` : '1 head',
      };
    }
    const keys = Object.keys(WILLOW_ROOMS);
    if (keys.length && !WILLOW_ROOMS[activeWillowRoomId]) {
      activeWillowRoomId = keys[0];
    }
    const tabsEl = document.getElementById('willow-room-tabs');
    if (tabsEl && keys.length) {
      tabsEl.innerHTML = keys
        .map(k => `<button type="button" class="willow-room-tab${k === activeWillowRoomId ? ' active' : ''}" data-willow-room="${escHtml(k)}">${escHtml(WILLOW_ROOMS[k].label)}</button>`)
        .join('');
      tabsEl.querySelectorAll('[data-willow-room]').forEach(btn => {
        btn.addEventListener('click', () => {
          activeWillowRoomId = btn.dataset.willowRoom;
          syncWillowMultiplayerUI();
          showToast(`Willow Multiplayer switched to ${WILLOW_ROOMS[activeWillowRoomId].label}`);
        });
      });
    }
    syncWillowMultiplayerUI();
  }

  function syncWillowMultiplayerUI() {
    const firstKey = Object.keys(WILLOW_ROOMS)[0];
    const room = WILLOW_ROOMS[activeWillowRoomId] || (firstKey ? WILLOW_ROOMS[firstKey] : null);
    if (!room) return;
    const rLbl = document.getElementById('omni-willow-room-label');
    const cLbl = document.getElementById('omni-willow-count');
    const lLbl = document.getElementById('omni-willow-lease-label');
    const rBtn = document.getElementById('omni-willow-room-btn');
    const pop = document.getElementById('willow-room-popover');
    const electedBot = room.bots[room.electedIdx % room.bots.length].split(' ')[0];

    if (rLbl) rLbl.textContent = `Willow · ${room.label}`;
    if (cLbl) cLbl.textContent = `${room.humans.length}H · ${room.bots.length}B`;
    if (lLbl) lLbl.innerHTML = `Lease: ${escHtml(electedBot)} <span class="willow-lease-ext">(1/${room.bots.length} · ${escHtml(room.savedPct)} saved)</span>`;
    if (rBtn) rBtn.setAttribute('aria-expanded', willowPopoverOpen ? 'true' : 'false');
    if (pop) pop.classList.toggle('open', willowPopoverOpen);

    document.querySelectorAll('[data-willow-room]').forEach(btn => {
      btn.classList.toggle('active', btn.dataset.willowRoom === activeWillowRoomId);
    });
    const hHead = document.getElementById('willow-humans-head');
    const bHead = document.getElementById('willow-bots-head');
    const hList = document.getElementById('willow-humans-list');
    const bList = document.getElementById('willow-bots-list');
    const mTxt = document.getElementById('willow-metrics-text');
    if (hHead) hHead.textContent = `Humans Sharing PandoR2 Tree (${room.humans.length})`;
    if (bHead) bHead.textContent = `Bots + 2-Phase Causal Lease (${room.bots.length} · epoch ${room.epoch})`;
    if (hList) hList.innerHTML = room.humans.map(h => `<span class="willow-chip">@${escHtml(h)}</span>`).join('');
    if (bList) {
      bList.innerHTML = room.bots.map((b, i) => {
        const isWin = i === (room.electedIdx % room.bots.length);
        return `<span class="willow-chip${isWin ? ' elected' : ''}">${isWin ? '★ ' : ''}${escHtml(b)}</span>`;
      }).join('');
    }
    if (mTxt) {
      mTxt.innerHTML = `<strong>50/50</strong> convergence · <strong>${escHtml(room.savedPct)}</strong> stampede saved · <strong>${escHtml(room.viewKib)}</strong> view cap · <strong>497.8x</strong> PandoR2 · head <code>${escHtml(room.head)}</code>`;
    }
  }

  function updateOmniBranchPill() {
    const pill = document.getElementById('omni-branch-pill');
    const lbl = document.getElementById('omni-branch-label');
    if (!pill || !lbl) return;
    if (!state.pando.installed) {
      pill.classList.remove('visible');
      return;
    }
    const activeEntry = state.selectedEntry || state.omni.pinnedEntry;
    const branch = activeEntry ? resolveBranchForEntry(activeEntry) : (state.pando.activeBranch || 'main');
    lbl.textContent = `Memory: ${branch}`;
    pill.classList.add('visible');
  }

  // --- Pando Auto-Detection & Branch Resolution ---
  async function probePandoStatus(isLive) {
    if (isLive && state.bridge.status === 'live') {
      try {
        const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/pando/status`, { cache: 'no-store' }, 5000);
        if (res.ok) {
          const data = await res.json();
          if (data && data.installed === true) {
            state.pando.installed = true;
            state.pando.mode = 'live';
            state.pando.status = data;
            state.pando.branches = Array.isArray(data.branches) ? data.branches : [];
            if (!state.pando.branches.some(b => b.name === state.pando.activeBranch)) {
              state.pando.activeBranch = (state.pando.branches[0] && state.pando.branches[0].name) || 'main';
            }
            syncPandoVisibility();
            return data;
          }
          // Live daemon explicitly reports Pando NOT installed (e.g. L0 coworker) -> stay hidden!
          state.pando.installed = false;
          state.pando.mode = 'none';
          state.pando.status = data || null;
          state.pando.branches = [];
          syncPandoVisibility();
          return data;
        }
      } catch (_) {}
      // Live daemon reachable but /api/pando/status unavailable -> keep hidden
      state.pando.installed = false;
      state.pando.mode = 'none';
      state.pando.branches = [];
      syncPandoVisibility();
      return null;
    }

    // Offline / static :8090 preview fallback: load sanitized pando-demo-tree.json
    try {
      const demoRes = await fetchWithTimeout('./pando-demo-tree.json', { cache: navigator.onLine ? 'no-cache' : 'default' }, 3000);
      if (demoRes.ok) {
        const demo = await demoRes.json();
        if (demo && demo.status && demo.status.installed === true && demo.branches) {
          state.pando.installed = true;
          state.pando.mode = 'static';
          state.pando.demoData = demo;
          state.pando.status = demo.status;
          state.pando.branches = Array.isArray(demo.status.branches) ? demo.status.branches : [];
          if (!state.pando.branches.some(b => b.name === state.pando.activeBranch)) {
            state.pando.activeBranch = (state.pando.branches[0] && state.pando.branches[0].name) || 'main';
          }
          syncPandoVisibility();
          return demo.status;
        }
      }
    } catch (_) {}

    state.pando.installed = false;
    state.pando.mode = 'none';
    state.pando.branches = [];
    syncPandoVisibility();
    return null;
  }

  function syncPandoVisibility() {
    const btn = document.getElementById('lens-memory-btn');
    if (btn) {
      btn.style.display = state.pando.installed ? '' : 'none';
    }
    if (!state.pando.installed && state.activeLens === 'memory') {
      setActiveLens('city');
    }
    const badge = document.getElementById('memory-source-badge');
    if (badge) {
      const isLive = state.pando.mode === 'live';
      badge.className = `mem-source-badge ${isLive ? 'live' : 'static'}`;
      badge.textContent = isLive ? 'Live Pando' : 'Static Snapshot';
    }
    renderMemoryBranchDropdown();
    updateOmniBranchPill();
    if (state.selectedEntry) renderInspectorContent();
  }

  function normalizeBranchSlug(s) {
    return String(s || '').toLowerCase().replace(/[^a-z0-9]+/g, '');
  }

  function resolveBranchForEntry(entry) {
    const branches = state.pando.branches || [];
    if (!branches.length) return state.pando.activeBranch || 'main';
    if (!entry) return state.pando.activeBranch || branches[0].name || 'main';

    const candidates = [
      entry.pandoBranch,
      entry.pando_branch,
      entry.pandoKey,
      entry.primaryRepoName,
      entry.lead,
      entry.name,
      entry.id
    ].filter(Boolean);
    if (entry.path) {
      const tail = String(entry.path).split('/').filter(Boolean).pop();
      if (tail) candidates.push(tail);
    }
    if (Array.isArray(entry.aliases)) {
      for (const a of entry.aliases) if (a) candidates.push(a);
    }

    for (const c of candidates) {
      const low = String(c).trim().toLowerCase();
      const exact = branches.find(b => String(b.name).toLowerCase() === low || String(b.label || '').toLowerCase() === low);
      if (exact) return exact.name;
    }
    for (const c of candidates) {
      const slug = normalizeBranchSlug(c);
      if (!slug) continue;
      const fuzzy = branches.find(b => {
        const bn = normalizeBranchSlug(b.name);
        const bl = normalizeBranchSlug(b.label);
        return bn === slug || bl === slug || (bn.length >= 4 && slug.includes(bn)) || (slug.length >= 4 && bn.includes(slug));
      });
      if (fuzzy) return fuzzy.name;
    }
    const mainBr = branches.find(b => b.name === 'main');
    return mainBr ? mainBr.name : branches[0].name;
  }

  function openMemoryLensForBranch(branchName) {
    if (!state.pando.installed) {
      showToast('Pando memory store not detected');
      return;
    }
    const targetBranch = branchName || state.pando.activeBranch || 'main';
    state.pando.activeBranch = targetBranch;
    if (state.vw <= 980) closeInspector();
    setActiveLens('memory');
    renderMemoryBranchDropdown();
    loadPandoBranch(targetBranch, true);
  }

  function openMemoryLensForEntry(entry) {
    const branch = resolveBranchForEntry(entry);
    openMemoryLensForBranch(branch);
    showToast(`Memory Tree opened on branch "${branch}"`);
  }

  function pandoNodeKey(level, index) {
    return `${Number(level)}:${Number(index)}`;
  }

  function formatBytesCompact(n) {
    const num = Number(n || 0);
    if (!Number.isFinite(num) || num <= 0) return '0 B';
    if (num < 1024) return `${num.toLocaleString()} B`;
    return `${(num / 1024).toFixed(1)} KiB`;
  }

  function pandoLevelClass(level) {
    const lv = Number(level);
    if (lv <= 0) return 'mem-lvl-leaf';
    if (lv <= 2) return 'mem-lvl-low';
    if (lv <= 5) return 'mem-lvl-mid';
    return 'mem-lvl-high';
  }

  function formatNodeRange(node) {
    if (!node) return '';
    const st = node.start != null ? Number(node.start) : Number(node.index || 0);
    const en = node.end != null ? Number(node.end) : st;
    const span = node.span != null ? Number(node.span) : Math.max(1, en - st + 1);
    if (st === en) return `#${st} · 1 msg`;
    return `#${st}..${en} · ${span.toLocaleString()} msgs`;
  }

  // --- Static Demo Snapshot Resolvers (ONLY used when daemon is offline!) ---
  function getDemoBranchData(branch) {
    const map = (state.pando.demoData && state.pando.demoData.branches) || {};
    return map[branch] || map.main || Object.values(map)[0] || null;
  }

  function demoCollectAncestors(bdata, level, index) {
    const ancestors = [];
    let lv = Number(level) + 1;
    let idx = Math.floor(Number(index) / 2);
    const maxLv = Number(bdata.max_level || 0);
    while (lv <= maxLv) {
      const anc = bdata.nodes[pandoNodeKey(lv, idx)];
      if (anc) ancestors.push({ ...anc });
      lv++;
      idx = Math.floor(idx / 2);
    }
    return ancestors;
  }

  function demoBuildTreeResponse(branch) {
    const bdata = getDemoBranchData(branch);
    if (!bdata) return { ok: false, branch, frontier: [], root_nodes: [], count: 0, max_level: 0, levels_present: [] };
    const frontier = (bdata.frontier_keys || []).map(k => bdata.nodes[k]).filter(Boolean);
    const rootNodes = (bdata.root_keys || []).map(k => bdata.nodes[k]).filter(Boolean);
    return {
      ok: true,
      branch: bdata.branch,
      store: bdata.store || 'work',
      count: bdata.count || 0,
      max_level: bdata.max_level || 0,
      levels_present: bdata.levels_present || [],
      frontier,
      root_nodes: rootNodes
    };
  }

  function demoBuildNodeResponse(branch, level, index) {
    const bdata = getDemoBranchData(branch);
    if (!bdata) return { ok: false, error: 'Branch not found in static snapshot' };
    const node = bdata.nodes[pandoNodeKey(level, index)];
    if (!node) return { ok: false, error: `Node L${level} #${index} not found` };
    const children = [];
    if (Number(level) >= 1) {
      const c0 = bdata.nodes[pandoNodeKey(Number(level) - 1, Number(index) * 2)];
      const c1 = bdata.nodes[pandoNodeKey(Number(level) - 1, Number(index) * 2 + 1)];
      if (c0) children.push({ ...c0 });
      if (c1) children.push({ ...c1 });
    }
    const ancestors = demoCollectAncestors(bdata, level, index);
    const leaf = Number(level) === 0 ? (bdata.leaves[String(index)] || null) : null;
    return { ok: true, branch: bdata.branch, node: { ...node }, children, ancestors, leaf };
  }

  function demoBuildLeafResponse(branch, leafId) {
    const bdata = getDemoBranchData(branch);
    if (!bdata) return { ok: false, error: 'Branch not found in static snapshot' };
    const leaf = bdata.leaves[String(leafId)];
    if (!leaf) return { ok: false, error: `Leaf #${leafId} not found` };
    const l0 = bdata.nodes[pandoNodeKey(0, leafId)] || null;
    const ancestors = demoCollectAncestors(bdata, 0, leafId);
    return { ok: true, branch: bdata.branch, leaf: { ...leaf }, l0_node: l0 ? { ...l0 } : null, ancestors };
  }

  function demoBuildSearchResponse(branch, query) {
    const bdata = getDemoBranchData(branch);
    if (!bdata) return { ok: true, branch, query, results: [] };
    const q = String(query || '').trim().toLowerCase();
    if (!q) return { ok: true, branch: bdata.branch, query: '', results: [] };
    const results = [];
    for (const lf of Object.values(bdata.leaves || {})) {
      if (String(lf.text || '').toLowerCase().includes(q) || String(lf.kind || '').toLowerCase().includes(q) || String(lf.id) === q) {
        results.push({
          kind: 'leaf',
          level: 0,
          index: lf.id,
          id: lf.id,
          day: lf.day || '',
          snippet: String(lf.text || '').slice(0, 180),
          source_file: lf.source_file || '',
          line_no: lf.line_no || 0
        });
      }
    }
    for (const nd of Object.values(bdata.nodes || {})) {
      if (Number(nd.level) >= 1 && String(nd.text || '').toLowerCase().includes(q)) {
        results.push({
          kind: 'node',
          level: nd.level,
          index: nd.index,
          id: null,
          day: nd.day || '',
          snippet: String(nd.text || '').slice(0, 180),
          source_file: nd.source_file || '',
          line_no: nd.line_no || 0
        });
      }
    }
    return { ok: true, branch: bdata.branch, query, results: results.slice(0, 40) };
  }

  // --- Unified Live / Static Pando API Calls ---
  async function fetchPandoTree(branch) {
    if (state.pando.mode === 'live' && state.bridge.status === 'live') {
      const qs = new URLSearchParams({ branch });
      const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/pando/tree?${qs.toString()}`, { cache: 'no-store' }, 10000);
      const data = await res.json();
      if (!res.ok || data.ok === false) throw new Error(data.error || `HTTP ${res.status}`);
      return data;
    }
    return demoBuildTreeResponse(branch);
  }

  async function fetchPandoNode(branch, level, index, force = false) {
    const cacheKey = `${branch}::${pandoNodeKey(level, index)}`;
    if (!force && state.pando.nodeCache.has(cacheKey)) {
      return state.pando.nodeCache.get(cacheKey);
    }
    let data;
    if (state.pando.mode === 'live' && state.bridge.status === 'live') {
      const qs = new URLSearchParams({ branch, level: String(level), index: String(index) });
      const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/pando/node?${qs.toString()}`, { cache: 'no-store' }, 10000);
      data = await res.json();
      if (!res.ok || data.ok === false) throw new Error(data.error || `HTTP ${res.status}`);
    } else {
      data = demoBuildNodeResponse(branch, level, index);
      if (!data.ok) throw new Error(data.error || 'Node unavailable');
    }
    state.pando.nodeCache.set(cacheKey, data);
    return data;
  }

  async function fetchPandoLeaf(branch, leafId) {
    if (state.pando.mode === 'live' && state.bridge.status === 'live') {
      const qs = new URLSearchParams({ branch, id: String(leafId) });
      const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/pando/leaf?${qs.toString()}`, { cache: 'no-store' }, 10000);
      const data = await res.json();
      if (!res.ok || data.ok === false) throw new Error(data.error || `HTTP ${res.status}`);
      return data;
    }
    const data = demoBuildLeafResponse(branch, leafId);
    if (!data.ok) throw new Error(data.error || 'Leaf unavailable');
    return data;
  }

  async function fetchPandoSearch(branch, query) {
    if (state.pando.mode === 'live' && state.bridge.status === 'live') {
      const qs = new URLSearchParams({ branch, q: query });
      const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/pando/search?${qs.toString()}`, { cache: 'no-store' }, 10000);
      const data = await res.json();
      if (!res.ok || data.ok === false) throw new Error(data.error || `HTTP ${res.status}`);
      return data;
    }
    return demoBuildSearchResponse(branch, query);
  }

  async function loadPandoBranch(branch, autoSelectFirst = true) {
    const targetBranch = branch || state.pando.activeBranch || 'main';
    state.pando.activeBranch = targetBranch;
    state.pando.loadingTree = true;
    state.pando.error = null;
    state.pando.expandedKeys.clear();
    state.pando.cameFromKey = null;
    state.pando.searchQuery = '';
    state.pando.searchResults = null;
    const sInp = document.getElementById('memory-search-input');
    const sClr = document.getElementById('memory-search-clear');
    if (sInp) sInp.value = '';
    if (sClr) sClr.classList.remove('visible');
    renderMemoryBranchDropdown();
    renderMemoryLens();

    try {
      const tree = await fetchPandoTree(targetBranch);
      state.pando.treeData = tree;
      state.pando.loadingTree = false;
      const startList = state.pando.viewMode === 'full'
        ? ((tree.root_nodes && tree.root_nodes.length) ? tree.root_nodes : (tree.frontier || []))
        : ((tree.frontier && tree.frontier.length) ? tree.frontier : (tree.root_nodes || []));

      if (autoSelectFirst && startList.length) {
        const first = startList[0];
        await selectPandoNode(first.level, first.index, { expandInTree: first.level >= 1, preserveCameFrom: false });
      } else {
        state.pando.selectedKind = null;
        state.pando.selectedNode = null;
        state.pando.selectedChildren = [];
        state.pando.selectedAncestors = [];
        state.pando.selectedLeaf = null;
        state.pando.selectedL0 = null;
        renderMemoryLens();
      }
    } catch (err) {
      state.pando.loadingTree = false;
      state.pando.error = err.message || 'Could not load Pando tree';
      renderMemoryLens();
    }
  }

  async function selectPandoNode(level, index, opts = {}) {
    const lv = Number(level);
    const idx = Number(index);
    const key = pandoNodeKey(lv, idx);
    const branch = state.pando.activeBranch;
    const toggleCollapse = Boolean(opts.toggleCollapse);
    const expandInTree = opts.expandInTree !== false;

    if (toggleCollapse && state.pando.expandedKeys.has(key)) {
      state.pando.expandedKeys.delete(key);
      renderMemoryTreePane();
      return;
    }

    if (opts.cameFromKey !== undefined) {
      state.pando.cameFromKey = opts.cameFromKey;
    } else if (!opts.preserveCameFrom) {
      state.pando.cameFromKey = null;
    }

    state.pando.loadingKeys.add(key);
    renderMemoryTreePane();

    try {
      const data = await fetchPandoNode(branch, lv, idx, Boolean(opts.force));
      state.pando.loadingKeys.delete(key);
      const node = data.node || { level: lv, index: idx };
      const children = Array.isArray(data.children) ? data.children : [];
      const ancestors = Array.isArray(data.ancestors) ? data.ancestors : [];

      if (lv === 0) {
        state.pando.selectedKind = 'leaf';
        state.pando.selectedNode = node;
        state.pando.selectedL0 = node;
        state.pando.selectedLeaf = data.leaf || null;
        state.pando.selectedChildren = [];
        state.pando.selectedAncestors = ancestors;
        if (!state.pando.selectedLeaf) {
          try {
            const lfData = await fetchPandoLeaf(branch, idx);
            state.pando.selectedLeaf = lfData.leaf || null;
            if (!state.pando.selectedL0 && lfData.l0_node) state.pando.selectedL0 = lfData.l0_node;
            if (!ancestors.length && Array.isArray(lfData.ancestors)) state.pando.selectedAncestors = lfData.ancestors;
          } catch (_) {}
        }
      } else {
        state.pando.selectedKind = 'node';
        state.pando.selectedNode = node;
        state.pando.selectedChildren = children;
        state.pando.selectedAncestors = ancestors;
        state.pando.selectedLeaf = null;
        state.pando.selectedL0 = null;
        if (expandInTree && children.length) {
          state.pando.expandedKeys.add(key);
        }
      }
      renderMemoryLens();
    } catch (err) {
      state.pando.loadingKeys.delete(key);
      showToast(`Pando node load failed: ${err.message}`);
      renderMemoryLens();
    }
  }

  async function selectPandoLeaf(leafId, opts = {}) {
    const idNum = Number(leafId);
    const branch = state.pando.activeBranch;
    if (!opts.preserveCameFrom) state.pando.cameFromKey = null;

    try {
      const data = await fetchPandoLeaf(branch, idNum);
      state.pando.selectedKind = 'leaf';
      state.pando.selectedLeaf = data.leaf || { id: idNum, text: '(empty leaf)' };
      state.pando.selectedL0 = data.l0_node || null;
      state.pando.selectedNode = data.l0_node || { level: 0, index: idNum, start: idNum, end: idNum, span: 1 };
      state.pando.selectedChildren = [];
      state.pando.selectedAncestors = Array.isArray(data.ancestors) ? data.ancestors : [];
      // Also populate nodeCache for the ancestor path so tree expansion stays smooth
      renderMemoryLens();
    } catch (err) {
      showToast(`Pando leaf load failed: ${err.message}`);
    }
  }

  function jumpToPandoAncestor(targetLevel, targetIndex) {
    const tLv = Number(targetLevel);
    const tIdx = Number(targetIndex);
    // Compute which direct child of (tLv, tIdx) lies on the path we are climbing up from!
    const currentChain = [];
    if (state.pando.selectedNode) {
      currentChain.push({ level: Number(state.pando.selectedNode.level), index: Number(state.pando.selectedNode.index) });
    }
    for (const anc of (state.pando.selectedAncestors || [])) {
      currentChain.push({ level: Number(anc.level), index: Number(anc.index) });
    }
    const directChildOnPath = currentChain.find(n => n.level === tLv - 1);
    const cameFromKey = directChildOnPath ? pandoNodeKey(directChildOnPath.level, directChildOnPath.index) : null;
    selectPandoNode(tLv, tIdx, { expandInTree: true, cameFromKey });
  }

  function climbUpPando() {
    const ancs = [...(state.pando.selectedAncestors || [])].sort((a, b) => Number(a.level) - Number(b.level));
    if (!ancs.length) {
      showToast('Already at the root of this branch');
      return;
    }
    const parent = ancs[0];
    jumpToPandoAncestor(parent.level, parent.index);
  }

  let pandoSearchTimer = null;
  async function runPandoSearch(query) {
    const clean = String(query || '').trim();
    state.pando.searchQuery = clean;
    const clrBtn = document.getElementById('memory-search-clear');
    if (clrBtn) clrBtn.classList.toggle('visible', clean.length > 0);
    if (!clean) {
      state.pando.searchResults = null;
      state.pando.searching = false;
      renderMemoryTreePane();
      return;
    }
    state.pando.searching = true;
    renderMemoryTreePane();
    try {
      const data = await fetchPandoSearch(state.pando.activeBranch, clean);
      if (state.pando.searchQuery !== clean) return;
      state.pando.searchResults = Array.isArray(data.results) ? data.results : [];
      state.pando.searching = false;
      renderMemoryTreePane();
    } catch (err) {
      state.pando.searching = false;
      state.pando.searchResults = [];
      showToast(`Pando search failed: ${err.message}`);
      renderMemoryTreePane();
    }
  }

  function renderMemoryBranchDropdown() {
    const sel = document.getElementById('memory-branch-select');
    if (!sel) return;
    const branches = state.pando.branches || [];
    if (!branches.length) {
      sel.innerHTML = `<option value="main">Main Floor (work)</option>`;
      return;
    }
    sel.innerHTML = branches.map(b => {
      const label = b.label || b.name;
      const msgs = b.messages != null ? ` (${Number(b.messages).toLocaleString()} msgs)` : '';
      return `<option value="${escHtml(b.name)}" ${b.name === state.pando.activeBranch ? 'selected' : ''}>${escHtml(label)}${escHtml(msgs)}</option>`;
    }).join('');
    sel.value = state.pando.activeBranch;
  }

  function renderMemoryLens() {
    const titleEl = document.getElementById('memory-lens-title');
    if (titleEl) {
      const brObj = (state.pando.branches || []).find(b => b.name === state.pando.activeBranch);
      const brLabel = (brObj && (brObj.label || brObj.name)) || state.pando.activeBranch || 'main';
      titleEl.textContent = `Memory Tree · ${brLabel}`;
    }
    document.querySelectorAll('#memory-view-toggle .seg-btn').forEach(btn => {
      btn.classList.toggle('active', btn.dataset.memMode === state.pando.viewMode);
    });
    renderMemoryBreadcrumb();
    renderMemoryTreePane();
    renderMemoryInspectorPane();
  }

  function renderMemoryBreadcrumb() {
    const bar = document.getElementById('memory-breadcrumb-bar');
    if (!bar) return;
    const br = state.pando.activeBranch || 'main';
    const selNode = state.pando.selectedNode;
    const selLeaf = state.pando.selectedLeaf;

    if (!selNode && !selLeaf) {
      bar.innerHTML = `
        <button type="button" class="mem-crumb-btn current" data-crumb-root="1">Root (${escHtml(br)})</button>
        <span class="mem-crumb-hint">Select any node below to drill down from Root to Verbatim Leaf.</span>
      `;
      return;
    }

    const ancsTopDown = [...(state.pando.selectedAncestors || [])].sort((a, b) => Number(b.level) - Number(a.level));
    const parts = [];
    parts.push(`<button type="button" class="mem-crumb-btn" data-crumb-root="1">Root</button>`);

    for (const anc of ancsTopDown) {
      parts.push(`<span class="mem-crumb-sep">&gt;</span>`);
      parts.push(`<button type="button" class="mem-crumb-btn" data-crumb-level="${Number(anc.level)}" data-crumb-index="${Number(anc.index)}" title="${escHtml(formatNodeRange(anc))}">L${Number(anc.level)} #${Number(anc.index)}</button>`);
    }

    if (state.pando.selectedKind === 'leaf') {
      const l0 = state.pando.selectedL0 || selNode;
      const leafId = selLeaf && selLeaf.id != null ? Number(selLeaf.id) : (l0 ? Number(l0.index) : 0);
      if (l0) {
        parts.push(`<span class="mem-crumb-sep">&gt;</span>`);
        parts.push(`<button type="button" class="mem-crumb-btn" data-crumb-level="0" data-crumb-index="${Number(l0.index)}">L0 #${Number(l0.index)}</button>`);
      }
      parts.push(`<span class="mem-crumb-sep">&gt;</span>`);
      parts.push(`<button type="button" class="mem-crumb-btn current" disabled>Leaf #${leafId}</button>`);
    } else if (selNode) {
      parts.push(`<span class="mem-crumb-sep">&gt;</span>`);
      parts.push(`<button type="button" class="mem-crumb-btn current" disabled>L${Number(selNode.level)} #${Number(selNode.index)}</button>`);
    }

    bar.innerHTML = parts.join('');
    bar.querySelectorAll('[data-crumb-root]').forEach(btn => {
      btn.onclick = () => {
        state.pando.expandedKeys.clear();
        state.pando.cameFromKey = null;
        state.pando.selectedKind = null;
        state.pando.selectedNode = null;
        state.pando.selectedChildren = [];
        state.pando.selectedAncestors = [];
        state.pando.selectedLeaf = null;
        state.pando.selectedL0 = null;
        renderMemoryLens();
      };
    });
    bar.querySelectorAll('[data-crumb-level]').forEach(btn => {
      btn.onclick = () => jumpToPandoAncestor(Number(btn.dataset.crumbLevel), Number(btn.dataset.crumbIndex));
    });
  }

  function renderMemoryTreeNodeRecursive(node, depth = 0) {
    const lv = Number(node.level);
    const idx = Number(node.index);
    const key = pandoNodeKey(lv, idx);
    const cacheKey = `${state.pando.activeBranch}::${key}`;
    const cached = state.pando.nodeCache.get(cacheKey);
    const isExpanded = state.pando.expandedKeys.has(key);
    const isLoading = state.pando.loadingKeys.has(key);
    const isSelected = state.pando.selectedNode && Number(state.pando.selectedNode.level) === lv && Number(state.pando.selectedNode.index) === idx;
    const isCameFrom = state.pando.cameFromKey === key;
    const canDig = lv >= 1 && node.has_children !== false;
    const children = (cached && Array.isArray(cached.children)) ? cached.children : [];

    return `
      <div class="mem-tree-branch">
        <div class="mem-node-card ${isSelected ? 'selected' : ''} ${isCameFrom ? 'came-from' : ''}" data-mem-node-level="${lv}" data-mem-node-index="${idx}">
          <div class="mem-node-top">
            <div class="mem-node-badges">
              <span class="mem-lvl-badge ${pandoLevelClass(lv)}">${lv === 0 ? 'L0 · LEAF' : 'L' + lv} #${idx}</span>
              <span class="mem-range-pill">${escHtml(formatNodeRange(node))}</span>
            </div>
            <span class="mem-day-stamp">${escHtml(node.day || '')}</span>
          </div>
          <div class="mem-node-preview">${escHtml(node.text || '(summary pending)')}</div>
          <div class="mem-node-foot">
            <span class="mem-day-stamp">${node.size ? escHtml(formatBytesCompact(node.size)) : ''}${isCameFrom ? ' · <span class="mem-came-tag">Previous Path</span>' : ''}</span>
            ${canDig ? `
              <button type="button" class="mini-btn" data-mem-toggle-level="${lv}" data-mem-toggle-index="${idx}">
                ${isLoading ? 'Loading...' : (isExpanded ? 'Collapse' : 'Dig Deeper (2 children)')}
              </button>
            ` : `
              <span class="mem-day-stamp">Open Verbatim Leaf &rarr;</span>
            `}
          </div>
        </div>
        ${isExpanded && children.length ? `
          <div class="mem-node-children">
            ${children.map(ch => renderMemoryTreeNodeRecursive(ch, depth + 1)).join('')}
          </div>
        ` : ''}
      </div>
    `;
  }

  function renderMemoryTreePane() {
    const listEl = document.getElementById('memory-tree-list');
    const statsEl = document.getElementById('memory-tree-stats');
    const climbBtn = document.getElementById('memory-climb-up-btn');
    if (!listEl) return;

    const tree = state.pando.treeData;
    if (climbBtn) {
      climbBtn.disabled = !(state.pando.selectedAncestors && state.pando.selectedAncestors.length > 0);
    }

    if (state.pando.loadingTree) {
      if (statsEl) statsEl.textContent = `Loading ${state.pando.activeBranch}...`;
      listEl.innerHTML = '<div class="mem-empty-state">Loading Pando binary memory tree...</div>';
      return;
    }

    if (state.pando.error) {
      if (statsEl) statsEl.textContent = 'Unavailable';
      listEl.innerHTML = `<div class="mem-empty-state">${escHtml(state.pando.error)}</div>`;
      return;
    }

    // Live Search Results Mode
    if (state.pando.searchQuery) {
      const resList = state.pando.searchResults || [];
      if (statsEl) {
        statsEl.textContent = state.pando.searching
          ? `Searching "${state.pando.searchQuery}"...`
          : `${resList.length} matches for "${state.pando.searchQuery}"`;
      }
      if (state.pando.searching) {
        listEl.innerHTML = '<div class="mem-empty-state">Searching summaries and verbatim leaves...</div>';
        return;
      }
      if (!resList.length) {
        listEl.innerHTML = `<div class="mem-empty-state">No matches found for "${escHtml(state.pando.searchQuery)}" in branch ${escHtml(state.pando.activeBranch)}.</div>`;
        return;
      }
      listEl.innerHTML = resList.map(r => {
        const isLeaf = r.kind === 'leaf' || (r.id != null && (r.level == null || Number(r.level) === 0));
        const badgeText = isLeaf ? `LEAF #${r.id != null ? r.id : r.index}` : `L${Number(r.level)} #${Number(r.index)}`;
        const badgeCls = isLeaf ? 'mem-lvl-leaf' : pandoLevelClass(r.level);
        return `
          <div class="mem-node-card" data-search-kind="${isLeaf ? 'leaf' : 'node'}" data-search-level="${r.level != null ? Number(r.level) : 0}" data-search-index="${r.index != null ? Number(r.index) : 0}" data-search-id="${r.id != null ? Number(r.id) : (r.index != null ? Number(r.index) : 0)}">
            <div class="mem-node-top">
              <div class="mem-node-badges">
                <span class="mem-lvl-badge ${badgeCls}">${escHtml(badgeText)}</span>
                ${r.source_file ? `<span class="mem-range-pill">${escHtml(String(r.source_file).split('/').slice(-2).join('/'))}${r.line_no ? ':' + r.line_no : ''}</span>` : ''}
              </div>
              <span class="mem-day-stamp">${escHtml(r.day || '')}</span>
            </div>
            <div class="mem-node-preview">${escHtml(r.snippet || '')}</div>
          </div>
        `;
      }).join('');

      listEl.querySelectorAll('[data-search-kind]').forEach(el => {
        el.onclick = () => {
          if (el.dataset.searchKind === 'leaf') {
            selectPandoLeaf(Number(el.dataset.searchId));
          } else {
            selectPandoNode(Number(el.dataset.searchLevel), Number(el.dataset.searchIndex), { expandInTree: true });
          }
        };
      });
      return;
    }

    if (!tree) {
      if (statsEl) statsEl.textContent = 'No branch loaded';
      listEl.innerHTML = '<div class="mem-empty-state">Choose a Pando branch to inspect its memory tree.</div>';
      return;
    }

    const modeLabel = state.pando.viewMode === 'full' ? 'Full Tree' : 'Frontier';
    if (statsEl) {
      statsEl.textContent = `${modeLabel} · ${Number(tree.count || 0).toLocaleString()} msgs · Max L${Number(tree.max_level || 0)}`;
    }

    const roots = state.pando.viewMode === 'full'
      ? ((tree.root_nodes && tree.root_nodes.length) ? tree.root_nodes : (tree.frontier || []))
      : ((tree.frontier && tree.frontier.length) ? tree.frontier : (tree.root_nodes || []));

    if (!roots.length) {
      listEl.innerHTML = `<div class="mem-empty-state">Branch "${escHtml(tree.branch || state.pando.activeBranch)}" has no recorded messages yet.</div>`;
      return;
    }

    listEl.innerHTML = roots.map(n => renderMemoryTreeNodeRecursive(n, 0)).join('');

    listEl.querySelectorAll('[data-mem-node-level]').forEach(card => {
      card.addEventListener('click', (ev) => {
        if (ev.target.closest('[data-mem-toggle-level]')) return;
        selectPandoNode(Number(card.dataset.memNodeLevel), Number(card.dataset.memNodeIndex), { expandInTree: true });
      });
    });

    listEl.querySelectorAll('[data-mem-toggle-level]').forEach(btn => {
      btn.addEventListener('click', (ev) => {
        ev.stopPropagation();
        selectPandoNode(Number(btn.dataset.memToggleLevel), Number(btn.dataset.memToggleIndex), { expandInTree: true, toggleCollapse: true });
      });
    });
  }

  function renderMemoryAncestorLadder(ancestors) {
    const ancsUp = [...(ancestors || [])].sort((a, b) => Number(a.level) - Number(b.level));
    if (!ancsUp.length) {
      return `
        <div class="mem-detail-card">
          <div class="mem-card-head">
            <span class="mem-card-kicker">Ancestor Summary Ladder</span>
            <span class="mem-range-pill">At Branch Root</span>
          </div>
          <div class="mem-day-stamp">This node is at the top of the branch tree.</div>
        </div>
      `;
    }
    return `
      <div class="mem-detail-card">
        <div class="mem-card-head">
          <span class="mem-card-kicker">Ancestor Summary Ladder (Climb Back Up to Root)</span>
          <span class="mem-range-pill">${ancsUp.length} levels up</span>
        </div>
        <div class="mem-ladder-list">
          ${ancsUp.map(anc => `
            <button type="button" class="mem-ladder-item" data-ladder-level="${Number(anc.level)}" data-ladder-index="${Number(anc.index)}">
              <div class="mem-node-top">
                <div class="mem-node-badges">
                  <span class="mem-lvl-badge ${pandoLevelClass(anc.level)}">L${Number(anc.level)} #${Number(anc.index)}</span>
                  <span class="mem-range-pill">${escHtml(formatNodeRange(anc))}</span>
                </div>
                <span class="mem-day-stamp">${escHtml(anc.day || '')} · Climb Up &uarr;</span>
              </div>
              <div class="mem-node-preview">${escHtml(anc.text || '')}</div>
            </button>
          `).join('')}
        </div>
      </div>
    `;
  }

  function renderMemoryInspectorPane() {
    const pane = document.getElementById('memory-inspector-body');
    if (!pane) return;

    if (state.pando.loadingTree) {
      pane.innerHTML = '<div class="mem-empty-state">Loading branch details...</div>';
      return;
    }

    if (!state.pando.selectedKind) {
      pane.innerHTML = `
        <div class="mem-empty-state">
          <strong>Select any summary node or leaf on the left.</strong><br>
          Dig down through binary summary levels to inspect exact verbatim JSONL messages, source line numbers, L0 compression fidelity, and the clickable ancestor ladder back up to Root.
        </div>
      `;
      return;
    }

    // CASE A: Verbatim Leaf Audit (Level 0 / Verbatim Message)
    if (state.pando.selectedKind === 'leaf') {
      const leaf = state.pando.selectedLeaf || {};
      const l0 = state.pando.selectedL0 || state.pando.selectedNode;
      const leafId = leaf.id != null ? Number(leaf.id) : (l0 ? Number(l0.index) : 0);
      const leafSrc = leaf.source_file ? `${leaf.source_file}${leaf.line_no ? ':' + leaf.line_no : ''}` : '(source path unavailable)';
      const l0Src = l0 && l0.source_file ? `${l0.source_file}${l0.line_no ? ':' + l0.line_no : ''}` : '';
      const ratioTxt = (leaf.size && l0 && l0.size)
        ? `${Math.max(1, Math.round((Number(l0.size) / Number(leaf.size)) * 100))}% of verbatim`
        : '';

      pane.innerHTML = `
        <!-- 1. Exact Source File & Metadata Badge -->
        <div class="mem-detail-card accent-emerald">
          <div class="mem-card-head">
            <div class="mem-node-badges">
              <span class="mem-lvl-badge mem-lvl-leaf">VERBATIM LEAF #${leafId}</span>
              <span class="meta-chip clean">${escHtml(leaf.kind || 'message')}</span>
              ${leaf.day ? `<span class="mem-range-pill">${escHtml(leaf.day)}</span>` : ''}
              ${leaf.size ? `<span class="mem-range-pill">${escHtml(formatBytesCompact(leaf.size))}</span>` : ''}
            </div>
            ${(state.pando.selectedAncestors && state.pando.selectedAncestors.length) ? `<button type="button" class="mini-btn" id="mem-detail-climb-btn">Climb Up &uarr;</button>` : ''}
          </div>
          <div class="mem-source-line">
            <span>${escHtml(leafSrc)}</span>
            <button type="button" class="mini-btn" id="mem-copy-leaf-path">Copy Path</button>
          </div>
        </div>

        <!-- 2. L0 Summary Card -->
        <div class="mem-detail-card accent-brass">
          <div class="mem-card-head">
            <span class="mem-card-kicker">L0 Summary (Compression Audit)</span>
            <div class="mem-node-badges">
              ${l0 && l0.size ? `<span class="mem-range-pill">${escHtml(formatBytesCompact(l0.size))}</span>` : ''}
              ${ratioTxt ? `<span class="mem-range-pill">${escHtml(ratioTxt)}</span>` : ''}
            </div>
          </div>
          <div class="mem-prose-body">${escHtml((l0 && l0.text) || 'No L0 summary recorded for this leaf yet.')}</div>
          ${l0Src ? `
            <div class="mem-source-line">
              <span>${escHtml(l0Src)}</span>
              <button type="button" class="mini-btn" id="mem-copy-l0-path">Copy Tree Path</button>
            </div>
          ` : ''}
        </div>

        <!-- 3. Exact Verbatim Source Text Card -->
        <div class="mem-detail-card accent-teal">
          <div class="mem-card-head">
            <span class="mem-card-kicker">Exact Verbatim Source Text</span>
            <button type="button" class="mini-btn" id="mem-copy-verbatim">Copy Verbatim</button>
          </div>
          <div class="mem-verbatim-scroll">${escHtml(leaf.text || '(Verbatim leaf content unavailable)')}</div>
        </div>

        <!-- 4. Full Ancestor Ladder Back Up to Root (L1 -> L2 -> ... -> Top) -->
        ${renderMemoryAncestorLadder(state.pando.selectedAncestors)}
      `;

      const copyLeafBtn = pane.querySelector('#mem-copy-leaf-path');
      if (copyLeafBtn) copyLeafBtn.onclick = () => copyText(leafSrc, 'Verbatim source path copied');
      const copyL0Btn = pane.querySelector('#mem-copy-l0-path');
      if (copyL0Btn) copyL0Btn.onclick = () => copyText(l0Src, 'L0 tree file path copied');
      const copyVerbBtn = pane.querySelector('#mem-copy-verbatim');
      if (copyVerbBtn) copyVerbBtn.onclick = () => copyText(leaf.text || '', 'Verbatim text copied');
      const climbBtn = pane.querySelector('#mem-detail-climb-btn');
      if (climbBtn) climbBtn.onclick = () => climbUpPando();
      pane.querySelectorAll('[data-ladder-level]').forEach(btn => {
        btn.onclick = () => jumpToPandoAncestor(Number(btn.dataset.ladderLevel), Number(btn.dataset.ladderIndex));
      });
      return;
    }

    // CASE B: Summary Node (Level >= 1)
    const node = state.pando.selectedNode || {};
    const children = state.pando.selectedChildren || [];
    const nodeSrc = node.source_file ? `${node.source_file}${node.line_no ? ':' + node.line_no : ''}` : '(tree file path unavailable)';

    pane.innerHTML = `
      <div class="mem-detail-card accent-brass">
        <div class="mem-card-head">
          <div class="mem-node-badges">
            <span class="mem-lvl-badge ${pandoLevelClass(node.level)}">L${Number(node.level)} #${Number(node.index)}</span>
            <span class="mem-range-pill">${escHtml(formatNodeRange(node))}</span>
            ${node.day ? `<span class="mem-range-pill">${escHtml(node.day)}</span>` : ''}
            ${node.size ? `<span class="mem-range-pill">${escHtml(formatBytesCompact(node.size))}</span>` : ''}
          </div>
          ${(state.pando.selectedAncestors && state.pando.selectedAncestors.length) ? `<button type="button" class="mini-btn" id="mem-detail-climb-btn">Climb Up &uarr;</button>` : ''}
        </div>
        <div class="mem-source-line">
          <span>${escHtml(nodeSrc)}</span>
          <button type="button" class="mini-btn" id="mem-copy-node-path">Copy Tree Path</button>
        </div>
        <div class="mem-prose-body">${escHtml(node.text || '(summary unavailable)')}</div>
      </div>

      ${children.length ? `
        <div class="mem-detail-card accent-teal">
          <div class="mem-card-head">
            <span class="mem-card-kicker">Child Branches (Click to Dig Deeper)</span>
            <span class="mem-range-pill">${children.length} children</span>
          </div>
          <div class="mem-children-grid">
            ${children.map(ch => {
              const cKey = pandoNodeKey(ch.level, ch.index);
              const isCame = state.pando.cameFromKey === cKey;
              return `
                <button type="button" class="mem-child-btn ${isCame ? 'came-from' : ''}" data-child-level="${Number(ch.level)}" data-child-index="${Number(ch.index)}">
                  <div class="mem-node-top">
                    <span class="mem-lvl-badge ${pandoLevelClass(ch.level)}">${Number(ch.level) === 0 ? 'L0 · LEAF' : 'L' + Number(ch.level)} #${Number(ch.index)}</span>
                    <span class="mem-day-stamp">${isCame ? 'Previous Path' : escHtml(ch.day || '')}</span>
                  </div>
                  <div class="mem-range-pill">${escHtml(formatNodeRange(ch))}</div>
                  <div class="mem-node-preview">${escHtml(ch.text || '')}</div>
                  <div class="mem-day-stamp">${Number(ch.level) === 0 ? 'Inspect Verbatim Leaf &rarr;' : 'Dig Deeper &rarr;'}</div>
                </button>
              `;
            }).join('')}
          </div>
        </div>
      ` : ''}

      ${renderMemoryAncestorLadder(state.pando.selectedAncestors)}
    `;

    const copyNodeBtn = pane.querySelector('#mem-copy-node-path');
    if (copyNodeBtn) copyNodeBtn.onclick = () => copyText(nodeSrc, 'Tree file path copied');
    const climbBtn = pane.querySelector('#mem-detail-climb-btn');
    if (climbBtn) climbBtn.onclick = () => climbUpPando();
    pane.querySelectorAll('[data-child-level]').forEach(btn => {
      btn.onclick = () => selectPandoNode(Number(btn.dataset.childLevel), Number(btn.dataset.childIndex), { expandInTree: true });
    });
    pane.querySelectorAll('[data-ladder-level]').forEach(btn => {
      btn.onclick = () => jumpToPandoAncestor(Number(btn.dataset.ladderLevel), Number(btn.dataset.ladderIndex));
    });
  }

  // =========================================================================
  // 13.7 CONTEXT-AWARE OMNIBAR + CONTINUOUS WALKIE-TALKIE VOICE ENGINE (v8.6)
  // =========================================================================
  let activeSpeechRec = null;
  let activeMediaRec = null;
  let activeAudioChunks = [];
  let nativeMicActive = false;
  let nativeMicPendingMode = null;
  let activeTtsAudio = null;
  let activeTtsQueueId = 0;
  let pendingOmniSubmitCount = 0;
  let audioMeterRaf = null;
  let audioMeterCtx = null;
  let audioMeterAnalyser = null;
  let audioMeterPhase = 0;

  const INSECURE_MIC_HTTPS_URL = '';

  function hasNativeAndroidMic() {
    try {
      return !!(window.CanopyNativeMic
        && typeof window.CanopyNativeMic.isAvailable === 'function'
        && window.CanopyNativeMic.isAvailable());
    } catch (_) {
      return false;
    }
  }

  window.__canopyNativeMicPermission = (granted) => {
    const resumeMode = nativeMicPendingMode;
    nativeMicPendingMode = null;
    if (granted) {
      if (resumeMode && state.omni.micState === 'idle') {
        startMic(resumeMode);
      } else {
        showToast('Microphone permission granted');
      }
      return;
    }
    nativeMicActive = false;
    state.omni.micState = 'idle';
    stopAudioLevelMeter();
    updateMicUi();
    updateOmnibarContext();
    showToast('Microphone permission denied. Allow Microphone in Android settings.');
  };

  window.__canopyNativeMicResult = async (base64Wav, durationMs) => {
    nativeMicActive = false;
    if (!state.omni.speaking) stopAudioLevelMeter();
    const inp = document.getElementById('omni-input');
    if (!base64Wav || typeof base64Wav !== 'string' || !base64Wav.length) {
      updateOmnibarContext();
      return;
    }
    try {
      const binStr = atob(base64Wav);
      const bytes = new Uint8Array(binStr.length);
      for (let i = 0; i < binStr.length; i++) bytes[i] = binStr.charCodeAt(i);
      const blob = new Blob([bytes], { type: 'audio/wav' });
      const apiBase = (state.bridge && state.bridge.baseUrl) ? state.bridge.baseUrl : '';
      const res = await fetchWithTimeout(`${apiBase}/api/voice/transcribe`, {
        method: 'POST',
        headers: { 'Content-Type': 'audio/wav' },
        body: blob
      }, 15000);
      const data = await res.json();
      if (res.ok && data && data.ok && data.text) {
        const polished = cleanVoiceTranscript(data.text);
        if (inp) inp.value = polished;
        if (polished) {
          await submitOmnibarInput(true);
          return;
        }
      } else if (data && data.offline) {
        showToast(data.error || 'Local voice STT server offline (run daisugi voice serve)');
      } else if (data && data.error) {
        showToast(`Voice STT error: ${data.error}`);
      } else if (res.ok && data && data.ok && !data.text) {
        showToast('No speech detected');
      }
    } catch (_) {
      showToast('Voice transcription request failed');
    }
    updateOmnibarContext();
  };

  function syncOmniLoopButton() {
    const loopBtn = document.getElementById('omni-loop-btn');
    const loopLbl = document.getElementById('omni-loop-label');
    const on = !!state.omni.loopMode;
    if (loopBtn) {
      loopBtn.classList.toggle('active', on);
      loopBtn.setAttribute('aria-pressed', on ? 'true' : 'false');
    }
    if (loopLbl) {
      loopLbl.textContent = on ? 'Loop: ON' : 'Loop';
    }
  }

  function loadOmniLoopPreference() {
    try {
      state.omni.loopMode = localStorage.getItem(LOOP_STORAGE_KEY) === '1';
    } catch (_) {
      state.omni.loopMode = false;
    }
    syncOmniLoopButton();
  }

  function toggleOmniLoopMode() {
    state.omni.loopMode = !state.omni.loopMode;
    try { localStorage.setItem(LOOP_STORAGE_KEY, state.omni.loopMode ? '1' : '0'); } catch (_) {}
    syncOmniLoopButton();
    if (state.omni.loopMode) playWalkieChime('ready');
    showToast(state.omni.loopMode
      ? 'Loop: ON (speaks replies aloud, chimes, and rearms mic)'
      : 'Loop: OFF');
  }

  function stopAudioLevelMeter() {
    if (audioMeterRaf) {
      cancelAnimationFrame(audioMeterRaf);
      audioMeterRaf = null;
    }
    if (audioMeterCtx) {
      try { audioMeterCtx.close(); } catch (_) {}
      audioMeterCtx = null;
      audioMeterAnalyser = null;
    }
    document.querySelectorAll('.omni-audio-meter span').forEach(bar => {
      bar.style.height = '4px';
    });
  }

  function startAudioLevelMeter(stream = null) {
    stopAudioLevelMeter();
    let dataBuf = null;
    if (stream && (window.AudioContext || window.webkitAudioContext)) {
      try {
        const AudioCtx = window.AudioContext || window.webkitAudioContext;
        audioMeterCtx = new AudioCtx();
        const src = audioMeterCtx.createMediaStreamSource(stream);
        audioMeterAnalyser = audioMeterCtx.createAnalyser();
        audioMeterAnalyser.fftSize = 64;
        src.connect(audioMeterAnalyser);
        dataBuf = new Uint8Array(audioMeterAnalyser.frequencyBinCount);
      } catch (_) {
        audioMeterCtx = null;
        audioMeterAnalyser = null;
      }
    }
    const tick = () => {
      if (state.omni.micState === 'idle' && !state.omni.speaking) {
        stopAudioLevelMeter();
        return;
      }
      audioMeterPhase += 0.19;
      let level = 0;
      if (audioMeterAnalyser && dataBuf) {
        audioMeterAnalyser.getByteTimeDomainData(dataBuf);
        let sum = 0;
        for (let i = 0; i < dataBuf.length; i++) {
          const v = (dataBuf[i] - 128) / 128;
          sum += v * v;
        }
        level = Math.min(1, Math.sqrt(sum / dataBuf.length) * 3.6);
      } else if (nativeMicActive && hasNativeAndroidMic() && typeof window.CanopyNativeMic.getLevel === 'function') {
        try {
          const lv = Number(window.CanopyNativeMic.getLevel());
          level = Number.isFinite(lv) ? Math.max(0.08, Math.min(1, lv)) : 0.25;
        } catch (_) {
          level = 0.25;
        }
      } else {
        level = 0.25 + 0.45 * Math.abs(Math.sin(audioMeterPhase));
      }
      const weights = [0.55, 0.9, 1.0, 0.85, 0.6];
      document.querySelectorAll('.omni-audio-meter').forEach(meter => {
        const bars = meter.querySelectorAll('span');
        bars.forEach((b, idx) => {
          const wobble = 0.72 + 0.28 * Math.sin(audioMeterPhase * 1.4 + idx * 1.15);
          const h = Math.max(4, Math.min(16, Math.round(4 + level * 12 * weights[idx % weights.length] * wobble)));
          b.style.height = `${h}px`;
        });
      });
      audioMeterRaf = requestAnimationFrame(tick);
    };
    audioMeterRaf = requestAnimationFrame(tick);
  }

  function showInsecureMicNotice() {
    const banner = document.getElementById('omni-insecure-banner');
    if (banner) banner.classList.add('open');
    showToast(`Browser blocks mic over plain HTTP: open HTTPS link (${INSECURE_MIC_HTTPS_URL}) for phone voice`);
  }

  function updateMicGestureHud(mode, dragProgress = 0) {
    const hud = document.getElementById('omni-mic-gesture-hud');
    const txt = document.getElementById('omni-gesture-hud-text');
    const target = document.getElementById('omni-lock-target');
    if (!hud) return;
    if (mode === 'idle') {
      hud.classList.remove('open', 'locked', 'lock-near');
      state.omni.gestureHudOpen = false;
      if (target) target.style.transform = '';
      return;
    }
    hud.classList.add('open');
    state.omni.gestureHudOpen = true;
    if (mode === 'locked') {
      hud.classList.add('locked');
      hud.classList.remove('lock-near');
      if (txt) txt.textContent = 'Locked · Tap Stop or say "over"';
      if (target) target.style.transform = '';
    } else {
      hud.classList.remove('locked');
      hud.classList.toggle('lock-near', dragProgress >= 0.55);
      if (txt) txt.textContent = 'Release to send  ·  Slide up to lock';
      if (target) {
        const lift = Math.round(Math.min(1, Math.max(0, dragProgress)) * -6);
        const sc = (1 + Math.min(1, Math.max(0, dragProgress)) * 0.18).toFixed(2);
        target.style.transform = `translateY(${lift}px) scale(${sc})`;
      }
    }
  }

  function playWalkieChime(kind = 'ready') {
    try {
      const AudioCtx = window.AudioContext || window.webkitAudioContext;
      if (!AudioCtx) return;
      const ac = new AudioCtx();
      const now = ac.currentTime;
      const notes = kind === 'rearm' ? [523.25, 659.25] : (kind === 'send' ? [440, 587.33] : [493.88]);
      notes.forEach((freq, i) => {
        const osc = ac.createOscillator();
        const gain = ac.createGain();
        osc.type = 'sine';
        osc.frequency.setValueAtTime(freq, now + i * 0.085);
        gain.gain.setValueAtTime(0.001, now + i * 0.085);
        gain.gain.exponentialRampToValueAtTime(0.06, now + i * 0.085 + 0.015);
        gain.gain.exponentialRampToValueAtTime(0.0001, now + i * 0.085 + 0.22);
        osc.connect(gain);
        gain.connect(ac.destination);
        osc.start(now + i * 0.085);
        osc.stop(now + i * 0.085 + 0.24);
      });
      setTimeout(() => { try { ac.close(); } catch (_) {} }, 600);
    } catch (_) {}
  }

  function getActiveOmniTarget() {
    const sel = state.selectedEntry || state.omni.pinnedEntry;
    const activeLead = state.activeStatelessLead;
    if (state.omni.targetMode === 'steward' || (!sel && !activeLead && state.omni.targetMode === 'auto')) {
      return {
        target_type: 'steward',
        label: 'Floor · Steward (Stateless)',
        lead_id: 'steward',
        pando_branch: 'root',
        repo_id: '',
        project_name: 'Workshop Floor',
        repo_path: '',
        session_id: '',
        harness: ''
      };
    }
    if (state.omni.targetMode === 'session' && state.focusedSessionId) {
      const matched = sel ? findStatelessLeadForEntry(sel) : null;
      return {
        target_type: 'session',
        label: `${state.focusedHarness || 'Session'} · ${state.focusedSessionId.slice(0, 10)}`,
        lead_id: matched ? matched.id : '',
        pando_branch: matched ? (matched.pando_branch || 'root') : '',
        repo_id: sel ? (sel.repo_id || sel.id) : (state.focusedRepoId || ''),
        project_name: sel ? sel.name : 'Active Session',
        repo_path: sel ? (sel.path || '') : '',
        session_id: state.focusedSessionId,
        harness: state.focusedHarness || 'sprig'
      };
    }
    if (activeLead && state.omni.targetMode === 'repo') {
      return {
        target_type: 'repo',
        label: `${activeLead.name} · ${activeLead.pando_branch || 'root'}`,
        lead_id: activeLead.id,
        pando_branch: activeLead.pando_branch || 'root',
        repo_id: activeLead.id,
        project_name: activeLead.name,
        repo_path: activeLead.workspace || '',
        session_id: '',
        harness: ''
      };
    }
    if (sel) {
      const matched = findStatelessLeadForEntry(sel);
      return {
        target_type: 'repo',
        label: matched ? `${sel.name} (${matched.name})` : sel.name,
        lead_id: matched ? matched.id : '',
        pando_branch: matched ? (matched.pando_branch || 'root') : '',
        repo_id: sel.repo_id || sel.id,
        project_name: sel.name,
        repo_path: (matched && matched.workspace) || sel.path || '',
        session_id: state.focusedRepoId === sel.id ? (state.focusedSessionId || '') : '',
        harness: state.focusedRepoId === sel.id ? (state.focusedHarness || '') : ''
      };
    }
    return {
      target_type: 'steward',
      label: 'Floor · Steward (Stateless)',
      lead_id: 'steward',
      pando_branch: 'root',
      repo_id: '',
      project_name: 'Workshop Floor',
      repo_path: '',
      session_id: '',
      harness: ''
    };
  }

  function updateOmnibarContext() {
    const tgt = getActiveOmniTarget();
    const lbl = document.getElementById('omni-target-label');
    const inp = document.getElementById('omni-input');
    if (lbl) lbl.textContent = tgt.label;
    if (inp && state.omni.micState === 'idle') {
      inp.placeholder = tgt.target_type === 'steward'
        ? 'Talk to Steward, or /go, /skin kyoto, /lens kanban (Press /)'
        : `Message ${tgt.label}, or /go, /skin, /lens...`;
    }

    const pill = document.getElementById('omni-status-pill');
    const vmeta = document.getElementById('omni-voice-engine-meta');
    const isLive = state.bridge.status === 'live';
    const vs = state.omni.voiceStatus || {};
    if (pill) {
      pill.className = `omni-status-pill ${isLive ? 'live' : 'offline'}`;
      pill.textContent = isLive
        ? (vs.stt_local ? `Live Daemon · Voice ${vs.stt_engine || ':7477'}` : 'Live Daemon · Local Steward & Chat')
        : 'Static Preview · Local Daemon Offline';
    }
    if (vmeta) {
      const nativeMic = hasNativeAndroidMic();
      const sttStr = nativeMic
        ? (isLive && vs.stt_local ? `STT: Android Native Mic -> ${vs.stt_engine}` : 'STT: Android Native Mic')
        : (isLive && vs.stt_local ? `STT: ${vs.stt_engine} (:7477)` : 'STT: Browser SpeechRecognition');
      const ttsStr = isLive && vs.tts_local
        ? (vs.tts_engine === 'kokoro-82m-builtin' ? 'TTS: Kokoro-82M (built-in)' : `TTS: ${vs.tts_engine || 'Kokoro'}`)
        : 'TTS: Browser SpeechSynthesis';
      vmeta.textContent = `${sttStr} · ${ttsStr}`;
    }
    const ttsChip = document.getElementById('omni-tts-engine-chip');
    if (ttsChip) {
      if (isLive && vs.tts_local) {
        ttsChip.textContent = vs.tts_engine === 'kokoro-82m-builtin'
          ? (vs.tts_warmed ? `Kokoro-82M (${vs.tts_device || 'warm'})` : 'Kokoro-82M Built-In')
          : `Kokoro (${vs.tts_engine || 'local'})`;
      } else {
        ttsChip.textContent = 'Browser TTS Fallback';
      }
    }

    const micBtn = document.getElementById('omni-mic-btn');
    if (micBtn) {
      const engineHint = isLive && vs.stt_local
        ? `Local daisugi voice (${vs.stt_engine}) active.`
        : 'Using browser SpeechRecognition fallback (run daisugi voice serve for local STT).';
      micBtn.title = `Hold Space (PTT) or Click / CapsLock to lock open. Say 'over' or 'send it' to send. ${engineHint}`;
    }
    updateOmniBranchPill();
  }

  function renderOmniTargetPopover() {
    const pop = document.getElementById('omni-target-popover');
    if (!pop) return;
    const sel = state.selectedEntry;
    const cur = getActiveOmniTarget();
    const items = [
      {
        mode: 'steward',
        title: 'Floor · Steward',
        meta: 'Global dispatch',
        active: cur.target_type === 'steward'
      }
    ];
    if (sel) {
      items.push({
        mode: 'repo',
        title: sel.name,
        meta: sel.isLeadEstate ? 'Lead Estate' : 'Selected Repo',
        active: cur.target_type === 'repo'
      });
    }
    if (state.focusedSessionId) {
      items.push({
        mode: 'session',
        title: `${(state.focusedHarness || 'sprig').toUpperCase()} ${state.focusedSessionId.slice(0, 10)}`,
        meta: 'Active Session',
        active: cur.target_type === 'session'
      });
    }
    items.push({
      mode: 'goto',
      title: 'Go To Building...',
      meta: '/go <name>',
      active: false
    });

    pop.innerHTML = items.map(it => `
      <button class="omni-target-opt ${it.active ? 'active' : ''}" data-omni-mode="${escHtml(it.mode)}">
        <span>${escHtml(it.title)}</span>
        <span class="session-meta">${escHtml(it.meta)}</span>
      </button>
    `).join('');

    pop.querySelectorAll('[data-omni-mode]').forEach(btn => {
      btn.onclick = () => {
        const m = btn.dataset.omniMode;
        state.omni.targetPopoverOpen = false;
        pop.classList.remove('open');
        if (m === 'goto') {
          const inp = document.getElementById('omni-input');
          inp.value = '/go ';
          inp.focus();
          return;
        }
        state.omni.targetMode = m;
        updateOmnibarContext();
      };
    });
  }

  async function probeVoiceStatus() {
    if (state.bridge.status !== 'live') return null;
    try {
      const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/voice/status`, { cache: 'no-store' }, 2500);
      if (res.ok) {
        const data = await res.json();
        if (data && typeof data === 'object') {
          state.omni.voiceStatus = { ...state.omni.voiceStatus, ...data };
          updateOmnibarContext();
          return data;
        }
      }
    } catch (_) {}
    return null;
  }

  async function fetchChatHistory() {
    if (state.bridge.status !== 'live') return null;
    if (state.omni.activeJobs.size > 0 || pendingOmniSubmitCount > 0) return null;
    try {
      const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/chat/history?limit=30`, { cache: 'no-store' }, 4000);
      if (res.ok) {
        const data = await res.json();
        if (data && Array.isArray(data.messages)) {
          if (state.omni.activeJobs.size > 0 || pendingOmniSubmitCount > 0) return data;
          state.omni.messages = data.messages;
          const lastAsst = [...data.messages].reverse().find(m => m.role === 'assistant');
          if (lastAsst) state.omni.lastReplyText = lastAsst.text || '';
          renderOmniThread(true);
          return data;
        }
      }
    } catch (_) {}
    return null;
  }

  function isOmniThreadNearBottom(listEl) {
    if (!listEl) return true;
    return (listEl.scrollHeight - listEl.scrollTop - listEl.clientHeight) < 80;
  }

  function syncOmniRunningPill() {
    const pill = document.getElementById('omni-running-pill');
    const total = state.omni.activeJobs.size + pendingOmniSubmitCount;
    const keys = Array.from(state.omni.activeJobs.keys());
    state.omni.activeJobId = keys.length ? keys[keys.length - 1] : null;
    if (!pill) return;
    if (total > 0) {
      pill.textContent = `${total} running`;
      pill.classList.add('active');
    } else {
      pill.textContent = '';
      pill.classList.remove('active');
    }
  }

  function formatJobStatusText(m) {
    const secs = Math.max(0, Math.floor((Date.now() - (m.startedAtMs || Date.now())) / 1000));
    const base = m.statusLine || `Working via ${m.harnessLabel || 'sprig'} (${m.wardenTag || 'warden:off'})`;
    return `${base} · ${secs}s elapsed`;
  }

  function buildOmniMessageHtml(m) {
    const msgId = String(m.id || `msg-${Math.random().toString(16).slice(2, 8)}`);
    if (m.streaming || m.pendingJobId) {
      const who = m.repo_name ? `Canopy · ${m.repo_name}` : 'Canopy / Steward';
      const jobAttr = m.pendingJobId ? String(m.pendingJobId) : '';
      const elapsedKey = jobAttr || msgId;
      const bodyHtml = (m.text ? renderSafeMarkdown(m.text) : '') + '<span class="omni-stream-cursor" aria-hidden="true">|</span>';
      const cancelBtn = jobAttr
        ? `<button type="button" class="omni-cancel-job-btn" data-cancel-job="${escHtml(jobAttr)}">Cancel</button>`
        : '';
      return `
        <div class="omni-msg assistant pending-job streaming-job" data-msg-id="${escHtml(msgId)}" data-job-id="${escHtml(jobAttr)}">
          <div class="omni-msg-meta"><span>${escHtml(who)}</span><span data-msg-tag="${escHtml(msgId)}">${m.text ? 'streaming' : 'running'}</span></div>
          <div class="omni-job-row">
            <span class="omni-job-status">
              <span class="omni-job-dot" aria-hidden="true"></span>
              <span class="omni-job-elapsed" data-job-elapsed="${escHtml(elapsedKey)}">${escHtml(formatJobStatusText(m))}</span>
            </span>
            ${cancelBtn}
          </div>
          <div class="omni-msg-body md-prose" data-msg-body="${escHtml(msgId)}">${bodyHtml}</div>
        </div>
      `;
    }
    const isUser = m.role === 'user';
    const who = isUser ? 'You' : (m.repo_name ? `Canopy · ${m.repo_name}` : 'Canopy / Steward');
    const tag = isUser
      ? (m.spoken ? 'VOICE' : 'TYPED')
      : (m.mode || 'reply');
    const bodyHtml = isUser
      ? escHtml(m.text || '')
      : renderSafeMarkdown(m.text || '');
    const isReadingThis = !isUser && state.omni.speaking && state.omni.ttsActiveMsgId === msgId;
    const readBtnHtml = (!isUser && (m.text || '').trim())
      ? `<button type="button" class="omni-msg-read-btn${isReadingThis ? ' active' : ''}" data-read-msg="${escHtml(msgId)}" title="Read aloud from this reply">${isReadingThis ? 'Stop' : 'Read'}</button>`
      : '';
    return `
      <div class="omni-msg ${isUser ? 'user' : 'assistant'}${isReadingThis ? ' tts-reading' : ''}" data-msg-id="${escHtml(msgId)}">
        <div class="omni-msg-meta">
          <span>${escHtml(who)}</span>
          <span class="omni-msg-meta-right"><span>${escHtml(tag)}</span>${readBtnHtml}</span>
        </div>
        <div class="omni-msg-body${isUser ? '' : ' md-prose'}" data-msg-body="${escHtml(msgId)}">${bodyHtml}</div>
      </div>
    `;
  }

  function updateOmniCardInPlace(msgId, forceScroll = false) {
    const m = state.omni.messages.find(x => x.id === msgId);
    const listEl = document.getElementById('omni-thread-list');
    const countEl = document.getElementById('omni-thread-count');
    if (countEl) countEl.textContent = String(state.omni.messages.length);
    if (!m || !listEl) return;

    const stick = forceScroll || isOmniThreadNearBottom(listEl);
    const cardEl = listEl.querySelector(`[data-msg-id="${CSS.escape(msgId)}"]`);
    if (!cardEl) {
      renderOmniThread(stick);
      return;
    }

    if (m.streaming || m.pendingJobId) {
      if (m.pendingJobId && cardEl.getAttribute('data-job-id') !== m.pendingJobId) {
        cardEl.outerHTML = buildOmniMessageHtml(m);
      } else {
        const bodyEl = cardEl.querySelector(`[data-msg-body="${CSS.escape(msgId)}"]`);
        if (bodyEl) {
          bodyEl.innerHTML = (m.text ? renderSafeMarkdown(m.text) : '') + '<span class="omni-stream-cursor" aria-hidden="true">|</span>';
        }
        const tagEl = cardEl.querySelector(`[data-msg-tag="${CSS.escape(msgId)}"]`);
        if (tagEl) tagEl.textContent = m.text ? 'streaming' : 'running';
        const elapsedKey = m.pendingJobId || msgId;
        const elEl = cardEl.querySelector(`[data-job-elapsed="${CSS.escape(elapsedKey)}"]`);
        if (elEl) elEl.textContent = formatJobStatusText(m);
      }
    } else {
      cardEl.outerHTML = buildOmniMessageHtml(m);
    }

    if (stick) {
      listEl.scrollTop = listEl.scrollHeight;
    }
  }

  function setOmniThreadOpen(open) {
    state.omni.threadOpen = !!open;
    const pop = document.getElementById('omni-thread-popover');
    if (pop) pop.classList.toggle('open', state.omni.threadOpen);
    const btn = document.getElementById('omni-thread-btn');
    if (btn) btn.classList.toggle('active', state.omni.threadOpen);
    if (state.omni.threadOpen) {
      renderOmniThread(true);
    }
  }

  function renderOmniThread(forceScrollBottom = false) {
    const listEl = document.getElementById('omni-thread-list');
    const countEl = document.getElementById('omni-thread-count');
    if (countEl) countEl.textContent = String(state.omni.messages.length);
    syncOmniRunningPill();
    if (!listEl) return;

    const stick = forceScrollBottom || isOmniThreadNearBottom(listEl);

    if (!state.omni.messages.length) {
      const isLive = state.bridge.status === 'live';
      listEl.innerHTML = `
        <div class="omni-msg assistant">
          <div class="omni-msg-meta"><span>Canopy · Ready</span><span>${isLive ? 'Live Daemon' : 'Static Preview'}</span></div>
          <div class="omni-msg-body md-prose">${isLive
            ? 'Type naturally or hold Space to talk to Steward or your selected estate. Local commands: <code>/go &lt;name&gt;</code>, <code>/skin kyoto</code>, <code>/lens kanban</code>, <code>/alt</code>.'
            : 'Static Preview · Local Daemon Offline. Local commands (<code>/go</code>, <code>/skin kyoto</code>, <code>/lens colony</code>, <code>/lens kanban</code>, <code>/alt</code>) and browser voice transcription work right here. Start <code>canopy_daemon.py</code> for live Steward and agent turns.'
          }</div>
        </div>
      `;
      return;
    }

    listEl.innerHTML = state.omni.messages.slice(-40).map(buildOmniMessageHtml).join('');
    if (stick) {
      listEl.scrollTop = listEl.scrollHeight;
    }
    if (state.appMode === 'console' && typeof renderConsoleLog === 'function') {
      renderConsoleLog(forceScrollBottom);
    }
  }

  const TTS_VOICE_STORAGE_KEY = 'canopy_tts_voice';
  const TTS_SPEED_STORAGE_KEY = 'canopy_tts_speed';

  function loadTtsPreferences() {
    try {
      const savedVoice = localStorage.getItem(TTS_VOICE_STORAGE_KEY);
      if (savedVoice && ['af_heart', 'am_michael', 'bf_emma', 'bm_george'].includes(savedVoice)) {
        state.omni.ttsVoice = savedVoice;
      }
      const savedSpeed = parseFloat(localStorage.getItem(TTS_SPEED_STORAGE_KEY) || '');
      if (Number.isFinite(savedSpeed) && savedSpeed >= 0.8 && savedSpeed <= 1.6) {
        state.omni.ttsSpeed = savedSpeed;
      }
    } catch (_) {}
    syncTtsControlsUi();
  }

  function syncTtsControlsUi() {
    const sel = document.getElementById('omni-tts-voice-select');
    if (sel && sel.value !== state.omni.ttsVoice) {
      sel.value = state.omni.ttsVoice;
    }
    document.querySelectorAll('#omni-tts-speed-group .omni-tts-speed-btn').forEach(btn => {
      const spd = parseFloat(btn.dataset.ttsSpeed || '1.0');
      btn.classList.toggle('active', Math.abs(spd - state.omni.ttsSpeed) < 0.03);
    });
  }

  function setTtsVoice(voiceId) {
    const allowed = ['af_heart', 'am_michael', 'bf_emma', 'bm_george'];
    const clean = allowed.includes(String(voiceId || '')) ? String(voiceId) : 'af_heart';
    state.omni.ttsVoice = clean;
    try { localStorage.setItem(TTS_VOICE_STORAGE_KEY, clean); } catch (_) {}
    syncTtsControlsUi();
  }

  function setTtsSpeed(speedVal) {
    const num = parseFloat(speedVal);
    const clean = Number.isFinite(num) ? Math.max(0.8, Math.min(1.6, num)) : 1.0;
    state.omni.ttsSpeed = clean;
    try { localStorage.setItem(TTS_SPEED_STORAGE_KEY, String(clean)); } catch (_) {}
    syncTtsControlsUi();
  }

  function stripMarkdownForSpeech(text) {
    if (!text) return '';
    let s = String(text).replace(/\r\n/g, '\n').replace(/\r/g, '\n');

    // 1. Fenced code blocks -> concise spoken placeholder
    s = s.replace(/```[^\n]*\n[\s\S]*?```|```[\s\S]*?$|~~~[^\n]*\n[\s\S]*?~~~/gm, ' Code snippet shown on screen. ');

    // 2. Strip HTML tags cleanly
    s = s.replace(/<script[\s\S]*?<\/script>/gi, ' ');
    s = s.replace(/<style[\s\S]*?<\/style>/gi, ' ');
    s = s.replace(/<[^>]+>/g, ' ');

    // 3. Markdown images & links -> readable label only
    s = s.replace(/!\[([^\]]*)\]\([^)]*\)/g, (_, alt) => (alt && alt.trim() ? ` ${alt.trim()} ` : ' '));
    s = s.replace(/\[([^\]]+)\]\([^)]*\)/g, '$1');

    // 4. Bare URLs -> readable domain only (e.g. "example dot com")
    s = s.replace(/https?:\/\/([^\s<>)\]]+)/gi, (_, rest) => {
      let host = String(rest || '').split(/[/?#]/)[0].split(':')[0].trim().replace(/[.,;:!?]+$/, '');
      if (host.toLowerCase().startsWith('www.')) host = host.slice(4);
      if (!host) return 'link';
      return host.replace(/\./g, ' dot ').replace(/-/g, ' ');
    });

    // 5. Table separator rows & pipes
    s = s.replace(/^\s*\|?(?:\s*:?-{2,}:?\s*\|)+\s*:?-{2,}:?\s*\|?\s*$/gm, ' ');
    s = s.replace(/\s*\|\s*/g, ', ');

    // 6. Headings -> natural sentence pause, zero "pound sign"
    s = s.replace(/^\s*#{1,6}\s+(.+?)\s*#*\s*$/gm, (_, title) => {
      const t = String(title || '').trim();
      if (!t) return '';
      return /[.!?]$/.test(t) ? `${t}\n` : `${t}.\n`;
    });

    // 7. Horizontal rules, blockquotes, bullet / numbered lists
    s = s.replace(/^\s*([-*_]\s*){3,}$/gm, ' ');
    s = s.replace(/^\s*>\s?/gm, '');
    const outLines = [];
    for (const rawLn of s.split('\n')) {
      let ln = rawLn.trim();
      if (!ln) continue;
      const isBullet = /^\s*(?:[-*+\u2022]|\d+[.)])\s+/.test(ln);
      if (isBullet) {
        ln = ln.replace(/^\s*(?:[-*+\u2022]|\d+[.)])\s+/, '').trim();
        if (ln && !/[.!?,;:]$/.test(ln)) ln += '.';
      } else if (outLines.length && outLines[outLines.length - 1] && !/[.!?,;:]$/.test(outLines[outLines.length - 1])) {
        outLines[outLines.length - 1] += '.';
      }
      if (ln) outLines.push(ln);
    }
    s = outLines.join(' ');

    // 8. Inline code, bold, italic, strikethrough
    s = s.replace(/`+([^`]+)`+/g, '$1');
    s = s.replace(/\*\*\*([^*]+)\*\*\*/g, '$1');
    s = s.replace(/\*\*([^*]+)\*\*/g, '$1');
    s = s.replace(/\*([^*\n]+)\*/g, '$1');
    s = s.replace(/___([^_]+)___/g, '$1');
    s = s.replace(/__([^_]+)__/g, '$1');
    s = s.replace(/(^|[^\w])_([^_\n]+)_(?=[^\w]|$)/g, '$1$2');
    s = s.replace(/~~([^~]+)~~/g, '$1');

    // 9. Issue numbers + strip any stray markdown/JSON punctuation
    s = s.replace(/#(\d+)/g, 'number $1');
    s = s.replace(/\u2014|\u2013|--/g, ', ');
    s = s.replace(/[#*`~|{}\[\]<>\\^]/g, ' ');

    // 10. Collapse repeated punctuation & whitespace
    s = s.replace(/([.!?]){2,}/g, '$1');
    s = s.replace(/([.!?])\s*,+/g, '$1');
    s = s.replace(/,\s*,+/g, ', ');
    s = s.replace(/\s+([.,!?;:])/g, '$1');
    s = s.replace(/([.,!?;:])([^\s\d"')\]])/g, '$1 $2');
    s = s.replace(/\s+/g, ' ').trim();
    return s.replace(/^[,.;:\s]+/, '').replace(/,+$/, '.').trim();
  }

  function cleanVoiceTranscript(rawText) {
    let s = String(rawText || '').trim();
    if (!s) return '';
    // Keep explicit slash commands untouched so "/go pando" or "/skin kyoto" stays exact
    if (s.startsWith('/')) return s;

    // 1. Remove verbal hesitation fillers ("um", "uh", "er", "ah", "hmm")
    s = s.replace(/(^|[\s,.;:!?])(?:um+|uh+|er+|ah+|hmm+)(?=$|[\s,.;:!?])/gi, '$1');
    // 2. Remove pause-filler "like" & "you know" when clearly used as filler stutter
    s = s.replace(/,?\s*(?:like|you know)\s*,/gi, ' ');
    s = s.replace(/^(?:so,?\s+)?(?:um+|uh+|like),?\s+/i, '');
    s = s.replace(/\b(?:like)\s+(?:um+|uh+)\b/gi, '');
    // 3. Collapse stutter repeats ("I I think" -> "I think", "the the" -> "the")
    s = s.replace(/\b(i|we|you|the|a|an|to|and|but|so|can|please)\s+\1\b/gi, '$1');
    // 4. Normalize spaces & standalone pronoun "I"
    s = s.replace(/\s+/g, ' ').trim();
    s = s.replace(/\bi\b/g, 'I');
    s = s.replace(/\bi'm\b/gi, "I'm");
    s = s.replace(/\bi'll\b/gi, "I'll");
    s = s.replace(/\bi've\b/gi, "I've");
    s = s.replace(/\bi'd\b/gi, "I'd");
    // 5. Capitalize sentence starts
    s = s.replace(/^([a-z])/, (_, ch) => ch.toUpperCase());
    s = s.replace(/([.!?]\s+)([a-z])/g, (_, pre, ch) => pre + ch.toUpperCase());
    // 6. Smart end punctuation (? for clear questions, . for multi-word statements)
    if (s.length >= 2 && !/[.!?]$/.test(s)) {
      const isQuestion = /^(who|what|where|when|why|how|can|could|would|should|is|are|do|does|did|will|have|has)\b/i.test(s);
      if (isQuestion) {
        s += '?';
      } else if (s.split(/\s+/).length >= 3) {
        s += '.';
      }
    }
    return s;
  }

  function clearTtsSentenceHighlight() {
    const listEl = document.getElementById('omni-thread-list');
    if (listEl) {
      listEl.querySelectorAll('.omni-msg.tts-reading').forEach(el => el.classList.remove('tts-reading'));
      listEl.querySelectorAll('.omni-tts-caption').forEach(el => el.remove());
      listEl.querySelectorAll('mark.tts-active-sent').forEach(mk => {
        const parent = mk.parentNode;
        if (parent) {
          parent.replaceChild(document.createTextNode(mk.textContent || ''), mk);
          parent.normalize();
        }
      });
      listEl.querySelectorAll('.omni-msg-read-btn.active').forEach(btn => {
        btn.classList.remove('active');
        btn.textContent = 'Read';
      });
    }
    state.omni.ttsActiveMsgId = null;
    state.omni.ttsActiveSentenceIdx = -1;
    state.omni.ttsTotalSentences = 0;
    state.omni.ttsActiveSentenceText = '';
  }

  function highlightActiveSpokenSentence(msgId, sentenceText, idx, total) {
    const listEl = document.getElementById('omni-thread-list');
    if (!listEl) return;

    // Clear previous highlight marks without touching unrelated DOM
    listEl.querySelectorAll('mark.tts-active-sent').forEach(mk => {
      const parent = mk.parentNode;
      if (parent) {
        parent.replaceChild(document.createTextNode(mk.textContent || ''), mk);
        parent.normalize();
      }
    });
    listEl.querySelectorAll('.omni-msg.tts-reading').forEach(el => {
      if (el.getAttribute('data-msg-id') !== msgId) el.classList.remove('tts-reading');
    });
    listEl.querySelectorAll('.omni-tts-caption').forEach(el => el.remove());
    listEl.querySelectorAll('.omni-msg-read-btn').forEach(btn => {
      const isMatch = msgId && btn.dataset.readMsg === msgId;
      btn.classList.toggle('active', !!isMatch);
      btn.textContent = isMatch ? 'Stop' : 'Read';
    });

    state.omni.ttsActiveMsgId = msgId || null;
    state.omni.ttsActiveSentenceIdx = idx;
    state.omni.ttsTotalSentences = total;
    state.omni.ttsActiveSentenceText = sentenceText;

    if (!msgId) return;
    const cardEl = listEl.querySelector(`[data-msg-id="${CSS.escape(msgId)}"]`);
    if (!cardEl) return;
    cardEl.classList.add('tts-reading');

    const bodyEl = cardEl.querySelector(`[data-msg-body="${CSS.escape(msgId)}"]`);
    if (!bodyEl) return;

    // Speechify live active-sentence caption banner inside the active card
    const cap = document.createElement('div');
    cap.className = 'omni-tts-caption';
    const stepSpan = document.createElement('span');
    stepSpan.className = 'omni-tts-caption-step';
    stepSpan.textContent = `${idx + 1}/${total}`;
    const txtSpan = document.createElement('span');
    txtSpan.textContent = sentenceText;
    cap.appendChild(stepSpan);
    cap.appendChild(txtSpan);
    cardEl.insertBefore(cap, bodyEl);

    // Inline DOM text-node highlight inside the rendered Markdown body
    const probe = sentenceText.replace(/[.!?]+$/, '').trim().toLowerCase();
    const shortProbe = probe.slice(0, Math.min(probe.length, 32));
    if (shortProbe.length >= 4) {
      const walker = document.createTreeWalker(bodyEl, NodeFilter.SHOW_TEXT, null);
      let node;
      while ((node = walker.nextNode())) {
        if (node.parentElement && node.parentElement.closest('pre, code, button')) continue;
        const val = node.nodeValue || '';
        const low = val.toLowerCase();
        let pos = low.indexOf(probe);
        let matchLen = probe.length;
        if (pos < 0) {
          pos = low.indexOf(shortProbe);
          matchLen = shortProbe.length;
        }
        if (pos >= 0) {
          const range = document.createRange();
          range.setStart(node, pos);
          range.setEnd(node, Math.min(val.length, pos + matchLen));
          const mark = document.createElement('mark');
          mark.className = 'tts-active-sent';
          try {
            range.surroundContents(mark);
            mark.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
          } catch (_) {}
          break;
        }
      }
    }
  }

  function stopSpeechOutput(rearmMic = false) {
    activeTtsQueueId++;
    try {
      if ('speechSynthesis' in window) window.speechSynthesis.cancel();
    } catch (_) {}
    if (activeTtsAudio) {
      try { activeTtsAudio.pause(); activeTtsAudio.currentTime = 0; } catch (_) {}
      activeTtsAudio = null;
    }
    state.omni.speaking = false;
    clearTtsSentenceHighlight();
    const bar = document.getElementById('omni-bar');
    if (bar) bar.classList.remove('speaking');
    if (state.omni.micState === 'idle') stopAudioLevelMeter();
    if (rearmMic) {
      startMic('locked');
    }
  }

  function splitIntoSentences(text) {
    const cleaned = String(text || '').replace(/\s+/g, ' ').trim();
    if (!cleaned) return [];
    const parts = cleaned.match(/[^.!?]+[.!?]*/g) || [cleaned];
    return parts.map(s => s.trim()).filter(Boolean);
  }

  function resolveLatestAssistantMsgId() {
    for (let i = state.omni.messages.length - 1; i >= 0; i--) {
      const m = state.omni.messages[i];
      if (m && m.role === 'assistant' && !m.streaming && m.id) return m.id;
    }
    return null;
  }

  function speakMessageById(msgId) {
    if (state.omni.speaking && state.omni.ttsActiveMsgId === msgId) {
      stopSpeechOutput(false);
      return;
    }
    const m = state.omni.messages.find(x => x && x.id === msgId);
    if (!m || !m.text) return;
    setOmniThreadOpen(true);
    speakReplySentenceBySentence(m.text, false, { msgId });
  }

  async function speakReplySentenceBySentence(text, autoRearmAfter = false, opts = {}) {
    const scrubbed = stripMarkdownForSpeech(text);
    const sentences = splitIntoSentences(scrubbed);
    if (!sentences.length) return;
    stopSpeechOutput(false);
    const myQueueId = ++activeTtsQueueId;
    const targetMsgId = opts.msgId || state.omni.lastReplyMsgId || resolveLatestAssistantMsgId();
    state.omni.speaking = true;
    const bar = document.getElementById('omni-bar');
    if (bar) bar.classList.add('speaking');
    startAudioLevelMeter(null);

    const vs = state.omni.voiceStatus || {};
    const voiceId = state.omni.ttsVoice || 'af_heart';
    const speedVal = state.omni.ttsSpeed || 1.0;
    const useBuiltinKokoro = state.bridge.status === 'live' && vs.tts_local && (vs.tts_endpoint === '/api/voice/tts' || vs.tts_engine === 'kokoro-82m-builtin');
    const useExternalKokoro = !useBuiltinKokoro && state.bridge.status === 'live' && vs.tts_local && vs.tts_url && String(vs.tts_url).startsWith('http');

    const finishSpeaking = () => {
      if (myQueueId !== activeTtsQueueId) return;
      state.omni.speaking = false;
      clearTtsSentenceHighlight();
      if (bar) bar.classList.remove('speaking');
      if (state.omni.micState === 'idle') stopAudioLevelMeter();
      if (autoRearmAfter && state.omni.loopMode) {
        playWalkieChime('rearm');
        setTimeout(() => {
          if (state.omni.loopMode && !state.omni.speaking && state.omni.micState === 'idle') {
            startMic('locked');
          }
        }, 260);
      }
    };

    const fetchSentenceAudio = async (sent) => {
      if (useBuiltinKokoro) {
        const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/voice/tts`, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ text: sent, voice: voiceId, speed: speedVal })
        }, 30000);
        if (!res.ok) throw new Error('Local Kokoro HTTP ' + res.status);
        return await res.blob();
      }
      const res = await fetchWithTimeout(`${vs.tts_url}/v1/audio/speech`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          model: (vs.tts_models && vs.tts_models[0]) || 'kokoro',
          voice: voiceId,
          speed: speedVal,
          input: sent
        })
      }, 15000);
      if (!res.ok) throw new Error('Kokoro HTTP ' + res.status);
      return await res.blob();
    };

    if (useBuiltinKokoro || useExternalKokoro) {
      try {
        // Gapless Speechify-grade pipeline: prefetch sentence N+1 while sentence N plays!
        let nextBlobPromise = fetchSentenceAudio(sentences[0]);
        for (let i = 0; i < sentences.length; i++) {
          if (myQueueId !== activeTtsQueueId) return;
          const curPromise = nextBlobPromise;
          nextBlobPromise = (i + 1 < sentences.length) ? fetchSentenceAudio(sentences[i + 1]) : null;
          if (nextBlobPromise) nextBlobPromise.catch(() => {});

          const blob = await curPromise;
          if (myQueueId !== activeTtsQueueId) return;
          highlightActiveSpokenSentence(targetMsgId, sentences[i], i, sentences.length);

          const url = URL.createObjectURL(blob);
          await new Promise(resolve => {
            const audio = new Audio(url);
            activeTtsAudio = audio;
            audio.onended = () => { URL.revokeObjectURL(url); resolve(); };
            audio.onerror = () => { URL.revokeObjectURL(url); resolve(); };
            audio.play().catch(() => { URL.revokeObjectURL(url); resolve(); });
          });
        }
        finishSpeaking();
        return;
      } catch (_) {
        // Fall back seamlessly to browser speechSynthesis with scrubbed text
      }
    }

    if (!('speechSynthesis' in window)) {
      finishSpeaking();
      return;
    }

    let idx = 0;
    const speakNext = () => {
      if (myQueueId !== activeTtsQueueId) return;
      if (idx >= sentences.length) {
        finishSpeaking();
        return;
      }
      const curIdx = idx++;
      const curSent = sentences[curIdx];
      highlightActiveSpokenSentence(targetMsgId, curSent, curIdx, sentences.length);
      const utt = new SpeechSynthesisUtterance(curSent);
      utt.rate = speedVal;
      utt.onend = speakNext;
      utt.onerror = speakNext;
      try {
        window.speechSynthesis.speak(utt);
      } catch (_) {
        finishSpeaking();
      }
    };
    speakNext();
  }

  function updateMicUi() {
    const bar = document.getElementById('omni-bar');
    const btn = document.getElementById('omni-mic-btn');
    const lbl = document.getElementById('omni-mic-label');
    const mode = state.omni.micState;
    const isLive = mode !== 'idle';
    if (bar) bar.classList.toggle('listening', isLive);
    if (btn) {
      btn.classList.toggle('mic-live', mode === 'ptt');
      btn.classList.toggle('mic-hold', mode === 'ptt');
      btn.classList.toggle('mic-locked', mode === 'locked');
      btn.setAttribute('aria-pressed', isLive ? 'true' : 'false');
      btn.dataset.micState = mode;
    }
    if (lbl) {
      lbl.textContent = mode === 'locked'
        ? 'Lock'
        : (mode === 'ptt' ? 'Hold' : 'Mic');
    }
    updateMicGestureHud(mode, 0);
  }

  function promoteMicToLocked() {
    if (state.omni.micState === 'locked') return;
    if (state.omni.micState === 'idle') {
      startMic('locked');
      return;
    }
    state.omni.micState = 'locked';
    if (activeSpeechRec) {
      try { activeSpeechRec.continuous = true; } catch (_) {}
    }
    try { if (navigator.vibrate) navigator.vibrate(25); } catch (_) {}
    const inp = document.getElementById('omni-input');
    if (inp) inp.placeholder = 'Locked · Tap Stop or say "over" to send...';
    updateMicUi();
  }

  function stripWakeSendWord(text) {
    const raw = String(text || '').trim();
    const m = raw.match(/^(.*?)[\s,.;:-]*(over|send it)[.!?]*$/i);
    if (!m) return null;
    return m[1].trim();
  }

  async function startMic(mode = 'locked') {
    if (state.omni.speaking) stopSpeechOutput(false);
    const useNativeMic = hasNativeAndroidMic();
    if (!window.isSecureContext && !useNativeMic) {
      state.omni.micState = 'idle';
      updateMicUi();
      showInsecureMicNotice();
      return;
    }
    if (state.omni.micState !== 'idle') return;
    state.omni.micState = mode;
    state.omni.interimTranscript = '';
    updateMicUi();

    const inp = document.getElementById('omni-input');
    if (inp) {
      inp.placeholder = mode === 'ptt'
        ? 'Listening (release to send, slide up to lock)...'
        : 'Locked · Tap Stop or say "over" to send...';
    }

    if (useNativeMic) {
      try {
        if (typeof window.CanopyNativeMic.hasPermission === 'function' && !window.CanopyNativeMic.hasPermission()) {
          nativeMicPendingMode = mode;
          state.omni.micState = 'idle';
          updateMicUi();
          updateOmnibarContext();
          window.CanopyNativeMic.requestPermission();
          return;
        }
        const started = window.CanopyNativeMic.startRecording();
        if (!started) {
          const missingPerm = typeof window.CanopyNativeMic.hasPermission === 'function' && !window.CanopyNativeMic.hasPermission();
          nativeMicPendingMode = missingPerm ? mode : null;
          state.omni.micState = 'idle';
          updateMicUi();
          updateOmnibarContext();
          if (!missingPerm) showToast('Could not start Android microphone');
          return;
        }
        nativeMicActive = true;
        startAudioLevelMeter(null);
        return;
      } catch (_) {
        nativeMicActive = false;
        state.omni.micState = 'idle';
        stopAudioLevelMeter();
        updateMicUi();
        updateOmnibarContext();
        showToast('Android microphone unavailable');
        return;
      }
    }

    const vs = state.omni.voiceStatus || {};
    const canLocalAudio = state.bridge.status === 'live' && vs.stt_local && navigator.mediaDevices && navigator.mediaDevices.getUserMedia && typeof MediaRecorder !== 'undefined';

    if (canLocalAudio) {
      try {
        const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
        if (state.omni.micState === 'idle') {
          stream.getTracks().forEach(t => t.stop());
          return;
        }
        startAudioLevelMeter(stream);
        activeAudioChunks = [];
        const mr = new MediaRecorder(stream);
        activeMediaRec = { mr, stream, aborted: false };
        mr.ondataavailable = (ev) => {
          if (ev.data && ev.data.size > 0) activeAudioChunks.push(ev.data);
        };
        mr.onstop = async () => {
          const wasAborted = activeMediaRec && activeMediaRec.aborted;
          stream.getTracks().forEach(t => t.stop());
          stopAudioLevelMeter();
          const blob = new Blob(activeAudioChunks, { type: mr.mimeType || 'audio/webm' });
          activeAudioChunks = [];
          activeMediaRec = null;
          if (!wasAborted && blob.size > 0) {
            try {
              const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/voice/transcribe`, {
                method: 'POST',
                headers: { 'Content-Type': blob.type || 'audio/webm' },
                body: blob
              }, 15000);
              const data = await res.json();
              if (res.ok && data && data.ok && data.text) {
                const polished = cleanVoiceTranscript(data.text);
                if (inp) inp.value = polished;
                if (polished) await submitOmnibarInput(true);
                return;
              }
            } catch (_) {}
          }
          updateOmnibarContext();
        };
        mr.start(vs.partial_streaming ? 900 : undefined);
        return;
      } catch (_) {
        // Gracefully fall back to browser Web SpeechRecognition
      }
    }

    const SR = window.SpeechRecognition || window.webkitSpeechRecognition;
    if (!SR) {
      state.omni.micState = 'idle';
      updateMicUi();
      updateOmnibarContext();
      showToast('Browser SpeechRecognition unavailable here: type in Omnibar or run daisugi voice serve');
      return;
    }

    try {
      const rec = new SR();
      rec.continuous = (mode === 'locked');
      rec.interimResults = true;
      rec.lang = 'en-US';
      let finalAccum = '';

      rec.onresult = (ev) => {
        let interim = '';
        for (let i = ev.resultIndex; i < ev.results.length; i++) {
          const piece = ev.results[i][0] ? ev.results[i][0].transcript : '';
          if (ev.results[i].isFinal) finalAccum += piece + ' ';
          else interim += piece;
        }
        const combined = (finalAccum + interim).trim();
        state.omni.interimTranscript = combined;
        if (inp) inp.value = combined;

        if (state.omni.micState === 'locked') {
          const stripped = stripWakeSendWord(combined);
          if (stripped !== null) {
            const polished = cleanVoiceTranscript(stripped);
            if (inp) inp.value = polished;
            stopMic(false);
            if (polished) submitOmnibarInput(true);
          }
        }
      };

      rec.onerror = (ev) => {
        const errKind = ev && ev.error ? String(ev.error) : '';
        if (errKind === 'no-speech' && state.omni.micState === 'locked') {
          return;
        }
        if (state.omni.micState !== 'idle') {
          state.omni.micState = 'idle';
          activeSpeechRec = null;
          stopAudioLevelMeter();
          updateMicUi();
          updateOmnibarContext();
          if (errKind === 'not-allowed' || errKind === 'service-not-allowed') {
            showToast('Microphone permission denied by browser');
          }
        }
      };

      rec.onend = () => {
        const prevMode = state.omni.micState;
        const rawTranscript = (inp ? inp.value : state.omni.interimTranscript).trim();
        const transcript = cleanVoiceTranscript(rawTranscript);
        activeSpeechRec = null;
        if (prevMode === 'ptt') {
          state.omni.micState = 'idle';
          stopAudioLevelMeter();
          updateMicUi();
          updateOmnibarContext();
          if (transcript) {
            if (inp) inp.value = transcript;
            submitOmnibarInput(true);
          }
        } else if (prevMode === 'locked') {
          state.omni.micState = 'idle';
          stopAudioLevelMeter();
          updateMicUi();
          updateOmnibarContext();
        }
      };

      activeSpeechRec = rec;
      startAudioLevelMeter(null);
      rec.start();
    } catch (_) {
      state.omni.micState = 'idle';
      stopAudioLevelMeter();
      updateMicUi();
      updateOmnibarContext();
      showToast('Microphone permission denied or unavailable');
    }
  }

  function stopMic(sendIfTranscript = false) {
    const prevMode = state.omni.micState;
    state.omni.micState = 'idle';
    if (!state.omni.speaking) stopAudioLevelMeter();
    updateMicUi();
    updateOmnibarContext();

    if (nativeMicActive && hasNativeAndroidMic()) {
      nativeMicActive = false;
      try {
        if (sendIfTranscript) {
          const inp = document.getElementById('omni-input');
          if (inp && !inp.value.trim()) inp.placeholder = 'Transcribing voice...';
          window.CanopyNativeMic.stopRecording();
        } else if (typeof window.CanopyNativeMic.cancelRecording === 'function') {
          window.CanopyNativeMic.cancelRecording();
        } else {
          window.CanopyNativeMic.stopRecording();
        }
      } catch (_) {}
      return;
    }

    if (activeMediaRec) {
      if (!sendIfTranscript) activeMediaRec.aborted = true;
      try { activeMediaRec.mr.stop(); } catch (_) {}
      return;
    }

    if (activeSpeechRec) {
      const rec = activeSpeechRec;
      activeSpeechRec = null;
      try {
        if (sendIfTranscript) rec.stop();
        else if (typeof rec.abort === 'function') rec.abort();
        else rec.stop();
      } catch (_) {}
    }

    if (sendIfTranscript || prevMode === 'ptt') {
      const inp = document.getElementById('omni-input');
      const val = (inp ? inp.value : '').trim();
      if (val && sendIfTranscript) submitOmnibarInput(true);
    }
  }

  function appendLocalOmniMessage(role, text, meta = {}) {
    state.omni.messages.push({
      id: `local-${Date.now()}-${Math.random().toString(16).slice(2, 6)}`,
      role,
      text,
      spoken: !!meta.spoken,
      mode: meta.mode || (role === 'user' ? 'user' : 'local'),
      repo_name: meta.repo_name || ''
    });
    if (role === 'assistant') state.omni.lastReplyText = text;
    renderOmniThread();
  }

  async function runOmniSlashCommand(rawText, spoken) {
    const parts = rawText.trim().split(/\s+/);
    const cmd = parts[0].toLowerCase();
    const arg = parts.slice(1).join(' ').trim();

    if (cmd === '/go' || cmd === '/jump') {
      if (!arg) {
        showToast('Usage: /go <project, lead, or quarter>');
        return true;
      }
      const qMatch = state.quarters.find(q => q.id.toLowerCase() === arg.toLowerCase() || q.name.toLowerCase().includes(arg.toLowerCase()));
      const hit = findEntryByQuery(arg) || state.entries.find(e => e.name.toLowerCase().includes(arg.toLowerCase())) || state.allEntries.find(e => e.name.toLowerCase().includes(arg.toLowerCase()));
      if (hit) {
        setActiveLens('city');
        openBuildingInspector(hit, true, 'overview');
        appendLocalOmniMessage('assistant', `Glided to ${hit.name} (gx ${hit.gx}, gy ${hit.gy}).`, { mode: 'command' });
        showToast(`Glided to ${hit.name}`);
      } else if (qMatch) {
        setActiveLens('city');
        fitCameraTo(qMatch.id, false);
        appendLocalOmniMessage('assistant', `Focused quarter ${qMatch.name}.`, { mode: 'command' });
      } else {
        appendLocalOmniMessage('assistant', `No building or quarter matched "${arg}".`, { mode: 'command' });
      }
      return true;
    }

    if (cmd === '/skin') {
      const target = arg || (state.activeSkinId === 'kyoto-garden' ? 'mediterranean-martian' : 'kyoto-garden');
      const ok = await switchSkin(target, false);
      appendLocalOmniMessage('assistant', ok ? `Swapped visual skin live to ${state.activeSkin ? state.activeSkin.name : target}.` : `Unknown skin "${target}". Installed: villa, kyoto.`, { mode: 'command' });
      return true;
    }

    if (cmd === '/lens') {
      const target = arg || 'colony';
      setActiveLens(target);
      appendLocalOmniMessage('assistant', `Switched active lens to ${target}.`, { mode: 'command' });
      return true;
    }

    if (cmd === '/memory') {
      if (!state.pando.installed) {
        appendLocalOmniMessage('assistant', 'Pando memory store is not installed on this workspace.', { mode: 'command' });
        return true;
      }
      openMemoryLensForBranch(arg || resolveBranchForEntry(state.selectedEntry));
      appendLocalOmniMessage('assistant', `Opened Pando Memory Tree on branch ${state.pando.activeBranch}.`, { mode: 'command' });
      return true;
    }

    if (cmd === '/time') {
      const t = ['day', 'golden', 'night'].includes(arg.toLowerCase()) ? arg.toLowerCase() : 'golden';
      setTimeMode(t);
      appendLocalOmniMessage('assistant', `Lighting set to ${t}.`, { mode: 'command' });
      return true;
    }

    if (cmd === '/alt') {
      toggleAltMode();
      appendLocalOmniMessage('assistant', `Factorio Alt-Mode telemetry ${state.altMode ? 'enabled' : 'disabled'}.`, { mode: 'command' });
      return true;
    }

    if (cmd === '/clear') {
      for (const jid of Array.from(state.omni.activeJobs.keys())) {
        teardownActiveJobEntry(jid);
      }
      state.omni.messages = [];
      if (state.bridge.status === 'live') {
        fetchWithTimeout(`${state.bridge.baseUrl}/api/chat/clear`, { method: 'POST' }, 3000).catch(() => {});
      }
      renderOmniThread(true);
      showToast('Conversation thread cleared');
      return true;
    }

    if (cmd === '/help') {
      setOmniThreadOpen(true);
      appendLocalOmniMessage('assistant', 'Commands: /go <name>, /skin <villa|kyoto>, /lens <city|colony|kanban|memory|terminal|xr>, /memory [branch], /time <day|golden|night>, /alt, /clear. Hotkeys: / focus omnibar, 1-5 snap quarters, Alt telemetry, T terminal, Hold Space PTT.', { mode: 'help' });
      return true;
    }

    return false;
  }

  function teardownActiveJobEntry(jobId) {
    const entry = state.omni.activeJobs.get(jobId);
    if (!entry) return null;
    entry.finished = true;
    if (entry.es) {
      try { entry.es.close(); } catch (_) {}
      entry.es = null;
    }
    if (entry.timer) {
      clearInterval(entry.timer);
      entry.timer = null;
    }
    if (entry.pollTimer) {
      clearTimeout(entry.pollTimer);
      entry.pollTimer = null;
    }
    state.omni.activeJobs.delete(jobId);
    syncOmniRunningPill();
    return entry;
  }

  function finalizeOmniMessage(msgId, nextMsg) {
    const idx = state.omni.messages.findIndex(m => m.id === msgId);
    const finalObj = {
      id: msgId,
      role: 'assistant',
      streaming: false,
      pendingJobId: null,
      ...nextMsg
    };
    if (idx >= 0) {
      state.omni.messages[idx] = finalObj;
    } else {
      state.omni.messages.push(finalObj);
    }
    if (nextMsg.text) state.omni.lastReplyText = nextMsg.text;
    updateOmniCardInPlace(msgId, false);
  }

  async function cancelActiveChatJob(jobId) {
    if (!jobId) return;
    const entry = teardownActiveJobEntry(jobId);
    const targetMsg = entry
      ? state.omni.messages.find(m => m.id === entry.msgId)
      : state.omni.messages.find(m => m.pendingJobId === jobId);
    const targetMsgId = targetMsg ? targetMsg.id : `job-res-${jobId}`;
    const repoName = targetMsg ? (targetMsg.repo_name || '') : '';

    let elapsedNote = '';
    try {
      const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/chat/job/${encodeURIComponent(jobId)}/cancel`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: '{}'
      }, 6000);
      const data = await res.json().catch(() => ({}));
      if (typeof data.elapsed_s === 'number') elapsedNote = ` after ${Math.round(data.elapsed_s)}s`;
    } catch (_) {}

    finalizeOmniMessage(targetMsgId, {
      text: `Turn cancelled${elapsedNote}.`,
      mode: 'cancelled',
      repo_name: repoName
    });
    showToast('Chat turn cancelled');
  }

  function attachStreamingJob(jobId, msgId, opts) {
    const {
      startedAt,
      harnessLabel,
      wardenTag,
      repoName,
      spoken,
      finishFinalPayload
    } = opts;

    const entry = {
      jobId,
      msgId,
      es: null,
      timer: null,
      pollTimer: null,
      startedAt,
      finished: false,
      harnessLabel,
      wardenTag,
      repoName,
      spoken
    };
    state.omni.activeJobs.set(jobId, entry);
    syncOmniRunningPill();

    const getMsg = () => state.omni.messages.find(m => m.id === msgId);

    const completeFromSnapshot = (snap) => {
      if (entry.finished) return;
      teardownActiveJobEntry(jobId);
      const m = getMsg();
      const status = (snap && snap.status) || 'done';
      const fallbackText = (m && m.text) || (status === 'cancelled' ? 'Turn cancelled by operator.' : 'Job completed.');
      const finalPayload = (snap && snap.result && typeof snap.result === 'object') ? snap.result : {
        ok: status === 'done',
        mode: status,
        harness: (snap && snap.harness) || harnessLabel,
        reply_text: fallbackText,
        speak: false
      };
      finishFinalPayload(
        finalPayload,
        status === 'done',
        (snap && snap.http_status) || (status === 'done' ? 200 : 502),
        (snap && snap.harness) || harnessLabel,
        wardenTag,
        msgId
      );
    };

    entry.timer = setInterval(() => {
      if (entry.finished || !state.omni.activeJobs.has(jobId)) {
        if (entry.timer) { clearInterval(entry.timer); entry.timer = null; }
        return;
      }
      const m = getMsg();
      if (!m) return;
      const el = document.querySelector(`[data-job-elapsed="${CSS.escape(jobId)}"]`);
      if (el) el.textContent = formatJobStatusText(m);
    }, 1000);

    let consecutivePollErrs = 0;
    const startPollingFallback = () => {
      if (entry.finished || entry.pollTimer) return;
      const pollOnce = async () => {
        entry.pollTimer = null;
        if (entry.finished || !state.omni.activeJobs.has(jobId)) return;
        try {
          const pRes = await fetchWithTimeout(
            `${state.bridge.baseUrl}/api/chat/job/${encodeURIComponent(jobId)}`,
            { cache: 'no-store' },
            8000
          );
          const pData = await pRes.json();
          consecutivePollErrs = 0;
          if (entry.finished || !state.omni.activeJobs.has(jobId)) return;
          if (!pRes.ok || !pData || !pData.ok) {
            throw new Error((pData && pData.error) || `Job status HTTP ${pRes.status}`);
          }
          const m = getMsg();
          if (pData.status === 'running') {
            if (m) {
              let changed = false;
              if (typeof pData.partial_text === 'string' && pData.partial_text !== m.text) {
                m.text = pData.partial_text;
                changed = true;
              }
              if (typeof pData.status_line === 'string' && pData.status_line) {
                m.statusLine = pData.status_line;
              }
              if (changed) {
                updateOmniCardInPlace(msgId, false);
              } else {
                const el = document.querySelector(`[data-job-elapsed="${CSS.escape(jobId)}"]`);
                if (el) el.textContent = formatJobStatusText(m);
              }
            }
            entry.pollTimer = setTimeout(pollOnce, 750);
            return;
          }
          completeFromSnapshot(pData);
        } catch (pollErr) {
          if (entry.finished || !state.omni.activeJobs.has(jobId)) return;
          consecutivePollErrs++;
          if (consecutivePollErrs < 8) {
            entry.pollTimer = setTimeout(pollOnce, 1400);
            return;
          }
          teardownActiveJobEntry(jobId);
          finalizeOmniMessage(msgId, {
            text: `Lost contact with local daemon job (${pollErr.message}).`,
            mode: 'error',
            repo_name: repoName
          });
        }
      };
      entry.pollTimer = setTimeout(pollOnce, 500);
    };

    if (false && typeof EventSource !== 'undefined') {
      try {
        const es = new EventSource(`${state.bridge.baseUrl}/api/chat/job/${encodeURIComponent(jobId)}/stream`);
        entry.es = es;

        es.addEventListener('delta', (ev) => {
          if (entry.finished) return;
          try {
            const d = JSON.parse(ev.data || '{}');
            const m = getMsg();
            if (!m) return;
            if (typeof d.partial_text === 'string') {
              m.text = d.partial_text;
            } else if (typeof d.text === 'string') {
              m.text = (m.text || '') + d.text;
            }
            if (!m.statusLine || m.statusLine.startsWith('Starting ') || m.statusLine.startsWith('Working ')) {
              m.statusLine = `Streaming via ${harnessLabel}...`;
            }
            updateOmniCardInPlace(msgId, false);
          } catch (_) {}
        });

        es.addEventListener('status', (ev) => {
          if (entry.finished) return;
          try {
            const d = JSON.parse(ev.data || '{}');
            const m = getMsg();
            if (!m) return;
            if (typeof d.status_line === 'string' && d.status_line) {
              m.statusLine = d.status_line;
              const el = document.querySelector(`[data-job-elapsed="${CSS.escape(jobId)}"]`);
              if (el) el.textContent = formatJobStatusText(m);
            }
          } catch (_) {}
        });

        es.addEventListener('done', (ev) => {
          if (entry.finished) return;
          try {
            const snap = JSON.parse(ev.data || '{}');
            completeFromSnapshot(snap);
          } catch (_) {
            completeFromSnapshot({ status: 'done' });
          }
        });

        es.onerror = () => {
          if (entry.finished) return;
          try { es.close(); } catch (_) {}
          entry.es = null;
          startPollingFallback();
        };
        return;
      } catch (_) {
        // Fall through cleanly to polling fallback
      }
    }

    startPollingFallback();
  }

  async function submitOmnibarInput(spoken = false) {
    const inp = document.getElementById('omni-input');
    const msg = (inp ? inp.value : '').trim();
    if (!msg) return;

    // NEVER block the input or disable/change #omni-send-btn! Clear & refocus immediately.
    if (inp) {
      inp.value = '';
      if (!spoken) {
        try { inp.focus(); } catch (_) {}
      }
    }

    if (msg.startsWith('/')) {
      const handled = await runOmniSlashCommand(msg, spoken);
      if (handled) {
        if ((spoken || state.omni.loopMode) && state.omni.lastReplyText) {
          speakReplySentenceBySentence(state.omni.lastReplyText, state.omni.loopMode);
        }
        return;
      }
    }

    const bytes = new TextEncoder().encode(msg).length;
    if (bytes >= MAX_SEND_BYTES) {
      showToast(`Message is ${bytes} B (exceeds strict 7168 B Steward cap)`);
      return;
    }

    const tgt = getActiveOmniTarget();
    setOmniThreadOpen(true);
    const listEl = document.getElementById('omni-thread-list');
    const stickOnSend = isOmniThreadNearBottom(listEl);

    const turnNonce = `${Date.now()}-${Math.random().toString(16).slice(2, 7)}`;
    const userMsgId = `u-${turnNonce}`;
    state.omni.messages.push({
      id: userMsgId,
      role: 'user',
      text: msg,
      spoken: !!spoken,
      mode: 'user',
      repo_name: tgt.project_name || ''
    });
    if (spoken) playWalkieChime('send');

    // Honest degradation when local daemon is offline (NEVER fake backend execution!)
    if (state.bridge.status !== 'live') {
      const honestReply = `Static Preview · Local Daemon Offline. Your message for ${tgt.label} was not executed because canopy_daemon.py is offline on this preview. Run \`python3 isometric-canopy/canopy_daemon.py --root ~/code --port 8096\` for live Steward dispatch and agent replies, or use \`/go\`, \`/skin kyoto\`, and \`/lens kanban\` locally.`;
      state.omni.messages.push({
        id: `off-${turnNonce}`,
        role: 'assistant',
        text: honestReply,
        mode: 'static-preview',
        repo_name: tgt.project_name || ''
      });
      state.omni.lastReplyText = honestReply;
      state.omni.lastReplyMsgId = `off-${turnNonce}`;
      renderOmniThread(true);
      if (spoken || state.omni.loopMode) {
        speakReplySentenceBySentence(honestReply, state.omni.loopMode, { msgId: `off-${turnNonce}` });
      }
      return;
    }

    const activeEntry = state.selectedEntry || state.omni.pinnedEntry;
    const chatHarness = (state.runtime.harness && state.runtime.harness !== 'auto')
      ? state.runtime.harness
      : (tgt.harness || state.runtime.harness || 'auto');
    const chatBranch = tgt.pando_branch
      ? tgt.pando_branch
      : (state.pando.installed
        ? (activeEntry ? resolveBranchForEntry(activeEntry) : (state.pando.activeBranch || 'root'))
        : 'root');
    const wardenTag = state.runtime.wardenEnforce ? 'warden:on' : 'warden:off';

    // Immediately anchor this turn's dedicated streaming assistant card right under its user bubble!
    const msgId = `stream-${turnNonce}`;
    const startedAtMs = Date.now();
    const assistantMsg = {
      id: msgId,
      role: 'assistant',
      streaming: true,
      pendingJobId: null,
      startedAtMs,
      harnessLabel: chatHarness === 'auto' ? 'sprig' : chatHarness,
      wardenTag,
      statusLine: `Sending via ${chatHarness === 'auto' ? 'sprig' : chatHarness}...`,
      repo_name: tgt.project_name || '',
      text: ''
    };
    state.omni.messages.push(assistantMsg);
    pendingOmniSubmitCount++;
    renderOmniThread(stickOnSend);

    const finishFinalPayload = (data, httpOk, httpStatus, fallbackHarness, wTag, targetMsgId) => {
      const replyText = (data && (data.reply_text || data.error)) || `HTTP ${httpStatus}`;
      const usedHarness = (data && data.harness) || fallbackHarness;
      const modeTag = (data && data.mode) ? `${data.mode} · ${usedHarness} · ${wTag}` : (httpOk ? `daemon · ${usedHarness}` : 'error');
      finalizeOmniMessage(targetMsgId, {
        text: replyText,
        mode: modeTag,
        repo_name: tgt.project_name || ''
      });
      state.omni.lastReplyMsgId = targetMsgId;

      const shouldSpeak = (spoken && (!data || data.speak !== false))
        || (state.omni.loopMode && !!replyText && (!data || data.ok !== false));
      if (shouldSpeak) {
        speakReplySentenceBySentence(replyText, state.omni.loopMode, { msgId: targetMsgId });
      }
      if (isLayerActive('L4')) fetchStewardState();
      if (state.activeLens === 'colony') refreshColonyLens(true);
      if (state.activeLens === 'kanban') refreshKanbanLens(true);
    };

    try {
      const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/chat`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          async: true,
          target_type: tgt.target_type,
          lead_id: tgt.lead_id || '',
          repo_id: tgt.repo_id,
          project_name: tgt.project_name,
          repo_path: tgt.repo_path,
          session_id: tgt.session_id,
          harness: chatHarness,
          warden: state.runtime.wardenEnforce ? 'enforce' : 'off',
          branch: chatBranch,
          message: msg,
          spoken: !!spoken,
          request_id: makeRequestId(tgt.lead_id || tgt.repo_id || tgt.target_type)
        })
      }, 15000);
      const data = await res.json();
      pendingOmniSubmitCount = Math.max(0, pendingOmniSubmitCount - 1);

      // Async HTTP 202 streaming path (multiple concurrent jobs supported!)
      if (res.status === 202 && data && data.job_id) {
        const jobId = String(data.job_id);
        const resolvedHarness = String(data.harness || chatHarness || 'sprig');
        assistantMsg.pendingJobId = jobId;
        assistantMsg.harnessLabel = resolvedHarness;
        assistantMsg.statusLine = String(data.status_line || `Working via ${resolvedHarness} (${wardenTag})`);
        updateOmniCardInPlace(msgId, false);
        attachStreamingJob(jobId, msgId, {
          startedAt: startedAtMs,
          harnessLabel: resolvedHarness,
          wardenTag,
          repoName: tgt.project_name || '',
          spoken: !!spoken,
          finishFinalPayload
        });
        return;
      }

      // Synchronous fallback (if server returned 200/4xx directly)
      syncOmniRunningPill();
      finishFinalPayload(data, res.ok, res.status, chatHarness, wardenTag, msgId);
    } catch (err) {
      pendingOmniSubmitCount = Math.max(0, pendingOmniSubmitCount - 1);
      syncOmniRunningPill();
      finalizeOmniMessage(msgId, {
        text: `Local daemon request failed: ${err.message}`,
        mode: 'error',
        repo_name: tgt.project_name || ''
      });
    }
  }

  function setTimeMode(next) {
    if (!['day', 'golden', 'night'].includes(next) || next === state.timeMode) return;
    state.timeFrom = state.timeMode;
    state.timeMode = next;
    state.timeBlend = 0;
    document.body.classList.remove('theme-golden', 'theme-night');
    if (next === 'golden') document.body.classList.add('theme-golden');
    if (next === 'night') document.body.classList.add('theme-night');
    applySkinUiTheme(state.activeSkin, next);
    document.querySelectorAll('#time-toggle .seg-btn').forEach(b => b.classList.toggle('active', b.dataset.time === next));
    const ccThemeBtn = document.getElementById('cc-theme-toggle');
    if (ccThemeBtn) ccThemeBtn.textContent = next === 'night' ? 'Day' : 'Night';
    invalidateGroundCache();
    markCanvasDirty('time');
  }

  function toggleAltMode(forceVal = null) {
    state.altMode = (typeof forceVal === 'boolean') ? forceVal : !state.altMode;
    const chip = document.getElementById('alt-mode-toggle');
    if (chip) chip.classList.toggle('active', state.altMode);
    showToast(state.altMode
      ? 'Alt-Mode Telemetry ON (branch, dirty count, cache warmth, canal links)'
      : 'Alt-Mode Telemetry OFF (building names remain visible)');
  }

  function snapToControlGroup(digitIdx) {
    // StarCraft 1-5 control groups: snap immediately to top 5 quarters (or top 5 leads)
    if (state.activeLens !== 'city') setActiveLens('city');
    if (state.quarters.length >= digitIdx) {
      const q = state.quarters[digitIdx - 1];
      if (q) {
        fitCameraTo(q.id, false);
        showToast(`[${digitIdx}] ${q.name}`);
        return true;
      }
    }
    const lead = state.entries[digitIdx - 1];
    if (lead) {
      openBuildingInspector(lead, true, 'overview');
      showToast(`[${digitIdx}] ${lead.name}`);
      return true;
    }
    return false;
  }

  // =========================================================================
  // 14. INPUT & GESTURE HANDLERS
  // =========================================================================
  let isDragging = false;
  let dragMoved = false;
  let dragStartX = 0;
  let dragStartY = 0;
  let dragCamX = 0;
  let dragCamY = 0;
  const activePointers = new Map();
  let pinchStartDist = 0;
  let pinchStartZoom = 1;

  canvas.addEventListener('pointerdown', (ev) => {
    if (ev.button !== 0 && ev.pointerType === 'mouse') return;
    canvas.setPointerCapture(ev.pointerId);
    activePointers.set(ev.pointerId, { x: ev.clientX, y: ev.clientY });

    if (activePointers.size === 2) {
      const pts = [...activePointers.values()];
      pinchStartDist = Math.hypot(pts[1].x - pts[0].x, pts[1].y - pts[0].y);
      pinchStartZoom = state.zoom;
      isDragging = false;
      dragMoved = true;
      return;
    }

    isDragging = true;
    dragMoved = false;
    dragStartX = ev.clientX;
    dragStartY = ev.clientY;
    dragCamX = state.camX;
    dragCamY = state.camY;
    state.cameraAnimating = false;
    canvas.classList.add('dragging');
  });

  canvas.addEventListener('pointermove', (ev) => {
    if (activePointers.has(ev.pointerId)) {
      activePointers.set(ev.pointerId, { x: ev.clientX, y: ev.clientY });
    }

    if (activePointers.size === 2) {
      const pts = [...activePointers.values()];
      const dist = Math.hypot(pts[1].x - pts[0].x, pts[1].y - pts[0].y);
      if (pinchStartDist > 10) {
        const cx = (pts[0].x + pts[1].x) * 0.5;
        const cy = (pts[0].y + pts[1].y) * 0.5;
        const desired = clamp(pinchStartZoom * (dist / pinchStartDist), MIN_ZOOM, MAX_ZOOM);
        zoomAtScreenPoint(desired / state.zoom, cx, cy);
      }
      return;
    }

    if (isDragging) {
      const dx = ev.clientX - dragStartX;
      const dy = ev.clientY - dragStartY;
      if (Math.hypot(dx, dy) > 4) dragMoved = true;
      state.camX = state.targetCamX = dragCamX - dx / state.zoom;
      state.camY = state.targetCamY = dragCamY - dy / state.zoom;
      markCanvasDirty('drag');
      return;
    }

    const w = screenToWorld(ev.clientX, ev.clientY);
    const iso = worldToIso(w.x, w.y);
    const coordEl = document.getElementById('coord-readout');
    if (coordEl) coordEl.textContent = `gx ${Math.round(iso.gx)}, gy ${Math.round(iso.gy)}`;

    const hit = hitTestAt(ev.clientX, ev.clientY);
    const prevHover = state.hoveredEntry;
    const prevParcel = state.hoveredParcel;
    state.hoveredEntry = hit && hit.kind === 'building' ? hit.entry : null;
    state.hoveredParcel = hit && hit.kind === 'parcel' ? hit.parcel : null;
    canvas.classList.toggle('pointer', !!hit);
    if (prevHover !== state.hoveredEntry || prevParcel !== state.hoveredParcel) {
      markCanvasDirty('hover');
    }
  });

  function endPointer(ev) {
    activePointers.delete(ev.pointerId);
    if (isDragging && !dragMoved && activePointers.size === 0) {
      const hit = hitTestAt(ev.clientX, ev.clientY);
      if (hit) {
        if (hit.kind === 'quarter') {
          fitCameraTo(hit.quarterId, false);
        } else if (hit.kind === 'building') {
          openBuildingInspector(hit.entry, true, 'overview');
        } else if (hit.kind === 'parcel') {
          openParcelInspector(hit.parcel);
        }
      }
    }
    if (activePointers.size === 0) {
      isDragging = false;
      canvas.classList.remove('dragging');
    }
  }

  canvas.addEventListener('pointerup', endPointer);
  canvas.addEventListener('pointercancel', endPointer);

  canvas.addEventListener('wheel', (ev) => {
    ev.preventDefault();
    const factor = ev.deltaY < 0 ? 1.13 : (1 / 1.13);
    zoomAtScreenPoint(factor, ev.clientX, ev.clientY);
    markCanvasDirty('wheel');
  }, { passive: false });

  window.addEventListener('keydown', (ev) => {
    const activeTag = document.activeElement && document.activeElement.tagName;
    const typing = activeTag === 'INPUT' || activeTag === 'TEXTAREA' || activeTag === 'SELECT';

    // Handle Terminal Shadow Overlay keys first when open
    if (state.terminal.open) {
      if (ev.key === 'Escape') {
        if (typing) {
          document.activeElement.blur();
        } else {
          closeTerminalOverlay(false);
        }
        return;
      }
      if (typing) return;
      if (ev.key === '/') {
        ev.preventDefault();
        const f = document.getElementById('term-filter-input');
        if (f) f.focus();
        return;
      }
      if (ev.key === 'j' || ev.key === 'ArrowDown') {
        ev.preventDefault();
        moveTerminalSelection(1);
        return;
      }
      if (ev.key === 'k' || ev.key === 'ArrowUp') {
        ev.preventDefault();
        moveTerminalSelection(-1);
        return;
      }
      if (ev.key === 'g' || ev.key === 'G') {
        ev.preventDefault();
        closeTerminalOverlay(true);
        return;
      }
      if (ev.key === 't' || ev.key === 'T') {
        ev.preventDefault();
        closeTerminalOverlay(false);
        return;
      }
      return;
    }

    if ((ev.ctrlKey || ev.metaKey) && ev.key.toLowerCase() === 'k') {
      ev.preventDefault();
      document.getElementById('search-input').focus();
      return;
    }

    if (ev.key === '/' && !typing) {
      ev.preventDefault();
      const omni = document.getElementById('omni-input');
      if (omni) omni.focus();
      return;
    }

    if (ev.key === 'Escape') {
      document.getElementById('search-results').classList.remove('open');
      document.getElementById('omni-target-popover').classList.remove('open');
      state.omni.targetPopoverOpen = false;
      if (state.omni.speaking) stopSpeechOutput(false);
      if (state.omni.micState !== 'idle') stopMic(false);
      if (typing) {
        document.activeElement.blur();
      } else if (state.skinModalOpen) {
        closeSkinModal();
      } else if (state.bridge.modalOpen) {
        closeWiringModal();
      } else if (state.omni.threadOpen) {
        setOmniThreadOpen(false);
      } else if (state.activeLens === 'colony' || state.activeLens === 'kanban' || state.activeLens === 'memory') {
        setActiveLens('city');
      } else {
        closeInspector();
      }
      return;
    }

    if (typing) return;

    // Factorio Alt-Mode Telemetry Toggle (standalone Alt tap)
    if (ev.key === 'Alt' && !ev.repeat) {
      ev.preventDefault();
      toggleAltMode();
      return;
    }

    // CapsLock toggles locked open mic
    if (ev.key === 'CapsLock' && !ev.repeat) {
      if (state.omni.micState === 'idle') startMic('locked');
      else stopMic(false);
      return;
    }

    // Space: 0ms Barge-in when speaking, or Hold-Space PTT when idle
    if (ev.code === 'Space' && !ev.repeat) {
      ev.preventDefault();
      if (state.omni.speaking) {
        stopSpeechOutput(true);
        return;
      }
      if (!state.omni.spaceHeld) {
        state.omni.spaceHeld = true;
        startMic('ptt');
      }
      return;
    }

    // StarCraft 1-5 Control Groups -> Snap to Top 5 Quarters / Leads
    if (/^[1-5]$/.test(ev.key) && !ev.ctrlKey && !ev.metaKey && !ev.altKey) {
      ev.preventDefault();
      snapToControlGroup(Number(ev.key));
      return;
    }

    // G in Colony/Kanban lens -> Glide to selected building in City
    if ((ev.key === 'g' || ev.key === 'G') && (state.activeLens === 'colony' || state.activeLens === 'kanban')) {
      ev.preventDefault();
      const target = state.selectedEntry || state.entries[0];
      if (target) glideToUnitFromLens(target.id);
      return;
    }

    if (ev.key === 't' || ev.key === 'T') {
      ev.preventDefault();
      setActiveLens(state.terminal.open ? 'city' : 'terminal');
      return;
    }

    if (ev.key === '+' || ev.key === '=') {
      zoomAtScreenPoint(1.2, state.vw * 0.5, state.vh * 0.5);
    } else if (ev.key === '-' || ev.key === '_') {
      zoomAtScreenPoint(1 / 1.2, state.vw * 0.5, state.vh * 0.5);
    } else if (ev.key === '0') {
      if (state.activeLens !== 'city') setActiveLens('city');
      fitCameraTo('ALL', false);
    } else {
      keysDown.add(ev.code);
    }
  });

  window.addEventListener('keyup', (ev) => {
    keysDown.delete(ev.code);
    if (ev.code === 'Space' && state.omni.spaceHeld) {
      state.omni.spaceHeld = false;
      if (state.omni.micState === 'ptt') {
        stopMic(true);
      }
    }
  });
  window.addEventListener('blur', () => {
    keysDown.clear();
    if (state.omni.spaceHeld) {
      state.omni.spaceHeld = false;
      if (state.omni.micState === 'ptt') stopMic(false);
    }
  });

  // HUD Wiring
  document.querySelectorAll('#lens-switcher .lens-btn[data-lens]').forEach(btn => {
    btn.addEventListener('click', () => setActiveLens(btn.dataset.lens));
  });

  document.getElementById('skin-picker-btn').addEventListener('click', openSkinModal);
  document.getElementById('skin-modal-close').addEventListener('click', closeSkinModal);
  document.getElementById('skin-modal-backdrop').addEventListener('click', (ev) => {
    if (ev.target.id === 'skin-modal-backdrop') closeSkinModal();
  });

  document.getElementById('alt-mode-toggle').addEventListener('click', () => toggleAltMode());

  document.querySelectorAll('#view-mode-toggle .seg-btn, #colony-view-toggle .seg-btn, #kanban-view-toggle .seg-btn').forEach(btn => {
    btn.addEventListener('click', () => setViewMode(btn.dataset.view, false));
  });

  document.getElementById('colony-to-city-btn').addEventListener('click', () => setActiveLens('city'));
  document.getElementById('kanban-to-city-btn').addEventListener('click', () => setActiveLens('city'));
  document.getElementById('colony-refresh-btn').addEventListener('click', () => refreshColonyLens(true));
  document.getElementById('kanban-refresh-btn').addEventListener('click', () => refreshKanbanLens(true));
  document.getElementById('colony-filter-input').addEventListener('input', (ev) => {
    state.colonyFilter = ev.target.value;
    renderColonyLens();
  });
  document.getElementById('kanban-filter-input').addEventListener('input', (ev) => {
    state.kanbanFilter = ev.target.value;
    renderKanbanLens();
  });

  // Pando Memory Tree Lens Wiring (v8.5)
  document.getElementById('memory-to-city-btn').addEventListener('click', () => setActiveLens('city'));
  document.getElementById('memory-refresh-btn').addEventListener('click', () => {
    state.pando.nodeCache.clear();
    loadPandoBranch(state.pando.activeBranch, true);
  });
  document.getElementById('memory-branch-select').addEventListener('change', (ev) => {
    loadPandoBranch(ev.target.value, true);
  });
  document.querySelectorAll('#memory-view-toggle .seg-btn').forEach(btn => {
    btn.addEventListener('click', () => {
      const nextMode = btn.dataset.memMode === 'full' ? 'full' : 'frontier';
      if (state.pando.viewMode === nextMode) return;
      state.pando.viewMode = nextMode;
      state.pando.expandedKeys.clear();
      state.pando.cameFromKey = null;
      renderMemoryLens();
    });
  });
  document.getElementById('memory-climb-up-btn').addEventListener('click', climbUpPando);
  document.getElementById('memory-reset-tree-btn').addEventListener('click', () => {
    state.pando.expandedKeys.clear();
    state.pando.cameFromKey = null;
    state.pando.searchQuery = '';
    state.pando.searchResults = null;
    const sInp = document.getElementById('memory-search-input');
    const sClr = document.getElementById('memory-search-clear');
    if (sInp) sInp.value = '';
    if (sClr) sClr.classList.remove('visible');
    renderMemoryLens();
  });
  const memSearchInp = document.getElementById('memory-search-input');
  if (memSearchInp) {
    memSearchInp.addEventListener('input', (ev) => {
      clearTimeout(pandoSearchTimer);
      const val = ev.target.value;
      pandoSearchTimer = setTimeout(() => runPandoSearch(val), 240);
    });
    memSearchInp.addEventListener('keydown', (ev) => {
      if (ev.key === 'Enter') {
        ev.preventDefault();
        clearTimeout(pandoSearchTimer);
        runPandoSearch(memSearchInp.value);
      }
    });
  }
  const memSearchClr = document.getElementById('memory-search-clear');
  if (memSearchClr) {
    memSearchClr.addEventListener('click', () => {
      if (memSearchInp) memSearchInp.value = '';
      runPandoSearch('');
    });
  }

  // Willow Multiplayer Room & Causal Lease Controls
  const willowRoomBtn = document.getElementById('omni-willow-room-btn');
  const willowLeaseBtn = document.getElementById('omni-willow-lease-badge');
  const willowCloseBtn = document.getElementById('willow-close-btn');
  const willowRotateBtn = document.getElementById('willow-rotate-lease-btn');
  function toggleWillowPopover(ev) {
    if (ev) ev.stopPropagation();
    willowPopoverOpen = !willowPopoverOpen;
    syncWillowMultiplayerUI();
  }
  if (willowRoomBtn) willowRoomBtn.addEventListener('click', toggleWillowPopover);
  if (willowLeaseBtn) willowLeaseBtn.addEventListener('click', toggleWillowPopover);
  if (willowCloseBtn) willowCloseBtn.addEventListener('click', () => { willowPopoverOpen = false; syncWillowMultiplayerUI(); });
  document.querySelectorAll('[data-willow-room]').forEach(btn => {
    btn.addEventListener('click', () => {
      activeWillowRoomId = btn.dataset.willowRoom;
      syncWillowMultiplayerUI();
      showToast(`Willow Multiplayer switched to ${WILLOW_ROOMS[activeWillowRoomId].label}`);
    });
  });
  if (willowRotateBtn) {
    willowRotateBtn.addEventListener('click', () => {
      const room = WILLOW_ROOMS[activeWillowRoomId];
      if (!room) return;
      room.epoch += 1;
      room.electedIdx = (room.electedIdx + 1) % room.bots.length;
      syncWillowMultiplayerUI();
      showToast(`Causal Lease epoch ${room.epoch}: ${room.bots[room.electedIdx]} elected`);
    });
  }
  syncWillowMultiplayerUI();

  // Stateless Harness & Warden Controls in Omnibar (v8.5)
  document.getElementById('omni-harness-select').addEventListener('change', (ev) => {
    setSelectedHarness(ev.target.value);
  });
  document.getElementById('omni-warden-toggle').addEventListener('click', () => toggleWardenPolicy());
  document.getElementById('omni-branch-pill').addEventListener('click', () => {
    const activeEntry = state.selectedEntry || state.omni.pinnedEntry;
    const br = activeEntry ? resolveBranchForEntry(activeEntry) : (state.pando.activeBranch || 'main');
    openMemoryLensForBranch(br);
  });

  // Bottom-Center Omnibar & Walkie-Talkie Voice Wiring
  document.getElementById('omni-target-btn').addEventListener('click', (ev) => {
    ev.stopPropagation();
    state.omni.targetPopoverOpen = !state.omni.targetPopoverOpen;
    const pop = document.getElementById('omni-target-popover');
    if (state.omni.targetPopoverOpen) renderOmniTargetPopover();
    pop.classList.toggle('open', state.omni.targetPopoverOpen);
  });

  document.getElementById('omni-input').addEventListener('keydown', (ev) => {
    if (ev.key === 'Enter' && !ev.shiftKey) {
      ev.preventDefault();
      submitOmnibarInput(false);
    }
  });

  document.getElementById('omni-send-btn').addEventListener('click', () => submitOmnibarInput(false));
  document.getElementById('omni-thread-btn').addEventListener('click', () => setOmniThreadOpen(!state.omni.threadOpen));
  document.getElementById('omni-collapse-thread-btn').addEventListener('click', () => setOmniThreadOpen(false));
  document.getElementById('omni-listen-last-btn').addEventListener('click', () => {
    const lastId = state.omni.lastReplyMsgId || resolveLatestAssistantMsgId();
    if (state.omni.lastReplyText) speakReplySentenceBySentence(state.omni.lastReplyText, false, { msgId: lastId });
    else showToast('No reply yet to read aloud');
  });
  document.querySelectorAll('#omni-tts-speed-group .omni-tts-speed-btn').forEach(btn => {
    btn.addEventListener('click', () => setTtsSpeed(btn.dataset.ttsSpeed));
  });
  const ttsVoiceSel = document.getElementById('omni-tts-voice-select');
  if (ttsVoiceSel) {
    ttsVoiceSel.addEventListener('change', (ev) => setTtsVoice(ev.target.value));
  }
  document.getElementById('omni-stop-btn').addEventListener('click', () => stopSpeechOutput(true));
  document.getElementById('omni-stop-thread-btn').addEventListener('click', () => stopSpeechOutput(false));
  document.getElementById('omni-clear-thread-btn').addEventListener('click', () => runOmniSlashCommand('/clear', false));
  const omniThreadListEl = document.getElementById('omni-thread-list');
  if (omniThreadListEl) {
    omniThreadListEl.addEventListener('click', (ev) => {
      const readBtn = ev.target.closest('[data-read-msg]');
      if (readBtn) {
        ev.preventDefault();
        speakMessageById(readBtn.dataset.readMsg);
        return;
      }
      const cancelBtn = ev.target.closest('[data-cancel-job]');
      if (cancelBtn) {
        ev.preventDefault();
        cancelActiveChatJob(cancelBtn.dataset.cancelJob);
        return;
      }
      const copyBtn = ev.target.closest('.md-copy-code');
      if (copyBtn) {
        ev.preventDefault();
        const block = copyBtn.closest('.md-codeblock');
        const codeEl = block ? block.querySelector('code') : null;
        if (codeEl) {
          const codeTxt = codeEl.textContent || '';
          const flashCopied = () => {
            const orig = copyBtn.textContent;
            copyBtn.textContent = 'Copied';
            setTimeout(() => { copyBtn.textContent = orig || 'Copy'; }, 1400);
          };
          if (navigator.clipboard && navigator.clipboard.writeText) {
            navigator.clipboard.writeText(codeTxt).then(flashCopied).catch(() => {
              copyText(codeTxt, 'Code copied');
              flashCopied();
            });
          } else {
            copyText(codeTxt, 'Code copied');
            flashCopied();
          }
        }
      }
    });
  }
  const gestureStopBtn = document.getElementById('omni-gesture-stop-btn');
  if (gestureStopBtn) {
    gestureStopBtn.addEventListener('click', (ev) => {
      ev.stopPropagation();
      stopMic(true);
    });
  }
  const insecureDismissBtn = document.getElementById('omni-insecure-dismiss');
  if (insecureDismissBtn) {
    insecureDismissBtn.addEventListener('click', () => {
      const b = document.getElementById('omni-insecure-banner');
      if (b) b.classList.remove('open');
    });
  }

  // Rock-solid PointerEvents state machine for #omni-mic-btn:
  // Quick tap (<220ms) -> toggle locked recording ON/OFF
  // Press & hold (>=160ms or moving) -> PTT hold mode with floating Gesture HUD
  // Slide up (dy <= -36px) -> snap into crimson-gold locked hands-free mode
  (function wireMicPointerGestures() {
    const micBtn = document.getElementById('omni-mic-btn');
    if (!micBtn) return;

    const g = {
      active: false,
      pointerId: null,
      startX: 0,
      startY: 0,
      startTime: 0,
      holdTimer: null,
      enteredHold: false,
      slidToLock: false,
      wasAlreadyLive: false
    };

    const clearHoldTimer = () => {
      if (g.holdTimer) {
        clearTimeout(g.holdTimer);
        g.holdTimer = null;
      }
    };

    const enterHoldMode = () => {
      if (!g.active || g.enteredHold || g.wasAlreadyLive) return;
      g.enteredHold = true;
      try { if (navigator.vibrate) navigator.vibrate(15); } catch (_) {}
      startMic('ptt');
    };

    micBtn.addEventListener('contextmenu', (ev) => {
      ev.preventDefault();
    });

    micBtn.addEventListener('pointerdown', (ev) => {
      if (ev.pointerType === 'mouse' && ev.button !== 0) return;
      ev.preventDefault();
      if (state.omni.speaking) stopSpeechOutput(false);

      if (!window.isSecureContext && !hasNativeAndroidMic()) {
        showInsecureMicNotice();
        return;
      }

      clearHoldTimer();
      g.active = true;
      g.pointerId = ev.pointerId;
      g.startX = ev.clientX;
      g.startY = ev.clientY;
      g.startTime = performance.now();
      g.enteredHold = false;
      g.slidToLock = false;
      g.wasAlreadyLive = state.omni.micState !== 'idle';

      try { micBtn.setPointerCapture(ev.pointerId); } catch (_) {}

      if (g.wasAlreadyLive) return;

      g.holdTimer = setTimeout(() => {
        g.holdTimer = null;
        enterHoldMode();
      }, 160);
    });

    micBtn.addEventListener('pointermove', (ev) => {
      if (!g.active || ev.pointerId !== g.pointerId || g.wasAlreadyLive) return;
      const dx = ev.clientX - g.startX;
      const dy = ev.clientY - g.startY;
      const dist = Math.hypot(dx, dy);

      if (!g.enteredHold && (dist >= 10 || dy <= -10)) {
        clearHoldTimer();
        enterHoldMode();
      }

      if (g.enteredHold && !g.slidToLock) {
        const progress = Math.min(1, Math.max(0, -dy / 36));
        updateMicGestureHud('ptt', progress);
        if (dy <= -36) {
          g.slidToLock = true;
          promoteMicToLocked();
        }
      }
    });

    micBtn.addEventListener('pointerup', (ev) => {
      if (!g.active || ev.pointerId !== g.pointerId) return;
      clearHoldTimer();
      try {
        if (micBtn.hasPointerCapture(ev.pointerId)) micBtn.releasePointerCapture(ev.pointerId);
      } catch (_) {}

      const elapsed = performance.now() - g.startTime;
      const dy = ev.clientY - g.startY;
      const wasAlreadyLive = g.wasAlreadyLive;
      const slidToLock = g.slidToLock;
      const enteredHold = g.enteredHold;
      g.active = false;
      g.pointerId = null;

      if (wasAlreadyLive) {
        stopMic(true);
        return;
      }
      if (slidToLock) {
        // Stay locked hands-free until user taps mic/Stop again or says "over"
        return;
      }
      if (elapsed < 220 && Math.abs(dy) < 18) {
        // Quick tap toggles locked recording ON cleanly
        if (!enteredHold) startMic('locked');
        else promoteMicToLocked();
        return;
      }
      // Held PTT without sliding up to lock -> stop and send immediately
      stopMic(true);
    });

    micBtn.addEventListener('pointercancel', (ev) => {
      if (!g.active || ev.pointerId !== g.pointerId) return;
      clearHoldTimer();
      try {
        if (micBtn.hasPointerCapture(ev.pointerId)) micBtn.releasePointerCapture(ev.pointerId);
      } catch (_) {}
      const slidToLock = g.slidToLock;
      g.active = false;
      g.pointerId = null;
      if (!slidToLock && state.omni.micState === 'ptt') {
        stopMic(false);
      }
    });
  })();

  const loopBtnEl = document.getElementById('omni-loop-btn');
  if (loopBtnEl) {
    loopBtnEl.addEventListener('contextmenu', (ev) => ev.preventDefault());
    loopBtnEl.addEventListener('click', toggleOmniLoopMode);
  }

  document.getElementById('term-close-btn').addEventListener('click', () => closeTerminalOverlay(false));
  document.getElementById('term-return-btn').addEventListener('click', () => closeTerminalOverlay(true));
  document.getElementById('term-overlay-backdrop').addEventListener('click', (ev) => {
    if (ev.target.id === 'term-overlay-backdrop') closeTerminalOverlay(false);
  });
  function copyNativeTtyCommand() {
    const focused = getTerminalFocusedEntry();
    const tok = focused ? (focused.repo_id || focused.id) : 'openDaisugi';
    copyText(`canopy-tui --focus ${shellQuote(tok)}`, 'Native TTY launch command copied');
  }
  document.getElementById('term-copy-tty-btn').addEventListener('click', copyNativeTtyCommand);
  const termFooterCopyBtn = document.getElementById('term-footer-copy-tty');
  if (termFooterCopyBtn) termFooterCopyBtn.addEventListener('click', copyNativeTtyCommand);
  document.getElementById('term-filter-input').addEventListener('input', (ev) => {
    state.terminal.filter = ev.target.value;
    renderTerminalOverlay();
  });

  document.querySelectorAll('#time-toggle .seg-btn').forEach(btn => {
    btn.addEventListener('click', () => setTimeMode(btn.dataset.time));
  });

  document.getElementById('parcels-toggle').addEventListener('click', (ev) => {
    state.showParcels = !state.showParcels;
    ev.currentTarget.classList.toggle('active', state.showParcels);
    showToast(state.showParcels ? 'Developable parcels & canal links shown' : 'Developable parcels hidden');
  });

  document.getElementById('stack-studio-btn').addEventListener('click', () => openWiringModal());
  document.getElementById('wiring-modal-close').addEventListener('click', closeWiringModal);
  document.getElementById('wiring-modal-backdrop').addEventListener('click', (ev) => {
    if (ev.target.id === 'wiring-modal-backdrop') closeWiringModal();
  });

  document.querySelectorAll('#drawer-tabs .drawer-tab').forEach(btn => {
    btn.addEventListener('click', () => setInspectorTab(btn.dataset.tab));
  });

  document.getElementById('zoom-in-btn').addEventListener('click', () => zoomAtScreenPoint(1.25, state.vw * 0.5, state.vh * 0.5));
  document.getElementById('zoom-out-btn').addEventListener('click', () => zoomAtScreenPoint(1 / 1.25, state.vw * 0.5, state.vh * 0.5));
  document.getElementById('zoom-fit-btn').addEventListener('click', () => fitCameraTo(state.activeQuarter || 'ALL', false));
  document.getElementById('drawer-close-btn').addEventListener('click', closeInspector);

  const searchInput = document.getElementById('search-input');
  searchInput.addEventListener('input', () => updateSearch(searchInput.value));
  searchInput.addEventListener('keydown', (ev) => {
    if (ev.key === 'ArrowDown' && state.searchMatches.length) {
      ev.preventDefault();
      state.searchIndex = (state.searchIndex + 1) % state.searchMatches.length;
      document.querySelectorAll('.search-item').forEach((el, i) => el.classList.toggle('selected', i === state.searchIndex));
    } else if (ev.key === 'ArrowUp' && state.searchMatches.length) {
      ev.preventDefault();
      state.searchIndex = (state.searchIndex - 1 + state.searchMatches.length) % state.searchMatches.length;
      document.querySelectorAll('.search-item').forEach((el, i) => el.classList.toggle('selected', i === state.searchIndex));
    } else if (ev.key === 'Enter' && state.searchIndex >= 0) {
      ev.preventDefault();
      selectSearchResult(state.searchIndex);
    }
  });

  document.addEventListener('click', (ev) => {
    if (!ev.target.closest('.search-wrap')) {
      document.getElementById('search-results').classList.remove('open');
    }
    if (!ev.target.closest('#omni-target-btn') && !ev.target.closest('#omni-target-popover')) {
      state.omni.targetPopoverOpen = false;
      document.getElementById('omni-target-popover').classList.remove('open');
    }
  });

  window.addEventListener('resize', resizeCanvas);

  // =========================================================================
  // 15. CALM BACKGROUND THEME, COPPICE CONSOLE, WILLOW MULTIPLAYER & PANDOR2
  // =========================================================================
  function loadBgThemePreference() {
    try {
      const saved = localStorage.getItem(BG_THEME_STORAGE_KEY);
      if (saved === 'city-grid' || saved === 'treescape') {
        state.bgTheme = saved;
      }
    } catch (_) {}
    syncBgThemeButtons();
  }

  function syncBgThemeButtons() {
    document.querySelectorAll('#bg-theme-toggle .bg-theme-btn').forEach(btn => {
      const active = btn.dataset.bgTheme === state.bgTheme;
      btn.classList.toggle('active', active);
      btn.setAttribute('aria-pressed', active ? 'true' : 'false');
    });
  }

  function setBgTheme(theme, persist = true) {
    const next = (theme === 'city-grid' || theme === 'grid') ? 'city-grid' : 'treescape';
    state.bgTheme = next;
    if (persist) {
      try { localStorage.setItem(BG_THEME_STORAGE_KEY, next); } catch (_) {}
    }
    syncBgThemeButtons();
    invalidateGroundCache();
    markCanvasDirty('bg-theme');
    if (persist) {
      showToast(next === 'city-grid'
        ? 'Background: City Grid architectural drafting plate'
        : 'Background: Calm painted Treescape');
    }
  }

  function syncAppModeButtons() {
    document.querySelectorAll('.mode-switch-btn[data-app-mode]').forEach(btn => {
      const active = btn.dataset.appMode === state.appMode;
      btn.classList.toggle('active', active);
      btn.setAttribute('aria-pressed', active ? 'true' : 'false');
    });
  }

  function setAppMode(mode, updateUrl = false) {
    const next = (mode === 'console' || mode === 'coppice') ? 'console' : 'map';
    state.appMode = next;
    document.body.classList.toggle('mode-console', next === 'console');
    syncAppModeButtons();

    if (updateUrl) {
      try {
        const u = new URL(window.location.href);
        if (next === 'console') u.searchParams.set('view', 'console');
        else u.searchParams.delete('view');
        window.history.replaceState({}, '', u.toString());
      } catch (_) {}
    }

    if (next === 'console') {
      // Strictly pause 2D Canvas rAF loop: ZERO map frames render or tick in Coppice Console!
      stopCanvasLoop();
      void ensureConsolePandoData();
      void fetchWillowRoom();
      renderCoppiceConsole();
    } else {
      resizeCanvas();
      invalidateGroundCache();
      markCanvasDirty('mode-map');
      scheduleCanvasFrame();
    }
  }

  function setConsoleMobileTab(tab) {
    const clean = ['agents', 'stream', 'memory'].includes(tab) ? tab : 'stream';
    state.console.tab = clean;
    document.querySelectorAll('#cc-mobile-tabs .cc-mobile-tab').forEach(btn => {
      btn.classList.toggle('active', btn.dataset.ccTab === clean);
    });
    document.querySelectorAll('#coppice-console-view .cc-pane[data-cc-pane]').forEach(pane => {
      pane.classList.toggle('mobile-active', pane.dataset.ccPane === clean);
    });
  }

  async function fetchWillowRoom() {
    if (state.bridge.status !== 'live') {
      renderConsoleWillow();
      return state.willow;
    }
    try {
      const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/willow/room`, { cache: 'no-store' }, 2500);
      if (res.ok) {
        const data = await res.json();
        if (data && data.ok) {
          state.willow.room = data.room || 'canopy-floor';
          if (Array.isArray(data.humans) && data.humans.length) state.willow.humans = data.humans;
          if (Array.isArray(data.bots)) state.willow.bots = data.bots;
          if (data.lease) state.willow.lease = data.lease;
          if (Array.isArray(data.rooms) && data.rooms.length) {
            ingestLocalWillowRooms(data.rooms);
          }
        }
      }
    } catch (_) {}
    if (state.appMode === 'console') renderConsoleWillow();
    return state.willow;
  }

  async function toggleWillowLease() {
    const currentlyHeld = !!(state.willow.lease && state.willow.lease.active);
    const action = currentlyHeld ? 'release' : 'acquire';
    // Optimistic non-blocking update first
    state.willow.lease = {
      ...state.willow.lease,
      active: !currentlyHeld,
      holder: !currentlyHeld ? 'Operator (You)' : '',
      holder_type: 'human',
      epoch: (Number(state.willow.lease.epoch) || 0) + 1
    };
    renderConsoleWillow();

    if (state.bridge.status === 'live') {
      try {
        const res = await fetchWithTimeout(`${state.bridge.baseUrl}/api/willow/room`, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ action, actor: 'Operator (You)', actor_type: 'human' })
        }, 2500);
        if (res.ok) {
          const data = await res.json();
          if (data && data.ok && data.lease) {
            state.willow.lease = data.lease;
            if (Array.isArray(data.humans)) state.willow.humans = data.humans;
            if (Array.isArray(data.bots)) state.willow.bots = data.bots;
            renderConsoleWillow();
          }
        }
      } catch (_) {}
    }
  }

  function collectConsoleAgents() {
    const items = [];
    const seen = new Set();

    const leads = (state.statelessLeads && Array.isArray(state.statelessLeads.leads))
      ? state.statelessLeads.leads
      : [];
    for (let i = 0; i < leads.length; i++) {
      const ld = leads[i];
      const id = String(ld.id || `lead-${i}`);
      seen.add(id);
      const pending = Number(ld.inbox_pending || 0);
      const msgs = Number(ld.pando_messages || 0);
      const wmode = String(ld.warden_mode || (state.runtime.wardenEnforce ? 'enforce' : 'off')).toLowerCase();
      const tokenEst = Math.min(188, Math.max(8, Math.round(14 + msgs * 0.45 + (i % 5) * 9)));
      items.push({
        id,
        name: ld.label || ld.name || ld.id,
        subtitle: ld.pando_branch ? `branch:${ld.pando_branch}` : (ld.workspace || 'stateless lead'),
        status: pending > 0 ? 'needs' : (msgs > 0 ? 'active' : 'idle'),
        statusLabel: pending > 0 ? `${pending} pending` : 'Active',
        model: ld.model || (ld.harness ? `${ld.harness}` : 'Sprig Harness'),
        warden: wmode === 'enforce' ? 'PASS' : (wmode === 'deny' ? 'DENY' : (state.runtime.wardenEnforce ? 'PASS' : 'OFF')),
        tokensK: tokenEst,
        tokensCapK: 200,
        branch: ld.pando_branch || 'main',
        entry: findEntryByQuery(ld.id) || null
      });
    }

    const entries = state.entries.length ? state.entries : state.allEntries;
    for (let i = 0; i < entries.length && items.length < 28; i++) {
      const e = entries[i];
      const id = String(e.id || e.name || `entry-${i}`);
      if (seen.has(id)) continue;
      seen.add(id);
      const dirty = !!(e.git && e.git.isDirty);
      const tokenEst = Math.min(176, Math.max(12, 22 + ((i * 19) % 118)));
      items.push({
        id,
        name: e.name || id,
        subtitle: e.lead || e.quarterName || e.path || 'workspace',
        status: dirty ? 'needs' : 'active',
        statusLabel: dirty ? 'Dirty / Review' : 'Clean',
        model: state.runtime.harness === 'auto' ? 'Sprig Harness' : state.runtime.harness,
        warden: state.runtime.wardenEnforce ? 'PASS' : 'OFF',
        tokensK: tokenEst,
        tokensCapK: 200,
        branch: (e.pando_branch || state.pando.activeBranch || 'main'),
        entry: e
      });
    }
    return items;
  }

  function renderConsoleAgents() {
    const listEl = document.getElementById('cc-agents-list');
    const countEl = document.getElementById('cc-agents-count');
    if (!listEl) return;

    const all = collectConsoleAgents();
    const q = (state.console.filter || '').trim().toLowerCase();
    const filtered = q
      ? all.filter(a => `${a.name} ${a.subtitle} ${a.model} ${a.branch}`.toLowerCase().includes(q))
      : all;

    if (!state.console.selectedAgentId && filtered.length) {
      state.console.selectedAgentId = filtered[0].id;
    }

    const activeCnt = all.filter(a => a.status !== 'idle').length;
    if (countEl) countEl.textContent = `${activeCnt}/${all.length} active`;

    if (!filtered.length) {
      listEl.innerHTML = '<div class="cc-log-card"><div class="cc-log-body">No matching agents or panes found.</div></div>';
      return;
    }

    listEl.innerHTML = filtered.map(a => {
      const isSel = state.console.selectedAgentId === a.id;
      const wCls = a.warden === 'PASS' ? 'warden-pass' : (a.warden === 'DENY' ? 'warden-deny' : 'warden-off');
      const pct = Math.min(100, Math.round((a.tokensK / a.tokensCapK) * 100));
      return `
        <button type="button" class="cc-agent-row ${isSel ? 'selected' : ''}" data-cc-agent="${escHtml(a.id)}">
          <div class="cc-agent-top">
            <span class="cc-agent-name"><span class="cc-dot ${a.status}"></span>${escHtml(a.name)}</span>
            <span class="cc-pane-sub">${escHtml(a.statusLabel)}</span>
          </div>
          <div class="cc-agent-meta">
            <span class="cc-badge model">${escHtml(a.model)}</span>
            <span class="cc-badge ${wCls}">Warden Verifier: ${escHtml(a.warden)}</span>
          </div>
          <div class="cc-token-meter">
            <div class="cc-token-bar"><div class="cc-token-fill"></div></div>
            <span>${a.tokensK}k / ${a.tokensCapK}k tok</span>
          </div>
        </button>
      `;
    }).join('');
  }

  function renderConsoleWillow() {
    const rosterEl = document.getElementById('cc-willow-roster');
    const leasePill = document.getElementById('cc-lease-pill');
    const leaseBtn = document.getElementById('cc-lease-btn');
    if (!rosterEl) return;

    const humans = (state.willow.humans && state.willow.humans.length)
      ? state.willow.humans
      : [{ name: 'Operator (You)', status: 'online' }];
    const bots = (state.willow.bots && state.willow.bots.length)
      ? state.willow.bots.slice(0, 4)
      : collectConsoleAgents().slice(0, 3).map(a => ({ name: a.name, status: a.status }));

    const humanHtml = humans.map(h =>
      `<span class="cc-presence-pill"><span class="cc-dot active"></span>${escHtml(h.name || 'Human')}</span>`
    ).join('');
    const botHtml = bots.map(b =>
      `<span class="cc-presence-pill bot"><span class="cc-dot active"></span>Bot · ${escHtml(String(b.name || 'Agent').split('·')[0].trim())}</span>`
    ).join('');

    rosterEl.innerHTML = `<span class="cc-willow-label">Willow Multiplayer · #${escHtml(state.willow.room || 'canopy-floor')}</span>${humanHtml}${botHtml}`;

    const lease = state.willow.lease || { active: false, holder: '', epoch: 1 };
    if (leasePill) {
      leasePill.classList.toggle('locked', !!lease.active);
      leasePill.textContent = lease.active
        ? `Causal Lease: ${lease.holder || 'Operator'} · epoch #${lease.epoch || 1}`
        : `Causal Lease: Free · epoch #${lease.epoch || 1}`;
    }
    if (leaseBtn) {
      leaseBtn.textContent = lease.active ? 'Release Lease' : 'Acquire Lease';
    }
  }

  function renderConsoleLog(forceBottom = false) {
    const logEl = document.getElementById('cc-log-list');
    const metaEl = document.getElementById('cc-stream-meta');
    if (!logEl) return;

    const activeJobs = state.omni.activeJobs ? state.omni.activeJobs.size : 0;
    if (metaEl) {
      metaEl.textContent = activeJobs > 0
        ? `Streaming ${activeJobs} active turn(s) · Non-blocking SSE`
        : `${state.omni.messages.length} turns · Non-blocking SSE`;
    }

    if (!state.omni.messages.length) {
      const liveTxt = state.bridge.status === 'live'
        ? 'Connected to live Canopy daemon. Pick an agent on the left or run a stateless Sprig Harness turn below.'
        : 'Static preview mode. Start canopy_daemon.py on :8096 for live Sprig Harness streaming, or inspect the agent roster, Willow Multiplayer lease, and PandoR2 Memory tree here.';
      logEl.innerHTML = `
        <div class="cc-log-card">
          <div class="cc-log-head"><span>COPPICE CONSOLE · READY</span><span>Warden Verifier: ${state.runtime.wardenEnforce ? 'PASS/ENFORCE' : 'OFF'}</span></div>
          <div class="cc-log-body">${escHtml(liveTxt)}</div>
        </div>
      `;
      return;
    }

    const nearBot = forceBottom || (logEl.scrollHeight - logEl.scrollTop - logEl.clientHeight < 64);
    logEl.innerHTML = state.omni.messages.slice(-50).map(m => {
      const isUser = m.role === 'user';
      const who = isUser ? 'OPERATOR' : `SPRIG HARNESS · ${(m.harnessLabel || state.runtime.harness || 'auto').toUpperCase()}`;
      const wBadge = m.wardenTag
        ? (m.wardenTag.includes('on') ? '<span class="cc-badge warden-pass">Warden Verifier: PASS</span>' : '<span class="cc-badge warden-off">Warden Verifier: OFF</span>')
        : '';
      const bodyHtml = isUser ? escHtml(m.text || '') : renderSafeMarkdown(m.text || (m.streaming ? 'Streaming...' : ''));
      const cancelHtml = m.streaming && m.pendingJobId
        ? `<button type="button" class="cc-btn danger" data-cancel-job="${escHtml(m.pendingJobId)}">Stop</button>`
        : '';
      return `
        <article class="cc-log-card ${isUser ? 'user' : ''}">
          <div class="cc-log-head">
            <span>${escHtml(who)}${m.repo_name ? ' · ' + escHtml(m.repo_name) : ''}</span>
            <span>${wBadge}${cancelHtml}</span>
          </div>
          <div class="cc-log-body md-prose">${bodyHtml}</div>
        </article>
      `;
    }).join('');

    if (nearBot) {
      logEl.scrollTop = logEl.scrollHeight;
    }
  }

  function extractConsolePandoNodes(td) {
    if (!td || typeof td !== 'object') return [];
    const out = [];
    const seen = new Set();
    const pushNode = (nd, fallbackLvl = 0, fallbackIdx = 0) => {
      if (!nd || typeof nd !== 'object') return;
      const lvl = Number(nd.level ?? nd.depth ?? fallbackLvl);
      const idx = Number(nd.index ?? nd.id ?? fallbackIdx);
      const key = `${lvl}:${idx}`;
      if (seen.has(key)) return;
      seen.add(key);
      const rawText = String(nd.summary || nd.text || nd.preview || '').trim();
      const title = String(nd.title || nd.heading || (rawText ? rawText.split(/[.;\n]/)[0].slice(0, 72) : `L${lvl} Node #${idx}`));
      const span = nd.span != null
        ? (typeof nd.span === 'number' ? `${nd.span} leaves` : String(nd.span))
        : (nd.start != null && nd.end != null ? `#${nd.start}-${nd.end}` : (nd.day || 'summary'));
      out.push({
        key,
        level: lvl,
        index: idx,
        title,
        summary: rawText || 'Indexed PandoR2 memory summary node.',
        span,
        day: nd.day || ''
      });
    };

    if (Array.isArray(td.root_nodes)) {
      td.root_nodes.forEach((nd, i) => pushNode(nd, nd.level ?? 0, nd.index ?? i));
    }
    if (Array.isArray(td.frontier)) {
      td.frontier.forEach((nd, i) => pushNode(nd, nd.level ?? 0, nd.index ?? i));
    }
    if (Array.isArray(td.levels)) {
      for (const lv of td.levels) {
        const lvlNum = Number(lv.level ?? lv.depth ?? 0);
        const list = Array.isArray(lv.nodes) ? lv.nodes : [];
        list.forEach((nd, i) => pushNode(nd, lvlNum, i));
      }
    }
    if (td.nodes && typeof td.nodes === 'object' && !Array.isArray(td.nodes)) {
      Object.values(td.nodes).forEach((nd, i) => pushNode(nd, nd.level ?? 0, nd.index ?? i));
    }
    out.sort((a, b) => (b.level - a.level) || (b.index - a.index));
    return out;
  }

  async function ensureConsolePandoData() {
    if (state.pando.treeData && extractConsolePandoNodes(state.pando.treeData).length > 0) {
      renderConsolePando();
      return;
    }
    if (state.bridge.status === 'live') {
      try {
        if (!state.pando.branches.length) {
          await probePandoStatus(true);
        }
        const brList = state.pando.branches || [];
        const brNames = brList.map(b => (typeof b === 'string' ? b : (b.name || b.branch || ''))).filter(Boolean);
        let curBranch = state.pando.activeBranch || '';
        if (!curBranch || (brNames.length && !brNames.includes(curBranch))) {
          curBranch = brNames[0] || 'root';
          state.pando.activeBranch = curBranch;
        }
        if (state.pando.installed) {
          await loadPandoBranch(curBranch, false);
          if (extractConsolePandoNodes(state.pando.treeData).length > 0) {
            renderConsolePando();
            return;
          }
        }
      } catch (_) {}
    }
    if (!state.pando.demoData) {
      try {
        const res = await fetchWithTimeout('./pando-demo-tree.json', { cache: 'default' }, 3000);
        if (res.ok) {
          const demo = await res.json();
          if (demo) {
            state.pando.demoData = demo;
            const bMap = demo.branches && typeof demo.branches === 'object' ? demo.branches : {};
            const bNames = Object.keys(bMap);
            if (!state.pando.branches.length && bNames.length) {
              state.pando.branches = bNames.map(bn => ({ name: bn, count: (bMap[bn] && bMap[bn].count) || 0 }));
            }
            const pick = bMap[state.pando.activeBranch] || bMap.main || (bNames.length ? bMap[bNames[0]] : null);
            if (pick) {
              state.pando.activeBranch = pick.branch || bNames[0] || 'main';
              state.pando.treeData = pick;
            }
          }
        }
      } catch (_) {}
    } else if (!state.pando.treeData) {
      const bMap = state.pando.demoData.branches || {};
      const pick = bMap[state.pando.activeBranch] || bMap.main || Object.values(bMap)[0];
      if (pick) state.pando.treeData = pick;
    }
    renderConsolePando();
  }

  function renderConsolePando() {
    const treeEl = document.getElementById('cc-pando-tree');
    const detailEl = document.getElementById('cc-pando-detail');
    const branchSel = document.getElementById('cc-pando-branch');
    const metaEl = document.getElementById('cc-pando-meta');
    if (!treeEl) return;

    const branches = state.pando.branches && state.pando.branches.length
      ? state.pando.branches
      : [{ name: state.pando.activeBranch || 'main' }];
    if (branchSel) {
      const cur = state.pando.activeBranch || 'main';
      branchSel.innerHTML = branches.map(b => {
        const bn = typeof b === 'string' ? b : (b.name || b.branch || 'main');
        return `<option value="${escHtml(bn)}" ${bn === cur ? 'selected' : ''}>${escHtml(bn)}</option>`;
      }).join('');
    }

    const td = state.pando.treeData;
    const nodes = extractConsolePandoNodes(td);
    const depthSetting = Number(state.console.pandoDepth ?? 1);
    const sq = (state.console.pandoSearch || '').trim().toLowerCase();
    const limitByDepth = [8, 18, 28, 40][Math.min(3, Math.max(0, depthSetting))] || 18;
    let visible = sq
      ? nodes.filter(n => `${n.title} ${n.summary} L${n.level}`.toLowerCase().includes(sq))
      : nodes.slice(0, limitByDepth);
    if (!visible.length && nodes.length) visible = nodes.slice(0, limitByDepth);

    if (metaEl) {
      metaEl.textContent = `${nodes.length} nodes · Depth L${depthSetting}`;
    }

    if (!visible.length) {
      treeEl.innerHTML = '<div class="cc-pando-node"><strong>PandoR2 Memory Ready</strong><span>Select a branch to browse O(log N) summaries.</span></div>';
      return;
    }

    if (!state.console.pandoSelectedKey || !visible.some(n => n.key === state.console.pandoSelectedKey)) {
      state.console.pandoSelectedKey = visible[0].key;
    }

    treeEl.innerHTML = visible.slice(0, 32).map(n => {
      const isSel = state.console.pandoSelectedKey === n.key;
      return `
        <button type="button" class="cc-pando-node ${isSel ? 'selected' : ''}" data-cc-pando-key="${escHtml(n.key)}">
          <div>
            <span>L${n.level} · #${n.index}</span>
            <span>${escHtml(String(n.span || 'summary'))}</span>
          </div>
          <div>${escHtml(String(n.title).slice(0, 96))}</div>
          <div>${escHtml(String(n.summary).slice(0, 130))}</div>
        </button>
      `;
    }).join('');

    const sel = visible.find(n => n.key === state.console.pandoSelectedKey) || visible[0];
    if (detailEl && sel) {
      detailEl.innerHTML = `<div>PandoR2 L${sel.level} · #${sel.index} · ${escHtml(state.pando.activeBranch || 'main')} (${escHtml(sel.span)})</div><div>${escHtml(sel.summary)}</div>`;
    }
  }

  function syncConsoleHeaderAndControls() {
    const dot = document.getElementById('cc-daemon-dot');
    const lbl = document.getElementById('cc-daemon-label');
    if (dot) dot.classList.toggle('live', state.bridge.status === 'live');
    if (lbl) lbl.textContent = state.bridge.status === 'live' ? 'Live Daemon :8096' : 'Static Preview';

    const hSel = document.getElementById('cc-harness-select');
    if (hSel) {
      const opts = (state.runtime.harnesses && state.runtime.harnesses.length)
        ? state.runtime.harnesses
        : [{ id: 'sprig', label: 'Sprig Harness', available: true }, ];
      const cur = state.runtime.harness || 'auto';
      hSel.innerHTML = `<option value="auto" ${cur === 'auto' ? 'selected' : ''}>Sprig Harness (auto)</option>` +
        opts.map(h => `<option value="${escHtml(h.id)}" ${cur === h.id ? 'selected' : ''}>${escHtml(h.label || h.id)}</option>`).join('');
    }

    const wBtn = document.getElementById('cc-warden-btn');
    if (wBtn) {
      wBtn.textContent = state.runtime.wardenEnforce ? 'Warden Verifier: PASS' : 'Warden Verifier: OFF';
      wBtn.classList.toggle('primary', !!state.runtime.wardenEnforce);
    }

    const tgtChip = document.getElementById('cc-target-chip');
    if (tgtChip) {
      const agents = collectConsoleAgents();
      const sel = agents.find(a => a.id === state.console.selectedAgentId);
      tgtChip.textContent = sel ? `Target: ${sel.name}` : 'Target: Floor Steward';
    }
  }

  function renderCoppiceConsole() {
    syncConsoleHeaderAndControls();
    renderConsoleAgents();
    renderConsoleWillow();
    renderConsoleLog(false);
    renderConsolePando();
  }

  async function submitConsoleComposer() {
    const ta = document.getElementById('cc-composer-input');
    const text = (ta ? ta.value : '').trim();
    if (!text) return;
    if (ta) ta.value = '';
    const omniInp = document.getElementById('omni-input');
    if (omniInp) omniInp.value = text;
    await submitOmnibarInput(false);
    renderConsoleLog(true);
  }

  // Wire Top-Bar Mode & Background Toggles + Coppice Console Controls
  document.querySelectorAll('.mode-switch-btn[data-app-mode]').forEach(btn => {
    btn.addEventListener('click', () => setAppMode(btn.dataset.appMode, true));
  });

  document.querySelectorAll('#bg-theme-toggle .bg-theme-btn').forEach(btn => {
    btn.addEventListener('click', () => setBgTheme(btn.dataset.bgTheme, true));
  });

  document.querySelectorAll('#cc-mobile-tabs .cc-mobile-tab').forEach(btn => {
    btn.addEventListener('click', () => setConsoleMobileTab(btn.dataset.ccTab));
  });

  const ccAgentFilter = document.getElementById('cc-agent-filter');
  if (ccAgentFilter) {
    ccAgentFilter.addEventListener('input', (ev) => {
      state.console.filter = ev.target.value;
      renderConsoleAgents();
    });
  }

  const ccAgentsList = document.getElementById('cc-agents-list');
  if (ccAgentsList) {
    ccAgentsList.addEventListener('click', (ev) => {
      const row = ev.target.closest('[data-cc-agent]');
      if (!row) return;
      state.console.selectedAgentId = row.dataset.ccAgent;
      const agents = collectConsoleAgents();
      const sel = agents.find(a => a.id === state.console.selectedAgentId);
      if (sel && sel.entry) {
        state.selectedEntry = sel.entry;
        state.omni.pinnedEntry = sel.entry;
      }
      if (sel && sel.branch) {
        state.pando.activeBranch = sel.branch;
      }
      renderCoppiceConsole();
      if (window.innerWidth <= 960) setConsoleMobileTab('stream');
    });
  }

  const ccLeaseBtn = document.getElementById('cc-lease-btn');
  if (ccLeaseBtn) ccLeaseBtn.addEventListener('click', () => void toggleWillowLease());

  const ccHarnessSel = document.getElementById('cc-harness-select');
  if (ccHarnessSel) {
    ccHarnessSel.addEventListener('change', (ev) => {
      setSelectedHarness(ev.target.value);
      renderCoppiceConsole();
    });
  }

  const ccWardenBtn = document.getElementById('cc-warden-btn');
  if (ccWardenBtn) {
    ccWardenBtn.addEventListener('click', () => {
      toggleWardenPolicy(!state.runtime.wardenEnforce);
      renderCoppiceConsole();
    });
  }

  const ccClearLogBtn = document.getElementById('cc-clear-log-btn');
  if (ccClearLogBtn) {
    ccClearLogBtn.addEventListener('click', () => {
      state.omni.messages = [];
      renderOmniThread();
      renderConsoleLog(false);
    });
  }

  const ccSendBtn = document.getElementById('cc-send-btn');
  if (ccSendBtn) ccSendBtn.addEventListener('click', () => void submitConsoleComposer());

  const ccComposerInput = document.getElementById('cc-composer-input');
  if (ccComposerInput) {
    ccComposerInput.addEventListener('keydown', (ev) => {
      if ((ev.ctrlKey || ev.metaKey) && ev.key === 'Enter') {
        ev.preventDefault();
        void submitConsoleComposer();
      }
    });
  }

  const ccLogList = document.getElementById('cc-log-list');
  if (ccLogList) {
    ccLogList.addEventListener('click', (ev) => {
      const stopBtn = ev.target.closest('[data-cancel-job]');
      if (stopBtn && typeof cancelChatJob === 'function') {
        void cancelChatJob(stopBtn.dataset.cancelJob);
      }
    });
  }

  const ccPandoBranch = document.getElementById('cc-pando-branch');
  if (ccPandoBranch) {
    ccPandoBranch.addEventListener('change', async (ev) => {
      state.pando.activeBranch = ev.target.value;
      if (state.bridge.status === 'live' && state.pando.installed) {
        await loadPandoBranch(state.pando.activeBranch, false);
      }
      renderConsolePando();
    });
  }

  const ccPandoDepth = document.getElementById('cc-pando-depth');
  if (ccPandoDepth) {
    ccPandoDepth.addEventListener('change', (ev) => {
      state.console.pandoDepth = Number(ev.target.value) || 1;
      renderConsolePando();
    });
  }

  const ccPandoSearch = document.getElementById('cc-pando-search');
  if (ccPandoSearch) {
    ccPandoSearch.addEventListener('input', (ev) => {
      state.console.pandoSearch = ev.target.value;
      renderConsolePando();
    });
  }

  const ccPandoTree = document.getElementById('cc-pando-tree');
  if (ccPandoTree) {
    ccPandoTree.addEventListener('click', (ev) => {
      const nodeBtn = ev.target.closest('[data-cc-pando-key]');
      if (!nodeBtn) return;
      state.console.pandoSelectedKey = nodeBtn.dataset.ccPandoKey;
      renderConsolePando();
    });
  }

  const ccThemeToggle = document.getElementById('cc-theme-toggle');
  if (ccThemeToggle) {
    ccThemeToggle.addEventListener('click', () => {
      setTimeMode(state.timeMode === 'night' ? 'day' : 'night');
    });
  }

  const ccRefreshBtn = document.getElementById('cc-refresh-btn');
  if (ccRefreshBtn) {
    ccRefreshBtn.addEventListener('click', () => {
      void fetchWillowRoom();
      void fetchStatelessLeads().then(() => renderCoppiceConsole());
      void ensureConsolePandoData();
      renderCoppiceConsole();
    });
  }

  // Clean QA & Automation Hook (v5 + v6 + v7 + v8 + v8.5 compatible)
  window.__CANOPY_V5__ = {
    getState: () => ({
      version: '8.5.0',
      entriesCount: state.allEntries.length,
      visibleEntriesCount: state.entries.length,
      leadsCount: state.leadEntries.length,
      viewMode: state.viewMode,
      appMode: state.appMode,
      bgTheme: state.bgTheme,
      rafActive: state.perf.rafActive,
      idleMode: state.perf.idleMode,
      framesRendered: state.perf.framesRendered,
      groundBakes: state.perf.groundBakes,
      lastFrameMs: state.perf.lastFrameMs,
      willowLeaseActive: !!(state.willow.lease && state.willow.lease.active),
      willowLeaseEpoch: Number((state.willow.lease && state.willow.lease.epoch) || 1),
      activeSkinId: state.activeSkinId,
      activeLens: state.activeLens,
      altMode: state.altMode,
      showParcels: state.showParcels,
      quartersCount: state.quarters.length,
      spritesLoaded: state.spritesLoaded,
      spritesTotal: state.spritesTotal,
      terrainLoaded: state.terrainLoaded,
      terrainTotal: state.terrainTotal,
      treeSpritesLoaded: state.treeSpritesLoaded,
      treeSpritesTotal: TREE_SPRITE_FILES.length,
      biomeSpritesLoaded: state.biomeSpritesLoaded,
      biomeSpritesTotal: BIOME_SPRITE_FILES.length,
      biomeStats: state.biomeStats,
      autumnLeavesCount: state.autumnLeaves.length,
      zoom: state.zoom,
      timeMode: state.timeMode,
      worldSource: state.worldSource,
      bridgeStatus: state.bridge.status,
      selectedId: state.selectedEntry ? state.selectedEntry.id : null,
      activeTab: state.activeTab,
      wiringModalOpen: state.bridge.modalOpen,
      skinModalOpen: state.skinModalOpen,
      terminalOpen: state.terminal.open,
      omniThreadOpen: state.omni.threadOpen,
      omniMessagesCount: state.omni.messages.length,
      omniLoopMode: state.omni.loopMode,
      omniMicState: state.omni.micState,
      omniSpeaking: state.omni.speaking,
      omniActiveJobId: state.omni.activeJobId,
      omniActiveJobsCount: state.omni.activeJobs.size,
      omniActiveJobIds: Array.from(state.omni.activeJobs.keys()),
      omniGestureHudOpen: state.omni.gestureHudOpen,
      pandoInstalled: state.pando.installed,
      pandoMode: state.pando.mode,
      pandoBranch: state.pando.activeBranch,
      pandoViewMode: state.pando.viewMode,
      pandoBranchesCount: state.pando.branches.length,
      harness: state.runtime.harness,
      wardenEnforce: state.runtime.wardenEnforce,
      harnessesCount: state.runtime.harnesses.length,
      swRegistered: state.swRegistered
    }),
    setBgTheme: (theme) => setBgTheme(theme, true),
    setAppMode: (mode) => setAppMode(mode, true),
    setConsoleTab: (tab) => setConsoleMobileTab(tab),
    toggleWillowLease: () => toggleWillowLease(),
    setViewMode: (mode) => setViewMode(mode, true),
    setSkin: (skinId) => switchSkin(skinId, true),
    openSkinModal: () => openSkinModal(),
    closeSkinModal: () => closeSkinModal(),
    setLens: (lens) => setActiveLens(lens),
    openMemoryBranch: (branch) => openMemoryLensForBranch(branch),
    setHarness: (id) => setSelectedHarness(id),
    setWarden: (val) => toggleWardenPolicy(Boolean(val)),
    setAltMode: (val) => toggleAltMode(val),
    snapGroup: (idx) => snapToControlGroup(idx),
    submitOmni: (txt, spoken = false) => {
      const inp = document.getElementById('omni-input');
      if (inp) inp.value = txt;
      return submitOmnibarInput(spoken);
    },
    renderSafeMarkdown: (txt) => renderSafeMarkdown(txt),
    stripMarkdownForSpeech: (txt) => stripMarkdownForSpeech(txt),
    cleanVoiceTranscript: (txt) => cleanVoiceTranscript(txt),
    speakMessageById: (msgId) => speakMessageById(msgId),
    setTtsVoice: (v) => setTtsVoice(v),
    setTtsSpeed: (s) => setTtsSpeed(s),
    setOmniThreadOpen: (open) => setOmniThreadOpen(open),
    openTerminal: (query = null) => openTerminalOverlay(query ? findEntryByQuery(query) : state.selectedEntry),
    closeTerminal: (glide = false) => closeTerminalOverlay(glide),
    getSelectedScreenPos: () => {
      if (!state.selectedEntry) return null;
      const p = isoToWorld(state.selectedEntry.gx, state.selectedEntry.gy, state.selectedEntry.elevation || 0);
      return worldToScreen(p.x, p.y - 16);
    },
    snapCamera: () => {
      state.camX = state.targetCamX;
      state.camY = state.targetCamY;
      state.zoom = state.targetZoom;
      state.cameraAnimating = false;
      updateZoomReadout();
    },
    openProject: (query, tab = 'overview') => {
      const e = findEntryByQuery(query) || state.entries[0];
      if (e) openBuildingInspector(e, true, tab);
      return !!e;
    },
    setTab: (tab) => setInspectorTab(tab),
    openWiring: (layerId = null) => openWiringModal(layerId),
    closeWiring: () => closeWiringModal(),
    setTimeMode: (mode) => {
      setTimeMode(mode);
      state.timeBlend = 1.0;
    },
    fit: (q = 'ALL') => fitCameraTo(q, true)
  };
  window.__CANOPY_V6__ = window.__CANOPY_V5__;
  window.__CANOPY_V7__ = window.__CANOPY_V5__;
  window.__CANOPY_V8__ = window.__CANOPY_V5__;
  window.__CANOPY_V85__ = window.__CANOPY_V5__;
  window.canopyVillage = {
    getState: () => ({
      skinId: state.activeSkinId,
      skinLabel: state.activeSkinId === 'kyoto-garden' ? 'Kyoto' : 'Villa',
      timeMode: state.timeMode,
      bridgeStatus: state.bridge.status,
      authRequired: !!state.bridge.authRequired,
      entriesCount: state.entries.length,
      spritesLoaded: state.spritesLoaded,
      terrainLoaded: state.terrainLoaded,
      zoom: state.zoom
    }),
    toggleSkin: async () => {
      const next = state.activeSkinId === 'kyoto-garden' ? 'mediterranean-martian' : 'kyoto-garden';
      await switchSkin(next, true);
      window.dispatchEvent(new CustomEvent('canopy:village-changed', { detail: window.canopyVillage.getState() }));
      return window.canopyVillage.getState();
    },
    setSkin: async (skinId) => {
      await switchSkin(skinId, true);
      window.dispatchEvent(new CustomEvent('canopy:village-changed', { detail: window.canopyVillage.getState() }));
      return window.canopyVillage.getState();
    },
    cycleTime: () => {
      const order = ['day', 'golden', 'night'];
      const idx = order.indexOf(state.timeMode);
      const next = order[(idx + 1) % order.length];
      setTimeMode(next);
      state.timeBlend = 1.0;
      document.body.classList.toggle('cv-night', next === 'night');
      window.dispatchEvent(new CustomEvent('canopy:village-changed', { detail: window.canopyVillage.getState() }));
      return next;
    },
    setTime: (mode) => {
      setTimeMode(mode);
      state.timeBlend = 1.0;
      document.body.classList.toggle('cv-night', mode === 'night');
      window.dispatchEvent(new CustomEvent('canopy:village-changed', { detail: window.canopyVillage.getState() }));
    },
    fit: () => fitCameraTo('ALL', true),
    zoomIn: () => {
      state.targetZoom = Math.min(MAX_ZOOM, state.targetZoom * 1.22);
      state.cameraAnimating = true;
      markCanvasDirty('zoom');
      scheduleCanvasFrame();
    },
    zoomOut: () => {
      state.targetZoom = Math.max(MIN_ZOOM, state.targetZoom / 1.22);
      state.cameraAnimating = true;
      markCanvasDirty('zoom');
      scheduleCanvasFrame();
    },
    focusRepo: (query) => {
      const e = findEntryByQuery(query);
      if (e) {
        state.selectedEntry = e;
        flyToGrid(e.gx, e.gy, e.elevation || 0, Math.max(state.zoom, 1.08), true);
        return true;
      }
      return false;
    }
  };

  // Boot! Detect ?view=console synchronously before first paint so ZERO map frames ever render in Console mode.
  (function detectInitialAppMode() {
    try {
      const p = new URLSearchParams(location.search);
      const vp = (p.get('view') || p.get('mode') || p.get('lens') || '').trim().toLowerCase();
      if (vp === 'console' || vp === 'coppice') {
        state.appMode = 'console';
        document.body.classList.add('mode-console');
        syncAppModeButtons();
      }
    } catch (_) {}
  })();
  if (state.appMode !== 'console') {
    resizeCanvas();
  }
  initData();
})();
