import type { ReactNode } from 'react'
import type { NodeProps } from '../types'
import type { ToolIconSources } from '../utils/tool-icon-sources'
import { cn } from '@langgenius/dify-ui/cn'
import { useTranslation } from 'react-i18next'
import BlockIcon from '../block-icon'
import { isContainerNode } from '../nodes/_base/node.helpers'
import { useStore } from '../store/workflow'
import { BlockEnum, NodeRunningStatus } from '../types'
import { CARD_HEIGHT, CARD_WIDTH } from './grid-layout'

type CardProps = NodeProps & {
  selected?: boolean
  toolIcons?: ToolIconSources
  children?: ReactNode
}

export function SchematicCard({ id, data, selected, toolIcons, children }: CardProps) {
  const { t } = useTranslation(['workflow'])
  const container = isContainerNode(data.type)
  const start = data.type === BlockEnum.IterationStart || data.type === BlockEnum.LoopStart
  const title = data.title || t(($) => $[`blocks.${data.type}`])
  // Live flags are cleared when the run completes. Keep the last result visible
  // while the original test panel is showing that run's trace.
  const tracedStatus = useStore((state) => {
    const trace = state.workflowRunningData?.tracing
    if (!state.showDebugAndPreviewPanel || !trace) return
    for (let i = trace.length - 1; i >= 0; i--) {
      if (trace[i]!.node_id === id) return trace[i]!.status
    }
  })
  const status = data._singleRunningStatus || data._runningStatus || tracedStatus
  return (
    <div
      data-schematic-node={id}
      data-status={status}
      style={{ width: CARD_WIDTH, height: CARD_HEIGHT }}
      className={cn(
        'group relative flex items-center gap-2.5 rounded-xl border border-workflow-block-border bg-workflow-block-bg px-3 shadow-xs transition-shadow hover:border-state-accent-solid hover:shadow-md',
        container && 'border-util-colors-cyan-cyan-500/50',
        selected && 'border-state-accent-solid ring-2 ring-state-accent-solid/20',
        data._waitingRun && 'opacity-70',
      )}
    >
      {container && (
        <span
          aria-hidden
          className="pointer-events-none absolute inset-0 -z-1 translate-x-1 translate-y-1 rounded-xl border border-dashed border-util-colors-cyan-cyan-500/45 bg-workflow-block-bg/70"
        />
      )}
      <BlockIcon
        type={start ? BlockEnum.Start : data.type}
        className="shrink-0"
        size="md"
        {...toolIcons}
      />
      <div
        title={title}
        className="min-w-0 grow truncate text-start system-sm-semibold text-text-primary"
      >
        {title}
      </div>
      {status && (
        <span
          aria-hidden
          className={cn(
            'size-2 shrink-0 rounded-full bg-text-tertiary',
            status === NodeRunningStatus.Running && 'bg-state-accent-solid',
            status === NodeRunningStatus.Succeeded && 'bg-state-success-solid',
            status === NodeRunningStatus.Failed && 'bg-state-destructive-solid',
            (status === NodeRunningStatus.Paused || status === NodeRunningStatus.Exception) &&
              'bg-state-warning-solid',
          )}
        />
      )}
      {container && (
        <span
          aria-hidden
          className="flex size-5 shrink-0 items-center justify-center rounded-md bg-state-accent-active text-text-accent"
        >
          <span className="i-ri-arrow-right-s-line size-3.5" />
        </span>
      )}
      {children}
    </div>
  )
}
