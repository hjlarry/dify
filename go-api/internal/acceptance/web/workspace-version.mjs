import assert from 'node:assert/strict'
import { api } from './client.mjs'

export const preference = 'workspaces/current/engine-preference'

// spec: workspace-engine-selection/a-manager-switches-with-pending-approvals
export async function switchTo({ p, tenant, call }, engine) {
  const control = p.getByRole('switch', { name: 'Use the new version' })
  await control.waitFor()
  assert.equal(await control.isChecked(), engine === 'python')
  await control.click()
  const [features, saved] = await Promise.all([
    p.waitForResponse(r => r.request().method() === 'GET'
      && r.url().startsWith(api + '/console/api/features')
      && r.headers()['x-dify-engine'] === engine),
    p.waitForResponse(r => r.request().method() === 'PUT' && r.url().endsWith('/' + preference)),
    p.waitForEvent('domcontentloaded'),
    p.getByRole('button', { name: 'Save and reload' }).click(),
  ])
  assert.equal(saved.status(), 200)
  assert.deepEqual(saved.request().postDataJSON(), { workspace_id: tenant, engine })
  assert.equal(features.status(), 200)
  assert.equal((await call('GET', preference)).engine, engine)
  const flags = await call('GET', 'features')
  assert.equal(flags.enable_workflow_v2_studio ?? false, engine === 'go')
  await control.waitFor()
  assert.equal(await control.isChecked(), engine === 'go')
}
