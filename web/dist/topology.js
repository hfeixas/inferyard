// Native buttons own focus and inspection. Only their wires and tiny plots are SVG.
import { h, icon, plural, rate, settle } from './ui.js'
import { includesNode } from './live-data.js'

const kinds = ['client', 'route', 'server'], labels = ['Clients', 'Routes', 'Servers']
const clamp = (n, min, max) => Math.min(Math.max(min, n), max)
const svg = (tag, attrs) => {
  const el = document.createElementNS('http://www.w3.org/2000/svg', tag)
  for (const [key, value] of Object.entries(attrs)) el.setAttribute(key, value)
  return el
}
const move = (x, y) => `translate(${Math.round(x)}px,${Math.round(y)}px)`
const status = { away: 'Offline', loading: 'Checking', 'needs-key': 'Needs key', failing: 'Failing', busy: 'Busy', ready: 'Ready' }

function spark(samples) {
  if (samples.length < 2) return null
  const points = samples.slice(-24), top = Math.max(...points.map(p => p.value))
  const bottom = Math.min(top * .8, ...points.map(p => p.value))
  const plot = svg('svg', { viewBox: '0 0 84 26', 'aria-hidden': 'true', class: 'net-spark', preserveAspectRatio: 'none' })
  const line = points.map((p, i) => [2 + 79 * i / (points.length - 1), 23 - 19 * (p.value - bottom) / (top - bottom)])
  const d = 'M' + line.map(([x, y]) => x.toFixed(1) + ' ' + y.toFixed(1)).join('L')
  plot.append(svg('path', { d: d + 'V26H2Z', fill: 'currentColor', opacity: .12 }),
    svg('path', { d, stroke: 'currentColor', 'stroke-width': 1.8, fill: 'none' }),
    svg('circle', { cx: 81, cy: line.at(-1)[1], r: 2.4, fill: 'currentColor' }))
  return plot
}

export function serverState(n) {
  if (n.state && !['ready', 'busy'].includes(n.state)) return status[n.state] || n.state
  if (n.slots && n.busy >= n.slots) return 'Full'
  if (n.active) return 'Serving'
  return status[n.state] || (n.count ? 'Seen' : 'Skipped')
}

export const slotLabel = n => `${n.busy} / ${n.slots} slots`
function server(n) {
  const state = serverState(n), full = state === 'Full' || state === 'Busy'
  const model = n.serving || n.model || (n.available ? plural(n.available, 'model') : n.engine)
  const last = n.rates.at(-1)
  return [h('span.net-title', icon(n.cloud ? 'cloud' : 'server'), h('b', n.name),
    h('span.net-state', { 'data-state': state }, state)),
  h('span.net-model', model || (n.skipped ? 'Skipped' : 'No model reported')),
  h('span.net-metrics', n.slots ? h('span.net-capacity', { 'data-full': full, title: n.state ? 'Occupied server slots' : 'Occupied slots at the last recorded decision' },
    h('span.net-segments', { 'aria-hidden': 'true', style: { '--slots': Math.min(n.slots, 16) } }, h('i', { style: { transform: `scaleX(${Math.min(n.busy / n.slots, 1)})` } })),
    h('span', slotLabel(n))) : h('span.net-no-load', n.active ? n.active + ' in flight' : plural(n.count, 'attempt')),
  last && h('span.net-speed', { title: `Last ${Math.min(24, n.rates.length)} measured generation speeds, oldest to newest` }, spark(n.rates), rate(last.value)))]
}

function contents(n) {
  if (n.kind === 'server') return server(n)
  return [h('span.net-symbol', icon(n.kind === 'route' ? 'route' : 'terminal')),
    h('span.net-identity', h('b', n.name), h('span', n.active ? `${n.active} in flight` : n.fallbacks ? plural(n.fallbacks, 'fallback') : plural(n.count, 'request'))),
    n.active > 0 && h('span.net-on', { 'aria-hidden': 'true' }),
    n.fallbacks > 0 && h('span.net-detour', { title: plural(n.fallbacks, 'fallback') }, icon('route'), n.active > 0 && h('span.sr', plural(n.fallbacks, 'fallback')))]
}

