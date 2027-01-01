import assert from 'node:assert/strict'
import { api, web, submit, until, withBrowser } from './client.mjs'
import { preference } from './workspace-version.mjs'

const gateway = process.argv[3] === '--dual'
const technique = process.argv[2]
assert.ok(['economy', 'high_quality'].includes(technique), 'choose economy or high_quality')
const vector = technique === 'high_quality'
const name = 'Guide-' + Date.now() + '.txt'
const original = 'The penguin colony is by the fjord.'
const edited = 'The walrus expedition starts at the harbor.'

async function upload({ p, button, text }) {
  await p.goto(web + '/datasets/create')
  const [picker] = await Promise.all([p.waitForEvent('filechooser'), button('Browse').click()])
  await submit(p, 'POST', '/files/upload', () => picker.setFiles({
    name, mimeType: 'text/plain', buffer: Buffer.from(original),
  }), 201)
  await button('Next').click()
  if (vector)
    await text('dify-local-embed').first().waitFor()
  else
    await text('Economical').first().click()
  await submit(p, 'POST', '/datasets/indexing-estimate', () => button('Preview Chunk').click())
  await text(original).first().waitFor()
  const created = await submit(p, 'POST', '/datasets/init', () => button('Save & Process').click())
  assert.equal(created.dataset.indexing_technique, technique)
  assert.equal(created.documents.length, 1)
  const dataset = created.dataset.id
  const document = created.documents[0].id
  await text('Go to document').last().click()
  await p.waitForURL('**/datasets/' + dataset + '/documents*')
  const row = p.getByRole('row').filter({ hasText: name })
  await row.getByText('Available', { exact: true }).waitFor({ timeout: 60_000 })
  await row.getByText(name, { exact: true }).click()
  await p.waitForURL('**/documents/' + document + '*')
  await text(original).first().waitFor()
  assert.equal(await text(/^(edited)$/i).count(), 0)
  return { dataset, document }
}

async function publish(call, dataset) {
  const app = await call('POST', 'apps', { name: 'Citations ' + name, mode: 'workflow' }, 201)
  const path = 'apps/' + app.id
  const graph = {
    nodes: [
      {
        id: 'start',
        data: {
          title: 'User Input', type: 'start',
          variables: [{ variable: 'query', label: 'Query', type: 'text-input', required: true, max_length: 128 }],
        },
      },
      {
        id: 'kb',
        data: {
          title: 'Knowledge Retrieval', type: 'knowledge-retrieval', dataset_ids: [dataset], retrieval_mode: 'multiple',
          query_variable_selector: ['start', 'query'],
          multiple_retrieval_config: { top_k: 2, reranking_enable: false, score_threshold: vector ? 0.1 : 0 },
        },
      },
      { id: 'end', data: { title: 'Output', type: 'end', outputs: [{ variable: 'sources', value_selector: ['kb', 'result'], value_type: 'array[object]' }] } },
    ],
    edges: [{ source: 'start', target: 'kb' }, { source: 'kb', target: 'end' }],
  }
  await call('POST', path + '/workflows/draft', { graph, features: {} })
  await call('POST', path + '/workflows/publish', {})
  const key = await call('POST', path + '/api-keys', {}, 201)
  return { app: app.id, token: key.token }
}

async function edit({ p, text, button }, segment) {
  await p.locator('[aria-label="Chunk-01 Chunk Detail"]').first().click()
  await p.getByLabel('Add content here', { exact: true }).fill(edited)
  if (!vector) {
    // Economy submits explicit keyword tags even when the text changes.
    const tags = p.getByPlaceholder('Add keyword', { exact: true })
    await tags.fill('walrus')
    await tags.press('Enter')
    for (const tag of ['penguin', 'colony', 'fjord'])
      await button('Remove ' + tag).click()
  }
  await submit(p, 'PATCH', '/segments/' + segment, () => button(/^Save/).last().click())
  await text(edited).first().waitFor()
  await text(/^edited$/i).first().waitFor()
}

async function remove({ p, text, button }, dataset) {
  await p.goto(web + '/datasets/' + dataset + '/documents')
  const row = p.getByRole('row').filter({ hasText: name })
  await row.getByRole('button', { name: 'More', exact: true }).click()
  await text('Delete').last().click()
  await submit(p, 'DELETE', '/documents', () => button("I'm sure").last().click(), 204)
  await row.waitFor({ state: 'detached' })
}

const result = await withBrowser(async (ui) => {
  const { context, call } = ui
  let engine = 'go'
  async function select(version) {
    const state = await call('PUT', preference, { workspace_id: ui.tenant, engine: version })
    assert.equal(state.engine, version)
    engine = version
  }
  async function checkClassic(check) {
    if (!gateway) return
    try {
      await select('python')
      await check()
    }
    finally {
      await select('go')
    }
  }
  if (gateway) {
    const start = await call('GET', preference)
    assert.equal(start.engine, 'go')
    assert.equal(start.source, 'preference')
  }
  const { dataset, document } = await upload(ui)
  const { token, app } = await publish(call, dataset)
  const key = await call('POST', 'datasets/api-keys', { dataset_ids: [dataset] })
  const session = await context.browser().newContext()
  async function post(path, bearer, data) {
    const response = await session.request.post(api + '/v1/' + path, {
      headers: { Authorization: 'Bearer ' + bearer }, data, timeout: 45_000, maxRedirects: 0,
    })
    if (gateway)
      assert.equal(response.headers()['x-dify-engine'], engine, path)
    assert.equal(response.status(), 200, path + ' returned ' + response.status())
    return response.json()
  }
  async function lookup(query) {
    const retrieval_model = { search_method: 'semantic_search', top_k: 2, reranking_enable: false, score_threshold_enabled: vector, score_threshold: 0.1 }
    const result = await post('datasets/' + dataset + '/retrieve', key.token, { query, retrieval_model })
    return result.records
  }
  async function sources(query) {
    const result = await post('workflows/run', token, { inputs: { query }, user: 'kb-reader', response_mode: 'blocking' })
    assert.equal(result.data.status, 'succeeded', result.data.error)
    return result.data.outputs.sources
  }
  async function verify(query, content) {
    const segment = await until('document indexed', async () => {
      const records = await lookup(query)
      if (!records.length)
        return false
      assert.equal(records.length, 1)
      return records[0].segment.content === content && records[0].segment
    })
    assert.equal(segment.document.id, document)
    const citations = await sources(query)
    assert.equal(citations.length, 1)
    const citation = citations[0]
    assert.equal(citation.content, content)
    assert.equal(citation.title, name)
    assert.equal(citation.metadata.document_id, document)
    assert.equal(citation.metadata.dataset_id, dataset)
    assert.equal(citation.metadata.segment_id, segment.id)
    assert.equal(citation.metadata.retriever_from, 'workflow')
    return segment.id
  }
  async function absent(query) {
    assert.deepEqual(await lookup(query), [])
    assert.deepEqual(await sources(query), [])
  }
  try {
    const id = await verify('penguin', original)
    await checkClassic(async () => assert.equal(await verify('penguin', original), id))
    await edit(ui, id)
    const checkEdit = async () => {
      assert.equal(await verify('walrus', edited), id)
      await absent('penguin')
    }
    await checkEdit()
    await checkClassic(checkEdit)
    await remove(ui, dataset)
    await absent('walrus')
    await checkClassic(() => absent('walrus'))
    return { technique, app, dataset, document, segment: id, deleted: true }
  }
  finally {
    await session.close()
    await call('DELETE', 'datasets/api-keys/' + key.id, undefined, 204)
  }
}, false, { gateway })
console.log(JSON.stringify(result))
