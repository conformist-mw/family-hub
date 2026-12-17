// Line icons, drawn once and reused. They replace the emoji the tab bar used
// to show: an emoji is a different typeface on every platform and cannot take
// the accent colour, so the active tab could not actually look active.
import { html } from './vendor/preact-htm.module.js'

const svg = (size, children, extra = {}) => html`
  <svg width=${size} height=${size} viewBox="0 0 24 24" fill="none"
    stroke="currentColor" stroke-width=${extra.weight || 1.9}
    stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${children}</svg>`

export const IconHome = ({ size = 22 }) =>
  svg(size, html`
    <path d="M4 10.5 12 4l8 6.5V19a1.5 1.5 0 0 1-1.5 1.5h-13A1.5 1.5 0 0 1 4 19z" />
    <path d="M9.5 20.5v-6h5v6" />`)

export const IconCalendar = ({ size = 22 }) =>
  svg(size, html`
    <rect x="3.5" y="5" width="17" height="15.5" rx="3" />
    <path d="M8 3v4M16 3v4M3.5 10h17" />`)

export const IconBook = ({ size = 22 }) =>
  svg(size, html`
    <path d="M4 5.5A1.5 1.5 0 0 1 5.5 4H10a3 3 0 0 1 3 3v13a2.5 2.5 0 0 0-2.5-2.5H4z" />
    <path d="M20 5.5A1.5 1.5 0 0 0 18.5 4H14a3 3 0 0 0-3 3v13a2.5 2.5 0 0 1 2.5-2.5H20z" />`)

export const IconClock = ({ size = 14 }) =>
  svg(size, html`<circle cx="12" cy="12" r="9" /><path d="M12 7v5l3 2" />`, { weight: 2 })

export const IconPin = ({ size = 12 }) =>
  svg(size, html`
    <path d="M12 21s7-6.3 7-11a7 7 0 1 0-14 0c0 4.7 7 11 7 11z" />
    <circle cx="12" cy="10" r="2.5" />`, { weight: 2 })

export const IconInfo = ({ size = 13 }) =>
  svg(size, html`<circle cx="12" cy="12" r="9" /><path d="M12 8v5" /><path d="M12 16.5h.01" />`, { weight: 2 })

export const IconChevron = ({ size = 16 }) =>
  svg(size, html`<path d="M9 5l7 7-7 7" />`, { weight: 2.2 })

export const IconPlus = ({ size = 18 }) =>
  svg(size, html`<path d="M12 5v14M5 12h14" />`, { weight: 2.4 })

export const IconAlert = ({ size = 34 }) =>
  svg(size, html`<circle cx="12" cy="12" r="9" /><path d="M12 7.5v5.5" /><path d="M12 16.5h.01" />`, { weight: 1.6 })

export const IconRepeat = ({ size = 22 }) =>
  svg(size, html`
    <path d="M4 11V9.5A3.5 3.5 0 0 1 7.5 6H19" />
    <path d="M16 3l3 3-3 3" />
    <path d="M20 13v1.5a3.5 3.5 0 0 1-3.5 3.5H5" />
    <path d="M8 21l-3-3 3-3" />`)

export const IconCheck = ({ size = 16 }) =>
  svg(size, html`<path d="M5 12.5l4.5 4.5L19 7" />`, { weight: 2.6 })

export const IconBack = ({ size = 22 }) =>
  svg(size, html`<path d="M15 5l-7 7 7 7" />`)

export const IconBowl = ({ size = 22 }) =>
  svg(size, html`
    <path d="M3.5 11h17a8.5 8.5 0 0 1-17 0z" />
    <path d="M9 7c0-1.2 1-1.6 1-2.8M13 7c0-1.2 1-1.6 1-2.8" />
    <path d="M8 20.5h8" />`)

export const IconMore = ({ size = 22 }) =>
  svg(size, html`
    <circle cx="5.5" cy="12" r="1.2" /><circle cx="12" cy="12" r="1.2" /><circle cx="18.5" cy="12" r="1.2" />`, { weight: 2.4 })

export const IconExternal = ({ size = 15 }) =>
  svg(size, html`<path d="M14 5h5v5" /><path d="M19 5l-8 8" /><path d="M17 14v4.5a1.5 1.5 0 0 1-1.5 1.5h-10A1.5 1.5 0 0 1 4 18.5v-10A1.5 1.5 0 0 1 5.5 7H10" />`, { weight: 2 })

export const IconGauge = ({ size = 22 }) =>
  svg(size, html`
    <path d="M4.5 17.5a8.5 8.5 0 1 1 15 0" />
    <path d="M12 13l3.5-4" />
    <circle cx="12" cy="13.5" r="1.2" />`)

export const IconWallet = ({ size = 22 }) =>
  svg(size, html`
    <rect x="3.5" y="6" width="17" height="13" rx="2.5" />
    <path d="M3.5 10h17M15.5 14.5h1.5" />`)

export const IconChart = ({ size = 22 }) =>
  svg(size, html`<path d="M5 19.5V11M12 19.5V5M19 19.5v-6" />`, { weight: 2.2 })

export const IconList = ({ size = 22 }) =>
  svg(size, html`<path d="M9 6.5h11M9 12h11M9 17.5h11" /><path d="M4.5 6.5h.01M4.5 12h.01M4.5 17.5h.01" />`, { weight: 2.2 })

export const IconFolder = ({ size = 22 }) =>
  svg(size, html`<path d="M3.5 7.5A1.5 1.5 0 0 1 5 6h4.5l2 2.5H19a1.5 1.5 0 0 1 1.5 1.5v8A1.5 1.5 0 0 1 19 19.5H5A1.5 1.5 0 0 1 3.5 18z" />`)
