import assert from 'node:assert/strict'
import { api, web, submit, until } from './client.mjs'

export async function createWorkflow({ p, call, text, button, input }, { compact = false } = {}) {
  await text('Studio').first().click()
  const blank = text('Create from Blank').first()
  const create = button('Create').first()
  await blank.or(create).first().waitFor()
  if (!await blank.isVisible())
    await create.click()
  await blank.click()
  await text('Agentic flow for intelligent automations').last().click()
  await input('name').fill('Go workflow')
  const app = await submit(p, 'POST', '/apps', () => button(/^Create/).last().click(), 201)
  const id = app.id
  assert.ok(id)
  await p.waitForURL('**/app/' + id + '/workflow*')
  await text('User Input').last().click()
  // Selecting the entry node can open the block selector immediately.
  if (!compact)
    await text('Select Next Step').last().click()
  await text('LLM').last().click()
  const prompt = p.locator('[contenteditable=true]:visible').last()
  await prompt.click()
  await p.keyboard.insertText('Reply with hello world.')
  await text('Select Next Step').last().click()
  await text('Output').last().click()
  await button('Add output variable').click()
  await p.getByPlaceholder('Variable name', { exact: true }).first().fill('answer')
  await text('Set variable').last().click()
  await p.getByPlaceholder('Search variable', { exact: true }).waitFor()
  await text('text').last().click()

  const path = 'apps/' + id
  await until('auto-saved graph', async () => {
    const draft = await call('GET', path + '/workflows/draft')
    const nodes = draft.graph.nodes.map(n => n.data)
    const llm = nodes.find(n => n.type === 'llm')
    const end = nodes.find(n => n.type === 'end')
    return nodes.length === 3 && llm?.model?.name === 'dify-local-chat'
      && llm.prompt_template.some(m => m.text === 'Reply with hello world.')
      && end?.outputs?.[0]?.variable === 'answer' && end.outputs[0].value_selector?.[1] === 'text'
  })
  await p.reload()
  if (compact)
    await p.locator('[data-schematic-node]').filter({ hasText: 'LLM' }).first().waitFor()
  else
    await p.locator('.react-flow__node').filter({ hasText: 'dify-local-chat' }).first().waitFor()
  await text('Publish').last().click()
  await text('Not published yet').first().waitFor()
  await submit(p, 'POST', '/workflows/publish', () => text('Publish').last().click())
  await text('Action succeeded').first().waitFor()
  await p.keyboard.press('Escape')
  await text('Access Point').first().click()
  await button(/API Key/).first().click()
  const key = await submit(p, 'POST', '/api-keys', () => button(/Create new Secret key/i).last().click(), 201)
  assert.ok(key.token?.startsWith('app-'))
  return id
}

export async function verifyWorkflow({ p, context, call, text }, id, originalKey) {
  assert.match(id, /^[0-9a-f-]{36}$/)
  const path = 'apps/' + id
  const app = await call('GET', path)
  assert.equal(app.mode, 'workflow')
  const { data } = await call('GET', path + '/api-keys')
  assert.equal(data.length, 1)
  if (originalKey !== undefined)
    assert.ok(originalKey && data[0].token === originalKey, 'the original application key changed')
  const user = 'acceptance-' + Date.now()
  const request = await context.browser().newContext()
  try {
    const res = await request.request.post(api + '/v1/workflows/run', {
      headers: { Authorization: 'Bearer ' + data[0].token }, maxRedirects: 0,
      data: { inputs: {}, response_mode: 'streaming', user }, timeout: 45_000,
    })
    assert.equal(res.status(), 200)
    assert.match(res.headers()['content-type'], /^text\/event-stream/)
    assert.equal(res.headers()['cache-control'], 'no-cache')
    const events = (await res.text()).split('\n').filter(line => line.startsWith('data: {')).map(line => JSON.parse(line.slice(6)))
    assert.equal(events[0]?.event, 'workflow_started')
    assert.deepEqual(events.filter(e => e.event === 'text_chunk').map(e => e.data.text), ['hello', ' world'])
    assert.deepEqual(events.filter(e => e.event === 'node_finished').map(e => e.data.node_type), ['start', 'llm', 'end'])
    assert.equal(events.filter(e => e.event === 'workflow_finished').length, 1)
    const last = events.at(-1)
    assert.equal(last.data.status, 'succeeded')
    assert.deepEqual(last.data.outputs, { answer: 'hello world' })
    assert.equal(last.data.total_tokens, 7)
    await p.goto(web + '/app/' + id + '/logs')
    const row = p.getByRole('row').filter({ hasText: user })
    await row.waitFor()
    assert.match(await row.innerText(), /success/i)
    await text(user).first().waitFor()
    const logs = await call('GET', path + '/workflow-app-logs')
    const match = logs.data.filter(r => r.workflow_run?.id === last.workflow_run_id)
    assert.equal(match.length, 1)
    assert.equal(match[0].workflow_run.total_tokens, 7)
    assert.equal(match[0].created_from, 'service-api')
    return { app: id, run: last.workflow_run_id, tokens: last.data.total_tokens }
  }
  finally {
    await request.close()
  }
}
