// Inferyard's pages. No framework and no build step: this file is what runs.
const $ = (id) => document.getElementById(id)
const main = $('main'), dialog = $('dialog')
const state = { machines: null, every: [], aliases: [], auto: [], usage: null, hours: 24, keys: null, tool: 'Claude Code', name: '', secret: '', join: '', made: '', heard: null }

/** An element: h('p.soft', {title}, 'text', child…). Text is always text, never markup. */
function h(tag, props, ...kids) {
  const [name, ...classes] = tag.split('.')
  const el = document.createElement(name || 'div')
  if (classes.length) el.className = classes.join(' ')
  if (props instanceof Node || typeof props !== 'object' || props === null || Array.isArray(props)) { kids.unshift(props); props = {} }
  for (const [k, v] of Object.entries(props)) {
    if (k.startsWith('on')) { el[k] = v; (el.does ||= []).push(k) } // a property, so that settle can hand it on
    else if (k === 'style') for (const [p, x] of Object.entries(v)) el.style.setProperty(p, x)
    else if (v === true) el.setAttribute(k, '')
    else if (v !== false && v !== undefined && v !== null) el.setAttribute(k, v)
  }
  el.append(...kids.flat(9).filter((x) => x !== null && x !== undefined && x !== false && x !== ''))
  return el
}

/** Makes what is on the page look like what was just drawn, changing only what differs: focus, selection and scrolling stay. */
function settle(old, fresh) {
  if (old.nodeType !== fresh.nodeType || old.nodeName !== fresh.nodeName || key(old) !== key(fresh)) return old.replaceWith(fresh)
  if (old.nodeType === 3) { if (old.data !== fresh.data) old.data = fresh.data; return }
  for (const { name } of [...old.attributes]) if (!fresh.hasAttribute(name) && !(name === 'open' && old.nodeName === 'DETAILS')) old.removeAttribute(name) // what you unfolded stays so
  for (const { name, value } of [...fresh.attributes]) if (old.getAttribute(name) !== value) old.setAttribute(name, value)
  for (const k of new Set([...(old.does || []), ...(fresh.does || [])])) old[k] = fresh[k]
  old.does = fresh.does
  if (old.nodeName === 'svg') { if (old.innerHTML !== fresh.innerHTML) old.innerHTML = fresh.innerHTML; return }
  const have = [...old.childNodes].filter((n) => !n.classList?.contains('tracks')), kept = new Map(have.filter(key).map((n) => [key(n), n]))
  let at = 0
  for (const want of [...fresh.childNodes]) {
    let now = have[at]
    const same = key(want) && kept.get(key(want))
    if (same && same !== now) { old.insertBefore(same, now || null); have.splice(have.indexOf(same), 1); have.splice(at, 0, same); now = same }
    if (now) settle(now, want)
    else old.append(want)
    at++
  }
  for (const n of have.slice(at)) n.remove()
  if (old.nodeName === 'SELECT' && document.activeElement !== old) old.value = fresh.value
}
const key = (n) => n.dataset?.key || ''

async function api(method, path, body) {
  const res = await fetch('/api' + path, { method, headers: body ? { 'Content-Type': 'application/json' } : {}, body: body && JSON.stringify(body) })
  if (res.status === 401 && path !== '/session') { door(); throw new Error('signed out') }
  if (!res.ok) throw new Error((await res.text()).trim() || 'That didn’t work.')
  return res.status === 204 ? null : res.json()
}

let toastTimer
function toast(text) {
  $('toast').textContent = text
  $('toast').classList.add('on')
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => $('toast').classList.remove('on'), 2200)
}

async function copy(text) {
  try { await navigator.clipboard.writeText(text) } catch { // no clipboard on a plain http address
    const t = h('textarea', { style: { position: 'fixed', opacity: 0 } }); t.value = text
    ;(dialog.open ? dialog : document.body).append(t); t.select(); document.execCommand('copy'); t.remove()
  }
  toast('Copied')
}
const code = (text) => h('.code', h('pre', text), h('button', { type: 'button', onclick: () => copy(text) }, 'Copy'))

const count = (n) => n >= 1e9 ? +(n / 1e9).toFixed(1) + 'B' : n >= 1e6 ? +(n / 1e6).toFixed(1) + 'M' : n >= 1e4 ? Math.round(n / 1e3) + 'K' : n.toLocaleString()
const span = (ms) => ms < 950 ? ms + ' ms' : ms < 59500 ? (ms / 1000).toFixed(ms < 9950 ? 1 : 0) + ' s' : Math.floor(ms / 60000) + ' min ' + Math.round(ms % 60000 / 1000) + ' s'
const rate = (n) => (n < 100 ? n.toFixed(1).replace(/\.0$/, '') : Math.round(n).toLocaleString()) + ' tok/s'
const window_ = (n) => n >= 1048576 ? (n / 1048576).toFixed(n % 1048576 ? 1 : 0) + 'M' : Math.round(n / 1024) + 'K'
const plural = (n, one, many = one + 's') => `${n} ${n === 1 ? one : many}`
const engine = (s) => s.name + (s.version ? ' ' + s.version : '')

const marks = {
  ready: 'M3 7.5 6 10.5 11.5 4', busy: 'M4 3v8M7 3v8M10 3v8', loading: 'M7 3v4l3 2', failing: 'M4 4l6 6M10 4l-6 6', 'needs-key': 'M4 4l6 6M10 4l-6 6', resting: 'M7 3v5M7 11v0', off: 'M3 7h8', away: 'M3 7h8',
}
const words = { ready: 'Ready', busy: 'Busy', loading: 'Checking', failing: 'Not answering', 'needs-key': 'Needs its key', resting: 'Not answering', off: 'Not offered', away: 'Offline' }
function status(kind, word = words[kind]) {
  const s = h('span.state.' + kind)
  s.innerHTML = `<svg viewBox="0 0 14 14" aria-hidden="true"><path d="${marks[kind]}" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/></svg>` // fixed text only
  s.append(word)
  return s
}

// Models: the map -------------------------------------------------------------------------------------------------------

const line = (i) => i < 8 ? `var(--l${i + 1})` : 'var(--soft)'
const offered = (m, s) => m.online && s.shared && (s.state === 'ready' || s.state === 'busy')

/** Every model that could answer now, with where it is. */
function* live() {
  for (const m of state.machines) for (const s of m.servers) if (offered(m, s)) for (const x of s.models) yield { m, s, x, id: s.place + ' ' + x.id }
}
const answers = (target) => [...live()].filter(({ m, x }) => x.id.toLowerCase() === target.toLowerCase() || `${m.name}/${x.id}`.toLowerCase() === target.toLowerCase())

