// Requests: every single one, the failed and the slow ones first when asked, and where each went.
import { $, ago, api, copy, count, h, icon, listed, meter, page, pane, plural, rate, settle, sheet, shut, span, state, status } from './ui.js'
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

let most = 50, wanted = '', turn = 0, searchTimer, loadingMore = false
export async function readRequests() {
  const q = asked(), whole = q.get('by') === 'talk'; q.set('limit', Math.min(200, most)); if (!q.has('hours')) q.set('hours', 24)
  const mine = ++turn, at = location.hash
  let got
  try { got = await api('GET', (whole ? '/conversations?' : '/requests?') + q) } catch { /* the next try will do */ }
  if (mine !== turn) return
  wanted = ''
  loadingMore = false
  if (got) { state.requests = { ...got, key: at }; page.render() }
}
async function loadMoreRequests() {
  const r = state.requests, q = asked(), whole = q.get('by') === 'talk', kind = whole ? 'conversations' : 'requests'
  const current = r?.[kind] || []
  if (!r || loadingMore || current.length >= r.total) return
  if (!whole && current.length >= 200) {
    loadingMore = true; page.render()
    const mine = turn, at = location.hash
    q.set('from', current.length); q.set('limit', 100); if (!q.has('hours')) q.set('hours', 24)
    let got
    try { got = await api('GET', '/requests?' + q) } catch { /* retry on next click */ }
    loadingMore = false
    if (mine !== turn || location.hash !== at) return
    if (got?.requests?.length) {
      most = current.length + got.requests.length
      state.requests = { ...r, total: got.total, failed: got.failed, requests: [...current, ...got.requests] }
    }
    page.render()
    return
  }
  most += 75
  readRequests()
}
/** More came in. They wait behind a button, so that what is being read stays where it is. */
export async function newer() {
  const r = state.requests, q = asked()
  if (!r || q.get('sort') || q.get('day')) return
  if (q.get('by') === 'talk') return $('workspace').scrollTop < 200 && readRequests() // nothing moves under someone who is reading further down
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
  return h('div', h('.head', h('div', h('h1', 'Requests'), !whole && all.length > 0 && timingKey(all)), periodSeg, periodPick),
    h('.filters', searchBox, seg('One row for each', whole ? 'talk' : '', [['', 'Requests'], ['talk', 'Conversations']], (v) => set({ by: v, sort: '' })),
      seg('Show', show, [['', 'All'], ['failed', 'Failed'], ['again', 'Read again', 'Requests that read tokens again that a server had in its cache']], (v) => set({ failed: v === 'failed' && 1, again: v === 'again' && 1 })),
      h('details.more-filters', { open: moreCount > 0 }, h('summary', moreCount ? `More filters (${moreCount})` : 'More filters'), h('.more-filters-body',
        h('label', 'Name', choice('name', 'Every name', r?.names)), h('label', 'Client', choice('tool', 'Every client', r?.tools)), h('label', 'Model', choice('model', 'Every model', r?.models)))),
      q.get('trial') && h('button', { title: 'Show the others too', onclick: () => set({ trial: '' }) }, `On trial for ${q.get('trial')}`, icon('close')),
      h('button.fresh', { style: { visibility: r?.more > 0 ? 'visible' : 'hidden' }, onclick: () => { $('workspace').scrollTop = 0; readRequests() } }, icon('up'), `${plural(Math.max(1, r?.more || 0), 'new one', 'new ones')}`),
      r && h('p.small.soft', { role: 'status' }, shown === 'failed' ? `${count(r.total)} ${whole ? 'with a failure' : 'failed'}` : shown === 'again' ? `${count(r.total)} read again what had been in a cache` : [plural(r.total, whole ? 'conversation' : 'request'), r.failed > 0 && [', ', h('button.link', { onclick: () => set({ failed: 1 }) }, `${count(r.failed)} ${whole ? 'with a failure' : 'failed'}`)]])),
    !r ? h('p.soft', 'Reading the log…') : h('section.panel', { 'aria-label': whole ? 'Conversations' : 'Requests' },
      (pinned.length > 0 || (!whole && r.total > 0)) && pins(),
      r.total ? (whole ? talks(all) : list(all, sort)) : h('div.nothing', h('p', shown === 'failed' ? 'Nothing failed in this period.' : shown === 'again' ? 'Nothing was read again in this period, as far as the servers say what comes from their caches.' : `No ${whole ? 'conversation' : 'request'}${filtersOn ? ' matches these filters' : ' in this period'}.`),
        h('.buttons', filtersOn && h('button', { type: 'button', onclick: clear }, 'Clear filters'), h('a.button', { href: '#/try' }, 'Try models'), h('a.button', { href: '#/machines' }, 'Machines'))),
      all.length < r.total && (!whole || most < 200) && h('.foot', h('button.plain', { disabled: loadingMore, onclick: loadMoreRequests }, loadingMore ? 'Reading more…' : `Show more (${count(r.total - all.length)} left)`))))
}

