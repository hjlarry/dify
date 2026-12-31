import type { DifyWorld } from '../../support/world.ts'
import { Given, Then, When } from '@cucumber/cucumber'
import { expect } from '@playwright/test'
import { createE2EResourceName } from '../../../support/naming.ts'

Given('a Chatbot with a simple prompt has been created via API', async function (this: DifyWorld) {
  const name = createE2EResourceName('App', 'Chatbot')
  const app = await this.getConsoleClient().apps.imports.post({
    body: {
      mode: 'yaml-content',
      name,
      yaml_content: `version: 0.7.0
kind: app
app: {mode: chat, name: Chatbot}
model_config:
  prompt_type: simple
  pre_prompt: Answer the user's question.
  model: {name: example, provider: example, mode: chat, completion_params: {}}
`,
    },
  })
  if (!app.app_id) throw new Error(`Chatbot import failed: ${app.error ?? app.status}`)
  this.createdAppIds.push(app.app_id)
  this.lastCreatedAppName = name
})

When('I confirm the app switch', async function (this: DifyWorld) {
  await this.getPage().getByRole('button', { name: 'Start switch' }).click()
})

Then('I should land on the new Chatflow editor', async function (this: DifyWorld) {
  const page = this.getPage()
  await expect(page).toHaveURL(/\/app\/[^/]+\/workflow(?:\?.*)?$/, { timeout: 15_000 })

  const id = page.url().match(/\/app\/([^/]+)\/workflow/)?.[1]
  if (!id) throw new Error('The Chatflow editor URL did not include an app ID.')
  expect(id).not.toBe(this.createdAppIds.at(-1))
  this.createdAppIds.push(id)
  const app = await this.getConsoleClient().apps.byAppId.get({ params: { app_id: id } })
  expect(app.mode).toBe('advanced-chat')
  await expect(page.getByRole('link', { name: 'Orchestrate' })).toBeVisible()
})
