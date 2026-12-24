// Start the static server as described in site/README.md. Run node dev/page/public.mjs [base URL].
// Uses the same Playwright installation and BROWSER override as test.mjs.
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { readFile } from 'node:fs/promises'

const require = createRequire(import.meta.url)
const { chromium } = require(require.resolve('playwright-core', { paths: [...(process.env.MODULES || '').split(':'), process.cwd()] }))
const base = process.argv[2] || 'http://127.0.0.1:4271/'
const browser = await chromium.launch(process.env.BROWSER ? { executablePath: process.env.BROWSER } : {})

async function check(width, reducedMotion) {
  const context = await browser.newContext({ viewport: { width, height: 900 }, reducedMotion })
  const page = await context.newPage()
  const errors = []
  page.on('pageerror', e => errors.push(e.message))
  page.on('console', m => { if (m.type() === 'error') errors.push(m.text()) })
  page.on('request', r => {
    if (['xhr', 'fetch', 'eventsource', 'ping'].includes(r.resourceType()) || /\/api\//.test(r.url())) errors.push(r.url())
  })
  page.on('websocket', ws => errors.push(ws.url()))
  page.setDefaultTimeout(6000)
  const find = selector => page.locator(selector)
  const click = selector => find(selector).first().click()
  const nav = key => click('nav a[href="#/' + key + '"]')
  const coding = '[data-alias="coding"]'
  const send = async () => {
    await click('#send')
    await page.waitForFunction(() => !document.querySelector('#send').disabled)
  }
  try {
    await page.goto(base)
    await click('.intro .primary')
    await find(coding).waitFor()
    await page.evaluate(() => document.fonts.ready)
    await context.setOffline(true)
    await click('#power')
    assert.match(await find(coding).innerText(), /On fallback/)
    await send()
    assert.match(await find('#result').innerText(), /Qwen.*studio/)
    await click('#result a')
    await click('[aria-label^="Open the request"]')
    assert.match(await find('dialog').innerText(), /spark-01 was offline/)
    await page.keyboard.press('Escape')
    await click('button:text-is("Conversations")')
    await click('[aria-label^="Open the conversation"]')
    await find('dialog .turns').waitFor()
    await page.keyboard.press('Escape')
    await nav('usage')
    const total = async () => parseInt(await find('.figures dd').first().innerText())
    const before = await total()
    await send()
    assert.equal(await total(), before + 1)
    const download = page.waitForEvent('download')
    await click('a[download]')
    const csv = await readFile(await (await download).path(), 'utf8')
    assert.match(csv.split('\n')[1], /"coding","Qwen.*"studio"/)
    await nav('')
    await click('#power')
    await click(coding + ' .swap')
    await click('[role="option"]:has-text("Mistral")')
    await send()
    assert.match(await find('#result').innerText(), /Mistral.*tower/)
    await nav('try')
    await click('.chips button:text-is("Reasoning")')
    await click('.asker [type=submit]')
    await find('.asker [type=submit]:has-text("Ask")').waitFor()
    assert.match(await find('main').innerText(), /5¢|0\.05/)
    await nav('limits')
    await click('button.cell:has-text("Tokens today, Codex")')
    await find('#tokens').fill('1')
    await click('dialog [type=submit]')
    await send()
    assert.match(await find('#result').innerText(), /limits/)
    await nav('tools')
    await click('.demo-cards .panel:nth-child(2) button')
    await page.waitForFunction(() => !document.querySelector('#send').disabled)
    assert.match(await find('#result').innerText(), /Claude Code.*Mistral/)
    await nav('machines')
    await click('.demo-cards .panel:nth-child(3) button')
    await nav('')
    assert.match(await find(coding).innerText(), /On fallback|Down/)
    assert.deepEqual(await page.evaluate(() => [localStorage.length, sessionStorage.length]), [0, 0])
    await context.setOffline(false)
    await Promise.all([page.waitForEvent('load'), click('#restart')])
    await find(coding).waitFor()
    assert.match(await find(coding + ' .swap').innerText(), /DeepSeek/)
    await click('.exit')
    await click('[data-model=Qwen]')
    await click('#disconnect')
    await click('#run-example')
    await find('#example-result small').waitFor()
    assert.match(await find('#example-result').innerText(), /DeepSeek on spark-01/)
    await click('#open-route')
    await find(coding).waitFor()
    assert.match(await find(coding).innerText(), /On fallback/)
    assert.match(await find(coding + ' .swap').innerText(), /Qwen/)
    assert.deepEqual(errors, [])
    console.log('Passed browser demo at ' + width + 'px with motion ' + reducedMotion)
  } catch (e) {
    console.error(page.url(), errors, (await find('body').innerText()).slice(0, 550))
    throw e
  } finally { await context.close() }
}

try {
  await check(1366, 'no-preference')
  await check(390, 'reduce')
} finally { await browser.close() }
