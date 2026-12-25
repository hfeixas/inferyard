// What every page is made of. No framework and no build step: these files are what runs.
export const $ = (id) => document.getElementById(id)
export const dialog = $('dialog')
export const state = { machines: null, clouds: [], aliases: [], auto: [], autoUse: null, autoNow: null, board: null, usage: null, requests: null, recent: null, problems: [], hours: 24, clientName: '', keyless: false, name: '', secret: '', join: '', made: '', heard: null }
/** Set by app.js: render draws the page again, load asks the gateway for news first. */
export const page = { render() {}, async load() {}, door() {} }
// The public demo reuses these views with an in-memory gateway and no browser storage.
export const demo = document.documentElement.hasAttribute('data-demo')

// focusin/out bubble, but browsers don't generally expose onfocusin/out properties.
// Bind once on the retained element and forward to its latest handler after settle().
function bind(el, key, fn) {
  if ((key === 'onfocusin' || key === 'onfocusout') && !(key in el)) {
    el.addEventListener(key.slice(2), (event) => el[key]?.(event))
  }
  el[key] = fn
}
/** An element: h('p.soft', {title}, 'text', child…). Text is always text, never markup. */
export function h(tag, props, ...kids) {
  const [name, ...classes] = tag.split('.')
  const el = document.createElement(name || 'div')
  if (classes.length) el.className = classes.join(' ')
  if (props instanceof Node || typeof props !== 'object' || props === null || Array.isArray(props)) { kids.unshift(props); props = {} }
  for (const [k, v] of Object.entries(props)) {
    if (k.startsWith('on')) { bind(el, k, v); (el.does ||= []).push(k) }
    else if (k === 'style') for (const [p, x] of Object.entries(v)) el.style.setProperty(p, x)
    else if (v === true) el.setAttribute(k, '')
    else if (v !== false && v !== undefined && v !== null) el.setAttribute(k, v)
  }
  el.append(...kids.flat(9).filter((x) => x !== null && x !== undefined && x !== false && x !== ''))
  return el
}

