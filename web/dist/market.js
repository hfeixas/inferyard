// The gateway caches engine builds; weights stream straight through to one machine.
import { api, code, count, demo, dialog, h, icon, offered, page, plural, span, state, status, sure, toast } from './ui.js'
import { marketLink, serviceRow } from './machines.js'
import { useFor } from './models.js'

const size = n => n >= 1e9 ? +(n / 1e9).toFixed(2) + ' GB' : n >= 1e6 ? +(n / 1e6).toFixed(1) + ' MB' : Math.max(1, Math.round(n / 1e3)) + ' KB'
const speedText = bps => bps >= 1e9 ? +(bps / 1e9).toFixed(2) + ' GB/s' : bps >= 1e6 ? +(bps / 1e6).toFixed(1) + ' MB/s' : Math.max(1, Math.round(bps / 1e3)) + ' KB/s'
const platform = e => `${e.os === 'darwin' ? 'macOS' : 'Linux'} · ${e.arch === 'amd64' ? 'x64' : e.arch}`
const label = e => `${e.name} · ${e.optimization}`
const modelFormats = ['GGUF', 'MLX', 'Safetensors']
const formats = e => e.formats || ['GGUF']
const supports = (e, file) => !e || formats(e).includes(file.format || 'GGUF')
const draftRepos = ['Qwen3.8-27B', 'Qwen3.6-35B-A3B', 'Ornith-1.5-122B', 'Qwen3.8-Flash-Next', 'Qwen4-35B-A3B', 'Flint', 'Inkling-2-Mini'].map(name => 'incoai/' + name + '-DFlash2')
const starterQueries = {
  GGUF: ['Qwen3', 'Llama-3.3', 'Gemma-3', 'DeepSeek', 'Mistral'],
  MLX: ['Qwen', 'Llama', 'Gemma', 'DeepSeek', 'Mistral'],
  Safetensors: ['Qwen', 'Llama', 'DeepSeek', 'Mistral'],
}
const quantTag = name => name.match(/(?:IQ\d_[A-Z0-9]+|Q\d(?:_[A-Z0-9]+)*|BF16|FP16|F16|F32|FP8|INT4|INT8|\b[48]bit\b)/i)?.[0]?.toUpperCase() || ''
const option = (value, text, selected) => h('option', { value, selected: value === selected }, text)
const link = (href, text) => h('a.small', { href, target: '_blank', rel: 'noopener noreferrer' }, text)
const hubURL = id => 'https://huggingface.co/' + id
const busy = job => job && !job.done
const transferBusy = data => busy(data?.transfer) || (busy(data?.operation) && ['push', 'model'].includes(data.operation.action))
const controlBusy = data => busy(data?.control) || (busy(data?.operation) && !['push', 'model'].includes(data.operation.action))
const allJobs = data => {
  if (!data) return []
  const seen = new Set(), out = []
  for (const job of [data.download, data.transfer, data.control, data.operation]) {
    if (job && !seen.has(job.id)) { seen.add(job.id); out.push(job) }
  }
  return out
}
const problem = message => message && h('p.err', { role: 'alert' }, message)
const machineQuery = id => '?machine=' + encodeURIComponent(id)
const jump = id => { const el = document.getElementById(id); el?.scrollIntoView({ block: 'start' }); el?.focus({ preventScroll: true }) }

let view, hub, timer, refreshID = 0
export function leaveMarket(signedOut = false) {
  clearTimeout(timer); refreshID++; view = null
  if (signedOut) hub = null
}

async function refresh(v) {
  clearTimeout(timer)
  const turn = ++refreshID
  try {
    const data = await api('GET', '/market' + machineQuery(v.id))
    if (turn !== refreshID) return
    if (!v.data && !v.sending) {
      for (const job of allJobs(data)) if (job.done && !job.error) v.hidden.add(job.id)
    }
    v.data = data; v.problem = ''
    const d = data.device
    if (d?.enabled) {
      const launch = d.run || d.saved
      if (!d.engines.includes(v.engine)) v.engine = launch?.engine || d.engines[0] || ''
      if (!d.models.some(f => f.sha256 === v.model)) v.model = launch?.model || ''
      if (!d.models.some(f => f.sha256 === v.draft)) v.draft = launch?.draft || ''
      if (!v.context) v.context = launch?.context || 4096
      const settled = v.pending && allJobs(data).find(j => j.done && j.id === v.pending.id)
      if (settled) {
        if (!settled.error) {
          if (v.pending.file && v.pending.previous === v.model) selectWeights(v, d, v.pending.file)
          if (v.pending.engine && v.pending.previous === v.engine) v.engine = v.pending.engine
        }
        v.pending = null
      }
    }
  } catch (e) {
    if (turn !== refreshID) return
    v.problem = e.message
  }
  const starting = v.data?.device?.services?.some(s => s.state === 'starting' || s.state === 'stopping')
  const activeJob = allJobs(v.data).some(busy)
  timer = setTimeout(() => refresh(v), activeJob || starting ? 900 : 8000)
  page.render()
}

