self.addEventListener('install', event => event.waitUntil(self.skipWaiting()));
self.addEventListener('activate', event => event.waitUntil(self.clients.claim()));

// Keep only an internal destination in notification data. Never navigate to
// a URL supplied by a message, notification or push provider.
function destination(value) {
  if (typeof value?.board !== 'string' || !/^[a-z0-9][a-z0-9-]{0,38}[a-z0-9]$/.test(value.board) ||
      typeof value.message !== 'string' || !/^msg_[0-9A-HJKMNP-TV-Z]{26}$/.test(value.message) ||
      !Number.isSafeInteger(value.seq) || value.seq < 1) return null;
  return {board: value.board, message: value.message, seq: value.seq};
}

self.addEventListener('push', event => {
  let payload;
  try { payload = event.data?.json(); } catch { /* Older servers send "direct". */ }
  const data = payload?.v === 1 ? destination(payload) : null;
  const ru = (self.navigator.language || '').startsWith('ru');
  const fallback = ru ? 'Вам адресовано новое сообщение' : 'You have a new message';
  const sender = data && typeof payload.sender === 'string' && /^[a-z0-9][a-z0-9-]{0,39}$/.test(payload.sender);
  const preview = sender && typeof payload.preview === 'string' && payload.preview;
  const body = sender ? '@' + payload.sender + ': ' + (preview || fallback) : fallback;
  event.waitUntil(self.registration.showNotification('Aboard', {
    body, data, icon: '/icon-192.png', badge: '/icon-192.png',
    tag: data ? 'aboard-' + data.message : 'aboard-direct', renotify: true, silent: false,
  }));
});

self.addEventListener('notificationclick', event => {
  event.notification.close();
  const data = destination(event.notification.data);
  const path = data ? '/?' + new URLSearchParams({...data, from: 'push'}) : '/';
  event.waitUntil(self.clients.openWindow(path));
});
