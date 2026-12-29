// Models: each name your clients ask for, what is running, and the way from one to the other.
import { demo, age, answers, anyAuto, ago, api, cloudChat, copy, COSTS, count, dialog, engine, h, icon, inCloud, isAuto, latest, listed, live, offered, page, pane, plural, rate, redraw, sheet, shut, state, status, still, stops, toast } from './ui.js'
import { held, limit, limitForModel, rowOf } from './limits.js'
import { cost, prices } from './prices.js'
import { commands, welcome } from './machines.js'
import { called } from './clouds.js'
import { capabilities, factsFor, summary } from './capabilities.js'
import { colour, light, pull } from './map.js'
import { chooser, menu, several } from './menu.js'
import { problems } from './requests.js'
import { traffic } from './traffic.js'
import { policy } from './policy.js'
import { onTrial, restore, trial } from './trial.js'

const runs = (t) => isAuto(t) ? anyAuto() : answers(t).length > 0
const same = (a, b) => a.toLowerCase() === b.toLowerCase()
export const room = (n) => n >= 1048576 ? +(n / 1048576).toFixed(1) + 'M' : Math.round(n / 1024) + 'K'
export const mac = /Mac|iPhone|iPad/.test(navigator.platform)
const byName = () => state.aliases.toSorted((a, b) => a.name.localeCompare(b.name))

export function models() {
  if (!state.machines.length) return welcome()
  const look = (e) => {
    const map = e.currentTarget
    // A parked mouse must not override the route being inspected with the keyboard.
    map.keyboard = e.type === 'keydown' || (e.type === 'focusin' && e.target.matches(':focus-visible'))
    light(map)
  }
  const fleet = state.machines.filter((m) => !m.account), online = fleet.filter((m) => m.online).length
  const loaded = new Set()
  for (const { x, s } of live()) if (!s.cloud && x.loaded) loaded.add(x.id)
  const totals = [fleet.length && `${online} of ${plural(fleet.length, 'machine')} online`, plural(loaded.size, 'model loaded', 'models loaded'), state.clouds.length && plural(state.clouds.length, 'cloud model')].filter(Boolean)
  return h('div.home', h('.head', h('div', h('.titled', h('h1', 'Models'), trouble()), h('p', totals.join(' · '))), h('.buttons', h('button.find-model', { onclick: palette, title: 'Jump to a page or switch a model' }, icon('find'), 'Jump to…', h('kbd', mac ? '⌘K' : 'Ctrl K')), h('button', { onclick: () => policy() }, icon('route'), 'Edit routing'), h('button.main', { onclick: () => edit() }, icon('plus'), 'Add a name'))),
    news(), h('.map', { 'data-key': 'map', onpointerover: look, onpointerleave: look, onfocusin: look, onfocusout: look, onkeydown: look }, traffic(), names(), running()), problems())
}

// Switching --------------------------------------------------------------------------------------------------------------

const plain = (a) => ({ name: a.name, targets: a.targets, spill: a.spill, trial: a.trial })

/** What a name's models are with another one first. The fallbacks stay as they are; one of them changes places with the first. */
const first = (a, id) => { const i = a.targets.findIndex((t) => same(t, id)); return i < 0 ? [id, ...a.targets.slice(1)] : a.targets.map((t, n) => n === 0 ? id : n === i ? a.targets[0] : t) }

/** Puts a model first behind one name or more, in one step that one click takes back. */
export async function use(id, ...names) {
  const was = state.aliases.filter((a) => names.includes(a.name) && !same(a.targets[0], id)).map(plain)
  if (!was.length) return toast(`${listed(names)} use${names.length === 1 ? 's' : ''} ${id} already`)
  try {
    for (const a of was) await api('PUT', '/aliases', { ...a, targets: first(a, id) })
    await page.load()
    const on = isAuto(id) ? '' : [...new Set(answers(id).map((l) => l.m.name))], cloud = inCloud(id)
    toast(`${listed(was.map((a) => a.name))} now use${was.length === 1 ? 's' : ''} ${id}${isAuto(id) || (cloud && !on.length) ? '' : on.length ? ' on ' + listed(on) : ', which isn’t running yet'}`, async () => { for (const a of was) await restore(a) })
  } catch (e) { toast(e.message) }
}

const load = (s) => s.load?.slots ? [Math.max(s.load.running, Math.min(s.ours, s.load.slots)), s.load.slots] : null
/** How a model is doing. All its places taken is busy; with others waiting for one it is full. */
export const how = ({ s, x }) => x.resting ? 'resting' : x.spent ? 'spent' : s.state === 'busy' && s.load?.waiting > 0 ? 'full' : s.state
const order = ['Used before', 'Running now', 'Loads when asked for']
const fresh = (x) => x.since && Date.now() - new Date(x.since) < 36e5

