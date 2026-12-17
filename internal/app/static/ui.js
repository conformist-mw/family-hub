import { html, useState, useEffect, useRef } from './vendor/preact-htm.module.js'
import { signIn } from './api.js'
import { IconCalendar, IconAlert, IconBack } from './icons.js'

// Pieces every tab uses.

export function Field({ label, error, children, help }) {
  return html`
    <label class="field">
      <span class="label">${label}</span>
      ${children}
      ${error && html`<span class="field-error">${error}</span>`}
      ${help && html`<span class="help">${help}</span>`}
    </label>`
}

// A gauge with three positions. The server sends ok | low | empty, not a
// number, so the bar says which of the three it is and nothing more precise.
const FILL = { ok: '100%', low: '30%', empty: '0%' }

export function Bar({ state }) {
  return html`
    <div class="bar bar-${state}">
      <div class="bar-fill" style=${{ width: FILL[state] || '0%' }}></div>
    </div>`
}

export function Loading() {
  return html`<div class="state"><p class="state-text">Завантаження…</p></div>`
}

export function Empty({ title, text, action, onAction }) {
  return html`
    <div class="state">
      <span class="state-icon"><${IconCalendar} size=${34} /></span>
      <p class="state-title">${title}</p>
      ${text && html`<p class="state-text">${text}</p>`}
      ${action && html`<button class="btn btn-primary" onClick=${onAction}>${action}</button>`}
    </div>`
}

// 403 is terminal — nothing the person can do about it — so it gets no retry.
export function Failure({ error, onRetry }) {
  return html`
    <div class="state">
      <span class="state-icon" style=${{ color: 'var(--danger)' }}><${IconAlert} /></span>
      <p class="state-title error">${error.message}</p>
      ${error.code === 'session' &&
      html`<button class="btn btn-primary" onClick=${signIn}>Увійти</button>`}
      ${error.code !== 'forbidden' && error.code !== 'session' &&
      html`<button class="btn btn-primary" onClick=${onRetry}>Спробувати ще</button>`}
    </div>`
}

export function Actions({ saving, onCancel, onDelete, deleteLabel = 'Видалити' }) {
  return html`
    <div class="actions">
      <button type="submit" class="btn btn-primary" disabled=${saving}>${saving ? 'Зберігаю…' : 'Зберегти'}</button>
      <button type="button" class="btn" onClick=${onCancel}>Скасувати</button>
    </div>
    ${onDelete &&
    html`<button type="button" class="btn-danger" onClick=${onDelete} disabled=${saving}>${deleteLabel}</button>`}`
}

// The bar over a pushed screen: the way back, and a title where the screen
// does not carry its own. It sticks under the status bar.
export function AppBar({ title, onBack }) {
  return html`
    <header class="appbar">
      <button type="button" class="appbar-back" onClick=${onBack} aria-label="Назад">
        <${IconBack} size=${22} />
        <span>Назад</span>
      </button>
      ${title && html`<span class="appbar-title">${title}</span>`}
    </header>`
}

// Pull down from the very top to reload. An installed app has no reload
// button, and iOS gives a standalone page no pull-to-refresh of its own.
// onRefresh may return a promise; the spinner stays until it settles.
const PULL_TRIGGER = 72
const PULL_MAX = 110

export function PullToRefresh({ onRefresh, children }) {
  const [pull, setPull] = useState(0)
  const [busy, setBusy] = useState(false)
  const start = useRef(null)
  const pullRef = useRef(0)

  useEffect(() => {
    const down = (e) => {
      if (busy || window.scrollY > 0 || e.touches.length !== 1) return
      start.current = e.touches[0].clientY
    }
    const move = (e) => {
      if (start.current === null) return
      const dy = e.touches[0].clientY - start.current
      if (dy <= 0 || window.scrollY > 0) {
        start.current = null
        pullRef.current = 0
        setPull(0)
        return
      }
      // Resistance, so the page follows the finger less and less.
      const p = Math.min(PULL_MAX, dy * 0.5)
      pullRef.current = p
      setPull(p)
      if (e.cancelable) e.preventDefault()
    }
    const up = async () => {
      if (start.current === null) return
      start.current = null
      const p = pullRef.current
      pullRef.current = 0
      setPull(0)
      if (p < PULL_TRIGGER) return
      setBusy(true)
      try { await onRefresh() } finally { setBusy(false) }
    }
    window.addEventListener('touchstart', down, { passive: true })
    window.addEventListener('touchmove', move, { passive: false })
    window.addEventListener('touchend', up)
    window.addEventListener('touchcancel', up)
    return () => {
      window.removeEventListener('touchstart', down)
      window.removeEventListener('touchmove', move)
      window.removeEventListener('touchend', up)
      window.removeEventListener('touchcancel', up)
    }
  }, [busy, onRefresh])

  const shown = busy ? 44 : pull
  const ready = pull >= PULL_TRIGGER
  return html`
    <div class="ptr" style=${{ height: `${shown}px`, transition: pull ? 'none' : 'height 0.2s' }} aria-hidden=${!busy}>
      <span class="ptr-spin ${busy ? 'ptr-busy' : ''}"
        style=${{ transform: busy ? '' : `rotate(${pull * 3}deg)`, opacity: busy || ready ? 1 : pull / PULL_TRIGGER }}></span>
    </div>
    ${children}`
}

// Said when the data on screen came from the phone's own copy because the
// server could not be reached. api.js announces each answer's origin.
export function OfflineBanner() {
  const [offline, setOffline] = useState(false)
  useEffect(() => {
    const on = (e) => setOffline(e.detail)
    window.addEventListener('fh-offline', on)
    return () => window.removeEventListener('fh-offline', on)
  }, [])
  if (!offline) return null
  return html`<div class="offline" role="status">Немає звʼязку — показано збережене</div>`
}