/** The columns that can be sorted say so in their heading. */
const sorts = { Read: 'in', Written: 'out', 'First token': 'first', Took: 'slow' }
function list(all, by) {
  const longest = Math.max(1, ...all.map((r) => r.ms))
  const at = (r, time = when(r.at)) => h('.trace-when', pinButton(r, null, time),
    h('button.link', { 'aria-label': `Open the request at ${time}`, onclick: (e) => { e.stopPropagation(); request(r) } }, time))
  return table(['When', 'Asked for', 'By', '#Read', '#Written', '#First token', '#Took'], all.map((r) => [
    at(r), went(r),
    h('div', r.client, (r.run || r.task) && h('span.small', ` ${[r.run, r.task].filter(Boolean).join(', ')}`)),
    h('div', count(r.in), r.again && h('.again', { title: againShort(r.again) }, `${count(r.again.tokens)} again`)), count(r.out), r.firstMs ? span(r.firstMs) : '–',
    h('span.duration', timingBar(r, longest), span(r.ms))]), '.blocks.request-list', (i) => request(all[i]),
    (t) => t === 'When' ? { on: !by, act: () => set({ sort: '' }) } : sorts[t] && { on: by === sorts[t], act: () => set({ sort: by === sorts[t] ? '' : sorts[t] }) })
}
const jobs = { embeddings: 'embeddings', rerank: 'ranking', speech: 'speech', transcription: 'transcription', translation: 'translation', image: 'a picture', 'image-edit': 'a picture' }
const went = (r) => h('.went', h('b', r.asked), r.model && r.model !== r.asked && [icon('to'), h('span', r.model)], r.machine && h('span.small', 'on ' + r.machine), r.job && h('span.small', `for ${jobs[r.job] || r.job}`), r.trial === 'new' && h('span.small', 'on trial'), r.error && h('span.why' + (r.status === 499 ? '.soft' : '.failing'), r.error), r.limit && r.by && h('button.link', { type: 'button', onclick: (e) => { e.stopPropagation(); openLimit(r.by, r.limit) } }, 'Change limit'))

/** What failed lately, on the first page. */
export const problems = () => state.problems.length > 0 && h('section', { 'aria-label': 'Recent problems' }, h('.over2', h('h2', 'Recent problems'), h('a.small', { href: '#/requests?failed=1' }, 'See all')),
  h('.panel.problems', state.problems.map((r) => h('button', { 'data-key': r.at + r.asked, onclick: () => request(r) }, h('span.soft', ago(r.at)), h('span', h('b', r.asked), r.machine && ` on ${r.machine}`), h('span.failing', r.error), h('span.soft', r.client)))))

/** sort(heading) says whether a column is the one the rows are sorted by, and sorts by it. */
export const table = (heads, rows, more = '', open, sort) => h('.scroll', { tabindex: 0, role: 'group', 'aria-label': heads[0] + ' table' }, h('table.list' + more, h('thead', h('tr', heads.map((t) => { const name = t.replace('#', ''), by = sort?.(name); return h('th' + (t[0] === '#' ? '.n' : ''), { scope: 'col', 'aria-sort': by?.on && 'descending' }, by ? h('button.sort', { onclick: by.act }, name, icon('open')) : name) }))),
  h('tbody', rows.map((r, n) => h('tr' + (open ? '.open' : ''), open ? { onclick: () => open(n) } : {}, r.map((c, i) => h('td' + (heads[i][0] === '#' ? '.n' : ''), { 'data-of': heads[i].replace('#', '') }, c)))))))

