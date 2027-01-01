import assert from 'node:assert/strict'
import { api, localContext, submit, web, withBrowser } from './client.mjs'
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
  const { token } = await call('POST', path + '/api-keys', {}, 201)
  const { site } = await call('GET', path)
  assert.ok(site.access_token)
  return { id: app.id, token, url: web + '/workflow/' + site.access_token }
}

async function prepareControl({ call, tenant }, control) {
  assert.notEqual(control, tenant, 'the control must be a different workspace')
  await call('POST', 'workspaces/switch', { tenant_id: control })
  try {
    const before = await call('GET', preference)
    assert.equal(before.workspace_id, control)
    // A settings tab opened before the account switched cannot update this workspace.
    const stale = await call('PUT', preference, {
      workspace_id: tenant, engine: before.engine === 'go' ? 'python' : 'go',
    }, 409)
    assert.equal(stale.code, 'workspace_changed')
    const { token } = await publishEcho(call)
    return { token, engine: before.engine }
  }
  finally {
    await call('POST', 'workspaces/switch', { tenant_id: tenant })
  }
}

async function runEcho(context, token, engine, output = 'echo') {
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
    assert.deepEqual(data.outputs, { [output]: query })
  }
  finally {
    await client.close()
  }
}

async function checkPublishedOutput({ p, button, context }, id, token) {
  const path = '/apps/' + id + '/workflows/'
  await p.goto(web + '/app/' + id + '/workflow')
  const output = p.locator('[data-schematic-node="end"]')
  await output.click()
  const name = p.getByPlaceholder('Variable name', { exact: true }).first()
  assert.equal(await name.inputValue(), 'echo')
  await submit(p, 'POST', path + 'draft', async () => {
    await name.fill('reply')
    await name.blur()
  })
  await p.reload()
  await output.click()
  await name.waitFor()
  assert.equal(await name.inputValue(), 'reply')
  await runEcho(context, token, 'go')

  await button('Publish').click()
  const dialog = p.getByRole('dialog')
  await submit(p, 'POST', path + 'publish', () =>
    dialog.getByRole('button', { name: 'Publish Update', exact: true }).click())
  await dialog.getByRole('button', { name: 'Published', exact: true }).waitFor()
  await p.keyboard.press('Escape')
  await runEcho(context, token, 'go', 'reply')
  await p.goto(web + '/apps?settings=workspace-version')
}

async function visit(page, url, engine) {
  const expected = 'visitor-' + Date.now()
  const [preflight] = await Promise.all([
    page.waitForResponse(r => r.url().startsWith(api + '/api/passport/status')),
    page.goto(url),
  ])
  assert.equal(preflight.status(), 200)
  assert.equal(preflight.headers()['x-dify-engine'], engine)
  await page.getByRole('textbox').fill(expected)
  const [run] = await Promise.all([
    page.waitForResponse(r => r.request().method() === 'POST' && r.url().startsWith(api + '/api/workflows/run')),
    page.getByRole('button', { name: 'Execute', exact: true }).click(),
  ])
  assert.equal(run.status(), 200)
  assert.equal(run.headers()['x-dify-engine'], engine)
  await page.getByRole('img', { name: 'Workflow Process succeeded' }).waitFor()
  await page.getByRole('paragraph').filter({ hasText: expected }).first().waitFor()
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
  const control = process.argv[2] ? await prepareControl(ui, process.argv[2]) : null
  const { id, token, url } = await publishEcho(call)
  let output = 'echo'
  const guest = await localContext(context.browser())
  const visitor = await guest.newPage()
  const errors = []
  visitor.on('pageerror', error => errors.push(error.message.slice(0, 180)))
  visitor.on('response', res => {
    const target = new URL(res.url())
    if (target.origin === api && res.status() >= 400)
      errors.push(target.pathname + ' ' + res.status())
  })
  const other = start.engine === 'python' ? 'go' : 'python'
  try {
    await visit(visitor, url, start.engine)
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
      await runEcho(context, token, engine, output)
      if (control)
        await runEcho(context, control.token, control.engine)
      await visit(visitor, url, engine)
      if (engine === 'go') {
        await checkPublishedOutput(ui, id, token)
        output = 'reply'
      }
      console.log('Workspace settings, authenticated profile, WebApp and Service API workflow', engine)
    }
    if (control)
      console.log('Independent control workspace API key stayed on', control.engine)
    assert.equal(logins, 0)
    assert.deepEqual(errors, [])
  }
  finally {
    await guest.close()
    if ((await call('GET', preference)).engine !== start.engine)
      await call('PUT', preference, { workspace_id: start.workspace_id, engine: start.engine })
  }
}, false, { gateway: true })
