// Limits: what everything may use, on one board, and the panel that sets them.
import { $, api, askable, capital, cloudChat, count, date, dialog, h, icon, inCloud, listed, meter, money, page, pane, plural, sheet, state, sure, toast } from './ui.js'
import { menu } from './menu.js'
import { cost, priceNote, prices } from './prices.js'

const nice = (from, to) => { const out = []; for (let d = from; d <= to; d *= 10) for (const m of [1, 1.5, 2, 3, 4, 5, 6, 8]) if (d * m <= to) out.push(d * m); return out }
const tokens = nice(1e4, 5e8)

/** What can be limited. stops are what the slider offers, before "No limit". */
const kinds = {
  tokens: { title: 'Tokens a day', short: 'Tokens today', now: 'used today', stops: tokens, ticks: [1e4, 1e5, 1e6, 1e7, 1e8], hint: 'Read fresh and written today. Tokens read from a cache don’t count.', used: (u) => u.tokens, best: (u) => [u.busiest, 'busiest earlier day this week'], say: (n) => `${count(n)} tokens a day` },
  cloud: { title: 'Cloud tokens a day', short: 'Cloud tokens today', now: 'used today', stops: [0, ...tokens], ticks: [0, 1e5, 1e6, 1e7, 1e8], hint: 'Counted in the above too. These may cost money.', used: (u) => u.cloud, best: (u) => [u.busiestCloud, 'busiest earlier day this week'], say: (n) => n ? `${count(n)} at clouds a day` : 'never a cloud' },
  money: { title: 'Dollars a day', short: 'Spent today', now: 'spent today', stops: [0.5, 1, 2, 3, 5, 8, 10, 15, 20, 30, 50, 75, 100, 150, 200, 300, 500, 1000], ticks: [0.5, 2, 10, 50, 200], hint: 'What clouds ask, by the prices you set.', used: (u) => u.money, best: (u) => [u.busiestMoney, 'busiest earlier day this week'], say: (n) => `${money(n)} a day` },
  month: { title: 'Dollars a month', short: 'Spent this month', now: 'spent this month', stops: [5, 10, 20, 30, 50, 75, 100, 150, 200, 300, 500, 750, 1000, 1500, 2000, 3000, 5000, 10000], ticks: [5, 20, 75, 300, 1500], hint: 'It starts again on the first of the month.', used: (u) => u.month, best: (u) => [u.lastMonth, 'last month'], say: (n) => `${money(n)} a month` },
  atOnce: { title: 'Requests at once', short: 'Running now', now: 'running now', stops: [1, 2, 3, 4, 5, 6, 8, 10, 12, 16, 20, 24, 32, 48, 64], ticks: [1, 2, 4, 8, 16, 32], hint: 'How many may run at the same time.', used: (u) => u.now, best: (u) => [u.peak, 'most so far'], say: (n) => `${n} at once` },
  perMinute: { title: 'Requests a minute', short: 'This minute', now: 'in the last minute', stops: [1, 2, 3, 4, 6, 8, 10, 15, 20, 30, 40, 60, 80, 100, 150, 200, 300, 400, 600, 1000], ticks: [1, 4, 10, 40, 100, 400], hint: 'How many may start in any 60 seconds.', used: (u) => u.minute, best: (u) => [u.peakMinute, 'most so far'], say: (n) => `${n.toLocaleString()} a minute` },
}
const dollars = (kind) => kind === 'money' || kind === 'month'
const much = (kind, n) => dollars(kind) ? money(n) : count(n)
const shown = (kind, n) => kind === 'cloud' && n === 0 ? 'Never' : much(kind, n)

/** These are about clouds alone, so they are left out where there is none, and no limit for one. */
const away = ['cloud', 'money', 'month']
const inUse = () => { const b = state.board, rows = [b.all, b.each, ...b.keys, ...b.models]; return Object.keys(kinds).filter((k) => !away.includes(k) || state.clouds.length > 0 || rows.some((r) => holds(r, k) !== undefined || (r.use && kinds[k].used(r.use) > 0))) }

/** What holds for a row: its own limit, or for a client the one every client has. */
function holds(row, kind) {
  const own = row[kind]
  if (row.kind !== 'key') return own || (kind === 'cloud' && own === 0) ? own : undefined
  if (own === -1) return undefined
  return own === undefined || (own === 0 && kind !== 'cloud') ? state.board.each[kind] : own
}

