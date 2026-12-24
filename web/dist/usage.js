// Usage: how much was asked for, when, by whom and of which model.
import { demo, api, capital, count, h, icon, money, page, plural, rate, span, state } from './ui.js'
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
  const head = h('.head', h('div', h('h1', 'Usage'), h('p', 'What your clients asked for. Inferyard keeps the counts, and never what was said.')), h('.buttons', period, u.requests > 0 && h('a.button', { href: demo ? page.simulation.csv(state.hours) : '/api/usage.csv?hours=' + state.hours, download: demo ? 'inferyard-demo.csv' : '', 'aria-label': 'Download usage as CSV', title: 'Download usage as CSV' }, icon('save'), h('span.dl', 'Download'))))
  if (!u.requests) return h('div', head, h('.panel.row.empty-state', h('p.soft', 'No requests in this period.'), h('.buttons',
    state.hours !== 168 && state.hours !== 720 && h('button', { type: 'button', onclick: () => { state.hours = 168; readUsage() } }, 'Show the week'),
    h('a.button', { href: '#/try' }, 'Try models'), h('a.button', { href: '#/machines' }, 'Machines'))))
  const legend = h('.legend', h('span', h('i.kept'), 'Read from a cache'), h('span', h('i'), 'Not cached'))
  const paid = u.cost > 0 || u.unpriced > 0, costs = (r) => paid ? [r.cost || r.unpriced ? bill(r) : '–'] : []
  const inMoney = u.cost > 0 && state.inMoney
  const groups = [['By client', 'clients', 1], ['By run', 'runs', 0]].filter(([, k, n]) => u[k].length > n)
  return h('div', head,
    h('section.panel', { 'aria-label': 'In all' }, h('dl.figures' + (paid ? '.four' : ''), [['Requests', count(u.requests), sum('failed') ? h('a.failing', { href: `#/requests?failed=1&hours=${state.hours}` }, `${count(sum('failed'))} failed`) : 'None failed'], ['Tokens read', count(input), input ? `${Math.round(cached / input * 100)}% came from a cache` : ''], ['Tokens written', count(sum('out')), ''], ...(paid ? [['Spent at clouds', money(u.cost), u.unpriced > 0 ? h('button.link', { onclick: prices }, `${plural(u.unpriced, 'request')} had no price`) : 'By the prices you set']] : [])].map(([t, n, more]) => h('div', h('dt', t), h('dd', n, more && h('small', more)))))),
    u.series && h('section.panel', { 'aria-label': 'Over time' }, h('.title', h('h2', inMoney ? 'Dollars over time' : 'Tokens over time'), h('.buttons', !inMoney && legend.cloneNode(true),
      u.cost > 0 && h('.seg', { role: 'group', 'aria-label': 'What the chart shows' }, [[false, 'Tokens'], [true, 'Dollars']].map(([v, t]) => h('button', { 'aria-pressed': String(v === inMoney), onclick: () => { state.inMoney = v; page.render() } }, t))))), chart(u.series, inMoney)),
    h('section.panel', { 'aria-label': 'By model' }, h('.title', h('h2', 'By model'), legend), table(['Model', '#Requests', '#Read', '#Cached', '#Not cached', '#Written', ...(paid ? ['#Cost'] : []), '#First token', '#Writes at'], u.models.map((m) => [
      h('div', h('b', m.name), h('.mix', { 'aria-hidden': 'true' }, h('i.kept', { style: { width: m.cached / most * 100 + '%' } }), h('i', { style: { width: (m.in - m.cached + m.out) / most * 100 + '%' } }))),
      count(m.requests), count(m.in), count(m.cached), count(m.in - m.cached), count(m.out), ...costs(m), m.firstMs ? span(m.firstMs) : '–', m.write ? rate(m.write) : '–']), '.usage-table')),
    groups.length > 0 && h('.duo', groups.map(([title, k]) => h('section.panel', { 'aria-label': title }, h('.title', h('h2', title)), table([capital(title.slice(3)), '#Requests', '#Failed', '#Read', '#Not cached', '#Written', ...(paid ? ['#Cost'] : [])], u[k].slice(0, 12).map((r) => [h('b', r.name), count(r.requests), count(r.failed), count(r.in), count(r.in - r.cached), count(r.out), ...costs(r)]), '.usage-table')))))
}

// Over time --------------------------------------------------------------------------------------------------------------

/** A round number at or above n, for the top of the scale. */
const round = (n) => { const d = 10 ** Math.floor(Math.log10(n || 1)); return [1, 2, 3, 4, 5, 6, 8, 10].map((m) => m * d).find((m) => m >= n) }

/** A phone gets a dozen wider bars instead of fifty slivers. The table below still has every time slot. */
function merged(all, step, most) {
  const every = Math.ceil(all.length / most), out = []
  for (let i = 0; i < all.length; i += every) {
    const part = all.slice(i, i + every), first = part[0], last = part[part.length - 1], sum = (k) => part.reduce((n, s) => n + (s[k] || 0), 0)
    out.push({ at: first.at, until: step ? new Date(+new Date(last.at) + step).toISOString() : undefined, requests: sum('requests'), failed: sum('failed'), cached: sum('cached'), fresh: sum('fresh'), out: sum('out'), cost: sum('cost') })
  }
  return out
}

