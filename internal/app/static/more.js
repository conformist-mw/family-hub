import { html } from './vendor/preact-htm.module.js'
import { IconBook, IconCalendar, IconChevron, IconExternal, IconGauge, IconWallet, IconChart, IconList, IconFolder } from './icons.js'

// Ще: everything that is not opened every day, in one list, grouped the way
// the family thinks of it. The order inside is by how often each is needed;
// the reference lists — filled in once, touched once a year — sit last,
// smaller, under their own grey heading.
//
// An item with `screen` opens here. An item with `href` is a web page the app
// has no screen for yet: it opens the site, which is behind the same login.
// As screens arrive, items move from href to screen and nothing else changes.

const GROUPS = [
  {
    title: 'Заняття',
    items: [
      { label: 'Курси й розклад', screen: 'courses', Icon: IconBook },
      { label: 'Візити', screen: 'visits', Icon: IconCalendar },
      { label: 'Оплати', screen: 'payments', Icon: IconWallet },
    ],
  },
  {
    title: 'Дім',
    items: [
      { label: 'Показання', screen: 'meters', Icon: IconGauge, badge: 'meters' },
      // The report itself needs an address and a month; they are picked there.
      { label: 'Звіт за місяць', href: '/meters', Icon: IconList },
    ],
  },
  {
    title: 'Огляд',
    items: [
      { label: 'Статистика', href: '/stats', Icon: IconChart },
      { label: 'Хроніка', href: '/log', Icon: IconList },
    ],
  },
]

const REFERENCE = [
  { label: 'Курси', href: '/lessons/enrollments' },
  { label: 'Тренери', href: '/lessons/trainers' },
  { label: 'Тарифи', href: '/meters/tariffs' },
  { label: 'Сервіси', href: '/meters/utilities' },
  { label: 'Адреси', href: '/meters/addresses' },
]

function Item({ item, badges, onOpen }) {
  const badge = item.badge && badges[item.badge]
  const inner = html`
    <span class="more-icon"><${item.Icon} size=${20} /></span>
    <span class="more-label">${item.label}</span>
    ${badge ? html`<span class="badge">${badge}</span>` : ''}
    <span class="chev">${item.href ? html`<${IconExternal} />` : html`<${IconChevron} />`}</span>`
  if (item.href) return html`<a class="row more-row" href=${item.href}>${inner}</a>`
  return html`<button class="row more-row" onClick=${() => onOpen(item.screen)}>${inner}</button>`
}

export function More({ badges = {}, onOpen }) {
  return html`
    <main class="screen">
      <h1 class="screen-title">Ще</h1>
      ${GROUPS.map(
        (g) => html`
          <section key=${g.title}>
            <div class="sec-head"><h2 class="sec-title">${g.title}</h2></div>
            <div class="card card-rows">
              ${g.items.map((it) => html`<${Item} key=${it.label} item=${it} badges=${badges} onOpen=${onOpen} />`)}
            </div>
          </section>`,
      )}
      <section>
        <div class="sec-head"><h2 class="sec-title">Довідники</h2></div>
        <div class="card card-rows more-ref">
          ${REFERENCE.map(
            (it) => html`
              <a class="row more-row" key=${it.label} href=${it.href}>
                <span class="more-icon"><${IconFolder} size=${18} /></span>
                <span class="more-label">${it.label}</span>
                <span class="chev"><${IconExternal} /></span>
              </a>`,
          )}
        </div>
      </section>
      <p class="sec-empty more-foot">
        <span class="more-ext"><${IconExternal} size=${13} /></span> — відкривається повна версія сайту.
        <a href="/?site">Відкрити сайт</a>
      </p>
    </main>`
}
