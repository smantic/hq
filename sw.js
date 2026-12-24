// Shows a card's push as a notification of its question alone; tapping it opens a fresh queue at that card.
self.addEventListener('push', event => {
  const card = event.data.json();
  event.waitUntil(self.registration.showNotification(card.title, {data: card.url}));
});
self.addEventListener('notificationclick', event => {
  event.notification.close();
  event.waitUntil(clients.openWindow(event.notification.data));
});
