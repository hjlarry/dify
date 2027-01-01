import type {
  SyncDraftWorkflowPayload,
  WorkflowResponse,
} from '@dify/contracts/api/console/apps/types.gen'
import type { Graph } from './graph-adapter'
import { v4 as uuid4 } from 'uuid'
import { items } from './graph-adapter'

export type Draft = Pick<
  SyncDraftWorkflowPayload,
  'graph' | 'features' | 'conversation_variables' | 'hash'
>

export function readDraft({
  graph,
  features,
  conversation_variables,
  hash,
}: WorkflowResponse): Draft {
  // Environment secrets are masked on read. A missing patch leaves them intact.
  return { graph, features, conversation_variables, hash }
}

type Starter = {
  chat: boolean
  model?: { model: string; provider: { provider: string } } | null
  titles: [string, string, string]
}

export function starterGraph(graph: Graph, { chat, model, titles }: Starter) {
  const prefix = Date.now()
  const start = String(prefix)
  const llm = String(prefix + 1)
  const nodes = [
    {
      type: 'start',
      variables: chat
        ? []
        : [
            {
              variable: 'query',
              label: 'query',
              type: 'text-input',
              required: true,
              max_length: 1024,
            },
          ],
    },
    {
      type: 'llm',
      model: {
        provider: model?.provider.provider ?? '',
        name: model?.model ?? '',
        mode: 'chat',
        completion_params: {},
      },
      prompt_template: [
        { id: uuid4(), role: 'user', text: chat ? '{{#sys.query#}}' : `{{#${start}.query#}}` },
      ],
      context: { enabled: false, variable_selector: [] },
      vision: { enabled: false },
    },
    chat
      ? { type: 'answer', answer: `{{#${llm}.text#}}` }
      : {
          type: 'end',
          outputs: [{ variable: 'answer', value_selector: [llm, 'text'], value_type: 'string' }],
        },
  ].map((data, index) => ({
    id: String(prefix + index),
    type: 'custom',
    sourcePosition: 'right',
    targetPosition: 'left',
    position: { x: 80 + index * 302, y: 282 },
    data: { ...data, title: titles[index] },
  }))
  const edges = nodes.slice(1).map((target, i) => ({
    id: `${prefix + i}-source-${target.id}-target`,
    type: 'custom',
    source: String(prefix + i),
    target: target.id,
    sourceHandle: 'source',
    targetHandle: 'target',
    data: {
      sourceType: i === 0 ? 'start' : 'llm',
      targetType: target.data.type,
      isInIteration: false,
      isInLoop: false,
    },
  }))
  return {
    ...graph,
    nodes: [...items(graph.nodes), ...nodes],
    edges: [...items(graph.edges), ...edges],
  }
}
