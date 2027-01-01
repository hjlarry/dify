import type { WorkflowResponse } from '@dify/contracts/api/console/apps/types.gen'

export type Graph = WorkflowResponse['graph']
export type Data = Record<string, unknown>
type RawNode = Data & { id: string; data: Data }

export type LogicNode = {
  id: string
  kind: string
  title: string
  summary: string
  children: LogicNode[]
  _raw: RawNode
}

export type LogicEdge = {
  id: string
  source: string
  target: string
  branch: string
}

export const editableKinds = [
  'start',
  'llm',
  'answer',
  'end',
  'if-else',
  'tool',
  'knowledge-retrieval',
] as const
export const canEditNode = (node: LogicNode) => editableKinds.some((kind) => kind === node.kind)
export const isRecord = (value: unknown): value is Data =>
  typeof value === 'object' && value !== null && !Array.isArray(value)
export const record = (value: unknown): Data => (isRecord(value) ? value : {})
export const items = (value: unknown): unknown[] => (Array.isArray(value) ? value : [])
export const asText = (value: unknown) => (typeof value === 'string' ? value : '')
const isNode = (value: unknown): value is RawNode =>
  isRecord(value) && typeof value.id === 'string' && isRecord(value.data)

function summarize(data: Data) {
  switch (data.type) {
    case 'start':
    case 'end':
      return items(data.type === 'start' ? data.variables : data.outputs)
        .map((item) => asText(record(item).label) || asText(record(item).variable))
        .join(' · ')
    case 'llm':
      return asText(record(data.model).name)
    case 'answer':
      return asText(data.answer)
    case 'if-else':
      return items(data.cases)
        .flatMap((branch) => items(record(branch).conditions))
        .map((condition) => {
          const { variable_selector, comparison_operator, value } = record(condition)
          return [
            items(variable_selector).slice(1).join('.'),
            asText(comparison_operator),
            asText(value),
          ]
            .filter(Boolean)
            .join(' ')
        })
        .join(' · ')
    case 'tool':
      return [asText(data.provider_name), asText(data.tool_label) || asText(data.tool_name)]
        .filter(Boolean)
        .join(' · ')
    case 'knowledge-retrieval':
      return [asText(data.retrieval_mode), items(data.query_variable_selector).slice(1).join('.')]
        .filter(Boolean)
        .join(' · ')
    case 'iteration':
      return items(data.iterator_selector).slice(1).join('.')
    default:
      return asText(data.desc) || asText(data.code_language) || asText(data.type)
  }
}

// Order siblings only. An iteration body is a graph of its own. Keep the input
// order for unreachable cycles so a broken draft can still be inspected.
function ordered(nodes: LogicNode[], outgoing: Map<string, LogicNode[]>) {
  const incoming = new Map(nodes.map((node) => [node.id, 0]))
  for (const node of nodes) {
    for (const target of outgoing.get(node.id) ?? []) {
      const count = incoming.get(target.id)
      if (count !== undefined) incoming.set(target.id, count + 1)
    }
  }
  const result = nodes.filter((node) => incoming.get(node.id) === 0)
  for (const node of result) {
    for (const target of outgoing.get(node.id) ?? []) {
      const count = incoming.get(target.id)
      if (count === undefined) continue
      incoming.set(target.id, count - 1)
      if (count === 1) result.push(target)
    }
  }
  return result.concat(nodes.filter((node) => incoming.get(node.id)))
}

function parentId(node: LogicNode) {
  const raw = node._raw
  return (
    asText(raw.parentId) ||
    asText(raw.parentNode) ||
    asText(raw.data.iteration_id) ||
    asText(raw.data.loop_id)
  )
}

export function projectToLogicView(graph: Graph) {
  const byId = new Map<string, LogicNode>()
  for (const raw of items(graph.nodes)) {
    if (!isNode(raw) || raw.type === 'custom-note') continue
    const kind = asText(raw.data.type) || asText(raw.type)
    byId.set(raw.id, {
      id: raw.id,
      kind,
      title: asText(raw.data.title) || kind || raw.id,
      summary: (summarize(raw.data) || asText(raw.data.desc)).replaceAll(/\s+/g, ' ').slice(0, 160),
      children: [],
      _raw: raw,
    })
  }

  const edges: LogicEdge[] = []
  const outgoing = new Map<string, LogicNode[]>()
  for (const edge of items(graph.edges)) {
    if (!isRecord(edge)) continue
    const source = asText(edge.source)
    const target = byId.get(asText(edge.target))
    if (!target || !byId.has(source)) continue
    const next = outgoing.get(source) ?? []
    next.push(target)
    outgoing.set(source, next)
    edges.push({
      id: asText(edge.id) || `edge-${edges.length}`,
      source,
      target: target.id,
      branch: asText(edge.sourceHandle),
    })
  }

  const roots: LogicNode[] = []
  for (const node of byId.values()) {
    const parent = byId.get(parentId(node))
    const seen = new Set([node.id])
    let ancestor = parent
    while (ancestor && !seen.has(ancestor.id)) {
      seen.add(ancestor.id)
      ancestor = byId.get(parentId(ancestor))
    }
    if (parent && !ancestor) parent.children.push(node)
    else roots.push(node)
  }
  for (const node of byId.values()) {
    if (node.children.length) node.children = ordered(node.children, outgoing)
  }
  return { roots: ordered(roots, outgoing), edges, byId }
}

export type LogicView = ReturnType<typeof projectToLogicView>

// Array entries carry identities (prompt IDs, branch handles, input names).
// Editing one field must never replace sibling entries or their metadata.
function merge(original: unknown, patch: unknown): unknown {
  if (Array.isArray(original) && Array.isArray(patch) && original.every(isRecord)) {
    // A partial prompt or branch list is an edit by index, never a truncation.
    return original.map((entry, i) => (isRecord(patch[i]) ? merge(entry, patch[i]) : entry))
  }
  if (Array.isArray(original) && isRecord(patch)) {
    return original.map((value: unknown, i) =>
      Object.hasOwn(patch, i) ? merge(value, patch[i]) : value,
    )
  }
  if (!isRecord(original) || !isRecord(patch)) return patch
  const changes = Object.entries(patch).map(([key, value]) => [key, merge(original[key], value)])
  const merged: Data = { ...original, ...Object.fromEntries(changes) }
  for (const [key, value] of Object.entries(patch)) {
    if (value === undefined) delete merged[key]
  }
  return merged
}

export function applyNodeEdit(graph: Graph, nodeId: string, patch: Data): Graph {
  const nodes = items(graph.nodes)
  const [target, duplicate] = nodes.filter((n): n is RawNode => isNode(n) && n.id === nodeId)
  if (
    !target ||
    duplicate ||
    !editableKinds.some((kind) => kind === target.data.type) ||
    Object.hasOwn(patch, 'type')
  )
    return graph
  const edited = { ...target, data: merge(target.data, patch) }
  return { ...graph, nodes: nodes.map((node) => (node === target ? edited : node)) }
}
