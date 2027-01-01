// Drive the existing web/ build against a disposable loopback deployment.
// Only the fixture account is used. Requests to third parties are blocked.
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { setTimeout as delay } from 'node:timers/promises'

const require = createRequire(new URL('../../../../web/package.json', import.meta.url))
const { chromium } = require('playwright')
const email = 'owner@example.com'
const password = 'Dify2026Test!'
const origin = (value, port) => {
  const u = new URL(value || 'http://127.0.0.1:' + port)
  assert(u.protocol === 'http:' && u.hostname === '127.0.0.1' && !u.username && !u.password)
  return u.origin
}

export const api = origin(process.env.DIFY_ACCEPTANCE_API, 55991)
export const web = origin(process.env.DIFY_ACCEPTANCE_WEB, 55992)
export const modelServer = origin(process.env.DIFY_ACCEPTANCE_OLLAMA, 55996)
export const current = 'workspaces/current/'

export async function until(label, fn, timeout = 30_000) {
  const deadline = Date.now() + timeout
  do {
    const result = await fn()
    if (result)
      return result
    await delay(250)
  } while (Date.now() < deadline)
  throw new Error('Timed out waiting for ' + label)
}

export async function submit(page, method, suffix, act, status = 200) {
  const [res] = await Promise.all([
    page.waitForResponse(r => r.request().method() === method && new URL(r.url()).pathname.endsWith(suffix), { timeout: 45_000 }),
    act(),
  ])
  assert.equal(res.status(), status, method + ' ' + suffix + ' returned ' + res.status())
  return status === 204 ? null : res.json()
}

export async function localContext(browser) {
  const context = await browser.newContext({ locale: 'en-US', viewport: { width: 1440, height: 1000 } })
  await context.route('**/*', (route) => {
    const target = new URL(route.request().url())
    if ([api, web].includes(target.origin) || ['data:', 'blob:'].includes(target.protocol))
      return route.continue()
    return route.abort()
  })
  context.setDefaultTimeout(15_000)
  return context
}

export async function withBrowser(fn, install = false, { gateway = false } = {}) {
  const browser = await chromium.launch({ headless: true, args: ['--no-proxy-server', '--disable-background-networking'] })
  try {
    const context = await localContext(browser)
    const p = await context.newPage()
    const errors = []
    const missingDraft = new Set()
    const expected = []
    let conflict
    let authenticated = false
    p.on('pageerror', err => errors.push(err.message.slice(0, 180)))
    p.on('response', (res) => {
      const u = new URL(res.url())
      if (!authenticated || u.origin !== api || res.status() < 400)
        return
      // A brand new workflow has no draft until Web initializes one.
      const match = u.pathname.match(/^\/console\/api\/apps\/([a-f0-9-]+)\/workflows\/draft$/)
      if (match && res.request().method() === 'GET' && res.status() === 404 && !missingDraft.has(match[1])) {
        missingDraft.add(match[1])
        expected.push([res.json().then(body => body.code, () => 'unreadable'), 'draft_workflow_not_exist'])
        return
      }
      if (match && match[1] === conflict && res.request().method() === 'POST' && res.status() === 409) {
        conflict = undefined
        expected.push([res.json().then(body => body.code, () => 'unreadable'), 'draft_workflow_not_sync'])
        return
      }
      errors.push(res.request().method() + ' ' + u.pathname + ' ' + res.status())
    })
    const call = async (method, path, data, status = 200, multipart) => {
      const csrf = (await context.cookies(api)).find(c => c.name === 'csrf_token')
      const res = await context.request.fetch(api + '/console/api/' + path, {
        method, headers: { 'X-CSRF-Token': csrf?.value ?? '', Origin: web },
        data, multipart, maxRedirects: 0, timeout: 45_000,
      })
      assert.equal(res.status(), status, method + ' ' + path + ' returned ' + res.status())
      return status === 204 ? null : res.json()
    }
    const text = name => p.getByText(name, { exact: true })
    const button = name => p.getByRole('button', { name, exact: typeof name === 'string' })
    const input = name => p.locator('input[name="' + name + '"]')
    if (gateway) {
      const setup = await context.request.get(api + '/console/api/setup', { maxRedirects: 0 })
      assert.equal(setup.headers()['x-dify-engine'], 'python')
    }
    else {
      const health = await context.request.get(api + '/health', { maxRedirects: 0 })
      assert.equal((await health.json()).pid, 'go-api')
    }
    assert.equal((await call('GET', 'setup')).step, install ? 'not_started' : 'finished')
    if (install) {
      await p.goto(web + '/install')
      await input('email').fill(email)
      await input('name').fill('Workspace Owner')
      await input('password').fill(password)
      // The original installer immediately signs the owner in. Subscribe
      // before setup so even a fast login cannot race the next navigation.
      const login = await submit(p, 'POST', '/login', () =>
        submit(p, 'POST', '/setup', () => button('Set up').click(), 201))
      assert.equal(login.result, 'success')
    }
    else {
      await p.goto(web + '/signin')
      await input('email').fill(email)
      await input('password').fill(password)
      await submit(p, 'POST', '/login', () => button('Sign in').click())
    }
    await text('Open workspace menu').first().waitFor({ state: 'attached' })
    authenticated = true
    const { workspaces } = await call('GET', 'workspaces')
    const active = workspaces.find(w => w.current)
    assert.ok(active?.id, 'missing current workspace')
    await call('POST', 'workspaces/switch', { tenant_id: active.id })
    const expectDraftConflict = (appId) => { conflict = appId }
    const result = await fn({ p, context, call, text, button, input, tenant: active.id, expectDraftConflict })
    assert.equal(conflict, undefined, 'missing expected draft conflict')
    for (const [response, code] of expected)
      assert.equal(await response, code)
    assert.deepEqual(errors, [], 'Web client errors: ' + errors.join(', '))
    return result
  }
  finally {
    await browser.close()
  }
}