/** Every model to choose from: the one used before, then what runs, the newest on top. a is the name it is for, if there is one yet. */
export function choices(act, a, taken = a ? [a.targets[0]] : []) {
  const chosen = (id) => taken.some((t) => same(t, id)), away = a?.choice > 0 && a.model
  const mark = (id) => away && same(id, a.model) ? h('span.state.ready', icon('check'), 'Answering now') : chosen(id) && h('span.state.off', icon('check'), away ? 'Your choice' : 'In use')
  const before = a?.before && !same(a.before, a.targets[0]) ? a.before : ''
  const by = new Map(), was = a?.model && answers(a.model)[0]?.x.context
  for (const l of live()) if (l.x.kind === 'chat' && !l.s.cloud) { const k = l.x.id.toLowerCase(); by.has(k) ? by.get(k).push(l) : by.set(k, [l]) }
  const here = [...by.values()].map((all) => {
    const { x, s } = all[0], speed = Math.max(0, ...all.map((l) => l.x.speed.write || 0)), busy = all.map((l) => load(l.s)).filter(Boolean), well = all.find((l) => ['ready', 'busy'].includes(how(l))) || all[0], out = ['resting', 'spent'].includes(how(well))
    return { group: same(x.id, before) ? 'Used before' : x.loaded ? 'Running now' : 'Loads when asked for', still: chosen(x.id) || out, id: x.id, text: x.id, find: all.map((l) => l.m.name).join(' '), since: x.since || '', act: () => act(x.id),
      note: [listed([...new Set(all.map((l) => l.m.name))]), speed > 0 && ', ' + rate(speed), x.context && [', ', was && x.context < was ? h('span.busy', `${room(x.context)} context, was ${room(was)}`) : `${room(x.context)} context`]],
      end: [out && status(how(well)), mark(x.id) || (!out && x.loaded && [fresh(x) && h('span.new', 'New'), busy.length ? h('span.small.soft', `${busy.reduce((n, b) => n + b[1] - b[0], 0)} of ${busy.reduce((n, b) => n + b[1], 0)} free`) : status(how(well))])] }
  }).sort((p, q) => order.indexOf(p.group) - order.indexOf(q.group) || q.since.localeCompare(p.since) || p.text.localeCompare(q.text))
  const gone = [...new Set([before, ...(a?.targets || [])])].filter((t) => t && !runs(t) && !inCloud(t)).map((t) => ({ group: same(t, before) ? 'Used before' : 'Not running', still: true, id: t, text: t, note: same(t, before) && 'Not running', act: () => act(t), end: mark(t) }))
  return [...gone.filter((x) => x.group === order[0]), ...here, ...(anyAuto() ? [{ group: 'Automatic', id: 'auto', text: 'auto', note: 'Picks a model for each request', still: chosen('auto'), act: () => act('auto'), end: mark('auto') }] : []), ...gone.filter((x) => x.group !== order[0]),
    ...clouded().filter((id) => !by.has(id.toLowerCase())).map((id, _, all) => ({ group: COSTS, id: 'cloud ' + id, text: id, note: apart(age(inCloud(id))), quiet: all.length > 80, still: chosen(id), act: () => act(id), end: mark(id) }))]
}
/** Parts of a note with commas between them. */
const apart = (all) => { const out = all.filter(Boolean).flatMap((x, i) => i ? [', ', x] : [x]); return out.length > 0 && out }
const clouded = () => cloudChat().filter((id) => !state.aliases.some((x) => x.name === id) && !isAuto(id))
const anyway = (act) => (typed) => ({ group: 'Not running', id: 'anyway', text: `Use “${typed}” anyway`, note: 'No model by this name is running now', act: () => act(typed) })

const swap = (from, a) => { const act = (id) => use(id, a.name); menu(from, `Switch ${a.name} to`, { placeholder: 'Find a model', items: () => choices(act, a), other: anyway(act) }) }

/** Which names a model is for: the other way round, and several at once. */
export const useFor = (from, id, then) => several(from, `Use ${id} for`, { items: byName().map((a) => ({ id: a.name, note: same(a.targets[0], id) ? '' : `now ${a.targets[0]}`, has: same(a.targets[0], id) })),
  word: (n) => n > 1 ? `Switch ${n} names` : 'Switch', act: async (names) => { await use(id, ...names); then?.() }, more: ['A new name', () => edit(null, id)] })

/** Everything by typing: "cod qwen" is coding to Qwen. */
export function palette() {
  if (dialog.open || !state.machines?.length) return
  const go = (hash) => () => { location.hash = hash }
  menu(null, 'Switch a model, or go to a page', { placeholder: 'Type a name and a model, such as coding qwen', items: (typed) => [
    ...byName().map((a) => ({ group: 'Switch', id: 'name ' + a.name, text: a.name, note: `now ${a.model || a.targets[0]}`, act: () => swap(button(a), a) })),
    ...(typed ? byName().map((a) => ({ group: 'Trial', id: 'trial ' + a.name, text: a.trial ? `The trial for ${a.name}` : `Try another model for ${a.name}`, note: a.trial ? a.trial.model : 'on some of its conversations', act: () => trial(button(a), a.name) })) : []),
    ...(typed ? byName().flatMap((a) => choices((id) => use(id, a.name), a).filter((c) => !c.quiet && !same(c.id, a.targets[0])).map((c) => ({ ...c, group: 'Switch', id: a.name + ' to ' + c.id, text: `${a.name} to ${c.text}`, end: null, still: false }))) : []),
    ...(typed ? [
      { group: 'Actions', id: 'act-policy', text: 'Edit routing policy', note: 'Fallbacks, spill and route simulation', act: () => policy() },
      { group: 'Actions', id: 'act-alias', text: 'Add a name', note: 'Create an alias for clients to ask for', act: () => edit() },
      { group: 'Actions', id: 'act-auto', text: 'Configure auto routing', note: 'Code, reasoning, vision and quick jobs', act: () => autos() },
    ] : []),
    ...(typed ? [...live()].filter((l) => l.x.kind === 'chat' && !l.s.cloud).map(({ m, x }) => ({ group: 'Try', id: `try ${m.name}/${x.id}`, text: `Try ${x.id}`, note: `on ${m.name}`, find: m.name, act: go(tryIt(m, x)) })) : []),
    ...(typed && !demo ? state.machines.filter((m) => !m.account).map((m) => ({ group: 'Marketplace', id: `market ${m.id}`, text: `Marketplace · ${m.name}`, note: m.online ? kind(m) : 'Offline', act: go('#/market?machine=' + encodeURIComponent(m.id)) })) : []),
    ...[['Live traffic', '#/live'], ['Models', '#/'], ...demo ? [] : [['Marketplace · engines and Hugging Face models', '#/market']], ['Try models side by side', '#/try'], ['Requests', '#/requests'], ['Failed requests', '#/requests?failed=1'], ['Conversations', '#/requests?by=talk'], ['Usage', '#/usage'], ['Limits', '#/limits'], ['Clients', '#/tools'], ['Machines', '#/machines']].map(([text, to]) => ({ group: 'Go to', id: to, text, act: go(to) }))] })
}

