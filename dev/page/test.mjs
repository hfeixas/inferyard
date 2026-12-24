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
import { createServer } from 'node:http'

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
const overflow = (page) => page.evaluate(() => {
  const view = document.getElementById('workspace')
  return Math.max(document.documentElement.scrollWidth - innerWidth, view.scrollWidth - view.clientWidth)
})

async function check(page, where) {
  await page.evaluate(axe)
  const found = await page.evaluate(async () => (await axe.run(document, { runOnly: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'] })).violations
    .map((v) => `${v.id} (${v.impact}), ${v.nodes.length} times: ${v.help}\n      ${v.nodes.slice(0, 3).map((n) => n.target.join(' ') + '  ' + (n.any[0]?.message || n.all[0]?.message || n.none[0]?.message || '')).join('\n      ')}`))
  say(!found.length, 'accessible: ' + where, found.join('\n    '))
}

const pages = { Live: '#/live', Models: '#/', Try: '#/try', Requests: '#/requests', 'Failed requests': '#/requests?failed=1&hours=720', Conversations: '#/requests?by=talk', Usage: '#/usage', Limits: '#/limits', Clients: '#/tools', Machines: '#/machines' }
const dialogs = [['#/machines', 'button[aria-label^="Remove"]', 'removing a machine'], ['#/machines', 'button:has-text("Add a machine")', 'adding a machine'], ['#/', '#who', 'signing out'], ['#/', '#bell', 'alerts'],
  ['#/tools', 'button:has-text("Connect a client")', 'connecting a client'], ['#/limits', '[aria-label="Limits for Night script"]', 'a client’s limits'], ['#/limits', '[aria-label="Limits for spark-01"]', 'a machine’s limits'], ['#/limits', 'button:has-text("Set prices")', 'prices'],
  ['#/live', 'button:has-text("Edit routing")', 'simulating a route'],
  ['#/', '.name.auto', 'auto'], ['#/', 'button:has-text("Add a name")', 'adding a name'], ['#/', '[aria-label="Edit coding"]', 'a name'], ['#/', '[data-key="name coding"] .swap', 'switching a model'],
  ['#/', '#jump', 'finding anything'], ['#/', '.model .right button', 'using a model for a name'], ['#/', 'button:has-text("Choose a model…")', 'choosing a cloud model'], ['#/', '.model h4 .link', 'one model'], ['#/try', 'button:has-text("Add a model")', 'picking a model to try'], ['#/requests?by=talk', 'tbody .link', 'a conversation'], ['#/requests', '.blocks .link', 'one request']]

let mouseDone; const mouse = new Promise((r) => { mouseDone = r })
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
    const over = await overflow(page)
    say(over <= 0, `${name} fits a phone`, `${over} pixels too wide`)
    const small = await page.evaluate(() => [...document.querySelectorAll('main button, nav a, main select, main input')].filter((e) => { const r = e.getBoundingClientRect(); return r.width && r.height < 24 }).map((e) => e.textContent || e.id))
    say(!small.length, `${name}: everything is large enough to touch`, small.slice(0, 5).join(', '))
  }
  await page.goto(base + '/#/usage'); await page.waitForSelector('.figures'); await page.waitForTimeout(400)
  const phoneUsage = await page.evaluate(() => ({ bars: document.querySelectorAll('.plot .stretch').length, tables: [...document.querySelectorAll('.usage-table')].filter((t) => t.offsetParent).map((t) => { const s = t.closest('.scroll'); return s ? s.scrollWidth - s.clientWidth : 0 }) }))
  say(phoneUsage.bars > 0 && phoneUsage.bars <= 13 && phoneUsage.tables.every((n) => n <= 1), 'the usage chart and tables stay readable on a phone', JSON.stringify(phoneUsage))
  await page.locator('.plot .stretch').nth(5).dispatchEvent('pointerdown', { pointerType: 'touch', isPrimary: true })
  say(await page.locator('.plot .tip').isVisible() && await page.locator('.plot .stretch.on').count() === 1, 'tapping a bar shows its figures on a touch screen')
  await page.addStyleTag({ content: 'body{font-family:Verdana,"DejaVu Sans",sans-serif!important}' }) // every system has its own font, and these are wide
  await page.evaluate(() => { document.querySelector('#address code').textContent = 'a-machine-with-a-long-name.mesh.tools.example.com:4141' })
  for (const width of [390, 710, 850, 870, 970, 1090, 1280]) { // the bar at the top, on either side of where it changes
    await page.setViewportSize({ width, height: 800 }); await page.waitForTimeout(150)
    const tight = await page.evaluate(() => {
      const side = getComputedStyle(document.getElementById('top')).position === 'fixed'
      const line = (q) => [...document.querySelectorAll(q)].filter((e) => e.offsetWidth), wraps = !side && document.querySelector('nav').offsetTop > 20, all = line(side || wraps ? '.brand, .side>button' : '.brand, nav a, .side>button')
      if (side) return all.filter((e) => e.scrollWidth > e.clientWidth + 1).map((e) => e.id || e.textContent)
      return [...all.filter((e) => e.scrollWidth > e.clientWidth + 1), ...all.filter((e, i) => i && e.getBoundingClientRect().left < all[i - 1].getBoundingClientRect().right - 1)].map((e) => e.id || e.textContent)
    })
    say(!tight.length, `the bar at the top has room at ${width} pixels`, tight.join(', '))
  }
})(), (async () => { // many models on one server's disk
  const page = await open(1280, 'light'); await page.goto(base + '/#/'); await page.waitForSelector('.fold')
  say(/6 more on disk in Ollama/.test(await page.locator('.fold').innerText()) && !await page.locator('.model', { hasText: 'phi5:14b' }).count(), 'models on disk are folded away', await page.locator('.fold').innerText())
  await page.locator('.fold button').click(); await page.waitForTimeout(5000)
  say(await page.locator('.model', { hasText: 'phi5:14b' }).isVisible(), 'and stay open while the page changes')
  say(/Writes down speech/.test(await page.locator('.model', { hasText: 'whisper' }).innerText()), 'each says what it is for')
})(), (async () => { // changing models, with the mouse
  const page = await open(1440, 'light'); await page.goto(base + '/#/'); await page.waitForSelector('svg.lines g')
  const row = (n) => page.locator(`[data-key="name ${n}"]`), says = async (n, what) => page.waitForFunction(([n, w]) => new RegExp(w).test(document.querySelector(`[data-key="name ${n}"]`)?.innerText), [n, what], { timeout: 5000 }).then(() => true, () => false)
  // Where a name's lines end: the models it leads to, the one that answers now first. It is drawn last, and others are as thick while they are used.
  const lines = (n) => page.evaluate((n) => [...document.querySelectorAll('svg.lines g')].filter((g) => g.dataset.from === n).reverse().sort((a, b) => b.querySelector('path').getAttribute('stroke-width') - a.querySelector('path').getAttribute('stroke-width')).map((g) => g.dataset.to.replace(/^\S+ /, '')), n)
  const leads = (n, to) => page.waitForFunction(([n, to]) => [...document.querySelectorAll('svg.lines g')].some((g) => g.dataset.from === n && g.dataset.to.endsWith(' ' + to) && g.querySelector('path').getAttribute('stroke-width') === '4'), [n, to], { timeout: 5000 }).then(() => true, () => false)
  const undo = () => page.locator('#toast button').click(), gap = () => page.evaluate(() => { const y = (q) => document.querySelector(q).getBoundingClientRect(); return y('.news,.map').top - y('.head').bottom })
  say((await lines('review')).join() === 'Mistral-5-Nano-Q4_K_M,Qwen4-35B-A3B-4bit', 'a line runs from a name to the model that answers, and another to its fallback', (await lines('review')).join())
  say((await lines('claude-*')).join() === 'DeepSeek-V4.1-Flash,Qwen4-35B-A3B-4bit', 'and to the model on trial', (await lines('claude-*')).join())
  say(!(await lines('vision')).length && await page.locator('svg.lines .nowhere').count() === 1, 'the line of a name with nothing behind it ends in the open')
  await page.waitForSelector('svg.lines .moving', { state: 'attached', timeout: 15000 }); say(true, 'dots move along a line while requests run there')
  await row('fast').locator('h3').hover(); say(await page.evaluate(() => [...document.querySelectorAll('svg.lines.looking g.lit')].every((g) => g.dataset.from === 'fast') && document.querySelectorAll('svg.lines g.lit').length > 0), 'a name under the mouse lights its own lines')
  await row('claude-*').locator('.swap').click(); await page.locator('.option', { hasText: 'Mistral-5-Nano' }).click()
  say(await says('claude-*', 'Mistral-5-Nano-Q4_K_M\\s+No fallback') && await leads('claude-*', 'Mistral-5-Nano-Q4_K_M'), 'two clicks put another model behind a name, its line goes there, and its fallbacks stay as they were', await row('claude-*').innerText())
  await row('claude-*').locator('.swap').click(); say(/^Used before\s+DeepSeek-V4.1-Flash/.test(await page.locator('.options').innerText()), 'the model it used before is first in the list', (await page.locator('.options').innerText()).slice(0, 80)); await page.keyboard.press('Escape')
  await undo(); say(await says('claude-*', 'DeepSeek-V4.1-Flash\\s+1 in 4 to Qwen4[^]*(No fallback|Full)'), 'and one click takes it back', await row('claude-*').innerText())
  await row('review').locator('.swap').click(); await page.locator('.option', { hasText: 'Qwen4-35B' }).click(); say(await says('review', 'Qwen4-35B-A3B-4bit\\s+Then Mistral-5-Nano'), 'a fallback that is put first changes places with the first', await row('review').innerText()); await undo(); await says('review', 'Then Qwen4')
  // An answer that was long on its way must not put the page back to what was before.
  let late, after = []
  await page.route('**/api/fleet', async (r) => { if (!late) { late = () => 0; const old = await r.fetch(); late = () => r.fulfill({ response: old }) } else if (late.sent) after.push(r); else await r.continue() })
  while (!late?.toString().includes('fulfill')) await page.waitForTimeout(50)
  await row('claude-*').locator('.swap').click(); await page.locator('.option', { hasText: 'Mistral-5-Nano' }).click(); await says('claude-*', 'Mistral')
  const free = late; late.sent = true; await free(); await page.waitForTimeout(300)
  say(/Mistral/.test(await row('claude-*').innerText()), 'an old answer that comes late changes nothing', await row('claude-*').innerText())
  await page.unroute('**/api/fleet'); for (const r of after) await r.continue().catch(() => 0)
  await undo(); await says('claude-*', 'DeepSeek')
  // The same by pulling the end of the line.
  const from = await row('claude-*').locator('.plug').boundingBox(), to = await page.locator('.model', { hasText: 'Qwen4-35B-A3B-4bit' }).boundingBox()
  await page.mouse.move(from.x + 14, from.y + 14); await page.mouse.down(); await page.mouse.move(from.x + 80, from.y); await page.mouse.move(to.x + 200, to.y + 20, { steps: 5 })
  say(await page.locator('.model.hit', { hasText: 'Qwen4-35B' }).count() === 1, 'a line that is pulled shows where it would go'); await page.mouse.up()
  say(await says('claude-*', 'Qwen4-35B-A3B-4bit') && !await page.locator('svg.pull').count(), 'and lands there', await row('claude-*').innerText() + ' | ' + await page.locator('#toast').innerText()); await undo(); await says('claude-*', 'DeepSeek')
  await row('claude-*').locator('.plug').focus(); await page.keyboard.press('Enter'); await page.waitForSelector('dialog.menu'); say(/Switch claude-\* to/.test(await page.locator('dialog').innerText()), 'the drag handle works from the keyboard too'); await page.keyboard.press('Escape')
  await page.keyboard.press('ControlOrMeta+k'); await page.keyboard.type('claude mistr'); await page.keyboard.press('Enter'); say(await says('claude-*', 'Mistral'), 'it can be typed: a name and a model'); await undo(); await says('claude-*', 'DeepSeek')
  await row('claude-*').locator('.swap').click(); await page.keyboard.type('deepsek'); say((await page.locator('.option b').first().innerText()) === 'DeepSeek-V4.1-Flash', 'a slip of the keys still finds it')
  await page.keyboard.press('ControlOrMeta+a'); await page.keyboard.type('nonsense'); await page.keyboard.press('Enter')
  say(await page.locator('dialog.menu').isVisible() && /anyway/.test(await page.locator('.option').innerText()), 'Enter never saves a model that doesn’t exist'); await page.keyboard.press('Escape')
  say(/Down/.test(await row('vision').innerText()) && /Muse-Glimmer-1.5-30B isn't running/.test(await row('vision').innerText()) && /vision is down/.test(await page.locator('.titled').innerText()), 'a name with nothing behind it says so, and why', await page.locator('.titled').innerText() + ' | ' + await row('vision').innerText())
  const fresh = page.locator('.notice', { hasText: 'Gemma-5-27B' }); await fresh.waitFor(); say(await page.locator('.notice', { hasText: 'started on' }).count() === 1 && await gap() < 30, 'a model that has just started is offered, and only that one', `${await gap()} pixels under the heading`)
  // A notice that comes pushes the page down, but not under a line that is being pulled, or a mouse on its way.
  const names = (await (await page.request.get(base + '/api/fleet')).json()).aliases, put = async (n, targets) => { const r = await page.request.put(base + '/api/aliases', { data: { name: n, targets }, headers: { Origin: base } }); if (!r.ok()) say(false, `giving ${n} another model`, await r.text()) }, edge = () => page.evaluate(() => document.querySelector('.map').getBoundingClientRect().top)
  // The end of a line stays the same one whatever comes and goes above it, so a pull that has begun goes on.
  const marks = () => row('claude-*').evaluate((n) => [...n.querySelectorAll('.plug, footer')].filter((e) => { const was = e.seen; e.seen = true; return was }).length); await marks()
  await put('claude-*', ['Mistral-5-Nano-Q4_K_M']); await says('claude-*', 'Mistral'); const stayed = await marks(); await put('claude-*', ['DeepSeek-V4.1-Flash']); await says('claude-*', 'DeepSeek[^]*1 in 4'); say(stayed === 2 && await marks() === 2, 'the end of a line stays in place when a trial above it comes or goes', String(stayed))
  await put('vision', ['Gemma-5-27B-it-Q6_K']); await fresh.waitFor({ state: 'detached' }); await page.waitForTimeout(1200)
  const plug = await row('claude-*').locator('.plug').boundingBox(), qwen = await page.locator('.model', { hasText: 'Qwen4-35B-A3B-4bit' }).boundingBox(), high = await edge()
  await page.mouse.move(plug.x + 14, plug.y + 14); await page.mouse.down(); await page.mouse.move(qwen.x + 200, qwen.y + 20, { steps: 5 })
  await put('vision', ['Muse-Glimmer-1.5-30B']); await page.waitForTimeout(1500); await page.mouse.move(qwen.x + 201, qwen.y + 20)
  say(await edge() === high, 'the page stays where it is while a line is pulled', `${high} became ${await edge()}`); await page.mouse.up()
  say(await says('claude-*', 'Qwen4-35B-A3B-4bit'), 'so it lands where it was let go', await row('claude-*').innerText()); await undo(); await says('claude-*', 'DeepSeek'); await fresh.waitFor()
  await put('vision', ['Gemma-5-27B-it-Q6_K']); await fresh.waitFor({ state: 'detached' }); await page.mouse.move(400, 500); await put('vision', ['Muse-Glimmer-1.5-30B'])
  const steady = await edge(); for (let i = 0; i < 20; i++) { await page.mouse.move(400 + i, 500); await page.waitForTimeout(80) }
  say(await edge() === steady, 'nor does it move under a mouse on its way', `${steady} became ${await edge()}`); await fresh.waitFor({ timeout: 4000 }); say(true, 'the notice comes once the mouse is still')
  await fresh.getByRole('button', { name: 'Use it for…' }).click(); say(await page.locator('.several button.main').isDisabled(), 'nothing is ticked for you'); await page.locator('.tick', { hasText: 'vision' }).click(); await page.locator('.tick', { hasText: 'fast' }).click(); await page.getByRole('button', { name: 'Switch 2 names' }).click()
  say(await says('vision', 'Gemma-5-27B-it-Q6_K') && await says('fast', 'Gemma-5-27B-it-Q6_K') && await fresh.waitFor({ state: 'detached' }).then(() => true), 'it can be put behind several names in one step')
  await undo(); say(await says('vision', 'Muse-Glimmer') && await says('fast', 'Qwen4'), 'and one click takes them all back')
  await page.locator('.model', { hasText: 'Gemma-5-27B' }).getByRole('button', { name: /Use for/ }).click(); await page.locator('.tick', { hasText: 'vision' }).click(); await page.getByRole('button', { name: 'Switch', exact: true }).click(); await says('vision', 'Gemma')
  await page.getByRole('button', { name: 'Edit vision' }).click(); await page.getByRole('button', { name: 'Remove name' }).click(); await row('vision').waitFor({ state: 'detached' }); await undo()
  say(await says('vision', 'Gemma-5-27B-it-Q6_K'), 'a name that was removed can be brought back')
  // A cloud: only what is set up there, and it can be chosen from its card, for a name, and for a client.
  const sky = page.locator('.model', { hasText: 'Azure AI Foundry' }); await sky.getByText('Check again').waitFor({ timeout: 20000 })
  say(/15 for chat/.test(await sky.innerText()) && /198 more are listed, but aren’t set up/.test(await sky.innerText()), 'a cloud says how many of its models can answer', await sky.innerText())
  await sky.getByRole('button', { name: 'Choose a model…' }).click(); const picks = await page.locator('.options').innerText()
  say(/^Chat\s+gpt-6\.3-astra\s+from \w+ \d{4}\s+gpt-6\.1-sol\s/.test(picks) && /gpt-image-2\s+Makes images/.test(picks) && !/2026-01-15/.test(picks), 'its models are listed without typing, the latest first, and none that can’t answer', picks.slice(0, 200))
  say(/DeepSeek-V4-Pro\s+from \w+ \d{4}, stops on ./.test(picks) && (picks.match(/stops on/g) || []).length < picks.match(/from/g).length, 'with the day on which one stops', picks)
  await page.keyboard.type('grok 4.7'); await page.keyboard.press('Enter'); await page.locator('.tick', { hasText: 'fast' }).click(); await page.getByRole('button', { name: 'Switch', exact: true }).click()
  say(await says('fast', 'grok-4.7') && await says('fast', 'Ready') && await leads('fast', 'studio:8899'), 'one can be put behind a name from there, and its line goes to the cloud', await row('fast').innerText()); await undo(); await says('fast', 'Qwen4')
  await sky.getByRole('button', { name: 'Choose a model…' }).click(); await page.keyboard.type('deepseek v4 pro'); await page.keyboard.press('Enter'); await page.locator('.tick', { hasText: 'fast' }).click(); await page.getByRole('button', { name: 'Switch', exact: true }).click(); await says('fast', 'DeepSeek-V4-Pro')
  await row('fast').locator('.ends').waitFor(); say(/^DeepSeek-V4-Pro stops on .*\d{4}$/.test(await row('fast').locator('.ends .busy').innerText()), 'a name says when its model will stop', await row('fast').innerText()); await check(page, 'a name whose model will stop'); await undo(); await says('fast', 'Qwen4'); await row('fast').locator('.ends').waitFor({ state: 'detached' })
  await row('fast').locator('.swap').click(); say(/Cloud, may cost money\s+gpt-6\.3-astra/.test(await page.locator('.options').innerText()), 'and they are in the list for every name'); await page.keyboard.press('Escape')
  await page.goto(base + '/#/tools'); await page.getByRole('button', { name: 'Connect a client' }).click(); await page.locator('#model').selectOption('Kimi-K3.1-Pro'); say(/Kimi-K3\.1-Pro/.test(await page.locator('dialog').innerText()) && await page.locator('#model').inputValue() === 'Kimi-K3.1-Pro', 'a client can be set up to ask for one')
  await page.keyboard.press('Escape'); await page.goto(base + '/#/'); await page.waitForSelector('svg.lines g')
  // Rows that come, go and change places take nobody's focus away.
  const kept = await page.evaluate(async () => {
    const { h, settle } = await import('/ui.js'), draw = (...keys) => h('div', h('p', 'Models'), keys.map((k) => h('section', { 'data-key': k }, h('button', { id: 'b-' + k }, k)))), out = []
    for (const [was, now] of [['a', 'new a'], ['new a', 'a'], ['a b c', 'c a b'], ['a b c', 'b c'], ['x a y', 'y z a']]) {
      const el = draw(...was.split(' ')), on = was.split(' ').findLast((k) => now.split(' ').includes(k)); document.body.append(el); el.querySelector('#b-' + on).focus()
      settle(el, draw(...now.split(' '))); if (document.activeElement.id !== 'b-' + on || [...el.querySelectorAll('button')].map((b) => b.textContent).join(' ') !== now) out.push(`${was} to ${now}`); el.remove()
    }
    return out.join(', ')
  }); say(!kept, 'rows that come and go leave the focus where it is', kept)
  const rounded = await page.evaluate(async () => { const { count } = await import('/ui.js'); return [count(999999999), count(999999)] })
  say(rounded.join() === '1B,1M', 'large counts round up to the next unit', rounded.join())
  // What is wrong is said beside it, and the buttons stay where they are.
  await page.getByRole('button', { name: 'Add a name' }).click(); await page.locator('#name').pressSequentially('my co'); say(await page.locator('#name').inputValue() === 'my-co', 'a space in a name becomes a hyphen'); await page.locator('#name').fill('coding')
  const save = page.getByRole('button', { name: 'Save' }), at = await save.boundingBox(); await save.click(); const now = await save.boundingBox()
  say(/already/.test(await page.locator('#name-err').innerText()) && await page.evaluate(() => document.activeElement.id === 'name') && at.y === now.y && at.x === now.x, 'a name that is taken is said beside the field, and nothing moves', JSON.stringify([at, now])); await page.keyboard.press('Escape')
  // A key is shown once, so it can't be lost by a stray click.
  await page.goto(base + '/#/tools')
  const connect = page.getByRole('button', { name: 'Connect a client' })
  await connect.click()
  // Reopen in the same frame. The previous close must not drop the new panel's updates or unsaved-key warning.
  await connect.evaluate((button) => new Promise((resolve) => {
    const panel = document.querySelector('dialog')
    panel.addEventListener('close', () => resolve(), { once: true })
    panel.querySelector('header button').click()
    button.click()
  }))
  await page.locator('#keyname').fill('mouse test'); await page.locator('#keymost').fill('2M'); await page.getByRole('button', { name: 'Make the key', exact: true }).click(); await page.waitForFunction(() => document.querySelector('.code pre')?.textContent.includes('iy_'))
  say(/2M tokens a day/.test(await page.locator('dialog').innerText()), 'a new key can have a limit from the start'); await page.keyboard.press('Escape')
  say(await page.locator('dialog').isVisible() && /won’t be shown again/.test(await page.locator('dialog footer').innerText()), 'a key nobody copied isn’t lost by closing the panel'); await page.getByRole('button', { name: 'Close anyway' }).click(); await page.waitForSelector('dialog', { state: 'hidden' })
  // Requests: sorted by a heading, and still while being read.
  await page.goto(base + '/#/requests?hours=720'); await page.waitForSelector('.blocks'); await Promise.all([page.waitForResponse((r) => /sort=slow/.test(r.url())), page.getByRole('button', { name: 'Took' }).click()]); await page.waitForTimeout(300)
  const took = await page.locator('.blocks tbody td:last-child').allInnerTexts(), ms = took.map((t) => { const m = t.match(/(?:(\d+) min )?([\d.]+) (ms|s)/); return (+(m[1] || 0) * 60 + +m[2]) * (m[3] === 'ms' ? 1 : 1000) }); say(ms.length > 5 && ms.every((n, i) => !i || n <= ms[i - 1] * 1.06), 'the longest come first', took.slice(0, 8).join(', '))
  await Promise.all([page.waitForResponse((r) => /requests\?(?!.*sort=)/.test(r.url())), page.getByRole('button', { name: 'When' }).click()]); await page.waitForTimeout(300); const rows = () => page.evaluate(() => [...document.querySelectorAll('.blocks tbody tr')].slice(0, 8).map((r) => r.innerText).join('\n')), top = await rows() // one that ends last may have begun earlier, so not only the first
  await page.waitForFunction(() => { const b = document.querySelector('.fresh'); return b && getComputedStyle(b).visibility === 'visible' }, null, { timeout: 20000 }); say(await rows() === top, 'new requests wait behind a button while you read'); await page.locator('.fresh').click()
  // One task as one row, open while it goes on.
  await page.goto(base + '/#/requests'); await page.getByRole('button', { name: 'Conversations' }).click(); await page.waitForFunction(() => /^\d+ conversations/.test(document.querySelector('.filters [role=status]')?.innerText))
  const rowOf = () => page.locator('.blocks tbody tr', { hasText: 'Claude Code' }).first(), shownOf = async () => +(await page.locator('.pane header p').innerText()).match(/^([\d,]+) request/)[1].replace(',', '')
  const inRow = +(await rowOf().locator('[data-of=Requests]').innerText()).replace(',', ''); await rowOf().click(); await page.waitForSelector('.turns li')
  const first = await shownOf(), turns = await page.locator('.turns li').count(); say(first >= inRow && turns === Math.min(200, first), 'a conversation opens to its requests', `${inRow} in the row, ${first} said, ${turns} shown`)
  await page.waitForFunction((n) => +document.querySelector('.pane header p').innerText.match(/^\d+/)[0] > n, first, { timeout: 20000 }); say(true, 'and grows while it goes on')
  await page.locator('.turns button').first().click(); await page.waitForSelector('.way'); await page.getByRole('button', { name: 'Back to the conversation' }).click(); await page.waitForSelector('.turns li'); say(true, 'a request in it opens, and leads back'); await page.keyboard.press('Escape')
  // Where a conversation lost its cache.
  await page.goto(base + '/#/requests?by=talk&hours=720'); await page.getByRole('button', { name: 'Read again' }).click(); await page.waitForFunction(() => /read again what had been in a cache/.test(document.querySelector('.filters [role=status]')?.innerText))
  const lost = await page.locator('main tbody tr').allInnerTexts(); say(lost.length > 0 && lost.every((r) => /K read again/.test(r)), 'conversations that lost their cache can be found', lost.slice(0, 2).join(' | '))
  await page.locator('main tbody tr').first().click(); await page.waitForSelector('.turns .busy'); const turnSays = await page.locator('.turns .busy').first().innerText()
  say(/K read again: (its instructions changed|message 4 changed|another model or machine|no longer in the cache)/.test(turnSays) && /Read again\s+[\d.]+K tokens, in \d+ request/.test(await page.locator('.facts2').innerText()), 'and show where it happened', turnSays); await check(page, 'a conversation that lost its cache')
  await page.locator('.turns button', { has: page.locator('.busy') }).first().click(); await page.waitForSelector('.way'); say(/Read about [\d.]+K tokens again\. ./.test(await page.locator('dialog p.busy').innerText()), 'and why', await page.locator('dialog').innerText()); await page.keyboard.press('Escape')
  let came = false; for (let i = 0; i < 40 && !(came = await rows() !== top); i++) await page.waitForTimeout(150); say(came, 'and come when asked for')
  await page.goto(base + '/#/usage'); await page.waitForSelector('.figures'); await page.getByRole('button', { name: 'Month' }).click(); await page.waitForFunction(() => /\d+ failed/.test(document.querySelector('.figures')?.innerText)); await page.waitForTimeout(500); await page.locator('.figures a').click()
  await page.waitForSelector('.blocks .failing'); const n = await page.locator('.blocks tbody tr').count(), red = await page.locator('.blocks .failing').count()
  say(n > 5 && n === red, 'every failure of the month can be found, with its reason', `${n} rows, ${red} reasons`)
  // Requests can be searched, with a way back from an empty result.
  await page.goto(base + '/#/requests?hours=720'); await page.waitForSelector('.blocks')
  const sample = (await (await page.request.get(base + '/api/requests?hours=720&limit=1')).json()).requests?.[0]
  const term = (sample?.client || sample?.asked || '').trim()
  if (term) {
    await Promise.all([page.waitForResponse((r) => /\/api\/requests\?.*search=/.test(r.url())), page.locator('#search').fill(term)])
    await page.waitForFunction((t) => { const rows = [...document.querySelectorAll('.blocks tbody tr')]; return rows.length > 0 && rows.every((r) => r.innerText.includes(t)) }, term)
    say(true, 'requests can be searched by what was asked or by which client asked')
  }
  await page.locator('#search').fill('zzzz-no-such-request'); await page.waitForSelector('.nothing')
  say(/No request/.test(await page.locator('.nothing').innerText()) && await page.getByRole('button', { name: 'Clear filters' }).isVisible(), 'a search with no results says so and offers a way back')
  await page.getByRole('button', { name: 'Clear filters' }).click(); await page.waitForFunction(() => !location.hash.includes('search='))
  // Auto routing uses a searchable choice, reports what changed, and can be taken back by keyboard.
  await page.goto(base + '/#/'); await page.waitForSelector('.name.auto')
  const autoNow = async () => (await (await page.request.get(base + '/api/fleet')).json()).auto.find((a) => a.kind === 'code')
  const beforeAuto = (await autoNow())?.target || ''
  await page.locator('.name.auto').click(); await page.waitForSelector('dialog[open]')
  say(await page.locator('dialog select').count() === 0 && await page.getByRole('button', { name: 'Choose a model for Code' }).isVisible(), 'auto routing picks each kind from a searchable choice')
  await page.getByRole('button', { name: 'Choose a model for Code' }).click(); await page.waitForSelector('dialog.sheet [data-key="auto-picker code"] .options')
  say(await page.locator('dialog.sheet .picks .pick').count() === 5, 'the auto panel stays open while its model picker is open')
  const options = await page.locator('dialog.sheet [data-key="auto-picker code"] .option b').allInnerTexts(), pick = options.find((x) => x !== beforeAuto && x !== 'Pick for me' && !/^Cloud/.test(x)) || options.find((x) => x !== 'Pick for me')
  await page.locator('dialog.sheet [data-key="auto-picker code"] .option', { hasText: pick }).first().click()
  await page.waitForFunction(() => /Code now goes to/.test(document.querySelector('#toast').innerText))
  const chosen = (await autoNow())?.target; say(chosen === pick, 'choosing a model for auto saves and says so', `${chosen} vs ${pick}`)
  await page.keyboard.press('ControlOrMeta+z'); await page.waitForFunction(() => /Undone/.test(document.querySelector('#toast').innerText))
  say(((await autoNow())?.target || '') === beforeAuto, 'and Ctrl/Cmd+Z takes the choice back', String((await autoNow())?.target))
  say(!page.errors.length, 'no errors by mouse', page.errors.join('\n    '))
})().catch((e) => say(false, 'by mouse', e.message.split('\n')[0])).finally(mouseDone), (async () => { // the gateway comes back with other pages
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
  await page.keyboard.type(admin); await press('Enter'); await page.waitForSelector('main .dispatch h1')
  say(true, 'keyboard: signed in to Live')
  await to(/^Models$/); await press('Enter'); await page.waitForSelector('main .home h1')
  await page.reload(); await page.waitForSelector('main .home h1'); await to(/^Skip to the page/); await press('Enter')
  say(await page.evaluate(() => document.activeElement.id === 'main'), 'keyboard: the menu can be skipped')
  await to(/^Add a name/); await press('Enter'); await page.waitForSelector('dialog[open]')
  await page.locator('#name').focus(); await page.keyboard.type('by-keyboard'); await press('Tab')
  await to(/^Add a model/); await page.keyboard.type('qwen4'); await press('Enter')
  await to(/^Save/); await press('Enter'); await page.waitForSelector('dialog', { state: 'hidden' })
  const card = page.locator('[data-key="name by-keyboard"]'), button = card.locator('.swap'); await card.waitFor()
  say(true, 'keyboard: made a name')
  // Focus stays on it while the figures beside it change.
  await button.focus()
  const before = await page.locator('.home').innerText()
  await page.waitForFunction((was) => document.querySelector('.home').innerText !== was, before, { timeout: 20000 })
  say(/by-keyboard/.test(await focused()), 'focus stays while the page changes', 'it went to ' + await focused())
  await press('Enter'); await page.waitForSelector('dialog[open]'); await press('Escape'); await page.waitForSelector('dialog', { state: 'hidden' })
  say(/by-keyboard/.test(await focused()), 'closing a dialog goes back to where it was opened', 'it went to ' + await focused())
  await press('Enter'); await page.waitForSelector('dialog[open]'); await page.keyboard.type('mistral'); await press('ArrowDown'); await press('ArrowUp'); await press('Enter'); await page.waitForFunction(() => /Mistral-5/.test(document.querySelector('[data-key="name by-keyboard"]').innerText)); say(true, 'keyboard: switched its model')
  await card.getByRole('button', { name: 'Edit by-keyboard' }).focus(); await press('Enter'); await page.waitForSelector('dialog[open]'); await to(/^Remove name/); await press('Enter'); await card.waitFor({ state: 'detached' })
  say(true, 'keyboard: removed it')
  const opens = async (name) => { await page.getByRole('button', { name, exact: true }).first().focus(); await press('Enter'); await page.waitForSelector('dialog[open]') }
  const saves = async () => { await to(/^Save/); await press('Enter'); await page.waitForSelector('dialog', { state: 'hidden' }) }
  const dial = async (id) => { const field = page.locator('dialog #' + id); if (!(await field.isVisible())) { await page.locator(`dialog details.dial:has(#${id}) > summary`).click(); await field.waitFor({ state: 'visible' }) } return field }
  const board = (name) => page.locator('.board tr', { hasText: name }).first().innerText()
  await page.goto(base + '/#/tools'); await page.waitForSelector('.key-row'); await opens('Connect a client')
  await page.locator('#keyname').focus(); await page.keyboard.type('keyboard test'); await press('Enter') // Enter in a field is enough
  await page.waitForFunction(() => document.querySelector('.code pre')?.textContent.includes('iy_')); say(true, 'keyboard: made a key')
  // Its limits, and what they stop.
  const secret = (await page.locator('.code pre').first().innerText()).match(/iy_[\w-]+/)[0]
  const ask = (model) => fetch(base + '/v1/chat/completions', { method: 'POST', headers: { Authorization: 'Bearer ' + secret }, body: JSON.stringify({ model, messages: [{ role: 'user', content: 'Hello' }] }) })
  await page.evaluate(() => Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true })) // as on a plain http address
  await to(/^Copy$/); await press('Enter'); await page.waitForFunction(() => /Copied/.test(document.querySelector('#toast').innerText)); say(await focused() === 'Copy', 'keyboard: copying keeps your place, also where the browser has no clipboard', await focused())
  await press('Escape'); await page.waitForSelector('dialog', { state: 'hidden' }); await opens('Limits for keyboard test')
  say(await page.locator('dialog details.dial:not([open])').count() > 0, 'untouched limits stay folded away in the panel')
  await dial('tokens'); await page.locator('#tokens').focus(); await page.keyboard.type('lots'); await to(/^Save/); await press('Enter'); await page.waitForFunction(() => document.querySelector('#tokens-err')?.textContent)
  say(/Write a number, such as 500K or 2M/.test(await page.locator('#tokens-err').innerText()) && await focused() === 'tokens', 'a limit that is no number is explained, and you are taken to it', await focused())
  await page.locator('#tokens').fill('1.5M'); await (await dial('cloud')).fill('0')
  say(await page.locator('#cloud-slide').getAttribute('aria-valuetext') === 'never a cloud', 'the slider follows the number')
  await dial('atOnce'); await page.locator('#atOnce-slide').focus(); await press('Home'); await press('ArrowRight')
  say(await page.locator('#atOnce').inputValue() === '2', 'the slider works by keyboard, and the number follows', await page.locator('#atOnce').inputValue())
  await to(/^Only these/); await press('Enter'); await to(/^fast$/); await press('Enter')
  say(await page.evaluate(() => document.activeElement.getAttribute('aria-pressed')) === 'true', 'picking a model keeps your place', await focused()); await saves()
  const row = page.locator('.key-row', { hasText: 'keyboard test' })
  await row.filter({ hasText: '1.5M tokens a day' }).waitFor() // the page reads them back from the gateway
  say(/1\.5M tokens a day, never a cloud, 2 at once, 60 a minute, only fast/.test(await row.innerText()), 'keyboard: gave it limits, beside the ones every client has', await row.innerText())
  const no = await ask('coding'); say(no.status === 403 && /It may ask for fast/.test(await no.text()), 'a model it may not ask for is refused', String(no.status))
  await page.waitForFunction(() => [...document.querySelectorAll('.key-row')].some((r) => /Turned away 1 time today/.test(r.innerText)), null, { timeout: 8000 }); say(true, 'and the page says so')
  // Limits on everything else, from the board.
  await page.goto(base + '/#/limits'); await page.waitForSelector('.board')
  await opens('Limits for Every client'); await (await dial('perMinute')).fill('1'); await saves()
  await page.waitForFunction(() => /keyboard test[^]*of 1\b/.test([...document.querySelectorAll('.board tr')].find((r) => /keyboard test/.test(r.innerText))?.innerText)); say(true, 'a limit for every client shows on each one without its own')
  const first = await ask('fast'), second = await ask('fast'), told = await second.text()
  say(first.ok && second.status === 429 && /1 request a minute/.test(told), 'and holds from the next request', `${first.status}, ${second.status} ${told}`); await first.text()
  await opens('Limits for keyboard test'); await (await dial('perMinute')).fill('no limit'); await saves()
  const third = await ask('fast'); say(third.ok, 'a client can be let off it', String(third.status)); await third.text()
  await opens('Limits for Every client'); await (await dial('perMinute')).fill(''); await saves()
  await page.locator('.board tr', { hasText: 'studio' }).first().locator('.cell').first().focus(); await press('Enter'); await page.waitForSelector('dialog[open]')
  say(await focused() === 'tokens', 'a figure opens its own limit', await focused()); await page.keyboard.type('1'); say(/used already, so this stops it until midnight/.test(await page.locator('dialog').innerText()), 'a limit that would stop it now says so before it is saved'); await saves()
  await page.waitForFunction(() => /of 1\b/.test([...document.querySelectorAll('.board tr')].find((r) => /^studio/.test(r.innerText))?.innerText)); say(true, 'keyboard: gave a machine a limit')
  const spent = await ask('fast'), words = await spent.text(); say(spent.status === 429 && /studio/.test(words), 'a machine that has used its day is not asked', `${spent.status} ${words}`)
  await page.goto(base + '/#/'); await page.waitForFunction(() => /Used up/.test(document.querySelector('.yard')?.innerText) && /fast is stopped by a limit/.test(document.querySelector('.titled')?.innerText)); say(true, 'and Models says why, for the model and for the name')
  await page.goto(base + '/#/limits'); await page.waitForSelector('.board'); await opens('Limits for studio'); await to(/^Remove all limits/); await press('Enter'); await page.waitForSelector('dialog.ask')
  await page.waitForFunction(() => document.activeElement?.textContent === 'Keep them')
  say(/Remove all limits\?/.test(await page.locator('dialog').innerText()) && /Keep them/.test(await page.locator('dialog').innerText()), 'removing every limit asks first')
  await to(/^Remove all limits$/); await press('Enter'); await page.waitForSelector('dialog', { state: 'hidden' })
  await page.waitForFunction(() => !/of 1\b/.test([...document.querySelectorAll('.board tr')].find((r) => /^studio/.test(r.innerText))?.innerText)); const again = await ask('fast'); say(again.ok, 'keyboard: took it off again', String(again.status)); await again.text()
  // Prices, and a limit in dollars that keeps to them.
  await page.goto(base + '/#/limits'); await page.waitForSelector('.board'); await opens('Set prices')
  say((await page.locator('.prices tbody th').first().innerText()).startsWith('grok-4.7'), 'the models in use come first among the prices', await page.locator('.prices tbody').innerText())
  await to(/^Show 1\d models/); await press('Enter'); await page.getByLabel('gpt-6-luna, Read').focus(); await page.keyboard.type('a lot'); await press('Enter')
  await page.waitForFunction(() => /gpt-6-luna: write what/.test(document.querySelector('dialog .err')?.textContent)); say(/gpt-6-luna, Read/.test(await focused()), 'a price that is no number is explained, and you are taken to it', await focused())
  await page.getByLabel('gpt-6-luna, Read').fill('$50'); await page.getByLabel('gpt-6-luna, Written').fill('100'); await saves()
  await opens('Limits for keyboard test'); await (await dial('cloud')).fill(''); await (await dial('money')).fill('0.5'); await to(/^Any$/); await press('Enter'); await saves()
  const dear = await ask('gpt-6-luna'), why = await dear.text(); say(dear.status === 429 && /could cost \$0\.8\d\. This key has \$0\.50 of its \$0\.50 left for today/.test(why), 'a request that could cost more than is left is not sent', `${dear.status} ${why}`)
  const blind = await ask('gpt-5.4-mini'), says = await blind.text(); say(blind.status === 403 && /gpt-5\.4-mini has no price/.test(says), 'nor one whose price nobody knows', `${blind.status} ${says}`)
  const paid = await ask('grok-4.7'); say(paid.ok, 'and one that fits is', String(paid.status)); await paid.text()
  await page.waitForFunction(() => /\$0\.00006\s*of \$0\.50/.test([...document.querySelectorAll('.board tr')].find((r) => /keyboard test/.test(r.innerText))?.innerText)); say(true, 'the board shows what it cost')
  // One cloud model can be held to dollars of its own, also one that nobody has used yet.
  await opens('Another cloud model'); await page.keyboard.type('gpt-6.1'); await press('Enter'); await page.waitForSelector('dialog.sheet'); await dial('month'); say(!await page.locator('dialog #cloud').count(), 'a cloud model takes limits in dollars, and none for all clouds'); await check(page, 'the limits of a cloud model')
  await page.locator('#month').fill('0.01'); await saves(); const sol = await ask('gpt-6.1-sol'), solSays = await sol.text(); say(sol.status === 429 && /gpt-6\.1-sol has \$0\.01 of its \$0\.01 left for this month/.test(solSays), 'keyboard: a cloud model that would cost more than its limit isn’t asked', `${sol.status} ${solSays}`)
  await page.waitForFunction(() => /At a cloud[\s\S]*\$0\s*of \$0\.01/.test([...document.querySelectorAll('.board tr')].find((r) => /^gpt-6\.1-sol/.test(r.innerText))?.innerText)); say(true, 'and it is on the board, beside what it has cost')
  const near = page.locator('.tight li', { hasText: 'keyboard test' }); say(/has spent \$0(\.00006)? of its \$0\.50 for today\. A request that could have gone past that was refused\. It starts again at/.test(await near.innerText()), 'a limit that turned a request away is said above the board', await page.locator('.tight').innerText())
  say(/^Limits, \d nearly used up$/.test(await page.locator('nav a.full').getAttribute('aria-label')), 'and in the menu')
  await near.locator('button').focus(); await press('Enter'); say(await page.evaluate(() => document.activeElement.id === 'money' && /^\$?0\.50?$/.test(document.activeElement.value)), 'keyboard: from there to that limit', await page.evaluate(() => document.activeElement.value))
  await (await dial('money')).fill('50'); await saves(); await page.waitForFunction(() => !/keyboard test/.test(document.querySelector('.tight')?.innerText)); say(true, 'a higher limit takes it away again')
  await page.goto(base + '/#/usage'); await page.waitForSelector('.figures.four'); say(/Spent at clouds\s+\$\d/.test(await page.locator('.figures').innerText()), 'Usage says what was spent', await page.locator('.figures').innerText())
  await page.getByRole('button', { name: 'Dollars', exact: true }).focus(); await press('Enter'); await page.waitForFunction(() => /^Dollars over time/.test(document.querySelector('[aria-label="Over time"]').innerText)); say(/\$/.test(await page.locator('.plot .grid').first().innerText()), 'keyboard: and when, in dollars')
  await page.locator('.plot').focus(); await page.waitForFunction(() => { const t = document.querySelector('.plot .tip'); return t && !t.hidden })
  const tipA = await page.locator('.plot .tip').innerText(); await press('ArrowRight'); const tipB = await page.locator('.plot .tip').innerText()
  say(tipA !== tipB && await page.locator('.plot .stretch.on').count() === 1 && /request/.test(await page.locator('.chart [aria-live="polite"]').innerText()), 'the chart can be inspected by keyboard, and says what its bars hold')
  await press('Escape'); say(await page.locator('.plot .tip').isHidden(), 'Escape closes the chart tooltip')
  const alone = await open(1280, 'light'); await alone.route('**/api/fleet', async (r) => { const res = await r.fetch(), f = await res.json(); for (const m of f.machines) m.servers = m.servers.filter((s) => s.cloud); await r.fulfill({ response: res, json: f }) })
  await alone.goto(base + '/#/try'); await alone.waitForSelector('.try'); await alone.waitForTimeout(500); say(!await alone.locator('.answer').count() && /Only cloud models can answer/.test(await alone.locator('.try').innerText()), 'a cloud is never picked for you', await alone.locator('.try').innerText()); await alone.close()
  // A machine that is removed is gone, and stays gone, with its agent still running.
  await mouse // which uses the model that tower runs
  // Trying models side by side: three of them, two on one machine, and a name switched to one.
  const asked = [], ends = (r) => { const a = asked.find((a) => a.r === r); if (a) a.end = Date.now() }
  page.on('request', (r) => { if (r.url().endsWith('/api/try')) asked.push({ r, model: r.postDataJSON().model, start: Date.now(), end: 0 }) }); page.on('requestfinished', ends); page.on('requestfailed', ends)
  await page.goto(base + '/#/try?with=tower%2FMistral-5-Nano-Q4_K_M'); await page.waitForSelector('.answer'); const cards = page.locator('.answer')
  say(await cards.count() === 2 && /^Mistral-5-Nano-Q4_K_M\s+on tower/.test(await cards.first().innerText()) && !/a cloud/.test(await page.locator('.answers').innerText()), 'a model can be brought along to try, beside one that is in use and costs nothing', await page.locator('.answers').innerText())
  await page.locator('#prompt').focus(); await page.keyboard.type('Reverse a string'); await to(/^Add a model/); await press('Enter'); await page.keyboard.type('gemma-5 tower'); await press('Enter'); await page.waitForFunction(() => document.querySelectorAll('.answer').length === 3)
  await page.locator('#prompt').focus(); await to(/^Ask 3 models/); await press('Enter'); await page.waitForFunction(() => /Waits for tower/.test(document.querySelector('.answers').innerText)); say(await focused() === 'Stop', 'keyboard: asked three models, and the same button stops them', await focused())
  await page.waitForFunction(() => document.querySelectorAll('.answer footer').length === 3 && [...document.querySelectorAll('.answer')].every((a) => /Done/.test(a.innerText)), null, { timeout: 30000 }).catch(() => {}); await page.waitForTimeout(400)
  const said = await page.locator('.answers').innerText(), [one, two] = asked.filter((a) => a.model.startsWith('tower/')), other = asked.find((a) => a.model.startsWith('spark-01/'))
  say(asked.length === 3 && one.end > 0 && two.start >= one.end, 'two models on one machine never run at once', JSON.stringify(asked.map(({ model, start, end }) => [model, start - asked[0].start, end - asked[0].start])))
  say(other && other.start < one.end, 'one on another machine doesn’t wait for them')
  say((said.match(/tok\/s/g) || []).length === 3 && (said.match(/tok\/s fastest/g) || []).length === 1 && (said.match(/s soonest/g) || []).length === 1 && /Thought for/.test(said), 'each says how soon and how fast it was, and the best is marked in words', said)
  say(await page.locator('.said pre').count() === 1 && /func Reverse/.test(await page.locator('.said pre').innerText()), 'code is set apart'); await check(page, 'three answers side by side')
  await page.locator('[aria-label^="Gemma-5-27B"] [aria-label^="Use for"]').focus(); await press('Enter'); await page.waitForSelector('dialog[open]'); await page.locator('.tick', { hasText: 'review' }).locator('input').focus(); await press('Space'); await to(/^Switch/); await press('Enter')
  await page.waitForFunction(() => /review now uses Gemma-5-27B/.test(document.querySelector('#toast').innerText)); const now = (await (await page.request.get(base + '/api/fleet')).json()).aliases.find((a) => a.name === 'review').targets
  say(now.join() === 'Gemma-5-27B-it-Q6_K,Qwen4-35B-A3B-4bit', 'keyboard: the better one is put behind a name', now.join()); await page.locator('#toast button').click(); await page.waitForFunction(() => /Undone/.test(document.querySelector('#toast').innerText))
  // Or it gets some of a name's work first. A name has one trial at a time, so another ends it, and says so before.
  { const onTrial = async () => (await (await page.request.get(base + '/api/fleet')).json()).aliases.find((a) => a.name === 'review').trial, gives = async (card) => { await page.locator(`[aria-label^="${card}"] [aria-label^="Trial for"]`).focus(); await press('Enter'); await page.waitForSelector('dialog[open]'); await page.keyboard.type('review') }
  await gives('Gemma-5-27B'); await press('Enter'); await page.waitForFunction(() => /now gets 1 in 10 conversations of review/.test(document.querySelector('#toast').innerText)); const gemma = await onTrial()
  say(gemma?.model === 'Gemma-5-27B-it-Q6_K' && gemma.share === 10 && /^Trial for/.test(await focused()), 'keyboard: an answer leads to a trial of its model, and the keyboard stays there', `${JSON.stringify(gemma)} ${await focused()}`)
  await gives('DeepSeek'); const warns = await page.locator('dialog .option').innerText(); await check(page, 'choosing a name for a trial'); await press('Enter'); await page.waitForFunction(() => /DeepSeek.* now gets/.test(document.querySelector('#toast').innerText)); const deep = await onTrial()
  say(/Ends the trial of Gemma-5-27B/.test(warns) && /^DeepSeek/.test(deep?.model), 'a name that has a trial says that it would end', warns); await page.locator('#toast button').click(); await page.waitForFunction(() => /Undone/.test(document.querySelector('#toast').innerText))
  await page.goto(base + '/#/'); await page.waitForSelector('[data-key="name review"] .trial'); const again = await onTrial(); say(/1 in 10 to Gemma-5-27B/.test(await page.locator('[data-key="name review"] .trial').innerText()) && again.since === gemma.since, 'undo brings the first one back, and the Models page shows it', JSON.stringify(again))
  await page.request.delete(base + '/api/trial?name=review', { headers: { Origin: base } }); await page.goto(base + '/#/try'); await page.waitForSelector('.answer') }
  // Stopping, and a cloud, which says what it may cost before it is asked.
  await page.locator('#prompt').focus(); await press('ControlOrMeta+Enter'); await page.waitForTimeout(700); await to(/^Stop/); await press('Enter'); await page.waitForFunction(() => /Ask 3 models/.test(document.querySelector('.asker').innerText))
  say(/Stopped/.test(await page.locator('.answers').innerText()) && asked.length < 6, 'keyboard: stopped, and what still waited was never asked', `${asked.length} asked`)
  await page.goto(base + '/#/usage'); await page.goto(base + '/#/try'); say(await page.locator('#prompt').inputValue() === 'Reverse a string' && await cards.count() === 3, 'the question and the answers are still there after a look at another page')
  await page.reload(); await page.waitForSelector('.answer'); say(await page.locator('#prompt').inputValue() === 'Reverse a string' && await cards.count() === 3, 'and survive a refresh of the page')
  await page.locator('[aria-label^="Take Gemma"]').click(); await page.getByRole('button', { name: 'Add a model' }).click(); await page.keyboard.type('grok 4.7'); await press('Enter'); await page.waitForFunction(() => /Costs at most \$\d/.test(document.querySelector('.asker').innerText)); say(true, 'what a cloud may cost is said before it is asked')
  await page.getByRole('button', { name: 'Ask 3 models' }).click(); await page.waitForFunction(() => /Hello from a pretend cloud/.test(document.querySelector('.answers').innerText) && /Cost\s+\$0\.0/.test(document.querySelector('.answers').innerText), null, { timeout: 15000 }).catch(() => {})
  say(/a cloud[\s\S]*Cost\s+\$0\.0/.test(await page.locator('.answers').innerText()), 'and what it did cost afterwards', await page.locator('.answers').innerText())
  // A trial: another model gets a share of a name's conversations, and the two are compared.
  const made = await (await page.request.post(base + '/api/keys', { data: { name: 'trial test' }, headers: { Origin: base } })).json(), fast = async () => (await (await page.request.get(base + '/api/fleet')).json()).aliases.find((a) => a.name === 'fast')
  await page.goto(base + '/#/'); await page.waitForSelector('[data-key="name fast"]'); await opens('Trial of another model for fast'); await page.keyboard.type('gemma-5'); await press('Enter')
  await page.waitForSelector('dialog.sheet .versus'); const began = (await fast()).trial; say(began?.model === 'Gemma-5-27B-it-Q6_K' && began.share === 10, 'keyboard: started a trial, with a small share', JSON.stringify(began))
  await page.locator('dialog select').selectOption({ label: '1 in 2' }); await page.waitForTimeout(400)
  const talk = async (i) => { const r = await fetch(base + '/v1/chat/completions', { method: 'POST', headers: { Authorization: 'Bearer ' + made.secret }, body: JSON.stringify({ model: 'fast', messages: [{ role: 'user', content: `Trial ${i}` }] }) }); await r.text(); return r.headers.get('X-Inferyard-Model') }
  const went = []; for (let i = 0; i < 24; i += 3) went.push(...await Promise.all([talk(i), talk(i + 1), talk(i + 2)])) // more at once would fill it, and then the usual one answers
  const mine = went.filter((m) => /^Gemma/.test(m)).length; say(mine > 2 && mine < 22 && went.every(Boolean), 'about half of the conversations go to it', String(mine))
  const versus = () => page.evaluate(() => Object.fromEntries([...document.querySelectorAll('.versus tbody tr')].map((r) => [r.cells[0].innerText, [r.cells[1].innerText, r.cells[2].innerText]])))
  await page.waitForFunction((n) => [...document.querySelectorAll('.versus tbody tr')].some((r) => r.cells[0].innerText === 'Conversations' && +r.cells[2].innerText >= n), mine, { timeout: 15000 }).catch(() => {})
  const figures = await versus(); say(+figures.Requests?.[1] >= mine && +figures.Conversations?.[1] >= mine && figures.Failed?.[1] === 'None' && /ms|s/.test(figures['First word after']?.[1]), 'the panel shows how both did, while they work', JSON.stringify(figures)); await check(page, 'a trial')
  await page.getByRole('link', { name: 'Its conversations' }).click(); await page.waitForFunction((n) => document.querySelectorAll('main tbody tr').length >= n, mine, { timeout: 5000 }).catch(() => {})
  const theirs = await page.locator('main tbody tr').allInnerTexts(); say(theirs.length >= mine && theirs.length < mine + 6 && theirs.every((r) => /on trial/.test(r)) && /On trial for fast/.test(await page.locator('.filters').innerText()), 'and leads to the conversations it had', `${theirs.length}, of which ${mine} from here`)
  await page.goto(base + '/#/'); await page.locator('[data-key="name fast"] .trial').click(); await page.waitForSelector('dialog.sheet .versus')
  await to(/^Use it for all/); await press('Enter'); await page.waitForFunction(() => /fast now uses Gemma-5/.test(document.querySelector('#toast').innerText)); const kept = await fast(); say(kept.targets[0] === began.model && !kept.trial, 'keyboard: kept the new model, which ends the trial', JSON.stringify(kept))
  await page.locator('#toast button').click(); await page.waitForSelector('[data-key="name fast"] .trial'); const back = (await fast()).trial; say(back.since === began.since && back.share === 50, 'and taken back, the trial goes on', JSON.stringify(back))
  await page.locator('[data-key="name fast"] .trial').focus(); await press('Enter'); await page.waitForSelector('dialog.sheet .versus'); await to(/^End the trial/); await press('Enter'); await page.waitForFunction(() => /The trial is over/.test(document.querySelector('#toast').innerText))
  say(!(await fast()).trial && /Trial of another model for fast/.test(await page.locator('[data-key="name fast"]').innerHTML()), 'keyboard: ended it')
  await page.goto(base + '/#/machines'); await page.waitForSelector('.card'); await opens('Remove tower')
  await to(/^Remove it/); await press('Enter'); await page.waitForSelector('dialog', { state: 'hidden' }); await page.waitForTimeout(6000)
  const left = await page.locator('.card h2').allInnerTexts(); say(left.join() === 'spark-01,studio', 'keyboard: removed a machine, and it stays away', left.join())
  await opens('Add a machine'); await to(/^Make a new join key/); await press('Enter')
  await page.waitForFunction(() => /iy_join_[\w-]+\.[\w-]{43}/.test(document.querySelector('dialog .steps').innerText)); say(true, 'keyboard: made a new join key'); await press('Escape')
  await page.locator('nav a', { hasText: 'Usage' }).focus(); await press('Enter'); await page.waitForFunction(() => document.querySelector('main h1')?.textContent === 'Usage')
  await page.waitForFunction(() => document.activeElement.tagName === 'H1').catch(() => {})
  say(await page.evaluate(() => document.activeElement.tagName === 'H1' && document.title.startsWith('Usage')), 'a new page is announced by its heading', await focused())
  await page.evaluate(() => { window.redrawn = 0; new MutationObserver(() => { window.redrawn++ }).observe(document.querySelector('main'), { subtree: true, childList: true, characterData: true, attributes: true }) })
  await page.waitForFunction(() => window.redrawn > 0); say(await page.evaluate(() => document.activeElement.tagName === 'H1'), 'and it stays there when the figures change', await focused())
  // Alerts, to an address that listens here, and then to one that doesn't.
  const got = [], ear = createServer((q, a) => { let s = ''; q.on('data', (d) => { s += d }); q.on('end', () => { got.push(JSON.parse(s)); a.end() }) })
  await new Promise((r) => ear.listen(0, '127.0.0.1', r)); const here = `http://127.0.0.1:${ear.address().port}/hook`
  await page.locator('#bell').focus(); await press('Enter'); await page.waitForSelector('dialog[open]')
  await page.locator('#tellurl').focus(); await page.keyboard.type('nowhere'); await press('Enter')
  await page.waitForFunction(() => /must start with https/.test(document.querySelector('#tellerr')?.innerText)); say(await page.locator('#tellurl').getAttribute('aria-invalid') === 'true', 'an address that is none is refused, beside its field')
  say(await page.locator('#telllimits').isChecked(), 'limits are told of unless you say otherwise'); await page.locator('#telllimits').uncheck()
  await page.locator('#tellurl').fill(here); await to(/^Save and send a test/); await press('Enter')
  await page.waitForFunction(() => /It should be there now/.test(document.querySelector('#toast').innerText)); say(got.length === 1 && /can reach you here/.test(got[0].text), 'keyboard: set an address for alerts, and a test arrives', JSON.stringify(got))
  await to(/^Save$/); await press('Enter'); await page.waitForSelector('dialog', { state: 'hidden' }); say(await page.locator('#bell').getAttribute('aria-label') === 'Alerts, on', 'the bell says they are on')
  ear.closeAllConnections(); ear.close(); await page.locator('#bell').click(); say(!await page.locator('#telllimits').isChecked(), 'and what you said is kept'); await page.locator('button:has-text("Save and send a test")').click()
  await page.waitForFunction(() => /didn’t arrive|didn't arrive/.test(document.querySelector('#tellerr')?.innerText)); say(/didn’t arrive/.test(await page.locator('#bell').getAttribute('aria-label')), 'one that doesn’t arrive is said in the panel and on the bell', await page.locator('#bell').getAttribute('aria-label'))
  await page.locator('#tellurl').fill(''); await page.locator('dialog button:text-is("Save")').click(); await page.waitForSelector('dialog', { state: 'hidden' }); say(await page.locator('#bell').getAttribute('aria-label') === 'Alerts, off', 'an empty address turns them off')
  // Usage as a file, and metrics with the key the panel makes.
  const [file] = await Promise.all([page.waitForEvent('download'), page.locator('a:has-text("Download")').click()]), rows = readFileSync(await file.path(), 'utf8').trim().split('\n')
  say(/^inferyard-usage-\d{4}-\d\d-\d\d\.csv$/.test(file.suggestedFilename()) && rows[0].startsWith('at,tool,') && rows.length > 100, 'usage comes as a file', `${file.suggestedFilename()}, ${rows.length} rows`)
  await page.locator('#bell').click(); await page.locator('.more summary').click(); await page.locator('button:has-text("Make a key and copy")').click()
  const key = await (await page.waitForFunction(() => document.querySelector('dialog pre').innerText.match(/credentials: (iy_[\w-]+)/)?.[1])).jsonValue(), read = await fetch(base + '/metrics', { headers: { Authorization: 'Bearer ' + key } })
  say(read.ok && /^inferyard_name_up\{name="coding"\} 1$/m.test(await read.text()), 'Prometheus can read the metrics with the key made for it', String(read.status)); await press('Escape')
  // A cloud with a key of its own: a wrong key first, then the right one, a request, another key, and gone again.
  {
  let good = 'sk-made-up-by-the-test-1111'; const flown = [], heron = createServer((q, a) => { let b = ''; q.on('data', (d) => { b += d }); q.on('end', () => {
    a.setHeader('Content-Type', 'application/json')
    if (q.headers.authorization !== 'Bearer ' + good) { a.statusCode = 401; return a.end(JSON.stringify({ error: { message: 'Incorrect API key provided: ' + q.headers.authorization } })) }
    if (q.method === 'GET') return a.end(JSON.stringify({ data: [{ id: 'heron-1', pricing: { prompt: '0.000001', completion: '0.000002' } }, { id: 'heron-1-mini' }] }))
    const { model, messages } = JSON.parse(b); if (!messages?.length) { a.statusCode = q.url.endsWith('/chat/completions') ? 400 : 404; return a.end('{"error":{"message":"No messages"}}') }
    flown.push(model); a.end(JSON.stringify({ id: 'x', object: 'chat.completion', model, choices: [{ index: 0, message: { role: 'assistant', content: 'Hello from above' }, finish_reason: 'stop' }], usage: { prompt_tokens: 5, completion_tokens: 3 } }))
  }) })
  await new Promise((r) => heron.listen(0, '127.0.0.1', r)); const sky = `http://127.0.0.1:${heron.address().port}/v1`
  await page.goto(base + '/#/machines'); await page.waitForSelector('main .cards'); await opens('Add a cloud'); await check(page, 'adding a cloud')
  await page.keyboard.type('Another'); await page.waitForSelector('#base'); await page.locator('#base').focus(); await page.keyboard.type(sky); await press('Tab'); await page.keyboard.type('sk-a-wrong-one-2222'); await press('Enter')
  await page.waitForFunction(() => /doesn't accept this key/.test(document.querySelector('#key-err').innerText)); const no1 = await page.locator('#key-err').innerText()
  say(/^127\.0\.0\.1:\d+ doesn't accept this key\.$/.test(no1) && await page.evaluate(() => document.activeElement.id === 'key' && document.activeElement.getAttribute('aria-invalid') === 'true'), 'keyboard: a cloud’s wrong key is said beside its field', no1)
  await page.locator('#called').fill('heron'); await page.locator('#key').fill(good); await press('Enter'); await page.waitForSelector('dialog', { state: 'hidden' })
  await page.waitForFunction(() => /heron is ready, with 2 models/.test(document.querySelector('#toast').innerText)); const its = page.locator('.clouds .card', { hasText: 'heron' })
  await page.waitForFunction(() => /Key ends in 1111/.test(document.querySelector('.clouds')?.innerText)); say(/2 models/.test(await its.innerText()) && !flown.length, 'keyboard: added a cloud, and nothing was asked of it', await its.innerText()); await check(page, 'Machines, with a cloud')
  const as = { headers: { Authorization: 'Bearer ' + admin } }, its2 = await (await fetch(base + '/api/keys', { ...as, method: 'POST', body: '{"name":"heron test"}' })).json(), fly = () => fetch(base + '/v1/chat/completions', { method: 'POST', headers: { Authorization: 'Bearer ' + its2.secret }, body: JSON.stringify({ model: 'heron/heron-1', messages: [{ role: 'user', content: 'Hello' }] }) })
  const up = await fly(); say(up.ok && /Hello from above/.test(await up.text()) && flown.join() === 'heron-1', 'a client can ask for its models', `${up.status} ${flown}`)
  await page.goto(base + '/#/'); await page.waitForFunction(() => /heron\s+Cloud/.test(document.querySelector('.yard')?.innerText)); await page.locator('.machine', { hasText: 'heron' }).getByRole('button', { name: 'Choose a model…' }).click()
  say(/heron-1-mini/.test(await page.locator('.options').innerText()), 'and they can be chosen for a name'); await press('Escape')
  good = 'sk-made-up-by-the-test-3333'; await page.goto(base + '/#/machines'); await opens('New key for heron'); await page.keyboard.type(good); await press('Enter'); await page.waitForSelector('dialog', { state: 'hidden' })
  await page.waitForFunction(() => /Key ends in 3333/.test(document.querySelector('.clouds')?.innerText)); say((await fly()).ok, 'keyboard: gave it another key')
  const shows = (await Promise.all(['/api/accounts', '/api/fleet', '/api/clouds', '/api/requests'].map(async (p) => (await fetch(base + p, as)).text()))).join() + await page.content(); say(!shows.includes(good) && !shows.includes('sk-a-wrong'), 'a cloud’s key is in nothing the page gets')
  await opens('Remove heron'); await to(/^Remove it/); await press('Enter'); await page.waitForSelector('.clouds', { state: 'detached' }); say((await fly()).status === 404, 'keyboard: removed it, and its models are gone'); heron.closeAllConnections(); heron.close()
  }
  say(!page.errors.length, 'no errors by keyboard', page.errors.join('\n    '))
})().catch((e) => say(false, 'keyboard', e.message.split('\n')[0])), (async () => { // failures, used-up picks, and worst-case names
  { // a gateway that can't be reached at first says so, and can be tried again
    const page = await open(1280, 'light'); let down = true
    await page.route('**/api/fleet', (r) => down ? r.abort() : r.continue())
    await page.goto(base + '/'); await page.waitForSelector('.panel.failure')
    const said = await page.locator('.panel.failure').innerText()
    say(/Couldn’t reach the gateway/.test(said) && await page.getByRole('button', { name: 'Try again' }).isVisible(), 'a gateway that can’t be reached says so and offers a retry', said)
    down = false; await page.getByRole('button', { name: 'Try again' }).click(); await page.waitForSelector('main .dispatch h1')
    say((await page.locator('main h1').innerText()) === 'Live traffic', 'and a retry recovers')
    await page.context().close()
  }
  { // a used-up name and model lead straight to the limit that stops them, and Try says so before asking
    const page = await open(1280, 'light')
    await page.route('**/api/fleet', async (route) => {
      try {
        const res = await route.fetch(), f = await res.json()
        for (const m of f.machines) for (const s of m.servers) if (!s.cloud) for (const x of s.models) x.spent = `${m.name} has used its tokens for today.`
        if (f.aliases[0]) { f.aliases[0].state = 'spent'; f.aliases[0].choice = -1; f.aliases[0].model = ''; f.aliases[0].why = 'DeepSeek-V4.1-Flash on spark-01 has used its tokens for today.' }
        await route.fulfill({ response: res, json: f })
      } catch { /* the page closed as it was fetched */ }
    })
    await page.route('**/api/limits', async (route) => {
      try {
        const res = await route.fetch(), b = await res.json()
        b.near = [{ of: 'model deepseek-v4.1-flash', limit: 'tokens', state: 'full', text: 'DeepSeek-V4.1-Flash has used all of its 25,000,000 tokens for today.' }]
        await route.fulfill({ response: res, json: b })
      } catch { /* the page closed as it was fetched */ }
    })
    await page.goto(base + '/#/tools'); await page.waitForSelector('main h1')
    const strip = await page.locator('#status').innerText()
    say(/1 name stopped by a limit/.test(strip) && /1 limit needs attention/.test(strip), 'the compact status strip says what needs attention on other pages', strip)
    await page.goto(base + '/#/'); await page.waitForSelector('main .home h1')
    await page.locator('.fix-limit').first().click(); await page.waitForSelector('dialog[open]')
    say(await page.locator('#tokens').count() === 1 && /Tokens a day/.test(await page.locator('dialog').innerText()), 'a used-up name opens the exact limit that stops it')
    await page.keyboard.press('Escape')
    await page.goto(base + '/#/try'); await page.waitForSelector('.used-up')
    say(/used up today/.test(await page.locator('.used-up').innerText()) && await page.getByRole('button', { name: 'All used up' }).isDisabled(), 'Try says a pick is used up before asking, and does not ask it')
    say(/Change limit/.test(await page.locator('.answer').first().innerText()), 'and its answer card offers the same way to fix it')
    await page.context().close()
  }
  { // long names keep the 390px page intact, and the wiring diagram stays on phones
    const page = await open(390, 'light'), longTool = 'Aleksandra Wiśniewska-Kowalczyk, Platform Engineering Claude Code', longMachine = 'mac-studio-m3-ultra-development-workstation-alexandria-01'
    await page.route('**/api/fleet', async (route) => {
      try {
        const res = await route.fetch(), f = await res.json()
        if (f.aliases[0]) { f.aliases[0].tools = [longTool, 'Codex']; f.aliases[0].failed = 1284000 }
        if (f.machines[0]) f.machines[0].name = longMachine
        await route.fulfill({ response: res, json: f })
      } catch { /* the page closed as it was fetched */ }
    })
    await page.goto(base + '/#/'); await page.waitForSelector('main .home h1'); await page.waitForTimeout(600)
    const wide = await page.evaluate(() => ({ p: document.querySelector('.name footer p')?.getBoundingClientRect().width || 0, lines: document.querySelectorAll('svg.lines g').length, cols: getComputedStyle(document.querySelector('.map')).gridTemplateColumns.split(' ').length }))
    say(await overflow(page) <= 0 && wide.p > 100, 'a long client name fits a phone without crushing the description', JSON.stringify(wide))
    say(wide.lines > 0 && wide.cols === 2, 'the wiring diagram stays on a phone as a rail', JSON.stringify(wide))
    await page.goto(base + '/#/machines'); await page.waitForSelector('.cards .card')
    const mach = await page.evaluate(() => { const st = document.querySelector('.cards .card .state'); return { state: Math.round(st.getBoundingClientRect().width), over: st.scrollWidth > st.clientWidth + 1 } })
    say(await overflow(page) <= 0 && !mach.over && mach.state >= 50, 'and a long machine name keeps its status whole', JSON.stringify(mach))
    await page.context().close()
  }
  { // empty pages keep a next step
    const page = await open(1280, 'light')
    await page.route('**/api/usage**', async (route) => { try { const res = await route.fetch(), u = await res.json(); await route.fulfill({ response: res, json: { ...u, requests: 0, failed: 0, clients: [], models: [], runs: [], agents: [], tasks: [], series: [] } }) } catch { /* the page closed as it was fetched */ } })
    await page.goto(base + '/#/usage'); await page.waitForSelector('.empty-state')
    const empty = await page.locator('.empty-state').innerText(); say(/No requests/.test(empty) && /Try models/.test(empty) && /Machines/.test(empty), 'an empty Usage page offers what to do next', empty)
    await page.route('**/api/fleet', async (route) => { try { const res = await route.fetch(), f = await res.json(); f.machines = []; await route.fulfill({ response: res, json: f }) } catch { /* the page closed as it was fetched */ } })
    await page.goto(base + '/#/try'); await page.evaluate(() => sessionStorage.clear()); await page.reload(); await page.waitForSelector('.try .nothing')
    const none = await page.locator('.try .nothing').innerText(); say(/No chat model is running/.test(none) && /Machines/.test(none), 'an empty Try page offers what to do next', none)
    await page.context().close()
  }
  { // explicit appearance override persists independently of the system scheme
    const page = await open(1280, 'light')
    await page.goto(base + '/'); await page.waitForSelector('main h1')
    await page.locator('#theme').click()
    await page.waitForFunction(() => document.documentElement.dataset.theme === 'dark' && getComputedStyle(document.body).backgroundColor === 'rgb(9, 12, 16)')
    const dark = await page.evaluate(() => ({ theme: document.documentElement.dataset.theme, bg: getComputedStyle(document.body).backgroundColor, label: document.querySelector('#theme').getAttribute('aria-label') }))
    say(dark.theme === 'dark' && dark.bg === 'rgb(9, 12, 16)' && /Switch to Auto/.test(dark.label), 'the appearance button switches to dark and labels the next state', JSON.stringify(dark))
    await page.reload(); await page.waitForFunction(() => document.documentElement.dataset.theme === 'dark' && getComputedStyle(document.body).backgroundColor === 'rgb(9, 12, 16)')
    say(true, 'the chosen appearance survives a reload under a light system scheme')
    await page.locator('#theme').click()
    await page.waitForFunction(() => !document.documentElement.hasAttribute('data-theme') && getComputedStyle(document.body).backgroundColor === 'rgb(236, 238, 240)')
    say(true, 'the appearance button can return to following the system')
    await page.context().close()
  }
})().catch((e) => say(false, 'failures and worst cases', e.message.split('\n')[0]))])
// Check both scopes through discovery, then restore the detected values.
{
  const page = await open(390, 'dark')
  await page.goto(base + '/#/')
  const id = 'Qwen4-35B-A3B-4bit'
  const field = (name) => page.locator(`#dialog [name="${name}"]`)
  const edit = async () => {
    await page.locator(`.facts [aria-label="Capabilities for ${id}"]`).click()
    await field('scope').waitFor()
  }
  const save = async () => {
    await page.locator('#dialog [type=submit]').click()
    await page.waitForSelector('#dialog', { state: 'hidden' })
  }
  const published = async () => (await page.request.get(`${base}/v1/models/${id}`, { headers: { Authorization: 'Bearer ' + admin } })).json()
  const before = await published()
  await edit()
  await field('context').fill('65536')
  await field('output').fill('70000')
  await page.locator('#dialog [type=submit]').click()
  say(await field('output').evaluate((el) => el === document.activeElement) && /exceed/.test(await page.locator('#dialog .err').innerText()), 'oversized output stays in the editor for correction')
  await field('output').fill('24000')
  await field('scope').selectOption('server')
  await field('context').fill('32768')
  await field('reasoning').selectOption('true')
  await page.locator('[name=efforts][value=high]').check()
  await field('required').check()
  await field('default').selectOption('high')
  await check(page, 'editing reasoning on a phone')
  say(await page.locator('#dialog').evaluate((d) => d.scrollWidth <= d.clientWidth + 1), 'capabilities fit a phone')
  await field('scope').selectOption('model')
  say(await field('output').inputValue() === '24000', 'switching scopes keeps unsaved limits')
  await save()
  const after = await published()
  say(after.context_length === 32768 && after.max_output_tokens === 24000 && after.reasoning_required && after.default_reasoning_level === 'high', 'a deployment overrides only what it sets')
  await edit()
  for (const v of ['server', 'model']) {
    await field('scope').selectOption(v)
    await page.getByRole('button', { name: 'Reset this scope' }).click()
  }
  await save()
  const reset = await published()
  say(reset.context_length === before.context_length && reset.max_output_tokens === before.max_output_tokens && reset.default_reasoning_level === before.default_reasoning_level, 'reset returns to detected capabilities')
  say(!page.errors.length, 'no errors editing model capabilities', page.errors.join('\n    '))
  await page.context().close()
}
await browser.close()
console.log(bad ? `${bad} failed` : 'all good')
process.exit(bad ? 1 : 0)
