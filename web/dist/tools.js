// Clients: the keys they came with, and how to connect another.
import { $, answers, api, ago, askable, capital, cloudChat, code, COSTS, copy, count, dialog, h, icon, inCloud, isAuto, listed, meter, page, pane, plural, redraw, sheet, shut, span, state, status, sure, toast } from './ui.js'
import { summary } from './capabilities.js'
import { amount, keyRows, limit, over, told } from './limits.js'

/** Fleet names include aliases and auto, whose capabilities may differ from those of today's first choice. */
function metadata(name, alias) {
  const published = state.models?.find((x) => x.id === name)
  if (published) return published
  // Older gateways only sent context on the individual models.
  const known = (alias ? alias.targets : [name]).flatMap((t) => [...answers(t).map(({ x }) => x.context), inCloud(t)?.context]).filter(Boolean)
  return known.length ? { context: Math.min(...known) } : {}
}

const shell = (v) => /^[\w./:@-]+$/.test(v) ? v : "'" + v.replaceAll("'", "'\\''") + "'"
const quoted = (v) => JSON.stringify(v).replaceAll('\x7f', '\\u007f')
const effort = (x) => x.reasoning?.supported ? x.reasoning.default : undefined
const claudeLevel = (v) => ['low', 'medium', 'high', 'xhigh', 'max'].includes(v)

function claude(u, k, m, x) {
  const env = { ANTHROPIC_BASE_URL: u, ANTHROPIC_AUTH_TOKEN: k, ANTHROPIC_MODEL: m, ANTHROPIC_DEFAULT_HAIKU_MODEL: m }
  if (x.context) env.CLAUDE_CODE_MAX_CONTEXT_TOKENS = String(x.context)
  if (x.output) env.CLAUDE_CODE_MAX_OUTPUT_TOKENS = String(x.output)
  if (x.reasoning?.supported === false || effort(x) === 'none') env.MAX_THINKING_TOKENS = '0'
  else if (x.reasoning?.efforts?.some(claudeLevel)) {
    env.CLAUDE_CODE_ALWAYS_ENABLE_EFFORT = '1'
    if (claudeLevel(effort(x))) env.CLAUDE_CODE_EFFORT_LEVEL = effort(x)
  }
  return [['Run it with these settings', Object.entries(env).map(([key, v]) => `${key}=${shell(v)} \\\n`).join('') + 'claude'],
    ['Or add this to ~/.claude/settings.json, to use it every time', JSON.stringify({ env }, null, 2)]]
}

function opencode(u, k, m, x) {
  const model = { name: m, reasoning: x.reasoning?.supported, tool_call: x.toolSupport, attachment: x.vision }
  // OpenCode requires both fields whenever a limit is set.
  if (x.context && x.output) model.limit = { context: x.context, output: x.output }
  if (x.reasoning?.efforts?.length) model.variants = Object.fromEntries(x.reasoning.efforts.map((v) => [v, { reasoningEffort: v }]))
  if (effort(x)) model.options = { reasoningEffort: effort(x) }
  const provider = { npm: '@ai-sdk/openai-compatible', name: 'Inferyard', options: { baseURL: u + '/v1', apiKey: k }, models: { [m]: model } }
  return [['Add this to ~/.config/opencode/opencode.json', JSON.stringify({ provider: { inferyard: provider } }, null, 2)], ['Then have it read its settings again: a part of it stays running', 'opencode service restart']]
}

function curl(u, k, model, x) {
  const messages = [{ role: 'user', content: 'Hello' }], level = effort(x)
  const chat = JSON.stringify({ model, messages, reasoning_effort: level })
  const anthropic = JSON.stringify({ model, messages, max_tokens: x.output || undefined, thinking: level === 'none' ? { type: 'disabled' } : undefined, output_config: claudeLevel(level) ? { effort: level } : undefined })
  const body = x.output ? shell(anthropic) : shell(anthropic.slice(0, -1) + ',"max_tokens":') + '"${MAX_TOKENS:?Set MAX_TOKENS to your reply budget}"\'}\''
  return [['OpenAI’s format', `curl ${shell(u + '/v1/chat/completions')} \\\n  -H ${shell('Authorization: Bearer ' + k)} \\\n  -H 'Content-Type: application/json' \\\n  -d ${shell(chat)}`],
    [x.output ? 'Claude’s format' : 'Claude’s format. Set MAX_TOKENS to your reply budget first.', `curl ${shell(u + '/v1/messages')} \\\n  -H ${shell('x-api-key: ' + k)} \\\n  -H 'Content-Type: application/json' \\\n  -d ${body}`]]
}

