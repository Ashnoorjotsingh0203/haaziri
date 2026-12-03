const FACE_CACHE_NAME = 'haaziri-face-models-v1';
const HUMAN_CDN_PREFIX = 'https://cdn.jsdelivr.net/npm/@vladmandic/human@3.3.6/';

self.addEventListener('install', (event) => {
  self.skipWaiting();
});

self.addEventListener('activate', (event) => {
  event.waitUntil(self.clients.claim());
});

self.addEventListener('push', (event) => {
  let data = {};
  if (event.data) {
    try {
      data = event.data.json();
    } catch (e) {
      data = { title: 'Haaziri Punch Alert', body: event.data.text() };
    }
  }

  const title = data.title || 'Haaziri — Worker Punch';
  const body = data.body || data.message || 'A worker punched at the factory gate.';
  const companyCode = data.company_code || 'APEX-882';
  const tag = 'haaziri-punch-' + (data.punch_id || data.id || Date.now());
  const targetUrl = `/dashboard?code=${encodeURIComponent(companyCode)}&tab=gate`;

  const showPromise = self.registration.showNotification(title, {
    body,
    icon: '/assets/apple-touch-icon.png',
    badge: '/assets/favicon-32x32.png',
    tag,
    renotify: true,
    requireInteraction: true,
    vibrate: [250, 100, 250, 100, 350],
    data: {
      url: targetUrl,
      company_code: companyCode,
      notification: data
    }
  });

  const broadcastPromise = self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then((clients) => {
    clients.forEach((client) => {
      client.postMessage({
        type: 'HAAZIRI_PUNCH',
        notification: data
      });
    });
  });

  event.waitUntil(Promise.all([showPromise, broadcastPromise]));
});

self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  const payload = event.notification.data || {};
  const targetUrl = payload.url || '/dashboard';
  const companyCode = payload.company_code || '';

  event.waitUntil(
    self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then((clients) => {
      for (const client of clients) {
        if (client.url && client.url.includes('/dashboard')) {
          client.postMessage({
            type: 'HAAZIRI_FOCUS_COMPANY',
            company_code: companyCode,
            tab: 'gate'
          });
          if ('focus' in client) return client.focus();
        }
      }
      if (self.clients.openWindow) {
        return self.clients.openWindow(targetUrl);
      }
    })
  );
});

self.addEventListener('fetch', (event) => {
  const req = event.request;
  if (!req || req.method !== 'GET' || !req.url || !req.url.startsWith(HUMAN_CDN_PREFIX)) {
    return;
  }

  event.respondWith(
    caches.open(FACE_CACHE_NAME).then((cache) =>
      cache.match(req).then((cached) => {
        if (cached) {
          return cached;
        }
        return fetch(req).then((networkResponse) => {
          if (networkResponse && networkResponse.ok) {
            cache.put(req, networkResponse.clone()).catch(() => {});
          }
          return networkResponse;
        });
      })
    )
  );
});
