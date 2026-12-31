import { html, useState, useEffect } from './vendor/preact-htm.module.js'
import { api, haptic, guardUnsaved, dateLong } from './api.js'
import { Loading, Failure, Field, Actions } from './ui.js'
import { IconChevron, IconPlus } from './icons.js'

// Заняття beyond the schedule: the journal of visits with its form, and the
// payments list. Every label comes from the server; the client groups rows by
// the day label it was given and never parses a date itself.

const STATUS_PILL = { done: 'pill-done', skipped: 'pill-skipped', cancelled: 'pill-cancelled', rescheduled: 'pill-rescheduled' }

// Rows that came in pages, kept in order, with the filter they were asked for.
function usePaged(path, filter) {
  const [state, setState] = useState({ phase: 'loading', items: [] })
  const query = (offset) => {
    const q = new URLSearchParams()
    for (const [k, v] of Object.entries(filter)) if (v) q.set(k, v)
    if (offset) q.set('offset', offset)
    return `${path}?${q}`
  }
  const load = async () => {
    setState((s) => ({ ...s, phase: s.data ? 'refresh' : 'loading' }))
    try {
      const data = await api(query(0))
      setState({ phase: 'ready', data, items: data.items, more: data.more })
    } catch (error) {
      setState({ phase: 'error', error, items: [] })
    }
  }
  const more = async () => {
    setState((s) => ({ ...s, loadingMore: true }))
    try {
      const data = await api(query(state.items.length))
      setState((s) => ({ ...s, items: [...s.items, ...data.items], more: data.more, loadingMore: false }))
    } catch {
      setState((s) => ({ ...s, loadingMore: false }))
    }
  }
  useEffect(() => { load() }, [path, ...Object.values(filter)])
  return { state, load, more }
}

function groupByDay(items) {
  const days = []
  for (const it of items) {
    const last = days[days.length - 1]
    if (last && last.label === it.dayLabel) last.items.push(it)
    else days.push({ label: it.dayLabel, items: [it] })
  }
  return days
}

function DayHead({ label }) {
  const at = label.indexOf(', ')
  const head = at < 0 ? label : label.slice(0, at)
  const rest = at < 0 ? '' : label.slice(at + 2)
  return html`
    <h2 class="day-label">
      <span class=${head === 'Сьогодні' ? 'day-today' : ''}>${head}</span>
      ${rest && html`<span class="day-date">${rest}</span>`}
    </h2>`
}

// A row of filter chips: "усі" and one per option.
function FilterChips({ options, value, onPick, all = 'усі' }) {
  return html`
    <div class="chips chips-scroll">
      <button class="chip ${!value ? 'chip-on' : ''}" onClick=${() => onPick('')}>${all}</button>
      ${options.map(
        (o) => html`
          <button key=${o.id} class="chip ${String(value) === String(o.id) ? 'chip-on' : ''}"
            onClick=${() => onPick(o.id)}>${o.name}</button>`,
      )}
    </div>`
}

function MoreButton({ state, onMore }) {
  if (!state.more) return null
  return html`
    <button class="btn btn-more" disabled=${state.loadingMore} onClick=${onMore}>
      ${state.loadingMore ? 'Завантаження…' : 'Показати ще'}
    </button>`
}

// ── visits ───────────────────────────────────────────────────────────────────

let visitFilter = { person: '', status: '' }

export function VisitList({ onOpen, onAdd }) {
  const [filter, setFilter] = useState(visitFilter)
  const { state, load, more } = usePaged('/lessons/visits', filter)
  const pick = (patch) => setFilter((f) => (visitFilter = { ...f, ...patch }))

  if (state.phase === 'loading') return html`<${Loading} />`
  if (state.phase === 'error') return html`<${Failure} error=${state.error} onRetry=${load} />`
  const d = state.data

  return html`
    <main class="screen screen-fab">
      <h1 class="screen-title">Візити</h1>
      <${FilterChips} options=${d.persons} value=${filter.person} onPick=${(person) => pick({ person })} />
      <${FilterChips} options=${d.statuses.map((s) => ({ id: s.code, name: s.label }))} value=${filter.status}
        all="усі статуси" onPick=${(status) => pick({ status })} />

      ${state.items.length === 0 && html`<p class="sec-empty">Записів немає</p>`}
      ${groupByDay(state.items).map(
        (day) => html`
          <section class="day" key=${day.label}>
            <${DayHead} label=${day.label} />
            <div class="card card-rows">
              ${day.items.map(
                (v) => html`
                  <button class="row row-top" key=${v.id} onClick=${() => onOpen(v)}>
                    <div class="row-main">
                      <div class="line">
                        <span class="title">${v.course}</span>
                        <span class="pill ${STATUS_PILL[v.status] || ''}">${v.statusLabel}</span>
                      </div>
                      <span class="person">${v.person}</span>
                      ${v.comment && html`<span class="note">${v.comment}</span>`}
                    </div>
                    <span class="chev"><${IconChevron} /></span>
                  </button>`,
              )}
            </div>
          </section>`,
      )}
      <${MoreButton} state=${state} onMore=${more} />
      <button class="fab" onClick=${onAdd} aria-label="Додати візит"><${IconPlus} /> Візит</button>
    </main>`
}

