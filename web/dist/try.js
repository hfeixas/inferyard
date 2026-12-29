// Try: ask up to four models the same thing, side by side, and put the better one behind a name. What is asked stays in this page.
import { demo, $, copy, COSTS, count, h, icon, live, money, page, plural, rate, span, state, status, toast } from './ui.js'
import { bill } from './prices.js'
import { menu } from './menu.js'
import { how, mac, room, useFor } from './models.js'
import { triable, trialOf } from './trial.js'
import { limitForModel } from './limits.js'

const MOST = 4, STORE = 'inferyard-try-v1'
const t = { prompt: '', system: '', most: 4000, picks: null, cards: new Map(), run: null }
const examples = [['Code', 'Write a Go function that reverses a string, emoji included.'], ['Reasoning', 'A bat and a ball cost $1.10 together. The bat costs $1 more than the ball. What does the ball cost, and why do many people get it wrong?'], ['Writing', 'Explain to a new colleague in four sentences why we test before we ship.']]
function saveTry() { if (demo) return; try { sessionStorage.setItem(STORE, JSON.stringify({ prompt: t.prompt, system: t.system, most: t.most, picks: t.picks, cards: [...t.cards] })) } catch { /* private storage: the page still works */ } }
try {
  const got = !demo && JSON.parse(sessionStorage.getItem(STORE) || 'null')
  if (got && typeof got === 'object') {
    if (typeof got.prompt === 'string') t.prompt = got.prompt
    if (typeof got.system === 'string') t.system = got.system
    if (typeof got.most === 'number') t.most = got.most
    if (Array.isArray(got.picks)) t.picks = got.picks.filter((x) => typeof x === 'string')
    if (Array.isArray(got.cards)) t.cards = new Map(got.cards.filter((x) => Array.isArray(x) && typeof x[0] === 'string').map(([k, c]) => [k, c && ['waits', 'asked', 'thinks', 'writes'].includes(c.is) ? { ...c, is: 'stopped', why: 'The page was reloaded while this answer was running.' } : c]))
  }
} catch { /* ignore a broken save */ }
const same = (a, b) => a.toLowerCase() === b.toLowerCase()
const usedUp = (p) => !!p && !p.cloud && (how(p) === 'spent' || !!p.x?.spent)
const whySpent = (p) => p?.x?.spent || `${p?.id || 'This model'} has used its tokens for today.`
const limitAction = (p) => p && h('button.link', { type: 'button', onclick: () => limitForModel(p.id, p.m?.id) }, 'Change limit')

/** What can be picked, by "machine/model": every chat model on a machine, and those of the clouds in use. */
function pickable() {
  const all = new Map()
  for (const { m, s, x } of live()) if (x.kind === 'chat' && !s.cloud) { const to = `${m.name}/${x.id}`; if (!all.has(to)) all.set(to, { to, id: x.id, on: m.name, lane: m.id, m, s, x }) }
  for (const x of state.clouds) if (x.kind === 'chat') { const to = `${x.machine}/${x.id}`; if (!all.has(to)) all.set(to, { to, id: x.id, on: x.machine, lane: to, cloud: x }) } // a cloud's models don't slow each other down
  return all
}

/** Picks to begin with: the models behind your names, or whatever runs. Never a cloud, which may cost money. */
function begin(all, ...first) {
  const every = [...all.values()].filter((p) => !p.cloud && p.x.loaded)
  const own = every.filter((p) => !['resting', 'spent'].includes(how(p)))
  const named = own.filter((p) => state.aliases.some((a) => a.model === p.id && a.place === p.s.place)), out = first.filter((to) => all.has(to))
  for (const p of [...named, ...own]) if (out.length < 2 && !out.some((to) => same(all.get(to).id, p.id))) out.push(p.to)
  if (!out.length) for (const p of every) if (out.length < 2 && !out.some((to) => same(all.get(to).id, p.id))) out.push(p.to)
  return out
}

