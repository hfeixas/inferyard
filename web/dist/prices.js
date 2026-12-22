// What cloud models cost: their owner fills it in, or has it looked up. Every figure in dollars comes from here.
import { api, count, dialog, h, icon, listed, money, page, pane, plural, sheet, state, toast } from './ui.js'

/** A price in a few words. */
export const cost = (p) => !p ? '' : p.read + p.written > 0 ? `${money(p.read)} in, ${money(p.written)} out` : p.each ? `${money(p.each)} each` : 'free'
/** What some requests cost, as far as it is known. */
export const bill = (r) => r.unpriced && !r.cost ? 'No price' : (r.unpriced ? 'over ' : '') + money(r.cost || 0)

const tokens = [['read', 'Read'], ['cached', 'From a cache'], ['saved', 'Into a cache'], ['written', 'Written']]
/** Which fields a kind of model has. Pictures and speech are paid for one by one. */
const fields = (kind) => kind === 'embedding' || kind === 'rerank' ? tokens.slice(0, 1) : ['image', 'speech', 'transcription'].includes(kind) ? [['each', 'Each request']] : tokens
const same = (a, b) => JSON.stringify(a || null) === JSON.stringify(b || null)

export async function prices() {
  let models
  try { ({ models } = await api('GET', '/prices')) } catch (e) { return toast(e.message) }
  const rows = models.map(line), used = rows.filter((r) => r.m.asked || r.m.names || r.m.own), rest = rows.filter((r) => !used.includes(r))
  const said = h('p.small.soft', { role: 'status' }), err = h('p.err', { role: 'alert' }), body = h('tbody'), more = h('button.plain', { type: 'button', onclick: () => show(true) }, icon('open'), `Show ${plural(rest.length, 'model')} that nothing uses yet`)
  const show = (all) => { body.replaceChildren(...(all ? rows : used).map((r) => r.el)); more.hidden = all || !rest.length }
  show(!used.length)
  const look = h('button', { type: 'button', onclick: async () => {
    look.disabled = true; said.textContent = 'Looking…'
    try {
      const { prices: found, from, missing } = await api('POST', '/prices/public'), filled = rows.filter((r) => found[r.m.id] && r.fill(found[r.m.id], from[r.m.id])), without = rows.filter((r) => !r.price() && !r.m.listed).length
      const some = (who) => filled.filter((r) => from[r.m.id].startsWith(who)).length, parts = [some('Azure') && `${some('Azure')} from Azure’s own list, for global use`, some('openrouter') && `${some('openrouter')} from openrouter.ai, which has what the makers ask`].filter(Boolean)
      show(filled.some((r) => rest.includes(r)) || !body.childElementCount)
      said.textContent = (filled.length ? `Filled in ${plural(filled.length, 'price')}: ${parts.join(', and ')}. Yours may differ, so check the ones you use, then save.` : 'Nothing new was found.') + (without ? ` ${plural(without, 'model')} still ${without === 1 ? 'has' : 'have'} none.` : '') + missing.map((m) => ` ${m}.`).join('')
    } catch (e) { said.textContent = e.message }
    look.disabled = false
  } }, icon('find'), 'Look up public prices')
  const save = async () => {
    err.textContent = ''
    const wrong = rows.map((r) => r.wrong()).find(Boolean)
    if (wrong) { show(true); err.textContent = wrong.says; return wrong.field.focus() }
    const changed = rows.filter((r) => !same(r.price(), r.m.own)), put = (of) => api('PUT', '/prices', { prices: Object.fromEntries(changed.map((r) => [r.m.id, of(r) || null])) })
    try { if (changed.length) await put((r) => r.price()); dialog.close(); await page.load(); page.render(); toast(changed.length ? 'Saved. It holds from the next request' : 'Nothing was changed', changed.length ? () => put((r) => r.m.own) : undefined) } catch (e) { err.textContent = e.message }
  }
  sheet(() => pane({ title: 'What cloud models cost', sub: 'In dollars, for a million tokens. A request is counted at the price that holds when it is made.', save,
    body: rows.length ? [h('.looks', look, said), h('table.prices', h('thead', h('tr', h('td'), tokens.map(([, t]) => h('th', { scope: 'col' }, t)))), body), more] : h('p', 'No cloud is in use, so nothing costs anything. When an agent finds a way to one, it shows up on Models.'),
    foot: rows.length > 0 && [err, h('button.main', { type: 'submit' }, 'Save'), h('button', { type: 'button', onclick: () => dialog.close() }, 'Cancel')] }), { wide: true })
}

