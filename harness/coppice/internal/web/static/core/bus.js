// Single transport client and canonical state store for coppice web.
// Fetches GET /api/state, opens /ws for live PTY frames and state events,
// exchanges URL fragment #token= or #t= via POST /api/login, and preserves
// per-conversation and per-room drafts across view switches.

import { applyFrame } from './grid.js';

export function escapeHtml(raw) {
  return String(raw ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

export function extractFragmentToken(hash) {
  const s = String(hash || '').replace(/^#/, '');
  if (!s) return '';
  const params = new URLSearchParams(s);
  return (params.get('token') || params.get('t') || '').trim();
}

export function formatAge(ageSec) {
  const n = Number(ageSec || 0);
  if (!Number.isFinite(n) || n <= 0) return 'now';
  if (n < 60) return 'now';
  if (n < 300) return `${Math.floor(n / 60)}m`;
  if (n < 900) return '5m';
  if (n < 3600) return `${Math.floor(n / 60)}m`;
  return `${Math.floor(n / 3600)}h+`;
}

export function stateLabel(state) {
  switch (state) {
    case 'needs_you':
      return 'Needs you';
    case 'working':
      return 'Working';
    case 'done':
      return 'Done';
    case 'failed':
      return 'Failed';
    default:
      return 'Idle';
  }
}

export function createBus(env = {}) {
  const fetchFn = env.fetch || ((...args) => window.fetch(...args));
  const WebSocketCtor =
    'WebSocket' in env ? env.WebSocket : typeof WebSocket !== 'undefined' ? WebSocket : null;
  const loc = env.location || (typeof window !== 'undefined' ? window.location : null);
  const hist = env.history || (typeof window !== 'undefined' ? window.history : null);

  const state = {
    revision: 0,
    hostname: '',
    serverOnline: true,
    serverError: '',
    authRequired: false,
    wsConnected: false,
    conversations: [],
    approvals: [],
    rooms: [],
    workspaces: [],
    hostHealth: {},
    systemRam: null,
    surfaces: [],
    pairing: {
      url: '',
      qr_endpoint: '/api/qr.svg',
      tailscale: false,
      tailscale_http: false,
      tailscale_cmd: 'coppice web serve --tls tailscale --qr',
      token_required: true,
    },
    activeConversationId: '',
    activeRoomName: '',
    roomViews: {},
    roomPending: {},
    roomExpandedBlobs: {},
    roomErrors: {},
    roomLoading: false,
    drafts: {},
    roomDrafts: {},
    grids: {},
    localTranscripts: {},
    decidedApprovals: [],
    discoveredBackends: null,
  };

  const listeners = new Set();
  const toastListeners = new Set();
  let ws = null;
  let wsTimer = null;
  let pollTimer = null;
  let ramTimer = null;
  let reqSeq = 1;
  let attachedPane = '';

  function notify(kind = 'state') {
    for (const fn of listeners) {
      try {
        fn(state, kind);
      } catch (_) {
        // Keep listener dispatch resilient.
      }
    }
  }

  function toast(message, kind = 'info') {
    for (const fn of toastListeners) {
      try {
        fn({ message, kind });
      } catch (_) {
        // Ignore toast listener errors.
      }
    }
  }

  function subscribe(fn) {
    listeners.add(fn);
    return () => listeners.delete(fn);
  }

  function onToast(fn) {
    toastListeners.add(fn);
    return () => toastListeners.delete(fn);
  }

  async function apiJSON(url, opts = {}) {
    const res = await fetchFn(url, {
      credentials: 'same-origin',
      headers: {
        ...(opts.body ? { 'Content-Type': 'application/json' } : {}),
        ...(opts.headers || {}),
      },
      ...opts,
    });
    let data = null;
    try {
      data = await res.json();
    } catch (_) {
      data = null;
    }
    return { res, data };
  }

  async function login(token) {
    const trimmed = String(token || '').trim();
    if (!trimmed) {
      return { ok: false, error: 'Enter a bearer token from coppice web token.' };
    }
    const { res, data } = await apiJSON('/api/login', {
      method: 'POST',
      body: JSON.stringify({ token: trimmed }),
    });
    if (!res.ok || !data?.ok) {
      return { ok: false, error: data?.error || `Sign-in failed (${res.status}).` };
    }
    state.authRequired = false;
    await fetchState();
    fetchSystemRAM();
    connectWS();
    notify('auth');
    return { ok: true };
  }

  async function logout() {
    await apiJSON('/api/logout', { method: 'POST' });
    closeWS();
    state.authRequired = true;
    notify('auth');
  }

  async function fetchState() {
    try {
      const { res, data } = await apiJSON('/api/state');
      if (res.status === 401) {
        state.authRequired = true;
        notify('auth');
        return false;
      }
      if (!res.ok || !data) {
        state.serverOnline = false;
        state.serverError = data?.error || `State fetch failed (${res.status}).`;
        notify('state');
        return false;
      }
      state.authRequired = false;
      state.revision = Number(data.revision || state.revision + 1);
      state.hostname = data.hostname || '';
      state.serverOnline = data.server_online !== false;
      state.serverError = data.server_error || '';
      state.conversations = Array.isArray(data.conversations) ? data.conversations : [];
      state.approvals = Array.isArray(data.approvals) ? data.approvals : [];
      state.rooms = Array.isArray(data.rooms) ? data.rooms : [];
      state.workspaces = Array.isArray(data.workspaces) ? data.workspaces : [];
      state.hostHealth = data.host_health || {};
      if (data.pairing) {
        state.pairing = { ...state.pairing, ...data.pairing };
      }

      if (
        !state.activeConversationId ||
        !state.conversations.some((c) => c.id === state.activeConversationId)
      ) {
        const prioritized =
          state.conversations.find((c) => c.state === 'needs_you') ||
          state.conversations.find((c) => c.state === 'working') ||
          state.conversations[0];
        state.activeConversationId = prioritized ? prioritized.id : '';
      }

      if (
        (!state.activeRoomName || !state.rooms.some((r) => r.name === state.activeRoomName)) &&
        state.rooms.length > 0
      ) {
        state.activeRoomName = state.rooms[0].name;
      }

      notify('state');
      if (state.activeConversationId) {
        attachPane(state.activeConversationId);
      }
      return true;
    } catch (_) {
      state.serverOnline = false;
      state.serverError = 'Could not reach coppice web server. Check your connection and retry.';
      notify('state');
      return false;
    }
  }

  function closeWS() {
    if (wsTimer) {
      clearTimeout(wsTimer);
      wsTimer = null;
    }
    if (ws) {
      try {
        ws.close();
      } catch (_) {
        // Ignore close errors.
      }
      ws = null;
    }
    state.wsConnected = false;
  }

  function wsSend(payload) {
    if (!ws || ws.readyState !== 1) return false;
    try {
      ws.send(JSON.stringify({ id: String(reqSeq++), ...payload }));
      return true;
    } catch (_) {
      return false;
    }
  }

  function attachPane(paneId) {
    if (!paneId || attachedPane === paneId) return;
    if (wsSend({ cmd: 'pane.attach', pane: paneId })) {
      attachedPane = paneId;
    }
  }

  function connectWS() {
    if (!WebSocketCtor || !loc || state.authRequired) return;
    if (ws && (ws.readyState === 0 || ws.readyState === 1)) return;
    const proto = loc.protocol === 'https:' ? 'wss:' : 'ws:';
    const url = `${proto}//${loc.host}/ws`;
    try {
      ws = new WebSocketCtor(url, ['daisugi.v1']);
    } catch (_) {
      return;
    }
    ws.addEventListener('open', () => {
      state.wsConnected = true;
      attachedPane = '';
      wsSend({ cmd: 'events.subscribe' });
      if (state.activeConversationId) {
        attachPane(state.activeConversationId);
      }
      notify('ws');
    });
    ws.addEventListener('message', (ev) => {
      if (typeof ev.data !== 'string') return;
      let msg = null;
      try {
        msg = JSON.parse(ev.data);
      } catch (_) {
        return;
      }
      if (msg.event === 'frame' || (msg.cols && msg.rows && msg.rows_changed)) {
        const paneId = msg.pane || state.activeConversationId;
        if (paneId) {
          state.grids[paneId] = applyFrame(state.grids[paneId], msg);
          notify('frame');
        }
        return;
      }
      if (msg.ok === false && msg.error && msg.error.message) {
        toast(String(msg.error.message), 'error');
        return;
      }
      if (typeof msg.event === 'string' && msg.event !== 'frame') {
        fetchState();
      }
    });
    ws.addEventListener('close', (ev) => {
      state.wsConnected = false;
      attachedPane = '';
      ws = null;
      const reason = String(ev?.reason || '');
      if (reason === 'coppice-server is not reachable' || reason === 'coppice-server closed the connection') {
        state.serverOnline = false;
        state.serverError = `${reason}. Run coppice server status.`;
      }
      notify('ws');
      if (!state.authRequired && !wsTimer) {
        wsTimer = setTimeout(() => {
          wsTimer = null;
          connectWS();
        }, 3000);
      }
    });
  }

  function selectConversation(id) {
    if (!id) return;
    state.activeConversationId = id;
    attachPane(id);
    notify('selection');
  }

  function getDraft(id) {
    return id ? String(state.drafts[id] || '') : '';
  }

  function setDraft(id, text) {
    if (!id) return;
    state.drafts[id] = String(text || '');
  }

  async function sendPrompt(id, text, attachments = []) {
    const clean = String(text || '').trim();
    const handles = Array.isArray(attachments)
      ? attachments.map((h) => String(h || '').trim()).filter(Boolean)
      : [];
    if (!id || (!clean && handles.length === 0)) {
      return { ok: false, error: 'Message text or attachment is required.' };
    }
    const conv = state.conversations.find((c) => c.id === id) || null;
    state.drafts[id] = '';
    const bodyObj = { text: clean, kind: conv?.kind || 'pty' };
    if (handles.length > 0) {
      bodyObj.attachments = handles;
    }
    const { res, data } = await apiJSON(`/api/conversations/${encodeURIComponent(id)}/message`, {
      method: 'POST',
      body: JSON.stringify(bodyObj),
    });
    if (!res.ok || !data?.ok) {
      state.drafts[id] = clean;
      const err = data?.error || `Failed to send message (${res.status}).`;
      toast(err, 'error');
      notify('transcript');
      return { ok: false, error: err };
    }
    const list = state.localTranscripts[id] || [];
    list.push({
      role: 'operator',
      text: clean,
      attachments: handles,
      at: new Date().toTimeString().slice(0, 5),
    });
    state.localTranscripts[id] = list;
    notify('transcript');
    return { ok: true };
  }

  async function createConversation({ title, agent, workspace }) {
    const cleanTitle = String(title || '').trim() || 'new-conversation';
    const { res, data } = await apiJSON('/api/conversations', {
      method: 'POST',
      body: JSON.stringify({
        title: cleanTitle,
        agent: String(agent || 'auto').trim() || 'auto',
        workspace: String(workspace || '').trim(),
      }),
    });
    if (!res.ok || !data?.ok) {
      const err = data?.error || `Could not start conversation (${res.status}).`;
      toast(err, 'error');
      return { ok: false, error: err, code: data?.code || '' };
    }
    const paneId = String(data.id || data.pane || '');
    if (paneId) {
      state.activeConversationId = paneId;
    }
    toast(`Started conversation "${data.label || cleanTitle}".`);
    await fetchState();
    if (paneId) {
      attachPane(paneId);
    }
    return { ok: true, id: paneId, data };
  }

  async function answerApproval(approval, decision, opts = {}) {
    if (!approval) return { ok: false, error: 'No approval selected.' };
    const payload = {
      tool_use_id: approval.tool_use_id || approval.id,
      decision,
      scope: opts.scope || 'once',
      confirm: opts.confirm || '',
      pane: approval.conversation_id || '',
      action_digest: approval.action_digest || '',
      reason: opts.reason || 'answered from coppice web',
    };
    const { res, data } = await apiJSON('/api/ask/answer', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
    if (!res.ok || !data?.ok) {
      const msg = data?.error || `Approval failed (${res.status}).`;
      toast(msg, 'error');
      if (res.status === 409) {
        await fetchState();
      }
      return { ok: false, status: res.status, error: msg };
    }
    state.decidedApprovals.unshift({
      id: approval.id,
      title: approval.conversation_title || approval.conversation_id,
      summary: approval.summary || approval.command || approval.tool,
      decision,
      at: new Date().toTimeString().slice(0, 5),
    });
    if (state.decidedApprovals.length > 20) {
      state.decidedApprovals.length = 20;
    }
    toast(decision === 'allow' ? 'Command approved.' : 'Command denied.');
    await fetchState();
    return { ok: true };
  }

  // Willow Shared Rooms API
  async function fetchRooms() {
    const { res, data } = await apiJSON('/api/willow/rooms');
    if (res.ok && data) {
      state.rooms = Array.isArray(data.rooms) ? data.rooms : [];
      if (!state.activeRoomName && state.rooms.length > 0) {
        state.activeRoomName = state.rooms[0].name;
      }
      notify('rooms');
    }
  }

  async function createRoom(name) {
    const clean = String(name || '').trim();
    if (!clean) return { ok: false, error: 'Room name is required.' };
    const { res, data } = await apiJSON('/api/willow/rooms', {
      method: 'POST',
      body: JSON.stringify({ name: clean }),
    });
    if (!res.ok) {
      const err = data?.error || `Could not create room (${res.status}).`;
      toast(err, 'error');
      return { ok: false, error: err };
    }
    await fetchRooms();
    await selectRoom(clean);
    toast(`Created room "${clean}".`);
    return { ok: true };
  }

  async function fetchRoomView(name, opts = {}) {
    if (!name) return;
    const silent = Boolean(opts.silent);
    if (!silent) {
      state.roomLoading = true;
      notify('rooms');
    }
    const { res, data } = await apiJSON(`/api/willow/rooms/${encodeURIComponent(name)}/view`);
    if (!silent) {
      state.roomLoading = false;
    }
    if (!res.ok || !data) {
      if (!silent) {
        state.roomErrors[name] = data?.error || `Could not load room (${res.status}).`;
        notify('rooms');
      }
      return;
    }
    const prev = state.roomViews[name];
    delete state.roomErrors[name];
    state.roomViews[name] = data;
    if (
      !silent ||
      !prev ||
      prev.digest !== data.digest ||
      prev.event_count !== data.event_count ||
      prev.last_sync_at !== data.last_sync_at ||
      prev.auto_sync !== data.auto_sync
    ) {
      notify('rooms');
    }
  }

  async function selectRoom(name) {
    if (!name) return;
    state.activeRoomName = name;
    notify('rooms');
    await fetchRoomView(name);
  }

  function getRoomDraft(name) {
    return name ? String(state.roomDrafts[name] || '') : '';
  }

  function setRoomDraft(name, text) {
    if (!name) return;
    state.roomDrafts[name] = String(text || '');
  }

  async function postRoomMessage(name, text, author = 'operator', attachments = []) {
    const clean = String(text || '').trim();
    const handles = Array.isArray(attachments)
      ? attachments.map((h) => String(h || '').trim()).filter(Boolean)
      : [];
    if (!name || (!clean && handles.length === 0)) return { ok: false };
    const tempId = `pending-${Date.now()}`;
    const pending = state.roomPending[name] || [];
    const pendingPayload = { text: clean };
    if (handles.length > 0) {
      pendingPayload.attachments = handles;
    }
    pending.push({
      event_id: tempId,
      tempId,
      pending: true,
      author,
      kind: 'human',
      hlc_ms: Date.now(),
      payload: pendingPayload,
    });
    state.roomPending[name] = pending;
    state.roomDrafts[name] = '';
    notify('rooms');

    const postBody = { author, text: clean };
    if (handles.length > 0) {
      postBody.attachments = handles;
    }
    const { res, data } = await apiJSON(`/api/willow/rooms/${encodeURIComponent(name)}/post`, {
      method: 'POST',
      body: JSON.stringify(postBody),
    });
    state.roomPending[name] = (state.roomPending[name] || []).filter((e) => e.tempId !== tempId);
    if (!res.ok) {
      state.roomDrafts[name] = clean;
      state.roomErrors[name] = data?.error || `Post failed (${res.status}). Draft preserved.`;
      toast(state.roomErrors[name], 'error');
      notify('rooms');
      return { ok: false, error: state.roomErrors[name] };
    }
    delete state.roomErrors[name];
    await Promise.all([fetchRoomView(name), fetchRooms()]);
    return { ok: true, data };
  }

  async function expandRoomBlob(name, eventId) {
    const key = `${name}:${eventId}`;
    if (state.roomExpandedBlobs[key]) {
      delete state.roomExpandedBlobs[key];
      notify('rooms');
      return;
    }
    const prefix = String(eventId || '').slice(0, 12);
    const { res, data } = await apiJSON(
      `/api/willow/rooms/${encodeURIComponent(name)}/show/${encodeURIComponent(prefix)}`,
    );
    if (!res.ok || !data) {
      toast(data?.error || 'Could not load full blob.', 'error');
      return;
    }
    state.roomExpandedBlobs[key] = data;
    notify('rooms');
  }

  async function syncRoom(name) {
    if (!name) return { ok: false };
    const { res, data } = await apiJSON(`/api/willow/rooms/${encodeURIComponent(name)}/sync`, {
      method: 'POST',
      body: JSON.stringify({}),
    });
    if (!res.ok) {
      const err = data?.error || `Sync failed (${res.status}).`;
      state.roomErrors[name] = err;
      toast(err, 'error');
      notify('rooms');
      return { ok: false, error: err };
    }
    delete state.roomErrors[name];
    toast(`Synced room "${name}".`);
    await Promise.all([fetchRoomView(name), fetchRooms()]);
    return { ok: true };
  }

  async function discoverBackends() {
    const { res, data } = await apiJSON('/api/backends/discover');
    if (res.ok && data) {
      state.discoveredBackends = data;
      notify('backends');
      return { ok: true, data };
    }
    return { ok: false, error: data?.error || `Backend discovery failed (${res.status}).` };
  }

  async function fetchSystemRAM() {
    if (state.authRequired) return { ok: false };
    try {
      const { res, data } = await apiJSON('/api/system/ram');
      if (res.ok && data && typeof data === 'object') {
        state.systemRam = data;
        notify('ram');
        return { ok: true, data };
      }
      return { ok: false };
    } catch (_) {
      return { ok: false };
    }
  }

  async function fetchSurfaces(roomName = '') {
    if (state.authRequired) return { ok: false, surfaces: [] };
    try {
      const q = roomName ? `?room=${encodeURIComponent(roomName)}` : '';
      const { res, data } = await apiJSON(`/api/surfaces${q}`);
      if (res.ok && data && Array.isArray(data.surfaces)) {
        state.surfaces = data.surfaces;
        notify('surfaces');
        return { ok: true, surfaces: data.surfaces };
      }
      return { ok: false, surfaces: [] };
    } catch (_) {
      return { ok: false, surfaces: [] };
    }
  }

  async function postRoomUIEvent(roomName, uiEvent, text = '', author = 'operator') {
    if (!uiEvent || typeof uiEvent !== 'object') {
      return { ok: false, error: 'Missing ui_event payload.' };
    }
    if (roomName) {
      const { res, data } = await apiJSON(`/api/willow/rooms/${encodeURIComponent(roomName)}/post`, {
        method: 'POST',
        body: JSON.stringify({
          author,
          kind: 'human',
          text: String(text || '').trim(),
          ui_event: uiEvent,
        }),
      });
      if (!res.ok || !data?.ok) {
        const err = data?.error || `Could not post UI event (${res.status}).`;
        toast(err, 'error');
        return { ok: false, error: err };
      }
      await Promise.all([fetchRoomView(roomName), fetchRooms()]);
      return { ok: true, data };
    }
    const sid = encodeURIComponent(String(uiEvent.surface_id || 'surface'));
    const { res, data } = await apiJSON(`/api/surfaces/${sid}/event`, {
      method: 'POST',
      body: JSON.stringify({
        author,
        text: String(text || '').trim(),
        ui_event: uiEvent,
      }),
    });
    if (!res.ok || !data?.ok) {
      const err = data?.error || `Could not submit UI event (${res.status}).`;
      toast(err, 'error');
      return { ok: false, error: err };
    }
    return { ok: true, data };
  }

  async function init() {
    if (loc) {
      const fragTok = extractFragmentToken(loc.hash);
      if (fragTok) {
        if (hist && typeof hist.replaceState === 'function') {
          hist.replaceState(null, '', loc.pathname + loc.search);
        }
        await login(fragTok);
      }
    }
    const ok = await fetchState();
    if (ok) {
      fetchSystemRAM();
      connectWS();
    }
    if (typeof document !== 'undefined' && !pollTimer) {
      pollTimer = setInterval(() => {
        if (!document.hidden && !state.authRequired) {
          fetchState();
        }
      }, 5000);
    }
    if (typeof document !== 'undefined' && !ramTimer) {
      ramTimer = setInterval(() => {
        if (!document.hidden && !state.authRequired) {
          fetchSystemRAM();
        }
      }, 15000);
    }
  }

  return {
    state,
    subscribe,
    onToast,
    toast,
    init,
    login,
    logout,
    fetchState,
    connectWS,
    closeWS,
    selectConversation,
    getDraft,
    setDraft,
    sendPrompt,
    createConversation,
    answerApproval,
    fetchRooms,
    createRoom,
    selectRoom,
    fetchRoomView,
    getRoomDraft,
    setRoomDraft,
    postRoomMessage,
    expandRoomBlob,
    syncRoom,
    discoverBackends,
    fetchSystemRAM,
    fetchSurfaces,
    postRoomUIEvent,
  };
}
