// Models: each name your tools ask for with the model behind it, and what is running.
import { answers, anyAuto, ago, api, count, dialog, engine, h, icon, isAuto, listed, live, offered, page, pane, plural, rate, sheet, state, status, toast } from './ui.js'
import { held, limit, rowOf } from './limits.js'
import { welcome } from './machines.js'
import { chooser, menu } from './menu.js'
import { problems } from './requests.js'

const runs = (t) => isAuto(t) ? anyAuto() : answers(t).length > 0
const same = (a, b) => a.toLowerCase() === b.toLowerCase()
export const room = (n) => n >= 1048576 ? +(n / 1048576).toFixed(1) + 'M' : Math.round(n / 1024) + 'K'
const mac = /Mac|iPhone|iPad/.test(navigator.platform)
const byName = () => state.aliases.toSorted((a, b) => a.name.localeCompare(b.name))

export function models() {
  if (!state.machines.length) return welcome()
  return h('div.home', h('.head', h('h1', 'Models'), h('.buttons', h('button', { onclick: palette }, icon('find'), 'Switch a model', h('kbd', mac ? '⌘K' : 'Ctrl K')), h('button.main', { onclick: () => edit() }, icon('plus'), 'Add a name'))),
    news(), names(), running(), problems())
}

// Switching --------------------------------------------------------------------------------------------------------------

const plain = (a) => ({ name: a.name, targets: a.targets, spill: a.spill })

/** Puts a model first behind a name. The one it replaces stays, as the next choice. */
async function use(name, id) {
  const was = plain(state.aliases.find((a) => a.name === name))
  if (same(was.targets[0], id)) return toast(`${name} uses ${id} already`)
  const targets = [id, ...was.targets.filter((t) => !same(t, id))].slice(0, Math.max(3, was.targets.length))
  try {
    await api('PUT', '/aliases', { ...was, targets }); await page.load()
    const on = isAuto(id) ? '' : [...new Set(answers(id).map((l) => l.m.name))]
    toast(`${name} now uses ${id}${isAuto(id) ? '' : on.length ? ' on ' + listed(on) : ', which isn’t running yet'}`, () => api('PUT', '/aliases', was))
  } catch (e) { toast(e.message) }
}

const load = (s) => s.load?.slots ? [Math.max(s.load.running, Math.min(s.ours, s.load.slots)), s.load.slots] : null
const how = ({ s, x }) => x.resting ? 'resting' : x.spent ? 'spent' : s.state
const fresh = (x) => x.since && Date.now() - new Date(x.since) < 36e5

