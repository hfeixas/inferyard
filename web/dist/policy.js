// A private draft: only Save changes the route and its shared slot limits.
import { api, dialog, h, icon, offered, page, pane, sheet, shut, state, toast } from './ui.js'
import { chooser } from './menu.js'

const lower = s => s.toLowerCase()
const same = (a, b) => lower(a) === lower(b)
const option = (value, text = value) => h('option', { value }, text)
const numeric = { type: 'number', inputmode: 'numeric', min: 0, step: 1 }

// Use the same names clients send. Model IDs can contain slashes themselves;
// a qualified name is one we actually found, not a split at the first slash.
function inventory() {
  const models = new Map(), exact = new Map(), machines = new Map(), deployments = new Map()
  function add(machine, place, id, cloud) {
    const key = place + ' ' + id
    if (deployments.has(key)) return
    const qualified = machine + '/' + id, scope = { id: 'model ' + lower(id), name: id }
    deployments.set(key, { machine, id, qualified })
    const model = models.get(lower(id)) || { target: id, hosts: new Set(), scopes: [scope] }
    model.hosts.add(machine)
    model.cloud ||= cloud
    models.set(lower(id), model)
    const host = machines.get(lower(machine))
    exact.set(lower(qualified), { target: qualified, note: 'Only on ' + machine, cloud, scopes: [scope, ...(host?.scopes || [])] })
  }
  for (const m of state.machines) for (const s of m.servers) {
    if (!offered(m, s)) continue
    machines.set(lower(m.name), { target: m.name, note: 'Any suitable model', cloud: s.cloud, scopes: [{ id: 'machine ' + m.id, name: m.name }] })
    for (const x of s.models) if (x.kind === 'chat') add(m.name, s.place, x.id, s.cloud)
  }
  for (const x of state.clouds) if (x.kind === 'chat') add(x.machine, x.place, x.id, true)
  for (const m of models.values()) m.note = [...m.hosts].join(', ')
  return { models, exact, machines, deployments }
}

