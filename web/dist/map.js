// The lines from each name to the models behind it, and switching one by dragging its end to another model.
import { answers, inCloud, isAuto, page, state } from './ui.js'

const NS = 'http://www.w3.org/2000/svg'
const shape = (tag, attrs) => { const e = document.createElementNS(NS, tag); for (const k in attrs) e.setAttribute(k, attrs[k]); return e }
/** A name keeps its colour while others come and go behind it. */
export const colour = (name) => { const i = state.aliases.findIndex((a) => a.name === name); return i < 0 ? 'var(--ink)' : i < 8 ? `var(--l${i + 1})` : 'var(--soft)' }

/** The models a name leads to: first is where it goes now, and now is how many of its requests are there at this moment. */
function ends(cards, name) {
  const out = new Map(), a = state.aliases.find((x) => x.name === name), left = { ...(a ? a.now : state.autoNow) }
  const put = (key, first) => {
    const to = cards.find((e) => e.dataset.model === key || (e.dataset.model.startsWith('cloud ') && key.startsWith(e.dataset.model.slice(6) + ' ')))
    if (!to) return
    const was = out.get(to) || { first: false, now: 0 }
    out.set(to, { first: was.first || first, now: was.now + (left[key] || 0) }); delete left[key]
  }
  for (const [i, t] of (a?.targets || []).entries()) {
    if (isAuto(t)) continue
    const all = answers(t), away = inCloud(t)
    for (const l of all) put(l.id, i === a.choice)
    if (!all.length && away) put(`${i === a.choice ? a.place : away.place} ${t}`, i === a.choice)
  }
  if (a?.trial) { const all = answers(a.trial.model), away = inCloud(a.trial.model); all.length ? all.forEach((l) => put(l.id, false)) : away && put(`${away.place} ${a.trial.model}`, false) }
  for (const key in left) put(key, false) // chosen by auto, or still answering after the name was switched
  return out
}

/** Draws every line. Each name has a lane for the model that answers and one for the rest, ordered so that few cross. */
export function lines() {
  const map = document.querySelector('.map'), box = map?.getBoundingClientRect(), was = map?.querySelector('svg.lines'), style = map && getComputedStyle(map)
  if (!box?.width || !style || style.display !== 'grid') return was?.remove()
  const stacked = style.gridTemplateColumns.trim().split(/\s+/).filter(Boolean).length === 2
  const svg = shape('svg', { class: 'apart lines', 'aria-hidden': 'true' }), cards = [...map.querySelectorAll('[data-model]')].filter((e) => e.offsetHeight)
  const middle = (e) => { const r = e.getBoundingClientRect(); return r.top - box.top + r.height / 2 }
  const plan = [], lanes = [], arrive = new Map()
  for (const card of map.querySelectorAll('[data-alias]')) {
    const name = card.dataset.alias, x1 = card.getBoundingClientRect().right - box.left, all = [...ends(cards, name)], from = middle(card.querySelector('.swap') || card)
    for (const main of [true, false]) {
      const mine = all.filter(([, e]) => e.first === main).map(([to, e]) => ({ name, to, x1, y1: from + (main || name === 'auto' ? 0 : 30), main, now: e.now, y2: middle(to) }))
      if (!mine.length) continue
      const lane = { y1: mine[0].y1, down: mine.reduce((n, p) => n + p.y2 - p.y1, 0) > 0 }
      lanes.push(lane)
      for (const p of mine) { p.lane = lane; plan.push(p); arrive.has(p.to) ? arrive.get(p.to).push(p) : arrive.set(p.to, [p]) }
    }
    if (name !== 'auto' && !all.some(([, e]) => e.first) && !isAuto(state.aliases.find((a) => a.name === name)?.targets[0] || '')) {
      const d = stacked ? `M${x1 + 8} ${from - 5}l10 10m0 -10l-10 10` : `M${x1} ${from}h20m4 -5l10 10m0 -10l-10 10`
      svg.append(shape('path', { class: 'nowhere', d }))
    }
  }
  lanes.sort((a, b) => b.down - a.down || (a.down ? b.y1 - a.y1 : a.y1 - b.y1)).forEach((l, i) => { l.at = i })
  for (const [to, all] of arrive) { // where several arrive at one model, in the order that keeps them apart
    all.sort((a, b) => b.lane.down - a.lane.down || (a.lane.down ? b.lane.at - a.lane.at : a.lane.at - b.lane.at))
    const gap = Math.min(11, (to.offsetHeight - 26) / Math.max(1, all.length - 1))
    all.forEach((p, i) => { p.y2 += (i - (all.length - 1) / 2) * gap })
  }
  const right = Math.max(0, ...[...map.querySelectorAll('[data-alias],[data-model]')].map((e) => e.getBoundingClientRect().right - box.left))
  const railFrom = right + 9, railTo = Math.max(railFrom, box.width - 4)
  for (const p of plan.sort((a, b) => a.main - b.main)) {
    const { x1, y1, y2 } = p, wide = p.main || p.now > 0, stroke = colour(p.name)
    let x2, d
    if (stacked) {
      x2 = p.to.getBoundingClientRect().right - box.left
      const x = railFrom + (lanes.length === 1 ? 0.5 : (p.lane.at + 1) / (lanes.length + 1)) * (railTo - railFrom)
      const r = Math.min(5, Math.abs(y2 - y1) / 2), s = y2 > y1 ? 1 : -1
      d = Math.abs(y2 - y1) < 1.5 ? `M${x1} ${y1}H${x2}` : `M${x1} ${y1}H${x - r}Q${x} ${y1} ${x} ${y1 + s * r}V${y2 - s * r}Q${x} ${y2} ${x - r} ${y2}H${x2}`
    } else {
      x2 = p.to.getBoundingClientRect().left - box.left - 1
      const gap = Math.min(18, (x2 - x1 - 60) / Math.max(1, lanes.length - 1)), x = x1 + 28 + p.lane.at * gap, r = Math.min(12, Math.abs(y2 - y1) / 2), s = y2 > y1 ? 1 : -1
      d = Math.abs(y2 - y1) < 1.5 ? `M${x1} ${y1}H${x2}` : `M${x1} ${y1}H${x - r}Q${x} ${y1} ${x} ${y1 + s * r}V${y2 - s * r}Q${x} ${y2} ${x + r} ${y2}H${x2}`
    }
    const g = shape('g', { 'data-from': p.name, 'data-to': p.to.dataset.model })
    g.append(shape('path', { d, stroke, 'stroke-width': wide ? 4 : 2, 'stroke-dasharray': wide ? 'none' : '0.1 6' }))
    if (p.now) g.append(shape('path', { d, class: 'moving' }))
    for (const [cx, cy] of [[x1, y1], [x2, y2]]) g.append(shape('circle', { cx, cy, r: wide ? 5 : 3.5, stroke, 'stroke-width': wide ? 3 : 2 }))
    svg.append(g)
  }
  svg.drawn = svg.innerHTML
  if (was?.drawn !== svg.drawn) { was?.remove(); map.prepend(svg) } // left alone when nothing moved, so its dots don't start over
  light(map)
}

