// Replay is a projection of the ledger, not another run through today's router.
export const historyMs = 30 * 60_000, trailMs = 5 * 60_000

// EventSource and the initial read can deliver the same request, in either order.
// Never mutate an earlier snapshot: a paused reader may still be looking at it.
export function record(log, r) {
  const id = r.traceId || JSON.stringify([r.at, r.key, r.client, r.asked, r.talk, r.ms])
  if (log.get(id)?.r.status && !r.status) return
  const start = Date.parse(r.at)
  log.set(id, { id, start, end: r.status ? start + r.ms : Infinity, r })
}

export function decisions(entries, from, to) {
  const times = new Set()
  for (const { start, end, r } of entries) {
    if (start >= from && start <= to) times.add(start)
    for (const h of r.hops || []) {
      if (start + h.startMs >= from && start + h.startMs <= to) times.add(start + h.startMs)
    }
    if (end >= from && end <= to) times.add(end)
  }
  return [...times].sort((a, b) => a - b)
}

// Whitelist only information known by the playhead. In particular the winner of
// a hedge, the full retry path and the answer's usage are completion metadata.
export function atTime({ r, start, end }, time) {
  if (time < start) return null
  if (time >= end) return r
  const ms = time - start, hops = []
  for (const h of r.hops || []) {
    if (h.startMs > ms) continue
    if (h.endMs <= ms) hops.push(h)
    else {
      const { machine, model, place, cloud, startMs, slots, busy } = h
      hops.push({ machine, model, place, cloud, startMs, slots, busy })
    }
  }
  const here = hops.findLast(h => h.endMs == null) || (!r.status && !r.hops?.length ? r : null)
  return { at: r.at, traceId: r.traceId, client: r.client, key: r.key, asked: r.asked, route: r.route,
    status: 0, ms, hops, machine: here?.machine, place: here?.place, model: here?.model,
    path: hops.length ? r.path?.filter(step => step.skipped) : undefined,
    firstMs: r.firstMs <= ms ? r.firstMs : 0, in: 0, out: 0, cached: 0 }
}

export const clientID = r => 'client:' + (r.key || r.client || 'unknown')
export const routeID = r => 'route:' + (r.route || r.asked || 'unknown')
const endpoint = h => 'server:' + (h.place || h.machine)
const measured = r => !r.error && r.status === 200 && r.out >= 24 && r.firstMs > 0 && r.ms > r.firstMs
const failed = h => ['busy', 'failed', 'interrupted', 'limited', 'retried'].includes(h.what)