const isAuto = (t) => /^auto(:|$)/i.test(t), anyAuto = () => state.auto.some((a) => a.model)
const runs = (t) => isAuto(t) ? anyAuto() : answers(t).length > 0

/** Which of a name's targets answers now: the first that isn't resting, or else the first there is. */
const goes = (a) => { const up = a.targets.findIndex((t) => isAuto(t) ? anyAuto() : answers(t).some(({ x }) => !x.resting)); return up < 0 ? a.targets.findIndex(runs) : up }

function models() {
  if (!state.machines.length) return welcome()
  const all = [...live()]
  const slots = [...new Set(all.filter((a) => !a.x.resting).map((a) => a.s))].reduce((n, s) => n + (s.load?.slots || 0), 0)
  const here = all.filter((a) => !a.s.cloud && !a.x.resting), loaded = here.filter((a) => a.x.loaded), ready = loaded.length ? loaded : here, asleep = here.length - ready.length, clouds = state.machines.flatMap((m) => m.servers.filter((s) => s.cloud && offered(m, s)))
  const page = h('div',
    h('.head', h('div', h('h1', here.length || clouds.length ? `${plural(new Set(ready.map((a) => a.x.id)).size, 'model')} ready on ${plural(new Set(ready.map((a) => a.m.id)).size, 'machine')}` : 'No model is ready right now'),
      h('p', all.length ? `Your tools ask for a name, and it goes to whichever model you point it at.${slots ? ` ${slots === 1 ? 'One request' : slots + ' requests'} can run at once.` : ''}${asleep ? ` ${asleep} more load${asleep === 1 ? 's' : ''} when asked for.` : ''}${clouds.length ? ` Another ${clouds.reduce((n, s) => n + s.count, 0)} can be reached through a cloud.` : ''}` : 'As soon as a model server answers on one of your machines, it appears here.')),
      h('button', { onclick: () => copy(location.origin + '/v1') }, 'Copy address')))
  const names = h('.names', h('p.lead', 'Names your tools ask for'), all.length && h('button.name.auto', { onclick: autos }, 'auto', h('span', 'Picks a model for each request')))
  state.aliases.forEach((a, i) => {
    const at = goes(a)
    names.append(h('button.name' + (at < 0 ? '.idle' : ''), { 'data-key': 'name ' + a.name, 'data-alias': i, style: { '--line': line(i) }, onclick: () => edit(a) }, a.name,
      h('span', at < 0 ? 'Nothing it points to is running' : at === 0 ? a.targets[0] : `${a.targets[at]} (choice ${at + 1})`)))
  })
  names.append(h('button.add', { onclick: () => edit() }, state.aliases.length ? 'Add a name' : 'Add your first name'))
  const yard = h('.yard', h('p.lead', { style: { margin: '0 0 -12px 18px' } }, 'Models running now'))
  for (const m of state.machines) {
    const rows = m.servers.filter((s) => offered(m, s) || (m.online && s.shared && s.state === 'loading'))
    if (m.online && !rows.length) continue
    yard.append(h('section.machine' + (m.online ? '' : '.away'), { 'data-key': m.id }, h('header', h('h2', m.name), h('span.small', [m.os === 'darwin' ? 'Mac' : m.os === 'linux' ? 'Linux' : m.os, m.memoryGB && m.memoryGB + ' GB'].filter(Boolean).join(', ')), !m.online && status('away')),
      m.online ? rows.flatMap((s) => s.cloud ? [cloud(s)] : shelf(s)) : h('p.soft.small', { style: { padding: '12px 0 0 18px' } }, m.seen ? 'Last seen ' + new Date(m.seen).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' }) : 'Not seen since the gateway started')))
  }
  if (yard.children.length === 1) yard.append(h('p.soft', { style: { 'padding-left': '18px' } }, 'Nothing yet.'))
  const map = h('.map', names, yard)
  page.append(map, others())
  return page
}

/** A way to a cloud: one row, with only the models that names point to. */
function cloud(s) {
  const named = [...new Set(state.aliases.flatMap((a) => a.targets))].filter((t) => state.every.includes(t) && !answers(t).some((a) => !a.s.cloud))
  return h('.model', { 'data-key': 'cloud ' + s.place }, h('h3', `${s.count} models through a cloud`), h('button.plain.small', { onclick: () => share(s.place, false) }, 'Stop offering'),
    h('.facts', h('span', `${engine(s)} on :${s.port}`), h('span', 'Requests may cost money'), named.length ? h('span', 'In use by your names: ', h('b', named.join(', '))) : h('span', 'Ask for one by its own name, or point a name at it')))
}

const ago = (t) => { const n = (Date.now() - new Date(t)) / 1000; return n < 60 ? 'just now' : n < 3600 ? `${Math.floor(n / 60)} min ago` : n < 86400 ? `${Math.floor(n / 3600)} h ago` : `${Math.floor(n / 86400)} d ago` }

/** What a model is for, when it isn't chat. */
const sorts = { embedding: 'Embeddings', rerank: 'Ranks results', image: 'Makes images', speech: 'Speaks', transcription: 'Writes down speech', other: 'Not for chat' }

/** A server's models. The ones only on its disk are folded away when there are many, unless a name points to them. */
function shelf(s) {
  const named = new Set(state.aliases.flatMap((a) => a.targets.map((t) => t.toLowerCase().split('/').pop())))
  const away = s.models.filter((x) => !x.loaded && !named.has(x.id.toLowerCase().split('/').pop())), n = away.length + s.count - s.models.length
  if (n < 4) return s.models.map((x) => model(s, x))
  return [...s.models.filter((x) => !away.includes(x)).map((x) => model(s, x)),
    h('details.more', { 'data-key': 'shelf ' + s.place }, h('summary', h('b', plural(n, 'more model')), ` on disk in ${s.name} on :${s.port}. Each loads when asked for.`), away.map((x) => model(s, x)))]
}

function model(s, x) {
  const busy = Math.max(s.load ? s.load.running : 0, Math.min(s.ours, s.load?.slots || s.ours)), waiting = s.load ? s.load.waiting : 0
  const f = [h('span', engine(s) + ' on :' + s.port)]
  if (sorts[x.kind]) f.push(h('span', h('b', sorts[x.kind])))
  if (x.context) f.push(h('span', h('b', window_(x.context)), ' context'))
  if (s.load?.slots) f.push(h('span', { title: `${busy} of ${s.load.slots} in use` }, s.load.slots <= 12 && h('span.slots', { 'aria-hidden': 'true' }, Array.from({ length: s.load.slots }, (_, i) => h('i' + (i < busy ? '.on' : '')))), h('b', `${busy} of ${s.load.slots}`), ' in use', waiting ? `, ${waiting} waiting` : ''))
  if (x.speed.write) f.push(h('span', 'writes ', h('b', rate(x.speed.write))))
  if (x.speed.read) f.push(h('span', 'reads ', h('b', rate(x.speed.read))))
  if (x.answered && (x.resting || Date.now() - new Date(x.answered) > 12e4)) f.push(h('span', { title: new Date(x.answered).toLocaleString() }, 'last answered ', h('b', ago(x.answered))))
  return h('.model', { 'data-key': s.place + ' ' + x.id, 'data-model': s.place + ' ' + x.id }, h('h3', x.id), !x.loaded && s.state !== 'loading' ? h('span.state.off', 'Loads when asked') : status(x.resting ? 'resting' : s.state), h('.facts', f), x.resting && h('p.small.soft.why', `${x.resting} Requests go elsewhere if they can, until it answers again.`))
}

/** Draws each name's line to the models it points to: thick to its first choice, thin to the rest. */
function tracks(map) {
  const box = map.getBoundingClientRect()
  if (!box.width || getComputedStyle(map).display !== 'grid') { map.querySelector('svg.tracks')?.remove(); return }
  const NS = 'http://www.w3.org/2000/svg', svg = document.createElementNS(NS, 'svg')
  svg.setAttribute('class', 'tracks'); svg.setAttribute('aria-hidden', 'true')
  const put = (tag, attrs, cls) => { const e = document.createElementNS(NS, tag); for (const k in attrs) e.setAttribute(k, attrs[k]); if (cls) e.setAttribute('class', cls); svg.append(e) }
  const from = [...map.querySelectorAll('.name[data-alias]')], arrive = new Map(), plan = []
  from.forEach((el, i) => {
    const at = goes(state.aliases[i])
    for (const [n, t] of state.aliases[i].targets.entries()) {
      const first = n === at
      for (const a of answers(t)) {
        const to = [...map.querySelectorAll('[data-model]')].find((e) => e.dataset.model === a.id)
        if (!to || plan.some((p) => p.i === i && p.to === to)) continue
        plan.push({ i, el, to, first, moving: first && a.s.ours > 0 })
        arrive.set(to, (arrive.get(to) || 0) + 1)
      }
    }
  })
  // Each line that turns has a lane of its own, ordered so that lines going the same way don't cross.
  const goesDown = (p) => p.to.getBoundingClientRect().top + 27 > p.el.getBoundingClientRect().top + p.el.offsetHeight / 2
  const turns = [...plan.filter(goesDown).sort((a, b) => b.i - a.i || a.first - b.first), ...plan.filter((p) => !goesDown(p)).sort((a, b) => a.i - b.i || b.first - a.first)]
  const used = new Map()
  for (const p of plan.sort((a, b) => a.first - b.first)) {
    const a = p.el.getBoundingClientRect(), b = p.to.getBoundingClientRect(), k = used.get(p.to) || 0
    used.set(p.to, k + 1)
    const x1 = a.right - box.left, x2 = b.left - box.left + 4, y1 = a.top - box.top + a.height / 2 + (p.first ? 0 : 12), y2 = b.top - box.top + 27 + (k - (arrive.get(p.to) - 1) / 2) * 9
    const down = y2 > y1, gap = Math.min(18, (x2 - x1 - 56) / Math.max(1, turns.length - 1)), x = x1 + 28 + turns.indexOf(p) * gap
    const r = Math.min(14, Math.abs(y2 - y1) / 2), s = down ? 1 : -1
    const d = Math.abs(y2 - y1) < 1.5 ? `M${x1} ${y1}H${x2}` : `M${x1} ${y1}H${x - r}Q${x} ${y1} ${x} ${y1 + s * r}V${y2 - s * r}Q${x} ${y2} ${x + r} ${y2}H${x2}`
    put('path', { d, stroke: line(p.i), 'stroke-width': p.first ? 6 : 2.5, 'stroke-dasharray': p.first ? 'none' : '1 7' })
    if (p.moving) put('path', { d, 'stroke-width': 2.5 }, 'moving')
    put('circle', { cx: x2, cy: y2, r: p.first ? 6 : 4, fill: 'var(--bg)', stroke: line(p.i), 'stroke-width': p.first ? 3.5 : 2.5 })
  }
  const was = map.querySelector('svg.tracks') // left alone when nothing moved, so its dots don't start over
  if (was?.innerHTML !== svg.innerHTML) { was?.remove(); map.prepend(svg) }
}

function others() {
  const rows = []
  for (const m of state.machines) for (const s of m.servers) {
    if (!m.online || offered(m, s) || (s.shared && s.state === 'loading')) continue
    const what = s.models.length === 1 ? s.models[0].id : s.count > 1 ? plural(s.count, 'model') : s.engine === 'openai-compatible' ? 'A model server' : engine(s)
    const why = s.why || (s.front ? `Only passes requests on to :${s.front}, which is offered already.` : '') || (s.cloud ? 'Looks like a way to a cloud, where requests may cost money.' : 'You chose not to offer it.')
    rows.push(h('.row', h('div', h('b', what), h('span.small.soft', { style: { display: 'block' } }, `${m.name} :${s.port}, ${engine(s)}`)), h('p.small.soft', why),
      s.front || s.state === 'needs-key' || s.state === 'failing' ? status(s.front ? 'off' : s.state) : h('button', { onclick: () => share(s.place, true) }, 'Offer it')))
  }
  return rows.length ? h('section.others', h('h2', 'Found, but not offered'), rows) : null
}

const share = async (place, on) => { try { await api('POST', '/share', { place, on }); await load() } catch (e) { toast(e.message) } }

const work = {
  code: ['Code', 'Brings tools for files or a shell, or talks about code'], reasoning: ['Hard problems', 'Asks for a lot of thinking, or has something to work out'],
  vision: ['Images', 'Has a picture in it'], quick: ['Small jobs', 'Titles, labels, yes or no, a line to translate'], chat: ['Everything else', 'Questions, advice, writing'],
}

/** The dialog for auto: where each kind of work goes, and a choice for each. */
function autos() {
  const err = h('p.err', { role: 'alert' })
  const every = [...new Set([...live()].filter((a) => a.x.kind === 'chat' && !a.s.cloud).map((a) => a.x.id))]
  const draw = () => {
    const rows = state.auto.map((a) => {
      const [title, what] = work[a.kind], options = [...new Set([...every, ...(a.target ? [a.target] : [])])]
      const other = a.target && a.model && ![a.model, `${a.machine}/${a.model}`].some((n) => n.toLowerCase() === a.target.toLowerCase())
      const now = a.model ? h('span.to', other && h('span.busy', 'Your choice can’t take it now. '), 'Goes to ', h('b', a.model), ' on ' + a.machine) : h('span.to', a.kind === 'vision' ? 'No model running now can read images' : 'No model is running')
      return h('label.pick', h('span', h('b', title), h('small.soft', what)),
        h('select', { onchange: async (e) => { err.textContent = ''; try { await api('PUT', '/auto', { kind: a.kind, target: e.target.value }); await load(); draw() } catch (x) { err.textContent = x.message } } },
          h('option', { value: '', selected: !a.target }, 'Pick for me'), options.map((id) => h('option', { value: id, selected: id === a.target }, id))), now)
    })
    dialog.replaceChildren(h('.stack', h('h2', { id: 'says' }, 'auto'), h('p.soft', 'Set a tool’s model to auto, and each request goes to a model that suits it. A conversation stays with the model it started on.'),
      h('.picks', rows), h('p.small.soft', 'A request only goes to a model it fits, and to a cloud only if you choose one. Ask for auto:code and the like to say the kind yourself.'), err,
      h('.buttons', h('button.main', { type: 'button', onclick: () => dialog.close() }, 'Done'))))
  }
  draw()
  dialog.showModal()
}

/** The dialog for one name: its models in order. */
/** A list of models to add to and take from. chosen is changed in place. */
function picker(chosen, known, { empty, more, ranked = false, note = () => '', drawn = () => {} }) {
  const list = h('ul.targets'), options = h('datalist', { id: 'known' }), input = h('input', { id: 'pick', list: 'known', 'aria-label': 'Add a model', autocomplete: 'off', spellcheck: 'false' })
  const left = () => known().filter((id) => !chosen.includes(id))
  const add = (id = input.value.trim()) => { if (id && !chosen.includes(id)) { chosen.push(id); input.value = ''; draw() } }
  const draw = () => {
    list.replaceChildren(...chosen.map((t, i) => h('li' + (ranked ? '.ranked' : ''), h('span', t, note(t) && h('small.soft', ` (${note(t)})`)),
      ranked && h('button.plain', { type: 'button', disabled: i === 0, 'aria-label': `Move ${t} up`, onclick: () => { chosen.splice(i - 1, 0, ...chosen.splice(i, 1)); draw() } }, 'Up'),
      h('button.plain', { type: 'button', 'aria-label': `Remove ${t}`, onclick: () => { chosen.splice(i, 1); draw() } }, 'Remove'))))
    list.hidden = !chosen.length
    input.placeholder = chosen.length ? more : empty
    options.replaceChildren(...left().map((id) => h('option', { value: id })))
    drawn()
  }
  input.addEventListener('input', () => { if (left().includes(input.value)) add() })
  input.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); add() } })
  input.addEventListener('change', () => add())
  draw()
  return { parts: [list, input, options], add }
}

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
  const also = h('div'), spill = h('input', { type: 'checkbox', id: 'spill', checked: now.spill })
  const models = picker(now.targets, known, { empty: 'Choose or type a model', more: 'Add another to fall back on', ranked: true, note: (t) => runs(t) ? '' : 'not running', drawn: () =>
    also.replaceChildren(...twins().map((a) => h('p.also', h('span', h('b', a.m.name), ' looks to have the same model, as ', h('b', a.x.id), '.'), h('button', { type: 'button', onclick: () => { spill.checked = true; models.add(a.x.id) } }, 'Use both')))) })
  const name = h('input', { id: 'name', value: now.name, placeholder: 'coding', autocomplete: 'off', spellcheck: 'false', required: true, disabled: !!a })
  dialog.replaceChildren(h('form', { onsubmit: async (e) => {
    e.preventDefault()
    models.add()
    try { await api('PUT', '/aliases', { name: a ? a.name : name.value.trim(), targets: now.targets, spill: spill.checked }); dialog.close(); await load(); toast('Saved') } catch (x) { err.textContent = x.message }
  } },
  h('h2', { id: 'says' }, a ? a.name : 'Add a name'),
  !a && h('label', 'Name', name, h('small.soft', { style: { 'font-weight': 500 } }, 'What your tools will ask for. End it in * to answer for every name that starts that way, such as claude-*.')),
  h('div', { style: { display: 'grid', gap: '8px' } }, h('b', { style: { 'font-size': '15px' } }, 'Goes to, best first'), models.parts[0], also, models.parts.slice(1)),
  h('label.check', spill, h('span', 'When the first is full, use the next instead of waiting')),
  err,
  h('.buttons', h('button.main', { type: 'submit' }, 'Save'), h('button', { type: 'button', onclick: () => dialog.close() }, 'Cancel'),
    a && h('button.plain', { type: 'button', onclick: async () => { await api('DELETE', '/aliases/' + encodeURIComponent(a.name)); dialog.close(); await load(); toast('Removed') } }, 'Remove name'))))
  dialog.showModal()
}