const shapes = {
  chip: 'M4 4h8v8H4zM6.5 6.5h3v3h-3zM6 2v2m4-2v2M6 12v2m4-2v2M2 6h2m-2 4h2m8-4h2m-2 4h2',
  layers: 'M1.5 5 8 1.8 14.5 5 8 8.2zM1.5 8l6.5 3.2L14.5 8M1.5 11l6.5 3.2 6.5-3.2',
  info: 'M14.5 8a6.5 6.5 0 1 1-13 0 6.5 6.5 0 1 1 13 0M8 7.5v3.6M8 4.8v.1',
  filter: 'M2 5h6m3 0h3M2 11h3m3 0h6M11 5a1.5 1.5 0 1 1-3 0 1.5 1.5 0 1 1 3 0M8 11a1.5 1.5 0 1 1-3 0 1.5 1.5 0 1 1 3 0',
  heart: 'M8 13.7 2.6 8.4C-1 4.2 4 0 8 4.1c4-4.1 9 .1 5.4 4.3z',
  wind: 'M1.5 5.5H9a2 2 0 1 0-2-2M1 8.5h12a1.6 1.6 0 1 0-1.6-1.6M3.5 11.5H9a1.5 1.5 0 1 1-1.5 1.5',
  gem: 'M1 6l3-3h8l3 3-7 8zM1 6h14M6 3 5 6l3 8 3-8-1-3',
  branches: 'M3 2v7a3 3 0 0 0 3 3h5M3 5h8M3 5v9M11 3.5h3v3h-3zM11 10.5h3v3h-3z',
  fold: 'M1.5 3.5 14 1.8l-2.8 12.4L7 10l-3 2 .5-4.5zM3.5 7.5 14 1.8 7 10',
  drop: 'M8 1.5c-1.6 2.6-5 5.4-5 8a5 5 0 0 0 10 0c0-2.6-3.4-5.4-5-8ZM5.8 9.5q0 1.7 1.7 2.2',
  peaks: 'M1 3l4.5 10 4-10M6.5 3l4 10L15 3',
  orbit: 'M14 8a6 6 0 1 1-12 0 6 6 0 0 1 12 0ZM10 8a2 2 0 1 1-4 0 2 2 0 0 1 4 0ZM9.5 6.5l2.7-2.7',
  llama: 'M6.5 14V8.5H3a1.8 1.8 0 0 1-1-3.2l3.3-2L5.5 1l2.8 2L11 1v3.5l1 6 2 1V14M6.6 5.5h.1',
  alpaca: 'M4 6C1 1 4 0 6 5q2-1 4 0c2-5 5-4 2 1 3 4 .5 8-4 8S1 10 4 6ZM5.5 8h.1m4.8 0h.1M7 10.5h2l-1 1z',
  route: 'M2 4h4c4 0 2 8 6 8h2M2 12h3m5-8h4M12 2l2 2-2 2m0 4 2 2-2 2',
  terminal: 'M2 3h12v10H2zM4.5 6l2 2-2 2M9 10h2.5',
  server: 'M2 2.5h12v4H2zM2 9.5h12v4H2zM5 4.5h.1M5 11.5h.1',
  cloud: 'M5 12.5H4a3 3 0 0 1-.2-6 4.4 4.4 0 0 1 8.6.5 2.75 2.75 0 0 1-.2 5.5H5z',
  minus: 'M3 8h10', fit: 'M2 6V2h4m4 0h4v4m0 4v4h-4m-4 0H2v-4M6 8h4',
  previous: 'M3 3v10M12 3 5 8l7 5z', next: 'M13 3v10M4 3l7 5-7 5z',
  pulse: 'M1 8h3l2.5-6 3 12L12 8h3',
  pause: 'M5 3v10M11 3v10', play: 'M4 2.5L13 8l-9 5.5z',
  stop: 'M3 3h10v10H3z', restart: 'M2 2v4h4M2 6a6 6 0 1 1 .5 5',
  copy: 'M6 6V3.5A1.5 1.5 0 0 1 7.5 2h5A1.5 1.5 0 0 1 14 3.5v5a1.5 1.5 0 0 1-1.5 1.5H10M3.5 6h5A1.5 1.5 0 0 1 10 7.5v5A1.5 1.5 0 0 1 8.5 14h-5A1.5 1.5 0 0 1 2 12.5v-5A1.5 1.5 0 0 1 3.5 6z',
  limit: 'M2.5 12.5a6.5 6.5 0 1 1 11 0M8 9.5 11 6', person: 'M8 8a2.75 2.75 0 1 0 0-5.5A2.75 2.75 0 0 0 8 8zM2.8 13.8c.6-2.5 2.7-3.8 5.2-3.8s4.6 1.3 5.2 3.8',
  bell: 'M8 2a4 4 0 0 0-4 4c0 3.5-1.5 4.5-1.5 5.5h11c0-1-1.5-2-1.5-5.5a4 4 0 0 0-4-4zM6.5 13.8h3', save: 'M8 2.5v8M4.5 7.5 8 11l3.5-3.5M3 13.5h10',
  plus: 'M8 3v10M3 8h10', close: 'M4 4l8 8M12 4l-8 8', to: 'M3 8h10M9.5 4.5 13 8l-3.5 3.5', up: 'M8 13V3M4 7l4-4 4 4', find: 'M7 11.5a4.5 4.5 0 1 0 0-9 4.5 4.5 0 0 0 0 9zM10.4 10.4 13.5 13.5', down: 'M8 3v10M4 9l4 4 4-4', open: 'M4.5 6.5 8 10l3.5-3.5', check: 'M3.5 8.5 6.5 11.5 12.5 4.5',
  sun: 'M8 5.2a2.8 2.8 0 1 0 0 5.6 2.8 2.8 0 0 0 0-5.6M8 2V3.5M8 12.5V14M2 8h1.5M12.5 8H14M3.8 3.8l1 1M11.2 11.2l1 1M12.2 3.8l-1 1M4.8 11.2l-1 1',
  moon: 'M12.8 9.9A5.3 5.3 0 0 1 6.1 3.2 5.4 5.4 0 1 0 12.8 9.9z',
  auto: 'M8 2.5a5.5 5.5 0 1 0 0 11 5.5 5.5 0 0 0 0-11zM8 2.5v11',
}
export function icon(name) {
  const box = document.createElement('template')
  box.innerHTML = `<svg class="icon" viewBox="0 0 16 16" aria-hidden="true"><path d="${shapes[name]}"/></svg>` // fixed text only
  return box.content.firstChild
}

