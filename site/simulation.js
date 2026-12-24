// A disposable fleet for the public demo. Only request metadata is kept, in this module.
const hour = 3600000
const iso = ms => new Date(ms).toISOString()
const ended = r => Date.parse(r.at) + r.ms
const unique = values => [...new Set(values.filter(Boolean))]
const deep = 'DeepSeek-V4.1-Flash', qwen = 'Qwen4-35B-A3B-4bit', small = 'Mistral-5-Nano-Q4_K_M', gemma = 'Gemma-5-27B-it-Q6_K'

function machine(name, memoryGB, engine, port, models) {
  const mac = name === 'studio'
  return {
    id: name, name, os: mac ? 'darwin' : 'linux', arch: name === 'tower' ? 'amd64' : 'arm64', memoryGB, online: true,
    servers: [{
      place: name + ':' + port, port, engine, name: { vllm: 'vLLM', mlx: 'MLX', llamacpp: 'llama.cpp' }[engine], shared: true, state: 'ready', load: { slots: 4, waiting: 0, running: 0 },
      count: models.length, ours: 0,
      models: models.map(([id, context, write]) => ({ id, context, kind: 'chat', loaded: true, speed: { write, read: write * 85 } })),
    }],
  }
}

function sampleHistory(all, tools) {
  const now = Date.now(), rows = []
  // Bursts of related requests, with heavier traffic during the last hour.
  for (let i = 0; i < 480; i++) {
    const age = i < 32 ? i / 32 : i < 200 ? 1 + 23 * ((i - 32) / 168) ** 1.4 : 24 + 696 * ((i - 200) / 280) ** 2
    const { m, s, x } = all[[0, 2, 0, 1, 2, 3, 0][i % 7]]
    const { name, id } = tools[i % tools.length]
    for (let j = 0; j <= i % 6; j++) {
      const input = 720 + (i * 353 + j * 2557) % 14400, out = 52 + (i * 479 + j * 197) % 790
      const firstMs = 82 + (i * 43 + j * 135) % 490
      const row = {
        at: iso(now - 12000 - age * hour - j * 11500), talk: 'sample-' + i, client: name, key: id,
        asked: x.id === deep ? 'coding' : x.id === small ? 'fast' : 'review', model: x.id, machine: m.name, place: s.place,
        in: input, cached: Math.floor(input * (j ? .8 : .45)), out, firstMs, ms: firstMs + Math.round(out * 1000 / x.speed.write), status: 200,
      }
      if (i % 73 === 16 && !j) Object.assign(row, { status: 503, error: 'The server stopped responding', ms: 30000, firstMs: 0, in: 0, cached: 0, out: 0 })
      if (i % 9 === 4 && j === 0) row.again = { tokens: 280, what: 'a prefix', why: 'gone', after: 120 }
      rows.push(row)
    }
  }
  return rows.sort((a, b) => b.at.localeCompare(a.at))
}

function totals(rows, name) {
  const sum = key => rows.reduce((n, r) => n + r[key], 0)
  const ok = rows.filter(r => !r.error)
  const elapsed = ok.reduce((n, r) => n + r.ms - r.firstMs, 0)
  return {
    name, requests: rows.length, conversations: unique(rows.map(r => r.talk)).length, failed: rows.length - ok.length,
    in: sum('in'), out: sum('out'), cached: sum('cached'), fresh: sum('in') - sum('cached'), cost: 0,
    firstMs: Math.round(sum('firstMs') / (ok.length || 1)), write: Math.round(sum('out') * 1000 / (elapsed || 1)),
  }
}

function groups(rows, key) {
  const by = new Map()
  for (const row of rows) {
    if (!by.has(row[key])) by.set(row[key], [])
    by.get(row[key]).push(row)
  }
  return [...by].map(([name, items]) => ({ ...totals(items, name), items }))
}

