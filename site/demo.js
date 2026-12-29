import { $, page, state, h, icon, status, takeBack, dialog, redraw, settle, askable, count, span } from './ui/ui.js'
import { models, palette, mac } from './ui/models.js'
import { lines } from './ui/map.js'
import { closeLive, livePage } from './ui/live.js'
import { compare } from './ui/try.js'
import { limits, limitButton, held } from './ui/limits.js'
import { requests, readRequests } from './ui/requests.js'
import { usage, readUsage } from './ui/usage.js'
import { createSimulation } from './simulation.js'

const start = location.hash.startsWith('#/?') ? Object.fromEntries(new URLSearchParams(location.hash.slice(3))) : {}
if (location.hash.startsWith('#/?')) history.replaceState(null, '', '#/')
const sim = page.simulation = createSimulation(start)
const pages = { live: livePage, '': models, try: compare, requests, usage, limits, tools, machines }
const main = $('main')
const route = () => {
  const key = location.hash.slice(2).split('?')[0]
  return location.hash && Object.hasOwn(pages, key) ? key : 'live'
}
const reduced = matchMedia('(prefers-reduced-motion: reduce)')
let sending = false, away = start.offline || '', arrived = false
let samples, sequence = 0, automatic = !reduced.matches

// Only Live generates traffic, and only through the same in-memory router as
// Send request. Cancel a pending sample before taking manual control or leaving.
function stopSamples() {
  samples?.abort(); samples = null
  $('stream').textContent = 'Start samples'
}
function startSamples() {
  if (samples || !automatic || route() !== 'live' || document.hidden) return
  samples = new AbortController()
  const { signal } = samples
  async function sample() {
    if (dialog.open || sending || signal.aborted) return
    const names = ['coding', 'review', 'fast', 'auto'], clients = ['codex', 'claude', 'cursor']
    const i = sequence++
    try {
      await sim.send(names[i % names.length], clients[i % clients.length], async () => {
        signal.throwIfAborted()
        await page.load()
        await new Promise(resolve => {
          const done = () => { signal.removeEventListener('abort', done); clearTimeout(end); resolve() }
          const end = setTimeout(done, 3400)
          signal.addEventListener('abort', done)
        })
        signal.throwIfAborted()
      })
    } catch (e) { if (!signal.aborted) throw e }
    if (route() === 'live') await page.load()
  }
  const loop = setInterval(sample, 2450)
  signal.addEventListener('abort', () => clearInterval(loop))
  $('stream').textContent = 'Stop samples'
  sample()
}
function manual() { automatic = false; stopSamples() }

function inventory(title, description, cards) {
  return h('div', h('.head', h('div', h('h1', title), h('p', description))), h('.demo-cards', cards))
}

function tools() {
  return inventory('Clients', 'Send a sample request as one of these clients, or set its limits.', state.board.keys.map(t =>
    h('section.panel', h('h2', t.name), h('p', count(t.use.tokens) + ' tokens today'), held(t),
      h('.buttons', h('button', { onclick: () => send(t.id), disabled: sending }, 'Send request'), limitButton(t),
        h('a', { href: '#/requests?tool=' + encodeURIComponent(t.name) }, 'Requests')))))
}

function machines() {
  return inventory('Machines', 'Disconnect a machine and check Models to see which routes change.', state.machines.map((m, i) =>
    h('section.panel', h('h2', m.name), status(m.online ? 'ready' : 'down', m.online ? 'Online' : 'Offline'),
      h('p', m.memoryGB + ' GB · ' + m.servers[0].name), h('ul', m.servers[0].models.map(x => h('li', x.id))),
      h('.buttons', h('button', { onclick: () => power(m), disabled: sending }, m.online ? 'Take offline' : 'Reconnect'),
        limitButton(state.board.machines[i])))))
}

function options(el, entries) {
  const value = el.value
  if (entries.length === el.length && entries.every(([k, label], i) => el[i].value === k && el[i].text === label)) return
  el.replaceChildren(...entries.map(([key, label]) => new Option(label, key, false, key === value)))
}

function selectedMachine() {
  const asked = $('route').value
  const primary = state.aliases.find(a => a.name === asked)?.targets[0] || asked
  const id = /^auto(:|$)/.test(primary) ? state.auto[0]?.model : primary.split('/').at(-1)
  return state.machines.find(m => m.id === away) || state.machines.find(m => m.servers.some(s => s.models.some(x => x.id === id)))
}

function controls() {
  const key = route()
  $('notice').textContent = key === 'try' ? 'Use a sample question to compare scripted replies. No prompt leaves this tab.'
    : 'Try a request or take a machine offline. Refresh to reset.'
  $('controls').hidden = key === 'try'
  $('stream').hidden = key !== 'live'
  options($('client'), state.board.keys.map(k => [k.id, k.name]))
  options($('route'), askable().map(name => [name, name]))
  const m = selectedMachine()
  $('power').hidden = !m || key === 'machines'
  if (m) $('power').textContent = m.online ? 'Take ' + m.name + ' offline' : 'Reconnect ' + m.name
  $('power').disabled = sending
  $('send').disabled = sending || !$('route').value
}