function chart(all, inMoney) {
  const total = (s) => inMoney ? s.cost : s.cached + s.fresh + s.out, much = inMoney ? money : count, step = all.length > 1 ? new Date(all[1].at) - new Date(all[0].at) : 0, days = step >= 108e5
  const bars = innerWidth <= 700 && all.length > 16 ? merged(all, step, 12) : all, top = round(Math.max(...bars.map(total)))
  const name = (t) => days ? new Date(t).toLocaleDateString([], { weekday: state.hours <= 168 ? 'short' : undefined, day: 'numeric', month: state.hours > 168 ? 'short' : undefined }) : clock(t, false)
  const when = (s) => { const from = new Date(s.at), end = s.until ? new Date(s.until) : step >= 864e5 || !step ? null : new Date(+from + step), day = days ? from.toLocaleDateString([], { weekday: 'short', day: 'numeric', month: 'short' }) : ''; return end ? `${day ? day + ', ' : ''}${clock(from, false)} to ${clock(end, false)}` : day || from.toLocaleDateString([], { weekday: 'short', day: 'numeric', month: 'short' }) }
  const tip = h('.tip', { hidden: true, 'data-key': 'chart-tip' }), live = h('p.sr', { role: 'status', 'aria-live': 'polite' })
  const height = (n) => ({ style: { height: n / top * 100 + '%' } })
  let active = -1
  const paint = (plot, i) => {
    const n = Math.max(0, Math.min(bars.length - 1, i)), s = bars[n], top2 = plot.querySelector('.tip'), said = plot.parentNode.querySelector('[aria-live="polite"]')
    active = n
    top2.replaceChildren(h('b', when(s)), h('div', plural(s.requests, 'request') + (s.failed ? `, ${s.failed} failed` : '')), h('div', `${count(s.cached)} from a cache`), h('div', `${count(s.fresh)} read without it, ${count(s.out)} written`), ...(s.cost ? [h('div', `${money(s.cost)} at clouds`)] : []))
    top2.hidden = false; top2.style.left = `clamp(90px, ${(n + 0.5) / bars.length * 100}%, calc(100% - 90px))`
    said.textContent = `${when(s)}: ${plural(s.requests, 'request')}${s.failed ? `, ${s.failed} failed` : ''}, ${count(s.cached)} from a cache, ${count(s.fresh)} read without it and ${count(s.out)} written.`
    plot.querySelectorAll('.stretch').forEach((el, j) => el.classList.toggle('on', j === n))
  }
  const clear = (plot) => { active = -1; const top2 = plot.querySelector('.tip'), said = plot.parentNode.querySelector('[aria-live="polite"]'); if (top2) top2.hidden = true; if (said) said.textContent = ''; plot.querySelectorAll('.stretch.on').forEach((el) => el.classList.remove('on')) }
  const columns = bars.map((s, i) => h('.stretch', { onpointerenter: (e) => { if (e.pointerType === 'mouse') paint(e.currentTarget.closest('.plot'), i) }, onpointerdown: (e) => paint(e.currentTarget.closest('.plot'), i) }, !inMoney && s.cached > 0 && h('i.kept', height(s.cached)), total(s) > 0 && h('i', height(inMoney ? s.cost : s.fresh + s.out))))
  const plot = h('.plot', { tabindex: '0', role: 'group', 'data-key': 'chart', 'aria-label': `${inMoney ? 'Dollars' : 'Tokens'} over time. Each bar is one time slot; the highest is ${much(Math.max(...bars.map(total)))}. Use the left and right arrow keys to inspect each bar.`,
    onkeydown: (e) => { const plot = e.currentTarget; if (!bars.length) return; if (e.key === 'Home' || e.key === 'End' || e.key === 'ArrowLeft' || e.key === 'ArrowRight') { e.preventDefault(); const start = active < 0 ? Math.max(0, bars.findIndex((s) => s.requests > 0)) : active, n = e.key === 'Home' ? 0 : e.key === 'End' ? bars.length - 1 : e.key === 'ArrowLeft' ? start - 1 : start + 1; paint(plot, (n + bars.length) % bars.length) } else if (e.key === 'Escape') clear(plot) },
    onfocus: (e) => { if (active < 0 && bars.length) paint(e.currentTarget, Math.max(0, bars.findIndex((s) => s.requests > 0))) }, onblur: (e) => clear(e.currentTarget), onmouseleave: (e) => { if (e.pointerType !== 'touch') clear(e.currentTarget) } },
    [1, 0.5].map((f) => h('.grid', { style: { bottom: f * 100 + '%' } }, h('span', much(top * f)))), columns, tip)
  const every = Math.ceil(bars.length / 8), marks = bars.map((s, i) => [s, i]).filter(([s, i]) => days && step < 864e5 ? new Date(s.at).getHours() < step / 36e5 : (bars.length - 1 - i) % every === 0)
  return h('div', h('.chart', plot, h('.hours', { 'aria-hidden': 'true' }, marks.map(([s, i]) => h('span' + (i > bars.length - 3 ? '.last' : ''), { style: { left: (i + 0.5) / bars.length * 100 + '%' } }, name(s.at)))), h('p.small.soft.chart-hint', 'Each bar is one time slot. Hover or tap a bar, or focus the chart and use the arrow keys, to inspect it.'), live),
  h('details.as-table', { 'data-key': 'as table' }, h('summary', 'Show these figures as a table'), table(['When', '#Requests', '#Failed', '#Cached', '#Not cached', '#Written', ...(all.some((s) => s.cost) ? ['#Cost'] : [])], all.filter((s) => s.requests).toReversed().map((s) => [when(s), count(s.requests), count(s.failed), count(s.cached), count(s.fresh), count(s.out), ...(all.some((x) => x.cost) ? [s.cost ? money(s.cost) : '–'] : [])]), '.usage-table')))
}