const settings = {
  'Claude Code': claude,
  Codex: (u, k, m, x) => [['Add this to ~/.codex/config.toml', `model = ${quoted(m)}\nmodel_provider = "inferyard"${x.context ? `\nmodel_context_window = ${x.context}` : ''}${effort(x) ? `\nmodel_reasoning_effort = ${quoted(effort(x))}` : ''}\n\n[model_providers.inferyard]\nname = "Inferyard"\nbase_url = ${quoted(u + '/v1')}\nenv_key = "INFERYARD_KEY"\nwire_api = "responses"`], ['Then start it with the key', `INFERYARD_KEY=${shell(k)} codex`]],
  opencode,
  'Cursor / Continue': (u, k, m) => [['OpenAI Base URL', u + '/v1'], ['API Key', k], ['Model ID', m], ['Continue (~/.continue/config.yaml)', `models:\n  - name: ${quoted('Inferyard · ' + m)}\n    provider: openai\n    apiBase: ${quoted(u + '/v1')}\n    apiKey: ${quoted(k)}\n    model: ${quoted(m)}`]],
  Python: (u, k, m, x) => [['With the openai package', `from openai import OpenAI\n\nclient = OpenAI(base_url=${quoted(u + '/v1')}, api_key=${quoted(k)})\nanswer = client.chat.completions.create(\n    model=${quoted(m)},${effort(x) ? `\n    reasoning_effort=${quoted(effort(x))},` : ''}\n    messages=[{"role": "user", "content": "Hello"}],\n)\nprint(answer.choices[0].message.content)`]],
  'TypeScript / Node': (u, k, m, x) => [['With the openai package', `import OpenAI from 'openai'\n\nconst client = new OpenAI({ baseURL: ${quoted(u + '/v1')}, apiKey: ${quoted(k)} })\nconst answer = await client.chat.completions.create({\n  model: ${quoted(m)},${effort(x) ? `\n  reasoning_effort: ${quoted(effort(x))},` : ''}\n  messages: [{ role: 'user', content: 'Hello' }],\n})\nconsole.log(answer.choices[0]?.message.content)`]],
  curl,
  'Ollama’s API': (u, k, m) => [['Address, where it asks for Ollama’s. The key is part of it', `${u}/key/${k}`], ['Model', m]],
  'Anything else': (u, k, m) => [['Key', k], ['Address, for OpenAI’s format', u + '/v1'], ['Address, for Claude’s format', u], ['Model', m]],
}

/** The settings to show for a client name. A name such as "Claude Code on Spark" is enough. */
const presetFor = (name) => {
  const n = name.toLowerCase()
  if (n.includes('claude')) return 'Claude Code'
  if (n.includes('opencode')) return 'opencode'
  if (n.includes('codex')) return 'Codex'
  if (n.includes('cursor') || n.includes('continue')) return 'Cursor / Continue'
  if (n.includes('python')) return 'Python'
  if (n.includes('typescript') || n.includes('node') || /\bts\b/.test(n)) return 'TypeScript / Node'
  if (n.includes('curl')) return 'curl'
  if (n.includes('ollama')) return 'Ollama’s API'
  return 'Anything else'
}