async function change(v, action, body = {}) {
  if (v !== view || v.sending) return
  const previous = action === 'model' ? v.model : v.engine
  for (const job of allJobs(v.data)) if (job.done && !job.error) v.hidden.add(job.id)
  v.sending = true; v.error = ''; page.render()
  let startedID = ''
  try {
    const path = '/market' + machineQuery(action === 'download' ? '' : v.id)
    if (action === 'cancel') await api('DELETE', path + '&id=' + encodeURIComponent(body.id))
    else if (action === 'cancel-download') await api('DELETE', '/market?id=' + encodeURIComponent(body.id))
    else if (action === 'uncache') {
      await api('DELETE', '/market/cache?engine=' + encodeURIComponent(body.engine))
      toast('Removed cached archive from gateway')
    } else {
      const { id } = await api('POST', path, { action, ...body })
      startedID = id
      if (action === 'model' || action === 'push') v.pending = { id, previous, ...body }
    }
  } catch (e) { v.error = e.message }
  if (v === view) {
    await refresh(v)
    v.sending = false
    page.render()
    if (v === view && !['cancel', 'cancel-download', 'uncache'].includes(action)) {
      const job = allJobs(v.data).find(j => j.id === startedID) || (action === 'download' ? v.data.download : v.data.operation)
      const feedback = document.querySelector('.market>.err') || (job && document.querySelector(`.transfer[data-key="${CSS.escape(job.id)}"]`))
      if (feedback && feedback.getBoundingClientRect().top < document.getElementById('workspace').getBoundingClientRect().top) feedback.scrollIntoView({ block: 'start' })
    }
  }
}

const jobWords = { download: 'Downloading to gateway', push: 'Pushing engine', model: 'Downloading to device', serve: 'Waiting for the model to answer', start: 'Starting service', stop: 'Stopping service', restart: 'Restarting service', recovery: 'Saving crash recovery settings', remove: 'Removing model', 'remove-engine': 'Removing engine' }
const finished = { download: 'Verified on gateway', push: 'Engine installed', model: 'Model installed', serve: 'Model answered', start: 'Service started', stop: 'Service stopped', restart: 'Service restarted', recovery: 'Crash recovery settings saved', remove: 'Model removed', 'remove-engine': 'Engine removed' }
function progress(v, job) {
  if (!job || v.hidden.has(job.id)) return null
  const installing = job.action === 'push' && job.bytes >= job.total
  const message = job.done ? job.error || finished[job.action] : installing ? 'Installing on device' : jobWords[job.action]
  const transferring = !job.done && job.total > 0
  const pct = transferring && job.bytes > 0 ? ` (${Math.min(99, Math.floor(job.bytes / job.total * 100))}%)` : ''
  const pace = transferring && job.bps > 0 && !installing ? ` · ${speedText(job.bps)}` : ''
  const leftSec = transferring && job.bps > 0 && job.total > job.bytes && !installing ? Math.round((job.total - job.bytes) / job.bps) : 0
  const eta = leftSec >= 1 ? ` · ~${span(leftSec * 1000)} left` : ''
  return h('.transfer', { 'data-key': job.id }, h('div', h('div', { role: 'status' }, status(job.done ? job.error ? 'failing' : 'ready' : 'loading', message)),
    job.total > 0 && h('p.small.soft', job.label, transferring && ` · ${size(job.bytes)} of ${size(job.total)}${pct}${pace}${eta}`),
    transferring && h('progress', { max: job.total, value: job.bytes, 'aria-label': message })),
  job.done ? h('button.only.plain', { 'aria-label': 'Dismiss ' + message, onclick: () => { v.hidden.add(job.id); page.render() } }, icon('close')) :
    h('button', { disabled: v.sending, onclick: () => change(v, job.action === 'download' ? 'cancel-download' : 'cancel', { id: job.id }) }, 'Cancel'))
}

const requirements = e => e.name === 'KoboldCpp' ? (e.os === 'linux' ? 'AVX2 CPU. ' : 'Apple Silicon. ') + 'Requires an executable temporary directory.' :
  e.os === 'darwin' ? 'Apple Silicon with macOS 13.3 or later.' : `OpenSSL 3, libgomp, libstdc++ and glibc ${e.arch === 'amd64' ? '2.34' : '2.38'} or later.${e.optimization === 'Vulkan' ? ' Requires a Vulkan GPU and driver.' : ''}`
function selectWeights(v, d, file) {
  const installed = v.data.engines.filter(e => d.engines.includes(e.id))
  if (file.format === 'DFlash2') {
    v.draft = file.sha256
    v.engine = installed.find(e => e.name === 'Splash')?.id || v.engine
  } else {
    v.model = file.sha256
    if (!installed.some(e => e.id === v.engine && supports(e, file))) v.engine = installed.find(e => supports(e, file))?.id || v.engine
  }
}

function findWeights(format, repo = '') {
  view.models = true
  hub.format = format
  hub.query = repo
  browse()
  jump('hub-search')
}

