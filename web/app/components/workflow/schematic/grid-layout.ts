import type { XYPosition } from 'reactflow'
import { BlockEnum } from '../types'

// The same footprint and spacing as the minimap schematic. Only workflow steps
// participate in the grid. Free-form notes keep their own size and placement.
export const CARD_WIDTH = 184
export const CARD_HEIGHT = 64
export const COLUMN = CARD_WIDTH + 164
export const ROW = CARD_HEIGHT + 56

export type LayoutNode = {
  id: string
  type: BlockEnum
  position: XYPosition
}

export type LayoutEdge = {
  id: string
  source: string
  target: string
  order: number
}

const ENTRY_BLOCK_TYPES = new Set<BlockEnum>([
  BlockEnum.Start,
  BlockEnum.StartPlaceholder,
  BlockEnum.TriggerSchedule,
  BlockEnum.TriggerWebhook,
  BlockEnum.TriggerPlugin,
  BlockEnum.IterationStart,
  BlockEnum.LoopStart,
  BlockEnum.DataSource,
  BlockEnum.DataSourceEmpty,
])

function isEntryNode(node: LayoutNode): boolean {
  return ENTRY_BLOCK_TYPES.has(node.type)
}

function compareNodesStable(a: LayoutNode, b: LayoutNode): number {
  const entryDiff = Number(isEntryNode(b)) - Number(isEntryNode(a))
  if (entryDiff !== 0) return entryDiff
  const yDiff = a.position.y - b.position.y
  if (Math.abs(yDiff) > 1) return yDiff
  const xDiff = a.position.x - b.position.x
  if (Math.abs(xDiff) > 1) return xDiff
  return a.id.localeCompare(b.id)
}

function detectBackEdges(nodes: LayoutNode[], edges: LayoutEdge[]): Set<string> {
  const outgoing = new Map<string, LayoutEdge[]>()
  for (const node of nodes) outgoing.set(node.id, [])
  for (const edge of edges) {
    outgoing.get(edge.source)?.push(edge)
  }

  for (const list of outgoing.values()) {
    list.sort((a, b) => a.order - b.order || a.id.localeCompare(b.id))
  }

  const orderedNodes = [...nodes].sort(compareNodesStable)
  const visiting = new Set<string>()
  const visited = new Set<string>()
  const backEdgeIds = new Set<string>()

  const dfs = (nodeId: string) => {
    visiting.add(nodeId)
    for (const edge of outgoing.get(nodeId) ?? []) {
      if (edge.source === edge.target || visiting.has(edge.target)) {
        backEdgeIds.add(edge.id)
      } else if (!visited.has(edge.target)) {
        dfs(edge.target)
      }
    }
    visiting.delete(nodeId)
    visited.add(nodeId)
  }

  for (const node of orderedNodes) {
    if (!visited.has(node.id)) dfs(node.id)
  }

  return backEdgeIds
}

function splitConnectedComponents(
  nodes: LayoutNode[],
  edges: LayoutEdge[],
): { connectedComponents: LayoutNode[][]; disconnectedNodes: LayoutNode[] } {
  const undirected = new Map<string, Set<string>>()

  for (const node of nodes) {
    undirected.set(node.id, new Set())
  }

  for (const edge of edges) {
    if (edge.source === edge.target) continue
    undirected.get(edge.source)?.add(edge.target)
    undirected.get(edge.target)?.add(edge.source)
  }

  const nodeById = new Map(nodes.map((node) => [node.id, node]))
  const disconnectedNodes: LayoutNode[] = []
  const visited = new Set<string>()
  const connectedComponents: LayoutNode[][] = []

  const orderedNodes = [...nodes].sort(compareNodesStable)

  for (const node of orderedNodes) {
    if (!undirected.get(node.id)?.size) {
      disconnectedNodes.push(node)
      visited.add(node.id)
      continue
    }
    if (visited.has(node.id)) continue

    const component: LayoutNode[] = []
    const queue = [node.id]
    visited.add(node.id)

    for (const currentId of queue) {
      const currentNode = nodeById.get(currentId)
      if (currentNode) component.push(currentNode)

      for (const neighborId of undirected.get(currentId) ?? []) {
        if (!visited.has(neighborId)) {
          visited.add(neighborId)
          queue.push(neighborId)
        }
      }
    }

    connectedComponents.push(component)
  }

  // Sort components: entry-bearing first, then larger components, then top-most on canvas
  connectedComponents.sort((compA, compB) => {
    const aHasEntry = compA.some(isEntryNode) ? 1 : 0
    const bHasEntry = compB.some(isEntryNode) ? 1 : 0
    if (aHasEntry !== bHasEntry) return bHasEntry - aHasEntry
    if (compA.length !== compB.length) return compB.length - compA.length
    const aMinY = Math.min(...compA.map((n) => n.position.y))
    const bMinY = Math.min(...compB.map((n) => n.position.y))
    return aMinY - bMinY
  })

  return { connectedComponents, disconnectedNodes }
}

