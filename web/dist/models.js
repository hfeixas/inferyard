// Models: the names tools ask for, the models running now, and a line from each to each.
import { answers, anyAuto, ago, api, capital, count, date, dialog, engine, h, icon, isAuto, live, offered, page, pane, plural, rate, sheet, state, status, toast } from './ui.js'
import { held, limitButton, rowOf } from './limits.js'
import { welcome } from './machines.js'

const line = (i) => i < 8 ? `var(--l${i + 1})` : 'var(--soft)'
const runs = (t) => isAuto(t) ? anyAuto() : answers(t).length > 0
const room = (n) => n >= 1048576 ? +(n / 1048576).toFixed(1) + 'M' : Math.round(n / 1024) + 'K'

/** Which of a name's targets answers now: the first that isn't resting or used up, or else the first there is. */
const goes = (a) => { const up = a.targets.findIndex((t) => isAuto(t) ? anyAuto() : answers(t).some(({ x }) => !x.resting && !x.spent)); return up < 0 ? a.targets.findIndex(runs) : up }

export function models() {
  if (!state.machines.length) return welcome()
  const all = [...live()]
  const slots = [...new Set(all.filter((a) => !a.x.resting).map((a) => a.s))].reduce((n, s) => n + (s.load?.slots || 0), 0)
  const here = all.filter((a) => !a.s.cloud && !a.x.resting), loaded = here.filter((a) => a.x.loaded), ready = loaded.length ? loaded : here, asleep = here.length - ready.length
  const clouds = state.machines.flatMap((m) => m.servers.filter((s) => s.cloud && offered(m, s)))
  const names = h('.names', h('p.lead', 'Names your tools ask for'), all.length > 0 && h('button.name.auto', { onclick: autos }, 'auto', h('span', 'Picks a model for each request')))
  state.aliases.forEach((a, i) => {
    const at = goes(a)
    names.append(h('button.name' + (at < 0 ? '.idle' : ''), { 'data-key': 'name ' + a.name, 'data-alias': i, style: { '--line': line(i) }, onclick: () => edit(a) }, a.name,
      h('span', at < 0 ? 'Nothing it points to is running' : at === 0 ? a.targets[0] : `${a.targets[at]} (choice ${at + 1})`)))
  })
  names.append(h('button.add', { onclick: () => edit() }, icon('plus'), state.aliases.length ? 'Add a name' : 'Add your first name'))
  const yard = h('.yard', h('p.lead', { style: { margin: '0 0 -6px' } }, 'Models running now'))
  for (const m of state.machines) {
    const rows = m.servers.filter((s) => offered(m, s) || (m.online && s.shared && s.state === 'loading')), row = rowOf('machine ' + m.id)
    if (m.online && !rows.length) continue
    yard.append(h('section.panel.machine' + (m.online ? '' : '.away'), { 'data-key': m.id, 'aria-label': m.name },
      h('header', h('h2', m.name), h('span.small.soft', m.online ? kind(m) : m.seen ? 'Last seen ' + ago(m.seen) : 'Not seen since the gateway started'), !m.online && status('away'), h('span.small.soft', held(row)), limitButton(row)),
      m.online && rows.flatMap((s) => s.cloud ? [cloud(s)] : shelf(s))))
  }
  if (yard.children.length === 1) yard.append(h('.panel.row', h('p.soft', 'Nothing yet.')))
  return h('div',
    h('.head', h('div', h('h1', here.length || clouds.length ? `${plural(new Set(ready.map((a) => a.x.id)).size, 'model')} ready on ${plural(new Set(ready.map((a) => a.m.id)).size, 'machine')}` : 'No model is ready right now'),
      h('p', all.length ? `Your tools ask for a name, and it goes to whichever model you point it at.${slots ? ` ${slots === 1 ? 'One request' : slots + ' requests'} can run at once.` : ''}${asleep ? ` ${asleep} more load${asleep === 1 ? 's' : ''} when asked for.` : ''}${clouds.length ? ` Another ${clouds.reduce((n, s) => n + s.count, 0)} can be reached through a cloud.` : ''}` : 'As soon as a model server answers on one of your machines, it appears here.'))),
    h('.map', names, yard), others())
}
export const kind = (m) => [m.os === 'darwin' ? 'Mac' : m.os === 'linux' ? 'Linux' : m.os, m.memoryGB && m.memoryGB + ' GB'].filter(Boolean).join(', ')

