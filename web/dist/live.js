// The dispatch view owns its clock, viewport and selection until navigation.
import { api, demo, h, icon, isAuto, plural, rate, settle, span, state } from './ui.js'
import { outcome, request, speed } from './requests.js'
import { policy } from './policy.js'
import { decisions, historyMs, includesNode, project, record } from './live-data.js'
import { serverState, slotLabel, topology } from './topology.js'

let room
export function livePage() {
  if (!room) room = dispatch()
  else if (demo) room.read()
  else room.refresh()
  return room.el
}
export function closeLive() { room?.close(); room = null }
export function syncLive(connected = true) { if (connected) room?.read(); else room?.offline() }
export function liveEvent(r) {
  if (room) room.arrive(r.error ? { ...r, error: r.status === 499 ? 'The client went away.' : 'The request failed.' } : r)
}

const stamp = new Intl.DateTimeFormat([], { hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' })
const clock = t => stamp.format(t)
const action = (label, glyph, onclick) => h('button.plain.only', { type: 'button', 'aria-label': label, title: label, onclick }, icon(glyph))
const routeEditor = () => h('button.main', { type: 'button', onclick: () => policy(), 'aria-haspopup': 'dialog' }, icon('route'), 'Edit routing')
const legend = () => h('.net-key', h('span', h('i'), 'Traffic by volume'), h('span', h('i.active'), 'In flight'), h('span', h('i.bypass'), 'Skipped'), h('span', h('i.failed'), 'Failed attempt'))

function inspector(n, replay, clear) {
  if (!n) return legend()
  const reset = action('Clear selection', 'close', clear)
  let facts, edit
  if (n.kind === 'server') {
    facts = [n.serving || n.model, n.engine, serverState(n), n.slots && slotLabel(n) + (replay ? ' at decision' : ''),
      n.rates.length ? rate(n.rates.at(-1).value) : n.count && 'Speed needs a first-token time and at least 24 output tokens', plural(n.count, 'attempt'), n.skipped && `${n.skipped} skipped`]
  } else {
    facts = [plural(n.count, 'request'), n.active + ' in flight', n.fallbacks && plural(n.fallbacks, 'fallback')]
    if (n.kind === 'route' && !replay) {
      const alias = state.aliases.find(a => a.name === n.name)
      if (alias || isAuto(n.name)) edit = h('button', { type: 'button', onclick: () => policy(n.name) }, 'Edit route')
      if (alias) facts.push(alias.targets.join(' → '))
    }
  }
  return h('.net-key.net-inspect', reset, h('p', h('b', n.name), ' · ', facts.filter(Boolean).join(' · ')), edit)
}

function ledger(rows) {
  return h('.dispatch-rows', rows.slice(0, 10).map(({ r, id, start, fallback, client, route }) => {
    const result = outcome(r)
    return h('button.dispatch-request', { type: 'button', 'data-key': id, onclick: () => request(r), 'aria-haspopup': 'dialog' },
      h('time', { datetime: r.at }, clock(start)), h('b', client.name), h('span.dispatch-route', icon('route'), route.name),
      h('span.dispatch-target', h('b', r.machine || (r.status ? 'No server' : 'Routing…')), r.model && h('span', r.model)),
      h('span.dispatch-outcome', { 'data-result': result }, !r.status && icon('pulse'), fallback && h('span', 'Fallback · '), result),
      h('span.dispatch-speed', speed(r)), h('span.dispatch-duration', span(r.ms)), icon('open'))
  }))
}

function dispatch() {
  let log = new Map(), reading, closed = false, loaded = false, disconnected = false
  let anchor = Date.now() - performance.now(), held, cursor, advancing = false, tickAt
  let selected = '', frame, renderTimer, timer, histogramAt, keepRows = false
  const now = () => Math.floor(anchor + performance.now())
  const net = topology(choose)
  const stats = h('.dispatch-stats'), message = h('.dispatch-message', { role: 'status', hidden: true })
  const empty = h('.dispatch-empty', h('p', 'Reading routing history…'))
  const mapbar = h('.net-bar', legend(), net.tools)
  const back = action('Previous decision', 'previous', () => jump(-1)), forward = action('Next decision', 'next', () => jump(1))
  const play = action('Pause live updates', 'pause', toggle)
  const tempo = h('select', { 'aria-label': 'Replay speed' }, [1, 5, 30, 60].map(n => h('option', { value: n, selected: n === 5 }, `${n}×`)))
  const live = h('button.dispatch-return', { type: 'button', onclick: resume }, 'Live')
  const output = h('time.dispatch-clock'), oldest = h('span'), latest = h('span')
  const bins = Array.from({ length: 90 }, () => h('i'))
  const bar = h('.dispatch-bars', { 'aria-hidden': 'true' }, bins)
  const slider = h('input', { type: 'range', min: 0, max: historyMs, step: 1000, value: historyMs, 'aria-label': 'Replay the last 30 minutes',
    oninput: e => { freeze(); advancing = false; cursor = held.from + e.target.valueAsNumber; paint() } })
  const transport = h('.dispatch-transport', { role: 'group', 'aria-label': 'Replay controls' },
    h('.dispatch-controls', back, play, forward), output,
    h('.dispatch-timeline', h('.dispatch-scrub', bar, slider), h('.dispatch-axis', oldest, h('span', '30 minutes'), latest)), tempo, live)
  const logTitle = h('h2', 'Recent requests'), list = ledger([])
  const logPanel = h('.dispatch-log', h('.over2', logTitle, h('a.small', { href: '#/requests' }, 'All requests ', icon('to'))), list)
  const editor = routeEditor()
  const el = h('.dispatch', h('.head', h('h1', 'Live traffic'), stats, editor), message,
    h('.dispatch-board', net.help, net.viewport, empty, mapbar, transport), logPanel)
  net.viewport.hidden = mapbar.hidden = logPanel.hidden = true
  editor.disabled = !state.aliases.length && !state.auto.length
  for (const button of [play, back, forward, slider, tempo, live]) button.disabled = true

  // Anchor replay to a fixed, shallow snapshot. New events keep arriving in log
  // while another moment is on screen; an hour-long pause cannot age it out.
  function freeze() {
    if (held) return
    const end = now(), from = end - historyMs, entries = [...log.values()]
    held = { entries, end, from, stops: decisions(entries, from, end) }
    cursor = end; keepRows = false; histogramAt = null
  }
  function resume() {
    held = null; advancing = false; histogramAt = null; keepRows = false
    paint(); play.focus({ preventScroll: true })
  }
  function toggle() {
    if (!held) freeze()
    else {
      advancing = !advancing
      if (advancing && cursor >= held.end) cursor = held.stops[0] ?? held.from
      tickAt = performance.now()
    }
    paint()
  }
  function jump(step) {
    freeze(); advancing = false
    cursor = step < 0 ? held.stops.findLast(t => t < cursor) ?? held.from : held.stops.find(t => t > cursor) ?? held.end
    paint()
  }
  function choose(id) {
    selected = id === selected ? '' : id
    keepRows = false
    if (frame) showFrame()
  }
  function drawTransport(time) {
    const end = held?.end ?? time, from = end - historyMs
    if (!histogramAt || Math.abs(end - histogramAt) >= 5000) {
      histogramAt = end
      const counts = Array(bins.length).fill(0)
      for (const { start } of held?.entries || log.values()) {
        if (start >= from && start <= end) counts[Math.min(bins.length - 1, Math.floor((start - from) / historyMs * bins.length))]++
      }
      const most = Math.max(1, ...counts)
      counts.forEach((n, i) => { bins[i].style.transform = `scaleY(${n ? Math.max(.14, n / most) : 0})` })
      oldest.textContent = clock(from); latest.textContent = clock(end)
    }
    const reading = clock(time), label = !held ? 'Pause live updates' : advancing ? 'Pause replay' : 'Play replay'
    output.textContent = reading; output.dateTime = new Date(time).toISOString()
    output.title = (held ? 'Recorded: ' : 'Live: ') + new Date(time).toLocaleString()
    if (play.title !== label) {
      play.title = label; play.setAttribute('aria-label', label)
      play.replaceChildren(icon(held && !advancing ? 'play' : 'pause'))
    }
    slider.value = time - from
    slider.setAttribute('aria-valuetext', (held ? 'Replay at ' : 'Live at ') + reading)
    bar.style.setProperty('--cursor', (time - from) / historyMs)
    live.textContent = held ? 'Go live' : 'Live'; live.disabled = !held
    back.disabled = time <= from || !log.size && !held
    forward.disabled = time >= end
    play.disabled = tempo.disabled = slider.disabled = !log.size && !held
    el.dataset.mode = !held ? 'live' : advancing ? 'replay' : 'paused'
  }
  function showFrame() {
    editor.disabled = !state.aliases.length && !state.auto.length
    const picked = frame.nodes.get(selected)
    if (!picked) selected = ''
    const rows = selected ? frame.rows.filter(r => includesNode(r, selected)) : frame.rows
    const samples = frame.rows.length, hasTraffic = !!samples
    settle(stats, h('.dispatch-stats', h('span', icon('pulse'), h('b', frame.active), ' in flight'),
      h('span', h('b', samples.toLocaleString()), samples === 1 ? ' request · 5 min' : ' requests · 5 min'),
      h('span', { 'data-warn': !!frame.fallbacks }, h('b', frame.fallbacks), frame.fallbacks === 1 ? ' fallback' : ' fallbacks')))
    net.viewport.hidden = mapbar.hidden = !hasTraffic; empty.hidden = hasTraffic
    if (hasTraffic) {
      const reset = () => { const id = selected; choose(''); [...net.viewport.querySelectorAll('[data-node]')].find(b => b.dataset.node === id)?.focus() }
      settle(mapbar.firstChild, inspector(picked, !!held, reset))
      net.update(frame, selected, (!held || advancing) && !disconnected && !document.hidden)
    } else {
      const noMachine = !held && !state.machines.length
      const intro = noMachine ? 'Connect a machine or cloud to start routing.' : !held ? 'No requests in the last five minutes.' : 'No recorded traffic in the five minutes up to this point.'
      settle(empty, h('.dispatch-empty', { hidden: false }, icon('route'), h('h2', intro), held ? h('button', { onclick: () => jump(1), disabled: cursor === held.end }, 'Next decision') : [h('p.soft', log.size ? 'Use the timeline to replay earlier traffic.' : 'Each request will show its client, route and destination here.'),
        h('a.button', { href: noMachine ? '#/machines' : '#/try' }, noMachine ? 'Set up a server' : 'Try a model', icon('to'))]))
    }
    logPanel.hidden = !hasTraffic
    logTitle.textContent = picked ? 'Requests · ' + picked.name : held ? 'Recorded requests' : 'Recent requests'
    if (!keepRows || held) {
      const fresh = ledger(rows)
      if (picked && !rows.length) fresh.append(h('p.soft', 'No requests through this server in these five minutes.'))
      settle(list, fresh)
    }
  }
  function paint() {
    clearTimeout(renderTimer); renderTimer = null
    clearTimeout(timer)
    if (closed || document.hidden || !loaded) return
    if (advancing) {
      const next = performance.now()
      cursor = Math.min(held.end, cursor + Math.round((next - tickAt) * +tempo.value))
      tickAt = next
      if (cursor >= held.end) advancing = false
    }
    const time = held ? cursor : now()
    frame = project(held?.entries || log.values(), time, held ? null : state.machines)
    drawTransport(time); showFrame()
    if (advancing || !held && !disconnected) timer = setTimeout(paint, advancing ? 160 : 1000)
  }
  function refresh() {
    if (!held && !closed && !disconnected && !renderTimer && !document.hidden) renderTimer = setTimeout(paint, 85)
  }
  // A disconnect must not let an old in-flight request run indefinitely. The
  // next SSE hello reloads both sides of the ledger before resuming the clock.
  function offline() {
    if (closed) return
    disconnected = true; reading = null; clearTimeout(renderTimer); renderTimer = null
    if (!held) clearTimeout(timer)
    net.viewport.classList.add('net-still')
    message.hidden = false
    message.replaceChildren(loaded ? 'Updates paused. Reconnecting to the gateway…' : 'Couldn’t read routing history. ', h('button.link', { onclick: read }, 'Retry'))
  }
  async function read() {
    if (closed || document.hidden) return
    // An SSE hello can arrive while the initial snapshot is still in flight.
    // Only the read started after that handshake can close the gap.
    const arrivals = []
    reading = arrivals
    let snapshot
    try { snapshot = await api('GET', '/live') } catch {
      if (reading === arrivals) offline()
      return
    }
    if (closed || reading !== arrivals) return
    const next = new Map()
    for (const r of snapshot.requests) record(next, r)
    for (const r of snapshot.active) record(next, r)
    for (const r of arrivals) record(next, r)
    reading = null; log = next
    anchor = Date.parse(snapshot.now) - performance.now()
    disconnected = false; loaded = true; message.hidden = true; histogramAt = null
    if (!held) paint()
  }
  function arrive(r) {
    reading?.push(r); record(log, r); histogramAt = null
    refresh()
  }
  function visibility() {
    if (document.hidden) {
      clearTimeout(timer); net.viewport.classList.add('net-still')
      if (advancing) advancing = false
    } else {
      if (held) paint()
      read()
    }
  }
  // Keep a trace under a pointer or keyboard stable as new rows arrive.
  function hold() { if (!held) keepRows = true }
  function release() { if (!list.matches(':hover,:focus-within')) { keepRows = false; refresh() } }
  list.addEventListener('pointerenter', e => { if (e.pointerType === 'mouse') hold() })
  list.addEventListener('pointerleave', release)
  list.addEventListener('focusin', hold)
  list.addEventListener('focusout', () => queueMicrotask(release))
  document.addEventListener('visibilitychange', visibility)
  const upkeep = setInterval(() => {
    const before = now() - historyMs
    for (const [id, entry] of log) if (entry.end < before) log.delete(id)
    if (disconnected && !reading) read()
  }, 10_000)
  queueMicrotask(read)
  return { el, read, refresh, arrive, offline, close() {
    closed = true; clearTimeout(renderTimer); clearTimeout(timer); clearInterval(upkeep)
    document.removeEventListener('visibilitychange', visibility); net.close()
  } }
}