export function compare() {
  const all = pickable(), wish = new URLSearchParams(location.hash.split('?')[1] || '').getAll('with')
  if (wish.length) { history.replaceState(null, '', '#/try'); if (!t.run) { t.picks = begin(all, ...wish); t.cards.clear(); saveTry() } }
  if (!t.picks?.length && all.size) { t.picks = begin(all); saveTry() }
  const picks = t.picks || [], done = picks.map((to) => t.cards.get(to)).filter((c) => c?.is === 'done')
  const spent = picks.map((to) => all.get(to)).filter(usedUp), ready = picks.filter((to) => !usedUp(all.get(to)))
  return h('div.try', h('.head', h('div', h('h1', 'Try'), h('p', 'Ask up to four models the same thing, then put the better one behind a name or on trial. Your question and answers stay in this browser tab.'))),
    spent.length > 0 && h('section.panel.used-up', { role: 'status', 'aria-label': 'Models used up today' }, h('h2', `${plural(spent.length, 'model')} ${spent.length === 1 ? 'is' : 'are'} used up today`),
      spent.map((p) => h('.used-row', h('span', h('b', p.id), ` on ${p.on}`), h('span.small.soft', whySpent(p)), limitAction(p)))),
    h('form.panel.asker', { onsubmit: (e) => { e.preventDefault(); if (!t.run) ask(); else if (performance.now() - t.began > 500) t.run.abort() } },
      h('label', { for: 'prompt' }, 'Your question'),
      h('textarea', { id: 'prompt', rows: 3, placeholder: `Something you would really ask. ${mac ? '⌘' : 'Ctrl'} Enter sends it.`, oninput: (e) => { t.prompt = e.target.value; saveTry(); page.render() }, onkeydown: (e) => { if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) { e.preventDefault(); ask() } } }, t.prompt),
      (!t.prompt || demo) && h('.chips', { role: 'group', 'aria-label': 'Examples' }, examples.map(([name, text]) => h('button', { type: 'button', title: text, disabled: demo && !!t.run, onclick: () => { $('prompt').value = t.prompt = text; saveTry(); page.render(); $('prompt').focus() } }, name))),
      h('.buttons', h('button.main', { type: 'submit', disabled: !t.run && (!t.prompt.trim() || !ready.length) }, t.run ? 'Stop' : ready.length > 1 ? `Ask ${ready.length} models` : ready.length ? 'Ask' : 'All used up'), // one button, so that it keeps the focus
        h('button', { type: 'button', disabled: !!t.run || picks.length >= MOST, onclick: (e) => add(e.currentTarget, all) }, icon('plus'), 'Add a model'),
        !t.run && (t.prompt || t.cards.size > 0) && h('button.plain', { type: 'button', onclick: clearTry }, 'Clear'),
        h('p.small.soft', bound(ready.map((to) => all.get(to))))),
      !demo && h('details.more', h('summary', 'Instructions and length'), h('.stack',
        h('label', 'Instructions for the model', h('textarea', { rows: 2, placeholder: 'None', oninput: (e) => { t.system = e.target.value; saveTry() } }, t.system)),
        h('label.short', 'Longest answer', h('select', { onchange: (e) => { t.most = +e.target.value; saveTry(); page.render() } }, [[1000, '1,000 tokens'], [4000, '4,000 tokens'], [16000, '16,000 tokens'], [0, 'As long as it likes']].map(([n, text]) => h('option', { value: n, selected: n === t.most }, text))))))),
    h('p.sr', { role: 'status' }, done.length > 0 && `${done.length} of ${plural(picks.length, 'model')} answered`),
    picks.length ? h('section.answers', { 'aria-label': 'Answers' }, picks.map((to) => card(to, all.get(to), done))) : h('div.nothing', h('p', all.size ? 'Only cloud models can answer now, and they may cost money. Add the ones you want to ask.' : 'No chat model is running now.'),
      h('.buttons', h('a.button', { href: '#/machines' }, 'Machines'), all.size ? h('button', { type: 'button', onclick: (e) => add(e.currentTarget, all) }, icon('plus'), 'Add a model') : h('a.button', { href: '#/' }, 'Models'))))
}

