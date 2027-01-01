import { useSuspenseQuery } from '@tanstack/react-query'
import { lazy } from 'react'
import { useParams } from 'react-router'
import { consoleQuery } from '@/service/console'

const WorkflowApp = lazy(() => import('@/app/components/workflow-app'))
const LogicStudio = lazy(() => import('@/features/workflow-v2'))

export function Component() {
  const { appId = '' } = useParams()
  const { data } = useSuspenseQuery(consoleQuery.features.get.queryOptions())

  if (data.enable_workflow_v2_studio === true) return <LogicStudio key={appId} appId={appId} />

  return (
    <div className="size-full overflow-x-auto">
      <WorkflowApp />
    </div>
  )
}