/** A row's limits in words, for the pages where they aren't the subject. */
export const told = (row) => [...Object.keys(kinds).filter((k) => holds(row, k) !== undefined).map((k) => kinds[k].say(holds(row, k))),
  row.models?.length && 'only ' + listed(row.models, 2), row.until && (over(row) ? 'ended on ' : 'until ') + lastDay(row.until)].filter(Boolean)
export const over = (k) => k.until && new Date(k.until) <= new Date()
const lastDay = (t) => date(new Date(t) - 1) // a key lasts to the end of its last day

export const keyRows = () => (state.board?.keys || []).toReversed().map((k) => ({ ...k, kind: 'key' }))
export const rowOf = (id) => [...(state.board?.machines || []), ...(state.board?.models || [])].find((r) => r.id === id)
/** The button that opens something's limits, from another page. */
export const limitButton = (row) => row && h('button.plain', { type: 'button', 'aria-label': 'Limits for ' + row.name, onclick: () => limit(row) }, 'Limits')
export const held = (row) => { const all = row ? told(row) : []; return all.length ? h('span.held', icon('limit'), capital(all.join(', '))) : null }

/** The row a scope belongs to, from the board. */
const scopeOf = (of) => {
  const b = state.board
  if (!b) return null
  if (of === 'all') return { ...b.all, name: 'Everything together' }
  if (of === 'each') return { ...b.each, id: 'each', name: 'Every client', kind: 'each' }
  if (of.startsWith('key ')) return keyRows().find((k) => 'key ' + k.id === of)
  const r = rowOf(of)
  return r && (of.startsWith('machine ') || of.startsWith('model ') ? { ...r, kind: of.split(' ')[0] } : r)
}
/** Opens the exact limit that caused a refusal or a spent model. */
export function openLimit(of, focus) {
  const r = scopeOf(of)
  if (!r) return false
  limit(r, kinds[focus] ? focus : undefined)
  return true
}
/** The limit to change when a model or one of its machines has used up its day. */
export function limitForModel(id, machineId) {
  const b = state.board
  if (!b || !id) return false
  const low = id.toLowerCase()
  const owner = machineId || (state.machines || []).find((m) => m.servers.some((s) => s.models.some((x) => x.id.toLowerCase() === low)))?.id
  const scopes = [`model ${low}`, owner && `machine ${owner}`, 'all'].filter(Boolean)
  const near = (b.near || []).find((n) => scopes.includes(n.of) && n.state === 'full') || (b.near || []).find((n) => scopes.includes(n.of))
  if (near) return openLimit(near.of, near.limit)
  const model = b.models.find((r) => r.id === `model ${low}` || r.name.toLowerCase() === low)
  if (model) { limit({ ...model, kind: 'model' }, 'tokens'); return true }
  if (owner) {
    const machine = b.machines.find((r) => r.id === 'machine ' + owner)
    if (machine) { limit({ ...machine, kind: 'machine' }, 'tokens'); return true }
  }
  return openLimit('all', 'tokens')
}
const said = (n) => {
  if (!n.text.startsWith(' ')) return n.text
  const r = scopeOf(n.of)
  return (r?.name || n.of.replace(/^\w+ /, '')) + n.text
}
const tight = (all) => all.length > 0 && h('ul.panel.tight', { 'aria-label': 'Limits needing attention' }, all.map((n) => {
  const text = said(n)
  return h('li.' + n.state, { 'data-key': n.of + n.limit }, icon('limit'), h('span', text), h('button.link', { type: 'button', 'aria-label': 'Change this limit: ' + text, onclick: () => openLimit(n.of, n.limit) }, 'Change'))
}))

// The board --------------------------------------------------------------------------------------------------------------

