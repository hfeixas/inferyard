// Conversations: the many requests of one task as one row, which opens to its turns.
import { api, count, h, icon, listed, page, pane, plural, sheet, shut, span, state } from './ui.js'
import { clock, request, table, when } from './requests.js'
import { bill } from './prices.js'

const part = (r) => (r.in ? Math.round(r.cached / r.in * 100) : 0)
const lasted = (t) => { const ms = new Date(t.last) - new Date(t.at); return ms < 60000 ? span(Math.max(0, ms)) : ms < 36e5 ? `${Math.round(ms / 60000)} min` : `${+(ms / 36e5).toFixed(1)} h` }
const labels = (t) => [t.run, t.task].filter(Boolean).join(', ')

/** What a request read once more though a server had it in its cache: shortly for a list, and in full. */
const changed = { tools: 'its list of tools', instructions: 'its instructions' }
export const againShort = ({ why, what }) => ({ changed: `${changed[what] || what.replace(/ of .*/, '')} changed`, moved: 'another model or machine', gone: 'no longer in the cache' })[why]
export function againLong(r) {
  const { why, what, after } = r.again, ago = after < 90 ? plural(after || 0, 'second') : after < 5400 ? plural(Math.round(after / 60), 'minute') : plural(Math.round(after / 3600), 'hour')
  return `Read about ${count(r.again.tokens)} tokens again. ` + ({
    changed: `${r.client} changed ${changed[what] || `${what}, which it had sent before`}. A cache only holds up to the first change.`,
    moved: `They were in the cache of ${what}, and this request went to ${r.model} on ${r.machine}.`,
    gone: `${r.machine} had read them ${ago} before, but no longer had them in its cache.` })[why]
}

const paid = (all) => all.some((t) => t.cost || t.unpriced)
export const talks = (all) => table(['When', 'By', 'Asked for', '#Requests', '#Read', '#Written', ...(paid(all) ? ['#Cost'] : []), '#Lasted'], all.map((t) => [
  h('button.link', { 'aria-label': `Open the conversation of ${t.client} at ${when(t.last)}`, onclick: (e) => { e.stopPropagation(); talk(t.id) } }, when(t.last)),
  h('div', t.client, labels(t) && h('span.small', ' ' + labels(t))),
  h('.went', h('b', listed(t.names, 2)), t.models.join() !== t.names.join() && t.models.length > 0 && [icon('to'), h('span', listed(t.models, 2))], t.trials && h('span.small', 'on trial'), t.failed > 0 && h('span.small.failing', `${count(t.failed)} failed`)),
  count(t.requests), h('div', count(t.in), t.cached > 0 && h('span.small', ` ${part(t)}% cached`), t.again > 0 && h('.again', `${count(t.again)} read again`)), count(t.out), ...(paid(all) ? [t.cost || t.unpriced ? bill(t) : '–'] : []), h('div', lasted(t))]), '.blocks', (i) => talk(all[i].id))

let open = null // the conversation in the panel: its id, and its requests from the first to the last
async function read(id) {
  const got = await api('GET', `/requests?limit=200&conversation=${id}`)
  return { id, total: got.total, turns: got.requests.reverse() }
}
export async function talk(id) {
  try { open = await read(id) } catch { return }
  if (open.turns.length) sheet(draw, { live: true, wide: true })
}
/** A request has just ended. If it belongs to the conversation in the panel, it is added there. */
export async function heard(r) {
  if (!open || r.talk !== open.id || !document.querySelector('.turns')) return
  try { const now = await read(open.id); if (now.id === open.id) { open = now; page.render() } } catch { /* the next one will do */ }
}

function draw() {
  const { turns, total } = open, one = turns.at(-1), sum = (k) => turns.reduce((n, r) => n + (r[k] || 0), 0)
  const most = Math.max(...turns.map((r) => r.ms), 1), models = new Set(turns.map((r) => r.model).filter(Boolean)), failed = turns.filter((r) => r.error && r.status !== 499).length
  const all = { in: sum('in'), cached: sum('cached'), at: turns[0].at, last: +new Date(one.at) + one.ms }
  const lost = turns.filter((r) => r.again), again = lost.reduce((n, r) => n + r.again.tokens, 0)
  const cost = { cost: sum('cost'), unpriced: turns.filter((r) => r.cloud && !r.priced).length }
  const facts = [['Read', `${count(all.in)} tokens${all.cached ? `, ${part(all)}% from a cache` : ''}`], ['Read again', again ? `${count(again)} tokens, in ${plural(lost.length, 'request')}` : ''], ['Wrote', `${count(sum('out'))} tokens`], ['Waited for first tokens', span(sum('firstMs'))], ['Models worked', span(sum('ms'))], ['Cost', cost.cost || cost.unpriced ? bill(cost) : ''], ['Failed', failed || '']]
  return pane({ title: [one.client, labels(one)].filter(Boolean).join(', '), sub: `${plural(total, 'request')} over ${lasted(all)}, answered by ${listed([...models], 3) || 'nobody'}`,
    body: [h('dl.facts2', facts.filter(([, v]) => v).map(([k, v]) => h('div', h('dt', k), h('dd', v)))),
      h('.stack', h('.over2', h('h3', total > turns.length ? `The latest ${turns.length} requests` : 'Every request'), h('.legend', h('span', h('i.kept'), 'Until the first token'), h('span', h('i'), 'Writing'))),
        h('ol.turns', turns.map((r) => h('li', { 'data-key': r.at + r.asked + r.ms }, h('button', { type: 'button', onclick: () => request(r, () => talk(open.id)) },
          h('span.soft', clock(r.at)),
          h('span.bar', { 'aria-hidden': 'true' }, h('i.kept', { style: { width: (r.firstMs || r.ms) / most * 100 + '%' } }), r.firstMs > 0 && r.ms > r.firstMs && h('i', { style: { width: (r.ms - r.firstMs) / most * 100 + '%' } })),
          h('span.n', span(r.ms)),
          r.error ? h('span.what' + (r.status === 499 ? '.soft' : '.failing'), r.error) : h('span.what.soft', [`read ${count(r.in)}${r.cached ? `, ${part(r)}% cached` : ''}`, `wrote ${count(r.out)}`, r.tools && 'used a tool', models.size > 1 && r.model].filter(Boolean).join(' · '), r.again && h('span.busy', ` · ${count(r.again.tokens)} read again: ${againShort(r.again)}`)))))))],
    foot: h('button.main', { type: 'button', onclick: shut }, 'Done') })
}
