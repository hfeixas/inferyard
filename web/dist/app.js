// The gateway's pages: which one is open, keeping it up to date, and signing in.
import { alerts, readAlerts } from './alerts.js'
import { $, api, code, copy, dialog, h, icon, offered, page, plural, redraw, settle, state, status, sure, takeBack, toast } from './ui.js'
import { limits } from './limits.js'
import { machines, leaveMachines } from './machines.js'
import { market, leaveMarket } from './market.js'
import { lines } from './map.js'
import { models, palette } from './models.js'
import { clearComparison, newer, readProblems, requests } from './requests.js'
import { livePage, closeLive, liveEvent, syncLive } from './live.js'
import { heard } from './talks.js'
import { readTraffic, remember } from './traffic.js'
import { tools } from './tools.js'
import { compare, tried } from './try.js'
import { readUsage, usage } from './usage.js'

const main = $('main'), pages = { live: livePage, '': models, market, try: compare, requests, usage, limits, tools, machines }
const route = () => { const r = location.hash.replace(/^#\/?|\?.*$/g, '').replace(/^connect$/, 'tools'); return location.hash && Object.hasOwn(pages, r) ? r : 'live' }

let authMethods
const auth = () => (authMethods ||= fetch('/api/auth').then((r) => (r.ok ? r.json() : {})).catch(() => ({})))

const authErrors = {
  role: 'Your Microsoft account doesn’t have the Inferyard Admin role yet. Ask an administrator to assign it.',
  denied: 'Microsoft sign-in was cancelled or access was denied.',
  state: 'That sign-in link expired or was already used. Sign in again.',
  failed: 'Microsoft sign-in couldn’t be completed. Try again.',
  disabled: 'Microsoft sign-in isn’t set up on this gateway.',
}

let arrived = false // a page was gone to and its heading hasn't been drawn yet
page.render = () => {
  if (!state.machines || document.body.classList.contains('pulling')) return // nothing moves under a line that is being pulled
  $('top').hidden = false
  for (const a of document.querySelectorAll('nav a')) a.getAttribute('href') === '#/' + route() ? a.setAttribute('aria-current', 'page') : a.removeAttribute('aria-current')
  const tight = state.board.near, mark = document.querySelector('nav a[href="#/limits"]')
  mark.classList.toggle('near', tight.length > 0)
  mark.classList.toggle('full', tight.some((n) => n.state === 'full'))
  tight.length ? mark.setAttribute('aria-label', `Limits, ${tight.length} nearly used up`) : mark.removeAttribute('aria-label')
  document.title = (route() ? route().replace(/^./, (c) => c.toUpperCase()) + ', ' : '') + 'Inferyard'
  const fresh = pages[route()]()
  fresh.dataset.key = 'page-' + route()
  const title = fresh.querySelector('h1')
  if (title) title.tabIndex = -1 // always: a heading that has the focus loses it when this is taken away
  if (main.firstChild !== fresh) {
    if (route() === 'live' || !main.firstChild) main.replaceChildren(fresh)
    else settle(main.firstChild, fresh)
  }
  if (!route()) lines()
  redraw()
  drawStatus()
  const top = arrived && main.querySelector('h1')
  if (top) {
    arrived = false
    top.focus({ preventScroll: true }) // announce the page without moving its controls
    document.querySelector('#top nav a[aria-current]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }
}

/** A compact strip for things that need attention, on every page. The Models heading already says what is down there. */
function drawStatus() {
  const box = $('status')
  if (!state.board || document.querySelector('.door')) { box.hidden = true; return }
  const items = [], near = state.board.near || []
  if (near.length) {
    const full = near.some((n) => n.state === 'full')
    items.push(h('button.strip-item' + (full ? '.full' : '.near'), { type: 'button', onclick: () => {
      const tight = document.querySelector('.tight')
      route() === 'limits' && tight ? tight.scrollIntoView({ block: 'start' }) : location.hash = '#/limits'
    } }, icon('limit'), h('span', plural(near.length, 'limit needs attention', 'limits need attention'))))
  }
  if (route() !== '') {
    const spent = state.aliases.filter((a) => a.state === 'spent'), down = state.aliases.filter((a) => a.state === 'down')
    if (spent.length || down.length) {
      const parts = [spent.length && `${spent.length} ${spent.length === 1 ? 'name' : 'names'} stopped by a limit`, down.length && `${down.length} ${down.length === 1 ? 'name' : 'names'} down`].filter(Boolean).join(' · ')
      items.push(h('button.strip-item', { type: 'button', onclick: () => { location.hash = '#/'; setTimeout(() => document.querySelector('.titled .alarm')?.focus(), 180) } }, status(spent.length ? 'spent' : 'down', parts)))
    }
  }
  box.replaceChildren(...items)
  box.hidden = !items.length
}

let last = '', seen = '', asked = 0, shown = 0, displayed
page.load = async ({ refreshClouds = false } = {}) => {
  if (refreshClouds) seen = null
  const turn = ++asked
  const [f, board] = await Promise.all([api('GET', '/fleet'), api('GET', '/limits')])
  const clouds = f.machines.flatMap((m) => m.servers.filter((s) => s.cloud && offered(m, s)).map((s) => [s.place, s.count, s.checked].join(' '))).join()
  const catalogue = !refreshClouds && clouds === seen ? null : clouds ? await api('GET', '/clouds') : [] // too many to send with the fleet each time
  if (f.machines.some((m) => m.account) && !state.accounts && route() === 'machines') state.accounts = (await api('GET', '/accounts')).accounts
  if (turn < shown) return // a later answer came first
  shown = turn
  if (catalogue) { state.clouds = catalogue; seen = clouds }
  state.models = f.models || []
  // Drawn again only when something a person can see has changed.
  const selected = dialog.open && route() === 'tools' && state.models.find((m) => m.id === state.name)
  const now = JSON.stringify([f.aliases, f.auto, f.autoUse, f.autoNow, board, selected, state.accounts, f.machines.map((m) => ({ ...m, seen: m.online ? '' : m.seen }))])
  Object.assign(state, { machines: f.machines, aliases: f.aliases || [], auto: f.auto || [], autoUse: f.autoUse, autoNow: f.autoNow, board: { ...board, each: board.each || {} } })
  if (now !== last || catalogue || (!route() && displayed !== state.recent)) {
    last = now; displayed = state.recent
    if (route() !== 'usage') page.render()
  }
}

// Signing in and out -----------------------------------------------------------------------------------------------------

page.door = (said = '') => {
  $('top').hidden = true
  $('status').hidden = true
  if (dialog.open) dialog.close()
  source?.close(); source = null
  closeLive(); clearComparison(); leaveMarket(true); leaveMachines()
  state.machines = state.recent = displayed = null
  shown = ++asked // a fleet read already in flight must not reopen the signed-out page
  const err = h('p.err', { role: 'alert', id: 'door-err' }, said), go = h('button.main', { type: 'submit' }, 'Sign in')
  const input = h('input', { id: 'admin', type: 'password', autocomplete: 'current-password', required: true, autofocus: true, 'aria-describedby': said ? 'door-err' : false })
  const wrong = (text) => { err.textContent = text; input.setAttribute('aria-invalid', 'true'); input.setAttribute('aria-describedby', 'door-err'); input.focus() }
  const methods = h('div.door-methods', { hidden: true })
  let busy = false
  const mark = document.querySelector('.brand svg')?.cloneNode(true)
  const art = document.createElement('template')
  art.innerHTML = '<svg class="door-art" viewBox="0 0 360 180" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M4 36h72c48 0 48 20 96 20h184"/><path d="M4 90h352"/><path d="M4 144h72c48 0 48-20 96-20h184"/><circle cx="4" cy="36" r="3.5" fill="currentColor"/><circle cx="4" cy="90" r="3.5" fill="currentColor"/><circle cx="4" cy="144" r="3.5" fill="currentColor"/><circle cx="76" cy="36" r="3" fill="currentColor"/><circle cx="76" cy="144" r="3" fill="currentColor"/><circle cx="172" cy="56" r="3" fill="currentColor"/><circle cx="172" cy="124" r="3" fill="currentColor"/><circle cx="356" cy="90" r="3.5" fill="currentColor"/></svg>'
  const form = h('form.panel.door', { onsubmit: async (e) => {
    e.preventDefault()
    if (busy) return
    const key = input.value.trim()
    if (!key) return wrong('Enter the admin key shown when the gateway started.')
    busy = true; go.disabled = true; go.textContent = 'Signing in…'; input.removeAttribute('aria-invalid'); err.textContent = ''
    try { await api('POST', '/session', { key }); main.replaceChildren(h('p.soft', { role: 'status' }, 'Reading the gateway…')); start() } catch (x) { busy = false; go.disabled = false; go.textContent = 'Sign in'; wrong(x.message) }
  } }, h('div.door-brand', mark && h('span.door-mark', mark), h('h1', 'Inferyard'), h('p.door-tag', 'One address for every model your machines are running.'), art.content.firstChild),
  h('div.door-form', h('h2', 'Sign in'), err, methods, h('label', `Admin key for ${location.host}`, input), go,
  h('p.small.soft', 'It was shown in the terminal when the gateway first started. On the gateway’s own machine, ', h('code', 'inferyard open'), ' signs you in without it.')))
  main.replaceChildren(form)
  auth().then((info) => {
    if (!info.entra) return
    methods.hidden = false
    methods.replaceChildren(
      h('a.button.main.entra', { href: info.loginURL || '/api/auth/entra/login' }, 'Sign in with Microsoft'),
      h('p.small.soft.or', 'or use the admin key'))
  })
  input.focus()
}

const freshKey = () => sure('Make a new admin key?', ['The old one stops working at once, and every other browser is signed out.', 'Clients and machines have keys of their own and aren’t affected.'], 'Make it', async () => {
  const { key } = await api('POST', '/admin')
  dialog.replaceChildren(h('form.stack', { method: 'dialog' }, h('h2', { id: 'says' }, 'Your new admin key'), h('p', 'Keep it somewhere safe. It is shown only now.'), code(key), h('.buttons', h('button.main', 'Done'))))
}, 'Keep the old one')

const away = (act) => async () => { $('me').hidePopover(); await act() }
$('who').append(icon('person'))
$('bell').append(icon('bell'))
$('bell').onclick = alerts
const theme = window.inferyardTheme, themeButton = $('theme'), themeNames = { auto: 'Auto', light: 'Light', dark: 'Dark' }
function drawTheme() {
  const choice = theme.choice, effective = theme.effective(), next = theme.next(), shown = choice === 'auto' ? `Auto (${effective})` : themeNames[choice]
  themeButton.replaceChildren(icon(choice === 'auto' ? 'auto' : choice), h('span.theme-label', shown))
  const label = `Appearance: ${shown}. Switch to ${themeNames[next]}`
  themeButton.setAttribute('aria-label', label)
  themeButton.title = label
}
themeButton.onclick = () => theme.cycle()
document.addEventListener('inferyard-theme', drawTheme)
drawTheme()
const jump = $('jump'), shortcut = /Mac|iPhone|iPad|iPod/.test(navigator.platform || navigator.userAgent) ? '⌘K' : 'Ctrl K'
jump.append(icon('find'), h('span', 'Jump to…'), h('kbd', shortcut))
jump.title = `Jump to a page or switch a model (${shortcut})`
jump.onclick = () => palette()
function drawAccount(user) {
  const entra = user?.method === 'entra'
  $('who').setAttribute('aria-label', entra && user.name ? `Your sign-in, ${user.name}` : 'Your sign-in')
  const note = entra
    ? `Signed in as ${user.name || user.email || 'Microsoft account'}${user.email && user.email !== user.name ? ` (${user.email})` : ''}.`
    : 'This browser is signed in for 90 days, with a key of its own.'
  $('me').replaceChildren(h('p.small.soft', note),
    h('button.plain', { onclick: away(async () => { await api('DELETE', '/session'); location.reload() }) }, 'Sign out'),
    h('button.plain', { onclick: away(async () => { await api('DELETE', '/sessions'); toast('Every other browser is signed out') }) }, 'Sign out everywhere else'),
    h('button.plain', { onclick: away(freshKey) }, 'New admin key'))
}
drawAccount(null)
$('address').append(h('code', location.host), icon('copy'))
$('address').setAttribute('aria-label', `Copy the address for your clients, ${location.origin}/v1`)
$('address').onclick = () => copy(location.origin + '/v1')

// Keeping up -------------------------------------------------------------------------------------------------------------

let source, soon, mine
/** After an update the page loads itself again, once nothing is being filled in. */
function renewed(version) {
  if (version === (mine ||= version)) return
  dialog.open ? dialog.addEventListener('close', () => location.reload(), { once: true }) : location.reload()
}
function reading() {
  closeLive()
  $('top').hidden = true
  $('status').hidden = true
  main.replaceChildren(h('p.soft.loading', { role: 'status' }, 'Reading the gateway…'))
}
function failed(e) {
  if (document.querySelector('.door')) return
  closeLive()
  $('top').hidden = true
  $('status').hidden = true
  main.replaceChildren(h('form.panel.failure', { role: 'alert', onsubmit: (event) => { event.preventDefault(); reading(); start() } },
    h('h1', 'Couldn’t reach the gateway'),
    h('p.soft', e?.message && e.message !== 'Failed to fetch' ? e.message : 'It may still be starting. Check that it is running, then try again.'),
    h('.buttons', h('button.main', { type: 'submit' }, 'Try again'))))
}
function start() {
  page.load().then(() => {
    page.render(); readProblems(); readAlerts().catch(() => {})
    api('GET', '/session').then((info) => drawAccount(info?.user || null)).catch(() => {})
    source?.close()
    source = new EventSource('/api/events')
    source.addEventListener('hello', (e) => {
      $('live').textContent = 'Connected'; $('live').dataset.state = 'live'
      renewed(JSON.parse(e.data).page)
      page.load().catch(() => {})
      readTraffic(source)
      syncLive()
    })
    source.addEventListener('fleet', () => page.load().catch(() => {}))
    source.addEventListener('routing', (e) => { if (route() === 'live') liveEvent(JSON.parse(e.data)) })
    source.addEventListener('request', (e) => {
      const r = JSON.parse(e.data)
      liveEvent(r); remember(r); heard(r); tried(r)
      if (state.made && r.key === state.made.id) { state.heard = r; page.render() }
      clearTimeout(soon); soon = setTimeout(() => { page.load().catch(() => {}); if (route() === 'usage') readUsage(); if (route() === 'requests') newer(); if (r.error) readProblems() }, 300) })
    source.onerror = () => { $('live').textContent = 'Reconnecting…'; $('live').dataset.state = 'retry'; syncLive(false) }
  }).catch((e) => { if (!document.querySelector('.door')) failed(e) })
}
setInterval(() => { if (state.machines && !document.hidden && !$('top').hidden) page.load().catch(() => {}) }, 2000)
addEventListener('resize', lines)
addEventListener('hashchange', () => {
  if (location.hash.startsWith('#/open/')) return location.reload()
  leaveMarket(); leaveMachines()
  if (dialog.open) dialog.close()
  closeLive()
  state.join = state.secret = state.made = ''; state.heard = null
  if (route() === 'usage') state.usage = null
  if (route() === 'requests') state.requests = null
  arrived = true; page.render(); $('workspace').scrollTop = 0
})
addEventListener('keydown', (e) => {
  const key = e.key.toLowerCase()
  if (key === 'k' && (e.metaKey || e.ctrlKey) && !$('top').hidden) { e.preventDefault(); palette(); return }
  if (key === 'z' && (e.metaKey || e.ctrlKey) && !e.shiftKey && !e.altKey && !/^(INPUT|TEXTAREA|SELECT)$/.test(e.target?.tagName) && !e.target?.isContentEditable && takeBack()) e.preventDefault()
})
$('skip').onclick = (e) => { e.preventDefault(); main.focus() } // the address says which page, so the link can't use it
const query = new URLSearchParams(location.search)
const authError = query.get('auth_error')
if (authError) {
  query.delete('auth_error')
  history.replaceState(null, '', location.pathname + (query.toString() ? '?' + query.toString() : '') + '#/live')
}
const link = location.hash.match(/^#\/open\/([\w-]+)$/)?.[1]
if (link) { // from "inferyard open". The code is taken out of the address before anything else.
  history.replaceState(null, '', '#/live')
  reading()
  api('POST', '/session', { code: link }).then(start, (e) => page.door(e.message))
} else if (authError) { page.door(authErrors[authError] || authErrors.failed) } else { reading(); start() }
