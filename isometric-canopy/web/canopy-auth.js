/* The daemon's token. Its start link carries it as #token=..., which a browser
 * never sends to a server. It is kept for this origin and goes to this origin only.
 */
(function () {
  'use strict';
  const KEY = 'canopy_token';
  let token = '';
  try {
    token = localStorage.getItem(KEY) || '';
  } catch (_) {}

  const parts = location.hash.slice(1).split('&');
  const given = parts.find((p) => p.startsWith('token='));
  if (given) {
    try {
      token = decodeURIComponent(given.slice(6));
      localStorage.setItem(KEY, token);
    } catch (_) {}
    const rest = parts.filter((p) => p !== given).join('&');
    history.replaceState(null, '', location.pathname + location.search + (rest ? `#${rest}` : ''));
  }

  const unauthorized = 'Open the link the daemon printed when it started';

  function authFetch(path, init) {
    const url = new URL(path, location.href);
    const headers = new Headers((init && init.headers) || {});
    if (token && url.origin === location.origin) headers.set('Authorization', `Bearer ${token}`);
    return fetch(url, { ...(init || {}), headers });
  }

  /* A page cannot set a header on a WebSocket, so the token goes as a subprotocol. */
  function wsProtocols() {
    const hex = Array.from(new TextEncoder().encode(token), (b) => b.toString(16).padStart(2, '0')).join('');
    return hex ? ['canopy.v1', `canopy.token.${hex}`] : ['canopy.v1'];
  }

  /* Server-sent events over fetch: EventSource cannot set a header. */
  async function stream(path, onOpen, onEvent) {
    const res = await authFetch(path, { headers: { Accept: 'text/event-stream' } });
    if (!res.ok) throw Object.assign(new Error(`HTTP ${res.status}`), { status: res.status });
    onOpen();
    const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
    let buf = '';
    for (;;) {
      const { done, value } = await reader.read();
      if (done) return;
      buf += value;
      let end;
      while ((end = buf.indexOf('\n\n')) >= 0) {
        const lines = buf.slice(0, end).split('\n');
        buf = buf.slice(end + 2);
        const type = (lines.find((l) => l.startsWith('event:')) || 'event: message').slice(6).trim();
        const data = lines.filter((l) => l.startsWith('data:')).map((l) => l.slice(5).trimStart()).join('\n');
        if (data) onEvent(type, data);
      }
    }
  }

  /* Images and links cannot carry the header either: elements marked with
   * data-media get their file through authFetch, as a blob kept for the page. */
  const blobs = new Map();
  function blobUrl(path) {
    if (!blobs.has(path)) {
      const got = authFetch(path).then(async (res) => {
        if (!res.ok) throw new Error(`HTTP ${res.status}`);
        return URL.createObjectURL(await res.blob());
      });
      got.catch(() => blobs.delete(path));
      blobs.set(path, got);
    }
    return blobs.get(path);
  }
  function loadMedia(root) {
    root.querySelectorAll('[data-media]').forEach((el) => {
      const path = el.getAttribute('data-media');
      el.removeAttribute('data-media');
      blobUrl(path)
        .then((url) => {
          if (el.tagName === 'A') el.href = url;
          else el.src = url;
        })
        .catch(() => {});
    });
  }

  window.canopyAuth = { fetch: authFetch, wsProtocols, stream, loadMedia, unauthorized };
})();
