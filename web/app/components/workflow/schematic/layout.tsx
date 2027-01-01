import type { ReactNode } from 'react'
import type { XYPosition } from 'reactflow'
import type { Node } from '../types'
import { useTimeout } from '@langgenius/dify-ui/use-timeout'
import { isEqual } from 'es-toolkit/predicate'
import { useAtomValue } from 'jotai'
import { useEffect, useEffectEvent, useLayoutEffect, useMemo, useRef } from 'react'
import { getViewportForBounds, useReactFlow, useStore, useStoreApi } from 'reactflow'
import { createLocalStorageItem } from '@/utils/storage'
import { editorAppIdAtom } from '../editor-resource/state'
import { useCollaborativeWorkflow } from '../hooks/use-collaborative-workflow'
import { useNodesReadOnly } from '../hooks/use-workflow'
import { useStore as useWorkflowStore } from '../store/workflow'
import { WorkflowRunningStatus } from '../types'
import { isRecord } from '../utils/published-workflow'
import { SchematicRoutesContext } from './context'
import { arrangeNodes, parentOf, workflowScope } from './graph'
import { CARD_HEIGHT, CARD_WIDTH } from './grid-layout'
import { routeEdges } from './orthogonal-router'

function isPosition(value: unknown): value is XYPosition {
  return isRecord(value) && Number.isFinite(value.x) && Number.isFinite(value.y)
}

// A manual layout belongs to this browser and app. Never write the compact
// view's geometry into the shared classic graph.
export function SchematicLayout({ seed, children }: { seed: Node[]; children: ReactNode }) {
  const store = useCollaborativeWorkflow()
  const canvas = useStoreApi()
  const { setViewport } = useReactFlow()
  const panelWidth = useWorkflowStore((state) => state.rightPanelWidth ?? 0)
  const finishedRun = useWorkflowStore((state) => {
    const result = state.workflowRunningData?.result
    if (!state.autoFollowExecution || !state.showDebugAndPreviewPanel || !result) return
    if (
      result.status === WorkflowRunningStatus.Succeeded ||
      result.status === WorkflowRunningStatus.Failed
    )
      return result.id
  })
  const appId = useAtomValue(editorAppIdAtom)
  const { nodesReadOnly } = useNodesReadOnly()
  const positions = useMemo(
    () => createLocalStorageItem(`workflow-schematic-layout-${appId}`, { is: isRecord }),
    [appId],
  )
  const savePositions = useTimeout()
  const graph = useStore((state) => {
    const nodes = state.getNodes() as Node[]
    return {
      ...workflowScope(nodes, state.edges),
      nested: nodes.filter((node) => parentOf(node)).map((node) => node.id),
    }
  }, isEqual)
  const topology = JSON.stringify([
    graph.steps.map(({ id, type }) => [id, type]),
    graph.nested,
    graph.connections,
  ])
  const layoutRef = useRef<{
    topology: string
    seed: Node[]
    grid: Map<string, XYPosition>
  } | null>(null)
  useLayoutEffect(() => {
    // React Flow owns the live coordinates. Only a structural edit or a fresh
    // draft can trigger a full layout, never a hover, prompt edit or drag frame.
    const previous = layoutRef.current
    if (previous?.seed !== seed || previous.topology !== topology) {
      savePositions.clear()
      const { nodes, edges, setNodes } = store.getState()
      if (!nodes.length) return
      const arranged = arrangeNodes(nodes, edges)
      const grid = new Map(arranged.map((node) => [node.id, node.position]))
      layoutRef.current = { topology, seed, grid }
      const saved = positions.get()
      setNodes(
        arranged.map((node) => {
          const point = saved?.[node.id]
          return !node.hidden && isPosition(point) ? { ...node, position: point } : node
        }),
        false,
      )
      return
    }
    if (nodesReadOnly || !appId) return
    savePositions.start(160, () => {
      const moved = graph.steps.filter(
        (node) => !isEqual(node.position, previous.grid.get(node.id)),
      )
      if (moved.length)
        positions.set(Object.fromEntries(moved.map(({ id, position }) => [id, position])))
      else positions.reset()
    })
  }, [topology, graph, store, seed, positions, savePositions, nodesReadOnly, appId])
  // Auto-follow pans to each active node. After a run, show the entire path
  // alongside its trace without changing the author's zoom while editing.
  const fitSteps = useEffectEvent(() => {
    const { width, height } = canvas.getState()
    const available = width - panelWidth - 64
    if (!graph.steps.length || available < CARD_WIDTH || height < CARD_HEIGHT) return
    const xs = graph.steps.map((step) => step.position.x)
    const ys = graph.steps.map((step) => step.position.y)
    const x = Math.min(...xs)
    const y = Math.min(...ys)
    const bounds = {
      x,
      y,
      width: Math.max(...xs) - x + CARD_WIDTH,
      height: Math.max(...ys) - y + CARD_HEIGHT,
    }
    const viewport = getViewportForBounds(bounds, available, height, 0.25, 1, 0.15)
    setViewport({ ...viewport, x: viewport.x + 56 })
  })
  useEffect(() => {
    if (!finishedRun) return
    const frame = requestAnimationFrame(() => fitSteps())
    return () => cancelAnimationFrame(frame)
  }, [finishedRun])
  const routes = useMemo(
    () =>
      routeEdges(new Map(graph.steps.map((node) => [node.id, node.position])), graph.connections),
    [graph],
  )

  return <SchematicRoutesContext value={routes}>{children}</SchematicRoutesContext>
}
