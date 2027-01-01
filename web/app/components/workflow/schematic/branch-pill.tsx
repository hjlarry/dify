import type { XYPosition } from 'reactflow'
import type { CommonNodeType } from '../types'
import { cn } from '@langgenius/dify-ui/cn'
import { useTranslation } from 'react-i18next'
import { useStore } from 'reactflow'
import { ErrorHandleTypeEnum } from '../nodes/_base/components/error-handle/types'
import { branchLabel } from './graph'

export function BranchPill({
  source,
  handle,
  position,
}: {
  source: string
  handle: string
  position: XYPosition
}) {
  const { t } = useTranslation(['workflow'])
  const label = useStore((state) => {
    const data = state.nodeInternals.get(source)?.data as CommonNodeType | undefined
    return data && branchLabel(data, handle, t)
  })
  if (!label) return null

  return (
    <span
      aria-hidden
      className={cn(
        'system-2xs-semibold pointer-events-none absolute max-w-24 truncate rounded-md border border-divider-subtle bg-components-panel-bg px-1.5 py-0.5 text-text-secondary shadow-xs',
        handle === ErrorHandleTypeEnum.failBranch && 'text-text-destructive',
      )}
      style={{ transform: `translate(-50%, -50%) translate(${position.x}px, ${position.y}px)` }}
    >
      {label}
    </span>
  )
}