export function VisitForm({ visit, onSaved, onCancel }) {
  const [state, setState] = useState({ phase: 'loading' })
  const [values, setValues] = useState(null)
  const [error, setError] = useState(null)
  const [saving, setSaving] = useState(false)

  const load = async () => {
    setState({ phase: 'loading' })
    try {
      const data = await api(`/lessons/visit-form${visit ? `?id=${visit.id}` : ''}`)
      const v = data.visit
      setValues({ enrollmentId: v.enrollmentId || 0, date: v.date, status: v.status, comment: v.comment || '' })
      setState({ phase: 'ready', data })
    } catch (error) {
      setState({ phase: 'error', error })
    }
  }
  useEffect(() => { load() }, [visit && visit.id])
  useEffect(() => () => guardUnsaved(false), [])

  if (state.phase === 'loading') return html`<${Loading} />`
  if (state.phase === 'error') return html`<${Failure} error=${state.error} onRetry=${load} />`
  const d = state.data
  const isEdit = Boolean(d.visit.id)

  const put = (name, value) => {
    guardUnsaved(true)
    setValues((s) => ({ ...s, [name]: value }))
  }
  const errFor = (f) => (error && error.field === f ? error.message : null)
  const byId = new Map(d.enrollments.map((e) => [e.id, e]))

  const submit = async (e) => {
    e.preventDefault()
    if (saving) return
    setSaving(true)
    setError(null)
    const body = { ...values, enrollmentId: Number(values.enrollmentId) }
    try {
      if (isEdit) await api(`/lessons/visits/${d.visit.id}`, { method: 'PUT', body })
      else await api('/lessons/visits', { method: 'POST', body })
      haptic()
      guardUnsaved(false)
      onSaved()
    } catch (err) {
      haptic('error')
      setError(err)
      setSaving(false)
    }
  }

  const remove = async () => {
    if (!confirm('Видалити цей запис?')) return
    setSaving(true)
    try {
      await api(`/lessons/visits/${d.visit.id}`, { method: 'DELETE' })
      haptic()
      guardUnsaved(false)
      onSaved()
    } catch (err) {
      setError(err)
      setSaving(false)
    }
  }

  return html`
    <form class="form" onSubmit=${submit}>
      <p class="form-head">
        <span class="form-head-title">${isEdit ? d.visit.course : 'Новий візит'}</span>
        ${isEdit && html`<span class="form-head-when">${d.visit.person} · ${d.visit.dayLabel}</span>`}
      </p>

      <div class="card">
        <span class="label">Курс</span>
        ${d.frequent.length > 0 &&
        html`
          <div class="chips">
            ${d.frequent.map((id) => byId.get(id)).filter(Boolean).map(
              (e) => html`
                <button type="button" key=${e.id} class="chip ${Number(values.enrollmentId) === e.id ? 'chip-on' : ''}"
                  onClick=${() => put('enrollmentId', e.id)}>${e.label}</button>`,
            )}
          </div>`}
        <select class="search" value=${values.enrollmentId} onChange=${(e) => put('enrollmentId', Number(e.target.value))}>
          <option value="0">— або вибери зі списку —</option>
          ${d.enrollments.map(
            (e) => html`<option key=${e.id} value=${e.id}>${e.label}${e.active ? '' : ' (архів)'}</option>`,
          )}
        </select>
        ${errFor('enrollmentId') && html`<span class="field-error">${errFor('enrollmentId')}</span>`}
      </div>

      <div class="card">
        <span class="label">Коли</span>
        <div class="chips">
          ${d.dates.map(
            (q) => html`
              <button type="button" key=${q.date} class="chip ${values.date === q.date ? 'chip-on' : ''}"
                onClick=${() => put('date', q.date)}>${q.label}</button>`,
          )}
        </div>
        <input class="search" type="date" value=${values.date} onInput=${(e) => put('date', e.target.value)} />
        <span class="help">${dateLong(values.date)}</span>
        ${errFor('date') && html`<span class="field-error">${errFor('date')}</span>`}
      </div>

      <div class="card">
        <span class="label">Як пройшло</span>
        <div class="chips">
          ${d.statuses.map(
            (s) => html`
              <button type="button" key=${s.code} class="chip ${values.status === s.code ? 'chip-on' : ''}"
                onClick=${() => put('status', s.code)}>${s.label}</button>`,
          )}
        </div>
      </div>

      <div class="card card-rows">
        <${Field} label="Коментар">
          <input value=${values.comment} onInput=${(e) => put('comment', e.target.value)} placeholder="необов'язково" />
          ${d.reasons.length > 0 &&
          html`
            <div class="chips chips-inline">
              ${d.reasons.map(
                (r) => html`
                  <button type="button" key=${r} class="chip ${values.comment === r ? 'chip-on' : ''}"
                    onClick=${() => put('comment', values.comment === r ? '' : r)}>${r}</button>`,
              )}
            </div>`}
        <//>
      </div>

      ${error && !error.field && html`<p class="field-error">${error.message}</p>`}
      <${Actions} saving=${saving} onCancel=${() => { guardUnsaved(false); onCancel() }}
        onDelete=${isEdit ? remove : null} deleteLabel="Видалити запис" />
    </form>`
}