// One request ------------------------------------------------------------------------------------------------------------

export const outcome = (r) => r.status === 0 ? 'In progress' : r.status === 499 ? 'Cancelled' : r.error || r.status !== 200 ? 'Failed' : 'Answered'
const tones = { 'In progress': 'loading', Cancelled: 'off', Failed: 'failing', Answered: 'ready' }
const tone = (r) => tones[outcome(r)]
const generation = (r) => outcome(r) === 'Answered' && r.out >= 24 && r.firstMs > 0 && r.ms > r.firstMs ? (r.out - 1) * 1000 / (r.ms - r.firstMs) : null
export function speed(r) {
  const value = generation(r)
  return value ? rate(value) : ''
}

// FirstMs includes time spent before the final server. Attempts may overlap; don't add up path times.
const phaseNames = { routing: 'Before final server', waiting: 'Waiting for first token', writing: 'After first token', unsplit: 'No first-token timing' }
function phases(r) {
  const first = Math.min(r.ms, r.firstMs || r.ms), before = Math.min(first, r.before || 0)
  return [['routing', before], [r.firstMs ? 'waiting' : 'unsplit', first - before], ['writing', r.ms - first]].filter(([, ms]) => ms > 0)
}
export function timingKey(rows) {
  const present = new Set(rows.flatMap((r) => phases(r).map(([part]) => part)))
  return h('.legend.timing-key', Object.entries(phaseNames).map(([k, label]) => present.has(k) && h('span', h('i.' + k), label)))
}

export function timingBar(r, total, offset = 0) {
  return h('span.timing-bar', { 'aria-hidden': 'true' }, h('span', { style: { transform: `translateX(${offset / total * 100}%) scaleX(${r.ms / total})` } },
    phases(r).map(([part, ms]) => h('i.' + part, { style: { flex: String(ms) } }))))
}

const number = (n) => n.toLocaleString()
const millis = (ms) => number(ms) + ' ms'
const ratio = (n, total) => total > 0 && n != null ? 100 * n / total : null
const percent = (n) => n.toLocaleString(undefined, { maximumFractionDigits: 2 }) + '%'
const contextUsed = (r) => r.in > 0 ? r.in + r.out : null // cached input and reasoning are not additional tokens
const details = (items, extra = '') => {
  const shown = items.filter(([, value]) => value != null && value !== false && value !== '')
  return shown.length > 0 && h('dl.facts2' + extra, shown.map(([k, v]) => h('div', h('dt', k), h('dd', v))))
}

// Every server uses the request's clock, even when a second attempt started before the first ended.
const results = {
  answered: ['Answered', 'ready'], cancelled: ['Cancelled', 'soft'], superseded: ['Another server won', 'soft'],
  failed: ['Failed', 'failing'], interrupted: ['Interrupted', 'failing'], busy: ['Busy', 'busy'],
  retried: ['Retried', 'busy'], limited: ['Limited', 'busy'],
}
function attempt(r, a, i, scale) {
  const open = !r.status && a.endMs == null && !a.what
  const end = open ? r.ms : a.endMs ?? 0, elapsed = end - a.startMs
  const [result, color] = results[a.what] || (open ? ['In progress', 'loading'] : [a.what || 'Ended', 'soft'])
  const busy = a.slots > 0 ? `${number(a.busy)} of ${number(a.slots)} slots` : a.busy != null && plural(a.busy, 'request')
  return h('details.trace-hop', h('summary',
    h('span.trace-server', h('b', a.machine || a.model), a.machine && a.model && h('span.soft', a.model)),
    h('span.trace-outcome', h('span.' + color, result), h('span.soft', millis(elapsed))), icon('open'),
    h('span.trace-rail.' + color, { 'aria-hidden': 'true' }, h('i', { style: { left: `min(${100 * a.startMs / scale}%, 100% - 2px)`, width: `${100 * elapsed / scale}%` } }))),
    h('.trace-hop-info', h('p', `Attempt ${i + 1} started at ${millis(a.startMs)}${open ? '' : ` and ended at ${millis(end)}`}.`),
      details([['HTTP status', a.status > 0 && a.status], ['Busy at selection', busy], ['Server', a.cloud && 'Cloud']])))
}

