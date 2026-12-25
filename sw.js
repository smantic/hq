// Shows a card's push as a notification; tapping it opens a fresh queue at that card.
self.addEventListener('push', event => {
  const card = event.data.json();
  event.waitUntil(self.registration.showNotification(card.title, {body: card.body, data: card.url}));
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
