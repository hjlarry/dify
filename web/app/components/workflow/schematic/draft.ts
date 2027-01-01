import type { Edge, Node } from '../types'
import { isEqual } from 'es-toolkit/predicate'
import { CUSTOM_NOTE_NODE } from '../note-node/constants'
import { normalizeWorkflowNodes } from '../utils/normalize-workflow-nodes'
import { toGraphEdges, toGraphNodes } from '../utils/published-workflow'
import { initialNodes } from '../utils/workflow-init'
import { positionInsertedSteps } from './insert-position'

function endpoints(edge: Edge) {
  return JSON.stringify([
    edge.source,
    edge.sourceHandle || 'source',
    edge.target,
    edge.targetHandle || 'target',
  ])
}

// A schematic is a view of a classic draft. React Flow measures, positions and
// hides nodes in that view, but those values are not edits to the classic DSL.
export function serializeSchematicGraph(
  original: { nodes: unknown[]; edges: unknown[] } | undefined,
  nodes: Node[],
  edges: Edge[],
  appMode?: string,
) {
  const rawNodes = toGraphNodes(original ?? {})
  const rawEdges = toGraphEdges(original ?? {})
  const byId = new Map(rawNodes.map((node) => [node.id, node]))
  const hydrated = new Map(
    initialNodes(normalizeWorkflowNodes(rawNodes, appMode), rawEdges).map((node) => [
      node.id,
      node.data,
    ]),
  )
  const steps = nodes.map((node) => {
    const raw = byId.get(node.id)
    if (node.type === CUSTOM_NOTE_NODE) return { ...node, selected: raw?.selected }
    const { selected, hidden, positionAbsolute, width, height, dragging, ...step } = node
    const data = { ...node.data }
    delete data.selected
    if (!raw || raw.data.type !== node.data.type || raw.parentId !== node.parentId)
      return { ...step, data }

    // Hydration supplies defaults and normalizes older models and conditions.
    // Apply only the fields changed since hydration, retaining opaque metadata.
    const baseline = hydrated.get(node.id)
    const next: Node['data'] & Record<string, unknown> = { ...raw.data }
    if (baseline) {
      for (const key of new Set([...Object.keys(baseline), ...Object.keys(data)])) {
        if (key.startsWith('_') || key === 'selected') continue
        const field = key as keyof typeof data
        if (isEqual(baseline[field], data[field])) continue
        if (Object.hasOwn(data, field)) next[key] = data[field]
        else delete next[key]
      }
    }
    return { ...raw, data: next }
  })

  // Legacy DSL edges may have no id. Match these by endpoints, in order, even
  // when hydration omitted an unrelated cycle or generated an entry edge.
  const saved = new Map<string, Edge>()
  const unnamed = new Map<string, Edge[]>()
  for (const edge of rawEdges) {
    if (edge.id?.trim()) saved.set(edge.id, edge)
    else {
      const key = endpoints(edge)
      const matches = unnamed.get(key) ?? []
      matches.push(edge)
      unnamed.set(key, matches)
    }
  }
  return {
    ...original,
    nodes: positionInsertedSteps(steps, edges, byId),
    edges: edges.map((edge) => {
      const raw = saved.get(edge.id) ?? unnamed.get(endpoints(edge))?.shift()
      return raw && endpoints(raw) === endpoints(edge) ? raw : edge
    }),
  }
}
