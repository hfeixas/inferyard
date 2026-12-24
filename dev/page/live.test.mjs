import assert from 'node:assert/strict'
import { test } from 'node:test'
import { atTime, decisions, historyMs, project, record, trailMs } from '../../web/dist/live-data.js'

const start = Date.parse('2026-12-13T23:59:59Z')
const request = { at: new Date(start).toISOString(), traceId: 'first', client: 'Codex', asked: 'auto:code', route: 'auto:code',
  machine: 'Foundry', place: 'proxy:2', model: 'last', status: 200, ms: 2000, firstMs: 1000, out: 101, in: 250, toolCalls: 2, reasoningTokens: 10,
  path: [{ model: 'first', machine: 'Mac', place: 'mac:1', skipped: true, slots: 2, busy: 2, what: 'was full' },
    { model: 'second', machine: 'Spark', what: 'declined the request' }],
  hops: [{ model: 'second', machine: 'Spark', place: 'spark:1', startMs: 40, endMs: 500, status: 503, what: 'busy', slots: 4, busy: 0 },
    { model: 'last', machine: 'Foundry', place: 'proxy:2', startMs: 510, endMs: 2000, status: 200, what: 'answered', cloud: true }] }

test('a replay never shows a future destination, outcome or answer count', () => {
  const log = new Map()
  record(log, request)
  const entry = log.get('first')
  assert.equal(atTime(entry, start - 1), null)
  assert.equal(atTime(entry, start).machine, undefined)
  const early = atTime(entry, start + 40)
  assert.equal(early.machine, 'Spark')
  assert.equal(early.path.length, 1)
  for (const key of ['status', 'firstMs', 'in', 'out']) assert.equal(early[key], 0)
  assert.equal(early.hops.length, 1)
  for (const key of ['status', 'what', 'endMs']) assert.ok(!(key in early.hops[0]))
  assert.equal(early.reasoningTokens, undefined)
  assert.equal(early.toolCalls, undefined)
  const gap = atTime(entry, start + 501)
  assert.equal(gap.hops[0].status, 503)
  assert.equal(gap.machine, undefined)
  assert.equal(atTime(entry, start + 510).machine, 'Foundry')
  assert.equal(atTime(entry, start + 2000), request)
  assert.deepEqual(decisions(log.values(), start, start + historyMs), [start, start + 40, start + 510, start + 2000])
})

test('a replay separates full, attempted and answering servers; speed needs a completed measurement', () => {
  const log = new Map()
  record(log, request)
  const during = project(log.values(), start + 700)
  assert.equal(during.fallbacks, 1)
  assert.equal(during.active, 1)
  const mac = during.nodes.get('server:mac:1')
  assert.deepEqual([mac.busy, mac.slots, mac.skipped, mac.count], [2, 2, 1, 0])
  assert.equal(during.nodes.get('server:proxy:2').rates.length, 0)
  assert.equal(during.nodes.get('server:spark:1').active, 0)
  assert.deepEqual([...during.edges.values()].map(e => e.type).sort(), ['failed', 'skipped', 'traffic', 'traffic'])
  const last = project(log.values(), start + 2000).nodes.get('server:proxy:2')
  assert.equal(last.cloud, true)
  assert.equal(last.rates[0].value, 100)
  assert.equal(project(log.values(), start + 2001 + trailMs).rows.length, 0)
})

test('an overlapping hedge is a single request, not a failed fallback', () => {
  const log = new Map()
  record(log, { ...request, path: [], hops: [{ ...request.hops[0], what: 'superseded', endMs: 900 }, request.hops[1]] })
  const both = project(log.values(), start + 800)
  assert.equal(both.active, 1)
  assert.equal(both.nodes.get('server:spark:1').active, 1)
  assert.equal(both.nodes.get('server:proxy:2').active, 1)
  const done = project(log.values(), start + 2000)
  assert.equal(done.fallbacks, 0)
  assert.equal(done.nodes.get('route:auto:code').count, 1)
})

test('a late active update cannot resurrect a completion, or change the frozen log', () => {
  const log = new Map(), pending = { ...request, status: 0, hops: [{ ...request.hops[0], endMs: undefined, what: '' }] }
  record(log, pending)
  const frozen = [...log.values()]
  record(log, request)
  record(log, pending)
  assert.equal(project(log.values(), start + 5000).active, 0)
  assert.equal(project(frozen, start + 5000).active, 1)
  assert.equal(project(frozen, start + 5000).rows[0].r.machine, 'Spark')
})

test('legacy records without hops do not manufacture dispatch times or missing speeds', () => {
  const log = new Map()
  record(log, { ...request, firstMs: 0, traceId: undefined, hops: undefined, path: undefined })
  assert.equal(project(log.values(), start + 1000).nodes.has('server:proxy:2'), false)
  const old = project(log.values(), start + 2001).nodes.get('server:proxy:2')
  assert.equal(old.rates.length, 0)
  assert.equal(old.slots, undefined)
})