/** A way to a cloud: one row, with only the models that names point to. */
function cloud(s) {
  const named = [...new Set(state.aliases.flatMap((a) => a.targets))].filter((t) => state.every.includes(t) && !answers(t).some((a) => !a.s.cloud))
  return h('.model', { 'data-key': 'cloud ' + s.place }, h('h3', `${s.count} models through a cloud`), h('.right', h('button.plain', { onclick: () => share(s.place, false) }, 'Stop offering')),
    h('.facts', h('span', `${engine(s)}, port ${s.port}`), h('span', 'Requests may cost money'), named.length ? h('span', 'In use by your names: ', h('b', named.join(', '))) : h('span', 'Ask for one by its own name, or point a name at it')))
}

/** What a model is for, when it isn't chat. */
const sorts = { embedding: 'Embeddings', rerank: 'Ranks results', image: 'Makes images', speech: 'Speaks', transcription: 'Writes down speech', other: 'Not for chat' }

/** A server's models. The ones only on its disk are folded away when there are many, unless a name points to them. */
function shelf(s) {
  const named = new Set(state.aliases.flatMap((a) => a.targets.map((t) => t.toLowerCase().split('/').pop())))
  const away = s.models.filter((x) => !x.loaded && !named.has(x.id.toLowerCase().split('/').pop())), n = away.length + s.count - s.models.length
  if (n < 4) return s.models.map((x) => model(s, x))
  return [...s.models.filter((x) => !away.includes(x)).map((x) => model(s, x)),
    h('details.more', { 'data-key': 'shelf ' + s.place }, h('summary', h('b', plural(n, 'more model')), ` on disk in ${s.name}. Each loads when asked for.`), away.map((x) => model(s, x)))]
}

function model(s, x) {
  const busy = Math.max(s.load ? s.load.running : 0, Math.min(s.ours, s.load?.slots || s.ours)), waiting = s.load ? s.load.waiting : 0, row = rowOf('model ' + x.id.toLowerCase())
  const what = [h('span', `${engine(s)}, port ${s.port}`), sorts[x.kind] && h('span', h('b', sorts[x.kind])), x.context && h('span', h('b', room(x.context)), ' context')]
  const now = [s.load?.slots && h('span', s.load.slots <= 12 && h('span.slots', { 'aria-hidden': 'true' }, Array.from({ length: s.load.slots }, (_, i) => h('i' + (i < busy ? '.on' : '')))), h('b', `${busy} of ${s.load.slots}`), ' in use', waiting ? `, ${waiting} waiting` : ''),
    x.speed.write && h('span', 'writes ', h('b', rate(x.speed.write))), x.speed.read && h('span', 'reads ', h('b', rate(x.speed.read))),
    x.answered && (x.resting || Date.now() - new Date(x.answered) > 12e4) && h('span', { title: new Date(x.answered).toLocaleString() }, 'last answered ', h('b', ago(x.answered))), held(row)].filter(Boolean)
  return h('.model', { 'data-key': s.place + ' ' + x.id, 'data-model': s.place + ' ' + x.id }, h('h3', x.id),
    h('.right', !x.loaded && s.state !== 'loading' ? h('span.state.off', 'Loads when asked') : status(x.resting ? 'resting' : x.spent ? 'spent' : s.state), limitButton(row)),
    h('.facts', what), now.length > 0 && h('.facts', now),
    x.resting ? h('p.why', `${x.resting} Requests go elsewhere if they can, until it answers again.`) : x.spent ? h('p.why', `${x.spent} Requests go elsewhere if they can, until midnight.`) : null)
}