const matches = (e, m) => e.os === m?.os && e.arch === m?.arch
const platformID = e => `${e.os}/${e.arch}`
const engineIcons = {
  inferd: 'pulse', KoboldCpp: 'gem', 'llama.cpp': 'llama', 'mistral.rs': 'wind', 'mlx-serve': 'server',
  Ollama: 'alpaca', oMLX: 'orbit', SGLang: 'branches', Splash: 'drop', TensorFold: 'fold', vLLM: 'peaks'
}

function engineRow(v, m, d, builds, all) {
  const { cached, download } = v.data
  const installed = e => d?.enabled && d.engines.includes(e.id)
  const local = builds.filter(e => matches(e, m))
  const preferred = local.length ? local : builds
  const name = builds[0].name
  const e = builds.find(b => b.id === v.builds.get(name)) || preferred.find(b => b.id === v.engine) ||
    preferred.find(installed) || preferred.find(b => cached.includes(b.id)) || preferred[0]
  const ready = cached.includes(e.id), onDisk = installed(e)
  const canPush = matches(e, m) && d?.enabled
  const tBusy = transferBusy(v.data), cBusy = controlBusy(v.data)
  const allowed = ready ? canPush && !tBusy : !busy(download)
  const action = ready ? 'push' : 'download'
  const apply = () => change(v, action, { engine: e.id })
  const activeOnDevice = onDisk && d?.run?.engine === e.id
  const description = `${label(e)} for ${platform(e)}`
  const title = !ready ? `Download ${description} to gateway · ${size(e.size)}` :
    canPush ? `Push to device: ${description}` : `Cached on gateway: ${description}. Choose a compatible managed device.`
  const expanded = v.info === name
  const choose = ev => { v.builds.set(name, ev.target.value); page.render() }
  const buildOption = b => option(b.id, b.optimization + (all ? ` · ${platform(b)}` : '') +
    (installed(b) ? ' · Installed' : cached.includes(b.id) ? ' · Cached' : ''), e.id)
  return h('.build', { 'data-key': name },
    h('.engine-name', icon(engineIcons[name] || 'chip'), h('div', h('h3', name), h('span.small.soft', formats(e).join(' / '), e.image && ' · Docker'))),
    h('.backend', builds.length === 1 ? h('span', e.optimization, all && ` · ${platform(e)}`) :
      h('select', { 'aria-label': `Build for ${name}`, title: description, onchange: choose }, builds.map(buildOption))),
    h('button.only.plain.build-info', { 'aria-label': `Requirements and source for ${name}`, title: 'Requirements and source', 'aria-expanded': String(expanded),
      onclick: () => { v.info = expanded ? '' : name; page.render() } }, icon('info')),
    onDisk ? h('button.plain.installed', { 'aria-label': `Use installed ${description}`, title: 'Select for serving',
      onclick: () => { v.engine = e.id; page.render(); jump('serve') } }, icon('check'), 'Installed') :
      h('button.build-action' + (ready && allowed ? '.main' : ''), { disabled: !allowed || v.sending, 'aria-label': title, title, onclick: apply },
        !ready ? [icon('save'), size(e.size)] : canPush ? [icon('up'), 'Push'] : [icon('check'), 'Cached']),
    expanded && h('.build-detail', h('b', e.optimization), ` · ${platform(e)} · ${e.version} · ${size(e.size)}`,
      h('p', e.requirements || requirements(e)),
      h('.build-links',
        link(e.url, e.image ? 'Docker Hub' : 'GitHub release'),
        ready && h('button.link', { type: 'button', disabled: v.sending || busy(download) || tBusy, onclick: () => confirm(v, `Remove cached ${e.name} archive?`, `Delete ${size(e.size)} (${label(e)}) from the gateway cache. Installed devices keep their copies.`, 'Remove from cache', 'uncache', { engine: e.id }) }, 'Remove gateway cache'),
        onDisk && !activeOnDevice && h('button.link', { type: 'button', disabled: v.sending || cBusy, onclick: () => confirm(v, `Remove ${e.name} from ${m.name}?`, `Uninstall ${description} from ${m.name}.` + (d.saved?.engine === e.id ? ' The saved deployment depends on this engine and will be cleared.' : ''), 'Remove engine', 'remove-engine', { engine: e.id }) }, 'Remove from device'),
        onDisk && e.image && h('button.link', { type: 'button', disabled: !allowed || v.sending, onclick: apply }, ready ? 'Push image again' : 'Download image again')),
      h('details', h('summary', e.image ? 'Manifest SHA-256' : 'SHA-256'), h('code', e.sha256))))
}

