// Tests the pages in a real browser, against the demo: accessibility (axe) on every page in light and dark, the main
// tasks with the keyboard alone, focus that stays put while figures change, and every page at a phone's width.
//
//   go run ./dev/demo 127.0.0.1:4152 > demo.log &
//   npm install --no-save playwright axe-core && npx playwright install chromium
//   node dev/page/test.mjs http://127.0.0.1:4152 demo.log
//
// MODULES may name a folder that has playwright-core and axe-core already, and BROWSER a Chromium to use.
import { createRequire } from 'node:module'
import { readFileSync } from 'node:fs'

const from = (names) => {
  for (const dir of [...(process.env.MODULES || '').split(':').filter(Boolean), process.cwd()]) for (const n of names) {
    try { return createRequire(dir + '/')(n) } catch (e) { if (e.code !== 'MODULE_NOT_FOUND') throw e }
  }
  throw new Error('not installed: ' + names.join(' or '))
}
const { chromium } = from(['playwright', 'playwright-core'])
const axe = from(['axe-core']).source
const [base, log] = process.argv.slice(2)
const admin = readFileSync(log, 'utf8').match(/iy_admin_[\w-]+/)[0]
const browser = await chromium.launch(process.env.BROWSER ? { executablePath: process.env.BROWSER } : {})
for (let i = 0; ; i++) { // the demo makes its names a few seconds after it starts
  const f = await fetch(base + '/api/fleet', { headers: { Authorization: 'Bearer ' + admin } }).then((r) => r.json()).catch(() => null)
  if (f?.aliases?.length >= 5 && f.machines.length >= 3) break
  if (i > 60) throw new Error('the demo never got ready')
  await new Promise((r) => setTimeout(r, 500))
}
let bad = 0
const say = (ok, what, more = '') => { if (!ok) bad++; console.log(`${ok ? 'ok' : 'FAILED'}: ${what}${ok || !more ? '' : '\n    ' + more}`) }