export function limits() {
  const b = state.board
  if (!b) return h('p.soft', 'One moment…')
  const all = { ...b.all, name: 'Everything together' }, each = { ...b.each, id: 'each', name: 'Every client', kind: 'each' }
  const left = Math.max(0, new Date(b.ends) - Date.now()), hours = Math.floor(left / 36e5), wait = hours ? `${plural(hours, 'hour')}` : plural(Math.max(1, Math.round(left / 6e4)), 'minute')
  const group = (name, note, rows, more) => rows.length || more ? h('tbody', { 'data-key': 'group ' + name }, h('tr.group', h('th', { colspan: 1 + inUse().length, scope: 'rowgroup' }, name, note && h('small', note), more)), rows) : null
  const others = () => cloudChat().filter((id) => !b.models.some((m) => m.id === 'model ' + id.toLowerCase()))
  return h('div', h('.head', h('div', h('h1', 'Limits'), h('p', `Select any figure to set a limit. Today’s counts start again in ${wait}, at midnight where the gateway runs.`)), state.clouds.length > 0 && h('.buttons', h('button', { type: 'button', onclick: prices, title: 'What cloud models cost' }, 'Set prices'))),
    tight(b.near),
    h('section.panel', { 'aria-label': 'Everything together' }, h('.title', h('h2', 'Everything together')), h('.gauges', { style: { '--n': inUse().length } }, inUse().map((k) => gauge(all, k)))),
    h('section.panel', { 'aria-label': 'Clients, machines and models' }, h('table.board' + (inUse().length > 4 ? '.many' : ''), h('colgroup', h('col'), inUse().map(() => h('col'))),
      h('thead', h('tr', h('td'), inUse().map((k) => h('th', { scope: 'col' }, kinds[k].short)))),
      group('Clients', 'A client that reaches a limit is told why, and when to ask again.', [row(each, 'For each one without a limit of its own'), ...keyRows().map((k) => row(k, k.use.refused ? `Turned away ${plural(k.use.refused, 'time')} today` : ''))]),
      group('Machines', 'Requests go to the next choice, or wait their turn.', b.machines.map((m) => row({ ...m, kind: 'machine' }, m.id.startsWith('machine cloud:') ? 'A cloud' : m.here ? '' : 'Offline'))),
      group('Models', b.models.some((m) => m.paid) ? 'Those at a cloud can be limited in dollars.' : '', b.models.map((m) => row({ ...m, kind: 'model' }, !m.here ? 'Not running' : m.paid && (m.unpriced ? 'At a cloud, without a price' : 'At a cloud'))),
        others().length > 0 && h('button.plain', { type: 'button', onclick: (e) => another(e.currentTarget, others) }, icon('plus'), 'Another cloud model')))), priceNote())
}

/** A cloud model that nobody has used yet isn't on the board: there may be hundreds. */
const another = (from, others) => menu(from, 'Limit a cloud model', { placeholder: 'Find a model', items: () => others().map((id) => { const x = state.clouds.find((c) => c.id === id); return { id, text: id, note: x?.price ? cost(x.price) : 'No price yet', act: () => limit({ id: 'model ' + id.toLowerCase(), name: id, kind: 'model', paid: true, unpriced: !x?.price, use: {} }) } }) })

/** Dollars are for what costs money: a machine of yours doesn't, and a model only at a cloud. */
const suits = (r, k) => !away.includes(k) || !(r.id.startsWith('machine ') || r.id.startsWith('model ')) || (r.paid && dollars(k))

const rules = (r) => [r.models?.length && 'Only ' + listed(r.models), r.until && (over(r) ? 'Ended on ' : 'Until ') + lastDay(r.until)].filter(Boolean)
const row = (r, note) => h('tr' + (Object.keys(kinds).some((k) => !suits(r, k)) && !r.paid ? '.three' : ''), { 'data-key': 'limits ' + r.id }, h('th', { scope: 'row' }, h('button.link', { 'aria-label': 'Limits for ' + r.name, onclick: () => limit(r) }, r.name), [...rules(r), note].filter(Boolean).map((t) => h('small', t))),
  inUse().map((k) => !suits(r, k) ? h('td.no', h('span.na', { title: 'Set it for a client, or for everything' }, '–')) : h('td', { 'data-of': kinds[k].short }, cell(r, k))))

function cell(r, k) {
  const most = holds(r, k), what = kinds[k], used = r.use ? what.used(r.use) : undefined
  const open = { onclick: () => limit(r, k) }, says = h('span.sr', `${what.short}, ${r.name}: `)
  if (!r.use) return h('button.cell', open, h('span', says, most === undefined ? 'No limit' : h('b', shown(k, most)), h('span.set', most === undefined ? 'Set' : 'Change')))
  if (most === 0) return h('button.cell', open, h('span', says, h('span.never', 'Never'), h('span.set', 'Change')))
  return h('button.cell' + (most === undefined ? '.free' : ''), open, h('span', says, h('b', much(k, used)), most !== undefined ? ` of ${much(k, most)}` : h('span.set', 'Set a limit')), most !== undefined && meter(used, most))
}

