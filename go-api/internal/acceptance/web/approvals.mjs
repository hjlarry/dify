import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { api, localContext, until, web, withBrowser } from './client.mjs'
import { preference, switchTo } from './workspace-version.mjs'

// spec: workspace-engine-selection/a-manager-switches-with-pending-approvals
async function checkApproval({ p, call }, client, token, engine) {
  const user = 'review-' + engine
  async function request(path, data) {
    const res = await client.request.fetch(api + '/v1/' + path, {
      method: data ? 'POST' : 'GET',
      headers: { Authorization: 'Bearer ' + token },
      data, maxRedirects: 0, timeout: 45000,
    })
    assert.equal(res.status(), 200, engine + ' ' + path.split('/')[0] + ' returned ' + res.status())
    assert.equal(res.headers()['x-dify-engine'], engine)
    return res.json()
  }
  const before = (await call('GET', preference)).pending_approvals
  const run = await request('workflows/run', { inputs: {}, response_mode: 'blocking', user })
  assert.equal(run.data.status, 'paused')
  const [reason] = run.data.reasons
  assert.equal(reason.form_version, '1')
  assert.ok(reason.form_token)

  // The manager opens the settings, sees the new waiting run and cancels.
  await p.goto(web + '/apps?settings=workspace-version')
  const warning = p.getByRole('status').filter({ hasText: 'Pending approvals (' + (before + 1) + ')' })
  await warning.waitFor()
  await p.getByRole('switch', { name: 'Use the new version' }).click()
  const save = p.getByRole('button', { name: 'Save and reload' })
  await save.waitFor()
  await warning.waitFor()
  await p.getByRole('button', { name: 'Cancel', exact: true }).click()
  await save.waitFor({ state: 'hidden' })
  assert.equal((await call('GET', preference)).engine, engine)

  // Finish the run on the runtime that paused it before selecting the next one.
  const form = 'form/human_input/' + encodeURIComponent(reason.form_token)
  assert.equal((await request(form)).form_content, 'Proceed?')
  await request(form, { action: 'approve', inputs: {}, user })
  const finished = await until('resumed workflow', async () => {
    const result = await request('workflows/run/' + run.workflow_run_id)
    return ['running', 'paused'].includes(result.status) ? null : result
  })
  assert.equal(finished.status, 'succeeded')
  assert.deepEqual(finished.outputs, { answer: 'approve' })
  assert.equal((await call('GET', preference)).pending_approvals, before)
  await p.reload()
  await p.getByRole('switch', { name: 'Use the new version' }).waitFor()
  assert.equal(await warning.count(), 0)
  console.log('Pending approval, cancelled switch and resumed workflow', engine)
}

await withBrowser(async (ui) => {
  const { call, context } = ui
  const start = await call('GET', preference)
  const client = await localContext(context.browser())
  try {
    if (start.engine !== 'python')
      await call('PUT', preference, { workspace_id: ui.tenant, engine: 'python' })
    const app = await call('POST', 'apps', { name: 'Review before switching ' + Date.now(), mode: 'workflow' }, 201)
    const path = 'apps/' + app.id
    const definition = new URL('../../../migrations/reference/approval.json', import.meta.url)
    await call('POST', path + '/workflows/draft', JSON.parse(await readFile(definition, 'utf8')))
    await call('POST', path + '/workflows/publish', {})
    const { token } = await call('POST', path + '/api-keys', {}, 201)
    await checkApproval(ui, client, token, 'python')
    await switchTo(ui, 'go')
    await checkApproval(ui, client, token, 'go')
  }
  finally {
    await client.close()
    if ((await call('GET', preference)).engine !== start.engine)
      await call('PUT', preference, { workspace_id: ui.tenant, engine: start.engine })
  }
}, false, { gateway: true })