// What needs a look ------------------------------------------------------------------------------------------------------

const button = (a) => document.querySelector(`[data-key="${CSS.escape('name ' + a.name)}"] .swap`)
/** Beside the heading, so that nothing on the page moves when a name goes down. */
function trouble() {
  const out = byName().filter((a) => a.state === 'down' || a.state === 'spent')
  const spent = out.filter((a) => a.state === 'spent'), down = out.filter((a) => a.state === 'down')
  const parts = [spent.length && `${listed(spent.map((a) => a.name))} ${spent.length > 1 ? 'are' : 'is'} stopped by a limit`, down.length && `${listed(down.map((a) => a.name))} ${down.length > 1 ? 'are' : 'is'} down`].filter(Boolean).join(' and ')
  return h('div', { role: 'status' }, out.length > 0 && h('button.plain.alarm', { type: 'button', onclick: () => { const b = button(out[0]); b.scrollIntoView({ block: 'center' }); b.focus() } }, status(spent.length ? 'spent' : 'down', parts)))
}

const dismissed = new Set(demo ? [] : JSON.parse(localStorage.getItem('dismissed') || '[]'))
let shown = new Set(), later
const tryIt = (m, x) => '#/try?with=' + encodeURIComponent(`${m.name}/${x.id}`)
function news() {
  const rows = [], drawn = new Set(), open = document.querySelector('.home')
  for (const { m, s, x } of live()) {
    const id = `${s.place} ${x.id} ${x.since}`, done = () => { dismissed.add(id); if (!demo) localStorage.setItem('dismissed', JSON.stringify([...dismissed].slice(-50))); page.render() }
    if (!fresh(x) || x.kind !== 'chat' || s.cloud || dismissed.has(id) || state.aliases.some((a) => a.targets.some((t) => same(t, x.id)))) continue
    if (open && !shown.has(id) && !still()) { clearTimeout(later); later = setTimeout(() => page.render(), 1100); continue }
    drawn.add(id)
    rows.push(h('.notice', { 'data-key': 'new ' + id }, h('span.new', 'New'), h('p', h('b', x.id), ` started on ${m.name} ${ago(x.since)}.`), h('a.button', { href: tryIt(m, x) }, 'Try it'), h('button', { onclick: (e) => useFor(e.currentTarget, x.id, done) }, 'Use it for…'), h('button.plain.only', { 'aria-label': `Dismiss ${x.id}`, onclick: done }, icon('close'))))
  }
  shown = drawn
  return rows.length > 0 && h('.news', { 'data-key': 'news' }, rows)
}

// The names --------------------------------------------------------------------------------------------------------------

const names = () => h('section.names', { 'aria-label': 'Names' }, h('h2.lead', 'Names your clients ask for'),
  h('button.name.auto', { 'data-key': 'auto', 'data-alias': 'auto', onclick: autos }, h('span', h('b', 'auto'), 'Picks a model for each request'), h('span', goes())), byName().map(name))

const who = (u, name) => u?.tools?.length > 0 && h('span.who', h('span', { title: `Asked for by ${u.tools.join(', ')} in the last day` }, u.tools[0], u.tools.length > 1 && ` +${u.tools.length - 1}`), u.failed > 0 && [' ', h('a.failing', { href: '#/requests?failed=1&name=' + encodeURIComponent(name) }, `${count(u.failed)} failed`)])
const fixLimit = (a) => a.state === 'spent' && h('button.link.fix-limit', { type: 'button', onclick: () => limitForModel(a.targets[0]) }, 'Change limit')

/** One name: the model you chose for it, how that is going, and the end of its line. */
function name(a) {
  const own = answers(a.targets[0])[0]?.x.id || a.targets[0], rest = a.targets.slice(1), then = rest.length ? `then ${rest[0]}${rest.length > 1 ? ` +${rest.length - 1}` : ''}` : 'no fallback'
  const says = a.choice > 0 ? [h('b', a.model), ' answers for now. ', a.why] : a.choice < 0 ? a.why : a.next ? `full, so new requests go to ${a.next}` : a.state === 'full' ? 'full, so new requests wait their turn' : then
  return h('.name', { 'data-key': 'name ' + a.name, 'data-alias': a.name, style: { '--line': colour(a.name) } },
    h('header', h('h3', a.name), status(a.state), !a.trial && h('button.plain', { 'aria-label': `Trial of another model for ${a.name}`, title: 'Give another model a share of its conversations', onclick: (e) => trial(e.currentTarget, a.name) }, 'Trial'), h('button.plain', { 'aria-label': 'Edit ' + a.name, onclick: () => edit(a) }, 'Edit')),
    h('button.swap' + (a.choice < 0 ? '.gone' : ''), { 'aria-label': `Switch ${a.name}, now ${own}`, title: own, onclick: (e) => swap(e.currentTarget, a) }, h('span', { title: own }, own), icon('open')),
    onTrial(a),
    a.ends?.length > 0 && h('div.ends', { 'data-key': 'ends' }, a.ends.map((e) => h('p' + (e.soon ? '.busy' : ''), `${e.model} ${stops(e.at)}`))),
    h('footer', { 'data-key': 'how' }, h('p' + (a.choice > 0 ? '.busy' : a.choice < 0 ? '.failing' : '.fine'), { title: rest.length > 1 ? 'then ' + listed(rest, 9) : '' }, a.machine && a.choice === 0 && h('span.place', `on ${a.machine}, `), says), fixLimit(a), who(a, a.name)),
    h('span.plug', { 'data-key': 'plug', role: 'button', tabindex: '0', 'aria-label': `Move ${a.name} to another model`, title: 'Drag, or press Enter, to move to another model', onpointerdown: (e) => pull(e, a.name, (id) => use(id, a.name), () => swap(button(a), a)), onkeydown: (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); swap(e.currentTarget, a) } } }))
}

