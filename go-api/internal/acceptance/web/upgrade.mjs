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
  return { ...run, dataset: seed.dataset, documents: 2 }
})
console.log(JSON.stringify(result))
