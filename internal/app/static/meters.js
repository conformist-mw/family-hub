import { html, useState, useEffect, useRef } from './vendor/preact-htm.module.js'
import { api, haptic, guardUnsaved, dateLong } from './api.js'
import { Loading, Failure, Field, Actions } from './ui.js'
import { IconBack, IconChevron, IconExternal } from './icons.js'

// Дім: one month at one property, and the reading form. The server writes
// every label; the one sum worked out here is the preview while numbers are
// typed, and the server prices the reading again when it is saved.

// The month and the property last looked at. Coming back from the form lands
// on the same month instead of the current one.
let lastView = { address: 0, period: '' }

export function MetersMonth({ start, onOpenReading }) {
  const [view, setView] = useState(() => ({ ...lastView, ...(start || {}) }))
  const [state, setState] = useState({ phase: 'loading' })
  const [busy, setBusy] = useState(null)

  const load = async (v = view) => {
    try {
      const q = new URLSearchParams()
      if (v.address) q.set('address', v.address)
      if (v.period) q.set('period', v.period)
      const data = await api(`/meters/month?${q}`)
      lastView = { address: data.addressId, period: data.period }
      setState({ phase: 'ready', data })
    } catch (error) {
      setState({ phase: 'error', error })
    }
  }
  useEffect(() => { load(view) }, [view.address, view.period])

  if (state.phase === 'loading') return html`<${Loading} />`
  if (state.phase === 'error') return html`<${Failure} error=${state.error} onRetry=${() => load()} />`
  const d = state.data

  const go = (patch) => setView((v) => ({ address: d.addressId, period: d.period, ...v, ...patch }))

  const togglePaid = async (row) => {
    if (busy) return
    setBusy(row.utilityId)
    try {
      await api(`/meters/readings/${row.readingId}/paid`, { method: 'POST' })
      haptic()
      await load()
    } catch (error) {
      haptic('error')
      setState({ phase: 'error', error })
    } finally {
      setBusy(null)
    }
  }

  if (d.addresses.length === 0) {
    return html`
      <main class="screen">
        <h1 class="screen-title">Показання</h1>
        <p class="sec-empty">Адрес ще немає. Додай їх у вебі: Ще → Довідники → Адреси.</p>
      </main>`
  }

  return html`
    <main class="screen">
      <h1 class="screen-title">Показання</h1>

      ${d.addresses.length > 1 &&
      html`
        <div class="segmented" role="tablist">
          ${d.addresses.map(
            (a) => html`
              <button key=${a.id} role="tab" aria-selected=${a.id === d.addressId}
                class="seg ${a.id === d.addressId ? 'seg-on' : ''}"
                onClick=${() => go({ address: a.id })}>${a.name}</button>`,
          )}
        </div>`}

      <div class="month-nav">
        <button class="month-step" aria-label="Попередній місяць" onClick=${() => go({ period: d.prev })}>
          <${IconBack} size=${20} />
        </button>
        <span class="month-label">${d.periodLabel}</span>
        <button class="month-step" aria-label="Наступний місяць" disabled=${!d.next}
          onClick=${() => d.next && go({ period: d.next })}>
          <${IconChevron} size=${20} />
        </button>
      </div>

      <div class="card month-sum">
        <div>
          <span class="label">Усього</span>
          <div class="month-total">${d.total}</div>
        </div>
        <div class="month-flags">
          ${d.missing > 0 && html`<span class="pill pill-missed">не внесено: ${d.missing}</span>`}
          ${d.unpaid && html`<span class="pill pill-waiting">не сплачено ${d.unpaid}</span>`}
          ${d.missing === 0 && !d.unpaid && d.rows.length > 0 && html`<span class="pill pill-done">усе внесено й сплачено</span>`}
        </div>
      </div>

      <div class="card card-rows">
        ${d.rows.length === 0 && html`<p class="sec-empty" style=${{ padding: '14px 0' }}>Сервісів на цій адресі немає</p>`}
        ${d.rows.map((row) => {
          const open = () => {
            if (row.count > 1) {
              window.location.href = `/meters?address_id=${d.addressId}&period=${d.period}`
              return
            }
            onOpenReading(row.hasReading
              ? { readingId: row.readingId }
              : { utilityId: row.utilityId, period: d.period })
          }
          return html`
            <div class="meter-row" key=${row.utilityId}>
              <button class="meter-main" onClick=${open}>
                <span class="meter-icon" aria-hidden="true">${row.icon || '•'}</span>
                <span class="row-main">
                  <span class="title">${row.name}</span>
                  ${row.hasReading
                    ? row.detail && html`<span class="meta">${row.detail}</span>`
                    : html`<span class="meta meter-todo">внести показання</span>`}
                </span>
                ${row.hasReading && html`<span class="row-amount">${row.amount}</span>`}
                <span class="chev">${row.count > 1 ? html`<${IconExternal} />` : html`<${IconChevron} />`}</span>
              </button>
              ${row.hasReading && row.count === 1 &&
              html`
                <div class="meter-pay">
                  <button class="chip ${row.paid ? 'chip-paid' : ''}" disabled=${busy !== null}
                    onClick=${() => togglePaid(row)}>
                    ${row.paid ? '✓ сплачено' : 'позначити сплаченим'}
                  </button>
                  ${!row.paid && row.url &&
                  html`<a class="sec-link" href=${row.url} target="_blank" rel="noopener">сплатити <${IconExternal} size=${12} /></a>`}
                </div>`}
            </div>`
        })}
      </div>
    </main>`
}