/** Every model to choose from: what runs first, the newest on top. a is the name it is for, if there is one yet. */
function choices(act, a, taken = a ? [a.targets[0]] : []) {
  const by = new Map(), was = a?.model && answers(a.model)[0]?.x.context
  for (const l of live()) if (l.x.kind === 'chat' && !l.s.cloud) { const k = l.x.id.toLowerCase(); by.has(k) ? by.get(k).push(l) : by.set(k, [l]) }
  const here = [...by.values()].map((all) => {
    const { x, s } = all[0], speed = Math.max(0, ...all.map((l) => l.x.speed.write || 0)), busy = all.map((l) => load(l.s)).filter(Boolean), mine = taken.some((t) => same(t, x.id)), well = all.find((l) => how(l) === 'ready') || all[0]
    return { group: x.loaded ? 'Running now' : 'Loads when asked for', id: x.id, text: x.id, find: all.map((l) => l.m.name).join(' '), since: x.since || '', act: () => act(x.id),
      note: [listed([...new Set(all.map((l) => l.m.name))]), speed > 0 && ', ' + rate(speed), x.context && [', ', was && x.context < was ? h('span.busy', `${room(x.context)} context, was ${room(was)}`) : `${room(x.context)} context`]],
      end: mine ? h('span.state.off', icon('check'), 'In use') : x.loaded && [fresh(x) && h('span.new', 'New'), busy.length && how(well) !== 'resting' && how(well) !== 'spent' ? h('span.small.soft', `${busy.reduce((n, b) => n + b[1] - b[0], 0)} of ${busy.reduce((n, b) => n + b[1], 0)} free`) : status(how(well))] }
  }).sort((p, q) => p.group === q.group ? q.since.localeCompare(p.since) || p.text.localeCompare(q.text) : p.group === 'Running now' ? -1 : 1)
  const gone = (a?.targets || []).filter((t) => !runs(t) && !state.every.includes(t)).map((t) => ({ group: 'Not running', id: t, text: t, act: () => act(t), end: taken.some((x) => same(x, t)) && h('span.state.off', icon('check'), 'Chosen') }))
  return [...here, ...(anyAuto() ? [{ group: 'Automatic', id: 'auto', text: 'auto', note: 'Picks a model for each request', act: () => act('auto') }] : []), ...gone,
    ...state.every.filter((id) => !by.has(id.toLowerCase()) && !state.aliases.some((x) => x.name === id) && !isAuto(id)).map((id) => ({ group: 'Cloud, may cost money', id: 'cloud ' + id, text: id, quiet: true, act: () => act(id) }))]
}
const anyway = (act) => (typed) => ({ group: 'Not running', id: 'anyway', text: `Use “${typed}” anyway`, note: 'No model by this name is running now', act: () => act(typed) })

const swap = (from, a) => { const act = (id) => use(a.name, id); menu(from, `Switch ${a.name} to`, { placeholder: 'Find a model', items: () => choices(act, a), other: anyway(act) }) }

/** Which name a model is for: the other way round. */
const useFor = (from, id) => menu(from, `Use ${id} for`, { placeholder: 'Find a name', items: () => [...byName().map((a) => ({ id: a.name, text: a.name, note: same(a.targets[0], id) ? '' : `now ${a.targets[0]}`, act: () => use(a.name, id), end: same(a.targets[0], id) && h('span.state.off', icon('check'), 'In use') })),
  { group: 'Something else', id: '+', text: 'A new name', act: () => edit(null, id) }] })

/** Everything by typing: "cod qwen" is coding to Qwen. */
export function palette() {
  if (dialog.open || !state.machines?.length) return
  const go = (hash) => () => { location.hash = hash }
  const row = (a) => document.querySelector(`[data-key="${CSS.escape('name ' + a.name)}"] .swap`)
  menu(null, 'Switch a model, or go to a page', { placeholder: 'Type a name and a model, such as coding qwen', items: (typed) => [
    ...byName().map((a) => ({ group: 'Switch', id: 'name ' + a.name, text: a.name, note: `now ${a.model || a.targets[0]}`, act: () => swap(row(a), a) })),
    ...(typed ? byName().flatMap((a) => choices((id) => use(a.name, id), a).filter((c) => !c.quiet && !same(c.id, a.targets[0])).map((c) => ({ ...c, group: 'Switch', id: a.name + ' to ' + c.id, text: `${a.name} to ${c.text}`, end: null }))) : []),
    ...[['Requests', '#/requests'], ['Failed requests', '#/requests?failed=1'], ['Usage', '#/usage'], ['Limits', '#/limits'], ['Tools', '#/tools'], ['Machines', '#/machines']].map(([text, to]) => ({ group: 'Go to', id: to, text, act: go(to) }))] })
}

// What needs a look ------------------------------------------------------------------------------------------------------

