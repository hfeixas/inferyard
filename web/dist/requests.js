// Requests: every single one, the failed and the slow ones first when asked, and where each went.
import { ago, api, count, h, icon, listed, page, pane, plural, rate, sheet, shut, span, state } from './ui.js'
import { againLong, againShort, talk, talks } from './talks.js'
import { bill } from './prices.js'
import { openLimit } from './limits.js'

const today = (t) => new Date(t).toDateString() === new Date().toDateString()
export const clock = (t, seconds = true) => new Date(t).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit', ...(seconds ? { second: '2-digit' } : {}) })
export const when = (t) => (today(t) ? '' : new Date(t).toLocaleDateString([], { day: 'numeric', month: 'short' }) + ', ') + clock(t)

// Which ones are asked for is in the page's address, so that other pages can link to them.
const asked = () => new URLSearchParams(location.hash.split('?')[1] || '')
const set = (wish) => {
  const q = asked()
  for (const [k, v] of Object.entries(wish)) v ? q.set(k, v) : q.delete(k)
  history.replaceState(null, '', '#/requests' + (q.size ? '?' + q : '')); most = 50; page.render()
}

let most = 50, wanted = '', turn = 0, searchTimer
export async function readRequests() {
  const q = asked(), whole = q.get('by') === 'talk'; q.set('limit', Math.min(200, most)); if (!q.has('hours')) q.set('hours', 24)
  const mine = ++turn, at = location.hash
  let got
  try { got = await api('GET', (whole ? '/conversations?' : '/requests?') + q) } catch { /* the next try will do */ }
  if (mine !== turn) return
  wanted = ''
  if (got) { state.requests = { ...got, key: at }; page.render() }
}
/** More came in. They wait behind a button, so that what is being read stays where it is. */
export async function newer() {
  const r = state.requests, q = asked()
  if (!r || q.get('sort') || q.get('day')) return
  if (q.get('by') === 'talk') return scrollY < 200 && readRequests() // nothing moves under someone who is reading further down
  if (!r.requests?.length) return readRequests()
  q.set('limit', 1); if (!q.has('hours')) q.set('hours', 24)
  try { const got = await api('GET', '/requests?' + q); if (state.requests === r) { r.more = got.total - r.total; page.render() } } catch { /* the next try will do */ }
}
/** The latest that failed, for the first page. */
export const readProblems = async () => { try { state.problems = (await api('GET', '/requests?failed=1&limit=5')).requests; page.render() } catch { /* the next try will do */ } }

