import { html, render, useState, useEffect, useLayoutEffect, useCallback, useRef } from './vendor/preact-htm.module.js'
import { api, todayISO } from './api.js'
import { Loading, Failure, AppBar, PullToRefresh, OfflineBanner } from './ui.js'
import { IconHome, IconCalendar, IconRepeat, IconBowl, IconMore } from './icons.js'
import { AppointmentList, AppointmentCard, AppointmentForm } from './appointments.js'
import { CourseList, SlotForm } from './courses.js'
import { PaymentForm } from './payments.js'
import { Audit } from './audit.js'
import { Home } from './home.js'
import { ReminderList, ReminderForm } from './reminders.js'
import { ChoreHistory, OneChoreHistory } from './history.js'
import { Kitchen, MealPicker, MenuPlanner } from './kitchen.js'
import { More } from './more.js'
import { MetersMonth, ReadingForm } from './meters.js'
import { VisitList, VisitForm, PaymentList } from './lessons.js'

// Navigation follows how often a thing is needed. The tab bar holds what is
// opened every day; Ще holds the rest, the reference lists last; and what is
// needed once a month (the meter readings) is offered on Головна when it is
// due rather than waiting to be found.
//
// Everything below a tab is a stack of screens: list -> card -> edit. The bar
// over a pushed screen, and the phone's own back, pop one, so leaving the
// editor lands on the card it was opened from rather than all the way out.
const TABS = [
  { id: 'home', label: 'Головна', Icon: IconHome },
  { id: 'appointments', label: 'Записи', Icon: IconCalendar },
  { id: 'reminders', label: 'Справи', Icon: IconRepeat },
  { id: 'kitchen', label: 'Кухня', Icon: IconBowl },
  { id: 'more', label: 'Ще', Icon: IconMore },
]

// What a pushed screen's bar says. Forms and screens with their own heading
// leave it empty: the bar then holds only the way back.
const SCREEN_TITLES = {
  appointmentCard: 'Запис',
  audit: 'Звірка',
  choreHistory: 'Що зроблено',
  oneChoreHistory: 'Що зроблено',
}

function TabBar({ active, badges, onSelect }) {
  return html`
    <nav class="tabbar">
      ${TABS.map(
        (t) => html`
          <button key=${t.id} class="tab ${active === t.id ? 'tab-active' : ''}"
            aria-current=${active === t.id ? 'page' : undefined}
            onClick=${() => onSelect(t.id)}>
            <span class="tab-icon">
              <${t.Icon} />
              ${badges[t.id] ? html`<span class="tab-dot" aria-label="є що зробити"></span>` : ''}
            </span>
            <span class="tab-label">${t.label}</span>
          </button>`,
      )}
    </nav>`
}

// state helpers: a list's load is { phase: loading | ready | error, ... }.
function phased(state, onRetry, ready) {
  if (state.phase === 'loading') return html`<${Loading} />`
  if (state.phase === 'error') return html`<${Failure} error=${state.error} onRetry=${onRetry} />`
  return ready()
}