function history(rows, q, whole) {
  const search = q.get('search')?.toLowerCase()
  const keys = { name: 'asked', tool: 'client', model: 'model', conversation: 'talk' }
  const matches = rows.filter(r =>
    Object.entries(keys).every(([k, field]) => !q.get(k) || r[field] === q.get(k)) &&
    (!q.get('again') || r.again) && (!q.get('trial') || (r.asked === q.get('trial') && r.trial === 'new')) &&
    (!search || [r.asked, r.client, r.model, r.machine, r.error].join(' ').toLowerCase().includes(search)))
  const items = whole ? groups(matches, 'talk').map(({ name, items, ...stats }) => ({
    ...stats, id: name, client: items[0].client, at: items.at(-1).at,
    last: iso(items.reduce((last, r) => Math.max(last, ended(r)), 0)),
    names: unique(items.map(r => r.asked)), models: unique(items.map(r => r.model)), again: items.reduce((n, r) => n + (r.again?.tokens || 0), 0),
  })) : matches
  const failed = items.filter(r => r.error || r.failed)
  const result = q.get('failed') ? failed : items
  if (q.get('sort') === 'first') result.sort((a, b) => b.firstMs - a.firstMs)
  if (q.get('sort') === 'slow') result.sort((a, b) => b.ms - a.ms)
  return {
    [whole ? 'conversations' : 'requests']: result.slice(0, +(q.get('limit') || 50)), total: result.length, failed: failed.length,
    names: unique(rows.map(r => r.asked)), tools: unique(rows.map(r => r.client)), models: unique(rows.map(r => r.model)),
  }
}

function usage(rows, hours) {
  const step = hours === 1 ? 120000 : hours === 24 ? hour / 2 : hours === 168 ? 3 * hour : 24 * hour
  const zone = new Date().getTimezoneOffset() * 60000
  const from = Math.floor((Date.now() - zone) / step) * step + zone - hours * hour
  const buckets = Array.from({ length: hours * hour / step + 1 }, () => [])
  for (const r of rows) buckets[Math.floor((Date.parse(r.at) - from) / step)].push(r)
  const by = key => groups(rows, key).map(({ items, ...stats }) => stats).sort((a, b) => b.requests - a.requests)
  return {
    requests: rows.length, cost: 0, clients: by('client'), models: by('model'), runs: [],
    series: buckets.map((items, i) => ({ at: iso(from + step * i), ...totals(items) })),
  }
}