const key = (n) => n.dataset?.key || ''

/** Makes what is on the page look like what was just drawn, changing only what differs: focus, selection and scrolling stay. */
export function settle(old, fresh) {
  if (old.nodeType !== fresh.nodeType || old.nodeName !== fresh.nodeName || key(old) !== key(fresh)) return old.replaceWith(fresh)
  if (old.nodeType === 3) { if (old.data !== fresh.data) old.data = fresh.data; return }
  for (const { name } of [...old.attributes]) if (!fresh.hasAttribute(name) && !(name === 'open' && old.nodeName === 'DETAILS')) old.removeAttribute(name) // what you unfolded stays so
  for (const { name, value } of [...fresh.attributes]) if (old.getAttribute(name) !== value) old.setAttribute(name, value)
  for (const k of new Set([...(old.does || []), ...(fresh.does || [])])) bind(old, k, fresh[k])
  old.does = fresh.does
  if (old.nodeName === 'svg') { if (old.innerHTML !== fresh.innerHTML) old.innerHTML = fresh.innerHTML; return }
  const wanted = new Set([...fresh.childNodes].map(key))
  for (const n of [...old.childNodes]) if (key(n) && !wanted.has(key(n))) n.remove() // first, so that what stays needn't move: moving takes the focus away
  const have = [...old.childNodes].filter((n) => !n.classList?.contains('apart')), kept = new Map(have.filter(key).map((n) => [key(n), n]))
  let at = 0
  for (const want of [...fresh.childNodes]) {
    let now = have[at]
    const same = key(want) && kept.get(key(want))
    if (same && same !== now) { old[old.moveBefore ? 'moveBefore' : 'insertBefore'](same, now || null); have.splice(have.indexOf(same), 1); have.splice(at, 0, same); now = same }
    if (now && key(now) === key(want)) settle(now, want)
    else { old.insertBefore(want, now || null); have.splice(at, 0, want) } // something new: what was there moves along
    at++
  }
  for (const n of have.slice(at)) n.remove()
  if (old.nodeName === 'SELECT' && document.activeElement !== old) old.value = fresh.value
}

export async function api(method, path, body, signal) {
  if (demo) return page.simulation.api(method, path, body)
  const res = await fetch('/api' + path, { method, signal, headers: body ? { 'Content-Type': 'application/json' } : {}, body: body && JSON.stringify(body) })
  if (res.status === 401 && path !== '/session') { page.door(); throw new Error('signed out') }
  if (!res.ok) throw new Error((await res.text()).trim() || 'That didn’t work.')
  return res.status === 204 ? null : res.json()
}

let toastTimer, undoLast = null
/** Says what was done, and for a while offers to take it back. */
export function toast(text, undo) {
  const box = $('toast')
  const hide = () => { if (box.matches(':popover-open')) box.hidePopover(); if (undoLast === action) undoLast = null }
  const action = undo ? async () => { hide(); try { await undo(); await page.load(); toast('Undone') } catch (e) { toast(e.message) } } : null
  const wait = () => { clearTimeout(toastTimer); toastTimer = setTimeout(hide, undo ? 12000 : 2400) }
  if (box.matches(':popover-open')) box.hidePopover()
  undoLast = action
  box.showPopover() // again, so that it lies above a panel
  box.replaceChildren(h('span', text), ...(action ? [h('button', { type: 'button', title: 'Undo (⌘Z or Ctrl+Z)', onclick: action }, 'Undo')] : []))
  box.onpointerenter = () => clearTimeout(toastTimer)
  box.onpointerleave = wait
  bind(box, 'onfocusin', box.onpointerenter)
  bind(box, 'onfocusout', wait)
  wait()
}
/** Takes back what the visible toast says can be taken back. False when there is nothing to undo. */
export const takeBack = () => { if (!undoLast) return false; undoLast(); return true }

