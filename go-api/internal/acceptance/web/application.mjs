import assert from 'node:assert/strict'
import { withBrowser } from './client.mjs'
import { configureModels } from './models.mjs'
import { createWorkflow, verifyWorkflow } from './workflow.mjs'

const [mode, arg] = process.argv.slice(2)
assert.ok(['install', 'existing'].includes(mode) && arg, 'expected install <signed-ollama.difypkg> or existing <app-id>')
const result = await withBrowser(async (ui) => {
  let id = arg
  if (mode === 'install') {
    await configureModels(ui, arg)
    id = await createWorkflow(ui)
  }
  return verifyWorkflow(ui, id)
}, mode === 'install')
console.log(JSON.stringify(result))
