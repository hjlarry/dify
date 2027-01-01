import type { TFunction } from 'i18next'
import type { HumanInputSharedNodeType } from '../nodes/human-input/shared/types'
import type { IfElseNodeType } from '../nodes/if-else/types'
import type { QuestionClassifierNodeType } from '../nodes/question-classifier/types'
import type { CommonNodeType, Edge, Node } from '../types'
import type { LayoutEdge, LayoutNode } from './grid-layout'
import { ErrorHandleTypeEnum } from '../nodes/_base/components/error-handle/types'
import { hasAgentV2OutputRoutes } from '../nodes/agent-v2/types'
import { HUMAN_INPUT_TIMEOUT_HANDLE } from '../nodes/human-input/shared/constants'
import { CUSTOM_NOTE_NODE } from '../note-node/constants'
import { BlockEnum } from '../types'
import { layoutSteps } from './grid-layout'

export function parentOf(node: Node) {
  return (
    node.parentId ||
    (node.data.isInIteration && node.data.iteration_id) ||
    (node.data.isInLoop && node.data.loop_id) ||
    undefined
  )
}

// Include unconnected ports: a new IF, classifier or approval must be wireable
// before it has a single edge. Never use a display label as the actual handle id.
export function outputIds(data: CommonNodeType): string[] {
  if (data.type === BlockEnum.StartPlaceholder) return []
  if (data.type === BlockEnum.IfElse)
    return [...((data as IfElseNodeType).cases?.map((item) => item.case_id) ?? ['true']), 'false']
  if (data.type === BlockEnum.QuestionClassifier)
    return (data as QuestionClassifierNodeType).classes?.map((item) => item.id) ?? []
  if (data.type === BlockEnum.HumanInput || data.type === BlockEnum.HumanInputV2)
    return [
      ...((data as HumanInputSharedNodeType).user_actions ?? []).map((action) => action.id),
      HUMAN_INPUT_TIMEOUT_HANDLE,
    ]
  const ids = hasAgentV2OutputRoutes(data)
    ? (data.agent_output_routes?.routes ?? []).map((route) => route.id)
    : ['source']
  if (data.error_strategy === ErrorHandleTypeEnum.failBranch)
    ids.push(ErrorHandleTypeEnum.failBranch)
  return ids
}

export function branchLabel(data: CommonNodeType, id: string, t: TFunction<['workflow']>) {
  if (id === ErrorHandleTypeEnum.failBranch) return t(($) => $['common.onFailure'])
  const ids = outputIds(data)
  const index = ids.indexOf(id)
  if (index < 0) return undefined
  if (data.type === BlockEnum.IfElse) {
    if (id === 'false') return 'ELSE'
    if (!index) return 'IF'
    return ids.length > 3 ? `ELIF ${index}` : 'ELIF'
  }
  if (data.type === BlockEnum.QuestionClassifier)
    return `${t(($) => $['nodes.questionClassifiers.class'])} ${index + 1}`
  if (data.type === BlockEnum.HumanInput || data.type === BlockEnum.HumanInputV2)
    return id === HUMAN_INPUT_TIMEOUT_HANDLE
      ? t(($) => $['nodes.humanInput.timeout.title'])
      : (data as HumanInputSharedNodeType).user_actions?.[index]?.title || id
  if (hasAgentV2OutputRoutes(data))
    return (
      data.agent_output_routes?.routes?.[index]?.label ||
      t(($) => $['nodes.agent.outputRoutes.route'], { index: index + 1 })
    )
  return undefined
}

export function workflowScope(nodes: Node[], edges: Edge[], scopeId?: string) {
  const steps: LayoutNode[] = []
  const outputs = new Map<string, string[]>()
  for (const node of nodes) {
    if (node.type === CUSTOM_NOTE_NODE || node.data._isCandidate || parentOf(node) !== scopeId)
      continue
    steps.push({ id: node.id, type: node.data.type, position: node.position })
    outputs.set(node.id, outputIds(node.data))
  }
  const connections: LayoutEdge[] = []
  for (const { id, source, target, sourceHandle } of edges) {
    const ports = outputs.get(source)
    if (!ports || !outputs.has(target)) continue
    connections.push({
      id,
      source,
      target,
      order: Math.max(0, ports.indexOf(sourceHandle || 'source')),
    })
  }
  return { steps, connections }
}

export function arrangeNodes(nodes: Node[], edges: Edge[]) {
  const { steps, connections } = workflowScope(nodes, edges)
  const grid = layoutSteps(steps, connections)
  return nodes.map((node) => {
    if (parentOf(node)) return { ...node, hidden: true }
    const position = grid.get(node.id)
    return position ? { ...node, position } : node
  })
}
