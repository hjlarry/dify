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

const cards = p => p.locator('[data-schematic-node]')
const modelCard = p => cards(p).filter({ hasText: 'LLM' }).first()
const prompt = p => p.locator('[contenteditable="true"][role="textbox"]:visible').first()
const workflowURL = app => web + '/app/' + app.id + '/workflow'

async function openPrompt(p, app) {
  await p.goto(workflowURL(app))
  await modelCard(p).click()
  await prompt(p).waitFor()
}

async function replacePrompt(p, value) {
  const editor = prompt(p)
  await editor.click()
  await p.keyboard.press('ControlOrMeta+a')
  await p.keyboard.press('Backspace')
  await until('cleared prompt', async () => (await editor.innerText()).trim() === '')
  await p.keyboard.type(value)
  await editor.blur()
  await until('edited prompt', async () => await editor.innerText() === value)
}

async function editPrompt({ p, call }, { path }, value) {
  await submit(p, 'POST', '/' + path, () => replacePrompt(p, value))
  await until('prompt autosaved', async () => promptOf((await call('GET', path)).graph).text === value)
  return call('GET', path)
}

// spec: workspace-engine-selection/work-directly-on-the-compact-canvas
async function exerciseStudio(ui, app) {
  const { p } = ui
  const { draft } = app
  const next = 'Reply with hello world. Keep it short.'
  await openPrompt(p, app)
  const sizes = await cards(p).evaluateAll(steps => steps.map(step => [step.offsetWidth, step.offsetHeight]))
  assert.deepEqual(sizes, [[184, 64], [184, 64], [184, 64]])
  assert.equal(await cards(p).filter({ hasText: 'dify-local-chat' }).count(), 0)
  assert.equal(await prompt(p).innerText(), promptOf(draft.graph).text)
  const saved = await editPrompt(ui, app, next)
  assert.notEqual(saved.hash, draft.hash)
  const expected = structuredClone(draft.graph)
  promptOf(expected).text = next
  assert.deepEqual(saved.graph, expected)
  for (const field of ['features', 'conversation_variables', 'environment_variables'])
    assert.deepEqual(saved[field], draft[field], field)
  return saved
}

// spec: workspace-engine-selection/trace-a-run-in-the-existing-editor
async function runDraft({ p, text, button }, app, engine) {
  const [run] = await Promise.all([
    p.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname.endsWith('/' + app.path + '/run')),
    button(/^Test Run\b/).click(),
  ])
  assert.equal(run.status(), 200)
  assert.equal(run.headers()['x-dify-engine'], engine)
  await text('DETAIL').click()
  await p.getByRole('status').getByText('Success', { exact: true }).waitFor({ timeout: 55_000 })
  if (engine === 'go') {
    await p.locator('dl').getByText('7 tokens', { exact: true }).waitFor()
    await until('three completed steps', async () => await p.locator('[data-schematic-node][data-status="succeeded"]').count() === 3)
    await p.getByText(/^tracing$/i).click()
    await text('LLM').last().click()
    await until('LLM output in the trace', async () => /"text":\s*"hello\s+world"/.test(await p.locator('body').innerText()))
  }
}

async function checkConflict(ui, app, saved) {
  const { p, call, button, expectDraftConflict } = ui
  const { path, id } = app
  await openPrompt(p, app)
  const graph = structuredClone(saved.graph)
  const other = 'Reply with hello world. Edited by another author.'
  promptOf(graph).text = other
  const { features, conversation_variables, hash } = saved
  await call('POST', path, { graph, features, conversation_variables, hash })
  expectDraftConflict(id)
  await submit(p, 'POST', '/' + path, () => replacePrompt(p, 'Keep this local edit'), 409)
  await button('Resolve conflict').waitFor()
  assert.equal(await prompt(p).innerText(), 'Keep this local edit')
  assert.equal(promptOf((await call('GET', path)).graph).text, other)
  await button('Resolve conflict').click()
  await button('Discard changes and reload').click()
  await button('Resolve conflict').waitFor({ state: 'hidden' })
  await modelCard(p).click()
  await until('newer draft reloaded', async () => await prompt(p).innerText() === other)
  const restored = await editPrompt(ui, app, promptOf(saved.graph).text)
  assert.deepEqual(restored.graph, saved.graph)
}