export function policy(name) {
  const { models, exact, machines, deployments } = inventory()
  const routes = new Map(state.aliases.map(a => [a.name, a]))
  for (const a of state.auto) routes.set('auto:' + a.kind, a)
  if (name === 'auto') name = 'auto:code'
  if (!routes.has(name)) name = routes.keys().next().value
  const limits = new Map([...state.board.machines, ...state.board.models].map(r => [r.id, r.atOnce || 0]))
  const edited = new Map()
  let route, previous, targets, saving = false, request = 0, timer, dragging = -1
  const select = h('select', { id: 'policy-name', onchange: () => {
    if (keep()) select.value = name
    else start(select.value)
  } }, [...routes.keys()].map(k => option(k)))
  const spill = h('input', { type: 'checkbox', id: 'policy-spill', onchange: () => changed() })
  const spillLabel = h('label.check', spill, h('span', 'Spill to the next target when full', h('small.soft', 'Otherwise, wait for a slot.')))
  const list = h('ol.policy-chain', { 'aria-label': 'Target priority' })
  const note = h('p.small.soft'), trial = h('p.small.policy-trial'), announce = h('p.sr', { role: 'status' })
  const add = h('button', { type: 'button', id: 'policy-add', onclick: () => connect(targets.length, add) })
  const end = h('.policy-end', icon('auto'), 'Then let auto choose a suitable local model')
  const busy = h('select', { id: 'policy-busy', onchange: () => { extraLabel.hidden = !busy.value; changed() } })
  const extra = h('input', { ...numeric, id: 'policy-extra', max: 1000000, placeholder: 'Fill server slots', oninput: () => changed(250) })
  const extraLabel = h('label', 'Extra concurrent requests', extra, h('small.soft', 'Leave blank to fill just the server slots. A number also counts toward gateway limits.'))
  const result = h('div', { id: 'policy-result', role: 'status', 'aria-atomic': 'true' })
  const preview = h('button', { type: 'button', id: 'policy-preview', onclick: () => simulate() }, icon('play'), 'Simulate')
  const err = h('p.err', { role: 'alert' })
  const save = h('button.main', { type: 'button', id: 'policy-save', onclick: apply }, 'Save policy')
  const reset = h('button.plain.end', { type: 'button', onclick: () => { start(name); select.focus() } }, 'Reset draft')
  const editor = h('.policy-work', h('label', 'Route', select), note, trial, list, add, end, spillLabel,
    h('p.small.soft', 'Slot limits count concurrent gateway requests across all routes. A model limit covers every machine serving it. Leave blank or enter 0 for no limit.'))
  const simulator = h('section.policy-test', h('h3', 'Route preview'), h('p.small.soft.policy-sample'), h('label', 'Simulate load', busy), extraLabel, preview, result)
  const panel = pane({ title: 'Routing policy', body: [editor, simulator, announce], foot: [err, save, h('button', { type: 'button', onclick: shut }, 'Cancel'), reset] })
  panel.classList.add('policy')
  sheet(() => panel, { wide: true, keep })
  start(name)
  select.focus()

  function dirty() {
    return edited.size || spill.checked !== previous.spill || targets.length !== previous.targets.length || targets.some((t, i) => t !== previous.targets[i])
  }
  function keep() {
    return saving || (dirty() && !confirm('Discard the unsaved routing changes?'))
  }
  function start(key) {
    name = select.value = key
    route = routes.get(name)
    previous = { targets: route.targets || [], spill: !!route.spill }
    targets = [...previous.targets]
    spill.checked = previous.spill
    end.hidden = !route.kind
    spillLabel.hidden = !!route.kind
    note.textContent = route.kind ? 'Auto moves on at a slot limit you set. When only the server is full, it waits for your preferred target. Clouds must be chosen explicitly.' : 'Try the first model, then its fallbacks. Drag a target or use the arrows to change the order.'
    const shape = route.kind === 'vision' ? ' with an image' : route.kind === 'code' ? ' with tools' : ''
    simulator.querySelector('.policy-sample').textContent = `New chat${shape}, 128 tokens in and 128 out. No inference, trial or client key limits.`
    edited.clear()
    extra.value = ''
    extraLabel.hidden = true
    busy.replaceChildren(option('', 'Current load'), ...[...deployments].map(([key, d]) => option(key, d.qualified)))
    draw()
  }
  function info(target) {
    const id = lower(target)
    if (!route.kind && (id === 'auto' || routes.get(id)?.kind)) return { note: 'Pick automatically', scopes: [] }
    return exact.get(id) || models.get(id) || (route.kind && machines.get(id)) || { note: 'Not available now', scopes: [] }
  }
  function buttons(t, i) {
    const act = (what, label, onclick, disabled) => h('button.plain.only', { type: 'button', title: label, 'aria-label': label, disabled, onclick, 'data-action': what }, icon(what))
    return h('.policy-actions', act('up', `Move ${t} up`, () => move(i, i - 1, 'up'), !i),
      act('down', `Move ${t} down`, () => move(i, i + 1, 'down'), i === targets.length - 1),
      act('close', `Remove ${t}`, () => {
        targets.splice(i, 1)
        draw()
        announce.textContent = `${t} removed.`
        ;(list.children[i]?.querySelector('[data-action=close]') || add).focus()
      }))
  }
  function move(from, to, action) {
    if (from === to || from < 0) return
    const animate = !matchMedia('(prefers-reduced-motion: reduce)').matches
    const before = animate && new Map([...list.children].map((el, i) => [targets[i], el.getBoundingClientRect().top]))
    targets.splice(to, 0, ...targets.splice(from, 1))
    draw()
    if (animate) {
      // On a second move, start at the visible position of each interrupted row.
      const after = [...list.children].map(el => el.getBoundingClientRect().top)
      targets.forEach((t, i) => {
        const distance = before.get(t) - after[i]
        if (distance) list.children[i].animate([{ transform: `translateY(${distance}px)` }, { transform: 'none' }], { duration: 190, easing: 'cubic-bezier(.23,1,.32,1)' })
      })
    }
    announce.textContent = `${targets[to]} moved to position ${to + 1} of ${targets.length}.`
    const controls = list.children[to].querySelector('.policy-actions')
    ;(controls.querySelector(`[data-action=${action}]:enabled`) || controls.querySelector('button:enabled')).focus()
  }
  function slots(scope) {
    const { id, name } = scope, was = limits.get(id) || 0
    const label = id.startsWith('model ') ? 'Model slots' : 'Machine slots'
    const input = h('input', { ...numeric, 'data-scope': id, 'aria-label': `${label} for ${name}`, value: (edited.get(id)?.atOnce ?? was) || '', placeholder: 'No limit', oninput: () => {
      const atOnce = Number(input.value)
      if (atOnce === was && input.validity.valid) edited.delete(id)
      else edited.set(id, { id, name, was, atOnce })
      for (const other of list.querySelectorAll('input')) if (other !== input && other.dataset.scope === id) other.value = input.value
      changed(250)
    } })
    return h('label.policy-slots', label, input)
  }
  function node(t, i) {
    const item = info(t), drag = targets.length > 1
    const grip = h('span.policy-grip', { 'aria-hidden': 'true', title: drag ? 'Drag to reorder' : '' }, h('span', i + 1))
    const card = h('.policy-node', { 'data-target': t, draggable: String(drag) },
      grip, h('.policy-title', h('b', t), h('small.soft', item.note, item.cloud && h('span.policy-cost', ' · Cloud, may cost money'))), buttons(t, i),
      item.scopes.length > 0 && h('.policy-thresholds', item.scopes.map(slots)))
    if (drag) {
      card.ondragstart = e => {
        if (e.target.closest('input,button')) { e.preventDefault(); return }
        dragging = i
        e.dataTransfer.effectAllowed = 'move'
        e.dataTransfer.setData('text/plain', t)
        card.classList.add('dragging')
      }
      card.ondragend = clearDrag
      card.ondragover = e => { if (dragging >= 0) { e.preventDefault(); mark(i) } }
      card.ondrop = e => { if (dragging >= 0) { e.preventDefault(); drop(i) } }
      // Native HTML drag is not available on every touch screen.
      grip.onpointerdown = e => {
        if (e.pointerType === 'mouse' || !e.isPrimary) return
        grip.setPointerCapture(e.pointerId)
        dragging = i
        card.classList.add('dragging')
      }
      grip.onpointermove = e => {
        if (!grip.hasPointerCapture(e.pointerId)) return
        const under = document.elementFromPoint(e.clientX, e.clientY)?.closest('.policy-node')
        if (under) mark(targets.indexOf(under.dataset.target))
      }
      grip.onpointerup = e => {
        if (!grip.hasPointerCapture(e.pointerId)) return
        const under = list.querySelector('.drop-before,.drop-after')
        if (under) drop(targets.indexOf(under.dataset.target))
        else clearDrag()
      }
      grip.onpointercancel = clearDrag
    }
    const insert = h('button.only.policy-connect', { type: 'button', title: `Connect after ${t}`, 'aria-label': `Connect after ${t}`, onclick: () => connect(i + 1, insert) }, icon('plus'))
    return h('li', card, i < targets.length - 1 && insert)
  }
  function mark(i) {
    for (const c of list.querySelectorAll('.drop-before,.drop-after')) c.classList.remove('drop-before', 'drop-after')
    if (i !== dragging && i >= 0) list.children[i].firstChild.classList.add(i < dragging ? 'drop-before' : 'drop-after')
  }
  function clearDrag() {
    dragging = -1
    list.querySelector('.dragging')?.classList.remove('dragging')
    mark(-1)
  }
  function drop(i) {
    const from = dragging
    clearDrag()
    move(from, i, 'up')
  }
  function draw() {
    editor.querySelector('.policy-picker')?.remove()
    const scopes = new Set(targets.flatMap(t => info(t).scopes.map(s => s.id)))
    for (const key of edited.keys()) if (!scopes.has(key)) edited.delete(key)
    list.replaceChildren(...targets.map(node))
    add.replaceChildren(icon('plus'), targets.length ? 'Add fallback' : 'Connect a target')
    changed()
  }
  function connect(index, button) {
    editor.querySelector('.policy-picker')?.remove()
    const taken = new Set(targets.map(lower))
    taken.add(lower(name))
    const items = []
    function group(title, choices) {
      for (const { target, note, cloud } of choices) {
        if (taken.has(lower(target))) continue
        taken.add(lower(target))
        items.push({ group: title, id: target, text: target, note: note + (cloud ? ' · Cloud, may cost money' : ''), find: note, act: () => {
          targets.splice(index, 0, target)
          draw()
          announce.textContent = `${target} connected at position ${index + 1}.`
          list.children[index].querySelector('button:enabled').focus()
        } })
      }
    }
    if (route.kind) group('Machine', machines.values())
    group('Model on any machine', models.values())
    group('Exact machine/model', exact.values())
    if (!route.kind) group('Automatic', ['auto', ...state.auto.map(a => 'auto:' + a.kind)].map(target => ({ target, note: 'Pick a suitable model' })))
    const pick = chooser({ label: 'Connect a target', placeholder: 'Find a machine or model', items: () => items, most: 80 })
    const close = () => { picker.remove(); button.focus() }
    const picker = h('.policy-picker', h('.buttons', h('b', index ? 'Connect after ' + targets[index - 1] : 'Choose a first target'), h('button.plain.only.end', { type: 'button', 'aria-label': 'Close choices', onclick: close }, icon('close'))), pick.el)
    picker.onkeydown = e => { if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); close() } }
    button.after(picker)
    pick.input.focus()
    picker.scrollIntoView({ block: 'nearest' })
  }
  function draft() { return { name, targets, spill: spill.checked, slots: [...edited.values()] } }
  function changed(delay = 0) {
    clearTimeout(timer)
    request++
    for (const card of list.querySelectorAll('.chosen')) card.classList.remove('chosen')
    const blocked = route.trial && targets.length && !same(targets[0], previous.targets[0])
    trial.hidden = !route.trial
    if (route.trial) trial.textContent = blocked ? 'End the trial before saving a different first model.' : `Trial: ${route.trial.model} still gets ${route.trial.share}% of conversations.`
    const invalid = !route.kind && !targets.length ? 'Connect at least one model.' : list.querySelector('input:invalid') ? 'Slot limits must be whole numbers, 0 or higher.' : ''
    err.textContent = invalid
    reset.disabled = !dirty()
    save.disabled = saving || !!invalid || !!blocked || reset.disabled
    preview.disabled = !!invalid
    result.replaceChildren()
    if (!invalid) timer = setTimeout(simulate, delay)
  }
  async function simulate() {
    clearTimeout(timer)
    const turn = ++request
    if (!dialog.open || !panel.isConnected) return
    for (const card of list.querySelectorAll('.chosen')) card.classList.remove('chosen')
    if (busy.value && !extra.validity.valid) { result.textContent = 'Use a whole number from 0 to 1,000,000.'; preview.disabled = false; return }
    preview.disabled = true
    result.textContent = 'Checking the route…'
    try {
      const r = await api('POST', '/preview', { ...draft(), busy: busy.value, extra: busy.value ? Number(extra.value) : 0 })
      if (turn !== request) return
      if (r.choice >= 0) list.children[r.choice].firstChild.classList.add('chosen')
      const picked = r.choice < 0 ? 'Automatic pick' : r.choice === 0 ? 'First choice' : `Choice ${r.choice + 1}`
      result.replaceChildren(h('div', h('strong', r.model ? `${r.model} on ${r.machine}` : 'No route available'), h('p', r.model && `${picked}. `, r.what),
        r.slots > 0 && h('p.small.soft', `${r.busy} of ${r.slots} server slots busy`), r.cloud && h('p.policy-cost', 'Cloud, may cost money'),
        r.path.length > 0 && h('ol', { 'aria-label': 'Passed over' }, r.path.map(s => h('li', h('b', s.model, s.machine && ` on ${s.machine}`), h('p.soft', s.what))))))
    } catch (e) { if (turn === request) result.textContent = e.message }
    finally { if (turn === request) preview.disabled = false }
  }
  async function apply() {
    if (save.disabled) return
    saving = save.disabled = reset.disabled = true
    panel.querySelector('.body').inert = true
    save.textContent = 'Saving…'
    try {
      await api('PUT', '/policy', { ...draft(), previous })
    } catch (e) {
      saving = save.disabled = reset.disabled = false
      panel.querySelector('.body').inert = false
      save.textContent = 'Save policy'
      err.textContent = e.message
      return
    }
    dialog.close()
    try {
      await page.load()
      page.render()
      toast(`Saved routing for ${name}`)
    } catch (e) { toast(`Saved routing for ${name}. Could not refresh: ${e.message}`) }
  }
}