function engines(v, m, d) {
  const platforms = new Map(v.data.engines.map(e => [platformID(e), platform(e)]))
  const target = m && platforms.has(platformID(m)) ? platformID(m) : ''
  const scope = v.platform ?? target
  const needle = (v.search || '').trim().toLowerCase()
  const installedSet = new Set(d?.enabled ? d.engines : []), cachedSet = new Set(v.data.cached || [])
  const available = v.data.engines.filter(e => !scope || platformID(e) === scope)
  const groups = new Map()
  let totalBuilds = 0
  for (const e of available) {
    if (v.buildFormat && !formats(e).includes(v.buildFormat)) continue
    if (v.buildState === 'installed' && !installedSet.has(e.id)) continue
    if (v.buildState === 'cached' && !cachedSet.has(e.id)) continue
    if (needle && !`${e.name} ${e.optimization} ${formats(e).join(' ')} ${e.version} ${e.image ? 'docker' : ''}`.toLowerCase().includes(needle)) continue
    if (!groups.has(e.name)) groups.set(e.name, [])
    groups.get(e.name).push(e)
    totalBuilds++
  }
  const names = [...groups.keys()].sort((a, b) => a.localeCompare(b))
  const builds = v.buildName ? names.filter(name => name === v.buildName) : names
  const shownBuilds = builds.reduce((n, name) => n + (groups.get(name)?.length || 0), 0)
  const filtered = v.buildName || v.buildFormat || v.buildState || needle
  const chip = (active, text, onclick) => h('button', { type: 'button', 'aria-pressed': String(active), onclick }, text)
  const cacheSummary = v.data.cacheBytes > 0 && `${plural(cachedSet.size, 'build')} cached on gateway (${size(v.data.cacheBytes)})`
  return [
    h('.build-tools', h('select', { 'aria-label': 'Platform', onchange: e => {
      v.platform = e.target.value; v.buildName = ''; page.render()
    } }, option('', 'All platforms', scope), [...platforms].map(([id, name]) => option(id, name, scope))),
    h('button.only.plain', { title: 'More engine filters', 'aria-label': 'More engine filters', 'aria-expanded': String(!!v.filters), onclick: () => { v.filters = !v.filters; page.render() } }, icon('filter'))),
    h('.market-toolbar',
      h('label.search.market-search', h('span.sr', 'Search engines'), icon('find'),
        h('input', { type: 'search', value: v.search || '', 'data-key': 'engine-search', placeholder: 'Search engines, CUDA, Metal, Docker…', autocomplete: 'off',
          oninput: e => { v.search = e.target.value; page.render() } })),
      h('.chips.market-chips', { role: 'group', 'aria-label': 'Quick filters' },
        chip(!v.buildFormat && !v.buildState, 'All', () => { v.buildFormat = v.buildState = ''; page.render() }),
        modelFormats.map(f => chip(v.buildFormat === f, f, () => { v.buildFormat = v.buildFormat === f ? '' : f; page.render() })),
        d?.enabled && installedSet.size > 0 && chip(v.buildState === 'installed', `Installed (${installedSet.size})`, () => { v.buildState = v.buildState === 'installed' ? '' : 'installed'; page.render() }),
        cachedSet.size > 0 && chip(v.buildState === 'cached', `Cached (${cachedSet.size})`, () => { v.buildState = v.buildState === 'cached' ? '' : 'cached'; page.render() }))),
    v.filters && h('.market-filters',
      h('select', { 'aria-label': 'Filter builds by engine', onchange: e => { v.buildName = e.target.value; page.render() } },
        option('', 'All engines', v.buildName || ''), names.map(name => option(name, name, v.buildName))),
      h('select', { 'aria-label': 'Filter engines by model format', onchange: e => { v.buildFormat = e.target.value; v.buildName = ''; page.render() } },
        option('', 'All formats', v.buildFormat || ''), modelFormats.map(f => option(f, f, v.buildFormat)))),
    h('.market-meta',
      h('p.small.soft', `${plural(builds.length, 'engine')} · ${plural(shownBuilds || totalBuilds, 'verified build')}`, cacheSummary && ` · ${cacheSummary}`),
      filtered && h('button.link.small', { type: 'button', onclick: () => { v.buildName = v.buildFormat = v.buildState = v.search = ''; page.render() } }, 'Clear filters')),
    m && !target && h('p.note', `No builds for ${platform(m)}. You can cache builds for other devices.`),
    m && target && scope !== target && h('button.link.small', { onclick: () => { v.platform = target; v.buildName = ''; page.render() } }, icon('server'), `Show only ${platform(m)}`),
    !builds.length ? h('p.note', 'No matching builds. Clear the search or change the platform or format.') :
      h('.panel.market-list', builds.map(name => engineRow(v, m, d, groups.get(name), !scope)))]
}

function catalog(v, m, d) {
  const tab = (models, glyph, name) => h('button', { 'aria-pressed': String(v.models === models), onclick: () => {
    v.models = models
    if (models && !hub.results && !hub.loading && !hub.repo) browse()
    else page.render()
  } }, icon(glyph), name)
  return h('section.market-source', { 'aria-label': 'Catalog', id: 'builds', tabindex: -1 },
    h('h2.sr', v.models ? 'Hugging Face models' : 'Inference engines'),
    h('.seg', { role: 'group', 'aria-label': 'Browse' }, tab(false, 'chip', 'Engines'), tab(true, 'layers', 'Models')),
    v.models ? models(v, m, d) : engines(v, m, d))
}

