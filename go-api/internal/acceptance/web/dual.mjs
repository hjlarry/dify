import assert from 'node:assert/strict'
import { api, web, withBrowser } from './client.mjs'
import { preference, switchTo } from './workspace-version.mjs'

// No console cookies are sent to the Service API.
async function publishEcho(call) {
  const app = await call('POST', 'apps', { name: 'Workspace rollout ' + Date.now(), mode: 'workflow' }, 201)
  const path = 'apps/' + app.id
  const graph = {
    nodes: [
      {
        id: 'start', type: 'custom', position: { x: 0, y: 0 },
        data: {
          title: 'User Input', type: 'start',
          variables: [{ variable: 'query', label: 'Query', type: 'text-input', required: true, max_length: 128 }],
        },
      },
      {
        id: 'end', type: 'custom', position: { x: 320, y: 0 },
        data: { title: 'Output', type: 'end', outputs: [{ variable: 'echo', value_selector: ['start', 'query'], value_type: 'string' }] },
      },
    ],
    edges: [{ id: 'echo', source: 'start', sourceHandle: 'source', target: 'end', targetHandle: 'target', type: 'custom' }],
  }
  await call('POST', path + '/workflows/draft', { graph, features: {} })
  await call('POST', path + '/workflows/publish', {})
  return call('POST', path + '/api-keys', {}, 201)
}

async function runEcho(context, token, engine) {
  const client = await context.browser().newContext()
  try {
    const query = 'echo-' + Date.now()
    const res = await client.request.post(api + '/v1/workflows/run', {
      headers: { Authorization: 'Bearer ' + token },
      data: { inputs: { query }, response_mode: 'blocking', user: 'dual-acceptance' },
      timeout: 45000,
    })
    assert.equal(res.headers()['x-dify-engine'], engine)
    assert.equal(res.status(), 200)
    const { data } = await res.json()
    assert.equal(data.status, 'succeeded')
    assert.equal(data.outputs.echo, query)
  }
  finally {
    await client.close()
  }
}

await withBrowser(async (ui) => {
  const { p, call, context } = ui
  let logins = 0
  p.on('request', r => {
    if (r.url() === api + '/console/api/login' && r.method() === 'POST')
      logins++
  })
  const account = await call('GET', 'account/profile')
  const start = await call('GET', preference)
  const { token } = await publishEcho(call)
  const other = start.engine === 'python' ? 'go' : 'python'
  try {
    await p.goto(web + '/apps?settings=workspace-version')
    for (const engine of [other, start.engine]) {
      await switchTo(ui, engine)
      const csrf = (await context.cookies(api)).find(c => c.name === 'csrf_token')
      const profile = await context.request.get(api + '/console/api/account/profile', {
        headers: { 'X-CSRF-Token': csrf?.value ?? '', Origin: web },
      })
      assert.equal(profile.status(), 200)
      assert.equal(profile.headers()['x-dify-engine'], engine)
      assert.equal((await profile.json()).id, account.id)
      await runEcho(context, token, engine)
      console.log('Workspace settings, authenticated profile and Service API workflow', engine)
    }
    assert.equal(logins, 0)
  }
  finally {
    if ((await call('GET', preference)).engine !== start.engine)
      await call('PUT', preference, { workspace_id: start.workspace_id, engine: start.engine })
  }
}, false, { gateway: true })