// Machines ----------------------------------------------------------------------------------------------------------------

const download = 'mkdir -p ~/.local/bin && curl -fsSL https://github.com/hfeixas/inferyard/releases/latest/download/inferyard-$(uname -sm | tr " " -).tar.gz | tar -xz -C ~/.local/bin inferyard'

function joining() {
  const token = state.join || 'YOUR_JOIN_KEY'
  return h('ol.steps',
    h('li', h('b', 'Get Inferyard on the machine that runs models.'), code(download), h('p.small.soft', 'It is one file, and the command is the same on Linux and a Mac.')),
    h('li', h('b', 'Save the join key there, then install the agent.'), code(`echo '${token}' > ~/.inferyard-join && chmod 600 ~/.inferyard-join\n~/.local/bin/inferyard install agent --gateway ${location.origin} --token-file ~/.inferyard-join`),
      h('p.small.soft', 'It runs in the background, starts with the machine, and shows up here within a few seconds.'),
      !state.join && h('div', h('button', { onclick: newJoin }, 'Make a new join key'), h('p.small.soft', { style: { 'margin-top': '8px' } }, 'It is shown once. It replaces the last one, and machines that have joined aren’t affected.'))),
    /^(127\.|localhost)/.test(location.hostname) && h('li.note', 'This page is open at an address only this computer can reach. For other machines, start the gateway with --listen 0.0.0.0:4141 and use its network address.'))
}