const dismissed = new Set(JSON.parse(localStorage.getItem('dismissed') || '[]'))
function news() {
  const out = byName().filter((a) => a.state === 'down' || a.state === 'spent'), rows = []
  if (out.length > 2) rows.push(h('.notice.bad', { 'data-key': 'down' }, status('down', `${out.length} names are down`), h('p', listed(out.map((a) => a.name), 6) + '. ' + [...new Set(out.map((a) => a.why))].slice(0, 2).join(' '))))
  else for (const a of out) rows.push(h('.notice.bad', { 'data-key': 'down ' + a.name }, status(a.state === 'spent' ? 'spent' : 'down', `${a.name} is ${a.state === 'spent' ? 'stopped until midnight' : 'down'}`), h('p', a.why), h('button', { onclick: (e) => swap(e.currentTarget, a) }, 'Switch model')))
  for (const { m, s, x } of live()) {
    const id = `${s.place} ${x.id} ${x.since}`
    if (!fresh(x) || x.kind !== 'chat' || s.cloud || dismissed.has(id) || state.aliases.some((a) => a.targets.some((t) => same(t, x.id)))) continue
    rows.push(h('.notice', { 'data-key': 'new ' + id }, h('span.new', 'New'), h('p', h('b', x.id), ` started on ${m.name} ${ago(x.since)}.`), h('button', { onclick: (e) => useFor(e.currentTarget, x.id) }, 'Use it for…'),
      h('button.plain.only', { 'aria-label': `Dismiss ${x.id}`, onclick: () => { dismissed.add(id); localStorage.setItem('dismissed', JSON.stringify([...dismissed].slice(-50))); page.render() } }, icon('close'))))
  }
  return rows.length > 0 && h('.news', rows)
}

// The two tables ---------------------------------------------------------------------------------------------------------

const cols = () => h('colgroup', ['name', 'which', 'on', 'how', 'speed', 'load', 'who', 'act'].map((c) => h('col.' + c)))
const cell = (of, cls, ...kids) => h('td' + cls, { 'data-of': of }, ...kids)
const speed = (x) => cell('Writes', '.n', x?.speed.write ? rate(x.speed.write) : h('span.dim', '–'))
const slots = (s) => {
  const now = s && load(s), waiting = s?.load?.waiting || 0
  return cell('In use', '', now ? h('span.load', now[1] <= 8 && h('span.slots', { 'aria-hidden': 'true' }, Array.from({ length: now[1] }, (_, i) => h('i' + (i < now[0] ? '.on' : '')))), `${now[0]} of ${now[1]}`, waiting > 0 && h('small', `${waiting} waiting`)) : h('span.dim', '–'))
}

function names() {
  return h('section.panel', { 'aria-label': 'Names' }, h('table.home-list', cols(),
    h('thead', h('tr', [['Name', ''], ['Model', ''], ['Machine', '.on'], ['Status', ''], ['Writes', '.n'], ['In use', ''], ['Tools, last 24 h', '.who']].map(([t, c]) => h('th' + c, { scope: 'col' }, t)), h('td'))),
    h('tbody', byName().map(name), auto())))
}

function name(a) {
  const at = answers(a.model || '').find((l) => l.s.place === a.place), more = new Set(answers(a.model || '').map((l) => l.m.id)).size - 1, target = a.targets[Math.max(0, a.choice)]
  const shown = isAuto(target) ? target : a.model || target, rest = a.targets.filter((_, i) => i !== Math.max(0, a.choice) && (a.choice < 0 || i > a.choice))
  const sub = a.state === 'ready' ? (rest.length ? 'then ' + rest[0] + (rest.length > 1 ? ` +${rest.length - 1}` : '') : 'No fallback') : a.state === 'full' ? (a.next ? `New requests go to ${a.next}` : 'New requests wait their turn') : a.why
  return h('tr', { 'data-key': 'name ' + a.name },
    h('th', { scope: 'row' }, a.name),
    cell('Model', '.which', h('button.swap' + (a.choice < 0 ? '.gone' : ''), { 'aria-label': `Switch ${a.name}, now ${shown}`, onclick: (e) => swap(e.currentTarget, a) }, h('span', shown), icon('open')), h('small' + (a.state === 'fallback' ? '.busy' : a.choice < 0 ? '.failing' : ''), { title: a.state === 'ready' && rest.length > 1 ? 'then ' + listed(rest, 9) : sub }, sub)),
    cell('Machine', '.on', a.machine ? [a.machine, more > 0 && h('small', ` and ${more} more`)] : h('span.dim', '–')),
    cell('Status', '.how', status(a.state)), speed(at?.x), slots(at?.s), who(a, a.name),
    cell('', '.act', h('button.plain', { 'aria-label': 'Edit ' + a.name, onclick: () => edit(a) }, 'Edit')))
}
const who = (u, name) => cell('Tools', '.who', u?.tools?.length ? h('span', { title: u.tools.join(', ') }, u.tools[0], u.tools.length > 1 && h('span.soft', ` +${u.tools.length - 1}`)) : h('span.dim', 'Not used'), u?.failed > 0 && h('a.small.failing', { href: '#/requests?failed=1' + (name ? '&name=' + encodeURIComponent(name) : '') }, `${count(u.failed)} failed`))

