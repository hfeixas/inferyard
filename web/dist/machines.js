// Machines: what each one runs, how to add one, and how to cut one off.
import { api, capital, code, demo, dialog, engine, h, icon, listed, offered, page, pane, plural, redraw, sheet, state, status, sure, toast, ago } from './ui.js'
import { held, limitButton, rowOf } from './limits.js'
import { how, share } from './models.js'
import { cloudButton, clouds } from './clouds.js'

const download = 'curl -fsSL https://inferyard.dev/install.sh | INFERYARD_BIN="$HOME/.local/bin" sh'

function joining() {
  return h('ol.steps',
    h('li', h('h3', 'Get Inferyard on the machine that runs models'), code(download), h('p.small.soft', 'It verifies the release checksum and works the same on Linux and a Mac.')),
    h('li', h('h3', 'Make a join key'), state.join ? h('p.small.soft', 'It is filled in below. It is shown only now, and it replaced the last one.') : [h('div', h('button', { type: 'button', onclick: newJoin }, 'Make a new join key')), h('p.small.soft', 'It replaces the last one. Machines that have joined aren’t affected.')]),
    h('li', h('h3', 'Save it there, then install the agent'), code(`echo '${state.join || 'YOUR_JOIN_KEY'}' > ~/.inferyard-join && chmod 600 ~/.inferyard-join\n~/.local/bin/inferyard install agent --gateway ${location.origin} --token-file ~/.inferyard-join`),
      h('p.small.soft', 'It runs in the background, starts with the machine, and shows up here within a few seconds.'),
      !demo && h('p.small.soft', 'Add ', h('code', '--manage'), ' to install and serve models with Yard. To control existing launchd or systemd user services, pass a local allowlist with ', h('code', '--services FILE'), '. This works without ', h('code', '--manage'), '.'),
      /^(127\.|localhost)/.test(location.hostname) && h('p.note', 'This page is open at an address only this computer can reach. For other machines, start the gateway with --listen 0.0.0.0:4141 and use its network address.')))
}
async function newJoin() { state.join = (await api('POST', '/join')).key; page.render() }

const discovery = 'Inferyard finds existing model servers. It can only start or stop services you explicitly register or deploy with Yard.'
const add = () => sheet(() => pane({ title: 'Add a machine', sub: discovery, body: joining() }), { live: true, wide: true })

export const welcome = () => h('.empty', h('h1', 'Add the first machine that runs models'), h('p.soft', discovery), h('.panel', joining()), h('.or', h('p.soft', 'Or start with a cloud, if you have a key for one.'), cloudButton()))

const drop = (m) => sure(`Remove ${m.name}?`, [(m.online ? 'It is cut off at once, with any answer it is in the middle of.' : 'It is away now, and won’t be let in when it returns.') + ' Your other machines stay.',
  'The join key ends too, so it can’t come back by itself. To add a machine later, this one included, make a new join key.'], 'Remove it',
async () => { await api('DELETE', '/machines/' + encodeURIComponent(m.id)); state.join = ''; dialog.close(); await page.load(); page.render(); toast('Removed') }, 'Keep it')

const what = (s) => s.models.length === 1 ? s.models[0].id : s.count > 1 ? plural(s.count, 'model') : 'A model server'

export const marketLink = (m) => '#/market?machine=' + encodeURIComponent(m.id)

const quote = (text) => "'" + text.replaceAll("'", "'\\''") + "'"
export function commands(m, s, x) {
  if (demo || m.account || !m.online || s.cloud) return null
  const show = async () => {
    let info, error
    const target = x || (s.models.length === 1 && s.models[0])
    const request = target?.kind === 'chat' && offered(m, s) && !s.front && JSON.stringify({ model: m.name + '/' + target.id, messages: [{ role: 'user', content: 'Hello' }] })
    sheet(() => pane({ title: 'Run commands', sub: `${engine(s)} on ${m.name}, port ${s.port}`, body: [
      h('.stack.tight', h('h3', target ? target.id : engine(s)),
        error ? h('p.err', { role: 'alert' }, error) : !info ? h('p.soft', { role: 'status' }, 'Reading the process on this machine…') :
          info.command ? [code(info.command), h('p.small.soft', info.managed ? 'Started by Yard. Stop it before reusing this port.' : 'Observed on the device. Private or unrecognized arguments are omitted. Check paths and flags before running it.')] :
            h('p.soft', 'The agent couldn’t read a recognized launch command. This can happen with containers, wrappers or processes owned by another user.')),
      request && h('.stack.tight', h('h3', 'Ask this model through Yard'), code(`curl ${quote(location.origin + '/v1/chat/completions')} \\\n  -H "Authorization: Bearer $INFERYARD_API_KEY" \\\n  -H 'Content-Type: application/json' \\\n  -d ${quote(request)}`), h('p.small.soft', 'Set INFERYARD_API_KEY to a client key first.'))
    ], foot: h('a.button', { href: marketLink(m) }, info?.managed ? 'Switch model' : 'Open marketplace') }), { live: true, wide: true })
    try { info = await api('GET', `/market/command?machine=${encodeURIComponent(m.id)}&port=${s.port}`) } catch (e) { error = e.message }
    redraw()
  }
  return h('button.link', { type: 'button', onclick: show, 'aria-label': `Run commands for ${x?.id || what(s)} on ${m.name}` }, 'Run commands')
}