/** Connecting a client: its name, what it asks for, access, and its settings. */
function setup() {
  const names = askable().filter((n) => !n.endsWith('*')), away = cloudChat().filter((n) => !names.includes(n)), option = (n) => h('option', { value: n, selected: n === state.name }, n)
  if (!names.includes(state.name) && !away.includes(state.name)) state.name = names[0] || away[0] || ''
  const alias = state.aliases.find((a) => a.name === state.name), model = metadata(state.name, alias), facts = summary(model)
  const existingKeyless = keyRows().some((k) => k.keyless)
  const make = async (e) => {
    e?.preventDefault()
    const name = $('keyname').value.trim()
    if (!name) { $('keyname-err').textContent = 'Give this client a name.'; $('keyname').setAttribute('aria-invalid', 'true'); return $('keyname').focus() }
    const most = $('keymost').value.trim(), n = most ? amount(most) : 0
    if (most && !(n > 0)) { $('keymost-err').textContent = 'Write a number, such as 500K or 2M, or leave it empty.'; $('keymost').setAttribute('aria-invalid', 'true'); return $('keymost').focus() }
    try {
      const r = await api('POST', '/keys', { name, keyless: !!$('keyless')?.checked, ...(n ? { tokens: n } : {}) })
      Object.assign(state, { secret: r.secret || '', made: r.key, heard: null, copied: false })
      await page.load(); page.render()
    } catch (x) { toast(x.message) }
  }
  const keep = async (text) => { state.copied = true; state.leaving = false; await copy(text); page.render() }
  const row = state.made && keyRows().find((k) => k.id === state.made.id)
  const keyless = state.made?.keyless
  const preset = state.presetOverride || presetFor(state.made?.name || state.clientName || '')
  const parts = state.made ? settings[preset](location.origin, keyless ? 'no-key' : state.secret, state.name || 'MODEL', model) : []
  return h('ol.steps',
    h('li', h('h3', h('label', { for: 'keyname', style: { font: 'inherit' } }, 'Client name')), h('input', { id: 'keyname', required: true, placeholder: 'Claude Code, Spark worker…', value: state.clientName || '', autocomplete: 'off', 'aria-describedby': 'keyname-err', oninput: (e) => { state.clientName = e.target.value; $('keyname-err').textContent = ''; $('keyname').removeAttribute('aria-invalid') }, onkeydown: (e) => { if (e.key === 'Enter') { e.preventDefault(); make() } } }),
      h('p.err', { id: 'keyname-err', role: 'alert' }), h('p.small.soft', 'The name is enough. Settings below follow names such as Claude Code, Codex, opencode, Python, curl or Ollama.')),
    h('li', h('h3', h('label', { for: 'model', style: { font: 'inherit' } }, 'Which model does it ask for?')), h('select', { id: 'model', onchange: (e) => { state.name = e.target.value; page.render() } }, names.map(option), away.length > 0 && h('optgroup', { label: COSTS }, away.map(option)), !names.length && !away.length && h('option', 'Nothing is running')),
      facts && h('p.small', facts),
      preset === 'opencode' && (!model.context || !model.output) && h('p.small.soft', 'OpenCode needs both context and max output. The settings omit limits until both are known.'),
      alias || isAuto(state.name) ? null : h('p.small.soft', 'This is a model’s own name. Add a name on the Models page, and you can change the model later without touching the client.')),
    h('li', { 'data-key': state.made ? 'made' : 'make' }, h('h3', state.made ? (keyless ? 'Client added without a key' : 'Its key is made') : 'Access'),
      state.made
        ? h('p.small.soft', keyless ? 'Requests without a key, or with no-key, count as this client. Anyone who can reach the gateway can use it. ' : 'It is filled in below, and shown only now. ', row && told(row).length ? capital(told(row).join(', ')) + '. ' : 'It has no limits. ', 'You can change those on the Clients page.')
        : h('form.stack.close', { onsubmit: make }, h('label', 'Tokens a day', h('input', { id: 'keymost', placeholder: state.board.each.tokens ? `Every client: ${count(state.board.each.tokens)}` : 'No limit', autocomplete: 'off', 'aria-describedby': 'keymost-err', oninput: () => { $('keymost-err').textContent = ''; $('keymost').removeAttribute('aria-invalid') } })),
          h('label.check', h('input', { type: 'checkbox', id: 'keyless', checked: !!state.keyless, disabled: existingKeyless, onchange: (e) => { state.keyless = e.target.checked; page.render() } }), h('span', 'No API key', h('small.soft', existingKeyless ? ' A keyless client already exists; remove it first.' : ' Requests without a key, or with no-key, use this client.'))),
          h('p.err', { id: 'keymost-err', role: 'alert' }), h('div', h('button.main', { type: 'submit' }, state.keyless ? 'Add without a key' : 'Make the key')))),
    state.made && h('li', h('.over2.client-format', h('h3', 'Its settings'),
      h('select', { 'aria-label': 'Settings format', onchange: (e) => { state.presetOverride = e.target.value; page.render() } },
        Object.keys(settings).map((p) => h('option', { value: p, selected: p === preset }, p)))),
    keyless && h('p.small.soft', 'No key is required. If your client asks for one, use no-key.'), parts.map(([t, text]) => {
      return h('.tight', h('p.small.soft', t), code(text, keyless ? undefined : () => keep(text), 'Copy'))
    }), state.made && heard()))
}