/** Under the mouse or the keyboard, a name's lines stand out, or those that lead to a model. */
export function light(map) {
  const at = map.querySelector('[data-alias]:hover,[data-model]:hover') || map.querySelector(':is([data-alias],[data-model]):is(:focus-visible,:has(:focus-visible))')
  const all = [...map.querySelectorAll('svg.lines g')], mine = at ? all.filter((g) => 'alias' in at.dataset ? g.dataset.from === at.dataset.alias : g.dataset.to === at.dataset.model) : []
  map.querySelector('svg.lines')?.classList.toggle('looking', mine.length > 0)
  for (const g of all) g.classList.toggle('lit', mine.includes(g))
}

/** Pulls the end of a name's line to another model. done gets the model it was let go on; a plain click calls click. */
export function pull(e, name, done, click) {
  if (e.button) return
  e.preventDefault()
  const plug = e.currentTarget, map = plug.closest('.map'), start = [e.clientX, e.clientY], stop = new AbortController()
  const svg = shape('svg', { class: 'apart pull', 'aria-hidden': 'true' }), path = shape('path', { stroke: colour(name) }), end = shape('circle', { r: 6, stroke: colour(name) })
  svg.append(path, end)
  let hit = null, moved = false
  const over = (now) => { if (now !== hit) { hit?.classList.remove('hit'); hit = now } hit?.classList.add('hit') }
  const finish = () => { stop.abort(); over(null); svg.remove(); if (moved) { document.body.classList.remove('pulling'); page.render() } }
  const on = (what, act, to = plug) => to.addEventListener(what, act, { signal: stop.signal })
  plug.setPointerCapture(e.pointerId)
  on('pointermove', (m) => {
    if (!moved && Math.hypot(m.clientX - start[0], m.clientY - start[1]) < 6) return
    if (!moved) { moved = true; map.append(svg); document.body.classList.add('pulling') }
    over(document.elementFromPoint(m.clientX, m.clientY)?.closest?.('[data-chat]') || null)
    const box = map.getBoundingClientRect(), a = plug.getBoundingClientRect(), x1 = a.left + a.width / 2 - box.left, y1 = a.top + a.height / 2 - box.top
    const h = hit?.getBoundingClientRect(), x2 = h ? h.left - box.left : m.clientX - box.left, y2 = h ? h.top + h.height / 2 - box.top : m.clientY - box.top, bend = Math.max(30, Math.abs(x2 - x1) / 2)
    path.setAttribute('d', `M${x1} ${y1}C${x1 + bend} ${y1} ${x2 - bend} ${y2} ${x2} ${y2}`); end.setAttribute('cx', x2); end.setAttribute('cy', y2)
  })
  on('pointerup', () => { const id = hit?.dataset.model.replace(/^\S+ /, ''); finish(); moved ? id && done(id) : click() }, window) // the window, as the line's end may be gone by then
  on('pointercancel', finish, window)
  on('keydown', (k) => { if (k.key === 'Escape') finish() }, window)
}
