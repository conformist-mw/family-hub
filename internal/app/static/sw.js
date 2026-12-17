// The installed app's service worker. Two jobs, and nothing clever:
//
//  - Open without a network. The shell and its assets are kept from the last
//    visit, so the app starts on the metro and shows what it last knew.
//  - Read without a network. A GET to the API that cannot reach the server is
//    answered from the last good copy, marked X-FH-Offline so the page can say
//    so. Writes are never queued: a visit saved "later" behind the person's
//    back is worse than a clear "no connection".
//
// The network always goes first. The login sits in front of /app, and a
// cached page must never hide an expired session: whatever the network
// answers, a redirect to the login included, is what the page gets.
//
// __V__ is the server's start time, so each deploy starts a fresh cache and
// the previous one is dropped on activation.
const CACHE = 'fh-__V__'
const SHELL = '/app/'

self.addEventListener('install', () => self.skipWaiting())

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys()
      .then((keys) => Promise.all(keys.filter((k) => k.startsWith('fh-') && k !== CACHE).map((k) => caches.delete(k))))
      .then(() => self.clients.claim()),
  )
})

// Only plain, successful, same-origin answers are worth keeping: never a
// redirect to the login, never an error page.
const keepable = (res) => res && res.ok && res.type === 'basic' && !res.redirected

async function remember(key, res) {
  const cache = await caches.open(CACHE)
  await cache.put(key, res)
}

self.addEventListener('fetch', (event) => {
  const req = event.request
  if (req.method !== 'GET') return
  const url = new URL(req.url)
  if (url.origin !== self.location.origin) return

  // The shell: network first, the kept copy when there is no network.
  if (req.mode === 'navigate' && url.pathname === SHELL) {
    event.respondWith(
      fetch(req).then((res) => {
        if (keepable(res)) event.waitUntil(remember(SHELL, res.clone()))
        return res
      }).catch(async () => (await caches.match(SHELL)) || Response.error()),
    )
    return
  }

  // Assets live under /app/assets/<deploy>/, imports included, so a kept copy
  // of one URL never goes stale.
  if (url.pathname.startsWith('/app/assets/') || url.pathname.startsWith('/mini/assets/')) {
    event.respondWith(
      caches.match(req).then((hit) => hit || fetch(req).then((res) => {
        if (keepable(res)) event.waitUntil(remember(req, res.clone()))
        return res
      })),
    )
    return
  }

  // API reads: network first; the last good copy, marked, when it fails.
  if (url.pathname.startsWith('/app/api/')) {
    event.respondWith(
      fetch(req).then((res) => {
        if (keepable(res)) event.waitUntil(remember(req, res.clone()))
        return res
      }).catch(async () => {
        const hit = await caches.match(req)
        if (!hit) return Response.error()
        const headers = new Headers(hit.headers)
        headers.set('X-FH-Offline', '1')
        return new Response(await hit.blob(), { status: hit.status, headers })
      }),
    )
  }
})
