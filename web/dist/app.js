// The gateway's pages: which one is open, keeping it up to date, and signing in.
import { alerts, readAlerts } from './alerts.js'
import { $, api, code, copy, dialog, h, icon, offered, page, redraw, settle, state, sure, toast } from './ui.js'
import { limits } from './limits.js'
import { machines } from './machines.js'
import { lines } from './map.js'
import { models, palette } from './models.js'
import { newer, readProblems, requests } from './requests.js'
import { heard } from './talks.js'
import { tools } from './tools.js'
import { compare, tried } from './try.js'
import { readUsage, usage } from './usage.js'

const main = $('main'), pages = { '': models, try: compare, requests, usage, limits, tools, machines }
const route = () => { const r = location.hash.replace(/^#\/?|\?.*$/g, '').replace(/^connect$/, 'tools'); return r in pages ? r : '' }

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
  main.firstChild ? settle(main.firstChild, fresh) : main.append(fresh)
  lines()
  redraw()
  const top = arrived && main.querySelector('h1')
  if (top) { arrived = false; top.focus() } // so that a screen reader says where we are
}

let last = '', seen = '', asked = 0, shown = 0
page.load = async () => {
  const turn = ++asked
  const [f, board] = await Promise.all([api('GET', '/fleet'), api('GET', '/limits')])
  const clouds = f.machines.flatMap((m) => m.servers.filter((s) => s.cloud && offered(m, s)).map((s) => [s.place, s.count, s.checked].join(' '))).join()
  if (clouds !== seen) { state.clouds = clouds ? await api('GET', '/clouds') : []; seen = clouds } // too many to send with the fleet each time
  if (f.machines.some((m) => m.account) && !state.accounts && route() === 'machines') state.accounts = (await api('GET', '/accounts')).accounts
  if (turn < shown) return // a later answer came first
  shown = turn
  // Drawn again only when something a person can see has changed.
  const now = JSON.stringify([f.aliases, f.auto, f.autoUse, f.autoNow, board, state.accounts, f.machines.map((m) => ({ ...m, seen: m.online ? '' : m.seen }))])
  Object.assign(state, { machines: f.machines, aliases: f.aliases || [], auto: f.auto || [], autoUse: f.autoUse, autoNow: f.autoNow, board: { ...board, each: board.each || {} } })
  if (now !== last) { last = now; if (route() !== 'usage') page.render() }
}

// Signing in and out -----------------------------------------------------------------------------------------------------

page.door = (said = '') => {
  $('top').hidden = true
  if (dialog.open) dialog.close()
  source?.close(); source = null
  const err = h('p.err', { role: 'alert' }, said)
  main.replaceChildren(h('form.panel.door', { onsubmit: async (e) => {
    e.preventDefault()
    try { await api('POST', '/session', { key: $('admin').value }); main.replaceChildren(); start() } catch (x) { err.textContent = x.message }
  } }, h('div', h('h1', 'Inferyard'), h('p.soft', 'One address for every model your machines are running.')), h('label', `Admin key for ${location.host}`, h('input', { id: 'admin', type: 'password', autocomplete: 'current-password', autofocus: true })), err, h('button.main', { type: 'submit' }, 'Sign in'),
  h('p.small.soft', 'It was shown in the terminal when the gateway first started. On the gateway’s own machine, ', h('code', 'inferyard open'), ' signs you in without it.')))
}

const freshKey = () => sure('Make a new admin key?', ['The old one stops working at once, and every other browser is signed out.', 'Tools and machines have keys of their own and aren’t affected.'], 'Make it', async () => {
  const { key } = await api('POST', '/admin')
  dialog.replaceChildren(h('form.stack', { method: 'dialog' }, h('h2', { id: 'says' }, 'Your new admin key'), h('p', 'Keep it somewhere safe. It is shown only now.'), code(key), h('.buttons', h('button.main', 'Done'))))
}, 'Keep the old one')

const away = (act) => async () => { $('me').hidePopover(); await act() }
$('who').append(icon('person'))
$('bell').append(icon('bell'))
$('bell').onclick = alerts
$('me').append(h('p.small.soft', 'This browser is signed in for 90 days, with a key of its own.'),
  h('button.plain', { onclick: away(async () => { await api('DELETE', '/session'); location.reload() }) }, 'Sign out'),
  h('button.plain', { onclick: away(async () => { await api('DELETE', '/sessions'); toast('Every other browser is signed out') }) }, 'Sign out everywhere else'),
  h('button.plain', { onclick: away(freshKey) }, 'New admin key'))
$('address').append(h('code', location.host), icon('copy'))
$('address').setAttribute('aria-label', `Copy the address for your tools, ${location.origin}/v1`)
$('address').onclick = () => copy(location.origin + '/v1')

// Keeping up -------------------------------------------------------------------------------------------------------------

let source, soon, mine
/** After an update the page loads itself again, once nothing is being filled in. */
function renewed(version) {
  if (version === (mine ||= version)) return
  dialog.open ? dialog.addEventListener('close', () => location.reload(), { once: true }) : location.reload()
}
function start() {
  page.load().then(() => {
    page.render(); readProblems(); readAlerts().catch(() => {})
    source?.close()
    source = new EventSource('/api/events')
    source.addEventListener('hello', (e) => { $('live').textContent = ''; renewed(JSON.parse(e.data).page); page.load().catch(() => {}) })
    source.addEventListener('fleet', () => page.load().catch(() => {}))
    source.addEventListener('request', (e) => {
      const r = JSON.parse(e.data)
      heard(r); tried(r)
      if (state.made && r.key === state.made.id) { state.heard = r; page.render() }
      clearTimeout(soon); soon = setTimeout(() => { page.load().catch(() => {}); if (route() === 'usage') readUsage(); if (route() === 'requests') newer(); if (r.error) readProblems() }, 300) })
    source.onerror = () => { $('live').textContent = 'Reconnecting…' }
  }).catch(() => {})
}
setInterval(() => { if (state.machines && !document.hidden && !$('top').hidden) page.load().catch(() => {}) }, 2000)
addEventListener('resize', lines)
addEventListener('hashchange', () => {
  if (location.hash.startsWith('#/open/')) return location.reload()
  if (dialog.open) dialog.close()
  state.join = state.secret = state.made = ''; state.heard = null
  if (route() === 'usage') state.usage = null
  if (route() === 'requests') state.requests = null
  arrived = true; page.render(); scrollTo(0, 0)
})
addEventListener('keydown', (e) => { if (e.key.toLowerCase() === 'k' && (e.metaKey || e.ctrlKey) && !$('top').hidden) { e.preventDefault(); palette() } })
$('skip').onclick = (e) => { e.preventDefault(); main.focus() } // the address says which page, so the link can't use it
const link = location.hash.match(/^#\/open\/([\w-]+)$/)?.[1]
if (link) { // from "inferyard open". The code is taken out of the address before anything else.
  history.replaceState(null, '', '#/')
  api('POST', '/session', { code: link }).then(start, (e) => page.door(e.message))
} else start()
