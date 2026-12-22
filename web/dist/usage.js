// Usage: what was asked for, when, by whom, and where each request went.
import { api, capital, count, dialog, h, icon, page, pane, plural, rate, sheet, span, state } from './ui.js'

const clock = (t, seconds = true) => new Date(t).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit', ...(seconds ? { second: '2-digit' } : {}) })
let shown = 15 // of the latest requests
const reading = async () => { state.usage = await api('GET', '/usage?hours=' + state.hours); page.render() }
export const readUsage = () => reading().catch(() => {})

export function usage() {
  const u = state.usage
  if (!u) { readUsage(); return h('p.soft', 'Reading the log…') }
  const sum = (k) => u.clients.reduce((n, m) => n + m[k], 0), input = sum('in'), cached = sum('cached'), most = Math.max(1, ...u.models.map((m) => m.in + m.out))
  const period = h('.seg', { role: 'group', 'aria-label': 'Period' }, [[1, 'Hour'], [24, 'Day'], [168, 'Week'], [720, 'Month']].map(([n, t]) => h('button', { 'aria-pressed': String(state.hours === n), onclick: () => { state.hours = n; readUsage() } }, t)))
  const head = h('.head', h('div', h('h1', 'Usage'), h('p', 'What your tools asked for. Inferyard keeps the counts, and never what was said.')), period)
  if (!u.requests) return h('div', head, h('.panel.row', h('p.soft', 'No requests in this period.')))
  const legend = h('.legend', h('span', h('i.kept'), 'Read from a cache'), h('span', h('i'), 'Read fresh and written'))
  const groups = [['By tool', 'clients', 1], ['By run', 'runs', 0]].filter(([, k, n]) => u[k].length > n)
  return h('div', head,
    h('section.panel', { 'aria-label': 'In all' }, h('dl.figures', [['Requests', count(u.requests), sum('failed') ? `${count(sum('failed'))} failed` : 'None failed'], ['Tokens read', count(input), input ? `${Math.round(cached / input * 100)}% came from a cache` : ''], ['Tokens written', count(sum('out')), '']].map(([t, n, more]) => h('div', h('dt', t), h('dd', n, more && h('small', more)))))),
    u.series && h('section.panel', { 'aria-label': 'Over time' }, h('.title', h('h2', 'Tokens over time'), legend.cloneNode(true)), chart(u.series)),
    h('section.panel', { 'aria-label': 'By model' }, h('.title', h('h2', 'By model'), legend), table(['Model', '#Requests', '#Read', '#Cached', '#Written', '#First token', '#Writes at'], u.models.map((m) => [
      h('div', h('b', m.name), h('.mix', { 'aria-hidden': 'true' }, h('i.kept', { style: { width: m.cached / most * 100 + '%' } }), h('i', { style: { width: (m.in - m.cached + m.out) / most * 100 + '%' } }))),
      count(m.requests), count(m.in), count(m.cached), count(m.out), m.firstMs ? span(m.firstMs) : '–', m.write ? rate(m.write) : '–']))),
    groups.length > 0 && h('.duo', groups.map(([title, k]) => h('section.panel', { 'aria-label': title }, h('.title', h('h2', title)), table([capital(title.slice(3)), '#Requests', '#Failed', '#Read', '#Written'], u[k].slice(0, 12).map((r) => [h('b', r.name), count(r.requests), count(r.failed), count(r.in), count(r.out)]))))),
    h('section.panel', { 'aria-label': 'Latest requests' }, h('.title', h('h2', 'Latest requests')), table(['When', 'Asked for', 'By', '#Read', '#Written', '#First token', '#Took'], u.latest.slice(0, shown).map((r) => [
      h('button.link', { 'aria-label': `Open the request at ${clock(r.at)}`, onclick: (e) => { e.stopPropagation(); request(r) } }, clock(r.at)),
      h('.went', h('b', r.asked), r.model && r.model !== r.asked && [icon('to'), h('span', r.model)], r.error ? h('span.small.failing', r.error) : r.machine && h('span.small', 'on ' + r.machine)),
      h('div', r.client, (r.run || r.task) && h('span.small', ` ${[r.run, r.task].filter(Boolean).join(', ')}`)),
      count(r.in), count(r.out), r.firstMs ? span(r.firstMs) : '–', span(r.ms)]), '.blocks', (i) => request(u.latest[i])), u.latest.length > shown && h('.foot', h('button.plain', { onclick: () => { shown += 40; page.render() } }, 'Show more'))))
}

const table = (heads, rows, more = '', open) => h('.scroll', { tabindex: 0, role: 'group', 'aria-label': heads[0] + ' table' }, h('table.list' + more, h('thead', h('tr', heads.map((t) => h('th' + (t[0] === '#' ? '.n' : ''), { scope: 'col' }, t.replace('#', ''))))),
  h('tbody', rows.map((r, n) => h('tr' + (open ? '.open' : ''), open ? { onclick: () => open(n) } : {}, r.map((c, i) => h('td' + (heads[i][0] === '#' ? '.n' : ''), { 'data-of': heads[i].replace('#', '') }, c)))))))

// Over time --------------------------------------------------------------------------------------------------------------

