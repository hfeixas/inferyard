// Clouds: accounts that the gateway asks itself, each with a key that stays on the gateway.
import { api, dialog, h, icon, page, pane, plural, sheet, shut, state, status, sure, toast } from './ui.js'
import { held, limitButton, rowOf } from './limits.js'
import { share } from './models.js'

const mine = (m) => state.accounts?.find((a) => a.id === m.id)
/** What a cloud is called: by its own name, unless it was given another. */
export const called = (m) => m.name === m.servers[0]?.engine && m.name !== 'other' ? m.servers[0].name : m.name

/** Asks for a key, and for a new cloud also which one and where it is. was is the account that gets another key. */
async function ask(was) {
  let all
  try { all = await api('GET', '/accounts') } catch (e) { return toast(e.message) }
  let busy = false, named = false
  const find = () => all.providers.find((p) => p.id === (was ? was.provider : which.value))
  const which = h('select', { id: 'which', onchange: () => { named = false; draw() } }, all.providers.map((p) => h('option', { value: p.id }, p.name)))
  const bad = h('p.err', { role: 'alert', id: 'key-err' }), told = h('p.small.soft', { role: 'status' })
  const clean = () => { bad.textContent = ''; key.removeAttribute('aria-invalid') }
  const key = h('input', { id: 'key', type: 'password', autocomplete: 'off', spellcheck: 'false', 'aria-describedby': 'key-err', oninput: clean })
  const base = h('input', { id: 'base', type: 'url', autocomplete: 'off', spellcheck: 'false', oninput: clean }), name = h('input', { id: 'called', autocomplete: 'off', spellcheck: 'false', maxlength: 40, oninput: () => { named = true; clean() } })
  const go = h('button.main', { type: 'submit' }), rest = h('.stack')
  /** A name that is still free: openai, then openai-2. */
  const free = (id) => { const taken = [...all.accounts, ...state.machines].map((a) => a.name.toLowerCase()); let n = 1; while (taken.includes(n > 1 ? `${id}-${n}` : id)) n++; return n > 1 ? `${id}-${n}` : id }
  function draw() {
    const p = find()
    if (!named) name.value = was ? was.name : free(p.id === 'other' ? 'cloud' : p.id)
    base.placeholder = p.id === 'azure' ? 'https://YOUR-RESOURCE.openai.azure.com' : 'https://llm.example.com/v1'
    rest.replaceChildren(...[!was && !p.base && h('label', 'Address', base, h('small.soft', p.id === 'azure' ? 'The endpoint of your resource, as Azure shows it.' : 'Where it answers in OpenAI’s format or Claude’s.')),
      h('label', p.id === 'other' ? 'Key, if it needs one' : 'Key', key, p.keys && h('small.soft', h('a', { href: p.keys, target: '_blank', rel: 'noreferrer' }, `Get a key from ${p.name}`))),
      !was && h('label', 'Name', name, h('small.soft', `Shown on these pages. Ask for ${name.value}/MODEL to mean a model at this one.`))].filter(Boolean))
    go.replaceChildren(was ? 'Use this key' : 'Add it')
  }
  const save = async () => {
    if (busy) return
    busy = go.ariaDisabled = true; clean(); told.textContent = `Checking the key with ${find().id === 'other' ? 'it' : find().name}…`
    try {
      const r = was ? await api('PUT', '/accounts/' + encodeURIComponent(was.id), { key: key.value }) : await api('POST', '/accounts', { provider: which.value, name: name.value, key: key.value, base: find().base ? '' : base.value })
      key.value = ''
      dialog.close(); state.accounts = null; await page.load(); page.render()
      toast(was ? 'It uses the new key' : `${find().id === 'other' ? r.name : find().name} is ready, with ${plural(r.models, 'model')}`)
    } catch (e) { bad.textContent = e.message; if (/key/.test(e.message)) { key.setAttribute('aria-invalid', 'true'); key.focus() } }
    busy = false; go.ariaDisabled = null; told.textContent = ''
  }
  draw()
  sheet(() => pane({ title: was ? `A new key for ${was.name}` : 'Add a cloud', sub: was ? 'The old one is used until this one is accepted.' : 'The gateway asks it directly. Nothing is sent there until a client asks for one of its models, or a name leads to one.', save,
    body: [!was && h('label', 'Which one?', which), rest, bad, h('p.small.soft', 'The key is kept on the gateway, in a file only it can read. It goes to this cloud alone, and isn’t shown again.')],
    foot: [go, h('button', { type: 'button', onclick: shut }, 'Cancel'), told] }))
  ;(was ? key : which).focus()
}

export const addCloud = () => ask()

const drop = (m) => sure(`Remove ${called(m)}?`, ['Its key is deleted here, and its models can’t be asked any more. Names that lead to them go on to their next choice.', 'The key itself still works. To end it, delete it at the cloud as well.'], 'Remove it',
  async () => { await api('DELETE', '/accounts/' + encodeURIComponent(m.id)); dialog.close(); state.accounts = null; await page.load(); page.render(); toast('Removed') }, 'Keep it')

function card(m) {
  const s = m.servers[0], a = mine(m), row = rowOf('machine ' + m.id), refused = s.state === 'needs-key'
  return h('section.panel.card', { 'data-key': 'cloud ' + m.id, 'aria-label': called(m) },
    h('header', h('div', h('h2', called(m)), h('p.small.soft', [called(m) !== s.name && s.engine !== 'other' && s.name, s.engine === 'other' && a && new URL(a.base).host, a?.hint && `Key ends in ${a.hint}`].filter(Boolean).join(', ') || 'Cloud')), status(refused ? 'needs-key' : s.shared ? 'ready' : 'off')),
    h('ul', h('li', h('div', h('b', plural(s.count, 'model')), h('p.small.soft', refused ? s.why : s.why ? `${s.why} It is asked again soon.` : s.checking ? `Finding out which it answers with. ${s.checking} to go.` : 'May cost money. Asked only when a client or a name wants one.')),
      h('.acts', refused ? h('button', { onclick: () => ask(a), 'aria-label': `New key for ${m.name}` }, 'New key') : s.shared ? h('button.plain', { onclick: () => share(s.place, false), 'aria-label': `Stop using ${called(m)}` }, 'Stop using') : h('button', { onclick: () => share(s.place, true), 'aria-label': `Use ${called(m)}` }, 'Use')))),
    h('footer', h('span.small.soft', held(row)), h('.acts', !refused && h('button.plain', { onclick: () => ask(a), 'aria-label': `New key for ${m.name}` }, 'New key'), limitButton(row), h('button.plain.danger', { 'aria-label': 'Remove ' + called(m), onclick: () => drop(m) }, 'Remove'))))
}

export function clouds() {
  const all = state.machines.filter((m) => m.account)
  return all.length > 0 && h('section.clouds', { 'data-key': 'clouds', 'aria-label': 'Clouds' }, h('h2.lead', 'Clouds'), h('.cards', all.map(card)))
}
export const cloudButton = () => h('button', { type: 'button', onclick: addCloud }, icon('plus'), 'Add a cloud')
