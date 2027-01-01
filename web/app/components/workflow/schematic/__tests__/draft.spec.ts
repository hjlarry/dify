import { createEdge, createNode, createStartNode } from '../../__tests__/fixtures'
import { NODE_WIDTH_X_OFFSET, START_INITIAL_POSITION } from '../../constants'
import { BlockEnum } from '../../types'
import { normalizeWorkflowNodes } from '../../utils/normalize-workflow-nodes'
import { toGraphEdges, toGraphNodes } from '../../utils/published-workflow'
import { initialEdges, initialNodes } from '../../utils/workflow-init'
import { serializeSchematicGraph } from '../draft'
import { arrangeNodes } from '../graph'
import conditional from './fixtures/conditional.json'
import iteration from './fixtures/iteration.json'

function openDraft(graph: { nodes: unknown[]; edges: unknown[] }) {
  const nodes = toGraphNodes(graph)
  const edges = toGraphEdges(graph)
  return {
    nodes: arrangeNodes(initialNodes(normalizeWorkflowNodes(nodes, 'workflow'), edges), edges),
    edges: initialEdges(edges, nodes),
  }
}

// spec: workspace-engine-selection/edit-a-prompt-and-reopen-in-classic
it.each([conditional, iteration])(
  'keeps classic geometry and opaque fields on an ordinary edit',
  (fixture) => {
    const original = { ...fixture, comments: [{ x: 31, y: 3 }], extension: 42 }
    const { nodes, edges } = openDraft(original)
    for (const node of nodes) {
      node.width = 184
      node.height = 64
      node.position = { x: 100, y: 200 }
      node.data.selected = true
    }
    expect(serializeSchematicGraph(original, nodes, edges, 'workflow')).toEqual(original)
    const template = nodes.find((node) => node.data.type === BlockEnum.TemplateTransform)!
    template.data.desc = 'Just this change'
    const expected = structuredClone(original)
    expected.nodes.find((node) => node.id === template.id)!.data.desc = 'Just this change'
    expect(serializeSchematicGraph(original, nodes, edges, 'workflow')).toEqual(expected)
  },
)

it('retains unedited legacy values and implicit ports without serializing hydration defaults', () => {
  const original = {
    nodes: [
      createStartNode({ id: 'a' }),
      createNode({
        id: 'b',
        data: { type: BlockEnum.LLM, memory: { enabled: false }, extension: [1] },
      }),
    ],
    edges: [{ source: 'a', target: 'b', annotation: 'keep' }],
  }
  const { nodes, edges } = openDraft(original)
  expect(serializeSchematicGraph(original, nodes, edges, 'workflow')).toEqual(original)
  edges[0]!.sourceHandle = 'changed'
  expect(serializeSchematicGraph(original, nodes, edges, 'workflow').edges[0]?.sourceHandle).toBe(
    'changed',
  )
})

it('keeps a positionless import intact until an insertion needs classic coordinates', () => {
  const start = createStartNode({ id: 'start' })
  const original = {
    nodes: [{ id: start.id, type: start.type, data: start.data }],
    edges: [],
  }
  const { nodes } = openDraft(original)
  expect(serializeSchematicGraph(original, nodes, [])).toEqual(original)

  const next = createNode({ id: 'next', position: { x: 5, y: 10 } })
  const appended = serializeSchematicGraph(
    original,
    [...nodes, next],
    [createEdge({ source: start.id, target: next.id })],
  )
  expect(appended.nodes[0]!.position).toEqual(START_INITIAL_POSITION)
  expect(appended.nodes[1]!.position).toEqual({
    x: START_INITIAL_POSITION.x + NODE_WIDTH_X_OFFSET,
    y: START_INITIAL_POSITION.y,
  })
  expect(original.nodes[0]).not.toHaveProperty('position')
})

it('leaves space in the classic container for a new child inserted on a connection', () => {
  const original = structuredClone(iteration)
  const { nodes, edges } = openDraft(original)
  const template = nodes.find((node) => node.data.type === BlockEnum.TemplateTransform)!
  const edge = edges.find((edge) => edge.target === template.id)!
  const next = createNode({
    id: 'new',
    parentId: template.parentId,
    position: template.position,
    hidden: true,
    width: 184,
    height: 64,
  })
  const graph = serializeSchematicGraph(
    original,
    [...nodes, next],
    [
      ...edges.filter((item) => item !== edge),
      createEdge({ source: edge.source, target: next.id }),
      createEdge({ source: next.id, target: template.id }),
    ],
  )
  const inserted = graph.nodes.find((node) => node.id === next.id)!
  const sibling = graph.nodes.find((node) => node.id === template.id)!
  const container = graph.nodes.find((node) => node.id === sibling.parentId)!
  const end = graph.nodes.find((node) => node.data.type === BlockEnum.End)!
  expect(inserted.position).toEqual(template.position)
  expect(inserted.hidden).toBeUndefined()
  expect(inserted.width).toBeUndefined()
  expect(sibling.position.x).toBeGreaterThan(inserted.position.x + 240)
  expect(container.width).toBeGreaterThan(sibling.position.x + sibling.width!)
  expect(container.data.width).toBe(container.width)
  expect(end.position.x).toBeGreaterThan(container.position.x + container.width!)
  expect(sibling.positionAbsolute?.x).toBe(container.position.x + sibling.position.x)
  expect(original).toEqual(iteration)
})

it('uses classic neighbors when inserting and appending, regardless of compact zoom or dragging', () => {
  const start = createStartNode({ id: 'start', position: { x: 90, y: 320 }, width: 244 })
  const end = createNode({ id: 'end', position: { x: 400, y: 320 } })
  const original = {
    nodes: [start, end],
    edges: [createEdge({ source: start.id, target: end.id })],
  }
  const { nodes } = openDraft(original)
  const next = createNode({ id: 'new', position: { x: 35, y: 75 } })
  const incoming = createEdge({ source: start.id, target: next.id })
  const outgoing = createEdge({ source: next.id, target: end.id })
  const inserted = serializeSchematicGraph(original, [...nodes, next], [incoming, outgoing])
  expect(inserted.nodes.at(-1)?.position).toEqual(end.position)
  expect(inserted.nodes[1]!.position.x).toBeGreaterThan(end.position.x + 240)
  const appended = serializeSchematicGraph(original, [nodes[0]!, next], [incoming])
  expect(appended.nodes.at(-1)?.position).toEqual({ x: 394, y: 320 })
  expect(appended.edges).toEqual([incoming])
})