async function newJoin() { state.join = (await api('POST', '/join')).key; render() }

function dropMachine(m) {
  dialog.replaceChildren(h('form', { method: 'dialog' }, h('h2', { id: 'says' }, `Remove ${m.name}?`),
    h('p', m.online ? 'It is cut off at once, with any answer it is in the middle of.' : 'It is away now, and won’t be let in when it returns.', ' Your other machines stay.'),
    h('p.soft', 'The join key ends too, so it can’t come back by itself. To add a machine later, this one included, make a new join key.'),
    h('.buttons', h('button.main', { type: 'button', onclick: async () => { await api('DELETE', '/machines/' + encodeURIComponent(m.id)); state.join = ''; dialog.close(); await load(); toast('Removed') } }, 'Remove it'), h('button', 'Keep it'))))
  dialog.showModal()
}

const welcome = () => h('.empty', h('h1', 'Add the first machine that runs models'), h('p.soft', 'Inferyard finds the model servers already running there. It never starts, stops or changes them.'), joining())

function machines() {
  if (!state.machines.length) return welcome()
  return h('div', h('.head', h('div', h('h1', 'Machines'), h('p', 'Each one runs the Inferyard agent, which finds its model servers and passes requests to them.'))),
    state.machines.map((m) => h('.row', h('div', h('b', m.name), h('span.small.soft', { style: { display: 'block' } }, [m.os === 'darwin' ? 'Mac' : 'Linux', m.arch, m.memoryGB && m.memoryGB + ' GB', 'agent ' + m.version].filter(Boolean).join(', '))),
      h('p.small.soft', m.servers.length ? m.servers.map((s) => `${engine(s)} :${s.port}`).join(', ') : m.online || m.seen ? 'No model servers are running.' : 'Not seen since the gateway started.'),
      h('.acts', m.online ? status('ready', 'Online') : status('away', 'Away'), h('button.plain', { 'aria-label': 'Remove ' + m.name, onclick: () => dropMachine(m) }, 'Remove')))),
    h('section.others', h('h2', { style: { 'margin-bottom': '20px' } }, 'Add a machine'), joining()))
}