async function browse(repo = '') {
  const hstate = hub, turn = ++hub.turn
  Object.assign(hub, { repo, loading: true, error: '', files: null, fileFilter: '' })
  if (!repo) { hub.searched = hub.query.trim(); hub.results = null }
  page.render()
  try {
    const entries = await api('GET', '/market/hub?format=' + hub.format + '&' + (repo ? 'repo=' + encodeURIComponent(repo) : 'q=' + encodeURIComponent(hub.searched)))
    if (hub !== hstate || turn !== hub.turn) return
    if (repo) hub.files = entries
    else hub.results = entries
  } catch (e) {
    if (hub !== hstate || turn !== hub.turn) return
    hub.error = e.message
  }
  hub.loading = false
  if (view) page.render()
}

function memoryFit(m, bytes, file) {
  if (!m?.memoryGB) return null
  const ram = m.memoryGB * 2 ** 30
  const engram = file?.format === 'MLX' && /deepseek[-_.]?v?4\.?1/i.test(file.repo) && bytes > 260 * 2 ** 30
  if (bytes >= ram) return h('p.market-warn', engram ? `${size(bytes)} on disk (includes SSD Engram tables) · check resident RAM fit for ${m.memoryGB} GB` : `Larger than ${m.memoryGB} GB device RAM`)
  if (bytes >= ram * 0.78) return h('p.market-warn', engram ? `Fits ${m.memoryGB} GB RAM (includes SSD Engram tables)` : `Tight fit on ${m.memoryGB} GB RAM · leave headroom for context`)
  return h('span.market-fit', `Fits ${m.memoryGB} GB RAM`)
}

function weights(v, m, d) {
  const back = () => { hub.turn++; hub.repo = ''; hub.fileFilter = ''; hub.error = ''; hub.loading = false; page.render(); jump('hub-search') }
  const needle = (hub.fileFilter || '').trim().toLowerCase()
  const shown = hub.files ? (needle ? hub.files.filter(f => `${f.name} ${quantTag(f.name)}`.toLowerCase().includes(needle)) : hub.files) : null
  const tBusy = transferBusy(v.data)
  return [h('.market-repo', h('button.link', { onclick: back }, 'Back to results'), h('h3', hub.repo), link(hubURL(hub.repo), 'Model card and license')),
    hub.files && (hub.files.length ? [
      h('p.small.soft', hub.format !== 'GGUF' ? 'Includes weights, configuration and tokenizer. ' : `${plural(hub.files.length, 'verified file')}, smallest first. `, 'Check the license and allow extra RAM for context.'),
      hub.files.length > 5 && h('label.search.market-search', h('span.sr', 'Filter repository files'), icon('find'),
        h('input', { type: 'search', value: hub.fileFilter || '', 'data-key': 'file-filter', placeholder: `Filter ${hub.files.length} files (e.g. Q4_K_M, Q8_0)…`, autocomplete: 'off',
          oninput: e => { hub.fileFilter = e.target.value; page.render() } })),
      shown.length ? h('.panel.market-list', shown.map(file => {
        const installed = d?.enabled && d.models.some(f => f.sha256 === file.sha256)
        const quant = quantTag(file.name), fit = memoryFit(m, file.size, file)
        const source = hubURL(file.repo) + (file.format ? '/tree/' + file.revision : '/blob/' + file.revision + '/' + file.name)
        return h('.weight', { 'data-key': file.name }, h('div',
          h('.weight-head', h('b', file.name), quant && h('span.quant', quant)),
          h('p.small.soft', file.format && file.format + ' · ', size(file.size), ' · ', link(source, `Revision ${file.revision.slice(0, 8)}`)),
          fit),
        installed ? h('button', { onclick: () => { selectWeights(v, d, file); page.render(); jump('serve') } }, file.format === 'DFlash2' ? 'Select draft' : 'Select model') :
          h('button', { disabled: !d?.enabled || v.sending || tBusy, onclick: () => change(v, 'model', { file }) }, icon('save'), 'Download to device'))
      })) : h('p.note', 'No files match this filter. ', h('button.link', { type: 'button', onclick: () => { hub.fileFilter = ''; page.render() } }, 'Show all files'))] :
      h('p.note', hub.format !== 'GGUF' ? 'No complete, verifiable safetensors snapshot found. Choose another repository.' : 'No single-file GGUF weights with a published checksum. Choose another repository.'))]
}