/** Where auto sends the most common kind of work. */
const goes = () => { const c = state.auto.find((a) => a.kind === 'code' && a.model); return c ? `Code goes to ${c.model}.` : 'No model is running.' }

// What is running --------------------------------------------------------------------------------------------------------

export const kind = (m) => [m.os === 'darwin' ? 'Mac' : m.os === 'linux' ? 'Linux' : m.os, m.memoryGB && m.memoryGB + ' GB'].filter(Boolean).join(', ')
/** What a model is for, when it isn't chat. */
const sorts = { embedding: 'Embeddings', rerank: 'Ranks results', image: 'Makes images', speech: 'Speaks', transcription: 'Writes down speech', other: 'Not for chat' }
const unfolded = new Set()

function running() {
  const idle = state.machines.reduce((n, m) => n + (m.online && !m.account ? m.servers.filter((s) => !s.front && !offered(m, s) && s.state !== 'loading').length : 0), 0)
  return h('section.yard', { 'aria-label': 'Running' }, h('.over2', h('h2.lead', 'Models running now'), idle > 0 && h('a.small', { href: '#/machines' }, `${plural(idle, 'more server')} found, not in use`)), state.machines.map(machine))
}

function machine(m) {
  const servers = m.online ? m.servers.filter((s) => offered(m, s) || (s.shared && s.state === 'loading')) : [], row = rowOf('machine ' + m.id)
  const active = servers.reduce((n, s) => n + s.ours, 0)
  return h('section.panel.machine', { 'data-key': m.id, 'aria-label': m.name }, h('header', h('h3', m.account ? called(m) : m.name), h('span.small.soft', m.account ? 'Cloud' : m.online ? kind(m) : m.seen ? 'Last seen ' + ago(m.seen) : 'Not seen yet'), !m.online && status('away'),
    active > 0 && h('span.in-flight', { 'data-key': 'in-flight' }, `${active} in flight`),
    m.online && !servers.length && (m.account ? h('a.small', { href: '#/machines' }, m.servers[0].state === 'needs-key' ? 'Needs a new key' : 'Not in use') : h('span.small.soft', 'No model is running')), held(row) && h('button.link.small', { onclick: () => limit(row), title: 'Limits for ' + m.name }, held(row))),
  servers.flatMap((s) => s.cloud ? [cloud(m, s)] : shelf(m, s)))
}

/** A proxy to a cloud: one card for all its models, with a list to choose from. */
function cloud(m, s) {
  const mine = state.clouds.filter((x) => x.place === s.place), chat = mine.filter((x) => x.kind === 'chat'), rest = mine.filter((x) => sorts[x.kind] && x.kind !== 'other')
  const names = (id) => state.aliases.filter((a) => a.targets.some((t) => inCloud(t)?.id === id)).map((a) => a.name), used = [...new Set(chat.flatMap((x) => names(x.id)))]
  const again = async () => { try { await api('POST', '/clouds', { place: s.place }); toast('Checking which models are set up there') } catch (e) { toast(e.message) } }
  const editCapabilities = () => {
    const rows = latest(mine).map((x) => ({ id: x.id, text: x.id, note: summary(x) || sorts[x.kind], act: () => capabilities(x.id, s.place, deployment(m, s)) }))
    const c = chooser({ label: 'Model capabilities', placeholder: 'Find a model', items: () => rows })
    sheet(() => pane({ title: 'Capabilities', sub: `Choose a model on ${deployment(m, s)}.`, body: c.el }))
    c.input.focus()
  }
  const pick = (from) => menu(from, 'Choose a cloud model', { placeholder: 'Find a model', items: () => [
    ...latest(chat).map((x) => ({ group: 'Chat', id: x.id, text: x.id, note: apart([names(x.id).length > 0 && `Used by ${listed(names(x.id))}`, ...age(x), cost(x.price)]), act: () => useFor(from, x.id) })),
    ...latest(rest).map((x) => ({ group: 'Other work. Copies the name, for a client to ask for', id: x.id, text: x.id, note: apart([sorts[x.kind], ...age(x)]), act: () => copy(x.id) }))] })
  return h('.model', { 'data-key': 'cloud ' + s.place, 'data-model': 'cloud ' + s.place }, h('h4', s.engine === 'azure' ? s.name : 'Cloud models'),
    h('.right', status(s.state), mine.length > 0 && h('button.plain', { onclick: (e) => pick(e.currentTarget) }, 'Choose a model…')),
    h('.facts', h('span', h('b', String(chat.length)), ' for chat'), rest.length > 0 && h('span', h('b', String(rest.length)), ' for other work'), h('span', 'may cost money'), used.length > 0 && h('span.used', `behind ${listed(used)}`)),
    h('p.why.soft', s.checking ? `Finding out which models are set up there. ${s.checking} to go.` : s.unset > 0 && `${s.unset} more are listed, but aren’t set up there, so they can’t answer.`, ' ',
      !s.checking && s.checked && [h('button.link', { onclick: again }, 'Check again'), ' '], mine.length > 0 && [!demo && h('button.link', { onclick: editCapabilities }, 'Capabilities'), ' ', h('button.link', { onclick: prices }, 'Prices'), ' '], h('button.link', { onclick: () => share(s.place, false) }, 'Stop using')))
}

