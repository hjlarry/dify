// Run with the manifest emitted by migrations/reference/seed_upgrade.py.
import assert from 'node:assert/strict'
import { readFile, stat } from 'node:fs/promises'
import { api, web, withBrowser, until } from './client.mjs'
import { verifyWorkflow } from './workflow.mjs'

const file = process.argv[2]
assert.ok(file && ((await stat(file)).mode & 0o077) === 0, 'expected a private fixture manifest')
const seed = JSON.parse(await readFile(file, 'utf8'))
for (const k of ['tenant', 'app', 'dataset', 'completed', 'pending', 'originalSegment'])
  assert.match(seed[k], /^[0-9a-f-]{36}$/)
assert.ok(seed.appKey?.startsWith('app-') && seed.datasetKey?.startsWith('dataset-'), 'missing test credentials')

const restarted = process.argv[3] === '--after-restart'
assert.ok(process.argv.length === 3 || (restarted && process.argv.length === 4), 'unexpected upgrade options')

async function verifyApproval(request) {
  const { run, task, workflow, token } = seed.pause
  const user = 'upgrade-reviewer'
  const options = { headers: { Authorization: 'Bearer ' + seed.appKey }, maxRedirects: 0 }
  const form = api + '/v1/form/human_input/' + encodeURIComponent(token)
  const answer = { ...options, data: { action: 'approve', inputs: {}, user } }
  const detail = async () => {
    const res = await request.get(api + '/v1/workflows/run/' + run, options)
    assert.equal(res.status(), 200)
    const data = await res.json()
    assert.equal(data.id, run)
    assert.equal(data.workflow_id, workflow)
    return data
  }
  if (!restarted) {
    assert.equal((await detail()).status, 'paused')
    const stream = await request.get(api + '/v1/workflow/' + run + '/events?include_state_snapshot=true&user=' + user, options)
    assert.equal(stream.status(), 200)
    const events = (await stream.text()).split('\n').filter(line => line.startsWith('data: {')).map(line => JSON.parse(line.slice(6)))
    assert.equal(events.at(-1)?.event, 'workflow_paused')
    assert.ok(events.every(e => e.task_id === task && e.workflow_run_id === run))
    const pending = events.filter(e => e.event === 'human_input_required')
    assert.ok(pending.length === 1 && pending[0].data.form_token === token, 'original approval form changed')
    const original = await request.get(form, options)
    assert.equal(original.status(), 200)
    assert.equal((await original.json()).form_content, 'Proceed?')
    assert.equal((await request.post(form, answer)).status(), 200)
  }

  const duplicate = await request.post(form, answer)
  assert.equal(duplicate.status(), 412)
  assert.equal((await duplicate.json()).code, 'human_input_form_submitted')
  const result = await until('resumed workflow', async () => {
    const data = await detail()
    return ['running', 'paused'].includes(data.status) ? null : data
  })
  assert.equal(result.status, 'succeeded')
  assert.deepEqual(result.outputs, { answer: 'approve' })
  assert.equal(result.total_tokens, 0)
}

const result = await withBrowser(async (ui) => {
  const { call, context, p, tenant } = ui
  assert.equal(tenant, seed.tenant)
  const run = await verifyWorkflow(ui, seed.app, seed.appKey)
  const path = 'datasets/' + seed.dataset + '/documents'
  await until('pending document', async () => {
    const docs = await call('GET', path)
    assert.equal(docs.data.length, 2)
    return [seed.completed, seed.pending].every(id => docs.data.some(d => d.id === id && d.display_status === 'available'))
  })
  await p.goto(web + '/' + path)
  const request = await context.browser().newContext()
  try {
    await verifyApproval(request.request)
    for (const [query, name, id] of [['penguin', 'Cutover document', seed.completed], ['walrus', 'Pending import', seed.pending]]) {
      const row = p.getByRole('row').filter({ hasText: name })
      await row.waitFor()
      assert.match(await row.innerText(), /Available/)
      const res = await request.request.post(api + '/v1/datasets/' + seed.dataset + '/retrieve', {
        headers: { Authorization: 'Bearer ' + seed.datasetKey }, data: { query }, maxRedirects: 0,
      })
      assert.equal(res.status(), 200)
      const { records } = await res.json()
      assert.equal(records.length, 1)
      const { segment } = records[0]
      assert.ok(segment.content.includes(query))
      assert.equal(segment.document.id, id)
      assert.equal(segment.document.name, name)
      if (id === seed.completed)
        assert.equal(segment.id, seed.originalSegment)
    }
  }
  finally {
    await request.close()
  }
  return { ...run, approval: seed.pause.run, dataset: seed.dataset, documents: 2 }
})
console.log(JSON.stringify(result))
