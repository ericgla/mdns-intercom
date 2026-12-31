// Shows calls and broadcasts as notifications while the page is closed or in the background, and keeps a
// copy of the page so that it opens, and reconnects by itself, away from home.
const copy = 'page-1';
self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', event => event.waitUntil(self.clients.claim()));

async function fresh(request) {
  const response = await fetch(request, {signal: AbortSignal.timeout(5000)});
  if (response.ok) await (await caches.open(copy)).put(request, response.clone());
  return response;
}

self.addEventListener('fetch', event => {
  const {request} = event;
  const url = new URL(request.url);
  if (request.method !== 'GET' || url.origin !== location.origin) return;
  if (request.mode === 'navigate') {
    if (url.pathname !== '/') return;
    event.respondWith(fresh('/').catch(async error => {
      const saved = await caches.match('/');
      if (saved) return saved;
      throw error;
    }));
  } else if (url.pathname.startsWith('/assets/')) {
    // These names change with their contents, so a copy is never out of date.
    event.respondWith(caches.match(request).then(saved => saved || fresh(request)));
  } else if (/^\/(theme|pcm-worklet)\.js$|^\/favicon\.svg$/.test(url.pathname)) {
    event.respondWith(fresh(request).catch(() => caches.match(request)));
  }
});

// Saves everything the current page needs and drops files that only older versions used.
async function saveCopy() {
  const cache = await caches.open(copy);
  const page = await fetch('/');
  const html = await page.clone().text();
  const current = [...html.matchAll(/(?:src|href)="(\/[^"]+\.(?:js|css|svg))"/g)].map(match => match[1]);
  await cache.addAll([...current, '/pcm-worklet.js']);
  await cache.put('/', page);
  for (const request of await cache.keys()) {
    const {pathname} = new URL(request.url);
    if (/\.(js|css)$/.test(pathname) && pathname !== '/pcm-worklet.js' && !current.includes(pathname)) await cache.delete(request);
  }
}
self.addEventListener('message', event => {
  if (event.data === 'save') event.waitUntil(saveCopy().catch(() => {}));
});

// The tag alone should replace an older notification, but on iPhones both stay, so this closes the older one first.
async function show(title, options) {
  try {
    const shown = await self.registration.getNotifications();
    for (const older of shown) if (older.tag === options.tag) older.close();
  } catch { /* the new one matters more */ }
  await self.registration.showNotification(title, options);
}

self.addEventListener('push', event => {
  let message = {};
  try { message = event.data.json(); } catch { /* shown as a generic notification */ }
  const from = message.from || 'Another device';
  const [title, body] = {
    call: [from + ' is calling', 'Tap to open the intercom and answer.'],
    missed: ['Missed call from ' + from, 'Tap to see missed calls.'],
    broadcast: ['Broadcast from ' + from, message.text || 'Tap to listen to the recording.'],
    test: ['Notifications are on', 'Calls and broadcasts to this device will look like this.'],
  }[message.type] || ['mDNS Intercom', 'Tap to open the intercom.'];
  event.waitUntil(Promise.all([
    // The shared tag lets a missed call replace the notification of the call.
    show(title, {
      body, tag: message.type === 'broadcast' ? 'broadcast-' + message.id : 'call', renotify: true, icon: '/icon-192.png', timestamp: message.time,
      requireInteraction: message.type === 'call',
      ...(message.type === 'call' && {vibrate: [400, 200, 400, 200, 400, 200, 400]}),
    }),
    message.missed ? navigator.setAppBadge?.(message.missed) : undefined,
  ]));
});

self.addEventListener('notificationclick', event => {
  event.notification.close();
  event.waitUntil((async () => {
    const [page] = await self.clients.matchAll({type: 'window', includeUncontrolled: true});
    if (!page) return self.clients.openWindow('/');
    page.postMessage('opened');
    return page.focus();
  })());
});