/** A server's models. The ones only on its disk are folded away when there are many, unless a name points to them. */
function shelf(m, s) {
  const named = new Set(state.aliases.flatMap((a) => a.targets.map((t) => t.toLowerCase().split('/').pop())))
  const away = s.models.filter((x) => !x.loaded && !named.has(x.id.toLowerCase().split('/').pop())), n = away.length + s.count - s.models.length, open = unfolded.has(s.place)
  if (n < 4) return s.models.map((x) => model(m, s, x))
  return [...s.models.filter((x) => !away.includes(x)).map((x) => model(m, s, x)),
    h('.fold', { 'data-key': 'shelf ' + s.place }, h('button.plain', { 'aria-expanded': String(open), onclick: () => { open ? unfolded.delete(s.place) : unfolded.add(s.place); page.render() } }, icon('open'), `${n} more on disk in ${s.name}. Each loads when asked for.`)),
    ...(open ? away.map((x) => model(m, s, x)) : [])]
}

const deployment = (m, s) => s.port && !m.account ? `${m.name}, port ${s.port}` : m.name
const tokenLimit = (n, what) => n > 0 && h('span', { title: `${n.toLocaleString()} tokens` }, h('b', n % 1024 ? n.toLocaleString() : room(n)), what)
const editCapabilitiesFor = (m, s, x) => !demo && h('button.link', { type: 'button', onclick: () => capabilities(x.id, s.place, deployment(m, s)), 'aria-label': `Capabilities for ${x.id}` }, 'Capabilities')

function model(m, s, x) {
  const id = s.place + ' ' + x.id, now = state.aliases.filter((a) => a.place === s.place && a.model === x.id).map((a) => a.name), tried = state.aliases.filter((a) => a.trial && same(a.trial.model, x.id)).map((a) => a.name), next = state.aliases.filter((a) => !now.includes(a.name) && a.targets.some((t) => same(t, x.id) || same(t, `${m.name}/${x.id}`))).map((a) => a.name)
  const busy = x.loaded && load(s), waiting = s.load?.waiting || 0, chat = x.kind === 'chat'
  return h('.model', { 'data-key': id, 'data-model': id, 'data-chat': chat }, h('h4', h('button.link', { onclick: () => detail(s.place, x.id) }, x.id), fresh(x) && h('span.new', 'New')),
    h('.right', !x.loaded && s.state !== 'loading' ? h('span.state.off', 'On disk') : status(how({ s, x })), chat && h('button.plain', { 'aria-label': `Use for… ${x.id}`, onclick: (e) => useFor(e.currentTarget, x.id) }, 'Use for…')),
    h('.facts', h('span', engine(s)), sorts[x.kind] && h('span', h('b', sorts[x.kind])), tokenLimit(x.context, ' context'), tokenLimit(x.output, ' max output'),
      busy && h('span', busy[1] <= 12 && h('span.slots', { 'aria-hidden': 'true' }, Array.from({ length: busy[1] }, (_, i) => h('i' + (i < busy[0] ? '.on' : '')))), h('b', `${busy[0]} of ${busy[1]}`), ' in use', waiting > 0 && `, ${waiting} waiting`),
      x.speed.write > 0 && h('span', 'writes ', h('b', rate(x.speed.write))), x.speed.read > 0 && h('span', 'reads ', h('b', rate(x.speed.read))),
      now.length + next.length > 0 && h('span.used', now.length ? `used by ${listed(now)}` : `fallback for ${listed(next)}`), tried.length > 0 && h('span', `on trial for ${listed(tried)}`), editCapabilitiesFor(m, s, x), x.loaded && commands(m, s, x)),
    (x.resting || x.spent) && h('p.why', x.resting || x.spent, ' Requests go elsewhere if they can.', x.spent && [' ', h('button.link', { type: 'button', onclick: () => limitForModel(x.id, m.id) }, 'Change limit')]))
}

