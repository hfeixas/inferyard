// Clients: the keys they came with, and how to connect another.
import { $, answers, api, ago, askable, capital, cloudChat, code, COSTS, copy, count, dialog, h, icon, isAuto, listed, meter, page, pane, plural, sheet, shut, span, state, status, sure, toast } from './ui.js'
import { amount, keyRows, limit, over, told } from './limits.js'

/** What Claude Code reads from its surroundings. It takes a model it doesn't know for one with room for a million tokens. */
const claude = (u, k, m, ctx) => ({ ANTHROPIC_BASE_URL: u, ANTHROPIC_AUTH_TOKEN: k, ANTHROPIC_MODEL: m, ANTHROPIC_DEFAULT_HAIKU_MODEL: m, ...(ctx && ctx < 1e6 ? { CLAUDE_CODE_MAX_CONTEXT_TOKENS: String(ctx) } : {}) })
const settings = {
  'Claude Code': (...of) => [['Run it with these settings', Object.entries(claude(...of)).map(([k, v]) => `${k}=${v} \\\n`).join('') + 'claude'],
    ['Or add this to ~/.claude/settings.json, to use it every time', JSON.stringify({ env: claude(...of) }, null, 2)]],
  opencode: (u, k, m, ctx) => [['Add this to ~/.config/opencode/opencode.json', JSON.stringify({ provider: { inferyard: { npm: '@ai-sdk/openai-compatible', name: 'Inferyard', options: { baseURL: u + '/v1', apiKey: k }, models: { [m]: { name: m, ...(ctx ? { limit: { context: ctx, output: 32768 } } : {}) } } } } }, null, 2)], ['Then have it read its settings again: a part of it stays running', 'opencode service restart']],
  Codex: (u, k, m, ctx) => [['Add this to ~/.codex/config.toml', `model = "${m}"\nmodel_provider = "inferyard"${ctx ? `\nmodel_context_window = ${ctx}` : ''}\n\n[model_providers.inferyard]\nname = "Inferyard"\nbase_url = "${u}/v1"\nenv_key = "INFERYARD_KEY"\nwire_api = "responses"`], ['Then start it with the key', `INFERYARD_KEY=${k} codex`]],
  Python: (u, k, m) => [['With the openai package', `from openai import OpenAI\n\nclient = OpenAI(base_url="${u}/v1", api_key="${k}")\nanswer = client.chat.completions.create(\n    model="${m}",\n    messages=[{"role": "user", "content": "Hello"}],\n)\nprint(answer.choices[0].message.content)`]],
  curl: (u, k, m) => [['OpenAI’s format', `curl ${u}/v1/chat/completions \\\n  -H "Authorization: Bearer ${k}" \\\n  -d '{"model": "${m}", "messages": [{"role": "user", "content": "Hello"}]}'`], ['Claude’s format', `curl ${u}/v1/messages \\\n  -H "x-api-key: ${k}" \\\n  -d '{"model": "${m}", "max_tokens": 200, "messages": [{"role": "user", "content": "Hello"}]}'`]],
  'Ollama’s API': (u, k, m) => [['Address, where it asks for Ollama’s. The key is part of it', `${u}/key/${k}`], ['Model', m]],
  'Anything else': (u, k, m) => [['Address, for OpenAI’s format', u + '/v1'], ['Address, for Claude’s format', u], ['Key', k], ['Model', m]],
}

/** Connecting a client: which one, what it asks for, a key, and its settings. */
function setup() {
  const names = askable().filter((n) => !n.endsWith('*')), away = cloudChat().filter((n) => !names.includes(n)), option = (n) => h('option', { value: n, selected: n === state.name }, n)
  if (!names.includes(state.name) && !away.includes(state.name)) state.name = names[0] || away[0] || ''
  const alias = state.aliases.find((a) => a.name === state.name), all = (alias ? alias.targets : [state.name]).flatMap(answers).map((l) => l.x.context).filter(Boolean)
  const room = all.length ? Math.min(...all) : 0 // what fits every model it may go to
  /** Makes the key with what was filled in, and copies text with the key in it. */
  const make = async (e, text) => {
    e?.preventDefault()
    const most = $('keymost').value.trim(), n = most ? amount(most) : 0
    if (most && !(n > 0)) { $('keymost-err').textContent = 'Write a number, such as 500K or 2M, or leave it empty.'; $('keymost').setAttribute('aria-invalid', 'true'); return $('keymost').focus() }
    try {
      const r = await api('POST', '/keys', { name: $('keyname').value.trim() || state.tool, ...(n ? { tokens: n } : {}) })
      Object.assign(state, { secret: r.secret, made: r.key, heard: null, copied: false })
      if (text) await keep(text(r.secret))
      await page.load(); page.render()
    } catch (x) { toast(x.message) }
  }
  const keep = async (text) => { state.copied = true; state.leaving = false; await copy(text); page.render() }
  const row = state.secret && keyRows().find((k) => k.id === state.made.id), parts = settings[state.tool](location.origin, 'YOUR_KEY', state.name || 'MODEL', room)
  return h('ol.steps',
    h('li', h('h3', 'Which client?'), h('.chips', { role: 'group', 'aria-label': 'Client' }, Object.keys(settings).map((t) => h('button', { type: 'button', 'aria-pressed': String(t === state.tool), onclick: () => { state.tool = t; page.render() } }, t)))),
    h('li', h('h3', h('label', { for: 'model', style: { font: 'inherit' } }, 'Which model does it ask for?')), h('select', { id: 'model', onchange: (e) => { state.name = e.target.value; page.render() } }, names.map(option), away.length > 0 && h('optgroup', { label: COSTS }, away.map(option)), !names.length && !away.length && h('option', 'Nothing is running')),
      alias || isAuto(state.name) ? null : h('p.small.soft', 'This is a model’s own name. Add a name on the Models page, and you can change the model later without touching the client.')),
    h('li', { 'data-key': state.secret ? 'made' : 'make' }, h('h3', state.secret ? 'Its key is made' : 'A key of its own'), state.secret
      ? h('p.small.soft', 'It is filled in below, and shown only now. ', row && told(row).length ? capital(told(row).join(', ')) + '. ' : 'It has no limits. ', 'You can change those on the Clients page.')
      : h('form.stack.close', { onsubmit: make }, h('.pair', h('label', 'Name', h('input', { id: 'keyname', placeholder: state.tool, autocomplete: 'off' })),
        h('label', 'Tokens a day', h('input', { id: 'keymost', placeholder: state.board.each.tokens ? `Every client: ${count(state.board.each.tokens)}` : 'No limit', autocomplete: 'off', 'aria-describedby': 'keymost-err', oninput: () => { $('keymost-err').textContent = ''; $('keymost').removeAttribute('aria-invalid') } }))),
        h('p.err', { id: 'keymost-err', role: 'alert' }), h('div', h('button.main', { type: 'submit' }, 'Make the key')))),
    h('li', h('h3', 'Its settings'), parts.map(([t, c]) => { const text = (key) => c.replaceAll('YOUR_KEY', key), hasKey = c.includes('YOUR_KEY')
      return h('.tight', h('p.small.soft', t), code(state.secret ? text(state.secret) : c, !hasKey ? undefined : state.secret ? () => keep(text(state.secret)) : () => make(null, text), hasKey && !state.secret ? 'Make the key and copy' : 'Copy')) }), state.made && heard()))
}

