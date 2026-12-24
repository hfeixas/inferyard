// A trial: another model gets a share of a name's conversations, and the two are compared on real work.
import { api, count, h, icon, inCloud, isAuto, page, pane, plural, rate, redraw, ago, sheet, shut, span, state, toast } from './ui.js'
import { bill } from './prices.js'
import { menu } from './menu.js'
import { choices, use } from './models.js'

const same = (a, b) => a.toLowerCase() === b.toLowerCase()
const shares = [[5, '1 in 20'], [10, '1 in 10'], [25, '1 in 4'], [50, '1 in 2']]
export const part = (n) => shares.find(([s]) => s === n)?.[1] || `${n} in 100`
const at = (name) => '/trial?name=' + encodeURIComponent(name)

/** Gives a name what it had before, a trial that was under way included. */
export const restore = async (a) => { await api('PUT', '/aliases', a); if (a.trial) await api('PUT', at(a.name), a.trial) }

/** Chooses a model to try, which starts at once with a small share, or shows how the one on trial does. */
export function trial(from, name) {
  const a = state.aliases.find((x) => x.name === name)
  if (a.trial) return compared(name)
  const go = async (model) => {
    try { await api('PUT', at(name), { model, share: 10 }); await page.load(); compared(name) } catch (e) { toast(e.message) }
  }
  menu(from, `Try another model on 1 in 10 conversations of ${name}`, { placeholder: 'Find a model', items: () => choices(go, a).filter((c) => !isAuto(c.text) && !same(c.text, a.targets[0])) })
}

/** The names a model could be tried for: all but those it answers for already. */
export const triable = (id) => state.aliases.filter((a) => !same(a.targets[0], id)).sort((a, b) => a.name.localeCompare(b.name))

/** The other way round: a model that did well gets some of the conversations of a name. */
export const trialOf = (from, id) => menu(from, `Give ${id} 1 in 10 conversations of`, { placeholder: 'Find a name', items: () => triable(id).map((a) => {
  const on = a.trial && same(a.trial.model, id)
  return { id: a.name, text: a.name, note: on ? 'On trial there already' : a.trial ? `Ends the trial of ${a.trial.model}` : `now ${a.targets[0]}`, still: !!a.trial, end: a.trial && !on && h('span.state.busy', 'Has a trial'), act: () => on ? compared(a.name) : start(a, id) }
}) })

async function start(was, model) {
  try {
    await api('PUT', at(was.name), { model, share: 10 }); await page.load(); page.render()
    toast(`${model} now gets 1 in 10 conversations of ${was.name}. The Models page shows how it does`, () => was.trial ? restore(was) : api('DELETE', at(was.name)))
  } catch (e) { toast(e.message) }
}

let got = null, asked = 0
/** The figures are asked for again as requests come in, though not with every one. */
async function look(name) {
  if (Date.now() - asked < 2000) return
  asked = Date.now()
  try { const d = await api('GET', at(name)); got = { ...d, of: name } } catch { /* the next try will do */ }
  redraw()
}

const each = (s, n) => s.requests ? n / s.requests : 0
/** What is compared: a heading, a figure for each side, and which way is better, when one can be. */
const rows = [
  ['Conversations', (s) => count(s.conversations)],
  ['Requests', (s) => count(s.requests + (s.lost || 0))],
  ['Failed', (s) => { const n = s.failed + (s.lost || 0); return n ? `${count(n)}, ${(n * 100 / (s.requests + (s.lost || 0))).toFixed(1).replace('.0', '')}%` : 'None' }],
  ['First word after', (s) => s.firstMs ? span(s.firstMs) : '', (s) => s.firstMs, -1, 'sooner'],
  ['Speed', (s) => s.write ? rate(s.write) : '', (s) => s.write, 1, 'faster'],
  ['Read per request', (s) => s.requests ? `${count(Math.round(each(s, s.in)))} tokens` : ''],
  ['From a cache', (s) => s.in ? Math.round(s.cached * 100 / s.in) + '%' : ''],
  ['Written per request', (s) => s.requests ? `${count(Math.round(each(s, s.out)))} tokens` : ''],
  ['Cost', (s) => s.cost || s.unpriced ? bill(s) : s.requests ? 'Nothing' : ''],
]
const FEW = 10

