// The gateway caches engine builds; weights stream straight through to one machine.
import { api, code, count, dialog, h, icon, offered, page, plural, state, status, sure } from './ui.js'
import { marketLink } from './machines.js'
import { useFor } from './models.js'

const size = n => n >= 1e9 ? +(n / 1e9).toFixed(2) + ' GB' : +(n / 1e6).toFixed(1) + ' MB'
const platform = e => `${e.os === 'darwin' ? 'macOS' : 'Linux'} · ${e.arch === 'amd64' ? 'x64' : e.arch}`
const label = e => `${e.name} · ${e.optimization}`
const option = (value, text, selected) => h('option', { value, selected: value === selected }, text)
const link = (href, text) => h('a.small', { href, target: '_blank', rel: 'noopener noreferrer' }, text)
const hubURL = id => 'https://huggingface.co/' + id
const busy = job => job && !job.done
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
      for (const job of [data.download, data.operation]) if (job?.done && !job.error) v.hidden.add(job.id)
    }
    v.data = data; v.problem = ''
    const d = data.device
    if (d?.enabled) {
      if (!d.engines.includes(v.engine)) v.engine = d.run?.engine || d.engines[0] || ''
      if (!d.models.some(f => f.sha256 === v.model)) v.model = d.run?.model || d.models[0]?.sha256 || ''
      if (!v.context) v.context = d.run?.context || 4096
      if (v.pending && data.operation?.done && v.pending.id === data.operation.id) {
        if (!data.operation.error) {
          if (v.pending.file && v.pending.previous === v.model) v.model = v.pending.file.sha256
          if (v.pending.engine && v.pending.previous === v.engine) v.engine = v.pending.engine
        }
        v.pending = null
      }
    }
  } catch (e) {
    if (turn !== refreshID) return
    v.problem = e.message
  }
  timer = setTimeout(() => refresh(v), busy(v.data?.download) || busy(v.data?.operation) ? 900 : 8000)
  page.render()
}

async function change(v, action, body = {}) {
  if (v !== view || v.sending) return
  const previous = action === 'model' ? v.model : v.engine
  for (const job of [v.data.download, v.data.operation]) if (job?.done && !job.error) v.hidden.add(job.id)
  v.sending = true; v.error = ''; page.render()
  try {
    const path = '/market' + machineQuery(action === 'download' ? '' : v.id)
    if (action === 'cancel') await api('DELETE', path + '&id=' + encodeURIComponent(body.id))
    else if (action === 'cancel-download') await api('DELETE', '/market?id=' + encodeURIComponent(body.id))
    else {
      const { id } = await api('POST', path, { action, ...body })
      if (action === 'model' || action === 'push') v.pending = { id, previous, ...body }
    }
  } catch (e) { v.error = e.message }
  if (v === view) {
    await refresh(v)
    v.sending = false
    page.render()
    if (v === view && action !== 'cancel' && action !== 'cancel-download') {
      const job = action === 'download' ? v.data.download : v.data.operation
      const feedback = document.querySelector('.market>.err') || (job && document.querySelector(`.transfer[data-key="${CSS.escape(job.id)}"]`))
      if (feedback && feedback.getBoundingClientRect().top < document.getElementById('workspace').getBoundingClientRect().top) feedback.scrollIntoView({ block: 'start' })
    }
  }
}

const jobWords = { download: 'Downloading to gateway', push: 'Pushing engine', model: 'Downloading to device', serve: 'Waiting for the model to answer', stop: 'Stopping engine', remove: 'Removing model' }
const finished = { download: 'Verified on gateway', push: 'Engine installed', model: 'Model installed', serve: 'Model answered', stop: 'Engine stopped', remove: 'Model removed' }
function progress(v, job) {
  if (!job || v.hidden.has(job.id)) return null
  const message = job.done ? job.error || finished[job.action] : jobWords[job.action]
  const transferring = !job.done && job.total > 0
  return h('.transfer', { 'data-key': job.id }, h('div', h('div', { role: 'status' }, status(job.done ? job.error ? 'failing' : 'ready' : 'loading', message)),
    job.total > 0 && h('p.small.soft', job.label, transferring && ` · ${size(job.bytes)} of ${size(job.total)}`),
    transferring && h('progress', { max: job.total, value: job.bytes, 'aria-label': message })),
  job.done ? h('button.only.plain', { 'aria-label': 'Dismiss ' + message, onclick: () => { v.hidden.add(job.id); page.render() } }, icon('close')) :
    h('button', { disabled: v.sending, onclick: () => change(v, job.action === 'download' ? 'cancel-download' : 'cancel', { id: job.id }) }, 'Cancel'))
}