/** Draws each name's line to the models it points to: solid to the one that answers now, dotted to the rest. */
export function tracks(map) {
  const box = map.getBoundingClientRect()
  if (!box.width || getComputedStyle(map).display !== 'grid') { map.querySelector('svg.apart')?.remove(); return }
  const NS = 'http://www.w3.org/2000/svg', svg = document.createElementNS(NS, 'svg')
  svg.setAttribute('class', 'apart'); svg.setAttribute('aria-hidden', 'true')
  const put = (tag, attrs, cls) => { const e = document.createElementNS(NS, tag); for (const k in attrs) e.setAttribute(k, attrs[k]); if (cls) e.setAttribute('class', cls); svg.append(e) }
  const middle = (e) => { const r = e.getBoundingClientRect(); return r.top - box.top + r.height / 2 }
  const arrive = new Map(), plan = []
  ;[...map.querySelectorAll('.name[data-alias]')].forEach((el, i) => {
    const at = goes(state.aliases[i])
    for (const [n, t] of state.aliases[i].targets.entries()) {
      const first = n === at
      for (const a of answers(t)) {
        const to = [...map.querySelectorAll('[data-model]')].find((e) => e.dataset.model === a.id && e.offsetHeight)
        if (!to || plan.some((p) => p.i === i && p.to === to)) continue
        plan.push({ i, el, to, first, moving: first && a.s.ours > 0, y2: middle(to.querySelector('h3')) })
        arrive.set(to, (arrive.get(to) || 0) + 1)
      }
    }
  })
  // Each line that turns has a lane of its own, ordered so that lines going the same way don't cross.
  const goesDown = (p) => p.y2 > middle(p.el)
  const turns = [...plan.filter(goesDown).sort((a, b) => b.i - a.i || a.first - b.first), ...plan.filter((p) => !goesDown(p)).sort((a, b) => a.i - b.i || b.first - a.first)]
  const used = new Map()
  for (const p of plan.sort((a, b) => a.first - b.first)) {
    const a = p.el.getBoundingClientRect(), b = p.to.getBoundingClientRect(), k = used.get(p.to) || 0
    used.set(p.to, k + 1)
    const x1 = a.right - box.left, x2 = b.left - box.left - 1, y1 = middle(p.el) + (p.first ? 0 : 12), y2 = p.y2 + (k - (arrive.get(p.to) - 1) / 2) * 10
    const gap = Math.min(18, (x2 - x1 - 56) / Math.max(1, turns.length - 1)), x = x1 + 28 + turns.indexOf(p) * gap
    const r = Math.min(12, Math.abs(y2 - y1) / 2), s = y2 > y1 ? 1 : -1
    const d = Math.abs(y2 - y1) < 1.5 ? `M${x1} ${y1}H${x2}` : `M${x1} ${y1}H${x - r}Q${x} ${y1} ${x} ${y1 + s * r}V${y2 - s * r}Q${x} ${y2} ${x + r} ${y2}H${x2}`
    put('path', { d, stroke: line(p.i), 'stroke-width': p.first ? 4 : 2, 'stroke-dasharray': p.first ? 'none' : '0.1 6' })
    if (p.moving) put('path', { d, 'stroke-width': 2.2 }, 'moving')
    for (const [cx, cy] of [[x1, y1], [x2, y2]]) put('circle', { cx, cy, r: p.first ? 5 : 3.5, fill: 'var(--panel)', stroke: line(p.i), 'stroke-width': p.first ? 3 : 2 })
  }
  const was = map.querySelector('svg.apart') // left alone when nothing moved, so its dots don't start over
  if (was?.innerHTML !== svg.innerHTML) { was?.remove(); map.prepend(svg) }
}

function others() {
  const rows = []
  for (const m of state.machines) for (const s of m.servers) {
    if (!m.online || offered(m, s) || (s.shared && s.state === 'loading')) continue
    const what = s.models.length === 1 ? s.models[0].id : s.count > 1 ? plural(s.count, 'model') : s.engine === 'openai-compatible' ? 'A model server' : engine(s)
    const why = s.why || (s.front ? `Only passes requests on to port ${s.front}, which is offered already.` : '') || (s.cloud ? 'Looks like a way to a cloud, where requests may cost money.' : 'You chose not to offer it.')
    rows.push(h('.row', { 'data-key': 'other ' + s.place }, h('div', h('h3', what), h('p.small.soft', `${m.name}, port ${s.port}, ${engine(s)}`)), h('p.small.soft', why),
      s.front || s.state === 'needs-key' || s.state === 'failing' ? status(s.front ? 'off' : s.state) : h('button', { onclick: () => share(s.place, true) }, 'Offer it')))
  }
  return rows.length ? h('section.panel.others', { style: { 'margin-top': '36px' }, 'aria-label': 'Found, but not offered' }, h('.title', h('h2', 'Found, but not offered')), rows) : null
}

const share = async (place, on) => { try { await api('POST', '/share', { place, on }); await page.load() } catch (e) { toast(e.message) } }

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

