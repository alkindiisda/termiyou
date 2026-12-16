// Termiyou service worker: caches the static app shell only.
// /api/, /ws/, /g/ and every non-GET request go straight to the network and
// are never cached. Shell files are fetched network first and cached for
// offline use only.
const VERSION = 'v21';
const CACHE = 'termiyou-shell-' + VERSION;
const SHELL = [
  '/',
  '/index.html',
  '/app.css',
  '/manifest.webmanifest',
  '/icons/icon.svg',
  '/icons/icon-maskable.svg',
  '/vendor/xterm.css',
  '/vendor/xterm.js',
  '/vendor/addon-fit.js',
  '/vendor/addon-web-links.js',
  '/vendor/addon-search.js',
  '/vendor/qrcode.js',
  '/js/core.js',
  '/js/native.js',
  '/js/vault.js',
  '/js/sync.js',
  '/js/import.js',
  '/js/replay.js',
  '/js/autocomplete.js',
  '/js/touchselect.js',
  '/js/terminal.js',
  '/js/sftp.js',
  '/js/main.js',
];
const NEVER = ['/api/', '/ws/', '/g/'];

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches.open(CACHE)
      .then((c) => c.addAll(SHELL.map((u) => new Request(u, { cache: 'reload' }))))
      .then(() => self.skipWaiting())
  );
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim())
  );
});

self.addEventListener('fetch', (event) => {
  const req = event.request;
  if (req.method !== 'GET') return;
  const url = new URL(req.url);
  if (url.origin !== self.location.origin) return;
  if (NEVER.some((p) => url.pathname.startsWith(p))) return;
  if (url.pathname === '/sw.js') return;

  // Page loads: network first, the cached shell only when offline.
  if (req.mode === 'navigate') {
    if (url.pathname !== '/' && url.pathname !== '/index.html') return;
    event.respondWith(
      fetch(req).catch(() => caches.match('/index.html').then((r) => r || Response.error()))
    );
    return;
  }

  // Shell files: network first so a new deployment shows up on the next
  // load; the cached copy is only used when the server cannot be reached.
  if (!SHELL.includes(url.pathname)) return;
  event.respondWith(
    caches.open(CACHE).then((cache) =>
      fetch(req, { cache: 'no-cache' }).then((res) => {
        if (res.ok) cache.put(req, res.clone());
        return res;
      }).catch(() => cache.match(req).then((hit) => hit || Response.error()))
    )
  );
});
