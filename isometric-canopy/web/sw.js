/* Canopy Pristine v8.5 Service Worker
 * Strategy:
 *  - Cache-first (with background refresh) for app shell, icons, Walk 3D XR,
 *    Mediterranean-Martian Villa atlas (14 sprites + 9 terrain tiles), and
 *    Kyoto Zen Garden atlas (6 sprites + 9 terrain tiles) + skin manifests
 *  - Network-first (with cached fallback + clean offline JSON) for /api/* and snapshot JSON
 *  - Zero external CDNs, zero crashes when offline
 */

const CACHE_VERSION = 'isometric-canopy-v1';
const SHELL_ASSETS = [
  './',
  './index.html',
  './walk-xr.html',
  './manifest.webmanifest',
  './demo-snapshot.json',
  './pando-demo-tree.json',
  './assets/icons/icon.svg',
  './assets/icons/icon-192.png',
  './assets/icons/icon-512.png',
  './assets/trees/trees.json',
  './assets/trees/tree_red_maple.webp',
  './assets/trees/tree_stone_pine.webp',
  './assets/trees/tree_courtyard_oak.webp',
  './assets/trees/tree_weeping_willow.webp',
  './assets/trees/tree_autumn_maple_gold.webp',
  './assets/biome/biome.json',
  './assets/biome/rock_mossy_outcrop.webp',
  './assets/biome/rock_garden_stones.webp',
  './assets/biome/path_flagstone_a.webp',
  './assets/biome/path_flagstone_b.webp',
  './assets/biome/meadow_grass_tuft.webp',
  './assets/biome/moss_cushion_patch.webp',
  './assets/biome/wildflowers_lavender.webp',
  './assets/biome/wildflowers_warm.webp',
  './assets/biome/roman_low_wall_lantern.webp',
  './skins/registry.json',
  './skins/mediterranean-martian/skin.json',
  './skins/kyoto-garden/skin.json',
  './assets/sprites/sprites.json',
  './assets/sprites/b01.webp',
  './assets/sprites/b02.webp',
  './assets/sprites/b03.webp',
  './assets/sprites/b04.webp',
  './assets/sprites/b05.webp',
  './assets/sprites/b06.webp',
  './assets/sprites/b07.webp',
  './assets/sprites/b08.webp',
  './assets/sprites/b09.webp',
  './assets/sprites/b10.webp',
  './assets/sprites/b11.webp',
  './assets/sprites/b12.webp',
  './assets/sprites/b13.webp',
  './assets/sprites/b14.webp',
  './assets/terrain/terrain.json',
  './assets/terrain/meadow_a.webp',
  './assets/terrain/meadow_b.webp',
  './assets/terrain/plaza.webp',
  './assets/terrain/water.webp',
  './assets/terrain/meadow_terrace.webp',
  './assets/terrain/parcel_survey.webp',
  './assets/terrain/grove_trees.webp',
  './assets/terrain/grove_small.webp',
  './assets/terrain/grove_cypress.webp',
  './skins/kyoto-garden/sprites/sprites.json',
  './skins/kyoto-garden/sprites/k01.webp',
  './skins/kyoto-garden/sprites/k02.webp',
  './skins/kyoto-garden/sprites/k03.webp',
  './skins/kyoto-garden/sprites/k04.webp',
  './skins/kyoto-garden/sprites/k05.webp',
  './skins/kyoto-garden/sprites/k06.webp',
  './skins/kyoto-garden/terrain/terrain.json',
  './skins/kyoto-garden/terrain/meadow_a.webp',
  './skins/kyoto-garden/terrain/meadow_b.webp',
  './skins/kyoto-garden/terrain/plaza.webp',
  './skins/kyoto-garden/terrain/water.webp',
  './skins/kyoto-garden/terrain/meadow_terrace.webp',
  './skins/kyoto-garden/terrain/parcel_survey.webp',
  './skins/kyoto-garden/terrain/grove_trees.webp',
  './skins/kyoto-garden/terrain/grove_small.webp',
  './skins/kyoto-garden/terrain/grove_cypress.webp'
];

