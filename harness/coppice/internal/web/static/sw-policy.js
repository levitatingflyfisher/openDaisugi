// The shell is cached so the app opens offline. Live state, PTY frames,
// approvals, and lazy-loaded Canopy WebP packs stay out of the install list.
export const SHELL = [
  '/',
  '/styles.css',
  '/core/bus.js',
  '/core/grid.js',
  '/core/kyoto_composer.js',
  '/core/liquid_surface.js',
  '/core/media_tray.js',
  '/core/shell.js',
  '/core/speedrun.js',
  '/views/workbench.js',
  '/views/approvals.js',
  '/views/rooms.js',
  '/views/fleet.js',
  '/views/canopy.js',
  '/sw-policy.js',
  '/manifest.webmanifest',
  '/icons/icon-192.png',
  '/icons/icon-512.png',
];

export function shouldCache(path) {
  return SHELL.includes(path);
}