/** What asking will cost at most, said before it is done. */
function bound(picks) {
  const paid = picks.filter((p) => p?.cloud)
  if (!paid.length) return ''
  const priced = paid.filter((p) => p.cloud.price), sum = priced.reduce((n, p) => n + ((t.prompt.length + t.system.length) / 2 * p.cloud.price.read + t.most * p.cloud.price.written) / 1e6, 0)
  if (priced.length < paid.length) return `Costs money at ${paid.length > 1 ? 'the clouds' : 'the cloud'}. How much isn’t known: set prices on the Limits page.`
  return t.most ? `Costs at most ${money(sum)}` : 'Costs money at the cloud, however long the answer gets'
}

const add = (from, all) => menu(from, 'Add a model', { placeholder: 'Find a model', items: () => {
  const has = (p) => t.picks?.includes(p.to), many = state.clouds.length > 80
  return [...all.values()].sort((a, b) => !!a.cloud - !!b.cloud || a.on.localeCompare(b.on) || (a.x && b.x ? b.x.loaded - a.x.loaded : 0) || a.id.localeCompare(b.id, undefined, { numeric: true })).map((p) => ({
    group: p.cloud ? COSTS : p.on, id: p.to, text: p.id, find: p.on, quiet: p.cloud && many, still: has(p), act: () => { if (!has(p)) t.picks = [...(t.picks || []), p.to]; saveTry(); page.render() },
    note: p.cloud ? '' : [p.x.loaded ? '' : 'Loads when asked for', p.x.speed.write > 0 && rate(p.x.speed.write), p.x.context && `${room(p.x.context)} context`].filter(Boolean).join(', '),
    end: has(p) ? h('span.state.off', icon('check'), 'Picked') : p.cloud || !p.x.loaded ? null : status(how(p)) }))
} })

// Asking -----------------------------------------------------------------------------------------------------------------

let drawing
/** Drawn a few times a second while answers come in, and not at all while another page is open. */
const draw = () => { drawing ||= setTimeout(() => { drawing = 0; if (location.hash.startsWith('#/try')) page.render() }, 90) }

function clearTry() {
  if (t.run || (!t.prompt && !t.cards.size)) return
  const wasPrompt = t.prompt, wasCards = new Map(t.cards)
  t.prompt = ''
  t.cards.clear()
  if ($('prompt')) $('prompt').value = ''
  saveTry()
  page.render()
  $('prompt')?.focus()
  toast('Cleared', () => {
    t.prompt = wasPrompt
    t.cards = wasCards
    if ($('prompt')) $('prompt').value = wasPrompt
    saveTry()
    page.render()
  })
}

async function retryOne(to) {
  if (t.run || !t.prompt.trim()) return
  const all = pickable(), p = all.get(to)
  if (usedUp(p)) return
  const run = t.run = new AbortController()
  const cardState = { is: 'waits', text: '', thought: '' }
  t.cards.set(to, cardState)
  t.began = performance.now()
  saveTry()
  const clock = setInterval(draw, 100)
  page.render()
  await one(to, cardState, p, run.signal)
  clearInterval(clock); t.run = null; saveTry(); page.render()
}

async function ask() {
  if (t.run || !t.prompt.trim() || !t.picks?.length) return
  const all = pickable(), asked = t.picks.filter((to) => !usedUp(all.get(to)))
  if (!asked.length) return
  const run = t.run = new AbortController(), lanes = new Map()
  t.cards = new Map(t.picks.map((to) => [to, usedUp(all.get(to)) ? { is: 'spent', why: whySpent(all.get(to)) } : { is: 'waits', text: '', thought: '' }]))
  for (const to of asked) { const lane = all.get(to)?.lane || to; lanes.set(lane, [...(lanes.get(lane) || []), to]) }
  t.began = performance.now()
  saveTry()
  const clock = setInterval(draw, 100)
  page.render()
  // Two models on one machine take turns, or each would make the other look slow.
  await Promise.all([...lanes.values()].map(async (tos) => { for (const to of tos) await one(to, t.cards.get(to), all.get(to), run.signal) }))
  clearInterval(clock); t.run = null; saveTry(); page.render()
}