/** Where auto sends the most common kind of work. */
const goes = () => { const c = state.auto.find((a) => a.kind === 'code' && a.model); return c ? `Code goes to ${c.model}` : 'No model is running' }
const auto = () => h('tr.auto', { 'data-key': 'auto' }, h('th', { scope: 'row' }, 'auto'),
  cell('Model', '.which', h('button.swap', { onclick: autos, title: 'Choose what auto uses' }, h('span', 'Picks one for each request'), icon('open')), h('small', { title: goes() }, goes())),
  cell('Machine', '.on', h('span.dim', '–')), cell('Status', '.how', status(anyAuto() ? 'ready' : 'down')), speed(), slots(), who(state.autoUse), cell('', '.act'))

export const kind = (m) => [m.os === 'darwin' ? 'Mac' : m.os === 'linux' ? 'Linux' : m.os, m.memoryGB && m.memoryGB + ' GB'].filter(Boolean).join(', ')
/** What a model is for, when it isn't chat. */
const sorts = { embedding: 'Embeddings', rerank: 'Ranks results', image: 'Makes images', speech: 'Speaks', transcription: 'Writes down speech', other: 'Not for chat' }
const unfolded = new Set()

function running() {
  const idle = state.machines.reduce((n, m) => n + (m.online ? m.servers.filter((s) => !s.front && !offered(m, s) && s.state !== 'loading').length : 0), 0)
  return h('section', { 'aria-label': 'Running' }, h('.over2', h('h2', 'Running'), idle > 0 && h('a.small', { href: '#/machines' }, `${plural(idle, 'more server')} found, not in use`)),
    h('.panel', h('table.home-list.runs', cols(), h('thead', h('tr', h('th', { scope: 'col', colspan: 2 }, 'Model'), h('th.on', { scope: 'col' }, 'Context'), h('th', { scope: 'col' }, 'Status'), h('th.n', { scope: 'col' }, 'Writes'), h('th', { scope: 'col' }, 'In use'), h('th.who', { scope: 'col' }, 'Used by'), h('td'))),
      state.machines.map((m) => {
        const servers = m.servers.filter((s) => offered(m, s) || (m.online && s.shared && s.state === 'loading')), row = rowOf('machine ' + m.id)
        return h('tbody', { 'data-key': m.id }, h('tr.group', h('th', { colspan: 8, scope: 'rowgroup' }, h('div', m.name, h('small', kind(m)), !m.online && [status('away'), h('small', m.seen ? 'Last seen ' + ago(m.seen) : 'Not seen since the gateway started')], m.online && !servers.length && h('small', 'No model is running'), held(row) && h('button.link.small', { onclick: () => limit(row), title: 'Limits for ' + m.name }, held(row))))),
          m.online && servers.flatMap((s) => s.cloud ? [cloud(s)] : shelf(m, s)))
      }))))
}