// ── payments ─────────────────────────────────────────────────────────────────

let paymentFilter = { person: '' }

// onAdd is given the courses to choose from: a payment belongs to one, and the
// form is the Mini App's, which needs it picked first.
export function PaymentList({ onOpen, onAdd }) {
  const [filter, setFilter] = useState(paymentFilter)
  const [picking, setPicking] = useState(null)
  const { state, load, more } = usePaged('/lessons/payments', filter)

  const startAdd = async () => {
    if (picking) return setPicking(null)
    window.scrollTo({ top: 0, behavior: 'smooth' })
    setPicking({ phase: 'loading' })
    try {
      const d = await api('/courses')
      setPicking({ phase: 'ready', courses: d.courses || [] })
    } catch (error) {
      setPicking({ phase: 'error', error })
    }
  }

  if (state.phase === 'loading') return html`<${Loading} />`
  if (state.phase === 'error') return html`<${Failure} error=${state.error} onRetry=${load} />`
  const d = state.data

  return html`
    <main class="screen screen-fab">
      <h1 class="screen-title">Оплати</h1>
      <${FilterChips} options=${d.persons} value=${filter.person}
        onPick=${(person) => setFilter((paymentFilter = { person }))} />
      <div class="card month-sum">
        <div>
          <span class="label">Усього${filter.person ? '' : ' за весь час'}</span>
          <div class="month-total">${d.total}</div>
        </div>
      </div>

      ${picking &&
      html`
        <div class="card">
          <span class="label">За який курс</span>
          ${picking.phase === 'loading' && html`<span class="help">Завантаження…</span>`}
          ${picking.phase === 'error' && html`<span class="field-error">${picking.error.message}</span>`}
          ${picking.phase === 'ready' &&
          html`
            <div class="chips">
              ${picking.courses.map(
                (c) => html`
                  <button key=${c.id} class="chip" onClick=${() => { setPicking(null); onAdd(c) }}>
                    ${c.person} · ${c.name}
                  </button>`,
              )}
            </div>`}
        </div>`}

      ${state.items.length === 0 && html`<p class="sec-empty">Оплат немає</p>`}
      <div class="card card-rows">
        ${state.items.map(
          (p) => html`
            <button class="row" key=${p.id} onClick=${() => onOpen(p)}>
              <div class="row-when row-date">${p.date}</div>
              <div class="row-main">
                <span>${p.course}<span class="muted"> · ${p.person}</span></span>
                ${p.detail &&
                html`<span class="meta">
                  ${p.kind === 'extra' && html`<span class="pill-extra">доп.</span>`}
                  ${p.detail}
                </span>`}
              </div>
              <div class="row-amount">${p.amount}</div>
            </button>`,
        )}
      </div>
      <${MoreButton} state=${state} onMore=${more} />
      <button class="fab" onClick=${startAdd} aria-label="Додати оплату"><${IconPlus} /> Оплата</button>
    </main>`
}