self.addEventListener('install', (event) => {
  event.waitUntil((async () => {
    const cache = await caches.open(CACHE_VERSION);
    await Promise.allSettled(
      SHELL_ASSETS.map(async (assetUrl) => {
        try {
          const req = new Request(assetUrl, { cache: 'reload' });
          const res = await fetch(req);
          if (res && res.ok) {
            await cache.put(assetUrl, res.clone());
          }
        } catch (_) {
          // Ignore individual fetch errors during offline install
        }
      })
    );
    await self.skipWaiting();
  })());
});

self.addEventListener('activate', (event) => {
  event.waitUntil((async () => {
    const keys = await caches.keys();
    await Promise.all(
      keys
        .filter((key) => (key.startsWith('isometric-canopy-') || key.startsWith('canopy-pristine-')) && key !== CACHE_VERSION)
        .map((key) => caches.delete(key))
    );
    await self.clients.claim();
  })());
});

self.addEventListener('message', (event) => {
  if (event.data && event.data.type === 'SKIP_WAITING') {
    self.skipWaiting();
  }
});

self.addEventListener('fetch', (event) => {
  const req = event.request;
  if (req.method !== 'GET') return;

  const url = new URL(req.url);
  if (url.origin !== self.location.origin) {
    // External bridge requests (e.g. Tailscale or 127.0.0.1:8096) go straight to network
    return;
  }

  // Network-first for live daemon API routes (completely bypass SW for async chat job polling & SSE streams!)
  if (url.pathname.includes('/api/')) {
    if (
      url.pathname.includes('/api/chat/job/') ||
      (req.headers.get('Accept') || '').includes('text/event-stream')
    ) {
      return;
    }
    event.respondWith((async () => {
      try {
        const netRes = await fetch(req);
        if (netRes && netRes.ok) {
          const cache = await caches.open(CACHE_VERSION);
          cache.put(req, netRes.clone()).catch(() => {});
        }
        return netRes;
      } catch (_) {
        const cached = await caches.match(req);
        if (cached) return cached;
        return new Response(
          JSON.stringify({ ok: false, offline: true, error: 'Offline: Canopy daemon unreachable' }),
          { status: 503, headers: { 'Content-Type': 'application/json' } }
        );
      }
    })());
    return;
  }

  // Network-first for dynamic snapshot & skin registry manifests
  if (
    url.pathname.endsWith('demo-snapshot.json') ||
    url.pathname.endsWith('memory-palace-manifest.json') ||
    url.pathname.endsWith('/skins/registry.json')
  ) {
    event.respondWith((async () => {
      try {
        const netRes = await fetch(req);
        if (netRes && netRes.ok) {
          const cache = await caches.open(CACHE_VERSION);
          cache.put(req, netRes.clone()).catch(() => {});
        }
        return netRes;
      } catch (_) {
        const fallbackKey = url.pathname.endsWith('demo-snapshot.json')
          ? './demo-snapshot.json'
          : (url.pathname.endsWith('/skins/registry.json') ? './skins/registry.json' : './memory-palace-manifest.json');
        const cached = (await caches.match(req, { ignoreSearch: true })) || (await caches.match(fallbackKey));
        if (cached) return cached;
        return new Response('{}', { status: 503, headers: { 'Content-Type': 'application/json' } });
      }
    })());
    return;
  }

  // Cache-first for sprites, terrain tiles, skins, icons, manifest, and app shell
  event.respondWith((async () => {
    const cached = await caches.match(req, { ignoreSearch: req.mode === 'navigate' });
    if (cached) {
      event.waitUntil((async () => {
        try {
          const fresh = await fetch(req);
          if (fresh && fresh.ok) {
            const cache = await caches.open(CACHE_VERSION);
            await cache.put(req, fresh.clone());
          }
        } catch (_) {}
      })());
      return cached;
    }

    try {
      const netRes = await fetch(req);
      if (netRes && netRes.ok) {
        const cache = await caches.open(CACHE_VERSION);
        cache.put(req, netRes.clone()).catch(() => {});
      }
      return netRes;
    } catch (_) {
      if (req.mode === 'navigate') {
        const fallback = await caches.match('./index.html') || await caches.match('./');
        if (fallback) return fallback;
      }
      return new Response('Offline', { status: 503, headers: { 'Content-Type': 'text/plain' } });
    }
  })());
});