/** A name's models, best first, to add to, reorder and take from. chosen is changed in place. */
function picker(chosen, known, drawn) {
  const list = h('ul.targets'), options = h('datalist', { id: 'known' }), input = h('input', { id: 'pick', list: 'known', 'aria-label': 'Add a model', autocomplete: 'off', spellcheck: 'false' })
  const left = () => known().filter((id) => !chosen.includes(id))
  const add = (id = input.value.trim()) => { if (id && !chosen.includes(id)) { chosen.push(id); input.value = ''; draw() } }
  const move = (i, by, t) => { chosen.splice(i + by, 0, ...chosen.splice(i, 1)); draw(); list.querySelector(`[aria-label="Move ${CSS.escape(t)} ${by < 0 ? 'up' : 'down'}"]`)?.focus() }
  const draw = () => {
    list.replaceChildren(...chosen.map((t, i) => h('li', h('b', i + 1), h('span', t, !runs(t) && h('small.soft', ' (not running)')),
      h('button.plain.only', { type: 'button', disabled: i === 0, 'aria-label': `Move ${t} up`, onclick: () => move(i, -1, t) }, icon('up')),
      h('button.plain.only', { type: 'button', disabled: i === chosen.length - 1, 'aria-label': `Move ${t} down`, onclick: () => move(i, 1, t) }, icon('down')),
      h('button.plain.only', { type: 'button', 'aria-label': `Remove ${t}`, onclick: () => { chosen.splice(i, 1); draw(); input.focus() } }, icon('close')))))
    list.hidden = !chosen.length
    input.placeholder = chosen.length ? 'Add another to fall back on' : 'Choose or type a model'
    options.replaceChildren(...left().map((id) => h('option', { value: id })))
    drawn()
  }
  input.addEventListener('input', () => { if (left().includes(input.value)) add() })
  input.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); add() } })
  input.addEventListener('change', () => add())
  draw()
  return { parts: [list, input, options], add }
}

/** The panel for one name: its models in order. */
function edit(a) {
  const now = a ? { ...a, targets: [...a.targets] } : { name: '', targets: [], spill: false }
  const err = h('p.err', { role: 'alert' })
  const local = state.machines.flatMap((m) => m.servers.filter((s) => !s.front && !s.cloud).flatMap((s) => s.models.filter((x) => x.kind === 'chat').map((x) => x.id)))
  const known = () => [...new Set([...local, 'auto', ...state.every])].filter((id) => !state.aliases.some((a) => a.name === id))
  // The same model under another name on another machine: worth having behind the same name of yours.
  const twins = () => {
    const mine = new Set([...live()].filter((a) => now.targets.some((t) => t.toLowerCase() === a.x.id.toLowerCase())).map((a) => a.x.family))
    const seen = new Set(now.targets.map((t) => t.toLowerCase()))
    return [...live()].filter((a) => !a.s.cloud && a.x.kind === 'chat' && mine.has(a.x.family) && !seen.has(a.x.id.toLowerCase()) && seen.add(a.x.id.toLowerCase()))
  }
  const also = h('.tight'), spill = h('input', { type: 'checkbox', id: 'spill', checked: now.spill })
  const models = picker(now.targets, known, () =>
    also.replaceChildren(...twins().map((a) => h('p.also', h('span', h('b', a.m.name), ' looks to have the same model, as ', h('b', a.x.id), '.'), h('button', { type: 'button', onclick: () => { spill.checked = true; models.add(a.x.id) } }, 'Use both')))))
  const name = h('input', { id: 'name', value: now.name, placeholder: 'coding', autocomplete: 'off', spellcheck: 'false', required: true })
  const after = async (word) => { dialog.close(); await page.load(); page.render(); toast(word) }
  sheet(() => pane({ title: a ? a.name : 'Add a name', sub: a ? 'Tools that ask for this name get the first model here that can answer.' : 'A name of yours that stays the same when the model behind it changes.',
    save: async () => { models.add(); try { await api('PUT', '/aliases', { name: a ? a.name : name.value.trim(), targets: now.targets, spill: spill.checked }); await after('Saved') } catch (x) { err.textContent = x.message } },
    body: [!a && h('label', 'Name', name, h('small.soft', 'What your tools will ask for. End it in * to answer for every name that starts that way, such as claude-*.')),
      h('.tight', h('span.label', 'Goes to, best first'), models.parts[0], also, models.parts.slice(1)), h('label.check', spill, h('span', 'When the first is full, use the next instead of waiting'))],
    foot: [err, h('button.main', { type: 'submit' }, 'Save'), h('button', { type: 'button', onclick: () => dialog.close() }, 'Cancel'),
      a && h('button.plain.danger.end', { type: 'button', onclick: async () => { await api('DELETE', '/aliases/' + encodeURIComponent(a.name)); await after('Removed') } }, 'Remove name')] }))
  ;(a ? models.parts[1] : name).focus()
}
