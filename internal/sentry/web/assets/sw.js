const TSF_PWA_VERSION = '__APP_VER__';
self.addEventListener('install', e => self.skipWaiting());
self.addEventListener('activate', e => e.waitUntil((async () => {
  const keys = await caches.keys();
  await Promise.all(keys.filter(k => k !== 'tsf-pwa-' + TSF_PWA_VERSION).map(k => caches.delete(k)));
  await self.clients.claim();
})()));
/* 不拦截请求: 通知/OTA/页面永远走网络, 避免 PWA 缓存旧版本; 保留 fetch handler 满足可安装条件。 */
self.addEventListener('fetch', () => {});
