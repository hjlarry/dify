import assert from 'node:assert/strict'
import { api, web, withBrowser } from './client.mjs'
import { preference } from './workspace-version.mjs'

// spec: workspace-engine-selection/preserve-external-agents-across-a-switch
// No agent is contacted. An existing test asset adds overview and monitoring coverage.
await withBrowser(async ({ p, tenant, call }) => {
  const initial = await call('GET', preference)
  const select = engine => call('PUT', preference, { workspace_id: tenant, engine })
  const get = path => p.waitForResponse((response) => {
    const u = new URL(response.url())
    return u.origin === api && response.request().method() === 'GET' && u.pathname === '/console/api/' + path
  })
  let asset
  try {
    for (const engine of ['go', 'python', 'go']) {
      await select(engine)
      const [features, caps, list] = await Promise.all([
        get('features'),
        get('external-agents/capabilities'),
        get('external-agents'),
        p.goto(web + '/agents?agent_type=external'),
      ])
      for (const response of [features, caps, list]) {
        assert.equal(response.headers()['x-dify-engine'], engine)
        assert.equal(response.status(), 200)
      }
      assert.equal((await features.json()).enable_external_agents ?? true, true)
      const profile = await caps.json()
      assert.equal(profile.protocol, 'a2a-1.0.1')
      assert.equal(typeof profile.enabled, 'boolean')
      const tab = p.getByRole('tab', { name: /^External agents/i })
      await tab.waitFor()
      assert.equal(await tab.getAttribute('aria-selected'), 'true')
      await p.waitForLoadState('networkidle')
      const { items } = await list.json()
      assert.ok(Array.isArray(items))
      asset ??= items[0]?.id
      if (asset) {
        assert.ok(items.some(row => row.id === asset), 'Agent disappeared after engine switch')
        for (const page of ['overview', 'monitoring']) {
          const route = '/external-agent/' + asset + '/' + page
          const [response] = await Promise.all([
            get('external-agents/' + asset + (page === 'overview' ? '' : '/monitoring')),
            p.goto(web + route),
          ])
          assert.equal(response.headers()['x-dify-engine'], engine)
          assert.equal(response.status(), 200)
          await p.waitForLoadState('networkidle')
          assert.equal(new URL(p.url()).pathname, route)
          assert.doesNotMatch(await p.locator('body').innerText(), /Page not available|Something went wrong/)
        }
      }
      console.log(engine, asset ? 'roster, capabilities, overview and monitoring passed' : 'roster and capabilities passed')
    }
  }
  finally {
    await select(initial.engine)
  }
}, false, { gateway: true })
