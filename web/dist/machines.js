// Machines: what each one runs, how to add one, and how to cut one off.
import { $, api, code, dialog, engine, h, icon, offered, page, pane, plural, sheet, state, status, sure, toast, ago } from './ui.js'
import { held, limitButton, rowOf } from './limits.js'

const download = 'mkdir -p ~/.local/bin && curl -fsSL https://github.com/hfeixas/inferyard/releases/latest/download/inferyard-$(uname -sm | tr " " -).tar.gz | tar -xz -C ~/.local/bin inferyard'

function joining() {
  return h('ol.steps',
    h('li', h('h3', 'Get Inferyard on the machine that runs models'), code(download), h('p.small.soft', 'It is one file, and the command is the same on Linux and a Mac.')),
    h('li', h('h3', 'Make a join key'), state.join ? h('p.small.soft', 'It is filled in below. It is shown only now, and it replaced the last one.') : [h('div', h('button', { type: 'button', onclick: newJoin }, 'Make a new join key')), h('p.small.soft', 'It replaces the last one. Machines that have joined aren’t affected.')]),
    h('li', h('h3', 'Save it there, then install the agent'), code(`echo '${state.join || 'YOUR_JOIN_KEY'}' > ~/.inferyard-join && chmod 600 ~/.inferyard-join\n~/.local/bin/inferyard install agent --gateway ${location.origin} --token-file ~/.inferyard-join`),
      h('p.small.soft', 'It runs in the background, starts with the machine, and shows up here within a few seconds.'),
      /^(127\.|localhost)/.test(location.hostname) && h('p.note', 'This page is open at an address only this computer can reach. For other machines, start the gateway with --listen 0.0.0.0:4141 and use its network address.')))
}
async function newJoin() { state.join = (await api('POST', '/join')).key; page.render() }

const add = () => sheet(() => pane({ title: 'Add a machine', sub: 'Inferyard finds the model servers already running there. It never starts, stops or changes them.', body: joining() }), { live: true, wide: true })

export const welcome = () => h('.empty', h('h1', 'Add the first machine that runs models'), h('p.soft', 'Inferyard finds the model servers already running there. It never starts, stops or changes them.'), h('.panel', joining()))

const drop = (m) => sure(`Remove ${m.name}?`, [(m.online ? 'It is cut off at once, with any answer it is in the middle of.' : 'It is away now, and won’t be let in when it returns.') + ' Your other machines stay.',
  'The join key ends too, so it can’t come back by itself. To add a machine later, this one included, make a new join key.'], 'Remove it',
async () => { await api('DELETE', '/machines/' + encodeURIComponent(m.id)); state.join = ''; dialog.close(); await page.load(); page.render(); toast('Removed') }, 'Keep it')

const what = (s) => s.models.length === 1 ? s.models[0].id : s.count > 1 ? plural(s.count, 'model') : 'A model server'

export function machines() {
  if (!state.machines.length) return welcome()
  return h('div', h('.head', h('div', h('h1', 'Machines'), h('p', 'Each one runs the Inferyard agent, which finds its model servers and passes requests to them.')), h('button.main', { onclick: add }, icon('plus'), 'Add a machine')),
    h('.cards', state.machines.map((m) => {
      const row = rowOf('machine ' + m.id)
      return h('section.panel.card', { 'data-key': 'machine ' + m.id, 'aria-label': m.name }, h('header', h('div', h('h2', m.name), h('p.small.soft', [m.os === 'darwin' ? 'Mac' : 'Linux', m.arch, m.memoryGB && m.memoryGB + ' GB'].filter(Boolean).join(', '))), m.online ? status('ready', 'Online') : status('away', 'Away')),
        h('ul', m.online && m.servers.length ? m.servers.map((s) => h('li', { 'data-key': s.place }, h('div', h('b', what(s)), h('span.small.soft', `${engine(s)}, port ${s.port}`)), offered(m, s) || s.state === 'failing' || s.state === 'needs-key' || s.state === 'loading' ? status(s.state) : status('off'))) : h('li.soft', m.online ? 'No model servers are running.' : m.seen ? 'Last seen ' + ago(m.seen) : 'Not seen since the gateway started.')),
        h('footer', h('span.small.soft', held(row) || `Agent ${m.version || 'unknown'}`), h('.acts', limitButton(row), h('button.plain.danger', { 'aria-label': 'Remove ' + m.name, onclick: () => drop(m) }, 'Remove'))))
    })))
}