function models(v, m, d) {
  const search = e => { e.preventDefault(); browse() }
  const what = `Search public ${hub.format} models`
  const starters = starterQueries[hub.format] || starterQueries.GGUF
  return [h('div.hub-link', { id: 'hub-title', tabindex: -1 }, link('https://huggingface.co/models?library=' + hub.format.toLowerCase(), 'Hugging Face')),
    h('form.hub-search', { onsubmit: search, role: 'search' },
      h('select', { 'aria-label': 'Hugging Face model format', onchange: e => findWeights(e.target.value, hub.query) }, modelFormats.map(f => option(f, f, hub.format))),
      h('input', { id: 'hub-search', type: 'search', value: hub.query, maxlength: 200, 'aria-label': what, placeholder: 'Model name or owner/repository', oninput: e => { hub.query = e.target.value } }), h('button', { type: 'submit' }, icon('find'), 'Search')),
    !hub.repo && h('.chips.market-chips', { role: 'group', 'aria-label': 'Suggested model families' },
      hub.searched && h('button', { type: 'button', 'aria-pressed': 'false', onclick: () => { hub.query = ''; browse() } }, 'Popular'),
      starters.map(q => h('button', { type: 'button', 'aria-pressed': String(hub.searched.toLowerCase() === q.toLowerCase()), onclick: () => { hub.query = q; browse() } }, q))),
    hub.repo ? weights(v, m, d) : hub.results && [h('p.small.soft', hub.searched ? `${plural(hub.results.length, 'result', 'results')} for “${hub.searched}”` : `Popular ${hub.format} models`),
      hub.results.length ? h('.panel.market-list', hub.results.map(repo => h('.repository', { 'data-key': repo.id }, h('div', h('b', repo.id),
        h('p.small.soft.repo-stats', icon('save'), count(repo.downloads), h('span.sr', ' downloads'), icon('heart'), count(repo.likes), h('span.sr', ' likes'))),
        h('button', { 'aria-label': `View files from ${repo.id}`, onclick: () => { browse(repo.id); jump('hub-title') } }, 'Files', icon('to'))))) : h('p.note', 'Try a shorter name or another publisher.')],
    hub.loading && h('p.soft', { role: 'status' }, hub.repo ? 'Reading files…' : 'Searching Hugging Face…'), hub.error && h('.stack.tight', problem(hub.error), h('div', h('button', { onclick: () => browse(hub.repo) }, 'Try again')))]
}

function confirm(v, title, detail, yes, action, body) {
  sure(title, detail, yes, () => { dialog.close(); change(v, action, body) }, 'Cancel')
}
function tuningControls(engine, file, tuning) {
  const opts = engine.tuning
  const field = (key, title, values, describe = x => x.toUpperCase().replace('_', ' ')) =>
    h('label', title, h('select', { onchange: e => {
      const value = e.target.value
      if (!value) delete tuning[key]
      else tuning[key] = typeof values[0] === 'number' ? +value : value
      page.render()
    } }, option('', 'Automatic', tuning[key] || ''), values.map(x => option(x, describe(x), tuning[key]))))
  const quantize = opts.quantization && file.format === 'Safetensors'
  const count = Object.keys(tuning).length
  return h('details.tuning', { 'data-key': engine.id },
    h('summary', 'Inference settings', h('span', count ? `${count} custom` : 'Automatic')),
    h('.tuning-fields',
      opts.parallel && field('parallel', 'Tensor parallelism', Array.from({ length: 16 }, (_, i) => i + 1), n => `${n} ${n === 1 ? 'GPU' : 'GPUs'}`),
      opts.memory && field('memory', engine.name === 'SGLang' ? 'Static memory fraction' : 'GPU memory utilization', Array.from({ length: 90 }, (_, i) => 99 - i), n => `${n}%`),
      quantize && field('quantization', 'Weight quantization', opts.quantization),
      opts.kvCache && field('kvCache', 'KV cache precision', opts.kvCache),
      h('p.small.soft', engine.name === 'SGLang' ? 'Static memory includes weights and the KV cache. ' : 'Memory utilization applies to each GPU. ',
        quantize && (engine.image ? 'Match quantization to the checkpoint and GPU.' : 'MLX quantization requires FP16 weights.')),
      count > 0 && h('button.link.small', { onclick: () => { for (const key of Object.keys(tuning)) delete tuning[key]; page.render() } }, 'Use engine defaults')))
}

function deployment(v, m, d) {
  const run = d.run || d.saved
  const server = d.run && m.servers.find(s => s.port === run.port && s.models.some(x => x.id === run.name))
  const ready = server && offered(m, server)
  const yard = d.services?.find(s => s.id === 'yard')
  const locked = v.sending || controlBusy(v.data) || !!v.problem
  const controls = (action, body) => change(v, action, body)
  const details = run && [
    h('p.small.soft', label(v.data.engines.find(e => e.id === run.engine) || { name: run.engine, optimization: 'installed' }),
      ` · ${run.context ? run.context.toLocaleString() : 'Automatic'} context`),
    run.command && h('details', { 'data-key': 'command' }, h('summary', 'Run command'), code(run.command)),
    ready && h('.buttons', h('a.button', { href: '#/try?with=' + encodeURIComponent(m.name + '/' + run.name) }, 'Try it'),
      h('button', { onclick: e => useFor(e.currentTarget, m.name + '/' + run.name) }, 'Use for…')),
    server?.state === 'ready' && !ready && status('off', 'Not shared')]
  return [
    yard ? serviceRow(m, yard, locked, controls, details) : d.run && h('.on-air', { 'data-key': run.id },
      status(server?.state || 'loading', ready ? 'Serving' : undefined), h('h3', run.name), h('p.small.soft', `Port ${run.port}`), details,
      !demo && h('button.plain.danger', { disabled: locked, onclick: () => confirm(v, `Stop ${run.name}?`, `This stops the Yard engine on ${m.name}, including active requests. The files stay on disk.`, 'Stop engine', 'stop', { service: 'yard', run: run.id }) }, 'Stop engine')),
    d.services?.filter(s => s !== yard).map(s => serviceRow(m, s, locked, controls)),
    d.failure !== yard?.failure && problem(d.failure)]
}