const cloud = (s) => h('tr', { 'data-key': 'cloud ' + s.place }, h('th', { scope: 'row', colspan: 2 }, `${s.count} cloud models`, h('small', 'May cost money. Used only when a tool or a name asks for one.')), cell('Context', '.on', h('span.dim', '–')), cell('Status', '.how', status(s.state)), speed(), slots(), cell('Used by', '.who', h('span.dim', '–')),
  cell('', '.act', h('button.plain', { onclick: () => share(s.place, false) }, 'Stop using')))

/** A server's models. The ones only on its disk are folded away when there are many, unless a name points to them. */
function shelf(m, s) {
  const named = new Set(state.aliases.flatMap((a) => a.targets.map((t) => t.toLowerCase().split('/').pop())))
  const away = s.models.filter((x) => !x.loaded && !named.has(x.id.toLowerCase().split('/').pop())), n = away.length + s.count - s.models.length, open = unfolded.has(s.place)
  if (n < 4) return s.models.map((x) => model(m, s, x))
  return [...s.models.filter((x) => !away.includes(x)).map((x) => model(m, s, x)),
    h('tr.fold', { 'data-key': 'shelf ' + s.place }, h('td', { colspan: 8 }, h('button.plain', { 'aria-expanded': String(open), onclick: () => { open ? unfolded.delete(s.place) : unfolded.add(s.place); page.render() } }, icon('open'), `${n} more on disk in ${s.name}. Each loads when asked for.`))),
    ...(open ? away.map((x) => model(m, s, x)) : [])]
}

function model(m, s, x) {
  const now = state.aliases.filter((a) => a.place === s.place && a.model === x.id).map((a) => a.name), next = state.aliases.filter((a) => !now.includes(a.name) && a.targets.some((t) => same(t, x.id) || same(t, `${m.name}/${x.id}`))).map((a) => a.name)
  return h('tr', { 'data-key': s.place + ' ' + x.id }, h('th', { scope: 'row', colspan: 2 }, h('button.link', { onclick: () => detail(s.place, x.id) }, x.id), fresh(x) && h('span.new', 'New'), (x.resting || x.spent) && h('small.busy', x.resting || x.spent)),
    cell('Context', '.on', x.context ? room(x.context) : h('span.dim', '–')), cell('Status', '.how', !x.loaded && s.state !== 'loading' ? h('span.state.off', 'On disk') : status(how({ s, x }))), speed(x), slots(x.loaded && s),
    cell('Used by', '.who', now.length ? listed(now) : next.length ? h('span.soft', 'Fallback for ' + listed(next, 2)) : h('span.dim', sorts[x.kind] || 'No name')),
    cell('', '.act', x.kind === 'chat' && h('button.plain', { 'aria-label': `Use for… ${x.id}`, onclick: (e) => useFor(e.currentTarget, x.id) }, 'Use for…')))
}

/** Everything about one model. */
function detail(place, id) {
  const find = () => { for (const m of state.machines) for (const s of m.servers) if (s.place === place) for (const x of s.models) if (x.id === id) return { m, s, x } }
  sheet(() => {
    const l = find()
    if (!l) return pane({ title: id, body: h('p', 'It isn’t running any more.') })
    const { m, s, x } = l, row = rowOf('model ' + x.id.toLowerCase()), now = load(s)
    const facts = [['Machine', m.name], ['Engine', engine(s)], ['Port', String(s.port)], ['Context', x.context && room(x.context) + ' tokens'], ['Writes', x.speed.write && rate(x.speed.write)], ['Reads', x.speed.read && rate(x.speed.read)],
      ['In use', now && `${now[0]} of ${now[1]}`], ['Waiting', s.load?.waiting > 0 && String(s.load.waiting)], ['Last answered', x.answered && ago(x.answered)], ['Started', x.since && ago(x.since)], ['For', sorts[x.kind]], ['Used by', x.aliases.length > 0 && listed(x.aliases, 6)]]
    return pane({ title: x.id, sub: `On ${m.name}`, body: [h('.stack.tight', status(how(l)), (x.resting || x.spent) && h('p', (x.resting || x.spent) + ' Requests go elsewhere if they can.')), h('dl.facts2', facts.filter(([, v]) => v).map(([k, v]) => h('div', h('dt', k), h('dd', v)))), held(row)],
      foot: [h('button.main', { type: 'button', onclick: () => dialog.close() }, 'Done'), row && h('button', { type: 'button', onclick: () => limit(row) }, 'Limits'), h('a.button.end', { href: '#/requests?model=' + encodeURIComponent(x.id) }, 'Its requests')] })
  }, { live: true })
}

