import type { ConsoleClient } from '../support/api/console-client.ts'
import { consoleRouterContract } from '@dify/contracts/api/console/router.gen'
import { createORPCClient } from '@orpc/client'
import { OpenAPILink } from '@orpc/openapi-client/fetch'
import { describe, expect, it } from 'vite-plus/test'
import { syncAgentV2WorkflowDraft } from '../features/agent-v2/support/workflow.ts'

function workflowClient(read: Response, conflict = false) {
  const writes: unknown[] = []
  const link = new OpenAPILink(consoleRouterContract, {
    url: 'http://api.test',
    fetch: async (request) => {
      if (request.method === 'GET') return read
      writes.push(await request.json())
      return conflict
        ? Response.json(
            { code: 'draft_workflow_not_sync', status: 409, message: 'Conflict' },
            { status: 409 },
          )
        : Response.json({ result: 'success', hash: 'new', updated_at: 1 })
    },
  })
  const client: ConsoleClient = createORPCClient(link)
  return { client, writes }
}

describe('Agent v2 workflow reference seed', () => {
  it('reuses the current hash on subsequent seeds and does not retry competing edits', async () => {
    const { client, writes } = workflowClient(Response.json({ hash: 'current' }), true)
    await expect(
      syncAgentV2WorkflowDraft(client, 'app', 'agent', { existing: true }),
    ).rejects.toMatchObject({ status: 409 })
    expect(writes).toHaveLength(1)
    expect(writes[0]).toMatchObject({ hash: 'current' })
    expect(writes[0]).not.toHaveProperty('force')
  })

  it('initializes an existing app only when the draft is missing', async () => {
    const missing = { code: 'draft_workflow_not_exist', status: 404, message: 'No draft' }
    const { client, writes } = workflowClient(Response.json(missing, { status: 404 }))
    await syncAgentV2WorkflowDraft(client, 'app', 'agent', { existing: true })
    expect(writes).toHaveLength(1)
    expect(writes[0]).not.toHaveProperty('hash')
  })

  it('propagates other lookup failures without writing a new draft', async () => {
    const { client, writes } = workflowClient(
      Response.json({ code: 'not_found', status: 404, message: 'App missing' }, { status: 404 }),
    )
    await expect(
      syncAgentV2WorkflowDraft(client, 'app', 'agent', { existing: true }),
    ).rejects.toMatchObject({ status: 404 })
    expect(writes).toEqual([])
  })

  it('saves a newly created app without a lookup', async () => {
    const { client, writes } = workflowClient(new Response(null, { status: 500 }))
    await syncAgentV2WorkflowDraft(client, 'app', 'agent')
    expect(writes).toHaveLength(1)
    expect(writes[0]).not.toHaveProperty('hash')
  })
})