function report(text, link = false) {
  $('result').hidden = !text
  $('result').replaceChildren(text)
  if (link) $('result').append(h('a', { href: '#/requests' }, 'View requests →'))
}

function power(m) {
  manual()
  sim.toggle(m.id)
  away = m.online ? '' : m.id
  page.load()
  const a = state.aliases.find(a => a.name === $('route').value)
  report(m.name + (m.online ? ' is back online.' : ' is offline.') + (a ? a.machine ? ' ' + a.name + ' now goes to ' + a.machine + '.' : ' No route available for ' + a.name + '.' : ''))
}

async function send(id) {
  if (sending || !$('route').value) return
  manual()
  $('client').value = id
  sending = true
  try {
    const r = await sim.send($('route').value, id, async r => {
      report('Routing ' + r.asked + ' to ' + r.machine + '…')
      await page.load()
      if (!reduced.matches) await new Promise(done => setTimeout(done, 820))
    })
    report([r.client, r.asked, r.error || r.model + ' on ' + r.machine + ' · first token in ' + span(r.firstMs)].join(' → '), route() !== 'requests')
  } finally {
    sending = false
    await page.load()
    if (route() === 'requests') readRequests()
    if (route() === 'usage') readUsage()
  }
}

page.load = async () => {
  Object.assign(state, sim.snapshot())
  page.render()
}
page.render = () => {
  if (document.body.classList.contains('pulling')) return
  const key = route(), fresh = pages[key]()
  if (key === 'try') fresh.querySelector('#prompt').placeholder = 'Pick a sample below or say hello.'
  fresh.dataset.key = 'page-' + key
  const title = fresh.querySelector('h1')
  if (title) title.tabIndex = -1
  if (main.firstChild !== fresh) {
    if (key === 'live' || !main.firstChild) main.replaceChildren(fresh)
    else settle(main.firstChild, fresh)
  }
  controls()
  if (!key) lines()
  redraw()
  if (arrived && title) {
    arrived = false
    main.querySelector('h1').focus({ preventScroll: true })
  }
}

function navigate() {
  stopSamples()
  closeLive()
  dialog.close()
  if (!sending) report('')
  state.requests = state.usage = null
  for (const a of document.querySelectorAll('#top nav a')) {
    if (a.hash === '#/' + route()) {
      a.setAttribute('aria-current', 'page')
      document.title = a.textContent + ' · Inferyard demo'
      a.scrollIntoView({ block: 'nearest', inline: 'nearest' })
    } else a.removeAttribute('aria-current')
  }
  $('workspace').scrollTop = 0
  page.load()
  startSamples()
}
$('stream').onclick = () => {
  if (samples) manual()
  else { automatic = true; startSamples() }
}
document.addEventListener('visibilitychange', () => document.hidden ? stopSamples() : startSamples())
reduced.onchange = () => { if (reduced.matches) manual() }

$('skip').onclick = e => { e.preventDefault(); main.focus() }
$('restart').onclick = () => location.reload()
$('power').onclick = () => power(selectedMachine())
$('send').onclick = () => send($('client').value)
$('route').onchange = () => { away = ''; report(''); controls() }
$('jump').append(icon('find'), 'Jump to…', h('kbd', mac ? '⌘ K' : 'Ctrl K'))
$('jump').onclick = palette
const isDarkTheme = () => getComputedStyle(document.documentElement).colorScheme === 'dark' ||
  (!document.documentElement.dataset.theme && matchMedia('(prefers-color-scheme: dark)').matches)
function syncThemeButton() {
  const dark = isDarkTheme(), label = dark ? 'Switch to light theme' : 'Switch to dark theme'
  $('theme').replaceChildren(icon(dark ? 'moon' : 'sun'))
  $('theme').setAttribute('aria-label', label)
  $('theme').title = label
}
syncThemeButton()
$('theme').onclick = () => {
  document.documentElement.dataset.theme = isDarkTheme() ? 'light' : 'dark'
  syncThemeButton()
}
addEventListener('keydown', e => {
  if (!(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey || dialog.open) return
  if (e.key.toLowerCase() === 'k') { e.preventDefault(); palette() }
  if (e.key.toLowerCase() === 'z' && !e.target.matches('input,textarea,[contenteditable]') && takeBack()) e.preventDefault()
})
let resizeFrame = 0
addEventListener('resize', () => {
  if (!resizeFrame) resizeFrame = requestAnimationFrame(() => { resizeFrame = 0; lines() })
})
document.fonts.ready.then(lines)
addEventListener('hashchange', () => { arrived = true; navigate() })
navigate()
