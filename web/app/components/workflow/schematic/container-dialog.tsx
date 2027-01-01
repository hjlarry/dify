import type { ReactNode } from 'react'
import type { NodeProps, ReactFlowProps, XYPosition } from 'reactflow'
import type { CommonNodeType, Edge, Node, OnNodeAdd } from '../types'
import { Button } from '@langgenius/dify-ui/button'
import { DialogContent, DialogHeaderCloseButton, DialogTitle } from '@langgenius/dify-ui/dialog'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import ReactFlow, { Background, ReactFlowProvider, useEdges, useNodes } from 'reactflow'
import BlockIcon from '../block-icon'
import { CUSTOM_EDGE, CUSTOM_NODE } from '../constants'
import CustomConnectionLine from '../custom-connection-line'
import CustomEdge from '../custom-edge'
import UndoRedo from '../header/undo-redo'
import { useToolIconSources } from '../hooks/use-tool-icon'
import { BlockEnum } from '../types'
import { WorkflowContextmenu } from '../workflow-contextmenu'
import { SchematicCard } from './card'
import { SchematicAddContext, SchematicRoutesContext } from './context'
import { workflowScope } from './graph'
import { layoutSteps } from './grid-layout'
import { routeEdges } from './orthogonal-router'
import { SchematicPorts } from './ports'

function ChildStep({ id, data }: NodeProps<CommonNodeType>) {
  const toolIcons = useToolIconSources(data)
  return (
    <SchematicCard id={id} data={data} selected={data.selected} toolIcons={toolIcons}>
      <SchematicPorts id={id} data={data} />
    </SchematicCard>
  )
}

const nodeTypes = { [CUSTOM_NODE]: ChildStep }
const edgeTypes = { [CUSTOM_EDGE]: CustomEdge }

type ContainerDialogProps = {
  container: Node
  sidePanel: ReactNode
  select: (id: string) => void
  add: OnNodeAdd
  undo: () => void
  redo: () => void
} & Pick<
  ReactFlowProps,
  | 'nodesConnectable'
  | 'onConnect'
  | 'isValidConnection'
  | 'onEdgeMouseEnter'
  | 'onEdgeMouseLeave'
  | 'onEdgesChange'
  | 'onNodeContextMenu'
  | 'onEdgeContextMenu'
>

// Only the popup's viewport is independent. The panel, connection callbacks and
// block selectors edit the parent workflow, including its real parent IDs.
export function ContainerDialog({
  container,
  sidePanel,
  select,
  add,
  undo,
  redo,
  ...interactions
}: ContainerDialogProps) {
  const { t } = useTranslation(['workflow', 'common'])
  const allNodes = useNodes<CommonNodeType>()
  const allEdges = useEdges<NonNullable<Edge['data']>>()
  const [moved, setMoved] = useState(() => new Map<string, XYPosition>())
  const { steps, connections } = workflowScope(allNodes, allEdges, container.id)
  const positions = layoutSteps(steps, connections)
  for (const [id, point] of moved) {
    if (positions.has(id)) positions.set(id, point)
  }
  const routes = routeEdges(positions, connections)
  const nodes = allNodes
    .filter((node) => positions.has(node.id))
    .map(({ id, data }) => ({
      id,
      type: CUSTOM_NODE,
      data,
      position: positions.get(id)!,
      selectable: data.type !== BlockEnum.IterationStart && data.type !== BlockEnum.LoopStart,
    }))
  const edges = allEdges.filter((edge) => routes.has(edge.id))
  const title = container.data.title || t(($) => $[`blocks.${container.data.type}`])
  return (
    <DialogContent className="h-200 w-340 overflow-hidden">
      <div className="flex h-14 shrink-0 items-center gap-2 border-b border-divider-subtle ps-5 pe-14">
        <BlockIcon type={container.data.type} size="md" />
        <div className="min-w-0 flex-1">
          <DialogTitle>
            <span className="block truncate">{title}</span>
          </DialogTitle>
        </div>
        <UndoRedo handleUndo={undo} handleRedo={redo} />
        <Button size="sm" variant="secondary" onClick={() => select(container.id)}>
          <span aria-hidden className="i-ri-settings-3-line size-4" />
          {t(($) => $['common.configure'])}
        </Button>
        <DialogHeaderCloseButton aria-label={t(($) => $['operation.close'], { ns: 'common' })} />
      </div>
      <div className="flex min-h-0 grow bg-workflow-canvas-workflow-bg">
        <div className="min-w-0 flex-1">
          <WorkflowContextmenu>
            <SchematicAddContext value={add}>
              <SchematicRoutesContext value={routes}>
                <ReactFlowProvider key={JSON.stringify(steps.map((step) => step.id))}>
                  <ReactFlow
                    {...interactions}
                    className="overflow-clip!"
                    nodeTypes={nodeTypes}
                    edgeTypes={edgeTypes}
                    nodes={nodes}
                    edges={edges}
                    onNodeContextMenu={(event, node) => {
                      if (node.selectable !== false) interactions.onNodeContextMenu?.(event, node)
                      else event.stopPropagation()
                    }}
                    onNodeClick={(_, node) => {
                      if (node.selectable !== false) select(node.id)
                    }}
                    onKeyDownCapture={(event) => {
                      if (event.key !== 'Enter' && event.key !== ' ') return
                      const target = event.target
                      if (
                        !(target instanceof HTMLElement) ||
                        !target.classList.contains('react-flow__node')
                      )
                        return
                      const node = nodes.find((item) => item.id === target.dataset.id)
                      if (!node?.selectable) return
                      event.preventDefault()
                      event.stopPropagation()
                      select(node.id)
                    }}
                    connectionLineComponent={CustomConnectionLine}
                    nodesDraggable={interactions.nodesConnectable}
                    onNodeDrag={(_, node) =>
                      setMoved((current) => new Map(current).set(node.id, node.position))
                    }
                    deleteKeyCode={null}
                    fitView
                    minZoom={0.25}
                    fitViewOptions={{ maxZoom: 1, padding: 0.2 }}
                  >
                    <Background
                      gap={14}
                      size={2}
                      color="var(--color-workflow-canvas-workflow-dot-color)"
                    />
                  </ReactFlow>
                </ReactFlowProvider>
              </SchematicRoutesContext>
            </SchematicAddContext>
          </WorkflowContextmenu>
        </div>
        <div className="isolate flex min-h-0 py-1 pe-1">{sidePanel}</div>
      </div>
    </DialogContent>
  )
}