function gauge(r, k) {
  const most = holds(r, k), what = kinds[k], used = what.used(r.use)
  return h('button.gauge', { onclick: () => limit(r, k) }, h('span.what', what.short), h('span.much', much(k, used)), h('span.of', most === undefined ? 'No limit' : most === 0 ? 'Clouds are never used' : `of ${much(k, most)}`), most > 0 && meter(used, most))
}

// The panel --------------------------------------------------------------------------------------------------------------

/** Where a number lies on a slider, from 0 to 1, in between its stops too. */
function place(stops, n) {
  const i = stops.findIndex((s) => s >= n)
  if (i < 0) return (stops.length - 0.6) / stops.length
  if (stops[i] === n || i === 0) return i / stops.length
  const a = stops[i - 1], b = stops[i]
  return (i - 1 + (a ? Math.log(n / a) / Math.log(b / a) : n / b)) / stops.length
}

/** A number as people write it: 500000, 500K, 1.5M, and dollars with their cents. */
export function amount(text, cents) {
  if (cents) { const n = text.trim().replace(/^\$\s*/, '').replaceAll(',', ''); return /^\d+(\.\d+)?$/.test(n) ? Math.round(n * 100) / 100 : NaN }
  const m = text.trim().replaceAll(/[ ,_]/g, '').match(/^(\d+(?:\.\d+)?)([kmb]?)$/i)
  return m ? Math.round(m[1] * { '': 1, k: 1e3, m: 1e6, b: 1e9 }[m[2].toLowerCase()]) : NaN
}
const written = (n) => n && n % 1e6 === 0 ? n / 1e6 + 'M' : n >= 1e6 && n % 1e5 === 0 ? n / 1e6 + 'M' : n && n % 1e3 === 0 ? n / 1e3 + 'K' : String(n)

/** One limit: a slider among what is really used, and a field for an exact number. rest is what every client has. */
function dial(kind, own, use, rest, hits, one) {
  const what = kinds[kind], { stops } = what, end = stops.length
  let now = own === -1 ? -1 : own || (kind === 'cloud' && own === 0) ? own : undefined // undefined: none of its own, -1: none, though every client has one
  const holding = () => now === undefined ? rest : now === -1 ? undefined : now
  const err = h('p.err', { role: 'alert', id: kind + '-err' }), already = h('p.small.failing', { role: 'status' })
  const range = h('input', { type: 'range', min: 0, max: end, step: 1, 'aria-label': what.title + ', slider', id: kind + '-slide' })
  const field = h('input', { id: kind, autocomplete: 'off', spellcheck: 'false', 'aria-describedby': kind + '-err ' + kind + '-hint', placeholder: rest === undefined ? 'No limit' : `Every client: ${shown(kind, rest)}` })
  const current = h('span.dial-current'), startOpen = now !== undefined
  const used = use && what.used(use), [best, bestSays] = use ? what.best(use) : [0]
  const mark = (cls, n) => n > 0 && h('i.' + cls, { style: { '--p': place(stops, n) } })
  const track = h('.track', mark('best', best), mark('today', used), range)
  const same = h('button.link', { type: 'button', onclick: () => { now = undefined; draw() } }, `Use every client’s ${rest === undefined ? '' : shown(kind, rest)}`)
  function draw(typing) {
    const n = holding()
    current.textContent = n === undefined ? (now === -1 ? 'No limit' : rest === undefined ? 'No limit' : `Every client: ${shown(kind, rest)}`) : what.say(n)
    range.value = n === undefined ? end : Math.round(place(stops, n) * end)
    range.setAttribute('aria-valuetext', n === undefined ? 'No limit' : what.say(n))
    track.style.setProperty('--at', n === undefined ? 1 : Math.min(1, place(stops, n)))
    track.className = 'track' + (n === undefined ? ' free' : used > 0 && used >= n && kind !== 'atOnce' ? ' past' : '')
    if (!typing) { field.value = now === undefined ? '' : now === -1 ? 'No limit' : kind === 'cloud' && now === 0 ? 'Never' : dollars(kind) ? money(now) : written(now); err.textContent = ''; field.removeAttribute('aria-invalid') }
    same.hidden = rest === undefined || now === undefined
    already.textContent = n > 0 && used >= n && (kind === 'tokens' || away.includes(kind)) ? `${dollars(kind) ? `${money(used)} is spent already, so ${one ? 'nothing is sent to it' : 'this keeps it from clouds'} until ${kind === 'money' ? 'midnight' : 'the end of the month'}` : `${count(used)} are used already, so this stops it until midnight`}.${hits.length ? ` ${listed(hits)} ${hits.length === 1 ? 'uses' : 'use'} it now.` : ''}` : ''
  }
  range.oninput = () => { const i = +range.value; now = i === end ? (rest === undefined ? undefined : -1) : stops[i]; draw() }
  const read = () => {
    const t = field.value.trim()
    if (!t) now = undefined
    else if (/^(no limit|none|no)$/i.test(t)) now = rest === undefined ? undefined : -1
    else if (kind === 'cloud' && /^never$/i.test(t)) now = 0
    else {
      const n = amount(t, dollars(kind))
      if (isNaN(n) || (n === 0 && kind !== 'cloud')) { err.textContent = `Write a number, such as ${kind === 'atOnce' ? '4' : kind === 'perMinute' ? '30' : dollars(kind) ? '5 or 2.50' : '500K or 2M'}, or leave it empty.`; field.setAttribute('aria-invalid', 'true'); return false }
      now = n
    }
    draw(document.activeElement === field)
    err.textContent = ''
    return true
  }
  field.oninput = () => { if (!isNaN(amount(field.value, dollars(kind))) || !field.value.trim()) read() }
  field.onchange = () => { if (read()) draw() }
  draw()
  return { kind, field, read, value: () => now,
    el: h('details.dial', { 'data-key': 'dial-' + kind, open: startOpen }, h('summary', h('span.dial-name', what.title), current),
      h('.dial-body', h('.over', h('label', { for: kind }, what.title), h('small', { id: kind + '-hint' }, what.hint), field), track,
        h('.ticks', { 'aria-hidden': 'true' }, what.ticks.map((n) => h('span', { style: { '--p': place(stops, n) } }, shown(kind, n))), h('span', 'No limit')),
        h('.marks', used !== undefined && h('span', used > 0 && h('i.today'), h('b', much(kind, used)), ' ' + what.now), best > 0 && h('span', h('i.best'), h('b', much(kind, best)), ' ' + bestSays), same), already, err)) }
}