// Usage -------------------------------------------------------------------------------------------------------------------

function usage() {
  const u = state.usage
  if (!u) { loadUsage(); return h('p.soft', 'Reading the log…') }
  const sum = (k) => u.clients.reduce((n, m) => n + m[k], 0), input = sum('in'), cached = sum('cached'), most = Math.max(1, ...u.models.map((m) => m.in + m.out))
  const pick = h('.seg', { role: 'group', 'aria-label': 'Period' }, [[1, 'Hour'], [24, 'Day'], [168, 'Week'], [720, 'Month']].map(([n, t]) => h('button', { 'aria-pressed': String(state.hours === n), onclick: () => { state.hours = n; loadUsage() } }, t)))
  const page = h('div', h('.head', h('div', h('h1', 'Usage'), h('p', 'What your tools asked for. Inferyard keeps the counts, and never what was said.')), pick))
  if (!u.requests) { page.append(h('p.soft', 'No requests in this period.')); return page }
  page.append(h('dl.figures', [['Requests', count(u.requests), sum('failed') ? `${count(sum('failed'))} failed` : 'none failed'], ['Tokens read', count(input), input ? `${Math.round(cached / input * 100)}% came from a prompt cache` : ''], ['Tokens written', count(sum('out')), '']].map(([t, n, more]) => h('div', h('dt', t), h('dd', n, more && h('small', more))))))
  page.append(h('section', h('h2', 'By model'), h('.key', { style: { 'margin-top': '8px' } }, h('span', h('i.kept'), 'Read from a cache'), h('span', h('i'), 'Read fresh and written')),
    h('.scroll', { tabindex: 0, role: 'group', 'aria-label': 'Table' }, table(['Model', '#Requests', '#Read', '#Cached', '#Written', '#First token', '#Writes at'], u.models.map((m) => [
      h('div', h('b', m.name), h('.bar', { title: `${count(m.cached)} cached, ${count(m.in - m.cached + m.out)} fresh and written` }, h('i.kept', { style: { width: m.cached / most * 100 + '%' } }), h('i', { style: { width: (m.in - m.cached + m.out) / most * 100 + '%' } }))),
      count(m.requests), count(m.in), count(m.cached), count(m.out), m.firstMs ? span(m.firstMs) : '–', m.write ? rate(m.write) : '–'])))))
  for (const [title, key] of [['By run', 'runs'], ['By client', 'clients']]) if (u[key].length > (key === 'clients' ? 1 : 0)) page.append(h('section', h('h2', title), h('.scroll', { tabindex: 0, role: 'group', 'aria-label': 'Table' }, table([title.slice(3).replace(/^./, (c) => c.toUpperCase()), '#Requests', '#Failed', '#Read', '#Written'], u[key].slice(0, 20).map((r) => [h('b', r.name), count(r.requests), count(r.failed), count(r.in), count(r.out)])))))
  page.append(h('section', h('h2', 'Latest requests'), h('.scroll', { tabindex: 0, role: 'group', 'aria-label': 'Table' }, table(['When', 'Asked for', 'Answered by', '#Read', '#Written', '#First token', '#Took'], u.latest.slice(0, 30).map((r) => [
    h('button.link', { 'aria-label': `Open the request at ${clock(r.at)}`, onclick: () => request(r) }, clock(r.at)),
    h('div', h('b', r.asked), h('span.small', [r.client, r.run && 'run ' + r.run, r.task && 'task ' + r.task].filter(Boolean).join(', ')), r.why && h('span.small', 'Taken for ' + r.why)),
    h('div', r.model, h('span.small', r.error ? h('span.failing', r.error) : r.machine + (r.tries ? `, after ${plural(r.tries, 'other')} couldn’t` : ''))),
    r.cached ? h('div', count(r.in), h('span.small', `${Math.round(r.cached / r.in * 100)}% cached`)) : count(r.in), count(r.out), r.firstMs ? span(r.firstMs) : '–', span(r.ms)]), '.blocks'))))
  return page
}
const table = (heads, rows, kind = '') => h('table' + kind, h('thead', h('tr', heads.map((t) => h('th' + (t[0] === '#' ? '.n' : ''), { scope: 'col' }, t.replace('#', ''))))), h('tbody', rows.map((r) => h('tr', r.map((c, i) => h('td' + (heads[i][0] === '#' ? '.n' : ''), { 'data-of': heads[i].replace('#', '') }, c))))))
const clock = (t) => new Date(t).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })

/** One request: where it went, and why. */
function request(r) {
  const facts = [['Asked for', r.asked], ['By', [r.client, r.agent].filter(Boolean).join(', ')], ['Run', r.run], ['Task', r.task],
    ['Read', r.in ? `${count(r.in)} tokens${r.cached ? `, ${Math.round(r.cached / r.in * 100)}% from a cache` : ''}` : ''], ['Wrote', r.out ? `${count(r.out)} tokens${r.tools ? ', using tools' : ''}` : ''],
    ['First token', r.firstMs ? 'after ' + span(r.firstMs) : ''], ['Took', span(r.ms)], ['Speed', r.out >= 24 && r.firstMs && r.ms > r.firstMs ? rate((r.out - 1) * 1000 / (r.ms - r.firstMs)) : '']]
  const steps = [...(r.path || []).map((s) => h('li', h('b', s.model), s.machine && ` on ${s.machine}`, ` ${s.what}`, s.ms > 0 && s.what.startsWith('said nothing') === false ? `, after ${span(s.ms)}` : '')),
    r.model && h('li', h('b', r.model), ` on ${r.machine} `, r.error ? h('span.failing', 'failed. ' + r.error) : 'answered', r.queued && !r.error ? ', though it was full, so it may have waited its turn' : '')]
  dialog.replaceChildren(h('.stack', h('h2', { id: 'says' }, 'Request at ' + clock(r.at)), r.why && h('p', 'auto took it for ', h('b', r.why.split(': ')[0]), ', because ' + r.why.split(': ').slice(1).join(': ') + '.'),
    h('div', h('h3', 'Where it went'), h('ol.path', steps), !r.model && h('p.failing', r.error)), h('dl.facts2', facts.filter(([, v]) => v).map(([k, v]) => h('div', h('dt', k), h('dd', v)))),
    h('.buttons', h('button.main', { type: 'button', onclick: () => dialog.close() }, 'Done'))))
  dialog.showModal()
}
async function loadUsage() { state.usage = await api('GET', '/usage?hours=' + state.hours); if (route() === 'usage') render() }

// Connect -----------------------------------------------------------------------------------------------------------------

const tools = {
  'Claude Code': (u, k, m) => [['Run it with these settings', `ANTHROPIC_BASE_URL=${u} \\\nANTHROPIC_AUTH_TOKEN=${k} \\\nANTHROPIC_MODEL=${m} \\\nANTHROPIC_DEFAULT_HAIKU_MODEL=${m} \\\nclaude`],
    ['Or add this to ~/.claude/settings.json, to use it every time', JSON.stringify({ env: { ANTHROPIC_BASE_URL: u, ANTHROPIC_AUTH_TOKEN: k, ANTHROPIC_MODEL: m, ANTHROPIC_DEFAULT_HAIKU_MODEL: m } }, null, 2)]],
  opencode: (u, k, m, ctx) => [['Add this to ~/.config/opencode/opencode.json', JSON.stringify({ provider: { inferyard: { npm: '@ai-sdk/openai-compatible', name: 'Inferyard', options: { baseURL: u + '/v1', apiKey: k }, models: { [m]: { name: m, ...(ctx ? { limit: { context: ctx, output: 32768 } } : {}) } } } } }, null, 2)]],
  Codex: (u, k, m, ctx) => [['Add this to ~/.codex/config.toml', `model = "${m}"\nmodel_provider = "inferyard"${ctx ? `\nmodel_context_window = ${ctx}` : ''}\n\n[model_providers.inferyard]\nname = "Inferyard"\nbase_url = "${u}/v1"\nenv_key = "INFERYARD_KEY"\nwire_api = "responses"`], ['Then start it with the key', `INFERYARD_KEY=${k} codex`]],
  Python: (u, k, m) => [['With the openai package', `from openai import OpenAI\n\nclient = OpenAI(base_url="${u}/v1", api_key="${k}")\nanswer = client.chat.completions.create(\n    model="${m}",\n    messages=[{"role": "user", "content": "Hello"}],\n)\nprint(answer.choices[0].message.content)`]],
  curl: (u, k, m) => [['OpenAI’s format', `curl ${u}/v1/chat/completions \\\n  -H "Authorization: Bearer ${k}" \\\n  -d '{"model": "${m}", "messages": [{"role": "user", "content": "Hello"}]}'`], ['Claude’s format', `curl ${u}/v1/messages \\\n  -H "x-api-key: ${k}" \\\n  -d '{"model": "${m}", "max_tokens": 200, "messages": [{"role": "user", "content": "Hello"}]}'`]],
  'Anything else': (u, k, m) => [['Address, for OpenAI’s format', u + '/v1'], ['Address, for Claude’s format', u], ['Key', k], ['Model', m]],
}

function connect() {
  if (!state.keys) { api('GET', '/keys').then((k) => { state.keys = k || []; render() }); return h('p.soft', 'One moment…') }
  const names = [...new Set([...state.aliases.filter((a) => !a.name.endsWith('*')).map((a) => a.name), ...(anyAuto() ? ['auto'] : []), ...[...live()].filter((a) => a.x.kind === 'chat' && !a.s.cloud).map((a) => a.x.id)])]
  if (!names.includes(state.name)) state.name = names[0] || ''
  const alias = state.aliases.find((a) => a.name === state.name), hit = (alias ? alias.targets : [state.name]).flatMap(answers)[0]
  const made = async (e) => {
    e.preventDefault()
    const input = $('keyname')
    try { const r = await api('POST', '/keys', { name: input.value.trim() || state.tool }); state.secret = r.secret; state.made = r.key; state.heard = null; state.keys = await api('GET', '/keys'); render() } catch (x) { toast(x.message) }
  }
  return h('div', h('.head', h('div', h('h1', 'Connect a tool'), h('p', 'Point it here once. After that you change models on the Models page, and the tool never knows.'))),
    h('.two', h('.form', h('.tools', { role: 'group', 'aria-label': 'Tool' }, Object.keys(tools).map((t) => h('button', { 'aria-pressed': String(t === state.tool), onclick: () => { state.tool = t; render() } }, t))),
      h('label', 'Model', h('select', { id: 'model', onchange: (e) => { state.name = e.target.value; render() } }, names.length ? names.map((n) => h('option', { value: n, selected: n === state.name }, n)) : h('option', 'Nothing is running'))),
      alias ? null : h('p.small.soft', 'This is a model’s own name. Add a name of yours on the Models page to be free to change it later.')),
    h('.out',
      state.secret ? h('p', h('b', 'The new key is filled in below.'), ' It is shown only now.') : h('form.form', { onsubmit: made }, h('label', 'Make a key for it', h('input', { id: 'keyname', placeholder: state.tool, autocomplete: 'off' })), h('div', h('button.main', { type: 'submit' }, 'Make the key'))),
      tools[state.tool](location.origin, state.secret || 'YOUR_KEY', state.name || 'MODEL', hit?.x.context).map(([t, c]) => h('div', { style: { display: 'grid', gap: '8px' } }, h('b', { style: { 'font-size': '15px' } }, t), code(c))), state.made && heard())),
    state.keys.length ? h('section.others', h('h2', 'Keys'), h('p.soft.small', { style: { margin: '4px 0 8px' } }, 'What each has used today, and what it may use.'), state.keys.toReversed().map(keyRow)) : null, own())
}