export function createSimulation(start = {}) {
  const machines = [
    machine('spark-01', 121, 'vllm', 8000, [[deep, 1048576, 74]]),
    machine('studio', 64, 'mlx', 8080, [[qwen, 262144, 56]]),
    machine('tower', 96, 'llamacpp', 8081, [[small, 131072, 108], [gemma, 131072, 41]]),
  ]
  const all = machines.flatMap(m => m.servers.flatMap(s => s.models.map(x => ({ m, s, x }))))
  const aliases = [
    { name: 'coding', targets: [deep, qwen], spill: true },
    { name: 'fast', targets: [small, qwen], spill: true },
    { name: 'review', targets: [qwen, gemma], spill: true },
  ]
  const tools = [{ id: 'codex', name: 'Codex' }, { id: 'claude', name: 'Claude Code' }, { id: 'cursor', name: 'Cursor' }]
  if (start.primary === 'studio') aliases[0].targets.reverse()
  for (const m of machines) if (m.name === start.offline) m.online = false
  const rules = new Map([['all', { tokens: 5000000, atOnce: 8, perMinute: 60 }], ['each', { atOnce: 4 }], ['codex', { tokens: 2000000 }]])
  const auto = { code: [deep], reasoning: [qwen], vision: [gemma], quick: [small], chat: [qwen] }, overrides = new Map()
  const log = sampleHistory(all, tools), pending = new Set()
  const recent = hours => {
    const start = iso(Date.now() - hours * hour)
    return log.filter(r => r.at >= start)
  }
  let sequence = 0

  function limits() {
    const midnight = new Date().setHours(0, 0, 0, 0), today = log.filter(r => Date.parse(r.at) >= midnight)
    const row = (id, match, attrs = {}) => {
      const rows = today.filter(match), ok = rows.filter(r => !r.error)
      const use = {
        now: [...pending].filter(match).length, minute: ok.filter(r => Date.parse(r.at) > Date.now() - 60000).length,
        tokens: ok.reduce((n, r) => n + r.in - r.cached + r.out, 0), refused: rows.filter(r => r.status === 429).length,
        cloud: 0, money: 0, month: 0,
      }
      return { id, ...attrs, ...rules.get(id), use }
    }
    return {
      all: row('all', () => true), each: { id: 'each', ...rules.get('each') }, near: [], ends: iso(new Date().setHours(24, 0, 0, 0)),
      keys: tools.map(t => row(t.id, r => r.key === t.id, { ...t, kind: 'key', hint: 'demo' })),
      machines: machines.map(m => row('machine ' + m.id, r => r.machine === m.name, { name: m.name, here: m.online, kind: 'machine' })),
      models: all.map(({ m, s, x }) => row('model ' + x.id.toLowerCase(), r => r.model === x.id, { name: x.id, here: m.online && s.shared, kind: 'model' })),
    }
  }

  function full(row, defaults = {}) {
    return [['tokens', 'tokens'], ['perMinute', 'minute'], ['atOnce', 'now']].some(([k, field]) => {
      const cap = row[k] || defaults[k]
      return cap > 0 && row.use[field] >= cap
    })
  }

  function resolve(targets, board) {
    const path = []
    for (const [choice, target] of targets.entries()) {
      const kind = target.split(':')[1] || 'code'
      const chosen = auto[kind] || [], picked = overrides.has(kind) ? overrides.get(kind) : chosen
      const ids = /^auto(:|$)/i.test(target) ? [...picked.flatMap(t => {
        const m = machines.find(m => m.name.toLowerCase() === t.toLowerCase())
        return m ? m.servers.flatMap(s => s.models.map(x => x.id)) : [t]
      }), ...all.map(p => p.x.id)] : [target]
      for (const id of unique(ids)) {
        const match = all.find(({ m, x }) => [x.id, m.name + '/' + x.id, m.name].some(s => s.toLowerCase() === id.toLowerCase()))
        if (!match) { path.push({ model: id, what: 'was unavailable' }); continue }
        const { m, s, x } = match
        const blocked = full(board.all) || full(board.machines.find(r => r.name === m.name)) || full(board.models.find(r => r.name === x.id))
        const what = !m.online ? 'was offline' : !s.shared ? 'was disabled' : blocked ? 'reached a limit' : ''
        if (!what) return { ...match, choice, path }
        path.push({ machine: m.name, model: x.id, what })
      }
    }
    return { path, choice: -1 }
  }

  function snapshot() {
    const board = limits(), day = recent(24)
    for (const { m, s, x } of all) {
      s.ours = [...pending].filter(r => r.place === s.place).length
      const exhausted = [board.all, board.machines.find(r => r.name === m.name), board.models.find(r => r.name === x.id)]
        .some(r => r.tokens > 0 && r.use.tokens >= r.tokens)
      x.spent = exhausted ? 'The daily token limit has been reached.' : ''
    }
    for (const r of [board.all, ...board.keys, ...board.machines, ...board.models]) {
      if (r.tokens > 0 && r.use.tokens >= .8 * r.tokens) {
        const spent = r.use.tokens >= r.tokens
        board.near.push({ of: r.kind === 'key' ? 'key ' + r.id : r.id, limit: 'tokens',
          state: spent ? 'full' : 'near', text: spent ? ' reached its daily token limit.' : ' has used over 80% of its tokens today.' })
      }
    }
    const names = aliases.map(a => {
      const { m, s, x, choice, path } = resolve(a.targets, board)
      const requests = day.filter(r => r.asked === a.name)
      const now = {}
      for (const r of pending) if (r.asked === a.name) now[r.place + ' ' + r.model] = 1
      return {
        ...a, choice, model: x?.id, machine: m?.name, place: s?.place, now,
        state: choice < 0 ? (path.some(p => p.what.includes('limit')) ? 'spent' : 'down') : choice ? 'fallback' : 'ready',
        why: path.length ? (path[0].machine || path[0].model) + ' ' + path[0].what + '.' : '',
        use: { tools: unique(requests.map(r => r.client)), failed: requests.filter(r => r.error).length },
      }
    })
    const picks = Object.keys(auto).map(kind => {
      const { m, x } = resolve(['auto:' + kind], board), targets = overrides.has(kind) ? overrides.get(kind) : auto[kind] || []
      return { kind, model: x?.id, machine: m?.name, targets, target: targets[0] }
    })
    const autoNow = Object.fromEntries([...pending].filter(r => r.asked === 'auto').map(r => [r.place + ' ' + r.model, 1]))
    return { aliases: names, machines, board, auto: picks, autoNow, recent: day.slice(0, 32).reverse(), problems: day.filter(r => r.error).slice(0, 4) }
  }

  function trialRows(alias) {
    const since = Date.parse(alias.trial.since)
    return log.filter(r => r.trial && r.asked === alias.name && ended(r) >= since)
  }
  async function send(asked, key, play) {
    const board = limits(), tool = board.keys.find(t => t.id === key)
    const alias = aliases.find(a => a.name === asked)
    const trial = alias?.trial
    const test = trial && trialRows(alias).length % (100 / trial.share) === 0
    const targets = alias?.targets || [asked]
    const { m, s, x, path } = resolve(test ? [trial.model, ...targets] : targets, board)
    const denied = tool && (full(tool, board.each) || (tool.until && Date.parse(tool.until) < Date.now()) ||
      (tool.models?.length && !tool.models.includes(asked)))
    const n = ++sequence
    const r = {
      asked, key, client: tool?.name || 'Try', talk: 'demo-' + n, path, status: 200, machine: m?.name, place: s?.place,
      model: x?.id, in: 0, out: 0, cached: 0, firstMs: 0, ms: 0,
      trial: trial ? (test && !path.length ? 'new' : 'usual') : undefined,
    }
    if (denied || !x) {
      if (denied) Object.assign(r, { machine: '', place: '', model: '', path: [] })
      r.status = denied || path.some(p => p.what.includes('limit')) ? 429 : 503
      r.error = denied ? 'Check the limits and allowed models for ' + tool.name : r.status === 429 ? 'No model has capacity under the current limits' : 'No model is available'
    } else {
      r.in = 940 + (n * 1171) % 7800
      r.cached = Math.floor(r.in * .68)
      r.out = 95 + (n * 97) % 530
      r.firstMs = 80 + (n * 53) % 260
      pending.add(r)
      try { await play?.(r, x) } finally { pending.delete(r) }
      r.ms = r.firstMs + Math.round(r.out * 1000 / x.speed.write)
    }
    // Playback is compressed. End the simulated work now, not several seconds in the future.
    r.at = iso(Date.now() - r.ms)
    log.unshift(r)
    return r
  }

  async function api(method, path, body) {
    const [route, query] = path.split('?'), q = new URLSearchParams(query)
    const hours = Math.min(720, Math.max(1, Number(q.get('hours')) || 24))
    if (route === '/requests' || route === '/conversations') {
      const today = new Date().setHours(0, 0, 0, 0), yesterday = new Date(today).setDate(new Date(today).getDate() - 1)
      const rows = q.has('conversation') ? log : q.get('day') === 'yesterday' ? log.filter(r => Date.parse(r.at) >= yesterday && Date.parse(r.at) < today) : recent(hours)
      return history(rows, q, route === '/conversations')
    }
    if (route === '/usage') return usage(recent(hours), hours)
    if (route === '/aliases' && method === 'PUT') {
      const { name, targets, spill } = body
      if (/^auto(:|$)/i.test(name)) throw new Error('auto is reserved for automatic routing.')
      if (!targets.length) throw new Error('Choose a model for this name.')
      const i = aliases.findIndex(a => a.name === name)
      aliases.splice(i < 0 ? aliases.length : i, i < 0 ? 0 : 1, { name, targets: [...targets], spill })
    } else if (route.startsWith('/aliases/') && method === 'DELETE') {
      const i = aliases.findIndex(a => a.name === decodeURIComponent(route.slice(9)))
      if (i >= 0) aliases.splice(i, 1)
    } else if (route === '/auto') overrides.set(body.kind, body.targets || (body.target ? [body.target] : []))
    else if (route === '/share') all.find(({ s }) => s.place === body.place).s.shared = body.on
    else if (route === '/limits' || route.startsWith('/keys/')) {
      const id = body.id || route.slice(6)
      if (route.startsWith('/keys/') && !body.name.trim()) throw new Error('Give the client a name.')
      rules.set(id, { ...body })
    } else if (route === '/trial') {
      const a = aliases.find(a => a.name === q.get('name'))
      if (method === 'DELETE') delete a.trial
      else if (method === 'PUT') a.trial = { since: a.trial?.model === body.model ? a.trial.since : iso(Date.now()), ...body }
      else {
        const rows = trialRows(a)
        return { ...a.trial, tried: totals(rows.filter(r => r.trial === 'new'), a.trial.model), usual: totals(rows.filter(r => r.trial === 'usual'), a.targets[0]) }
      }
    } else throw new Error('That action requires a connected gateway.')
  }

  let csvUrl
  function csv(hours) {
    const keys = ['at', 'client', 'asked', 'model', 'machine', 'status', 'in', 'cached', 'out', 'firstMs', 'ms']
    const cell = value => '"' + String(value ?? '').replace(/^\s*[=+@-]/, "'$&").replaceAll('"', '""') + '"'
    const text = [keys.join(','), ...recent(hours).map(r => keys.map(k => cell(r[k])).join(','))].join('\r\n')
    if (csvUrl) URL.revokeObjectURL(csvUrl)
    return csvUrl = URL.createObjectURL(new Blob([text], { type: 'text/csv' }))
  }

  async function compare(to, prompt, signal, onText) {
    let text
    const r = await send(to, 'try', async (r, x) => {
      text = answer(prompt, x.id === deep || x.id === gemma)
      r.in = Math.ceil(prompt.length / 4)
      r.cached = 0
      r.out = Math.ceil(text.length / 4)
      if (!matchMedia('(prefers-reduced-motion: reduce)').matches) {
        for (let i = 0; i < text.length; i += 9) {
          await new Promise(done => setTimeout(done, i ? 4200 / x.speed.write : r.firstMs))
          signal.throwIfAborted()
          onText(text.slice(0, i + 9))
        }
      }
      signal.throwIfAborted()
    })
    if (r.error) throw new Error(r.error)
    return { r, text, first: r.firstMs, ms: r.ms, in: r.in, out: r.out }
  }

  return {
    snapshot, send, compare, api, csv,
    toggle(id) { const machine = machines.find(m => m.id === id); machine.online = !machine.online },
  }
}