/** Whether a server only passes requests on to one that is listed: that one names its port. */
const behind = (m, s) => s.front && m.servers.some((x) => x.port === s.front)

/** One server, and whether it is used. */
function server(m, s) {
  const ports = m.servers.filter((x) => x.front === s.port).map((x) => x.port + (x.models.length === 1 && s.models.length === 1 && x.models[0].id !== s.models[0].id ? ` (as ${x.models[0].id})` : ''))
  const why = ports.length ? `Also reached through port${ports.length === 1 ? '' : 's'} ${listed(ports, 6)}.` : s.front ? `Only passes requests on to port ${s.front}, which is in use.` : s.why || s.models[0]?.resting || (s.models.length === 1 && s.models[0].spent) || (s.cloud ? 'A way to a cloud, where requests may cost money.' : '')
  const idle = !s.shared && !s.front && s.state !== 'failing' && s.state !== 'needs-key'
  return h('li', { 'data-key': s.place }, h('div', h('b', what(s)), h('div.small.soft', `${engine(s)}, port ${s.port}`), commands(m, s), why && h('p.small.soft', why)),
    h('.acts', idle ? null : offered(m, s) || s.state === 'failing' || s.state === 'needs-key' || (s.shared && s.state === 'loading') ? status(s.models.length === 1 ? how({ s, x: s.models[0] }) : s.state) : status('off'),
      idle ? h('button', { onclick: () => share(s.place, true), 'aria-label': `Use ${what(s)}` }, 'Use') : s.shared && offered(m, s) && h('button.plain', { onclick: () => share(s.place, false), 'aria-label': `Stop using ${what(s)}` }, 'Stop using')))
}

// A discovered port isn't a service identity. Keep the controls independent of
// discovery so that they survive a crash and never target an unrelated listener.
const serviceStates = { ready: 'ready', running: 'ready', starting: 'loading', stopping: 'loading', stopped: 'off', failed: 'failing' }
export function serviceRow(m, s, locked, change, extra) {
  if (demo) return null
  const name = `${s.name} on ${m.name}, port ${s.port}`
  const disabled = locked || s.state === 'stopping'
  const act = action => {
    const body = { service: s.id, run: s.run }
    if (action === 'recovery') body.autoRestart = !s.autoRestart
    if (action === 'stop' || action === 'restart') {
      sure(`${capital(action)} ${s.name}?`, `This may interrupt active requests on ${m.name}, port ${s.port}. ${action === 'restart' ? 'The service will start with its saved settings.' : 'The saved settings stay on the device.'}`,
        capital(action), () => { dialog.close(); change(action, body) }, 'Cancel')
    } else change(action, body)
  }
  const button = (action, glyph) => h('button.only' + (action === 'stop' ? '.danger' : ''), {
    type: 'button', title: capital(action), 'aria-label': `${capital(action)} ${name}`, disabled, onclick: () => act(action)
  }, icon(glyph))
  const recovery = 'Restart after a crash'
  return h('.service', { 'data-key': 'service ' + s.id, role: 'group', 'aria-label': name },
    h('.service-head', h('div', h('b', s.name),
      h('.small.soft', [s.id === 'yard' && 'Yard', s.engine, `port ${s.port}`, s.memoryGiB > 0 && `${s.memoryGiB} GiB`].filter(Boolean).join(' · '))),
    h('.acts', s.active ? button('stop', 'stop') : button('start', 'play'), button('restart', 'restart'))),
    h('.service-state', status(serviceStates[s.state], capital(s.state)),
      h('button.plain.small', { type: 'button', 'aria-label': `${recovery}: ${name}`, 'aria-pressed': String(s.autoRestart), disabled, onclick: () => act('recovery') },
        s.autoRestart && icon('check'), recovery)),
    s.failure && h('p.err', { role: 'alert' }, s.failure),
    (s.log || s.state === 'starting') && h('details', { 'data-key': 'log' }, h('summary', 'Startup log'), h('pre', { tabindex: 0 }, s.log || 'Waiting for output…')),
    extra)
}