async function one(to, c, p, signal) {
  const others = p?.m ? p.m.servers.reduce((n, s) => n + (s.load?.running || 0), 0) : 0
  Object.assign(c, { is: 'asked', at: performance.now(), others })
  const since = () => Math.round(performance.now() - c.at)
  try {
    if (demo) {
      const result = await page.simulation.compare(to, t.prompt, signal, (text) => { c.text = text; c.is = 'writes' })
      Object.assign(c, result, { is: 'done' })
      return
    }
    const res = await fetch('/api/try', { method: 'POST', signal, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ model: to, stream: true, stream_options: { include_usage: true }, ...(t.most ? { max_tokens: t.most } : {}),
      messages: [...(t.system.trim() ? [{ role: 'system', content: t.system }] : []), { role: 'user', content: t.prompt }] }) })
    if (res.status === 401) { page.door(); throw new Error('Signed out') }
    if (!res.ok) { const said = await res.text(); let why; try { why = JSON.parse(said).error.message } catch { why = said } throw new Error(why || `It answered with ${res.status}.`) }
    c.key = res.headers.get('X-Inferyard-At')
    if (early.has(c.key)) tried(early.get(c.key))
    const lines = res.body.pipeThrough(new TextDecoderStream()).getReader()
    for (let rest = ''; ;) {
      const { done, value } = await lines.read()
      if (done) break
      const got = (rest + value).split('\n'); rest = got.pop()
      for (const line of got) {
        if (!line.startsWith('data:') || line.includes('[DONE]')) continue
        const d = JSON.parse(line.slice(5))
        if (d.error) throw new Error(d.error.message || 'It stopped in the middle.')
        const x = d.choices?.[0], thought = x?.delta?.reasoning_content || x?.delta?.reasoning || '', text = x?.delta?.content || ''
        if (thought || text) c.first ||= since()
        if (text) c.thoughtMs ||= c.thought ? since() - c.first : 0
        c.thought += thought; c.text += text
        if (x?.finish_reason) c.end = x.finish_reason
        if (d.usage) Object.assign(c, { in: d.usage.prompt_tokens, out: d.usage.completion_tokens })
      }
      c.is = c.text ? 'writes' : c.thought ? 'thinks' : c.is
    }
    c.ms ||= since(); c.is = 'done'; saveTry()
  } catch (e) { c.ms ||= since(); c.is = signal.aborted ? 'stopped' : 'failed'; c.why = e.message; saveTry() }
}

const early = new Map()
/** The gateway's own figures for a request, once it is over. They take the place of those measured here. */
export function tried(r) {
  if (r.key !== 'try') return
  for (const c of t.cards.values()) if (c.key === r.at) { Object.assign(c, { r, first: r.firstMs || c.first, ms: r.ms || c.ms, in: r.in || c.in, out: r.out || c.out }); saveTry(); return draw() }
  early.set(r.at, r); if (early.size > 20) early.delete(early.keys().next().value)
}

// One answer -------------------------------------------------------------------------------------------------------------

const speed = (c) => c.out >= 24 && c.first && c.ms > c.first ? (c.out - 1) * 1000 / (c.ms - c.first) : 0
const best = (all, c, of, sign) => all.length > 1 && of(c) > 0 && all.every((o) => o === c || !of(o) || sign * of(c) > sign * of(o))