function timeline(rows) {
  const pair = rows.length === 2, one = rows[0], active = !one.status
  const longest = pair ? Math.max(one.ms, rows[1].ms) : one.ms, scale = Math.max(1, longest)
  return h('.timing', h('.over2', h('h3', 'Timing'), !pair && h('strong', { title: millis(one.ms) }, span(one.ms), active ? ' so far' : ' total')),
    pair && timingKey(rows),
    longest > 0 && (pair || one.hops?.length > 0) && h('.trace-axis', { 'aria-hidden': 'true' }, h('span', '0 ms'), h('span', millis(longest))),
    rows.map((r, i) => h('.trace-line',
      pair && h('.over2', h('b', side(i), ' · ', r.asked), h('strong', millis(r.ms))),
      r.status > 0 && r.ms > 0 && timingBar(r, scale),
      r.hops?.length > 0 && h('.trace-attempts', h('h3', plural(r.hops.length, 'server attempt')), r.hops.map((a, j) => attempt(r, a, j, scale))))),
    !pair && !active && one.ms > 0 && h('dl.timing-parts', phases(one).map(([part, ms]) => h('div', h('dt', h('i.' + part), phaseNames[part]), h('dd', millis(ms))))),
    !pair && one.firstMs > 0 && h('p.small.soft', `First token at ${millis(one.firstMs)}`))
}

function volume(r) {
  const used = contextUsed(r), share = ratio(used, r.context), cached = ratio(r.cached, r.in)
  return h('.trace-volume',
    details([['Tokens read', r.in > 0 && number(r.in)], ['From cache', cached != null && `${number(r.cached)} (${percent(cached)})`],
      ['Tokens written', r.out > 0 && number(r.out)], ['Generation speed', speed(r)]], '.volume'),
    r.context > 0 && h('.trace-context', h('.over2', h('h3', 'Context window'),
      share == null ? `${number(r.context)} tokens` : `${number(used)} of ${number(r.context)} tokens (${percent(share)})`),
      share != null && meter(used, r.context)),
    r.about > 0 && h('p.small.soft', `About ${number(r.about)} additional tokens were estimated, not counted.`),
    r.again && h('p.busy', againLong(r)))
}

function route(r) {
  const steps = [h('li.origin', h('b', r.client), ' asked for ', h('b', r.asked), r.route && r.route !== r.asked && [' via ', h('b', r.route)]),
    ...(r.path || []).map((s) => h('li', h('b', s.model), s.machine && ` on ${s.machine}`, ` ${s.what}`, s.ms > 0 && !s.what.startsWith('said nothing') ? `, after ${span(s.ms)}` : '')),
    h('li.' + tone(r), r.model && [h('b', r.model), r.machine && ` on ${r.machine}`],
      r.error && h('p', r.error), r.trial === 'new' && !r.error && `, on trial for ${r.asked}`, r.queued && !r.error && '. The server was full, so the request may have waited.',
      !r.error && !r.model && outcome(r))]
  return h('.stack.route-trace', h('h3', 'Where it went'), r.why && h('p.soft', 'Auto chose ', h('b', r.why.split(': ')[0]), r.why.includes(': ') && ` because ${r.why.split(': ').slice(1).join(': ')}`, '.'),
    h('ol.way', steps))
}

const sent = (r) => r.effortSent || (r.effortRequested && 'not sent')
const observed = (r) => r.reasoning ? 'Observed' : (r.effortSent || r.effortRequested) && 'Not reported'
const calls = (r) => r.toolCalls != null ? number(r.toolCalls) : r.tools && 'Observed'
const cost = (r) => r.cloud || r.cost ? bill({ cost: r.cost, unpriced: !r.priced }) : ''