// Distinct ports keep busier junctions legible. Offsets are relative to each
// node, so a drag and a zoom use the same paths as the original layout.
function curve(a, b, vertical, out, into) {
  if (vertical) {
    const x = a.x + a.w / 2 + out, y = a.y + a.h, u = b.x + b.w / 2 + into, v = b.y
    const length = Math.max(28, Math.abs(v - y) * .52)
    return `M${x},${y} C${x},${y + length} ${u},${v - length} ${u},${v}`
  }
  const x = a.x + a.w, y = a.y + a.h / 2 + out, u = b.x, v = b.y + b.h / 2 + into
  const length = Math.max(36, Math.abs(u - x) * .53)
  return `M${x},${y} C${x + length},${y} ${u - length},${v} ${u},${v}`
}

function ports(edges, positions, vertical, which) {
  const groups = new Map(), offsets = new Map(), axis = vertical ? 'x' : 'y'
  for (const e of edges.values()) {
    if (!groups.has(e[which])) groups.set(e[which], [])
    groups.get(e[which]).push(e)
  }
  for (const [id, group] of groups) {
    const point = e => positions.get(which === 'from' ? e.to : e.from)[axis]
    const gap = Math.min(11, (positions.get(id)[vertical ? 'w' : 'h'] - 24) / Math.max(1, group.length - 1))
    group.sort((a, b) => point(a) - point(b))
    group.forEach((e, i) => offsets.set(e, (i - (group.length - 1) / 2) * gap))
  }
  return offsets
}

