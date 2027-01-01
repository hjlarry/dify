import type { Edge, Node } from '../types'
import {
  ITERATION_PADDING,
  LOOP_PADDING,
  NODE_WIDTH,
  NODE_WIDTH_X_OFFSET,
  START_INITIAL_POSITION,
  X_OFFSET,
  Y_OFFSET,
} from '../constants'
import { CUSTOM_NOTE_NODE } from '../note-node/constants'
import { BlockEnum } from '../types'

const width = (node: Node) => node.width ?? node.data.width ?? NODE_WIDTH
const height = (node: Node) => node.height ?? node.data.height ?? 100

// Position new steps in the classic coordinate system. The editor inserts on
// an edge at the next node's position, moving that column and its successors.
// A nested insertion must also make room for the expanded container.
export function positionInsertedSteps(nodes: Node[], edges: Edge[], original: Map<string, Node>) {
  const added = nodes.filter((node) => !original.has(node.id) && node.type !== CUSTOM_NOTE_NODE)
  if (!added.length) return nodes

  // Imports may omit positions. Use the same fallback as initialNodes, but
  // only materialize it when an edit actually needs a classic insertion point.
  for (const [index, node] of nodes.entries()) {
    node.position ??= {
      x: START_INITIAL_POSITION.x + index * NODE_WIDTH_X_OFFSET,
      y: START_INITIAL_POSITION.y,
    }
  }

  const byId = new Map(nodes.map((node) => [node.id, node]))
  const placed = nodes.filter((node) => original.has(node.id) && node.type !== CUSTOM_NOTE_NODE)
  const parents = new Set<Node>()
  function shiftRight(parentId: string | undefined, from: number, offset: number) {
    for (const node of placed) {
      if (node.parentId === parentId && node.position.x >= from)
        node.position = { ...node.position, x: node.position.x + offset }
    }
  }

  for (const step of added) {
    const prev = byId.get(edges.find((edge) => edge.target === step.id)?.source ?? '')
    const next = byId.get(edges.find((edge) => edge.source === step.id)?.target ?? '')
    if (next && placed.includes(next)) {
      step.position = next.position
      shiftRight(step.parentId, next.position.x, width(step) + X_OFFSET)
    } else if (prev) {
      step.position = { x: prev.position.x + width(prev) + X_OFFSET, y: prev.position.y }
    } else if (!step.parentId && !placed.length) {
      step.position = START_INITIAL_POSITION
    }
    // Append a parallel branch below existing siblings in the same column.
    for (const sibling of placed
      .filter((node) => node.parentId === step.parentId)
      .sort((a, b) => a.position.y - b.position.y)) {
      const { x, y } = sibling.position
      const point = step.position
      if (
        point.x < x + width(sibling) &&
        point.x + width(step) > x &&
        point.y < y + height(sibling) &&
        point.y + height(step) > y
      )
        step.position = { x: point.x, y: y + height(sibling) + Y_OFFSET }
    }
    placed.push(step)
    const parent = step.parentId && byId.get(step.parentId)
    if (parent) parents.add(parent)
  }

  for (const parent of parents) {
    const padding = parent.data.type === BlockEnum.Iteration ? ITERATION_PADDING : LOOP_PADDING
    const children = nodes.filter((node) => node.parentId === parent.id)
    const oldWidth = width(parent)
    const newWidth = Math.max(
      oldWidth,
      ...children.map((node) => node.position.x + width(node) + padding.right),
    )
    const newHeight = Math.max(
      height(parent),
      ...children.map((node) => node.position.y + height(node) + padding.bottom),
    )
    if (newWidth > oldWidth)
      shiftRight(parent.parentId, parent.position.x + oldWidth, newWidth - oldWidth)
    parent.width = parent.data.width = newWidth
    parent.height = parent.data.height = newHeight
  }

  for (const node of nodes) {
    if (!node.positionAbsolute || node.type === CUSTOM_NOTE_NODE) continue
    const parent = node.parentId ? byId.get(node.parentId) : undefined
    if (
      node.position === original.get(node.id)?.position &&
      (!parent || parent.position === original.get(parent.id)?.position)
    )
      continue
    node.positionAbsolute = {
      x: node.position.x + (parent?.position.x ?? 0),
      y: node.position.y + (parent?.position.y ?? 0),
    }
  }
  return nodes
}
