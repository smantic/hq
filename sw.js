// Shows a card's push as a notification; tapping it opens a fresh queue at that card.
self.addEventListener('push', event => {
  const card = event.data.json();
  event.waitUntil(self.registration.showNotification(card.title, {body: card.body, data: card.url, icon: '/icon-192.png'}));
});
// A tap opens only a page of hq's own, and the Queue for an address that is not one.
self.addEventListener('notificationclick', event => {
  event.notification.close();
  let page = '/';
  try {
    const sent = new URL(event.notification.data, self.location);
    if (sent.origin === self.location.origin) page = sent.href;
  } catch {}
  event.waitUntil(clients.openWindow(page));
});
// A page opened while hq cannot answer, as while it restarts, says so in place of the browser's error,
// and loads itself again every few seconds until hq answers. A reload keeps the card its address names.
const away = '<!doctype html><html lang="en"><meta charset="utf-8">' +
  '<meta name="viewport" content="width=device-width, initial-scale=1"><title>hq · cannot be reached</title>' +
  '<style>body { max-width: 42rem; margin: 0 auto; padding: 28px 20px; background: #f4f5f7; color: #14161b; ' +
  'font: 15px/1.45 system-ui, sans-serif; } h1 { margin: 0 0 12px; font-size: 28px; line-height: 1.1; ' +
  'letter-spacing: -0.02em; } p { color: #5a6172; }</style>' +
  '<h1>hq cannot be reached</h1><p>It may be restarting, or this device may be off the network hq is on. ' +
  'This page tries again every few seconds, and shows what you opened once hq answers.</p>' +
  '<script>setTimeout(() => location.reload(), 3000)</script>';
self.addEventListener('fetch', event => {
  if (event.request.mode !== 'navigate' || event.request.method !== 'GET') return;
  event.respondWith(fetch(event.request).catch(() =>
    new Response(away, {status: 503, headers: {'Content-Type': 'text/html; charset=utf-8'}})));
});
