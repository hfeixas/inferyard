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

const pages = { Models: '#/', Usage: '#/usage', Limits: '#/limits', Tools: '#/tools', Machines: '#/machines' }
const dialogs = [['#/machines', 'button[aria-label^="Remove"]', 'removing a machine'], ['#/machines', 'button:has-text("Add a machine")', 'adding a machine'], ['#/', '#who', 'signing out'],
  ['#/tools', 'button:has-text("Connect a tool")', 'connecting a tool'], ['#/limits', '[aria-label="Limits for Night script"]', 'a tool’s limits'], ['#/limits', '[aria-label="Limits for spark-01"]', 'a machine’s limits'],
  ['#/', '.name.auto', 'auto'], ['#/', '.names .add', 'adding a name'], ['#/', '.name:has-text("coding")', 'a name'], ['#/usage', '.blocks .link', 'one request']]

await Promise.all([...['light', 'dark'].map(async (scheme) => {
  const page = await open(1280, scheme)
  for (const [name, at] of Object.entries(pages)) {
    await page.goto(base + '/' + at); await page.waitForSelector('main h1'); await page.waitForTimeout(700)
    await check(page, `${name}, ${scheme}`)
  }
  for (const [at, button, name] of dialogs) {
    await page.goto(base + '/' + at); await page.locator(button).first().click(); await page.waitForSelector('dialog[open], #me:popover-open')
    await check(page, `the panel for ${name}, ${scheme}`)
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
})(), (async () => { // the gateway comes back with other pages
  const page = await open(1280, 'light'); let hellos = 0, loads = 0
  page.on('load', () => loads++)
  await page.route('**/api/events', (r) => r.fulfill({ contentType: 'text/event-stream', body: `retry: 300\nevent: hello\ndata: {"page":"${++hellos < 3 ? 'old' : 'new'}"}\n\n` }))
  await page.goto(base); await page.waitForFunction(() => document.querySelector('main h1')); await page.waitForTimeout(3000)
  say(loads === 2, 'an open page loads itself again after an update, once', `${loads} loads, ${hellos} hellos`)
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
  say(await page.evaluate(() => document.querySelectorAll('.map svg.apart path').length >= 6), 'the lines are drawn')
  // Focus stays on it while the figures beside it change.
  await card.focus()
  const before = await page.locator('.yard').innerText()
  await page.waitForFunction((was) => document.querySelector('.yard').innerText !== was, before, { timeout: 20000 })
  say(/by-keyboard/.test(await focused()), 'focus stays while the page changes', 'it went to ' + await focused())
  await press('Enter'); await page.waitForSelector('dialog[open]'); await press('Escape'); await page.waitForSelector('dialog', { state: 'hidden' })
  say(/by-keyboard/.test(await focused()), 'closing a dialog goes back to where it was opened', 'it went to ' + await focused())
  await press('Enter'); await page.waitForSelector('dialog[open]'); await to(/^Remove name/); await press('Enter'); await card.waitFor({ state: 'detached' })
  say(true, 'keyboard: removed it')
  const opens = async (name) => { await page.getByRole('button', { name, exact: true }).first().focus(); await press('Enter'); await page.waitForSelector('dialog[open]') }
  const saves = async () => { await to(/^Save/); await press('Enter'); await page.waitForSelector('dialog', { state: 'hidden' }) }
  const board = (name) => page.locator('.board tr', { hasText: name }).first().innerText()
  await page.goto(base + '/#/tools'); await page.waitForSelector('.key-row'); await opens('Connect a tool')
  await page.locator('#keyname').focus(); await page.keyboard.type('keyboard test'); await press('Enter')
  await page.waitForFunction(() => document.querySelector('.code pre')?.textContent.includes('iy_')); say(true, 'keyboard: made a key')
  // Its limits, and what they stop.
  const secret = (await page.locator('.code pre').first().innerText()).match(/iy_[\w-]+/)[0]
  const ask = (model) => fetch(base + '/v1/chat/completions', { method: 'POST', headers: { Authorization: 'Bearer ' + secret }, body: JSON.stringify({ model, messages: [{ role: 'user', content: 'Hello' }] }) })
  await press('Escape'); await opens('Limits for keyboard test')
  await page.locator('#tokens').focus(); await page.keyboard.type('lots'); await to(/^Save/); await press('Enter'); await page.waitForFunction(() => document.querySelector('#tokens-err')?.textContent)
  say(/Write a number, such as 500K or 2M/.test(await page.locator('#tokens-err').innerText()) && await focused() === 'tokens', 'a limit that is no number is explained, and you are taken to it', await focused())
  await page.locator('#tokens').fill('1.5M'); await page.locator('#cloud').fill('0')
  say(await page.locator('#cloud-slide').getAttribute('aria-valuetext') === 'never a cloud', 'the slider follows the number')
  await page.locator('#atOnce-slide').focus(); await press('Home'); await press('ArrowRight')
  say(await page.locator('#atOnce').inputValue() === '2', 'the slider works by keyboard, and the number follows', await page.locator('#atOnce').inputValue())
  await to(/^Only these/); await press('Enter'); await to(/^fast$/); await press('Enter')
  say(await page.evaluate(() => document.activeElement.getAttribute('aria-pressed')) === 'true', 'picking a model keeps your place', await focused()); await saves()
  const row = page.locator('.key-row', { hasText: 'keyboard test' })
  say(/1\.5M tokens a day, never a cloud, 2 at once, 60 a minute, only fast/.test(await row.innerText()), 'keyboard: gave it limits, beside the ones every tool has', await row.innerText())
  const no = await ask('coding'); say(no.status === 403 && /It may ask for fast/.test(await no.text()), 'a model it may not ask for is refused', String(no.status))
  await page.waitForFunction(() => [...document.querySelectorAll('.key-row')].some((r) => /Turned away 1 time today/.test(r.innerText)), null, { timeout: 8000 }); say(true, 'and the page says so')
  // Limits on everything else, from the board.
  await page.goto(base + '/#/limits'); await page.waitForSelector('.board')
  await opens('Limits for Every tool'); await page.locator('#perMinute').fill('1'); await saves()
  await page.waitForFunction(() => /keyboard test[^]*of 1\b/.test([...document.querySelectorAll('.board tr')].find((r) => /keyboard test/.test(r.innerText))?.innerText)); say(true, 'a limit for every tool shows on each one without its own')
  const first = await ask('fast'), second = await ask('fast'), told = await second.text()
  say(first.ok && second.status === 429 && /1 request a minute/.test(told), 'and holds from the next request', `${first.status}, ${second.status} ${told}`); await first.text()
  await opens('Limits for keyboard test'); await page.locator('#perMinute').fill('no limit'); await saves()
  const third = await ask('fast'); say(third.ok, 'a tool can be let off it', String(third.status)); await third.text()
  await opens('Limits for Every tool'); await page.locator('#perMinute').fill(''); await saves()
  await page.locator('.board tr', { hasText: 'studio' }).first().locator('.cell').first().focus(); await press('Enter'); await page.waitForSelector('dialog[open]')
  say(await focused() === 'tokens', 'a figure opens its own limit', await focused()); await page.keyboard.type('1'); await saves()
  await page.waitForFunction(() => /of 1\b/.test([...document.querySelectorAll('.board tr')].find((r) => /^studio/.test(r.innerText))?.innerText)); say(true, 'keyboard: gave a machine a limit')
  const spent = await ask('fast'), words = await spent.text(); say(spent.status === 429 && /studio/.test(words), 'a machine that has used its day is not asked', `${spent.status} ${words}`)
  await page.goto(base + '/#/'); await page.waitForFunction(() => /Used up today/.test(document.querySelector('.yard')?.innerText)); say(true, 'and Models says why')
  await page.goto(base + '/#/limits'); await page.waitForSelector('.board'); await opens('Limits for studio'); await to(/^Remove all limits/); await press('Enter'); await page.waitForSelector('dialog', { state: 'hidden' })
  await page.waitForFunction(() => !/of 1\b/.test([...document.querySelectorAll('.board tr')].find((r) => /^studio/.test(r.innerText))?.innerText)); const again = await ask('fast'); say(again.ok, 'keyboard: took it off again', String(again.status)); await again.text()
  // A machine that is removed is gone, and stays gone, with its agent still running.
  await page.goto(base + '/#/machines'); await page.waitForSelector('.card'); await opens('Remove tower')
  await to(/^Remove it/); await press('Enter'); await page.waitForSelector('dialog', { state: 'hidden' }); await page.waitForTimeout(6000)
  const left = await page.locator('.card h2').allInnerTexts(); say(left.join() === 'spark-01,studio', 'keyboard: removed a machine, and it stays away', left.join())
  await opens('Add a machine'); await to(/^Make a new join key/); await press('Enter')
  await page.waitForFunction(() => /iy_join_[\w-]+\.[\w-]{43}/.test(document.querySelector('dialog .steps').innerText)); say(true, 'keyboard: made a new join key'); await press('Escape')
  await page.locator('nav a').nth(1).focus(); await press('Enter'); await page.waitForFunction(() => document.querySelector('main h1')?.textContent === 'Usage')
  await page.waitForFunction(() => document.activeElement.tagName === 'H1').catch(() => {})
  say(await page.evaluate(() => document.activeElement.tagName === 'H1' && document.title.startsWith('Usage')), 'a new page is announced by its heading', await focused())
  say(!page.errors.length, 'no errors by keyboard', page.errors.join('\n    '))
})().catch((e) => say(false, 'keyboard', e.message.split('\n')[0]))])
await browser.close()
console.log(bad ? `${bad} failed` : 'all good')
process.exit(bad ? 1 : 0)