function deviceStorage(v, m, d, installed, locked) {
  if (!installed.length && !d.models.length) return null
  const modelBytes = d.models.reduce((n, f) => n + (f.size || 0), 0)
  const engineBytes = installed.reduce((n, e) => n + (e.size || 0), 0)
  const total = modelBytes + engineBytes
  return h('details.device-stock', { 'data-key': 'device-stock' },
    h('summary', 'Installed on device', h('span', [
      installed.length && plural(installed.length, 'engine'),
      d.models.length && plural(d.models.length, 'model'),
      total > 0 && size(total),
    ].filter(Boolean).join(' · '))),
    h('.stock-list',
      installed.map(e => {
        const active = d.run?.engine === e.id, selected = v.engine === e.id
        return h('.stock-row', { 'data-key': 'stock-e-' + e.id },
          h('div', h('b', e.name), h('span.small.soft', `${e.optimization} · ${size(e.size)}`)),
          h('.acts',
            !selected && h('button.link.small', { type: 'button', onclick: () => { v.engine = e.id; page.render() } }, 'Select'),
            active ? status('ready', 'Active') : h('button.link.small', { type: 'button', disabled: locked,
              onclick: () => confirm(v, `Remove ${e.name} from ${m.name}?`, `Uninstall ${label(e)} from ${m.name}.` + (d.saved?.engine === e.id ? ' The saved deployment depends on this engine and will be cleared.' : ''), 'Remove engine', 'remove-engine', { engine: e.id }) }, 'Remove')))
      }),
      d.models.map(f => {
        const active = d.run?.model === f.sha256 || d.run?.draft === f.sha256
        const selected = v.model === f.sha256 || v.draft === f.sha256
        return h('.stock-row', { 'data-key': 'stock-m-' + f.sha256 },
          h('div', h('b', f.name), h('span.small.soft', `${f.format || 'GGUF'} · ${size(f.size)}`)),
          h('.acts',
            !selected && h('button.link.small', { type: 'button', onclick: () => { selectWeights(v, d, f); page.render() } }, 'Select'),
            active ? status('ready', 'Active') : h('button.link.small', { type: 'button', disabled: locked,
              onclick: () => confirm(v, `Remove ${f.name}?`, `Delete ${size(f.size)} of weights from ${m.name}.` + (d.saved?.model === f.sha256 || d.saved?.draft === f.sha256 ? ' The saved deployment depends on these weights.' : ''), 'Remove weights', 'remove', { model: f.sha256 }) }, 'Remove')))
      })))
}

function serving(v, m, d) {
  const run = d.run, launch = run || d.saved
  const installed = v.data.engines.filter(e => d.engines.includes(e.id))
  const engine = installed.find(e => e.id === v.engine)
  const choices = d.models.filter(f => f.format !== 'DFlash2' && supports(engine, f))
  const file = choices.find(f => f.sha256 === v.model) || choices[0]
  const splash = engine?.name === 'Splash'
  const drafts = d.models.filter(f => f.format === 'DFlash2')
  const draft = splash && drafts.find(f => f.sha256 === v.draft)
  const locked = v.sending || controlBusy(v.data)
  const context = engine?.autoContext ? 0 : v.context
  const current = launch && launch.engine === v.engine && launch.model === file?.sha256
  const selection = `${v.engine}/${file?.sha256}`
  if (v.selection !== selection) {
    v.selection = selection
    v.tuning = current ? { ...launch.tuning } : {}
  }
  const same = current && launch.draft === draft?.sha256 && context === launch.context &&
    ['parallel', 'memory', 'quantization', 'kvCache'].every(key => launch.tuning?.[key] === v.tuning[key])
  const serve = () => {
    const body = { engine: v.engine, model: file.sha256, draft: draft?.sha256, context, run: run?.id }
    if (Object.keys(v.tuning).length) body.tuning = { ...v.tuning }
    if (run) confirm(v, `Switch the model on ${m.name}?`, [`Stop ${run.name} and start ${file.name} with ${label(engine)}.`, 'Active requests may be interrupted. Client names stay as configured.'], 'Switch model', 'serve', body)
    else if (d.saved) confirm(v, `Replace the saved deployment on ${m.name}?`, `Start ${file.name} with ${label(engine)}. Yard will use these settings instead of the saved settings for ${d.saved.name} on future starts.`, 'Serve model', 'serve', body)
    else change(v, 'serve', body)
  }
  const source = f => h('.file-note', link(hubURL(f.repo) + '/tree/' + f.revision, f.repo),
    run?.model !== f.sha256 && run?.draft !== f.sha256 && h('button.link.small', { disabled: locked, onclick: () => confirm(v, `Remove ${f.name}?`, `Delete ${size(f.size)} of weights from ${m.name}. You’ll need to download them again to serve this model.` +
      (d.saved?.model === f.sha256 || d.saved?.draft === f.sha256 ? ' The saved deployment depends on these weights.' : ''), 'Remove weights', 'remove', { model: f.sha256 }) }, 'Remove weights'))
  return h('div.launch', { 'data-key': 'launch' }, h('h3', run ? 'Switch deployment' : d.saved ? 'Edit saved deployment' : 'Serve a model'),
    installed.length ? h('label', 'Installed engine', h('select', { onchange: e => { v.engine = e.target.value; page.render() } }, installed.map(e => option(e.id, label(e), v.engine)))) :
      h('div.need', icon('chip'), h('div', h('b', 'No engine installed'), h('p.small.soft', 'Download a build, then push it here.'),
        v.models && h('button.link', { onclick: () => { v.models = false; page.render(); jump('builds') } }, 'See engines'))),
    engine?.requirements && h('details.engine-hint', h('summary', 'Requirements'), h('p.small.soft', engine.requirements)),
    file ? [h('label', 'Weights on device', h('select', { onchange: e => { v.model = e.target.value; page.render() } }, choices.map(f => option(f.sha256, f.name + ' · ' + size(f.size), file.sha256)))), source(file)] :
      h('div.need', icon('layers'), h('div', h('b', d.models.length && engine ? 'No matching models' : 'No models installed'),
        h('button.link', { onclick: () => findWeights(engine ? formats(engine)[0] : hub.format) }, 'Find a model on Hugging Face'))),
    splash && [h('label', 'DFlash2 draft', h('select', { onchange: e => { v.draft = e.target.value; page.render() } }, option('', 'Choose a matching draft', v.draft), drafts.map(f => option(f.sha256, f.name, v.draft)))),
      draft && source(draft),
      h('select.draft-search', { 'aria-label': 'Find a Splash draft on Hugging Face', onchange: e => { const repo = e.target.value; e.target.value = ''; if (repo) findWeights('MLX', repo) } },
        option('', 'Find a draft on Hugging Face…', ''), draftRepos.map(repo => option(repo, repo.split('/')[1], '')))],
    file && engine && [engine.autoContext ? h('p.small.soft', 'The engine chooses the context length.') :
      h('label', 'Context length', h('select', { onchange: e => { v.context = +e.target.value; page.render() } }, [1024, 2048, 4096, 8192, 16384, 32768, 65536, 131072].map(n => option(n, `${n.toLocaleString()} tokens`, v.context)))),
      engine.tuning && tuningControls(engine, file, v.tuning),
      h('button.main', { disabled: same || locked || (splash && !draft), onclick: serve }, icon('play'), same ? run ? 'Current configuration' : 'Saved configuration' : run ? 'Switch model' : 'Serve model')],
    deviceStorage(v, m, d, installed, locked))
}