export function requests() {
  const q = asked(), whole = q.get('by') === 'talk', kind = whole ? 'conversations' : 'requests', r = state.requests?.[kind] ? state.requests : null
  if (r?.key !== location.hash && wanted !== location.hash) { wanted = location.hash; readRequests() }
  const all = r?.[kind] || []
  const show = q.get('failed') ? 'failed' : q.get('again') ? 'again' : '', period = q.get('day') || +(q.get('hours') || 24), sort = q.get('sort') || ''
  const search = q.get('search') || ''
  const had = new URLSearchParams(r?.key?.split('?')[1] || ''), shown = had.get('failed') ? 'failed' : had.get('again') ? 'again' : '' // what is said about the rows is about those that are here
  const seg = (label, now, all, pick) => h('.seg', { role: 'group', 'aria-label': label }, all.map(([v, t, why]) => h('button', { title: why, 'aria-pressed': String(v === now), onclick: () => pick(v) }, t)))
  const choice = (k, label, all = []) => h('select', { 'aria-label': label, onchange: (e) => set({ [k]: e.target.value }) }, h('option', { value: '', selected: !q.get(k) }, label), [...new Set([...all, ...(q.get(k) ? [q.get(k)] : [])])].map((v) => h('option', { value: v, selected: v === q.get(k) }, v)))
  const filtered = ['name', 'tool', 'model', 'trial'].some((k) => q.get(k)), filtersOn = filtered || !!search, moreCount = ['name', 'tool', 'model', 'trial'].filter((k) => q.get(k)).length
  const searchBox = h('label.search', h('span.sr', 'Search requests'), icon('find'), h('input', { type: 'search', id: 'search', value: search, placeholder: whole ? 'Search conversations…' : 'Search requests…', autocomplete: 'off', 'data-key': 'search',
    oninput: (e) => { clearTimeout(searchTimer); const v = e.target.value.trim(); searchTimer = setTimeout(() => set({ search: v }), 250) },
    onkeydown: (e) => { if (e.key === 'Enter') { e.preventDefault(); clearTimeout(searchTimer); set({ search: e.currentTarget.value.trim() }) } else if (e.key === 'Escape' && e.currentTarget.value) { e.preventDefault(); e.currentTarget.value = ''; clearTimeout(searchTimer); set({ search: '' }) } } }))
  const clear = () => { clearTimeout(searchTimer); set({ name: '', tool: '', model: '', trial: '', search: '', failed: '', again: '' }) }
  const choosePeriod = (n) => set(n === 'yesterday' ? { day: 'yesterday', hours: 48 } : { day: '', hours: +n === 24 ? '' : +n })
  const periodNow = q.get('day') === 'yesterday' ? 'yesterday' : String(period)
  const periodSeg = seg('Period', period, [[1, '1 h', 'Last hour'], [24, '24 h', 'Last 24 hours'], ['yesterday', 'Yesterday'], [168, 'Week'], [720, 'Month']], choosePeriod)
  const periodPick = h('select.period-pick', { 'aria-label': 'Period', onchange: (e) => choosePeriod(e.target.value) },
    [[1, 'Last hour'], [24, 'Last 24 hours'], ['yesterday', 'Yesterday'], [168, 'Last week'], [720, 'Last month']].map(([v, t]) => h('option', { value: v, selected: String(v) === periodNow }, t)))
  return h('div', h('.head', h('h1', 'Requests'), periodSeg, periodPick),
    h('.filters', searchBox, seg('One row for each', whole ? 'talk' : '', [['', 'Requests'], ['talk', 'Conversations']], (v) => set({ by: v, sort: '' })),
      seg('Show', show, [['', 'All'], ['failed', 'Failed'], ['again', 'Read again', 'Requests that read tokens again that a server had in its cache']], (v) => set({ failed: v === 'failed' && 1, again: v === 'again' && 1 })),
      h('details.more-filters', { open: moreCount > 0 }, h('summary', moreCount ? `More filters (${moreCount})` : 'More filters'), h('.more-filters-body',
        h('label', 'Name', choice('name', 'Every name', r?.names)), h('label', 'Client', choice('tool', 'Every client', r?.tools)), h('label', 'Model', choice('model', 'Every model', r?.models)))),
      q.get('trial') && h('button', { title: 'Show the others too', onclick: () => set({ trial: '' }) }, `On trial for ${q.get('trial')}`, icon('close')),
      h('button.fresh', { style: { visibility: r?.more > 0 ? 'visible' : 'hidden' }, onclick: () => { scrollTo(0, 0); readRequests() } }, icon('up'), `${plural(Math.max(1, r?.more || 0), 'new one', 'new ones')}`),
      r && h('p.small.soft', { role: 'status' }, shown === 'failed' ? `${count(r.total)} ${whole ? 'with a failure' : 'failed'}` : shown === 'again' ? `${count(r.total)} read again what had been in a cache` : [plural(r.total, whole ? 'conversation' : 'request'), r.failed > 0 && [', ', h('button.link', { onclick: () => set({ failed: 1 }) }, `${count(r.failed)} ${whole ? 'with a failure' : 'failed'}`)]])),
    !r ? h('p.soft', 'Reading the log…') : h('section.panel', { 'aria-label': whole ? 'Conversations' : 'Requests' }, r.total ? (whole ? talks(all) : list(all, sort)) : h('div.nothing', h('p', shown === 'failed' ? 'Nothing failed in this period.' : shown === 'again' ? 'Nothing was read again in this period, as far as the servers say what comes from their caches.' : `No ${whole ? 'conversation' : 'request'}${filtersOn ? ' matches these filters' : ' in this period'}.`),
        h('.buttons', filtersOn && h('button', { type: 'button', onclick: clear }, 'Clear filters'), h('a.button', { href: '#/try' }, 'Try models'), h('a.button', { href: '#/machines' }, 'Machines'))),
      all.length < r.total && most < 200 && h('.foot', h('button.plain', { onclick: () => { most += 75; readRequests() } }, 'Show more'))))
}

/** The columns that can be sorted say so in their heading. */
const sorts = { 'First token': 'first', Took: 'slow' }
const list = (all, by) => table(['When', 'Asked for', 'By', '#Read', '#Written', '#First token', '#Took'], all.map((r) => [
  h('button.link', { 'aria-label': `Open the request at ${when(r.at)}`, onclick: (e) => { e.stopPropagation(); request(r) } }, when(r.at)), went(r),
  h('div', r.client, (r.run || r.task) && h('span.small', ` ${[r.run, r.task].filter(Boolean).join(', ')}`)),
  h('div', count(r.in), r.again && h('.again', { title: againShort(r.again) }, `${count(r.again.tokens)} again`)), count(r.out), r.firstMs ? span(r.firstMs) : '–', span(r.ms)]), '.blocks', (i) => request(all[i]),
(t) => t === 'When' ? { on: !by, act: () => set({ sort: '' }) } : sorts[t] && { on: by === sorts[t], act: () => set({ sort: by === sorts[t] ? '' : sorts[t] }) })
const jobs = { embeddings: 'embeddings', rerank: 'ranking', speech: 'speech', transcription: 'transcription', translation: 'translation', image: 'a picture', 'image-edit': 'a picture' }
const went = (r) => h('.went', h('b', r.asked), r.model && r.model !== r.asked && [icon('to'), h('span', r.model)], r.machine && h('span.small', 'on ' + r.machine), r.job && h('span.small', `for ${jobs[r.job] || r.job}`), r.trial === 'new' && h('span.small', 'on trial'), r.error && h('span.why' + (r.status === 499 ? '.soft' : '.failing'), r.error), r.limit && r.by && h('button.link', { type: 'button', onclick: (e) => { e.stopPropagation(); openLimit(r.by, r.limit) } }, 'Change limit'))

