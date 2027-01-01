import type { NodeProps } from 'reactflow'
import type { LogicNode, LogicView } from './graph-adapter'
import type { Placement } from './layout'
import type { Step } from './trace'
import { cn } from '@langgenius/dify-ui/cn'
import { IconButton } from '@langgenius/dify-ui/icon-button'
import { useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import ReactFlow, {
  Background,
  Handle,
  MarkerType,
  Panel,
  Position,
  useReactFlow,
  useStore,
} from 'reactflow'
import { LoadingPlaceholder } from '@/app/components/base/loading-placeholder'
import { canEditNode, items, record } from './graph-adapter'
import { layoutGraph } from './layout'
import { Metrics, RunStatus } from './run-status'
import 'reactflow/dist/style.css'

const icons: Record<string, string> = {
  start: 'i-ri-play-circle-line',
  llm: 'i-ri-sparkling-2-line',
  answer: 'i-ri-chat-3-line',
  end: 'i-ri-flag-line',
  'if-else': 'i-ri-git-branch-line',
  tool: 'i-ri-tools-line',
  'knowledge-retrieval': 'i-ri-book-open-line',
  loop: 'i-ri-repeat-line',
  iteration: 'i-ri-loop-right-line',
}

export function NodeIcon({ kind }: { kind: string }) {
  return (
    <span
      className={cn(
        'inline-flex size-6 shrink-0 items-center justify-center rounded-lg',
        kind === 'start'
          ? 'bg-util-colors-blue-blue-500'
          : kind === 'llm'
            ? 'bg-util-colors-indigo-indigo-500'
            : kind === 'end' || kind === 'answer'
              ? 'bg-util-colors-teal-teal-500'
              : kind === 'if-else'
                ? 'bg-util-colors-orange-orange-500'
                : 'bg-util-colors-violet-violet-500',
      )}
    >
      <span
        aria-hidden
        className={cn('size-4 text-text-primary-on-surface', icons[kind] ?? 'i-ri-node-tree')}
      />
    </span>
  )
}

type Card = {
  node: LogicNode
  step?: Step
  selected: boolean
  select: (id: string) => void
}

function LogicCard({ data: { node, step, selected, select } }: NodeProps<Card>) {
  const { t } = useTranslation(['workflow'])
  const group = node.children.length > 0
  const detailId = useId()
  return (
    <div
      className={cn(
        'size-full rounded-2xl border shadow-xs',
        group ? 'bg-background-default-subtle' : 'bg-components-panel-bg',
        selected
          ? 'border-state-accent-solid ring-2 ring-state-accent-active'
          : step?.status === 'succeeded'
            ? 'border-text-success'
            : step?.status === 'running'
              ? 'border-state-accent-solid'
              : step
                ? 'border-state-destructive-border'
                : 'border-divider-regular hover:border-state-accent-solid',
      )}
    >
      <Handle type="target" position={Position.Left} isConnectable={false} className="opacity-0" />
      <div
        className={cn(
          'nopan nodrag pointer-events-auto relative flex w-full flex-col gap-1 rounded-2xl px-3 py-2.5 text-start',
          !group && 'h-full',
        )}
      >
        <span className="flex w-full items-center gap-2">
          <button
            type="button"
            aria-pressed={selected}
            aria-describedby={group ? undefined : detailId}
            onClick={() => select(node.id)}
            className="flex min-w-0 grow items-center gap-2 text-start after:absolute after:inset-0 after:rounded-2xl focus-visible:outline-none focus-visible:after:outline-2 focus-visible:after:outline-state-accent-solid focus-visible:after:outline-solid"
          >
            <NodeIcon kind={node.kind} />
            <span className="min-w-0 grow truncate system-sm-semibold text-text-primary">
              {node.title}
            </span>
          </button>
          {!canEditNode(node) && (
            <span
              className="i-ri-eye-line size-4 text-text-tertiary"
              title={t(($) => $['common.viewOnly'])}
            />
          )}
          {group && step && <RunStatus status={step.status} />}
        </span>
        {!group && (
          <span id={detailId} className="flex w-full flex-col gap-1">
            <span className="min-h-4 w-full truncate system-xs-regular text-text-secondary">
              {node.summary}
            </span>
            <span className="flex w-full items-center justify-between gap-1">
              {step ? (
                <>
                  <RunStatus status={step.status} />
                  <Metrics {...step} />
                </>
              ) : (
                <span className="truncate system-2xs-medium text-text-tertiary uppercase">
                  {node.kind}
                </span>
              )}
            </span>
          </span>
        )}
      </div>
      <Handle type="source" position={Position.Right} isConnectable={false} className="opacity-0" />
    </div>
  )
}

const nodeTypes = { logic: LogicCard }
const fitOptions = { padding: 0.16, maxZoom: 1.1, minZoom: 0.15 }

function ZoomControls() {
  const { t } = useTranslation(['workflow'])
  const flow = useReactFlow()
  const width = useStore((state) => state.width)
  const { fitView } = flow
  useEffect(() => {
    if (width > 0) fitView(fitOptions)
  }, [width, fitView])
  return (
    <Panel
      position="bottom-left"
      className="flex gap-0.5 rounded-xl border border-divider-regular bg-components-panel-bg p-1 shadow-xs"
    >
      <IconButton aria-label={t(($) => $['operator.zoomOut'])} onClick={() => flow.zoomOut()}>
        <span aria-hidden className="i-ri-subtract-line size-4" />
      </IconButton>
      <IconButton aria-label={t(($) => $['operator.zoomIn'])} onClick={() => flow.zoomIn()}>
        <span aria-hidden className="i-ri-add-line size-4" />
      </IconButton>
      <IconButton
        aria-label={t(($) => $['operator.zoomToFit'])}
        onClick={() => flow.fitView(fitOptions)}
      >
        <span aria-hidden className="i-ri-focus-3-line size-4" />
      </IconButton>
    </Panel>
  )
}

function branchLabel(source: LogicNode | undefined, handle: string) {
  if (!handle || handle === 'source') return undefined
  if (handle === 'false') return 'ELSE'
  if (handle === 'true') return 'IF'
  const cases = items(source?._raw.data.cases)
  const index = cases.findIndex((value) => record(value).case_id === handle)
  if (index >= 0) return index ? `ELIF ${index}` : 'IF'
  const label = record(
    items(source?._raw.data.classes).find((value) => record(value).id === handle),
  ).name
  return typeof label === 'string' ? label.slice(0, 12) : undefined
}

type Props = {
  view: LogicView
  selectedId?: string
  onSelect: (id: string) => void
  steps: Step[]
}

export function LogicCanvas({ view, selectedId, onSelect, steps }: Props) {
  // The editor changes data only. Remount for a new saved revision, never
  // recenter the canvas on a keystroke or an incoming trace event.
  const [initial] = useState(view)
  const [placements, setPlacements] = useState<Placement[]>()
  useEffect(() => {
    let current = true
    void layoutGraph(initial)
      .then((boxes) => {
        if (current) setPlacements(boxes)
      })
      .catch(() => {
        if (current) setPlacements([])
      })
    return () => {
      current = false
    }
  }, [initial])
  if (!placements) return <LoadingPlaceholder />
  if (!placements.length) {
    return (
      <div className="grid content-start gap-2 overflow-auto p-4">
        {Array.from(view.byId.values()).map((node) => (
          <button
            type="button"
            className="flex items-center gap-2 rounded-xl border border-divider-regular p-3 text-start text-text-primary hover:bg-state-base-hover"
            key={node.id}
            onClick={() => onSelect(node.id)}
          >
            <NodeIcon kind={node.kind} />
            {node.title}
          </button>
        ))}
      </div>
    )
  }
  const last = new Map(steps.map((step) => [step.nodeId, step]))
  const traversed = new Set(steps.map((step) => JSON.stringify([step.predecessor, step.nodeId])))
  const nodes = placements.flatMap(({ id, parentId, width, height, x, y }) => {
    const node = view.byId.get(id)
    if (!node) return []
    return [
      {
        id,
        parentNode: parentId,
        type: 'logic',
        position: { x, y },
        style: { width, height },
        data: { node, step: last.get(id), selected: id === selectedId, select: onSelect },
      },
    ]
  })
  const edges = view.edges.map(({ id, source, target, branch }) => {
    const active = traversed.has(JSON.stringify([source, target]))
    const stroke = active ? 'var(--color-text-success)' : 'var(--color-text-quaternary)'
    return {
      id,
      source,
      target,
      type: 'smoothstep',
      markerEnd: { type: MarkerType.ArrowClosed, color: stroke },
      animated: active && last.get(target)?.status === 'running',
      label: branchLabel(view.byId.get(source), branch),
      labelStyle: { fill: 'var(--color-text-secondary)', fontSize: 10 },
      labelBgStyle: { fill: 'var(--color-components-panel-bg)' },
      style: {
        stroke,
        strokeWidth: active ? 2.5 : 1.5,
      },
    }
  })
  return (
    <ReactFlow
      nodes={nodes}
      edges={edges}
      nodeTypes={nodeTypes}
      minZoom={0.1}
      fitView
      fitViewOptions={fitOptions}
      nodesDraggable={false}
      nodesConnectable={false}
      nodesFocusable={false}
      edgesFocusable={false}
      elementsSelectable={false}
      deleteKeyCode={null}
      proOptions={{ hideAttribution: true }}
    >
      <Background gap={18} size={1.1} color="var(--color-divider-regular)" />
      <ZoomControls />
    </ReactFlow>
  )
}