export async function copy(text) {
  try { await navigator.clipboard.writeText(text) } catch { // no clipboard on a plain http address
    const t = h('textarea', { style: { position: 'fixed', opacity: 0 } }), was = document.activeElement; t.value = text
    ;(dialog.open ? dialog : document.body).append(t); t.select(); document.execCommand('copy'); t.remove(); was?.focus({ preventScroll: true })
  }
  toast('Copied')
}
export const code = (text, act = () => copy(text), word = 'Copy') => h('.code', h('pre', text), h('button', { type: 'button', onclick: act }, word))

let stirred = 0, spot = ''
addEventListener('pointermove', (e) => { const now = `${e.clientX} ${e.clientY}`; if (e.pointerType === 'mouse' && now !== spot) { spot = now; stirred = Date.now() } }, { passive: true })
/** Whether the mouse rests. What would push the page down waits for that, or a click could land on something else. */
export const still = () => Date.now() - stirred > 1000

// Numbers and words ------------------------------------------------------------------------------------------------------

export const count = (n) => {
  if (n >= 1e9) { const v = n / 1e9; return (v >= 999.95 ? Math.round(v).toLocaleString() : +(v.toFixed(1))) + 'B' }
  if (n >= 1e6) { const v = n / 1e6; return v >= 999.95 ? count(1e9) : +(v.toFixed(1)) + 'M' }
  if (n >= 1e4) { const v = Math.round(n / 1e3); return v >= 1000 ? +(n / 1e6).toFixed(1) + 'M' : v + 'K' }
  return n.toLocaleString()
}
/** Dollars. Small amounts keep two figures that say something. */
export const money = (n) => '$' + (n >= 1000 ? Math.round(n).toLocaleString() : n === 0 ? '0' : n >= 0.1 ? n.toFixed(2).replace('.00', '') : n < 1e-6 ? '0.000001' : +n.toFixed(Math.min(6, 1 - Math.floor(Math.log10(n)))))
export function span(ms) {
  if (ms < 950) return ms + ' ms'
  if (ms < 9950) return (Math.round(ms / 100) / 10).toFixed(1) + ' s'
  if (ms < 59500) return Math.round(ms / 1000) + ' s'
  const seconds = Math.round(ms / 1000)
  return Math.floor(seconds / 60) + ' min ' + seconds % 60 + ' s'
}
export const rate = (n) => (n < 100 ? n.toFixed(1).replace(/\.0$/, '') : Math.round(n).toLocaleString()) + ' tok/s'
export const plural = (n, one, many = one + 's') => `${n.toLocaleString()} ${n === 1 ? one : many}`
export const listed = (all, most = 3) => all.length > most ? `${all.slice(0, most).join(', ')} and ${all.length - most} more` : all.join(', ').replace(/, ([^,]*)$/, ' and $1')
export const capital = (s) => s.replace(/^./, (c) => c.toUpperCase())
export const date = (t) => new Date(t).toLocaleDateString([], { dateStyle: 'medium' })
export const ago = (t) => { const n = (Date.now() - new Date(t)) / 1000; return n < 60 ? 'just now' : n < 3600 ? `${Math.floor(n / 60)} min ago` : n < 86400 ? `${Math.floor(n / 3600)} h ago` : n < 6e5 ? `${Math.floor(n / 86400)} d ago` : date(t) }
export const engine = (s) => s.name + (s.version ? ' ' + s.version : '')

