import type { ElkNode } from 'elkjs/lib/elk-api'
import type { LogicNode, LogicView } from './graph-adapter'

export type Placement = {
  id: string
  parentId?: string
  x: number
  y: number
  width: number
  height: number
}

const width = 232
const height = 92

// Compute a box for each container from the inside out. Coordinates are
// relative to the parent, and never enter the saved draft.
export async function layoutGraph(view: LogicView): Promise<Placement[]> {
  if (!view.roots.length) return []
  const { default: ELK } = await import('elkjs/lib/elk.bundled.js')
  const elk = new ELK()
  async function group(
    nodes: LogicNode[],
    parentId?: string,
  ): Promise<{ placements: Placement[]; width: number; height: number }> {
    const subgraphs = new Map<string, Placement[]>()
    const children = await Promise.all(
      nodes.map(async (node) => {
        if (!node.children.length) return { id: node.id, width, height }
        const nested = await group(node.children, node.id)
        subgraphs.set(node.id, nested.placements)
        return { id: node.id, width: nested.width, height: nested.height }
      }),
    )
    const siblings = new Set(nodes.map((node) => node.id))
    const result: ElkNode = await elk.layout<ElkNode>({
      id: '',
      children,
      edges: view.edges
        .filter((e) => siblings.has(e.source) && siblings.has(e.target))
        .map((e) => ({ id: e.id, sources: [e.source], targets: [e.target] })),
      layoutOptions: {
        'elk.algorithm': 'layered',
        'elk.direction': 'RIGHT',
        'elk.layered.considerModelOrder.strategy': 'NODES_AND_EDGES',
        'elk.layered.spacing.nodeNodeBetweenLayers': '76',
        'elk.spacing.nodeNode': '38',
        'elk.padding': '[top=60,left=24,bottom=24,right=24]',
      },
    })
    const placements: Placement[] = []
    for (const node of result.children ?? []) {
      placements.push(
        {
          id: node.id,
          parentId,
          x: node.x ?? 0,
          y: node.y ?? 0,
          width: node.width ?? width,
          height: node.height ?? height,
        },
        ...(subgraphs.get(node.id) ?? []),
      )
    }
    return { placements, width: result.width ?? width, height: result.height ?? height }
  }
  return (await group(view.roots)).placements
}
