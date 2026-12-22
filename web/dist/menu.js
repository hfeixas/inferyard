// A list to choose from by clicking, typing or the arrow keys.
import { dialog, drop, h, icon, settle } from './ui.js'

const words = (typed) => typed.toLowerCase().split(/\s+/).filter(Boolean)
const inOrder = (text, word) => { let i = 0; for (const c of text) if (c === word[i]) i++; return i === word.length }

/** The items that have every word typed, or, when none has, those that have its letters in order: "deepsek" finds DeepSeek. */
export function find(items, typed) {
  const all = words(typed), text = (x) => `${x.text} ${x.find || ''}`.toLowerCase()
  const right = items.filter((x) => all.every((w) => text(x).includes(w)))
  return right.length ? right : items.filter((x) => !x.quiet && all.every((w) => w.length > 2 && inOrder(x.text.toLowerCase(), w)))
}

let n = 0
/**
 * A field with its list. items() gives { group, id, text, note, end, act }; a quiet one comes up only when typed for,
 * and a still one is never chosen until it is: it is in use already, or can't answer.
 * other(typed) may give one more, for what is on no list: it has to be chosen on purpose, never by a stray Enter.
 */
export function chooser({ label, placeholder, items, other, most = 100 }) {
  const id = 'list' + ++n
  let at = 0, shown = [], more = 0
  const input = h('input', { role: 'combobox', 'aria-expanded': 'true', 'aria-controls': id, 'aria-autocomplete': 'list', 'aria-label': label, placeholder, autocomplete: 'off', spellcheck: 'false' })
  const list = h('.options', { id, role: 'listbox', 'aria-label': label }), none = h('p.none', { role: 'status', hidden: true })
  const look = () => {
    const typed = input.value.trim(), all = items(typed)
    const fit = typed ? find(all, typed) : all.filter((x) => !x.quiet)
    shown = fit.slice(0, most)
    more = (typed ? fit.length : all.length) - shown.length
    const own = typed && !all.some((x) => x.text.toLowerCase() === typed.toLowerCase()) && other?.(typed)
    if (own) shown.push({ ...own, unsure: true })
  }
  const draw = () => {
    const was = shown[at]?.id
    look()
    const same = shown.findIndex((x) => x.id === was)
    at = same >= 0 ? same : shown.findIndex((x) => !x.unsure && !x.still)
    if (at < 0 && input.value.trim()) at = shown.findIndex((x) => !x.unsure)
    paint()
  }
  const paint = () => {
    const groups = Map.groupBy(shown, (x) => x.group || '')
    settle(list, h('.options', { id, role: 'listbox', 'aria-label': label }, [...groups].map(([name, all]) => h('div', { role: 'group', 'aria-label': name || label, 'data-key': 'group ' + name }, name && h('p', { 'aria-hidden': 'true' }, name), all.map((x) => {
      const i = shown.indexOf(x)
      return h('.option', { role: 'option', id: `${id}-${i}`, 'data-key': x.id, 'aria-selected': String(i === at), onclick: () => x.act(), onpointermove: () => { if (at !== i) { at = i; paint() } } },
        h('div', h('b', x.text), x.note && h('span.small', x.note)), x.end && h('.end', x.end))
    })))))
    none.hidden = shown.length > 0 && !more
    none.textContent = !shown.length ? 'Nothing matches.' : more ? `${more} more. Type to find ${more === 1 ? 'it' : 'one'}.` : ''
    at >= 0 ? input.setAttribute('aria-activedescendant', `${id}-${at}`) : input.removeAttribute('aria-activedescendant')
  }
  const go = (to) => { at = (to + shown.length) % shown.length; paint(); list.querySelector('[aria-selected=true]')?.scrollIntoView({ block: 'nearest' }) }
  input.oninput = () => { at = -1; shown = []; draw(); list.scrollTop = 0 }
  input.onkeydown = (e) => {
    if (e.key === 'ArrowDown' && shown.length) { e.preventDefault(); go(at + 1) } else if (e.key === 'ArrowUp' && shown.length) { e.preventDefault(); go(at < 0 ? -1 : at - 1) } else if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); shown[at]?.act() }
  }
  draw()
  return { el: h('.chooser', h('.typed', icon('find'), input), list, none), input, draw }
}

/** Opens a chooser under a button. It closes before what was chosen is done. */
export function menu(from, title, { items, other, ...rest }) {
  const closing = (x) => x && { ...x, act: () => { dialog.close(); x.act() } }
  const c = chooser({ label: title, ...rest, items: (typed) => items(typed).map(closing), other: other && ((typed) => closing(other(typed))) })
  drop(from, h('div', h('h2', { id: 'says' }, title), c.el), c.draw)
  c.input.focus()
}

/** Opens a list to tick under a button: items are { id, note, has }, act gets the ids of those ticked. */
export function several(from, title, { items, word, act, more: [text, other] }) {
  const boxes = items.map((x) => h('input', { type: 'checkbox', value: x.id, checked: x.has, disabled: x.has })), picked = () => boxes.filter((b) => b.checked && !b.disabled).map((b) => b.value)
  const go = h('button.main', { type: 'submit' }), draw = () => { const n = picked().length; go.disabled = !n; go.textContent = word(n) }
  drop(from, h('form.several', { onsubmit: (e) => { e.preventDefault(); const all = picked(); if (all.length) { dialog.close(); act(all) } }, onchange: draw }, h('h2', { id: 'says' }, title),
    h('.options', items.map((x, i) => h('label.tick', boxes[i], h('span', h('b', x.id), x.note && h('span.small', x.note)), x.has && h('span.state.off', 'In use')))),
    h('footer', go, h('button.plain', { type: 'button', onclick: () => { dialog.close(); other() } }, icon('plus'), text))))
  draw()
  ;(boxes.find((b) => !b.disabled) || go).focus()
}
