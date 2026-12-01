/* Canopy Stream-First Client Controller
 * Zero external frameworks, strict CSP (no eval, no inline handlers), works online & in Sandbox mode.
 */
(function () {
  'use strict';

  const state = {
    meta: null,
    items: [],
    headSeq: 0,
    selectedItemId: null,
    selectedRepoId: null,
    filterType: 'all', // all | priority | status | room | repo
    filterValue: '',
    searchQuery: '',
    workTab: 'focus', // focus | floor | swarm
    mobilePane: 'feed', // feed | focus | floor | swarm
    pendingAttachments: [],
    notes: [],
    swarm: null,
    talkBack: false,
    isListening: false,
    theme: 'light',
    ws: null,
    es: null,
    audioEl: null,
    floor: null,
    pandoInspectNode: null,
  };

  const $ = (sel) => document.querySelector(sel);
  const $$ = (sel) => Array.from(document.querySelectorAll(sel));

  function showToast(msg) {
    const el = $('#toast');
    if (!el) return;
    el.textContent = msg;
    el.hidden = false;
    clearTimeout(showToast._timer);
    showToast._timer = setTimeout(() => {
      el.hidden = true;
    }, 2800);
  }

  function formatRelTime(iso) {
    if (!iso) return '';
    const diff = Math.max(0, Math.floor((Date.now() - Date.parse(iso)) / 1000));
    if (Number.isNaN(diff)) return '';
    if (diff < 60) return 'now';
    if (diff < 3600) return `${Math.floor(diff / 60)}m`;
    if (diff < 86400) return `${Math.floor(diff / 3600)}h`;
    return `${Math.floor(diff / 86400)}d`;
  }

  function escapeHtml(str) {
    return String(str || '')
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;');
  }

  function renderProse(mdText) {
    const lines = String(mdText || '').split('\n');
    const html = [];
    let inCode = false;
    let codeBuf = [];
    let inList = false;

    const flushList = () => {
      if (inList) {
        html.push('</ul>');
        inList = false;
      }
    };

    const inlineFormat = (txt) =>
      escapeHtml(txt)
        .replace(/`([^`]+)`/g, '<code>$1</code>')
        .replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');

    for (const raw of lines) {
      const trimmed = raw.trim();
      if (trimmed.startsWith('```')) {
        flushList();
        if (!inCode) {
          inCode = true;
          codeBuf = [];
        } else {
          html.push(`<pre><code>${escapeHtml(codeBuf.join('\n'))}</code></pre>`);
          inCode = false;
        }
        continue;
      }
      if (inCode) {
        codeBuf.push(raw);
        continue;
      }
      if (trimmed.startsWith('- ') || trimmed.startsWith('* ')) {
        if (!inList) {
          html.push('<ul>');
          inList = true;
        }
        html.push(`<li>${inlineFormat(trimmed.slice(2))}</li>`);
        continue;
      }
      flushList();
      if (trimmed) {
        html.push(`<p>${inlineFormat(trimmed)}</p>`);
      }
    }
    flushList();
    if (inCode && codeBuf.length) {
      html.push(`<pre><code>${escapeHtml(codeBuf.join('\n'))}</code></pre>`);
    }
    return html.join('');
  }

  async function apiGet(path) {
    const res = await window.canopyAuth.fetch(path, { headers: { Accept: 'application/json' } });
    if (res.status === 401) throw new Error(window.canopyAuth.unauthorized);
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    return res.json();
  }

  async function apiPostRaw(path, body) {
    const res = await window.canopyAuth.fetch(path, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
      body: JSON.stringify(body || {}),
    });
    let data = {};
    try {
      data = await res.json();
    } catch (_) {}
    return { ok: res.ok, status: res.status, data };
  }

  async function apiPost(path, body) {
    const { ok, status, data } = await apiPostRaw(path, body);
    if (!ok) throw new Error((data.error && data.error.message) || data.error || `HTTP ${status}`);
    return data;
  }

  const WIRE_DEFAULTS = {
    gemini: { model: 'gemini-4-neon', baseUrl: '' },
    anthropic: { model: 'claude-sonnet', baseUrl: '' },
    openai: { model: 'gpt-5-codex', baseUrl: '' },
    local: { model: 'gemma4:e4b', baseUrl: 'http://127.0.0.1:11434/v1' },
    'claude-code': { model: 'claude-sonnet', baseUrl: '' },
  };

  function ensurePandoImportControls() {
    const pandoEl = $('#pando-tree-list');
    if (!pandoEl || $('#pando-import-wrap')) return;
    const wrap = document.createElement('div');
    wrap.id = 'pando-import-wrap';
    wrap.className = 'sandbox-action-row';
    wrap.innerHTML = `
      <button type="button" id="btn-pando-import-toggle" class="text-action">+ Import Transcript</button>
      <form id="pando-import-form" class="swarm-post-form" hidden>
        <select id="pando-import-source" class="inline-select" aria-label="Import source format">
          <option value="jsonl">jsonl</option>
          <option value="claude">claude</option>
        </select>
        <input id="pando-import-path" type="text" placeholder="File or folder in the workspace" autocomplete="off">
        <button type="submit" class="secondary-btn">Import</button>
      </form>
    `;
    pandoEl.insertAdjacentElement('afterend', wrap);

    const toggleBtn = $('#btn-pando-import-toggle');
    const form = $('#pando-import-form');
    if (toggleBtn && form) {
      toggleBtn.addEventListener('click', () => {
        form.hidden = !form.hidden;
        if (!form.hidden) {
          const inp = $('#pando-import-path');
          if (inp) inp.focus();
        }
      });
      form.addEventListener('submit', async (ev) => {
        ev.preventDefault();
        const src = ($('#pando-import-source') && $('#pando-import-source').value) || 'jsonl';
        const pathVal = (($('#pando-import-path') && $('#pando-import-path').value) || '').trim();
        if (!pathVal) {
          showToast('Enter a transcript file or directory path to import.');
          return;
        }
        try {
          const res = await apiPost('/api/v1/pando/import', { from: src, dir: pathVal });
          form.hidden = true;
          if ($('#pando-import-path')) $('#pando-import-path').value = '';
          await refreshAll();
          showToast(`Imported ${res.imported || 0} messages`);
        } catch (err) {
          showToast(`Pando import failed: ${err.message}`);
        }
      });
    }
  }

  // The brief is made to be read aloud, so it opens with the title. The row
  // shows the title already.
  function rowExcerpt(it) {
    const text = it.spoken_brief || it.body || '';
    const title = (it.title || '').replace(/\*\*|`/g, '').replace(/[.!?]$/, '');
    return title && text.toLowerCase().startsWith(title.toLowerCase())
      ? text.slice(title.length).replace(/^[.!?]?\s*/, '')
      : text;
  }

  // The header has no room for the search field on a narrow screen.
  function placeSearch() {
    const narrow = window.matchMedia('(max-width: 960px)');
    const field = $('#stream-search').closest('.search-field');
    const place = () => {
      if (narrow.matches) $('.stream-pane .pane-header').insertAdjacentElement('afterend', field);
      else $('.masthead-center').append(field);
    };
    narrow.addEventListener('change', place);
    place();
  }

  function ensureSwarmSpawnControls() {
    const tbl = $('#workers-table');
    if (!tbl || $('#swarm-spawn-form')) return;
    const form = document.createElement('form');
    form.id = 'swarm-spawn-form';
    form.className = 'swarm-post-form';
    form.innerHTML = `
      <input id="swarm-spawn-name" type="text" placeholder="worker name" aria-label="Worker name" autocomplete="off">
      <select id="swarm-spawn-wire" class="inline-select" aria-label="Worker wire">
        <option value="gemini">gemini (Neon)</option>
        <option value="anthropic">anthropic (Claude)</option>
        <option value="openai">openai (Codex)</option>
        <option value="local">local (Ollama)</option>
        <option value="claude-code">claude-code</option>
      </select>
      <input id="swarm-spawn-model" type="text" value="gemini-4-neon" placeholder="model" aria-label="Worker model" autocomplete="off">
      <input id="swarm-spawn-brief" type="text" placeholder="Worker brief..." aria-label="Worker brief" autocomplete="off">
      <button type="submit" class="primary-btn">Spawn</button>
    `;
    tbl.insertAdjacentElement('beforebegin', form);

    const wireSel = $('#swarm-spawn-wire');
    const modelInp = $('#swarm-spawn-model');
    if (wireSel && modelInp) {
      wireSel.addEventListener('change', () => {
        const preset = WIRE_DEFAULTS[wireSel.value];
        if (preset) modelInp.value = preset.model;
      });
    }

    form.addEventListener('submit', async (ev) => {
      ev.preventDefault();
      const nameVal = (($('#swarm-spawn-name') && $('#swarm-spawn-name').value) || '').trim() || `worker-${Date.now() % 1000}`;
      const wireVal = (wireSel && wireSel.value) || 'gemini';
      const preset = WIRE_DEFAULTS[wireVal] || { model: 'gemini-4-neon', baseUrl: '' };
      const modelVal = (modelInp && modelInp.value.trim()) || preset.model;
      const briefVal = (($('#swarm-spawn-brief') && $('#swarm-spawn-brief').value) || '').trim() || 'Inspect workspace status and report back.';
      const payload = {
        action: 'spawn',
        name: nameVal,
        wire: wireVal,
        model: modelVal,
        base_url: preset.baseUrl,
        repo: activeRepoForComposer(),
        brief: briefVal,
      };
      const { ok, data } = await apiPostRaw('/api/v1/swarm', payload);
      if (data && data.swarm) state.swarm = data.swarm;
      if ($('#swarm-spawn-brief')) $('#swarm-spawn-brief').value = '';
      await refreshAll();
      if (!ok) {
        const code = (data.error && data.error.code) || 'spawn_error';
        const msg = (data.error && data.error.message) || 'Worker spawn failed.';
        showToast(`[${code}] ${msg}`);
      } else {
        showToast(`Spawned ${nameVal} on ${wireVal} (${modelVal})`);
      }
    });
  }

  /* ---------- Theme & Lighting ---------- */
  function applyTheme(theme) {
    state.theme = theme === 'dark' ? 'dark' : 'light';
    document.documentElement.setAttribute('data-theme', state.theme);
    const metaTheme = $('meta[name="theme-color"]');
    if (metaTheme) metaTheme.setAttribute('content', state.theme === 'dark' ? '#13161a' : '#f7f4ee');
    const lbl = $('#theme-label');
    if (lbl) lbl.textContent = state.theme === 'dark' ? 'Light' : 'Dark';
    try {
      localStorage.setItem('canopy_theme', state.theme);
    } catch (_) {}
    if (state.floor) {
      const targetLight = state.theme === 'dark' ? 'night' : 'golden';
      state.floor.setLighting(targetLight);
      syncFloorLightButtons(targetLight);
    }
  }

  function syncFloorLightButtons(mode) {
    $$('[data-floor-light]').forEach((b) => {
      b.classList.toggle('is-active', b.getAttribute('data-floor-light') === mode);
    });
  }

  /* ---------- Read-Aloud TTS (Local Kokoro Proxy -> Web Speech Fallback) ---------- */
  function stopSpeech() {
    if (state.audioEl) {
      try {
        state.audioEl.pause();
        state.audioEl.currentTime = 0;
      } catch (_) {}
      state.audioEl = null;
    }
    if ('speechSynthesis' in window) {
      try {
        window.speechSynthesis.cancel();
      } catch (_) {}
    }
    const stopBtn = $('#btn-stop-speech');
    if (stopBtn) stopBtn.hidden = true;
  }

  async function speakText(text) {
    const spoken = String(text || '').trim();
    if (!spoken) return;
    stopSpeech();
    const stopBtn = $('#btn-stop-speech');
    if (stopBtn) stopBtn.hidden = false;

    try {
      const res = await window.canopyAuth.fetch('/api/voice/tts', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ text: spoken }),
      });
      if (res.ok && (res.headers.get('Content-Type') || '').includes('audio/')) {
        const blob = await res.blob();
        const url = URL.createObjectURL(blob);
        const audio = new Audio(url);
        state.audioEl = audio;
        audio.onended = () => {
          URL.revokeObjectURL(url);
          if (stopBtn) stopBtn.hidden = true;
        };
        audio.onerror = () => {
          URL.revokeObjectURL(url);
          if (stopBtn) stopBtn.hidden = true;
        };
        await audio.play();
        return;
      }
    } catch (_) {
      // Fall through cleanly to browser Web Speech API
    }

    if ('speechSynthesis' in window) {
      const utt = new SpeechSynthesisUtterance(spoken);
      utt.rate = 1.03;
      utt.onend = () => {
        if (stopBtn) stopBtn.hidden = true;
      };
      utt.onerror = () => {
        if (stopBtn) stopBtn.hidden = true;
      };
      window.speechSynthesis.speak(utt);
    } else {
      showToast('Read aloud unavailable in this browser.');
      if (stopBtn) stopBtn.hidden = true;
    }
  }

  /* ---------- Voice Talk-Back Mic Input ---------- */
  let activeRecognition = null;
  function toggleMicInput() {
    const btn = $('#btn-mic');
    if (state.isListening) {
      state.isListening = false;
      if (btn) btn.setAttribute('aria-pressed', 'false');
      if (activeRecognition) {
        try {
          activeRecognition.stop();
        } catch (_) {}
        activeRecognition = null;
      }
      return;
    }

    const SpeechRec = window.SpeechRecognition || window.webkitSpeechRecognition;
    if (!SpeechRec) {
      showToast('Voice input uses browser SpeechRecognition or local voice daemon.');
      return;
    }

    const rec = new SpeechRec();
    rec.lang = 'en-US';
    rec.interimResults = true;
    rec.continuous = false;
    activeRecognition = rec;
    state.isListening = true;
    if (btn) btn.setAttribute('aria-pressed', 'true');
    showToast('Listening…');

    rec.onresult = (ev) => {
      let transcript = '';
      for (let i = 0; i < ev.results.length; i++) {
        transcript += ev.results[i][0].transcript;
      }
      const input = $('#composer-input');
      if (input) input.value = transcript.trim();
    };
    rec.onerror = () => {
      state.isListening = false;
      if (btn) btn.setAttribute('aria-pressed', 'false');
    };
    rec.onend = () => {
      state.isListening = false;
      if (btn) btn.setAttribute('aria-pressed', 'false');
      activeRecognition = null;
    };
    rec.start();
  }

  /* ---------- Multimodal Clipboard Paste, Drag-Drop & File Attach ---------- */
  function fileToDataUrl(file) {
    return new Promise((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(String(reader.result || ''));
      reader.onerror = () => reject(new Error('Failed to read file'));
      reader.readAsDataURL(file);
    });
  }

  async function attachFile(file) {
    if (!file) return;
    const mime = (file.type || 'image/png').toLowerCase();
    const fname = file.name || (mime.startsWith('audio/') ? 'voice-clip.wav' : 'clipboard.png');
    try {
      const dataUrl = await fileToDataUrl(file);
      const uploaded = await apiPost('/api/v1/multimodal', {
        mime_type: mime,
        data_b64: dataUrl,
        filename: fname,
        room: activeRoomForComposer(),
        repo: activeRepoForComposer(),
        dispatch: false,
      });
      state.pendingAttachments.push({
        id: uploaded.attachment.id,
        filename: uploaded.attachment.filename,
        mime_type: uploaded.attachment.mime_type,
        size_bytes: uploaded.attachment.size_bytes,
        preview_url: uploaded.preview_url,
      });
      renderAttachmentStrip();
      showToast(`Attached ${uploaded.attachment.filename}`);
    } catch (err) {
      showToast(`Attachment failed: ${err.message}`);
    }
  }

  function renderAttachmentStrip() {
    const strip = $('#attachment-strip');
    if (!strip) return;
    if (state.pendingAttachments.length === 0) {
      strip.hidden = true;
      strip.innerHTML = '';
      return;
    }
    strip.hidden = false;
    strip.innerHTML = state.pendingAttachments
      .map((a, idx) => {
        const isImg = String(a.mime_type || '').startsWith('image/');
        const media = isImg ? `<img src="${escapeHtml(a.preview_url)}" alt="${escapeHtml(a.filename)}">` : '';
        return `
          <div class="att-chip">
            ${media}
            <span>${escapeHtml(a.filename)}</span>
            <button type="button" class="att-remove" data-remove-att="${idx}" aria-label="Remove attachment">&times;</button>
          </div>
        `;
      })
      .join('');
  }

  /* ---------- Filtering & Rendering ---------- */
  function activeRoomForComposer() {
    if (state.filterType === 'room' && state.filterValue) return state.filterValue;
    return '#main';
  }

  function activeRepoForComposer() {
    const sel = $('#composer-repo');
    if (sel && sel.value) return sel.value;
    if (state.filterType === 'repo' && state.filterValue) return state.filterValue;
    return 'openDaisugi';
  }

  function getFilteredItems() {
    const q = state.searchQuery.trim().toLowerCase();
    return state.items
      .filter((it) => {
        if (state.filterType === 'status' && state.filterValue === 'archived') {
          if (it.status !== 'archived' && it.status !== 'denied') return false;
        } else {
          if (it.status === 'archived') return false;
        }
        if (state.filterType === 'priority' && it.priority !== state.filterValue) return false;
        if (state.filterType === 'room' && it.room !== state.filterValue) return false;
        if (state.filterType === 'repo' && it.repo.toLowerCase() !== state.filterValue.toLowerCase()) return false;
        if (q) {
          const hay = `${it.title} ${it.body} ${it.repo} ${it.room} ${it.author}`.toLowerCase();
          if (!hay.includes(q)) return false;
        }
        return true;
      })
      .slice()
      .sort((a, b) => {
        const aUrg = a.priority === 'P0' && a.status === 'unread' ? 1 : 0;
        const bUrg = b.priority === 'P0' && b.status === 'unread' ? 1 : 0;
        if (aUrg !== bUrg) return bUrg - aUrg;
        return b.seq - a.seq;
      });
  }

  function renderRail() {
    const meta = state.meta;
    if (!meta) return;

    // Mode pill in masthead
    const modeDot = $('#mode-dot');
    const modeLabel = $('#mode-label');
    if (modeDot) modeDot.classList.toggle('is-live', !meta.dry_run);
    if (modeLabel) modeLabel.textContent = meta.dry_run ? 'Sandbox' : 'Live';
    const sbControls = $('#sandbox-controls');
    if (sbControls) sbControls.hidden = !meta.dry_run;

    // Counts
    const activeItems = state.items.filter((i) => i.status !== 'archived' && i.status !== 'denied');
    const archivedCount = state.items.filter((i) => i.status === 'archived' || i.status === 'denied').length;
    const p0 = activeItems.filter((i) => i.priority === 'P0').length;
    const p1 = activeItems.filter((i) => i.priority === 'P1').length;
    const p2 = activeItems.filter((i) => i.priority === 'P2').length;

    const setTxt = (id, val) => {
      const el = $(id);
      if (el) el.textContent = String(val);
    };
    setTxt('#count-all', activeItems.length);
    setTxt('#count-p0', p0);
    setTxt('#count-p1', p1);
    setTxt('#count-p2', p2);
    setTxt('#count-archived', archivedCount);

    // Willow Rooms
    const roomsEl = $('#nav-rooms');
    if (roomsEl && Array.isArray(meta.rooms)) {
      roomsEl.innerHTML = meta.rooms
        .map((r) => {
          const active = state.filterType === 'room' && state.filterValue === r.id;
          const unread = state.items.filter((i) => i.room === r.id && i.status === 'unread').length;
          return `
            <button type="button" class="rail-row ${active ? 'is-active' : ''}" data-filter-type="room" data-filter-value="${escapeHtml(r.id)}">
              <span class="rail-row-label">${escapeHtml(r.id)}</span>
              <span class="rail-count">${unread > 0 ? unread : r.peers + 'p'}</span>
            </button>
          `;
        })
        .join('');
    }

    // Workshop Spaces (Repos)
    const reposEl = $('#nav-repos');
    if (reposEl && Array.isArray(meta.repos)) {
      reposEl.innerHTML = meta.repos
        .map((repo) => {
          const active = state.filterType === 'repo' && state.filterValue === repo.id;
          return `
            <button type="button" class="rail-row ${active ? 'is-active' : ''}" data-filter-type="repo" data-filter-value="${escapeHtml(repo.id)}">
              <span class="rail-row-label">
                <span class="repo-dot ${escapeHtml(repo.status)}"></span>
                <span>${escapeHtml(repo.id)}</span>
              </span>
              <span class="rail-count">${escapeHtml(repo.branch)}</span>
            </button>
          `;
        })
        .join('');

      // Sync composer repo dropdown
      const repoSel = $('#composer-repo');
      if (repoSel) {
        const prev = repoSel.value;
        repoSel.innerHTML = meta.repos
          .map((r) => `<option value="${escapeHtml(r.id)}">${escapeHtml(r.id)}</option>`)
          .join('');
        if (prev && meta.repos.some((r) => r.id === prev)) {
          repoSel.value = prev;
        }
      }
    }

    // Pando Memory Tree
    ensurePandoImportControls();
    if ($('#pando-cache-stat')) {
      if (meta.dry_run) {
        $('#pando-cache-stat').textContent = `${Number((meta.router && meta.router.cache_hit_pct) || 87.6).toFixed(1)}% hit`;
      } else if (meta.pando && meta.pando.initialized) {
        $('#pando-cache-stat').textContent = `${Number(meta.pando.nodes || 0)} nodes`;
      } else {
        $('#pando-cache-stat').textContent = 'uninitialized';
      }
    }
    const pandoImportBtn = $('#btn-pando-import-toggle');
    if (pandoImportBtn) {
      pandoImportBtn.hidden = Boolean(meta.dry_run);
    }
    const pandoEl = $('#pando-tree-list');
    if (pandoEl && meta.pando && Array.isArray(meta.pando.tree)) {
      if (meta.pando.tree.length === 0) {
        const pStatus = meta.pando.status || 'uninitialized';
        const pProv = meta.pando.provenance || 'unknown';
        pandoEl.innerHTML = `<p class="muted-note">No Pando nodes yet (${escapeHtml(pStatus)} · ${escapeHtml(pProv)}).</p>`;
      } else {
        const rows = [];
        for (const node of meta.pando.tree) {
          rows.push(`
            <button type="button" class="pando-node-btn" data-pando-path="${escapeHtml(node.path)}">
              <span>${escapeHtml(node.path)}</span>
              <span>${node.nodes}</span>
            </button>
          `);
          if (Array.isArray(node.children)) {
            for (const ch of node.children) {
              rows.push(`
                <button type="button" class="pando-node-btn is-child" data-pando-path="${escapeHtml(ch.path)}">
                  <span>${escapeHtml(ch.path.split('/').slice(-1)[0])}</span>
                  <span>${ch.nodes}</span>
                </button>
              `);
            }
          }
        }
        pandoEl.innerHTML = rows.join('');
      }
    }

    // Highlight active triage row
    $$('#nav-triage .rail-row').forEach((btn) => {
      const t = btn.getAttribute('data-filter-type');
      const v = btn.getAttribute('data-filter-value') || '';
      btn.classList.toggle('is-active', t === state.filterType && v === state.filterValue);
    });
  }

  function renderStream() {
    const listEl = $('#stream-list');
    if (!listEl) return;

    const heading = $('#stream-heading');
    const sub = $('#stream-subtitle');
    if (heading && sub) {
      if (state.filterType === 'all') {
        heading.textContent = 'All Stream';
        sub.textContent = 'Unified singleplayer & Willow rooms';
      } else if (state.filterType === 'priority') {
        const names = { P0: 'Urgent (P0)', P1: 'Ready (P1)', P2: 'Reading (P2)' };
        heading.textContent = names[state.filterValue] || state.filterValue;
        sub.textContent = 'Priority triage queue';
      } else if (state.filterType === 'room') {
        heading.textContent = state.filterValue;
        sub.textContent = 'Shared Willow CRDT room';
      } else if (state.filterType === 'repo') {
        heading.textContent = state.filterValue;
        sub.textContent = 'Space activity & agent stream';
      } else {
        heading.textContent = 'Archived';
        sub.textContent = 'Completed and dismissed items';
      }
    }

    const filtered = getFilteredItems();
    if (filtered.length === 0) {
      listEl.innerHTML = '<div class="stream-empty">Nothing in this view yet. Send a message below or switch filters in the rail.</div>';
      return;
    }

    if (!state.selectedItemId || !state.items.some((i) => i.id === state.selectedItemId)) {
      state.selectedItemId = filtered[0].id;
    }

    listEl.innerHTML = filtered
      .map((it) => {
        const isSel = it.id === state.selectedItemId && !state.pandoInspectNode;
        const isUnread = it.status === 'unread';
        const prioCls = it.priority.toLowerCase();
        const wVerdict = (it.warden && it.warden.verdict) || 'unknown';
        const wLat = it.warden && typeof it.warden.latency_ms === 'number' ? `${it.warden.latency_ms.toFixed(1)}ms` : '';
        const wardenLabel =
          wVerdict === 'ask'
            ? `▲ ask · ${wLat}`
            : wVerdict === 'deny'
            ? `✕ deny · ${wLat}`
            : `✓ allow · ${wLat}`;
        const thumbs = (it.attachments || [])
          .filter((a) => String(a.mime_type || '').startsWith('image/'))
          .map(
            (a) =>
              `<img class="row-thumb" data-media="${escapeHtml(a.preview_url || `/api/v1/multimodal/${a.id}`)}" alt="${escapeHtml(a.filename)}">`
          )
          .join('');
        const isAsk = it.kind === 'warden_ask' && it.status !== 'approved' && it.status !== 'denied';

        return `
          <article class="stream-row ${isSel ? 'is-selected' : ''} ${isUnread ? 'is-unread' : ''} ${it.priority === 'P0' ? 'is-p0' : ''}" data-item-id="${escapeHtml(it.id)}">
            <div class="row-meta">
              <span class="prio-code ${prioCls}">${escapeHtml(it.priority)}</span>
              <span class="row-author">${escapeHtml(it.author)}</span>
              <span class="row-repo">${escapeHtml(it.repo)}</span>
              <span class="row-room">${escapeHtml(it.room)}</span>
              <span class="warden-mark ${escapeHtml(wVerdict)}">${escapeHtml(wardenLabel)}</span>
              <span class="row-time">${escapeHtml(formatRelTime(it.ts))}</span>
            </div>
            <h2 class="row-title">${escapeHtml(it.title)}</h2>
            <p class="row-excerpt">${escapeHtml(rowExcerpt(it))}</p>
            ${thumbs ? `<div class="row-thumbs">${thumbs}</div>` : ''}
            <div class="row-actions">
              ${
                isAsk
                  ? `<button type="button" class="row-action approve" data-triage="approve" data-id="${escapeHtml(it.id)}">Approve</button>
                     <button type="button" class="row-action deny" data-triage="deny" data-id="${escapeHtml(it.id)}">Deny</button>`
                  : ''
              }
              <button type="button" class="row-action" data-speak-id="${escapeHtml(it.id)}">Listen</button>
              <button type="button" class="row-action" data-triage="reprioritize" data-id="${escapeHtml(it.id)}">Priority</button>
              <button type="button" class="row-action" data-triage="archive" data-id="${escapeHtml(it.id)}">Archive</button>
            </div>
          </article>
        `;
      })
      .join('');
    window.canopyAuth.loadMedia(listEl);
  }

  function renderFocus() {
    const el = $('#focus-reader');
    if (!el) return;

    if (state.pandoInspectNode) {
      const n = state.pandoInspectNode;
      const provLabel = n.provenance || (state.meta && state.meta.pando && state.meta.pando.provenance) || 'unknown';
      el.innerHTML = `
        <div class="focus-kicker">
          <span>Pando Memory</span>
          <span>hash ${escapeHtml(n.hash || 'none')}</span>
          <span>${Number(n.nodes || 0)} nodes</span>
          <span>${escapeHtml(provLabel)}</span>
        </div>
        <h2 class="focus-title">${escapeHtml(n.path)}</h2>
        <div class="focus-body">
          <p>${escapeHtml(n.summary)}</p>
          <p>Content-addressed Pando branch synchronized with local store and Willow rooms.</p>
        </div>
        <div class="focus-action-bar">
          <button type="button" class="secondary-btn" id="btn-clear-pando-inspect">Back to Active Item</button>
        </div>
      `;
      const backBtn = $('#btn-clear-pando-inspect');
      if (backBtn) {
        backBtn.addEventListener('click', () => {
          state.pandoInspectNode = null;
          renderFocus();
          renderStream();
        });
      }
      return;
    }

    const item = state.items.find((i) => i.id === state.selectedItemId) || state.items[state.items.length - 1];
    if (!item) {
      el.innerHTML = '<p class="muted-note">Select any item from the stream to inspect its full thread, proof, and media.</p>';
      return;
    }

    const mediaHtml = (item.attachments || [])
      .map((a) => {
        const url = a.preview_url || `/api/v1/multimodal/${a.id}`;
        if (String(a.mime_type || '').startsWith('image/')) {
          return `
            <figure class="focus-media">
              <img data-media="${escapeHtml(url)}" alt="${escapeHtml(a.filename)}">
              <figcaption>${escapeHtml(a.filename)}${a.caption ? ': ' + escapeHtml(a.caption) : ''}</figcaption>
            </figure>
          `;
        }
        return `<p><a data-media="${escapeHtml(url)}" download="${escapeHtml(a.filename)}">${escapeHtml(a.filename)}</a> (${escapeHtml(a.mime_type)})</p>`;
      })
      .join('');

    const w = item.warden || {};
    const u = item.usage || {};
    const isAsk = item.kind === 'warden_ask' && item.status !== 'approved' && item.status !== 'denied';

    el.innerHTML = `
      <div class="focus-kicker">
        <span class="prio-code ${escapeHtml(item.priority.toLowerCase())}">${escapeHtml(item.priority)}</span>
        <span>${escapeHtml(item.author)}</span>
        <span>${escapeHtml(item.repo)}</span>
        <span>${escapeHtml(item.room)}</span>
        <span>${escapeHtml(item.status)}</span>
      </div>
      <h2 class="focus-title">${escapeHtml(item.title)}</h2>
      <div class="focus-body">${renderProse(item.body)}</div>
      ${mediaHtml}
      <div class="focus-action-bar">
        ${
          isAsk
            ? `<button type="button" class="primary-btn" data-triage="approve" data-id="${escapeHtml(item.id)}">Approve Action</button>
               <button type="button" class="secondary-btn" data-triage="deny" data-id="${escapeHtml(item.id)}">Deny</button>`
            : ''
        }
        <button type="button" class="secondary-btn" data-speak-id="${escapeHtml(item.id)}">Read Aloud</button>
        <button type="button" class="secondary-btn" data-triage="reprioritize" data-id="${escapeHtml(item.id)}">Cycle Priority</button>
        <button type="button" class="secondary-btn" data-triage="archive" data-id="${escapeHtml(item.id)}">Archive</button>
      </div>
      <div class="focus-meta-grid">
        <div>
          <span class="meta-cell-label">Warden Proof</span>
          <span class="meta-cell-value">${escapeHtml(w.verdict || 'unknown')} · ${escapeHtml(w.clause || 'not-checked')}</span>
        </div>
        <div>
          <span class="meta-cell-label">Context &amp; Cache</span>
          <span class="meta-cell-value">${Number(u.cached_tokens || 0).toLocaleString()} cached / ${Number(u.context_ceiling || 1000000).toLocaleString()}</span>
        </div>
        <div>
          <span class="meta-cell-label">Pando Hash</span>
          <span class="meta-cell-value">${escapeHtml(item.pando_hash || 'none')}</span>
        </div>
      </div>
    `;
    window.canopyAuth.loadMedia(el);
  }

  function renderPinboardSafe() {
    const board = $('#pinboard-canvas');
    if (!board) return;
    board.innerHTML = '';
    for (const n of state.notes) {
      const card = document.createElement('div');
      card.className = `pin-note tone-${n.tone || 'ivory'}`;
      card.dataset.noteId = n.id;
      card.style.left = `${Math.max(8, Number(n.x || 16))}px`;
      card.style.top = `${Math.max(8, Number(n.y || 16))}px`;

      const head = document.createElement('div');
      head.className = 'pin-note-head';
      const title = document.createElement('span');
      title.className = 'pin-note-title';
      title.textContent = n.title;
      const del = document.createElement('button');
      del.type = 'button';
      del.className = 'pin-note-del';
      del.textContent = '×';
      del.setAttribute('aria-label', 'Remove note');
      del.addEventListener('click', async (ev) => {
        ev.stopPropagation();
        const res = await apiPost('/api/v1/notes', { action: 'delete', id: n.id });
        state.notes = res.notes || [];
        renderPinboardSafe();
      });
      head.append(title, del);

      const p = document.createElement('p');
      p.className = 'pin-note-body';
      p.textContent = n.body;

      card.append(head, p);

      // Dragging on drafting grid
      let dragging = false;
      let startX = 0;
      let startY = 0;
      let origX = 0;
      let origY = 0;
      card.addEventListener('pointerdown', (ev) => {
        if (ev.target === del) return;
        dragging = true;
        startX = ev.clientX;
        startY = ev.clientY;
        origX = parseInt(card.style.left, 10) || 12;
        origY = parseInt(card.style.top, 10) || 12;
        card.setPointerCapture(ev.pointerId);
      });
      card.addEventListener('pointermove', (ev) => {
        if (!dragging) return;
        const nx = Math.max(8, Math.min(board.clientWidth - 216, origX + (ev.clientX - startX)));
        const ny = Math.max(8, Math.min(board.clientHeight - 84, origY + (ev.clientY - startY)));
        card.style.left = `${nx}px`;
        card.style.top = `${ny}px`;
      });
      card.addEventListener('pointerup', async () => {
        if (!dragging) return;
        dragging = false;
        const nx = parseInt(card.style.left, 10) || origX;
        const ny = parseInt(card.style.top, 10) || origY;
        n.x = nx;
        n.y = ny;
        try {
          await apiPost('/api/v1/notes', { id: n.id, x: nx, y: ny });
        } catch (_) {}
      });

      board.appendChild(card);
    }
  }

  function renderSwarm() {
    const sw = state.swarm;
    if (!sw) return;

    const kg = sw.kaggle || {};
    const roundMeta = $('#kaggle-round-meta');
    if (roundMeta) {
      roundMeta.textContent = `Round ${kg.round || 1} / ${kg.max_rounds || 4} · Target ${(kg.win_threshold || 9.0).toFixed(1)} · ${kg.status || 'idle'}`;
    }

    const kgBody = $('#kaggle-tbody');
    if (kgBody) {
      kgBody.innerHTML = (kg.leaderboard || [])
        .map((row) => {
          const pct = Math.max(0, Math.min(100, (Number(row.score || 0) / 10) * 100));
          const verdict = row.dq
            ? `<span class="state-tag dq">DQ (${escapeHtml((row.dq_reasons || []).join(', '))})</span>`
            : `<span class="state-tag done">PASS</span>`;
          return `
            <tr>
              <td>${escapeHtml(row.candidate)}</td>
              <td class="num">
                <span class="score-bar-wrap">
                  <span class="score-bar"><span class="score-fill ${row.dq ? 'is-dq' : ''}" data-pct="${pct.toFixed(0)}"></span></span>
                  <span>${Number(row.score || 0).toFixed(2)}</span>
                </span>
              </td>
              <td>${verdict}</td>
              <td class="num">${row.round || kg.round || 1}</td>
            </tr>
          `;
        })
        .join('');
      // Set bar widths via DOM (zero inline style attributes for strict CSP)
      kgBody.querySelectorAll('.score-fill').forEach((bar) => {
        bar.style.width = `${bar.getAttribute('data-pct') || 0}%`;
      });
    }

    ensureSwarmSpawnControls();
    const wkBody = $('#workers-tbody');
    if (wkBody) {
      const workers = sw.workers || [];
      if (workers.length === 0) {
        wkBody.innerHTML = '<tr><td colspan="4" class="muted-note">No active swarm workers. Spawn a worker above to run live sprig tasks.</td></tr>';
      } else {
        const wireOpts = ['gemini', 'anthropic', 'openai', 'local', 'claude-code'];
        wkBody.innerHTML = workers
          .map((w) => {
            const curWire = w.wire || 'gemini';
            const isFail = w.state === 'error' || w.state === 'denied';
            const errNote = isFail && w.error_code
              ? `<div class="muted-note">${escapeHtml(w.error_code)}: ${escapeHtml(w.error_message || '')}</div>`
              : '';
            const optsHtml = wireOpts
              .map((opt) => `<option value="${opt}" ${opt === curWire ? 'selected' : ''}>${opt}</option>`)
              .join('');
            return `
              <tr>
                <td>
                  <div>${escapeHtml(w.name)}</div>
                  ${errNote}
                </td>
                <td><span class="mono-meta">${escapeHtml(w.repo)}</span></td>
                <td>
                  <div class="mono-meta">${escapeHtml(curWire)} · ${escapeHtml(w.model)}</div>
                  <div class="sandbox-action-row">
                    <select class="inline-select" data-wire-select="${escapeHtml(w.name)}" aria-label="Target wire for ${escapeHtml(w.name)}">${optsHtml}</select>
                    <button type="button" class="text-action" data-swarm-switch="${escapeHtml(w.name)}">Swap</button>
                  </div>
                </td>
                <td>
                  <span class="state-tag ${isFail ? 'dq' : ''} ${escapeHtml(w.state)}">${escapeHtml(w.state)}</span>
                  <div class="sandbox-action-row">
                    <button type="button" class="text-action" data-swarm-retry="${escapeHtml(w.name)}">Retry</button>
                    <button type="button" class="text-action is-urgent" data-swarm-kill="${escapeHtml(w.name)}">Kill</button>
                  </div>
                </td>
              </tr>
            `;
          })
          .join('');
      }
    }

    const feed = $('#swarm-feed');
    if (feed) {
      const msgs = (sw.messages || []).slice().reverse().slice(0, 12);
      feed.innerHTML = msgs
        .map(
          (m) => `
            <div class="swarm-msg">
              <div class="swarm-msg-head">
                <span>${escapeHtml(m.author)} · ${escapeHtml(m.repo)}</span>
                <span>#${m.seq} · ${escapeHtml(formatRelTime(m.ts))}</span>
              </div>
              <p class="swarm-msg-body">${escapeHtml(m.title)}</p>
            </div>
          `
        )
        .join('');
    }
  }

  function updateFloorInspector(repo) {
    if (!repo) return;
    state.selectedRepoId = repo.id;
    const n = $('#floor-insp-name');
    const b = $('#floor-insp-branch');
    const d = $('#floor-insp-desc');
    const statusVal = repo.status || 'unknown';
    const provVal = repo.provenance || 'unknown';
    if (n) n.textContent = repo.id;
    if (b) b.textContent = `${repo.branch} · ${statusVal} (${provVal})`;
    if (d) d.textContent = repo.summary || 'Active workshop pavilion.';
  }

  /* ---------- Pane & Tab Switching ---------- */
  function setWorkTab(tabName) {
    state.workTab = tabName;
    $$('.work-tab').forEach((btn) => {
      const active = btn.getAttribute('data-work-tab') === tabName;
      btn.classList.toggle('is-active', active);
      btn.setAttribute('aria-selected', active ? 'true' : 'false');
    });
    ['focus', 'floor', 'swarm'].forEach((name) => {
      const view = $(`#view-${name}`);
      if (!view) return;
      const active = name === tabName;
      view.hidden = !active;
      view.classList.toggle('is-active', active);
    });
    if (tabName === 'floor' && state.floor) {
      requestAnimationFrame(() => {
        state.floor.resize();
        state.floor.renderOnce();
      });
    }
  }

  function setMobilePane(pane) {
    state.mobilePane = pane;
    document.body.setAttribute('data-mobile-pane', pane);
    $$('.mnav-btn').forEach((b) => {
      b.classList.toggle('is-active', b.getAttribute('data-mobile-nav') === pane);
    });
    if (pane === 'focus' || pane === 'floor' || pane === 'swarm') {
      setWorkTab(pane);
    }
  }

  function closeDrawer() {
    const rail = $('#left-rail');
    const bd = $('#drawer-backdrop');
    if (rail) rail.classList.remove('is-open');
    if (bd) bd.hidden = true;
  }

  /* ---------- Live WebSocket + SSE Fallback ---------- */
  function upsertItem(item) {
    if (!item || !item.id) return;
    const idx = state.items.findIndex((x) => x.id === item.id);
    if (idx >= 0) {
      state.items[idx] = item;
    } else {
      state.items.push(item);
    }
    if (item.seq > state.headSeq) state.headSeq = item.seq;
  }

  function handleLiveEvent(ev) {
    if (!ev || !ev.type) return;
    if (ev.type === 'stream_item' || ev.type === 'warden_ask') {
      upsertItem(ev.payload);
      renderRail();
      renderStream();
      renderFocus();
      if (state.talkBack && ev.payload && ev.payload.author !== 'operator' && ev.payload.spoken_brief) {
        speakText(ev.payload.spoken_brief);
      }
    } else if (ev.type === 'triage_update' && ev.payload && ev.payload.item) {
      upsertItem(ev.payload.item);
      renderRail();
      renderStream();
      renderFocus();
    } else if (ev.type === 'state_delta' && ev.payload && ev.payload.repos) {
      state.meta = ev.payload;
      if (state.floor) state.floor.setRepos(state.meta.repos);
      renderRail();
    } else if (ev.type === 'swarm_update' || ev.type === 'kaggle_update') {
      state.swarm = ev.payload;
      renderSwarm();
    }
  }

  function connectLiveTransport() {
    const badge = $('#live-conn-status');
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const wsUrl = `${proto}//${location.host}/ws/v1/events`;

    try {
      const ws = new WebSocket(wsUrl, window.canopyAuth.wsProtocols());
      state.ws = ws;
      ws.onopen = () => {
        if (badge) badge.textContent = 'Live WS';
        ws.send(JSON.stringify({ v: 1, type: 'subscribe', rooms: ['#main', '#swarm', '#family'], since: state.headSeq }));
      };
      ws.onmessage = (msg) => {
        try {
          handleLiveEvent(JSON.parse(msg.data));
        } catch (_) {}
      };
      ws.onerror = () => {
        ws.close();
      };
      ws.onclose = () => {
        if (state.ws === ws) {
          state.ws = null;
          connectSSEFallback();
        }
      };
    } catch (_) {
      connectSSEFallback();
    }
  }

  async function connectSSEFallback() {
    const badge = $('#live-conn-status');
    if (state.es) return;
    state.es = true;
    for (;;) {
      try {
        await window.canopyAuth.stream(
          `/api/v1/stream?sse=1&since=${state.headSeq}`,
          () => {
            if (badge) badge.textContent = 'Live SSE';
          },
          (type, data) => {
            try {
              const parsed = JSON.parse(data);
              handleLiveEvent(parsed.type ? parsed : { type, payload: parsed });
            } catch (_) {}
          }
        );
      } catch (err) {
        if (badge) badge.textContent = 'Offline';
        if (err.status === 401) {
          state.es = null;
          showToast(window.canopyAuth.unauthorized);
          return;
        }
      }
      await new Promise((r) => setTimeout(r, 5000));
    }
  }

  /* ---------- Actions ---------- */
  async function performTriage(itemId, action) {
    try {
      const res = await apiPost('/api/v1/triage', { item_id: itemId, action });
      if (res.item) upsertItem(res.item);
      renderRail();
      renderStream();
      renderFocus();
      showToast(`Updated: ${action}`);
    } catch (err) {
      showToast(`Triage error: ${err.message}`);
    }
  }

  async function refreshAll() {
    const [meta, stream, swarm, notes] = await Promise.all([
      apiGet('/api/v1/state'),
      apiGet('/api/v1/stream?limit=60'),
      apiGet('/api/v1/swarm'),
      apiGet('/api/v1/notes'),
    ]);
    state.meta = meta;
    state.items = stream.items || [];
    state.headSeq = stream.head_seq || 0;
    state.swarm = swarm;
    state.notes = notes.notes || [];

    if (state.floor && Array.isArray(meta.repos)) {
      state.floor.setRepos(meta.repos);
      if (meta.repos.length > 0) updateFloorInspector(meta.repos[0]);
    }
    renderRail();
    renderStream();
    renderFocus();
    renderPinboardSafe();
    renderSwarm();
  }

  /* ---------- Event Wiring ---------- */
  function bindUI() {
    // Theme toggle
    $('#btn-theme-toggle').addEventListener('click', () => {
      applyTheme(state.theme === 'dark' ? 'light' : 'dark');
    });

    // Talk-back auto read aloud
    $('#btn-talkback-toggle').addEventListener('click', (ev) => {
      state.talkBack = !state.talkBack;
      ev.currentTarget.setAttribute('aria-pressed', state.talkBack ? 'true' : 'false');
      showToast(state.talkBack ? 'Auto Read Aloud enabled' : 'Auto Read Aloud muted');
    });

    // Sandbox / Live toggle
    $('#btn-mode-toggle').addEventListener('click', async () => {
      try {
        const res = await apiPost('/api/v1/dryrun', { action: 'toggle' });
        state.meta = res.state;
        renderRail();
        showToast(res.enabled ? 'Sandbox mode active ($0.00 API cost)' : 'Live Gemini mode active');
      } catch (err) {
        showToast(err.message);
      }
    });

    // Search
    placeSearch();
    $('#stream-search').addEventListener('input', (ev) => {
      state.searchQuery = ev.target.value || '';
      renderStream();
    });

    // Keyboard shortcut '/' for search
    document.addEventListener('keydown', (ev) => {
      if (ev.key === '/' && document.activeElement.tagName !== 'INPUT' && document.activeElement.tagName !== 'TEXTAREA') {
        ev.preventDefault();
        $('#stream-search').focus();
      }
    });

    // Mobile drawer
    $('#btn-drawer').addEventListener('click', () => {
      $('#left-rail').classList.toggle('is-open');
      $('#drawer-backdrop').hidden = !$('#left-rail').classList.contains('is-open');
    });
    $('#drawer-backdrop').addEventListener('click', closeDrawer);

    // Rail clicks (delegated)
    $('#left-rail').addEventListener('click', async (ev) => {
      const filterBtn = ev.target.closest('[data-filter-type]');
      if (filterBtn) {
        state.filterType = filterBtn.getAttribute('data-filter-type');
        state.filterValue = filterBtn.getAttribute('data-filter-value') || '';
        state.pandoInspectNode = null;
        if (state.filterType === 'repo' && state.floor) {
          state.floor.setSelectedRepo(state.filterValue);
          const repoObj = (state.meta && state.meta.repos || []).find((r) => r.id === state.filterValue);
          if (repoObj) updateFloorInspector(repoObj);
          const sel = $('#composer-repo');
          if (sel) sel.value = state.filterValue;
          apiPost('/api/focus', { repo_id: state.filterValue, source: 'gui' }).catch(() => {});
        }
        renderRail();
        renderStream();
        renderFocus();
        closeDrawer();
        return;
      }

      const pandoBtn = ev.target.closest('[data-pando-path]');
      if (pandoBtn && state.meta && state.meta.pando) {
        const path = pandoBtn.getAttribute('data-pando-path');
        let found = null;
        for (const n of state.meta.pando.tree || []) {
          if (n.path === path) found = n;
          for (const c of n.children || []) {
            if (c.path === path) found = c;
          }
        }
        if (found) {
          state.pandoInspectNode = found;
          setWorkTab('focus');
          if (window.innerWidth <= 960) setMobilePane('focus');
          renderFocus();
          closeDrawer();
        }
        return;
      }

      const sbBtn = ev.target.closest('[data-sandbox-action]');
      if (sbBtn) {
        const act = sbBtn.getAttribute('data-sandbox-action');
        try {
          await apiPost('/api/v1/dryrun', { action: act });
          await refreshAll();
          showToast('Added sandbox event');
          closeDrawer();
        } catch (err) {
          showToast(err.message);
        }
      }
    });

    // Stream list clicks (selection + inline triage + speak)
    $('#stream-list').addEventListener('click', (ev) => {
      const triageBtn = ev.target.closest('[data-triage]');
      if (triageBtn) {
        ev.stopPropagation();
        performTriage(triageBtn.getAttribute('data-id'), triageBtn.getAttribute('data-triage'));
        return;
      }
      const speakBtn = ev.target.closest('[data-speak-id]');
      if (speakBtn) {
        ev.stopPropagation();
        const it = state.items.find((x) => x.id === speakBtn.getAttribute('data-speak-id'));
        if (it) speakText(it.spoken_brief || it.title);
        return;
      }
      const row = ev.target.closest('.stream-row');
      if (row) {
        state.selectedItemId = row.getAttribute('data-item-id');
        state.pandoInspectNode = null;
        const it = state.items.find((x) => x.id === state.selectedItemId);
        if (it && it.status === 'unread') {
          performTriage(it.id, 'read');
        }
        renderStream();
        renderFocus();
        if (window.innerWidth <= 960) {
          setMobilePane('focus');
        }
      }
    });

    // Focus reader actions
    $('#focus-reader').addEventListener('click', (ev) => {
      const triageBtn = ev.target.closest('[data-triage]');
      if (triageBtn) {
        performTriage(triageBtn.getAttribute('data-id'), triageBtn.getAttribute('data-triage'));
        return;
      }
      const speakBtn = ev.target.closest('[data-speak-id]');
      if (speakBtn) {
        const it = state.items.find((x) => x.id === speakBtn.getAttribute('data-speak-id'));
        if (it) speakText(it.spoken_brief || it.body);
      }
    });

    // Read Digest Aloud & Stop
    $('#btn-read-digest').addEventListener('click', () => {
      const urgent = state.items
        .filter((i) => i.status !== 'archived' && (i.priority === 'P0' || i.priority === 'P1'))
        .slice(-3)
        .reverse();
      if (urgent.length === 0) {
        speakText('Your Canopy stream is clear.');
        return;
      }
      const script = urgent.map((u) => u.spoken_brief || u.title).join(' Next: ');
      speakText(script);
    });
    $('#btn-stop-speech').addEventListener('click', stopSpeech);

    // Work Tabs (Desktop)
    $$('.work-tab').forEach((btn) => {
      btn.addEventListener('click', () => setWorkTab(btn.getAttribute('data-work-tab')));
    });

    // Mobile Bottom Nav
    $$('.mnav-btn').forEach((btn) => {
      btn.addEventListener('click', () => setMobilePane(btn.getAttribute('data-mobile-nav')));
    });

    // Composer submit
    const form = $('#composer-form');
    const input = $('#composer-input');
    form.addEventListener('submit', async (ev) => {
      ev.preventDefault();
      const prompt = (input.value || '').trim();
      if (!prompt && state.pendingAttachments.length === 0) return;
      const thinking = ($('#composer-thinking') && $('#composer-thinking').value) || 'high';
      const model = thinking === 'low' ? 'gemini-4-flash' : 'gemini-4-neon';
      const attIds = state.pendingAttachments.map((a) => a.id);

      input.value = '';
      state.pendingAttachments = [];
      renderAttachmentStrip();

      try {
        const res = await apiPost('/api/v1/chat', {
          prompt,
          room: activeRoomForComposer(),
          repo: activeRepoForComposer(),
          model,
          thinking_level: thinking,
          attachment_ids: attIds,
          talk_back: state.talkBack,
        });
        if (res.item) {
          upsertItem(res.item);
          state.selectedItemId = res.item.id;
        }
        await refreshAll();
        if (state.talkBack && res.spoken_brief) speakText(res.spoken_brief);
      } catch (err) {
        showToast(`Send failed: ${err.message}`);
      }
    });

    input.addEventListener('keydown', (ev) => {
      if (ev.key === 'Enter' && !ev.shiftKey) {
        ev.preventDefault();
        form.requestSubmit();
      }
    });

    // Clipboard Copy-Paste Multimodal (Ctrl+V / Cmd+V anywhere when not copying text)
    document.addEventListener('paste', (ev) => {
      const items = ev.clipboardData && ev.clipboardData.items;
      if (!items) return;
      for (const item of items) {
        if (item.kind === 'file' && (item.type.startsWith('image/') || item.type.startsWith('audio/'))) {
          const f = item.getAsFile();
          if (f) {
            ev.preventDefault();
            attachFile(f);
            return;
          }
        }
      }
    });

    // Drag & Drop Multimodal on Composer
    const dz = $('#composer-dropzone');
    const overlay = $('#drop-overlay');
    dz.addEventListener('dragover', (ev) => {
      ev.preventDefault();
      if (overlay) overlay.hidden = false;
    });
    dz.addEventListener('dragleave', (ev) => {
      if (!dz.contains(ev.relatedTarget) && overlay) overlay.hidden = true;
    });
    dz.addEventListener('drop', (ev) => {
      ev.preventDefault();
      if (overlay) overlay.hidden = true;
      const files = ev.dataTransfer && ev.dataTransfer.files;
      if (files && files.length > 0) attachFile(files[0]);
    });

    // Attach File button & strip remove
    $('#btn-attach').addEventListener('click', () => $('#file-picker').click());
    $('#file-picker').addEventListener('change', (ev) => {
      if (ev.target.files && ev.target.files[0]) {
        attachFile(ev.target.files[0]);
        ev.target.value = '';
      }
    });
    $('#attachment-strip').addEventListener('click', (ev) => {
      const rm = ev.target.closest('[data-remove-att]');
      if (!rm) return;
      const idx = Number(rm.getAttribute('data-remove-att'));
      state.pendingAttachments.splice(idx, 1);
      renderAttachmentStrip();
    });

    // Mic button
    $('#btn-mic').addEventListener('click', toggleMicInput);

    // Pinboard Add Note
    $('#btn-add-note').addEventListener('click', async () => {
      const activeItem = state.items.find((i) => i.id === state.selectedItemId);
      const repo = (activeItem && activeItem.repo) || activeRepoForComposer();
      const tones = ['ivory', 'ochre', 'sage'];
      const tone = tones[state.notes.length % tones.length];
      try {
        const res = await apiPost('/api/v1/notes', {
          repo,
          title: `${repo} Note`,
          body: activeItem ? activeItem.title : 'Pinned workshop reminder.',
          tone,
        });
        state.notes = res.notes || [];
        renderPinboardSafe();
        showToast('Pinned note to board');
      } catch (err) {
        showToast(err.message);
      }
    });

    // Floor Controls
    $$('[data-floor-light]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const mode = btn.getAttribute('data-floor-light');
        if (state.floor) state.floor.setLighting(mode);
        syncFloorLightButtons(mode);
      });
    });
    $('#floor-zoom-in').addEventListener('click', () => state.floor && state.floor.zoomBy(1.18));
    $('#floor-zoom-out').addEventListener('click', () => state.floor && state.floor.zoomBy(0.84));
    $('#floor-reset').addEventListener('click', () => state.floor && state.floor.resetCamera());
    $('#floor-insp-filter').addEventListener('click', () => {
      if (!state.selectedRepoId) return;
      state.filterType = 'repo';
      state.filterValue = state.selectedRepoId;
      renderRail();
      renderStream();
      if (window.innerWidth <= 960) setMobilePane('feed');
    });
    $('#floor-insp-focus').addEventListener('click', () => {
      const match = state.items.slice().reverse().find((i) => i.repo === state.selectedRepoId);
      if (match) state.selectedItemId = match.id;
      setWorkTab('focus');
      if (window.innerWidth <= 960) setMobilePane('focus');
      renderFocus();
    });

    // Swarm & blind round controls
    $('#btn-run-swarm').addEventListener('click', async () => {
      try {
        const res = await apiPost('/api/v1/swarm', { action: 'start_dryrun_swarm', preset: 'systems-code', dry_run: true });
        state.swarm = res.swarm;
        await refreshAll();
        showToast('Dry-run swarm dispatched');
      } catch (err) {
        showToast(err.message);
      }
    });
    $('#btn-run-kaggle').addEventListener('click', async () => {
      try {
        const res = await apiPost('/api/v1/swarm', { action: 'start_kaggle', preset: 'app-ui-ux', dry_run: true });
        state.swarm = res.swarm;
        await refreshAll();
        showToast('Blind round complete');
      } catch (err) {
        showToast(err.message);
      }
    });
    $('#swarm-post-form').addEventListener('submit', async (ev) => {
      ev.preventDefault();
      const inp = $('#swarm-post-input');
      const txt = (inp.value || '').trim();
      if (!txt) return;
      inp.value = '';
      try {
        const res = await apiPost('/api/v1/swarm', { action: 'post', room: '#swarm', text: txt });
        state.swarm = res.swarm;
        await refreshAll();
      } catch (err) {
        showToast(err.message);
      }
    });

    const workersBody = $('#workers-tbody');
    if (workersBody) {
      workersBody.addEventListener('click', async (ev) => {
        const swBtn = ev.target.closest('[data-swarm-switch]');
        if (swBtn) {
          const wName = swBtn.getAttribute('data-swarm-switch');
          const row = swBtn.closest('tr');
          const sel = row && row.querySelector('[data-wire-select]');
          const targetWire = (sel && sel.value) || 'gemini';
          const preset = WIRE_DEFAULTS[targetWire] || { model: '', baseUrl: '' };
          const { ok, data } = await apiPostRaw('/api/v1/swarm', {
            action: 'switch_wire',
            name: wName,
            wire: targetWire,
            model: preset.model,
            base_url: preset.baseUrl,
          });
          if (data && data.swarm) state.swarm = data.swarm;
          await refreshAll();
          if (!ok) {
            const code = (data.error && data.error.code) || 'switch_wire_failed';
            const msg = (data.error && data.error.message) || 'Wire swap failed.';
            showToast(`[${code}] ${msg}`);
          } else {
            showToast(`Swapped ${wName} to ${targetWire}`);
          }
          return;
        }
        const retryBtn = ev.target.closest('[data-swarm-retry]');
        if (retryBtn) {
          const wName = retryBtn.getAttribute('data-swarm-retry');
          const { ok, data } = await apiPostRaw('/api/v1/swarm', { action: 'retry', name: wName });
          if (data && data.swarm) state.swarm = data.swarm;
          await refreshAll();
          if (!ok) {
            const code = (data.error && data.error.code) || 'retry_failed';
            const msg = (data.error && data.error.message) || 'Retry failed.';
            showToast(`[${code}] ${msg}`);
          } else {
            showToast(`Retried ${wName}`);
          }
          return;
        }
        const killBtn = ev.target.closest('[data-swarm-kill]');
        if (killBtn) {
          const wName = killBtn.getAttribute('data-swarm-kill');
          try {
            const res = await apiPost('/api/v1/swarm', { action: 'kill', name: wName });
            state.swarm = res.swarm;
            await refreshAll();
            showToast(`Killed worker ${wName}`);
          } catch (err) {
            showToast(err.message);
          }
        }
      });
    }
  }

  /* ---------- Bootstrap ---------- */
  async function init() {
    let savedTheme = 'light';
    try {
      savedTheme = localStorage.getItem('canopy_theme') || 'light';
    } catch (_) {}
    applyTheme(savedTheme);

    const floorCanvas = $('#floor-canvas');
    if (floorCanvas && window.KyotoFloorCanvas) {
      state.floor = new window.KyotoFloorCanvas(floorCanvas, {
        onSelectRepo: (repo) => {
          updateFloorInspector(repo);
          if (repo && repo.id) {
            apiPost('/api/focus', { repo_id: repo.id, source: 'gui' }).catch(() => {});
          }
        },
      });
      state.floor.setLighting(state.theme === 'dark' ? 'night' : 'golden');
      syncFloorLightButtons(state.theme === 'dark' ? 'night' : 'golden');
    }

    bindUI();
    try {
      await refreshAll();
    } catch (err) {
      showToast(`Unable to reach daemon: ${err.message}`);
    }
    connectLiveTransport();

    if ('serviceWorker' in navigator) {
      navigator.serviceWorker.register('./sw.js').catch(() => {});
    }
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