type ComponentCell = {
  stage: number
  lane: number
}

function layoutConnectedComponent(
  componentNodes: LayoutNode[],
  componentDagEdges: LayoutEdge[],
): Map<string, ComponentCell> {
  const nodeById = new Map(componentNodes.map((n) => [n.id, n]))
  const incoming = new Map<string, LayoutEdge[]>()
  const outgoing = new Map<string, LayoutEdge[]>()
  const inDegree = new Map<string, number>()

  for (const node of componentNodes) {
    incoming.set(node.id, [])
    outgoing.set(node.id, [])
    inDegree.set(node.id, 0)
  }

  for (const edge of componentDagEdges) {
    incoming.get(edge.target)?.push(edge)
    outgoing.get(edge.source)?.push(edge)
    inDegree.set(edge.target, (inDegree.get(edge.target) ?? 0) + 1)
  }

  for (const list of outgoing.values()) {
    list.sort((a, b) => {
      const orderDiff = a.order - b.order
      if (orderDiff !== 0) return orderDiff
      const nodeA = nodeById.get(a.target)
      const nodeB = nodeById.get(b.target)
      if (nodeA && nodeB) return compareNodesStable(nodeA, nodeB)
      return a.target.localeCompare(b.target)
    })
  }

  // Step 1: Longest-path topological layering (Kahn's algorithm)
  const stageById = new Map<string, number>()
  const remainingIn = new Map(inDegree)
  const queue: string[] = [...componentNodes]
    .filter((node) => (remainingIn.get(node.id) ?? 0) === 0)
    .sort(compareNodesStable)
    .map((node) => node.id)

  for (const rootId of queue) stageById.set(rootId, 0)

  for (const id of queue) {
    const currentStage = stageById.get(id) ?? 0

    for (const edge of outgoing.get(id) ?? []) {
      const nextStage = Math.max(stageById.get(edge.target) ?? 0, currentStage + 1)
      stageById.set(edge.target, nextStage)
      const nextIn = (remainingIn.get(edge.target) ?? 1) - 1
      remainingIn.set(edge.target, nextIn)
      if (nextIn === 0) queue.push(edge.target)
    }
  }

  // Safety fallback for any unvisited nodes
  for (const node of componentNodes) {
    if (!stageById.has(node.id)) stageById.set(node.id, 0)
  }

  // Pull non-entry root nodes right next to their earliest child to avoid overly long leading lines
  for (const node of componentNodes) {
    if ((inDegree.get(node.id) ?? 0) === 0 && !isEntryNode(node)) {
      const children = outgoing.get(node.id) ?? []
      if (children.length > 0) {
        const minChildStage = Math.min(...children.map((e) => stageById.get(e.target) ?? 1))
        if (minChildStage > 1) stageById.set(node.id, minChildStage - 1)
      }
    }
  }

  const maxStage = Math.max(0, ...stageById.values())
  const stages: string[][] = Array.from({ length: maxStage + 1 }, () => [])
  for (const node of componentNodes) {
    const s = stageById.get(node.id) ?? 0
    stages[s]!.push(node.id)
  }

  // Step 2: Assign exact integer lanes preserving branch order and straight horizontal spines
  const laneById = new Map<string, number>()

  // Stage 0: place roots top-to-bottom in stable order
  stages[0]!.sort((a, b) => compareNodesStable(nodeById.get(a)!, nodeById.get(b)!))
  stages[0]!.forEach((id, index) => {
    laneById.set(id, index)
  })

  // Precompute sibling branch rank for each edge (0, 1, 2, ... among unique targets of same source)
  const edgeSiblingRank = new Map<string, number>()
  for (const edgesOfSource of outgoing.values()) {
    const ranks = new Map<string, number>()
    for (const edge of edgesOfSource) {
      if (!ranks.has(edge.target)) ranks.set(edge.target, ranks.size)
      edgeSiblingRank.set(edge.id, ranks.get(edge.target)!)
    }
  }

  for (let s = 1; s <= maxStage; s += 1) {
    const idsInStage = stages[s]!
    if (idsInStage.length === 0) continue

    const desiredById = new Map<
      string,
      { sortScore: number; targetLane: number; orderTie: number }
    >()

    for (const id of idsInStage) {
      const inEdges = incoming.get(id) ?? []
      if (inEdges.length === 0) {
        const node = nodeById.get(id)!
        desiredById.set(id, {
          sortScore: 1000 + node.position.y * 0.001,
          targetLane: 0,
          orderTie: 0,
        })
        continue
      }

      const parentScores: number[] = []
      let minBranchOrder = Number.POSITIVE_INFINITY

      for (const edge of inEdges) {
        const parentLane = laneById.get(edge.source) ?? 0
        const siblingRank = edgeSiblingRank.get(edge.id) ?? 0
        const branchOrder = edge.order
        minBranchOrder = Math.min(minBranchOrder, branchOrder)
        // Spread children from the same parent downward cleanly by their branch rank
        parentScores.push(parentLane + siblingRank)
      }

      parentScores.sort((a, b) => a - b)

      // Single parent: keep exact parentLane + siblingRank for straight spines & ordered fan-out.
      // Multi-parent merge: align with the median parent lane for balanced convergence.
      let targetLane: number
      let sortScore: number
      if (inEdges.length === 1) {
        targetLane = parentScores[0]!
        sortScore = parentScores[0]!
      } else {
        const rawParentLanes = inEdges.map((e) => laneById.get(e.source) ?? 0).sort((a, b) => a - b)
        const midIndex = Math.floor((rawParentLanes.length - 1) / 2)
        targetLane = rawParentLanes[midIndex]!
        sortScore = rawParentLanes.reduce((sum, v) => sum + v, 0) / rawParentLanes.length
      }

      desiredById.set(id, {
        sortScore,
        targetLane,
        orderTie: minBranchOrder,
      })
    }

    idsInStage.sort((a, b) => {
      const da = desiredById.get(a)!
      const db = desiredById.get(b)!
      if (Math.abs(da.sortScore - db.sortScore) > 0.001) return da.sortScore - db.sortScore
      if (da.orderTie !== db.orderTie) return da.orderTie - db.orderTie
      return compareNodesStable(nodeById.get(a)!, nodeById.get(b)!)
    })

    // Strict integer lane placement with zero overlap inside the stage column
    let nextAvailableLane = 0
    for (const id of idsInStage) {
      const desired = Math.max(0, desiredById.get(id)!.targetLane)
      const assigned = Math.max(desired, nextAvailableLane)
      laneById.set(id, assigned)
      nextAvailableLane = assigned + 1
    }
  }

  // Backward smoothing pass: if a single-child parent sits above/below its only child and the
  // target lane is free in its stage, align them to eliminate unnecessary zig-zags.
  for (let s = maxStage - 1; s >= 0; s -= 1) {
    const idsInStage = stages[s]!
    const occupied = new Set(idsInStage.map((id) => laneById.get(id) ?? 0))

    for (const id of idsInStage) {
      const outEdges = outgoing.get(id) ?? []
      const inEdges = incoming.get(id) ?? []
      if (outEdges.length === 1 && inEdges.length === 0) {
        const childLane = laneById.get(outEdges[0]!.target)
        const currentLane = laneById.get(id) ?? 0
        if (childLane !== undefined && childLane !== currentLane && !occupied.has(childLane)) {
          occupied.delete(currentLane)
          occupied.add(childLane)
          laneById.set(id, childLane)
        }
      }
    }
  }

  // Normalize minimum lane to 0
  const minLane = Math.min(...laneById.values())
  const result = new Map<string, ComponentCell>()
  for (const node of componentNodes) {
    result.set(node.id, {
      stage: stageById.get(node.id) ?? 0,
      lane: (laneById.get(node.id) ?? 0) - minLane,
    })
  }
  return result
}

