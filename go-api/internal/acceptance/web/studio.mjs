import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { submit, until, web, withBrowser } from './client.mjs'
import { createWorkflow } from './workflow.mjs'
import { preference, switchTo } from './workspace-version.mjs'

const versionPath = web + '/apps?settings=workspace-version'
const promptOf = graph => graph.nodes.find(n => n.data.type === 'llm').data.prompt_template[0]

// Copy the configured model from an actual classic canvas. Only edit a new app.
async function cloneClassic(ui, seed) {
  const { call, p, text } = ui
  if (!seed) {
    await p.goto(web + '/')
    await text('Open workspace menu').first().waitFor({ state: 'attached' })
    seed = await createWorkflow(ui)
  }
  assert.match(seed, /^[0-9a-f-]{36}$/)
  const { graph, features } = await call('GET', 'apps/' + seed + '/workflows/draft')
  const app = await call('POST', 'apps', { name: 'Studio coexistence ' + Date.now(), mode: 'workflow' }, 201)
  const path = 'apps/' + app.id + '/workflows/draft'
  graph.comments = [{ id: randomUUID(), message: 'Retain across versions' }]
  graph.extension = { version: 42 }
  promptOf(graph).extension = ['keep']
  const variable = { value_type: 'string', description: 'keep', value: 'unchanged' }
  await call('POST', path, {
    graph, features,
    conversation_variables: [{ ...variable, name: 'topic', id: randomUUID() }],
    environment_variable_patch: { environment_variables: [{ ...variable, name: 'category', id: randomUUID() }] },
  })
  const draft = await call('GET', path)
  assert.deepEqual(draft.graph, graph)
  assert.equal(draft.environment_variables[0].value, variable.value)
  assert.equal(draft.conversation_variables[0].value, variable.value)
  return { id: app.id, path, draft }
}

async function exerciseStudio(ui, app) {
  const { id, draft, path } = app
  const { p, button, call, text } = ui
  const next = 'Reply with hello world. Keep it short.'
  await p.goto(web + '/app/' + id + '/workflow')
  await text('Logic view').waitFor()
  await button('LLM').click()
  const prompt = p.getByRole('textbox', { name: /prompt.*system/i })
  assert.equal(await prompt.inputValue(), promptOf(draft.graph).text)
  await prompt.fill(next)
  assert.ok(await button('Test Run').isDisabled())
  const update = await submit(p, 'POST', '/' + path, () => button('Save').click())
  assert.notEqual(update.hash, draft.hash)
  const saved = await call('GET', path)
  assert.equal(saved.hash, update.hash)
  const expected = structuredClone(draft.graph)
  promptOf(expected).text = next
  assert.deepEqual(saved.graph, expected)
  for (const field of ['features', 'conversation_variables', 'environment_variables'])
    assert.deepEqual(saved[field], draft[field], field)

  await button('Test Run').click()
  const panel = p.getByRole('complementary', { name: 'Test Run' })
  await panel.getByRole('button', { name: 'Test Run' }).click()
  await panel.getByRole('status').getByText('Success').waitFor({ timeout: 45_000 })
  assert.match(await panel.getByRole('status').textContent(), /Total Tokens7/)
  assert.equal(await panel.locator('summary').count(), 3)
  const step = panel.locator('details').filter({ hasText: 'LLM' })
  await step.locator('summary').click()
  await step.getByText('Input', { exact: true }).waitFor()
  await step.getByText('Output', { exact: true }).waitFor()
  assert.match(await step.innerText(), /hello world/)
  assert.equal(await p.locator('.react-flow__node').filter({ hasText: 'Success' }).count(), 3)
  return saved
}

async function checkConflict(ui, app, saved) {
  const { p, call, button, text, expectDraftConflict } = ui
  const { path, id } = app
  await button('LLM').click()
  const prompt = p.getByRole('textbox', { name: /prompt.*system/i })
  await prompt.fill('Keep this local edit')
  const graph = structuredClone(saved.graph)
  const other = 'Reply with hello world. Edited by another author.'
  promptOf(graph).text = other
  const { features, conversation_variables, hash } = saved
  await call('POST', path, { graph, features, conversation_variables, hash })
  expectDraftConflict(id)
  await submit(p, 'POST', '/' + path, () => button('Save').click(), 409)
  await text('Resolve conflict').waitFor()
  assert.equal(await prompt.inputValue(), 'Keep this local edit')
  assert.equal(promptOf((await call('GET', path)).graph).text, other)
  await button('Resolve conflict').click()
  await button('Discard changes and reload').click()
  await until('newer draft reloaded', async () => await prompt.inputValue() === other)
  await prompt.fill(promptOf(saved.graph).text)
  await submit(p, 'POST', '/' + path, () => button('Save').click())
  await until('save acknowledged', async () => button('Test Run').isEnabled())
}

