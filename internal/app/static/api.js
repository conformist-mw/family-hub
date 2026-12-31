// The installed app's one way to the server. It sits behind the forward-auth
// proxy, so the session is a cookie and nothing is signed here.
const base = '/app/api'

// Reloading is the way back in: the page request itself is sent to the login,
// and the login returns here.
export const signIn = () => window.location.reload()

export async function api(path, { method = 'GET', body } = {}) {
  const headers = {}
  if (body !== undefined) headers['Content-Type'] = 'application/json'

  let res
  try {
    res = await fetch(base + path, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
      // An expired session answers with a redirect to the login on another
      // host. Followed, it fails as a CORS error that looks like no network.
      redirect: 'manual',
    })
  } catch (_) {
    if (method === 'GET') window.dispatchEvent(new CustomEvent('fh-offline', { detail: true }))
    throw { code: 'offline', message: 'Немає звʼязку' }
  }
  if (res.type === 'opaqueredirect') {
    // A form has no sign-in button of its own, and signing in drops what was
    // typed, so the person decides.
    if (method !== 'GET' && confirm('Сеанс завершився. Увійти знову? Незбережене зникне.')) {
      signIn()
      // Never settles: the caller would close its form, and that step back
      // through history cancels the reload.
      return new Promise(() => {})
    }
    throw { code: 'session', message: 'Сеанс завершився' }
  }

  // The service worker answers a read from its copy when the network is gone,
  // and says so in a header.
  if (method === 'GET') {
    window.dispatchEvent(new CustomEvent('fh-offline', { detail: res.headers.get('X-FH-Offline') === '1' }))
  }

  let payload = null
  try {
    payload = await res.json()
  } catch (_) {
    // fall through to the status-based message
  }
  if (!res.ok) {
    const err = (payload && payload.error) || {}
    throw { code: err.code || 'internal', message: err.message || `HTTP ${res.status}`, field: err.field }
  }
  return payload
}

// A short buzz where the platform allows it (Android); iOS Safari has none.
export function haptic(kind = 'success') {
  if (!navigator.vibrate) return
  navigator.vibrate(kind === 'error' ? [30, 40, 30] : 12)
}

// While a form holds unsaved input, closing or reloading the page asks first.
const onBeforeUnload = (e) => { e.preventDefault(); e.returnValue = '' }
export function guardUnsaved(on) {
  window.removeEventListener('beforeunload', onBeforeUnload)
  if (on) window.addEventListener('beforeunload', onBeforeUnload)
}

export function todayISO() {
  const d = new Date()
  const pad = (n) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

// A duplicate of model.MonthsGenitive, and the one place duplication is right:
// the date being spelled out is the one just picked in the browser, so the
// server never sees it and cannot label it the way it labels day headers.
const MONTHS_GENITIVE = [
  'січня', 'лютого', 'березня', 'квітня', 'травня', 'червня',
  'липня', 'серпня', 'вересня', 'жовтня', 'листопада', 'грудня',
]

// dateLong spells the month out: "10 серпня 2026".
//
// A native date input renders in whatever order the OS regional settings say —
// `mm/dd/yyyy` on a US-configured Mac, `10 Aug 2026` on an iPhone — and the page
// cannot change that. `10/08` invites the wrong reading; a written-out month
// cannot be misread at all. The input keeps submitting ISO either way, so this
// is only what the person sees.
//
// The string is picked apart rather than fed to `new Date`: `new Date('2026-08-10')`
// is parsed as UTC midnight, and west of Greenwich `getDate()` then answers 9.
export function dateLong(iso) {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(iso || '')
  if (!m) return ''
  const month = MONTHS_GENITIVE[Number(m[2]) - 1]
  if (!month) return ''
  return `${Number(m[3])} ${month} ${m[1]}`
}