const requirements = e => e.name === 'KoboldCpp' ? (e.os === 'linux' ? 'AVX2 CPU. ' : 'Apple Silicon. ') + 'Requires an executable temporary directory.' :
  e.os === 'darwin' ? 'Apple Silicon with macOS 13.3 or later.' : `OpenSSL 3, libgomp, libstdc++ and glibc ${e.arch === 'amd64' ? '2.34' : '2.38'} or later.${e.optimization === 'Vulkan' ? ' Requires a Vulkan GPU and driver.' : ''}`
function engines(v, m, d) {
  const { engines, cached, download, operation } = v.data
  const matches = e => e.os === m?.os && e.arch === m?.arch
  const here = engines.filter(matches)
  const builds = !here.length || v.all ? engines : here
  return h('section.market-source', { 'aria-labelledby': 'builds' }, h('.over2', h('h2', { id: 'builds', tabindex: -1 }, 'Inference engines'),
    here.length > 0 && h('button.link.small', { onclick: () => { v.all = !v.all; page.render() } }, v.all ? `Only ${platform(m)}` : 'All platforms')),
  h('p.soft', 'Download a build to this gateway, then push it to a matching device.'),
  m && !here.length && h('p.note', `No published build for ${platform(m)}. You can still cache builds for other devices.`),
  h('.panel.market-list', builds.map(e => {
    const onDisk = d?.engines.includes(e.id), ready = cached.includes(e.id)
    const action = ready ? 'push' : 'download'
    const allowed = ready ? matches(e) && d?.enabled && !busy(operation) : !busy(download)
    return h('.build', { 'data-key': e.id }, h('div', h('h3', e.name, h('span.soft', e.version)),
      h('.small.soft', platform(e), ' · ', size(e.size)),
      h('details.build-info', h('summary', 'Requirements and source'), h('p', requirements(e)), link(e.url, 'Release file on GitHub'), h('div', 'SHA-256 ', h('code', e.sha256)))),
    h('.backend', h('b', e.optimization), h('span.small.soft', { CPU: 'No GPU required', Metal: 'Apple GPU', Vulkan: 'GPU offload' }[e.optimization])),
    h('.build-action', onDisk ? status('ready', 'Installed') : [h('button' + (ready && allowed ? '.main' : ''), { disabled: !allowed || v.sending, 'aria-label': `${ready ? 'Push to device' : 'Download'} ${label(e)} for ${platform(e)}`, onclick: () => change(v, action, { engine: e.id }) }, icon(ready ? 'up' : 'save'), ready ? 'Push to device' : 'Download'), ready && h('small.soft', 'On gateway')]))
  })))
}