export function topology(select) {
  const wires = svg('svg', { class: 'net-wires', 'aria-hidden': 'true' })
  const headings = labels.map(text => h('div.net-heading', { 'aria-hidden': 'true' }, text, h('span')))
  const world = h('.net-world', wires, headings), size = h('.net-size', world)
  const viewport = h('.net-view', { role: 'group', 'aria-label': 'Request paths', 'aria-describedby': 'net-help', tabindex: 0 }, size)
  const help = h('span.sr', { id: 'net-help' }, 'Choose a client, route or server to filter requests. Arrow keys move a focused node. Drag the background to pan. Escape clears a selection. Reset layout restores all positions.')
  const control = (name, glyph, click) => h('button.plain.only', { type: 'button', title: name, 'aria-label': name, onclick: click }, icon(glyph))
  const less = control('Zoom out', 'minus', () => zoom(scale - .2)), more = control('Zoom in', 'plus', () => zoom(scale + .2))
  const percent = h('span.net-zoom-value', '100%')
  const tools = h('.net-tools', { role: 'group', 'aria-label': 'Map controls' }, less, percent, more,
    control('Reset layout', 'fit', () => { shifts.clear(); panX = panY = 0; zoom(1); viewport.scrollTo(0, 0) }))
  const buttons = new Map(), links = new Map(), shifts = new Map(), positions = new Map(), colours = new Map()
  let data, chosen, moving, width, height, vertical, drag, hover, scale = 1, panX = 0, panY = 0
  function ink(id) {
    if (!colours.has(id)) colours.set(id, [1, 3, 7, 2, 5, 6, 4, 8][colours.size % 8])
    return `var(--l${colours.get(id)})`
  }
  function shade() {
    if (!data) return
    const id = chosen || hover, lit = new Set([id])
    if (id) for (const row of data.rows) if (includesNode(row, id)) {
      for (const e of row.edges) { lit.add(e.key); lit.add(e.from); lit.add(e.to) }
    }
    for (const [key, el] of buttons) {
      el.setAttribute('aria-pressed', String(key === chosen))
      el.classList.toggle('net-dim', !!id && !lit.has(key))
    }
    for (const [key, el] of links) el.classList.toggle('net-dim', !!id && !lit.has(key))
  }
  function stamp(n) {
    const el = h('button.net-node.net-' + n.kind, { type: 'button', 'data-node': n.id, 'data-active': !!n.active,
      title: [n.name, n.serving || n.model, n.engine, plural(n.count, n.kind === 'server' ? 'attempt' : 'request'), n.skipped && `${n.skipped} skipped`].filter(Boolean).join(' · '),
      'aria-description': 'Filter request paths. Arrow keys move this node.' }, contents(n))
    if (n.kind === 'route') el.style.setProperty('--signal', ink(n.id))
    return el
  }
  function drawLinks(changed) {
    for (const e of data.edges.values()) {
      let group = links.get(e.key)
      if (!group) {
        group = svg('g', { class: 'net-' + e.type + (e.from === e.route ? ' net-second' : ''), stroke: ink(e.route) })
        group.append(svg('path', { class: 'net-cross' }), svg('path', { class: 'net-track' }), svg('path', { class: 'net-packet', pathLength: 100 }))
        links.set(e.key, group); wires.append(group)
      }
      if (!changed || e.from === changed || e.to === changed) {
        const d = curve(positions.get(e.from), positions.get(e.to), vertical, e.out, e.into)
        if (group.firstChild.getAttribute('d') !== d) for (const path of group.children) path.setAttribute('d', d)
      }
      if (changed) continue
      group.classList.toggle('net-active', e.active > 0)
      group.style.setProperty('--weight', Math.min(10, 1.5 + 1.15 * Math.log2(e.count + 1)))
      // Short requests may finish between two frames. Give those one crossing,
      // without animating completed history on first paint or on a seek.
      if (moving && e.type === 'traffic' && !e.active && group.last != null && e.last > group.last) {
        const packet = group.lastChild
        if (!matchMedia('(prefers-reduced-motion: reduce)').matches) {
          packet.getAnimations().forEach(a => a.cancel())
          packet.animate([{ strokeDashoffset: 4, opacity: 1 }, { strokeDashoffset: -100, opacity: 1 }], { duration: 660, delay: e.from.startsWith('route:') ? 250 : 0 })
        }
      }
      group.last = e.last
    }
  }
  function position(id) {
    const p = positions.get(id), offset = shifts.get(id)
    p.x = clamp(p.left + (offset?.x || 0), 5, width - p.w - 5)
    p.y = clamp(p.top + (offset?.y || 0), 5, height - p.h - 5)
    buttons.get(id).style.transform = move(p.x, p.y)
  }
  function camera() {
    const dx = Math.max(0, viewport.clientWidth - width * scale) / 2, dy = Math.max(0, viewport.clientHeight - height * scale) / 2
    panX = clamp(panX, -width * scale * .45, width * scale * .45)
    panY = clamp(panY, -height * scale * .45, height * scale * .45)
    world.style.transform = move(dx + panX, dy + panY) + ` scale(${scale})`
  }
  function zoom(value) {
    const previous = scale
    scale = clamp(Math.round(value * 10) / 10, .6, 2)
    percent.textContent = Math.round(100 * scale) + '%'
    less.disabled = scale <= .6; more.disabled = scale >= 2
    const center = (scroll, size) => (scroll + size / 2) * scale / previous - size / 2
    const left = center(viewport.scrollLeft, viewport.clientWidth), top = center(viewport.scrollTop, viewport.clientHeight)
    layout(); viewport.scrollTo(left, top)
  }
  function layout() {
    if (!data || !viewport.clientWidth) return
    const list = kinds.map(kind => [...data.nodes.values()].filter(n => n.kind === kind).sort((a, b) => a.name.localeCompare(b.name)))
    const available = viewport.clientWidth, phone = available < 700
    const idle = n => n.kind === 'server' && !n.count && !n.skipped && !n.busy
    list[2].sort((a, b) => idle(a) - idle(b))
    const compact = !phone && (list[2].length > 4 || list[1].length > 5)
    viewport.classList.toggle('net-compact', compact)
    if (vertical !== phone) { shifts.clear(); panX = panY = 0; vertical = phone }
    viewport.classList.toggle('net-portrait', vertical)
    const gap = vertical || compact ? 8 : 14, pad = vertical ? 10 : Math.round(available * .024)
    const heights = vertical ? [56, 52, 116] : compact ? [57, 57, 78] : [64, 68, 99]
    const nodeHeight = (n, i) => compact && idle(n) ? 42 : heights[i]
    const columnHeight = list.map((a, i) => a.reduce((sum, n) => sum + nodeHeight(n, i) + gap, -gap))
    // Keep the first paths fully on screen on a phone. A fourth node is
    // reached by swiping, not by shrinking every label until it is illegible.
    const across = available < 315 ? 2 : 3
    const tile = Math.floor((available - 2 * pad + gap) / across) - gap
    width = vertical ? Math.max(available, ...list.map(a => 2 * pad + a.length * (tile + gap) - gap)) : available
    height = vertical ? 397 : 50 + Math.max(314, ...columnHeight)
    const widths = [Math.min(249, available * .215), Math.min(210, available * .19), Math.min(345, available * .31)]
    const left = [pad, Math.round((width - widths[1]) / 2 - width * .04), Math.round(width - pad - widths[2])]
    const top = [32, 152, 269]
    size.style.width = Math.ceil(width * scale) + 'px'; size.style.height = Math.ceil(height * scale) + 'px'
    viewport.style.height = Math.min(550, Math.max(vertical ? 350 : 320, height * scale)) + 'px'
    world.style.width = width + 'px'; world.style.height = height + 'px'
    camera()
    positions.clear()
    let previous = headings.at(-1)
    list.forEach((column, i) => {
      const heading = headings[i], count = column.length
      heading.lastChild.textContent = vertical && count > across ? `${count} · Swipe for more →` : count
      heading.style.transform = move(vertical ? pad : left[i], vertical ? top[i] - 26 : 11)
      const w = vertical ? count >= across ? tile : Math.min(192, Math.floor((available - 2 * pad + gap) / Math.max(1, count)) - gap) : Math.round(widths[i])
      const spare = Math.max(0, Math.min(550, height) - 50 - columnHeight[i])
      const extra = Math.min(30, spare / Math.max(count, 1))
      let y = vertical ? top[i] : 36 + (spare - extra * (count - 1)) / 2
      column.forEach((node, j) => {
        const id = node.id, el = buttons.get(id), h = nodeHeight(node, i)
        const x = vertical ? (count < across ? (available - count * (w + gap) + gap) / 2 : pad) + j * (w + gap) : left[i]
        // Match the tab order to the visual order, including newly arrived clients.
        if (el.previousSibling !== previous) world[world.moveBefore ? 'moveBefore' : 'insertBefore'](el, previous.nextSibling)
        previous = el
        el.classList.toggle('net-idle', idle(node))
        el.style.width = w + 'px'; el.style.height = h + 'px'
        positions.set(id, { left: Math.round(x), top: Math.round(y), w, h })
        position(id)
        if (!vertical) y += h + gap + extra
      })
    })
    const out = ports(data.edges, positions, vertical, 'from'), into = ports(data.edges, positions, vertical, 'to')
    for (const e of data.edges.values()) { e.out = out.get(e); e.into = into.get(e) }
    drawLinks()
  }
  function update(frame, id, motion) {
    data = frame; chosen = id; moving = motion
    viewport.classList.toggle('net-still', !motion)
    if (!moving) for (const animation of wires.getAnimations({ subtree: true })) animation.cancel()
    for (const [k, el] of buttons) if (!data.nodes.has(k)) { el.remove(); buttons.delete(k); if (hover === k) hover = null }
    for (const [k, el] of links) if (!data.edges.has(k)) { el.remove(); links.delete(k) }
    for (const n of data.nodes.values()) {
      const el = buttons.get(n.id)
      const mark = [n.name, n.active, n.count, n.skipped, n.fallbacks, n.state, n.busy, n.slots, n.model, n.serving, n.rates.length, n.rates.at(-1)?.at].join('\n')
      if (el?.mark === mark) continue
      const fresh = stamp(n)
      if (!el) { buttons.set(n.id, fresh); world.append(fresh) }
      else {
        // Keep geometry on the retained button through text and meter updates.
        fresh.style.cssText = el.style.cssText
        settle(el, fresh)
      }
      buttons.get(n.id).mark = mark
    }
    layout(); shade()
  }
  const observer = new ResizeObserver(layout)
  observer.observe(viewport)
  function shift(id, x, y) {
    if (!positions.has(id)) return
    shifts.set(id, { x, y }); position(id); drawLinks(id)
  }
  const target = e => e.target.closest('[data-node]')?.dataset.node
  viewport.onpointerdown = e => {
    if (e.button || !e.isPrimary) return
    const id = target(e)
    if (!id && e.pointerType !== 'mouse') return // background swipes scroll the map or the page
    const p = id && positions.get(id)
    drag = { id, pointerId: e.pointerId, x: e.clientX, y: e.clientY, dx: p ? p.x - p.left : panX, dy: p ? p.y - p.top : panY,
      scrollX: viewport.scrollLeft, scrollY: viewport.scrollTop }
  }
  viewport.onpointermove = e => {
    if (!drag || !e.isPrimary || !e.buttons) return
    const { x, y, id, dx, dy, scrollX, scrollY } = drag, mx = e.clientX - x, my = e.clientY - y
    if (!drag.moved && Math.hypot(mx, my) < 5) return
    if (!drag.moved) {
      drag.moved = true; viewport.setPointerCapture(e.pointerId); viewport.classList.add('net-drag')
    }
    if (id) shift(id, dx + mx / scale, dy + my / scale)
    else {
      viewport.scrollTo(scrollX - mx, scrollY - my)
      panX = dx + mx - scrollX + viewport.scrollLeft; panY = dy + my - scrollY + viewport.scrollTop
      camera()
    }
  }
  viewport.onpointerup = viewport.onpointercancel = viewport.onlostpointercapture = () => {
    drag = null; viewport.classList.remove('net-drag')
  }
  viewport.onclick = e => { if (target(e)) select(target(e)) }
  viewport.onpointerover = e => { if (e.pointerType === 'mouse' && !drag && target(e) !== hover) { hover = target(e); shade() } }
  viewport.onpointerleave = () => { hover = null; if (drag && !viewport.hasPointerCapture(drag.pointerId)) drag = null; shade() }
  viewport.addEventListener('focusin', e => {
    if (!target(e) || !e.target.matches(':focus-visible')) return
    hover = target(e); shade()
    const box = viewport.getBoundingClientRect(), item = e.target.getBoundingClientRect()
    if (item.left < box.left || item.right > box.right || item.top < box.top || item.bottom > box.bottom) {
      panX = panY = 0; camera(); e.target.scrollIntoView({ block: 'nearest', inline: 'nearest' })
    }
  })
  viewport.addEventListener('focusout', () => { hover = null; shade() })
  viewport.onkeydown = e => {
    const id = target(e), p = positions.get(id), amount = e.shiftKey ? 30 : 10
    const delta = { ArrowLeft: [-amount, 0], ArrowRight: [amount, 0], ArrowUp: [0, -amount], ArrowDown: [0, amount] }[e.key]
    if (e.key === 'Escape') select('')
    if (p && delta) { e.preventDefault(); shift(id, p.x - p.left + delta[0], p.y - p.top + delta[1]) }
  }
  return { viewport, tools, help, update, close: () => observer.disconnect() }
}