async function open(width, scheme, signedIn = true) {
  const ctx = await browser.newContext({ viewport: { width, height: 900 }, colorScheme: scheme, reducedMotion: 'reduce' })
  if (signedIn) await ctx.request.post(base + '/api/session', { data: { key: admin }, headers: { Origin: base } })
  const page = await ctx.newPage()
  page.errors = []
  page.on('pageerror', (e) => page.errors.push(e.message))
  return page
}
async function check(page, where) {
  await page.evaluate(axe)
  const found = await page.evaluate(async () => (await axe.run(document, { runOnly: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'] })).violations
    .map((v) => `${v.id} (${v.impact}), ${v.nodes.length} times: ${v.help}\n      ${v.nodes.slice(0, 3).map((n) => n.target.join(' ') + '  ' + (n.any[0]?.message || n.all[0]?.message || n.none[0]?.message || '')).join('\n      ')}`))
  say(!found.length, 'accessible: ' + where, found.join('\n    '))
}

const pages = { Models: '#/', Usage: '#/usage', Connect: '#/connect', Machines: '#/machines' }
const dialogs = [['#/machines', 'button[aria-label^="Remove"]', 'removing a machine'], ['#/connect', 'button:has-text("New admin key")', 'a new admin key'], ['#/connect', '.key-row button', 'a key’s limits'], ['#/', '.name.auto', 'auto'], ['#/', '.names .add', 'Add a name'], ['#/usage', '.link', 'one request']]

await Promise.all([...['light', 'dark'].map(async (scheme) => {
  const page = await open(1280, scheme)
  for (const [name, at] of Object.entries(pages)) {
    await page.goto(base + '/' + at); await page.waitForSelector('main h1'); await page.waitForTimeout(500)
    await check(page, `${name}, ${scheme}`)
  }
  for (const [at, button, name] of dialogs) {
    await page.goto(base + '/' + at); await page.locator(button).first().click(); await page.waitForSelector('dialog[open]')
    await check(page, `the dialog for ${name}, ${scheme}`)
    await page.keyboard.press('Escape')
  }
  say(!page.errors.length, 'no errors on any page, ' + scheme, page.errors.join('\n    '))
  const out = await open(1280, scheme, false)
  await out.goto(base); await out.waitForSelector('.door')
  await check(out, 'signing in, ' + scheme)
}), (async () => { // a phone
  const page = await open(390, 'light')
  for (const [name, at] of Object.entries(pages)) {
    await page.goto(base + '/' + at); await page.waitForSelector('main h1'); await page.waitForTimeout(400)
    const over = await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)
    say(over <= 0, `${name} fits a phone`, `${over} pixels too wide`)
    const small = await page.evaluate(() => [...document.querySelectorAll('main button, nav a, main select, main input')].filter((e) => { const r = e.getBoundingClientRect(); return r.width && r.height < 24 }).map((e) => e.textContent || e.id))
    say(!small.length, `${name}: everything is large enough to touch`, small.slice(0, 5).join(', '))
  }
})(), (async () => { // many models on one server's disk
  const page = await open(1280, 'light'); await page.goto(base); await page.waitForSelector('.more')
  say(/6 more models on disk in Ollama/.test(await page.locator('.more summary').innerText()), 'models on disk are folded away', await page.locator('.more summary').innerText())
  await page.locator('.more summary').click(); await page.waitForTimeout(5000)
  say(await page.locator('.more .model').first().isVisible(), 'and stay open while the page changes')
  say(/Writes down speech/.test(await page.locator('.more').innerText()), 'each says what it is for')
})(), (async () => { // the keyboard alone
  const page = await open(1280, 'light', false), press = (k) => page.keyboard.press(k)
  const focused = () => page.evaluate(() => { const e = document.activeElement; return e === document.body ? 'nothing' : (e.getAttribute('aria-label') || e.textContent || e.id || e.tagName).trim().slice(0, 60) })
  const to = async (what) => { for (let i = 0; i < 60; i++) { const f = await focused(); if (what.test(f)) return f; await press('Tab') } throw new Error(`Tab never reached ${what}`) }
  await page.goto(base); await page.waitForSelector('.door input')
  await page.waitForFunction(() => document.activeElement.tagName === 'INPUT').catch(() => press('Tab'))
  await page.keyboard.type(admin); await press('Enter'); await page.waitForSelector('main h1')
  say(true, 'keyboard: signed in')
  await page.reload(); await page.waitForSelector('main h1'); await to(/^Skip to the page/); await press('Enter')
  say(await page.evaluate(() => document.activeElement.id === 'main'), 'keyboard: the menu can be skipped')
  await to(/^Add a name/); await press('Enter'); await page.waitForSelector('dialog[open]')
  await page.locator('#name').focus(); await page.keyboard.type('by-keyboard'); await press('Tab')
  await to(/pick|Add a model/i); await page.keyboard.type('Qwen4-35B-A3B-4bit'); await press('Enter')
  await to(/^Save/); await press('Enter'); await page.waitForSelector('dialog', { state: 'hidden' })
  const card = page.locator('.name', { hasText: 'by-keyboard' }); await card.waitFor()
  say(true, 'keyboard: made a name')
  // Focus stays on it while the figures beside it change.
  await card.focus()
  const before = await page.locator('.yard').innerText()
  await page.waitForFunction((was) => document.querySelector('.yard').innerText !== was, before, { timeout: 20000 })
  say(/by-keyboard/.test(await focused()), 'focus stays while the page changes', 'it went to ' + await focused())
  await press('Enter'); await page.waitForSelector('dialog[open]'); await press('Escape'); await page.waitForSelector('dialog', { state: 'hidden' })
  say(/by-keyboard/.test(await focused()), 'closing a dialog goes back to where it was opened', 'it went to ' + await focused())
  await press('Enter'); await page.waitForSelector('dialog[open]'); await to(/^Remove name/); await press('Enter'); await card.waitFor({ state: 'detached' })
  say(true, 'keyboard: removed it')
  await page.goto(base + '/#/connect'); await page.waitForSelector('#keyname'); await page.locator('#keyname').focus(); await page.keyboard.type('keyboard test'); await press('Enter')
  await page.waitForFunction(() => document.querySelector('.code pre')?.textContent.includes('iy_')); say(true, 'keyboard: made a key')
  // Its limits, and what they stop.
  const secret = (await page.locator('.code pre').first().innerText()).match(/iy_[\w-]+/)[0]
  const ask = (model) => fetch(base + '/v1/chat/completions', { method: 'POST', headers: { Authorization: 'Bearer ' + secret }, body: JSON.stringify({ model, messages: [{ role: 'user', content: 'Hello' }] }) })
  await page.getByRole('button', { name: 'Limits for keyboard test' }).focus(); await press('Enter'); await page.waitForSelector('dialog[open]')
  await page.keyboard.type('lots'); await to(/^Save/); await press('Enter'); await page.waitForFunction(() => document.querySelector('dialog .err').textContent)
  say(/Tokens a day: write a number/.test(await page.locator('dialog .err').innerText()), 'a limit that is no number is explained')
  await page.locator('#tokens').fill('1.5M'); await page.locator('#cloud').fill('0'); await page.locator('#pick').focus(); await page.keyboard.type('fast'); await press('Enter')
  await to(/^Save/); await press('Enter'); await page.waitForSelector('dialog', { state: 'hidden' })
  const row = page.locator('.key-row', { hasText: 'keyboard test' })
  say(/Never a cloud, only fast/.test(await row.innerText()), 'keyboard: gave it limits', await row.innerText())
  const no = await ask('coding'); say(no.status === 403 && /It may ask for fast/.test(await no.text()), 'a model it may not ask for is refused', String(no.status))
  await page.waitForFunction(() => [...document.querySelectorAll('.key-row')].some((r) => /Turned away 1 time today/.test(r.innerText)), null, { timeout: 8000 }); say(true, 'and the page says so')
  // A machine that is removed is gone, and stays gone, with its agent still running.
  await page.goto(base + '/#/machines'); await page.waitForSelector('.row'); await page.getByRole('button', { name: 'Remove tower' }).focus(); await press('Enter'); await page.waitForSelector('dialog[open]')
  await to(/^Remove it/); await press('Enter'); await page.waitForSelector('dialog', { state: 'hidden' }); await page.waitForTimeout(6000)
  const left = await page.locator('.row b').allInnerTexts(); say(left.join() === 'spark-01,studio', 'keyboard: removed a machine, and it stays away', left.join())
  await page.getByRole('button', { name: 'Make a new join key' }).focus(); await press('Enter')
  await page.waitForFunction(() => /iy_join_[\w-]+\.[\w-]{43}/.test(document.querySelector('.steps').innerText)); say(true, 'keyboard: made a new join key')
  await page.locator('nav a').nth(1).focus(); await press('Enter'); await page.waitForFunction(() => document.querySelector('main h1')?.textContent === 'Usage')
  await page.waitForFunction(() => document.activeElement.tagName === 'H1').catch(() => {})
  say(await page.evaluate(() => document.activeElement.tagName === 'H1' && document.title.startsWith('Usage')), 'a new page is announced by its heading', await focused())
  say(!page.errors.length, 'no errors by keyboard', page.errors.join('\n    '))
})().catch((e) => say(false, 'keyboard', e.message.split('\n')[0]))])
await browser.close()
console.log(bad ? `${bad} failed` : 'all good')
process.exit(bad ? 1 : 0)