/** Your own way in: this browser, the others, and the admin key. */
function own() {
  const out = async () => { await api('DELETE', '/session'); location.reload() }
  const others = async () => { await api('DELETE', '/sessions'); toast('Every other browser is signed out') }
  const fresh = () => {
    dialog.replaceChildren(h('form', { method: 'dialog' }, h('h2', { id: 'says' }, 'Make a new admin key?'), h('p', 'The old one stops working at once, and every other browser is signed out. Tools and machines have keys of their own and aren’t affected.'),
      h('.buttons', h('button.main', { type: 'button', onclick: async () => {
        const { key } = await api('POST', '/admin')
        dialog.replaceChildren(h('form', { method: 'dialog' }, h('h2', { id: 'says' }, 'Your new admin key'), h('p', 'Keep it somewhere safe. It is shown only now.'), code(key), h('.buttons', h('button.main', 'Done'))))
      } }, 'Make it'), h('button', 'Keep the old one'))))
    dialog.showModal()
  }
  return h('section.others', h('h2', 'Your sign-in'), h('p.soft.small', { style: { margin: '4px 0 14px' } }, 'This browser is signed in for 90 days. It has a key of its own, not the admin key.'),
    h('.buttons', h('button', { onclick: out }, 'Sign out'), h('button', { onclick: others }, 'Sign out everywhere else'), h('button', { onclick: fresh }, 'New admin key')))
}

/** A key: what it has used today, and its limits. */
function keyRow(k) {
  const u = k.use, limits = limitsOf(k), ended = over(k)
  const part = k.tokens ? Math.min(1, u.tokens / k.tokens) : 0
  return h('.row.key-row', { 'data-key': 'key-' + k.id }, h('div', h('b', k.name), h('span.small.soft', { style: { display: 'block' } }, 'ends in ' + k.hint)),
    h('div', h('p', u.requests || u.now ? [h('b', count(u.tokens)), k.tokens ? ` of today’s ${count(k.tokens)}` : '', ` tokens in ${plural(u.requests, 'request')}`, u.now ? `, ${u.now} running` : ''] : h('span.soft', k.used ? 'Not used today. Last used ' + new Date(k.used).toLocaleDateString([], { dateStyle: 'medium' }) : 'Never used')),
      k.tokens ? h('.bar.whole', { role: 'meter', 'aria-label': `Tokens used today by ${k.name}`, 'aria-valuemin': 0, 'aria-valuemax': k.tokens, 'aria-valuenow': Math.min(u.tokens, k.tokens) }, h('i' + (part >= 1 ? '.spent' : ''), { style: { width: part * 100 + '%' } })) : null,
      h('p.small' + (ended ? '.failing' : '.soft'), ended ? 'Ended on ' + day(k.until) : limits.length ? limits.join(', ').replace(/^./, (c) => c.toUpperCase()) : k.tokens ? '' : 'No limits', u.refused && !ended ? h('span', (limits.length || !k.tokens ? '. ' : '') + `Turned away ${plural(u.refused, 'time')} today`) : '')),
    h('.acts', h('button', { 'aria-label': 'Limits for ' + k.name, onclick: () => limit(k) }, 'Limits'), h('button.plain', { 'aria-label': 'Remove ' + k.name, onclick: () => dropKey(k) }, 'Remove')))
}
const over = (k) => k.until && new Date(k.until) <= new Date()
const day = (t) => new Date(new Date(t) - 1).toLocaleDateString([], { dateStyle: 'medium' }) // a key lasts to the end of its last day
const limitsOf = (k) => [k.cloud === 0 ? 'never a cloud' : k.cloud && `${count(k.use.cloud)} of ${count(k.cloud)} used at clouds`, k.atOnce && `${k.atOnce} at once`,
  k.models && 'only ' + k.models.slice(0, 3).join(' and ') + (k.models.length > 3 ? ` and ${k.models.length - 3} more` : ''), k.until && 'until ' + day(k.until)].filter(Boolean)

/** A number of tokens as people write it: 500000, 500K, 1.5M. */
function amount(text, what) {
  const m = text.trim().replaceAll(/[ ,_]/g, '').match(/^(\d+(?:\.\d+)?)([km]?)$/i)
  if (!text.trim()) return undefined
  if (!m) throw new Error(`${what}: write a number, such as 500000, 500K or 2M.`)
  return Math.round(m[1] * { '': 1, k: 1e3, m: 1e6 }[m[2].toLowerCase()])
}
const written = (n) => n === undefined ? '' : n && n % 1e6 === 0 ? n / 1e6 + 'M' : n && n % 1e3 === 0 ? n / 1e3 + 'K' : String(n)

function limit(k) {
  const models = [...(k.models || [])], err = h('p.err', { role: 'alert' }), last = k.until ? new Date(new Date(k.until) - 1) : null
  const shown = last ? [last.getFullYear(), last.getMonth() + 1, last.getDate()].map((n) => String(n).padStart(2, '0')).join('-') : ''
  const names = picker(models, () => [...new Set([...state.aliases.map((a) => a.name), 'auto', ...[...live()].map((a) => a.x.id), ...state.every])], { empty: 'Any model', more: 'Add another' })
  const field = (id, value, more) => h('input', { id, value, autocomplete: 'off', placeholder: 'No limit', ...more })
  const tokens = field('tokens', written(k.tokens)), cloud = field('cloud', written(k.cloud)), atOnce = field('atonce', k.atOnce || '', { inputmode: 'numeric' }), until = field('until', shown, { type: 'date' })
  const hint = (text) => h('small.soft', { style: { 'font-weight': 500 } }, text)
  dialog.replaceChildren(h('form', { onsubmit: async (e) => {
    e.preventDefault(); names.add()
    try {
      const wish = { name: k.name, models, tokens: amount(tokens.value, 'Tokens a day'), cloud: amount(cloud.value, 'At clouds'), atOnce: amount(atOnce.value, 'Requests at once') }
      if (until.value) { const [y, m, d] = until.value.split('-'); wish.until = until.value === shown ? k.until : new Date(y, m - 1, +d + 1).toISOString() }
      await api('PUT', '/keys/' + k.id, wish); state.keys = await api('GET', '/keys'); dialog.close(); render(); toast('Saved')
    } catch (x) { err.textContent = x.message }
  } }, h('h2', { id: 'says' }, 'Limits for ' + k.name), h('p.soft', 'Leave a field empty for no limit. A change holds from the next request.'),
  h('.pair', h('label', 'Tokens a day', tokens, hint('Read and written. What comes from a cache is free.')), h('label', 'Of those, at clouds', cloud, hint('Write 0 to never use one.')),
    h('label', 'Requests at once', atOnce), h('label', 'Last day', until)),
  h('div', { style: { display: 'grid', gap: '8px' } }, h('b', { style: { 'font-size': '15px' } }, 'What it may ask for'), names.parts),
  err, h('.buttons', h('button.main', { type: 'submit' }, 'Save'), h('button', { type: 'button', onclick: () => dialog.close() }, 'Cancel'))))
  dialog.showModal()
}