/** Everything about one model. */
function detail(place, id) {
  const find = () => { for (const m of state.machines) for (const s of m.servers) if (s.place === place) for (const x of s.models) if (x.id === id) return { m, s, x } }
  sheet(() => {
    const l = find()
    if (!l) return pane({ title: id, body: h('p', 'It isn’t running any more.') })
    const { m, s, x } = l, row = rowOf('model ' + x.id.toLowerCase()), now = load(s)
    const facts = [['Machine', m.name], ['Engine', engine(s)], ['Port', String(s.port)], ...factsFor(x), ['Writes', x.speed.write && rate(x.speed.write)], ['Reads', x.speed.read && rate(x.speed.read)],
      ['In use', now && `${now[0]} of ${now[1]}`], ['Waiting', s.load?.waiting > 0 && String(s.load.waiting)], ['Last answered', x.answered && ago(x.answered)], ['Started', x.since && ago(x.since)], ['For', sorts[x.kind]], ['Used by', x.aliases.length > 0 && listed(x.aliases, 6)]]
    return pane({ title: x.id, sub: `On ${m.name}`, body: [h('.stack.tight', status(how(l)), (x.resting || x.spent) && h('p', (x.resting || x.spent) + ' Requests go elsewhere if they can.')), h('dl.facts2', facts.filter(([, v]) => v).map(([k, v]) => h('div', h('dt', k), h('dd', v)))), !demo && h('.buttons', editCapabilitiesFor(m, s, x), commands(m, s, x)), held(row)],
      foot: [h('button.main', { type: 'button', onclick: () => dialog.close() }, 'Done'), x.kind === 'chat' && h('a.button', { href: tryIt(m, x) }, 'Try it'), row && h('button', { type: 'button', onclick: () => limit(row) }, 'Limits'), h('a.button.end', { href: '#/requests?model=' + encodeURIComponent(x.id) }, 'Its requests')] })
  }, { live: true })
}

export const share = async (place, on) => { try { await api('POST', '/share', { place, on }); await page.load(); toast(on ? 'In use' : 'No longer used', () => api('POST', '/share', { place, on: !on })) } catch (e) { toast(e.message) } }

// auto -------------------------------------------------------------------------------------------------------------------

const work = {
  code: ['Code', 'Brings tools for files or a shell, or talks about code'], reasoning: ['Hard problems', 'Asks for a lot of thinking, or has something to work out'],
  vision: ['Images', 'Has a picture in it'], quick: ['Small jobs', 'Titles, labels, yes or no, a line to translate'], chat: ['Everything else', 'Questions, advice, writing'],
}

const autoTargets = (a) => a?.targets || (a?.target ? [a.target] : [])
const autoMachines = () => {
  const out = new Map()
  const add = (name, id, account) => {
    const key = name.toLowerCase(), was = out.get(key) || { name, account: false, models: new Set() }
    if (id) was.models.add(id)
    was.account ||= account
    out.set(key, was)
  }
  for (const { m, x } of live()) if (x.kind === 'chat') add(m.name, x.id, !!m.account)
  for (const c of state.clouds) if (c.kind === 'chat') add(c.machine, c.id, true)
  return [...out.values()]
}
const autoNote = (target) => {
  const machine = state.machines.find((m) => same(m.name, target))
  if (machine) return h('small', machine.account ? 'Cloud account' : 'Machine: ' + listed([...new Set([...live()].filter((l) => l.m.id === machine.id && l.x.kind === 'chat').map((l) => l.x.id))]))
  const here = answers(target)
  if (here.length) return h('small', 'on ' + listed([...new Set(here.map((l) => l.m.name))]))
  const cloud = inCloud(target)
  if (cloud) return h('small', cloud.machine ? 'cloud on ' + cloud.machine : 'cloud, may cost money')
  return h('small', 'not running')
}