/** Whether the client that was just given a key has got through, and what it got. */
function heard() {
  const r = state.heard
  if (!r) return h('.heard', { role: 'status' }, status('loading', 'Waiting'), h('p', `Start ${state.made.name} and ask it anything. Its first request will show up here once it is answered.`))
  if (r.error) return h('.heard', { role: 'status' }, status('failing', 'It got here, but failed'), h('p', r.error, r.status === 404 && state.name ? [' Set its model to ', h('b', state.name), '.'] : ''))
  return h('.heard', { role: 'status' }, status('ready', 'It works'), h('p', 'It asked for ', h('b', r.asked), ', and ', h('b', r.model), ` on ${r.machine} answered in ${span(r.ms)}.`))
}

function showGuide(k) {
  const names = askable().filter((n) => !n.endsWith('*')), away = cloudChat().filter((n) => !names.includes(n))
  let chosenModel = (k.models?.find((m) => !m.endsWith('*'))) || names[0] || away[0] || 'coding'
  let chosenPreset = presetFor(k.name)
  sheet(() => {
    const alias = state.aliases.find((a) => a.name === chosenModel), model = metadata(chosenModel, alias), facts = summary(model)
    const keyText = k.keyless ? 'no-key' : '$INFERYARD_API_KEY'
    const parts = settings[chosenPreset](location.origin, keyText, chosenModel, model)
    return pane({
      title: `Setup for ${k.name}`,
      sub: k.keyless ? 'No API key required (accepts requests without a key or with no-key).' : `Replace $INFERYARD_API_KEY with the key ending in ${k.hint}.`,
      body: [
        h('.pair',
          h('label', 'Client format', h('select', { onchange: (e) => { chosenPreset = e.target.value; redraw() } },
            Object.keys(settings).map((p) => h('option', { value: p, selected: p === chosenPreset }, p)))),
          h('label', 'Model or alias', h('select', { onchange: (e) => { chosenModel = e.target.value; redraw() } },
            names.map((n) => h('option', { value: n, selected: n === chosenModel }, n)),
            away.length > 0 && h('optgroup', { label: COSTS }, away.map((n) => h('option', { value: n, selected: n === chosenModel }, n))),
            !names.length && !away.length && h('option', { value: chosenModel }, chosenModel)))),
        facts && h('p.small.soft', facts),
        parts.map(([t, text]) => h('.tight', h('p.small.soft', t), code(text))),
      ],
      foot: h('button.main', { type: 'button', onclick: shut }, 'Done'),
    })
  }, { live: true, wide: true })
}

const connect = () => {
  Object.assign(state, { secret: '', made: '', heard: null, copied: false, leaving: false, clientName: '', keyless: false, presetOverride: '' })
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
  return h('.row.key-row', { 'data-key': 'key ' + k.id }, h('div', h('h2', k.name), h('p.small.soft', k.keyless ? 'No API key. ' : `Ends in ${k.hint}. `, k.used ? `Last used ${ago(k.used)}` : 'Never used')),
    h('.keyed', h('p', u.requests || u.now ? [h('b', count(u.tokens)), most ? ` of ${count(most)}` : '', ` tokens today, not from a cache, in ${plural(u.requests, 'request')}`] : h('span.soft', 'Not used today')), most > 0 && meter(u.tokens, most),
      h('p.small' + (over(k) ? '.failing' : '.soft'), all.length ? capital(all.join(', ')) : 'No limits', u.refused ? `. Turned away ${plural(u.refused, 'time')} today.` : '', u.refused > 0 && [' ', h('button.link', { type: 'button', onclick: () => limit(k, 'tokens') }, 'Change limit')])),
    h('.acts', h('button', { 'aria-label': 'Setup for ' + k.name, onclick: () => showGuide(k) }, 'Setup'), h('button', { 'aria-label': 'Limits for ' + k.name, onclick: () => limit(k) }, 'Limits'), h('button.plain.danger', { 'aria-label': 'Remove ' + k.name, onclick: () => drop(k) }, 'Remove')))
}