/** A round number at or above n, for the top of the scale. */
const round = (n) => { const d = 10 ** Math.floor(Math.log10(Math.max(1, n))); return [1, 2, 3, 4, 5, 6, 8, 10].map((m) => m * d).find((m) => m >= n) }

function chart(all) {
  const total = (s) => s.cached + s.fresh + s.out, top = round(Math.max(...all.map(total))), step = all.length > 1 ? new Date(all[1].at) - new Date(all[0].at) : 0, days = step >= 108e5
  const name = (t) => days ? new Date(t).toLocaleDateString([], { weekday: state.hours <= 168 ? 'short' : undefined, day: 'numeric', month: state.hours > 168 ? 'short' : undefined }) : clock(t, false)
  const when = (s) => { const from = new Date(s.at); return (days ? from.toLocaleDateString([], { weekday: 'short', day: 'numeric', month: 'short' }) : '') + (step >= 864e5 ? '' : `${days ? ', ' : ''}${clock(from, false)} to ${clock(+from + step, false)}`) }
  const tip = h('.tip.apart', { hidden: true })
  const show = (s, i) => () => { tip.replaceChildren(h('b', when(s)), h('div', plural(s.requests, 'request') + (s.failed ? `, ${s.failed} failed` : '')), h('div', `${count(s.cached)} from a cache`), h('div', `${count(s.fresh)} read fresh, ${count(s.out)} written`)); tip.hidden = false; tip.style.left = `clamp(90px, ${(i + 0.5) / all.length * 100}%, calc(100% - 90px))` }
  const every = Math.ceil(all.length / 8), marks = all.map((s, i) => [s, i]).filter(([s, i]) => days && step < 864e5 ? new Date(s.at).getHours() < step / 36e5 : (all.length - 1 - i) % every === 0)
  const height = (n) => ({ style: { height: n / top * 100 + '%' } })
  return h('div', h('.chart', h('.plot', { role: 'img', 'aria-label': `Tokens over time. The most in one stretch is ${count(Math.max(...all.map(total)))}.`, onmouseleave: (e) => { e.currentTarget.querySelector('.tip').hidden = true } },
    [1, 0.5].map((f) => h('.grid', { style: { bottom: f * 100 + '%' } }, h('span', count(top * f)))),
    all.map((s, i) => h('.stretch', { onmouseenter: (e) => { const t = e.currentTarget.parentNode.querySelector('.tip'); show(s, i)(); t.replaceWith(tip) } }, s.cached > 0 && h('i.kept', height(s.cached)), s.fresh + s.out > 0 && h('i', height(s.fresh + s.out)))), tip),
  h('.hours', { 'aria-hidden': 'true' }, marks.map(([s, i]) => h('span' + (i > all.length - 3 ? '.last' : ''), { style: { left: (i + 0.5) / all.length * 100 + '%' } }, name(s.at))))),
  h('details.as-table', { 'data-key': 'as table' }, h('summary', 'Show these figures as a table'), table(['When', '#Requests', '#Failed', '#Cached', '#Read fresh', '#Written'], all.filter((s) => s.requests).toReversed().map((s) => [when(s), count(s.requests), count(s.failed), count(s.cached), count(s.fresh), count(s.out)]))))
}

// One request ------------------------------------------------------------------------------------------------------------

/** One request: where it went, and why. */
function request(r) {
  const facts = [['Asked for', r.asked], ['By', [r.client, r.agent].filter(Boolean).join(', ')], ['Run', r.run], ['Task', r.task],
    ['Read', r.in ? `${count(r.in)} tokens${r.cached ? `, ${Math.round(r.cached / r.in * 100)}% from a cache` : ''}` : ''], ['Wrote', r.out ? `${count(r.out)} tokens${r.tools ? ', using tools' : ''}` : ''],
    ['First token', r.firstMs ? 'after ' + span(r.firstMs) : ''], ['Took', span(r.ms)], ['Speed', r.out >= 24 && r.firstMs && r.ms > r.firstMs ? rate((r.out - 1) * 1000 / (r.ms - r.firstMs)) : '']]
  const steps = [...(r.path || []).map((s) => h('li', h('b', s.model), s.machine && ` on ${s.machine}`, ` ${s.what}`, s.ms > 0 && !s.what.startsWith('said nothing') ? `, after ${span(s.ms)}` : '')),
    r.model ? h('li' + (r.error ? '.failing' : '.ready'), h('b', r.model), ` on ${r.machine} `, r.error ? 'failed. ' + r.error : 'answered', r.queued && !r.error ? ', though it was full, so it may have waited its turn' : '') : h('li.failing', r.error)]
  sheet(() => pane({ title: `${r.asked}, ${clock(r.at)}`, sub: r.why ? ['auto took it for ', h('b', r.why.split(': ')[0]), ', because ' + r.why.split(': ').slice(1).join(': ') + '.'] : `Asked by ${r.client}`,
    body: [h('.stack', h('h3', 'Where it went'), h('ol.way', steps)), h('dl.facts2', facts.filter(([, v]) => v).map(([k, v]) => h('div', h('dt', k), h('dd', v))))],
    foot: h('button.main', { type: 'button', onclick: () => dialog.close() }, 'Done') }))
}
