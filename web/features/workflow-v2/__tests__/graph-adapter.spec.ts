import type { Graph } from '../graph-adapter'
import { applyNodeEdit, items, projectToLogicView, record } from '../graph-adapter'
import { layoutGraph } from '../layout'
import conditional from './fixtures/conditional.json'
import iteration from './fixtures/iteration.json'

// Full graph objects from Dify 1.21.1 (59bbccaa06b), api/tests/fixtures/workflow/
// conditional_streaming_vs_template_workflow.yml and array_iteration_formatting_workflow.yml.
// spec: workspace-engine-selection/edit-a-prompt-and-reopen-in-classic
describe('classic draft projections', () => {
  it('edits just one message in one branch, including on a graph with editor extensions', () => {
    const original = {
      ...conditional,
      comments: [{ id: 'pin', body: 'keep this' }],
      extension: { version: 7 },
      nodes: [
        ...conditional.nodes.map((node) => ({ ...node, custom: ['keep'] })),
        { type: 'custom-note', id: 'note', data: { text: 'review' } },
      ],
    }
    const snapshot = structuredClone(original)
    const id = '1754239044238'
    const before = projectToLogicView(original)
    expect(before.byId.get(id)?._raw).toBe(original.nodes[1])
    expect(before.byId.get('note')).toBeUndefined()
    expect(before.roots.map((n) => n.kind)).toEqual([
      'start',
      'if-else',
      'llm',
      'llm',
      'template-transform',
      'end',
      'end',
    ])
    expect(before.byId.get('1754296900311')?.summary).toBe('blocking = 1')
    const draft = applyNodeEdit(original, id, {
      prompt_template: { 0: { text: 'New system prompt' } },
    })
    const expected = structuredClone(original)
    const node = expected.nodes[1]!
    if (!('prompt_template' in node.data)) throw new Error('Fixture is missing the LLM')
    node.data.prompt_template![0]!.text = 'New system prompt'
    expect(draft).toStrictEqual(expected)
    expect(
      applyNodeEdit(original, id, { prompt_template: [{ text: 'New system prompt' }] }),
    ).toStrictEqual(expected)
    expect(original).toStrictEqual(snapshot)
    expect(draft.edges).toBe(original.edges)
    expect(draft.viewport).toBe(original.viewport)
    expect(items(draft.nodes)[2]).toBe(original.nodes[2])
    expect(projectToLogicView(draft).edges).toEqual(before.edges)
  })

  it('preserves variable selectors, conditional handles and model options on partial edits', () => {
    const input = {
      id: 'choice',
      data: {
        type: 'if-else',
        cases: [
          {
            case_id: 'left',
            conditions: [{ variable_selector: ['start', 'query'], value: 'before' }],
          },
          { case_id: 'other', conditions: [] },
        ],
      },
    }
    const model = {
      id: 'model',
      data: { type: 'llm', model: { provider: 'local', completion_params: { temperature: 0.1 } } },
    }
    const draft = applyNodeEdit({ nodes: [input, model] }, 'model', { model: { name: 'small' } })
    const updated = applyNodeEdit(draft, 'choice', {
      cases: { 0: { conditions: { 0: { value: 'now' } } } },
    })
    expect(updated.nodes).toEqual([
      {
        id: 'choice',
        data: {
          type: 'if-else',
          cases: [
            {
              case_id: 'left',
              conditions: [{ variable_selector: ['start', 'query'], value: 'now' }],
            },
            input.data.cases[1],
          ],
        },
      },
      { id: 'model', data: { type: 'llm', model: { ...model.data.model, name: 'small' } } },
    ])
  })

  // spec: workspace-engine-selection/inspect-a-run-with-unsupported-editors
  it('lays out nested iterations without moving, changing or dropping the original nodes', async () => {
    const snapshot = structuredClone(iteration)
    const view = projectToLogicView(iteration)
    expect(view.roots.map((n) => n.kind)).toEqual(['start', 'code', 'iteration', 'end'])
    const container = view.roots[2]!
    expect(container.children.map((n) => n.kind)).toEqual(['iteration-start', 'template-transform'])
    const placements = await layoutGraph(view)
    expect(placements).toHaveLength(iteration.nodes.length)
    const outer = placements.find((n) => n.id === container.id)!
    const inner = placements.filter((n) => n.parentId === container.id)
    expect(inner).toHaveLength(2)
    for (const node of inner) {
      expect(node.x + node.width).toBeLessThan(outer.width)
      expect(node.y + node.height).toBeLessThan(outer.height)
    }
    expect(inner[0]!.x + inner[0]!.width).toBeLessThan(inner[1]!.x)
    expect(applyNodeEdit(iteration, container.id, { title: 'unsupported' })).toBe(iteration)
    expect(applyNodeEdit(iteration, view.roots[0]!.id, { type: 'tool' })).toBe(iteration)
    expect(iteration).toStrictEqual(snapshot)
  })

  it('keeps unknown nodes and cycles inspectable even if old parent references are broken', () => {
    const graph: Graph = {
      nodes: ['a', 'b'].map((id, index) => ({
        id,
        parentNode: index ? 'a' : 'b',
        data: { type: 'extension', extra: 1 },
      })),
      edges: [
        { source: 'b', target: 'a' },
        { source: 'a', target: 'b' },
        { source: 'b', target: 'missing' },
      ],
    }
    const view = projectToLogicView(graph)
    expect(view.roots.map((node) => node.id)).toEqual(['a', 'b'])
    expect(view.edges).toHaveLength(2)
    expect(record(view.byId.get('a')?._raw.data).extra).toBe(1)
    expect(graph.edges).toHaveLength(3)
  })
})

it('clears a disabled model setting without deleting other parameters or rewriting the source', () => {
  const model = {
    name: 'chat',
    completion_params: { temperature: 0.7, top_p: 0.8, extra: { version: 4 } },
  }
  const source = { nodes: [{ id: 'llm', data: { type: 'llm', model } }] }
  const edited = applyNodeEdit(source, 'llm', {
    model: { completion_params: { temperature: undefined, top_p: 0.6 } },
  })
  expect(edited).toStrictEqual({
    nodes: [
      {
        id: 'llm',
        data: {
          type: 'llm',
          model: { name: 'chat', completion_params: { top_p: 0.6, extra: { version: 4 } } },
        },
      },
    ],
  })
  expect(model.completion_params.temperature).toBe(0.7)
})