/** The panel for auto: where each kind of work goes, in the order you choose. */
function autos() {
  let said = '', openKind = '', openAdd = ''
  const focus = (key) => requestAnimationFrame(() => dialog.querySelector(`[data-key="${CSS.escape(key)}"] [role="combobox"]`)?.focus())
  const focusPick = (kind) => requestAnimationFrame(() => dialog.querySelector(`[data-key="pick ${CSS.escape(kind)}"] button`)?.focus())
  const commit = async (kind, next, message, was, focusBack) => {
    said = ''
    try {
      await api('PUT', '/auto', { kind, targets: next })
      await page.load(); page.render(); autos()
      if (focusBack) focusPick(kind)
      if (message) toast(message, async () => { await api('PUT', '/auto', { kind, targets: was }); await page.load(); page.render() })
    } catch (x) { said = x.message; redraw(); toast(x.message) }
  }
  const choose = async (kind, target, title) => {
    const was = autoTargets(state.auto.find((a) => a.kind === kind))
    const next = target ? [target, ...was.filter((t) => !same(t, target))] : []
    await commit(kind, next, target ? `${title} now goes to ${target}` : `${title} is picked automatically`, was, true)
  }
  const add = async (kind, target, title) => {
    const was = autoTargets(state.auto.find((a) => a.kind === kind))
    if (was.some((t) => same(t, target))) return
    await commit(kind, [...was, target], `${title} adds ${target} to its order`, was, true)
  }
  const move = async (kind, i, by, title) => {
    const was = autoTargets(state.auto.find((a) => a.kind === kind)), next = [...was]
    next.splice(i + by, 0, ...next.splice(i, 1))
    await commit(kind, next, `${title} order changed`, was, true)
  }
  const remove = async (kind, i, title) => {
    const was = autoTargets(state.auto.find((a) => a.kind === kind))
    await commit(kind, was.filter((_, n) => n !== i), `${title} removes ${was[i]}`, was, true)
  }
  const targetItems = (current, act, { automatic = false, skip = [] } = {}) => {
    const every = [...new Set([...live()].filter((l) => l.x.kind === 'chat' && !l.s.cloud).map((l) => l.x.id))].sort((x, y) => x.localeCompare(y)), exact = [...new Set([...live()].filter((l) => l.x.kind === 'chat' && !l.s.cloud).map((l) => `${l.m.name}/${l.x.id}`))].sort((x, y) => x.localeCompare(y)), away = clouded()
    const mark = (id) => same(current, id) && h('span.state.ready', icon('check'), 'Current'), taken = (t) => skip.some((x) => same(x, t)), out = []
    if (automatic) out.push({ group: 'Automatic', id: 'pick', text: 'Pick for me', note: 'Let auto choose a suitable model', act: () => act(''), end: mark('pick') })
    for (const x of autoMachines().filter((x) => !x.account)) if (!taken(x.name)) out.push({ group: 'Machines', id: 'machine ' + x.name, text: x.name, find: [...x.models].join(' '), note: 'Machine: ' + listed([...x.models]), act: () => act(x.name), end: mark(x.name) })
    for (const id of exact) if (!taken(id)) out.push({ group: 'Exact model on a machine', id: 'exact ' + id, text: id, note: 'Only this model on that machine', act: () => act(id), end: mark(id) })
    for (const id of every) if (!taken(id)) out.push({ group: 'Model on any machine', id: 'model ' + id, text: id, note: listed([...new Set([...live()].filter((l) => l.x.id === id && !l.s.cloud).map((l) => l.m.name))]), act: () => act(id), end: mark(id) })
    for (const x of autoMachines().filter((x) => x.account)) if (!taken(x.name)) out.push({ group: COSTS, id: 'machine ' + x.name, text: x.name, find: [...x.models].join(' '), note: 'Cloud account, may cost money', act: () => act(x.name), end: mark(x.name) })
    for (const id of away) if (!taken(id)) out.push({ group: COSTS, id: 'cloud ' + id, text: id, note: 'Cloud model', act: () => act(id), end: mark(id) })
    return out
  }
  const pick = (a) => {
    const [title, what] = work[a.kind], targets = autoTargets(a), isOpen = openKind === a.kind, isAdd = openAdd === a.kind
    const current = targets[0] || 'pick', openID = 'auto-picker ' + a.kind, addID = 'auto-add ' + a.kind
    let chooserEl = null, addEl = null
    if (isOpen) {
      const c = chooser({ label: `Where ${title} goes`, placeholder: 'Find a model or machine', most: 80, items: () => targetItems(current, (target) => choose(a.kind, target, title), { automatic: true }) })
      c.el.dataset.key = openID
      c.input.addEventListener('keydown', (e) => { if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); openKind = ''; redraw(); focusPick(a.kind) } })
      chooserEl = c.el
    }
    if (isAdd) {
      const c = chooser({ label: `Add a fallback for ${title}`, placeholder: 'Find a model or machine', most: 80, items: () => targetItems(current, (target) => add(a.kind, target, title), { skip: targets }) })
      c.el.dataset.key = addID
      c.input.addEventListener('keydown', (e) => { if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); openAdd = ''; redraw(); focusPick(a.kind) } })
      addEl = c.el
    }
    const toggle = () => {
      openKind = isOpen ? '' : a.kind; openAdd = ''
      redraw()
      if (!isOpen) focus(openID)
      else focusPick(a.kind)
    }
    const toggleAdd = () => {
      openAdd = isAdd ? '' : a.kind; openKind = ''
      redraw()
      if (!isAdd) focus(addID)
      else focusPick(a.kind)
    }
    const now = a.model ? `${a.model}${a.machine ? ' on ' + a.machine : ''}` : targets.length ? `${targets[0]} (not available now)` : 'Pick for me'
    const note = a.model ? (targets.length > 1 ? `Order: ${targets.join(' → ')}` : targets.length ? `Your choice: ${targets[0]}` : 'Picked automatically') : a.kind === 'vision' ? 'No model running now can read images' : targets.length ? `Your choice, ${targets[0]}, can’t take it now` : 'No model is running'
    const button = h('button', { type: 'button', 'aria-expanded': String(isOpen), 'aria-controls': chooserEl?.querySelector('[role="combobox"]')?.getAttribute('aria-controls'), onclick: toggle, title: 'Choose a model' }, h('span', h('span.sr', `Choose a model for ${title}: `), now), icon('open'))
    const ordered = targets.length > 1 && h('ol.targets.auto-order', { 'data-key': 'auto-order ' + a.kind }, targets.map((t, i) => h('li', h('b', i + 1), h('span', t, autoNote(t)),
      h('button.plain.only', { type: 'button', disabled: i === 0, 'aria-label': `Move ${t} up in ${title}`, onclick: () => move(a.kind, i, -1, title) }, icon('up')),
      h('button.plain.only', { type: 'button', disabled: i === targets.length - 1, 'aria-label': `Move ${t} down in ${title}`, onclick: () => move(a.kind, i, 1, title) }, icon('down')),
      h('button.plain.only', { type: 'button', 'aria-label': `Remove ${t} from ${title}`, onclick: () => remove(a.kind, i, title) }, icon('close')))))
    const addButton = targets.length > 0 && h('button.link.add-target', { type: 'button', 'aria-expanded': String(isAdd), onclick: toggleAdd, title: `Add a fallback for ${title}` }, icon('plus'), 'Add a fallback')
    return h('.pick', { 'data-key': 'pick ' + a.kind }, h('div', h('span', h('b', title), h('small.soft', what))), button, h('.to', note), ordered, addButton, chooserEl, addEl)
  }
  sheet(() => pane({ title: 'auto', sub: 'Set a client’s model to auto, and each request goes to a model that suits it. A conversation stays with the model it started on.',
    body: [h('.picks', state.auto.map(pick)), h('p.small.soft', 'The order is tried first for requests it can take: machines, models or machine/model, and clouds only if you choose one. After it, auto still picks a suitable model. Ask for auto:code and the like to say the kind yourself.'), h('p.err', { role: 'alert' }, said)],
    foot: h('button.main', { type: 'button', onclick: shut }, 'Done') }), { live: true })
}

