import type { LayoutEdge } from '../grid-layout'
import { createNode } from '../../__tests__/fixtures'
import { ErrorHandleTypeEnum } from '../../nodes/_base/components/error-handle/types'
import { HUMAN_INPUT_TIMEOUT_HANDLE } from '../../nodes/human-input/shared/constants'
import { CUSTOM_NOTE_NODE } from '../../note-node/constants'
import { BlockEnum } from '../../types'
import { toGraphEdges, toGraphNodes } from '../../utils/published-workflow'
import { initialEdges, initialNodes } from '../../utils/workflow-init'
import { arrangeNodes, outputIds, workflowScope } from '../graph'
import { CARD_HEIGHT, CARD_WIDTH, COLUMN, layoutSteps, ROW } from '../grid-layout'
import { routeEdges } from '../orthogonal-router'
import conditional from './fixtures/conditional.json'
import iteration from './fixtures/iteration.json'

const link = (source: string, target: string, order = 0): LayoutEdge => ({
  id: [source, target, order].join('-'),
  source,
  target,
  order,
})

it('orders branches by port, even when the draft edges arrive in reverse order', () => {
  const nodes = toGraphNodes(conditional)
  const edges = toGraphEdges(conditional).reverse()
  const { steps, connections } = workflowScope(
    initialNodes(nodes, edges),
    initialEdges(edges, nodes),
  )
  const grid = layoutSteps(steps, connections)
  const at = (title: string) => grid.get(nodes.find((node) => node.data.title === title)!.id)!
  expect(at('Start')).toEqual({ x: 0, y: 0 })
  expect(at('IF/ELSE')).toEqual({ x: COLUMN, y: 0 })
  expect(at('LLM')).toEqual({ x: 2 * COLUMN, y: 0 })
  expect(at('LLM 2')).toEqual({ x: 2 * COLUMN, y: ROW })
  expect(at('End')).toEqual({ x: 4 * COLUMN, y: 0 })
  expect(at('End 2')).toEqual({ x: 3 * COLUMN, y: ROW })
  expect(layoutSteps(steps, connections.reverse())).toEqual(grid)
})

it('keeps unconnected branch handles addressable by their real identifiers', () => {
  const ids = (type: BlockEnum, fields: Record<string, unknown>) =>
    outputIds(createNode({ data: { type, ...fields } }).data)
  expect(ids(BlockEnum.IfElse, { cases: [{ case_id: 'true' }, { case_id: 'elif-id' }] })).toEqual([
    'true',
    'elif-id',
    'false',
  ])
  expect(ids(BlockEnum.QuestionClassifier, { classes: [{ id: 'foo' }, { id: 'bar' }] })).toEqual([
    'foo',
    'bar',
  ])
  expect(ids(BlockEnum.HumanInput, { user_actions: [{ id: 'approve' }] })).toEqual([
    'approve',
    HUMAN_INPUT_TIMEOUT_HANDLE,
  ])
  expect(ids(BlockEnum.LLM, { error_strategy: ErrorHandleTypeEnum.failBranch })).toEqual([
    'source',
    ErrorHandleTypeEnum.failBranch,
  ])
})

it('keeps free notes in place and resolves nested scopes without changing the backing graph', () => {
  const raw = toGraphNodes(iteration)
  const edges = toGraphEdges(iteration)
  const note = createNode({ type: CUSTOM_NOTE_NODE, position: { x: 110, y: 394 } })
  const nodes = [...initialNodes(raw, edges), note]
  const parent = nodes.find((node) => node.data.type === BlockEnum.Iteration)!
  const main = workflowScope(nodes, edges)
  const nested = workflowScope(nodes, edges, parent.id)
  expect(main.steps).toHaveLength(4)
  expect(main.connections).toHaveLength(3)
  expect(nested.steps.map((step) => step.type)).toEqual([
    BlockEnum.IterationStart,
    BlockEnum.TemplateTransform,
  ])
  expect(nested.connections).toHaveLength(1)
  const arranged = arrangeNodes(nodes, edges)
  expect(arranged.filter((node) => node.hidden).map((node) => node.id)).toEqual(
    nested.steps.map((step) => step.id),
  )
  expect(arranged.at(-1)).toBe(note)
  expect(nodes.some((node) => node.hidden)).toBe(false)
  const child = createNode({ data: { isInLoop: true, loop_id: 'loop' } })
  expect(workflowScope([child], [], 'loop').steps[0]?.id).toBe(child.id)
})

it('keeps disconnected, merging, and cyclic components on distinct grid cells', () => {
  const steps = ['a', 'b', 'c', 'd', 'e', 'f', 'lone'].map((id) => ({
    id,
    type: BlockEnum.Code,
    position: { x: 0, y: 0 },
  }))
  const connections = [
    link('a', 'b'),
    link('a', 'c', 1),
    link('b', 'd'),
    link('c', 'd'),
    link('e', 'f'),
    link('f', 'e'),
    link('b', 'absent'),
  ]
  const positions = layoutSteps(steps, connections)
  expect(positions.size).toBe(steps.length)
  expect(new Set([...positions.values()].map((point) => JSON.stringify(point))).size).toBe(
    steps.length,
  )
  expect(positions.get('d')!.x).toBeGreaterThan(positions.get('b')!.x)
  for (const { x, y } of positions.values()) {
    expect(x % COLUMN).toBe(0)
    expect(y % ROW).toBe(0)
  }
  expect(routeEdges(positions, connections).size).toBe(connections.length - 1)
})

it('routes around intermediate cards and keeps parallel branches independently selectable', () => {
  const points = new Map([
    ['a', { x: 0, y: 0 }],
    ['b', { x: COLUMN, y: 0 }],
    ['c', { x: COLUMN * 2, y: 0 }],
  ])
  const forward = routeEdges(points, [
    link('a', 'b'),
    link('a', 'b', 1),
    link('a', 'c'),
    link('c', 'a'),
  ])
  expect(forward.get('a-b-0')!.label.y).toBeLessThan(forward.get('a-b-1')!.label.y)
  const skip = forward.get('a-c-0')!
  expect(skip.path).toContain('A')
  expect(skip.label.y).toBeLessThan(0)
  expect(skip.path.endsWith(`L ${COLUMN * 2} ${CARD_HEIGHT / 2}`)).toBe(true)
  expect(forward.get('c-a-0')!.path).not.toMatch(/NaN|Infinity/)
  points.set('b', { x: 460, y: 40 })
  const moved = routeEdges(points, [link('a', 'b')]).get('a-b-0')!
  expect(moved.path.startsWith(`M ${CARD_WIDTH} ${CARD_HEIGHT / 2}`)).toBe(true)
  expect(moved.path.endsWith(`L 460 ${40 + CARD_HEIGHT / 2}`)).toBe(true)
})