/** Whether the client that was just given a key has got through, and what it got. */
function heard() {
  const r = state.heard
  if (!r) return h('.heard', { role: 'status' }, status('loading', 'Waiting'), h('p', `Start ${state.made.name} and ask it anything. Its first request will show up here once it is answered.`))
  if (r.error) return h('.heard', { role: 'status' }, status('failing', 'It got here, but failed'), h('p', r.error, r.status === 404 && state.name ? [' Set its model to ', h('b', state.name), '.'] : ''))
  return h('.heard', { role: 'status' }, status('ready', 'It works'), h('p', 'It asked for ', h('b', r.asked), ', and ', h('b', r.model), ` on ${r.machine} answered in ${span(r.ms)}.`))
}

const connect = () => {
  Object.assign(state, { secret: '', made: '', heard: null, copied: false, leaving: false })
  sheet(() => pane({ title: 'Connect a client', sub: 'Point it here once. After that you change models here, and the client never knows.', body: setup(),
    foot: state.leaving ? [h('p', { role: 'alert' }, 'You haven’t copied this key yet, and it won’t be shown again.'), h('button.main', { type: 'button', onclick: () => { state.copied = true; state.leaving = false; copy(state.secret); page.render() } }, 'Copy the key'), h('button', { type: 'button', onclick: () => dialog.close() }, 'Close anyway')]
      : h('button.main', { type: 'button', onclick: shut }, 'Done') }),
  { live: true, wide: true, keep: () => { if (!state.secret || state.copied || state.heard || state.leaving) return false; state.leaving = true; page.render(); return true } })
}

const drop = (k) => sure(`Remove the key “${k.name}”?`, 'Any client using it stops working at once.', 'Remove it', async () => { await api('DELETE', '/keys/' + k.id); dialog.close(); await page.load(); page.render(); toast('Removed') }, 'Keep it')

export function tools() {
  const keys = keyRows()
  if (!state.board) return h('p.soft', 'One moment…')
  if (!keys.length) return h('.empty', h('h1', 'Connect your first client'), h('p.soft', 'Point it here once. After that you change models here, and the client never knows.'), h('div', h('button.main', { onclick: connect }, icon('plus'), 'Connect a client')))
  return h('div', h('.head', h('div', h('h1', 'Clients'), h('p', 'Each has a key of its own, so you can see what it uses, limit it, or cut it off.')), h('button.main', { onclick: connect }, icon('plus'), 'Connect a client')),
    h('section.panel', { 'aria-label': 'Clients' }, keys.map(tool)))
}

function tool(k) {
  const u = k.use, most = k.tokens > 0 ? k.tokens : k.tokens === -1 ? 0 : state.board.each.tokens || 0, all = told(k)
  return h('.row.key-row', { 'data-key': 'key ' + k.id }, h('div', h('h2', k.name), h('p.small.soft', `Ends in ${k.hint}. `, k.used ? `Last used ${ago(k.used)}` : 'Never used')),
    h('.keyed', h('p', u.requests || u.now ? [h('b', count(u.tokens)), most ? ` of ${count(most)}` : '', ` tokens today, not from a cache, in ${plural(u.requests, 'request')}`] : h('span.soft', 'Not used today')), most > 0 && meter(u.tokens, most),
      h('p.small' + (over(k) ? '.failing' : '.soft'), all.length ? capital(all.join(', ')) : 'No limits', u.refused ? `. Turned away ${plural(u.refused, 'time')} today.` : '', u.refused > 0 && [' ', h('button.link', { type: 'button', onclick: () => limit(k, 'tokens') }, 'Change limit')])),
    h('.acts', h('button', { 'aria-label': 'Limits for ' + k.name, onclick: () => limit(k) }, 'Limits'), h('button.plain.danger', { 'aria-label': 'Remove ' + k.name, onclick: () => drop(k) }, 'Remove')))
}
