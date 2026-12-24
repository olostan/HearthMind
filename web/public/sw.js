// App shell only. API responses, media and thumbnails are never intercepted or cached.
const CACHE = 'hm-shell-__BUILD__';
const SHELL = __SHELL__;

{
  self.addEventListener('install', (e) => {
    e.waitUntil(caches.open(CACHE).then((c) => c.addAll(SHELL)).then(() => self.skipWaiting()));
  });
  self.addEventListener('activate', (e) => {
    e.waitUntil(caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim()));
  });
  self.addEventListener('fetch', (e) => {
    const url = new URL(e.request.url);
    if (e.request.method !== 'GET' || url.origin !== self.location.origin) return;
    if (e.request.mode === 'navigate' && !/^\/(api|internal|healthz|readyz|metrics)(\/|$)/.test(url.pathname)) {
      e.respondWith(fetch(e.request).catch(() => caches.match('/index.html')));
    } else if (SHELL.includes(url.pathname)) {
      e.respondWith(caches.match(url.pathname).then((hit) => hit || fetch(e.request)));
    }
  });
}
