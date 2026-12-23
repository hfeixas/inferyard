(() => {
  const KEY = 'inferyard.theme'
  const valid = new Set(['auto', 'light', 'dark'])
  const dark = matchMedia('(prefers-color-scheme: dark)')
  let choice = 'auto'
  try { const saved = localStorage.getItem(KEY); if (valid.has(saved)) choice = saved } catch {}

  const effective = () => choice === 'auto' ? (dark.matches ? 'dark' : 'light') : choice
  const next = () => {
    if (choice === 'auto') return effective() === 'dark' ? 'light' : 'dark'
    return choice === 'light' ? 'dark' : 'auto'
  }
  const paint = () => {
    const root = document.documentElement
    if (choice === 'auto') root.removeAttribute('data-theme')
    else root.dataset.theme = choice
    const color = effective() === 'dark' ? '#090c10' : '#eceef0'
    document.querySelector('meta[name="theme-color"]')?.setAttribute('content', color)
  }
  const announce = () => document.dispatchEvent(new CustomEvent('inferyard-theme', { detail: { choice, effective: effective(), next: next() } }))
  const set = (value) => {
    choice = valid.has(value) ? value : 'auto'
    paint()
    try { localStorage.setItem(KEY, choice) } catch {}
    announce()
  }
  paint()
  dark.addEventListener('change', () => { paint(); announce() })
  addEventListener('storage', (e) => {
    if (e.key !== KEY) return
    choice = valid.has(e.newValue) ? e.newValue : 'auto'
    paint()
    announce()
  })
  window.inferyardTheme = { get choice() { return choice }, effective, next, set, cycle: () => { set(next()); return choice } }
})()