export const share = async (place, on) => { try { await api('POST', '/share', { place, on }); await page.load(); toast(on ? 'In use' : 'No longer used', () => api('POST', '/share', { place, on: !on })) } catch (e) { toast(e.message) } }

// auto -------------------------------------------------------------------------------------------------------------------

const work = {
  code: ['Code', 'Brings tools for files or a shell, or talks about code'], reasoning: ['Hard problems', 'Asks for a lot of thinking, or has something to work out'],
  vision: ['Images', 'Has a picture in it'], quick: ['Small jobs', 'Titles, labels, yes or no, a line to translate'], chat: ['Everything else', 'Questions, advice, writing'],
}

/** The panel for auto: where each kind of work goes, and a choice for each. */
function autos() {
  let said = ''
  const choose = async (kind, target) => { said = ''; try { await api('PUT', '/auto', { kind, target }); await page.load() } catch (x) { said = x.message } page.render() }
  const pick = (a) => {
    const [title, what] = work[a.kind], every = [...live()].filter((l) => l.x.kind === 'chat' && !l.s.cloud).map((l) => l.x.id), options = [...new Set([...every, ...(a.target ? [a.target] : [])])]
    const other = a.target && a.model && ![a.model, `${a.machine}/${a.model}`].some((n) => n.toLowerCase() === a.target.toLowerCase())
    return h('label.pick', h('span', h('b', title), h('small.soft', what)),
      h('select', { onchange: (e) => choose(a.kind, e.target.value) }, h('option', { value: '', selected: !a.target }, 'Pick for me'), options.map((id) => h('option', { value: id, selected: id === a.target }, id))),
      a.model ? h('span.to', other && h('span.busy', 'Your choice can’t take it now. '), 'Goes to ', h('b', a.model), ' on ' + a.machine) : h('span.to', a.kind === 'vision' ? 'No model running now can read images' : 'No model is running'))
  }
  sheet(() => pane({ title: 'auto', sub: 'Set a tool’s model to auto, and each request goes to a model that suits it. A conversation stays with the model it started on.',
    body: [h('.picks', state.auto.map(pick)), h('p.small.soft', 'A request only goes to a model it fits, and to a cloud only if you choose one. Ask for auto:code and the like to say the kind yourself.'), h('p.err', { role: 'alert' }, said)],
    foot: h('button.main', { type: 'button', onclick: () => dialog.close() }, 'Done') }), { live: true })
}

// One name ---------------------------------------------------------------------------------------------------------------