/** What failed lately, on the first page. */
export const problems = () => state.problems.length > 0 && h('section', { 'aria-label': 'Recent problems' }, h('.over2', h('h2', 'Recent problems'), h('a.small', { href: '#/requests?failed=1' }, 'See all')),
  h('.panel.problems', state.problems.map((r) => h('button', { 'data-key': r.at + r.asked, onclick: () => request(r) }, h('span.soft', ago(r.at)), h('span', h('b', r.asked), r.machine && ` on ${r.machine}`), h('span.failing', r.error), h('span.soft', r.client)))))

/** sort(heading) says whether a column is the one the rows are sorted by, and sorts by it. */
export const table = (heads, rows, more = '', open, sort) => h('.scroll', { tabindex: 0, role: 'group', 'aria-label': heads[0] + ' table' }, h('table.list' + more, h('thead', h('tr', heads.map((t) => { const name = t.replace('#', ''), by = sort?.(name); return h('th' + (t[0] === '#' ? '.n' : ''), { scope: 'col', 'aria-sort': by?.on && 'descending' }, by ? h('button.sort', { onclick: by.act }, name, icon('open')) : name) }))),
  h('tbody', rows.map((r, n) => h('tr' + (open ? '.open' : ''), open ? { onclick: () => open(n) } : {}, r.map((c, i) => h('td' + (heads[i][0] === '#' ? '.n' : ''), { 'data-of': heads[i].replace('#', '') }, c)))))))

// One request ------------------------------------------------------------------------------------------------------------

/** One request: where it went, and why. back leads to where it was opened from. */
export function request(r, back) {
  const facts = [['Asked for', r.asked], ['By', [r.client, r.agent].filter(Boolean).join(', ')], ['Run', r.run], ['Task', r.task],
    ['Effort requested', r.effortRequested], ['Effort sent', r.effortSent || (r.effortRequested && 'not sent')], ['Effort note', r.effortNote],
    ['For', jobs[r.job]], ['Read', r.in ? `${count(r.in)} tokens${r.cached ? `, ${Math.round(r.cached / r.in * 100)}% from a cache` : ''}` : ''], ['Wrote', r.out ? `${count(r.out)} tokens${r.tools ? ', using tools' : ''}` : ''],
    ['First token', r.firstMs ? 'after ' + span(r.firstMs) : ''], ['Took', span(r.ms)], ['Left out', r.without && `${listed(r.without, 9)}, which this model doesn’t take`], ['Speed', r.out >= 24 && r.firstMs && r.ms > r.firstMs ? rate((r.out - 1) * 1000 / (r.ms - r.firstMs)) : ''], ['Cost', r.cloud || r.cost ? bill({ cost: r.cost, unpriced: !r.priced }) : '']]
  const steps = [...(r.path || []).map((s) => h('li', h('b', s.model), s.machine && ` on ${s.machine}`, ` ${s.what}`, s.ms > 0 && !s.what.startsWith('said nothing') ? `, after ${span(s.ms)}` : '')),
    r.model ? h('li' + (r.error ? '.failing' : '.ready'), h('b', r.model), ` on ${r.machine} `, r.error ? 'failed. ' + r.error : 'answered', r.trial === 'new' && !r.error && `, which is on trial for ${r.asked}`, r.queued && !r.error ? ', though it was full, so it may have waited its turn' : '') : h('li.failing', r.error)]
  sheet(() => pane({ title: `${r.asked}, ${new Date(r.at).toLocaleDateString([], { day: 'numeric', month: 'short' })}, ${clock(r.at)}`, sub: r.why ? ['auto took it for ', h('b', r.why.split(': ')[0]), ', because ' + r.why.split(': ').slice(1).join(': ') + '.'] : `Asked by ${r.client}`,
    body: [h('.stack', h('h3', 'Where it went'), h('ol.way', steps), r.again && h('p.busy', againLong(r))), h('dl.facts2', facts.filter(([, v]) => v).map(([k, v]) => h('div', h('dt', k), h('dd', v))))],
    foot: [h('button.main', { type: 'button', onclick: shut }, 'Done'), r.limit && r.by && h('button', { type: 'button', onclick: () => openLimit(r.by, r.limit) }, 'Change limit'), (back || r.talk) && h('button.plain', { type: 'button', onclick: back || (() => talk(r.talk)) }, back ? 'Back to the conversation' : 'Its conversation')] }))
}