function card(to, p, done) {
  const c = t.cards.get(to) || (usedUp(p) ? { is: 'spent', why: whySpent(p) } : undefined), id = p?.id || to.slice(to.indexOf('/') + 1), on = p?.on || to.slice(0, to.indexOf('/')), over = c && ['done', 'failed', 'stopped', 'spent'].includes(c.is)
  const says = { waits: ['off', `Waits for ${on}`], asked: ['busy', c && c.at ? `Waiting ${span(Math.round((performance.now() - c.at) / 100) * 100)}` : 'Waiting'], thinks: ['busy', 'Thinking'], writes: ['busy', 'Writing'], done: ['ready', 'Done'], failed: ['failing', 'Failed'], stopped: ['off', 'Stopped'], spent: ['spent', 'Used up today'] }[c?.is]
  const facts = c?.is === 'done' && [['First word', c.first && span(c.first), best(done, c, (o) => o.first, -1) && 'soonest'], ['Speed', speed(c) > 0 && rate(speed(c)), best(done, c, speed, 1) && 'fastest'],
    ['Wrote', c.out > 0 && count(c.out), c.out > 0 && 'tokens'], ['Took', span(c.ms)], ...(p?.cloud ? [['Cost', c.r ? bill({ cost: c.r.cost, unpriced: !c.r.priced }) : '']] : [])]
  return h('article.panel.answer', { 'data-key': to, 'aria-label': `${id} on ${on}`, 'aria-busy': c && !over ? 'true' : false },
    h('header', h('div', h('h2', id), h('p.small.soft', `on ${on}`, p?.cloud && ', a cloud', !p && ', not running now')), says && status(...says),
      !t.run && h('button.plain.only', { type: 'button', 'aria-label': `Take ${id} on ${on} away`, onclick: () => { t.picks = t.picks.filter((x) => x !== to); t.cards.delete(to); saveTry(); page.render() } }, icon('close'))),
    facts && h('dl.marks', facts.filter(([, v]) => v).map(([k, v, note]) => h('div', h('dt', k), h('dd', v, note && ' ', note && h('small' + (note === 'tokens' ? '' : '.best'), note))))),
    c?.is === 'done' && c.others > 0 && h('p.small.soft.pad', `${plural(c.others, 'other request')} ran on ${on} when it was asked, so it may be faster than this.`),
    c?.thought && h('details.thought', h('summary', c.thoughtMs || over ? `Thought${c.thoughtMs ? ` for ${span(c.thoughtMs)}` : ''}` : 'Thinking'), h('p', c.thought)),
    c?.is === 'spent' && h('p.pad.failing', c.why, ' ', limitAction(p)),
    c?.is === 'failed' && h('p.pad.failing', c.why, /\b(used|spent|limit|quota|tokens)\b/i.test(c.why || '') && [' ', limitAction(p)]),
    c?.text ? h('.said', written(c.text)) : !c ? h('p.pad.soft', 'Its answer comes here.') : c.is === 'done' && h('p.pad.soft', c.end === 'length' ? 'It used up its length before it said anything.' : 'It said nothing.'),
    c?.text && c.end === 'length' && h('p.pad.small.busy', 'Cut off at the longest answer you allow.'),
    over && (c.text || c.is === 'done' || (!t.run && t.prompt.trim() && (c.is === 'failed' || c.is === 'stopped') && !usedUp(p))) && h('footer',
      c.text && h('button', { type: 'button', onclick: () => copy(c.text) }, icon('copy'), 'Copy'),
      !t.run && t.prompt.trim() && (c.is === 'failed' || c.is === 'stopped') && !usedUp(p) && h('button', { type: 'button', 'aria-label': `Retry ${id} on ${on}`, onclick: () => retryOne(to) }, icon('restart'), 'Retry'),
      c.is === 'done' && [h('button', { type: 'button', 'aria-label': `Use for… ${id}`, onclick: (e) => useFor(e.currentTarget, id) }, 'Use for…'),
        triable(id).length > 0 && h('button', { type: 'button', 'aria-label': `Trial for… ${id}`, title: 'Give it a share of a name’s real conversations', onclick: (e) => trialOf(e.currentTarget, id) }, 'Trial for…')]))
}

/** An answer with its code set apart. It stays text: nothing a model writes becomes part of the page. */
const written = (text) => text.split(/^ *```/m).map((part, i) => i % 2 ? h('pre', { tabindex: 0, role: 'group', 'aria-label': 'Code' }, part.replace(/^[^\n]*\n?/, '').trimEnd())
  : part.trim() && h('p', part.trim().split(/(\*\*[^*\n]+\*\*|`[^`\n]+`)/).map((x, n) => n % 2 ? x[0] === '`' ? h('code', x.slice(1, -1)) : h('b', x.slice(2, -2)) : x)))
