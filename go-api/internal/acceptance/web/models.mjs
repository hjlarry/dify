import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { basename } from 'node:path'
import { current, modelServer, submit, until } from './client.mjs'

async function installPlugin(call, file) {
  const path = current + 'plugin/'
  const pkg = await call('POST', path + 'upload/pkg', undefined, 200, {
    pkg: { name: basename(file), mimeType: 'application/octet-stream', buffer: await readFile(file) },
  })
  assert.match(pkg.unique_identifier, /^langgenius\/ollama:/)
  const install = await call('POST', path + 'install/pkg', { plugin_unique_identifiers: [pkg.unique_identifier] })
  if (install.all_installed)
    return
  assert.ok(install.task_id)
  await until('plugin install', async () => {
    const { task } = await call('GET', path + 'tasks/' + install.task_id)
    assert.ok(!['failed', 'error'].includes(task.status), 'plugin installation failed')
    return task.status === 'success'
  }, 180_000)
}

export async function configureModels(ui, file) {
  const { p, call, text, button, input } = ui
  await installPlugin(call, file)
  await text('Integrations').first().click()
  await text('Ollama').first().waitFor()
  for (const [type, name] of [['LLM', 'dify-local-chat'], ['Text Embedding', 'dify-local-embed']]) {
    await text('Add Model').first().click()
    await text('Please enter').last().click()
    await p.getByRole('option', { name: type, exact: true }).click()
    await input('__model_name').fill(name)
    await input('base_url').fill(modelServer)
    await input('api_key').fill('local-acceptance-key')
    await submit(p, 'POST', '/models/credentials', () => button('Add').last().click(), 201)
    await input('__model_name').waitFor({ state: 'detached' })
    await text('Model added').first().waitFor()
  }
  await p.reload()
  await text('Default Models').last().click()
  for (const name of ['dify-local-chat', 'dify-local-embed']) {
    await text('Configure model').first().click()
    await p.getByPlaceholder('Search model', { exact: true }).waitFor()
    await text(name).last().click()
    await p.getByPlaceholder('Search model', { exact: true }).waitFor({ state: 'hidden' })
  }
  await submit(p, 'POST', '/default-model', () => button('Save').last().click())
  for (const [type, name] of [['llm', 'dify-local-chat'], ['text-embedding', 'dify-local-embed']]) {
    const result = await call('GET', current + 'default-model?model_type=' + type)
    assert.equal(result.data.model, name)
  }
}
