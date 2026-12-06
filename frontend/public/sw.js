// No fetch handler on purpose: the app is never cached or served offline here.
self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', (event) => event.waitUntil(self.clients.claim()));

self.addEventListener('push', (event) => {
    let msg = {};
    try { msg = event.data ? event.data.json() : {}; } catch { /* fall through to defaults */ }
    // iOS requires every push to show a notification, so always show one.
    event.waitUntil(self.registration.showNotification(msg.title || 'ArrGo', {
        body: msg.body || '',
        tag: msg.tag || undefined,
        icon: '/static/icon-192.png',
        data: { url: msg.url || '#home' },
    }));
});

self.addEventListener('notificationclick', (event) => {
    event.notification.close();
    const hash = (event.notification.data && event.notification.data.url) || '#home';
    event.waitUntil((async () => {
        const open = await self.clients.matchAll({ type: 'window', includeUncontrolled: true });
        const client = open[0];
        if (client) {
            await client.focus();
            // navigate() may reject for uncontrolled clients; the hash change is enough for the SPA.
            return client.navigate(new URL('/' + hash, self.location.origin).href).catch(() => undefined);
        }
        return self.clients.openWindow('/' + hash);
    })());
});
