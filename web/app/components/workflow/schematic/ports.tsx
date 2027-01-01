import type { NodeProps } from '../types'
import { cn } from '@langgenius/dify-ui/cn'
import { useLayoutEffect } from 'react'
import { useTranslation } from 'react-i18next'
import { useUpdateNodeInternals } from 'reactflow'
import { ErrorHandleTypeEnum } from '../nodes/_base/components/error-handle/types'
import { NodeSourceHandle, NodeTargetHandle } from '../nodes/_base/components/node-handle'
import { BlockEnum } from '../types'
import { branchLabel, outputIds } from './graph'

export function SchematicPorts({ id, data }: NodeProps) {
  const { t } = useTranslation(['workflow'])
  const outputs = outputIds(data)
  const updateNodeInternals = useUpdateNodeInternals()
  // Port changes no longer resize a card. Tell React Flow to remeasure the handles.
  const ports = JSON.stringify(outputs)
  useLayoutEffect(() => {
    if (ports !== '[]') updateNodeInternals(id)
  }, [id, ports, updateNodeInternals])

  if (data.type === BlockEnum.StartPlaceholder || data._isCandidate) return null
  return (
    <>
      {data.type !== BlockEnum.LoopStart && data.type !== BlockEnum.IterationStart && (
        <NodeTargetHandle
          id={id}
          data={data}
          handleId="target"
          handleClassName="top-1/2! -left-[9px]!"
        />
      )}
      {outputs.length === 1 ? (
        <NodeSourceHandle
          id={id}
          data={data}
          handleId={outputs[0]!}
          handleClassName="top-1/2! -right-[9px]!"
        />
      ) : (
        outputs.length > 1 && (
          <>
            <span
              aria-hidden
              className="pointer-events-none absolute -inset-e-1 top-1/2 size-1.5 -translate-y-1/2 rounded-full bg-workflow-link-line-handle"
            />
            <div className="pointer-events-none absolute inset-e-0 top-1/2 z-10 -translate-y-1/2 rounded-lg border border-divider-subtle bg-components-panel-bg py-1 opacity-0 shadow-md group-hover:pointer-events-auto group-hover:opacity-100 focus-within:pointer-events-auto focus-within:opacity-100 has-data-popup-open:pointer-events-auto has-data-popup-open:opacity-100">
              {outputs.map((handleId) => {
                const fail = handleId === ErrorHandleTypeEnum.failBranch
                const label = branchLabel(data, handleId, t) || t(($) => $['panel.nextStep'])
                return (
                  <div
                    key={handleId}
                    className="relative flex h-7 items-center justify-end ps-2 pe-4"
                  >
                    <span
                      title={label}
                      className={cn(
                        'max-w-28 truncate system-xs-medium text-text-secondary',
                        fail && 'text-text-destructive',
                      )}
                    >
                      {label}
                    </span>
                    <NodeSourceHandle
                      id={id}
                      data={data}
                      handleId={handleId}
                      showExceptionStatus={fail}
                      handleClassName="top-1/2! -right-[9px]!"
                      nodeSelectorClassName={
                        fail ? 'bg-workflow-link-line-failure-button-bg!' : undefined
                      }
                    />
                  </div>
                )
              })}
            </div>
          </>
        )
      )}
    </>
  )
}