// Each container has its own coordinate space. Do not let a cross-scope
// or temporarily dangling edge change the ranks of the visible steps.
export function layoutSteps(nodes: LayoutNode[], edges: LayoutEdge[]) {
  const ids = new Set(nodes.map((node) => node.id))
  const connected = edges.filter((edge) => ids.has(edge.source) && ids.has(edge.target))
  const backEdges = detectBackEdges(nodes, connected)
  const { connectedComponents, disconnectedNodes } = splitConnectedComponents(nodes, connected)
  const positions = new Map<string, XYPosition>()
  let row = 0
  let columns = 0
  for (const component of connectedComponents) {
    const members = new Set(component.map((node) => node.id))
    const graph = connected.filter((edge) => members.has(edge.source) && !backEdges.has(edge.id))
    const cells = layoutConnectedComponent(component, graph)
    let last = 0
    for (const [id, { stage, lane }] of cells) {
      positions.set(id, { x: stage * COLUMN, y: (row + lane) * ROW })
      columns = Math.max(columns, stage + 1)
      last = Math.max(last, lane)
    }
    row += last + 2
  }
  const strip = Math.max(4, Math.min(6, columns || Math.ceil(Math.sqrt(disconnectedNodes.length))))
  disconnectedNodes.forEach((node, index) => {
    positions.set(node.id, {
      x: (index % strip) * COLUMN,
      y: (row + Math.floor(index / strip)) * ROW,
    })
  })
  return positions
}
