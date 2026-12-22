// Usage: how much was asked for, when, by whom and of which model.
import { api, capital, count, h, icon, money, page, plural, rate, span, state } from './ui.js'
import { bill, prices } from './prices.js'
import { clock, table } from './requests.js'

let turn = 0
const reading = async () => { const mine = ++turn, got = await api('GET', '/usage?hours=' + state.hours); if (mine === turn) { state.usage = got; page.render() } }
export const readUsage = () => reading().catch(() => {})

export function usage() {
  const u = state.usage
  if (!u) { readUsage(); return h('p.soft', 'Reading the log…') }
  const sum = (k) => u.clients.reduce((n, m) => n + m[k], 0), input = sum('in'), cached = sum('cached'), most = Math.max(1, ...u.models.map((m) => m.in + m.out))
  const period = h('.seg', { role: 'group', 'aria-label': 'Period' }, [[1, 'Hour'], [24, 'Day'], [168, 'Week'], [720, 'Month']].map(([n, t]) => h('button', { 'aria-pressed': String(state.hours === n), onclick: () => { state.hours = n; readUsage() } }, t)))
  const head = h('.head', h('div', h('h1', 'Usage'), h('p', 'What your tools asked for. Inferyard keeps the counts, and never what was said.')), h('.buttons', period, u.requests > 0 && h('a.button', { href: '/api/usage.csv?hours=' + state.hours, download: '' }, icon('save'), 'Download')))
  if (!u.requests) return h('div', head, h('.panel.row', h('p.soft', 'No requests in this period.')))
  const legend = h('.legend', h('span', h('i.kept'), 'Read from a cache'), h('span', h('i'), 'Not cached'))
  const paid = u.cost > 0 || u.unpriced > 0, costs = (r) => paid ? [r.cost || r.unpriced ? bill(r) : '–'] : []
  const inMoney = u.cost > 0 && state.inMoney
  const groups = [['By tool', 'clients', 1], ['By run', 'runs', 0]].filter(([, k, n]) => u[k].length > n)
  return h('div', head,
    h('section.panel', { 'aria-label': 'In all' }, h('dl.figures' + (paid ? '.four' : ''), [['Requests', count(u.requests), sum('failed') ? h('a.failing', { href: `#/requests?failed=1&hours=${state.hours}` }, `${count(sum('failed'))} failed`) : 'None failed'], ['Tokens read', count(input), input ? `${Math.round(cached / input * 100)}% came from a cache` : ''], ['Tokens written', count(sum('out')), ''], ...(paid ? [['Spent at clouds', money(u.cost), u.unpriced > 0 ? h('button.link', { onclick: prices }, `${plural(u.unpriced, 'request')} had no price`) : 'By the prices you set']] : [])].map(([t, n, more]) => h('div', h('dt', t), h('dd', n, more && h('small', more)))))),
    u.series && h('section.panel', { 'aria-label': 'Over time' }, h('.title', h('h2', inMoney ? 'Dollars over time' : 'Tokens over time'), h('.buttons', !inMoney && legend.cloneNode(true),
      u.cost > 0 && h('.seg', { role: 'group', 'aria-label': 'What the chart shows' }, [[false, 'Tokens'], [true, 'Dollars']].map(([v, t]) => h('button', { 'aria-pressed': String(v === inMoney), onclick: () => { state.inMoney = v; page.render() } }, t))))), chart(u.series, inMoney)),
    h('section.panel', { 'aria-label': 'By model' }, h('.title', h('h2', 'By model'), legend), table(['Model', '#Requests', '#Read', '#Cached', '#Uncached', '#Written', ...(paid ? ['#Cost'] : []), '#First token', '#Writes at'], u.models.map((m) => [
      h('div', h('b', m.name), h('.mix', { 'aria-hidden': 'true' }, h('i.kept', { style: { width: m.cached / most * 100 + '%' } }), h('i', { style: { width: (m.in - m.cached + m.out) / most * 100 + '%' } }))),
      count(m.requests), count(m.in), count(m.cached), count(m.in - m.cached), count(m.out), ...costs(m), m.firstMs ? span(m.firstMs) : '–', m.write ? rate(m.write) : '–']))),
    groups.length > 0 && h('.duo', groups.map(([title, k]) => h('section.panel', { 'aria-label': title }, h('.title', h('h2', title)), table([capital(title.slice(3)), '#Requests', '#Failed', '#Read', '#Uncached', '#Written', ...(paid ? ['#Cost'] : [])], u[k].slice(0, 12).map((r) => [h('b', r.name), count(r.requests), count(r.failed), count(r.in), count(r.in - r.cached), count(r.out), ...costs(r)]))))))
}

