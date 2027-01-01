import assert from 'node:assert/strict'
import { api, web, withBrowser } from './client.mjs'

// spec: workspace-engine-selection/open-a-workspace-without-retired-features
await withBrowser(async ({ p, call, tenant, text }) => {
  const setting = 'workspaces/current/engine-preference'
  const initial = await call('GET', setting)
  const switchTo = engine => call('PUT', setting, { workspace_id: tenant, engine })
  const unavailable = []
  const providers = new Set()
  const inspect = r => {
    const { pathname, searchParams } = new URL(r.url())
    if (pathname.endsWith('/trace-config'))
      providers.add(searchParams.get('tracing_provider'))
    if (/^\/console\/api\/.*\b(installed-apps|trial-apps|external-agents|snippets|annotations|annotation-setting|api-based-extension)\b/.test(pathname))
      unavailable.push(pathname)
  }
  const visit = async (path, engine, destination = path) => {
    const [features] = await Promise.all([
      p.waitForResponse(r => r.url() === api + '/console/api/features' && r.request().method() === 'GET'),
      p.goto(web + path),
    ])
    assert.equal(features.headers()['x-dify-engine'], engine)
    await p.waitForURL(u => u.pathname === destination)
    const appPage = destination.startsWith('/app/')
    await text(appPage ? 'Orchestrate' : 'Open workspace menu').first().waitFor({ state: 'attached' })
    // Allow late list and panel prefetches to reach the network monitor.
    await p.waitForLoadState('networkidle')
    const body = await p.locator('body').innerText()
    assert.doesNotMatch(body, /Page not available|Something went wrong/, path)
    if (engine === 'go')
      assert.doesNotMatch(body, /^(Published apps|Snippets|Annotations|Custom Endpoint)$/m, path)
  }

  try {
    await switchTo('python')
    const archived = await call('POST', 'apps', { name: 'Classic text ' + Date.now(), mode: 'completion' }, 201)
    const config = '/app/' + archived.id + '/configuration'
    await switchTo('go')
    const app = await call('POST', 'apps', { name: 'Workspace guards ' + Date.now(), mode: 'chat' }, 201)
    const path = '/app/' + app.id
    p.on('request', inspect)
    for (const route of ['/', '/apps', '/datasets', '/integrations/custom-endpoint', path + '/configuration', path + '/logs', path + '/access-point', path + '/overview'])
      await visit(route, 'go')
    for (const link of ['/published-apps', '/installed/retired', '/snippets', '/snippets/retired/orchestrate', '/external-agent/retired/overview'])
      await visit(link, 'go', '/apps')
    await visit(path + '/annotations', 'go', path + '/logs')
    await visit(config, 'go')
    const publish = p.getByRole('button', { name: 'Publish', exact: true })
    assert.ok(await publish.isDisabled())
    assert.equal(await p.locator('[contenteditable=true]:visible').count(), 0)
    assert.deepEqual(unavailable, [])
    assert.deepEqual([...providers].sort(), ['langfuse', 'langsmith'])
    p.off('request', inspect)
    await switchTo('python')
    await visit(config, 'python')
    assert.ok(await publish.isEnabled())
    await p.locator('[contenteditable=true]:visible').first().waitFor()
    for (const [route, label] of [
      ['/apps', 'Snippets'],
      ['/published-apps', 'Published apps'],
      ['/snippets', 'Snippets'],
      ['/integrations/custom-endpoint', 'Custom Endpoint'],
      [path + '/annotations', 'Annotations'],
    ]) {
      await visit(route, 'python')
      await text(label).filter({ visible: true }).first().waitFor()
    }
    console.log('Retired features hidden on Go, shared app and classic entries available on Python')
  }
  finally {
    await switchTo(initial.engine)
  }
}, false, { gateway: true })