const marks = {
  ready: 'M3 7.5 6 10.5 11.5 4', busy: 'M4 3v8M7 3v8M10 3v8', loading: 'M7 1.5a5.5 5.5 0 1 0 .01 0M7 4.2v3l2 1.2', failing: 'M4 4l6 6M10 4l-6 6', 'needs-key': 'M4 4l6 6M10 4l-6 6', resting: 'M7 3v5M7 11v0', spent: 'M7 3v5M7 11v0', fallback: 'M3 4v3a3 3 0 0 0 3 3h5M8.5 7.5 11 10l-2.5 2.5', full: 'M4 3v8M7 3v8M10 3v8', down: 'M4 4l6 6M10 4l-6 6', off: 'M3 7h8', away: 'M3 7h8',
}
const words = { ready: 'Ready', busy: 'Busy', loading: 'Checking', failing: 'Not answering', 'needs-key': 'Needs its key', resting: 'Not answering', spent: 'Used up', fallback: 'On fallback', full: 'Full', down: 'Down', off: 'Not in use', away: 'Offline' }
export function status(kind, word = words[kind]) {
  const s = h('span.state.' + kind)
  s.innerHTML = `<svg viewBox="0 0 14 14" aria-hidden="true"><path d="${marks[kind]}" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/></svg>` // fixed text only
  s.append(word)
  return s
}

/** How much of a limit is used. */
export const meter = (used, most) => h('span.meter' + (used >= most ? '.spent' : used >= most * 0.8 ? '.near' : ''), { 'aria-hidden': 'true' }, h('i', { style: { transform: `scaleX(${used > 0 && most ? Math.min(1, used / most) : 0})` } }))

// Side panels and questions ----------------------------------------------------------------------------------------------

let drawn = null, guard = null
function prepareDialog(kind) {
  dialog.removeAttribute('style') // a previous menu may have been positioned under its button
  dialog.className = kind
}
/** Closes the panel, unless it holds something that would be lost: then it says so first. */
export const shut = () => { if (!guard?.()) dialog.close() }
/** Opens a panel at the side. A live one is drawn again whenever the page is. */
export function sheet(draw, { live = false, wide = false, keep = null } = {}) {
  guard = keep
  prepareDialog('sheet' + (wide ? ' wide' : ''))
  dialog.replaceChildren(draw())
  drawn = live ? () => settle(dialog.firstChild, draw()) : null
  if (!dialog.open) dialog.showModal()
}
export const redraw = () => { if (drawn && dialog.open) drawn() }
// Discrete display transitions keep a closing drawer painted, not interactive.
dialog.addEventListener('beforetoggle', (e) => { dialog.inert = e.newState === 'closed' })
// The close event is queued. The same dialog can already be showing the next panel.
dialog.addEventListener('close', () => { if (!dialog.open) drawn = guard = null })
dialog.addEventListener('cancel', (e) => { if (guard?.()) e.preventDefault() })

/** Opens a small list under a button, or in the middle of the page. */
export function drop(from, content, draw) {
  guard = null
  prepareDialog('menu')
  dialog.replaceChildren(content)
  drawn = draw
  const at = from?.getBoundingClientRect(), below = at && innerHeight - at.bottom - 20, up = at && below < 300 && at.top > below
  if (at && innerWidth > 700) {
    dialog.style.left = Math.max(12, Math.min(at.left, innerWidth - 480 - 12)) + 'px'
  dialog.style[up ? 'bottom' : 'top'] = (up ? innerHeight - at.top + 6 : at.bottom + 6) + 'px'
  dialog.style.maxHeight = Math.min(480, up ? at.top - 20 : below) + 'px'
  dialog.style.transformOrigin = `${at.left + at.width / 2 < innerWidth / 2 ? 'left' : 'right'} ${up ? 'bottom' : 'top'}`
  } else dialog.style.transformOrigin = 'center top'
  if (!dialog.open) dialog.showModal()
}
dialog.addEventListener('click', (e) => { if (e.target === dialog) shut() }) // beside it

