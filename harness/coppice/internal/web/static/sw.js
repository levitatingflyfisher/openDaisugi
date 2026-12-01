import { SHELL, shouldCache } from './sw-policy.js';

const CACHE = 'coppice-shell-v28';

self.addEventListener('install', (e) => {
  e.waitUntil(caches.open(CACHE).then((c) => c.addAll(SHELL)).then(() => self.skipWaiting()));
});

self.addEventListener('activate', (e) => {
  e.waitUntil(
    caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim()),
  );
});

self.addEventListener('fetch', (e) => {
  const url = new URL(e.request.url);
  if (e.request.method !== 'GET' || url.origin !== self.location.origin || !shouldCache(url.pathname)) {
    return;
  }
  const fresh = caches.open(CACHE).then((c) => fetch(e.request).then((res) => {
    c.put(e.request, res.clone());
    return res;
  }));
  e.waitUntil(fresh.catch(() => {}));
  e.respondWith(caches.match(e.request).then((hit) => hit || fresh));
});
