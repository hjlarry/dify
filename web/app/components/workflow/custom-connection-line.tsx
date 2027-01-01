import type { ConnectionLineComponentProps } from 'reactflow'
import { memo, use } from 'react'
import { getBezierPath, getSmoothStepPath, Position } from 'reactflow'
import { SchematicModeContext } from './schematic/context'

const CustomConnectionLine = ({ fromX, fromY, toX, toY }: ConnectionLineComponentProps) => {
  const path = use(SchematicModeContext) ? getSmoothStepPath : getBezierPath
  const [edgePath] = path({
    sourceX: fromX,
    sourceY: fromY,
    sourcePosition: Position.Right,
    targetX: toX,
    targetY: toY,
    targetPosition: Position.Left,
    curvature: 0.16,
  })

  return (
    <g>
      <path fill="none" stroke="#D0D5DD" strokeWidth={2} d={edgePath} />
      <rect x={toX} y={toY - 4} width={2} height={8} fill="#2970FF" />
    </g>
  )
}

export default memo(CustomConnectionLine)
