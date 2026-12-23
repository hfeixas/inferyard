const toggle = document.querySelector('.menu-toggle')
const header = document.querySelector('.navbar')
const menu = document.querySelector('#menu')
toggle.hidden = false

function showMenu(open) {
  toggle.setAttribute('aria-expanded', String(open))
  if (open) menu.querySelector('a').focus()
}

toggle.addEventListener('click', () => showMenu(toggle.getAttribute('aria-expanded') !== 'true'))
document.addEventListener('keydown', (event) => {
  if (event.key === 'Escape' && toggle.getAttribute('aria-expanded') === 'true') {
    showMenu(false)
    toggle.focus()
  }
})
document.addEventListener('click', (event) => {
  if (!toggle.contains(event.target)) showMenu(false)
})
header.addEventListener('focusout', (event) => {
  if (event.relatedTarget && !header.contains(event.relatedTarget)) showMenu(false)
})

// This example runs entirely in the browser. No model or network access.
const demo = document.querySelector('.demo-panel')
if (demo) {
  const machines = [...demo.querySelectorAll('.machines button')]
  const disconnect = demo.querySelector('#disconnect')
  const status = demo.querySelector('[role=status]')
  let primary = 0
  let offline = -1

  function route() {
    const active = offline === primary ? 1 - primary : primary
    const { model, host } = machines[active].dataset
    demo.dataset.active = active
    machines.forEach((machine, i) => {
      machine.setAttribute('aria-pressed', String(i === primary))
      machine.disabled = i === offline
      machine.querySelector('.state').textContent = i === offline ? 'Offline' : i === primary ? 'Primary' : 'Fallback'
    })
    const target = offline === -1 ? primary : offline
    const name = machines[target].dataset.host
    disconnect.textContent = offline === -1 ? `Take ${name} offline` : `Reconnect ${name}`
    status.textContent = active === primary
      ? `${model} on ${host} answers requests for coding.`
      : `${model} on ${host} takes over while ${name} is offline.`
  }

  machines.forEach((machine, i) => machine.addEventListener('click', () => {
    primary = i
    route()
  }))
  disconnect.addEventListener('click', () => {
    offline = offline === -1 ? primary : -1
    route()
  })
  demo.querySelector('#reset').addEventListener('click', () => {
    primary = 0
    offline = -1
    route()
  })
}

const tour = document.querySelector('.tour')
if (tour) {
  const descriptions = {
    requests: 'Requests dashboard with the tool, model, machine and response time for each request',
    usage: 'Usage dashboard showing tokens read, written and cached over time',
    limits: 'Limits dashboard comparing today’s usage and monthly spend with their caps'
  }
  const choices = tour.querySelectorAll('[data-page]')
  const preview = tour.querySelector('#preview')
  const enlarge = tour.querySelector('#enlarge')
  const dialog = tour.querySelector('dialog')
  choices.forEach(choice => choice.addEventListener('click', () => {
    const page = choice.dataset.page
    if (choice.getAttribute('aria-pressed') === 'true') return
    choices.forEach(button => button.setAttribute('aria-pressed', String(button === choice)))
    preview.alt = descriptions[page]
    enlarge.href = preview.src = `assets/preview/${page}.png`
  }))
  enlarge.addEventListener('click', event => {
    if (!dialog.showModal || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
    event.preventDefault()
    const full = dialog.querySelector('img')
    full.alt = preview.alt
    const page = tour.querySelector('[data-page][aria-pressed=true]').dataset.page
    dialog.querySelector('source').srcset = `assets/preview/mobile-${page}.png`
    full.src = preview.src
    dialog.showModal()
    dialog.scrollTo(0, 0)
  })
  dialog.addEventListener('click', event => {
    if (event.target === dialog) dialog.close()
  })
}

const languages = document.querySelectorAll('.languages button')
languages.forEach(button => button.addEventListener('click', () => {
  languages.forEach(option => {
    const selected = option === button
    option.setAttribute('aria-pressed', String(selected))
    document.getElementById(option.getAttribute('aria-controls')).hidden = !selected
  })
}))

document.querySelectorAll('pre').forEach(block => {
  const command = block.querySelector('code')
  const copy = document.createElement('button')
  copy.textContent = 'Copy'
  copy.setAttribute('aria-live', 'polite')
  let feedback
  copy.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(command.textContent)
      copy.textContent = 'Copied'
    } catch {
      const selection = window.getSelection()
      selection.selectAllChildren(command)
      copy.textContent = 'Selected'
    }
    clearTimeout(feedback)
    feedback = setTimeout(() => { copy.textContent = 'Copy' }, 2000)
  })
  block.append(copy)
})