/** One model's price. What its cloud lists shows where nothing is written. */
function line(m) {
  let kept = m.own // with what has no field: other rates for long prompts
  const names = fields(m.kind), start = m.own || {}
  const inputs = Object.fromEntries(names.map(([k, t]) => [k, h('input', { inputmode: 'decimal', autocomplete: 'off', spellcheck: 'false', 'aria-label': `${m.id}, ${t}`, placeholder: m.listed?.[k] ?? (k === 'cached' || k === 'saved' ? 'as read' : ''), value: start[k] ?? '' })]))
  const long = h('span'), source = h('span')
  const extra = () => long.replaceChildren(...(kept?.long ? [h('small', `Above ${count(kept.above)} tokens: ${cost(kept.long)} `, h('button.link', { type: 'button', 'aria-label': `Leave out other rates for long prompts to ${m.id}`, onclick: () => { const { above, long, ...plain } = kept; kept = plain; extra() } }, 'Leave out'))] : []))
  extra()
  const text = (k) => inputs[k].value.trim().replace(/^\$/, ''), empty = () => names.every(([k]) => !text(k))
  const price = () => {
    if (empty()) return undefined
    const p = { read: 0, written: 0, ...(kept?.long && { above: kept.above, long: kept.long }), ...(kept?.each && { each: kept.each }) }
    for (const [k] of names) if (text(k)) p[k] = +text(k)
    // In the order the gateway writes them, so that nothing seems changed.
    return Object.fromEntries(['read', 'cached', 'saved', 'written', 'each', 'above', 'long'].filter((k) => p[k] !== undefined && !(k === 'each' && !p[k])).map((k) => [k, p[k]]))
  }
  const about = [m.names && `Used by ${listed([...new Set(m.names)])}`, m.asked && `asked ${plural(m.asked, 'time')} this month`, !m.here && 'not there now', m.listed && `its cloud says ${cost(m.listed)}`].filter(Boolean).join(', ')
  return { m, price,
    fill(p, from) { if (!empty() || m.listed) return false; kept = p; source.replaceChildren(h('small', from.startsWith('Azure') ? `From Azure’s list${from.slice(5)}` : `From ${from}`)); for (const [k] of names) inputs[k].value = p[k] ?? ''; extra(); return !empty() },
    wrong() {
      for (const [k, t] of names) if (text(k) && !(+text(k) >= 0 && +text(k) <= 1e5)) return { field: inputs[k], says: `${m.id}: write what “${t}” costs as a number, such as 2 or 0.25.` }
      if (names.length > 1 && !empty()) for (const k of ['read', 'written']) if (!text(k)) return { field: inputs[k], says: `${m.id}: say what both reading and writing cost. Write 0 if it is free.` }
    },
    el: h('tr', h('th', { scope: 'row' }, m.id, about && h('small', about.replace(/^./, (c) => c.toUpperCase())), source, long), names.map(([k, t]) => h('td', { 'data-of': t }, inputs[k])), names.length < 4 && h('td.rest', { colspan: 4 - names.length }, names[0][0] === 'each' ? 'for each request' : '')) }
}

/** What there is to pay for, and how much of it has a price. */
export function priceNote() {
  const all = state.clouds, none = all.filter((x) => !x.price).length
  if (!all.length) return null
  const held = [state.board.all, state.board.each, ...state.board.keys].some((r) => r.money > 0 || r.month > 0)
  return h('section.panel.apart2', { 'aria-label': 'Prices' }, h('div', h('h2', 'What cloud models cost'), h('p.soft', none === all.length ? `None of the ${all.length} has a price yet, so what is spent can’t be shown.` : none ? `${all.length - none} of ${all.length} have a price.` : `All ${all.length} have a price.`,
    held && none ? ' The others aren’t used, as there is a limit in dollars.' : '')), h('button', { onclick: prices }, 'Set prices'))
}