// One name ---------------------------------------------------------------------------------------------------------------

/** The panel for one name: its models in order. first is the model a new one starts with. */
function edit(a, first) {
  const was = a && plain(a), now = a ? { ...was, targets: [...a.targets] } : { name: '', targets: first ? [first] : [], spill: false }
  const err = h('p.err', { role: 'alert' }), wrong = h('p.err', { role: 'alert', id: 'name-err' }), list = h('ul.targets'), also = h('.tight'), label = h('span.label'), spill = h('input', { type: 'checkbox', id: 'spill', checked: now.spill })
  const add = (id) => { if (!now.targets.some((t) => same(t, id))) now.targets.push(id); pick.input.value = ''; draw(); pick.input.focus() }
  const pick = chooser({ label: 'Add a model', placeholder: 'Find a model', items: () => choices(add, null, now.targets).filter((c) => !now.targets.some((t) => same(t, c.text))), other: anyway(add) })
  // The same model under another name on another machine: worth having behind the same name of yours.
  const twins = () => {
    const mine = new Set([...live()].filter((l) => now.targets.some((t) => same(t, l.x.id))).map((l) => l.x.family)), seen = new Set(now.targets.map((t) => t.toLowerCase()))
    return [...live()].filter((l) => !l.s.cloud && l.x.kind === 'chat' && mine.has(l.x.family) && !seen.has(l.x.id.toLowerCase()) && seen.add(l.x.id.toLowerCase()))
  }
  const move = (i, by, t) => { now.targets.splice(i + by, 0, ...now.targets.splice(i, 1)); draw(); list.querySelector(`[aria-label="Move ${CSS.escape(t)} ${by < 0 ? 'up' : 'down'}"]`)?.focus() }
  function draw() {
    list.replaceChildren(...now.targets.map((t, i) => h('li', h('b', i + 1), h('span', t, h('small', runs(t) ? isAuto(t) ? '' : 'on ' + listed([...new Set(answers(t).map((l) => l.m.name))]) : inCloud(t) ? 'cloud, may cost money' : 'not running')),
      h('button.plain.only', { type: 'button', disabled: i === 0, 'aria-label': `Move ${t} up`, onclick: () => move(i, -1, t) }, icon('up')),
      h('button.plain.only', { type: 'button', disabled: i === now.targets.length - 1, 'aria-label': `Move ${t} down`, onclick: () => move(i, 1, t) }, icon('down')),
      h('button.plain.only', { type: 'button', 'aria-label': `Remove ${t}`, onclick: () => { now.targets.splice(i, 1); draw(); pick.input.focus() } }, icon('close')))))
    list.hidden = !now.targets.length
    label.textContent = now.targets.length ? 'Add a fallback' : 'Choose a model'
    also.replaceChildren(...twins().map((l) => h('p.also', h('span', h('b', l.m.name), ' looks to have the same model, as ', h('b', l.x.id), '.'), h('button', { type: 'button', onclick: () => { spill.checked = true; add(l.x.id) } }, 'Use both'))))
    pick.draw()
  }
  draw()
  const name = h('input', { id: 'name', value: now.name, placeholder: 'coding', autocomplete: 'off', spellcheck: 'false', required: true, 'aria-describedby': 'name-err', oninput: () => { said(''); if (/\s/.test(name.value)) { const at = name.selectionStart; name.value = name.value.replace(/\s/g, '-'); name.setSelectionRange(at, at) } } })
  const said = (text) => { wrong.textContent = text; text ? name.setAttribute('aria-invalid', 'true') : name.removeAttribute('aria-invalid'); if (text) name.focus() }
  const done = async (word, undo) => { dialog.close(); await page.load(); page.render(); toast(word, undo) }
  sheet(() => pane({ title: a ? a.name : 'Add a name', sub: a ? 'Requests go to the first model here that can answer.' : 'Your clients ask for this name. You choose the model behind it, and can change it at any time.',
    save: async () => {
      const wish = { name: a ? a.name : name.value.trim(), targets: now.targets, spill: spill.checked }
      if (!a && !wish.name) return said('Give it a name, such as coding.')
      if (!a && state.aliases.some((x) => x.name === wish.name)) return said(`You have a name ${wish.name} already.`)
      try { await api('PUT', '/aliases', wish); await done(a ? 'Saved' : `${wish.name} added`, () => a ? restore(was) : api('DELETE', '/aliases/' + encodeURIComponent(wish.name))) } catch (x) { !a && /^(a name|auto) /.test(x.message) ? said(x.message.replace(/^./, (c) => c.toUpperCase()) + '.') : err.textContent = x.message }
    },
    body: [!a && h('label', 'Name', name, wrong, h('small.soft', 'End it in * to answer for every name that starts that way, such as claude-*.')),
      h('.tight', h('span.label', 'Models, best first'), list, also), h('.tight', label, pick.el), h('label.check', spill, h('span', 'When the first is full, use the next instead of waiting'))],
    foot: [err, h('button.main', { type: 'submit' }, 'Save'), h('button', { type: 'button', onclick: () => dialog.close() }, 'Cancel'),
      a && h('button.plain.danger.end', { type: 'button', onclick: async () => { try { await api('DELETE', '/aliases/' + encodeURIComponent(a.name)); await done(`${a.name} removed`, () => restore(was)) } catch (x) { err.textContent = x.message } } }, 'Remove name')] }))
  ;(a ? pick.input : name).focus()
}