const about = {
  all: 'Every request counts towards these, whichever client it comes from.', each: 'For each client that has no limit of its own.',
  machine: 'When one is reached, requests go to the next choice. With no other choice they wait their turn, or are told when to ask again if the day’s tokens or the dollars are used.',
}

/** The panel for one row. focus is the limit to start at. */
export function limit(r, focus) {
  const isKey = r.kind === 'key', place = r.id.startsWith('machine ') || r.id.startsWith('model '), rest = isKey ? state.board.each : {}
  const hits = state.aliases.filter((a) => r.id === 'model ' + (a.model || '').toLowerCase() || (r.id.startsWith('machine ') && a.machine === r.name)).map((a) => a.name)
  const dials = Object.keys(kinds).filter((k) => away.includes(k) ? suits(r, k) && (r.paid || inUse().includes(k)) : true).map((k) => dial(k, r[k], r.use, rest[k] || (k === 'cloud' && rest[k] === 0) ? rest[k] : undefined, hits, place))
  const err = h('p.err', { role: 'alert' }), name = isKey && h('input', { id: 'called', value: r.name, autocomplete: 'off', maxlength: 60 })
  const only = isKey ? someModels(r.models || []) : null, until = isKey ? ending(r.until) : null
  const old = Object.fromEntries(['tokens', 'cloud', 'money', 'month', 'atOnce', 'perMinute', 'models', 'until'].filter((k) => r[k] !== undefined).map((k) => [k, r[k]]))
  const inForce = told(r)
  const back = () => isKey ? api('PUT', '/keys/' + r.id, { name: r.name, ...old }) : api('PUT', '/limits', { id: r.id, name: r.name, ...old })
  const send = async (wish) => {
    try { await (isKey ? api('PUT', '/keys/' + r.id, { name: name.value, ...wish }) : api('PUT', '/limits', { id: r.id, name: r.name, ...wish })); dialog.close(); await page.load(); page.render(); toast('Saved', back) } catch (x) { err.textContent = x.message }
  }
  sheet(() => pane({ title: r.name, sub: isKey ? `A client’s key, ending in ${r.hint}` : about[place ? 'machine' : r.id], flush: true,
    save: () => {
      const wrong = dials.filter((d) => !d.read())
      if (wrong.length) return wrong[0].field.focus()
      only?.add()
      send({ ...Object.fromEntries(dials.map((d) => [d.kind, d.value()])), ...(isKey ? { models: only.value(), until: until.value() } : {}) })
    },
    body: [h('p.small.soft.limit-summary', inForce.length ? ['Limits in force: ', h('b', inForce.join(', '))] : 'No limits set yet. Open a limit below to add one.'), r.unpriced && h('p.block.busy', 'It has no price yet. With a limit in dollars it isn’t used until you set one, under Set prices on this page.'), dials.map((d) => d.el), only?.el, until?.el, name && h('.block', h('label', 'Name', name))],
    foot: [err, h('button.main', { type: 'submit' }, 'Save'), h('button', { type: 'button', onclick: () => dialog.close() }, 'Cancel'), inForce.length ? h('button.plain.end', { type: 'button', onclick: () => sure('Remove all limits?', `Every limit on ${r.name} is removed. Requests will no longer be capped.`, 'Remove all limits', () => send({}), 'Keep them') }, 'Remove all limits') : null] }))
  if (focus) { const target = dials.find((d) => d.kind === focus); if (target) target.el.open = true; $(focus).focus(); $(focus).select(); $(focus).closest('.dial').scrollIntoView({ block: 'nearest' }) }
}

