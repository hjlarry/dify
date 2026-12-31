import type { DifyWorld } from '../../support/world.ts'
import { Given, Then, When } from '@cucumber/cucumber'
import { zWorkflowOutputRoutes } from '@dify/contracts/api/console/apps/zod.gen'
import { expect } from '@playwright/test'
import { createTestApp } from '../../../support/api/apps.ts'
import { createE2EResourceName } from '../../../support/naming.ts'
import {
  createConfiguredTestAgent,
  publishAgentWithPublishableDraft,
} from '../../agent-v2/support/agent.ts'
import { createRoutedAgentWorkflowDraft } from '../../agent-v2/support/output-routes.ts'
import { getAgentV2WorkflowNodeData } from '../../agent-v2/support/workflow.ts'

Given(
  'a workflow with two Agent v2 output routes and a failure branch has been created via API',
  async function (this: DifyWorld) {
    const client = this.getConsoleClient()
    const agent = await createConfiguredTestAgent(client)
    this.createdAgentIds.push(agent.id)
    await publishAgentWithPublishableDraft(client, agent.id)

    const app = await createTestApp(
      client,
      createE2EResourceName('App', 'agent-output-routes'),
      'workflow',
    )
    this.createdAppIds.push(app.id)
    this.lastCreatedAppName = app.name
    await client.apps.byAppId.workflows.draft.post({
      body: createRoutedAgentWorkflowDraft(agent.id),
      params: { app_id: app.id },
    })
  },
)

When('I drag the Rejected Agent output route above Accepted', async function (this: DifyWorld) {
  const page = this.getPage()
  const rejected = page.getByRole('button', { name: 'Rejected', exact: true })
  const accepted = page.getByRole('button', { name: 'Accepted', exact: true })

  await rejected.dragTo(accepted)
  await expect(page.getByRole('button', { name: /^(Rejected|Accepted)$/ })).toHaveText([
    'Rejected',
    'Accepted',
  ])
})

Then(
  'the Agent output route order should be saved as Rejected then Accepted',
  async function (this: DifyWorld) {
    const appId = this.createdAppIds.at(-1)
    if (!appId) throw new Error('Create an Agent output routes workflow first.')

    await expect
      .poll(
        async () => {
          const data = await getAgentV2WorkflowNodeData(this.getConsoleClient(), appId)
          return zWorkflowOutputRoutes
            .parse(data.agent_output_routes)
            .routes?.map((route) => route.id)
        },
        { timeout: 30_000 },
      )
      .toEqual(['rejected', 'accepted'])
  },
)

Then(
  'the Agent output route editor should show Rejected before Accepted',
  async function (this: DifyWorld) {
    await expect(this.getPage().getByRole('button', { name: /^(Rejected|Accepted)$/ })).toHaveText([
      'Rejected',
      'Accepted',
    ])
  },
)

When(
  'I disable the Agent output routes and undo the saved change once',
  async function (this: DifyWorld) {
    const page = this.getPage()
    const appId = this.createdAppIds.at(-1)
    if (!appId) throw new Error('Create an Agent output routes workflow first.')

    const outputRoutes = page.getByRole('switch', { name: 'Output Routes', exact: true })
    await expect(outputRoutes).toBeChecked()
    await outputRoutes.click()
    await expect(outputRoutes).not.toBeChecked()
    await expect
      .poll(
        async () => {
          const data = await getAgentV2WorkflowNodeData(this.getConsoleClient(), appId)
          return zWorkflowOutputRoutes.parse(data.agent_output_routes).enabled
        },
        { timeout: 30_000 },
      )
      .toBe(false)
    await page.getByRole('button', { name: 'Undo', exact: true }).click()
  },
)

Then(
  'the Agent output routes and both successful connections should be restored',
  async function (this: DifyWorld) {
    const page = this.getPage()
    await expect(page.getByRole('switch', { name: 'Output Routes', exact: true })).toBeChecked()
    for (const route of ['Accepted', 'Rejected']) {
      await expect(
        page.getByRole('button', {
          name: `Connection from Agent (${route}) to ${route} result`,
          exact: true,
        }),
      ).toBeVisible()
    }
  },
)