/** One request: where it went, and why. back leads to where it was opened from. */
export function request(r, back, label = 'Back to the conversation') {
  const active = r.status === 0, reopen = () => request(r, back, label)
  const facts = [['Agent', r.agent], ['Run', r.run], ['Task', r.task], ['For', jobs[r.job]],
    ['Left out', r.without?.length > 0 && `${listed(r.without, 9)}, which this model doesn’t take`], ['Cost', cost(r)]]
  const signals = [['Effort requested', r.effortRequested], ['Effort sent', sent(r)], ['Effort note', r.effortNote],
    ['Reasoning output', observed(r)], ['Reasoning tokens', r.reasoningTokens?.toLocaleString()],
    ['Tool calls', calls(r)], ['Of those, MCP calls', r.mcpCalls?.toLocaleString()]]
  sheet(() => pane({ title: r.asked, sub: [status(tone(r), outcome(r)), ` · ${when(r.at)}`, !active && ` · HTTP ${r.status}`],
    body: [active ? h('p.soft', 'Snapshot of a running request. Times are measured up to this point.') : actions(r, reopen),
      timeline([r]), route(r), !active && [volume(r), details(signals)], details(facts),
      r.traceId && h('.trace-id', h('span.soft', 'Trace ID'), h('code', r.traceId), h('button.plain.only', { 'aria-label': 'Copy trace ID', title: 'Copy trace ID', onclick: () => copy(r.traceId) }, icon('copy')))],
    foot: [h('button.main', { type: 'button', onclick: shut }, 'Done'), r.limit && r.by && h('button', { type: 'button', onclick: () => openLimit(r.by, r.limit) }, 'Change limit'), (back || r.talk) && h('button.plain', { type: 'button', onclick: back || (() => talk(r.talk)) }, back ? label : 'Its conversation')] }))
}

// Comparison stays in this signed-in tab. Keep the actual rows, not positions in a sorted or filtered page.
const pinned = []
export function clearComparison() { pinned.length = 0 }
const side = (i) => i ? 'B' : 'A'
const pinIndex = (r) => pinned.findIndex((p) => p.traceId || r.traceId ? p.traceId === r.traceId :
  p.at === r.at && p.asked === r.asked && p.client === r.client && p.model === r.model && p.machine === r.machine && p.ms === r.ms && p.status === r.status)

function pinButton(r, reopen, time) {
  const i = pinIndex(r), chosen = i >= 0
  const label = chosen ? `Unpin ${side(i)}` : pinned.length === 2 ? (reopen ? 'Replace B' : 'Set B') :
    pinned.length ? (reopen ? 'Compare with A' : 'Pin to compare with A') : 'Pin for comparison'
  return h('button.trace-pin', { type: 'button', 'aria-pressed': String(chosen), title: label,
    'aria-label': reopen ? label : `${label}: ${r.asked} for ${r.client} at ${time}`,
    onclick: (e) => {
      e.stopPropagation()
      if (chosen) pinned.splice(i, 1)
      else pinned[Math.min(pinned.length, 1)] = r
      page.render()
      if (pinned.length === 2) compare(reopen)
      else if (reopen) settle(e.currentTarget.parentElement, actions(r, reopen))
    } }, reopen ? label : chosen ? side(i) : pinned.length === 2 ? 'Set B' : 'Pin')
}

function actions(r, reopen) {
  return h('.buttons.trace-actions', pinButton(r, reopen),
    pinned.length === 2 && h('button', { type: 'button', onclick: () => compare(reopen) }, 'View comparison'),
    h('button', { type: 'button', onclick: () => copy(JSON.stringify(r, null, 2)) }, icon('copy'), 'Copy JSON'),
    pinned.length === 1 && h('span.small.soft', { role: 'status' }, pinIndex(r) === 0 ? 'Pinned as A. Choose another request to compare.' : `A: ${pinned[0].asked} at ${when(pinned[0].at)}`))
}

const focusList = () => (document.querySelector('.request-list .trace-pin') || $('search'))?.focus()