// Lines join observed pairs only. A skipped server is not a request sent to it.
// Keep both directions of a journey together so that selecting a client never
// highlights every other client who happens to use the same route.
export function project(entries, time, fleet) {
  const nodes = new Map(), edges = new Map(), rows = [], machines = new Map()
  let active = 0, fallbacks = 0
  function node(kind, id, name) {
    let n = nodes.get(id)
    if (!n) {
      n = { kind, id, name, count: 0, active: 0, skipped: 0, fallbacks: 0, rates: [], last: -Infinity }
      nodes.set(id, n)
    }
    return n
  }
  function line(from, to, type, start, running, row) {
    const key = JSON.stringify([from.id, to.id, type])
    let edge = edges.get(key)
    if (!edge) {
      edge = { key, from: from.id, to: to.id, route: row.route.id, type, count: 0, active: 0, last: -Infinity }
      edges.set(key, edge)
    }
    edge.last = Math.max(edge.last, start)
    edge.count++
    if (running) edge.active++
    row.edges.push(edge)
  }
  function server(h) {
    const n = node('server', endpoint(h), h.machine || h.place)
    if (h.cloud) n.cloud = true
    if (!machines.has(h.machine)) machines.set(h.machine, n)
    else if (machines.get(h.machine) !== n) machines.set(h.machine, null) // a skip without a port is ambiguous
    return n
  }
  // Only the live view includes connected but idle servers. Replay never reads fleet state.
  for (const m of fleet || []) {
    for (const s of m.servers) {
      if (!s.shared || s.front) continue
      const n = server({ machine: m.name, place: s.place, cloud: s.cloud })
      n.state = m.online ? s.state : 'away'
      n.engine = s.name
      n.port = s.port
      n.slots = m.online && s.load?.slots || 0
      n.busy = n.slots && (s.free != null ? n.slots - s.free : Math.max(s.load.running, s.ours))
      n.model = s.models.length === 1 ? s.models[0].id : ''
      n.available = s.count
      if (s.cloud && !m.account) n.name = s.name + ' · ' + m.name
    }
  }
  for (const entry of entries) {
    if (entry.end < time - trailMs || entry.start > time) continue
    const r = atTime(entry, time), start = entry.start, running = !r.status
    const client = node('client', clientID(r), r.client || 'Unnamed client')
    const route = node('route', routeID(r), r.route || r.asked || 'Unknown')
    const row = { id: entry.id, r, start, client, route, servers: [], edges: [] }
    rows.push(row)
    client.count++; route.count++
    if (running) { active++; client.active++; route.active++ }
    line(client, route, 'traffic', start, running, row)
    // Older rows have no attempt times. Do not invent a dispatch during replay.
    const hops = r.hops?.length ? r.hops : r.machine ? [{ machine: r.machine, place: r.place, model: r.model, cloud: r.cloud > 0, startMs: r.before || 0, endMs: running ? undefined : r.ms, what: r.error ? 'failed' : '' }] : []
    for (const hop of hops) {
      const n = server(hop), at = start + hop.startMs, open = running && hop.endMs == null
      if (at >= n.last) {
        n.last = at; n.model = hop.model
        if (!fleet) { n.slots = hop.slots; n.busy = hop.busy }
      }
      if (open) { n.active++; n.serving = hop.model }
      n.count++
      row.servers.push(n)
      line(route, n, failed(hop) ? 'failed' : 'traffic', at, open, row)
      if (failed(hop) && hops.some(x => x.startMs >= hop.endMs && endpoint(x) !== n.id)) row.fallback = true
    }
    if (r.machine && measured(r)) {
      const n = nodes.get(endpoint(r))
      if (n) n.rates.push({ at: entry.end, value: (r.out - 1) * 1000 / (r.ms - r.firstMs) })
    }
  }
  // Only a passed-over preference is a fallback. A limit on an unrelated
  // candidate or the losing side of a parallel race is not one.
  for (const row of rows) {
    const r = row.r, skipped = new Set()
    const at = row.start + (r.hops?.[0]?.startMs || 0)
    for (const step of r.path || []) {
      if (!step.skipped && (r.hops?.length || !/^(was full|was offline|was passed over|was being left alone|wasn't running)/.test(step.what))) continue
      if (r.machine) row.fallback = true
      if (!step.machine || skipped.has(endpoint(step))) continue
      skipped.add(endpoint(step))
      const n = step.place ? server(step) : machines.get(step.machine) || node('server', endpoint(step), step.machine)
      if (!fleet && step.slots && at > n.last) {
        n.last = at; n.model = step.model; n.slots = step.slots; n.busy = step.busy || 0
      }
      n.skipped++
      row.servers.push(n)
      line(row.route, n, 'skipped', at, false, row)
    }
    if (row.fallback) { row.route.fallbacks++; fallbacks++ }
  }
  for (const n of nodes.values()) {
    if (n.rates.length > 1) n.rates.sort((a, b) => a.at - b.at)
    if (n.kind === 'server' && fleet && n.slots) n.busy = Math.max(n.busy, Math.min(n.active, n.slots))
    if (n.port && !machines.get(n.name) && !n.cloud) n.name += ':' + n.port
  }
  rows.sort((a, b) => b.start - a.start)
  return { nodes, edges, rows, active, fallbacks }
}

export function includesNode(row, id) {
  return !id || row.client.id === id || row.route.id === id || row.servers.some(n => n.id === id)
}