function answer(prompt, variant) {
  if (/reverse.*string/i.test(prompt)) return variant
    ? 'func reverse(s string) string {\n    r := []rune(s)\n    for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {\n        r[i], r[j] = r[j], r[i]\n    }\n    return string(r)\n}\n\nThis reverses code points. Use a grapheme splitter to keep multi-part emoji together.'
    : 'import "slices"\n\nfunc reverse(s string) string {\n    chars := []rune(s)\n    slices.Reverse(chars)\n    return string(chars)\n}\n\nGo 1.21 or later. A single-rune emoji stays intact. Joined emoji need grapheme-aware reversal.'
  if (/bat and a ball/i.test(prompt)) return variant
    ? 'The ball costs 5¢. Subtract the extra dollar from $1.10 and split the remaining 10¢ equally. The tempting 10¢ answer would make the bat $1.10, bringing the total to $1.20.'
    : 'Let x be the price of the ball. Then x + (x + 1) = 1.10, so x = 0.05. The usual mistake is to forget that the price of the ball appears twice.'
  if (/test before we ship/i.test(prompt)) return variant
    ? 'Tests catch mistakes while the changes are still fresh. They let us check the parts of the app that customers rely on. When something breaks, a failing test shows us where to look. That makes it easier to fix the problem before anyone runs into it.'
    : 'Imagine a checkout change that breaks refunds. A test can catch that before the first customer does. We keep the test so the bug stays fixed. Over time, those checks give us confidence to ship more often.'
  if (/^(hi|hello|hey)\b/i.test(prompt)) return variant ? 'Hello! How can I help?' : 'Hi there! What are you working on?'
  return 'This is a simulated reply. Choose Code, Reasoning, or Writing above to compare sample answers. Your prompt stays in this tab.'
}
