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

// Defer even the poster and captions until the visitor opens the tour.
const player = document.querySelector('#tour')
if (player?.showModal) {
  const watch = document.querySelector('#watch')
  const template = player.querySelector('template')
  const video = template.content.querySelector('video')
  watch.setAttribute('aria-haspopup', 'dialog')
  watch.addEventListener('click', event => {
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
    event.preventDefault()
    if (template.isConnected) {
      template.replaceWith(video)
      video.src = watch.href
    }
    player.showModal()
  })
  video.addEventListener('error', () => { player.querySelector('[role=status]').hidden = false })
  player.addEventListener('close', () => video.pause())
}

const motion = matchMedia('(prefers-reduced-motion: no-preference)')
const ease = 'cubic-bezier(.23,1,.32,1)'
function enter(el, duration = 220, distance = 6) {
  if (!motion.matches) return
  el.getAnimations().forEach(animation => animation.cancel())
  el.animate([{ opacity: 0, transform: 'translateY(' + distance + 'px)' }, { opacity: 1, transform: 'none' }], { duration, easing: ease })
}

// Keep everything visible without JavaScript, and only play the introduction once.
function onView(el, play) {
  if (!motion.matches || !('IntersectionObserver' in window)) return
  const observer = new IntersectionObserver(([entry]) => {
    if (!entry.isIntersecting) return
    observer.disconnect()
    if (motion.matches) play()
  }, { threshold: .25 })
  observer.observe(el)
}

// This example runs entirely in the browser. No model or network access.
const demo = document.querySelector('.demo-panel')
if (demo) {
  const machines = [...demo.querySelectorAll('.machines button')]
  const disconnect = demo.querySelector('#disconnect')
  const status = demo.querySelector('[role=status]')
  const packet = demo.querySelector('.packet')
  const result = document.querySelector('#example-result')
  let primary = 0
  let offline = -1
  let reply

  function trace() {
    packet.getAnimations().forEach(animation => animation.cancel())
    if (!motion.matches) return
    const diagram = demo.querySelector('.diagram').getBoundingClientRect()
    const source = demo.querySelector('.source').getBoundingClientRect()
    const router = demo.querySelector('.router').getBoundingClientRect()
    const destination = machines[demo.dataset.active].getBoundingClientRect()
    const x = box => box.left - diagram.left + box.width / 2
    const y = box => box.top - diagram.top + box.height / 2
    const horizontal = source.right < router.left
    const mid = horizontal ? (router.right + destination.left) / 2 - diagram.left : (router.bottom + destination.top) / 2 - diagram.top
    const points = horizontal
      ? [[source.right - diagram.left, y(source)], [router.left - diagram.left, y(router)], [router.right - diagram.left, y(router)],
        [mid, y(router)], [mid, y(destination)], [destination.left - diagram.left, y(destination)]]
      : [[x(source), source.bottom - diagram.top], [x(router), router.top - diagram.top], [x(router), router.bottom - diagram.top],
        [x(router), mid], [x(destination), mid], [x(destination), destination.top - diagram.top]]
    packet.animate(points.map(([left, top]) => ({ transform: 'translate(' + left + 'px,' + top + 'px)', opacity: 1 })), { duration: 850 })
    machines[demo.dataset.active].querySelector('img').animate(
      [{ transform: 'scale(1)' }, { transform: 'scale(1.15)' }, { transform: 'scale(1)' }], { delay: 760, duration: 240 })
  }
  onView(demo, trace)

  function route(event) {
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
    const params = new URLSearchParams({ primary: machines[primary].dataset.host })
    if (offline >= 0) params.set('offline', name)
    document.querySelector('#open-route').href = 'demo.html#/?' + params
    clearTimeout(reply)
    result.replaceChildren()
    if (event.detail) { trace(); enter(status) }
  }

  machines.forEach((machine, i) => machine.addEventListener('click', event => {
    primary = i
    route(event)
  }))
  disconnect.addEventListener('click', event => {
    offline = offline === -1 ? primary : -1
    route(event)
  })
  demo.querySelector('#reset').addEventListener('click', event => {
    primary = 0
    offline = -1
    route(event)
  })

  document.querySelector('.run-row').hidden = false
  document.querySelector('#run-example').addEventListener('click', event => {
    const { model, host } = machines[demo.dataset.active].dataset
    clearTimeout(reply)
    const show = () => {
      const details = document.createElement('small')
      details.textContent = '200 OK · coding → ' + model + ' on ' + host
      result.replaceChildren(details, 'Hello! How can I help?')
      if (event.detail) enter(result)
    }
    if (!motion.matches || !event.detail) return show()
    result.textContent = 'Routing to ' + host + '…'
    reply = setTimeout(show, 460)
  })
}

const tour = document.querySelector('.tour')
if (tour) {
  const descriptions = {
    requests: 'Requests dashboard with the client, model, machine and response time for each request',
    usage: 'Usage dashboard showing tokens read, written and cached over time',
    limits: 'Limits dashboard comparing today’s usage and monthly spend with their caps'
  }
  const choices = tour.querySelectorAll('[data-page]')
  const preview = tour.querySelector('#preview')
  const enlarge = tour.querySelector('#enlarge')
  const open = tour.querySelector('#open-view')
  const dialog = tour.querySelector('dialog')
  onView(enlarge, () => enter(enlarge, 500, 18))
  const prefetched = new Set()
  const warmPreview = page => {
    if (!page || prefetched.has(page)) return
    prefetched.add(page)
    const img = new Image()
    img.src = `assets/preview/${page}.png`
  }
  choices.forEach(choice => {
    choice.addEventListener('pointerenter', () => warmPreview(choice.dataset.page), { passive: true })
    choice.addEventListener('focus', () => warmPreview(choice.dataset.page))
  })
  choices.forEach(choice => choice.addEventListener('click', event => {
    const page = choice.dataset.page
    if (choice.getAttribute('aria-pressed') === 'true') return
    choices.forEach(button => button.setAttribute('aria-pressed', String(button === choice)))
    preview.alt = descriptions[page]
    enlarge.href = preview.src = `assets/preview/${page}.png`
    open.href = 'demo.html#/' + page
    open.firstChild.textContent = 'Explore ' + page + ' '
    if (event.detail) {
      enter(choice.closest('div').querySelector('p'))
      preview.decode().then(() => enter(preview, 320, 10)).catch(() => {})
    }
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

document.querySelectorAll('#integrations .stack > div').forEach(row => onView(row, () => enter(row, 440, 14)))
document.querySelectorAll('.questions summary').forEach(summary => summary.addEventListener('click', event => {
  if (event.detail && !summary.parentElement.open) enter(summary.nextElementSibling)
}))

const languages = document.querySelectorAll('.languages button')
languages.forEach(button => button.addEventListener('click', event => {
  if (button.getAttribute('aria-pressed') === 'true') return
  languages.forEach(option => {
    const selected = option === button
    option.setAttribute('aria-pressed', String(selected))
    document.getElementById(option.getAttribute('aria-controls')).hidden = !selected
  })
  if (event.detail) enter(document.getElementById(button.getAttribute('aria-controls')).querySelector('code'))
}))

document.querySelectorAll('pre').forEach(block => {
  const command = block.querySelector('code')
  const copy = document.createElement('button')
  copy.type = 'button'
  copy.textContent = 'Copy'
  const heading = block.closest('section')?.querySelector('h1, h2, h3')?.textContent?.trim()
  if (heading) copy.setAttribute('aria-label', `Copy ${heading} command`)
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