async function exerciseModelSettings({ p, call, button }, { path }, saved) {
  const modelOf = graph => graph.nodes.find(n => n.data.type === 'llm').data.model
  const original = modelOf(saved.graph).completion_params
  assert.equal(original.temperature, undefined, 'use the default Ollama canvas without a temperature override')
  await button('LLM').click()
  for (const enabled of [true, false]) {
    await button('Model Settings').click()
    const settings = p.getByRole('dialog', { name: 'Model Settings' })
    const toggle = settings.getByRole('switch', { name: 'Temperature', exact: true })
    assert.equal(await toggle.isChecked(), !enabled)
    await toggle.click()
    await settings.getByRole('button', { name: 'Close' }).click()
    await submit(p, 'POST', '/' + path, () => button('Save').click())
    await until('parameter change acknowledged', async () => button('Test Run').isEnabled())
    const current = await call('GET', path)
    const model = modelOf(current.graph)
    if (enabled) {
      assert.equal(typeof model.completion_params.temperature, 'number')
      assert.deepEqual(model.completion_params, { ...original, temperature: model.completion_params.temperature })
    }
    else {
      assert.deepEqual(current.graph, saved.graph)
    }
  }
}

async function startFromBlank({ p, call, button, text }, mode) {
  const { id } = await call('POST', 'apps', { name: 'Create ' + mode + ' ' + Date.now(), mode }, 201)
  const path = 'apps/' + id + '/workflows/draft'
  const publishPath = 'apps/' + id + '/workflows/publish'
  let writes = 0
  let publications = 0
  const count = (request) => {
    if (request.method() !== 'POST')
      return
    if (request.url().endsWith('/' + path))
      writes++
    if (request.url().endsWith('/' + publishPath))
      publications++
  }
  p.on('request', count)
  await p.goto(web + '/app/' + id + '/workflow')
  await text('Logic view').waitFor()
  await button('Create').click()
  await button('LLM').click()
  const prompt = p.getByRole('textbox', { name: /prompt.*user/i })
  const value = await prompt.inputValue()
  assert.match(value, mode === 'workflow' ? /#\d+\.query#/ : /#sys\.query#/)
  await prompt.fill('Reply with hello world. ' + value)
  assert.equal(writes, 0)
  await submit(p, 'POST', '/' + path, () => button('Save').click())
  await button('Test Run').click()
  const panel = p.getByRole('complementary', { name: 'Test Run' })
  await panel.getByRole('textbox', { name: /query/i }).fill('hello')
  await panel.getByRole('button', { name: 'Test Run' }).click()
  await panel.getByRole('status').getByText('Success').waitFor({ timeout: 45_000 })
  assert.match(await panel.innerText(), /hello world/)
  await button('Publish').click()
  const confirm = p.getByRole('alertdialog')
  await submit(p, 'POST', '/' + publishPath, () =>
    confirm.getByRole('button', { name: 'Publish' }).click())
  await confirm.waitFor({ state: 'hidden' })
  const draft = await call('GET', path)
  const published = await call('GET', publishPath)
  assert.notEqual(published.id, draft.id)
  assert.equal(published.hash, draft.hash)
  assert.equal(publications, 1)
  assert.equal(writes, 1)
  p.off('request', count)
  return { id, path, draft }
}

async function reopenClassic({ p, call, text }, app, saved) {
  const classic = await call('GET', app.path)
  assert.deepEqual(classic.graph, saved.graph)
  assert.equal(classic.hash, saved.hash)
  await p.goto(web + '/app/' + app.id + '/workflow')
  const llm = p.locator('.react-flow__node').filter({ hasText: 'dify-local-chat' }).first()
  await llm.click()
  // Lexical renders variable selectors as chips rather than raw template text.
  const [literal, reference] = promptOf(saved.graph).text.split('{{#')
  const editor = p.locator('[contenteditable=true]:visible').filter({ hasText: literal.trim() }).first()
  await editor.waitFor()
  if (reference) {
    assert.match(reference, /^(?:sys|\d+)\.query#}}$/)
    await editor.getByText('query', { exact: true }).waitFor()
  }
  assert.equal(await text('Logic view').count(), 0)
}

async function runInClassic({ p, text }, app) {
  const [run] = await Promise.all([
    p.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname.endsWith('/' + app.path + '/run')),
    p.getByRole('button', { name: /^Test Run\b/ }).click(),
  ])
  assert.equal(run.status(), 200)
  assert.equal(run.headers()['x-dify-engine'], 'python')
  await text('DETAIL').click()
  await p.getByRole('status').getByText('Success', { exact: true }).waitFor({ timeout: 55_000 })
}

async function switchDuringEdit({ p, context, call, tenant, text, button }, { id, path }) {
  const choose = engine => call('PUT', preference, { workspace_id: tenant, engine })
  await choose('go')
  await p.clock.setFixedTime(Date.now())
  await p.goto(web + '/app/' + id + '/workflow')
  await text('Logic view').waitFor()
  await button('LLM').click()
  const prompt = p.getByRole('textbox', { name: /prompt.*system/i })
  const edit = 'Keep this unsaved prompt when the workspace changes version.'
  await prompt.fill(edit)

  // Another manager switches versions. Reconnect after the five-minute query
  // freshness window to fetch the real features from the other upstream.
  await choose('python')
  await p.clock.setFixedTime(Date.now() + 6 * 60_000)
  await context.setOffline(true)
  const [features] = await Promise.all([
    p.waitForResponse(r => r.url().endsWith('/console/api/features')),
    context.setOffline(false),
  ])
  assert.equal(features.status(), 200)
  assert.equal(features.headers()['x-dify-engine'], 'python')
  const reload = button('Reload Page')
  await reload.waitFor()
  assert.equal(await prompt.inputValue(), edit)
  const [saved] = await Promise.all([
    p.waitForResponse(r => r.request().method() === 'POST' && r.url().endsWith('/' + path)),
    button('Save').click(),
  ])
  assert.equal(saved.status(), 200)
  assert.equal(saved.headers()['x-dify-engine'], 'python')
  await until('cross-version save acknowledged', () => button('Test Run').isEnabled())
  await p.clock.setFixedTime(Date.now())
  await Promise.all([p.waitForEvent('load'), reload.click()])
  await p.locator('.react-flow__node').filter({ hasText: 'dify-local-chat' }).first().waitFor()
  assert.equal(await text('Logic view').count(), 0)
  assert.equal(promptOf((await call('GET', path)).graph).text, edit)
}

// spec: workspace-engine-selection/edit-a-prompt-and-reopen-in-classic
await withBrowser(async (ui) => {
  const { p, call, tenant } = ui
  const start = await call('GET', preference)
  try {
    if (start.engine === 'go') {
      await p.goto(versionPath)
      await switchTo(ui, 'python')
    }
    const app = await cloneClassic(ui, process.argv[2])
    await p.goto(versionPath)
    await switchTo(ui, 'go')
    const saved = await exerciseStudio(ui, app)
    await checkConflict(ui, app, saved)
    await exerciseModelSettings(ui, app, saved)
    const workflow = await startFromBlank(ui, 'workflow')
    const chat = await startFromBlank(ui, 'advanced-chat')
    await p.goto(versionPath)
    await switchTo(ui, 'python')
    await reopenClassic(ui, app, saved)
    await runInClassic(ui, app)
    await reopenClassic(ui, workflow, workflow.draft)
    await reopenClassic(ui, chat, chat.draft)
    await switchDuringEdit(ui, app)
    console.log(JSON.stringify({ app: app.id, classic: true, trace: 3, tokens: 7, conflict: 409 }))
  }
  finally {
    if ((await call('GET', preference)).engine !== start.engine)
      await call('PUT', preference, { workspace_id: tenant, engine: start.engine })
  }
}, false, { gateway: true })