/** Whether the tool that was just given a key has got through, and what it got. */
function heard() {
  const r = state.heard
  if (!r) return h('.heard', { role: 'status' }, status('loading', 'Waiting'), h('p', `Start ${state.made.name} and ask it anything. Its first request will show up here once it is answered.`))
  if (r.error) return h('.heard', { role: 'status' }, status('failing', 'It got here, but failed'), h('p', r.error, r.status === 404 && state.name ? [' Set its model to ', h('b', state.name), '.'] : ''))
  return h('.heard', { role: 'status' }, status('ready', 'It works'), h('p', 'It asked for ', h('b', r.asked), ', and ', h('b', r.model), ` on ${r.machine} answered in ${span(r.ms)}.`))
}

function dropKey(k) {
  dialog.replaceChildren(h('form', { method: 'dialog' }, h('h2', { id: 'says' }, `Remove the key “${k.name}”?`), h('p', 'Any tool using it stops working at once.'),
    h('.buttons', h('button.main', { type: 'button', onclick: async () => { await api('DELETE', '/keys/' + k.id); state.keys = null; dialog.close(); render() } }, 'Remove it'), h('button', 'Keep it'))))
  dialog.showModal()
}

// The door ----------------------------------------------------------------------------------------------------------------

function door(said = '') {
  $('top').hidden = true
  source?.close(); source = null
  const err = h('p.err', { role: 'alert' }, said)
  main.replaceChildren(h('form.door', { onsubmit: async (e) => {
    e.preventDefault()
    try { await api('POST', '/session', { key: $('admin').value }); start() } catch (x) { err.textContent = x.message }
  } }, h('h1', 'Inferyard'), h('p.soft', 'One address for every model your machines are running.'), h('label', 'Admin key', h('input', { id: 'admin', type: 'password', autocomplete: 'current-password', autofocus: true })), err, h('div', h('button.main', { type: 'submit' }, 'Sign in')),
  h('p.small.soft', 'It was shown in the terminal when the gateway first started. On the gateway’s own machine, ', h('code', 'inferyard open'), ' signs you in without it.')))
}

// Keeping up --------------------------------------------------------------------------------------------------------------

const pages = { '': models, usage, connect, machines }
const route = () => { const r = location.hash.replace(/^#\/?/, ''); return r in pages ? r : '' }

function render() {
  if (!state.machines) return
  $('top').hidden = false
  for (const a of document.querySelectorAll('nav a')) a.getAttribute('href') === '#/' + route() ? a.setAttribute('aria-current', 'page') : a.removeAttribute('aria-current')
  document.title = (route() ? route().replace(/^./, (c) => c.toUpperCase()) + ', ' : '') + 'Inferyard'
  const page = pages[route()]()
  page.dataset.key = 'page-' + route()
  main.firstChild ? settle(main.firstChild, page) : main.append(page)
  const map = main.querySelector('.map')
  if (map) requestAnimationFrame(() => tracks(map))
  const top = arrived && main.querySelector('h1')
  if (top) { arrived = false; top.tabIndex = -1; top.focus() } // so that a screen reader says where we are
}
let arrived = false // a page was gone to and its heading hasn't been drawn yet

let last = ''
async function load() {
  const f = await api('GET', '/fleet')
  if (f.machines.some((m) => m.servers.some((s) => s.cloud && s.shared))) { // too many to send with the fleet
    if (!state.every.length) state.every = ((await (await fetch('/v1/models')).json()).data || []).map((m) => m.id)
  } else state.every = []
  // Drawn again only when something a person can see has changed.
  const now = JSON.stringify([f.aliases, f.machines.map((m) => ({ ...m, seen: m.online ? '' : m.seen }))])
  state.machines = f.machines; state.aliases = f.aliases || []; state.auto = f.auto || []
  if (now !== last) { last = now; if (route() !== 'usage') render() }
  if (route() === 'connect' && state.keys) {
    const keys = await api('GET', '/keys')
    if (JSON.stringify(keys) !== JSON.stringify(state.keys)) { state.keys = keys; render() }
  }
}

let source, soon
function start() {
  load().then(() => {
    render()
    source?.close()
    source = new EventSource('/api/events')
    source.addEventListener('hello', () => { $('live').textContent = ''; load() })
    source.addEventListener('fleet', load)
    source.addEventListener('request', (e) => {
      const r = JSON.parse(e.data)
      if (state.made && r.key === state.made.id) { state.heard = r; if (route() === 'connect') render() }
      clearTimeout(soon); soon = setTimeout(() => { load(); if (route() === 'usage') loadUsage() }, 300) })
    source.onerror = () => { $('live').textContent = 'Reconnecting to the gateway…' }
  }).catch(() => {})
}
setInterval(() => { if (state.machines && !document.hidden && !$('top').hidden) load().catch(() => {}) }, 2000)
addEventListener('hashchange', () => { if (location.hash.startsWith('#/open/')) return location.reload(); if (route() !== 'connect') { state.secret = state.made = ''; state.heard = null } state.join = ''; if (route() === 'usage') state.usage = null; arrived = true; render(); scrollTo(0, 0) })
new ResizeObserver(() => { const m = document.querySelector('.map'); if (m) tracks(m) }).observe(document.body)
document.fonts?.ready.then(() => { const m = document.querySelector('.map'); if (m) tracks(m) })
$('skip').onclick = (e) => { e.preventDefault(); main.focus() } // the address says which page, so the link can't use it
$('skip').onclick = (e) => { e.preventDefault(); main.focus() } // the address says which page, so the link can't use it
const link = location.hash.match(/^#\/open\/([\w-]+)$/)?.[1]
if (link) { // from "inferyard open". The code is taken out of the address before anything else.
  history.replaceState(null, '', '#/')
  api('POST', '/session', { code: link }).then(start, (e) => door(e.message))
} else start()
