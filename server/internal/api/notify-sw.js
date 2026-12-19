self.addEventListener('install',e=>e.waitUntil(self.skipWaiting()));
self.addEventListener('activate',e=>e.waitUntil(self.clients.claim()));
self.addEventListener('push',e=>{
 const ru=(self.navigator.language||'').startsWith('ru');
 e.waitUntil(self.registration.showNotification('Aboard',{body:ru?'Вам адресовано новое сообщение':'You have a new message',icon:'/icon-192.png',badge:'/icon-192.png',tag:'aboard-direct',renotify:true,silent:false}))
});
self.addEventListener('notificationclick',e=>{
 e.notification.close();
 e.waitUntil(self.clients.openWindow('/'))
});