/** The panel for one name: its models in order. first is the model a new one starts with. */
function edit(a, first) {
  const was = a && plain(a), now = a ? { ...was, targets: [...a.targets] } : { name: '', targets: first ? [first] : [], spill: false }
  const err = h('p.err', { role: 'alert' }), list = h('ul.targets'), also = h('.tight'), label = h('span.label'), spill = h('input', { type: 'checkbox', id: 'spill', checked: now.spill })
  const add = (id) => { if (!now.targets.some((t) => same(t, id))) now.targets.push(id); pick.input.value = ''; draw(); pick.input.focus() }
  const pick = chooser({ label: 'Add a model', placeholder: 'Find a model', items: () => choices(add, null, now.targets).filter((c) => !now.targets.some((t) => same(t, c.text))), other: anyway(add) })
  // The same model under another name on another machine: worth having behind the same name of yours.
  const twins = () => {
    const mine = new Set([...live()].filter((l) => now.targets.some((t) => same(t, l.x.id))).map((l) => l.x.family)), seen = new Set(now.targets.map((t) => t.toLowerCase()))
    return [...live()].filter((l) => !l.s.cloud && l.x.kind === 'chat' && mine.has(l.x.family) && !seen.has(l.x.id.toLowerCase()) && seen.add(l.x.id.toLowerCase()))
  }
  const move = (i, by, t) => { now.targets.splice(i + by, 0, ...now.targets.splice(i, 1)); draw(); list.querySelector(`[aria-label="Move ${CSS.escape(t)} ${by < 0 ? 'up' : 'down'}"]`)?.focus() }
  function draw() {
    list.replaceChildren(...now.targets.map((t, i) => h('li', h('b', i + 1), h('span', t, h('small', runs(t) ? isAuto(t) ? '' : 'on ' + listed([...new Set(answers(t).map((l) => l.m.name))]) : state.every.includes(t) ? 'cloud, may cost money' : 'not running')),
      h('button.plain.only', { type: 'button', disabled: i === 0, 'aria-label': `Move ${t} up`, onclick: () => move(i, -1, t) }, icon('up')),
      h('button.plain.only', { type: 'button', disabled: i === now.targets.length - 1, 'aria-label': `Move ${t} down`, onclick: () => move(i, 1, t) }, icon('down')),
      h('button.plain.only', { type: 'button', 'aria-label': `Remove ${t}`, onclick: () => { now.targets.splice(i, 1); draw(); pick.input.focus() } }, icon('close')))))
    list.hidden = !now.targets.length
    label.textContent = now.targets.length ? 'Add a fallback' : 'Choose a model'
    also.replaceChildren(...twins().map((l) => h('p.also', h('span', h('b', l.m.name), ' looks to have the same model, as ', h('b', l.x.id), '.'), h('button', { type: 'button', onclick: () => { spill.checked = true; add(l.x.id) } }, 'Use both'))))
    pick.draw()
  }
  draw()
  const name = h('input', { id: 'name', value: now.name, placeholder: 'coding', autocomplete: 'off', spellcheck: 'false', required: true })
  const done = async (word, undo) => { dialog.close(); await page.load(); page.render(); toast(word, undo) }
  sheet(() => pane({ title: a ? a.name : 'Add a name', sub: a ? 'Requests go to the first model here that can answer.' : 'Your tools ask for this name. You choose the model behind it, and can change it at any time.',
    save: async () => {
      const wish = { name: a ? a.name : name.value.trim(), targets: now.targets, spill: spill.checked }
      if (!a && state.aliases.some((x) => x.name === wish.name)) { err.textContent = `You have a name ${wish.name} already.`; return name.focus() }
      try { await api('PUT', '/aliases', wish); await done(a ? 'Saved' : `${wish.name} added`, () => a ? api('PUT', '/aliases', was) : api('DELETE', '/aliases/' + encodeURIComponent(wish.name))) } catch (x) { err.textContent = x.message }
    },
    body: [!a && h('label', 'Name', name, h('small.soft', 'End it in * to answer for every name that starts that way, such as claude-*.')),
      h('.tight', h('span.label', 'Models, best first'), list, also), h('.tight', label, pick.el), h('label.check', spill, h('span', 'When the first is full, use the next instead of waiting'))],
    foot: [err, h('button.main', { type: 'submit' }, 'Save'), h('button', { type: 'button', onclick: () => dialog.close() }, 'Cancel'),
      a && h('button.plain.danger.end', { type: 'button', onclick: async () => { try { await api('DELETE', '/aliases/' + encodeURIComponent(a.name)); await done(`${a.name} removed`, () => api('PUT', '/aliases', was)) } catch (x) { err.textContent = x.message } } }, 'Remove name')] }))
  ;(a ? list.querySelector('button:not(:disabled)') || pick.input : name).focus()
}