// Over time --------------------------------------------------------------------------------------------------------------

/** A round number at or above n, for the top of the scale. */
const round = (n) => { const d = 10 ** Math.floor(Math.log10(n || 1)); return [1, 2, 3, 4, 5, 6, 8, 10].map((m) => m * d).find((m) => m >= n) }

function chart(all, inMoney) {
  const total = (s) => inMoney ? s.cost : s.cached + s.fresh + s.out, much = inMoney ? money : count, top = round(Math.max(...all.map(total))), step = all.length > 1 ? new Date(all[1].at) - new Date(all[0].at) : 0, days = step >= 108e5
  const name = (t) => days ? new Date(t).toLocaleDateString([], { weekday: state.hours <= 168 ? 'short' : undefined, day: 'numeric', month: state.hours > 168 ? 'short' : undefined }) : clock(t, false)
  const when = (s) => { const from = new Date(s.at); return (days ? from.toLocaleDateString([], { weekday: 'short', day: 'numeric', month: 'short' }) : '') + (step >= 864e5 ? '' : `${days ? ', ' : ''}${clock(from, false)} to ${clock(+from + step, false)}`) }
  const tip = h('.tip.apart', { hidden: true })
  const show = (s, i) => () => { tip.replaceChildren(h('b', when(s)), h('div', plural(s.requests, 'request') + (s.failed ? `, ${s.failed} failed` : '')), h('div', `${count(s.cached)} from a cache`), h('div', `${count(s.fresh)} read without it, ${count(s.out)} written`), ...(s.cost ? [h('div', `${money(s.cost)} at clouds`)] : [])); tip.hidden = false; tip.style.left = `clamp(90px, ${(i + 0.5) / all.length * 100}%, calc(100% - 90px))` }
  const every = Math.ceil(all.length / 8), marks = all.map((s, i) => [s, i]).filter(([s, i]) => days && step < 864e5 ? new Date(s.at).getHours() < step / 36e5 : (all.length - 1 - i) % every === 0)
  const height = (n) => ({ style: { height: n / top * 100 + '%' } })
  return h('div', h('.chart', h('.plot', { role: 'img', 'aria-label': `${inMoney ? 'Dollars' : 'Tokens'} over time. The most in one stretch is ${much(Math.max(...all.map(total)))}.`, onmouseleave: (e) => { e.currentTarget.querySelector('.tip').hidden = true } },
    [1, 0.5].map((f) => h('.grid', { style: { bottom: f * 100 + '%' } }, h('span', much(top * f)))),
    all.map((s, i) => h('.stretch', { onmouseenter: (e) => { const t = e.currentTarget.parentNode.querySelector('.tip'); show(s, i)(); t.replaceWith(tip) } }, !inMoney && s.cached > 0 && h('i.kept', height(s.cached)), total(s) > 0 && h('i', height(inMoney ? s.cost : s.fresh + s.out)))), tip),
  h('.hours', { 'aria-hidden': 'true' }, marks.map(([s, i]) => h('span' + (i > all.length - 3 ? '.last' : ''), { style: { left: (i + 0.5) / all.length * 100 + '%' } }, name(s.at))))),
  h('details.as-table', { 'data-key': 'as table' }, h('summary', 'Show these figures as a table'), table(['When', '#Requests', '#Failed', '#Cached', '#Uncached', '#Written', ...(all.some((s) => s.cost) ? ['#Cost'] : [])], all.filter((s) => s.requests).toReversed().map((s) => [when(s), count(s.requests), count(s.failed), count(s.cached), count(s.fresh), count(s.out), ...(all.some((x) => x.cost) ? [s.cost ? money(s.cost) : '–'] : [])]))))
}

