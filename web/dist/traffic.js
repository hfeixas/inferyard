// A short history of completed requests. Each column is one request, not a time bucket.
import { api, h, icon, page, settle, span, state } from './ui.js'
import { light } from './map.js'
import { outcome, request, speed, when } from './requests.js'

const size = 32

// A long answer can end after many newer ones. Keep the same start order as Requests.
export function remember(r) {
  const rows = state.recent || [], at = Date.parse(r.at)
  const i = rows.findLastIndex((x) => Date.parse(x.at) <= at) + 1
  if (!i && rows.length === size) return
  const next = rows.toSpliced(i, 0, r)
  if (next.length > size) next.shift()
  state.recent = next
}

/** Seed on connection and fill any gap after reconnect. Don't lose events that raced the read. */
let reading = 0
export async function readTraffic(source) {
  const turn = ++reading, before = state.recent
  let result
  try { result = await api('GET', `/requests?hours=24&limit=${size}`) } catch { /* keep receiving live requests */ }
  if (turn !== reading || source.readyState === EventSource.CLOSED) return
  if (result) {
    const arrivals = state.recent !== before && state.recent?.filter((r) => !before?.includes(r))
    state.recent = result.requests.reverse()
    for (const r of arrivals || []) if (!result.requests.some((x) => x.at === r.at && x.client === r.client && x.asked === r.asked)) remember(r)
  } else if (!state.recent) state.recent = undefined
  if (document.querySelector('.traffic')) page.render()
}
const describe = (r) => [when(r.at), r.client, r.asked, r.model !== r.asked && r.model, r.machine, outcome(r), span(r.ms)].filter(Boolean).join(', ')

function preview(r) {
  const result = outcome(r), failed = result !== 'Answered' && result
  return h('button.inspect', { type: 'button', 'aria-haspopup': 'dialog', onclick: () => request(r) }, h('span.sr', 'Inspect request: '),
    h('span.journey', h('span', h('b', r.client), icon('to'), h('span', r.asked), r.machine && [icon('to'), h('b', r.machine)]),
      h('span.small.soft', when(r.at), r.model && [' · ', r.model])),
    h('span.elapsed', h('b', span(r.ms)), h('span.small.' + (failed && r.status !== 499 ? 'failing' : 'soft'), failed || speed(r) || (r.firstMs ? `First: ${span(r.firstMs)}` : 'Details'))), icon('to'))
}

// Keep a snapshot on the strip itself, so a poll cannot change the request under a finger.
// Leaving the page discards it. Hover previews are temporary; a tap or key pins the selection.
function select(host, rows, index, pinned = false) {
  const was = host.selection
  if (was?.index === index && !!was?.pinned === pinned) return
  host.selection = rows ? { rows, index, pinned } : null
  if (was && was.rows === rows && was.pinned === pinned) {
    const tape = host.querySelector('.tape')
    tape.children[was.index].classList.remove('selected')
    tape.children[index].classList.add('selected')
    tape.setAttribute('aria-valuenow', index + 1)
    tape.setAttribute('aria-valuetext', describe(rows[index]))
    settle(host.querySelector('.inspect'), preview(rows[index]))
  } else settle(host, traffic())
  light(host.closest('.map'))
}

export function traffic() {
  const held = document.querySelector('.traffic')?.selection, rows = held?.rows || state.recent || []
  const index = held?.index ?? rows.length - 1, current = rows[index], active = state.board.all.use.now
  const top = Math.max(1, ...rows.map((r) => r.ms))
  const hold = (e) => { if (current && !e.currentTarget.selection) select(e.currentTarget, rows, index) }
  const release = (e) => { if (held && !held.pinned && !e.currentTarget.contains(e.relatedTarget)) select(e.currentTarget) }
  const point = (e) => {
    const plot = e.currentTarget, box = plot.getBoundingClientRect()
    const i = Math.max(0, Math.min(rows.length - 1, Math.floor((e.clientX - box.left) / box.width * rows.length)))
    select(plot.closest('.traffic'), rows, i, e.type === 'pointerdown' || held?.pinned)
  }
  const key = (e) => {
    if (e.key === 'Escape') { select(e.currentTarget); return }
    if (e.target.getAttribute('role') !== 'slider') return
    const at = e.currentTarget.selection?.index ?? index
    if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); request(rows[at]); return }
    const to = { Home: 0, End: rows.length - 1, ArrowLeft: at - 1, ArrowRight: at + 1, ArrowUp: at + 1, ArrowDown: at - 1 }[e.key]
    if (to !== undefined) { e.preventDefault(); select(e.currentTarget, rows, Math.max(0, Math.min(rows.length - 1, to)), true) }
  }
  const pause = held?.pinned ? 'Resume live requests' : 'Pause recent requests'
  return h('.traffic', { 'data-key': 'traffic', role: 'group', 'aria-label': 'Recent traffic', onkeydown: key,
    onpointerenter: (e) => { if (e.pointerType === 'mouse') hold(e) }, onfocusin: hold,
    onpointerleave: (e) => { if (e.pointerType === 'mouse' && !e.currentTarget.matches(':has(:focus-visible)')) release(e) }, onfocusout: release },
    h('.traffic-label', h('a', { href: '#/requests' }, 'Recent requests', icon('to')), h('span.small.soft', h('b', String(active)), ' in flight')),
    current ? [h('.tape', { role: 'slider', tabindex: 0, style: { '--samples': rows.length }, 'aria-label': 'Request duration, oldest to newest', 'aria-valuemin': 1, 'aria-valuemax': rows.length,
      'aria-valuenow': index + 1, 'aria-valuetext': describe(current), 'aria-description': 'Arrow keys select a request. Enter opens it. Escape resumes live updates.',
      onpointerdown: (e) => { if (!e.isPrimary || e.button) return; e.currentTarget.setPointerCapture(e.pointerId); point(e) },
      onpointermove: (e) => { if (e.isPrimary && (e.buttons || (e.pointerType === 'mouse' && !held?.pinned))) point(e) } },
    rows.map((r, i) => h('span.' + outcome(r).toLowerCase() + (i === index ? '.selected' : ''), {
      'data-key': r.at + r.client + r.asked, 'aria-hidden': 'true', style: { transform: `translateX(${i * 100}%)` },
    }, h('i', { style: { transform: `scaleY(${Math.max(r.error ? .11 : .065, r.ms / top)})` } })))),
    h('button.plain.only.playback', { type: 'button', 'aria-label': pause, title: pause, onclick: (e) => {
      const box = e.currentTarget.closest('.traffic')
      if (held?.pinned) select(box)
      else select(box, rows, box.selection?.index ?? index, true)
    } }, icon(held?.pinned ? 'play' : 'pause')),
    preview(current)] : h('p.soft', state.recent === null ? 'Reading recent requests…' : state.recent ? ['No requests in the last day. ', h('a', { href: '#/try' }, 'Try a model')] : 'Couldn’t load recent history. Waiting for new requests.'))
}