/** A panel's parts: what it is, what is in it, and its buttons. With save it is a form. */
export const pane = ({ title, sub, body, foot, save, flush }) => h((save ? 'form' : 'div') + '.pane', save ? { novalidate: true, onsubmit: (e) => { e.preventDefault(); save() } } : {},
  h('header', { role: 'presentation' }, h('div', h('h2', { id: 'says' }, title), sub && h('p', sub)), h('button.plain.only', { type: 'button', 'aria-label': 'Close', onclick: shut }, icon('close'))),
  h('.body' + (flush ? '.flush' : ''), body), foot && h('footer', { role: 'presentation' }, foot))

/** Asks before something that can't be taken back. */
export function sure(title, text, yes, act, no) {
  drawn = guard = null
  prepareDialog('ask')
  const keep = h('button', { type: 'button', onclick: () => dialog.close() }, no)
  dialog.replaceChildren(h('form.stack', { method: 'dialog', onsubmit: (e) => e.preventDefault() }, h('h2', { id: 'says' }, title), [text].flat().map((t, i) => h('p' + (i ? '.soft' : ''), t)),
    h('.buttons', keep, h('button.main.danger', { type: 'button', onclick: act }, yes))))
  if (!dialog.open) dialog.showModal()
  requestAnimationFrame(() => keep.focus())
}

// What is running --------------------------------------------------------------------------------------------------------

export const offered = (m, s) => m.online && s.shared && (s.state === 'ready' || s.state === 'busy')

/** Every model that could answer now, with where it is. */
export function* live() {
  for (const m of state.machines) for (const s of m.servers) if (offered(m, s)) for (const x of s.models) yield { m, s, x, id: s.place + ' ' + x.id }
}
export const answers = (target) => [...live()].filter(({ m, x }) => x.id.toLowerCase() === target.toLowerCase() || `${m.name}/${x.id}`.toLowerCase() === target.toLowerCase())
/** The same, among the models of the clouds in use: they are too many to be part of a machine. */
export const inCloud = (target) => state.clouds.find((x) => x.id.toLowerCase() === target.toLowerCase() || `${x.machine}/${x.id}`.toLowerCase() === target.toLowerCase())
/** A cloud's models, the latest first where it says when they came out, and A to Z. */
export const latest = (all) => all.toSorted((a, b) => (b.made || 0) - (a.made || 0) || a.id.localeCompare(b.id, undefined, { sensitivity: 'base', numeric: true }))
/** The names of those that can take part in a chat. */
export const cloudChat = () => [...new Set(latest(state.clouds.filter((x) => x.kind === 'chat')).map((x) => x.id))]
// A cloud's days are the same everywhere, so they don't move with the reader's clock.
const inUTC = (t, how) => new Date(t).toLocaleDateString([], { ...how, timeZone: 'UTC' })
export const stops = (t) => (new Date(t) < Date.now() ? 'was to stop on ' : 'stops on ') + inUTC(t, { dateStyle: 'medium' })
/** When a cloud's model came out, and when it stops if that is within the year. */
export const age = (x) => [x?.made && 'from ' + inUTC(x.made * 1000, { month: 'short', year: 'numeric' }), x?.ends * 1000 < Date.now() + 365 * 864e5 && h('span', { class: x.ends * 1000 < Date.now() + 90 * 864e5 && 'busy' }, stops(x.ends * 1000))].filter(Boolean)
export const COSTS = 'Cloud, may cost money'
export const isAuto = (t) => /^auto(:|$)/i.test(t)
export const anyAuto = () => state.auto.some((a) => a.model)
/** What a client can ask for: your names, auto, and the models on your machines. */
export const askable = () => [...new Set([...state.aliases.map((a) => a.name), ...(anyAuto() ? ['auto'] : []), ...[...live()].filter((a) => a.x.kind === 'chat' && !a.s.cloud).map((a) => a.x.id)])]