function pins() {
  return h('.trace-pins', { 'data-key': 'trace-pins' },
    h('p.small.soft', { role: 'status' }, !pinned.length ? 'Pin two requests to compare them.' :
      pinned.map((r, i) => h('span', h('b', side(i)), ` ${r.asked} at ${when(r.at)}`)), pinned.length === 1 && 'Pin another request to compare.'),
    pinned.length === 2 && h('button', { onclick: () => compare() }, 'View comparison'),
    pinned.length > 0 && h('button.plain', { onclick: () => { clearComparison(); page.render(); focusList() } }, 'Clear comparison'))
}

function comparison(rows) {
  const measures = [
    ['Total (ms)', r => r.ms], ['First token (ms)', r => r.firstMs || null],
    ['Before final server (ms)', r => r.model ? r.before || 0 : null],
    ['Wait at final server (ms)', r => r.firstMs > 0 ? r.firstMs - (r.before || 0) : null],
    ['After first token (ms)', r => r.firstMs > 0 ? r.ms - r.firstMs : null],
    ['Generation (tok/s)', generation], ['Attempts', r => r.hops?.length],
    ['Tokens read', r => r.in || null], ['From cache', r => r.in ? r.cached : null], ['Cache share (%)', r => ratio(r.cached, r.in)],
    ['Tokens written', r => r.out || null], ['Window (tokens)', r => r.context || null], ['Window used (%)', r => ratio(contextUsed(r), r.context)],
    ['Reasoning tokens', r => r.reasoningTokens], ['Tool calls', r => r.toolCalls], ['MCP calls', r => r.mcpCalls],
  ]
  const attributes = [['Client', r => r.client], ['Route', r => r.route], ['Model', r => r.model], ['Machine', r => r.machine],
    ['Reasoning output', observed], ['Effort requested', r => r.effortRequested], ['Effort sent', sent], ['Effort note', r => r.effortNote],
    ['Tool use', r => r.tools && r.toolCalls == null && 'Observed'], ['Cost', cost], ['Error', r => r.error]]
  return h('table.trace-values', { 'aria-label': 'Request comparison' },
    h('thead', h('tr', ['Measure', 'A', 'B', 'B − A'].map((name) => h('th', { scope: 'col' }, name)))),
    h('tbody', measures.map(([name, get]) => {
      const [a, b] = rows.map(get)
      if (a == null && b == null) return null
      const delta = a != null && b != null ? b - a : null
      return h('tr', h('th', { scope: 'row' }, name), [a, b, delta].map((n, i) => h('td', n == null ? '–' : (i === 2 && n > 0 ? '+' : '') + number(n))))
    })),
    h('tbody', attributes.map(([name, get]) => {
      const [a, b] = rows.map(get)
      return (a || b) && h('tr', h('th', { scope: 'row' }, name), h('td', a || '–'), h('td', b || '–'), h('td.soft', a && b && a !== b ? 'Changed' : '–'))
    })))
}

function compare(reopen) {
  const opener = document.activeElement
  const back = () => {
    if (reopen) { reopen(); document.querySelector('.trace-actions button').focus() }
    else { shut(); if (!opener.isConnected) focusList() }
  }
  const leave = (i) => {
    if (i == null) clearComparison()
    else pinned.splice(i, 1)
    page.render()
    back()
  }
  sheet(() => pane({ title: 'Compare requests', sub: 'Times start at each request. Differences show B minus A.',
    body: h('.trace-compare', h('.trace-sides', pinned.map((r, i) => h('div', h('h3', side(i), ' · ', r.asked),
      h('p.small.soft', when(r.at)), h('p', status(tone(r), outcome(r)), ` · HTTP ${r.status}`),
      h('button.link', { onclick: () => leave(i) }, `Unpin ${side(i)}`)))),
      timeline(pinned), comparison(pinned), h('p.small.soft', 'A dash means there is no value to compare. Percentage differences are in percentage points.')),
    foot: [h('button.main', { onclick: shut }, 'Done'), h('button', { onclick: () => leave() }, 'Clear comparison'),
      reopen && h('button.plain', { onclick: back }, 'Back to request')] }), { wide: true })
  $('says').tabIndex = -1
  $('says').focus()
}
