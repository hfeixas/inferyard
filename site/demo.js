import { $, page, state, h, icon, status, takeBack, dialog, redraw, settle, askable, count, span } from './ui/ui.js'
import { models, palette, mac } from './ui/models.js'
import { lines } from './ui/map.js'
import { compare } from './ui/try.js'
import { limits, limitButton, held } from './ui/limits.js'
import { requests, readRequests } from './ui/requests.js'
import { usage, readUsage } from './ui/usage.js'
import { createSimulation } from './simulation.js'

const start = location.hash.startsWith('#/?') ? Object.fromEntries(new URLSearchParams(location.hash.slice(3))) : {}
if (location.hash.startsWith('#/?')) history.replaceState(null, '', '#/')
const sim = page.simulation = createSimulation(start)
const pages = { '': models, try: compare, requests, usage, limits, tools, machines }
const main = $('main')
const route = () => {
  const key = location.hash.slice(2).split('?')[0]
  return Object.hasOwn(pages, key) ? key : ''
}
const reduced = matchMedia('(prefers-reduced-motion: reduce)')
let sending = false, away = start.offline || '', arrived = false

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
  sim.toggle(m.id)
  away = m.online ? '' : m.id
  page.load()
  const a = state.aliases.find(a => a.name === $('route').value)
  report(m.name + (m.online ? ' is back online.' : ' is offline.') + (a ? a.machine ? ' ' + a.name + ' now goes to ' + a.machine + '.' : ' No route available for ' + a.name + '.' : ''))
}

async function send(id) {
  if (sending || !$('route').value) return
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
  main.firstChild ? settle(main.firstChild, fresh) : main.append(fresh)
  controls()
  lines()
  redraw()
  if (arrived && title) {
    arrived = false
    main.querySelector('h1').focus({ preventScroll: true })
  }
}

function navigate() {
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
}

$('skip').onclick = e => { e.preventDefault(); main.focus() }
$('restart').onclick = () => location.reload()
$('power').onclick = () => power(selectedMachine())
$('send').onclick = () => send($('client').value)
$('route').onchange = () => { away = ''; report(''); controls() }
$('jump').append(icon('find'), 'Jump to…', h('kbd', mac ? '⌘ K' : 'Ctrl K'))
$('jump').onclick = palette
$('theme').append(icon(matchMedia('(prefers-color-scheme: dark)').matches ? 'moon' : 'sun'))
$('theme').onclick = () => {
  const dark = getComputedStyle(document.documentElement).colorScheme === 'dark' ||
    (!document.documentElement.dataset.theme && matchMedia('(prefers-color-scheme: dark)').matches)
  document.documentElement.dataset.theme = dark ? 'light' : 'dark'
  $('theme').replaceChildren(icon(dark ? 'sun' : 'moon'))
}
addEventListener('keydown', e => {
  if (!(e.ctrlKey || e.metaKey) || e.altKey || e.shiftKey || dialog.open) return
  if (e.key.toLowerCase() === 'k') { e.preventDefault(); palette() }
  if (e.key.toLowerCase() === 'z' && !e.target.matches('input,textarea,[contenteditable]') && takeBack()) e.preventDefault()
})
addEventListener('resize', lines)
document.fonts.ready.then(lines)
addEventListener('hashchange', () => { arrived = true; navigate() })
navigate()