// The amount as it would come out, while the numbers are being typed. A guess
// the server makes again on save, so it only has to be close and never has to
// be exact about rounding.
function preview(t, v) {
  const num = (s) => {
    const x = parseFloat(String(s || '').replace(/\s/g, '').replace(',', '.'))
    return Number.isFinite(x) ? x : null
  }
  if (t.kind === 'flat') return { amount: num(t.rate1) }
  const zone = (prev, curr, r) => {
    const p = num(prev), c = num(curr), rate = num(r)
    if (p === null || c === null || rate === null) return null
    return { used: c - p, amount: (c - p) * rate }
  }
  const z1 = zone(v.prev1, v.curr1, t.rate1)
  const z2 = t.kind === 'meter_zoned' ? zone(v.prev2, v.curr2, t.rate2) : null
  if (!z1 && !z2) return null
  return {
    used: [z1, z2].filter(Boolean).map((z) => z.used),
    amount: (z1 ? z1.amount : 0) + (z2 ? z2.amount : 0),
    negative: (z1 && z1.used < 0) || (z2 && z2.used < 0),
  }
}

const money = (x, sym) =>
  `${x.toLocaleString('uk-UA', { minimumFractionDigits: 0, maximumFractionDigits: 2 })} ${sym}`

export function ReadingForm({ target, onSaved, onCancel }) {
  const [state, setState] = useState({ phase: 'loading' })
  const [values, setValues] = useState(null)
  const [error, setError] = useState(null)
  const [saving, setSaving] = useState(false)
  const currRef = useRef(null)

  const load = async () => {
    setState({ phase: 'loading' })
    try {
      const data = target.readingId
        ? await api(`/meters/readings/${target.readingId}`)
        : await api(`/meters/new?utility=${target.utilityId}&period=${target.period}`)
      setValues({
        readingDate: data.readingDate, prev1: data.prev1, curr1: data.curr1,
        prev2: data.prev2, curr2: data.curr2, paid: data.paid, comment: data.comment,
      })
      setState({ phase: 'ready', data })
    } catch (error) {
      setState({ phase: 'error', error })
    }
  }
  useEffect(() => { load() }, [target.readingId, target.utilityId, target.period])
  useEffect(() => () => guardUnsaved(false), [])
  // A new reading is one number to type: the box for it takes the focus.
  useEffect(() => {
    if (state.phase === 'ready' && !state.data.id && currRef.current) currRef.current.focus()
  }, [state.phase])

  if (state.phase === 'loading') return html`<${Loading} />`
  if (state.phase === 'error') return html`<${Failure} error=${state.error} onRetry=${load} />`
  const d = state.data
  const t = d.tariff

  const set = (name) => (e) => {
    guardUnsaved(true)
    const v = e.target.type === 'checkbox' ? e.target.checked : e.target.value
    setValues((s) => ({ ...s, [name]: v }))
  }
  const errFor = (f) => (error && error.field === f ? error.message : null)
  const p = preview(t, values)

  const submit = async (e) => {
    e.preventDefault()
    if (saving) return
    setSaving(true)
    setError(null)
    const body = { utilityId: d.utilityId, period: d.period, ...values }
    try {
      if (d.id) await api(`/meters/readings/${d.id}`, { method: 'PUT', body })
      else await api('/meters/readings', { method: 'POST', body })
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
    if (!confirm(`Видалити показання «${d.utility}» за ${d.periodLabel}?`)) return
    setSaving(true)
    try {
      await api(`/meters/readings/${d.id}`, { method: 'DELETE' })
      haptic()
      guardUnsaved(false)
      onSaved()
    } catch (err) {
      setError(err)
      setSaving(false)
    }
  }

  const meterRow = (label, prev, curr, ref) => html`
    <div class="field-row">
      <${Field} label=${`${label}попереднє`} error=${errFor(prev)}>
        <input inputmode="decimal" value=${values[prev]} onInput=${set(prev)} placeholder="—" />
      <//>
      <${Field} label=${`${label}поточне`} error=${errFor(curr)}>
        <input inputmode="decimal" value=${values[curr]} onInput=${set(curr)} ref=${ref} placeholder="—"
          enterkeyhint="done" />
      <//>
    </div>`

  return html`
    <form class="form" onSubmit=${submit}>
      <p class="form-head">
        <span class="form-head-title">${d.utility}</span>
        <span class="form-head-when">${d.address} · ${d.periodLabel}</span>
      </p>

      <div class="card card-rows">
        ${t.kind === 'flat'
          ? html`<div class="field"><span class="label">Тариф</span><span>${t.label}</span>
              <span class="help">Фіксована сума — лічильника немає</span></div>`
          : html`
              ${meterRow(t.kind === 'meter_zoned' ? 'День · ' : '', 'prev1', 'curr1', currRef)}
              ${t.kind === 'meter_zoned' && meterRow('Ніч · ', 'prev2', 'curr2', null)}
              <div class="field">
                <span class="label">Тариф</span>
                <span>${t.label}</span>
                ${t.name && html`<span class="help">${t.name}</span>`}
              </div>`}
      </div>

      ${p && p.amount !== null &&
      html`
        <div class="card meter-preview ${p.negative ? 'meter-preview-bad' : ''}">
          <span class="label">${d.id ? 'Буде' : 'Вийде'}</span>
          <span class="month-total">≈ ${money(p.amount, d.currency)}</span>
          ${p.used && p.used.length > 0 &&
          html`<span class="help">спожито ${p.used.map((u) => u.toLocaleString('uk-UA', { maximumFractionDigits: 3 })).join(' + ')} ${t.unit}</span>`}
          ${p.negative && html`<span class="field-error">Поточне менше за попереднє</span>`}
        </div>`}

      <div class="card card-rows">
        <${Field} label="Дата зняття" help=${dateLong(values.readingDate)}>
          <input type="date" value=${values.readingDate} onInput=${set('readingDate')} />
        <//>
        <${Field} label="Коментар">
          <input value=${values.comment} onInput=${set('comment')} placeholder="необов'язково" />
        <//>
        <label class="check-row">
          <input type="checkbox" checked=${values.paid} onChange=${set('paid')} />
          <span>Сплачено</span>
        </label>
      </div>

      ${error && !error.field && html`<p class="field-error">${error.message}</p>`}
      <${Actions} saving=${saving} onCancel=${() => { guardUnsaved(false); onCancel() }}
        onDelete=${d.id ? remove : null} deleteLabel="Видалити показання" />
    </form>`
}