const seg = (label, options, now, pick) => h('.seg', { role: 'group', 'aria-label': label }, options.map(([v, t]) => h('button', { type: 'button', 'aria-pressed': String(v === now), onclick: () => pick(v) }, t)))

/** Which models a client may ask for: any, or those picked. */
function someModels(start) {
  const mine = [...start], el = h('.block'), other = h('input', { id: 'pick', list: 'known', 'aria-label': 'Another model, or names such as claude-*', placeholder: 'Another, or all that start alike: claude-*', autocomplete: 'off', spellcheck: 'false' })
  let some = mine.length > 0
  const add = () => { const id = other.value.trim(); if (some && id && !mine.includes(id)) mine.push(id); other.value = ''; draw() }
  other.onkeydown = (e) => { if (e.key === 'Enter') { e.preventDefault(); add(); other.focus() } }
  other.onchange = () => { if (inCloud(other.value)) add() }
  const flip = (id) => { mine.includes(id) ? mine.splice(mine.indexOf(id), 1) : mine.push(id); draw(); [...el.querySelectorAll('.chips button')].find((b) => b.textContent === id)?.focus() }
  function draw() {
    const all = [...new Set([...mine, ...askable()])].sort((a, b) => a.localeCompare(b))
    el.replaceChildren(...[h('.over2', 'Models it may ask for', seg('Models it may ask for', [[false, 'Any'], [true, 'Only these']], some, (v) => { some = v; draw() })),
      some && h('.chips', all.map((id) => h('button', { type: 'button', 'aria-pressed': String(mine.includes(id)), onclick: () => flip(id) }, id))), some && other, some && h('datalist', { id: 'known' }, cloudChat().map((id) => h('option', { value: id })))].filter(Boolean))
  }
  draw()
  return { el, add, value: () => some ? mine : [] }
}

/** A client's last day. */
function ending(until) {
  const iso = (d) => [d.getFullYear(), d.getMonth() + 1, d.getDate()].map((n) => String(n).padStart(2, '0')).join('-')
  const start = until ? iso(new Date(new Date(until) - 1)) : '', el = h('.block'), input = h('input', { type: 'date', id: 'until', 'aria-label': 'Last day', value: start })
  const ahead = (days) => { const d = new Date(); d.setDate(d.getDate() + days); return iso(d) }
  input.onchange = () => draw()
  function draw() {
    const now = input.value, at = !now ? '' : [7, 30].find((n) => ahead(n) === now) || 'day'
    el.replaceChildren(...[h('.over2', 'Last day', seg('Last day', [['', 'None'], [7, 'In a week'], [30, 'In 30 days'], ['day', 'Pick one']], at, (v) => { input.value = v === '' ? '' : v === 'day' ? now || ahead(1) : ahead(v); draw(); if (v === 'day') input.focus() })), now && input].filter(Boolean))
  }
  draw()
  return { el, value: () => { if (!input.value) return undefined; if (input.value === start) return until; const [y, m, d] = input.value.split('-'); return new Date(y, m - 1, +d + 1).toISOString() } }
}