async function exerciseModelSettings({ p, call, button }, { path }, saved) {
  const modelOf = graph => graph.nodes.find(n => n.data.type === 'llm').data.model
  const original = modelOf(saved.graph).completion_params
  assert.equal(original.temperature, undefined, 'use the default Ollama canvas without a temperature override')
  await button('Model Settings').click()
  const toggle = p.getByText('Temperature', { exact: true }).first()
    .locator('xpath=ancestor::*[.//*[@role="switch"]][1]').getByRole('switch').first()
  for (const enabled of [true, false]) {
    await toggle.waitFor()
    assert.equal(await toggle.isChecked(), !enabled)
    await submit(p, 'POST', '/' + path, () => toggle.click())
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
  await p.keyboard.press('Escape')
}

async function startChatflow(ui) {
  const { p, call, button } = ui
  const { id } = await call('POST', 'apps', { name: 'Create chatflow ' + Date.now(), mode: 'advanced-chat' }, 201)
  const path = 'apps/' + id + '/workflows/draft'
  const app = { id, path }
  await openPrompt(p, app)
  const draft = await editPrompt(ui, app, 'Reply with hello world.')
  const memory = draft.graph.nodes.find(n => n.data.type === 'llm').data.memory
  assert.match(memory.query_prompt_template, /{{#sys\.query#}}/)
  assert.match(memory.query_prompt_template, /{{#sys\.files#}}/)
  await button('Publish').click()
  const publish = p.getByRole('dialog').getByRole('button', { name: 'Publish', exact: true })
  await submit(p, 'POST', '/workflows/publish', () => publish.click())
  const published = await call('GET', 'apps/' + id + '/workflows/publish')
  assert.notEqual(published.id, draft.id)
  assert.deepEqual(published.graph, draft.graph)
  return { ...app, draft }
}

async function reopenClassic({ p, call }, app) {
  const classic = await call('GET', app.path)
  assert.deepEqual(classic.graph, app.draft.graph)
  assert.equal(classic.hash, app.draft.hash)
  await p.goto(workflowURL(app))
  await p.locator('.react-flow__node').filter({ hasText: 'dify-local-chat' }).first().click()
  assert.equal(await cards(p).count(), 0)
  const value = promptOf(app.draft.graph).text
  await p.locator('[contenteditable=true]:visible').filter({ hasText: value }).first().waitFor()
  if (app.draft.graph.nodes.some(n => n.data.type === 'answer'))
    await p.locator('[contenteditable=true]:visible').getByText('query', { exact: true }).first().waitFor()
}

// spec: workspace-engine-selection/keep-editing-during-a-version-switch
async function switchDuringEdit(ui, app) {
  const { p, context, call, tenant, button } = ui
  const choose = engine => call('PUT', preference, { workspace_id: tenant, engine })
  await choose('go')
  // The shared editor debounces autosave against the clock. Keep time moving.
  await p.clock.install({ time: Date.now() })
  await openPrompt(p, app)
  const edit = 'Keep the same editor when the workspace changes version.'
  await replacePrompt(p, edit)

  // Another manager switches versions. Reconnect after the five-minute query
  // freshness window to fetch the real features from the other upstream.
  await choose('python')
  await p.clock.setSystemTime(Date.now() + 6 * 60_000)
  await context.setOffline(true)
  const [features] = await Promise.all([
    p.waitForResponse(r => r.url().endsWith('/console/api/features')),
    context.setOffline(false),
  ])
  assert.equal(features.status(), 200)
  assert.equal(features.headers()['x-dify-engine'], 'python')
  const reload = button('Reload Page')
  await reload.waitFor()
  assert.equal(await prompt(p).innerText(), edit)
  assert.equal(await cards(p).count(), 3)
  const final = 'Still editable after a switch.'
  const [saved] = await Promise.all([
    p.waitForResponse(r => r.request().method() === 'POST' && r.url().endsWith('/' + app.path)
      && promptOf(r.request().postDataJSON().graph).text === final),
    replacePrompt(p, final),
  ])
  assert.equal(saved.status(), 200)
  assert.equal(saved.headers()['x-dify-engine'], 'python')
  await p.clock.setSystemTime(Date.now())
  await Promise.all([p.waitForEvent('load'), reload.click()])
  await p.locator('.react-flow__node').filter({ hasText: 'dify-local-chat' }).first().waitFor()
  assert.equal(await cards(p).count(), 0)
  assert.equal(promptOf((await call('GET', app.path)).graph).text, final)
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
    await runDraft(ui, app, 'go')
    await checkConflict(ui, app, saved)
    await exerciseModelSettings(ui, app, saved)
    await p.goto(web + '/apps')
    const id = await createWorkflow(ui, { compact: true })
    const path = 'apps/' + id + '/workflows/draft'
    const workflow = { id, path, draft: await call('GET', path) }
    const chat = await startChatflow(ui)
    await p.goto(versionPath)
    await switchTo(ui, 'python')
    await reopenClassic(ui, { ...app, draft: saved })
    await runDraft(ui, app, 'python')
    await reopenClassic(ui, workflow)
    await reopenClassic(ui, chat)
    await switchDuringEdit(ui, app)
    console.log(JSON.stringify({ app: app.id, classic: true, trace: 3, tokens: 7, conflict: 409 }))
  }
  finally {
    if ((await call('GET', preference)).engine !== start.engine)
      await call('PUT', preference, { workspace_id: tenant, engine: start.engine })
  }
}, false, { gateway: true })