const watched = new Map()
let redrawServices
function forget(w) {
  clearTimeout(w.timer)
  w.read?.abort()
  watched.delete(w.id)
}
export function leaveMachines() {
  for (const w of watched.values()) forget(w)
  cancelAnimationFrame(redrawServices)
  redrawServices = null
}
const pending = job => job && !job.done
async function readServices(w) {
  clearTimeout(w.timer)
  if (document.hidden || w.sending || w.read) return
  const read = w.read = new AbortController()
  const hadRows = w.services.length || w.problem || w.operation
  try {
    const data = await api('GET', '/market/services' + w.query, undefined, read.signal)
    if (read.signal.aborted) return
    w.services = data.services || []
    w.operation = data.operation
    w.problem = ''
  } catch (e) {
    if (read.signal.aborted) return
    w.problem = e.message
  }
  w.read = null
  const live = pending(w.operation) || w.services.some(s => s.state === 'starting' || s.state === 'stopping')
  w.timer = setTimeout(() => readServices(w), live ? 1000 : 8000)
  // Requests finish independently. Draw at most once per frame for the fleet.
  if (hadRows || w.services.length || w.problem || w.operation) {
    redrawServices ??= requestAnimationFrame(() => { redrawServices = null; page.render() })
  }
}
document.addEventListener('visibilitychange', () => {
  if (!document.hidden) for (const w of watched.values()) readServices(w)
})
async function control(w, action, body) {
  if (watched.get(w.id) !== w || w.sending || pending(w.operation) || w.problem) return
  w.read?.abort(); w.read = null
  w.sending = true; w.error = ''; page.render()
  try {
    const { id } = await api('POST', '/market' + w.query, { action, ...body })
    w.operation = { id, action }
  } catch (e) { w.error = e.message }
  if (watched.get(w.id) !== w) return
  w.sending = false
  readServices(w)
  page.render()
}
function services(m) {
  if (demo || !m.online) return null
  let w = watched.get(m.id)
  if (!w) {
    w = { id: m.id, query: '?machine=' + encodeURIComponent(m.id), services: [] }
    watched.set(m.id, w)
    readServices(w)
  }
  const job = w.operation, locked = w.sending || pending(job)
  const error = w.error || (job?.error && !w.services.some(s => s.failure === job.error) && job.error)
  return [w.services.map(s => serviceRow(m, s, locked || !!w.problem, (action, body) => control(w, action, body))),
    (error || w.problem || locked) && h('.service-note', { 'data-key': 'operation' },
      w.problem && h('p.err', { role: 'alert' }, `Can’t refresh services: ${w.problem} `, h('button.link', { onclick: () => readServices(w) }, 'Try again')),
      error && h('p.err', { role: 'alert' }, error),
      locked && h('p.small.soft', { role: 'status' }, w.sending ? 'Sending request…' : `${job.label || capital(job.action)} in progress…`))]
}

export function machines() {
  const own = state.machines.filter((m) => !m.account)
  for (const w of watched.values()) if (!own.some(m => m.id === w.id && m.online)) forget(w)
  if (!state.machines.length) return welcome()
  return h('div', h('.head', h('div', h('h1', 'Machines'), h('p', 'Each one runs the Inferyard agent, which finds its model servers and passes requests to them.')), h('.buttons', cloudButton(), h('button.main', { onclick: add }, icon('plus'), 'Add a machine'))),
    own.length ? h('.cards', { 'data-key': 'machines' }, own.map((m) => {
      const row = rowOf('machine ' + m.id)
      return h('section.panel.card', { 'data-key': 'machine ' + m.id, 'aria-label': m.name }, h('header', h('div', h('h2', m.name), h('p.small.soft', [m.os === 'darwin' ? 'Mac' : 'Linux', m.arch, m.memoryGB && m.memoryGB + ' GB'].filter(Boolean).join(', '))), m.online ? status('ready', 'Online') : status('away', 'Away')),
        services(m),
        h('ul', m.online && m.servers.length ? m.servers.filter((s) => !behind(m, s)).map((s) => server(m, s)) : h('li.soft', m.online ? 'No model servers discovered.' : m.seen ? 'Last seen ' + ago(m.seen) : 'Not seen yet.')),
        h('footer', h('span.small.soft', held(row) || `Agent ${m.version || 'unknown'}`), h('.acts', m.online && h('a.small', { href: marketLink(m) }, 'Marketplace'), limitButton(row), h('button.plain.danger', { 'aria-label': 'Remove ' + m.name, onclick: () => drop(m) }, 'Remove'))))
    })) : h('p.soft', 'No machine has joined yet.'), clouds())
}
