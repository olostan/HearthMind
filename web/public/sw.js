// App shell only. API responses, media and thumbnails are never intercepted or cached.
const CACHE = 'hm-shell-__BUILD__';
const SHELL = __SHELL__;
// Holds only the chosen interface language, so pushes can be worded in it.
const PREFS = 'hm-prefs';
// Pushes carry no payload by design: the text is fixed and names nothing.
const PUSH_TEXT = {
  en: ['HearthMind', 'There is something new. Open HearthMind to see it.'],
  uk: ['HearthMind', 'Є щось нове. Відкрийте HearthMind, щоб переглянути.'],
};

async function language() {
  try {
    const saved = await (await caches.open(PREFS)).match('/__lang');
    const value = saved && (await saved.text());
    if (value === 'en' || value === 'uk') return value;
  } catch { /* fall back to the browser language */ }
  return self.navigator.language?.startsWith('uk') ? 'uk' : 'en';
}

{
  self.addEventListener('install', (e) => {
    e.waitUntil(caches.open(CACHE).then((c) => c.addAll(SHELL)).then(() => self.skipWaiting()));
  });
  self.addEventListener('activate', (e) => {
    e.waitUntil(caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k !== CACHE && k !== PREFS).map((k) => caches.delete(k))))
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
  self.addEventListener('push', (e) => {
    e.waitUntil(language().then((lang) => self.registration.showNotification(PUSH_TEXT[lang][0], {
      body: PUSH_TEXT[lang][1], lang, icon: '/icon-192.png', tag: 'hearthmind', renotify: true,
    })));
  });
  self.addEventListener('notificationclick', (e) => {
    e.notification.close();
    e.waitUntil(self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then((windows) => {
      const open = windows[0];
      if (!open) return self.clients.openWindow('/notifications');
      open.postMessage({ type: 'open-notifications' });
      return open.focus();
    }));
  });
}