async function browse(repo = '') {
  const hstate = hub, turn = ++hub.turn
  Object.assign(hub, { repo, loading: true, error: '', files: null })
  if (!repo) { hub.searched = hub.query.trim(); hub.results = null }
  page.render()
  try {
    const entries = await api('GET', '/market/hub?' + (repo ? 'repo=' + encodeURIComponent(repo) : 'q=' + encodeURIComponent(hub.searched)))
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

function weights(v, m, d) {
  const back = () => { hub.turn++; hub.repo = ''; hub.error = ''; hub.loading = false; page.render(); jump('hub-search') }
  return [h('.market-repo', h('button.link', { onclick: back }, 'Back to results'), h('h3', hub.repo), link(hubURL(hub.repo), 'Model card and license')),
    hub.files && (hub.files.length ? [h('p.small.soft', 'Smallest files first. Check the publisher and license before downloading. Memory use exceeds the file size.'),
      h('.panel.market-list', hub.files.map(file => {
        const installed = d?.models.some(f => f.sha256 === file.sha256)
        const large = m?.memoryGB && file.size >= m.memoryGB * 2 ** 30
        return h('.weight', { 'data-key': file.name }, h('div', h('b', file.name), h('p.small.soft', size(file.size), ' · ', link(hubURL(file.repo) + '/blob/' + file.revision + '/' + file.name, `Revision ${file.revision.slice(0, 8)}`)), large && h('p.market-warn', 'Larger than device RAM')),
          installed ? h('button', { onclick: () => { v.model = file.sha256; page.render(); jump('serve') } }, 'Select model') :
            h('button', { disabled: !d?.enabled || v.sending || busy(v.data.operation), onclick: () => change(v, 'model', { file }) }, icon('save'), 'Download to device'))
      }))] : h('p.note', 'No single-file GGUF weights with a published checksum. Choose another repository.'))]
}

function models(v, m, d) {
  const search = e => { e.preventDefault(); browse() }
  return h('section.market-source', { 'aria-labelledby': 'hub-title' }, h('.over2', h('h2', { id: 'hub-title', tabindex: -1 }, 'Hugging Face models'), link('https://huggingface.co/models?library=gguf', 'Open Hugging Face')),
    h('form.hub-search', { onsubmit: search, role: 'search' }, h('input', { id: 'hub-search', type: 'search', value: hub.query, maxlength: 200, 'aria-label': 'Search public GGUF models', placeholder: 'Search public GGUF models or enter owner/repository', oninput: e => { hub.query = e.target.value } }), h('button', { type: 'submit' }, icon('find'), 'Search')),
    hub.repo ? weights(v, m, d) : hub.results && [h('p.small.soft', hub.searched ? `${plural(hub.results.length, 'repository', 'repositories')} for “${hub.searched}”` : 'Popular public GGUF repositories by downloads'),
      hub.results.length ? h('.panel.market-list', hub.results.map(repo => h('.repository', { 'data-key': repo.id }, h('div', h('b', repo.id), h('p.small.soft', `${count(repo.downloads)} downloads · ${count(repo.likes)} likes`)),
        h('button', { 'aria-label': `View files from ${repo.id}`, onclick: () => { browse(repo.id); jump('hub-title') } }, 'View files', icon('to'))))) : h('p.note', 'No matching public GGUF repositories. Try a shorter name or another publisher.')],
    hub.loading && h('p.soft', { role: 'status' }, hub.repo ? 'Reading file sizes and checksums…' : 'Searching Hugging Face…'), hub.error && h('.stack.tight', problem(hub.error), h('div', h('button', { onclick: () => browse(hub.repo) }, 'Try again'))))
}

function confirm(v, title, detail, yes, action, body) {
  sure(title, detail, yes, () => { dialog.close(); change(v, action, body) }, 'Cancel')
}
function serving(v, m, d) {
  const run = d.run, server = run && m.servers.find(s => s.port === run.port && s.models.some(x => x.id === run.name))
  const ready = server && offered(m, server)
  const installed = v.data.engines.filter(e => d.engines.includes(e.id))
  const file = d.models.find(f => f.sha256 === v.model)
  const locked = v.sending || busy(v.data.operation)
  const same = run && run.model === v.model && run.engine === v.engine && v.context === run.context
  const serve = () => {
    const body = { engine: v.engine, model: v.model, context: v.context, run: run?.id }
    if (run) confirm(v, `Switch the model on ${m.name}?`, [`Stop ${run.name} and start ${file.name} with ${label(installed.find(e => e.id === v.engine))}.`, 'Active requests may be interrupted. Client names stay as configured.'], 'Switch model', 'serve', body)
    else change(v, 'serve', body)
  }
  const stop = () => confirm(v, `Stop ${run.name}?`, `This stops the Yard engine on ${m.name}, including active requests. The files stay on disk.`, 'Stop engine', 'stop', { run: run.id })
  const remove = () => confirm(v, `Remove ${file.name}?`, `Delete ${size(file.size)} of weights from ${m.name}. You’ll need to download them again to serve this model.`, 'Remove weights', 'remove', { model: file.sha256 })
  return [run && h('.on-air', { 'data-key': run.id }, status(server?.state || 'loading', ready ? 'Serving' : server?.state === 'ready' ? 'Not shared' : undefined), h('h3', run.name),
    h('p.small.soft', label(v.data.engines.find(e => e.id === run.engine) || { name: run.engine, optimization: 'installed' }), ` · port ${run.port} · ${run.context.toLocaleString()} context`),
    h('details', h('summary', 'Run command'), code(run.command)),
    h('.buttons', ready && h('a.button', { href: '#/try?with=' + encodeURIComponent(m.name + '/' + run.name) }, 'Try it'), ready && h('button', { onclick: e => useFor(e.currentTarget, m.name + '/' + run.name) }, 'Use for…'), h('button.plain.danger', { disabled: locked, onclick: stop }, 'Stop engine'))),
  problem(d.failure), h('div.launch', { 'data-key': 'launch' }, h('h3', run ? 'Switch deployment' : 'Serve a model'),
    installed.length ? h('label', 'Installed engine', h('select', { onchange: e => { v.engine = e.target.value; page.render() } }, installed.map(e => option(e.id, label(e), v.engine)))) :
      h('div.need', icon('server'), h('div', h('b', 'No engine installed'), h('p.small.soft', 'Download a matching build, then push it here.'), h('button.link', { onclick: () => jump('builds') }, 'See engines'))),
    file ? [h('label', 'Weights on device', h('select', { onchange: e => { v.model = e.target.value; page.render() } }, d.models.map(f => option(f.sha256, f.name + ' · ' + size(f.size), v.model)))),
      h('.file-note', link(hubURL(file.repo) + '/tree/' + file.revision, file.repo), run?.model !== file.sha256 && h('button.link.small', { disabled: locked, onclick: remove }, 'Remove weights'))] :
      h('div.need', icon('save'), h('div', h('b', 'No weights installed'), h('p.small.soft', 'Choose a GGUF file from Hugging Face.'), h('button.link', { onclick: () => jump('hub-search') }, 'Find a model'))),
    file && installed.length > 0 && [h('label', 'Context length', h('select', { onchange: e => { v.context = +e.target.value; page.render() } }, [1024, 2048, 4096, 8192, 16384, 32768, 65536, 131072].map(n => option(n, `${n.toLocaleString()} tokens`, v.context)))),
      h('p.small.soft', 'Runs on loopback and joins Yard after discovery. Longer contexts use more memory.'),
      h('button.main', { disabled: same || locked, onclick: serve }, icon('play'), same ? 'Current configuration' : run ? 'Switch model' : 'Serve model')])]
}

function device(v, m, d) {
  return h('aside.panel.device', { 'aria-label': 'Deployment' }, h('header', icon('server'), h('div', h('h2', { id: 'serve', tabindex: -1 }, m?.name || 'No device selected'), m && h('p', [platform(m), m.memoryGB && m.memoryGB + ' GB RAM'].filter(Boolean).join(' · '))), m && status(m.online ? 'ready' : 'away', m.online ? 'Online' : 'Offline')),
    !m ? h('.launch', h('p', 'Connect a machine to install an engine and serve a model.'), h('a.button', { href: '#/machines' }, 'Add a machine')) :
      !m.online ? h('.launch', 'Choose an online machine or restart this agent.') : v.data.problem ? h('.launch', problem(v.data.problem)) :
        !d?.enabled ? h('.launch', h('h3', 'Discovery only'), h('p', 'Restart the agent with ', h('code', '--manage'), ' to allow administrators to install builds and serve models here.'), h('p.small.soft', 'Keep its existing gateway, identity and key file. Run it as an unprivileged user.'), h('a.small', { href: '#/machines' }, 'Machine settings')) : serving(v, m, d))
}

export function market() {
  const machines = state.machines.filter(m => !m.account)
  if (!view) {
    const id = new URLSearchParams(location.hash.split('?')[1]).get('machine') || machines.find(m => m.online)?.id || machines[0]?.id || ''
    view = { id, hidden: new Set() }
    refresh(view)
    if (!hub) { hub = { query: '', turn: 0 }; queueMicrotask(() => browse()) }
  }
  const v = view, m = machines.find(m => m.id === v.id), data = v.data
  const d = m?.online ? data?.device : null
  return h('div.market', h('.head', h('div', h('h1', 'Marketplace'), h('p', 'Install an engine and serve Hugging Face models on your machines.')),
    machines.length > 0 && h('div.target', h('label', 'Target device', h('select', { onchange: e => { location.hash = marketLink({ id: e.target.value }) } }, !m && option('', 'Choose a device', ''), machines.map(x => option(x.id, x.name + (x.online ? '' : ' · offline'), v.id)))), h('button.browse-market', { onclick: () => jump('builds') }, 'Browse builds'))),
  problem(v.error || v.problem), !data ? h('p.soft', { role: 'status' }, 'Reading the gateway and device…') : [progress(v, data.download), progress(v, data.operation),
    h('.market-grid', h('div', engines(v, m, d), models(v, m, d)), device(v, m, d))])
}
