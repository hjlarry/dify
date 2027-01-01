import { Alert, AlertActions, AlertTitle } from '@langgenius/dify-ui/alert'
import { Button } from '@langgenius/dify-ui/button'
import { useSuspenseQuery } from '@tanstack/react-query'
import { lazy, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useParams } from 'react-router'
import { SchematicModeContext } from '@/app/components/workflow/schematic/context'
import { consoleQuery } from '@/service/console'

const WorkflowApp = lazy(() => import('@/app/components/workflow-app'))

export function Component() {
  const { appId = '' } = useParams()
  const { data } = useSuspenseQuery(consoleQuery.features.get.queryOptions())

  return <WorkflowSession key={appId} logicEnabled={data.enable_workflow_v2_studio === true} />
}

function WorkflowSession({ logicEnabled }: { logicEnabled: boolean }) {
  const { t } = useTranslation(['workflow'])
  // A background features refresh must not unmount an editor with unsaved changes
  // or an active run. A reload or opening another app starts a new session.
  const [logicView] = useState(logicEnabled)

  return (
    <div className="flex size-full min-w-0 flex-col">
      {logicView !== logicEnabled && (
        <Alert type="warning" className="w-full shrink-0">
          <AlertTitle>{t(($) => $['studioV2.versionChanged'])}</AlertTitle>
          <AlertActions>
            <Button size="sm" onClick={() => globalThis.location.reload()}>
              {t(($) => $['collaboration.reloadPage'])}
            </Button>
          </AlertActions>
        </Alert>
      )}
      <div className="min-h-0 flex-1 overflow-x-auto">
        <SchematicModeContext value={logicView}>
          <WorkflowApp />
        </SchematicModeContext>
      </div>
    </div>
  )
}
