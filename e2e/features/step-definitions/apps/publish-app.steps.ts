import type { DifyWorld } from '../../support/world.ts'
import { Then, When } from '@cucumber/cucumber'
import { expect } from '@playwright/test'

When('I open the publish panel', async function (this: DifyWorld) {
  await this.getPage().getByRole('button', { name: 'Publish', exact: true }).click()
})

When('I publish the app', async function (this: DifyWorld) {
  const page = this.getPage()
  const publishPanel = page.getByRole('dialog')
  await publishPanel.getByRole('button', { name: 'Publish', exact: true }).click()
})

Then('the app should be marked as published', async function (this: DifyWorld) {
  const page = this.getPage()
  const published = page.getByRole('button', { name: 'Published' })
  await expect(published).toBeVisible({ timeout: 30_000 })

  const appId = this.createdAppIds.at(-1)
  if (!appId) throw new Error('No workflow app was created.')
  const version = await this.getConsoleClient().apps.byAppId.workflows.publish.get({
    params: { app_id: appId },
  })
  expect(version?.id).toBeTruthy()
  expect(version?.version).not.toBe('draft')
})
