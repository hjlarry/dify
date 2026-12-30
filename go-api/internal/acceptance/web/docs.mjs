// Launch only against the ephemeral Go process owned by TestSwaggerUI.
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'

const require = createRequire(new URL('../../../../web/package.json', import.meta.url))
const { chromium } = require('playwright')
const origin = new URL(process.argv[2])
assert.equal(origin.hostname, '127.0.0.1')
const browser = await chromium.launch({ headless: true, args: ['--no-proxy-server', '--disable-background-networking'] })
try {
  const page = await browser.newPage()
  const errors = []
  page.on('pageerror', error => errors.push(error.message))
  await page.route('**/*', route => new URL(route.request().url()).origin === origin.origin ? route.continue() : route.abort())
  for (const prefix of ['/api', '/files', '/mcp', '/inner/api', '/v1', '/console/api', '/openapi/v1', '/fastopenapi']) {
    const url = prefix + (prefix === '/fastopenapi' ? '/docs' : '/swagger-ui.html')
    const spec = page.waitForResponse(response => response.url() === origin.origin + prefix + '/openapi.json')
    await page.goto(origin.origin + url)
    const doc = await (await spec).json()
    const operations = Object.entries(doc.paths).flatMap(([path, item]) =>
      Object.keys(item).filter(k => k !== 'parameters').map(method => method.toUpperCase() + ' ' + path))
    await page.locator('.opblock-tag').first().waitFor({ timeout: 5000 }).catch(async (error) => {
      console.error(prefix, (await page.locator('body').innerText()).slice(0, 260), errors.slice(0, 3))
      throw error
    })
    for (const tag of await page.locator('.opblock-tag').all())
      await tag.click()
    await page.locator('.opblock').first().waitFor({ timeout: 5000 })
    // A single chat operation can appear under both Chatflows and Chats.
    const displayed = await page.locator('.opblock').evaluateAll(blocks => blocks.map(block =>
      block.querySelector('.opblock-summary-method').textContent.trim().toUpperCase()
      + ' ' + block.querySelector('[data-path]').getAttribute('data-path')))
    assert.deepEqual(new Set(displayed), new Set(operations), prefix)
    await page.locator('.opblock-summary-control').first().click()
    await page.locator('.opblock-body').first().waitFor()
    console.log(prefix, operations.length)
  }
  assert.deepEqual(errors, [])
}
finally {
  await browser.close()
}
