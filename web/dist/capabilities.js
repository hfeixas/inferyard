// What clients can ask of a model, and what to use when a server can't tell us.
import { api, dialog, h, page, pane, sheet, shut, toast } from './ui.js'

const levels = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max']
const support = (yes) => yes == null ? '' : yes ? 'Yes' : 'No'
const reasoning = (r) => !r ? '' : !r.supported ? 'Off' : [r.efforts?.join(', ') || 'On', r.default && `default: ${r.default}`, r.required && 'required'].filter(Boolean).join('; ')

/** Model rows carry visionKnown; the capability API omits vision when unknown. */
const vision = (x) => x.vision ?? (x.visionKnown ? false : undefined)
export const factsFor = (x) => [['Context', x.context && `${x.context.toLocaleString()} tokens`], ['Max output', x.output && `${x.output.toLocaleString()} tokens`],
  ['Reasoning', reasoning(x.reasoning)], ['Tools', support(x.toolSupport)], ['Vision', support(vision(x))]]
export const summary = (x) => factsFor(x).filter(([, v]) => v).map(([k, v]) => `${k}: ${v}`).join('. ')

/** Each scope keeps its own controls, including any unfinished values, while the other is shown. */
function fields(saved) {
  const number = (name) => h('input', { name, inputmode: 'numeric', autocomplete: 'off', value: saved[name] || '', placeholder: 'Inherit' })
  const context = number('context'), output = number('output')
  const choice = (name, value, yes, no) => h('select', { name }, h('option', { value: '' }, 'Inherit'), h('option', { value: 'true', selected: value === true }, yes), h('option', { value: 'false', selected: value === false }, no))
  const vision = choice('vision', saved.vision, 'Yes', 'No'), tools = choice('toolSupport', saved.toolSupport, 'Yes', 'No')
  const r = saved.reasoning, mode = choice('reasoning', r?.supported, 'On', 'Off')
  const required = h('input', { type: 'checkbox', name: 'required', checked: r?.required })
  const boxes = levels.map((value) => h('input', { type: 'checkbox', name: 'efforts', value, checked: r?.efforts?.includes(value) }))
  const selected = () => boxes.filter((b) => b.checked && !b.disabled).map((b) => b.value)
  const preferred = h('select', { name: 'default' })
  const options = h('.stack', h('fieldset.efforts', h('legend', 'Effort levels'), h('.levels', boxes.map((b) => h('label.check', b, b.value))),
    h('p.small.soft', 'Leave all unchecked if the model has no known levels. Select none if it can turn reasoning off.')),
    h('label.check', required, 'Reasoning is required'), h('label', 'Default effort', preferred))
  const update = () => {
    options.hidden = mode.value !== 'true'
    boxes[0].disabled = required.checked
    if (required.checked) boxes[0].checked = false
    const was = preferred.value, efforts = selected()
    preferred.replaceChildren(h('option', { value: '' }, 'Model decides'), ...efforts.map((v) => h('option', { selected: v === was }, v)))
    preferred.disabled = !efforts.length
  }
  mode.onchange = required.onchange = update
  for (const b of boxes) b.onchange = update
  update()
  if (r?.default) preferred.value = r.default
  const el = h('.stack', h('.pair', h('label', 'Context (tokens)', context), h('label', 'Max output (tokens)', output)),
    h('.pair', h('label', 'Tools', tools), h('label', 'Vision', vision)), h('label', 'Reasoning', mode), options)
  const reset = () => {
    for (const field of [context, output, tools, vision, mode]) field.value = ''
    for (const box of [...boxes, required]) box.checked = false
    update()
  }
  const read = () => {
    const data = {}
    for (const n of [context, output]) if (n.value.trim()) data[n.name] = Number(n.value)
    for (const field of [tools, vision]) if (field.value) data[field.name] = field.value === 'true'
    if (mode.value === 'false') data.reasoning = { supported: false }
    if (mode.value === 'true') data.reasoning = { supported: true, efforts: selected(), default: preferred.value || undefined, required: required.checked }
    return data
  }
  const wrong = (data) => {
    for (const n of [context, output]) if (n.value.trim() && (!/^\d+$/.test(n.value.trim()) || data[n.name] < 1 || data[n.name] > 2147483647)) return [n, 'Enter a whole number from 1 to 2,147,483,647 or leave it blank to inherit.']
    if (data.context && data.output > data.context) return [output, 'Max output can’t exceed the context window.']
    const efforts = data.reasoning?.efforts
    if (efforts?.length === 1 && efforts[0] === 'none') return [boxes[0], 'Choose at least one level above none, or set reasoning to Off.']
  }
  return { el, reset, read, wrong, initial: JSON.stringify(read()), dirty: false }
}