function App() {
  const [tab, setTab] = useState('home')
  const [stack, setStack] = useState([])
  const screen = stack[stack.length - 1] || null
  const push = (s) => setStack((st) => [...st, s])
  const pop = () => setStack((st) => st.slice(0, -1))
  const closeAll = () => setStack([])

  // The visibility handler is registered once, so it reads the open screen
  // through a ref rather than through a closure captured on first render.
  const screenRef = useRef(null)
  screenRef.current = screen

  const [home, setHome] = useState({ phase: 'loading' })
  const [due, setDue] = useState(null)
  const [appointments, setAppointments] = useState({ phase: 'loading' })
  const [courses, setCourses] = useState({ phase: 'loading' })
  const [suggest, setSuggest] = useState({ titles: [], persons: [] })
  const [reminders, setReminders] = useState({ phase: 'loading' })
  const [kitchen, setKitchen] = useState({ phase: 'loading' })

  const loadHome = useCallback(async () => {
    try {
      setHome({ phase: 'ready', data: await api('/home') })
    } catch (err) {
      setHome({ phase: 'error', error: err })
    }
  }, [])

  // The meters that are due, for the card on Головна and the dot on Ще. It
  // only ever adds a hint, so a failure here stays quiet.
  const loadDue = useCallback(async () => {
    try {
      setDue(await api('/meters/due'))
    } catch {
      setDue(null)
    }
  }, [])

  const loadAppointments = useCallback(async () => {
    try {
      const d = await api('/appointments')
      setAppointments({ phase: 'ready', days: d.days || [], truncated: Boolean(d.truncated) })
    } catch (err) {
      setAppointments({ phase: 'error', error: err })
    }
  }, [])

  const loadCourses = useCallback(async () => {
    try {
      const d = await api('/courses')
      const next = { phase: 'ready', courses: d.courses || [], weekdays: d.weekdays || [] }
      setCourses(next)
      return next
    } catch (err) {
      setCourses({ phase: 'error', error: err })
      return null
    }
  }, [])

  const loadReminders = useCallback(async () => {
    try {
      const d = await api('/reminders')
      setReminders({
        phase: 'ready',
        data: { reminders: d.reminders || [], occurrences: d.occurrences || [] },
      })
    } catch (err) {
      setReminders({ phase: 'error', error: err })
    }
  }, [])

  const loadKitchen = useCallback(async () => {
    try {
      const d = await api('/kitchen')
      setKitchen({ phase: 'ready', days: d.days || [] })
    } catch (err) {
      setKitchen({ phase: 'error', error: err })
    }
  }, [])

  const loadSuggestions = useCallback(async () => {
    try {
      const d = await api('/suggestions')
      setSuggest({ titles: d.titles || [], persons: d.persons || [] })
    } catch {
      // These only fill a form's chips and dropdown; a failure here must not
      // take the screen down with it.
    }
  }, [])

  // Everything the tabs show, named once, so the first load, pull-to-refresh
  // and coming back to the app cannot drift apart. The courses load when their
  // screen opens.
  const loadAll = useCallback(
    () => Promise.all([loadHome(), loadDue(), loadAppointments(), loadReminders(), loadSuggestions(), loadKitchen()]),
    [loadHome, loadDue, loadAppointments, loadReminders, loadSuggestions, loadKitchen],
  )

  useEffect(() => {
    loadAll()

    // Deep links and the home-screen shortcuts arrive as ?go=…: the day's menu
    // (menu, menu_2026-10-16), one meal's picker (meal_2026-10-16_dinner), a
    // new appointment and the meter readings. The server checks the date and
    // the meal; this only routes. The parameter is dropped at once, so a
    // reload does not reopen it.
    const params = new URLSearchParams(window.location.search)
    const go = params.get('go') || ''
    if (go) history.replaceState(null, '', window.location.pathname)
    const meal = /^meal_(\d{4}-\d{2}-\d{2})_(lunch|dinner)$/.exec(go)
    const plan = /^menu(?:_(\d{4}-\d{2}-\d{2}))?$/.exec(go)
    if (meal) {
      setTab('kitchen')
      push({ name: 'mealPicker', date: meal[1], meal: meal[2] })
    } else if (plan) {
      setTab('kitchen')
      push({ name: 'menuPlanner', date: plan[1] || todayISO() })
    } else if (go === 'new-appointment') {
      setTab('appointments')
      push({ name: 'appointmentForm', item: null })
    } else if (go === 'meters') {
      setTab('more')
      push({ name: 'meters' })
    }

    const onVisible = () => {
      // Refresh the lists only. Reloading under a half-filled form would throw
      // away what the person is typing.
      if (document.visibilityState !== 'visible' || screenRef.current) return
      loadAll()
    }
    document.addEventListener('visibilitychange', onVisible)
    return () => document.removeEventListener('visibilitychange', onVisible)
  }, [loadAll])

  // The phone's own back (Android's button, a browser's swipe) goes through
  // the history: one entry per open screen, tagged with its depth. A pop of
  // ours has already updated depthRef when its popstate arrives, so only the
  // person going back finds the two different.
  const depthRef = useRef(0)
  useEffect(() => {
    // A reload keeps the entry's state but not the screens it stood for.
    history.replaceState({ depth: 0 }, '')
    // The scroll offsets are ours to restore (below); the browser's own
    // restoring would land after ours and undo it.
    if ('scrollRestoration' in history) history.scrollRestoration = 'manual'
    const onPop = (e) => {
      const depth = (e.state && e.state.depth) || 0
      if (depth < depthRef.current) {
        depthRef.current = depth
        setStack((st) => st.slice(0, depth))
      } else if (depth > depthRef.current) {
        // Forward, to a screen that is closed and cannot be reopened.
        history.go(depthRef.current - depth)
      }
    }
    window.addEventListener('popstate', onPop)
    return () => window.removeEventListener('popstate', onPop)
  }, [])
  useEffect(() => {
    const from = depthRef.current
    depthRef.current = stack.length
    for (let d = from + 1; d <= stack.length; d++) history.pushState({ depth: d }, '')
    if (stack.length < from) history.go(stack.length - from)
  }, [stack.length])

  // One window scrolls for every screen, so without this a form opened from
  // the bottom of a long list opens scrolled to its own bottom, and closing it
  // drops the list back at the top. Each depth keeps its offset; a new screen
  // starts at the top, a tab switch too.
  const scrolls = useRef([])
  const lastDepth = useRef(0)
  useLayoutEffect(() => {
    const depth = stack.length
    if (depth > lastDepth.current) window.scrollTo(0, 0)
    else if (depth < lastDepth.current) window.scrollTo(0, scrolls.current[depth] || 0)
    lastDepth.current = depth
  }, [stack.length])
  useEffect(() => {
    const onScroll = () => { scrolls.current[lastDepth.current] = window.scrollY }
    window.addEventListener('scroll', onScroll, { passive: true })
    return () => window.removeEventListener('scroll', onScroll)
  }, [])
  const selectTab = (id) => {
    closeAll()
    setTab(id)
    window.scrollTo(0, 0)
  }

  // A screen opened from Ще or from a card on Головна. The courses load as
  // their screen opens.
  const open = (name, extra = {}) => {
    if (name === 'courses') loadCourses()
    push({ name, ...extra })
  }

  // "Оплатити" on a course that is running out. The payment form wants the
  // course as the courses screen has it, billing included.
  const payFor = async (c) => {
    const list = courses.phase === 'ready' ? courses : await loadCourses()
    const course = list && list.courses.find((x) => x.id === c.id)
    if (course) push({ name: 'paymentForm', course })
  }

  const removeAppointment = async (item) => {
    if (!confirm('Видалити цей запис?')) return
    try {
      await api(`/appointments/${item.id}`, { method: 'DELETE' })
      closeAll()
      loadAppointments()
      loadHome()
    } catch (err) {
      setAppointments({ phase: 'error', error: err })
      closeAll()
    }
  }

  const setAppointmentStatus = async (item, status) => {
    if (status === 'cancelled' && !confirm('Позначити візит скасованим?')) return
    try {
      await api(`/appointments/${item.id}/status`, { method: 'PUT', body: { status } })
      closeAll()
      loadAppointments()
      loadHome()
    } catch (err) {
      setAppointments({ phase: 'error', error: err })
      closeAll()
    }
  }

  // After a write, back to the list the form was opened from (the courses,
  // the payments), which reloads as it remounts; from Головна, all the way.
  const backToList = () => {
    setStack((st) => {
      let at = -1
      st.forEach((s, i) => { if (s.name === 'courses' || s.name === 'payments' || s.name === 'visits') at = i })
      return at < 0 ? [] : st.slice(0, at + 1)
    })
    loadCourses()
    loadHome()
  }

  // A pushed screen gets a bar with the way back: an installed app has no
  // browser chrome, and on an iPhone no back gesture either.
  let pushed = null
  switch (screen && screen.name) {
    case 'appointmentCard':
      pushed = html`
        <${AppointmentCard}
          item=${screen.item}
          onEdit=${() => push({ name: 'appointmentForm', item: screen.item })}
          onDelete=${() => removeAppointment(screen.item)}
          onStatus=${(status) => setAppointmentStatus(screen.item, status)}
          onClose=${pop} />`
      break
    case 'appointmentForm':
      // The chips reload on save as well: a visit just written down is the
      // one most likely to be written down again.
      pushed = html`
        <${AppointmentForm}
          initial=${screen.item}
          suggest=${suggest}
          onSaved=${() => { closeAll(); loadAppointments(); loadHome(); loadSuggestions() }}
          onCancel=${pop} />`
      break
    case 'courses':
      pushed = phased(courses, loadCourses, () => html`
        <${CourseList}
          courses=${courses.courses}
          weekdays=${courses.weekdays}
          onEditSlot=${(course, slot) => push({ name: 'slotForm', course, slot })}
          onAddSlot=${(course) => push({ name: 'slotForm', course, slot: null })}
          onAddPayment=${(course) => push({ name: 'paymentForm', course })}
          onOpenAudit=${(course) => push({ name: 'audit', course })} />`)
      break
    case 'slotForm':
      pushed = html`
        <${SlotForm}
          course=${screen.course}
          slot=${screen.slot}
          weekdays=${courses.weekdays || []}
          onSaved=${backToList}
          onCancel=${pop} />`
      break
    case 'paymentForm':
      pushed = html`
        <${PaymentForm}
          course=${screen.course}
          payment=${screen.payment}
          labels=${(home.data && home.data.labels) || []}
          onSaved=${backToList}
          onCancel=${pop} />`
      break
    case 'reminderForm':
      pushed = html`
        <${ReminderForm}
          item=${screen.item}
          onSaved=${() => { closeAll(); loadReminders() }}
          onCancel=${pop} />`
      break
    case 'menuPlanner':
      pushed = html`
        <${MenuPlanner}
          date=${screen.date}
          onSaved=${() => { closeAll(); setTab('kitchen'); loadKitchen() }}
          onCancel=${() => { pop(); setTab('kitchen') }} />`
      break
    case 'mealPicker':
      pushed = html`
        <${MealPicker}
          date=${screen.date}
          meal=${screen.meal}
          onSaved=${() => { closeAll(); setTab('kitchen'); loadKitchen() }}
          onCancel=${() => { pop(); setTab('kitchen') }} />`
      break
    case 'audit':
      pushed = html`<${Audit} course=${screen.course} onClose=${pop} />`
      break
    case 'choreHistory':
      pushed = html`
        <${ChoreHistory}
          onOpen=${(chore) => push({ name: 'oneChoreHistory', chore })}
          onClose=${pop} />`
      break
    case 'oneChoreHistory':
      pushed = html`<${OneChoreHistory} chore=${screen.chore} onClose=${pop} />`
      break
    case 'meters':
      pushed = html`
        <${MetersMonth}
          start=${screen.start}
          onOpenReading=${(target) => push({ name: 'reading', target })} />`
      break
    case 'visits':
      pushed = html`
        <${VisitList}
          onOpen=${(visit) => push({ name: 'visitForm', visit })}
          onAdd=${() => push({ name: 'visitForm', visit: null })} />`
      break
    case 'visitForm':
      pushed = html`<${VisitForm} visit=${screen.visit} onSaved=${backToList} onCancel=${pop} />`
      break
    case 'payments':
      pushed = html`
        <${PaymentList}
          onOpen=${(payment) => push({ name: 'paymentForm', payment })}
          onAdd=${(course) => push({ name: 'paymentForm', course })} />`
      break
    case 'reading':
      pushed = html`
        <${ReadingForm}
          target=${screen.target}
          onSaved=${() => { pop(); loadDue() }}
          onCancel=${pop} />`
      break
  }

  if (pushed) {
    return html`
      <div class="app app-pushed">
        <${AppBar} title=${SCREEN_TITLES[screen.name] || ''} onBack=${pop} />
        ${pushed}
      </div>`
  }

  let body
  switch (tab) {
    case 'home':
      body = phased(home, loadHome, () => html`
        <${Home}
          data=${home.data}
          due=${due}
          onOpenVisits=${() => setTab('appointments')}
          onOpenCourses=${() => open('courses')}
          onOpenMeters=${(address) => open('meters', { start: address ? { address, period: due.period } : { period: due.period } })}
          onPay=${payFor}
          onOpenPayment=${(payment) => push({ name: 'paymentForm', payment })} />`)
      break
    case 'appointments':
      body = phased(appointments, loadAppointments, () => html`
        <${AppointmentList}
          days=${appointments.days}
          truncated=${appointments.truncated}
          onOpen=${(item) => push({ name: 'appointmentCard', item })}
          onAdd=${() => push({ name: 'appointmentForm', item: null })} />`)
      break
    case 'reminders':
      body = phased(reminders, loadReminders, () => html`
        <${ReminderList}
          data=${reminders.data}
          onOpen=${(item) => push({ name: 'reminderForm', item })}
          onAdd=${() => push({ name: 'reminderForm', item: null })}
          onHistory=${() => push({ name: 'choreHistory' })}
          onMarked=${loadReminders} />`)
      break
    case 'kitchen':
      body = phased(kitchen, loadKitchen, () => html`
        <${Kitchen}
          days=${kitchen.days}
          onOpen=${(date, meal) => push({ name: 'mealPicker', date, meal })}
          onPlan=${(date) => push({ name: 'menuPlanner', date })} />`)
      break
    default:
      body = html`<${More} badges=${{ meters: due && due.missing ? due.missing : 0 }} onOpen=${(name) => open(name)} />`
  }

  return html`
    <div class="app">
      <${OfflineBanner} />
      <${PullToRefresh} onRefresh=${loadAll}>
        ${body}
      <//>
      <${TabBar} active=${tab} badges=${{ more: Boolean(due && due.missing) }} onSelect=${selectTab} />
    </div>`
}

render(html`<${App} />`, document.getElementById('root'))