function compared(name) {
  got = null; asked = 0
  const wrong = h('p.err', { role: 'alert' })
  const act = (what) => async () => { try { await what() } catch (e) { wrong.textContent = e.message } }
  const end = act(async () => {
    const was = state.aliases.find((x) => x.name === name)
    await api('DELETE', at(name)); shut(); await page.load(); page.render(); toast(`The trial is over. ${was.targets[0]} gets every conversation of ${name}`, () => restore(was))
  })
  const share = (n) => act(async () => { await api('PUT', at(name), { ...state.aliases.find((x) => x.name === name).trial, share: n }); await page.load(); page.render() })
  sheet(() => {
    const a = state.aliases.find((x) => x.name === name), t = a?.trial, d = got?.of === name && t && same(got.model, t.model) ? got : null
    if (!t) return pane({ title: name, body: h('p', 'Nothing is on trial.'), foot: h('button.main', { type: 'button', onclick: shut }, 'Done') })
    look(name)
    const money = d && [d.usual, d.tried].some((s) => s.cost || s.unpriced), few = d && Math.min(d.usual.conversations, d.tried.conversations) < FEW
    const cell = (s, o, [label, says, of, way, word]) => { const x = !few && of?.(s), y = of?.(o); return h('td', { 'data-of': label }, says(s) || '–', x > 0 && y > 0 && way * (x - y) / y > 0.1 && h('small.best', ' ' + word)) }
    return pane({ title: `Trial for ${name}`, sub: `Began ${ago(t.since)}. Each conversation stays with one model.`,
      body: [
        h('label.short', `Conversations that go to ${t.model}`, h('select', { onchange: (e) => share(+e.target.value)() }, [...new Set([...shares.map(([n]) => n), t.share])].sort((x, y) => x - y).map((n) => h('option', { value: n, selected: n === t.share }, part(n))))),
        a.idle && h('p.busy', `${a.idle} Until it is back, ${a.targets[0]} gets them all.`),
        !d ? h('p.soft', 'Reading the log…') : h('table.versus', h('thead', h('tr', h('td'), h('th', { scope: 'col' }, h('small', 'Usual'), d.usual.name), h('th', { scope: 'col' }, h('small', 'On trial'), d.tried.name))),
          h('tbody', rows.filter(([label]) => label !== 'Cost' || money).map((r) => h('tr', h('th', { scope: 'row' }, r[0]), cell(d.usual, d.tried, r), cell(d.tried, d.usual, r))))),
        d?.tried.lost > 0 && h('p.small.soft', `${plural(d.tried.lost, 'request')} got no answer from ${t.model}, and another model answered instead, so your clients never noticed.`),
        d && h('p.small.soft', few ? `Too early to compare: wait until each has had ${FEW} conversations. ` : 'Each had its own conversations, so a small difference may mean nothing. ', 'How good the answers are, only you can tell. ', h('a', { href: `#/requests?by=talk&hours=720&trial=${encodeURIComponent(name)}`, onclick: shut }, 'Its conversations'))],
      foot: [wrong, h('button.main', { type: 'button', onclick: act(async () => { shut(); await use(t.model, name) }) }, 'Use it for all'), h('button', { type: 'button', onclick: end }, 'End the trial'), h('button.plain.end', { type: 'button', onclick: shut }, 'Close')] })
  }, { live: true })
}

/** The line on a name's card that says what is on trial. */
export const onTrial = (a) => a.trial && h('button.plain.trial' + (a.idle ? '.busy' : ''), { title: a.idle || '', onclick: (e) => trial(e.currentTarget, a.name) },
  h('span', h('b', part(a.trial.share)), ' to ', a.trial.model, inCloud(a.trial.model) && !a.idle && ', a cloud'), h('small', a.idle ? 'can’t take any now' : 'on trial', h('span.sr', ` for ${a.name}`)), icon('to'))