export async function capabilities(id, place, where) {
  const loading = h('p.soft', { role: 'status' }, 'Reading capabilities…'), title = 'Capabilities', sub = `${id} on ${where}`
  sheet(() => pane({ title, sub, body: loading }))
  let data
  try { data = await api('GET', '/capabilities?' + new URLSearchParams({ id, place })) } catch (e) { loading.textContent = e.message; return }
  if (!dialog.open || !loading.isConnected) return
  const { detected, effective, model, server } = data
  const scopes = { model: fields(model || {}), server: fields(server || {}) }
  const scope = h('select', { name: 'scope' }, h('option', { value: 'model' }, 'All deployments of this model'), h('option', { value: 'server', selected: !!Object.keys(server || {}).length }, `Only on ${where}`))
  const body = h('div'), error = h('p.err', { role: 'alert' }), saveButton = h('button.main', { type: 'submit' }, 'Save'), cancel = h('button', { type: 'button', onclick: shut }, 'Cancel')
  const show = () => { body.replaceChildren(scopes[scope.value].el); error.textContent = '' }
  scope.onchange = show
  show()
  const reset = h('button.plain.end', { type: 'button', onclick: () => { scopes[scope.value].reset(); changed() } }, 'Reset this scope')
  const changed = () => {
    error.textContent = ''
    const f = scopes[scope.value]
    f.dirty = JSON.stringify(f.read()) !== f.initial
    const model = scopes.model.dirty, server = scopes.server.dirty
    saveButton.disabled = !model && !server
    saveButton.textContent = model && server ? 'Save both scopes' : model ? 'Save for all deployments' : server ? 'Save for this deployment' : 'Save'
  }
  const controls = h('fieldset.capabilities.stack', { onchange: changed, oninput: (e) => { if (e.target.type === 'text') changed() } }, h('label', 'Apply to', scope),
    h('p.small.soft', 'Deployment settings take priority over model settings. Blank fields inherit from the model or use detected values.'), body)
  changed()
  const save = async () => {
    if (saveButton.disabled) return
    const all = Object.entries(scopes).filter(([, f]) => f.dirty).map(([key, f]) => ({ key, f, values: f.read() }))
    for (const { key, f, values } of all) {
      const wrong = f.wrong(values)
      if (wrong) { scope.value = key; show(); error.textContent = wrong[1]; wrong[0].focus(); return }
    }
    controls.disabled = saveButton.disabled = reset.disabled = cancel.disabled = true
    saveButton.textContent = 'Saving…'
    let saved = 0
    try {
      for (const { key, f, values } of all) {
        await api('PUT', '/capabilities', { id, place: key === 'server' ? place : undefined, ...values })
        f.initial = JSON.stringify(values)
        f.dirty = false
        saved++
      }
      if (controls.isConnected) dialog.close()
      toast('Capabilities saved')
    } catch (e) {
      controls.disabled = reset.disabled = cancel.disabled = false
      scope.value = all[saved].key; show(); changed()
      error.textContent = (saved ? 'Model saved. This deployment wasn’t saved. ' : '') + e.message
    }
    if (saved) {
      try { await page.load({ refreshClouds: true }) } catch (e) { toast(`Saved, but couldn’t refresh the models. ${e.message}`) }
    }
  }
  sheet(() => pane({ title, sub, save, body: [h('.tight', h('h3', 'In use on this deployment'), h('p', summary(effective) || 'No known capabilities.'),
    (Object.keys(model || {}).length || Object.keys(server || {}).length) > 0 && h('p.small.soft', `Detected: ${summary(detected) || 'Unknown'}`)), controls], foot: [error, saveButton, cancel, reset] }), { keep: () => controls.disabled })
  scope.focus()
}
