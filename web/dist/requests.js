// Requests: every single one, the failed and the slow ones first when asked, and where each went.
import { ago, api, count, dialog, h, icon, page, pane, plural, rate, sheet, span, state } from './ui.js'

const today = (t) => new Date(t).toDateString() === new Date().toDateString()
export const clock = (t, seconds = true) => new Date(t).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit', ...(seconds ? { second: '2-digit' } : {}) })
const when = (t) => (today(t) ? '' : new Date(t).toLocaleDateString([], { day: 'numeric', month: 'short' }) + ', ') + clock(t)

// Which ones are asked for is in the page's address, so that other pages can link to them.
const asked = () => new URLSearchParams(location.hash.split('?')[1] || '')
const set = (k, v) => {
  const q = asked()
  v ? q.set(k, v) : q.delete(k)
  history.replaceState(null, '', '#/requests' + (q.size ? '?' + q : '')); most = 50; page.render()
}

let most = 50, wanted = '', turn = 0
export async function readRequests() {
  const q = asked(); q.set('limit', Math.min(200, most)); if (!q.has('hours')) q.set('hours', 24)
  const mine = ++turn, at = location.hash
  let got
  try { got = await api('GET', '/requests?' + q) } catch { /* the next try will do */ }
  if (mine !== turn) return
  wanted = ''
  if (got) { state.requests = { ...got, key: at }; page.render() }
}
/** The latest that failed, for the first page. */
export const readProblems = async () => { try { state.problems = (await api('GET', '/requests?failed=1&limit=5')).requests; page.render() } catch { /* the next try will do */ } }

export function requests() {
  const q = asked(), r = state.requests
  if (r?.key !== location.hash && wanted !== location.hash) { wanted = location.hash; readRequests() }
  const show = q.get('failed') ? 'failed' : q.get('sort') || '', hours = +(q.get('hours') || 24)
  const seg = (label, now, all, pick) => h('.seg', { role: 'group', 'aria-label': label }, all.map(([v, t]) => h('button', { 'aria-pressed': String(v === now), onclick: () => pick(v) }, t)))
  const choice = (k, label, all = []) => h('select', { 'aria-label': label, onchange: (e) => set(k, e.target.value) }, h('option', { value: '', selected: !q.get(k) }, label), [...new Set([...all, ...(q.get(k) ? [q.get(k)] : [])])].map((v) => h('option', { value: v, selected: v === q.get(k) }, v)))
  const filtered = ['name', 'tool', 'model'].some((k) => q.get(k))
  return h('div', h('.head', h('h1', 'Requests'), seg('Period', hours, [[1, 'Hour'], [24, 'Day'], [168, 'Week'], [720, 'Month']], (n) => set('hours', n === 24 ? '' : n))),
    h('.filters', seg('Show', show, [['', 'All'], ['failed', 'Failed'], ['slow', 'Slowest first']], (v) => { const p = asked(); p.delete('sort'); p.delete('failed'); if (v) v === 'failed' ? p.set('failed', 1) : p.set('sort', v); history.replaceState(null, '', '#/requests' + (p.size ? '?' + p : '')); most = 50; page.render() }),
      choice('name', 'Every name', r?.names), choice('tool', 'Every tool', r?.tools), choice('model', 'Every model', r?.models),
      r && h('p.small.soft', { role: 'status' }, show === 'failed' ? `${count(r.total)} failed` : [plural(r.total, 'request'), r.failed > 0 && [', ', h('button.link', { onclick: () => set('failed', 1) }, `${count(r.failed)} failed`)]])),
    !r ? h('p.soft', 'Reading the log…') : h('section.panel', { 'aria-label': 'Requests' }, r.total ? list(r.requests) : h('p.nothing', show === 'failed' ? 'Nothing failed in this period.' : filtered ? 'No request fits these filters.' : 'No requests in this period.'),
      r.requests.length < r.total && most < 200 && h('.foot', h('button.plain', { onclick: () => { most += 75; readRequests() } }, 'Show more'))))
}

const list = (all) => table(['When', 'Asked for', 'By', '#Read', '#Written', '#First token', '#Took'], all.map((r) => [
  h('button.link', { 'aria-label': `Open the request at ${when(r.at)}`, onclick: (e) => { e.stopPropagation(); request(r) } }, when(r.at)), went(r),
  h('div', r.client, (r.run || r.task) && h('span.small', ` ${[r.run, r.task].filter(Boolean).join(', ')}`)),
  count(r.in), count(r.out), r.firstMs ? span(r.firstMs) : '–', span(r.ms)]), '.blocks', (i) => request(all[i]))
const went = (r) => h('.went', h('b', r.asked), r.model && r.model !== r.asked && [icon('to'), h('span', r.model)], r.machine && h('span.small', 'on ' + r.machine), r.error && h('span.why' + (r.status === 499 ? '.soft' : '.failing'), r.error))

/** What failed lately, on the first page. */
export const problems = () => state.problems.length > 0 && h('section', { 'aria-label': 'Recent problems' }, h('.over2', h('h2', 'Recent problems'), h('a.small', { href: '#/requests?failed=1' }, 'See all')),
  h('.panel.problems', state.problems.map((r) => h('button', { 'data-key': r.at + r.asked, onclick: () => request(r) }, h('span.soft', ago(r.at)), h('span', h('b', r.asked), r.machine && ` on ${r.machine}`), h('span.failing', r.error), h('span.soft', r.client)))))

export const table = (heads, rows, more = '', open) => h('.scroll', { tabindex: 0, role: 'group', 'aria-label': heads[0] + ' table' }, h('table.list' + more, h('thead', h('tr', heads.map((t) => h('th' + (t[0] === '#' ? '.n' : ''), { scope: 'col' }, t.replace('#', ''))))),
  h('tbody', rows.map((r, n) => h('tr' + (open ? '.open' : ''), open ? { onclick: () => open(n) } : {}, r.map((c, i) => h('td' + (heads[i][0] === '#' ? '.n' : ''), { 'data-of': heads[i].replace('#', '') }, c)))))))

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