function device(v, m, d) {
  return h('aside.panel.device', { 'aria-label': 'Deployment' }, h('header', icon('server'), h('div', h('h2', { id: 'serve', tabindex: -1 }, m?.name || 'No device selected'), m && h('p', [platform(m), m.memoryGB && m.memoryGB + ' GB RAM'].filter(Boolean).join(' · '))), m && status(m.online ? 'ready' : 'away', m.online ? 'Online' : 'Offline')),
    !m ? h('.launch', h('p', 'Connect a machine to install an engine and serve a model.'), h('a.button', { href: '#/machines' }, 'Add a machine')) :
      !m.online ? h('.launch', 'Choose an online machine or restart this agent.') : v.data.problem ? h('.launch', problem(v.data.problem)) :
        [d && deployment(v, m, d), d?.enabled ? serving(v, m, d) : h('.launch',
          h('h3', d?.services?.length ? 'Install models with Yard' : 'Discovery only'),
          h('p', 'Restart the agent with ', h('code', '--manage'), ' to install builds and serve models here.'),
          !demo && !d?.services?.length && h('p.small.soft', 'For existing launchd or systemd user services, use ', h('code', '--services FILE'), ' with a local allowlist. No ', h('code', '--manage'), ' required.'),
          h('p.small.soft', 'Keep its existing gateway, identity and key file. Run it as an unprivileged user.'), h('a.small', { href: '#/machines' }, 'Machine settings'))])
}

export function market() {
  const machines = state.machines.filter(m => !m.account)
  if (!view) {
    const id = new URLSearchParams(location.hash.split('?')[1]).get('machine') || machines.find(m => m.online)?.id || machines[0]?.id || ''
    view = { id, hidden: new Set(), models: false, builds: new Map() }
    refresh(view)
    if (!hub) hub = { query: '', format: 'GGUF', turn: 0 }
  }
  const v = view, m = machines.find(m => m.id === v.id), data = v.data
  const d = m?.online ? data?.device : null
  return h('div.market', h('.head', h('h1', 'Marketplace'),
    machines.length > 0 && h('div.target', h('label', 'Target device', h('select', { onchange: e => { location.hash = marketLink({ id: e.target.value }) } }, !m && option('', 'Choose a device', ''), machines.map(x => option(x.id, x.name + (x.online ? '' : ' · offline'), v.id)))), h('button.browse-market', { onclick: () => jump('builds') }, 'Browse'))),
  problem(v.error || v.problem), !data ? h('p.soft', { role: 'status' }, 'Reading the gateway and device…') : [...allJobs(data).map(job => progress(v, job)),
    h('.market-grid', catalog(v, m, d), device(v, m, d))])
}
